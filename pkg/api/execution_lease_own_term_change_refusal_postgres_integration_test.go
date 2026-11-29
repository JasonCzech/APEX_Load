//go:build postgres_integration

package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review rounds 15 to 17 on PostgreSQL: the lease holder read and the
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
	// Review round 17: a refused attempt that reads one of this replica's own
	// tokens on the row keeps the row's last owner its own.
	t.Run("refusal first seen after an own-token refused attempt", func(t *testing.T) {
		checkRefusalFirstSeenAfterAnOwnTokenRefusedAttempt(t, newStore(t))
	})
}

// Review round 17: PostgreSQL reports a renewal as SQLite does (same
// generation, the token itself as the previous owner), and a renewal that
// took the row over from another owner ends the term.
func TestPostgresLeaderRenewalThatFollowsAnotherTermStepsDown(t *testing.T) {
	store, _, _ := openContentRefreshPostgres(t)
	checkLeaderRenewalThatFollowsAnotherTerm(t, store)
}

// Review round 18 on PostgreSQL: the renewal after a lost takeover answer
// counts that takeover, and an ended term's token is refused by the local
// fence while the row still names it.
func TestPostgresRenewalThatFollowsAnotherTermAfterALostAnswerAndTheLocalFence(t *testing.T) {
	t.Run("lost takeover answer", func(t *testing.T) {
		store, _, _ := openContentRefreshPostgres(t)
		checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewal(t, store)
	})
	t.Run("local fence", func(t *testing.T) {
		store, _, _ := openContentRefreshPostgres(t)
		checkRenewalThatFollowsAnotherTermRefusesTheTokenLocally(t, store)
	})
}
