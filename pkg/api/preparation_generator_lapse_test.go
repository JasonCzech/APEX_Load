package api

import (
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

// Review round 3, M2: a "ready" preparation keeps its prepared run
// INITIALIZING in the ready loop, which blocks the HA-20 term rotation (and so
// keeps the start gate closed) for up to its TTL. Once no generator accepts
// the term the prepared run cannot start: the loop fails it and its
// preparation instead of waiting out the TTL.
func TestReadyPreparationFailsWhenItsGeneratorsLapse(t *testing.T) {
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
	// it reports no usable generator once lapsed is set.
	var lapsed atomic.Bool
	server.runner.generatorAvailabilityOverride = func() error {
		if lapsed.Load() {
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
	// The generators let the term's generation lapse: no generator is usable.
	lapsed.Store(true)
	select {
	case err := <-backend.result:
		if err == nil || !strings.Contains(err.Error(), "prepared run cannot start") {
			t.Fatalf("ready loop returned %v, want the prepared run failed for its lapsed generators", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the ready preparation kept waiting after its generators lapsed")
	}
	if p, err := store.GetPreparation(preparationID); err != nil || p.State != "failed" {
		t.Fatalf("preparation after the lapse = %+v (%v), want failed", p, err)
	}
}
