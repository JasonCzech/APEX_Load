package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	rcaHandoffSchema = "apexload.rca_handoff.v1"
	// maxRCAHandoffExemplars bounds the traces of a hand-off, and
	// maxRCAHandoffItems each of its lists: a ticket is read, not searched.
	maxRCAHandoffExemplars = 5
	maxRCAHandoffItems     = 10
	// rcaHandoffTextBytes bounds one line of the Markdown.
	rcaHandoffTextBytes = 2 << 10
)

// RCAHandoff is one hypothesis as a ticket for the people who can fix it. All
// of it is the analysis's own words but the exemplars and the links, which are
// made for the response.
type RCAHandoff struct {
	Schema       string `json:"schema"`
	TestID       string `json:"test_id"`
	TestName     string `json:"test_name,omitempty"`
	AnalysisID   string `json:"analysis_id"`
	Revision     int64  `json:"revision"`
	HypothesisID string `json:"hypothesis_id"`
	Rank         int    `json:"rank"`
	Title        string `json:"title"`
	// What are the changes the cause explains.
	What  []string        `json:"what"`
	Where RCAHandoffWhere `json:"where"`
	When  RCAHandoffWhen  `json:"when"`
	// Confidence is how sure the cause is and Severity how much what it explains
	// cost the run; Impact says that in words.
	Confidence string   `json:"confidence"`
	Severity   string   `json:"severity,omitempty"`
	Impact     []string `json:"impact"`
	// Validity and Acceptance are the run's.
	Validity   string `json:"validity"`
	Acceptance string `json:"acceptance"`
	// Evidence says what supports the cause and Contradicting what speaks
	// against it; Falsification would disprove it, and Disproof is what became
	// of that check.
	Evidence      []string `json:"evidence"`
	Contradicting []string `json:"contradicting,omitempty"`
	Falsification string   `json:"falsification,omitempty"`
	// DisproofStatus is holds, fails or not_checked; one that fails was observed.
	DisproofStatus string   `json:"disproof_status,omitempty"`
	Disproof       string   `json:"disproof,omitempty"`
	NextSteps      []string `json:"next_steps"`
	Owner          string   `json:"owner,omitempty"`
	// Exemplars are traced requests of what changed, from while it was changed:
	// errors first, then the slowest. ExemplarNote says why there are none, or
	// what they lack.
	Exemplars    []RCAHandoffExemplar `json:"exemplars"`
	ExemplarNote string               `json:"exemplar_note,omitempty"`
	// Links open the time or a component in the run's monitoring products.
	Links []RCAHandoffLink `json:"links"`
	// ReportURL opens the hypothesis in the dashboard. It is absent when the
	// controller does not know its public address; ReportPath is always the
	// path below that address.
	ReportURL  string   `json:"report_url,omitempty"`
	ReportPath string   `json:"report_path"`
	Notes      []string `json:"notes,omitempty"`
}

// RCAHandoffWhere is where the cause is said to be and what it was found in.
type RCAHandoffWhere struct {
	// Transactions are the transactions and actions that changed.
	Transactions []string `json:"transactions,omitempty"`
	// Path leads from a symptom to its evidence.
	Path       []string `json:"path,omitempty"`
	Components []string `json:"components,omitempty"`
	Devices    []string `json:"devices,omitempty"`
	// DeviceEvidence says what the report has of the devices at the time.
	DeviceEvidence []string `json:"device_evidence,omitempty"`
	// AppBuild names the app builds the run's devices opened.
	AppBuild string `json:"app_build,omitempty"`
}

// RCAHandoffWhen is when what the cause explains began and ended. All of it is
// absent for a breached limit without a change.
type RCAHandoffWhen struct {
	Onset              *time.Time `json:"onset,omitempty"`
	OnsetUncertaintyMs int64      `json:"onset_uncertainty_ms,omitempty"`
	// OnsetSymptom is what began then, and Episodes how often it came, absent when
	// it came once.
	OnsetSymptom string `json:"onset_symptom,omitempty"`
	Episodes     int    `json:"episodes,omitempty"`
	// End is when it had recovered, or was last seen changed, as Recovery says.
	End      *time.Time `json:"end,omitempty"`
	Recovery string     `json:"recovery,omitempty"`
	// DurationNote says how long it was seen changed where it is not known whether it
	// lasted in between: Onset to End is then no duration.
	DurationNote string `json:"duration_note,omitempty"`
	// ChangedThroughout says that nothing began at Onset: what it explains already
	// differed from the baseline run when it was first judged.
	ChangedThroughout bool `json:"changed_throughout,omitempty"`
}

// RCAHandoffExemplar is a traced request. A trace ID and its links are absent
// where the request's group redacts run evidence.
type RCAHandoffExemplar struct {
	Name       string           `json:"name"`
	Group      string           `json:"group,omitempty"`
	At         time.Time        `json:"at"`
	DurationMs float64          `json:"duration_ms"`
	Success    bool             `json:"success"`
	StatusCode int              `json:"status_code,omitempty"`
	ErrorClass string           `json:"error_class,omitempty"`
	TraceID    string           `json:"trace_id,omitempty"`
	Links      []RCAHandoffLink `json:"links,omitempty"`
}

// RCAHandoffLink is an absolute link and what it opens.
type RCAHandoffLink struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// handleGetRCAHandoff returns a hypothesis of a completed analysis, the leading
// one unless the request names another, as a ticket: Markdown, or JSON.
func (s *Server) handleGetRCAHandoff(w http.ResponseWriter, r *http.Request) {
	analysis, ok := s.rcaAnalysisForRequest(w, r)
	if !ok {
		return
	}
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if format != "" && format != "markdown" && format != "json" {
		writeError(w, http.StatusBadRequest, "invalid format: want markdown or json")
		return
	}
	if analysis.State != storage.RCAStateCompleted || rcaAnalysisPayloadOf(analysis).Assessment == nil {
		writeError(w, http.StatusConflict, "root-cause analysis has not completed")
		return
	}
	extendArtifactWriteDeadline(w)
	response := s.currentRCAAnalysisResponse(r.Context(), analysis)
	at := 0
	if id := strings.TrimSpace(r.URL.Query().Get("hypothesis")); id != "" {
		at = slices.IndexFunc(response.View.Hypotheses, func(h ReportRootCauseHypothesis) bool { return h.ID == id })
	}
	if at < 0 || at >= len(response.View.Hypotheses) {
		writeError(w, http.StatusNotFound, "hypothesis not found")
		return
	}
	out := newRCAHandoff(response.Assessment, response.View, response.View.Hypotheses[at])
	out.TestID = analysis.TestID
	out.Where.DeviceEvidence = rcaHandoffDevices(rcaAnalysisPayloadOf(analysis).rcaDeviceEvidence, response.Assessment, out.HypothesisID)
	s.addRCAHandoffRun(r.Context(), &out, response.Assessment)
	out.setReport()
	w.Header().Set("Cache-Control", "no-store")
	if format != "json" {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderRCAHandoffMarkdown(&out)))
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// newRCAHandoff is what an analysis itself says of a hypothesis.
func newRCAHandoff(a *rca.Assessment, view *ReportRootCause, h ReportRootCauseHypothesis) RCAHandoff {
	out := RCAHandoff{
		Schema: rcaHandoffSchema, AnalysisID: view.AnalysisID, Revision: view.Revision, HypothesisID: h.ID, Rank: h.Rank, Title: h.Title,
		What: rcaHandoffItems(h.Explains), Confidence: h.Confidence, Severity: h.Severity, Impact: rcaHandoffItems(h.Impact),
		When:     RCAHandoffWhen{Onset: h.Onset, OnsetUncertaintyMs: h.OnsetUncertaintyMs, OnsetSymptom: h.OnsetSymptom, Episodes: h.Episodes, End: h.EndedAt, Recovery: h.Recovery, DurationNote: h.DurationNote, ChangedThroughout: h.ChangedThroughout},
		Validity: rcaValidityTitle(view.Validity) + rcaValidityReasonsSuffix(view.ValidityReasons), Acceptance: rcaHumanize(view.Acceptance),
		Falsification: h.Falsification, DisproofStatus: h.DisproofStatus, Disproof: h.Disproof, Owner: h.Owner,
		Exemplars: []RCAHandoffExemplar{}, Links: []RCAHandoffLink{},
	}
	if len(h.Explains) > 0 {
		out.Title += ": " + h.Explains[0]
	}
	if len(h.Contradicting) > 0 {
		out.Contradicting = rcaHandoffItems(h.Contradicting)
	}
	notes := append(view.notesWithoutObservations(), h.Limitations...)
	notes = append(slices.Clone(h.leadsAhead), notes...)
	if text := h.acceptedText(); text != "" {
		notes = append([]string{text}, notes...)
	}
	if len(notes) > 0 {
		out.Notes = rcaHandoffItems(notes)
	}
	evidence := slices.Clone(h.Chain)
	if h.AddedTime != "" {
		evidence = append(evidence, h.AddedTime)
	}
	of := func(change string, lines []string, ranks []int) {
		if slices.Contains(ranks, h.Rank) && len(lines) > 0 {
			evidence = append(evidence, change+": "+strings.Join(lines, "; "))
		}
	}
	for _, x := range view.Attributions {
		of(x.Change, x.Lines, x.Hypotheses)
	}
	for _, x := range view.Contributions {
		of(x.Change, x.Steps, x.Hypotheses)
	}
	for _, x := range view.Errors {
		of(x.Change, x.Details, x.Hypotheses)
	}
	out.Evidence = rcaHandoffItems(evidence)
	var steps []string
	for _, step := range h.NextSteps {
		if step.Kind == rcaStepLink {
			out.Links = append(out.Links, RCAHandoffLink{Text: step.Text, URL: step.URL})
		} else {
			steps = append(steps, step.Text)
		}
	}
	out.NextSteps = rcaHandoffItems(steps)
	source := rcaHypothesisOf(a, h.ID)
	if out.Where.Path = h.Path; len(h.Path) > maxRCAHandoffItems {
		// The way in and where it ends matter the most.
		half := maxRCAHandoffItems / 2
		out.Where.Path = slices.Concat(h.Path[:half], []string{fmt.Sprintf("%d more in the report", len(h.Path)-2*half)}, h.Path[len(h.Path)-half:])
	}
	add := func(names *[]string, name string) {
		if name != "" && !slices.Contains(*names, name) {
			*names = append(*names, name)
		}
	}
	for _, symptom := range rcaHandoffSymptoms(a, source) {
		add(&out.Where.Transactions, symptom.name)
	}
	if impact := rcaImpactOf(a, source); impact != nil && impact.Devices != nil {
		out.Where.Devices = slices.Clone(impact.Devices.Names)
	}
	for _, node := range a.Graph.Nodes {
		if !slices.Contains(source.Nodes, node.ID) {
			continue
		}
		switch node.Kind {
		case rca.NodeDevice:
			add(&out.Where.Devices, node.Label)
		case rca.NodeTransaction, rca.NodeAction, rca.NodeMonitorSource:
		default:
			add(&out.Where.Components, node.Label)
		}
	}
	for _, names := range []*[]string{&out.Where.Transactions, &out.Where.Components, &out.Where.Devices} {
		*names = rcaHandoffItems(*names)
	}
	return out
}

func rcaHypothesisOf(a *rca.Assessment, id string) rca.Hypothesis {
	if at := slices.IndexFunc(a.Hypotheses, func(h rca.Hypothesis) bool { return h.ID == id }); at >= 0 {
		return a.Hypotheses[at]
	}
	return rca.Hypothesis{}
}

// rcaHandoffItems is a list cut to what a ticket holds, saying how much it lost.
func rcaHandoffItems(items []string) []string {
	if more := len(items) - maxRCAHandoffItems; more > 0 {
		return append(slices.Clone(items[:maxRCAHandoffItems]), fmt.Sprintf("%d more in the report", more))
	}
	return append([]string{}, items...)
}

// rcaHandoffSymptom is a transaction or action that a hypothesis explains, and
// from when to when it was changed; without a change both are zero.
type rcaHandoffSymptom struct {
	node, population, name string
	from, to               time.Time
}

// rcaHandoffSymptoms are the transactions and actions a hypothesis explains, the
// one its confidence is for first.
func rcaHandoffSymptoms(a *rca.Assessment, h rca.Hypothesis) []rcaHandoffSymptom {
	var out []rcaHandoffSymptom
	add := func(series string, from, to time.Time) {
		if population, name, ok := rcaSeriesPopulation(series); ok {
			out = append(out, rcaHandoffSymptom{node: population + ":" + name, population: population, name: name, from: from, to: to})
		}
	}
	for _, id := range slices.Concat([]string{rcaConfidenceSymptom(h)}, h.Symptoms) {
		if at := slices.IndexFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.ID == id }); at >= 0 {
			x := a.Anomalies[at]
			from, to := x.Onset, x.End
			if !from.IsZero() {
				from = from.Add(-x.OnsetUncertainty)
			}
			add(x.Series, from, to)
		}
		if at := slices.IndexFunc(a.StateSymptoms, func(s rca.StateSymptom) bool { return s.Target.ID == id }); at >= 0 {
			add(a.StateSymptoms[at].Target.SeriesID, time.Time{}, time.Time{})
		}
	}
	return out
}

// rcaSeriesPopulation is the population and the name of a transaction's or an
// action's series, as the dashboard's rcaSeriesPopulation tells them.
func rcaSeriesPopulation(id string) (population, name string, ok bool) {
	parts := strings.Split(id, "/")
	if len(parts) < 3 || parts[0] != rca.NodeTransaction && parts[0] != rca.NodeAction {
		return "", "", false
	}
	end := len(parts) - 1
	if _, class := rcaErrorClassTitles[parts[end]]; class && len(parts) >= 4 && parts[end-1] == "errors" {
		end--
	}
	return parts[0], strings.Join(parts[1:end], "/"), true
}

// rcaHandoffDevices counts what the analysis kept of the devices around what a
// hypothesis is about. The lines themselves stay in the report: they are for
// editors, and a ticket is read by others.
func rcaHandoffDevices(evidence rcaDeviceEvidence, a *rca.Assessment, id string) []string {
	h := rcaHypothesisOf(a, id)
	about := slices.Clone(h.Symptoms)
	for _, step := range h.Chain {
		about = append(about, step.From, step.To)
	}
	var out []string
	for _, x := range evidence.DeviceExcerpts {
		if !slices.Contains(about, x.AnomalyID) || len(x.Lines) == 0 {
			continue
		}
		text := x.Device + ": " + reportCountNoun(int64(len(x.Lines))+x.OmittedLines, "device log line", "device log lines")
		if slices.ContainsFunc(x.Lines, func(line RCADeviceLogLine) bool { return line.Crash }) {
			text += ", a crash or not-responding report among them"
		}
		out = append(out, text)
	}
	for _, x := range evidence.DeviceMedia {
		if slices.Contains(about, x.AnomalyID) {
			out = append(out, x.Device+": "+strings.ReplaceAll(x.Kind, "_", " ")+" at "+x.At.UTC().Format("15:04:05 UTC"))
		}
	}
	return rcaHandoffItems(out)
}

// setReport links the report, by its path alone when the controller's public
// address is not known.
func (h *RCAHandoff) setReport() {
	h.ReportPath = "/" + rcaReportLink(url.PathEscape(h.TestID), h.AnalysisID, h.HypothesisID)
	if h.ReportURL = rcaAbsoluteReportLink(h.TestID, h.AnalysisID, h.HypothesisID); h.ReportURL != "" {
		return
	}
	h.Notes = append(h.Notes, "This controller's public address is not configured (APEXLOAD_PUBLIC_URL), so the report is given by its path and not as a link.")
}

// addRCAHandoffRun adds what comes from the run and its archive: its name, the
// app builds and the exemplars. The archive may be gone while the analysis
// remains, which leaves them out and says so.
func (s *Server) addRCAHandoffRun(ctx context.Context, out *RCAHandoff, a *rca.Assessment) {
	test, _ := s.archiveDomainService().GetTestSummary(out.TestID)
	if test != nil {
		out.TestName = test.Name
	}
	gone := func(err error) {
		if err != nil {
			slog.Warn("root-cause hand-off without the run's archive", "test_id", out.TestID, "error", err)
		}
		out.ExemplarNote = "The run's archive is no longer available, so there are no exemplar traces."
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, out.TestID)
	if !ok || record == nil {
		gone(nil)
		return
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		gone(err)
		return
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		gone(err)
		return
	}
	if len(manifest.Provenance.DeviceApps) > 0 {
		out.Where.AppBuild = openedAppText(manifest.Provenance.DeviceApps)
		if manifest.Provenance.DeviceAppsIncomplete {
			out.Notes = append(out.Notes, deviceAppsIncompleteWarning)
		}
	}
	s.addRCAHandoffExemplars(out, a, test, record, manifest)
}

// addRCAHandoffExemplars picks the traced requests of the first transaction or
// action that changed and has any, and of a transaction's actions: most
// transactions send no request of their own.
func (s *Server) addRCAHandoffExemplars(out *RCAHandoff, a *rca.Assessment, test *ManagedTest, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) {
	symptoms := rcaHandoffSymptoms(a, rcaHypothesisOf(a, out.HypothesisID))
	if len(symptoms) == 0 {
		out.ExemplarNote = "What changed is of no transaction or action, so there are no exemplar traces of it."
		return
	}
	if manifest.ExemplarsFile == "" {
		out.ExemplarNote = "No exemplar traces were captured for this run. They need trace context on its requests."
		return
	}
	wanted, tops := make([]map[string]bool, len(symptoms)), make([]*exemplarTopK, len(symptoms))
	for i, symptom := range symptoms {
		// A nested transaction's actions are below its children.
		wanted[i], tops[i] = map[string]bool{symptom.node: true}, &exemplarTopK{k: maxRCAHandoffExemplars}
		for grew := true; grew; {
			grew = false
			for _, edge := range a.Graph.Edges {
				if edge.Kind == rca.EdgeContains && edge.Used && wanted[i][edge.From] && !wanted[i][edge.To] {
					wanted[i][edge.To], grew = true, true
				}
			}
		}
	}
	err := forEachArchivedExemplar(record, manifest, func(seq int, x ArchiveExemplar) {
		if x.Reason == exemplarReasonNearMedian {
			return
		}
		for i, symptom := range symptoms {
			if wanted[i][x.Population+":"+x.Name] && (symptom.from.IsZero() || !x.Timestamp.Before(symptom.from)) && (symptom.to.IsZero() || !x.Timestamp.After(symptom.to)) {
				tops[i].offer(rankedExemplar{ArchiveExemplar: x, seq: seq})
			}
		}
	})
	if err != nil {
		slog.Warn("root-cause hand-off without exemplars", "test_id", out.TestID, "error", err)
		out.ExemplarNote = "The run's exemplar traces could not be read."
		return
	}
	of := max(0, slices.IndexFunc(tops, func(top *exemplarTopK) bool { return len(top.ranked()) > 0 }))
	symptom, top := symptoms[of], tops[of]
	targets, err := s.runTraceLinkTargets(test)
	if err != nil {
		slog.Warn("exemplar trace links unavailable", "test_id", out.TestID, "error", err)
	}
	retained, withheld := authoredRequestRetentionForTest(test), false
	for _, x := range top.ranked() {
		item := RCAHandoffExemplar{Name: x.Name, Group: x.Group, At: x.Timestamp.UTC(), DurationMs: x.DurationMs, Success: x.Success, StatusCode: x.StatusCode, ErrorClass: x.ErrorClass}
		// A ticket leaves the run's access control, so a group that redacts its
		// evidence, or that is no longer known, keeps its trace IDs.
		if retained[strings.TrimSpace(x.Group)] {
			item.TraceID = x.TraceID
			for _, link := range linkExemplar(x.ArchiveExemplar, targets).Links {
				item.Links = append(item.Links, RCAHandoffLink{Text: rcaProviderTitle(link.Provider), URL: link.URL})
			}
		} else {
			withheld = true
		}
		out.Exemplars = append(out.Exemplars, item)
	}
	switch {
	case len(out.Exemplars) == 0 && symptom.from.IsZero():
		out.ExemplarNote = "No exemplar trace of " + symptom.name + " was captured."
	case len(out.Exemplars) == 0:
		out.ExemplarNote = "No exemplar trace of " + symptom.name + " was captured while it was changed."
	case withheld:
		out.ExemplarNote = "Trace IDs are left out where the script redacts run evidence, or is no longer known."
	case symptom.from.IsZero():
		out.ExemplarNote = "When this began is not known, so these are of the whole run."
	}
	if of > 0 {
		out.ExemplarNote = strings.TrimSpace("No exemplar trace of " + symptoms[0].name + " was captured while it was changed; these are of " + symptom.name + ". " + out.ExemplarNote)
	}
	if len(out.Exemplars) == 0 && manifest.ExemplarsTruncated {
		out.ExemplarNote += " The run's exemplars were cut to their limit."
	}
}

// renderRCAHandoffMarkdown writes a hand-off as a ticket. Names come from the
// system under test, so every text is escaped to be literal on its own line.
func renderRCAHandoffMarkdown(h *RCAHandoff) string {
	var b strings.Builder
	text := func(value string) string { return strings.TrimSpace(ciMarkdownLineText(value, rcaHandoffTextBytes)) }
	line := func(label, value string) {
		if value = text(value); value != "" {
			fmt.Fprintf(&b, "- **%s:** %s\n", label, value)
		}
	}
	section := func(title string, write func()) {
		before := b.Len()
		b.WriteString("\n## " + title + "\n\n")
		empty := b.Len()
		if write(); b.Len() == empty {
			kept := b.String()[:before]
			b.Reset()
			b.WriteString(kept)
		}
	}
	list := func(items []string) func() {
		return func() {
			for _, item := range items {
				if item = text(rcaTimesIn(item, time.UTC)); item != "" {
					b.WriteString("- " + item + "\n")
				}
			}
		}
	}
	link := func(l RCAHandoffLink) string {
		if target := rcaHandoffURL(l.URL); target != "" {
			return "[" + text(l.Text) + "](" + target + ")"
		}
		return text(l.Text)
	}

	b.WriteString("# " + text(h.Title) + "\n\n")
	run := h.TestID
	if h.TestName != "" && h.TestName != h.TestID {
		run = h.TestName + " (" + h.TestID + ")"
	}
	line("Run", run)
	cause := "Likely cause"
	if h.DisproofStatus == signatures.FalsificationFails {
		cause = "Unsettled cause"
	}
	line(cause, strings.TrimSpace(fmt.Sprintf("ranked %d, %s", h.Rank, ReportRootCauseHypothesis{DisproofStatus: h.DisproofStatus, Confidence: h.Confidence, Severity: h.Severity, Impact: h.Impact}.Strength())))
	if h.DisproofStatus == signatures.FalsificationFails {
		line("Caution", rcaDisprovedText)
	}
	when := ReportRootCauseHypothesis{Onset: h.When.Onset, OnsetUncertaintyMs: h.When.OnsetUncertaintyMs, OnsetSymptom: h.When.OnsetSymptom, Episodes: h.When.Episodes, EndedAt: h.When.End, Recovery: h.When.Recovery, DurationNote: h.When.DurationNote}
	if h.When.Onset != nil {
		began := "Began"
		if h.When.ChangedThroughout {
			began = rcaThroughoutTitle
		}
		line(began, when.onsetText(time.UTC))
	}
	line("Recovery", when.recoveryText(time.UTC))
	line("Duration", capitalizeFirst(when.DurationNote))
	line("Run validity", rcaTimesIn(h.Validity, time.UTC))
	line("Acceptance criteria", rcaTimesIn(h.Acceptance, time.UTC))
	if target := rcaHandoffURL(h.ReportURL); target != "" {
		fmt.Fprintf(&b, "- **Report:** <%s>\n", target)
	} else {
		line("Report path", h.ReportPath)
	}

	section("What", list(h.What))
	section("Where", func() {
		line("Changed", strings.Join(h.Where.Transactions, ", "))
		line("Path", strings.Join(h.Where.Path, " → "))
		line("Components", strings.Join(h.Where.Components, ", "))
		line("Devices", strings.Join(h.Where.Devices, ", "))
		line("App build", h.Where.AppBuild)
		if len(h.Where.DeviceEvidence) > 0 {
			line("In the report, for editors", strings.Join(h.Where.DeviceEvidence, "; "))
		}
	})
	section("Impact", list(h.Impact))
	section("Evidence", func() {
		list(h.Evidence)()
		line("Contradicting evidence", rcaTimesIn(reportListOr(h.Contradicting, "none found"), time.UTC))
		line("Would disprove it", rcaTimesIn(h.Falsification, time.UTC))
		line("Disproof check", rcaTimesIn(h.Disproof, time.UTC))
	})
	section("Next steps", func() {
		list(h.NextSteps)()
		line("Likely owner", h.Owner)
	})
	section("Exemplar traces", func() {
		for _, x := range h.Exemplars {
			parts := []string{text(x.At.Format("15:04:05.000 UTC")), text(x.Name), formatReportCount(int64(x.DurationMs+.5)) + " ms"}
			switch {
			case !x.Success && x.ErrorClass != "":
				parts = append(parts, text("failed: "+x.ErrorClass))
			case !x.Success:
				parts = append(parts, "failed")
			}
			if x.StatusCode != 0 {
				parts = append(parts, fmt.Sprintf("status %d", x.StatusCode))
			}
			if x.TraceID != "" {
				parts = append(parts, "trace "+text(x.TraceID))
			}
			for _, l := range x.Links {
				parts = append(parts, link(l))
			}
			b.WriteString("- " + strings.Join(parts, ", ") + "\n")
		}
		if h.ExemplarNote != "" {
			if len(h.Exemplars) > 0 {
				b.WriteString("\n")
			}
			b.WriteString(text(h.ExemplarNote) + "\n")
		}
	})
	section("Links", func() {
		for _, l := range h.Links {
			b.WriteString("- " + link(l) + "\n")
		}
	})
	section("Notes", list(h.Notes))
	return b.String()
}

// rcaHandoffURL is an absolute web link that can stand in Markdown, "" for
// anything else.
func rcaHandoffURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Scheme != "https" && parsed.Scheme != "http" {
		return ""
	}
	return strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E", " ", "%20", "`", "%60", "\\", "%5C", "|", "%7C").Replace(raw)
}
