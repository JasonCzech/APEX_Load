package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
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

// retiredEvacuationJournalCheckpointKeys are the continuity checkpoints an
// evacuation journal (pkg/api runEvacuationCheckpoint) nests: the topology
// before the evacuation and a successor's planned roll-forward or restart
// adoption. Each can carry a sealed token and adoption intents.
var retiredEvacuationJournalCheckpointKeys = []string{"prior", "roll_forward_checkpoint", "restart_checkpoint"}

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
//     hold them in memory; the first wrapping-key canary check also tries
//     their key as the installation's sealed data.
//
// An evacuation journal (it has "source" and "prior"), which a failed-closed
// evacuation leaves in the column, keeps its whole topology (before, next and
// each nested checkpoint's shards), its source, phase and timestamps: the
// archive retry, the operator intervention and the hydration of its failover
// record read them. Only the sealed tokens, adoption intents and stop proofs
// of its nested checkpoints (prior, roll-forward and restart) go.
//
// Any other value is returned unchanged with false: an empty column, an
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
	_, hasSource := fields["source"]
	_, hasPrior := fields["prior"]
	var changed, ok bool
	switch {
	case hasSource && hasPrior:
		changed, ok = retireEvacuationJournalFields(fields)
	case hasSource || hasPrior:
		// Neither a checkpoint nor a journal pkg/api writes.
		return raw, false
	default:
		if _, isCheckpoint := fields["execution_generation"]; !isCheckpoint {
			return raw, false
		}
		changed, ok = retireContinuityCheckpointFields(fields, true)
	}
	if !ok || !changed {
		return raw, false
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return raw, false
	}
	return string(encoded), true
}

// retireContinuityCheckpointFields drops a checkpoint's adoption credentials
// in place and, with reduceShards, reduces each shard to its group and
// target. ok is false when the shard map is unreadable: the caller then keeps
// the record as it is rather than lose it.
func retireContinuityCheckpointFields(fields map[string]json.RawMessage, reduceShards bool) (changed, ok bool) {
	for _, key := range retiredContinuityCheckpointDroppedFields {
		if _, present := fields[key]; present {
			delete(fields, key)
			changed = true
		}
	}
	if !reduceShards {
		return changed, true
	}
	shardsRaw, present := fields["shards"]
	if !present {
		return changed, true
	}
	var shards map[string][]map[string]json.RawMessage
	if err := json.Unmarshal(shardsRaw, &shards); err != nil {
		return false, false
	}
	// A retired map (every shard already reduced) is left as it was read:
	// nothing is re-encoded, so retiring a retired record costs one decode.
	shardsChanged := false
	for group, list := range shards {
		for i, shard := range list {
			if retiredContinuityShard(shard) {
				continue
			}
			kept := make(map[string]json.RawMessage, len(retiredContinuityShardFields))
			for _, key := range retiredContinuityShardFields {
				if value, found := shard[key]; found {
					kept[key] = value
				}
			}
			list[i] = kept
			shardsChanged = true
		}
		shards[group] = list
	}
	if !shardsChanged {
		return changed, true
	}
	encoded, err := json.Marshal(shards)
	if err != nil {
		return false, false
	}
	fields["shards"] = encoded
	return true, true
}

// retiredContinuityShard reports whether a shard holds only the fields a
// terminal run keeps.
func retiredContinuityShard(shard map[string]json.RawMessage) bool {
	for key := range shard {
		if !slices.Contains(retiredContinuityShardFields, key) {
			return false
		}
	}
	return true
}

// retireEvacuationJournalFields drops the adoption credentials of each
// checkpoint an evacuation journal nests, keeping their shards: the journal's
// topology is what the post-terminal readers of a journal use. A nested
// checkpoint that is absent or null is skipped; one that is not an object
// leaves the journal as it is (ok false).
func retireEvacuationJournalFields(fields map[string]json.RawMessage) (changed, ok bool) {
	for _, key := range retiredEvacuationJournalCheckpointKeys {
		nestedRaw, present := fields[key]
		if !present || strings.TrimSpace(string(nestedRaw)) == "null" {
			continue
		}
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(nestedRaw, &nested); err != nil || nested == nil {
			return false, false
		}
		nestedChanged, _ := retireContinuityCheckpointFields(nested, false)
		if !nestedChanged {
			continue
		}
		encoded, err := json.Marshal(nested)
		if err != nil {
			return false, false
		}
		fields[key] = encoded
		changed = true
	}
	return changed, true
}

// retireTerminalRunRecoveryState drops a terminal run's controller recovery
// state inside the transaction that wrote its terminal status, after that
// write has locked the row: the telemetry recovery checkpoint goes (its
// revision is retained) and the HA continuity checkpoint is retired. A
// terminal run is never adopted again, whether or not its archive ever
// commits. Every writer of a terminal status calls it: the UpdateTestStatus*
// transitions (recordUnconfirmedTerminalArchive) and a full-row test save
// that moves the run to a terminal status (writePreparedTestWithExecutor), so
// no caller can leave a pre-start abort or any other terminal transition with
// a sealed adoption credential. A non-terminal status is a no-op.
//
// It reads both columns once and writes only what would change: a run whose
// recovery state is already gone (every terminal run since HA-16) costs one
// SELECT and no write, so it never moves the run-change revision.
func retireTerminalRunRecoveryState(executor testSaveExecutor, id, status string) error {
	if !isTerminalRunStatus(status) {
		return nil
	}
	var telemetryHeld int
	var continuity sql.NullString
	if err := executor.QueryRow(`SELECT CASE WHEN telemetry_checkpoint_json IS NULL THEN 0 ELSE 1 END, continuity_checkpoint_json
		FROM tests WHERE id = ? AND status = ?`, id, status).Scan(&telemetryHeld, &continuity); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if telemetryHeld != 0 {
		if _, err := executor.Exec(`UPDATE tests SET telemetry_checkpoint_json = NULL WHERE id = ? AND status = ? AND telemetry_checkpoint_json IS NOT NULL`, id, status); err != nil {
			return err
		}
	}
	if !continuity.Valid {
		return nil
	}
	return retireTerminalContinuityCheckpoint(executor, id, status, continuity.String)
}

// retireTerminalContinuityCheckpoint rewrites a terminal run's continuity
// column, read as raw, to its retired form (RetireRunContinuityCheckpointJSON).
// Both dialects store the column as TEXT and the rewrite is done in Go, so the
// statement needs no dialect handling. The UPDATE is bound to the value read,
// so it never replaces a record another writer changed. A record that is
// already retired or unreadable is kept as it is (no write), and never fails
// the terminal transaction.
func retireTerminalContinuityCheckpoint(executor testSaveExecutor, id, status, raw string) error {
	retired, changed := RetireRunContinuityCheckpointJSON(raw)
	if !changed {
		return nil
	}
	_, err := executor.Exec(`UPDATE tests SET continuity_checkpoint_json = ? WHERE id = ? AND status = ? AND continuity_checkpoint_json = ?`, retired, id, status, raw)
	return err
}
