package storage

import (
	"encoding/json"
	"fmt"
	"time"
)

// ImportAssetCleanupKind is the analysis_cleanup_jobs kind of a stored
// import-asset object whose import_assets row a project delete removed
// (data-model remediation WP4.7). The row is the only durable record of the
// object key, so the delete records each key in its own transaction and the
// cleanup sweep deletes the object after commit. Like the other kinds, the
// job is due only after the cleanup delay, so an upload still in flight when
// the project went has finished writing before its object is deleted.
const ImportAssetCleanupKind = "import-asset"

// ImportAssetCleanupReference is an import-asset cleanup job's resource_id.
// QueuedAt bounds how long the sweep retries a job that keeps failing.
type ImportAssetCleanupReference struct {
	AssetID   string    `json:"asset_id"`
	ObjectKey string    `json:"object_key"`
	QueuedAt  time.Time `json:"queued_at"`
}

// queueProjectImportAssetCleanupTx records, in the project delete's
// transaction, a cleanup job for every stored object of the project's import
// assets, before the rows that name them are deleted.
func queueProjectImportAssetCleanupTx(tx *storeTx, projectID string) error {
	rows, err := tx.Query(`SELECT id, object_key FROM import_assets WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return err
	}
	var references []ImportAssetCleanupReference
	queuedAt := time.Now().UTC()
	for rows.Next() {
		reference := ImportAssetCleanupReference{QueuedAt: queuedAt}
		if err := rows.Scan(&reference.AssetID, &reference.ObjectKey); err != nil {
			rows.Close()
			return err
		}
		references = append(references, reference)
	}
	scanErr, closeErr := rows.Err(), rows.Close()
	if scanErr != nil {
		return scanErr
	}
	if closeErr != nil {
		return closeErr
	}
	for _, reference := range references {
		encoded, err := json.Marshal(reference)
		if err != nil {
			return fmt.Errorf("encode import asset cleanup reference %s: %w", reference.AssetID, err)
		}
		if err := queueAnalysisCleanupTx(tx, ImportAssetCleanupKind, projectID, string(encoded)); err != nil {
			return fmt.Errorf("queue import asset cleanup %s: %w", reference.AssetID, err)
		}
	}
	return nil
}
