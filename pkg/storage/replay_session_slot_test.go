package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReplaySessionSlotSQLiteGuardsLookupAndIdleRelease(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "session-slot.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	ctx := context.Background()

	// Slot 0 acquisition succeeds and records slot + lease owner cleanly.
	res, err := store.TryAcquireReplaySessionLeaseWithSlot(ctx, "sess-slot0", "tok-0", DefaultProjectID, time.Minute, 100, 10, 0, "primary/nonce/1")
	if err != nil || res != ReplaySessionLeaseAcquired {
		t.Fatalf("TryAcquireReplaySessionLeaseWithSlot(0) = (%v, %v), want acquired", res, err)
	}

	info, err := store.LookupReplaySessionLeaseContext(ctx, "sess-slot0")
	if err != nil {
		t.Fatalf("LookupReplaySessionLeaseContext: %v", err)
	}
	if !info.Exists || info.Expired || info.ExecutionSlot != 0 || info.ExecutionLeaseOwner != "primary/nonce/1" || info.State != replaySessionStateActive {
		t.Fatalf("unexpected routing info: %+v", info)
	}

	// Missing session reports Exists=false.
	missing, err := store.LookupReplaySessionLeaseContext(ctx, "no-such-session")
	if err != nil || missing.Exists {
		t.Fatalf("missing lookup = (%+v, %v), want Exists=false", missing, err)
	}

	// SQLite trigger must refuse execution_slot != 0.
	if _, err := store.TryAcquireReplaySessionLeaseWithSlot(ctx, "sess-slot1", "tok-1", DefaultProjectID, time.Minute, 100, 10, 1, "worker/nonce/2"); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatalf("expected SQLite trigger refusal for slot 1 session, got %v", err)
	}

	// Idle execution lease release must block while an active session holds the slot.
	ok, term0, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary/nonce/1", time.Now().UTC(), time.Minute)
	if err != nil || !ok {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: ok=%v err=%v", ok, err)
	}
	released, err := store.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, ExecutionLeaseName, "primary/nonce/1", term0.Generation)
	if err != nil || released {
		t.Fatalf("idle release while session active = (%v, %v), want (false, nil)", released, err)
	}

	// Retaining (terminal) keeps live-owner idle release blocked for that process
	// (SO-38), even after in-process term rotation, while a restarted process with
	// a new nonce is not blocked by the dead previous process's retained tombstone.
	retained, err := store.RetainReplaySessionLease(ctx, "sess-slot0", "tok-0", DefaultProjectID, time.Minute)
	if err != nil || !retained {
		t.Fatalf("RetainReplaySessionLease = (%v, %v), want (true, nil)", retained, err)
	}
	retainedInfo, err := store.LookupReplaySessionLeaseContext(ctx, "sess-slot0")
	if err != nil || !retainedInfo.Exists || retainedInfo.State != replaySessionStateRetained {
		t.Fatalf("retained lookup = (%+v, %v)", retainedInfo, err)
	}
	released, err = store.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, ExecutionLeaseName, "primary/nonce/1", term0.Generation)
	if err != nil || released {
		t.Fatalf("idle release while live owner retains session = (%v, %v), want (false, nil)", released, err)
	}
	rotated, rotTerm, err := store.RotateSchedulerLeaseTerm(ctx, ExecutionLeaseName, "primary/nonce/1", term0.Generation, "primary/nonce/2", time.Minute, nil)
	if err != nil || !rotated {
		t.Fatalf("RotateSchedulerLeaseTerm = (%v, %v)", rotated, err)
	}
	released, err = store.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, ExecutionLeaseName, "primary/nonce/2", rotTerm.Generation)
	if err != nil || released {
		t.Fatalf("idle release across same-process rotation with retained session = (%v, %v), want (false, nil)", released, err)
	}
	if err := store.ReleaseSchedulerLease(ExecutionLeaseName, "primary/nonce/2"); err != nil {
		t.Fatalf("ReleaseSchedulerLease: %v", err)
	}
	okRestart, termRestart, err := store.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary/nonce-restarted/1", time.Now().UTC(), time.Minute)
	if err != nil || !okRestart {
		t.Fatalf("TryAcquireSchedulerLeaseTerm(restarted) = (%v, %v)", okRestart, err)
	}
	released, err = store.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, ExecutionLeaseName, "primary/nonce-restarted/1", termRestart.Generation)
	if err != nil || !released {
		t.Fatalf("idle release for restarted process after retained tombstone = (%v, %v), want (true, nil)", released, err)
	}

	// SQLite dead-slot sweep is a safe no-op.
	if swept, err := store.SweepDeadSlotReplaySessionLeasesContext(ctx); err != nil || swept != 0 {
		t.Fatalf("SQLite SweepDeadSlotReplaySessionLeasesContext = (%d, %v), want (0, nil)", swept, err)
	}
}

func TestExecutionLeaseProcessKeyTable(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"worker1/nonceA/1", "worker1/nonceA/2", true},
		{"w/slash/nonceA/9", "w/slash/nonceA/10", true},
		{"worker1/nonceA/1", "worker1/nonceB/1", false},
		{"worker1/1", "worker1/2", false},
		{"worker1", "worker1", true},
		{"a//1", "a//2", false},
		{"", "", false},
	}
	for _, tc := range cases {
		if got := SameExecutionLeaseProcess(tc.a, tc.b); got != tc.want {
			t.Errorf("SameExecutionLeaseProcess(%q, %q) = %v, want %v (keys %q, %q)",
				tc.a, tc.b, got, tc.want, ExecutionLeaseProcessKey(tc.a), ExecutionLeaseProcessKey(tc.b))
		}
	}
}
