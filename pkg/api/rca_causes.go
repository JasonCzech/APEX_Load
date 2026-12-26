package api

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// What became of a cause over the whole run, the most telling first.
const (
	rcaCauseSupported = "supported"
	// rcaCauseRuledOut: evidence that has to do with a symptom contradicts it.
	rcaCauseRuledOut = "ruled_out"
	// rcaCauseNotSupported: it was judged, but only weak evidence speaks against
	// it, such as a flat metric that nothing connects to the symptom.
	rcaCauseNotSupported = "not_supported"
	rcaCauseNotMeasured  = "not_measured"
	// rcaCauseNotApplicable causes explain no symptom of the run; they are
	// counted and not listed.
	rcaCauseNotApplicable = "not_applicable"
)

// rcaCauseStatuses are the statuses in the order they are listed.
var rcaCauseStatuses = []string{rcaCauseSupported, rcaCauseRuledOut, rcaCauseNotSupported, rcaCauseNotMeasured, rcaCauseNotApplicable}

var rcaCauseStatusTitles = map[string]string{
	rcaCauseSupported:     "Supported",
	rcaCauseRuledOut:      "Ruled out",
	rcaCauseNotSupported:  "Not supported (weak evidence)",
	rcaCauseNotMeasured:   "Not measured",
	rcaCauseNotApplicable: "Not applicable",
}

func rcaCauseStatusTitle(status string) string {
	return firstNonEmpty(rcaCauseStatusTitles[status], rcaHumanize(status))
}

// rcaVerdictsEngine is the first engine generation that kept every signature's
// verdict.
const rcaVerdictsEngine = 10

// ReportRootCauseCause is what became of one signature over all the run's
// symptoms.
type ReportRootCauseCause struct {
	Signature string `json:"signature"`
	Title     string `json:"title"`
	// Status is supported, ruled_out, not_supported or not_measured: the first
	// of them that any symptom gave.
	Status string `json:"status"`
	// Reason is why, and for how many symptoms when they differ.
	Reason string `json:"reason"`
	// SymptomCount is how many symptoms gave the status, of the
	// ApplicableSymptomCount the cause could explain.
	SymptomCount           int `json:"symptom_count"`
	ApplicableSymptomCount int `json:"applicable_symptom_count"`
	// References are the hypotheses and anomalies the status rests on. A
	// measurement that stayed flat has none.
	References []string `json:"references,omitempty"`
	// MeasureWith says what would measure a cause that was not.
	MeasureWith []string `json:"measure_with,omitempty"`

	// brief is the first reason alone, to read inside a sentence, and score how
	// strongly the evidence speaks, the lowest the most against it.
	brief string
	score float64
}

// span is how many symptoms the status is for, "" when that is all of them.
func (c ReportRootCauseCause) span() string {
	if c.SymptomCount == c.ApplicableSymptomCount {
		return ""
	}
	return fmt.Sprintf(" for %d of %s", c.SymptomCount, reportCountNoun(int64(c.ApplicableSymptomCount), "symptom", "symptoms"))
}

// rcaVerdictStatus is what one symptom's verdict says of a cause.
func rcaVerdictStatus(v rca.SignatureVerdict) string {
	switch v.Verdict {
	case signatures.Supported:
		if v.HypothesisID == "" && slices.Contains(v.Reasons, rca.ReasonConnectedElsewhere) {
			return rcaCauseNotSupported
		}
		return rcaCauseSupported
	case signatures.Contradicted:
		if v.Contradiction == rca.ContradictionConnected {
			return rcaCauseRuledOut
		}
		return rcaCauseNotSupported
	}
	return rcaCauseNotMeasured
}

// rcaCauseFates says what became of every signature that could explain a symptom
// of the run, and how many could explain none. It has none when the assessment
// keeps no verdicts; rcaCausesSummary says why.
func rcaCauseFates(a *rca.Assessment, words rcaSeriesWords) ([]ReportRootCauseCause, int) {
	if len(a.Verdicts) == 0 {
		return nil, 0
	}
	type fate struct {
		// symptoms holds the status of each symptom the cause could explain.
		symptoms map[string]string
		verdicts map[string][]rca.SignatureVerdict
	}
	fates := map[string]*fate{}
	of := func(name string) *fate {
		if fates[name] == nil {
			fates[name] = &fate{symptoms: map[string]string{}, verdicts: map[string][]rca.SignatureVerdict{}}
		}
		return fates[name]
	}
	for _, symptom := range a.Verdicts {
		for _, name := range symptom.NotApplicable {
			of(name)
		}
		for _, v := range symptom.Signatures {
			f, status := of(v.Signature), rcaVerdictStatus(v)
			f.symptoms[symptom.Symptom] = status
			f.verdicts[status] = append(f.verdicts[status], v)
		}
	}
	// A change since the baseline is judged after the verdicts, and a symptom
	// whose verdicts were cut still has its hypotheses.
	hypotheses, byID := map[string][]rca.Hypothesis{}, map[string]rca.Hypothesis{}
	for _, h := range a.Hypotheses {
		hypotheses[h.Signature], byID[h.ID] = append(hypotheses[h.Signature], h), h
		for _, id := range h.Symptoms {
			of(h.Signature).symptoms[id] = rcaCauseSupported
		}
	}
	guidance := map[string]int{}
	for i, g := range a.CoverageGuidance {
		// Listed even if the verdicts of the symptoms it could explain were cut.
		guidance[g.Signature] = i
		of(g.Signature)
	}
	listed := map[string]bool{}
	for _, x := range a.Anomalies {
		listed[x.ID] = true
	}

	var out []ReportRootCauseCause
	notApplicable := 0
	for name, f := range fates {
		counts := map[string]int{}
		for _, status := range f.symptoms {
			counts[status]++
		}
		status := rcaCauseNotApplicable
		for _, candidate := range rcaCauseStatuses {
			if counts[candidate] > 0 {
				status = candidate
				break
			}
		}
		at, guided := guidance[name]
		if status == rcaCauseNotApplicable {
			if !guided {
				notApplicable++
				continue
			}
			status = rcaCauseNotMeasured
		}
		row := ReportRootCauseCause{Signature: name, Title: rcaSignatureTitle(name), Status: status, SymptomCount: counts[status], ApplicableSymptomCount: len(f.symptoms)}
		refer := func(ids ...string) {
			for _, id := range ids {
				if id != "" && !slices.Contains(row.References, id) && len(row.References) < rca.MaxVerdictAnomalies {
					row.References = append(row.References, id)
				}
			}
		}
		// The symptom whose evidence speaks the most clearly gives the reason;
		// verdicts are kept largest symptom first.
		var decisive *rca.SignatureVerdict
		for i, v := range f.verdicts[status] {
			if decisive == nil || status != rcaCauseSupported && v.Score < decisive.Score {
				decisive = &f.verdicts[status][i]
			}
		}
		var reasons []string
		if status == rcaCauseSupported {
			// A provider's event on what another cause is about is part of that one.
			said := "Hypothesis "
			if len(hypotheses[name]) == 0 {
				said = "Part of hypothesis "
				for _, v := range f.verdicts[status] {
					if h, ok := byID[v.HypothesisID]; ok && !slices.ContainsFunc(hypotheses[name], func(o rca.Hypothesis) bool { return o.ID == h.ID }) {
						hypotheses[name] = append(hypotheses[name], h)
					}
				}
			}
			var ranked []string
			for _, h := range hypotheses[name] {
				refer(h.ID)
				text := fmt.Sprintf("#%d", h.Rank)
				if h.Confidence != "" {
					text += " (" + h.Confidence + " confidence)"
				}
				ranked = append(ranked, text)
			}
			reasons = []string{"Ranked below the hypotheses the analysis lists"}
			if len(ranked) > 0 {
				reasons = []string{said + rcaListed(ranked, ", ")}
			}
		} else if decisive != nil {
			for _, reason := range decisive.Reasons {
				reasons = append(reasons, words.say(reason, rcaSentence))
			}
			row.score = decisive.Score
		}
		for _, v := range f.verdicts[status] {
			ids := v.Contradicting
			if status == rcaCauseSupported {
				ids = v.Supporting
			}
			for _, id := range ids {
				if listed[id] {
					refer(id)
				}
			}
		}
		if status == rcaCauseNotMeasured {
			if guided {
				g := a.CoverageGuidance[at]
				for _, s := range g.Suggestions {
					row.MeasureWith = append(row.MeasureWith, s.Text)
				}
				if text := strings.TrimSuffix(g.Text, "."); text != "" {
					reasons = []string{text}
				}
			}
			if len(reasons) == 0 && decisive != nil && len(decisive.Missing) > 0 {
				var labels []string
				for _, kind := range decisive.Missing {
					labels = append(labels, guidanceKindLabel(kind))
				}
				reasons = []string{"Nothing measured " + rcaListed(labels, " or ")}
			}
		}
		if len(reasons) == 0 {
			reasons = []string{map[string]string{rcaCauseNotMeasured: "Its evidence was not measured"}[status]}
			if reasons[0] == "" {
				reasons[0] = "Nothing that was measured supports it"
			}
		}
		row.brief = reasons[0]
		if status == rcaCauseSupported || !words.leads(decisive) {
			row.brief = rcaLowerFirst(row.brief)
		}
		row.Reason = rcaListed(reasons, "; ")
		if span := row.span(); span != "" {
			text := rcaCauseStatusTitle(status) + span
			for _, other := range rcaCauseStatuses {
				if other != status && counts[other] > 0 {
					text += fmt.Sprintf(", %s for %d", rcaLowerFirst(rcaCauseStatusTitle(other)), counts[other])
				}
			}
			row.Reason = text + ". " + row.Reason
		}
		out = append(out, row)
	}
	rank := func(c ReportRootCauseCause) int {
		switch c.Status {
		case rcaCauseSupported:
			if len(hypotheses[c.Signature]) > 0 {
				return hypotheses[c.Signature][0].Rank
			}
			return math.MaxInt
		case rcaCauseNotMeasured:
			// Guidance is given the most relevant first. What a run without a
			// model, a broker or devices lacks says the least.
			if at, guided := guidance[c.Signature]; guided {
				return at
			}
			if signatures.AboutInference(c.Signature) || signatures.AboutMessaging(c.Signature) || signatures.AboutDevice(c.Signature) {
				return len(guidance) + 1
			}
			return len(guidance)
		}
		return 0
	}
	slices.SortFunc(out, func(x, y ReportRootCauseCause) int {
		return cmp.Or(
			cmp.Compare(slices.Index(rcaCauseStatuses, x.Status), slices.Index(rcaCauseStatuses, y.Status)),
			cmp.Compare(rank(x), rank(y)), cmp.Compare(x.score, y.score), cmp.Compare(y.SymptomCount, x.SymptomCount),
			cmp.Compare(x.Title, y.Title), cmp.Compare(x.Signature, y.Signature))
	})
	return out, notApplicable
}

// leads reports whether a verdict's first reason begins with a series, whose
// name keeps its own first letter.
func (w rcaSeriesWords) leads(v *rca.SignatureVerdict) bool {
	if v == nil || len(v.Reasons) == 0 {
		return false
	}
	at := w.ids.FindStringIndex(strings.TrimSpace(v.Reasons[0]))
	return at != nil && at[0] == 0
}

var rcaEngineGenerationPattern = regexp.MustCompile(`engine\.v(\d+)`)

// rcaEngineGeneration is the number of the engine that made an assessment, 0
// when it is not recorded.
func rcaEngineGeneration(a *rca.Assessment) int {
	if match := rcaEngineGenerationPattern.FindStringSubmatch(a.Inputs.Engine); match != nil {
		if generation, err := strconv.Atoi(match[1]); err == nil {
			return generation
		}
	}
	return 0
}

// rcaCausesNotReached reports an analysis that ran out of its own time or memory
// before it judged any cause, which says nothing of what the run measured.
func rcaCausesNotReached(a *rca.Assessment) bool {
	return len(a.Hypotheses) == 0 && len(a.Verdicts) == 0 && rcaCausesSkipped(a)
}

// rcaCausesSkipped reports that the stage that judges causes, or the one before it,
// was given up for its budget.
func rcaCausesSkipped(a *rca.Assessment) bool {
	return a.Detection.Status == rca.DetectionSkipped || slices.ContainsFunc(a.Limitations, func(l rca.Limitation) bool {
		return l.Code == rca.LimitationStageSkipped && strings.HasPrefix(l.Detail, "hypotheses:")
	})
}

// rcaCausesSummary counts what became of every cause, or says why the
// assessment does not tell. It never reads as though nothing was ruled out when
// nothing was judged.
func rcaCausesSummary(a *rca.Assessment, causes []ReportRootCauseCause, notApplicable int) string {
	has := func(match func(rca.Limitation) bool) bool { return slices.ContainsFunc(a.Limitations, match) }
	code := func(code string) func(rca.Limitation) bool {
		return func(l rca.Limitation) bool { return l.Code == code }
	}
	if len(a.Verdicts) == 0 {
		generation := rcaEngineGeneration(a)
		switch {
		case generation > 0 && generation < rcaVerdictsEngine:
			return "Not recorded by this analysis. Re-analyze the run to see ruled-out causes."
		case rcaCausesSkipped(a):
			return "Not judged: the analysis budget ran out first."
		case a.Detection.Status == rca.DetectionUnavailable:
			return "Not judged: the run has nothing that could be judged over time."
		case has(code(rca.LimitationAssessmentTrimmed)):
			return "Not listed: the analysis was cut to fit its size limit."
		case has(code(rca.LimitationNoSymptoms)):
			return "Not judged: there was no change to explain."
		}
		return "Not recorded by this analysis. Re-analyze the run to see ruled-out causes."
	}
	counts := map[string]int{rcaCauseNotApplicable: notApplicable}
	for _, c := range causes {
		counts[c.Status]++
	}
	var parts []string
	for _, status := range rcaCauseStatuses {
		text := fmt.Sprintf("%d %s", counts[status], rcaLowerFirst(rcaCauseStatusTitle(status)))
		// One cause in two places is two hypotheses.
		if listed := len(a.Hypotheses) + a.HypothesesCut; status == rcaCauseSupported && listed > counts[status] {
			text += fmt.Sprintf(" (as %d hypotheses)", listed)
		}
		parts = append(parts, text)
	}
	text := strings.Join(parts, ", ") + "."
	judged, unrecorded := map[string]bool{}, false
	for _, symptom := range a.Verdicts {
		judged[symptom.Symptom] = true
		for _, v := range symptom.Signatures {
			unrecorded = unrecorded || v.Verdict == signatures.Contradicted && v.Contradiction == ""
		}
	}
	unjudged := func(id string) bool { return !judged[id] }
	if has(code(rca.LimitationVerdictsTruncated)) || slices.ContainsFunc(a.UnexplainedSymptoms, unjudged) ||
		slices.ContainsFunc(a.Hypotheses, func(h rca.Hypothesis) bool { return slices.ContainsFunc(h.Symptoms, unjudged) }) {
		text += fmt.Sprintf(" Only the verdicts for the %s are kept.", reportCountNoun(int64(len(a.Verdicts)), "largest symptom", "largest symptoms"))
	}
	if unrecorded {
		text += " This analysis does not say which evidence is connected to a symptom, so it rules no cause out. Re-analyze the run to see ruled-out causes."
	}
	if a.Validity.Verdict == rca.ValidityInvalid {
		text += " The run is invalid, so they may not hold for the system under test."
	}
	return text
}

// causeText is a cause as the documents list it under its status.
func (c ReportRootCauseCause) causeText() string { return c.Title + ": " + rcaFullStop(c.Reason) }

// pptxCauseRows is the most causes a slide lists one under another, and
// pptxCausesNotes the heading of the reasons in the speaker notes.
const (
	pptxCauseRows   = pptxTableRowsPerSlide
	pptxCausesNotes = "Causes considered, and why:"
)

// pptxCauseTable lists every cause on one slide: with its reason when they are
// few, else side by side, each with its result. The notes give every reason.
func pptxCauseTable(causes []ReportRootCauseCause) (pptxTable, []string) {
	notes := []string{pptxCausesNotes}
	for _, c := range causes {
		text := c.Title + ": " + rcaCauseStatusTitle(c.Status)
		// One whose verdicts were cut from the analysis is counted for none.
		if c.ApplicableSymptomCount > 0 {
			text += fmt.Sprintf(", for %d of %s", c.SymptomCount, reportCountNoun(int64(c.ApplicableSymptomCount), "symptom", "symptoms"))
		}
		text += ". " + rcaFullStop(c.Reason)
		if len(c.MeasureWith) > 0 {
			text += " To measure it: " + strings.Join(c.MeasureWith, " ")
		}
		notes = append(notes, text)
	}
	table := pptxTable{Caption: "Causes considered", Pack: true, RowNoun: "cause", RowsNoun: "causes"}
	if len(causes) <= pptxCauseRows {
		table.Columns = []string{"Cause", "Result", "Why"}
		for _, c := range causes {
			table.Rows = append(table.Rows, []string{c.Title, rcaCauseStatusTitle(c.Status), c.Reason})
		}
	} else {
		side := (len(causes) + pptxCauseRows - 1) / pptxCauseRows
		rows := (len(causes) + side - 1) / side
		table.Rows = make([][]string, rows)
		for range side {
			table.Columns = append(table.Columns, "Cause", "Result")
		}
		for i := range table.Rows {
			table.Rows[i] = make([]string, 2*side)
		}
		for i, c := range causes {
			table.Rows[i%rows][i/rows*2], table.Rows[i%rows][i/rows*2+1] = c.Title, rcaCauseStatusTitle(c.Status)
		}
	}
	table.Numeric, table.Tones = make([]bool, len(table.Columns)), make([][]string, len(table.Rows))
	for i := range table.Tones {
		table.Tones[i] = make([]string, len(table.Columns))
	}
	return table, notes
}
