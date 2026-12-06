package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// attainmentRamp describes a stepped-ramp fixture: one group paced at 50
// iterations per second across 20 configured VUsers, climbing in equal steps.
type attainmentRamp struct {
	// group is the group's name; attainmentRampGroup when empty.
	group         string
	stageVUsers   []int
	stageSeconds  int
	windowSeconds int
	// delivered is the share of the stage's scaled pace the group delivers
	// once it has settled, by stage index; 1 when unset.
	delivered map[int]float64
	// settling is the share it delivers in the settling time after a step.
	settling float64
}

const (
	attainmentRampGroup  = "Browse"
	attainmentRampPace   = 50.0
	attainmentRampVUsers = 20
)

// attainmentWorkload is the frozen workload of groups that all run one
// arrival model, as a run's provenance records it.
func attainmentWorkload(arrivalModel string, levels []float64, groups ...string) *rca.WorkloadKey {
	key := &rca.WorkloadKey{Version: rca.WorkloadKeyVersion, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{}}
	unit := rca.LoadUnitVUsers
	if arrivalModel == rca.ArrivalOpen {
		unit = rca.LoadUnitTPS
	}
	for _, group := range groups {
		key.Groups[group] = rca.WorkloadGroup{ArrivalModel: arrivalModel, Unit: unit, Levels: levels}
	}
	return key
}

func attainmentRampManifest(testID string) RunArchiveManifest {
	return RunArchiveManifest{TestID: testID, Provenance: RunArchiveProvenance{
		Workload: attainmentWorkload(rca.ArrivalClosed, []float64{attainmentRampVUsers}, attainmentRampGroup),
		Groups: []TestGroup{{
			Name: attainmentRampGroup, VUsers: attainmentRampVUsers,
			Stages: []storage.LoadStage{{Type: "hold", Duration: "30s", TargetVUsers: 4}},
		}},
	}}
}

// summaries builds the ramp's interval summaries. Every interval carries the
// engine's own per-interval judgement against the full pace, which flags the
// low steps as missed however well they deliver.
func (ramp attainmentRamp) summaries(start time.Time) []IntervalSummaryRecord {
	group := ramp.group
	if group == "" {
		group = attainmentRampGroup
	}
	window := max(ramp.windowSeconds, 1)
	settle := max(5, 2*window)
	var summaries []IntervalSummaryRecord
	var completed float64
	at := start
	for stageIndex, vusers := range ramp.stageVUsers {
		stageStart := at
		level := ActiveLoadLevel{Group: group, StageIndex: stageIndex, Name: fmt.Sprintf("Step %d", stageIndex+1), TargetVUsers: vusers, Kind: "vusers", Duration: fmt.Sprintf("%ds", ramp.stageSeconds), StartedAt: stageStart}
		scaled := attainmentRampPace * float64(vusers) / attainmentRampVUsers
		for elapsed := 0; elapsed < ramp.stageSeconds; elapsed += window {
			share := 1.0
			if value, ok := ramp.delivered[stageIndex]; ok {
				share = value
			}
			if elapsed < settle {
				share = ramp.settling
			}
			rate := scaled * share
			completed += rate * float64(window)
			at = at.Add(time.Duration(window) * time.Second)
			iterations := int64(completed)
			// Two business transactions per iteration, as a script transaction
			// and its automatic per-request transaction record.
			tps := 2 * rate
			gap, missed := throughputGap(tps, attainmentRampPace)
			summary := IntervalSummaryRecord{
				Timestamp: at, TestID: "ramp", ActiveVUsers: int64(vusers), TPS: tps, TargetTPS: attainmentRampPace,
				ThroughputGapPct: gap, ThroughputTargetMissed: missed, CompletedIterations: iterations,
				LoadLevels: []ActiveLoadLevel{level},
				Groups: map[string]*GroupLiveMetrics{group: {
					Name: group, VUsers: vusers, TPS: tps, TargetTPS: attainmentRampPace,
					ThroughputGapPct: gap, ThroughputTargetMissed: missed, CompletedIterations: &iterations,
				}},
			}
			if ramp.windowSeconds > 0 {
				summary.SampleWindowSeconds = float64(ramp.windowSeconds)
			}
			summaries = append(summaries, summary)
		}
	}
	return summaries
}

func attainmentReport(t *testing.T, manifest RunArchiveManifest, summaries []IntervalSummaryRecord) *RunArchiveReport {
	t.Helper()
	report, err := buildRunArchiveReport(writeReportFixtureArchive(t, manifest, nil, summaries))
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func throughputFindings(report *RunArchiveReport) []ReportFinding {
	var findings []ReportFinding
	for _, finding := range deriveReportFindings(report) {
		if strings.HasPrefix(finding.Title, "Throughput") {
			findings = append(findings, finding)
		}
	}
	return findings
}

func throughputConcerns(report *RunArchiveReport) []string {
	var concerns []string
	for _, concern := range reportConditionalConcerns(report) {
		if strings.Contains(concern, "throughput") {
			concerns = append(concerns, concern)
		}
	}
	return concerns
}

func TestThroughputAttainmentScalesTargetByStage(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	ramp := attainmentRamp{stageVUsers: []int{4, 8, 12, 16, 20}, stageSeconds: 30, settling: 1}
	report := attainmentReport(t, attainmentRampManifest("ramp"), ramp.summaries(start))

	// The interval tally still compares every second with the full pace.
	if report.Overview.ThroughputMissedIntervals == 0 {
		t.Fatal("fixture: no interval is flagged against the full-load target")
	}
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil {
		t.Fatal("throughput_attainment missing on a staged, paced run")
	}
	if attainment.Basis != "stage_scaled_pace" || attainment.Unit != "iterations_per_second" {
		t.Fatalf("basis %q, unit %q", attainment.Basis, attainment.Unit)
	}
	if len(attainment.Stages) != 5 || attainment.MissedStages != 0 {
		t.Fatalf("stages = %+v, missed %d; want five stages, none missed", attainment.Stages, attainment.MissedStages)
	}
	for index, stage := range attainment.Stages {
		wantExpected := attainmentRampPace * float64(ramp.stageVUsers[index]) / attainmentRampVUsers
		if stage.Group != attainmentRampGroup || stage.StageIndex != index || stage.Name != fmt.Sprintf("Step %d", index+1) {
			t.Errorf("stage %d = %+v, want the group's stage in run order", index, stage)
		}
		// Iterations, not the doubled transaction rate, against the pace
		// scaled to the stage's share of the configured VUsers.
		if stage.Expected != wantExpected || stage.Achieved != wantExpected || stage.Missed {
			t.Errorf("stage %d expected %v, achieved %v, missed %v; want %v delivered in full", index, stage.Expected, stage.Achieved, stage.Missed, wantExpected)
		}
	}
	if findings := throughputFindings(report); len(findings) != 0 {
		t.Fatalf("findings = %+v, want none for a ramp that met its scaled pace", findings)
	}
	if concerns := throughputConcerns(report); len(concerns) != 0 {
		t.Fatalf("concerns = %v, want none", concerns)
	}
	if findings := agentThroughputFindings("ramp", report); len(findings) != 0 {
		t.Fatalf("agent findings = %+v, want none", findings)
	}

	// A stage above the configured VUsers is not expected to exceed the pace.
	over := attainmentRamp{stageVUsers: []int{20, 30}, stageSeconds: 30, settling: 1, delivered: map[int]float64{1: 20.0 / 30}}
	report = attainmentReport(t, attainmentRampManifest("ramp"), over.summaries(start))
	if attainment = report.Overview.ThroughputAttainment; attainment == nil || len(attainment.Stages) != 2 || attainment.Stages[1].Expected != attainmentRampPace || attainment.MissedStages != 0 {
		t.Fatalf("attainment = %+v, want the pace itself expected of a stage above the configured VUsers", attainment)
	}
}

func TestThroughputAttainmentSkipsSettlingIntervals(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name          string
		windowSeconds int
		wantIntervals int
	}{
		// One-second samples: the first five seconds of each stage settle.
		{"five seconds", 0, 25},
		// Five-second samples: two sample windows settle, so the interval that
		// starts five seconds into a stage is left out as well. A fixed
		// five-second rule would count it and find every stage short.
		{"two sample windows", 5, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Nothing is delivered while each step settles. Counted, those
			// intervals would put every stage more than 5% under its pace.
			ramp := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 40, windowSeconds: tc.windowSeconds, settling: 0}
			if tc.windowSeconds == 0 {
				ramp.stageSeconds = 30
			}
			report := attainmentReport(t, attainmentRampManifest("ramp"), ramp.summaries(start))
			attainment := report.Overview.ThroughputAttainment
			if attainment == nil || len(attainment.Stages) != 3 {
				t.Fatalf("attainment = %+v, want three stages", attainment)
			}
			for index, stage := range attainment.Stages {
				wantExpected := attainmentRampPace * float64(ramp.stageVUsers[index]) / attainmentRampVUsers
				if stage.Intervals != tc.wantIntervals {
					t.Errorf("stage %d counted %d intervals, want %d after settling", index, stage.Intervals, tc.wantIntervals)
				}
				if stage.Achieved != wantExpected || stage.Missed {
					t.Errorf("stage %d achieved %v (missed %v), want the settled rate %v", index, stage.Achieved, stage.Missed, wantExpected)
				}
			}
			if attainment.MissedStages != 0 || len(throughputFindings(report)) != 0 {
				t.Fatalf("missed stages %d, findings %+v; want none once settling is left out", attainment.MissedStages, throughputFindings(report))
			}
		})
	}
}

func TestThroughputAttainmentNamesMissedStages(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	// Steps 3 and 5 deliver 60% of their scaled pace; step 4 is 4% short,
	// inside the tolerance.
	ramp := attainmentRamp{stageVUsers: []int{4, 8, 12, 16, 20}, stageSeconds: 30, settling: 1, delivered: map[int]float64{2: 0.6, 3: 0.96, 4: 0.6}}
	report := attainmentReport(t, attainmentRampManifest("ramp"), ramp.summaries(start))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 5 {
		t.Fatalf("attainment = %+v, want five stages", attainment)
	}
	if attainment.MissedStages != 2 {
		t.Fatalf("missed stages = %d, want 2", attainment.MissedStages)
	}
	for index, stage := range attainment.Stages {
		if want := index == 2 || index == 4; stage.Missed != want {
			t.Errorf("stage %d missed = %v (achieved %v of %v), want %v", index, stage.Missed, stage.Achieved, stage.Expected, want)
		}
	}
	if got := attainment.Stages[2]; got.Expected != 30 || got.Achieved != 18 {
		t.Errorf("stage 3 = %v of %v, want 18 of 30", got.Achieved, got.Expected)
	}

	findings := throughputFindings(report)
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want one throughput finding", findings)
	}
	finding := findings[0]
	if finding.Title != "Throughput below target" || finding.Severity != "minor" {
		t.Fatalf("finding = %+v", finding)
	}
	for _, want := range []string{"2 of 5 stages", "Browse stage 3 (Step 3) delivered 18.0 of 30.0 iterations/s", "Browse stage 5 (Step 5) delivered 30.0 of 50.0 iterations/s"} {
		if !strings.Contains(finding.Observed, want) {
			t.Errorf("finding observed %q, want it to contain %q", finding.Observed, want)
		}
	}
	for _, unwanted := range []string{"intervals", "Step 4", "Step 1"} {
		if strings.Contains(finding.Observed, unwanted) {
			t.Errorf("finding observed %q, want no %q", finding.Observed, unwanted)
		}
	}
	concerns := throughputConcerns(report)
	if len(concerns) != 1 || !strings.Contains(concerns[0], "2 of 5 stages") || strings.Contains(concerns[0], "interval") {
		t.Fatalf("concerns = %v, want the missed stages, not the interval tally", concerns)
	}
	agent := agentThroughputFindings("ramp", report)
	if len(agent) != 1 || !strings.Contains(agent[0].Title, "2 of 5 stages") || !strings.Contains(agent[0].Title, "Browse stage 3") {
		t.Fatalf("agent findings = %+v, want the missed stages named", agent)
	}
	if agent[0].Metric == nil || agent[0].Metric.Observed == nil || *agent[0].Metric.Observed != 40 || len(agent[0].Sources) != 1 || agent[0].Sources[0] != "throughput_attainment" {
		t.Fatalf("agent finding metric = %+v, sources %v; want the worst stage's 40%% gap from throughput_attainment", agent[0].Metric, agent[0].Sources)
	}
	if agent[0].ID != agentFindingID(agentKindThroughputGap, "throughput") {
		t.Fatalf("agent finding ID = %q, want the throughput finding's stable ID", agent[0].ID)
	}

	// More missed stages than a finding names are counted, not listed.
	many := attainmentRamp{stageVUsers: []int{4, 8, 12, 16, 20}, stageSeconds: 30, settling: 1, delivered: map[int]float64{0: 0.5, 1: 0.5, 2: 0.5, 3: 0.5, 4: 0.5}}
	report = attainmentReport(t, attainmentRampManifest("ramp"), many.summaries(start))
	if findings = throughputFindings(report); len(findings) != 1 || !strings.Contains(findings[0].Observed, "5 of 5 stages") || !strings.Contains(findings[0].Observed, "and 2 more") || strings.Contains(findings[0].Observed, "Step 4") {
		t.Fatalf("findings = %+v, want three stages named and two counted", findings)
	}
}

func TestThroughputAttainmentLeavesGoalRunsAlone(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	ramp := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1, delivered: map[int]float64{1: 0.5}}
	manifest := attainmentRampManifest("goal")
	manifest.Provenance.ScenarioMode = "goal_oriented"
	report := attainmentReport(t, manifest, ramp.summaries(start))
	if report.Overview.ThroughputAttainment != nil {
		t.Fatalf("throughput_attainment = %+v on a goal run, want it omitted", report.Overview.ThroughputAttainment)
	}
	if report.Overview.GoalAttainment == nil {
		t.Fatal("goal_attainment missing on a goal run")
	}
	for _, finding := range throughputFindings(report) {
		if !strings.Contains(finding.Title, "goal") || strings.Contains(finding.Observed, "stage") {
			t.Fatalf("finding = %+v, want the goal's own windows judged", finding)
		}
	}
	for _, concern := range throughputConcerns(report) {
		if !strings.Contains(concern, "goal") {
			t.Fatalf("concern = %q, want the goal's own windows judged", concern)
		}
	}
}

func TestThroughputAttainmentFallsBackWithoutStageEvidence(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	ramp := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1}
	strip := func(edit func(*IntervalSummaryRecord)) []IntervalSummaryRecord {
		summaries := ramp.summaries(start)
		for index := range summaries {
			edit(&summaries[index])
		}
		return summaries
	}
	for _, tc := range []struct {
		name      string
		manifest  func() RunArchiveManifest
		summaries []IntervalSummaryRecord
	}{
		{"a staged run whose archive recorded no load levels", func() RunArchiveManifest { return attainmentRampManifest("ramp") },
			strip(func(summary *IntervalSummaryRecord) { summary.LoadLevels = nil })},
		{"no per-group iteration counts", func() RunArchiveManifest { return attainmentRampManifest("ramp") },
			strip(func(summary *IntervalSummaryRecord) { summary.Groups[attainmentRampGroup].CompletedIterations = nil })},
		{"an archive that froze no arrival model", func() RunArchiveManifest {
			// VUsers are load for a closed group and arrivals in flight for an
			// open one; without the model neither reading is safe.
			manifest := attainmentRampManifest("ramp")
			manifest.Provenance.Workload = nil
			return manifest
		}, ramp.summaries(start)},
		{"an archive merged from several generators", func() RunArchiveManifest {
			manifest := attainmentRampManifest("ramp")
			manifest.SourceCoverage = &RunArchiveSourceCoverage{Mode: "distributed", Sources: []RunArchiveSource{{Target: "gen-a", Collected: true}, {Target: "gen-b", Collected: true}}}
			return manifest
		}, ramp.summaries(start)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := attainmentReport(t, tc.manifest(), tc.summaries)
			if report.Overview.ThroughputAttainment != nil {
				t.Fatalf("throughput_attainment = %+v, want it omitted", report.Overview.ThroughputAttainment)
			}
			// Without the field the interval tally is the signal, as before.
			findings := throughputFindings(report)
			if len(findings) != 1 || !strings.Contains(findings[0].Observed, "intervals") {
				t.Fatalf("findings = %+v, want the interval tally", findings)
			}
		})
	}

	t.Run("a run without stages is one stage covering the run", func(t *testing.T) {
		manifest := attainmentRampManifest("flat")
		manifest.Provenance.Groups[0].Stages = nil
		flat := attainmentRamp{stageVUsers: []int{attainmentRampVUsers}, stageSeconds: 40, settling: 0, delivered: map[int]float64{0: 0.8}}
		summaries := flat.summaries(start)
		for index := range summaries {
			summaries[index].LoadLevels = nil
		}
		report := attainmentReport(t, manifest, summaries)
		attainment := report.Overview.ThroughputAttainment
		if attainment == nil || len(attainment.Stages) != 1 {
			t.Fatalf("attainment = %+v, want one stage", attainment)
		}
		stage := attainment.Stages[0]
		// The run's first five seconds settle like any level change.
		if stage.Group != attainmentRampGroup || stage.StageIndex != 0 || stage.Expected != attainmentRampPace || stage.Achieved != 40 || !stage.Missed || stage.Intervals != 35 {
			t.Fatalf("stage = %+v, want the whole run at 40 of 50 over 35 intervals", stage)
		}
	})
}

// attainmentTwoGroupSummaries lays a second group's summaries over the first's,
// interval by interval, as one run's.
func attainmentTwoGroupSummaries(t *testing.T, first, second []IntervalSummaryRecord) []IntervalSummaryRecord {
	t.Helper()
	if len(first) != len(second) {
		t.Fatalf("fixture: %d and %d summaries", len(first), len(second))
	}
	for index := range first {
		for name, metrics := range second[index].Groups {
			first[index].Groups[name] = metrics
		}
		first[index].LoadLevels = append(first[index].LoadLevels, second[index].LoadLevels...)
		first[index].ThroughputTargetMissed = first[index].ThroughputTargetMissed || second[index].ThroughputTargetMissed
	}
	return first
}

func attainmentTwoGroupManifest(testID string) RunArchiveManifest {
	manifest := attainmentRampManifest(testID)
	pay := manifest.Provenance.Groups[0]
	pay.Name = "Pay"
	manifest.Provenance.Groups = append(manifest.Provenance.Groups, pay)
	manifest.Provenance.Workload = attainmentWorkload(rca.ArrivalClosed, []float64{attainmentRampVUsers}, attainmentRampGroup, "Pay")
	return manifest
}

func TestThroughputAttainmentJudgesARampWhereItWas(t *testing.T) {
	// 20 configured VUsers paced at 80 iterations per second ramp up one VUser
	// a second for 20 seconds and then hold. share is how much of the pace of
	// the VUsers running each second the group delivers.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	const pace, vusersConfigured = 80.0, 20
	rampSummaries := func(share float64, levels bool) []IntervalSummaryRecord {
		var summaries []IntervalSummaryRecord
		var completed int64
		for second := 1; second <= 40; second++ {
			vusers, before := min(second, vusersConfigured), min(second-1, vusersConfigured)
			completed += int64(share * pace * float64(vusers+before) / 2 / vusersConfigured)
			iterations := completed
			summary := IntervalSummaryRecord{
				Timestamp: start.Add(time.Duration(second) * time.Second), TestID: "ramp", ActiveVUsers: int64(vusers), TargetTPS: pace,
				ThroughputTargetMissed: vusers < vusersConfigured, CompletedIterations: iterations,
				Groups: map[string]*GroupLiveMetrics{attainmentRampGroup: {Name: attainmentRampGroup, VUsers: vusers, TargetTPS: pace, CompletedIterations: &iterations}},
			}
			if levels {
				level := ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 0, Name: "Ramp", TargetVUsers: vusersConfigured, Kind: "vusers", Duration: "20s", StartedAt: start}
				if second > 20 {
					level = ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 1, Name: "Hold", TargetVUsers: vusersConfigured, Kind: "vusers", Duration: "20s", StartedAt: start.Add(20 * time.Second)}
				}
				summary.LoadLevels = []ActiveLoadLevel{level}
			}
			summaries = append(summaries, summary)
		}
		return summaries
	}
	closed := attainmentWorkload(rca.ArrivalClosed, []float64{vusersConfigured}, attainmentRampGroup)
	staged := func() RunArchiveManifest {
		return RunArchiveManifest{TestID: "ramp", Provenance: RunArchiveProvenance{Workload: closed, Groups: []TestGroup{{Name: attainmentRampGroup, VUsers: vusersConfigured, Stages: []storage.LoadStage{
			{Name: "Ramp", Type: "ramp_up", Duration: "20s", TargetVUsers: vusersConfigured},
			{Name: "Hold", Type: "hold", Duration: "20s", TargetVUsers: vusersConfigured},
		}}}}}
	}

	t.Run("a ramp stage that keeps pace with its VUsers", func(t *testing.T) {
		report := attainmentReport(t, staged(), rampSummaries(1, true))
		attainment := report.Overview.ThroughputAttainment
		if attainment == nil || len(attainment.Stages) != 2 || attainment.MissedStages != 0 {
			t.Fatalf("attainment = %+v, want the ramp and the hold, neither missed", attainment)
		}
		// Seconds 6 to 20 of the ramp ran 5.5 to 19.5 VUsers: 50 iterations
		// per second on average, not the 80 of the level the ramp ends at.
		if ramp := attainment.Stages[0]; ramp.Expected != 50 || ramp.Achieved != 50 || ramp.Intervals != 15 || ramp.Missed {
			t.Errorf("ramp stage = %+v, want 50 of 50 over 15 intervals", ramp)
		}
		if hold := attainment.Stages[1]; hold.Expected != pace || hold.Achieved != pace || hold.Intervals != 15 || hold.Missed {
			t.Errorf("hold stage = %+v, want the full pace over 15 intervals", hold)
		}
		if findings := throughputFindings(report); len(findings) != 0 {
			t.Fatalf("findings = %+v, want none for a ramp that kept pace", findings)
		}
	})

	t.Run("a ramp stage that falls behind its VUsers", func(t *testing.T) {
		report := attainmentReport(t, staged(), rampSummaries(0.5, true))
		attainment := report.Overview.ThroughputAttainment
		if attainment == nil || len(attainment.Stages) != 2 || attainment.MissedStages != 2 {
			t.Fatalf("attainment = %+v, want both stages missed", attainment)
		}
		if ramp := attainment.Stages[0]; ramp.Expected != 50 || ramp.Achieved != 25 || !ramp.Missed {
			t.Errorf("ramp stage = %+v, want 25 of 50", ramp)
		}
	})

	t.Run("a group-level ramp_up on a group without stages", func(t *testing.T) {
		manifest := RunArchiveManifest{TestID: "ramp", Provenance: RunArchiveProvenance{Workload: closed, Groups: []TestGroup{{Name: attainmentRampGroup, VUsers: vusersConfigured, RampUp: "20s"}}}}
		report := attainmentReport(t, manifest, rampSummaries(1, false))
		attainment := report.Overview.ThroughputAttainment
		if attainment == nil || len(attainment.Stages) != 1 {
			t.Fatalf("attainment = %+v, want one stage covering the run", attainment)
		}
		// 15 ramp seconds at 50 on average and 20 held seconds at 80.
		stage := attainment.Stages[0]
		if want := (15*50.0 + 20*pace) / 35; stage.Expected != want || stage.Achieved != want || stage.Intervals != 35 || stage.Missed {
			t.Fatalf("stage = %+v, want %v delivered in full over 35 intervals", stage, want)
		}
		if findings := throughputFindings(report); len(findings) != 0 {
			t.Fatalf("findings = %+v, want none for a ramp-up that kept pace", findings)
		}
	})
}

func TestThroughputAttainmentLeavesRateRampsUnjudged(t *testing.T) {
	// A rate-driven schedule: the arrival rate ramps to 50 per second over 30
	// seconds, then holds. The ramp's level carries only the rate it ends at.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	target := 50.0
	manifest := func(stages ...storage.LoadStage) RunArchiveManifest {
		return RunArchiveManifest{TestID: "rate", Provenance: RunArchiveProvenance{
			Workload: attainmentWorkload(rca.ArrivalOpen, []float64{target}, attainmentRampGroup),
			Groups:   []TestGroup{{Name: attainmentRampGroup, VUsers: 10, Stages: stages}},
		}}
	}
	rampStage := storage.LoadStage{Name: "Rate ramp", Type: "ramp_up", Duration: "30s", TargetTPS: &target}
	holdStage := storage.LoadStage{Name: "Rate hold", Type: "hold", Duration: "30s", TargetTPS: &target}
	summaries := func(seconds int) []IntervalSummaryRecord {
		var out []IntervalSummaryRecord
		var completed int64
		for second := 1; second <= seconds; second++ {
			level := ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 0, Name: "Rate ramp", TargetTPS: target, Kind: "tps", Duration: "30s", StartedAt: start}
			rate := int64(second) // well under the 50 the ramp ends at
			if second > 30 {
				level = ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 1, Name: "Rate hold", TargetTPS: target, Kind: "tps", Duration: "30s", StartedAt: start.Add(30 * time.Second)}
				rate = 50
			}
			completed += rate
			iterations := completed
			out = append(out, IntervalSummaryRecord{
				Timestamp: start.Add(time.Duration(second) * time.Second), TestID: "rate", ActiveVUsers: 10, TargetTPS: target,
				ThroughputTargetMissed: second <= 30, CompletedIterations: iterations, LoadLevels: []ActiveLoadLevel{level},
				Groups: map[string]*GroupLiveMetrics{attainmentRampGroup: {Name: attainmentRampGroup, VUsers: 10, TargetTPS: target, CompletedIterations: &iterations}},
			})
		}
		return out
	}

	report := attainmentReport(t, manifest(rampStage, holdStage), summaries(60))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 1 || attainment.MissedStages != 0 {
		t.Fatalf("attainment = %+v, want only the rate hold judged, and met", attainment)
	}
	if hold := attainment.Stages[0]; hold.StageIndex != 1 || hold.Expected != target || hold.Achieved != target || hold.Intervals != 25 {
		t.Fatalf("stage = %+v, want the hold at its own 50 per second", hold)
	}

	// Without a frozen arrival model the hold's rate could be a goal's, in
	// transactions: it is not judged.
	unfrozen := manifest(rampStage, holdStage)
	unfrozen.Provenance.Workload = nil
	if report = attainmentReport(t, unfrozen, summaries(60)); report.Overview.ThroughputAttainment != nil {
		t.Fatalf("throughput_attainment = %+v, want it omitted without an arrival model", report.Overview.ThroughputAttainment)
	}

	// With nothing but the ramp the group has no judged stage, and the
	// interval tally stays the signal.
	report = attainmentReport(t, manifest(rampStage), summaries(30))
	if report.Overview.ThroughputAttainment != nil {
		t.Fatalf("throughput_attainment = %+v, want it omitted for a rate ramp alone", report.Overview.ThroughputAttainment)
	}
	if findings := throughputFindings(report); len(findings) != 1 || !strings.Contains(findings[0].Observed, "intervals") {
		t.Fatalf("findings = %+v, want the interval tally", findings)
	}
}

func TestThroughputAttainmentNeedsEveryPacedGroupJudged(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	browse := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1}
	pay := attainmentRamp{group: "Pay", stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1}
	for _, tc := range []struct {
		name string
		edit func(*IntervalSummaryRecord)
	}{
		{"a group whose schedule ended and cleared its level", func(summary *IntervalSummaryRecord) {
			summary.LoadLevels = summary.LoadLevels[:1]
		}},
		{"a group without iteration counts", func(summary *IntervalSummaryRecord) {
			summary.Groups["Pay"].CompletedIterations = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			summaries := attainmentTwoGroupSummaries(t, browse.summaries(start), pay.summaries(start))
			for index := range summaries {
				tc.edit(&summaries[index])
			}
			report := attainmentReport(t, attainmentTwoGroupManifest("partial"), summaries)
			// Browse met its pace in every stage. Speaking for the run, it
			// would hide that Pay, which also has a pace, was never judged.
			if report.Overview.ThroughputAttainment != nil {
				t.Fatalf("throughput_attainment = %+v, want it omitted when a paced group has no judged stage", report.Overview.ThroughputAttainment)
			}
			if findings := throughputFindings(report); len(findings) != 1 || !strings.Contains(findings[0].Observed, "intervals") {
				t.Fatalf("findings = %+v, want the interval tally", findings)
			}
			if concerns := throughputConcerns(report); len(concerns) != 1 || !strings.Contains(concerns[0], "interval") {
				t.Fatalf("concerns = %v, want the interval tally", concerns)
			}
			if findings := agentThroughputFindings("partial", report); len(findings) != 1 || !strings.Contains(findings[0].Title, "intervals") {
				t.Fatalf("agent findings = %+v, want the interval tally", findings)
			}
		})
	}
}

func TestThroughputAttainmentTwoGroupsOneMisses(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	browse := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1}
	pay := attainmentRamp{group: "Pay", stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1, delivered: map[int]float64{1: 0.5}}
	report := attainmentReport(t, attainmentTwoGroupManifest("two-groups"), attainmentTwoGroupSummaries(t, browse.summaries(start), pay.summaries(start)))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 6 || attainment.MissedStages != 1 {
		t.Fatalf("attainment = %+v, want six stages with one missed", attainment)
	}
	for _, stage := range attainment.Stages {
		if want := stage.Group == "Pay" && stage.StageIndex == 1; stage.Missed != want {
			t.Errorf("%s stage %d missed = %v (%v of %v), want %v", stage.Group, stage.StageIndex, stage.Missed, stage.Achieved, stage.Expected, want)
		}
	}
	findings := throughputFindings(report)
	if len(findings) != 1 || !strings.Contains(findings[0].Observed, "1 of 6 stages: Pay stage 2 (Step 2) delivered 10.0 of 20.0 iterations/s") || strings.Contains(findings[0].Observed, attainmentRampGroup) {
		t.Fatalf("findings = %+v, want only Pay's second stage named", findings)
	}
}

func TestThroughputAttainmentMissesBelowNinetyFivePercent(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	// Step 1 delivers exactly 95% of its scaled pace (19 of 20), step 2 94%
	// (47 of 50).
	ramp := attainmentRamp{stageVUsers: []int{8, 20}, stageSeconds: 30, settling: 1, delivered: map[int]float64{0: 0.95, 1: 0.94}}
	report := attainmentReport(t, attainmentRampManifest("boundary"), ramp.summaries(start))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 2 {
		t.Fatalf("attainment = %+v, want two stages", attainment)
	}
	if at := attainment.Stages[0]; at.Expected != 20 || at.Achieved != 19 || at.Missed {
		t.Errorf("stage at 95%% = %+v, want 19 of 20 to pass", at)
	}
	if below := attainment.Stages[1]; below.Expected != 50 || below.Achieved != 47 || !below.Missed {
		t.Errorf("stage at 94%% = %+v, want 47 of 50 to miss", below)
	}
	if attainment.MissedStages != 1 {
		t.Errorf("missed stages = %d, want 1", attainment.MissedStages)
	}
}

func TestThroughputAttainmentDistrustsBrokenIterationCounts(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	// Two 30-second steps at 10 and 20 iterations per second, met in full.
	// Summary 45 is the 15th second of the second step.
	const broken = 44
	for _, tc := range []struct {
		name          string
		windowSeconds int
		edit          func([]IntervalSummaryRecord) []IntervalSummaryRecord
		wantIntervals int
	}{
		{"a counter that resets", 0, func(summaries []IntervalSummaryRecord) []IntervalSummaryRecord {
			// A generator restart: the total starts again from nothing and
			// never gets back to where it was.
			base := *summaries[broken-1].Groups[attainmentRampGroup].CompletedIterations
			for index := broken; index < len(summaries); index++ {
				*summaries[index].Groups[attainmentRampGroup].CompletedIterations -= base
			}
			return summaries
		}, 24},
		{"a counter that goes backwards once", 0, func(summaries []IntervalSummaryRecord) []IntervalSummaryRecord {
			// One summary reports a stale total. The jump back in the next
			// one is 120 iterations in a second if it is taken for a count.
			*summaries[broken].Groups[attainmentRampGroup].CompletedIterations -= 100
			return summaries
		}, 23},
		{"a dropped summary", 1, func(summaries []IntervalSummaryRecord) []IntervalSummaryRecord {
			// The next summary's total spans two seconds, its window one.
			return append(summaries[:broken], summaries[broken+1:]...)
		}, 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ramp := attainmentRamp{stageVUsers: []int{4, 8}, stageSeconds: 30, windowSeconds: tc.windowSeconds, settling: 1}
			report := attainmentReport(t, attainmentRampManifest("counts"), tc.edit(ramp.summaries(start)))
			attainment := report.Overview.ThroughputAttainment
			if attainment == nil || len(attainment.Stages) != 2 || attainment.MissedStages != 0 {
				t.Fatalf("attainment = %+v, want both stages judged and met", attainment)
			}
			if first := attainment.Stages[0]; first.Achieved != 10 || first.Intervals != 25 {
				t.Errorf("first stage = %+v, want it untouched", first)
			}
			// The broken intervals are left out; the rest still average the
			// rate the group really delivered.
			if second := attainment.Stages[1]; second.Expected != 20 || second.Achieved != 20 || second.Intervals != tc.wantIntervals {
				t.Errorf("second stage = %+v, want 20 of 20 over %d intervals", second, tc.wantIntervals)
			}
		})
	}
}

// attainmentSeries builds one-second summaries for one group from each
// second's VUsers, completed iterations and load level.
func attainmentSeries(start time.Time, group string, pace float64, seconds int, each func(second int) (vusers int, iterations int64, level *ActiveLoadLevel)) []IntervalSummaryRecord {
	var summaries []IntervalSummaryRecord
	var completed int64
	for second := 1; second <= seconds; second++ {
		vusers, iterations, level := each(second)
		completed += iterations
		total := completed
		summary := IntervalSummaryRecord{
			Timestamp: start.Add(time.Duration(second) * time.Second), TestID: "series", ActiveVUsers: int64(vusers), TargetTPS: pace,
			ThroughputTargetMissed: float64(iterations) < pace, CompletedIterations: total,
			Groups: map[string]*GroupLiveMetrics{group: {Name: group, VUsers: vusers, TargetTPS: pace, CompletedIterations: &total}},
		}
		if level != nil {
			summary.LoadLevels = []ActiveLoadLevel{*level}
		}
		summaries = append(summaries, summary)
	}
	return summaries
}

func TestThroughputAttainmentNeverScalesOpenGroupsByVUsers(t *testing.T) {
	// An open group offers 50 arrivals a second. Its 100 configured VUsers are
	// a ceiling on arrivals in flight; with fast iterations about 10 are in
	// flight, which says nothing of the load offered.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	const pace, inFlight = 50.0, 10
	open := func(levels []float64, stages ...storage.LoadStage) RunArchiveManifest {
		return RunArchiveManifest{TestID: "open", Provenance: RunArchiveProvenance{
			Workload: attainmentWorkload(rca.ArrivalOpen, levels, attainmentRampGroup),
			Groups:   []TestGroup{{Name: attainmentRampGroup, VUsers: 100, Stages: stages}},
		}}
	}
	hold := storage.LoadStage{Name: "Hold", Type: "hold", Duration: "40s", TargetVUsers: 100}
	level := &ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 0, Name: "Hold", TargetVUsers: 100, Kind: "vusers", Duration: "40s", StartedAt: start}
	series := func(rate int64, level *ActiveLoadLevel) []IntervalSummaryRecord {
		return attainmentSeries(start, attainmentRampGroup, pace, 40, func(int) (int, int64, *ActiveLoadLevel) {
			return inFlight, rate, level
		})
	}

	rate := pace
	rateHold := storage.LoadStage{Name: "Hold", Type: "hold", Duration: "40s", TargetTPS: &rate}
	rateLevel := &ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 0, Name: "Hold", TargetTPS: pace, Kind: "tps", Duration: "40s", StartedAt: start}

	t.Run("a hold that carries its own rate", func(t *testing.T) {
		for _, delivered := range []struct {
			rate   int64
			missed bool
		}{{50, false}, {25, true}} {
			report := attainmentReport(t, open([]float64{pace}, rateHold), series(delivered.rate, rateLevel))
			attainment := report.Overview.ThroughputAttainment
			if attainment == nil || len(attainment.Stages) != 1 {
				t.Fatalf("attainment = %+v, want one stage", attainment)
			}
			// The rate itself, not the 5 per second that 10 of 100 VUsers
			// would make of it.
			if stage := attainment.Stages[0]; stage.Expected != pace || stage.Achieved != float64(delivered.rate) || stage.Missed != delivered.missed || stage.Intervals != 35 {
				t.Fatalf("delivering %d: stage = %+v, want %d of %v, missed %v", delivered.rate, stage, delivered.rate, pace, delivered.missed)
			}
			if findings := throughputFindings(report); (len(findings) == 1) != delivered.missed {
				t.Fatalf("delivering %d: findings = %+v", delivered.rate, findings)
			}
		}
	})

	for _, tc := range []struct {
		name     string
		manifest RunArchiveManifest
		level    *ActiveLoadLevel
	}{
		// Its script may ramp the rate in stages of its own, which the
		// archive does not record: there is no level to hold it to.
		{"a group without stages", open([]float64{pace}), nil},
		// A hold at a VUser level carries no rate: it runs whatever rate the
		// schedule before it, or the script, left it at.
		{"a hold at a VUser level", open([]float64{pace}, hold), level},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := attainmentReport(t, tc.manifest, series(25, tc.level))
			if report.Overview.ThroughputAttainment != nil {
				t.Fatalf("throughput_attainment = %+v, want it omitted", report.Overview.ThroughputAttainment)
			}
			// Never scaled down to its VUsers and passed: the interval tally
			// still speaks for the run.
			if findings := throughputFindings(report); len(findings) != 1 || !strings.Contains(findings[0].Observed, "intervals") {
				t.Fatalf("findings = %+v, want the interval tally", findings)
			}
		})
	}
}

func TestThroughputAttainmentLeavesAnOpenRateRampDownUnjudged(t *testing.T) {
	// A rate-driven schedule ramps to 50 arrivals a second, holds there, and
	// ramps down to nothing. The ramp-down sets no rate of its own, so its
	// level reads as a VUser level, and the workload plans the one rate.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	target := 50.0
	manifest := RunArchiveManifest{TestID: "rate", Provenance: RunArchiveProvenance{
		Workload: attainmentWorkload(rca.ArrivalOpen, []float64{target}, attainmentRampGroup),
		Groups: []TestGroup{{Name: attainmentRampGroup, VUsers: 100, Stages: []storage.LoadStage{
			{Name: "Up", Type: "ramp_up", Duration: "20s", TargetTPS: &target},
			{Name: "Hold", Type: "hold", Duration: "20s", TargetTPS: &target},
			{Name: "Down", Type: "ramp_down", Duration: "20s"},
		}}},
	}}
	report := attainmentReport(t, manifest, attainmentSeries(start, attainmentRampGroup, target, 60, func(second int) (int, int64, *ActiveLoadLevel) {
		switch {
		case second <= 20:
			return 10, int64(second) * 5 / 2, &ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 0, Name: "Up", TargetTPS: target, Kind: "tps", Duration: "20s", StartedAt: start}
		case second <= 40:
			return 10, 50, &ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 1, Name: "Hold", TargetTPS: target, Kind: "tps", Duration: "20s", StartedAt: start.Add(20 * time.Second)}
		}
		return 10, int64(60-second) * 5 / 2, &ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 2, Name: "Down", Kind: "vusers", Duration: "20s", StartedAt: start.Add(40 * time.Second)}
	}))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 1 || attainment.MissedStages != 0 {
		t.Fatalf("attainment = %+v, want only the hold judged, and met", attainment)
	}
	// The ramp-down averages about half the pace; held to the pace it would
	// be reported as a miss.
	if hold := attainment.Stages[0]; hold.StageIndex != 1 || hold.Expected != target || hold.Achieved != target || hold.Intervals != 15 {
		t.Fatalf("stage = %+v, want the hold at 50 of 50 over 15 intervals", hold)
	}
	if findings := throughputFindings(report); len(findings) != 0 {
		t.Fatalf("findings = %+v, want none", findings)
	}
}

func TestThroughputAttainmentReadsTheArrivalModelFrozenAtStart(t *testing.T) {
	// Final provenance rebuilt without the compiled scripts (after a recovery,
	// say) records every group's arrival model as unknown. The workload
	// frozen at Start still knows it.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	ramp := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1, delivered: map[int]float64{1: 0.5}}
	manifest := attainmentRampManifest("recovered")
	initial := manifest.Provenance
	manifest.InitialProvenance = &initial
	manifest.Provenance.Workload = attainmentWorkload(rca.ArrivalUnknown, []float64{}, attainmentRampGroup)
	report := attainmentReport(t, manifest, ramp.summaries(start))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 3 || attainment.MissedStages != 1 || !attainment.Stages[1].Missed {
		t.Fatalf("attainment = %+v, want the closed stepped run judged from its initial provenance", attainment)
	}

	// An initial workload that does not know the group leaves it to the
	// final one.
	manifest = attainmentRampManifest("fallback")
	manifest.InitialProvenance = &RunArchiveProvenance{Workload: attainmentWorkload(rca.ArrivalUnknown, []float64{}, attainmentRampGroup)}
	if report = attainmentReport(t, manifest, ramp.summaries(start)); report.Overview.ThroughputAttainment == nil {
		t.Fatal("throughput_attainment missing when only the final provenance knows the arrival model")
	}

	// Neither knows it: the run is not judged.
	manifest.Provenance.Workload = attainmentWorkload(rca.ArrivalUnknown, []float64{}, attainmentRampGroup)
	if report = attainmentReport(t, manifest, ramp.summaries(start)); report.Overview.ThroughputAttainment != nil {
		t.Fatalf("throughput_attainment = %+v, want it omitted when no provenance knows the arrival model", report.Overview.ThroughputAttainment)
	}
}

func TestThroughputAttainmentWaitsOutARecordedStartOffset(t *testing.T) {
	// A source that does not report active VUsers records the configured
	// count from the first summary, so the group seems to run through its
	// 20-second start offset, completing nothing.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	const pace, vusersConfigured = 50.0, 20
	manifest := RunArchiveManifest{TestID: "offset", Provenance: RunArchiveProvenance{
		StartedAt: &start,
		Workload:  attainmentWorkload(rca.ArrivalClosed, []float64{vusersConfigured}, attainmentRampGroup),
		Groups:    []TestGroup{{Name: attainmentRampGroup, VUsers: vusersConfigured, StartOffset: "20s"}},
	}}
	report := attainmentReport(t, manifest, attainmentSeries(start, attainmentRampGroup, pace, 60, func(second int) (int, int64, *ActiveLoadLevel) {
		if second <= 20 {
			return vusersConfigured, 0, nil
		}
		return vusersConfigured, 50, nil
	}))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 1 {
		t.Fatalf("attainment = %+v, want one stage", attainment)
	}
	// From the end of the offset, less five seconds to settle.
	if stage := attainment.Stages[0]; stage.Expected != pace || stage.Achieved != pace || stage.Intervals != 35 || stage.Missed {
		t.Fatalf("stage = %+v, want the 35 seconds after the offset at the full pace", stage)
	}
}

func TestThroughputAttainmentStartsAnUnstagedGroupWhenItHasVUsers(t *testing.T) {
	// A closed group without stages: a 20-second start offset, a 20-second
	// ramp-up to 20 VUsers paced at 80 iterations per second, then a hold.
	// Before it starts its summaries name it with no VUsers and a count of 0.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	const pace, vusersConfigured = 80.0, 20
	manifest := RunArchiveManifest{TestID: "offset", Provenance: RunArchiveProvenance{
		Workload: attainmentWorkload(rca.ArrivalClosed, []float64{vusersConfigured}, attainmentRampGroup),
		Groups:   []TestGroup{{Name: attainmentRampGroup, VUsers: vusersConfigured, StartOffset: "20s", RampUp: "20s"}},
	}}
	report := attainmentReport(t, manifest, attainmentSeries(start, attainmentRampGroup, pace, 60, func(second int) (int, int64, *ActiveLoadLevel) {
		switch {
		case second <= 20:
			return 0, 0, nil
		case second <= 40:
			// One more VUser a second, each interval at the pace of the VUsers
			// it ran on average.
			return second - 20, int64(4*(second-20) - 2), nil
		}
		return vusersConfigured, 80, nil
	}))
	attainment := report.Overview.ThroughputAttainment
	if attainment == nil || len(attainment.Stages) != 1 {
		t.Fatalf("attainment = %+v, want one stage", attainment)
	}
	// The offset is not part of the stage, the five seconds after the first
	// VUser settle, and the ramp-up window runs from that VUser: 15 ramp
	// seconds at 50 on average and 20 held seconds at 80.
	stage := attainment.Stages[0]
	if want := (15*50.0 + 20*pace) / 35; stage.Expected != want || stage.Achieved != want || stage.Intervals != 35 || stage.Missed {
		t.Fatalf("stage = %+v, want %v delivered in full over 35 intervals", stage, want)
	}

	// A group that had not started when the run was stopped has no stage, so
	// it is not reported as delivering nothing of its pace.
	report = attainmentReport(t, manifest, attainmentSeries(start, attainmentRampGroup, pace, 15, func(int) (int, int64, *ActiveLoadLevel) {
		return 0, 0, nil
	}))
	if report.Overview.ThroughputAttainment != nil {
		t.Fatalf("throughput_attainment = %+v, want it omitted for a group that never started", report.Overview.ThroughputAttainment)
	}
	if findings := throughputFindings(report); len(findings) != 1 || !strings.Contains(findings[0].Observed, "intervals") {
		t.Fatalf("findings = %+v, want the interval tally", findings)
	}
}

func TestThroughputAttainmentCountsVUsersLostInAHold(t *testing.T) {
	// A closed group holds 20 VUsers at 50 iterations per second. Twenty
	// seconds in, VUsers exit on a fatal error and throughput falls with them.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	const pace, vusersConfigured = 50.0, 20
	workload := attainmentWorkload(rca.ArrivalClosed, []float64{vusersConfigured}, attainmentRampGroup)
	staged := RunArchiveManifest{TestID: "hold", Provenance: RunArchiveProvenance{Workload: workload, Groups: []TestGroup{{
		Name: attainmentRampGroup, VUsers: vusersConfigured, Stages: []storage.LoadStage{{Name: "Hold", Type: "hold", Duration: "40s", TargetVUsers: vusersConfigured}},
	}}}}
	unstaged := RunArchiveManifest{TestID: "hold", Provenance: RunArchiveProvenance{Workload: workload, Groups: []TestGroup{{Name: attainmentRampGroup, VUsers: vusersConfigured}}}}
	level := &ActiveLoadLevel{Group: attainmentRampGroup, StageIndex: 0, Name: "Hold", TargetVUsers: vusersConfigured, Kind: "vusers", Duration: "40s", StartedAt: start}
	for _, tc := range []struct {
		name         string
		manifest     RunArchiveManifest
		level        *ActiveLoadLevel
		leftVUsers   int
		leftRate     int64
		wantAchieved float64
	}{
		// Seconds 6 to 20 at 50, then 20 seconds at what is left.
		{"half the VUsers exit", staged, level, 10, 25, (15*50.0 + 20*25) / 35},
		{"every VUser exits", staged, level, 0, 0, 15 * 50.0 / 35},
		{"half the VUsers of a group without stages exit", unstaged, nil, 10, 25, (15*50.0 + 20*25) / 35},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := attainmentReport(t, tc.manifest, attainmentSeries(start, attainmentRampGroup, pace, 40, func(second int) (int, int64, *ActiveLoadLevel) {
				if second > 20 {
					return tc.leftVUsers, tc.leftRate, tc.level
				}
				return vusersConfigured, 50, tc.level
			}))
			attainment := report.Overview.ThroughputAttainment
			if attainment == nil || len(attainment.Stages) != 1 || attainment.MissedStages != 1 {
				t.Fatalf("attainment = %+v, want the hold missed", attainment)
			}
			// The hold is still expected to deliver its pace: the VUsers that
			// left do not lower it, and the seconds without any are counted.
			if stage := attainment.Stages[0]; stage.Expected != pace || stage.Achieved != tc.wantAchieved || stage.Intervals != 35 || !stage.Missed {
				t.Fatalf("stage = %+v, want %v of %v over 35 intervals, missed", stage, tc.wantAchieved, pace)
			}
			if findings := throughputFindings(report); len(findings) != 1 || !strings.Contains(findings[0].Observed, "1 of 1 stage") {
				t.Fatalf("findings = %+v, want the hold named", findings)
			}
		})
	}
}

func TestThroughputAttainmentLeavesOutAnUnstagedGroupsExit(t *testing.T) {
	// A closed group without stages holds 20 VUsers at 50 iterations per
	// second for 30 seconds. What follows is its planned exit, not a
	// shortfall.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	const pace, vusersConfigured = 50.0, 20
	workload := attainmentWorkload(rca.ArrivalClosed, []float64{vusersConfigured}, attainmentRampGroup)
	ended, tornDown := start.Add(30*time.Second), start.Add(50*time.Second)
	for _, tc := range []struct {
		name  string
		group TestGroup
		after func(second int) (int, int64)
	}{
		{"a group-level ramp-down", TestGroup{Name: attainmentRampGroup, VUsers: vusersConfigured, RampDown: "10s"}, func(second int) (int, int64) {
			vusers := 2 * (40 - second)
			return vusers, int64(vusers) * 5 / 2
		}},
		{"a group that ended before the run did", TestGroup{Name: attainmentRampGroup, VUsers: vusersConfigured, EndedAt: &ended}, func(int) (int, int64) {
			return 0, 0
		}},
		// The group's end is the run's, stamped ten seconds of teardown after
		// its last VUser left: counted back from it, the ramp-down would
		// seem to start where it finished.
		{"a ramp-down before an end stamped after teardown", TestGroup{Name: attainmentRampGroup, VUsers: vusersConfigured, RampDown: "10s", EndedAt: &tornDown}, func(second int) (int, int64) {
			vusers := 2 * (40 - second)
			return vusers, int64(vusers) * 5 / 2
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := RunArchiveManifest{TestID: "exit", Provenance: RunArchiveProvenance{Workload: workload, Groups: []TestGroup{tc.group}}}
			report := attainmentReport(t, manifest, attainmentSeries(start, attainmentRampGroup, pace, 40, func(second int) (int, int64, *ActiveLoadLevel) {
				if second > 30 {
					vusers, rate := tc.after(second)
					return vusers, rate, nil
				}
				return vusersConfigured, 50, nil
			}))
			attainment := report.Overview.ThroughputAttainment
			if attainment == nil || len(attainment.Stages) != 1 {
				t.Fatalf("attainment = %+v, want one stage", attainment)
			}
			if stage := attainment.Stages[0]; stage.Expected != pace || stage.Achieved != pace || stage.Intervals != 25 || stage.Missed {
				t.Fatalf("stage = %+v, want the 25 held seconds at the full pace", stage)
			}
		})
	}
}

func TestThroughputAttainmentRootCauseFollowsTheReport(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	loadModel := func(report *RunArchiveReport) []RootCauseFinding {
		var findings []RootCauseFinding
		for _, finding := range buildRunRootCauseSummary("ramp", report).TopFindings {
			if finding.Category == "load_model" {
				findings = append(findings, finding)
			}
		}
		return findings
	}

	// Every stage met its scaled pace, though the low steps are flagged
	// interval by interval.
	met := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1}
	report := attainmentReport(t, attainmentRampManifest("ramp"), met.summaries(start))
	if report.Overview.ThroughputMissedIntervals == 0 || report.Overview.ThroughputAttainment == nil {
		t.Fatalf("fixture: %d flagged intervals, attainment %+v", report.Overview.ThroughputMissedIntervals, report.Overview.ThroughputAttainment)
	}
	if findings := loadModel(report); len(findings) != 0 {
		t.Fatalf("root-cause findings = %+v, want none when no stage missed", findings)
	}

	missed := attainmentRamp{stageVUsers: []int{4, 8, 12}, stageSeconds: 30, settling: 1, delivered: map[int]float64{1: 0.5}}
	report = attainmentReport(t, attainmentRampManifest("ramp"), missed.summaries(start))
	findings := loadModel(report)
	if len(findings) != 1 || !strings.Contains(findings[0].Detail, "1 of 3 stages: Browse stage 2") || strings.Contains(findings[0].Detail, "interval") {
		t.Fatalf("root-cause findings = %+v, want the missed stage named", findings)
	}

	// Without stage attainment the interval tally is the signal, as before.
	summaries := met.summaries(start)
	for index := range summaries {
		summaries[index].LoadLevels = nil
	}
	report = attainmentReport(t, attainmentRampManifest("ramp"), summaries)
	if findings = loadModel(report); len(findings) != 1 || !strings.Contains(findings[0].Detail, "archived interval(s)") {
		t.Fatalf("root-cause findings = %+v, want the interval tally", findings)
	}
}
