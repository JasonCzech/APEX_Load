package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

func scenarioMetricSLA(id string) analysis.MetricSLA {
	return analysis.MetricSLA{ID: id, Family: analysis.MetricSLAFamilyMonitor, Metric: "cpu_usage", Unit: "percent", Statistic: "max", Comparator: "lt", Threshold: 80, Severity: "fail", Enabled: true}
}

func TestCloneGoalConfigDeepCopiesMetricSLAs(t *testing.T) {
	threshold := 5.0
	original := &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{
		Overrides:  map[string]analysis.MetricSLAOverride{"d": {Threshold: &threshold}},
		Additional: []analysis.MetricSLA{scenarioMetricSLA("a")},
	}}
	original.MetricSLAs.Additional[0].Dimensions = map[string]string{"host": "x"}
	clone := cloneGoalConfig(original)
	*clone.MetricSLAs.Overrides["d"].Threshold = 9
	clone.MetricSLAs.Additional[0].Dimensions["host"] = "y"
	clone.MetricSLAs.Additional[0].Threshold = 1
	if *original.MetricSLAs.Overrides["d"].Threshold != 5 || original.MetricSLAs.Additional[0].Dimensions["host"] != "x" || original.MetricSLAs.Additional[0].Threshold != 80 {
		t.Fatal("cloneGoalConfig aliases metric SLAs")
	}
}

func TestHasGoalConfigMetricSLASemantics(t *testing.T) {
	off := true
	overridesOnly := &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Overrides: map[string]analysis.MetricSLAOverride{"d": {Disabled: &off}}}}
	if hasGoalConfig(overridesOnly) || hasReportAcceptanceCriteria(overridesOnly) {
		t.Fatal("a scenario that only overrides defaults must not count as having goals")
	}
	disabled := scenarioMetricSLA("a")
	disabled.Enabled = false
	if hasGoalConfig(&GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{disabled}}}) {
		t.Fatal("a disabled scenario SLA counted as a goal")
	}
	withAdditional := &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("a")}}}
	if !hasGoalConfig(withAdditional) {
		t.Fatal("an enabled scenario metric SLA is a goal")
	}
	if goalConfigHasExecutionControls(withAdditional) {
		t.Fatal("a metric SLA alone is not an execution control")
	}
	if hasLiveGoalConfig(withAdditional) {
		t.Fatal("metric SLAs are never live goals")
	}
	if hasReportAcceptanceCriteria(withAdditional) {
		t.Fatal("the report verdict counts metric SLAs through results, never the raw goal field")
	}
	if goalConfigHasArchiveIndependentSLA(withAdditional) {
		t.Fatal("metric SLAs depend on the archive")
	}
}

func TestScenarioMetricSLAValidation(t *testing.T) {
	base := func(layer *analysis.MetricSLAConfig) CreateTestRequest {
		return CreateTestRequest{GoalConfig: &GoalConfig{MetricSLAs: layer}}
	}
	if _, err := validateScenarioRequest(base(&analysis.MetricSLAConfig{
		Overrides:  map[string]analysis.MetricSLAOverride{"deleted-default": {}},
		Additional: []analysis.MetricSLA{scenarioMetricSLA("a")},
	})); err != nil {
		t.Fatalf("valid layer with an orphan override rejected: %v", err)
	}
	bad := scenarioMetricSLA("a")
	bad.Statistic = "p95"
	for name, layer := range map[string]*analysis.MetricSLAConfig{
		"bad statistic": {Additional: []analysis.MetricSLA{bad}},
		"duplicate id":  {Additional: []analysis.MetricSLA{scenarioMetricSLA("a"), scenarioMetricSLA("a")}},
	} {
		if _, err := validateScenarioRequest(base(layer)); err == nil || !strings.Contains(err.Error(), "metric_slas") {
			t.Fatalf("%s: %v", name, err)
		}
	}

	pinned := scenarioMetricSLA("pinned")
	pinned.SourceID = "src-1"
	goals := &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{pinned}}}
	if err := validateMetricSLAPinnedSources(&storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: "src-1"}}}, goals, nil); err != nil {
		t.Fatalf("attached pinned source rejected: %v", err)
	}
	if err := validateMetricSLAPinnedSources(&storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: "other"}}}, goals, nil); err == nil || !strings.Contains(err.Error(), "not attached") {
		t.Fatalf("unattached pinned source: %v", err)
	}
	if err := validateMetricSLAPinnedSources(nil, goals, nil); err == nil {
		t.Fatal("pinned source with no bindings accepted")
	}
	// A default created later under the same id shadows the scenario SLA, so
	// its pin no longer applies and must not block the run.
	shadowingDefault := []analysis.MetricSLA{{ID: "pinned", Enabled: true}}
	if err := validateMetricSLAPinnedSources(nil, goals, shadowingDefault); err != nil {
		t.Fatalf("shadowed pinned SLA blocked the run: %v", err)
	}
	if hasEnabledMonitorMetricSLA(goals, shadowingDefault) {
		t.Fatal("a shadowed monitor SLA still requires run monitoring")
	}
	pinned.Enabled = false
	if err := validateMetricSLAPinnedSources(nil, &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{pinned}}}, nil); err != nil {
		t.Fatalf("disabled pinned SLA must not block: %v", err)
	}

	latency := analysis.MetricSLA{ID: "lat", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "latency_ms", Unit: "ms", Statistic: "avg", Comparator: "lte", Threshold: 100, Severity: "fail", Enabled: true}
	if hasEnabledMonitorMetricSLA(&GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{latency}}}, nil) {
		t.Fatal("route latency SLAs need no run monitoring")
	}
	if !hasEnabledMonitorMetricSLA(&GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("m")}}}, nil) {
		t.Fatal("monitor SLA not detected")
	}
}

func TestCIGoalsCarryMetricSLAs(t *testing.T) {
	off := true
	overridesOnly := ciRunGoalsRequest{MetricSLAs: &analysis.MetricSLAConfig{Overrides: map[string]analysis.MetricSLAOverride{"d": {Disabled: &off}}}}
	if overridesOnly.evaluated() {
		t.Fatal("overrides alone are not explicit CI goals")
	}
	if config := overridesOnly.goalConfig(); config == nil || config.MetricSLAs == nil || config.MetricSLAs.Overrides["d"].Disabled == nil {
		t.Fatalf("overrides must still reach the test's goal config: %+v", config)
	}
	withAdditional := ciRunGoalsRequest{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("a")}}}
	if !withAdditional.evaluated() || withAdditional.goalConfig().MetricSLAs == nil {
		t.Fatal("an added metric SLA is an explicit CI goal and reaches the goal config")
	}
	if (ciRunGoalsRequest{}).goalConfig() != nil {
		t.Fatal("empty goals must stay nil")
	}
	bad := scenarioMetricSLA("a")
	bad.Comparator = "le"
	if err := validateCIGoals(ciRunGoalsRequest{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{bad}}}); err == nil || !strings.Contains(err.Error(), "goals.metric_slas") {
		t.Fatalf("invalid CI metric SLA: %v", err)
	}
}

func TestMetricSLAsAreNotExecutionControls(t *testing.T) {
	off := true
	metricOnly := &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Overrides: map[string]analysis.MetricSLAOverride{"d": {Disabled: &off}}}}
	if goalConfigHasExecutionControls(metricOnly) || goalConfigHasExecutionControls(nil) {
		t.Fatal("a metric-SLA-only goal config counted as goal-driven execution")
	}
	if !goalConfigHasExecutionControls(&GoalConfig{}) {
		t.Fatal("an empty non-nil goal config keeps its previous meaning")
	}
	p95 := 100.0
	if !goalConfigHasExecutionControls(&GoalConfig{P95LatencyMs: &p95, MetricSLAs: metricOnly.MetricSLAs}) {
		t.Fatal("a load goal beside metric SLAs must still count")
	}
	// Iteration termination accepts a metric-SLA-only goal config.
	req := CreateTestRequest{TerminationMode: "iterations", GoalConfig: metricOnly}
	if err := validateIterationRequest(req); err != nil {
		t.Fatalf("iteration run with metric SLAs rejected: %v", err)
	}
	req.GoalConfig = &GoalConfig{P95LatencyMs: &p95}
	if err := validateIterationRequest(req); err == nil {
		t.Fatal("iteration run with a load goal accepted")
	}
	// An enabled scenario metric SLA is a goal (spec WP1.6), so a
	// goal-oriented scenario may carry nothing else; overrides alone are not.
	goalOriented := CreateTestRequest{ScenarioMode: "goal_oriented", GoalConfig: &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("a")}}}}
	if mode, err := validateScenarioRequest(goalOriented); err != nil || mode != "goal_oriented" {
		t.Fatalf("goal-oriented scenario with a metric SLA: %q %v", mode, err)
	}
	disabled := true
	goalOriented.GoalConfig = &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Overrides: map[string]analysis.MetricSLAOverride{"d": {Disabled: &disabled}}}}
	if _, err := validateScenarioRequest(goalOriented); err == nil || !strings.Contains(err.Error(), "at least one goal") {
		t.Fatalf("goal-oriented scenario with only an override: %v", err)
	}
}

func TestCIRequireSLAAcceptsAddedMetricSLAsOnly(t *testing.T) {
	req := ciTestRunRequest()
	req.Goals.RequireSLA = true
	req.Goals.MetricSLAs = &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("a")}}
	if err := validateCIRunRequest(req, ciRunSourceTestPolicy(), ciTestScript("https://api.example.test")); err != nil {
		t.Fatalf("require_sla with an added metric SLA: %v", err)
	}
	off := true
	req.Goals.MetricSLAs = &analysis.MetricSLAConfig{Overrides: map[string]analysis.MetricSLAOverride{"d": {Disabled: &off}}}
	if err := validateCIRunRequest(req, ciRunSourceTestPolicy(), ciTestScript("https://api.example.test")); err == nil || !strings.Contains(err.Error(), "no SLA threshold") {
		t.Fatalf("require_sla with only overrides must be rejected: %v", err)
	}
}
