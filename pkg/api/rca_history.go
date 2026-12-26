package api

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	rcaHistorySchema = "apexload.rca_history.v1"
	rcaDiffSchema    = "apexload.rca_revision_diff.v1"
	// rcaHistoryRuns is how many runs a history tells of unless it is asked for
	// others, and maxRCAHistoryRuns at most.
	rcaHistoryRuns    = 10
	maxRCAHistoryRuns = 50
	// rcaHistoryLookback is how many more runs are read, to find what the oldest
	// one told of compares with.
	rcaHistoryLookback = 20
	// maxRCABackfill bounds the older analyses one request adds to the index.
	maxRCABackfill = 20
)

// What became of a cause since the run it is compared with.
const (
	rcaCauseNew       = "new"
	rcaCauseRecurring = "recurring"
	rcaCauseResolved  = "resolved"
	rcaCauseUnknown   = "unknown"
)

// rcaCauseRecord is what an analysis keeps for comparing its causes with other
// runs': what it could judge and the load its run offered.
type rcaCauseRecord struct {
	Measured rca.MeasuredCauses `json:"measured"`
	Workload rca.WorkloadKey    `json:"workload"`
	// Environment is the CI environment the run was against, where it said one.
	Environment string `json:"environment,omitempty"`
}

// rcaIndexedWorkload is what the index holds of a run to tell whether another
// one compares with it.
type rcaIndexedWorkload struct {
	rca.WorkloadKey
	Environment string `json:"environment,omitempty"`
}

// rcaCause is a cause an analysis found, as other runs know it.
type rcaCause struct {
	CauseKey, Locus, ID, Signature, Title, Place, Confidence, Severity string
	Rank                                                               int
}

// rcaCauseFacts are an analysis's causes and what it could judge.
type rcaCauseFacts struct {
	engine, validity string
	measured         rca.MeasuredCauses
	causes           []rcaCause
}

func rcaCauseFactsOf(payload rcaAnalysisPayload) rcaCauseFacts {
	a := payload.Assessment
	if a == nil {
		return rcaCauseFacts{}
	}
	out := rcaCauseFacts{engine: a.Inputs.Engine, validity: a.Validity.Verdict}
	if payload.Record != nil {
		out.measured = payload.Record.Measured
		// The record is from before the assessment was cut to fit its size.
		out.measured.HypothesesCut = out.measured.HypothesesCut || a.HypothesesCut > 0
	} else {
		out.measured = rca.MeasuredCausesOf(a)
	}
	// An analysis from before the keys gets them here; the stored one stays.
	keyed := *a
	keyed.Hypotheses = slices.Clone(a.Hypotheses)
	keyed.KeyCauses()
	for _, h := range keyed.Hypotheses {
		c := rcaCause{CauseKey: h.CauseKey, Locus: h.CauseLocus, ID: h.ID, Signature: h.Signature, Title: rcaSignatureTitle(h.Signature), Place: rcaCausePlace(a, h), Confidence: h.Confidence, Rank: h.Rank}
		if impact := rcaImpactOf(a, h); impact != nil {
			c.Severity = impact.Severity
		}
		out.causes = append(out.causes, c)
	}
	return out
}

// of is the cause of the hypothesis id.
func (f rcaCauseFacts) of(id string) (rcaCause, bool) {
	at := slices.IndexFunc(f.causes, func(c rcaCause) bool { return c.ID == id })
	if at < 0 {
		return rcaCause{}, false
	}
	return f.causes[at], true
}

// missed says why an analysis could not have found a cause another one did, or
// "" when it could: only then does its absence say anything. by is the analysis
// that found it, and what names this one's run.
func (f rcaCauseFacts) missed(c rcaCause, by rcaCauseFacts, what string) string {
	switch {
	case f.engine != by.engine:
		return what + " was analyzed by another version of the engine, which may judge it differently"
	case f.validity == rca.ValidityInvalid:
		return what + " was invalid"
	case c.Signature == signatures.ChangeIntroduced.Name && (f.measured.Run == "" || f.measured.Run != by.measured.Baseline) && f.changed():
		return what + " differed from its baseline too, by other changes"
	}
	switch f.measured.Missed(by.measured, c.CauseKey, c.Signature, c.Locus) {
	case "":
		return ""
	case rca.CauseBeside:
		return what + " found a cause of the same kind elsewhere, with evidence at this place too"
	case rca.CauseOtherBaseline:
		return "it showed against a baseline run, and " + what + " was compared with another one or none"
	}
	return what + " did not measure what would show it"
}

// changed reports whether one of the causes is what changed since the baseline.
func (f rcaCauseFacts) changed() bool {
	return slices.ContainsFunc(f.causes, func(c rcaCause) bool { return c.Signature == signatures.ChangeIntroduced.Name })
}

func (f rcaCauseFacts) has(key string) bool {
	return slices.ContainsFunc(f.causes, func(c rcaCause) bool { return c.CauseKey == key })
}

// maxRCAChangesPlaced bounds the changes a cause's place names, and
// maxRCAChangeRunes how much of each value.
const (
	maxRCAChangesPlaced = 3
	maxRCAChangeRunes   = 40
)

// rcaChangedText names what changed since the baseline, so that two causes that
// are the same kinds of change are told apart as their keys tell them. What it
// leaves out it replaces by a part of the key. It is empty for an analysis that
// lists no changes.
func rcaChangedText(a *rca.Assessment, h rca.Hypothesis) string {
	named := map[string]bool{}
	for _, ref := range h.Supporting {
		named[ref.ID] = true
	}
	var changes []rca.RunChange
	for _, c := range a.Changes {
		if !c.Context {
			changes = append(changes, c)
		}
	}
	slices.SortStableFunc(changes, func(x, y rca.RunChange) int {
		of := func(c rca.RunChange) int {
			if slices.ContainsFunc(c.Evidence, func(ref rca.EvidenceRef) bool { return named[ref.ID] }) {
				return 0
			}
			return 1
		}
		return of(x) - of(y)
	})
	if len(changes) == 0 {
		return ""
	}
	left := len(changes) > maxRCAChangesPlaced
	value := func(text string) string {
		runes := []rune(text)
		if len(runes) > maxRCAChangeRunes {
			left = true
			return string(runes[:maxRCAChangeRunes]) + "…"
		}
		return text
	}
	var texts []string
	for _, c := range changes[:min(len(changes), maxRCAChangesPlaced)] {
		text := rcaLowerFirst(rcaHumanize(c.Kind))
		if c.Subject != "" {
			text += " " + value(c.Subject)
		}
		if c.Scope != "" && c.Scope != rca.ChangeScopeRun {
			text += " of " + value(c.Scope)
		}
		if c.Before != "" && c.After != "" && c.Before != c.After {
			text += " from " + value(c.Before) + " to " + value(c.After)
		} else {
			left = true
		}
		texts = append(texts, text)
	}
	out := strings.Join(texts, ", ")
	if more := len(changes) - maxRCAChangesPlaced; more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	if left && h.CauseKey != "" {
		id := strings.TrimPrefix(h.CauseKey, "cause-")
		out += " (" + id[:min(8, len(id))] + ")"
	}
	return out
}

// rcaCausePlace names where a cause is for people, or what changed.
func rcaCausePlace(a *rca.Assessment, h rca.Hypothesis) string {
	locus := h.CauseLocus
	for _, node := range a.Graph.Nodes {
		if node.ID == locus && node.Label != "" {
			return node.Label
		}
	}
	kind, rest, _ := strings.Cut(locus, ":")
	switch {
	case locus == rca.GeneratorsNodeID:
		return "the load generators"
	case strings.HasPrefix(locus, rca.CauseLocusChange):
		return firstNonEmpty(rcaChangedText(a, h), rcaCodesText(strings.Split(rest, "+")))
	case kind == "series":
		parts := strings.Split(rest, "/")
		if parts[0] == "monitor" && len(parts) > 2 {
			return strings.Join(parts[2:], "/") + " · " + rcaProviderTitle(parts[1])
		}
		return strings.ReplaceAll(strings.Join(parts[min(1, len(parts)-1):], " · "), "_", " ")
	}
	return rest
}

// rcaIndexOf is what a completed analysis is compared with other runs' by, or
// nil without an assessment.
func rcaIndexOf(payload rcaAnalysisPayload) *storage.RCAAnalysisIndex {
	a := payload.Assessment
	if a == nil {
		return nil
	}
	facts := rcaCauseFactsOf(payload)
	out := &storage.RCAAnalysisIndex{Outcome: a.Outcome, Engine: facts.engine, Validity: facts.validity, Acceptance: a.Acceptance.Status}
	out.Measured, _ = json.Marshal(facts.measured)
	if payload.Record != nil {
		out.Workload, _ = json.Marshal(rcaIndexedWorkload{payload.Record.Workload, payload.Record.Environment})
	}
	for _, c := range facts.causes {
		out.Hypotheses = append(out.Hypotheses, storage.RCAIndexedHypothesis{CauseKey: c.CauseKey, CauseLocus: c.Locus, Hypothesis: c.ID, Signature: c.Signature, Title: c.Title, Place: c.Place, Confidence: c.Confidence, Severity: c.Severity})
	}
	return out
}

// completeRCAAnalysis records an analysis's outcome, with its index where the
// store keeps one.
func (s *Server) completeRCAAnalysis(store storage.RCAStore, id, owner, state string, body []byte, at time.Time, leaseName, leaseOwner string, generation uint64, index *storage.RCAAnalysisIndex) (recorded bool, err error) {
	err = s.runner.trackDurableWrite(func() error {
		if indexed, ok := store.(storage.RCAHistoryStore); ok {
			recorded, err = indexed.CompleteRCAAnalysisIndexed(id, owner, state, body, at, leaseName, leaseOwner, generation, index)
		} else {
			recorded, err = store.CompleteRCAAnalysisFenced(id, owner, state, body, at, leaseName, leaseOwner, generation)
		}
		return err
	})
	return recorded, err
}

// RCAHistory is what the root-cause analyses of a scenario's runs found, run by
// run: which causes are new, came back or are gone.
type RCAHistory struct {
	Schema     string `json:"schema"`
	ProjectID  string `json:"project_id"`
	ScenarioID string `json:"scenario_id"`
	// Runs are the scenario's analyzed runs, the newest first, each by its latest
	// completed analysis.
	Runs []RCAHistoryRun `json:"runs"`
	// Truncated says the scenario has older analyzed runs than Runs, so that a
	// cause may have been found before its FirstFound.
	Truncated bool `json:"truncated,omitempty"`
	// Causes are those found in any of Runs, the most often found first.
	Causes []RCAHistoryCause `json:"causes"`
	// LastGood is the newest run before the first of Runs that was valid and met
	// its acceptance criteria, and LastGoodText says so, or that there is none.
	LastGood     *RCAHistoryRunRef `json:"last_good,omitempty"`
	LastGoodText string            `json:"last_good_text"`
	Notes        []string          `json:"notes"`
}

// RCAHistoryRunRef names a run and the analysis it is known by.
type RCAHistoryRunRef struct {
	TestID     string    `json:"test_id"`
	TestName   string    `json:"test_name,omitempty"`
	AnalysisID string    `json:"analysis_id"`
	StartedAt  time.Time `json:"started_at"`
}

// RCAHistoryRun is one run of a history.
type RCAHistoryRun struct {
	RCAHistoryRunRef
	Revision    int64     `json:"revision"`
	CompletedAt time.Time `json:"completed_at"`
	Engine      string    `json:"engine"`
	Outcome     string    `json:"outcome"`
	Validity    string    `json:"validity"`
	Acceptance  string    `json:"acceptance"`
	// Summary says the outcome, the validity and the acceptance.
	Summary string `json:"summary"`
	// Previous is the newest earlier run that offered a comparable load, and
	// Comparison says what this one is compared with, or why with none.
	Previous   *RCAHistoryRunRef `json:"previous,omitempty"`
	Comparison string            `json:"comparison"`
	// EngineChanged says another version of the engine analyzed Previous, so
	// nothing is said to be new or resolved.
	EngineChanged bool `json:"engine_changed,omitempty"`
	// Found are the run's causes by rank, and Gone those of Previous it does not
	// have, which are resolved only where it could have found them.
	Found []RCAHistoryFinding `json:"found"`
	Gone  []RCAHistoryFinding `json:"gone"`
}

// RCAHistoryFinding is one cause of a run and what became of it.
type RCAHistoryFinding struct {
	CauseKey     string `json:"cause_key"`
	HypothesisID string `json:"hypothesis_id"`
	Rank         int    `json:"rank"`
	Signature    string `json:"signature"`
	Title        string `json:"title"`
	// Place is where the cause is: a service, a workload or a kind of device.
	Place      string `json:"place,omitempty"`
	Confidence string `json:"confidence"`
	Severity   string `json:"severity,omitempty"`
	// Accepted is set while the project accepts the cause.
	Accepted *ReportAcceptedCause `json:"accepted,omitempty"`
	// Status is new, recurring, resolved or unknown, and StatusText says why.
	Status     string `json:"status"`
	StatusText string `json:"status_text"`
}

// RCAHistoryCause is a cause through the runs of a history.
type RCAHistoryCause struct {
	CauseKey string `json:"cause_key"`
	Title    string `json:"title"`
	Place    string `json:"place,omitempty"`
	// Accepted is set while the project accepts the cause.
	Accepted *ReportAcceptedCause `json:"accepted,omitempty"`
	// Tests are the runs it was found in, the newest first.
	Tests []string `json:"tests"`
	// Text says in how many, and when it was first and last found.
	FirstFound time.Time `json:"first_found"`
	LastFound  time.Time `json:"last_found"`
	Text       string    `json:"text"`
}

// rcaHistoryEntry is a run as it is compared.
type rcaHistoryEntry struct {
	index    storage.RCAAnalysisIndex
	facts    rcaCauseFacts
	workload rcaIndexedWorkload
}

func rcaHistoryEntryOf(index storage.RCAAnalysisIndex) rcaHistoryEntry {
	out := rcaHistoryEntry{index: index, facts: rcaCauseFacts{engine: index.Engine, validity: index.Validity}}
	_ = json.Unmarshal(index.Measured, &out.facts.measured)
	_ = json.Unmarshal(index.Workload, &out.workload)
	for _, h := range index.Hypotheses {
		out.facts.causes = append(out.facts.causes, rcaCause{CauseKey: h.CauseKey, Locus: h.CauseLocus, ID: h.Hypothesis, Signature: h.Signature, Title: h.Title, Place: h.Place, Confidence: h.Confidence, Severity: h.Severity, Rank: h.Rank})
	}
	return out
}

func (c rcaCause) finding(status, text string) RCAHistoryFinding {
	return RCAHistoryFinding{CauseKey: c.CauseKey, HypothesisID: c.ID, Rank: c.Rank, Signature: c.Signature, Title: c.Title, Place: c.Place, Confidence: c.Confidence, Severity: c.Severity, Status: status, StatusText: text}
}

const rcaThePreviousRun = "the previous comparable run"

// rcaCompareRuns says what became of the causes of a run and of the comparable
// one before it, which is nil when there is none.
func rcaCompareRuns(current rcaCauseFacts, previous *rcaCauseFacts) (found, gone []RCAHistoryFinding) {
	found, gone = []RCAHistoryFinding{}, []RCAHistoryFinding{}
	for _, c := range current.causes {
		switch {
		case previous == nil:
			found = append(found, c.finding(rcaCauseUnknown, "There is no earlier comparable run to say whether it is new."))
		case previous.has(c.CauseKey):
			found = append(found, c.finding(rcaCauseRecurring, "It was also found in "+rcaThePreviousRun+"."))
		default:
			if why := previous.missed(c, current, rcaThePreviousRun); why != "" {
				found = append(found, c.finding(rcaCauseUnknown, "Whether it is new is not known: "+why+"."))
			} else {
				found = append(found, c.finding(rcaCauseNew, "It was looked for in "+rcaThePreviousRun+" and not found."))
			}
		}
	}
	if previous == nil {
		return found, gone
	}
	for _, c := range previous.causes {
		if current.has(c.CauseKey) {
			continue
		}
		if why := current.missed(c, *previous, "this run"); why != "" {
			gone = append(gone, c.finding(rcaCauseUnknown, "Whether it is resolved is not known: "+why+"."))
		} else {
			gone = append(gone, c.finding(rcaCauseResolved, "It was found in "+rcaThePreviousRun+", and looked for and not found in this one."))
		}
	}
	return found, gone
}

// newRCAHistory tells of the first limit of a scenario's runs, which are the
// newest first. cut says the scenario may have older ones than entries.
func newRCAHistory(entries []rcaHistoryEntry, limit int, cut bool, name func(string) string) RCAHistory {
	out := RCAHistory{Schema: rcaHistorySchema, Runs: []RCAHistoryRun{}, Causes: []RCAHistoryCause{}, Notes: []string{}}
	ref := func(e rcaHistoryEntry) *RCAHistoryRunRef {
		return &RCAHistoryRunRef{TestID: e.index.TestID, TestName: name(e.index.TestID), AnalysisID: e.index.AnalysisID, StartedAt: e.index.RunStartedAt}
	}
	causes := map[string]*RCAHistoryCause{}
	var order []string
	for i, e := range entries[:min(limit, len(entries))] {
		run := RCAHistoryRun{RCAHistoryRunRef: *ref(e), Revision: e.index.Revision, CompletedAt: e.index.CompletedAt, Engine: e.index.Engine, Outcome: e.index.Outcome, Validity: e.index.Validity, Acceptance: e.index.Acceptance,
			Summary: "The analysis could not be read."}
		if e.index.Outcome != "" {
			run.Summary = fmt.Sprintf("%s. %s. Acceptance criteria: %s.", rcaOutcomeTitle(e.index.Outcome), rcaValidityTitle(e.index.Validity), rcaLowerFirst(rcaHumanize(e.index.Acceptance)))
		}
		var previous *rcaCauseFacts
		run.Comparison = "No earlier analyzed run of the scenario."
		elsewhere := false
		for _, earlier := range entries[i+1:] {
			if earlier.index.Outcome == "" || !earlier.index.RunStartedAt.Before(e.index.RunStartedAt) {
				continue
			}
			qualification := rca.QualifyBaseline(e.workload.WorkloadKey, earlier.workload.WorkloadKey)
			if qualification.Status == rca.BaselineUnqualified {
				if !elsewhere {
					run.Comparison = "No earlier analyzed run offered a comparable load."
				}
				continue
			}
			if environmentsDiffer(e.workload.Environment, earlier.workload.Environment) {
				elsewhere = true
				run.Comparison = "No earlier analyzed run offered a comparable load in the environment " + e.workload.Environment + "."
				continue
			}
			previous, run.Previous = &earlier.facts, ref(earlier)
			run.Comparison = "Compared with " + firstNonEmpty(run.Previous.TestName, run.Previous.TestID) + "."
			if len(qualification.Reasons) > 0 {
				run.Comparison = strings.TrimSuffix(run.Comparison, ".") + ", though not all of the load is known to be the same: " + rcaCodesText(qualification.Reasons) + "."
			}
			if run.EngineChanged = earlier.facts.engine != e.facts.engine; run.EngineChanged {
				run.Comparison += " Another version of the engine analyzed that run, so nothing is said to be new or resolved."
			}
			break
		}
		run.Found, run.Gone = rcaCompareRuns(e.facts, previous)
		if previous == nil && cut {
			run.Comparison = "None of the earlier analyzed runs that were looked at offered a comparable load"
			if elsewhere {
				run.Comparison += " in the environment " + e.workload.Environment
			}
			run.Comparison += "; older ones were not looked at."
			for i := range run.Found {
				run.Found[i].StatusText = "Whether it is new is not known: no comparable run was found among the earlier ones looked at."
			}
		}
		out.Runs = append(out.Runs, run)
		for _, c := range e.facts.causes {
			cause := causes[c.CauseKey]
			if cause == nil {
				cause = &RCAHistoryCause{CauseKey: c.CauseKey, Title: c.Title, Place: c.Place, LastFound: e.index.RunStartedAt}
				causes[c.CauseKey], order = cause, append(order, c.CauseKey)
			}
			if !slices.Contains(cause.Tests, e.index.TestID) {
				cause.Tests = append(cause.Tests, e.index.TestID)
			}
			cause.FirstFound = e.index.RunStartedAt
		}
	}
	out.Truncated = cut || len(entries) > limit
	for _, key := range order {
		cause := causes[key]
		cause.Text = fmt.Sprintf("Found in %d of %s", len(cause.Tests), reportCountNoun(int64(len(out.Runs)), "analyzed run", "analyzed runs"))
		out.Causes = append(out.Causes, *cause)
	}
	slices.SortStableFunc(out.Causes, func(a, b RCAHistoryCause) int { return len(b.Tests) - len(a.Tests) })
	return out
}

// backfillRCAHistory adds the analyses from before the index to it, some at a
// time, and reports whether there may be more.
func (s *Server) backfillRCAHistory(store storage.RCAHistoryStore, project, scenario string) (more bool, err error) {
	pending, err := store.UnindexedRCAAnalyses(project, scenario, maxRCABackfill)
	if err != nil {
		return false, err
	}
	for _, analysis := range pending {
		index := rcaIndexOf(rcaAnalysisPayloadOf(analysis))
		if index == nil {
			// Its row keeps an unreadable analysis from being read again.
			index = &storage.RCAAnalysisIndex{}
		}
		err := s.runner.trackDurableWrite(func() error { return store.IndexRCAAnalysis(analysis.ID, index) })
		if err != nil && !errors.Is(err, sql.ErrNoRows) { // Deleted since it was listed.
			return false, err
		}
	}
	return len(pending) == maxRCABackfill, nil
}

// handleGetRCAHistory tells what the root-cause analyses of a scenario's runs
// found. run ends it at that run, as it was known then.
func (s *Server) handleGetRCAHistory(w http.ResponseWriter, r *http.Request) {
	project, scenarioID := normalizeProjectID(r.PathValue("id")), r.PathValue("scenario_id")
	store, ok := s.store.(storage.RCAHistoryStore)
	if !ok || s.runner == nil {
		writeError(w, http.StatusServiceUnavailable, "root-cause analysis storage unavailable")
		return
	}
	scenario, ok := s.runner.GetScenario(scenarioID)
	if !ok || scenario == nil || normalizeProjectID(scenario.ProjectID) != project {
		writeError(w, http.StatusNotFound, "scenario not found")
		return
	}
	limit := queryInt(r, "limit", rcaHistoryRuns)
	if limit < 1 || limit > maxRCAHistoryRuns {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid limit: want 1 to %d", maxRCAHistoryRuns))
		return
	}
	until := time.Now()
	if run := strings.TrimSpace(r.URL.Query().Get("run")); run != "" {
		test, ok := s.archiveDomainService().GetTestSummary(run)
		if !ok || test == nil || normalizeProjectID(test.ProjectID) != project || test.ScenarioID != scenario.ID {
			writeError(w, http.StatusNotFound, "run not found in the scenario")
			return
		}
		if until = test.CreatedAt; test.StartedAt != nil && !test.StartedAt.IsZero() {
			until = *test.StartedAt
		}
	}
	fail := func(err error) {
		slog.Error("root-cause history", "scenario_id", scenario.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "the root-cause history could not be read")
	}
	more, err := s.backfillRCAHistory(store, project, scenario.ID)
	if err != nil {
		fail(err)
		return
	}
	indexes, err := store.RCAScenarioHistory(project, scenario.ID, until, limit+rcaHistoryLookback)
	if err != nil {
		fail(err)
		return
	}
	entries := make([]rcaHistoryEntry, 0, len(indexes))
	for _, index := range indexes {
		entries = append(entries, rcaHistoryEntryOf(index))
	}
	names := map[string]string{}
	name := func(id string) string {
		if _, known := names[id]; !known {
			names[id] = ""
			if test, ok := s.archiveDomainService().GetTestSummary(id); ok && test != nil {
				names[id] = test.Name
			}
		}
		return names[id]
	}
	out := newRCAHistory(entries, limit, more || len(indexes) == limit+rcaHistoryLookback, name)
	out.ProjectID, out.ScenarioID = project, scenario.ID
	out.LastGoodText = "No earlier analyzed run was valid and met its acceptance criteria."
	if len(entries) > 0 {
		good, older, err := lastGoodRCARun(store, project, scenario.ID, entries)
		if err != nil {
			fail(err)
			return
		}
		if environment := entries[0].workload.Environment; environment != "" {
			out.LastGoodText = "No earlier analyzed run in the environment " + environment + " was valid and met its acceptance criteria."
			if older {
				out.LastGoodText = "No earlier analyzed run in the environment " + environment + " that was valid and met its acceptance criteria was found among those looked at. Older runs, if there are any, were not looked at."
			}
		}
		if good != nil {
			out.LastGood = &RCAHistoryRunRef{TestID: good.TestID, TestName: name(good.TestID), AnalysisID: good.AnalysisID, StartedAt: good.RunStartedAt}
			out.LastGoodText = "The last valid run that met its acceptance criteria."
		}
	}
	out.markAccepted(s.rcaAcceptedCauses(project, time.Now()))
	if more {
		out.Notes = append(out.Notes, "Older analyses are still being added to the history; open it again for the rest.")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// lastGoodRCARun is the newest run before the first of entries that was valid and
// met its acceptance criteria, but for those that say they were against another
// environment. Beyond the entries, the newest first, it looks past as many of
// them as a history looks back, and one more; older says that it stopped there, so
// that there may be older ones.
func lastGoodRCARun(store storage.RCAHistoryStore, project, scenario string, entries []rcaHistoryEntry) (good *storage.RCAAnalysisIndex, older bool, err error) {
	of := entries[0]
	before, beforeTest := of.index.RunStartedAt, ""
	for _, e := range entries[1:] {
		if !e.index.RunStartedAt.Before(of.index.RunStartedAt) {
			continue
		}
		if e.index.Acceptance == rca.AcceptancePassed && e.index.Validity == rca.ValidityValid && !environmentsDiffer(of.workload.Environment, e.workload.Environment) {
			return &e.index, false, nil
		}
		before, beforeTest = e.index.RunStartedAt, e.index.TestID
	}
	for looked := 0; ; looked++ {
		good, err := store.LastGoodRCARun(project, scenario, before, beforeTest, rca.AcceptancePassed, rca.ValidityValid)
		if err != nil || good == nil {
			return nil, false, err
		}
		if !environmentsDiffer(of.workload.Environment, rcaHistoryEntryOf(*good).workload.Environment) {
			return good, false, nil
		}
		if looked == rcaHistoryLookback {
			return nil, true, nil
		}
		before, beforeTest = good.RunStartedAt, good.TestID
	}
}

func (h *RCAHistory) markAccepted(accepted map[string]*ReportAcceptedCause) {
	for i := range h.Causes {
		h.Causes[i].Accepted = accepted[h.Causes[i].CauseKey]
	}
	for _, run := range h.Runs {
		for _, findings := range [][]RCAHistoryFinding{run.Found, run.Gone} {
			for i := range findings {
				findings[i].Accepted = accepted[findings[i].CauseKey]
			}
		}
	}
}

// RCARevisionDiff is what differs between two analyses of one run.
type RCARevisionDiff struct {
	Schema string `json:"schema"`
	TestID string `json:"test_id"`
	// Analysis is compared with Against, which is absent when the run has no
	// earlier completed analysis.
	Analysis RCADiffRevision  `json:"analysis"`
	Against  *RCADiffRevision `json:"against,omitempty"`
	// Revisions are the run's other completed analyses, the newest first, any of
	// which Analysis can be compared with.
	Revisions []RCARevisionRef `json:"revisions"`
	// Summary says how many hypotheses changed.
	Summary    string              `json:"summary"`
	Hypotheses []RCADiffHypothesis `json:"hypotheses"`
	// Inputs say which of what the analysis read differs.
	Inputs []RCADiffInput `json:"inputs"`
	Notes  []string       `json:"notes"`
}

// RCARevisionRef names an analysis of a run.
type RCARevisionRef struct {
	AnalysisID  string     `json:"analysis_id"`
	Revision    int64      `json:"revision"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// RCADiffRevision is one side of a RCARevisionDiff.
type RCADiffRevision struct {
	AnalysisID  string     `json:"analysis_id"`
	Revision    int64      `json:"revision"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Engine      string     `json:"engine"`
	Outcome     string     `json:"outcome"`
}

// What a RCADiffHypothesis says of a hypothesis.
const (
	rcaDiffAdded   = "added"
	rcaDiffRemoved = "removed"
	rcaDiffChanged = "changed"
)

// RCADiffHypothesis is a hypothesis that only one analysis has, or whose rank or
// confidence differs.
type RCADiffHypothesis struct {
	CauseKey string `json:"cause_key"`
	Title    string `json:"title"`
	Place    string `json:"place,omitempty"`
	// Change is added, removed or changed.
	Change           string `json:"change"`
	RankBefore       int    `json:"rank_before,omitempty"`
	RankAfter        int    `json:"rank_after,omitempty"`
	ConfidenceBefore string `json:"confidence_before,omitempty"`
	ConfidenceAfter  string `json:"confidence_after,omitempty"`
	Text             string `json:"text"`
}

// RCADiffInput is an input that differs: evidence, mapping, baseline, policy,
// providers or engine.
type RCADiffInput struct {
	Input string `json:"input"`
	Text  string `json:"text"`
}

// newRCARevisionDiff compares two analyses of a run.
func newRCARevisionDiff(before, after rcaAnalysisPayload) RCARevisionDiff {
	out := RCARevisionDiff{Schema: rcaDiffSchema, Hypotheses: []RCADiffHypothesis{}, Inputs: rcaDiffInputs(before.Inputs, after.Inputs), Notes: []string{}}
	was, now := rcaCauseFactsOf(before), rcaCauseFactsOf(after)
	// The one asked about may be the older of the two, so each is told by its revision.
	named := func(p rcaAnalysisPayload, fallback string) string {
		if p.Assessment == nil || p.Assessment.Revision == 0 {
			return fallback
		}
		return fmt.Sprintf("revision %d", p.Assessment.Revision)
	}
	earlier, later := named(before, "the earlier analysis"), named(after, "the later analysis")
	// The same cause has the same key, and may be there twice; the best ranked
	// of each go together. What is left is told by its own ID.
	taken := make([]bool, len(was.causes))
	pair := make([]int, len(now.causes))
	for i := range pair {
		pair[i] = -1
	}
	for _, same := range []func(a, b rcaCause) bool{
		func(a, b rcaCause) bool { return a.CauseKey == b.CauseKey && a.ID == b.ID },
		func(a, b rcaCause) bool { return a.CauseKey == b.CauseKey },
		func(a, b rcaCause) bool { return a.ID != "" && a.ID == b.ID },
	} {
		for i, c := range now.causes {
			for j, old := range was.causes {
				if pair[i] < 0 && !taken[j] && same(old, c) {
					pair[i], taken[j] = j, true
				}
			}
		}
	}
	// What was cut to fit the size may have been found.
	cut := func(p rcaAnalysisPayload) bool { return p.Assessment != nil && p.Assessment.HypothesesLeftOut() }
	added, removed, changed, unknown := 0, 0, 0, 0
	for i, c := range now.causes {
		item := RCADiffHypothesis{CauseKey: c.CauseKey, Title: c.Title, Place: c.Place, RankAfter: c.Rank, ConfidenceAfter: c.Confidence}
		if pair[i] < 0 {
			item.Change, item.Text = rcaDiffAdded, fmt.Sprintf("Added at #%d with %s confidence", c.Rank, c.Confidence)
			if cut(before) {
				unknown++
				item.Text = fmt.Sprintf("Listed at #%d with %s confidence; %s does not list all it found, so it may not be new", c.Rank, c.Confidence, earlier)
			} else {
				added++
			}
			out.Hypotheses = append(out.Hypotheses, item)
			continue
		}
		old := was.causes[pair[i]]
		var said []string
		if old.Rank != c.Rank {
			said = append(said, fmt.Sprintf("ranked #%d, was #%d", c.Rank, old.Rank))
		}
		if old.Confidence != c.Confidence {
			said = append(said, fmt.Sprintf("%s confidence, was %s", c.Confidence, old.Confidence))
		}
		if len(said) == 0 {
			continue
		}
		changed++
		item.Change, item.RankBefore, item.ConfidenceBefore = rcaDiffChanged, old.Rank, old.Confidence
		text := strings.Join(said, "; ")
		item.Text = strings.ToUpper(text[:1]) + text[1:]
		out.Hypotheses = append(out.Hypotheses, item)
	}
	for j, old := range was.causes {
		if !taken[j] {
			text := fmt.Sprintf("Removed; it was #%d with %s confidence", old.Rank, old.Confidence)
			if cut(after) {
				unknown++
				text = fmt.Sprintf("Not listed; it was #%d with %s confidence, and %s does not list all it found, so it may still be there", old.Rank, old.Confidence, later)
			} else {
				removed++
			}
			out.Hypotheses = append(out.Hypotheses, RCADiffHypothesis{CauseKey: old.CauseKey, Title: old.Title, Place: old.Place, Change: rcaDiffRemoved, RankBefore: old.Rank, ConfidenceBefore: old.Confidence, Text: text})
		}
	}
	out.Summary = fmt.Sprintf("%s added, %d removed, %d changed in rank or confidence.", reportCountNoun(int64(added), "hypothesis", "hypotheses"), removed, changed)
	if unknown > 0 {
		out.Summary += fmt.Sprintf(" Whether %s came or went is not known: not all that was found is listed.", reportCountNoun(int64(unknown), "other", "others"))
	}
	if added+removed+changed+unknown == 0 {
		out.Summary = "The hypotheses, their ranks and their confidence are the same."
	}
	if was.engine != now.engine {
		out.Notes = append(out.Notes, "Different versions of the engine made these analyses, so a difference may be the engine's and not the evidence's.")
	}
	return out
}

func rcaDiffInputs(before, after rca.InputDigests) []RCADiffInput {
	out := []RCADiffInput{}
	add := func(input, text string, differs bool) {
		if differs {
			out = append(out, RCADiffInput{Input: input, Text: text})
		}
	}
	add("evidence", "The run's archive was read at another state.", before.Archive != after.Archive)
	add("evidence", fmt.Sprintf("Evidence revision %d was read, not %d.", after.EvidenceRevision, before.EvidenceRevision), before.EvidenceRevision != after.EvidenceRevision)
	add("providers", "What the monitoring providers answered differs.", before.Enrichment != after.Enrichment)
	add("mapping", "The decisions on dependency mappings differ.", before.Mapping != after.Mapping)
	add("mapping", "The decisions on what metrics measure differ.", before.MetricKinds != after.MetricKinds)
	add("baseline", "The baseline differs.", before.Baseline != after.Baseline || before.BaselineSelection != after.BaselineSelection || before.BaselineSet != after.BaselineSet)
	add("policy", "The baseline policy differs.", before.Policy != after.Policy)
	add("browser", "The page metrics were read another way.", before.BrowserSelection != after.BrowserSelection || before.BrowserSymptoms != after.BrowserSymptoms)
	add("engine", "Another version of the engine or its signatures judged the evidence.", before.Engine != after.Engine || before.SignatureSet != after.SignatureSet)
	return out
}

// handleGetRCARevisionDiff says what differs between an analysis and an earlier
// one of the same run: the one against names, else the one completed before it.
func (s *Server) handleGetRCARevisionDiff(w http.ResponseWriter, r *http.Request) {
	analysis, ok := s.rcaAnalysisForRequest(w, r)
	if !ok {
		return
	}
	store, ok := s.rcaStore(w)
	if !ok {
		return
	}
	after := rcaAnalysisPayloadOf(analysis)
	if analysis.State != storage.RCAStateCompleted || after.Assessment == nil {
		writeError(w, http.StatusConflict, "root-cause analysis has not completed")
		return
	}
	var against, earlier *storage.RCAAnalysis
	revisions := []RCARevisionRef{}
	if history, ok := s.store.(interface {
		CompletedRCARevisions(project, test string) ([]*storage.RCAAnalysis, error)
	}); ok {
		completed, err := history.CompletedRCARevisions(analysis.ProjectID, analysis.TestID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "the run's analyses could not be read")
			return
		}
		for _, other := range completed {
			if other.ID != analysis.ID {
				revisions = append(revisions, RCARevisionRef{AnalysisID: other.ID, Revision: other.Revision, CompletedAt: other.CompletedAt})
			}
			if other.Revision < analysis.Revision && (earlier == nil || other.Revision > earlier.Revision) {
				earlier = other
			}
		}
		slices.SortFunc(revisions, func(a, b RCARevisionRef) int { return cmp.Compare(b.Revision, a.Revision) })
	}
	if id := strings.TrimSpace(r.URL.Query().Get("against")); id != "" {
		other, err := store.GetRCAAnalysis(analysis.ProjectID, analysis.TestID, id)
		if err != nil {
			writeError(w, http.StatusNotFound, "the analysis to compare with was not found for this run")
			return
		}
		against = other
	} else if earlier != nil {
		other, err := store.GetRCAAnalysis(analysis.ProjectID, analysis.TestID, earlier.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "the run's analyses could not be read")
			return
		}
		against = other
	}
	side := func(a *storage.RCAAnalysis, payload rcaAnalysisPayload) RCADiffRevision {
		return RCADiffRevision{AnalysisID: a.ID, Revision: a.Revision, CompletedAt: a.CompletedAt, Engine: payload.Inputs.Engine, Outcome: payload.Assessment.Outcome}
	}
	out := RCARevisionDiff{Schema: rcaDiffSchema, Summary: "This is the run's first completed analysis.", Hypotheses: []RCADiffHypothesis{}, Inputs: []RCADiffInput{}, Notes: []string{}}
	if against != nil {
		before := rcaAnalysisPayloadOf(against)
		if against.State != storage.RCAStateCompleted || before.Assessment == nil {
			writeError(w, http.StatusConflict, "the root-cause analysis to compare with has not completed")
			return
		}
		out = newRCARevisionDiff(before, after)
		compared := side(against, before)
		out.Against = &compared
	}
	out.Revisions = revisions
	out.TestID, out.Analysis = analysis.TestID, side(analysis, after)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// agentRCAFindingID names a hypothesis by its cause, which is the same in every
// run, or by its title where it has no key.
func agentRCAFindingID(causeKey, title string) string {
	return agentFindingID(agentKindRCAHypothesis, firstNonEmpty(causeKey, title))
}

// agentUncomparedCauses are the IDs of the hypotheses and observations only one of
// two runs has, where the other could not have found or did not list them: they are
// neither new nor resolved.
func agentUncomparedCauses(current, baseline *ReportRootCause) map[string]bool {
	out := map[string]bool{}
	observed := func(of, in *ReportRootCause) {
		if of == nil {
			return
		}
		for _, o := range of.Observations {
			if !in.hasEvery(o.Category) {
				out[agentObservationID(o)] = true
			}
		}
	}
	observed(current, baseline)
	observed(baseline, current)
	if current == nil || baseline == nil || current.Source != reportRootCauseV2 && baseline.Source != reportRootCauseV2 {
		return out
	}
	mark := func(of, in *ReportRootCause) {
		for _, h := range of.Hypotheses {
			cause, known := of.facts.of(h.ID)
			// A summary of the first version has no causes to compare with.
			if of.Source != in.Source || known && !in.facts.has(h.CauseKey) && in.facts.missed(cause, of.facts, "") != "" {
				out[agentRCAFindingID(h.CauseKey, agentSafeText(h.Title, agentTitleMaxRunes))] = true
			}
		}
	}
	mark(current, baseline)
	mark(baseline, current)
	return out
}
