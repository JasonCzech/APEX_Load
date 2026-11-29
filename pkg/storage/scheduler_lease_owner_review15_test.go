package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Review round 15: the execution lease holder read the controller uses after
// a term change of its own, and CreatePreparation's refusal when the lease no
// longer names the caller's term (told apart from other conflicts).
func TestSchedulerLeaseOwnerAndPreparationOwnerFence(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	checkSchedulerLeaseOwnerAndPreparationOwnerFence(t, s)
}

func checkSchedulerLeaseOwnerAndPreparationOwnerFence(t *testing.T, s *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	if owner, found, err := s.SchedulerLeaseOwnerContext(ctx, ExecutionLeaseName); err != nil || found || owner != "" {
		t.Fatalf("holder without a row = (%q, %v, %v), want none", owner, found, err)
	}
	const first, second = "lease-owner-a/n/1", "lease-owner-b/n/1"
	// Review round 16: every acquisition and renewal reports the owner the
	// row named before it, read in its own transaction.
	acquire := func(owner, wantPrevious string) {
		t.Helper()
		acquired, term, err := s.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, owner, time.Time{}, time.Minute)
		if err != nil || !acquired || term == nil {
			t.Fatalf("acquire %q = (%v, %+v, %v)", owner, acquired, term, err)
		}
		if !term.PreviousOwnerKnown || term.PreviousOwnerID != wantPrevious {
			t.Fatalf("acquire %q: previous owner (%q, known %v), want %q", owner, term.PreviousOwnerID, term.PreviousOwnerKnown, wantPrevious)
		}
	}
	acquire(first, "")
	acquire(first, first) // a renewal
	if owner, found, err := s.SchedulerLeaseOwnerContext(ctx, ExecutionLeaseName); err != nil || !found || owner != first {
		t.Fatalf("holder = (%q, %v, %v), want %q", owner, found, err, first)
	}
	if acquired, term, err := s.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, "lease-owner-c/n/1", time.Time{}, time.Minute); err != nil || acquired || term != nil {
		t.Fatalf("acquire of a held lease = (%v, %+v, %v), want refused", acquired, term, err)
	}
	if err := s.ReleaseSchedulerLeaseContext(ctx, ExecutionLeaseName, first); err != nil {
		t.Fatal(err)
	}
	// A released row still names its last owner.
	if owner, found, err := s.SchedulerLeaseOwnerContext(ctx, ExecutionLeaseName); err != nil || !found || owner != first {
		t.Fatalf("holder after release = (%q, %v, %v), want %q", owner, found, err, first)
	}
	// The released row still names first: second takes it over from first.
	acquire(second, first)
	if err := s.SaveTest(&TestRecord{ID: "owner-fence-test", Name: "owner fence", ProjectID: DefaultProjectID, Status: "QUEUED"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	preparation := Preparation{ID: "owner-fence-prep", ProjectID: DefaultProjectID, TestID: "owner-fence-test", ExecutionRevision: strings.Repeat("f", 64), IdempotencyKey: "k", OwnerFence: first, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	_, err := s.CreatePreparation(preparation)
	if !errors.Is(err, ErrPreparationOwnerFenceNotHeld) || !errors.Is(err, ErrPreparationConflict) {
		t.Fatalf("create under an ended term = %v, want ErrPreparationOwnerFenceNotHeld (an ErrPreparationConflict)", err)
	}
	if _, err := s.OpenPreparation("owner-fence-test"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("open preparation without one = %v, want sql.ErrNoRows", err)
	}
	preparation.OwnerFence = second
	created, err := s.CreatePreparation(preparation)
	if err != nil {
		t.Fatalf("create under the current term: %v", err)
	}
	if open, err := s.OpenPreparation("owner-fence-test"); err != nil || open.ID != created.ID || open.OwnerFence != second || open.State != "preparing" {
		t.Fatalf("open preparation = %+v, %v; want %s preparing under %q", open, err, created.ID, second)
	}
	preparation.ID, preparation.IdempotencyKey = "owner-fence-prep-2", "k2"
	if _, err := s.CreatePreparation(preparation); !errors.Is(err, ErrPreparationConflict) || errors.Is(err, ErrPreparationOwnerFenceNotHeld) {
		t.Fatalf("second open preparation = %v, want a plain ErrPreparationConflict", err)
	}
}
