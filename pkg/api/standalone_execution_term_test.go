package api

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func admitStandalone(t *testing.T, server *Server) uint64 {
	t.Helper()
	if server.leadership == nil || !server.leadership.standalone {
		t.Fatal("standalone execution term was not configured")
	}
	server.leadership.tick()
	deadline := time.Now().Add(10 * time.Second)
	for !server.leadership.IsAdmitted() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !server.leadership.IsAdmitted() {
		t.Fatal("standalone controller was not admitted")
	}
	_, generation := server.leadership.executionLeaseTerm()
	return generation
}

// A controller without HA takes a positive execution generation from its store,
// and every later process takes a higher one: generators then fence the
// previous process's work by generation, never by generation zero (local
// certification test T06).
func TestStandaloneExecutionTermTakesRisingGenerations(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "apexload.db")
	store, err := storage.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	first := NewServer(ServerConfig{Store: store, StandaloneExecutionTerm: true, MaxConcurrent: 1})
	if first.haExecution {
		t.Fatal("a standalone term must not switch on HA-only behaviour")
	}
	if first.runner.hasExecutionPeers() {
		t.Fatal("a standalone term has no peers")
	}
	firstGeneration := admitStandalone(t, first)
	if firstGeneration == 0 {
		t.Fatal("standalone term generation is zero")
	}
	if claimed, _, _, err := first.runner.generatorExecutionClaim(); err != nil || claimed != firstGeneration {
		t.Fatalf("generator claim = %d, %v; want generation %d", claimed, err, firstGeneration)
	}
	first.leadership.relinquish()

	second := NewServer(ServerConfig{Store: store, StandaloneExecutionTerm: true, MaxConcurrent: 1})
	defer second.leadership.relinquish()
	if secondGeneration := admitStandalone(t, second); secondGeneration <= firstGeneration {
		t.Fatalf("restarted controller took generation %d, want more than %d", secondGeneration, firstGeneration)
	}
}

// HA wins over the standalone option, and the option is inert without it.
func TestStandaloneExecutionTermDefersToHA(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ha := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true, StandaloneExecutionTerm: true, MaxConcurrent: 1})
	if ha.leadership == nil || ha.leadership.standalone || !ha.runner.hasExecutionPeers() {
		t.Fatal("HA leadership must not be marked standalone")
	}
	plain := NewServer(ServerConfig{Store: store, MaxConcurrent: 1})
	if plain.leadership != nil {
		t.Fatal("no lease without HA or the standalone option")
	}
}

// A standalone term never overtakes a generator generation its store did not
// issue: it may belong to another installation that still owns the generator.
// A generation within the store's own history is fast-forwarded as under HA.
func TestStandaloneTermDoesNotOvertakeForeignGenerations(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "standalone-ahead.db")
	// Another lease row of this store reaches generation 5, so 5 is within the
	// store's own history and 40 is not.
	leaseName1, _ := storage.ExecutionLeaseNameForSlot(1)
	if _, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), leaseName1, "history-1", time.Now().UTC(), 30*time.Second); err != nil {
		t.Fatalf("acquire history lease: %v", err)
	}
	for gen := uint64(1); gen < 5; gen++ {
		owner := "history-1"
		if gen > 1 {
			owner = fmt.Sprintf("history-r%d", gen)
		}
		if ok, _, err := store.RotateSchedulerLeaseTerm(context.Background(), leaseName1, owner, gen, fmt.Sprintf("history-r%d", gen+1), 30*time.Second, nil); err != nil || !ok {
			t.Fatalf("rotate history lease at %d: ok=%v err=%v", gen, ok, err)
		}
	}
	runner, _, _ := newAdoptionTestRunner(t)
	runner.testStore = store
	leadership := newExecutionLeadership(store, "standalone-owner")
	leadership.standalone = true
	_ = leadership.tick()
	runner.leadership = leadership
	runner.durableExecutionFence = true
	owner, generation := leadership.executionLeaseTerm()
	if owner == "" || generation == 0 {
		t.Fatalf("standalone term not acquired: owner=%q gen=%d", owner, generation)
	}
	foreign := &generatorEpochTargetError{
		target: "gen-1:9091",
		err:    &generatorExecutionEpochRejection{generation: generation, currentGeneration: 40, message: "execution generation 1 has been fenced by generation 40"},
	}
	if runner.recoverAheadGeneratorEpoch(context.Background(), generation, owner, foreign) {
		t.Fatal("a standalone term must not overtake a generation its store never issued")
	}
	if _, after := leadership.executionLeaseTerm(); after != generation {
		t.Fatalf("generation moved from %d to %d", generation, after)
	}

	// Positive control: a generator at a generation this store did issue is
	// still caught up with, so the refusal above is the store-max guard.
	own := &generatorEpochTargetError{
		target: "gen-1:9091",
		err:    &generatorExecutionEpochRejection{generation: generation, currentGeneration: 5, message: "execution generation 1 has been fenced by generation 5"},
	}
	if !runner.recoverAheadGeneratorEpoch(context.Background(), generation, owner, own) {
		t.Fatal("a generation within the store's own history must still be fast-forwarded")
	}
	var moved uint64
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, moved = leadership.executionLeaseTerm(); moved >= 6 {
			break
		}
	}
	if moved < 6 {
		t.Fatalf("generation after fast-forward = %d, want at least 6", moved)
	}
}

func TestStandaloneBestEffortRecoverySteps(t *testing.T) {
	failure := errors.New("bad cordon row")
	standalone := &TestRunner{leadership: &executionLeadership{standalone: true}}
	if err := standalone.standaloneBestEffort("generator drain-state refresh", failure); err != nil {
		t.Fatalf("standalone term must continue past a housekeeping failure, got %v", err)
	}
	ha := &TestRunner{leadership: &executionLeadership{}}
	if err := ha.standaloneBestEffort("generator drain-state refresh", failure); !errors.Is(err, failure) || err.Error() != "generator drain-state refresh: bad cordon row" {
		t.Fatalf("HA must keep the step hard with the same message, got %v", err)
	}
	if err := ha.standaloneBestEffort("x", nil); err != nil {
		t.Fatalf("no error in, no error out: %v", err)
	}
}
