package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/storage"
)

var replaySandboxSecretReference = regexp.MustCompile(`\{\{\s*secret\.`)

// Isolated replay tables are small: the engine's sandbox caps them.
const (
	replaySandboxMaxTables     = 4
	replaySandboxMaxRows       = 256
	replaySandboxMaxColumns    = 32
	replaySandboxMaxValueBytes = 8 << 10
	// replaySandboxEncodedBytes is the sandbox's limit on all seeds encoded
	// together, less a margin for the list around them.
	replaySandboxEncodedBytes = (64 << 10) - 256
	// replaySandboxSampleReadBytes bounds the rows read from a seed pool
	// before they are trimmed to the sandbox.
	replaySandboxSampleReadBytes = 4 << 20
)

// preparedReplayLiveTables is what a replay or debug session runs with: the
// session's copy of the script without live table declarations, and the
// isolated tables, hand-made or derived from the declarations.
type preparedReplayLiveTables struct {
	Script *dsl.Script
	Seeds  []engine.LiveTableSandboxSeed
	Checks []ReplayPreflightCheck
}

// prepareReplayLiveTables admits a replay's isolated live tables. Sandbox
// data is supplied explicitly by the operator, or derived from the script's
// own live_table declarations: the declared columns, plus for a run table
// seeded from a data pool a bounded sample of that pool's active rows (the
// same read a replay does for a linked data pool). It never reads a run's
// table or a project live table's rows, and cannot acquire a production table
// or finalization capability. A hand-made seed wins over a declaration of the
// same name.
func (s *Server) prepareReplayLiveTables(ctx context.Context, w http.ResponseWriter, script *dsl.Script, seeds []engine.LiveTableSandboxSeed) (preparedReplayLiveTables, bool) {
	out := preparedReplayLiveTables{Script: script, Seeds: seeds}
	aliases, err := dsl.ScriptLiveTableAliases(script)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid live table actions")
		return out, false
	}
	declarations, err := scriptLiveTableBindings(script)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid live table declarations: "+err.Error())
		return out, false
	}
	if len(aliases) == 0 && len(seeds) == 0 && len(declarations) == 0 {
		return out, true
	}
	if !s.requireDomainFeatureForProject(w, script.ProjectID, "data.live_tables") {
		return out, false
	}
	r, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if !requireAuthorizedProjectMatch(w, r, script.ProjectID) {
		return out, false
	}
	if s.authSettingsForRequest().Mode != authModeDev {
		user, _ := AuthenticatedUserFromContext(ctx)
		account, _ := AuthenticatedServiceAccountFromContext(ctx)
		requirement := withServiceAccountScope(viewerProjectAccess(func(*http.Request, storage.Store) (string, int, string) {
			return script.ProjectID, 0, ""
		}), "read")
		if !authorizeAccessRequirement(w, r, s.store, authResolution{User: user, ServiceAccount: account}, requirement) {
			return out, false
		}
	}
	for _, seed := range seeds {
		for _, row := range seed.Rows {
			if row.ID != "" || row.Version != 0 || row.State != "" || row.DeliveryAttempts != 0 {
				writeError(w, http.StatusBadRequest, "sandbox seed rows accept values only; record identities are created per replay")
				return out, false
			}
		}
	}

	handMade := map[string]int{}
	for index, seed := range seeds {
		handMade[strings.ToLower(strings.TrimSpace(seed.Alias))] = index
	}
	effective := append([]engine.LiveTableSandboxSeed(nil), seeds...)

	var toDerive []scriptLiveTableDeclaration
	for _, declaration := range declarations {
		key := strings.ToLower(declaration.Binding.Alias)
		if index, ok := handMade[key]; ok {
			// The author's seed wins, even over a declaration whose data pool
			// or table is not chosen; what it leaves unset follows the
			// declaration.
			seed := &effective[index]
			if strings.TrimSpace(seed.Strategy) == "" {
				seed.Strategy = declaration.Binding.SelectionStrategy
			}
			if options := declaration.Binding.LiveOptions; options != nil {
				if strings.TrimSpace(seed.EmptyPolicy) == "" {
					seed.EmptyPolicy = options.EmptyPolicy
				}
				if seed.WaitMS == 0 && strings.TrimSpace(seed.EmptyPolicy) == options.EmptyPolicy {
					seed.WaitMS = options.WaitMS
				}
				if seed.Profile == "" && options.Profile != "" {
					seed.Profile = livetable.Profile(options.Profile)
				}
			}
			continue
		}
		if declaration.Unresolved != "" {
			what := "data pool"
			if declaration.Unresolved == scriptLiveTableUnresolvedTable {
				what = "project live table"
			}
			writeError(w, http.StatusBadRequest, fmt.Sprintf("live table %q has no %s chosen; choose it in the script editor, or give it an isolated seed in Debug options", declaration.Binding.Alias, what))
			return out, false
		}
		toDerive = append(toDerive, declaration)
	}
	if total := len(effective) + len(toDerive); total > replaySandboxMaxTables {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("a replay supports at most %d isolated live tables; this script needs %d. Use a script shakeout run instead", replaySandboxMaxTables, total))
		return out, false
	}
	tableStepAliases := map[string]bool{}
	for _, alias := range aliases {
		tableStepAliases[strings.ToLower(alias)] = true
	}
	readColumns := map[string][]string{}
	for _, reference := range dsl.ScriptDataReferences(script) {
		key := strings.ToLower(strings.TrimSpace(reference.Alias))
		readColumns[key] = append(append(append([]string(nil), reference.ColumnSpellings...), reference.Columns...), reference.ParameterColumns...)
	}
	// Tables with no rows to sample (empty or project tables) are sized
	// first; the pool-seeded ones share, equally, what is left.
	pooled := 0
	for _, declaration := range toDerive {
		if declaration.Binding.Scope != dsl.LiveTableScopeProject && declaration.Binding.PoolID != "" {
			pooled++
		}
	}
	derive := func(declaration scriptLiveTableDeclaration, share int) bool {
		seed, check, err := s.deriveReplayLiveTableSeed(ctx, script.ProjectID, declaration, readColumns[strings.ToLower(declaration.Binding.Alias)], tableStepAliases[strings.ToLower(declaration.Binding.Alias)], share)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errReplayLiveTableUnreadable) {
				status = http.StatusServiceUnavailable
			}
			writeError(w, status, err.Error())
			return false
		}
		effective = append(effective, seed)
		out.Checks = append(out.Checks, check)
		return true
	}
	for _, declaration := range toDerive {
		if declaration.Binding.Scope == dsl.LiveTableScopeProject || declaration.Binding.PoolID == "" {
			if !derive(declaration, replaySandboxEncodedBytes) {
				return out, false
			}
		}
	}
	if pooled > 0 {
		used := 0
		if encoded, err := json.Marshal(effective); err == nil {
			used = len(encoded)
		}
		byteShare := max(replaySandboxEncodedBytes-used, 0) / pooled
		for _, declaration := range toDerive {
			if declaration.Binding.Scope != dsl.LiveTableScopeProject && declaration.Binding.PoolID != "" {
				if !derive(declaration, byteShare) {
					return out, false
				}
			}
		}
	}

	// The session's script copy never carries a declaration: the engine
	// refuses a live alias that collides with a static data source.
	stripped := *script
	stripped.DataSources, _ = stripDeclaredLiveTables(script.DataSources)
	out.Script = &stripped
	out.Seeds = effective

	supplied := map[string]bool{}
	for _, seed := range effective {
		supplied[strings.ToLower(strings.TrimSpace(seed.Alias))] = true
	}
	for _, alias := range aliases {
		if !supplied[strings.ToLower(alias)] {
			writeError(w, http.StatusBadRequest, "configure isolated live table seeds in Debug options before replaying")
			return out, false
		}
	}
	for _, seed := range effective {
		for _, row := range seed.Rows {
			for _, value := range row.Values {
				if replaySandboxSecretReference.MatchString(value) {
					writeError(w, http.StatusBadRequest, "managed secrets cannot seed isolated live tables")
					return out, false
				}
			}
		}
	}
	if err := engine.ValidateLiveTableSandboxSeeds(out.Script, effective); err != nil {
		// Validation errors describe structure and limits; never include rows.
		writeError(w, http.StatusBadRequest, "invalid isolated live table seeds: "+err.Error())
		return out, false
	}
	w.Header().Set("Cache-Control", "no-store")
	return out, true
}

// errReplayLiveTableUnreadable is a store failure while deriving a seed.
var errReplayLiveTableUnreadable = errors.New("live table data could not be read for the replay; try again")

// deriveReplayLiveTableSeed builds the isolated table a replay runs for one
// declaration:
//
//   - a run table that starts empty: the declared columns, no rows;
//   - a run table seeded from a data pool: the declared columns and those the
//     script reads (or, when it names none, the pool's), and the pool's first
//     active rows (values only, keys trimmed) — as many as fit the sandbox's
//     own limits within this table's share of the encoded size, at most 256;
//   - a project live table: the definition's columns and profile, no rows.
//     The table's instance is never opened.
func (s *Server) deriveReplayLiveTableSeed(ctx context.Context, projectID string, declaration scriptLiveTableDeclaration, readColumns []string, tableSteps bool, byteShare int) (engine.LiveTableSandboxSeed, ReplayPreflightCheck, error) {
	binding := declaration.Binding
	alias := binding.Alias
	seed := engine.LiveTableSandboxSeed{Alias: alias, Strategy: binding.SelectionStrategy}
	if binding.LiveOptions != nil {
		seed.EmptyPolicy = binding.LiveOptions.EmptyPolicy
		seed.WaitMS = binding.LiveOptions.WaitMS
		seed.Profile = livetable.Profile(binding.LiveOptions.Profile)
	}
	check := ReplayPreflightCheck{ID: "live-table:" + alias, Label: fmt.Sprintf("Live table %q", alias), Status: "pass"}
	tooWide := func(columns int) error {
		return fmt.Errorf("live table %q has %d columns; a replay's isolated table holds at most %d", alias, columns, replaySandboxMaxColumns)
	}

	if binding.Scope == dsl.LiveTableScopeProject {
		tables, ok := s.store.(storage.ProjectLiveTableStore)
		if !ok {
			return seed, check, errReplayLiveTableUnreadable
		}
		lookupCtx, cancel := context.WithTimeout(ctx, projectLiveTableServiceTimeout)
		table, err := tables.GetProjectLiveTable(lookupCtx, normalizeProjectID(projectID), binding.ProjectTableID)
		cancel()
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("project live table could not be read for replay", "table_id", binding.ProjectTableID, "error", err)
			return seed, check, errReplayLiveTableUnreadable
		}
		if err != nil || table == nil {
			return seed, check, fmt.Errorf("live table %q links %q, which is not a project live table in this project", alias, binding.ProjectTableID)
		}
		seed.Profile = livetable.Profile(table.Config.Profile)
		seed.Columns = append([]string(nil), table.Config.Columns...)
		if len(seed.Columns) > replaySandboxMaxColumns {
			return seed, check, tooWide(len(seed.Columns))
		}
		check.Detail = fmt.Sprintf("Isolated empty table with the columns of the project live table %q; its rows are never read.", table.Name)
		return seed, check, nil
	}

	declared := []string(nil)
	if binding.LiveOptions != nil {
		declared = binding.LiveOptions.Columns
	}
	if binding.PoolID == "" {
		seed.Columns = append([]string(nil), declared...)
		if len(seed.Columns) > replaySandboxMaxColumns {
			return seed, check, tooWide(len(seed.Columns))
		}
		check.Detail = "Isolated empty table with the declared columns."
		return seed, check, nil
	}

	var store dataPoolPersistence
	if s.store != nil {
		store = s.store
	}
	if store == nil {
		return seed, check, errReplayLiveTableUnreadable
	}
	pool, err := store.GetDataPool(binding.PoolID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("seed data pool could not be read for replay", "pool_id", binding.PoolID, "error", err)
		return seed, check, errReplayLiveTableUnreadable
	}
	sampleFailure := func(reason string) error {
		return fmt.Errorf("live table %q: its data pool could not be sampled: %s", alias, reason)
	}
	if pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
		return seed, check, sampleFailure("the data pool is not in this project")
	}
	if pool.ArchivedAt != nil {
		return seed, check, sampleFailure("the data pool is archived")
	}
	// The read is bounded by the sandbox's row cap and a byte budget on whole
	// rows; the fit below trims to the columns kept and the sandbox's limits.
	rows, _, _, _, err := replayDataPoolSampleWithScan(store, binding.PoolID, replaySandboxMaxRows, replaySandboxSampleReadBytes)
	if err != nil {
		slog.Warn("seed data pool rows could not be read for replay", "pool_id", binding.PoolID, "error", err)
		return seed, check, errReplayLiveTableUnreadable
	}

	// The columns: declared and read ones first; the pool's own only when the
	// script names none, so a wide pool still fits.
	var columns []string
	known := map[string]bool{}
	addColumn := func(column string) {
		column = strings.TrimSpace(column)
		if column != "" && !known[column] {
			known[column] = true
			columns = append(columns, column)
		}
	}
	for _, column := range declared {
		addColumn(column)
	}
	for _, column := range readColumns {
		addColumn(column)
	}
	if len(columns) > replaySandboxMaxColumns {
		return seed, check, tooWide(len(columns))
	}
	// Then the pool's own columns, as far as the cap allows, when table steps
	// may write or match them (values, expected, columns) or the script names
	// none; otherwise fewer columns leave room for more rows.
	if tableSteps || len(columns) == 0 {
		poolColumns := append([]string(nil), pool.Columns...)
		var extra []string
		for _, row := range rows {
			for key := range row.Data {
				extra = append(extra, strings.TrimSpace(key))
			}
		}
		sort.Strings(extra)
		for _, column := range append(poolColumns, extra...) {
			if len(columns) >= replaySandboxMaxColumns {
				break
			}
			addColumn(column)
		}
	}
	if len(columns) == 0 {
		return seed, check, sampleFailure("the data pool has no columns")
	}
	keep := map[string]bool{}
	for _, column := range columns {
		keep[column] = true
	}
	sampled := make([]livetable.Row, 0, len(rows))
	truncatedValue := false
	for _, row := range rows {
		values := map[string]string{}
		tooLarge := false
		for key, value := range row.Data {
			key = strings.TrimSpace(key)
			if !keep[key] {
				continue
			}
			text := fmt.Sprint(value)
			if len(text) > replaySandboxMaxValueBytes {
				tooLarge = true
				break
			}
			values[key] = text
		}
		if tooLarge {
			truncatedValue = true
			break
		}
		sampled = append(sampled, livetable.Row{Values: values})
	}
	seed.Columns = columns
	// As many rows as the sandbox itself accepts (its row, field and byte
	// budgets) within this table's share of the encoded size.
	fits := func(n int) bool {
		candidate := seed
		candidate.Rows = sampled[:n]
		encoded, err := json.Marshal(candidate)
		if err != nil || len(encoded) > byteShare {
			return false
		}
		_, _, _, err = engine.NewLiveTableSandbox([]engine.LiveTableSandboxSeed{candidate})
		return err == nil
	}
	if !fits(0) {
		emptySeed := seed
		emptySeed.Rows = nil
		emptySize := 0
		if encoded, err := json.Marshal(emptySeed); err == nil {
			emptySize = len(encoded)
		}
		if byteShare < emptySize {
			return seed, check, sampleFailure("the isolated seeds given in Debug options leave no room for it; remove or shorten them")
		}
		return seed, check, sampleFailure("its columns alone do not fit a replay's isolated table")
	}
	low, high := 0, len(sampled)
	for low < high {
		mid := (low + high + 1) / 2
		if fits(mid) {
			low = mid
		} else {
			high = mid - 1
		}
	}
	seed.Rows = sampled[:low]
	total := len(rows)
	if counter, ok := store.(interface{ CountActiveDataPoolRows(string) (int, error) }); ok {
		if count, countErr := counter.CountActiveDataPoolRows(binding.PoolID); countErr == nil {
			total = max(count, len(rows))
		}
	}
	check.Detail = fmt.Sprintf("Isolated copy with %d of %d rows from the data pool %q.", len(seed.Rows), total, pool.Name)
	switch {
	case len(seed.Rows) == 0 && total > 0:
		check.Status = "warn"
		check.Detail = fmt.Sprintf("Isolated empty table: no row of the data pool %q fits a replay's isolated table.", pool.Name)
	case truncatedValue:
		check.Status = "warn"
		check.Detail += " The sample stops at a row holding a value larger than 8 KiB."
	}
	return seed, check, nil
}
