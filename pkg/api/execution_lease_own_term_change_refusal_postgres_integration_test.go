//go:build postgres_integration

package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review rounds 15 and 16 on PostgreSQL: the lease holder read and the
// previous owner an acquisition reports decide on a refusal seen while
// leading, after an ambiguous idle release or a rotation that steps down, with
// and without another controller holding the lease in between.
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
