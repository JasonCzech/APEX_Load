package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// preparedReadyBackend runs a prepare-only start up to awaitPreparedStart and
// reports what it returns.
type preparedReadyBackend struct {
	result chan error
}

func (b *preparedReadyBackend) Run(tr *TestRunner, test *ManagedTest) {
	b.result <- tr.awaitPreparedStart(test)
}

// The participant half of the check: a prepared run whose placement uses a
// generator that let the term's generation lapse cannot start, while one on
// other generators can.
func TestPreparedRunGeneratorLapseNamesALapsedParticipant(t *testing.T) {
	runner, _, _, generation, owner := rotationTestRunner(t)
	backend := runner.execution.(*distributedExecutionBackend)
	test := &ManagedTest{ID: "prepared-on-a", Status: "INITIALIZING", GeneratorShards: []GeneratorShardSummary{{Group: "g", Target: "gen-a:9091", VUsers: 1}}}
	other := &ManagedTest{ID: "prepared-on-b", Status: "INITIALIZING", GeneratorShards: []GeneratorShardSummary{{Group: "g", Target: "gen-b:9091", VUsers: 1}}}
	if err := runner.preparedRunGeneratorLapse(test); err != nil {
		t.Fatalf("before any lapse: %v", err)
	}
	backend.recordGeneratorEpochLapse(generation, owner, "gen-a:9091")
	if err := runner.preparedRunGeneratorLapse(test); err == nil || !strings.Contains(err.Error(), "gen-a:9091") {
		t.Fatalf("prepared run on the lapsed generator = %v, want refused", err)
	}
	if err := runner.preparedRunGeneratorLapse(other); err != nil {
		t.Fatalf("prepared run on another generator = %v, want usable", err)
	}
}

// Review rounds 3 and 4, M2: a "ready" preparation keeps its prepared run
// INITIALIZING in the ready loop. A closed start gate alone (which can be
// transient) does not fail it; an HA-20 rotation that must not wait for it
// does (preparedWaitAbort): the loop then fails the run and its preparation
// within a tick instead of waiting out the TTL.
func TestReadyPreparationGivesWayToARotationButNotToATransientGateClosure(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, _ := newTimeslotServer(t)
	backend := &preparedReadyBackend{result: make(chan error, 1)}
	WithExecutionBackend(backend)(server.runner)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "prepared-lapse-script", Name: "prepared lapse", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepared lapse", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.runner.mu.Lock()
		if current := server.runner.tests[run.ID]; current != nil && current.cancel != nil {
			current.cancel()
		}
		server.runner.mu.Unlock()
	})
	// Installed before anything runs (the ready loop reads it concurrently);
	// it reports no usable generator once closed is set.
	var closed atomic.Bool
	server.runner.generatorAvailabilityOverride = func() error {
		if closed.Load() {
			return &noUsableGeneratorError{targets: 1, generation: 1}
		}
		return nil
	}
	reply := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+run.ID+"/preparation", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "prepared-lapse-key")
	server.mux.ServeHTTP(reply, request)
	if reply.Code != http.StatusAccepted {
		t.Fatalf("preparation create = %d %s", reply.Code, reply.Body.String())
	}
	store := server.store.(storage.PreparationStore)
	var preparationID string
	waitForCondition(t, 5*time.Second, func() bool {
		p, err := store.LatestPreparation(run.ID)
		if err != nil || p == nil {
			return false
		}
		preparationID = p.ID
		return p.State == "ready"
	}, "the preparation to be ready")
	waitForCondition(t, 5*time.Second, func() bool {
		server.runner.mu.RLock()
		defer server.runner.mu.RUnlock()
		return server.runner.tests[run.ID].preparedWaiting
	}, "the prepared run to wait in the ready loop")
	// The gate closes (a keeper pass found no usable generator): the prepared
	// run keeps waiting.
	closed.Store(true)
	select {
	case err := <-backend.result:
		t.Fatalf("a closed start gate ended the ready loop: %v", err)
	case <-time.After(time.Second):
	}
	if p, err := store.GetPreparation(preparationID); err != nil || p.State != "ready" {
		t.Fatalf("preparation while the gate is closed = %+v (%v), want ready", p, err)
	}
	// A rotation asks the prepared run to give way.
	server.runner.mu.Lock()
	server.runner.tests[run.ID].preparedWaitAbort = "prepared run cannot start: the execution term rotates"
	server.runner.mu.Unlock()
	select {
	case err := <-backend.result:
		if err == nil || !strings.Contains(err.Error(), "the execution term rotates") {
			t.Fatalf("ready loop returned %v, want the rotation's reason", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the ready preparation kept waiting after a rotation asked it to give way")
	}
	if p, err := store.GetPreparation(preparationID); err != nil || p.State != "failed" {
		t.Fatalf("preparation after giving way = %+v (%v), want failed", p, err)
	}
	server.runner.mu.RLock()
	waiting := server.runner.tests[run.ID].preparedWaiting
	server.runner.mu.RUnlock()
	if waiting {
		t.Fatal("the run still counts as waiting in the ready loop")
	}
}

// Review round 4, M2: a rotation refused only because of a prepared run
// waiting for its consume (here on the healthy generator gen-b) asks it to
// give way, and rotates once it has failed. A lapse on gen-a is never held up
// for the preparation's TTL.
func TestLapseRotationIsNotHeldUpByAPreparedRunOnAHealthyGenerator(t *testing.T) {
	runner, store, _, generation, owner := rotationTestRunner(t)
	test := &ManagedTest{ID: "prepared-on-b", Name: "prepared-on-b", Status: "INITIALIZING", preparationID: "prep-b", preparedWaiting: true,
		GeneratorShards: []GeneratorShardSummary{{Group: "g", Target: "gen-b:9091", VUsers: 1}}}
	if err := store.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.ID, Status: test.Status, StartTime: time.Now(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	renewalErr := expiredTargetEpochError(generation, "gen-a:9091")
	if runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, renewalErr) {
		t.Fatal("rotated over a prepared run still waiting in its ready loop")
	}
	runner.mu.RLock()
	abort := test.preparedWaitAbort
	runner.mu.RUnlock()
	if !strings.Contains(abort, "prepared run cannot start") {
		t.Fatalf("prepared run was not asked to give way (abort %q)", abort)
	}
	// Its ready loop fails it.
	runner.mu.Lock()
	test.Status, test.preparedWaiting = "FAILED", false
	runner.mu.Unlock()
	if err := store.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.ID, Status: "FAILED", StartTime: time.Now(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, renewalErr) {
		t.Fatal("the lapse did not rotate once the prepared run had given way")
	}
}

// readyPreparation creates a test and a preparation through the HTTP API and
// waits until its prepared run waits in the ready loop. poll sets the loop's
// interval (0 keeps the default).
func readyPreparation(t *testing.T, server *Server, backend *preparedReadyBackend, poll time.Duration, key string) (string, *storage.Preparation) {
	t.Helper()
	WithExecutionBackend(backend)(server.runner)
	server.runner.preparedReadyPollInterval = poll
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: key + "-script", Name: key, Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: key, ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.runner.mu.Lock()
		if current := server.runner.tests[run.ID]; current != nil && current.cancel != nil {
			current.cancel()
		}
		server.runner.mu.Unlock()
	})
	reply := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+run.ID+"/preparation", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", key)
	server.mux.ServeHTTP(reply, request)
	if reply.Code != http.StatusAccepted {
		t.Fatalf("preparation create = %d %s", reply.Code, reply.Body.String())
	}
	store := server.store.(storage.PreparationStore)
	var ready *storage.Preparation
	waitForCondition(t, 5*time.Second, func() bool {
		p, err := store.LatestPreparation(run.ID)
		if err != nil || p == nil || p.State != "ready" {
			return false
		}
		ready = p
		server.runner.mu.RLock()
		defer server.runner.mu.RUnlock()
		return server.runner.tests[run.ID].preparedWaiting
	}, "the prepared run to wait in the ready loop")
	return run.ID, ready
}

// Review rounds 5 and 6, L2/L1: a consume after a rotation asked the
// prepared run to give way is refused for good: the ready loop fails the run
// and its preparation, so no retry could succeed. The start handler answers
// 409 preparation_aborted_term_rotation with the reason and no Retry-After
// (not the retryable 503 of a closed start gate), and the preparation is left
// to the loop.
func TestConsumeIsRefusedOnceAPreparedRunWasAskedToGiveWay(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, _ := newTimeslotServer(t)
	backend := &preparedReadyBackend{result: make(chan error, 1)}
	// The ready loop does not tick during the test.
	runID, ready := readyPreparation(t, server, backend, time.Hour, "consume-giving-way")
	server.runner.mu.Lock()
	server.runner.tests[runID].preparedWaitAbort = "prepared run cannot start: the execution term rotates"
	server.runner.mu.Unlock()
	err := server.runner.StartTestWithOptions(runID, StartTestOptions{PreparationID: ready.ID, ExpectedPreparationRevision: ready.ExecutionRevision})
	if !errors.Is(err, errPreparationAbortedTermRotation) || errors.Is(err, errNoUsableGenerator) || !strings.Contains(err.Error(), "the execution term rotates") {
		t.Fatalf("consume of a prepared run giving way = %v, want refused for good with the reason", err)
	}
	reply := httptest.NewRecorder()
	body := `{"preparation_id":"` + ready.ID + `","expected_preparation_revision":"` + ready.ExecutionRevision + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+runID+"/start", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	server.mux.ServeHTTP(reply, request)
	if reply.Code != http.StatusConflict || !strings.Contains(reply.Body.String(), `"code":"preparation_aborted_term_rotation"`) ||
		!strings.Contains(reply.Body.String(), "the execution term rotates") || reply.Header().Get("Retry-After") != "" {
		t.Fatalf("start with the preparation = %d %v %s, want 409 preparation_aborted_term_rotation without Retry-After", reply.Code, reply.Header(), reply.Body.String())
	}
	if p, err := server.store.(storage.PreparationStore).GetPreparation(ready.ID); err != nil || p.State != "ready" {
		t.Fatalf("preparation after the refused consume = %+v (%v), want still ready for the loop", p, err)
	}
}

// Review round 6 (the reviewer's proof): once the loop has failed the
// preparation, a retry of the same consume is a conflict. The first answer
// told the client so (409, no Retry-After), instead of inviting a retry that
// can never succeed.
func TestConsumeRefusedForATermRotationIsNotOfferedARetry(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, _ := newTimeslotServer(t)
	backend := &preparedReadyBackend{result: make(chan error, 1)}
	runID, ready := readyPreparation(t, server, backend, 20*time.Millisecond, "consume-retry")
	server.runner.mu.Lock()
	server.runner.tests[runID].preparedWaitAbort = "prepared run cannot start: the execution term rotates"
	server.runner.mu.Unlock()
	opts := StartTestOptions{PreparationID: ready.ID, ExpectedPreparationRevision: ready.ExecutionRevision}
	first := server.runner.StartTestWithOptions(runID, opts)
	if errors.Is(first, errNoUsableGenerator) || !errors.Is(first, errPreparationAbortedTermRotation) {
		t.Fatalf("first consume = %v, want refused for good, not retryable", first)
	}
	select {
	case <-backend.result:
	case <-time.After(5 * time.Second):
		t.Fatal("ready loop did not end")
	}
	if p, err := server.store.(storage.PreparationStore).GetPreparation(ready.ID); err != nil || p.State != "failed" {
		t.Fatalf("preparation after the loop = %+v (%v), want failed", p, err)
	}
	if retry := server.runner.StartTestWithOptions(runID, opts); retry == nil || errors.Is(retry, errNoUsableGenerator) {
		t.Fatalf("retry of the consume = %v, want a final refusal", retry)
	}
}

// consumeRacingStore consumes the preparation right after the ready loop's
// read when armed, and returns the loop the snapshot read before it.
type consumeRacingStore struct {
	*storage.SQLiteStore
	armed atomic.Bool
}

func (s *consumeRacingStore) GetPreparation(id string) (*storage.Preparation, error) {
	p, err := s.SQLiteStore.GetPreparation(id)
	if err == nil && p.State == "ready" && s.armed.CompareAndSwap(true, false) {
		if _, consumeErr := s.SQLiteStore.ConsumePreparation(p.ID, p.Revision, p.OwnerFence, "racer", "racer"); consumeErr != nil {
			return nil, consumeErr
		}
	}
	return p, err
}

// Review round 5, L2: a consume that commits between the ready loop's read
// and its abort wins: the loop's ready->failed transition fails, it re-reads
// the preparation, finds it consumed and lets the run go on, instead of
// failing a run the client was told it consumed.
func TestReadyLoopLetsAConsumeThatRacedItsAbortWin(t *testing.T) {
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	server, durable := newTimeslotServer(t)
	racing := &consumeRacingStore{SQLiteStore: durable.(*storage.SQLiteStore)}
	server.runner.testStore = racing
	backend := &preparedReadyBackend{result: make(chan error, 1)}
	runID, ready := readyPreparation(t, server, backend, 20*time.Millisecond, "consume-race")
	server.runner.mu.Lock()
	racing.armed.Store(true)
	server.runner.tests[runID].preparedWaitAbort = "prepared run cannot start: the execution term rotates"
	server.runner.mu.Unlock()
	select {
	case err := <-backend.result:
		if err != nil {
			t.Fatalf("ready loop after a consume won the race = %v, want the run to go on", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the ready loop did not end")
	}
	if p, err := durable.(storage.PreparationStore).GetPreparation(ready.ID); err != nil || p.State != "consumed" {
		t.Fatalf("preparation = %+v (%v), want consumed", p, err)
	}
}

// Review round 5, L1: lapse evidence for a term that has already been
// rotated (a keeper pass whose claim round trip straddled the rotation) does
// not fail the new term's prepared runs: that term did not lapse.
func TestStaleLapseDoesNotAskTheNewTermsPreparedRunToGiveWay(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	renewalErr := expiredTargetEpochError(generation, "gen-a:9091")
	if !runner.rebindLapsedExecutionTerm(context.Background(), generation, owner, map[string]struct{}{"gen-a:9091": {}}) {
		t.Fatal("the first lapse did not rotate the term")
	}
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	if next == generation || nextOwner == owner {
		t.Fatal("term not rotated")
	}
	test := &ManagedTest{ID: "prepared-new-term", Name: "prepared-new-term", Status: "INITIALIZING", preparationID: "prep-new", preparedWaiting: true,
		GeneratorShards: []GeneratorShardSummary{{Group: "g", Target: "gen-a:9091", VUsers: 1}}}
	if err := store.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.ID, Status: test.Status, StartTime: time.Now(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	// A late keeper pass of the OLD term reports the old generation lapsed.
	_ = runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, renewalErr)
	runner.mu.RLock()
	abort := test.preparedWaitAbort
	runner.mu.RUnlock()
	if abort != "" {
		t.Fatalf("stale lapse evidence of generation %d (current %d) failed the new term's prepared run: %q", generation, next, abort)
	}
}
