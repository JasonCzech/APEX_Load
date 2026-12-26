package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Root-cause presentation sources.
const (
	reportRootCauseV1 = "v1"
	reportRootCauseV2 = "v2"
)

// ReportRootCause is the generated root-cause analysis as every report
// format presents it: the dashboard, HTML, PDF, Word and CSV all render this
// one model. It comes from the run's latest completed v2 assessment where
// the project presents v2, and otherwise from the run summary (v1), which has
// observations and no hypothesis (resolveRootCause). Analyst
// findings and run annotations are never part of it.
type ReportRootCause struct {
	// facts are what its causes are compared with another run's by.
	facts rcaCauseFacts
	// observedAll says that nothing was left out of Observations for their number.
	observedAll bool
	// detected says that detection judged the run's series.
	detected bool
	// ranked are its hypotheses as the choice of a leading one reads them.
	ranked []rca.Hypothesis
	// answered is what answers told of the view this one was cut from.
	answered      bool
	Source        string     `json:"source"`
	SchemaVersion string     `json:"schema_version"`
	AnalysisID    string     `json:"analysis_id,omitempty"`
	Revision      int64      `json:"revision,omitempty"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
	Engine        string     `json:"engine,omitempty"`
	// Outcome is v2's outcome or v1's status, which is the run's health.
	Outcome string `json:"outcome"`
	// Summary is v1's summary or v2's narrative headline.
	Summary string `json:"summary"`
	// Decision is what the run leaves to be decided about the release, from its
	// validity, its acceptance and the leading hypothesis's impact; v1 has none.
	Decision string `json:"decision,omitempty"`
	// Narrative tells a v2 assessment claim by claim; v1 has none.
	Narrative *RCANarrative `json:"narrative,omitempty"`
	// Confidence is v1's overall confidence; v2 states it per hypothesis.
	Confidence      string   `json:"confidence,omitempty"`
	Validity        string   `json:"validity,omitempty"`
	ValidityReasons []string `json:"validity_reasons,omitempty"`
	Acceptance      string   `json:"acceptance,omitempty"`
	// ConfidenceModel says what the hypotheses' probabilities come from and how
	// often each confidence word was right on labelled trials; absent while that
	// is not measured.
	ConfidenceModel []string                    `json:"confidence_model,omitempty"`
	Hypotheses      []ReportRootCauseHypothesis `json:"hypotheses"`
	// AttentionHypothesisID is the hypothesis that leads those whose cause the project
	// does not accept, when it accepts the leading one.
	AttentionHypothesisID string `json:"attention_hypothesis_id,omitempty"`
	// ChangeTests say how many of the run's series were tested for changes that
	// chance explains, and how many changes were set aside for it; absent when
	// none were tested.
	ChangeTests []string `json:"change_tests,omitempty"`
	// Observations are what else the run showed: they name no cause and are
	// ranked among none. They are read from the report, not from the analysis.
	Observations []ReportObservation `json:"observations,omitempty"`
	// Faults say which hypotheses follow from which, one line per fault, when
	// any does.
	Faults []string `json:"faults,omitempty"`
	// Unexplained are the symptoms no hypothesis explains.
	Unexplained []string       `json:"unexplained,omitempty"`
	Coverage    []rca.Coverage `json:"coverage,omitempty"`
	// CoverageGuidance is what to connect for the causes that could not be
	// judged.
	CoverageGuidance []ReportCoverageGuidance `json:"coverage_guidance,omitempty"`
	// Contributions say which steps account for each transaction's change.
	Contributions []ReportStepContributions `json:"contributions,omitempty"`
	// Attributions say which phases and calls the time added to each
	// transaction was spent in.
	Attributions []ReportAttribution `json:"attributions,omitempty"`
	// Errors say what failed behind each change.
	Errors []ReportErrorStructure `json:"errors,omitempty"`
	// Targets are the limits the run breached, failures first, each with the
	// changes that breached it or that there was none.
	Targets []ReportBreachedTarget `json:"targets,omitempty"`
	// LoadResponse says what ran out or bends as the load grew, and where.
	LoadResponse []string `json:"load_response,omitempty"`
	// BaselineSelection says which run was chosen as the baseline
	// automatically, or why none was.
	BaselineSelection string `json:"baseline_selection,omitempty"`
	// Changes say what differs in how the run and its baseline were set up,
	// the likeliest cause first: settings by name alone, and no commit.
	Changes []string `json:"changes,omitempty"`
	// ChangesWithBuild are Changes with the commit a changed build came from.
	// Only an analysis's own response has them: no report prints a commit.
	ChangesWithBuild []string `json:"changes_with_build,omitempty"`
	// CausesSummary counts what became of every known cause, or says why the
	// analysis does not tell.
	CausesSummary string `json:"causes_summary,omitempty"`
	// Causes are what became of each cause that could explain a symptom of the
	// run, over all of them: supported ones first, then ruled out by the
	// strength of what contradicts them, then the rest by relevance.
	Causes []ReportRootCauseCause `json:"causes,omitempty"`
	// Considered is what every signature concluded for each symptom.
	Considered  []ReportConsideredCauses `json:"considered,omitempty"`
	Limitations []string                 `json:"limitations,omitempty"`
	// NextActions are v1's, or the next steps of v2's leading hypothesis.
	NextActions []string `json:"next_actions,omitempty"`
	// Notes say why this source was chosen when it is not the one asked for.
	Notes []string `json:"notes,omitempty"`
	// BrowserBaseline is v2's comparison of the run's browser document
	// cohorts with the baseline run's (browser_baseline.v1), when the run
	// had document series.
	BrowserBaseline *ReportBrowserBaseline `json:"browser_baseline,omitempty"`
	// BrowserSelection is v2's browser baseline admission receipt
	// (browser_selection.v1), present even when no baseline comparison ran.
	BrowserSelection *ReportBrowserSelection `json:"browser_selection,omitempty"`
	// Charts draw the leading hypotheses' causes against their symptoms. The
	// documents draw them; the API has them on a route of their own.
	Charts []RCAHypothesisChart `json:"-"`
}

// ReportCoverageGuidance is a cause nothing measured, and what would.
type ReportCoverageGuidance struct {
	Title       string   `json:"title"`
	Text        string   `json:"text"`
	Suggestions []string `json:"suggestions"`
}

// ReportBreachedTarget is one limit the run breached.
type ReportBreachedTarget struct {
	// Target states the limit and what was observed; Status is fail or
	// warning.
	Target string `json:"target"`
	Status string `json:"status"`
	// Findings name the changes that breached it, or say there was none.
	Findings []string `json:"findings"`
}

// reportBreachedTargets gathers a run's breached targets from its changes and
// its state symptoms.
func reportBreachedTargets(a *rca.Assessment) []ReportBreachedTarget {
	var out []ReportBreachedTarget
	at := map[string]int{}
	add := func(t rca.Target, finding string) {
		i, seen := at[t.ID]
		if !seen {
			i = len(out)
			at[t.ID] = i
			out = append(out, ReportBreachedTarget{Target: rcaTargetText(t), Status: t.Status})
			if text := rcaTargetDevicesText(t); text != "" {
				out[i].Findings = append(out[i].Findings, text)
			}
		}
		out[i].Findings = append(out[i].Findings, finding)
	}
	for _, anomaly := range a.Anomalies {
		for _, t := range anomaly.Targets {
			finding := rcaChangeFromText(anomaly)
			if t.Ambiguous {
				finding += ", counted over every group that ran it"
			}
			add(t, finding)
		}
	}
	for _, s := range a.StateSymptoms {
		add(s.Target, firstNonEmpty(rcaStateTexts[s.State], rcaHumanize(s.State)))
	}
	slices.SortStableFunc(out, func(x, y ReportBreachedTarget) int {
		return cmp.Compare(rcaTargetRank(x.Status), rcaTargetRank(y.Status))
	})
	return out
}

func rcaTargetRank(status string) int {
	if status == rca.TargetFail {
		return 0
	}
	return 1
}

// rcaStateTexts say why a breached target has no change.
var rcaStateTexts = map[string]string{
	rca.StateNoOnset:       "No change found at any one steady load: it held throughout, was breached only while the load changed, or drifted too slowly to detect",
	rca.StateLoadDependent: "No change found at any one steady load, but it was much worse at one load than at another",
	rca.StateNotJudged:     "Nothing that measures it was judged over time, so when it began is not known",
}

var rcaComparatorTexts = map[string]string{"lt": "<", "lte": "≤", "gt": ">", "gte": "≥", "eq": "=", "neq": "≠"}

// rcaTargetText states a target's limit and what was observed, as the
// dashboard's rcaTargetText does.
func rcaTargetText(t rca.Target) string {
	unit := t.Unit
	switch unit {
	case "", "%", "1/s":
		unit = strings.TrimPrefix(unit, "1")
	default:
		unit = " " + unit
	}
	name := t.Name + ": "
	// The amounts say the unit.
	measured := t.Metric
	if suffix := map[string]string{"ms": "_ms", "%": "_pct", "tokens/s": "_per_sec", "1/s": "_per_sec"}[t.Unit]; suffix != "" {
		measured = strings.TrimSuffix(measured, suffix)
	}
	if metric := strings.TrimSpace(t.Statistic + " " + strings.ReplaceAll(measured, "_", " ")); t.Source == rca.TargetTransactionSLA {
		name += "met by "
	} else {
		name += metric + " "
	}
	values := []float64{t.Threshold}
	if t.Observed != nil {
		values = append(values, *t.Observed)
	}
	amounts := rcaTargetAmounts(values...)
	text := name + firstNonEmpty(rcaComparatorTexts[t.Comparator], t.Comparator) + " " + amounts[0] + unit
	if t.Observed != nil {
		text += ", observed " + amounts[1] + unit
	}
	return text
}

// rcaTargetDevicesText names the devices that missed a target most, as the
// dashboard's rcaTargetDevicesText does.
func rcaTargetDevicesText(t rca.Target) string {
	if len(t.Devices) == 0 {
		return ""
	}
	var parts []string
	for _, d := range t.Devices {
		parts = append(parts, fmt.Sprintf("%s (%d of %d)", d.Label, d.Missed, d.Judged))
	}
	text := "Missed most on " + strings.Join(parts, ", ")
	if t.MissedElsewhere > 0 {
		text += fmt.Sprintf("; %d more misses on other devices, or on ones not known", t.MissedElsewhere)
	}
	return text
}

// rcaTargetAmounts writes a limit and what was observed to six digits, or as
// many as their whole part has or it takes to tell them apart, and never with
// an exponent (the dashboard's rcaTargetAmounts).
func rcaTargetAmounts(values ...float64) []string {
	out := make([]string, len(values))
	for digits := 6; ; digits++ {
		for i, v := range values {
			whole := 0
			if v != 0 && !math.IsInf(v, 0) && !math.IsNaN(v) {
				whole = int(math.Floor(math.Log10(math.Abs(v)))) + 1
			}
			rounded, err := strconv.ParseFloat(strconv.FormatFloat(v, 'g', max(digits, whole), 64), 64)
			if err != nil {
				rounded = v
			}
			out[i] = strconv.FormatFloat(rounded, 'f', -1, 64)
		}
		if digits >= 17 || len(values) < 2 || values[0] == values[1] || out[0] != out[1] {
			return out
		}
	}
}

// rcaStateEvidenceText says how near its limit a series stayed, as the
// dashboard's rcaStateEvidenceText does.
func rcaStateEvidenceText(e rca.StateEvidence) string {
	return fmt.Sprintf("%s stayed at %d%% of its limit at %s", rcaSeriesTitle(e.Series), int(math.Floor(e.Utilization*100+.5)), e.Level)
}

// rcaRunChangeTexts say what changed since the baseline run. withBuild names
// the commits of a changed build, which no report does.
func rcaRunChangeTexts(changes []rca.RunChange, withBuild bool) []string {
	var out []string
	for _, c := range changes {
		out = append(out, rcaRunChangeText(c, withBuild))
	}
	return out
}

func rcaRunChangeText(c rca.RunChange, withBuild bool) string {
	text := rcaHumanize(c.Kind)
	if c.Subject != "" {
		text += " " + c.Subject
	}
	if c.Scope != rca.ChangeScopeRun {
		text += " of " + c.Scope
	}
	switch {
	case c.Before == rca.ChangeUnrecorded || c.After == rca.ChangeUnrecorded:
		return text + ": not recorded for both runs, so it is not known whether it changed"
	case c.Kind == rca.ChangeBuild && !withBuild || c.Before == "" || c.After == "":
		text += " changed"
	default:
		text += " changed from " + c.Before + " to " + c.After
	}
	switch {
	case c.Context:
		text += ", for context: it shapes the load generators' own traffic, not the devices' link"
	case c.Uncertain && c.Kind == rca.ChangeAppBuild:
		text += ", though nothing confirms that this is what the devices ran"
	case c.Uncertain:
		text += ", which may be of no consequence"
	}
	return text
}

// rcaBaselineSelectionText says which run was chosen as the baseline, as the
// dashboard's rcaBaselineSelectionText does.
func rcaBaselineSelectionText(s *rca.RunBaselineSelection) string {
	switch {
	case s == nil:
		return ""
	case s.Status == rca.BaselineSelected:
		// Said of the runs that were found to be so: others may not have been
		// read, or not listed.
		text := "Run " + s.SelectedTestID + " was chosen as the baseline: the newest earlier run of the scenario at this load that was found valid"
		if s.Acceptance == rca.AcceptanceNotConfigured {
			text += ". None of those found valid had passed an SLA"
		} else {
			text += " and passed its SLA"
		}
		if n := len(s.Rolling); n >= rca.RollingMinRuns {
			text += fmt.Sprintf(". Its levels are judged by how %d such runs differ", n)
		}
		for _, gone := range []bool{false, true} {
			if unread := s.UnreadText(gone); unread != "" {
				text += ". R" + unread[1:]
			}
		}
		if s.InventoryIncomplete {
			text += ". The scenario has more completed runs than were listed, so a newer one may qualify"
		}
		return text + "."
	case s.Status == rca.BaselineScenarioUnrecorded:
		return "No baseline was chosen: the run is of no saved scenario."
	case s.Status == rca.BaselineSelectionIncomplete:
		return "No baseline was chosen: the scenario's earlier runs could not all be judged."
	}
	return fmt.Sprintf("No baseline was chosen: none of the scenario's earlier runs was found to qualify (%d listed, %d opened).", s.InventoryCount, s.Inspected)
}

// rcaLoadResponseText says where a series ran out or bends as the load grew, ""
// when it did neither, as the dashboard's rcaLoadResponseText does.
func rcaLoadResponseText(r rca.LoadResponse) string {
	unit := "VUsers"
	if r.LoadUnit == rca.LoadUnitRate {
		unit = "per second"
	}
	switch {
	case r.Class == rca.ResponseReachesBound && r.BoundAtLoad != nil:
		return fmt.Sprintf("%s reached its limit at %s %s", rcaSeriesTitle(r.Series), rcaTargetAmounts(*r.BoundAtLoad)[0], unit)
	case r.LastGoodLoad != nil && r.FirstDegradedLoad != nil:
		loads := rcaTargetAmounts(*r.LastGoodLoad, *r.FirstDegradedLoad)
		return fmt.Sprintf("%s bends between %s and %s %s (%s fit)", rcaSeriesTitle(r.Series), loads[0], loads[1], unit, r.Quality)
	}
	return ""
}

// rcaFailedStates are the targets the run failed that neither a change nor a
// hypothesis explains.
func rcaFailedStates(a *rca.Assessment) []rca.Target {
	explained := reportHypothesesOf(a.Hypotheses)
	var out []rca.Target
	for _, s := range a.StateSymptoms {
		if s.Target.Status == rca.TargetFail && len(explained[s.Target.ID]) == 0 {
			out = append(out, s.Target)
		}
	}
	return out
}

// ReportStepContributions divides one transaction's change between its
// steps, the largest first, each stated with its share.
type ReportStepContributions struct {
	Change string   `json:"change"`
	Steps  []string `json:"steps"`
	// Hypotheses are the ranks of the hypotheses that explain the change.
	Hypotheses []int `json:"hypotheses,omitempty"`
}

// reportHypothesesOf maps each symptom to the ranks explaining it.
func reportHypothesesOf(hypotheses []rca.Hypothesis) map[string][]int {
	out := map[string][]int{}
	for _, h := range hypotheses {
		for _, id := range h.Symptoms {
			out[id] = append(out[id], h.Rank)
		}
	}
	return out
}

// reportStepContributions states each anomaly's step contributions.
func reportStepContributions(anomalies []rca.Anomaly, ranks map[string][]int) []ReportStepContributions {
	var out []ReportStepContributions
	for _, a := range anomalies {
		if len(a.Contributions) == 0 {
			continue
		}
		item := ReportStepContributions{Change: rcaChangeFromText(a), Hypotheses: ranks[a.ID]}
		for _, c := range a.Contributions {
			item.Steps = append(item.Steps, rcaContributionText(c, strings.HasSuffix(a.Series, "/error_rate")))
		}
		out = append(out, item)
	}
	return out
}

// ReportAttribution divides the time added to one transaction: how much it is,
// then each phase, each call and what is left.
type ReportAttribution struct {
	Change string   `json:"change"`
	Lines  []string `json:"lines"`
	// Hypotheses are the ranks of the hypotheses that explain the change.
	Hypotheses []int `json:"hypotheses,omitempty"`
}

func reportAttributions(a *rca.Assessment, anomalies map[string]rca.Anomaly, ranks map[string][]int) []ReportAttribution {
	var out []ReportAttribution
	for _, x := range a.Attributions {
		change := x.Transaction
		if anomaly, ok := anomalies[x.Symptom]; ok {
			change = rcaChangeFromText(anomaly)
		}
		out = append(out, ReportAttribution{Change: change, Lines: rcaAttributionLines(x), Hypotheses: ranks[x.Symptom]})
	}
	return out
}

var rcaPhaseTitles = map[string]string{
	signatures.PhaseDNS:      "DNS time",
	signatures.PhaseConnect:  "Connect time",
	signatures.PhaseTLS:      "TLS time",
	signatures.PhaseServer:   "Server time",
	signatures.PhaseDownload: "Download time",
	rca.PhaseUnsplit:         "Request time of no known phase",
	rca.PhaseNonRequest:      "Time outside requests",
	rca.PhaseOverlap:         "Overlap between parallel requests",
}

// rcaAttributionLines states an attribution, as the dashboard's
// rcaAttributionLines does. Parts under half a percent are left out.
func rcaAttributionLines(x rca.Attribution) []string {
	effect := func(ms float64) string { return rcaEffectText(rca.Anomaly{Effect: ms, Unit: "ms"}) }
	of := "The mean"
	if x.Basis == rca.AttributionTailMean {
		of = "The mean of the slowest 5%"
	}
	lines := []string{fmt.Sprintf("%s changed by %s over %d instances against %d", of, effect(x.ChangeMs), x.Instances, x.ReferenceInstances)}
	add := func(name string, ms float64, more string) {
		if share := ms / x.ChangeMs * 100; math.Abs(share) >= .5 {
			lines = append(lines, fmt.Sprintf("%s: %s, %.0f%% of the added time%s", name, effect(ms), share, more))
		}
	}
	for _, p := range x.Phases {
		since := ""
		if p.Onset != nil {
			since = ", rising from " + rcaTextTime(*p.Onset)
		}
		add(firstNonEmpty(rcaPhaseTitles[p.Phase], rcaHumanize(p.Phase)), p.DeltaMs, since)
	}
	for _, c := range x.Components {
		name, calls := c.Action, ""
		if c.Dependency != "" {
			name += " (" + c.Dependency + ")"
		}
		if math.Abs(c.CountMs) >= .005*math.Abs(x.ChangeMs) {
			calls = fmt.Sprintf("; %s of it from %.1f calls each instead of %.1f", effect(c.CountMs), c.Calls, c.ReferenceCalls)
		}
		add(name, c.DeltaMs, calls)
	}
	add("Other calls, time outside requests and overlap", x.ResidualMs, "")
	return lines
}

// rcaAddedTimeText says how much of the time added to a hypothesis's symptom
// was spent where it says the cause is, or is empty when that is not known. It
// is where the time went, never that the cause is proven. The dashboard's
// rcaAddedTimeText does the same.
func rcaAddedTimeText(h rca.Hypothesis) string {
	if h.ExplainsPct == nil {
		return ""
	}
	share := fmt.Sprintf("%.0f%%", *h.ExplainsPct)
	switch {
	case *h.ExplainsPct >= 99.5:
		// Beside time that fell it can be more than all.
		share = "All"
	case *h.ExplainsPct < .5:
		share = "None"
	}
	added := "the added mean time"
	if h.ExplainsBasis == rca.AttributionTailMean {
		added = "the time added to the slowest 5%"
	}
	var phases []string
	for _, phase := range h.ExplainsPhases {
		if phase != rca.PhaseUnsplit {
			phases = append(phases, signatures.PhaseLabel(phase))
		}
	}
	in := "calls to "
	if len(phases) > 0 {
		in = "the " + strings.Join(phases, ", ") + " time of calls to "
	}
	return fmt.Sprintf("%s of %s was spent in %s%s", share, added, in, strings.Join(h.ExplainsWhere, ", "))
}

// rcaChangeText names an anomaly's change and what it is measured against.
func rcaChangeText(a rca.Anomaly) string {
	return fmt.Sprintf("%s (%s, against %s)", rcaSeriesTitle(a.Series), rcaEffectText(a), rcaAgainstText(a))
}

// rcaChangeFromText is rcaChangeText with when the change began, which alone
// tells two alike changes of one series apart.
func rcaChangeFromText(a rca.Anomaly) string {
	if a.Onset.IsZero() {
		return rcaChangeText(a)
	}
	return rcaChangeText(a) + " from " + rcaTextTime(a.Onset)
}

// rcaAgainstText is what an anomaly's change is measured against.
func rcaAgainstText(a rca.Anomaly) string {
	switch a.Scope {
	case rca.ScopeLoad:
		return "the baseline run"
	case rca.ScopeLevel:
		return "what the lower loads predict"
	}
	return "earlier intervals at the same load"
}

// ReportErrorStructure is which results are behind one change: whether all or
// only the slowest moved, the kinds of failure, the first of the kind that
// rose most, and whether successful requests slowed too.
type ReportErrorStructure struct {
	Change  string   `json:"change"`
	Details []string `json:"details"`
	// Hypotheses are the ranks of the hypotheses that explain the change.
	Hypotheses []int `json:"hypotheses,omitempty"`
}

func reportErrorStructure(anomalies []rca.Anomaly, ranks map[string][]int) []ReportErrorStructure {
	var out []ReportErrorStructure
	for _, a := range anomalies {
		if details := rcaErrorDetails(a); len(details) > 0 {
			out = append(out, ReportErrorStructure{Change: rcaChangeFromText(a), Details: details, Hypotheses: ranks[a.ID]})
		}
	}
	return out
}

// rcaErrorClassTitles name the engine's error taxonomy.
var rcaErrorClassTitles = map[string]string{
	engine.ErrorClassAppCrash:         "app crashes",
	engine.ErrorClassAppNotResponding: "app not responding",
	engine.ErrorClassAssertion:        "failed assertions",
	engine.ErrorClassConnection:       "connection errors",
	engine.ErrorClassHTTP4xx:          "HTTP 4xx errors",
	engine.ErrorClassHTTP5xx:          "HTTP 5xx errors",
	engine.ErrorClassOther:            "other errors",
	engine.ErrorClassResourceLimit:    "load generator limits",
	engine.ErrorClassSessionLost:      "lost sessions",
	engine.ErrorClassTimeout:          "timeouts",
}

var rcaSuccessShiftTexts = map[string]string{
	rca.SuccessAlsoSlowed:   "Successful requests slowed too",
	rca.SuccessFailuresOnly: "Successful requests did not move with it: the change is in the failed ones",
	rca.SuccessSlowed:       "Successful requests slowed: the fall comes from the failed ones",
	rca.SuccessInsufficient: "Too few successful requests to say whether they slowed too",
}

var rcaShapeTexts = map[string]string{
	rca.ShapeWhole:        "Typical results moved with the slowest",
	rca.ShapeTail:         "Only the slowest results moved",
	rca.ShapeBimodal:      "Results split into a fast and a slow group",
	rca.ShapeUndetermined: "Neither clearly all results moved nor only the slowest",
}

// rcaShapeText says which part of the results a latency change moved, as the
// dashboard's rcaShapeText does, or is empty when no percentile is known.
func rcaShapeText(s *rca.Shape) string {
	if s == nil {
		return ""
	}
	var changes []string
	for _, p := range []struct {
		name   string
		change *float64
	}{{"p50", s.P50Change}, {"p95", s.P95Change}, {"p99", s.P99Change}} {
		if p.change != nil {
			// Rounded first, half up as JavaScript does, so none is "-0%".
			changes = append(changes, fmt.Sprintf("%s %+d%%", p.name, int(math.Floor(*p.change*100+.5))))
		}
	}
	if len(changes) == 0 {
		return ""
	}
	return fmt.Sprintf("%s: %s (%d results)", firstNonEmpty(rcaShapeTexts[s.Kind], rcaHumanize(s.Kind)), strings.Join(changes, ", "), s.Samples)
}

// rcaErrorDetails states which results are behind an anomaly, and what failed,
// one line each, as the dashboard's rcaErrorDetails does.
func rcaErrorDetails(a rca.Anomaly) []string {
	var lines []string
	if shape := rcaShapeText(a.Shape); shape != "" {
		lines = append(lines, shape)
	}
	for _, e := range a.Errors {
		title, ok := rcaErrorClassTitles[e.Class]
		if !ok {
			title = rcaHumanize(e.Class)
		}
		mostly := ""
		if e.StatusCode > 0 {
			mostly = fmt.Sprintf(" (mostly %d)", e.StatusCode)
		}
		lines = append(lines, fmt.Sprintf("%s%s: %.0f%% of the failures, %s", rcaSentence(title), mostly, e.SharePct, rcaEffectText(rca.Anomaly{Effect: e.DeltaPts, Unit: "%"})))
	}
	if first := a.FirstFailure; first != nil {
		line := "First at " + rcaTextTime(first.At)
		if first.Action != "" {
			line += " in " + first.Action
		}
		if first.StatusCode > 0 {
			line += fmt.Sprintf(", HTTP %d", first.StatusCode)
		}
		if first.Signature != "" {
			line += ": " + first.Signature
		}
		lines = append(lines, line)
	}
	if a.SuccessShift != "" {
		lines = append(lines, firstNonEmpty(rcaSuccessShiftTexts[a.SuccessShift], rcaHumanize(a.SuccessShift)))
	}
	return lines
}

// rcaContributionText states one contribution, as the dashboard's
// rcaContributionText does.
func rcaContributionText(c rca.Contribution, failures bool) string {
	name := c.Action
	if c.Node == "" {
		switch {
		case failures:
			name = "Other steps, and failures no step reported"
		case c.SharePct < 0:
			name = "Other steps and overlap between parallel steps"
		default:
			name = "Other steps and time outside requests"
		}
	}
	amount := rcaEffectText(rca.Anomaly{Effect: c.DeltaMs, Unit: "ms"}) + " mean"
	if failures {
		amount = fmt.Sprintf("%+.0f failures", c.DeltaErrors)
	}
	return fmt.Sprintf("%s: %s, %.0f%% of the change", name, amount, c.SharePct)
}

// ReportConsideredCauses is what each applicable signature concluded about
// one symptom.
type ReportConsideredCauses struct {
	// Symptom names the change and when it began, or the target missed.
	Symptom string                  `json:"symptom"`
	Causes  []ReportConsideredCause `json:"causes"`
	// NotApplicable is how many causes cannot explain this kind of change.
	NotApplicable int `json:"not_applicable,omitempty"`
}

// ReportConsideredCause is one signature's conclusion: Verdict is the engine's
// (supported, contradicted or missing_evidence), and Status what that makes of
// the cause, as in ReportRootCauseCause.
type ReportConsideredCause struct {
	Title   string   `json:"title"`
	Verdict string   `json:"verdict"`
	Status  string   `json:"status"`
	Reasons []string `json:"reasons,omitempty"`
}

// ReportBrowserSelection presents the assessment's browser baseline admission
// receipt (browser_selection.v1) and candidate rejections.
type ReportBrowserSelection struct {
	Version        string                          `json:"version"`
	Policy         string                          `json:"policy,omitempty"`
	Status         string                          `json:"status"`
	InventoryCount int                             `json:"inventory_count"`
	SelectedTestID string                          `json:"selected_test_id,omitempty"`
	SelectedDigest string                          `json:"selected_digest,omitempty"`
	ReceiptDigest  string                          `json:"receipt_digest,omitempty"`
	Reasons        []string                        `json:"reasons,omitempty"`
	Rejected       []rca.BrowserCandidateRejection `json:"rejected,omitempty"`
	Summary        string                          `json:"summary"`
}

func reportBrowserSelectionFromV2(sel *rca.BrowserBaselineSelection, receiptDigest string) *ReportBrowserSelection {
	if sel == nil {
		return nil
	}
	out := &ReportBrowserSelection{
		Version:        sel.Version,
		Policy:         sel.Policy,
		Status:         sel.Status,
		InventoryCount: sel.InventoryCount,
		SelectedTestID: sel.SelectedTestID,
		SelectedDigest: sel.SelectedDigest,
		ReceiptDigest:  receiptDigest,
		Reasons:        append([]string(nil), sel.Reasons...),
	}
	for _, rej := range sel.Rejected {
		out.Rejected = append(out.Rejected, rca.BrowserCandidateRejection{
			TestID:  rej.TestID,
			Digest:  rej.Digest,
			Reasons: append([]string(nil), rej.Reasons...),
		})
	}
	out.Summary = reportBrowserSelectionSummary(out)
	return out
}

func reportBrowserSelectionSummary(s *ReportBrowserSelection) string {
	parts := []string{fmt.Sprintf("Browser baseline selection (%s, %s): %d candidate%s inspected", s.Version, strings.ToLower(rcaHumanize(s.Status)), s.InventoryCount, pluralSuffix(s.InventoryCount))}
	if s.Policy != "" {
		parts = append(parts, "policy "+s.Policy)
	}
	if s.SelectedTestID != "" {
		sel := "selected " + s.SelectedTestID
		if s.SelectedDigest != "" {
			sel += " (" + s.SelectedDigest + ")"
		}
		parts = append(parts, sel)
	}
	if s.ReceiptDigest != "" {
		parts = append(parts, "receipt "+s.ReceiptDigest)
	}
	return strings.Join(parts, ", ") + "."
}

// ReportBrowserBaseline presents the assessment's browser baseline: how many
// document cohorts were scored against the baseline run at the same load,
// how many moved, and the ones that did.
type ReportBrowserBaseline struct {
	Version string `json:"version"`
	Status  string `json:"status"`
	// Baseline names the baseline run the cohorts were compared with.
	Baseline  string `json:"baseline,omitempty"`
	Compared  int    `json:"compared"`
	Anomalies int    `json:"anomalies"`
	Unscored  int    `json:"unscored"`
	// Summary is the one-line account every format prints.
	Summary string `json:"summary"`
	// Findings describe each anomaly, strongest first; the first
	// reportBrowserBaselineFindings are kept.
	Findings    []string `json:"findings,omitempty"`
	Limitations []string `json:"limitations,omitempty"`
	// Qualification states how the comparison was qualified: the baseline
	// run's own qualification when it is not fully qualified, the browser
	// policy it followed, the current buckets it excluded and why, and why
	// cohorts were left unscored (each "reason: count").
	Qualification []string `json:"qualification,omitempty"`
}

// reportBrowserBaselineFindings bounds the anomalies a report lists.
const reportBrowserBaselineFindings = 10

// reportBrowserBaselineFromV2 presents a browser baseline, or nil without one.
func reportBrowserBaselineFromV2(b *rca.BrowserBaseline) *ReportBrowserBaseline {
	if b == nil {
		return nil
	}
	out := &ReportBrowserBaseline{Version: b.Version, Status: b.Status, Baseline: b.Baseline.TestID, Findings: []string{}, Limitations: []string{}}
	for _, r := range b.Results {
		switch r.State {
		case rca.BrowserBaselineAnomaly:
			out.Compared++
			out.Anomalies++
			if len(out.Findings) < reportBrowserBaselineFindings {
				out.Findings = append(out.Findings, reportBrowserBaselineFinding(r))
			}
		case rca.BrowserBaselineWithinRange:
			out.Compared++
		default:
			out.Unscored++
		}
	}
	for _, l := range b.Limitations {
		out.Limitations = append(out.Limitations, rcaLimitationText(l))
	}
	if q := b.Baseline.Qualification; q != "" && q != rca.BaselineQualified {
		line := fmt.Sprintf("Baseline run %s %s", b.Baseline.TestID, q)
		if len(b.Baseline.Reasons) > 0 {
			line += ": " + rcaCodesText(b.Baseline.Reasons)
		}
		out.Qualification = append(out.Qualification, line)
	}
	if b.Policy != "" {
		out.Qualification = append(out.Qualification, "Browser policy "+b.Policy)
	}
	for _, reason := range slices.Sorted(maps.Keys(b.Excluded)) {
		out.Qualification = append(out.Qualification, fmt.Sprintf("Excluded %s: %d bucket%s", strings.ReplaceAll(reason, "_", " "), b.Excluded[reason], pluralSuffix(int(b.Excluded[reason]))))
	}
	unscored := map[string]int{}
	for _, r := range b.Results {
		if r.State != rca.BrowserBaselineAnomaly && r.State != rca.BrowserBaselineWithinRange && r.Reason != "" {
			unscored[r.Reason]++
		}
	}
	for _, reason := range slices.Sorted(maps.Keys(unscored)) {
		out.Qualification = append(out.Qualification, fmt.Sprintf("Unscored %s: %d cohort%s", strings.ReplaceAll(reason, "_", " "), unscored[reason], pluralSuffix(unscored[reason])))
	}
	out.Summary = reportBrowserBaselineSummary(out)
	return out
}

// reportBrowserBaselineFinding states one cohort anomaly: the cohort and
// level, its p75, and the baseline range it left.
func reportBrowserBaselineFinding(r rca.BrowserBaselineResult) string {
	cohort := strings.ToUpper(r.Metric)
	if len(r.Evidence) > 0 {
		if locator := r.Evidence[0].Locator; strings.Contains(locator, "#") {
			cohort = locator[strings.Index(locator, "#")+1:]
		}
	}
	direction := "higher"
	if r.Direction == rca.DirectionDecrease {
		direction = "lower"
	}
	value := func(v float64) string {
		if strings.EqualFold(r.Unit, "ms") {
			return fmt.Sprintf("%.0f ms", v)
		}
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), ".")
	}
	return fmt.Sprintf("%s at %s: p75 %s, %s than the baseline's expected %s to %s", cohort, r.Level, value(r.Current), direction, value(r.ExpectedLow), value(r.ExpectedHigh))
}

// reportBrowserBaselineSummary is the browser baseline's one-line account.
func reportBrowserBaselineSummary(b *ReportBrowserBaseline) string {
	against := "a baseline run"
	if b.Baseline != "" {
		against = "baseline run " + b.Baseline
	}
	anomalies := "anomalies"
	if b.Anomalies == 1 {
		anomalies = "anomaly"
	}
	return fmt.Sprintf("Browser baseline (%s, %s): %d cohort%s compared with %s at the same load, %d %s, %d unscored.", b.Version, strings.ToLower(rcaHumanize(b.Status)), b.Compared, pluralSuffix(b.Compared), against, b.Anomalies, anomalies, b.Unscored)
}

// ReportRootCauseHypothesis is one ranked explanation: a v2 hypothesis or a
// v1 finding.
type ReportRootCauseHypothesis struct {
	ID    string `json:"id,omitempty"`
	Rank  int    `json:"rank"`
	Title string `json:"title"`
	// CauseKey names the cause in every run of the scenario; v1 findings have
	// none.
	CauseKey string `json:"cause_key,omitempty"`
	// Accepted is set while the project accepts the cause. It changes nothing of
	// what the analysis concluded.
	Accepted *ReportAcceptedCause `json:"accepted,omitempty"`
	// Confidence is set for v2 hypotheses. Severity is how much what a v2
	// hypothesis explains cost the run (critical, major, minor or info), whatever
	// its confidence, and a v1 finding's own.
	Confidence string `json:"confidence,omitempty"`
	Severity   string `json:"severity,omitempty"`
	// Probability is how likely a leading cause that scored like this one is
	// right, by ConfidenceModel, and ProbabilityText says it; absent without a
	// model and on all but the first, for which alone it was measured.
	Probability     *float64 `json:"probability,omitempty"`
	ProbabilityText string   `json:"probability_text,omitempty"`
	// Impact says the size, the reach and the SLA consequence of what it
	// explains, the severity's reason first.
	Impact []string `json:"impact,omitempty"`
	// breach says that an SLA was surely breached by what it explains.
	breach   bool
	Detail   string   `json:"detail,omitempty"`
	Explains []string `json:"explains,omitempty"`
	// Relation says what the hypothesis follows from, or may, and how many
	// others of its cause were taken into it. Consequence is set when it follows
	// from another.
	Relation    []string `json:"relation,omitempty"`
	Consequence bool     `json:"consequence,omitempty"`
	// AddedTime says how much of the time added to what it explains was spent
	// where the cause is said to be.
	AddedTime string   `json:"added_time,omitempty"`
	Reasons   []string `json:"reasons,omitempty"`
	// ConfidenceLimit says which of Reasons is the doubt about the run that caps the
	// confidence, absent when none does.
	ConfidenceLimit *ReportConfidenceLimit `json:"confidence_limit,omitempty"`
	// Path names the graph nodes from a symptom to its evidence, in order:
	// the transaction, its action, the dependency and what lies behind it.
	Path []string `json:"path,omitempty"`
	// Chain says how the causes began beside what they explain, and then what
	// stayed at its limit.
	Chain         []string `json:"chain,omitempty"`
	Contradicting []string `json:"contradicting,omitempty"`
	Competing     []string `json:"competing,omitempty"`
	Falsification string   `json:"falsification,omitempty"`
	// DisproofStatus is what became of that check (holds, fails or not_checked)
	// and Disproof says it, to follow "Disproof check:". Both are absent in
	// analyses from before the engine made it.
	DisproofStatus string `json:"disproof_status,omitempty"`
	Disproof       string `json:"disproof,omitempty"`
	// NextSteps are what to do about it, at most five: checks, then links, which
	// only an analysis's own response has, then likely fixes. Owner is who can
	// usually do them.
	NextSteps   []ReportNextStep `json:"next_steps,omitempty"`
	Owner       string           `json:"owner,omitempty"`
	Limitations []string         `json:"limitations,omitempty"`
	Evidence    []string         `json:"evidence,omitempty"`
	// Onset is when OnsetSymptom, the symptom the confidence is for, first began,
	// give or take OnsetUncertaintyMs; WindowEnd is when the last of all its
	// symptoms and causes ended. v1 findings have none, and neither has a
	// hypothesis that explains only breached targets without a detected change.
	Onset              *time.Time `json:"onset,omitempty"`
	OnsetUncertaintyMs int64      `json:"onset_uncertainty_ms,omitempty"`
	OnsetSymptom       string     `json:"onset_symptom,omitempty"`
	WindowEnd          *time.Time `json:"window_end,omitempty"`
	// Episodes is how often OnsetSymptom came, absent when it came once. Recovery
	// says whether it had recovered in the end, and EndedAt when that was.
	Episodes int        `json:"episodes,omitempty"`
	Recovery string     `json:"recovery,omitempty"`
	EndedAt  *time.Time `json:"ended_at,omitempty"`
	// DurationNote says how long OnsetSymptom was seen changed where it is not known
	// whether it lasted in between as well: Onset to EndedAt is then no duration, and
	// Episodes the fewest there were.
	DurationNote string `json:"duration_note,omitempty"`
	// PlaceOnly says it is where the symptom's own requests changed, and no more:
	// what caused it there is not known.
	PlaceOnly bool `json:"place_only,omitempty"`
	// leadsAhead is the part of Relation that says why it comes before one ranked
	// above it.
	leadsAhead []string
	// windowStart is when the first of all its symptoms began.
	windowStart *time.Time
	// ChangedThroughout says that nothing began at Onset: what it is of already
	// differed from the baseline run when its load level was first judged.
	ChangedThroughout bool `json:"changed_throughout,omitempty"`
}

// ReportConfidenceLimit points at the reason that limits a confidence.
type ReportConfidenceLimit struct {
	// Reason is its place in the hypothesis's reasons, from 0.
	Reason int `json:"reason"`
	// Times are the start and the end of the doubt, each with how the reason writes it,
	// for a surface to put its own time zone's in its place. They are absent when the
	// doubt is of the whole run.
	Times []RCANarrativeValue `json:"times,omitempty"`
}

// onsetText states when the hypothesis began and how certain that is, in a
// zone it names; empty without an onset.
func (h ReportRootCauseHypothesis) onsetText(location *time.Location) string {
	if h.Onset == nil {
		return ""
	}
	text := formatReportDateTimeIn(h.Onset.Round(time.Second), location) + rcaUncertaintyText(h.OnsetUncertaintyMs)
	if h.OnsetSymptom != "" {
		text += " (" + h.OnsetSymptom + ")"
	}
	if again := rcaEpisodesText(h.Episodes, h.DurationNote); again != "" {
		text += ", " + again
	}
	return text
}

// recoveryText says whether the hypothesis's symptom had recovered, and by when.
func (h ReportRootCauseHypothesis) recoveryText(location *time.Location) string {
	if h.Recovery == "" || h.EndedAt == nil {
		return capitalizeFirst(h.Recovery)
	}
	by := " by "
	if strings.HasPrefix(h.Recovery, "not ") {
		by = ", at "
	}
	return capitalizeFirst(h.Recovery) + by + formatReportDateTimeIn(h.EndedAt.Round(time.Second), location)
}

// rcaUTCTimePattern matches a moment inside a text, as every text but a claim's
// own values writes it, and rcaUTCSpanPattern the times of day between which the
// engine says that a run was in doubt.
var (
	rcaUTCTimePattern = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2} \d{2}:\d{2}(?::\d{2})? UTC\b`)
	rcaUTCSpanPattern = regexp.MustCompile(`\bfrom (\d{2}:\d{2}:\d{2}) to (\d{2}:\d{2}:\d{2}) UTC\b`)
)

// rcaCapDated gives the span a confidence cap states as two times of day its dates,
// from the cap's own window, so that a report can write it in its zone.
func rcaCapDated(text string, limit *rca.ConfidenceCap) string {
	if limit == nil || limit.Window == nil {
		return text
	}
	from, to := limit.Window.Start.UTC(), limit.Window.End.UTC()
	return strings.ReplaceAll(text, "from "+from.Format(time.TimeOnly)+" to "+to.Format(time.TimeOnly)+" UTC",
		"from "+from.Format(rcaTextTimeLayout)+" to "+to.Format(rcaTextTimeLayout))
}

// rcaCapTimes are the moments of the span that caps a hypothesis's confidence, as
// rcaCapDated writes them.
func rcaCapTimes(h rca.Hypothesis) []RCANarrativeValue {
	if h.ConfidenceCap == nil || h.ConfidenceCap.Window == nil {
		return nil
	}
	var out []RCANarrativeValue
	for _, x := range []struct {
		field string
		at    time.Time
	}{{"confidence_cap.window.start", h.ConfidenceCap.Window.Start}, {"confidence_cap.window.end", h.ConfidenceCap.Window.End}} {
		at := x.at.UTC()
		out = append(out, RCANarrativeValue{Reference: h.ID, Field: x.field, At: &at, Text: at.Format(rcaTextTimeLayout)})
	}
	return out
}

// rcaTimesIn writes the moments of a text as a report writes its others, in its
// zone. A span without a date, which rcaCapDated could not give one, stays in UTC, and
// a moment given to the minute gets no seconds.
func rcaTimesIn(text string, location *time.Location) string {
	text = rcaUTCSpanPattern.ReplaceAllStringFunc(text, func(match string) string {
		times := rcaUTCSpanPattern.FindStringSubmatch(match)
		from, err := time.Parse(time.TimeOnly, times[1])
		to, toErr := time.Parse(time.TimeOnly, times[2])
		if err != nil || toErr != nil {
			return match
		}
		return "from " + from.Format("3:04:05 PM") + " to " + to.Format("3:04:05 PM") + " UTC"
	})
	return rcaUTCTimePattern.ReplaceAllStringFunc(text, func(match string) string {
		at, err := time.Parse(rcaTextTimeLayout, match)
		if err == nil {
			return formatReportDateTimeIn(at, location)
		}
		if at, err = time.Parse(rcaTextMinuteLayout, match); err != nil {
			return match
		}
		return at.In(cmp.Or(location, time.UTC)).Format("Jan 2, 2006, 3:04 PM") + " " + reportZoneAbbreviation(location, at)
	})
}

// rcaTextTimeLayout is how a moment is written inside a text, and
// rcaTextMinuteLayout one that is only known, or matters, to the minute.
const (
	rcaTextTimeLayout   = "2006-01-02 15:04:05 UTC"
	rcaTextMinuteLayout = "2006-01-02 15:04 UTC"
)

func rcaTextTime(at time.Time) string { return at.UTC().Round(time.Second).Format(rcaTextTimeLayout) }

// rcaUncertaintyText is how far off an onset may be, after its time.
func rcaUncertaintyText(ms int64) string {
	switch {
	case ms <= 0:
		return ""
	case ms < 1000:
		return fmt.Sprintf(" ± %d ms", ms)
	case ms < 120_000:
		return fmt.Sprintf(" ± %d s", (ms+500)/1000)
	}
	return fmt.Sprintf(" ± %d min", (ms+30_000)/60_000)
}

// onsetUncertaintyCell is the uncertainty as the tables state it, empty
// without an onset.
func (h ReportRootCauseHypothesis) onsetUncertaintyCell() string {
	if h.Onset == nil {
		return ""
	}
	return fmt.Sprint(h.OnsetUncertaintyMs)
}

// changedThroughoutCell says, for a hypothesis with an onset, whether what it is of
// was there before the onset, and episodesCell how often it came.
func (h ReportRootCauseHypothesis) changedThroughoutCell() string {
	if h.Onset == nil {
		return ""
	}
	return strconv.FormatBool(h.ChangedThroughout)
}

func (h ReportRootCauseHypothesis) episodesCell() string {
	if h.Onset == nil || h.OnsetSymptom == "" {
		return ""
	}
	return strconv.Itoa(max(h.Episodes, 1))
}

// reportOptionalUTC is a moment as the tables state it (RFC 3339, UTC), or
// empty.
func reportOptionalUTC(at *time.Time) string {
	if at == nil {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

// setSpan sets the hypothesis's onset and window from its anomalies: the first
// onset of the symptom its confidence is for (rcaOnsetSymptom), or the earliest
// cause's when no symptom is left in the assessment, and the latest end of any of
// them. A symptom that is a breached target has no onset, and a cause's does not
// stand in for it.
func (h *ReportRootCauseHypothesis) setSpan(a *rca.Assessment, source rca.Hypothesis, anomalies map[string]rca.Anomaly, breached map[string]rca.Target) {
	undated := slices.ContainsFunc(source.Symptoms, func(id string) bool { _, ok := breached[id]; return ok })
	if course, ok := rcaCourseOf(a, source.Symptoms, rcaOnsetSymptom(a.Anomalies, source)); ok {
		onset := course.first.Onset.UTC()
		h.Onset, h.OnsetUncertaintyMs, h.OnsetSymptom = &onset, course.first.OnsetUncertainty.Milliseconds(), rcaSeriesTitle(course.first.Series)
		h.ChangedThroughout, h.Episodes, h.Recovery = rcaChangedThroughout(a, course.first), course.episodes(), course.recovery()
		h.DurationNote = course.durationNote()
		if end := course.end().UTC(); !course.end().IsZero() {
			h.EndedAt = &end
		}
	}
	causes := make([]string, 0, len(source.Chain))
	for _, step := range source.Chain {
		causes = append(causes, step.From)
	}
	for i, ids := range [][]string{source.Symptoms, causes} {
		for _, id := range ids {
			anomaly, ok := anomalies[id]
			if !ok {
				continue
			}
			if onset := anomaly.Onset.UTC(); !anomaly.Onset.IsZero() && (i == 0 || h.OnsetSymptom == "" && !undated) && (h.windowStart == nil || onset.Before(*h.windowStart)) {
				h.windowStart = &onset
				if i > 0 {
					h.Onset, h.OnsetUncertaintyMs, h.ChangedThroughout = &onset, anomaly.OnsetUncertainty.Milliseconds(), rcaChangedThroughout(a, anomaly)
				}
			}
			if end := anomaly.End.UTC(); !anomaly.End.IsZero() && (h.WindowEnd == nil || end.After(*h.WindowEnd)) {
				h.WindowEnd = &end
			}
		}
	}
}

// attachRootCause sets the report's generated root cause, the run's one answer
// (resolveRootCause). Like the release trend it is attached here, at the
// storage-aware layer, so buildRunArchiveReport stays a pure function of one
// archive.
func (s *Server) attachRootCause(report *RunArchiveReport) {
	if report == nil || report.Manifest == nil {
		return
	}
	report.RootCauseView = s.resolveRootCause(strings.TrimSpace(report.Manifest.TestID), report).View
}

// attachRootCauseApplies records whether the run's rca section renders
// (EX5.4): when the project's root-cause gate is on (the page presents or
// computes analyses) or the run has a saved, completed analysis. Otherwise
// the export lists the section under "Not captured", as the page says
// root-cause analysis is not enabled. Without a store it is left unknown.
func (s *Server) attachRootCauseApplies(report *RunArchiveReport) {
	if s == nil || s.store == nil || report == nil || report.Manifest == nil {
		return
	}
	project := normalizeProjectID(report.Manifest.Provenance.ProjectID)
	gates := projectAnalysisGates(s.store, project)
	applies := gates.RootCause.Present || gates.RootCause.Enabled
	if !applies {
		if store, ok := s.store.(storage.RCAStore); ok {
			if testID := strings.TrimSpace(report.Manifest.TestID); testID != "" {
				latest, err := store.LatestCompletedRCAAnalysis(project, testID)
				if err != nil {
					// A read that failed says nothing either way: the
					// section stays, as it does without a store.
					slog.Warn("archive report: saved root-cause analyses unavailable", "test", testID, "err", err)
					return
				}
				applies = latest != nil
			}
		}
	}
	report.RootCauseApplies = &applies
}

// reportRootCauseApplies is the rca section's applicability: unknown counts
// as applying, so a render without a store keeps the section.
func reportRootCauseApplies(d *runArchiveHTMLReportData) bool {
	return d == nil || d.Report == nil || d.Report.RootCauseApplies == nil || *d.Report.RootCauseApplies
}

// rcaArchiveChangedNote says a run's archive changed after its analysis read it.
const rcaArchiveChangedNote = "This analysis judged an earlier revision of the run's archive; evidence archived since is not in it. Re-analyze the run to include it."

// latestRootCauseV2 reads the run's latest completed v2 assessment: nil
// without an error when none completed.
func (s *Server) latestRootCauseV2(project, testID string) (*ReportRootCause, error) {
	store, ok := s.store.(storage.RCAStore)
	if !ok {
		return nil, errors.New("root-cause analysis storage unavailable")
	}
	if testID == "" {
		return nil, nil
	}
	latest, err := store.LatestCompletedRCAAnalysis(project, testID)
	if err != nil || latest == nil {
		return nil, err
	}
	var payload rcaAnalysisPayload
	if err := json.Unmarshal(latest.Payload, &payload); err != nil {
		return nil, fmt.Errorf("analysis %s is unreadable: %w", latest.ID, err)
	}
	if payload.Assessment == nil {
		return nil, fmt.Errorf("analysis %s has no assessment", latest.ID)
	}
	view := reportRootCauseFromV2(payload.Assessment, latest.CompletedAt)
	view.Charts = rcaChartsOf(payload)
	view.facts = rcaCauseFactsOf(payload)
	if s.rcaArchiveChanged(context.Background(), testID, payload) {
		view.Notes = append(view.Notes, rcaArchiveChangedNote)
	}
	s.markAccepted(project, &view)
	return &view, nil
}

// rcaShareText is a share as a percentage, to at most a tenth.
func rcaShareText(share float64) string {
	return strconv.FormatFloat(math.Round(share*1000)/10, 'f', -1, 64) + "%"
}

// rcaConfidenceModelLines say what a confidence model was fitted to and what
// each word stands for, or nothing without one.
func rcaConfidenceModelLines(m *rca.ConfidenceModel) []string {
	if m == nil {
		return nil
	}
	lines := []string{fmt.Sprintf("Model %s was fitted to %d labelled trial%s and checked on %d other%s.", m.Version, m.CalibrationTrials, pluralSuffix(m.CalibrationTrials), m.HeldOutTrials, pluralSuffix(m.HeldOutTrials))}
	for _, word := range []string{rca.ConfidenceHigh, rca.ConfidenceMedium, rca.ConfidenceLow} {
		name := rcaHumanize(word) + " confidence"
		at := slices.IndexFunc(m.Tiers, func(t rca.ConfidenceTier) bool { return t.Word == word })
		if at < 0 {
			if word != rca.ConfidenceLow {
				lines = append(lines, name+": not given, for the labelled trials do not support it.")
			}
			continue
		}
		tier := m.Tiers[at]
		text := name + ": "
		if tier.MinimumProbability > 0 {
			text += "a probability of at least " + rcaShareText(tier.MinimumProbability) + "; "
		}
		if p := tier.Precision; p != nil {
			text += fmt.Sprintf("right in %d of the %d other trials that had it (%s, 95%% interval %s to %s).", p.Successes, p.Total, rcaShareText(p.Value), rcaShareText(p.Low), rcaShareText(p.High))
		} else {
			text += fmt.Sprintf("how often it is right was not measured, for fewer than %d of the other trials had it.", rca.MinWordTrials)
		}
		lines = append(lines, text)
	}
	return lines
}

// rcaChangeTestLines say, for the symptoms and for the causes, how many tests
// for a change were made, what could not be tested or was never looked at, and
// what was set aside as chance.
func rcaChangeTestLines(tests []rca.DetectionTests) []string {
	var lines []string
	for _, t := range tests {
		if t.Tested+t.Untested+t.Skipped == 0 {
			continue
		}
		family := "Symptoms"
		if t.Family == rca.RoleCause {
			family = "Causes"
		}
		count := func(n int, one, many string) string {
			if n == 1 {
				return "1 " + one
			}
			return formatReportCount(int64(n)) + " " + many
		}
		text := fmt.Sprintf("%s: %s for a change; %s not tested, with too little data to compare", family, count(t.Tested, "test", "tests"), count(t.Untested, "series", "series"))
		if t.Skipped > 0 {
			text += "; " + count(t.Skipped, "series", "series") + " not looked at, as the analysis reached its limits first"
		}
		text += "; " + count(t.Rejected, "change", "changes") + " set aside as chance."
		if t.Tested > 0 {
			text += " Of the tests that passed, about " + rcaShareText(t.Level) + " at most are chance. That is not corrected for series that move together, so it can be more."
			if t.Family == rca.RoleSymptom {
				text += " A change that breached a target is kept whether or not it passed."
			}
		}
		lines = append(lines, text)
	}
	return lines
}

// rcaProbabilityText is a hypothesis's probability in words, or nothing without
// one.
func rcaProbabilityText(probability *float64) string {
	if probability == nil {
		return ""
	}
	return "about " + rcaShareText(*probability) + " of the labelled trials' leading causes that scored like this one were right"
}

// probabilityCell is the hypothesis's probability for a table: a share of one.
func (h ReportRootCauseHypothesis) probabilityCell() string {
	if h.Probability == nil {
		return ""
	}
	return strconv.FormatFloat(*h.Probability, 'f', -1, 64)
}

// reportRootCauseFromV2 presents a v2 assessment.
func reportRootCauseFromV2(a *rca.Assessment, completedAt *time.Time) ReportRootCause {
	anomalies := make(map[string]rca.Anomaly, len(a.Anomalies))
	for _, anomaly := range a.Anomalies {
		anomalies[anomaly.ID] = anomaly
	}
	breached := make(map[string]rca.Target, len(a.StateSymptoms))
	for _, s := range a.StateSymptoms {
		breached[s.Target.ID] = s.Target
	}
	words := newRCASeriesWords(a)
	label := func(id string) string {
		if anomaly, ok := anomalies[id]; ok {
			return words.title(anomaly.Series)
		}
		if target, ok := breached[id]; ok {
			return rcaTargetText(target)
		}
		return id
	}
	held := make(map[string]rca.StateEvidence, len(a.StateEvidence))
	for _, e := range a.StateEvidence {
		held[e.ID] = e
	}
	nodes := make(map[string]string, len(a.Graph.Nodes))
	for _, node := range a.Graph.Nodes {
		nodes[node.ID] = node.Label
	}
	narrative := newRCANarrative(a, words)
	view := ReportRootCause{
		Source: reportRootCauseV2, SchemaVersion: a.SchemaVersion, AnalysisID: a.AnalysisID, Revision: a.Revision, CompletedAt: completedAt,
		Engine: a.Inputs.Engine, Outcome: a.Outcome, Summary: narrative.Headline, Narrative: narrative,
		Validity: a.Validity.Verdict, ValidityReasons: append([]string{}, a.Validity.Reasons...), Acceptance: a.Acceptance.Status,
		ConfidenceModel: rcaConfidenceModelLines(a.ConfidenceModel), ChangeTests: rcaChangeTestLines(a.Detection.Tests),
		Hypotheses: []ReportRootCauseHypothesis{}, Coverage: append([]rca.Coverage{}, a.Coverage...),
	}
	facts := rcaCauseFactsOf(rcaAnalysisPayload{Assessment: a})
	view.facts, view.ranked = facts, rcaRanked(a)
	view.detected = a.Detection.Status == rca.DetectionComplete || a.Detection.Status == rca.DetectionPartial
	for _, h := range rcaLeadingFirst(a) {
		cause, _ := facts.of(h.ID)
		out := ReportRootCauseHypothesis{
			ID: h.ID, CauseKey: cause.CauseKey, Rank: h.Rank, Title: rcaSignatureTitle(h.Signature), Confidence: h.Confidence, Probability: h.Probability, ProbabilityText: rcaProbabilityText(h.Probability),
			Falsification: rcaDisproofCondition(a, h), PlaceOnly: rcaIsPlace(h), AddedTime: rcaAddedTimeText(h), Relation: append(rcaLeadsAheadOf(a, h), rcaHypothesisRelations(h, a.Hypotheses)...), leadsAhead: rcaLeadsAheadOf(a, h), Consequence: h.SecondaryTo != "",
		}
		out.setSpan(a, h, anomalies, breached)
		if impact := rcaImpactOf(a, h); impact != nil {
			out.Severity, out.Impact = impact.Severity, rcaImpactLines(a, h, impact, anomalies[impact.Symptom])
			out.breach = impact.SLA != nil && impact.SLA.Status == rca.TargetFail && !impact.SLA.Ambiguous
		}
		if f := h.FalsificationResult; f != nil {
			out.DisproofStatus, out.Disproof = f.Status, rcaDisproofText(f, words)
		}
		plan := rcaPlanOf(a, h)
		out.NextSteps, out.Owner = plan.steps(), plan.owner
		if len(view.Hypotheses) == 0 {
			for _, step := range out.NextSteps {
				view.NextActions = append(view.NextActions, step.Text)
			}
		}
		for _, reason := range rcaConfidenceReasons(a, h) {
			if limit := h.ConfidenceCap; limit != nil && reason == limit.Reason {
				out.ConfidenceLimit = &ReportConfidenceLimit{Reason: len(out.Reasons), Times: rcaCapTimes(h)}
			}
			out.Reasons = append(out.Reasons, rcaCapDated(words.say(reason, rcaReasonText), h.ConfidenceCap))
		}
		if out.PlaceOnly {
			out.Limitations = append(out.Limitations, rcaLocatesOnlyText)
		}
		for _, limitation := range h.Limitations {
			out.Limitations = append(out.Limitations, words.say(limitation, rcaLimitationSentence))
		}
		symptoms := make([]string, 0, len(h.Symptoms))
		for _, id := range h.Symptoms {
			symptoms = append(symptoms, label(id))
		}
		// A series that changed more than once is one symptom with a count,
		// not the same label repeated.
		out.Explains = rcaCollapseLabels(symptoms)
		if len(h.Path) > 1 {
			for _, id := range h.Path {
				out.Path = append(out.Path, firstNonEmpty(nodes[id], id))
			}
		}
		out.Chain = rcaChainLines(h.Chain, anomalies, label)
		for _, id := range h.States {
			if e, ok := held[id]; ok {
				out.Chain = append(out.Chain, rcaStateEvidenceText(e))
			}
		}
		for _, ref := range h.Contradicting {
			out.Contradicting = append(out.Contradicting, rcaEvidenceText(ref))
		}
		for _, ref := range h.Supporting {
			out.Evidence = append(out.Evidence, rcaEvidenceText(ref))
		}
		for _, name := range h.Competing {
			out.Competing = append(out.Competing, rcaSignatureTitle(name))
		}
		view.Hypotheses = append(view.Hypotheses, out)
	}
	view.Faults = rcaFaultLines(a)
	for _, id := range a.UnexplainedSymptoms {
		view.Unexplained = append(view.Unexplained, label(id))
	}
	view.Unexplained = rcaCollapseLabels(view.Unexplained)
	view.Decision = rcaDecision(a, view.Hypotheses, view.Unexplained)
	ranks := reportHypothesesOf(a.Hypotheses)
	view.Contributions, view.Errors = reportStepContributions(a.Anomalies, ranks), reportErrorStructure(a.Anomalies, ranks)
	view.Attributions = reportAttributions(a, anomalies, ranks)
	view.Targets = reportBreachedTargets(a)
	for _, r := range a.LoadResponse {
		if text := rcaLoadResponseText(r); text != "" {
			view.LoadResponse = append(view.LoadResponse, text)
		}
	}
	view.BaselineSelection = rcaBaselineSelectionText(a.BaselineSelection)
	view.Changes = rcaRunChangeTexts(a.Changes, false)
	causes, notApplicable := rcaCauseFates(a, words)
	view.Causes, view.CausesSummary = causes, rcaCausesSummary(a, causes, notApplicable)
	for _, symptom := range a.Verdicts {
		considered := ReportConsideredCauses{Symptom: label(symptom.Symptom), Causes: []ReportConsideredCause{}, NotApplicable: len(symptom.NotApplicable)}
		if anomaly, ok := anomalies[symptom.Symptom]; ok {
			considered.Symptom = rcaChangeFromText(anomaly)
		} else if _, ok := breached[symptom.Symptom]; !ok && symptom.Series != "" {
			// The change itself was trimmed away.
			considered.Symptom = words.title(symptom.Series)
		}
		for _, v := range symptom.Signatures {
			cause := ReportConsideredCause{Title: rcaSignatureTitle(v.Signature), Verdict: v.Verdict, Status: rcaVerdictStatus(v)}
			for _, reason := range v.Reasons {
				cause.Reasons = append(cause.Reasons, words.say(reason, rcaSentence))
			}
			if len(v.Missing) > 0 {
				var labels []string
				for _, kind := range v.Missing {
					labels = append(labels, guidanceKindLabel(kind))
				}
				cause.Reasons = append(cause.Reasons, "Not measured: "+strings.Join(labels, ", "))
			}
			considered.Causes = append(considered.Causes, cause)
		}
		view.Considered = append(view.Considered, considered)
	}
	for _, g := range a.CoverageGuidance {
		guidance := ReportCoverageGuidance{Title: rcaSignatureTitle(g.Signature), Text: g.Text, Suggestions: []string{}}
		for _, s := range g.Suggestions {
			guidance.Suggestions = append(guidance.Suggestions, s.Text)
		}
		view.CoverageGuidance = append(view.CoverageGuidance, guidance)
	}
	view.BrowserBaseline = reportBrowserBaselineFromV2(a.BrowserBaseline)
	view.BrowserSelection = reportBrowserSelectionFromV2(a.BrowserSelection, a.Inputs.BrowserSelection)
	for _, l := range a.Limitations {
		if ruledOut := slices.IndexFunc(causes, func(c ReportRootCauseCause) bool { return c.Status == rcaCauseRuledOut }); l.Code == rca.LimitationSignaturesUnmeasured && ruledOut >= 0 {
			l.Detail = "apart from what is ruled out, no cause had the evidence that would support it measured through a symptom's window"
		}
		l.Detail = words.say(l.Detail, strings.TrimSpace)
		view.Limitations = append(view.Limitations, rcaLimitationText(l))
	}
	for _, code := range a.Validity.Limitations {
		view.Limitations = append(view.Limitations, rcaHumanize(code))
	}
	return view
}

// reportRootCauseFromV1 presents a run summary. Its findings are what the run
// showed, a breached SLA for one, so they are observations and never hypotheses.
func reportRootCauseFromV1(summary RunRootCauseSummary) ReportRootCause {
	view := ReportRootCause{
		Source: reportRootCauseV1, SchemaVersion: summary.SchemaVersion, Outcome: summary.Status, Summary: summary.Summary,
		Confidence: summary.Confidence, Hypotheses: []ReportRootCauseHypothesis{}, NextActions: append([]string{}, summary.NextActions...),
	}
	for _, finding := range summary.TopFindings {
		observation, _ := reportObservationOf(finding)
		view.Observations = append(view.Observations, observation)
	}
	// One that is full may have been cut.
	view.observedAll = len(summary.TopFindings) < rootCauseMaxTopFindings
	return view
}

// rcaConfidenceSymptom is the symptom a hypothesis's confidence is for. An
// analysis from before the engine recorded it tells only when there is one.
func rcaConfidenceSymptom(h rca.Hypothesis) string {
	if h.ConfidenceSymptom == "" && len(h.Symptoms) == 1 {
		return h.Symptoms[0]
	}
	return h.ConfidenceSymptom
}

// rcaLeadsAheadOf says why the leading hypothesis comes before those ranked above it,
// nothing for any other.
func rcaLeadsAheadOf(a *rca.Assessment, h rca.Hypothesis) []string {
	leads := (&rcaNarrator{a: a}).ties()
	if len(leads) == 0 || h.ID != leads[0].ID {
		return nil
	}
	var before []string
	for _, other := range leads[1:] {
		if other.Rank < h.Rank {
			before = append(before, fmt.Sprintf("#%d", other.Rank))
		}
	}
	if len(before) == 0 {
		return nil
	}
	is := "is"
	if len(before) > 1 {
		is = "are"
	}
	names := rcaListed(before, ", ")
	return []string{"Leads, though " + names + " " + is + " ranked above it on equal evidence, because what would disprove " + names + " was observed"}
}

// rcaHypothesisRelations says what a hypothesis follows from, as the
// dashboard's rcaHypothesisRelations does.
func rcaHypothesisRelations(h rca.Hypothesis, hypotheses []rca.Hypothesis) []string {
	var lines []string
	var maybe []string
	for _, other := range hypotheses {
		name := fmt.Sprintf("#%d %s", other.Rank, rcaSignatureTitle(other.Signature))
		if other.ID == h.SecondaryTo {
			lines = append(lines, "Follows from "+name)
		}
		if slices.Contains(h.PossibleUpstream, other.ID) {
			maybe = append(maybe, name)
		}
	}
	if len(maybe) > 0 {
		lines = append(lines, "May follow from "+strings.Join(maybe, ", ")+", which the evidence does not settle")
	}
	if n := len(h.Variants); n > 0 {
		lines = append(lines, fmt.Sprintf("Includes %d other finding%s of this cause on mostly the same evidence", n, pluralSuffix(n)))
	}
	return lines
}

// rcaFaultLines lists each fault with what follows from it, or nothing when
// nothing does, as the dashboard's rcaFaultLines does.
func rcaFaultLines(a *rca.Assessment) []string {
	names := make(map[string]string, len(a.Hypotheses))
	for _, h := range a.Hypotheses {
		names[h.ID] = fmt.Sprintf("#%d %s", h.Rank, rcaSignatureTitle(h.Signature))
	}
	var lines []string
	chained := false
	for _, f := range a.Faults {
		line := names[f.Root]
		if len(f.Members) > 1 {
			chained = true
			var others []string
			for _, id := range f.Members[1:] {
				others = append(others, names[id])
			}
			line += ", with " + strings.Join(others, ", ")
		}
		lines = append(lines, line)
	}
	if !chained {
		return nil
	}
	return lines
}

// rcaEvidenceText names a piece of evidence: a provider's or the run's own event by its title,
// anything else by where it is archived. The dashboard's rcaEvidenceLabel does
// the same.
func rcaEvidenceText(ref rca.EvidenceRef) string {
	if ref.Title != "" {
		return ref.Title + " (event of " + firstNonEmpty(ref.Source, "a monitor source") + ")"
	}
	return ref.Locator
}

// rcaSignatureTitle names a signature for people.
func rcaSignatureTitle(name string) string {
	return firstNonEmpty(signatures.Title(name), rcaHumanize(name))
}

var rcaMetricTitles = map[string]string{
	"p50_ms":                    "median latency",
	"p95_ms":                    "p95 latency",
	"p99_ms":                    "p99 latency",
	"phase_dns_ms":              "mean DNS time",
	"phase_connect_ms":          "mean connect time",
	"phase_tls_ms":              "mean TLS time",
	"phase_server_ms":           "mean server time",
	"phase_download_ms":         "mean download time",
	"phase_unsplit_ms":          "mean request time of no known phase",
	"phase_non_request_ms":      "mean time outside requests",
	"phase_overlap_ms":          "mean overlap between requests",
	"error_rate":                "error rate",
	"throughput":                "throughput",
	"dns_ms":                    "DNS time",
	"connect_ms":                "connect time",
	"tls_ms":                    "TLS time",
	"server_ms":                 "server time",
	"total_ms":                  "total time",
	"success_p95_ms":            "p95 latency of successes",
	"retry_rate":                "retries",
	"throttled_rate":            "throttled attempts",
	"response_bytes":            "response size",
	"fallback_rate":             "HTTP version fallbacks",
	"new_connection_rate":       "new connections",
	"cpu_pct":                   "CPU",
	"memory_pct":                "memory",
	"mem_pss_mb":                "app memory",
	"battery_temp_c":            "battery temperature",
	"janky_frames_pct":          "janky frames",
	"frame_p90_ms":              "p90 frame time",
	"ui_ms":                     "UI time",
	"launch_cold_ms":            "cold launch time",
	"launch_warm_ms":            "warm launch time",
	"hub_rtt_ms":                "device hub round trip",
	"command_ms":                "device command time",
	"session_failures":          "device sessions not opened",
	"gc_pause_pct":              "garbage collection pauses",
	"ephemeral_port_pct":        "ephemeral ports in use",
	"steal_pct":                 "CPU steal",
	"throttled_pct":             "CPU throttling",
	"net_drops":                 "packets dropped",
	"retransmits":               "TCP retransmits",
	"failover":                  "controller failovers",
	"vuser_restart":             "VUsers started again",
	rca.SeriesGeneratorRefusals: "requests refused by the generator",
	"offset_lag":                "consumer offset lag",
	"age_ms":                    "message age",
	"redelivery_rate":           "redeliveries",
	"ack_ms":                    "acknowledgement time",
	"depth":                     "queue depth",
	"lag":                       "consumer lag at the broker",
	"dead_letter":               "dead-lettered messages",
	"transfer_dead_letter":      "messages dead-lettered in transfer",
	"query_ms":                  "query time",
	"call_ms":                   "call time",
	"first_message_ms":          "time to first message",
	"deadline_exceeded_rate":    "deadlines exceeded",
	"handshake_ms":              "handshake time",
	"ping_rtt_ms":               "ping round trip",
	"write_wait_ms":             "wait to write",
	"reconnects":                "reconnections",
	"enclosing_ms":              "call time with encoding",
	"encoding_ms":               "encoding time",
	"console_error":             "console errors",
	"problem":                   "problems",
	"alert":                     "firing alerts",
	"alert_pending":             "pending alerts",
	"target_down":               "targets down",
	"deployment":                "deployments",
	"eviction":                  "pods evicted",
	"node_condition":            "node conditions",
	"change_event":              "changes",
	"event":                     "events",
	"error_log":                 "error logs",
}

// rcaMessagingMetrics are the measures of a queue whose series IDs say who
// measured them.
var rcaMessagingMetrics = map[string]struct{}{"offset_lag": {}, "age_ms": {}, "redelivery_rate": {}, "ack_ms": {}, "depth": {}, "lag": {}, "dead_letter": {}, "transfer_dead_letter": {}}

// rcaSeriesTitle names a series ID (transaction/<name>/<metric>,
// action/<name>/<metric>, dependency/<label>/<metric>,
// event/<source>/<entity>/<kind> or
// monitor/<provider>/<source>/<metric>/<digest>) for people. It is the only
// code that reads an ID for a name: the dashboard is sent rcaSeriesTitles.
func rcaSeriesTitle(id string) string {
	parts := strings.Split(id, "/")
	if parts[0] == "imported" && len(parts) >= 4 {
		return strings.Join(parts[2:len(parts)-1], "/") + " · imported dataset " + parts[1][:min(len(parts[1]), 8)]
	}
	if parts[0] == "monitor" && len(parts) >= 5 {
		return strings.Join(parts[3:len(parts)-1], "/") + " · " + rcaProviderTitle(parts[1])
	}
	// browser_document/<metric>/<tuple digest>/<statistic>: one measurement
	// tuple (engine, device profile, cohort, phase, group) of a document metric.
	// The digest names the whole tuple, not the runtime cohort a panel's cohort
	// filter takes, so it is labelled as a tuple.
	if parts[0] == rca.SeriesBrowserDocument && len(parts) >= 4 {
		return firstNonEmpty(rcaDocumentMetricTitles[parts[1]], parts[1]) + " " + parts[len(parts)-1] + " · tuple " + parts[2][:min(len(parts[2]), 8)]
	}
	if len(parts) < 3 {
		return id
	}
	metric := parts[len(parts)-1]
	if parts[0] == rca.SeriesEvent && len(parts) >= 4 {
		// event/<source>/<entity>/<kind>
		parts = append([]string{parts[0]}, parts[2:]...)
	}
	// dependency/<label>/messaging/<metric> and
	// dependency/<label>/broker/<consumer group>/<metric>.
	if _, measured := rcaMessagingMetrics[metric]; measured && parts[0] == rca.NodeDependency && len(parts) >= 4 {
		if i := slices.IndexFunc(parts[2:len(parts)-1], func(p string) bool { return p == rca.SeriesMessaging || p == rca.SeriesBroker }) + 2; i >= 2 {
			parts = slices.Delete(slices.Clone(parts), i, i+1)
		}
	}
	// dependency/<protocol>:<target>/<protocol>/<metric>.
	if segment := len(parts) - 2; parts[0] == rca.NodeDependency && segment >= 2 && slices.ContainsFunc(protocolMeasures[:], func(m protocolMeasure) bool { return m.protocol == parts[segment] }) && strings.HasPrefix(parts[1], parts[segment]+":") {
		parts = slices.Delete(slices.Clone(parts), segment, segment+1)
	}
	// transaction/<name>/errors/<class>: one kind of a transaction's failures.
	if title, ok := rcaErrorClassTitles[metric]; ok && len(parts) >= 4 && parts[len(parts)-2] == "errors" && (parts[0] == rca.NodeTransaction || parts[0] == rca.NodeAction) {
		return strings.Join(parts[1:len(parts)-2], "/") + " · " + title
	}
	if title, ok := rcaMetricTitles[metric]; ok {
		metric = title
	} else {
		metric = strings.ReplaceAll(metric, "_", " ")
	}
	name := strings.Join(parts[1:len(parts)-1], "/")
	if parts[0] == rcaJointDimension {
		// action_dimensions/<JSON tuple>/<metric>, the tuple being action,
		// network profile, hierarchy and phase.
		var tuple []string
		if json.Unmarshal([]byte(name), &tuple) == nil {
			name = firstNonEmpty(strings.Join(slices.DeleteFunc(tuple, func(part string) bool { return part == "" }), " · "), name)
		}
	}
	return name + " · " + metric
}

// rcaDocumentMetricTitles name the browser document metrics.
var rcaDocumentMetricTitles = map[string]string{"cls": "CLS", "fcp": "FCP", "inp": "INP", "lcp": "LCP"}

// rcaProviderTitles are the providers whose name for people is not their pack's
// label: a series is Elasticsearch's, not the query pack's.
var rcaProviderTitles = map[string]string{
	monitorprovider.ProviderElasticsearch: "Elasticsearch",
	monitorprovider.ProviderKubernetes:    "Kubernetes",
	monitorprovider.ProviderOpenSearch:    "OpenSearch",
}

// rcaProviderTitle names a monitoring provider for people.
func rcaProviderTitle(provider string) string {
	if title, ok := rcaProviderTitles[provider]; ok {
		return title
	}
	if d, ok := monitorprovider.ByProviderName(provider); ok && d.Label != "" {
		return d.Label
	}
	return provider
}

// rcaNamedSeries are the series IDs an assessment holds, in its fields and in
// the engine's phrases, sorted.
func rcaNamedSeries(a *rca.Assessment) []string {
	seen := map[string]struct{}{}
	add := func(id string) {
		if strings.Contains(id, "/") {
			seen[id] = struct{}{}
		}
	}
	phrases := func(texts ...string) {
		for _, text := range texts {
			for _, id := range rcaDigestSeriesPattern.FindAllString(text, -1) {
				add(id)
			}
		}
	}
	for _, x := range a.Anomalies {
		add(x.Series)
	}
	for _, e := range a.StateEvidence {
		add(e.Series)
	}
	for _, r := range a.LoadResponse {
		add(r.Series)
	}
	for _, c := range a.Capacity {
		add(c.Series)
	}
	for _, symptom := range a.Verdicts {
		add(symptom.Series)
		for _, v := range symptom.Signatures {
			phrases(v.Reasons...)
		}
	}
	for _, h := range a.Hypotheses {
		phrases(h.ConfidenceReasons...)
		phrases(h.Limitations...)
		if h.ConfidenceCap != nil {
			phrases(h.ConfidenceCap.Reason)
		}
	}
	for _, l := range a.Limitations {
		phrases(l.Detail)
	}
	return slices.Sorted(maps.Keys(seen))
}

// rcaSeriesTitles names every series an assessment holds. The dashboard gets
// them with the assessment, so it reads no ID to name one.
func rcaSeriesTitles(a *rca.Assessment) map[string]string {
	if a == nil {
		return nil
	}
	out, placed := map[string]string{}, rcaSeriesWords{titles: rcaPlacedTitles(a)}
	for _, id := range rcaNamedSeries(a) {
		out[id] = placed.title(id)
	}
	return out
}

// rcaCollapseLabels keeps each label once, in first-seen order, counting a
// label that repeats: "Login · error rate (2 changes)".
func rcaCollapseLabels(labels []string) []string {
	counts := map[string]int{}
	order := make([]string, 0, len(labels))
	for _, label := range labels {
		if counts[label] == 0 {
			order = append(order, label)
		}
		counts[label]++
	}
	out := make([]string, 0, len(order))
	for _, label := range order {
		if n := counts[label]; n > 1 {
			label = fmt.Sprintf("%s (%d changes)", label, n)
		}
		out = append(out, label)
	}
	return out
}

// rcaChainLines states a hypothesis's evidence chain one line per cause and
// relation, naming every symptom it reaches, instead of one line per step.
func rcaChainLines(chain []rca.ChainStep, anomalies map[string]rca.Anomaly, label func(string) string) []string {
	type group struct {
		cause, relation, detail string
		targets                 []string
	}
	var groups []*group
	byKey := map[string]*group{}
	for _, step := range chain {
		cause := label(step.From)
		if anomaly, ok := anomalies[step.From]; ok {
			cause += " (" + rcaChainAmounts(anomaly) + ")"
		}
		detail := rcaTemporalText(step.Temporal)
		key := cause + "\x00" + step.Relation + "\x00" + detail
		g, ok := byKey[key]
		if !ok {
			g = &group{cause: cause, relation: step.Relation, detail: detail}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.targets = append(g.targets, label(step.To))
	}
	lines := make([]string, 0, len(groups))
	for _, g := range groups {
		lines = append(lines, g.cause+" "+rcaRelationText(g.relation)+" "+strings.Join(rcaCollapseLabels(g.targets), ", ")+g.detail)
	}
	return lines
}

// rcaChainAmounts say of a cause what it moved between, by how much and from when.
func rcaChainAmounts(x rca.Anomaly) string {
	text := rcaEffectText(x)
	if was, is := x.ReferenceMedian, x.ObservedMedian; was != nil && is != nil && x.Pattern != rca.PatternDispersion && !math.IsNaN(*was+*is) && !math.IsInf(*was+*is, 0) {
		if from, to := rcaQuantityText(*was, x.Unit), rcaQuantityText(*is, x.Unit); from != to {
			text = from + " to " + to + ", " + text
		}
	}
	// One against the baseline run may have been there before it was first judged.
	if !x.Onset.IsZero() && x.Scope != rca.ScopeLoad {
		text += ", changed at " + rcaTextTime(x.Onset) + rcaUncertaintyText(x.OnsetUncertainty.Milliseconds())
	}
	return text
}

// rcaSameEvidencePattern matches how the engine counts what one hypothesis explains.
var rcaSameEvidencePattern = regexp.MustCompile(`\bthe same evidence explains \d+ symptoms\b`)

// rcaConfidenceReasons are why a hypothesis has its confidence, as the engine says
// it, series by ID (rcaSeriesWords.say names them). A series that changed several times
// is one symptom to a reader.
func rcaConfidenceReasons(a *rca.Assessment, h rca.Hypothesis) []string {
	explained := rcaSymptomsOf(a, h)
	if len(explained) != len(h.Symptoms) || len(explained) < 2 || slices.ContainsFunc(explained, func(x rca.Anomaly) bool { return x.Series != explained[0].Series }) {
		return h.ConfidenceReasons
	}
	out := slices.Clone(h.ConfidenceReasons)
	for i, reason := range out {
		out[i] = rcaSameEvidencePattern.ReplaceAllLiteralString(reason, fmt.Sprintf("the same evidence explains all %d changes of %s", len(explained), explained[0].Series))
	}
	return out
}

// rcaDisproofCondition is what would disprove a hypothesis, to follow "would
// disprove it": without the engine's "This is wrong if", and naming the resource.
func rcaDisproofCondition(a *rca.Assessment, h rca.Hypothesis) string {
	text := strings.TrimSpace(h.Falsification)
	if rest, ok := strings.CutPrefix(text, "This is wrong if "); ok {
		text = strings.TrimSuffix(rest, ".")
	}
	if names := rcaRoleNames(a, h, signatures.RoleResource); names != "" {
		text = strings.ReplaceAll(text, "the named resource", names)
	}
	return rcaReasonCodesInWords(text)
}

// rcaCompetingPattern matches the engine's "competing <signature> could not
// be judged" limitation, which names the signature by its identifier.
var rcaCompetingPattern = regexp.MustCompile(`competing ([a-z][a-z0-9_]*) could not be judged`)

// rcaLimitationSentence presents an engine limitation for people: signature
// identifiers become their titles and the sentence starts with a capital.
// Stored analyses keep the engine's wording, so this applies to old ones too.
func rcaLimitationSentence(text string) string {
	text = rcaCompetingPattern.ReplaceAllStringFunc(text, func(match string) string {
		name := rcaCompetingPattern.FindStringSubmatch(match)[1]
		return "the competing cause " + rcaSignatureTitle(name) + " could not be judged"
	})
	return rcaSentence(text)
}

// rcaReasonText states an engine reason for people, naming the signatures it
// lists by their titles; the dashboard's rcaReasonText does the same.
func rcaReasonText(reason string) string {
	if names, ok := strings.CutPrefix(reason, rca.ReasonCauseBehind); ok {
		titles := strings.Split(names, ", ")
		for i, name := range titles {
			titles[i] = rcaCauseNoun(name)
		}
		reason = rca.ReasonCauseBehind + strings.Join(titles, ", ")
	}
	if rest, ok := strings.CutPrefix(reason, "1 other hypotheses are "); ok {
		reason = "1 other hypothesis is " + rest
	}
	return rcaSentence(reason)
}

// rcaSeriesWords puts the series IDs in an engine phrase in words: those the
// assessment lists, and any other provider's or imported one, which ends in its
// digest. The dashboard's rcaSeriesInWords does the same with the titles the
// server sends.
type rcaSeriesWords struct {
	ids *regexp.Regexp
	// titles are of the series whose ID does not say all that tells them apart.
	titles map[string]string
}

func newRCASeriesWords(a *rca.Assessment) rcaSeriesWords {
	words := seriesWordsOf(rcaNamedSeries(a))
	words.titles = rcaPlacedTitles(a)
	return words
}

// title names a series, with what it was measured on where that is known.
func (w rcaSeriesWords) title(id string) string {
	if title, ok := w.titles[id]; ok {
		return title
	}
	return rcaSeriesTitle(id)
}

// rcaPlacedTitles name the provider's series with the entity each was measured on,
// which its ID gives as a digest: two services report one metric. One whose entity
// the analysis does not record is told from its namesakes by its digest.
func rcaPlacedTitles(a *rca.Assessment) map[string]string {
	entities := map[string]string{}
	for _, node := range a.Graph.Nodes {
		if node.Kind == rca.NodeProviderEntity {
			entities[node.ID] = node.Label
		}
	}
	out := map[string]string{}
	place := func(id string, nodes []string) {
		var on []string
		for _, node := range nodes {
			if label := entities[node]; label != "" {
				on = appendUniqueStrings(on, label)
			}
		}
		if len(on) > 0 {
			out[id] = rcaSeriesTitle(id) + " on " + rcaListed(on, ", ")
		}
	}
	for _, x := range a.Anomalies {
		if strings.HasPrefix(x.Series, "monitor/") {
			place(x.Series, x.Nodes)
		}
	}
	alike := map[string][]string{}
	for _, id := range rcaNamedSeries(a) {
		if strings.HasPrefix(id, "monitor/") {
			alike[rcaSeriesTitle(id)] = append(alike[rcaSeriesTitle(id)], id)
		}
	}
	for title, ids := range alike {
		for _, id := range ids {
			if _, placed := out[id]; !placed && len(ids) > 1 {
				digest := id[strings.LastIndex(id, "/")+1:]
				out[id] = title + " (series " + digest[:min(len(digest), 6)] + ")"
			}
		}
	}
	return out
}

func seriesWordsOf(ids []string) rcaSeriesWords {
	slices.Sort(ids)
	// One may begin with another: the longest is the one meant.
	slices.SortStableFunc(ids, func(a, b string) int { return len(b) - len(a) })
	for i, id := range ids {
		ids[i] = regexp.QuoteMeta(id)
	}
	return rcaSeriesWords{ids: regexp.MustCompile(strings.Join(append(ids, rcaDigestSeriesPattern.String()), "|"))}
}

// rcaDigestSeriesPattern matches a provider's or an imported series ID inside a
// phrase: it ends in its digest.
var rcaDigestSeriesPattern = regexp.MustCompile(`\b(?:monitor|imported)/[^/\s]+/.+?/[0-9a-f]{12}\b`)

// say presents an engine phrase with say, its series in words. A series' name is put
// in afterwards, so say changes nothing of it: neither its first letter nor a word in
// it that is also one of the engine's codes.
func (w rcaSeriesWords) say(text string, say func(string) string) string {
	const mark = "\x00"
	var names []string
	text = say(w.ids.ReplaceAllStringFunc(strings.TrimSpace(text), func(id string) string {
		names = append(names, w.title(id))
		return mark + strconv.Itoa(len(names)-1) + mark
	}))
	for i, name := range names {
		text = strings.ReplaceAll(text, mark+strconv.Itoa(i)+mark, name)
	}
	return text
}

// rcaValidityPhrasePattern matches the engine's phrases that list a run's
// validity reason codes: for the whole run, or for the time of a symptom. The
// dashboard's rcaReasonCodesInWords matches the same.
var rcaValidityPhrasePattern = regexp.MustCompile(`(the run is [a-z]+|the run's validity is unknown|the run was [a-z]+ (?:at [0-9]+ separate times )?from [0-9:]+ to [0-9:]+) \(([a-z0-9_]+(?:, [a-z0-9_]+)*)\)`)

// rcaMetricPhrasePattern matches how the engine names a metric of a device, a
// device hub or a load generator: "cpu_pct of Pixel 8 held at least 70%".
var rcaMetricPhrasePattern = regexp.MustCompile(`\b([a-z0-9]+(?:_[a-z0-9]+)+) of `)

var (
	// rcaKindPhrasePattern matches the engine's phrases that list kinds of evidence by
	// their codes, some of which are words of their own ("connect", "pool").
	rcaKindPhrasePattern = regexp.MustCompile(`(^|[;,(:] )((?:[a-z][a-z0-9_]*, )*[a-z][a-z0-9_]*)( (?:was |were )?not (?:judged|measured)\b| stayed within (?:its|their) baselines?\b)`)
	// rcaCodeWordPattern matches a code inside a phrase, and nothing of a name, a path
	// or a series.
	rcaCodeWordPattern = regexp.MustCompile(`(^|[\s(])([a-z][a-z0-9]*(?:_[a-z0-9]+)+)([\s).,;:]|$)`)
)

// rcaPlainCodes say codes the engine writes in a phrase that are no kind of evidence.
var rcaPlainCodes = map[string]string{
	"rca_metric_kind":              "metric kind",
	rca.AnomalyClosedModelSlowdown: "slower pace of a closed load model",
}

// rcaKindsInWords names the kinds of evidence and the other codes in an engine
// phrase. Stored analyses keep the engine's wording, so this covers old ones.
func rcaKindsInWords(text string) string {
	text = strings.ReplaceAll(text, "an rca_metric_kind", "a metric kind") // The article follows the word.
	named := func(code string) (string, bool) {
		if plain, ok := rcaPlainCodes[code]; ok {
			return plain, true
		}
		if _, known := metricsemantics.KindNamed(code); known || runEvidenceKinds[code].label != "" || code == signatures.KindProviderEvent || code == signatures.KindValidityAnomaly {
			return guidanceKindLabel(code), true
		}
		return code, false
	}
	text = rcaKindPhrasePattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := rcaKindPhrasePattern.FindStringSubmatch(match)
		codes := strings.Split(parts[2], ", ")
		for i, code := range codes {
			codes[i], _ = named(code)
		}
		return parts[1] + strings.Join(codes, ", ") + parts[3]
	})
	// A match takes in what parts it from the next code, which the second pass finds.
	for range 2 {
		text = rcaCodeWordPattern.ReplaceAllStringFunc(text, func(match string) string {
			parts := rcaCodeWordPattern.FindStringSubmatch(match)
			if name, ok := named(parts[2]); ok {
				return parts[1] + name + parts[3]
			}
			return match
		})
	}
	return text
}

// rcaReasonCodesInWords says the validity reason codes and the metric codes in
// an engine phrase in words. Stored analyses keep the engine's wording, so this
// covers old ones.
func rcaReasonCodesInWords(text string) string {
	text = rcaMetricPhrasePattern.ReplaceAllStringFunc(text, func(match string) string {
		if title, ok := rcaMetricTitles[strings.TrimSuffix(match, " of ")]; ok {
			return title + " of "
		}
		return match
	})
	text = rcaKindsInWords(text)
	return rcaValidityPhrasePattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := rcaValidityPhrasePattern.FindStringSubmatch(match)
		texts := rcaValidityReasonTexts(strings.Split(parts[2], ", "))
		for i, reason := range texts {
			texts[i] = strings.ToLower(reason[:1]) + reason[1:]
		}
		phrase := parts[1]
		if strings.HasPrefix(phrase, "the run was ") {
			// The engine writes these times in UTC.
			phrase += " UTC"
		}
		return phrase + " (" + strings.Join(texts, "; ") + ")"
	})
}

// rcaSentence capitalizes the first letter of an engine phrase, with its
// validity reason codes in words.
func rcaSentence(text string) string {
	text = strings.TrimSpace(rcaReasonCodesInWords(text))
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// rcaTemporalText is what else a cause and its symptom show of their order, in
// parentheses, "" when that is nothing.
func rcaTemporalText(t *rca.Temporal) string {
	if t == nil {
		return ""
	}
	var parts []string
	if t.OrderBasis == rca.OrderByLag && t.Lag != nil {
		parts = append(parts, fmt.Sprintf("by %.0f to %.0f s", t.Lag.LowSeconds, t.Lag.HighSeconds))
	}
	if t.Dose > 0 {
		parts = append(parts, "larger at the same times")
	}
	if t.CoRecovered {
		parts = append(parts, "ended together")
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

func rcaRelationText(relation string) string {
	return firstNonEmpty(rcaRelationTexts[relation], strings.ReplaceAll(relation, "_", " "))
}

// rcaRelationTexts say how a cause began beside its symptom.
var rcaRelationTexts = map[string]string{
	rca.RelationPrecedes:       "began before",
	rca.RelationPrecedesByLag:  "changed ahead of",
	rca.RelationUnordered:      "began at about the same time as",
	rca.RelationLoadCoincident: "began with a load step, as did",
	rca.RelationSameRequests:   "is measured on the same requests as",
	rca.RelationLeadsTo:        "came first and can lead to",
}

// rcaPatternTexts say how a change that is no step differed.
var rcaPatternTexts = map[string]string{
	rca.PatternBursts: "in short bursts", rca.PatternDispersion: "more variable", rca.PatternTail: "slowest results only",
}

// rcaEffectText states an anomaly's change in its unit.
func rcaEffectText(a rca.Anomaly) string {
	if a.FDRRejected {
		a.FDRRejected = false
		return rcaEffectText(a) + ", within chance"
	}
	if a.Pattern != "" {
		pattern := a.Pattern
		a.Pattern = ""
		return rcaEffectText(a) + ", " + firstNonEmpty(rcaPatternTexts[pattern], strings.ReplaceAll(pattern, "_", " "))
	}
	if a.Recurring {
		a.Recurring = false
		return rcaEffectText(a) + ", recurring"
	}
	if math.IsNaN(a.Effect) || math.IsInf(a.Effect, 0) {
		return "change not recorded"
	}
	sign := ""
	switch {
	case a.Effect > 0:
		sign = "+"
	case a.Effect < 0:
		sign = "-"
	}
	magnitude := math.Abs(a.Effect)
	// Two significant digits under 1, so a small change never reads as zero.
	digits := 2
	if magnitude >= 100 {
		digits = 0
	} else if magnitude >= 10 {
		digits = 1
	} else if magnitude > 0 && magnitude < 1 {
		digits = min(int(math.Ceil(-math.Log10(magnitude)))+1, 6)
	}
	amount := fmt.Sprintf("%.*f", digits, magnitude)
	// Trim only fractional zeros: an integer amount such as 100 keeps its own.
	if strings.Contains(amount, ".") {
		amount = strings.TrimRight(strings.TrimRight(amount, "0"), ".")
	}
	switch a.Unit {
	case "ms":
		return sign + amount + " ms"
	case "%":
		return sign + amount + " pts"
	case "1/s":
		return sign + amount + "/s"
	case "":
		return sign + amount
	}
	return sign + amount + " " + a.Unit
}

// rcaGeneratorMetricPattern matches the metrics a limitation says no generator
// recorded.
var rcaGeneratorMetricPattern = regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)*_pct\b`)

func rcaLimitationText(l rca.Limitation) string {
	if l.Detail == "" {
		return rcaHumanize(l.Code)
	}
	detail := l.Detail
	if l.Code == limitationGeneratorMetricsMissing {
		detail = rcaGeneratorMetricPattern.ReplaceAllStringFunc(detail, func(name string) string { return firstNonEmpty(rcaMetricTitles[name], name) })
	}
	return rcaHumanize(l.Code) + ": " + rcaReasonCodesInWords(detail)
}

// rcaCodeTitles are the codes, mostly of limitations, that their own words do
// not say well. Any other code reads as its words.
var rcaCodeTitles = map[string]string{
	rca.LimitationFDRNotApplied:                  "Changes not tested against chance",
	rca.LimitationFDRCorrelated:                  "Chance is understated for series that wander",
	rca.LimitationTargetUnmatched:                "SLA target unmatched",
	rca.LimitationDeviceSLAUnjoined:              "Device SLA not joined to its devices",
	rca.LimitationDeviceHubRTTUnavailable:        "Device hub round trip not measured",
	rca.ReasonSLANotPassed:                       "SLA not passed",
	rca.ReasonSLANotConfigured:                   "SLA not configured",
	limitationActionsJudged:                      "Actions judged instead of transactions",
	limitationActionDetailCut:                    "Some actions' detail left out",
	rca.LimitationAnomalyTargetsCut:              "Some breached targets not listed",
	rca.LimitationAppBuildUnknown:                "App build not known",
	rca.LimitationArrivalModelUnrecorded:         "Arrival model not recorded",
	rca.LimitationAssessmentTrimmed:              "Stored analysis shortened",
	rca.LimitationAttributionThin:                "Too few results to divide a change",
	rca.LimitationAttributionTruncated:           "Some changes not divided among their calls",
	rca.LimitationBaselineUnmatched:              "Nothing in the baseline run matches this run",
	limitationBrokerEntityUnmatched:              "Broker queues not matched to the run",
	limitationBrowserPartial:                     "Page requests only partly recorded",
	limitationBrowserHostsCut:                    "Some page hosts left out",
	rca.LimitationBrowserSymptomsUnused:          "Page metrics not used as symptoms",
	rca.LimitationBudgetTruncated:                "Analysis budget reached",
	limitationCallMembershipIncomplete:           "Which transaction made each call is not fully known",
	rca.LimitationChainTruncated:                 "Chain of consequences cut short",
	rca.LimitationConfidenceUncalibrated:         "Confidence not calibrated",
	rca.LimitationConfidenceModelStale:           "Confidence model is of another engine",
	limitationConnectionClassUnknown:             "New and reused connections not told apart",
	rca.LimitationCumulativeExcluded:             "Running totals not judged",
	limitationCumulativeSeriesRated:              "Counters read as rates",
	rca.LimitationDataExhaustionUnrecorded:       "Test data running out not recorded",
	limitationDependencyCandidatesCut:            "Some dependencies not measured",
	limitationDependencySparse:                   "Dependencies with too few requests",
	limitationDependencySeriesCut:                "Some dependencies' series left out",
	limitationDependencyDetailCut:                "Some dependencies' detail left out",
	limitationDetectionEvidenceCut:               "Some evidence not read",
	limitationDetectionEvidenceUnreadable:        "Some evidence could not be read",
	rca.LimitationDeviceCohortUnmatched:          "No comparable device in the baseline run",
	rca.LimitationDeviceLabelShared:              "Several devices share one label",
	rca.LimitationDeviceLabelsFolded:             "Some devices not told apart",
	rca.LimitationDeviceLaunchSparse:             "Too few app launches to judge",
	rca.LimitationDeviceLogOmitted:               "Device log not all shown",
	rca.LimitationDeviceMetricSparse:             "Too few device samples to judge",
	rca.LimitationDeviceMetricsIOS:               "Not measured on iOS",
	rca.RuleDeviceSamplesMissing:                 "Too many device samples missing",
	rca.LimitationDeviceSessionRowsExcluded:      "Failed device sessions left out",
	rca.LimitationDroppedResultsUnrecorded:       "Dropped results not recorded",
	limitationEnrichmentPartial:                  "Providers only partly answered",
	limitationEnrichmentUnavailable:              "A provider could not be asked",
	rca.LimitationErrorStructureCut:              "Some kinds of failure left out",
	rca.LimitationGeneratorIdentityUnrecorded:    "Load generators not named in their samples",
	limitationGeneratorFailures:                  "Failures the load generator caused itself",
	limitationGeneratorMetricsMissing:            "Load generator metrics not recorded",
	limitationGeneratorSeriesCut:                 "Some load generators left out",
	rca.LimitationGraphAmbiguous:                 "Dependencies that match several entities",
	limitationGraphEvidenceCut:                   "Run graph built from part of the evidence",
	rca.LimitationGraphTruncated:                 "Run graph cut short",
	rca.LimitationGraphUnapproved:                "Mappings awaiting approval",
	limitationImportedSeriesUnenumerated:         "Imported data that could not be read as series",
	rca.LimitationSharedNames:                    "Names shared by several clusters or environments",
	limitationIntervalDistributionsReconstructed: "Interval distributions rebuilt from the rows",
	rca.LimitationLoadLevelsInsufficient:         "Too few load levels",
	limitationManagementSeriesCut:                "Some broker state left out",
	rca.LimitationMappingOpportunitiesTruncated:  "More mappings to decide than shown",
	limitationMessagingDimensionsCut:             "Some queues and topics left out",
	limitationMetricSemanticsBoundUnit:           "Decided limits in another unit than their metric's",
	limitationMetricSemanticsPolarityUnused:      "Decided directions of replica counts, not applied",
	limitationMetricSemanticsUnmatched:           "Metric decisions that matched nothing in this run",
	limitationMetricSemanticsKeywordOnly:         "Metrics read from their names alone",
	limitationMetricSemanticsOverrideConflict:    "Conflicting decisions on what a metric measures",
	limitationMonitorKindUnsupported:             "Monitor data of a kind that is not read",
	limitationMonitorSemanticsUnknown:            "Metrics whose meaning is not known",
	rca.LimitationPhaseTransfer:                  "Download time not explained",
	limitationProviderEventSample:                "Provider events only partly recorded",
	limitationProviderEventsCut:                  "Some provider events left out",
	limitationRollingBaselineCut:                 "Some earlier runs not read",
	rca.LimitationRollingInterrupted:             "Earlier runs not read in time",
	rca.LimitationRollingInsufficient:            "Too few comparable earlier runs",
	limitationRowWindowsWidened:                  "Counted on wider windows",
	limitationSteadyTimeNotJudged:                "Part of the steady time not judged",
	rca.LimitationChangesTruncated:               "More changes since the baseline than listed",
	rca.LimitationSeriesCoarsened:                "Long series judged on wider buckets",
	rca.LimitationSharedDataGap:                  "Shared test data only partly observed",
	rca.LimitationSharedGenerator:                "Load generator shared with another run",
	rca.LimitationDeviceLossesTruncated:          "Not every device loss listed",
	rca.LimitationShedArrivalsUnrecorded:         "Arrivals not started were not recorded",
	rca.LimitationVerdictsTruncated:              "Some signature verdicts not listed",
	rca.LimitationSignaturesUnmeasured:           "No signature's evidence was measured",
	rca.LimitationSourceBindingBroad:             "Monitor source covers too much to say which part",
	rca.LimitationSourceBindingUnmatched:         "Monitor source bound to a dependency the run lacks",
	rca.LimitationStageSkipped:                   "Analysis stage skipped",
	rca.LimitationStateBoundUnknown:              "Resource limits not known",
	rca.LimitationStateEvidenceTruncated:         "Some resource levels not listed",
	rca.LimitationStateSymptomsCut:               "Some lasting breaches not judged",
	rca.LimitationStepsCut:                       "Some steps not compared",
	rca.LimitationStepsUnnamed:                   "Which requests made up a transaction is not recorded",
	rca.LimitationTemporalPairsCapped:            "Some causes not ordered over the run",
	rca.LimitationThinBuckets:                    "Too few results in some windows",
	rca.LimitationThrottlePeriodsUnrecorded:      "CPU throttling not recorded",
	rca.LimitationWindowsTruncated:               "Some doubtful stretches not listed",
	rca.ReasonNotBeforeStart:                     "Ended after this run began",
	rca.ReasonArchiveUnreadable:                  "Archive not available",
	rca.ReasonEnvironmentChanged:                 "Ran in another environment",
	rca.ReasonRunNotValid:                        "Not a valid run",
	rca.ReasonLevelsChanged:                      "Load levels changed",
	rca.ReasonMixChanged:                         "Transaction mix changed",
	rca.ReasonConfigChanged:                      "Runtime settings changed",
	rca.ReasonConfigUnrecorded:                   "Runtime settings not recorded",
	rca.ReasonPopulationChanged:                  "One run counts transactions and the other actions",
	rca.ReasonScriptUnrecorded:                   "Script not recorded",
	rca.ReasonWorkloadUnrecorded:                 "Workload not recorded",
	rca.BaselineScenarioUnrecorded:               "Scenario not recorded",
}

// rcaOutcomeTitles name what an analysis concluded; v1's statuses read as their
// words.
var rcaOutcomeTitles = map[string]string{
	rca.OutcomeSupported:             "Supported hypotheses",
	rca.OutcomeInsufficientEvidence:  "Insufficient evidence",
	rca.OutcomeNoSupportedHypothesis: "No supported hypothesis",
}

func rcaOutcomeTitle(outcome string) string {
	return firstNonEmpty(rcaOutcomeTitles[outcome], rcaHumanize(outcome))
}

// rcaValidityTitles name a run's validity verdict.
var rcaValidityTitles = map[string]string{
	rca.ValidityValid:   "Valid run",
	rca.ValiditySuspect: "Suspect run",
	rca.ValidityInvalid: "Invalid run",
	rca.ValidityUnknown: "Validity unknown",
}

func rcaValidityTitle(verdict string) string {
	return firstNonEmpty(rcaValidityTitles[verdict], rcaHumanize(verdict))
}

// rcaCodesText names several codes inside a sentence.
func rcaCodesText(codes []string) string {
	texts := make([]string, len(codes))
	for i, code := range codes {
		texts[i] = rcaLowerFirst(rcaHumanize(code))
	}
	return strings.Join(texts, ", ")
}

func rcaHumanize(value string) string {
	if title, ok := rcaCodeTitles[value]; ok {
		return title
	}
	text := strings.TrimSpace(strings.ReplaceAll(value, "_", " "))
	if text == "" {
		return value
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// reportRunSummaryLabel names v1, the run summary, wherever it is shown.
const reportRunSummaryLabel = "Run summary: how healthy the run was, not what caused it"

// reportRootCauseSourceLabel describes where the generated root cause came
// from.
func reportRootCauseSourceLabel(view *ReportRootCause) string {
	if view == nil {
		return "Not available"
	}
	if view.Source == reportRootCauseV2 {
		return fmt.Sprintf("Root-cause v2, analysis revision %d (%s)", view.Revision, view.Engine)
	}
	return reportRunSummaryLabel
}
