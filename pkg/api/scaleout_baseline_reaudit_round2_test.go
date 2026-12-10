package api

import (
	"context"
	"encoding/json"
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
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob/memblob"
)

// Round-2 regression tests for the 2026-12-09 scale-out re-audit fixes.

func reauditPeerStateRequest(t *testing.T, handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/internal", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

// F1/F7: the peer read paths hand over a login state only sealed, never
// unencrypted, and never delete local files on a read.
func TestReauditSO58PeerPathsShareOnlySealedStatesAndNeverDelete(t *testing.T) {
	srv, mirrorDir := so58MirrorServer(t, false)
	exportDir := os.Getenv("APEXLOAD_EXPORT_DIR")
	localDir := filepath.Join(exportDir, browserStorageStateDir, "proj-so58")
	if err := os.MkdirAll(localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(localDir, "live-state.json")
	expired := filepath.Join(localDir, "old-state.json")
	for _, p := range []string{live, expired} {
		if err := os.WriteFile(p, []byte(`{"cookies":[{"name":"sid","value":"secret"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * defaultBrowserRecordingRetention)
	_ = os.Chtimes(expired, old, old)

	// Scale-out on but no wrapping key: nothing is offered or handed over.
	rec := reauditPeerStateRequest(t, srv.handleInternalGetBrowserStorageState, `{"project_dir":"proj-so58","state_file":"live-state.json"}`)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "data_base64") {
		t.Fatalf("peer GET without a wrapping key = %d %s, want 404 and no plaintext", rec.Code, rec.Body.String())
	}
	rec = reauditPeerStateRequest(t, srv.handleInternalListBrowserStorageStates, `{"project_dir":"proj-so58"}`)
	var list internalListBrowserStorageStatesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list.Entries) != 0 {
		t.Fatalf("peer list without a wrapping key = %d %s, want no entries", rec.Code, rec.Body.String())
	}
	// A plaintext copy in the shared store is never imported.
	if err := os.MkdirAll(mirrorDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mirrorDir, "live-state.json"), []byte(`{"cookies":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.materializeBrowserStorageState(context.Background(), "proj-so58", "live-state.json", filepath.Join(t.TempDir(), "out.json"), defaultBrowserRecordingRetention); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("materialize without a wrapping key err = %v, want os.ErrNotExist", err)
	}

	// With a key: the live state goes out sealed; reading the expired one
	// answers 404 but leaves the file alone.
	keyed, _ := so58MirrorServer(t, true)
	t.Setenv("APEXLOAD_EXPORT_DIR", exportDir)
	rec = reauditPeerStateRequest(t, keyed.handleInternalGetBrowserStorageState, `{"project_dir":"proj-so58","state_file":"live-state.json"}`)
	var got internalGetBrowserStorageStateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.DataBase64 == "" {
		t.Fatalf("peer GET with a wrapping key = %d %s, want a sealed payload", rec.Code, rec.Body.String())
	}
	rec = reauditPeerStateRequest(t, keyed.handleInternalGetBrowserStorageState, `{"project_dir":"proj-so58","state_file":"old-state.json"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("peer GET of an expired state = %d, want 404", rec.Code)
	}
	rec = reauditPeerStateRequest(t, keyed.handleInternalListBrowserStorageStates, `{"project_dir":"proj-so58"}`)
	list = internalListBrowserStorageStatesResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Entries) != 1 || list.Entries[0].FileName != "live-state.json" {
		t.Fatalf("peer list with a wrapping key = %s, want only the live state", rec.Body.String())
	}
	if _, err := os.Stat(expired); err != nil {
		t.Fatalf("a peer read deleted the expired local state: %v", err)
	}
}

// SO-64 decision: with scale-out off a goal run is admitted on its baseline
// peak (goal scale-ups pass the quota check themselves); with scale-out on
// admission counts the goal's max_vusers like the durable ledger does.
func TestReauditSO64GoalMaxVUsersCountedOnlyWithScaleOut(t *testing.T) {
	maxVUsers := 50
	quota := projectQuotaSnapshot{maxVUsers: 10}
	for _, scaleOut := range []bool{false, true} {
		tr := NewTestRunner(4, NewHub(), nil)
		tr.scaleOutEnabled = scaleOut
		test := &ManagedTest{
			ID: "t-so64-goal", ProjectID: "project-so64", Name: "goal", Status: "PENDING",
			TotalVUsers: 2, Duration: 2 * time.Minute, CreatedAt: time.Now(),
			Groups:     []TestGroup{{Name: "g1", VUsers: 2}},
			GoalConfig: &GoalConfig{MaxVUsers: &maxVUsers},
		}
		if got := managedTestCapacityVUsers(test); got != 2 {
			t.Fatalf("managedTestCapacityVUsers(goal run) = %d, want the baseline peak 2", got)
		}
		tr.mu.Lock()
		tr.tests[test.ID] = test
		blocked, reason := tr.evaluateQuotaBlockWithTimeslotsAndProjectQuotaForPlacementLocked(test, "", time.Now(), nil, nil, quota, false)
		tr.mu.Unlock()
		if scaleOut != blocked {
			t.Fatalf("scale-out=%v: blocked=%v (%q), want blocked only with scale-out", scaleOut, blocked, reason)
		}
	}
}

// F2: with scale-out on an approved quota burst is judged on the same
// ceiling the durable ledger uses, so a burst approved for less than the
// stage ceiling does not let the run past the in-memory gate.
func TestReauditF2ApprovedBurstUsesAdmissionCeilingWithScaleOut(t *testing.T) {
	quota := projectQuotaSnapshot{maxVUsers: 10}
	for _, tc := range []struct {
		approvedPeak int
		wantBlocked  bool
	}{{approvedPeak: 5, wantBlocked: true}, {approvedPeak: 25, wantBlocked: false}} {
		tr := NewTestRunner(4, NewHub(), nil)
		tr.scaleOutEnabled = true
		test := &ManagedTest{
			ID: "t-f2-burst", ProjectID: "project-f2", Name: "burst", Status: "PENDING",
			TotalVUsers: 2, Duration: 2 * time.Minute, CreatedAt: time.Now(),
			Groups: []TestGroup{{
				Name: "g1", VUsers: 2,
				Stages: []storage.LoadStage{{Type: "ramp", Duration: "1m", TargetVUsers: 20}},
			}},
			ExecutionPlanApproval: &RunArchiveExecutionPlanApprovalSnapshot{
				ID: "appr-f2", PlanID: "plan-f2", PlanContentHash: "hash-f2",
				Policy: "quota_burst", Status: "approved", ApprovedPeakVUsers: tc.approvedPeak,
			},
		}
		now := time.Now()
		evidence := launchWindowEvidence{projectQuota: projectQuotaEvidence{loaded: true, projectID: "project-f2", projectResolved: true, quota: quota}}
		evidence.window = launchWindowForTest(test, now)
		tr.mu.Lock()
		tr.tests[test.ID] = test
		blocked, reason := tr.evaluateQuotaBlockWithTimeslotsAndProjectQuotaForPlacementLocked(test, "", now, nil, nil, quota, false)
		conflicts := launchVUserCapConflictsForNeed(test, evidence, tr.admissionQuotaVUsers(test))
		tr.mu.Unlock()
		if blocked != tc.wantBlocked {
			t.Fatalf("approved peak %d: blocked=%v (%q), want %v", tc.approvedPeak, blocked, reason, tc.wantBlocked)
		}
		if hasCap := len(conflicts) > 0; hasCap != tc.wantBlocked {
			t.Fatalf("approved peak %d: launch cap conflicts %#v, want present=%v", tc.approvedPeak, conflicts, tc.wantBlocked)
		}
	}
}

// reauditQuotaThenLeaseStartStore refuses the first start on quota and the
// next one on a deployment lease.
type reauditQuotaThenLeaseStartStore struct {
	*storage.SQLiteStore
	calls atomic.Int32
}

func (s *reauditQuotaThenLeaseStartStore) SaveTestStartIfNoDeploymentLease(test *storage.TestRecord, leaseName, ownerID, ownerTokenHash string) error {
	if s.calls.Add(1) == 1 {
		return &storage.TestQuotaExceededError{Scope: "project_vusers", Reason: `project "proj-f6" VUser limit (10) exceeded`}
	}
	return storage.ErrDeploymentLeaseActive
}

// F6: a quota-ledger refusal is remembered only until the next start attempt;
// a later attempt that fails for another reason does not keep showing it.
func TestReauditF6QuotaDeferralClearedByNextStartAttempt(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "f6.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	if err := base.SaveProject(&storage.Project{ID: "proj-f6", Name: "F6"}); err != nil {
		t.Fatal(err)
	}
	store := &reauditQuotaThenLeaseStartStore{SQLiteStore: base}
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
	protoName := registerRunnerTestProtocol(t, "f6-proto", func() protocol.Protocol {
		return &blockingPendingPromotionProtocol{}
	})
	tr.StoreScript(&dsl.Script{
		ID: "f6-script", Name: "F6", ProjectID: "proj-f6", Protocol: protoName, Version: "1",
		Actions: []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
	})
	pending, err := tr.CreateTest(CreateTestRequest{Name: "F6", ProjectID: "proj-f6", Duration: "10s", ScriptID: "f6-script", VUsers: 1})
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
	tr.mu.RLock()
	memo := tr.tests[pending.ID].promotionQuotaDeferralReason
	tr.mu.RUnlock()
	if memo != "waiting for project VUser capacity" {
		t.Fatalf("after the quota refusal memo = %q, want the plain quota reason", memo)
	}

	tr.promotePendingTests()
	if calls := store.calls.Load(); calls != 2 {
		t.Fatalf("start persisted %d times, want 2 attempts", calls)
	}
	tr.mu.RLock()
	memo = tr.tests[pending.ID].promotionQuotaDeferralReason
	tr.mu.RUnlock()
	if memo != "" {
		t.Fatalf("memo = %q after a later attempt passed the quota ledger, want cleared", memo)
	}
}

type reauditRawQuotaGrantStore struct {
	*r26QuotaPendingFailStore
}

func (s *reauditRawQuotaGrantStore) IssueTestStartGrantIfLeaseHeld(ctx context.Context, ownerID string, generation uint64, grant storage.TestStartGrantInput) (bool, *storage.TestQuotaReservation, error) {
	return true, nil, &storage.TestQuotaExceededError{Scope: "project_vusers", Reason: `project "default" VUser limit (10) exceeded (current 9 + additional 4)`}
}

// R2-2: a quota-ledger refusal of a remote start grant shows the queue's plain
// quota wording, never the ledger's text with its point-in-time counts.
func TestReauditR22RemoteGrantQuotaRefusalShowsPlainReason(t *testing.T) {
	baseStore := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "reaudit-r22.db"))
	store := &reauditRawQuotaGrantStore{&r26QuotaPendingFailStore{wp32LaunchSlotStore: baseStore}}
	l := newExecutionLeadership(store, "ctrl-reaudit-r22")
	l.tick()
	defer l.relinquish()
	tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l))
	tr.scaleOutEnabled = true
	tr.durableExecutionFence = true
	tr.projectStore = store
	tr.scenarioStore = store
	term, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	mt := &ManagedTest{
		ID: "t-reaudit-r22", RefKey: "ref-reaudit-r22", ProjectID: storage.DefaultProjectID, Name: "R22", Status: "QUEUED",
		placementState: "unbound", CreatedAt: now,
		Groups:     []TestGroup{{Name: "g1", VUsers: 1}},
		groupSpecs: []engine.GroupConfig{{Name: "g1", VUsers: 1, Script: &dsl.Script{ID: "s-r22", Name: "S", ProjectID: storage.DefaultProjectID}}},
	}
	if err := store.SaveTest(&storage.TestRecord{
		ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "QUEUED",
		TotalVUsers: 1, Duration: 60, StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
	}); err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	tr.tests[mt.ID] = mt
	tr.mu.Unlock()

	if _, _, err := tr.issueGrantForRemoteSlot(context.Background(), mt.ID, slotPlacementCandidate{Slot: 1, OwnerID: "w1", Generation: 1}, StartTestOptions{}, term); err != nil {
		t.Fatalf("issueGrantForRemoteSlot: %v", err)
	}
	tr.mu.RLock()
	status, reason, memo := mt.Status, mt.PendingReason, mt.promotionQuotaDeferralReason
	tr.mu.RUnlock()
	if status != "PENDING" || reason != "waiting for project VUser capacity" || memo != reason {
		t.Fatalf("after a ledger refusal status=%q reason=%q memo=%q, want PENDING with the plain quota reason remembered", status, reason, memo)
	}
}

// R2-3: plaintext login states replicated by earlier builds are never listed
// as shared, and the save path prunes them from the mirror and the bucket.
func TestReauditR23LegacyUnsealedSharedStatesAreHiddenAndPruned(t *testing.T) {
	srv, mirrorDir := so58MirrorServer(t, true)
	if err := os.MkdirAll(mirrorDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(mirrorDir, "legacy-state.json")
	if err := os.WriteFile(legacy, []byte(`{"cookies":[{"name":"sid","value":"secret"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, err := srv.listSharedBrowserStorageStates(context.Background(), "proj-so58", defaultBrowserRecordingRetention); err != nil || len(entries) != 0 {
		t.Fatalf("listSharedBrowserStorageStates = (%v, %v), want the unsealed legacy state hidden", entries, err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("a list deleted the legacy state: %v", err)
	}
	if ok, err := srv.replicateBrowserStorageState(context.Background(), "proj-so58", "new-state.json", []byte(`{"cookies":[]}`), time.Now()); !ok || err != nil {
		t.Fatalf("replicateBrowserStorageState = (%v, %v), want shared", ok, err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsealed legacy mirror state not pruned on save: %v", err)
	}
	if entries, _ := srv.listSharedBrowserStorageStates(context.Background(), "proj-so58", defaultBrowserRecordingRetention); len(entries) != 1 || entries[0].FileName != "new-state.json" {
		t.Fatalf("listSharedBrowserStorageStates after save = %v, want only the sealed new state", entries)
	}

	ctx := context.Background()
	bucket := memblob.OpenBucket(nil)
	defer bucket.Close()
	prefix := "p/browser-storage-states/v1/proj-so58/"
	if err := bucket.WriteAll(ctx, prefix+"legacy-state.json", []byte(`{"cookies":[]}`), nil); err != nil {
		t.Fatal(err)
	}
	if err := bucket.WriteAll(ctx, prefix+"sealed-state.json", []byte(browserStorageStateEnvelopeHeader+`{}`), nil); err != nil {
		t.Fatal(err)
	}
	if sharedBrowserStorageStateObjectSealed(ctx, bucket, prefix+"legacy-state.json") || !sharedBrowserStorageStateObjectSealed(ctx, bucket, prefix+"sealed-state.json") {
		t.Fatal("sealed-object check misclassified the fixtures")
	}
	srv.pruneExpiredSharedBrowserStorageStates(ctx, bucket, prefix, prefix+"other-state.json")
	if ok, _ := bucket.Exists(ctx, prefix+"legacy-state.json"); ok {
		t.Fatal("unsealed legacy bucket object not pruned")
	}
	if ok, _ := bucket.Exists(ctx, prefix+"sealed-state.json"); !ok {
		t.Fatal("a live sealed bucket object was pruned")
	}
}
