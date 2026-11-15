package api

import "github.com/jasonczech/apexload/pkg/internal/importreview"

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	browserprotocol "github.com/jasonczech/apexload/pkg/protocol/browser"
)

type CapacityResourceEstimate struct {
	CPUCores    float64 `json:"cpu_cores"`
	MemoryMB    float64 `json:"memory_mb"`
	NetworkMbps float64 `json:"network_mbps"`
}

type CapacityDimensionRecommendations struct {
	CPU     int `json:"cpu"`
	Memory  int `json:"memory"`
	Network int `json:"network"`
	VUsers  int `json:"vusers"`
}

type ProtocolDensityEnvelope struct {
	Protocol                string  `json:"protocol"`
	VUsers                  int     `json:"vusers"`
	MaxVUsersPerGenerator   int     `json:"max_vusers_per_generator"`
	CPUCoresPerVUser        float64 `json:"cpu_cores_per_vuser"`
	MemoryMBPerVUser        float64 `json:"memory_mb_per_vuser"`
	NetworkMbpsPerVUser     float64 `json:"network_mbps_per_vuser"`
	CompatibilityConfidence string  `json:"compatibility_confidence,omitempty"`
	BenchmarkProfile        string  `json:"benchmark_profile,omitempty"`
	BenchmarkEvidence       string  `json:"benchmark_evidence,omitempty"`
	CalibrationSource       string  `json:"calibration_source,omitempty"`
	CalibratedAt            string  `json:"calibrated_at,omitempty"`
}

type CapacityAdvisory struct {
	TotalVUsers                        int                              `json:"total_vusers"`
	DurationSeconds                    int                              `json:"duration_seconds"`
	BaselineWindowEnabled              bool                             `json:"baseline_window_enabled"`
	WorkloadClass                      string                           `json:"workload_class,omitempty"`
	BrowserVUsers                      int                              `json:"browser_vusers,omitempty"`
	MaxBrowserVUsersPerGenerator       int                              `json:"max_browser_vusers_per_generator,omitempty"`
	MaxBrowserCanaryVUsersPerGenerator int                              `json:"max_browser_canary_vusers_per_generator,omitempty"`
	BrowserDensityTier                 string                           `json:"browser_density_tier,omitempty"`
	BrowserClaimPolicy                 string                           `json:"browser_claim_policy,omitempty"`
	BrowserDensityOverrideRequired     bool                             `json:"browser_density_override_required,omitempty"`
	BrowserDensityOverrideRequested    bool                             `json:"browser_density_override_requested,omitempty"`
	BrowserBenchmarkEvidenceRequired   bool                             `json:"browser_benchmark_evidence_required,omitempty"`
	BrowserBenchmarkEvidenceAttached   bool                             `json:"browser_benchmark_evidence_attached,omitempty"`
	BrowserBenchmarkEvidence           string                           `json:"browser_benchmark_evidence,omitempty"`
	BrowserDensityReleaseGate          string                           `json:"browser_density_release_gate,omitempty"`
	ProtocolDensities                  []ProtocolDensityEnvelope        `json:"protocol_densities,omitempty"`
	HeadroomPct                        float64                          `json:"headroom_pct"`
	ComplexityScore                    float64                          `json:"complexity_score"`
	Bottleneck                         string                           `json:"bottleneck"`
	AvailabilitySource                 string                           `json:"availability_source,omitempty"`
	ConfiguredAvailableGenerators      int                              `json:"configured_available_generators,omitempty"`
	LiveAvailableGenerators            *int                             `json:"live_available_generators,omitempty"`
	ReservationProjectID               string                           `json:"reservation_project_id,omitempty"`
	ReservedGenerators                 int                              `json:"reserved_generators,omitempty"`
	SharedAvailableGenerators          int                              `json:"shared_available_generators,omitempty"`
	RecommendedGenerators              int                              `json:"recommended_generators"`
	AvailableGenerators                int                              `json:"available_generators"`
	ShortfallGenerators                int                              `json:"shortfall_generators,omitempty"`
	RequiresOverride                   bool                             `json:"requires_override,omitempty"`
	EstimatedPerVUser                  CapacityResourceEstimate         `json:"estimated_per_vuser"`
	EstimatedTotal                     CapacityResourceEstimate         `json:"estimated_total"`
	UsablePerGenerator                 CapacityResourceEstimate         `json:"usable_per_generator"`
	DimensionRecommendations           CapacityDimensionRecommendations `json:"dimension_recommendations"`
	Warnings                           []string                         `json:"warnings,omitempty"`
}

type CapacityAvailabilitySnapshot struct {
	Source                        string
	ConfiguredAvailableGenerators int
	LiveAvailableGenerators       *int
	EffectiveAvailableGenerators  int
	ReservationProjectID          string
	ReservedGenerators            int
	SharedAvailableGenerators     int
	Warnings                      []string
}

type capacityWorkloadProfile struct {
	Class         string
	BrowserVUsers int
	// MaxBrowserVUsersPerGenerator is the operator-facing browser density
	// envelope. It is derived from the diagnostic-canary acceptance contract,
	// not from the device-tier model, so the advisory never recommends a
	// density that browserDensityReleaseGateBlocks would refuse.
	MaxBrowserVUsersPerGenerator int
	// BrowserDeviceTierCeiling is the internal device-tier resource ceiling.
	// It only bounds the published envelope downwards; the tier numbers
	// otherwise feed the CPU/memory/network footprint math below.
	BrowserDeviceTierCeiling   int
	BrowserMemoryMBPerVUser    float64
	BrowserCPUCoresPerVUser    float64
	BrowserNetworkMbpsPerVUser float64
	ProtocolDensities          []ProtocolDensityEnvelope
	Warnings                   []string
}

type browserDensityGovernance struct {
	MaxCanaryVUsersPerGenerator int
	Tier                        string
	ClaimPolicy                 string
	OverrideRequired            bool
	OverrideRequested           bool
	BenchmarkEvidenceRequired   bool
	BenchmarkEvidenceAttached   bool
	BenchmarkEvidence           string
	ReleaseGate                 string
	Warnings                    []string
}

const (
	browserDensityTierDiagnosticCanary       = "diagnostic_canary"
	browserDensityTierBoundedRealBrowserLoad = "bounded_real_browser_load"
	browserDensityReleaseGateClear           = "clear"
	browserDensityReleaseGateRequired        = "benchmark_evidence_and_override_required"
	browserDensityReleaseGateCleared         = "benchmark_evidence_attached_override_requested"
)

// browserDensityReleaseGateBlocks reports whether an advisory's browser-density
// release gate is in the blocking state, i.e. browser VUsers exceed the
// diagnostic-canary envelope and benchmark evidence + override have not yet been
// supplied. It keys off the single ReleaseGate decision computed in
// buildBrowserDensityGovernance so the preflight and start chokepoints cannot
// drift from each other (or from the advisory the dashboard displays).
func browserDensityReleaseGateBlocks(advisory *CapacityAdvisory) bool {
	if advisory == nil {
		return false
	}
	return advisory.BrowserDensityReleaseGate == browserDensityReleaseGateRequired
}

func cloneCapacityAdvisory(in *CapacityAdvisory) *CapacityAdvisory {
	if in == nil {
		return nil
	}
	out := *in
	if in.Warnings != nil {
		out.Warnings = append([]string(nil), in.Warnings...)
	}
	if in.LiveAvailableGenerators != nil {
		v := *in.LiveAvailableGenerators
		out.LiveAvailableGenerators = &v
	}
	if in.ProtocolDensities != nil {
		out.ProtocolDensities = append([]ProtocolDensityEnvelope(nil), in.ProtocolDensities...)
	}
	return &out
}

func estimateCapacityAdvisory(settings SystemSettings, groups []TestGroup, totalVUsers int, duration time.Duration, resourceBaseline bool, runtimeSettings *RuntimeSettingsOverride) *CapacityAdvisory {
	availability := resolveCapacityAvailability(settings)
	return estimateCapacityAdvisoryWithAvailability(settings, availability, groups, totalVUsers, duration, resourceBaseline, runtimeSettings)
}

func estimateCapacityAdvisoryForProject(settings SystemSettings, projectID string, groups []TestGroup, totalVUsers int, duration time.Duration, resourceBaseline bool, runtimeSettings *RuntimeSettingsOverride) *CapacityAdvisory {
	availability := resolveCapacityAvailabilityForProject(settings, projectID)
	return estimateCapacityAdvisoryWithAvailability(settings, availability, groups, totalVUsers, duration, resourceBaseline, runtimeSettings)
}

func estimateCapacityAdvisoryWithAvailability(settings SystemSettings, availability CapacityAvailabilitySnapshot, groups []TestGroup, totalVUsers int, duration time.Duration, resourceBaseline bool, runtimeSettings *RuntimeSettingsOverride) *CapacityAdvisory {
	if totalVUsers <= 0 || len(groups) == 0 {
		return nil
	}

	headroomFraction := settings.CapacityPlanning.HeadroomPct / 100
	usableCPU := settings.CapacityPlanning.Generator.CPUCores * (1 - headroomFraction)
	usableMemory := float64(settings.CapacityPlanning.Generator.MemoryMB) * (1 - headroomFraction)
	usableNetwork := settings.CapacityPlanning.Generator.NetworkMbps * (1 - headroomFraction)
	usableVUsers := int(math.Floor(float64(settings.CapacityPlanning.Generator.MaxVUsers) * (1 - headroomFraction)))
	if usableVUsers < 1 {
		usableVUsers = 1
	}

	complexityScore, warnings := calculateScenarioComplexity(groups, runtimeSettings)
	workloadProfile := classifyCapacityWorkload(groups, runtimeSettings)
	if workloadProfile.BrowserVUsers > 0 && workloadProfile.BrowserVUsers < totalVUsers {
		workloadProfile.Class = "mixed"
	}
	warnings = append(warnings, workloadProfile.Warnings...)
	browserGovernance := buildBrowserDensityGovernance(workloadProfile, availability, runtimeSettings)
	if workloadProfile.BrowserVUsers > 0 && browserGovernance.Tier == browserDensityTierBoundedRealBrowserLoad && workloadProfile.BrowserDeviceTierCeiling > 0 {
		// Attached benchmark evidence plus an explicit override moves the run to
		// the bounded real-browser-load tier, which is the only tier allowed to
		// claim the device-tier engineering ceiling.
		workloadProfile.MaxBrowserVUsersPerGenerator = workloadProfile.BrowserDeviceTierCeiling
	}
	perVUser, totalEstimate := estimateCapacityFootprint(complexityScore, workloadProfile, totalVUsers)

	vuserRecommendation := estimateRequiredGenerators(float64(totalVUsers), float64(usableVUsers))
	for _, density := range workloadProfile.ProtocolDensities {
		usableProtocolVUsers := int(math.Floor(float64(density.MaxVUsersPerGenerator) * (1 - headroomFraction)))
		if usableProtocolVUsers < 1 {
			usableProtocolVUsers = 1
		}
		protocolRecommendation := estimateRequiredGenerators(float64(density.VUsers), float64(usableProtocolVUsers))
		vuserRecommendation = maxInt(vuserRecommendation, protocolRecommendation)
	}
	// Size browser demand from the density the advisory publishes, never from the
	// device-tier ceiling: anything above the diagnostic canary envelope is
	// refused by the release gate. When that gate is already blocking it is the
	// governing signal and it already names the remedy, so skip the sizing
	// contribution instead of raising a second, redundant capacity shortfall for
	// the same overdensity (the gate only blocks when browser VUsers already
	// exceed available generators * the canary cap).
	if workloadProfile.MaxBrowserVUsersPerGenerator > 0 && browserGovernance.ReleaseGate != browserDensityReleaseGateRequired {
		browserDensityRecommendation := estimateRequiredGenerators(float64(workloadProfile.BrowserVUsers), float64(workloadProfile.MaxBrowserVUsersPerGenerator))
		vuserRecommendation = maxInt(vuserRecommendation, browserDensityRecommendation)
	}

	recommendations := CapacityDimensionRecommendations{
		CPU:     estimateRequiredGenerators(totalEstimate.CPUCores, usableCPU),
		Memory:  estimateRequiredGenerators(totalEstimate.MemoryMB, usableMemory),
		Network: estimateRequiredGenerators(totalEstimate.NetworkMbps, usableNetwork),
		VUsers:  vuserRecommendation,
	}

	recommended := recommendations.CPU
	bottleneck := "cpu"
	if recommendations.Memory > recommended {
		recommended = recommendations.Memory
		bottleneck = "memory"
	}
	if recommendations.Network > recommended {
		recommended = recommendations.Network
		bottleneck = "network"
	}
	if recommendations.VUsers > recommended {
		recommended = recommendations.VUsers
		bottleneck = "vusers"
	}
	if recommended < 1 {
		recommended = 1
	}

	available := availability.EffectiveAvailableGenerators
	shortfall := 0
	if recommended > available {
		shortfall = recommended - available
	}

	warnings = append(warnings, availability.Warnings...)
	if resourceBaseline {
		warnings = append(warnings, "Baseline windows increase total test timeline but do not increase peak generator demand.")
	}
	warnings = append(warnings, browserGovernance.Warnings...)

	return &CapacityAdvisory{
		TotalVUsers:                        totalVUsers,
		DurationSeconds:                    int(duration.Seconds()),
		BaselineWindowEnabled:              resourceBaseline,
		WorkloadClass:                      workloadProfile.Class,
		BrowserVUsers:                      workloadProfile.BrowserVUsers,
		MaxBrowserVUsersPerGenerator:       workloadProfile.MaxBrowserVUsersPerGenerator,
		MaxBrowserCanaryVUsersPerGenerator: browserGovernance.MaxCanaryVUsersPerGenerator,
		BrowserDensityTier:                 browserGovernance.Tier,
		BrowserClaimPolicy:                 browserGovernance.ClaimPolicy,
		BrowserDensityOverrideRequired:     browserGovernance.OverrideRequired,
		BrowserDensityOverrideRequested:    browserGovernance.OverrideRequested,
		BrowserBenchmarkEvidenceRequired:   browserGovernance.BenchmarkEvidenceRequired,
		BrowserBenchmarkEvidenceAttached:   browserGovernance.BenchmarkEvidenceAttached,
		BrowserBenchmarkEvidence:           browserGovernance.BenchmarkEvidence,
		BrowserDensityReleaseGate:          browserGovernance.ReleaseGate,
		ProtocolDensities:                  cloneProtocolDensityEnvelopes(workloadProfile.ProtocolDensities),
		HeadroomPct:                        settings.CapacityPlanning.HeadroomPct,
		ComplexityScore:                    roundCapacityValue(complexityScore),
		Bottleneck:                         bottleneck,
		AvailabilitySource:                 availability.Source,
		ConfiguredAvailableGenerators:      availability.ConfiguredAvailableGenerators,
		LiveAvailableGenerators:            availability.LiveAvailableGenerators,
		ReservationProjectID:               availability.ReservationProjectID,
		ReservedGenerators:                 availability.ReservedGenerators,
		SharedAvailableGenerators:          availability.SharedAvailableGenerators,
		RecommendedGenerators:              recommended,
		AvailableGenerators:                available,
		ShortfallGenerators:                shortfall,
		RequiresOverride:                   shortfall > 0,
		EstimatedPerVUser:                  roundCapacityEstimate(perVUser),
		EstimatedTotal:                     roundCapacityEstimate(totalEstimate),
		UsablePerGenerator:                 roundCapacityEstimate(CapacityResourceEstimate{CPUCores: usableCPU, MemoryMB: usableMemory, NetworkMbps: usableNetwork}),
		DimensionRecommendations:           recommendations,
		Warnings:                           warnings,
	}
}

func buildBrowserDensityGovernance(workload capacityWorkloadProfile, availability CapacityAvailabilitySnapshot, runtimeSettings *RuntimeSettingsOverride) browserDensityGovernance {
	if workload.BrowserVUsers <= 0 {
		return browserDensityGovernance{}
	}
	envelope := browserDiagnosticCanaryEnvelope()
	maxCanary := envelope.MaximumClaimedVUsersPerGenerator
	if maxCanary <= 0 {
		maxCanary = 5
	}
	available := availability.EffectiveAvailableGenerators
	if available < 1 {
		available = 1
	}
	evidence := browserDensityBenchmarkEvidence(runtimeSettings)
	overrideRequested := browserDensityOverrideRequested(runtimeSettings)
	required := workload.BrowserVUsers > available*maxCanary
	tier := browserDensityTierDiagnosticCanary
	releaseGate := browserDensityReleaseGateClear
	warnings := make([]string, 0, 1)
	if required {
		releaseGate = browserDensityReleaseGateRequired
		if evidence != "" && overrideRequested {
			tier = browserDensityTierBoundedRealBrowserLoad
			releaseGate = browserDensityReleaseGateCleared
			warnings = append(warnings, "Bounded real-browser-load override requested; verify attached benchmark evidence matches the generator image and hardware before release.")
		} else {
			warnings = append(warnings, fmt.Sprintf("Browser VUsers exceed the diagnostic canary envelope of %d VUsers/generator; attach browser benchmark evidence and set APEXLOAD_BROWSER_DENSITY_OVERRIDE=true to use the bounded real-browser-load tier.", maxCanary))
		}
	}
	return browserDensityGovernance{
		MaxCanaryVUsersPerGenerator: maxCanary,
		Tier:                        tier,
		ClaimPolicy:                 envelope.ClaimRule,
		OverrideRequired:            required,
		OverrideRequested:           overrideRequested,
		BenchmarkEvidenceRequired:   required,
		BenchmarkEvidenceAttached:   evidence != "",
		BenchmarkEvidence:           evidence,
		ReleaseGate:                 releaseGate,
		Warnings:                    warnings,
	}
}

func browserDensityBenchmarkEvidence(runtimeSettings *RuntimeSettingsOverride) string {
	if runtimeSettings == nil || len(runtimeSettings.Env) == 0 {
		return ""
	}
	for _, key := range []string{"APEXLOAD_BROWSER_BENCHMARK_EVIDENCE", "BROWSER_BENCHMARK_EVIDENCE", "browser_benchmark_evidence"} {
		if value := strings.TrimSpace(runtimeSettings.Env[key]); value != "" {
			return value
		}
	}
	return ""
}

func browserDensityOverrideRequested(runtimeSettings *RuntimeSettingsOverride) bool {
	if runtimeSettings == nil || len(runtimeSettings.Env) == 0 {
		return false
	}
	for _, key := range []string{"APEXLOAD_BROWSER_DENSITY_OVERRIDE", "BROWSER_DENSITY_OVERRIDE", "browser_density_override"} {
		if value, ok := runtimeSettings.Env[key]; ok {
			return parseBoolDefault(value, false)
		}
	}
	return false
}

func resolveCapacityAvailability(settings SystemSettings) CapacityAvailabilitySnapshot {
	return resolveCapacityAvailabilityAt(settings, time.Now())
}

func resolveCapacityAvailabilityAt(settings SystemSettings, now time.Time) CapacityAvailabilitySnapshot {
	return resolveCapacityAvailabilityWithLiveAt(settings, nil, now)
}

func resolveCapacityAvailabilityWithLiveAt(settings SystemSettings, liveAvailable *int, now time.Time) CapacityAvailabilitySnapshot {
	configured := settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators
	snapshot := CapacityAvailabilitySnapshot{
		Source:                        settings.CapacityPlanning.Availability.Source,
		ConfiguredAvailableGenerators: configured,
		EffectiveAvailableGenerators:  configured,
	}

	if settings.CapacityPlanning.Availability.Source != capacityAvailabilityConfiguredPlusLive {
		return applyGlobalCapacityReservationSummaryAt(settings, snapshot, now)
	}

	if liveAvailable == nil {
		snapshot.Warnings = append(snapshot.Warnings, "Live generator availability is enabled but no runtime snapshot was provided; using configured generator inventory.")
		return applyGlobalCapacityReservationSummaryAt(settings, snapshot, now)
	}

	live := *liveAvailable
	if live < 0 {
		snapshot.Warnings = append(snapshot.Warnings, "Live generator availability snapshot is invalid; using configured generator inventory.")
		return applyGlobalCapacityReservationSummaryAt(settings, snapshot, now)
	}

	snapshot.LiveAvailableGenerators = &live
	snapshot.EffectiveAvailableGenerators = minInt(configured, live)
	return applyGlobalCapacityReservationSummaryAt(settings, snapshot, now)
}

func applyGlobalCapacityReservationSummary(settings SystemSettings, snapshot CapacityAvailabilitySnapshot) CapacityAvailabilitySnapshot {
	return applyGlobalCapacityReservationSummaryAt(settings, snapshot, time.Now())
}

func applyGlobalCapacityReservationSummaryAt(settings SystemSettings, snapshot CapacityAvailabilitySnapshot, now time.Time) CapacityAvailabilitySnapshot {
	totalReserved, _ := capacityReservationTotalsAt(settings, "", now)
	if totalReserved <= 0 {
		return snapshot
	}
	if totalReserved > snapshot.EffectiveAvailableGenerators {
		totalReserved = snapshot.EffectiveAvailableGenerators
	}
	snapshot.ReservedGenerators = totalReserved
	snapshot.SharedAvailableGenerators = snapshot.EffectiveAvailableGenerators - totalReserved
	if snapshot.SharedAvailableGenerators < 0 {
		snapshot.SharedAvailableGenerators = 0
	}
	return snapshot
}

func resolveCapacityAvailabilityForProject(settings SystemSettings, projectID string) CapacityAvailabilitySnapshot {
	return resolveCapacityAvailabilityForProjectAt(settings, projectID, time.Now())
}

func resolveCapacityAvailabilityForProjectAt(settings SystemSettings, projectID string, now time.Time) CapacityAvailabilitySnapshot {
	return resolveCapacityAvailabilityForProjectWithLiveAt(settings, projectID, nil, now)
}

func resolveCapacityAvailabilityForProjectWithLiveAt(settings SystemSettings, projectID string, liveAvailable *int, now time.Time) CapacityAvailabilitySnapshot {
	snapshot := resolveCapacityAvailabilityWithLiveAt(settings, liveAvailable, now)
	normalizedProjectID := normalizeProjectID(strings.TrimSpace(projectID))
	totalReserved, projectReserved := capacityReservationTotalsAt(settings, normalizedProjectID, now)
	if totalReserved == 0 {
		return snapshot
	}

	if totalReserved > snapshot.EffectiveAvailableGenerators {
		totalReserved = snapshot.EffectiveAvailableGenerators
	}
	shared := snapshot.EffectiveAvailableGenerators - totalReserved
	if shared < 0 {
		shared = 0
	}
	effective := shared + projectReserved
	if effective > snapshot.EffectiveAvailableGenerators {
		effective = snapshot.EffectiveAvailableGenerators
	}

	snapshot.ReservationProjectID = normalizedProjectID
	snapshot.ReservedGenerators = projectReserved
	snapshot.SharedAvailableGenerators = shared
	snapshot.EffectiveAvailableGenerators = effective
	if projectReserved > 0 {
		snapshot.Warnings = append(snapshot.Warnings, "Capacity reservation applied: project "+normalizedProjectID+" has "+strconv.Itoa(projectReserved)+" reserved generator"+pluralSuffix(projectReserved)+".")
	} else {
		snapshot.Warnings = append(snapshot.Warnings, strconv.Itoa(totalReserved)+" generator"+pluralSuffix(totalReserved)+" reserved for other projects; using shared pool capacity.")
	}
	return snapshot
}

func capacityReservationTotals(settings SystemSettings, projectID string) (int, int) {
	return capacityReservationTotalsAt(settings, projectID, time.Now())
}

// capacityReservationTotalsAt counts reserved generators (total, and for the
// given project) considering only reservations whose timeslot is active at the
// supplied instant. Split out for deterministic testing of timeslot windows.
func capacityReservationTotalsAt(settings SystemSettings, projectID string, now time.Time) (int, int) {
	normalizedProjectID := normalizeProjectID(strings.TrimSpace(projectID))
	totalReserved := 0
	projectReserved := 0
	for _, reservation := range normalizeCapacityReservations(settings.CapacityPlanning.Reservations) {
		if strings.TrimSpace(reservation.PoolID) != "" {
			if normalizedProjectID != "" && reservation.ProjectID == normalizedProjectID && reservation.ReservedGenerators > 0 && reservationActiveAt(reservation, now) {
				projectReserved = saturatingAddNonNegative(projectReserved, reservation.ReservedGenerators)
			}
			continue
		}
		if reservation.ReservedGenerators < 0 || !reservationActiveAt(reservation, now) {
			continue
		}
		totalReserved = saturatingAddNonNegative(totalReserved, reservation.ReservedGenerators)
		if normalizedProjectID != "" && reservation.ProjectID == normalizedProjectID {
			projectReserved = saturatingAddNonNegative(projectReserved, reservation.ReservedGenerators)
		}
	}
	return totalReserved, projectReserved
}

// poolCapacityReservationTotalsAt mirrors capacityReservationTotalsAt but only for
// settings reservations scoped to a specific fleet pool — returning the total
// reserved on that pool and the slice reserved for the given project.
func poolCapacityReservationTotalsAt(settings SystemSettings, projectID, poolID string, now time.Time) (int, int) {
	normalizedProjectID := normalizeProjectID(strings.TrimSpace(projectID))
	poolID = strings.TrimSpace(poolID)
	totalReserved := 0
	projectReserved := 0
	for _, reservation := range normalizeCapacityReservations(settings.CapacityPlanning.Reservations) {
		if strings.TrimSpace(reservation.PoolID) != poolID || poolID == "" {
			continue
		}
		if reservation.ReservedGenerators < 0 || !reservationActiveAt(reservation, now) {
			continue
		}
		totalReserved = saturatingAddNonNegative(totalReserved, reservation.ReservedGenerators)
		if normalizedProjectID != "" && reservation.ProjectID == normalizedProjectID {
			projectReserved = saturatingAddNonNegative(projectReserved, reservation.ReservedGenerators)
		}
	}
	return totalReserved, projectReserved
}

var minInt = importreview.MinInt

func calculateScenarioComplexity(groups []TestGroup, runtimeSettings *RuntimeSettingsOverride) (float64, []string) {
	score := 1.0
	unknownProtocol := false

	for _, group := range groups {
		scriptScore := 1.0
		protocol := canonicalCapacityProtocol(group)
		switch protocol {
		case "http", "grpc", "websocket", "soap", "java_http", "jms", "browser", capacityClassHTTP3:
			scriptScore += 0
		case "":
			unknownProtocol = true
			scriptScore += 0.15
		default:
			unknownProtocol = true
			scriptScore += 0.15
		}

		if group.script != nil {
			scriptScore += math.Min(float64(len(group.script.Actions))*0.04, 0.6)
			scriptScore += math.Min(float64(len(group.script.Init)+len(group.script.Teardown))*0.02, 0.2)
			scriptScore += countActionComplexity(group.script.Actions)
			effectiveRuntimeSettings := mergeRuntimeSettings(runtimeSettings, group.RuntimeSettings)
			scriptScore += runtimeOverheadScore(group.script.Config, effectiveRuntimeSettings)
		}
		if group.Initialization == "at_once" {
			scriptScore += 0.08
		}
		score += float64(group.VUsers) * scriptScore
	}

	weightedScore := score / float64(totalScenarioVUsers(groups))
	warnings := make([]string, 0, 2)
	if unknownProtocol {
		warnings = append(warnings, "Unknown protocol detected; the advisor applied conservative per-VUser defaults.")
	}
	return weightedScore, warnings
}

func totalScenarioVUsers(groups []TestGroup) int {
	total := 0
	for _, group := range groups {
		total = saturatingAddNonNegative(total, group.VUsers)
	}
	if total < 1 {
		return 1
	}
	return total
}

func countActionComplexity(actions []dsl.Action) float64 {
	var score float64
	for _, action := range actions {
		score += math.Min(float64(len(action.Assertions))*0.02, 0.12)
		score += math.Min(float64(len(action.Extractors))*0.025, 0.15)
		if len(action.Body) > 0 {
			score += 0.06
		}
		if len(action.Headers) > 6 {
			score += 0.02
		}
		if action.TimeoutMs > 0 {
			score += 0.01
		}
		if !action.ThinkTime.Ignore && action.ThinkTime.Type != "" {
			score -= 0.02
		}
	}
	return score
}

func runtimeOverheadScore(config dsl.ScriptConfig, runtimeSettings *RuntimeSettingsOverride) float64 {
	if runtimeSettings != nil && len(runtimeSettings.OverrideFields) > 0 {
		// A partial override carries zero values for every unlisted sibling,
		// so apply it the way execution does rather than reading its sections
		// as whole-section replacements.
		config = capacityPartialOverrideScript(&dsl.Script{Config: config}, runtimeSettings).Config
		runtimeSettings = nil
	}
	snapshotOnError := config.ErrorHandling.SnapshotOnError
	logLevel := config.Log.Level
	autoTransactions := config.RunLogic.AutoTransactions
	pacing := config.Pacing
	thinkTime := config.ThinkTime

	if runtimeSettings != nil {
		if runtimeSettings.ErrorHandling != nil {
			snapshotOnError = runtimeSettings.ErrorHandling.SnapshotOnError
		}
		if runtimeSettings.Log != nil {
			logLevel = runtimeSettings.Log.Level
		} else if runtimeSettings.LogLevel != "" {
			logLevel = runtimeSettings.LogLevel
		}
		if runtimeSettings.RunLogic != nil {
			autoTransactions = runtimeSettings.RunLogic.AutoTransactions
		} else if runtimeSettings.AutoTransactions != "" {
			autoTransactions = runtimeSettings.AutoTransactions
		}
		if runtimeSettings.Pacing != nil {
			pacing = *runtimeSettings.Pacing
		}
		if runtimeSettings.ThinkTime != nil {
			thinkTime = *runtimeSettings.ThinkTime
		}
	}

	score := 0.0
	if snapshotOnError {
		score += 0.05
	}
	if strings.EqualFold(logLevel, "extended") {
		score += 0.07
	}
	if strings.EqualFold(autoTransactions, "per_action") {
		score += 0.03
	}
	if pacing.Type != "" && pacing.Type != "none" {
		score -= 0.04
	}
	if thinkTime.Type != "" && !thinkTime.Ignore {
		score -= 0.03
	}
	return score
}

func classifyCapacityWorkload(groups []TestGroup, runtimeSettings *RuntimeSettingsOverride) capacityWorkloadProfile {
	profile := capacityWorkloadProfile{Class: "http"}
	protocolVUsers := make(map[string]int)
	for _, group := range groups {
		if isBrowserCapacityGroup(group) {
			profile.BrowserVUsers += group.VUsers
			profile.Class = "browser"
			deviceName := browserDeviceProfileForCapacity(group, runtimeSettings)
			device, ok := browserprotocol.LookupDevice(deviceName)
			if !ok {
				if strings.TrimSpace(deviceName) != "" {
					profile.Warnings = append(profile.Warnings, "Browser capacity advisor could not resolve the configured device profile; using conservative mobile browser density.")
				}
				profile = mergeBrowserCapacityProfile(profile, browserCapacityProfileForTier("unknown"))
				continue
			}
			profile = mergeBrowserCapacityProfile(profile, browserCapacityProfileForTier(device.DeviceTier))
			continue
		}
		protocol := capacityClassForGroup(group, runtimeSettings)
		if protocol == "" {
			protocol = "unknown"
		}
		protocolVUsers[protocol] += group.VUsers
	}
	profile.ProtocolDensities = protocolDensityEnvelopesForVUsers(protocolVUsers)
	if protocolVUsers[capacityClassHTTP3] > 0 {
		profile.Warnings = append(profile.Warnings, "HTTP/3 groups use a conservative envelope: HTTP/3 density is not yet measured, and QUIC moves congestion control and encryption into the generator. Run a pilot before relying on this plan.")
	}
	if profile.BrowserVUsers == 0 {
		if len(profile.ProtocolDensities) == 1 {
			profile.Class = profile.ProtocolDensities[0].Protocol
		} else if len(profile.ProtocolDensities) > 1 {
			profile.Class = "mixed"
		}
		return profile
	}
	if len(profile.ProtocolDensities) > 0 {
		profile.Class = "mixed"
	}
	profile.Warnings = append(profile.Warnings, "Browser VUsers launch real browser runtimes; capacity guidance uses diagnostic canary density rather than HTTP goroutine density.")
	if profile.BrowserDeviceTierCeiling == 0 {
		profile = mergeBrowserCapacityProfile(profile, browserCapacityProfileForTier("unknown"))
	}
	profile.MaxBrowserVUsersPerGenerator = publishedBrowserDensityPerGenerator(profile.BrowserDeviceTierCeiling)
	return profile
}

// capacityClassHTTP3 is the capacity class of HTTP-family groups whose
// requests resolve to an HTTP/3 policy (3 or auto+h3). Its density is not
// measured yet, so it never reuses the HTTP design-target envelope.
const capacityClassHTTP3 = "http3"

// capacityClassForGroup is the group's protocol class, with HTTP-family
// groups that use HTTP/3 (after group and scenario runtime overrides, which
// replace config.http) in the http3 class.
func capacityClassForGroup(group TestGroup, runtimeSettings *RuntimeSettingsOverride) string {
	protocol := canonicalCapacityProtocol(group)
	switch protocol {
	case "http", "soap", "java_http":
	default:
		return protocol
	}
	if group.script == nil {
		return protocol
	}
	effective := *group.script
	switch {
	case (group.RuntimeSettings != nil && len(group.RuntimeSettings.OverrideFields) > 0) ||
		(runtimeSettings != nil && len(runtimeSettings.OverrideFields) > 0):
		effective = *capacityPartialOverrideScript(group.script, mergeRuntimeSettings(runtimeSettings, group.RuntimeSettings))
	case group.RuntimeSettings != nil && group.RuntimeSettings.HTTP != nil:
		effective.Config.HTTP = *group.RuntimeSettings.HTTP
	case runtimeSettings != nil && runtimeSettings.HTTP != nil:
		effective.Config.HTTP = *runtimeSettings.HTTP
	}
	if dsl.ScriptUsesHTTP3(&effective) {
		return capacityClassHTTP3
	}
	return protocol
}

// capacityPartialOverrideScript returns a copy of script with a partial
// (override_fields) runtime override applied through the execution path, so
// unlisted siblings keep the script's values. The input is never mutated; an
// override that does not apply leaves the estimate on the script's own config.
func capacityPartialOverrideScript(script *dsl.Script, overrides *RuntimeSettingsOverride) *dsl.Script {
	probe := *script
	if err := applyRuntimeOverrides(&probe, overrides); err != nil {
		return script
	}
	return &probe
}

func canonicalCapacityProtocol(group TestGroup) string {
	protocol := strings.ToLower(strings.TrimSpace(group.Protocol))
	if protocol == "" && group.script != nil {
		protocol = strings.ToLower(strings.TrimSpace(group.script.Protocol))
	}
	switch protocol {
	case "https", "http/1.1", "http/2", "http/3", "web_http", "web":
		return "http"
	case "java-http", "java_http", "java over http", "java-over-http":
		return "java_http"
	case "java_vuser", "java-vuser", "java vuser":
		return "java_vuser"
	case "jms", "jms-solace", "jms_solace", "solace", "ibm-mq", "ibm_mq", "mq", "jms-servicebus", "jms_servicebus", "servicebus", "service-bus", "azure-servicebus", "azure_servicebus", "azure service bus":
		return "jms"
	case "sapgui", "sap_gui", "sap-gui", "sap gui":
		return "sap_gui"
	case "ws", "websocket":
		return "websocket"
	default:
		return protocol
	}
}

func protocolDensityEnvelopesForVUsers(protocolVUsers map[string]int) []ProtocolDensityEnvelope {
	if len(protocolVUsers) == 0 {
		return nil
	}
	protocols := make([]string, 0, len(protocolVUsers))
	for protocol, vusers := range protocolVUsers {
		if vusers <= 0 {
			continue
		}
		protocols = append(protocols, protocol)
	}
	sort.Strings(protocols)
	out := make([]ProtocolDensityEnvelope, 0, len(protocols))
	for _, protocol := range protocols {
		envelope := protocolDensityEnvelope(protocol)
		envelope.VUsers = protocolVUsers[protocol]
		out = append(out, envelope)
	}
	return out
}

func protocolDensityEnvelope(protocol string) ProtocolDensityEnvelope {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "http":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "http", MaxVUsersPerGenerator: 10000, CPUCoresPerVUser: 0.00025, MemoryMBPerVUser: 0.35, NetworkMbpsPerVUser: 0.08, CompatibilityConfidence: "design_target"}, "http_10k_vusers_4vcpu_8gb")
	case "grpc":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "grpc", MaxVUsersPerGenerator: 12000, CPUCoresPerVUser: 0.00022, MemoryMBPerVUser: 0.30, NetworkMbpsPerVUser: 0.06, CompatibilityConfidence: "calibrated_model"}, "grpc_12k_unary_4vcpu_8gb")
	case "websocket":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "websocket", MaxVUsersPerGenerator: 6000, CPUCoresPerVUser: 0.00030, MemoryMBPerVUser: 0.50, NetworkMbpsPerVUser: 0.04, CompatibilityConfidence: "calibrated_model"}, "websocket_6k_idle_ping_4vcpu_8gb")
	case "soap":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "soap", MaxVUsersPerGenerator: 5000, CPUCoresPerVUser: 0.00040, MemoryMBPerVUser: 0.65, NetworkMbpsPerVUser: 0.12, CompatibilityConfidence: "calibrated_model"}, "soap_5k_xml_2kb_4vcpu_8gb")
	case "java_http":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "java_http", MaxVUsersPerGenerator: 7000, CPUCoresPerVUser: 0.00032, MemoryMBPerVUser: 0.45, NetworkMbpsPerVUser: 0.09, CompatibilityConfidence: "calibrated_model"}, "java_http_7k_client_runtime_4vcpu_8gb")
	case "java_vuser":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "java_vuser", MaxVUsersPerGenerator: 25, CPUCoresPerVUser: 0.02000, MemoryMBPerVUser: 96.0, NetworkMbpsPerVUser: 0.04, CompatibilityConfidence: "external_runner_required"}, "java_vuser_jvm_process_pool")
	case "jms":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "jms", MaxVUsersPerGenerator: 3000, CPUCoresPerVUser: 0.00050, MemoryMBPerVUser: 0.80, NetworkMbpsPerVUser: 0.05, CompatibilityConfidence: "calibrated_model"}, "jms_3k_session_send_4vcpu_8gb")
	case capacityClassHTTP3:
		// Unmeasured: the conservative envelope, not the HTTP design target,
		// until the matched HTTP/2 and HTTP/3 measurements are published.
		return ProtocolDensityEnvelope{Protocol: capacityClassHTTP3, MaxVUsersPerGenerator: 4000, CPUCoresPerVUser: 0.00045, MemoryMBPerVUser: 0.75, NetworkMbpsPerVUser: 0.10, CompatibilityConfidence: "unmeasured",
			BenchmarkProfile: "http3_unmeasured_conservative", BenchmarkEvidence: "docs/guides/HTTP3_AND_QUIC.md#network-egress-and-udp-buffers", CalibrationSource: "conservative_default"}
	case "sap_gui":
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "sap_gui", MaxVUsersPerGenerator: 25, CPUCoresPerVUser: 0.02000, MemoryMBPerVUser: 80.0, NetworkMbpsPerVUser: 0.02, CompatibilityConfidence: "external_runner_required"}, "sap_gui_desktop_session_capacity")
	default:
		return protocolDensityEnvelopeWithBenchmark(ProtocolDensityEnvelope{Protocol: "unknown", MaxVUsersPerGenerator: 4000, CPUCoresPerVUser: 0.00045, MemoryMBPerVUser: 0.75, NetworkMbpsPerVUser: 0.10, CompatibilityConfidence: "conservative"}, "unknown_conservative_4vcpu_8gb")
	}
}

func protocolDensityEnvelopeWithBenchmark(envelope ProtocolDensityEnvelope, profile string) ProtocolDensityEnvelope {
	envelope.BenchmarkProfile = profile
	envelope.BenchmarkEvidence = "docs/ENTERPRISE_FLEET_AND_CAPACITY.md#protocol-density-envelopes"
	envelope.CalibrationSource = "apexload_benchmark_catalog"
	envelope.CalibratedAt = "2026-05-18"
	return envelope
}

func isBrowserCapacityGroup(group TestGroup) bool {
	if strings.EqualFold(strings.TrimSpace(group.Protocol), "browser") {
		return true
	}
	if group.script == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(group.script.Protocol), "browser") {
		return true
	}
	return strings.TrimSpace(group.script.Config.Browser.Engine) != "" || strings.TrimSpace(group.script.Config.Browser.DeviceProfile) != ""
}

// browserDeviceProfileForCapacity resolves the device a browser group runs
// with the way execution does: the scenario-root and group rows merge, then
// apply onto the script, so a browser_config section (v1 or partial) wins over
// the compact browser alias exactly as applyRuntimeOverrides decides.
func browserDeviceProfileForCapacity(group TestGroup, runtimeSettings *RuntimeSettingsOverride) string {
	merged := mergeRuntimeSettings(runtimeSettings, group.RuntimeSettings)
	if group.script != nil {
		return strings.TrimSpace(capacityPartialOverrideScript(group.script, merged).Config.Browser.DeviceProfile)
	}
	if merged == nil {
		return ""
	}
	if merged.BrowserConfig != nil {
		return strings.TrimSpace(merged.BrowserConfig.DeviceProfile)
	}
	if merged.Browser != nil {
		return strings.TrimSpace(merged.Browser.DeviceProfile)
	}
	return ""
}

const (
	// browserTargetRSSBytes is the published 250 MB (decimal) per-VUser browser
	// memory acceptance target in BrowserBenchmarkAcceptance.
	browserTargetRSSBytes = 250_000_000
	bytesPerBinaryMiB     = 1 << 20
)

// browserDecimalMBToMiB converts a decimal MB budget (N * 1,000,000 bytes) into
// the binary MiB units used by Generator.MemoryMB (8192 MiB = 8 GiB), removing
// any 1000^2 vs 1024^2 mixing when sizing browser VUsers against generator RAM.
func browserDecimalMBToMiB(decimalMB float64) float64 {
	return (decimalMB * 1_000_000) / float64(bytesPerBinaryMiB)
}

// browserCapacityProfileForTier returns the per-device-tier resource footprint
// of a real browser VUser. BrowserDeviceTierCeiling is an internal engineering
// ceiling only: the published density envelope comes from
// publishedBrowserDensityPerGenerator, which is anchored on the diagnostic
// canary acceptance contract. Tier memory values are defined in decimal MB
// around browserTargetRSSBytes (250,000,000 bytes) and converted to binary MiB
// to match Generator.MemoryMB.
func browserCapacityProfileForTier(tier string) capacityWorkloadProfile {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "low":
		return capacityWorkloadProfile{BrowserDeviceTierCeiling: 40, BrowserMemoryMBPerVUser: browserDecimalMBToMiB(180), BrowserCPUCoresPerVUser: 0.055, BrowserNetworkMbpsPerVUser: 0.25}
	case "mid":
		return capacityWorkloadProfile{BrowserDeviceTierCeiling: 32, BrowserMemoryMBPerVUser: browserDecimalMBToMiB(220), BrowserCPUCoresPerVUser: 0.07, BrowserNetworkMbpsPerVUser: 0.35}
	case "high":
		return capacityWorkloadProfile{BrowserDeviceTierCeiling: 25, BrowserMemoryMBPerVUser: browserDecimalMBToMiB(260), BrowserCPUCoresPerVUser: 0.085, BrowserNetworkMbpsPerVUser: 0.45}
	default:
		return capacityWorkloadProfile{BrowserDeviceTierCeiling: 20, BrowserMemoryMBPerVUser: browserDecimalMBToMiB(280), BrowserCPUCoresPerVUser: 0.09, BrowserNetworkMbpsPerVUser: 0.5}
	}
}

// publishedBrowserDensityPerGenerator resolves the browser density the advisory
// publishes and sizes generators from. The release gate in
// buildBrowserDensityGovernance blocks any run above the diagnostic canary
// envelope, so sizing must use the same cap; the device-tier ceiling only binds
// when it is even tighter.
func publishedBrowserDensityPerGenerator(deviceTierCeiling int) int {
	maxCanary := browserDiagnosticCanaryEnvelope().MaximumClaimedVUsersPerGenerator
	if maxCanary <= 0 {
		maxCanary = 5
	}
	if deviceTierCeiling > 0 && deviceTierCeiling < maxCanary {
		return deviceTierCeiling
	}
	return maxCanary
}

func mergeBrowserCapacityProfile(left capacityWorkloadProfile, right capacityWorkloadProfile) capacityWorkloadProfile {
	if right.BrowserDeviceTierCeiling > 0 && (left.BrowserDeviceTierCeiling == 0 || right.BrowserDeviceTierCeiling < left.BrowserDeviceTierCeiling) {
		left.BrowserDeviceTierCeiling = right.BrowserDeviceTierCeiling
	}
	if right.BrowserMemoryMBPerVUser > left.BrowserMemoryMBPerVUser {
		left.BrowserMemoryMBPerVUser = right.BrowserMemoryMBPerVUser
	}
	if right.BrowserCPUCoresPerVUser > left.BrowserCPUCoresPerVUser {
		left.BrowserCPUCoresPerVUser = right.BrowserCPUCoresPerVUser
	}
	if right.BrowserNetworkMbpsPerVUser > left.BrowserNetworkMbpsPerVUser {
		left.BrowserNetworkMbpsPerVUser = right.BrowserNetworkMbpsPerVUser
	}
	return left
}

func estimateCapacityFootprint(complexityScore float64, workloadProfile capacityWorkloadProfile, totalVUsers int) (CapacityResourceEstimate, CapacityResourceEstimate) {
	total := CapacityResourceEstimate{}
	for _, density := range workloadProfile.ProtocolDensities {
		perProtocolVUser := protocolDensityFootprint(complexityScore, density)
		total.CPUCores += perProtocolVUser.CPUCores * float64(density.VUsers)
		total.MemoryMB += perProtocolVUser.MemoryMB * float64(density.VUsers)
		total.NetworkMbps += perProtocolVUser.NetworkMbps * float64(density.VUsers)
	}
	if workloadProfile.BrowserVUsers > 0 {
		browserPerVUser := estimatePerVUserFootprint(complexityScore, workloadProfile)
		total.CPUCores += browserPerVUser.CPUCores * float64(workloadProfile.BrowserVUsers)
		total.MemoryMB += browserPerVUser.MemoryMB * float64(workloadProfile.BrowserVUsers)
		total.NetworkMbps += browserPerVUser.NetworkMbps * float64(workloadProfile.BrowserVUsers)
	}
	if totalVUsers < 1 {
		totalVUsers = 1
	}
	if total.CPUCores == 0 && total.MemoryMB == 0 && total.NetworkMbps == 0 {
		perVUser := estimatePerVUserFootprint(complexityScore, workloadProfile)
		return perVUser, CapacityResourceEstimate{
			CPUCores:    perVUser.CPUCores * float64(totalVUsers),
			MemoryMB:    perVUser.MemoryMB * float64(totalVUsers),
			NetworkMbps: perVUser.NetworkMbps * float64(totalVUsers),
		}
	}
	return CapacityResourceEstimate{
		CPUCores:    total.CPUCores / float64(totalVUsers),
		MemoryMB:    total.MemoryMB / float64(totalVUsers),
		NetworkMbps: total.NetworkMbps / float64(totalVUsers),
	}, total
}

func protocolDensityFootprint(complexityScore float64, density ProtocolDensityEnvelope) CapacityResourceEstimate {
	if complexityScore < 0.7 {
		complexityScore = 0.7
	}
	return CapacityResourceEstimate{
		CPUCores:    math.Max(density.CPUCoresPerVUser, density.CPUCoresPerVUser*complexityScore),
		MemoryMB:    math.Max(density.MemoryMBPerVUser, density.MemoryMBPerVUser*complexityScore),
		NetworkMbps: math.Max(density.NetworkMbpsPerVUser, density.NetworkMbpsPerVUser*complexityScore),
	}
}

func estimatePerVUserFootprint(complexityScore float64, workloadProfile capacityWorkloadProfile) CapacityResourceEstimate {
	if complexityScore < 0.7 {
		complexityScore = 0.7
	}
	if workloadProfile.BrowserVUsers > 0 {
		return CapacityResourceEstimate{
			CPUCores:    math.Max(0.055, workloadProfile.BrowserCPUCoresPerVUser*complexityScore),
			MemoryMB:    math.Max(browserDecimalMBToMiB(180), workloadProfile.BrowserMemoryMBPerVUser),
			NetworkMbps: math.Max(0.25, workloadProfile.BrowserNetworkMbpsPerVUser),
		}
	}
	return CapacityResourceEstimate{
		CPUCores:    math.Max(0.00018, 0.00025*complexityScore),
		MemoryMB:    math.Max(0.20, 0.35*complexityScore),
		NetworkMbps: math.Max(0.02, 0.08*complexityScore),
	}
}

func cloneProtocolDensityEnvelopes(in []ProtocolDensityEnvelope) []ProtocolDensityEnvelope {
	if len(in) == 0 {
		return nil
	}
	return append([]ProtocolDensityEnvelope(nil), in...)
}

func estimateRequiredGenerators(total float64, usablePerGenerator float64) int {
	if usablePerGenerator <= 0 {
		return 0
	}
	return int(math.Ceil(total / usablePerGenerator))
}

func roundCapacityEstimate(in CapacityResourceEstimate) CapacityResourceEstimate {
	return CapacityResourceEstimate{
		CPUCores:    roundCapacityCPU(in.CPUCores),
		MemoryMB:    roundCapacityValue(in.MemoryMB),
		NetworkMbps: roundCapacityValue(in.NetworkMbps),
	}
}

func roundCapacityCPU(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func roundCapacityValue(v float64) float64 {
	return math.Round(v*100) / 100
}
