package api

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// maxRCAAcceptance is how far ahead an accepted cause may lapse, so that nothing
// is accepted for good.
const maxRCAAcceptance = 366 * 24 * time.Hour

// rcaAcceptCauseRequest accepts a cause for a project until expires_at.
type rcaAcceptCauseRequest struct {
	CauseKey  string     `json:"cause_key"`
	Reason    string     `json:"reason"`
	ExpiresAt *time.Time `json:"expires_at"`
	// TestID and AnalysisID name an analysis that found the cause, for one from
	// before the project's causes were indexed.
	TestID     string `json:"test_id,omitempty"`
	AnalysisID string `json:"analysis_id,omitempty"`
}

// RCAAcceptedCause is a cause that a project has accepted. It is labelled
// wherever it is shown, and no notification or attention list raises it, until
// it expires. No analysis is changed by it.
type RCAAcceptedCause struct {
	CauseKey   string    `json:"cause_key"`
	Signature  string    `json:"signature,omitempty"`
	Title      string    `json:"title"`
	Place      string    `json:"place,omitempty"`
	Reason     string    `json:"reason"`
	AcceptedBy string    `json:"accepted_by"`
	AcceptedAt time.Time `json:"accepted_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	// Active is false once it has expired: the cause is raised again.
	Active bool `json:"active"`
	// Text says until when, by whom and why.
	Text string `json:"text"`
}

// RCAAcceptedCauseList are the causes a project has accepted, the first to expire
// first.
type RCAAcceptedCauseList struct {
	Causes []RCAAcceptedCause `json:"causes"`
}

// ReportAcceptedCause says that a hypothesis's cause is accepted.
type ReportAcceptedCause struct {
	Reason     string    `json:"reason"`
	AcceptedBy string    `json:"accepted_by"`
	ExpiresAt  time.Time `json:"expires_at"`
	// Text says until when, by whom and why.
	Text string `json:"text"`
}

func rcaAcceptedUntil(at time.Time) string { return at.UTC().Format(rcaTextMinuteLayout) }

func rcaAcceptedCauseView(c storage.RCAAcceptedCause, now time.Time) RCAAcceptedCause {
	out := RCAAcceptedCause{CauseKey: c.CauseKey, Signature: c.Signature, Title: "A cause", Place: c.Place, Reason: c.Reason, AcceptedBy: firstNonEmpty(c.AuthorName, c.CreatedBy),
		AcceptedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt, Active: c.ExpiresAt.After(now)}
	if c.Signature != "" {
		out.Title = rcaSignatureTitle(c.Signature)
	}
	state := "Accepted until "
	if !out.Active {
		state = "Was accepted until "
	}
	out.Text = state + rcaAcceptedUntil(c.ExpiresAt) + " by " + out.AcceptedBy + ": " + c.Reason
	return out
}

// rcaAcceptedCauses are the causes a project accepts at a time, by their keys.
// When they cannot be read none is taken to be accepted, so none is hidden.
func (s *Server) rcaAcceptedCauses(project string, now time.Time) map[string]*ReportAcceptedCause {
	store, ok := s.store.(storage.RCAVerdictStore)
	if !ok {
		return nil
	}
	causes, err := store.ListRCAAcceptedCauses(project)
	if err != nil {
		slog.Warn("accepted root causes could not be read; every cause is raised", "project", project, "error", err)
		return nil
	}
	out := map[string]*ReportAcceptedCause{}
	for _, c := range causes {
		if view := rcaAcceptedCauseView(c, now); view.Active {
			out[c.CauseKey] = &ReportAcceptedCause{Reason: view.Reason, AcceptedBy: view.AcceptedBy, ExpiresAt: view.ExpiresAt, Text: view.Text}
		}
	}
	return out
}

// markAccepted labels the hypotheses whose cause the project accepts now. It is
// done as a view is read: the assessment, and what it concludes, stay.
func (s *Server) markAccepted(project string, view *ReportRootCause) {
	if view == nil || !slices.ContainsFunc(view.Hypotheses, func(h ReportRootCauseHypothesis) bool { return h.CauseKey != "" }) {
		return
	}
	accepted := s.rcaAcceptedCauses(project, time.Now())
	for i := range view.Hypotheses {
		view.Hypotheses[i].Accepted = accepted[view.Hypotheses[i].CauseKey]
	}
	view.AttentionHypothesisID = rcaAttention(view.ranked, func(id string) bool {
		return slices.ContainsFunc(view.Hypotheses, func(h ReportRootCauseHypothesis) bool { return h.ID == id && h.Accepted != nil })
	})
}

// handleListRCAAcceptedCauses lists the causes a project has accepted, those that
// expired included.
func (s *Server) handleListRCAAcceptedCauses(w http.ResponseWriter, r *http.Request) {
	store, ok := s.rcaVerdictStore(w)
	if !ok {
		return
	}
	project := normalizeProjectID(r.PathValue("id"))
	causes, err := store.ListRCAAcceptedCauses(project)
	if err != nil {
		slog.Error("accepted root causes", "project", project, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to read the accepted causes")
		return
	}
	out := RCAAcceptedCauseList{Causes: []RCAAcceptedCause{}}
	now := time.Now()
	for _, c := range causes {
		out.Causes = append(out.Causes, rcaAcceptedCauseView(c, now))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// rcaKnownCause is the signature and the place of a cause that an analysis of the
// project found, as the accepted cause, the index or the named analysis has it.
func (s *Server) rcaKnownCause(store storage.RCAVerdictStore, project string, request rcaAcceptCauseRequest) (signature, place string, found bool, err error) {
	indexed, err := store.FindRCACause(project, request.CauseKey)
	if err != nil {
		return "", "", false, err
	}
	if indexed != nil {
		return indexed.Signature, indexed.Place, true, nil
	}
	accepted, err := store.ListRCAAcceptedCauses(project)
	if err != nil {
		return "", "", false, err
	}
	for _, c := range accepted {
		if c.CauseKey == request.CauseKey {
			return c.Signature, c.Place, true, nil
		}
	}
	analyses, ok := s.store.(storage.RCAStore)
	if !ok || request.TestID == "" || request.AnalysisID == "" {
		return "", "", false, nil
	}
	analysis, err := analyses.GetRCAAnalysis(project, request.TestID, request.AnalysisID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil // Not one of the project's.
	}
	if err != nil {
		return "", "", false, err
	}
	for _, c := range rcaCauseFactsOf(rcaAnalysisPayloadOf(analysis)).causes {
		if c.CauseKey == request.CauseKey {
			return c.Signature, c.Place, true, nil
		}
	}
	return "", "", false, nil
}

// handleAcceptRCACause accepts a cause for a project until a time, or changes how
// one is accepted.
func (s *Server) handleAcceptRCACause(w http.ResponseWriter, r *http.Request) {
	store, ok := s.rcaVerdictStore(w)
	if !ok {
		return
	}
	project := normalizeProjectID(r.PathValue("id"))
	var request rcaAcceptCauseRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxRCAVerdictBodyBytes)
	if !decodeJSONBody(w, r, &request) {
		return
	}
	now := time.Now()
	request.CauseKey, request.Reason = strings.TrimSpace(request.CauseKey), strings.TrimSpace(request.Reason)
	switch {
	case !plainText(request.CauseKey, maxRCAVerdictTextBytes):
		writeError(w, http.StatusBadRequest, "cause_key is required")
		return
	case !plainText(request.Reason, maxRCAVerdictTextBytes):
		writeError(w, http.StatusBadRequest, fmt.Sprintf("reason is required: plain text of at most %d bytes", maxRCAVerdictTextBytes))
		return
	case request.ExpiresAt == nil:
		writeError(w, http.StatusBadRequest, "expires_at is required: a cause is accepted for a time, not for good")
		return
	case !request.ExpiresAt.After(now) || request.ExpiresAt.After(now.Add(maxRCAAcceptance)):
		writeError(w, http.StatusBadRequest, "expires_at must be in the future, and at most 366 days ahead")
		return
	}
	signature, place, found, err := s.rcaKnownCause(store, project, request)
	if err != nil {
		slog.Error("accept a root cause", "project", project, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to look the cause up")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no analysis of the project found this cause")
		return
	}
	_, actor, name := s.resolveAuditActor(r)
	var saved *storage.RCAAcceptedCause
	err = s.runner.trackDurableWrite(func() (err error) {
		saved, err = store.AcceptRCACause(storage.RCAAcceptedCause{ProjectID: project, CauseKey: request.CauseKey, Signature: signature, Place: boundedtext.TruncateUTF8(place, maxRCAVerdictTextBytes),
			Reason: request.Reason, CreatedAt: now, CreatedBy: actor, AuthorName: boundedtext.TruncateUTF8(name, maxRCAVerdictTextBytes), ExpiresAt: *request.ExpiresAt})
		return err
	})
	if errors.Is(err, storage.ErrRCAAcceptedCauseLimit) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		slog.Error("accept a root cause", "project", project, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to accept the cause")
		return
	}
	s.recordAuditEvent(r, "rca.cause.accept", "success", "project", project, project, map[string]any{"cause_key": saved.CauseKey, "signature": saved.Signature, "expires_at": saved.ExpiresAt.Format(time.RFC3339), "reason": saved.Reason})
	writeJSON(w, http.StatusOK, rcaAcceptedCauseView(*saved, now))
}

// handleRemoveRCAAcceptedCause raises the cause that cause_key names again.
func (s *Server) handleRemoveRCAAcceptedCause(w http.ResponseWriter, r *http.Request) {
	store, ok := s.rcaVerdictStore(w)
	if !ok {
		return
	}
	project, key := normalizeProjectID(r.PathValue("id")), strings.TrimSpace(r.URL.Query().Get("cause_key"))
	if key == "" {
		writeError(w, http.StatusBadRequest, "cause_key is required")
		return
	}
	var removed bool
	err := s.runner.trackDurableWrite(func() (err error) {
		removed, err = store.RemoveRCAAcceptedCause(project, key)
		return err
	})
	if err != nil {
		slog.Error("remove an accepted root cause", "project", project, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to remove the accepted cause")
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "the project has not accepted this cause")
		return
	}
	s.recordAuditEvent(r, "rca.cause.unaccept", "success", "project", project, project, map[string]any{"cause_key": key})
	w.WriteHeader(http.StatusNoContent)
}

// rcaAnnounced is what an announcement says of an assessment: the hypotheses
// whose cause the project does not accept, the leading one first, and the summary
// of them.
type rcaAnnounced struct {
	hypotheses []rca.Hypothesis
	summary    string
	accepted   int
	// quiet is set when nothing is left that needs attention.
	quiet bool
}

// rcaAnnouncementOf leaves the accepted causes out of what is announced. What the
// run did is still said: that it was invalid, that it breached its acceptance
// criteria and what no cause explains.
func rcaAnnouncementOf(a *rca.Assessment, completedAt *time.Time, accepted map[string]*ReportAcceptedCause) rcaAnnounced {
	view := reportRootCauseFromV2(a, completedAt)
	out := rcaAnnounced{}
	rest := *a
	rest.Hypotheses = nil
	for _, h := range a.Hypotheses {
		if cause, _ := view.facts.of(h.ID); accepted[cause.CauseKey] != nil {
			out.accepted++
		} else {
			rest.Hypotheses = append(rest.Hypotheses, h)
		}
	}
	out.hypotheses = rcaLeadingFirst(&rest)
	if out.accepted == 0 {
		out.summary = strings.TrimSpace(view.Summary)
		return out
	}
	var said []string
	if len(out.hypotheses) > 0 {
		said = append(said, reportRootCauseFromV2(&rest, completedAt).Summary, reportCountNoun(int64(out.accepted), "accepted cause is", "accepted causes are")+" left out.")
	} else {
		switch a.Validity.Verdict {
		case rca.ValidityInvalid:
			said = append(said, "The run is invalid"+rcaValidityReasonsSuffix(a.Validity.Reasons)+".")
		case rca.ValiditySuspect:
			said = append(said, "The run is suspect"+rcaValidityReasonsSuffix(a.Validity.Reasons)+".")
		}
		said = append(said, "Every cause found is accepted for now.")
	}
	if a.Acceptance.Status == rca.AcceptanceBreached {
		said = append(said, "The run breached its acceptance criteria.")
	}
	if n := len(view.Unexplained); n > 0 {
		said = append(said, reportCountNoun(int64(n), "change is", "changes are")+" not explained by any cause.")
	}
	out.summary = strings.Join(said, " ")
	out.quiet = len(out.hypotheses) == 0 && len(view.Unexplained) == 0 && a.Validity.Verdict != rca.ValidityInvalid && a.Validity.Verdict != rca.ValiditySuspect && a.Acceptance.Status != rca.AcceptanceBreached
	return out
}
