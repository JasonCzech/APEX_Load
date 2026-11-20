package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestPruneRunArchiveRejectsSupersededPublicationBeforeDeletingFiles(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().UTC().Truncate(time.Microsecond)
	projectID := "retention-race-project"
	testID := "retention-race-run"
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: projectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: testID, Name: testID, Status: "COMPLETE", ProjectID: projectID, StartTime: now}); err != nil {
		t.Fatal(err)
	}
	oldRoot := filepath.Join(t.TempDir(), "old")
	newRoot := filepath.Join(t.TempDir(), "new")
	for _, root := range []string{oldRoot, newRoot} {
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, runArchiveManifestFileName), []byte(`{"test_id":"`+testID+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := &storage.RunArchiveRecord{
		TestID: testID, ArchiveBackend: archiveBackendFilesystem, ArchivePath: oldRoot,
		ManifestPath: filepath.Join(oldRoot, runArchiveManifestFileName), ManifestSHA256: "old-sha",
		CreatedAt: now.Add(-time.Hour), CompletedAt: now.Add(-time.Hour),
	}
	if err := store.SaveRunArchive(old); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 1})
	defer func() { _ = server.Shutdown(context.Background()) }()
	newer := *old
	newer.ArchivePath = newRoot
	newer.ManifestPath = filepath.Join(newRoot, runArchiveManifestFileName)
	newer.ManifestSHA256 = "new-sha"
	newer.CompletedAt = now
	if err := store.SaveRunArchive(&newer); err != nil {
		t.Fatal(err)
	}

	err = server.pruneRunArchive(context.Background(), old)
	if !errors.Is(err, errArchivePublicationChanged) {
		t.Fatalf("prune error = %v, want errArchivePublicationChanged", err)
	}
	for _, root := range []string{oldRoot, newRoot} {
		if _, err := os.Stat(root); err != nil {
			t.Fatalf("archive root %q was removed by stale prune: %v", root, err)
		}
	}
	current, err := store.GetRunArchive(testID)
	if err != nil {
		t.Fatal(err)
	}
	if current.ManifestSHA256 != newer.ManifestSHA256 || current.ArchivePath != newer.ArchivePath {
		t.Fatalf("current archive = %+v, want newer publication %+v", current, newer)
	}
	if _, err := store.GetArchiveCleanupJob(testID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cleanup job lookup err = %v, want sql.ErrNoRows", err)
	}
}

// A cached archive record keeps the run's nanosecond clock; PostgreSQL stored
// its publication times at microseconds.
func TestSameRunArchiveRecordVersionComparesTimesAtStoreResolution(t *testing.T) {
	createdAt := time.Date(2026, time.October, 18, 12, 0, 0, 123456789, time.UTC)
	cached := &storage.RunArchiveRecord{TestID: "run", ArchivePath: "/archives/run", ManifestSHA256: "sha", CreatedAt: createdAt, CompletedAt: createdAt.Add(time.Minute)}
	stored := *cached
	stored.CreatedAt = cached.CreatedAt.Truncate(time.Microsecond)
	stored.CompletedAt = cached.CompletedAt.Truncate(time.Microsecond)
	if !sameRunArchiveRecordVersion(cached, &stored, archiveTimestampBackend(storage.StoreBackendPostgres)) {
		t.Fatal("the cached record and its PostgreSQL row are different versions")
	}
	if sameRunArchiveRecordVersion(cached, &stored, archiveTimestampBackend(storage.StoreBackendSQLite)) {
		t.Fatal("SQLite records differing below a microsecond compared equal")
	}
	stored.ManifestSHA256 = "other-sha"
	if sameRunArchiveRecordVersion(cached, &stored, archiveTimestampBackend(storage.StoreBackendPostgres)) {
		t.Fatal("a different publication compared equal")
	}
}

func TestGetRunArchiveContextEvictsHACacheWhenDurablePointerWasDeleted(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().UTC().Truncate(time.Microsecond)
	projectID := "archive-cache-project"
	testID := "archive-cache-run"
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: projectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: testID, Name: testID, Status: "COMPLETE", ProjectID: projectID, StartTime: now}); err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{
		TestID: testID, ArchiveBackend: archiveBackendFilesystem, ArchivePath: "/archives/stale",
		ManifestPath: "/archives/stale/manifest.json", ManifestSHA256: "stale-sha",
		CreatedAt: now, CompletedAt: now,
	}
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.DeleteRunArchiveIfUnchanged(record)
	if err != nil || !deleted {
		t.Fatalf("DeleteRunArchiveIfUnchanged = %v, %v", deleted, err)
	}
	runner := &TestRunner{
		tests:        map[string]*ManagedTest{testID: {ID: testID, ProjectID: projectID, Archive: cloneRunArchiveRecord(record)}},
		archives:     map[string]*storage.RunArchiveRecord{testID: cloneRunArchiveRecord(record)},
		archiveStore: store,
		leadership:   &executionLeadership{},
	}
	if got, ok := runner.GetRunArchiveContext(context.Background(), testID); ok || got != nil {
		t.Fatalf("GetRunArchiveContext = %+v, %v; want no durable archive", got, ok)
	}
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	if _, ok := runner.archives[testID]; ok {
		t.Fatal("stale archive remained in HA archive index")
	}
	if runner.tests[testID].Archive != nil {
		t.Fatalf("stale archive remained attached to test: %+v", runner.tests[testID].Archive)
	}
}

func TestPlanArchiveRetentionPruneAppliesSpecificPolicies(t *testing.T) {
	now := time.Date(2026, time.May, 18, 12, 0, 0, 0, time.UTC)
	oldCompletedAt := now.Add(-10 * 24 * time.Hour)
	recentCompletedAt := now.Add(-2 * 24 * time.Hour)
	settings := ArchiveRetentionSettings{
		Enabled:              true,
		DefaultRetentionDays: 30,
		Policies: []ArchiveRetentionPolicy{{
			Name:            "failed-checkout",
			ProjectID:       "checkout",
			RunStatus:       "FAILED",
			ArtifactType:    "bundle",
			ComplianceClass: "regulated",
			Reason:          "failed_run_short_retention",
			RetentionDays:   7,
		}},
	}
	tests := []*ManagedTest{
		{
			ID:        "old-failed",
			Status:    "FAILED",
			ProjectID: "checkout",
			Archive:   &storage.RunArchiveRecord{TestID: "old-failed", ArchivePath: "/archives/old", CompletedAt: oldCompletedAt},
		},
		{
			ID:        "recent-failed",
			Status:    "FAILED",
			ProjectID: "checkout",
			Archive:   &storage.RunArchiveRecord{TestID: "recent-failed", ArchivePath: "/archives/recent", CompletedAt: recentCompletedAt},
		},
		{
			ID:        "old-complete-default",
			Status:    "COMPLETE",
			ProjectID: "checkout",
			Archive:   &storage.RunArchiveRecord{TestID: "old-complete-default", ArchivePath: "/archives/default", CompletedAt: oldCompletedAt},
		},
	}

	candidates := planArchiveRetentionPrune(now, settings, tests)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v, want one expired failed checkout archive", candidates)
	}
	candidate := candidates[0]
	if candidate.TestID != "old-failed" || candidate.PolicyName != "failed-checkout" || candidate.RetentionDays != 7 {
		t.Fatalf("candidate = %#v", candidate)
	}
	if candidate.ComplianceClass != "regulated" || candidate.Reason != "failed_run_short_retention" {
		t.Fatalf("candidate governance = %#v, want compliance class and reason", candidate)
	}
	if !candidate.ExpiredAt.Equal(oldCompletedAt.Add(7 * 24 * time.Hour)) {
		t.Fatalf("expired at = %s, want completion + retention", candidate.ExpiredAt)
	}
}

func TestPlanArchiveRetentionPruneHonorsDisabledSetting(t *testing.T) {
	now := time.Date(2026, time.May, 18, 12, 0, 0, 0, time.UTC)
	candidates := planArchiveRetentionPrune(now, ArchiveRetentionSettings{Enabled: false, DefaultRetentionDays: 1}, []*ManagedTest{{
		ID:      "old",
		Status:  "COMPLETE",
		Archive: &storage.RunArchiveRecord{TestID: "old", ArchivePath: "/archives/old", CompletedAt: now.Add(-365 * 24 * time.Hour)},
	}})
	if candidates == nil || len(candidates) != 0 {
		t.Fatalf("candidates = %#v, want non-nil empty slice while retention disabled", candidates)
	}
}

func TestArchiveRetentionPlanAndApplyHandlersPruneExpiredArchives(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()
	if err := store.SaveProject(&storage.Project{ID: "project-a", Name: "Project A", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	settings := server.runner.GetSystemSettings()
	settings.ArchiveRetention = ArchiveRetentionSettings{
		Enabled:              true,
		DefaultRetentionDays: 1,
	}
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings returned error: %v", err)
	}

	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
	archiveDir := filepath.Join(archiveRoot, "expired-archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatalf("create archive dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveDir, "manifest.json"), []byte(`{"test_id":"expired"}`), 0o644); err != nil {
		t.Fatalf("write archive file: %v", err)
	}
	completedAt := time.Now().UTC().Add(-48 * time.Hour)
	archiveRecord := &storage.RunArchiveRecord{
		TestID: "expired", ArchiveBackend: archiveBackendFilesystem, ArchivePath: archiveDir,
		ManifestPath: filepath.Join(archiveDir, "manifest.json"), CompletedAt: completedAt,
	}
	if err := store.SaveProject(&storage.Project{ID: "project-a", Name: "Project A", CreatedAt: completedAt, UpdatedAt: completedAt}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: "expired", Name: "Expired", Status: "COMPLETE", ProjectID: "project-a", StartTime: completedAt}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRunArchive(archiveRecord); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.tests["expired"] = &ManagedTest{
		ID:        "expired",
		Name:      "Expired",
		Status:    "COMPLETE",
		ProjectID: "project-a",
		Archive:   archiveRecord,
	}
	server.runner.mu.Unlock()

	planReq := httptest.NewRequest(http.MethodPost, "/api/v1/archives/retention/plan", nil)
	planResp := httptest.NewRecorder()
	server.mux.ServeHTTP(planResp, planReq)

	if planResp.Code != http.StatusOK {
		t.Fatalf("plan status = %d, want %d body=%s", planResp.Code, http.StatusOK, planResp.Body.String())
	}
	var plan ArchiveRetentionPlanResponse
	if err := json.Unmarshal(planResp.Body.Bytes(), &plan); err != nil {
		t.Fatalf("unmarshal plan: %v", err)
	}
	if !plan.DryRun || plan.Summary.CandidateCount != 1 || len(plan.Candidates) != 1 || plan.Candidates[0].ProjectID != "project-a" {
		t.Fatalf("plan = %#v, want one dry-run candidate", plan)
	}
	if plan.Candidates[0].ComplianceClass != "standard" || plan.Candidates[0].Reason != "expired_by_policy" {
		t.Fatalf("plan candidate governance = %#v, want default compliance evidence", plan.Candidates[0])
	}
	if _, err := os.Stat(archiveDir); err != nil {
		t.Fatalf("archive should still exist after plan: %v", err)
	}

	applyReq := httptest.NewRequest(http.MethodPost, "/api/v1/archives/retention/apply", nil)
	applyResp := httptest.NewRecorder()
	server.mux.ServeHTTP(applyResp, applyReq)

	if applyResp.Code != http.StatusOK {
		t.Fatalf("apply status = %d, want %d body=%s", applyResp.Code, http.StatusOK, applyResp.Body.String())
	}
	var applied ArchiveRetentionPlanResponse
	if err := json.Unmarshal(applyResp.Body.Bytes(), &applied); err != nil {
		t.Fatalf("unmarshal apply: %v", err)
	}
	if applied.DryRun || applied.Summary.PrunedCount != 1 || applied.Summary.FailedCount != 0 || len(applied.Results) != 1 || applied.Results[0].Status != "pruned" {
		t.Fatalf("applied = %#v, want one pruned result", applied)
	}
	if applied.Results[0].ComplianceClass != "standard" || applied.Results[0].Reason != "expired_by_policy" {
		t.Fatalf("applied result governance = %#v, want retention reason evidence", applied.Results[0])
	}
	if _, err := os.Stat(archiveDir); !os.IsNotExist(err) {
		t.Fatalf("archive dir stat err = %v, want removed", err)
	}
	if _, err := store.GetRunArchive("expired"); err != sql.ErrNoRows {
		t.Fatalf("archive metadata lookup err = %v, want sql.ErrNoRows", err)
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "archive.retention.prune", Limit: 10})
	if err != nil {
		t.Fatalf("ListAuditEvents returned error: %v", err)
	}
	if len(events) != 1 || events[0].ProjectID != "project-a" || events[0].ResourceID != "expired" || events[0].Status != "success" {
		t.Fatalf("audit events = %#v, want prune audit event", events)
	}
	if events[0].Details["compliance_class"] != "standard" || events[0].Details["reason"] != "expired_by_policy" {
		t.Fatalf("audit details = %#v, want compliance class and reason", events[0].Details)
	}
}

func TestArchiveRetentionApplyRefusesAStaleConfirmedPlan(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	settings := server.runner.GetSystemSettings()
	settings.ArchiveRetention = ArchiveRetentionSettings{Enabled: true, DefaultRetentionDays: 1}
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings returned error: %v", err)
	}
	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
	completedAt := time.Now().UTC().Add(-48 * time.Hour)
	if err := store.SaveProject(&storage.Project{ID: "project-a", Name: "Project A", CreatedAt: completedAt, UpdatedAt: completedAt}); err != nil {
		t.Fatal(err)
	}
	addExpired := func(id string) string {
		t.Helper()
		dir := filepath.Join(archiveRoot, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"test_id":"`+id+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		record := &storage.RunArchiveRecord{TestID: id, ArchiveBackend: archiveBackendFilesystem, ArchivePath: dir, ManifestPath: filepath.Join(dir, "manifest.json"), CompletedAt: completedAt}
		if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "COMPLETE", ProjectID: "project-a", StartTime: completedAt}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveRunArchive(record); err != nil {
			t.Fatal(err)
		}
		server.runner.mu.Lock()
		server.runner.tests[id] = &ManagedTest{ID: id, Name: id, Status: "COMPLETE", ProjectID: "project-a", Archive: record}
		server.runner.mu.Unlock()
		return dir
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		var req *http.Request
		if reader != nil {
			req = httptest.NewRequest(http.MethodPost, path, reader)
		} else {
			req = httptest.NewRequest(http.MethodPost, path, nil)
		}
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp
	}

	firstDir := addExpired("expired-one")
	planResp := post("/api/v1/archives/retention/plan", "")
	if planResp.Code != http.StatusOK {
		t.Fatalf("plan status = %d body=%s", planResp.Code, planResp.Body.String())
	}
	var plan ArchiveRetentionPlanResponse
	if err := json.Unmarshal(planResp.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.PlanFingerprint == "" || plan.Summary.CandidateCount != 1 {
		t.Fatalf("plan = %#v, want one candidate and a fingerprint", plan)
	}

	// The policy's reach grows after the admin confirmed the one-archive plan.
	secondDir := addExpired("expired-two")
	staleResp := post("/api/v1/archives/retention/apply", `{"expected_plan_fingerprint":"`+plan.PlanFingerprint+`"}`)
	if staleResp.Code != http.StatusConflict {
		t.Fatalf("stale apply status = %d, want 409 body=%s", staleResp.Code, staleResp.Body.String())
	}
	var changed ArchiveRetentionPlanChangedResponse
	if err := json.Unmarshal(staleResp.Body.Bytes(), &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Code != archiveRetentionPlanChangedCode || changed.Plan.Summary.CandidateCount != 2 || changed.Plan.PlanFingerprint == plan.PlanFingerprint {
		t.Fatalf("409 body = %#v, want retention_plan_changed with the current two-candidate plan", changed)
	}
	for _, dir := range []string{firstDir, secondDir} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("a refused apply must prune nothing; %s: %v", dir, err)
		}
	}

	freshResp := post("/api/v1/archives/retention/apply", `{"expected_plan_fingerprint":"`+changed.Plan.PlanFingerprint+`"}`)
	if freshResp.Code != http.StatusOK {
		t.Fatalf("apply with the current fingerprint status = %d body=%s", freshResp.Code, freshResp.Body.String())
	}
	var applied ArchiveRetentionPlanResponse
	if err := json.Unmarshal(freshResp.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Summary.PrunedCount != 2 {
		t.Fatalf("applied summary = %#v, want both archives pruned", applied.Summary)
	}
}

func TestArchiveRetentionPlanFingerprintIgnoresOrder(t *testing.T) {
	a := ArchivePruneCandidate{TestID: "a", ArchivePath: "/x/a"}
	b := ArchivePruneCandidate{TestID: "b", ArchivePath: "/x/b"}
	h := HARArtifactPruneCandidate{Path: "/h/1.har"}
	if archiveRetentionPlanFingerprint([]ArchivePruneCandidate{a, b}, []HARArtifactPruneCandidate{h}) != archiveRetentionPlanFingerprint([]ArchivePruneCandidate{b, a}, []HARArtifactPruneCandidate{h}) {
		t.Fatal("fingerprint must not depend on candidate order")
	}
	if archiveRetentionPlanFingerprint([]ArchivePruneCandidate{a}, nil) == archiveRetentionPlanFingerprint([]ArchivePruneCandidate{a, b}, nil) {
		t.Fatal("fingerprint must change when the candidate set changes")
	}
}

func TestArchiveRetentionPlanAndChangedApplySerializeEmptyCandidatesSlice(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()
	if err := store.SaveProject(&storage.Project{ID: "project-a", Name: "Project A", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)

	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		var req *http.Request
		if body != "" {
			req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		} else {
			req = httptest.NewRequest(http.MethodPost, path, nil)
		}
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp
	}

	assertEmptyCandidatesJSON := func(t *testing.T, label, raw string) {
		t.Helper()
		if !strings.Contains(raw, `"candidates":[]`) || strings.Contains(raw, `"candidates":null`) {
			t.Fatalf("%s body = %s, want non-null empty candidates array", label, raw)
		}
	}

	// Default settings have archive retention disabled; /plan must still serialize "candidates":[] rather than null.
	disabledPlanResp := post("/api/v1/archives/retention/plan", "")
	if disabledPlanResp.Code != http.StatusOK {
		t.Fatalf("disabled plan status = %d body=%s", disabledPlanResp.Code, disabledPlanResp.Body.String())
	}
	assertEmptyCandidatesJSON(t, "disabled plan", disabledPlanResp.Body.String())

	// Enable retention with zero tests and verify /plan also serializes "candidates":[].
	enabled := server.runner.GetSystemSettings()
	enabled.ArchiveRetention = ArchiveRetentionSettings{Enabled: true, DefaultRetentionDays: 1}
	if _, err := server.runner.UpdateSystemSettings(enabled); err != nil {
		t.Fatalf("UpdateSystemSettings returned error: %v", err)
	}
	zeroTestsPlanResp := post("/api/v1/archives/retention/plan", "")
	if zeroTestsPlanResp.Code != http.StatusOK {
		t.Fatalf("zero-tests plan status = %d body=%s", zeroTestsPlanResp.Code, zeroTestsPlanResp.Body.String())
	}
	assertEmptyCandidatesJSON(t, "enabled zero-tests plan", zeroTestsPlanResp.Body.String())

	// Add an expired archive to obtain a non-empty plan fingerprint, then disable retention before apply triggers 409 retention_plan_changed.
	completedAt := time.Now().UTC().Add(-48 * time.Hour)
	dir := filepath.Join(archiveRoot, "expired-one")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"test_id":"expired-one"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{TestID: "expired-one", ArchiveBackend: archiveBackendFilesystem, ArchivePath: dir, ManifestPath: filepath.Join(dir, "manifest.json"), CompletedAt: completedAt}
	if err := store.SaveTest(&storage.TestRecord{ID: "expired-one", Name: "expired-one", Status: "COMPLETE", ProjectID: "project-a", StartTime: completedAt}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.tests["expired-one"] = &ManagedTest{ID: "expired-one", Name: "expired-one", Status: "COMPLETE", ProjectID: "project-a", Archive: record}
	server.runner.mu.Unlock()

	activePlanResp := post("/api/v1/archives/retention/plan", "")
	if activePlanResp.Code != http.StatusOK {
		t.Fatalf("active plan status = %d body=%s", activePlanResp.Code, activePlanResp.Body.String())
	}
	var activePlan ArchiveRetentionPlanResponse
	if err := json.Unmarshal(activePlanResp.Body.Bytes(), &activePlan); err != nil {
		t.Fatal(err)
	}
	if activePlan.Summary.CandidateCount != 1 || activePlan.PlanFingerprint == "" {
		t.Fatalf("activePlan = %#v, want 1 candidate and fingerprint", activePlan)
	}

	disabled := server.runner.GetSystemSettings()
	disabled.ArchiveRetention.Enabled = false
	if _, err := server.runner.UpdateSystemSettings(disabled); err != nil {
		t.Fatalf("UpdateSystemSettings returned error: %v", err)
	}

	changedResp := post("/api/v1/archives/retention/apply", `{"expected_plan_fingerprint":"`+activePlan.PlanFingerprint+`"}`)
	if changedResp.Code != http.StatusConflict {
		t.Fatalf("changed apply status = %d, want 409 body=%s", changedResp.Code, changedResp.Body.String())
	}
	assertEmptyCandidatesJSON(t, "409 retention_plan_changed", changedResp.Body.String())
	var changed ArchiveRetentionPlanChangedResponse
	if err := json.Unmarshal(changedResp.Body.Bytes(), &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Code != archiveRetentionPlanChangedCode || changed.Plan.Summary.CandidateCount != 0 {
		t.Fatalf("409 body = %#v, want retention_plan_changed with candidate_count=0", changed)
	}
}
