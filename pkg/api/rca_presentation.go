package api

import (
	"fmt"
	"html/template"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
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
	switch {
	case h.Severity != "" && h.Confidence != "":
		parts = append(parts, rcaLowerFirst(rcaImpactTitle(h.Severity)))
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
			rows = append(rows, reportRootCauseRow{Label: label, Values: values})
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
	if h.WindowEnd != nil {
		add("Last change ended", formatReportDateTimeIn(*h.WindowEnd, location))
	}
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
func reportRootCauseGroups(view *ReportRootCause, hypotheses []ReportRootCauseHypothesis) []reportRootCauseGroup {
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
	return groups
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
		for i := 0; i < len(rows); i++ {
			// Rows of one label ("What to check next") are one list, as several values are.
			row := reportRootCauseRow{Label: rows[i].Label, Values: slices.Clone(rows[i].Values)}
			for ; row.Label != "" && i+1 < len(rows) && rows[i+1].Label == row.Label; i++ {
				row.Values = append(row.Values, rows[i+1].Values...)
			}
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
	for _, group := range reportRootCauseGroups(view, hypotheses) {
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

func (d *runArchiveHTMLReportData) RootCauseGroups() []reportRootCauseGroup {
	if d.RootCause == nil {
		return nil
	}
	return reportRootCauseGroups(d.RootCause, d.RootCauseHypotheses)
}

var rcaNumberedKey = regexp.MustCompile(`^[a-z_]+_\d+$`)

// rcaSlideHypothesisKey begins the key of a hypothesis on a slide.
const rcaSlideHypothesisKey = "Hypothesis "

// rcaSlideLabels are a hypothesis's CSV measures named as the documents label them.
var rcaSlideLabels = map[string]string{
	"chain": "Evidence", "evidence": "Archived evidence", "contradicting": "Contradicting evidence", "falsification": "Would disprove it",
	"disproof_check": "Disproof check", "competing": "Also supported", "limitations": "Limitation", "owner": "Likely owner",
	"window_end": "Last change ended", "accepted": "Accepted cause", "relation": "Related causes",
}

// rcaSlideRows are the root cause's CSV rows as a slide tells them: what the analysis
// says first, what it is and which engine made it last, and no machine keys.
func rcaSlideRows(rows []pptxCSVRow) []pptxCSVRow {
	var lead, rest, last []pptxCSVRow
	told := map[string]int{}
	for _, row := range rows {
		if rcaNumberedKey.MatchString(row.Key) {
			row.Key = rcaHumanize(row.Key)
		}
		if label, ok := rcaSlideLabels[row.Metric]; ok && strings.HasPrefix(row.Key, rcaSlideHypothesisKey) {
			row.Metric = label
		}
		if row.Metric == "onset_uncertainty_ms" {
			if ms, err := strconv.ParseInt(row.Value, 10, 64); err == nil {
				row.Metric, row.Value = "onset_uncertainty", strings.TrimSpace(rcaUncertaintyText(ms))
			}
		}
		switch {
		case row.Key == "narrative":
			// Claims of one kind are one point.
			row.Key, row.Metric = "", rcaClaimTitle(row.Metric)
			if at, ok := told[row.Metric]; ok {
				lead[at].Value += " " + row.Value
				continue
			}
			told[row.Metric] = len(lead)
			lead = append(lead, row)
		case row.Key == "" && row.Metric == "validity":
			// Its reasons are told with it.
			row.Metric, row.Value = "Run validity", rcaValidityTitle(row.Value)
			if at := slices.IndexFunc(rows, func(r pptxCSVRow) bool { return r.Key == "" && r.Metric == "validity_reasons" && r.Value != "" }); at >= 0 {
				row.Value += ": " + rows[at].Value
			}
			lead = append(lead, row)
		case row.Key == "" && row.Metric == "validity_reasons":
		case row.Key == "" && (row.Metric == "summary" || row.Metric == "decision_needed"):
			lead = append(lead, row)
		case row.Key == "" && slices.Contains([]string{"source", "schema_version", "analysis_id", "engine", "completed_at", "revision"}, row.Metric):
			last = append(last, row)
		default:
			rest = append(rest, row)
		}
	}
	return slices.Concat(lead, rest, last)
}
