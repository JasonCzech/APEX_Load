package storage

import (
	"database/sql"
	"fmt"
	"strings"
)

// Fleet pool membership had two independent sources of truth: fleet_pool_members
// rows, and a single-valued generator_metadata.fleet_pool_id pointer that the
// generator PATCH endpoint wrote. Readers unioned them, so the two could
// disagree and a generator could count toward two pools at once.
//
// A pool carries at most one domain, so that ambiguity makes domain scoping
// unenforceable: the same generator could be claimed by two domains. These
// helpers make fleet_pool_members authoritative and keep the legacy pointer
// consistent with it.

// alignGeneratorMetadataPoolPointers points the legacy single-valued column at
// whichever pool the members table says owns the generator, so the two
// sources cannot disagree. It runs on every start (init): the unique index on
// fleet_pool_members(generator_id) keeps a generator in one pool, but
// replaceFleetPoolMembersTx adds member rows without updating the pointer.
func (s *SQLiteStore) alignGeneratorMetadataPoolPointers() error {
	// Write only when a pointer is out of line, so a read-only database at
	// the baseline still opens.
	var misaligned bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM generator_metadata
		WHERE EXISTS (SELECT 1 FROM fleet_pool_members m WHERE m.generator_id = generator_metadata.generator_id)
			AND COALESCE(fleet_pool_id, '') != (SELECT m.pool_id FROM fleet_pool_members m WHERE m.generator_id = generator_metadata.generator_id))`).Scan(&misaligned); err != nil {
		return fmt.Errorf("inspect generator metadata pool pointers: %w", err)
	}
	if !misaligned {
		return nil
	}
	if _, err := s.db.Exec(`UPDATE generator_metadata
		SET fleet_pool_id = (SELECT m.pool_id FROM fleet_pool_members m WHERE m.generator_id = generator_metadata.generator_id)
		WHERE EXISTS (SELECT 1 FROM fleet_pool_members m WHERE m.generator_id = generator_metadata.generator_id)
			AND COALESCE(fleet_pool_id, '') != (SELECT m.pool_id FROM fleet_pool_members m WHERE m.generator_id = generator_metadata.generator_id)`); err != nil {
		return fmt.Errorf("align generator metadata pool pointers: %w", err)
	}
	return nil
}

// FleetPoolIDForGenerator returns the pool that owns a generator, or "" when it
// is unassigned. Callers use it to reject a cross-pool claim with a message
// naming the pool that already holds the generator.
func (s *SQLiteStore) FleetPoolIDForGenerator(generatorID string) (string, error) {
	generatorID = strings.TrimSpace(generatorID)
	if generatorID == "" {
		return "", nil
	}
	var poolID string
	err := s.db.QueryRow(`SELECT pool_id FROM fleet_pool_members WHERE generator_id = ?`, generatorID).Scan(&poolID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(poolID), nil
}
