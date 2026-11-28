package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
	grpcCodes "google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

// deadGeneratorArchiveClient answers every archive request the way the
// transport to a killed generator does (HA-17, lab scenario H0T).
type deadGeneratorArchiveClient struct{ startupLifecycleFakeClient }

func (c *deadGeneratorArchiveClient) GetArchiveArtifact(context.Context, generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	return nil, grpcStatus.Error(grpcCodes.Unavailable, `connection error: desc = "transport: read tcp 10.0.0.1:50122->10.0.0.2:9092: read: connection reset by peer"`)
}

// partitionedGeneratorArchiveClient is a generator behind a partition that
// drops packets: the call runs out of time instead of being refused.
type partitionedGeneratorArchiveClient struct{ startupLifecycleFakeClient }

func (c *partitionedGeneratorArchiveClient) GetArchiveArtifact(context.Context, generatorrpc.ArchiveArtifactRequest) ([]byte, error) {
	return nil, grpcStatus.Error(grpcCodes.DeadlineExceeded, "context deadline exceeded")
}

// dyingArchiveClient serves its manifest and transactions file, then the
// generator dies part way through the resources file, leaving a complete
// transactions file staged. onFail runs at that moment.
type dyingArchiveClient struct {
	*archiveStreamingFakeClient
	onFail func()
}

func (c *dyingArchiveClient) StreamArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, maxBytes int64) (int64, error) {
	if request.Name != "resources.jsonl" {
		return c.archiveStreamingFakeClient.StreamArchiveArtifact(ctx, request, destination, maxBytes)
	}
	n, _ := destination.Write(bytes.Repeat([]byte("x"), 4096))
	if c.onFail != nil {
		c.onFail()
	}
	return int64(n), grpcStatus.Error(grpcCodes.Unavailable, "transport is closing")
}

// replacedSourceRun is a loss-tolerant run on gen-1..gen-3 whose gen-2 was
// lost. When replaced, an evacuation committed gen-2's share to gen-spare
// and kept gen-2 only as an archive source, as the evacuation commit does
// (distributed_resilience.go). Otherwise gen-2 still holds its assignment.
func replacedSourceRun(t *testing.T, id string, lost generatorClient, replaced bool) (*TestRunner, *ManagedTest, *retryingArchivePersistence, *distributedExecutionBackend) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	now := time.Now().UTC()
	test := &ManagedTest{
		ID: id, Name: "Replaced source", Status: "RUNNING", CreatedAt: now.Add(-5 * time.Minute), ProjectID: storage.DefaultProjectID,
		Assignment: &GeneratorAssignmentSettings{TolerateGeneratorLoss: true},
	}
	active := []string{"gen-1", "gen-3", "gen-spare"}
	if !replaced {
		active = []string{"gen-1", "gen-2", "gen-3"}
	}
	test.remoteClientsByTarget = make(map[string]generatorClient)
	test.remoteTargetStates = make(map[string]string)
	for _, target := range active {
		test.remoteClientsByTarget[target] = coverageArchiveClient(t, id)
		test.remoteTargetStates[target] = "COMPLETE"
		test.GeneratorShards = append(test.GeneratorShards, GeneratorShardSummary{Group: "checkout", Target: target, VUsers: 10})
	}
	if replaced {
		test.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": lost}
		test.remoteTargetStates["gen-2"] = remoteTargetStateEvacuated
	} else {
		test.remoteClientsByTarget["gen-2"] = lost
	}
	runner := NewTestRunner(1, NewHub(), nil)
	archiveStore := &retryingArchivePersistence{}
	runner.archiveStore = archiveStore
	runner.mu.Lock()
	runner.tests[id] = test
	runner.mu.Unlock()
	backend := newDistributedExecutionBackend([]string{"gen-1", "gen-2", "gen-3", "gen-spare"}, time.Second, nil)
	return runner, test, archiveStore, backend
}

func attachedReplacedSourceReport(t *testing.T, runner *TestRunner, test *ManagedTest, archiveStore *retryingArchivePersistence) *RunArchiveReport {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		archiveStore.mu.Lock()
		persisted := archiveStore.record
		archiveStore.mu.Unlock()
		runner.mu.RLock()
		attached := test.Archive != nil
		runner.mu.RUnlock()
		if persisted != nil && attached {
			report, err := buildRunArchiveReport(persisted)
			if err != nil {
				t.Fatal(err)
			}
			return report
		}
		if time.Now().After(deadline) {
			t.Fatal("the run's archive was not published")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// HA-17: a loss-tolerant run whose lost generator was fenced and replaced
// ends COMPLETE when that generator's archive cannot be collected, and the
// archive says which source is missing.
func TestDistributedCompletionDoesNotRequireReplacedGeneratorArchive(t *testing.T) {
	for _, tc := range []struct {
		name string
		lost generatorClient
	}{
		{"generator died", &deadGeneratorArchiveClient{}},
		{"generator partitioned", &partitionedGeneratorArchiveClient{}},
		{"generator died during the transfer", nil}, // client set below: it needs the run ID
		// A StatefulSet pod restarted under the same name holds no archive.
		{"generator restarted without its archive", &startupLifecycleFakeClient{}},
		// Evacuation keeps a nil transport when the source had none.
		{"no transport retained", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "replaced-source-" + strings.ReplaceAll(tc.name, " ", "-")
			runner, test, archiveStore, backend := replacedSourceRun(t, id, tc.lost, true)
			if tc.name == "generator died during the transfer" {
				test.remoteArchiveClientsByTarget["gen-2"] = &dyingArchiveClient{archiveStreamingFakeClient: coverageArchiveClient(t, id)}
			}
			backend.completeDistributedTestRun(runner, test, "COMPLETE", "")
			if test.Status != "COMPLETE" || test.Error != "" {
				t.Fatalf("outcome = %s/%q, want COMPLETE: the replaced generator's archive must not be required", test.Status, test.Error)
			}
			report := attachedReplacedSourceReport(t, runner, test, archiveStore)
			manifest := report.Manifest
			if manifest.Status != "COMPLETE" || manifest.Error != "" {
				t.Fatalf("archive outcome = %s/%q", manifest.Status, manifest.Error)
			}
			coverage := manifest.SourceCoverage
			if coverage == nil || coverage.Mode != "required" || len(coverage.Sources) != 4 {
				t.Fatalf("coverage: %+v", coverage)
			}
			for _, source := range coverage.Sources {
				if source.Collected != (source.Target != "gen-2") {
					t.Fatalf("source %s collected=%v: %+v", source.Target, source.Collected, coverage)
				}
			}
			if report.Overview.Transactions != 3 {
				t.Fatalf("surviving evidence: %d transactions, want 3", report.Overview.Transactions)
			}
			var finding *RunArchiveCompletenessFinding
			for i := range report.Completeness.Findings {
				if report.Completeness.Findings[i].Dimension == "generator_sources" {
					finding = &report.Completeness.Findings[i]
				}
			}
			if finding == nil || !strings.Contains(finding.Message, "1 of 4 known generator archive sources were not collected") || !strings.Contains(finding.Message, "gen-2") {
				t.Fatalf("missing source not reported: %+v", report.Completeness)
			}
			if report.Completeness.Status != "incomplete" {
				t.Fatalf("archive without gen-2 declared %q", report.Completeness.Status)
			}
			// CSV exports cannot be complete without gen-2's evidence. The text
			// is copied into export statuses unscrubbed, so it names no target.
			if manifest.CSVExportIncomplete != "1 replaced generator archive(s) were not collected; complete export cannot be verified" {
				t.Fatalf("CSV exports not marked incomplete: %q", manifest.CSVExportIncomplete)
			}
			// gen-2 holds no assignment any more, so the groups it ran are not
			// known: checkout is not called fully covered.
			if !strings.Contains(finding.Message, "Surviving measurements cover part of checkout.") {
				t.Fatalf("finding overstates coverage: %q", finding.Message)
			}
		})
	}
}

// A replaced generator that can be reached at the end still contributes the
// evidence it recorded before the loss.
func TestDistributedCompletionCollectsReachableReplacedGeneratorArchive(t *testing.T) {
	const id = "replaced-source-reachable"
	runner, test, archiveStore, backend := replacedSourceRun(t, id, nil, true)
	test.remoteArchiveClientsByTarget["gen-2"] = coverageArchiveClient(t, id)
	backend.completeDistributedTestRun(runner, test, "COMPLETE", "")
	if test.Status != "COMPLETE" || test.Error != "" {
		t.Fatalf("outcome = %s/%q", test.Status, test.Error)
	}
	report := attachedReplacedSourceReport(t, runner, test, archiveStore)
	coverage := report.Manifest.SourceCoverage
	if coverage == nil || coverage.Mode != "required" || len(coverage.Sources) != 4 {
		t.Fatalf("coverage: %+v", coverage)
	}
	for _, source := range coverage.Sources {
		if !source.Collected {
			t.Fatalf("source %s not collected: %+v", source.Target, coverage)
		}
	}
	if report.Overview.Transactions != 4 || report.Manifest.CSVExportIncomplete != "" {
		t.Fatalf("transactions=%d csv=%q", report.Overview.Transactions, report.Manifest.CSVExportIncomplete)
	}
	for _, finding := range report.Completeness.Findings {
		if finding.Dimension == "generator_sources" {
			t.Fatalf("collected run reported a source finding: %+v", finding)
		}
	}
}

// Control: a generator that was not replaced is still required. Its failed
// manifest fetch fails the run as before.
func TestDistributedCompletionStillRequiresNonReplacedGeneratorArchive(t *testing.T) {
	for _, tc := range []struct {
		name string
		lost generatorClient
		want string
	}{
		{"generator unreachable", &deadGeneratorArchiveClient{}, "fetch archive manifest from gen-2"},
		{"archive missing", &startupLifecycleFakeClient{}, "archive not available from targets: gen-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, test, _, backend := replacedSourceRun(t, "non-replaced-source", tc.lost, false)
			backend.completeDistributedTestRun(runner, test, "COMPLETE", "")
			if test.Status != "FAILED" || !strings.Contains(test.Error, "remote archive stage failed") || !strings.Contains(test.Error, tc.want) {
				t.Fatalf("outcome = %s/%q, want FAILED at the archive stage", test.Status, test.Error)
			}
		})
	}
	// "evacuating" is set before the source is fenced; an evacuation that
	// never committed leaves the generator in the run, and still required.
	t.Run("evacuation not committed", func(t *testing.T) {
		runner, test, _, backend := replacedSourceRun(t, "uncommitted-evacuation", &deadGeneratorArchiveClient{}, false)
		test.remoteTargetStates["gen-2"] = remoteTargetStateEvacuating
		backend.completeDistributedTestRun(runner, test, "COMPLETE", "")
		if test.Status != "FAILED" || !strings.Contains(test.Error, "fetch archive manifest from gen-2") {
			t.Fatalf("outcome = %s/%q, want FAILED at the archive stage", test.Status, test.Error)
		}
	})
}

func TestReplacedArchiveSourcesExcludeAssignedTargets(t *testing.T) {
	test := &ManagedTest{GeneratorShards: []GeneratorShardSummary{{Group: "g", Target: "reused"}}}
	test.remoteArchiveClientsByTarget = map[string]generatorClient{"retired": nil, "reused": nil, "active": nil}
	test.remoteTargetStates = map[string]string{"evacuated-no-client": remoteTargetStateEvacuated, "evacuating": remoteTargetStateEvacuating, "operator": "operator_evacuate"}
	test.remoteClientsByTarget = map[string]generatorClient{"active": nil}
	if got := replacedArchiveSourcesLocked(test); len(got) != 2 || !got["retired"] || !got["evacuated-no-client"] {
		t.Fatalf("replaced = %v, want retired and evacuated-no-client", got)
	}
	if test.telemetrySources != nil {
		t.Fatal("classification created the telemetry ledger under a read lock")
	}
	ledger := telemetrySourceLedgerLocked(test)
	ledger.assign("ledger-retired", time.Now())
	ledger.retire("ledger-retired", time.Now())
	ledger.retire("active", time.Now())          // a terminal publication of an active generator
	ledger.retire("reused", time.Now())          // a target that holds an assignment again
	ledger.assign("ledger-assigned", time.Now()) // assigned, never retired
	got := replacedArchiveSourcesLocked(test)
	if len(got) != 3 || !got["retired"] || !got["evacuated-no-client"] || !got["ledger-retired"] {
		t.Fatalf("replaced = %v, want retired, evacuated-no-client and ledger-retired", got)
	}
}

// Only the replaced source's own failure is forgiven: when the collection
// itself is cancelled while that source fails, the collection fails. (The
// worker's ctx.Err() guard is defensive: the post-loop ctx check would fail
// the collection even without it.)
func TestReplacedArchiveSourceFailureDoesNotHideCancellation(t *testing.T) {
	const id = "replaced-source-cancelled"
	runner, test, _, backend := replacedSourceRun(t, id, nil, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	test.remoteArchiveClientsByTarget["gen-2"] = &dyingArchiveClient{archiveStreamingFakeClient: coverageArchiveClient(t, id), onFail: cancel}
	bundles, coverage, err := backend.fetchRemoteArchiveBundlesWithCoverage(ctx, runner, test, true)
	defer cleanupRemoteArchiveBundles(bundles)
	// The source's own error, or the cancellation, may be the one reported.
	if err == nil || bundles != nil || coverage != nil || !(errors.Is(err, context.Canceled) || grpcStatus.Code(errors.Unwrap(err)) == grpcCodes.Unavailable || strings.Contains(err.Error(), "transport is closing")) {
		t.Fatalf("cancelled collection = %d bundles, %+v, %v; want it to fail", len(bundles), coverage, err)
	}
}

// With a durable collection intent and its source cache, a replaced source
// that died is not cached and the run's archive is still staged.
func TestReplacedArchiveSourceWithDurableCollectionIntent(t *testing.T) {
	tr, store, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
	run.remoteArchiveClientsByTarget = map[string]generatorClient{"gen-2": &deadGeneratorArchiveClient{}}
	delete(run.remoteClientsByTarget, "gen-2")
	run.remoteTargetStates = map[string]string{"gen-2": remoteTargetStateEvacuated}
	run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
	record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
	if err != nil || record == nil {
		t.Fatalf("stage = %+v, %v; want an archive without gen-2", record, err)
	}
	manifest, err := loadRunArchiveManifest(record.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	collected := map[string]bool{}
	for _, source := range manifest.SourceCoverage.Sources {
		collected[source.Target] = source.Collected
	}
	if manifest.SourceCoverage.Mode != "required" || len(collected) != 3 || !collected["gen-1"] || collected["gen-2"] || !collected["gen-spare"] {
		t.Fatalf("coverage: %+v", manifest.SourceCoverage)
	}
	intent, err := store.GetRunArchiveCollection(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, cachedDead := intent.CachedSources["gen-2"]; cachedDead || len(intent.CachedSources) != 2 {
		t.Fatalf("cached sources: %+v", intent.CachedSources)
	}
	// The stage records its decision with the intent for a later retry.
	if !slices.Equal(intent.ReplacedSources, []string{"gen-2"}) {
		t.Fatalf("live stage recorded replaced sources %v, want [gen-2]", intent.ReplacedSources)
	}
}

// After a controller failover, adoption drops an archive target it cannot
// redial and resets the target states; only the telemetry ledger, restored
// from its checkpoint, still records the evacuation. The durable collection
// intent still lists the dead generator.
func TestReplacedArchiveSourceAfterAdoptionKeepsRunComplete(t *testing.T) {
	for _, tc := range []struct {
		name    string
		retired bool
	}{{"evacuation recorded in the ledger", true}, {"no record of a replacement", false}} {
		t.Run(tc.name, func(t *testing.T) {
			tr, _, run, backend := collectionCacheFixture(t, "gen-1", "gen-2", "gen-spare")
			delete(run.remoteClientsByTarget, "gen-2")
			run.remoteArchiveClientsByTarget = nil
			run.remoteTargetStates = map[string]string{}
			run.GeneratorShards = []GeneratorShardSummary{{Group: "checkout", Target: "gen-1", VUsers: 1}, {Group: "checkout", Target: "gen-spare", VUsers: 1}}
			ledger := telemetrySourceLedgerLocked(run)
			for _, target := range []string{"gen-1", "gen-2", "gen-spare"} {
				ledger.assign(target, time.Now().Add(-time.Minute))
			}
			if tc.retired {
				ledger.retire("gen-2", time.Now().Add(-30*time.Second))
			}
			// The surviving generators' terminal publications retire them too;
			// they keep their clients and shards and stay required.
			ledger.retire("gen-1", time.Now())
			record, err := backend.stageRemoteArchive(tr, run, "COMPLETE", "", time.Now(), true)
			if !tc.retired {
				if err == nil || !strings.Contains(err.Error(), "archive not available from targets: gen-2") {
					t.Fatalf("stage = %+v, %v; want gen-2 still required", record, err)
				}
				return
			}
			if err != nil || record == nil {
				t.Fatalf("stage = %+v, %v; want an archive without gen-2", record, err)
			}
			manifest, err := loadRunArchiveManifest(record.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			for _, source := range manifest.SourceCoverage.Sources {
				if source.Collected != (source.Target != "gen-2") {
					t.Fatalf("coverage: %+v", manifest.SourceCoverage)
				}
			}
		})
	}
}

// A replaced source that fails after a complete file was staged leaves no
// staging directory behind; the surviving sources' directories stay.
func TestReplacedArchiveSourceFailureRemovesItsStagedFiles(t *testing.T) {
	const id = "replaced-source-staging"
	runner, test, _, backend := replacedSourceRun(t, id, nil, true)
	test.remoteArchiveClientsByTarget["gen-2"] = &dyingArchiveClient{archiveStreamingFakeClient: coverageArchiveClient(t, id)}
	bundles, coverage, err := backend.fetchRemoteArchiveBundlesWithCoverage(context.Background(), runner, test, true)
	defer cleanupRemoteArchiveBundles(bundles)
	if err != nil || len(bundles) != 3 || coverage == nil {
		t.Fatalf("fetch = %d bundles, %+v, %v", len(bundles), coverage, err)
	}
	entries, err := os.ReadDir(bundles[0].transferStageRoot)
	if err != nil {
		t.Fatal(err)
	}
	var staged []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "target-") {
			staged = append(staged, entry.Name())
		}
	}
	want := map[string]bool{}
	for _, bundle := range bundles {
		want[filepath.Base(filepath.Dir(bundle.transactionsPath))] = true
	}
	if len(staged) != 3 {
		t.Fatalf("staged source directories = %v, want only the 3 collected sources %v", staged, want)
	}
	for _, name := range staged {
		if !want[name] {
			t.Fatalf("staged directory %s belongs to no collected source", name)
		}
	}
}

// removeStagedSource removes one source's directory of its own live lease
// only: never after the lease closed or once its reservation was replaced.
func TestArchiveTransferLeaseRemoveStagedSource(t *testing.T) {
	transferCapacitySandbox(t, 1<<20)
	stage := func(t *testing.T) (*archiveTransferLease, string) {
		t.Helper()
		lease, err := reserveArchiveTransfer(context.Background(), 1024)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(lease.path, "target-001")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "transactions.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return lease, dir
	}
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }

	lease, dir := stage(t)
	if err := lease.removeStagedSource(dir); err != nil || exists(dir) || !exists(lease.path) {
		t.Fatalf("remove = %v, source left=%v, lease kept=%v", err, exists(dir), exists(lease.path))
	}
	if err := lease.removeStagedSource(dir); err != nil {
		t.Fatalf("removing an absent directory = %v, want nil", err)
	}
	if err := lease.removeStagedSource(lease.path); err == nil || !exists(lease.path) {
		t.Fatalf("removing the lease root = %v; it must be refused", err)
	}
	_ = lease.close()

	lease, dir = stage(t)
	marker := filepath.Join(lease.path, archiveTransferReservation)
	content, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := lease.removeStagedSource(dir); err == nil || !exists(dir) {
		t.Fatalf("remove after the reservation was replaced = %v, source left=%v; want refusal", err, exists(dir))
	}

	lease, dir = stage(t)
	lease.mu.Lock()
	lease.closed = true
	lease.mu.Unlock()
	if err := lease.removeStagedSource(dir); err == nil || !exists(dir) {
		t.Fatalf("remove on a closed lease = %v, source left=%v; want refusal", err, exists(dir))
	}
}

// removeArchiveTransferFile removes a staged file of a live lease under the
// capacity lock, never once its reservation was replaced, treats a closed
// lease (whose directory is gone) and a missing file as done, and removes a
// file outside any lease directly.
func TestRemoveArchiveTransferFile(t *testing.T) {
	transferCapacitySandbox(t, 1<<20)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	stage := func(t *testing.T) (*archiveTransferLease, string) {
		t.Helper()
		lease, err := reserveArchiveTransfer(context.Background(), 1024)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(lease.path, "target-000", "transactions.jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return lease, path
	}

	lease, path := stage(t)
	if err := removeArchiveTransferFile(lease, path); err != nil || exists(path) {
		t.Fatalf("remove inside the lease = %v, left=%v", err, exists(path))
	}
	if err := removeArchiveTransferFile(lease, path); err != nil {
		t.Fatalf("removing a missing file = %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeArchiveTransferFile(lease, outside); err != nil || exists(outside) {
		t.Fatalf("remove outside the lease = %v, left=%v", err, exists(outside))
	}
	if err := removeArchiveTransferFile(nil, filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("remove without a lease = %v", err)
	}
	_ = lease.close()

	lease, path = stage(t)
	marker := filepath.Join(lease.path, archiveTransferReservation)
	content, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeArchiveTransferFile(lease, path); err == nil || !exists(path) {
		t.Fatalf("remove after the reservation was replaced = %v, left=%v; want refusal", err, exists(path))
	}

	lease, path = stage(t)
	if err := lease.close(); err != nil {
		t.Fatal(err)
	}
	if err := removeArchiveTransferFile(lease, path); err != nil {
		t.Fatalf("remove after the lease closed = %v, want nil", err)
	}
}

// moveArchiveTransferFile moves a staged file out of a live lease under the
// capacity lock, refuses (leaving it) once the reservation was replaced or the
// lease closed, and renames a file outside any lease directly.
func TestMoveArchiveTransferFile(t *testing.T) {
	transferCapacitySandbox(t, 1<<20)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	stage := func(t *testing.T) (*archiveTransferLease, string) {
		t.Helper()
		lease, err := reserveArchiveTransfer(context.Background(), 1024)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(lease.path, "target-000", "page.har")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		return lease, path
	}
	archive := t.TempDir()

	lease, path := stage(t)
	to := filepath.Join(archive, "moved.har")
	if err := moveArchiveTransferFile(lease, path, to, os.Rename); err != nil || exists(path) || !exists(to) {
		t.Fatalf("move out of the lease = %v, source left=%v, moved=%v", err, exists(path), exists(to))
	}
	outside := filepath.Join(t.TempDir(), "outside.har")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := moveArchiveTransferFile(lease, outside, filepath.Join(archive, "outside.har"), os.Rename); err != nil || exists(outside) {
		t.Fatalf("move from outside the lease = %v, left=%v", err, exists(outside))
	}
	_ = lease.close()

	lease, path = stage(t)
	marker := filepath.Join(lease.path, archiveTransferReservation)
	content, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := moveArchiveTransferFile(lease, path, filepath.Join(archive, "refused.har"), os.Rename); err == nil || !exists(path) {
		t.Fatalf("move after the reservation was replaced = %v, left=%v; want refusal", err, exists(path))
	}

	lease, path = stage(t)
	lease.mu.Lock()
	lease.closed = true
	lease.mu.Unlock()
	if err := moveArchiveTransferFile(lease, path, filepath.Join(archive, "closed.har"), os.Rename); err == nil || !exists(path) {
		t.Fatalf("move on a closed lease = %v, left=%v; want refusal", err, exists(path))
	}
}

func TestRemoteArchiveSourceShareRefundsItsCharges(t *testing.T) {
	total := &remoteArchiveTransferBudget{remaining: 100}
	share := total.sourceShare()
	if err := share.reserve(60); err != nil {
		t.Fatal(err)
	}
	if err := share.reserve(50); err == nil {
		t.Fatal("share exceeded the total allowance")
	}
	share.release(100) // never hands back more than it charged
	if total.remaining != 100 || share.charged != 0 {
		t.Fatalf("after release: total=%d charged=%d", total.remaining, share.charged)
	}
	if err := share.reserve(70); err != nil {
		t.Fatal(err)
	}
	if err := total.reserve(20); err != nil {
		t.Fatal(err)
	}
	share.refund()
	if total.remaining != 80 || share.charged != 0 {
		t.Fatalf("after refund: total=%d charged=%d, want 80 and 0", total.remaining, share.charged)
	}
}
