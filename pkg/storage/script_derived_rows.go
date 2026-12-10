package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Promoted script fields (data-model remediation WP5.6). Two filters that
// used to scan the scripts' JSON read promoted copies instead:
// scripts.import_source (ListImportedScriptIdentities) and the
// script_data_pool_links rows (ListProjectDataPoolScriptLinks and
// DeleteDataPool's link check). Both are derived from the content each
// scripts content write stores, by syncWrittenScriptDerivedRowsTx (or
// syncScriptDerivedRowsTx, from the stored row) in the write's transaction (TestScriptDataPoolLinksFollowEveryScriptWriter
// fails when a new writer does not), so they cannot drift from the JSON.

// scriptImportSource is the promoted import source of a stored metadata_json:
// the trimmed, lower-cased source its import metadata names, or "" (stored
// NULL) when it names none or does not decode.
func scriptImportSource(metadataJSON string) string {
	if strings.TrimSpace(metadataJSON) == "" {
		return ""
	}
	var metadata struct {
		Import *struct {
			Source string `json:"source"`
		} `json:"import"`
	}
	if json.Unmarshal([]byte(metadataJSON), &metadata) != nil || metadata.Import == nil {
		return ""
	}
	return normalizeScriptImportSource(metadata.Import.Source)
}

// normalizeScriptImportSource is the spelling scripts.import_source stores and
// ListImportedScriptIdentities looks up.
func normalizeScriptImportSource(source string) string {
	return strings.ToLower(strings.TrimSpace(source))
}

// scriptDataPoolLinkRow is one script_data_pool_links row: a dataset of the
// script, at its position in data_sources, that links a data pool.
type scriptDataPoolLinkRow struct {
	ordinal int
	poolID  string
	alias   string
}

// scriptDataPoolLinkRows are the link rows of a stored data_sources column.
func scriptDataPoolLinkRows(dataSourcesJSON string) ([]scriptDataPoolLinkRow, error) {
	raw := strings.TrimSpace(dataSourcesJSON)
	if raw == "" || raw == "null" {
		return nil, nil
	}
	var sources []dsl.DataSource
	if err := json.Unmarshal([]byte(raw), &sources); err != nil {
		return nil, fmt.Errorf("decode script data sources for their data pool links: %w", err)
	}
	var rows []scriptDataPoolLinkRow
	for i, source := range sources {
		if poolID := strings.TrimSpace(source.PoolID); source.ReferencesDataPool() && poolID != "" {
			rows = append(rows, scriptDataPoolLinkRow{ordinal: i, poolID: poolID, alias: strings.TrimSpace(source.Name)})
		}
	}
	return rows, nil
}

// syncWrittenScriptDerivedRowsTx brings the script's promoted fields in line
// with the content its writer just stored: scripts.import_source and its
// script_data_pool_links rows, derived from the encoded JSON the write sent.
// Every scripts content writer that holds that JSON calls it in the write's
// transaction, after the write; the others call syncScriptDerivedRowsTx. It
// writes nothing when both are current. import_source is not an authored
// column, so its update leaves content_revision as it is.
func syncWrittenScriptDerivedRowsTx(tx *storeTx, script *dsl.Script, encoded storedScriptJSON) error {
	var importSource *string
	err := tx.QueryRow(`SELECT import_source FROM scripts WHERE id = ?`, script.ID).Scan(&importSource)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return applyScriptDerivedRowsTx(tx, script.ID, normalizeProjectID(script.ProjectID), encoded.dataSources, encoded.metadata, importSource)
}

// syncScriptDerivedRowsTx is syncWrittenScriptDerivedRowsTx for a writer
// that does not hold the final stored JSON (activateImportSourceRevision
// rewrites only some columns): it derives from the stored row. A script that
// is gone has nothing to sync.
func syncScriptDerivedRowsTx(tx *storeTx, scriptID string) error {
	var projectID, dataSources, metadata string
	var importSource *string
	err := tx.QueryRow(`SELECT project_id, COALESCE(data_sources, ''), COALESCE(metadata_json, ''), import_source FROM scripts WHERE id = ?`, scriptID).
		Scan(&projectID, &dataSources, &metadata, &importSource)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return applyScriptDerivedRowsTx(tx, scriptID, projectID, dataSources, metadata, importSource)
}

// applyScriptDerivedRowsTx writes the promoted fields derived from
// dataSources and metadata where they differ from the current ones.
func applyScriptDerivedRowsTx(tx *storeTx, scriptID, projectID, dataSources, metadata string, importSource *string) error {
	want := scriptImportSource(metadata)
	if derefString(importSource) != want {
		if _, err := tx.Exec(`UPDATE scripts SET import_source = ? WHERE id = ?`, nullableString(want), scriptID); err != nil {
			return err
		}
	}
	wantLinks, err := scriptDataPoolLinkRows(dataSources)
	if err != nil {
		return err
	}
	currentLinks, err := readScriptDataPoolLinkRowsTx(tx, scriptID, projectID)
	if err != nil {
		return err
	}
	if slices.Equal(currentLinks, wantLinks) {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM script_data_pool_links WHERE script_id = ?`, scriptID); err != nil {
		return err
	}
	for _, link := range wantLinks {
		if _, err := tx.Exec(`INSERT INTO script_data_pool_links (script_id, ordinal, project_id, pool_id, alias) VALUES (?, ?, ?, ?, ?)`,
			scriptID, link.ordinal, projectID, link.poolID, link.alias); err != nil {
			return err
		}
	}
	return nil
}

// readScriptDataPoolLinkRowsTx reads the script's link rows in ordinal
// order. A row filed under another project counts as stale, so the sync
// rewrites it.
func readScriptDataPoolLinkRowsTx(tx *storeTx, scriptID, projectID string) ([]scriptDataPoolLinkRow, error) {
	rows, err := tx.Query(`SELECT ordinal, pool_id, alias, project_id FROM script_data_pool_links WHERE script_id = ? ORDER BY ordinal`, scriptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var links []scriptDataPoolLinkRow
	stale := false
	for rows.Next() {
		var link scriptDataPoolLinkRow
		var project string
		if err := rows.Scan(&link.ordinal, &link.poolID, &link.alias, &project); err != nil {
			return nil, err
		}
		stale = stale || project != projectID
		links = append(links, link)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if stale {
		// Never equal to a wanted list: forces the rewrite.
		links = append(links, scriptDataPoolLinkRow{ordinal: -1})
	}
	return links, nil
}
