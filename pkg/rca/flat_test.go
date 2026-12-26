package rca

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// cpuVerdict judges a latency symptom at 10 minutes against a CPU series with
// the given anomalies, and returns resource_pressure's verdict.
func cpuVerdict(t *testing.T, judged JudgedSeries, cpu ...Anomaly) SignatureVerdict {
	t.Helper()
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	all := append([]Anomaly{anomalies[0]}, cpu...)
	_, verdicts, _, _ := hypothesize(all, series, judged, graph, []LoadLevel{{Start: detectStart, End: detectStart.Add(30 * time.Minute), VUsers: 10}}, DefaultParams, nil, nil, nil, runStates{})
	if len(verdicts) != 1 {
		t.Fatalf("%+v", verdicts)
	}
	i := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == "resource_pressure" })
	return verdicts[0].Signatures[i]
}

func cpuChange(onset, end time.Duration, direction string) Anomaly {
	return Anomaly{ID: "cpu-" + onset.String(), Series: cpuSeries, Scope: ScopeTime, Direction: direction, PeakZ: 8, OnsetUncertainty: 10 * time.Second,
		Onset: detectStart.Add(onset), End: detectStart.Add(end)}
}

func TestOnlyAJudgedUnmovedIndicatorStayedFlat(t *testing.T) {
	_, series, _ := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	flat := cpuVerdict(t, allJudged(series))
	if flat.Verdict != signatures.Contradicted || flat.Score >= 0 || !strings.Contains(strings.Join(flat.Reasons, " "), "CPU stayed within its baseline") {
		t.Fatalf("flat: %+v", flat)
	}
	// It rose seven minutes before the symptom, ahead of the lead window.
	earlier := cpuVerdict(t, allJudged(series), cpuChange(3*time.Minute, 4*time.Minute, DirectionIncrease))
	if earlier.Verdict != signatures.Contradicted || earlier.Score != 0 || !strings.Contains(strings.Join(earlier.Reasons, " "), "had already moved 7m0s before") {
		t.Fatalf("earlier: %+v", earlier)
	}
	other := cpuVerdict(t, allJudged(series), cpuChange(9*time.Minute, 20*time.Minute, DirectionDecrease))
	if other.Verdict != signatures.Contradicted || other.Score != 0 || !strings.Contains(strings.Join(other.Reasons, " "), "CPU moved the other way") {
		t.Fatalf("other way: %+v", other)
	}
	// Judged only from the symptom's onset: half the window is unseen.
	var late JudgedSeries
	for _, s := range series {
		late.markSpan(ScopeTime, s.ID, detectStart.Add(10*time.Minute), detectStart.Add(30*time.Minute))
		late.markSpan(ScopeTime, s.ID, detectStart, detectStart.Add(time.Minute))
	}
	unjudged := cpuVerdict(t, late)
	if unjudged.Verdict != signatures.MissingEvidence || unjudged.Score != 0 {
		t.Fatalf("unjudged: %+v", unjudged)
	}
	if strings.Contains(strings.Join(unjudged.Reasons, " "), "stayed within") {
		t.Fatalf("unjudged series called flat: %+v", unjudged)
	}
	// An anomaly cut over a bound leaves a hole too.
	cut := allJudged(series)
	cut.markCut(cpuSeries, detectStart.Add(8*time.Minute), detectStart.Add(9*time.Minute))
	if v := cpuVerdict(t, cut); v.Verdict != signatures.MissingEvidence || v.Score != 0 || len(v.Missing) != 0 {
		t.Fatalf("cut: %+v", v)
	}
}

func TestJudgedThroughIgnoresRamps(t *testing.T) {
	levels := []LoadLevel{{Start: detectStart, End: detectStart.Add(5 * time.Minute)}, {Start: detectStart.Add(10 * time.Minute), End: detectStart.Add(15 * time.Minute)}}
	var judged JudgedSeries
	for at := time.Duration(0); at < 15*time.Minute; at += 10 * time.Second {
		if at < 5*time.Minute || at >= 10*time.Minute {
			judged.markSpan(ScopeTime, "s", detectStart.Add(at), detectStart.Add(at+10*time.Second))
		}
	}
	if !judged.JudgedThrough(ScopeTime, "s", detectStart, detectStart.Add(15*time.Minute), levels, FlatMinJudged) {
		t.Fatal("the ramp between levels counted against it")
	}
	if n := len(judged.spans[ScopeTime]["s"]); n != 2 {
		t.Fatalf("%d spans, want 2 coalesced", n)
	}
}

func TestDefaultRoles(t *testing.T) {
	for _, c := range []struct {
		series Series
		role   string
	}{
		{Series{ID: "transaction/a/p95_ms", Kind: SeriesLatency}, RoleSymptom},
		{Series{ID: "action/a/error_rate", Kind: SeriesErrorRate}, RoleSymptom},
		{Series{ID: "transaction/a/throttle_rate", Measures: signatures.KindRateLimit}, RoleCause},
		{Series{ID: "monitor/p/s/cpu/1", Kind: SeriesProvider}, RoleCause},
		{Series{ID: "dependency/http:x/dns_ms", Kind: SeriesLatency, Measures: signatures.KindDNS}, RoleCause},
		{Series{ID: "device/d/crashes", Kind: SeriesDevice}, RoleCause},
		{Series{ID: "browser_document/x", Kind: SeriesBrowserDocument}, RoleContext},
		{Series{ID: "monitor/p/s/cpu/1", Kind: SeriesProvider, Role: RoleDetail}, RoleDetail},
	} {
		if got := c.series.role(); got != c.role {
			t.Errorf("%s: %s, want %s", c.series.ID, got, c.role)
		}
	}
}

func TestFallingFreeMemorySupportsResourcePressure(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	series[1].Measures = signatures.KindMemory
	series[1].Semantics = signatures.Describe("node_memory_MemAvailable_bytes")
	anomalies[1].Direction = DirectionDecrease
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "resource_pressure"); h == nil || h.Confidence != ConfidenceHigh {
		t.Fatalf("%+v", hypotheses)
	}
	// The same series rising means more is free.
	anomalies[1].Direction = DirectionIncrease
	hypotheses, _, _ = Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "resource_pressure"); h != nil {
		t.Fatalf("rising free memory supported: %+v", h)
	}
}

// A quiet indicator is judged from where its baseline was built when the symptom began
// early in the run, and says nothing when that was just before it.
func TestSilenceIsJudgedFromTheBaselineOn(t *testing.T) {
	at := func(minutes float64) time.Time { return detectStart.Add(time.Duration(minutes * float64(time.Minute))) }
	levels := []LoadLevel{{Start: at(0), End: at(20), VUsers: 10}}
	for name, tc := range map[string]struct {
		from, to, onset   float64 // judged from and to, and the symptom's onset
		missing           float64
		through, learning bool
	}{
		"judged all through the window":    {2, 20, 10, 0, true, false},
		"its baseline ended in the window": {2, 20, 6, 0, true, false},
		"and just early enough":            {3, 20, 5.5, 0, true, false},
		"and too late":                     {4, 20, 6, 0, false, true},
		"not judged to the end":            {2, 9, 6, 0, false, false},
		"with samples missing":             {2, 20, 10, .2, false, false},
		"only judged once it was over":     {13, 20, 6, 0, false, false},
	} {
		var judged JudgedSeries
		for from := tc.from; from < tc.to; from += .5 {
			judged.markSpan(ScopeTime, "s", at(from), at(from+.5))
		}
		symptom := Anomaly{Scope: ScopeTime, Onset: at(tc.onset), End: at(12)}
		if through, learning := judged.quietThrough(Series{ID: "s", MissingShare: tc.missing}, symptom, symptom.Onset.Add(-LeadMargin), levels); through != tc.through || learning != tc.learning {
			t.Errorf("%s: %v %v", name, through, learning)
		}
	}
}
