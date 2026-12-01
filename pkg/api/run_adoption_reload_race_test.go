package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

// adoptionRaceStore lets a test run a reload or a durable read at an exact
// point of a Phase A pass: right after the run's new execution term is
// written to the store (before the pass records it in memory), and, while
// stale is set, it answers reads with rows captured before the pass.
type adoptionRaceStore struct {
	*storage.SQLiteStore
	mu           sync.Mutex
	afterAdvance func()
	stale        map[string]*storage.TestRecord
}

func (s *adoptionRaceStore) AdvanceTestExecutionGenerationIfLeaseTermHeld(id, leaseName, owner string, generation uint64) (bool, error) {
	advanced, err := s.SQLiteStore.AdvanceTestExecutionGenerationIfLeaseTermHeld(id, leaseName, owner, generation)
	s.mu.Lock()
	hook := s.afterAdvance
	s.afterAdvance = nil
	s.mu.Unlock()
	if hook != nil && advanced && err == nil {
		hook()
	}
	return advanced, err
}

func (s *adoptionRaceStore) staleRecord(id string) *storage.TestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record := s.stale[id]; record != nil {
		clone := *record
		return &clone
	}
	return nil
}

func (s *adoptionRaceStore) GetTest(id string) (*storage.TestRecord, error) {
	if record := s.staleRecord(id); record != nil {
		return record, nil
	}
	return s.SQLiteStore.GetTest(id)
}

func (s *adoptionRaceStore) ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error) {
	records, err := s.SQLiteStore.ListTests(projectID, folderID)
	for i, record := range records {
		if stale := s.staleRecord(record.ID); stale != nil {
			records[i] = stale
		}
	}
	return records, err
}

func (s *adoptionRaceStore) serveStale(records ...*storage.TestRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stale = make(map[string]*storage.TestRecord)
	for _, record := range records {
		s.stale[record.ID] = record
	}
}

// hookedAdoptionClient adopts every run, running before once, inside the claim:
// after the pass prepared the run and before it binds it.
type hookedAdoptionClient struct {
	adoptionFakeClient
	once   sync.Once
	before func()
}

func (c *hookedAdoptionClient) ClaimExecutionEpochWithAdoptions(ctx context.Context, generation uint64, owner string, ttl time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	c.once.Do(func() {
		if c.before != nil {
			c.before()
		}
	})
	return c.adoptionFakeClient.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, adoptions)
}

// storedRaceContinueRun persists a RUNNING continue-policy run armed under an
// older term and installs the object a reload would make of its row, so the
// cached object and the row share one identity, as in a real takeover.
func storedRaceContinueRun(t *testing.T, runner *TestRunner, store *storage.SQLiteStore, id string) *ManagedTest {
	t.Helper()
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: time.Now().UTC().Truncate(time.Microsecond),
		Groups: []any{}, Assignment: map[string]any{"failover_policy": "continue"}}); err != nil {
		t.Fatalf("save %s: %v", id, err)
	}
	token := bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize)
	sealed, err := sealRunSupervisionToken(context.Background(), runner.continuityKeyWrapper, id, 0, token)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	checkpoint, _ := json.Marshal(runContinuityCheckpoint{
		Version: runContinuityCheckpointVersion, ExecutionGeneration: 0, ExecutionLeaseOwnerID: "old-leader",
		RunSupervisionToken: sealed,
		Shards:              map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: "gen-a:9091", VUsers: 5}}},
	})
	owner, _ := runner.leadership.executionLeaseTerm()
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(id, string(checkpoint), executionLeaseName, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("persist checkpoint fixture: %s %v", result, err)
	}
	record, err := store.GetTest(id)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	test := managedTestFromRecord(record)
	runner.mu.Lock()
	runner.tests[id] = test
	runner.mu.Unlock()
	if !runner.isRunAdoptionCandidate(test) {
		t.Fatal("fixture run is not an adoption candidate")
	}
	return test
}

// A reload or durable single-run read that lands while Phase A adopts a run
// must not replace the run's object: the pass writes the new execution term to
// the store before it records it in memory, so the row a read sees in between
// (or a row read before the write and applied after it) looks like another
// identity. Replacing the object left the pass binding an object no longer in
// tr.tests ("adopted run changed before its handles were installed": run is
// no longer active) and the run RUNNING with no owner while its generators
// kept the adopted load (re-review HIGH, lab E7-50 continue rep 1).
func TestPhaseAAdoptionSurvivesConcurrentReloadAndDurableRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		// staleRow reads the row captured before the pass (written before
		// the new term); otherwise the read lands between the term's write
		// and its record in memory.
		staleRow bool
		reload   bool
	}{
		{name: "durable read between the term write and its record"},
		{name: "reload between the term write and its record", reload: true},
		{name: "durable read of a row older than the term", staleRow: true},
		{name: "reload of a row older than the term", staleRow: true, reload: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, sqlite, _ := newAdoptionTestRunner(t)
			store := &adoptionRaceStore{SQLiteStore: sqlite}
			runner.testStore = store
			test := storedRaceContinueRun(t, runner, sqlite, "raced-run")
			before, err := sqlite.GetTest(test.ID)
			if err != nil {
				t.Fatal(err)
			}
			var raceErr error
			race := func() {
				if tc.staleRow {
					store.serveStale(before)
					defer store.serveStale()
				}
				if tc.reload {
					raceErr = runner.reloadStoredTests()
					return
				}
				if _, ok := runner.getTestSnapshot(test.ID, false); !ok {
					raceErr = errors.New("durable read did not find the run")
				}
			}
			client := &hookedAdoptionClient{adoptionFakeClient: adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}}
			if tc.staleRow {
				client.before = race
			} else {
				store.mu.Lock()
				store.afterAdvance = race
				store.mu.Unlock()
			}
			runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(context.Context, string) (generatorClient, error) {
				return client, nil
			})

			if err := runner.adoptOrphanedRuns(); err != nil {
				t.Fatalf("adoptOrphanedRuns: %v", err)
			}
			if raceErr != nil {
				t.Fatalf("raced read: %v", raceErr)
			}
			runner.mu.RLock()
			current, resume, status, mark := runner.tests[test.ID], test.adoptedResume, test.Status, test.runAdoptionPass
			runner.mu.RUnlock()
			if current != test {
				t.Fatal("a read during Phase A replaced the run being adopted")
			}
			if status != "RUNNING" || resume == nil || resume.finishStatus != "" || len(resume.adopted) != 1 {
				t.Fatalf("after Phase A: status=%s resume=%+v, want the run adopted and bound", status, resume)
			}
			if mark != nil {
				t.Fatal("the pass left its mark on the run")
			}
			// Once the pass ended, a row older than the adopted term still
			// never replaces the bound object.
			store.serveStale(before)
			defer store.serveStale()
			if err := runner.reloadStoredTests(); err != nil {
				t.Fatalf("reload after Phase A: %v", err)
			}
			if _, ok := runner.getTestSnapshot(test.ID, false); !ok {
				t.Fatal("durable read after Phase A did not find the run")
			}
			runner.mu.RLock()
			current = runner.tests[test.ID]
			runner.mu.RUnlock()
			if current != test {
				t.Fatal("a row older than the adopted term replaced the run after Phase A")
			}
			runner.execution.(*distributedExecutionBackend).closeRemoteResources(runner, test)
		})
	}
}

// An adoption that still cannot be bound (whatever displaced the candidate)
// must leave the run on a path to an outcome: held as interrupted on its
// current object, with this term's adoption intent, so the settle loop
// replays the adoption and stops what the generators run, or an
// administrator attests it. It never stays active with no owner.
func TestUnboundRunAdoptionIsHeldOnTheCurrentObject(t *testing.T) {
	for _, tc := range []struct {
		name string
		// reachable: the generator adopts the run, and installAdoptedRun fails;
		// otherwise the claim fails and bindRunAdoptionOutcome does.
		reachable bool
	}{
		{name: "adopted run whose handles cannot be installed", reachable: true},
		{name: "failed adoption whose outcome cannot be bound"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, store, leadership := newAdoptionTestRunner(t)
			test := storedRaceContinueRun(t, runner, store, "displaced-run")
			stale, err := store.GetTest(test.ID)
			if err != nil {
				t.Fatal(err)
			}
			// Something displaces the candidate with an object read before
			// this term's intent was written (a path the pass does not know).
			var displacer *ManagedTest
			var displaceOnce sync.Once
			displace := func() {
				displaceOnce.Do(func() {
					displacer = managedTestFromRecord(stale)
					runner.mu.Lock()
					runner.tests[test.ID] = displacer
					runner.mu.Unlock()
				})
			}
			client := &hookedAdoptionClient{adoptionFakeClient: adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, before: displace}
			runner.execution = newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(context.Context, string) (generatorClient, error) {
				if !tc.reachable {
					displace()
					return nil, errors.New("generator unreachable")
				}
				return client, nil
			})
			if err := runner.adoptOrphanedRuns(); err != nil {
				t.Fatalf("adoptOrphanedRuns: %v", err)
			}
			owner, generation := leadership.executionLeaseTerm()
			runner.mu.RLock()
			current := runner.tests[test.ID]
			held := interruptedDistributedRunLocked(current)
			_, offered := interruptedRunAdoptionProofLocked(current, generation, owner)
			status, message := current.Status, current.Error
			runner.mu.RUnlock()
			if current != displacer {
				t.Fatal("fixture did not displace the candidate")
			}
			if !held || status != "STOPPING" {
				t.Fatalf("unbound adoption left the run %s (%q), want it held as interrupted", status, message)
			}
			if !strings.Contains(message, strings.TrimSpace(adoptedRunPendingFailedProofPrefix)) {
				t.Fatalf("hold reason %q does not record the FAILED outcome", message)
			}
			if !offered {
				t.Fatal("the held run lacks this term's adoption intent: the settle loop would prove it by an epoch claim its own adoption defeats")
			}
			record, err := store.GetTest(test.ID)
			if err != nil || record.Status != "STOPPING" || !hasInterruptedDistributedStopReason(record.Error) {
				t.Fatalf("durable row = %+v (%v), want the interrupted hold", record, err)
			}
		})
	}
}
