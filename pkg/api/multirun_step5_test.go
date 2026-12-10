package api

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestPrometheusOperationalSnapshotAndLiveMetricsSkipTerminalRuns(t *testing.T) {
	runner := NewTestRunner(4, NewHub(), nil)
	now := time.Now().UTC()
	runner.mu.Lock()
	runner.tests["done-1"] = &ManagedTest{
		ID:        "done-1",
		Name:      "Done",
		Status:    "COMPLETE",
		CreatedAt: now,
		LiveMetrics: &LiveMetrics{
			Timestamp: now,
			Telemetry: &TelemetryHealth{CollectedAt: now},
		},
	}
	runner.tests["failed-1"] = &ManagedTest{
		ID:        "failed-1",
		Name:      "Failed",
		Status:    "FAILED",
		CreatedAt: now,
	}
	runner.tests["active-1"] = &ManagedTest{
		ID:          "active-1",
		Name:        "Active",
		Status:      "RUNNING",
		TotalVUsers: 5,
		CreatedAt:   now,
		LiveMetrics: &LiveMetrics{
			Timestamp: now,
			Telemetry: &TelemetryHealth{CollectedAt: now},
		},
	}
	runner.mu.Unlock()

	active, total, counts := runner.prometheusOperationalSnapshot()
	if total != 3 {
		t.Fatalf("totalCount = %d, want 3", total)
	}
	if counts["COMPLETE"] != 1 || counts["FAILED"] != 1 || counts["RUNNING"] != 1 {
		t.Fatalf("statusCounts = %+v, want COMPLETE=1 FAILED=1 RUNNING=1", counts)
	}
	if len(active) != 1 || active[0].ID != "active-1" {
		t.Fatalf("active operational projections = %+v, want only active-1", active)
	}

	liveSnap := runner.liveMetricsSnapshot()
	if len(liveSnap) != 1 || liveSnap[0].testID != "active-1" {
		t.Fatalf("liveMetricsSnapshot = %+v, want only active-1", liveSnap)
	}
}

func TestPersistTelemetryCheckpointThrottlesRapidCallsAndFlushesTerminalImmediately(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "checkpoint-throttle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	test := checkpointTestRun()
	test.executionGeneration = 0
	if err := store.SaveTest(&storage.TestRecord{
		ID:                test.ID,
		Name:              test.ID,
		RefKey:            test.RefKey,
		ProjectID:         test.ProjectID,
		StartTime:         test.CreatedAt,
		Status:            "RUNNING",
		InitialProvenance: test.initialArchiveProvenance,
	}); err != nil {
		t.Fatal(err)
	}
	durable, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	test.RefKey = durable.RefKey
	runner := &TestRunner{tests: map[string]*ManagedTest{test.ID: test}, historyStore: store}
	t.Cleanup(func() {
		runner.mu.Lock()
		stopTelemetryCheckpointTimerLocked(test)
		runner.mu.Unlock()
	})

	acceptCheckpointBatch(test, checkpointBatch(test, 1), test.CreatedAt.Add(time.Second))
	runner.persistTelemetryCheckpoint(test)
	_, rev1, err := store.LoadTelemetryCheckpoint(test.ID, test.RefKey, test.ProjectID, test.CreatedAt)
	if err != nil || rev1 == 0 {
		t.Fatalf("initial checkpoint failed: rev=%d err=%v", rev1, err)
	}

	// Second call within telemetryCheckpointMinInterval defers instead of blocking on DB immediately.
	acceptCheckpointBatch(test, checkpointBatch(test, 2), test.CreatedAt.Add(2*time.Second))
	runner.persistTelemetryCheckpoint(test)
	_, rev2, err := store.LoadTelemetryCheckpoint(test.ID, test.RefKey, test.ProjectID, test.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if rev2 != rev1 {
		t.Fatalf("expected rapid second checkpoint within interval to coalesce (rev2=%d, want %d)", rev2, rev1)
	}

	// Terminal flush must bypass throttling immediately.
	runner.mu.Lock()
	test.Status = "COMPLETE"
	runner.mu.Unlock()
	runner.persistTelemetryCheckpointImmediate(test)
	_, rev3, err := store.LoadTelemetryCheckpoint(test.ID, test.RefKey, test.ProjectID, test.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if rev3 <= rev1 {
		t.Fatalf("expected immediate terminal flush to advance revision past %d, got %d", rev1, rev3)
	}
}

func TestSaveLiveMetricsHistoryCoalescesMultiRunBatch(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "history-batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	now := time.Now().UTC().Truncate(time.Millisecond)
	runner := NewTestRunner(4, NewHub(), store)
	for _, id := range []string{"run-batch-a", "run-batch-b"} {
		if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: now}); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
		runner.mu.Lock()
		runner.tests[id] = &ManagedTest{ID: id, Name: id, Status: "RUNNING", CreatedAt: now}
		runner.mu.Unlock()
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i, id := range []string{"run-batch-a", "run-batch-b"} {
		wg.Add(1)
		go func(idx int, testID string) {
			defer wg.Done()
			errs <- runner.saveLiveMetricsHistory(testID, now.Add(time.Duration(idx)*time.Second), &LiveMetrics{
				Timestamp: now.Add(time.Duration(idx) * time.Second),
				TPS:       float64(10 + idx),
			})
		}(i, id)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("saveLiveMetricsHistory: %v", err)
		}
	}

	for _, id := range []string{"run-batch-a", "run-batch-b"} {
		h, err := store.GetHistory(id)
		if err != nil || len(h) != 1 {
			t.Fatalf("GetHistory(%s) = %d (%v), want 1", id, len(h), err)
		}
	}
}

type failingGoalSaveStore struct {
	*metricsStoreSpy
	failSave bool
}

func (f *failingGoalSaveStore) SaveTest(test *storage.TestRecord) error {
	if f.failSave {
		return fmt.Errorf("injected save failure")
	}
	return f.metricsStoreSpy.SaveTest(test)
}

func TestUpdateGoalTargetTPSPersistsOffLockAndRollsBackOnError(t *testing.T) {
	spy := &failingGoalSaveStore{metricsStoreSpy: &metricsStoreSpy{}}
	runner := NewTestRunner(4, NewHub(), spy)
	initialTPS := 50.0
	runner.mu.Lock()
	runner.tests["goal-run"] = &ManagedTest{
		ID:           "goal-run",
		Name:         "Goal Run",
		Status:       "RUNNING",
		ScenarioMode: "goal_oriented",
		Groups:       []TestGroup{{Name: "default", Protocol: "http", VUsers: 10}},
		GoalConfig:   &GoalConfig{TargetAverageTPS: &initialTPS},
		GoalTargets: map[string]GoalTargetStatus{
			"default": {Group: "default", TargetTPS: 50},
		},
	}
	runner.mu.Unlock()

	if _, err := runner.UpdateGoalTargetTPS("goal-run", "default", 100); err != nil {
		t.Fatalf("UpdateGoalTargetTPS(100): %v", err)
	}
	if got := runner.tests["goal-run"].GoalTargets["default"].TargetTPS; got != 100 {
		t.Fatalf("updated TargetTPS = %v, want 100", got)
	}

	spy.failSave = true
	if _, err := runner.UpdateGoalTargetTPS("goal-run", "default", 200); err == nil {
		t.Fatal("expected UpdateGoalTargetTPS error on store failure")
	}
	if got := runner.tests["goal-run"].GoalTargets["default"].TargetTPS; got != 100 {
		t.Fatalf("rolled back TargetTPS = %v, want 100", got)
	}
}
