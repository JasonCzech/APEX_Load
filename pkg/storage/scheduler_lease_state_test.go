package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// HA-13: the lease row read for display reports a missing row, a held lease
// and a released one (kept with its owner and generation, expired).
func TestSchedulerLeaseStateContextReportsHeldReleasedAndMissing(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkSchedulerLeaseStateContext(t, store)
}

// checkSchedulerLeaseStateContext is shared by the SQLite test above and its
// postgres_integration variant.
func checkSchedulerLeaseStateContext(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()

	if _, found, err := store.SchedulerLeaseStateContext(ctx, ExecutionLeaseName); err != nil || found {
		t.Fatalf("missing row: found=%v err=%v, want not found", found, err)
	}
	acquired, lease, err := store.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, "controller-a/0123456789abcdef/1", time.Now(), time.Minute)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("acquire: %v %v %+v", acquired, err, lease)
	}
	state, found, err := store.SchedulerLeaseStateContext(ctx, ExecutionLeaseName)
	if err != nil || !found {
		t.Fatalf("held row: found=%v err=%v", found, err)
	}
	if state.OwnerID != lease.OwnerID || state.Generation != lease.Generation || state.Generation == 0 || state.Expired ||
		!state.ExpiresAt.After(time.Now()) || state.AcquiredAt.IsZero() {
		t.Fatalf("held state = %+v, want the acquired term %+v unexpired", state, lease)
	}

	if err := store.ReleaseSchedulerLeaseContext(ctx, ExecutionLeaseName, lease.OwnerID); err != nil {
		t.Fatalf("release: %v", err)
	}
	state, found, err = store.SchedulerLeaseStateContext(ctx, ExecutionLeaseName)
	if err != nil || !found || !state.Expired || state.OwnerID != lease.OwnerID || state.Generation != lease.Generation {
		t.Fatalf("released state = %+v found=%v err=%v, want the same term, expired", state, found, err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.SchedulerLeaseStateContext(cancelled, ExecutionLeaseName); err == nil {
		t.Fatal("a cancelled read must fail, not block or answer")
	}
	if _, _, err := store.SchedulerLeaseStateContext(ctx, " "); err == nil {
		t.Fatal("an empty lease name must be refused")
	}
}
