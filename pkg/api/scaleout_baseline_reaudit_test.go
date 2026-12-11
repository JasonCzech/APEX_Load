package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/protocol"
	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Regression tests for the 2026-12-09 scale-out re-audit findings that changed
// installs with scale-out OFF (single controller, SQLite, desktop, HA).

type reauditDeploymentLeaseStartStore struct {
	*storage.SQLiteStore
	calls atomic.Int32
}

func (s *reauditDeploymentLeaseStartStore) SaveTestStartIfNoDeploymentLease(test *storage.TestRecord, leaseName, ownerID, ownerTokenHash string) error {
	s.calls.Add(1)
	return storage.ErrDeploymentLeaseActive
}

// SO-63: with scale-out OFF, a promotion refused by an active deployment lease
// behaves as at the baseline: the pass fails and is logged, the pending reason
// is not rewritten, and no 1-second retry loop starts.
func TestReauditSO63FlagOffDeploymentLeaseKeepsBaselinePromotion(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "so63-lease.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	if err := base.SaveProject(&storage.Project{ID: "proj-so63", Name: "SO-63"}); err != nil {
		t.Fatal(err)
	}
	store := &reauditDeploymentLeaseStartStore{SQLiteStore: base}
	tr := NewTestRunner(4, NewHub(), nil)
	tr.scaleOutEnabled = false
	tr.testStore = store
	tr.projectStore = base
	tr.setExecutionBackend(&scheduleExecutionBackend{started: make(chan string, 2)})
	t.Cleanup(func() {
		tr.mu.Lock()
		tr.shuttingDown = true
		tr.mu.Unlock()
	})
	protoName := registerRunnerTestProtocol(t, "so63-proto", func() protocol.Protocol {
		return &blockingPendingPromotionProtocol{}
	})
	tr.StoreScript(&dsl.Script{
		ID: "so63-script", Name: "SO-63", ProjectID: "proj-so63", Protocol: protoName, Version: "1",
		Actions: []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
	})
	pending, err := tr.CreateTest(CreateTestRequest{Name: "SO-63", ProjectID: "proj-so63", Duration: "10s", ScriptID: "so63-script", VUsers: 1})
	if err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	if err := tr.markTestPendingLockedWithExpectedTerm(tr.tests[pending.ID], "waiting for project slot", nil); err != nil {
		tr.mu.Unlock()
		t.Fatal(err)
	}
	tr.mu.Unlock()

	tr.promotePendingTests()
	time.Sleep(400 * time.Millisecond)

	if calls := store.calls.Load(); calls != 1 {
		t.Fatalf("start persisted %d times, want 1 (no retry loop with scale-out off)", calls)
	}
	tr.mu.RLock()
	retryActive := tr.pendingPromotionRetryActive
	got := tr.tests[pending.ID]
	status, reason := got.Status, got.PendingReason
	authReason := ""
	if got.StartAuthorization != nil {
		authReason = got.StartAuthorization.PendingReason
	}
	tr.mu.RUnlock()
	if retryActive {
		t.Fatal("a pending-promotion retry loop is active with scale-out off")
	}
	if status != "PENDING" || strings.Contains(reason, "deferred") || strings.Contains(reason, "deployment") {
		t.Fatalf("after a deployment-lease refusal: status=%q reason=%q; want PENDING with the earlier reason", status, reason)
	}
	if authReason != "" {
		t.Fatalf("durable StartAuthorization.PendingReason = %q, want empty", authReason)
	}
}

// SO-04: HA without scale-out keeps browser recordings process-local, as at
// the baseline: no durable 30-second session lease.
func TestReauditSO04HAWithoutScaleOutBrowserRecordingHasNoDurableLease(t *testing.T) {
	sqlStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "so04-ha.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })
	spy := &r1SpyReplayStore{SQLiteStore: sqlStore}
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 spy,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       false,
	})
	srv.replaySessionLeaseTTL = 50 * time.Millisecond
	installBrowserRecorderBackend(t, srv, newFakeBrowserRecorder(&recbrowser.Session{StartURL: "https://example.com"}))
	info, err := srv.browserRecording.Start(BrowserRecordingStartRequest{Name: "SO-04 HA recording", StartURL: "https://example.com", ProjectID: "default"})
	if err != nil {
		t.Fatalf("browserRecording.Start: %v", err)
	}
	t.Cleanup(func() { _, _ = srv.browserRecording.Stop(info.ID) })
	if calls := spy.acquireCalls.Load(); calls != 0 {
		t.Fatalf("HA-without-scale-out browser recording acquired %d durable leases, want 0", calls)
	}
	time.Sleep(90 * time.Millisecond)
	cur, ok := srv.browserRecording.Get(info.ID)
	if !ok || cur.Status != BrowserRecordingActive {
		t.Fatalf("session after > lease TTL: ok=%v status=%v; want active", ok, cur)
	}
}

// SO-58: with scale-out OFF a saved browser login state stays local: nothing
// is replicated, listed from, or materialized out of the archive store, even
// when an object-store archive is configured.
func TestReauditSO58FlagOffDoesNotShareBrowserStorageStates(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", "s3")
	t.Setenv("APEXLOAD_ARCHIVE_BUCKET", "so58-unreachable")
	t.Setenv("APEXLOAD_ARCHIVE_ENDPOINT", "http://127.0.0.1:1")
	t.Setenv("APEXLOAD_EXPORT_DIR", t.TempDir())
	for _, ha := range []bool{false, true} {
		srv := NewServer(ServerConfig{Addr: "127.0.0.1:0", HAExecutionLeadership: ha, ScaleOutEnabled: false})
		svc := srv.recordingHTTPService()
		if svc.ReplicateBrowserStorageState != nil || svc.ListSharedBrowserStorageStates != nil || svc.MaterializeBrowserStorageState != nil {
			t.Fatalf("ha=%v: flag-off recording service wires browser storage state sharing", ha)
		}
		ok, err := srv.replicateBrowserStorageState(context.Background(), "unassigned", "login-state.json", []byte(`{"cookies":[]}`), time.Now())
		if ok || err != nil {
			t.Fatalf("ha=%v: replicateBrowserStorageState = (%v, %v), want (false, nil) with scale-out off", ha, ok, err)
		}
		if entries, err := srv.listSharedBrowserStorageStates(context.Background(), "unassigned", time.Hour); err != nil || len(entries) != 0 {
			t.Fatalf("ha=%v: listSharedBrowserStorageStates = (%v, %v), want empty", ha, entries, err)
		}
		if err := srv.materializeBrowserStorageState(context.Background(), "unassigned", "login-state.json", filepath.Join(t.TempDir(), "out.json"), time.Hour); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ha=%v: materializeBrowserStorageState err = %v, want os.ErrNotExist", ha, err)
		}
	}
}

func so58MirrorServer(t *testing.T, withKey bool) (*Server, string) {
	t.Helper()
	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
	t.Setenv("APEXLOAD_EXPORT_DIR", t.TempDir())
	srv := &Server{scaleOutEnabled: true}
	if withKey {
		wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{Key: bytes.Repeat([]byte("k"), 32), KeyID: "so58-k1"})
		if err != nil {
			t.Fatal(err)
		}
		srv.clusterSecretWrapper = wrapper
	}
	return srv, filepath.Join(archiveRoot, "_browser_storage_states", "proj-so58")
}

// SO-58: with scale-out ON a login state is never shared unencrypted.
func TestReauditSO58ScaleOutRefusesUnencryptedSharing(t *testing.T) {
	srv, mirrorDir := so58MirrorServer(t, false)
	ok, err := srv.replicateBrowserStorageState(context.Background(), "proj-so58", "login-state.json", []byte(`{"cookies":[{"name":"sid","value":"secret"}]}`), time.Now())
	if ok || err == nil {
		t.Fatalf("replicateBrowserStorageState without a wrapping key = (%v, %v), want a refusal", ok, err)
	}
	if entries, _ := os.ReadDir(mirrorDir); len(entries) != 0 {
		t.Fatalf("an unencrypted login state was written to the shared store: %v", entries)
	}
}

// SO-58: listing or loading shared states never deletes from the shared
// store; expired states are pruned when a state is saved.
func TestReauditSO58ReadsNeverMutateSharedStore(t *testing.T) {
	srv, mirrorDir := so58MirrorServer(t, true)
	if err := os.MkdirAll(mirrorDir, 0o700); err != nil {
		t.Fatal(err)
	}
	expired := filepath.Join(mirrorDir, "old-state.json")
	if err := os.WriteFile(expired, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * defaultBrowserRecordingRetention)
	_ = os.Chtimes(expired, old, old)

	if entries, err := srv.listSharedBrowserStorageStates(context.Background(), "proj-so58", defaultBrowserRecordingRetention); err != nil || len(entries) != 0 {
		t.Fatalf("listSharedBrowserStorageStates = (%v, %v), want no live entries", entries, err)
	}
	if err := srv.materializeBrowserStorageState(context.Background(), "proj-so58", "old-state.json", filepath.Join(t.TempDir(), "out.json"), defaultBrowserRecordingRetention); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("materializeBrowserStorageState(expired) err = %v, want os.ErrNotExist", err)
	}
	if _, err := os.Stat(expired); err != nil {
		t.Fatalf("a read deleted the expired shared state: %v", err)
	}

	ok, err := srv.replicateBrowserStorageState(context.Background(), "proj-so58", "new-state.json", []byte(`{"cookies":[]}`), time.Now())
	if !ok || err != nil {
		t.Fatalf("replicateBrowserStorageState with a wrapping key = (%v, %v), want shared", ok, err)
	}
	if _, err := os.Stat(expired); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired shared state not pruned on save: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(mirrorDir, "new-state.json"))
	if err != nil || !bytes.HasPrefix(raw, []byte(browserStorageStateEnvelopeHeader)) {
		t.Fatalf("shared state is not sealed (err=%v)", err)
	}
}

// SO-64: with scale-out OFF, a scheduled immediate start keeps the baseline
// rule: its current capacity conflict is reported (the start fails) instead of
// being suppressed into the pending queue. An unscheduled start still queues.
func TestReauditSO64FlagOffScheduledStartKeepsImmediateConflict(t *testing.T) {
	store := &metricsStoreSpy{projectsByID: map[string]*storage.Project{
		"project-a": {ID: "project-a", Name: "Alpha", Settings: storage.ProjectSettings{MaxConcurrentTests: 1}},
	}}
	for _, scaleOut := range []bool{false, true} {
		runner := NewTestRunner(10, NewHub(), store)
		runner.scaleOutEnabled = scaleOut
		storePreflightScript(runner, "script-so64", "project-a")
		now := time.Now()
		running, err := runner.CreateTest(CreateTestRequest{Name: "running", Duration: "30m", ScriptID: "script-so64", VUsers: 1})
		if err != nil {
			t.Fatal(err)
		}
		startedAt := now.Add(-time.Minute)
		runner.mu.Lock()
		runner.tests[running.ID].Status = "RUNNING"
		runner.tests[running.ID].StartedAt = &startedAt
		runner.mu.Unlock()
		next, err := runner.CreateTest(CreateTestRequest{Name: "scheduled", Duration: "30m", ScriptID: "script-so64", VUsers: 1})
		if err != nil {
			t.Fatal(err)
		}
		runner.mu.RLock()
		proposal := cloneManagedTestForReadLocked(runner.tests[next.ID])
		runner.mu.RUnlock()
		window := launchWindowForTest(proposal, now)
		evidence := runner.loadLaunchWindowEvidenceForProject(window, "project-a", "")
		runner.mu.Lock()
		scheduled := runner.launchWindowConflictsWithEvidenceLocked(proposal, window, now, proposal.ID, "schedule-so64", evidence)
		manual := runner.launchWindowConflictsWithEvidenceLocked(proposal, window, now, proposal.ID, "", evidence)
		runner.mu.Unlock()
		if len(manual) != 0 {
			t.Fatalf("scaleOut=%v: manual immediate start conflicts = %#v, want none (it queues)", scaleOut, manual)
		}
		if !scaleOut && len(scheduled) == 0 {
			t.Fatal("scale-out off: scheduled immediate start reported no conflict; baseline fails it on the current project limit")
		}
		if scaleOut && len(scheduled) != 0 {
			t.Fatalf("scale-out on: scheduled immediate start conflicts = %#v, want none (queues)", scheduled)
		}
	}
}

// SO-02 residual: with scale-out ON the in-memory admission gate and the
// can-never-start check use the durable ledger's VUser ceiling, so a run whose
// stage target exceeds the project limit is refused as over the limit instead
// of being admitted in memory and refused by the ledger forever. Scale-out
// OFF keeps the baseline capacity figure.
func TestReauditSO02ScaleOutAdmissionUsesLedgerCeiling(t *testing.T) {
	newStaged := func() *ManagedTest {
		return &ManagedTest{
			ID: "t-so02-staged", ProjectID: "project-so02", Name: "staged", Status: "PENDING",
			TotalVUsers: 2, Duration: 2 * time.Minute, CreatedAt: time.Now(),
			Groups: []TestGroup{{
				Name: "g1", VUsers: 2,
				Stages: []storage.LoadStage{{Type: "ramp", Duration: "1m", TargetVUsers: 20}},
			}},
		}
	}
	quota := projectQuotaSnapshot{maxVUsers: 10}
	evidence := launchWindowEvidence{projectQuota: projectQuotaEvidence{loaded: true, projectID: "project-so02", projectResolved: true, quota: quota}}
	for _, scaleOut := range []bool{false, true} {
		tr := NewTestRunner(4, NewHub(), nil)
		tr.scaleOutEnabled = scaleOut
		test := newStaged()
		if managed, ceiling := managedTestCapacityVUsers(test), admissionVUserCeiling(test); managed > 10 || ceiling <= 10 {
			t.Fatalf("fixture: managed=%d ceiling=%d, want managed<=10<ceiling", managed, ceiling)
		}
		now := time.Now()
		window := launchWindowForTest(test, now)
		windowEvidence := evidence
		windowEvidence.window = window
		tr.mu.Lock()
		tr.tests[test.ID] = test
		blocked, reason := tr.evaluateQuotaBlockWithTimeslotsAndProjectQuotaForPlacementLocked(test, "", now, nil, nil, quota, false)
		capConflicts := tr.launchWindowConflictsWithEvidenceOptionsLocked(test, window, now, test.ID, "", windowEvidence, true)
		tr.mu.Unlock()
		hasCap := false
		for _, c := range capConflicts {
			if c.Code == "exceeds_project_vuser_cap" {
				hasCap = true
			}
		}
		if scaleOut {
			if !blocked || !strings.Contains(reason, "VUser limit to be raised") {
				t.Fatalf("scale-out on: blocked=%v reason=%q, want the over-limit block on the ledger ceiling", blocked, reason)
			}
			if !hasCap {
				t.Fatalf("scale-out on: launch conflicts %#v lack exceeds_project_vuser_cap (run can never start)", capConflicts)
			}
		} else {
			if blocked {
				t.Fatalf("scale-out off: blocked with %q; baseline admits on the time-overlapped figure", reason)
			}
			if hasCap {
				t.Fatalf("scale-out off: unexpected exceeds_project_vuser_cap conflict %#v", capConflicts)
			}
		}
	}
}

// Baseline Low: an HA follower without scale-out serves the proxy recorder and
// validates execution-plan schedule/approval requests itself, as before,
// instead of answering 503 up front.
func TestReauditHAFollowerWithoutScaleOutKeepsBaselineRouteGating(t *testing.T) {
	sqlStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "follower.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })
	follower := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: sqlStore, HAExecutionLeadership: true, ScaleOutEnabled: false})
	follower.leadership.relinquish()
	if follower.runner.isExecutionLeader() {
		t.Fatal("fixture: follower still leads")
	}

	recReq := httptest.NewRequest(http.MethodPost, "/api/v1/recorder/start", strings.NewReader(`{"name":"Proxy"}`))
	recResp := httptest.NewRecorder()
	follower.handleStartRecording(recResp, recReq)
	if recResp.Code == http.StatusServiceUnavailable {
		t.Fatalf("follower proxy recorder start = 503 %s; baseline serves it on every HA controller", recResp.Body.String())
	}

	for _, tc := range []struct {
		name string
		fn   http.HandlerFunc
		ids  map[string]string
	}{
		{"create_schedule", follower.handleCreateExecutionPlanSchedule, map[string]string{"id": "plan-1"}},
		{"update_schedule", follower.handleUpdateExecutionPlanSchedule, map[string]string{"id": "plan-1", "schedule_id": "s-1"}},
		{"approve", follower.handleApproveExecutionPlanApproval, map[string]string{"id": "plan-1", "approval_id": "a-1"}},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/execution-plans/plan-1/x", strings.NewReader(`{not json`))
		for k, v := range tc.ids {
			req.SetPathValue(k, v)
		}
		rec := httptest.NewRecorder()
		tc.fn(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s on an HA follower with a malformed body = %d %s, want 400 as at the baseline", tc.name, rec.Code, rec.Body.String())
		}
	}
}

type reauditFailingHealthCloudStore struct {
	storage.CloudConnectionStore
}

func (s reauditFailingHealthCloudStore) UpdateCloudConnectionHealth(string, string, string, time.Time) error {
	return errors.New("database is locked")
}

// Baseline Low: with scale-out OFF a failed health write does not fail the
// cloud-connection test; the stored health is a best-effort cache.
func TestReauditCloudConnectionTestIgnoresHealthWriteFailureWithScaleOutOff(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "development")
	server, genericStore := newTimeslotServer(t)
	store := genericStore.(*storage.SQLiteStore)
	seedReverseExecutionTarget(t, store, strings.Repeat("v", 32))
	server.scaleOutEnabled = false
	server.cloudStore = reauditFailingHealthCloudStore{CloudConnectionStore: server.cloudStore}
	rec := httptest.NewRecorder()
	server.handleTestCloudConnection(rec, newPathRequest(http.MethodPost, "/api/v1/system/cloud-connections/cloud-reverse/test", "cloud-reverse"))
	if rec.Code != http.StatusOK {
		t.Fatalf("cloud connection test with a failing health write = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// Baseline Low: with scale-out OFF a start writes no test_quota_reservations
// row and leaves tests.reserved_vusers at 0 (the pre-scale-out start wrote
// neither, and nothing reads them without scale-out), on the non-HA path and
// on the HA execution-leader path. The start itself still persists. With
// scale-out ON the same start writes the row (control).
func TestReauditFlagOffStartWritesNoQuotaLedgerRow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		haLeader bool
		scaleOut bool
	}{
		{name: "single controller", haLeader: false},
		{name: "HA execution leader", haLeader: true},
		{name: "HA execution leader with scale-out (control)", haLeader: true, scaleOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "ledger.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sqlStore.Close() })
			runner := NewTestRunner(10, NewHub(), sqlStore)
			runner.scaleOutEnabled = tc.scaleOut
			now := time.Now().UTC().Truncate(time.Microsecond)
			test := &ManagedTest{
				ID: "t-flagoff-ledger", RefKey: "ref-flagoff-ledger", ProjectID: storage.DefaultProjectID,
				Name: "Flag-off ledger", Status: "PENDING", CreatedAt: now, Duration: time.Minute, TotalVUsers: 4,
				placementState: "unbound",
				Groups:         []TestGroup{{Name: "g1", VUsers: 4}},
			}
			if err := sqlStore.SaveTest(buildManagedTestRecord(test)); err != nil {
				t.Fatal(err)
			}
			if tc.haLeader {
				leader := newExecutionLeadership(sqlStore, "flagoff-ledger-leader")
				leader.tick()
				t.Cleanup(leader.relinquish)
				runner.leadership = leader
				runner.durableExecutionFence = true
				if err := runner.claimTestExecutionFence(test); err != nil || test.executionFence == "" {
					t.Fatalf("claim the execution fence: %v (fence %q)", err, test.executionFence)
				}
			}
			test.Status = "INITIALIZING"
			test.placementState = "in_window"
			runner.mu.Lock()
			runner.tests[test.ID] = test
			runner.mu.Unlock()
			if err := runner.saveManagedTestStartRecord(test); err != nil {
				t.Fatalf("saveManagedTestStartRecord: %v", err)
			}
			rec, err := sqlStore.GetTest(test.ID)
			if err != nil || rec.Status != "INITIALIZING" {
				t.Fatalf("stored start = (%+v, %v), want INITIALIZING", rec, err)
			}
			q, qErr := sqlStore.GetTestQuotaReservation(context.Background(), test.ID)
			if tc.scaleOut {
				if qErr != nil || q == nil || q.ReservedVUsers != 4 || rec.ReservedVUsers != 4 {
					t.Fatalf("scale-out start ledger = (%+v, %v), reserved_vusers %d; want a 4-VUser row", q, qErr, rec.ReservedVUsers)
				}
				return
			}
			if !errors.Is(qErr, sql.ErrNoRows) {
				t.Fatalf("scale-out off start quota ledger lookup = (%+v, %v), want no row", q, qErr)
			}
			if rec.ReservedVUsers != 0 {
				t.Fatalf("scale-out off start tests.reserved_vusers = %d, want 0", rec.ReservedVUsers)
			}
		})
	}
}
