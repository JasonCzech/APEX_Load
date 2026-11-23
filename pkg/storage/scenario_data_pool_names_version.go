package storage

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// ScenarioDataPoolNamesVersion fingerprints the one scenario read input the
// scheduler content revision does not track: the shared_data_pools name that
// ListScenarioDataPoolBindings joins onto each binding. A pool rename writes
// only shared_data_pools, so it leaves SchedulerContentVersion unchanged.
// Callers that skip a scenario reload on an unchanged content revision pair the
// two values so a rename on another replica still reaches their cache.
//
// The pool's updated_at is part of the fingerprint because every rename
// advances it (UpdateDataPoolIfUnchanged never reuses a token), so a rename
// and its reversal inside one reload cannot produce the value read before the
// reload. Row edits do not touch updated_at and leave the value unchanged.
func (s *SQLiteStore) ScenarioDataPoolNamesVersion() (string, error) {
	rows, err := s.db.Query(`SELECT b.id, COALESCE(p.name, ''), COALESCE(CAST(p.updated_at AS TEXT), '')
		FROM scenario_data_pool_bindings b
		LEFT JOIN shared_data_pools p ON p.id = b.pool_id
		ORDER BY b.id`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	digest := sha256.New()
	for rows.Next() {
		var bindingID, poolName, poolUpdatedAt string
		if err := rows.Scan(&bindingID, &poolName, &poolUpdatedAt); err != nil {
			return "", err
		}
		for _, field := range []string{bindingID, poolName, poolUpdatedAt} {
			// Length-prefixed so no choice of names can make two different
			// row sets hash the same byte stream.
			var size [8]byte
			binary.BigEndian.PutUint64(size[:], uint64(len(field)))
			digest.Write(size[:])
			digest.Write([]byte(field))
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
