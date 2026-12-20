package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/recordbridge"
	"github.com/jasonczech/apexload/pkg/recorder"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestR6SO23ProxyRecordedScriptSaveAndWorkerBrowserReject(t *testing.T) {
	store, _, primary, worker, standby := setupWP25Cluster(t, nil)
	const projectID = "proj-r6-so23"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "R6 SO23", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	proxyRec := recorder.New(":0")
	primary.srv.recorder = proxyRec
	proxySess, err := proxyRec.StartSession("proxy-r6-so23", "Proxy R6 SO23", recorder.SessionFilters{}, nil)
	if err != nil {
		t.Fatalf("StartSession(proxy): %v", err)
	}
	proxySess.ProjectID = projectID
	proxySess.BaseURL = "https://shop.example.test"
	proxySess.Requests = append(proxySess.Requests, recorder.RecordedRequest{
		Seq:          1,
		Method:       http.MethodGet,
		URL:          "https://shop.example.test/cart",
		Path:         "/cart",
		StatusCode:   200,
		ResponseBody: `{"items":[]}`,
	})
	converted := recorder.ConvertSession(proxySess, "Checkout Proxy Draft")
	if converted == nil || converted.Script == nil {
		t.Fatal("ConvertSession returned nil")
	}
	converted.Script.ProjectID = projectID

	// Create via standby -> forwards to primary (where proxy recorder lives).
	createPayload, _ := json.Marshal(map[string]any{
		"project_id":                  projectID,
		"source_recording_session_id": proxySess.ID,
		"script":                      converted.Script,
	})
	createReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/scripts", bytes.NewReader(createPayload))
	createReq.Header.Set("Content-Type", "application/json")
	createResp, err := http.DefaultClient.Do(createReq)
	if err != nil {
		t.Fatalf("POST /api/v1/scripts via standby: %v", err)
	}
	createBody, _ := io.ReadAll(createResp.Body)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated && createResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/scripts via standby = %d %s", createResp.StatusCode, createBody)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(createBody, &created); err != nil || created.ID == "" {
		t.Fatalf("decode created script: %v body=%s", err, createBody)
	}

	// Update via worker -> forwards to primary and preserves proxy recording provenance.
	putPayload, _ := json.Marshal(map[string]any{
		"project_id":                  projectID,
		"source_recording_session_id": proxySess.ID,
		"script":                      converted.Script,
	})
	putReq, _ := http.NewRequest(http.MethodPut, worker.http.URL+"/api/v1/scripts/"+created.ID, bytes.NewReader(putPayload))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT /api/v1/scripts/{id} via worker: %v", err)
	}
	putBody, _ := io.ReadAll(putResp.Body)
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/scripts/{id} via worker = %d %s", putResp.StatusCode, putBody)
	}

	// Batch import commit via standby also forwards to primary and resolves proxy recorder provenance.
	batchScript := *converted.Script
	batchScript.Name = "Checkout Proxy Batch Draft"
	batchPayload, _ := json.Marshal(map[string]any{
		"operation_id":                 "11111111-2222-4333-8444-555555555555",
		"source_profile":               "recorder",
		"scripts":                      []dsl.Script{batchScript},
		"source_recording_session_ids": []string{proxySess.ID},
	})
	batchReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/scripts/import/commit-batch?project_id="+projectID, bytes.NewReader(batchPayload))
	batchReq.Header.Set("Content-Type", "application/json")
	batchResp, err := http.DefaultClient.Do(batchReq)
	if err != nil {
		t.Fatalf("POST /api/v1/scripts/import/commit-batch via standby: %v", err)
	}
	batchBody, _ := io.ReadAll(batchResp.Body)
	_ = batchResp.Body.Close()
	if batchResp.StatusCode != http.StatusCreated && batchResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/scripts/import/commit-batch via standby = %d %s", batchResp.StatusCode, batchBody)
	}

	// Register a headed-browser recording on worker slot 1 (primary marked saturated so placement
	// routes to worker); primary's attestRecordingBaselineCapture must discover it across slots
	// and reject direct /scripts creation as unattested (409), and fail closed (503) if worker
	// lookup fails.
	targetSrv := startPausedDebugHTTPTarget(t)
	slot0 := 0
	slot1 := 1
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "saturated", 900)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)
	stubBrowserRecordingDependencyProbe(t, nil)
	if runtime.GOOS == "linux" {
		t.Setenv("DISPLAY", ":0")
	}
	installBrowserRecorderBackend(t, worker.srv, newFakeBrowserRecorder(recordedBrowserArtifact()))
	browserReqBody, _ := json.Marshal(map[string]any{
		"project_id": projectID,
		"name":       "Worker Headed Rec",
		"start_url":  targetSrv.URL,
	})
	bStartReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/browser-recorder/sessions", bytes.NewReader(browserReqBody))
	bStartReq.Header.Set("Content-Type", "application/json")
	bStartResp, err := http.DefaultClient.Do(bStartReq)
	if err != nil {
		t.Fatalf("start browser recording: %v", err)
	}
	var startedBrowser struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	bStartRaw, _ := io.ReadAll(bStartResp.Body)
	_ = bStartResp.Body.Close()
	if bStartResp.StatusCode != http.StatusOK && bStartResp.StatusCode != http.StatusCreated {
		t.Fatalf("start browser recording = %d %s", bStartResp.StatusCode, bStartRaw)
	}
	if err := json.Unmarshal(bStartRaw, &startedBrowser); err != nil || startedBrowser.Session.ID == "" {
		t.Fatalf("decode browser recording start: %v %s", err, bStartRaw)
	}
	defer func() {
		stopReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/browser-recorder/sessions/"+startedBrowser.Session.ID+"/stop", nil)
		if resp, err := http.DefaultClient.Do(stopReq); err == nil {
			_ = resp.Body.Close()
		}
	}()

	spoofPayload, _ := json.Marshal(map[string]any{
		"project_id":                  projectID,
		"source_recording_session_id": startedBrowser.Session.ID,
		"script":                      converted.Script,
	})
	spoofReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts", bytes.NewReader(spoofPayload))
	spoofReq.Header.Set("Content-Type", "application/json")
	spoofResp, err := http.DefaultClient.Do(spoofReq)
	if err != nil {
		t.Fatalf("POST spoof /scripts: %v", err)
	}
	spoofBody, _ := io.ReadAll(spoofResp.Body)
	_ = spoofResp.Body.Close()
	if spoofResp.StatusCode != http.StatusConflict || !strings.Contains(string(spoofBody), "headed-browser drafts must be saved through the server-side browser conversion endpoint") {
		t.Fatalf("direct /scripts save with worker browser recording ID = %d %s, want 409 conflict", spoofResp.StatusCode, spoofBody)
	}

	// Medium 9 (SO-23): when a live worker's list-browser-recordings RPC fails, direct
	// /scripts save with source_recording_session_id must fail closed with 503 rather
	// than silently trusting only slot 0.
	worker.http.Close()
	failClosedReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts", bytes.NewReader(spoofPayload))
	failClosedReq.Header.Set("Content-Type", "application/json")
	failClosedResp, err := http.DefaultClient.Do(failClosedReq)
	if err != nil {
		t.Fatalf("POST /scripts when live worker unreachable: %v", err)
	}
	_ = failClosedResp.Body.Close()
	if failClosedResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST /scripts when live worker lookup fails = %d, want 503", failClosedResp.StatusCode)
	}

	// Strict mode must also fail closed (503) when a worker slot's execution lease
	// observation returns Unavailable.
	origStore := primary.srv.store
	primary.srv.store = &slot1LeaseUnavailableStore{multiSlotMemoryLeaseStore: store}
	primary.srv.invalidateExecutionLeaseForSlot(1)
	defer func() {
		primary.srv.store = origStore
		primary.srv.invalidateExecutionLeaseForSlot(1)
	}()
	unavailReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts", bytes.NewReader(spoofPayload))
	unavailReq.Header.Set("Content-Type", "application/json")
	unavailResp, err := http.DefaultClient.Do(unavailReq)
	if err != nil {
		t.Fatalf("POST /scripts when worker lease unavailable: %v", err)
	}
	_ = unavailResp.Body.Close()
	if unavailResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST /scripts when worker lease unavailable = %d, want 503", unavailResp.StatusCode)
	}
}

type slot1LeaseUnavailableStore struct {
	*multiSlotMemoryLeaseStore
}

func (s *slot1LeaseUnavailableStore) GetSchedulerLease(name string) (*storage.SchedulerLease, error) {
	if name == "controller-execution-slot-1" {
		return nil, errors.New("transient slot 1 lease lookup failure")
	}
	return s.multiSlotMemoryLeaseStore.GetSchedulerLease(name)
}

type recordingRetentionOrderStore struct {
	*multiSlotMemoryLeaseStore
	mu                sync.Mutex
	retainSawCanceled bool
	retainCallCount   int
	retainSessionID   string
}

func (s *recordingRetentionOrderStore) RetainReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	s.retainCallCount++
	s.retainSessionID = sessionID
	if ctx == nil || ctx.Err() != nil {
		s.retainSawCanceled = true
	}
	s.mu.Unlock()
	return s.multiSlotMemoryLeaseStore.RetainReplaySessionLease(ctx, sessionID, ownerToken, projectID, ttl)
}

func TestR6SO24FinishLiveStopContextAndPostSweep410AndSupportFallback(t *testing.T) {
	baseStore, _, primary, worker, standby := setupWP25Cluster(t, nil)
	ctxStore := &recordingRetentionOrderStore{multiSlotMemoryLeaseStore: baseStore}
	for _, srv := range []*Server{primary.srv, worker.srv, standby.srv} {
		srv.store = ctxStore
	}
	const projectID = "proj-r6-so24"
	now := time.Now().UTC()
	if err := baseStore.SaveProject(&storage.Project{ID: projectID, Name: "R6 SO24", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	slot0 := 0
	slot1 := 1
	upsertWP25InstanceRecord(t, baseStore, primary.srv, &slot0, "saturated", 900)
	upsertWP25InstanceRecord(t, baseStore, worker.srv, &slot1, "accepting", 100)

	stubBrowserRecordingDependencyProbe(t, nil)
	if runtime.GOOS == "linux" {
		t.Setenv("DISPLAY", ":0")
	}
	installBrowserRecorderBackend(t, worker.srv, newFakeBrowserRecorder(recordedBrowserArtifact()))

	// 1. Start and stop headed browser recording on worker slot 1; RetainReplaySessionLease
	// must receive a live (non-cancelled) context before finishLiveStop cancels live lease.
	targetSrv := startPausedDebugHTTPTarget(t)
	startBody, _ := json.Marshal(map[string]any{
		"project_id": projectID,
		"name":       "R6 Stop Retain",
		"start_url":  targetSrv.URL,
	})
	startReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/browser-recorder/sessions", bytes.NewReader(startBody))
	startReq.Header.Set("Content-Type", "application/json")
	startResp, err := http.DefaultClient.Do(startReq)
	if err != nil {
		t.Fatalf("start browser recording: %v", err)
	}
	var started struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	startRaw, _ := io.ReadAll(startResp.Body)
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK && startResp.StatusCode != http.StatusCreated {
		t.Fatalf("start browser recording = %d %s", startResp.StatusCode, startRaw)
	}
	if err := json.Unmarshal(startRaw, &started); err != nil || started.Session.ID == "" {
		t.Fatalf("decode browser recording start: %v %s", err, startRaw)
	}

	stopReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/browser-recorder/sessions/"+started.Session.ID+"/stop", nil)
	stopResp, err := http.DefaultClient.Do(stopReq)
	if err != nil {
		t.Fatalf("stop browser recording: %v", err)
	}
	_ = stopResp.Body.Close()
	if stopResp.StatusCode != http.StatusOK {
		t.Fatalf("stop browser recording = %d, want 200", stopResp.StatusCode)
	}

	ctxStore.mu.Lock()
	retainCalls := ctxStore.retainCallCount
	retainCanceled := ctxStore.retainSawCanceled
	ctxStore.mu.Unlock()
	if retainCalls == 0 || retainCanceled {
		t.Fatalf("RetainReplaySessionLease calls=%d sawCanceled=%v, want >=1 call with non-cancelled ctx", retainCalls, retainCanceled)
	}

	info, err := baseStore.LookupReplaySessionLeaseContext(context.Background(), started.Session.ID)
	if err != nil || !info.Exists || info.State != "retained" {
		t.Fatalf("post-stop lease info = %+v (err=%v), want state=retained", info, err)
	}

	// Cross-instance GET via standby must still read retained session on worker.
	getReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/browser-recorder/sessions/"+started.Session.ID, nil)
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		t.Fatalf("GET retained browser recording via standby: %v", err)
	}
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET retained browser recording via standby = %d, want 200", getResp.StatusCode)
	}

	// 2. Active session on a dead worker slot gets swept into a tombstone; lookups after sweep
	// return 410 Gone (session_host_lost) rather than 404, while POST .../convert with durable
	// save locator or /api/v1/support/requests retains fallback parity.
	deadWorkerSessionID := "br-r6-swept-410"
	_, workerOwner, _ := worker.srv.leadership.executionLeaseTermWithName()
	res, err := baseStore.TryAcquireReplaySessionLeaseWithSlot(context.Background(), deadWorkerSessionID, "owner-token", projectID, time.Hour, 100, 100, 1, workerOwner)
	if err != nil || res != storage.ReplaySessionLeaseAcquired {
		t.Fatalf("TryAcquireReplaySessionLeaseWithSlot = (%v, %v)", res, err)
	}

	// Simulate worker slot 1 lease lost before sweep runs on primary.
	worker.srv.leadership.relinquish()
	if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register primary: %v", err)
	}
	swept, err := primary.srv.sweepDeadSlotReplaySessionLeases(context.Background())
	if err != nil || swept != 1 {
		t.Fatalf("sweepDeadSlotReplaySessionLeases = (%d, %v), want (1, nil)", swept, err)
	}

	postSweepReq, _ := http.NewRequest(http.MethodGet, primary.http.URL+"/api/v1/browser-recorder/sessions/"+deadWorkerSessionID, nil)
	postSweepResp, err := http.DefaultClient.Do(postSweepReq)
	if err != nil {
		t.Fatalf("GET swept session: %v", err)
	}
	postSweepBody, _ := io.ReadAll(postSweepResp.Body)
	_ = postSweepResp.Body.Close()
	if postSweepResp.StatusCode != http.StatusGone || !strings.Contains(string(postSweepBody), "session_host_lost") {
		t.Fatalf("GET swept session = %d %s, want 410 session_host_lost", postSweepResp.StatusCode, postSweepBody)
	}

	// Pre/post-sweep fallback parity: convert still succeeds locally when a durable save locator exists.
	okSwap, err := baseStore.CompareAndSwapBrowserRecordingSaveLocator(storage.BrowserRecordingSaveLocator{
		RecordingID: deadWorkerSessionID,
		ProjectID:   projectID,
		State:       storage.BrowserRecordingSaveLocatorPublished,
		LocatorJSON: `{"script_id":"saved-locator-script"}`,
	}, "")
	if err != nil || !okSwap {
		t.Fatalf("CompareAndSwapBrowserRecordingSaveLocator = (%v, %v)", okSwap, err)
	}
	targetConvert := primary.srv.resolveSessionOwnerTarget(context.Background(), httptest.NewRequest(http.MethodPost, "/api/v1/browser-recorder/sessions/"+deadWorkerSessionID+"/convert", nil), routeClassSpec{
		Class:                     routeClassSessionOwner,
		RetainedReadLocalFallback: true,
	}, false)
	if !targetConvert.Local || targetConvert.SessionHostLost {
		t.Fatalf("post-sweep convert target with save locator = %+v, want Local=true SessionHostLost=false", targetConvert)
	}
}

func TestR6SO35PeerCommandTimeout(t *testing.T) {
	if peerCommandClientTimeout <= 0 {
		t.Fatalf("peerCommandClientTimeout = %v, want > 0", peerCommandClientTimeout)
	}
	store, _, primary, worker, _ := setupWP25Cluster(t, nil)

	unblock := make(chan struct{})
	t.Cleanup(func() { close(unblock) })
	slowPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-unblock:
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer slowPeer.Close()

	if primary.srv.peerKeyRing == nil {
		t.Fatal("expected peerKeyRing on primary")
	}

	slowPeerAddr := strings.TrimPrefix(slowPeer.URL, "http://")
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	code, _, err := primary.srv.postInternalPeerCommandToControllerAddr(ctx, "slow-peer", slowPeerAddr, "ping", map[string]any{}, nil, 4096)
	elapsed := time.Since(start)
	if err == nil || code != http.StatusServiceUnavailable {
		t.Fatalf("postInternalPeerCommandToControllerAddr(slow) = (%d, %v), want 503 + timeout error", code, err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("slow peer command took %v, expected bounded context/header timeout", elapsed)
	}

	// High 1 regression check: peerCommandClientTimeout must bound short commands with no
	// ctx deadline, while execute-start-grant (long transport) must NOT be cut off at it.
	origTimeout := peerCommandClientTimeout
	peerCommandClientTimeout = 50 * time.Millisecond
	defer func() { peerCommandClientTimeout = origTimeout }()

	delayPeer := httptest.NewServer(worker.srv.withPeerEnvelope(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(130 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})))
	defer delayPeer.Close()

	if shortCode, peerUnreachable, shortErr := primary.srv.postInternalPeerCommandToControllerAddr(context.Background(), worker.srv.controllerID, strings.TrimPrefix(delayPeer.URL, "http://"), "ping", map[string]any{}, nil, 4096); shortErr == nil || shortCode != http.StatusServiceUnavailable || !peerUnreachable {
		t.Fatalf("ping without ctx deadline past peerCommandClientTimeout = (%d, unreachable=%t, %v), want (503, unreachable=true, err)", shortCode, peerUnreachable, shortErr)
	}
	delayAddr := strings.TrimPrefix(delayPeer.URL, "http://")
	if !primary.srv.isPeerMarkedUnreachable(worker.srv.controllerID, delayAddr, time.Now()) {
		t.Fatalf("expected ping timeout to mark %s unreachable", delayAddr)
	}
	primary.srv.clearPeerUnreachable(worker.srv.controllerID, delayAddr)
	longCtx, longCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer longCancel()
	if longCode, _, longErr := primary.srv.postInternalPeerCommandToControllerAddr(longCtx, worker.srv.controllerID, delayAddr, "execute-start-grant", map[string]any{}, nil, 4096); longErr != nil || longCode != http.StatusOK {
		t.Fatalf("execute-start-grant exceeding peerCommandClientTimeout = (%d, %v), want 200 OK", longCode, longErr)
	}

	// Non-ping internal peer command hanging past peerCommandClientTimeout against a wedged
	// worker whose /ping also stalls must mark unreachable and evict slotPeerCache.
	wedgedUnblock := make(chan struct{})
	t.Cleanup(func() { close(wedgedUnblock) })
	wedgedPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-wedgedUnblock:
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer wedgedPeer.Close()
	wedgedAddr := strings.TrimPrefix(wedgedPeer.URL, "http://")
	slot1 := 1
	if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:                worker.srv.controllerID,
		ProcessNonce:      worker.srv.processNonce,
		InternalAddr:      wedgedAddr,
		BuildVersion:      "2.5.0-test",
		BuildCommit:       "wp25test",
		ExecutionSlot:     &slot1,
		State:             "accepting",
		WrappingKeyStatus: "healthy",
	}, 30*time.Second); err != nil {
		t.Fatalf("UpsertControllerInstanceContext(wedged): %v", err)
	}
	if cmdCode, cmdErr := primary.srv.postInternalPeerCommand(context.Background(), 1, "list-browser-recordings", map[string]any{}, nil, 4096); cmdErr == nil || cmdCode != http.StatusServiceUnavailable {
		t.Fatalf("postInternalPeerCommand(wedged) = (%d, %v), want 503", cmdCode, cmdErr)
	}
	if !primary.srv.isPeerMarkedUnreachable(worker.srv.controllerID, wedgedAddr, time.Now()) {
		t.Fatalf("expected wedged non-ping peer timeout to mark %s unreachable after ping probe", wedgedAddr)
	}
	primary.srv.slotPeerCacheMu.Lock()
	_, stillCached := primary.srv.slotPeerCache[1]
	primary.srv.slotPeerCacheMu.Unlock()
	if stillCached {
		t.Fatal("expected slot 1 peer cache entry to be evicted after wedged peer command timeout")
	}

	// Explicit caller cancellation must NOT mark the peer unreachable.
	primary.srv.clearPeerUnreachable(worker.srv.controllerID, wedgedAddr)
	cancelCtx, cancelFn := context.WithCancel(context.Background())
	time.AfterFunc(15*time.Millisecond, cancelFn)
	if cancelCode, peerUnreach, cancelErr := primary.srv.postInternalPeerCommandToControllerAddr(cancelCtx, worker.srv.controllerID, wedgedAddr, "ping", map[string]any{}, nil, 4096); cancelErr == nil || cancelCode != http.StatusServiceUnavailable || peerUnreach {
		t.Fatalf("caller-canceled ping = (%d, unreachable=%t, %v), want (503, unreachable=false, canceled)", cancelCode, peerUnreach, cancelErr)
	}
	if primary.srv.isPeerMarkedUnreachable(worker.srv.controllerID, wedgedAddr, time.Now()) {
		t.Fatalf("caller cancellation must not mark %s unreachable", wedgedAddr)
	}
}

func TestR6SO37BrowserRecorderDiscoveryIncludesDrainingWorkers(t *testing.T) {
	store, _, primary, worker, standby := setupWP25Cluster(t, nil)
	const projectID = "proj-r6-so37"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "R6 SO37", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	slot0 := 0
	slot1 := 1
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "saturated", 900)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 100)

	stubBrowserRecordingDependencyProbe(t, nil)
	if runtime.GOOS == "linux" {
		t.Setenv("DISPLAY", ":0")
	}
	installBrowserRecorderBackend(t, worker.srv, newFakeBrowserRecorder(recordedBrowserArtifact()))

	targetSrv := startPausedDebugHTTPTarget(t)
	startBody, _ := json.Marshal(map[string]any{
		"project_id": projectID,
		"name":       "Worker Slot 1 Draining Rec",
		"start_url":  targetSrv.URL,
	})
	startReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/browser-recorder/sessions", bytes.NewReader(startBody))
	startReq.Header.Set("Content-Type", "application/json")
	startResp, err := http.DefaultClient.Do(startReq)
	if err != nil {
		t.Fatalf("start browser recording: %v", err)
	}
	var started struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	startRaw, _ := io.ReadAll(startResp.Body)
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK && startResp.StatusCode != http.StatusCreated {
		t.Fatalf("start browser recording = %d %s", startResp.StatusCode, startRaw)
	}
	_ = json.Unmarshal(startRaw, &started)

	// Mark slot 1 as draining/past DesiredSlots=1 while keeping primary's effectiveMaxSlots=1
	// below slot 1 so discovery must still scan maxTrackedScaleOutSlots().
	primary.srv.scaleOutMaxSlots = 1
	primary.srv.setCachedScaleOutState(storage.ControllerScaleState{
		DesiredSlots:  1,
		DrainingSlots: []int{1},
	})
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "draining", 100)

	// Query sessions, storage-states, and devices from standby; all route to primary and must include worker slot 1.
	listReq, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/browser-recorder/sessions?project_id="+projectID, nil)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatalf("GET sessions: %v", err)
	}
	listBody, _ := io.ReadAll(listResp.Body)
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(listBody), started.Session.ID) {
		t.Fatalf("GET /browser-recorder/sessions = %d %s, want worker session %q", listResp.StatusCode, listBody, started.Session.ID)
	}

	for _, ep := range []string{"storage-states?project_id=" + projectID, "devices"} {
		req, _ := http.NewRequest(http.MethodGet, standby.http.URL+"/api/v1/browser-recorder/"+ep, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", ep, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /browser-recorder/%s = %d, want 200", ep, resp.StatusCode)
		}
	}
}

func TestR6SO38RetainedSessionHoldsLocalSlotWork(t *testing.T) {
	srv := NewServer(ServerConfig{
		Addr:            "127.0.0.1:0",
		ScaleOutEnabled: true,
	})
	srv.replaySessionReservations["retained-live"] = replaySessionReservation{
		state:     replaySessionReservationRetained,
		expiresAt: time.Now().Add(30 * time.Minute),
	}
	if !srv.hasLocalActiveSlotWork(1) {
		t.Fatal("expected hasLocalActiveSlotWork(1) = true while unexpired retained session exists")
	}

	srv.replaySessionReservations["retained-live"] = replaySessionReservation{
		state:     replaySessionReservationRetained,
		expiresAt: time.Now().Add(-1 * time.Minute),
	}
	if srv.hasLocalActiveSlotWork(1) {
		t.Fatal("expected hasLocalActiveSlotWork(1) = false once retained session has expired")
	}
}

func TestR6SO39DebugWebSocketTransientAuthGraceAndExplicitRevocation(t *testing.T) {
	hub := NewHub()
	go hub.Run()
	t.Cleanup(hub.Stop)

	var mode atomic.Int32 // 0 = allow, 1 = transient miss, 2 = explicit revoke
	var deliveryCalls atomic.Int32
	transientChecked := make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.serveDebugSessionWSWithDetailedAuth(
			w, r, "dbg-r6-so39", "proj-r6",
			func() (bool, bool) {
				switch mode.Load() {
				case 1:
					return false, true
				case 2:
					return false, false
				default:
					return true, false
				}
			},
			func(_ context.Context, _ string) (bool, bool) {
				switch mode.Load() {
				case 1:
					select {
					case transientChecked <- struct{}{}:
					default:
					}
					return false, true
				case 2:
					return false, false
				default:
					return true, false
				}
			},
			func(context.Context) (bool, bool) {
				deliveryCalls.Add(1)
				return true, false
			},
		)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	waitForHubClientCount(t, hub, 1)

	// 1. Two transient misses must drop queued debug messages WITHOUT closing the stream.
	mode.Store(1)
	hub.BroadcastJSON(map[string]any{"type": "script_debug_step", "debug_session_id": "dbg-r6-so39", "project_id": "proj-r6", "n": 1})
	hub.BroadcastJSON(map[string]any{"type": "script_debug_step", "debug_session_id": "dbg-r6-so39", "project_id": "proj-r6", "n": 2})

	for i := 0; i < 2; i++ {
		select {
		case <-transientChecked:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for transient auth evaluation %d", i+1)
		}
	}

	// 2. Recover authorization: subsequent event must arrive intact (without n=1/n=2) on the same open socket.
	mode.Store(0)
	hub.BroadcastJSON(map[string]any{"type": "script_debug_step", "debug_session_id": "dbg-r6-so39", "project_id": "proj-r6", "n": 3})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil || !strings.Contains(string(msg), `"n":3`) {
		t.Fatalf("expected recovered debug event n=3, got (%q, %v)", string(msg), err)
	}

	// 3. Explicit revocation (transient=false) must immediately close with ClosePolicyViolation (1008).
	mode.Store(2)
	hub.BroadcastJSON(map[string]any{"type": "script_debug_step", "debug_session_id": "dbg-r6-so39", "project_id": "proj-r6", "n": 4})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, closeErr := conn.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(closeErr, &ce) || ce.Code != websocket.ClosePolicyViolation {
		t.Fatalf("expected ClosePolicyViolation (1008) on explicit revocation, got %v", closeErr)
	}

	// 4. Exhausting 4 consecutive transient misses closes with 1008 (&& bound), while a
	// non-debug broadcast does NOT invoke deliveryAuth on a debug-only socket.
	waitForHubClientCount(t, hub, 0)
	deliveryCalls.Store(0)
	mode.Store(0)
	conn2, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial second debug ws: %v", err)
	}
	defer func() { _ = conn2.Close() }()
	waitForHubClientCount(t, hub, 1)
	hub.BroadcastJSON(map[string]any{"type": "test_status", "test_id": "unrelated", "project_id": "proj-r6"})
	mode.Store(1)
	for i := 0; i < 4; i++ {
		hub.BroadcastJSON(map[string]any{"type": "script_debug_step", "debug_session_id": "dbg-r6-so39", "project_id": "proj-r6", "n": 10 + i})
	}
	_ = conn2.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, closeErr2 := conn2.ReadMessage()
	var ce2 *websocket.CloseError
	if !errors.As(closeErr2, &ce2) || ce2.Code != websocket.ClosePolicyViolation {
		t.Fatalf("expected ClosePolicyViolation (1008) on 4th transient miss, got %v", closeErr2)
	}
	if got := deliveryCalls.Load(); got != 4 {
		t.Fatalf("expected deliveryAuth only for the four debug messages, got %d calls", got)
	}

	// Direct recordTransientAuthMiss checks && bounds + reset cleanly.
	var c Client
	t0 := time.Now()
	if !c.recordTransientAuthMiss(t0) || !c.recordTransientAuthMiss(t0.Add(time.Second)) || !c.recordTransientAuthMiss(t0.Add(2*time.Second)) {
		t.Fatal("first 3 transient misses within 10s should be graced")
	}
	if c.recordTransientAuthMiss(t0.Add(3 * time.Second)) {
		t.Fatal("4th consecutive transient miss within 10s must NOT be graced")
	}
	c.resetTransientAuthMisses()
	if !c.recordTransientAuthMiss(t0.Add(4 * time.Second)) {
		t.Fatal("first miss after reset should be graced")
	}
	if c.recordTransientAuthMiss(t0.Add(4*time.Second + debugWSTransientMissGraceWindow)) {
		t.Fatal("2nd miss after 10s window elapsed must NOT be graced")
	}

	// Low 2: immediate DB error during parent-scope project lookup must surface as transient=true
	// rather than explicit revocation (false, false).
	authStore, _, authSrv, _, _ := setupWP25Cluster(t, func(auth *AuthSettings) {
		auth.Mode = authModeTrustedHeaders
	})
	const wsAuthProj = "proj-ws-parent-err"
	if err := authStore.SaveProject(&storage.Project{ID: wsAuthProj, Name: "WS Parent Err", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	user := &storage.User{
		ID:          "u-ws-parent",
		Subject:     "sub-ws-parent",
		Email:       "ws@example.test",
		DisplayName: "WS User",
		Active:      true,
		Bindings: []*storage.UserRoleBinding{{
			ID:        "b-ws-v",
			UserID:    "u-ws-parent",
			ScopeType: "domain",
			ScopeID:   "dom-1",
			Role:      RoleViewer,
		}},
	}
	if err := authStore.SaveUser(user); err != nil {
		t.Fatalf("SaveUser: %v", err)
	}
	var failProj atomic.Bool
	authSrv.srv.store = &wsFailingGetProjectStore{multiSlotMemoryLeaseStore: authStore, fail: &failProj}
	authReq := httptest.NewRequest(http.MethodGet, "/api/v1/ws", nil)
	wsIdentity := authenticatedUserFromStoredUser(user)
	wsIdentity.LocalScopeBoundViewer = true
	authReq = withAuthenticatedContext(authReq, authResolution{User: wsIdentity})
	detailedAuth := authSrv.srv.websocketBoundedScopedAuthorizerDetailed(authReq)
	failProj.Store(true)
	if allowed, transient := detailedAuth(context.Background(), wsAuthProj, false, false); allowed || !transient {
		t.Fatalf("immediate GetProject store failure = (allowed=%t, transient=%t), want (false, true)", allowed, transient)
	}
}

type wsFailingGetProjectStore struct {
	*multiSlotMemoryLeaseStore
	fail *atomic.Bool
}

func (s *wsFailingGetProjectStore) GetProject(id string) (*storage.Project, error) {
	if s.fail != nil && s.fail.Load() {
		return nil, errors.New("immediate parent-scope DB failure")
	}
	return s.multiSlotMemoryLeaseStore.GetProject(id)
}

func TestR6SO40SessionPlacementExcludesSaturatedOverThresholdAndDraining(t *testing.T) {
	store, _, primary, worker, _ := setupWP25Cluster(t, nil)
	const projectID = "proj-r6-so40"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "R6 SO40", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	slot0 := 0
	slot1 := 1
	// Worker is accepting but at/above placement_threshold (750 milli); primary is also at 780 milli.
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 780)
	upsertWP25InstanceRecord(t, store, worker.srv, &slot1, "accepting", 760)

	target := primary.srv.pickSessionCreateTarget(context.Background(), false, false)
	if !target.Unavailable {
		t.Fatalf("expected Unavailable=true when all open slots exceed placement_threshold, got %+v", target)
	}

	// Over-threshold on standby/primary HTTP route returns 503 Service Unavailable.
	body, _ := json.Marshal(ScriptDebugStartRequest{
		StartPaused: true,
		ProjectID:   projectID,
		Script: &dsl.Script{
			Name:     "Saturated Create Reject",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
			Actions:  []dsl.Action{{Name: "a", Type: "request", Method: "GET", Target: "/"}},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/scripts/debug/sessions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST debug/sessions: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST debug/sessions when all slots >= placement_threshold = %d, want 503", resp.StatusCode)
	}

	// isPeer=true refuses session-create when the receiver slot is marked draining.
	worker.srv.setCachedScaleOutState(storage.ControllerScaleState{
		DesiredSlots:  2,
		DrainingSlots: []int{1},
	})
	peerTarget := worker.srv.pickSessionCreateTarget(context.Background(), true, false)
	if !peerTarget.Unavailable {
		t.Fatalf("expected peer session create to refuse when receiver slot is draining, got %+v", peerTarget)
	}

	// Clearing drain restores acceptance, and isPeer=true refuses when controllerLoad is
	// latched saturated without mutating either sampler's lastSampleAt window.
	worker.srv.setCachedScaleOutState(storage.ControllerScaleState{
		DesiredSlots: 2,
	})
	worker.srv.metricsControllerLoad.mu.Lock()
	beforeMetricsSampleAt := worker.srv.metricsControllerLoad.lastSampleAt
	worker.srv.metricsControllerLoad.mu.Unlock()
	worker.srv.controllerLoad.mu.Lock()
	beforeHeartbeatSampleAt := worker.srv.controllerLoad.lastSampleAt
	worker.srv.controllerLoad.saturated = true
	worker.srv.controllerLoad.mu.Unlock()

	satPeerTarget := worker.srv.pickSessionCreateTarget(context.Background(), true, false)
	if !satPeerTarget.Unavailable {
		t.Fatalf("expected peer session create to refuse when controllerLoad is saturated, got %+v", satPeerTarget)
	}
	worker.srv.metricsControllerLoad.mu.Lock()
	afterMetricsSampleAt := worker.srv.metricsControllerLoad.lastSampleAt
	worker.srv.metricsControllerLoad.mu.Unlock()
	worker.srv.controllerLoad.mu.Lock()
	afterHeartbeatSampleAt := worker.srv.controllerLoad.lastSampleAt
	worker.srv.controllerLoad.saturated = false
	worker.srv.controllerLoad.mu.Unlock()
	if !afterMetricsSampleAt.Equal(beforeMetricsSampleAt) || !afterHeartbeatSampleAt.Equal(beforeHeartbeatSampleAt) {
		t.Fatalf("pickSessionCreateTarget(isPeer=true) mutated sampler timestamps: metrics=(%v -> %v) heartbeat=(%v -> %v)",
			beforeMetricsSampleAt, afterMetricsSampleAt, beforeHeartbeatSampleAt, afterHeartbeatSampleAt)
	}
	okPeerTarget := worker.srv.pickSessionCreateTarget(context.Background(), true, false)
	if !okPeerTarget.Local || okPeerTarget.Unavailable {
		t.Fatalf("expected peer session create to recover after saturation cleared, got %+v", okPeerTarget)
	}

	// Hop-0 (isPeer=false) must also reject locally saturated candidate and cold fallback.
	upsertWP25InstanceRecord(t, store, primary.srv, &slot0, "accepting", 100)
	primary.srv.controllerLoad.mu.Lock()
	primary.srv.controllerLoad.saturated = true
	primary.srv.controllerLoad.mu.Unlock()
	hop0SatTarget := primary.srv.pickSessionCreateTarget(context.Background(), false, false)
	primary.srv.controllerLoad.mu.Lock()
	primary.srv.controllerLoad.saturated = false
	primary.srv.controllerLoad.mu.Unlock()
	if !hop0SatTarget.Unavailable {
		t.Fatalf("expected hop-0 pickSessionCreateTarget to exclude locally saturated instance, got %+v", hop0SatTarget)
	}
}

func TestR6Low4SweptTombstoneCacheRetryQueue(t *testing.T) {
	now := time.Now().UTC()
	srv := NewServer(ServerConfig{ScaleOutEnabled: true})
	t1 := storage.SweptReplaySessionTombstone{
		SessionID:     "sess-tomb-retry-1",
		ProjectID:     storage.DefaultProjectID,
		ExecutionSlot: 1,
		ExpiresAt:     now.Add(time.Hour),
	}
	srv.requeuePendingSweptTombstones(now, []storage.SweptReplaySessionTombstone{t1})
	drained := srv.takePendingSweptTombstones(now, nil)
	if len(drained) != 1 || drained[0].SessionID != t1.SessionID {
		t.Fatalf("drained pending tombstones = %+v, want [%s]", drained, t1.SessionID)
	}
	if empty := srv.takePendingSweptTombstones(now, nil); len(empty) != 0 {
		t.Fatalf("expected drained queue to be empty, got %+v", empty)
	}
}

func TestR6SO38RetainedSessionRoutingSurvivesSameProcessTermRotation(t *testing.T) {
	store, _, primary, worker, _ := setupWP25Cluster(t, nil)
	const projectID = "proj-r6-so38-rot"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "R6 SO38 Rot", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	_, workerOwnerV1, gen1 := worker.srv.leadership.executionLeaseTermWithName()
	workerOwnerV2 := storage.ExecutionLeaseProcessKey(workerOwnerV1) + "99"
	if res, err := store.TryAcquireReplaySessionLeaseWithSlot(context.Background(), "sess-so38-rot", "tok-so38", projectID, time.Minute, 100, 10, 1, workerOwnerV1); err != nil || res != storage.ReplaySessionLeaseAcquired {
		t.Fatalf("TryAcquireReplaySessionLeaseWithSlot: res=%v err=%v", res, err)
	}
	if retained, err := store.RetainReplaySessionLease(context.Background(), "sess-so38-rot", "tok-so38", projectID, time.Minute); err != nil || !retained {
		t.Fatalf("RetainReplaySessionLease: retained=%v err=%v", retained, err)
	}
	rotated, _, err := store.RotateSchedulerLeaseTerm(context.Background(), "controller-execution-slot-1", workerOwnerV1, gen1, workerOwnerV2, time.Minute, nil)
	if err != nil || !rotated {
		t.Fatalf("RotateSchedulerLeaseTerm: rotated=%v err=%v", rotated, err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/sessions/sess-so38-rot", nil)
	req.SetPathValue("id", "sess-so38-rot")
	target := primary.srv.resolveSessionOwnerTarget(context.Background(), req, routeClassSpec{Class: routeClassSessionOwner}, true)
	if target.Unavailable || target.Local || target.ControllerID != worker.srv.controllerID || target.Slot != 1 {
		t.Fatalf("expected live worker target across in-process term rotation, got %+v", target)
	}
}

var _ = recordbridge.BrowserRecordingActive
