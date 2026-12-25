package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/telemetrypolicy"
)

func buildMultipartDatasetUpload(t *testing.T, zipBytes []byte, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("WriteField(%s): %v", k, err)
		}
	}
	part, err := mw.CreateFormFile("file", "dataset.zip")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(zipBytes); err != nil {
		t.Fatalf("Write zip part: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}
	return &body, mw.FormDataContentType()
}

func doTestRequest(t *testing.T, server *Server, method, target string, body io.Reader, contentType, user, projectRoles string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if user != "" {
		req.Header.Set("X-Auth-Request-User", user)
	}
	if projectRoles != "" {
		req.Header.Set("X-APEXLoad-Project-Roles", projectRoles)
	}
	rec := httptest.NewRecorder()
	server.mux.ServeHTTP(rec, req)
	return rec
}

type datasetFixtureSeed struct {
	server    *Server
	store     *storage.SQLiteStore
	test      *ManagedTest
	archive   *storage.RunArchiveRecord
	secretVal string
	harName   string
}

func createRichRunDatasetFixture(t *testing.T) datasetFixtureSeed {
	t.Helper()
	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)

	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	now := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	if err := store.SaveDomain(&storage.Domain{
		ID:        "domain-alpha",
		Name:      "Alpha Commerce Domain",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDomain: %v", err)
	}
	if err := store.SaveApplicationRepository(&storage.ApplicationRepository{
		ID:        "repo-alpha",
		DomainID:  "domain-alpha",
		Name:      "Alpha Repository",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveApplicationRepository: %v", err)
	}
	if err := store.SaveRepositoryCategory(&storage.RepositoryCategory{
		ID:           "cat-alpha",
		DomainID:     "domain-alpha",
		RepositoryID: "repo-alpha",
		Name:         "Commerce Apps",
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatalf("SaveRepositoryCategory: %v", err)
	}
	if err := store.SaveProject(&storage.Project{
		ID:         "project-alpha",
		Name:       "Checkout Platform",
		DomainID:   "domain-alpha",
		CategoryID: "cat-alpha",
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	if err := store.SaveApplication(&storage.Application{
		ID:        "app-alpha",
		Name:      "Payments API",
		ProjectID: "project-alpha",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}
	if err := store.SaveRelease(&storage.Release{
		ID:            "rel-alpha",
		Name:          "Release 2026.11",
		ApplicationID: "app-alpha",
		ProjectID:     "project-alpha",
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatalf("SaveRelease: %v", err)
	}
	if err := store.SaveScript(&dsl.Script{
		ID:        "script-alpha",
		RefKey:    "LOC-SCR-0001-v1",
		Name:      "checkout_script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: "project-alpha",
	}); err != nil {
		t.Fatalf("SaveScript: %v", err)
	}
	if err := store.SaveScenario(&storage.Scenario{
		ID:        "scenario-alpha",
		RefKey:    "LOC-SCN-0001",
		Name:      "checkout_peak",
		ProjectID: "project-alpha",
		Duration:  "2m",
		CreatedAt: now,
		UpdatedAt: now,
	}, []storage.ScenarioScript{{ScriptID: "script-alpha", VUsers: 10}}); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}

	secretVal := "top-secret-password-987"
	startedAt := now.Add(5 * time.Second)
	endedAt := startedAt.Add(30 * time.Second)
	incarnation := "incarnation-alpha-1"
	timeslotID := "ts-alpha-1"
	testID := "11111111-1111-4111-8111-111111111111"
	vusers := 10
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{
		ID:                timeslotID,
		ProjectID:         "project-alpha",
		StartAt:           now.Add(-time.Minute),
		EndAt:             now.Add(time.Hour),
		ApprovalState:     "approved",
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: &vusers},
		CreatedAt:         now,
		UpdatedAt:         now,
	}); err != nil {
		t.Fatalf("SaveCapacityReservation: %v", err)
	}

	prov := RunArchiveProvenance{
		RunIncarnation: incarnation,
		ProjectID:      "project-alpha",
		ApplicationID:  "app-alpha",
		ReleaseID:      "rel-alpha",
		ScenarioID:     "scenario-alpha",
		RequestedAt:    now,
		StartedAt:      &startedAt,
		TotalVUsers:    10,
		Duration:       "30s",
		RuntimeSettings: &RuntimeSettingsOverride{
			HTTP: &dsl.HTTPConfig{
				DefaultHeaders: map[string]string{
					"Authorization": "Bearer " + secretVal,
				},
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "alpha",
					Password: secretVal,
				},
			},
		},
		Groups: []TestGroup{
			{
				Name:       "checkout",
				ScriptID:   "script-alpha",
				ScriptName: "checkout_script",
				VUsers:     10,
			},
		},
		TelemetryPolicy: captureTelemetryBudgetPolicy(RunArchiveExecutionSettingsSnapshot{}, true, now),
	}

	maskedInitial := maskRunArchiveProvenance(prov)
	managed := &ManagedTest{
		ID:                          testID,
		RefKey:                      "LOC-RUN-20261120-001",
		Name:                        "Alpha Peak Load Test",
		Status:                      "COMPLETE",
		ProjectID:                   "project-alpha",
		ApplicationID:               "app-alpha",
		ReleaseID:                   "rel-alpha",
		ScenarioID:                  "scenario-alpha",
		TotalVUsers:                 10,
		Duration:                    30 * time.Second,
		DurationStr:                 "30s",
		CreatedAt:                   now,
		StartedAt:                   &startedAt,
		EndedAt:                     &endedAt,
		TimeslotID:                  &timeslotID,
		BaselinePinned:              true,
		BaselinePinnedAt:            &endedAt,
		CreatedBySubject:            "user:alice-alpha",
		CreatedByDisplayName:        "Alice Perf",
		StartedBySubject:            "user:alice-alpha",
		StartedByDisplayName:        "Alice Perf",
		StoppedBySubject:            "user:alice-alpha",
		StoppedByDisplayName:        "Alice Perf",
		TelemetryAcceptancePolicyID: "foreign-accept-policy",
		TelemetryBudgetPolicyID:     "foreign-budget-policy",
		AnalysisPolicySelections: &RunAnalysisPolicySelections{
			Browser: &RunAnalysisPolicySelection{ID: "foreign-browser-policy", Revision: 1},
		},
		MonitorBindings: &storage.MonitorBindings{
			ScenarioID: "scenario-alpha",
			ProjectID:  "project-alpha",
			Revision:   1,
			Sources:    []storage.MonitorBinding{{SourceID: "mon-alpha", Required: true}},
		},
		MonitorWarnings:          []string{"foreign monitor warning"},
		RuntimeSettings:          prov.RuntimeSettings,
		Groups:                   prov.Groups,
		initialArchiveProvenance: &maskedInitial,
		LiveMetrics: &LiveMetrics{
			Timestamp:     endedAt,
			ActiveVUsers:  10,
			TotalTx:       12,
			TotalErrors:   1,
			TPS:           4.2,
			AvgResponseMs: 85,
		},
		Sparkline: []TestSparklinePoint{
			{Timestamp: startedAt, TPS: 3.5},
			{Timestamp: endedAt, TPS: 4.2},
		},
	}

	writer, err := newRunArchiveWriter(managed, prov)
	if err != nil {
		t.Fatalf("newRunArchiveWriter: %v", err)
	}
	for i := 0; i < 6; i++ {
		ts := startedAt.Add(time.Duration(i*4) * time.Second)
		if err := writer.RecordTransaction(&protocol.Result{
			StartTime:           ts,
			Group:               "checkout",
			VUserID:             i%2 + 1,
			Iteration:           int64(i/2 + 1),
			ActionName:          "SubmitOrder",
			BusinessTransaction: true,
			Duration:            time.Duration(75+i*5) * time.Millisecond,
			Success:             i != 5,
			StatusCode:          map[bool]int{true: 200, false: 502}[i != 5],
			PageURL:             "https://alpha.internal/api/checkout",
			Extractions:         map[string]string{"session_token": secretVal},
			ResponseBody:        "ok",
		}); err != nil {
			t.Fatalf("RecordTransaction(%d): %v", i, err)
		}
		if err := writer.RecordResourceSample(ts, 10, &engine.SystemResources{
			CPUProcessPct: 32.5,
			CPUFreePct:    67.5,
			MemProcessMb:  256,
			MemFreeMb:     1024,
		}); err != nil {
			t.Fatalf("RecordResourceSample(%d): %v", i, err)
		}
		if err := writer.RecordIntervalSummary(&LiveMetrics{
			Timestamp:     ts,
			ActiveVUsers:  10,
			TotalTx:       int64((i + 1) * 2),
			TotalErrors:   map[bool]int64{true: 1, false: 0}[i == 5],
			TPS:           4.0 + float64(i)*0.1,
			AvgResponseMs: 80 + float64(i),
			GroupMetrics: map[string]*GroupLiveMetrics{
				"checkout": {Name: "checkout", VUsers: 10, TPS: 4.0, AvgResponseMs: 80},
			},
		}); err != nil {
			t.Fatalf("RecordIntervalSummary(%d): %v", i, err)
		}
	}

	archiveRecord, err := writer.Finalize("COMPLETE", endedAt, "", true, false, nil)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	archiveRecord.RunIncarnation = incarnation
	archiveRecord.RefKey = managed.RefKey

	// Write companion test_manifest.json and a native HAR artifact into archive dir and refresh integrity.
	harGen := strings.Repeat("b", 32)
	harName := "browser_har_" + harGen + ".har"
	harBody := []byte(`{"log":{"version":"1.2","creator":{"name":"Playwright","version":"1"},"entries":[{"request":{"url":"https://alpha.internal/checkout"},"response":{"content":{"text":"nativeHarPayloadXYZ"}}}]}}`)
	if err := os.WriteFile(filepath.Join(archiveRecord.ArchivePath, harName), harBody, 0o600); err != nil {
		t.Fatalf("write native har: %v", err)
	}
	testManifestObj := TestRunManifest{
		SchemaVersion: testRunManifestSchemaVersion,
		TestID:        testID,
		RefKey:        managed.RefKey,
		TestName:      managed.Name,
		Status:        managed.Status,
		Source:        "test",
		GeneratedAt:   endedAt,
		Identity: TestRunManifestIdentity{
			ProjectID:            managed.ProjectID,
			ApplicationID:        managed.ApplicationID,
			ReleaseID:            managed.ReleaseID,
			ScenarioID:           managed.ScenarioID,
			CreatedAt:            managed.CreatedAt,
			CreatedBySubject:     "user:alice-alpha",
			CreatedByDisplayName: "Alice Perf",
			StartedBySubject:     "user:alice-alpha",
			StartedByDisplayName: "Alice Perf",
			StoppedBySubject:     "user:alice-alpha",
			StoppedByDisplayName: "Alice Perf",
		},
		InitialConfiguration: TestRunManifestConfiguration{
			Groups: append([]TestGroup(nil), prov.Groups...),
		},
		CurrentConfiguration: TestRunManifestConfiguration{
			Groups: append([]TestGroup(nil), prov.Groups...),
		},
		Scripts: []TestRunManifestScript{{
			GroupName:  "checkout",
			ScriptID:   "script-alpha",
			ScriptName: "checkout_script",
			Protocol:   "http",
			VUsers:     10,
		}},
		ContinueOnError: &TestRunManifestContinueOnError{
			ScenarioValue: true,
			Conflicts: []TestRunManifestContinueOnErrorConflict{{
				GroupName:  "checkout",
				ScriptID:   "script-alpha",
				ScriptName: "checkout_script",
				Effective:  false,
				Source:     "script",
				Detail:     "script opted out",
			}},
		},
		RuntimeChanges: []TestRunManifestRuntimeChange{{
			ID:               "rc-1",
			Action:           "pause",
			Label:            "Paused run",
			ActorSubject:     "user:alice-alpha",
			ActorDisplayName: "Alice Perf",
			CreatedAt:        startedAt.Add(5 * time.Second),
		}},
	}
	tmBytes, err := json.MarshalIndent(testManifestObj, "", "  ")
	if err != nil {
		t.Fatalf("marshal test manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveRecord.ArchivePath, testRunManifestFileName), tmBytes, 0o644); err != nil {
		t.Fatalf("write test_manifest.json: %v", err)
	}
	segPolicy := captureTelemetryBudgetPolicy(RunArchiveExecutionSettingsSnapshot{General: GeneralSettings{MetricsIntervalSeconds: 1}}, false, startedAt.Add(10*time.Second))
	segPolicy.SchemaVersion = telemetrypolicy.VersionProjectPolicy
	segPolicy.PolicyID = "foreign-tel-policy"
	segPolicy.Revision = 1
	segPolicy.DefinitionSHA256 = strings.Repeat("e", 64)
	segPolicy.CaptureBoundary = telemetrypolicy.CaptureBoundarySegment
	segPolicy.Hash = telemetryBudgetPolicyHash(segPolicy)
	if !validTelemetryBudgetPolicy(segPolicy) {
		t.Fatalf("expected valid segment telemetry policy fixture: %+v", segPolicy)
	}
	segReceiptItem := TelemetryPolicySegmentReceipt{
		Sequence:    2,
		EffectiveAt: startedAt.Add(10 * time.Second).UTC(),
		Source:      telemetrySegmentSourceRunSelection,
		PolicyID:    "foreign-tel-policy",
		Policy:      segPolicy,
		RequestedBy: "Alice Perf",
	}
	telemetryEvidenceDoc := TelemetryEvidenceDocument{
		SchemaVersion:     telemetryEvidenceSchema,
		TestID:            testID,
		CapturedAt:        endedAt,
		CoverageAlgorithm: "legacy-mixed-diagnostic.v1",
		PolicySegments:    []TelemetryPolicySegmentReceipt{segReceiptItem},
		ValidityFindings:  []TelemetryValidityFinding{},
	}
	teBytes, err := json.MarshalIndent(telemetryEvidenceDoc, "", "  ")
	if err != nil {
		t.Fatalf("marshal telemetry_evidence.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveRecord.ArchivePath, telemetryEvidenceFileName), teBytes, 0o644); err != nil {
		t.Fatalf("write telemetry_evidence.json: %v", err)
	}
	manifest, err := loadRunArchiveManifest(archiveRecord.ManifestPath)
	if err != nil {
		t.Fatalf("loadRunArchiveManifest: %v", err)
	}
	manifest.TestManifestFile = testRunManifestFileName
	manifest.TelemetryEvidenceFile = telemetryEvidenceFileName
	manifest.TelemetryPolicySegments = []TelemetryPolicySegmentReceipt{segReceiptItem}
	manifest.BrowserHARArtifacts = []RunArchiveEvidenceArtifact{{
		Name:               harName,
		Kind:               storage.EvidenceKindHARNative,
		Fidelity:           "native",
		SourceGeneration:   harGen,
		Sequence:           1,
		SHA256:             sha256BytesHex(harBody),
		Bytes:              int64(len(harBody)),
		EvidenceGeneration: syntheticCoveredGeneration,
	}}
	if err := updateRunArchiveArtifactIntegrity(archiveRecord.ArchivePath, manifest); err != nil {
		t.Fatalf("updateRunArchiveArtifactIntegrity: %v", err)
	}
	updatedManifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal updated manifest: %v", err)
	}
	if err := os.WriteFile(archiveRecord.ManifestPath, updatedManifestBytes, 0o644); err != nil {
		t.Fatalf("write updated manifest: %v", err)
	}
	archiveRecord.ManifestSHA256 = sha256BytesHex(updatedManifestBytes)

	if err := store.SaveTest(buildManagedTestRecord(managed)); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if err := store.SaveRunArchive(archiveRecord); err != nil {
		t.Fatalf("SaveRunArchive: %v", err)
	}

	// Companion DB state: History, Notes, Report Annotations + Verdict, Timeline Annotations,
	// Grafana snapshot, Completed RCA + Critique, Telemetry Policy Segment, Threshold eval + incident.
	for i := 0; i < 3; i++ {
		at := startedAt.Add(time.Duration(i*10) * time.Second)
		if err := store.SaveHistory(testID, at, &LiveMetrics{
			Timestamp:     at,
			ActiveVUsers:  10,
			TotalTx:       int64((i + 1) * 4),
			TPS:           4.0,
			AvgResponseMs: 82,
		}); err != nil {
			t.Fatalf("SaveHistory: %v", err)
		}
	}
	if err := store.CreateTestNote(&storage.TestNote{
		ID:        "note-alpha-1",
		TestID:    testID,
		Body:      "Observed payment gateway spike at t+20s",
		CreatedAt: endedAt,
		UpdatedAt: endedAt,
		CreatedBy: "Alice Perf",
		UpdatedBy: "Alice Perf",
	}); err != nil {
		t.Fatalf("CreateTestNote: %v", err)
	}
	for _, profile := range []string{"executive", "engineer", "audit"} {
		if err := saveReportAnnotations(store, &ReportAnnotations{
			TestID:             testID,
			Profile:            profile,
			Title:              "Alpha Release Sign-Off (" + profile + ")",
			ExecutiveNarrative: "Passed peak checkout target cleanly.",
			SectionComments:    map[string]string{"overview": "Comment for " + profile},
			UpdatedAt:          endedAt,
			UpdatedBy:          "Alice Perf",
		}); err != nil {
			t.Fatalf("saveReportAnnotations(%s): %v", profile, err)
		}
	}
	if saved, err := saveRunReportVerdictIfUnchanged(store, testID, runReportVerdict{
		VerdictOverride:    "Pass",
		VerdictExplanation: "Latency stayed under SLO budget",
		Profile:            "executive",
		UpdatedAt:          endedAt,
		UpdatedBy:          "Alice Perf",
	}, ""); err != nil || !saved {
		t.Fatalf("saveRunReportVerdictIfUnchanged: saved=%v err=%v", saved, err)
	}
	if ok, err := store.SaveRunAnnotations("project-alpha", testID, storage.RunAnnotationSet{
		Revision: 1,
		Annotations: []storage.RunAnnotation{{
			ID:        "ann-alpha-1",
			Timestamp: startedAt.Add(15 * time.Second),
			Label:     "GC Pause",
			Text:      "Minor YoungGen pause",
			CreatedAt: endedAt,
			CreatedBy: "Alice Perf",
		}},
	}, 0); err != nil || !ok {
		t.Fatalf("SaveRunAnnotations: ok=%v err=%v", ok, err)
	}
	if ok, err := store.SaveRunAnnotations("project-alpha", testID, storage.RunAnnotationSet{
		Revision: 2,
		Annotations: []storage.RunAnnotation{
			{
				ID:        "ann-alpha-1",
				Timestamp: startedAt.Add(15 * time.Second),
				Label:     "GC Pause",
				Text:      "Minor YoungGen pause",
				CreatedAt: endedAt,
				CreatedBy: "Alice Perf",
			},
			{
				ID:        "ann-alpha-2",
				Timestamp: startedAt.Add(25 * time.Second),
				Label:     "DB Lock",
				Text:      "Row lock contention",
				CreatedAt: endedAt,
				CreatedBy: "Alice Perf",
			},
		},
	}, 1); err != nil || !ok {
		t.Fatalf("SaveRunAnnotations rev 2: ok=%v err=%v", ok, err)
	}
	if err := store.SaveGrafanaDashboardSnapshot(&storage.GrafanaDashboardSnapshot{
		TestID:     testID,
		ProjectID:  "project-alpha",
		CapturedAt: endedAt,
		Payload:    json.RawMessage(`{"dashboard":{"title":"Alpha JVM Overview"},"captured":true}`),
	}); err != nil {
		t.Fatalf("SaveGrafanaDashboardSnapshot: %v", err)
	}

	evDigest, err := rcaEvidenceDigest(manifest)
	if err != nil {
		t.Fatalf("rcaEvidenceDigest: %v", err)
	}
	rcaPayload := rcaAnalysisPayload{
		Request: rcaAnalysisRequest{
			Enrich: false,
		},
		Inputs: rca.InputDigests{
			Archive: evDigest,
		},
		ArchiveManifest: archiveRecord.ManifestSHA256,
		Assessment: &rca.Assessment{
			SchemaVersion: rca.AssessmentSchemaVersion,
			Outcome:       "degraded",
			Hypotheses: []rca.Hypothesis{{
				ID:        "hyp-1",
				Signature: "Database pool saturation",
				Rank:      1,
				Score:     0.9,
			}},
		},
	}
	rcaPayloadBytes, err := json.Marshal(rcaPayload)
	if err != nil {
		t.Fatalf("marshal rca payload: %v", err)
	}
	rcaInputDigest := strings.Repeat("c", 64)
	createdRCA, _, err := store.CreateRCAAnalysis("project-alpha", testID, rcaInputDigest, rcaPayloadBytes, endedAt)
	if err != nil {
		t.Fatalf("CreateRCAAnalysis: %v", err)
	}
	if _, err := store.ClaimRCAAnalysis("alpha-worker", endedAt.Add(time.Second), time.Minute); err != nil {
		t.Fatalf("ClaimRCAAnalysis: %v", err)
	}
	if completed, err := store.CompleteRCAAnalysisFenced(createdRCA.ID, "alpha-worker", storage.RCAStateCompleted, rcaPayloadBytes, endedAt.Add(2*time.Second), "", "", 0); err != nil || !completed {
		t.Fatalf("CompleteRCAAnalysisFenced: completed=%v err=%v", completed, err)
	}
	if _, err := store.CreateRCACritique(storage.RCACritique{
		ID:         "critique-alpha-1",
		ProjectID:  "project-alpha",
		TestID:     testID,
		AnalysisID: createdRCA.ID,
		CreatedAt:  endedAt.Add(3 * time.Second),
		CreatedBy:  "Alice Perf",
		Payload:    json.RawMessage(`{"revision":1,"author_kind":"analyst","narrative":"Confirmed by DBA","check":{"ok":true,"references":[],"numbers":0,"issues":[],"bundle_truncated":false}}`),
	}); err != nil {
		t.Fatalf("CreateRCACritique: %v", err)
	}
	if _, err := store.CreateRCAVerdict(storage.RCAVerdict{ID: "verdict-alpha-b", ProjectID: "project-alpha", TestID: testID, AnalysisID: createdRCA.ID, Verdict: storage.RCAVerdictRejected,
		EvidenceDigest: evDigest, CreatedAt: endedAt.Add(5 * time.Second), CreatedBy: "bob-login", AuthorKind: "user", AuthorName: "bob-login"}); err != nil {
		t.Fatalf("CreateRCAVerdict: %v", err)
	}
	// The store takes what the API would not: an import must not.
	if _, err := store.CreateRCAVerdict(storage.RCAVerdict{ID: "verdict-alpha-c", ProjectID: "project-alpha", TestID: testID, AnalysisID: createdRCA.ID, Verdict: storage.RCAVerdictActualCause, ActualSignature: "nonsense",
		CreatedAt: endedAt.Add(6 * time.Second), CreatedBy: "cleo-login"}); err != nil {
		t.Fatalf("CreateRCAVerdict: %v", err)
	}
	for i, verdict := range []string{storage.RCAVerdictConfirmed, storage.RCAVerdictRejected} {
		if _, err := store.CreateRCAVerdict(storage.RCAVerdict{ID: fmt.Sprint("verdict-alpha-", i), ProjectID: "project-alpha", TestID: testID, AnalysisID: createdRCA.ID, Hypothesis: "hyp-1", Verdict: verdict,
			EvidenceDigest: evDigest, CreatedAt: endedAt.Add(time.Duration(i) * time.Second), CreatedBy: "alice-login", AuthorKind: "user", AuthorName: "Alice Perf"}); err != nil {
			t.Fatalf("CreateRCAVerdict: %v", err)
		}
	}

	segReceipt, err := json.Marshal(segPolicy)
	if err != nil {
		t.Fatalf("marshal segment receipt: %v", err)
	}
	if _, _, err := store.AppendTelemetryPolicySegmentIfLeaseHeld(storage.TelemetryPolicySegment{
		TestID:                 testID,
		EffectiveAt:            startedAt.Add(10 * time.Second),
		Receipt:                segReceipt,
		Source:                 "run_selection",
		PolicyID:               "foreign-tel-policy",
		RequestID:              "seg-req-alpha-2",
		RequestedBySubject:     "alice",
		RequestedByDisplayName: "Alice Perf",
		CreatedAt:              startedAt.Add(10 * time.Second),
	}, 1, "", ""); err != nil {
		t.Fatalf("AppendTelemetryPolicySegmentIfLeaseHeld: %v", err)
	}
	if err := store.RestoreThresholdEvaluationAndIncidents("project-alpha", testID, managed.Name,
		&storage.ThresholdEvaluationRecord{
			TestID:      testID,
			ProjectID:   "project-alpha",
			EvaluatedAt: endedAt,
			Covered:     true,
		},
		[]storage.ThresholdIncident{{
			Key:         "avg_rt_warning",
			Severity:    "warning",
			Payload:     map[string]any{"metric": "avg_response_ms", "value": 95},
			FirstSeenAt: startedAt.Add(10 * time.Second),
			LastSeenAt:  startedAt.Add(20 * time.Second),
			ResolvedAt:  &endedAt,
		}},
	); err != nil {
		t.Fatalf("RestoreThresholdEvaluationAndIncidents: %v", err)
	}

	server := NewServer(ServerConfig{Store: store})
	server.runner.mu.Lock()
	server.runner.tests[testID] = managed
	server.runner.archives[testID] = archiveRecord
	server.runner.observeAndIndexRefKeyLocked(managed.RefKey, testID)
	server.runner.mu.Unlock()

	return datasetFixtureSeed{
		server:    server,
		store:     store,
		test:      managed,
		archive:   archiveRecord,
		secretVal: secretVal,
		harName:   harName,
	}
}

func TestRunDatasetCrossDomainRoundTrip(t *testing.T) {
	seed := createRichRunDatasetFixture(t)

	// Export full portable dataset from Source Domain Alpha.
	exportResp := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+seed.test.ID+"/dataset", nil, "", "", "")
	if exportResp.Code != http.StatusOK {
		t.Fatalf("GET /dataset status = %d, want 200; body=%s", exportResp.Code, exportResp.Body.String())
	}
	if got := exportResp.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("Content-Type = %q, want application/zip", got)
	}
	if got := exportResp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}

	zipBytes := exportResp.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("open exported zip: %v", err)
	}
	entries := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[f.Name] = data
	}
	if _, ok := entries[runDatasetFileName]; !ok {
		t.Fatalf("exported ZIP missing %s", runDatasetFileName)
	}
	if _, ok := entries["transactions.parquet"]; ok {
		t.Fatalf("exported ZIP unexpectedly embedded transactions.parquet")
	}
	if _, ok := entries[seed.harName]; ok {
		t.Fatalf("default dataset export unexpectedly included native HAR %s", seed.harName)
	}
	for name, content := range entries {
		if bytes.Contains(content, []byte(seed.secretVal)) {
			t.Fatalf("exported ZIP entry %s leaked raw secret %q", name, seed.secretVal)
		}
	}

	var exportedEnv RunDatasetEnvelope
	if err := json.Unmarshal(entries[runDatasetFileName], &exportedEnv); err != nil {
		t.Fatalf("unmarshal %s: %v", runDatasetFileName, err)
	}
	if raw := string(entries[runDatasetFileName]); len(exportedEnv.RCAAnalyses) != 1 || len(exportedEnv.RCAAnalyses[0].Verdicts) != 4 || strings.Contains(raw, "alice-login") || strings.Contains(raw, "bob-login") {
		t.Fatalf("exported verdicts: %+v", exportedEnv.RCAAnalyses)
	}
	if exportedEnv.Format != runDatasetFormat || exportedEnv.SchemaVersion != runDatasetSchemaVersion {
		t.Fatalf("unexpected envelope header: %#v", exportedEnv)
	}
	if exportedEnv.Source.DomainName != "Alpha Commerce Domain" || exportedEnv.Source.ProjectName != "Checkout Platform" {
		t.Fatalf("unexpected source names: %#v", exportedEnv.Source)
	}
	if exportedEnv.Test == nil || exportedEnv.Test.ScenarioID != "" || exportedEnv.Test.BaselinePinned || exportedEnv.Test.TimeslotID != nil {
		t.Fatalf("exported test did not strip local bindings: %#v", exportedEnv.Test)
	}
	if exportedEnv.Test.CreatedBySubject != "" || exportedEnv.Test.CreatedByDisplayName != "" ||
		exportedEnv.Test.StartedBySubject != "" || exportedEnv.Test.StartedByDisplayName != "" ||
		exportedEnv.Test.StoppedBySubject != "" || exportedEnv.Test.StoppedByDisplayName != "" {
		t.Fatalf("exported test leaked foreign operator identity: %#v", exportedEnv.Test)
	}
	if len(exportedEnv.TelemetryPolicySegments) != 1 ||
		exportedEnv.TelemetryPolicySegments[0].TestID != "" ||
		exportedEnv.TelemetryPolicySegments[0].PolicyID != "" ||
		exportedEnv.TelemetryPolicySegments[0].RequestedBySubject != "" ||
		exportedEnv.TelemetryPolicySegments[0].RequestedByDisplayName != "" {
		t.Fatalf("exported telemetry policy segment leaked foreign refs: %#v", exportedEnv.TelemetryPolicySegments)
	}

	// Set up completely separate Target Domain Beta controller & storage.
	targetArchiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", targetArchiveRoot)

	targetDBPath := filepath.Join(t.TempDir(), "target.db")
	storeB, err := storage.NewSQLiteStore(targetDBPath)
	if err != nil {
		t.Fatalf("target NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { storeB.Close() })

	nowB := time.Now().UTC().Truncate(time.Microsecond)
	if err := storeB.SaveDomain(&storage.Domain{ID: "domain-beta", Name: "Beta Enterprise Domain", CreatedAt: nowB, UpdatedAt: nowB}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveApplicationRepository(&storage.ApplicationRepository{ID: "repo-beta", DomainID: "domain-beta", Name: "Beta Repository", CreatedAt: nowB, UpdatedAt: nowB}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveRepositoryCategory(&storage.RepositoryCategory{ID: "cat-beta", DomainID: "domain-beta", RepositoryID: "repo-beta", Name: "Enterprise Apps", CreatedAt: nowB, UpdatedAt: nowB}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveProject(&storage.Project{ID: "project-beta", Name: "Order Fulfilment", DomainID: "domain-beta", CategoryID: "cat-beta", CreatedAt: nowB, UpdatedAt: nowB}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveApplication(&storage.Application{ID: "app-beta", Name: "Orders Service", ProjectID: "project-beta", CreatedAt: nowB, UpdatedAt: nowB}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveRelease(&storage.Release{ID: "rel-beta", Name: "Release 2026.12", ApplicationID: "app-beta", ProjectID: "project-beta", CreatedAt: nowB, UpdatedAt: nowB}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.CreateConfluenceConnection(&storage.ConfluenceConnection{
		ID: "conf-beta", ProjectID: "project-beta", Name: "Confluence Beta",
		SiteURL: "https://beta.atlassian.net", Email: "bot@beta.test", SpaceID: "99", ParentPageID: "100",
		TokenSecretName: "conf-secret", Enabled: true, AutoPublish: true,
	}); err != nil {
		t.Fatalf("CreateConfluenceConnection: %v", err)
	}

	serverB := NewServer(ServerConfig{Store: storeB})
	enableTrustedHeaderAuth(t, serverB)
	betaEditorRoles := "project-beta=" + RoleEditor

	// Seed one local baseline run in project-beta for comparison testing.
	baselineStart := nowB.Add(-5 * time.Minute)
	baselineEnd := baselineStart.Add(30 * time.Second)
	baselineGroups := []TestGroup{{Name: "checkout", ScriptName: "checkout_script", VUsers: 10}}
	baselineProv := RunArchiveProvenance{
		ProjectID:   "project-beta",
		StartedAt:   &baselineStart,
		TotalVUsers: 10,
		Duration:    "30s",
		Groups:      baselineGroups,
	}
	baselineRun := &ManagedTest{
		ID:          "local-baseline-beta",
		Name:        "local-baseline-beta",
		ProjectID:   "project-beta",
		Status:      "COMPLETE",
		Groups:      baselineGroups,
		TotalVUsers: 10,
		DurationStr: "30s",
		CreatedAt:   baselineStart,
		StartedAt:   &baselineStart,
		EndedAt:     &baselineEnd,
	}
	bWriter, err := newRunArchiveWriter(baselineRun, baselineProv)
	if err != nil {
		t.Fatalf("newRunArchiveWriter baseline: %v", err)
	}
	for i := 0; i < 4; i++ {
		ts := baselineStart.Add(time.Duration(i*5) * time.Second)
		if err := bWriter.RecordTransaction(&protocol.Result{
			StartTime:           ts,
			Group:               "checkout",
			VUserID:             1,
			Iteration:           int64(i + 1),
			ActionName:          "SubmitOrder",
			BusinessTransaction: true,
			Duration:            95 * time.Millisecond,
			Success:             true,
			StatusCode:          200,
		}); err != nil {
			t.Fatalf("baseline RecordTransaction: %v", err)
		}
		if err := bWriter.RecordIntervalSummary(&LiveMetrics{
			Timestamp:     ts,
			ActiveVUsers:  10,
			TotalTx:       int64(i + 1),
			TPS:           2.0,
			AvgResponseMs: 95,
			GroupMetrics: map[string]*GroupLiveMetrics{
				"checkout": {Name: "checkout", VUsers: 10, TPS: 2.0, AvgResponseMs: 95},
			},
		}); err != nil {
			t.Fatalf("baseline RecordIntervalSummary: %v", err)
		}
	}
	bRecord, err := bWriter.Finalize("COMPLETE", baselineEnd, "", true, false, nil)
	if err != nil {
		t.Fatalf("baseline Finalize: %v", err)
	}
	baselineRun.Archive = bRecord
	if err := storeB.SaveTest(&storage.TestRecord{
		ID: baselineRun.ID, Name: baselineRun.Name, ProjectID: "project-beta",
		Status: "COMPLETE", Groups: baselineGroups, StartTime: baselineStart, EndTime: &baselineEnd,
	}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveRunArchive(bRecord); err != nil {
		t.Fatal(err)
	}
	serverB.runner.mu.Lock()
	serverB.runner.tests[baselineRun.ID] = baselineRun
	serverB.runner.archives[baselineRun.ID] = bRecord
	serverB.runner.mu.Unlock()

	// Import dataset into Domain Beta / Project Beta.
	body, ct := buildMultipartDatasetUpload(t, zipBytes, map[string]string{
		"application_id": "app-beta",
		"release_id":     "rel-beta",
		"name":           "Imported Alpha Peak Run",
	})
	importResp := doTestRequest(t, serverB, http.MethodPost, "/api/v1/tests/import?project_id=project-beta", body, ct, "bob-beta", betaEditorRoles)
	if importResp.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/tests/import status = %d, want 201; body=%s", importResp.Code, importResp.Body.String())
	}

	var imported RunDatasetImportResponse
	if err := json.Unmarshal(importResp.Body.Bytes(), &imported); err != nil {
		t.Fatalf("decode import response: %v", err)
	}
	if imported.Test == nil || imported.Test.ID == "" || imported.Test.ID == seed.test.ID {
		t.Fatalf("imported test did not mint a fresh ID: %#v", imported.Test)
	}
	if imported.Test.RefKey == "" || imported.Test.RefKey == seed.test.RefKey {
		t.Fatalf("imported test did not mint a fresh ref_key: %q", imported.Test.RefKey)
	}
	if imported.Test.ProjectID != "project-beta" || imported.Test.ApplicationID != "app-beta" || imported.Test.ReleaseID != "rel-beta" {
		t.Fatalf("imported test placement mismatch: %#v", imported.Test)
	}
	if imported.Test.ScenarioID != "" || imported.Test.BaselinePinned || imported.Test.TimeslotID != nil {
		t.Fatalf("imported test kept local/foreign fields: %#v", imported.Test)
	}
	if imported.Test.CreatedBySubject != "" || imported.Test.CreatedByDisplayName != "" ||
		imported.Test.StartedBySubject != "" || imported.Test.StartedByDisplayName != "" ||
		imported.Test.StoppedBySubject != "" || imported.Test.StoppedByDisplayName != "" ||
		imported.Test.TelemetryAcceptancePolicyID != "" || imported.Test.TelemetryBudgetPolicyID != "" ||
		imported.Test.MonitorBindings != nil || len(imported.Test.MonitorWarnings) > 0 || imported.Test.AnalysisPolicySelections != nil {
		t.Fatalf("imported test leaked foreign subjects, policies, or monitor bindings: %#v", imported.Test)
	}
	if len(imported.Test.Groups) == 0 || imported.Test.Groups[0].ScriptID != "" {
		t.Fatalf("imported test kept foreign group script_id: %#v", imported.Test.Groups)
	}
	if imported.ImportedFrom == nil || imported.ImportedFrom.SourceDomainName != "Alpha Commerce Domain" || imported.ImportedFrom.SourceRefKey != seed.test.RefKey {
		t.Fatalf("unexpected imported_from provenance: %#v", imported.ImportedFrom)
	}

	newID := imported.Test.ID

	// Verify Confluence auto-publish did NOT trigger on import.
	pubs, err := storeB.ListConfluencePublications("project-beta")
	if err != nil {
		t.Fatalf("ListConfluencePublications: %v", err)
	}
	if len(pubs) != 0 {
		t.Fatalf("expected zero Confluence publications on import, got %d", len(pubs))
	}

	// Verify Parquet files were rebuilt on disk.
	importedArchiveDir := filepath.Join(targetArchiveRoot, newID)
	for _, pqName := range []string{"transactions.parquet", "resources.parquet", "interval_summaries.parquet"} {
		info, statErr := os.Stat(filepath.Join(importedArchiveDir, pqName))
		if statErr != nil || info.Size() == 0 {
			t.Fatalf("expected rebuilt %s in %s, stat=%v err=%v", pqName, importedArchiveDir, info, statErr)
		}
	}

	// Verify every read endpoint on Server B returns 200 and expected data.
	verifyEndpoints := []string{
		"/api/v1/tests/" + newID,
		"/api/v1/tests/" + newID + "/metrics",
		"/api/v1/tests/" + newID + "/archive/manifest",
		"/api/v1/tests/" + newID + "/archive/verify",
		"/api/v1/tests/" + newID + "/archive/transactions",
		"/api/v1/tests/" + newID + "/archive/iterations/waterfall?group=checkout&vuser_id=1&iteration=1",
		"/api/v1/tests/" + newID + "/archive/resources",
		"/api/v1/tests/" + newID + "/archive/summaries",
		"/api/v1/tests/" + newID + "/archive/report",
		"/api/v1/tests/" + newID + "/report/annotations?profile=executive",
		"/api/v1/tests/" + newID + "/notes",
		"/api/v1/tests/" + newID + "/analysis/annotations",
		"/api/v1/tests/" + newID + "/archive/root-cause/v2",
		"/api/v1/tests/" + newID + "/archive/comparison?baseline_id=" + baselineRun.ID + "&breakdown=overall",
	}
	for _, ep := range verifyEndpoints {
		resp := doTestRequest(t, serverB, http.MethodGet, ep, nil, "", "bob-beta", betaEditorRoles)
		if resp.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body=%s", ep, resp.Code, resp.Body.String())
		}
	}

	// Check archive integrity report == verified.
	verifyResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/verify", nil, "", "bob-beta", betaEditorRoles)
	var verifyReport RunArchiveIntegrityReport
	if err := json.Unmarshal(verifyResp.Body.Bytes(), &verifyReport); err != nil {
		t.Fatal(err)
	}
	if !verifyReport.Verified || verifyReport.Status != integrityStatusVerified {
		t.Fatalf("verify report = %#v, want verified", verifyReport)
	}

	// Check transaction waterfall on first returned transaction.
	txResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/transactions", nil, "", "bob-beta", betaEditorRoles)
	var txPage struct {
		Transactions []struct {
			EventID string `json:"event_id"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(txResp.Body.Bytes(), &txPage); err != nil {
		t.Fatal(err)
	}
	if len(txPage.Transactions) == 0 || txPage.Transactions[0].EventID == "" {
		t.Fatalf("expected imported transactions with event_id, got %s", txResp.Body.String())
	}
	wfResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/transactions/"+txPage.Transactions[0].EventID+"/waterfall", nil, "", "bob-beta", betaEditorRoles)
	if wfResp.Code != http.StatusOK {
		t.Fatalf("transaction waterfall status = %d; body=%s", wfResp.Code, wfResp.Body.String())
	}

	// Check RCA stayed current (ArchiveChanged == false) & critiques restored.
	rcaResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/root-cause/v2", nil, "", "bob-beta", betaEditorRoles)
	var rcaOut RCAAnalysisResponse
	if err := json.Unmarshal(rcaResp.Body.Bytes(), &rcaOut); err != nil {
		t.Fatal(err)
	}
	if rcaOut.ArchiveChanged || rcaOut.Assessment == nil || len(rcaOut.Assessment.Hypotheses) == 0 || !strings.Contains(rcaOut.Assessment.Hypotheses[0].Signature, "Database pool saturation") {
		t.Fatalf("unexpected imported RCA response: %#v", rcaOut)
	}
	critResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/root-cause/analyses/"+rcaOut.AnalysisID+"/critiques", nil, "", "bob-beta", betaEditorRoles)
	if critResp.Code != http.StatusOK || !strings.Contains(critResp.Body.String(), "Confirmed by DBA") {
		t.Fatalf("critiques response = %d %s", critResp.Code, critResp.Body.String())
	}
	verdicts, err := storeB.ListRCAVerdicts("project-beta", newID, rcaOut.AnalysisID)
	if err != nil || len(verdicts) != 3 || verdicts[2].CreatedBy == verdicts[1].CreatedBy || verdicts[2].SupersededAt != nil ||
		verdicts[1].AuthorKind != rcaImportedAuthor || rcaVerdictView(verdicts[1], 1).Author != "Alice Perf (imported)" || rcaVerdictView(verdicts[2], 1).Author != "author-2 (imported)" || verdicts[0].SupersededAt == nil || verdicts[1].SupersededAt != nil || verdicts[1].Verdict != storage.RCAVerdictRejected || verdicts[1].AuthorName != "Alice Perf" ||
		verdicts[1].Hypothesis != "hyp-1" || verdicts[1].EvidenceDigest != rcaOut.Inputs.Archive {
		t.Fatalf("verdicts not restored: %+v err=%v", verdicts, err)
	}

	// Check Grafana snapshot, threshold evaluation & incidents, and telemetry segments.
	if snap, err := storeB.GetGrafanaDashboardSnapshot(newID, "project-beta"); err != nil || snap == nil || !strings.Contains(string(snap.Payload), "Alpha JVM Overview") {
		t.Fatalf("Grafana snapshot not restored: snap=%v err=%v", snap, err)
	}
	if eval, err := storeB.GetThresholdEvaluation(newID); err != nil || eval == nil || !eval.Covered {
		t.Fatalf("Threshold evaluation not restored: eval=%v err=%v", eval, err)
	}
	if incs, err := storeB.ListThresholdIncidentsForTest("project-beta", newID); err != nil || len(incs) != 1 || incs[0].Key != "avg_rt_warning" {
		t.Fatalf("Threshold incidents not restored: incs=%v err=%v", incs, err)
	}
	segs, err := storeB.ListTelemetryPolicySegments(newID)
	if err != nil || len(segs) != 1 || segs[0].Sequence != 2 {
		t.Fatalf("Telemetry policy segments not restored: segs=%v err=%v", segs, err)
	}
	if segs[0].PolicyID != "" || segs[0].RequestedBySubject != "" || segs[0].RequestedByDisplayName != "" {
		t.Fatalf("restored telemetry policy segment leaked foreign policy_id/requester: %#v", segs[0])
	}
	assertSanitizedSeg2 := func(label string, segments []TelemetryPolicySegmentReceipt) {
		t.Helper()
		var seg2 *TelemetryPolicySegmentReceipt
		for i := range segments {
			if segments[i].Sequence == 2 {
				seg2 = &segments[i]
				break
			}
		}
		if seg2 == nil {
			t.Fatalf("%s: missing sequence 2 segment in %#v", label, segments)
		}
		if seg2.Policy == nil || !validTelemetryBudgetPolicy(seg2.Policy) {
			t.Fatalf("%s: expected valid decoded policy on segment 2, got %#v", label, seg2)
		}
		if seg2.EffectiveAt.IsZero() || seg2.Source != telemetrySegmentSourceRunSelection {
			t.Fatalf("%s: expected valid effective_at/source on segment 2, got %#v", label, seg2)
		}
		if seg2.PolicyID != "" || seg2.RequestedBy != "" {
			t.Fatalf("%s: leaked foreign policy_id/requested_by on segment 2: %#v", label, seg2)
		}
	}
	assertSanitizedSeg2("import response TelemetryPolicySegments", imported.Test.TelemetryPolicySegments)

	tpSegResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/telemetry-policy-segments", nil, "", "bob-beta", betaEditorRoles)
	if tpSegResp.Code != http.StatusOK {
		t.Fatalf("GET /telemetry-policy-segments status = %d; body=%s", tpSegResp.Code, tpSegResp.Body.String())
	}
	var tpSegBody struct {
		Segments []TelemetryPolicySegmentReceipt `json:"segments"`
	}
	if err := json.Unmarshal(tpSegResp.Body.Bytes(), &tpSegBody); err != nil {
		t.Fatalf("decode /telemetry-policy-segments: %v", err)
	}
	assertSanitizedSeg2("GET /telemetry-policy-segments", tpSegBody.Segments)

	impManifestResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/manifest", nil, "", "bob-beta", betaEditorRoles)
	if impManifestResp.Code != http.StatusOK {
		t.Fatalf("GET /archive/manifest status = %d; body=%s", impManifestResp.Code, impManifestResp.Body.String())
	}
	var impArchiveManifest RunArchiveManifest
	if err := json.Unmarshal(impManifestResp.Body.Bytes(), &impArchiveManifest); err != nil {
		t.Fatalf("decode /archive/manifest: %v", err)
	}
	assertSanitizedSeg2("GET /archive/manifest", impArchiveManifest.TelemetryPolicySegments)

	impReportResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/report", nil, "", "bob-beta", betaEditorRoles)
	if impReportResp.Code != http.StatusOK {
		t.Fatalf("GET /archive/report status = %d; body=%s", impReportResp.Code, impReportResp.Body.String())
	}
	var impArchiveReport RunArchiveReport
	if err := json.Unmarshal(impReportResp.Body.Bytes(), &impArchiveReport); err != nil {
		t.Fatalf("decode /archive/report: %v", err)
	}
	assertSanitizedSeg2("GET /archive/report", impArchiveReport.TelemetryPolicySegments)

	teResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/files/"+telemetryEvidenceFileName, nil, "", "bob-beta", betaEditorRoles)
	if teResp.Code != http.StatusOK {
		t.Fatalf("GET /archive/files/%s status = %d; body=%s", telemetryEvidenceFileName, teResp.Code, teResp.Body.String())
	}
	var gotTelemetryEvidence TelemetryEvidenceDocument
	if err := json.Unmarshal(teResp.Body.Bytes(), &gotTelemetryEvidence); err != nil {
		t.Fatalf("decode %s: %v", telemetryEvidenceFileName, err)
	}
	if gotTelemetryEvidence.TestID != newID {
		t.Fatalf("%s test_id = %q, want %q", telemetryEvidenceFileName, gotTelemetryEvidence.TestID, newID)
	}
	assertSanitizedSeg2("GET /archive/files/telemetry_evidence.json", gotTelemetryEvidence.PolicySegments)
	manifestResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/manifest", nil, "", "bob-beta", betaEditorRoles)
	if manifestResp.Code != http.StatusOK {
		t.Fatalf("GET /manifest status = %d; body=%s", manifestResp.Code, manifestResp.Body.String())
	}
	var gotTestManifest TestRunManifest
	if err := json.Unmarshal(manifestResp.Body.Bytes(), &gotTestManifest); err != nil {
		t.Fatalf("decode imported test manifest: %v", err)
	}
	if gotTestManifest.Identity.CreatedBySubject != "" || gotTestManifest.Identity.CreatedByDisplayName != "" ||
		gotTestManifest.Identity.StartedBySubject != "" || gotTestManifest.Identity.StartedByDisplayName != "" ||
		gotTestManifest.Identity.StoppedBySubject != "" || gotTestManifest.Identity.StoppedByDisplayName != "" ||
		gotTestManifest.Identity.ScenarioID != "" {
		t.Fatalf("imported /manifest leaked foreign identity fields: %#v", gotTestManifest.Identity)
	}
	for _, g := range gotTestManifest.InitialConfiguration.Groups {
		if g.ScriptID != "" {
			t.Fatalf("imported /manifest initial group kept foreign ScriptID: %#v", g)
		}
	}
	for _, g := range gotTestManifest.CurrentConfiguration.Groups {
		if g.ScriptID != "" {
			t.Fatalf("imported /manifest current group kept foreign ScriptID: %#v", g)
		}
	}
	for _, sc := range gotTestManifest.Scripts {
		if sc.ScriptID != "" {
			t.Fatalf("imported /manifest script kept foreign ScriptID: %#v", sc)
		}
	}
	if gotTestManifest.ContinueOnError != nil {
		for _, c := range gotTestManifest.ContinueOnError.Conflicts {
			if c.ScriptID != "" {
				t.Fatalf("imported /manifest continue_on_error conflict kept foreign ScriptID: %#v", c)
			}
		}
	}
	for _, rc := range gotTestManifest.RuntimeChanges {
		if rc.ActorSubject != "" || rc.ActorDisplayName != "" {
			t.Fatalf("imported /manifest runtime change leaked foreign actor: %#v", rc)
		}
	}
	annResp := doTestRequest(t, serverB, http.MethodGet, "/api/v1/tests/"+newID+"/analysis/annotations", nil, "", "bob-beta", betaEditorRoles)
	if annResp.Code != http.StatusOK {
		t.Fatalf("GET /analysis/annotations status = %d; body=%s", annResp.Code, annResp.Body.String())
	}
	var annSet storage.RunAnnotationSet
	if err := json.Unmarshal(annResp.Body.Bytes(), &annSet); err != nil {
		t.Fatalf("decode restored annotations: %v", err)
	}
	if annSet.Revision != 1 || len(annSet.Annotations) != 2 || !strings.Contains(annResp.Body.String(), "GC Pause") || !strings.Contains(annResp.Body.String(), "DB Lock") {
		t.Fatalf("expected annotations reset to revision 1 with both notes, got %#v", annSet)
	}
	storedArchiveRec, err := storeB.GetRunArchive(newID)
	if err != nil || storedArchiveRec == nil || strings.TrimSpace(storedArchiveRec.TrendPointJSON) == "" {
		t.Fatalf("expected persisted archive TrendPointJSON for %s, got rec=%v err=%v", newID, storedArchiveRec, err)
	}

	// Simulate controller restart with fresh Server backed by the same SQLite DB.
	restartedB := NewServer(ServerConfig{Store: storeB})
	enableTrustedHeaderAuth(t, restartedB)
	restartTestResp := doTestRequest(t, restartedB, http.MethodGet, "/api/v1/tests/"+newID, nil, "", "bob-beta", betaEditorRoles)
	if restartTestResp.Code != http.StatusOK {
		t.Fatalf("restarted GET test status = %d; body=%s", restartTestResp.Code, restartTestResp.Body.String())
	}
	var restartedTest ManagedTest
	if err := json.Unmarshal(restartTestResp.Body.Bytes(), &restartedTest); err != nil {
		t.Fatal(err)
	}
	if restartedTest.CreatedBySubject != "" || restartedTest.CreatedByDisplayName != "" ||
		restartedTest.StartedBySubject != "" || restartedTest.StartedByDisplayName != "" ||
		restartedTest.StoppedBySubject != "" || restartedTest.StoppedByDisplayName != "" ||
		restartedTest.TelemetryAcceptancePolicyID != "" || restartedTest.TelemetryBudgetPolicyID != "" ||
		restartedTest.MonitorBindings != nil || len(restartedTest.MonitorWarnings) > 0 || restartedTest.AnalysisPolicySelections != nil {
		t.Fatalf("restarted test leaked foreign subjects, policies, or monitor bindings: %#v", restartedTest)
	}
	if restartedTest.ImportedFrom == nil || restartedTest.ImportedFrom.SourceTestID != seed.test.ID {
		t.Fatalf("restarted test lost imported_from: %#v", restartedTest.ImportedFrom)
	}
	if resp := doTestRequest(t, restartedB, http.MethodGet, "/api/v1/tests/"+newID+"/archive/verify", nil, "", "bob-beta", betaEditorRoles); resp.Code != http.StatusOK {
		t.Fatalf("restarted /archive/verify status = %d; body=%s", resp.Code, resp.Body.String())
	}
	if resp := doTestRequest(t, restartedB, http.MethodGet, "/api/v1/tests/"+newID+"/notes", nil, "", "bob-beta", betaEditorRoles); resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "payment gateway spike") {
		t.Fatalf("restarted /notes = %d %s", resp.Code, resp.Body.String())
	}

	// Delete imported run and ensure DB row + archive directory are removed.
	delResp := doTestRequest(t, restartedB, http.MethodDelete, "/api/v1/tests/"+newID, nil, "", "bob-beta", betaEditorRoles)
	if delResp.Code != http.StatusOK {
		t.Fatalf("DELETE imported test status = %d; body=%s", delResp.Code, delResp.Body.String())
	}
	if _, statErr := os.Stat(importedArchiveDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected archive directory %s removed on delete, statErr=%v", importedArchiveDir, statErr)
	}
}

func TestRunDatasetDuplicateReimportMintsFreshIdentity(t *testing.T) {
	seed := createRichRunDatasetFixture(t)
	exportResp := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+seed.test.ID+"/dataset", nil, "", "", "")
	if exportResp.Code != http.StatusOK {
		t.Fatalf("export status = %d", exportResp.Code)
	}
	zipBytes := exportResp.Body.Bytes()

	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	body1, ct1 := buildMultipartDatasetUpload(t, zipBytes, map[string]string{"name": "Copy One"})
	resp1 := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", body1, ct1, "", "")
	if resp1.Code != http.StatusCreated {
		t.Fatalf("first import status = %d; body=%s", resp1.Code, resp1.Body.String())
	}
	body2, ct2 := buildMultipartDatasetUpload(t, zipBytes, map[string]string{"name": "Copy Two"})
	resp2 := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", body2, ct2, "", "")
	if resp2.Code != http.StatusCreated {
		t.Fatalf("second import status = %d; body=%s", resp2.Code, resp2.Body.String())
	}

	var r1, r2 RunDatasetImportResponse
	if err := json.Unmarshal(resp1.Body.Bytes(), &r1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(resp2.Body.Bytes(), &r2); err != nil {
		t.Fatal(err)
	}
	if r1.Test.ID == r2.Test.ID || r1.Test.ID == seed.test.ID {
		t.Fatalf("expected distinct test IDs across re-imports: src=%s first=%s second=%s", seed.test.ID, r1.Test.ID, r2.Test.ID)
	}
	if r1.Test.RefKey == r2.Test.RefKey || r1.Test.RefKey == seed.test.RefKey {
		t.Fatalf("expected distinct ref keys across re-imports: src=%s first=%s second=%s", seed.test.RefKey, r1.Test.RefKey, r2.Test.RefKey)
	}
}

func TestRunDatasetLegacyPlainArchiveFallback(t *testing.T) {
	seed := createRichRunDatasetFixture(t)
	// Download plain archive ZIP (/archive instead of /dataset -> no run_dataset.json).
	archResp := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+seed.test.ID+"/archive", nil, "", "", "")
	if archResp.Code != http.StatusOK {
		t.Fatalf("GET /archive status = %d; body=%s", archResp.Code, archResp.Body.String())
	}

	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	body, ct := buildMultipartDatasetUpload(t, archResp.Body.Bytes(), nil)
	impResp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", body, ct, "", "")
	if impResp.Code != http.StatusCreated {
		t.Fatalf("legacy archive import status = %d; body=%s", impResp.Code, impResp.Body.String())
	}
	var out RunDatasetImportResponse
	if err := json.Unmarshal(impResp.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Test == nil || !isTerminalTestStatus(out.Test.Status) || out.Test.Status != "COMPLETE" {
		t.Fatalf("expected terminal COMPLETE status for legacy archive import, got %#v", out.Test)
	}
	if out.ImportedFrom == nil || out.ImportedFrom.Format != "legacy_archive_zip" {
		t.Fatalf("expected legacy_archive_zip provenance format, got %#v", out.ImportedFrom)
	}
	for _, ep := range []string{
		"/api/v1/tests/" + out.Test.ID + "/archive/verify",
		"/api/v1/tests/" + out.Test.ID + "/archive/transactions",
		"/api/v1/tests/" + out.Test.ID + "/archive/report",
	} {
		resp := doTestRequest(t, seed.server, http.MethodGet, ep, nil, "", "", "")
		if resp.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d; body=%s", ep, resp.Code, resp.Body.String())
		}
	}
}

type failingArchiveImportStore struct {
	*storage.SQLiteStore
	err error
}

func (s *failingArchiveImportStore) SaveRunArchiveWithoutAutoPublish(*storage.RunArchiveRecord) error {
	return s.err
}

func TestRunDatasetSecurityAndValidationMatrix(t *testing.T) {
	seed := createRichRunDatasetFixture(t)
	enableTrustedHeaderAuth(t, seed.server)

	viewerRoles := "project-alpha=" + RoleViewer
	editorRoles := "project-alpha=" + RoleEditor

	// Running (non-terminal) run returns 409 Conflict.
	runningID := "22222222-2222-4222-8222-222222222222"
	nowRun := time.Now().UTC()
	if err := seed.store.SaveTest(&storage.TestRecord{
		ID:        runningID,
		Name:      "Running Test",
		ProjectID: "project-alpha",
		Status:    "RUNNING",
		Groups:    []any{},
		StartTime: nowRun,
	}); err != nil {
		t.Fatalf("SaveTest running: %v", err)
	}
	seed.server.runner.mu.Lock()
	seed.server.runner.tests[runningID] = &ManagedTest{ID: runningID, Name: "Running Test", ProjectID: "project-alpha", Status: "RUNNING", CreatedAt: nowRun}
	seed.server.runner.mu.Unlock()
	if resp := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+runningID+"/dataset", nil, "", "viewer-1", viewerRoles); resp.Code != http.StatusConflict {
		t.Fatalf("running dataset export status = %d, want 409", resp.Code)
	}

	// Viewer can export without HAR, cannot request ?include=har, and cannot import.
	viewerExport := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+seed.test.ID+"/dataset", nil, "", "viewer-1", viewerRoles)
	if viewerExport.Code != http.StatusOK {
		t.Fatalf("viewer export status = %d, want 200; body=%s", viewerExport.Code, viewerExport.Body.String())
	}
	if resp := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+seed.test.ID+"/dataset?include=har", nil, "", "viewer-1", viewerRoles); resp.Code != http.StatusForbidden {
		t.Fatalf("viewer ?include=har status = %d, want 403", resp.Code)
	}
	if resp := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+seed.test.ID+"/dataset?include=invalid", nil, "", "viewer-1", viewerRoles); resp.Code != http.StatusBadRequest {
		t.Fatalf("invalid ?include status = %d, want 400", resp.Code)
	}

	vBody, vCT := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), nil)
	if resp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", vBody, vCT, "viewer-1", viewerRoles); resp.Code != http.StatusForbidden {
		t.Fatalf("viewer import status = %d, want 403", resp.Code)
	}

	// Editor can request ?include=har and receive HAR artifact.
	editorHARExport := doTestRequest(t, seed.server, http.MethodGet, "/api/v1/tests/"+seed.test.ID+"/dataset?include=har", nil, "", "editor-1", editorRoles)
	if editorHARExport.Code != http.StatusOK {
		t.Fatalf("editor ?include=har status = %d, want 200; body=%s", editorHARExport.Code, editorHARExport.Body.String())
	}
	harZR, err := zip.NewReader(bytes.NewReader(editorHARExport.Body.Bytes()), int64(editorHARExport.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	foundHAR := false
	for _, f := range harZR.File {
		if f.Name == seed.harName {
			foundHAR = true
		}
	}
	if !foundHAR {
		t.Fatalf("editor ?include=har export missing %s", seed.harName)
	}

	// Query vs Form project_id mismatch rejected.
	mismatchBody, mismatchCT := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), map[string]string{"project_id": "other-project"})
	if resp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", mismatchBody, mismatchCT, "editor-1", editorRoles); resp.Code != http.StatusBadRequest {
		t.Fatalf("project mismatch status = %d, want 400", resp.Code)
	}

	// Cross-project application_id / release_id rejected.
	if err := seed.store.SaveProject(&storage.Project{ID: "project-other", Name: "Other", DomainID: "domain-alpha", CategoryID: "cat-alpha", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := seed.store.SaveApplication(&storage.Application{ID: "app-other", Name: "Other App", ProjectID: "project-other", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := seed.store.SaveRelease(&storage.Release{ID: "rel-other", Name: "Other Rel", ApplicationID: "app-other", ProjectID: "project-other", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	crossBody, crossCT := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), map[string]string{"application_id": "app-other", "release_id": "rel-other"})
	if resp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", crossBody, crossCT, "editor-1", editorRoles); resp.Code != http.StatusBadRequest {
		t.Fatalf("cross-project app/rel status = %d, want 400; body=%s", resp.Code, resp.Body.String())
	}

	// Helper to mutate entries in exported ZIP.
	rewriteZip := func(mutator func(entries map[string][]byte, extraHeader func(zw *zip.Writer))) []byte {
		t.Helper()
		zr, err := zip.NewReader(bytes.NewReader(viewerExport.Body.Bytes()), int64(viewerExport.Body.Len()))
		if err != nil {
			t.Fatal(err)
		}
		entries := map[string][]byte{}
		for _, f := range zr.File {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			entries[f.Name] = b
		}
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		mutator(entries, func(w *zip.Writer) {
			hdr := &zip.FileHeader{Name: "evil_symlink"}
			hdr.SetMode(os.ModeSymlink | 0o777)
			fw, _ := w.CreateHeader(hdr)
			_, _ = fw.Write([]byte("/etc/passwd"))
		})
		for name, b := range entries {
			fw, _ := zw.Create(name)
			_, _ = fw.Write(b)
		}
		_ = zw.Close()
		return buf.Bytes()
	}

	badZips := []struct {
		name string
		data []byte
	}{
		{
			name: "tampered_transactions",
			data: rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
				entries["transactions.jsonl"] = append(entries["transactions.jsonl"], []byte(`{"tampered":true}`+"\n")...)
			}),
		},
		{
			name: "stray_undeclared_file",
			data: rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
				entries["unexpected_stray.txt"] = []byte("not declared in manifest")
			}),
		},
		{
			name: "zip_slip_entry",
			data: rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
				entries["../escape.txt"] = []byte("escape")
			}),
		},
		{
			name: "tampered_manifest_sha256_mismatch",
			data: rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
				var m RunArchiveManifest
				if err := json.Unmarshal(entries["manifest.json"], &m); err != nil {
					t.Fatal(err)
				}
				m.TestName = "Tampered Name"
				updated, err := json.MarshalIndent(&m, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				entries["manifest.json"] = updated
			}),
		},
		{
			name: "unverifiable_cleared_artifact_hashes",
			data: rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
				var m RunArchiveManifest
				if err := json.Unmarshal(entries["manifest.json"], &m); err != nil {
					t.Fatal(err)
				}
				for i := range m.Artifacts {
					m.Artifacts[i].SHA256 = ""
				}
				updatedManifest, err := json.MarshalIndent(&m, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				entries["manifest.json"] = updatedManifest
				var env RunDatasetEnvelope
				if err := json.Unmarshal(entries[runDatasetFileName], &env); err != nil {
					t.Fatal(err)
				}
				env.Test.Archive.ManifestSHA256 = sha256BytesHex(updatedManifest)
				updatedEnv, err := json.MarshalIndent(&env, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				entries[runDatasetFileName] = updatedEnv
			}),
		},
		{
			name: "unverifiable_empty_artifacts_list",
			data: rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
				var m RunArchiveManifest
				if err := json.Unmarshal(entries["manifest.json"], &m); err != nil {
					t.Fatal(err)
				}
				m.Artifacts = nil
				updatedManifest, err := json.MarshalIndent(&m, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				entries["manifest.json"] = updatedManifest
				var env RunDatasetEnvelope
				if err := json.Unmarshal(entries[runDatasetFileName], &env); err != nil {
					t.Fatal(err)
				}
				env.Test.Archive.ManifestSHA256 = sha256BytesHex(updatedManifest)
				updatedEnv, err := json.MarshalIndent(&env, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				entries[runDatasetFileName] = updatedEnv
			}),
		},
		{
			name: "symlink_entry",
			data: func() []byte {
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				hdr := &zip.FileHeader{Name: "link"}
				hdr.SetMode(os.ModeSymlink | 0o777)
				fw, _ := zw.CreateHeader(hdr)
				_, _ = fw.Write([]byte("/etc/passwd"))
				_ = zw.Close()
				return buf.Bytes()
			}(),
		},
	}
	for _, tc := range badZips {
		t.Run(tc.name, func(t *testing.T) {
			b, ctype := buildMultipartDatasetUpload(t, tc.data, nil)
			resp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", b, ctype, "editor-1", editorRoles)
			if resp.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400; body=%s", tc.name, resp.Code, resp.Body.String())
			}
		})
	}

	// Size limit rejection (413 Payload Too Large).
	t.Run("oversized_upload", func(t *testing.T) {
		t.Setenv("APEXLOAD_RUN_DATASET_IMPORT_MAX_BYTES", fmt.Sprintf("%d", 256))
		b, ctype := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), nil)
		resp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", b, ctype, "editor-1", editorRoles)
		if resp.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized import status = %d, want 413; body=%s", resp.Code, resp.Body.String())
		}
	})

	// Rollback on archive persistence failure leaves no orphan archive directory or test row.
	t.Run("rollback_on_archive_save_failure", func(t *testing.T) {
		rollbackArchiveRoot := t.TempDir()
		t.Setenv("APEXLOAD_ARCHIVE_DIR", rollbackArchiveRoot)
		failStore := &failingArchiveImportStore{SQLiteStore: seed.store, err: errors.New("simulated archive table write failure")}
		rollbackServer := NewServer(ServerConfig{Store: failStore})
		enableTrustedHeaderAuth(t, rollbackServer)
		beforeTests, err := seed.store.ListTests("project-alpha", nil)
		if err != nil {
			t.Fatal(err)
		}
		b, ctype := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), map[string]string{"name": "Should Rollback"})
		resp := doTestRequest(t, rollbackServer, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", b, ctype, "editor-1", editorRoles)
		if resp.Code != http.StatusInternalServerError {
			t.Fatalf("rollback failure status = %d, want 500; body=%s", resp.Code, resp.Body.String())
		}
		entries, err := os.ReadDir(rollbackArchiveRoot)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected zero orphan archive directories after rollback, found %d", len(entries))
		}
		afterTests, err := seed.store.ListTests("project-alpha", nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(afterTests) != len(beforeTests) {
			t.Fatalf("expected test row rolled back (count %d -> %d)", len(beforeTests), len(afterTests))
		}
	})

	// Portable dataset envelopes exceeding 8 MiB (e.g. 30+ minute runs with rich interval history) import cleanly,
	// while oversized manifest.json (>8 MiB) still fails with a logical entry name rather than a redacted temp path.
	t.Run("large_run_dataset_envelope_above_8mib_succeeds_and_oversized_manifest_names_entry", func(t *testing.T) {
		largeEnvelopeZip := rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
			var env RunDatasetEnvelope
			if err := json.Unmarshal(entries[runDatasetFileName], &env); err != nil {
				t.Fatal(err)
			}
			// Inflate ReportAnnotations commentary so run_dataset.json exceeds maxArchiveManifestDownloadBytes (8 MiB)
			// without creating thousands of SQLite history inserts in a unit test.
			if env.ReportAnnotations == nil {
				env.ReportAnnotations = map[string]*ReportAnnotations{}
			}
			env.ReportAnnotations["executive"] = &ReportAnnotations{
				TestID:             env.Test.ID,
				Profile:            "executive",
				Title:              "Large Envelope Commentary",
				ExecutiveNarrative: strings.Repeat("steady-state soap step summary ", 300_000), // ~9.3 MB
				SectionComments:    map[string]string{},
			}
			encoded, err := json.Marshal(&env)
			if err != nil {
				t.Fatal(err)
			}
			if int64(len(encoded)) <= maxArchiveManifestDownloadBytes {
				t.Fatalf("expected encoded run_dataset.json (%d) > %d", len(encoded), maxArchiveManifestDownloadBytes)
			}
			entries[runDatasetFileName] = encoded
		})
		bLarge, ctLarge := buildMultipartDatasetUpload(t, largeEnvelopeZip, map[string]string{"name": "Large Envelope Run"})
		respLarge := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", bLarge, ctLarge, "editor-1", editorRoles)
		if respLarge.Code != http.StatusCreated {
			t.Fatalf("large run_dataset.json import status = %d, want 201; body=%s", respLarge.Code, respLarge.Body.String())
		}

		oversizedManifestZip := rewriteZip(func(entries map[string][]byte, _ func(*zip.Writer)) {
			delete(entries, runDatasetFileName)
			entries["manifest.json"] = []byte(`{"schema_version":"apexload.archive.v4","pad":"` + strings.Repeat("m", int(maxArchiveManifestDownloadBytes)+1024) + `"}`)
		})
		bManifest, ctManifest := buildMultipartDatasetUpload(t, oversizedManifestZip, nil)
		respManifest := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", bManifest, ctManifest, "editor-1", editorRoles)
		if respManifest.Code != http.StatusBadRequest {
			t.Fatalf("oversized manifest.json status = %d, want 400; body=%s", respManifest.Code, respManifest.Body.String())
		}
		if !strings.Contains(respManifest.Body.String(), "archive entry manifest.json") || strings.Contains(respManifest.Body.String(), "[REDACTED]") {
			t.Fatalf("expected logical archive entry name without redacted temp path, got body=%s", respManifest.Body.String())
		}
	})

	// Archived target release rejected (409 Conflict).
	t.Run("archived_target_release_rejected", func(t *testing.T) {
		archivedAt := time.Now().UTC().Add(-time.Hour)
		if err := seed.store.SaveRelease(&storage.Release{
			ID:            "rel-alpha-archived",
			Name:          "Archived Release",
			ApplicationID: "app-alpha",
			ProjectID:     "project-alpha",
			CreatedAt:     archivedAt.Add(-time.Hour),
			UpdatedAt:     archivedAt,
			ArchivedAt:    &archivedAt,
		}); err != nil {
			t.Fatalf("SaveRelease archived: %v", err)
		}
		b, ctype := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), map[string]string{
			"application_id": "app-alpha",
			"release_id":     "rel-alpha-archived",
		})
		resp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", b, ctype, "editor-1", editorRoles)
		if resp.Code != http.StatusConflict {
			t.Fatalf("archived target release status = %d, want 409; body=%s", resp.Code, resp.Body.String())
		}
	})

	// Mixed-case Multipart/Form-Data Content-Type still triggers dataset import limits and succeeds.
	t.Run("case_insensitive_multipart_header", func(t *testing.T) {
		b, ctype := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), map[string]string{"name": "Mixed Case Multipart Import"})
		mixedCT := strings.Replace(ctype, "multipart/form-data", "Multipart/Form-Data", 1)
		resp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", b, mixedCT, "editor-1", editorRoles)
		if resp.Code != http.StatusCreated {
			t.Fatalf("mixed-case multipart import status = %d, want 201; body=%s", resp.Code, resp.Body.String())
		}
		t.Setenv("APEXLOAD_RUN_DATASET_IMPORT_MAX_BYTES", "256")
		bSmall, ctypeSmall := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), nil)
		mixedSmallCT := strings.Replace(ctypeSmall, "multipart/form-data", "Multipart/Form-Data", 1)
		limitResp := doTestRequest(t, seed.server, http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", bSmall, mixedSmallCT, "editor-1", editorRoles)
		if limitResp.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("mixed-case oversized multipart import status = %d, want 413; body=%s", limitResp.Code, limitResp.Body.String())
		}
	})

	// Total request limit exceeded mid-part returns 413 Request Entity Too Large (both file and field reads).
	t.Run("mid_part_total_request_limit_returns_413", func(t *testing.T) {
		bFile, ctFile := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), nil)
		reqFile := httptest.NewRequest(http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", nil)
		reqFile.Header.Set("Content-Type", ctFile)
		reqFile.Body = http.MaxBytesReader(httptest.NewRecorder(), io.NopCloser(bytes.NewReader(bFile.Bytes())), int64(bFile.Len()-25))
		_, cleanupFile, statusErr := readRunDatasetImportRequest(reqFile)
		if cleanupFile != nil {
			cleanupFile()
		}
		var httpErr runDatasetHTTPStatusError
		if !errors.As(statusErr, &httpErr) || httpErr.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("mid-file MaxBytesReader error = %v, want HTTP 413", statusErr)
		}

		bField, ctField := buildMultipartDatasetUpload(t, viewerExport.Body.Bytes(), map[string]string{"name": strings.Repeat("x", 1024)})
		reqField := httptest.NewRequest(http.MethodPost, "/api/v1/tests/import?project_id=project-alpha", nil)
		reqField.Header.Set("Content-Type", ctField)
		reqField.Body = http.MaxBytesReader(httptest.NewRecorder(), io.NopCloser(bytes.NewReader(bField.Bytes())), 128)
		_, cleanupField, statusErrField := readRunDatasetImportRequest(reqField)
		if cleanupField != nil {
			cleanupField()
		}
		var httpErrField runDatasetHTTPStatusError
		if !errors.As(statusErrField, &httpErrField) || httpErrField.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("mid-field MaxBytesReader error = %v, want HTTP 413", statusErrField)
		}
	})
}

func TestComputeImportedArchiveTrendPointJSONObjectBackend(t *testing.T) {
	seed := createRichRunDatasetFixture(t)
	objRecord := cloneRunArchiveRecord(seed.archive)
	objRecord.ArchiveBackend = archiveBackendS3
	objRecord.ArchiveURI = "s3://nonexistent-bucket/" + seed.test.ID
	objRecord.ManifestURI = "s3://nonexistent-bucket/" + seed.test.ID + "/manifest.json"

	trendJSON := computeImportedArchiveTrendPointJSON(seed.test, objRecord, seed.archive.ArchivePath)
	if strings.TrimSpace(trendJSON) == "" {
		t.Fatalf("expected TrendPointJSON computed from local archiveDir even with S3 ArchiveBackend")
	}
	var pt ReleaseTrendPoint
	if err := json.Unmarshal([]byte(trendJSON), &pt); err != nil {
		t.Fatalf("expected valid trend point JSON, got err=%v (%s)", err, trendJSON)
	}
	if objRecord.ArchiveBackend != archiveBackendS3 || !strings.HasPrefix(objRecord.ArchiveURI, "s3://") {
		t.Fatalf("expected caller archive record unmodified, got %+v", objRecord)
	}
}
