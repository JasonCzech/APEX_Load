package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/engine"
)

type RuntimeAdjustmentGroupRequest struct {
	Name           string   `json:"name"`
	TargetDuration string   `json:"target_duration,omitempty"`
	TargetVUsers   *int     `json:"target_vusers,omitempty"`
	TargetTPS      *float64 `json:"target_tps,omitempty"`
}

type RuntimeAdjustmentRequest struct {
	Groups           []RuntimeAdjustmentGroupRequest `json:"groups"`
	Transition       string                          `json:"transition,omitempty"`
	RampDuration     string                          `json:"ramp_duration,omitempty"`
	ExpectedRevision string                          `json:"expected_revision,omitempty"`
}

type RuntimeAdjustmentGroupPreview struct {
	Name             string   `json:"name"`
	CurrentDuration  string   `json:"current_duration"`
	TargetDuration   string   `json:"target_duration"`
	CurrentVUsers    int      `json:"current_vusers"`
	TargetVUsers     int      `json:"target_vusers"`
	CurrentTargetTPS *float64 `json:"current_target_tps,omitempty"`
	TargetTPS        *float64 `json:"target_tps,omitempty"`
	EffectiveEndAt   string   `json:"effective_end_at,omitempty"`
	RuntimeState     string   `json:"runtime_state"`
}

type RuntimeAdjustmentImpact struct {
	ScenarioDuration      string `json:"scenario_duration"`
	ScenarioEndAt         string `json:"scenario_end_at,omitempty"`
	PeakVUsers            int    `json:"peak_vusers"`
	RecommendedGenerators int    `json:"recommended_generators"`
}

type RuntimeAdjustmentPreview struct {
	TestID       string                          `json:"test_id"`
	Decision     string                          `json:"decision"`
	Revision     string                          `json:"revision"`
	Groups       []RuntimeAdjustmentGroupPreview `json:"groups"`
	Impact       RuntimeAdjustmentImpact         `json:"impact"`
	Conflicts    []LaunchConflict                `json:"conflicts,omitempty"`
	SafeProposal *RuntimeAdjustmentRequest       `json:"safe_proposal,omitempty"`
}

func effectiveGroupDuration(group TestGroup, fallback time.Duration) time.Duration {
	if parsed, err := time.ParseDuration(strings.TrimSpace(group.TargetDuration)); err == nil && parsed > 0 {
		return parsed
	}
	return fallback
}

// groupEndAfter is how long after the run's active origin a group that runs for
// duration ends. A group with a start offset begins that much later, and ends
// with the run at the latest.
func groupEndAfter(group TestGroup, duration, run time.Duration) time.Duration {
	offset := groupStartOffsetDuration(group)
	if offset <= 0 {
		return duration
	}
	if run > 0 && offset+duration > run {
		return run
	}
	return offset + duration
}

func runtimeAdjustmentRevision(test *ManagedTest) string {
	if test == nil {
		return ""
	}
	type groupRevision struct {
		Name, Duration, State string
		VUsers                int
		TargetTPS             float64
	}
	groups := make([]groupRevision, 0, len(test.Groups))
	for _, group := range test.Groups {
		targetTPS := 0.0
		if status, ok := test.GoalTargets[group.Name]; ok {
			targetTPS = status.TargetTPS
		}
		groups = append(groups, groupRevision{group.Name, effectiveGroupDuration(group, test.Duration).String(), group.RuntimeState, groupCurrentVUsers(group), targetTPS})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	payload, _ := json.Marshal(struct {
		ID, Status      string
		Duration        int64
		CumulativePause int64
		StartedAt       *time.Time
		Groups          []groupRevision
	}{test.ID, test.Status, int64(test.Duration), int64(test.CumulativePause), cloneTimePtr(test.StartedAt), groups})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:12])
}

func applyRuntimeAdjustmentRequest(test *ManagedTest, req RuntimeAdjustmentRequest) (*ManagedTest, []RuntimeAdjustmentGroupPreview, error) {
	if test == nil {
		return nil, nil, fmt.Errorf("test is required")
	}
	proposal := *test
	proposal.Groups = append([]TestGroup(nil), test.Groups...)
	byName := make(map[string]RuntimeAdjustmentGroupRequest, len(req.Groups))
	for _, change := range req.Groups {
		name := strings.TrimSpace(change.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("group name is required")
		}
		if _, duplicate := byName[name]; duplicate {
			return nil, nil, fmt.Errorf("group %q is repeated", name)
		}
		byName[name] = change
	}
	if len(byName) == 0 {
		return nil, nil, fmt.Errorf("at least one group adjustment is required")
	}
	maxDuration := time.Duration(0)
	previews := make([]RuntimeAdjustmentGroupPreview, 0, len(proposal.Groups))
	for index := range proposal.Groups {
		group := &proposal.Groups[index]
		currentDuration := effectiveGroupDuration(test.Groups[index], test.Duration)
		targetDuration := currentDuration
		currentVUsers := groupCurrentVUsers(test.Groups[index])
		targetVUsers := currentVUsers
		currentTPS := 0.0
		if status, ok := test.GoalTargets[group.Name]; ok {
			currentTPS = status.TargetTPS
		}
		var targetTPS *float64
		if change, ok := byName[group.Name]; ok {
			if group.RuntimeState == "ended" {
				return nil, nil, fmt.Errorf("group %q has ended and cannot be adjusted", group.Name)
			}
			if group.RuntimeState == "stopping" {
				return nil, nil, fmt.Errorf("group %q is stopping and cannot be adjusted", group.Name)
			}
			if strings.TrimSpace(change.TargetDuration) != "" {
				if test.StopAt != nil && !test.StopAt.IsZero() {
					return nil, nil, fmt.Errorf("test duration is pinned to stop_at (%s) and cannot be adjusted", test.StopAt.UTC().Format(time.RFC3339))
				}
				parsed, err := time.ParseDuration(change.TargetDuration)
				if err != nil || parsed <= 0 {
					return nil, nil, fmt.Errorf("group %q target_duration must be a positive duration", group.Name)
				}
				targetDuration = parsed
			}
			if change.TargetVUsers != nil {
				if test.ScenarioMode == "goal_oriented" {
					return nil, nil, fmt.Errorf("goal-oriented group %q must adjust target_tps instead of VUsers", group.Name)
				}
				if *change.TargetVUsers < 0 || *change.TargetVUsers > maxManagedTestVUsers {
					return nil, nil, fmt.Errorf("group %q target_vusers is outside the supported range", group.Name)
				}
				if limit := observerVUserCap(group.Protocol); group.Role == GroupRoleObserver && *change.TargetVUsers > limit {
					return nil, nil, fmt.Errorf("observer group %q cannot exceed %d VUsers", group.Name, limit)
				}
				if isDeviceGroup(*group) && *change.TargetVUsers != currentVUsers {
					return nil, nil, deviceGroupResizeError(group.Name, currentVUsers)
				}
				targetVUsers = *change.TargetVUsers
				if group.stageDriven {
					group.currentVUsers = targetVUsers
				} else {
					group.VUsers = targetVUsers
				}
			}
			if change.TargetTPS != nil {
				if test.ScenarioMode != "goal_oriented" || *change.TargetTPS <= 0 || math.IsNaN(*change.TargetTPS) || math.IsInf(*change.TargetTPS, 0) {
					return nil, nil, fmt.Errorf("group %q target_tps is invalid for this scenario", group.Name)
				}
				if err := liveTargetTPSDeviceGroupError(test, group.Name); err != nil {
					return nil, nil, err
				}
				value := *change.TargetTPS
				targetTPS = &value
			}
		}
		group.TargetDuration = targetDuration.String()
		if group.RuntimeState == "" {
			group.RuntimeState = "running"
		}
		end := groupEndAfter(*group, targetDuration, 0)
		// A group whose duration was not changed never lengthens the run, also
		// one whose start offset leaves it no time of its own. (The dashboard
		// sends every selected group's current duration.)
		if targetDuration == currentDuration && test.Duration > 0 && end > test.Duration {
			end = test.Duration
		}
		if end > maxDuration {
			maxDuration = end
		}
		previews = append(previews, RuntimeAdjustmentGroupPreview{
			Name: group.Name, CurrentDuration: currentDuration.String(), TargetDuration: targetDuration.String(),
			CurrentVUsers: currentVUsers, TargetVUsers: targetVUsers, TargetTPS: targetTPS, RuntimeState: group.RuntimeState,
		})
		if currentTPS > 0 {
			previews[len(previews)-1].CurrentTargetTPS = &currentTPS
		}
	}
	for name := range byName {
		found := false
		for _, group := range proposal.Groups {
			if group.Name == name {
				found = true
				break
			}
		}
		if !found {
			return nil, nil, fmt.Errorf("group not found: %s", name)
		}
	}
	proposal.Duration = maxDuration
	proposal.DurationStr = maxDuration.String()
	proposal.TotalVUsers = capacityVUsersForGroups(proposal.Groups)
	return &proposal, previews, nil
}

func (tr *TestRunner) PreviewRuntimeAdjustment(id string, req RuntimeAdjustmentRequest) (*RuntimeAdjustmentPreview, error) {
	if !tr.isExecutionLeader() {
		return nil, errNotExecutionLeader
	}
	id = tr.refreshForeignSlotProjectionIfNeeded(id)
	now := time.Now().UTC()
	tr.mu.RLock()
	id = tr.resolveRefKeyLocked(id)
	current := tr.tests[id]
	if current == nil {
		tr.mu.RUnlock()
		return nil, fmt.Errorf("test not found: %s", id)
	}
	if err := tr.requireTestExecutionSlotLocked(current); err != nil {
		tr.mu.RUnlock()
		return nil, err
	}
	if current.Status != "RUNNING" {
		status := current.Status
		tr.mu.RUnlock()
		return nil, fmt.Errorf("test is %s, must be RUNNING to adjust runtime", status)
	}
	projection, groups, err := applyRuntimeAdjustmentRequest(current, req)
	if err == nil {
		err = applyRuntimeAdjustmentRampProfile(projection, groups, req, now)
	}
	revision := runtimeAdjustmentRevision(current)
	currentSnapshot := *current
	currentSnapshot.Groups = append([]TestGroup(nil), current.Groups...)
	currentSnapshot.GoalTargets = cloneGoalTargetStatusMap(current.GoalTargets)
	timeslotID := ""
	if current.TimeslotID != nil {
		timeslotID = *current.TimeslotID
	}
	tr.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	start := calendarTestStart(projection)
	if start.IsZero() {
		start = now
	}
	window := launchWindowForTestAt(projection, start, now)
	evidence := tr.loadLaunchWindowEvidenceWithBoundTimeslotForProject(window, timeslotID, projection.ProjectID, testAssignedPoolID(projection))

	tr.mu.Lock()
	current = tr.tests[id]
	if current == nil || runtimeAdjustmentRevision(current) != revision {
		tr.mu.Unlock()
		return nil, fmt.Errorf("runtime state changed while the preview was calculated; retry")
	}
	conflicts := tr.runtimeAdjustmentConflictsLocked(projection, window, now, id, evidence)
	tr.mu.Unlock()

	activeOrigin := runtimeGroupActiveOrigin(&currentSnapshot, start)
	for i := range groups {
		duration, _ := time.ParseDuration(groups[i].TargetDuration)
		if i < len(currentSnapshot.Groups) {
			duration = groupEndAfter(currentSnapshot.Groups[i], duration, projection.Duration)
		}
		end := activeOrigin.Add(duration + currentSnapshot.CumulativePause)
		groups[i].EffectiveEndAt = end.UTC().Format(time.RFC3339)
	}
	decision := "allowed"
	if len(conflicts) > 0 {
		decision = "blocked"
	}
	preview := &RuntimeAdjustmentPreview{TestID: id, Decision: decision, Revision: revision, Groups: groups, Conflicts: conflicts}
	preview.Impact = RuntimeAdjustmentImpact{ScenarioDuration: projection.Duration.String(), ScenarioEndAt: window.EndAt.Format(time.RFC3339), PeakVUsers: maxInt(currentSnapshot.TotalVUsers, projection.TotalVUsers), RecommendedGenerators: recommendedGeneratorCountForTest(projection)}
	if len(conflicts) > 0 {
		preview.SafeProposal = tr.safeRuntimeAdjustmentProposal(id, &currentSnapshot, req, revision, start, now, evidence)
	}
	return preview, nil
}

func applyRuntimeAdjustmentRampProfile(projection *ManagedTest, groups []RuntimeAdjustmentGroupPreview, req RuntimeAdjustmentRequest, now time.Time) error {
	if projection == nil || !strings.EqualFold(req.Transition, "gradual") {
		return nil
	}
	rampDuration, err := time.ParseDuration(req.RampDuration)
	if err != nil || rampDuration <= 0 {
		return fmt.Errorf("ramp_duration must be positive for a gradual transition")
	}
	ramps := make(map[string]VUserRampStatus, len(projection.VUserRamps)+len(groups))
	for name, ramp := range projection.VUserRamps {
		ramps[name] = ramp
	}
	projection.VUserRamps = ramps
	for _, result := range groups {
		if result.TargetVUsers >= result.CurrentVUsers {
			continue
		}
		projection.VUserRamps[result.Name] = VUserRampStatus{
			Group: result.Name, StartVUsers: result.CurrentVUsers, TargetVUsers: result.TargetVUsers,
			StartedAt: now, RampDuration: rampDuration.String(), RampDurationSeconds: int64(rampDuration / time.Second),
		}
	}
	return nil
}

func (tr *TestRunner) runtimeAdjustmentConflictsLocked(proposal *ManagedTest, window LaunchWindow, now time.Time, id string, evidence launchWindowEvidence) []LaunchConflict {
	tr.refreshCapacityAdvisoryLocked(proposal)
	current := tr.tests[id]
	if tr.workerBypassesMirrorQuotaLocked(current, proposal, now) {
		var conflicts []LaunchConflict
		if blocked, reason := tr.evaluateLocalPodPlacementBlockLocked(proposal); blocked {
			conflicts = append(conflicts, LaunchConflict{Code: "pod_placement", Severity: "blocking", Source: "capacity", Message: reason})
		}
		if projectQuota, quotaOK := evidence.projectQuota.quotaFor(proposal); quotaOK {
			if quotaErr := enforceTestQuotaWithProjectQuota(projectQuota, managedTestCapacityVUsers(proposal), proposal.Duration, proposal.Status); quotaErr != nil {
				conflicts = append(conflicts, LaunchConflict{Code: "project_quota", Severity: "blocking", Source: "project", Message: quotaErr.Error()})
			}
		}
		return conflicts
	}
	conflicts := tr.launchWindowConflictsWithEvidenceLocked(proposal, window, now, id, "", evidence)
	projectQuota, quotaOK := evidence.projectQuota.quotaFor(proposal)
	if !quotaOK {
		return append(conflicts, LaunchConflict{Code: "project_quota_evidence_unavailable", Severity: "blocking", Source: "project", Message: "Project quota evidence changed while the adjustment was evaluated; retry."})
	}
	if quotaErr := enforceTestQuotaWithProjectQuota(projectQuota, managedTestCapacityVUsers(proposal), proposal.Duration, proposal.Status); quotaErr != nil {
		return append(conflicts, LaunchConflict{Code: "project_quota", Severity: "blocking", Source: "project", Message: quotaErr.Error()})
	}
	return conflicts
}

// safeRuntimeAdjustmentProposal preserves requested reductions and searches the
// line of requested increases for the largest admissible point. Duration is
// rounded to seconds and VUsers to integers, so the result has the same
// precision as the public controls.
func (tr *TestRunner) safeRuntimeAdjustmentProposal(id string, current *ManagedTest, requested RuntimeAdjustmentRequest, revision string, start, now time.Time, evidence launchWindowEvidence) *RuntimeAdjustmentRequest {
	if current == nil {
		return nil
	}
	build := func(factor float64) RuntimeAdjustmentRequest {
		result := RuntimeAdjustmentRequest{Transition: requested.Transition, RampDuration: requested.RampDuration, ExpectedRevision: revision}
		for _, change := range requested.Groups {
			candidate := change
			var currentGroup *TestGroup
			for index := range current.Groups {
				if current.Groups[index].Name == change.Name {
					currentGroup = &current.Groups[index]
					break
				}
			}
			if currentGroup == nil {
				continue
			}
			fromDuration := effectiveGroupDuration(*currentGroup, current.Duration)
			if toDuration, err := time.ParseDuration(change.TargetDuration); err == nil && toDuration > fromDuration {
				candidate.TargetDuration = (fromDuration + time.Duration(float64(toDuration-fromDuration)*factor)).Round(time.Second).String()
			}
			fromVUsers := groupCurrentVUsers(*currentGroup)
			if change.TargetVUsers != nil && *change.TargetVUsers > fromVUsers {
				value := fromVUsers + int(math.Floor(float64(*change.TargetVUsers-fromVUsers)*factor))
				candidate.TargetVUsers = &value
			}
			if change.TargetTPS != nil {
				fromTPS := 0.0
				if target, ok := current.GoalTargets[change.Name]; ok {
					fromTPS = target.TargetTPS
				}
				if *change.TargetTPS > fromTPS {
					value := fromTPS + (*change.TargetTPS-fromTPS)*factor
					candidate.TargetTPS = &value
				}
			}
			result.Groups = append(result.Groups, candidate)
		}
		return result
	}
	allowed := func(candidate RuntimeAdjustmentRequest) bool {
		proposal, groups, err := applyRuntimeAdjustmentRequest(current, candidate)
		if err != nil {
			return false
		}
		if err := applyRuntimeAdjustmentRampProfile(proposal, groups, candidate, now); err != nil {
			return false
		}
		window := launchWindowForTestAt(proposal, start, now)
		tr.mu.Lock()
		defer tr.mu.Unlock()
		live := tr.tests[id]
		return live != nil && runtimeAdjustmentRevision(live) == revision && len(tr.runtimeAdjustmentConflictsLocked(proposal, window, now, id, evidence)) == 0
	}
	base := build(0)
	if !allowed(base) {
		return nil
	}
	low, high := 0.0, 1.0
	for range 24 {
		mid := (low + high) / 2
		if allowed(build(mid)) {
			low = mid
		} else {
			high = mid
		}
	}
	returnValue := build(low)
	if low <= 0 && len(returnValue.Groups) == 0 {
		return nil
	}
	return &returnValue
}

func (tr *TestRunner) ApplyRuntimeAdjustment(id string, req RuntimeAdjustmentRequest) (*RuntimeAdjustmentPreview, error) {
	if !tr.isExecutionLeader() {
		return nil, errNotExecutionLeader
	}
	id = tr.refreshForeignSlotProjectionIfNeeded(id)
	// Serialize the composite control exclusively per test so concurrent
	// adjustments cannot interleave between independently fenced steps while
	// standalone controls take a shared read lock.
	unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentExclusive(id)
	defer unlockRuntimeAdj()
	preview, err := tr.PreviewRuntimeAdjustment(id, req)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.ExpectedRevision) == "" || req.ExpectedRevision != preview.Revision {
		return preview, fmt.Errorf("runtime adjustment preview is stale")
	}
	if preview.Decision != "allowed" {
		return preview, fmt.Errorf("runtime adjustment conflicts with scheduled capacity")
	}

	unlockScaleQuota := tr.lockTestScaleQuota(preview.TestID)

	now := time.Now().UTC()
	tr.mu.RLock()
	test := tr.tests[preview.TestID]
	if test == nil || test.Status != "RUNNING" || runtimeAdjustmentRevision(test) != preview.Revision {
		tr.mu.RUnlock()
		unlockScaleQuota()
		return preview, fmt.Errorf("runtime adjustment preview is stale")
	}
	projection, _, projErr := applyRuntimeAdjustmentRequest(test, req)
	if projErr != nil {
		tr.mu.RUnlock()
		unlockScaleQuota()
		return nil, projErr
	}
	oldDuration := test.Duration
	oldGroups := cloneArchiveTestGroups(test.Groups)
	oldGoalConfig := cloneGoalConfig(test.GoalConfig)
	oldGoalTargets := cloneGoalTargetStatusMap(test.GoalTargets)
	oldTargets := make(map[string]int, len(test.Groups))
	hasActiveRamp := make(map[string]bool, len(test.Groups))
	rampTargets := make(map[string]int, len(test.Groups))
	for _, group := range test.Groups {
		oldTargets[group.Name] = groupCurrentVUsers(group)
		if ramp := test.vuserScaleRamps[group.Name]; ramp != nil {
			hasActiveRamp[group.Name] = true
			rampTargets[group.Name] = ramp.status.TargetVUsers
		}
	}
	targetWindowEnd := runtimeProposalWindowEnd(projection, now)
	proposedCeiling := admissionVUserCeiling(projection)
	previousReserved := test.reservedVUsers
	previousWindowEnd := cloneTimePtr(effectiveReservedQuotaWindowEndLocked(test))
	oldCommittedWindowEnd := cloneTimePtr(test.CapacityWindowEndAt)
	windowExtended := targetWindowEnd != nil && (previousWindowEnd == nil || targetWindowEnd.After(*previousWindowEnd))
	needQuotaReserve := (tr.scaleOutEnabled && tr.runnerExecutionSlot() >= 1 && !tr.workerBypassesMirrorQuotaLocked(test, projection, now)) ||
		(tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 && tr.durableExecutionFence && (proposedCeiling > previousReserved || windowExtended))
	tr.mu.RUnlock()

	var quotaAdj runtimeQuotaAdjustment
	if needQuotaReserve {
		var quotaErr error
		quotaAdj, quotaErr = tr.reserveRuntimeQuotaOffLock(context.Background(), preview.TestID, previousReserved, previousWindowEnd, proposedCeiling, targetWindowEnd)
		if quotaErr != nil {
			unlockScaleQuota()
			return nil, quotaErr
		}
	}
	// Release scaleQuotaMu before calling adjustDurationInternal / scaleVUsersForRuntimeAdjustment
	// so lock ordering remains strictly runtimeAdjustmentGates -> lifecycleControl -> remoteControlGates -> scaleQuotaMu -> tr.mu.
	unlockScaleQuota()

	var cancelledRampQuota runtimeQuotaAdjustment
	testsWindowExtended := false
	newDuration, _ := time.ParseDuration(preview.Impact.ScenarioDuration)
	durationChanged := newDuration != oldDuration
	if durationChanged {
		committedWin, err := tr.adjustDurationInternalWithPreReservedWindow(preview.TestID, newDuration, previousWindowEnd, windowExtended, quotaAdj.applied)
		if committedWin {
			testsWindowExtended = true
		}
		if err != nil {
			if quotaAdj.applied {
				unlockRelQuota := tr.lockTestScaleQuota(preview.TestID)
				tr.mu.Lock()
				floor := 0
				updateWin := false
				if cur := tr.tests[preview.TestID]; cur != nil {
					nonTerminal := !isTerminalTestStatus(cur.Status)
					durationAtOld := cur.Duration == oldDuration
					if windowExtended && nonTerminal && durationAtOld && !testsWindowExtended {
						cur.reservedWindowEndAt = cloneTimePtr(previousWindowEnd)
						updateWin = true
					}
					floor = activeAndRampFloorVUsersLocked(cur)
				}
				tr.mu.Unlock()
				quotaAdj.raiseSeq = 0
				tr.releaseRuntimeQuotaAdjustmentBestEffort(quotaAdj, floor, updateWin)
				unlockRelQuota()
			}
			return nil, err
		}
	}
	applied := make([]string, 0)
	// Order VUser reductions and non-expanding active-ramp cancellations before
	// VUser increases so swaps within a ceiling or lower-than-ramp adjustments
	// never spike transiently or shrink reserved quota mid-operation.
	orderedChanges := make([]RuntimeAdjustmentGroupRequest, 0, len(req.Groups))
	isFirstPassVUserChange := func(change RuntimeAdjustmentGroupRequest) bool {
		if change.TargetVUsers == nil {
			return false
		}
		target := *change.TargetVUsers
		current := oldTargets[change.Name]
		if target < current {
			return true
		}
		if hasActiveRamp[change.Name] && target <= max(current, rampTargets[change.Name]) {
			return true
		}
		return false
	}
	for _, change := range req.Groups {
		if isFirstPassVUserChange(change) {
			orderedChanges = append(orderedChanges, change)
		}
	}
	for _, change := range req.Groups {
		if change.TargetTPS != nil {
			orderedChanges = append(orderedChanges, change)
		}
	}
	for _, change := range req.Groups {
		if change.TargetVUsers != nil && !isFirstPassVUserChange(change) && *change.TargetVUsers > oldTargets[change.Name] {
			orderedChanges = append(orderedChanges, change)
		}
	}
	for _, change := range orderedChanges {
		if change.TargetTPS != nil {
			if _, err := tr.updateGoalTargetTPSWithGates(preview.TestID, change.Name, *change.TargetTPS, false); err != nil {
				return nil, tr.rollbackRuntimeAdjustmentWithWindowState(preview.TestID, oldDuration, newDuration, durationChanged, oldGroups, oldGoalConfig, oldGoalTargets, oldTargets, applied, oldCommittedWindowEnd, previousWindowEnd, quotaAdj, cancelledRampQuota, windowExtended, testsWindowExtended, err)
			}
			continue
		}
		if change.TargetVUsers == nil || (*change.TargetVUsers == oldTargets[change.Name] && !hasActiveRamp[change.Name]) {
			continue
		}
		options := ScaleVUsersOptions{
			deferQuotaRelease: true,
			rampQuotaSink:     &cancelledRampQuota,
		}
		if strings.EqualFold(req.Transition, "gradual") {
			options.RampDuration, err = time.ParseDuration(req.RampDuration)
			if err != nil || options.RampDuration <= 0 {
				return nil, tr.rollbackRuntimeAdjustmentWithWindowState(preview.TestID, oldDuration, newDuration, durationChanged, oldGroups, oldGoalConfig, oldGoalTargets, oldTargets, applied, oldCommittedWindowEnd, previousWindowEnd, quotaAdj, cancelledRampQuota, windowExtended, testsWindowExtended, fmt.Errorf("ramp_duration must be positive for a gradual transition"))
			}
			if quotaAdj.applied {
				options.inheritedQuota = &runtimeQuotaAdjustment{
					applied:                true,
					testID:                 preview.TestID,
					previousReserved:       quotaAdj.previousReserved,
					previousWindowEnd:      cloneTimePtr(quotaAdj.previousWindowEnd),
					usedPrimaryRPC:         quotaAdj.usedPrimaryRPC,
					workerSlot:             quotaAdj.workerSlot,
					executionGeneration:    quotaAdj.executionGeneration,
					raiseSeq:               quotaAdj.raiseSeq,
					knownUpdatedAtUnixNano: quotaAdj.knownUpdatedAtUnixNano,
				}
			}
		}
		if err := tr.scaleVUsersForRuntimeAdjustment(preview.TestID, change.Name, *change.TargetVUsers, options); err != nil {
			return nil, tr.rollbackRuntimeAdjustmentWithWindowState(preview.TestID, oldDuration, newDuration, durationChanged, oldGroups, oldGoalConfig, oldGoalTargets, oldTargets, applied, oldCommittedWindowEnd, previousWindowEnd, quotaAdj, cancelledRampQuota, windowExtended, testsWindowExtended, err)
		}
		applied = append(applied, change.Name)
	}

	unlockCommitArch := tr.lockArchiveCommitFence(preview.TestID)
	unlockCommitQuota := tr.lockTestScaleQuota(preview.TestID)
	tr.mu.Lock()
	test = tr.tests[preview.TestID]
	if test == nil || test.Status != "RUNNING" || test.remoteFinalizing {
		tr.mu.Unlock()
		unlockCommitQuota()
		unlockCommitArch()
		return nil, tr.rollbackRuntimeAdjustmentWithWindowState(preview.TestID, oldDuration, newDuration, durationChanged, oldGroups, oldGoalConfig, oldGoalTargets, oldTargets, applied, oldCommittedWindowEnd, previousWindowEnd, quotaAdj, cancelledRampQuota, windowExtended, testsWindowExtended, fmt.Errorf("test lifecycle changed during runtime adjustment"))
	}
	preCommitGroups := cloneArchiveTestGroups(test.Groups)
	start := calendarTestStart(test)
	for _, result := range preview.Groups {
		for index := range test.Groups {
			if test.Groups[index].Name != result.Name {
				continue
			}
			test.Groups[index].TargetDuration = result.TargetDuration
			test.Groups[index].earlyEnd = 0
			if end := effectiveGroupDuration(test.Groups[index], test.Duration); groupEndAfter(test.Groups[index], end, test.Duration) < test.Duration {
				test.Groups[index].earlyEnd = end
			}
			if test.Groups[index].RuntimeState == "" {
				test.Groups[index].RuntimeState = "running"
			}
			if result.EffectiveEndAt != "" {
				if value, parseErr := time.Parse(time.RFC3339, result.EffectiveEndAt); parseErr == nil {
					test.Groups[index].EffectiveEndAt = &value
				}
			}
		}
	}
	committedWindowEnd := runtimeProposalWindowEnd(test, time.Now().UTC())
	advanceCommittedWindow := shouldAdvanceCommittedCapacityWindowLocked(test, committedWindowEnd, quotaAdj.applied || testsWindowExtended)
	recordSnap := tr.prepareManagedTestRecordSaveLocked(test)
	if advanceCommittedWindow {
		recordSnap.record.CapacityWindowEndAt = cloneTimePtr(committedWindowEnd)
	}
	floorAfterCommit := activeAndRampFloorVUsersLocked(test)
	curReservedAfterCommit := test.reservedVUsers
	tr.mu.Unlock()
	if saveErr := tr.persistPreparedManagedTestRecordSave(recordSnap); saveErr != nil {
		tr.mu.Lock()
		if cur := tr.tests[preview.TestID]; cur == test && !isTerminalTestStatus(cur.Status) {
			cur.Groups = preCommitGroups
		}
		tr.mu.Unlock()
		unlockCommitQuota()
		unlockCommitArch()
		return nil, tr.rollbackRuntimeAdjustmentWithWindowState(preview.TestID, oldDuration, newDuration, durationChanged, oldGroups, oldGoalConfig, oldGoalTargets, oldTargets, applied, oldCommittedWindowEnd, previousWindowEnd, quotaAdj, cancelledRampQuota, windowExtended, testsWindowExtended, saveErr)
	}
	if advanceCommittedWindow {
		tr.mu.Lock()
		if cur := tr.tests[preview.TestID]; cur == test && !isTerminalTestStatus(cur.Status) {
			cur.CapacityWindowEndAt = cloneTimePtr(committedWindowEnd)
			if cur.reservedWindowEndAt == nil || committedWindowEnd.After(*cur.reservedWindowEndAt) {
				cur.reservedWindowEndAt = cloneTimePtr(committedWindowEnd)
			}
		}
		tr.mu.Unlock()
	}
	unlockCommitArch()
	if curReservedAfterCommit > floorAfterCommit || cancelledRampQuota.applied {
		usedPrimaryRPC := quotaAdj.usedPrimaryRPC || cancelledRampQuota.usedPrimaryRPC || (tr.scaleOutEnabled && tr.runnerExecutionSlot() >= 1)
		execGen := quotaAdj.executionGeneration
		if execGen == 0 {
			execGen = cancelledRampQuota.executionGeneration
		}
		tr.releaseRuntimeQuotaAdjustmentBestEffort(
			tr.newShrinkQuotaAdjustment(preview.TestID, floorAfterCommit, usedPrimaryRPC, execGen),
			floorAfterCommit, false,
		)
	}
	unlockCommitQuota()
	for _, result := range preview.Groups {
		duration, _ := time.ParseDuration(result.TargetDuration)
		tr.scheduleRuntimeGroupDeadline(preview.TestID, result.Name, start, duration)
	}
	return tr.PreviewRuntimeAdjustment(preview.TestID, req)
}

func (tr *TestRunner) rollbackRuntimeAdjustment(id string, duration time.Duration, appliedDuration time.Duration, durationChanged bool, groups []TestGroup, goalConfig *GoalConfig, goalTargets map[string]GoalTargetStatus, targets map[string]int, applied []string, previousWindowEnd *time.Time, quotaAdj, cancelledRampQuota runtimeQuotaAdjustment, windowExtended bool, cause error) error {
	return tr.rollbackRuntimeAdjustmentWithWindowState(id, duration, appliedDuration, durationChanged, groups, goalConfig, goalTargets, targets, applied, previousWindowEnd, previousWindowEnd, quotaAdj, cancelledRampQuota, windowExtended, false, cause)
}

func (tr *TestRunner) rollbackRuntimeAdjustmentWithWindowState(id string, duration time.Duration, appliedDuration time.Duration, durationChanged bool, groups []TestGroup, goalConfig *GoalConfig, goalTargets map[string]GoalTargetStatus, targets map[string]int, applied []string, oldCommittedWindowEnd, previousWindowEnd *time.Time, quotaAdj, cancelledRampQuota runtimeQuotaAdjustment, windowExtended, testsWindowExtended bool, cause error) error {
	var compensationErr error
	for index := len(applied) - 1; index >= 0; index-- {
		if err := tr.scaleVUsersNowWithOptions(id, applied[index], targets[applied[index]], true, nil, ScaleVUsersOptions{
			deferQuotaRelease: true,
			rampQuotaSink:     &cancelledRampQuota,
		}); err != nil {
			compensationErr = errors.Join(compensationErr, fmt.Errorf("restore group %q VUsers: %w", applied[index], err))
		}
	}
	tr.mu.RLock()
	current := tr.tests[id]
	currentDuration := time.Duration(0)
	if current != nil {
		currentDuration = current.Duration
	}
	tr.mu.RUnlock()
	if durationChanged && currentDuration == appliedDuration {
		if err := tr.adjustDurationInternal(id, duration); err != nil {
			compensationErr = errors.Join(compensationErr, fmt.Errorf("restore duration: %w", err))
		}
	}
	releaseRelArchOnce := sync.OnceFunc(tr.lockArchiveCommitFence(id))
	defer releaseRelArchOnce()
	releaseRelQuotaOnce := sync.OnceFunc(tr.lockTestScaleQuota(id))
	defer releaseRelQuotaOnce()
	var recordSnap *managedTestRecordSaveSnapshot
	var floor int
	var curReserved int
	var targetTest *ManagedTest
	var preGroups []TestGroup
	var preGoalConfig *GoalConfig
	var preGoalTargets map[string]GoalTargetStatus
	var preTotalVUsers int
	canSyncCaps := false
	nonTerminal := false
	durationRestored := false
	unpersistedSaveFailure := false
	revertCommittedWindow := false
	tr.mu.Lock()
	if test := tr.tests[id]; test != nil {
		targetTest = test
		nonTerminal = !isTerminalTestStatus(test.Status)
		durationRestored = !durationChanged || test.Duration == duration
		if nonTerminal && test.Status != "STOPPING" && !test.remoteFinalizing {
			canSyncCaps = true
			preGroups = cloneArchiveTestGroups(test.Groups)
			preGoalConfig = cloneGoalConfig(test.GoalConfig)
			preGoalTargets = cloneGoalTargetStatusMap(test.GoalTargets)
			preTotalVUsers = test.TotalVUsers
			if durationRestored {
				oldByName := make(map[string]TestGroup, len(groups))
				for _, prev := range groups {
					oldByName[prev.Name] = prev
				}
				for idx := range test.Groups {
					if prev, ok := oldByName[test.Groups[idx].Name]; ok {
						test.Groups[idx].TargetDuration = prev.TargetDuration
						test.Groups[idx].earlyEnd = prev.earlyEnd
						test.Groups[idx].RuntimeState = prev.RuntimeState
						test.Groups[idx].EffectiveEndAt = cloneTimePtr(prev.EffectiveEndAt)
						test.Groups[idx].EndedAt = cloneTimePtr(prev.EndedAt)
					}
				}
			}
			test.GoalConfig = cloneGoalConfig(goalConfig)
			test.GoalTargets = cloneGoalTargetStatusMap(goalTargets)
			test.TotalVUsers = capacityVUsersForGroups(test.Groups)
			recordSnap = tr.prepareManagedTestRecordSaveLocked(test)
			if !hasBoundCapacityTimeslot(test) && durationRestored && testsWindowExtended {
				recordSnap.record.CapacityWindowEndAt = cloneTimePtr(oldCommittedWindowEnd)
				revertCommittedWindow = true
			}
		}
		floor = activeAndRampFloorVUsersLocked(test)
		curReserved = test.reservedVUsers
	}
	tr.mu.Unlock()
	if recordSnap != nil {
		if err := retryDurableTransition(func() error { return tr.persistPreparedManagedTestRecordSave(recordSnap) }); err != nil {
			fenced := errors.Is(err, errStoredTestTransitionFenced)
			tr.mu.Lock()
			if fenced {
				canSyncCaps = false
			} else {
				unpersistedSaveFailure = true
			}
			if cur := tr.tests[id]; cur != nil && cur == targetTest {
				nonTerminal = !isTerminalTestStatus(cur.Status)
				durationRestored = !durationChanged || cur.Duration == duration
				curReserved = cur.reservedVUsers
				if nonTerminal {
					cur.Groups = preGroups
					cur.GoalConfig = preGoalConfig
					cur.GoalTargets = preGoalTargets
					cur.TotalVUsers = preTotalVUsers
				}
				floor = activeAndRampFloorVUsersLocked(cur)
			} else {
				nonTerminal = false
				durationRestored = false
				floor = 0
				curReserved = 0
			}
			tr.mu.Unlock()
			if !fenced {
				compensationErr = errors.Join(compensationErr, fmt.Errorf("persist restored runtime targets: %w", err))
			}
		} else if revertCommittedWindow {
			tr.mu.Lock()
			if cur := tr.tests[id]; cur == targetTest && !isTerminalTestStatus(cur.Status) {
				cur.CapacityWindowEndAt = cloneTimePtr(oldCommittedWindowEnd)
			}
			tr.mu.Unlock()
			testsWindowExtended = false
		}
	}
	// Release archiveCommitFence before any remote quota-release RPC or cap sync,
	// and release scaleQuotaMu before syncGoalThroughputCaps so slow generator or
	// Primary RPCs never block StopTest or finalization.
	releaseRelArchOnce()
	releaseAdj := mergeRuntimeQuotaAdjustments(quotaAdj, cancelledRampQuota)
	if cancelledRampQuota.applied || !releaseAdj.applied {
		releaseAdj.previousReserved = floor
	}
	if curReserved > floor {
		releaseAdj.applied = true
		releaseAdj.testID = id
		if tr.scaleOutEnabled && tr.runnerExecutionSlot() >= 1 {
			releaseAdj.usedPrimaryRPC = true
		}
		if releaseAdj.workerSlot == 0 || releaseAdj.executionGeneration == 0 {
			synth := tr.newShrinkQuotaAdjustment(id, floor, releaseAdj.usedPrimaryRPC, releaseAdj.executionGeneration)
			if releaseAdj.workerSlot == 0 {
				releaseAdj.workerSlot = synth.workerSlot
			}
			if releaseAdj.executionGeneration == 0 {
				releaseAdj.executionGeneration = synth.executionGeneration
			}
		}
	}
	if releaseAdj.applied {
		// Recompute rollback against live raiseSeq under lockTestScaleQuota so
		// an intervening scale-up does not reject rollback release with conflict.
		releaseAdj.raiseSeq = 0
		updateWin := quotaAdj.applied && windowExtended && nonTerminal && durationRestored && !testsWindowExtended && !unpersistedSaveFailure
		if updateWin {
			releaseAdj.previousWindowEnd = cloneTimePtr(previousWindowEnd)
			tr.mu.Lock()
			if cur := tr.tests[id]; cur == targetTest && !isTerminalTestStatus(cur.Status) {
				cur.reservedWindowEndAt = cloneTimePtr(previousWindowEnd)
			}
			tr.mu.Unlock()
		}
		if err := tr.releaseRuntimeQuotaAdjustmentWithRetry(releaseAdj, floor, updateWin); err != nil {
			compensationErr = errors.Join(compensationErr, fmt.Errorf("release runtime quota reservation: %w", err))
		}
	}
	releaseRelQuotaOnce()
	if canSyncCaps {
		tr.syncGoalThroughputCaps(id)
	}
	if compensationErr != nil {
		return errors.Join(cause, fmt.Errorf("runtime adjustment compensation incomplete: %w", compensationErr))
	}
	return cause
}

// scheduleRuntimeGroupDeadline ends the group once its target duration has
// passed. The deadline belongs to the execution that set it: a controller that
// loses the run and adopts it again sets a new one.
func (tr *TestRunner) scheduleRuntimeGroupDeadline(testID, groupName string, start time.Time, target time.Duration) {
	var owner context.Context
	tr.mu.RLock()
	if test := tr.tests[testID]; test != nil {
		owner = test.executionCtx
	}
	tr.mu.RUnlock()
	go func() {
		for {
			tr.mu.RLock()
			test := tr.tests[testID]
			if test == nil || test.executionCtx != owner || isTerminalTestStatus(test.Status) || test.Status == "STOPPING" {
				tr.mu.RUnlock()
				return
			}
			var group *TestGroup
			for index := range test.Groups {
				if test.Groups[index].Name == groupName {
					copy := test.Groups[index]
					group = &copy
					break
				}
			}
			pause := test.CumulativePause
			fallbackDuration := test.Duration
			activeOrigin := runtimeGroupActiveOrigin(test, start)
			status := test.Status
			if test.PausedAt != nil {
				pause += time.Since(*test.PausedAt)
			}
			tr.mu.RUnlock()
			if group == nil || effectiveGroupDuration(*group, fallbackDuration) != target || group.RuntimeState == "ended" {
				return
			}
			// The engine owns the final scenario deadline and its configured
			// ramp-down. A second controller timer at the same instant races that
			// teardown and can incorrectly restore the group to running.
			after := groupEndAfter(*group, target, fallbackDuration)
			if after >= fallbackDuration {
				return
			}
			remaining := activeOrigin.Add(after + pause).Sub(time.Now())
			if remaining > 0 || status != "RUNNING" {
				delay := min(remaining, time.Second)
				if delay <= 0 {
					delay = time.Second
				}
				timer := time.NewTimer(delay)
				<-timer.C
				continue
			}
			unlockClaimAdj := tr.lockTestRuntimeAdjustmentShared(testID)
			unlockClaimArch := tr.lockArchiveCommitFence(testID)
			unlockClaimQuota := tr.lockTestScaleQuota(testID)
			tr.mu.Lock()
			test = tr.tests[testID]
			if test == nil || test.executionCtx != owner || test.Status != "RUNNING" || test.remoteFinalizing {
				paused := test != nil && test.Status == "PAUSED"
				tr.mu.Unlock()
				unlockClaimQuota()
				unlockClaimArch()
				unlockClaimAdj()
				if paused {
					continue
				}
				return
			}
			currentVUsers := 0
			rampDown := time.Duration(0)
			claimed := false
			claimedIndex := -1
			var claimSnap *managedTestRecordSaveSnapshot
			for index := range test.Groups {
				if test.Groups[index].Name == groupName && effectiveGroupDuration(test.Groups[index], test.Duration) == target && test.Groups[index].RuntimeState != "ended" && test.Groups[index].RuntimeState != "stopping" {
					currentVUsers = groupCurrentVUsers(test.Groups[index])
					rampDown, _ = time.ParseDuration(test.Groups[index].RampDown)
					if isDeviceGroup(test.Groups[index]) {
						// Its size has no steps between all devices and none.
						rampDown = 0
					}
					test.Groups[index].RuntimeState = "stopping"
					claimSnap = tr.prepareManagedTestRecordSaveLocked(test)
					claimedIndex = index
					break
				}
			}
			tr.mu.Unlock()
			if claimSnap != nil {
				if tr.persistPreparedManagedTestRecordSave(claimSnap) == nil {
					claimed = true
				} else {
					tr.mu.Lock()
					if cur := tr.tests[testID]; cur != nil && claimedIndex >= 0 && claimedIndex < len(cur.Groups) && cur.Groups[claimedIndex].Name == groupName && cur.Groups[claimedIndex].RuntimeState == "stopping" {
						cur.Groups[claimedIndex].RuntimeState = "running"
					}
					tr.mu.Unlock()
				}
			}
			unlockClaimQuota()
			unlockClaimArch()
			unlockClaimAdj()
			if !claimed {
				timer := time.NewTimer(time.Second)
				<-timer.C
				continue
			}

			var scaleErr error
			if rampDown > 0 && currentVUsers > 0 {
				unlockLaunchAdj := tr.lockTestRuntimeAdjustmentShared(testID)
				var ramp *vuserScaleRamp
				ramp, scaleErr = tr.startVUserScaleRamp(context.Background(), testID, groupName, 0, rampDown)
				unlockLaunchAdj()
				if scaleErr == nil && ramp != nil {
					scaleErr = <-ramp.done
				}
			} else {
				scaleErr = tr.endRuntimeGroupNow(owner, testID, groupName)
			}

			unlockEndAdj := tr.lockTestRuntimeAdjustmentShared(testID)
			unlockEndArch := tr.lockArchiveCommitFence(testID)
			unlockEndQuota := tr.lockTestScaleQuota(testID)
			tr.mu.Lock()
			test = tr.tests[testID]
			failClosed := false
			var endSnap *managedTestRecordSaveSnapshot
			if test != nil && test.executionCtx == owner && !isTerminalTestStatus(test.Status) && !test.remoteFinalizing {
				for index := range test.Groups {
					if test.Groups[index].Name != groupName || effectiveGroupDuration(test.Groups[index], test.Duration) != target || test.Groups[index].RuntimeState != "stopping" {
						continue
					}
					if scaleErr == nil {
						now := time.Now().UTC()
						test.Groups[index].RuntimeState = "ended"
						test.Groups[index].EndedAt = &now
					} else {
						test.Groups[index].RuntimeState = "running"
						failClosed = test.Status == "RUNNING"
					}
					endSnap = tr.prepareManagedTestRecordSaveLocked(test)
					break
				}
			}
			tr.mu.Unlock()
			if endSnap != nil {
				_ = tr.persistPreparedManagedTestRecordSave(endSnap)
			}
			unlockEndQuota()
			unlockEndArch()
			unlockEndAdj()
			if failClosed {
				tr.requestStopIfRunning(test, "group deadline could not be enforced; stopping scenario fail closed")
			}
			return
		}
	}()
}

// endRuntimeGroupNow scales a group whose deadline passed to 0 at once. A
// ramp of the same engine may still be running, which refuses every scale
// until it is over, and so does a pause until the run has resumed: wait for
// them, as a gradual ramp-down does.
func (tr *TestRunner) endRuntimeGroupNow(ctx context.Context, testID, groupName string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		err := tr.ScaleVUsers(testID, groupName, 0)
		retry := false
		switch {
		case err == nil:
			return nil
		case errors.Is(err, engine.ErrInitialRampInProgress), errors.Is(err, errTestLoadNotReady):
			retry = waitContextDuration(ctx, initialRampScaleRetryInterval)
		case errors.Is(err, errTestPausedWhileScaling), tr.testExecutionStatus(testID) == "PAUSED":
			retry = tr.waitTestRunning(ctx, testID)
		}
		if !retry {
			return err
		}
	}
}

func runtimeGroupActiveOrigin(test *ManagedTest, start time.Time) time.Time {
	if test == nil {
		return start
	}
	preBaseline, _ := testexec.ResourceBaselineWindows(test.ResourceBaseline)
	return start.Add(testexec.StartDelayWindow(test.StartDelay) + preBaseline)
}

// initializeRuntimeGroupsLocked establishes the durable active-clock deadline
// for every group at the RUNNING transition. Legacy groups inherit the scenario
// duration, preserving the behavior of snapshots created before group deadlines.
func initializeRuntimeGroupsLocked(test *ManagedTest, start time.Time) {
	if test == nil {
		return
	}
	for index := range test.Groups {
		group := &test.Groups[index]
		duration := effectiveGroupDuration(*group, test.Duration)
		group.TargetDuration = duration.String()
		if group.RuntimeState != "ended" {
			group.RuntimeState = "running"
			group.EndedAt = nil
		}
	}
	refreshRuntimeGroupEffectiveEndsLocked(test, start)
}

func refreshRuntimeGroupEffectiveEndsLocked(test *ManagedTest, start time.Time) {
	if test == nil || start.IsZero() {
		return
	}
	origin := runtimeGroupActiveOrigin(test, start)
	for index := range test.Groups {
		if test.Groups[index].RuntimeState == "ended" {
			continue
		}
		group := test.Groups[index]
		end := origin.Add(groupEndAfter(group, effectiveGroupDuration(group, test.Duration), test.Duration) + test.CumulativePause).UTC()
		test.Groups[index].EffectiveEndAt = &end
	}
}

func (tr *TestRunner) scheduleRuntimeGroupDeadlines(test *ManagedTest) {
	if test == nil {
		return
	}
	start := calendarTestStart(test)
	if start.IsZero() {
		return
	}
	for _, group := range test.Groups {
		if group.RuntimeState == "ended" || group.RuntimeState == "stopping" {
			continue
		}
		tr.scheduleRuntimeGroupDeadline(test.ID, group.Name, start, effectiveGroupDuration(group, test.Duration))
	}
}

// scheduleAdoptedGroupDeadlines sets the deadlines again that runtime
// adjustments set under the controller this one adopted the run from. One
// that passed in between ends its group at once.
func (tr *TestRunner) scheduleAdoptedGroupDeadlines(test *ManagedTest) {
	start := calendarTestStart(test)
	for _, group := range test.Groups {
		if group.earlyEnd > 0 && group.RuntimeState != "ended" {
			tr.scheduleRuntimeGroupDeadline(test.ID, group.Name, start, group.earlyEnd)
		}
	}
}
