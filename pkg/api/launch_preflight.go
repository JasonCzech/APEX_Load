package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/storage"
)

type LaunchPreflightRequest struct {
	Intent           string     `json:"intent,omitempty"`
	ScheduledStartAt *time.Time `json:"scheduled_start_at,omitempty"`
	CreateTestRequest
}

func (req *LaunchPreflightRequest) UnmarshalJSON(data []byte) error {
	var envelope struct {
		Intent           string     `json:"intent,omitempty"`
		ScheduledStartAt *time.Time `json:"scheduled_start_at,omitempty"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return err
	}
	var createReq CreateTestRequest
	if err := json.Unmarshal(data, &createReq); err != nil {
		return err
	}
	req.Intent = envelope.Intent
	req.ScheduledStartAt = envelope.ScheduledStartAt
	req.CreateTestRequest = createReq
	if req.ScheduledStartAt != nil {
		req.CreateTestRequest.ScheduledStartAt = cloneTimePtr(req.ScheduledStartAt)
	}
	return nil
}

type LaunchWindow struct {
	OpenEnded       bool      `json:"open_ended,omitempty"`
	StartAt         time.Time `json:"start_at"`
	EndAt           time.Time `json:"end_at,omitempty"`
	DurationSeconds int       `json:"duration_seconds"`
}

// Open-ended capacity occupancy has no predicted finish or execution cutoff.
func (w LaunchWindow) MarshalJSON() ([]byte, error) {
	type plain LaunchWindow
	var end *time.Time
	if !w.OpenEnded {
		end = &w.EndAt
	}
	return json.Marshal(struct {
		plain
		End *time.Time `json:"end_at,omitempty"`
	}{plain(w), end})
}

type LaunchConflict struct {
	Code                string     `json:"code"`
	Severity            string     `json:"severity"`
	Source              string     `json:"source,omitempty"`
	ResourceID          string     `json:"resource_id,omitempty"`
	Message             string     `json:"message"`
	StartsAt            *time.Time `json:"starts_at,omitempty"`
	EndsAt              *time.Time `json:"ends_at,omitempty"`
	RequiredGenerators  int        `json:"required_generators,omitempty"`
	AvailableGenerators int        `json:"available_generators,omitempty"`
}

type LaunchPreflightResponse struct {
	PodPlacements     []PodCapacityPreview `json:"pod_placements,omitempty"`
	Intent            string               `json:"intent,omitempty"`
	Decision          string               `json:"decision"`
	StartNowAllowed   bool                 `json:"start_now_allowed"`
	ScheduleAllowed   bool                 `json:"schedule_allowed"`
	QueueAllowed      bool                 `json:"queue_allowed"`
	QueueReason       string               `json:"queue_reason,omitempty"`
	CandidateWindow   LaunchWindow         `json:"candidate_window"`
	CapacityAdvisory  *CapacityAdvisory    `json:"capacity_advisory,omitempty"`
	BlockingConflicts []LaunchConflict     `json:"blocking_conflicts,omitempty"`
	Warnings          []LaunchConflict     `json:"warnings,omitempty"`
	// RecommendedAssignment is populated when the launch is blocked so operators
	// get a concrete recovery path (recommended generator count/targets) rather
	// than just a wall. Mirrors the recommendation returned by the estimate API.
	RecommendedAssignment *AssignmentRecommendation `json:"recommended_assignment,omitempty"`
	// CalibrationSeconds is the time pre-run goal calibration is given
	// before the load starts; it is part of the candidate window. Zero when
	// the run does not calibrate.
	CalibrationSeconds int `json:"calibration_seconds,omitempty"`
}

type launchCapacityEvent struct {
	ID                 string
	Source             string
	Title              string
	ProjectID          string
	StartAt            time.Time
	EndAt              time.Time
	Generators         int
	VUsers             int
	ApprovedQuotaBurst bool
	// GroupProfileKnown distinguishes a segmented run whose groups have all
	// ended from a legacy event that has no per-group profile. Without it, an
	// empty active-group slice incorrectly falls back to the whole-run demand.
	GroupProfileKnown bool
	Groups            []launchGroupCapacity
}

type launchGroupCapacity struct {
	StartAt             time.Time
	EndAt               time.Time
	VUsers              int
	ReleaseAt           time.Time
	BeforeReleaseVUsers int
}

func launchCapacityAt(event launchCapacityEvent, sample time.Time) (int, int) {
	if len(event.Groups) == 0 && !event.GroupProfileKnown {
		return event.Generators, event.VUsers
	}
	vusers := 0
	for _, group := range event.Groups {
		if (group.StartAt.IsZero() || !sample.Before(group.StartAt)) && sample.Before(group.EndAt) {
			groupVUsers := group.VUsers
			if !group.ReleaseAt.IsZero() && sample.Before(group.ReleaseAt) {
				groupVUsers = maxInt(groupVUsers, group.BeforeReleaseVUsers)
			}
			vusers = saturatingAddNonNegative(vusers, groupVUsers)
		}
	}
	if vusers <= 0 || event.VUsers <= 0 {
		if sample.Before(event.EndAt) && event.Generators > 0 {
			return 1, 0
		}
		return 0, 0
	}
	generators := int(math.Ceil(float64(event.Generators) * float64(vusers) / float64(event.VUsers)))
	return maxInt(1, generators), vusers
}

func launchGroupCapacities(test *ManagedTest, start, now time.Time) []launchGroupCapacity {
	if test != nil && test.TerminationMode == "iterations" {
		endAt := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
		if test.StopAt != nil && !test.StopAt.IsZero() {
			stopAt := atMicrosecond(test.StopAt.UTC())
			if stopAt.After(start) {
				endAt = stopAt
			} else {
				endAt = start.Add(time.Second)
			}
		}
		groups := make([]launchGroupCapacity, 0, len(test.Groups))
		for _, g := range test.Groups {
			groups = append(groups, launchGroupCapacity{StartAt: start, EndAt: endAt, VUsers: g.VUsers})
		}
		return groups
	}

	if test == nil {
		return nil
	}
	var stopCap time.Time
	if test.StopAt != nil && !test.StopAt.IsZero() {
		stopCap = atMicrosecond(test.StopAt.UTC())
	}
	pause := test.CumulativePause
	if test.PausedAt != nil && !test.PausedAt.IsZero() {
		pause += max(time.Duration(0), now.Sub(*test.PausedAt))
	}
	preBaseline, _ := testexec.ResourceBaselineWindows(test.ResourceBaseline)
	// Calibration runs before the start delay and the load: the groups'
	// VUsers are placed after it, where the window has them.
	offset := goalCalibrationWindow(test) + testexec.StartDelayWindow(test.StartDelay) + preBaseline + pause
	groups := make([]launchGroupCapacity, 0, len(test.Groups))
	for _, group := range test.Groups {
		if group.RuntimeState == "ended" {
			continue
		}
		duration, rampDown := groupCapacityDuration(group, test.Duration)
		reserved := group.VUsers
		if group.stageDriven && group.currentVUsers > reserved {
			reserved = group.currentVUsers
		}
		groupOffset := groupStartOffsetDuration(group)
		endOffset := minCapacityDuration(test.Duration, groupOffset+duration+rampDown)
		capacity := launchGroupCapacity{
			StartAt: start.Add(offset + groupOffset).UTC(),
			EndAt:   start.Add(offset + endOffset).UTC(),
			VUsers:  reserved,
		}
		if !stopCap.IsZero() && capacity.EndAt.After(stopCap) {
			if stopCap.After(capacity.StartAt) {
				capacity.EndAt = stopCap
			} else {
				continue
			}
		}
		if ramp, ok := test.VUserRamps[group.Name]; ok && ramp.StartVUsers > ramp.TargetVUsers {
			rampDuration := time.Duration(ramp.RampDurationSeconds) * time.Second
			if rampDuration <= 0 {
				rampDuration, _ = time.ParseDuration(ramp.RampDuration)
			}
			capacity.VUsers = ramp.TargetVUsers
			capacity.BeforeReleaseVUsers = ramp.StartVUsers
			capacity.ReleaseAt = ramp.StartedAt.Add(rampDuration).UTC()
		}
		groups = append(groups, capacity)
	}
	return groups
}

func groupCapacityDuration(group TestGroup, scenarioDuration time.Duration) (time.Duration, time.Duration) {
	duration := effectiveGroupDuration(group, scenarioDuration)
	rampDown, _ := time.ParseDuration(group.RampDown)
	if staged, ok := fixedLoadStageDuration(group.Stages); ok {
		duration = staged
		// A staged duration already includes authored ramp-down stages.
		rampDown = 0
	}
	offset := groupStartOffsetDuration(group)
	remaining := max(time.Duration(0), scenarioDuration-offset)
	return minCapacityDuration(duration, remaining), minCapacityDuration(rampDown, max(time.Duration(0), remaining-duration))
}

func fixedLoadStageDuration(stages []storage.LoadStage) (time.Duration, bool) {
	if len(stages) == 0 {
		return 0, false
	}
	var total time.Duration
	for _, stage := range stages {
		duration, err := time.ParseDuration(strings.TrimSpace(stage.Duration))
		if err != nil || duration <= 0 || duration > time.Duration(math.MaxInt64)-total {
			return 0, false
		}
		total += duration
	}
	return total, total > 0
}

func minCapacityDuration(left, right time.Duration) time.Duration {
	if left < right {
		return left
	}
	return right
}

func managedGroupPeakVUsers(groups []TestGroup, scenarioDuration time.Duration) int {
	base := time.Unix(0, 0).UTC()
	windows := make([]launchGroupCapacity, 0, len(groups))
	for _, group := range groups {
		duration, rampDown := groupCapacityDuration(group, scenarioDuration)
		startOffset := groupStartOffsetDuration(group)
		endOffset := minCapacityDuration(scenarioDuration, startOffset+duration+rampDown)
		if endOffset <= startOffset {
			continue
		}
		reserved := group.VUsers
		if group.stageDriven && group.currentVUsers > reserved {
			reserved = group.currentVUsers
		}
		windows = append(windows, launchGroupCapacity{
			StartAt: base.Add(startOffset),
			EndAt:   base.Add(endOffset),
			VUsers:  reserved,
		})
	}
	return launchGroupPeakVUsers(windows)
}

func separateObserverPeakVUsers(groups []TestGroup, scenarioDuration time.Duration) int {
	observers := make([]TestGroup, 0, len(groups))
	for _, group := range groups {
		if group.Role == GroupRoleObserver || strings.EqualFold(strings.TrimSpace(group.Role), "observer") {
			observers = append(observers, group)
		}
	}
	if len(observers) == 0 {
		return 0
	}
	return managedGroupPeakVUsers(observers, scenarioDuration)
}

func admissionVUserCeiling(test *ManagedTest) int {
	if test == nil {
		return 0
	}
	stagedGroups := stagePeakGroupsForPlacement(test.Groups, test.ScenarioMode)
	basePeak := trafficProfileCapacityVUsers(test.TrafficProfile, stagedGroups, test.Duration, test.GoalConfig)
	if basePeak <= 0 || test.TerminationMode == "iterations" {
		basePeak = max(basePeak, test.TotalVUsers)
	}
	goalScenarioPeak := 0
	if test.GoalConfig != nil && test.GoalConfig.MaxVUsers != nil && *test.GoalConfig.MaxVUsers > 0 {
		goalScenarioPeak = saturatingAddNonNegative(*test.GoalConfig.MaxVUsers, separateObserverPeakVUsers(stagePeakGroupsForPlacement(test.Groups, "vuser_driven"), test.Duration))
	}
	return saturatingAddNonNegative(max(basePeak, goalScenarioPeak), recoverySpareVUsers(test))
}

func managedTestCapacityVUsers(test *ManagedTest) int {
	if test == nil {
		return 0
	}
	peak := trafficProfileCapacityVUsers(test.TrafficProfile, test.Groups, test.Duration, test.GoalConfig)
	if peak <= 0 {
		peak = test.TotalVUsers
	}
	// A goal run's max_vusers is not counted here (baseline): each goal
	// scale-up passes the quota check itself. Scale-out admission counts it
	// through admissionVUserCeiling (TestRunner.admissionQuotaVUsers).
	return saturatingAddNonNegative(peak, recoverySpareVUsers(test))
}

func reservedRuntimeCapacityVUsers(test *ManagedTest) int {
	if test == nil {
		return 0
	}
	return max(managedTestCapacityVUsers(test), max(test.reservedVUsers, test.inFlightGrantReservationVUsers))
}

func launchGroupPeakVUsers(groups []launchGroupCapacity) int {
	peak := 0
	samples := make([]time.Time, 0, len(groups))
	for _, group := range groups {
		samples = append(samples, group.StartAt)
	}
	for _, sample := range samples {
		total := 0
		for _, group := range groups {
			if !group.StartAt.IsZero() && sample.Before(group.StartAt) {
				continue
			}
			if !group.EndAt.IsZero() && !sample.Before(group.EndAt) {
				continue
			}
			groupVUsers := group.VUsers
			if !group.ReleaseAt.IsZero() && sample.Before(group.ReleaseAt) {
				groupVUsers = maxInt(groupVUsers, group.BeforeReleaseVUsers)
			}
			total = saturatingAddNonNegative(total, groupVUsers)
		}
		peak = maxInt(peak, total)
	}
	return peak
}

func launchEventPeakVUsers(groups []launchGroupCapacity, fallback int) int {
	if len(groups) == 0 {
		return fallback
	}
	return launchGroupPeakVUsers(groups)
}

// launchWindowEvidence is the durable state needed by a launch-window
// evaluation. It is loaded before taking tr.mu so a slow SQLite/PostgreSQL
// query cannot stall unrelated runner reads and lifecycle updates.
type launchWindowEvidence struct {
	window         LaunchWindow
	occurrenceKeys map[string]struct{}
	occurrenceErr  error
	boundTimeslots []*storage.CapacityReservation
	reservationErr error
	projectQuota   projectQuotaEvidence
}

func (tr *TestRunner) loadLaunchWindowEvidence(window LaunchWindow) launchWindowEvidence {
	window.StartAt = window.StartAt.UTC()
	window.EndAt = window.EndAt.UTC()
	evidence := launchWindowEvidence{
		window:         window,
		occurrenceKeys: make(map[string]struct{}),
	}
	if tr == nil {
		return evidence
	}
	if store := tr.scenarioStore; store != nil {
		var occurrences []*storage.ScenarioScheduleOccurrence
		var err error
		if windowStore, ok := store.(scenarioScheduleOccurrenceWindowStore); ok {
			// Projection starts one minute before the candidate window so it can
			// include the cron minute containing a non-minute-aligned start.
			occurrences, err = windowStore.ListScenarioScheduleOccurrencesByTimeRange(storage.AllProjects, window.StartAt.Add(-time.Minute), window.EndAt)
		} else {
			occurrences, err = store.ListAllScenarioScheduleOccurrences()
		}
		if err != nil {
			evidence.occurrenceErr = err
			slog.Warn("launch window: schedule-occurrence lookup failed", "error", err)
		} else {
			for _, occurrence := range occurrences {
				if occurrence != nil {
					evidence.occurrenceKeys[runCalendarOccurrenceKey(occurrence.ScheduleID, occurrence.PlannedAt)] = struct{}{}
				}
			}
		}
	}
	if store := tr.reservationStore; store != nil {
		evidence.boundTimeslots, evidence.reservationErr = store.ListCapacityReservationsByTimeRange(storage.AllProjects, window.StartAt, window.EndAt)
		if evidence.reservationErr != nil {
			slog.Warn("launch window: bound-timeslot lookup failed; failing closed", "error", evidence.reservationErr)
		}
	}
	return evidence
}

func (tr *TestRunner) loadLaunchWindowEvidenceForProject(window LaunchWindow, projectID, poolID string) launchWindowEvidence {
	evidence := tr.loadLaunchWindowEvidence(window)
	evidence.projectQuota = loadProjectQuotaEvidence(tr.projectStore, projectID, poolID)
	return evidence
}

// loadLaunchWindowEvidenceWithBoundTimeslot also pins the run's named
// reservation. An actual-time launch can intentionally fall outside a future
// planned slot; the window query alone would then omit that row and collapse a
// precise "no longer fits" result into the misleading "no longer available".
func (tr *TestRunner) loadLaunchWindowEvidenceWithBoundTimeslot(window LaunchWindow, timeslotID string) launchWindowEvidence {
	evidence := tr.loadLaunchWindowEvidence(window)
	timeslotID = strings.TrimSpace(timeslotID)
	if tr == nil || tr.reservationStore == nil || timeslotID == "" {
		return evidence
	}
	for _, reservation := range evidence.boundTimeslots {
		if reservation != nil && strings.TrimSpace(reservation.ID) == timeslotID {
			return evidence
		}
	}
	reservation, err := tr.reservationStore.GetCapacityReservation(timeslotID)
	if err != nil {
		// A successful range read followed by a named-row miss is authoritative:
		// the binding was deleted. Other lookup failures leave the evidence
		// incomplete and must be retried rather than reported as a deletion.
		if evidence.reservationErr == nil && !errors.Is(err, sql.ErrNoRows) {
			evidence.reservationErr = err
		}
		return evidence
	}
	if reservation != nil {
		evidence.boundTimeslots = append(evidence.boundTimeslots, reservation)
	}
	return evidence
}

func (tr *TestRunner) loadLaunchWindowEvidenceWithBoundTimeslotForProject(window LaunchWindow, timeslotID, projectID, poolID string) launchWindowEvidence {
	evidence := tr.loadLaunchWindowEvidenceWithBoundTimeslot(window, timeslotID)
	evidence.projectQuota = loadProjectQuotaEvidence(tr.projectStore, projectID, poolID)
	return evidence
}

// covers reports whether the durable query range contains every instant needed
// by a later in-memory evaluation. Callers snapshot the candidate under a read
// lock, load evidence without tr.mu, then verify coverage after taking the
// write lock. A concurrent duration/config edit therefore causes a retry/error
// instead of silently evaluating the expanded window with incomplete data.
func (evidence launchWindowEvidence) covers(window LaunchWindow) bool {
	if evidence.window.StartAt.IsZero() || evidence.window.EndAt.IsZero() {
		return false
	}
	return !window.StartAt.UTC().Before(evidence.window.StartAt) &&
		!window.EndAt.UTC().After(evidence.window.EndAt)
}

// startLaunchEvidenceRetryError separates unavailable/incoherent storage
// evidence from an authoritative admission rejection. Callers must retain and
// retry queued work for these errors; a successfully-read missing row or real
// capacity conflict remains a permanent gate result.
func startLaunchEvidenceRetryError(test *ManagedTest, start time.Time, evidence launchWindowEvidence) error {
	if test == nil {
		return nil
	}
	window := launchWindowForTest(test, start.UTC())
	if !evidence.covers(window) {
		return errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("launch evidence no longer covers the run window"))
	}
	if evidence.occurrenceErr != nil {
		return errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("load scheduled-run evidence: %w", evidence.occurrenceErr))
	}
	if evidence.reservationErr != nil {
		return errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("load capacity reservation evidence: %w", evidence.reservationErr))
	}
	if evidence.projectQuota.err != nil {
		if errors.Is(evidence.projectQuota.err, sql.ErrNoRows) {
			return fmt.Errorf("project %q no longer exists", evidence.projectQuota.projectID)
		}
		return errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("load project quota evidence: %w", evidence.projectQuota.err))
	}
	return nil
}

func boundTimeslotBoundariesFromEvidence(evidence launchWindowEvidence) []time.Time {
	if evidence.reservationErr != nil {
		return nil
	}
	out := make([]time.Time, 0, len(evidence.boundTimeslots)*2)
	for _, timeslot := range evidence.boundTimeslots {
		if !launchEvidenceTimeslotBound(timeslot) {
			continue
		}
		out = append(out, timeslot.StartAt.UTC(), timeslot.EndAt.UTC())
	}
	return out
}

func boundTimeslotsActiveAtFromEvidence(evidence launchWindowEvidence, at time.Time) ([]*storage.CapacityReservation, error) {
	if evidence.reservationErr != nil {
		return nil, evidence.reservationErr
	}
	out := make([]*storage.CapacityReservation, 0)
	for _, timeslot := range evidence.boundTimeslots {
		if !launchEvidenceTimeslotBound(timeslot) || at.Before(timeslot.StartAt) || !at.Before(timeslot.EndAt) {
			continue
		}
		out = append(out, timeslot)
	}
	return out, nil
}

func launchEvidenceTimeslotBound(timeslot *storage.CapacityReservation) bool {
	return timeslot != nil && timeslot.ApprovalState == "approved" && timeslot.BoundTestID != nil && strings.TrimSpace(*timeslot.BoundTestID) != ""
}

func (tr *TestRunner) PreflightLaunch(req LaunchPreflightRequest) (*LaunchPreflightResponse, error) {
	now := time.Now().UTC()
	start := now
	scheduledRequested := req.ScheduledStartAt != nil
	if scheduledRequested {
		start = req.ScheduledStartAt.UTC()
	}

	createReq := req.CreateTestRequest
	createReq.buildReferenceAt = now
	if scheduledRequested {
		createReq.ScheduledStartAt = cloneTimePtr(req.ScheduledStartAt)
	}
	preview, buildSnapshot, buildRevision, err := tr.buildManagedTestFromSnapshot(createReq, "launch-preflight", "DRAFT")
	if err != nil {
		return nil, err
	}
	window := launchWindowForTest(preview, start)
	blocking := make([]LaunchConflict, 0)
	warnings := make([]LaunchConflict, 0)

	// All static launch checks run against the immutable request snapshot. Java
	// approval verification can read the authoring-session store and a cold local
	// runtime check can launch a JVM health probe; neither is safe under the live
	// runner mutex. Generator placement uses the same snapshot's capacity rows and
	// cached inventory, which are fenced again below before the result is returned.
	if preview.CapacityAdvisory != nil && preview.CapacityAdvisory.RequiresOverride {
		blocking = append(blocking, LaunchConflict{
			Code:                "capacity_shortfall",
			Severity:            "blocking",
			Source:              "capacity_advisory",
			Message:             fmt.Sprintf("Capacity advisory recommends %d load generators but only %d are available.", preview.CapacityAdvisory.RecommendedGenerators, preview.CapacityAdvisory.AvailableGenerators),
			RequiredGenerators:  preview.CapacityAdvisory.RecommendedGenerators,
			AvailableGenerators: preview.CapacityAdvisory.AvailableGenerators,
		})
	}
	if conflict := browserDensityGovernanceLaunchConflict(preview.CapacityAdvisory); conflict != nil {
		blocking = append(blocking, *conflict)
	}
	if conflicts := externalRunnerLaunchConflicts(preview.Groups); len(conflicts) > 0 {
		blocking = append(blocking, conflicts...)
	}
	if conflicts := importPromotionLaunchConflicts(preview.Groups); len(conflicts) > 0 {
		blocking = append(blocking, conflicts...)
	}
	if warning := tr.runContinuityLaunchWarning(preview); warning != nil {
		warnings = append(warnings, *warning)
	}
	warnings = append(warnings, observerIdentityOverlapLaunchWarnings(preview.Groups)...)
	warnings = append(warnings, appiumLoadGroupLaunchWarnings(preview)...)
	warnings = append(warnings, deviceGroupGeneratorLossLaunchWarnings(preview)...)
	warnings = append(warnings, iosScriptLaunchWarnings(preview)...)
	warnings = append(warnings, buildSnapshot.iosWDAPortLaunchWarnings(preview)...)

	// Durable occurrence/reservation reads can block on another transaction.
	// Keep them completely outside the global runner lock, then evaluate the
	// in-memory projection against the request-scoped snapshot below.
	evidence := tr.loadLaunchWindowEvidenceForProject(window, preview.ProjectID, testAssignedPoolID(preview))
	poolEvidence := tr.loadPoolReadinessEvidence(preview)
	// Evaluate short-TTL runtime and generator-health evidence last so a slow
	// durable query cannot consume most of its freshness window before the fence.
	if conflicts := buildSnapshot.javaVuserRunnerLaunchConflictsForManagedTestLocked(preview); len(conflicts) > 0 {
		blocking = append(blocking, conflicts...)
	}
	if conflicts := buildSnapshot.generatorPlacementLaunchConflictsLocked(preview); len(conflicts) > 0 {
		if buildSnapshot.settings.CapacityPlanning.PodReservationsEnabled {
			for _, conflict := range conflicts {
				conflict.Severity = "warning"
				warnings = append(warnings, conflict)
			}
		} else {
			blocking = append(blocking, conflicts...)
		}
	}

	tr.mu.RLock()
	if !tr.managedTestBuildFenceCurrentLocked(buildRevision) {
		tr.mu.RUnlock()
		return nil, fmt.Errorf("controller content changed while launch preflight was being compiled; retry")
	}

	if poolBlocking, poolWarnings := poolReadinessLaunchConflicts(preview, poolEvidence); len(poolBlocking) > 0 || len(poolWarnings) > 0 {
		blocking = append(blocking, poolBlocking...)
		warnings = append(warnings, poolWarnings...)
	}

	if conflicts := tr.launchWindowConflictsWithEvidenceOptionsLocked(preview, window, now, "", "", evidence, !scheduledRequested || !tr.scaleOutEnabled); len(conflicts) > 0 {
		blocking = append(blocking, conflicts...)
	}

	currentBlocked := false
	currentReason := ""
	if !scheduledRequested {
		if blocked, reason := tr.evaluateQuotaBlockWithLaunchEvidenceLocked(preview, "", now, evidence); blocked {
			currentBlocked = true
			currentReason = reason
			warnings = append(warnings, LaunchConflict{
				Code:     "current_capacity_unavailable",
				Severity: "warning",
				Source:   "controller",
				Message:  reason,
			})
		}
	}
	tr.mu.RUnlock()
	// When blocked, surface a recommended assignment using the same immutable
	// snapshot rather than extending the live lock over placement projection.
	var recommendation *AssignmentRecommendation
	if len(blocking) > 0 {
		recommendation = buildSnapshot.buildAssignmentRecommendation(preview)
	}

	startNowAllowed := !scheduledRequested && len(blocking) == 0 && !currentBlocked
	scheduleAllowed := scheduledRequested && len(blocking) == 0
	queueAllowed := !scheduledRequested && currentBlocked && len(blocking) == 0
	decision := "blocked"
	switch {
	case startNowAllowed:
		decision = "start_now"
	case scheduleAllowed:
		decision = "schedule"
	case queueAllowed:
		decision = "queue"
	}

	tr.mu.RLock()
	podPlacements, _ := tr.previewPodPlacementLocked(preview)
	if warning := tr.nodeRecoveryCapacityWarningLocked(preview, podPlacements); warning != nil {
		warnings = append(warnings, *warning)
	}
	tr.mu.RUnlock()
	return &LaunchPreflightResponse{
		PodPlacements:         podPlacements,
		Intent:                strings.TrimSpace(req.Intent),
		Decision:              decision,
		StartNowAllowed:       startNowAllowed,
		ScheduleAllowed:       scheduleAllowed,
		QueueAllowed:          queueAllowed,
		QueueReason:           currentReason,
		CandidateWindow:       window,
		CapacityAdvisory:      cloneCapacityAdvisory(preview.CapacityAdvisory),
		BlockingConflicts:     blocking,
		Warnings:              warnings,
		RecommendedAssignment: recommendation,
		CalibrationSeconds:    int(math.Ceil(goalCalibrationWindow(preview).Seconds())),
	}, nil
}

func browserDensityGovernanceLaunchConflict(advisory *CapacityAdvisory) *LaunchConflict {
	if !browserDensityReleaseGateBlocks(advisory) {
		return nil
	}
	return &LaunchConflict{
		Code:     "browser_density_release_gate",
		Severity: "blocking",
		Source:   "capacity_advisory",
		Message:  browserDensityReleaseGateMessage(advisory),
	}
}

// groupPlacementConflict is a per-group placement eligibility failure. Group is
// empty for fleet-level failures (bad assignment, no configured generators).
type groupPlacementConflict struct {
	Group   string
	Message string
}

// evaluateGeneratorPlacementConflictsLocked is the shared per-group placement
// eligibility check used by BOTH launch preflight and the scenario-builder
// load-model report, so the two surfaces never disagree (M1).
//
// It is a STATIC, configuration-time check: it validates drain state, protocol,
// version, and required-label compatibility against the configured fleet, but it
// intentionally does NOT dial generators to verify live reachability. Probing the
// network here would block under tr.mu and contradict the fast static contract;
// live reachability is enforced fail-closed at Run() via
// generatorPlacementRejectionMessage ("... is not reachable"), so a host that is
// configured + active but currently down is caught at launch rather than here (M2).
func (tr *TestRunner) evaluateGeneratorPlacementConflictsLocked(test *ManagedTest) []groupPlacementConflict {
	if test == nil {
		return nil
	}
	backend, ok := tr.execution.(*distributedExecutionBackend)
	if !ok {
		for _, g := range test.Groups {
			if javaHostSettings(g) != nil {
				return []groupPlacementConflict{{Group: g.Name, Message: "java_host_requires_distributed_backend"}}
			}
		}
		return nil
	}
	rootAssignment, err := normalizeGeneratorAssignmentSettings(test.Assignment)
	if err != nil {
		return []groupPlacementConflict{{Message: err.Error()}}
	}
	defaultTargets, err := backend.allowedTargetsForTest(test)
	if err != nil {
		return []groupPlacementConflict{{Message: err.Error()}}
	}
	if _, err := backend.explicitGroupTargetsForTest(test); err != nil {
		return []groupPlacementConflict{{Message: err.Error()}}
	}
	specs := tr.enrichGeneratorTargetSpecsWithLabels(backend.configuredTargetSpecs())
	if len(specs) == 0 {
		return []groupPlacementConflict{{Message: "no generator targets configured"}}
	}
	activeTargets := map[string]generatorLoadSnapshot{}
	for _, spec := range specs {
		if backend.generatorDrainState(spec.Address) != "active" {
			continue
		}
		activeTargets[spec.Address] = generatorLoadSnapshot{Target: spec.Address}
	}
	inventory, inventoryCapturedAt := tr.cachedGeneratorInventorySnapshot()
	for _, entry := range inventory {
		if snapshot, ok := activeTargets[entry.Target]; ok {
			snapshot.HeartbeatOK = generatorInventoryEntryReachable(entry)
			snapshot.SupportedProtocols = append([]string(nil), entry.SupportedProtocols...)
			snapshot.CompatibleFeatures = append([]string(nil), entry.CompatibleFeatures...)
			snapshot.AvailableCapacity = entry.AvailableCapacity
			snapshot.PodCapacity = entry.PodCapacity
			snapshot.CPULimitCores = entry.CPULimitCores
			snapshot.MemoryLimitBytes = entry.MemoryLimitBytes
			snapshot.MaxVUsers = entry.MaxVUsers
			snapshot.RuntimeCapacities = cloneProtocolRuntimeCapacities(entry.RuntimeCapacities)
			snapshot.JavaHost = cloneJavaHostCapabilitySummary(entry.JavaHost)
			activeTargets[entry.Target] = snapshot
		}
	}
	configurePodLoads(tr.settings, activeTargets)
	projected := make(map[string]generatorLoadSnapshot, len(activeTargets))
	for target, snapshot := range activeTargets {
		snapshot.RuntimeCapacities = cloneProtocolRuntimeCapacities(snapshot.RuntimeCapacities)
		projected[target] = snapshot
	}
	tr.reserveUnreflectedJavaVuserCapacityLocked(test, projected, specs, inventoryCapturedAt)
	defaultLoad := loadSnapshotsForTargets(projected, defaultTargets)
	compatibility := newGeneratorCompatibilityIndex(specs, projected)
	conflicts := make([]groupPlacementConflict, 0)
	resourceGroups, err := runtimeReservationGroups(test, false)
	if err != nil {
		return []groupPlacementConflict{{Message: "runtime resource peak plan invalid"}}
	}
	for _, group := range resourceGroups {
		shards := chooseGeneratorShardsForGroup(
			group,
			projected,
			defaultLoad,
			orderedUniqueTargets(mapKeys(projected)),
			defaultTargets,
			rootAssignment,
			nil,
			compatibility,
		)
		rejectionLoad := defaultLoad
		effectiveAssignment := rootAssignment
		if group.Assignment != nil &&
			(group.Assignment.Mode == generatorAssignmentModeAuto || group.Assignment.Mode == generatorAssignmentModeSpecificHosts) {
			rejectionLoad = projected
			effectiveAssignment = group.Assignment
		}
		if len(shards) == 0 {
			conflicts = append(conflicts, groupPlacementConflict{Group: group.Name, Message: generatorPlacementRejectionMessage(group, rejectionLoad, specs, effectiveAssignment)})
			continue
		}
		for _, shard := range shards {
			if err := validateJavaHostRun(test, group, shard.JavaHost); err != nil {
				conflicts = append(conflicts, groupPlacementConflict{Group: group.Name, Message: err.Error()})
				continue
			}
			if shard.Target == "" {
				continue
			}
			snapshot := projected[shard.Target]
			if shard.VUsers > 0 {
				snapshot.AvailableCapacity -= int32(shard.VUsers)
				snapshot.Stats.ActiveVUsers += int32(shard.VUsers)
			}
			consumeGroupRuntimeCapacity(&snapshot, group, shard.VUsers)
			consumePodGroupCapacity(&snapshot, group, shard.VUsers)
			projected[shard.Target] = snapshot
			if _, ok := defaultLoad[shard.Target]; ok {
				defaultLoad[shard.Target] = snapshot
			}
		}
	}
	return conflicts
}

// reserveUnreflectedJavaVuserCapacityLocked overlays controller admissions that
// a cached generator heartbeat cannot yet contain. StartTest serializes the
// INITIALIZING transition under tr.mu, so a second Java run sees the first
// admission immediately instead of assigning against the same stale JVM slots.
// Once a post-start inventory snapshot exists, its AvailableVUsers is
// authoritative and the overlay stops, avoiding double-accounting long-running
// sessions already reflected by the generator.
func (tr *TestRunner) reserveUnreflectedJavaVuserCapacityLocked(candidate *ManagedTest, projected map[string]generatorLoadSnapshot, specs []generatorTargetSpec, inventoryCapturedAt time.Time) {
	if len(projected) == 0 || inventoryCapturedAt.IsZero() {
		return
	}
	active := make([]*ManagedTest, 0)
	ownSlot := tr.runnerExecutionSlot()
	for _, test := range tr.tests {
		if test == nil || test == candidate ||
			(candidate != nil && strings.TrimSpace(test.ID) != "" && test.ID == candidate.ID) ||
			test.executionSlot != ownSlot ||
			managedTestEffectivePlacementState(test) != "in_window" ||
			!testReservesRuntimeCapacity(test) ||
			!groupsUseJavaVuserProtocol(test.Groups) {
			continue
		}
		if test.StartedAt != nil && !test.StartedAt.IsZero() &&
			inventoryCapturedAt.After(test.StartedAt.UTC().Add(time.Second)) {
			continue
		}
		active = append(active, test)
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].CreatedAt.Equal(active[j].CreatedAt) {
			return active[i].ID < active[j].ID
		}
		return active[i].CreatedAt.Before(active[j].CreatedAt)
	})
	compatibility := newGeneratorCompatibilityIndex(specs, projected)
	preferredAll := orderedUniqueTargets(mapKeys(projected))
	for _, test := range active {
		rootAssignment, err := normalizeGeneratorAssignmentSettings(test.Assignment)
		if err != nil {
			continue
		}
		backend, ok := tr.execution.(*distributedExecutionBackend)
		if !ok {
			continue
		}
		defaultTargets, err := backend.allowedTargetsForTest(test)
		if err != nil {
			continue
		}
		defaultLoad := loadSnapshotsForTargets(projected, defaultTargets)
		for _, group := range test.Groups {
			if !groupUsesJavaVuserProtocol(group) {
				continue
			}
			// Reserve the configured peak, not merely the current shard count:
			// a ramped persistent VUser still needs a JVM slot when it starts.
			shards := chooseGeneratorShardsForGroup(
				group,
				projected,
				defaultLoad,
				preferredAll,
				defaultTargets,
				rootAssignment,
				nil,
				compatibility,
			)
			for _, shard := range shards {
				snapshot, ok := projected[shard.Target]
				if !ok {
					continue
				}
				consumeGroupRuntimeCapacity(&snapshot, group, shard.VUsers)
				projected[shard.Target] = snapshot
				if _, ok := defaultLoad[shard.Target]; ok {
					defaultLoad[shard.Target] = snapshot
				}
			}
		}
	}
}

func (tr *TestRunner) generatorPlacementLaunchConflictsLocked(test *ManagedTest) []LaunchConflict {
	conflicts := tr.evaluateGeneratorPlacementConflictsLocked(test)
	if len(conflicts) == 0 {
		return nil
	}
	out := make([]LaunchConflict, 0, len(conflicts))
	for _, conflict := range conflicts {
		out = append(out, generatorPlacementLaunchConflict(conflict.Message))
	}
	return out
}

func generatorPlacementLaunchConflict(message string) LaunchConflict {
	return LaunchConflict{
		Code:     "generator_placement",
		Severity: "blocking",
		Source:   "generator_assignment",
		Message:  message,
	}
}

// poolReadinessEvidence is loaded before PreflightLaunch takes tr.mu. Fleet
// persistence can block behind another transaction and must not turn the global
// runner lock into a storage serialization boundary.
type poolReadinessEvidence struct {
	configured bool
	poolID     string
	pool       *storage.FleetPool
	members    []string
	err        error
}

func (tr *TestRunner) loadPoolReadinessEvidence(test *ManagedTest) poolReadinessEvidence {
	evidence := poolReadinessEvidence{}
	if test == nil || test.Assignment == nil || tr == nil || tr.fleetStore == nil {
		return evidence
	}
	poolID := strings.TrimSpace(test.Assignment.PoolID)
	if poolID == "" {
		return evidence
	}
	evidence.configured = true
	evidence.poolID = poolID
	evidence.pool, evidence.err = tr.fleetStore.GetFleetPool(poolID)
	if evidence.err != nil || evidence.pool == nil {
		return evidence
	}
	if err := tr.validateFleetPoolForProject(evidence.pool, test.ProjectID); err != nil {
		evidence.err = err
		return evidence
	}
	seen := make(map[string]struct{})
	add := func(raw string) {
		target := strings.TrimSpace(raw)
		if target == "" {
			return
		}
		seen[target] = struct{}{}
	}
	members, err := tr.fleetStore.ListFleetPoolMembers(poolID)
	if err != nil {
		evidence.err = err
		return evidence
	}
	for _, member := range members {
		if member != nil {
			add(member.Target)
		}
	}
	metadata, err := tr.fleetStore.ListGeneratorMetadata(0, 0)
	if err != nil {
		evidence.err = err
		return evidence
	}
	for _, item := range metadata {
		if item != nil && item.FleetPoolID != nil && strings.TrimSpace(*item.FleetPoolID) == poolID {
			add(item.Target)
		}
	}
	for target := range seen {
		evidence.members = append(evidence.members, target)
	}
	sort.Strings(evidence.members)
	return evidence
}

// poolReadinessLaunchConflicts makes fleet-pool state visible to preflight:
// a pool-scoped assignment whose pool is missing, suspended, or empty blocks the
// launch (rather than failing lazily at Run time), and a pool with fewer live
// members than the run is sized for yields a non-blocking shortfall warning.
// Tests without a pool-scoped assignment are unaffected. Per-pool project quotas
// are not enforced here — for an immediate launch they are checked by
// evaluateQuotaBlockLocked below; the windowed scheduled-run projection does not
// re-evaluate them (matching its pre-existing blindness to pool-scoped
// reservations), so a scheduled pool run over its pool quota is caught and queued
// by the authoritative start-time gate rather than blocked in preflight.
func poolReadinessLaunchConflicts(test *ManagedTest, evidence poolReadinessEvidence) (blocking, warnings []LaunchConflict) {
	if test == nil || test.Assignment == nil || !evidence.configured {
		return nil, nil
	}
	poolID := strings.TrimSpace(test.Assignment.PoolID)
	if poolID == "" {
		return nil, nil
	}
	if evidence.poolID != poolID || evidence.err != nil || evidence.pool == nil {
		msg := fmt.Sprintf("Assigned generator pool %q was not found.", poolID)
		if evidence.err != nil && evidence.pool != nil {
			msg = evidence.err.Error()
		}
		return []LaunchConflict{poolReadinessConflict(poolID, msg)}, nil
	}
	pool := evidence.pool
	poolLabel := firstNonEmpty(pool.Name, poolID)
	if status := strings.ToLower(strings.TrimSpace(pool.Status)); status != "" && status != "active" {
		return []LaunchConflict{poolReadinessConflict(poolID, fmt.Sprintf("Generator pool %q is %s; activate it or pick another pool before launching.", poolLabel, status))}, nil
	}
	members := evidence.members
	if len(members) == 0 {
		return []LaunchConflict{poolReadinessConflict(poolID, fmt.Sprintf("Generator pool %q has no available members.", poolLabel))}, nil
	}
	if recommended := recommendedGeneratorCountForTest(test); recommended > len(members) {
		warnings = append(warnings, LaunchConflict{
			Code:                "generator_pool_shortfall",
			Severity:            "warning",
			Source:              "generator_pool",
			ResourceID:          poolID,
			Message:             fmt.Sprintf("Generator pool %q has %d member%s but the run is sized for %d generators; it will run on the available members.", poolLabel, len(members), pluralSuffix(len(members)), recommended),
			RequiredGenerators:  recommended,
			AvailableGenerators: len(members),
		})
	}
	return nil, warnings
}

func poolReadinessConflict(poolID, message string) LaunchConflict {
	return LaunchConflict{
		Code:       "generator_pool_unavailable",
		Severity:   "blocking",
		Source:     "generator_pool",
		ResourceID: poolID,
		Message:    message,
	}
}

func mapKeys(values map[string]generatorLoadSnapshot) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// browserDensityReleaseGateMessage renders the operator-facing remediation
// string for a blocking browser-density release gate. Shared by the preflight
// conflict and the start-time gate error so the guidance stays identical.
func browserDensityReleaseGateMessage(advisory *CapacityAdvisory) string {
	maxCanary := browserDiagnosticCanaryEnvelope().MaximumClaimedVUsersPerGenerator
	if advisory != nil && advisory.MaxBrowserCanaryVUsersPerGenerator > 0 {
		maxCanary = advisory.MaxBrowserCanaryVUsersPerGenerator
	}
	return fmt.Sprintf("Browser VUsers exceed the diagnostic canary envelope of %d VUsers/generator; attach benchmark evidence and set APEXLOAD_BROWSER_DENSITY_OVERRIDE=true before using the bounded real-browser-load tier.", maxCanary)
}

func launchWindowForTest(test *ManagedTest, start time.Time) LaunchWindow {
	return launchWindowForTestAt(test, start, time.Now().UTC())
}

func launchWindowForTestAt(test *ManagedTest, start time.Time, now time.Time) LaunchWindow {
	start = start.UTC()
	if test != nil && test.StopAt != nil && !test.StopAt.IsZero() {
		end := atMicrosecond(test.StopAt.UTC())
		if !end.After(start) {
			end = start.Add(time.Second)
		}
		return LaunchWindow{
			StartAt:         start,
			EndAt:           end,
			DurationSeconds: max(1, int(math.Ceil(end.Sub(start).Seconds()))),
		}
	}
	if test != nil && test.TerminationMode == "iterations" {
		return LaunchWindow{OpenEnded: true, StartAt: start, EndAt: time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)}
	}
	now = now.UTC()
	preBaseline, postBaseline := testexec.ResourceBaselineWindows(test != nil && test.ResourceBaseline)
	startDelay := time.Duration(0)
	duration := time.Minute
	maxRampDown := time.Duration(0)
	if test != nil {
		// Pre-run calibration runs before the start delay and the load
		// clock; its time is ahead of the run until it has finished.
		startDelay = goalCalibrationWindow(test) + testexec.StartDelayWindow(test.StartDelay)
		if test.Duration > 0 {
			duration = test.Duration
		}
		maxRampDown = maxGroupRampDown(test.Groups)
	}
	pauseExtension := time.Duration(0)
	if test != nil {
		pauseExtension = test.CumulativePause
		if test.PausedAt != nil && !test.PausedAt.IsZero() {
			pauseExtension += max(time.Duration(0), now.Sub(*test.PausedAt))
		}
	}
	end := start.Add(startDelay + preBaseline + duration + pauseExtension + maxRampDown + postBaseline).UTC()
	if !end.After(start) {
		end = start.Add(time.Minute)
	}
	return LaunchWindow{
		StartAt:         start,
		EndAt:           end,
		DurationSeconds: int(end.Sub(start).Seconds()),
	}
}

func maxGroupRampDown(groups []TestGroup) time.Duration {
	maxRamp := time.Duration(0)
	for _, group := range groups {
		if len(group.Stages) > 0 {
			continue
		}
		if group.RampDown == "" {
			continue
		}
		duration, err := time.ParseDuration(group.RampDown)
		if err == nil && duration > maxRamp {
			maxRamp = duration
		}
	}
	return maxRamp
}

func (tr *TestRunner) launchWindowConflictsWithEvidenceLocked(test *ManagedTest, window LaunchWindow, now time.Time, excludeTestID string, excludeScheduleID string, evidence launchWindowEvidence) []LaunchConflict {
	// Without scale-out a scheduled start keeps the baseline rule: its
	// immediate capacity conflict fails the start instead of queueing it.
	suppressImmediateBaseline := excludeScheduleID == "" || tr.scaleOutEnabled
	return tr.launchWindowConflictsWithEvidenceOptionsLocked(test, window, now, excludeTestID, excludeScheduleID, evidence, suppressImmediateBaseline)
}

func (tr *TestRunner) launchWindowConflictsWithEvidenceOptionsLocked(test *ManagedTest, window LaunchWindow, now time.Time, excludeTestID string, excludeScheduleID string, evidence launchWindowEvidence, suppressImmediateBaseline bool) []LaunchConflict {
	if !evidence.covers(window) {
		return []LaunchConflict{{
			Code:     "launch_evidence_stale",
			Severity: "blocking",
			Source:   "controller",
			Message:  "The run window changed while launch evidence was being loaded; retry the operation.",
		}}
	}
	if evidence.occurrenceErr != nil {
		return []LaunchConflict{{
			Code:     "launch_occurrence_evidence_unavailable",
			Severity: "blocking",
			Source:   "scheduler",
			Message:  "Scheduled-run evidence is temporarily unavailable; retry the launch after storage recovers.",
		}}
	}
	conflicts := make([]LaunchConflict, 0)
	conflicts = append(conflicts, tr.launchGovernanceWindowConflictsLocked(test, window)...)
	conflicts = append(conflicts, launchVUserCapConflictsForNeed(test, evidence, tr.admissionQuotaVUsers(test))...)

	proposalGroups := launchGroupCapacities(test, window.StartAt, now)
	proposal := launchCapacityEvent{
		ID:                 "proposal",
		Source:             "proposal",
		Title:              test.Name,
		ProjectID:          normalizeProjectID(test.ProjectID),
		StartAt:            window.StartAt,
		EndAt:              window.EndAt,
		Generators:         recommendedGeneratorCountForTest(test),
		VUsers:             launchEventPeakVUsers(proposalGroups, test.TotalVUsers),
		ApprovedQuotaBurst: hasApprovedExecutionPlanQuotaBurstForNeed(test, tr.admissionQuotaVUsers(test)),
		GroupProfileKnown:  true,
		Groups:             proposalGroups,
	}
	if proposal.Generators < 1 && proposal.VUsers > 0 {
		proposal.Generators = 1
	}

	events := tr.launchCapacityEventsWithOccurrencesLocked(window, now, excludeTestID, excludeScheduleID, evidence.occurrenceKeys)
	sampleTimes := launchSampleTimes(window, events, tr.settings.CapacityPlanning.Reservations, boundTimeslotBoundariesFromEvidence(evidence))
	ignoredImmediateConflicts := map[string]struct{}{}
	// Only a launch has a current-capacity gate behind it that queues an
	// over-limit run; a runtime adjustment of a started run is rejected on
	// conflict, so it keeps the exact-projection match alone.
	baselineByScope := map[string]LaunchConflict{}
	if suppressImmediateBaseline && !window.StartAt.After(now.Add(time.Second)) {
		launch := !launchHasStarted(test)
		for _, conflict := range tr.launchCapacityConflictsAtWithEvidenceLocked(proposal, overlappingLaunchEvents(events, window.StartAt), window.StartAt, evidence) {
			ignoredImmediateConflicts[launchConflictProjectionKey(conflict)] = struct{}{}
			if launch {
				baselineByScope[launchConflictScopeKey(conflict)] = conflict
			}
		}
	}
	for _, sample := range sampleTimes {
		overlapping := overlappingLaunchEvents(events, sample)
		for _, conflict := range tr.launchCapacityConflictsAtWithEvidenceLocked(proposal, overlapping, sample, evidence) {
			// Immediate launches use the authoritative current-capacity gate to
			// decide start-versus-queue. Suppress only an unchanged projection of
			// that baseline conflict; continue evaluating later checks so a new
			// reservation or availability change is still surfaced.
			if _, ignored := ignoredImmediateConflicts[launchConflictProjectionKey(conflict)]; ignored && conflict.Code != "project_quota_evidence_unavailable" {
				continue
			}
			if baseline, ok := baselineByScope[launchConflictScopeKey(conflict)]; ok && launchBaselineCoversLaterConflict(baseline, conflict) {
				continue
			}
			conflicts = append(conflicts, conflict)
			return conflicts
		}
	}
	return conflicts
}

// launchVUserCapConflicts refuses a run that is larger on its own than the
// project's or its pool's VUser cap. Such a run can never start, so offering
// to queue or schedule it would only leave it waiting forever. A plan run
// approved to burst the project quota is exempt from the project cap (the
// approval doesn't cover pool quotas), and a run that has already started is
// exempt from both: changes to it (including reductions after a cap was
// lowered) are judged by the projected-capacity checks instead.
func launchVUserCapConflicts(test *ManagedTest, evidence launchWindowEvidence) []LaunchConflict {
	if test == nil {
		return nil
	}
	return launchVUserCapConflictsForNeed(test, evidence, managedTestCapacityVUsers(test))
}

// launchVUserCapConflictsForNeed is launchVUserCapConflicts for an explicit
// admission VUser figure (see TestRunner.admissionQuotaVUsers).
func launchVUserCapConflictsForNeed(test *ManagedTest, evidence launchWindowEvidence, need int) []LaunchConflict {
	if test == nil || launchHasStarted(test) {
		return nil
	}
	quota, ok := evidence.projectQuota.quotaFor(test)
	if !ok {
		// Missing quota evidence is reported by the capacity checks.
		return nil
	}
	conflicts := make([]LaunchConflict, 0, 2)
	if quota.maxVUsers > 0 && need > quota.maxVUsers && !hasApprovedExecutionPlanQuotaBurstForNeed(test, need) {
		conflicts = append(conflicts, LaunchConflict{
			Code:       "exceeds_project_vuser_cap",
			Severity:   "blocking",
			Source:     "project",
			ResourceID: normalizeProjectID(test.ProjectID),
			Message:    fmt.Sprintf("This run needs %d VUsers at its peak, but the project allows %d at a time, so it can never start. Lower its VUsers, or ask a project administrator to raise the project's VUser limit or to approve it as an execution plan run.", need, quota.maxVUsers),
		})
	}
	if poolID := testAssignedPoolID(test); poolID != "" && quota.hasPoolQuota && quota.poolQuota.MaxVUsers > 0 && need > quota.poolQuota.MaxVUsers {
		conflicts = append(conflicts, LaunchConflict{
			Code:       "exceeds_pool_vuser_cap",
			Severity:   "blocking",
			Source:     "pool",
			ResourceID: poolID,
			Message:    fmt.Sprintf("This run needs %d VUsers at its peak, but the project may use at most %d on pool %q, so it can never start there. Lower its VUsers, choose another pool, or ask an administrator to raise the pool quota.", need, quota.poolQuota.MaxVUsers, poolID),
		})
	}
	return conflicts
}

func launchHasStarted(test *ManagedTest) bool {
	switch test.Status {
	case "SHAKEOUT", "STARTING", "INITIALIZING", "RUNNING", "PAUSED", "STOPPING":
		return true
	}
	return test.StartedAt != nil && !test.StartedAt.IsZero()
}

// overCapacityLimitReason says why a run larger than a VUser cap on its own
// waits, so a queued run never looks as if it will start once others finish.
func overCapacityLimitReason(need, limit int, scope string) string {
	return fmt.Sprintf("waiting for the %s VUser limit to be raised: this run needs %d VUsers and the limit is %d", scope, need, limit)
}

func launchConflictProjectionKey(conflict LaunchConflict) string {
	return fmt.Sprintf("%s|%s|%s|%d|%d", conflict.Code, conflict.Source, conflict.ResourceID, conflict.RequiredGenerators, conflict.AvailableGenerators)
}

func launchConflictScopeKey(conflict LaunchConflict) string {
	return conflict.Code + "|" + conflict.Source + "|" + conflict.ResourceID
}

// launchBaselineCoversLaterConflict reports whether a conflict found later in
// an immediate launch's window is the condition its baseline already has. The
// projection key also carries the window's generator totals, which change
// whenever another run ends inside the window, so matching it exactly would
// turn an unchanged condition into a blocking conflict. It is consulted only
// for launches, which the current-capacity gate starts or queues.
func launchBaselineCoversLaterConflict(baseline, later LaunchConflict) bool {
	switch later.Code {
	case "global_concurrency_window", "project_concurrency_window", "project_vuser_window":
		// Over these limits now, the current-capacity gate queues the launch;
		// the same limit later in the window changes nothing.
		return true
	case "generator_capacity_window":
		// An overage that has only shrunk is the same condition; growth or
		// lost availability (a reservation starting) still surfaces.
		return later.RequiredGenerators <= baseline.RequiredGenerators && later.AvailableGenerators >= baseline.AvailableGenerators
	}
	return false
}

func (tr *TestRunner) launchCapacityEventsWithOccurrencesLocked(window LaunchWindow, now time.Time, excludeTestID string, excludeScheduleID string, occurrences map[string]struct{}) []launchCapacityEvent {
	events := make([]launchCapacityEvent, 0)
	for id, test := range tr.tests {
		if test == nil || id == excludeTestID {
			continue
		}
		event, ok := tr.launchCapacityEventForTestLocked(test, now)
		if !ok || !launchIntervalsOverlap(window.StartAt, window.EndAt, event.StartAt, event.EndAt) {
			continue
		}
		events = append(events, event)
	}

	for _, schedule := range tr.listAllScenarioSchedulesLocked() {
		if schedule == nil || !schedule.Enabled || schedule.NextRequiredAction == "approval_required" || strings.TrimSpace(schedule.ConflictSummary) != "" {
			continue
		}
		// When evaluating a schedule's own materialization, exclude that schedule's
		// projected occurrences: its imminent next occurrence coincides with the
		// run being materialized and would otherwise double-count as a competing
		// event (a self-conflict).
		if excludeScheduleID != "" && schedule.ID == excludeScheduleID {
			continue
		}
		scenario, ok := tr.scenarios[schedule.ScenarioID]
		if !ok || scenario == nil {
			continue
		}
		cursor := window.StartAt.Add(-time.Minute)
		for projected := 0; projected < runCalendarMaxProjectedPerCron; projected++ {
			next, err := nextScenarioScheduleRun(schedule, cursor)
			if err != nil || next == nil || !next.Before(window.EndAt) {
				break
			}
			plannedAt := next.UTC()
			cursor = plannedAt
			if plannedAt.Before(now) {
				continue
			}
			if _, exists := occurrences[runCalendarOccurrenceKey(schedule.ID, plannedAt)]; exists {
				continue
			}
			event := tr.launchCapacityEventForScenarioLocked(schedule, scenario, plannedAt)
			if launchIntervalsOverlap(window.StartAt, window.EndAt, event.StartAt, event.EndAt) {
				events = append(events, event)
			}
		}
	}
	return events
}

// coordinatedStartLeadBound bounds how far ahead of the evaluation time a
// RUNNING run's StartedAt can be because of its coordinated start barrier,
// which is set distributedCommitStartLead (at most a few seconds) ahead when
// the run commits. A larger gap means the evaluation time is not the present
// (for example a scheduler catch-up evaluating a past instant), so the run is
// projected from its recorded start as before.
const coordinatedStartLeadBound = 10 * time.Second

func launchTestStatusOccupiesCurrentCapacity(status string) bool {
	return status == "RUNNING" || status == "INITIALIZING" || status == "PAUSED"
}

// appiumLoadGroupLaunchWarnings warns about an Appium group that runs as a
// load group in a test whose goal scaling or traffic profile resizes load
// groups:
// each of its VUsers drives one device, so a resize opens or closes device
// sessions mid-run. The observer role keeps the group as authored.
func appiumLoadGroupLaunchWarnings(test *ManagedTest) []LaunchConflict {
	if test == nil {
		return nil
	}
	// Goal-based scaling resizes every load group, and a traffic profile the
	// groups it maps; a goal config that only carries SLAs resizes none.
	goalScaled := normalizeScenarioMode(test.ScenarioMode) == "goal_oriented"
	profiled := map[string]bool{}
	if test.TrafficProfile != nil {
		for _, mapping := range test.TrafficProfile.Mappings {
			profiled[normalizeEffectiveGroupName(mapping.GroupName)] = true
		}
	}
	if !goalScaled && len(profiled) == 0 {
		return nil
	}
	var warnings []LaunchConflict
	for index, group := range test.Groups {
		name := group.Name
		if strings.TrimSpace(name) == "" {
			name = fmt.Sprintf("group %d", index+1)
		}
		mapped := profiled[normalizeEffectiveGroupName(group.Name)]
		if isObserverTestGroup(group) {
			// Goal-based scaling leaves observers alone, but a traffic profile
			// resizes every group it maps, observers too.
			if mapped {
				warnings = append(warnings, LaunchConflict{
					Code:       "observer_group_profile_mapped",
					Severity:   "warning",
					Source:     "device_observer",
					ResourceID: name,
					Message: fmt.Sprintf("Observer group %q is mapped by the traffic profile, which resizes it to the profile's targets; an observer above %d VUsers is refused mid-run. Remove its mapping to keep it at the size you set.",
						name, observerVUserCap(group.Protocol)),
				})
			}
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(group.Protocol), "appium") || !goalScaled && !mapped {
			continue
		}
		warnings = append(warnings, LaunchConflict{
			Code:       "appium_load_group_resizable",
			Severity:   "warning",
			Source:     "device_observer",
			ResourceID: name,
			Message: fmt.Sprintf("Group %q runs an Appium script as a load group, so goal-based scaling or the traffic profile may change its VUser count, and each VUser drives one device. Set the group's role to observer to keep it at the size you set.",
				name),
		})
	}
	return warnings
}

// deviceGroupGeneratorLossLaunchWarnings says that tolerating a lost
// generator does not cover a device group: its phones may stay held by the
// lost generator's sessions, so no other generator takes its VUsers over.
func deviceGroupGeneratorLossLaunchWarnings(test *ManagedTest) []LaunchConflict {
	if test == nil || !assignmentToleratesGeneratorLoss(test.Assignment) {
		return nil
	}
	var warnings []LaunchConflict
	for _, group := range test.Groups {
		if !isDeviceGroup(group) {
			continue
		}
		warnings = append(warnings, LaunchConflict{
			Code:       "device_group_generator_loss",
			Severity:   "warning",
			Source:     "device_observer",
			ResourceID: group.Name,
			Message:    fmt.Sprintf("Group %q has a device list, so its VUsers cannot move to another generator: losing a generator that runs part of it ends the run, although the run tolerates generator loss.", group.Name),
		})
	}
	return warnings
}

func isObserverTestGroup(g TestGroup) bool {
	switch strings.ToLower(strings.TrimSpace(g.Role)) {
	case GroupRoleObserver, "canary":
		return true
	default:
		return false
	}
}

// projectReservedCapacityGroups materializes active group VUser demand for a
// reserved VUser ceiling: ended groups are zeroed, active stage-driven groups
// reflect at least currentVUsers, RecoverySpareVUsers are excluded from
// protocol load sizing, and any remaining positive workload delta is
// distributed across active non-observer load groups (falling back to active
// non-ended groups or a synthetic HTTP group) so a browser canary at Groups[0]
// never absorbs load-group VUsers.
func projectReservedCapacityGroups(test *ManagedTest, targetReservedVUsers int) ([]TestGroup, int) {
	if test == nil {
		return nil, 0
	}
	workloadTarget := max(0, targetReservedVUsers-recoverySpareVUsers(test))
	projGroups := append([]TestGroup(nil), test.Groups...)
	activeGroupSum := 0
	for i := range projGroups {
		if projGroups[i].RuntimeState == "ended" {
			projGroups[i].VUsers = 0
			projGroups[i].currentVUsers = 0
			projGroups[i].Stages = nil
			projGroups[i].stageDriven = false
			continue
		}
		if projGroups[i].currentVUsers > projGroups[i].VUsers {
			projGroups[i].VUsers = projGroups[i].currentVUsers
		}
		activeGroupSum = saturatingAddNonNegative(activeGroupSum, max(0, projGroups[i].VUsers))
	}
	if workloadTarget > activeGroupSum {
		workloadDelta := workloadTarget - activeGroupSum
		var candidates []int
		for i := range projGroups {
			if projGroups[i].RuntimeState != "ended" && !isObserverTestGroup(projGroups[i]) {
				candidates = append(candidates, i)
			}
		}
		if len(candidates) == 0 {
			for i := range projGroups {
				if projGroups[i].RuntimeState != "ended" {
					candidates = append(candidates, i)
				}
			}
		}
		if len(candidates) == 0 {
			projGroups = append(projGroups, TestGroup{Name: "__quota_projection__", Protocol: "http", RuntimeState: "running"})
			candidates = []int{len(projGroups) - 1}
		}
		candidateWeightSum := 0
		for _, idx := range candidates {
			candidateWeightSum = saturatingAddNonNegative(candidateWeightSum, max(0, projGroups[idx].VUsers))
		}
		remaining := workloadDelta
		for pos, idx := range candidates {
			share := 0
			if pos == len(candidates)-1 {
				share = remaining
			} else if candidateWeightSum > 0 {
				share = int(int64(workloadDelta) * int64(max(0, projGroups[idx].VUsers)) / int64(candidateWeightSum))
			} else {
				share = workloadDelta / len(candidates)
			}
			if share > remaining {
				share = remaining
			}
			projGroups[idx].VUsers = saturatingAddNonNegative(projGroups[idx].VUsers, share)
			if projGroups[idx].stageDriven && projGroups[idx].currentVUsers > 0 {
				projGroups[idx].currentVUsers = projGroups[idx].VUsers
			}
			remaining -= share
		}
	} else if activeGroupSum > workloadTarget {
		workloadTarget = activeGroupSum
	}
	return projGroups, workloadTarget
}

func (tr *TestRunner) projectReservedCapacityAdvisoryLocked(test *ManagedTest, targetReservedVUsers int) *CapacityAdvisory {
	if tr == nil || test == nil || targetReservedVUsers <= 0 {
		if test != nil {
			return test.CapacityAdvisory
		}
		return nil
	}
	workloadTarget := max(0, targetReservedVUsers-recoverySpareVUsers(test))
	if test.CapacityAdvisory != nil && test.CapacityAdvisory.TotalVUsers >= workloadTarget {
		return test.CapacityAdvisory
	}
	projGroups, projWorkload := projectReservedCapacityGroups(test, targetReservedVUsers)
	if projWorkload <= 0 {
		return test.CapacityAdvisory
	}
	return tr.estimateCapacityAdvisoryForAssignment(
		test.ProjectID,
		tr.hydrateCapacityGroupsLocked(projGroups),
		projWorkload,
		test.Duration,
		test.ResourceBaseline,
		test.RuntimeSettings,
		test.Assignment,
	)
}

func (tr *TestRunner) launchCapacityEventForTestLocked(test *ManagedTest, now time.Time) (launchCapacityEvent, bool) {
	if test == nil {
		return launchCapacityEvent{}, false
	}
	start := calendarTestStart(test)
	occupiesCurrent := launchTestStatusOccupiesCurrentCapacity(test.Status)
	if tr != nil && tr.scaleOutEnabled {
		occupiesCurrent = testReservesRuntimeCapacity(test)
	}
	if occupiesCurrent {
		if tr != nil && tr.scaleOutEnabled && (test.StartedAt == nil || test.StartedAt.IsZero()) && (start.IsZero() || start.Before(now)) {
			start = now
		}
	} else if test.Status == "SCHEDULED" || test.Status == "RESERVED" {
		if test.ScheduledStartAt == nil {
			return launchCapacityEvent{}, false
		}
		start = test.ScheduledStartAt.UTC()
	} else {
		return launchCapacityEvent{}, false
	}
	// A distributed run is RUNNING while StartedAt is still its coordinated
	// start barrier a moment ahead. It already holds its capacity, so it is
	// current load. Projected from the barrier, it would look like an event
	// beginning later in a concurrent start's window, and that start would
	// get a launch-window conflict instead of the current-capacity
	// start-or-queue decision.
	if occupiesCurrent && start.After(now) && start.Sub(now) <= coordinatedStartLeadBound {
		start = now
	}
	lw := launchWindowForTestAt(test, start, now)
	end := lw.EndAt
	if tr != nil && tr.scaleOutEnabled && !lw.OpenEnded {
		if reservedWin := effectiveReservedQuotaWindowEndLocked(test); reservedWin != nil && !reservedWin.IsZero() && reservedWin.UTC().After(end) {
			end = reservedWin.UTC()
		}
	}
	if occupiesCurrent && end.Before(now.Add(time.Minute)) {
		end = now.Add(time.Minute)
	}
	groups := launchGroupCapacities(test, start, now)
	vusers := launchEventPeakVUsers(groups, test.TotalVUsers)
	generators := recommendedGeneratorCountForTest(test)
	if tr != nil && tr.scaleOutEnabled {
		if occupiesCurrent {
			reservedCeiling := reservedRuntimeCapacityVUsers(test)
			windowExtendedByLease := !lw.OpenEnded && end.After(lw.EndAt)
			if reservedCeiling > vusers {
				vusers = reservedCeiling
			}
			if windowExtendedByLease || reservedCeiling > launchEventPeakVUsers(groups, 0) {
				if len(groups) == 0 && vusers > 0 {
					groups = []launchGroupCapacity{{
						StartAt: start.UTC(),
						EndAt:   end.UTC(),
						VUsers:  vusers,
					}}
				} else if len(groups) > 0 {
					sumVUsers := 0
					for i := range groups {
						if groups[i].StartAt.IsZero() || groups[i].StartAt.After(start) {
							groups[i].StartAt = start.UTC()
						}
						if groups[i].EndAt.Before(end) {
							groups[i].EndAt = end.UTC()
						}
						sumVUsers = saturatingAddNonNegative(sumVUsers, groups[i].VUsers)
					}
					if vusers > sumVUsers {
						groups[0].VUsers = saturatingAddNonNegative(groups[0].VUsers, vusers-sumVUsers)
					}
				}
			}
		}
		if (test.CapacityAdvisory == nil && vusers > 0) || vusers > test.TotalVUsers {
			if adv := tr.projectReservedCapacityAdvisoryLocked(test, vusers); adv != nil && adv.RecommendedGenerators > generators {
				generators = adv.RecommendedGenerators
			}
		}
	}
	if generators < 1 && vusers > 0 {
		generators = 1
	}
	return launchCapacityEvent{
		ID:                test.ID,
		Source:            "test",
		Title:             firstNonEmpty(test.Name, "Run"),
		ProjectID:         normalizeProjectID(test.ProjectID),
		StartAt:           start.UTC(),
		EndAt:             end.UTC(),
		Generators:        generators,
		VUsers:            vusers,
		GroupProfileKnown: true,
		Groups:            groups,
	}, true
}

func (tr *TestRunner) launchCapacityEventForScenarioLocked(schedule *storage.ScenarioSchedule, scenario *StoredScenario, plannedAt time.Time) launchCapacityEvent {
	groups := make([]TestGroup, 0, len(scenario.Scripts))
	totalVUsers := 0
	for _, script := range tr.scenarioScriptRefsLocked(scenario) {
		totalVUsers = saturatingAddNonNegative(totalVUsers, script.VUsers)
		groups = append(groups, TestGroup{
			Name:                         script.Name,
			ScriptID:                     script.ScriptID,
			ScriptName:                   firstNonEmpty(script.ScriptName, script.Name),
			Protocol:                     script.Protocol,
			Role:                         script.Role,
			VUsers:                       script.VUsers,
			RampUp:                       script.RampUp,
			RampDown:                     script.RampDown,
			StartOffset:                  script.StartOffset,
			Stages:                       append([]storage.LoadStage(nil), script.Stages...),
			Iterations:                   script.Iterations,
			Initialization:               script.Initialization,
			TransactionResponseTimeSLAMs: cloneFloat64Ptr(script.TransactionResponseTimeSLAMs),
			RuntimeSettings:              cloneRuntimeSettings(script.RuntimeSettings),
		})
	}
	// Estimate on the same inputs run creation uses: each group's runtime row
	// and its stored script, so HTTP/3 class, browser device and override
	// complexity reach the cron slot's generator recommendation.
	groups = tr.hydrateCapacityGroupsLocked(groups)
	duration, err := time.ParseDuration(scenario.Duration)
	if err != nil || duration <= 0 {
		duration = time.Hour
	}
	testLike := &ManagedTest{
		Name:             firstPresentString(schedule.RunNameTemplate, schedule.Name, scenario.Name, "Scheduled Run"),
		ProjectID:        normalizeProjectID(scenario.ProjectID),
		Groups:           groups,
		TotalVUsers:      totalVUsers,
		Duration:         duration,
		StartDelay:       scenario.StartDelay,
		ResourceBaseline: scenario.ResourceBaseline,
		RuntimeSettings:  cloneRuntimeSettings(scenario.RuntimeSettings),
		Assignment:       cloneGeneratorAssignmentSettings(scenario.Assignment),
		// A scheduled run calibrates as its scenario says: the slot's
		// window leaves room for it (goalCalibrationWindow).
		ScenarioMode:   scenario.ScenarioMode,
		GoalConfig:     cloneGoalConfig(scenario.GoalConfig),
		TrafficProfile: cloneTrafficProfile(scenario.TrafficProfile),
	}
	advisory := tr.estimateCapacityAdvisoryForAssignment(testLike.ProjectID, groups, totalVUsers, duration, scenario.ResourceBaseline, testLike.RuntimeSettings, testLike.Assignment)
	testLike.CapacityAdvisory = advisory
	window := launchWindowForTest(testLike, plannedAt)
	generators := recommendedGeneratorCountForTest(testLike)
	if generators < 1 && totalVUsers > 0 {
		generators = 1
	}
	capacityGroups := launchGroupCapacities(testLike, plannedAt, plannedAt)
	return launchCapacityEvent{
		ID:                schedule.ID,
		Source:            "cron",
		Title:             testLike.Name,
		ProjectID:         testLike.ProjectID,
		StartAt:           window.StartAt,
		EndAt:             window.EndAt,
		Generators:        generators,
		VUsers:            launchEventPeakVUsers(capacityGroups, totalVUsers),
		GroupProfileKnown: true,
		Groups:            capacityGroups,
	}
}

func launchSampleTimes(window LaunchWindow, events []launchCapacityEvent, reservations []CapacityReservation, extraBoundaries []time.Time) []time.Time {
	values := []time.Time{window.StartAt, window.EndAt.Add(-time.Second)}
	for _, event := range events {
		if launchInstantInWindow(event.StartAt, window) {
			values = append(values, event.StartAt)
		}
		if launchInstantInWindow(event.EndAt, window) {
			values = append(values, event.EndAt)
		}
		for _, group := range event.Groups {
			if !group.StartAt.IsZero() && launchInstantInWindow(group.StartAt, window) {
				values = append(values, group.StartAt)
			}
			if !group.ReleaseAt.IsZero() && launchInstantInWindow(group.ReleaseAt, window) {
				values = append(values, group.ReleaseAt)
			}
			if launchInstantInWindow(group.EndAt, window) {
				values = append(values, group.EndAt)
			}
		}
	}
	for _, reservation := range normalizeCapacityReservations(reservations) {
		if reservation.StartsAt != nil && launchInstantInWindow(reservation.StartsAt.UTC(), window) {
			values = append(values, reservation.StartsAt.UTC())
		}
		if reservation.EndsAt != nil && launchInstantInWindow(reservation.EndsAt.UTC(), window) {
			values = append(values, reservation.EndsAt.UTC())
		}
	}
	// Evaluate at the exact instants a bound capacity timeslot opens or closes
	// inside the window so a short reservation that begins and ends between two
	// other sample points is not missed.
	for _, boundary := range extraBoundaries {
		if launchInstantInWindow(boundary.UTC(), window) {
			values = append(values, boundary.UTC())
		}
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Before(values[j]) })
	out := make([]time.Time, 0, len(values))
	seen := map[int64]struct{}{}
	for _, value := range values {
		key := value.Unix()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, value)
	}
	return out
}

func overlappingLaunchEvents(events []launchCapacityEvent, sample time.Time) []launchCapacityEvent {
	out := make([]launchCapacityEvent, 0)
	for _, event := range events {
		if !sample.Before(event.StartAt) && sample.Before(event.EndAt) {
			out = append(out, event)
		}
	}
	return out
}

func (tr *TestRunner) launchCapacityConflictAtLocked(proposal launchCapacityEvent, existing []launchCapacityEvent, sample time.Time) *LaunchConflict {
	conflicts := tr.launchCapacityConflictsAtLocked(proposal, existing, sample)
	if len(conflicts) == 0 {
		return nil
	}
	conflict := conflicts[0]
	return &conflict
}

func (tr *TestRunner) launchCapacityConflictsAtLocked(proposal launchCapacityEvent, existing []launchCapacityEvent, sample time.Time) []LaunchConflict {
	return tr.launchCapacityConflictsAtWithEvidenceLocked(proposal, existing, sample, tr.loadLaunchWindowEvidenceForProject(LaunchWindow{StartAt: sample, EndAt: sample.Add(time.Nanosecond)}, proposal.ProjectID, ""))
}

func (tr *TestRunner) launchCapacityConflictsAtWithEvidenceLocked(proposal launchCapacityEvent, existing []launchCapacityEvent, sample time.Time, evidence launchWindowEvidence) []LaunchConflict {
	availability := resolveCapacityAvailabilityAt(tr.settings, sample).EffectiveAvailableGenerators
	if availability < 1 {
		availability = tr.settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators
	}
	proposalGenerators, proposalVUsers := launchCapacityAt(proposal, sample)
	totalGenerators := proposalGenerators
	existingGenerators := 0
	globalTests := 1
	projectTests := 1
	projectVUsers := proposalVUsers
	byProject := map[string]int{proposal.ProjectID: proposalGenerators}
	for _, event := range existing {
		eventGenerators, eventVUsers := launchCapacityAt(event, sample)
		totalGenerators = saturatingAddNonNegative(totalGenerators, eventGenerators)
		existingGenerators = saturatingAddNonNegative(existingGenerators, eventGenerators)
		globalTests = saturatingAddNonNegative(globalTests, 1)
		existingProjectID := normalizeProjectID(event.ProjectID)
		byProject[existingProjectID] = saturatingAddNonNegative(byProject[existingProjectID], eventGenerators)
		if normalizeProjectID(event.ProjectID) == proposal.ProjectID {
			projectTests = saturatingAddNonNegative(projectTests, 1)
			projectVUsers = saturatingAddNonNegative(projectVUsers, eventVUsers)
		}
	}
	conflicts := make([]LaunchConflict, 0, 5)
	if tr.settings.General.MaxConcurrentTests > 0 && globalTests > tr.settings.General.MaxConcurrentTests {
		conflicts = append(conflicts, *launchConflictAt("global_concurrency_window", "controller", "", fmt.Sprintf("Window would exceed global max concurrent tests (%d).", tr.settings.General.MaxConcurrentTests), sample, totalGenerators, availability))
	}
	projectQuota, quotaOK := evidence.projectQuota.quotaForProject(proposal.ProjectID)
	if !quotaOK {
		conflicts = append(conflicts, *launchConflictAt("project_quota_evidence_unavailable", "project", proposal.ProjectID, "Project quota evidence changed while the launch window was evaluated; retry.", sample, totalGenerators, availability))
	}
	if maxConcurrent := projectQuota.maxConcurrentTests; quotaOK && maxConcurrent > 0 && projectTests > maxConcurrent {
		conflicts = append(conflicts, *launchConflictAt("project_concurrency_window", "project", proposal.ProjectID, fmt.Sprintf("Window would exceed project max concurrent tests (%d).", maxConcurrent), sample, totalGenerators, availability))
	}
	if maxVUsers := projectQuota.maxVUsers; quotaOK && maxVUsers > 0 && projectVUsers > maxVUsers && !proposal.ApprovedQuotaBurst {
		conflicts = append(conflicts, *launchConflictAt("project_vuser_window", "project", proposal.ProjectID, fmt.Sprintf("Window would exceed project VUser capacity (%d max VUsers).", maxVUsers), sample, totalGenerators, availability))
	}
	if existingGenerators > 0 && totalGenerators > availability {
		conflicts = append(conflicts, *launchConflictAt("generator_capacity_window", "controller", "", fmt.Sprintf("Window needs %d generators but only %d are available at %s.", totalGenerators, availability, sample.Format(time.RFC3339)), sample, totalGenerators, availability))
	}
	if conflict := tr.launchReservationConflictAtWithEvidenceLocked(proposal, byProject, sample, availability, evidence); conflict != nil {
		conflicts = append(conflicts, *conflict)
	}
	return conflicts
}

func (tr *TestRunner) launchReservationConflictAtWithEvidenceLocked(proposal launchCapacityEvent, byProject map[string]int, sample time.Time, availability int, evidence launchWindowEvidence) *LaunchConflict {
	activeSlots, err := boundTimeslotsActiveAtFromEvidence(evidence, sample)
	if err != nil {
		// Fail closed: report a transient conflict rather than clearing the launch
		// when reservation state cannot be read.
		return launchConflictAt("reservation_window", "capacity_reservation", proposal.ProjectID,
			fmt.Sprintf("Reservation state is temporarily unavailable at %s; try again.", sample.Format(time.RFC3339)), sample, 0, 0)
	}
	totalReserved, _ := reservationTotalsWithTimeslots(tr.settings, "", sample, activeSlots)
	if totalReserved <= 0 {
		return nil
	}
	if totalReserved > availability {
		totalReserved = availability
	}
	shared := maxInt(0, availability-totalReserved)
	sharedAfter := 0
	for projectID, active := range byProject {
		_, projectReserved := reservationTotalsWithTimeslots(tr.settings, projectID, sample, activeSlots)
		sharedAfter = saturatingAddNonNegative(sharedAfter, maxInt(0, active-projectReserved))
	}
	if sharedAfter > shared {
		return launchConflictAt("reservation_window", "capacity_reservation", proposal.ProjectID, fmt.Sprintf("A capacity reservation reduces the shared pool at %s.", sample.Format(time.RFC3339)), sample, sharedAfter, shared)
	}
	return nil
}

func launchConflictAt(code string, source string, resourceID string, message string, sample time.Time, required int, available int) *LaunchConflict {
	startsAt := sample.UTC()
	return &LaunchConflict{
		Code:                code,
		Severity:            "blocking",
		Source:              source,
		ResourceID:          resourceID,
		Message:             message,
		StartsAt:            &startsAt,
		RequiredGenerators:  required,
		AvailableGenerators: available,
	}
}

func (tr *TestRunner) launchGovernanceWindowConflictsLocked(test *ManagedTest, window LaunchWindow) []LaunchConflict {
	if test == nil {
		return nil
	}
	projectID := normalizeProjectID(test.ProjectID)
	conflicts := make([]LaunchConflict, 0)
	for _, schedule := range tr.listAllScenarioSchedulesLocked() {
		if schedule == nil || normalizeProjectID(schedule.ProjectID) != projectID {
			continue
		}
		for _, blocked := range schedule.BlackoutWindows {
			if launchScheduleWindowOverlaps(blocked, schedule.Timezone, window.StartAt, window.EndAt) {
				conflicts = append(conflicts, launchScheduleWindowConflict("blackout_window", "blackout", schedule.ID, blocked, window.StartAt))
				return conflicts
			}
		}
		for _, blocked := range schedule.MaintenanceWindows {
			if launchScheduleWindowOverlaps(blocked, schedule.Timezone, window.StartAt, window.EndAt) {
				conflicts = append(conflicts, launchScheduleWindowConflict("maintenance_window", "maintenance", schedule.ID, blocked, window.StartAt))
				return conflicts
			}
		}
		if schedule.ScenarioID == test.ScenarioID && len(schedule.AvailabilityWindows) > 0 && !launchScheduleAvailabilityAllows(schedule, window.StartAt, window.EndAt) {
			conflicts = append(conflicts, launchScheduleWindowConflict("availability_window", "availability", schedule.ID, schedule.AvailabilityWindows[0], window.StartAt))
			return conflicts
		}
	}
	return conflicts
}

func launchScheduleWindowConflict(code string, source string, scheduleID string, window storage.ScenarioScheduleWindow, startsAt time.Time) LaunchConflict {
	at := startsAt.UTC()
	return LaunchConflict{
		Code:       code,
		Severity:   "blocking",
		Source:     source,
		ResourceID: scheduleID,
		Message:    fmt.Sprintf("Launch window conflicts with %s window %q.", source, firstNonEmpty(window.Name, window.StartTime+"-"+window.EndTime)),
		StartsAt:   &at,
	}
}

func launchScheduleAvailabilityAllows(schedule *storage.ScenarioSchedule, start time.Time, end time.Time) bool {
	if schedule == nil || len(schedule.AvailabilityWindows) == 0 {
		return true
	}
	boundaries, err := launchScheduleWindowBoundaries(schedule.AvailabilityWindows, schedule.Timezone, start, end)
	if err != nil {
		return false
	}
	for index := 0; index+1 < len(boundaries); index++ {
		if boundaries[index+1].After(boundaries[index]) && !launchScheduleWindowAllowedAt(schedule.AvailabilityWindows, schedule.Timezone, boundaries[index]) {
			return false
		}
	}
	return true
}

func launchScheduleWindowAllowedAt(windows []storage.ScenarioScheduleWindow, fallbackTimezone string, candidate time.Time) bool {
	for _, window := range windows {
		if matches, err := scheduleWindowContains(window, fallbackTimezone, candidate); err == nil && matches {
			return true
		}
	}
	return false
}

func launchScheduleWindowOverlaps(window storage.ScenarioScheduleWindow, fallbackTimezone string, start time.Time, end time.Time) bool {
	if !end.After(start) {
		return false
	}
	boundaries, err := launchScheduleWindowBoundaries([]storage.ScenarioScheduleWindow{window}, fallbackTimezone, start, end)
	if err != nil {
		return false
	}
	for index := 0; index+1 < len(boundaries); index++ {
		if !boundaries[index+1].After(boundaries[index]) {
			continue
		}
		matches, matchErr := scheduleWindowContains(window, fallbackTimezone, boundaries[index])
		if matchErr == nil && matches {
			return true
		}
	}
	return false
}

// launchScheduleWindowBoundaries returns every instant at which the union of
// recurring minute-resolution schedule windows can change over [start, end).
// Evaluating each resulting half-open segment is exact, unlike fixed-interval
// sampling: it catches one-minute windows, disjoint availability gaps, overnight
// windows, and timezone offset changes.
func launchScheduleWindowBoundaries(windows []storage.ScenarioScheduleWindow, fallbackTimezone string, start time.Time, end time.Time) ([]time.Time, error) {
	start = start.UTC()
	end = end.UTC()
	if !end.After(start) {
		return []time.Time{start, end}, nil
	}
	values := []time.Time{start, end}
	locations := make(map[string]*time.Location)
	for _, window := range windows {
		timezone := firstNonEmpty(strings.TrimSpace(window.Timezone), strings.TrimSpace(fallbackTimezone), "UTC")
		location, ok := locations[timezone]
		if !ok {
			var err error
			location, err = cachedScheduleLocation(timezone)
			if err != nil {
				return nil, fmt.Errorf("invalid schedule window timezone %q: %w", timezone, err)
			}
			locations[timezone] = location
		}
		startMinute, err := parseScheduleWindowMinute(window.StartTime)
		if err != nil {
			return nil, err
		}
		endMinute, err := parseScheduleWindowMinute(window.EndTime)
		if err != nil {
			return nil, err
		}
		localStart := start.In(location)
		localEnd := end.In(location)
		day := time.Date(localStart.Year(), localStart.Month(), localStart.Day(), 12, 0, 0, 0, location).AddDate(0, 0, -2)
		lastDay := time.Date(localEnd.Year(), localEnd.Month(), localEnd.Day(), 12, 0, 0, 0, location).AddDate(0, 0, 2)
		for !day.After(lastDay) {
			for _, minute := range []int{0, startMinute, endMinute} {
				for _, instant := range launchWallClockInstants(location, day.Year(), day.Month(), day.Day(), minute) {
					if instant.After(start) && instant.Before(end) {
						values = append(values, instant)
					}
				}
			}
			day = day.AddDate(0, 0, 1)
		}
	}
	for _, location := range locations {
		values = append(values, launchTimezoneTransitions(location, start, end)...)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Before(values[j]) })
	out := values[:0]
	for _, value := range values {
		value = value.UTC()
		if len(out) == 0 || !value.Equal(out[len(out)-1]) {
			out = append(out, value)
		}
	}
	return out, nil
}

// launchWallClockInstants resolves both occurrences of an ambiguous wall clock
// during a fall-back transition and resolves none for a nonexistent spring-gap
// clock. Offset-transition boundaries below cover the latter discontinuity.
func launchWallClockInstants(location *time.Location, year int, month time.Month, day int, minuteOfDay int) []time.Time {
	hour := minuteOfDay / 60
	minute := minuteOfDay % 60
	wallUTC := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	probe := time.Date(year, month, day, hour, minute, 0, 0, location)
	offsets := make(map[int]struct{})
	for _, delta := range []time.Duration{-48 * time.Hour, -24 * time.Hour, 0, 24 * time.Hour, 48 * time.Hour} {
		_, offset := probe.Add(delta).Zone()
		offsets[offset] = struct{}{}
	}
	out := make([]time.Time, 0, len(offsets))
	for offset := range offsets {
		candidate := wallUTC.Add(-time.Duration(offset) * time.Second)
		local := candidate.In(location)
		if local.Year() == year && local.Month() == month && local.Day() == day && local.Hour() == hour && local.Minute() == minute {
			out = append(out, candidate.UTC())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

func launchTimezoneTransitions(location *time.Location, start time.Time, end time.Time) []time.Time {
	if location == nil || !end.After(start) {
		return nil
	}
	const step = 6 * time.Hour
	cursor := start.Add(-step).UTC()
	limit := end.Add(step).UTC()
	_, previousOffset := cursor.In(location).Zone()
	out := make([]time.Time, 0)
	for cursor.Before(limit) {
		next := cursor.Add(step)
		if next.After(limit) {
			next = limit
		}
		_, nextOffset := next.In(location).Zone()
		if nextOffset != previousOffset {
			lowUnix := cursor.Unix()
			highUnix := next.Unix()
			for highUnix-lowUnix > 1 {
				midUnix := lowUnix + (highUnix-lowUnix)/2
				_, offset := time.Unix(midUnix, 0).In(location).Zone()
				if offset == previousOffset {
					lowUnix = midUnix
				} else {
					highUnix = midUnix
				}
			}
			transition := time.Unix(highUnix, 0).UTC()
			if transition.After(start) && transition.Before(end) {
				out = append(out, transition)
			}
		}
		cursor = next
		previousOffset = nextOffset
	}
	return out
}

func launchIntervalsOverlap(leftStart time.Time, leftEnd time.Time, rightStart time.Time, rightEnd time.Time) bool {
	return leftStart.Before(rightEnd) && rightStart.Before(leftEnd)
}

func launchInstantInWindow(value time.Time, window LaunchWindow) bool {
	return !value.Before(window.StartAt) && value.Before(window.EndAt)
}

func (tr *TestRunner) launchStartWindowErrorLocked(test *ManagedTest, start time.Time, excludeTestID string, excludeScheduleID string) error {
	if test == nil {
		return nil
	}
	window := launchWindowForTest(test, start.UTC())
	evidence := tr.loadLaunchWindowEvidenceForProject(window, test.ProjectID, testAssignedPoolID(test))
	return tr.launchStartWindowErrorWithEvidenceLocked(test, start, excludeTestID, excludeScheduleID, evidence)
}

func (tr *TestRunner) launchStartWindowErrorForSweepLocked(test *ManagedTest, start time.Time, excludeTestID string, excludeScheduleID string) error {
	if test == nil {
		return nil
	}
	window := launchWindowForTest(test, start.UTC())
	evidence := tr.loadLaunchWindowEvidenceForProject(window, test.ProjectID, testAssignedPoolID(test))
	if err := startLaunchEvidenceRetryError(test, start, evidence); err != nil {
		return err
	}
	conflicts := tr.launchWindowConflictsWithEvidenceOptionsLocked(test, window, start.UTC(), excludeTestID, excludeScheduleID, evidence, false)
	if len(conflicts) == 0 {
		return nil
	}
	return &LaunchWindowConflictError{Conflicts: conflicts}
}

func (tr *TestRunner) launchStartWindowErrorWithEvidenceLocked(test *ManagedTest, start time.Time, excludeTestID string, excludeScheduleID string, evidence launchWindowEvidence) error {
	if test == nil {
		return nil
	}
	if err := startLaunchEvidenceRetryError(test, start, evidence); err != nil {
		return err
	}
	window := launchWindowForTest(test, start.UTC())
	conflicts := tr.launchWindowConflictsWithEvidenceLocked(test, window, start.UTC(), excludeTestID, excludeScheduleID, evidence)
	if len(conflicts) == 0 {
		return nil
	}
	return &LaunchWindowConflictError{Conflicts: conflicts}
}

func (tr *TestRunner) dueOneTimeScheduledTestIDsLocked(now time.Time, limit int) []string {
	type dueTest struct {
		id string
		at time.Time
	}
	due := make([]dueTest, 0)
	for id, test := range tr.tests {
		if test == nil || test.Status != "SCHEDULED" || test.ScheduledStartAt == nil {
			continue
		}
		if test.ScheduledStartAt.After(now) {
			continue
		}
		due = append(due, dueTest{id: id, at: test.ScheduledStartAt.UTC()})
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].at.Equal(due[j].at) {
			return due[i].id < due[j].id
		}
		return due[i].at.Before(due[j].at)
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	ids := make([]string, len(due))
	for index := range due {
		ids[index] = due[index].id
	}
	return ids
}

func (tr *TestRunner) markScheduledStartError(id string, message string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	test, ok := tr.tests[id]
	if !ok || test == nil || test.Status != "SCHEDULED" {
		return
	}
	previousError := test.Error
	test.Error = message
	if err := tr.saveManagedTestRecord(test); err != nil {
		test.Error = previousError
		slog.Warn("failed to persist scheduled start error", "test_id", id, "error", err)
		return
	}
	tr.broadcastEvent("test_schedule_blocked", cloneManagedTestLifecycleEvent(test))
}
