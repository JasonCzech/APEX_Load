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
// early at a load, and says nothing when that was just before it or while nothing
// measured it.
func TestSilenceIsJudgedFromTheBaselineOn(t *testing.T) {
	at := func(minutes float64) time.Time { return detectStart.Add(time.Duration(minutes * float64(time.Minute))) }
	type spans [][2]float64
	one, stepped := []LoadLevel{{Start: at(0), End: at(30), VUsers: 10}}, []LoadLevel{{Start: at(0), End: at(10), VUsers: 10}, {Start: at(10), End: at(30), VUsers: 20}}
	whole, long := spans{{0, 30}}, []LoadLevel{{Start: at(0), End: at(90), VUsers: 10}}
	for name, tc := range map[string]struct {
		levels            []LoadLevel
		measured, judged  spans
		onset, end        float64
		missing           float64
		through, learning bool
	}{
		"judged all through the window":    {one, whole, spans{{2, 30}}, 10, 12, 0, true, false},
		"its baseline ended in the window": {one, whole, spans{{2, 30}}, 6, 12, 0, true, false},
		"and just early enough":            {one, whole, spans{{3, 30}}, 5.5, 12, 0, true, false},
		"and too late":                     {one, whole, spans{{4, 30}}, 6, 12, 0, false, true},
		"not measured to the end":          {one, spans{{0, 9}}, spans{{2, 9}}, 6, 12, 0, false, false},
		"with samples missing":             {one, whole, spans{{2, 30}}, 10, 12, .2, false, false},
		"learning until it was over":       {one, whole, spans{{13, 30}}, 6, 12, 0, false, true},
		"away until 3 minutes before":      {one, spans{{0, 12}, {17, 30}}, spans{{2, 12}, {17, 30}}, 20, 22, 0, false, false},
		"and for a long symptom":           {one, spans{{0, 8}, {12, 30}}, spans{{2, 8}, {12, 30}}, 15, 29, 0, false, false},
		"and for an hour":                  {long, spans{{0, 8}, {12, 90}}, spans{{2, 8}, {12, 90}}, 15, 75, 0, false, false},
		"away just before, for an hour":    {long, spans{{0, 12}, {15, 90}}, spans{{2, 12}, {15, 90}}, 15, 75, 0, false, false},
		"away from the onset on, and long": {long, spans{{0, 15}, {19, 90}}, spans{{2, 15}, {19, 90}}, 15, 75, 0, false, false},
		"learned since, and long":          {long, spans{{0, 90}}, spans{{5, 90}}, 2, 60, 0, false, true},
		"learned just before, and long":    {long, spans{{0, 90}}, spans{{4, 90}}, 5, 65, 0, false, true},
		"early enough, away after, long":   {long, spans{{0, 7}, {9, 90}}, spans{{3, 7}, {9, 90}}, 5.5, 65, 0, false, false},
		"early enough, and long":           {long, spans{{0, 90}}, spans{{3, 90}}, 5.5, 65, 0, true, false},
		"one poll missed, and long":        {long, spans{{0, 14.5}, {15, 90}}, spans{{2, 14.5}, {15, 90}}, 15, 75, 0, true, false},
		"away until just before":           {one, spans{{0, 12}, {19, 30}}, spans{{2, 12}, {19, 30}}, 20, 22, 0, false, false},
		"away inside the window":           {one, spans{{0, 16}, {18, 30}}, spans{{2, 16}, {18, 30}}, 20, 22, 0, false, false},
		"measured only since, and learned": {one, spans{{12, 30}}, spans{{13, 30}}, 16, 18, 0, false, false},
		"well after a load step":           {stepped, whole, spans{{2, 10}, {11.5, 30}}, 14.5, 17, 0, true, false},
		"soon after a load step":           {stepped, whole, spans{{2, 10}, {11.5, 30}}, 13, 15, 0, false, true},
		"at once after a load step":        {stepped, whole, spans{{2, 10}, {11.5, 30}}, 10.5, 11.5, 0, false, true},
		"long, and just after a step":      {stepped, whole, spans{{2, 10}, {11.5, 30}}, 11.5, 13, 0, false, true},
		"away until after the load step":   {stepped, spans{{0, 8}, {10.5, 30}}, spans{{2, 8}, {11.5, 30}}, 14, 16, 0, false, false},
	} {
		s := Series{ID: "s", Bucket: 30 * time.Second, MissingShare: tc.missing}
		for _, span := range tc.measured {
			for from := span[0]; from < span[1]; from += .5 {
				s.Points = append(s.Points, SeriesPoint{At: at(from), Valid: true})
			}
		}
		var judged JudgedSeries
		for _, span := range tc.judged {
			for from := span[0]; from < span[1]; from += .5 {
				judged.markSpan(ScopeTime, "s", at(from), at(from+.5))
			}
		}
		symptom := Anomaly{Scope: ScopeTime, Onset: at(tc.onset), End: at(tc.end)}
		if through, learning := judged.quietThrough(s, symptom, symptom.Onset.Add(-LeadMargin), tc.levels); through != tc.through || learning != tc.learning {
			t.Errorf("%s: %v %v", name, through, learning)
		}
	}
}

// Against a baseline run, a level before the symptom's own at which nothing could be
// judged does not hide a resource that was judged from the symptom's onset to its end;
// time unseen at the symptom's own load does.
func TestSilenceAgainstABaselineRunIsJudgedAtTheLoadOfTheSymptom(t *testing.T) {
	at := func(minutes int) time.Time { return detectStart.Add(time.Duration(minutes) * time.Minute) }
	levels := []LoadLevel{{Start: at(0), End: at(3), VUsers: 5}, {Start: at(4), End: at(64), VUsers: 50}}
	for name, tc := range map[string]struct {
		away       [2]int
		onset, end int
		want       bool
	}{
		"from the start of the load":              {onset: 4, end: 64, want: true},
		"soon after it":                           {onset: 6, end: 64, want: true},
		"unseen from the onset on":                {away: [2]int{4, 8}, onset: 4, end: 64},
		"unseen before the onset, at its load":    {away: [2]int{26, 29}, onset: 30, end: 64},
		"unseen long before the onset, at a load": {away: [2]int{10, 14}, onset: 30, end: 64, want: true},
	} {
		s := Series{ID: "s", Bucket: time.Minute}
		var judged JudgedSeries
		for m := range 64 {
			if m == 3 || m >= tc.away[0] && m < tc.away[1] {
				continue
			}
			s.Points = append(s.Points, SeriesPoint{At: at(m), Valid: true})
			if m > 3 {
				judged.markSpan(ScopeLoad, "s", at(m), at(m+1))
			}
		}
		symptom := Anomaly{Scope: ScopeLoad, Onset: at(tc.onset), End: at(tc.end)}
		if through, learning := judged.quietThrough(s, symptom, symptom.Onset.Add(-LeadMargin), levels); through != tc.want || learning {
			t.Errorf("%s: %v %v", name, through, learning)
		}
	}
}

// A series polled each minute is judged around a long symptom although one poll near its
// onset was missed, and not when two were.
func TestOneMissedPollIsNoGap(t *testing.T) {
	at := func(minutes int) time.Time { return detectStart.Add(time.Duration(minutes) * time.Minute) }
	for missed, want := range map[int]bool{0: true, 1: true, 2: false} {
		for first := 12; first <= 15; first++ {
			s := Series{ID: "s", Bucket: time.Minute}
			var judged JudgedSeries
			for m := range 80 {
				if m < first || m >= first+missed {
					s.Points = append(s.Points, SeriesPoint{At: at(m), Valid: true})
					judged.markSpan(ScopeTime, "s", at(m), at(m+1))
				}
			}
			symptom := Anomaly{Scope: ScopeTime, Onset: at(15), End: at(75)}
			if through, _ := judged.quietThrough(s, symptom, at(10), []LoadLevel{{Start: at(0), End: at(80), VUsers: 10}}); through != want {
				t.Errorf("%d missed from %d: %v", missed, first, through)
			}
		}
	}
}
