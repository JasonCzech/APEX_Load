package api

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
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
// before it is written: its folder and its linked data pools.
func validateScriptPlacement(store storage.Store, script *dsl.Script) error {
	if err := validateScriptFolderProject(store, script); err != nil {
		return err
	}
	return validateScriptDataPoolLinks(store, script)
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
		if !source.IsDataPoolLink() || poolID == "" || checked[poolID] {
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

// clearUnresolvedDataPoolLinks clears the pool_id of every link that is not a
// data pool in the script's project, keeping pool_name. Used where a script
// arrives from elsewhere (a library import), so the link can be chosen again
// instead of refusing the import. When the arriving script updates prior, a
// link prior already has for the same dataset in this project is kept: the
// author chose it here, and the library hash ignores pool ids, so the update
// is not a local change and must not undo that choice.
func clearUnresolvedDataPoolLinks(store dataPoolGetter, script, prior *dsl.Script) {
	if store == nil || script == nil {
		return
	}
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
			if poolID := strings.TrimSpace(source.PoolID); source.IsDataPoolLink() && poolID != "" {
				priorLinks[strings.ToLower(strings.TrimSpace(source.Name))] = source
			}
		}
	}
	for i := range script.DataSources {
		source := &script.DataSources[i]
		if !source.IsDataPoolLink() {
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
				source.Columns = append([]string(nil), chosen.Columns...)
			}
		}
		if strings.TrimSpace(source.PoolName) == "" {
			// Keep the link valid: an unresolved link needs a name to show.
			source.PoolName = source.Name
		}
	}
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
