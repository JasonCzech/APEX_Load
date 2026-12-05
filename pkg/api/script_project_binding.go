package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/contentcontract"
	"github.com/jasonczech/apexload/pkg/internal/importreview"
	"github.com/jasonczech/apexload/pkg/storage"
)

func bindDraftScriptProject(script *dsl.Script, projectID string) error {
	if script == nil {
		return nil
	}
	requestProjectID := strings.TrimSpace(projectID)
	scriptProjectID := strings.TrimSpace(script.ProjectID)
	if requestProjectID != "" && scriptProjectID != "" && normalizeProjectID(requestProjectID) != normalizeProjectID(scriptProjectID) {
		return fmt.Errorf("project_id does not match script.project_id")
	}
	if requestProjectID != "" {
		script.ProjectID = normalizeProjectID(requestProjectID)
		return nil
	}
	script.ProjectID = normalizeProjectID(scriptProjectID)
	return nil
}

func bindStoredScriptProject(script *dsl.Script, storedProjectID string, projectID string) error {
	if script == nil {
		return nil
	}
	boundProjectID := normalizeProjectID(strings.TrimSpace(storedProjectID))
	requestProjectID := strings.TrimSpace(projectID)
	scriptProjectID := strings.TrimSpace(script.ProjectID)
	if requestProjectID != "" && normalizeProjectID(requestProjectID) != boundProjectID {
		return fmt.Errorf("project_id does not match stored script project")
	}
	if scriptProjectID != "" && normalizeProjectID(scriptProjectID) != boundProjectID {
		return fmt.Errorf("script.project_id does not match stored script project")
	}
	script.ProjectID = boundProjectID
	return nil
}

// validateScriptFolderProject keeps the folder relationship inside the same
// authorization boundary as the script. Route-level resolution is not enough:
// update payloads can carry a folder_id that is different from the resource
// used by middleware, and global callers do not receive a bound-project value.
func validateScriptFolderProject(store storage.Store, script *dsl.Script) error {
	if store == nil || script == nil || script.FolderID == nil {
		return nil
	}
	folderID := strings.TrimSpace(*script.FolderID)
	if folderID == "" {
		return fmt.Errorf("folder_id must be a non-empty string or null")
	}
	folder, err := store.GetFolder(folderID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("script folder not found")
		}
		return fmt.Errorf("load script folder: %w", err)
	}
	if normalizeProjectID(folder.ProjectID) != normalizeProjectID(script.ProjectID) {
		return fmt.Errorf("script folder belongs to a different project")
	}
	return nil
}

// reconcileProjectIDCandidates returns the common normalized project for all
// non-empty candidates. Callers provide IDs derived from request fields and
// referenced stored objects; a mismatch must be rejected before any referenced
// content is read or promoted.
func reconcileProjectIDCandidates(candidates ...string) (string, error) {
	projectID := ""
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		candidate = normalizeProjectID(candidate)
		if projectID != "" && candidate != projectID {
			return "", fmt.Errorf("referenced resources belong to different projects")
		}
		projectID = candidate
	}
	return projectID, nil
}

// validateScriptPlacement checks what a script points at in its project
// before it is written: its folder, its linked data pools (including live
// table seeds) and its live table declarations.
func validateScriptPlacement(store storage.Store, script *dsl.Script) error {
	if err := validateScriptFolderProject(store, script); err != nil {
		return err
	}
	if err := validateScriptDataPoolLinks(store, script); err != nil {
		return err
	}
	return validateScriptLiveTableLinks(store, script)
}

// dataPoolGetter reads one data pool; storage.Store and the runner's data pool
// store both provide it.
type dataPoolGetter interface {
	GetDataPool(id string) (*storage.SharedDataPool, error)
}

// errDataPoolLinkLookup says a linked data pool could not be read, so the
// link could not be checked. It is a server problem, not a bad request.
var errDataPoolLinkLookup = errors.New("linked data pools could not be checked; try again")

// writeScriptPlacementError answers a validateScriptPlacement failure: 503
// when a linked data pool could not be read, 400 for a bad folder or link.
func writeScriptPlacementError(w http.ResponseWriter, err error) {
	if errors.Is(err, errDataPoolLinkLookup) {
		writeError(w, http.StatusServiceUnavailable, errDataPoolLinkLookup.Error())
		return
	}
	if errors.Is(err, errLiveTableLinkLookup) {
		writeError(w, http.StatusServiceUnavailable, errLiveTableLinkLookup.Error())
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

// validateScriptDataPoolLinks refuses, before a script write, a data_pool
// source naming a data pool outside the script's project. Storage repeats the
// check under the project lock; this one answers with a clear 400 first.
func validateScriptDataPoolLinks(store dataPoolGetter, script *dsl.Script) error {
	if store == nil || script == nil {
		return nil
	}
	checked := map[string]bool{}
	for _, source := range script.DataSources {
		poolID := strings.TrimSpace(source.PoolID)
		if !source.ReferencesDataPool() || poolID == "" || checked[poolID] {
			continue
		}
		checked[poolID] = true
		pool, err := store.GetDataPool(poolID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("linked data pool lookup failed", "pool_id", poolID, "error", err)
			return errDataPoolLinkLookup
		}
		if pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(script.ProjectID) {
			return fmt.Errorf("data source %q links %q, which is not a data pool in this project", strings.TrimSpace(source.Name), poolID)
		}
	}
	return nil
}

// dataPoolProjectLister lists one project's data pools; the SQLite and
// Postgres stores provide it. Without it, relinking reads every data pool.
type dataPoolProjectLister interface {
	ListDataPoolsForProject(includeArchived bool, projectID string) ([]*storage.SharedDataPool, error)
}

// dataPoolLister lists every data pool; storage.Store provides it.
type dataPoolLister interface {
	ListDataPools(includeArchived bool) ([]*storage.SharedDataPool, error)
}

// activeDataPoolsByName returns a lookup of the script project's active data
// pools by trimmed, case-folded name, read once. Its second answer is false
// when the store cannot list data pools or the list fails: relinking by name
// is then skipped.
func activeDataPoolsByName(store dataPoolGetter, projectID string) func(name string) ([]*storage.SharedDataPool, bool) {
	var byName map[string][]*storage.SharedDataPool
	loaded := false
	return func(name string) ([]*storage.SharedDataPool, bool) {
		if !loaded {
			loaded = true
			var pools []*storage.SharedDataPool
			var err error
			switch lister := store.(type) {
			case dataPoolProjectLister:
				pools, err = lister.ListDataPoolsForProject(false, projectID)
			case dataPoolLister:
				pools, err = lister.ListDataPools(false)
			default:
				return nil, false
			}
			if err != nil {
				slog.Warn("data pools could not be listed to relink an arriving script", "project_id", projectID, "error", err)
				return nil, false
			}
			byName = map[string][]*storage.SharedDataPool{}
			for _, pool := range pools {
				if pool == nil || pool.ArchivedAt != nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(pool.Name))
				byName[key] = append(byName[key], pool)
			}
		}
		if byName == nil {
			return nil, false
		}
		return byName[strings.ToLower(strings.TrimSpace(name))], true
	}
}

// clearUnresolvedDataPoolLinks clears the pool_id of every link that is not a
// data pool in the script's project, keeping pool_name. Used where a script
// arrives from elsewhere (a library import, a GitHub sync), so the link can be
// chosen again instead of refusing the import. An arriving pool_id that is a
// data pool of the script's project wins and is kept as it arrives. When it
// is not (or cannot be checked now), or the link arrives unresolved, and the
// arriving script updates prior, the link prior has for the same dataset is
// used instead, unless that data pool is known to be gone from the project:
// the author chose it here, and the library hash ignores pool ids, so the
// update is not a local change and must not undo that choice. An id that
// cannot be checked, with no prior link for the dataset, is kept so the save
// reports the failure. Otherwise a link whose data pool name matches exactly
// one active data pool of this project links it. It returns a warning for
// each link left to be chosen again.
//
// It also relinks the script's live table declarations; see
// clearUnresolvedLiveTableLinks.
func clearUnresolvedDataPoolLinks(store dataPoolGetter, script, prior *dsl.Script) []string {
	warnings := clearUnresolvedPoolLinks(store, script, prior)
	return append(warnings, clearUnresolvedLiveTableLinks(store, script, prior)...)
}

// clearUnresolvedPoolLinks is clearUnresolvedDataPoolLinks for data pool
// references only: data pool links and live table seed pools.
func clearUnresolvedPoolLinks(store dataPoolGetter, script, prior *dsl.Script) []string {
	if store == nil || script == nil || !dsl.ScriptReferencesDataPools(script) {
		return nil
	}
	byName := activeDataPoolsByName(store, script.ProjectID)
	var warnings []string
	resolves := func(poolID string) (bool, bool) {
		pool, err := store.GetDataPool(poolID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, false
		}
		return pool != nil && normalizeProjectID(pool.ProjectID) == normalizeProjectID(script.ProjectID), true
	}
	priorLinks := map[string]dsl.DataSource{}
	if prior != nil {
		for _, source := range prior.DataSources {
			if poolID := strings.TrimSpace(source.PoolID); source.ReferencesDataPool() && poolID != "" {
				priorLinks[strings.ToLower(strings.TrimSpace(source.Name))] = source
			}
		}
	}
	for i := range script.DataSources {
		source := &script.DataSources[i]
		if !source.ReferencesDataPool() {
			continue
		}
		// An arriving link that resolves here is kept. One that does not, or one
		// that arrives unresolved, takes the link chosen in this project, if any.
		chosen, hasChosen := priorLinks[strings.ToLower(strings.TrimSpace(source.Name))]
		if poolID := strings.TrimSpace(source.PoolID); poolID != "" {
			ok, known := resolves(poolID)
			if ok {
				continue
			}
			if !known && !hasChosen {
				// Unknown, not missing, and nothing chosen here: keep the id so the
				// save reports the failure.
				continue
			}
		}
		source.PoolID = ""
		if hasChosen {
			// A choice that cannot be checked now is kept: the storage check
			// under the project lock decides, rather than erasing it silently.
			if chosenOK, chosenKnown := resolves(chosen.PoolID); chosenOK || !chosenKnown {
				source.PoolID = chosen.PoolID
				source.PoolName = chosen.PoolName
				if source.IsDataPoolLink() && chosen.IsDataPoolLink() {
					// A data pool link's columns cache the pool's; a live table's
					// columns are authored and stay.
					source.Columns = append([]string(nil), chosen.Columns...)
				}
				continue
			}
		}
		name := strings.TrimSpace(source.PoolName)
		if name != "" {
			// The data pool of the same name in this project, when only one has it.
			matches, listed := byName(name)
			switch {
			case !listed:
				warnings = append(warnings, fmt.Sprintf("dataset %q links the data pool %q, and this project's data pools could not be read to find it; choose its data pool again in the script editor", strings.TrimSpace(source.Name), name))
			case len(matches) == 1:
				// The link takes the data pool it now names, as the editor saves a
				// link; the library hash ignores all three, so re-imports agree.
				source.PoolID = matches[0].ID
				source.PoolName = matches[0].Name
				if source.IsDataPoolLink() {
					source.Columns = relinkedDataPoolColumns(store, matches[0])
				}
				continue
			case len(matches) == 0:
				warnings = append(warnings, fmt.Sprintf("dataset %q links the data pool %q, which this project does not have; choose its data pool again in the script editor", strings.TrimSpace(source.Name), name))
			default:
				warnings = append(warnings, fmt.Sprintf("dataset %q links the data pool %q, and %d data pools of this project have that name; choose one in the script editor", strings.TrimSpace(source.Name), name, len(matches)))
			}
		} else {
			warnings = append(warnings, fmt.Sprintf("dataset %q links a data pool with no name; choose its data pool again in the script editor", strings.TrimSpace(source.Name)))
		}
		if strings.TrimSpace(source.PoolName) == "" {
			// Keep the link valid: an unresolved link needs a name to show.
			source.PoolName = source.Name
		}
	}
	return warnings
}

// relinkImportedDataPoolLinks applies clearUnresolvedDataPoolLinks to an
// imported draft already bound to its project. A draft that updates a stored
// script keeps the links that script chose here for the same datasets. The
// imported script shows any link left to choose again in the editor.
func (s *Server) relinkImportedDataPoolLinks(draft *dsl.Script, target *importUpdateTarget) []string {
	var prior *dsl.Script
	if target != nil && s.runner != nil {
		// The id must name the script itself, not a script whose reference key
		// it happens to spell.
		if existing, ok := s.runner.GetScript(target.ScriptID); ok && existing != nil && existing.Script != nil &&
			existing.ID == strings.TrimSpace(target.ScriptID) &&
			normalizeProjectID(existing.Script.ProjectID) == normalizeProjectID(draft.ProjectID) {
			prior = existing.Script
		}
	}
	return clearUnresolvedDataPoolLinks(s.store, draft, prior)
}

// importLinkOperation is the save operation an import draft is relinked for.
type importLinkOperation struct {
	// identity is a server-owned identity of the operation, stable across its
	// retries (a receipt id); empty when the save has none.
	identity string
	// scriptID is the script a create writes (its planned id); an update
	// writes its target.
	scriptID string
	// retry is set when an earlier attempt of the operation may have written.
	retry bool
}

// importLinkOperationFor is the operation an import batch attempt relinks
// for: its receipt, when the store keeps one.
func importLinkOperationFor(attempt *directImportAttempt, scriptID string) importLinkOperation {
	if attempt == nil || attempt.receipt == nil || strings.TrimSpace(attempt.receipt.ID) == "" {
		return importLinkOperation{scriptID: scriptID}
	}
	return importLinkOperation{identity: "direct-import-receipt:" + attempt.receipt.ID, scriptID: scriptID, retry: !attempt.created}
}

// importLinkWriteMetadataKey records, on a script an import operation wrote,
// a digest of that operation and the data pool links it wrote. It is the proof
// a retry of the operation needs before it restores those links: a script
// someone else changed, a write the operation put back, or a script the
// operation never wrote does not carry it with links that match.
const importLinkWriteMetadataKey = contentcontract.ImportDataPoolLinkWriteMetadataKey

// importLinkWriteDigest binds an operation, the script it writes and that
// script's data pool links (name, data pool, name shown, columns, strategy).
//
// The links are digested as storage reads them back (JSON round-tripped, an
// empty list the same as none), so a link written as `"columns": []` proves
// itself once stored.
func importLinkWriteDigest(identity, scriptID string, script *dsl.Script) string {
	type link struct {
		Name     string   `json:"name"`
		PoolID   string   `json:"pool_id"`
		PoolName string   `json:"pool_name"`
		Columns  []string `json:"columns,omitempty"`
		Strategy string   `json:"strategy"`
		// A live table declaration's project-local choices, which arrival
		// relinking may write.
		ProjectTableID   string `json:"project_table_id,omitempty"`
		ProjectTableName string `json:"project_table_name,omitempty"`
		EndMode          string `json:"end_mode,omitempty"`
		OutputPoolName   string `json:"output_pool_name,omitempty"`
	}
	stored := script.DataSources
	if encoded, err := json.Marshal(script.DataSources); err == nil {
		var decoded []dsl.DataSource
		if json.Unmarshal(encoded, &decoded) == nil {
			stored = decoded
		}
	}
	var links []link
	for _, source := range stored {
		if source.ReferencesDataPool() || source.IsLiveTableLink() {
			entry := link{Name: strings.ToLower(strings.TrimSpace(source.Name)), PoolID: source.PoolID, PoolName: source.PoolName, Columns: source.Columns, Strategy: source.Strategy}
			if source.IsLiveTableLink() && source.LiveTable != nil {
				entry.ProjectTableID, entry.ProjectTableName = source.LiveTable.ProjectTableID, source.LiveTable.ProjectTableName
				entry.EndMode, entry.OutputPoolName = source.LiveTable.EndMode, source.LiveTable.OutputPoolName
			}
			links = append(links, entry)
		}
	}
	encoded, _ := json.Marshal(links)
	sum := sha256.Sum256([]byte("apexload:import-data-pool-link-write:v1\x00" + identity + "\x00" + strings.TrimSpace(scriptID) + "\x00" + string(encoded)))
	return hex.EncodeToString(sum[:])
}

var stripImportLinkWrite = importreview.StripImportDataPoolLinkWrite

// withoutImportLinkWrite is script for a file, bundle or draft that leaves
// this controller: a copy without an import's record of the links it wrote,
// or script itself when it has none. The stored script is never changed.
func withoutImportLinkWrite(script *dsl.Script) *dsl.Script {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil {
		return script
	}
	if _, recorded := script.Metadata.Import.Preserved[importLinkWriteMetadataKey]; !recorded {
		return script
	}
	copied := cloneScriptDefinition(script)
	stripImportLinkWrite(copied)
	return copied
}

// importLinkWriteProven reports whether this operation wrote the stored
// script's data pool links and nothing has changed them since.
func importLinkWriteProven(op importLinkOperation, scriptID string, stored *dsl.Script) bool {
	if op.identity == "" || stored == nil || stored.Metadata == nil || stored.Metadata.Import == nil {
		return false
	}
	recorded, _ := stored.Metadata.Import.Preserved[importLinkWriteMetadataKey].(string)
	return recorded != "" && recorded == importLinkWriteDigest(op.identity, scriptID, stored)
}

// relinkImportDraft relinks one import draft before it is stored. A draft
// that updates a stored script keeps that script's choices.
//
// A retry of an operation (the caller has fenced the earlier attempt's
// adoption) restores, for each dataset, the link the earlier attempt wrote,
// resolved or still to choose, so the retry stores what that attempt did
// whatever happened to data pools since. It does so only with proof: the
// stored script carries this operation's record of the links it wrote, and
// they are unchanged. Otherwise (the attempt never wrote, its write was put
// back, or someone changed the script since) the draft is relinked as a first
// attempt and the save's own checks decide. Every attempt of an operation
// records the links it writes for its retries.
func (s *Server) relinkImportDraft(draft *dsl.Script, target *importUpdateTarget, op importLinkOperation) []string {
	if draft == nil {
		return nil
	}
	// The record is server-owned: an arriving draft never nominates one.
	stripImportLinkWrite(draft)
	scriptID := strings.TrimSpace(op.scriptID)
	if target != nil {
		scriptID = strings.TrimSpace(target.ScriptID)
	}
	var warnings []string
	restored := false
	if op.retry && op.identity != "" && scriptID != "" {
		if stored := s.storedImportScriptInProject(scriptID, draft.ProjectID); stored != nil && importLinkWriteProven(op, scriptID, stored) {
			warnings = restoreRecoveredDataPoolLinks(s.store, draft, stored)
			restored = true
		}
	}
	if !restored {
		warnings = s.relinkImportedDataPoolLinks(draft, target)
	}
	if op.identity != "" && scriptID != "" && (dsl.ScriptReferencesDataPools(draft) || dsl.ScriptHasLiveTableLinks(draft)) {
		source := ""
		if draft.Metadata != nil && draft.Metadata.Import != nil {
			source = draft.Metadata.Import.Source
		}
		ensureScriptImportPreserved(draft, source)[importLinkWriteMetadataKey] = importLinkWriteDigest(op.identity, scriptID, draft)
	}
	return warnings
}

// storedImportScriptInProject is the durable script with exactly this id in
// projectID, or nil. It reads storage, not the cache, and includes a script a
// pending import receipt still holds; an id that spells another script's
// reference key does not match.
func (s *Server) storedImportScriptInProject(id, projectID string) *dsl.Script {
	id = strings.TrimSpace(id)
	if s == nil || s.runner == nil || id == "" {
		return nil
	}
	existing, ok, err := s.runner.getScriptDurableIncludingPending(id)
	if err != nil || !ok || existing == nil || existing.Script == nil || existing.ID != id ||
		normalizeProjectID(existing.Script.ProjectID) != normalizeProjectID(projectID) {
		return nil
	}
	return existing.Script
}

// relinkedImportRecoveryRequest is a create-only batch's request drafts as
// the first attempt stored them: relinked for the same operation, at their
// planned ids. Early recovery compares the stored scripts against it; the
// request digest stays on the drafts as submitted.
func (s *Server) relinkedImportRecoveryRequest(requestScripts []*dsl.Script, plannedIDs []string, attempt *directImportAttempt) []*dsl.Script {
	relinked := make([]*dsl.Script, len(requestScripts))
	for index, script := range requestScripts {
		relinked[index] = cloneScriptDefinition(script)
		if relinked[index] != nil {
			plannedID := ""
			if index < len(plannedIDs) {
				plannedID = plannedIDs[index]
			}
			s.relinkImportDraft(relinked[index], nil, importLinkOperationFor(attempt, plannedID))
		}
	}
	return relinked
}

// restoreRecoveredDataPoolLinks gives each link of an arriving draft the link
// the already-stored script holds for the same dataset, resolved or still to
// be chosen, so a retry of a lost response stores what the first attempt did.
// A link the stored script lacks is relinked as an arriving one. It returns a
// warning for each link left to choose again.
func restoreRecoveredDataPoolLinks(store dataPoolGetter, draft, stored *dsl.Script) []string {
	if draft == nil {
		return nil
	}
	restoreRecoveredLiveTableChoices(draft, stored)
	if !dsl.ScriptReferencesDataPools(draft) {
		return clearUnresolvedLiveTableLinks(store, draft, stored)
	}
	storedLinks := map[string]dsl.DataSource{}
	if stored != nil {
		for _, source := range stored.DataSources {
			if source.ReferencesDataPool() {
				storedLinks[strings.ToLower(strings.TrimSpace(source.Name))] = source
			}
		}
	}
	var unmatched []int
	for i := range draft.DataSources {
		source := &draft.DataSources[i]
		if !source.ReferencesDataPool() {
			continue
		}
		chosen, ok := storedLinks[strings.ToLower(strings.TrimSpace(source.Name))]
		if !ok {
			unmatched = append(unmatched, i)
			continue
		}
		source.PoolID = chosen.PoolID
		source.PoolName = chosen.PoolName
		if source.IsDataPoolLink() && chosen.IsDataPoolLink() {
			source.Columns = append([]string(nil), chosen.Columns...)
		}
	}
	var warnings []string
	if len(unmatched) > 0 {
		rest := &dsl.Script{ProjectID: draft.ProjectID}
		for _, i := range unmatched {
			rest.DataSources = append(rest.DataSources, draft.DataSources[i])
		}
		warnings = clearUnresolvedPoolLinks(store, rest, stored)
		for k, i := range unmatched {
			draft.DataSources[i] = rest.DataSources[k]
		}
	}
	// Restored links the stored script still has to choose are named too.
	for _, source := range draft.DataSources {
		if source.ReferencesDataPool() && strings.TrimSpace(source.PoolID) == "" {
			if _, restored := storedLinks[strings.ToLower(strings.TrimSpace(source.Name))]; restored {
				warnings = append(warnings, unresolvedDataPoolLinkWarning(source))
			}
		}
	}
	return append(warnings, clearUnresolvedLiveTableLinks(store, draft, stored)...)
}

// unresolvedDataPoolLinkWarning names a stored link whose data pool must be
// chosen again, when the reason it was left so is no longer known.
func unresolvedDataPoolLinkWarning(source dsl.DataSource) string {
	name := strings.TrimSpace(source.PoolName)
	if name == "" {
		name = strings.TrimSpace(source.Name)
	}
	return fmt.Sprintf("dataset %q links the data pool %q, which is not chosen in this project yet; choose its data pool again in the script editor", strings.TrimSpace(source.Name), name)
}

// storedScriptsDataPoolLinkWarnings names, per script, each link a stored
// import left to choose again: the warnings a replayed or recovered import
// answers with, since the first attempt's reasons were not kept.
func storedScriptsDataPoolLinkWarnings(stored []*StoredScript) []string {
	return flattenImportWarnings(importBatchScriptWarnings(stored, nil))
}

// unresolvedDataPoolLinkWarnings names each link of a stored script whose
// data pool is still to be chosen, unprefixed.
func unresolvedDataPoolLinkWarnings(script *StoredScript) []string {
	if script == nil || script.Script == nil {
		return nil
	}
	var warnings []string
	for _, source := range script.Script.DataSources {
		if source.ReferencesDataPool() && strings.TrimSpace(source.PoolID) == "" {
			warnings = append(warnings, unresolvedDataPoolLinkWarning(source))
		}
		if source.ReferencesProjectLiveTable() && (source.LiveTable == nil || strings.TrimSpace(source.LiveTable.ProjectTableID) == "") {
			hint := strings.TrimSpace(source.Name)
			if source.LiveTable != nil && strings.TrimSpace(source.LiveTable.ProjectTableName) != "" {
				hint = strings.TrimSpace(source.LiveTable.ProjectTableName)
			}
			warnings = append(warnings, fmt.Sprintf("Live table %q: choose its project live table again (%q is not chosen in this project yet).", strings.TrimSpace(source.Name), hint))
		}
	}
	return warnings
}

// restoreRecoveredLiveTableChoices gives each live table declaration of an
// arriving draft the project-local choices the already-stored script holds for
// the same dataset (its project live table and how its rows are saved), so a
// retry of a lost response stores what the first attempt did, as pool links
// are restored.
func restoreRecoveredLiveTableChoices(draft, stored *dsl.Script) {
	if draft == nil || stored == nil {
		return
	}
	storedLinks := map[string]dsl.LiveTableLink{}
	for _, source := range stored.DataSources {
		if source.IsLiveTableLink() && source.LiveTable != nil {
			storedLinks[strings.ToLower(strings.TrimSpace(source.Name))] = *source.LiveTable
		}
	}
	for i := range draft.DataSources {
		source := &draft.DataSources[i]
		chosen, ok := storedLinks[strings.ToLower(strings.TrimSpace(source.Name))]
		if !source.IsLiveTableLink() || source.LiveTable == nil || !ok {
			continue
		}
		link := *source.LiveTable
		if source.ReferencesProjectLiveTable() {
			link.ProjectTableID, link.ProjectTableName = chosen.ProjectTableID, chosen.ProjectTableName
		}
		link.EndMode, link.OutputPoolName = chosen.EndMode, chosen.OutputPoolName
		source.LiveTable = &link
	}
}

// scriptLinkWarnings prefixes each link warning with the script it is in, as
// library pulls report them.
func scriptLinkWarnings(scriptName string, warnings []string) []string {
	if len(warnings) == 0 {
		return nil
	}
	prefixed := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		prefixed = append(prefixed, fmt.Sprintf("script %q: %s", strings.TrimSpace(scriptName), warning))
	}
	return prefixed
}

// dataPoolRowPageReader reads a bounded page of a data pool's rows; the SQLite
// and Postgres stores provide it.
type dataPoolRowPageReader interface {
	ListDataPoolRowsPage(poolID string, limit, offset int) ([]*storage.SharedDataPoolRow, error)
}

// dataPoolRowReader reads every row of a data pool.
type dataPoolRowReader interface {
	ListDataPoolRows(poolID string) ([]*storage.SharedDataPoolRow, error)
}

// relinkColumnSampleRows bounds the rows read to learn a relinked data pool's
// columns, as the editor's column sample does.
const relinkColumnSampleRows = 1000

// relinkedDataPoolColumns is the column list a link to pool records: its
// declared columns, then the keys its first active rows carry. Runs read the
// same set (declared columns plus active rows' keys); the declared list alone
// can lag the rows. When the rows cannot be read, the declared list stands.
func relinkedDataPoolColumns(store dataPoolGetter, pool *storage.SharedDataPool) []string {
	if pool == nil {
		return nil
	}
	var columns []string
	seen := map[string]bool{}
	add := func(column string) {
		column = strings.TrimSpace(column)
		if column != "" && !seen[column] {
			seen[column] = true
			columns = append(columns, column)
		}
	}
	for _, column := range pool.Columns {
		add(column)
	}
	var rows []*storage.SharedDataPoolRow
	var err error
	switch reader := store.(type) {
	case dataPoolRowPageReader:
		rows, err = reader.ListDataPoolRowsPage(pool.ID, relinkColumnSampleRows, 0)
	case dataPoolRowReader:
		rows, err = reader.ListDataPoolRows(pool.ID)
		if len(rows) > relinkColumnSampleRows {
			rows = rows[:relinkColumnSampleRows]
		}
	}
	if err != nil {
		slog.Warn("relinked data pool rows could not be read for its columns", "pool_id", pool.ID, "error", err)
		return columns
	}
	for _, row := range activeDataPoolRows(rows) {
		keys := make([]string, 0, len(row.Data))
		for key := range row.Data {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			add(key)
		}
	}
	return columns
}

// dataPoolLinkErrorText is the user-facing text of a storage link refusal:
// the dataset and the id it named, without the sentinel's prefix.
func dataPoolLinkErrorText(err error) string {
	text := err.Error()
	marker := storage.ErrScriptDataPoolLink.Error() + ": "
	if index := strings.Index(text, marker); index >= 0 {
		return text[index+len(marker):]
	}
	return text
}

// nonNilStrings is values, or an empty list for none, so a JSON response
// always carries the list.
func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
