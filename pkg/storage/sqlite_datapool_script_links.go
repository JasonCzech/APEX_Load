package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	PoolID     string
	ScriptID   string
	ScriptName string
	Dataset    string
	Archived   bool
}

// dataPoolLinkPrefilter narrows a scan to scripts whose stored data sources
// hold a link. Storage writes the type in one spelling
// (canonicalStoredDataSources) and Go's JSON never escapes it, so a plain,
// case-sensitive match is exact on both backends; a script whose inline data
// merely contains the text is dropped by the decode that follows.
const dataPoolLinkPrefilter = `COALESCE(data_sources, '') LIKE '%"type":"` + dsl.DataSourceTypeDataPool + `"%'`

// validateScriptSharedAssetReferencesTx checks, inside a script write, that
// every shared asset the script points at belongs to its project.
func validateScriptSharedAssetReferencesTx(tx *storeTx, projectID string, script *dsl.Script) error {
	if err := validateScriptObjectRepositoryProjectsTx(tx, projectID, script); err != nil {
		return err
	}
	return validateScriptDataPoolLinksTx(tx, projectID, script)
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
		if !source.IsDataPoolLink() || poolID == "" {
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
		err := tx.QueryRow(`SELECT COALESCE(project_id, '') FROM shared_data_pools WHERE id = ?`, poolID).Scan(&poolProjectID)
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

// decodeScriptDataPoolLinks returns the datasets of a stored data_sources
// column that link a data pool, keyed by pool id, in script order.
func decodeScriptDataPoolLinks(raw string) ([]dsl.DataSource, error) {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
		return nil, nil
	}
	var sources []dsl.DataSource
	if err := json.Unmarshal([]byte(raw), &sources); err != nil {
		return nil, fmt.Errorf("decode script data sources while listing data pool links: %w", err)
	}
	links := make([]dsl.DataSource, 0)
	for _, source := range sources {
		if source.IsDataPoolLink() && strings.TrimSpace(source.PoolID) != "" {
			links = append(links, source)
		}
	}
	return links, nil
}

// maxDataPoolDeleteLinkNames bounds the script names a refused delete names.
const maxDataPoolDeleteLinkNames = 3

// scriptsLinkingDataPoolTx names the project's scripts, archived ones
// included, that link the data pool. The caller holds the project row lock.
func scriptsLinkingDataPoolTx(tx *storeTx, projectID, poolID string) ([]string, int, error) {
	rows, err := tx.Query(`SELECT COALESCE(name, ''), COALESCE(data_sources, '') FROM scripts
		WHERE COALESCE(NULLIF(project_id, ''), ?) = ? AND `+dataPoolLinkPrefilter+` ORDER BY name, id`,
		DefaultProjectID, normalizeProjectID(projectID))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	names := []string{}
	count := 0
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, 0, err
		}
		links, err := decodeScriptDataPoolLinks(raw)
		if err != nil {
			return nil, 0, err
		}
		for _, link := range links {
			if strings.TrimSpace(link.PoolID) == poolID {
				count++
				if len(names) < maxDataPoolDeleteLinkNames {
					names = append(names, name)
				}
				break
			}
		}
	}
	return names, count, rows.Err()
}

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
// data pool from being deleted.
func (s *SQLiteStore) ListProjectDataPoolScriptLinks(projectID string) ([]DataPoolScriptLink, error) {
	project := normalizeProjectID(strings.TrimSpace(projectID))
	rows, err := s.db.Query(`SELECT id, COALESCE(name, ''), COALESCE(data_sources, ''),
		(SELECT archived_at FROM object_archive_states a WHERE a.resource_type='script' AND a.resource_id=scripts.id AND `+archiveIncarnationMatch(s.db.dialect, "a.incarnation", "scripts.created_at")+`)
		FROM scripts WHERE COALESCE(NULLIF(project_id, ''), ?) = ? AND `+dataPoolLinkPrefilter+` ORDER BY name, id`, DefaultProjectID, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []DataPoolScriptLink{}
	for rows.Next() {
		var id, name, raw string
		var archivedAt *time.Time
		if err := rows.Scan(&id, &name, &raw, &archivedAt); err != nil {
			return nil, err
		}
		sources, err := decodeScriptDataPoolLinks(raw)
		if err != nil {
			return nil, fmt.Errorf("script %s: %w", id, err)
		}
		for _, source := range sources {
			links = append(links, DataPoolScriptLink{
				PoolID:     strings.TrimSpace(source.PoolID),
				ScriptID:   id,
				ScriptName: name,
				Dataset:    strings.TrimSpace(source.Name),
				Archived:   archivedAt != nil,
			})
		}
	}
	return links, rows.Err()
}
