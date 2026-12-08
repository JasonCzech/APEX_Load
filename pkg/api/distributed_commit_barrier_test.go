package api

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

type delayedCoordinatedCommitClient struct {
	raceFakeGeneratorClient
	delay   time.Duration
	started atomic.Bool
}

func (c *delayedCoordinatedCommitClient) CommitWorkAt(ctx context.Context, _ string, _ uint64, startAt time.Time) (generatorrpc.WorkCommitResult, error) {
	if c.delay > 0 {
		timer := time.NewTimer(c.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return generatorrpc.WorkCommitResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	go func() {
		delay := time.Until(startAt)
		if delay > 0 {
			time.Sleep(delay)
		}
		c.started.Store(true)
	}()
	return generatorrpc.WorkCommitResult{Accepted: true}, nil
}

func TestCommitBarrierOutlivesEntireCommitAckWindow(t *testing.T) {
	timeout := 400 * time.Millisecond
	lead := distributedCommitStartLead(timeout)
	if lead <= distributedCommitAckTimeout(timeout) {
		t.Fatalf("commit lead %s must exceed ACK window %s", lead, distributedCommitAckTimeout(timeout))
	}
	fast := &delayedCoordinatedCommitClient{}
	slow := &delayedCoordinatedCommitClient{delay: 300 * time.Millisecond}
	backend := newDistributedExecutionBackend([]string{"fast", "slow"}, timeout, nil)
	startAt := time.Now().Add(lead)
	err := backend.commitDistributedWork(context.Background(), "test", 1, startAt, map[string]generatorClient{
		"fast": fast,
		"slow": slow,
	})
	if err != nil {
		t.Fatalf("commitDistributedWork: %v", err)
	}
	if fast.started.Load() || slow.started.Load() {
		t.Fatal("a generator started before the slow commit ACK completed")
	}
	deadline := time.Now().Add(lead + time.Second)
	for (!fast.started.Load() || !slow.started.Load()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !fast.started.Load() || !slow.started.Load() {
		t.Fatalf("coordinated generators did not start: fast=%v slow=%v", fast.started.Load(), slow.started.Load())
	}
}

type slowBarrierSaveStore struct {
	*storage.SQLiteStore
	delayNanos atomic.Int64
	saves      atomic.Int32
}

func (s *slowBarrierSaveStore) maybeDelay() {
	s.saves.Add(1)
	if d := time.Duration(s.delayNanos.Load()); d > 0 {
		time.Sleep(d)
	}
}

func (s *slowBarrierSaveStore) SaveTest(test *storage.TestRecord) error {
	s.maybeDelay()
	return s.SQLiteStore.SaveTest(test)
}

func (s *slowBarrierSaveStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, ownerID string) (bool, error) {
	s.maybeDelay()
	return s.SQLiteStore.SaveTestIfLeaseHeld(test, leaseName, ownerID)
}

func setupBarrierPersistenceRunner(t *testing.T, testID string) (*TestRunner, *slowBarrierSaveStore, *ManagedTest) {
	t.Helper()
	sqlStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "barrier.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })

	wrapped := &slowBarrierSaveStore{SQLiteStore: sqlStore}
	runner := NewTestRunner(2, NewHub(), wrapped)
	script := &dsl.Script{
		Name:     "barrier-script",
		Protocol: "http",
		Actions:  []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "https://example.test/"}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	run := &ManagedTest{
		ID:           testID,
		Name:         "Coordinated Barrier Retry Test",
		ProjectID:    storage.DefaultProjectID,
		Status:       "RUNNING",
		CreatedAt:    atMicrosecond(time.Now()),
		Duration:     time.Minute,
		DurationStr:  "1m",
		Groups:       []TestGroup{{Name: "default", ScriptName: script.Name, VUsers: 1}},
		TotalVUsers:  1,
		groupSpecs:   []engine.GroupConfig{{Name: "default", Script: script, VUsers: 1}},
		executionCtx: ctx,
		cancel:       cancel,
	}
	runner.mu.Lock()
	runner.tests[run.ID] = run
	runner.mu.Unlock()
	t.Cleanup(func() {
		runner.mu.Lock()
		delete(runner.tests, run.ID)
		runner.mu.Unlock()
	})
	if err := runner.saveManagedTestRecord(run); err != nil {
		t.Fatalf("seed SaveTest: %v", err)
	}
	wrapped.saves.Store(0)
	return runner, wrapped, run
}

func TestPersistFreshDistributedScheduledStartWidensLeadAfterSlowSave(t *testing.T) {
	runner, wrapped, run := setupBarrierPersistenceRunner(t, "barrier-retry-widen")
	wrapped.delayNanos.Store(int64(320 * time.Millisecond))

	startAt, err := persistFreshDistributedScheduledStart(runner, run, 10*time.Second)
	if err != nil {
		t.Fatalf("persistFreshDistributedScheduledStart returned error: %v", err)
	}
	if saves := wrapped.saves.Load(); saves < 2 {
		t.Fatalf("expected adaptive retry after initial >250ms save, got %d save(s)", saves)
	}
	minRemaining := distributedCommitAckTimeout(10*time.Second) + 250*time.Millisecond
	remaining := time.Until(startAt)
	if remaining <= minRemaining {
		t.Fatalf("remaining lead %s <= minimum safety window %s", remaining, minRemaining)
	}
	if remaining > coordinatedStartLeadBound {
		t.Fatalf("remaining lead %s exceeded coordinatedStartLeadBound %s", remaining, coordinatedStartLeadBound)
	}
}

func TestPersistFreshDistributedScheduledStartFailsClosedWhenMaxLeadExhausted(t *testing.T) {
	runner, wrapped, run := setupBarrierPersistenceRunner(t, "barrier-retry-fail")
	wrapped.delayNanos.Store(int64(300 * time.Millisecond))

	_, err := persistFreshDistributedScheduledStartWithMaxLead(runner, run, 100*time.Millisecond, distributedCommitStartLead(100*time.Millisecond))
	if err == nil || !strings.Contains(err.Error(), "coordinated start persistence repeatedly consumed the commit safety window") {
		t.Fatalf("err = %v, want commit safety window failure", err)
	}
	if saves := wrapped.saves.Load(); saves != 4 {
		t.Fatalf("saves = %d, want 4", saves)
	}
}
