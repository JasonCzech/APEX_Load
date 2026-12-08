package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// reportAnnotationsResponse is the payload returned to the dashboard report
// composer: the (saved or default-seeded) commentary plus the ordered section
// descriptors used to render the editable fields.
type reportAnnotationsResponse struct {
	Annotations *ReportAnnotations        `json:"annotations"`
	Sections    []reportCommentarySection `json:"sections"`
}

// reportAnnotationsRequest is the editable subset an analyst may submit. Server
// owns the test id, profile, and audit fields.
type reportAnnotationsRequest struct {
	ExpectedUpdatedAt  time.Time         `json:"expected_updated_at"`
	Title              string            `json:"title"`
	PreparedBy         string            `json:"prepared_by"`
	ExecutiveNarrative string            `json:"executive_narrative"`
	SectionComments    map[string]string `json:"section_comments"`
	VerdictOverride    string            `json:"verdict_override"`
	VerdictExplanation string            `json:"verdict_explanation"`
	// ExpectedVerdictUpdatedAt is the verdict revision the editor loaded. The
	// verdict is shared by every report audience, so a change is refused when
	// another audience changed it since. Omitted by older clients.
	ExpectedVerdictUpdatedAt *time.Time      `json:"expected_verdict_updated_at,omitempty"`
	Findings                 []ReportFinding `json:"findings"`
	// NarrativePopulation is the population (action, transaction or unknown)
	// the analyst was reading while writing the narrative. Omitted by older
	// clients, whose narrative was edited from the run's default population.
	NarrativePopulation string `json:"narrative_population,omitempty"`
}

// The codes of the two verdict refusals of a commentary save, so a client
// tells them from the commentary revision conflict (which has none) without
// reading the message.
const (
	// reportVerdictConflictCode: nothing was saved; the verdict changed since
	// the request's expected_verdict_updated_at.
	reportVerdictConflictCode = "verdict_conflict"
	// reportVerdictConflictCommentarySavedCode: the commentary was saved, but
	// the verdict changed at the same time and was not.
	reportVerdictConflictCommentarySavedCode = "verdict_conflict_commentary_saved"
	// reportArchiveUnavailableCode (503): nothing was saved; the run's
	// archive could not be read to tell generated text from the analyst's.
	// Retryable.
	reportArchiveUnavailableCode = "report_archive_unavailable"
)

// handleGetReportAnnotations returns the analyst commentary for a test+profile,
// seeding generated defaults from the archived report when none are saved.
// population selects the metric population a generated narrative states, with
// the report route's values; a saved narrative keeps its own population.
func (s *Server) handleGetReportAnnotations(w http.ResponseWriter, r *http.Request) {
	testID := r.PathValue("id")
	if _, ok := s.runner.GetTest(testID); !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	profile := r.URL.Query().Get("profile")
	population, ok := parseOptionalReportPopulation(w, r)
	if !ok {
		return
	}

	report := s.tryBuildRunArchiveReport(r.Context(), testID)
	if report != nil {
		report.SelectedPopulation = population
	}
	annotations, err := resolveReportAnnotations(s.store, report, testID, profile)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, reportAnnotationsResponse{
		Annotations: annotations,
		Sections:    reportCommentarySectionOrder(profile),
	})
}

// handleSaveReportAnnotations persists analyst-edited commentary for a
// test+profile. Gated to editor+ by the auth middleware.
func (s *Server) handleSaveReportAnnotations(w http.ResponseWriter, r *http.Request) {
	testID := r.PathValue("id")
	if _, ok := s.runner.GetTest(testID); !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage backend unavailable")
		return
	}
	profile := normalizeReportProfileID(r.URL.Query().Get("profile"))

	r.Body = http.MaxBytesReader(w, r.Body, reportAnnotationsMaxRequestBytes)
	var req reportAnnotationsRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.SectionComments == nil {
		req.SectionComments = map[string]string{}
	}
	if err := validateReportAnnotationsRequest(profile, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	currentVerdict, currentVerdictRaw, err := loadRunReportVerdictRecord(s.store, testID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report verdict: "+err.Error())
		return
	}
	verdictOverride := strings.TrimSpace(req.VerdictOverride)
	verdictExplanation := strings.TrimSpace(req.VerdictExplanation)
	verdictChanged := currentVerdict == nil && (verdictOverride != "" || verdictExplanation != "") ||
		currentVerdict != nil && (currentVerdict.VerdictOverride != verdictOverride || currentVerdict.VerdictExplanation != verdictExplanation)
	if verdictChanged && currentVerdict != nil && req.ExpectedVerdictUpdatedAt != nil && !currentVerdict.UpdatedAt.Equal(*req.ExpectedVerdictUpdatedAt) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "the analyst verdict was changed from another report audience since it was loaded; reload the latest revision before saving",
			"code":  reportVerdictConflictCode,
		})
		return
	}

	previous, err := loadReportAnnotations(s.store, testID, profile)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
		return
	}
	// Text already stored stays as stored. Text new to the row that is
	// generated text sent back unedited is stored empty, so it keeps
	// regenerating for whichever population a page later asks for. The
	// archive report is built only when new text needs that comparison.
	// The text a read seeds without archive evidence is generated text too,
	// so it is never frozen into a row that later exports show.
	narrative := strings.TrimSpace(req.ExecutiveNarrative)
	unchangedNarrative := previous != nil && narrative != "" && strings.TrimSpace(previous.ExecutiveNarrative) == narrative
	newComment := func(id, text string) bool {
		text = strings.TrimSpace(text)
		return text != "" && (previous == nil || strings.TrimSpace(previous.SectionComments[id]) != text)
	}
	title := strings.TrimSpace(req.Title)
	newTitle := title != "" && (previous == nil || strings.TrimSpace(previous.Title) != title)
	needsReport := narrative != "" && !unchangedNarrative || newTitle
	for id, text := range req.SectionComments {
		needsReport = needsReport || newComment(id, text)
	}
	var report *RunArchiveReport
	generated := []*ReportAnnotations{defaultReportAnnotations(nil, testID, profile)}
	if needsReport {
		var hasArchive bool
		report, hasArchive = s.loadRunArchiveReport(r.Context(), testID)
		switch {
		case report != nil:
			generated = append(generated, generatedReportAnnotations(report, testID, profile)...)
		case hasArchive:
			// The run has an archive that could not be read just now. The
			// text sent may be its generated text, which must not be stored
			// as the analyst's, so nothing is saved and the save can be
			// retried. The message is fixed text (no internal detail), so it
			// is sent as is rather than through writeError's 5xx redaction.
			w.Header().Set("Retry-After", "5")
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "the run's archived report could not be read to check the commentary against its generated text; nothing was saved, try again shortly",
				"code":  reportArchiveUnavailableCode,
			})
			return
		}
	}
	var generatedNarrative *ReportAnnotations
	if !unchangedNarrative {
		generatedNarrative = matchGeneratedNarrative(narrative, generated)
	}
	storedNarrative, narrativePopulation := narrative, ""
	switch {
	case generatedNarrative != nil:
		storedNarrative = ""
	case narrative == "" || profile == "audit":
		// The audit narrative states no population figures.
	case unchangedNarrative:
		// An unchanged saved narrative keeps the population it was written
		// for, whatever population the page shows now.
		narrativePopulation = previous.NarrativePopulation
	default:
		// An older client sends no population: it edited the narrative
		// generated for the run's default population.
		narrativePopulation = firstNonEmpty(strings.TrimSpace(req.NarrativePopulation), reportDefaultPopulation(report))
	}
	storedComments := make(map[string]string, len(req.SectionComments))
	for id, text := range req.SectionComments {
		if newComment(id, text) && isGeneratedSectionComment(id, text, generated) {
			text = ""
		}
		storedComments[id] = text
	}
	storedTitle := title
	if newTitle && isGeneratedReportTitle(title, generated) {
		storedTitle = ""
	}

	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	now, actor := time.Now().UTC(), firstNonEmpty(actorDisplay, actorSubject)
	ann := &ReportAnnotations{
		TestID:              testID,
		Profile:             profile,
		Title:               storedTitle,
		PreparedBy:          strings.TrimSpace(req.PreparedBy),
		ExecutiveNarrative:  storedNarrative,
		NarrativePopulation: narrativePopulation,
		SectionComments:     storedComments,
		VerdictOverride:     verdictOverride,
		VerdictExplanation:  verdictExplanation,
		Findings:            normalizeReportFindings(req.Findings),
		UpdatedAt:           now,
		UpdatedBy:           actor,
	}
	// The population is recorded under EX5's meaning; an unchanged narrative
	// keeps the meaning it was saved under.
	switch {
	case narrativePopulation == "":
	case unchangedNarrative && previous != nil && narrativePopulation == previous.NarrativePopulation:
		ann.NarrativePopulationVersion = previous.NarrativePopulationVersion
	default:
		ann.NarrativePopulationVersion = reportNarrativePopulationVersion
	}
	if _, err := marshalReportAnnotations(ann); err != nil {
		if errors.Is(err, errReportAnnotationsTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to encode report commentary: "+err.Error())
		return
	}
	// A save whose commentary, as it would be stored, is what is stored (a
	// verdict set from a page that resends the commentary as loaded) leaves
	// the row and its revision alone: the revision another editor of this
	// audience holds stays current. The revision check still applies.
	commentaryChanged := !reportCommentaryEqual(profile, ann, previous)
	var updated bool
	if commentaryChanged {
		updated, err = saveReportAnnotationsIfUnchanged(s.store, ann, req.ExpectedUpdatedAt)
	} else {
		updated = reportAnnotationsRevisionMatches(previous, req.ExpectedUpdatedAt)
		if previous != nil {
			ann.UpdatedAt, ann.UpdatedBy = previous.UpdatedAt, previous.UpdatedBy
		} else {
			ann.UpdatedAt, ann.UpdatedBy = time.Time{}, ""
		}
	}
	if err != nil {
		// The commentary row references the stored run: a run deleted (or
		// never stored) since the lookup above is not found.
		if errors.Is(err, storage.ErrRunReportRunMissing) {
			writeError(w, http.StatusNotFound, "test not found")
			return
		}
		if errors.Is(err, errReportAnnotationsTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save report commentary: "+err.Error())
		return
	}
	if !updated {
		writeError(w, http.StatusConflict, "report commentary changed since it was loaded; reload the latest revision before saving")
		return
	}
	// The response shows the text the editor sent; generated text stays
	// generated in storage only.
	if generatedNarrative != nil {
		ann.ExecutiveNarrative, ann.NarrativePopulation = narrative, generatedNarrative.NarrativePopulation
	}
	ann.SectionComments = req.SectionComments
	ann.Title = title

	if verdictChanged {
		currentVerdict = &runReportVerdict{
			VerdictOverride:    verdictOverride,
			VerdictExplanation: verdictExplanation,
			Profile:            profile,
			UpdatedAt:          now,
			UpdatedBy:          actor,
		}
		saved, err := saveRunReportVerdictIfUnchanged(s.store, testID, *currentVerdict, currentVerdictRaw)
		if errors.Is(err, storage.ErrRunReportRunMissing) {
			writeError(w, http.StatusNotFound, "test not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "report commentary was saved but the analyst verdict was not: "+err.Error())
			return
		}
		if !saved && !commentaryChanged {
			// Nothing was written: the commentary was already as sent.
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "the analyst verdict was changed from another report audience at the same time; nothing was saved, reload the latest revision before saving",
				"code":  reportVerdictConflictCode,
			})
			return
		}
		if !saved {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "report commentary was saved, but the analyst verdict changed from another report audience at the same time; reload and set the verdict again",
				"code":  reportVerdictConflictCommentarySavedCode,
			})
			return
		}
	}
	applyRunReportVerdict(ann, currentVerdict)

	// A save that changed nothing (the editor resent what is stored) is not
	// an update and records no event.
	if verdictChanged || commentaryChanged {
		projectID, _, _ := resolveTestProjectID(r, s.store)
		s.recordAuditEvent(r, "report.annotations.update", "success", "test", testID, projectID, map[string]any{
			"profile":            profile,
			"verdict_changed":    verdictChanged,
			"commentary_changed": commentaryChanged,
		})
	}

	writeJSON(w, http.StatusOK, reportAnnotationsResponse{
		Annotations: ann,
		Sections:    reportCommentarySectionOrder(profile),
	})
}

// tryBuildRunArchiveReport returns the archived report for a test when an
// archive exists and materializes, otherwise nil (commentary defaults still
// render from generic text in that case).
func (s *Server) tryBuildRunArchiveReport(ctx context.Context, testID string) *RunArchiveReport {
	report, _ := s.loadRunArchiveReport(ctx, testID)
	return report
}

// loadRunArchiveReport returns the archived report for a test (nil when it
// cannot be built) and whether the run has an archive record that is
// available: a nil report for such a run is a failure to build it, worth
// retrying, not an absent archive.
func (s *Server) loadRunArchiveReport(ctx context.Context, testID string) (*RunArchiveReport, bool) {
	record, ok := s.runner.GetRunArchiveContext(ctx, testID)
	if !ok {
		return nil, false
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, true
	}
	defer lease.Release()
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		return nil, true
	}
	return report, true
}
