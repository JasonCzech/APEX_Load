package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestGetTestManifestBuildsLiveConfigurationAndRuntimeChanges(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()

	createdAt := time.Date(2026, 6, 7, 14, 0, 0, 0, time.UTC)
	if err := store.SaveProject(&storage.Project{ID: "project-1", Name: "Project 1", CreatedAt: createdAt, UpdatedAt: createdAt}); err != nil {
		t.Fatalf("SaveProject returned error: %v", err)
	}
	initialGroups := []TestGroup{{
		Name:       "buyers",
		ScriptID:   "script-1",
		ScriptName: "Checkout Flow",
		Protocol:   "http",
		VUsers:     10,
		RampUp:     "1m",
		RampDown:   "30s",
	}}
	if err := store.SaveTest(&storage.TestRecord{
		ID:             "test-live-manifest",
		RefKey:         "RUN-20260607-001",
		Name:           "Checkout Run",
		Status:         "RUNNING",
		ProjectID:      "project-1",
		TotalVUsers:    10,
		Duration:       int64(5 * time.Minute),
		StartTime:      createdAt,
		Groups:         initialGroups,
		Assignment:     &GeneratorAssignmentSettings{Mode: "specific_hosts", SelectedTargets: []string{"generator-a"}},
		TrafficProfile: trafficProfileForStorage(testTrafficProfile("tps")),
	}); err != nil {
		t.Fatalf("SaveTest returned error: %v", err)
	}

	runner := NewTestRunner(2, NewHub(), store)
	runner.mu.Lock()
	test := runner.tests["test-live-manifest"]
	test.Status = "RUNNING"
	test.Groups[0].VUsers = 25
	test.TotalVUsers = 25
	test.LiveMetrics = &LiveMetrics{ActiveVUsers: 22}
	test.GeneratorShards = []GeneratorShardSummary{{Group: "buyers", Target: "generator-a", VUsers: 25, ShardStrategy: "capacity_weighted"}}
	runner.mu.Unlock()

	saveAuditEvent(t, store, &storage.AuditEvent{
		ID:               "evt-duration",
		Action:           "test.duration.adjust",
		ActorType:        "user",
		ActorSubject:     "ops@example.com",
		ActorDisplayName: "Ops User",
		ProjectID:        "project-1",
		ResourceType:     "test",
		ResourceID:       "test-live-manifest",
		Status:           "success",
		Details:          map[string]any{"duration": "10m", "api_key": "do-not-copy"},
		CreatedAt:        createdAt.Add(2 * time.Minute),
	})
	saveAuditEvent(t, store, &storage.AuditEvent{
		ID:               "evt-start",
		Action:           "test.start",
		ActorType:        "user",
		ActorSubject:     "ops@example.com",
		ActorDisplayName: "Ops User",
		ProjectID:        "project-1",
		ResourceType:     "test",
		ResourceID:       "RUN-20260607-001",
		Status:           "success",
		Details:          map[string]any{"status": "RUNNING"},
		CreatedAt:        createdAt.Add(time.Minute),
	})

	manifest, err := runner.GetTestManifest("test-live-manifest")
	if err != nil {
		t.Fatalf("GetTestManifest returned error: %v", err)
	}
	if manifest.Source != "live" {
		t.Fatalf("manifest source = %q, want live", manifest.Source)
	}
	if manifest.InitialConfiguration.TotalVUsers != 10 {
		t.Fatalf("initial total vusers = %d, want 10", manifest.InitialConfiguration.TotalVUsers)
	}
	if manifest.InitialConfiguration.TrafficProfile == nil || manifest.CurrentConfiguration.TrafficProfile == nil {
		t.Fatalf("traffic profile missing from manifest configurations: %#v", manifest)
	}
	if manifest.InitialConfigurationProvenance.Source != testRunManifestInitialConfigurationStoredTestRecord || manifest.InitialConfigurationProvenance.Immutable {
		t.Fatalf("initial configuration provenance = %#v, want mutable stored test record", manifest.InitialConfigurationProvenance)
	}
	if !containsWarning(manifest.Warnings, "stored test record is mutable") {
		t.Fatalf("warnings = %#v, want mutable stored-record warning", manifest.Warnings)
	}
	if manifest.CurrentConfiguration.TotalVUsers != 25 || manifest.CurrentConfiguration.ActiveVUsers != 22 {
		t.Fatalf("current config = %#v, want total 25 active 22", manifest.CurrentConfiguration)
	}
	if len(manifest.Scripts) != 1 || manifest.Scripts[0].VUsers != 25 {
		t.Fatalf("scripts = %#v, want current script VUsers 25", manifest.Scripts)
	}
	if len(manifest.LoadGenerators.GeneratorShards) != 1 || manifest.LoadGenerators.GeneratorShards[0].Target != "generator-a" {
		t.Fatalf("generator shards = %#v, want generator-a", manifest.LoadGenerators.GeneratorShards)
	}
	if len(manifest.RuntimeChanges) != 2 {
		t.Fatalf("runtime changes = %#v, want 2", manifest.RuntimeChanges)
	}
	if manifest.RuntimeChanges[0].Action != "test.start" || manifest.RuntimeChanges[1].Action != "test.duration.adjust" {
		t.Fatalf("runtime changes not chronological: %#v", manifest.RuntimeChanges)
	}
	if _, leaked := manifest.RuntimeChanges[1].Details["api_key"]; leaked {
		t.Fatalf("unsafe audit detail leaked into manifest: %#v", manifest.RuntimeChanges[1].Details)
	}
}

func TestGetTestManifestMarksRetainedStateFallbackMutable(t *testing.T) {
	runner := NewTestRunner(2, NewHub(), nil)
	test := &ManagedTest{
		ID:          "test-retained-manifest",
		Name:        "Retained Run",
		Status:      "QUEUED",
		ProjectID:   "project-1",
		TotalVUsers: 17,
		Duration:    3 * time.Minute,
		DurationStr: "3m0s",
		CreatedAt:   time.Date(2026, 6, 7, 14, 0, 0, 0, time.UTC),
		Groups: []TestGroup{{
			Name:       "buyers",
			ScriptID:   "script-1",
			ScriptName: "Checkout Flow",
			Protocol:   "http",
			VUsers:     17,
		}},
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	manifest, err := runner.GetTestManifest(test.ID)
	if err != nil {
		t.Fatalf("GetTestManifest returned error: %v", err)
	}
	if manifest.InitialConfigurationProvenance.Source != testRunManifestInitialConfigurationRetainedRunState || manifest.InitialConfigurationProvenance.Immutable {
		t.Fatalf("initial configuration provenance = %#v, want mutable retained run state", manifest.InitialConfigurationProvenance)
	}
	if manifest.InitialConfiguration.TotalVUsers != 17 || len(manifest.InitialConfiguration.Groups) != 1 {
		t.Fatalf("initial configuration = %#v, want retained run values", manifest.InitialConfiguration)
	}
	if !containsWarning(manifest.Warnings, "initial configuration mirrors current retained run state") {
		t.Fatalf("warnings = %#v, want retained-state warning", manifest.Warnings)
	}
}

func TestTestManifestArchiveArtifactAndFallback(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", filepath.Join(t.TempDir(), "archives"))

	runner := NewTestRunner(2, NewHub(), store)
	completedAt := time.Date(2026, 6, 7, 15, 0, 0, 0, time.UTC)
	if err := store.SaveProject(&storage.Project{ID: "project-1", Name: "Project 1", CreatedAt: completedAt, UpdatedAt: completedAt}); err != nil {
		t.Fatalf("SaveProject returned error: %v", err)
	}
	test := &ManagedTest{
		ID:          "test-archived-manifest",
		Name:        "Archived Run",
		Status:      "COMPLETE",
		ProjectID:   "project-1",
		TotalVUsers: 20,
		Duration:    5 * time.Minute,
		DurationStr: "5m0s",
		CreatedAt:   completedAt.Add(-5 * time.Minute),
		EndedAt:     &completedAt,
		Groups: []TestGroup{{
			Name:       "buyers",
			ScriptID:   "script-1",
			ScriptName: "Checkout Flow",
			Protocol:   "http",
			VUsers:     20,
		}},
	}
	saveStoredManifestTest(t, store, test)
	if err := store.CreateTestNote(&storage.TestNote{
		ID:        "manifest-note-1",
		TestID:    test.ID,
		Body:      "# During Run\n\nLatency elevated during ramp.",
		CreatedBy: "operator",
		UpdatedBy: "operator",
	}); err != nil {
		t.Fatalf("CreateTestNote returned error: %v", err)
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	writer, err := newRunArchiveWriter(test, buildRunArchiveProvenance(runner, test))
	if err != nil {
		t.Fatalf("newRunArchiveWriter returned error: %v", err)
	}
	// Runtime controls mutate the retained ManagedTest and the final enriched
	// archive provenance. The separately captured initial provenance must remain
	// the configuration that recording started with.
	runner.mu.Lock()
	test.TotalVUsers = 45
	test.Duration = 12 * time.Minute
	test.DurationStr = "12m0s"
	test.Groups[0].VUsers = 45
	runner.mu.Unlock()
	writer.RefreshProvenance(buildRunArchiveProvenance(runner, test))
	record, err := writer.Finalize("COMPLETE", completedAt, "", false, false, nil)
	if err != nil {
		t.Fatalf("Finalize returned error: %v", err)
	}
	if err := runner.persistTestManifestArtifact(test, record); err != nil {
		t.Fatalf("persistTestManifestArtifact returned error: %v", err)
	}
	runner.mu.Lock()
	runner.archives[test.ID] = record
	runner.mu.Unlock()

	archiveManifest, err := loadRunArchiveManifest(record.ManifestPath)
	if err != nil {
		t.Fatalf("loadRunArchiveManifest returned error: %v", err)
	}
	if archiveManifest.TestManifestFile != testRunManifestFileName {
		t.Fatalf("archive manifest test_manifest_file = %q, want %q", archiveManifest.TestManifestFile, testRunManifestFileName)
	}
	if archiveManifest.TestNotesFile != testNotesArchiveFileName {
		t.Fatalf("archive manifest test_notes_file = %q, want %q", archiveManifest.TestNotesFile, testNotesArchiveFileName)
	}
	artifacts, err := archiveManifestArtifactNames(archiveManifest)
	if err != nil {
		t.Fatalf("archiveManifestArtifactNames returned error: %v", err)
	}
	if _, ok := artifacts[testNotesArchiveFileName]; !ok {
		t.Fatalf("artifact allowlist does not include %q: %#v", testNotesArchiveFileName, artifacts)
	}
	var notesArtifact testNotesArchiveArtifact
	notesData, err := os.ReadFile(filepath.Join(record.ArchivePath, testNotesArchiveFileName))
	if err != nil {
		t.Fatalf("read test notes artifact: %v", err)
	}
	if err := json.Unmarshal(notesData, &notesArtifact); err != nil {
		t.Fatalf("decode test notes artifact: %v", err)
	}
	if notesArtifact.TestID != test.ID || len(notesArtifact.Notes) != 1 || notesArtifact.Notes[0].Body != "# During Run\n\nLatency elevated during ramp." {
		t.Fatalf("test notes artifact = %#v", notesArtifact)
	}
	persisted, err := runner.GetTestManifest(test.ID)
	if err != nil {
		t.Fatalf("GetTestManifest persisted returned error: %v", err)
	}
	if persisted.Source != "archive" {
		t.Fatalf("persisted manifest source = %q, want archive", persisted.Source)
	}
	if persisted.InitialConfigurationProvenance.Source != testRunManifestInitialConfigurationArchiveProvenance || !persisted.InitialConfigurationProvenance.Immutable {
		t.Fatalf("persisted initial configuration provenance = %#v, want immutable archive provenance", persisted.InitialConfigurationProvenance)
	}
	if persisted.InitialConfiguration.TotalVUsers != 20 || persisted.InitialConfiguration.Duration != "5m0s" || len(persisted.InitialConfiguration.Groups) != 1 || persisted.InitialConfiguration.Groups[0].VUsers != 20 {
		t.Fatalf("persisted initial configuration = %#v, want pre-runtime values", persisted.InitialConfiguration)
	}
	if persisted.CurrentConfiguration.TotalVUsers != 45 || persisted.CurrentConfiguration.Duration != "12m0s" || len(persisted.CurrentConfiguration.Groups) != 1 || persisted.CurrentConfiguration.Groups[0].VUsers != 45 {
		t.Fatalf("persisted current configuration = %#v, want runtime-adjusted values", persisted.CurrentConfiguration)
	}
	if persisted.Archive == nil || persisted.Archive.TestManifestFile != testRunManifestFileName {
		t.Fatalf("persisted archive info = %#v, want test manifest file", persisted.Archive)
	}
	if persisted.Archive.TestNotesFile != testNotesArchiveFileName {
		t.Fatalf("persisted archive test_notes_file = %q, want %q", persisted.Archive.TestNotesFile, testNotesArchiveFileName)
	}

	fallbackTest := &ManagedTest{
		ID:          "test-archive-fallback",
		Name:        "Fallback Run",
		Status:      "COMPLETE",
		ProjectID:   "project-1",
		TotalVUsers: 5,
		Duration:    time.Minute,
		DurationStr: "1m0s",
		CreatedAt:   completedAt.Add(-time.Minute),
		EndedAt:     &completedAt,
		Groups:      []TestGroup{{Name: "api", ScriptID: "script-2", ScriptName: "API Flow", Protocol: "http", VUsers: 5}},
	}
	saveStoredManifestTest(t, store, fallbackTest)
	fallbackDir := filepath.Join(t.TempDir(), "old-archive")
	if err := os.MkdirAll(fallbackDir, 0o755); err != nil {
		t.Fatalf("create fallback archive dir: %v", err)
	}
	fallbackManifestPath := filepath.Join(fallbackDir, "manifest.json")
	if err := writeIndentedJSONFile(fallbackManifestPath, RunArchiveManifest{
		SchemaVersion: archiveSchemaVersion,
		TestID:        fallbackTest.ID,
		TestName:      fallbackTest.Name,
		Status:        "COMPLETE",
		CompletedAt:   completedAt,
		Provenance:    buildRunArchiveProvenance(runner, fallbackTest),
	}); err != nil {
		t.Fatalf("write fallback archive manifest: %v", err)
	}
	fallbackRecord := &storage.RunArchiveRecord{
		TestID:        fallbackTest.ID,
		SchemaVersion: archiveSchemaVersion,
		ArchivePath:   fallbackDir,
		ManifestPath:  fallbackManifestPath,
		CreatedAt:     fallbackTest.CreatedAt,
		CompletedAt:   completedAt,
	}
	runner.mu.Lock()
	runner.tests[fallbackTest.ID] = fallbackTest
	runner.archives[fallbackTest.ID] = fallbackRecord
	runner.mu.Unlock()

	fallback, err := runner.GetTestManifest(fallbackTest.ID)
	if err != nil {
		t.Fatalf("GetTestManifest fallback returned error: %v", err)
	}
	if fallback.Source != "archive_fallback" {
		t.Fatalf("fallback source = %q, want archive_fallback", fallback.Source)
	}
	if fallback.InitialConfigurationProvenance.Source != testRunManifestInitialConfigurationArchiveProvenance || fallback.InitialConfigurationProvenance.Immutable {
		t.Fatalf("fallback initial configuration provenance = %#v, want mutable legacy archive provenance", fallback.InitialConfigurationProvenance)
	}
	if !containsWarning(fallback.Warnings, "archive does not contain a persisted test_manifest.json") {
		t.Fatalf("fallback warnings = %#v, want old archive warning", fallback.Warnings)
	}
	if !containsWarning(fallback.Warnings, "archive predates immutable initial provenance") {
		t.Fatalf("fallback warnings = %#v, want legacy provenance warning", fallback.Warnings)
	}
}

func saveAuditEvent(t *testing.T, store *storage.SQLiteStore, event *storage.AuditEvent) {
	t.Helper()
	if err := store.SaveAuditEvent(event); err != nil {
		t.Fatalf("SaveAuditEvent returned error: %v", err)
	}
}

func TestWriteIndentedJSONFileAtomicReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(path, []byte(`{"old":true}`), 0o644); err != nil {
		t.Fatalf("write original: %v", err)
	}
	if err := writeIndentedJSONFile(path, map[string]any{"new": true}); err != nil {
		t.Fatalf("writeIndentedJSONFile returned error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read replaced file: %v", err)
	}
	if !strings.Contains(string(data), `"new": true`) || strings.Contains(string(data), `"old": true`) {
		t.Fatalf("replaced content = %s", string(data))
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".manifest.json.tmp-*"))
	if err != nil {
		t.Fatalf("glob temp files: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
}

func saveStoredManifestTest(t *testing.T, store *storage.SQLiteStore, test *ManagedTest) {
	t.Helper()
	if err := store.SaveTest(buildManagedTestRecord(test)); err != nil {
		t.Fatalf("SaveTest returned error: %v", err)
	}
}

func containsWarning(warnings []string, fragment string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning, fragment) {
			return true
		}
	}
	return false
}

func TestGetTestManifestIncludesLiveInputsAndReflectsPreStartPut(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedGroupSettingsTest(t, server)

	view, err := server.runner.GetTestGroupParametersView(test.ID, "Buyers")
	if err != nil {
		t.Fatalf("GetTestGroupParametersView: %v", err)
	}
	next := cloneScriptParameters(view.Parameters)
	next[1].Selection = "sequential"
	body, err := json.Marshal(map[string]any{
		"expected_revision": view.Revision,
		"parameters":        next,
	})
	if err != nil {
		t.Fatalf("marshal PUT body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tests/"+test.ID+"/groups/Buyers/parameters", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT parameters = %d, body=%s", rec.Code, rec.Body.String())
	}

	manifest, err := server.runner.GetTestManifest(test.ID)
	if err != nil {
		t.Fatalf("GetTestManifest: %v", err)
	}
	if manifest.Inputs == nil || manifest.CurrentConfiguration.Inputs == nil {
		t.Fatalf("expected live manifest and current_configuration inputs, got top=%v current=%v", manifest.Inputs, manifest.CurrentConfiguration.Inputs)
	}
	if len(manifest.Inputs.Groups) != 1 {
		t.Fatalf("manifest.Inputs.Groups = %d, want 1", len(manifest.Inputs.Groups))
	}
	var region *EffectiveParameter
	for i := range manifest.Inputs.Groups[0].Parameters {
		if manifest.Inputs.Groups[0].Parameters[i].Name == "Region" {
			region = &manifest.Inputs.Groups[0].Parameters[i]
			break
		}
	}
	if region == nil {
		t.Fatalf("Region missing from manifest.Inputs.Groups[0].Parameters: %+v", manifest.Inputs.Groups[0].Parameters)
	}
	if region.Effective.Selection != "sequential" {
		t.Fatalf("Region effective selection = %q, want sequential", region.Effective.Selection)
	}
	if region.OverriddenFields["selection"] != parameterPatchLayerRun {
		t.Fatalf("Region OverriddenFields[selection] = %q, want run", region.OverriddenFields["selection"])
	}
}

func TestGetTestManifestFreezesInitialInputsAfterStart(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	runner := NewTestRunner(2, NewHub(), store)
	now := time.Date(2026, 6, 8, 10, 0, 0, 0, time.UTC)
	if err := store.SaveProject(&storage.Project{ID: "project-1", Name: "Project 1", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	script := &dsl.Script{
		Parameters: []dsl.Parameter{{
			Name:      "Region",
			Type:      "list",
			Values:    []string{"us-east", "eu-west"},
			Selection: "random",
		}},
	}
	test := &ManagedTest{
		ID:          "test-frozen-inputs",
		Name:        "Frozen Inputs",
		Status:      "RUNNING",
		ProjectID:   "project-1",
		TotalVUsers: 5,
		Duration:    time.Minute,
		DurationStr: "1m0s",
		CreatedAt:   now,
		StartedAt:   &now,
		Groups: []TestGroup{{
			Name:       "Buyers",
			ScriptID:   "script-1",
			ScriptName: "Buyers Script",
			Protocol:   "http",
			VUsers:     5,
			script:     script,
			ParameterOverrideSources: map[string]map[string]string{
				"Region": {"selection": parameterPatchLayerScenario},
			},
		}},
	}
	initialProv := buildRunArchiveProvenance(runner, test)
	test.initialArchiveProvenance = &initialProv
	saveStoredManifestTest(t, store, test)

	// Simulate post-start mutation on the live ManagedTest.
	test.Groups[0].script = cloneScriptWithParameters(script, []dsl.Parameter{{
		Name:      "Region",
		Type:      "list",
		Values:    []string{"ap-south"},
		Selection: "sequential",
	}})
	test.Groups[0].ParameterOverrideSources = map[string]map[string]string{
		"Region": {"selection": parameterPatchLayerRun},
	}

	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	manifest, err := runner.GetTestManifest(test.ID)
	if err != nil {
		t.Fatalf("GetTestManifest: %v", err)
	}
	if manifest.Inputs == nil || manifest.InitialConfiguration.Inputs == nil {
		t.Fatalf("expected frozen inputs on manifest and initial configuration")
	}
	gotFrozen := manifest.Inputs.Groups[0].Parameters[0]
	if gotFrozen.Effective.Selection != "random" || gotFrozen.OverriddenFields["selection"] != parameterPatchLayerScenario {
		t.Fatalf("manifest.Inputs mutated after start: effective=%+v sources=%+v", gotFrozen.Effective, gotFrozen.OverriddenFields)
	}
	if gotInit := manifest.InitialConfiguration.Inputs.Groups[0].Parameters[0]; gotInit.Effective.Selection != "random" {
		t.Fatalf("initial configuration inputs mutated after start: %+v", gotInit.Effective)
	}
	if gotCurrent := manifest.CurrentConfiguration.Inputs.Groups[0].Parameters[0]; gotCurrent.Effective.Selection != "sequential" {
		t.Fatalf("current configuration selection = %q, want sequential", gotCurrent.Effective.Selection)
	}
}

func TestMaskTestRunManifestRedactsAndBoundsInputs(t *testing.T) {
	makeLargeSnapshot := func() *RunInputsSnapshot {
		buildGroup := func(name string) EffectiveInputsGroup {
			params := make([]EffectiveParameter, 0, maxManifestInputsParameters+15)
			params = append(params, EffectiveParameter{
				Name: "api_token",
				Script: &dsl.Parameter{
					Name:   "api_token",
					Type:   "list",
					Values: []string{"super-secret-value-123"},
				},
				Effective: dsl.Parameter{
					Name:   "api_token",
					Type:   "list",
					Values: []string{"super-secret-value-123"},
				},
			})
			params = append(params, EffectiveParameter{
				Name: "auth_header",
				Effective: dsl.Parameter{
					Name:   "auth_header",
					Type:   "list",
					Values: []string{"Bearer topsecret.jwt.token"},
				},
			})
			params = append(params, EffectiveParameter{
				Name: "oversized",
				Effective: dsl.Parameter{
					Name:   "oversized",
					Type:   "list",
					Values: []string{strings.Repeat("x", maxManifestInlinePreviewLen+50)},
				},
			})
			manyValues := make([]string, maxManifestParameterValues+30)
			for i := range manyValues {
				manyValues[i] = fmt.Sprintf("val-%02d", i)
			}
			params = append(params, EffectiveParameter{
				Name: "many_values",
				Effective: dsl.Parameter{
					Name:   "many_values",
					Type:   "list",
					Values: manyValues,
				},
			})
			for i := len(params); i < maxManifestInputsParameters+15; i++ {
				params = append(params, EffectiveParameter{
					Name: fmt.Sprintf("p_%03d", i),
					Effective: dsl.Parameter{
						Name: "p",
						Type: "list",
					},
				})
			}
			dataNeeds := make([]EffectiveDataNeed, 0, maxManifestInputsDataNeeds+10)
			for i := 0; i < maxManifestInputsDataNeeds+10; i++ {
				dataNeeds = append(dataNeeds, EffectiveDataNeed{
					Alias:  fmt.Sprintf("ds_%03d", i),
					Source: "script",
				})
			}
			return EffectiveInputsGroup{
				Name:       name,
				ScriptID:   "script-1",
				Data:       dataNeeds,
				Parameters: params,
			}
		}
		return &RunInputsSnapshot{
			Groups: []EffectiveInputsGroup{
				buildGroup("Buyers"),
				buildGroup("Sellers"),
			},
		}
	}

	bound := boundRunInputsSnapshot(makeLargeSnapshot())
	if bound == nil || !bound.Truncated {
		t.Fatalf("boundRunInputsSnapshot Truncated = %v, want true", bound)
	}
	if len(bound.Groups) != 2 {
		t.Fatalf("len(bound.Groups) = %d, want 2", len(bound.Groups))
	}
	for gi, grp := range bound.Groups {
		if len(grp.Parameters) != maxManifestInputsParameters {
			t.Fatalf("bound.Groups[%d] len(Parameters)=%d, want %d", gi, len(grp.Parameters), maxManifestInputsParameters)
		}
		if len(grp.Data) != maxManifestInputsDataNeeds {
			t.Fatalf("bound.Groups[%d] len(Data)=%d, want %d", gi, len(grp.Data), maxManifestInputsDataNeeds)
		}
		for pi, p := range grp.Parameters {
			if p.Script != nil {
				t.Fatalf("bound.Groups[%d].Parameters[%d].Script = %+v, want nil", gi, pi, p.Script)
			}
		}
		if got := len(grp.Parameters[3].Effective.Values); got != maxManifestParameterValues {
			t.Fatalf("bound.Groups[%d] many_values len=%d, want %d", gi, got, maxManifestParameterValues)
		}
		if got := len(grp.Parameters[2].Effective.Values[0]); got > maxManifestInlinePreviewLen {
			t.Fatalf("bound.Groups[%d] oversized preview length=%d, want <= %d", gi, got, maxManifestInlinePreviewLen)
		}
	}

	raw := &TestRunManifest{
		TestID: "test-mask-bounds",
		InitialConfiguration: TestRunManifestConfiguration{
			Inputs: makeLargeSnapshot(),
		},
		CurrentConfiguration: TestRunManifestConfiguration{
			Inputs: makeLargeSnapshot(),
		},
		Inputs: makeLargeSnapshot(),
	}
	masked := maskTestRunManifest(raw)

	for _, snap := range []*RunInputsSnapshot{masked.Inputs, masked.InitialConfiguration.Inputs, masked.CurrentConfiguration.Inputs} {
		if snap == nil {
			t.Fatal("expected non-nil masked inputs snapshot")
		}
		if !snap.Truncated {
			t.Fatalf("Truncated=%v, want true", snap.Truncated)
		}
		if len(snap.Groups) != 2 {
			t.Fatalf("len(snap.Groups)=%d, want 2", len(snap.Groups))
		}
		for gi := range snap.Groups {
			if len(snap.Groups[gi].Parameters) != maxManifestInputsParameters {
				t.Fatalf("group[%d] len(Parameters)=%d, want %d", gi, len(snap.Groups[gi].Parameters), maxManifestInputsParameters)
			}
			if len(snap.Groups[gi].Data) != maxManifestInputsDataNeeds {
				t.Fatalf("group[%d] len(Data)=%d, want %d", gi, len(snap.Groups[gi].Data), maxManifestInputsDataNeeds)
			}
			if got := snap.Groups[gi].Parameters[0].Effective.Values[0]; got != scrub.Redacted {
				t.Fatalf("group[%d] api_token effective value = %q, want %q", gi, got, scrub.Redacted)
			}
			if snap.Groups[gi].Parameters[0].Script != nil {
				t.Fatalf("group[%d] api_token script = %+v, want nil in masked manifest snapshot", gi, snap.Groups[gi].Parameters[0].Script)
			}
			// Masked as the editable projection masks it: the scheme stays.
			if got := snap.Groups[gi].Parameters[1].Effective.Values[0]; got != "Bearer "+maskedScriptSecret {
				t.Fatalf("group[%d] auth_header effective value = %q, want %q", gi, got, "Bearer "+maskedScriptSecret)
			}
			if got := len(snap.Groups[gi].Parameters[2].Effective.Values[0]); got > maxManifestInlinePreviewLen {
				t.Fatalf("group[%d] oversized preview length = %d, want <= %d", gi, got, maxManifestInlinePreviewLen)
			}
			if got := len(snap.Groups[gi].Parameters[3].Effective.Values); got != maxManifestParameterValues {
				t.Fatalf("group[%d] many_values len = %d, want %d", gi, got, maxManifestParameterValues)
			}
		}
	}
}

func TestGetTestManifestLegacyNilScriptOmitsInputs(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	runner := NewTestRunner(2, NewHub(), store)
	completedAt := time.Date(2026, 6, 9, 12, 0, 0, 0, time.UTC)
	if err := store.SaveProject(&storage.Project{ID: "project-1", Name: "Project 1", CreatedAt: completedAt, UpdatedAt: completedAt}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	test := &ManagedTest{
		ID:          "test-legacy-no-script",
		Name:        "Legacy Run",
		Status:      "COMPLETE",
		ProjectID:   "project-1",
		TotalVUsers: 10,
		Duration:    time.Minute,
		DurationStr: "1m0s",
		CreatedAt:   completedAt.Add(-time.Minute),
		EndedAt:     &completedAt,
		Groups: []TestGroup{{
			Name:       "Legacy",
			ScriptID:   "script-legacy",
			ScriptName: "Legacy Script",
			Protocol:   "http",
			VUsers:     10,
		}},
	}
	saveStoredManifestTest(t, store, test)
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	manifest, err := runner.GetTestManifest(test.ID)
	if err != nil {
		t.Fatalf("GetTestManifest: %v", err)
	}
	if manifest.Inputs != nil || manifest.CurrentConfiguration.Inputs != nil {
		t.Fatalf("expected legacy nil-script manifest to omit inputs, got top=%+v current=%+v", manifest.Inputs, manifest.CurrentConfiguration.Inputs)
	}
	if containsWarning(manifest.Warnings, "inputs") {
		t.Fatalf("unexpected inputs warning for legacy record: %+v", manifest.Warnings)
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("json.Marshal(manifest): %v", err)
	}
	if strings.Contains(string(encoded), `"inputs"`) {
		t.Fatalf("expected marshaled legacy manifest JSON to omit inputs key: %s", encoded)
	}
}

func TestGetTestManifestAndProvenancePreserveFrozenInputsWhenScriptUnloaded(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	runner := NewTestRunner(2, NewHub(), store)
	completedAt := time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC)
	if err := store.SaveProject(&storage.Project{ID: "project-1", Name: "Project 1", CreatedAt: completedAt, UpdatedAt: completedAt}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	script := &dsl.Script{
		Parameters: []dsl.Parameter{{
			Name:      "Region",
			Type:      "list",
			Values:    []string{"us-east"},
			Selection: "random",
		}},
	}
	test := &ManagedTest{
		ID:          "test-unloaded-script-preserves-inputs",
		Name:        "Unloaded Script Run",
		Status:      "COMPLETE",
		ProjectID:   "project-1",
		TotalVUsers: 5,
		Duration:    time.Minute,
		DurationStr: "1m0s",
		CreatedAt:   completedAt.Add(-time.Minute),
		StartedAt:   &completedAt,
		EndedAt:     &completedAt,
		Groups: []TestGroup{{
			Name:       "Buyers",
			ScriptID:   "script-1",
			ScriptName: "Buyers Script",
			Protocol:   "http",
			VUsers:     5,
			script:     script,
			ParameterOverrideSources: map[string]map[string]string{
				"Region": {"selection": parameterPatchLayerScenario},
			},
		}},
	}
	initialProv := buildRunArchiveProvenance(runner, test)
	test.initialArchiveProvenance = &initialProv
	// Unload in-memory scripts (e.g. post-completion compaction), leaving frozen provenance intact.
	test.Groups[0].script = nil
	test.Groups[0].baseScript = nil
	saveStoredManifestTest(t, store, test)

	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	prov := buildRunArchiveProvenance(runner, test)
	if prov.Inputs == nil || len(prov.Inputs.Groups) != 1 || len(prov.Inputs.Groups[0].Parameters) != 1 {
		t.Fatalf("buildRunArchiveProvenance clobbered Inputs on unloaded script: %+v", prov.Inputs)
	}
	if prov.Inputs.Groups[0].Parameters[0].Effective.Selection != "random" {
		t.Fatalf("provenance effective selection = %q, want random", prov.Inputs.Groups[0].Parameters[0].Effective.Selection)
	}

	manifest, err := runner.GetTestManifest(test.ID)
	if err != nil {
		t.Fatalf("GetTestManifest: %v", err)
	}
	if manifest.Inputs == nil || manifest.CurrentConfiguration.Inputs == nil {
		t.Fatalf("expected manifest and current_configuration inputs preserved, got top=%+v current=%+v", manifest.Inputs, manifest.CurrentConfiguration.Inputs)
	}
	if got := manifest.CurrentConfiguration.Inputs.Groups[0].Parameters[0].Effective.Selection; got != "random" {
		t.Fatalf("current configuration inputs selection = %q, want random", got)
	}
}
