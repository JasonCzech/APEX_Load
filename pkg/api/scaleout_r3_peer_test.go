package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestR3PeerTransportClearsProxyAndEnforcesTLSScheme(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "https://127.0.0.1:1")

	srv := &Server{
		scaleOutPeerScheme:        "http",
		scaleOutPeerTLSServerName: "controller.internal",
	}
	if got := srv.effectivePeerScheme(); got != "https" {
		t.Fatalf("effectivePeerScheme() = %q, want https when peer TLS settings are configured", got)
	}
	tr, err := srv.buildPeerHTTPTransport(time.Second)
	if err != nil {
		t.Fatalf("buildPeerHTTPTransport: %v", err)
	}
	if tr.Proxy != nil {
		t.Fatal("SO-16: expected peer transport Proxy to be nil")
	}
}

func TestR3ValidatePeerTargetAddrRejectsIMDSAndLoopbackInProd(t *testing.T) {
	srv := &Server{}
	for _, bad := range []string{
		"",
		"169.254.169.254:80",
		"[fe80::1]:8080",
		"0.0.0.0:8080",
		"255.255.255.255:8080",
		"224.0.0.1:8080",
		"10.0.0.1:8080/path",
		"user@10.0.0.1:8080",
		"10.0.0.1:70000",
	} {
		if validatePeerInternalAddr(bad) {
			t.Fatalf("validatePeerInternalAddr(%q) = true, want false", bad)
		}
	}
	if !srv.validatePeerTargetAddr("127.0.0.1:8080") {
		t.Fatal("validatePeerTargetAddr(127.0.0.1) = false in dev mode, want true")
	}
	t.Setenv("APEXLOAD_ENV", "production")
	if srv.validatePeerTargetAddr("127.0.0.1:8080") || srv.validatePeerTargetAddr("localhost:8080") {
		t.Fatal("validatePeerTargetAddr allowed loopback in production mode")
	}
	if !srv.validatePeerTargetAddr("10.0.1.12:8080") {
		t.Fatal("validatePeerTargetAddr(10.0.1.12:8080) = false, want true")
	}
}

func TestR3PeerKeyRevocationAnd401TranslationTo503(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.key")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x41}, 32), nil)

	pks := newPeerKeyRingStore(keyPath)
	ring, err := pks.currentRing()
	if err != nil || len(ring.Active) != 32 {
		t.Fatalf("initial ring = (%+v, %v)", ring, err)
	}
	// Truncating key file immediately revokes cached ring (SO-32).
	if err := os.WriteFile(keyPath, nil, 0o600); err != nil {
		t.Fatalf("truncate key file: %v", err)
	}
	if _, ok := pks.forceReload(); ok {
		t.Fatal("SO-32: forceReload() succeeded on emptied key file")
	}
	pks.mu.Lock()
	pks.lastCheck = time.Time{}
	pks.mu.Unlock()
	if _, err := pks.currentRing(); err == nil {
		t.Fatal("SO-32: currentRing() returned revoked keys after file was emptied")
	}

	// Simulate peer rejecting request with X-APEXLoad-Peer-Auth-Failed: 1 -> caller emits 503, not 401.
	keyRingPath := filepath.Join(dir, "peer2.key")
	writeWP24KeyRingFile(t, keyRingPath, bytes.Repeat([]byte{0x42}, 32), nil)
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r3-401.db"))
	primary := startWP24ControllerNode(t, store, "r3-primary", keyRingPath)
	acquireAndAwaitWP24Slot(t, primary, 0)

	var unauthPeerHits atomic.Int32
	unauthPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unauthPeerHits.Add(1)
		writePeerAuthFailure(w)
	}))
	t.Cleanup(unauthPeer.Close)

	now := time.Now().UTC()
	slot1 := 1
	if _, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), "controller-execution-slot-1", "r3-peer-1/0a/1", now, 30*time.Second); err != nil {
		t.Fatalf("acquire slot 1: %v", err)
	}
	if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:            "r3-peer-1",
		ProcessNonce:  "0a",
		InternalAddr:  strings.TrimPrefix(unauthPeer.URL, "http://"),
		ExecutionSlot: &slot1,
		State:         "accepting",
		StartedAt:     now,
		HeartbeatAt:   now,
	}, 30*time.Second); err != nil {
		t.Fatalf("upsert peer: %v", err)
	}
	// Seed running test on slot 1 so GET /api/v1/tests/{id} routes there.
	if err := store.SaveTest(&storage.TestRecord{
		ID:          "r3-test-1",
		ProjectID:   storage.DefaultProjectID,
		Name:        "R3 Test",
		Status:      "RUNNING",
		StartTime:   now,
		TotalVUsers: 1,
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	store.qmu.Lock()
	store.placements["r3-test-1"] = wp32PlacementOverlay{ExecutionSlot: 1, PlacementState: "in_window"}
	store.qmu.Unlock()

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tests/r3-test-1", nil)
	req.SetPathValue("id", "r3-test-1")
	primary.srv.withOwnerRouting("GET /api/v1/tests/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("SO-32 status = %d, want 503 (never leak peer 401); body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get(peerAuthFailedHeader) != "" {
		t.Fatalf("leaked internal header %s=%q", peerAuthFailedHeader, rr.Header().Get(peerAuthFailedHeader))
	}
	if unauthPeerHits.Load() == 0 {
		t.Fatal("SO-32: the request never reached the slot 1 peer, so its 401 was not exercised")
	}
}

func TestR3RejectsRogueHTTPResponderWithoutValidSignature(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "r3-rogue.db")
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x44}, 32), nil)

	primary := startWP24ControllerNode(t, store, "r3-rogue-primary", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)

	rogue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(rogue.Close)

	now := time.Now().UTC()
	slot1 := 1
	if _, _, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), "controller-execution-slot-1", "rogue-worker/0a/1", now, 30*time.Second); err != nil {
		t.Fatalf("acquire slot 1: %v", err)
	}
	if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:            "rogue-worker",
		ProcessNonce:  "0a",
		InternalAddr:  strings.TrimPrefix(rogue.URL, "http://"),
		ExecutionSlot: &slot1,
		State:         "accepting",
		StartedAt:     now,
		HeartbeatAt:   now,
	}, 30*time.Second); err != nil {
		t.Fatalf("upsert rogue: %v", err)
	}

	code, err := primary.srv.postInternalPeerCommand(context.Background(), 1, "ping", nil, nil, 4096)
	if !errors.Is(err, errPeerResponseInvalid) || code != http.StatusServiceUnavailable {
		t.Fatalf("SO-36: rogue unsigned response = (%d, %v), want (503, errPeerResponseInvalid)", code, err)
	}
}

func TestR3EnvelopeTargetBodySHAAndReplayProtection(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "r3-env.db")
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x55}, 32), nil)

	primary := startWP24ControllerNode(t, store, "r3-env-primary", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	worker1 := startWP24ControllerNode(t, store, "r3-env-w1", keyPath)
	acquireAndAwaitWP24Slot(t, worker1, 1)
	worker2 := startWP24ControllerNode(t, store, "r3-env-w2", keyPath)
	acquireAndAwaitWP24Slot(t, worker2, 2)

	// Sign forwarded POST meant for worker1, check:
	// 1. Replaying it against worker2 fails target_controller check.
	// 2. Tampering body fails bodySHA256 check on worker1.
	// 3. Replaying same signed request a second time against worker1 fails nonce replay check.
	payload := `{"replay_session_id":"s1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/t1/notes", strings.NewReader(payload))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(payload)), nil }
	req.Header.Set(peerTargetControllerHeader, worker1.srv.controllerID)
	if err := primary.srv.signPeerRequest(req, "10.0.0.5", "http", time.Now().UTC()); err != nil {
		t.Fatalf("signPeerRequest: %v", err)
	}

	// Clone signed headers for each attack attempt.
	cloneSigned := func(body string) *http.Request {
		r2 := httptest.NewRequest(http.MethodPost, "/api/v1/tests/t1/notes", strings.NewReader(body))
		r2.Header = req.Header.Clone()
		return r2
	}

	// Wrong target controller (replay worker1 envelope to worker2).
	rrWrongTarget := httptest.NewRecorder()
	worker2.srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rrWrongTarget, cloneSigned(payload))
	if rrWrongTarget.Code != http.StatusUnauthorized {
		t.Fatalf("SO-34 cross-target replay code = %d, want 401", rrWrongTarget.Code)
	}

	// Tampered body on worker1.
	rrTampered := httptest.NewRecorder()
	worker1.srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rrTampered, cloneSigned(`{"replay_session_id":"s2"}`))
	if rrTampered.Code != http.StatusUnauthorized {
		t.Fatalf("SO-34 body tamper code = %d, want 401", rrTampered.Code)
	}

	// First legitimate delivery to worker1 succeeds & signs response.
	rrOK := httptest.NewRecorder()
	worker1.srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rrOK, cloneSigned(payload))
	if rrOK.Code != http.StatusOK || rrOK.Header().Get(peerResponseSignatureHeader) == "" {
		t.Fatalf("legitimate delivery = (%d, respSig=%q), want (200, non-empty)", rrOK.Code, rrOK.Header().Get(peerResponseSignatureHeader))
	}

	// Exact replay of same nonce against worker1 fails.
	rrReplay := httptest.NewRecorder()
	worker1.srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rrReplay, cloneSigned(payload))
	if rrReplay.Code != http.StatusUnauthorized {
		t.Fatalf("SO-34 forwarded nonce replay code = %d, want 401", rrReplay.Code)
	}
}

func TestR3InternalCommandRoleAndTermFencing(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "r3-cmd-auth.db")
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x66}, 32), nil)

	primary := startWP24ControllerNode(t, store, "r3-cmd-primary", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	worker1 := startWP24ControllerNode(t, store, "r3-cmd-worker1", keyPath)
	acquireAndAwaitWP24Slot(t, worker1, 1)
	standby := startWP24ControllerNode(t, store, "r3-cmd-standby", keyPath)

	// Standby cannot send primary-only sync-scale-state or worker-only release-run-quota or stop-test.
	for _, cmd := range []string{"sync-scale-state", "release-run-quota", "stop-test"} {
		body, _ := json.Marshal(map[string]any{"test_id": "t1"})
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/"+cmd, bytes.NewReader(body))
		req.SetPathValue("command", cmd)
		req.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
		if err := standby.srv.signPeerRequest(req, "10.0.0.5", "http", time.Now().UTC()); err != nil {
			t.Fatalf("signPeerRequest(%s): %v", cmd, err)
		}
		rr := httptest.NewRecorder()
		primary.srv.peerVerifyMiddleware(http.HandlerFunc(primary.srv.handleInternalPeerCommand)).ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("standby sent %s: status=%d, want 403; body=%s", cmd, rr.Code, rr.Body.String())
		}
	}

	// Worker trying to invoke stop-test -> 403 (Primary-only command, High 3).
	stopBody, _ := json.Marshal(map[string]any{"test_id": "t1", "mode": "stop"})
	reqWorkerStop := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/stop-test", bytes.NewReader(stopBody))
	reqWorkerStop.SetPathValue("command", "stop-test")
	reqWorkerStop.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := worker1.srv.signPeerRequest(reqWorkerStop, "10.0.0.5", "http", time.Now().UTC()); err != nil {
		t.Fatalf("signPeerRequest(worker stop-test): %v", err)
	}
	rrWorkerStop := httptest.NewRecorder()
	primary.srv.peerVerifyMiddleware(http.HandlerFunc(primary.srv.handleInternalPeerCommand)).ServeHTTP(rrWorkerStop, reqWorkerStop)
	if rrWorkerStop.Code != http.StatusForbidden {
		t.Fatalf("worker sent stop-test: status=%d, want 403; body=%s", rrWorkerStop.Code, rrWorkerStop.Body.String())
	}

	// Sender lease fencing fails closed on store error, missing lease, generation == 0, or a
	// missing owner token under haExecution (SO-15: identity is proven by the signed owner token).
	if primary.srv.verifyPeerSenderHoldsLease(context.Background(), 0, verifiedPeerInfo{SourceController: primary.srv.controllerID, SenderOwner: "x/y/1"}) {
		t.Fatal("expected verifyPeerSenderHoldsLease to fail closed on senderGeneration == 0")
	}
	if primary.srv.verifyPeerSenderHoldsLease(context.Background(), 3, verifiedPeerInfo{SourceController: "missing-ctrl", SenderGeneration: 1, SenderOwner: "missing-ctrl/n/1"}) {
		t.Fatal("expected verifyPeerSenderHoldsLease to fail closed on missing lease")
	}
	errLeaseSrv := &Server{haExecution: true, store: nil}
	if errLeaseSrv.verifyPeerSenderHoldsLease(context.Background(), 0, verifiedPeerInfo{SourceController: "c", SenderGeneration: 1, SenderOwner: "c/n/1"}) {
		t.Fatal("expected verifyPeerSenderHoldsLease to fail closed on nil store under haExecution")
	}

	// Worker trying to invoke release-run-quota claiming WorkerSlot=2 while holding slot 1 -> 403.
	releaseBody, _ := json.Marshal(releaseRunQuotaRequest{
		TestID:               "t1",
		TargetReservedVUsers: 1,
		FloorVUsers:          1,
		WorkerSlot:           2,
		ExecutionGeneration:  999,
	})
	reqForgedSlot := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/release-run-quota", bytes.NewReader(releaseBody))
	reqForgedSlot.SetPathValue("command", "release-run-quota")
	reqForgedSlot.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := worker1.srv.signPeerRequest(reqForgedSlot, "10.0.0.5", "http", time.Now().UTC()); err != nil {
		t.Fatalf("signPeerRequest(forged): %v", err)
	}
	rrForged := httptest.NewRecorder()
	primary.srv.peerVerifyMiddleware(http.HandlerFunc(primary.srv.handleInternalPeerCommand)).ServeHTTP(rrForged, reqForgedSlot)
	if rrForged.Code != http.StatusForbidden {
		t.Fatalf("worker claimed wrong slot/gen: status=%d, want 403; body=%s", rrForged.Code, rrForged.Body.String())
	}
}

func TestR3RejectsChunkedNonEntityAndOversizedBodies(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "r3-body.db")
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
		HAExecutionLeadership: true,
	})
	t.Cleanup(func() {
		if srv.leadership != nil {
			srv.leadership.relinquish()
		}
	})

	// Chunked GET (ContentLength == -1) with body is rejected with 400.
	rrGet := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/t1", strings.NewReader("smuggled"))
	getReq.ContentLength = -1
	srv.withOwnerRouting("GET /api/v1/tests/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rrGet, getReq)
	if rrGet.Code != http.StatusBadRequest {
		t.Fatalf("SO-33 chunked GET status = %d, want 400", rrGet.Code)
	}

	// readAndRewindJSONBody caps chunked body to route max bytes even when ContentLength == -1.
	rrBig := httptest.NewRecorder()
	bigPayload := `{"replay_session_id":"` + strings.Repeat("x", int(defaultMaxRequestBodyBytes)+128) + `"}`
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/browser-to-http/preview", strings.NewReader(bigPayload))
	postReq.ContentLength = -1
	if _, ok := readAndRewindJSONBody(rrBig, postReq); ok || rrBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("SO-33 oversized chunked peek: ok=%v code=%d, want (false, 413)", ok, rrBig.Code)
	}
}

func TestR3RedisFanoutWatchdogMarksWedgedSubscriptionUnhealthy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				subscribed := false
				readRESPArray := func() ([]string, error) {
					line, err := r.ReadString('\n')
					if err != nil {
						return nil, err
					}
					line = strings.TrimRight(line, "\r\n")
					if !strings.HasPrefix(line, "*") {
						return strings.Fields(line), nil
					}
					n, err := strconv.Atoi(strings.TrimPrefix(line, "*"))
					if err != nil || n < 0 {
						return nil, io.EOF
					}
					args := make([]string, 0, n)
					for i := 0; i < n; i++ {
						hdr, err := r.ReadString('\n')
						if err != nil {
							return nil, err
						}
						hdr = strings.TrimRight(hdr, "\r\n")
						sz, err := strconv.Atoi(strings.TrimPrefix(hdr, "$"))
						if err != nil || sz < 0 {
							return nil, io.EOF
						}
						buf := make([]byte, sz+2)
						if _, err := io.ReadFull(r, buf); err != nil {
							return nil, err
						}
						args = append(args, string(buf[:sz]))
					}
					return args, nil
				}
				for {
					args, rErr := readRESPArray()
					if rErr != nil || len(args) == 0 {
						return
					}
					cmd := strings.ToUpper(args[0])
					switch cmd {
					case "HELLO":
						// Force RESP2 fallback on -ERR.
						_, _ = io.WriteString(c, "-ERR unknown command\r\n")
					case "CLIENT":
						_, _ = io.WriteString(c, "+OK\r\n")
					case "SUBSCRIBE":
						ch := "apexload:fanout"
						if len(args) > 1 {
							ch = args[1]
						}
						subscribed = true
						_, _ = io.WriteString(c, "*3\r\n$9\r\nsubscribe\r\n$"+strconv.Itoa(len(ch))+"\r\n"+ch+"\r\n:1\r\n")
					case "PING":
						if !subscribed {
							_, _ = io.WriteString(c, "+PONG\r\n")
						}
						// Ignore PING once subscribed so the watchdog triggers.
					default:
						_, _ = io.WriteString(c, "+OK\r\n")
					}
				}
			}(conn)
		}
	}()

	cache, err := newRedisCacheBackend(cacheRuntimeConfig{
		Backend:       cacheBackendRedis,
		RedisURL:      "redis://" + ln.Addr().String() + "/0",
		KeyPrefix:     "apexload",
		FanoutChannel: "fanout",
		DialTimeout:   time.Second,
		ReadTimeout:   500 * time.Millisecond,
		WriteTimeout:  500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("newRedisCacheBackend: %v", err)
	}
	defer cache.Close()

	sub, err := cache.Subscribe(context.Background(), "fanout")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	select {
	case _, ok := <-sub.Messages():
		if ok {
			t.Fatal("unexpected message on wedged ping connection")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("SO-17: wedged redis fanout subscription did not close within receive+ping timeout")
	}
}

func TestR3Section45ForwardingLows(t *testing.T) {
	// 1. sla-status must be owner-routed, not in routeClassificationAnySet.
	if routeClassificationAnySet["GET /api/v1/tests/{id}/sla-status"] {
		t.Fatal("GET /api/v1/tests/{id}/sla-status must not remain in routeClassificationAnySet")
	}
	if spec, ok := routeClassificationTable["GET /api/v1/tests/{id}/sla-status"]; !ok || spec.Class != routeClassTestOwner {
		t.Fatalf("sla-status route class = %+v, want routeClassTestOwner", spec)
	}

	// 2. collectorMetricStore.getWithCache prefers newer local snapshot after failed cache write.
	cStore := newCollectorMetricStore()
	older := collectorMetricSnapshot{CollectorID: "c1", ReceivedAt: time.Now().UTC().Add(-time.Minute)}
	newer := collectorMetricSnapshot{CollectorID: "c1", ReceivedAt: time.Now().UTC()}
	shared := newMemoryCacheBackend(cacheRuntimeConfig{KeyPrefix: "r3-collector"})
	oldBytes, _ := json.Marshal(older)
	_ = shared.SetCollectorSnapshot(context.Background(), "c1", oldBytes, time.Minute)
	cStore.put(newer)
	got, ok := cStore.getWithCache(context.Background(), shared, "c1")
	if !ok || !got.ReceivedAt.Equal(newer.ReceivedAt) {
		t.Fatalf("getWithCache returned %+v (ok=%v), want newer %+v", got, ok, newer)
	}

	// 3. Redis AI agent slot script honors Redis server TIME instead of controller wall clock.
	mr := miniredis.RunT(t)
	mr.SetTime(time.Now().UTC().Add(10 * time.Minute))
	redisCache, err := newCacheBackend(cacheRuntimeConfig{
		Backend:      cacheBackendRedis,
		RedisURL:     "redis://" + mr.Addr() + "/0",
		KeyPrefix:    "r3-clock",
		Timeout:      time.Second,
		DialTimeout:  time.Second,
		ReadTimeout:  time.Second,
		WriteTimeout: time.Second,
	})
	if err != nil {
		t.Fatalf("new redis cache: %v", err)
	}
	defer redisCache.Close()
	tok1, st1, _, err := redisCache.AcquireAIAgentSlot(context.Background(), "clock-user", 4, 1, 1, time.Minute, time.Minute)
	if err != nil || st1 != 0 || tok1 == "" {
		t.Fatalf("AcquireAIAgentSlot(1): tok=%q st=%d err=%v", tok1, st1, err)
	}
	if err := redisCache.ReleaseAIAgentSlot(context.Background(), "clock-user", tok1); err != nil {
		t.Fatalf("ReleaseAIAgentSlot: %v", err)
	}
	// Advance Redis TIME past rateWindow without advancing host clock -> rate window clears.
	mr.SetTime(time.Now().UTC().Add(12 * time.Minute))
	tok2, st2, _, err := redisCache.AcquireAIAgentSlot(context.Background(), "clock-user", 4, 1, 1, time.Minute, time.Minute)
	if err != nil || st2 != 0 || tok2 == "" {
		t.Fatalf("AcquireAIAgentSlot(2 after server TIME advance): tok=%q st=%d err=%v", tok2, st2, err)
	}
	_ = redisCache.ReleaseAIAgentSlot(context.Background(), "clock-user", tok2)

	// 4. Installation-scoped default Redis key prefix avoids shared cache collisions.
	t.Setenv("APEXLOAD_REDIS_KEY_PREFIX", "")
	t.Setenv("APEXLOAD_INSTALLATION_ID", "")
	t.Setenv("APEXLOAD_NAMESPACE", "")
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("KUBERNETES_NAMESPACE", "")
	t.Setenv("APEXLOAD_POSTGRES_URL", "")
	t.Setenv("APEXLOAD_POSTGRES_DSN", "")
	t.Setenv("APEXLOAD_DATABASE_URL", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("APEXLOAD_DB_PATH", "")
	t.Setenv("APEXLOAD_STORAGE_PATH", "")
	if gotPrefix := defaultCacheKeyPrefixFromEnv(); gotPrefix != defaultRedisKeyPrefix {
		t.Fatalf("bare defaultCacheKeyPrefixFromEnv = %q, want %q", gotPrefix, defaultRedisKeyPrefix)
	}
	t.Setenv("APEXLOAD_NAMESPACE", "team-alpha")
	cfgAlpha := cacheRuntimeConfigFromEnv()
	t.Setenv("APEXLOAD_NAMESPACE", "team-beta")
	cfgBeta := cacheRuntimeConfigFromEnv()
	if cfgAlpha.KeyPrefix == cfgBeta.KeyPrefix || !strings.HasPrefix(cfgAlpha.KeyPrefix, "apexload:") {
		t.Fatalf("expected distinct installation-scoped prefixes, got %q vs %q", cfgAlpha.KeyPrefix, cfgBeta.KeyPrefix)
	}
	t.Setenv("APEXLOAD_NAMESPACE", "")
	t.Setenv("APEXLOAD_POSTGRES_URL", "postgres://user:pass@db-a:5432/apexload?sslmode=disable")
	cfgDbA := cacheRuntimeConfigFromEnv()
	t.Setenv("APEXLOAD_POSTGRES_URL", "postgres://user:pass@db-b:5432/apexload?sslmode=disable")
	cfgDbB := cacheRuntimeConfigFromEnv()
	if cfgDbA.KeyPrefix == cfgDbB.KeyPrefix || cfgDbA.KeyPrefix == defaultRedisKeyPrefix {
		t.Fatalf("expected distinct DB-scoped prefixes, got %q vs %q", cfgDbA.KeyPrefix, cfgDbB.KeyPrefix)
	}

	// 5. Invalid non-empty active peer key revokes cached ring (SO-32 Med 3).
	revPath := filepath.Join(t.TempDir(), "revoked.key")
	writeWP24KeyRingFile(t, revPath, bytes.Repeat([]byte{0x47}, 32), nil)
	revStore := newPeerKeyRingStore(revPath)
	if _, err := revStore.currentRing(); err != nil {
		t.Fatalf("initial revStore ring: %v", err)
	}
	if err := os.WriteFile(revPath, []byte(`{"active":"not-valid-base64"}`), 0o600); err != nil {
		t.Fatalf("write invalid active key: %v", err)
	}
	if _, ok := revStore.forceReload(); ok {
		t.Fatal("forceReload succeeded on invalid active key")
	}
	if _, err := revStore.currentRing(); err == nil {
		t.Fatal("expected cached ring to be revoked after invalid active key write")
	}

	// 6. Oversized streaming GetBody skips body SHA cleanly without failing peer signing (Med 4).
	bigStream := strings.Repeat("a", int(defaultMaxRequestBodyBytes)+32)
	bigStreamReq := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/har", strings.NewReader(bigStream))
	bigStreamReq.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(bigStream)), nil
	}
	if digest, dErr := computePeerForwardBodySHA256ForSigning(bigStreamReq); dErr != nil || digest != "" {
		t.Fatalf("oversized forward GetBody = (%q, %v), want (\"\", nil)", digest, dErr)
	}

	// 7. Peer nonce cache (SO-34): when full of unexpired nonces it refuses new requests
	// instead of evicting a nonce that could still be replayed, and entries expire with
	// their signed timestamp so steady-state traffic stays bounded. (Rewritten: this
	// previously asserted FIFO eviction of live nonces, the defect.)
	nonceSrv := &Server{}
	baseNow := time.Now().UTC()
	if !nonceSrv.checkAndRecordPeerNonce("oldest-keep", baseNow, baseNow) {
		t.Fatal("failed initial nonce")
	}
	for i := 1; i < maxPeerNonceCacheSize; i++ {
		if !nonceSrv.checkAndRecordPeerNonce("fill-"+strconv.Itoa(i), baseNow, baseNow) {
			t.Fatalf("fill nonce %d refused below capacity", i)
		}
	}
	if got := nonceSrv.recordPeerNonce("overflow", baseNow, baseNow.Add(time.Millisecond)); got != peerNonceCacheFull {
		t.Fatalf("SO-34: full nonce cache answered %v for a new nonce, want peerNonceCacheFull (retryable, not an auth failure)", got)
	}
	// Review L7: a full cache is swept at most once per sweep interval, not
	// on every refused request.
	for i := 0; i < 50; i++ {
		_ = nonceSrv.recordPeerNonce("overflow-"+strconv.Itoa(i), baseNow, baseNow.Add(time.Duration(10+i)*time.Millisecond))
	}
	nonceSrv.peerNonceMu.Lock()
	lastSweep := nonceSrv.peerNonceLastSweep
	nonceSrv.peerNonceMu.Unlock()
	if !lastSweep.Equal(baseNow) {
		t.Fatalf("full nonce cache re-swept within the sweep interval (last sweep %v, want %v)", lastSweep, baseNow)
	}
	if nonceSrv.checkAndRecordPeerNonce("oldest-keep", baseNow, baseNow.Add(2*time.Millisecond)) {
		t.Fatal("SO-34: oldest unexpired nonce was evicted and became replayable")
	}
	afterWindow := baseNow.Add(peerClockSkewTolerance + 2*time.Second)
	if !nonceSrv.checkAndRecordPeerNonce("after-window", afterWindow, afterWindow) {
		t.Fatal("nonce cache did not free expired entries once their timestamps aged out")
	}
	steadySrv := &Server{}
	for i := 0; i < 3*maxPeerNonceCacheSize/2; i++ {
		ts := baseNow.Add(time.Duration(i) * time.Millisecond)
		if !steadySrv.checkAndRecordPeerNonce("steady-"+strconv.Itoa(i), ts, ts) {
			t.Fatalf("steady nonce %d failed unexpectedly", i)
		}
	}
	steadySrv.peerNonceMu.Lock()
	steadyLen := len(steadySrv.peerSeenNonces)
	steadySrv.peerNonceMu.Unlock()
	if steadyLen > maxPeerNonceCacheSize {
		t.Fatalf("SO-34: steady-state nonce cache grew past its bound: %d > %d", steadyLen, maxPeerNonceCacheSize)
	}

	// 8. resolveSlotOwner rejects loopback addresses in production mode before caching (Low 2).
	t.Setenv("APEXLOAD_ENV", "production")
	prodStore := newMultiSlotMemoryLeaseStore(t, "r3-prod-addr.db")
	prodNow := time.Now().UTC()
	slot1 := 1
	_, _, _ = prodStore.TryAcquireSchedulerLeaseTermContext(context.Background(), "controller-execution-slot-1", "prod-w1/0a/1", prodNow, 30*time.Second)
	_, _ = prodStore.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:            "prod-w1",
		ProcessNonce:  "0a",
		InternalAddr:  "127.0.0.1:8080",
		ExecutionSlot: &slot1,
		State:         "accepting",
		StartedAt:     prodNow,
		HeartbeatAt:   prodNow,
	}, 30*time.Second)
	prodSrv := &Server{store: prodStore, scaleOutEnabled: true, haExecution: true, controllerID: "prod-primary"}
	if target, ok := prodSrv.resolveSlotOwner(context.Background(), 1, false); ok || target.PeerAddr != "" {
		t.Fatalf("resolveSlotOwner cached loopback in productionMode: (%+v, %v)", target, ok)
	}
}

func withSignedTestPeerResponse(keyRing *peerKeyRingStore, responderID string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := strings.TrimSpace(r.Header.Get(peerNonceHeader))
		outW := w
		if keyRing != nil && responderID != "" && nonce != "" {
			outW = &peerSignedResponseWriter{
				w:     w,
				srv:   &Server{controllerID: responderID, peerKeyRing: keyRing},
				nonce: nonce,
			}
		}
		next.ServeHTTP(outW, r)
	})
}
