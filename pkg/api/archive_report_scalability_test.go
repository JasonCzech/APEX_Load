package api

import (
	"math"
	"testing"
	"time"
)

// auditedScalabilityLevels is a ten-stage stepped ramp shaped like the audited
// run: two groups, VUsers 2 to 20 in all, throughput flattening after 16 and
// the worst group's P95 crossing 800 ms at 8 VUsers for good.
func auditedScalabilityLevels() []RunArchiveLoadLevelSummary {
	throughput := []float64{7.7, 14.9, 22.9, 28.4, 33.6, 40.4, 48.7, 51.5, 51.4, 59.1}
	p95 := []float64{697, 739, 731, 810, 859, 853, 809, 890, 992, 987}
	var levels []RunArchiveLoadLevelSummary
	for stage := range throughput {
		for _, group := range []string{"orders", "search"} {
			level := RunArchiveLoadLevelSummary{Group: group, StageIndex: stage, TargetVUsers: stage + 1, Kind: "vusers", ConfiguredDuration: "3m", Throughput: throughput[stage] / 2, P95Ms: p95[stage] - 100, PercentileQuality: "approximate"}
			if group == "search" {
				level.P95Ms = p95[stage]
			}
			levels = append(levels, level)
		}
		levels = append(levels, RunArchiveLoadLevelSummary{Group: "__total__", StageIndex: -1, TargetVUsers: 2 * (stage + 1), Throughput: throughput[stage], P95Ms: p95[stage], PercentileQuality: "approximate"})
	}
	return levels
}

func TestScalabilityKneeAndSLACrossing(t *testing.T) {
	out := buildRunArchiveScalability(auditedScalabilityLevels(), nil, nil, 800)
	if out == nil || len(out.Points) != 10 || out.ThroughputBasis != scalabilityBasisTransactions || out.SLAMs != 800 {
		t.Fatalf("scalability = %+v", out)
	}
	for i, point := range out.Points {
		if point.VUsers != 2*(i+1) || point.StageIndex != i || point.P95Group != "search" || point.RampDown || point.Partial {
			t.Fatalf("point %d = %+v", i, point)
		}
	}
	if math.Abs(out.Points[7].Throughput-51.5) > 1e-9 || out.Points[3].P95Ms != 810 {
		t.Fatalf("points sum throughput and take the worst P95: %+v", out.Points)
	}
	if out.KneeAtVUsers == nil || *out.KneeAtVUsers != 18 || out.KneeLastGoodVUsers == nil || *out.KneeLastGoodVUsers != 16 {
		t.Fatalf("knee = %v, want between 16 and 18", out.KneeAtVUsers)
	}
	if out.KneeMarginalThroughput == nil || math.Abs(*out.KneeMarginalThroughput-1) > .01 || out.MedianMarginalThroughput == nil || math.Abs(*out.MedianMarginalThroughput-3.14) > .01 {
		t.Fatalf("marginal %v median %v", out.KneeMarginalThroughput, out.MedianMarginalThroughput)
	}
	if out.SLACrossedAtVUsers == nil || *out.SLACrossedAtVUsers != 8 {
		t.Fatalf("SLA crossed at %v, want 8", out.SLACrossedAtVUsers)
	}
	// No limit, no crossing; the knee does not depend on it.
	if unlimited := buildRunArchiveScalability(auditedScalabilityLevels(), nil, nil, 0); unlimited.SLACrossedAtVUsers != nil || unlimited.KneeAtVUsers == nil {
		t.Fatalf("unlimited = %+v", unlimited)
	}
	// Script-only throughput replaces each stage's recorded value when it
	// covers every stage.
	script := map[int]float64{}
	for _, level := range auditedScalabilityLevels() {
		if level.Group != "__total__" {
			script[level.StageIndex] += level.Throughput / 2
		}
	}
	scripted := buildRunArchiveScalability(auditedScalabilityLevels(), script, nil, 800)
	if scripted.ThroughputBasis != scalabilityBasisScript || math.Abs(scripted.Points[7].Throughput-25.75) > 1e-9 || scripted.KneeAtVUsers == nil || *scripted.KneeAtVUsers != 18 {
		t.Fatalf("script scalability = %+v", scripted)
	}
	delete(script, 0)
	if partial := buildRunArchiveScalability(auditedScalabilityLevels(), script, nil, 800); partial.ThroughputBasis != scalabilityBasisTransactions {
		t.Fatalf("an incomplete script split must not mix bases: %s", partial.ThroughputBasis)
	}
}

func TestScalabilityNoKneeUnderFourStages(t *testing.T) {
	var levels []RunArchiveLoadLevelSummary
	for _, level := range auditedScalabilityLevels() {
		if level.StageIndex >= 2 && level.StageIndex <= 4 {
			levels = append(levels, level)
		}
	}
	out := buildRunArchiveScalability(levels, nil, nil, 800)
	if out == nil || len(out.Points) != 3 {
		t.Fatalf("scalability = %+v", out)
	}
	if out.KneeAtVUsers != nil {
		t.Fatalf("knee %d from three stages", *out.KneeAtVUsers)
	}
	// The curve and the crossing do not need four stages.
	if out.SLACrossedAtVUsers == nil || *out.SLACrossedAtVUsers != 8 {
		t.Fatalf("SLA crossed at %v, want 8", out.SLACrossedAtVUsers)
	}
	if buildRunArchiveScalability(nil, nil, nil, 800) != nil {
		t.Fatal("no levels must give no curve")
	}
}

func TestScalabilityPartialStagesExcludedFromKnee(t *testing.T) {
	levels := auditedScalabilityLevels()
	for i := range levels {
		if levels[i].StageIndex == 7 {
			levels[i].Partial = true
		}
	}
	out := buildRunArchiveScalability(levels, nil, nil, 800)
	if !out.Points[7].Partial || out.Points[7].VUsers != 16 {
		t.Fatalf("partial stage = %+v", out.Points[7])
	}
	// Without the 16-VUser stage the flattening spans 14 to 18 and the next
	// stage scales again: no knee.
	if out.KneeAtVUsers != nil {
		t.Fatalf("knee at %d read a partial stage", *out.KneeAtVUsers)
	}
	// A partial stage over the limit does not start the crossing either.
	levels = auditedScalabilityLevels()
	for i := range levels {
		if levels[i].StageIndex == 3 && levels[i].Group == "search" {
			levels[i].Partial = true
		}
	}
	if out := buildRunArchiveScalability(levels, nil, nil, 800); out.SLACrossedAtVUsers == nil || *out.SLACrossedAtVUsers != 10 {
		t.Fatalf("SLA crossed at %v, want 10", out.SLACrossedAtVUsers)
	}
}

func TestScalabilityRampDownIgnored(t *testing.T) {
	levels := auditedScalabilityLevels()
	// Ramp back down to 2 VUsers: throughput falls and P95 recovers.
	for stage := 10; stage < 14; stage++ {
		vusers := 19 - stage
		for _, group := range []string{"orders", "search"} {
			levels = append(levels, RunArchiveLoadLevelSummary{Group: group, StageIndex: stage, TargetVUsers: vusers, Throughput: float64(vusers) * 2, P95Ms: 600, PercentileQuality: "approximate"})
		}
	}
	out := buildRunArchiveScalability(levels, nil, nil, 800)
	if len(out.Points) != 14 {
		t.Fatalf("points = %d", len(out.Points))
	}
	for i, point := range out.Points {
		if point.RampDown != (i >= 10) {
			t.Fatalf("point %d ramp-down = %v", i, point.RampDown)
		}
	}
	if out.KneeAtVUsers == nil || *out.KneeAtVUsers != 18 || out.KneeLastGoodVUsers == nil || *out.KneeLastGoodVUsers != 16 {
		t.Fatalf("knee = %v, want between 16 and 18", out.KneeAtVUsers)
	}
	if out.SLACrossedAtVUsers == nil || *out.SLACrossedAtVUsers != 8 {
		t.Fatalf("ramp-down under the limit must not undo the crossing: %v", out.SLACrossedAtVUsers)
	}
}

func TestScalabilitySLACrossingNeedsAStageUnderTheLimit(t *testing.T) {
	// Over the limit from the first stage: the limit was never crossed under
	// load.
	var levels []RunArchiveLoadLevelSummary
	for _, level := range auditedScalabilityLevels() {
		if level.StageIndex >= 6 {
			levels = append(levels, level)
		}
	}
	if out := buildRunArchiveScalability(levels, nil, nil, 800); out.SLACrossedAtVUsers != nil {
		t.Fatalf("crossing at %d without a stage under the limit", *out.SLACrossedAtVUsers)
	}
	// One stage at constant load over the limit: no crossing.
	single := []RunArchiveLoadLevelSummary{{Group: "orders", StageIndex: 0, TargetVUsers: 10, Throughput: 20, P95Ms: 1200, PercentileQuality: "approximate"}}
	if out := buildRunArchiveScalability(single, nil, nil, 800); out.SLACrossedAtVUsers != nil {
		t.Fatalf("single stage crossed at %d", *out.SLACrossedAtVUsers)
	}
}

func TestScalabilityPlateauAtPeakIsRampUp(t *testing.T) {
	levels := auditedScalabilityLevels()
	// Two more stages at the peak load, then one below it.
	for stage, vusers := range map[int]int{10: 10, 11: 10, 12: 5} {
		for _, group := range []string{"orders", "search"} {
			levels = append(levels, RunArchiveLoadLevelSummary{Group: group, StageIndex: stage, TargetVUsers: vusers, Throughput: 30, P95Ms: 990, PercentileQuality: "approximate"})
		}
	}
	out := buildRunArchiveScalability(levels, nil, nil, 800)
	for i, point := range out.Points {
		if point.RampDown != (i == 12) {
			t.Fatalf("point %d (%d VUsers) ramp-down = %v", i, point.VUsers, point.RampDown)
		}
	}
}

func TestScalabilityScriptThroughputFromSummaries(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	level := ActiveLoadLevel{Group: "orders", StageIndex: 0, TargetVUsers: 2, Duration: "3m"}
	var summaries []IntervalSummaryRecord
	for i := 0; i < 4; i++ {
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp: start.Add(time.Duration(i) * time.Second), SampleWindowSeconds: 1,
			LoadLevels: []ActiveLoadLevel{level, {Group: "__total__", StageIndex: -1, TargetVUsers: 2}},
			Transactions: map[string]*IntervalTransactionMetrics{
				"Inquire":      {Name: "Inquire", Count: 3, Errors: 1},
				"Inquire_POST": {Name: "Inquire_POST", Count: 3},
			},
		})
	}
	byTransaction := map[string]RunArchiveActionStats{"Inquire": {Origin: archiveTransactionOriginScript}, "Inquire_POST": {Origin: archiveTransactionOriginAutoRequest}}
	breakdown := map[string]map[string]RunArchiveGroupBreakdown{"transaction": {"orders": {Items: map[string]ArchiveMetricPopulation{"Inquire": {}, "Inquire_POST": {}}}}}
	rates := archiveScriptStageThroughput(summaries, byTransaction, breakdown)
	// Two successful script transactions a second; automatic rows left out.
	if len(rates) != 1 || math.Abs(rates[0]-2) > 1e-9 {
		t.Fatalf("rates = %v", rates)
	}
	byTransaction["Inquire"] = RunArchiveActionStats{}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, breakdown); rates != nil {
		t.Fatalf("unknown origins must not give a script split: %v", rates)
	}
	byTransaction["Inquire"] = RunArchiveActionStats{Origin: archiveTransactionOriginScript}

	// Two groups running the same script at the same stage: their script
	// transactions are summed for the stage.
	both := []ActiveLoadLevel{level, {Group: "search", StageIndex: 0, TargetVUsers: 2, Duration: "3m"}}
	for i := range summaries {
		summaries[i].LoadLevels = both
	}
	breakdown["transaction"]["search"] = RunArchiveGroupBreakdown{Items: map[string]ArchiveMetricPopulation{"Inquire": {}}}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, breakdown); len(rates) != 1 || math.Abs(rates[0]-2) > 1e-9 {
		t.Fatalf("shared script at one stage = %v", rates)
	}
	levels := []RunArchiveLoadLevelSummary{
		{Group: "orders", StageIndex: 0, TargetVUsers: 2, Throughput: 3, P95Ms: 500, PercentileQuality: "approximate"},
		{Group: "search", StageIndex: 0, TargetVUsers: 2, Throughput: 3, P95Ms: 600, PercentileQuality: "approximate"},
	}
	if out := buildRunArchiveScalability(levels, archiveScriptStageThroughput(summaries, byTransaction, breakdown), nil, 0); out.ThroughputBasis != scalabilityBasisScript || math.Abs(out.Points[0].Throughput-2) > 1e-9 || out.Points[0].VUsers != 4 {
		t.Fatalf("shared script curve = %+v", out)
	}
	// Groups at different stages at once with a shared script cannot be
	// attributed.
	summaries[0].LoadLevels = []ActiveLoadLevel{level, {Group: "search", StageIndex: 1, TargetVUsers: 4, Duration: "3m"}}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, breakdown); rates != nil {
		t.Fatalf("a script transaction in two groups at different stages must not be attributed: %v", rates)
	}
	// Once an aligned interval saw every stage, a mixed one is just skipped.
	summaries[3].LoadLevels = []ActiveLoadLevel{{Group: "orders", StageIndex: 1, TargetVUsers: 4}, {Group: "search", StageIndex: 1, TargetVUsers: 4}}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, breakdown); len(rates) != 2 || math.Abs(rates[0]-2) > 1e-9 || math.Abs(rates[1]-2) > 1e-9 {
		t.Fatalf("aligned intervals with one mixed interval = %v", rates)
	}
	summaries[3].LoadLevels = both
	// A group in warmup records transactions the interval cannot attribute:
	// the interval is skipped, not counted toward the other group's stage.
	warm := []ActiveLoadLevel{level, {Group: "search", StageIndex: 0, TargetVUsers: 2, Warmup: true}}
	for i := range summaries {
		summaries[i].LoadLevels = warm
	}
	summaries[0].Transactions["Inquire"] = &IntervalTransactionMetrics{Name: "Inquire", Count: 100}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, breakdown); rates != nil {
		t.Fatalf("warmup intervals counted: %v", rates)
	}
	// When the group in warmup runs its own script, which recorded nothing
	// in those intervals, the stage is counted from them.
	summaries[0].Transactions["Inquire"] = &IntervalTransactionMetrics{Name: "Inquire", Count: 3, Errors: 1}
	separate := map[string]map[string]RunArchiveGroupBreakdown{"transaction": {"orders": {Items: map[string]ArchiveMetricPopulation{"Inquire": {}}}, "search": {Items: map[string]ArchiveMetricPopulation{"Warm": {}}}}}
	byTransaction["Warm"] = RunArchiveActionStats{Origin: archiveTransactionOriginScript}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, separate); len(rates) != 1 || math.Abs(rates[0]-2) > 1e-9 {
		t.Fatalf("stage under another group's warmup = %v", rates)
	}
	// If it did record some, they cannot be told apart: not counted.
	summaries[1].Transactions["Warm"] = &IntervalTransactionMetrics{Name: "Warm", Count: 5}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, separate); len(rates) != 1 || math.Abs(rates[0]-2) > 1e-9 {
		t.Fatalf("warmup interval with the warming group's script counted: %v", rates)
	}
	// A script name with counts but no group in the breakdown could be the
	// warming group's: not counted either.
	summaries[1].Transactions["Warm"] = nil
	summaries[2].Transactions["Unmapped"] = &IntervalTransactionMetrics{Name: "Unmapped", Count: 4}
	byTransaction["Unmapped"] = RunArchiveActionStats{Origin: archiveTransactionOriginScript}
	if rates := archiveScriptStageThroughput(summaries, byTransaction, separate); len(rates) != 1 || math.Abs(rates[0]-2) > 1e-9 {
		t.Fatalf("unmapped script name counted: %v", rates)
	}
	delete(summaries[2].Transactions, "Unmapped")
	delete(byTransaction, "Unmapped")
	delete(summaries[1].Transactions, "Warm")
	delete(byTransaction, "Warm")
	for i := range summaries {
		summaries[i].LoadLevels = both
	}
	summaries[0].LoadLevels = []ActiveLoadLevel{level, {Group: "search", StageIndex: 1, TargetVUsers: 4, Duration: "3m"}}
	// With distinct scripts per group it can.
	breakdown["transaction"]["search"] = RunArchiveGroupBreakdown{Items: map[string]ArchiveMetricPopulation{"Search": {}}}
	byTransaction["Search"] = RunArchiveActionStats{Origin: archiveTransactionOriginScript}
	for i := range summaries {
		summaries[i].Transactions["Search"] = &IntervalTransactionMetrics{Name: "Search", Count: 1}
	}
	rates = archiveScriptStageThroughput(summaries, byTransaction, breakdown)
	if math.Abs(rates[0]-3) > 1e-9 || math.Abs(rates[1]-1) > 1e-9 {
		t.Fatalf("per-group stages = %v", rates)
	}
}

func TestScalabilityPartialMarkUsesActiveRuntimeSpan(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	full := ActiveLoadLevel{Group: "orders", StageIndex: 0, TargetVUsers: 2, Kind: "vusers", Duration: "10s"}
	short := ActiveLoadLevel{Group: "orders", StageIndex: 1, TargetVUsers: 4, Kind: "vusers", Duration: "10s"}
	var summaries []IntervalSummaryRecord
	add := func(runtime int, level ActiveLoadLevel) {
		seconds := float64(runtime)
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: start.Add(time.Duration(runtime) * time.Second), ActiveRuntimeSeconds: &seconds, SampleWindowSeconds: 1, LoadLevels: []ActiveLoadLevel{level}, Groups: map[string]*GroupLiveMetrics{"orders": {Name: "orders", Transactions: 1, TPS: 1}}})
	}
	// The first stage held its 10 seconds but two interval summaries are
	// missing; the second stopped after 5.
	for runtime := 1; runtime <= 10; runtime++ {
		if runtime != 4 && runtime != 5 {
			add(runtime, full)
		}
	}
	for runtime := 11; runtime <= 15; runtime++ {
		add(runtime, short)
	}
	levels := buildRunArchiveLoadLevelSummaries(summaries)
	if len(levels) != 2 || !levels[0].Partial || !levels[1].Partial {
		t.Fatalf("summed interval seconds mark both levels partial: %+v", levels)
	}
	out := buildRunArchiveScalability(levels, nil, archiveLoadLevelSpans(summaries), 0)
	if out.Points[0].Partial || !out.Points[1].Partial {
		t.Fatalf("points = %+v", out.Points)
	}
	// Without spans each level keeps its own mark.
	if out := buildRunArchiveScalability(levels, nil, nil, 0); !out.Points[0].Partial {
		t.Fatalf("points without spans = %+v", out.Points)
	}
}
