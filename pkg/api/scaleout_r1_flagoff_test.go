package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
	"github.com/jasonczech/apexload/pkg/storage"
)

type r1QuotaRejectingStartStore struct {
	*storage.SQLiteStore
	calls  atomic.Int32
	reason string
}

func (s *r1QuotaRejectingStartStore) SaveTestStartIfNoDeploymentLease(test *storage.TestRecord, leaseName, ownerID, ownerTokenHash string) error {
	s.calls.Add(1)
	return &storage.TestQuotaExceededError{
		Scope:  "project_vusers",
		Reason: s.reason,
	}
}

type r1AdjustableScheduleBackend struct {
	*scheduleExecutionBackend
}

func (b *r1AdjustableScheduleBackend) AdjustDuration(*TestRunner, *ManagedTest, time.Duration) error {
	return nil
}

func TestR1FlagOffOverlappedStagesStartAndReconcilePendingCoalesces(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r1-so02.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.SaveProject(&storage.Project{
		ID:   "proj-r1-so02",
		Name: "R1 SO-02 Project",
		Settings: storage.ProjectSettings{
			MaxVUsers: 10,
		},
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	runner := NewTestRunner(4, NewHub(), nil)
	runner.scaleOutEnabled = false
	runner.testStore = store
	runner.projectStore = store
	started := make(chan string, 4)
	runner.setExecutionBackend(&scheduleExecutionBackend{started: started})

	protoName := registerRunnerTestProtocol(t, "r1-so02-proto", func() protocol.Protocol {
		return &blockingPendingPromotionProtocol{}
	})
	runner.StoreScript(&dsl.Script{
		ID:        "r1-so02-script",
		Name:      "R1 SO-02 Script",
		ProjectID: "proj-r1-so02",
		Protocol:  protoName,
		Version:   "1",
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
	})

	// Two non-overlapping staged groups each reaching 8 VUsers (sum = 16 > project MaxVUsers 10,
	// time-overlapped peak = 8 <= 10). With scale-out disabled, storage's flat ledger check
	// must not reject the start.
	created, err := runner.CreateTest(CreateTestRequest{
		Name:      "Non-overlapping staged run",
		ProjectID: "proj-r1-so02",
		Duration:  "20s",
		Groups: []CreateGroupEntry{
			{
				Name:     "wave-1",
				ScriptID: "r1-so02-script",
				Stages: []storage.LoadStage{
					{Type: "hold", Duration: "10s", TargetVUsers: 8},
				},
			},
			{
				Name:        "wave-2",
				ScriptID:    "r1-so02-script",
				StartOffset: "10s",
				Stages: []storage.LoadStage{
					{Type: "hold", Duration: "10s", TargetVUsers: 8},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if err := runner.StartTest(created.ID); err != nil {
		t.Fatalf("StartTest with scaleOutEnabled=false failed: %v", err)
	}
	select {
	case gotID := <-started:
		if gotID != created.ID {
			t.Fatalf("started test = %q, want %q", gotID, created.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for non-overlapping staged test start")
	}

	// Verify storage recorded the overlapped ceiling (8), not the flat sum (16), and a concurrent
	// 2-VUser test fits within project MaxVUsers=10 (8 + 2 <= 10).
	if storedFirst, getErr := store.GetTest(created.ID); getErr != nil || storedFirst == nil || storedFirst.ReservedVUsers != 8 {
		t.Fatalf("stored first test ReservedVUsers = %+v (err=%v), want 8", storedFirst, getErr)
	}
	if resFirst, resErr := store.GetTestQuotaReservation(context.Background(), created.ID); resErr != nil || resFirst == nil || resFirst.ReservedVUsers != 8 {
		t.Fatalf("stored first test quota reservation = %+v (err=%v), want ReservedVUsers=8", resFirst, resErr)
	}
	concurrent2, err := runner.CreateTest(CreateTestRequest{
		Name:      "Concurrent 2 VUsers",
		ProjectID: "proj-r1-so02",
		Duration:  "10s",
		ScriptID:  "r1-so02-script",
		VUsers:    2,
	})
	if err != nil {
		t.Fatalf("CreateTest concurrent2: %v", err)
	}
	if err := runner.StartTest(concurrent2.ID); err != nil {
		t.Fatalf("StartTest concurrent2 alongside non-overlapping staged test failed: %v", err)
	}
	select {
	case gotID := <-started:
		if gotID != concurrent2.ID {
			t.Fatalf("started concurrent test = %q, want %q", gotID, concurrent2.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for concurrent2 start")
	}

	// HA flag-off (durableExecutionFence=true, scaleOutEnabled=false): concurrent 8+2 tests start cleanly
	// and runtime duration extension succeeds within MaxVUsers=10.
	haStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r1-so02-ha.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore haStore: %v", err)
	}
	t.Cleanup(func() { _ = haStore.Close() })
	if err := haStore.SaveProject(&storage.Project{
		ID:       "proj-r1-so02",
		Name:     "R1 SO-02 HA Project",
		Settings: storage.ProjectSettings{MaxVUsers: 10},
	}); err != nil {
		t.Fatalf("SaveProject haStore: %v", err)
	}
	haLeadership := newExecutionLeadership(haStore, "ha-r1-controller")
	haLeadership.tick()
	if !haLeadership.IsLeader() {
		t.Fatal("haLeadership failed to acquire slot-0 execution lease")
	}
	t.Cleanup(haLeadership.relinquish)
	haRunner := NewTestRunner(4, NewHub(), haStore, WithExecutionLeadership(haLeadership))
	haRunner.scaleOutEnabled = false
	haRunner.projectStore = haStore
	haStarted := make(chan string, 4)
	haRunner.setExecutionBackend(&r1AdjustableScheduleBackend{
		scheduleExecutionBackend: &scheduleExecutionBackend{started: haStarted},
	})
	haRunner.StoreScript(&dsl.Script{
		ID:        "r1-so02-script",
		Name:      "R1 SO-02 Script",
		ProjectID: "proj-r1-so02",
		Protocol:  protoName,
		Version:   "1",
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
	})
	haFirst, err := haRunner.CreateTest(CreateTestRequest{
		Name:      "HA Flag-Off Staged",
		ProjectID: "proj-r1-so02",
		Duration:  "20s",
		Groups: []CreateGroupEntry{
			{Name: "wave-1", ScriptID: "r1-so02-script", Stages: []storage.LoadStage{{Type: "hold", Duration: "10s", TargetVUsers: 8}}},
			{Name: "wave-2", ScriptID: "r1-so02-script", StartOffset: "10s", Stages: []storage.LoadStage{{Type: "hold", Duration: "10s", TargetVUsers: 8}}},
		},
	})
	if err != nil {
		t.Fatalf("haRunner CreateTest first: %v", err)
	}
	if err := haRunner.StartTest(haFirst.ID); err != nil {
		t.Fatalf("haRunner StartTest first: %v", err)
	}
	select {
	case <-haStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for haFirst start")
	}
	haSecond, err := haRunner.CreateTest(CreateTestRequest{
		Name:      "HA Flag-Off Concurrent 2",
		ProjectID: "proj-r1-so02",
		Duration:  "10s",
		ScriptID:  "r1-so02-script",
		VUsers:    2,
	})
	if err != nil {
		t.Fatalf("haRunner CreateTest second: %v", err)
	}
	if err := haRunner.StartTest(haSecond.ID); err != nil {
		t.Fatalf("haRunner StartTest concurrent2: %v", err)
	}
	select {
	case <-haStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for haSecond start")
	}
	now := time.Now().UTC()
	haRunner.mu.Lock()
	if cur := haRunner.tests[haFirst.ID]; cur != nil {
		cur.Status = "RUNNING"
		cur.StartedAt = &now
	}
	haRunner.mu.Unlock()
	if err := haRunner.AdjustDuration(haFirst.ID, 25*time.Second); err != nil {
		t.Fatalf("haRunner AdjustDuration on overlapped staged test with MaxVUsers=10 failed: %v", err)
	}

	// Verify promotePendingTests defers cleanly without spinning when storage returns TestQuotaExceededError.
	store2, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r1-so02-reject.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore store2: %v", err)
	}
	t.Cleanup(func() { _ = store2.Close() })
	if err := store2.SaveProject(&storage.Project{
		ID:       "proj-r1-so02",
		Name:     "R1 SO-02 Project 2",
		Settings: storage.ProjectSettings{MaxVUsers: 10},
	}); err != nil {
		t.Fatalf("SaveProject store2: %v", err)
	}
	rejectStore := &r1QuotaRejectingStartStore{
		SQLiteStore: store2,
		reason:      `project "proj-r1-so02" VUser limit (10) exceeded`,
	}
	runner2 := NewTestRunner(4, NewHub(), nil)
	runner2.scaleOutEnabled = false
	runner2.testStore = rejectStore
	runner2.projectStore = store2
	runner2.setExecutionBackend(&scheduleExecutionBackend{started: make(chan string, 2)})
	runner2.StoreScript(&dsl.Script{
		ID:        "r1-so02-script",
		Name:      "R1 SO-02 Script",
		ProjectID: "proj-r1-so02",
		Protocol:  protoName,
		Version:   "1",
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
	})
	pending, err := runner2.CreateTest(CreateTestRequest{
		Name:      "Pending quota defer",
		ProjectID: "proj-r1-so02",
		Duration:  "10s",
		ScriptID:  "r1-so02-script",
		VUsers:    1,
	})
	if err != nil {
		t.Fatalf("CreateTest pending: %v", err)
	}
	pendingSince := time.Now().UTC().Add(-time.Minute)
	runner2.mu.Lock()
	if err := runner2.markTestPendingLockedWithExpectedTerm(runner2.tests[pending.ID], "waiting for project slot", nil); err != nil {
		runner2.mu.Unlock()
		t.Fatalf("markTestPendingLockedWithExpectedTerm: %v", err)
	}
	runner2.tests[pending.ID].PendingSince = &pendingSince
	runner2.mu.Unlock()
	runner2.promotePendingTests()
	if rejectStore.calls.Load() != 1 {
		t.Fatalf("promotePendingTests called SaveTestStartIfNoDeploymentLease %d times, want 1 (deferred cleanly)", rejectStore.calls.Load())
	}
	gotPending, _ := runner2.GetTest(pending.ID)
	// SO-63: the shown reason is the queue's plain quota wording, never the
	// ledger's raw text with its point-in-time counts.
	wantDeferReason := "waiting for project VUser capacity"
	if gotPending == nil || gotPending.Status != "PENDING" || gotPending.PendingReason != wantDeferReason {
		t.Fatalf("pending test state after storage quota refusal = %+v, want PENDING with reason %q", gotPending, wantDeferReason)
	}

	// Verify live ReconcilePendingTests coalescing: concurrent callers during pass 1 schedule pass 2
	// rather than blocking or losing the rerun signal.
	coalStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r1-so02-coalesce.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore coalStore: %v", err)
	}
	t.Cleanup(func() { _ = coalStore.Close() })
	if err := coalStore.SaveProject(&storage.Project{
		ID:       "proj-r1-so02-coal",
		Name:     "R1 SO-02 Coalesce Project",
		Settings: storage.ProjectSettings{MaxVUsers: 1},
	}); err != nil {
		t.Fatalf("SaveProject coalStore: %v", err)
	}
	coalRunner := NewTestRunner(4, NewHub(), nil)
	coalRunner.scaleOutEnabled = false
	coalRunner.testStore = coalStore
	coalRunner.projectStore = coalStore
	coalStarted := make(chan string, 4)
	coalRunner.setExecutionBackend(&scheduleExecutionBackend{started: coalStarted})
	coalRunner.StoreScript(&dsl.Script{
		ID:        "r1-so02-script",
		Name:      "R1 SO-02 Script",
		ProjectID: "proj-r1-so02-coal",
		Protocol:  protoName,
		Version:   "1",
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
	})
	blocker, err := coalRunner.CreateTest(CreateTestRequest{
		Name:      "Capacity blocker",
		ProjectID: "proj-r1-so02-coal",
		Duration:  "10s",
		ScriptID:  "r1-so02-script",
		VUsers:    1,
	})
	if err != nil {
		t.Fatalf("CreateTest blocker: %v", err)
	}
	if err := coalRunner.StartTest(blocker.ID); err != nil {
		t.Fatalf("StartTest blocker: %v", err)
	}
	select {
	case <-coalStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for blocker start")
	}
	queuedPending, err := coalRunner.CreateTest(CreateTestRequest{
		Name:      "Coalesced pending test",
		ProjectID: "proj-r1-so02-coal",
		Duration:  "10s",
		ScriptID:  "r1-so02-script",
		VUsers:    1,
	})
	if err != nil {
		t.Fatalf("CreateTest queuedPending: %v", err)
	}
	if err := coalRunner.StartTest(queuedPending.ID); err != nil {
		t.Fatalf("StartTest queuedPending (should queue): %v", err)
	}
	pass1Entered := make(chan struct{})
	allowPass1Finish := make(chan struct{})
	var pass2Ran atomic.Bool
	setReconcilePendingPassHook(coalRunner, func(pass int) {
		switch pass {
		case 1:
			close(pass1Entered)
			<-allowPass1Finish
		case 2:
			pass2Ran.Store(true)
			coalRunner.mu.Lock()
			if cur := coalRunner.tests[blocker.ID]; cur != nil {
				cur.Status = "STOPPED"
			}
			coalRunner.mu.Unlock()
		}
	})
	var pass1Done sync.WaitGroup
	pass1Done.Add(1)
	go func() {
		defer pass1Done.Done()
		coalRunner.ReconcilePendingTests()
	}()
	select {
	case <-pass1Entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ReconcilePendingTests pass 1")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			coalRunner.ReconcilePendingTests()
		}()
	}
	wg.Wait()
	close(allowPass1Finish)
	pass1Done.Wait()
	if !pass2Ran.Load() {
		t.Fatal("expected concurrent ReconcilePendingTests callers during pass 1 to trigger pass 2 rerun")
	}
	select {
	case promotedID := <-coalStarted:
		if promotedID != queuedPending.ID {
			t.Fatalf("promoted test = %q, want %q", promotedID, queuedPending.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pass 2 to promote queuedPending")
	}
}

func TestR1ReconcilePendingTestsCoalescesConcurrentCallers(t *testing.T) {
	protoName := registerRunnerTestProtocol(t, "r1-coalesce-proto", func() protocol.Protocol {
		return &blockingPendingPromotionProtocol{}
	})
	coalRunner := NewTestRunner(4, NewHub(), nil)
	coalRunner.scaleOutEnabled = false
	coalRunner.settings.General.MaxConcurrentTests = 1
	coalStarted := make(chan string, 4)
	coalRunner.setExecutionBackend(&scheduleExecutionBackend{started: coalStarted})
	coalRunner.StoreScript(&dsl.Script{
		ID:        "r1-coal-script",
		Name:      "R1 Coalesce Script",
		ProjectID: "proj-r1-coal",
		Protocol:  protoName,
		Version:   "1",
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Target: "/"}},
	})
	blocker, err := coalRunner.CreateTest(CreateTestRequest{
		Name:      "Capacity blocker",
		ProjectID: "proj-r1-coal",
		Duration:  "10s",
		ScriptID:  "r1-coal-script",
		VUsers:    1,
	})
	if err != nil {
		t.Fatalf("CreateTest blocker: %v", err)
	}
	if err := coalRunner.StartTest(blocker.ID); err != nil {
		t.Fatalf("StartTest blocker: %v", err)
	}
	select {
	case <-coalStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for blocker start")
	}
	queuedPending, err := coalRunner.CreateTest(CreateTestRequest{
		Name:      "Coalesced pending test",
		ProjectID: "proj-r1-coal",
		Duration:  "10s",
		ScriptID:  "r1-coal-script",
		VUsers:    1,
	})
	if err != nil {
		t.Fatalf("CreateTest queuedPending: %v", err)
	}
	if err := coalRunner.StartTest(queuedPending.ID); err != nil {
		t.Fatalf("StartTest queuedPending (should queue): %v", err)
	}
	pass1Entered := make(chan struct{})
	allowPass1Finish := make(chan struct{})
	var pass2Ran atomic.Bool
	setReconcilePendingPassHook(coalRunner, func(pass int) {
		switch pass {
		case 1:
			close(pass1Entered)
			<-allowPass1Finish
		case 2:
			pass2Ran.Store(true)
			coalRunner.mu.Lock()
			if cur := coalRunner.tests[blocker.ID]; cur != nil {
				cur.Status = "STOPPED"
			}
			coalRunner.mu.Unlock()
		}
	})
	var pass1Done sync.WaitGroup
	pass1Done.Add(1)
	go func() {
		defer pass1Done.Done()
		coalRunner.ReconcilePendingTests()
	}()
	select {
	case <-pass1Entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ReconcilePendingTests pass 1")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			coalRunner.ReconcilePendingTests()
		}()
	}
	wg.Wait()
	close(allowPass1Finish)
	pass1Done.Wait()
	if !pass2Ran.Load() {
		t.Fatal("expected concurrent ReconcilePendingTests callers during pass 1 to trigger pass 2 rerun")
	}
	select {
	case promotedID := <-coalStarted:
		if promotedID != queuedPending.ID {
			t.Fatalf("promoted test = %q, want %q", promotedID, queuedPending.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pass 2 to promote queuedPending")
	}
}

func TestR1FlagOffSharedWebSocketDeliversDebugEvents(t *testing.T) {
	srv := NewServer(ServerConfig{
		Addr:            "127.0.0.1:0",
		ScaleOutEnabled: false,
	})
	go srv.hub.Run()
	t.Cleanup(srv.hub.Stop)

	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.handleWebSocket(w, r)
	}))
	defer hs.Close()

	wsURL := "ws" + strings.TrimPrefix(hs.URL, "http") + "?project_id=default"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		if resp != nil {
			t.Fatalf("Dial /api/v1/ws failed status=%d err=%v", resp.StatusCode, err)
		}
		t.Fatalf("Dial /api/v1/ws failed: %v", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(2 * time.Second)
	for srv.hub.ClientCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	srv.hub.BroadcastScopedJSON("", "default", map[string]any{
		"type": "script_debug_output",
		"data": map[string]any{
			"session_id": "dbg-r1-1",
			"project_id": "default",
		},
	})

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, readErr := conn.ReadMessage()
	if readErr != nil {
		t.Fatalf("expected script_debug_output on flag-off /api/v1/ws, got read err: %v", readErr)
	}
	if !strings.Contains(string(msg), "script_debug_output") {
		t.Fatalf("unexpected WS message on flag-off /api/v1/ws: %s", msg)
	}

	// With scale-out enabled, shared /api/v1/ws keeps nil debugAuthorizer.
	srvScaleOut := NewServer(ServerConfig{
		Addr:            "127.0.0.1:0",
		ScaleOutEnabled: true,
	})
	go srvScaleOut.hub.Run()
	t.Cleanup(srvScaleOut.hub.Stop)
	hs2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srvScaleOut.handleWebSocket(w, r)
	}))
	defer hs2.Close()
	wsURL2 := "ws" + strings.TrimPrefix(hs2.URL, "http") + "?project_id=default"
	conn2, _, err := websocket.DefaultDialer.Dial(wsURL2, nil)
	if err != nil {
		t.Fatalf("Dial scale-out /api/v1/ws: %v", err)
	}
	defer conn2.Close()
	deadline = time.Now().Add(2 * time.Second)
	for srvScaleOut.hub.ClientCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	srvScaleOut.hub.BroadcastScopedJSON("", "default", map[string]any{
		"type": "script_debug_output",
		"data": map[string]any{
			"session_id": "dbg-r1-1",
			"project_id": "default",
		},
	})
	_ = conn2.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, msg2, err2 := conn2.ReadMessage(); err2 == nil {
		t.Fatalf("expected scale-out /api/v1/ws to suppress script_debug_output, got: %s", msg2)
	}
}

type r1SpyReplayStore struct {
	*storage.SQLiteStore
	acquireCalls atomic.Int32
}

func (s *r1SpyReplayStore) TryAcquireReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string, ttl time.Duration, globalLimit, projectLimit int) (storage.ReplaySessionLeaseAcquireResult, error) {
	s.acquireCalls.Add(1)
	return s.SQLiteStore.TryAcquireReplaySessionLease(ctx, sessionID, ownerToken, projectID, ttl, globalLimit, projectLimit)
}

func TestR1FlagOffBrowserRecordingHasNoDurable30sLease(t *testing.T) {
	sqlStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r1-so04.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })
	spy := &r1SpyReplayStore{SQLiteStore: sqlStore}

	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 spy,
		HAExecutionLeadership: false,
		ScaleOutEnabled:       false,
	})
	srv.replaySessionLeaseTTL = 50 * time.Millisecond
	installBrowserRecorderBackend(t, srv, newFakeBrowserRecorder(&recbrowser.Session{StartURL: "https://example.com"}))

	info, err := srv.browserRecording.Start(BrowserRecordingStartRequest{
		Name:      "R1 standalone recording",
		StartURL:  "https://example.com",
		ProjectID: "default",
	})
	if err != nil {
		t.Fatalf("browserRecording.Start: %v", err)
	}
	if spy.acquireCalls.Load() != 0 {
		t.Fatalf("standalone flag-off browser recording acquired %d durable leases, want 0", spy.acquireCalls.Load())
	}
	time.Sleep(90 * time.Millisecond)
	cur, ok := srv.browserRecording.Get(info.ID)
	if !ok {
		t.Fatalf("session %q disappeared", info.ID)
	}
	if cur.Status != BrowserRecordingActive {
		t.Fatalf("status after >TTL sleep on standalone = %q (err=%q), want %q", cur.Status, cur.Error, BrowserRecordingActive)
	}
	_, _ = srv.browserRecording.Stop(info.ID)
}

func TestR1FlagOffMirrorCadenceReadinessRoutesPeerHeadersAndHeartbeat(t *testing.T) {
	sqlStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r1-so05-07.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })

	// 1. Flag-off HA standby: no 1s mirror loop, and generatorRPCReadiness does not short-circuit as scale-out standby.
	standby := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 sqlStore,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       false,
	})
	standby.leadership.relinquish()
	standby.startTestMirrorCadence()
	if standby.testMirrorCancel != nil {
		t.Fatal("startTestMirrorCadence should be a no-op when scaleOutEnabled=false")
	}
	backend := &wp22WorkerInventoryBackend{}
	check := standby.generatorRPCReadinessWithBackend(context.Background(), backend)
	if check.Message == "standby controller does not drive generator RPC" {
		t.Fatalf("flag-off HA standby skipped generator_rpc readiness unexpectedly: %+v", check)
	}

	// Flag-off follower does not refuse compute/deployment-target/cluster mutations with primary-slot 503.
	_ = sqlStore.SaveDomain(&storage.Domain{ID: "default", Name: "Default"})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/system/deployment-targets/default", bytes.NewReader([]byte(`{"provider":"kubernetes","updated_at":"2026-01-01T00:00:00Z"}`)))
	req.SetPathValue("id", "default")
	rec := httptest.NewRecorder()
	standby.handleUpdateDomainDeploymentTarget(rec, req)
	if rec.Code == http.StatusServiceUnavailable && strings.Contains(rec.Body.String(), "not execution leader") {
		t.Fatalf("flag-off HA standby refused deployment target update with leader-only 503: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Standalone (HA=false, ScaleOut=false): no heartbeat loop, /api/v1/system/controllers returns local snapshot,
	// and spoofed X-APEXLoad-Peer-* headers are stripped without 401.
	standalone := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 sqlStore,
		HAExecutionLeadership: false,
		ScaleOutEnabled:       false,
	})
	hbCtx, hbCancel := context.WithCancel(context.Background())
	defer hbCancel()
	standalone.startControllerInstanceHeartbeat(hbCtx)
	if standalone.controllerHeartbeatCancel != nil {
		t.Fatal("startControllerInstanceHeartbeat should not run when HA and scaleOut are both disabled")
	}
	rows, listErr := sqlStore.ListLiveControllerInstancesContext(context.Background())
	if listErr != nil {
		t.Fatalf("ListLiveControllerInstancesContext: %v", listErr)
	}
	if len(rows) != 0 {
		t.Fatalf("expected 0 DB controller_instances rows when HA=false && ScaleOut=false, got %d", len(rows))
	}

	ctrlReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/controllers", nil)
	ctrlRec := httptest.NewRecorder()
	standalone.handleListControllerInstances(ctrlRec, ctrlReq)
	if ctrlRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/controllers = %d %s", ctrlRec.Code, ctrlRec.Body.String())
	}
	var ctrlBody ControllerInstancesResponse
	if err := json.Unmarshal(ctrlRec.Body.Bytes(), &ctrlBody); err != nil {
		t.Fatalf("decode controllers response: %v", err)
	}
	if len(ctrlBody.Controllers) != 1 || ctrlBody.Controllers[0].ID != standalone.controllerID ||
		ctrlBody.Controllers[0].StartedAt.IsZero() || ctrlBody.Controllers[0].HeartbeatAt.IsZero() || ctrlBody.Controllers[0].ExpiresAt.IsZero() {
		t.Fatalf("unexpected local controllers snapshot: %+v", ctrlBody.Controllers)
	}

	// Standalone fallback works even when store == nil (no registry store).
	standaloneNilStore := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		HAExecutionLeadership: false,
		ScaleOutEnabled:       false,
	})
	nilReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/controllers", nil)
	nilRec := httptest.NewRecorder()
	standaloneNilStore.handleListControllerInstances(nilRec, nilReq)
	if nilRec.Code != http.StatusOK {
		t.Fatalf("standalone nil-store GET /api/v1/system/controllers = %d %s, want 200", nilRec.Code, nilRec.Body.String())
	}

	// Verify scaleOutPrimaryFencingEnabled is false under HA flag-off.
	if standby.scaleOutPrimaryFencingEnabled() {
		t.Fatal("scaleOutPrimaryFencingEnabled() must be false when scaleOutEnabled=false")
	}

	// Verify withOwnerRouting skips ownerRoutingResponseWriter wrapping when scaleOutEnabled=false.
	mismatchHeaderHandler := standalone.withOwnerRouting("GET /api/v1/health", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(ownerMismatchHeader, "1")
		w.WriteHeader(http.StatusOK)
	}))
	mismatchRec := httptest.NewRecorder()
	mismatchHeaderHandler.ServeHTTP(mismatchRec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if got := mismatchRec.Header().Get(ownerMismatchHeader); got != "1" {
		t.Fatalf("flag-off withOwnerRouting wrapped response unexpectedly: %s=%q, want 1", ownerMismatchHeader, got)
	}

	// SO-06: non-internal route with spoofed X-APEXLoad-Peer-* headers strips them without returning 401.
	sawHeader := false
	h := standalone.withOwnerRouting("GET /api/v1/system/controllers", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if strings.HasPrefix(strings.ToLower(k), peerHeaderPrefix) {
				sawHeader = true
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	spoofReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/controllers", nil)
	spoofReq.Header.Set(peerHopHeader, "1")
	spoofReq.Header.Set(peerSignatureHeader, "deadbeef")
	spoofReq.Header.Set(peerSourceControllerHeader, "attacker")
	spoofRec := httptest.NewRecorder()
	h.ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusOK {
		t.Fatalf("flag-off non-internal route with spoofed peer header = %d %s, want 200", spoofRec.Code, spoofRec.Body.String())
	}
	if sawHeader {
		t.Fatal("flag-off withOwnerRouting left X-APEXLoad-Peer-* header intact")
	}

	// Internal peer command endpoint still fails closed with 401 when scaleOutEnabled=false.
	intReq := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/ping", strings.NewReader("{}"))
	intRec := httptest.NewRecorder()
	standalone.withPeerEnvelope(http.HandlerFunc(standalone.handleInternalPeerCommand)).ServeHTTP(intRec, intReq)
	if intRec.Code != http.StatusUnauthorized {
		t.Fatalf("flag-off /internal/v1/commands/ping = %d, want 401", intRec.Code)
	}
}
