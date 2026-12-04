package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/importreview"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Unresolved kinds of a script live table declaration: the link names a data
// pool or project live table by name only and must be chosen again (for
// example after an import into another project). It saves but cannot run.
const (
	scriptLiveTableUnresolvedPool  = "data_pool"
	scriptLiveTableUnresolvedTable = "project_table"
)

// unresolvedLiveTableReference stands in for an unchosen pool or table while
// the remaining option rules are checked. It never leaves this file.
const unresolvedLiveTableReference = "unresolved-live-table-reference"

// scriptLiveTableDeclaration is one live_table data source of a script and the
// normalized run binding it becomes when a test is created.
type scriptLiveTableDeclaration struct {
	Source  dsl.DataSource
	Binding storage.ScenarioDataPoolBinding
	// Unresolved is "", scriptLiveTableUnresolvedPool or
	// scriptLiveTableUnresolvedTable. When set, the binding's PoolID or
	// ProjectTableID is empty.
	Unresolved string
}

// scriptLiveTableBindings converts every live_table declaration of the script
// into a normalized run binding, using the same rules as a scenario, plan or
// run binding. Script save, test creation, effective inputs and replay all
// read declarations through it, so no live table rule is duplicated.
func scriptLiveTableBindings(script *dsl.Script) ([]scriptLiveTableDeclaration, error) {
	if script == nil {
		return nil, nil
	}
	var declarations []scriptLiveTableDeclaration
	for _, source := range dsl.ScriptLiveTableLinks(script) {
		declaration, err := scriptLiveTableBinding(source)
		if err != nil {
			return nil, fmt.Errorf("data source %q: %w", strings.TrimSpace(source.Name), err)
		}
		declarations = append(declarations, declaration)
	}
	if len(declarations) > maxLiveTablesPerRun {
		return nil, fmt.Errorf("at most %d live tables are supported per run", maxLiveTablesPerRun)
	}
	return declarations, nil
}

func scriptLiveTableBinding(source dsl.DataSource) (scriptLiveTableDeclaration, error) {
	link := dsl.LiveTableLink{}
	if source.LiveTable != nil {
		link = *source.LiveTable
	}
	binding := liveTableBindingFromLink(source, link)
	unresolved := ""
	switch {
	case source.ReferencesProjectLiveTable() && binding.ProjectTableID == "":
		unresolved = scriptLiveTableUnresolvedTable
		binding.ProjectTableID = unresolvedLiveTableReference
	case source.ReferencesDataPool() && binding.PoolID == "":
		unresolved = scriptLiveTableUnresolvedPool
		binding.PoolID = unresolvedLiveTableReference
	}
	normalized, err := normalizeDataPoolBindingIntent([]storage.ScenarioDataPoolBinding{binding})
	if err != nil {
		return scriptLiveTableDeclaration{}, err
	}
	binding = normalized[0]
	switch unresolved {
	case scriptLiveTableUnresolvedTable:
		binding.ProjectTableID = ""
	case scriptLiveTableUnresolvedPool:
		binding.PoolID = ""
	}
	return scriptLiveTableDeclaration{Source: source, Binding: binding, Unresolved: unresolved}, nil
}

// liveTableBindingFromLink maps a declaration onto the binding shape. A run
// table carries every authored option; a project table only the three options
// a project binding accepts (its profile, schema and lifecycle come from the
// table definition). Run scope is written as the empty scope, the canonical
// form of run bindings.
func liveTableBindingFromLink(source dsl.DataSource, link dsl.LiveTableLink) storage.ScenarioDataPoolBinding {
	binding := storage.ScenarioDataPoolBinding{
		Alias:             strings.TrimSpace(source.Name),
		AccessMode:        "live",
		SelectionStrategy: strings.TrimSpace(link.Selection),
	}
	if source.ReferencesProjectLiveTable() {
		binding.Scope = dsl.LiveTableScopeProject
		binding.ProjectTableID = strings.TrimSpace(link.ProjectTableID)
		binding.LiveOptions = &storage.LiveTableOptions{
			EmptyPolicy:        strings.TrimSpace(link.EmptyPolicy),
			WaitMS:             link.WaitMS,
			OperationTimeoutMS: link.OperationTimeoutMS,
		}
		return binding
	}
	binding.PoolID = strings.TrimSpace(source.PoolID)
	binding.PoolName = strings.TrimSpace(source.PoolName)
	binding.LiveOptions = &storage.LiveTableOptions{
		Columns:             append([]string(nil), source.Columns...),
		Profile:             strings.TrimSpace(link.Profile),
		SeedPolicy:          strings.TrimSpace(link.SeedPolicy),
		Durability:          strings.TrimSpace(link.Durability),
		EndMode:             strings.TrimSpace(link.EndMode),
		OutputPoolName:      strings.TrimSpace(link.OutputPoolName),
		EmptyPolicy:         strings.TrimSpace(link.EmptyPolicy),
		WaitMS:              link.WaitMS,
		OperationTimeoutMS:  link.OperationTimeoutMS,
		LeaseTTLMS:          link.LeaseTTLMS,
		MaxLeaseLifetimeMS:  link.MaxLeaseLifetimeMS,
		MaxDeliveryAttempts: link.MaxDeliveryAttempts,
		MaxRows:             link.MaxRows,
		MaxBytes:            link.MaxBytes,
		MaxResultBytes:      link.MaxResultBytes,
		RetryWindowMS:       link.RetryWindowMS,
		MaxReceipts:         link.MaxReceipts,
	}
	return binding
}

// errLiveTableLinkLookup says a linked project live table could not be read,
// so the link could not be checked. It is a server problem, not a bad request.
var errLiveTableLinkLookup = errors.New("linked live tables could not be checked; try again")

// validateScriptLiveTableLinks refuses, before a script write, a live table
// declaration the controller could not turn into a run binding, and a link to
// a project live table outside the script's project. An unchosen table is
// allowed: it saves but cannot run. Archived or quiescing tables are allowed
// here; test creation refuses them. Storage repeats the project check under
// the project lock; this one answers with a clear 400 first.
func validateScriptLiveTableLinks(store any, script *dsl.Script) error {
	declarations, err := scriptLiveTableBindings(script)
	if err != nil || len(declarations) == 0 {
		return err
	}
	tables, ok := store.(storage.ProjectLiveTableStore)
	if !ok {
		return nil
	}
	project := normalizeProjectID(script.ProjectID)
	checked := map[string]bool{}
	for _, declaration := range declarations {
		tableID := declaration.Binding.ProjectTableID
		if declaration.Binding.Scope != dsl.LiveTableScopeProject || tableID == "" || checked[tableID] {
			continue
		}
		checked[tableID] = true
		ctx, cancel := context.WithTimeout(context.Background(), projectLiveTableServiceTimeout)
		table, lookupErr := tables.GetProjectLiveTable(ctx, project, tableID)
		cancel()
		if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
			slog.Warn("linked project live table lookup failed", "table_id", tableID, "error", lookupErr)
			return errLiveTableLinkLookup
		}
		if table == nil || lookupErr != nil {
			return fmt.Errorf("data source %q links %q, which is not a project live table in this project", strings.TrimSpace(declaration.Source.Name), tableID)
		}
	}
	return nil
}

// liveTableEndModeSavesRows reports whether a live table's run changes are
// saved to a data pool when the run ends.
func liveTableEndModeSavesRows(endMode string) bool {
	switch strings.TrimSpace(endMode) {
	case "write_back", "save_as_new":
		return true
	}
	return false
}

// clearUnresolvedLiveTableLinks prepares an arriving script's live table
// declarations for this project, as clearUnresolvedPoolLinks does for data
// pools (seed pools are relinked there):
//
//   - A project live table link that names a table of this project is kept.
//     One that does not (or arrives unchosen) takes the table prior chose for
//     the same dataset, else the one active table of this project with exactly
//     that name, else it is left to be chosen again with a warning. An id that
//     cannot be checked, with no prior choice, is kept so the save reports it.
//   - An arriving script may not switch on saving a run's changes to a data
//     pool (write_back or save_as_new): a declaration that differs from prior's
//     end mode for the same dataset takes prior's end mode and output pool name,
//     or discard when prior has none, with a warning. Turning it off is kept.
func clearUnresolvedLiveTableLinks(store any, script, prior *dsl.Script) []string {
	if script == nil || !dsl.ScriptHasLiveTableLinks(script) {
		return nil
	}
	priorLinks := map[string]dsl.DataSource{}
	if prior != nil {
		for _, source := range prior.DataSources {
			if source.IsLiveTableLink() {
				priorLinks[strings.ToLower(strings.TrimSpace(source.Name))] = source
			}
		}
	}
	tables, _ := store.(storage.ProjectLiveTableStore)
	project := normalizeProjectID(script.ProjectID)
	resolves := func(tableID string) (ok, known bool) {
		if tables == nil || tableID == "" {
			return false, tables != nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), projectLiveTableServiceTimeout)
		defer cancel()
		table, err := tables.GetProjectLiveTable(ctx, project, tableID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, false
		}
		return err == nil && table != nil, true
	}
	var listed []storage.ProjectLiveTableDefinition
	listLoaded, listOK := false, false
	byName := func(name string) ([]storage.ProjectLiveTableDefinition, bool) {
		if !listLoaded {
			listLoaded = true
			if tables != nil {
				ctx, cancel := context.WithTimeout(context.Background(), projectLiveTableServiceTimeout)
				all, err := tables.ListProjectLiveTables(ctx, project)
				cancel()
				if err != nil {
					slog.Warn("project live tables could not be listed to relink an arriving script", "project_id", project, "error", err)
				} else {
					listed, listOK = all, true
				}
			}
		}
		if !listOK {
			return nil, false
		}
		var matches []storage.ProjectLiveTableDefinition
		for _, table := range listed {
			if table.State == "active" && strings.EqualFold(strings.TrimSpace(table.Name), name) {
				matches = append(matches, table)
			}
		}
		return matches, true
	}

	var warnings []string
	for i := range script.DataSources {
		source := &script.DataSources[i]
		if !source.IsLiveTableLink() {
			continue
		}
		name := strings.TrimSpace(source.Name)
		link := dsl.LiveTableLink{}
		if source.LiveTable != nil {
			link = *source.LiveTable
		}
		chosen, hasChosen := priorLinks[strings.ToLower(name)]
		// Saving the run's rows is kept only when it is exactly what this
		// project already chose (same mode, output name and seed pool, which
		// the seed relink above has already settled); anything else is turned
		// off, never switched or retargeted.
		if liveTableEndModeSavesRows(link.EndMode) && !sameLiveTableOutput(*source, link, chosen, hasChosen) {
			link.EndMode, link.OutputPoolName = "", ""
			warnings = append(warnings, fmt.Sprintf("Live table %q: saving run changes to a data pool was turned off on import; set it again in the script editor.", name))
		}
		if source.ReferencesProjectLiveTable() {
			chosenTable := hasChosen && chosen.ReferencesProjectLiveTable() && chosen.LiveTable != nil && strings.TrimSpace(chosen.LiveTable.ProjectTableID) != ""
			if tableID := strings.TrimSpace(link.ProjectTableID); tableID != "" {
				ok, known := resolves(tableID)
				if ok || (!known && !chosenTable) {
					// Kept as it arrives; one that could not be checked is kept
					// so the save reports it.
					source.LiveTable = &link
					continue
				}
			}
			hint := strings.TrimSpace(link.ProjectTableName)
			link.ProjectTableID = ""
			if hasChosen && chosen.ReferencesProjectLiveTable() && chosen.LiveTable != nil {
				if chosenID := strings.TrimSpace(chosen.LiveTable.ProjectTableID); chosenID != "" {
					if chosenOK, chosenKnown := resolves(chosenID); chosenOK || !chosenKnown {
						link.ProjectTableID = chosenID
						link.ProjectTableName = chosen.LiveTable.ProjectTableName
						source.LiveTable = &link
						continue
					}
				}
			}
			reason := ""
			if hint != "" {
				matches, ok := byName(hint)
				switch {
				case ok && len(matches) == 1:
					link.ProjectTableID = matches[0].ID
					link.ProjectTableName = matches[0].Name
					source.LiveTable = &link
					continue
				case !ok:
					reason = fmt.Sprintf("this project's live tables could not be read to find %q", hint)
				case len(matches) > 1:
					reason = fmt.Sprintf("%d project live tables of this project are named %q", len(matches), hint)
				default:
					reason = fmt.Sprintf("%q is not in this project", hint)
				}
			} else {
				hint = name
				reason = "it names no project live table"
			}
			link.ProjectTableName = hint
			warnings = append(warnings, fmt.Sprintf("Live table %q: choose its project live table again (%s).", name, reason))
		}
		source.LiveTable = &link
	}
	// A declaration that cannot run as it arrived is reported here; runs
	// refuse it with the same rule.
	for _, issue := range liveTableDeclarationIssues(script) {
		warnings = append(warnings, fmt.Sprintf("Live table declaration cannot run as it is: %s; fix it in the script editor.", issue))
	}
	return warnings
}

// sameLiveTableOutput reports whether an arriving declaration saves its rows
// exactly as the project's prior declaration of the same dataset does: same
// end mode, output pool name and seed pool.
func sameLiveTableOutput(source dsl.DataSource, link dsl.LiveTableLink, prior dsl.DataSource, hasPrior bool) bool {
	if !hasPrior || !prior.IsLiveTableLink() || prior.LiveTable == nil {
		return false
	}
	return strings.TrimSpace(link.EndMode) == strings.TrimSpace(prior.LiveTable.EndMode) &&
		strings.TrimSpace(link.OutputPoolName) == strings.TrimSpace(prior.LiveTable.OutputPoolName) &&
		strings.TrimSpace(source.PoolID) == strings.TrimSpace(prior.PoolID)
}

// liveOutputsAdded lists the script's live table declarations that save a
// run's changes to a data pool (write_back or save_as_new) and that prior did
// not already declare the same way (same dataset, end mode, output pool name
// and seed pool).
func liveOutputsAdded(script, prior *dsl.Script) []dsl.DataSource {
	if script == nil {
		return nil
	}
	priorSources := map[string]dsl.DataSource{}
	if prior != nil {
		for _, source := range prior.DataSources {
			if source.IsLiveTableLink() {
				priorSources[strings.ToLower(strings.TrimSpace(source.Name))] = source
			}
		}
	}
	var added []dsl.DataSource
	for _, source := range script.DataSources {
		if !source.IsLiveTableLink() || source.LiveTable == nil || !liveTableEndModeSavesRows(source.LiveTable.EndMode) {
			continue
		}
		previous, ok := priorSources[strings.ToLower(strings.TrimSpace(source.Name))]
		if sameLiveTableOutput(source, *source.LiveTable, previous, ok) {
			continue
		}
		added = append(added, source)
	}
	return added
}

// errLiveOutputNeedsDataPoolManage refuses a script save that newly declares a
// live table saving its run's changes to a data pool, by a caller who may not
// manage data pools.
const errLiveOutputNeedsDataPoolManage = "saving live table changes to a data pool requires permission to manage data pools"

// requireDataPoolManageForLiveOutputs authorizes, before a script write, each
// live table declaration that newly saves a run's changes to a data pool
// against the data pool routes' own requirement: writing the seed pool for
// write_back, creating a data pool in the script's project otherwise. Scripts
// also arrive by import and sync, so declaring the output takes the same right
// as writing the data pool. It writes a 403 and returns false when refused.
// The run starter remains the principal that authorizes the write at run time.
func (s *Server) requireDataPoolManageForLiveOutputs(w http.ResponseWriter, r *http.Request, script, prior *dsl.Script) bool {
	added := liveOutputsAdded(script, prior)
	if len(added) == 0 {
		return true
	}
	user, hasUser := AuthenticatedUserFromContext(r.Context())
	if !hasUser || user == nil {
		// Auth-bypass modes have no identity to check; the route already passed.
		return true
	}
	account, _ := AuthenticatedServiceAccountFromContext(r.Context())
	project := normalizeProjectID(script.ProjectID)
	for _, source := range added {
		write := r.Clone(r.Context())
		write.Body, write.ContentLength = http.NoBody, 0
		if poolID := strings.TrimSpace(source.PoolID); strings.TrimSpace(source.LiveTable.EndMode) == "write_back" && poolID != "" {
			write.Method = http.MethodPut
			write.URL.Path, write.URL.RawPath, write.URL.RawQuery = "/api/v1/data-pools/"+poolID, "", ""
			write.SetPathValue("id", poolID)
		} else {
			// Creating a data pool names its project in the body, as the create
			// route's project lookup reads it.
			body, _ := json.Marshal(map[string]string{"project_id": project})
			write.Method = http.MethodPost
			write.URL.Path, write.URL.RawPath = "/api/v1/data-pools", ""
			write.URL.RawQuery = url.Values{"project_id": {project}}.Encode()
			write.Body, write.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
			write.Header = write.Header.Clone()
			write.Header.Set("Content-Type", "application/json")
		}
		requirement, ok := accessRequirementForRequest(write)
		recorder := httptest.NewRecorder()
		if !ok || !authorizeAccessRequirement(recorder, write, s.store, authResolution{User: user, ServiceAccount: account}, requirement) {
			if recorder.Code >= http.StatusInternalServerError {
				// The data pool or project could not be read; that is not a
				// refusal of the caller.
				writeError(w, http.StatusServiceUnavailable, "data pool permissions could not be checked; try again")
				return false
			}
			writeError(w, http.StatusForbidden, errLiveOutputNeedsDataPoolManage)
			return false
		}
	}
	return true
}

// DeclaredLiveTableUse records one live table a group's script declared when
// the test was created.
type DeclaredLiveTableUse struct {
	// Alias is the dataset name the script declared.
	Alias string `json:"alias"`
	// Scope is "run" or "project".
	Scope            string `json:"scope"`
	PoolID           string `json:"pool_id,omitempty"`
	PoolName         string `json:"pool_name,omitempty"`
	ProjectTableID   string `json:"project_table_id,omitempty"`
	ProjectTableName string `json:"project_table_name,omitempty"`
	// Overridden is true when an execution plan entry or run binding of the
	// same name supplied the data instead.
	Overridden bool `json:"overridden,omitempty"`
	// Derived is true when the run's binding for the name was added from the
	// scripts' declarations (no explicit binding of that name existed). A
	// revision derives such a binding again instead of keeping it.
	Derived bool `json:"derived,omitempty"`
}

func declaredLiveTableUse(source dsl.DataSource, overridden bool) DeclaredLiveTableUse {
	use := DeclaredLiveTableUse{Alias: strings.TrimSpace(source.Name), Scope: "run", Overridden: overridden}
	if source.ReferencesProjectLiveTable() {
		use.Scope = dsl.LiveTableScopeProject
		if source.LiveTable != nil {
			use.ProjectTableID = strings.TrimSpace(source.LiveTable.ProjectTableID)
			use.ProjectTableName = strings.TrimSpace(source.LiveTable.ProjectTableName)
		}
		return use
	}
	if source.ReferencesDataPool() {
		use.PoolID = strings.TrimSpace(source.PoolID)
		use.PoolName = strings.TrimSpace(source.PoolName)
	}
	return use
}

// stripDeclaredLiveTables removes every live table declaration from a
// script's data sources: the controller supplies the table, and the engine
// refuses a live alias that collides with a static data source.
func stripDeclaredLiveTables(sources []dsl.DataSource) (kept, declared []dsl.DataSource) {
	for _, source := range sources {
		if source.IsLiveTableLink() {
			declared = append(declared, source)
			continue
		}
		kept = append(kept, source)
	}
	return kept, declared
}

// scriptLiveTableGroup is one group of a run whose script's live table
// declarations become run bindings.
type scriptLiveTableGroup struct {
	Index      int
	GroupName  string
	ScriptName string
	// Script is the script the group compiles from (nil when only Carried
	// bindings are known).
	Script *dsl.Script
	// Carried are bindings a revision group whose base script is unavailable
	// carries over from its source run for the names it declared.
	Carried []storage.ScenarioDataPoolBinding
}

const (
	scriptLiveTableConflictDeclaration = "declaration"
	scriptLiveTableConflictDataset     = "dataset"
	scriptLiveTableConflictUnresolved  = "unresolved"
)

// scriptLiveTableConflict is a data name a run cannot give one live table.
type scriptLiveTableConflict struct {
	Kind    string
	Alias   string
	Message string
}

type scriptLiveTableParty struct {
	group   scriptLiveTableGroup
	binding storage.ScenarioDataPoolBinding
}

func (party scriptLiveTableParty) label() string {
	return fmt.Sprintf("script %q (group %q)", party.group.ScriptName, party.group.GroupName)
}

// deriveScriptLiveTableBindings yields the run bindings the groups' scripts
// declare, one per data name, the declarations of each group by index, and
// every conflict: two scripts declaring one name differently, a declared name
// another group's script holds as its own dataset, or a declaration whose
// data pool or project live table is not chosen. A run has one table per data
// name (table ids are keyed by run and name), so identical declarations
// collapse and different ones conflict. An error is a declaration the
// controller cannot turn into a binding at all.
func deriveScriptLiveTableBindings(groups []scriptLiveTableGroup) ([]storage.ScenarioDataPoolBinding, map[int][]scriptLiveTableDeclaration, []scriptLiveTableConflict, error) {
	declared := map[int][]scriptLiveTableDeclaration{}
	first := map[string]scriptLiveTableParty{}
	var order []string
	var conflicts []scriptLiveTableConflict
	reported := map[string]bool{}
	report := func(kind, alias, message string) {
		key := kind + "\x00" + strings.ToLower(alias)
		if reported[key] {
			return
		}
		reported[key] = true
		conflicts = append(conflicts, scriptLiveTableConflict{Kind: kind, Alias: alias, Message: message})
	}
	add := func(group scriptLiveTableGroup, binding storage.ScenarioDataPoolBinding) {
		key := strings.ToLower(binding.Alias)
		previous, seen := first[key]
		if !seen {
			first[key] = scriptLiveTableParty{group: group, binding: binding}
			order = append(order, key)
			return
		}
		if fields := liveTableBindingDifferences(previous.binding, binding); len(fields) > 0 {
			party := scriptLiveTableParty{group: group, binding: binding}
			report(scriptLiveTableConflictDeclaration, binding.Alias, fmt.Sprintf("live table %q is declared differently by %s and %s: %s differ; make the declarations match, or override the data name for this run", binding.Alias, previous.label(), party.label(), strings.Join(fields, ", ")))
		}
	}
	for _, group := range groups {
		declarations, err := scriptLiveTableBindings(group.Script)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("script %q (group %q): %w", group.ScriptName, group.GroupName, err)
		}
		for _, declaration := range declarations {
			declared[group.Index] = append(declared[group.Index], declaration)
			if declaration.Unresolved != "" {
				what := "data pool"
				if declaration.Unresolved == scriptLiveTableUnresolvedTable {
					what = "project live table"
				}
				report(scriptLiveTableConflictUnresolved, declaration.Binding.Alias, fmt.Sprintf("script %q (group %q): live table %q has no %s chosen; choose it in the script editor", group.ScriptName, group.GroupName, declaration.Binding.Alias, what))
				continue
			}
			add(group, declaration.Binding)
		}
		for _, binding := range group.Carried {
			add(group, binding)
		}
	}
	// A declared name another group's script holds as its own dataset: the
	// run-wide table would replace that dataset for every group.
	for _, group := range groups {
		if group.Script == nil {
			continue
		}
		for _, source := range group.Script.DataSources {
			if source.IsLiveTableLink() {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(source.Name))
			party, ok := first[key]
			if !ok {
				continue
			}
			report(scriptLiveTableConflictDataset, party.binding.Alias, fmt.Sprintf("%s declares the live table %q, but script %q (group %q) holds its own dataset %q; a run has one table per data name: rename one, or override the data name for this run", party.label(), party.binding.Alias, group.ScriptName, group.GroupName, strings.TrimSpace(source.Name)))
		}
	}
	bindings := make([]storage.ScenarioDataPoolBinding, 0, len(order))
	for _, key := range order {
		bindings = append(bindings, first[key].binding)
	}
	return bindings, declared, conflicts, nil
}

// liveTableBindingDifferences names, by their script field names, what two
// normalized live bindings for one data name disagree on.
func liveTableBindingDifferences(a, b storage.ScenarioDataPoolBinding) []string {
	var fields []string
	if canonicalLiveTableScope(a.Scope) != canonicalLiveTableScope(b.Scope) {
		fields = append(fields, "scope")
	}
	if a.PoolID != b.PoolID {
		fields = append(fields, "pool_id")
	}
	if a.ProjectTableID != b.ProjectTableID {
		fields = append(fields, "project_table_id")
	}
	if a.SelectionStrategy != b.SelectionStrategy {
		fields = append(fields, "selection")
	}
	optionsA, optionsB := storage.LiveTableOptions{}, storage.LiveTableOptions{}
	if a.LiveOptions != nil {
		optionsA = *a.LiveOptions
	}
	if b.LiveOptions != nil {
		optionsB = *b.LiveOptions
	}
	valuesA, valuesB := reflect.ValueOf(optionsA), reflect.ValueOf(optionsB)
	for i := 0; i < valuesA.NumField(); i++ {
		if !reflect.DeepEqual(valuesA.Field(i).Interface(), valuesB.Field(i).Interface()) {
			name := strings.Split(valuesA.Type().Field(i).Tag.Get("json"), ",")[0]
			fields = append(fields, name)
		}
	}
	sort.Strings(fields)
	return fields
}

func canonicalLiveTableScope(scope string) string {
	if strings.TrimSpace(scope) == dsl.LiveTableScopeProject {
		return dsl.LiveTableScopeProject
	}
	return "run"
}

// sameLiveTableBinding reports whether an explicit binding is exactly what a
// script declares (an unchanged revision carries the declared binding over).
func sameLiveTableBinding(explicit, declared storage.ScenarioDataPoolBinding) bool {
	return explicit.AccessMode == "live" && len(liveTableBindingDifferences(explicit, declared)) == 0
}

// groupSourceScriptLocked is the script a group compiles its data sources
// from, as compile chooses it: a revision group's immutable base script, else
// the library script. A revision group that reuses its compiled script without
// a base yields no script; carried are the source run's bindings for the names
// that group declared and did not override.
func (tr *TestRunner) groupSourceScriptLocked(group CreateGroupEntry, revisionSource *ManagedTest) (script *dsl.Script, scriptName string, carried []storage.ScenarioDataPoolBinding) {
	if revisionGroup := existingManagedTestGroup(revisionSource, group); revisionGroup != nil && revisionGroup.script != nil {
		if revisionGroup.baseScript != nil {
			return revisionGroup.baseScript, firstNonEmpty(revisionGroup.ScriptName, revisionGroup.baseScript.Name), nil
		}
		byAlias := map[string]storage.ScenarioDataPoolBinding{}
		for _, binding := range revisionSource.DataPools {
			byAlias[strings.ToLower(strings.TrimSpace(binding.Alias))] = binding
		}
		for _, use := range revisionGroup.DeclaredLiveTables {
			if binding, ok := byAlias[strings.ToLower(use.Alias)]; ok && !use.Overridden {
				carried = append(carried, binding)
			}
		}
		return nil, revisionGroup.ScriptName, carried
	}
	stored, ok := tr.scripts[group.ScriptID]
	if !ok || stored == nil || stored.Script == nil {
		return nil, "", nil
	}
	return stored.Script, firstNonEmpty(stored.Name, stored.Script.Name), nil
}

// mergeScriptDeclaredLiveTablesLocked adds the live tables the groups'
// scripts declare to the run's bindings. Precedence, by case-insensitive data
// name, is script < execution plan entry < run: a name the request already
// binds keeps that binding (and the declaration is marked overridden unless
// the binding is exactly the declared one, as an unchanged revision carries
// it over). Until scenario bindings are retired, a binding the scenario
// supplies counts as an explicit one too. Conflicts between scripts refuse
// the run unless the name is overridden.
//
// A revision drops the bindings its source run derived from declarations
// (recorded on the source's groups) while the request carries them unchanged
// — whether it inherited the source's list or sent it back as the dashboard
// does — so they are derived again from the groups the revision keeps: a
// dropped group's table goes, and a new group's differing declaration
// conflicts as in a fresh run. A binding the request changed is explicit.
func (tr *TestRunner) mergeScriptDeclaredLiveTablesLocked(req *CreateTestRequest, groups []CreateGroupEntry, revisionSource *ManagedTest) error {
	if revisionSource != nil {
		derivedBefore := map[string]bool{}
		for _, group := range revisionSource.Groups {
			for _, use := range group.DeclaredLiveTables {
				if use.Derived {
					derivedBefore[strings.ToLower(strings.TrimSpace(use.Alias))] = true
				}
			}
		}
		if len(derivedBefore) > 0 {
			sourceBindings := map[string]storage.ScenarioDataPoolBinding{}
			for _, binding := range revisionSource.DataPools {
				sourceBindings[strings.ToLower(strings.TrimSpace(binding.Alias))] = binding
			}
			kept := make([]storage.ScenarioDataPoolBinding, 0, len(req.DataPools))
			for _, binding := range req.DataPools {
				key := strings.ToLower(strings.TrimSpace(binding.Alias))
				if source, ok := sourceBindings[key]; ok && derivedBefore[key] && sameLiveTableBinding(binding, source) {
					continue
				}
				kept = append(kept, binding)
			}
			req.DataPools = kept
		}
	}
	sources := make([]scriptLiveTableGroup, len(groups))
	for i, group := range groups {
		script, scriptName, carried := tr.groupSourceScriptLocked(group, revisionSource)
		sources[i] = scriptLiveTableGroup{Index: i, GroupName: effectiveGroupName(group.Name, scriptName, i, len(groups)), ScriptName: scriptName, Script: script, Carried: carried}
	}
	derived, declared, conflicts, err := deriveScriptLiveTableBindings(sources)
	if err != nil {
		return fmt.Errorf("invalid script live tables: %w", err)
	}
	explicit := map[string]storage.ScenarioDataPoolBinding{}
	for _, binding := range req.DataPools {
		explicit[strings.ToLower(strings.TrimSpace(binding.Alias))] = binding
	}
	for _, binding := range derived {
		if _, ok := explicit[strings.ToLower(binding.Alias)]; !ok {
			req.DataPools = append(req.DataPools, binding)
		}
	}
	for _, conflict := range conflicts {
		if _, ok := explicit[strings.ToLower(conflict.Alias)]; ok {
			continue
		}
		return fmt.Errorf("invalid script live tables: %s", conflict.Message)
	}
	live := 0
	for _, binding := range req.DataPools {
		if binding.AccessMode == "live" {
			live++
		}
	}
	if live > maxLiveTablesPerRun {
		return fmt.Errorf("at most %d live tables are supported per run", maxLiveTablesPerRun)
	}
	// Each group's own declaration decides its mark: an explicit binding
	// overrides it unless it is exactly what that group declares (an
	// unresolved declaration is always overridden by one).
	overriddenFor := func(binding storage.ScenarioDataPoolBinding, unresolved bool) bool {
		existing, ok := explicit[strings.ToLower(strings.TrimSpace(binding.Alias))]
		return ok && (unresolved || !sameLiveTableBinding(existing, binding))
	}
	derivedNow := func(alias string) bool {
		_, isExplicit := explicit[strings.ToLower(strings.TrimSpace(alias))]
		return !isExplicit
	}
	for i := range groups {
		groups[i].declaredLiveTables = nil
		for _, declaration := range declared[i] {
			use := declaredLiveTableUse(declaration.Source, overriddenFor(declaration.Binding, declaration.Unresolved != ""))
			use.Derived = declaration.Unresolved == "" && derivedNow(declaration.Binding.Alias)
			groups[i].declaredLiveTables = append(groups[i].declaredLiveTables, use)
		}
		for _, binding := range sources[i].Carried {
			use := DeclaredLiveTableUse{Alias: binding.Alias, Scope: canonicalLiveTableScope(binding.Scope), PoolID: binding.PoolID, PoolName: binding.PoolName, ProjectTableID: binding.ProjectTableID}
			use.Overridden = overriddenFor(binding, false)
			use.Derived = derivedNow(binding.Alias)
			groups[i].declaredLiveTables = append(groups[i].declaredLiveTables, use)
		}
	}
	return nil
}

// mergeDeclaredLiveTableMarks overlays a revision's merge marks on the source
// group's marks by data name, case-insensitively, in source order with new
// names appended. A carried mark lacks the project table's name; the source's
// is kept when the table is the same.
func mergeDeclaredLiveTableMarks(source, merged []DeclaredLiveTableUse) []DeclaredLiveTableUse {
	if len(merged) == 0 {
		return append([]DeclaredLiveTableUse(nil), source...)
	}
	byAlias := make(map[string]DeclaredLiveTableUse, len(merged))
	for _, use := range merged {
		byAlias[strings.ToLower(strings.TrimSpace(use.Alias))] = use
	}
	out := make([]DeclaredLiveTableUse, 0, len(source)+len(merged))
	for _, use := range source {
		key := strings.ToLower(strings.TrimSpace(use.Alias))
		next, ok := byAlias[key]
		if !ok {
			out = append(out, use)
			continue
		}
		if next.ProjectTableName == "" && next.ProjectTableID != "" && next.ProjectTableID == use.ProjectTableID {
			next.ProjectTableName = use.ProjectTableName
		}
		out = append(out, next)
		delete(byAlias, key)
	}
	for _, use := range merged {
		if _, ok := byAlias[strings.ToLower(strings.TrimSpace(use.Alias))]; ok {
			out = append(out, use)
		}
	}
	return out
}

// declaredLiveTableUses is what a compiled group records about its script's
// declarations: the uses test creation merged (with their override marks), or,
// for a compile with no merge (a scenario save, a runtime edit), the stripped
// declarations themselves.
//
// A stripped declaration the merge did not record (a restart rebuild reads the
// library script, which may declare more than the stored test admitted) is
// added unmarked, so the caller can refuse it.
func declaredLiveTableUses(merged []DeclaredLiveTableUse, stripped []dsl.DataSource) []DeclaredLiveTableUse {
	uses := append([]DeclaredLiveTableUse(nil), merged...)
	recorded := map[string]bool{}
	for _, use := range merged {
		recorded[strings.ToLower(use.Alias)] = true
	}
	for _, source := range stripped {
		if !recorded[strings.ToLower(strings.TrimSpace(source.Name))] {
			uses = append(uses, declaredLiveTableUse(source, false))
		}
	}
	return uses
}

func init() {
	importreview.LiveTableDeclarationIssues = liveTableDeclarationIssues
}

// liveTableDeclarationIssues reports, per live_table declaration whose shape
// the DSL accepts, the rule a run binding would refuse it with, labelled like
// the DSL's data source issues. Declarations the DSL already refuses are left
// to its own message.
func liveTableDeclarationIssues(script *dsl.Script) []string {
	if script == nil || !dsl.ScriptHasLiveTableLinks(script) {
		return nil
	}
	dslIssues := dsl.ValidateScriptIssues(&dsl.Script{DataSources: script.DataSources})
	var issues []string
	for i, source := range script.DataSources {
		if !source.IsLiveTableLink() {
			continue
		}
		label := fmt.Sprintf("data_sources[%d] %q: ", i, strings.TrimSpace(source.Name))
		structural := false
		for _, issue := range dslIssues {
			if strings.HasPrefix(issue, label) {
				structural = true
				break
			}
		}
		if structural {
			continue
		}
		if _, err := scriptLiveTableBinding(source); err != nil {
			issues = append(issues, label+err.Error())
		}
	}
	return issues
}
