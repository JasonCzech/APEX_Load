//go:build postgres_integration

package api

import (
	"database/sql"
	"fmt"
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
	t.Run("lost takeover answer under scale-out", func(t *testing.T) {
		store, _, _ := openContentRefreshPostgres(t)
		checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewalMode(t, store, true, adoptNone)
	})
	for _, adopt := range lostTakeoverAdoptions {
		t.Run(fmt.Sprintf("lost takeover answer then a %s under scale-out", adopt), func(t *testing.T) {
			store, _, _ := openContentRefreshPostgres(t)
			checkLostTakeoverRenewalAnswerIsCountedByTheNextRenewalMode(t, store, true, adopt)
		})
	}
	t.Run("in-place generation advance under scale-out", func(t *testing.T) {
		store, replica, rebind := openContentRefreshPostgres(t)
		checkScaleOutRenewalAdoptsAnInPlaceGenerationAdvance(t, store, postgresInPlaceLeaseAdvance(replica, rebind))
	})
	t.Run("fast-forward adoption takes only an in-place advance", func(t *testing.T) {
		store, replica, rebind := openContentRefreshPostgres(t)
		checkFastForwardAdoptionTakesOnlyAnInPlaceAdvance(t, store, postgresInPlaceLeaseAdvance(replica, rebind))
	})
	t.Run("local fence", func(t *testing.T) {
		store, _, _ := openContentRefreshPostgres(t)
		checkRenewalThatFollowsAnotherTermRefusesTheTokenLocally(t, store)
	})
}

// postgresInPlaceLeaseAdvance advances the execution lease row's generation in
// place under its owner, as a Q3 pool rebind does (owner and acquired_at
// kept), from a slot-aware session.
func postgresInPlaceLeaseAdvance(replica *sql.DB, rebind func(string) string) func(token string, generation uint64) error {
	return func(token string, generation uint64) error {
		tx, err := replica.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			return err
		}
		if _, err := tx.Exec(rebind(`UPDATE scheduler_leases SET generation = ? WHERE name = ? AND owner_id = ?`), int64(generation), executionLeaseName, token); err != nil {
			return err
		}
		return tx.Commit()
	}
}
