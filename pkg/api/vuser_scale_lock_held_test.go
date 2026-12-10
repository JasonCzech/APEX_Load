package api

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// VUser scale saves stay under tr.mu (owner decision, WP5.4 review): a save
// that waits at commit holds the runner lock, so no other tr.mu holder can
// interleave with a reservation's write. These tests park the narrow write
// and run a competing tr.mu holder meanwhile; the competitor must wait and
// apply after the scale, never be overwritten or undone by it.

// gatedScaleStore models the tests row: SaveTest upserts, the narrow scale
// write is UPDATE ... WHERE id = ? (no status guard), DeleteTest removes the
// row. The first narrow write parks until release is closed.
type gatedScaleStore struct {
	*countingRampTestPersistence

	mu       sync.Mutex
	record   *storage.TestRecord
	entered  chan struct{}
	release  chan struct{}
	failNext bool
	once     sync.Once
}

func (s *gatedScaleStore) SaveTest(record *storage.TestRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cloned := *record
	s.record = &cloned
	return nil
}

func (s *gatedScaleStore) GetTest(id string) (*storage.TestRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record == nil || s.record.ID != id {
		return nil, nil
	}
	cloned := *s.record
	return &cloned, nil
}

func (s *gatedScaleStore) DeleteTest(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record != nil && s.record.ID == id {
		s.record = nil
	}
	return nil
}

func (s *gatedScaleStore) UpdateTestVUserScale(update storage.TestVUserScaleUpdate) (bool, error) {
	gated := false
	s.once.Do(func() { gated = true })
	if gated {
		close(s.entered)
		<-s.release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gated && s.failNext {
		return false, errors.New("injected commit failure")
	}
	if s.record == nil || s.record.ID != update.ID {
		return false, nil
	}
	s.record.TotalVUsers = update.TotalVUsers
	s.record.Groups = update.Groups
	return true, nil
}

func (s *gatedScaleStore) stored() *storage.TestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record == nil {
		return nil
	}
	cloned := *s.record
	return &cloned
}

func newGatedScaleRunner(t *testing.T, failNext bool) (*TestRunner, *gatedScaleStore, *ManagedTest) {
	t.Helper()
	runner := NewTestRunner(1, NewHub(), nil)
	store := &gatedScaleStore{countingRampTestPersistence: &countingRampTestPersistence{}, entered: make(chan struct{}), release: make(chan struct{}), failNext: failNext}
	runner.testStore = store
	runner.setExecutionBackend(&countingRampScaleBackend{})
	test := &ManagedTest{
		ID: "gated-scale-run", Status: "RUNNING", ScenarioMode: "vuser_driven", ProjectID: storage.DefaultProjectID, TotalVUsers: 2,
		CreatedAt: time.Now().UTC(),
		Groups: []TestGroup{
			{Name: "buyers", VUsers: 1, RuntimeState: "running", stageDriven: true, initialVUsers: 1, currentVUsers: 1, script: &dsl.Script{ID: "s1", Name: "checkout"}},
			{Name: "browsers", VUsers: 1, RuntimeState: "running", stageDriven: true, initialVUsers: 1, currentVUsers: 1, script: &dsl.Script{ID: "s2", Name: "browse"}},
		},
	}
	runner.tests[test.ID] = test
	if err := store.SaveTest(buildManagedTestRecord(test)); err != nil {
		t.Fatal(err)
	}
	return runner, store, test
}

// terminalize is what any terminal transition does under tr.mu: status,
// compaction (groups -> "ended", scripts released), full-row save.
func terminalizeScaleRun(t *testing.T, runner *TestRunner, test *ManagedTest) {
	t.Helper()
	runner.mu.Lock()
	defer runner.mu.Unlock()
	now := time.Now().UTC()
	test.Status = "COMPLETE"
	test.EndedAt = &now
	compactTerminalManagedTestLocked(test)
	if err := runner.saveManagedTestRecord(test); err != nil {
		t.Fatalf("terminal save: %v", err)
	}
}

func storedGroupStates(t *testing.T, record *storage.TestRecord) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, g := range decodeStoredGroups(record.Groups) {
		out[g.Name] = g.RuntimeState
	}
	if len(out) == 0 {
		raw, _ := json.Marshal(record.Groups)
		t.Fatalf("no groups decoded: %s", raw)
	}
	return out
}

// competeDuringScaleWrite starts the competitor once the scale's narrow write
// is parked, checks the runner lock is held for the write, then releases it.
func competeDuringScaleWrite(t *testing.T, runner *TestRunner, store *gatedScaleStore, competitor func()) {
	t.Helper()
	<-store.entered
	if runner.mu.TryLock() {
		runner.mu.Unlock()
		t.Fatal("the VUser scale write ran without tr.mu held")
	}
	competed := make(chan struct{})
	go func() {
		defer close(competed)
		competitor()
	}()
	select {
	case <-competed:
		t.Fatal("a tr.mu holder ran while the scale write was parked")
	case <-time.After(100 * time.Millisecond):
	}
	close(store.release)
	<-competed
}

// A full-row save (here a group claimed as stopping) issued while a scale's
// write is in flight lands after it, so the durable groups keep "stopping".
func TestScaleWriteCannotRegressConcurrentFullRowSave(t *testing.T) {
	runner, store, test := newGatedScaleRunner(t, false)
	done := make(chan error, 1)
	go func() { done <- runner.scaleVUsersNow(test.ID, "buyers", 5, true) }()
	competeDuringScaleWrite(t, runner, store, func() {
		runner.mu.Lock()
		defer runner.mu.Unlock()
		test.Groups[1].RuntimeState = "stopping"
		if err := runner.saveManagedTestRecord(test); err != nil {
			t.Error(err)
		}
	})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if states := storedGroupStates(t, store.stored()); states["browsers"] != "stopping" {
		t.Fatalf("durable browsers state = %q, want the later full-row save's stopping", states["browsers"])
	}
}

// A run finished and deleted while a scale's write is in flight stays
// deleted: the scale's write lands first.
func TestScaleWriteCannotResurrectDeletedRun(t *testing.T) {
	runner, store, test := newGatedScaleRunner(t, false)
	done := make(chan error, 1)
	go func() { done <- runner.scaleVUsersNow(test.ID, "buyers", 5, true) }()
	competeDuringScaleWrite(t, runner, store, func() {
		terminalizeScaleRun(t, runner, test)
		runner.mu.Lock()
		delete(runner.tests, test.ID)
		runner.mu.Unlock()
		_ = store.DeleteTest(test.ID)
	})
	<-done
	if record := store.stored(); record != nil {
		t.Fatalf("deleted run was written again (status %s)", record.Status)
	}
}

// A failed scale write is reverted before a concurrent terminal transition
// runs, so the transition's compaction stands.
func TestFailedScaleWriteRevertCannotUndoTerminalCompaction(t *testing.T) {
	runner, store, test := newGatedScaleRunner(t, true)
	done := make(chan error, 1)
	go func() { done <- runner.scaleVUsersNow(test.ID, "buyers", 5, true) }()
	competeDuringScaleWrite(t, runner, store, func() { terminalizeScaleRun(t, runner, test) })
	if err := <-done; err == nil {
		t.Fatal("expected the injected write failure")
	}
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	if g := test.Groups[0]; g.RuntimeState != "ended" || g.script != nil {
		t.Fatalf("terminal run's group after the failed scale: state %q script %v (want ended, nil)", g.RuntimeState, g.script != nil)
	}
}

// A group claimed as stopping while a failing scale write is in flight keeps
// the claim: the revert runs before the claim.
func TestFailedScaleWriteRevertCannotClobberGroupStopping(t *testing.T) {
	runner, store, test := newGatedScaleRunner(t, true)
	done := make(chan error, 1)
	go func() { done <- runner.scaleVUsersNow(test.ID, "buyers", 5, true) }()
	competeDuringScaleWrite(t, runner, store, func() {
		runner.mu.Lock()
		test.Groups[0].RuntimeState = "stopping"
		runner.mu.Unlock()
	})
	<-done
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	if s := test.Groups[0].RuntimeState; s != "stopping" {
		t.Fatalf("group RuntimeState = %q, want stopping", s)
	}
}
