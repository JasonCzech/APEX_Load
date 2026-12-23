package rca

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func targetOf(id, series, comparator, status string) Target {
	return Target{ID: id, Source: TargetTransactionRule, Name: id, Node: "transaction:x", SeriesID: series, Metric: "p95_duration_ms", Comparator: comparator, Threshold: 500, Status: status}
}

// On one-second windows a shifted transaction names its threshold, one that
// was always slow is a state symptom, and what was met or never evaluated is
// neither.
func TestTargetsOnSecondWindows(t *testing.T) {
	start := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	const seconds = 1800
	series := func(name string, before, after float64) Series {
		s := Series{ID: "transaction/" + name + "/p95_ms", Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: time.Second}
		for i := range seconds {
			value := before + float64(i*7%11)
			if i >= 1200 {
				value += after - before
			}
			s.Points = append(s.Points, SeriesPoint{At: start.Add(time.Duration(i) * time.Second), Value: value, Valid: true, Count: 30})
		}
		return s
	}
	input := AnalysisInput{Detection: DetectionInput{Levels: []LoadLevel{{Start: start, End: start.Add(seconds * time.Second), VUsers: 5}},
		Series: []Series{series("Shifted", 100, 900), series("Slow", 900, 900), series("Healthy", 100, 100), series("Faster", 1900, 900)}},
		Targets: []Target{
			targetOf("warned", "transaction/Shifted/p95_ms", "lte", TargetWarning),
			targetOf("shifted", "transaction/Shifted/p95_ms", "lte", TargetFail),
			targetOf("slow", "transaction/Slow/p95_ms", "lte", TargetFail),
			targetOf("faster", "transaction/Faster/p95_ms", "lte", TargetFail),
			targetOf("healthy", "transaction/Healthy/p95_ms", "lte", TargetPass),
			targetOf("unevaluated", "transaction/Slow/p95_ms", "lte", TargetNotEvaluated),
			{ID: "probe", Source: TargetMetricSLA, Name: "Route latency", Metric: "latency_ms", Comparator: "lte", Status: TargetFail},
		}}
	a := Analyze(input, nil)
	named := map[string]string{}
	for _, x := range a.Anomalies {
		var ids []string
		for _, target := range x.Targets {
			ids = append(ids, target.ID)
		}
		named[x.Series] = strings.Join(ids, ",")
	}
	if len(named) != 2 || named["transaction/Shifted/p95_ms"] != "shifted,warned" || named["transaction/Faster/p95_ms"] != "" {
		t.Errorf("%v", named)
	}
	var states []string
	for _, s := range a.StateSymptoms {
		states = append(states, s.Target.ID+"="+s.State)
	}
	if got := strings.Join(states, " "); got != "slow=no_onset faster=no_onset probe=not_judged" {
		t.Errorf("%s", got)
	}
	var unmatched string
	for _, l := range a.Limitations {
		if l.Code == LimitationTargetUnmatched {
			unmatched = l.Detail
		}
	}
	if !strings.Contains(unmatched, "Route latency") {
		t.Errorf("%+v", a.Limitations)
	}
	// A healthy run that met its targets says nothing of them.
	input.Detection.Series, input.Targets = input.Detection.Series[2:3], input.Targets[4:5]
	if a := Analyze(input, nil); len(a.StateSymptoms) > 0 || len(a.Anomalies) > 0 {
		t.Errorf("%+v %+v", a.StateSymptoms, a.Anomalies)
	}
	// With no budget left a breach is still said, but not that it held.
	input.Targets = []Target{targetOf("healthy", "transaction/Healthy/p95_ms", "lte", TargetFail)}
	spent := NewBudgeter(Budget{MaxWallTime: 1}, func() time.Time { start = start.Add(time.Hour); return start }, nil)
	if a := Analyze(input, spent); len(a.StateSymptoms) != 1 || a.StateSymptoms[0].State != StateNotJudged {
		t.Errorf("%+v", a.StateSymptoms)
	}
}

func TestTargetBounds(t *testing.T) {
	var targets []Target
	for i := range 150 {
		status := TargetWarning
		if i >= 140 {
			status = TargetFail
		}
		targets = append(targets, targetOf(fmt.Sprintf("a%03d", i), "transaction/a/p95_ms", "lte", status), targetOf(fmt.Sprintf("b%03d", i), "transaction/b/p95_ms", "lte", status))
	}
	anomalies := []Anomaly{{ID: "a", Series: "transaction/a/p95_ms", Direction: DirectionIncrease}}
	judged := JudgedSeries{}
	judged.mark(ScopeTime, "transaction/b/p95_ms")
	judged.cut = map[string][]timeSpan{}
	states, limitations := linkTargets(anomalies, targets, judged)
	if len(anomalies[0].Targets) != MaxAnomalyTargets || anomalies[0].Targets[9].ID != "a149" || len(states) != MaxStateSymptoms || states[0].Target.ID != "b140" || states[0].State != StateNoOnset || states[10].Target.Status != TargetWarning {
		t.Fatalf("%+v %+v", anomalies, states[:2])
	}
	if len(limitations) != 2 || limitations[0].Code != LimitationAnomalyTargetsCut || limitations[1].Code != LimitationStateSymptomsCut {
		t.Errorf("%+v", limitations)
	}
	// Detection dropped a change of the series: it may have been the breach.
	judged.cut["transaction/b/p95_ms"] = []timeSpan{{}}
	if states, _ = linkTargets(nil, targets[1:2], judged); states[0].State != StateNotJudged {
		t.Errorf("%+v", states)
	}
	if kept := KeepTargets(anomalies, 1); len(kept[0].Targets) != 1 || len(anomalies[0].Targets) != MaxAnomalyTargets {
		t.Error("KeepTargets changed what it was given")
	}
}

// Of two equally supported hypotheses, the one behind a failed target ranks
// first; a warning or another group's target decides nothing.
func TestBreachedSymptomRanksFirst(t *testing.T) {
	start := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	series := func(id, node, measures string, at int) Series {
		s := Series{ID: id, Kind: SeriesLatency, Measures: measures, Unit: "ms", Observation: ObservationInterval, Bucket: 10 * time.Second, Nodes: []string{node}}
		for i := range 120 {
			value := 100 + float64(i%5)
			if i >= at {
				value += 900
			}
			s.Points = append(s.Points, SeriesPoint{At: start.Add(time.Duration(i) * 10 * time.Second), Value: value, Valid: true})
		}
		return s
	}
	first := func(target Target) string {
		a := Analyze(AnalysisInput{Targets: []Target{target},
			Graph: GraphInput{Calls: []GraphCall{{Action: "A", DependencyType: "http", Target: "a.local"}, {Action: "B", DependencyType: "http", Target: "b.local"}}},
			Detection: DetectionInput{Levels: []LoadLevel{{Start: start, End: start.Add(20 * time.Minute), VUsers: 5}}, Series: []Series{
				series("action/A/p95_ms", ActionNodeID("A"), "", 80), series("action/B/p95_ms", ActionNodeID("B"), "", 80),
				series("dependency/http:a.local/server_ms", DependencyNodeID("http:a.local"), signatures.KindDownstreamLatency, 79),
				series("dependency/http:b.local/server_ms", DependencyNodeID("http:b.local"), signatures.KindDownstreamLatency, 79)}}}, nil)
		if len(a.Hypotheses) != 2 {
			t.Fatalf("%+v", a.Hypotheses)
		}
		return strings.Join(a.Hypotheses[0].Nodes, ",")
	}
	usual := first(Target{})
	other := "action/A/p95_ms"
	if strings.Contains(usual, "a.local") {
		other = "action/B/p95_ms"
	}
	if first(targetOf("x", other, "lte", TargetFail)) == usual {
		t.Error("the failed target's hypothesis did not rank first")
	}
	ambiguous := targetOf("x", other, "lte", TargetFail)
	ambiguous.Ambiguous = true
	if first(targetOf("x", other, "lte", TargetWarning)) != usual || first(ambiguous) != usual {
		t.Error("a warning or another group's target changed the order")
	}
}
