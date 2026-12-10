package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestR2StrictExecutionLeaseNamesAndSetTestExecutionSlotGuard(t *testing.T) {
	if slot, err := resolveFencedExecutionSlotForMode(ExecutionLeaseName, false); err != nil || slot != 0 {
		t.Fatalf("resolveFencedExecutionSlotForMode(primary, prod) = (%d, %v), want (0, nil)", slot, err)
	}
	if slot, err := resolveFencedExecutionSlotForMode("controller-execution-slot-3", false); err != nil || slot != 3 {
		t.Fatalf("resolveFencedExecutionSlotForMode(slot-3, prod) = (%d, %v), want (3, nil)", slot, err)
	}
	for _, invalid := range []string{"", "other-lease", "deployment-lease", "scenario-scheduler", "secret-reference-mutation/abc", "controller-execution-slot-0", "controller-execution-slot-abc"} {
		if _, err := resolveFencedExecutionSlotForMode(invalid, false); err == nil {
			t.Fatalf("resolveFencedExecutionSlotForMode(%q, prod) succeeded, want error", invalid)
		}
	}
	for _, invalidInTest := range []string{"", "scenario-scheduler", "secret-reference-mutation/abc", "controller-execution-slot-0", "controller-execution-slot-abc"} {
		if _, err := resolveFencedExecutionSlot(invalidInTest); err == nil {
			t.Fatalf("resolveFencedExecutionSlot(%q) succeeded, want error", invalidInTest)
		}
	}
	if slot, err := resolveFencedExecutionSlot("synthetic-test-lease"); err != nil || slot != 0 {
		t.Fatalf("resolveFencedExecutionSlot(synthetic) = (%d, %v), want (0, nil)", slot, err)
	}
	if err := checkSetTestExecutionSlotAllowed(false); err == nil {
		t.Fatal("checkSetTestExecutionSlotAllowed(false) succeeded, want production-binary refusal")
	}
	if err := checkSetTestExecutionSlotAllowed(true); err != nil {
		t.Fatalf("checkSetTestExecutionSlotAllowed(true) failed: %v", err)
	}
}

func TestR2RollbackToSavepointSQLSyntaxVariants(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		{"ROLLBACK TO sp1", true},
		{"  rollback   to   savepoint  sp_2 ; ", true},
		{"ROLLBACK TRANSACTION TO SAVEPOINT sp3", true},
		{"rollback work to sp4", true},
		{"/* leading comment */ ROLLBACK TO sp5", true},
		{"-- line comment\nROLLBACK TO sp6", true},
		{"ROLLBACK", false},
		{"ROLLBACK TRANSACTION", false},
		{"ROLLBACK WORK", false},
		{"SELECT 'ROLLBACK TO sp1'", false},
		{"RELEASE SAVEPOINT sp1", false},
		{"SAVEPOINT sp1", false},
	}
	for _, tc := range cases {
		if got := statementIsRollbackToSavepoint(tc.query); got != tc.want {
			t.Fatalf("statementIsRollbackToSavepoint(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestR2ControllerScaleStateRevisionAndCAS(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "r2-scale-state.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	checkR2ControllerScaleStateRevisionAndCAS(t, store, context.Background())
}

func checkR2ControllerScaleStateRevisionAndCAS(t *testing.T, store *SQLiteStore, ctx context.Context) {
	t.Helper()
	acquired, lease, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "r2-primary-cas", time.Now().UTC(), time.Minute)
	if err != nil || !acquired || lease == nil {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: (%v, %+v, %v)", acquired, lease, err)
	}

	initial, err := store.GetControllerScaleStateContext(ctx)
	if err != nil {
		t.Fatalf("GetControllerScaleStateContext(initial): %v", err)
	}
	if initial.Revision != 1 {
		t.Fatalf("initial Revision = %d, want 1", initial.Revision)
	}

	// Wrong expectedRevision fails CAS cleanly without mutating.
	held, matched, cur, err := store.CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx, lease.OwnerID, lease.Generation, 2, ControllerScaleState{DesiredSlots: 1})
	if err != nil || !held || matched || cur.Revision != 1 {
		t.Fatalf("CAS mismatch = (held=%v, matched=%v, cur=%+v, err=%v)", held, matched, cur, err)
	}

	// Matching initial expectedRevision=1 updates row and bumps Revision=2.
	held, matched, rev2, err := store.CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx, lease.OwnerID, lease.Generation, 1, ControllerScaleState{DesiredSlots: 1})
	if err != nil || !held || !matched || rev2.Revision != 2 {
		t.Fatalf("CAS update = (held=%v, matched=%v, rev=%+v, err=%v)", held, matched, rev2, err)
	}

	// Stale expectedRevision=1 now fails CAS and returns current revision=2.
	held, matched, cur, err = store.CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx, lease.OwnerID, lease.Generation, 1, ControllerScaleState{DesiredSlots: 1})
	if err != nil || !held || matched || cur.Revision != 2 {
		t.Fatalf("CAS stale rev=1 = (held=%v, matched=%v, cur=%+v, err=%v)", held, matched, cur, err)
	}

	// Unconditional Save bumps Revision to 3.
	held, rev3, err := store.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, lease.OwnerID, lease.Generation, ControllerScaleState{DesiredSlots: 1})
	if err != nil || !held || rev3.Revision != 3 {
		t.Fatalf("SaveControllerScaleStateIfPrimaryLeaseHeld = (held=%v, rev=%+v, err=%v)", held, rev3, err)
	}
}
