package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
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
	// GeneratedBasis holds a digest of each field's generated text, shown or
	// not (see reportGeneratedBasis); a client sends it back with its next
	// commentary save. Present on a read and on a commentary save; absent on a
	// verdict-only save, whose commentary is as stored.
	GeneratedBasis *reportGeneratedBasis `json:"generated_basis,omitempty"`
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
	// Omitted with a generated_basis, an edited narrative keeps the
	// population of the saved narrative it replaces, or else takes that of
	// the generated narrative the basis names.
	NarrativePopulation string `json:"narrative_population,omitempty"`
	// VerdictOnly sets the run's analyst verdict (verdict_override,
	// verdict_explanation, checked against expected_verdict_updated_at) and
	// nothing else: the audience's commentary fields and expected_updated_at
	// are ignored, the commentary row is left alone and the archive report is
	// not built. The response's commentary is as stored, without generated
	// text seeded into empty fields; a client keeps its own commentary and
	// takes the verdict fields.
	VerdictOnly bool `json:"verdict_only,omitempty"`
	// GeneratedBasis is the generated_basis of the read (or previous save)
	// whose form this request sends. With it, generated text sent back
	// unedited is recognised by digest and the archive report is not built,
	// so the save is never refused for an unreadable archive. Without it
	// (older and API clients), new text is compared against the archive
	// report. An empty object is a basis with no generated field.
	GeneratedBasis *reportGeneratedBasis `json:"generated_basis,omitempty"`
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
	// archive could not be read just now (an object-store or local read, a
	// timeout, a wait, a failed store read) to tell generated text from the
	// analyst's. Retryable, with Retry-After. When the archive itself failed
	// (errRunArchiveFailing), the message also says after how many more
	// failed attempts and minutes refusals stop. An archive that cannot be
	// read at all, or whose own failures have lasted past the bound of
	// archiveUnavailableTracker, counts as no archive and is no refusal.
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
	annotations, basis, err := resolveReportAnnotationsWithBasis(s.store, report, testID, profile)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, reportAnnotationsResponse{
		Annotations:    annotations,
		Sections:       reportCommentarySectionOrder(profile),
		GeneratedBasis: basis,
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
	if req.VerdictOnly {
		s.saveReportVerdictOnly(w, r, testID, profile, &req)
		return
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
	verdictChanged := reportVerdictChanged(currentVerdict, verdictOverride, verdictExplanation)
	if verdictChanged && reportVerdictStale(currentVerdict, req.ExpectedVerdictUpdatedAt) {
		writeReportVerdictConflict(w, "the analyst verdict was changed from another report audience since it was loaded; reload the latest revision before saving")
		return
	}
	recordUpdate := func(verdictWritten, commentaryWritten bool) {
		projectID, _, _ := resolveTestProjectID(r, s.store)
		s.recordAuditEvent(r, "report.annotations.update", "success", "test", testID, projectID, map[string]any{
			"profile":            profile,
			"verdict_changed":    verdictWritten,
			"commentary_changed": commentaryWritten,
		})
	}

	previous, err := loadReportAnnotations(s.store, testID, profile)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report commentary: "+err.Error())
		return
	}
	// Text already stored stays as stored. Text new to the row that is
	// generated text sent back unedited is stored empty, so it keeps
	// regenerating for whichever population a page later asks for. The
	// text a read seeds without archive evidence is generated text too, so
	// it is never frozen into a row that later exports show; it is known
	// without the archive. A save that sends the generated basis of the form
	// it loaded is matched against that basis and never builds the archive
	// report; otherwise the archive report is built only when other new text
	// needs the comparison.
	narrative := strings.TrimSpace(req.ExecutiveNarrative)
	unchangedNarrative := previous != nil && narrative != "" && strings.TrimSpace(previous.ExecutiveNarrative) == narrative
	newComment := func(id, text string) bool {
		text = strings.TrimSpace(text)
		return text != "" && (previous == nil || strings.TrimSpace(previous.SectionComments[id]) != text)
	}
	title := strings.TrimSpace(req.Title)
	newTitle := title != "" && (previous == nil || strings.TrimSpace(previous.Title) != title)
	generated := []*ReportAnnotations{defaultReportAnnotations(nil, testID, profile)}
	basis := req.GeneratedBasis
	matchNarrative := func(text string) *ReportAnnotations {
		if g := matchGeneratedNarrative(text, generated); g != nil {
			return g
		}
		return basis.matchNarrative(testID, profile, text)
	}
	generatedComment := func(id, text string) bool {
		return isGeneratedSectionComment(id, text, generated) || basis.matchesSection(testID, profile, id, text)
	}
	generatedTitle := func(text string) bool {
		return isGeneratedReportTitle(text, generated) || basis.matchesTitle(testID, profile, text)
	}
	needsReport := narrative != "" && !unchangedNarrative && matchNarrative(narrative) == nil ||
		newTitle && !generatedTitle(title)
	for id, text := range req.SectionComments {
		needsReport = needsReport || newComment(id, text) && !generatedComment(id, text)
	}
	var report *RunArchiveReport
	// With a basis, text it does not match is the analyst's: nothing else
	// needs the archive.
	if needsReport && basis == nil {
		var refusal *archiveReadRefusal
		report, refusal, err = s.loadRunArchiveReport(r.Context(), testID)
		if err != nil {
			// The run's archive could not be read just now. The text sent
			// may be its generated text, which must not be stored as the
			// analyst's, so nothing is saved and the save can be retried. An
			// archive that cannot be read at all is no archive (nil error):
			// the page showed the no-evidence text, matched above. The
			// message is built from fixed text and counts (no internal
			// detail), so it is sent as is rather than through writeError's
			// 5xx redaction.
			w.Header().Set("Retry-After", strconv.Itoa(reportArchiveUnavailableRetryAfterSeconds))
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": refusal.message(),
				"code":  reportArchiveUnavailableCode,
			})
			return
		}
		if report != nil {
			generated = append(generated, generatedReportAnnotations(report, testID, profile)...)
		}
	}
	var generatedNarrative *ReportAnnotations
	if !unchangedNarrative {
		generatedNarrative = matchNarrative(narrative)
	}
	storedNarrative, narrativePopulation := narrative, ""
	// inheritedPopulation: the narrative keeps the population, and the
	// meaning it was recorded under, of the saved narrative it replaces.
	inheritedPopulation := false
	switch {
	case generatedNarrative != nil:
		storedNarrative = ""
	case narrative == "" || profile == "audit":
		// The audit narrative states no population figures.
	case unchangedNarrative:
		// An unchanged saved narrative keeps the population it was written
		// for, whatever population the page shows now.
		narrativePopulation = previous.NarrativePopulation
	case strings.TrimSpace(req.NarrativePopulation) != "":
		narrativePopulation = strings.TrimSpace(req.NarrativePopulation)
	case basis == nil:
		// An older client sends no population: it edited the narrative
		// generated for the run's default population.
		narrativePopulation = reportDefaultPopulation(report)
	case previous != nil && strings.TrimSpace(previous.ExecutiveNarrative) != "":
		// A client that sends a basis but no population edited the saved
		// narrative its read showed, with the population (and meaning) that
		// narrative was saved under; a narrative saved before populations
		// were recorded keeps reading as written for the legacy default.
		narrativePopulation, inheritedPopulation = previous.NarrativePopulation, true
	default:
		// It edited the generated narrative its basis names, generated for
		// the basis entry's population. The archive report is not built for a
		// save with a basis, so without an entry (a basis from an older
		// server) no better population is known.
		if basis.ExecutiveNarrative != nil {
			narrativePopulation = basis.ExecutiveNarrative.Population
		}
	}
	// Comments are stored and shown trimmed, as a read compares them.
	storedComments := make(map[string]string, len(req.SectionComments))
	shownComments := make(map[string]string, len(req.SectionComments))
	for id, text := range req.SectionComments {
		text = strings.TrimSpace(text)
		shownComments[id] = text
		if newComment(id, text) && generatedComment(id, text) {
			text = ""
		}
		storedComments[id] = text
	}
	storedTitle := title
	if newTitle && generatedTitle(title) {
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
	case (unchangedNarrative || inheritedPopulation) && previous != nil && narrativePopulation == previous.NarrativePopulation:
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
	// generated in storage only, and the response's basis names it.
	shownPopulation := ""
	if generatedNarrative != nil {
		shownPopulation = generatedNarrative.NarrativePopulation
	}
	responseBasis := reportSavedGeneratedBasis(testID, profile, basis, ann, title, narrative, shownPopulation, shownComments)
	if generatedNarrative != nil {
		ann.ExecutiveNarrative, ann.NarrativePopulation = narrative, generatedNarrative.NarrativePopulation
	}
	ann.SectionComments = shownComments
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
			if commentaryChanged {
				// The commentary written stays written: that is an update.
				recordUpdate(false, true)
				writeError(w, http.StatusInternalServerError, "report commentary was saved but the analyst verdict was not: "+err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to save the analyst verdict; nothing was saved: "+err.Error())
			return
		}
		if !saved && !commentaryChanged {
			// Nothing was written: the commentary was already as sent.
			writeReportVerdictConflict(w, "the analyst verdict was changed from another report audience at the same time; nothing was saved, reload the latest revision before saving")
			return
		}
		if !saved {
			recordUpdate(false, true)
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
		recordUpdate(verdictChanged, commentaryChanged)
	}

	writeJSON(w, http.StatusOK, reportAnnotationsResponse{
		Annotations:    ann,
		Sections:       reportCommentarySectionOrder(profile),
		GeneratedBasis: responseBasis,
	})
}

// saveReportVerdictOnly sets the run's analyst verdict alone (verdict_only):
// it never compares, writes or rebuilds the audience's commentary, so it
// needs no archive and cannot conflict with a commentary revision. The
// verdict is checked against expected_verdict_updated_at and written by
// compare-and-swap, as in a combined save.
func (s *Server) saveReportVerdictOnly(w http.ResponseWriter, r *http.Request, testID, profile string, req *reportAnnotationsRequest) {
	if err := validateReportVerdict(req.VerdictOverride, req.VerdictExplanation); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	current, currentRaw, err := loadRunReportVerdictRecord(s.store, testID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load report verdict: "+err.Error())
		return
	}
	override, explanation := strings.TrimSpace(req.VerdictOverride), strings.TrimSpace(req.VerdictExplanation)
	if reportVerdictChanged(current, override, explanation) {
		if reportVerdictStale(current, req.ExpectedVerdictUpdatedAt) {
			writeReportVerdictConflict(w, "the analyst verdict was changed from another report audience since it was loaded; reload the latest revision before saving")
			return
		}
		_, actorSubject, actorDisplay := s.resolveAuditActor(r)
		next := runReportVerdict{
			VerdictOverride:    override,
			VerdictExplanation: explanation,
			Profile:            profile,
			UpdatedAt:          time.Now().UTC(),
			UpdatedBy:          firstNonEmpty(actorDisplay, actorSubject),
		}
		saved, err := saveRunReportVerdictIfUnchanged(s.store, testID, next, currentRaw)
		if errors.Is(err, storage.ErrRunReportRunMissing) {
			writeError(w, http.StatusNotFound, "test not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save the analyst verdict: "+err.Error())
			return
		}
		if !saved {
			writeReportVerdictConflict(w, "the analyst verdict was changed from another report audience at the same time; nothing was saved, reload the latest revision before saving")
			return
		}
		current = &next
		projectID, _, _ := resolveTestProjectID(r, s.store)
		s.recordAuditEvent(r, "report.annotations.update", "success", "test", testID, projectID, map[string]any{
			"profile":            profile,
			"verdict_changed":    true,
			"commentary_changed": false,
			"verdict_only":       true,
		})
	}
	// The response carries the audience's commentary as stored, in the shape
	// clients read. The verdict is what this request is about, so a
	// commentary row that cannot be read does not fail it.
	ann, err := loadReportAnnotations(s.store, testID, profile)
	if err != nil || ann == nil {
		ann = &ReportAnnotations{SectionComments: map[string]string{}}
	}
	ann.TestID, ann.Profile = testID, profile
	applyRunReportVerdict(ann, current)
	writeJSON(w, http.StatusOK, reportAnnotationsResponse{
		Annotations: ann,
		Sections:    reportCommentarySectionOrder(profile),
	})
}

// reportVerdictChanged reports whether a (trimmed) verdict differs from the
// run's stored one; nil is no verdict.
func reportVerdictChanged(current *runReportVerdict, override, explanation string) bool {
	if current == nil {
		return override != "" || explanation != ""
	}
	return current.VerdictOverride != override || current.VerdictExplanation != explanation
}

// reportVerdictStale reports whether the stored verdict moved past the
// revision a request expects. A request that names none is not checked here
// (the compare-and-swap still is).
func reportVerdictStale(current *runReportVerdict, expected *time.Time) bool {
	return current != nil && expected != nil && !current.UpdatedAt.Equal(*expected)
}

// writeReportVerdictConflict refuses a save, with nothing written, because
// the run's verdict changed.
func writeReportVerdictConflict(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error": message,
		"code":  reportVerdictConflictCode,
	})
}

// tryBuildRunArchiveReport returns the archived report for a test when an
// archive exists and materializes, otherwise nil (commentary defaults still
// render from generic text in that case). A page view is no save attempt: a
// failure is not counted toward the bound of archiveUnavailableTracker, but a
// successful read ends a run's streak.
func (s *Server) tryBuildRunArchiveReport(ctx context.Context, testID string) *RunArchiveReport {
	report, err := s.readRunArchiveReport(ctx, testID)
	if err != nil {
		return nil
	}
	s.archiveUnavailable.succeeded(testID)
	return report
}

// reportArchiveUnavailableRetryAfterSeconds is the Retry-After of a
// report_archive_unavailable refusal: a read that failed may pass in moments.
const reportArchiveUnavailableRetryAfterSeconds = 5

// archiveReadRefusal is why a commentary save was refused because the run's
// archive could not be read: counted when the failure was the archive's own
// (errRunArchiveFailing) and so counted toward the bound, with where the
// run's streak stands; otherwise the controller's, which is not counted.
type archiveReadRefusal struct {
	counted bool
	state   archiveUnavailableState
}

// message is the refusal's error text: what happened, and, for a failure the
// archive caused, when refusals stop if it keeps failing. It names no
// internal detail.
func (r *archiveReadRefusal) message() string {
	const base = "the run's archived report could not be read to check the commentary against its generated text; nothing was saved, try again shortly"
	if r == nil || !r.counted {
		return base
	}
	// The attempt that brings the streak to the bound is itself saved, so
	// with n failures still needed the next n-1 failed attempts are refused
	// and the n-th goes through.
	refused := r.state.remainingFailures - 1
	// Whole minutes, rounded up, so the time stated has passed when it ends.
	minutes := int((r.state.remainingSpan + time.Minute - 1) / time.Minute)
	attempts := fmt.Sprintf("%d more failed attempt%s ha%s been refused", refused, pluralSuffix(refused), pluralHas(refused))
	wait := fmt.Sprintf("%d more minute%s", minutes, pluralSuffix(minutes))
	var when string
	switch {
	case refused > 0 && minutes > 0:
		when = "once " + attempts + " and at least " + wait + " ha" + pluralHas(minutes) + " passed"
	case refused > 0:
		when = "once " + attempts
	case minutes > 0:
		when = "from the first attempt made after " + wait
	default:
		when = "from the next attempt"
	}
	return base + ". If the archive keeps failing, saves are no longer refused " + when +
		" (counted by this controller): the commentary is then saved as sent, without this check, as for a run without an archive"
}

// pluralHas completes "ha" as "has" for one and "have" otherwise.
func pluralHas(value int) string {
	if value == 1 {
		return "s"
	}
	return "ve"
}

// loadRunArchiveReport returns the archived report for a commentary save. A
// run with no archive, or one whose archive cannot be read at all (files
// missing or corrupt, an unsupported backend, evidence that does not
// decode), has no report and no error, as a read shows it. Any other failure
// is an error that may pass when retried (isTransientArchiveError), returned
// with the refusal it makes. Only a failure the archive itself caused
// (errRunArchiveFailing: an archive object read, a body cut off after its
// first byte, a read of its local files, a download that ran out of the
// materialization timeout) counts toward the
// bound (archiveUnavailableTracker): once those have failed
// archiveUnavailableMaxFailures save attempts over at least
// archiveUnavailableMaxSpan with no successful read between, the archive
// counts as no archive until a read succeeds. A controller-side failure (a
// metadata store read, a reservation, admission or reader wait, the
// active-reader budget, opening the bucket, authenticating to or reaching the
// object store before any byte of a body, writing the staging copy) and a
// failure that ends with the caller's own context are refused and not
// counted.
func (s *Server) loadRunArchiveReport(ctx context.Context, testID string) (*RunArchiveReport, *archiveReadRefusal, error) {
	report, err := s.readRunArchiveReport(ctx, testID)
	switch {
	case err == nil:
		s.archiveUnavailable.succeeded(testID)
		return report, nil, nil
	case ctx != nil && ctx.Err() != nil, !errors.Is(err, errRunArchiveFailing):
		return nil, &archiveReadRefusal{}, err
	}
	state := s.archiveUnavailable.failed(testID)
	if state.exhausted {
		return nil, nil, nil
	}
	return nil, &archiveReadRefusal{counted: true, state: state}, err
}

// readRunArchiveReport is the archived report for a test without the bound
// on transient failures (see loadRunArchiveReport).
func (s *Server) readRunArchiveReport(ctx context.Context, testID string) (*RunArchiveReport, error) {
	record, ok, err := s.runner.LookupRunArchiveContext(ctx, testID)
	if err != nil || !ok {
		return nil, transientArchiveErrorOrNil(err)
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, transientArchiveErrorOrNil(err)
	}
	defer lease.Release()
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		return nil, transientArchiveErrorOrNil(err)
	}
	return report, nil
}
