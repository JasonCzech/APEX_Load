package api

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// episodesTestAssessment: Checkout's errors rose four times, 100 s apart for 50 s
// each, with the cart service's CPU. The confidence is for the third time, and the
// last had not recovered.
func episodesTestAssessment() *rca.Assessment {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	first := time.Date(2026, 10, 5, 12, 3, 40, 0, time.UTC)
	a.Anomalies, a.Hypotheses[0].Symptoms, a.Hypotheses[0].Chain, a.UnexplainedSymptoms = nil, nil, nil, nil
	was, is := 0.0, 49.7
	for i, id := range []string{"e1", "e2", "e3", "e4"} {
		onset := first.Add(time.Duration(i) * 100 * time.Second)
		x := rca.Anomaly{ID: id, Role: rca.RoleSymptom, Series: "transaction/Checkout/error_rate", Onset: onset, OnsetUncertainty: 10 * time.Second, End: onset.Add(50 * time.Second), Recovered: i < 3,
			Scope: rca.ScopeTime, Direction: rca.DirectionIncrease, Effect: 49.7, Unit: "%", PeakZ: 9, ReferenceMedian: &was, ObservedMedian: &is}
		cause := x
		cause.ID, cause.Role, cause.Series, cause.ReferenceMedian, cause.ObservedMedian = "c"+id, rca.RoleCause, "monitor/dynatrace/dt-src/cpu.time/abcdef012345", nil, nil
		a.Anomalies = append(a.Anomalies, x, cause)
		a.Hypotheses[0].Symptoms = append(a.Hypotheses[0].Symptoms, id)
		a.Hypotheses[0].Chain = append(a.Hypotheses[0].Chain, rca.ChainStep{From: cause.ID, To: id, Relation: rca.RelationUnordered})
	}
	// The engine lists the largest change first.
	a.Anomalies[0], a.Anomalies[4] = a.Anomalies[4], a.Anomalies[0]
	a.Hypotheses[0].ConfidenceSymptom, a.Hypotheses = "e3", a.Hypotheses[:1]
	return a
}

// Every surface gives a symptom that came several times one onset, the first, and
// one account of its recovery.
func TestRCAEpisodesReadTheSameEverywhere(t *testing.T) {
	a := episodesTestAssessment()
	var series []rca.Series
	for _, id := range []string{a.Anomalies[1].Series, a.Anomalies[2].Series} {
		s := rca.Series{ID: id, Unit: "%", Bucket: 10 * time.Second}
		for i := range 90 {
			s.Points = append(s.Points, rca.SeriesPoint{At: time.Date(2026, 10, 5, 12, 0, 10*i, 0, time.UTC), Value: math.Mod(float64(i), 7), Valid: true})
		}
		series = append(series, s)
	}
	view := reportRootCauseFromV2(a, nil)
	charts := rcaHypothesisCharts(a, series, nil, nil)
	view.Charts = rcaChartsOf(rcaAnalysisPayload{Assessment: a, Charts: charts})
	if len(view.Charts) != 1 {
		t.Fatal("no chart")
	}
	chart, ok := rcaDocumentChartSpec(&view, view.Hypotheses[0], time.UTC)
	if !ok {
		t.Fatal("no document chart")
	}
	var captions []string
	for _, p := range chart.Panels {
		captions = append(captions, p.Title+": "+p.Note)
	}
	// A chart stored with the onset of another time states the first as well.
	third := a.Anomalies[0].Onset
	old := charts[0]
	old.Series = append([]RCAChartSeries{}, old.Series...)
	old.Series[0].Onset, old.Start = &third, third.Add(-time.Minute)
	stored := rcaChartsOf(rcaAnalysisPayload{Assessment: a, Charts: []RCAHypothesisChart{old}})
	if s := stored[0].Series[0]; !s.Onset.Equal(*view.Hypotheses[0].Onset) || s.Episodes != 4 {
		t.Errorf("a stored chart: %+v", s)
	}
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	handoff := newRCAHandoff(a, &view, view.Hypotheses[0])
	handoffJSON, _ := json.Marshal(handoff)
	findings, _ := json.Marshal(agentRCAFindings("run", report))
	said := map[string]string{
		"narrative": strings.Join(narrativeLines(view.Narrative), "\n"), "CI line": rcaAnswerLine(a, nil), "chart": strings.Join(captions, "\n"),
		"hand-off": renderRCAHandoffMarkdown(&handoff), "hand-off JSON": string(handoffJSON), "brief": string(findings), "impact": strings.Join(view.Hypotheses[0].Impact, "\n"),
	}
	for format, text := range rcaExportTexts(t, report, "engineer") {
		said["export "+format] = text
	}
	onsets := []string{"12:03:40 PM UTC", "began 12:03:40 PM", "2026-10-05T12:03:40Z", "2026-10-05 12:03 UTC"}
	const last = "not recovered the last time"
	for surface, text := range said {
		contains := func(any ...string) bool {
			for _, want := range any {
				if strings.Contains(text, want) {
					return true
				}
			}
			return false
		}
		if surface != "impact" && !contains(onsets...) {
			t.Errorf("%s does not give the first onset\n%s", surface, text)
		}
		// Each change has its own time in the evidence alone.
		if contains("began to change at Oct 5, 2026, 12:07:00", "began 12:07:00", "from 2026-10-05 12:07 UTC", `"onset":"2026-10-05T12:07:00Z"`) {
			t.Errorf("%s gives another onset\n%s", surface, text)
		}
		if surface != "brief" && !contains("4 episodes", `"episodes":4`, `"episodes": 4`) {
			t.Errorf("%s does not say how often it came\n%s", surface, text)
		}
		if surface != "chart" && surface != "CI line" && surface != "brief" && !contains(last) {
			t.Errorf("%s does not say that it had not recovered\n%s", surface, text)
		}
		if contains("and had recovered by", "had recovered each time", "Last change ended") {
			t.Errorf("%s contradicts that\n%s", surface, text)
		}
	}
	if got, want := narrativeLines(view.Narrative)[1], "when: Checkout · error rate began to change at Oct 5, 2026, 12:03:40 PM UTC ± 10 s. It came in 4 episodes and had not recovered the last time when its load level ended at Oct 5, 2026, 12:09:30 PM UTC."; got != want {
		t.Errorf("%q", got)
	}
}

// quietAfterALevel is episodesTestAssessment with its second change left when its load
// level ended, and the next one ten minutes on, before which it was judged quiet.
func quietAfterALevel() *rca.Assessment {
	a := episodesTestAssessment()
	for i := range a.Anomalies {
		x := &a.Anomalies[i]
		x.Recovered = !strings.HasSuffix(x.ID, "e2")
		if strings.HasSuffix(x.ID, "e3") || strings.HasSuffix(x.ID, "e4") {
			x.Onset, x.End = x.Onset.Add(10*time.Minute), x.End.Add(10*time.Minute)
		}
		if strings.HasSuffix(x.ID, "e3") {
			x.SincePrevious = rca.SincePreviousQuiet
		}
	}
	return a
}

func TestRCACourse(t *testing.T) {
	a := episodesTestAssessment()
	among := a.Hypotheses[0].Symptoms
	of := func(change func(id string, x *rca.Anomaly)) rcaCourse {
		b := episodesTestAssessment()
		for i := range b.Anomalies {
			change(b.Anomalies[i].ID, &b.Anomalies[i])
		}
		course, _ := rcaCourseOf(b, among, "e3")
		return course
	}
	for name, tc := range map[string]struct {
		change   func(string, *rca.Anomaly)
		first    string
		episodes int
		recovery string
	}{
		"as it came":      {func(string, *rca.Anomaly) {}, "e1", 4, "not recovered the last time when its load level ended"},
		"recovered":       {func(_ string, x *rca.Anomaly) { x.Recovered = true }, "e1", 4, "recovered each time"},
		"gave way":        {func(id string, x *rca.Anomaly) { x.Superseded = id == "e4" }, "e1", 4, "not recovered the last time when a larger change took over"},
		"never recovered": {func(_ string, x *rca.Anomaly) { x.Recovered = false }, "e1", 0, "not recovered when its load level ended"},
		"quiet after a level": {func(id string, x *rca.Anomaly) {
			x.Recovered = id != "e2"
			if id == "e3" {
				x.SincePrevious = rca.SincePreviousQuiet
			}
		}, "e1", 4, "recovered the last time"},
		"not judged after a level": {func(id string, x *rca.Anomaly) {
			x.Recovered = id != "e2"
			if id == "e3" {
				x.SincePrevious = rca.SincePreviousNotJudged
			}
		}, "e1", 3, "recovered the last time"},
		"before it was recorded":            {func(id string, x *rca.Anomaly) { x.Recovered = id != "e2" }, "e1", 3, "recovered the last time"},
		"gave way to one that is not known": {func(_ string, x *rca.Anomaly) { x.Recovered, x.Superseded = false, true }, "e1", 0, "not recovered when a larger change took over"},
		"no known end":                      {func(id string, x *rca.Anomaly) { x.End = time.Time{} }, "e1", 0, ""},
		"of other series": {func(id string, x *rca.Anomaly) {
			if id != "e3" {
				x.Series = "transaction/Login/error_rate"
			}
		}, "e3", 0, "recovered"},
		"the other way": {func(id string, x *rca.Anomaly) {
			if id == "e1" {
				x.Effect = -1
			}
		}, "e2", 3, "not recovered the last time when its load level ended"},
		"against the past": {func(id string, x *rca.Anomaly) {
			if id == "e1" {
				x.Scope = rca.ScopeLoad
			}
		}, "e2", 3, "not recovered the last time when its load level ended"},
		"undated": {func(id string, x *rca.Anomaly) {
			if id == "e1" {
				x.Onset = time.Time{}
			}
		}, "e2", 3, "not recovered the last time when its load level ended"},
	} {
		if got := of(tc.change); got.first.ID != tc.first || got.episodes() != tc.episodes || got.recovery() != tc.recovery {
			t.Errorf("%s: from %s, %d episodes, %q", name, got.first.ID, got.episodes(), got.recovery())
		}
	}
	// One that is not told of ended the stretch before it all the same.
	b := episodesTestAssessment()
	for i := range b.Anomalies {
		b.Anomalies[i].Recovered = b.Anomalies[i].ID == "e2"
	}
	if got, _ := rcaCourseOf(b, []string{"e1", "e3"}, "e3"); got.episodes() != 2 || got.durationNote() != "" {
		t.Errorf("around one that is not told of: %+v", got.spans)
	}
	if _, ok := rcaCourseOf(a, among, "gone"); ok {
		t.Error("a change that is not listed has a course")
	}
}

// A symptom left changed when its level ended is told of, although another that this
// explains ended later and recovered.
func TestRCAImpactTellsOfEverySymptomLeftChanged(t *testing.T) {
	a := episodesTestAssessment()
	h := a.Hypotheses[0]
	for i := range a.Anomalies {
		if a.Anomalies[i].ID == "e1" {
			a.Anomalies[i].Series, a.Anomalies[i].Recovered = "transaction/Login/error_rate", false
		} else {
			a.Anomalies[i].Recovered = true
		}
	}
	text := rcaLastedLine(a, h, &rca.Impact{})
	if !strings.HasSuffix(text, "Something else it explains had not.") {
		t.Error(text)
	}
	for i := range a.Anomalies {
		a.Anomalies[i].Recovered = true
	}
	if text = rcaLastedLine(a, h, &rca.Impact{}); strings.Contains(text, "had not") {
		t.Error(text)
	}
}

// The narrative does not call a symptom recovered each time that was once left
// changed when its level ended.
func TestRCANarrativeOfASymptomLeftChangedOnce(t *testing.T) {
	a := quietAfterALevel()
	text := strings.Join(narrativeLines(newRCANarrative(a, newRCASeriesWords(a))), "\n")
	if !strings.Contains(text, "It came in 4 episodes and had recovered the last time by ") || strings.Contains(text, "each time") {
		t.Error(text)
	}
}

// The onset is of the symptom the confidence is for, by its name, whichever began
// first, and says of that one alone whether it was there throughout.
func TestRCAOnsetIsOfTheSymptomTheConfidenceIsFor(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	early := a.Anomalies[1]
	early.ID, early.Series, early.Targets = "early", "transaction/Browse/p95_ms", nil
	early.Onset = early.Onset.Add(-2 * time.Minute)
	early.Recovered = false
	early.End = a.Anomalies[1].End.Add(time.Hour)
	a.Anomalies = append(a.Anomalies, early)
	h := &a.Hypotheses[0]
	h.Symptoms = []string{"early", "slow"}
	a.Detection.Params.LevelSettle = 30 * time.Second
	a.Detection.Levels = []rca.LoadLevel{{Start: early.Onset.Add(-10 * time.Second), End: early.Onset.Add(2 * time.Hour)}}
	got := reportRootCauseFromV2(a, nil).Hypotheses[0]
	if got.OnsetSymptom != "Checkout · p95 latency" || !got.Onset.Equal(a.Anomalies[1].Onset) || got.ChangedThroughout || got.Recovery != "recovered" || !got.windowStart.Equal(early.Onset) {
		t.Errorf("%+v", got)
	}
	if last := got.Impact[len(got.Impact)-1]; last != "Checkout · p95 latency had recovered 3 min after it began. Something else it explains had not." {
		t.Error(last)
	}
	h.ConfidenceSymptom = "early"
	if got := reportRootCauseFromV2(a, nil).Hypotheses[0]; got.OnsetSymptom != "Browse · p95 latency" || !got.ChangedThroughout {
		t.Errorf("%+v", got)
	}
	// One whose confidence is for a breached limit has the onset of what did change,
	// and the narrative gives it too.
	h.ConfidenceSymptom, h.Symptoms = "limit", []string{"limit", "slow"}
	a.StateSymptoms = []rca.StateSymptom{{Target: rca.Target{ID: "limit", Name: "Login", Status: rca.TargetFail}, State: rca.StateNoOnset}}
	view := reportRootCauseFromV2(a, nil)
	if text := strings.Join(narrativeLines(view.Narrative), "\n"); view.Hypotheses[0].OnsetSymptom != "Checkout · p95 latency" || !strings.Contains(text, "when: No change found") || !strings.Contains(text, narrativeTestWhen) {
		t.Errorf("%+v\n%s", view.Hypotheses[0], text)
	}
}
