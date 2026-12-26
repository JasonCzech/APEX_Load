package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	archiveFinalizationAttemptTimeout = 30 * time.Minute
	archiveFinalizationRetryInterval  = time.Minute
)

// archiveFinalizationOutbox is intentionally an optional storage extension so
// lightweight test/custom stores continue to work. The production SQLite store
// implements it; whenever it is available, publication cannot begin until the
// durable intent has committed.
type archiveFinalizationOutbox interface {
	SaveArchiveFinalizationJob(job *storage.ArchiveFinalizationJob) error
	GetArchiveFinalizationJob(testID string) (*storage.ArchiveFinalizationJob, error)
	ListArchiveFinalizationJobs(limit int) ([]*storage.ArchiveFinalizationJob, error)
	UpdateArchiveFinalizationRecordIfToken(testID string, intentToken string, record *storage.RunArchiveRecord) (bool, error)
	CompleteArchiveFinalization(testID string, intentToken string, refreshToken string, record *storage.RunArchiveRecord) (bool, error)
	MarkArchiveFinalizationJobFailedIfToken(testID string, intentToken string, finalizationErr error, updatedAt time.Time) error
	DeleteArchiveFinalizationJob(testID string) error
}

type archiveRefreshOutbox interface {
	BumpArchiveRefreshJob(testID string) (*storage.ArchiveRefreshJob, error)
	GetArchiveRefreshJob(testID string) (*storage.ArchiveRefreshJob, error)
	ListArchiveRefreshJobs(limit int) ([]*storage.ArchiveRefreshJob, error)
	DeleteArchiveRefreshJob(testID string) error
	DeleteArchiveRefreshJobIfToken(testID string, intentToken string) (bool, error)
	RebindArchiveRefreshToFinalization(testID string, refreshToken string) (*storage.ArchiveFinalizationJob, bool, error)
}

func (tr *TestRunner) archiveFinalizationOutbox() archiveFinalizationOutbox {
	if tr == nil || tr.archiveStore == nil {
		return nil
	}
	outbox, _ := tr.archiveStore.(archiveFinalizationOutbox)
	return outbox
}

func (tr *TestRunner) archiveRefreshOutbox() archiveRefreshOutbox {
	if tr == nil || tr.archiveStore == nil {
		return nil
	}
	outbox, _ := tr.archiveStore.(archiveRefreshOutbox)
	return outbox
}

// finalizeRunArchiveDurably publishes an already committed local archive and
// catalogs it. Publication is fenced against deletion, and the production
// store records the durable intent before adjunct generation or object I/O.
func (tr *TestRunner) finalizeRunArchiveDurably(ctx context.Context, test *ManagedTest, record *storage.RunArchiveRecord, persistArtifacts bool) error {
	if tr == nil || test == nil || record == nil {
		return nil
	}
	unlock := tr.lockArchiveCommitFence(test.ID)
	defer unlock()
	return tr.finalizeRunArchiveDurablyUnderFence(ctx, test, record, persistArtifacts)
}

func (tr *TestRunner) finalizeRunArchiveDurablyUnderFence(ctx context.Context, test *ManagedTest, record *storage.RunArchiveRecord, persistArtifacts bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !tr.isExecutionLeader() {
		return errNotExecutionLeader
	}
	ctx, cancelOperation := tr.archiveOperationContext(ctx)
	defer cancelOperation()
	if err := ctx.Err(); err != nil {
		return err
	}
	releaseSource, err := lockArchivePublicationSourceInRoot(ctx, tr.runnerArchiveRoot(), test.ID)
	if err != nil {
		return err
	}
	defer releaseSource()

	recordCopy := *record
	job := &storage.ArchiveFinalizationJob{
		TestID:           strings.TrimSpace(test.ID),
		ProjectID:        normalizeProjectID(test.ProjectID),
		ArchiveRecord:    recordCopy,
		PersistArtifacts: persistArtifacts,
	}
	if job.TestID == "" {
		return fmt.Errorf("archive finalization test id is required")
	}
	if job.ArchiveRecord.TestID == "" {
		job.ArchiveRecord.TestID = job.TestID
	}
	if job.ArchiveRecord.TestID != job.TestID {
		return fmt.Errorf("archive record test id %q does not match test %q", job.ArchiveRecord.TestID, job.TestID)
	}

	outbox := tr.archiveFinalizationOutbox()
	if outbox != nil {
		completed, err := tr.prepareProducerArchiveIntent(outbox, job)
		if err != nil {
			return fmt.Errorf("save archive finalization intent: %w", err)
		}
		if completed {
			// The producer's timestamps are not proof of the published term. An
			// adoption may retain the same UUID and timestamps, so verify the
			// actual catalog manifest before treating a retry as completed.
			identity, err := tr.inspectCompletedProducerArchive(ctx, job, test)
			if err != nil {
				return err
			}
			*record = job.ArchiveRecord
			tr.attachFinalizedRunArchive(job.TestID, record, identity)
			return nil
		}
	}
	defer func() { *record = job.ArchiveRecord }()
	if err := tr.processArchiveFinalizationJobUnderSourceFence(ctx, job, test); err != nil {
		if !errors.Is(err, errMonitoringPending) {
			tr.markArchiveFinalizationFailed(job.TestID, job.IntentToken, err)
		}
		return err
	}
	return nil
}

// Read the catalog before the durable row so a term change during materialization
// cannot be hidden by an older caller-owned snapshot.
func (tr *TestRunner) inspectCompletedProducerArchive(ctx context.Context, job *storage.ArchiveFinalizationJob, test *ManagedTest) (*storage.ArchiveFinalizationRunIdentity, error) {
	lease, err := acquireArchiveMaterialized(ctx, &job.ArchiveRecord)
	if err != nil {
		return nil, fmt.Errorf("materialize completed archive: %w", err)
	}
	defer lease.Release()
	var data []byte
	if archiveRecordBackend(&job.ArchiveRecord) == archiveBackendFilesystem {
		data, err = readFinalizationLocalManifest(ctx, &job.ArchiveRecord)
	} else {
		// Object readers may live in a private root deliberately disjoint from
		// publication staging. The held materialization lease owns these paths.
		var root *os.Root
		root, err = openArchiveDirectoryNoSymlink(job.ArchiveRecord.ArchivePath)
		if err == nil {
			defer root.Close()
			data, _, err = readArchiveFileAtRootLimitedContext(ctx, root, runArchiveManifestFileName, maxArchiveManifestDownloadBytes)
		}
	}
	if err != nil {
		return nil, err
	}
	var durable *storage.TestRecord
	if tr.testStore != nil {
		durable, err = tr.testStore.GetTest(job.TestID)
		if err != nil {
			return nil, err
		}
	} else {
		tr.mu.RLock()
		durable = buildManagedTestRecord(test)
		tr.mu.RUnlock()
	}
	return tr.validateArchiveFinalizationIdentity(job, &job.ArchiveRecord, durable, data)
}

// processArchiveFinalizationJob is used by the startup/leader retry worker.
// The durable test row is checked under the same local fence as deletion before
// any publication side effects. A test deleted while the controller was down is
// cancellation, not a permanently failing job.
func (tr *TestRunner) processArchiveFinalizationJob(ctx context.Context, job *storage.ArchiveFinalizationJob) error {
	if tr == nil || job == nil || strings.TrimSpace(job.TestID) == "" {
		return nil
	}
	unlock := tr.lockArchiveCommitFence(job.TestID)
	defer unlock()
	if !tr.isExecutionLeader() {
		return errNotExecutionLeader
	}
	ctx, cancelOperation := tr.archiveOperationContext(ctx)
	defer cancelOperation()
	outbox := tr.archiveFinalizationOutbox()
	if outbox != nil {
		current, err := outbox.GetArchiveFinalizationJob(job.TestID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reload archive finalization intent: %w", err)
		}
		if current == nil || current.IntentToken != job.IntentToken {
			return nil
		}
		// Keep the caller-owned job synchronized. Producer finalization copies its
		// ArchiveRecord back to the live run after this method returns.
		*job = *current
	}
	return tr.abandonFailedDeviceRetentionPublication(job, tr.processArchiveFinalizationJobUnderFence(ctx, job, nil))
}

func (tr *TestRunner) processArchiveFinalizationJobUnderFence(ctx context.Context, job *storage.ArchiveFinalizationJob, test *ManagedTest) error {
	if job == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ownRoot := tr.runnerArchiveRoot()
	sourceRoot := ownRoot
	if strings.TrimSpace(job.ArchiveRecord.ArchivePath) != "" {
		sourceRoot = archiveSlotRootForPath(job.ArchiveRecord.ArchivePath)
	}
	foreignRoot := sourceRoot != ownRoot
	skip := func() error {
		if test != nil {
			return errNotExecutionLeader
		}
		return nil
	}
	// Every controller lists every job, and taking a root's source fence
	// creates that root. A job this controller may not process is left before
	// its fence is taken, so a pass never makes another slot's directories on
	// this controller's volume (round 3, M1) and never waits on a fence for a
	// job that is not its own: with scale-out every job is gated here, wherever
	// its source is, so a slot's next holder does not queue behind the
	// primary's upload of a run adopted from that slot (round 4, L-1). The gate
	// is applied again under the fence. A job in another root whose row cannot
	// be read takes that root's fence only if the root exists (L-4).
	rowRead := false
	if tr.testStore != nil && (foreignRoot || tr.scaleOutEnabled) {
		if row, err := tr.testStore.GetTest(job.TestID); err == nil && row != nil {
			rowRead = true
			if allowed, _ := tr.archiveFinalizationJobGate(ctx, job, row); !allowed {
				return skip()
			}
		}
	}
	// With scale-out a busy source waits a second and is then left for the
	// next pass, as collection does: its holder can be a frozen worker whose
	// term has ended, or the primary uploading an adopted run (L-1).
	lockCtx, lockCancel := ctx, context.CancelFunc(func() {})
	if tr.scaleOutEnabled {
		lockCtx, lockCancel = context.WithTimeout(ctx, time.Second)
	}
	var release func()
	var err error
	if foreignRoot && !rowRead {
		release, err = lockArchivePublicationSourceInExistingRoot(lockCtx, sourceRoot, job.TestID)
	} else {
		release, err = lockArchivePublicationSourceInRoot(lockCtx, sourceRoot, job.TestID)
	}
	lockCancel()
	if foreignRoot && !rowRead && errors.Is(err, os.ErrNotExist) {
		return skip()
	}
	if tr.scaleOutEnabled && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		// The lock wait reports its deadline from the clock, so it can expire
		// just before the caller's own timer: that is the caller's expiry.
		if deadline, ok := ctx.Deadline(); ok && !deadline.After(time.Now()) {
			return context.DeadlineExceeded
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	return tr.processArchiveFinalizationJobUnderSourceFence(ctx, job, test)
}

func (tr *TestRunner) processArchiveFinalizationJobUnderSourceFence(ctx context.Context, job *storage.ArchiveFinalizationJob, test *ManagedTest) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if job == nil {
		return nil
	}
	job.TestID = strings.TrimSpace(job.TestID)
	if job.TestID == "" {
		return fmt.Errorf("archive finalization test id is required")
	}
	outbox := tr.archiveFinalizationOutbox()
	if outbox != nil {
		if strings.TrimSpace(job.IntentToken) == "" {
			return fmt.Errorf("archive finalization intent %s has no opaque token", job.TestID)
		}
		current, err := outbox.GetArchiveFinalizationJob(job.TestID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reload archive finalization intent under fence: %w", err)
		}
		if current == nil || current.IntentToken != job.IntentToken {
			return nil
		}
		// Keep the producer-owned job synchronized so its finalized record (trust
		// anchor and immutable object URI) is copied back to the live run.
		*job = *current
	}
	// A refresh made only to delete expired device files changes nothing
	// else: no adjunct is written again.
	retentionOnly, err := tr.deviceRetentionOnlyRefresh(job.RefreshToken)
	if err != nil {
		return err
	}
	if retentionOnly {
		job.PersistArtifacts = false
	}

	// The database is authoritative even if this replica still has a stale
	// ManagedTest pointer. This check also lets a deletion transaction convert
	// the job to cleanup without a retry worker resurrecting the catalog row.
	var durableTest *storage.TestRecord
	if tr.testStore != nil {
		var err error
		durableTest, err = tr.testStore.GetTest(job.TestID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && durableTest == nil) {
			if err := tr.cancelArchiveFinalizationJob(job.TestID); err != nil {
				return err
			}
			if retentionOnly {
				tr.forgetDeviceRetentionOnlyRefresh(job.RefreshToken)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("load test for archive finalization: %w", err)
		}
		if normalizeProjectID(durableTest.ProjectID) != normalizeProjectID(job.ProjectID) {
			return fmt.Errorf("archive finalization project %q does not match test project %q", job.ProjectID, durableTest.ProjectID)
		}
		allowed, adopt := tr.archiveFinalizationJobGate(ctx, job, durableTest)
		if !allowed {
			if test != nil {
				return errNotExecutionLeader
			}
			return nil
		}
		if adopt {
			// The run moves onto slot 0 before anything here waits on it
			// (round 3, L3): slot 0 polls the direct monitor jobs only of its
			// own runs and of closed ones, and accepts collector batches only
			// of its own runs, so the monitoring of a dead worker's run still
			// in its window stays pending until the run is the primary's.
			if adopted, err := tr.adoptWorkerArchiveRunForFinalization(job.TestID); err != nil || !adopted {
				return err
			}
		}
		if !isTerminalTestStatus(durableTest.Status) {
			return fmt.Errorf("test %s is not durably terminal yet", job.TestID)
		}
		// Use the durable row as a fallback, then prefer a deep in-memory snapshot
		// captured under tr.mu. Producer finalization passes the live ManagedTest
		// pointer; reading its maps/slices while pause/stop/metrics mutate it races.
		test = managedTestFromRecord(durableTest)
	} else if tr.runnerExecutionSlot() != 0 {
		return nil
	}
	test = tr.preferredArchiveFinalizationTestSnapshot(job.TestID, durableTest, test)
	if test == nil {
		return fmt.Errorf("test %s is unavailable for archive finalization", job.TestID)
	}

	if err := tr.ensureRunMonitorFinalization(test.ProjectID, test.ID); err != nil {
		return err
	}

	if recovered, err := tr.recoverUploadedArchiveWithoutSource(ctx, job, durableTest); recovered || err != nil {
		return err
	}

	if retentionOnly {
		if err := tr.admitDeviceRetentionPublication(ctx, job.TestID); err != nil {
			return err
		}
	}

	var finalizationIdentity *storage.ArchiveFinalizationRunIdentity
	var finalManifest *RunArchiveManifest
	snapshotCompletedAt := job.ArchiveRecord.CompletedAt
	if _, fenced := tr.archiveStore.(incarnationArchiveFinalizationStore); fenced && outbox != nil && durableTest != nil {
		inspection, err := tr.inspectArchiveFinalizationSource(ctx, job, durableTest, true)
		if err != nil {
			return err
		}
		finalizationIdentity = inspection.identity
		finalizationIdentity.AnnounceNothing = retentionOnly
		snapshotCompletedAt = inspection.executionCompletedAt
		if err := tr.bindArchiveFinalizationLease(finalizationIdentity); err != nil {
			return err
		}
	}
	snapshotRetryNeeded := false
	var snapshotErr error
	if !retentionOnly {
		snapshotCtx, cancelSnapshot := context.WithTimeout(ctx, importedDashboardSnapshotTimeout)
		snapshotErr = tr.captureImportedDashboardSnapshotAttempt(snapshotCtx, test, snapshotCompletedAt, strings.TrimSpace(job.RefreshToken) != "" && job.Attempts >= 2)
		cancelSnapshot()
	}
	if snapshotErr != nil {
		if strings.TrimSpace(job.RefreshToken) != "" {
			return fmt.Errorf("capture imported dashboard snapshot: %w", snapshotErr)
		}
		snapshotRetryNeeded = true
		slog.Warn("archive finalization: imported dashboard snapshot deferred to durable backfill", "test", test.ID, "err", snapshotErr)
	} else if retentionOnly {
	} else if err := tr.applyImportedDashboardThresholdVerdict(test); err != nil {
		return fmt.Errorf("apply imported dashboard threshold verdict: %w", err)
	}
	if strings.TrimSpace(job.RefreshToken) != "" && job.Attempts >= 2 {
		slog.Info("archive finalization: imported dashboard snapshot retry budget exhausted; persisted fail-soft evidence", "test", test.ID, "attempts", job.Attempts+1)
	}

	record := &job.ArchiveRecord
	if strings.TrimSpace(record.TestID) == "" {
		record.TestID = job.TestID
	}
	if record.TestID != job.TestID {
		return fmt.Errorf("archive record test id %q does not match job %q", record.TestID, job.TestID)
	}
	// A refresh can change manifest-derived SLA/completeness evidence while
	// retaining the same run ID. Never carry the prior publication's compact
	// trend projection into the refreshed manifest; regenerate it after adjuncts
	// have been persisted below.
	if strings.TrimSpace(job.RefreshToken) != "" && !retentionOnly {
		record.TrendPointJSON = ""
	}
	var materializationLease *archiveMaterializationLease
	var deviceDeletion *deviceEvidenceDeletion
	// Refreshes always operate on a token-private copy. This is required for
	// filesystem archives too: adjunct generation writes manifest/report files,
	// and doing that in the currently catalogued directory would expose partial
	// refresh output before the durable token CAS commits.
	if strings.TrimSpace(job.RefreshToken) != "" {
		if tr.archiveStore != nil {
			catalogRecord, catalogErr := tr.archiveStore.GetRunArchive(job.TestID)
			if catalogErr == nil && catalogRecord != nil {
				lease, err := acquireArchiveMaterialized(ctx, catalogRecord)
				if err != nil {
					return fmt.Errorf("materialize archive for adjunct refresh: %w", err)
				}
				materializationLease = lease
				defer materializationLease.Release()
				// Device files past their retention are not copied into
				// the new version (archive_device_retention.go).
				deletion, err := tr.deviceEvidenceToDelete(ctx, test, catalogRecord, retentionOnly)
				if err != nil {
					return fmt.Errorf("plan expired device evidence deletion: %w", err)
				}
				stagedRoot, stagedManifest, err := stageMaterializedArchiveForPublicationWithout(ctx, tr.runnerArchiveRoot(), catalogRecord, job.IntentToken, deletion)
				// The private copy owns its files; enrichment must not pin a reader slot.
				materializationLease.Release()
				if err != nil {
					return fmt.Errorf("stage materialized archive for adjunct refresh: %w", err)
				}
				record.ArchivePath = stagedRoot
				record.ManifestPath = stagedManifest
				// Each refresh attempt starts from the verified catalog version.
				// A prior failed attempt may have durably saved an adjunct digest
				// for this private path; it does not describe the freshly copied
				// catalog manifest. Preserve the new intent's URI, but use the
				// source's trust anchor until adjunct generation refreshes it.
				record.ManifestSHA256 = catalogRecord.ManifestSHA256
				deviceDeletion = deletion
				if deletion != nil {
					if err := refreshRunArchiveManifestTrust(record); err != nil {
						return fmt.Errorf("anchor the manifest without expired device evidence: %w", err)
					}
				}
			} else if catalogErr != nil && !errors.Is(catalogErr, sql.ErrNoRows) {
				return fmt.Errorf("load archive catalog for adjunct refresh: %w", catalogErr)
			}
		}
	}
	if err := validateArchivePublicationPaths(record); err != nil {
		return err
	}
	if outbox != nil {
		if err := bindArchiveRecordToFinalizationVersion(record, job.IntentToken); err != nil {
			return fmt.Errorf("bind immutable archive publication version: %w", err)
		}
	}
	if job.PersistArtifacts {
		if err := tr.persistArchiveFinalizationArtifacts(ctx, job, test); err != nil {
			return fmt.Errorf("persist archive adjunct artifacts: %w", err)
		}
	}
	if finalizationIdentity != nil {
		inspection, err := tr.inspectArchiveFinalizationSource(ctx, job, durableTest, false)
		if err != nil {
			return err
		}
		finalManifest = inspection.manifest
	}
	if outbox != nil {
		tr.populateRunArchiveTrendPoint(record)
		current, err := tr.updateArchiveFinalizationRecord(outbox, job, record)
		if err != nil {
			return fmt.Errorf("persist archive publication version: %w", err)
		}
		if !current {
			return tr.enqueueArchiveVersionCleanup(job.ProjectID, record)
		}
	}
	if err := publishRunArchive(ctx, record); err != nil {
		return fmt.Errorf("publish archive objects: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !tr.isExecutionLeader() {
		return errNotExecutionLeader
	}
	if snapshotRetryNeeded {
		refreshOutbox := tr.archiveRefreshOutbox()
		if refreshOutbox == nil {
			slog.Warn("archive finalization: imported dashboard snapshot backfill is not durable with the configured store", "test", test.ID)
		} else if _, err := refreshOutbox.BumpArchiveRefreshJob(job.TestID); err != nil {
			return fmt.Errorf("enqueue imported dashboard snapshot backfill: %w", err)
		}
	}
	if outbox != nil {
		committed, err := tr.commitArchiveFinalization(ctx, job, finalizationIdentity, finalManifest)
		if err != nil || !committed {
			return err
		}
	} else {
		if err := tr.saveRunArchiveRecord(record); err != nil {
			return fmt.Errorf("commit archive catalog record: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !tr.isExecutionLeader() {
			return errNotExecutionLeader
		}
	}
	if retentionOnly {
		tr.forgetDeviceRetentionOnlyRefresh(job.RefreshToken)
	}
	tr.recordDeviceEvidenceDeletion(test, deviceDeletion)
	if err := markPublishedArchiveSource(record); err != nil {
		slog.Warn("confirmed archive source retained without cleanup receipt", "test_id", job.TestID, "error", err)
	}
	tr.attachFinalizedRunArchive(job.TestID, record, finalizationIdentity)
	return nil
}

// archiveFinalizationJobGate decides from the job's durable row whether this
// controller processes the job now. A worker processes the initial job of its
// own slot's row while the row is in its window or closed. The primary
// processes the jobs of its own rows, refresh jobs on closed worker rows, and
// the initial job of a terminal worker row once that slot's term has ended
// (SO-30, archiveAdoptionWorkerTermEnded: expired past the fence headroom, then
// terminated, so the old holder cannot renew in place and process the same
// job alongside the primary). That last job is adopted (adopt).
func (tr *TestRunner) archiveFinalizationJobGate(ctx context.Context, job *storage.ArchiveFinalizationJob, durableTest *storage.TestRecord) (allowed, adopt bool) {
	ps := recordEffectivePlacementState(durableTest)
	refresh := strings.TrimSpace(job.RefreshToken) != ""
	if ownSlot := tr.runnerExecutionSlot(); ownSlot != 0 {
		return durableTest.ExecutionSlot == ownSlot && !refresh && (ps == "in_window" || ps == "completed"), false
	}
	if durableTest.ExecutionSlot == 0 {
		return true, false
	}
	if refresh {
		return ps == "completed", false
	}
	if ps != "completed" && (ps != "in_window" || !isTerminalTestStatus(durableTest.Status)) {
		return false, false
	}
	if !tr.archiveAdoptionWorkerTermEnded(ctx, durableTest.ExecutionSlot) {
		return false, false
	}
	return true, true
}

type workerArchiveRunAdoptionStore interface {
	AdoptWorkerArchiveRunIfLeaseHeld(testID, leaseName, leaseOwner string) (held, adopted bool, err error)
}

// adoptWorkerArchiveRunForFinalization moves a dead worker slot's terminal run
// whose initial finalization the primary adopts onto slot 0, under the
// primary's lease, before the finalization waits on anything (round 3, L3).
// It is the move the primary's first fenced write on the run's archive work
// makes anyway (H1), made earlier. adopted is false when the run is not the
// primary's to adopt any more (the job is done, or the row changed); the job is
// then left for the next pass. A store without the fenced move, or a
// controller without a durable fence, leaves the move to that first write.
func (tr *TestRunner) adoptWorkerArchiveRunForFinalization(testID string) (bool, error) {
	store, ok := tr.testStore.(workerArchiveRunAdoptionStore)
	if !ok || store == nil || !tr.durableExecutionFence {
		return true, nil
	}
	leaseOwner, err := tr.requireCurrentExecutionFenceToken()
	if err != nil {
		return false, err
	}
	var held, adopted bool
	if err := tr.trackDurableWrite(func() error {
		var adoptErr error
		held, adopted, adoptErr = store.AdoptWorkerArchiveRunIfLeaseHeld(testID, tr.executionLeaseName(), leaseOwner)
		return adoptErr
	}); err != nil {
		return false, err
	}
	if !held {
		return false, errNotExecutionLeader
	}
	return adopted, nil
}

type fencedArchiveFinalizationRecordStore interface {
	UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(testID, intentToken string, record *storage.RunArchiveRecord, leaseName, leaseOwner string) (bool, bool, error)
}

// updateArchiveFinalizationRecord persists the publication pointer under the
// job's token. With scale-out it is fenced like the job's other writes by the
// execution lease and the job's slot ownership (SO-31), so a holder that lost
// its lease or a slot that does not own the job cannot rewrite it (that is
// lease loss, not a superseded token, so nothing is queued for cleanup).
// Without scale-out the write is the baseline token-only one.
func (tr *TestRunner) updateArchiveFinalizationRecord(outbox archiveFinalizationOutbox, job *storage.ArchiveFinalizationJob, record *storage.RunArchiveRecord) (bool, error) {
	if tr != nil && tr.scaleOutEnabled && tr.durableExecutionFence {
		if fenced, ok := outbox.(fencedArchiveFinalizationRecordStore); ok {
			leaseOwner, err := tr.requireCurrentExecutionFenceToken()
			if err != nil {
				return false, err
			}
			held, updated, err := fenced.UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(job.TestID, job.IntentToken, record, tr.executionLeaseName(), leaseOwner)
			if err != nil {
				return false, err
			}
			if !held {
				return false, errNotExecutionLeader
			}
			return updated, nil
		}
	}
	return outbox.UpdateArchiveFinalizationRecordIfToken(job.TestID, job.IntentToken, record)
}

// archiveAdoptionWorkerTermEnded reports whether the primary may adopt the
// archive work (collection, orphan recovery, initial finalization) of a
// terminal row left on worker slot (SO-30). The slot's lease term must have
// ended (no lease row, or an owner cleared by termination or by a rebind) and
// the old holder's expiry, which both ways of ending a term keep, must be a
// fence headroom in the past (L1), so the holder has stopped every fenced
// write before the primary starts. A term that has only expired is ended here
// once it is past the headroom (TerminateExpiredSchedulerLeaseTerm), but only
// while the slot runs nothing (L2): a holder with runs that are not terminal
// may only be stalled and can still renew in place, and ending its term would
// make it step down for all of them, so its archive work waits for that holder
// to come back or for the slot's next holder, which resolves the slot's
// interrupted runs when it takes the slot over (plan section 4.6).
//
// The other two primary sweeps over a dead worker's rows differ on purpose.
// endDeadWorkerPreExecutionTerms ends a term behind in-window rows still in
// SHAKEOUT or INITIALIZING that never started: they generated no load and the
// primary reclaims them to run again, so it does not wait for the slot's other
// runs. sweepVacantWorkerTerminalPlacements (run by sweepExpiredPrimaryGrants)
// ends no term at all: it only closes the window of a terminal row with no
// archive work left, a write the old holder could not race. Archive adoption
// is the only one that takes over work the old holder could still be doing
// for a run that generated load.
//
// Every clock comparison uses the database clock the lease row was read with
// (ObservedAt), as TerminateExpiredSchedulerLeaseTerm does, never this host's.
// Storage applies the same ended-term rule (workerSlotTermEndedInTx) whether
// or not scale-out is enabled, and so does this check (L3); worker rows exist
// only where scale-out ran, so single-controller and HA-only deployments never
// reach it.
func (tr *TestRunner) archiveAdoptionWorkerTermEnded(ctx context.Context, slot int) bool {
	if tr == nil || slot < 1 || slot == tr.runnerExecutionSlot() || tr.testStore == nil {
		return false
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
	if err != nil || leaseName == "" {
		return false
	}
	type leaseReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	reader, ok := tr.testStore.(leaseReader)
	if !ok || reader == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	read := func() (storage.SchedulerLeaseState, bool, error) {
		var (
			state   storage.SchedulerLeaseState
			found   bool
			readErr error
		)
		_ = tr.trackDurableWrite(func() error {
			state, found, readErr = reader.SchedulerLeaseStateContext(ctx, leaseName)
			return readErr
		})
		return state, found, readErr
	}
	state, found, err := read()
	if err != nil {
		return false
	}
	if !found {
		return true
	}
	headroom := 2 * time.Second
	if tr.leadership != nil {
		headroom = tr.leadership.fenceHeadroom()
	}
	observedAt := state.ObservedAt
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	pastHeadroom := !state.ExpiresAt.IsZero() && !observedAt.Before(state.ExpiresAt.Add(headroom))
	if strings.TrimSpace(state.OwnerID) == "" {
		return pastHeadroom
	}
	if !state.Expired || !pastHeadroom || state.Generation == 0 {
		return false
	}
	busyStore, ok := tr.testStore.(interface {
		WorkerSlotHasNonTerminalRunsContext(ctx context.Context, slot int) (bool, error)
	})
	if !ok || busyStore == nil {
		return false
	}
	var busy bool
	if err := tr.trackDurableWrite(func() error {
		var busyErr error
		busy, busyErr = busyStore.WorkerSlotHasNonTerminalRunsContext(ctx, slot)
		return busyErr
	}); err != nil || busy {
		return false
	}
	termStore, ok := tr.testStore.(expiredLeaseTerminationStore)
	if !ok || termStore == nil {
		return false
	}
	if err := tr.trackDurableWrite(func() error {
		_, termErr := termStore.TerminateExpiredSchedulerLeaseTerm(ctx, leaseName, state.OwnerID, state.Generation, headroom)
		return termErr
	}); err != nil {
		return false
	}
	// The term may have been renewed, ended by someone else, or taken by a
	// new holder meanwhile: only an owner-less row is an ended term.
	state, found, err = read()
	return err == nil && (!found || strings.TrimSpace(state.OwnerID) == "")
}

func (tr *TestRunner) preferredArchiveFinalizationTestSnapshot(testID string, durable *storage.TestRecord, fallback *ManagedTest) *ManagedTest {
	if tr == nil {
		return fallback
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	current := tr.tests[testID]
	if current == nil {
		return fallback
	}
	// The durable row and outbox establish the tenant/identity boundary. A
	// follower may still retain an object for a deleted/recreated ID; never let
	// that stale object's groups, actors, or runtime provenance cross into the
	// current tenant's archive.
	if durable != nil && (!sameStoredTestIdentity(current, durable) || !sameArchiveRunIncarnation(current, durable)) {
		return fallback
	}
	return cloneManagedTestForReadLocked(current)
}

// processArchiveRefreshJob resolves a record-independent dirty intent under the
// publication fence. A terminal test with neither catalog nor pending archive
// was retention-pruned, so the dirty token is acknowledged without recreation.
func (tr *TestRunner) processArchiveRefreshJob(ctx context.Context, snapshot *storage.ArchiveRefreshJob) error {
	if tr == nil || snapshot == nil || strings.TrimSpace(snapshot.TestID) == "" {
		return nil
	}
	refreshOutbox := tr.archiveRefreshOutbox()
	if refreshOutbox == nil {
		return nil
	}
	unlock := tr.lockArchiveCommitFence(snapshot.TestID)
	defer unlock()
	if !tr.isExecutionLeader() {
		return errNotExecutionLeader
	}
	ctx, cancelOperation := tr.archiveOperationContext(ctx)
	defer cancelOperation()
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := refreshOutbox.GetArchiveRefreshJob(snapshot.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reload archive refresh intent: %w", err)
	}
	if current == nil || current.IntentToken != snapshot.IntentToken {
		return nil
	}

	var durableTest *storage.TestRecord
	if tr.testStore != nil {
		durableTest, err = tr.testStore.GetTest(current.TestID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && durableTest == nil) {
			_, deleteErr := refreshOutbox.DeleteArchiveRefreshJobIfToken(current.TestID, current.IntentToken)
			return deleteErr
		}
		if err != nil {
			return fmt.Errorf("load test for archive refresh: %w", err)
		}
		if normalizeProjectID(durableTest.ProjectID) != normalizeProjectID(current.ProjectID) {
			return fmt.Errorf("archive refresh project %q does not match test project %q", current.ProjectID, durableTest.ProjectID)
		}
		ownSlot := tr.runnerExecutionSlot()
		if ownSlot != 0 {
			return nil
		}
		ps := recordEffectivePlacementState(durableTest)
		if durableTest.ExecutionSlot != 0 && ps != "completed" {
			return nil
		}
	} else if tr.runnerExecutionSlot() != 0 {
		return nil
	}

	var record *storage.RunArchiveRecord
	if finalization := tr.archiveFinalizationOutbox(); finalization != nil {
		pending, pendingErr := finalization.GetArchiveFinalizationJob(current.TestID)
		if pendingErr == nil && pending != nil {
			copy := pending.ArchiveRecord
			record = &copy
		} else if pendingErr != nil && !errors.Is(pendingErr, sql.ErrNoRows) {
			return fmt.Errorf("load pending archive finalization for refresh: %w", pendingErr)
		}
	}
	if record == nil && tr.archiveStore != nil {
		catalogRecord, catalogErr := tr.archiveStore.GetRunArchive(current.TestID)
		if catalogErr == nil {
			record = catalogRecord
		} else if !errors.Is(catalogErr, sql.ErrNoRows) {
			return fmt.Errorf("load archive catalog for refresh: %w", catalogErr)
		}
	}
	if record == nil {
		if durableTest != nil && isTerminalTestStatus(durableTest.Status) {
			_, err := refreshOutbox.DeleteArchiveRefreshJobIfToken(current.TestID, current.IntentToken)
			return err
		}
		return nil
	}
	if durableTest != nil && !isTerminalTestStatus(durableTest.Status) {
		return nil
	}
	job, rebound, err := refreshOutbox.RebindArchiveRefreshToFinalization(current.TestID, current.IntentToken)
	if err != nil {
		return fmt.Errorf("bind archive refresh to finalization: %w", err)
	}
	if !rebound || job == nil {
		return nil
	}
	var managed *ManagedTest
	if durableTest != nil {
		managed = managedTestFromRecord(durableTest)
	}
	err = tr.abandonFailedDeviceRetentionPublication(job, tr.processArchiveFinalizationJobUnderFence(ctx, job, managed))
	if err != nil {
		// Refresh retries bind to a finalization intent but do not pass through the
		// normal finalization worker. Annotate that intent here so bounded backfill
		// retries can eventually persist fail-soft evidence instead of looping forever.
		if !errors.Is(err, errMonitoringPending) {
			tr.markArchiveFinalizationFailed(job.TestID, job.IntentToken, err)
		}
	}
	return err
}

func (tr *TestRunner) archiveOperationContext(parent context.Context) (context.Context, context.CancelFunc) {
	if tr == nil || tr.leadership == nil {
		if parent == nil {
			parent = context.Background()
		}
		return context.WithCancel(parent)
	}
	return tr.leadership.operationContext(parent)
}

func (tr *TestRunner) cancelArchiveFinalizationJob(testID string) error {
	outbox := tr.archiveFinalizationOutbox()
	if outbox == nil {
		return nil
	}
	if tr != nil && tr.durableExecutionFence {
		leaseOwner, leaseErr := tr.requireCurrentExecutionFenceToken()
		if leaseErr != nil {
			return leaseErr
		}
		if fencedOutbox, ok := outbox.(interface {
			DeleteArchiveFinalizationJobIfLeaseHeld(string, string, string, string) (bool, bool, error)
		}); ok {
			held, _, err := fencedOutbox.DeleteArchiveFinalizationJobIfLeaseHeld(testID, "", tr.executionLeaseName(), leaseOwner)
			if err != nil {
				return fmt.Errorf("cancel archive finalization for deleted test: %w", err)
			}
			if !held {
				return errNotExecutionLeader
			}
			tr.closeTerminalArchivePlacementWindowIfResolved(testID)
			return nil
		}
	}
	if err := outbox.DeleteArchiveFinalizationJob(testID); err != nil {
		return fmt.Errorf("cancel archive finalization for deleted test: %w", err)
	}
	tr.closeTerminalArchivePlacementWindowIfResolved(testID)
	return nil
}

func (tr *TestRunner) markArchiveFinalizationFailed(testID string, intentToken string, finalizationErr error) {
	if errors.Is(finalizationErr, errMonitoringPending) {
		return
	}
	outbox := tr.archiveFinalizationOutbox()
	if outbox == nil {
		return
	}
	if tr != nil && tr.durableExecutionFence {
		if fencedOutbox, ok := outbox.(interface {
			MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(string, string, error, time.Time, string, string) (bool, error)
		}); ok {
			leaseOwner, leaseErr := tr.requireCurrentExecutionFenceToken()
			if leaseErr != nil {
				return
			}
			held, err := fencedOutbox.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(testID, intentToken, finalizationErr, time.Now().UTC(), tr.executionLeaseName(), leaseOwner)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				slog.Warn("failed to annotate archive finalization outbox", "test_id", testID, "finalization_error", finalizationErr, "error", err)
			} else if err == nil && !held {
				slog.Debug("skipped archive finalization failure annotation after lease loss", "test_id", testID)
			}
			return
		}
	}
	if err := outbox.MarkArchiveFinalizationJobFailedIfToken(testID, intentToken, finalizationErr, time.Now().UTC()); err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("failed to annotate archive finalization outbox", "test_id", testID, "finalization_error", finalizationErr, "error", err)
	}
}

func (tr *TestRunner) attachFinalizedRunArchive(testID string, record *storage.RunArchiveRecord, identity *storage.ArchiveFinalizationRunIdentity) {
	if tr == nil || record == nil || record.TestID != testID {
		return
	}
	archived := *record
	tr.mu.Lock()
	current := tr.tests[testID]
	if current == nil {
		tr.mu.Unlock()
		return
	}
	// A shared-store refresh may have loaded a replacement while I/O or the
	// catalog transaction completed. Never attach the old proof to that run.
	if identity != nil && (managedTestRunIncarnation(current) != identity.RunIncarnation || current.durableExecutionGeneration != identity.ExecutionGeneration || normalizeProjectID(current.ProjectID) != normalizeProjectID(identity.ProjectID) ||
		!isTerminalTestStatus(current.Status) || current.Status != identity.Status || current.EndedAt == nil ||
		!archiveRunTimestampMatches(current.CreatedAt, identity.StartTime, tr.testStore) ||
		!archiveRunTimestampMatches(*current.EndedAt, identity.EndTime, tr.testStore)) {
		tr.mu.Unlock()
		return
	}
	tr.archives[testID] = &archived
	attached := archived
	current.Archive = &attached
	// The archive is committed: the batches held for its joint sidecar (B5)
	// are released, and counted as dropped so a sidecar written later (its
	// first write failed, then a refresh) is marked truncated.
	releaseHeldJointPublicationsLocked(current)
	releaseLiveBrowserIntelligenceLocked(current)
	snapshot := buildRunLiveStateSnapshotLocked(current, time.Now().UTC())
	if identity == nil || !identity.AnnounceNothing {
		tr.notifyArchiveAttached(testID)
	}
	tr.mu.Unlock()

	tr.cacheRunSnapshot(snapshot)
	tr.closeTerminalArchivePlacementWindowIfResolved(testID)
}

// notifyArchiveAttached runs the archive-attached hook for a run whose
// archive was just attached, in its own goroutine: the hook reads the run
// and its archive, so it waits for the runner lock the caller may hold.
func (tr *TestRunner) notifyArchiveAttached(testID string) {
	if hook := tr.archiveAttachedHook; hook != nil {
		go hook(testID)
	}
}

// sameAttachedArchive reports whether a run already holds this archive
// publication, attached (and announced) by finalization itself. Callers hold
// tr.mu.
func sameAttachedArchive(attached, next *storage.RunArchiveRecord) bool {
	return attached != nil && next != nil && attached.ManifestSHA256 != "" && attached.ManifestSHA256 == next.ManifestSHA256
}

// publishRunArchive uploads all object-backed artifacts before manifest.json.
// The persisted URI selects the original namespace on retry; current settings
// contribute credentials and endpoint configuration but cannot redirect it.
func publishRunArchive(ctx context.Context, record *storage.RunArchiveRecord) error {
	if record == nil {
		return nil
	}
	if err := validateArchivePublicationPaths(record); err != nil {
		return err
	}
	if archiveRecordBackend(record) == archiveBackendFilesystem {
		if _, err := os.Stat(record.ManifestPath); err != nil {
			return fmt.Errorf("stat local archive manifest: %w", err)
		}
		return nil
	}
	backend, err := archiveMaterializationRuntime(currentArchiveBackend(), record)
	if err != nil {
		return err
	}
	names, err := archivePublicationArtifactNames(ctx, record)
	if err != nil {
		return err
	}
	bucket, err := openArchiveObjectBucket(ctx, backend)
	if err != nil {
		return err
	}
	defer bucket.Close()

	return uploadArchiveObjectsToBucket(ctx, bucket, backend, record.ArchivePath, record.TestID, names...)
}

func archivePublicationArtifactNames(ctx context.Context, record *storage.RunArchiveRecord) ([]string, error) {
	if record == nil {
		return nil, fmt.Errorf("archive record is required")
	}
	manifestData, err := readLocalFileLimitedContext(ctx, record.ManifestPath, maxArchiveManifestDownloadBytes)
	if err != nil {
		return nil, fmt.Errorf("read archive publication manifest: %w", err)
	}
	if expected := strings.TrimSpace(record.ManifestSHA256); expected != "" && !strings.EqualFold(sha256BytesHex(manifestData), expected) {
		return nil, fmt.Errorf("local archive manifest SHA-256 does not match persisted finalization metadata")
	}
	_, names, err := decodeMaterializationManifest(record, manifestData)
	if err != nil {
		return nil, fmt.Errorf("validate archive publication manifest: %w", err)
	}
	// Materialization includes the manifest in its artifact set. Publication
	// must copy it exactly once, after all data artifacts.
	dataNames := names[:0]
	for _, name := range names {
		if name != runArchiveManifestFileName {
			dataNames = append(dataNames, name)
		}
	}
	return append(dataNames, runArchiveManifestFileName), nil
}

// archivePublicationLazyArtifacts are the lazy device files of an
// object-store source archive.
func archivePublicationLazyArtifacts(ctx context.Context, record *storage.RunArchiveRecord) (map[string]RunArchiveArtifact, error) {
	if archiveRecordBackend(record) == archiveBackendFilesystem {
		return nil, nil
	}
	manifestData, err := readLocalFileLimitedContext(ctx, record.ManifestPath, maxArchiveManifestDownloadBytes)
	if err != nil {
		return nil, fmt.Errorf("read archive publication manifest: %w", err)
	}
	manifest, _, err := decodeMaterializationManifest(record, manifestData)
	if err != nil {
		return nil, fmt.Errorf("validate archive publication manifest: %w", err)
	}
	return lazyArchiveArtifacts(manifest), nil
}

// stageMaterializedArchiveForPublication makes a token-private writable copy of
// a downloaded archive. Materialization cache entries are immutable and may
// have concurrent readers; an adjunct refresh must never edit that shared cache
// in place.
func stageMaterializedArchiveForPublication(ctx context.Context, source *storage.RunArchiveRecord, intentToken string) (string, string, error) {
	return stageMaterializedArchiveForPublicationInRoot(ctx, resolveArchiveRoot(), source, intentToken)
}

func stageMaterializedArchiveForPublicationInRoot(ctx context.Context, archiveRoot string, source *storage.RunArchiveRecord, intentToken string) (string, string, error) {
	return stageMaterializedArchiveForPublicationWithout(ctx, archiveRoot, source, intentToken, nil)
}

// stageMaterializedArchiveForPublicationWithout is
// stageMaterializedArchiveForPublicationInRoot that leaves out deletion's
// device files and writes its manifest in place of the source's.
func stageMaterializedArchiveForPublicationWithout(ctx context.Context, archiveRoot string, source *storage.RunArchiveRecord, intentToken string, deletion *deviceEvidenceDeletion) (string, string, error) {
	if source == nil {
		return "", "", fmt.Errorf("source archive record is required")
	}
	if err := validateArchiveRunID(source.TestID); err != nil {
		return "", "", err
	}
	if err := validateArchiveIntentToken(intentToken); err != nil {
		return "", "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(archiveRoot) == "" {
		archiveRoot = resolveArchiveRoot()
	}
	outputBudget, err := newArchivePublicationBudget(archiveRoot)
	if err != nil {
		return "", "", err
	}
	defer outputBudget.close()
	outputBudget.ctx = ctx
	names, err := archivePublicationArtifactNames(ctx, source)
	if err != nil {
		return "", "", err
	}
	publicationRoot := filepath.Join(archiveRoot, "_publication", intentToken, source.TestID)
	targetRoot, err := resolveArchiveDirectoryRoot(publicationRoot, true)
	if err != nil {
		return "", "", fmt.Errorf("prepare private publication directory: %w", err)
	}
	targetHandle, err := openArchiveDirectoryNoSymlink(targetRoot)
	if err != nil {
		return "", "", err
	}
	sourceHandle, err := openArchiveDirectoryNoSymlink(source.ArchivePath)
	if err != nil {
		_ = targetHandle.Close()
		return "", "", err
	}
	sourceInfo, sourceErr := sourceHandle.Stat(".")
	targetInfo, targetErr := targetHandle.Stat(".")
	closeSourceErr := sourceHandle.Close()
	if err := errors.Join(sourceErr, targetErr, closeSourceErr); err != nil {
		_ = targetHandle.Close()
		return "", "", err
	}
	if os.SameFile(sourceInfo, targetInfo) {
		_ = targetHandle.Close()
		return "", "", errors.New("publication copy cannot replace its source")
	}
	if err := targetHandle.Remove(runArchiveManifestFileName); err != nil && !os.IsNotExist(err) {
		_ = targetHandle.Close()
		return "", "", fmt.Errorf("clear prior publication commit marker: %w", err)
	}
	defer targetHandle.Close()
	// Persist removal before overwriting artifacts from an earlier attempt.
	if err := syncArchiveMergeDirectory(targetRoot); err != nil {
		return "", "", err
	}
	manifestTemp, err := archiveTemporaryName(".", runArchiveManifestFileName)
	if err != nil {
		return "", "", err
	}
	defer targetHandle.Remove(manifestTemp)

	// An object-store source's device files are lazy in its reader cache:
	// each is fetched (and verified) before it is copied, so the refreshed
	// archive keeps its device evidence.
	lazy, err := archivePublicationLazyArtifacts(ctx, source)
	if err != nil {
		return "", "", err
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		if deletion != nil && deletion.names[name] {
			// An earlier attempt may have copied it already.
			if err := targetHandle.Remove(name); err != nil && !os.IsNotExist(err) {
				return "", "", fmt.Errorf("remove expired device evidence %s from the publication copy: %w", name, err)
			}
			continue
		}
		if descriptor, isLazy := lazy[name]; isLazy {
			if err := ensureLazyArchiveArtifact(ctx, source, descriptor, nil); err != nil {
				return "", "", fmt.Errorf("fetch source archive device artifact %s: %w", name, err)
			}
		}
		sourceFile, _, err := openArchiveArtifactForRead(source.ArchivePath, name)
		if err != nil {
			return "", "", fmt.Errorf("open source archive artifact %s: %w", name, err)
		}
		destinationName := name
		if name == runArchiveManifestFileName {
			// The commit marker becomes visible only after every artifact and
			// the bounded manifest copy have been flushed successfully.
			destinationName = manifestTemp
			if err := syncArchiveMergeDirectories(targetRoot); err != nil {
				_ = sourceFile.Close()
				return "", "", err
			}
		}
		destination, err := replaceArchiveArtifactForWrite(targetRoot, destinationName, archiveArtifactCopyMode(name), true)
		if err != nil {
			_ = sourceFile.Close()
			return "", "", fmt.Errorf("create private archive artifact %s: %w", name, err)
		}
		var content io.Reader = sourceFile
		if deletion != nil && name == runArchiveManifestFileName {
			content = bytes.NewReader(deletion.manifest)
		}
		_, copyErr := copyArchiveArtifactContext(ctx, &archiveOutputFile{file: destination, budget: outputBudget}, content)
		sourceCloseErr := sourceFile.Close()
		if copyErr == nil {
			copyErr = destination.Sync()
		}
		destinationCloseErr := destination.Close()
		if copyErr != nil {
			return "", "", fmt.Errorf("copy private archive artifact %s: %w", name, copyErr)
		}
		if sourceCloseErr != nil {
			return "", "", sourceCloseErr
		}
		if destinationCloseErr != nil {
			return "", "", destinationCloseErr
		}
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if _, err := inspectArchiveArtifactTarget(targetHandle, runArchiveManifestFileName, true); err != nil {
		return "", "", err
	}
	if err := targetHandle.Rename(manifestTemp, runArchiveManifestFileName); err != nil {
		return "", "", err
	}
	// Persist the newly created run, token and publication directory entries
	// as well as the manifest entry before advertising this copy as staged.
	for _, directory := range []string{targetRoot, filepath.Dir(targetRoot), filepath.Dir(filepath.Dir(targetRoot)), outputBudget.root} {
		if err := syncArchiveMergeDirectory(directory); err != nil {
			_ = targetHandle.Remove(runArchiveManifestFileName)
			return "", "", err
		}
	}
	return targetRoot, filepath.Join(targetRoot, runArchiveManifestFileName), nil
}

func copyArchiveArtifactContext(ctx context.Context, destination io.Writer, source io.Reader) (int64, error) {
	buffer := make([]byte, 64<<10)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			written, writeErr := destination.Write(buffer[:read])
			copied += int64(written)
			if writeErr != nil {
				return copied, writeErr
			}
			if written != read {
				return copied, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return copied, nil
		}
		if readErr != nil {
			return copied, readErr
		}
	}
}

func validateArchivePublicationPaths(record *storage.RunArchiveRecord) error {
	if record == nil {
		return fmt.Errorf("archive record is required")
	}
	testID := strings.TrimSpace(record.TestID)
	if err := validateArchiveRunID(testID); err != nil {
		return err
	}
	archivePath := strings.TrimSpace(record.ArchivePath)
	manifestPath := strings.TrimSpace(record.ManifestPath)
	if archivePath == "" || manifestPath == "" {
		return fmt.Errorf("archive and manifest paths are required")
	}
	absArchive, err := filepath.Abs(archivePath)
	if err != nil {
		return fmt.Errorf("resolve archive path: %w", err)
	}
	absManifest, err := filepath.Abs(manifestPath)
	if err != nil {
		return fmt.Errorf("resolve archive manifest path: %w", err)
	}
	if filepath.Clean(absManifest) != filepath.Join(filepath.Clean(absArchive), runArchiveManifestFileName) {
		return fmt.Errorf("archive manifest path is not the run manifest in archive root")
	}
	if filepath.Base(filepath.Clean(absArchive)) != testID {
		return fmt.Errorf("archive path is not scoped to test %q", testID)
	}
	archiveInfo, err := os.Lstat(absArchive)
	if err != nil {
		return fmt.Errorf("inspect archive path: %w", err)
	}
	if !archiveInfo.IsDir() || archiveInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("archive path is not a non-symlink directory")
	}
	manifestInfo, err := os.Lstat(absManifest)
	if err != nil {
		return fmt.Errorf("inspect archive manifest: %w", err)
	}
	if !manifestInfo.Mode().IsRegular() || manifestInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("archive manifest is not a regular file")
	}
	resolvedArchive, err := filepath.EvalSymlinks(absArchive)
	if err != nil {
		return fmt.Errorf("resolve archive directory links: %w", err)
	}
	allowedRoots := []string{resolveFilesystemArchiveRoot(), resolveArchiveRoot()}
	if stagingRoot := strings.TrimSpace(os.Getenv("APEXLOAD_ARCHIVE_STAGING_DIR")); stagingRoot != "" {
		allowedRoots = append(allowedRoots, stagingRoot)
	}
	for _, root := range allowedRoots {
		absRoot, err := filepath.Abs(strings.TrimSpace(root))
		if err != nil {
			continue
		}
		resolvedRoot := absRoot
		if candidate, err := filepath.EvalSymlinks(absRoot); err == nil {
			resolvedRoot = candidate
		}
		relative, err := filepath.Rel(resolvedRoot, resolvedArchive)
		if err == nil && relative != "." && relative != "" && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil
		}
	}
	return fmt.Errorf("archive path %q is outside configured archive roots", archivePath)
}

func (s *Server) retryArchiveFinalizationJobs(ctx context.Context) error {
	if s == nil || s.runner == nil {
		return nil
	}
	outbox := s.runner.archiveFinalizationOutbox()
	if outbox == nil {
		return nil
	}
	jobs, err := outbox.ListArchiveFinalizationJobs(1000)
	if err != nil {
		return fmt.Errorf("list archive finalization jobs: %w", err)
	}
	failures := make([]error, 0)
	for _, job := range jobs {
		if job == nil || strings.TrimSpace(job.TestID) == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		attemptCtx, cancel := context.WithTimeout(ctx, archiveFinalizationAttemptTimeout)
		err := s.runner.processArchiveFinalizationJob(attemptCtx, job)
		cancel()
		if err != nil {
			s.runner.markArchiveFinalizationFailed(job.TestID, job.IntentToken, err)
			failures = append(failures, fmt.Errorf("%s: %w", job.TestID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Server) retryArchiveRefreshJobs(ctx context.Context) error {
	if s == nil || s.runner == nil {
		return nil
	}
	outbox := s.runner.archiveRefreshOutbox()
	if outbox == nil {
		return nil
	}
	jobs, err := outbox.ListArchiveRefreshJobs(1000)
	if err != nil {
		return fmt.Errorf("list archive refresh jobs: %w", err)
	}
	failures := make([]error, 0)
	for _, job := range jobs {
		if job == nil || strings.TrimSpace(job.TestID) == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		attemptCtx, cancel := context.WithTimeout(ctx, archiveFinalizationAttemptTimeout)
		err := s.runner.processArchiveRefreshJob(attemptCtx, job)
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", job.TestID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Server) startArchiveFinalizationRetry() {
	if s == nil || s.runner == nil || s.runner.archiveFinalizationOutbox() == nil || s.archiveFinalizationCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	if !s.launchBackground(func() {
		defer close(done)
		cleanupDone := make(chan struct{})
		go func() { defer close(cleanupDone); s.runner.runCollectionCacheCleanup(ctx) }()
		collectionDone := make(chan struct{})
		go func() { defer close(collectionDone); s.runner.runArchiveCollectionRetry(ctx) }()
		orphanDone := make(chan struct{})
		go func() {
			defer close(orphanDone)
			ticker := time.NewTicker(archiveFinalizationRetryInterval)
			defer ticker.Stop()
			recoverOrphans := func() {
				if !s.isExecutionLeader() {
					s.runner.closeOrphanArchiveScanner()
					return
				}
				attemptCtx, attemptCancel := context.WithTimeout(ctx, archiveFinalizationAttemptTimeout)
				err := s.runner.recoverOrphanedLocalRunArchives(attemptCtx)
				attemptCancel()
				if err != nil && ctx.Err() == nil {
					slog.Warn("archive orphan recovery incomplete", "error", err)
				}
			}
			recoverOrphans()
			for {
				select {
				case <-ctx.Done():
					return
				case <-s.archiveOrphanWake:
					recoverOrphans()
				case <-ticker.C:
					recoverOrphans()
				}
			}
		}()
		// Run-end reports (EX6.4) render on their own worker so a slow render
		// never holds the finalization sweep; one drain runs at a time, on the
		// execution leader at slot 0, and stops with the server.
		reportWake := make(chan struct{}, 1)
		reportDone := make(chan struct{})
		go func() {
			defer close(reportDone)
			ticker := time.NewTicker(archiveFinalizationRetryInterval)
			defer ticker.Stop()
			drain := func() {
				if !s.isExecutionLeader() || s.runner.runnerExecutionSlot() != 0 {
					return
				}
				if err := s.retryReportAutoOutputs(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("run-end report generation incomplete", "error", err)
				}
			}
			for {
				select {
				case <-ctx.Done():
					return
				case <-reportWake:
					drain()
				case <-ticker.C:
					drain()
				}
			}
		}()
		defer func() { cancel(); <-cleanupDone; <-collectionDone; <-orphanDone; <-reportDone }()
		ticker := time.NewTicker(archiveFinalizationRetryInterval)
		defer ticker.Stop()
		runSweep := func() {
			// Retires confirmed local sources. It does nothing on a standby: only a
			// controller that holds an execution slot cleans its staging.
			sourceCtx, sourceCancel := context.WithTimeout(ctx, 20*time.Second)
			sourceErr := s.runner.retirePublishedArchiveSources(sourceCtx)
			sourceCancel()
			if sourceErr != nil && ctx.Err() == nil {
				slog.Warn("archive source retirement incomplete", "error", sourceErr)
			}
			if !s.isExecutionLeader() {
				return
			}
			sweepCtx, sweepCancel := context.WithTimeout(ctx, archiveFinalizationAttemptTimeout)
			defer sweepCancel()
			retryErrs := []error{s.retryArchiveFinalizationJobs(sweepCtx), s.retryArchiveRefreshJobs(sweepCtx)}
			if s.runner.runnerExecutionSlot() == 0 {
				retryErrs = append(retryErrs, s.retryConfluencePublications(sweepCtx))
				// A committed archive may have queued run-end reports.
				select {
				case reportWake <- struct{}{}:
				default:
				}
			}
			err := errors.Join(retryErrs...)
			if err != nil && ctx.Err() == nil {
				slog.Warn("archive finalization outbox retry incomplete", "error", err)
			}
		}
		runSweep()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.archiveFinalizationWake:
				runSweep()
			case <-ticker.C:
				runSweep()
			}
		}
	}) {
		cancel()
		close(done)
		return
	}
	s.archiveFinalizationCancel = cancel
	s.archiveFinalizationDone = done
}

func (s *Server) wakeArchiveFinalizationRetry() {
	if s == nil {
		return
	}
	if s.archiveFinalizationWake != nil {
		select {
		case s.archiveFinalizationWake <- struct{}{}:
		default:
		}
	}
	if s.archiveOrphanWake != nil {
		select {
		case s.archiveOrphanWake <- struct{}{}:
		default:
		}
	}
}

// Caller holds the runner lock when reading a live ManagedTest.
func managedTestRunIncarnation(test *ManagedTest) string {
	if test == nil || test.initialArchiveProvenance == nil {
		return ""
	}
	return test.initialArchiveProvenance.RunIncarnation
}

func sameArchiveRunIncarnation(test *ManagedTest, durable *storage.TestRecord) bool {
	if test == nil || durable == nil {
		return false
	}
	incarnation, err := storage.TestRunIncarnation(durable.InitialProvenance)
	return err == nil && managedTestRunIncarnation(test) == incarnation && test.durableExecutionGeneration == durable.ExecutionGeneration
}
