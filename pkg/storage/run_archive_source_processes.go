package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// RunArchiveSourceProcess names the generator process a run dispatched work to
// at one of its archive sources, as the generator reported it on the process
// epoch claim and the pod inventory placed it. A successor uses it to
// recognise the same generator after its address changes (LC-15), and to
// name the generator and its zone in a held run's reason (LC-16).
type RunArchiveSourceProcess struct {
	GeneratorID        string `json:"generator_id"`
	ProcessIncarnation string `json:"process_incarnation"`
	PodUID             string `json:"pod_uid,omitempty"`
	PodName            string `json:"pod_name,omitempty"`
	Namespace          string `json:"namespace,omitempty"`
	NodeName           string `json:"node_name,omitempty"`
	Zone               string `json:"zone,omitempty"`
	// Generation is the execution generation the work was dispatched under.
	Generation uint64 `json:"generation"`
}

const maxRunArchiveSourceProcessField = 256

func validRunArchiveSourceProcessField(value string) bool {
	return len(value) <= maxRunArchiveSourceProcessField && strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\x00\r\n")
}

func validateRunArchiveSourceProcesses(sources map[string]string, processes map[string]RunArchiveSourceProcess) error {
	if len(processes) > len(sources) {
		return errors.New("invalid archive source process count")
	}
	for target, process := range processes {
		if _, ok := sources[target]; !ok {
			return errors.New("archive source process is not an expected source")
		}
		if process.GeneratorID == "" || process.ProcessIncarnation == "" || process.Generation == 0 {
			return errors.New("archive source process lacks its identity")
		}
		for _, field := range []string{process.GeneratorID, process.ProcessIncarnation, process.PodUID, process.PodName, process.Namespace, process.NodeName, process.Zone} {
			if !validRunArchiveSourceProcessField(field) {
				return errors.New("invalid archive source process field")
			}
		}
	}
	return nil
}

func decodeRunArchiveSourceProcesses(raw sql.NullString, sources map[string]string) (map[string]RunArchiveSourceProcess, error) {
	if !raw.Valid || raw.String == "" {
		return nil, nil
	}
	if len(raw.String) > 512<<10 {
		return nil, errors.New("archive source process metadata exceeds limit")
	}
	var processes map[string]RunArchiveSourceProcess
	if err := json.Unmarshal([]byte(raw.String), &processes); err != nil {
		return nil, err
	}
	if err := validateRunArchiveSourceProcesses(sources, processes); err != nil {
		return nil, err
	}
	return processes, nil
}

// RecordRunArchiveSourceProcesses merges processes into the intent's recorded
// source processes: each target must be one of the intent's sources, and a
// target's earlier record is replaced. It is fenced like the other collection
// writes (intent token, an open collection, the execution lease). A false
// result means a fence refused it.
func (s *SQLiteStore) RecordRunArchiveSourceProcesses(testID, token string, processes map[string]RunArchiveSourceProcess, leaseName, owner string) (bool, error) {
	if testID == "" || token == "" || len(processes) == 0 || len(processes) > MaxRunArchiveCollectionSources || (leaseName == "") != (owner == "") {
		return false, errors.New("invalid archive source process update")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, owner)
		if err != nil || !held {
			return false, err
		}
	}
	query := `SELECT sources_json, source_processes_json FROM run_archive_collection_intents WHERE test_id = ? AND intent_token = ? AND resolved = 0 AND exhausted = 0`
	queryArgs := []any{testID, token}
	if expectedSlot != nil {
		query += ` AND EXISTS (SELECT 1 FROM tests t WHERE t.id = run_archive_collection_intents.test_id AND t.execution_slot = ?)`
		queryArgs = append(queryArgs, *expectedSlot)
	}
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var raw string
	var existingRaw sql.NullString
	if err := tx.QueryRow(query, queryArgs...).Scan(&raw, &existingRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if len(raw) > 512<<10 {
		return false, errors.New("archive collection metadata exceeds limit")
	}
	var sources map[string]string
	if err := json.Unmarshal([]byte(raw), &sources); err != nil {
		return false, err
	}
	merged, err := decodeRunArchiveSourceProcesses(existingRaw, sources)
	if err != nil {
		return false, err
	}
	if merged == nil {
		merged = make(map[string]RunArchiveSourceProcess, len(processes))
	}
	for target, process := range processes {
		merged[target] = process
	}
	if err := validateRunArchiveSourceProcesses(sources, merged); err != nil {
		return false, err
	}
	data, err := json.Marshal(merged)
	if err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE run_archive_collection_intents SET source_processes_json = ?, updated_at = ? WHERE test_id = ? AND intent_token = ? AND resolved = 0 AND exhausted = 0`, string(data), time.Now().UTC(), testID, token)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return count == 1, nil
}

// archiveCollectionSourceProcessesMigration (117) records, with a run's
// archive collection intent, the generator process behind each source (LC-15).
// NULL (every row written before it) means no process is known, so such a
// run still needs proof at the recorded address or an attestation.
func archiveCollectionSourceProcessesMigration() schemaMigration {
	return schemaMigration{
		version: 117,
		name:    "archive-collection-source-processes",
		sqlite: []string{
			`ALTER TABLE run_archive_collection_intents ADD COLUMN source_processes_json TEXT`,
		},
		postgres: []string{
			`ALTER TABLE run_archive_collection_intents ADD COLUMN source_processes_json TEXT`,
		},
	}
}
