//go:build postgres_integration

package api

import (
	"context"
	"errors"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// The start-up wrapping-key check on PostgreSQL: the canary lives in
// app_settings, written insert-if-absent and compare-and-swapped on rebind.
func TestInstallationWrappingKeyCheckPostgres(t *testing.T) {
	store, _, _ := openContentRefreshPostgres(t)
	ctx := context.Background()
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatalf("first check: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatalf("same key: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, other, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("other key = %v, want a mismatch", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, other, true); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); !errors.Is(err, errInstallationWrappingKeyMismatch) {
		t.Fatalf("old key after rebind = %v, want a mismatch", err)
	}
}

// HA-05 x HA-16 on PostgreSQL: a run ended through the store's terminal write
// keeps only its sealed pinned secrets, which judge the first canary's key; a
// row written before HA-16 still counts by its token.
func TestFirstCanaryJudgesTheKeyByWhatRetiredRunsKeepPostgres(t *testing.T) {
	ctx := context.Background()
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")
	t.Run("retired pinned secrets", func(t *testing.T) {
		store, _, _ := openContentRefreshPostgres(t)
		sealRetiredRun(t, store, installed, "ended-run", "COMPLETE", retiredRunFixture{pinned: retiredRunPinnedSecrets})
		sealRetiredRun(t, store, installed, "ended-journal", "FAILED", retiredRunFixture{pinned: retiredRunPinnedSecrets, journal: true})
		sealRetiredRun(t, store, installed, "ended-bare", "ABORTED", retiredRunFixture{})
		found, err := probingServer(t, store, other).installationSealedDataProbe(ctx, other)
		if err != nil || found.opened != 0 || found.retainedRefused != 2 || found.staleRefused != 0 {
			t.Fatalf("probe = %+v, %v; want both retired pinned-secret keys refused", found, err)
		}
		wrong := probingServer(t, store, other)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, wrong.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyUnverified) || canaryRecorded(store) {
			t.Fatalf("first check = %v, recorded %v; want an unverified-sealed-data mismatch", err, canaryRecorded(store))
		}
		right := probingServer(t, store, installed)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, installed, false, right.installationSealedDataProbe); err != nil || !canaryRecorded(store) {
			t.Fatalf("the installation's key = %v, recorded %v", err, canaryRecorded(store))
		}
	})
	t.Run("a row written before HA-16", func(t *testing.T) {
		store, _, _ := openContentRefreshPostgres(t)
		sealContinueRuns(t, store, installed, map[string]string{"ended-run": "COMPLETE"})
		found, err := probingServer(t, store, other).installationSealedDataProbe(ctx, other)
		if err != nil || found.staleRefused != 1 || found.opened != 0 {
			t.Fatalf("probe = %+v, %v; want the ended run's token refused", found, err)
		}
	})
}

// HA-05 on PostgreSQL: the first-canary probe samples the other stores the key
// wrapper seals (storage.SampleSealedKeys) and binds each envelope as its
// store does.
func TestStoredSealedDataJudgesTheFirstCanaryPostgres(t *testing.T) {
	store, _, _ := openContentRefreshPostgres(t)
	checkStoredSealedDataJudgesTheFirstCanary(t, store)
}

// HA-05 on PostgreSQL: a rotated installation's current key is accepted once
// a check reaches rows sealed under it; a wrong key never is.
func TestRotatedInstallationAcceptsItsCurrentKeyPostgres(t *testing.T) {
	checkRotatedInstallationAcceptsItsCurrentKey(t, func(t *testing.T) *storage.SQLiteStore {
		store, _, _ := openContentRefreshPostgres(t)
		return store
	})
}

// HA-05 on PostgreSQL: a controller with no wrapping key walks every store
// before it concludes that the installation requires no key.
func TestKeylessRequirementCheckWalksEveryStorePostgres(t *testing.T) {
	checkKeylessRequirementCheckWalksEveryStore(t, func(t *testing.T) *storage.SQLiteStore {
		store, _, _ := openContentRefreshPostgres(t)
		return store
	})
}

// HA-05 on PostgreSQL (review round 5): a key that opens nothing records the
// first canary only once its walk has read every store to its end.
func TestWrongKeyWalksEveryStoreBeforeTheFirstCanaryPostgres(t *testing.T) {
	checkWrongKeyWalksEveryStoreBeforeTheFirstCanary(t, func(t *testing.T) *storage.SQLiteStore {
		store, _, _ := openContentRefreshPostgres(t)
		return store
	})
}
