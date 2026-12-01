package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// rolledBackCandidateClient is an evacuation replacement candidate: it
// accepts staged work (or loses its AssignWork response, assignErr) and
// acknowledges an exact-generation stop unless stopErr is set. CommitWork,
// the only call that would release its VUsers, is counted and refused.
type rolledBackCandidateClient struct {
	*evacuationFakeGeneratorClient
	assignErr error
	stopErr   error
	assigns   atomic.Int32
	commits   atomic.Int32
	stopCalls atomic.Int32
}

func (c *rolledBackCandidateClient) AssignWork(context.Context, generatorrpc.Assignment) (generatorrpc.AssignmentResult, error) {
	c.assigns.Add(1)
	if c.assignErr != nil {
		return generatorrpc.AssignmentResult{}, c.assignErr
	}
	return generatorrpc.AssignmentResult{Accepted: true}, nil
}

func (c *rolledBackCandidateClient) CommitWorkAt(context.Context, string, uint64, time.Time) (generatorrpc.WorkCommitResult, error) {
	c.commits.Add(1)
	return generatorrpc.WorkCommitResult{}, errors.New("a rolled-back candidate is never committed")
}

func (c *rolledBackCandidateClient) StopTestAtGenerationWithToken(ctx context.Context, testID string, graceful bool, generation uint64, _ []byte) (generatorrpc.StopResult, error) {
	c.stopCalls.Add(1)
	if c.stopErr != nil {
		return generatorrpc.StopResult{}, c.stopErr
	}
	return c.evacuationFakeGeneratorClient.StopTestAtGeneration(ctx, testID, graceful, generation)
}

var rolledBackCandidateScript = &dsl.Script{
	ID: "rolled-back-script", Name: "Checkout", Protocol: "http",
	Config:  dsl.ScriptConfig{BaseURL: "http://127.0.0.1"},
	Actions: []dsl.Action{{Name: "home", Type: "GET", Target: "/"}},
}

// stageRolledBackCandidate runs the replacement staging of an evacuation of
// gen-2 to gen-new on a run whose durable collection intent lists gen-1 and
// gen-2, as the evacuation does (distributed_resilience.go): gen-new joins
// the intent before its AssignWork. It returns the staging's result.
func stageRolledBackCandidate(t *testing.T, tr *TestRunner, run *ManagedTest, candidate *rolledBackCandidateClient) (func() error, error) {
	t.Helper()
	group := TestGroup{Name: "checkout", ScriptID: rolledBackCandidateScript.ID, ScriptName: rolledBackCandidateScript.Name, Protocol: "http", VUsers: 2, script: rolledBackCandidateScript}
	tr.mu.Lock()
	run.Groups = []TestGroup{group}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-2", VUsers: 1}}
	clients := map[string]generatorClient{"gen-1": run.remoteClientsByTarget["gen-1"], "gen-new": candidate}
	tr.mu.Unlock()
	b := newDistributedExecutionBackend([]string{"gen-1", "gen-2", "gen-new"}, time.Second, nil)
	_, _, _, rollback, err := b.applyEvacuationShardAdjustments(context.Background(), nil, tr, run, run.ID, 0, false, time.Minute, 0, false,
		map[string]TestGroup{"checkout": group}, []TestGroup{group}, clients, nil,
		map[string][]GeneratorShardSummary{"checkout": {{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-2", VUsers: 1}}},
		map[string][]GeneratorShardSummary{"checkout": {{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-new", VUsers: 1}}},
		"gen-2", bytes.Repeat([]byte{1}, 32))
	return rollback, err
}

func collectionSources(t *testing.T, store *storage.SQLiteStore, id string) []string {
	t.Helper()
	intent, err := store.GetRunArchiveCollection(id)
	if err != nil {
		t.Fatal(err)
	}
	sources := make([]string, 0, len(intent.Sources))
	for target := range intent.Sources {
		sources = append(sources, target)
	}
	slices.Sort(sources)
	return sources
}

// A replacement candidate whose staging is positively rolled back before any
// CommitWork ran none of the run's load: it leaves the collection intent, and
// the required archive stage of the run, which stays on gen-1 and gen-2,
// publishes an archive instead of failing on a source that never held one
// ("archive not available from targets: gen-new"). That holds whether the
// rollback ran inside the staging (its AssignWork response was lost) or
// after it (the caller rolled back a staged assignment: lease, supervision
// or stale-control failure).
func TestRolledBackEvacuationCandidateIsNotARequiredArchiveSource(t *testing.T) {
	for _, tc := range []struct {
		name      string
		assignErr error
	}{
		{"AssignWork never succeeded", errors.New("assignment response lost")},
		{"rolled back after AssignWork staged it", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
			candidate := &rolledBackCandidateClient{evacuationFakeGeneratorClient: newEvacuationFakeGeneratorClient("gen-new"), assignErr: tc.assignErr}
			rollback, err := stageRolledBackCandidate(t, tr, run, candidate)
			if tc.assignErr != nil {
				if err == nil || rollback != nil {
					t.Fatalf("staging with a lost AssignWork response = %v", err)
				}
			} else {
				if err != nil || rollback == nil {
					t.Fatalf("staging = %v", err)
				}
				// The defect's precondition: the candidate is an expected source.
				if got := collectionSources(t, store, run.ID); !slices.Equal(got, []string{"gen-1", "gen-2", "gen-new"}) {
					t.Fatalf("staged sources = %v", got)
				}
				if err := rollback(); err != nil {
					t.Fatalf("rollback = %v", err)
				}
			}
			if candidate.assigns.Load() != 1 || candidate.stopCalls.Load() != 1 || candidate.commits.Load() != 0 {
				t.Fatalf("candidate assigns=%d stops=%d commits=%d", candidate.assigns.Load(), candidate.stopCalls.Load(), candidate.commits.Load())
			}
			if got := collectionSources(t, store, run.ID); !slices.Equal(got, []string{"gen-1", "gen-2"}) {
				t.Fatalf("sources after the rollback = %v, want gen-new retracted", got)
			}
			record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
			if err != nil || record == nil {
				t.Fatalf("required archive stage = %+v, %v; want the run's archive", record, err)
			}
			manifest, err := loadRunArchiveManifest(record.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if manifest.SourceCoverage == nil || manifest.SourceCoverage.Mode != "required" || len(manifest.SourceCoverage.Sources) != 2 {
				t.Fatalf("coverage = %+v, want gen-1 and gen-2 only", manifest.SourceCoverage)
			}
			for _, source := range manifest.SourceCoverage.Sources {
				if !source.Collected || source.Target == "gen-new" {
					t.Fatalf("coverage = %+v", manifest.SourceCoverage)
				}
			}
		})
	}
}

// Control: a rollback whose stop on the candidate is not acknowledged proves
// nothing (the evacuation fails closed instead), so the candidate stays a
// required source, as the source-coverage contract for a durable source
// without transport requires.
func TestUncertainCandidateRollbackKeepsTheArchiveSource(t *testing.T) {
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2")
	candidate := &rolledBackCandidateClient{evacuationFakeGeneratorClient: newEvacuationFakeGeneratorClient("gen-new"), stopErr: errors.New("stop response lost")}
	rollback, err := stageRolledBackCandidate(t, tr, run, candidate)
	if err != nil || rollback == nil {
		t.Fatalf("staging = %v", err)
	}
	if err := rollback(); err == nil {
		t.Fatal("an unacknowledged candidate stop was reported as a clean rollback")
	}
	if got := collectionSources(t, store, run.ID); !slices.Equal(got, []string{"gen-1", "gen-2", "gen-new"}) {
		t.Fatalf("sources = %v, want gen-new still required", got)
	}
	tr.mu.RLock()
	pending := len(run.rolledBackArchiveSources)
	tr.mu.RUnlock()
	if pending != 0 {
		t.Fatal("an unproven candidate was queued for retraction")
	}
}

// The collection retry worker reads the same intent: a retracted candidate is
// not required there either, while a candidate left in the intent (the
// defect) fails the attempt on it.
func TestArchiveCollectionRetryAgreesOnRolledBackCandidate(t *testing.T) {
	for _, retracted := range []bool{true, false} {
		t.Run(map[bool]string{true: "retracted", false: "left in the intent"}[retracted], func(t *testing.T) {
			tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2")
			sources := run.remoteClientsByTarget
			if retracted {
				candidate := &rolledBackCandidateClient{evacuationFakeGeneratorClient: newEvacuationFakeGeneratorClient("gen-new")}
				rollback, err := stageRolledBackCandidate(t, tr, run, candidate)
				if err != nil {
					t.Fatal(err)
				}
				if err := rollback(); err != nil {
					t.Fatal(err)
				}
			} else if err := tr.extendRunArchiveSources(run, []string{"gen-new"}, 0, bytes.Repeat([]byte{1}, 32)); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			if _, err := store.UpdateTestStatusIfActive(run.ID, "COMPLETE", &now, ""); err != nil {
				t.Fatal(err)
			}
			var reads, closes atomic.Int32
			tr.setExecutionBackend(newDistributedExecutionBackend([]string{"unrelated"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
				source := sources[target]
				if source == nil {
					return nil, errors.New("connection refused: candidate holds no archive")
				}
				return &collectionRetryArchiveClient{source: source, reads: &reads, closes: &closes}, nil
			}))
			err := tr.retryRunArchiveCollections(context.Background(), time.Now())
			intent, getErr := store.GetRunArchiveCollection(run.ID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			if retracted {
				if err != nil || !intent.Resolved {
					t.Fatalf("retry = %v, resolved=%v; want the archive published without gen-new", err, intent.Resolved)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "gen-new") || intent.Resolved {
				t.Fatalf("retry = %v, resolved=%v; want the attempt to fail on gen-new", err, intent.Resolved)
			}
		})
	}
}

// retractRolledBackArchiveSources retracts only a candidate nothing else says
// took part in the run: one the run assigned (a committed replacement that
// ran load), one the durable continuity record says may have run, or one
// with a cached archive stays required; a candidate the run fenced and
// replaced earlier and then reused goes back to the replaced set (HA-17).
func TestRetractRolledBackArchiveSourcesKeepsSourcesThatRan(t *testing.T) {
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2", "assigned", "reused", "cached", "fresh", "journaled")
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ConfigureRunArchiveCollectionCache(run.ID, intent.IntentToken, 1000, "", ""); err != nil || !ok {
		t.Fatalf("configure cache = %v, %v", ok, err)
	}
	if ok, err := store.SaveRunArchiveCollectionSource(run.ID, intent.IntentToken, "cached", storage.RunArchiveCollectionSource{ReceiptSHA256: strings.Repeat("1", 64), Bytes: 10}, "", ""); err != nil || !ok {
		t.Fatalf("cache = %v, %v", ok, err)
	}
	// A continuity journal whose source was fenced: its next topology may
	// have run.
	guard := runEvacuationCheckpoint{Source: "gen-2", Phase: runEvacuationPhaseSourceFenced, SourceFencedAt: time.Now().UTC(),
		BeforeShards: map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-2", VUsers: 1}}},
		NextShards:   map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "journaled", VUsers: 1}}}}
	raw, err := json.Marshal(guard)
	if err != nil {
		t.Fatal(err)
	}
	const lease, owner = "retract-continuity", "retract-owner"
	if held, err := store.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatalf("lease = %v, %v", held, err)
	}
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(run.ID, string(raw), lease, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("continuity = %v, %v", result, err)
	}
	tr.mu.Lock()
	run.remoteClientsByTarget = map[string]generatorClient{"gen-1": nil, "assigned": nil}
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": nil, "reused": nil}
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated, "reused": remoteTargetStateEvacuated}
	tr.mu.Unlock()
	// The stored replaced set lost "reused" when it was staged again.
	if saved, err := store.RecordRunArchiveCollectionReplacedSources(run.ID, intent.IntentToken, []string{"gen-2"}, "", ""); err != nil || !saved {
		t.Fatalf("replaced = %v, %v", saved, err)
	}
	if err := tr.retractRolledBackArchiveSources(run, []string{"assigned", "reused", "cached", "fresh", "journaled", "not-a-source"}, ""); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"gen-1", "gen-2", "assigned", "reused", "cached", "journaled"} {
		if _, kept := got.Sources[target]; !kept {
			t.Fatalf("%s left the sources: %v", target, got.Sources)
		}
	}
	if _, kept := got.Sources["fresh"]; kept {
		t.Fatalf("fresh rolled-back candidate stayed a source: %v", got.Sources)
	}
	if !slices.Equal(got.ReplacedSources, []string{"gen-2", "reused"}) {
		t.Fatalf("replaced sources = %v, want the reused candidate back", got.ReplacedSources)
	}
	tr.mu.RLock()
	pending := len(run.rolledBackArchiveSources)
	tr.mu.RUnlock()
	if pending != 0 {
		t.Fatalf("decided candidates stay queued: %v", run.rolledBackArchiveSources)
	}
}

// failingRetractionStore fails the first retraction, as a transient database
// error does.
type failingRetractionStore struct {
	SQLiteStore *storage.SQLiteStore
	failures    atomic.Int32
}

func (s *failingRetractionStore) RetractRunArchiveCollectionSources(testID, token string, targets, restore []string, lease, owner string) (bool, error) {
	if s.failures.Add(-1) >= 0 {
		return false, errors.New("injected retraction failure")
	}
	return s.SQLiteStore.RetractRunArchiveCollectionSources(testID, token, targets, restore, lease, owner)
}

// A retraction whose write failed stays queued in memory and the archive
// stage completes it, so the run is still COMPLETE; staging the candidate
// again drops the queued retraction, because it is a live candidate again.
func TestFailedRetractionIsCompletedByTheArchiveStage(t *testing.T) {
	tr, sqlite, run, backend := collectionCacheFixture(t, "gen-1", "gen-2")
	store := &failingRetractionStore{SQLiteStore: sqlite}
	store.failures.Store(1)
	tr.testStore = sqliteOverlay(store)
	candidate := &rolledBackCandidateClient{evacuationFakeGeneratorClient: newEvacuationFakeGeneratorClient("gen-new")}
	rollback, err := stageRolledBackCandidate(t, tr, run, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if err := rollback(); err != nil {
		t.Fatalf("a failed retraction failed the rollback: %v", err)
	}
	if got := collectionSources(t, sqlite, run.ID); !slices.Contains(got, "gen-new") {
		t.Fatalf("sources = %v; the injected failure should have kept gen-new", got)
	}
	tr.mu.RLock()
	_, pending := run.rolledBackArchiveSources["gen-new"]
	tr.mu.RUnlock()
	if !pending {
		t.Fatal("the failed retraction was not queued")
	}
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err != nil || record == nil {
		t.Fatalf("archive stage = %+v, %v; want the queued retraction completed first", record, err)
	}
	if got := collectionSources(t, sqlite, run.ID); slices.Contains(got, "gen-new") {
		t.Fatalf("sources = %v, want gen-new retracted", got)
	}

}

// Staging a candidate again drops a retraction still queued for it: an
// earlier rollback no longer proves it ran nothing.
func TestStagingACandidateAgainDropsItsQueuedRetraction(t *testing.T) {
	tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2")
	tr.mu.Lock()
	run.rolledBackArchiveSources = map[string]string{"gen-again": "", "gen-other": ""}
	tr.mu.Unlock()
	if err := tr.extendRunArchiveSources(run, []string{"gen-again"}, 0, bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	tr.mu.RLock()
	_, again := run.rolledBackArchiveSources["gen-again"]
	_, other := run.rolledBackArchiveSources["gen-other"]
	tr.mu.RUnlock()
	if again || !other {
		t.Fatalf("queued retractions = %v, want only gen-other", run.rolledBackArchiveSources)
	}
	// The archive stage then retracts only what is still queued: gen-again,
	// staged again, stays required (here it is not even dialed).
	if err := tr.retractRolledBackArchiveSources(run, nil, ""); err != nil {
		t.Fatal(err)
	}
	if got := collectionSources(t, store, run.ID); !slices.Equal(got, []string{"gen-1", "gen-2", "gen-again"}) {
		t.Fatalf("sources = %v", got)
	}
}

// A successor that rolls back the lost leader's staged evacuation also takes
// the replacement, whose staged assignment its epoch claim drained, out of
// the collection intent: it is not required at the archive stage.
func TestEvacuationRollbackRetractsTheReplacementArchiveSource(t *testing.T) {
	token := bytes.Repeat([]byte{9}, generatorrpc.RunSupervisionTokenSize)
	f := newEvacuationRollbackFixture(t, runEvacuationPhaseStaged, false, func(f *evacuationRollbackFixture) {
		record, err := f.store.GetTest(f.test.ID)
		if err != nil {
			t.Fatal(err)
		}
		f.test.ProjectID, f.test.CreatedAt = record.ProjectID, record.StartTime
		// The lost leader bound gen-a at start, then added the replacement
		// before it staged work there.
		if err := f.tr.prepareRunArchiveSources(f.test, []string{"gen-a"}, f.oldGen, token); err != nil {
			t.Fatal(err)
		}
		if err := f.tr.extendRunArchiveSources(f.test, []string{"gen-b"}, f.oldGen, token); err != nil {
			t.Fatal(err)
		}
		if got := collectionSources(t, f.store, f.test.ID); !slices.Equal(got, []string{"gen-a", "gen-b"}) {
			t.Fatalf("lost leader's sources = %v", got)
		}
	})
	if err := f.tr.reconcileStoredActiveTest(f.test); err != nil || f.test.Status != "RUNNING" {
		t.Fatalf("rollback candidate reconciled to %s: %v", f.test.Status, err)
	}
	if err := f.tr.adoptOrphanedRuns(); err != nil {
		t.Fatal(err)
	}
	if resume := f.test.adoptedResume; resume == nil || resume.adopted["gen-a"] == nil {
		t.Fatalf("prior topology not adopted: %+v", resume)
	}
	if got := collectionSources(t, f.store, f.test.ID); !slices.Equal(got, []string{"gen-a"}) {
		t.Fatalf("sources after the successor's rollback = %v, want gen-b retracted", got)
	}
}

// A proof made under a source-fenced journal that records no commit (the
// live-table-channel rollback) retracts a fresh candidate and puts a reused
// one back in the replaced set while that journal is still the run's
// continuity record, although the journal's next topology lists both; once
// the record is no longer that journal, its next topology counts again.
func TestRolledBackProofUnderASourceFencedJournal(t *testing.T) {
	for _, sameJournal := range []bool{true, false} {
		t.Run(map[bool]string{true: "journal unchanged", false: "journal changed"}[sameJournal], func(t *testing.T) {
			tr, store, run, _ := collectionCacheFixture(t, "gen-1", "gen-2", "fresh", "reused")
			intent, err := store.GetRunArchiveCollection(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			guard := runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, TestID: run.ID, Source: "gen-2", Phase: runEvacuationPhaseSourceFenced,
				PreparedAt: time.Now().UTC(), SourceFencedAt: time.Now().UTC(),
				BeforeShards: map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 1}, {Group: "g", Target: "gen-2", VUsers: 1}}},
				NextShards:   map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 1}, {Group: "g", Target: "fresh", VUsers: 1}}, "h": {{Group: "h", Target: "reused", VUsers: 1}}}}
			raw, err := json.Marshal(guard)
			if err != nil {
				t.Fatal(err)
			}
			const lease, owner = "retract-proof-journal", "retract-owner"
			if held, err := store.TryAcquireSchedulerLease(lease, owner, time.Now(), time.Minute); err != nil || !held {
				t.Fatalf("lease = %v, %v", held, err)
			}
			if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(run.ID, string(raw), lease, owner); err != nil || result != storage.TestStatusTransitionUpdated {
				t.Fatalf("continuity = %v, %v", result, err)
			}
			tr.mu.Lock()
			setContinuityCheckpointLocked(run, string(raw))
			// Only gen-1 and gen-2 participate; "reused" was fenced and
			// replaced earlier, then staged again.
			run.remoteClientsByTarget = map[string]generatorClient{"gen-1": nil, "gen-2": nil}
			run.remoteArchiveClientsByTarget = map[string]generatorClient{"reused": nil}
			run.remoteTargetStates = map[string]string{"reused": remoteTargetStateEvacuated}
			tr.mu.Unlock()
			if !sameJournal {
				// The proof was made under another record.
				tr.mu.Lock()
				run.rolledBackArchiveSources = map[string]string{"fresh": "{}", "reused": "{}"}
				tr.mu.Unlock()
			}
			var rolledBack []string
			if sameJournal {
				rolledBack = []string{"fresh", "reused"}
			}
			if err := tr.retractRolledBackArchiveSources(run, rolledBack, ""); err != nil {
				t.Fatal(err)
			}
			got, err := store.GetRunArchiveCollection(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, freshKept := got.Sources["fresh"]
			if sameJournal {
				if freshKept || !slices.Equal(got.ReplacedSources, []string{"reused"}) || got.Sources["reused"] != intent.Sources["reused"] {
					t.Fatalf("sources %v replaced %v; want fresh retracted and reused replaced again", got.Sources, got.ReplacedSources)
				}
				return
			}
			if !freshKept || len(got.ReplacedSources) != 0 {
				t.Fatalf("sources %v replaced %v; want both still required", got.Sources, got.ReplacedSources)
			}
		})
	}
}

// A clean rollback keeps its staged journal instead of restoring it while a
// rolled-back candidate's retraction has not committed: the journal is the
// only durable proof a successor can roll back from. The next evacuation
// retries the retraction and restores the journal it kept.
func TestRolledBackJournalIsKeptUntilTheRetractionCommits(t *testing.T) {
	tr, sqlite, run, _ := collectionCacheFixture(t, "gen-1", "gen-2")
	if err := tr.extendRunArchiveSources(run, []string{"gen-new"}, 0, bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	const owner = "rollback-owner"
	const generation = uint64(7)
	if held, err := sqlite.TryAcquireSchedulerLease(executionLeaseName, owner, time.Now(), time.Minute); err != nil || !held {
		t.Fatalf("lease = %v, %v", held, err)
	}
	guard := runEvacuationCheckpoint{Version: runEvacuationRollForwardCheckpointVersion, TestID: run.ID, Source: "gen-2", Generation: generation, OwnerID: owner,
		PreparedAt: time.Now().UTC(), Phase: runEvacuationPhaseStaged, StagedAt: time.Now().UTC(), StagedTargets: []string{"gen-new"},
		BeforeShards: map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 1}, {Group: "g", Target: "gen-2", VUsers: 1}}},
		NextShards:   map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-1", VUsers: 1}, {Group: "g", Target: "gen-new", VUsers: 1}}}}
	encoded, err := json.Marshal(guard)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(encoded)
	if result, err := sqlite.UpdateTestContinuityCheckpointIfLeaseHeld(run.ID, raw, executionLeaseName, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("continuity = %v, %v", result, err)
	}
	tr.mu.Lock()
	setContinuityCheckpointLocked(run, raw)
	tr.mu.Unlock()
	durable := func() string {
		t.Helper()
		record, err := sqlite.GetTest(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return record.ContinuityCheckpoint
	}
	store := &failingRetractionStore{SQLiteStore: sqlite}
	store.failures.Store(2)
	tr.testStore = sqliteOverlay(store)
	// The rollback's own retraction and the restore's retry both fail.
	if err := tr.retractRolledBackArchiveSources(run, []string{"gen-new"}, owner); err == nil {
		t.Fatal("the injected retraction failure was not reported")
	}
	tr.restoreRolledBackEvacuationJournal(run, raw, generation, owner)
	tr.mu.RLock()
	kept := run.keptEvacuationJournal
	tr.mu.RUnlock()
	if got := durable(); got != raw || kept != raw {
		t.Fatalf("journal restored over a pending retraction: durable %q kept %q", got, kept)
	}
	if got := collectionSources(t, sqlite, run.ID); !slices.Contains(got, "gen-new") {
		t.Fatalf("sources = %v; the injected failures should have kept gen-new", got)
	}
	// The next evacuation retries the retraction, then restores the journal
	// (its prior was never armed, so the column is empty again).
	tr.restoreKeptEvacuationJournal(run, generation, owner)
	tr.mu.RLock()
	kept = run.keptEvacuationJournal
	tr.mu.RUnlock()
	if got := durable(); got != "" || kept != "" {
		t.Fatalf("kept journal not restored: durable %q kept %q", got, kept)
	}
	if got := collectionSources(t, sqlite, run.ID); !slices.Equal(got, []string{"gen-1", "gen-2"}) {
		t.Fatalf("sources = %v, want gen-new retracted", got)
	}
}

// A continuity re-arm (a VUser scale) over a journal a clean rollback kept
// for its pending retraction retries the retraction and restores the
// journal first, so it re-arms instead of marking the journal abandoned.
// When that retry fails too, the journal is marked abandoned but stays kept,
// and a later re-arm still restores it once the retraction commits: the run
// can re-arm, evacuate and be adopted again, and the rolled-back candidate is
// retracted.
func TestKeptRolledBackJournalIsRestoredByAContinuityReArm(t *testing.T) {
	for _, failedRetries := range []int32{0, 1} {
		t.Run(map[int32]string{0: "retry commits", 1: "retry fails once more"}[failedRetries], func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			tr, sqlite, test, generation, owner, token, previous, next := evacuationCheckpointFixture(t)
			tr.evacuationRollbackRecovery = true
			row, err := sqlite.GetTest(test.ID)
			if err != nil {
				t.Fatal(err)
			}
			test.ProjectID, test.CreatedAt = row.ProjectID, row.StartTime
			if err := tr.prepareRunArchiveSources(test, []string{"gen-a"}, generation, token); err != nil {
				t.Fatal(err)
			}
			tr.armRunContinuity(context.Background(), test, generation, owner, token, previous)
			if err := tr.extendRunArchiveSources(test, []string{"gen-b"}, generation, token); err != nil {
				t.Fatal(err)
			}
			guard, err := tr.beginRunEvacuationCheckpoint(context.Background(), test, generation, owner, "gen-a", token, previous, next, runEvacuationCapacity{})
			if err != nil {
				t.Fatal(err)
			}
			if guard, err = tr.markRunEvacuationStaged(context.Background(), test, guard, generation, owner, []string{"gen-b"}, runEvacuationStagedTiming{}); err != nil {
				t.Fatal(err)
			}
			store := &failingRetractionStore{SQLiteStore: sqlite}
			store.failures.Store(2 + failedRetries)
			tr.testStore = sqliteOverlay(store)
			// The rollback's own retraction and the restore's retry fail: the
			// staged journal is kept.
			if err := tr.retractRolledBackArchiveSources(test, []string{"gen-b"}, owner); err == nil {
				t.Fatal("the injected retraction failure was not reported")
			}
			tr.restoreRolledBackEvacuationJournal(test, guard, generation, owner)
			tr.mu.RLock()
			kept := test.keptEvacuationJournal
			tr.mu.RUnlock()
			if kept != guard {
				t.Fatalf("journal not kept: %q", kept)
			}
			durable := func() string {
				t.Helper()
				record, err := sqlite.GetTest(test.ID)
				if err != nil {
					t.Fatal(err)
				}
				return record.ContinuityCheckpoint
			}
			scaled := cloneGroupShardMap(previous)
			scaled["ga"][0].VUsers = 8
			if failedRetries > 0 {
				// The re-arm's retry fails as well: the dead journal is marked
				// abandoned and the re-arm fails, but the journal stays kept.
				if err := tr.writeRunContinuity(context.Background(), test, generation, owner, token, scaled, ""); err == nil {
					t.Fatal("re-arm over an unresolved journal succeeded")
				}
				var abandoned runEvacuationCheckpoint
				if err := json.Unmarshal([]byte(durable()), &abandoned); err != nil || abandoned.AbandonedAt.IsZero() {
					t.Fatalf("journal not marked abandoned: %v", err)
				}
				if got := collectionSources(t, sqlite, test.ID); !slices.Contains(got, "gen-b") {
					t.Fatalf("sources = %v; the injected failures should have kept gen-b", got)
				}
			}
			// The VUser scale's re-arm retries the retraction, restores the
			// journal and re-arms with the scaled topology.
			if err := tr.writeRunContinuity(context.Background(), test, generation, owner, token, scaled, ""); err != nil {
				t.Fatalf("re-arm after a kept rollback: %v", err)
			}
			rearmed, present, err := decodeRunContinuityCheckpoint(durable())
			if err != nil || !present || rearmed.Shards["ga"][0].VUsers != 8 {
				t.Fatalf("re-armed checkpoint = %+v, %v", rearmed, err)
			}
			tr.mu.RLock()
			kept = test.keptEvacuationJournal
			tr.mu.RUnlock()
			adoptable := tr.isRunAdoptionCandidate(test)
			if kept != "" || !adoptable {
				t.Fatalf("kept %q adoptable %v; want the journal restored and the run adoptable", kept, adoptable)
			}
			if got := collectionSources(t, sqlite, test.ID); !slices.Equal(got, []string{"gen-a"}) {
				t.Fatalf("sources = %v, want gen-b retracted", got)
			}
			// The run can evacuate again.
			if _, err := tr.beginRunEvacuationCheckpoint(context.Background(), test, generation, owner, "gen-a", token, scaled, next, runEvacuationCapacity{}); err != nil {
				t.Fatalf("evacuation after the re-arm: %v", err)
			}
		})
	}
}

// racingRetractionStore runs during once, the first time the retraction reads
// the run's row: after it has read its proofs and the intent, before it
// writes.
type racingRetractionStore struct {
	SQLiteStore *storage.SQLiteStore
	once        sync.Once
	during      func()
}

func (s *racingRetractionStore) GetTest(id string) (*storage.TestRecord, error) {
	s.once.Do(s.during)
	return s.SQLiteStore.GetTest(id)
}

// An evacuation that stages a candidate again while a retraction for it is
// in flight waits for that retraction, then adds the candidate back: a
// staged candidate is never left out of the archive sources.
func TestStagingACandidateAgainWaitsForAnInFlightRetraction(t *testing.T) {
	tr, sqlite, run, _ := collectionCacheFixture(t, "gen-1", "gen-2")
	token := bytes.Repeat([]byte{1}, 32)
	if err := tr.extendRunArchiveSources(run, []string{"gen-new"}, 0, token); err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	run.rolledBackArchiveSources = map[string]string{"gen-new": ""}
	tr.mu.Unlock()
	staged := make(chan error, 1)
	var stagedDuringRetraction atomic.Bool
	tr.testStore = sqliteOverlay(&racingRetractionStore{SQLiteStore: sqlite, during: func() {
		go func() { staged <- tr.extendRunArchiveSources(run, []string{"gen-new"}, 0, token) }()
		select {
		case err := <-staged:
			stagedDuringRetraction.Store(true)
			staged <- err
		case <-time.After(200 * time.Millisecond):
		}
	}})
	if err := tr.retractRolledBackArchiveSources(run, nil, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-staged:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("staging the candidate again never finished")
	}
	if stagedDuringRetraction.Load() {
		t.Fatal("the candidate was staged again while its retraction was in flight")
	}
	if got := collectionSources(t, sqlite, run.ID); !slices.Equal(got, []string{"gen-1", "gen-2", "gen-new"}) {
		t.Fatalf("sources = %v, want the staged candidate required", got)
	}
	tr.mu.RLock()
	pending := len(run.rolledBackArchiveSources)
	tr.mu.RUnlock()
	if pending != 0 {
		t.Fatalf("retraction still pending: %v", run.rolledBackArchiveSources)
	}
}
