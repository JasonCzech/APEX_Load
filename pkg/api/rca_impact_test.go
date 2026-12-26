package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/rcafixture"
	"github.com/jasonczech/apexload/pkg/rca"
)

// impactTestAssessment is the narrative's, with what the engine records of it.
func impactTestAssessment() *rca.Assessment {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	was, is, share := 600.0, 900.0, 62.4
	slow := &a.Anomalies[1]
	slow.ReferenceMedian, slow.ObservedMedian = &was, &is
	impact := rca.ImpactOf(a, a.Hypotheses[0])
	impact.Severity = rca.ImpactCritical
	impact.Reach = &rca.ImpactReach{Of: rca.ImpactOfTransactions, SharePct: &share, Affected: rca.ImpactNames{Count: 1, Names: []string{"Checkout"}},
		Unaffected: rca.ImpactNames{Count: 2, Names: []string{"Browse", "Search"}}, Unjudged: rca.ImpactNames{Count: 1, Names: []string{"Refund"}}, Otherwise: rca.ImpactNames{Count: 1, Names: []string{"Login"}}}
	a.Hypotheses[0].Impact = impact
	return a
}

func TestRCAImpactText(t *testing.T) {
	a := impactTestAssessment()
	view := reportRootCauseFromV2(a, nil)
	want := []string{
		"Critical impact: an SLA was breached, and the transactions affected made up 62% of all completed meanwhile.",
		"Checkout · p95 latency rose from 600 ms to 900 ms (+50%) against the baseline run.",
		"SLA breached: Checkout: p95 duration ≤ 500 ms, observed 900 ms, 400 ms (80%) past it.",
		"Affected 1 of 5 transactions (Checkout), which made up 62% of all completed meanwhile. Not affected: Browse, Search. Not judged: Refund. Also changed or in breach, without being explained by it: Login.",
		"Devices: Pixel 8.",
		"It had recovered 3 min after it began.",
	}
	h := view.Hypotheses[0]
	if !slices.Equal(h.Impact, want) || h.Severity != rca.ImpactCritical || h.Strength() != "high confidence, critical impact" {
		t.Errorf("%s: %s", h.Strength(), strings.Join(h.Impact, "\n"))
	}
	lines := narrativeLines(view.Narrative)
	for _, line := range []string{
		"magnitude: " + want[1] + " It breached Checkout: p95 duration ≤ 500 ms, observed 900 ms, 400 ms (80%) past it. " + want[0],
		"affected: It covers Checkout · p95 latency. " + want[3] + " No supported cause explains Login · error rate. Devices: Pixel 8 (missed 30 of 40); Pixel 9.",
	} {
		if !slices.Contains(lines, line) {
			t.Errorf("no %q in\n%s", line, strings.Join(lines, "\n"))
		}
	}
	fields := map[string]float64{}
	for _, c := range view.Narrative.Claims {
		for _, v := range c.Values {
			if !slices.Contains(c.References, v.Reference) {
				t.Errorf("%+v is of nothing %s refers to", v, c.Kind)
			}
			if c.Kind == rcaClaimMagnitude && v.Value != nil {
				fields[v.Field] = *v.Value
			}
		}
	}
	for field, value := range map[string]float64{"effect": 300, "reference_median": 600, "observed_median": 900, "impact.change_pct": 50, "impact.reach.share_pct": 62.4, "impact.sla.overshoot": 400} {
		if fields[field] != value {
			t.Errorf("%s = %v", field, fields[field])
		}
	}
	// The headline keeps to the size it had: the claims say the rest.
	if !strings.HasPrefix(view.Summary, "Checkout · p95 latency rose by 300 ms, most likely") {
		t.Error(view.Summary)
	}
	// An analysis from before the engine recorded an impact has what it tells.
	old := reportRootCauseFromV2(narrativeTestAssessment(rca.ConfidenceHigh), nil).Hypotheses[0]
	if old.Severity != rca.ImpactMajor || old.Impact[1] != "Checkout · p95 latency rose by 300 ms against the baseline run." || strings.Contains(strings.Join(old.Impact, " "), "Affected") {
		t.Errorf("%+v", old.Impact)
	}
}

// How much of the run was in what failed is not how much of it failed.
func TestRCAImpactOfAnErrorRateSaysTheRate(t *testing.T) {
	a := impactTestAssessment()
	was, is := 0.0, 2.0
	x, i := &a.Anomalies[1], a.Hypotheses[0].Impact
	x.Series, x.Unit = "transaction/Checkout/error_rate", "%"
	i.Unit, i.Before, i.After = "%", &was, &is
	got := reportRootCauseFromV2(a, nil).Hypotheses[0].Impact[0]
	if want := "Critical impact: an SLA was breached, and the transactions affected made up 62% of all completed meanwhile, with Checkout · error rate at 2%."; got != want {
		t.Errorf("%q", got)
	}
}

// What is not linked to a breached limit is said to have breached none only when the
// run did not, which an analysis from before targets were recorded cannot tell.
func TestRCAImpactWithoutABreachOfItsOwn(t *testing.T) {
	failed := rca.Target{ID: "t", Status: rca.TargetFail}
	for name, tc := range map[string]struct {
		change func(*rca.Assessment)
		want   string
	}{
		"passed":                         {func(a *rca.Assessment) { a.Acceptance.Status = rca.AcceptancePassed }, "no SLA was breached."},
		"no criteria":                    {func(a *rca.Assessment) { a.Acceptance.Status = rca.AcceptanceNotConfigured }, "no SLA is set to judge it by, so it may matter more than this says."},
		"breached, by what not recorded": {func(a *rca.Assessment) { a.Acceptance.Status = rca.AcceptanceBreached }, "the run breached an SLA, but nothing links that to what this explains."},
		"another change breached":        {func(a *rca.Assessment) { a.Anomalies[2].Targets = []rca.Target{failed} }, "the run breached an SLA, but nothing links that to what this explains."},
		"a limit without a change":       {func(a *rca.Assessment) { a.StateSymptoms = []rca.StateSymptom{{Target: failed}} }, "the run breached an SLA, but nothing links that to what this explains."},
		"not known":                      {func(*rca.Assessment) {}, "whether an SLA was breached is not known."},
	} {
		a := narrativeTestAssessment(rca.ConfidenceHigh)
		a.Anomalies[1].Targets = nil
		tc.change(a)
		view := reportRootCauseFromV2(a, nil)
		if got := view.Hypotheses[0].Impact[0]; got != "Minor impact: "+tc.want || !strings.Contains(strings.Join(narrativeLines(view.Narrative), "\n"), got) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestRCANarrativeKeepsTheDoubtOfABreach(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	a.Anomalies[1].Targets[0].Ambiguous = true
	if text := strings.Join(narrativeLines(narrativeOf(a)), "\n"); !strings.Contains(text, "400 ms (80%) past it, which may be another group's doing. Minor impact: no limit that fails the run was surely breached.") {
		t.Error(text)
	}
}

// Changes that recovered in between are told apart.
func TestRCAImpactThatCameTwice(t *testing.T) {
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	span := func(id string, from, to float64, recovered bool) rca.Anomaly {
		return rca.Anomaly{ID: id, Series: "transaction/Checkout/p95_ms", Onset: at.Add(time.Duration(from * float64(time.Minute))), End: at.Add(time.Duration(to * float64(time.Minute))), Recovered: recovered, Effect: 300, Unit: "ms"}
	}
	gaveWay := func(x rca.Anomaly) rca.Anomaly {
		x.Superseded = true
		return x
	}
	for name, tc := range map[string]struct {
		anomalies []rca.Anomaly
		want      string
	}{
		"once":                    {[]rca.Anomaly{span("a", 5, 7, true)}, "It had recovered 2 min after it began."},
		"twice":                   {[]rca.Anomaly{span("b", 16, 18, true), span("a", 5, 7, true)}, "It came in 2 episodes, for 4 min in all over 13 min, and had recovered each time."},
		"twice, and on":           {[]rca.Anomaly{span("a", 5, 7, true), span("b", 16, 18, false)}, "It came in 2 episodes, for 4 min in all over 13 min, and had not recovered the last time when its load level ended."},
		"overlapping":             {[]rca.Anomaly{span("a", 5, 12, true), span("b", 6, 18, true)}, "It had recovered 13 min after it began."},
		"at two levels":           {[]rca.Anomaly{span("a", 5, 10, false), span("b", 11, 18, true)}, "It had recovered. It was seen changed for 12 min in all; whether it lasted in between is not known."},
		"superseded":              {[]rca.Anomaly{gaveWay(span("a", 5, 7, false))}, "It had not recovered when a larger change took over, 2 min after it began."},
		"twice, superseded":       {[]rca.Anomaly{span("a", 5, 7, true), gaveWay(span("b", 16, 18, false))}, "It came in 2 episodes, for 4 min in all over 13 min, and had not recovered the last time when a larger change took over."},
		"both parts":              {[]rca.Anomaly{gaveWay(span("a", 5, 7, false)), span("b", 7, 18, false)}, "It had not recovered when its load level ended, 13 min after it began."},
		"beside one that went on": {[]rca.Anomaly{gaveWay(span("a", 5, 18, false)), span("b", 6, 18, false)}, "It had not recovered when its load level ended, 13 min after it began."},
	} {
		a := &rca.Assessment{Outcome: rca.OutcomeSupported, Anomalies: tc.anomalies, Hypotheses: []rca.Hypothesis{{ID: "h", Rank: 1, Signature: "slow_query"}}}
		for _, x := range tc.anomalies {
			a.Hypotheses[0].Symptoms = append(a.Hypotheses[0].Symptoms, x.ID)
		}
		lines := reportRootCauseFromV2(a, nil).Hypotheses[0].Impact
		if got := lines[len(lines)-1]; got != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestRCASizeText(t *testing.T) {
	of := func(was, is float64, unit, pattern string) string {
		return rcaSizeWords(rca.Anomaly{Effect: is - was, Unit: unit, ReferenceMedian: &was, ObservedMedian: &is, Pattern: pattern})
	}
	for want, got := range map[string]string{
		"rose from 0% to 12%":                                           of(0, 12, "%", ""),
		"rose from 0 ms to 40 ms":                                       of(0, 40, "ms", ""),
		"rose from 0.5% to 12% (+11.5 pts)":                             of(0.5, 12, "%", ""),
		"fell from 10/s to 1/s (-90%)":                                  of(10, 1, "1/s", ""),
		"rose from 100 ms to 500 ms (+400%) in short bursts":            of(100, 500, "ms", rca.PatternBursts),
		"rose from 100 ms to 104 ms (+4%) for the slowest results only": of(100, 104, "ms", rca.PatternTail),
		"varied more, by 30 ms":                                         of(100, 130, "ms", rca.PatternDispersion),
		"rose by 0.2 ms":                                                of(1000, 1000.2, "ms", ""),
	} {
		if got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
	for want, got := range map[string]string{"0%": rcaPercentText(0), "under 0.1%": rcaPercentText(0.04), "9.5%": rcaPercentText(-9.46), "1,234%": rcaPercentText(1234.4),
		"45 s": rcaLastedText(45 * time.Second), "2 min 5 s": rcaLastedText(125 * time.Second), "1 h 30 min": rcaLastedText(90 * time.Minute), "2 h": rcaLastedText(2 * time.Hour)} {
		if got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
	// A share is not rounded onto the one that makes an impact critical, nor onto all.
	for want, share := range map[string]float64{"just under 50%": 49.7, "50%": 50.2, "just under 100%": 99.6, "100%": 100, "49%": 49.4} {
		if got := rcaReachShareText(share); got != want {
			t.Errorf("%v%% reads %q, not %q", share, got, want)
		}
	}
	level := rca.Anomaly{Series: "transaction/Checkout/p95_ms", Scope: rca.ScopeLevel, Effect: 300, Unit: "ms"}
	if got := rcaSizeText(level); !strings.HasSuffix(got, "against what the lower loads predict.") {
		t.Error(got)
	}
}

// The confidence does not say how bad it was, nor the impact how sure it is; and
// the brief, the narrative and every export give one severity.
func TestRCAImpactSeverityIsOneEverywhere(t *testing.T) {
	brief := map[string]string{rca.ImpactCritical: agentSeverityMajor, rca.ImpactMajor: agentSeverityMajor, rca.ImpactMinor: agentSeverityMinor, rca.ImpactInfo: agentSeverityInfo}
	for severity, title := range rcaImpactTitles {
		a := impactTestAssessment()
		a.Hypotheses[0].Impact.Severity, a.Hypotheses[0].Confidence = severity, rca.ConfidenceLow
		view := reportRootCauseFromV2(a, nil)
		report := consistencyMatrixReport()
		report.RootCauseView = &view
		found := agentRCAFindings("run", report)
		if found[0].Severity != brief[severity] || !strings.Contains(found[0].Title, "("+rcaLowerFirst(title)+")") {
			t.Errorf("%s in the brief: %+v", severity, found[0])
		}
		if !strings.Contains(strings.Join(narrativeLines(view.Narrative), "\n"), title+": ") {
			t.Errorf("%s is not in the narrative", severity)
		}
		if _, top := rcaSummaryAnswer(a); top[0].Severity != severity {
			t.Errorf("%s in the summary: %+v", severity, top)
		}
		for format, text := range rcaExportTexts(t, report, "engineer") {
			if !strings.Contains(text, title+": ") {
				t.Errorf("%s does not say %s", format, title)
			}
		}
		for _, format := range []string{"html", "pdf", "docx", "light"} {
			if text := rcaExportTexts(t, report, "engineer")[format]; !strings.Contains(text, "low confidence, "+rcaLowerFirst(title)) {
				t.Errorf("%s does not put %s beside the title", format, title)
			}
		}
	}
	// Nothing outranks a hypothesis for being first and likely.
	view := reportRootCauseFromV2(narrativeTestAssessment(rca.ConfidenceHigh), nil)
	view.Hypotheses[0].Severity = rca.ImpactMinor
	if got := agentRCAFindings("run", &RunArchiveReport{RootCauseView: &view}); got[0].Severity != agentSeverityMinor {
		t.Errorf("%+v", got[0])
	}
}

// Through the real archive reader: the stored analysis has the impact, judged on
// the archive's own throughput, and a healthy run has none.
func TestRCASyntheticImpact(t *testing.T) {
	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	for _, shape := range []rcafixture.Shape{rcafixture.ShapeStep, rcafixture.ShapeMultiFault} {
		run := syntheticArchive(t, server, store, shape, 1, nil)
		a := completedRCAAssessment(t, server, run.id, map[string]any{})
		view := reportRootCauseFromV2(a, nil)
		h := expectedHypothesis(a, run.Truth.ExpectedSignatures[0])
		if h == nil || h.Impact == nil || h.Impact.Reach == nil {
			t.Fatalf("%s: no impact\n%s", shape, describeSynthetic(run, a))
		}
		i, r := h.Impact, h.Impact.Reach
		t.Logf("%s: %s\n%s", shape, view.Hypotheses[0].Strength(), strings.Join(view.Hypotheses[0].Impact, "\n"))
		if r.Of != rca.ImpactOfTransactions || !slices.Contains(r.Affected.Names, run.Truth.Targets[0].Transaction) || r.SharePct == nil || *r.SharePct <= 0 || *r.SharePct >= 100 {
			t.Errorf("%s: reach %+v", shape, r)
		}
		if i.Before == nil || i.After == nil || i.Severity != rca.ImpactMinor || i.SLA != nil {
			t.Errorf("%s: %+v", shape, i)
		}
	}
	healthy := syntheticArchive(t, server, store, rcafixture.ShapeHealthy, 1, nil)
	for _, h := range completedRCAAssessment(t, server, healthy.id, map[string]any{}).Hypotheses {
		if h.Impact == nil || h.Impact.Severity == rca.ImpactCritical || h.Impact.Severity == rca.ImpactMajor {
			t.Errorf("healthy: %+v", h.Impact)
		}
	}
}
