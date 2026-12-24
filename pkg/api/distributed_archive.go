package api

// distributed_archive.go — split from distributed_execution_backend.go (same package, behavior-preserving).

import (
	"bytes"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	grpcCodes "google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

const (
	remoteArchiveManifestMaxBytes = int64(4 << 20)
	// Archive datasets can legitimately exceed gRPC's 4 MiB default and the old
	// unary call's 64 MiB override. These are safety ceilings, not buffer sizes:
	// production transfers and merges remain bounded to one 1 MiB gRPC chunk.
	remoteArchiveArtifactMaxBytes = int64(16 << 30)
	remoteArchiveTotalMaxBytes    = int64(32 << 30)
	remoteArchiveMaxTargets       = 256
	remoteArchiveFetchConcurrency = 8

	// Generator metrics archives are emitted on a one-second cadence. Fleet
	// windows begin at the earliest pending publication and admit peers only
	// within this half-cadence clock-skew bound. The fixed window start prevents
	// chained timestamps from widening the window, and at most one generator
	// snapshot contributes to it.
	remoteArchiveSummaryCadence      = time.Second
	remoteArchiveSummaryMaxClockSkew = remoteArchiveSummaryCadence / 2
)

var errUnconfirmedArchiveCollectionSource = errors.New("unconfirmed merged archive source requires publication recovery")

type archiveArtifactClient interface {
	GetArchiveArtifact(context.Context, generatorrpc.ArchiveArtifactRequest) ([]byte, error)
}

type streamingArchiveGeneratorClient interface {
	StreamArchiveArtifact(context.Context, generatorrpc.ArchiveArtifactRequest, io.Writer, int64) (int64, error)
}

func (b *distributedExecutionBackend) stageRemoteArchive(tr *TestRunner, test *ManagedTest, finalStatus, finalError string, completedAt time.Time, requireAll bool) (*storage.RunArchiveRecord, error) {
	return b.stageRemoteArchiveWithTargetHistory(tr, test, finalStatus, finalError, completedAt, requireAll, snapshotRemoteArchiveTargetHistory(tr, test))
}

func (b *distributedExecutionBackend) stageRemoteArchiveWithTargetHistory(tr *TestRunner, test *ManagedTest, finalStatus, finalError string, completedAt time.Time, requireAll bool, targetHistory []remoteArchiveTargetSnapshot) (*storage.RunArchiveRecord, error) {
	return b.stageRemoteArchiveWithTargetHistoryContext(context.Background(), tr, test, finalStatus, finalError, completedAt, requireAll, targetHistory)
}

// One attempt budget covers source-lock acquisition and every queued download.
// Local merge stages check cancellation before replacing the recoverable source.
func (b *distributedExecutionBackend) stageRemoteArchiveWithTargetHistoryContext(ctx context.Context, tr *TestRunner, test *ManagedTest, finalStatus, finalError string, completedAt time.Time, requireAll bool, targetHistory []remoteArchiveTargetSnapshot) (*storage.RunArchiveRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tr != nil && !tr.isExecutionLeader() {
		return nil, errNotExecutionLeader
	}
	ctx, cancelOperation := tr.archiveOperationContext(ctx)
	defer cancelOperation()
	sourceCtx, cancelSource := context.WithTimeout(ctx, archiveFinalizationAttemptTimeout)
	defer cancelSource()
	if err := sourceCtx.Err(); err != nil {
		return nil, err
	}
	if test == nil {
		return nil, fmt.Errorf("test is required")
	}
	tr.stopAndJoinLiveBrowserIntelligence(test, completedAt)
	if err := validateArchiveRunID(test.ID); err != nil {
		return nil, err
	}
	releaseSource, err := lockArchivePublicationSourceInRoot(sourceCtx, tr.runnerArchiveRoot(), test.ID)
	if err != nil {
		return nil, err
	}
	defer releaseSource()
	return b.stageRemoteArchiveUnderSourceFence(sourceCtx, tr, test, finalStatus, finalError, completedAt, requireAll, targetHistory, false)
}

// remoteArchiveRootFor is the archive root a run's generator archives are
// cached and merged in: the root a collection retry chose for the run
// (archiveCollectionRoot), else this controller's own slot root.
func (tr *TestRunner) remoteArchiveRootFor(test *ManagedTest) string {
	if test != nil && test.remoteArchiveRoot != "" {
		return test.remoteArchiveRoot
	}
	return tr.runnerArchiveRoot()
}

type fencedEvidenceReceiptResetStore interface {
	ResetAcceptedRunEvidenceReceiptsIfLeaseHeld(testID string, executionGeneration uint64, leaseName, leaseOwner string) (bool, int64, error)
}

// resetAcceptedRunEvidenceReceipts forgets a staging attempt's accepted
// receipt claims. With scale-out the reset is fenced like the run's other
// archive work writes, by the execution lease and the slot that owns the run,
// so a controller that lost its lease or a slot that no longer owns the run
// cannot forget the claims of the attempt that does. Without scale-out it is
// the baseline unfenced reset.
func (tr *TestRunner) resetAcceptedRunEvidenceReceipts(store storage.RunEvidenceReceiptStore, testID string, generation uint64) error {
	if tr != nil && tr.scaleOutEnabled && tr.durableExecutionFence {
		if fenced, ok := store.(fencedEvidenceReceiptResetStore); ok {
			leaseOwner, err := tr.requireCurrentExecutionFenceToken()
			if err != nil {
				return err
			}
			held, _, err := fenced.ResetAcceptedRunEvidenceReceiptsIfLeaseHeld(testID, generation, tr.executionLeaseName(), leaseOwner)
			if err != nil {
				return err
			}
			if !held {
				return errNotExecutionLeader
			}
			return nil
		}
	}
	_, err := store.ResetAcceptedRunEvidenceReceipts(testID, generation)
	return err
}

// The caller owns the source fence and operation deadline. Recovery uses a
// detached durable terminal snapshot and never overwrites an unconfirmed source.
func (b *distributedExecutionBackend) stageRemoteArchiveUnderSourceFence(sourceCtx context.Context, tr *TestRunner, test *ManagedTest, finalStatus, finalError string, completedAt time.Time, requireAll bool, targetHistory []remoteArchiveTargetSnapshot, recovered bool) (*storage.RunArchiveRecord, error) {
	if err := sourceCtx.Err(); err != nil {
		return nil, err
	}
	if tr != nil && !tr.isExecutionLeader() {
		return nil, errNotExecutionLeader
	}
	archiveRoot, err := resolveArchiveDirectoryRoot(tr.remoteArchiveRootFor(test), true)
	if err != nil {
		return nil, fmt.Errorf("prepare distributed archive root: %w", err)
	}
	if existing, err := tr.existingCollectedArchive(test); err != nil || existing != nil {
		return existing, err
	}
	// A failed earlier attempt's receipt claims describe an archive that
	// was never published: forget them before this attempt claims its own.
	if store, ok := tr.receiptStore(); ok {
		tr.mu.RLock()
		generation := test.executionGeneration
		tr.mu.RUnlock()
		if err := tr.trackDurableWrite(func() error {
			return tr.resetAcceptedRunEvidenceReceipts(store, test.ID, generation)
		}); err != nil {
			return nil, fmt.Errorf("reset evidence receipts: %w", err)
		}
	}
	mergeOutput, err := newArchiveMergeBudget(archiveRoot)
	if err != nil {
		return nil, err
	}
	defer mergeOutput.close()
	mergeOutput.ctx = sourceCtx
	archiveParent, err := ensureArchiveRelativeDirectory(archiveRoot, "remote", 0o755)
	if err != nil {
		return nil, fmt.Errorf("prepare distributed archive parent: %w", err)
	}
	archiveDir := filepath.Join(archiveParent, test.ID)
	if archiveInfo, statErr := os.Lstat(archiveDir); statErr == nil {
		if archiveInfo.Mode()&os.ModeSymlink != 0 || !archiveInfo.IsDir() {
			return nil, fmt.Errorf("existing distributed archive run root %q is not a non-symlink directory", archiveDir)
		}
	} else if !os.IsNotExist(statErr) {
		return nil, statErr
	}

	// retractErr explains a required collection that fails on a rolled-back
	// candidate this stage could not retract.
	var retractErr error
	if !recovered {
		// An evacuation candidate whose rollback this process saw but could
		// not yet take out of the collection intent is retracted first, so
		// it is not required below. A failure leaves it required: a required
		// collection then fails on it, and that failure names this one.
		if err := tr.retractRolledBackArchiveSources(test, nil, ""); err != nil {
			retractErr = err
			slog.Warn("rolled-back evacuation candidates stay archive sources", "test_id", test.ID, "error", err)
		}
		// This stage decides which generators were replaced; a later
		// collection retry reads the same decision from the intent. A write
		// failure only costs the retry that knowledge.
		if err := tr.recordReplacedArchiveSources(test, nil, nil); err != nil {
			slog.Warn("could not record the run's replaced archive sources", "test_id", test.ID, "error", err)
		}
	}
	cache, err := tr.openCollectionSourceCache(sourceCtx, test)
	if err != nil {
		return nil, err
	}
	if cache != nil {
		defer cache.close()
	}
	bundles, coverage, err := b.fetchRemoteArchiveBundlesWithCache(sourceCtx, tr, test, requireAll, cache)
	if err != nil {
		if retractErr != nil {
			err = fmt.Errorf("%w (rolled-back evacuation candidates that never ran the run's load are still required archive sources: %v)", err, retractErr)
		}
		return nil, err
	}
	defer cleanupRemoteArchiveBundles(bundles)
	if err := sourceCtx.Err(); err != nil {
		return nil, err
	}
	if len(bundles) == 0 {
		if requireAll {
			return nil, fmt.Errorf("no remote archive bundles were available")
		}
		return nil, nil
	}

	manifest := mergeRemoteArchiveManifest(tr, test, bundles, finalStatus, finalError, completedAt)
	manifest.SourceCoverage = coverage
	manifest.BrowserProofAuthorityMode = "distributed"
	if !recovered {
		if envelope := test.browserDistributedClockEnvelope(); envelope != nil {
			manifest.BrowserProofAuthorityMode = "distributed_envelope"
			manifest.BrowserProofClockEnvelope = envelope
		}
	}
	intent, intentErr := tr.runArchiveCollectionIntent(test)
	if intentErr != nil {
		return nil, intentErr
	}
	if intent != nil {
		for _, owner := range intent.Sources {
			manifest.BrowserProofExpectedOwners = append(manifest.BrowserProofExpectedOwners, owner)
		}
		sort.Strings(manifest.BrowserProofExpectedOwners)
	}

	if !requireAll {
		manifest.CSVExportIncomplete = "not all generator archives were required; complete export cannot be verified"
	}
	// Source coverage names the generators; this text is copied into every
	// export status and is not scrubbed, so it names none.
	replacedNotCollected := ""
	if missing := replacedSourcesNotCollected(coverage); requireAll && missing > 0 {
		replacedNotCollected = fmt.Sprintf("%d replaced generator archive(s) were not collected; complete export cannot be verified", missing)
		manifest.CSVExportIncomplete = replacedNotCollected
	}
	if recovered {
		// Generator receipts cannot reconstruct volatile controller-only evidence.
		manifest.SourceCoverage.Mode = "best_effort"
		manifest.CSVExportIncomplete = "archive recovered from retained generator sources; controller-only timeline and telemetry evidence may be unavailable"
		if replacedNotCollected != "" {
			manifest.CSVExportIncomplete += "; " + replacedNotCollected
		}
	}
	workingDir, err := createArchiveTemporaryDirectory(archiveParent, filepath.Base(archiveDir)+"-staging", 0o755)
	if err != nil {
		return nil, err
	}
	defer func() { _ = removeArchiveSubdirectory(archiveParent, workingDir) }()

	if err := writeMergedRemoteArchiveFilesWithBudget(workingDir, &manifest, bundles, targetHistory, mergeOutput, test); err != nil {
		return nil, err
	}
	acceptor := fenceReceiptAcceptor(sourceCtx, tr.acceptRemoteHARReceipt(test, remoteEvidenceTargets(bundles)))
	if err := mergeRemoteHARArtifacts(workingDir, &manifest, bundles, acceptor, mergeOutput); err != nil {
		return nil, err
	}
	if err := mergeRemoteInteractions(workingDir, &manifest, bundles, acceptor, mergeOutput); err != nil {
		return nil, err
	}
	if err := mergeRemoteDeviceArtifacts(workingDir, &manifest, bundles, acceptor, mergeOutput); err != nil {
		return nil, err
	}
	if err := writeDistributedELKEvidence(workingDir, &manifest, tr, test, completedAt, mergeOutput); err != nil {
		return nil, err
	}
	if err := writeDistributedDynatraceEvidence(workingDir, &manifest, tr, test, completedAt, mergeOutput); err != nil {
		return nil, err
	}
	if err := writeDistributedProviderLookups(workingDir, &manifest, tr, test, mergeOutput); err != nil {
		return nil, err
	}
	if err := applyTransactionSLARules(workingDir, &manifest); err != nil {
		return nil, err
	}
	if err := applyTransactionResponseTimeSLAs(workingDir, &manifest); err != nil {
		return nil, err
	}
	if err := applyLatencyGoalNotTimed(workingDir, &manifest); err != nil {
		return nil, err
	}
	conversion, err := newArchiveConversionBudget(archiveRoot)
	if err != nil {
		return nil, err
	}
	conversion.backlog = mergeOutput.backlog
	defer conversion.close()
	conversion.ctx = sourceCtx
	if err := writeArchiveParquetFiles(workingDir, &manifest, conversion); err != nil {
		return nil, err
	}
	if err := materializeDeclaredCSVExports(workingDir, &manifest, conversion); err != nil {
		return nil, err
	}
	if err := updateRunArchiveArtifactIntegrity(workingDir, &manifest); err != nil {
		return nil, err
	}
	manifestContent, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	workingManifestPath := filepath.Join(workingDir, runArchiveManifestFileName)
	if err := writeDurableArchiveMergeManifest(workingManifestPath, manifestContent, mergeOutput); err != nil {
		return nil, err
	}
	if err := sourceCtx.Err(); err != nil {
		return nil, err
	}
	if existing, err := tr.existingCollectedArchive(test); err != nil || existing != nil {
		return existing, err
	}
	if err := sourceCtx.Err(); err != nil {
		return nil, err
	}
	// A previous collector may have committed this directory but crashed before
	// recording its publication job. The process-local commit fence does not
	// survive that crash; preserving the unconfirmed source closes that handoff
	// gap. Recovery must validate and publish it before another collection.
	if _, err := os.Lstat(archiveDir); err == nil {
		return nil, errUnconfirmedArchiveCollectionSource
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := atomicReplaceArchiveDirectory(workingDir, archiveDir); err != nil {
		return nil, err
	}

	archiveBackend := currentArchiveBackend()
	record := &storage.RunArchiveRecord{
		TestID:               manifest.TestID,
		RunIncarnation:       manifest.Provenance.RunIncarnation,
		ExecutionGeneration:  manifest.Provenance.ExecutionGeneration,
		RefKey:               test.RefKey,
		SchemaVersion:        manifest.SchemaVersion,
		ArchiveBackend:       archiveBackend.Backend,
		ArchivePath:          archiveDir,
		ManifestPath:         filepath.Join(archiveDir, runArchiveManifestFileName),
		ManifestSHA256:       sha256BytesHex(manifestContent),
		ArchiveURI:           archiveBackend.runURI(manifest.TestID),
		ManifestURI:          archiveBackend.manifestURI(manifest.TestID),
		TransactionCount:     manifest.TransactionCount,
		ResourceSampleCount:  manifest.ResourceSampleCount,
		IntervalSummaryCount: manifest.IntervalSummaryCount,
		CreatedAt:            manifest.CreatedAt,
		CompletedAt:          manifest.CompletedAt,
	}

	// Publication is deliberately deferred to the durable archive-finalization
	// outbox. The merged local directory is the recoverable source of truth until
	// adjunct generation, object upload, and the catalog UPSERT all commit.
	return record, nil
}

// fenceReceiptAcceptor stops recording receipts once the source context
// ends: a controller that lost the run's lease mid-merge records no further
// receipts (each accept also proves the lease term in its own transaction).
func fenceReceiptAcceptor(sourceCtx context.Context, accept harReceiptAcceptor) harReceiptAcceptor {
	if sourceCtx == nil {
		return accept
	}
	return func(entry RunArchiveEvidenceArtifact) (string, error) {
		if err := sourceCtx.Err(); err != nil {
			return "", err
		}
		return accept(entry)
	}
}

func writeDistributedELKEvidence(root string, manifest *RunArchiveManifest, tr *TestRunner, test *ManagedTest, completedAt time.Time, budgets ...*archiveOutputBudget) error {
	if manifest == nil || test == nil || test.ELKCapture == nil {
		return nil
	}
	outputBudget, err := mergeBudget(root, budgets)
	if err != nil {
		return err
	}
	if len(budgets) == 0 {
		defer outputBudget.close()
	}
	manifest.ELKEvidenceFile = "elk_evidence.jsonl"
	manifest.ELKObservation = elkObservation(manifest.ELKEvidenceFile)
	var artifacts *runArtifacts
	if tr != nil {
		tr.mu.RLock()
		artifacts = test.elkArtifacts
		tr.mu.RUnlock()
	} else {
		artifacts = test.elkArtifacts
	}
	var samples []ELKLogSample
	var metrics map[string]float64
	if artifacts != nil {
		artifacts.stopMonitoring()
		artifacts.elkMu.Lock()
		samples = append(samples, artifacts.elkSamples...)
		if artifacts.elkStatus != nil {
			metrics = cloneFloat64Map(artifacts.elkStatus.Metrics)
		}
		artifacts.elkMu.Unlock()
	}
	if err := writeArchiveMergeJSONL(filepath.Join(root, manifest.ELKEvidenceFile), outputBudget, func(encoder *json.Encoder) error {
		for _, sample := range samples {
			sample = sanitizeELKSample(sample)
			if err := encoder.Encode(sample); err != nil {
				return err
			}
			manifest.ELKEvidenceCount++
		}
		return nil
	}); err != nil {
		return err
	}
	if len(metrics) == 0 {
		return nil
	}
	resourcePath, err := archiveArtifactPath(root, manifest.ResourceSamplesFile)
	if err != nil {
		return err
	}
	file, err := openArchiveArtifactForAppend(filepath.Dir(resourcePath), filepath.Base(resourcePath))
	if err != nil {
		return err
	}
	record := ResourceSample{Timestamp: completedAt, TestID: test.ID, TestName: test.Name, External: elkExternalMetrics(test.ELKCapture.ConnectionID, metrics)}
	encodeErr := json.NewEncoder(&archiveOutputFile{file: file, budget: outputBudget}).Encode(record)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(encodeErr, syncErr, closeErr); err != nil {
		return err
	}
	manifest.ResourceSampleCount++
	return nil
}

func writeDistributedDynatraceEvidence(root string, manifest *RunArchiveManifest, tr *TestRunner, test *ManagedTest, completedAt time.Time, budgets ...*archiveOutputBudget) error {
	if manifest == nil || test == nil || test.DynatraceCapture == nil {
		return nil
	}
	outputBudget, err := mergeBudget(root, budgets)
	if err != nil {
		return err
	}
	if len(budgets) == 0 {
		defer outputBudget.close()
	}
	manifest.DynatraceEvidenceFile = "dynatrace_evidence.jsonl"
	var artifacts *runArtifacts
	if tr != nil {
		tr.mu.RLock()
		artifacts = test.dynatraceArtifacts
		tr.mu.RUnlock()
	} else {
		artifacts = test.dynatraceArtifacts
	}
	var records []DynatraceEvidenceRecord
	var metrics map[string]float64
	if artifacts != nil {
		artifacts.stopMonitoring()
		artifacts.dynatraceMu.Lock()
		for index := range artifacts.dynatraceLogs {
			logSample := artifacts.dynatraceLogs[index]
			records = append(records, DynatraceEvidenceRecord{Type: "log_sample", Log: &logSample})
		}
		for index := range artifacts.dynatraceProblems {
			problem := artifacts.dynatraceProblems[index]
			records = append(records, DynatraceEvidenceRecord{Type: "problem_summary", Problem: &problem})
		}
		if artifacts.dynatraceStatus != nil {
			metrics = cloneFloat64Map(artifacts.dynatraceStatus.Metrics)
		}
		artifacts.dynatraceMu.Unlock()
	}
	if err := writeArchiveMergeJSONL(filepath.Join(root, manifest.DynatraceEvidenceFile), outputBudget, func(encoder *json.Encoder) error {
		for _, record := range records {
			if record.Log != nil {
				sample := sanitizeDynatraceLog(*record.Log)
				record.Log = &sample
			}
			if record.Problem != nil {
				problem := sanitizeDynatraceProblem(*record.Problem)
				record.Problem = &problem
			}
			if err := encoder.Encode(record); err != nil {
				return err
			}
			manifest.DynatraceEvidenceCount++
		}
		return nil
	}); err != nil {
		return err
	}
	if len(metrics) == 0 {
		return nil
	}
	resourcePath, err := archiveArtifactPath(root, manifest.ResourceSamplesFile)
	if err != nil {
		return err
	}
	file, err := openArchiveArtifactForAppend(filepath.Dir(resourcePath), filepath.Base(resourcePath))
	if err != nil {
		return err
	}
	record := ResourceSample{Timestamp: completedAt, TestID: test.ID, TestName: test.Name, External: dynatraceExternalMetrics(test.DynatraceCapture.ConnectionID, metrics)}
	encodeErr := json.NewEncoder(&archiveOutputFile{file: file, budget: outputBudget}).Encode(record)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(encodeErr, syncErr, closeErr); err != nil {
		return err
	}
	manifest.ResourceSampleCount++
	return nil
}

// remoteEvidenceTargets maps each source identity whose evidence the
// merge may receipt to the generator target holding it, so the published
// archive's acknowledgement reaches that generator. A source's device
// sessions sidecar counts too: a generator whose every device file was
// omitted (pixels withheld after a secret, say) still has its sidecar
// receipted, and must be told to delete it.
func remoteEvidenceTargets(bundles []remoteArchiveBundle) map[string]string {
	targets := map[string]string{}
	for _, bundle := range bundles {
		for _, har := range bundle.hars {
			targets[har.entry.SourceIdentity] = bundle.target
		}
		if bundle.interactions != nil {
			targets[bundle.interactions.entry.SourceIdentity] = bundle.target
		}
		for _, device := range bundle.deviceArtifacts {
			targets[device.entry.SourceIdentity] = bundle.target
		}
		if bundle.deviceSessions != nil {
			targets[bundle.deviceSessions.entry.SourceIdentity] = bundle.target
		}
	}
	return targets
}

type remoteArchiveBundle struct {
	// Set only from controller-owned admission provenance, never the remote manifest.
	processorProgressExpected bool
	target                    string
	region                    string
	manifestData              []byte
	manifest                  RunArchiveManifest
	transactionsPath          string
	resourcesPath             string
	browserReceiptsPath       string
	browserDocumentsPath      string
	summariesPath             string
	// hars are the source's fetched, verified HARs; harOmitted counts the
	// ones it declared that could not be fetched.
	hars       []stagedRemoteHAR
	harOmitted map[string]int64
	// interactions is the source's fetched, verified interactions sidecar;
	// interactionsUnavailable says why a declared one could not be fetched.
	interactions            *stagedRemoteHAR
	interactionsUnavailable string
	// deviceArtifacts are the source's fetched, verified device artifacts;
	// deviceOmitted counts the declared ones left out, deviceOmittedNames
	// says why per artifact, and deviceSource is the source identity its
	// sessions came from.
	deviceArtifacts    []stagedRemoteHAR
	deviceOmitted      map[string]int64
	deviceOmittedNames map[string]string
	deviceSource       string
	// deviceSessions are the sessions the source's sidecar lists;
	// deviceSessionsUnavailable marks a declared sidecar that could not be
	// fetched or read.
	deviceSessions            *remoteDeviceSessions
	deviceSessionsUnavailable bool
	// deviceUnlisted are the recordings of deviceSessions that got no
	// session slot (remoteDeviceSessionSlots): not listed, their files not
	// fetched.
	deviceUnlisted    map[string]bool
	transferStageRoot string
	transferLease     *archiveTransferLease
}

func cleanupRemoteArchiveBundles(bundles []remoteArchiveBundle) {
	seen := make(map[string]struct{})
	leases := make(map[*archiveTransferLease]struct{})
	for _, bundle := range bundles {
		if bundle.transferLease != nil {
			if _, ok := leases[bundle.transferLease]; ok {
				continue
			}
			leases[bundle.transferLease] = struct{}{}
			_ = bundle.transferLease.close()
			continue
		}
		root := strings.TrimSpace(bundle.transferStageRoot)
		if root == "" {
			continue
		}
		if _, ok := seen[root]; ok {
			continue
		}
		seen[root] = struct{}{}
		_ = removeArchiveSubdirectory(filepath.Dir(root), root)
	}
}

func (b *distributedExecutionBackend) fetchRemoteArchiveBundles(tr *TestRunner, test *ManagedTest, requireAll bool) ([]remoteArchiveBundle, error) {
	return b.fetchRemoteArchiveBundlesContext(context.Background(), tr, test, requireAll)
}

type remoteArchiveTransferBudget struct {
	lease     *archiveTransferLease
	mu        sync.Mutex
	remaining int64
	// parent, when set, holds the allowance: this budget only counts what
	// it charged there, so the charge can be handed back (sourceShare).
	parent  *remoteArchiveTransferBudget
	charged int64

	// dropOnRefusal marks a replaced source's share of the required
	// allowance (replacedSourceShare): a refused reservation drops that
	// source. The fields after it are guarded by the allowance's mu.
	dropOnRefusal bool
	// ctx bounds the share's waits for room: the replaced phase's deadline.
	ctx context.Context
	// contending is set while the share's archive transfer runs, from
	// enterTransfer to settle: only then may a sibling wait for it.
	contending, transferEnded bool
	// waitingFor is what the share's blocked reservation needs (0 while it
	// is not waiting for room). It stays set after a wake until the
	// reservation re-takes the allowance's mu and returns.
	waitingFor int64
	// doomed is set when a refusal dropped the share; dropEnded once settle
	// ended that drop.
	doomed, dropEnded bool

	// The allowance's own fields (guarded by its mu): contenders are the
	// replaced shares whose archive transfer runs, dropping counts the doomed
	// shares whose drop has not ended, and changed is closed (then replaced)
	// whenever room may have appeared or a share stopped contending, so a
	// waiting reservation decides again.
	contenders map[*remoteArchiveTransferBudget]struct{}
	dropping   int
	changed    chan struct{}
}

// replacedReservationWaitTestHook, when set by a test, runs (under the
// allowance's lock) each time a replaced share's reservation starts waiting
// for room.
var replacedReservationWaitTestHook func()

// remoteDeviceSessionSlotsTestHook, when set, is given each collection
// attempt's device session slots (tests).
var remoteDeviceSessionSlotsTestHook func(*remoteDeviceSessionSlots)

// errRemoteArchiveTotalExceeded is the refusal of a transfer allowance.
var errRemoteArchiveTotalExceeded = fmt.Errorf("remote archive total size limit of %d bytes was exceeded", remoteArchiveTotalMaxBytes)

// transferLease is the disk lease this budget's files are staged in, if any.
func (b *remoteArchiveTransferBudget) transferLease() *archiveTransferLease {
	if b == nil {
		return nil
	}
	return b.lease
}

// sourceShare returns a budget that charges b and counts its own charges, so
// one source's bytes can be handed back if that source is dropped.
func (b *remoteArchiveTransferBudget) sourceShare() *remoteArchiveTransferBudget {
	if b == nil {
		return nil
	}
	return &remoteArchiveTransferBudget{parent: b, lease: b.lease}
}

// replacedSourceShare is a replaced source's sourceShare of the required
// allowance b, whose refused reservation drops the source (reserveReplaced).
// ctx bounds its waits for room.
func (b *remoteArchiveTransferBudget) replacedSourceShare(ctx context.Context) *remoteArchiveTransferBudget {
	share := b.sourceShare()
	if share != nil {
		share.dropOnRefusal = true
		share.ctx = ctx
	}
	return share
}

// changedLocked is the channel the next change closes; b is the allowance
// and its mu is held.
func (b *remoteArchiveTransferBudget) changedLocked() <-chan struct{} {
	if b.changed == nil {
		b.changed = make(chan struct{})
	}
	return b.changed
}

// notifyLocked wakes every reservation waiting on the allowance b (mu held).
func (b *remoteArchiveTransferBudget) notifyLocked() {
	if b.changed != nil {
		close(b.changed)
		b.changed = nil
	}
}

// enterTransfer marks the start of a replaced share's archive transfer: until
// settle, a sibling refused for room may wait for this share to finish its
// transfer or be dropped. It is a no-op for any other budget, and once the
// share's transfer ended or a refusal doomed it.
func (b *remoteArchiveTransferBudget) enterTransfer() {
	if b == nil || b.parent == nil || !b.dropOnRefusal {
		return
	}
	root := b.parent
	root.mu.Lock()
	defer root.mu.Unlock()
	if b.contending || b.transferEnded || b.doomed {
		return
	}
	b.contending = true
	if root.contenders == nil {
		root.contenders = map[*remoteArchiveTransferBudget]struct{}{}
	}
	root.contenders[b] = struct{}{}
}

// refund hands everything this share charged back to its parent. The caller
// must first remove the files those bytes were written to.
func (b *remoteArchiveTransferBudget) refund() {
	if b == nil || b.parent == nil {
		return
	}
	b.mu.Lock()
	charged := b.charged
	b.charged = 0
	b.mu.Unlock()
	b.parent.release(charged)
}

// settle ends a replaced share's archive transfer and, when a refusal doomed
// it, its drop, once its bytes were refunded (or, when its files could not be
// removed, are kept charged): reservations waiting for room decide again.
// Every exit of the source's fetch may call it; each part ends once, and it
// is a no-op for any other budget.
func (b *remoteArchiveTransferBudget) settle() {
	if b == nil || b.parent == nil || !b.dropOnRefusal {
		return
	}
	root := b.parent
	root.mu.Lock()
	defer root.mu.Unlock()
	changed := false
	if !b.transferEnded {
		b.transferEnded = true
		if b.contending {
			b.contending = false
			delete(root.contenders, b)
			changed = true
		}
	}
	if b.doomed && !b.dropEnded {
		b.dropEnded = true
		root.dropping--
		changed = true
	}
	if changed {
		root.notifyLocked()
	}
}

func (b *remoteArchiveTransferBudget) reserve(size int64) error {
	if size < 0 {
		return fmt.Errorf("archive transfer size cannot be negative")
	}
	if b.parent != nil && b.dropOnRefusal {
		return b.reserveReplaced(size)
	}
	return b.reserveFor(size)
}

// reserveFor charges size up the chain to the allowance. A refusal while a
// doomed share is still dropping waits for that drop to end and tries again;
// a refusal with none dropping is final.
func (b *remoteArchiveTransferBudget) reserveFor(size int64) error {
	if b.parent != nil {
		if err := b.parent.reserveFor(size); err != nil {
			return err
		}
		b.mu.Lock()
		b.charged += size
		b.mu.Unlock()
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for size > b.remaining {
		if b.dropping == 0 {
			return errRemoteArchiveTotalExceeded
		}
		changed := b.changedLocked()
		b.mu.Unlock()
		<-changed
		b.mu.Lock()
	}
	b.remaining -= size
	return nil
}

// reserveReplaced charges a replaced share's reservation to the allowance
// (its parent). When size does not fit, the share waits while a doomed share
// is still dropping, and otherwise refusalVictimLocked decides: the share
// waits for a sibling still transferring, or the share or a waiting sibling
// is doomed. A doomed share's reservations are refused from then on, and the
// allowance counts it as dropping until settle. A wait ends when the
// allowance changes, or with ctx's error when ctx ends first.
func (b *remoteArchiveTransferBudget) reserveReplaced(size int64) error {
	root := b.parent
	root.mu.Lock()
	defer root.mu.Unlock()
	defer func() { b.waitingFor = 0 }()
	for {
		if b.doomed {
			return errRemoteArchiveTotalExceeded
		}
		if size <= root.remaining {
			root.remaining -= size
			b.mu.Lock()
			b.charged += size
			b.mu.Unlock()
			return nil
		}
		if root.dropping == 0 {
			switch victim := root.refusalVictimLocked(b, size); victim {
			case nil:
			case b:
				b.doomed = true
				root.dropping++
				return errRemoteArchiveTotalExceeded
			default:
				victim.doomed = true
				root.dropping++
				root.notifyLocked()
			}
		}
		changed := root.changedLocked()
		b.waitingFor = size
		if hook := replacedReservationWaitTestHook; hook != nil {
			hook()
		}
		root.mu.Unlock()
		var done <-chan struct{}
		if b.ctx != nil {
			done = b.ctx.Done()
		}
		select {
		case <-changed:
			root.mu.Lock()
		case <-done:
			root.mu.Lock()
			if b.doomed {
				return errRemoteArchiveTotalExceeded
			}
			return b.ctx.Err()
		}
	}
}

// refusalVictimLocked decides a replaced share s's reservation of size that
// does not fit the allowance b while no doomed share is dropping (b's mu
// held). It returns nil when s should wait, or the share to doom:
//   - s itself when size does not fit even if every other contending share
//     were dropped and handed back what it holds;
//   - nil while another contending share holding bytes is still
//     transferring (not waiting for room): it will either finish its
//     transfer, after which s decides again on what is left, or be dropped,
//     which hands its bytes back;
//   - nil while another contending share's waiting reservation fits what is
//     free: room appeared after it began waiting (only release adds room,
//     and it wakes every waiter), and it has not re-taken mu yet. It takes
//     its room and goes on transferring, so it is treated as transferring;
//     its waitingFor is cleared only when its reservation returns;
//   - otherwise every other contending share holding bytes waits for room
//     too, so waiting longer cannot help and one is doomed: the largest,
//     what it holds plus what it asks for (s on a tie). A waiting share
//     whose reservation would not fit even alone is always the largest,
//     and a smaller archive is likelier to fit once it is alone.
//
// One share is doomed at a time, and every refused reservation waits for
// that drop to end before it decides again, so the last contending share
// whose reservation fits alone is never doomed for room.
func (b *remoteArchiveTransferBudget) refusalVictimLocked(s *remoteArchiveTransferBudget, size int64) *remoteArchiveTransferBudget {
	charges := make(map[*remoteArchiveTransferBudget]int64, len(b.contenders)+1)
	var held int64
	for share := range b.contenders {
		share.mu.Lock()
		charges[share] = share.charged
		share.mu.Unlock()
		if share != s {
			held += charges[share]
		}
	}
	if size > b.remaining+held {
		return s
	}
	for share := range b.contenders {
		if share == s {
			continue
		}
		if share.waitingFor == 0 && charges[share] > 0 || share.waitingFor > 0 && share.waitingFor <= b.remaining {
			return nil
		}
	}
	victim := s
	s.mu.Lock()
	largest := s.charged + size
	s.mu.Unlock()
	for share := range b.contenders {
		if share == s || share.waitingFor == 0 {
			continue
		}
		if total := charges[share] + share.waitingFor; total > largest {
			victim, largest = share, total
		}
	}
	return victim
}

// reserveOptional takes size from an optional-evidence allowance before its
// artifact streams and returns a per-artifact budget that still charges each
// chunk to the reservation's disk lease. Reserving the declared size up
// front means concurrent sources never strand each other's allowance part
// way; the caller releases it when the artifact is not kept.
func (b *remoteArchiveTransferBudget) reserveOptional(size int64) (*remoteArchiveTransferBudget, error) {
	if b == nil {
		return nil, nil
	}
	if err := b.reserve(size); err != nil {
		return nil, err
	}
	return &remoteArchiveTransferBudget{remaining: size, lease: b.lease}, nil
}

// release hands size back up the chain. Room that appears at the allowance
// wakes reservations waiting for it.
func (b *remoteArchiveTransferBudget) release(size int64) {
	if b == nil || size <= 0 {
		return
	}
	if b.parent != nil {
		b.mu.Lock()
		size = min(size, b.charged)
		b.charged -= size
		b.mu.Unlock()
		b.parent.release(size)
		return
	}
	b.mu.Lock()
	b.remaining += size
	b.notifyLocked()
	b.mu.Unlock()
}

type remoteArchiveFetchResult struct {
	index   int
	bundle  remoteArchiveBundle
	missing bool
	err     error
}

func (b *distributedExecutionBackend) fetchRemoteArchiveBundlesContext(ctx context.Context, tr *TestRunner, test *ManagedTest, requireAll bool) ([]remoteArchiveBundle, error) {
	bundles, _, err := b.fetchRemoteArchiveBundlesWithCoverage(ctx, tr, test, requireAll)
	return bundles, err
}

func (b *distributedExecutionBackend) fetchRemoteArchiveBundlesWithCoverage(ctx context.Context, tr *TestRunner, test *ManagedTest, requireAll bool) ([]remoteArchiveBundle, *RunArchiveSourceCoverage, error) {
	return b.fetchRemoteArchiveBundlesWithCache(ctx, tr, test, requireAll, nil)
}

// replacedArchiveSourcesLocked names the generators this run fenced and
// replaced: an evacuation committed their share to other generators and kept
// them only as archive sources. Their archives hold evidence from before the
// loss, which is merged when it can be collected; one that cannot is recorded
// as a source that was not collected and never fails the run. A generator that
// still holds an assignment is not replaced. "evacuating" is not enough either:
// it is set before the source is fenced, and an evacuation that does not
// commit leaves the source in the run. The caller holds tr.mu (read).
func replacedArchiveSourcesLocked(test *ManagedTest) map[string]bool {
	replaced := make(map[string]bool)
	for target := range test.remoteArchiveClientsByTarget {
		if target = strings.TrimSpace(target); target != "" {
			replaced[target] = true
		}
	}
	for target, state := range test.remoteTargetStates {
		if target = strings.TrimSpace(target); target != "" && (state == remoteTargetStateEvacuated || state == remoteTargetStateArchiveUnreachable) {
			replaced[target] = true
		}
	}
	// After a controller failover the two records above come from the
	// continuity checkpoint's archive targets (an undialable one is marked
	// remoteTargetStateArchiveUnreachable). A target the checkpoint never
	// listed, because the leader died before writing it, is still known from
	// the telemetry ledger's record of the evacuation, restored from the
	// telemetry checkpoint. Only an evacuation's retirement counts: a source
	// retired by its own terminal publication, or by completing before an
	// adoption, was never replaced, even where a failed adoption left it with
	// neither a client nor its shards.
	for _, target := range telemetryEvacuatedSources(test.telemetrySources) {
		if target = strings.TrimSpace(target); target != "" {
			replaced[target] = true
		}
	}
	for target := range test.remoteClientsByTarget {
		delete(replaced, strings.TrimSpace(target))
	}
	// remoteTarget is not consulted: it keeps naming the run's first target
	// after that target is evacuated.
	for _, shard := range test.GeneratorShards {
		delete(replaced, strings.TrimSpace(shard.Target))
	}
	return replaced
}

// telemetryEvacuatedSources lists the sources the ledger records as retired
// by an evacuation. It never creates the ledger, so it is safe under a read
// lock.
func telemetryEvacuatedSources(ledger *telemetrySourceLedger) []string {
	if ledger == nil {
		return nil
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	var evacuated []string
	for source, requirement := range ledger.requirements {
		if requirement != nil && requirement.evacuated {
			evacuated = append(evacuated, source)
		}
	}
	return evacuated
}

// replacedSourcesNotCollected counts the coverage sources that were not
// collected. Under required collection only replaced generators can be
// missing, because any other missing source fails the collection.
func replacedSourcesNotCollected(coverage *RunArchiveSourceCoverage) int {
	if coverage == nil {
		return 0
	}
	missing := 0
	for _, source := range coverage.Sources {
		if !source.Collected {
			missing++
		}
	}
	return missing
}

func (b *distributedExecutionBackend) fetchRemoteArchiveBundlesWithCache(ctx context.Context, tr *TestRunner, test *ManagedTest, requireAll bool, cache *collectionSourceCache) ([]remoteArchiveBundle, *RunArchiveSourceCoverage, error) {
	if test == nil {
		return nil, nil, fmt.Errorf("test is required")
	}
	if err := validateArchiveRunID(test.ID); err != nil {
		return nil, nil, err
	}
	var (
		clientsByTarget map[string]generatorClient
		archivedClients map[string]generatorClient
		singleClient    generatorClient
		remoteTarget    string
		shards          []GeneratorShardSummary
		generatorIDs    map[string]string
		replaced        map[string]bool
	)
	if tr != nil {
		tr.mu.RLock()
	}
	replaced = replacedArchiveSourcesLocked(test)
	clientsByTarget = cloneClientMap(test.remoteClientsByTarget)
	archivedClients = cloneClientMap(test.remoteArchiveClientsByTarget)
	singleClient = test.remoteClient
	remoteTarget = test.remoteTarget
	shards = append([]GeneratorShardSummary(nil), test.GeneratorShards...)
	generatorIDs = make(map[string]string, len(test.remoteMetricsBatchesByTarget))
	for target, batch := range test.remoteMetricsBatchesByTarget {
		if id := strings.TrimSpace(batch.GeneratorID); id != "" {
			generatorIDs[target] = id
		}
	}
	if tr != nil {
		tr.mu.RUnlock()
	}
	// Snapshot active and retired-archive transports in one critical section.
	// Otherwise a concurrent evacuation could move a source between the two maps
	// between reads and make the final evidence merge omit it.
	clients, snapshotErr := b.clientsFromSnapshot(clientsByTarget, singleClient, remoteTarget)
	if clients == nil {
		clients = make(map[string]generatorClient, len(archivedClients))
	}
	for target, client := range archivedClients {
		if clients[target] == nil {
			clients[target] = client
		}
	}
	if target := strings.TrimSpace(remoteTarget); target != "" {
		if _, exists := clients[target]; !exists {
			clients[target] = nil
		}
	}
	// A known assignment whose transport disappeared must remain an expected
	// source. Do not mistake the surviving client map for the whole run.
	for _, shard := range shards {
		if target := strings.TrimSpace(shard.Target); target != "" {
			if _, exists := clients[target]; !exists {
				clients[target] = nil
			}
		}
	}
	var sourceIdentities map[string]string
	if tr != nil {
		intent, err := tr.runArchiveCollectionIntent(test)
		if err != nil {
			return nil, nil, err
		}
		if intent != nil {
			sourceIdentities = intent.Sources
			for target := range sourceIdentities {
				if _, exists := clients[target]; !exists {
					clients[target] = nil
				}
			}
			for target := range clients {
				if sourceIdentities[target] == "" {
					return nil, nil, fmt.Errorf("archive target %s has no durable source identity", target)
				}
			}
		}
	}
	if snapshotErr != nil && len(clients) == 0 {
		return nil, nil, snapshotErr
	}
	if len(clients) > remoteArchiveMaxTargets {
		return nil, nil, fmt.Errorf("remote archive target count %d exceeds limit %d", len(clients), remoteArchiveMaxTargets)
	}
	limit := remoteArchiveTotalMaxBytes
	if cache != nil {
		limit = cache.intent.CacheLimitBytes
	}
	lease, err := reserveArchiveTransferWithWait(ctx, limit)
	if err != nil {
		return nil, nil, err
	}
	transferStageRoot := lease.path
	keepStaging := false
	defer func() {
		if !keepStaging {
			_ = lease.close()
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	targets := orderedGeneratorTargets(clients, b.configuredTargets())
	if cache != nil {
		cache.setReplaced(replaced)
	}
	results := make(chan remoteArchiveFetchResult, len(targets))
	semaphore := make(chan struct{}, remoteArchiveFetchConcurrency)
	budget := &remoteArchiveTransferBudget{remaining: limit, lease: lease}
	harBudget := newRemoteHARBudget()
	// Optional evidence has its own byte allowance on the same reservation,
	// so it shares the free-space floor but never the required artifacts'
	// limit.
	harTransfer := &remoteArchiveTransferBudget{remaining: maxRunArchiveHARRunBytes, lease: lease}
	// One run-wide allowance for every source's interactions, so the merged
	// sidecar stays within what its reader accepts.
	interactionsTransfer := &remoteArchiveTransferBudget{remaining: maxRunArchiveInteractionsBytes, lease: lease}
	deviceBudget := newRemoteDeviceBudget()
	deviceTransfer := &remoteArchiveTransferBudget{remaining: protocol.MaxDeviceEvidenceRunBytes, lease: lease}
	deviceSessionsTransfer := &remoteArchiveTransferBudget{remaining: maxRunDeviceSessionsTransferBytes, lease: lease}
	deviceSessionSlots := newRemoteDeviceSessionSlots()
	if remoteDeviceSessionSlotsTestHook != nil {
		remoteDeviceSessionSlotsTestHook(deviceSessionSlots)
	}
	// Required sources claim the session slots in target order, whatever
	// order their sessions are read in, so which sessions an archive near
	// the limit lists is the same on every attempt: a source's turn ends
	// (slotTurns[index] closes) once it claimed, or once it has nothing to
	// claim. Replaced sources claim after every required one, one at a time
	// (optionalSlot), in the order they reach that step.
	slotTurns := make([]chan struct{}, len(targets))
	for index := range slotTurns {
		slotTurns[index] = make(chan struct{})
	}
	var workers sync.WaitGroup
	// A replaced source is fetched only once every required source is done,
	// so its bytes can never take the shared transfer allowance that a
	// required source needs, whatever order the fetches would finish in.
	var requiredFetches sync.WaitGroup
	for _, target := range targets {
		if !replaced[strings.TrimSpace(target)] {
			requiredFetches.Add(1)
		}
	}
	requiredDone := make(chan struct{})
	optionalSlot := make(chan struct{}, 1)
	// replacedDeadline is written before requiredDone is closed and read only
	// after it: the replaced phase may use at most half of what the attempt
	// has left once the required sources are done, so the merge and the
	// archive's publication keep the other half.
	var replacedDeadline time.Time
	go func() {
		requiredFetches.Wait()
		if deadline, ok := ctx.Deadline(); ok {
			replacedDeadline = time.Now().Add(time.Until(deadline) / 2)
		}
		close(requiredDone)
	}()
	for index, target := range targets {
		workers.Add(1)
		go func(index int, target string) {
			defer workers.Done()
			var slotTurnOnce sync.Once
			endSlotTurn := func() { slotTurnOnce.Do(func() { close(slotTurns[index]) }) }
			defer endSlotTurn()
			isReplaced := replaced[strings.TrimSpace(target)]
			send := func(result remoteArchiveFetchResult) { results <- result }
			fetchCtx := ctx
			if isReplaced {
				// A replaced source is still collected when a required source of
				// this attempt failed: its cached evidence then serves the next
				// attempt, and the cache evicts it whenever a required source
				// needs the room.
				select {
				case <-requiredDone:
				case <-ctx.Done():
					send(remoteArchiveFetchResult{index: index, err: ctx.Err()})
					return
				}
				if !replacedDeadline.IsZero() {
					var cancelReplaced context.CancelFunc
					fetchCtx, cancelReplaced = context.WithDeadline(ctx, replacedDeadline)
					defer cancelReplaced()
				}
			} else {
				defer requiredFetches.Done()
			}
			// A replaced source charges per-source shares of every allowance,
			// required and optional, so dropping it hands all of them back.
			sourceBudget, sourceHARs, sourceHARTransfer, sourceInteractions := budget, harBudget, harTransfer, interactionsTransfer
			sourceDevice, sourceDeviceTransfer, sourceDeviceSessions, sourceDeviceSlots := deviceBudget, deviceTransfer, deviceSessionsTransfer, deviceSessionSlots
			if isReplaced {
				sourceBudget = budget.replacedSourceShare(fetchCtx)
				// Whatever ends this fetch, a refusal that doomed the share
				// stops holding up its siblings' reservations.
				defer sourceBudget.settle()
				sourceHARs = harBudget.share()
				sourceHARTransfer = harTransfer.sourceShare()
				sourceInteractions = interactionsTransfer.sourceShare()
				sourceDevice = deviceBudget.share()
				sourceDeviceTransfer = deviceTransfer.sourceShare()
				sourceDeviceSessions = deviceSessionsTransfer.sourceShare()
				sourceDeviceSlots = deviceSessionSlots.share()
			}
			// dropReplaced decides a replaced source's failure while the
			// collection itself goes on. The run fenced this generator and
			// moved its share to a replacement, so its archive is evidence from
			// before the loss, not a condition of the outcome: whether its
			// fetch, its cache entry or its time ran out, it is recorded as a
			// source that was not collected. Its staged files (HARs and
			// interactions included) are never merged; once they are removed
			// their bytes, and its HAR count, go back to the other sources.
			dropReplaced := func(stage string, cause error) bool {
				if !isReplaced || ctx.Err() != nil {
					return false
				}
				slog.Warn("archive of a replaced generator was not collected", "test_id", test.ID, "target", target, "stage", stage, "error", cause)
				if removeErr := lease.removeStagedSource(filepath.Join(transferStageRoot, fmt.Sprintf("target-%03d", index))); removeErr == nil {
					sourceBudget.refund()
					sourceHARs.refund()
					sourceHARTransfer.refund()
					sourceInteractions.refund()
					sourceDevice.refund()
					sourceDeviceTransfer.refund()
					sourceDeviceSessions.refund()
					sourceDeviceSlots.refund()
				} else {
					slog.Warn("partial archive of a replaced generator stays charged until collection ends", "test_id", test.ID, "target", target, "error", removeErr)
				}
				// Only now may a sibling refused while this source was
				// dropping try its reservation again.
				sourceBudget.settle()
				return true
			}
			// holdsSlot is touched only by this goroutine (the fetch calls
			// beforeTransfer synchronously).
			holdsSlot := false
			acquireTransferSlot := func(waitCtx context.Context) error {
				select {
				case semaphore <- struct{}{}:
					holdsSlot = true
					return nil
				case <-waitCtx.Done():
					return waitCtx.Err()
				}
			}
			releaseTransferSlot := func() {
				if holdsSlot {
					holdsSlot = false
					<-semaphore
				}
			}
			defer releaseTransferSlot()
			// awaitSlotTurn waits until every earlier required source has
			// claimed its session slots (or has none to claim). It holds no
			// transfer slot while it waits, so an earlier source that still
			// needs one is never kept from finishing; it takes one again
			// before the source's files are fetched.
			awaitSlotTurn := func() error {
				for earlier := 0; earlier < index; earlier++ {
					if replaced[strings.TrimSpace(targets[earlier])] {
						continue
					}
					select {
					case <-slotTurns[earlier]:
						continue
					default:
					}
					releaseTransferSlot()
					select {
					case <-slotTurns[earlier]:
					case <-fetchCtx.Done():
						return fetchCtx.Err()
					}
				}
				if holdsSlot {
					return nil
				}
				return acquireTransferSlot(fetchCtx)
			}
			// A required source holds its transfer slot from its manifest on.
			// A replaced source asks for its manifest without one and takes a
			// slot only for its archive transfer (beforeTransfer), so replaced
			// sources whose manifests stall, however many, never keep a
			// reachable one from being asked. Only while it holds the slot do
			// its siblings that are refused room wait for it (enterTransfer).
			var beforeTransfer func(context.Context) error
			if isReplaced {
				beforeTransfer = func(waitCtx context.Context) error {
					if err := acquireTransferSlot(waitCtx); err != nil {
						return fmt.Errorf("wait for a transfer slot: %w", err)
					}
					sourceBudget.enterTransfer()
					return nil
				}
			} else if err := acquireTransferSlot(fetchCtx); err != nil {
				send(remoteArchiveFetchResult{index: index, err: err})
				return
			}
			var client archiveArtifactClient = clients[target]
			var cached *cachedArchiveSource
			var err error
			if cache != nil {
				cached, err = cache.load(fetchCtx, target)
				if err != nil {
					if dropReplaced("collection cache load", err) {
						send(remoteArchiveFetchResult{index: index, missing: true})
						return
					}
					send(remoteArchiveFetchResult{index: index, err: err})
					return
				}
				if cached != nil {
					defer cached.close()
					client = cached
				}
			}
			bundle, missing, err := b.fetchRemoteArchiveBundleTargetBeforeTransfer(fetchCtx, client, test.ID, target, sourceIdentities[target], index, transferStageRoot, requireAll && !isReplaced, sourceBudget, beforeTransfer)
			if err != nil && dropReplaced("fetch", err) {
				bundle, missing, err = remoteArchiveBundle{}, true, nil
			}
			if isReplaced {
				// The archive transfer is over, and its failure decided: the
				// source gives its slot back, and its siblings refused room
				// stop waiting for it.
				releaseTransferSlot()
				sourceBudget.settle()
			}
			if isReplaced && err == nil && !missing {
				// Replaced sources fetch their manifests concurrently, and
				// their archives through the transfer slots, but reserve their
				// optional evidence and decide their cache save one at a
				// time: a source dropped at its save hands its HAR and
				// interaction allowances back before the next one reserves,
				// so no sibling's HAR is refused for an allowance the archive
				// does not use. A source gave its transfer slot back when its
				// archive transfer ended, before it waits for this step, so
				// sources waiting here, or a source holding it, never keep
				// another replaced source's manifest or archive from being
				// asked; and no source waits for a transfer slot while it
				// holds this step, so neither wait can block the other. The
				// holder keeps the step through
				// its optional fetches (each bounded by its own timeout, and
				// after one live fetch stalls past its timeout the source is
				// asked for no more live evidence) and its cache save (which
				// may wait for the cache's capacity lock); the replaced
				// phase's deadline bounds all of it.
				select {
				case optionalSlot <- struct{}{}:
					defer func() { <-optionalSlot }()
				case <-fetchCtx.Done():
					if dropReplaced("waiting for the optional-evidence slot", fetchCtx.Err()) {
						bundle, missing = remoteArchiveBundle{}, true
					} else {
						err = fetchCtx.Err()
					}
				}
			}
			// Optional evidence uses cached optional files when present and
			// falls back to the live generator when reachable; a source that
			// stalls one live fetch is not asked for more.
			live := &optionalEvidenceSource{
				client: clients[target],
				cached: cached,
			}
			hasDeviceEvidence := err == nil && !missing && (len(bundle.manifest.DeviceArtifacts) > 0 || bundle.manifest.DeviceEvidenceArtifact != nil || bundle.manifest.DeviceEvidenceSessionCount > 0)
			if !hasDeviceEvidence {
				endSlotTurn()
			}
			if err == nil && !missing && len(bundle.manifest.BrowserHARArtifacts) > 0 {
				bundle.hars, bundle.harOmitted = fetchRemoteHARArtifacts(fetchCtx, live, test.ID, sourceIdentities[target], filepath.Join(transferStageRoot, fmt.Sprintf("target-%03d", index)), bundle.manifest.BrowserHARArtifacts, sourceHARs, sourceHARTransfer)
			}
			if hasDeviceEvidence {
				bundle.deviceSource = sourceIdentities[target]
				stage := filepath.Join(transferStageRoot, fmt.Sprintf("target-%03d", index))
				// The sessions first, on their own allowance: pixels never
				// crowd them out.
				bundle.deviceSessions, bundle.deviceSessionsUnavailable = fetchRemoteDeviceSessions(fetchCtx, live, test.ID, sourceIdentities[target], stage, bundle.manifest.DeviceEvidenceArtifact, bundle.manifest.DeviceEvidenceSessionCount, sourceDeviceSessions)
				if bundle.deviceSessionsUnavailable {
					// Files without their sessions could not be listed:
					// they are not fetched, and counted.
					endSlotTurn()
					bundle.deviceOmitted, bundle.deviceOmittedNames = sessionsUnavailableOmissions(bundle.manifest.DeviceArtifacts)
				} else if turnErr := func() error {
					if isReplaced {
						return nil
					}
					return awaitSlotTurn()
				}(); turnErr != nil {
					// The attempt ended while an earlier source was still
					// reading its sessions.
					err = turnErr
				} else {
					// The sessions take the merged archive's session slots
					// (required sources in target order); the files of one
					// that got none could not be listed, so they are not
					// fetched.
					bundle.deviceUnlisted = unlistedDeviceSessions(bundle.deviceSessions, sourceDeviceSlots)
					endSlotTurn()
					bundle.deviceArtifacts, bundle.deviceOmitted, bundle.deviceOmittedNames = fetchRemoteDeviceArtifacts(fetchCtx, live, test.ID, sourceIdentities[target], stage, bundle.manifest.DeviceArtifacts, bundle.deviceUnlisted, sourceDevice, sourceDeviceTransfer)
				}
			}
			if err == nil && !missing && bundle.manifest.BrowserInteractionsArtifact != nil {
				bundle.interactions, bundle.interactionsUnavailable = fetchRemoteInteractions(fetchCtx, live, test.ID, sourceIdentities[target], filepath.Join(transferStageRoot, fmt.Sprintf("target-%03d", index)), bundle.manifest.BrowserInteractionsArtifact, bundle.manifest.BrowserInteractionRecordCount, sourceInteractions)
			}
			if cache != nil && cached == nil && err == nil && !missing {
				// A replaced source that cannot be cached is dropped rather than
				// merged uncached: the cache is the durable record of what this
				// collection holds, so every attempt's archive stays the one a
				// later attempt can rebuild.
				if err = cache.save(fetchCtx, bundle); err != nil && dropReplaced("collection cache save", err) {
					bundle, missing, err = remoteArchiveBundle{}, true, nil
				}
			}
			if provider, ok := clients[target].(browserClockBracketProvider); ok {
				test.recordBrowserClockBrackets(provider.BrowserClockBrackets(test.ID))
			}
			send(remoteArchiveFetchResult{index: index, bundle: bundle, missing: missing, err: err})
		}(index, target)
	}
	go func() {
		workers.Wait()
		close(results)
	}()
	ordered := make([]remoteArchiveFetchResult, len(targets))
	var firstErr error
	for result := range results {
		ordered[result.index] = result
		if result.err != nil && firstErr == nil {
			firstErr = result.err
			if cache == nil {
				cancel()
			}
		}
	}
	if firstErr != nil {
		return nil, nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	bundles := make([]remoteArchiveBundle, 0, len(targets))
	missingTargets := make([]string, 0)
	coverage := &RunArchiveSourceCoverage{Mode: "best_effort", Sources: make([]RunArchiveSource, 0, len(targets))}
	if requireAll {
		coverage.Mode = "required"
	}
	groupsByTarget := make(map[string][]string, len(shards))
	for _, shard := range shards {
		target, group := strings.TrimSpace(shard.Target), strings.TrimSpace(shard.Group)
		if target != "" && group != "" && !slices.Contains(groupsByTarget[target], group) {
			groupsByTarget[target] = append(groupsByTarget[target], group)
		}
	}
	for index, result := range ordered {
		target := targets[index]
		coverage.Sources = append(coverage.Sources, RunArchiveSource{
			Target: target, Collected: !result.missing, GeneratorID: generatorIDs[target],
			Region: strings.TrimSpace(b.regionForTarget(target)), Groups: groupsByTarget[target],
		})
		if result.missing {
			// A replaced source's missing archive is reported by coverage
			// only; every other source stays required.
			if !replaced[strings.TrimSpace(target)] {
				missingTargets = append(missingTargets, target)
			}
			continue
		}
		result.bundle.transferLease = lease
		bundles = append(bundles, result.bundle)
	}
	if len(bundles) == 0 {
		if requireAll {
			if len(missingTargets) > 0 {
				return nil, nil, fmt.Errorf("archive not available from targets: %s", strings.Join(missingTargets, ", "))
			}
			return nil, nil, fmt.Errorf("no remote archive bundles were available")
		}
		return nil, coverage, nil
	}
	if requireAll && len(missingTargets) > 0 {
		return nil, nil, fmt.Errorf("archive not available from targets: %s", strings.Join(missingTargets, ", "))
	}
	keepStaging = true
	return bundles, coverage, nil
}

func (b *distributedExecutionBackend) fetchRemoteArchiveBundleTarget(ctx context.Context, client archiveArtifactClient, testID, target string, index int, transferStageRoot string, requireAll bool, budget *remoteArchiveTransferBudget) (remoteArchiveBundle, bool, error) {
	return b.fetchRemoteArchiveBundleTargetForSource(ctx, client, testID, target, "", index, transferStageRoot, requireAll, budget)
}
func (b *distributedExecutionBackend) fetchRemoteArchiveBundleTargetForSource(ctx context.Context, client archiveArtifactClient, testID, target, sourceIdentity string, index int, transferStageRoot string, requireAll bool, budget *remoteArchiveTransferBudget) (remoteArchiveBundle, bool, error) {
	return b.fetchRemoteArchiveBundleTargetBeforeTransfer(ctx, client, testID, target, sourceIdentity, index, transferStageRoot, requireAll, budget, nil)
}

// fetchRemoteArchiveBundleTargetBeforeTransfer fetches one source's archive;
// beforeTransfer, when set, runs once its manifest was validated and before
// its archive files are fetched (a replaced source takes its transfer slot
// there), and its error ends the fetch.
func (b *distributedExecutionBackend) fetchRemoteArchiveBundleTargetBeforeTransfer(ctx context.Context, client archiveArtifactClient, testID, target, sourceIdentity string, index int, transferStageRoot string, requireAll bool, budget *remoteArchiveTransferBudget, beforeTransfer func(context.Context) error) (remoteArchiveBundle, bool, error) {
	if err := ctx.Err(); err != nil {
		return remoteArchiveBundle{}, false, err
	}
	if client == nil {
		return remoteArchiveBundle{}, true, nil
	}
	targetDir, err := ensureArchiveRelativeDirectory(transferStageRoot, fmt.Sprintf("target-%03d", index), 0o700)
	if err != nil {
		return remoteArchiveBundle{}, false, err
	}
	// Waiting for a stopping generator to finish its archive has its own
	// deadline, so a long drain cannot use up the time to transfer the archive.
	waitCtx, cancelWait := context.WithTimeout(ctx, remoteArchiveTargetTimeout(b.timeout))
	var manifestBuffer bytes.Buffer
	err = awaitRemoteArchiveFinalized(waitCtx, func() error {
		manifestBuffer.Reset()
		// One ask for the small manifest has its own bound: a generator that
		// is gone behind a partition that drops packets must not hold the
		// run's completion for the whole transfer timeout.
		callCtx, cancelCall := context.WithTimeout(waitCtx, remoteArchiveManifestCallTimeout(b.timeout))
		defer cancelCall()
		_, err := copyRemoteArchiveArtifactWithBudget(callCtx, client, generatorrpc.ArchiveArtifactRequest{TestID: testID, Name: runArchiveManifestFileName, SourceIdentity: sourceIdentity}, &manifestBuffer, remoteArchiveManifestMaxBytes, budget)
		return err
	})
	cancelWait()
	if generatorrpc.IsArchiveFinalizing(err) {
		slog.Warn("generator was still writing its archive when collection stopped waiting", "test_id", testID, "target", target)
	}
	targetCtx, cancel := context.WithTimeout(ctx, remoteArchiveTargetTimeout(b.timeout))
	defer cancel()
	if err != nil {
		code := grpcStatus.Code(err)
		if code == grpcCodes.NotFound || code == grpcCodes.Unimplemented || (!requireAll && (code == grpcCodes.Canceled || code == grpcCodes.Unavailable)) {
			return remoteArchiveBundle{}, true, nil
		}
		return remoteArchiveBundle{}, false, fmt.Errorf("fetch archive manifest from %s: %w", target, err)
	}
	var manifest RunArchiveManifest
	if err := json.Unmarshal(manifestBuffer.Bytes(), &manifest); err != nil {
		return remoteArchiveBundle{}, false, fmt.Errorf("decode archive manifest from %s: %w", target, err)
	}
	if strings.TrimSpace(manifest.TestID) != strings.TrimSpace(testID) {
		return remoteArchiveBundle{}, false, fmt.Errorf("validate archive manifest from %s: test_id %q does not match requested test %q", target, manifest.TestID, testID)
	}
	if sourceIdentity != "" {
		var sourceProof struct {
			SourceIdentity string `json:"source_identity"`
		}
		if err := json.Unmarshal(manifestBuffer.Bytes(), &sourceProof); err != nil || sourceProof.SourceIdentity != sourceIdentity {
			return remoteArchiveBundle{}, false, fmt.Errorf("archive source from %s does not match the durable assignment identity", target)
		}
	}
	transactionsName, err := requiredArchiveArtifactName("transactions_file", manifest.TransactionsFile)
	if err != nil {
		return remoteArchiveBundle{}, false, fmt.Errorf("validate archive manifest from %s: %w", target, err)
	}
	resourcesName, err := requiredArchiveArtifactName("resource_samples_file", manifest.ResourceSamplesFile)
	if err != nil {
		return remoteArchiveBundle{}, false, fmt.Errorf("validate archive manifest from %s: %w", target, err)
	}
	summariesName, err := requiredArchiveArtifactName("interval_summaries_file", manifest.IntervalSummariesFile)
	if err != nil {
		return remoteArchiveBundle{}, false, fmt.Errorf("validate archive manifest from %s: %w", target, err)
	}
	if err := validateBrowserDocumentManifest(&manifest, true); err != nil {
		return remoteArchiveBundle{}, false, fmt.Errorf("validate browser document manifest from %s: %w", target, err)
	}
	paths := []string{filepath.Join(targetDir, "transactions.jsonl"), filepath.Join(targetDir, "resources.jsonl"), filepath.Join(targetDir, "interval_summaries.jsonl")}
	names := []string{transactionsName, resourcesName, summariesName}
	labels := []string{"transaction", "resource", "interval summaries"}
	documentsPath := ""
	receiptsPath := ""
	if manifest.BrowserReceiptsFile != "" {
		receiptsPath = filepath.Join(targetDir, browserReceiptsFileName)
		paths = append(paths, receiptsPath)
		names = append(names, manifest.BrowserReceiptsFile)
		labels = append(labels, "browser receipts")
	}
	if manifest.BrowserDocumentsFile != "" {
		documentsPath = filepath.Join(targetDir, browserDocumentsFileName)
		paths = append(paths, documentsPath)
		names = append(names, manifest.BrowserDocumentsFile)
		labels = append(labels, "browser documents")
	}
	if beforeTransfer != nil {
		if err := beforeTransfer(targetCtx); err != nil {
			return remoteArchiveBundle{}, false, fmt.Errorf("fetch archive from %s: %w", target, err)
		}
	}
	for i := range paths {
		if _, err := fetchRemoteArchiveArtifactFileForSource(targetCtx, client, testID, names[i], sourceIdentity, paths[i], remoteArchiveArtifactMaxBytes, budget); err != nil {
			return remoteArchiveBundle{}, false, fmt.Errorf("fetch %s archive from %s: %w", labels[i], target, err)
		}
	}
	if documentsPath != "" {
		if err := forEachBrowserDocumentArtifact(targetCtx, targetDir, browserDocumentsFileName, manifest.BrowserDocumentsSHA256, manifest.BrowserDocumentRecordCount, func(*protocol.BrowserDocumentEvidence) error { return nil }); err != nil {
			return remoteArchiveBundle{}, false, fmt.Errorf("validate browser documents from %s: %w", target, err)
		}
	}
	if receiptsPath != "" {
		if err := forEachBrowserReceiptArtifact(targetCtx, targetDir, browserReceiptsFileName, manifest.BrowserReceiptsSHA256, manifest.BrowserReceiptRecordCount, func(*protocol.BrowserDocumentReceiptEvidence) error { return nil }); err != nil {
			return remoteArchiveBundle{}, false, err
		}
	}
	return remoteArchiveBundle{browserReceiptsPath: receiptsPath, target: target, region: strings.TrimSpace(b.regionForTarget(target)), manifest: manifest, manifestData: append([]byte(nil), manifestBuffer.Bytes()...), browserDocumentsPath: documentsPath, transactionsPath: paths[0], resourcesPath: paths[1], summariesPath: paths[2], transferStageRoot: transferStageRoot}, false, nil
}

// remoteArchiveFinalizingPoll is the first and longest wait between asks to a
// generator that is still writing its archive.
var remoteArchiveFinalizingPoll = [2]time.Duration{250 * time.Millisecond, 2 * time.Second}

// awaitRemoteArchiveFinalized repeats fetch while the generator says the
// archive is still being written, until it answers otherwise or ctx ends. A run
// that fails while a surviving generator is still stopping is then collected
// once that generator has written its archive, instead of counting it missing.
func awaitRemoteArchiveFinalized(ctx context.Context, fetch func() error) error {
	delay := remoteArchiveFinalizingPoll[0]
	for {
		err := fetch()
		if err == nil || !generatorrpc.IsArchiveFinalizing(err) {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
		delay = min(delay*2, remoteArchiveFinalizingPoll[1])
	}
}

// remoteArchiveManifestCallTimeout bounds one manifest request: three
// generator RPC timeouts, at least 10 s.
func remoteArchiveManifestCallTimeout(base time.Duration) time.Duration {
	if base <= 0 {
		base = 10 * time.Second
	}
	return max(3*base, 10*time.Second)
}

func remoteArchiveTargetTimeout(base time.Duration) time.Duration {
	if base <= 0 {
		base = 10 * time.Second
	}
	timeout := base * 60
	if timeout < 2*time.Minute {
		timeout = 2 * time.Minute
	}
	if timeout > 30*time.Minute {
		timeout = 30 * time.Minute
	}
	return timeout
}

func minArchiveTransferLimit(perArtifact, remainingTotal int64) int64 {
	if remainingTotal <= 0 {
		return 0
	}
	if perArtifact < remainingTotal {
		return perArtifact
	}
	return remainingTotal
}

type boundedArchiveWriter struct {
	destination io.Writer
	remaining   int64
	written     int64
	totalBudget *remoteArchiveTransferBudget
}

func (w *boundedArchiveWriter) Write(content []byte) (int, error) {
	if int64(len(content)) > w.remaining {
		return 0, fmt.Errorf("archive artifact exceeds configured transfer limit")
	}
	if w.totalBudget != nil {
		if err := w.totalBudget.reserve(int64(len(content))); err != nil {
			return 0, err
		}
	}
	n, err := w.destination.Write(content)
	if n < 0 || n > len(content) {
		// An invalid writer count cannot justify refunding reserved capacity.
		w.remaining -= int64(len(content))
		w.written += int64(len(content))
		return 0, fmt.Errorf("archive writer returned invalid byte count")
	}
	if n < len(content) && err == nil {
		err = io.ErrShortWrite
	}
	if w.totalBudget != nil && n < len(content) {
		w.totalBudget.release(int64(len(content) - n))
	}
	w.remaining -= int64(n)
	w.written += int64(n)
	return n, err
}

func copyRemoteArchiveArtifact(ctx context.Context, client archiveArtifactClient, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, maxBytes int64) (int64, error) {
	return copyRemoteArchiveArtifactWithBudget(ctx, client, request, destination, maxBytes, nil)
}

func copyRemoteArchiveArtifactWithBudget(ctx context.Context, client archiveArtifactClient, request generatorrpc.ArchiveArtifactRequest, destination io.Writer, maxBytes int64, totalBudget *remoteArchiveTransferBudget) (int64, error) {
	if maxBytes <= 0 {
		return 0, fmt.Errorf("remote archive total size limit of %d bytes was exceeded", remoteArchiveTotalMaxBytes)
	}
	bounded := &boundedArchiveWriter{destination: destination, remaining: maxBytes, totalBudget: totalBudget}
	if streaming, ok := client.(streamingArchiveGeneratorClient); ok {
		copied, err := streaming.StreamArchiveArtifact(ctx, request, bounded, maxBytes)
		if err != nil {
			// Failed file cleanup is not guaranteed; keep written bytes charged
			// until this operation releases its entire spool reservation.
			return bounded.written, err
		}
		if copied != bounded.written {
			return bounded.written, fmt.Errorf("archive artifact stream reported %d bytes but wrote %d", copied, bounded.written)
		}
		return copied, nil
	}

	// Compatibility path for in-process test adapters and older generator
	// implementations. Production *generatorrpc.Client values use the streaming
	// path above, so realistic artifacts are never buffered controller-side.
	content, err := client.GetArchiveArtifact(ctx, request)
	if err != nil {
		return 0, err
	}
	if int64(len(content)) > maxBytes {
		return 0, fmt.Errorf("archive artifact is %d bytes, limit is %d", len(content), maxBytes)
	}
	n, err := bounded.Write(content)
	return int64(n), err
}

func fetchRemoteArchiveArtifactFile(ctx context.Context, client archiveArtifactClient, testID, name, destinationPath string, maxBytes int64) (copied int64, err error) {
	return fetchRemoteArchiveArtifactFileWithBudget(ctx, client, testID, name, destinationPath, maxBytes, nil)
}

func fetchRemoteArchiveArtifactFileWithBudget(ctx context.Context, client archiveArtifactClient, testID, name, destinationPath string, maxBytes int64, totalBudget *remoteArchiveTransferBudget) (copied int64, err error) {
	return fetchRemoteArchiveArtifactFileForSource(ctx, client, testID, name, "", destinationPath, maxBytes, totalBudget)
}
func fetchRemoteArchiveArtifactFileForSource(ctx context.Context, client archiveArtifactClient, testID, name, sourceIdentity, destinationPath string, maxBytes int64, totalBudget *remoteArchiveTransferBudget) (copied int64, err error) {
	if err := validateArchiveRunID(testID); err != nil {
		return 0, err
	}
	if _, err := normalizeArchiveArtifactName(name); err != nil {
		return 0, err
	}
	file, err := createArchiveArtifactExclusive(filepath.Dir(destinationPath), filepath.Base(destinationPath), 0o600, false)
	if err != nil {
		return 0, err
	}
	keep := false
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
		if !keep {
			_ = removeArchiveTransferFile(totalBudget.transferLease(), destinationPath)
		}
	}()
	var destination io.Writer = file
	if totalBudget != nil && totalBudget.lease != nil {
		destination = archiveTransferFileWriter{ctx: ctx, lease: totalBudget.lease, file: file}
	}
	copied, err = copyRemoteArchiveArtifactWithBudget(ctx, client, generatorrpc.ArchiveArtifactRequest{TestID: testID, Name: name, SourceIdentity: sourceIdentity}, destination, maxBytes, totalBudget)
	if err != nil {
		return copied, err
	}
	if err := file.Sync(); err != nil {
		return copied, err
	}
	keep = true
	return copied, nil
}

func mergeRemoteArchiveManifest(tr *TestRunner, test *ManagedTest, bundles []remoteArchiveBundle, finalStatus, finalError string, completedAt time.Time) RunArchiveManifest {
	var initialProvenance *RunArchiveProvenance
	var continuity *RunContinuityStatus
	if tr != nil {
		tr.mu.RLock()
		if test != nil && test.initialArchiveProvenance != nil {
			initial := maskRunArchiveProvenance(*test.initialArchiveProvenance)
			initialProvenance = &initial
		}
		continuity = archivedRunContinuity(test)
		tr.mu.RUnlock()
	} else if test != nil && test.initialArchiveProvenance != nil {
		initial := maskRunArchiveProvenance(*test.initialArchiveProvenance)
		initialProvenance = &initial
	}
	manifest := RunArchiveManifest{
		SchemaVersion:                archiveSchemaVersion,
		TestID:                       test.ID,
		TestName:                     test.Name,
		CreatedAt:                    test.CreatedAt,
		CompletedAt:                  completedAt,
		Status:                       finalStatus,
		Error:                        finalError,
		Provenance:                   buildRunArchiveProvenance(tr, test),
		InitialProvenance:            initialProvenance,
		controllerInitialProvenance:  initialProvenance,
		TransactionsFile:             "transactions.jsonl",
		TransactionsParquetFile:      "transactions.parquet",
		ResourceSamplesFile:          "resources.jsonl",
		ResourceSamplesParquetFile:   "resources.parquet",
		IntervalSummariesFile:        "interval_summaries.jsonl",
		IntervalSummariesParquetFile: "interval_summaries.parquet",
	}
	manifest.Continuity = continuity
	// The goal and threshold controllers run on the controller, so the stop
	// trigger comes from the controller's run, never from a generator bundle.
	manifest.StopTrigger = tr.autoStopTriggerOf(test)
	manifest.TerminationReason = "unknown"
	switch finalStatus {
	case "ABORTED":
		manifest.TerminationReason = "aborted"
	case "FAILED":
		manifest.TerminationReason = "failed"
	case "COMPLETE":
		if manifest.Provenance.StoppedBySubject != "" {
			manifest.TerminationReason = "operator_stopped"
		} else if finalError != "" {
			manifest.TerminationReason = "stopped_early"
		} else {
			if tr != nil {
				tr.mu.RLock()
			}
			completed := test != nil && test.remoteWorkloadCompleted
			if tr != nil {
				tr.mu.RUnlock()
			}
			if completed {
				manifest.TerminationReason = "workload_completed"
			}

		}
	}
	if test != nil {
		manifest.BrowserDocumentCaptureRequested = groupsRequestBrowserDocumentCapture(test.Groups)
	}
	manifest.SLAEvaluated, manifest.SLABreached, manifest.SLADetails = distributedArchiveSLA(tr, test)
	runGroups := map[string]struct{}{}
	if test != nil {
		if tr != nil {
			tr.mu.RLock()
		}
		devicesOpened := remoteDevicesOpenedLocked(test)
		manifest.UnopenedDeviceGroups, manifest.DeviceWarnings = unopenedDeviceGroups(test.Groups, devicesOpened), deviceRunWarnings(test.Groups, test.TerminationMode, devicesOpened)
		for _, group := range test.Groups {
			runGroups[group.Name] = struct{}{}
		}
		if tr != nil {
			tr.mu.RUnlock()
		}
	}
	for index, bundle := range bundles {
		if index == 0 || bundle.manifest.CreatedAt.Before(manifest.CreatedAt) {
			manifest.CreatedAt = bundle.manifest.CreatedAt
		}
		if test == nil {
			manifest.BrowserDocumentCaptureRequested = manifest.BrowserDocumentCaptureRequested || bundle.manifest.BrowserDocumentCaptureRequested
		}
		manifest.TransactionCount += bundle.manifest.TransactionCount
		manifest.ResourceSampleCount += bundle.manifest.ResourceSampleCount
		manifest.IntervalSummaryCount += bundle.manifest.IntervalSummaryCount
		manifest.BrowserReceiptIncomplete = manifest.BrowserReceiptIncomplete || bundle.manifest.BrowserReceiptIncomplete
		if bundle.manifest.BrowserReceiptsFile != "" {
			manifest.BrowserReceiptsFile = browserReceiptsFileName
			manifest.BrowserReceiptRecordCount += bundle.manifest.BrowserReceiptRecordCount
		}
		if bundle.manifest.BrowserDocumentsFile != "" {
			manifest.BrowserDocumentsFile = browserDocumentsFileName
			manifest.BrowserDocumentsParquetFile = browserDocumentsParquetFileName
			manifest.BrowserDocumentRecordCount += bundle.manifest.BrowserDocumentRecordCount
		}
		mergeRunArchiveMessageDetailCapture(&manifest, bundle.manifest.MessageDetailCapture)
		for _, group := range bundle.manifest.ScriptSourcedRedactionDroppedGroups {
			// A generator can only name a group of this run.
			if _, known := runGroups[group]; known || test == nil {
				manifest.ScriptSourcedRedactionDroppedGroups = sortedUniqueStrings(append(manifest.ScriptSourcedRedactionDroppedGroups, group))
			}
		}
		for _, evidence := range bundle.manifest.HostNetwork {
			// A generator cannot name itself; the controller knows its target.
			evidence.Source = bundle.target
			manifest.HostNetwork = append(manifest.HostNetwork, evidence)
		}
		if manifest.InitialProvenance == nil && bundle.manifest.InitialProvenance != nil {
			initial := maskRunArchiveProvenance(*bundle.manifest.InitialProvenance)
			manifest.InitialProvenance = &initial
		}
	}
	// The policy frozen at run start governs; a mapping approved since does
	// not change how this run is archived.
	policy := manifest.Provenance.BusinessKeys
	if manifest.InitialProvenance != nil {
		policy = manifest.InitialProvenance.BusinessKeys
	}
	if tr != nil && policy != nil {
		keyCtx, cancelKey := context.WithTimeout(context.Background(), 30*time.Second)
		manifest.businessKeys = tr.newBusinessKeyArchiver(keyCtx, manifest.Provenance.ProjectID, policy)
		cancelKey()
	}
	return manifest
}

func mergeRunArchiveMessageDetailCapture(manifest *RunArchiveManifest, incoming *RunArchiveMessageDetailCapture) {
	if manifest == nil || incoming == nil {
		return
	}
	if manifest.MessageDetailCapture == nil {
		manifest.MessageDetailCapture = &RunArchiveMessageDetailCapture{Dropped: make(map[string]int64)}
	}
	destination := manifest.MessageDetailCapture
	destination.RetainedItems += incoming.RetainedItems
	destination.RetainedBytes += incoming.RetainedBytes
	destination.TruncatedItems += incoming.TruncatedItems
	if destination.Dropped == nil {
		destination.Dropped = make(map[string]int64)
	}
	for reason, count := range incoming.Dropped {
		destination.Dropped[reason] += count
	}
}

func distributedArchiveSLA(tr *TestRunner, test *ManagedTest) (bool, bool, []string) {
	if test == nil {
		return false, false, nil
	}
	var goal *GoalStatus
	var evaluated, breached bool
	var details []string
	if tr != nil {
		tr.mu.RLock()
		if current := tr.tests[test.ID]; current == test {
			evaluated = test.ciSLAEvaluated
			breached = test.ciSLABreached
			details = append([]string(nil), test.ciSLADetails...)
			if test.LiveMetrics != nil {
				evaluated = evaluated || ciSLAEvidenceComplete(test.GoalConfig, test.LiveMetrics)
				goal = cloneGoalStatus(test.LiveMetrics.GoalStatus)
			}
		}
		tr.mu.RUnlock()
	} else {
		evaluated = test.ciSLAEvaluated
		breached = test.ciSLABreached
		details = append([]string(nil), test.ciSLADetails...)
		if test.LiveMetrics != nil {
			evaluated = evaluated || ciSLAEvidenceComplete(test.GoalConfig, test.LiveMetrics)
			goal = cloneGoalStatus(test.LiveMetrics.GoalStatus)
		}
	}
	if goal == nil {
		return evaluated, breached, compactNonEmptyStrings(details...)
	}
	currentBreached, currentDetails := ciLiveSLABreach(goal)
	return evaluated, breached || currentBreached, compactNonEmptyStrings(append(details, currentDetails...)...)
}

// remoteArchiveTargetSnapshot is controller-owned interval evidence. Generators
// publish observed rates but do not know the goal controller's time-varying
// target or the controller-derived telemetry-health state, so finalization
// overlays only values actually installed in the controller's published
// live-history row at the corresponding timestamp.
type remoteArchiveTargetSnapshot struct {
	timestamp       time.Time
	targetTPS       float64
	groups          map[string]float64
	telemetry       *TelemetryHealth
	telemetryStatus *TelemetryRunHealth
	// activeRuntimeSeconds is the run's active clock at timestamp (it stops
	// while the run is paused), or 0 when it was not read. It is what marks a
	// merged interval as paused: generators do not know the run's clock.
	activeRuntimeSeconds float64
	// until is set on a snapshot that stands for a span of published rows
	// which have left the live history (remoteArchiveTargetLog): every row
	// from timestamp to until had these targets, and the active clock ran
	// from activeRuntimeSeconds to activeRuntimeUntil over them.
	until              time.Time
	activeRuntimeUntil float64
}

// remoteArchiveTargetLogMaxSpans bounds a run's target log. A span is a
// stretch of rows with one target, so a run with a fixed target has a handful
// and a traffic profile that moves its target every second has one a second:
// the bound holds a day of those. Past it the oldest spans go, as the oldest
// rows of the live history do.
const remoteArchiveTargetLogMaxSpans = 86400

// remoteArchiveTargetLog is the targets of every row a run published, kept
// as spans of consecutive rows with the same targets. The live history holds
// only the latest maxManagedTestHistory rows, so on its own it leaves the
// start of a longer run without targets, and so unjudged, in the archive.
// It lives with the run's history and is read and written under the same
// lock.
type remoteArchiveTargetLog struct {
	spans []remoteArchiveTargetSpan
	// The first row's timestamp and active clock, and the furthest the clock
	// has since been behind the timestamps while the run was running: what a
	// pause is told from (goalPausedIntervals has the reasoning).
	origin      time.Time
	originClock float64
	behind      float64
}

type remoteArchiveTargetSpan struct {
	from, to               time.Time
	targetTPS              float64
	groups                 map[string]float64
	activeFrom, activeTo   float64
	activeKnown, pausedRun bool
}

func remoteArchiveGroupTargets(live *LiveMetrics) map[string]float64 {
	var groups map[string]float64
	for name, group := range live.GroupMetrics {
		if group == nil || group.TargetTPS <= 0 {
			continue
		}
		if groups == nil {
			groups = make(map[string]float64)
		}
		groups[name] = group.TargetTPS
	}
	return groups
}

func sameRemoteArchiveGroupTargets(left, right map[string]float64) bool {
	if len(left) != len(right) {
		return false
	}
	for name, target := range left {
		if other, ok := right[name]; !ok || other != target {
			return false
		}
	}
	return true
}

// remoteArchiveTargetsWanted reports a run whose archive is merged from its
// generators' and so reads the target log. A local run's archive is written
// row by row with its targets, so it keeps none.
func remoteArchiveTargetsWanted(test *ManagedTest) bool {
	switch test.executionBackend.(type) {
	case nil, localExecutionBackend:
		return false
	}
	return true
}

// recordRemoteArchiveTarget notes the targets of a row as it joins the run's
// history. A row extends the last span when it has the same targets, the same
// paused state and follows within a cadence and its clock-skew bound; a later
// row starts a span of its own, so a span never carries a target across rows
// that were not published.
func recordRemoteArchiveTarget(test *ManagedTest, live *LiveMetrics) {
	if test == nil || live == nil || live.Timestamp.IsZero() || !remoteArchiveTargetsWanted(test) {
		return
	}
	at := live.Timestamp.UTC()
	groups := remoteArchiveGroupTargets(live)
	targets := test.archiveTargetLog
	if targets == nil {
		if !(live.TargetTPS > 0) && len(groups) == 0 {
			// A run that has had no target needs no log.
			return
		}
		targets = &remoteArchiveTargetLog{}
		test.archiveTargetLog = targets
	}
	active := live.ActiveRuntimeSeconds
	activeKnown := active > 0
	paused := false
	var last *remoteArchiveTargetSpan
	if len(targets.spans) > 0 {
		last = &targets.spans[len(targets.spans)-1]
		if !at.After(last.to) {
			return
		}
		switch {
		case !activeKnown:
		case !last.activeKnown || active < last.activeTo || targets.origin.IsZero():
			// The first reading of this clock.
			targets.origin, targets.originClock, targets.behind = at, active, 0
		default:
			// The clock is read as a row is published, so a short advance
			// alone is only a row published less late than the one before
			// it. A pause begins once the clock is also more than a second
			// further behind than it has been, and lasts while it stands.
			lag := at.Sub(targets.origin).Seconds() - (active - targets.originClock)
			stood := active-last.activeTo < at.Sub(last.to).Seconds()/2
			paused = stood && (last.pausedRun || lag > targets.behind+1)
			if !stood {
				// A row whose clock stood may be a pause's first second,
				// which is not how far a running run falls behind.
				targets.behind = max(targets.behind, lag)
			}
		}
		if last.targetTPS == live.TargetTPS && last.activeKnown == activeKnown && last.pausedRun == paused &&
			at.Sub(last.to) <= remoteArchiveSummaryCadence+remoteArchiveSummaryMaxClockSkew &&
			sameRemoteArchiveGroupTargets(last.groups, groups) {
			last.to, last.activeTo = at, active
			return
		}
		if sameRemoteArchiveGroupTargets(last.groups, groups) {
			// Spans are read only, so equal targets share one map.
			groups = last.groups
		}
	}
	targets.spans = append(targets.spans, remoteArchiveTargetSpan{
		from: at, to: at, targetTPS: live.TargetTPS, groups: groups,
		activeFrom: active, activeTo: active, activeKnown: activeKnown, pausedRun: paused,
	})
	// Trimmed an eighth at a time, so a full log is not copied for every row.
	if len(targets.spans) > remoteArchiveTargetLogMaxSpans+remoteArchiveTargetLogMaxSpans/8 {
		targets.spans = append([]remoteArchiveTargetSpan(nil), targets.spans[len(targets.spans)-remoteArchiveTargetLogMaxSpans:]...)
	}
}

// spansBefore returns the log's spans as snapshots, cut off before limit (the
// first row the live history still holds, which carries more than a span
// does). A zero limit keeps them all.
func (targets *remoteArchiveTargetLog) spansBefore(limit time.Time) []remoteArchiveTargetSnapshot {
	if targets == nil {
		return nil
	}
	var snapshots []remoteArchiveTargetSnapshot
	for _, span := range targets.spans {
		until := span.to
		if !limit.IsZero() {
			if !span.from.Before(limit) {
				break
			}
			if !until.Before(limit) {
				// Rows are published a cadence apart, so the span's last row
				// before the history's first is at least this far ahead of it.
				until = limit.Add(-remoteArchiveSummaryMaxClockSkew - time.Nanosecond)
				if until.Before(span.from) {
					until = span.from
				}
			}
		}
		snapshot := remoteArchiveTargetSnapshot{
			timestamp: span.from, until: until, targetTPS: span.targetTPS, groups: span.groups,
		}
		if span.activeKnown {
			snapshot.activeRuntimeSeconds, snapshot.activeRuntimeUntil = span.activeFrom, span.activeTo
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots
}

func snapshotRemoteArchiveTargetHistory(tr *TestRunner, test *ManagedTest) []remoteArchiveTargetSnapshot {
	if test == nil {
		return nil
	}
	snapshots := make([]remoteArchiveTargetSnapshot, 0, 16)
	capture := func(live *LiveMetrics) {
		if live == nil || live.Timestamp.IsZero() {
			return
		}
		snapshots = append(snapshots, remoteArchiveTargetSnapshot{
			timestamp:            live.Timestamp.UTC(),
			targetTPS:            live.TargetTPS,
			groups:               remoteArchiveGroupTargets(live),
			telemetry:            archivedTelemetryHealth(live.Telemetry),
			telemetryStatus:      cloneTelemetryRunHealth(live.TelemetryStatus),
			activeRuntimeSeconds: live.ActiveRuntimeSeconds,
		})
	}
	// The history's rows are exact and carry telemetry health; the target log
	// covers the rows that have left it. The log's spans go first so a row of
	// the history wins a shared timestamp below.
	captureAll := func() {
		var oldest time.Time
		for _, live := range test.History {
			if live != nil && !live.Timestamp.IsZero() && (oldest.IsZero() || live.Timestamp.Before(oldest)) {
				oldest = live.Timestamp.UTC()
			}
		}
		if oldest.IsZero() && test.LiveMetrics != nil {
			oldest = test.LiveMetrics.Timestamp.UTC()
		}
		snapshots = append(snapshots, test.archiveTargetLog.spansBefore(oldest)...)
		for _, live := range test.History {
			capture(live)
		}
		if test.LiveMetrics != nil && (len(test.History) == 0 || test.History[len(test.History)-1] != test.LiveMetrics) {
			capture(test.LiveMetrics)
		}
		if test.CumulativePause <= 0 && test.PausedAt == nil {
			// The active clock is archived only to mark paused intervals.
			// In a run that was never paused it says nothing the rows' own
			// timestamps do not, and the controller reads it a little off
			// them, so it is left out.
			for index := range snapshots {
				snapshots[index].activeRuntimeSeconds, snapshots[index].activeRuntimeUntil = 0, 0
			}
		}
	}
	if tr != nil {
		tr.mu.RLock()
		if current := tr.tests[test.ID]; current == test {
			captureAll()
		}
		tr.mu.RUnlock()
	} else {
		captureAll()
	}
	if len(snapshots) == 0 {
		return nil
	}
	sort.SliceStable(snapshots, func(i, j int) bool { return snapshots[i].timestamp.Before(snapshots[j].timestamp) })
	compacted := snapshots[:0]
	for _, snapshot := range snapshots {
		if len(compacted) > 0 && compacted[len(compacted)-1].timestamp.Equal(snapshot.timestamp) {
			compacted[len(compacted)-1] = snapshot
			continue
		}
		compacted = append(compacted, snapshot)
	}
	return compacted
}

// Bind expectations from immutable controller admission claims. A peer that has
// never published progress (including a legacy peer) is still an expected
// processor source; unrelated producer/HTTP peers are not. Copy the bundle view
// so this qualification cannot mutate a caller's transfer bookkeeping.
func remoteArchiveBundlesWithProgressExpectations(manifest *RunArchiveManifest, bundles []remoteArchiveBundle) []remoteArchiveBundle {
	expected := make(map[string]bool)
	add := func(provenance RunArchiveProvenance) {
		for _, shard := range provenance.GeneratorShards {
			claim := shard.RuntimeResourceClaim
			if claim != nil && claim.Requested != nil && claim.Requested.Processors > 0 {
				expected[shard.Target] = true
			}
		}
	}
	if manifest != nil {
		add(manifest.Provenance)
		if manifest.controllerInitialProvenance != nil {
			add(*manifest.controllerInitialProvenance)
		}
	}
	out := append([]remoteArchiveBundle(nil), bundles...)
	for index := range out {
		out[index].processorProgressExpected = expected[out[index].target]
	}
	return out
}

// writeMergedRemoteArchiveFilesWithBudget merges the remote bundles into the
// controller archive under rootDir. test is the run's test and is required: its
// groups' scripts decide which remote authored-request markers survive
// (authoredRequestRetentionForTest) and its message-detail budgets apply. A nil
// test is legal and fails safe: every marker is cleared (full scrub) and no
// controller message-detail budget applies.
func writeMergedRemoteArchiveFilesWithBudget(rootDir string, manifest *RunArchiveManifest, bundles []remoteArchiveBundle, targetHistory []remoteArchiveTargetSnapshot, budget *archiveOutputBudget, test *ManagedTest) error {
	bundles = remoteArchiveBundlesWithProgressExpectations(manifest, bundles)
	transactionsPath, err := archiveArtifactPath(rootDir, manifest.TransactionsFile)
	if err != nil {
		return err
	}
	manifest.authoredRequestGroups = authoredRequestRetentionForTest(test)
	if err := mergeRemoteArchiveTransactions(transactionsPath, manifest, bundles, messageDetailBudgetsForTest(test), budget); err != nil {
		return err
	}

	for _, dataset := range []struct {
		name          string
		kind          string
		path          func(remoteArchiveBundle) string
		expectedCount func(remoteArchiveBundle) int64
		transform     func(remoteArchiveBundle, []byte) ([]byte, error)
	}{
		{
			name: manifest.ResourceSamplesFile, kind: "resource sample",
			path:          func(bundle remoteArchiveBundle) string { return bundle.resourcesPath },
			expectedCount: func(bundle remoteArchiveBundle) int64 { return bundle.manifest.ResourceSampleCount },
			transform:     stampRemoteResourceGenerator,
		},
	} {
		destinationPath, err := archiveArtifactPath(rootDir, dataset.name)
		if err != nil {
			return err
		}
		if err := mergeRemoteArchiveDatasetWith(destinationPath, bundles, dataset.kind, dataset.path, dataset.expectedCount, dataset.transform, budget); err != nil {
			return err
		}
	}
	summariesPath, err := archiveArtifactPath(rootDir, manifest.IntervalSummariesFile)
	if err != nil {
		return err
	}
	count, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(summariesPath, bundles, targetHistory, manifest.SourceCoverage, manifest, budget)
	if err != nil {
		return err
	}
	manifest.IntervalSummaryCount = count
	return mergeRemoteBrowserDocuments(rootDir, manifest, bundles, budget)
}

const (
	controllerMessageDetailDefaultMaxItems      = int64(128)
	controllerMessageDetailDefaultMaxItemBytes  = int64(1 << 20)
	controllerMessageDetailDefaultMaxTotalBytes = int64(16 << 20)
)

type controllerMessageDetailBudget struct {
	maxItems      int64
	maxItemBytes  int64
	maxTotalBytes int64
	adaptive      bool
	usage         engine.MessageDetailUsage
}

func messageDetailBudgetsForTest(test *ManagedTest) map[string]*controllerMessageDetailBudget {
	if test == nil {
		return nil
	}
	budgets := make(map[string]*controllerMessageDetailBudget)
	for _, group := range test.Groups {
		if group.script == nil || group.script.Config.Results.MessageDetail == nil {
			continue
		}
		policy := group.script.Config.Results.MessageDetail
		mode := strings.ToLower(strings.TrimSpace(policy.Mode))
		if mode != "sampled" && mode != "adaptive" {
			continue
		}
		budget := &controllerMessageDetailBudget{
			maxItems:      int64(policy.MaxItems),
			maxItemBytes:  policy.MaxItemBytes,
			maxTotalBytes: policy.MaxTotalBytes,
			adaptive:      mode == "adaptive",
		}
		if budget.maxItems <= 0 {
			budget.maxItems = controllerMessageDetailDefaultMaxItems
		}
		if budget.maxItemBytes <= 0 {
			budget.maxItemBytes = controllerMessageDetailDefaultMaxItemBytes
		}
		if budget.maxTotalBytes <= 0 {
			budget.maxTotalBytes = controllerMessageDetailDefaultMaxTotalBytes
		}
		budgets[strings.TrimSpace(group.Name)] = budget
	}
	return budgets
}

// authoredRequestRetentionForTest maps each group of test to whether its
// staged script leaves config.log.redact_run_evidence off. Groups sharing a
// name retain authored requests only when every such script does.
func authoredRequestRetentionForTest(test *ManagedTest) map[string]bool {
	if test == nil {
		return nil
	}
	out := make(map[string]bool, len(test.Groups))
	for _, group := range test.Groups {
		name := strings.TrimSpace(group.Name)
		retains := group.script != nil && !engine.ScriptRedactsRunEvidence(group.script)
		if previous, ok := out[name]; ok {
			retains = retains && previous
		}
		out[name] = retains
	}
	return out
}

// remoteEventRetainsAuthoredRequest reports whether a remote event of group
// may keep its authored-request marker. An unknown group (or no test) does not.
func remoteEventRetainsAuthoredRequest(groups map[string]bool, group string) bool {
	if retains, ok := groups[strings.TrimSpace(group)]; ok {
		return retains
	}
	if strings.TrimSpace(group) == "" && len(groups) == 1 {
		for _, retains := range groups {
			return retains
		}
	}
	return false
}

// clearAuthoredRequestMarkers drops every authored_request_retained marker an
// event carries, so the archive sanitizers scrub its request side in full.
func clearAuthoredRequestMarkers(event *TransactionEvent) {
	if event == nil {
		return
	}
	for index := range event.NetworkEntries {
		event.NetworkEntries[index].AuthoredRequestRetained = false
	}
	if snapshot := event.Snapshot; snapshot != nil {
		snapshot.AuthoredRequestRetained = false
		for index := range snapshot.NetworkEntries {
			snapshot.NetworkEntries[index].AuthoredRequestRetained = false
		}
	}
	if event.ProtocolEvidence != nil {
		delete(event.ProtocolEvidence, archivedEvidenceAuthoredMarker)
	}
}

func messageDetailBudgetForEvent(budgets map[string]*controllerMessageDetailBudget, group string) *controllerMessageDetailBudget {
	if len(budgets) == 0 {
		return nil
	}
	if budget := budgets[strings.TrimSpace(group)]; budget != nil {
		return budget
	}
	if strings.TrimSpace(group) == "" && len(budgets) == 1 {
		for _, budget := range budgets {
			return budget
		}
	}
	return nil
}

func mergeRemoteArchiveTransactions(destinationPath string, manifest *RunArchiveManifest, bundles []remoteArchiveBundle, budgets map[string]*controllerMessageDetailBudget, outputs ...*archiveOutputBudget) (err error) {
	outputBudget, err := mergeBudget(filepath.Dir(destinationPath), outputs)
	if err != nil {
		return err
	}
	if len(outputs) == 0 {
		defer outputBudget.close()
	}
	destination, err := createArchiveArtifactExclusive(filepath.Dir(destinationPath), filepath.Base(destinationPath), 0o644, false)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := destination.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	output := newArchiveMergeOutput(destination, outputBudget)
	encoder := json.NewEncoder(output)
	var ordinal int64
	if len(budgets) > 0 {
		if manifest.MessageDetailCapture == nil {
			manifest.MessageDetailCapture = &RunArchiveMessageDetailCapture{}
		}
		manifest.MessageDetailCapture.RetainedItems = 0
		manifest.MessageDetailCapture.RetainedBytes = 0
		if manifest.MessageDetailCapture.Dropped == nil {
			manifest.MessageDetailCapture.Dropped = make(map[string]int64)
		}
	}
	for _, bundle := range bundles {
		source, _, openErr := openArchiveArtifactForRead(filepath.Dir(bundle.transactionsPath), filepath.Base(bundle.transactionsPath))
		if openErr != nil {
			return openErr
		}
		scanner := newArchiveJSONLScanner(source)
		var count int64
		for scanner.Scan() {
			var event TransactionEvent
			if decodeErr := json.Unmarshal(scanner.Bytes(), &event); decodeErr != nil {
				_ = source.Close()
				return fmt.Errorf("decode remote transaction record for target %q: %w", bundle.target, decodeErr)
			}
			// Business keys are digested here, on the controller, from the
			// generators' raw values. Generators never hold the project key,
			// so any digest a bundle carries is discarded.
			event.ExtractionDigests = nil
			manifest.businessKeys.apply(&event)
			// The authored-request marker is generator input: it is honoured
			// only for a group whose script, as the controller staged it,
			// leaves config.log.redact_run_evidence off.
			if !remoteEventRetainsAuthoredRequest(manifest.authoredRequestGroups, event.Group) {
				clearAuthoredRequestMarkers(&event)
			}
			sanitizeArchivedTransaction(&event)
			// Region is controller-owned placement metadata. Never accept a label
			// supplied by a generator archive, even when that label looks valid.
			event.Region = bundle.region
			if event.Success && event.Snapshot != nil && len(budgets) > 0 {
				if budget := messageDetailBudgetForEvent(budgets, event.Group); budget != nil {
					enforceControllerMessageDetailBudget(&event, budget, manifest.MessageDetailCapture)
				} else {
					manifest.MessageDetailCapture.Dropped["controller_unknown_group"]++
					event.Snapshot = nil
				}
			}
			finalizeTransactionEventDerivedFields(&event, ordinal)
			if encodeErr := encoder.Encode(&event); encodeErr != nil {
				_ = source.Close()
				return encodeErr
			}
			ordinal++
			count++
		}
		if scanErr := scanner.Err(); scanErr != nil {
			_ = source.Close()
			return fmt.Errorf("scan remote transaction records for target %q: %w", bundle.target, scanErr)
		}
		if closeErr := source.Close(); closeErr != nil {
			return closeErr
		}
		if count != bundle.manifest.TransactionCount {
			return fmt.Errorf("remote transaction count for target %q is %d, manifest declares %d", bundle.target, count, bundle.manifest.TransactionCount)
		}
	}
	if manifest.businessKeys != nil && manifest.businessKeys.unavailable {
		manifest.BusinessKeyDigestsUnavailable = true
	}
	if err := output.Flush(); err != nil {
		return err
	}
	return destination.Sync()
}

func enforceControllerMessageDetailBudget(event *TransactionEvent, budget *controllerMessageDetailBudget, stats *RunArchiveMessageDetailCapture) {
	if event == nil || budget == nil || stats == nil || event.Snapshot == nil {
		return
	}
	admission := budget.usage.Admit(engine.MessageDetailLimits{
		MaxItems: budget.maxItems, MaxItemBytes: budget.maxItemBytes, MaxTotalBytes: budget.maxTotalBytes, Adaptive: budget.adaptive,
	}, event.MessageDetailPriority, event.Snapshot)
	if admission.Truncated {
		stats.TruncatedItems++
	}
	if admission.Drop != engine.MessageDetailKept {
		// The fleet budget names its drops apart from each generator's, and
		// calls a detail that does not fit, even truncated, an item byte limit.
		reason := "controller_" + admission.Drop.Reason(admission.Priority)
		if admission.Drop == engine.MessageDetailItemByteLimit {
			reason = "controller_item_byte_limit"
		}
		stats.Dropped[reason]++
		event.Snapshot = nil
		return
	}
	event.Snapshot = admission.Snapshot
	stats.RetainedItems++
	stats.RetainedBytes += admission.Bytes
}

type remoteArchiveSummaryCursor struct {
	file      *os.File
	decoder   *json.Decoder
	record    IntervalSummaryRecord
	timestamp time.Time
	index     int
	region    string
	decoded   int64
}

type remoteArchiveSourceWindow struct {
	end        time.Time
	fleetIndex int
	seconds    float64
}

type remoteArchiveSummaryHeap []*remoteArchiveSummaryCursor

func (h remoteArchiveSummaryHeap) Len() int { return len(h) }
func (h remoteArchiveSummaryHeap) Less(i, j int) bool {
	if !h[i].timestamp.Equal(h[j].timestamp) {
		return h[i].timestamp.Before(h[j].timestamp)
	}
	return h[i].index < h[j].index
}
func (h remoteArchiveSummaryHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *remoteArchiveSummaryHeap) Push(value any) {
	*h = append(*h, value.(*remoteArchiveSummaryCursor))
}
func (h *remoteArchiveSummaryHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

// mergeRemoteArchiveIntervalSummaries performs a bounded k-way merge over the
// already time-ordered generator streams. Each window is anchored to the
// earliest pending publication and has a fixed maximum width, so publications
// at :00.499 and :00.501 align without depending on wall-clock second edges.
//
// Fleet percentile scalars are never averaged: quantiles are properties of a
// distribution and cannot be merged from p50/p95 values. For archives within
// the existing analysis record/byte budgets, fleet interval counts, errors,
// average latency, TPS, and quantiles are rebuilt from transaction rows. Larger
// archives retain generator rate/count data but mark multi-generator
// percentiles unavailable.
func mergeRemoteArchiveIntervalSummaries(destinationPath string, bundles []remoteArchiveBundle) (count int64, err error) {
	return mergeRemoteArchiveIntervalSummariesWithTargets(destinationPath, bundles, nil)
}

func mergeRemoteArchiveIntervalSummariesWithTargets(destinationPath string, bundles []remoteArchiveBundle, targetHistory []remoteArchiveTargetSnapshot, budgets ...*archiveOutputBudget) (count int64, err error) {
	return mergeRemoteArchiveIntervalSummariesWithCoverage(destinationPath, bundles, targetHistory, nil, budgets...)
}

func mergeRemoteArchiveIntervalSummariesWithCoverage(destinationPath string, bundles []remoteArchiveBundle, targetHistory []remoteArchiveTargetSnapshot, sourceCoverage *RunArchiveSourceCoverage, budgets ...*archiveOutputBudget) (count int64, err error) {
	return mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(destinationPath, bundles, targetHistory, sourceCoverage, nil, budgets...)
}

func mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(destinationPath string, bundles []remoteArchiveBundle, targetHistory []remoteArchiveTargetSnapshot, sourceCoverage *RunArchiveSourceCoverage, manifest *RunArchiveManifest, budgets ...*archiveOutputBudget) (count int64, err error) {
	outputBudget, err := mergeBudget(filepath.Dir(destinationPath), budgets)
	if err != nil {
		return 0, err
	}
	if len(budgets) == 0 {
		defer outputBudget.close()
	}
	provisionalName := "." + filepath.Base(destinationPath) + ".fleet-merge"
	provisionalPath := filepath.Join(filepath.Dir(destinationPath), provisionalName)
	provisional, err := createArchiveArtifactExclusive(filepath.Dir(provisionalPath), filepath.Base(provisionalPath), 0o600, false)
	if err != nil {
		return 0, err
	}
	provisionalOpen := true
	defer func() {
		if provisionalOpen {
			if closeErr := provisional.Close(); err == nil && closeErr != nil {
				err = closeErr
			}
		}
		if removeErr := os.Remove(provisionalPath); err == nil && removeErr != nil && !os.IsNotExist(removeErr) {
			err = removeErr
		}
	}()

	cursors := make(remoteArchiveSummaryHeap, 0, len(bundles))
	openedFiles := make([]*os.File, 0, len(bundles))
	defer func() {
		for _, file := range openedFiles {
			_ = file.Close()
		}
	}()
	for index, bundle := range bundles {
		path := bundle.summariesPath
		file, _, openErr := openArchiveArtifactForRead(filepath.Dir(path), filepath.Base(path))
		if openErr != nil {
			return 0, openErr
		}
		openedFiles = append(openedFiles, file)
		cursor := &remoteArchiveSummaryCursor{file: file, decoder: json.NewDecoder(file), index: index, region: bundle.region}
		if decodeErr := cursor.decoder.Decode(&cursor.record); decodeErr != nil {
			if decodeErr == io.EOF {
				_ = file.Close()
				if bundle.manifest.IntervalSummaryCount != 0 {
					return 0, fmt.Errorf("remote interval summary count for target %q is 0, manifest declares %d", bundle.target, bundle.manifest.IntervalSummaryCount)
				}
				continue
			}
			_ = file.Close()
			return 0, decodeErr
		}
		cursor.decoded = 1
		cursor.record.ByRegion = controllerApprovedIntervalRegion(cursor.record.ByRegion, cursor.region)
		cursor.timestamp = cursor.record.Timestamp.UTC()
		cursors = append(cursors, cursor)
	}
	if len(cursors) == 0 {
		if err := provisional.Sync(); err != nil {
			return 0, err
		}
		if err := provisional.Close(); err != nil {
			return 0, err
		}
		provisionalOpen = false
		return writeRemoteArchiveFleetSummaries(destinationPath, provisionalPath, nil, false, targetHistory, outputBudget)
	}

	windowCapacity := len(cursors)
	singleGenerator := len(bundles) == 1
	slaJudges := transactionSLAJudgesFromManifest(manifest)
	bundleHasSLA := make([]bool, len(bundles))
	bundleSLAUnknown := make([]bool, len(bundles))
	// A judge with only the Appium built-in leaves a generator's windows
	// without SLA counts until it judges a transition (as the engine's
	// snapshots), so such a window is no SLA yet, not a missing count.
	builtinOnly := false
	for _, judge := range slaJudges {
		if judge.HasCriterionBeforeJudging() {
			builtinOnly = false
			break
		}
		if judge.HasActiveTarget() {
			builtinOnly = true
		}
	}
	for i, bundle := range bundles {
		if execGroups := remoteArchiveBundleExecutionGroups(bundle); len(execGroups) > 0 {
			for _, g := range execGroups {
				if slaJudges[strings.TrimSpace(g)].HasCriterionBeforeJudging() {
					bundleHasSLA[i] = true
					break
				}
			}
		} else {
			if len(slaJudges) > 0 && !builtinOnly {
				bundleSLAUnknown[i] = true
			}
			for _, judge := range slaJudges {
				if judge.HasCriterionBeforeJudging() {
					bundleHasSLA[i] = true
					break
				}
			}
		}
	}
	missingSourceCoverage := false
	if sourceCoverage != nil {
		for _, source := range sourceCoverage.Sources {
			missingSourceCoverage = missingSourceCoverage || !source.Collected
		}
	}
	heap.Init(&cursors)

	output := newArchiveMergeOutput(provisional, outputBudget)
	encoder := json.NewEncoder(output)
	windowEnds := make([]time.Time, 0, min(len(bundles)*16, maxArchiveAnalysisRecords))
	windowSLACoverages := make([]archiveWindowSLACoverage, 0, min(len(bundles)*16, maxArchiveAnalysisRecords))
	collectWindowEnds := true
	collectWindowSLACoverages := true
	anyWindowSLAMissing := false
	anyWindowSLACovered := false
	firstCoveredWindow := int64(-1)
	sourceWindows := make([][]remoteArchiveSourceWindow, len(bundles))
	collectSourceWindows := true
	sourceWindowCount := 0
	windowGeneratorMarks := make([]int64, len(bundles))
	windowRecords := make([]IntervalSummaryRecord, 0, windowCapacity)
	windowOrigins := make([]string, 0, windowCapacity)
	windowBundleIndexes := make([]int, 0, windowCapacity)
	progressExpected := make([]bool, len(bundles))
	for index, bundle := range bundles {
		progressExpected[index] = bundle.processorProgressExpected
	}
	sourceCumulativeTx := make([]int64, len(bundles))
	sourceIterations := make([]int64, len(bundles))
	previousSourceTimestamps := make([]time.Time, len(bundles))
	recordSourceWindow := func(cursor *remoteArchiveSummaryCursor, fleetIndex int) {
		sourceIterations[cursor.index] = cursor.record.CompletedIterations
		if !collectSourceWindows {
			return
		}
		if sourceWindowCount >= maxArchiveAnalysisRecords {
			sourceWindows = nil
			collectSourceWindows = false
			return
		}
		sourceWindowTx := cursor.record.TotalTx - sourceCumulativeTx[cursor.index]
		windowSeconds := remoteArchiveSummaryCadence.Seconds()
		if sourceWindowTx > 0 && cursor.record.TPS > 0 {
			windowSeconds = float64(sourceWindowTx) / cursor.record.TPS
		} else if previous := previousSourceTimestamps[cursor.index]; !previous.IsZero() {
			if seconds := cursor.timestamp.Sub(previous).Seconds(); seconds > 0 {
				windowSeconds = seconds
			}
		}
		if windowSeconds <= 0 {
			windowSeconds = remoteArchiveSummaryCadence.Seconds()
		}
		sourceWindows[cursor.index] = append(sourceWindows[cursor.index], remoteArchiveSourceWindow{
			end: cursor.timestamp, fleetIndex: fleetIndex, seconds: windowSeconds,
		})
		sourceWindowCount++
		sourceCumulativeTx[cursor.index] = cursor.record.TotalTx
		previousSourceTimestamps[cursor.index] = cursor.timestamp
	}
	var cumulativeTx, cumulativeErrors int64
	var previousFleetTimestamp time.Time
	for cursors.Len() > 0 {
		windowMark := count + 1
		anchor := heap.Pop(&cursors).(*remoteArchiveSummaryCursor)
		windowEnd := anchor.timestamp.Add(remoteArchiveSummaryMaxClockSkew)
		windowRecords = windowRecords[:0]
		windowOrigins = windowOrigins[:0]
		windowBundleIndexes = windowBundleIndexes[:0]
		windowRecords = append(windowRecords, anchor.record)
		windowOrigins = append(windowOrigins, bundles[anchor.index].target)
		windowBundleIndexes = append(windowBundleIndexes, anchor.index)
		if progress := anchor.record.MessagingProgress; progress != nil {
			progressExpected[anchor.index] = progress.Lifecycle != "released"
		}
		windowGeneratorMarks[anchor.index] = windowMark
		recordSourceWindow(anchor, int(count))
		advanced, advanceErr := advanceRemoteArchiveSummaryCursor(anchor, bundles)
		if advanceErr != nil {
			return count, advanceErr
		}
		if advanced {
			heap.Push(&cursors, anchor)
		}
		deferred := make([]*remoteArchiveSummaryCursor, 0, len(bundles))
		for cursors.Len() > 0 && !cursors[0].timestamp.After(windowEnd) {
			cursor := heap.Pop(&cursors).(*remoteArchiveSummaryCursor)
			// Keep later rows from a generator already represented in this fleet
			// window pending while searching for peer publications behind it in the
			// heap. This pairs periodic and terminal drains by source ordinal instead
			// of producing [A], [A+B], [B] for tightly spaced 2x2 sequences.
			if windowGeneratorMarks[cursor.index] == windowMark {
				deferred = append(deferred, cursor)
				continue
			}
			windowRecords = append(windowRecords, cursor.record)
			windowOrigins = append(windowOrigins, bundles[cursor.index].target)
			windowBundleIndexes = append(windowBundleIndexes, cursor.index)
			if progress := cursor.record.MessagingProgress; progress != nil {
				progressExpected[cursor.index] = progress.Lifecycle != "released"
			}
			windowGeneratorMarks[cursor.index] = windowMark
			recordSourceWindow(cursor, int(count))
			advanced, advanceErr := advanceRemoteArchiveSummaryCursor(cursor, bundles)
			if advanceErr != nil {
				return count, advanceErr
			}
			if advanced {
				heap.Push(&cursors, cursor)
			}
		}
		for _, cursor := range deferred {
			heap.Push(&cursors, cursor)
		}
		var aggregate IntervalSummaryRecord
		var weightedResponse float64
		var phases archiveIntervalPhaseMerge
		var attempts, bucketTx, bucketErrors int64
		durations := engine.NewDurationDistributionMerge()
		var sourceThroughputGap float64
		var sourceThroughputMissed bool
		var sourceAttemptedTPS float64
		// Missing known peers or their interval rows do not prove zero work.
		// Retain observed volumes and moments without qualifying fleet skew.
		messagingIncomplete := missingSourceCoverage || len(windowRecords) < len(bundles)
		dropCounterAvailable := !messagingIncomplete
		var windowSLAEligibleSum, windowSLAMissedSum int64
		windowHasSLA := false
		windowSLAMissing := missingSourceCoverage
		anyRowHasSLA := false
		if !windowSLAMissing {
			for recordIndex, record := range windowRecords {
				bundleIdx := windowBundleIndexes[recordIndex]
				rowHasSLA := record.SLAEligible != nil && record.SLAMissed != nil
				if rowHasSLA {
					anyRowHasSLA = true
					windowHasSLA = true
					windowSLAEligibleSum += *record.SLAEligible
					windowSLAMissedSum += *record.SLAMissed
				} else if bundleHasSLA[bundleIdx] && remoteArchiveRowExpectsSLA(record, slaJudges) {
					windowSLAMissing = true
					break
				} else if !bundleHasSLA[bundleIdx] && record.TotalTx+record.TotalErrors > 0 && bundleSLAUnknown[bundleIdx] {
					windowSLAMissing = true
					break
				}
			}
			if !windowSLAMissing && anyRowHasSLA {
				for _, record := range windowRecords {
					rowAttempts := record.TotalTx + record.TotalErrors
					if rowAttempts > 0 && (record.SLAEligible == nil || record.SLAMissed == nil) && len(slaJudges) == 0 {
						windowSLAMissing = true
						break
					}
				}
			}
		}
		for recordIndex, record := range windowRecords {
			if record.MessagingProgress != nil {
				protocol.MergeMessagingProgress(&aggregate.MessagingProgress, record.MessagingProgress, windowOrigins[recordIndex])
			}
			if record.Telemetry == nil || !record.Telemetry.DroppedResultsAvailable || record.Telemetry.DroppedResults < 0 {
				dropCounterAvailable = false
			}
			if aggregate.TestID == "" {
				aggregate.TestID, aggregate.TestName = record.TestID, record.TestName
			}
			if record.Timestamp.After(aggregate.Timestamp) {
				aggregate.Timestamp = record.Timestamp.UTC()
			}
			aggregate.ActiveVUsers += record.ActiveVUsers
			sourceAttemptedTPS = mergeAttemptedTPS(aggregate.TPS, sourceAttemptedTPS, record.TPS, record.AttemptedTPS)
			aggregate.TPS += record.TPS
			aggregate.TargetTPS += record.TargetTPS
			if record.ThroughputGapPct > sourceThroughputGap {
				sourceThroughputGap = record.ThroughputGapPct
			}
			sourceThroughputMissed = sourceThroughputMissed || record.ThroughputTargetMissed
			aggregate.Groups = mergeRemoteArchiveSummaryGroups(aggregate.Groups, record.Groups)
			if aggregate.Messaging == nil {
				aggregate.Messaging = map[string]*protocol.MessagingSummary{}
			}
			if len(record.Messaging) == 0 {
				messagingIncomplete = true
			}
			protocol.MergeJavaHTTPActions(&aggregate.JavaHTTP, record.JavaHTTP)
			for name, s := range protocol.CloneMessagingSummaries(record.Messaging) {
				existing := aggregate.Messaging[name]
				protocol.MergeMessagingSummary(&existing, s)
				aggregate.Messaging[name] = existing
			}
			aggregate.Messaging = protocol.CloneMessagingSummaries(aggregate.Messaging)
			aggregate.Transactions = mergeRemoteWindowIntervalTransactions(aggregate.Transactions, record.Transactions)
			aggregate.ByRegion = mergeIntervalTransactions(aggregate.ByRegion, record.ByRegion)
			aggregate.Browser = mergeRemoteArchiveSummaryBrowser(aggregate.Browser, record.Browser)
			protocol.MergeBrowserDocumentSummaries(&aggregate.BrowserDocuments, browserDocumentsForLive(record.BrowserDocuments, record.Browser != nil || len(record.BrowserByDevice) > 0))
			aggregate.BrowserByDevice = mergeRemoteArchiveSummaryBrowserByDevice(aggregate.BrowserByDevice, record.BrowserByDevice)
			protocol.MergeDeviceSummaries(&aggregate.Device, record.Device)
			aggregate.Telemetry = mergeRemoteArchiveSummaryTelemetry(aggregate.Telemetry, record.Telemetry)
			aggregate.TelemetryStatus = mergeRemoteArchiveSummaryTelemetryStatus(aggregate.TelemetryStatus, record.TelemetryStatus)
			// No latency probe is merged: generators do not probe today (their
			// archived interval has no latency field). If they start, also
			// archive the generator probe here, or interval-row retention will
			// refuse those runs (verifyArchiveHoldsIntervalRows compares probe
			// counts with the database rows).
			rowAttempts := record.TotalTx + record.TotalErrors
			rowTimed := engine.TimedCount(rowAttempts, record.NotTimed)
			if rowTimed > 0 {
				durations.Add(rowTimed, record.DurationDigest, record.DurationSketch)
			}
			attempts += rowAttempts
			aggregate.NotTimed += record.NotTimed
			aggregate.NotTimedErrors += record.NotTimedErrors
			timed := engine.TimedCount(attempts, aggregate.NotTimed)
			weightedResponse += record.AvgResponseMs * float64(rowTimed)
			phases.add(record, rowAttempts)
			bucketTx += record.TotalTx
			bucketErrors += record.TotalErrors
			cumulativeTx += record.TotalTx
			cumulativeErrors += record.TotalErrors
			if singleGenerator {
				aggregate.P50Ms = record.P50Ms
				aggregate.P90Ms = record.P90Ms
				aggregate.P95Ms = record.P95Ms
				aggregate.P99Ms = record.P99Ms
				aggregate.PercentileQuality = notTimedQuality(archivePercentileQualitySourceGenerator, attempts, aggregate.NotTimed)
			} else if kind := durations.Kind(); kind != "" && durations.Count() == timed {
				aggregate.P50Ms = durations.Quantile(0.50) / float64(time.Millisecond)
				aggregate.P90Ms = durations.Quantile(0.90) / float64(time.Millisecond)
				aggregate.P95Ms = durations.Quantile(0.95) / float64(time.Millisecond)
				aggregate.P99Ms = durations.Quantile(0.99) / float64(time.Millisecond)
				aggregate.PercentileQuality = archivePercentileQualityMergedDigest
				if kind == engine.DurationDistributionSketch {
					aggregate.PercentileQuality = archivePercentileQualityMergedSketch
				}
			} else {
				aggregate.P50Ms, aggregate.P90Ms, aggregate.P95Ms, aggregate.P99Ms = 0, 0, 0, 0
				aggregate.PercentileQuality = archivePercentileQualityUnavailable
			}
		}
		progressMissing := false
		for index, expected := range progressExpected {
			if !expected {
				continue
			}
			found := false
			for recordIndex, record := range windowRecords {
				if windowOrigins[recordIndex] == bundles[index].target && record.MessagingProgress != nil {
					found = true
					break
				}
			}
			progressMissing = progressMissing || !found
		}
		if progressMissing && aggregate.MessagingProgress == nil {
			aggregate.MessagingProgress = protocol.NewUnavailableMessagingProgress("source_missing")
		}
		if aggregate.MessagingProgress != nil && (progressMissing || missingSourceCoverage) {
			aggregate.MessagingProgress.Incomplete = true
			aggregate.MessagingProgress.UnavailableReason = "source_missing"
		}
		if aggregate.JavaHTTP != nil {
			for _, record := range windowRecords {
				if record.JavaHTTP == nil {
					aggregate.JavaHTTP.Incomplete = true
				}
			}
			// A known generator with no row in this window is unknown work, not zero.
			aggregate.JavaHTTP.Incomplete = aggregate.JavaHTTP.Incomplete || missingSourceCoverage || len(windowRecords) < len(bundles)
		}
		if messagingIncomplete {
			for _, s := range aggregate.Messaging {
				if s != nil {
					s.Incomplete = true
				}
			}
		}
		aggregate.Transactions = compactIntervalTransactions(aggregate.Transactions)
		aggregate.ByRegion = compactIntervalTransactions(aggregate.ByRegion)
		if !windowSLAMissing && windowHasSLA {
			eligible, missed := windowSLAEligibleSum, windowSLAMissedSum
			aggregate.SLAEligible = &eligible
			aggregate.SLAMissed = &missed
			anyWindowSLACovered = true
		} else {
			if windowSLAMissing {
				anyWindowSLAMissing = true
			}
			aggregate.SLAEligible = nil
			aggregate.SLAMissed = nil
			clearIntervalTransactionSLACounts(aggregate.Transactions)
		}
		winCov := archiveWindowSLANone
		if windowSLAMissing {
			winCov = archiveWindowSLAMissing
		} else if windowHasSLA {
			winCov = archiveWindowSLACovered
			if firstCoveredWindow < 0 {
				firstCoveredWindow = count
			}
		}
		for _, iterations := range sourceIterations {
			aggregate.CompletedIterations += iterations
		}
		if aggregate.Telemetry != nil {
			aggregate.Telemetry.DroppedResultsAvailable = dropCounterAvailable && aggregate.Telemetry.DroppedResultsAvailable
		}
		aggregate.TotalTx = cumulativeTx
		aggregate.TotalErrors = cumulativeErrors
		intervalAttempts := attempts
		aggregate.IntervalAttempts = &intervalAttempts
		if attempts > 0 {
			aggregate.ErrorPct = float64(bucketErrors) / float64(bucketTx+bucketErrors) * 100
		}
		timed := engine.TimedCount(attempts, aggregate.NotTimed)
		if timed > 0 {
			aggregate.AvgResponseMs = weightedResponse / float64(timed)
		}
		phases.apply(&aggregate, timed)
		aggregate.AttemptedTPS = sourceAttemptedTPS
		if aggregate.TargetTPS > 0 {
			aggregate.ThroughputGapPct, aggregate.ThroughputTargetMissed = throughputGap(aggregate.TPS, aggregate.TargetTPS)
		} else {
			aggregate.ThroughputGapPct = sourceThroughputGap
			aggregate.ThroughputTargetMissed = sourceThroughputMissed
		}
		if !previousFleetTimestamp.IsZero() && !aggregate.Timestamp.After(previousFleetTimestamp) {
			aggregate.Timestamp = previousFleetTimestamp.Add(time.Nanosecond)
		}
		previousFleetTimestamp = aggregate.Timestamp
		if err := encoder.Encode(aggregate); err != nil {
			return count, err
		}
		count++
		if collectWindowSLACoverages {
			if len(windowSLACoverages) >= maxArchiveAnalysisRecords {
				windowSLACoverages = nil
				collectWindowSLACoverages = false
			} else {
				windowSLACoverages = append(windowSLACoverages, winCov)
			}
		}
		if collectWindowEnds {
			if len(windowEnds) >= maxArchiveAnalysisRecords {
				windowEnds = nil
				collectWindowEnds = false
			} else {
				windowEnds = append(windowEnds, aggregate.Timestamp)
			}
		}
	}
	if err := output.Flush(); err != nil {
		return count, err
	}
	if err := provisional.Sync(); err != nil {
		return count, err
	}
	if err := provisional.Close(); err != nil {
		return count, err
	}
	provisionalOpen = false

	intervals, exact, err := remoteArchiveFleetIntervalMetricsWithManifest(
		bundles, windowEnds, sourceWindows, collectWindowEnds && collectSourceWindows, slaJudges,
	)
	if err != nil {
		return count, err
	}
	var coverageHint *remoteArchiveSLACoverageHint
	if len(slaJudges) > 0 || anyWindowSLAMissing || anyWindowSLACovered {
		coverageHint = &remoteArchiveSLACoverageHint{
			hasLegacyMissing: anyWindowSLAMissing,
			hasAnyCovered:    anyWindowSLACovered,
			perWindow:        windowSLACoverages,
		}
		if builtinOnly {
			// Generators count a sample in the window it completes; the
			// exact series re-buckets transactions by start, which can be
			// an earlier window than the first one with counts (earlier by
			// up to the transition's duration, several 1 s windows for a
			// slow transition). Report SLA from whichever comes first, so
			// no judged sample is dropped.
			noSLABefore := firstCoveredWindow
			if exact {
				for index := range intervals {
					if intervals[index].slaJudged {
						if noSLABefore < 0 || int64(index) < noSLABefore {
							noSLABefore = int64(index)
						}
						break
					}
				}
			}
			if noSLABefore > 0 {
				coverageHint.noSLABefore = noSLABefore
			}
		}
	}
	written, err := writeRemoteArchiveFleetSummariesWithManifest(destinationPath, provisionalPath, intervals, exact, targetHistory, slaJudges, coverageHint, outputBudget)
	if err != nil {
		return count, err
	}
	if written != count {
		return count, fmt.Errorf("remote interval summary rewrite count %d does not match merged count %d", written, count)
	}
	return count, nil
}

func remoteArchiveBundleExecutionGroups(bundle remoteArchiveBundle) []string {
	var raw struct {
		ExecutionGroups []string `json:"execution_groups"`
	}
	if len(bundle.manifestData) > 0 && json.Unmarshal(bundle.manifestData, &raw) == nil && len(raw.ExecutionGroups) > 0 {
		return raw.ExecutionGroups
	}
	if len(bundle.manifest.Provenance.Groups) > 0 {
		groups := make([]string, 0, len(bundle.manifest.Provenance.Groups))
		for _, g := range bundle.manifest.Provenance.Groups {
			if name := strings.TrimSpace(g.Name); name != "" {
				groups = append(groups, name)
			}
		}
		if len(groups) > 0 {
			return groups
		}
	}
	return nil
}

// mergeAttemptedTPS sums two sources' attempted TPS. A source without one
// recorded no failures, so its attempted rate is its TPS; the sum is set only
// when either source had failures (zero, omitted, otherwise).
func mergeAttemptedTPS(tps, attempted, incomingTPS, incomingAttempted float64) float64 {
	if attempted <= 0 && incomingAttempted <= 0 {
		return 0
	}
	if attempted <= 0 {
		attempted = tps
	}
	if incomingAttempted <= 0 {
		incomingAttempted = incomingTPS
	}
	return attempted + incomingAttempted
}

func mergeRemoteArchiveSummaryGroups(destination, source map[string]*GroupLiveMetrics) map[string]*GroupLiveMetrics {
	if len(source) == 0 {
		return destination
	}
	if destination == nil {
		destination = make(map[string]*GroupLiveMetrics, len(source))
	}
	for name, incoming := range source {
		if incoming == nil {
			continue
		}
		current := destination[name]
		if current == nil {
			current = cloneGroupLiveMetrics(incoming)
			if current.Name == "" {
				current.Name = name
			}
			if current.PercentileQuality == "" {
				current.PercentileQuality = archivePercentileQualitySourceGenerator
			}
			destination[name] = current
			continue
		}

		currentTimed := engine.TimedCount(current.Transactions+current.Errors, current.NotTimed)
		incomingTimed := engine.TimedCount(incoming.Transactions+incoming.Errors, incoming.NotTimed)
		if currentTimed+incomingTimed > 0 {
			current.AvgResponseMs = mergeRemoteArchiveWeightedAverage(
				current.AvgResponseMs, currentTimed, incoming.AvgResponseMs, incomingTimed,
			)
		}
		current.NotTimed += incoming.NotTimed
		current.NotTimedErrors += incoming.NotTimedErrors
		// A quantile cannot be combined by weighting generator quantile scalars.
		// The exact raw-event pass below replaces these values when group labels
		// are available; otherwise make the missing fleet distribution explicit.
		current.P50Ms, current.P90Ms, current.P95Ms, current.P99Ms = 0, 0, 0, 0
		current.PercentileQuality = archivePercentileQualityUnavailable
		sourceGap := current.ThroughputGapPct
		if incoming.ThroughputGapPct > sourceGap {
			sourceGap = incoming.ThroughputGapPct
		}
		sourceMissed := current.ThroughputTargetMissed || incoming.ThroughputTargetMissed
		current.VUsers += incoming.VUsers
		current.Transactions += incoming.Transactions
		current.Errors += incoming.Errors
		current.AttemptedTPS = mergeAttemptedTPS(current.TPS, current.AttemptedTPS, incoming.TPS, incoming.AttemptedTPS)
		current.TPS += incoming.TPS
		current.TargetTPS += incoming.TargetTPS
		if current.Name == "" {
			current.Name = firstNonEmpty(incoming.Name, name)
		}
		if current.TargetTPS > 0 {
			current.ThroughputGapPct, current.ThroughputTargetMissed = throughputGap(current.TPS, current.TargetTPS)
		} else {
			current.ThroughputGapPct = sourceGap
			current.ThroughputTargetMissed = sourceMissed
		}
	}
	if len(destination) == 0 {
		return nil
	}
	return destination
}

func mergeRemoteArchiveWeightedAverage(left float64, leftWeight int64, right float64, rightWeight int64) float64 {
	totalWeight := leftWeight + rightWeight
	if totalWeight <= 0 {
		return 0
	}
	return (left*float64(leftWeight) + right*float64(rightWeight)) / float64(totalWeight)
}

func mergeRemoteArchiveSummaryBrowser(current, incoming *BrowserLiveMetrics) *BrowserLiveMetrics {
	if incoming == nil || incoming.Samples <= 0 {
		return current
	}
	if current == nil || current.Samples <= 0 {
		return cloneBrowserLiveMetrics(incoming)
	}
	currentSamples := current.Samples
	totalSamples := currentSamples + incoming.Samples
	// Page-load averages weigh by the loads behind them.
	currentLoads := engine.BrowserDocumentLoads(current.DocumentLoads, current.Samples, current.AvgFCPMs, current.AvgLCPMs, current.AvgTTFBMs, current.AvgBlockingResources)
	incomingLoads := engine.BrowserDocumentLoads(incoming.DocumentLoads, incoming.Samples, incoming.AvgFCPMs, incoming.AvgLCPMs, incoming.AvgTTFBMs, incoming.AvgBlockingResources)
	current.AvgFCPMs = mergeRemoteArchiveWeightedAverage(current.AvgFCPMs, currentLoads, incoming.AvgFCPMs, incomingLoads)
	current.AvgLCPMs = mergeRemoteArchiveWeightedAverage(current.AvgLCPMs, currentLoads, incoming.AvgLCPMs, incomingLoads)
	current.AvgTTFBMs = mergeRemoteArchiveWeightedAverage(current.AvgTTFBMs, currentLoads, incoming.AvgTTFBMs, incomingLoads)
	current.AvgBlockingResources = mergeRemoteArchiveWeightedAverage(current.AvgBlockingResources, currentLoads, incoming.AvgBlockingResources, incomingLoads)
	current.DocumentLoads = currentLoads + incomingLoads
	current.AvgCLSScore = mergeRemoteArchiveWeightedAverage(current.AvgCLSScore, currentSamples, incoming.AvgCLSScore, incoming.Samples)
	current.AvgINPMs = mergeRemoteArchiveWeightedAverage(current.AvgINPMs, currentSamples, incoming.AvgINPMs, incoming.Samples)
	current.AvgLongTaskCount = mergeRemoteArchiveWeightedAverage(current.AvgLongTaskCount, currentSamples, incoming.AvgLongTaskCount, incoming.Samples)
	current.AvgJSHeapUsedMB = mergeRemoteArchiveWeightedAverage(current.AvgJSHeapUsedMB, currentSamples, incoming.AvgJSHeapUsedMB, incoming.Samples)
	current.AvgBrowserProcessCPU = mergeRemoteArchiveWeightedAverage(current.AvgBrowserProcessCPU, currentSamples, incoming.AvgBrowserProcessCPU, incoming.Samples)
	current.AvgBrowserProcessMem = mergeRemoteArchiveWeightedAverage(current.AvgBrowserProcessMem, currentSamples, incoming.AvgBrowserProcessMem, incoming.Samples)
	current.Samples = totalSamples
	return current
}

func mergeRemoteArchiveSummaryBrowserByDevice(destination, source map[string]*BrowserDeviceLiveMetrics) map[string]*BrowserDeviceLiveMetrics {
	if len(source) == 0 {
		return destination
	}
	if destination == nil {
		destination = make(map[string]*BrowserDeviceLiveMetrics, len(source))
	}
	for name, incoming := range source {
		if incoming == nil || incoming.Samples <= 0 {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			name = strings.TrimSpace(incoming.DeviceProfile)
		}
		if name == "" {
			continue
		}
		current := destination[name]
		if current == nil || current.Samples <= 0 {
			copy := *incoming
			if copy.DeviceProfile == "" {
				copy.DeviceProfile = name
			}
			destination[name] = &copy
			continue
		}
		currentSamples := current.Samples
		currentLoads := engine.BrowserDocumentLoads(current.DocumentLoads, current.Samples, current.AvgFCPMs, current.AvgLCPMs, current.AvgTTFBMs, current.AvgBlockingResources)
		incomingLoads := engine.BrowserDocumentLoads(incoming.DocumentLoads, incoming.Samples, incoming.AvgFCPMs, incoming.AvgLCPMs, incoming.AvgTTFBMs, incoming.AvgBlockingResources)
		current.AvgFCPMs = mergeRemoteArchiveWeightedAverage(current.AvgFCPMs, currentLoads, incoming.AvgFCPMs, incomingLoads)
		current.AvgLCPMs = mergeRemoteArchiveWeightedAverage(current.AvgLCPMs, currentLoads, incoming.AvgLCPMs, incomingLoads)
		current.AvgTTFBMs = mergeRemoteArchiveWeightedAverage(current.AvgTTFBMs, currentLoads, incoming.AvgTTFBMs, incomingLoads)
		current.AvgBlockingResources = mergeRemoteArchiveWeightedAverage(current.AvgBlockingResources, currentLoads, incoming.AvgBlockingResources, incomingLoads)
		current.DocumentLoads = currentLoads + incomingLoads
		current.AvgCLSScore = mergeRemoteArchiveWeightedAverage(current.AvgCLSScore, currentSamples, incoming.AvgCLSScore, incoming.Samples)
		current.AvgINPMs = mergeRemoteArchiveWeightedAverage(current.AvgINPMs, currentSamples, incoming.AvgINPMs, incoming.Samples)
		current.AvgLongTaskCount = mergeRemoteArchiveWeightedAverage(current.AvgLongTaskCount, currentSamples, incoming.AvgLongTaskCount, incoming.Samples)
		current.AvgJSHeapUsedMB = mergeRemoteArchiveWeightedAverage(current.AvgJSHeapUsedMB, currentSamples, incoming.AvgJSHeapUsedMB, incoming.Samples)
		current.AvgBrowserProcessCPU = mergeRemoteArchiveWeightedAverage(current.AvgBrowserProcessCPU, currentSamples, incoming.AvgBrowserProcessCPU, incoming.Samples)
		current.AvgBrowserProcessMem = mergeRemoteArchiveWeightedAverage(current.AvgBrowserProcessMem, currentSamples, incoming.AvgBrowserProcessMem, incoming.Samples)
		current.Samples += incoming.Samples
		if current.DeviceProfile == "" {
			current.DeviceProfile = firstNonEmpty(incoming.DeviceProfile, name)
		}
		if current.DevicePlatform == "" {
			current.DevicePlatform = incoming.DevicePlatform
		}
		if current.DeviceTier == "" {
			current.DeviceTier = incoming.DeviceTier
		}
		if current.BrowserEngine == "" {
			current.BrowserEngine = incoming.BrowserEngine
		}
	}
	if len(destination) == 0 {
		return nil
	}
	return destination
}

func mergeRemoteArchiveSummaryTelemetry(current, incoming *TelemetryHealth) *TelemetryHealth {
	if incoming == nil {
		if current != nil {
			current.DroppedResultsAvailable = false
		}
		return current
	}
	if current == nil {
		current = cloneTelemetryHealth(incoming)
		var validDrops bool
		current.DroppedResults, validDrops = mergeRetainedDropCounters(0, incoming.DroppedResults)
		current.DroppedResultsAvailable = current.DroppedResultsAvailable && validDrops
		return current
	}
	var validDrops bool
	current.DroppedResults, validDrops = mergeRetainedDropCounters(current.DroppedResults, incoming.DroppedResults)
	current.DroppedResultsAvailable = current.DroppedResultsAvailable && incoming.DroppedResultsAvailable && validDrops
	current.SheddedArrivals += incoming.SheddedArrivals
	current.DroppedSubscriberBatches += incoming.DroppedSubscriberBatches
	current.MissingMetricWindows += incoming.MissingMetricWindows
	if incoming.HistoryPoints > current.HistoryPoints {
		current.HistoryPoints = incoming.HistoryPoints
	}
	current.WebsocketClients += incoming.WebsocketClients
	current.WebsocketDroppedMessages += incoming.WebsocketDroppedMessages
	current.WebsocketDroppedEvents += incoming.WebsocketDroppedEvents
	current.CollectedAt = remoteArchiveEarlierNonZeroTime(current.CollectedAt, incoming.CollectedAt)
	current.GeneratorPublishedAt = remoteArchiveLaterTime(current.GeneratorPublishedAt, incoming.GeneratorPublishedAt)
	current.ControllerReceivedAt = remoteArchiveLaterTime(current.ControllerReceivedAt, incoming.ControllerReceivedAt)
	current.PublishedAt = remoteArchiveLaterTime(current.PublishedAt, incoming.PublishedAt)
	current.GeneratorProcessingLagMs = max(current.GeneratorProcessingLagMs, incoming.GeneratorProcessingLagMs)
	current.TransportLagMs = max(current.TransportLagMs, incoming.TransportLagMs)
	current.ControllerFanoutLagMs = max(current.ControllerFanoutLagMs, incoming.ControllerFanoutLagMs)
	current.BrowserRenderLagMs = max(current.BrowserRenderLagMs, incoming.BrowserRenderLagMs)
	current.SampleAgeMs = max(current.SampleAgeMs, incoming.SampleAgeMs)
	return current
}

func remoteArchiveEarlierNonZeroTime(current, incoming time.Time) time.Time {
	if current.IsZero() || (!incoming.IsZero() && incoming.Before(current)) {
		return incoming
	}
	return current
}

func remoteArchiveLaterTime(current, incoming time.Time) time.Time {
	if incoming.After(current) {
		return incoming
	}
	return current
}

func mergeRemoteArchiveSummaryTelemetryStatus(current, incoming *TelemetryRunHealth) *TelemetryRunHealth {
	if incoming == nil {
		return current
	}
	if current == nil {
		return cloneTelemetryRunHealth(incoming)
	}
	if remoteArchivePreferTelemetryStatus(incoming, current) {
		if incoming.Status != "" {
			current.Status = incoming.Status
		}
		current.Summary = incoming.Summary
		current.CurrentSignature = incoming.CurrentSignature
	}
	if remoteArchiveTelemetrySeverityRank(incoming.Severity) > remoteArchiveTelemetrySeverityRank(current.Severity) {
		current.Severity = incoming.Severity
	} else if current.Severity == "" {
		current.Severity = incoming.Severity
	}
	conditions := make(map[string]struct{}, len(current.Conditions)+len(incoming.Conditions))
	for _, condition := range current.Conditions {
		if condition = strings.TrimSpace(condition); condition != "" {
			conditions[condition] = struct{}{}
		}
	}
	for _, condition := range incoming.Conditions {
		if condition = strings.TrimSpace(condition); condition != "" {
			conditions[condition] = struct{}{}
		}
	}
	current.Conditions = current.Conditions[:0]
	for condition := range conditions {
		current.Conditions = append(current.Conditions, condition)
	}
	sort.Strings(current.Conditions)
	unscored := make(map[string]struct{}, len(current.Unscored)+len(incoming.Unscored))
	for _, entry := range append(append([]string(nil), current.Unscored...), incoming.Unscored...) {
		if entry = strings.TrimSpace(entry); entry != "" {
			unscored[entry] = struct{}{}
		}
	}
	current.Unscored = nil
	for entry := range unscored {
		current.Unscored = append(current.Unscored, entry)
	}
	sort.Strings(current.Unscored)
	current.BreachActive = current.BreachActive || incoming.BreachActive
	current.SustainedBreach = current.SustainedBreach || incoming.SustainedBreach
	if incoming.BreachDurationSec > current.BreachDurationSec {
		current.BreachDurationSec = incoming.BreachDurationSec
	}
	if incoming.BreachStartedAt != nil && (current.BreachStartedAt == nil || incoming.BreachStartedAt.Before(*current.BreachStartedAt)) {
		startedAt := *incoming.BreachStartedAt
		current.BreachStartedAt = &startedAt
	}
	current.LastObservedAt = remoteArchiveLaterTime(current.LastObservedAt, incoming.LastObservedAt)
	current.LastTransitionAt = remoteArchiveLaterTime(current.LastTransitionAt, incoming.LastTransitionAt)
	return current
}

func remoteArchivePreferTelemetryStatus(candidate, current *TelemetryRunHealth) bool {
	candidateStatus, currentStatus := remoteArchiveTelemetryStatusRank(candidate.Status), remoteArchiveTelemetryStatusRank(current.Status)
	if candidateStatus != currentStatus {
		return candidateStatus > currentStatus
	}
	candidateSeverity, currentSeverity := remoteArchiveTelemetrySeverityRank(candidate.Severity), remoteArchiveTelemetrySeverityRank(current.Severity)
	if candidateSeverity != currentSeverity {
		return candidateSeverity > currentSeverity
	}
	return candidate.LastObservedAt.After(current.LastObservedAt)
}

func remoteArchiveTelemetryStatusRank(status string) int {
	// Unscored outranks healthy: an interval one source could not score is
	// not a pass.
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "breached":
		return 4
	case "degraded":
		return 3
	case "unscored":
		return 2
	case "healthy":
		return 1
	default:
		return 0
	}
}

func remoteArchiveTelemetrySeverityRank(severity string) int {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "danger":
		return 3
	case "warning":
		return 2
	case "healthy":
		return 1
	default:
		return 0
	}
}

func advanceRemoteArchiveSummaryCursor(cursor *remoteArchiveSummaryCursor, bundles []remoteArchiveBundle) (bool, error) {
	previousTimestamp := cursor.timestamp
	var next IntervalSummaryRecord
	if err := cursor.decoder.Decode(&next); err != nil {
		if err == io.EOF {
			_ = cursor.file.Close()
			expected := bundles[cursor.index].manifest.IntervalSummaryCount
			if cursor.decoded != expected {
				return false, fmt.Errorf("remote interval summary count for target %q is %d, manifest declares %d", bundles[cursor.index].target, cursor.decoded, expected)
			}
			return false, nil
		}
		return false, err
	}
	cursor.decoded++
	next.ByRegion = controllerApprovedIntervalRegion(next.ByRegion, cursor.region)
	nextTimestamp := next.Timestamp.UTC()
	if nextTimestamp.Before(previousTimestamp) {
		return false, fmt.Errorf("remote interval summaries for target %q are not time ordered", bundles[cursor.index].target)
	}
	cursor.record = next
	cursor.timestamp = nextTimestamp
	return true, nil
}

func controllerApprovedIntervalRegion(in map[string]*IntervalTransactionMetrics, region string) map[string]*IntervalTransactionMetrics {
	region = strings.TrimSpace(region)
	if region == "" || len(in) == 0 {
		return nil
	}
	out := make(map[string]*IntervalTransactionMetrics, 1)
	for _, metric := range in {
		mergeIntervalTransactionMetric(out, region, metric)
	}
	return out
}

// remoteArchiveRowExpectsSLA reports whether a generator row without SLA
// counts, from a bundle whose groups include one with an SLA criterion, is a
// missing count. A generator publishes one group's window at a time and the
// row lists every group it runs, so only the groups with work in the row
// produced it: the row is missing counts when one of them has a criterion
// before judging (a group with no SLA, or with only the Appium built-in that
// has not judged a transition yet, reports none), and a row in which no
// group did work and that has no attempts is an idle window, which a group
// with a criterion reports as 0/0. A row with no groups at all, or with
// attempts that no listed group shows (a generator that does not split its
// rows by group), keeps the bundle's answer.
func remoteArchiveRowExpectsSLA(record IntervalSummaryRecord, slaJudges map[string]*dsl.TransactionSLAJudge) bool {
	if len(record.Groups) == 0 {
		return true
	}
	groupDidWork := false
	for name, group := range record.Groups {
		if group == nil || group.Transactions+group.Errors <= 0 {
			continue
		}
		groupDidWork = true
		if slaJudges[strings.TrimSpace(name)].HasCriterionBeforeJudging() {
			return true
		}
	}
	return !groupDidWork && record.TotalTx+record.TotalErrors > 0
}

// remoteArchiveFleetIntervalMetrics recomputes interval evidence only while the
// source data stays inside the same explicit bounds used by archive analysis.
// This keeps finalization memory predictable. Returning exact=false is a normal
// outcome; callers preserve generator counts/rates and expose unavailable
// percentile quality instead of fabricating a weighted percentile.
type remoteArchiveSLACoverageHint struct {
	hasLegacyMissing bool
	hasAnyCovered    bool
	perWindow        []archiveWindowSLACoverage
	// noSLABefore is the number of leading windows that report no SLA: every
	// judge has only the Appium built-in, which gives the run an SLA from its
	// first judged sample on, as the engine's snapshots and local archives
	// do. It is the first covered window, or the first exact window holding
	// a judged sample when that is earlier. Zero otherwise.
	noSLABefore int64
}

type remoteArchiveFleetIntervalMetric struct {
	successes         int64
	errors            int64
	slaEligible       int64
	slaMissed         int64
	hasTransactionSLA bool
	notTimed          int64 // in the counts, in none of the times
	notTimedErrors    int64
	totalDurationMs   float64
	p50               float64
	p90               float64
	p95               float64
	p99               float64
	hasPercentiles    bool
	groups            map[string]*remoteArchiveFleetGroupMetric
	transactions      map[string]*intervalTransactionAccumulator
	phases            archiveRawPhaseSums
	// slaJudged: a judge judged a sample re-bucketed into this window (met,
	// missed or an excluded error).
	slaJudged bool
}

type remoteArchiveFleetGroupMetric struct {
	successes       int64
	errors          int64
	notTimed        int64
	notTimedErrors  int64
	totalDurationMs float64
	durations       []float64
	p50             float64
	p90             float64
	p95             float64
	p99             float64
	hasPercentiles  bool
}

type remoteArchiveFleetRawMetric struct {
	successes       int64
	errors          int64
	slaEligible     int64
	slaMissed       int64
	slaJudged       bool
	notTimed        int64
	notTimedErrors  int64
	totalDurationMs float64
	durations       []float64
	groups          map[string]*remoteArchiveFleetGroupMetric
	phases          archiveRawPhaseSums
}

func addRemoteArchiveFleetRawMetric(metric *remoteArchiveFleetRawMetric, transaction TransactionEvent) {
	addRemoteArchiveFleetRawMetricWithJudge(metric, transaction, nil)
}

func addRemoteArchiveFleetRawMetricWithJudge(metric *remoteArchiveFleetRawMetric, transaction TransactionEvent, judge *dsl.TransactionSLAJudge) {
	if metric == nil {
		return
	}
	if transaction.Success {
		metric.successes++
	} else {
		metric.errors++
	}
	notTimed := protocol.DeviceRowNotTimed(transaction.PropertyDimensions)
	if notTimed {
		metric.notTimed++
		if !transaction.Success {
			metric.notTimedErrors++
		}
	} else {
		metric.totalDurationMs += transaction.DurationMs
		metric.durations = append(metric.durations, transaction.DurationMs)
	}
	metric.phases.observe(transaction)
	if judge != nil {
		decision := judge.JudgeSample(transaction.BusinessTransaction, transaction.ActionName, transaction.Success, transaction.DurationMs, transaction.PropertyDimensions)
		switch decision.Judgement {
		case dsl.TransactionSLAMet:
			metric.slaEligible++
		case dsl.TransactionSLAMissed:
			metric.slaEligible++
			metric.slaMissed++
		}
		switch decision.Judgement {
		case dsl.TransactionSLAMet, dsl.TransactionSLAMissed, dsl.TransactionSLAExcludedError:
			metric.slaJudged = true
		}
	}
	groupName := strings.TrimSpace(transaction.Group)
	if groupName == "" {
		return
	}
	if metric.groups == nil {
		metric.groups = make(map[string]*remoteArchiveFleetGroupMetric)
	}
	group := metric.groups[groupName]
	if group == nil {
		group = &remoteArchiveFleetGroupMetric{}
		metric.groups[groupName] = group
	}
	if transaction.Success {
		group.successes++
	} else {
		group.errors++
	}
	if notTimed {
		group.notTimed++
		if !transaction.Success {
			group.notTimedErrors++
		}
		return
	}
	group.totalDurationMs += transaction.DurationMs
	group.durations = append(group.durations, transaction.DurationMs)
}

func mergeRemoteArchiveFleetRawMetric(interval *remoteArchiveFleetIntervalMetric, durations *[]float64, incoming remoteArchiveFleetRawMetric) {
	if interval == nil || durations == nil {
		return
	}
	interval.successes += incoming.successes
	interval.errors += incoming.errors
	interval.slaEligible += incoming.slaEligible
	interval.slaMissed += incoming.slaMissed
	interval.slaJudged = interval.slaJudged || incoming.slaJudged
	interval.notTimed += incoming.notTimed
	interval.notTimedErrors += incoming.notTimedErrors
	interval.totalDurationMs += incoming.totalDurationMs
	interval.phases.add(incoming.phases)
	*durations = append(*durations, incoming.durations...)
	if len(incoming.groups) == 0 {
		return
	}
	if interval.groups == nil {
		interval.groups = make(map[string]*remoteArchiveFleetGroupMetric)
	}
	for name, source := range incoming.groups {
		if source == nil {
			continue
		}
		group := interval.groups[name]
		if group == nil {
			group = &remoteArchiveFleetGroupMetric{}
			interval.groups[name] = group
		}
		group.successes += source.successes
		group.errors += source.errors
		group.notTimed += source.notTimed
		group.notTimedErrors += source.notTimedErrors
		group.totalDurationMs += source.totalDurationMs
		group.durations = append(group.durations, source.durations...)
	}
}

func remoteArchiveFleetIntervalMetrics(bundles []remoteArchiveBundle, windowEnds []time.Time, sourceWindows [][]remoteArchiveSourceWindow, completeWindows bool) ([]remoteArchiveFleetIntervalMetric, bool, error) {
	return remoteArchiveFleetIntervalMetricsWithManifest(bundles, windowEnds, sourceWindows, completeWindows, nil)
}

func remoteArchiveFleetIntervalMetricsWithManifest(bundles []remoteArchiveBundle, windowEnds []time.Time, sourceWindows [][]remoteArchiveSourceWindow, completeWindows bool, slaJudges map[string]*dsl.TransactionSLAJudge) ([]remoteArchiveFleetIntervalMetric, bool, error) {
	if !completeWindows || len(windowEnds) == 0 {
		return nil, false, nil
	}
	if len(sourceWindows) != len(bundles) {
		return nil, false, fmt.Errorf("remote archive source-window plan has %d targets, want %d", len(sourceWindows), len(bundles))
	}
	var totalBytes int64
	for _, bundle := range bundles {
		path := strings.TrimSpace(bundle.transactionsPath)
		if path == "" {
			return nil, false, nil
		}
		file, info, err := openArchiveArtifactForRead(filepath.Dir(path), filepath.Base(path))
		if err != nil {
			return nil, false, err
		}
		_ = file.Close()
		if info.Size() < 0 || totalBytes > maxArchiveAnalysisBytes-info.Size() {
			return nil, false, nil
		}
		totalBytes += info.Size()
	}

	intervals := make([]remoteArchiveFleetIntervalMetric, len(windowEnds))
	durations := make([][]float64, len(windowEnds))
	groupNames := make(map[string]struct{})
	transactionNames := make(map[string]struct{})
	transactionCount := 0
	for bundleIndex, bundle := range bundles {
		bundleMetrics := make([]remoteArchiveFleetRawMetric, len(intervals))
		bundleBusinessMetrics := make([]remoteArchiveFleetRawMetric, len(intervals))
		bundleTransactions := make([]map[string]*intervalTransactionAccumulator, len(intervals))
		bundleBusinessTransactions := make([]map[string]*intervalTransactionAccumulator, len(intervals))
		bundleHasBusinessTransactions := false
		path := bundle.transactionsPath
		file, _, err := openArchiveArtifactForRead(filepath.Dir(path), filepath.Base(path))
		if err != nil {
			return nil, false, err
		}
		decoder := json.NewDecoder(file)
		bundleTransactionCount := int64(0)
		for {
			var transaction TransactionEvent
			decodeErr := decoder.Decode(&transaction)
			if decodeErr == io.EOF {
				break
			}
			if decodeErr != nil {
				_ = file.Close()
				return nil, false, decodeErr
			}
			transactionCount++
			bundleTransactionCount++
			if transactionCount > maxArchiveAnalysisRecords {
				_ = file.Close()
				return nil, false, nil
			}
			windows := sourceWindows[bundleIndex]
			if len(windows) == 0 {
				_ = file.Close()
				return nil, false, fmt.Errorf("remote archive target %q has transactions but no interval summary windows", bundle.target)
			}
			sourceIndex := sort.Search(len(windows), func(index int) bool {
				return !transaction.Timestamp.After(windows[index].end)
			})
			if sourceIndex == len(windows) {
				sourceIndex = len(windows) - 1
			}
			index := windows[sourceIndex].fleetIndex
			if index < 0 || index >= len(intervals) {
				_ = file.Close()
				return nil, false, fmt.Errorf("remote archive target %q maps a source interval to invalid fleet window %d", bundle.target, index)
			}
			txJudge := slaJudges[strings.TrimSpace(transaction.Group)]
			addRemoteArchiveFleetRawMetricWithJudge(&bundleMetrics[index], transaction, txJudge)
			if transaction.BusinessTransaction {
				addRemoteArchiveFleetRawMetricWithJudge(&bundleBusinessMetrics[index], transaction, txJudge)
			}
			transactionName := intervalTransactionName(transaction.ActionName)
			if _, exists := transactionNames[transactionName]; !exists {
				if len(transactionNames) >= maxArchiveAnalysisDimensions {
					_ = file.Close()
					return nil, false, fmt.Errorf("remote archive exceeds %d distinct transaction names", maxArchiveAnalysisDimensions)
				}
				transactionNames[transactionName] = struct{}{}
			}
			addIntervalTransaction := func(metricsByInterval []map[string]*intervalTransactionAccumulator) {
				if metricsByInterval[index] == nil {
					metricsByInterval[index] = make(map[string]*intervalTransactionAccumulator)
				}
				metrics := metricsByInterval[index]
				transactionMetric := metrics[transactionName]
				if transactionMetric == nil {
					transactionMetric = &intervalTransactionAccumulator{sourceWindows: 1}
					metrics[transactionName] = transactionMetric
				}
				transactionMetric.count++
				if !transaction.Success {
					transactionMetric.errors++
				} else if windows[sourceIndex].seconds > 0 {
					transactionMetric.sourceTPS += 1 / windows[sourceIndex].seconds
				}
				if protocol.DeviceRowNotTimed(transaction.PropertyDimensions) {
					transactionMetric.notTimed++
				} else {
					transactionMetric.totalDurationMs += transaction.DurationMs
				}
				if transaction.BusinessTransaction && txJudge != nil && txJudge.HasTargetForSample(transaction.ActionName, transaction.PropertyDimensions) {
					transactionMetric.slaActive = true
					decision := txJudge.JudgeSample(transaction.BusinessTransaction, transaction.ActionName, transaction.Success, transaction.DurationMs, transaction.PropertyDimensions)
					switch decision.Judgement {
					case dsl.TransactionSLAMet:
						transactionMetric.slaEligible++
					case dsl.TransactionSLAMissed:
						transactionMetric.slaEligible++
						transactionMetric.slaMissed++
					}
				}
			}
			addIntervalTransaction(bundleTransactions)
			if transaction.BusinessTransaction {
				addIntervalTransaction(bundleBusinessTransactions)
				bundleHasBusinessTransactions = true
			}
			if groupName := strings.TrimSpace(transaction.Group); groupName != "" {
				if _, exists := groupNames[groupName]; !exists {
					if len(groupNames) >= maxArchiveAnalysisDimensions {
						_ = file.Close()
						return nil, false, fmt.Errorf("remote archive exceeds %d distinct transaction groups", maxArchiveAnalysisDimensions)
					}
					groupNames[groupName] = struct{}{}
				}
			}
		}
		if err := file.Close(); err != nil {
			return nil, false, err
		}
		if bundleTransactionCount != bundle.manifest.TransactionCount {
			return nil, false, fmt.Errorf("remote transaction count for target %q is %d, manifest declares %d", bundle.target, bundleTransactionCount, bundle.manifest.TransactionCount)
		}
		chosenTransactions := bundleTransactions
		chosenMetrics := bundleMetrics
		if bundleHasBusinessTransactions {
			chosenTransactions = bundleBusinessTransactions
			chosenMetrics = bundleBusinessMetrics
		}
		for intervalIndex, metrics := range chosenMetrics {
			mergeRemoteArchiveFleetRawMetric(&intervals[intervalIndex], &durations[intervalIndex], metrics)
		}
		for intervalIndex, metrics := range chosenTransactions {
			if len(metrics) == 0 {
				continue
			}
			if intervals[intervalIndex].transactions == nil {
				intervals[intervalIndex].transactions = make(map[string]*intervalTransactionAccumulator)
			}
			for name, incoming := range metrics {
				current := intervals[intervalIndex].transactions[name]
				if current == nil {
					current = &intervalTransactionAccumulator{}
					intervals[intervalIndex].transactions[name] = current
				}
				current.count += incoming.count
				current.errors += incoming.errors
				current.notTimed += incoming.notTimed
				current.totalDurationMs += incoming.totalDurationMs
				current.sourceTPS += incoming.sourceTPS
				current.sourceWindows += incoming.sourceWindows
				if incoming.slaActive {
					current.slaActive = true
					current.slaEligible += incoming.slaEligible
					current.slaMissed += incoming.slaMissed
					intervals[intervalIndex].hasTransactionSLA = true
				}
			}
		}
	}
	for index, values := range durations {
		if len(values) > 0 {
			sort.Float64s(values)
			intervals[index].p50 = percentileFromSortedSamples(values, 0.50)
			intervals[index].p90 = percentileFromSortedSamples(values, 0.90)
			intervals[index].p95 = percentileFromSortedSamples(values, 0.95)
			intervals[index].p99 = percentileFromSortedSamples(values, 0.99)
			intervals[index].hasPercentiles = true
		}
		for _, group := range intervals[index].groups {
			if len(group.durations) == 0 {
				continue
			}
			sort.Float64s(group.durations)
			group.p50 = percentileFromSortedSamples(group.durations, 0.50)
			group.p90 = percentileFromSortedSamples(group.durations, 0.90)
			group.p95 = percentileFromSortedSamples(group.durations, 0.95)
			group.p99 = percentileFromSortedSamples(group.durations, 0.99)
			group.hasPercentiles = true
			group.durations = nil
		}
	}
	return intervals, true, nil
}

func writeRemoteArchiveFleetSummaries(destinationPath, provisionalPath string, intervals []remoteArchiveFleetIntervalMetric, exact bool, targetHistory []remoteArchiveTargetSnapshot, budgets ...*archiveOutputBudget) (count int64, err error) {
	return writeRemoteArchiveFleetSummariesWithManifest(destinationPath, provisionalPath, intervals, exact, targetHistory, nil, nil, budgets...)
}

func writeRemoteArchiveFleetSummariesWithManifest(destinationPath, provisionalPath string, intervals []remoteArchiveFleetIntervalMetric, exact bool, targetHistory []remoteArchiveTargetSnapshot, slaJudges map[string]*dsl.TransactionSLAJudge, coverageHint *remoteArchiveSLACoverageHint, budgets ...*archiveOutputBudget) (count int64, err error) {
	outputBudget, err := mergeBudget(filepath.Dir(destinationPath), budgets)
	if err != nil {
		return 0, err
	}
	if len(budgets) == 0 {
		defer outputBudget.close()
	}
	var phaseCoverage archiveFleetPhaseCoverage
	var slaCoverage bool
	if exact {
		scan, _, err := openArchiveArtifactForRead(filepath.Dir(provisionalPath), filepath.Base(provisionalPath))
		if err != nil {
			return 0, err
		}
		phaseCoverage, err = scanArchiveFleetPhaseCoverage(json.NewDecoder(scan))
		_ = scan.Close()
		if err != nil {
			return 0, err
		}
		if coverageHint == nil && len(slaJudges) > 0 {
			scanSLA, _, err := openArchiveArtifactForRead(filepath.Dir(provisionalPath), filepath.Base(provisionalPath))
			if err != nil {
				return 0, err
			}
			slaCoverage, err = scanArchiveFleetSLACoverage(json.NewDecoder(scanSLA))
			_ = scanSLA.Close()
			if err != nil {
				return 0, err
			}
		}
	}
	if coverageHint != nil && len(slaJudges) > 0 && !coverageHint.hasLegacyMissing && coverageHint.hasAnyCovered {
		slaCoverage = true
	}
	source, _, err := openArchiveArtifactForRead(filepath.Dir(provisionalPath), filepath.Base(provisionalPath))
	if err != nil {
		return 0, err
	}
	defer source.Close()
	destination, err := createArchiveArtifactExclusive(filepath.Dir(destinationPath), filepath.Base(destinationPath), 0o644, false)
	if err != nil {
		return 0, err
	}
	defer func() {
		if closeErr := destination.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	decoder := json.NewDecoder(source)
	output := newArchiveMergeOutput(destination, outputBudget)
	encoder := json.NewEncoder(output)
	var sourceCumulativeTx, exactCumulativeTx, exactCumulativeErrors int64
	var previousTimestamp time.Time
	for {
		var record IntervalSummaryRecord
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				break
			}
			return count, err
		}
		if exact && int(count) < len(intervals) {
			interval := intervals[count]
			sourceWindowTx := record.TotalTx - sourceCumulativeTx
			sourceCumulativeTx = record.TotalTx

			// Preserve the generator's effective rate window when it is knowable
			// from its success count and TPS. This retains the generator-side clamp
			// for short terminal remainders while replacing the count with the exact
			// raw transaction count. Timestamp distance and the declared cadence are
			// bounded fallbacks for zero-count or legacy source rows.
			windowSeconds := remoteArchiveSummaryCadence.Seconds()
			if sourceWindowTx > 0 && record.TPS > 0 {
				windowSeconds = float64(sourceWindowTx) / record.TPS
			} else if !previousTimestamp.IsZero() {
				if seconds := record.Timestamp.Sub(previousTimestamp).Seconds(); seconds > 0 {
					windowSeconds = seconds
				}
			}
			if windowSeconds <= 0 {
				windowSeconds = remoteArchiveSummaryCadence.Seconds()
			}

			exactCumulativeTx += interval.successes
			exactCumulativeErrors += interval.errors
			record.TotalTx = exactCumulativeTx
			record.TotalErrors = exactCumulativeErrors
			record.TPS = float64(interval.successes) / windowSeconds
			attempts := interval.successes + interval.errors
			intervalAttempts := attempts
			record.IntervalAttempts = &intervalAttempts
			record.NotTimed, record.NotTimedErrors = interval.notTimed, interval.notTimedErrors
			timed := engine.TimedCount(attempts, interval.notTimed)
			if attempts > 0 {
				record.ErrorPct = float64(interval.errors) / float64(attempts) * 100
			} else {
				record.ErrorPct = 0
			}
			if timed > 0 {
				record.AvgResponseMs = interval.totalDurationMs / float64(timed)
			} else {
				record.AvgResponseMs = 0
			}
			interval.phases.applyExact(&record, timed, phaseCoverage)
			if interval.hasPercentiles {
				record.P50Ms = interval.p50
				record.P90Ms = interval.p90
				record.P95Ms = interval.p95
				record.P99Ms = interval.p99
				record.PercentileQuality = archivePercentileQualityRecomputed
			} else {
				record.P50Ms, record.P90Ms, record.P95Ms, record.P99Ms = 0, 0, 0, 0
				record.PercentileQuality = archivePercentileQualityUnavailable
			}
			if record.TargetTPS > 0 {
				record.ThroughputGapPct, record.ThroughputTargetMissed = throughputGap(record.TPS, record.TargetTPS)
			}
			record.Groups = recomputeRemoteArchiveSummaryGroups(record.Groups, interval.groups, windowSeconds)
			record.Transactions = intervalTransactionsFromAccumulators(interval.transactions, windowSeconds)
			windowCovered := slaCoverage && len(slaJudges) > 0
			if coverageHint != nil && int(count) < len(coverageHint.perWindow) {
				windowCovered = windowCovered && (coverageHint.hasAnyCovered || coverageHint.perWindow[count] == archiveWindowSLACovered || interval.hasTransactionSLA)
			}
			if coverageHint != nil && count < coverageHint.noSLABefore {
				windowCovered = false
			}
			if windowCovered {
				eligible, missed := interval.slaEligible, interval.slaMissed
				record.SLAEligible = &eligible
				record.SLAMissed = &missed
			} else {
				record.SLAEligible = nil
				record.SLAMissed = nil
				clearIntervalTransactionSLACounts(record.Transactions)
			}
		} else if coverageHint != nil && (coverageHint.hasLegacyMissing || count < coverageHint.noSLABefore) {
			record.SLAEligible = nil
			record.SLAMissed = nil
			clearIntervalTransactionSLACounts(record.Transactions)
		} else if slaCoverage && coverageHint != nil && coverageHint.hasAnyCovered && record.SLAEligible == nil {
			zeroEligible, zeroMissed := int64(0), int64(0)
			record.SLAEligible = &zeroEligible
			record.SLAMissed = &zeroMissed
		}
		applyRemoteArchiveTargetSnapshot(&record, targetHistory)
		if err := encoder.Encode(record); err != nil {
			return count, err
		}
		previousTimestamp = record.Timestamp
		count++
	}
	if err := output.Flush(); err != nil {
		return count, err
	}
	if err := destination.Sync(); err != nil {
		return count, err
	}
	return count, nil
}

func applyRemoteArchiveTargetSnapshot(record *IntervalSummaryRecord, snapshots []remoteArchiveTargetSnapshot) {
	if record == nil || record.Timestamp.IsZero() || len(snapshots) == 0 {
		return
	}
	index := sort.Search(len(snapshots), func(index int) bool {
		return !snapshots[index].timestamp.Before(record.Timestamp)
	})
	best := -1
	bestDistance := time.Duration(1<<63 - 1)
	for _, candidate := range []int{index - 1, index} {
		if candidate < 0 || candidate >= len(snapshots) {
			continue
		}
		distance := snapshots[candidate].timestamp.Sub(record.Timestamp)
		if distance < 0 {
			distance = -distance
			// A span covers every row up to its end.
			if until := snapshots[candidate].until; !until.IsZero() {
				distance = max(record.Timestamp.Sub(until), 0)
			}
		}
		if distance < bestDistance {
			best, bestDistance = candidate, distance
		}
	}
	// The controller and generator both stamp the same accepted batch window.
	// A tolerance only accommodates sub-cadence clock skew and the 1ns terminal
	// ordering adjustment; it must not carry a target across a missing history
	// interval or invent a constant target timeline.
	if best < 0 || bestDistance > remoteArchiveSummaryMaxClockSkew {
		return
	}
	snapshot := snapshots[best]
	if snapshot.telemetry != nil {
		archived := record.Telemetry
		record.Telemetry = archivedTelemetryHealth(snapshot.telemetry)
		record.Telemetry.DroppedResultsAvailable = snapshot.telemetry.DroppedResultsAvailable && snapshot.telemetry.DroppedResults >= 0
		// A complete controller cohort supplies independent counter evidence.
		// Metadata-only snapshots must not erase known archive measurements,
		// and a skew-tolerant match must not erase a higher observed loss peak.
		if archived != nil {
			record.Telemetry.DroppedResultsAvailable = record.Telemetry.DroppedResultsAvailable || (archived.DroppedResultsAvailable && archived.DroppedResults >= 0)
			record.Telemetry.DroppedResults = max(record.Telemetry.DroppedResults, archived.DroppedResults)
		}
	}
	if snapshot.telemetryStatus != nil {
		record.TelemetryStatus = cloneTelemetryRunHealth(snapshot.telemetryStatus)
	}
	if record.ActiveRuntimeSeconds == nil && snapshot.activeRuntimeSeconds > 0 {
		active := snapshot.activeRuntimeSeconds
		if !snapshot.until.IsZero() {
			// A span is of rows that were all paused or all running, so its
			// clock either stood still or ran with the rows' own.
			active = min(active+max(record.Timestamp.Sub(snapshot.timestamp).Seconds(), 0), snapshot.activeRuntimeUntil)
		}
		record.ActiveRuntimeSeconds = &active
	}
	record.TargetTPS = snapshot.targetTPS
	record.ThroughputGapPct, record.ThroughputTargetMissed = throughputGap(record.TPS, record.TargetTPS)
	if record.Groups == nil && len(snapshot.groups) > 0 {
		record.Groups = make(map[string]*GroupLiveMetrics, len(snapshot.groups))
	}
	for name, group := range record.Groups {
		if group == nil {
			continue
		}
		group.TargetTPS = snapshot.groups[name]
		group.ThroughputGapPct, group.ThroughputTargetMissed = throughputGap(group.TPS, group.TargetTPS)
	}
	for name, targetTPS := range snapshot.groups {
		if record.Groups[name] != nil {
			continue
		}
		gap, missed := throughputGap(0, targetTPS)
		record.Groups[name] = &GroupLiveMetrics{
			Name: name, TargetTPS: targetTPS, ThroughputGapPct: gap, ThroughputTargetMissed: missed,
			PercentileQuality: archivePercentileQualityUnavailable,
		}
	}
}

func recomputeRemoteArchiveSummaryGroups(
	groups map[string]*GroupLiveMetrics,
	exact map[string]*remoteArchiveFleetGroupMetric,
	windowSeconds float64,
) map[string]*GroupLiveMetrics {
	if len(exact) == 0 {
		return groups
	}
	if groups == nil {
		groups = make(map[string]*GroupLiveMetrics, len(exact))
	}
	for name, interval := range exact {
		if interval == nil {
			continue
		}
		group := groups[name]
		if group == nil {
			group = &GroupLiveMetrics{Name: name}
			groups[name] = group
		}
		group.Transactions = interval.successes
		group.Errors = interval.errors
		if windowSeconds > 0 {
			group.TPS = float64(interval.successes) / windowSeconds
		} else {
			group.TPS = 0
		}
		group.NotTimed, group.NotTimedErrors = interval.notTimed, interval.notTimedErrors
		if timed := engine.TimedCount(interval.successes+interval.errors, interval.notTimed); timed > 0 {
			group.AvgResponseMs = interval.totalDurationMs / float64(timed)
		} else {
			group.AvgResponseMs = 0
		}
		if interval.hasPercentiles {
			group.P50Ms = interval.p50
			group.P90Ms = interval.p90
			group.P95Ms = interval.p95
			group.P99Ms = interval.p99
			group.PercentileQuality = archivePercentileQualityRecomputed
		} else {
			group.P50Ms, group.P90Ms, group.P95Ms, group.P99Ms = 0, 0, 0, 0
			group.PercentileQuality = archivePercentileQualityUnavailable
		}
		if group.TargetTPS > 0 {
			group.ThroughputGapPct, group.ThroughputTargetMissed = throughputGap(group.TPS, group.TargetTPS)
		}
	}
	if len(groups) == 0 {
		return nil
	}
	return groups
}

func mergeRemoteArchiveDataset(
	destinationPath string,
	bundles []remoteArchiveBundle,
	kind string,
	sourcePath func(remoteArchiveBundle) string,
	expectedCount func(remoteArchiveBundle) int64,
	budgets ...*archiveOutputBudget,
) error {
	return mergeRemoteArchiveDatasetWith(destinationPath, bundles, kind, sourcePath, expectedCount, nil, budgets...)
}

// stampRemoteResourceGenerator names the generator that took a resource
// sample, so per-generator evidence survives the fleet merge. A row that
// already names its generator keeps it.
func stampRemoteResourceGenerator(bundle remoteArchiveBundle, line []byte) ([]byte, error) {
	var row map[string]json.RawMessage
	if err := json.Unmarshal(line, &row); err != nil {
		return nil, err
	}
	if _, ok := row["generator"]; ok || strings.TrimSpace(bundle.target) == "" {
		return line, nil
	}
	target, err := json.Marshal(bundle.target)
	if err != nil {
		return nil, err
	}
	row["generator"] = target
	return json.Marshal(row)
}

// mergeRemoteArchiveDatasetWith is mergeRemoteArchiveDataset with an optional
// per-record transform.
func mergeRemoteArchiveDatasetWith(
	destinationPath string,
	bundles []remoteArchiveBundle,
	kind string,
	sourcePath func(remoteArchiveBundle) string,
	expectedCount func(remoteArchiveBundle) int64,
	transform func(remoteArchiveBundle, []byte) ([]byte, error),
	budgets ...*archiveOutputBudget,
) (err error) {
	outputBudget, err := mergeBudget(filepath.Dir(destinationPath), budgets)
	if err != nil {
		return err
	}
	if len(budgets) == 0 {
		defer outputBudget.close()
	}
	destination, err := createArchiveArtifactExclusive(filepath.Dir(destinationPath), filepath.Base(destinationPath), 0o644, false)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := destination.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	output := newArchiveMergeOutput(destination, outputBudget)
	for _, bundle := range bundles {
		path := sourcePath(bundle)
		source, _, openErr := openArchiveArtifactForRead(filepath.Dir(path), filepath.Base(path))
		if openErr != nil {
			return openErr
		}
		scanner := newArchiveJSONLScanner(source)
		var count int64
		for scanner.Scan() {
			line := scanner.Bytes()
			var object struct{}
			if decodeErr := json.Unmarshal(line, &object); decodeErr != nil {
				_ = source.Close()
				return fmt.Errorf("decode remote %s record for target %q: %w", kind, bundle.target, decodeErr)
			}
			if transform != nil {
				transformed, transformErr := transform(bundle, line)
				if transformErr != nil {
					_ = source.Close()
					return fmt.Errorf("decode remote %s record for target %q: %w", kind, bundle.target, transformErr)
				}
				line = transformed
			}
			if _, writeErr := output.Write(line); writeErr != nil {
				_ = source.Close()
				return writeErr
			}
			if _, writeErr := output.Write([]byte{'\n'}); writeErr != nil {
				_ = source.Close()
				return writeErr
			}
			count++
		}
		if scanErr := scanner.Err(); scanErr != nil {
			_ = source.Close()
			return fmt.Errorf("scan remote %s records for target %q: %w", kind, bundle.target, scanErr)
		}
		if closeErr := source.Close(); closeErr != nil {
			return closeErr
		}
		expected := expectedCount(bundle)
		if count != expected {
			return fmt.Errorf("remote %s count for target %q is %d, manifest declares %d", kind, bundle.target, count, expected)
		}
	}
	if err := output.Flush(); err != nil {
		return err
	}
	return destination.Sync()
}

// writeDistributedProviderLookups archives the controller's lookup outcomes.
// Like the capture evidence, they live with the run's monitoring artifacts.
func writeDistributedProviderLookups(root string, manifest *RunArchiveManifest, tr *TestRunner, test *ManagedTest, budgets ...*archiveOutputBudget) error {
	if manifest == nil || test == nil || test.ELKCapture == nil && test.DynatraceCapture == nil {
		return nil
	}
	outputBudget, err := mergeBudget(root, budgets)
	if err != nil {
		return err
	}
	if len(budgets) == 0 {
		defer outputBudget.close()
	}
	var artifacts *runArtifacts
	if tr != nil {
		tr.mu.RLock()
		artifacts = test.elkArtifacts
		tr.mu.RUnlock()
	} else {
		artifacts = test.elkArtifacts
	}
	var records []ProviderLookupRecord
	truncated := false
	if artifacts != nil {
		artifacts.stopMonitoring()
		artifacts.lookupMu.Lock()
		records = append(records, artifacts.providerLookups...)
		truncated = artifacts.providerLookupsTruncated
		artifacts.lookupMu.Unlock()
	}
	manifest.ProviderLookupsFile = providerLookupsFileName
	manifest.ProviderLookupsTruncated = truncated
	return writeArchiveMergeJSONL(filepath.Join(root, manifest.ProviderLookupsFile), outputBudget, func(encoder *json.Encoder) error {
		for _, record := range records {
			if err := encoder.Encode(record); err != nil {
				return err
			}
			manifest.ProviderLookupCount++
		}
		return nil
	})
}
