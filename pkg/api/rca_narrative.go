package api

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// rcaNarrativeVersion names how an assessment is told. It is not part of the
// engine's version: the narrative is built when an analysis is shown, so stored
// ones gain it, and a change of it, without another analysis. Version 2 says of a
// cause that is only a place that it is one.
const rcaNarrativeVersion = "rca_narrative.v2"

// The narrative's templates: what an assessment has to tell.
const (
	rcaNarrativeSupported    = "supported"
	rcaNarrativeUnsupported  = "no_supported_hypothesis"
	rcaNarrativeNoSymptom    = "no_symptom"
	rcaNarrativeInsufficient = "insufficient_evidence"
)

// The kinds of claim, each the answer to one question.
const (
	rcaClaimWhat      = "what"
	rcaClaimWhen      = "when"
	rcaClaimMagnitude = "magnitude"
	rcaClaimAffected  = "affected"
	rcaClaimCertainty = "certainty"
	rcaClaimRuledOut  = "ruled_out"
	rcaClaimNextCheck = "next_check"
	rcaClaimMissing   = "missing"
)

// rcaClaimTitles label the claims on every surface.
var rcaClaimTitles = map[string]string{
	rcaClaimWhat:      "What happened",
	rcaClaimWhen:      "When",
	rcaClaimMagnitude: "How much",
	rcaClaimAffected:  "What is affected",
	rcaClaimCertainty: "How sure",
	rcaClaimRuledOut:  "Ruled out",
	rcaClaimNextCheck: "What to check next",
	rcaClaimMissing:   "What is missing",
}

// rcaClaimTitle labels a claim.
func rcaClaimTitle(kind string) string { return firstNonEmpty(rcaClaimTitles[kind], rcaHumanize(kind)) }

const (
	// rcaNarrativeItems bounds what a claim lists before it counts the rest.
	rcaNarrativeItems = 3
	// rcaNarrativeLeads bounds the equally supported causes a headline names.
	rcaNarrativeLeads = 3
)

// RCANarrative tells an assessment in order: what happened, when, how much, what
// it affected, how sure that is, what was ruled out, what to check next and what
// is missing. Every surface shows these words and adds none of its own.
type RCANarrative struct {
	Version string `json:"version"`
	// Template is supported, no_supported_hypothesis, no_symptom or
	// insufficient_evidence.
	Template string `json:"template"`
	// Headline is the answer in brief; ReportRootCause.Summary is the same text.
	Headline string              `json:"headline"`
	Claims   []RCANarrativeClaim `json:"claims"`
}

// RCANarrativeClaim is one statement and what it rests on.
type RCANarrativeClaim struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	// References are IDs of the assessment: anomalies, targets, hypotheses, or
	// the analysis itself for what is said of the run as a whole. Only a
	// missing claim may have none.
	References []string            `json:"references,omitempty"`
	Values     []RCANarrativeValue `json:"values,omitempty"`
	// HypothesisID is the hypothesis the claim is about.
	HypothesisID string `json:"hypothesis_id,omitempty"`
}

// RCANarrativeValue is one number or moment a claim states, and the field of the
// reference it is from.
type RCANarrativeValue struct {
	Reference string   `json:"reference"`
	Field     string   `json:"field"`
	Value     *float64 `json:"value,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	// At is set instead of Value for a moment, and Text is how the claim writes
	// it, in UTC, for a surface to put its own time zone's in its place.
	At   *time.Time `json:"at,omitempty"`
	Text string     `json:"text,omitempty"`
}

// textIn is the claim with its moments in a report's time zone.
func (c RCANarrativeClaim) textIn(location *time.Location) string {
	text := c.Text
	for _, v := range c.Values {
		if v.At != nil && v.Text != "" {
			text = strings.ReplaceAll(text, v.Text, formatReportDateTimeIn(v.At.Round(time.Second), location))
		}
	}
	return rcaTimesIn(text, location)
}

// rcaCauseNouns are the signatures whose title does not read as a cause inside a
// sentence; any other is its title, uncapitalized.
var rcaCauseNouns = map[string]string{
	"broker_backlog":         "a broker backlog",
	"capacity_limit":         "a capacity limit",
	"change_introduced":      "a change since the baseline",
	"circuit_breaker":        "an open circuit breaker",
	"cold_start":             "a cold start",
	"deployment_change":      "a deployment",
	"device_app_crash":       "an app crash on the device",
	"device_harness_latency": "a slow device hub",
	"device_memory_growth":   "app memory growth on the device",
	"device_thermal":         "a hot device",
	"device_ui_jank":         "late frames on the device",
	"downstream_errors":      "a failing dependency",
	"downstream_slowdown":    "a slow dependency",
	"load_generator":         "the load generator",
	"network_phase":          "a network phase delay",
	"provider_event":         "a provider event",
	"rebalance":              "a consumer rebalance",
	"slow_query":             "a slow query",
}

// rcaCauseNoun names a signature inside a sentence.
func rcaCauseNoun(name string) string {
	return firstNonEmpty(rcaCauseNouns[name], rcaLowerFirst(rcaSignatureTitle(name)))
}

// rcaLowerFirst uncapitalizes a phrase unless it begins with an acronym.
func rcaLowerFirst(text string) string {
	letters := []rune(text)
	if len(letters) == 0 || len(letters) > 1 && unicode.IsUpper(letters[1]) {
		return text
	}
	letters[0] = unicode.ToLower(letters[0])
	return string(letters)
}

// rcaCausedBy joins a change to the cause named after it. How much it claims
// follows the confidence: only a high one speaks of a cause.
func rcaCausedBy(confidence string) string {
	switch confidence {
	case rca.ConfidenceHigh:
		return "most likely caused by"
	case rca.ConfidenceMedium:
		return "consistent with"
	}
	return "coincided with"
}

// rcaSuspectText ends the headline of a suspect run.
const rcaSuspectText = "The run is suspect."

// rcaDisproved reports a hypothesis whose check for what would disprove it was met.
// Its confidence was judged without that, so no text words it by its confidence alone.
func rcaDisproved(h rca.Hypothesis) bool {
	return h.FalsificationResult != nil && h.FalsificationResult.Status == signatures.FalsificationFails
}

// rcaWordedConfidence is the confidence a hypothesis's cause is worded by.
func rcaWordedConfidence(h rca.Hypothesis) string {
	if rcaDisproved(h) {
		return rca.ConfidenceLow
	}
	return h.Confidence
}

// rcaLocatesOnlyText qualifies a cause that is a place, known from the symptom's
// own requests.
const rcaLocatesOnlyText = "That is where the run's own requests changed; what caused it there is not known."

// rcaIsPlace reports whether a hypothesis is a place where the symptom's own
// requests changed, and no more. One of low confidence only coincided with it.
func rcaIsPlace(h rca.Hypothesis) bool {
	return h.LocatesOnly && (h.Confidence == rca.ConfidenceHigh || h.Confidence == rca.ConfidenceMedium)
}

// rcaListed joins the first few items and counts the others.
func rcaListed(items []string, separator string) string {
	if more := len(items) - rcaNarrativeItems; more > 0 {
		items = append(slices.Clone(items[:rcaNarrativeItems]), fmt.Sprintf("%d more", more))
	}
	return strings.Join(items, separator)
}

func rcaFullStop(text string) string {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasSuffix(text, ".") {
		return text
	}
	return text + "."
}

// rcaNarrator builds a narrative. It reads the assessment alone.
type rcaNarrator struct {
	a         *rca.Assessment
	anomalies map[string]rca.Anomaly
	breached  map[string]rca.Target
	words     rcaSeriesWords
	causes    []ReportRootCauseCause
	// label names a symptom or a cause by its ID.
	label  func(string) string
	claims []RCANarrativeClaim
}

// newRCANarrative tells an assessment. It is pure: the same assessment gives the
// same words.
func newRCANarrative(a *rca.Assessment, words rcaSeriesWords) *RCANarrative {
	n := &rcaNarrator{a: a, anomalies: map[string]rca.Anomaly{}, breached: map[string]rca.Target{}, words: words}
	n.causes, _ = rcaCauseFates(a, words)
	listed := map[string]string{}
	for _, v := range a.Verdicts {
		if v.Series != "" {
			listed[v.Symptom] = words.title(v.Series)
		}
	}
	for _, x := range a.Anomalies {
		n.anomalies[x.ID] = x
	}
	for _, s := range a.StateSymptoms {
		n.breached[s.Target.ID] = s.Target
	}
	n.label = func(id string) string {
		if x, ok := n.anomalies[id]; ok {
			return words.title(x.Series)
		}
		if t, ok := n.breached[id]; ok {
			return rcaTargetText(t)
		}
		// Cut to fit the size limit: its verdicts may still name it.
		return firstNonEmpty(listed[id], "a change no longer listed in the analysis")
	}
	out := &RCANarrative{Version: rcaNarrativeVersion}
	symptoms := n.symptoms()
	switch {
	case a.Outcome == rca.OutcomeSupported && len(a.Hypotheses) > 0:
		out.Template = rcaNarrativeSupported
	case a.Outcome == rca.OutcomeInsufficientEvidence:
		out.Template = rcaNarrativeInsufficient
	case len(symptoms) == 0:
		out.Template = rcaNarrativeNoSymptom
	default:
		out.Template = rcaNarrativeUnsupported
	}
	// What an invalid run measured may be the test's own doing, so that comes
	// before anything it is said to show.
	if a.Validity.Verdict == rca.ValidityInvalid {
		invalid := "The run is invalid" + n.validityReasons() + ", so its results may not describe the system under test."
		out.Headline = invalid + " "
		n.add(rcaClaimCertainty, "", invalid, []string{a.AnalysisID})
	}
	if out.Template == rcaNarrativeSupported {
		out.Headline += n.supported()
	} else {
		out.Headline += n.unsupported(out.Template, symptoms)
	}
	out.Claims = n.claims
	return out
}

func (n *rcaNarrator) add(kind, hypothesis, text string, references []string, values ...RCANarrativeValue) {
	text = rcaFullStop(text)
	if text == "" {
		return
	}
	var refs []string
	for _, id := range references {
		if id != "" && !slices.Contains(refs, id) {
			refs = append(refs, id)
		}
	}
	if len(refs) == 0 && kind != rcaClaimMissing {
		refs = []string{n.a.AnalysisID}
	}
	n.claims = append(n.claims, RCANarrativeClaim{Kind: kind, Text: text, References: refs, Values: values, HypothesisID: hypothesis})
}

// validityReasons are the first reasons behind the run's validity, in
// parentheses.
func (n *rcaNarrator) validityReasons() string {
	var reasons []string
	for _, text := range rcaValidityReasonTexts(n.a.Validity.Reasons) {
		reasons = append(reasons, rcaLowerFirst(text))
	}
	if len(reasons) == 0 {
		return ""
	}
	return " (" + rcaListed(reasons, "; ") + ")"
}

// validity says whether the run's results can be relied on. Of an invalid run that
// is said before anything else.
func (n *rcaNarrator) validity() {
	text := ""
	switch verdict := n.a.Validity.Verdict; verdict {
	case "", rca.ValidityInvalid:
		return
	case rca.ValidityValid:
		text = "The run is valid, so its results can be relied on"
	case rca.ValiditySuspect:
		text = "The run is suspect" + n.validityReasons() + ", so its results may not describe the system under test"
	case rca.ValidityUnknown:
		text = "Whether the run is valid is not known" + n.validityReasons()
	default:
		text = rcaValidityTitle(verdict) + n.validityReasons()
	}
	n.add(rcaClaimCertainty, "", text, []string{n.a.AnalysisID})
}

// symptoms are what the run has to explain, the furthest from its baseline
// first: the changes for the worse in its results that chance does not explain,
// then the limits it breached without one, failures first.
func (n *rcaNarrator) symptoms() []string {
	var changes []rca.Anomaly
	for _, x := range n.a.Anomalies {
		// Assessments from before roles tell a result by its series.
		result := x.Role == rca.RoleSymptom || x.Role == "" && slices.Contains([]string{rca.NodeTransaction, rca.NodeAction, rca.SeriesBrowserDocument}, strings.Split(x.Series, "/")[0])
		if result && !x.FDRRejected && x.ForTheWorse() {
			changes = append(changes, x)
		}
	}
	slices.SortStableFunc(changes, func(x, y rca.Anomaly) int {
		// A reader knows a step by its name, and a device it ran on only by a label.
		if byStep := rcaAuthoredSeries(x.Series); byStep != rcaAuthoredSeries(y.Series) && (strings.HasPrefix(x.Series, rca.SeriesDevice+"/") || strings.HasPrefix(y.Series, rca.SeriesDevice+"/")) {
			if byStep {
				return -1
			}
			return 1
		}
		switch a, b := math.Abs(x.PeakZ), math.Abs(y.PeakZ); {
		case a > b:
			return -1
		case a < b:
			return 1
		}
		return strings.Compare(x.ID, y.ID)
	})
	var ids []string
	for _, x := range changes {
		ids = append(ids, x.ID)
	}
	targets := make([]rca.Target, 0, len(n.a.StateSymptoms))
	for _, s := range n.a.StateSymptoms {
		targets = append(targets, s.Target)
	}
	slices.SortStableFunc(targets, func(x, y rca.Target) int { return rcaTargetRank(x.Status) - rcaTargetRank(y.Status) })
	for _, t := range targets {
		ids = append(ids, t.ID)
	}
	return ids
}

// rcaAuthoredSeries reports a series of a transaction or action of the script.
func rcaAuthoredSeries(id string) bool {
	return strings.HasPrefix(id, rca.NodeTransaction+"/") || strings.HasPrefix(id, rca.NodeAction+"/")
}

// rcaLoadChangeText says between which loads a run was judged, "" for a steady one.
func rcaLoadChangeText(levels []rca.LoadLevel) string {
	load, unit := func(l rca.LoadLevel) float64 { return l.VUsers }, "VUsers"
	if !slices.ContainsFunc(levels, func(l rca.LoadLevel) bool { return l.VUsers > 0 }) {
		load, unit = func(l rca.LoadLevel) float64 { return l.Rate }, "arrivals per second"
	}
	low, high := math.Inf(1), 0.0
	for _, l := range levels {
		if v := load(l); v > 0 {
			low, high = min(low, v), max(high, v)
		}
	}
	if high <= low || math.IsInf(low, 1) {
		return ""
	}
	return fmt.Sprintf(", while the load went between %s and %s %s", rcaLoadNumber(low), rcaLoadNumber(high), unit)
}

// rcaChangeWords says how a series moved, by how much and in which way, without what it
// is measured against.
func rcaChangeWords(x rca.Anomaly) string {
	plain := x
	plain.Pattern, plain.FDRRejected, plain.Recurring = "", false, false
	if x.Effect == 0 || math.IsNaN(x.Effect) || math.IsInf(x.Effect, 0) {
		return "changed"
	}
	amount, verb := strings.TrimLeft(rcaEffectText(plain), "+-"), "rose"
	if x.Effect < 0 {
		verb = "fell"
	}
	switch x.Pattern {
	case rca.PatternBursts:
		return verb + " in short bursts, by " + amount
	case rca.PatternDispersion:
		if x.Effect < 0 {
			return "varied less, by " + amount
		}
		return "varied more, by " + amount
	case rca.PatternTail:
		return verb + " by " + amount + " for the slowest results only"
	}
	return verb + " by " + amount
}

// happened states a symptom as a clause: what moved and by how much, or the
// limit the run breached.
func (n *rcaNarrator) happened(id string) string {
	if x, ok := n.anomalies[id]; ok {
		return rcaSeriesTitle(x.Series) + " " + rcaChangeWords(x)
	}
	if t, ok := n.breached[id]; ok {
		if t.Status == rca.TargetFail {
			return "The run failed a target (" + rcaTargetText(t) + ")"
		}
		return "The run breached a warning limit (" + rcaTargetText(t) + ")"
	}
	return capitalizeFirst(n.label(id)) + " changed"
}

// leads are the first few of ties, for a text to name.
func (n *rcaNarrator) leads() []rca.Hypothesis {
	ties := n.ties()
	return ties[:min(len(ties), rcaNarrativeLeads)]
}

// ties are the hypotheses no other is ranked above for a reason the evidence
// gives: the first, and those of the same confidence and score that neither
// follow from another nor only name what a cause lies behind. When the run's
// validity limits the confidence of only one of two, the evidence for it earned
// more.
func (n *rcaNarrator) ties() []rca.Hypothesis {
	if len(n.a.Hypotheses) == 0 {
		return nil
	}
	top := n.a.Hypotheses[0]
	leads := []rca.Hypothesis{top}
	for _, h := range n.a.Hypotheses[1:] {
		behind := slices.ContainsFunc(h.ConfidenceReasons, func(reason string) bool { return strings.HasPrefix(reason, rca.ReasonCauseBehind) })
		if h.Confidence == top.Confidence && h.Score == top.Score && (h.ConfidenceCap == nil) == (top.ConfidenceCap == nil) && h.SecondaryTo == "" && !behind {
			leads = append(leads, h)
		}
	}
	// One whose disproof was observed leads no other.
	slices.SortStableFunc(leads, func(x, y rca.Hypothesis) int {
		order := func(h rca.Hypothesis) int {
			if rcaDisproved(h) {
				return 1
			}
			return 0
		}
		return order(x) - order(y)
	})
	return leads
}

// rcaLeadingFirst are an assessment's hypotheses with the one its headline leads
// with first and the others by rank. The first is the leading hypothesis on every
// surface: the view, and so each report, the CI record, the tickets and the
// dashboard, has them in this order. The rank of one whose disproof was observed
// stays, though an equal one leads before it.
func rcaLeadingFirst(a *rca.Assessment) []rca.Hypothesis {
	if len(a.Hypotheses) < 2 {
		return a.Hypotheses
	}
	lead := (&rcaNarrator{a: a}).ties()[0]
	at := slices.IndexFunc(a.Hypotheses, func(h rca.Hypothesis) bool { return h.ID == lead.ID })
	return append([]rca.Hypothesis{lead}, slices.Delete(slices.Clone(a.Hypotheses), at, at+1)...)
}

// rcaRanked are an assessment's hypotheses with only what rcaLeadingFirst reads, to be
// kept with a view of it.
func rcaRanked(a *rca.Assessment) []rca.Hypothesis {
	out := make([]rca.Hypothesis, 0, len(a.Hypotheses))
	for _, h := range a.Hypotheses {
		out = append(out, rca.Hypothesis{ID: h.ID, Rank: h.Rank, Confidence: h.Confidence, Score: h.Score, ConfidenceCap: h.ConfidenceCap, ConfidenceReasons: h.ConfidenceReasons,
			SecondaryTo: h.SecondaryTo, FalsificationResult: h.FalsificationResult})
	}
	return out
}

// rcaAttention is the hypothesis that leads those whose cause is not accepted, once
// the leading one's is; "" while it is not, and when none is left.
func rcaAttention(ranked []rca.Hypothesis, accepted func(id string) bool) string {
	all := rcaLeadingFirst(&rca.Assessment{Hypotheses: ranked})
	if len(all) == 0 || !accepted(all[0].ID) {
		return ""
	}
	rest := slices.DeleteFunc(slices.Clone(ranked), func(h rca.Hypothesis) bool { return accepted(h.ID) })
	if len(rest) == 0 {
		return ""
	}
	return rcaLeadingFirst(&rca.Assessment{Hypotheses: rest})[0].ID
}

// supported tells an assessment with a supported hypothesis.
func (n *rcaNarrator) supported() string {
	leads := n.leads()
	// Causes of one symptom are one statement.
	type statement struct {
		symptom string
		count   int
		causes  []string
		worded  string
		// disproved is that what would disprove these was observed.
		disproved bool
	}
	var statements []statement
	var disproved []string
	for _, h := range leads {
		symptom := rcaConfidenceSymptom(h)
		i := slices.IndexFunc(statements, func(s statement) bool {
			return s.symptom == symptom && s.disproved == rcaDisproved(h) && (symptom != "" || s.count == len(h.Symptoms))
		})
		if i < 0 {
			i = len(statements)
			statements = append(statements, statement{symptom: symptom, count: len(h.Symptoms), worded: rcaWordedConfidence(h), disproved: rcaDisproved(h)})
		}
		if rcaDisproved(h) {
			disproved = appendUniqueStrings(disproved, rcaCauseNoun(h.Signature))
		}
		statements[i].causes = append(statements[i].causes, rcaCauseNoun(h.Signature))
	}
	top := leads[0]
	var sentences []string
	for i, s := range statements {
		causes := s.causes[0]
		if last := len(s.causes) - 1; last > 0 {
			causes = strings.Join(s.causes[:last], ", ") + " or " + s.causes[last]
		}
		var text string
		joined, cause := rcaCausedBy(s.worded), s.worded == rca.ConfidenceHigh || s.worded == rca.ConfidenceMedium
		switch {
		case s.symptom == "":
			// An analysis from before the engine said which symptom the
			// confidence is for.
			subject := fmt.Sprintf("At least one of %d changes", s.count)
			if s.count == 0 {
				subject = "A change"
			}
			if cause {
				subject += " is"
			}
			text = subject + " " + joined + " " + causes
		case cause:
			text = n.happened(s.symptom) + ", " + joined + " " + causes
		default:
			text = n.happened(s.symptom) + ", which " + joined + " " + causes
		}
		if i > 0 {
			text = "As well supported: " + text
			if s.disproved && !statements[0].disproved {
				text = "Scored as high: " + strings.TrimPrefix(text, "As well supported: ")
			}
		}
		if top.Confidence != "" && s.worded == top.Confidence {
			text += " (" + top.Confidence + " confidence)"
		}
		sentences = append(sentences, text+".")
	}
	if len(disproved) > 0 {
		text := "What would disprove " + strings.Join(disproved, " and ") + " was observed."
		if !slices.ContainsFunc(statements, func(s statement) bool { return !s.disproved }) {
			text = "The cause is unsettled: " + rcaLowerFirst(text)
		}
		sentences = append(sentences, text)
	}
	var places []string
	for _, h := range leads {
		if rcaIsPlace(h) {
			places = appendUniqueStrings(places, rcaCauseNoun(h.Signature))
		}
	}
	if !slices.ContainsFunc(leads, func(h rca.Hypothesis) bool { return !rcaIsPlace(h) }) {
		sentences = append(sentences, rcaLocatesOnlyText)
	} else if len(places) > 0 {
		sentences = append(sentences, "Of "+strings.Join(places, " and ")+", only the place is known: "+rcaLowerFirst(rcaLocatesOnlyText))
	}
	if n.a.Validity.Verdict == rca.ValiditySuspect {
		sentences = append(sentences, rcaSuspectText)
	}
	for _, h := range leads {
		n.explained(h, len(leads) > 1)
	}
	symptom := n.symptomOf(top)
	// Another lead that explains something else has a time, a size and a reach of
	// its own.
	var told []rca.Hypothesis
	for _, h := range leads {
		if !slices.ContainsFunc(told, func(other rca.Hypothesis) bool { return n.symptomOf(other) == n.symptomOf(h) }) {
			told = append(told, h)
		}
	}
	for _, h := range told {
		n.when(h.ID, n.symptomOf(h), h.Symptoms)
		if onset := rcaOnsetSymptom(n.a.Anomalies, h); onset != n.symptomOf(h) {
			n.when(h.ID, onset, h.Symptoms)
		}
	}
	for _, h := range told {
		n.magnitude(h.ID, n.symptomOf(h))
		if text := rcaAddedTimeText(h); text != "" {
			n.add(rcaClaimMagnitude, h.ID, text, []string{h.ID, h.ExplainsSymptom},
				RCANarrativeValue{Reference: h.ID, Field: "explains_pct", Value: h.ExplainsPct, Unit: "%"})
		}
	}
	for _, h := range told {
		n.affected(h, len(told) > 1, h.ID == told[len(told)-1].ID)
	}
	for _, h := range leads {
		n.confidence(h, len(leads) > 1)
	}
	if n.a.Validity.Verdict != rca.ValidityValid {
		n.validity()
	}
	n.ruledOut(top.ID, symptom)
	for _, h := range leads {
		n.nextChecks(h, len(leads))
	}
	if count := len(top.MappingOpportunityIDs); count > 0 {
		n.add(rcaClaimNextCheck, top.ID, rcaReviewMappingsText(count), append([]string{top.ID}, top.MappingOpportunityIDs...))
	} else if hint := rcaConnectHint(n.a, top); hint != "" {
		n.add(rcaClaimNextCheck, top.ID, hint, []string{top.ID})
	}
	n.missing(symptom)
	return strings.Join(sentences, " ")
}

// nextChecks says what would settle a hypothesis: what would disprove it, unless
// that was looked for, and its playbook's checks, one each when there are several
// hypotheses.
func (n *rcaNarrator) nextChecks(h rca.Hypothesis, of int) {
	f := h.FalsificationResult
	if h.Falsification != "" && (f == nil || f.Status == signatures.FalsificationNotChecked) {
		text := rcaFullStop("Look for what would disprove " + rcaCauseNoun(h.Signature) + ": " + rcaDisproofCondition(n.a, h))
		if f != nil {
			text += " Not checked: " + rcaDisproofReason(f, n.words, strings.TrimSpace)
		}
		n.add(rcaClaimNextCheck, h.ID, text, []string{h.ID})
	}
	plan := rcaPlanOf(n.a, h)
	checks := plan.checks
	if plan.disproved != "" {
		checks = append([]string{plan.disproved}, checks...)
	}
	if of > 1 {
		checks = checks[:min(len(checks), 1)]
	}
	for _, text := range checks {
		if of > 1 {
			text = strings.TrimSuffix(text, ".") + " (for " + rcaCauseNoun(h.Signature) + ")"
		}
		n.add(rcaClaimNextCheck, h.ID, text, []string{h.ID})
	}
}

// explained says what a hypothesis rests on and what can follow from it.
func (n *rcaNarrator) explained(h rca.Hypothesis, several bool) {
	refs := append([]string{h.ID}, h.Symptoms...)
	for _, step := range h.Chain {
		refs = append(refs, step.From)
	}
	lines := rcaChainLines(h.Chain, n.anomalies, n.label)
	for _, e := range n.a.StateEvidence {
		if slices.Contains(h.States, e.ID) {
			refs = append(refs, e.ID)
			lines = append(lines, rcaStateEvidenceText(e))
		}
	}
	text := rcaSignatureTitle(h.Signature) + " is the leading hypothesis"
	if several {
		text = rcaSignatureTitle(h.Signature) + " is one of the leading hypotheses"
	}
	if len(lines) > 0 {
		text += ": " + rcaListed(lines, "; ")
	}
	text += "."
	if rcaIsPlace(h) {
		text += " " + rcaLocatesOnlyText
	}
	var following []string
	for _, other := range n.a.Hypotheses {
		if other.SecondaryTo == h.ID {
			refs = append(refs, other.ID)
			following = append(following, rcaCauseNoun(other.Signature))
		}
	}
	if len(following) > 0 {
		text += " It can account for what follows from it: " + rcaListed(following, ", ") + "."
	}
	n.add(rcaClaimWhat, h.ID, text, refs)
}

// rcaMoment is a time as a claim writes it, with the value that lets a surface
// write it in its own zone.
func rcaMoment(reference, field string, at time.Time) RCANarrativeValue {
	at = at.UTC()
	return RCANarrativeValue{Reference: reference, Field: field, At: &at, Text: formatReportDateTime(at.Round(time.Second))}
}

func rcaNumber(reference, field string, value float64, unit string) []RCANarrativeValue {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return []RCANarrativeValue{{Reference: reference, Field: field, Value: &value, Unit: unit}}
}

// rcaThroughoutTitle labels, in place of an onset, when a change that was there
// throughout was first judged.
const rcaThroughoutTitle = "Already differed from the baseline run when first judged"

// rcaChangedThroughout reports whether a change against the baseline run was there
// when its load level was first judged, so that nothing happened at its onset.
func rcaChangedThroughout(a *rca.Assessment, x rca.Anomaly) bool {
	return x.Scope == rca.ScopeLoad && slices.ContainsFunc(a.Detection.Levels, func(l rca.LoadLevel) bool {
		return !x.Onset.Before(l.Start) && x.Onset.Before(l.End) && x.Onset.Sub(l.Start) <= a.Detection.Params.LevelSettle+2*x.OnsetUncertainty
	})
}

// symptomOf is the symptom a hypothesis is told by.
func (n *rcaNarrator) symptomOf(h rca.Hypothesis) string {
	if id := rcaConfidenceSymptom(h); id != "" {
		return id
	}
	if id := rcaOnsetSymptom(n.a.Anomalies, h); id != "" || len(h.Symptoms) == 0 {
		return id
	}
	return h.Symptoms[0]
}

// when says when a symptom first began, how often it came and whether it
// recovered. among are the symptoms told of with it.
func (n *rcaNarrator) when(hypothesis, id string, among []string) {
	if _, ok := n.anomalies[id]; ok {
		course, ok := rcaCourseOf(n.a, among, id)
		if !ok {
			return
		}
		x := course.first
		id = x.ID
		began := rcaMoment(id, "onset", x.Onset)
		text := rcaSeriesTitle(x.Series) + " began to change at " + began.Text + rcaUncertaintyText(x.OnsetUncertainty.Milliseconds())
		if rcaChangedThroughout(n.a, x) {
			text = rcaSeriesTitle(x.Series) + " already differed from the baseline run when its load level was first judged, at " + began.Text + rcaUncertaintyText(x.OnsetUncertainty.Milliseconds())
		}
		values := []RCANarrativeValue{began}
		if ms := x.OnsetUncertainty.Milliseconds(); ms > 0 {
			values = append(values, rcaNumber(id, "onset_uncertainty_ns", float64(x.OnsetUncertainty.Nanoseconds()), "ns")...)
		}
		if last := course.last(); !last.end.IsZero() {
			ended := rcaMoment(course.ended.ID, "end", last.end)
			values = append(values, ended)
			each, the, by := "", "", " by "
			if again := course.episodesText(); again != "" {
				text += ". It came " + again
				each, the, by = " each time", " the last time", ", the last time by "
				if !course.eachRecovered() {
					each, by = " the last time", " by "
				}
			}
			switch {
			case last.recovered:
				text += " and had recovered" + each + by + ended.Text
			case last.superseded:
				text += " and had not recovered" + the + " by " + ended.Text + ", when a larger change took over"
			default:
				text += " and had not recovered" + the + " when its load level ended at " + ended.Text
			}
			if note := course.durationNote(); note != "" {
				text += ". It was " + note
				values = append(values, rcaNumber(id, "seen_changed_ns", float64(course.seen().Nanoseconds()), "ns")...)
			}
		}
		n.add(rcaClaimWhen, hypothesis, text, []string{id, course.ended.ID}, values...)
		return
	}
	for _, s := range n.a.StateSymptoms {
		if s.Target.ID == id {
			n.add(rcaClaimWhen, hypothesis, firstNonEmpty(rcaStateTexts[s.State], rcaHumanize(s.State)), []string{id})
		}
	}
}

// magnitude says how large a symptom is and which limits it breached.
func (n *rcaNarrator) magnitude(hypothesis, id string) {
	var impact *rca.Impact
	refs := []string{id}
	if i := slices.IndexFunc(n.a.Hypotheses, func(h rca.Hypothesis) bool { return h.ID == hypothesis }); i >= 0 {
		if impact = rcaImpactOf(n.a, n.a.Hypotheses[i]); impact != nil {
			refs = append(refs, hypothesis)
		}
	}
	// verdict is what the size, the SLA and the reach together amount to.
	verdict := func() (string, []RCANarrativeValue) {
		if impact == nil {
			return "", nil
		}
		var values []RCANarrativeValue
		for _, v := range []struct {
			field, unit string
			value       *float64
		}{{"impact.change_pct", "%", impact.ChangePct}, {"impact.reach.share_pct", "%", rcaImpactShare(impact)}} {
			if v.value != nil {
				values = append(values, rcaNumber(hypothesis, v.field, *v.value, v.unit)...)
			}
		}
		if impact.SLA != nil && impact.SLA.Overshoot != nil {
			values = append(values, rcaNumber(hypothesis, "impact.sla.overshoot", *impact.SLA.Overshoot, impact.SLA.Unit)...)
		}
		return " " + rcaImpactVerdict(n.a, impact), values
	}
	limits := func(t rca.Target) []RCANarrativeValue {
		values := rcaNumber(t.ID, "threshold", t.Threshold, t.Unit)
		if t.Observed != nil {
			values = append(values, rcaNumber(t.ID, "observed", *t.Observed, t.Unit)...)
		}
		return values
	}
	if t, ok := n.breached[id]; ok {
		say, values := verdict()
		n.add(rcaClaimMagnitude, hypothesis, rcaLimitText(t)+"."+say, refs, append(limits(t), values...)...)
		return
	}
	x, ok := n.anomalies[id]
	if !ok {
		return
	}
	values := rcaNumber(id, "effect", x.Effect, x.Unit)
	if x.ReferenceMedian != nil && x.ObservedMedian != nil {
		values = append(append(values, rcaNumber(id, "reference_median", *x.ReferenceMedian, x.Unit)...), rcaNumber(id, "observed_median", *x.ObservedMedian, x.Unit)...)
	}
	text := rcaSizeText(x)
	var breached []string
	for _, t := range x.Targets {
		breached = append(breached, rcaBreachText(t))
		if len(breached) <= rcaNarrativeItems {
			refs, values = append(refs, t.ID), append(values, limits(t)...)
		}
	}
	if len(breached) > 0 {
		text += " It breached " + rcaListed(breached, "; ") + "."
	}
	say, more := verdict()
	n.add(rcaClaimMagnitude, hypothesis, text+say, refs, append(values, more...)...)
}

// affected says what a hypothesis covers and how much of the run that was, by its
// name when it is one of several, and with the last what no cause explains.
func (n *rcaNarrator) affected(h rca.Hypothesis, several, last bool) {
	covers := "It"
	if several {
		covers = rcaSignatureTitle(h.Signature)
	}
	n.reached(h.ID, covers+" covers ", h.Symptoms, h.Nodes, last)
}

// reached says what changed, on which devices, and what is left without a cause.
func (n *rcaNarrator) reached(hypothesis, covers string, symptoms, nodes []string, unexplained bool) {
	labels := func(ids []string) string {
		var out []string
		for _, id := range ids {
			out = append(out, n.label(id))
		}
		return rcaListed(rcaCollapseLabels(out), "; ")
	}
	refs := append([]string{hypothesis}, symptoms...)
	var text string
	if len(symptoms) > 0 {
		text = covers + labels(symptoms) + "."
	}
	if i := slices.IndexFunc(n.a.Hypotheses, func(h rca.Hypothesis) bool { return h.ID == hypothesis }); i >= 0 {
		if impact := rcaImpactOf(n.a, n.a.Hypotheses[i]); impact != nil && impact.Reach != nil {
			text += " " + rcaReachText(impact)
		}
	}
	if unexplained && len(n.a.UnexplainedSymptoms) > 0 {
		refs = append(refs, n.a.UnexplainedSymptoms[:min(len(n.a.UnexplainedSymptoms), rcaNarrativeItems)]...)
		text += " No supported cause explains " + labels(n.a.UnexplainedSymptoms) + "."
	}
	if devices := n.devices(symptoms, nodes); len(devices) > 0 {
		text += " Devices: " + rcaListed(devices, "; ") + "."
	}
	n.add(rcaClaimAffected, hypothesis, text, refs)
}

// devices are the mobile devices the symptoms' targets and the cause's evidence
// name.
func (n *rcaNarrator) devices(symptoms, nodes []string) []string {
	var out []string
	named := map[string]bool{}
	add := func(label, text string) {
		if label != "" && !named[label] {
			named[label] = true
			out = append(out, text)
		}
	}
	for _, id := range symptoms {
		targets := n.anomalies[id].Targets
		if t, ok := n.breached[id]; ok {
			targets = []rca.Target{t}
		}
		for _, t := range targets {
			add(t.DeviceLabel, t.DeviceLabel)
			for _, d := range t.Devices {
				add(d.Label, fmt.Sprintf("%s (missed %d of %d)", d.Label, d.Missed, d.Judged))
			}
		}
	}
	for _, node := range n.a.Graph.Nodes {
		if node.Kind == rca.NodeDevice && slices.Contains(nodes, node.ID) {
			add(node.Label, node.Label)
		}
	}
	return out
}

// confidence says how sure a hypothesis is and why.
func (n *rcaNarrator) confidence(h rca.Hypothesis, several bool) {
	var reasons []string
	for _, reason := range rcaConfidenceReasons(n.a, h) {
		reasons = append(reasons, rcaCapDated(n.words.say(reason, func(text string) string { return rcaLowerFirst(rcaReasonText(text)) }), h.ConfidenceCap))
	}
	text := firstNonEmpty(capitalizeFirst(h.Confidence), "Unrecorded") + " confidence"
	if several {
		text += " in " + rcaCauseNoun(h.Signature)
	}
	if len(reasons) > 0 {
		text += ": " + rcaListed(reasons, "; ")
	}
	text += "."
	if h.ConfidenceCap != nil {
		text += " The run's validity limits it."
	}
	refs := []string{h.ID}
	if count := len(h.Contradicting); count > 0 {
		text += " " + capitalizeFirst(reportCountNoun(int64(count), "piece of evidence speaks", "pieces of evidence speak")) + " against it."
	}
	if f := h.FalsificationResult; f != nil && f.Status != signatures.FalsificationNotChecked {
		found := " What would disprove it was looked for and was not seen: "
		if f.Status == signatures.FalsificationFails {
			found = " What would disprove it was observed: "
		}
		text += found + rcaFullStop(rcaDisproofReason(f, n.words, strings.TrimSpace))
		for _, id := range f.References {
			// A series is no part of the assessment's own IDs.
			if _, listed := n.anomalies[id]; listed || slices.Contains(h.States, id) {
				refs = append(refs, id)
			}
		}
	}
	n.add(rcaClaimCertainty, h.ID, text, refs, rcaCapTimes(h)...)
}

// ruledOut names the causes that evidence connected to a symptom contradicts,
// for the symptom told of or another, as the table of causes does.
func (n *rcaNarrator) ruledOut(hypothesis, symptom string) {
	refs := []string{symptom}
	var causes []string
	for _, c := range n.causes {
		if c.Status != rcaCauseRuledOut {
			continue
		}
		if causes = append(causes, c.Title+c.span()+" ("+c.brief+")"); len(causes) <= rcaNarrativeItems {
			refs = append(refs, c.References...)
		}
	}
	n.add(rcaClaimRuledOut, hypothesis, rcaListed(causes, "; "), refs)
}

// trimmed says the assessment was cut to fit its size, so what it does not list
// may have been found.
func (n *rcaNarrator) trimmed() bool {
	return slices.ContainsFunc(n.a.Limitations, func(l rca.Limitation) bool { return l.Code == rca.LimitationAssessmentTrimmed })
}

// missing says what was not measured or is not listed.
func (n *rcaNarrator) missing(symptom string) {
	var gaps []string
	for _, c := range n.a.Coverage {
		if c.Status != rca.CoverageComplete && c.Status != rca.CoverageNotUsed {
			gaps = append(gaps, rcaLowerFirst(rcaHumanize(c.Evidence))+" ("+reportCoverageText(c)+")")
		}
	}
	if len(gaps) > 0 {
		n.add(rcaClaimMissing, "", "Evidence with gaps: "+rcaListed(gaps, "; "), nil)
	}
	var devices []string
	for _, l := range n.a.Limitations {
		if strings.HasPrefix(l.Code, "device_") || l.Code == rca.LimitationAppBuildUnknown {
			l.Detail = n.words.say(l.Detail, strings.TrimSpace)
			devices = append(devices, rcaLowerFirst(rcaLimitationText(l)))
		}
	}
	if len(devices) > 0 {
		n.add(rcaClaimMissing, "", "About the devices: "+rcaListed(devices, "; "), nil)
	}
	var unmeasured []string
	for _, c := range n.causes {
		if c.Status == rcaCauseNotMeasured {
			unmeasured = append(unmeasured, rcaLowerFirst(c.Title))
		}
	}
	if len(unmeasured) > 0 {
		n.add(rcaClaimMissing, "", "Causes that could not be judged: "+rcaListed(unmeasured, ", "), []string{symptom})
	}
	if n.a.Detection.Status == rca.DetectionPartial {
		text := "Not all of what was measured was judged for changes"
		var reasons []string
		for _, l := range n.a.Limitations {
			limit, used, _ := strings.Cut(l.Detail, ":")
			switch {
			case l.Code == rca.LimitationBudgetTruncated && slices.Contains([]string{rca.BudgetSeries, rca.BudgetSeriesPoints, rca.BudgetWallTime, rca.BudgetHeap}, limit):
				reasons = append(reasons, rcaLowerFirst(rcaHumanize(limit))+","+used)
			case slices.Contains([]string{rca.BrowserClockUnavailable, rca.BrowserSourceCoverageUnavailable, rca.BrowserTimelineUnavailable}, l.Code):
				reasons = append(reasons, rcaLowerFirst(rcaHumanize(l.Code)))
			}
		}
		if len(reasons) > 0 {
			text += ": " + rcaListed(reasons, "; ")
		}
		n.add(rcaClaimMissing, "", text, nil)
	}
	if rcaCausesNotReached(n.a) {
		n.add(rcaClaimMissing, "", "The analysis ran out of its own time or memory budget before it judged any cause, so this says nothing of what was measured", nil)
	}
	if n.trimmed() {
		n.add(rcaClaimMissing, "", "The analysis was cut to fit its size limit, so some of what it found is not listed", nil)
	}
}

// unsupported tells an assessment without a supported hypothesis.
func (n *rcaNarrator) unsupported(template string, symptoms []string) string {
	a, lead := n.a, ""
	if len(symptoms) > 0 {
		lead = symptoms[0]
	}
	_, change := n.anomalies[lead]
	// A run that failed its targets did not go well for want of a change.
	var failed []rca.Target
	if change {
		failed = rcaFailedStates(a)
	}
	var text string
	unreached := rcaCausesNotReached(a)
	switch {
	case unreached && template == rcaNarrativeInsufficient && lead == "":
		text = "The analysis ran out of its own time or memory budget before it judged any cause. Analyze the run again."
	case unreached && lead != "":
		text = n.happened(lead) + ", but the analysis ran out of its own time or memory budget before it judged any cause. Analyze the run again."
	case template == rcaNarrativeInsufficient && lead == "":
		text = "There was too little evidence to judge any cause."
	case template == rcaNarrativeInsufficient:
		text = n.happened(lead) + ", but there was too little evidence to judge any cause."
	case template == rcaNarrativeNoSymptom && n.trimmed():
		text = "The analysis lists no change in this run's results, but it was cut to fit its size limit, so one may be missing."
	case template == rcaNarrativeNoSymptom && a.Detection.Status == rca.DetectionPartial:
		text = "No change to explain was found in what was judged of this run's results, but not all of it was judged."
	case template == rcaNarrativeNoSymptom:
		text = "No change to explain was found in this run's results."
	case a.Outcome == rca.OutcomeSupported:
		// Its hypotheses were cut to fit the size limit.
		text = n.happened(lead) + ". The analysis supports a cause, but was cut to fit its size limit and no longer lists it."
	default:
		text = n.happened(lead) + ", and the evidence supports no cause for it."
	}
	if others := len(symptoms) - 1 - len(failed); others > 0 && a.Outcome != rca.OutcomeSupported {
		var names []string
		for _, id := range symptoms[1 : 1+others] {
			names = append(names, n.label(id))
		}
		if names = rcaCollapseLabels(names); len(names) <= 2 {
			text += " The same holds for " + strings.Join(names, " and ") + "."
		} else {
			text += fmt.Sprintf(" The same holds for %s.", reportCountNoun(int64(others), "other change or breached target", "other changes and breached targets"))
		}
	}
	switch {
	case len(failed) == 1:
		text += " The run failed one target without a change that explains it: " + rcaTargetText(failed[0]) + "."
	case len(failed) > 1:
		text += fmt.Sprintf(" The run failed %d targets without a change that explains them, the first %s.", len(failed), rcaTargetText(failed[0]))
	case len(symptoms) == 0 && a.Acceptance.Status == rca.AcceptanceBreached:
		text += " The run did breach its acceptance criteria."
	}

	if a.Validity.Verdict == rca.ValiditySuspect {
		text += " " + rcaSuspectText
	}

	what := ""
	switch template {
	case rcaNarrativeNoSymptom:
		if n.trimmed() {
			n.add(rcaClaimWhat, "", "The analysis lists no change in the run's results, but was cut to fit its size limit, so it does not say that there was none", []string{a.AnalysisID})
			break
		}
		load := rcaLoadChangeText(a.Detection.Levels)
		if judged := a.Detection.SeriesEvaluated; judged > 0 {
			what = fmt.Sprintf("Of %s, none that measures the run's results is known to have changed for the worse by more than chance explains", reportCountNoun(int64(judged), "series judged", "series judged")) + load
			n.add(rcaClaimWhat, "", what, []string{a.AnalysisID}, rcaNumber(a.AnalysisID, "detection.series_evaluated", float64(judged), "")...)
			break
		}
		n.add(rcaClaimWhat, "", "None of the run's results is known to have changed for the worse"+load, []string{a.AnalysisID})
	case rcaNarrativeInsufficient:
		what = "Too little was measured to say what caused a change"
		if unreached {
			what = "No cause was judged, as the analysis budget ran out first"
		}
		if lead != "" {
			what = n.happened(lead) + ". " + what
		}
		n.add(rcaClaimWhat, "", what, []string{lead})
	default:
		what = "No known cause that was judged is supported"
		if unreached {
			what = "No cause was judged, as the analysis budget ran out first"
		}
		if a.Outcome == rca.OutcomeSupported {
			what = "The supported cause is no longer listed"
		}
		n.add(rcaClaimWhat, "", n.happened(lead)+". "+what, []string{lead})
	}
	if lead != "" {
		n.when("", lead, symptoms)
		n.magnitude("", lead)
		n.reached("", "Changed or breached: ", symptoms, nil, false)
	}
	n.validity()
	n.ruledOut("", lead)
	if unreached {
		n.add(rcaClaimNextCheck, "", "Analyze the run again: its budget ran out before any cause was judged", []string{a.AnalysisID})
	}
	if device := slices.ContainsFunc(symptoms, func(id string) bool { return strings.HasPrefix(n.anomalies[id].Series, rca.SeriesDevice+"/") }); device {
		step := ""
		if i := slices.IndexFunc(symptoms, func(id string) bool { return rcaAuthoredSeries(n.anomalies[id].Series) }); i >= 0 {
			_, step, _ = rcaSeriesPopulation(n.anomalies[symptoms[i]].Series)
		}
		for _, text := range rcaDeviceChecks(a, step) {
			n.add(rcaClaimNextCheck, "", text, []string{lead})
		}
	}
	var checks []string
	for _, g := range a.CoverageGuidance {
		if text := rcaSuggestionToFollow(g); text != "" {
			checks = append(checks, "for "+rcaCauseNoun(g.Signature)+", "+rcaLowerFirst(strings.TrimSuffix(text, ".")))
		}
	}
	if len(checks) > 0 {
		n.add(rcaClaimNextCheck, "", "Measure what could not be judged: "+rcaListed(checks, "; "), []string{a.AnalysisID})
	}
	n.missing(lead)
	return text
}

func rcaLoadNumber(value float64) string {
	return strconv.FormatFloat(math.Round(value*100)/100, 'f', -1, 64)
}
