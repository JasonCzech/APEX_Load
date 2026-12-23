package api

import (
	"fmt"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// Group roles. Load groups generate protocol traffic and participate in
// goal-based scaling; observer groups are small experience canaries — real
// browsers reporting Web Vitals, or real devices driven through Appium — that
// are pinned during scaling.
const (
	GroupRoleLoad     = "load"
	GroupRoleObserver = "observer"
)

const (
	// loadDefaultVUsers is the VUser count of a load group nobody gave one.
	loadDefaultVUsers = 10
	// observerDefaultVUsers matches the recommended diagnostic canary density
	// per generator (see BrowserBenchmarkDensityEnvelope).
	observerDefaultVUsers = 2
	// observerMaxVUsers caps an observer group at the diagnostic envelope —
	// beyond this it is a browser load group and must carry the load role
	// (and its benchmark-evidence obligations).
	observerMaxVUsers = 5
	// observerMaxDeviceVUsers caps an Appium observer group, whose VUsers
	// each drive a device elsewhere and cost the generator little: as many
	// as a device list may name.
	observerMaxDeviceVUsers = deviceprovider.MaxDevices
)

// observerVUserCap is the most VUsers an observer group of the protocol may
// have.
func observerVUserCap(protocol string) int {
	if isAppiumProtocol(protocol) {
		return observerMaxDeviceVUsers
	}
	return observerMaxVUsers
}

// observerProtocol reports whether a script of this protocol can be an
// observer: a real browser, or a real device driven through Appium. Either
// measures what a person sees while the load groups make the load.
func observerProtocol(protocol string) bool {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "browser", "appium":
		return true
	default:
		return false
	}
}

func normalizeGroupRole(role string, protocol string, index int) (string, error) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "", GroupRoleLoad:
		return GroupRoleLoad, nil
	case GroupRoleObserver, "canary":
		if !observerProtocol(protocol) {
			return "", fmt.Errorf("group[%d]: observer groups require a browser or appium script (got %s); experience canaries observe through a real browser or device", index, protocol)
		}
		return GroupRoleObserver, nil
	default:
		return "", fmt.Errorf("group[%d]: role must be load or observer", index)
	}
}

func cloneGoalConfig(config *GoalConfig) *GoalConfig {
	if config == nil {
		return nil
	}
	clone := *config
	clone.MetricSLAs = analysis.CloneMetricSLAConfig(config.MetricSLAs)
	clone.MonitorRules = append(config.MonitorRules[:0:0], config.MonitorRules...)
	for i := range clone.MonitorRules {
		if config.MonitorRules[i].EndOffsetSeconds != nil {
			v := *config.MonitorRules[i].EndOffsetSeconds
			clone.MonitorRules[i].EndOffsetSeconds = &v
		}
		if config.MonitorRules[i].Dimensions != nil {
			clone.MonitorRules[i].Dimensions = make(map[string]string)
			for k, v := range config.MonitorRules[i].Dimensions {
				clone.MonitorRules[i].Dimensions[k] = v
			}
		}
		if config.MonitorRules[i].EntityIDs != nil {
			clone.MonitorRules[i].EntityIDs = make(map[string]string)
			for k, v := range config.MonitorRules[i].EntityIDs {
				clone.MonitorRules[i].EntityIDs[k] = v
			}
		}
	}
	clone.TransactionRules = append([]TransactionSLARule(nil), config.TransactionRules...)
	if config.EarlyStop != nil {
		value := *config.EarlyStop
		clone.EarlyStop = &value
	}
	clone.Calibration = cloneGoalCalibrationConfig(config.Calibration)
	if config.WorkloadShapeConfig != nil {
		shape := *config.WorkloadShapeConfig
		clone.WorkloadShapeConfig = &shape
		if config.WorkloadShapeConfig.SteppedRamp != nil {
			stepped := *config.WorkloadShapeConfig.SteppedRamp
			shape.SteppedRamp = &stepped
			if stepped.Scenario != nil {
				definition := *stepped.Scenario
				stepped.Scenario = &definition
			}
			if stepped.Groups != nil {
				stepped.Groups = make(map[string]SteppedRampDefinition, len(stepped.Groups))
				for name, definition := range config.WorkloadShapeConfig.SteppedRamp.Groups {
					stepped.Groups[name] = definition
				}
			}
		}
		if config.WorkloadShapeConfig.ClosedVUser != nil {
			closed := *config.WorkloadShapeConfig.ClosedVUser
			shape.ClosedVUser = &closed
			if closed.Scenario != nil {
				definition := *closed.Scenario
				closed.Scenario = &definition
			}
			if closed.Groups != nil {
				closed.Groups = make(map[string]ClosedVUserDefinition, len(closed.Groups))
				for name, definition := range config.WorkloadShapeConfig.ClosedVUser.Groups {
					closed.Groups[name] = definition
				}
			}
		}
		if config.WorkloadShapeConfig.GoalDriven != nil {
			goalDriven := *config.WorkloadShapeConfig.GoalDriven
			shape.GoalDriven = &goalDriven
			if goalDriven.Groups != nil {
				goalDriven.Groups = make(map[string]GoalDrivenGroupDefinition, len(goalDriven.Groups))
				for name, definition := range config.WorkloadShapeConfig.GoalDriven.Groups {
					copyDefinition := definition
					if definition.ART != nil {
						art := *definition.ART
						copyDefinition.ART = &art
					}
					goalDriven.Groups[name] = copyDefinition
				}
			}
		}
		if config.WorkloadShapeConfig.CapacitySweep != nil {
			sweep := *config.WorkloadShapeConfig.CapacitySweep
			sweep.Levels = append([]float64(nil), sweep.Levels...)
			if sweep.SLOTTFTMs != nil {
				v := *sweep.SLOTTFTMs
				sweep.SLOTTFTMs = &v
			}
			if sweep.SLOTPOTMs != nil {
				v := *sweep.SLOTPOTMs
				sweep.SLOTPOTMs = &v
			}
			if sweep.SLOE2EMs != nil {
				v := *sweep.SLOE2EMs
				sweep.SLOE2EMs = &v
			}
			if sweep.MinGoodputPct != nil {
				v := *sweep.MinGoodputPct
				sweep.MinGoodputPct = &v
			}
			shape.CapacitySweep = &sweep
		}
	}
	if config.TargetAverageTPS != nil {
		value := *config.TargetAverageTPS
		clone.TargetAverageTPS = &value
	}
	if config.P95LatencyMs != nil {
		value := *config.P95LatencyMs
		clone.P95LatencyMs = &value
	}
	if config.TransactionResponseTimeSLAMs != nil {
		value := *config.TransactionResponseTimeSLAMs
		clone.TransactionResponseTimeSLAMs = &value
	}
	if config.MaxErrorPct != nil {
		value := *config.MaxErrorPct
		clone.MaxErrorPct = &value
	}
	if config.MaxAvgServerProcessingMs != nil {
		value := *config.MaxAvgServerProcessingMs
		clone.MaxAvgServerProcessingMs = &value
	}
	if config.MaxAvgTransferMs != nil {
		value := *config.MaxAvgTransferMs
		clone.MaxAvgTransferMs = &value
	}
	if config.MaxErrorCount != nil {
		value := *config.MaxErrorCount
		clone.MaxErrorCount = &value
	}
	if config.MinVUsers != nil {
		value := *config.MinVUsers
		clone.MinVUsers = &value
	}
	if config.MaxVUsers != nil {
		value := *config.MaxVUsers
		clone.MaxVUsers = &value
	}
	if config.MaxLCPMs != nil {
		value := *config.MaxLCPMs
		clone.MaxLCPMs = &value
	}
	if config.MaxINPMs != nil {
		value := *config.MaxINPMs
		clone.MaxINPMs = &value
	}
	if config.MaxCLS != nil {
		value := *config.MaxCLS
		clone.MaxCLS = &value
	}
	if config.MaxThrottledRequests != nil {
		value := *config.MaxThrottledRequests
		clone.MaxThrottledRequests = &value
	}
	if config.MaxEndToEndLatencyMs != nil {
		value := *config.MaxEndToEndLatencyMs
		clone.MaxEndToEndLatencyMs = &value
	}
	if config.MaxPartitionSkewPct != nil {
		value := *config.MaxPartitionSkewPct
		clone.MaxPartitionSkewPct = &value
	}
	if config.MaxRedeliveryRatePct != nil {
		value := *config.MaxRedeliveryRatePct
		clone.MaxRedeliveryRatePct = &value
	}
	if config.MaxDeadLetterRatePct != nil {
		value := *config.MaxDeadLetterRatePct
		clone.MaxDeadLetterRatePct = &value
	}
	if config.MaxLLMP95TTFTMs != nil {
		value := *config.MaxLLMP95TTFTMs
		clone.MaxLLMP95TTFTMs = &value
	}
	if config.MaxLLMP95TPOTMs != nil {
		value := *config.MaxLLMP95TPOTMs
		clone.MaxLLMP95TPOTMs = &value
	}
	if config.MinLLMOutputTokensPerSec != nil {
		value := *config.MinLLMOutputTokensPerSec
		clone.MinLLMOutputTokensPerSec = &value
	}
	if config.MinLLMGoodputPct != nil {
		value := *config.MinLLMGoodputPct
		clone.MinLLMGoodputPct = &value
	}
	if config.MaxLLMThrottleRatePct != nil {
		value := *config.MaxLLMThrottleRatePct
		clone.MaxLLMThrottleRatePct = &value
	}
	if config.LLMSLOTTFTTargetMs != nil {
		value := *config.LLMSLOTTFTTargetMs
		clone.LLMSLOTTFTTargetMs = &value
	}
	if config.LLMSLOTPOTTargetMs != nil {
		value := *config.LLMSLOTPOTTargetMs
		clone.LLMSLOTPOTTargetMs = &value
	}
	if config.LLMSLOE2ETargetMs != nil {
		value := *config.LLMSLOE2ETargetMs
		clone.LLMSLOE2ETargetMs = &value
	}
	return &clone
}

func normalizeScenarioMode(mode string) string {
	if mode == "goal_oriented" {
		return mode
	}
	return "vuser_driven"
}

func hasGoalConfig(config *GoalConfig) bool {
	if config == nil {
		return false
	}
	return len(config.MonitorRules) > 0 || config.TargetAverageTPS != nil ||
		config.P95LatencyMs != nil ||
		config.TransactionResponseTimeSLAMs != nil ||
		config.MaxErrorPct != nil ||
		config.MaxAvgServerProcessingMs != nil ||
		config.MaxAvgTransferMs != nil ||
		config.MaxErrorCount != nil ||
		config.MinVUsers != nil ||
		config.MaxVUsers != nil ||
		config.MaxLCPMs != nil ||
		config.MaxINPMs != nil ||
		config.MaxCLS != nil ||
		config.MaxThrottledRequests != nil ||
		config.MaxEndToEndLatencyMs != nil ||
		config.MaxPartitionSkewPct != nil ||
		config.MaxRedeliveryRatePct != nil ||
		config.MaxDeadLetterRatePct != nil ||
		config.MaxLLMP95TTFTMs != nil ||
		config.MaxLLMP95TPOTMs != nil ||
		config.MinLLMOutputTokensPerSec != nil ||
		config.MinLLMGoodputPct != nil ||
		config.MaxLLMThrottleRatePct != nil ||
		len(config.TransactionRules) > 0 ||
		// A metric SLA the scenario adds is a goal; overrides of system
		// defaults alone are not (a scenario that only turns a default off
		// has configured nothing). Metric SLAs never drive load or act live:
		// hasLiveGoalConfig and hasReportAcceptanceCriteria clear the field.
		config.MetricSLAs.HasEnabledAdditional() ||
		config.StopOnSLABreach ||
		config.StopOnMaxErrors
}

// goalConfigHasExecutionControls reports whether a goal config carries
// anything besides its metric SLA layer. Metric SLAs only judge a finished
// run, so a config holding nothing else must not count as goal-driven
// execution (fixed-workload checks such as iteration termination and
// distributed rendezvous keep accepting it).
func goalConfigHasExecutionControls(config *GoalConfig) bool {
	if config == nil {
		return false
	}
	if config.MetricSLAs == nil {
		return true
	}
	rest := *config
	rest.MetricSLAs = nil
	return !reflect.ValueOf(rest).IsZero()
}

func hasLiveGoalConfig(config *GoalConfig) bool {
	if config == nil {
		return false
	}
	live := *config
	live.MonitorRules = nil
	live.MetricSLAs = nil // judged at run end only, never live
	return hasGoalConfig(&live)
}

func evaluateGoalController(now time.Time, currentTotalVUsers int, live *LiveMetrics, config *GoalConfig, state *goalControllerState) goalControllerUpdate {
	errorCount := live.TotalErrors
	if state != nil && state.errorWindowsTracked {
		errorCount = state.cumulativeErrors
	}
	status := &GoalStatus{
		Mode:                 "goal_oriented",
		CurrentTPS:           live.TPS,
		CurrentTotalVUsers:   currentTotalVUsers,
		TargetAverageTPS:     config.TargetAverageTPS,
		MaxErrorCount:        config.MaxErrorCount,
		MinVUsers:            config.MinVUsers,
		MaxVUsers:            config.MaxVUsers,
		SuggestedTotalVUsers: currentTotalVUsers,
	}
	if state != nil {
		status.LastScaleAt = state.lastScaleAt
		status.LastScaleDirection = state.lastScaleDirection
		status.LastScaleReason = state.lastScaleReason
		status.LiveTableNote = state.liveTableNote
	}

	hasLLMSamples := live.LLM != nil && live.LLM.Summary != nil && live.LLM.Summary.Requests > 0
	hasLLMStreamSamples := hasLLMSamples && live.LLM.Summary.StreamedRequests > 0

	breaches := goalBreachSet{
		latency: config.P95LatencyMs != nil && live.P95Ms > *config.P95LatencyMs,
		errors:  config.MaxErrorPct != nil && live.ErrorPct > *config.MaxErrorPct,
		serverProcessing: hasServerTelemetryBreach(live, config.MaxAvgServerProcessingMs, func(summary *ServerTelemetrySummary) float64 {
			return summary.AvgServerProcessingMs
		}),
		transfer: hasServerTelemetryBreach(live, config.MaxAvgTransferMs, func(summary *ServerTelemetrySummary) float64 {
			return summary.AvgTransferMs
		}),
		errorCount: config.MaxErrorCount != nil && errorCount > int64(*config.MaxErrorCount),
		lcp:        hasBrowserVitalsBreach(live, config.MaxLCPMs, func(browser *BrowserLiveMetrics) float64 { return browser.AvgLCPMs }),
		inp:        hasBrowserVitalsBreach(live, config.MaxINPMs, func(browser *BrowserLiveMetrics) float64 { return browser.AvgINPMs }),
		cls:        hasBrowserVitalsBreach(live, config.MaxCLS, func(browser *BrowserLiveMetrics) float64 { return browser.AvgCLSScore }),
		throttledRequests: config.MaxThrottledRequests != nil &&
			totalServerTelemetryThrottles(live) > int64(*config.MaxThrottledRequests),
		endToEndLatency: hasServerTelemetryBreach(live, config.MaxEndToEndLatencyMs, func(summary *ServerTelemetrySummary) float64 {
			return summary.AvgEndToEndLatencyMs
		}),
		partitionSkew: hasMessagingPartitionSkewBreach(live, config.MaxPartitionSkewPct),
		redeliveryRate: hasServerTelemetryBreach(live, config.MaxRedeliveryRatePct, func(summary *ServerTelemetrySummary) float64 {
			return summary.RedeliveryRatePct
		}),
		deadLetterRate: hasServerTelemetryBreach(live, config.MaxDeadLetterRatePct, func(summary *ServerTelemetrySummary) float64 {
			return summary.DeadLetterRatePct
		}),
		llmP95TTFT:            config.MaxLLMP95TTFTMs != nil && hasLLMStreamSamples && live.LLM.Summary.P95TTFTMs > *config.MaxLLMP95TTFTMs,
		llmP95TPOT:            config.MaxLLMP95TPOTMs != nil && hasLLMStreamSamples && live.LLM.Summary.P95TPOTMs > *config.MaxLLMP95TPOTMs,
		llmOutputTokensPerSec: config.MinLLMOutputTokensPerSec != nil && hasLLMSamples && live.LLM.OutputTokensPerSec < *config.MinLLMOutputTokensPerSec,
		llmGoodput:            config.MinLLMGoodputPct != nil && hasLLMSamples && live.LLM.GoodputPct < *config.MinLLMGoodputPct,
		llmThrottleRate:       config.MaxLLMThrottleRatePct != nil && hasLLMSamples && live.LLM.ThrottleRatePct > *config.MaxLLMThrottleRatePct,
	}
	status.LatencyBreached = breaches.latency
	status.ErrorBreached = breaches.errors
	status.ServerProcessingBreached = breaches.serverProcessing
	status.TransferBreached = breaches.transfer
	status.ErrorCountBreached = breaches.errorCount
	status.LCPBreached = breaches.lcp
	status.INPBreached = breaches.inp
	status.CLSBreached = breaches.cls
	status.ThrottledRequestsBreached = breaches.throttledRequests
	status.EndToEndLatencyBreached = breaches.endToEndLatency
	status.PartitionSkewBreached = breaches.partitionSkew
	status.RedeliveryRateBreached = breaches.redeliveryRate
	status.DeadLetterRateBreached = breaches.deadLetterRate
	status.LLMP95TTFTBreached = breaches.llmP95TTFT
	status.LLMP95TPOTBreached = breaches.llmP95TPOT
	status.LLMOutputTokensPerSecBreached = breaches.llmOutputTokensPerSec
	status.LLMGoodputBreached = breaches.llmGoodput
	status.LLMThrottleRateBreached = breaches.llmThrottleRate
	status.BreachActive = breaches.latency || breaches.errors || breaches.serverProcessing || breaches.transfer ||
		breaches.lcp || breaches.inp || breaches.cls ||
		breaches.throttledRequests || breaches.endToEndLatency || breaches.partitionSkew ||
		breaches.redeliveryRate || breaches.deadLetterRate ||
		breaches.llmP95TTFT || breaches.llmP95TPOT || breaches.llmOutputTokensPerSec ||
		breaches.llmGoodput || breaches.llmThrottleRate

	// A window of which no attempt was timed says nothing about the response
	// time: it starts no latency breach and ends none. It stops no run either.
	breachedNow := status.BreachActive
	if state != nil {
		held := state.breachStartedAt != nil && state.latencyBreach && live.noResponseTime()
		state.latencyBreach = breaches.latency || held
		if held {
			status.LatencyBreached, status.BreachActive = true, true
			if !breachedNow {
				state.latencyHeldAt = &now
			}
		}
	}

	if status.BreachActive {
		if state != nil && state.breachStartedAt == nil {
			started := now
			state.breachStartedAt = &started
		}
		if state != nil && state.breachStartedAt != nil {
			status.BreachDurationSec = int(now.Sub(*state.breachStartedAt).Seconds())
		}
	} else if state != nil {
		state.breachStartedAt, state.latencyHeldAt = nil, nil
	}

	if config.StopOnMaxErrors && breaches.errorCount {
		status.StopTriggered = true
		status.StopReason = goalStopReason(breaches)
		return goalControllerUpdate{
			Status:     status,
			ShouldStop: true,
			StopReason: status.StopReason,
		}
	}

	if config.StopOnSLABreach && breachedNow {
		window := goalBreachWindow(config)
		breachedFor := status.BreachDurationSec
		if !breaches.latency && state != nil && state.latencyHeldAt != nil {
			// The held time is the P95 goal's, not another goal's.
			breachedFor = int(now.Sub(*state.latencyHeldAt).Seconds())
		}
		if time.Duration(breachedFor)*time.Second >= window {
			status.StopTriggered = true
			status.StopReason = goalStopReason(breaches)
			return goalControllerUpdate{
				Status:     status,
				ShouldStop: true,
				StopReason: status.StopReason,
			}
		}
	}

	if config.TargetAverageTPS != nil && shouldEvaluateScale(now, state) {
		minTPS := *config.TargetAverageTPS * 0.95
		maxTPS := *config.TargetAverageTPS * 1.05
		desiredTotal := currentTotalVUsers
		scaleDirection := ""
		scaleReason := ""

		if live.TPS < minTPS {
			deltaRatio := (*config.TargetAverageTPS - live.TPS) / math.Max(*config.TargetAverageTPS, 1)
			step := goalScaleStep(currentTotalVUsers, deltaRatio)
			desiredTotal = currentTotalVUsers + step
			scaleDirection = "up"
			scaleReason = "below_target_tps"
		} else if live.TPS > maxTPS {
			deltaRatio := (live.TPS - *config.TargetAverageTPS) / math.Max(live.TPS, 1)
			step := goalScaleStep(currentTotalVUsers, deltaRatio)
			desiredTotal = currentTotalVUsers - step
			scaleDirection = "down"
			scaleReason = "above_target_tps"
		}

		desiredTotal = clampGoalVUsers(desiredTotal, config)
		status.SuggestedTotalVUsers = desiredTotal
		if state != nil && scaleDirection != "up" {
			// No shortfall to explain: a live-table note no longer applies.
			state.liveTableNote, state.liveTableHolding = "", false
			status.LiveTableNote = ""
		} else if state != nil && state.liveTableHolding {
			// Scale-up stays held while the table is empty; the check that holds
			// it runs before VUsers are added, and suggests none meanwhile.
			status.SuggestedTotalVUsers = currentTotalVUsers
		}
		if desiredTotal != currentTotalVUsers {
			return goalControllerUpdate{
				Status:         status,
				ShouldScale:    true,
				TargetTotal:    desiredTotal,
				ScaleDirection: scaleDirection,
				ScaleReason:    scaleReason,
			}
		}
	}

	return goalControllerUpdate{Status: status}
}

// recordGoalErrorWindow accumulates each metrics window once. Local engine
// snapshots and per-generator distributed batches report window counts, not
// run totals; comparing a single window to max_error_count lets sustained errors
// evade the stop condition. The source/timestamp key also prevents terminal or
// repeated distributed batches from double-counting a prior target's window.
func recordGoalErrorWindow(state *goalControllerState, source string, timestamp time.Time, errors int64) {
	if state == nil || errors < 0 || timestamp.IsZero() {
		return
	}
	if state.lastErrorWindowBySource == nil {
		state.lastErrorWindowBySource = make(map[string]time.Time)
	}
	if prior := state.lastErrorWindowBySource[source]; !prior.IsZero() && !timestamp.After(prior) {
		return
	}
	state.lastErrorWindowBySource[source] = timestamp
	state.cumulativeErrors += errors
	state.errorWindowsTracked = true
}

func currentGoalTargetStatuses(test *ManagedTest, now time.Time) map[string]GoalTargetStatus {
	if test == nil || len(test.Groups) == 0 {
		return nil
	}

	stagedTargets := stagedGoalTargetsByGroup(test.Groups)
	liveTargets := liveGoalTargetsByGroup(test.LiveMetrics)
	defaultTargets := defaultGoalTargetsByGroup(test)

	managedByProfile := map[string]struct{}(nil)
	if test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps" {
		managedByProfile = make(map[string]struct{}, len(test.TrafficProfile.Mappings))
		for _, mapping := range test.TrafficProfile.Mappings {
			managedByProfile[normalizeEffectiveGroupName(mapping.GroupName)] = struct{}{}
		}
	}
	targets := make(map[string]GoalTargetStatus, len(test.Groups))
	for _, group := range test.Groups {
		name := group.Name
		if group.RuntimeState == "ended" {
			continue
		}
		if managedByProfile != nil {
			if _, managed := managedByProfile[normalizeEffectiveGroupName(name)]; !managed {
				continue
			}
		}
		target := 0.0
		updatedAt := now
		profileTargetSet := false
		if existing, ok := test.GoalTargets[name]; ok && (existing.TargetTPS > 0 || managedByProfile != nil) {
			target = existing.TargetTPS
			profileTargetSet = managedByProfile != nil
			if !existing.UpdatedAt.IsZero() {
				updatedAt = existing.UpdatedAt
			}
		} else if managedByProfile != nil {
			profileTargetSet = true
		} else if stagedTargets[name] > 0 {
			target = stagedTargets[name]
		} else if liveTargets[name] > 0 {
			target = liveTargets[name]
		} else if defaultTargets[name] > 0 {
			target = defaultTargets[name]
		}
		if target <= 0 && !profileTargetSet {
			continue
		}
		targets[name] = GoalTargetStatus{
			Group:     name,
			TargetTPS: target,
			UpdatedAt: updatedAt,
		}
	}
	if len(targets) == 0 {
		return nil
	}
	return targets
}

// effectiveGoalTargetStatuses overlays un-applied TPS traffic-profile groups
// with their first profile point (matching goalThroughputCapsLocked and
// applyTrafficProfileInitialTargets), so seed VUsers on a group whose schedule
// has not yet applied point 0 are neither scaled down to zero by aggregate
// fallback nor misclassified as zero-target donors, while explicitly suspended
// groups (present in test.GoalTargets with TargetTPS == 0) remain at zero.
func effectiveGoalTargetStatuses(test *ManagedTest, now time.Time) map[string]GoalTargetStatus {
	statuses := currentGoalTargetStatuses(test, now)
	if test == nil || len(statuses) == 0 {
		return statuses
	}
	firstPoints := trafficProfileFirstPointTargets(test.TrafficProfile)
	if len(firstPoints) == 0 {
		return statuses
	}
	for name, status := range statuses {
		if _, applied := test.GoalTargets[name]; !applied {
			if first, profiled := firstPoints[normalizeEffectiveGroupName(name)]; profiled {
				if first < 0 {
					first = 0
				}
				status.TargetTPS = first
				statuses[name] = status
			}
		}
	}
	return statuses
}

func stagedGoalTargetsByGroup(groups []TestGroup) map[string]float64 {
	targets := make(map[string]float64, len(groups))
	for _, group := range groups {
		for _, stage := range group.Stages {
			if stage.TargetTPS != nil && *stage.TargetTPS > targets[group.Name] {
				targets[group.Name] = *stage.TargetTPS
			}
		}
	}
	return targets
}

func liveGoalTargetsByGroup(live *LiveMetrics) map[string]float64 {
	if live == nil || len(live.GroupMetrics) == 0 {
		return nil
	}
	targets := make(map[string]float64, len(live.GroupMetrics))
	for name, metrics := range live.GroupMetrics {
		if metrics != nil && metrics.TargetTPS > 0 {
			targets[name] = metrics.TargetTPS
		}
	}
	return targets
}

func defaultGoalTargetsByGroup(test *ManagedTest) map[string]float64 {
	if test == nil || len(test.Groups) == 0 || test.GoalConfig == nil || test.GoalConfig.TargetAverageTPS == nil || *test.GoalConfig.TargetAverageTPS <= 0 {
		return nil
	}
	if shape := test.GoalConfig.WorkloadShapeConfig; shape != nil && shape.GoalDriven != nil && len(shape.GoalDriven.Groups) > 0 {
		targets := make(map[string]float64, len(test.Groups))
		for index, group := range test.Groups {
			if group.RuntimeState == "ended" {
				continue
			}
			definition, ok := shape.GoalDriven.Groups[fmt.Sprintf("group_%d", index)]
			if !ok || definition.TargetTPS <= 0 || math.IsNaN(definition.TargetTPS) || math.IsInf(definition.TargetTPS, 0) {
				return nil
			}
			targets[group.Name] = definition.TargetTPS
		}
		if len(targets) == 0 {
			return nil
		}
		return targets
	}

	aggregate := *test.GoalConfig.TargetAverageTPS
	targets := make(map[string]float64, len(test.Groups))

	// Observer canaries are pinned while load groups scale (splitObserverGroups),
	// so the goal is shared among the load groups alone.
	loadGroups := make([]TestGroup, 0, len(test.Groups))
	for _, group := range test.Groups {
		if group.Role != GroupRoleObserver && group.RuntimeState != "ended" {
			loadGroups = append(loadGroups, group)
		}
	}
	if len(loadGroups) == 0 {
		return nil
	}
	totalVUsers := 0
	for _, group := range loadGroups {
		totalVUsers += group.VUsers
	}
	if totalVUsers <= 0 {
		share := aggregate / float64(len(loadGroups))
		for _, group := range loadGroups {
			targets[group.Name] = share
		}
		return targets
	}

	for _, group := range loadGroups {
		targets[group.Name] = aggregate * float64(group.VUsers) / float64(totalVUsers)
	}
	return targets
}

func sumGoalTargetTPS(targets map[string]GoalTargetStatus) float64 {
	total := 0.0
	for _, target := range targets {
		if target.TargetTPS > 0 {
			total += target.TargetTPS
		}
	}
	return total
}

func evaluateGoalControllerForTest(test *ManagedTest, now time.Time, currentTotalVUsers int, live *LiveMetrics) goalControllerUpdate {
	if test == nil {
		return goalControllerUpdate{}
	}
	controllerLive := live
	if managedTPS, profileOwned := trafficProfileManagedTPS(test, live); profileOwned {
		managedLive := *live
		managedLive.TPS = managedTPS
		controllerLive = &managedLive
	}
	evalConfig := test.GoalConfig
	if evalConfig != nil && test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps" {
		effectiveTotal := sumGoalTargetTPS(effectiveGoalTargetStatuses(test, now))
		if evalConfig.TargetAverageTPS == nil || math.Abs(*evalConfig.TargetAverageTPS-effectiveTotal) > 1e-9 {
			cfgCopy := *evalConfig
			cfgCopy.TargetAverageTPS = &effectiveTotal
			evalConfig = &cfgCopy
		}
	}
	if live != nil && live.GoalGapPct != nil && evalConfig != nil && evalConfig.TargetAverageTPS != nil {
		// Scale on the goal window, as the run is judged: with each group capped
		// at its target, a single noisy sample above it is not an overshoot to
		// shed VUsers for, nor one below it a shortfall to add them for. The
		// window's delivery against its own targets is carried onto the goal the
		// controller compares with, so a target change is not mistaken for a gap.
		windowLive := *controllerLive
		windowLive.TPS = *evalConfig.TargetAverageTPS * (1 - *live.GoalGapPct/100)
		controllerLive = &windowLive
	}
	update := evaluateGoalController(now, currentTotalVUsers, controllerLive, evalConfig, test.goalControl)
	if update.ShouldScale && update.ScaleDirection == "down" && test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps" {
		// A TPS profile's VUsers are released by its schedule, a hold after
		// its target falls (runTrafficProfileVUserRelease). The cap holds
		// the rate meanwhile; a window that reads over target is the
		// iterations a higher step started still completing, and shedding
		// VUsers for it left the next rise short.
		update.ShouldScale = false
		update.TargetTotal = currentTotalVUsers
		update.ScaleDirection, update.ScaleReason = "", ""
		if update.Status != nil {
			update.Status.SuggestedTotalVUsers = currentTotalVUsers
		}
	}
	if !update.ShouldStop && live != nil {
		var minVUsers *int
		if test.GoalConfig != nil {
			minVUsers = test.GoalConfig.MinVUsers
		}
		applyGoalGroupScalePlan(&update, planGoalGroupScaleUp(test, now, live), currentTotalVUsers, minVUsers)
	}
	if update.ShouldScale {
		plannedBefore := make(map[string]int, len(test.Groups))
		for _, group := range test.Groups {
			plannedBefore[group.Name] = groupCurrentVUsers(group)
		}
		update.PlannedGroupBefore = plannedBefore
		statuses := effectiveGoalTargetStatuses(test, now)
		if len(statuses) > 0 {
			plannedTargets := make(map[string]float64, len(statuses))
			for name, status := range statuses {
				plannedTargets[name] = status.TargetTPS
			}
			update.PlannedGroupTargets = plannedTargets
		}
	}
	if test.TrafficProfile == nil || test.TrafficProfile.RuntimeTarget != "tps" {
		return update
	}
	// A profile-owned aggregate target of zero is a deliberate suspension.
	// The boundary scheduler has already moved every zero-target group to zero;
	// do not let the ordinary minimum-VUser clamp immediately wake it again.
	if sumGoalTargetTPS(effectiveGoalTargetStatuses(test, now)) == 0 {
		update.ShouldScale = false
		update.TargetTotal = currentTotalVUsers
		update.GroupTargets = nil
		if update.Status != nil {
			update.Status.SuggestedTotalVUsers = currentTotalVUsers
		}
	}
	return update
}

func trafficProfileManagedTPS(test *ManagedTest, live *LiveMetrics) (float64, bool) {
	if test == nil || live == nil || test.TrafficProfile == nil || test.TrafficProfile.RuntimeTarget != "tps" {
		return 0, false
	}
	managed := make(map[string]struct{}, len(test.TrafficProfile.Mappings))
	for _, mapping := range test.TrafficProfile.Mappings {
		managed[normalizeEffectiveGroupName(mapping.GroupName)] = struct{}{}
	}
	total := 0.0
	for name, metrics := range live.GroupMetrics {
		if metrics == nil {
			continue
		}
		if _, ok := managed[normalizeEffectiveGroupName(name)]; ok {
			total += metrics.TPS
		}
	}
	return total, true
}

func liveGroupVUsers(test *ManagedTest, live *LiveMetrics) map[string]int {
	groupVUsers := make(map[string]int)
	endedGroups := make(map[string]bool)
	if test != nil {
		for _, group := range test.Groups {
			if group.RuntimeState == "ended" {
				endedGroups[group.Name] = true
				groupVUsers[group.Name] = 0
				continue
			}
			groupVUsers[group.Name] = group.VUsers
		}
	}
	if live != nil {
		for groupName, metrics := range live.GroupMetrics {
			if metrics != nil && !endedGroups[groupName] {
				groupVUsers[groupName] = metrics.VUsers
			}
		}
	}
	return groupVUsers
}

func applyRuntimeGoalTargetsToLiveMetrics(test *ManagedTest, live *LiveMetrics) {
	if test == nil || live == nil || test.ScenarioMode != "goal_oriented" {
		return
	}
	targets := effectiveGoalTargetStatuses(test, live.Timestamp)
	totalTargetTPS := sumGoalTargetTPS(targets)
	profileOwned := test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps"
	if totalTargetTPS <= 0 && !profileOwned {
		return
	}

	achievedTPS := live.TPS
	if managedTPS, ok := trafficProfileManagedTPS(test, live); ok {
		achievedTPS = managedTPS
	}
	live.TargetTPS = totalTargetTPS
	live.ThroughputGapPct, live.ThroughputTargetMissed = throughputGap(achievedTPS, totalTargetTPS)
	if attempted, known := attemptedTPSOf(live.TPS, live.TotalTx, live.TotalErrors, live.SampleWindowSeconds); known && live.TotalErrors > 0 {
		live.AttemptedTPS = attempted
	}
	if live.GroupMetrics == nil {
		live.GroupMetrics = make(map[string]*GroupLiveMetrics)
	}
	window := goalWindowMeans(test.goalControl, goalThroughputSampleOf(test, live, targets))
	live.GoalWindowTPS = window.run
	live.GoalWindowTargetTPS = window.runTarget
	live.GoalGapPct = signedGoalGapPct(window.run, window.runTarget)
	for _, group := range test.Groups {
		target, ok := targets[group.Name]
		if !ok || (target.TargetTPS <= 0 && !profileOwned) {
			continue
		}
		metrics := live.GroupMetrics[group.Name]
		if metrics == nil {
			metrics = &GroupLiveMetrics{Name: group.Name, VUsers: group.VUsers}
			if len(test.Groups) == 1 && (live.ActiveVUsers > 0 || test.Status == "RUNNING") {
				// The run's own active count: while VUsers start, the
				// configured count would read as VUsers not delivering.
				metrics.VUsers = int(live.ActiveVUsers)
			}
			// Standing in for a group the sample did not report: shown with
			// its target, never measured as a group delivering nothing.
			metrics.goalPlaceholder = len(test.Groups) != 1
			if len(test.Groups) == 1 {
				metrics.Transactions = live.TotalTx
				metrics.Errors = live.TotalErrors
				metrics.TPS = live.TPS
				metrics.AvgResponseMs = live.AvgResponseMs
				metrics.P50Ms = live.P50Ms
				metrics.P90Ms = live.P90Ms
				metrics.P95Ms = live.P95Ms
				metrics.P99Ms = live.P99Ms
				metrics.NotTimed, metrics.NotTimedErrors = live.NotTimed, live.NotTimedErrors
				metrics.PercentileQuality = notTimedQuality("", live.TotalTx+live.TotalErrors, live.NotTimed)
			}
			live.GroupMetrics[group.Name] = metrics
		}
		metrics.TargetTPS = target.TargetTPS
		metrics.ThroughputGapPct, metrics.ThroughputTargetMissed = throughputGap(metrics.TPS, target.TargetTPS)
		if attempted, known := attemptedTPSOf(metrics.TPS, metrics.Transactions, metrics.Errors, live.SampleWindowSeconds); known && metrics.Errors > 0 {
			metrics.AttemptedTPS = attempted
		}
		metrics.GoalWindowTPS = window.groups[group.Name]
		metrics.GoalWindowTargetTPS = window.groupTargets[group.Name]
		metrics.GoalGapPct = signedGoalGapPct(window.groups[group.Name], window.groupTargets[group.Name])
	}
	// A group without a target (an observer canary, a group a traffic
	// profile does not map) is taken out of the run's attempted TPS by its
	// attempted rate, so its failures need one too: without it the run would
	// read as failing for a group the goal does not steer.
	for _, metrics := range live.GroupMetrics {
		if metrics == nil || metrics.AttemptedTPS > 0 || metrics.Errors <= 0 {
			continue
		}
		if attempted, known := attemptedTPSOf(metrics.TPS, metrics.Transactions, metrics.Errors, live.SampleWindowSeconds); known {
			metrics.AttemptedTPS = attempted
		}
	}
	if live.GoalStatus != nil {
		targetAverage := totalTargetTPS
		live.GoalStatus.TargetAverageTPS = &targetAverage
	}
}

// goalThroughputWindow is the span a goal run's throughput is judged over:
// the "10 s avg" the Command Center shows beside the target. A single metrics
// sample (normally 1 s) is too noisy to warn on, and judging it while the page
// shows a ten-second average made the warning and the tile disagree.
const goalThroughputWindow = 10 * time.Second

// goalThroughputWindowLabel names the goal window on alerts, as the page does.
const goalThroughputWindowLabel = "10 s avg"

// goalGapAlertPct is how far over or under its target a goal run's windowed
// throughput may drift before the run warns.
const goalGapAlertPct = 5.0

// goalThroughputSample is one published sample of a goal run: the TPS of its
// goal-managed groups and the targets they were held to at that moment, so a
// window that spans a target change judges each sample against its own target.
type goalThroughputSample struct {
	at           time.Time
	run          float64
	runTarget    float64
	groups       map[string]float64
	groupTargets map[string]float64
	// groupAttempted is each goal group's attempted (passed and failed)
	// transaction rate and groupVUsers its active VUsers, for sizing the group
	// (goal_group_sizing.go). A group whose attempted rate cannot be derived
	// (failures and no passes in a sample whose window length is not known)
	// is marked in groupAttemptsUnknown instead.
	groupAttempted       map[string]float64
	groupVUsers          map[string]float64
	groupAttemptsUnknown map[string]bool
	// groupWaiting is each goal group's VUsers waiting on its throughput cap,
	// for the groups whose sources all report it.
	groupWaiting             map[string]float64
	groupNotAllShardsWaiting map[string]bool
}

// goalThroughputSampleOf is one metrics sample's goal throughput. The run's
// figure is its total less the groups that carry no target (an observer
// canary, a group a traffic profile does not manage), so their traffic does
// not read as overshoot, and a sample whose per-group figures are incomplete
// still counts the run's throughput.
func goalThroughputSampleOf(test *ManagedTest, live *LiveMetrics, targets map[string]GoalTargetStatus) goalThroughputSample {
	sample := goalThroughputSample{
		at:                       live.Timestamp,
		run:                      live.TPS,
		runTarget:                sumGoalTargetTPS(targets),
		groups:                   make(map[string]float64, len(targets)),
		groupTargets:             make(map[string]float64, len(targets)),
		groupAttempted:           make(map[string]float64, len(targets)),
		groupVUsers:              make(map[string]float64, len(targets)),
		groupAttemptsUnknown:     make(map[string]bool),
		groupWaiting:             make(map[string]float64),
		groupNotAllShardsWaiting: make(map[string]bool),
	}
	for name, metrics := range live.GroupMetrics {
		if _, goal := targets[name]; !goal && metrics != nil {
			sample.run -= metrics.TPS
		}
	}
	sample.run = max(sample.run, 0)
	for name, target := range targets {
		sample.groupTargets[name] = max(target.TargetTPS, 0)
		tps, transactions, errors, vusers, reported := 0.0, int64(0), int64(0), int64(0), false
		if metrics := live.GroupMetrics[name]; metrics != nil && !metrics.goalPlaceholder {
			tps, transactions, errors, vusers, reported = metrics.TPS, metrics.Transactions, metrics.Errors, int64(metrics.VUsers), true
			if metrics.CapWaitingVUsers != nil && *metrics.CapWaitingVUsers >= 0 {
				sample.groupWaiting[name] = *metrics.CapWaitingVUsers
			}
			if metrics.capAllShardsWaiting != nil && !*metrics.capAllShardsWaiting {
				sample.groupNotAllShardsWaiting[name] = true
			}
		} else if metrics == nil && test != nil && len(test.Groups) == 1 {
			tps, transactions, errors, vusers, reported = live.TPS, live.TotalTx, live.TotalErrors, live.ActiveVUsers, true
		}
		sample.groups[name] = tps
		if !reported {
			continue
		}
		sample.groupVUsers[name] = float64(max(vusers, 0))
		if attempted, known := attemptedTPSOf(tps, transactions, errors, live.SampleWindowSeconds); known {
			sample.groupAttempted[name] = attempted
		} else {
			sample.groupAttemptsUnknown[name] = true
		}
	}
	return sample
}

// goalWindowMeans averages the goal window with this sample in it: the
// recorded samples of the last goalThroughputWindow before it, and the sample
// itself. Throughput and target are averaged together (a group over the
// samples in which it had a target), so the gap after a target change is the
// window's delivery against what the window asked for, not old throughput
// against the new target. It records nothing, so applying targets to a sample
// that is never published (a losing distributed revision) leaves the window
// as it was.
func goalWindowMeans(state *goalControllerState, current goalThroughputSample) goalThroughputSample {
	if state == nil || current.at.IsZero() {
		return current
	}
	samples := goalWindowSamples(state, current)
	means := goalThroughputSample{at: current.at, groups: map[string]float64{}, groupTargets: map[string]float64{}}
	groupCounts := map[string]int{}
	for _, sample := range samples {
		means.run += sample.run
		means.runTarget += sample.runTarget
		for name, target := range sample.groupTargets {
			means.groups[name] += sample.groups[name]
			means.groupTargets[name] += target
			groupCounts[name]++
		}
	}
	means.run /= float64(len(samples))
	means.runTarget /= float64(len(samples))
	for name, count := range groupCounts {
		means.groups[name] /= float64(count)
		means.groupTargets[name] /= float64(count)
	}
	return means
}

// goalWindowSamples is the goal window with current in it: the recorded
// samples of the last goalThroughputWindow before it, and current itself.
func goalWindowSamples(state *goalControllerState, current goalThroughputSample) []goalThroughputSample {
	samples := []goalThroughputSample{current}
	if state == nil || current.at.IsZero() {
		return samples
	}
	cutoff := current.at.Add(-goalThroughputWindow)
	for _, sample := range state.throughputWindow {
		if sample.at.After(cutoff) && sample.at.Before(current.at) {
			samples = append(samples, sample)
		}
	}
	return samples
}

// attemptedTPSOf is a sample's attempted transaction rate (passed and failed)
// from its passed rate and its counts, or from its counts over its window
// when it recorded no passes. A sample of failures alone whose window length
// is not known reports the rate unknown.
func attemptedTPSOf(tps float64, transactions, errors int64, windowSeconds float64) (float64, bool) {
	if errors <= 0 {
		return tps, true
	}
	if transactions <= 0 {
		if windowSeconds > 0 && !math.IsInf(windowSeconds, 0) {
			return float64(errors) / windowSeconds, true
		}
		return 0, false
	}
	if tps < 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
		return 0, false
	}
	return tps * float64(transactions+errors) / float64(transactions), true
}

// recordGoalThroughputSample adds a published sample to the goal window, once
// per timestamp, and drops samples that have aged out of it. Like the goal's
// error windows it is called only for a sample the controller evaluates.
func recordGoalThroughputSample(state *goalControllerState, sample goalThroughputSample) {
	recordGoalThroughputSampleWithReadiness(state, sample, true)
}

func recordGoalThroughputSampleWithReadiness(state *goalControllerState, sample goalThroughputSample, loadReady bool) {
	if state == nil || sample.at.IsZero() {
		return
	}
	if n := len(state.throughputWindow); n == 0 || sample.at.After(state.throughputWindow[n-1].at) {
		state.throughputWindow = append(state.throughputWindow, sample)
	}
	cutoff := sample.at.Add(-goalThroughputWindow)
	kept := state.throughputWindow[:0]
	for _, recorded := range state.throughputWindow {
		if recorded.at.After(cutoff) {
			kept = append(kept, recorded)
		}
	}
	state.throughputWindow = kept
	recordGoalGroupRatesWithReadiness(state, sample, loadReady)
}

// recordPublishedGoalThroughput records an evaluated sample in the goal window.
func recordPublishedGoalThroughput(test *ManagedTest, live *LiveMetrics) {
	recordPublishedGoalThroughputWithReadiness(test, live, true)
}

func recordPublishedGoalThroughputWithReadiness(test *ManagedTest, live *LiveMetrics, loadReady bool) {
	if test == nil || live == nil {
		return
	}
	targets := effectiveGoalTargetStatuses(test, live.Timestamp)
	if test.goalControl != nil {
		test.goalControl.shortAcrossTargets = test.TrafficProfile != nil && test.TrafficProfile.RuntimeTarget == "tps"
	}
	recordGoalThroughputSampleWithReadiness(test.goalControl, goalThroughputSampleOf(test, live, targets), loadReady)
}

// signedGoalGapPct is how far actual falls short of target, as a percentage
// of the target, with the sign throughputGap uses: positive under target,
// negative over it. Nil without a target.
func signedGoalGapPct(actualTPS, targetTPS float64) *float64 {
	if targetTPS <= 0 || math.IsNaN(actualTPS) || math.IsInf(actualTPS, 0) {
		return nil
	}
	gap := (targetTPS - actualTPS) / targetTPS * 100
	return &gap
}

func throughputGap(actualTPS, targetTPS float64) (float64, bool) {
	if targetTPS <= 0 || actualTPS >= targetTPS {
		return 0, false
	}
	gap := (targetTPS - actualTPS) / targetTPS * 100
	return gap, gap >= 5.0
}

func hasServerTelemetryBreach(live *LiveMetrics, threshold *float64, pickValue func(summary *ServerTelemetrySummary) float64) bool {
	if live == nil || threshold == nil || len(live.Transactions) == 0 {
		return false
	}
	for _, tx := range live.Transactions {
		if tx == nil || tx.ServerTelemetry == nil {
			continue
		}
		if pickValue(tx.ServerTelemetry) > *threshold {
			return true
		}
	}
	return false
}

// shouldEvaluateScale waits a goal window after a scale before the next: the
// window must fill with samples taken at the new VUser count, or the same
// shortfall is answered twice.
func shouldEvaluateScale(now time.Time, state *goalControllerState) bool {
	if state == nil || state.lastScaleAt == nil {
		return true
	}
	return now.Sub(*state.lastScaleAt) >= goalThroughputWindow
}

func goalScaleStep(currentTotalVUsers int, deltaRatio float64) int {
	base := currentTotalVUsers
	if base < 1 {
		base = 1
	}
	step := int(math.Ceil(float64(base) * math.Min(math.Max(deltaRatio, 0.05), 0.25)))
	if step < 1 {
		return 1
	}
	return step
}

func clampGoalVUsers(value int, config *GoalConfig) int {
	if config == nil {
		if value < 0 {
			return 0
		}
		return value
	}
	if config.MinVUsers != nil && value < *config.MinVUsers {
		value = *config.MinVUsers
	}
	if config.MaxVUsers != nil && value > *config.MaxVUsers {
		value = *config.MaxVUsers
	}
	if value < 0 {
		return 0
	}
	return value
}

func goalBreachWindow(config *GoalConfig) time.Duration {
	if config == nil || config.SLABreachWindow == "" {
		return 30 * time.Second
	}
	window, err := time.ParseDuration(config.SLABreachWindow)
	if err != nil || window <= 0 {
		return 30 * time.Second
	}
	return window
}

// goalBreachSet captures which SLA thresholds are currently exceeded so stop
// decisions and reason strings derive from one evaluation pass.
type goalBreachSet struct {
	latency               bool
	errors                bool
	serverProcessing      bool
	transfer              bool
	errorCount            bool
	lcp                   bool
	inp                   bool
	cls                   bool
	throttledRequests     bool
	endToEndLatency       bool
	partitionSkew         bool
	redeliveryRate        bool
	deadLetterRate        bool
	llmP95TTFT            bool
	llmP95TPOT            bool
	llmOutputTokensPerSec bool
	llmGoodput            bool
	llmThrottleRate       bool
}

// totalServerTelemetryThrottles sums the run-total throttle/ServerBusy/quota
// signal across every transaction's messaging telemetry. Throttling is a
// backpressure count, so the SLA binds on the aggregate, not a per-transaction
// average.
func totalServerTelemetryThrottles(live *LiveMetrics) int64 {
	if live == nil {
		return 0
	}
	var total int64
	for _, tx := range live.Transactions {
		if tx == nil || tx.ServerTelemetry == nil {
			continue
		}
		total += tx.ServerTelemetry.TotalThrottledRequests
	}
	return total
}

func (b goalBreachSet) vitals() bool {
	return b.lcp || b.inp || b.cls
}

// hasBrowserVitalsBreach evaluates one Web Vitals threshold against the
// aggregated browser metrics. No browser samples means no breach — vitals
// thresholds only bind once browser VUsers or canaries report data.
func hasBrowserVitalsBreach(live *LiveMetrics, threshold *float64, pickValue func(browser *BrowserLiveMetrics) float64) bool {
	if live == nil || threshold == nil || live.Browser == nil || live.Browser.Samples == 0 {
		return false
	}
	return pickValue(live.Browser) > *threshold
}

func goalStopReason(breaches goalBreachSet) string {
	switch {
	case breaches.errorCount:
		return "max error count reached"
	case breaches.latency && breaches.errors:
		return "latency and error SLA breached"
	case breaches.serverProcessing && breaches.transfer:
		return "server processing and transfer SLA breached"
	case breaches.latency:
		return "p95 latency SLA breached"
	case breaches.errors:
		return "error rate SLA breached"
	case breaches.serverProcessing:
		return "server processing SLA breached"
	case breaches.transfer:
		return "transfer SLA breached"
	case breaches.lcp:
		return "LCP experience SLA breached"
	case breaches.inp:
		return "INP experience SLA breached"
	case breaches.cls:
		return "CLS experience SLA breached"
	case breaches.throttledRequests:
		return "Event Hubs throttled-request SLA breached"
	case breaches.endToEndLatency:
		return "Event Hubs end-to-end latency SLA breached"
	case breaches.partitionSkew:
		return "Event Hubs partition skew SLA breached"
	case breaches.redeliveryRate:
		return "messaging redelivery rate SLA breached"
	case breaches.deadLetterRate:
		return "messaging dead-letter rate SLA breached"
	case breaches.llmP95TTFT:
		return "LLM p95 TTFT SLA breached"
	case breaches.llmP95TPOT:
		return "LLM p95 TPOT SLA breached"
	case breaches.llmOutputTokensPerSec:
		return "LLM output token throughput SLA breached"
	case breaches.llmGoodput:
		return "LLM goodput SLA breached"
	case breaches.llmThrottleRate:
		return "LLM throttle rate SLA breached"
	default:
		return "SLA breached"
	}
}

func totalGroupVUsers(groupVUsers map[string]int) int {
	total := 0
	for _, vusers := range groupVUsers {
		total += vusers
	}
	return total
}

func distributeTargetVUsers(groups []TestGroup, current map[string]int, desiredTotal int) map[string]int {
	if len(groups) == 0 {
		return nil
	}
	if desiredTotal < 0 {
		desiredTotal = 0
	}

	totalCurrent := 0
	for _, group := range groups {
		totalCurrent += current[group.Name]
	}

	targets := make(map[string]int, len(groups))
	if totalCurrent <= 0 {
		remaining := desiredTotal
		for idx, group := range groups {
			share := 0
			if len(groups)-idx > 0 {
				share = remaining / (len(groups) - idx)
			}
			targets[group.Name] = share
			remaining -= share
		}
		return targets
	}

	type allocation struct {
		name      string
		base      int
		remainder float64
	}
	allocations := make([]allocation, 0, len(groups))
	assigned := 0
	for _, group := range groups {
		exact := float64(desiredTotal) * float64(current[group.Name]) / float64(totalCurrent)
		base := int(math.Floor(exact))
		allocations = append(allocations, allocation{name: group.Name, base: base, remainder: exact - float64(base)})
		assigned += base
	}

	remaining := desiredTotal - assigned
	for i := 0; i < len(allocations) && remaining > 0; i++ {
		bestIdx := i
		for j := i + 1; j < len(allocations); j++ {
			if allocations[j].remainder > allocations[bestIdx].remainder {
				bestIdx = j
			}
		}
		allocations[i], allocations[bestIdx] = allocations[bestIdx], allocations[i]
		allocations[i].base++
		remaining--
	}

	for _, allocation := range allocations {
		targets[allocation.name] = allocation.base
	}
	return targets
}

func distributeTargetVUsersForGoal(groups []TestGroup, current map[string]int, desiredTotal int, goalTargets map[string]GoalTargetStatus) map[string]int {
	return distributeTargetVUsersForGoalWithPin(groups, current, desiredTotal, goalTargets, false)
}

func distributeTargetVUsersForGoalWithPin(groups []TestGroup, current map[string]int, desiredTotal int, goalTargets map[string]GoalTargetStatus, pinConfiguredOnly bool) map[string]int {
	loadGroups, observerTargets, observerLiveTotal := splitObserverGroupsWithPin(groups, current, pinConfiguredOnly)
	loadTotal := desiredTotal - observerLiveTotal
	if loadTotal < 0 {
		loadTotal = 0
	}

	targets := distributeTargetVUsersByWeights(loadGroups, loadTotal, goalTargets)
	if len(targets) == 0 {
		targets = distributeTargetVUsers(loadGroups, current, loadTotal)
	}
	if len(observerTargets) == 0 {
		return targets
	}
	if targets == nil {
		targets = make(map[string]int, len(observerTargets))
	}
	for name, vusers := range observerTargets {
		targets[name] = vusers
	}
	return targets
}

func distributeTrafficProfileTargetVUsers(groups []TestGroup, current map[string]int, desiredTotal int, goalTargets map[string]GoalTargetStatus, profile *TrafficProfile) map[string]int {
	return distributeTrafficProfileTargetVUsersWithPin(groups, current, desiredTotal, goalTargets, profile, false)
}

func distributeTrafficProfileTargetVUsersWithPin(groups []TestGroup, current map[string]int, desiredTotal int, goalTargets map[string]GoalTargetStatus, profile *TrafficProfile, pinConfiguredOnly bool) map[string]int {
	if profile == nil || profile.RuntimeTarget != "tps" {
		return distributeTargetVUsersForGoalWithPin(groups, current, desiredTotal, goalTargets, pinConfiguredOnly)
	}
	managedNames := make(map[string]struct{}, len(profile.Mappings))
	for _, mapping := range profile.Mappings {
		managedNames[normalizeEffectiveGroupName(mapping.GroupName)] = struct{}{}
	}
	managed := make([]TestGroup, 0, len(managedNames))
	targets := make(map[string]int, len(groups))
	staticTotal := 0
	for _, group := range groups {
		if group.RuntimeState == "ended" {
			continue
		}
		if group.Role == GroupRoleObserver {
			liveStatic, hasCurrent := current[group.Name]
			if !hasCurrent {
				liveStatic = groupCurrentVUsers(group)
			}
			liveStatic = max(0, liveStatic)
			pinned := groupCurrentVUsers(group)
			if !pinConfiguredOnly && pinned <= 0 && !group.stageDriven {
				pinned = liveStatic
			}
			targets[group.Name] = max(0, pinned)
			staticTotal = saturatingAddNonNegative(staticTotal, liveStatic)
			continue
		}
		if _, ok := managedNames[normalizeEffectiveGroupName(group.Name)]; ok {
			managed = append(managed, group)
			continue
		}
		liveStatic, hasCurrent := current[group.Name]
		if !hasCurrent {
			liveStatic = groupCurrentVUsers(group)
		}
		liveStatic = max(0, liveStatic)
		pinned := groupCurrentVUsers(group)
		if !pinConfiguredOnly && pinned <= 0 && !group.stageDriven {
			pinned = liveStatic
		}
		targets[group.Name] = max(0, pinned)
		staticTotal = saturatingAddNonNegative(staticTotal, liveStatic)
	}
	managedTotal := max(0, desiredTotal-staticTotal)
	managedTargets := distributeTargetVUsersByWeights(managed, managedTotal, goalTargets)
	if len(managedTargets) == 0 && len(managed) > 0 {
		managedTargets = distributeTargetVUsers(managed, current, managedTotal)
	}
	for name, target := range managedTargets {
		targets[name] = target
	}
	return targets
}

// splitObserverGroups separates load groups from observer canaries. Observers
// are pinned at their current allocation: scaling the load up or down must not
// multiply diagnostic browser sessions or starve experience monitoring.
func splitObserverGroups(groups []TestGroup, current map[string]int) ([]TestGroup, map[string]int) {
	loadGroups, observerTargets, _ := splitObserverGroupsWithPin(groups, current, false)
	return loadGroups, observerTargets
}

func splitObserverGroupsWithPin(groups []TestGroup, current map[string]int, pinConfiguredOnly bool) ([]TestGroup, map[string]int, int) {
	loadGroups := make([]TestGroup, 0, len(groups))
	observerTargets := make(map[string]int)
	observerLiveTotal := 0
	for _, group := range groups {
		if group.RuntimeState == "ended" {
			continue
		}
		if group.Role == GroupRoleObserver {
			liveObs, hasCurrent := current[group.Name]
			if !hasCurrent {
				liveObs = groupCurrentVUsers(group)
			}
			liveObs = max(0, liveObs)
			pinned := groupCurrentVUsers(group)
			if !pinConfiguredOnly && pinned <= 0 && !group.stageDriven {
				pinned = liveObs
			}
			observerTargets[group.Name] = max(0, pinned)
			observerLiveTotal = saturatingAddNonNegative(observerLiveTotal, liveObs)
			continue
		}
		loadGroups = append(loadGroups, group)
	}
	return loadGroups, observerTargets, observerLiveTotal
}

func distributeTargetVUsersByWeights(groups []TestGroup, desiredTotal int, goalTargets map[string]GoalTargetStatus) map[string]int {
	if len(groups) == 0 || desiredTotal < 0 || len(goalTargets) == 0 {
		return nil
	}
	totalWeight := 0.0
	for _, group := range groups {
		target := goalTargets[group.Name]
		if target.TargetTPS > 0 && !math.IsNaN(target.TargetTPS) && !math.IsInf(target.TargetTPS, 0) {
			totalWeight += target.TargetTPS
		}
	}
	if totalWeight <= 0 {
		return nil
	}

	type allocation struct {
		name      string
		base      int
		remainder float64
	}
	allocations := make([]allocation, 0, len(groups))
	assigned := 0
	for _, group := range groups {
		target := goalTargets[group.Name]
		exact := 0.0
		if target.TargetTPS > 0 {
			exact = float64(desiredTotal) * target.TargetTPS / totalWeight
		}
		base := int(math.Floor(exact))
		allocations = append(allocations, allocation{name: group.Name, base: base, remainder: exact - float64(base)})
		assigned += base
	}

	remaining := desiredTotal - assigned
	for i := 0; i < len(allocations) && remaining > 0; i++ {
		bestIdx := i
		for j := i + 1; j < len(allocations); j++ {
			if allocations[j].remainder > allocations[bestIdx].remainder {
				bestIdx = j
			}
		}
		allocations[i], allocations[bestIdx] = allocations[bestIdx], allocations[i]
		allocations[i].base++
		remaining--
	}

	targets := make(map[string]int, len(groups))
	for _, allocation := range allocations {
		targets[allocation.name] = allocation.base
	}
	return targets
}

func cloneGoalCalibrationConfig(config *runcontract.GoalCalibrationConfig) *runcontract.GoalCalibrationConfig {
	if config == nil {
		return nil
	}
	clone := *config
	if config.ApplyCyclePacing != nil {
		value := *config.ApplyCyclePacing
		clone.ApplyCyclePacing = &value
	}
	if config.Groups != nil {
		clone.Groups = make(map[string]runcontract.GoalGroupCalibration, len(config.Groups))
		for name, receipt := range config.Groups {
			clone.Groups[name] = receipt
		}
	}
	return &clone
}
