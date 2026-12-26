package api

import (
	"fmt"
	"html/template"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// The generated root cause as labelled text. HTML (and Word, which is made from
// it), PDF and light HTML render these rows and groups, so none of them can
// leave out what another says. The CSV export writes the same fields under
// machine keys (csvRootCauseRows), which PowerPoint and the analysis ZIP reuse.
// TestRootCauseExportParity holds the fields each format leaves out on purpose.

// reportRootCauseRow is one labelled statement; an empty label is a sentence
// of its own.
type reportRootCauseRow struct {
	Label  string   `json:"label,omitempty"`
	Values []string `json:"values"`
}

// reportRootCauseGroup is a titled list; a group without a title is a remark on
// what came before it.
type reportRootCauseGroup struct {
	Title string                `json:"title,omitempty"`
	Items []reportRootCauseItem `json:"items"`
	// Whole says the light page lists every item: the group is short by nature.
	Whole bool `json:"-"`
}

// reportRootCauseItem is one entry of a group and the lines that belong to it.
type reportRootCauseItem struct {
	Text    string   `json:"text"`
	Details []string `json:"details,omitempty"`
}

// reportHypothesisEvidenceRows bounds the archived evidence a document lists;
// the CSV export has it all.
const reportHypothesisEvidenceRows = 10

// reportRootCauseFacts state the analysis as a whole.
func reportRootCauseFacts(view *ReportRootCause, location *time.Location) []reportRootCauseRow {
	var rows []reportRootCauseRow
	add := func(label string, values ...string) {
		if strings.TrimSpace(strings.Join(values, "")) != "" {
			values = rcaAllTimesIn(values, location)
			// Claims of one kind are one list under its label.
			if last := len(rows) - 1; label != "" && last >= 0 && rows[last].Label == label {
				rows[last].Values = append(rows[last].Values, values...)
				return
			}
			rows = append(rows, reportRootCauseRow{Label: label, Values: values})
		}
	}
	if view.Source != "" {
		add("Source", reportRootCauseSourceLabel(view))
	}
	if view.CompletedAt != nil {
		add("Analyzed", formatReportDateTimeIn(*view.CompletedAt, location))
	}
	outcome, confidence := "Outcome", "Confidence"
	if view.Source == reportRootCauseV1 {
		outcome, confidence = "Run health", "Evidence confidence"
	}
	if view.Outcome != "" {
		add(outcome, rcaOutcomeTitle(view.Outcome))
	}
	add("", view.Summary)
	add("Decision needed", view.Decision)
	if view.Narrative != nil {
		for _, claim := range view.Narrative.Claims {
			add(rcaClaimTitle(claim.Kind), claim.textIn(location))
		}
	}
	if view.Confidence != "" {
		add(confidence, rcaHumanize(view.Confidence))
	}
	if view.Validity != "" {
		add("Run validity", rcaValidityTitle(view.Validity)+rcaValidityReasonsSuffix(view.ValidityReasons))
	}
	if view.Acceptance != "" {
		add("Acceptance criteria", rcaHumanize(view.Acceptance))
	}
	add("Causes considered", view.CausesSummary)
	for _, note := range view.Notes {
		add("", note)
	}
	return rows
}

// Strength is a hypothesis's confidence and impact, or a finding's severity, and
// whether its cause is accepted.
func (h ReportRootCauseHypothesis) Strength() string {
	var parts []string
	if h.Confidence != "" {
		parts = append(parts, h.Confidence+" confidence")
	}
	if h.DisproofStatus == signatures.FalsificationFails {
		parts = append(parts, "disproof check met")
	}
	switch {
	case h.Severity != "" && h.Confidence != "":
		impact := rcaLowerFirst(rcaImpactTitle(h.Severity))
		// "Minor" beside a tripled response time reads as a verdict on it. It is one only
		// where the SLA is known.
		if slices.ContainsFunc(h.Impact, func(text string) bool { return strings.HasSuffix(text, rcaBreachNotKnown+".") }) {
			impact += ", SLA not known"
		}
		parts = append(parts, impact)
	case h.Severity != "":
		parts = append(parts, h.Severity)
	}
	if h.Accepted != nil {
		parts = append(parts, "accepted")
	}
	return strings.Join(parts, ", ")
}

// acceptedText says until when the project accepts the cause, by whom and why, or
// is empty.
func (h ReportRootCauseHypothesis) acceptedText() string {
	if h.Accepted == nil {
		return ""
	}
	return h.Accepted.Text
}

// nextStepTexts are the hypothesis's next steps, each in its own words.
func (h ReportRootCauseHypothesis) nextStepTexts() []string {
	var out []string
	for _, step := range h.NextSteps {
		out = append(out, step.Text)
	}
	return out
}

// reportHypothesisRows state one hypothesis below its title and strength.
func reportHypothesisRows(view *ReportRootCause, h ReportRootCauseHypothesis, location *time.Location) []reportRootCauseRow {
	var rows []reportRootCauseRow
	add := func(label string, values ...string) {
		if strings.TrimSpace(strings.Join(values, "")) != "" {
			rows = append(rows, reportRootCauseRow{Label: label, Values: rcaAllTimesIn(values, location)})
		}
	}
	add("Accepted cause", h.acceptedText())
	add("Explains", strings.Join(h.Explains, "; "))
	add("Impact", h.Impact...)
	add("Related causes", h.Relation...)
	onset := "Onset"
	if h.ChangedThroughout {
		onset = rcaThroughoutTitle
	}
	add(onset, h.onsetText(location))
	add("Recovery", h.recoveryText(location))
	add("Duration", capitalizeFirst(h.DurationNote))
	add("Detail", h.Detail)
	add("Added time", h.AddedTime)
	add("Path", strings.Join(h.Path, " → "))
	add("Evidence", h.Chain...)
	add("Confidence", h.Reasons...)
	add("Probability", h.ProbabilityText)
	if view.Source == reportRootCauseV2 {
		add("Contradicting evidence", reportListOr(h.Contradicting, "none found"))
		add("Would disprove it", reportProvidedValue(h.Falsification))
		add("Disproof check", h.Disproof)
	}
	add("Next steps", h.nextStepTexts()...)
	add("Likely owner", h.Owner)
	add("Also supported", strings.Join(h.Competing, "; "))
	add("Limitation", h.Limitations...)
	evidence := h.Evidence
	if more := len(evidence) - reportHypothesisEvidenceRows; more > 0 {
		evidence = append(append([]string{}, evidence[:reportHypothesisEvidenceRows]...), fmt.Sprintf("%d more in the CSV export", more))
	}
	add("Archived evidence", evidence...)
	return rows
}

// reportRootCauseGroups state what the analysis found beside its hypotheses.
// hypotheses are those the profile shows.
func reportRootCauseGroups(view *ReportRootCause, hypotheses []ReportRootCauseHypothesis, location *time.Location) []reportRootCauseGroup {
	var groups []reportRootCauseGroup
	add := func(title string, items ...reportRootCauseItem) {
		if len(items) > 0 {
			groups = append(groups, reportRootCauseGroup{Title: title, Items: items})
		}
	}
	texts := func(values []string) []reportRootCauseItem {
		var items []reportRootCauseItem
		for _, value := range values {
			items = append(items, reportRootCauseItem{Text: value})
		}
		return items
	}
	remark := func(text string) { add("", reportRootCauseItem{Text: text}) }
	if omitted := len(view.Hypotheses) - len(hypotheses); omitted > 0 {
		remark(fmt.Sprintf("%d more ranked in the Engineer report.", omitted))
	}
	var observed []reportRootCauseItem
	for _, o := range view.Observations {
		item := reportRootCauseItem{Text: o.line()}
		if o.Text != "" {
			item.Details = append(item.Details, o.Text)
		}
		if len(o.Evidence) > 0 {
			item.Details = append(item.Details, "Archived evidence: "+strings.Join(o.Evidence, "; "))
		}
		observed = append(observed, item)
	}
	if view.Source != reportRootCauseV2 {
		add("What the run showed", observed...)
		// v2's are the leading hypothesis's next steps, printed with it.
		add("Next actions", texts(view.NextActions)...)
	}
	add("How confidence was measured", texts(view.ConfidenceModel)...)
	add("Changes tested against chance", texts(view.ChangeTests)...)
	add("Faults and what follows from them", texts(view.Faults)...)
	add("Not explained", texts(view.Unexplained)...)
	for at := 0; at < len(view.Causes); {
		status := view.Causes[at].Status
		group := reportRootCauseGroup{Title: "Causes: " + rcaCauseStatusTitle(status), Whole: true}
		for ; at < len(view.Causes) && view.Causes[at].Status == status; at++ {
			group.Items = append(group.Items, reportRootCauseItem{Text: view.Causes[at].causeText(), Details: view.Causes[at].MeasureWith})
		}
		groups = append(groups, group)
	}
	var items []reportRootCauseItem
	for _, t := range view.Targets {
		items = append(items, reportRootCauseItem{Text: t.Target + " (" + t.Status + ")", Details: t.Findings})
	}
	add("Breached targets", items...)
	add("As the load grew", texts(view.LoadResponse)...)
	add("Changed since the baseline", texts(view.Changes)...)
	if view.BaselineSelection != "" {
		remark(view.BaselineSelection)
	}
	items = nil
	for _, c := range view.Contributions {
		items = append(items, reportRootCauseItem{Text: c.Change, Details: c.Steps})
	}
	add("Steps behind each change", items...)
	items = nil
	for _, a := range view.Attributions {
		items = append(items, reportRootCauseItem{Text: a.Change, Details: a.Lines})
	}
	add("Where the added time went", items...)
	items = nil
	for _, e := range view.Errors {
		items = append(items, reportRootCauseItem{Text: e.Change, Details: e.Details})
	}
	add("Results behind each change", items...)
	if b := view.BrowserBaseline; b != nil {
		item := reportRootCauseItem{Text: b.Summary, Details: append(append([]string{}, b.Findings...), b.Qualification...)}
		for _, limitation := range b.Limitations {
			item.Details = append(item.Details, "Limitation: "+limitation)
		}
		add("Browser documents against the baseline", item)
	}
	if s := view.BrowserSelection; s != nil {
		item := reportRootCauseItem{Text: s.Summary}
		if len(s.Reasons) > 0 {
			item.Details = append(item.Details, "Reasons: "+strings.Join(s.Reasons, ", "))
		}
		for _, rejected := range s.Rejected {
			item.Details = append(item.Details, "Rejected "+reportRejectedCandidate(rejected))
		}
		add("Browser baseline choice", item)
	}
	items = nil
	for _, c := range view.Coverage {
		if c.Status != rca.CoverageComplete && c.Status != rca.CoverageNotUsed {
			items = append(items, reportRootCauseItem{Text: rcaHumanize(c.Evidence) + ": " + reportCoverageText(c)})
		}
	}
	if view.Source == reportRootCauseV2 {
		add("Also observed in the run, not ranked as causes", observed...)
	}
	add("Evidence coverage gaps", items...)
	add("Limitations", texts(view.Limitations)...)
	for _, group := range groups {
		for i, item := range group.Items {
			group.Items[i] = reportRootCauseItem{Text: rcaTimesIn(item.Text, location), Details: rcaAllTimesIn(item.Details, location)}
		}
	}
	return groups
}

// rcaAllTimesIn is rcaTimesIn for each of the texts, which stay as they are: they
// are the view's own.
func rcaAllTimesIn(texts []string, location *time.Location) []string {
	var out []string
	for _, text := range texts {
		out = append(out, rcaTimesIn(text, location))
	}
	return out
}

// reportCoverageText is a coverage row's status and detail.
func reportCoverageText(c rca.Coverage) string {
	text := strings.ToLower(rcaHumanize(c.Status))
	if c.Detail != "" {
		text += ", " + c.Detail
	}
	return text
}

// reportRejectedCandidate names a run refused as the browser baseline, and why.
func reportRejectedCandidate(r rca.BrowserCandidateRejection) string {
	text := r.TestID
	if len(r.Reasons) > 0 {
		text += " (" + strings.Join(r.Reasons, ", ") + ")"
	}
	if r.Digest != "" {
		text += " [" + r.Digest + "]"
	}
	return text
}

// pdfRootCauseLines writes the generated root cause as text lines.
func pdfRootCauseLines(lines *[]string, view *ReportRootCause, hypotheses []ReportRootCauseHypothesis, location *time.Location) {
	if view == nil {
		*lines = append(*lines, "No generated root-cause analysis is available for this run.")
		return
	}
	labelled := func(indent string, rows []reportRootCauseRow) {
		for _, row := range rows {
			if row.Label != "" && len(row.Values) > 1 {
				*lines = append(*lines, indent+row.Label+":")
				for _, value := range row.Values {
					*lines = append(*lines, indent+"  - "+value)
				}
				continue
			}
			for _, value := range row.Values {
				if row.Label != "" {
					value = row.Label + ": " + value
				}
				*lines = append(*lines, indent+value)
			}
		}
	}
	labelled("", reportRootCauseFacts(view, location))
	for _, h := range hypotheses {
		*lines = append(*lines, fmt.Sprintf("#%d %s (%s)", h.Rank, h.Title, h.Strength()))
		labelled("  ", reportHypothesisRows(view, h, location))
		if chart, ok := rcaDocumentChartSpec(view, h, location); ok {
			*lines = append(*lines, reportDocumentChartMarker+chart.ID)
		}
	}
	if chart, ok := rcaUnexplainedChartSpec(view, location); ok {
		*lines = append(*lines, reportDocumentChartMarker+chart.ID)
	}
	for _, group := range reportRootCauseGroups(view, hypotheses, location) {
		indent := ""
		if group.Title != "" {
			*lines = append(*lines, group.Title+":")
			indent = "  "
		}
		for _, item := range group.Items {
			*lines = append(*lines, indent+item.Text)
			for _, detail := range item.Details {
				*lines = append(*lines, indent+"  "+detail)
			}
		}
	}
}

// RootCauseFacts, HypothesisRows and RootCauseGroups are the root cause as the
// HTML report prints it.
func (d *runArchiveHTMLReportData) RootCauseFacts() []reportRootCauseRow {
	if d.RootCause == nil {
		return nil
	}
	return reportRootCauseFacts(d.RootCause, reportTimeLocation(d.Report))
}

func (d *runArchiveHTMLReportData) HypothesisRows(h ReportRootCauseHypothesis) []reportRootCauseRow {
	return reportHypothesisRows(d.RootCause, h, reportTimeLocation(d.Report))
}

// HypothesisChart is a hypothesis's cause against its symptom, empty without a
// chart.
func (d *runArchiveHTMLReportData) HypothesisChart(h ReportRootCauseHypothesis) template.HTML {
	spec, ok := rcaDocumentChartSpec(d.RootCause, h, reportTimeLocation(d.Report))
	if !ok {
		return ""
	}
	return svgPanelChart(spec)
}

// UnexplainedChart is what changed without a cause that explains it, empty without a
// chart.
func (d *runArchiveHTMLReportData) UnexplainedChart() template.HTML {
	spec, ok := rcaUnexplainedChartSpec(d.RootCause, reportTimeLocation(d.Report))
	if !ok {
		return ""
	}
	return svgPanelChart(spec)
}

func (d *runArchiveHTMLReportData) RootCauseGroups() []reportRootCauseGroup {
	if d.RootCause == nil {
		return nil
	}
	return reportRootCauseGroups(d.RootCause, d.RootCauseHypotheses, reportTimeLocation(d.Report))
}

// MainFinding is what the root cause says happened, for the start of a report whose
// readers decide; "" when it found nothing or the profile has none.
func (d *runArchiveHTMLReportData) MainFinding() string {
	if d.RootCause == nil || !d.RootCause.answers() {
		return ""
	}
	return d.RootCause.Summary
}

var rcaNumberedKey = regexp.MustCompile(`^[a-z_]+_\d+$`)

// rcaSlideHypothesisKey begins the key of a hypothesis on a slide.
const rcaSlideHypothesisKey = "Hypothesis "

// rcaSlideLabels are a hypothesis's CSV measures named as the documents label them.
var rcaSlideLabels = map[string]string{
	"chain": "Evidence", "evidence": "Archived evidence", "contradicting": "Contradicting evidence", "falsification": "Would disprove it",
	"disproof_check": "Disproof check", "competing": "Also supported", "limitations": "Limitation", "owner": "Likely owner",
	"accepted": "Accepted cause", "relation": "Related causes", "duration_note": "Duration",
}

// rcaSlideCells are a hypothesis's measures that its onset and recovery say in words,
// or that only join it to something.
var rcaSlideCells = []string{"onset_uncertainty_ms", "onset_symptom", "changed_throughout", "episodes", "window_end", "ended_at", "disproof_status"}

// rcaSlideRows are the root cause's CSV rows as a slide tells them: what the analysis
// says first, what it is and which engine made it last, no machine keys, and every
// time in the report's zone.
func rcaSlideRows(rows []pptxCSVRow, view *ReportRootCause, hypotheses []ReportRootCauseHypothesis, location *time.Location) []pptxCSVRow {
	if view == nil {
		return rows
	}
	byKey := map[string]ReportRootCauseHypothesis{}
	for _, h := range hypotheses {
		byKey[fmt.Sprintf("hypothesis_%d", h.Rank)] = h
	}
	var lead, rest, last []pptxCSVRow
	told, group := map[string]int{}, ""
	if len(rows) > 0 {
		group = rows[0].Group
	}
	if view.Narrative != nil {
		// Claims of one kind are one point.
		for _, claim := range view.Narrative.Claims {
			title, text := rcaClaimTitle(claim.Kind), claim.textIn(location)
			if at, ok := told[title]; ok {
				lead[at].Value += " " + text
				continue
			}
			told[title] = len(lead)
			lead = append(lead, pptxCSVRow{Group: group, Metric: title, Value: text})
		}
	}
	var first []pptxCSVRow
	for _, row := range rows {
		h, hypothesis := byKey[row.Key]
		if hypothesis {
			switch {
			case slices.Contains(rcaSlideCells, row.Metric):
				continue
			case row.Metric == "onset":
				row.Value = h.onsetText(location)
				if h.ChangedThroughout {
					row.Metric = rcaThroughoutTitle
				}
			case row.Metric == "recovery":
				row.Value = h.recoveryText(location)
			case row.Metric == "duration_note":
				row.Value = capitalizeFirst(row.Value)
			}
		}
		if rcaNumberedKey.MatchString(row.Key) {
			row.Key = rcaHumanize(row.Key)
		}
		if label, ok := rcaSlideLabels[row.Metric]; ok && hypothesis {
			row.Metric = label
		}
		row.Value = rcaTimesIn(row.Value, location)
		switch {
		case row.Key == "narrative":
			// Its claims are told above.
		case row.Key == "" && row.Metric == "validity":
			// Its reasons are told with it.
			row.Metric, row.Value = "Run validity", rcaValidityTitle(row.Value)+rcaValidityReasonsSuffix(view.ValidityReasons)
			first = append(first, row) // Whether the rest can be relied on.
		case row.Key == "" && row.Metric == "validity_reasons":
		case row.Key == "" && (row.Metric == "summary" || row.Metric == "decision_needed"):
			first = append(first, row)
		case row.Key == "" && slices.Contains([]string{"source", "schema_version", "analysis_id", "engine", "completed_at", "revision"}, row.Metric):
			last = append(last, row)
		default:
			rest = append(rest, row)
		}
	}
	return slices.Concat(first, lead, rest, last)
}
