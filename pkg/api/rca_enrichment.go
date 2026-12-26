package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Post-analysis enrichment: once a run's analysis has found when something
// changed, the providers the run was monitored with are asked once more what
// they recorded about those times. The answers are frozen in a new evidence
// revision and the run is analyzed once again. The first analysis is complete
// before any provider is asked, and nothing here changes it.

const rcaEnrichmentSchema = "apexload.rca_enrichment.v1"

// Bounds on one enrichment.
const (
	// rcaEnrichmentMaxWindows are the anomaly windows asked about, each padded
	// by rcaEnrichmentPad.
	rcaEnrichmentMaxWindows = 5
	rcaEnrichmentPad        = 2 * time.Minute
	// rcaEnrichmentMaxCalls and rcaEnrichmentMaxTime bound all the requests of
	// one enrichment together.
	rcaEnrichmentMaxCalls = 20
	// rcaEnrichmentMaxDiagnostics and rcaEnrichmentMaxEntities bound what is
	// kept, and rcaEnrichmentMaxBytes its size within the evidence revision.
	rcaEnrichmentMaxDiagnostics = 500
	rcaEnrichmentMaxEntities    = 400
	rcaEnrichmentMaxBytes       = 1 << 20
	// rcaEnrichmentReasonBytes bounds the reason kept for one source.
	rcaEnrichmentReasonBytes = 200
)

// rcaEnrichmentMaxTime is a variable so tests can reach it.
var rcaEnrichmentMaxTime = 60 * time.Second

// Enrichment limitations: a budget ended it early or answers were cut, and
// sources that could not be asked.
const (
	limitationEnrichmentPartial     = "enrichment_partial"
	limitationEnrichmentUnavailable = "enrichment_provider_unavailable"
)

// What came of asking one source.
const (
	enrichmentComplete    = "complete"
	enrichmentPartial     = "partial"
	enrichmentUnavailable = "unavailable"
)

var errEnrichmentCalls = errors.New("the enrichment's requests are used up")

// rcaEnrichmentWindow is a time an anomaly was found in, with its padding.
type rcaEnrichmentWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// rcaEnrichmentPlan makes an analysis an enriched one: the analysis that found
// the windows, and what to ask about. It is frozen when the analysis is
// queued. An analysis with one never causes another.
type rcaEnrichmentPlan struct {
	Of      string                `json:"of"`
	Windows []rcaEnrichmentWindow `json:"windows"`
}

// rcaEnrichment is what the providers answered, frozen in the evidence
// revision the enriched analysis reads.
type rcaEnrichment struct {
	Schema string `json:"schema"`
	// AnalysisID is the analysis that asked, and Of the one that found the
	// windows.
	AnalysisID string                  `json:"analysis_id"`
	Of         string                  `json:"of"`
	Windows    []rcaEnrichmentWindow   `json:"windows"`
	Sources    []rcaEnrichmentSource   `json:"sources"`
	Topology   []rcaEnrichmentTopology `json:"topology,omitempty"`
	// Diagnostics have the archive's form.
	Diagnostics []RunMonitorDiagnostic `json:"diagnostics,omitempty"`
	Calls       int                    `json:"calls"`
	// Stopped says why asking ended before every window was covered.
	Stopped string `json:"stopped,omitempty"`
}

type rcaEnrichmentSource struct {
	SourceID string `json:"source_id"`
	Pack     string `json:"pack"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
}

type rcaEnrichmentTopology struct {
	SourceID string                   `json:"source_id"`
	Entities []monitorprovider.Entity `json:"entities"`
}

// digest identifies the answers in an analysis's inputs.
func (e *rcaEnrichment) digest() string {
	if e == nil {
		return ""
	}
	// Of what is read back, not of what was kept: a string that is not valid
	// UTF-8 is another one once stored.
	body, _ := json.Marshal(e)
	var kept rcaEnrichment
	if json.Unmarshal(body, &kept) == nil {
		body, _ = json.Marshal(kept)
	}
	return sha256BytesHex(body)
}

// providerPull is one question to a source: what it recorded in a window, and
// what its entities are, which is asked once per source.
type providerPull struct {
	From, To time.Time
	// Window is where the window itself begins. What was recorded from From
	// until then only says whether what is in it is usual: the run may not have
	// seen it.
	Window   time.Time
	Topology bool
	// Call is asked before every request to the provider. An error means that
	// no more may be made.
	Call func() error
	// Kubernetes holds what clusters listed, which answers for every window.
	Kubernetes *kubernetesListings
}

// providerAnswer is what a source recorded, cut to what the pack may keep.
// Partial says that there was more, and Missing why some of what was asked could
// not be read.
type providerAnswer struct {
	Diagnostics []monitorprovider.Diagnostic
	Topology    []monitorprovider.Entity
	Partial     bool
	Missing     string
}

// enrichmentPuller is the hook of a source that enrichment can ask, or nil.
func enrichmentPuller(job storage.RunMonitorJob) func(*Server, context.Context, storage.RunMonitorJob, providerPull) (providerAnswer, error) {
	d, ok := lookupProvider(job.Source.Pack)
	if !ok || d.PullDiagnostics == nil {
		return nil
	}
	return d.PullDiagnostics
}

// enrichmentWindows are the times to ask about: those of the symptoms the
// hypotheses explain, the best first, then the largest other symptoms and
// changes, those that keep coming back last: however large, they are no news.
// Changes that chance explains are not asked about.
// Windows that overlap are one.
func enrichmentWindows(assessment *rca.Assessment) []rcaEnrichmentWindow {
	if assessment == nil {
		return nil
	}
	rank := map[string]int{}
	for i, h := range assessment.Hypotheses {
		for _, id := range h.Symptoms {
			if _, ok := rank[id]; !ok {
				rank[id] = i
			}
		}
	}
	anomalies := slices.DeleteFunc(slices.Clone(assessment.Anomalies), func(a rca.Anomaly) bool { return a.FDRRejected })
	order := func(a rca.Anomaly) int {
		if i, ok := rank[a.ID]; ok {
			return i
		}
		switch {
		case a.Recurring:
			return len(assessment.Hypotheses) + 2
		case a.Role == rca.RoleSymptom:
			return len(assessment.Hypotheses)
		}
		return len(assessment.Hypotheses) + 1
	}
	slices.SortStableFunc(anomalies, func(a, b rca.Anomaly) int {
		return cmp.Or(cmp.Compare(order(a), order(b)), cmp.Compare(math.Abs(b.PeakZ), math.Abs(a.PeakZ)))
	})
	var out []rcaEnrichmentWindow
	for _, a := range anomalies {
		w := rcaEnrichmentWindow{From: a.Onset.Add(-a.OnsetUncertainty - rcaEnrichmentPad).UTC(), To: a.End.Add(rcaEnrichmentPad).UTC()}
		if a.Onset.IsZero() || !w.To.After(w.From) {
			continue
		}
		at := len(out)
		for {
			i := slices.IndexFunc(out, func(o rcaEnrichmentWindow) bool { return !w.From.After(o.To) && !o.From.After(w.To) })
			if i < 0 {
				break
			}
			if out[i].From.Before(w.From) {
				w.From = out[i].From
			}
			if out[i].To.After(w.To) {
				w.To = out[i].To
			}
			at, out = min(at, i), slices.Delete(out, i, i+1)
		}
		if len(out) < rcaEnrichmentMaxWindows {
			out = slices.Insert(out, min(at, len(out)), w)
		}
	}
	return out
}

// queueRCAEnrichment queues the enriched analysis of a completed one, when the
// project or the request asked for enrichment, the analysis found something to
// ask about and a source of the run can be asked. Failing to is logged: the
// first analysis stands either way.
func (s *Server) queueRCAEnrichment(analysis *storage.RCAAnalysis, payload rcaAnalysisPayload) {
	if payload.Enrichment != nil || payload.Inputs.Enrichment != "" || payload.Assessment == nil {
		return
	}
	if !payload.Request.Enrich && !projectAnalysisGates(s.store, analysis.ProjectID).RootCause.AutoEnrich {
		return
	}
	windows := enrichmentWindows(payload.Assessment)
	if len(windows) == 0 {
		return
	}
	store, ok := s.store.(storage.RCAStore)
	monitors, hasMonitors := s.store.(storage.RunMonitorStore)
	if !ok || !hasMonitors {
		return
	}
	jobs, err := monitors.ListRunMonitorJobs(analysis.ProjectID, analysis.TestID)
	if err != nil {
		slog.Warn("the run's monitor sources could not be read to enrich its root-cause evidence", "test_id", analysis.TestID, "error", err)
		return
	}
	if !slices.ContainsFunc(jobs, func(job storage.RunMonitorJob) bool {
		return enrichmentPuller(job) != nil && job.Source.ExecutorMode == "direct"
	}) {
		return
	}
	next := rcaAnalysisPayload{Request: payload.Request, Inputs: payload.Inputs, ArchiveManifest: payload.ArchiveManifest, BrowserSelection: payload.BrowserSelection, BaselineSelection: payload.BaselineSelection, BaselineNamed: payload.BaselineNamed,
		Enrichment: &rcaEnrichmentPlan{Of: analysis.ID, Windows: windows}}
	body, err := json.Marshal(next)
	if err != nil {
		return
	}
	// One per analysis: the first analysis's ID is in the digest.
	origin := firstNonEmpty(analysis.Origin, storage.RCAOriginRequested)
	digest := sha256BytesHex([]byte(rcaInputDigest(payload.Inputs, payload.Attempt) + "\x00enrichment\x00" + analysis.ID))
	queued, created, err := store.CreateRCAAnalysisWithOrigin(analysis.ProjectID, analysis.TestID, digest, origin, body, time.Now())
	if err != nil {
		slog.Warn("the enriched root-cause analysis was not queued", "test_id", analysis.TestID, "analysis_id", analysis.ID, "error", err)
		return
	}
	if created {
		slog.Info("queued an enriched root-cause analysis", "test_id", analysis.TestID, "analysis_id", queued.ID, "of", analysis.ID)
		s.wakeRCAWorker()
	}
}

// enrichRCAInputs asks the providers what an enriched analysis planned to and
// freezes the answers in a new evidence revision, which becomes the one the
// analysis reads. Providers that fail are recorded in it; only a store that
// cannot keep it, or cancellation, fails.
func (s *Server) enrichRCAInputs(ctx context.Context, store storage.RCAStore, analysis *storage.RCAAnalysis, payload *rcaAnalysisPayload, term executionLeaseTerm) error {
	evidence, ok := s.frozenRCAEvidence(analysis, *payload)
	if !ok {
		return errors.New("the evidence revision to enrich could not be read")
	}
	var jobs []storage.RunMonitorJob
	if monitors, ok := s.store.(storage.RunMonitorStore); ok {
		var err error
		if jobs, err = monitors.ListRunMonitorJobs(analysis.ProjectID, analysis.TestID); err != nil {
			return fmt.Errorf("read the run's monitor sources: %w", err)
		}
	}
	enrichment := s.pullRCAEnrichment(ctx, analysis.ID, *payload.Enrichment, jobs)
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.runner != nil && !s.runner.executionLeaseTermCurrent(term) {
		return context.Canceled
	}
	evidence.Enrichment, evidence.Enriched, evidence.CapturedAt = enrichment, true, time.Now().UTC()
	body, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	revision, err := store.AppendRCAEvidenceRevision(analysis.ProjectID, analysis.TestID, body, time.Now(), nil)
	if err != nil {
		return fmt.Errorf("keep the enriched evidence: %w", err)
	}
	payload.Inputs.EvidenceRevision, payload.Inputs.Enrichment = revision.Revision, enrichment.digest()
	return nil
}

// pullRCAEnrichment asks each source about each window, the most telling
// window first, until the requests or the time are used up.
func (s *Server) pullRCAEnrichment(parent context.Context, analysisID string, plan rcaEnrichmentPlan, jobs []storage.RunMonitorJob) *rcaEnrichment {
	ctx, cancel := context.WithTimeout(parent, rcaEnrichmentMaxTime)
	defer cancel()
	out := &rcaEnrichment{Schema: rcaEnrichmentSchema, AnalysisID: analysisID, Of: plan.Of, Windows: plan.Windows, Sources: []rcaEnrichmentSource{}}
	if len(out.Windows) > rcaEnrichmentMaxWindows {
		out.Windows = out.Windows[:rcaEnrichmentMaxWindows]
	}
	// A provider client may make requests at once.
	var mu sync.Mutex
	call := func() error {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if out.Calls >= rcaEnrichmentMaxCalls {
			return errEnrichmentCalls
		}
		out.Calls++
		return nil
	}
	// Sources bound to a dependency come first: what they say is connected.
	jobs = slices.Clone(jobs)
	slices.SortStableFunc(jobs, func(a, b storage.RunMonitorJob) int {
		return cmp.Or(cmp.Compare(min(len(b.Source.Service), 1), min(len(a.Source.Service), 1)), cmp.Compare(a.Source.ID, b.Source.ID))
	})
	type asked struct {
		job     storage.RunMonitorJob
		pull    func(*Server, context.Context, storage.RunMonitorJob, providerPull) (providerAnswer, error)
		at      int
		covered int
	}
	var sources []*asked
	for _, job := range jobs {
		pull := enrichmentPuller(job)
		if pull == nil {
			continue
		}
		source := rcaEnrichmentSource{SourceID: job.Source.ID, Pack: job.Source.Pack, State: enrichmentComplete}
		if job.Source.ExecutorMode != "direct" {
			// The controller holds neither a collector's route nor its
			// credentials.
			source.State, source.Reason = enrichmentUnavailable, "its collector queries it, and only while a run is monitored"
		} else {
			sources = append(sources, &asked{job: job, pull: pull, at: len(out.Sources)})
		}
		out.Sources = append(out.Sources, source)
	}
	kept := &enrichmentRoom{seen: map[string]bool{}}
	kubernetes := &kubernetesListings{}
	for i := range out.Windows {
		for _, source := range sources {
			state := &out.Sources[source.at]
			if state.State == enrichmentUnavailable {
				continue
			}
			from, to := out.Windows[i].From, out.Windows[i].To
			if from.Before(source.job.StartedAt) {
				from = source.job.StartedAt.UTC()
			}
			if end := source.job.LoadEndedAt; end != nil && to.After(*end) {
				to = end.UTC()
			}
			if !to.After(from) {
				continue
			}
			if out.Stopped == "" && ctx.Err() != nil {
				out.Stopped = "time"
			}
			if out.Stopped != "" {
				state.State = enrichmentPartial
				continue
			}
			since := from.Add(-rca.EventHabitSpan)
			if since.Before(source.job.StartedAt) {
				since = source.job.StartedAt.UTC()
			}
			answer, err := source.pull(s, ctx, source.job, providerPull{From: since, Window: from, To: to, Topology: source.covered == 0, Call: call, Kubernetes: kubernetes})
			source.covered++
			if kept.keep(out, source.job.Source.ID, answer) || answer.Partial {
				state.State, state.Reason = enrichmentPartial, "more was recorded than is kept"
			}
			if answer.Missing != "" {
				state.State, state.Reason = enrichmentPartial, scrubTextBounded(answer.Missing, rcaEnrichmentReasonBytes)
			}
			switch {
			case err == nil:
			case errors.Is(err, errEnrichmentCalls):
				out.Stopped, state.State = "requests", enrichmentPartial
			case ctx.Err() != nil:
				out.Stopped, state.State = "time", enrichmentPartial
			case source.covered == 1 && len(answer.Diagnostics) == 0 && len(answer.Topology) == 0:
				// One that answered some of it is asked about the other windows.
				state.State, state.Reason = enrichmentUnavailable, scrubTextBounded(err.Error(), rcaEnrichmentReasonBytes)
			default:
				state.State, state.Reason = enrichmentPartial, scrubTextBounded(err.Error(), rcaEnrichmentReasonBytes)
			}
		}
	}
	return out
}

// inEnrichmentWindows reports whether a diagnostic is of a time that was asked
// about, and not only of the time before it: it began in a window, or was still
// open in one.
func inEnrichmentWindows(windows []rcaEnrichmentWindow, d monitorprovider.Diagnostic) bool {
	end, err := time.Parse(time.RFC3339Nano, d.Properties["end_time"])
	open := err != nil && strings.EqualFold(d.Status, "open")
	if err != nil {
		end = d.TimestampUTC
	}
	return slices.ContainsFunc(windows, func(w rcaEnrichmentWindow) bool {
		return !d.TimestampUTC.After(w.To) && (open || !end.Before(w.From))
	})
}

// enrichmentRoom keeps what the answers hold, once each, within the bounds.
type enrichmentRoom struct {
	seen map[string]bool
	// earlier are the diagnostics from before the windows, which may take half
	// of the room, by number and by size.
	earlier, earlierBytes int
	bytes                 int
	entities              int
}

// keep adds an answer and reports whether some of it had no room.
func (r *enrichmentRoom) keep(out *rcaEnrichment, source string, answer providerAnswer) (cut bool) {
	fits := func(v any) bool {
		body, err := json.Marshal(v)
		if err != nil || r.bytes+len(body) > rcaEnrichmentMaxBytes {
			return false
		}
		r.bytes += len(body)
		return true
	}
	// Those of the windows first: the others only say whether they are usual.
	diagnostics, before := []monitorprovider.Diagnostic{}, []monitorprovider.Diagnostic{}
	for _, d := range answer.Diagnostics {
		if inEnrichmentWindows(out.Windows, d) {
			diagnostics = append(diagnostics, d)
		} else {
			before = append(before, d)
		}
	}
	inside := len(diagnostics)
	for i, d := range append(diagnostics, before...) {
		key := strings.Join([]string{"diagnostic", source, d.Kind, d.ID}, "\x00")
		if r.seen[key] {
			continue
		}
		row := RunMonitorDiagnostic{SourceID: source, Diagnostic: d}
		had := r.bytes
		if len(out.Diagnostics) >= rcaEnrichmentMaxDiagnostics || i >= inside && r.earlier >= rcaEnrichmentMaxDiagnostics/2 || !fits(row) {
			cut = true
			continue
		}
		if i >= inside {
			size := r.bytes - had
			if r.earlierBytes+size > rcaEnrichmentMaxBytes/2 {
				r.bytes, cut = had, true
				continue
			}
			r.earlier++
			r.earlierBytes += size
		}
		r.seen[key] = true
		out.Diagnostics = append(out.Diagnostics, row)
	}
	var entities []monitorprovider.Entity
	for _, e := range answer.Topology {
		key := strings.Join([]string{"entity", source, e.Type, e.ID}, "\x00")
		if r.seen[key] {
			continue
		}
		if r.entities >= rcaEnrichmentMaxEntities || !fits(e) {
			cut = true
			continue
		}
		r.seen[key] = true
		r.entities++
		entities = append(entities, e)
	}
	if len(entities) > 0 {
		out.Topology = append(out.Topology, rcaEnrichmentTopology{SourceID: source, Entities: entities})
	}
	return cut
}

// limitations say what the enrichment could not ask or keep.
func (e *rcaEnrichment) limitations() []rca.Limitation {
	if e == nil {
		return nil
	}
	var partial, unavailable []string
	for _, source := range e.Sources {
		name := printableSource(source.SourceID)
		if source.Reason != "" {
			name += " (" + source.Reason + ")"
		}
		switch source.State {
		case enrichmentPartial:
			partial = append(partial, name)
		case enrichmentUnavailable:
			unavailable = append(unavailable, name)
		}
	}
	var out []rca.Limitation
	if len(partial) > 0 || e.Stopped != "" {
		detail := "the providers were not asked everything about the times of the anomalies"
		switch e.Stopped {
		case "requests":
			detail += fmt.Sprintf(": the %d requests allowed were used", rcaEnrichmentMaxCalls)
		case "time":
			detail += fmt.Sprintf(": the %s allowed ran out", rcaEnrichmentMaxTime)
		}
		if len(partial) > 0 {
			detail += "; incomplete for " + listSome(partial, ", ")
		}
		out = append(out, rca.Limitation{Code: limitationEnrichmentPartial, Detail: detail})
	}
	if len(unavailable) > 0 {
		out = append(out, rca.Limitation{Code: limitationEnrichmentUnavailable, Detail: "sources that could not be asked about the times of the anomalies: " + listSome(unavailable, ", ")})
	}
	return out
}

// coverage says what was asked and what came of it.
func (e *rcaEnrichment) coverage() rca.Coverage {
	c := rca.Coverage{Evidence: "enrichment", Status: rca.CoverageComplete}
	asked := 0
	for _, source := range e.Sources {
		if source.State != enrichmentUnavailable {
			asked++
		}
	}
	entities := 0
	for _, t := range e.Topology {
		entities += len(t.Entities)
	}
	c.Detail = fmt.Sprintf("%d sources asked about %d times with %d requests: %d diagnostics and %d entities; what happened at other times was not asked", asked, len(e.Windows), e.Calls, len(e.Diagnostics), entities)
	switch {
	case asked == 0:
		c.Status = rca.CoverageMissing
	case len(e.limitations()) > 0:
		c.Status = rca.CoveragePartial
	}
	return c
}

// addEnrichment reads the frozen answers after the archive's diagnostics, so
// that what both hold counts once and cites the archive.
func (e *providerEvents) addEnrichment(enrichment *rcaEnrichment) {
	if len(e.levels) == 0 {
		return
	}
	file := e.file
	defer func() { e.file = file }()
	e.file = "enrichment"
	defer func() { e.earlier = false }()
	for _, row := range enrichment.Diagnostics {
		// What was read for its habit alone is no news: the time before it was
		// not read, so nothing says whether it was usual.
		e.earlier = len(enrichment.Windows) > 0 && !inEnrichmentWindows(enrichment.Windows, row.Diagnostic)
		e.add(row.SourceID, row.Diagnostic)
	}
}

// enrichedManifest is a manifest whose sources also hold the entities the
// enrichment found, for the graph alone.
func enrichedManifest(manifest *RunArchiveManifest, enrichment *rcaEnrichment) *RunArchiveManifest {
	if enrichment == nil || len(enrichment.Topology) == 0 {
		return manifest
	}
	out := *manifest
	out.MonitorCoverage = slices.Clone(manifest.MonitorCoverage)
	for i := range out.MonitorCoverage {
		c := &out.MonitorCoverage[i]
		known := map[[2]string]bool{}
		for _, e := range c.Topology {
			known[[2]string{e.Type, e.ID}] = true
		}
		for _, t := range enrichment.Topology {
			if t.SourceID != c.SourceID {
				continue
			}
			for _, e := range t.Entities {
				if !known[[2]string{e.Type, e.ID}] {
					known[[2]string{e.Type, e.ID}] = true
					c.Topology = append(slices.Clip(c.Topology), e)
				}
			}
		}
	}
	return &out
}

// enrichedAnswer is the enriched analysis that made an evidence revision, when
// it answers a request with these inputs: a second request for the same run
// must neither analyze it a third time nor ask the providers again.
func enrichedAnswer(store storage.RCAStore, project, testID string, evidence rcaEvidence, inputs rca.InputDigests) *storage.RCAAnalysis {
	if evidence.Enrichment == nil {
		return nil
	}
	analysis, err := store.GetRCAAnalysis(project, testID, evidence.Enrichment.AnalysisID)
	if err != nil || analysis == nil || rcaAnalysisCutByBudget(analysis) {
		return nil
	}
	switch analysis.State {
	case storage.RCAStateQueued, storage.RCAStateRunning, storage.RCAStateCompleted:
	default:
		return nil
	}
	had := rcaAnalysisPayloadOf(analysis).Inputs
	had.EvidenceRevision, had.Enrichment = inputs.EvidenceRevision, inputs.Enrichment
	if had != inputs {
		return nil
	}
	return analysis
}

// enrichmentToldNothingNew reports whether an enriched analysis concludes what
// the first one did, so that it is not announced again.
func (s *Server) enrichmentToldNothingNew(store storage.RCAStore, analysis *storage.RCAAnalysis, payload rcaAnalysisPayload) bool {
	if payload.Enrichment == nil || payload.Assessment == nil {
		return false
	}
	first, err := store.GetRCAAnalysis(analysis.ProjectID, analysis.TestID, payload.Enrichment.Of)
	if err != nil || first == nil {
		return false
	}
	before := rcaAnalysisPayloadOf(first).Assessment
	leading := func(a *rca.Assessment) string {
		if len(a.Hypotheses) == 0 {
			return ""
		}
		lead := rcaLeadingFirst(a)[0]
		return lead.Signature + "\x00" + lead.Confidence
	}
	return before != nil && before.Outcome == payload.Assessment.Outcome && leading(before) == leading(payload.Assessment)
}

// withoutEnrichmentRecords is an evidence revision's payload without the
// providers' answers, which the bundle does not carry: its assessment cites
// the ones that count.
func withoutEnrichmentRecords(payload json.RawMessage) json.RawMessage {
	var evidence rcaEvidence
	if json.Unmarshal(payload, &evidence) != nil || evidence.Enrichment == nil {
		return payload
	}
	summary := *evidence.Enrichment
	summary.Diagnostics, summary.Topology = nil, nil
	evidence.Enrichment = &summary
	body, err := json.Marshal(evidence)
	if err != nil {
		return payload
	}
	return body
}
