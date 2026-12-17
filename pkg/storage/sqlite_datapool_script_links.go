package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// ErrScriptDataPoolLink refuses a script whose data_pool source names a data
// pool that does not exist in the script's project.
var ErrScriptDataPoolLink = errors.New("invalid data pool link")

// DataPoolScriptLink is one script dataset that links a data pool.
type DataPoolScriptLink struct {
	PoolID      string
	ScriptID    string
	ScriptName  string
	Dataset     string
	Archived    bool
	ReadColumns []string
}

// validateScriptSharedAssetReferencesTx checks, inside a script write, that
// every shared asset the script points at belongs to its project.
func validateScriptSharedAssetReferencesTx(tx *storeTx, projectID string, script *dsl.Script) error {
	if err := validateScriptObjectRepositoryProjectsTx(tx, projectID, script); err != nil {
		return err
	}
	if err := validateScriptDataPoolLinksTx(tx, projectID, script); err != nil {
		return err
	}
	return validateScriptProjectLiveTablesTx(tx, projectID, script)
}

// validateScriptProjectLiveTablesTx refuses a live table declaration that
// links a project live table missing from the script's project. A link with no
// project_table_id is waiting to be chosen again and is allowed. The refusal
// carries ErrScriptDataPoolLink, the sentinel every script writer already maps
// to a refused link.
func validateScriptProjectLiveTablesTx(tx *storeTx, projectID string, script *dsl.Script) error {
	if script == nil {
		return nil
	}
	datasetByTable := map[string]string{}
	for _, source := range script.DataSources {
		if !source.ReferencesProjectLiveTable() || source.LiveTable == nil {
			continue
		}
		tableID := strings.TrimSpace(source.LiveTable.ProjectTableID)
		if _, seen := datasetByTable[tableID]; tableID != "" && !seen {
			datasetByTable[tableID] = strings.TrimSpace(source.Name)
		}
	}
	if len(datasetByTable) == 0 {
		return nil
	}
	project := normalizeProjectID(projectID)
	if _, err := lockProjectForOwnedMutation(tx, project); err != nil {
		return err
	}
	tableIDs := make([]string, 0, len(datasetByTable))
	for tableID := range datasetByTable {
		tableIDs = append(tableIDs, tableID)
	}
	sort.Strings(tableIDs)
	for _, tableID := range tableIDs {
		var tableProjectID string
		err := tx.QueryRow(`SELECT project_id FROM project_live_tables WHERE id = ?`, tableID).Scan(&tableProjectID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && normalizeProjectID(tableProjectID) != project) {
			return fmt.Errorf("%w: data source %q links %q, which is not a project live table in this project", ErrScriptDataPoolLink, datasetByTable[tableID], tableID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// validateScriptDataPoolLinksTx refuses a link to a data pool that is missing
// or in another project. A link with no pool_id is waiting to be chosen again
// and is allowed. The project row lock pairs with DeleteDataPool, which takes
// the same lock before it looks for linking scripts: a concurrent delete
// either commits first (and this check finds no pool) or sees this script.
func validateScriptDataPoolLinksTx(tx *storeTx, projectID string, script *dsl.Script) error {
	if script == nil {
		return nil
	}
	datasetByPool := map[string]string{}
	for _, source := range script.DataSources {
		poolID := strings.TrimSpace(source.PoolID)
		if !source.ReferencesDataPool() || poolID == "" {
			continue
		}
		if _, seen := datasetByPool[poolID]; !seen {
			datasetByPool[poolID] = strings.TrimSpace(source.Name)
		}
	}
	if len(datasetByPool) == 0 {
		return nil
	}
	project := normalizeProjectID(projectID)
	if _, err := lockProjectForOwnedMutation(tx, project); err != nil {
		return err
	}
	poolIDs := make([]string, 0, len(datasetByPool))
	for poolID := range datasetByPool {
		poolIDs = append(poolIDs, poolID)
	}
	sort.Strings(poolIDs)
	for _, poolID := range poolIDs {
		var poolProjectID string
		err := tx.QueryRow(`SELECT project_id FROM shared_data_pools WHERE id = ?`, poolID).Scan(&poolProjectID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && normalizeProjectID(poolProjectID) != project) {
			// One answer for both, so a link cannot probe other projects' ids.
			return fmt.Errorf("%w: data source %q links %q, which is not a data pool in this project", ErrScriptDataPoolLink, datasetByPool[poolID], poolID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// maxDataPoolDeleteLinkNames bounds the script names a refused delete names.
const maxDataPoolDeleteLinkNames = 3

// scriptsLinkingDataPoolTx names the scripts, archived ones included, that
// link the data pool, from script_data_pool_links. The caller holds the
// project row lock.
func scriptsLinkingDataPoolTx(tx *storeTx, poolID string) ([]string, int, error) {
	rows, err := tx.Query(scriptsLinkingDataPoolQuery, poolID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	names := []string{}
	count := 0
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, 0, err
		}
		count++
		if len(names) < maxDataPoolDeleteLinkNames {
			names = append(names, name)
		}
	}
	return names, count, rows.Err()
}

// scriptsLinkingDataPoolQuery lists, once each, the names of the scripts that
// link a data pool, starting from the pool's link rows
// (idx_script_data_pool_links_pool_id). It does not filter by project: every
// link row holds the pool's key, so each one must refuse the delete (with
// DataPoolInUseError, not the key's error), even one validation would have
// refused from another project.
const scriptsLinkingDataPoolQuery = `SELECT COALESCE(s.name, '') FROM scripts s
	WHERE s.id IN (SELECT l.script_id FROM script_data_pool_links l WHERE l.pool_id = ?)
	ORDER BY s.name, s.id`

// dataPoolLinkedError says which scripts keep a data pool from being deleted.
func dataPoolLinkedError(names []string, count int) error {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = fmt.Sprintf("%q", name)
	}
	list := strings.Join(quoted, ", ")
	if more := count - len(names); more > 0 {
		list = fmt.Sprintf("%s and %d more", list, more)
	}
	if count == 1 {
		return &DataPoolInUseError{message: fmt.Sprintf("data pool is linked by the script %s; change or remove the link first", list)}
	}
	return &DataPoolInUseError{message: fmt.Sprintf("data pool is linked by the scripts %s; change or remove the links first", list)}
}

// ErrDataPoolInUse marks a delete refused because a scenario binds the data
// pool or a script links it: errors.Is(err, ErrDataPoolInUse).
var ErrDataPoolInUse = errors.New("data pool is in use")

// DataPoolInUseError is a delete refused because something uses the data
// pool; its message says what.
type DataPoolInUseError struct{ message string }

func (e *DataPoolInUseError) Error() string { return e.message }

// Is reports the refusal as ErrDataPoolInUse.
func (e *DataPoolInUseError) Is(target error) bool { return target == ErrDataPoolInUse }

// ListProjectDataPoolScriptLinks lists every script dataset in the project
// that links a data pool, archived scripts included: the links that keep a
// data pool from being deleted. It reads script_data_pool_links.
func (s *SQLiteStore) ListProjectDataPoolScriptLinks(projectID string) ([]DataPoolScriptLink, error) {
	project := normalizeProjectID(strings.TrimSpace(projectID))
	rows, err := s.db.Query(projectDataPoolScriptLinksQuery(s.db.dialect), project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []DataPoolScriptLink{}
	refsByScript := map[string]map[string][]string{}
	for rows.Next() {
		var link DataPoolScriptLink
		var archivedAt *time.Time
		var configJSON, parametersJSON, initJSON, actionsJSON, teardownJSON string
		if err := rows.Scan(&link.PoolID, &link.ScriptID, &link.ScriptName, &link.Dataset, &archivedAt, &configJSON, &parametersJSON, &initJSON, &actionsJSON, &teardownJSON); err != nil {
			return nil, err
		}
		link.Archived = archivedAt != nil
		byAlias, cached := refsByScript[link.ScriptID]
		if !cached {
			byAlias = scriptReadColumnsByAlias(link.ScriptID, configJSON, parametersJSON, initJSON, actionsJSON, teardownJSON)
			refsByScript[link.ScriptID] = byAlias
		}
		if cols := byAlias[strings.ToLower(strings.TrimSpace(link.Dataset))]; len(cols) > 0 {
			link.ReadColumns = append([]string(nil), cols...)
		}
		links = append(links, link)
	}
	return links, rows.Err()
}

func scriptReadColumnsByAlias(scriptID, configJSON, parametersJSON, initJSON, actionsJSON, teardownJSON string) map[string][]string {
	var script dsl.Script
	if configJSON == "" {
		configJSON = "{}"
	}
	if initJSON == "" {
		initJSON = "[]"
	}
	if actionsJSON == "" {
		actionsJSON = "[]"
	}
	if teardownJSON == "" {
		teardownJSON = "[]"
	}
	if err := decodeStoredScriptJSON(&script, "", "", configJSON, "[]", parametersJSON, initJSON, actionsJSON, teardownJSON); err != nil {
		slog.Warn("script references could not be decoded while listing shared asset links", "script_id", scriptID, "error", err)
		return nil
	}
	refs := dsl.ScriptDataReferences(&script)
	byAlias := make(map[string][]string, len(refs))
	for _, ref := range refs {
		aliasKey := strings.ToLower(strings.TrimSpace(ref.Alias))
		if aliasKey == "" || len(ref.ColumnSpellings) == 0 {
			continue
		}
		cols := append([]string(nil), ref.ColumnSpellings...)
		sort.Strings(cols)
		byAlias[aliasKey] = cols
	}
	return byAlias
}

// projectDataPoolScriptLinksQuery is ListProjectDataPoolScriptLinks' read:
// the project's link rows with each script's name and archive state, in
// script name, id and dataset order.
func projectDataPoolScriptLinksQuery(dialect storeDialect) string {
	return `SELECT l.pool_id, s.id, COALESCE(s.name, ''), l.alias,
		(SELECT archived_at FROM object_archive_states a WHERE a.resource_type='script' AND a.resource_id=s.id AND ` + archiveIncarnationMatch(dialect, "a.incarnation", "s.created_at") + `),
		COALESCE(s.config, ''), COALESCE(s.parameters, ''), COALESCE(s.init, ''), COALESCE(s.actions, ''), COALESCE(s.teardown, '')
		FROM script_data_pool_links l JOIN scripts s ON s.id = l.script_id
		WHERE l.project_id = ? ORDER BY s.name, s.id, l.ordinal`
}

// listDataPoolScriptLinksTx lists every script dataset referencing poolID inside
// an active storage transaction using idx_script_data_pool_links_pool_id.
func listDataPoolScriptLinksTx(tx *storeTx, dialect storeDialect, poolID string) ([]DataPoolScriptLink, error) {
	query := `SELECT l.pool_id, s.id, COALESCE(s.name, ''), l.alias,
		(SELECT archived_at FROM object_archive_states a WHERE a.resource_type='script' AND a.resource_id=s.id AND ` + archiveIncarnationMatch(dialect, "a.incarnation", "s.created_at") + `),
		COALESCE(s.config, ''), COALESCE(s.parameters, ''), COALESCE(s.init, ''), COALESCE(s.actions, ''), COALESCE(s.teardown, '')
		FROM script_data_pool_links l JOIN scripts s ON s.id = l.script_id
		WHERE l.pool_id = ? ORDER BY s.name, s.id, l.ordinal`
	rows, err := tx.Query(query, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []DataPoolScriptLink{}
	refsByScript := map[string]map[string][]string{}
	for rows.Next() {
		var link DataPoolScriptLink
		var archivedAt *time.Time
		var configJSON, parametersJSON, initJSON, actionsJSON, teardownJSON string
		if err := rows.Scan(&link.PoolID, &link.ScriptID, &link.ScriptName, &link.Dataset, &archivedAt, &configJSON, &parametersJSON, &initJSON, &actionsJSON, &teardownJSON); err != nil {
			return nil, err
		}
		link.Archived = archivedAt != nil
		byAlias, cached := refsByScript[link.ScriptID]
		if !cached {
			byAlias = scriptReadColumnsByAlias(link.ScriptID, configJSON, parametersJSON, initJSON, actionsJSON, teardownJSON)
			refsByScript[link.ScriptID] = byAlias
		}
		if cols := byAlias[strings.ToLower(strings.TrimSpace(link.Dataset))]; len(cols) > 0 {
			link.ReadColumns = append([]string(nil), cols...)
		}
		links = append(links, link)
	}
	return links, rows.Err()
}
