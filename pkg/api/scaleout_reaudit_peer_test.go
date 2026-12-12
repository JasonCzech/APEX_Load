package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// startReauditPeerPair starts two controllers with SEPARATE key files and real
// HTTP listeners: a primary holding slot 0 and a standby holding no slot.
func startReauditPeerPair(t *testing.T, primaryActive, primaryPrevious, standbyActive, standbyPrevious []byte) (store *multiSlotMemoryLeaseStore, primary, standby *wp24TestNode, primaryKeyPath, standbyKeyPath string) {
	t.Helper()
	dir := t.TempDir()
	primaryKeyPath = filepath.Join(dir, "primary-peer.json")
	standbyKeyPath = filepath.Join(dir, "standby-peer.json")
	writeWP24KeyRingFile(t, primaryKeyPath, primaryActive, primaryPrevious)
	writeWP24KeyRingFile(t, standbyKeyPath, standbyActive, standbyPrevious)
	store = newMultiSlotMemoryLeaseStore(t, "reaudit-peer.db")
	primary = startWP24ControllerNode(t, store, "reaudit-primary", primaryKeyPath)
	standby = startWP24ControllerNode(t, store, "reaudit-standby", standbyKeyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	standby.srv.leadership.setContendGate(func() bool { return false })
	if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register primary: %v", err)
	}
	if err := standby.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register standby: %v", err)
	}
	return store, primary, standby, primaryKeyPath, standbyKeyPath
}

func reauditAddr(node *wp24TestNode) string {
	return strings.TrimPrefix(node.http.URL, "http://")
}

// SO-59: during a staggered rotation the responder must sign with the key that
// verified the request, so the sender (still on the old ring) accepts the
// answer for a call that already ran instead of reporting a retryable 503.
func TestReauditSO59PeerResponseSignedWithVerifyingKeyMidRotation(t *testing.T) {
	oldKey := bytes.Repeat([]byte{0x61}, 32)
	newKey := bytes.Repeat([]byte{0x62}, 32)

	t.Run("receiver rotated first", func(t *testing.T) {
		// Sender (standby) {active: old}; receiver (primary) {active: new, previous: old}.
		_, primary, standby, _, _ := startReauditPeerPair(t, newKey, oldKey, oldKey, nil)
		var resp map[string]any
		code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, reauditAddr(primary), "mirror-wake", map[string]any{}, &resp, 4096)
		if err != nil || code != http.StatusOK {
			t.Fatalf("SO-59: POST mirror-wake old-ring sender -> rotated receiver = (%d, %v), want (200, nil)", code, err)
		}
		if resp["controller_id"] != primary.srv.controllerID {
			t.Fatalf("unexpected response body %+v", resp)
		}
	})

	t.Run("sender rotated first", func(t *testing.T) {
		// Sender (primary) {active: new, previous: old}; receiver (standby) staged the new key
		// as previous {active: old, previous: new}.
		_, primary, standby, _, _ := startReauditPeerPair(t, newKey, oldKey, oldKey, newKey)
		var resp map[string]any
		code, _, err := primary.srv.postInternalPeerCommandToControllerAddr(context.Background(), standby.srv.controllerID, reauditAddr(standby), "mirror-wake", map[string]any{}, &resp, 4096)
		if err != nil || code != http.StatusOK {
			t.Fatalf("SO-59: POST mirror-wake rotated sender -> staged receiver = (%d, %v), want (200, nil)", code, err)
		}
	})

	t.Run("forwarded user request", func(t *testing.T) {
		// The owner-routing proxy path verifies responses the same way.
		_, primary, standby, _, _ := startReauditPeerPair(t, newKey, oldKey, oldKey, nil)
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/mirror-wake", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mismatch, maxExceeded, transportErr := standby.srv.forwardRequestToPeer(rec, req, slotOwnerTarget{ControllerID: primary.srv.controllerID, PeerAddr: reauditAddr(primary), Slot: 0})
		if mismatch || maxExceeded || transportErr != nil || rec.Code != http.StatusOK {
			t.Fatalf("SO-59: forwarded POST = (code %d, mismatch %v, maxExceeded %v, err %v), want 200", rec.Code, mismatch, maxExceeded, transportErr)
		}
		if rec.Header().Get(peerResponseSignatureHeader) != "" || rec.Header().Get(peerResponseKeyIDHeader) != "" {
			t.Fatal("peer response signature headers leaked to the client")
		}
	})
}

// Peer Low: a handler that writes nothing still produces a signed 200, so the
// sender does not report a 503 for a handler that ran.
func TestReauditPeerImplicitOKResponseIsSigned(t *testing.T) {
	key := bytes.Repeat([]byte{0x63}, 32)
	_, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)
	ran := make(chan struct{}, 1)
	silent := httptest.NewServer(primary.srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran <- struct{}{}
	})))
	t.Cleanup(silent.Close)
	code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, strings.TrimPrefix(silent.URL, "http://"), "mirror-wake", map[string]any{}, nil, 4096)
	select {
	case <-ran:
	default:
		t.Fatal("handler did not run")
	}
	if err != nil || code != http.StatusOK {
		t.Fatalf("implicit 200 = (%d, %v), want signed (200, nil)", code, err)
	}
}

type failIfReadBody struct {
	t    *testing.T
	read bool
}

func (b *failIfReadBody) Read(p []byte) (int, error) {
	b.read = true
	b.t.Error("SO-66: request body was read before the peer signature was verified")
	return 0, io.EOF
}

func (b *failIfReadBody) Close() error { return nil }

func forgedPeerHeaders(req *http.Request, target string) {
	req.Header.Set(peerHopHeader, "1")
	req.Header.Set(peerTimestampHeader, strconv.FormatInt(time.Now().UTC().Unix(), 10))
	req.Header.Set(peerKeyIDHeader, peerKeyIDActive)
	req.Header.Set(peerSourceControllerHeader, "attacker")
	req.Header.Set(peerTargetControllerHeader, target)
	req.Header.Set(peerSenderRoleHeader, "worker")
	req.Header.Set(peerOrigRemoteAddrHeader, "10.0.0.9")
	req.Header.Set(peerOrigProtoHeader, "http")
	req.Header.Set(peerNonceHeader, "n-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	req.Header.Set(peerBodySHA256Header, strings.Repeat("0", 64))
	req.Header.Set(peerSignatureHeader, strings.Repeat("ab", 32))
}

// SO-66: a bad signature is refused before a single body byte is read.
func TestReauditSO66BadSignatureRejectedWithoutReadingBody(t *testing.T) {
	key := bytes.Repeat([]byte{0x64}, 32)
	_, primary, _, _, _ := startReauditPeerPair(t, key, nil, key, nil)
	for _, path := range []string{"/internal/v1/commands/attach-import-draft-attestation", "/api/v1/tests/t1/notes"} {
		body := &failIfReadBody{t: t}
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Body = body
		req.ContentLength = 8 << 20
		forgedPeerHeaders(req, primary.srv.controllerID)
		rec := httptest.NewRecorder()
		primary.srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("handler ran for a forged envelope")
		})).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s forged envelope = %d, want 401", path, rec.Code)
		}
		if body.read {
			t.Fatalf("%s: body read before signature check", path)
		}
	}
}

// SO-34 residue: an envelope that names no target controller is refused, and a
// sender cannot even produce one.
func TestReauditPeerEnvelopeRequiresTargetController(t *testing.T) {
	key := bytes.Repeat([]byte{0x65}, 32)
	_, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)

	req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/ping", strings.NewReader(`{}`))
	if err := standby.srv.signPeerRequest(req, "10.0.0.5", "http", time.Now().UTC()); err == nil {
		t.Fatal("signPeerRequest without a target controller succeeded")
	}

	// Hand-built, correctly signed envelope without a target.
	req2 := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/ping", strings.NewReader(`{}`))
	signReauditEnvelope(t, req2, key, reauditEnvelope{source: standby.srv.controllerID, role: "standby"})
	rec := httptest.NewRecorder()
	primary.srv.peerVerifyMiddleware(http.HandlerFunc(primary.srv.handleInternalPeerCommand)).ServeHTTP(rec, req2)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("targetless envelope = %d, want 401", rec.Code)
	}
}

type reauditEnvelope struct {
	source, target, role, slot, generation, owner string
}

// signReauditEnvelope signs req exactly as a sender would, but with explicit
// sender fields, to model a controller asserting an identity it does not hold.
func signReauditEnvelope(t *testing.T, req *http.Request, key []byte, env reauditEnvelope) {
	t.Helper()
	raw := []byte{}
	if req.Body != nil {
		raw, _ = io.ReadAll(req.Body)
	}
	req.Body = io.NopCloser(bytes.NewReader(raw))
	req.ContentLength = int64(len(raw))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
	bodySHA, err := computePeerBodySHA256AndRewind(req)
	if err != nil {
		t.Fatal(err)
	}
	ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	nonce := generatePeerNonce()
	digest := peerForwardedHeadersDigestForHeaders(req.Header, peerForwardedSignedHeaders)
	msg := peerCanonicalMessage(req.Method, urlPathAndQuery(req.URL), peerRequestHost(req), "1", ts, peerKeyIDActive, env.source, env.target, env.role, env.slot, env.generation, env.owner, "10.0.0.5", "http", nonce, bodySHA, digest)
	set := func(k, v string) {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	set(peerHopHeader, "1")
	set(peerTimestampHeader, ts)
	set(peerKeyIDHeader, peerKeyIDActive)
	set(peerSourceControllerHeader, env.source)
	set(peerTargetControllerHeader, env.target)
	set(peerSenderRoleHeader, env.role)
	set(peerSenderSlotHeader, env.slot)
	set(peerSenderGenerationHeader, env.generation)
	set(peerSenderOwnerHeader, env.owner)
	set(peerOrigRemoteAddrHeader, "10.0.0.5")
	set(peerOrigProtoHeader, "http")
	set(peerNonceHeader, nonce)
	set(peerBodySHA256Header, bodySHA)
	set(peerSignatureHeader, signPeerCanonicalMessage(key, msg))
}

func serveReauditCommand(srv *Server, command string, req *http.Request) *httptest.ResponseRecorder {
	req.SetPathValue("command", command)
	rec := httptest.NewRecorder()
	srv.peerVerifyMiddleware(http.HandlerFunc(srv.handleInternalPeerCommand)).ServeHTTP(rec, req)
	return rec
}

// SO-15: the sender's identity is proven by the signed owner token and the
// exact generation of the lease row for the slot it claims.
func TestReauditSO15SenderLeaseTermMustMatchExactly(t *testing.T) {
	key := bytes.Repeat([]byte{0x66}, 32)
	store, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)
	leaseName, err := storage.ExecutionLeaseNameForSlot(0)
	if err != nil {
		t.Fatal(err)
	}
	state, found, err := store.SchedulerLeaseStateContext(context.Background(), leaseName)
	if err != nil || !found {
		t.Fatalf("slot 0 lease row: found=%v err=%v", found, err)
	}
	gen := strconv.FormatUint(state.Generation, 10)
	holder := executionLeaseHolderIdentity(state.OwnerID)
	if holder == "" {
		t.Fatalf("slot 0 lease owner %q names no controller", state.OwnerID)
	}

	cases := []struct {
		name string
		env  reauditEnvelope
		want int
	}{
		{"exact term", reauditEnvelope{source: holder, role: "primary", slot: "0", generation: gen, owner: state.OwnerID}, http.StatusOK},
		{"generation ahead of the row", reauditEnvelope{source: holder, role: "primary", slot: "0", generation: strconv.FormatUint(state.Generation+1, 10), owner: state.OwnerID}, http.StatusForbidden},
		{"stale owner token", reauditEnvelope{source: holder, role: "primary", slot: "0", generation: gen, owner: holder + "/stale-process/1"}, http.StatusForbidden},
		{"no owner token", reauditEnvelope{source: holder, role: "primary", slot: "0", generation: gen}, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// grant-wake is primary-only; the standby is the receiver and the envelope claims
			// to come from the slot-0 holder.
			tc.env.target = standby.srv.controllerID
			req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/grant-wake", strings.NewReader(`{}`))
			signReauditEnvelope(t, req, key, tc.env)
			rec := serveReauditCommand(standby.srv, "grant-wake", req)
			if tc.want == http.StatusForbidden && rec.Code != http.StatusForbidden {
				t.Fatalf("%s: status = %d, want 403; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if tc.want == http.StatusOK && rec.Code == http.StatusForbidden {
				t.Fatalf("%s: legitimate primary term refused: %s", tc.name, rec.Body.String())
			}
		})
	}
	_ = primary
}

// SO-15: promotion-wake can fail PENDING tests, so only a slot holder may name a
// test or slot; a standby may send only the bare deployment-lease wake.
func TestReauditSO15PromotionWakeFencedToSlotHolders(t *testing.T) {
	key := bytes.Repeat([]byte{0x67}, 32)
	store, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)

	named := promotionWakeRequest{TestID: "t-pending", Reason: "test_terminal", TerminalError: "forged refusal"}
	code, err := standby.srv.postInternalPeerCommand(context.Background(), 0, "promotion-wake", named, nil, internalCommandMaxBodyBytes)
	if code != http.StatusForbidden {
		t.Fatalf("standby promotion-wake naming a test = (%d, %v), want 403", code, err)
	}
	foreignSlot := promotionWakeRequest{ExecutionSlot: 2, Reason: "worker_slot_admitted"}
	if code, err := standby.srv.postInternalPeerCommand(context.Background(), 0, "promotion-wake", foreignSlot, nil, internalCommandMaxBodyBytes); code != http.StatusForbidden {
		t.Fatalf("standby promotion-wake naming a slot = (%d, %v), want 403", code, err)
	}
	bare := promotionWakeRequest{Reason: "deployment_lease_released"}
	if code, err := standby.srv.postInternalPeerCommand(context.Background(), 0, "promotion-wake", bare, nil, internalCommandMaxBodyBytes); err != nil || code != http.StatusOK {
		t.Fatalf("standby bare deployment-lease wake = (%d, %v), want 200", code, err)
	}

	// Denials and accepted mutating commands are in the audit trail, naming the command,
	// the sending controller and the receiver.
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: peerCommandAuditAction, Limit: 20})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	var denied, accepted bool
	for _, ev := range events {
		if ev.ResourceID != "promotion-wake" || ev.Details["source_controller"] != standby.srv.controllerID || ev.Details["target_controller"] != primary.srv.controllerID {
			continue
		}
		switch ev.Details["outcome"] {
		case "denied":
			denied = true
		case "success":
			accepted = true
		}
	}
	if !denied || !accepted {
		t.Fatalf("SO-15: audit trail missing peer command events (denied=%v accepted=%v): %d events", denied, accepted, len(events))
	}
}

// SO-15: commands any controller may send are fenced to live registered
// controllers, and report-scaleout-demand only accepts the demand it is sent for.
func TestReauditSO15RegisteredControllerFence(t *testing.T) {
	key := bytes.Repeat([]byte{0x68}, 32)
	_, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)

	body := func(v any) io.Reader {
		raw, _ := json.Marshal(v)
		return bytes.NewReader(raw)
	}
	// Unregistered sender (correct key, standby role) is refused.
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/report-scaleout-demand", body(map[string]string{"reason": "session_refusal"}))
	signReauditEnvelope(t, req, key, reauditEnvelope{source: "ghost-controller", target: primary.srv.controllerID, role: "standby"})
	if rec := serveReauditCommand(primary.srv, "report-scaleout-demand", req); rec.Code != http.StatusForbidden {
		t.Fatalf("unregistered sender report-scaleout-demand = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	// Registered standby with the real reason is accepted; an injected reason is refused.
	if code, err := standby.srv.postInternalPeerCommand(context.Background(), 0, "report-scaleout-demand", map[string]string{"reason": "session_refusal"}, nil, 4096); err != nil || code != http.StatusOK {
		t.Fatalf("registered standby report-scaleout-demand = (%d, %v), want 200", code, err)
	}
	if code, _ := standby.srv.postInternalPeerCommand(context.Background(), 0, "report-scaleout-demand", map[string]string{"reason": "placement"}, nil, 4096); code != http.StatusBadRequest {
		t.Fatalf("injected scale-out demand reason = %d, want 400", code)
	}
	// A clock observation for a test this controller is not running is refused.
	if code, _ := standby.srv.postInternalPeerCommand(context.Background(), 0, "record-clock-observation", clockObservationPeerCommandRequest{TestID: "not-running"}, nil, 4096); code != http.StatusConflict {
		t.Fatalf("clock observation for a test outside this window = %d, want 409", code)
	}
}

// Invariant 9: with scale-out off, peer headers are stripped and ignored on
// API routes, and internal commands still fail closed.
func TestReauditPeerHeadersIgnoredWithScaleOutOff(t *testing.T) {
	srv := &Server{controllerID: "solo"}
	var sawPeerHeader bool
	h := srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for name := range r.Header {
			if strings.HasPrefix(strings.ToLower(name), peerHeaderPrefix) {
				sawPeerHeader = true
			}
		}
		if _, ok := verifiedPeerFromContext(r.Context()); ok {
			t.Error("scale-out off: request treated as a verified peer")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tests", nil)
	forgedPeerHeaders(req, "solo")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || sawPeerHeader {
		t.Fatalf("scale-out off API route = (%d, sawPeerHeader=%v), want (204, false)", rec.Code, sawPeerHeader)
	}
	if rec.Header().Get(peerResponseSignatureHeader) != "" {
		t.Fatal("scale-out off response was peer-signed")
	}
	cmdReq := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/ping", strings.NewReader(`{}`))
	forgedPeerHeaders(cmdReq, "solo")
	cmdRec := httptest.NewRecorder()
	h.ServeHTTP(cmdRec, cmdReq)
	if cmdRec.Code != http.StatusUnauthorized {
		t.Fatalf("scale-out off internal command = %d, want 401", cmdRec.Code)
	}
}

// SO-67: with a dedicated peer listener, the public listener refuses every
// /internal/ spelling and ignores peer envelopes, while the peer listener
// serves the hop and the controller advertises it as its internal address.
func TestReauditSO67DedicatedPeerListener(t *testing.T) {
	key := bytes.Repeat([]byte{0x69}, 32)
	_, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)
	primary.srv.peerListenAddr = "127.0.0.1:0"
	peerHS := httptest.NewUnstartedServer(primary.srv.httpServer.Handler)
	peerHS.Config.ConnContext = markPeerListenerConn
	peerHS.Start()
	t.Cleanup(peerHS.Close)
	primary.srv.boundAddrMu.Lock()
	primary.srv.peerBoundAddr = strings.TrimPrefix(peerHS.URL, "http://")
	primary.srv.boundAddrMu.Unlock()
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
	if got := primary.srv.controllerInternalAddress(); got != strings.TrimPrefix(peerHS.URL, "http://") {
		t.Fatalf("advertised internal address = %q, want the peer listener %q", got, peerHS.URL)
	}

	// Public listener: every /internal/ spelling is 404, even with a valid envelope.
	for _, rawPath := range []string{
		"/internal/v1/commands/ping",
		"/%69nternal/v1/commands/ping",
		"/%2569nternal/v1/commands/ping",
		"/internal/./v1/commands/ping",
		"/x/../internal/v1/commands/ping",
		"/INTERNAL/v1/commands/ping",
	} {
		req, err := http.NewRequest(http.MethodPost, primary.http.URL+"/placeholder", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.URL.Opaque = rawPath
		req.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
		if err := standby.srv.signPeerRequest(req, "10.0.0.5", "http", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", rawPath, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMovedPermanently {
			t.Fatalf("public listener %s = %d, want 404", rawPath, resp.StatusCode)
		}
		if resp.StatusCode == http.StatusMovedPermanently && strings.Contains(strings.ToLower(resp.Header.Get("Location")), "/internal/") {
			t.Fatalf("public listener %s redirected into /internal/: %s", rawPath, resp.Header.Get("Location"))
		}
	}
	// A peer envelope on the public listener is never verified, and the request
	// is refused (421) instead of being served stripped and unsigned (review M5).
	apiReq, _ := http.NewRequest(http.MethodGet, primary.http.URL+"/api/v1/system/health", nil)
	apiReq.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := standby.srv.signPeerRequest(apiReq, "10.0.0.5", "http", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	apiResp, err := http.DefaultClient.Do(apiReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = apiResp.Body.Close()
	if apiResp.Header.Get(peerResponseSignatureHeader) != "" {
		t.Fatal("public listener verified a peer envelope")
	}
	if apiResp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("public listener served a peer-enveloped request: status %d, want 421", apiResp.StatusCode)
	}
	// The same request without an envelope is served normally.
	plainResp, err := http.Get(primary.http.URL + "/api/v1/system/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = plainResp.Body.Close()
	if plainResp.StatusCode == http.StatusMisdirectedRequest {
		t.Fatal("public listener refused a request without a peer envelope")
	}

	// Peer listener: the signed hop works end to end.
	var resp map[string]any
	code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, strings.TrimPrefix(peerHS.URL, "http://"), "mirror-wake", map[string]any{}, &resp, 4096)
	if err != nil || code != http.StatusOK {
		t.Fatalf("peer listener mirror-wake = (%d, %v), want 200", code, err)
	}
	// And the public listener refuses the same command sent the same way.
	if code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, reauditAddr(primary), "mirror-wake", map[string]any{}, &resp, 4096); err == nil || code == http.StatusOK {
		t.Fatalf("public listener accepted an internal command: (%d, %v)", code, err)
	}
}

func TestReauditSO67InternalPathDetection(t *testing.T) {
	for raw, want := range map[string]bool{
		"/internal/v1/commands/ping":   true,
		"/%69nternal/v1/commands/ping": true,
		"/Internal/x":                  true,
		"/a/../internal/x":             true,
		"/internal":                    true,
		"/internalize":                 false,
		"/api/v1/internal/x":           false,
		"/api/v1/tests":                false,
	} {
		req := httptest.NewRequest(http.MethodGet, "http://c.example/", nil)
		req.URL.Opaque = ""
		req.URL.RawPath = ""
		req.URL.Path = raw
		req.RequestURI = raw
		if decoded, err := url.PathUnescape(raw); err == nil {
			req.URL.Path = decoded
			req.URL.RawPath = raw
		}
		if got := isInternalPeerPath(req); got != want {
			t.Errorf("isInternalPeerPath(%q) = %v, want %v", raw, got, want)
		}
	}
}

// SO-17: one lost subscription does not mark fan-out unhealthy (or close the
// sockets that depend on it) unless it stays lost past the grace window. The
// debounce applies only with scale-out on; HA with scale-out off applies a
// loss at once, as before (invariant 9).
func TestReauditSO17FanoutLossIsDebounced(t *testing.T) {
	t.Run("scale-out debounces", func(t *testing.T) {
		srv := &Server{hub: NewHub(), scaleOutEnabled: true, fanoutLossGrace: 150 * time.Millisecond}
		srv.setFanoutSubscribed(true)
		srv.noteFanoutSubscriptionLost()
		if !srv.isFanoutHealthy() {
			t.Fatal("SO-17: a single lost subscription marked fan-out unhealthy immediately")
		}
		time.Sleep(50 * time.Millisecond)
		srv.setFanoutSubscribed(true) // resubscribed within the grace window
		time.Sleep(250 * time.Millisecond)
		if !srv.isFanoutHealthy() {
			t.Fatal("SO-17: fan-out marked unhealthy although the subscription came back within the grace window")
		}
		srv.noteFanoutSubscriptionLost()
		deadline := time.Now().Add(2 * time.Second)
		for srv.isFanoutHealthy() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if srv.isFanoutHealthy() {
			t.Fatal("SO-17: fan-out still healthy after the subscription stayed lost past the grace window")
		}
	})
	t.Run("scale-out off applies a loss at once", func(t *testing.T) {
		srv := &Server{hub: NewHub(), fanoutLossGrace: time.Hour}
		srv.setFanoutSubscribed(true)
		srv.noteFanoutSubscriptionLost()
		if srv.fanoutSubscribed.Load() {
			t.Fatal("invariant 9: with scale-out off a lost subscription must be applied immediately (baseline)")
		}
		srv.fanoutLossMu.Lock()
		pending := srv.fanoutLossTimer != nil
		srv.fanoutLossMu.Unlock()
		if pending {
			t.Fatal("invariant 9: scale-out off must not arm a debounce timer")
		}
	})
}

// SO-17 review: the debounce timer firing concurrently with a resubscription
// must never leave fan-out marked unsubscribed while it is subscribed.
func TestReauditSO17FanoutLossTimerCannotOverwriteResubscription(t *testing.T) {
	for i := 0; i < 300; i++ {
		srv := &Server{hub: NewHub(), scaleOutEnabled: true, fanoutLossGrace: time.Millisecond}
		srv.setFanoutSubscribed(true)
		srv.noteFanoutSubscriptionLost()
		// Race the timer: resubscribe right around its expiry.
		time.Sleep(time.Duration(i%3) * 500 * time.Microsecond)
		srv.setFanoutSubscribed(true)
		time.Sleep(3 * time.Millisecond) // let any in-flight callback finish
		if !srv.fanoutSubscribed.Load() {
			t.Fatalf("iteration %d: a stale debounce timer overwrote a newer subscription", i)
		}
	}
}

type failingFanoutBus struct{}

func (failingFanoutBus) Publish(context.Context, string, []byte) error {
	return errors.New("redis unavailable")
}

func (failingFanoutBus) Subscribe(context.Context, string) (FanoutSubscription, error) {
	return nil, errors.New("redis unavailable")
}

// SO-17: an owner's failing publishes are visible in the hub stats and the
// controller registry's load components.
func TestReauditSO17PublishFailuresSurfaceInHealth(t *testing.T) {
	hub := NewHub()
	hub.SetFanout(failingFanoutBus{}, "owner", "events")
	for i := 0; i < fanoutPublishFailureThreshold; i++ {
		hub.BroadcastJSON(map[string]any{"type": "x", "broadcast_all": true})
		hub.fanoutWG.Wait()
	}
	stats := hub.Stats()
	if !hub.FanoutPublishFailing() || !stats.FanoutPublishFailing || stats.FailedFanoutPublishes < fanoutPublishFailureThreshold {
		t.Fatalf("SO-17: publish failures not surfaced: failing=%v stats=%+v", hub.FanoutPublishFailing(), stats)
	}
	srv := &Server{hub: hub, scaleOutEnabled: true, cache: &flakyFanoutCache{memoryCacheBackend: newMemoryCacheBackend(cacheRuntimeConfig{})}}
	if got := srv.withFanoutHealthComponents(map[string]float64{"sessions": 0.1})["fanout_publish_failing"]; got != 1 {
		t.Fatalf("registry load component fanout_publish_failing = %v, want 1", got)
	}
}

// Review M2: high-frequency fenced telemetry (clock observations, demand
// reports) must not write an audit row per accepted call; denials still are.
func TestReauditPeerTelemetryCommandsNotAuditedOnSuccess(t *testing.T) {
	key := bytes.Repeat([]byte{0x6a}, 32)
	store, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)
	for i := 0; i < 3; i++ {
		if code, err := standby.srv.postInternalPeerCommand(context.Background(), 0, "report-scaleout-demand", map[string]string{"reason": "session_refusal"}, nil, 4096); err != nil || code != http.StatusOK {
			t.Fatalf("report-scaleout-demand = (%d, %v), want 200", code, err)
		}
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: peerCommandAuditAction, Limit: 50})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("accepted telemetry wrote %d audit rows, want 0", len(events))
	}
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/report-scaleout-demand", strings.NewReader(`{"reason":"session_refusal"}`))
	signReauditEnvelope(t, req, key, reauditEnvelope{source: "ghost-controller", target: primary.srv.controllerID, role: "standby"})
	if rec := serveReauditCommand(primary.srv, "report-scaleout-demand", req); rec.Code != http.StatusForbidden {
		t.Fatalf("unregistered sender = %d, want 403", rec.Code)
	}
	events, err = store.ListAuditEvents(storage.AuditEventFilter{Action: peerCommandAuditAction, Limit: 50})
	if err != nil || len(events) != 1 {
		t.Fatalf("denied telemetry audit rows = (%d, %v), want 1", len(events), err)
	}
}

type countingLiveControllerStore struct {
	storage.Store
	calls atomic.Int32
	ids   []string
}

func (c *countingLiveControllerStore) ListLiveControllerInstancesContext(context.Context) ([]storage.ControllerInstanceRecord, error) {
	c.calls.Add(1)
	out := make([]storage.ControllerInstanceRecord, 0, len(c.ids))
	for _, id := range c.ids {
		out = append(out, storage.ControllerInstanceRecord{ID: id})
	}
	return out, nil
}

// Review M2: the live-controller fence reuses a recent positive answer instead
// of scanning the registry per command; unknown senders are re-checked.
func TestReauditPeerLiveControllerCheckIsCached(t *testing.T) {
	st := &countingLiveControllerStore{ids: []string{"ctrl-a"}}
	srv := &Server{store: st}
	for i := 0; i < 20; i++ {
		if !srv.peerSenderIsLiveRegisteredController(context.Background(), "ctrl-a") {
			t.Fatal("registered controller refused")
		}
	}
	if got := st.calls.Load(); got != 1 {
		t.Fatalf("registry scanned %d times for 20 commands, want 1", got)
	}
	if srv.peerSenderIsLiveRegisteredController(context.Background(), "ghost") {
		t.Fatal("unregistered controller accepted")
	}
	st.ids = append(st.ids, "ghost")
	if !srv.peerSenderIsLiveRegisteredController(context.Background(), "ghost") {
		t.Fatal("negative answers must not be cached: newly registered controller refused")
	}
}

// Review M5 / R2-3: an APEXLOAD_CONTROLLER_INTERNAL_ADDR override that points
// peers at this controller itself on a port other than the peer listener's
// fails startup; a different host (a NAT/proxy in front of the peer port) may
// map another port and is only warned about.
func TestReauditSO67InternalAddrOverrideMustUsePeerPort(t *testing.T) {
	t.Setenv("APEXLOAD_POD_IP", "10.0.0.7")
	// Host names are not looked up for real: "toxiproxy" resolves nowhere and
	// the machine's host name is fixed, so the test is hermetic.
	origLookup, origHostname := lookupAdvertisedHostIPs, osHostname
	t.Cleanup(func() { lookupAdvertisedHostIPs, osHostname = origLookup, origHostname })
	lookupAdvertisedHostIPs = func(_ context.Context, host string) ([]net.IPAddr, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	osHostname = func() (string, error) { return "apexload-controller-0", nil }
	for _, self := range []string{"10.0.0.7:8080", "127.0.0.1:8080", "[::1]:8080", "localhost:8080", ":8080", "0.0.0.0:8080"} {
		t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", self)
		err := checkAdvertisedInternalAddrMatchesPeerListener("0.0.0.0:8090")
		if err == nil {
			t.Fatalf("INTERNAL_ADDR %q (this controller, API port) accepted with a peer listener on 8090", self)
		}
		// The refusal names the opt-out now that the peer port is the default.
		if !strings.Contains(err.Error(), "APEXLOAD_CONTROLLER_PEER_ADDR=api") {
			t.Fatalf("INTERNAL_ADDR refusal does not mention the api opt-out: %v", err)
		}
	}
	for _, ok := range []string{"10.0.0.7:8090", "toxiproxy:18081", "10.9.9.9:18081", ""} {
		t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", ok)
		if err := checkAdvertisedInternalAddrMatchesPeerListener("0.0.0.0:8090"); err != nil {
			t.Fatalf("INTERNAL_ADDR %q refused: %v", ok, err)
		}
	}
}

func reauditFreeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// Review L6/L11: Start() runs the peer listener behind the startup gate,
// refuses a peer address equal to the API address, closes the peer listener
// when the API listener cannot bind, and stops it on Shutdown.
func TestReauditSO67StartPeerListenerLifecycle(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
	t.Run("same port refused", func(t *testing.T) {
		_, port, _ := net.SplitHostPort(reauditFreeAddr(t))
		// Compared by port, not by string: ":P", "0.0.0.0:P" and "127.0.0.1:P"
		// would all bind the same port.
		for _, pair := range [][2]string{
			{"127.0.0.1:" + port, "127.0.0.1:" + port},
			{"127.0.0.1:" + port, "0.0.0.0:" + port},
			{":" + port, "127.0.0.1:" + port},
		} {
			srv := NewServer(ServerConfig{Addr: pair[0], ScaleOutEnabled: true, ScaleOutMaxSlots: 2, ScaleOutPeerListenAddr: pair[1]})
			if err := srv.Start(); err == nil || !strings.Contains(err.Error(), "same port as the API listener") {
				t.Fatalf("Start with API %s and peer %s = %v, want a port refusal", pair[0], pair[1], err)
			}
		}
		_, metricsPort, _ := net.SplitHostPort(reauditFreeAddr(t))
		srv := NewServer(ServerConfig{Addr: "127.0.0.1:0", MetricsAddr: "127.0.0.1:" + metricsPort, ScaleOutEnabled: true, ScaleOutMaxSlots: 2, ScaleOutPeerListenAddr: ":" + metricsPort})
		if err := srv.Start(); err == nil || !strings.Contains(err.Error(), "same port as the metrics listener") {
			t.Fatalf("Start with the peer listener on the metrics port = %v, want a port refusal", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	t.Run("API bind failure closes the peer listener", func(t *testing.T) {
		occupied, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer occupied.Close()
		peerAddr := reauditFreeAddr(t)
		srv := NewServer(ServerConfig{Addr: occupied.Addr().String(), ScaleOutEnabled: true, ScaleOutMaxSlots: 2, ScaleOutPeerListenAddr: peerAddr})
		if err := srv.Start(); err == nil {
			t.Fatal("Start succeeded despite an occupied API address")
		}
		srv.metricsServerMu.Lock()
		retained := srv.peerServer != nil || srv.peerGate != nil
		srv.metricsServerMu.Unlock()
		if retained || srv.PeerBoundAddr() != "" {
			t.Fatal("failed Start retained the peer listener")
		}
		if conn, err := net.DialTimeout("tcp", peerAddr, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			t.Fatal("peer port still accepts connections after a failed Start")
		}
	})
	t.Run("gated until ready, stopped on Shutdown", func(t *testing.T) {
		srv := NewServer(ServerConfig{Addr: "127.0.0.1:0", ScaleOutEnabled: true, ScaleOutMaxSlots: 2, ScaleOutPeerListenAddr: "127.0.0.1:0"})
		if err := srv.startPeerListener(); err != nil {
			t.Fatalf("startPeerListener: %v", err)
		}
		peerAddr := srv.PeerBoundAddr()
		if peerAddr == "" {
			t.Fatal("peer listener not bound")
		}
		client := &http.Client{Timeout: 300 * time.Millisecond}
		if resp, err := client.Get("http://" + peerAddr + "/api/v1/system/health"); err == nil {
			_ = resp.Body.Close()
			t.Fatalf("peer listener served (status %d) before the controller finished starting", resp.StatusCode)
		}
		srv.openPeerListener()
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + peerAddr + "/api/v1/system/health")
		if err != nil {
			t.Fatalf("peer listener after open: %v", err)
		}
		_ = resp.Body.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		if conn, err := net.DialTimeout("tcp", peerAddr, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			t.Fatal("peer listener still accepting after Shutdown")
		}
	})
	t.Run("full Start serves the peer listener and Shutdown stops it", func(t *testing.T) {
		srv := NewServer(ServerConfig{Addr: "127.0.0.1:0", ScaleOutEnabled: true, ScaleOutMaxSlots: 2, ScaleOutPeerListenAddr: "127.0.0.1:0"})
		done := make(chan error, 1)
		go func() { done <- srv.Start() }()
		deadline := time.Now().Add(10 * time.Second)
		for !srv.BoundAddrReady() && time.Now().Before(deadline) {
			select {
			case err := <-done:
				t.Fatalf("Start returned early: %v", err)
			case <-time.After(10 * time.Millisecond):
			}
		}
		peerAddr := srv.PeerBoundAddr()
		if peerAddr == "" || peerAddr == srv.BoundAddr() {
			t.Fatalf("peer bound address %q (API %q)", peerAddr, srv.BoundAddr())
		}
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + peerAddr + "/api/v1/system/health")
		if err != nil {
			t.Fatalf("peer listener after Start: %v", err)
		}
		_ = resp.Body.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Start did not return after Shutdown")
		}
		if conn, err := net.DialTimeout("tcp", peerAddr, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			t.Fatal("peer listener still accepting after Shutdown")
		}
	})
}

type countingSettingsStore struct {
	reads atomic.Int32
}

func (c *countingSettingsStore) SaveSetting(string, string) error { return nil }
func (c *countingSettingsStore) GetSetting(string) (string, error) {
	c.reads.Add(1)
	return "", nil
}

// Review L8: forged peer envelopes on forwarded (non-command) paths may force
// at most one settings re-read per second in total, not one per request.
func TestReauditPeerForgedEnvelopeSettingsRefreshIsThrottled(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x6b}, 32), nil)
	t.Setenv("APEXLOAD_CONTROLLER_ID", "throttle-ctrl")
	srv := NewServer(ServerConfig{ScaleOutEnabled: true, ScaleOutMaxSlots: 2, ScaleOutPeerKeyFile: keyPath, ScaleOutPeerScheme: "http"})
	counting := &countingSettingsStore{}
	srv.runner.settingsStore = counting
	h := srv.peerVerifyMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tests", nil)
		forgedPeerHeaders(req, srv.controllerID)
		req.Header.Del(peerBodySHA256Header)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("forged envelope request %d = %d, want 401", i, rec.Code)
		}
	}
	if got := counting.reads.Load(); got > 2 {
		t.Fatalf("20 forged envelopes forced %d settings reads, want at most one per second", got)
	}
}

func fillReauditPeerNonceCache(srv *Server) {
	srv.peerNonceMu.Lock()
	defer srv.peerNonceMu.Unlock()
	now := time.Now().UTC()
	srv.peerSeenNonces = make(map[string]time.Time, maxPeerNonceCacheSize)
	for i := 0; i < maxPeerNonceCacheSize; i++ {
		srv.peerSeenNonces["fill-"+strconv.Itoa(i)] = now.Add(time.Hour)
	}
	srv.peerNonceLastSweep = now
}

func reauditSlotPeerCached(srv *Server, slot int) bool {
	srv.slotPeerCacheMu.Lock()
	defer srv.slotPeerCacheMu.Unlock()
	_, ok := srv.slotPeerCache[slot]
	return ok
}

// R2-1: a receiver's retryable "replay cache full" 503 is unsigned. Senders
// must treat it as a retryable busy refusal: never as success, never as a
// forged response that evicts the owner from the slot-peer cache.
func TestReauditPeerBusyResponseIsRetryableNotForged(t *testing.T) {
	key := bytes.Repeat([]byte{0x6c}, 32)
	_, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)
	if code, err := standby.srv.postInternalPeerCommand(context.Background(), 0, "mirror-wake", map[string]any{}, nil, 4096); err != nil || code != http.StatusOK {
		t.Fatalf("warm-up mirror-wake = (%d, %v), want 200", code, err)
	}
	if !reauditSlotPeerCached(standby.srv, 0) {
		t.Fatal("slot 0 peer not cached after a successful command")
	}
	fillReauditPeerNonceCache(primary.srv)

	code, err := standby.srv.postInternalPeerCommand(context.Background(), 0, "mirror-wake", map[string]any{}, nil, 4096)
	if !errors.Is(err, errPeerBusy) || code != http.StatusServiceUnavailable {
		t.Fatalf("command to a busy peer = (%d, %v), want (503, errPeerBusy)", code, err)
	}
	if !reauditSlotPeerCached(standby.srv, 0) {
		t.Fatal("busy refusal evicted the owner from the slot-peer cache")
	}

	req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/mirror-wake", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	_, _, transportErr := standby.srv.forwardRequestToPeer(rec, req, slotOwnerTarget{ControllerID: primary.srv.controllerID, PeerAddr: reauditAddr(primary), Slot: 0})
	if !errors.Is(transportErr, errPeerBusy) {
		t.Fatalf("forward to a busy peer err = %v, want errPeerBusy", transportErr)
	}
	if !reauditSlotPeerCached(standby.srv, 0) {
		t.Fatal("busy forwarded refusal evicted the owner from the slot-peer cache")
	}

	// A spoofed busy header on a non-503 answer is never success.
	spoof := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(peerBusyHeader, "1")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(spoof.Close)
	if code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, strings.TrimPrefix(spoof.URL, "http://"), "mirror-wake", map[string]any{}, nil, 4096); err == nil || code == http.StatusOK {
		t.Fatalf("unsigned 200 with a busy header = (%d, %v), want an error", code, err)
	}
}
