package storage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// PreparationIdempotencyKeyUsed tells a create that is a replay (answered by
// CreatePreparation from the existing row) from a new one, per test.
func TestPreparationIdempotencyKeyUsedRecognizesReplaysPerTest(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, id := range []string{"prep-key-a", "prep-key-b"} {
		if err := s.SaveTest(&TestRecord{ID: id, Name: id, ProjectID: DefaultProjectID, Status: "QUEUED"}); err != nil {
			t.Fatal(err)
		}
	}
	if used, err := s.PreparationIdempotencyKeyUsed("prep-key-a", "key-1"); err != nil || used {
		t.Fatalf("before any create = (%v, %v), want unused", used, err)
	}
	now := time.Now().UTC()
	if _, err := s.CreatePreparation(Preparation{ID: "prep-1", ProjectID: DefaultProjectID, TestID: "prep-key-a", ExecutionRevision: strings.Repeat("c", 64), IdempotencyKey: "key-1", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		testID, key string
		want        bool
	}{
		{"prep-key-a", "key-1", true},
		{"prep-key-a", "key-2", false},
		{"prep-key-b", "key-1", false},
		{"prep-key-a", "", false},
	} {
		if used, err := s.PreparationIdempotencyKeyUsed(tc.testID, tc.key); err != nil || used != tc.want {
			t.Errorf("PreparationIdempotencyKeyUsed(%q, %q) = (%v, %v), want %v", tc.testID, tc.key, used, err, tc.want)
		}
	}
}

// DiscardPreparation deletes only an exact, still-preparing row; the key is
// free again afterwards.
func TestDiscardPreparationDeletesOnlyAnExactPreparingRow(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.SaveTest(&TestRecord{ID: "discard-test", Name: "discard", ProjectID: DefaultProjectID, Status: "QUEUED"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	p, err := s.CreatePreparation(Preparation{ID: "discard-prep", ProjectID: DefaultProjectID, TestID: "discard-test", ExecutionRevision: strings.Repeat("d", 64), IdempotencyKey: "discard-key", CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		revision int64
		owner    string
	}{{p.Revision + 1, p.OwnerFence}, {p.Revision, "another-owner"}} {
		if discarded, err := s.DiscardPreparation(p.ID, tc.revision, tc.owner, ""); err != nil || discarded {
			t.Fatalf("discard at revision %d owner %q = (%v, %v), want refused", tc.revision, tc.owner, discarded, err)
		}
	}
	if discarded, err := s.DiscardPreparation(p.ID, p.Revision, p.OwnerFence, ""); err != nil || !discarded {
		t.Fatalf("exact discard = (%v, %v), want deleted", discarded, err)
	}
	if used, err := s.PreparationIdempotencyKeyUsed("discard-test", "discard-key"); err != nil || used {
		t.Fatalf("key after the discard = (%v, %v), want free", used, err)
	}
}

// Review round 3, M1: DiscardPreparation is fenced by the caller's execution
// term. A replica that captured an older term cannot discard a preparation of
// the live lease term (the live leader's, possibly bound to its running
// prepare-only start); the live leader can discard its own.
func TestDiscardPreparationIsFencedByTheCallersTerm(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.SaveTest(&TestRecord{ID: "live-prep-test", Name: "live", ProjectID: DefaultProjectID, Status: "QUEUED"}); err != nil {
		t.Fatal(err)
	}
	acquired, err := s.TryAcquireSchedulerLease(ExecutionLeaseName, "leader-c/term-3", time.Time{}, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	now := time.Now().UTC()
	live, err := s.CreatePreparation(Preparation{ID: "live-prep", ProjectID: DefaultProjectID, TestID: "live-prep-test", ExecutionRevision: strings.Repeat("e", 64), IdempotencyKey: "k", OwnerFence: "leader-c/term-3", CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	// A stale replica (term-2) read it and tries to discard it.
	for _, owner := range []string{live.OwnerFence, "leader-b/term-2"} {
		if discarded, err := s.DiscardPreparation(live.ID, live.Revision, owner, "leader-b/term-2"); err != nil || discarded {
			t.Fatalf("stale caller discard (owner %q) = (%v, %v), want refused", owner, discarded, err)
		}
	}
	// An unfenced caller cannot discard a fenced preparation either.
	if discarded, err := s.DiscardPreparation(live.ID, live.Revision, live.OwnerFence, ""); err != nil || discarded {
		t.Fatalf("unfenced caller discard = (%v, %v), want refused", discarded, err)
	}
	if _, err := s.GetPreparation(live.ID); err != nil {
		t.Fatalf("the live preparation is gone: %v", err)
	}
	// The live leader discards its own refused preparation.
	if discarded, err := s.DiscardPreparation(live.ID, live.Revision, live.OwnerFence, "leader-c/term-3"); err != nil || !discarded {
		t.Fatalf("live leader discard = (%v, %v), want deleted", discarded, err)
	}
}
