package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rcaShowFormats are what rca show --format takes, the default first. JSON is the
// controller's answer as it is; the others show its view, the analysis as every
// report presents it, and add no conclusion of their own.
var rcaShowFormats = []string{"json", "table", "markdown"}

// rcaShowDeviceLines is how many lines of each device log are shown.
const rcaShowDeviceLines = 12

// rcaShown is what rca show presents of an analysis response.
type rcaShown struct {
	AnalysisID  string          `json:"analysis_id"`
	Revision    int64           `json:"revision"`
	State       string          `json:"state"`
	Error       string          `json:"error"`
	AutoAnalyze bool            `json:"auto_analyze"`
	CompletedAt *time.Time      `json:"completed_at"`
	Assessment  *rca.Assessment `json:"assessment"`
	// View is absent from controllers before it.
	View *struct {
		Outcome         string          `json:"outcome"`
		Summary         string          `json:"summary"`
		Decision        string          `json:"decision"`
		Validity        string          `json:"validity"`
		ValidityReasons []string        `json:"validity_reasons"`
		Acceptance      string          `json:"acceptance"`
		Hypotheses      []rcaShownCause `json:"hypotheses"`
		// Attention is the ID of the cause that leads those not accepted, when the
		// leading one is accepted.
		Attention string `json:"attention_hypothesis_id"`
		// Faults say which causes follow from which.
		Faults          []string `json:"faults"`
		Unexplained     []string `json:"unexplained"`
		LoadResponse    []string `json:"load_response"`
		ConfidenceModel []string `json:"confidence_model"`
		ChangeTests     []string `json:"change_tests"`
		Limitations     []string `json:"limitations"`
		// Notes are about the analysis as a whole: that the archive changed since, say.
		Notes             []string `json:"notes"`
		BaselineSelection string   `json:"baseline_selection"`
		Changes           []string `json:"changes"`
		ChangesWithBuild  []string `json:"changes_with_build"`
		Targets           []struct {
			Target   string   `json:"target"`
			Status   string   `json:"status"`
			Findings []string `json:"findings"`
		} `json:"targets"`
		Contributions []struct {
			Change string   `json:"change"`
			Steps  []string `json:"steps"`
		} `json:"contributions"`
		Attributions []struct {
			Change string   `json:"change"`
			Lines  []string `json:"lines"`
		} `json:"attributions"`
		Errors []struct {
			Change  string   `json:"change"`
			Details []string `json:"details"`
		} `json:"errors"`
		BrowserBaseline *struct {
			Summary       string   `json:"summary"`
			Findings      []string `json:"findings"`
			Qualification []string `json:"qualification"`
			Limitations   []string `json:"limitations"`
		} `json:"browser_baseline"`
		BrowserSelection *struct {
			Summary  string   `json:"summary"`
			Reasons  []string `json:"reasons"`
			Rejected []struct {
				TestID  string   `json:"test_id"`
				Reasons []string `json:"reasons"`
			} `json:"rejected"`
		} `json:"browser_selection"`
		// Observations name no cause and are ranked with none.
		Observations []struct {
			Title    string `json:"title"`
			Severity string `json:"severity"`
			Text     string `json:"text"`
		} `json:"observations"`
		Coverage []struct {
			Evidence string `json:"evidence"`
			Status   string `json:"status"`
			Detail   string `json:"detail"`
		} `json:"coverage"`
		CausesSummary string             `json:"causes_summary"`
		Causes        []rcaShownFate     `json:"causes"`
		Narrative     *rcaShownNarration `json:"narrative"`
	} `json:"view"`
	DeviceExcerpts           []rcaShownDeviceLog   `json:"device_excerpts"`
	DeviceMedia              []rcaShownDeviceMedia `json:"device_media"`
	DeviceMediaExpired       bool                  `json:"device_media_expired"`
	DeviceEvidenceRestricted bool                  `json:"device_evidence_restricted"`
}

type rcaShownNarration struct {
	Claims []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	} `json:"claims"`
}

// rcaShownFate is what became of one cause the analysis considered.
type rcaShownFate struct {
	Title       string   `json:"title"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason"`
	MeasureWith []string `json:"measure_with"`
}

type rcaShownCause struct {
	ID         string `json:"id"`
	Rank       int    `json:"rank"`
	Title      string `json:"title"`
	Confidence string `json:"confidence"`
	Severity   string `json:"severity"`
	Accepted   *struct {
		Text string `json:"text"`
	} `json:"accepted"`
	// PlaceOnly says that it is where the symptom's own requests changed, and not
	// why; Consequence that it follows from another of the causes.
	PlaceOnly   bool     `json:"place_only"`
	Consequence bool     `json:"consequence"`
	Relation    []string `json:"relation"`
	Limitations []string `json:"limitations"`
	AddedTime   string   `json:"added_time"`
	Explains    []string `json:"explains"`
	Impact      []string `json:"impact"`
	Chain       []string `json:"chain"`
	Reasons     []string `json:"reasons"`
	// Limit points at the one of Reasons that holds the confidence down.
	Limit *struct {
		Reason *int `json:"reason"`
	} `json:"confidence_limit"`
	Falsification string   `json:"falsification"`
	Disproof      string   `json:"disproof"`
	Probability   string   `json:"probability_text"`
	Contradicting []string `json:"contradicting"`
	NextSteps     []struct {
		Text string `json:"text"`
		URL  string `json:"url"`
	} `json:"next_steps"`
	Owner string     `json:"owner"`
	Onset *time.Time `json:"onset"`
	// Throughout says that nothing began at Onset: it was so from the level's start.
	Throughout         bool  `json:"changed_throughout"`
	OnsetUncertaintyMs int64 `json:"onset_uncertainty_ms"`
	// Episodes is how often what began at Onset came, absent for once. Recovery says
	// whether it had recovered in the end, and EndedAt when that was.
	Episodes int        `json:"episodes"`
	Recovery string     `json:"recovery"`
	EndedAt  *time.Time `json:"ended_at"`
	// DurationNote says how long it was seen, where it is not known whether it lasted in
	// between: Episodes are then the fewest there were.
	DurationNote string `json:"duration_note"`
}

// reasons are why the confidence is what it is, with the one that holds it down marked.
func (h rcaShownCause) reasons() []string {
	out := slices.Clone(h.Reasons)
	if h.Limit != nil && h.Limit.Reason != nil && *h.Limit.Reason >= 0 && *h.Limit.Reason < len(out) {
		out[*h.Limit.Reason] = "Holds the confidence down: " + out[*h.Limit.Reason]
	}
	return out
}

// since says when the cause's symptom began, how exactly that is known and how often
// it came.
func (h rcaShownCause) since() string {
	if h.Onset == nil {
		return "-"
	}
	text := rcaShownTime(*h.Onset)
	if h.Throughout {
		text = "throughout, from " + text
	}
	switch ms := h.OnsetUncertaintyMs; {
	case ms >= 120_000:
		text += fmt.Sprintf(" ± %d min", (ms+30_000)/60_000)
	case ms >= 1000:
		text += fmt.Sprintf(" ± %d s", (ms+500)/1000)
	case ms > 0:
		text += fmt.Sprintf(" ± %d ms", ms)
	}
	switch {
	case h.Episodes > 1 && h.DurationNote != "":
		text += fmt.Sprintf(", in at least %d episodes", h.Episodes)
	case h.Episodes > 1:
		text += fmt.Sprintf(", in %d episodes", h.Episodes)
	}
	return text
}

// recovered says whether the cause's symptom is over, and since when, as the reports do.
func (h rcaShownCause) recovered() string {
	if h.Recovery == "" {
		return ""
	}
	text := "Recovery: " + strings.ToUpper(h.Recovery[:1]) + h.Recovery[1:]
	if h.EndedAt == nil {
		return text
	}
	if strings.HasPrefix(h.Recovery, "not ") {
		return text + ", at " + rcaShownTime(*h.EndedAt)
	}
	return text + " by " + rcaShownTime(*h.EndedAt)
}

type rcaShownDeviceLog struct {
	Device       string    `json:"device"`
	VUserID      int       `json:"vuser_id"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	OmittedLines int64     `json:"omitted_lines"`
	Incomplete   bool      `json:"incomplete"`
	Lines        []struct {
		At    *time.Time `json:"at"`
		Level string     `json:"level"`
		Text  string     `json:"text"`
	} `json:"lines"`
}

type rcaShownDeviceMedia struct {
	Device   string    `json:"device"`
	VUserID  int       `json:"vuser_id"`
	Kind     string    `json:"kind"`
	Artifact string    `json:"artifact"`
	At       time.Time `json:"at"`
	Action   string    `json:"action"`
}

// rcaPage writes one page as plain text or as Markdown. What it is given comes from
// the controller, and quotes names and log lines of the system under test: it is
// written as literal text.
type rcaPage struct {
	strings.Builder
	markdown bool
}

func (p *rcaPage) text(value string) string {
	value = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.Is(unicode.C, r):
			return -1 // Escape sequences, and what hides or reorders text.
		}
		return r
	}, value)
	if p.markdown {
		return markdownLiteral(value)
	}
	return value
}

func (p *rcaPage) heading(level int, title string) {
	if p.Len() > 0 {
		p.WriteString("\n")
	}
	if p.markdown {
		p.WriteString(strings.Repeat("#", level) + " " + p.text(title) + "\n\n")
		return
	}
	p.WriteString(p.text(title) + "\n")
}

func (p *rcaPage) line(value string) {
	if value == "" {
		return
	}
	p.WriteString(p.text(value) + "\n")
	if p.markdown {
		p.WriteString("\n")
	}
}

// list writes the values under a label, or nothing without any.
func (p *rcaPage) list(label string, values []string) {
	texts := make([]string, len(values))
	for i, value := range values {
		texts[i] = p.text(value)
	}
	p.items(label, texts)
}

// items is list for values already written as text.
func (p *rcaPage) items(label string, values []string) {
	if len(values) == 0 {
		return
	}
	indent := "  "
	if p.markdown {
		p.WriteString("**" + p.text(label) + "**\n\n")
		indent = ""
	} else {
		p.WriteString(p.text(label) + "\n")
	}
	for _, value := range values {
		p.WriteString(indent + "- " + value + "\n")
	}
	if p.markdown {
		p.WriteString("\n")
	}
}

// link is a text with the address it opens, or the text alone when that is no web
// address.
func (p *rcaPage) link(text, address string) string {
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return p.text(text)
	}
	if p.markdown {
		return "[" + p.text(text) + "](" + strings.NewReplacer("(", "%28", ")", "%29").Replace(parsed.String()) + ")"
	}
	return p.text(text) + ": " + parsed.String()
}

func (p *rcaPage) table(header []string, rows [][]string) {
	if p.markdown {
		p.WriteString("| " + strings.Join(header, " | ") + " |\n|" + strings.Repeat("---|", len(header)) + "\n")
		for _, row := range rows {
			cells := make([]string, len(row))
			for i, cell := range row {
				cells[i] = p.text(cell)
			}
			p.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		}
		return
	}
	w := tabwriter.NewWriter(p, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, strings.ToUpper(strings.Join(header, "\t")))
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = p.text(cell)
		}
		fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
	_ = w.Flush()
}

// writeRCAShown presents an analysis response in a format other than JSON.
func writeRCAShown(out io.Writer, response []byte, format string) error {
	var shown rcaShown
	if err := json.Unmarshal(response, &shown); err != nil {
		return fmt.Errorf("the root-cause analysis could not be read: %w", err)
	}
	page := &rcaPage{markdown: format == "markdown"}
	page.heading(2, "Root cause")
	switch {
	case shown.View != nil:
		page.view(&shown)
	case shown.Assessment != nil:
		page.assessment(shown.Assessment)
	default:
		page.line(rcaStateText(&shown))
	}
	page.devices(&shown)
	if shown.AnalysisID != "" {
		about := "Analysis " + shown.AnalysisID + ", revision " + strconv.FormatInt(shown.Revision, 10)
		if shown.CompletedAt != nil {
			about += ", completed " + rcaShownTime(*shown.CompletedAt)
		}
		if !page.markdown || !strings.HasSuffix(page.String(), "\n\n") {
			page.WriteString("\n")
		}
		page.WriteString(page.text(about+".") + "\n")
	}
	_, err := io.WriteString(out, page.String())
	return err
}

func rcaShownTime(at time.Time) string { return at.UTC().Format("2006-01-02 15:04:05 UTC") }

func rcaStateText(shown *rcaShown) string {
	switch shown.State {
	case "", "none":
		if shown.AutoAnalyze {
			return "The analysis has not started yet; the project analyzes every archived run."
		}
		return "The run has not been analyzed. Start an analysis with apexctl rca analyze."
	case "failed":
		if shown.Error != "" {
			return "The analysis failed: " + shown.Error
		}
	}
	return "The analysis is " + shown.State + "."
}

func (p *rcaPage) view(shown *rcaShown) {
	view := shown.View
	p.line(view.Summary)
	p.list("Note", view.Notes)
	if view.Decision != "" {
		p.line("Decision: " + view.Decision)
	}
	var facts [][]string
	for _, fact := range [][]string{{"Outcome", strings.ReplaceAll(view.Outcome, "_", " ")}, {"Run validity", view.Validity}, {"Acceptance", strings.ReplaceAll(view.Acceptance, "_", " ")}} {
		if fact[1] != "" {
			facts = append(facts, fact)
		}
	}
	if len(facts) > 0 {
		p.table([]string{"Question", "Answer"}, facts)
		p.WriteString("\n")
	}
	// The view has the reasons as codes; its narrative says them.
	if sure := shown.claims("certainty"); len(sure) > 0 {
		p.list("How sure", sure)
	} else {
		p.list("Why the run's validity is "+view.Validity, rcaCodesWords(view.ValidityReasons))
	}
	var targets []string
	for _, target := range view.Targets {
		text := target.Target
		if target.Status != "" {
			text += " (" + target.Status + ")"
		}
		if len(target.Findings) > 0 {
			text += ": " + strings.Join(target.Findings, "; ")
		}
		targets = append(targets, text)
	}
	p.list("Limits breached", targets)
	if view.BaselineSelection != "" {
		p.list("Baseline", []string{view.BaselineSelection})
	}
	changes := view.ChangesWithBuild
	if len(changes) == 0 {
		changes = view.Changes
	}
	p.list("What differs from the baseline's setup", changes)
	if len(view.Hypotheses) > 0 {
		p.heading(3, "Causes")
		var rows [][]string
		for _, h := range view.Hypotheses {
			title := h.Title
			if h.PlaceOnly {
				title += " (where, not why)"
			}
			if h.Consequence {
				title += " (follows from another)"
			}
			if h.ID != "" && h.ID == view.Attention {
				title += " (needs attention next)"
			}
			rows = append(rows, []string{strconv.Itoa(h.Rank), title, orDash(h.Confidence), orDash(h.Severity), h.since()})
		}
		p.table([]string{"Rank", "Cause", "Confidence", "Severity", "Since"}, rows)
		if len(view.Faults) > 0 {
			p.WriteString("\n")
			p.list("Faults and what follows from them", view.Faults)
		}
	}
	for _, h := range view.Hypotheses {
		p.heading(3, strconv.Itoa(h.Rank)+". "+h.Title)
		if h.Accepted != nil {
			p.line(h.Accepted.Text)
		}
		p.list("Related causes", h.Relation)
		p.list("Explains", h.Explains)
		p.list("Impact", h.Impact)
		p.line(h.recovered())
		if h.DurationNote != "" {
			p.line("Duration: " + strings.ToUpper(h.DurationNote[:1]) + h.DurationNote[1:])
		}
		if h.AddedTime != "" {
			p.line("Added time: " + h.AddedTime)
		}
		p.list("Evidence for it", h.Chain)
		p.list("Evidence against it", h.Contradicting)
		// What raised the confidence, and the doubts that lowered it.
		p.list("Confidence", h.reasons())
		p.list("Limits of this finding", h.Limitations)
		if h.Falsification != "" {
			p.line("Would disprove it: " + h.Falsification)
		}
		if h.Disproof != "" {
			p.line("Disproof check: " + h.Disproof)
		}
		if h.Probability != "" {
			p.line("Probability: " + h.Probability)
		}
		var steps []string
		for _, step := range h.NextSteps {
			steps = append(steps, p.link(step.Text, step.URL))
		}
		p.items("Next steps", steps)
		if h.Owner != "" {
			p.line("Who can usually do them: " + h.Owner)
		}
	}
	if len(view.Unexplained) > 0 {
		p.heading(3, "Unexplained")
		p.list("No cause explains", view.Unexplained)
	}
	if len(view.LoadResponse) > 0 {
		p.heading(3, "As the load grew")
		p.list("What ran out or bent", view.LoadResponse)
	}
	p.behind(shown)
	p.fates(view.CausesSummary, view.Causes)
	if len(view.ConfidenceModel)+len(view.ChangeTests) > 0 {
		p.heading(3, "How it was judged")
		p.list("How confidence was measured", view.ConfidenceModel)
		p.list("Changes tested against chance", view.ChangeTests)
	}
	var gaps []string
	for _, c := range view.Coverage {
		if c.Status == rca.CoverageComplete || c.Status == rca.CoverageNotUsed {
			continue
		}
		text := rcaCodeWords(c.Evidence) + ": " + rcaCodeWords(c.Status)
		if c.Detail != "" {
			text += ", " + c.Detail
		}
		gaps = append(gaps, text)
	}
	// Its claim of what evidence had gaps names only the first of the rows below.
	missing := slices.DeleteFunc(shown.claims("missing"), func(text string) bool {
		return len(gaps) > 0 && strings.HasPrefix(text, "Evidence with gaps: ")
	})
	if len(missing) > 0 {
		p.heading(3, "Missing")
		p.list("What the analysis did not have", missing)
	}
	if len(gaps) > 0 {
		p.heading(3, "Evidence coverage gaps")
		p.list("Evidence that was not whole", gaps)
	}
	if len(view.Limitations) > 0 {
		p.heading(3, "Limitations")
		p.list("Read it with these in mind", view.Limitations)
	}
}

// behind presents what the changes are made of, what the pages did against their own
// baseline, and what else the run showed.
func (p *rcaPage) behind(shown *rcaShown) {
	view := shown.View
	var steps, added, results, observed []string
	for _, c := range view.Contributions {
		steps = append(steps, c.Change+": "+strings.Join(c.Steps, "; "))
	}
	for _, a := range view.Attributions {
		added = append(added, a.Change+": "+strings.Join(a.Lines, "; "))
	}
	for _, e := range view.Errors {
		results = append(results, e.Change+": "+strings.Join(e.Details, "; "))
	}
	if len(steps)+len(added)+len(results) > 0 {
		p.heading(3, "Behind each change")
		p.list("Steps", steps)
		p.list("Where the added time went", added)
		p.list("Results", results)
	}
	if view.BrowserBaseline != nil || view.BrowserSelection != nil {
		p.heading(3, "Browser documents")
	}
	if b := view.BrowserBaseline; b != nil {
		p.line(b.Summary)
		p.list("Against the baseline", b.Findings)
		p.list("How far the baseline compares", b.Qualification)
		p.list("Limits of this comparison", b.Limitations)
	}
	if s := view.BrowserSelection; s != nil {
		p.line(s.Summary)
		p.list("Why", rcaCodesWords(s.Reasons))
		var rejected []string
		for _, r := range s.Rejected {
			rejected = append(rejected, strings.TrimSuffix(r.TestID+": "+strings.Join(rcaCodesWords(r.Reasons), ", "), ": "))
		}
		p.list("Runs not taken as the baseline", rejected)
	}
	for _, o := range view.Observations {
		text := o.Title
		if o.Severity != "" {
			text += " (" + o.Severity + ")"
		}
		if o.Text != "" {
			text += ": " + o.Text
		}
		observed = append(observed, text)
	}
	if len(observed) > 0 {
		p.heading(3, "Also observed in the run")
		p.list("Not ranked as causes", observed)
	}
}

// rcaCodeWords are a code's own words.
func rcaCodeWords(code string) string { return strings.ReplaceAll(code, "_", " ") }

func rcaCodesWords(codes []string) []string {
	out := make([]string, len(codes))
	for i, code := range codes {
		out[i] = rcaCodeWords(code)
	}
	return out
}

// claims are what the view's narrative says of a kind.
func (s *rcaShown) claims(kind string) []string {
	if s.View == nil || s.View.Narrative == nil {
		return nil
	}
	var texts []string
	for _, claim := range s.View.Narrative.Claims {
		if claim.Kind == kind {
			texts = append(texts, claim.Text)
		}
	}
	return texts
}

// fates presents the causes that were considered and are no hypothesis.
func (p *rcaPage) fates(summary string, causes []rcaShownFate) {
	if summary == "" && len(causes) == 0 {
		return
	}
	p.heading(3, "Causes considered")
	p.line(summary)
	for _, group := range [][2]string{{"ruled_out", "Ruled out"}, {"not_supported", "Not supported (weak evidence)"}, {"not_measured", "Not measured"}} {
		var texts []string
		for _, c := range causes {
			if c.Status == group[0] {
				reason := strings.TrimSpace(c.Reason)
				if reason != "" && len(c.MeasureWith) > 0 && !strings.HasSuffix(reason, ".") {
					reason += "." // What to measure is a sentence of its own.
				}
				texts = append(texts, strings.TrimSpace(strings.Join(append([]string{c.Title + ": " + reason}, c.MeasureWith...), " ")))
			}
		}
		p.list(group[1], texts)
	}
}

// assessment presents the answer of a controller that sends no view of it: what it
// decided, by the names the assessment has.
func (p *rcaPage) assessment(a *rca.Assessment) {
	p.line("Outcome: " + strings.ReplaceAll(a.Outcome, "_", " "))
	if a.Validity.Verdict != "" {
		p.line("Run validity: " + a.Validity.Verdict)
	}
	if len(a.Hypotheses) == 0 {
		return
	}
	var rows [][]string
	for i, h := range a.Hypotheses {
		rows = append(rows, []string{strconv.Itoa(i + 1), h.Signature, orDash(h.Confidence)})
	}
	p.table([]string{"Rank", "Cause", "Confidence"}, rows)
}

// devices presents what the run's devices logged and showed around the changes.
func (p *rcaPage) devices(shown *rcaShown) {
	if len(shown.DeviceExcerpts) == 0 && len(shown.DeviceMedia) == 0 && !shown.DeviceEvidenceRestricted {
		return
	}
	p.heading(3, "Devices")
	if shown.DeviceEvidenceRestricted {
		p.line("The devices' logs, video and screenshots are for the project's editors.")
	}
	for _, log := range shown.DeviceExcerpts {
		var lines []string
		for _, line := range log.Lines[:min(len(log.Lines), rcaShowDeviceLines)] {
			text := strings.TrimSpace(line.Level + " " + line.Text)
			if line.At != nil {
				text = line.At.UTC().Format("15:04:05.000") + " " + text
			}
			lines = append(lines, text)
		}
		if more := int64(len(log.Lines)-len(lines)) + log.OmittedLines; more > 0 {
			lines = append(lines, fmt.Sprintf("(%d more)", more))
		}
		if log.Incomplete {
			lines = append(lines, "(the log does not hold all the device wrote then)")
		}
		if len(lines) == 0 {
			lines = []string{"(no lines)"}
		}
		p.list(fmt.Sprintf("Log of %s, VUser %d, %s to %s", log.Device, log.VUserID, rcaShownTime(log.From), rcaShownTime(log.To)), lines)
	}
	var media []string
	for _, m := range shown.DeviceMedia {
		text := fmt.Sprintf("%s of %s, VUser %d, at %s", m.Kind, m.Device, m.VUserID, rcaShownTime(m.At))
		if m.Action != "" {
			text += ", " + m.Action
		}
		media = append(media, text+": "+m.Artifact)
	}
	label := "Video and screenshots"
	if shown.DeviceMediaExpired {
		label += " (the files have expired)"
	}
	p.list(label, media)
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func validateRCAShowFormat(format string) error {
	if !slices.Contains(rcaShowFormats, format) {
		return fmt.Errorf("--format must be %s", strings.Join(rcaShowFormats, ", "))
	}
	return nil
}
