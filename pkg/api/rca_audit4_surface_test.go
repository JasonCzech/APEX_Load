package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// steppedCourse detects the changes of Checkout's p95 in a run of load levels joined by
// two-minute ramps, against a baseline run of the same levels, and is their course.
// slow says whether the response time is raised at a level and time into it.
func steppedCourse(t *testing.T, loads []float64, scope string, slow func(level int, into time.Duration) bool, change func(*rca.DetectionInput)) (rcaCourse, *rca.Assessment, []string) {
	t.Helper()
	const length, ramp, bucket = 10 * time.Minute, 2*time.Minute + 30*time.Second, 10 * time.Second
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	run := rca.Series{ID: "transaction/Checkout/p95_ms", Kind: rca.SeriesLatency, Unit: "ms", Bucket: bucket}
	earlier := run
	var levels []rca.LoadLevel
	for i, load := range loads {
		from := start.Add(time.Duration(i) * (length + ramp))
		levels = append(levels, rca.LoadLevel{Start: from, End: from.Add(length), VUsers: load})
		for n := range int(length / bucket) {
			at, value := from.Add(time.Duration(n)*bucket), 400+float64(n%5)
			earlier.Points = append(earlier.Points, rca.SeriesPoint{At: at, Value: value, Valid: true})
			if slow(i, time.Duration(n)*bucket) {
				value += 300
			}
			run.Points = append(run.Points, rca.SeriesPoint{At: at, Value: value, Valid: true})
		}
	}
	input := rca.DetectionInput{Levels: levels, Series: []rca.Series{run}}
	if scope == rca.ScopeLoad {
		input.Baseline = &rca.DetectionBaseline{TestID: "before", Qualification: rca.BaselineQualified, Levels: slices.Clone(levels), Series: []rca.Series{earlier}}
	}
	if change != nil {
		change(&input)
	}
	a := &rca.Assessment{}
	a.Anomalies, a.Detection, a.Limitations = rca.Detect(input, rca.DefaultDetectParams, nil)
	var ids []string
	for _, x := range a.Anomalies {
		if x.Scope == scope {
			ids = append(ids, x.ID)
		}
	}
	if len(ids) == 0 {
		t.Fatalf("no change: %+v", a.Limitations)
	}
	course, _ := rcaCourseOf(a, ids, ids[0])
	return course, a, ids
}

// Time that was not judged is no time in which a change was gone: a ramp, a level the
// baseline run did not have, or a level whose own beginning may have been slow already.
func TestRCACourseOverRampedLevels(t *testing.T) {
	always := func(int, time.Duration) bool { return true }
	late := func(from time.Duration) func(int, time.Duration) bool {
		return func(level int, into time.Duration) bool { return level > 0 || into >= from }
	}
	at := func(slow ...int) func(int, time.Duration) bool {
		return func(level int, _ time.Duration) bool { return slices.Contains(slow, level) }
	}
	for name, tc := range map[string]struct {
		loads    []float64
		scope    string
		slow     func(int, time.Duration) bool
		change   func(*rca.DetectionInput)
		changes  int
		episodes int
		recovery string
	}{
		"slow throughout":    {[]float64{10, 20, 30}, rca.ScopeLoad, always, nil, 3, 0, "not recovered when its load level ended"},
		"from a middle on":   {[]float64{10, 20, 30}, rca.ScopeLoad, late(5 * time.Minute), nil, 3, 0, "not recovered when its load level ended"},
		"a quiet level":      {[]float64{10, 20, 30}, rca.ScopeLoad, at(0, 2), nil, 2, 2, "not recovered the last time when its load level ended"},
		"quiet for a while":  {[]float64{10, 20}, rca.ScopeLoad, func(level int, into time.Duration) bool { return level == 0 || into >= 5*time.Minute }, nil, 2, 2, "not recovered the last time when its load level ended"},
		"a level not judged": {[]float64{10, 20, 30}, rca.ScopeLoad, at(0, 2), func(in *rca.DetectionInput) { in.Baseline.Levels = slices.Delete(in.Baseline.Levels, 1, 2) }, 2, 0, "not recovered when its load level ended"},
		"back at the load, still slow": {[]float64{10, 20, 10}, rca.ScopeTime, late(5 * time.Minute), nil, 2, 0,
			"not recovered when its load level ended"},
		"back at the load, not slow at first": {[]float64{10, 20, 10}, rca.ScopeTime, func(level int, into time.Duration) bool {
			return level < 2 && (level > 0 || into >= 5*time.Minute) || level == 2 && into >= 5*time.Minute
		}, nil, 2, 2, "not recovered the last time when its load level ended"},
	} {
		course, a, ids := steppedCourse(t, tc.loads, tc.scope, tc.slow, tc.change)
		if len(ids) != tc.changes || course.episodes() != tc.episodes || course.recovery() != tc.recovery {
			t.Errorf("%s: %d changes, %d episodes, %q", name, len(ids), course.episodes(), course.recovery())
		}
		a.Hypotheses = []rca.Hypothesis{{ID: "h", Rank: 1, Signature: "slow_query", Symptoms: ids, ConfidenceSymptom: ids[0]}}
		text := strings.Join(narrativeLines(narrativeOf(a)), "\n")
		if strings.Contains(text, "Between load levels it was not judged.") != (tc.episodes == 0) || strings.Contains(text, "episodes") != (tc.episodes > 0) {
			t.Errorf("%s: %s", name, text)
		}
	}
}

// What is left changed is told of also when it is the same series against something else.
func TestRCAImpactTellsOfTheSameSeriesAgainstTheBaseline(t *testing.T) {
	a := episodesTestAssessment()
	for i := range a.Anomalies {
		a.Anomalies[i].Recovered = true
		if a.Anomalies[i].ID == "e4" {
			a.Anomalies[i].Scope, a.Anomalies[i].Recovered = rca.ScopeLoad, false
		}
	}
	if text := rcaLastedLine(a, a.Hypotheses[0], &rca.Impact{}); !strings.HasSuffix(text, "had recovered each time. Something else it explains had not.") {
		t.Error(text)
	}
}

// The reason that limits a confidence is pointed at, with the moments it writes, and
// the narrative gives them too.
func TestRootCauseConfidenceLimitIsGivenAsFields(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceMedium)
	from := time.Date(2026, 10, 5, 23, 58, 0, 0, time.UTC)
	doubt := "the run was suspect from 23:58:00 to 00:04:00 (dropped_results), during the symptom, so it may come from the load generators rather than the system"
	h := &a.Hypotheses[0]
	h.ConfidenceReasons = []string{"the evidence began before the symptom", doubt, "the evidence is large"}
	h.ConfidenceCap = &rca.ConfidenceCap{Window: &rca.TimeRange{Start: from, End: from.Add(6 * time.Minute)}, Reason: doubt}
	view := reportRootCauseFromV2(a, nil)
	limit := view.Hypotheses[0].ConfidenceLimit
	if limit == nil || limit.Reason != 1 || len(limit.Times) != 2 || !limit.Times[0].At.Equal(from) || !limit.Times[1].At.Equal(from.Add(6*time.Minute)) {
		t.Fatalf("%+v", limit)
	}
	for _, v := range limit.Times {
		if !strings.Contains(view.Hypotheses[0].Reasons[1], v.Text) {
			t.Errorf("%q is not in %q", v.Text, view.Hypotheses[0].Reasons[1])
		}
	}
	for _, c := range view.Narrative.Claims {
		if c.Kind == rcaClaimCertainty && len(c.Values) != 2 {
			t.Errorf("%+v", c)
		}
	}
	// One that holds for the whole run has no moments.
	h.ConfidenceCap = &rca.ConfidenceCap{Reason: h.ConfidenceReasons[2]}
	view = reportRootCauseFromV2(a, nil)
	if limit := view.Hypotheses[0].ConfidenceLimit; limit == nil || limit.Reason != 2 || limit.Times != nil || view.Hypotheses[1].ConfidenceLimit != nil {
		t.Errorf("%+v", limit)
	}
}

// tiedAssessment has hypotheses of one confidence and score, in rank order; those
// named are disproved.
func tiedAssessment(n int, disproved ...int) *rca.Assessment {
	a := disproofTieAssessment()
	like := a.Hypotheses[0]
	like.FalsificationResult = nil
	a.Hypotheses = nil
	for i := range n {
		h := like
		h.ID, h.Rank, h.Signature = "h"+string(rune('1'+i)), i+1, []string{"resource_pressure", "slow_query", "gc_pressure", "database_wait", "retries", "cold_start", "circuit_breaker"}[i]
		if slices.Contains(disproved, h.Rank) {
			h.FalsificationResult = &rca.FalsificationResult{Status: signatures.FalsificationFails}
		}
		a.Hypotheses = append(a.Hypotheses, h)
	}
	return a
}

// A cause that leads before one ranked above it says why wherever it is listed, and one
// that leads by its rank says nothing.
func TestRCALeadBeforeAHigherRankSaysWhy(t *testing.T) {
	executive, _ := lookupRunArchiveReportProfile("executive")
	view := reportRootCauseFromV2(tiedAssessment(3, 1, 2), nil)
	const want = "Leads, though #1, #2 are ranked above it on equal evidence, because what would disprove #1, #2 was observed"
	lead := view.Hypotheses[0]
	if lead.Rank != 3 || !slices.Contains(lead.Relation, want) || len(view.Hypotheses[1].Relation) != 0 {
		t.Errorf("%d %q %q", lead.Rank, lead.Relation, view.Hypotheses[1].Relation)
	}
	if shown := reportRootCauseForProfile(&view, executive).Hypotheses[0]; !slices.Contains(shown.Relation, want) {
		t.Errorf("the Executive report: %q", shown.Relation)
	}
	ticket := newRCAHandoff(tiedAssessment(3, 1, 2), &view, lead)
	if page := renderRCAHandoffMarkdown(&ticket); !strings.Contains(page, "ranked above it on equal evidence") {
		t.Error(page)
	}
	if view := reportRootCauseFromV2(tiedAssessment(3, 3), nil); len(view.Hypotheses[0].Relation) != 0 {
		t.Errorf("%q", view.Hypotheses[0].Relation)
	}
}

// Once the leading cause is accepted, CI, the page and the notification name the same
// next one, which is not one that was disproved while an equal one was not.
func TestRCANextCauseIsTheSameEverywhere(t *testing.T) {
	for name, tc := range map[string]struct {
		disproved, accepted []int
		want                string
	}{
		"the leading one":          {[]int{2}, []int{1}, "h3"},
		"not the first":            {[]int{1}, []int{2}, "h3"},
		"all but a disproved one":  {[]int{2}, []int{1, 3}, "h2"},
		"another than the leading": {[]int{2}, []int{3}, ""},
		"all":                      {nil, []int{1, 2, 3}, ""},
		"none":                     {[]int{1}, nil, ""},
	} {
		a := tiedAssessment(3, tc.disproved...)
		view := reportRootCauseFromV2(a, nil)
		// Causes of one key are accepted together, so each gets its own.
		accepted := map[string]*ReportAcceptedCause{}
		for i := range view.Hypotheses {
			h := &view.Hypotheses[i]
			if h.CauseKey == "" {
				t.Fatal("no cause key")
			}
			if slices.Contains(tc.accepted, h.Rank) {
				accepted[h.CauseKey] = &ReportAcceptedCause{}
			}
		}
		_, brief := rcaBriefAnswer(&view)
		_, next := (&rcaVerdict{Hypotheses: brief, ranked: view.ranked}).leading(accepted)
		got := ""
		if next != nil {
			got = next.ID
		}
		if got != tc.want {
			t.Errorf("%s: CI names %q", name, got)
		}
		if tc.want == "" {
			continue
		}
		if announced := rcaAnnouncementOf(a, nil, accepted); announced.hypotheses[0].ID != tc.want {
			t.Errorf("%s: the notification names %q", name, announced.hypotheses[0].ID)
		}
	}
}

// The leading cause has a chart whatever its rank, and one that is not disproved leads
// however many equal ones that are stand before it.
func TestRCALeadingCauseHasAChart(t *testing.T) {
	a := tiedAssessment(7, 1, 2, 3, 4, 5, 6)
	if lead := rcaLeadingFirst(a)[0]; lead.ID != "h7" {
		t.Errorf("%s leads", lead.ID)
	}
	if leads := (&rcaNarrator{a: a}).leads(); len(leads) != rcaNarrativeLeads || leads[0].ID != "h7" {
		t.Errorf("%d are named, %s first", len(leads), leads[0].ID)
	}
	charted := rcaChartHypotheses(a)
	if charted[0].ID != "h7" || len(charted) != maxRCAChartHypotheses+len(a.UnexplainedSymptoms) {
		t.Errorf("%d charts, of %s first", len(charted), charted[0].ID)
	}
}

// A flag that is of the cause, as what it explains was cut, is not said of what it explains.
func TestAgentFindingSaysWhatWasThereThroughout(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	a.Anomalies = a.Anomalies[:1]
	a.Anomalies[0].Scope = rca.ScopeLoad
	a.Detection = rca.Detection{Params: rca.DefaultDetectParams, Levels: []rca.LoadLevel{{Start: a.Anomalies[0].Onset, End: a.Anomalies[0].Onset.Add(5 * time.Minute)}}}
	view := reportRootCauseFromV2(a, nil)
	if title := agentRCAFindings("run", &RunArchiveReport{RootCauseView: &view})[0].Title; !strings.HasSuffix(title, "; what it rests on already differed from the baseline run when first judged") {
		t.Error(title)
	}
}

// A user's name that is also one of the engine's codes stays as it is in the reason that
// counts a series' changes.
func TestRCAReasonKeepsANameLikeACode(t *testing.T) {
	a := episodesTestAssessment()
	for i := range a.Anomalies {
		if a.Anomalies[i].Role == rca.RoleSymptom {
			a.Anomalies[i].Series = "transaction/queue_depth/error_rate"
		}
	}
	a.Hypotheses[0].ConfidenceReasons = []string{"the same evidence explains 4 symptoms"}
	view := reportRootCauseFromV2(a, nil)
	const want = "he same evidence explains all 4 changes of queue_depth · error rate"
	if got := view.Hypotheses[0].Reasons; !strings.HasSuffix(got[0], want) {
		t.Errorf("%q", got)
	}
	if text := strings.Join(narrativeLines(view.Narrative), "\n"); !strings.Contains(text, want) {
		t.Error(text)
	}
}

// A ticket says of a cause whose disproof was observed what the reports say.
func TestRCAHandoffOfADisprovedCause(t *testing.T) {
	a := disproofTieAssessment()
	view := reportRootCauseFromV2(a, nil)
	for _, h := range view.Hypotheses {
		ticket := newRCAHandoff(a, &view, h)
		page, disproved := renderRCAHandoffMarkdown(&ticket), h.ID == "h1"
		first, _, _ := strings.Cut(page, "\n## ")
		if strings.Contains(first, "Likely cause") == disproved || strings.Contains(first, "disproof check met") != disproved || strings.Contains(first, "**Caution:** "+strings.Split(rcaDisprovedText, ",")[0]) != disproved {
			t.Errorf("%s: %s", h.ID, first)
		}
	}
}
