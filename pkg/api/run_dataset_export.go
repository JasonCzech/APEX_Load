package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	runDatasetFileName      = "run_dataset.json"
	runDatasetFormat        = "apexload.run_dataset"
	runDatasetSchemaVersion = 1
)

// RunDatasetEnvelope is the top-level portable dataset document bundled inside
// an exported run dataset ZIP (`run_dataset.json`) alongside the sanitized run
// archive artifacts.
type RunDatasetEnvelope struct {
	Format                  string                             `json:"format"`
	SchemaVersion           int                                `json:"schema_version"`
	ExportedAt              time.Time                          `json:"exported_at"`
	IncludeHAR              bool                               `json:"include_har,omitempty"`
	Source                  RunDatasetSource                   `json:"source"`
	Test                    *ManagedTest                       `json:"test"`
	InitialProvenance       *RunArchiveProvenance              `json:"initial_provenance,omitempty"`
	History                 []LiveMetrics                      `json:"history,omitempty"`
	Notes                   []*storage.TestNote                `json:"notes,omitempty"`
	ReportAnnotations       map[string]*ReportAnnotations      `json:"report_annotations,omitempty"`
	ReportVerdict           *runReportVerdict                  `json:"report_verdict,omitempty"`
	RunAnnotations          *storage.RunAnnotationSet          `json:"run_annotations,omitempty"`
	GrafanaSnapshot         *RunDatasetGrafanaSnapshot         `json:"grafana_snapshot,omitempty"`
	RCAAnalyses             []RunDatasetRCAEntry               `json:"rca_analyses,omitempty"`
	TelemetryPolicySegments []storage.TelemetryPolicySegment   `json:"telemetry_policy_segments,omitempty"`
	ThresholdEvaluation     *storage.ThresholdEvaluationRecord `json:"threshold_evaluation,omitempty"`
	ThresholdIncidents      []storage.ThresholdIncident        `json:"threshold_incidents,omitempty"`
}

// RunDatasetSource captures human-readable origin metadata for a portable run
// dataset export so receiving instances can display where the run originated.
type RunDatasetSource struct {
	TestID          string `json:"test_id,omitempty"`
	RefKey          string `json:"ref_key,omitempty"`
	TestName        string `json:"test_name,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	ProjectName     string `json:"project_name,omitempty"`
	DomainID        string `json:"domain_id,omitempty"`
	DomainName      string `json:"domain_name,omitempty"`
	ApplicationID   string `json:"application_id,omitempty"`
	ApplicationName string `json:"application_name,omitempty"`
	ReleaseID       string `json:"release_id,omitempty"`
	ReleaseName     string `json:"release_name,omitempty"`
	InstanceVersion string `json:"instance_version,omitempty"`
}

// RunDatasetGrafanaSnapshot stores a portable copy of the run's Grafana
// dashboard snapshot without database-local foreign keys.
type RunDatasetGrafanaSnapshot struct {
	CapturedAt time.Time       `json:"captured_at"`
	Payload    json.RawMessage `json:"payload"`
}

// RunDatasetRCAEntry preserves a completed root-cause analysis and its
// critiques in a portable dataset export.
type RunDatasetRCAEntry struct {
	Origin         string                  `json:"origin,omitempty"`
	InputDigest    string                  `json:"input_digest"`
	ArchiveCurrent bool                    `json:"archive_current,omitempty"`
	CreatedAt      time.Time               `json:"created_at"`
	CompletedAt    *time.Time              `json:"completed_at,omitempty"`
	Payload        json.RawMessage         `json:"payload"`
	Critiques      []RunDatasetRCACritique `json:"critiques,omitempty"`
	Verdicts       []RunDatasetRCAVerdict  `json:"verdicts,omitempty"`
}

// RunDatasetRCAVerdict preserves what an analyst said of an exported RCA
// analysis, those superseded included.
type RunDatasetRCAVerdict struct {
	CreatedAt time.Time `json:"created_at"`
	// CreatedBy tells the authors in one export apart, and is no account.
	CreatedBy       string     `json:"created_by"`
	AuthorKind      string     `json:"author_kind,omitempty"`
	AuthorName      string     `json:"author_name,omitempty"`
	HypothesisID    string     `json:"hypothesis_id,omitempty"`
	CauseKey        string     `json:"cause_key,omitempty"`
	CauseLocus      string     `json:"cause_locus,omitempty"`
	Signature       string     `json:"signature,omitempty"`
	Place           string     `json:"place,omitempty"`
	Verdict         string     `json:"verdict"`
	ActualSignature string     `json:"actual_signature,omitempty"`
	ActualCause     string     `json:"actual_cause,omitempty"`
	FaultStart      *time.Time `json:"fault_start,omitempty"`
	FaultEnd        *time.Time `json:"fault_end,omitempty"`
	Note            string     `json:"note,omitempty"`
	SupersededAt    *time.Time `json:"superseded_at,omitempty"`
}

// RunDatasetRCACritique preserves a critique attached to an exported RCA
// analysis.
type RunDatasetRCACritique struct {
	CreatedAt time.Time       `json:"created_at"`
	CreatedBy string          `json:"created_by,omitempty"`
	Payload   json.RawMessage `json:"payload"`
}

// RunDatasetImportResponse is returned by POST /api/v1/tests/import.
type RunDatasetImportResponse struct {
	Test         *ManagedTest                `json:"test"`
	ImportedFrom *RunArchiveImportProvenance `json:"imported_from,omitempty"`
	Warnings     []string                    `json:"warnings,omitempty"`
}

type runDatasetThresholdStore interface {
	GetThresholdEvaluation(testID string) (*storage.ThresholdEvaluationRecord, error)
	ListThresholdIncidentsForTest(projectID, testID string) ([]storage.ThresholdIncident, error)
	RestoreThresholdEvaluationAndIncidents(projectID, testID, testName string, eval *storage.ThresholdEvaluationRecord, incidents []storage.ThresholdIncident) error
}

type runDatasetRCAStore interface {
	CompletedRCAAnalyses(project, test string) ([]*storage.RCAAnalysis, error)
	ListRCACritiques(project, test, analysis string) ([]storage.RCACritique, error)
	ImportCompletedRCAAnalysis(analysis *storage.RCAAnalysis, critiques []storage.RCACritique) error
}

type runDatasetTelemetrySegmentRestoreStore interface {
	RestoreTelemetryPolicySegments(testID string, segments []storage.TelemetryPolicySegment) error
}

type runArchiveWithoutAutoPublishStore interface {
	SaveRunArchiveWithoutAutoPublish(record *storage.RunArchiveRecord) error
}

func (s *Server) handleExportRunDataset(w http.ResponseWriter, r *http.Request) {
	clearArchiveWriteDeadline(w)
	prepCtx, cancelPrep := context.WithTimeout(r.Context(), configuredArchiveMaterializationTimeout())
	defer cancelPrep()

	id := r.PathValue("id")
	archives := s.archiveDomainService()
	test, ok := archives.GetTest(id)
	if !ok || test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if !isTerminalTestStatus(test.Status) {
		writeError(w, http.StatusConflict, "test run has not completed yet")
		return
	}
	record, ok := archives.GetRunArchiveContext(prepCtx, test.ID)
	if !ok || record == nil {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}

	includeHAR := false
	switch r.URL.Query().Get("include") {
	case "":
	case "har":
		if !s.canDownloadBrowserHAR(r, test.ProjectID) {
			writeError(w, http.StatusForbidden, "browser HAR downloads require editor access to the project")
			return
		}
		includeHAR = true
	default:
		writeError(w, http.StatusBadRequest, "include must be har")
		return
	}

	lease, err := acquireArchiveMaterialized(prepCtx, record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to materialize archive: "+err.Error())
		return
	}
	defer lease.Release()

	manifest, err := archives.GetRunArchiveManifest(test.ID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	plan, err := s.archiveReadCaches().buildSanitizedRunArchivePlanWith(prepCtx, record, manifest, includeHAR)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to prepare safe archive dataset: "+err.Error())
		return
	}

	manifestSHA := strings.TrimPrefix(strings.TrimSpace(record.ManifestSHA256), "sha256:")
	if rawManifest, ok := plan.replacements[runArchiveManifestFileName]; ok && len(rawManifest) > 0 {
		manifestSHA = sha256BytesHex(rawManifest)
	}
	envelope := s.buildRunDatasetEnvelope(prepCtx, test, record, plan.manifest, manifestSHA, includeHAR)
	envelopeBytes, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode run dataset envelope: "+err.Error())
		return
	}

	staged, err := stageArchiveDownload(prepCtx, func(destination io.Writer) error {
		return zipDirectoryContextWithSanitizersAndExtras(
			prepCtx,
			record.ArchivePath,
			destination,
			plan.replacements,
			plan.stream,
			plan.omit,
			map[string][]byte{runDatasetFileName: envelopeBytes},
		)
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build dataset bundle: "+err.Error())
		return
	}
	defer removeStagedArchiveDownload(staged)

	baseName := sanitizeFilename(test.Name)
	idSuffix := firstNonEmpty(sanitizeFilename(test.RefKey), sanitizeFilename(test.ID))
	filename := fmt.Sprintf("apexload-dataset-%s-%s.zip", baseName, idSuffix)
	if baseName == "" || baseName == "archive" && strings.TrimSpace(test.Name) == "" {
		filename = fmt.Sprintf("apexload-dataset-%s.zip", idSuffix)
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	w.Header().Set("Cache-Control", "no-store")
	if includeHAR {
		w.Header().Add("Vary", "Cookie, Authorization")
	}
	s.recordAuditEvent(r, "test.dataset.export", "success", "test", test.ID, normalizeProjectID(test.ProjectID), map[string]any{
		"include_har": includeHAR,
		"test_name":   test.Name,
		"ref_key":     test.RefKey,
	})
	clearArchiveWriteDeadline(w)
	modTime := record.CompletedAt.UTC()
	if modTime.IsZero() {
		modTime = time.Now().UTC()
	}
	http.ServeContent(w, r, filename, modTime, staged.File)
}

func (s *Server) buildRunDatasetEnvelope(ctx context.Context, test *ManagedTest, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, manifestSHA string, includeHAR bool) *RunDatasetEnvelope {
	projectID := normalizeProjectID(test.ProjectID)
	exportedTest := maskManagedTestWithOptions(test, managedTestMaskOptions{
		IncludeHistory:   false,
		IncludeSparkline: true,
	})
	if exportedTest != nil {
		exportedTest.Archive = portableLibraryArchiveRecord(record, manifestSHA)
		if exportedTest.Archive != nil {
			exportedTest.Archive.ArchivePath = ""
			exportedTest.Archive.ManifestPath = ""
			exportedTest.Archive.ArchiveURI = ""
			exportedTest.Archive.ManifestURI = ""
		}
		exportedTest.MaterializationKey = ""
		exportedTest.ScenarioID = ""
		exportedTest.ScenarioAutoAssigned = false
		exportedTest.ScriptID = ""
		exportedTest.FolderID = nil
		exportedTest.DataPools = nil
		exportedTest.TimeslotID = nil
		exportedTest.BaselinePinned = false
		exportedTest.BaselinePinnedAt = nil
		exportedTest.ComparisonBaseline = nil
		exportedTest.ExecutionPlan = nil
		exportedTest.ExecutionPlanApproval = nil
		exportedTest.StartAuthorization = nil
		exportedTest.MonitorBindings = nil
		exportedTest.MonitorWarnings = nil
		exportedTest.AnalysisPolicySelections = nil
		exportedTest.TelemetryAcceptancePolicyID = ""
		exportedTest.TelemetryBudgetPolicyID = ""
		exportedTest.Activity = nil
		exportedTest.CreatedBySubject = ""
		exportedTest.CreatedByDisplayName = ""
		exportedTest.StartedBySubject = ""
		exportedTest.StartedByDisplayName = ""
		exportedTest.StoppedBySubject = ""
		exportedTest.StoppedByDisplayName = ""
		for i := range exportedTest.Groups {
			exportedTest.Groups[i].ScriptID = ""
		}
	}

	var initialProvenance *RunArchiveProvenance
	if test.initialArchiveProvenance != nil {
		masked := maskRunArchiveProvenance(*test.initialArchiveProvenance)
		masked.ExecutionGeneration = 0
		masked.CreatedBySubject = ""
		masked.CreatedByDisplayName = ""
		masked.StartedBySubject = ""
		masked.StartedByDisplayName = ""
		masked.StoppedBySubject = ""
		masked.StoppedByDisplayName = ""
		for i := range masked.Groups {
			masked.Groups[i].ScriptID = ""
		}
		initialProvenance = &masked
	}

	info := buildinfo.Get()
	instanceVersion := firstNonEmpty(strings.TrimSpace(info.DisplayVersion), strings.TrimSpace(info.Version))
	source := RunDatasetSource{
		TestID:          test.ID,
		RefKey:          test.RefKey,
		TestName:        test.Name,
		ProjectID:       projectID,
		ApplicationID:   test.ApplicationID,
		ReleaseID:       test.ReleaseID,
		InstanceVersion: instanceVersion,
	}
	if s.store != nil {
		if project, err := s.store.GetProject(projectID); err == nil && project != nil {
			source.ProjectName = project.Name
			source.DomainID = normalizeDomainID(project.DomainID)
			if source.DomainID != "" {
				if domain, err := s.store.GetDomain(source.DomainID); err == nil && domain != nil {
					source.DomainName = domain.Name
				}
			}
		}
		if strings.TrimSpace(test.ApplicationID) != "" {
			if app, err := s.store.GetApplication(test.ApplicationID); err == nil && app != nil {
				source.ApplicationName = app.Name
			}
		}
		if strings.TrimSpace(test.ReleaseID) != "" {
			if _, releaseName, _, err := s.releaseContext(test.ReleaseID); err == nil {
				source.ReleaseName = releaseName
			}
		}
	}

	envelope := &RunDatasetEnvelope{
		Format:            runDatasetFormat,
		SchemaVersion:     runDatasetSchemaVersion,
		ExportedAt:        time.Now().UTC(),
		IncludeHAR:        includeHAR,
		Source:            source,
		Test:              exportedTest,
		InitialProvenance: initialProvenance,
		History:           s.loadExportDatasetHistory(test),
	}

	if s.store != nil {
		if notes, err := s.store.ListTestNotes(test.ID); err == nil && len(notes) > 0 {
			envelope.Notes = notes
		}
		reportAnnotations := map[string]*ReportAnnotations{}
		for _, profile := range []string{"executive", "engineer", "audit"} {
			ann, err := loadReportAnnotations(s.store, test.ID, profile)
			if err == nil && ann != nil {
				reportAnnotations[profile] = ann
			}
		}
		if len(reportAnnotations) > 0 {
			envelope.ReportAnnotations = reportAnnotations
		}
		if verdict, err := loadRunReportVerdict(s.store, test.ID); err == nil && verdict != nil {
			envelope.ReportVerdict = verdict
		}
		if annStore, ok := s.store.(storage.RunAnnotationStore); ok {
			if set, err := annStore.GetRunAnnotations(projectID, test.ID); err == nil && len(set.Annotations) > 0 {
				envelope.RunAnnotations = &set
			}
		}
		if snapshot, err := s.store.GetGrafanaDashboardSnapshot(test.ID, projectID); err == nil && snapshot != nil && len(snapshot.Payload) > 0 {
			envelope.GrafanaSnapshot = &RunDatasetGrafanaSnapshot{
				CapturedAt: snapshot.CapturedAt.UTC(),
				Payload:    append(json.RawMessage(nil), snapshot.Payload...),
			}
		}
		if rcaStore, ok := s.store.(runDatasetRCAStore); ok {
			if analyses, err := rcaStore.CompletedRCAAnalyses(projectID, test.ID); err == nil && len(analyses) > 0 {
				ordered := append([]*storage.RCAAnalysis(nil), analyses...)
				sort.SliceStable(ordered, func(i, j int) bool {
					return ordered[i].Revision < ordered[j].Revision
				})
				entries := make([]RunDatasetRCAEntry, 0, len(ordered))
				verdictAuthors := rcaVerdictAuthors{}
				for _, analysis := range ordered {
					if analysis == nil {
						continue
					}
					entry := RunDatasetRCAEntry{
						Origin:         analysis.Origin,
						InputDigest:    analysis.InputDigest,
						ArchiveCurrent: !s.rcaArchiveChanged(ctx, test.ID, rcaAnalysisPayloadOf(analysis)),
						CreatedAt:      analysis.CreatedAt.UTC(),
						CompletedAt:    cloneTimePtr(analysis.CompletedAt),
						Payload:        withoutRCADeviceEvidence(analysis.Payload),
					}
					if critiques, cErr := rcaStore.ListRCACritiques(projectID, test.ID, analysis.ID); cErr == nil && len(critiques) > 0 {
						entry.Critiques = make([]RunDatasetRCACritique, 0, len(critiques))
						for _, critique := range critiques {
							entry.Critiques = append(entry.Critiques, RunDatasetRCACritique{
								CreatedAt: critique.CreatedAt.UTC(),
								CreatedBy: critique.CreatedBy,
								Payload:   append(json.RawMessage(nil), critique.Payload...),
							})
						}
					}
					if verdictStore, ok := s.store.(storage.RCAVerdictStore); ok {
						if verdicts, vErr := verdictStore.ListRCAVerdicts(projectID, test.ID, analysis.ID); vErr == nil {
							for _, v := range verdicts {
								by, name := verdictAuthors.of(v.CreatedBy, v.AuthorName)
								entry.Verdicts = append(entry.Verdicts, RunDatasetRCAVerdict{CreatedAt: v.CreatedAt, CreatedBy: by, AuthorKind: v.AuthorKind, AuthorName: name,
									HypothesisID: v.Hypothesis, CauseKey: v.CauseKey, CauseLocus: v.CauseLocus, Signature: v.Signature, Place: v.Place,
									Verdict: v.Verdict, ActualSignature: v.ActualSignature, ActualCause: v.ActualCause, FaultStart: v.FaultStart, FaultEnd: v.FaultEnd, Note: v.Note, SupersededAt: v.SupersededAt})
							}
						}
					}
					entries = append(entries, entry)
				}
				if len(entries) > 0 {
					envelope.RCAAnalyses = entries
				}
			}
		}
		if segStore, ok := s.store.(storage.TelemetryPolicySegmentStore); ok {
			if segments, err := segStore.ListTelemetryPolicySegments(test.ID); err == nil && len(segments) > 0 {
				envelope.TelemetryPolicySegments = sanitizePortableTelemetryPolicySegments(segments)
			}
		}
		if threshStore, ok := s.store.(runDatasetThresholdStore); ok {
			if eval, err := threshStore.GetThresholdEvaluation(test.ID); err == nil && eval != nil {
				envelope.ThresholdEvaluation = eval
			}
			if incidents, err := threshStore.ListThresholdIncidentsForTest(projectID, test.ID); err == nil && len(incidents) > 0 {
				envelope.ThresholdIncidents = incidents
			}
		}
	}

	_ = manifest
	return envelope
}

func sanitizePortableTelemetryPolicySegments(segments []storage.TelemetryPolicySegment) []storage.TelemetryPolicySegment {
	if len(segments) == 0 {
		return nil
	}
	out := make([]storage.TelemetryPolicySegment, 0, len(segments))
	for _, seg := range segments {
		seg.TestID = ""
		seg.PolicyID = ""
		seg.RequestedBySubject = ""
		seg.RequestedByDisplayName = ""
		seg.Receipt = append(json.RawMessage(nil), seg.Receipt...)
		out = append(out, seg)
	}
	return out
}

func (s *Server) loadExportDatasetHistory(test *ManagedTest) []LiveMetrics {
	var rawPoints []any
	if s.store != nil {
		if items, err := s.store.GetHistory(test.ID); err == nil && len(items) > 0 {
			rawPoints = items
		}
	}
	if len(rawPoints) == 0 && test != nil && len(test.History) > 0 {
		points := make([]LiveMetrics, 0, len(test.History))
		for _, pt := range test.History {
			if pt != nil && !pt.Timestamp.IsZero() {
				points = append(points, *pt)
			}
		}
		sort.SliceStable(points, func(i, j int) bool {
			return points[i].Timestamp.Before(points[j].Timestamp)
		})
		return points
	}
	if len(rawPoints) == 0 {
		return nil
	}
	points := make([]LiveMetrics, 0, len(rawPoints))
	for _, item := range rawPoints {
		encoded, err := json.Marshal(item)
		if err != nil {
			continue
		}
		var point LiveMetrics
		if err := json.Unmarshal(encoded, &point); err != nil {
			continue
		}
		if point.Timestamp.IsZero() {
			continue
		}
		points = append(points, point)
	}
	sort.SliceStable(points, func(i, j int) bool {
		return points[i].Timestamp.Before(points[j].Timestamp)
	})
	return points
}
