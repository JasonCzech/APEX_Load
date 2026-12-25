package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxRCAVerdictBodyBytes = 16 << 10
	maxRCAVerdictNoteBytes = 4 << 10
	maxRCAVerdictTextBytes = 512
)

// rcaVerdictRequest is what an analyst says of a hypothesis, or of the analysis
// as a whole without one.
type rcaVerdictRequest struct {
	HypothesisID string `json:"hypothesis_id,omitempty"`
	// Verdict is confirmed, rejected or actual_cause. Rejected without a
	// hypothesis says that none was right.
	Verdict string `json:"verdict"`
	// ActualSignature and ActualCause name what it was instead: a signature the
	// engine knows, or the cause in words.
	ActualSignature string `json:"actual_signature,omitempty"`
	ActualCause     string `json:"actual_cause,omitempty"`
	// FaultStart and FaultEnd are when the actual fault was there.
	FaultStart *time.Time `json:"fault_start,omitempty"`
	FaultEnd   *time.Time `json:"fault_end,omitempty"`
	Note       string     `json:"note,omitempty"`
}

// RCAVerdict is what an analyst said of a hypothesis, or of an analysis as a
// whole. It is stored apart from the analysis, whose confidence it never changes.
type RCAVerdict struct {
	ID         string `json:"id"`
	AnalysisID string `json:"analysis_id"`
	Revision   int64  `json:"revision"`
	// HypothesisID to Place are what was judged; they are absent for the analysis
	// as a whole.
	HypothesisID string `json:"hypothesis_id,omitempty"`
	CauseKey     string `json:"cause_key,omitempty"`
	Signature    string `json:"signature,omitempty"`
	Title        string `json:"title,omitempty"`
	Place        string `json:"place,omitempty"`
	// Verdict is confirmed, rejected or actual_cause.
	Verdict         string     `json:"verdict"`
	ActualSignature string     `json:"actual_signature,omitempty"`
	ActualCause     string     `json:"actual_cause,omitempty"`
	FaultStart      *time.Time `json:"fault_start,omitempty"`
	FaultEnd        *time.Time `json:"fault_end,omitempty"`
	Note            string     `json:"note,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	Author          string     `json:"author"`
	// AuthorKind is user, service_account, dev_mode or anonymous, or imported for
	// one who came with the run's dataset.
	AuthorKind string `json:"author_kind,omitempty"`
	// SupersededAt is when the author's next verdict took this one's place.
	SupersededAt *time.Time `json:"superseded_at,omitempty"`
	// Text says the verdict.
	Text string `json:"text"`
}

// RCAVerdictList are an analysis's verdicts, the oldest first, those superseded
// included.
type RCAVerdictList struct {
	Verdicts []RCAVerdict `json:"verdicts"`
}

// rcaCauseText names a cause and where it is.
func rcaCauseText(title, place string) string {
	if place == "" {
		return title
	}
	return title + " · " + place
}

// rcaActualCauseText names what the cause was instead.
func rcaActualCauseText(signature, text string) string {
	if signature == "" {
		return text
	}
	title := rcaSignatureTitle(signature)
	if text != "" {
		title += ": " + text
	}
	return title
}

func rcaVerdictView(v storage.RCAVerdict, revision int64) RCAVerdict {
	author := firstNonEmpty(v.AuthorName, strings.TrimPrefix(v.CreatedBy, rcaImportedAuthor+":"))
	if v.AuthorKind == rcaImportedAuthor {
		author += " (imported)"
	}
	out := RCAVerdict{ID: v.ID, AnalysisID: v.AnalysisID, Revision: revision, HypothesisID: v.Hypothesis, CauseKey: v.CauseKey, Signature: v.Signature, Place: v.Place,
		Verdict: v.Verdict, ActualSignature: v.ActualSignature, ActualCause: v.ActualCause, FaultStart: v.FaultStart, FaultEnd: v.FaultEnd, Note: v.Note,
		CreatedAt: v.CreatedAt, Author: author, AuthorKind: v.AuthorKind, SupersededAt: v.SupersededAt}
	if v.Signature != "" {
		out.Title = rcaSignatureTitle(v.Signature)
	}
	cause := firstNonEmpty(rcaCauseText(out.Title, out.Place), "a hypothesis")
	switch {
	case v.Verdict == storage.RCAVerdictConfirmed:
		out.Text = "Confirmed: " + cause
	case v.Verdict == storage.RCAVerdictActualCause:
		out.Text = "The actual cause was " + rcaActualCauseText(v.ActualSignature, v.ActualCause)
		if v.Hypothesis != "" {
			out.Text += ", not " + cause
		}
	case v.Hypothesis == "":
		out.Text = "No hypothesis was right"
	default:
		out.Text = "Rejected: " + cause
	}
	return out
}

// rcaVerdictStore is the store of verdicts and accepted causes, or an answer that
// there is none.
func (s *Server) rcaVerdictStore(w http.ResponseWriter) (storage.RCAVerdictStore, bool) {
	store, ok := s.store.(storage.RCAVerdictStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "root-cause verdicts unavailable")
	}
	return store, ok
}

// rcaNoteText reports whether a text of several lines can be kept as it is.
func rcaNoteText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) < 0
}

// refusal says why a verdict on an analysis that found causes cannot be stored,
// or "".
func (v *rcaVerdictRequest) refusal(causes []rcaCause, started, ended *time.Time) string {
	v.HypothesisID, v.ActualSignature = strings.TrimSpace(v.HypothesisID), strings.TrimSpace(v.ActualSignature)
	v.ActualCause, v.Note = strings.TrimSpace(v.ActualCause), strings.TrimSpace(v.Note)
	actual := v.ActualSignature != "" || v.ActualCause != ""
	switch {
	case v.Verdict != storage.RCAVerdictConfirmed && v.Verdict != storage.RCAVerdictRejected && v.Verdict != storage.RCAVerdictActualCause:
		return "verdict must be confirmed, rejected or actual_cause"
	case v.HypothesisID != "" && rcaCauseByID(causes, v.HypothesisID) == nil:
		return "hypothesis_id is not a hypothesis of this analysis"
	case v.Verdict == storage.RCAVerdictConfirmed && v.HypothesisID == "":
		return "confirming needs a hypothesis_id"
	case v.Verdict == storage.RCAVerdictRejected && v.HypothesisID == "" && len(causes) == 0:
		return "the analysis has no hypothesis to reject; name the actual cause instead"
	case v.Verdict == storage.RCAVerdictActualCause && !actual:
		return "actual_cause needs an actual_signature, or the cause in words"
	case v.Verdict != storage.RCAVerdictActualCause && actual:
		return "an actual cause goes with the verdict actual_cause"
	case v.ActualSignature != "" && signatures.Title(v.ActualSignature) == "":
		return "actual_signature is not a signature the engine knows"
	case v.ActualCause != "" && !plainText(v.ActualCause, maxRCAVerdictTextBytes):
		return fmt.Sprintf("actual_cause must be plain text of at most %d bytes", maxRCAVerdictTextBytes)
	case !rcaNoteText(v.Note, maxRCAVerdictNoteBytes):
		return fmt.Sprintf("note must be text of at most %d bytes", maxRCAVerdictNoteBytes)
	case v.FaultEnd != nil && v.FaultStart == nil:
		return "fault_end needs a fault_start"
	case v.FaultEnd != nil && !v.FaultEnd.After(*v.FaultStart):
		return "fault_end must be after fault_start"
	case v.FaultStart != nil && ended != nil && !ended.IsZero() && v.FaultStart.After(*ended), v.FaultEnd != nil && started != nil && v.FaultEnd.Before(*started):
		return "the fault's times must overlap the run"
	}
	return ""
}

func boundedRCAVerdictText(text string) string {
	return boundedtext.TruncateUTF8(text, maxRCAVerdictTextBytes)
}

// stored is the verdict as it is kept, with what the analysis says of the cause
// it judges. Who gave it and when is the caller's to add.
func (v *rcaVerdictRequest) stored(causes []rcaCause, payload rcaAnalysisPayload) storage.RCAVerdict {
	out := storage.RCAVerdict{Hypothesis: v.HypothesisID, EvidenceDigest: payload.Inputs.Archive, Engine: payload.Inputs.Engine,
		Verdict: v.Verdict, ActualSignature: v.ActualSignature, ActualCause: v.ActualCause, FaultStart: v.FaultStart, FaultEnd: v.FaultEnd, Note: v.Note}
	if cause := rcaCauseByID(causes, v.HypothesisID); cause != nil {
		out.CauseKey, out.CauseLocus, out.Signature, out.Place = cause.CauseKey, boundedRCAVerdictText(cause.Locus), cause.Signature, boundedRCAVerdictText(cause.Place)
	}
	return out
}

// rcaImportedAuthor is the kind of a verdict's author that came with a dataset:
// whoever the file names, it is nobody this controller knows.
const rcaImportedAuthor = "imported"

// rcaVerdictAuthors names the authors of a run's verdicts for a dataset: apart
// from each other, but not by their accounts.
type rcaVerdictAuthors map[string]string

func (a rcaVerdictAuthors) of(account, name string) (token, shown string) {
	if a[account] == "" {
		a[account] = fmt.Sprintf("author-%d", len(a)+1)
	}
	if name == account {
		name = ""
	}
	return a[account], name
}

func rcaCauseByID(causes []rcaCause, id string) *rcaCause {
	for i := range causes {
		if causes[i].ID == id {
			return &causes[i]
		}
	}
	return nil
}

// handleCreateRCAVerdict stores what an analyst says of a completed analysis. The
// analysis is not changed.
func (s *Server) handleCreateRCAVerdict(w http.ResponseWriter, r *http.Request) {
	analysis, ok := s.rcaAnalysisForRequest(w, r)
	if !ok {
		return
	}
	store, ok := s.rcaVerdictStore(w)
	if !ok {
		return
	}
	payload := rcaAnalysisPayloadOf(analysis)
	if analysis.State != storage.RCAStateCompleted || payload.Assessment == nil {
		writeError(w, http.StatusConflict, "root-cause analysis has not completed")
		return
	}
	var request rcaVerdictRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxRCAVerdictBodyBytes)
	if !decodeJSONBody(w, r, &request) {
		return
	}
	causes := rcaCauseFactsOf(payload).causes
	var started, ended *time.Time
	if test, ok := s.archiveDomainService().GetTestSummary(analysis.TestID); ok && test != nil {
		started, ended = test.StartedAt, test.EndedAt
	}
	if refusal := request.refusal(causes, started, ended); refusal != "" {
		writeError(w, http.StatusBadRequest, refusal)
		return
	}
	kind, actor, name := s.resolveAuditActor(r)
	verdict := request.stored(causes, payload)
	verdict.ID, verdict.ProjectID, verdict.TestID, verdict.AnalysisID = uuid.NewString(), analysis.ProjectID, analysis.TestID, analysis.ID
	verdict.CreatedAt, verdict.CreatedBy, verdict.AuthorKind, verdict.AuthorName = time.Now(), actor, kind, boundedRCAVerdictText(name)
	var saved *storage.RCAVerdict
	err := s.runner.trackDurableWrite(func() (err error) {
		saved, err = store.CreateRCAVerdict(verdict)
		return err
	})
	if errors.Is(err, storage.ErrRCAVerdictLimit) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		slog.Error("root-cause verdict", "analysis_id", analysis.ID, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to store the verdict")
		return
	}
	s.recordAuditEvent(r, "rca.verdict.create", "success", "rca_analysis", analysis.ID, analysis.ProjectID, map[string]any{"test_id": analysis.TestID, "verdict_id": saved.ID, "verdict": saved.Verdict, "hypothesis_id": saved.Hypothesis})
	writeJSON(w, http.StatusCreated, rcaVerdictView(*saved, analysis.Revision))
}

// handleListRCAVerdicts lists an analysis's verdicts, the oldest first.
func (s *Server) handleListRCAVerdicts(w http.ResponseWriter, r *http.Request) {
	analysis, ok := s.rcaAnalysisForRequest(w, r)
	if !ok {
		return
	}
	store, ok := s.rcaVerdictStore(w)
	if !ok {
		return
	}
	verdicts, err := store.ListRCAVerdicts(analysis.ProjectID, analysis.TestID, analysis.ID)
	if err != nil {
		slog.Error("root-cause verdicts", "analysis_id", analysis.ID, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to read the verdicts")
		return
	}
	out := RCAVerdictList{Verdicts: []RCAVerdict{}}
	for _, v := range verdicts {
		out.Verdicts = append(out.Verdicts, rcaVerdictView(v, analysis.Revision))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
