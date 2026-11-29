package api

import (
	"context"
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
