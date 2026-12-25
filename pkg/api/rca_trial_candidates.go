package api

import (
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	rcaTrialCandidatesSchema = "apexload.rca_trial_candidates.v1"
	// maxRCATrialCandidateVerdicts bounds the verdicts one export is made of.
	maxRCATrialCandidateVerdicts = 1000
)

// What a candidate still needs to be a trial.
const (
	rcaNeedActualCause    = "actual_cause"
	rcaNeedSecondReviewer = "second_reviewer"
	rcaNeedEvidence       = "independent_evidence"
	rcaNeedFaultWindow    = "fault_window"
	rcaNeedArchive        = "retained_archive"
	rcaNeedIdentifiers    = "identifiers_removed"
)

var rcaTrialNeedTexts = map[string]string{
	rcaNeedActualCause:    "The actual cause: the verdicts only say what it was not.",
	rcaNeedSecondReviewer: "A second person who judged it on their own.",
	rcaNeedEvidence:       "Evidence of the cause that is not from the analysis: a verdict given after reading it is none.",
	rcaNeedFaultWindow:    "When the fault began and ended.",
	rcaNeedArchive:        "The run's archive: it is no longer kept, so the analysis cannot be replayed.",
	rcaNeedIdentifiers:    "The names of customers, their systems and their people removed, from this and from the archive.",
}

// RCATrialNeed is something a candidate lacks.
type RCATrialNeed struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// RCATrialReview is one analyst's verdict behind a candidate.
type RCATrialReview struct {
	Reviewer   string     `json:"reviewer"`
	Kind       string     `json:"kind,omitempty"`
	ReviewedAt time.Time  `json:"reviewed_at"`
	FaultStart *time.Time `json:"fault_start,omitempty"`
	FaultEnd   *time.Time `json:"fault_end,omitempty"`
	Note       string     `json:"note,omitempty"`
}

// RCATrialCandidate is what analysts say a run's cause was or was not. It is not
// an evaluation trial: that needs a class, a seed and an assessment, which are
// chosen when somebody curates it.
type RCATrialCandidate struct {
	AnalysisID string `json:"analysis_id"`
	Revision   int64  `json:"revision"`
	RunID      string `json:"run_id"`
	Engine     string `json:"engine,omitempty"`
	// EvidenceDigest is that of the archive evidence the analysis read.
	EvidenceDigest string `json:"evidence_digest,omitempty"`
	// Verdict is confirmed, rejected or actual_cause.
	Verdict string `json:"verdict"`
	// HypothesisID to TargetEntity are what the verdict is on; absent, it is on the
	// analysis as a whole.
	HypothesisID string `json:"hypothesis_id,omitempty"`
	CauseKey     string `json:"cause_key,omitempty"`
	Signature    string `json:"signature,omitempty"`
	Title        string `json:"title,omitempty"`
	Place        string `json:"place,omitempty"`
	// TargetEntity is where the hypothesis puts the cause, as the graph names it.
	TargetEntity string `json:"target_entity,omitempty"`
	// ActualSignature and ActualCause are what the reviewers say it was: the
	// hypothesis's own when they confirm it.
	ActualSignature string     `json:"actual_signature,omitempty"`
	ActualCause     string     `json:"actual_cause,omitempty"`
	FaultStart      *time.Time `json:"fault_start,omitempty"`
	FaultEnd        *time.Time `json:"fault_end,omitempty"`
	// Reviewers are the people behind Reviews.
	Reviewers []string         `json:"reviewers"`
	Reviews   []RCATrialReview `json:"reviews"`
	// Evidence is left to be filled in: what shows the cause without the analysis.
	Evidence []string `json:"evidence"`
	// Status is candidate, or disputed when another analyst says otherwise.
	Status string `json:"status"`
	// Needs are what it lacks to be a trial.
	Needs []RCATrialNeed `json:"needs"`
}

// RCATrialCandidateList are a project's trial candidates.
type RCATrialCandidateList struct {
	Schema      string              `json:"schema"`
	ProjectID   string              `json:"project_id"`
	GeneratedAt time.Time           `json:"generated_at"`
	Candidates  []RCATrialCandidate `json:"candidates"`
	// Truncated says that there are more verdicts than were read, the newest first.
	Truncated bool     `json:"truncated,omitempty"`
	Notes     []string `json:"notes"`
}

var rcaTrialCandidateNotes = []string{
	"These are not evaluation trials. Each needs what it lists before it can be one, and a promoted one has the origin field.",
	"The verdicts are of the analyses somebody chose to judge, most after reading them, so no share of them is an accuracy.",
	"Names of customers' systems, devices and people may be in here. Keep the file out of the repository.",
}

// rcaVerdictByPerson reports whether a verdict is somebody's review: an automation's
// is nobody's, and who an imported one is from is only what a file says.
func rcaVerdictByPerson(v storage.RCAVerdict) bool {
	return v.AuthorKind != "service_account" && v.AuthorKind != rcaImportedAuthor
}

// rcaVerdictsDisagree reports whether two people's verdicts on one analysis cannot
// both be right. A cause in somebody's own words may be the confirmed one, which only
// a reader can tell. One given by its signature is as good as confirmed where a person
// confirmed that signature, and several confirmed causes stand together.
func rcaVerdictsDisagree(a, b storage.RCAVerdict, confirmed map[[2]string]bool) bool {
	if a.AnalysisID != b.AnalysisID || a.CreatedBy == b.CreatedBy {
		return false
	}
	if b.Verdict == storage.RCAVerdictConfirmed {
		a, b = b, a
	}
	if a.Verdict == storage.RCAVerdictConfirmed {
		if b.Verdict == storage.RCAVerdictActualCause && b.Hypothesis != a.Hypothesis {
			return b.ActualSignature != "" && b.ActualSignature != a.Signature && !confirmed[[2]string{b.AnalysisID, b.ActualSignature}]
		}
		return b.Verdict != storage.RCAVerdictConfirmed && (b.Hypothesis == "" || b.Hypothesis == a.Hypothesis)
	}
	return a.Hypothesis == b.Hypothesis && a.ActualSignature != "" && b.ActualSignature != "" && a.ActualSignature != b.ActualSignature
}

// newRCATrialCandidates gathers the standing verdicts, the newest first, by the
// analysis, the hypothesis and the cause they name.
func newRCATrialCandidates(verdicts []storage.RCAProjectVerdict) []RCATrialCandidate {
	type group struct {
		candidate RCATrialCandidate
		people    map[string]bool
		archived  bool
	}
	// The signatures people confirmed, by the analysis.
	confirmed := map[[2]string]bool{}
	for _, v := range verdicts {
		if v.Verdict == storage.RCAVerdictConfirmed && rcaVerdictByPerson(v.RCAVerdict) {
			confirmed[[2]string{v.AnalysisID, v.Signature}] = true
		}
	}
	var groups []*group
	at := map[string]*group{}
	for _, v := range verdicts {
		key := strings.Join([]string{v.AnalysisID, v.Hypothesis, v.Verdict, v.ActualSignature, strings.ToLower(v.ActualCause)}, "\x00")
		g := at[key]
		if g == nil {
			c := RCATrialCandidate{AnalysisID: v.AnalysisID, Revision: v.Revision, RunID: v.TestID, Engine: v.Engine, EvidenceDigest: v.EvidenceDigest, Verdict: v.Verdict,
				HypothesisID: v.Hypothesis, CauseKey: v.CauseKey, Signature: v.Signature, Place: v.Place, TargetEntity: v.CauseLocus, ActualSignature: v.ActualSignature, ActualCause: v.ActualCause,
				Reviewers: []string{}, Evidence: []string{}, Needs: []RCATrialNeed{}, Status: "candidate"}
			if v.Signature != "" {
				c.Title = rcaSignatureTitle(v.Signature)
			}
			if v.Verdict == storage.RCAVerdictConfirmed {
				c.ActualSignature = v.Signature
			}
			g = &group{candidate: c, people: map[string]bool{}, archived: v.HasArchive}
			at[key], groups = g, append(groups, g)
		}
		c := &g.candidate
		name := rcaVerdictView(v.RCAVerdict, v.Revision).Author
		c.Reviews = append(c.Reviews, RCATrialReview{Reviewer: name, Kind: v.AuthorKind, ReviewedAt: v.CreatedAt, FaultStart: v.FaultStart, FaultEnd: v.FaultEnd, Note: v.Note})
		if rcaVerdictByPerson(v.RCAVerdict) {
			if !g.people[v.CreatedBy] {
				g.people[v.CreatedBy] = true
				c.Reviewers = append(c.Reviewers, name)
			}
			// The newest that says when, and rather one that says until when.
			if v.FaultStart != nil && (c.FaultStart == nil || c.FaultEnd == nil && v.FaultEnd != nil) {
				c.FaultStart, c.FaultEnd = v.FaultStart, v.FaultEnd
			}
		}
		if slices.ContainsFunc(verdicts, func(other storage.RCAProjectVerdict) bool {
			return rcaVerdictsDisagree(v.RCAVerdict, other.RCAVerdict, confirmed)
		}) {
			c.Status = "disputed"
		}
	}
	out := []RCATrialCandidate{}
	for _, g := range groups {
		c := g.candidate
		for _, need := range []struct {
			code    string
			missing bool
		}{
			{rcaNeedActualCause, c.ActualSignature == "" && c.ActualCause == ""},
			{rcaNeedSecondReviewer, len(g.people) < 2},
			{rcaNeedEvidence, true},
			{rcaNeedFaultWindow, c.FaultStart == nil || c.FaultEnd == nil},
			{rcaNeedArchive, !g.archived},
			{rcaNeedIdentifiers, true},
		} {
			if need.missing {
				c.Needs = append(c.Needs, RCATrialNeed{Code: need.code, Text: rcaTrialNeedTexts[need.code]})
			}
		}
		out = append(out, c)
	}
	return out
}

// handleListRCATrialCandidates lists what the project's analysts say its runs'
// causes were, for somebody to curate evaluation trials from. It stores nothing.
func (s *Server) handleListRCATrialCandidates(w http.ResponseWriter, r *http.Request) {
	store, ok := s.rcaVerdictStore(w)
	if !ok {
		return
	}
	project := normalizeProjectID(r.PathValue("id"))
	verdicts, err := store.CurrentRCAVerdicts(project, maxRCATrialCandidateVerdicts+1)
	if err != nil {
		slog.Error("root-cause trial candidates", "project", project, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to read the verdicts")
		return
	}
	out := RCATrialCandidateList{Schema: rcaTrialCandidatesSchema, ProjectID: project, GeneratedAt: time.Now().UTC(), Notes: rcaTrialCandidateNotes}
	if len(verdicts) > maxRCATrialCandidateVerdicts {
		verdicts, out.Truncated = verdicts[:maxRCATrialCandidateVerdicts], true
	}
	out.Candidates = newRCATrialCandidates(verdicts)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
