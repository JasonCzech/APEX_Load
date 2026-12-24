package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// A run whose shakeout needs an app file that is not at its device cloud yet
// stays PENDING while the controller uploads it: an upload can take many
// minutes, and no start request, promotion pass or slot grant waits for it,
// nor is capacity held for it. The upload belongs to the run and to the
// controller's term. It keeps the reference on the run's groups and wakes
// the queue; a controller that takes over a PENDING run without a reference
// starts it again. A run without a shakeout uploads while it prepares
// (uploadDeviceApps), which is on its own goroutine already.

const (
	pendingDeviceAppUploadReasonPrefix = "waiting for the app upload"
	// maxDeviceAppRunUploads bounds the PENDING runs that upload at once;
	// the others wait in the queue for one of them to end.
	maxDeviceAppRunUploads = 4
	deviceAppUploadPoll    = 250 * time.Millisecond
	deviceAppSaveRetryMax  = 5 * time.Second
)

var (
	// errDeviceAppRunGone ends the upload of a run that was stopped, deleted
	// or is no longer this controller's.
	errDeviceAppRunGone = errors.New("the run no longer waits for its app")
	// errDeviceAppReplaced ends the upload of a file its group no longer
	// opens, after an edit of the run.
	errDeviceAppReplaced = errors.New("the group names another app")
)

// deviceAppRunUpload is the upload of one PENDING run's app files.
type deviceAppRunUpload struct {
	test *ManagedTest
	// term is the lease term the upload belongs to; nil without a durable
	// execution fence.
	term *executionLeaseTerm
}

// shakeoutLacksDeviceAppLocked reports whether starting the run runs a
// shakeout that would open an app file no upload has replaced, or whose
// upload may be in another account by now.
func shakeoutLacksDeviceAppLocked(test *ManagedTest, opts StartTestOptions) bool {
	if opts.prepareOnly || !test.ScriptShakeout || startOptionsWithAuthorization(test, opts).OverrideScriptShakeoutError ||
		test.StartAuthorization != nil && scriptShakeoutPassAllows(test.StartAuthorization.ScriptShakeoutPass) {
		return false
	}
	// A run from a review waits for one pass of its upload, which compares
	// the provider accounts and sends nothing when they are the same.
	recheck := test.Status == "SHAKEOUT_REVIEW" || test.recheckDeviceApps
	return slices.ContainsFunc(test.Groups, func(group TestGroup) bool {
		_, has := deviceAppFile(group.script)
		return has && (recheck || !uploadedDeviceAppFits(group.script, group.DeviceApp))
	})
}

// parkForDeviceAppUploadLocked keeps a run in the queue while its app is
// uploaded, and starts the upload unless one is under way. It reports
// whether the start ends here. A run that is uploading is held whatever its
// options say, so its app is never uploaded twice. Caller holds tr.mu,
// which the pending transition releases while it saves.
func (tr *TestRunner) parkForDeviceAppUploadLocked(test *ManagedTest, opts StartTestOptions, expectedTerm *executionLeaseTerm) (bool, error) {
	uploading := tr.deviceAppUploads[test.ID] != nil
	if !uploading && !shakeoutLacksDeviceAppLocked(test, opts) {
		return false, nil
	}
	if opts.prepareOnly {
		return false, fmt.Errorf("%w: its app is still being uploaded to the device provider; prepare it again when that is done", errPreparationCapacityUnavailable)
	}
	authorization := cloneQueuedStartAuthorization(test.StartAuthorization)
	actor, actorChanged := applyTestStartedByActor(test, opts.actor)
	applyRequestedStartAuthorizations(test, opts, time.Now().UTC())
	if err := tr.markTestPendingLockedWithExpectedTerm(test, deviceAppUploadReasonLocked(test), expectedTerm); err != nil {
		test.StartAuthorization = authorization
		if actorChanged {
			restoreTestStartedByActor(test, actor)
		}
		return false, err
	}
	tr.startDeviceAppUploadLocked(test, expectedTerm)
	return true, nil
}

func (tr *TestRunner) parkPendingForDeviceAppUpload(id string, term executionLeaseTerm) (bool, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	test := tr.tests[id]
	if test == nil || test.Status != "PENDING" {
		return false, nil
	}
	return tr.parkForDeviceAppUploadLocked(test, StartTestOptions{}, &term)
}

func deviceAppUploadReasonLocked(test *ManagedTest) string {
	var files []string
	for _, group := range test.Groups {
		file, has := deviceAppFile(group.script)
		if !has || uploadedDeviceAppFits(group.script, group.DeviceApp) {
			continue
		}
		if text := file.FileName + " to " + deviceAppProvider(group.script); !slices.Contains(files, text) {
			files = append(files, text)
		}
	}
	if len(files) == 0 {
		return pendingDeviceAppUploadReasonPrefix
	}
	return pendingDeviceAppUploadReasonPrefix + ": " + strings.Join(files, ", ")
}

func (tr *TestRunner) startDeviceAppUploadLocked(test *ManagedTest, expectedTerm *executionLeaseTerm) {
	if tr.shuttingDown || tr.tests[test.ID] != test || test.Status != "PENDING" || tr.deviceAppUploads[test.ID] != nil ||
		len(tr.deviceAppUploads) >= maxDeviceAppRunUploads {
		return
	}
	ctx, cancel := tr.executionOperationContext(context.Background())
	upload := &deviceAppRunUpload{test: test}
	if tr.durableExecutionFence {
		term, ok := executionLeaseTermFromContext(ctx)
		if !ok || expectedTerm != nil && term != *expectedTerm {
			cancel()
			return
		}
		upload.term = &term
	}
	if ctx.Err() != nil {
		cancel()
		return
	}
	if tr.deviceAppUploads == nil {
		tr.deviceAppUploads = map[string]*deviceAppRunUpload{}
	}
	tr.deviceAppUploads[test.ID] = upload
	// Counted for shutdown with the promotion reruns: it writes to the store.
	tr.promotePendingReruns.Add(1)
	go func() {
		defer cancel()
		tr.runDeviceAppUpload(ctx, upload)
		// The queue goes on with this run, with one that waited for an upload
		// to end, or, after a change of term, with a new upload.
		tr.promotePendingTests()
		tr.refreshPendingQueueMetadata()
	}()
}

func (tr *TestRunner) runDeviceAppUpload(ctx context.Context, upload *deviceAppRunUpload) {
	defer tr.promotePendingReruns.Done()
	test := upload.test
	defer func() {
		tr.mu.Lock()
		if tr.deviceAppUploads[test.ID] == upload {
			delete(tr.deviceAppUploads, test.ID)
		}
		tr.mu.Unlock()
	}()
	startedAt := time.Now().UTC()
	var report *ScriptShakeoutReport
	err := tr.waitForDeviceAppStart(ctx, test.ID)
	if err == nil {
		report, err = tr.uploadPendingDeviceApps(ctx, upload, startedAt)
	}
	switch {
	case err != nil:
		slog.Info("the app upload of a pending test stopped", "test_id", test.ID, "reason", err)
	case report != nil:
		slog.Warn("the app upload of a pending test failed", "test_id", test.ID, "error", report.Results[0].Error)
		tr.recordSystemTestAudit("test.script_shakeout.review", "blocked", test, map[string]any{"report": *report})
		var term executionLeaseTerm
		if upload.term != nil {
			term = *upload.term
		}
		if err := tr.advanceActiveSequentialPlanShakeoutReview(test.ID, formatScriptShakeoutEvidence(*report), term); err != nil && !errors.Is(err, errNotExecutionLeader) {
			slog.Warn("sequential execution-plan SHAKEOUT_REVIEW advance failed after a failed app upload", "test_id", test.ID, "error", err)
		}
		tr.recordScheduledShakeoutReview(test.ID, formatScriptShakeoutEvidence(*report), term)
	default:
		tr.mu.Lock()
		test.recheckDeviceApps = false
		if tr.tests[test.ID] == test && test.Status == "PENDING" && strings.HasPrefix(test.PendingReason, pendingDeviceAppUploadReasonPrefix) {
			if err := tr.markTestPendingLockedWithExpectedTerm(test, "ready to start when the queue advances", upload.term); err != nil {
				// The next promotion replaces the reason.
				slog.Warn("could not clear the app upload from a pending test's reason", "test_id", test.ID, "error", err)
			}
		}
		tr.mu.Unlock()
	}
}

// waitForDeviceAppStart waits until the start that put the run into the queue
// has returned. The scheduler holds the run's lifecycle until the occurrence
// and the schedule say that the run is queued; an upload that ended before
// that would have its result overwritten.
func (tr *TestRunner) waitForDeviceAppStart(ctx context.Context, id string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		select {
		case <-tr.shutdownDone():
			cancel(errRunnerShuttingDown)
		case <-ctx.Done():
		}
	}()
	unlock, err := tr.lockTestLifecycleControl(ctx, id)
	if err != nil {
		return context.Cause(ctx)
	}
	unlock()
	return nil
}

// uploadPendingDeviceApps uploads the run's app files until each group has
// the one its script names. A failed upload moves the run to the review a
// failed shakeout gets and returns its report; an error says why the upload
// ended without either.
func (tr *TestRunner) uploadPendingDeviceApps(ctx context.Context, upload *deviceAppRunUpload, startedAt time.Time) (*ScriptShakeoutReport, error) {
	uploaded := map[deviceAppKey]*DeviceAppUpload{}
	accountKey := tr.deviceAppAccountKey()
	for {
		// A pass that finds every group settled ends it: an edit during the
		// uploads is seen by the next pass.
		settled := true
		for _, job := range tr.deviceAppJobs(upload.test) {
			jobCtx, release := tr.watchDeviceAppJob(ctx, upload, job)
			done, err := tr.uploadRunDeviceApp(jobCtx, job, accountKey, uploaded)
			cause := context.Cause(jobCtx)
			release()
			switch {
			case cause != nil:
				err = cause
			case err != nil:
				report := &ScriptShakeoutReport{StartedAt: startedAt, EndedAt: time.Now().UTC(), Summary: scriptShakeoutFailedSummary,
					Results: []ScriptShakeoutResult{{GroupName: "device app", Status: "failed", Error: err.Error()}}}
				if err = tr.updateUploadingRun(ctx, upload, job, func() (func(), error) { return tr.reviewFailedDeviceAppLocked(upload.test, *report) }); err == nil {
					return report, nil
				}
			case done == job.kept:
			default:
				settled = false
				err = tr.updateUploadingRun(ctx, upload, job, func() (func(), error) { return tr.keepPendingDeviceAppLocked(upload.test, job, done) })
			}
			if errors.Is(err, errDeviceAppReplaced) {
				settled = false
				break
			}
			if err != nil {
				return nil, err
			}
		}
		if settled {
			return nil, nil
		}
	}
}

// watchDeviceAppJob is a context that ends when the run stops waiting for
// the job's file, with why as its cause.
func (tr *TestRunner) watchDeviceAppJob(ctx context.Context, upload *deviceAppRunUpload, job deviceAppJob) (context.Context, func()) {
	jobCtx, cancel := context.WithCancelCause(ctx)
	ended := func() bool {
		tr.mu.RLock()
		defer tr.mu.RUnlock()
		err := tr.deviceAppJobErrorLocked(upload, job)
		if err != nil {
			cancel(err)
		}
		return err != nil
	}
	if ended() {
		return jobCtx, func() { cancel(nil) }
	}
	go func() {
		ticker := time.NewTicker(deviceAppUploadPoll)
		defer ticker.Stop()
		for {
			select {
			case <-jobCtx.Done():
				return
			case <-tr.shutdownDone():
				cancel(errRunnerShuttingDown)
				return
			case <-ticker.C:
				if ended() {
					return
				}
			}
		}
	}()
	return jobCtx, func() { cancel(nil) }
}

// deviceAppJobErrorLocked says why the run no longer waits for the job's
// file, if it does not.
func (tr *TestRunner) deviceAppJobErrorLocked(upload *deviceAppRunUpload, job deviceAppJob) error {
	test := upload.test
	switch {
	case tr.shuttingDown:
		return errRunnerShuttingDown
	case tr.tests[test.ID] != test || test.Status != "PENDING":
		return errDeviceAppRunGone
	case test.StopAt != nil && !test.StopAt.IsZero() && !time.Now().Before(*test.StopAt):
		// The queue ends a run whose stop_at has passed.
		return errDeviceAppRunGone
	case job.index >= len(test.Groups) || test.Groups[job.index].Name != job.group ||
		scriptDeviceAppSource(test.Groups[job.index].script) != scriptDeviceAppSource(job.script):
		return errDeviceAppReplaced
	}
	return nil
}

// updateUploadingRun changes and saves the run under the upload's term. A
// save that fails is tried again while the run still waits for the job's
// file, so a finished upload is not lost to a store that is briefly away.
// change returns how to undo it.
func (tr *TestRunner) updateUploadingRun(ctx context.Context, upload *deviceAppRunUpload, job deviceAppJob, change func() (undo func(), err error)) error {
	attempt := func() error {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tr.deviceAppJobErrorLocked(upload, job); err != nil {
			return err
		}
		claimed, err := tr.claimPassiveExecutionFenceLocked(upload.test, upload.term)
		if err != nil {
			return err
		}
		if claimed {
			defer releasePassiveExecutionFenceLocked(upload.test)
		}
		undo, err := change()
		if err != nil {
			undo()
		}
		return err
	}
	for delay := 100 * time.Millisecond; ; delay = min(2*delay, deviceAppSaveRetryMax) {
		err := attempt()
		if err == nil || ctx.Err() != nil || errors.Is(err, errDeviceAppReplaced) || errors.Is(err, errDeviceAppRunGone) ||
			errors.Is(err, errRunnerShuttingDown) || errors.Is(err, errNotExecutionLeader) {
			return err
		}
		slog.Warn("could not save a pending test's app upload; trying again", "test_id", upload.test.ID, "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tr.shutdownDone():
			return errRunnerShuttingDown
		case <-time.After(delay):
		}
	}
}

func (tr *TestRunner) keepPendingDeviceAppLocked(test *ManagedTest, job deviceAppJob, done *DeviceAppUpload) (func(), error) {
	group := &test.Groups[job.index]
	previous, kept := group.DeviceApp, *done
	group.DeviceApp = &kept
	err := tr.persistManagedTestVUserScale(test)
	if err == nil {
		// A row read before this save must not take the reference away again.
		test.grantStateSeq = tr.grantStateSeq.Add(1)
		slog.Info("device app ready", "test", test.ID, "group", job.group, "provider", kept.Provider, "ref", kept.Ref)
	}
	return func() { group.DeviceApp = previous }, err
}

// reviewFailedDeviceAppLocked puts a PENDING run in the review a failed
// shakeout gets: a person decides whether it goes on.
func (tr *TestRunner) reviewFailedDeviceAppLocked(test *ManagedTest, report ScriptShakeoutReport) (func(), error) {
	status, since, reason, position, message := test.Status, test.PendingSince, test.PendingReason, test.QueuePosition, test.Error
	authorization := cloneQueuedStartAuthorization(test.StartAuthorization)
	test.Status, test.PendingSince, test.PendingReason, test.QueuePosition = "SHAKEOUT_REVIEW", nil, "", 0
	test.Error = formatScriptShakeoutEvidence(report)
	setQueuedStartAuthorizationPendingReason(test, "")
	err := tr.saveManagedTestRecord(test)
	if err == nil {
		test.grantStateSeq = tr.grantStateSeq.Add(1)
		tr.broadcastEvent("script_shakeout_failed", cloneManagedTestLifecycleEvent(test))
	}
	return func() {
		test.Status, test.PendingSince, test.PendingReason, test.QueuePosition, test.Error = status, since, reason, position, message
		test.StartAuthorization = authorization
	}, err
}
