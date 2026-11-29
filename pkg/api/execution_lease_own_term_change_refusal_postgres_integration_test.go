//go:build postgres_integration

package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review round 15 on PostgreSQL: the lease holder read and the own-term
// exemption after an ambiguous idle release or a rotation that steps down.
func TestPostgresOwnTermChangeIsNotALossUnderARefusal(t *testing.T) {
	newStore := func(t *testing.T) *storage.SQLiteStore {
		store, _, _ := openContentRefreshPostgres(t)
		return store
	}
	t.Run("ambiguous idle release holding the own token", func(t *testing.T) {
		checkAmbiguousIdleReleaseHoldingOwnToken(t, newStore(t))
	})
	t.Run("rotation that steps down", func(t *testing.T) {
		checkRotationThatStepsDownIsNotALoss(t, newStore)
	})
}
