package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const archiveCollectionNetworkAttempts = 3
const archiveCollectionTerminalDeadline = 6 * time.Hour

type exhaustedArchiveFailureReconciler interface {
	ReconcileExhaustedRunArchiveFailures(string, string, int) (int64, error)
}

// This worker owns its transports and a detached terminal snapshot. It never
// dispatches VUsers or changes lifecycle status, and cannot block publication.
func (tr *TestRunner) runArchiveCollectionRetry(ctx context.Context) {
	ticker := time.NewTicker(archiveFinalizationRetryInterval)
	defer ticker.Stop()
	for {
		// Each collection has its own attempt deadline (archiveCollectionJobTimeout),
		// so one slow collection never shortens the next one's time.
		err := tr.retryRunArchiveCollections(ctx, time.Now().UTC())
		if err != nil && ctx.Err() == nil && !errors.Is(err, errNotExecutionLeader) {
			slog.Warn("archive collection retry incomplete", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (tr *TestRunner) retryRunArchiveCollections(ctx context.Context, now time.Time) error {
	store := tr.archiveCollectionStore()
	if store == nil || tr.archiveStore == nil || tr.testStore == nil {
		return nil
	}
	if !tr.isExecutionLeader() {
		return errNotExecutionLeader
	}
	backend, ok := tr.getExecutionBackend().(*distributedExecutionBackend)
	if !ok {
		return nil
	}
	ctx, cancel := tr.archiveOperationContext(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if repair, ok := tr.testStore.(exhaustedArchiveFailureReconciler); ok {
		lease, owner := "", ""
		if tr.durableExecutionFence {
			_, holder, _, err := tr.generatorExecutionClaim()
			if err != nil || holder == "" {
				return errNotExecutionLeader
			}
			lease, owner = tr.executionLeaseName(), holder
		}
		if err := tr.trackDurableWrite(func() error {
			_, err := repair.ReconcileExhaustedRunArchiveFailures(lease, owner, 100)
			return err
		}); err != nil {
			return fmt.Errorf("repair exhausted archive collection failure: %w", err)
		}
	}
	jobs, err := store.ListRunArchiveCollections(100, now.Add(-archiveFinalizationRetryInterval))
	if err != nil {
		return err
	}
	return runArchiveCollectionPass(ctx, jobs, now, func(jobCtx context.Context, job *storage.RunArchiveCollectionIntent, jobNow time.Time) error {
		return tr.retryRunArchiveCollection(jobCtx, backend, job, jobNow)
	})
}

// archiveCollectionJobTimeout bounds one retried collection, as one live
// archive stage is bounded. Every collection of a retry pass gets its own, so
// a slow source in one never takes time from the next (a variable for tests).
var archiveCollectionJobTimeout = archiveFinalizationAttemptTimeout

// archiveCollectionPassBudget bounds a retry pass: once it has used this
// long, it starts no further collection (the next pass lists them again), so
// a pass lasts at most this plus one collection's own timeout (a variable for
// tests).
var archiveCollectionPassBudget = archiveFinalizationAttemptTimeout

// runArchiveCollectionPass runs the listed collections in order, each with its
// own timeout and with the pass clock now advanced by the time the pass has
// taken (now is the pass start: a later collection decides finality and its
// retry interval at its own start), until the pass budget is used.
func runArchiveCollectionPass(ctx context.Context, jobs []*storage.RunArchiveCollectionIntent, now time.Time, retry func(context.Context, *storage.RunArchiveCollectionIntent, time.Time) error) error {
	started := time.Now()
	var failures []error
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		elapsed := time.Since(started)
		if elapsed >= archiveCollectionPassBudget {
			break
		}
		jobCtx, cancelJob := context.WithTimeout(ctx, archiveCollectionJobTimeout)
		err := retry(jobCtx, job, now.Add(elapsed))
		cancelJob()
		if err != nil {
			failures = append(failures, fmt.Errorf("collection %s: %w", job.TestID, err))
		}
	}
	return errors.Join(failures...)
}

func (tr *TestRunner) retryRunArchiveCollection(ctx context.Context, base *distributedExecutionBackend, listed *storage.RunArchiveCollectionIntent, now time.Time) (attemptErr error) {
	if listed == nil {
		return nil
	}
	ctx, cancel := tr.archiveOperationContext(ctx)
	defer cancel()
	// The collection root is chosen from the row as listed and confirmed
	// under its source fence below. That fence is taken before any attempt is
	// claimed, so a busy source (a frozen worker still holding its root's
	// fence) costs no attempt. Another slot's run that this controller may not
	// recover is left before any fence is taken, so a live worker's root fence
	// is never contended for it.
	archiveRoot := tr.runnerArchiveRoot()
	if listedRow, err := tr.testStore.GetTest(listed.TestID); err == nil && listedRow != nil {
		if listedRow.ExecutionSlot != tr.runnerExecutionSlot() && !tr.archiveRecoveryMayWriteRow(ctx, listedRow) {
			return nil
		}
		archiveRoot = tr.archiveCollectionRoot(listedRow)
	}
	lockCtx, lockCancel := context.WithTimeout(ctx, time.Second)
	release, err := lockArchivePublicationSourceInRoot(lockCtx, archiveRoot, listed.TestID)
	lockCancel()
	// A busy source waits a second, then this collection is left for the next
	// pass. The lock wait reports its deadline from the clock, so it can expire
	// just before the caller's own timer fires: an elapsed caller deadline is
	// the caller's expiry, not a busy source.
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		if deadline, ok := ctx.Deadline(); ok && !deadline.After(time.Now()) {
			return context.DeadlineExceeded
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	store := tr.archiveCollectionStore()
	intent, err := store.GetRunArchiveCollection(listed.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if intent == nil || intent.IntentToken != listed.IntentToken || intent.Attempts != listed.Attempts || intent.Resolved || intent.Exhausted {
		return nil
	}
	if intent.Attempts > 0 && intent.UpdatedAt.After(now.Add(-archiveFinalizationRetryInterval)) {
		return nil
	}
	row, err := tr.testStore.GetTest(intent.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if row == nil || row.EndTime == nil || !isTerminalTestStatus(row.Status) || normalizeProjectID(row.ProjectID) != normalizeProjectID(intent.ProjectID) || !archiveRunTimestampMatches(row.StartTime, intent.StartTime, tr.testStore) {
		return nil
	}
	// A row whose slot changed since it was listed is collected by the next
	// pass, under the fence of its root then.
	if tr.archiveCollectionRoot(row) != archiveRoot || !tr.archiveRecoveryMayWriteRow(ctx, row) {
		return nil
	}
	test := managedTestFromRecord(row)
	test.remoteArchiveRoot = archiveRoot
	if existing, err := tr.existingCollectedArchive(test); err != nil || existing != nil {
		return err
	}
	lease, owner := "", ""
	if tr.durableExecutionFence {
		_, owner, _, err = tr.generatorExecutionClaim()
		if err != nil {
			return err
		}
		lease = tr.executionLeaseName()
	}
	deadlineNow := now
	if worker := archiveAdoptedWorkerSlot(row); tr.scaleOutEnabled && worker >= 1 && worker != tr.runnerExecutionSlot() {
		// A worker wrote this end time: measure the terminal deadline by the
		// database clock, not this host's.
		if deadlineNow, err = tr.archiveDatabaseNow(ctx, now); err != nil {
			return err
		}
	}
	final := intent.Attempts >= archiveCollectionNetworkAttempts || deadlineNow.Sub(*row.EndTime) >= archiveCollectionTerminalDeadline
	if !final || intent.Attempts == 0 {
		claimed, err := store.ClaimRunArchiveCollectionAttempt(intent.TestID, intent.IntentToken, intent.Attempts, lease, owner)
		if err != nil || !claimed {
			return err
		}
		intent.Attempts++
	}
	// A final cache-only decision consumes no new network attempt. Every terminal
	// failure path is exhausted, including corrupt preexisting sources; cancellation
	// leaves it recoverable by the next owner. A successful outbox insert resolves
	// the intent atomically, so this CAS cannot mark it exhausted afterwards.
	defer func() {
		// A lock inside the stage can report the attempt's deadline from the
		// clock just before its timer fires; that is cancellation too.
		deadlineElapsed := false
		if deadline, ok := ctx.Deadline(); ok && !deadline.After(time.Now()) {
			deadlineElapsed = true
		}
		if final && ctx.Err() == nil && !deadlineElapsed {
			exhausted, err := store.ExhaustRunArchiveCollection(intent.TestID, intent.IntentToken, intent.Attempts, lease, owner)
			attemptErr = errors.Join(attemptErr, err)
			if err == nil && exhausted {
				tr.closeTerminalArchivePlacementWindowIfResolved(intent.TestID)
			}
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	// A committed merged source may have survived a crash before its outbox write.
	// Recover it first, without redownloading or replacing it. For a run adopted
	// from a worker slot on shared staging this is the worker's own source, in
	// the root collected in.
	sourcePath := filepath.Join(archiveRoot, "remote", test.ID)
	if info, statErr := os.Lstat(sourcePath); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("invalid existing collection source")
		}
		creator, ok := tr.archiveStore.(incarnationOrphanArchiveFinalizationStore)
		if !ok {
			return errors.New("fenced orphan publication unavailable")
		}
		return tr.recoverOrphanedLocalRunArchiveUnderSourceFence(ctx, creator, orphanArchiveCandidate{path: sourcePath, identity: info})
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	targets := make([]string, 0, len(intent.Sources))
	for target := range intent.Sources {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	backend := newDistributedExecutionBackend(targets, base.timeout, base.dial)
	// Suppress fresh inventory probes when reconstructing historical provenance.
	test.executionBackend = struct{ testExecutionBackend }{backend}
	test.remoteClientsByTarget = make(map[string]generatorClient, len(targets))
	for _, target := range targets {
		test.remoteClientsByTarget[target] = nil
	}
	if !final {
		clients := dialCollectionTargets(ctx, backend, targets)
		for target, client := range clients {
			test.remoteClientsByTarget[target] = client
		}
		defer func() {
			for _, client := range clients {
				if client != nil {
					_ = client.Close()
				}
			}
		}()
	}
	// A source the run fenced and replaced (HA-17) is an archive-only source,
	// as it is in the live stage: its evidence is collected when it answers,
	// and its absence is recorded as a source that was not collected instead
	// of failing the attempt. An intent written before migration 102 lists
	// none, and every source stays required.
	// A target the run's last durable topology assigns is a participant, even
	// if a stored replaced entry for it was never cleared (a fenced generator
	// later reused as a replacement, then a crash before the set was
	// rewritten): it stays required.
	assigned := continuityAssignedTargets(row.ContinuityCheckpoint)
	for _, target := range intent.ReplacedSources {
		if assigned[target] {
			continue
		}
		if client, expected := test.remoteClientsByTarget[target]; expected {
			if test.remoteArchiveClientsByTarget == nil {
				test.remoteArchiveClientsByTarget = make(map[string]generatorClient, len(intent.ReplacedSources))
			}
			test.remoteArchiveClientsByTarget[target] = client
			delete(test.remoteClientsByTarget, target)
		}
	}
	// Private helper requires the source fence held above; it must not reacquire it.
	record, collectionErr := backend.stageRemoteArchiveUnderSourceFence(ctx, tr, test, row.Status, row.Error, *row.EndTime, !final, nil, true)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if record != nil && collectionErr == nil {
		creator, ok := tr.archiveStore.(incarnationOrphanArchiveFinalizationStore)
		if !ok {
			return errors.New("fenced collection publication unavailable")
		}
		saved, err := creator.SaveArchiveFinalizationJobIfOrphanForRun(&storage.ArchiveFinalizationJob{TestID: test.ID, ProjectID: test.ProjectID, ArchiveRecord: *record, PersistArtifacts: true}, row.StartTime, row.Status, lease, owner)
		if err != nil {
			return err
		}
		if !saved {
			fenced := errors.New("collection publication was fenced")
			if removeErr := tr.removeRefusedCollectionSource(archiveRoot, test.ID, record); removeErr != nil {
				return errors.Join(fenced, removeErr)
			}
			return fenced
		}
		return nil
	}
	return collectionErr
}

// removeRefusedCollectionSource removes the merged source a collection retry
// staged when its publication was refused, with scale-out (M-a). Nothing will
// publish or retire that copy: no job names it, and retention retires only
// published sources. The stage committed it under this root's source fence,
// which the caller still holds, and only into a path that did not exist when
// the attempt started, so it is this attempt's own copy; the run's owner
// collects again from the generators, which keep their sources until a
// publication acknowledges them. Without scale-out the copy stays, as it
// always has, for orphan recovery.
func (tr *TestRunner) removeRefusedCollectionSource(archiveRoot, testID string, record *storage.RunArchiveRecord) error {
	if tr == nil || !tr.scaleOutEnabled || record == nil {
		return nil
	}
	resolved, err := resolveArchiveDirectoryRoot(archiveRoot, false)
	if err != nil {
		return fmt.Errorf("remove refused collection source: %w", err)
	}
	parent := filepath.Join(resolved, "remote")
	staged := filepath.Join(parent, testID)
	if filepath.Clean(strings.TrimSpace(record.ArchivePath)) != staged {
		return nil
	}
	if err := removeArchiveSubdirectory(parent, staged); err != nil {
		return fmt.Errorf("remove refused collection source: %w", err)
	}
	return nil
}

// fencedEvacuationGuardSource is the source that an evacuation guard still in
// the run's continuity column (raw) records as positively fenced, or "" when
// the column holds a continuity checkpoint, nothing, an unreadable record or
// a guard whose source was not fenced. A guard stays in the column only while
// its evacuation is in progress or after it failed closed, whether before or
// after its replacement commit was recorded: a completed evacuation, or a
// successor's roll-forward, replaces the guard with a continuity checkpoint.
// Either way the fenced source never runs the run again.
func fencedEvacuationGuardSource(raw string) string {
	if _, _, err := decodeRunContinuityCheckpoint(raw); err == nil {
		return ""
	}
	var guard runEvacuationCheckpoint
	if json.Unmarshal([]byte(raw), &guard) != nil || guard.SourceFencedAt.IsZero() {
		return ""
	}
	return strings.TrimSpace(guard.Source)
}

// continuityAssignedTargets lists the targets that hold an assignment in a
// run's last durable continuity record (continuityParticipants), except a
// source an interrupted evacuation had positively fenced. A run without
// continuity has none.
func continuityAssignedTargets(raw string) map[string]bool {
	assigned, fenced := continuityParticipants(raw)
	if fenced != "" {
		delete(assigned, fenced)
	}
	return assigned
}

// continuityParticipants lists the targets a run's last durable continuity
// record says ran, or may have run, part of the run: an armed checkpoint's
// shards or, for an interrupted evacuation's journal, its prior topology
// (before and prior shards) and, once the replacement commit may have been
// sent (runEvacuationNextMayHaveRun), its next topology (next, roll-forward
// and restart shards). A replacement a prepared, staged or rolling-back
// journal only staged never ran: CommitWork is sent only after the journal
// records it. fenced is the journal's source when it was positively fenced,
// otherwise "". A run without continuity has no participants.
func continuityParticipants(raw string) (map[string]bool, string) {
	return continuityParticipantsFor(raw, runEvacuationNextMayHaveRun)
}

// continuityParticipantsFor is continuityParticipants with nextMayHaveRun
// deciding whether an evacuation journal's next topology may have run.
func continuityParticipantsFor(raw string, nextMayHaveRun func(runEvacuationCheckpoint) bool) (map[string]bool, string) {
	participants := map[string]bool{}
	add := func(shards map[string][]GeneratorShardSummary) {
		for target := range groupShardTargets(shards) {
			participants[target] = true
		}
	}
	if checkpoint, present, err := decodeRunContinuityCheckpoint(raw); err == nil {
		if present {
			add(checkpoint.Shards)
		}
		return participants, ""
	}
	var guard runEvacuationCheckpoint
	if json.Unmarshal([]byte(raw), &guard) != nil || strings.TrimSpace(guard.Source) == "" {
		return participants, ""
	}
	add(guard.BeforeShards)
	add(guard.Prior.Shards)
	if nextMayHaveRun(guard) {
		add(guard.NextShards)
		if guard.RollForwardCheckpoint != nil {
			add(guard.RollForwardCheckpoint.Shards)
		}
		if guard.RestartCheckpoint != nil {
			add(guard.RestartCheckpoint.Shards)
		}
	}
	fenced := ""
	if !guard.SourceFencedAt.IsZero() {
		fenced = strings.TrimSpace(guard.Source)
	}
	return participants, fenced
}

// runEvacuationNextMayHaveRun reports whether an evacuation journal's next
// topology may have run: its replacement commit was recorded as being sent
// or as done, or its phase is past staging. Only a prepared, staged or
// rolling-back journal that never recorded either (a rollback starts only
// from those) proves its staged replacements ran nothing.
func runEvacuationNextMayHaveRun(guard runEvacuationCheckpoint) bool {
	if !guard.CommittingAt.IsZero() || !guard.ReplacementCommittedAt.IsZero() || !guard.SourceFencedAt.IsZero() {
		return true
	}
	switch guard.Phase {
	case runEvacuationPhasePrepared, runEvacuationPhaseStaged, runEvacuationPhaseRollingBack:
		return false
	}
	return true
}

// groupShardTargets lists the targets that hold a shard.
func groupShardTargets(shards map[string][]GeneratorShardSummary) map[string]bool {
	targets := map[string]bool{}
	for _, group := range shards {
		for _, shard := range group {
			if target := strings.TrimSpace(shard.Target); target != "" {
				targets[target] = true
			}
		}
	}
	return targets
}

func dialCollectionTargets(ctx context.Context, backend *distributedExecutionBackend, targets []string) map[string]generatorClient {
	clients := make(map[string]generatorClient, len(targets))
	var mu sync.Mutex
	var workers sync.WaitGroup
	semaphore := make(chan struct{}, remoteArchiveFetchConcurrency)
	for _, target := range targets {
		workers.Go(func() {
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				return
			}
			if ctx.Err() != nil {
				return
			}
			dialCtx, cancel := context.WithTimeout(ctx, backend.timeout)
			client, err := backend.dial(dialCtx, target)
			cancel()
			if err != nil {
				if client != nil {
					_ = client.Close()
				}
				return
			}
			if client != nil {
				mu.Lock()
				clients[target] = client
				mu.Unlock()
			}
		})
	}
	workers.Wait()
	return clients
}

// archiveRecoveryMayWriteRow reports whether this controller recovers the
// archive work (collection retry, orphaned source) of a terminal row: a row of
// its own slot, where a worker row counts only while it is in its window or
// closed (storage accepts an initial job on either), and for the primary also
// such a worker row once the worker slot's term has ended (SO-30). The
// primary's first fenced write on that work moves the row onto slot 0 (H1),
// after which it is the primary's own row. Generator
// archive artifacts are not fenced by execution epochs, only by the source
// identities in the collection intent, so the primary collects whatever the
// dead slot's generators still retain; what they no longer retain is recorded
// as not collected once the bounded attempts or the terminal deadline run out,
// which exhausts the intent and closes the window.
func (tr *TestRunner) archiveRecoveryMayWriteRow(ctx context.Context, row *storage.TestRecord) bool {
	if tr == nil || row == nil {
		return false
	}
	own := tr.runnerExecutionSlot()
	if row.ExecutionSlot >= 1 {
		if ps := recordEffectivePlacementState(row); ps != "in_window" && ps != "completed" {
			return false
		}
	}
	if row.ExecutionSlot == own {
		return true
	}
	return own == 0 && row.ExecutionSlot >= 1 && tr.archiveAdoptionWorkerTermEnded(ctx, row.ExecutionSlot)
}

// archiveAdoptedWorkerSlot is the worker slot whose archive work the primary
// adopts (SO-30) or has adopted for a terminal row: a worker row's own slot,
// or, once adopted onto slot 0, the worker slot kept in intended_slot
// (adoptWorkerArchiveRowToPrimaryTx). It is 0 for any other row. A slot-0 row
// counts as adopted only while its stored placement is in its window or
// closed: promotion into the window, its close and SetTestExecutionSlot all
// keep intended_slot equal to execution_slot, and a row that ends before its
// window (a pending or granted run cancelled, say) drops its advisory
// intended slot on that terminal write (terminalPlacementStatusAssignment,
// round 4 L-2), so there an intended worker slot on slot 0 is the adoption's
// own record.
func archiveAdoptedWorkerSlot(row *storage.TestRecord) int {
	if row == nil {
		return 0
	}
	if row.ExecutionSlot >= 1 {
		return row.ExecutionSlot
	}
	if row.IntendedSlot < 1 || !isTerminalTestStatus(row.Status) {
		return 0
	}
	if placement := normalizeTestPlacementState(row.PlacementState); placement != "in_window" && placement != "completed" {
		return 0
	}
	return row.IntendedSlot
}

// archiveStagingShared reports whether archive staging is one volume shared by
// every controller. The Helm chart (archiveStaging.persistence.enabled) and
// the Kustomize archive-staging component set APEXLOAD_ARCHIVE_STAGING_DIR
// exactly when they mount the shared archive-staging claim (ReadWriteMany
// under HA) at the archive directory; without it each controller stages on
// its own pod volume. It is read from configuration, never from what exists
// on disk: a slot directory can exist on a per-pod volume too (left by an
// older build, or made by a lock), and a root chosen from the disk could
// change between passes (round 3, M1 and L1). Both set it inside the archive
// directory (<archive dir>/_object_staging), where the claim is mounted; a
// staging directory set outside it is not on that claim, so staging is then
// treated as per-pod, with one warning (round 4, L-3).
func archiveStagingShared() bool {
	staging := strings.TrimSpace(os.Getenv("APEXLOAD_ARCHIVE_STAGING_DIR"))
	if staging == "" {
		return false
	}
	archiveDir := resolveFilesystemArchiveRoot()
	if strings.TrimSpace(archiveDir) != "" {
		// Symbolic links are resolved through the longest existing prefix of
		// each path, so a staging directory not yet created still compares.
		canonicalDir, dirErr := archiveReaderCacheCanonicalRoot(archiveDir)
		canonicalStaging, stagingErr := archiveReaderCacheCanonicalRoot(staging)
		if dirErr == nil && stagingErr == nil {
			if rel, err := filepath.Rel(canonicalDir, canonicalStaging); err == nil && filepath.IsLocal(rel) {
				return true
			}
		}
	}
	archiveStagingOutsideArchiveDirWarning.Do(func() {
		slog.Warn("APEXLOAD_ARCHIVE_STAGING_DIR is outside the archive directory; scale-out archive work treats archive staging as per-pod", "staging_dir", staging, "archive_dir", archiveDir)
	})
	return false
}

var archiveStagingOutsideArchiveDirWarning sync.Once

// archiveCollectionRoot is the archive root this controller collects a
// terminal row's archive in, under that root's source fence: its own slot's
// root, except that with scale-out on and shared archive staging
// (archiveStagingShared) the primary collects a run it adopts or adopted from
// a worker slot in that worker slot's root. There it finds what the worker
// verified into its collection cache and a merged source the worker
// committed before it died (M-b), and that slot's next holder, or the
// primary's own cleanup while the slot stays vacant, retires the copies. With
// per-pod staging the worker's root is not on the primary's volume, and the
// primary collects in its own root, where its own cleanup and source
// retention find them; the run stays the primary's, so no later holder of the
// worker slot needs files only the primary has (H1). The choice depends only
// on configuration and on the row's adopted slot, which adoption keeps, so it
// is the same on every pass (L1); with scale-out off it is always the
// controller's own root, as before (L4).
func (tr *TestRunner) archiveCollectionRoot(row *storage.TestRecord) string {
	own := tr.runnerExecutionSlot()
	if own != 0 || !tr.scaleOutEnabled || !archiveStagingShared() {
		return resolveSlottedArchiveRoot(own)
	}
	if worker := archiveAdoptedWorkerSlot(row); worker >= 1 {
		return resolveSlottedArchiveRoot(worker)
	}
	return resolveSlottedArchiveRoot(own)
}

// archiveDatabaseNow reads the database clock, or returns fallback from a
// store without one.
func (tr *TestRunner) archiveDatabaseNow(ctx context.Context, fallback time.Time) (time.Time, error) {
	clock, ok := tr.testStore.(interface {
		DatabaseNowContext(ctx context.Context) (time.Time, error)
	})
	if !ok || clock == nil {
		return fallback, nil
	}
	var now time.Time
	err := tr.trackDurableWrite(func() error {
		var readErr error
		now, readErr = clock.DatabaseNowContext(ctx)
		return readErr
	})
	return now, err
}
