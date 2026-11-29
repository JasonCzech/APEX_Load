package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// retiredContinuityCheckpointDroppedFields are the parts of an HA adoption
// checkpoint (pkg/api runContinuityCheckpoint) that only a successor adopting
// or stopping an active run reads: the sealed run-supervision token, the
// adoption intents (each carries a sealed token) and the per-target stop
// proofs of a STOPPING run (HA-16).
var retiredContinuityCheckpointDroppedFields = []string{"run_supervision_token", "pending_adoptions", "stopped_targets"}

// retiredContinuityShardFields are the fields of each shard a terminal run
// keeps: the archive collection retry reads the run's participant targets
// from the shard map (continuityAssignedTargets), and nothing after the run
// ends reads its placement.
var retiredContinuityShardFields = []string{"group", "target"}

// RetireRunContinuityCheckpointJSON is the continuity record a run keeps
// once it is terminal (HA-16). A terminal run is never adopted again, so its
// adoption checkpoint drops the sealed token, the adoption intents and the
// stop proofs, and reduces each shard to its group and target. It keeps:
//
//   - failovers, which the run report, the archive manifest, the API's
//     continuity block and baseline comparisons read, also after a restart;
//   - the execution generation and owner (the API reports the generation);
//   - the shards' targets, which an archive collection retry still pending
//     after the run ended reads to keep a reused participant required;
//   - completed and archive targets (target names only);
//   - the sealed pinned secrets: a support bundle for the run redacts their
//     values, and opens them from here when the run's groups no longer
//     hold them in memory.
//
// Any other value is returned unchanged with false: an empty column, an
// evacuation journal (it has "source" and "prior"; the archive retry and
// the operator intervention read its topology and fenced source), an
// unreadable or unknown record, or one already retired. The rewrite is
// idempotent. It works on the JSON keys, not the pkg/api types, so the
// storage layer stays independent of them; pkg/api pins the key names in
// TestRetiredContinuityCheckpointKeepsWhatTerminalReadersNeed.
func RetireRunContinuityCheckpointJSON(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil || fields == nil {
		return raw, false
	}
	if _, ok := fields["execution_generation"]; !ok {
		return raw, false
	}
	for _, journalKey := range []string{"source", "prior"} {
		if _, ok := fields[journalKey]; ok {
			return raw, false
		}
	}
	changed := false
	for _, key := range retiredContinuityCheckpointDroppedFields {
		if _, ok := fields[key]; ok {
			delete(fields, key)
			changed = true
		}
	}
	if shardsRaw, ok := fields["shards"]; ok {
		var shards map[string][]map[string]json.RawMessage
		if err := json.Unmarshal(shardsRaw, &shards); err != nil {
			// An unreadable shard map is left alone rather than lost.
			return raw, false
		}
		for group, list := range shards {
			for i, shard := range list {
				kept := make(map[string]json.RawMessage, len(retiredContinuityShardFields))
				for _, key := range retiredContinuityShardFields {
					if value, ok := shard[key]; ok {
						kept[key] = value
					}
				}
				if len(kept) != len(shard) {
					changed = true
				}
				list[i] = kept
			}
			shards[group] = list
		}
		encoded, err := json.Marshal(shards)
		if err != nil {
			return raw, false
		}
		fields["shards"] = encoded
	}
	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return raw, false
	}
	return string(encoded), true
}

// retireTerminalContinuityCheckpoint rewrites a terminal run's continuity
// column to its retired form (RetireRunContinuityCheckpointJSON) inside the
// run's terminal status transaction, after the status UPDATE has locked the
// row. Both dialects store the column as TEXT and the rewrite is done in Go,
// so the statements need no dialect handling. The UPDATE is bound to the
// value read, so it never replaces a record another writer changed.
func retireTerminalContinuityCheckpoint(tx *storeTx, id, status string) error {
	var raw sql.NullString
	if err := tx.QueryRow(`SELECT continuity_checkpoint_json FROM tests WHERE id = ? AND status = ?`, id, status).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if !raw.Valid {
		return nil
	}
	retired, changed := RetireRunContinuityCheckpointJSON(raw.String)
	if !changed {
		return nil
	}
	_, err := tx.Exec(`UPDATE tests SET continuity_checkpoint_json = ? WHERE id = ? AND status = ? AND continuity_checkpoint_json = ?`, retired, id, status, raw.String)
	return err
}
