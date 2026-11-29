package storage

import (
	"context"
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
	if acquired, _, err := s.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, first, time.Time{}, time.Minute); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	if owner, found, err := s.SchedulerLeaseOwnerContext(ctx, ExecutionLeaseName); err != nil || !found || owner != first {
		t.Fatalf("holder = (%q, %v, %v), want %q", owner, found, err, first)
	}
	if err := s.ReleaseSchedulerLeaseContext(ctx, ExecutionLeaseName, first); err != nil {
		t.Fatal(err)
	}
	// A released row still names its last owner.
	if owner, found, err := s.SchedulerLeaseOwnerContext(ctx, ExecutionLeaseName); err != nil || !found || owner != first {
		t.Fatalf("holder after release = (%q, %v, %v), want %q", owner, found, err, first)
	}
	if acquired, _, err := s.TryAcquireSchedulerLeaseTermContext(ctx, ExecutionLeaseName, second, time.Time{}, time.Minute); err != nil || !acquired {
		t.Fatalf("second acquire = (%v, %v)", acquired, err)
	}
	if err := s.SaveTest(&TestRecord{ID: "owner-fence-test", Name: "owner fence", ProjectID: DefaultProjectID, Status: "QUEUED"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	preparation := Preparation{ID: "owner-fence-prep", ProjectID: DefaultProjectID, TestID: "owner-fence-test", ExecutionRevision: strings.Repeat("f", 64), IdempotencyKey: "k", OwnerFence: first, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	_, err := s.CreatePreparation(preparation)
	if !errors.Is(err, ErrPreparationOwnerFenceNotHeld) || !errors.Is(err, ErrPreparationConflict) {
		t.Fatalf("create under an ended term = %v, want ErrPreparationOwnerFenceNotHeld (an ErrPreparationConflict)", err)
	}
	preparation.OwnerFence = second
	if _, err := s.CreatePreparation(preparation); err != nil {
		t.Fatalf("create under the current term: %v", err)
	}
	preparation.ID, preparation.IdempotencyKey = "owner-fence-prep-2", "k2"
	if _, err := s.CreatePreparation(preparation); !errors.Is(err, ErrPreparationConflict) || errors.Is(err, ErrPreparationOwnerFenceNotHeld) {
		t.Fatalf("second open preparation = %v, want a plain ErrPreparationConflict", err)
	}
}
