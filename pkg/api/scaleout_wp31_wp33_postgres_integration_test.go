//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func doJSONRequest(t *testing.T, method, targetURL string, body any) (int, http.Header, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s body: %v", method, targetURL, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, targetURL, reader)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, targetURL, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s error: %v", method, targetURL, err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Clone(), rawResp
}

func TestScaleOutWP31WP33PostgresLifecycleRoutingAndArchivePartitioning(t *testing.T) {
	archiveRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)

	store, primary, worker, standby := setupWP24PostgresCluster(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	worker.srv.startTestMirrorCadence()
	t.Cleanup(func() {
		cancelBackgroundSlots(&worker.srv.testMirrorCancel)
	})

	storedScript, err := primary.srv.runner.StoreScriptDurable(&dsl.Script{
		ID:        "wp33-pg-script",
		Name:      "WP33 PG Script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.invalid"},
		Actions: []dsl.Action{
			{Name: "hit", Type: "request", Method: "GET", Target: "/"},
		},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	for _, node := range []*wp24TestNode{worker, standby} {
		node.srv.runner.mu.Lock()
		node.srv.runner.scripts[storedScript.ID] = storedScript
		node.srv.runner.mu.Unlock()
	}

	sampleGroups := []any{
		TestGroup{
			Name:       "g1",
			ScriptID:   storedScript.ID,
			ScriptName: storedScript.Script.Name,
			Protocol:   "http",
			VUsers:     1,
		},
	}

	_, owner0, gen0 := primary.srv.leadership.executionLeaseTermWithName()
	leaseName1, owner1, gen1 := worker.srv.leadership.executionLeaseTermWithName()

	saveQueuedRun := func(id, refKey string) *storage.TestRecord {
		rec := &storage.TestRecord{
			ID:          id,
			RefKey:      refKey,
			ProjectID:   storage.DefaultProjectID,
			Name:        id,
			Status:      "QUEUED",
			TotalVUsers: 1,
			Duration:    int64(10 * time.Minute),
			StartTime:   now,
			Groups:      sampleGroups,
		}
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
		return rec
	}

	refreshAllNodes := func() {
		for _, n := range []*wp24TestNode{primary, worker, standby} {
			n.srv.invalidateSlotPeerCache(0)
			n.srv.invalidateSlotPeerCache(1)
			n.srv.runner.haTestRefresh.expire()
			n.srv.runner.refreshTestsForHARead()
		}
	}

	runUnbound := saveQueuedRun("wp33-pg-unbound", "WP33-U-1")
	runBound := saveQueuedRun("wp33-pg-bound", "WP33-B-1")
	runGranted := saveQueuedRun("wp33-pg-granted", "WP33-G-1")
	runGrantedOnly := saveQueuedRun("wp33-pg-granted-only", "WP33-GO-1")

	if ok, err := store.SetTestIntendedSlot(ctx, runUnbound.ID, 1, owner0, gen0); err != nil || !ok {
		t.Fatalf("SetTestIntendedSlot(%s): ok=%v err=%v", runUnbound.ID, ok, err)
	}

	grantWindowEnd := now.Add(10 * time.Minute)
	if granted, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, owner0, gen0, storage.TestStartGrantInput{
		TestID:                   runBound.ID,
		RefKey:                   runBound.RefKey,
		ProjectID:                storage.DefaultProjectID,
		StartTime:                runBound.StartTime,
		TargetSlot:               1,
		GrantOwnerID:             owner1,
		GrantGeneration:          gen1,
		GrantID:                  "grant-" + runBound.ID,
		ReservedVUsers:           1,
		WindowStartAt:            now,
		WindowEndAt:              &grantWindowEnd,
		GlobalMaxConcurrentTests: 10,
	}); err != nil || !granted {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(%s): granted=%v err=%v", runBound.ID, granted, err)
	}
	boundRec, err := store.GetTest(runBound.ID)
	if err != nil || boundRec == nil {
		t.Fatalf("GetTest(%s): rec=%v err=%v", runBound.ID, boundRec, err)
	}
	boundRec.Status = "SHAKEOUT"
	if accepted, err := store.SaveTestStartWithGrantAcceptance(
		boundRec,
		leaseName1,
		owner1,
		storage.TestStartGrantAcceptance{
			GrantID:            "grant-" + runBound.ID,
			ExpectedGeneration: gen1,
		},
		storage.DefaultDeploymentLeaseName,
		"",
		"",
	); err != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance(%s): accepted=%v err=%v", runBound.ID, accepted, err)
	}
	if res, err := store.TransitionTestFromShakeout(storage.TestShakeoutTransition{
		ID:                       runBound.ID,
		RefKey:                   runBound.RefKey,
		ProjectID:                storage.DefaultProjectID,
		StartTime:                boundRec.StartTime,
		Status:                   "QUEUED",
		ExecutionLeaseName:       leaseName1,
		ExecutionLeaseOwnerID:    owner1,
		ExecutionLeaseGeneration: gen1,
	}); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("TransitionTestFromShakeout(%s): res=%v err=%v", runBound.ID, res, err)
	}

	for i, run := range []*storage.TestRecord{runGranted, runGrantedOnly} {
		granted, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, owner0, gen0, storage.TestStartGrantInput{
			TestID:                   run.ID,
			RefKey:                   run.RefKey,
			ProjectID:                storage.DefaultProjectID,
			StartTime:                run.StartTime,
			TargetSlot:               1,
			GrantOwnerID:             owner1,
			GrantGeneration:          gen1,
			GrantID:                  "grant-" + run.ID,
			ReservedVUsers:           1,
			WindowStartAt:            now.Add(time.Duration(i+1) * time.Millisecond),
			WindowEndAt:              &grantWindowEnd,
			GlobalMaxConcurrentTests: 10,
		})
		if err != nil || !granted {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld(%s): granted=%v err=%v", run.ID, granted, err)
		}
	}

	// 1. WP3.1 mirror-wake + delta sync must expose bound_idle and granted runs to worker without skipping.
	var wakeResp struct {
		OK bool `json:"ok"`
	}
	wakeStatus, wakeErr := primary.srv.postInternalPeerCommand(ctx, 1, "mirror-wake", map[string]any{}, &wakeResp, 0)
	if wakeErr != nil || wakeStatus != http.StatusOK || !wakeResp.OK {
		t.Fatalf("postInternalPeerCommand(mirror-wake): status=%d resp=%+v err=%v", wakeStatus, wakeResp, wakeErr)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		u, okU := worker.srv.runner.GetTest(runUnbound.ID)
		b, okB := worker.srv.runner.GetTest(runBound.ID)
		g, okG := worker.srv.runner.GetTest(runGranted.ID)
		if okU && okB && okG &&
			u.placementState == "unbound" && u.intendedSlot == 1 &&
			b.placementState == "bound_idle" && b.executionSlot == 1 &&
			g.placementState == "granted" && g.grantSlot == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker mirror missing unbound/bound_idle/granted snapshots: u=(%v,%+v) b=(%v,%+v) g=(%v,%+v)", okU, u, okB, b, okG, g)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 2. Group runtime settings: allowed on bound_idle (200), refused on granted (409 clean).
	for _, tc := range []struct {
		id       string
		wantCode int
	}{
		{runBound.ID, http.StatusOK},
		{runGrantedOnly.ID, http.StatusConflict},
	} {
		view, err := primary.srv.runner.GetTestGroupRuntimeSettingsView(tc.id, "g1")
		if err != nil {
			t.Fatalf("GetTestGroupRuntimeSettingsView(%s): %v", tc.id, err)
		}
		code, hdr, body := doJSONRequest(t, http.MethodPatch, standby.http.URL+"/api/v1/tests/"+tc.id+"/groups/g1/runtime-settings", map[string]any{
			"expected_revision": view.Revision,
			"fields":            []string{"pacing"},
			"runtime_settings": map[string]any{
				"pacing":          map[string]any{"type": "fixed_delay", "delay_ms": 250},
				"override_fields": []string{"pacing.type", "pacing.delay_ms"},
			},
		})
		if code != tc.wantCode || hdr.Get(ownerMismatchHeader) != "" {
			t.Fatalf("PATCH runtime-settings(%s) = %d (%s) mismatch=%q, want %d clean", tc.id, code, body, hdr.Get(ownerMismatchHeader), tc.wantCode)
		}
	}

	// 3. Timeslot bind: allowed on bound_idle (200), refused on granted (409).
	vusersLimit := 10
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{
		ID:                "ts-wp33-pg",
		ProjectID:         storage.DefaultProjectID,
		StartAt:           now.Add(-time.Hour),
		EndAt:             now.Add(time.Hour),
		ApprovalState:     "approved",
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: &vusersLimit},
	}); err != nil {
		t.Fatalf("SaveCapacityReservation: %v", err)
	}
	if code, hdr, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/capacity/timeslots/ts-wp33-pg/bind", map[string]any{"test_id": runGrantedOnly.ID}); code != http.StatusConflict || hdr.Get(ownerMismatchHeader) != "" {
		t.Fatalf("timeslot bind granted = %d (%s) mismatch=%q, want 409", code, body, hdr.Get(ownerMismatchHeader))
	}
	if code, _, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/capacity/timeslots/ts-wp33-pg/bind", map[string]any{"test_id": runBound.ID}); code != http.StatusOK {
		t.Fatalf("timeslot bind bound_idle = %d (%s), want 200", code, body)
	}

	// Move refused while granted (409 clean), DELETE refused while granted (404 active guard),
	// Primary pre-start Stop clears grant+quota so subsequent DELETE wins atomically on primary (200 clean),
	// and notes allowed on primary for bound_idle/granted (201).
	if code, hdr, body := doJSONRequest(t, http.MethodPatch, standby.http.URL+"/api/v1/tests/"+runGrantedOnly.ID+"/move", map[string]any{"folder_id": nil}); code != http.StatusConflict || hdr.Get(ownerMismatchHeader) != "" {
		t.Fatalf("PATCH move granted = %d (%s) mismatch=%q, want 409", code, body, hdr.Get(ownerMismatchHeader))
	}
	if code, hdr, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runGrantedOnly.ID, nil); code != http.StatusNotFound || hdr.Get(ownerMismatchHeader) != "" {
		t.Fatalf("DELETE while granted = %d (%s) mismatch=%q, want 404 active refusal", code, body, hdr.Get(ownerMismatchHeader))
	}
	if got, err := store.GetTest(runGrantedOnly.ID); err != nil || got == nil {
		t.Fatalf("GetTest(%s) after refused granted delete = (%+v, %v), want row preserved", runGrantedOnly.ID, got, err)
	}
	if code, hdr, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/tests/"+runGrantedOnly.ID+"/stop", map[string]any{}); code != http.StatusOK || hdr.Get(ownerMismatchHeader) != "" {
		t.Fatalf("POST stop granted = %d (%s) mismatch=%q, want 200", code, body, hdr.Get(ownerMismatchHeader))
	}
	if code, hdr, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runGrantedOnly.ID, nil); code != http.StatusOK || hdr.Get(ownerMismatchHeader) != "" {
		t.Fatalf("DELETE after granted stop = %d (%s) mismatch=%q, want 200", code, body, hdr.Get(ownerMismatchHeader))
	}
	if got, err := store.GetTest(runGrantedOnly.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetTest(%s) after granted delete = (%+v, %v), want sql.ErrNoRows", runGrantedOnly.ID, got, err)
	}
	quotas, err := store.ListActiveTestQuotaReservations(ctx, storage.DefaultProjectID)
	if err != nil {
		t.Fatalf("ListActiveTestQuotaReservations: %v", err)
	}
	for _, q := range quotas {
		if q.TestID == runGrantedOnly.ID {
			t.Fatalf("quota reservation for deleted granted run %s still exists: %+v", runGrantedOnly.ID, q)
		}
	}
	if code, _, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/tests/"+runBound.ID+"/notes", testNoteRequest{Body: "bound note"}); code != http.StatusCreated {
		t.Fatalf("POST note bound_idle = %d (%s), want 201", code, body)
	}

	// 4. Accept grant on worker -> INITIALIZING -> RUNNING, execution_slot=1, placement_state=in_window.
	loadedGranted, err := store.GetTest(runGranted.ID)
	if err != nil {
		t.Fatalf("GetTest(runGranted): %v", err)
	}
	loadedGranted.Status = "INITIALIZING"
	if ok, err := store.SaveTestStartWithGrantAcceptance(loadedGranted, leaseName1, owner1, storage.TestStartGrantAcceptance{
		GrantID:            "grant-" + runGranted.ID,
		ExpectedGeneration: gen1,
	}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !ok {
		t.Fatalf("SaveTestStartWithGrantAcceptance: ok=%v err=%v", ok, err)
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(runGranted.ID, "RUNNING", nil, "", leaseName1, owner1); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld(RUNNING): res=%v err=%v", res, err)
	}
	refreshAllNodes()

	// While in_window on slot 1: notes route via standby to worker; direct call to primary yields 409 X-APEXLoad-Owner-Mismatch: 1.
	noteCode, _, noteBody := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/notes", testNoteRequest{Body: "in-window note"})
	if noteCode != http.StatusCreated {
		t.Fatalf("POST note in_window via standby = %d (%s), want 201", noteCode, noteBody)
	}
	var createdNote storage.TestNote
	if err := json.Unmarshal(noteBody, &createdNote); err != nil {
		t.Fatalf("decode note: %v", err)
	}
	if code, _, body := doJSONRequest(t, http.MethodPatch, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/notes/"+createdNote.ID, testNoteRequest{Body: "edited", ExpectedUpdatedAt: &createdNote.UpdatedAt}); code != http.StatusOK {
		t.Fatalf("PATCH note in_window = %d (%s), want 200", code, body)
	}
	if code, _, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/notes/"+createdNote.ID, nil); code != http.StatusNoContent && code != http.StatusOK {
		t.Fatalf("DELETE note in_window = %d (%s), want 200/204", code, body)
	}
	wrongNoteBody, _ := json.Marshal(testNoteRequest{Body: "wrong slot"})
	wrongNoteReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+runGranted.ID+"/notes", bytes.NewReader(wrongNoteBody))
	wrongNoteReq.SetPathValue("id", runGranted.ID)
	wrongNoteRec := httptest.NewRecorder()
	primary.srv.handleCreateTestNote(wrongNoteRec, wrongNoteReq)
	if wrongNoteRec.Code != http.StatusConflict || wrongNoteRec.Header().Get(ownerMismatchHeader) != "1" {
		t.Fatalf("direct wrong-slot note on primary = %d mismatch=%q, want 409 mismatch=1", wrongNoteRec.Code, wrongNoteRec.Header().Get(ownerMismatchHeader))
	}

	// Comparison baseline pin on RUNNING in_window slot-1 run routes to primary and returns 400 Bad Request (NOT 503!).
	if code, _, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/comparison-baseline/pin", nil); code != http.StatusBadRequest {
		t.Fatalf("POST comparison-baseline/pin while RUNNING = %d (%s), want 400", code, body)
	}
	if code, hdr, body := doJSONRequest(t, http.MethodPatch, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/move", map[string]any{"folder_id": nil}); code != http.StatusConflict || hdr.Get(ownerMismatchHeader) != "" {
		t.Fatalf("PATCH move RUNNING in_window = %d (%s) mismatch=%q, want 409", code, body, hdr.Get(ownerMismatchHeader))
	}
	if code, hdr, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runGranted.ID, nil); code != http.StatusNotFound || !strings.Contains(string(body), "currently active") || hdr.Get(ownerMismatchHeader) != "" {
		t.Fatalf("DELETE RUNNING in_window via standby = %d (%s) mismatch=%q, want 404 currently active", code, body, hdr.Get(ownerMismatchHeader))
	}
	wrongDelReq := httptest.NewRequest(http.MethodDelete, "/api/v1/tests/"+runGranted.ID, nil)
	wrongDelReq.SetPathValue("id", runGranted.ID)
	wrongDelRec := httptest.NewRecorder()
	primary.srv.handleDeleteTest(wrongDelRec, wrongDelReq)
	if wrongDelRec.Code != http.StatusConflict || wrongDelRec.Header().Get(ownerMismatchHeader) != "1" {
		t.Fatalf("direct wrong-slot DELETE on primary = %d (%s) mismatch=%q, want 409 mismatch=1", wrongDelRec.Code, wrongDelRec.Body.String(), wrongDelRec.Header().Get(ownerMismatchHeader))
	}

	// 5. Enqueue initial archive finalization job under slot-1 root & complete test -> stays in_window until worker finishes initial job!
	endAt := now.Add(time.Second)
	workerSlotRoot := worker.srv.runner.runnerArchiveRoot()
	runArchiveDir := filepath.Join(workerSlotRoot, runGranted.ID)
	if err := os.MkdirAll(runArchiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(runArchiveDir, runArchiveManifestFileName)
	durableIncarnation, err := storage.TestRunIncarnation(loadedGranted.InitialProvenance)
	if err != nil {
		t.Fatalf("TestRunIncarnation: %v", err)
	}
	manifestObj := RunArchiveManifest{
		SchemaVersion: archiveSchemaVersion,
		TestID:        runGranted.ID,
		TestName:      runGranted.ID,
		Status:        "COMPLETE",
		CreatedAt:     now,
		CompletedAt:   endAt,
		Provenance: RunArchiveProvenance{
			ProjectID:           storage.DefaultProjectID,
			RequestedAt:         loadedGranted.StartTime,
			RunIncarnation:      durableIncarnation,
			ExecutionGeneration: gen1,
		},
	}
	if err := writeIndentedJSONFile(manifestPath, manifestObj); err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	initialJob := &storage.ArchiveFinalizationJob{
		TestID:      runGranted.ID,
		ProjectID:   storage.DefaultProjectID,
		IntentToken: "wp33-pg-init",
		ArchiveRecord: storage.RunArchiveRecord{
			TestID:         runGranted.ID,
			SchemaVersion:  archiveSchemaVersion,
			ArchiveBackend: archiveBackendFilesystem,
			ArchivePath:    runArchiveDir,
			ManifestPath:   manifestPath,
			ManifestSHA256: sha256BytesHex(manifestBytes),
			CreatedAt:      now,
			CompletedAt:    endAt,
		},
		PersistArtifacts: true,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := store.SaveArchiveFinalizationJob(initialJob); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(runGranted.ID, "COMPLETE", &endAt, "", leaseName1, owner1); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestStatusIfActiveAndLeaseHeld(COMPLETE): res=%v err=%v", res, err)
	}
	refreshAllNodes()
	afterComplete, err := store.GetTest(runGranted.ID)
	if err != nil || afterComplete.Status != "COMPLETE" || afterComplete.PlacementState != "in_window" {
		t.Fatalf("after COMPLETE with pending initial outbox: %+v err=%v", afterComplete, err)
	}

	// While COMPLETE + in_window: baseline/move/delete -> 409; primary initial outbox is a no-op.
	if code, _, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/comparison-baseline/pin", nil); code != http.StatusConflict {
		t.Fatalf("pin COMPLETE in_window = %d (%s), want 409", code, body)
	}
	if code, _, body := doJSONRequest(t, http.MethodPatch, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/move", map[string]any{"folder_id": nil}); code != http.StatusConflict {
		t.Fatalf("move COMPLETE in_window = %d (%s), want 409", code, body)
	}
	if code, _, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runGranted.ID, nil); code != http.StatusConflict {
		t.Fatalf("delete COMPLETE in_window = %d (%s), want 409", code, body)
	}
	if err := primary.srv.runner.processArchiveFinalizationJob(ctx, initialJob); err != nil {
		t.Fatalf("primary processArchiveFinalizationJob error = %v", err)
	}
	if _, err := store.GetArchiveFinalizationJob(runGranted.ID); err != nil {
		t.Fatalf("expected primary to leave worker initial archive job pending, err=%v", err)
	}

	// Worker completes initial archive finalization -> placement_state closes to 'completed'.
	worker.srv.runner.refreshTestsForHARead()
	if err := worker.srv.runner.processArchiveFinalizationJob(ctx, initialJob); err != nil {
		t.Fatalf("worker processArchiveFinalizationJob: %v", err)
	}
	if _, err := store.GetArchiveFinalizationJob(runGranted.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected worker to finish initial archive job, err=%v", err)
	}
	refreshAllNodes()
	afterArchive, err := store.GetTest(runGranted.ID)
	if err != nil || afterArchive.PlacementState != "completed" {
		t.Fatalf("expected placement_state=completed after worker initial archive, got %+v err=%v", afterArchive, err)
	}
	if _, err := store.GetRunArchive(runGranted.ID); err != nil {
		t.Fatalf("expected run_archives row for %s, got err=%v", runGranted.ID, err)
	}

	// 6. Post-window completed state: notes route to primary and bump ArchiveRefreshJob;
	// worker skips refresh job while primary executes it; pin/unpin/move/delete all succeed via standby!
	primary.srv.archiveFinalizationCancel = func() {}
	if code, _, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/notes", testNoteRequest{Body: "post-window note"}); code != http.StatusCreated {
		t.Fatalf("POST note completed = %d (%s), want 201", code, body)
	}
	primary.srv.archiveFinalizationCancel = nil
	refreshJob, err := store.GetArchiveRefreshJob(runGranted.ID)
	if err != nil {
		t.Fatalf("GetArchiveRefreshJob after completed note: %v", err)
	}
	if err := worker.srv.runner.processArchiveRefreshJob(ctx, refreshJob); err != nil {
		t.Fatalf("worker processArchiveRefreshJob error: %v", err)
	}
	if _, err := store.GetArchiveRefreshJob(runGranted.ID); err != nil {
		t.Fatalf("expected worker to leave completed ArchiveRefreshJob pending, err=%v", err)
	}
	primary.srv.runner.refreshTestsForHARead()
	if err := primary.srv.runner.processArchiveRefreshJob(ctx, refreshJob); err != nil {
		t.Fatalf("primary processArchiveRefreshJob: %v", err)
	}
	if _, err := store.GetArchiveRefreshJob(runGranted.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected primary to execute completed ArchiveRefreshJob, err=%v", err)
	}

	if code, _, body := doJSONRequest(t, http.MethodPost, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/comparison-baseline/pin", nil); code != http.StatusOK {
		t.Fatalf("POST pin completed = %d (%s), want 200", code, body)
	}
	if code, _, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/comparison-baseline/pin", nil); code != http.StatusOK {
		t.Fatalf("DELETE unpin completed = %d (%s), want 200", code, body)
	}
	if code, _, body := doJSONRequest(t, http.MethodPatch, standby.http.URL+"/api/v1/tests/"+runGranted.ID+"/move", map[string]any{"folder_id": nil}); code != http.StatusOK {
		t.Fatalf("PATCH move completed = %d (%s), want 200", code, body)
	}
	if code, _, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runGranted.ID, nil); code != http.StatusOK {
		t.Fatalf("DELETE completed = %d (%s), want 200", code, body)
	}
	if code, _, body := doJSONRequest(t, http.MethodDelete, standby.http.URL+"/api/v1/tests/"+runBound.ID, nil); code != http.StatusOK {
		t.Fatalf("DELETE bound_idle = %d (%s), want 200", code, body)
	}
}
