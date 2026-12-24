package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

var errStopAtWindowExpired = errors.New("stop_at execution window expired")

func stopAtOverheadWindows(startDelay string, resourceBaseline bool, groups []TestGroup) (preOverhead, postOverhead time.Duration) {
	preBaseline, postBaseline := testexec.ResourceBaselineWindows(resourceBaseline)
	preOverhead = testexec.StartDelayWindow(startDelay) + preBaseline
	postOverhead = maxGroupRampDown(groups) + postBaseline
	return preOverhead, postOverhead
}

func stopAtOverheadWindowsFromEntries(startDelay string, resourceBaseline bool, groups []CreateGroupEntry) (preOverhead, postOverhead time.Duration) {
	preBaseline, postBaseline := testexec.ResourceBaselineWindows(resourceBaseline)
	preOverhead = testexec.StartDelayWindow(startDelay) + preBaseline
	maxRamp := time.Duration(0)
	for _, group := range groups {
		if len(group.Stages) > 0 || strings.TrimSpace(group.RampDown) == "" {
			continue
		}
		if parsed, err := time.ParseDuration(strings.TrimSpace(group.RampDown)); err == nil && parsed > maxRamp {
			maxRamp = parsed
		}
	}
	postOverhead = maxRamp + postBaseline
	return preOverhead, postOverhead
}

func maxTestGroupStartOffset(groups []TestGroup) (time.Duration, string) {
	maxOffset := time.Duration(0)
	maxName := ""
	for index, group := range groups {
		offset := groupStartOffsetDuration(group)
		if offset > maxOffset {
			maxOffset = offset
			maxName = strings.TrimSpace(group.Name)
			if maxName == "" {
				maxName = fmt.Sprintf("group[%d]", index)
			}
		}
	}
	return maxOffset, maxName
}

func maxCreateEntryStartOffset(groups []CreateGroupEntry) (time.Duration, string) {
	maxOffset := time.Duration(0)
	maxName := ""
	for index, group := range groups {
		offset, err := time.ParseDuration(strings.TrimSpace(group.StartOffset))
		if err != nil || offset <= 0 {
			continue
		}
		if offset > maxOffset {
			maxOffset = offset
			maxName = strings.TrimSpace(group.Name)
			if maxName == "" {
				maxName = fmt.Sprintf("group[%d]", index)
			}
		}
	}
	return maxOffset, maxName
}

func resolveStopAtActiveDuration(
	stopAt, anchorStart time.Time,
	terminationMode, startDelay string,
	resourceBaseline bool,
	preOverhead, postOverhead, maxStartOffset time.Duration,
	maxOffsetGroup string,
) (time.Duration, time.Time, error) {
	stopAt = atMicrosecond(stopAt.UTC())
	anchorStart = atMicrosecond(anchorStart.UTC())
	if !stopAt.After(anchorStart) {
		return 0, time.Time{}, fmt.Errorf("%w: stop_at (%s) must be after the run start time (%s)",
			errStopAtWindowExpired, stopAt.Format(time.RFC3339), anchorStart.Format(time.RFC3339))
	}
	loadCutoff := stopAt.Add(-postOverhead)
	activeDuration := loadCutoff.Sub(anchorStart) - preOverhead
	if activeDuration <= 0 {
		totalOverhead := preOverhead + postOverhead
		if totalOverhead > 0 {
			return 0, time.Time{}, fmt.Errorf("%w: stop_at (%s) must leave positive active run time after %s of start delay, resource baseline, and ramp-down windows",
				errStopAtWindowExpired, stopAt.Format(time.RFC3339), totalOverhead.Round(time.Millisecond))
		}
		return 0, time.Time{}, fmt.Errorf("%w: stop_at (%s) must be after the run start time (%s)",
			errStopAtWindowExpired, stopAt.Format(time.RFC3339), anchorStart.Format(time.RFC3339))
	}
	if dsl.CanonicalTerminationMode(terminationMode) != dsl.TerminationIterations && maxStartOffset > activeDuration {
		return 0, time.Time{}, fmt.Errorf("%w: stop_at (%s) leaves %s of active load time, which is shorter than group %q start_offset (%s)",
			errStopAtWindowExpired, stopAt.Format(time.RFC3339), activeDuration.Round(time.Millisecond), maxOffsetGroup, maxStartOffset)
	}
	return activeDuration, loadCutoff, nil
}

func validateStopAtTrafficProfileDuration(activeDuration time.Duration, terminationMode string, profile *TrafficProfile) error {
	if profile == nil || strings.TrimSpace(profile.TargetDuration) == "" {
		return nil
	}
	if dsl.CanonicalTerminationMode(terminationMode) == dsl.TerminationIterations {
		return nil
	}
	profileDur, err := time.ParseDuration(strings.TrimSpace(profile.TargetDuration))
	if err != nil {
		return fmt.Errorf("traffic_profile.target_duration must be a positive Go duration: %w", err)
	}
	if profileDur <= 0 {
		return errors.New("traffic_profile.target_duration must be a positive Go duration")
	}
	if activeDuration > profileDur {
		return fmt.Errorf("stop_at active duration (%s) exceeds traffic_profile.target_duration (%s)",
			activeDuration.Round(time.Millisecond), profileDur)
	}
	return nil
}

// stopAtTrafficProfileDuration is the length a stop-at run's profile bounds
// its load to, when it has one.
func stopAtTrafficProfileDuration(terminationMode string, profile *TrafficProfile) (time.Duration, bool) {
	if profile == nil || strings.TrimSpace(profile.TargetDuration) == "" || dsl.CanonicalTerminationMode(terminationMode) == dsl.TerminationIterations {
		return 0, false
	}
	profileDur, err := time.ParseDuration(strings.TrimSpace(profile.TargetDuration))
	return profileDur, err == nil && profileDur > 0
}

func resolveCreateStopAtActiveDuration(
	stopAt, anchorStart time.Time,
	terminationMode, startDelay string,
	resourceBaseline bool,
	groups []CreateGroupEntry,
	trafficProfile *TrafficProfile,
) (time.Duration, time.Time, error) {
	preOverhead, postOverhead := stopAtOverheadWindowsFromEntries(startDelay, resourceBaseline, groups)
	maxOffset, maxGroup := maxCreateEntryStartOffset(groups)
	activeDur, loadCutoff, err := resolveStopAtActiveDuration(stopAt, anchorStart, terminationMode, startDelay, resourceBaseline, preOverhead, postOverhead, maxOffset, maxGroup)
	if err != nil {
		return 0, time.Time{}, err
	}
	if err := validateStopAtTrafficProfileDuration(activeDur, terminationMode, trafficProfile); err != nil {
		return 0, time.Time{}, err
	}
	return activeDur, loadCutoff, nil
}

func stopAtEffectiveAnchor(test *ManagedTest, anchorStart time.Time) time.Time {
	effective := atMicrosecond(anchorStart.UTC())
	if test != nil {
		if test.ScheduledStartAt == nil && !test.CreatedAt.IsZero() {
			if created := atMicrosecond(test.CreatedAt.UTC()); effective.Before(created) {
				effective = created
			}
		}
		if !test.stopAtMinAnchorAt.IsZero() && effective.Before(test.stopAtMinAnchorAt) {
			effective = test.stopAtMinAnchorAt
		}
	}
	return effective
}

func grantStopAtMinAnchorLocked(test *ManagedTest, issuedAt time.Time) time.Time {
	var minAnchor time.Time
	if !issuedAt.IsZero() {
		minAnchor = atMicrosecond(issuedAt.UTC())
	}
	if test != nil && !test.CreatedAt.IsZero() {
		if created := atMicrosecond(test.CreatedAt.UTC()); minAnchor.IsZero() || minAnchor.Before(created) {
			minAnchor = created
		}
	}
	if issuedAt.IsZero() && test != nil && test.StopAt != nil && !test.StopAt.IsZero() &&
		test.TrafficProfile != nil && strings.TrimSpace(test.TrafficProfile.TargetDuration) != "" &&
		dsl.CanonicalTerminationMode(test.TerminationMode) != dsl.TerminationIterations {
		if profileDur, err := time.ParseDuration(strings.TrimSpace(test.TrafficProfile.TargetDuration)); err == nil && profileDur > 0 {
			preOverhead, postOverhead := stopAtOverheadWindows(test.StartDelay, test.ResourceBaseline, test.Groups)
			preOverhead += goalCalibrationWindow(test)
			profileFloor := atMicrosecond(test.StopAt.UTC()).Add(-postOverhead - preOverhead - profileDur)
			if minAnchor.IsZero() || minAnchor.Before(profileFloor) {
				minAnchor = profileFloor
			}
		}
	}
	return minAnchor
}

func stopAtEffectiveNowForMinAnchor(now, minAnchor time.Time) time.Time {
	effective := atMicrosecond(now.UTC())
	if !minAnchor.IsZero() && effective.Before(minAnchor) {
		return atMicrosecond(minAnchor.UTC())
	}
	return effective
}

func resolveManagedTestStopAtActiveDuration(test *ManagedTest, anchorStart time.Time) (time.Duration, time.Time, error) {
	if test == nil || test.StopAt == nil || test.StopAt.IsZero() {
		return 0, time.Time{}, nil
	}
	effectiveAnchor := stopAtEffectiveAnchor(test, anchorStart)
	preOverhead, postOverhead := stopAtOverheadWindows(test.StartDelay, test.ResourceBaseline, test.Groups)
	// Pre-run calibration runs before the load: until it has finished, the
	// load must leave room for it too. The duration is resolved again when
	// the load starts, which gives back what calibration did not use.
	calibration := goalCalibrationWindow(test)
	preOverhead += calibration
	maxOffset, maxGroup := maxTestGroupStartOffset(test.Groups)
	activeDur, loadCutoff, err := resolveStopAtActiveDuration(*test.StopAt, effectiveAnchor, test.TerminationMode, test.StartDelay, test.ResourceBaseline, preOverhead, postOverhead, maxOffset, maxGroup)
	if err != nil {
		if calibration > 0 {
			// Say so when the time kept for calibration is what the run
			// lacks: without it the same stop time would do.
			if _, _, plain := resolveStopAtActiveDuration(*test.StopAt, effectiveAnchor, test.TerminationMode, test.StartDelay, test.ResourceBaseline, preOverhead-calibration, postOverhead, maxOffset, maxGroup); plain == nil {
				return 0, time.Time{}, fmt.Errorf("%w; up to %s before the load starts is kept for goal calibration", err, calibration.Round(time.Second))
			}
		}
		return 0, time.Time{}, err
	}
	if test.goalCalibrationSpent {
		// Calibration used less than it was given, and the rest is back
		// with the load. A run planned to its profile's full length would
		// now outrun the profile by that much: it keeps the profile's
		// length and ends that much before the stop time instead.
		if profileDur, ok := stopAtTrafficProfileDuration(test.TerminationMode, test.TrafficProfile); ok && activeDur > profileDur && activeDur-profileDur <= goalCalibrationBudget(test) {
			activeDur = profileDur
		}
	}
	if err := validateStopAtTrafficProfileDuration(activeDur, test.TerminationMode, test.TrafficProfile); err != nil {
		return 0, time.Time{}, err
	}
	return activeDur, loadCutoff, nil
}

func stopAtStartWindowError(test *ManagedTest, now time.Time) error {
	if test == nil || test.StopAt == nil || test.StopAt.IsZero() {
		return nil
	}
	_, _, err := resolveManagedTestStopAtActiveDuration(test, now)
	return err
}

func stopAtProjectMaxDurationError(test *ManagedTest, now time.Time, projectQuota projectQuotaEvidence) error {
	if test == nil || test.StopAt == nil || test.StopAt.IsZero() {
		return nil
	}
	quota, ok := projectQuota.quotaFor(test)
	if !ok || quota.maxTestDuration <= 0 {
		return nil
	}
	var quotaDur time.Duration
	if dsl.CanonicalTerminationMode(test.TerminationMode) == dsl.TerminationIterations {
		quotaDur = atMicrosecond(test.StopAt.UTC()).Sub(stopAtEffectiveAnchor(test, now))
	} else {
		activeDur, _, err := resolveManagedTestStopAtActiveDuration(test, now)
		if err != nil {
			return err
		}
		// Time calibration is given and does not use goes back to the
		// load: the quota is held against the longest the load can become.
		quotaDur = activeDur + goalCalibrationWindow(test)
		// A load planned for a traffic profile never outruns the profile.
		if profileDur, ok := stopAtTrafficProfileDuration(test.TerminationMode, test.TrafficProfile); ok && activeDur <= profileDur && quotaDur > profileDur {
			quotaDur = profileDur
		}
	}
	return enforceTestQuotaWithProjectQuota(projectQuotaSnapshot{maxTestDuration: quota.maxTestDuration}, 0, quotaDur, "QUEUED")
}

func testStopAtLoadCutoff(test *ManagedTest) (time.Time, bool) {
	if test == nil || test.StopAt == nil || test.StopAt.IsZero() {
		return time.Time{}, false
	}
	_, postOverhead := stopAtOverheadWindows(test.StartDelay, test.ResourceBaseline, test.Groups)
	return atMicrosecond(test.StopAt.UTC()).Add(-postOverhead), true
}

type stopAtDurationSnapshot struct {
	applied      bool
	duration     time.Duration
	durationStr  string
	groupTargets []string
}

func recomputeManagedTestDurationForStopAtLocked(test *ManagedTest, actualStart time.Time) (stopAtDurationSnapshot, error) {
	if test == nil || test.StopAt == nil || test.StopAt.IsZero() {
		return stopAtDurationSnapshot{}, nil
	}
	activeDur, _, err := resolveManagedTestStopAtActiveDuration(test, actualStart)
	if err != nil {
		return stopAtDurationSnapshot{}, err
	}
	if dsl.CanonicalTerminationMode(test.TerminationMode) == dsl.TerminationIterations {
		return stopAtDurationSnapshot{}, nil
	}
	snap := stopAtDurationSnapshot{
		applied:      true,
		duration:     test.Duration,
		durationStr:  test.DurationStr,
		groupTargets: make([]string, len(test.Groups)),
	}
	for i := range test.Groups {
		snap.groupTargets[i] = test.Groups[i].TargetDuration
	}
	test.Duration = activeDur
	test.DurationStr = activeDur.String()
	for i := range test.Groups {
		remaining := max(time.Duration(0), activeDur-groupStartOffsetDuration(test.Groups[i]))
		test.Groups[i].TargetDuration = remaining.String()
	}
	return snap, nil
}

// settleStopAtDuration shortens a run with a stop_at to the time left, and
// saves it. It comes after whatever can hold the run up before its load
// clock is set, such as an app upload.
func (tr *TestRunner) settleStopAtDuration(test *ManagedTest, before string) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if test.StopAt == nil || test.StopAt.IsZero() {
		return nil
	}
	snap, err := recomputeManagedTestDurationForStopAtLocked(test, atMicrosecond(time.Now().UTC()))
	if err != nil || !snap.applied || test.Duration == snap.duration {
		return err
	}
	if err := tr.saveManagedTestRecord(test); err != nil {
		restoreManagedTestDurationSnapshotLocked(test, snap)
		return fmt.Errorf("persist stop_at duration before %s: %w", before, err)
	}
	return nil
}

func restoreManagedTestDurationSnapshotLocked(test *ManagedTest, snap stopAtDurationSnapshot) {
	if test == nil || !snap.applied {
		return
	}
	test.Duration = snap.duration
	test.DurationStr = snap.durationStr
	for i := range snap.groupTargets {
		if i < len(test.Groups) {
			test.Groups[i].TargetDuration = snap.groupTargets[i]
		}
	}
}

func remainingStopAtDurationAfterResumeLocked(test *ManagedTest, now time.Time, newCumulativePause time.Duration) (time.Duration, bool, error) {
	if test == nil || test.StopAt == nil || test.StopAt.IsZero() {
		return 0, false, nil
	}
	preOverhead, postOverhead := stopAtOverheadWindows(test.StartDelay, test.ResourceBaseline, test.Groups)
	stopAt := atMicrosecond(test.StopAt.UTC())
	loadCutoff := stopAt.Add(-postOverhead)
	now = atMicrosecond(now.UTC())
	if !now.Before(loadCutoff) {
		return 0, false, fmt.Errorf("%w: test stop_at load cutoff (%s) has already passed; stop the run instead of resuming",
			errStopAtWindowExpired, loadCutoff.Format(time.RFC3339))
	}
	if dsl.CanonicalTerminationMode(test.TerminationMode) == dsl.TerminationIterations {
		return 0, false, nil
	}
	startedAt := now
	if test.StartedAt != nil && !test.StartedAt.IsZero() {
		startedAt = atMicrosecond(test.StartedAt.UTC())
	}
	newBaseDuration := loadCutoff.Sub(startedAt) - newCumulativePause - preOverhead
	if newBaseDuration <= 0 {
		return 0, false, fmt.Errorf("%w: remaining time before stop_at (%s) cannot complete the remaining startup and baseline windows",
			errStopAtWindowExpired, stopAt.Format(time.RFC3339))
	}
	maxOffset, maxGroup := maxTestGroupStartOffset(test.Groups)
	if maxOffset > newBaseDuration {
		return 0, false, fmt.Errorf("%w: remaining time before stop_at (%s) leaves %s of active load, shorter than group %q start_offset (%s)",
			errStopAtWindowExpired, stopAt.Format(time.RFC3339), newBaseDuration.Round(time.Millisecond), maxGroup, maxOffset)
	}
	return newBaseDuration, true, nil
}

func waitForWallClockDeadline(ctx context.Context, deadline time.Time) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return ctx.Err() == nil
		}
		// Bound individual sleeps so monotonic/wall-clock drift (e.g. VM pause)
		// re-evaluates wall-clock time periodically before the target instant.
		wait := min(remaining, 30*time.Second)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

func (tr *TestRunner) shouldTriggerStopAtAtLoadCutoff(test *ManagedTest) bool {
	if tr == nil || test == nil {
		return false
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if tr.tests[test.ID] != test || test.StopAt == nil || isTerminalTestStatus(test.Status) {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(test.Status))
	if status == "STOPPING" || testLoadEndedLocked(test) {
		return false
	}
	if dsl.CanonicalTerminationMode(test.TerminationMode) == dsl.TerminationIterations {
		return true
	}
	if status == "PAUSED" || status == "SHAKEOUT" || status == "SHAKEOUT_REVIEW" || status == "INITIALIZING" {
		return true
	}
	return test.stopAtDurationAdjustFallback
}

func stopAtHasFixedDurationGroup(test *ManagedTest) bool {
	if test == nil {
		return false
	}
	for _, g := range test.Groups {
		if javaHostSettings(g) != nil || strings.EqualFold(strings.TrimSpace(g.Protocol), "jmeter") {
			return true
		}
		if g.script != nil && (g.script.Config.JMeter != nil || dsl.RequiresJMeterMessaging(g.script)) {
			return true
		}
	}
	return false
}

func applyStopAtContinuityFlags(ckpt *runContinuityCheckpoint, fallback, triggered bool) bool {
	if ckpt == nil {
		return false
	}
	if ckpt.StopAtDurationAdjustFallback == fallback && ckpt.StopAtTriggered == triggered {
		return false
	}
	ckpt.StopAtDurationAdjustFallback = fallback
	ckpt.StopAtTriggered = triggered
	return true
}

func stampStopAtFlagsOnCheckpointJSON(raw string, fallback, triggered bool) (string, bool, bool) {
	if strings.TrimSpace(raw) == "" {
		return raw, false, false
	}
	if checkpoint, present, decodeErr := decodeRunContinuityCheckpoint(raw); decodeErr == nil && present {
		if !applyStopAtContinuityFlags(&checkpoint, fallback, triggered) {
			return raw, false, true
		}
		encoded, err := json.Marshal(checkpoint)
		if err != nil {
			return raw, false, false
		}
		return string(encoded), true, true
	}
	var guard runEvacuationCheckpoint
	if json.Unmarshal([]byte(raw), &guard) != nil || guard.Source == "" || (guard.Version != 2 && !supportedRunEvacuationCheckpointVersion(guard.Version)) {
		return raw, false, false
	}
	changed := applyStopAtContinuityFlags(&guard.Prior, fallback, triggered)
	if applyStopAtContinuityFlags(guard.RollForwardCheckpoint, fallback, triggered) {
		changed = true
	}
	if applyStopAtContinuityFlags(guard.RestartCheckpoint, fallback, triggered) {
		changed = true
	}
	if !changed {
		return raw, false, true
	}
	encoded, err := json.Marshal(guard)
	if err != nil {
		return raw, false, false
	}
	return string(encoded), true, true
}

func (tr *TestRunner) syncStopAtContinuityState(test *ManagedTest) string {
	if tr == nil || test == nil || tr.testStore == nil || !tr.durableExecutionFence || tr.leadership == nil {
		return ""
	}
	store, ok := tr.testStore.(interface {
		CompareAndSwapTestContinuityCheckpointIfLeaseHeld(string, string, string, string, string) (storage.TestStatusTransitionResult, error)
	})
	if !ok {
		return ""
	}
	_, ownerID, _, err := tr.generatorExecutionClaim()
	if err != nil || strings.TrimSpace(ownerID) == "" {
		return ""
	}
	latestPersisted := ""
	for attempt := 0; attempt < 6; attempt++ {
		unlockCAS := tr.lockContinuityCAS(test.ID)
		tr.mu.RLock()
		testID := test.ID
		wantFallback := test.stopAtDurationAdjustFallback
		wantTriggered := test.stopAtTriggered
		expected := test.continuityCheckpoint
		evacActive := test.evacuationActive > 0
		stillSame := tr.tests[testID] == test && !isTerminalTestStatus(test.Status)
		tr.mu.RUnlock()
		if !stillSame || evacActive || strings.TrimSpace(expected) == "" {
			unlockCAS()
			return latestPersisted
		}
		nextRaw, changed, ok := stampStopAtFlagsOnCheckpointJSON(expected, wantFallback, wantTriggered)
		if !ok || !changed {
			if ok && !changed {
				tr.mu.Lock()
				if tr.tests[testID] == test && test.continuityCheckpoint == expected &&
					test.stopAtDurationAdjustFallback == wantFallback && test.stopAtTriggered == wantTriggered {
					test.stopAtContinuityDirty = false
				}
				tr.mu.Unlock()
			}
			unlockCAS()
			return latestPersisted
		}
		var result storage.TestStatusTransitionResult
		if writeErr := tr.trackDurableWrite(func() error {
			var err error
			result, err = store.CompareAndSwapTestContinuityCheckpointIfLeaseHeld(testID, expected, nextRaw, tr.executionLeaseName(), ownerID)
			return err
		}); writeErr != nil {
			unlockCAS()
			return latestPersisted
		}
		if result == storage.TestStatusTransitionUpdated {
			latestPersisted = nextRaw
			tr.mu.Lock()
			if tr.tests[testID] == test && test.continuityCheckpoint == expected {
				curFallback := test.stopAtDurationAdjustFallback
				curTriggered := test.stopAtTriggered
				setContinuityCheckpointLocked(test, nextRaw)
				tr.bumpContinuityStateSeqLocked(test)
				test.stopAtDurationAdjustFallback = curFallback
				test.stopAtTriggered = curTriggered
				if curFallback != wantFallback || curTriggered != wantTriggered {
					test.stopAtContinuityDirty = true
				}
			}
			needsAnother := tr.tests[testID] == test && !isTerminalTestStatus(test.Status) &&
				(test.stopAtDurationAdjustFallback != wantFallback || test.stopAtTriggered != wantTriggered)
			tr.mu.Unlock()
			unlockCAS()
			if !needsAnother {
				return latestPersisted
			}
			continue
		}
		unlockCAS()
		time.Sleep(10 * time.Millisecond)
	}
	return latestPersisted
}

func (tr *TestRunner) shouldTriggerStopAtDuringTeardownWindow(test *ManagedTest) bool {
	return tr.shouldTriggerStopAtAtLoadCutoff(test)
}

func (tr *TestRunner) shouldTriggerStopAtBackstop(test *ManagedTest) bool {
	if tr == nil || test == nil {
		return false
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if tr.tests[test.ID] != test || test.StopAt == nil || isTerminalTestStatus(test.Status) {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(test.Status))
	if status == "STOPPING" || testLoadEndedLocked(test) {
		return false
	}
	if test.multiEngine != nil {
		if _, reached := test.multiEngine.DurationDeadline(); reached {
			return false
		}
	} else {
		if test.remoteFinalizing {
			return false
		}
		if len(test.remoteClientsByTarget) > 0 {
			allComplete := true
			for target := range test.remoteClientsByTarget {
				state := test.remoteTargetStates[target]
				if !strings.EqualFold(state, "complete") && !strings.EqualFold(state, "completed") {
					allComplete = false
					break
				}
			}
			if allComplete {
				return false
			}
		}
	}
	return status == "RUNNING" || status == "PAUSED" || status == "INITIALIZING"
}

func (tr *TestRunner) stopAtBackstopDeadline(test *ManagedTest, stopAt time.Time) time.Time {
	if tr == nil || test == nil {
		return stopAt.Add(250 * time.Millisecond)
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if test.multiEngine != nil {
		return stopAt.Add(250 * time.Millisecond)
	}
	expectedEnd := stopAt
	if test.StartedAt != nil && !test.StartedAt.IsZero() {
		preOverhead, postOverhead := stopAtOverheadWindows(test.StartDelay, test.ResourceBaseline, test.Groups)
		computed := atMicrosecond(test.StartedAt.UTC()).Add(preOverhead + test.Duration + test.CumulativePause + postOverhead)
		if computed.After(expectedEnd) {
			expectedEnd = computed
		}
	}
	return expectedEnd.Add(15 * time.Second)
}

func (tr *TestRunner) syncInitialStopAtDuration(
	ctx context.Context,
	test *ManagedTest,
	expectedGeneration uint64,
	distributed bool,
	adjustFn func(duration time.Duration) error,
) {
	if tr == nil || test == nil || adjustFn == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	needsContinuitySync := false
	func() {
		unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(test.ID)
		defer unlockRuntimeAdj()
		unlockControl, err := tr.lockTestLifecycleControl(ctx, test.ID)
		if err != nil {
			return
		}
		defer unlockControl()
		if distributed {
			unlockTopology := tr.lockDistributedTopologyReadControl(test.ID)
			defer unlockTopology()
		}
		if ctx.Err() != nil || !tr.isExecutionLeader() {
			return
		}
		tr.mu.RLock()
		status := strings.ToUpper(strings.TrimSpace(test.Status))
		stillSyncable := tr.tests[test.ID] == test &&
			!isTerminalTestStatus(status) && status != "STOPPING" &&
			!test.remoteFinalizing &&
			!test.stopAtDurationAdjustFallback &&
			test.Duration > 0 &&
			(expectedGeneration == 0 || test.executionGeneration == expectedGeneration) &&
			(test.executionCtx == nil || test.executionCtx.Err() == nil)
		targetDur := test.Duration
		tr.mu.RUnlock()
		if !stillSyncable {
			return
		}
		if adjErr := adjustFn(targetDur); adjErr != nil {
			tr.mu.Lock()
			if tr.tests[test.ID] == test && !isTerminalTestStatus(test.Status) {
				tr.markStopAtDurationAdjustFallbackLocked(test)
				needsContinuitySync = distributed
			}
			tr.mu.Unlock()
		}
	}()
	if needsContinuitySync {
		tr.syncStopAtContinuityState(test)
	}
}

func (tr *TestRunner) stopTestForStopAtCutoff(ctx context.Context, test *ManagedTest) bool {
	if tr == nil || test == nil {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := 0; attempt < 8; attempt++ {
		tr.mu.Lock()
		if tr.tests[test.ID] != test || isTerminalTestStatus(test.Status) || strings.EqualFold(strings.TrimSpace(test.Status), "STOPPING") {
			tr.mu.Unlock()
			return true
		}
		tr.setStopAtTriggeredLocked(test, true)
		testID := test.ID
		tr.mu.Unlock()

		tr.syncStopAtContinuityState(test)
		err := tr.stopTestWithContext(ctx, testID, true)
		if err == nil {
			return true
		}
		tr.mu.Lock()
		stillOpen := tr.tests[testID] == test && !isTerminalTestStatus(test.Status) && !strings.EqualFold(strings.TrimSpace(test.Status), "STOPPING")
		if stillOpen {
			tr.setStopAtTriggeredLocked(test, false)
		}
		tr.mu.Unlock()
		if !stillOpen {
			return true
		}
		tr.syncStopAtContinuityState(test)
		if errors.Is(err, errStartAdmissionEvidenceStale) && ctx.Err() == nil {
			timer := time.NewTimer(50 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
				continue
			}
		}
		slog.Warn("automatic stop_at cutoff could not stop run; will retry", "test_id", testID, "error", err)
		return false
	}
	return false
}

func (tr *TestRunner) armStopAtSupervisor(ctx context.Context, test *ManagedTest) {
	if tr == nil || test == nil {
		return
	}
	tr.mu.RLock()
	if test.StopAt == nil || test.StopAt.IsZero() {
		tr.mu.RUnlock()
		return
	}
	stopAt := atMicrosecond(test.StopAt.UTC())
	_, postOverhead := stopAtOverheadWindows(test.StartDelay, test.ResourceBaseline, test.Groups)
	tr.mu.RUnlock()
	if ctx == nil {
		ctx = context.Background()
	}
	loadCutoff := stopAt.Add(-postOverhead)

	go func() {
		if !waitForWallClockDeadline(ctx, loadCutoff) {
			return
		}
		if tr.shouldTriggerStopAtAtLoadCutoff(test) {
			if tr.stopTestForStopAtCutoff(ctx, test) {
				return
			}
		}
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			backstopDeadline := tr.stopAtBackstopDeadline(test, stopAt)
			if !time.Now().Before(backstopDeadline) {
				if tr.shouldTriggerStopAtBackstop(test) {
					if !tr.stopTestForStopAtCutoff(ctx, test) && ctx.Err() == nil {
						retryTimer := time.NewTimer(100 * time.Millisecond)
						select {
						case <-ctx.Done():
							retryTimer.Stop()
						case <-retryTimer.C:
							_ = tr.stopTestForStopAtCutoff(ctx, test)
						}
					}
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if tr.shouldTriggerStopAtDuringTeardownWindow(test) {
					if tr.stopTestForStopAtCutoff(ctx, test) {
						return
					}
				}
			}
		}
	}()
}

func (tr *TestRunner) failScheduledRunBeforeExecutionWithTerm(id, message string, expectedTerm *executionLeaseTerm) error {
	if err := tr.validateExpectedStartTerm(expectedTerm); err != nil {
		return err
	}
	tr.mu.Lock()
	current := tr.tests[id]
	if current == nil || current.StartedAt != nil || current.cancel != nil || current.executionCtx != nil || strings.ToUpper(strings.TrimSpace(current.Status)) != "SCHEDULED" {
		tr.mu.Unlock()
		return nil
	}
	if _, claimErr := tr.claimPassiveExecutionFenceLocked(current, expectedTerm); claimErr != nil {
		tr.mu.Unlock()
		return claimErr
	}
	tr.mu.Unlock()
	return tr.completeTestRunWithPendingPromotion(current, "FAILED", time.Now().UTC(), strings.TrimSpace(message), nil, false)
}
