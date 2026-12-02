package api

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestFairSharePrefersIdleActorWithinSameProject(t *testing.T) {
	server, _ := newTimeslotServer(t)
	now := time.Now().UTC()
	startedAt := now.Add(-10 * time.Second)
	older := now.Add(-5 * time.Second)
	newer := now.Add(-1 * time.Second)

	activeAlice := &ManagedTest{
		ID:               "active-alice",
		ProjectID:        "proj-a",
		Status:           "RUNNING",
		StartedBySubject: "user-alice",
		StartedAt:        &startedAt,
		TotalVUsers:      5,
	}
	queuedAlice := &ManagedTest{
		ID:               "queued-alice",
		ProjectID:        "proj-a",
		Status:           "PENDING",
		CreatedBySubject: "user-alice",
		PendingSince:     &older,
		CreatedAt:        older,
		TotalVUsers:      5,
	}
	queuedBob := &ManagedTest{
		ID:               "queued-bob",
		ProjectID:        "proj-a",
		Status:           "PENDING",
		CreatedBySubject: "user-bob",
		PendingSince:     &newer,
		CreatedAt:        newer,
		TotalVUsers:      5,
	}

	server.runner.mu.Lock()
	server.runner.tests[activeAlice.ID] = activeAlice
	server.runner.tests[queuedAlice.ID] = queuedAlice
	server.runner.tests[queuedBob.ID] = queuedBob
	t.Cleanup(func() {
		server.runner.mu.Lock()
		activeAlice.Status = "COMPLETE"
		queuedAlice.Status = "COMPLETE"
		queuedBob.Status = "COMPLETE"
		server.runner.mu.Unlock()
	})
	pending := []*ManagedTest{queuedAlice, queuedBob}
	server.runner.sortPendingTestsForFairShareWithTimeslotsLocked(pending, now, nil)
	server.runner.mu.Unlock()

	if pending[0].ID != queuedBob.ID {
		t.Fatalf("first sorted pending test = %q, want idle actor %q ahead of active actor %q", pending[0].ID, queuedBob.ID, queuedAlice.ID)
	}
}

func TestNextPromotablePendingTestAllowsOtherProjectWhileHoldingSameProjectHeadOfLine(t *testing.T) {
	server, store := newTimeslotServer(t)
	now := time.Now().UTC()
	for _, id := range []string{"proj-a", "proj-b"} {
		if err := store.SaveProject(&storage.Project{
			ID:   id,
			Name: id,
			Settings: storage.ProjectSettings{
				MaxConcurrentTests: 10,
				MaxVUsers:          20,
			},
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveProject(%s): %v", id, err)
		}
	}

	startedAt := now.Add(-10 * time.Second)
	pendLarge := now.Add(-4 * time.Second)
	pendSmallA := now.Add(-2 * time.Second)
	pendSmallB := now.Add(-1 * time.Second)
	activeA := &ManagedTest{ID: "run-active-a", ProjectID: "proj-a", Status: "RUNNING", TotalVUsers: 10, StartedAt: &startedAt}
	headLargeA := &ManagedTest{ID: "run-head-a", ProjectID: "proj-a", Status: "PENDING", TotalVUsers: 16, PendingSince: &pendLarge, CreatedAt: pendLarge}
	backfillA := &ManagedTest{ID: "run-backfill-a", ProjectID: "proj-a", Status: "PENDING", TotalVUsers: 4, PendingSince: &pendSmallA, CreatedAt: pendSmallA}
	pendingB := &ManagedTest{ID: "run-pending-b", ProjectID: "proj-b", Status: "PENDING", TotalVUsers: 4, PendingSince: &pendSmallB, CreatedAt: pendSmallB}

	server.runner.mu.Lock()
	server.runner.tests[activeA.ID] = activeA
	server.runner.tests[headLargeA.ID] = headLargeA
	server.runner.tests[backfillA.ID] = backfillA
	server.runner.tests[pendingB.ID] = pendingB
	t.Cleanup(func() {
		server.runner.mu.Lock()
		activeA.Status = "COMPLETE"
		headLargeA.Status = "COMPLETE"
		backfillA.Status = "COMPLETE"
		pendingB.Status = "COMPLETE"
		server.runner.mu.Unlock()
	})
	state := map[string]pendingQueueMetadataState{
		headLargeA.ID: {test: headLargeA, status: "PENDING", projectID: "proj-a", totalVUsers: 16},
		backfillA.ID:  {test: backfillA, status: "PENDING", projectID: "proj-a", totalVUsers: 4},
		pendingB.ID:   {test: pendingB, status: "PENDING", projectID: "proj-b", totalVUsers: 4},
	}
	server.runner.mu.Unlock()

	quotas := loadPendingProjectQuotaEvidence(store, state)

	server.runner.mu.Lock()
	picked := server.runner.nextPromotablePendingTestExcludingWithTimeslotsLocked(nil, now, nil, nil, quotas)
	server.runner.mu.Unlock()

	if picked == nil || picked.ID != pendingB.ID {
		t.Fatalf("picked = %#v, want eligible other-project run %q while holding %q head-of-line", picked, pendingB.ID, headLargeA.ID)
	}
}

func TestRunAdoptionBudgetsScaleWithinOrphanGrace(t *testing.T) {
	prepLow, claimLow, keeperLow := runAdoptionBudgetsForCount(2)
	if prepLow != runAdoptionPrepBudget || claimLow != runAdoptionClaimBudget || keeperLow != runAdoptionKeeperWait {
		t.Fatalf("small N budgets = (%v, %v, %v), want defaults (%v, %v, %v)", prepLow, claimLow, keeperLow, runAdoptionPrepBudget, runAdoptionClaimBudget, runAdoptionKeeperWait)
	}
	prepMed, claimMed, keeperMed := runAdoptionBudgetsForCount(12)
	if prepMed != prepLow || claimMed <= claimLow || keeperMed <= keeperLow {
		t.Fatalf("N=12 budgets (%v, %v, %v) did not scale claim/keeper above small N (%v, %v, %v)", prepMed, claimMed, keeperMed, prepLow, claimLow, keeperLow)
	}
	_, _, keeperHigh := runAdoptionBudgetsForCount(64)
	if keeperHigh >= defaultRunAdoptionGrace {
		t.Fatalf("scaled keeperWait %v must stay below defaultRunAdoptionGrace %v", keeperHigh, defaultRunAdoptionGrace)
	}
}
