package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	reportAnnotationsMaxRequestBytes = 512 << 10
	reportAnnotationsMaxStoredBytes  = 256 << 10
	reportAnnotationsMaxFindings     = 100
	reportAnnotationsMaxTitleBytes   = 512
	reportAnnotationsMaxNameBytes    = 256
	reportAnnotationsMaxNarrative    = 32 << 10
	reportAnnotationsMaxComment      = 32 << 10
	reportAnnotationsMaxFindingText  = 8 << 10
)

var errReportAnnotationsTooLarge = errors.New("report annotations exceed the stored-size limit")

// ReportAnnotations holds the analyst-editable commentary attached to a
// generated report. It is persisted per (test, profile) so an analyst can
// revise the narrative and per-section comments and have them survive across
// sessions and appear in every rendered/downloaded copy of the report.
type ReportAnnotations struct {
	TestID             string            `json:"test_id"`
	Profile            string            `json:"profile"`
	Title              string            `json:"title"`
	PreparedBy         string            `json:"prepared_by"`
	ExecutiveNarrative string            `json:"executive_narrative"`
	SectionComments    map[string]string `json:"section_comments"`
	// NarrativePopulation is the metric population (action, transaction, script or
	// unknown) whose numbers the executive narrative states: the one a
	// generated narrative was computed for, or the one the analyst was
	// reading when the narrative was saved. Empty when the narrative states
	// no population figures or was saved before this was recorded. It is an
	// additive field of the stored JSON document; no schema change.
	NarrativePopulation string `json:"narrative_population,omitempty"`
	// NarrativePopulationVersion is 2 for a population recorded after EX5,
	// when "transaction" became every row as recorded and "script" the
	// collapsed Transactions. A "transaction" without it was recorded
	// earlier: its figures were every row's, and the page says it was
	// written for an earlier population rather than claiming a match.
	NarrativePopulationVersion int `json:"narrative_population_version,omitempty"`
	// VerdictOverride, when non-empty, replaces the auto-derived headline
	// verdict (e.g. "Conditional Pass" for a transient, self-recovered breach).
	// VerdictExplanation accompanies it in the verdict bar.
	VerdictOverride    string `json:"verdict_override,omitempty"`
	VerdictExplanation string `json:"verdict_explanation,omitempty"`
	// Findings, when non-empty, replaces the auto-derived findings list with an
	// analyst-curated set rendered verbatim in the Findings section.
	Findings  []ReportFinding `json:"findings,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
	UpdatedBy string          `json:"updated_by"`
	// The verdict is stored once per run (runReportVerdict), not per profile.
	// These response-only fields say which audience last set it, when and by
	// whom; they are never written to the per-profile record.
	VerdictProfile   string     `json:"verdict_profile,omitempty"`
	VerdictUpdatedAt *time.Time `json:"verdict_updated_at,omitempty"`
	VerdictUpdatedBy string     `json:"verdict_updated_by,omitempty"`
}

// VerdictAuthor names who set the analyst verdict, falling back to the
// commentary author for records that predate the run-level verdict.
func (a *ReportAnnotations) VerdictAuthor() string {
	if a == nil {
		return ""
	}
	return firstNonEmpty(a.VerdictUpdatedBy, a.UpdatedBy)
}

// reportCommentarySection describes a labeled, analyst-editable comment block.
// The same ordered set drives the default-text seeding, the rendered HTML
// report, and the dashboard composer textareas.
type reportCommentarySection struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// reportCommentarySectionOrder is the canonical, ordered list of comment
// sections an analyst can fill in for a report profile. The optional profile
// parameter keeps older call sites/tests compiling while allowing tailored
// prompts for new profile-aware report composition.
func reportCommentarySectionOrder(profile ...string) []reportCommentarySection {
	profileID := "engineer"
	if len(profile) > 0 {
		profileID = normalizeReportProfileID(profile[0])
	}
	switch profileID {
	case "executive":
		return []reportCommentarySection{
			{ID: "decision", Label: "Decision Context"},
			{ID: "business_impact", Label: "Business Impact"},
			{ID: "sla", Label: "SLA / Release Gate"},
			{ID: "risks", Label: "Top Risks"},
			{ID: "recommendations", Label: "Recommendation & Sign-Off"},
		}
	case "audit":
		return []reportCommentarySection{
			{ID: "audit_scope", Label: "Audit Scope"},
			{ID: "exceptions", Label: "Exceptions / Waivers"},
			{ID: "evidence_notes", Label: "Evidence Notes"},
			{ID: "integrity_notes", Label: "Integrity Notes"},
			{ID: "approvals", Label: "Approval Notes"},
		}
	default:
		return []reportCommentarySection{
			{ID: "overview", Label: "Technical Overview"},
			{ID: "performance", Label: "Performance & Throughput"},
			{ID: "sla", Label: "SLA / Goal Assessment"},
			{ID: "bottlenecks", Label: "Bottlenecks / Root Cause"},
			{ID: "errors", Label: "Errors & Stability"},
			{ID: "recommendations", Label: "Engineering Next Steps"},
		}
	}
}

// reportAnnotationsSchemaVersion versions the stored commentary document
// (R13). A stored document of another version is refused, not guessed at.
const reportAnnotationsSchemaVersion = 1

// storedReportAnnotations is the stored form of ReportAnnotations: the same
// fields plus the document's schema version, which the API never returns.
type storedReportAnnotations struct {
	SchemaVersion int `json:"schema_version"`
	*ReportAnnotations
}

// reportRecordStore returns the run-owned report tables of a store.
func reportRecordStore(store storage.Store) (storage.RunReportStore, error) {
	records, ok := store.(storage.RunReportStore)
	if !ok {
		return nil, fmt.Errorf("storage backend does not support report commentary")
	}
	return records, nil
}

// normalizeReportProfileID resolves an incoming profile id to a known report
// profile id, defaulting to the engineer profile to match
// lookupRunArchiveReportProfile.
func normalizeReportProfileID(profile string) string {
	resolved, ok := lookupRunArchiveReportProfile(profile)
	if !ok {
		return "engineer"
	}
	return resolved.ID
}

// loadReportAnnotations returns the persisted annotations for a test+profile,
// or (nil, nil) when none have been saved yet.
func loadReportAnnotations(store storage.Store, testID, profile string) (*ReportAnnotations, error) {
	if store == nil {
		return nil, nil
	}
	records, err := reportRecordStore(store)
	if err != nil {
		return nil, err
	}
	raw, err := records.GetRunReportAnnotations(strings.TrimSpace(testID), normalizeReportProfileID(profile))
	if err != nil {
		return nil, err
	}
	ann, err := decodeStoredReportAnnotations(raw)
	if err != nil || ann == nil {
		return nil, err
	}
	if ann.SectionComments == nil {
		ann.SectionComments = map[string]string{}
	}
	return ann, nil
}

// decodeStoredReportAnnotations decodes a stored commentary document, or
// returns nil for an empty one.
func decodeStoredReportAnnotations(raw string) (*ReportAnnotations, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if len(raw) > reportAnnotationsMaxStoredBytes {
		return nil, fmt.Errorf("stored report annotations exceed %d bytes", reportAnnotationsMaxStoredBytes)
	}
	stored := storedReportAnnotations{ReportAnnotations: &ReportAnnotations{}}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, fmt.Errorf("decode report annotations: %w", err)
	}
	if stored.SchemaVersion != reportAnnotationsSchemaVersion {
		return nil, fmt.Errorf("unsupported report annotations schema version %d", stored.SchemaVersion)
	}
	return stored.ReportAnnotations, nil
}

func reportAnnotationsRecord(ann *ReportAnnotations, payload []byte) storage.RunReportRecord {
	return storage.RunReportRecord{
		TestID:      strings.TrimSpace(ann.TestID),
		Profile:     normalizeReportProfileID(ann.Profile),
		PayloadJSON: string(payload),
	}
}

func validateReportAnnotationsRequest(profile string, req *reportAnnotationsRequest) error {
	if req == nil {
		return fmt.Errorf("report annotations are required")
	}
	for label, value := range map[string]string{
		"title": req.Title, "prepared_by": req.PreparedBy,
		"executive_narrative": req.ExecutiveNarrative,
		"verdict_override":    req.VerdictOverride,
		"verdict_explanation": req.VerdictExplanation,
	} {
		limit := reportAnnotationsMaxNarrative
		switch label {
		case "title":
			limit = reportAnnotationsMaxTitleBytes
		case "prepared_by", "verdict_override":
			limit = reportAnnotationsMaxNameBytes
		case "verdict_explanation":
			limit = reportAnnotationsMaxFindingText
		}
		if len(value) > limit {
			return fmt.Errorf("%s exceeds %d bytes", label, limit)
		}
	}
	allowedSections := make(map[string]struct{})
	for _, section := range reportCommentarySectionOrder(profile) {
		allowedSections[section.ID] = struct{}{}
	}
	for key, value := range req.SectionComments {
		if _, ok := allowedSections[key]; !ok {
			return fmt.Errorf("unknown report section %q for profile %q", key, normalizeReportProfileID(profile))
		}
		if len(value) > reportAnnotationsMaxComment {
			return fmt.Errorf("section %q exceeds %d bytes", key, reportAnnotationsMaxComment)
		}
		// The placeholder is how older defaults marked an empty comment, and
		// a read treats it as one: saved, it would show the generated text
		// instead, so it is refused rather than reported saved.
		if strings.TrimSpace(value) == reportNotProvided {
			return fmt.Errorf("section %q: %q is the placeholder for an empty comment; leave the comment empty or write the comment", key, reportNotProvided)
		}
	}
	if population := strings.TrimSpace(req.NarrativePopulation); population != "" && !validReportPopulation(population) {
		return fmt.Errorf("invalid narrative_population")
	}
	if len(req.Findings) > reportAnnotationsMaxFindings {
		return fmt.Errorf("findings exceeds limit of %d", reportAnnotationsMaxFindings)
	}
	for index, finding := range req.Findings {
		for label, value := range map[string]string{
			"id": finding.ID, "title": finding.Title, "severity": finding.Severity,
			"observed": finding.Observed, "evidence": finding.Evidence,
			"root_cause": finding.RootCause, "impact": finding.Impact,
		} {
			limit := reportAnnotationsMaxFindingText
			if label == "id" || label == "severity" {
				limit = reportAnnotationsMaxNameBytes
			} else if label == "title" {
				limit = reportAnnotationsMaxTitleBytes
			}
			if len(value) > limit {
				return fmt.Errorf("findings[%d].%s exceeds %d bytes", index, label, limit)
			}
		}
	}
	return validateReportGeneratedBasis(profile, req.GeneratedBasis)
}

// validateReportVerdict checks the verdict fields alone, by the limits a
// full commentary save applies to them.
func validateReportVerdict(override, explanation string) error {
	if len(override) > reportAnnotationsMaxNameBytes {
		return fmt.Errorf("verdict_override exceeds %d bytes", reportAnnotationsMaxNameBytes)
	}
	if len(explanation) > reportAnnotationsMaxFindingText {
		return fmt.Errorf("verdict_explanation exceeds %d bytes", reportAnnotationsMaxFindingText)
	}
	return nil
}

// saveReportAnnotations persists the annotations as JSON keyed by test+profile.
func saveReportAnnotations(store storage.Store, ann *ReportAnnotations) error {
	if store == nil {
		return fmt.Errorf("storage backend unavailable")
	}
	if ann == nil {
		return fmt.Errorf("nil annotations")
	}
	records, err := reportRecordStore(store)
	if err != nil {
		return err
	}
	data, err := marshalReportAnnotations(ann)
	if err != nil {
		return err
	}
	return records.SaveRunReportAnnotations(reportAnnotationsRecord(ann, data))
}

// saveReportAnnotationsIfUnchanged protects the full-document editor from
// overwriting commentary saved by another browser between load and save. The
// annotations timestamp is the user-visible revision while the exact stored
// JSON is the durable CAS witness used across controller replicas.
func saveReportAnnotationsIfUnchanged(store storage.Store, ann *ReportAnnotations, expectedUpdatedAt time.Time) (bool, error) {
	if store == nil {
		return false, fmt.Errorf("storage backend unavailable")
	}
	if ann == nil {
		return false, fmt.Errorf("nil annotations")
	}
	records, err := reportRecordStore(store)
	if err != nil {
		return false, err
	}
	data, err := marshalReportAnnotations(ann)
	if err != nil {
		return false, err
	}
	record := reportAnnotationsRecord(ann, data)
	currentRaw, err := records.GetRunReportAnnotations(record.TestID, record.Profile)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(currentRaw) == "" {
		if !expectedUpdatedAt.IsZero() {
			return false, nil
		}
	} else {
		current, err := decodeStoredReportAnnotations(currentRaw)
		if err != nil {
			return false, fmt.Errorf("decode current report annotations: %w", err)
		}
		if expectedUpdatedAt.IsZero() || !current.UpdatedAt.Equal(expectedUpdatedAt) {
			return false, nil
		}
	}
	return records.CompareAndSwapRunReportAnnotations(record, currentRaw)
}

// reportAnnotationsRevisionMatches reports whether the stored commentary
// (nil when none is stored) is at the expected revision, by the rule
// saveReportAnnotationsIfUnchanged applies before it writes.
func reportAnnotationsRevisionMatches(current *ReportAnnotations, expectedUpdatedAt time.Time) bool {
	if current == nil {
		return expectedUpdatedAt.IsZero()
	}
	return !expectedUpdatedAt.IsZero() && current.UpdatedAt.Equal(expectedUpdatedAt)
}

// reportCommentaryEqual reports whether two stored commentary documents of a
// profile say the same thing, apart from the revision, its author and the
// verdict (which is stored once per run and overlaid on every read). nil is
// the empty document a read seeds with generated text. Differences a read
// does not show count as equal, so a row saved by older code is not rewritten
// by a save that changes nothing: an empty, whitespace-only or "Not provided"
// section comment is the same as an absent one (a read seeds each with
// generated text), text is compared trimmed, findings are compared as
// normalized for storage, and a population recorded for an empty narrative,
// or for the audit narrative (which states none), is ignored.
func reportCommentaryEqual(profile string, a, b *ReportAnnotations) bool {
	return reportCommentaryContentKey(profile, a) == reportCommentaryContentKey(profile, b)
}

func reportCommentaryContentKey(profile string, ann *ReportAnnotations) string {
	if ann == nil {
		ann = &ReportAnnotations{}
	}
	comments := make(map[string]string, len(ann.SectionComments))
	for id, text := range ann.SectionComments {
		if text = strings.TrimSpace(text); text != "" && text != reportNotProvided {
			comments[id] = text
		}
	}
	var findings []ReportFinding
	if len(ann.Findings) > 0 {
		findings = normalizeReportFindings(append([]ReportFinding(nil), ann.Findings...))
	}
	narrative := strings.TrimSpace(ann.ExecutiveNarrative)
	population, populationVersion := ann.NarrativePopulation, ann.NarrativePopulationVersion
	if narrative == "" || normalizeReportProfileID(profile) == "audit" {
		population, populationVersion = "", 0
	}
	data, err := json.Marshal(struct {
		Title                      string
		PreparedBy                 string
		ExecutiveNarrative         string
		NarrativePopulation        string
		NarrativePopulationVersion int
		SectionComments            map[string]string
		Findings                   []ReportFinding
	}{
		strings.TrimSpace(ann.Title), strings.TrimSpace(ann.PreparedBy), narrative,
		population, populationVersion, comments, findings,
	})
	if err != nil {
		// Never equal: the caller writes, as it did before this check.
		return fmt.Sprintf("unencodable:%p", ann)
	}
	return string(data)
}

func marshalReportAnnotations(ann *ReportAnnotations) ([]byte, error) {
	data, err := json.Marshal(storedReportAnnotations{SchemaVersion: reportAnnotationsSchemaVersion, ReportAnnotations: ann})
	if err != nil {
		return nil, fmt.Errorf("encode report annotations: %w", err)
	}
	if len(data) > reportAnnotationsMaxStoredBytes {
		return nil, fmt.Errorf("%w of %d bytes", errReportAnnotationsTooLarge, reportAnnotationsMaxStoredBytes)
	}
	return data, nil
}

// resolveReportAnnotations returns the saved annotations when present, otherwise
// freshly generated defaults seeded from the report data. The result always has
// a populated SectionComments map covering reportCommentarySectionOrder so the
// composer and renderer have a stable shape to work with.
func resolveReportAnnotations(store storage.Store, report *RunArchiveReport, testID, profile string) (*ReportAnnotations, error) {
	ann, _, err := resolveReportAnnotationsWithBasis(store, report, testID, profile)
	return ann, err
}

// resolveReportAnnotationsWithBasis is resolveReportAnnotations plus the
// generated basis of what it shows: a digest of each field it filled with
// generated text (see reportGeneratedBasis).
func resolveReportAnnotationsWithBasis(store storage.Store, report *RunArchiveReport, testID, profile string) (*ReportAnnotations, *reportGeneratedBasis, error) {
	ann, basis, err := resolveProfileReportAnnotations(store, report, testID, profile)
	if err != nil {
		return nil, nil, err
	}
	verdict, err := loadRunReportVerdict(store, testID)
	if err != nil {
		return nil, nil, err
	}
	applyRunReportVerdict(ann, verdict)
	return ann, basis, nil
}

func resolveProfileReportAnnotations(store storage.Store, report *RunArchiveReport, testID, profile string) (*ReportAnnotations, *reportGeneratedBasis, error) {
	saved, err := loadReportAnnotations(store, testID, profile)
	if err != nil {
		return nil, nil, err
	}
	defaults := defaultReportAnnotations(report, testID, profile)
	basis := newReportGeneratedBasis()
	if saved == nil {
		basis.addTitle(testID, profile, defaults.Title)
		basis.addNarrative(testID, profile, defaults.NarrativePopulation, defaults.ExecutiveNarrative)
		for id, text := range defaults.SectionComments {
			basis.addSection(testID, profile, id, text)
		}
		return defaults, basis, nil
	}
	// Backfill any sections the analyst has not yet touched so newly added
	// sections still render with generated starter text.
	if saved.SectionComments == nil {
		saved.SectionComments = map[string]string{}
	}
	for id, text := range defaults.SectionComments {
		// Earlier defaults stored the placeholder "Not provided" as text;
		// it reads as content in an export, so it counts as empty.
		if current := strings.TrimSpace(saved.SectionComments[id]); current == "" || current == reportNotProvided {
			saved.SectionComments[id] = text
			basis.addSection(testID, profile, id, text)
		}
	}
	if strings.TrimSpace(saved.Title) == "" {
		saved.Title = defaults.Title
		basis.addTitle(testID, profile, defaults.Title)
	}
	// A saved narrative keeps the population it was written for; a
	// generated one states the requested population. A narrative saved
	// before populations were recorded was edited from the run's default.
	switch {
	case strings.TrimSpace(saved.ExecutiveNarrative) == "":
		saved.ExecutiveNarrative = defaults.ExecutiveNarrative
		saved.NarrativePopulation = defaults.NarrativePopulation
		basis.addNarrative(testID, profile, defaults.NarrativePopulation, defaults.ExecutiveNarrative)
	case normalizeReportProfileID(profile) == "audit":
		saved.NarrativePopulation = ""
	case saved.NarrativePopulation == "":
		saved.NarrativePopulation = reportLegacyDefaultPopulation(report)
	}
	saved.TestID = testID
	saved.Profile = normalizeReportProfileID(profile)
	return saved, basis, nil
}

// defaultReportAnnotations seeds sensible starter text from the report so a
// freshly generated report reads well before the analyst edits anything.
func defaultReportAnnotations(report *RunArchiveReport, testID, profile string) *ReportAnnotations {
	profileID := normalizeReportProfileID(profile)
	label := profileID
	if p, ok := lookupRunArchiveReportProfile(profileID); ok {
		label = p.Label
	}

	testName := reportRunName(report)
	if report != nil && report.Manifest != nil {
		if strings.TrimSpace(report.Manifest.TestName) != "" {
			testName = report.Manifest.TestName
		}
	}

	ann := &ReportAnnotations{
		TestID:          testID,
		Profile:         profileID,
		Title:           fmt.Sprintf("%s — %s report", testName, label),
		SectionComments: map[string]string{},
	}

	if report == nil {
		ann.ExecutiveNarrative = "No archived run evidence was available to summarize this test."
		for _, section := range reportCommentarySectionOrder(profileID) {
			ann.SectionComments[section.ID] = ""
		}
		return ann
	}

	ov := report.Overview
	// Narrative numbers come from the same population as the on-screen KPIs:
	// report.SelectedPopulation when the caller set one, else the default.
	headline := reportHeadline(report)
	verdict := "has not been assessed against acceptance criteria"
	assessment := deriveReportVerdict(report)
	if assessment.Status == reportVerdictPass {
		verdict = "met its evaluated acceptance criteria"
	}
	if assessment.Status == reportVerdictConditional {
		verdict = "requires further evidence before acceptance"
	}
	if assessment.Status == reportVerdictFail {
		verdict = "breached one or more SLA targets"
	}
	switch profileID {
	case "executive":
		ann.NarrativePopulation = headline.PopulationKey()
		ann.ExecutiveNarrative = fmt.Sprintf(
			"This run reached %s active VUsers, peaked at %.1f attempts/s, recorded a %s error rate (%s), and %s.",
			formatReportCount(ov.PeakActiveVUsers), headline.PeakTPS, formatReportPercentage(headline.ErrorPct), headline.Label, verdict,
		)
		ann.SectionComments["decision"] = ""
		ann.SectionComments["business_impact"] = fmt.Sprintf("%s: %s error rate and %s average response time.", headline.Label, formatReportPercentage(headline.ErrorPct), formatReportMs(headline.AvgResponseMs))
		ann.SectionComments["sla"] = deriveReportVerdict(report).Explanation
		ann.SectionComments["risks"] = defaultRiskComment(report)
		ann.SectionComments["recommendations"] = ""
	case "audit":
		ann.ExecutiveNarrative = fmt.Sprintf(
			"Audit package for %s. The run archived %s, %s and %s; evidence coverage is %.0f%% (%s).",
			testName, reportCountNoun(ov.Transactions, "archive record", "archive records"), reportCountNoun(ov.ResourceSamples, "resource sample", "resource samples"), reportCountNoun(ov.IntervalSummaries, "interval summary record", "interval summary records"), report.Completeness.ScorePct, reportTokenLabel(report.Completeness.Status),
		)
		ann.SectionComments["audit_scope"] = ""
		ann.SectionComments["exceptions"] = ""
		ann.SectionComments["evidence_notes"] = deriveReportVerdict(report).Explanation
		ann.SectionComments["integrity_notes"] = fmt.Sprintf("Evidence coverage scored %.0f%% with %s.", report.Completeness.ScorePct, reportCountNoun(int64(len(report.Completeness.Findings)), "coverage finding", "coverage findings"))
		ann.SectionComments["approvals"] = ""
	default:
		ann.NarrativePopulation = headline.PopulationKey()
		ann.ExecutiveNarrative = fmt.Sprintf(
			"This run captured %s. %s peaked at %.1f attempts/s with a %s error rate and a %s average response time, reaching %s active VUsers. The test %s.",
			reportCountNoun(ov.Transactions, "archive record", "archive records"), headline.Label, headline.PeakTPS, formatReportPercentage(headline.ErrorPct), formatReportMs(headline.AvgResponseMs), formatReportCount(ov.PeakActiveVUsers), verdict,
		)
		// The narrative already states the record count and error rate.
		ann.SectionComments["overview"] = ""
		ann.SectionComments["performance"] = fmt.Sprintf("Throughput peaked at %.1f attempts/s and response time ranged from %.1f ms to %.1f ms (avg %s; %s).", headline.PeakTPS, headline.MinResponseMs, headline.MaxResponseMs, formatReportMs(headline.AvgResponseMs), headline.Label)
		ann.SectionComments["sla"] = deriveReportVerdict(report).Explanation
		ann.SectionComments["bottlenecks"] = ""
		ann.SectionComments["errors"] = defaultRiskComment(report)
		ann.SectionComments["recommendations"] = ""
	}

	return ann
}

// reportDefaultPopulation is the population the run's headline uses when no
// population is requested ("script" for script transactions), or ""
// without populations.
func reportDefaultPopulation(report *RunArchiveReport) string {
	if report == nil {
		return ""
	}
	unselected := *report
	unselected.SelectedPopulation = ""
	headline := reportHeadline(&unselected)
	if headline.Population == "" {
		return ""
	}
	return headline.Key
}

// reportNarrativePopulationVersion is the meaning a narrative's recorded
// population has: 2 since EX5 ("transaction" is every row as recorded).
const reportNarrativePopulationVersion = 2

// reportLegacyDefaultPopulation is the population a narrative saved without
// one was written for: the default before EX5, the first of requests, named
// transactions and unclassified records that counted something.
func reportLegacyDefaultPopulation(report *RunArchiveReport) string {
	if report == nil || report.MetricPopulations == nil {
		return ""
	}
	for _, key := range []string{"action", "transaction", "unknown"} {
		if report.MetricPopulations[key].Transactions > 0 {
			return key
		}
	}
	return ""
}

// generatedReportAnnotations is the generated commentary for the run's
// default population and for each population a page can request.
func generatedReportAnnotations(report *RunArchiveReport, testID, profile string) []*ReportAnnotations {
	if report == nil {
		return []*ReportAnnotations{defaultReportAnnotations(nil, testID, profile)}
	}
	var out []*ReportAnnotations
	for _, population := range []string{"", "action", "transaction", reportKPIPopulationScript, "unknown"} {
		selected := *report
		selected.SelectedPopulation = population
		out = append(out, defaultReportAnnotations(&selected, testID, profile))
	}
	return out
}

// matchGeneratedNarrative returns the generated commentary whose narrative
// is the given text, or nil when the text is empty or was written by hand.
func matchGeneratedNarrative(narrative string, generated []*ReportAnnotations) *ReportAnnotations {
	if narrative == "" {
		return nil
	}
	for _, g := range generated {
		if strings.TrimSpace(g.ExecutiveNarrative) == narrative {
			return g
		}
	}
	return nil
}

// isGeneratedSectionComment reports whether a section comment is generated
// text for that section, unedited.
func isGeneratedSectionComment(id, text string, generated []*ReportAnnotations) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	for _, g := range generated {
		if strings.TrimSpace(g.SectionComments[id]) == text {
			return true
		}
	}
	return false
}

// isGeneratedReportTitle reports whether a title is the generated title,
// unedited.
func isGeneratedReportTitle(title string, generated []*ReportAnnotations) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return false
	}
	for _, g := range generated {
		if strings.TrimSpace(g.Title) == title {
			return true
		}
	}
	return false
}

// reportNotProvided is the placeholder older default commentary stored.
const reportNotProvided = "Not provided"

// reportCountNoun states a count with its noun in the right number:
// "1 archive record", "15,940 archive records".
func reportCountNoun(n int64, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return formatReportCount(n) + " " + plural
}

func defaultSLAComment(slaBreached bool, slaDetails []string) string {
	if slaBreached && len(slaDetails) > 0 {
		return "SLA breached: " + strings.Join(slaDetails, "; ") + "."
	}
	if slaBreached {
		return "One or more SLA targets were breached during the run."
	}
	return "All configured SLA targets were met."
}

func defaultRiskComment(report *RunArchiveReport) string {
	if report == nil {
		return "Run evidence is unavailable; performance risk cannot be assessed."
	}
	var risks []string
	for _, finding := range report.Completeness.Findings {
		if finding.Severity == "critical" || finding.Severity == "high" || finding.Severity == "warning" {
			risks = append(risks, finding.Message)
		}
	}
	if report.Manifest == nil || report.Manifest.TerminationReason == "" || report.Manifest.Provenance.StartedAt == nil || archiveExecutionCompletedAt(report.Manifest).IsZero() {
		risks = append(risks, "Run timing or termination evidence is incomplete; completion of the planned workload is unverified.")
	}
	if report.Manifest != nil && report.Manifest.Provenance.TotalVUsers > 0 && report.Overview.PeakActiveVUsers < int64(report.Manifest.Provenance.TotalVUsers) {
		planned := report.Manifest.Provenance.TotalVUsers
		risks = append(risks, fmt.Sprintf("Observed peak load was %d of %d planned VUsers; workload coverage needs review.", report.Overview.PeakActiveVUsers, planned))
	}
	if report.Overview.Transactions < 100 {
		risks = append(risks, fmt.Sprintf("Only %d archive records were captured; this small sample does not establish representative performance.", report.Overview.Transactions))
	}
	if len(report.ErrorPatterns) > 0 {
		top := report.ErrorPatterns[0]
		risks = append(risks, fmt.Sprintf("%s observed; the most frequent was %q (%s).", reportCountNoun(int64(len(report.ErrorPatterns)), "distinct error pattern was", "distinct error patterns were"), top.Sample, reportCountNoun(top.Count, "occurrence", "occurrences")))
	} else {
		risks = append(risks, "No significant error patterns were recorded during the run. Absence of recorded errors does not establish low risk.")
	}
	return strings.Join(risks, " ")
}
