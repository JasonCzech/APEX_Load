//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc"
)

func openScaleOutSoakPostgresPools(t *testing.T, poolCount int) ([]*storage.SQLiteStore, *sql.DB) {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Fatal("APEXLOAD_TEST_POSTGRES_URL is required")
	}
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	admin.SetMaxOpenConns(1)
	schema := fmt.Sprintf("scaleout_soak_%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		_, _ = admin.ExecContext(cctx, "DROP SCHEMA "+schema+" CASCADE")
		_ = admin.Close()
	})
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	query.Set("application_name", schema)
	parsed.RawQuery = query.Encode()
	scopedURL := parsed.String()

	stores := make([]*storage.SQLiteStore, 0, poolCount)
	for i := 0; i < poolCount; i++ {
		pgStore, openErr := storage.NewPostgresStore(scopedURL, storage.StoreConnectionOptions{MaxOpenConns: 6}, false)
		if openErr != nil {
			for _, st := range stores {
				_ = st.Close()
			}
			t.Fatal(openErr)
		}
		stores = append(stores, pgStore.SQLiteStore)
	}
	t.Cleanup(func() {
		for _, st := range stores {
			_ = st.Close()
		}
	})

	rawDB, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	rawDB.SetMaxOpenConns(2)
	if _, err := rawDB.ExecContext(ctx, "ALTER TABLE "+schema+".projects SET (fillfactor = 50, vacuum_truncate = false)"); err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.ExecContext(ctx, "ALTER TABLE "+schema+".scheduler_leases SET (fillfactor = 50, vacuum_truncate = false)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	return stores, rawDB
}

type soakRenewalGate struct {
	mu     sync.Mutex
	paused bool
}

var soakRenewalGates sync.Map

var soakNodeJitterSeq atomic.Uint64

func getOrCreateSoakRenewalGate(srv *Server) *soakRenewalGate {
	if srv == nil {
		return nil
	}
	if gate, ok := soakRenewalGates.Load(srv); ok {
		return gate.(*soakRenewalGate)
	}
	fresh := &soakRenewalGate{}
	actual, _ := soakRenewalGates.LoadOrStore(srv, fresh)
	return actual.(*soakRenewalGate)
}

func setSoakNodeRenewalPaused(srv *Server, paused bool) {
	gate := getOrCreateSoakRenewalGate(srv)
	if gate == nil {
		return
	}
	gate.mu.Lock()
	gate.paused = paused
	gate.mu.Unlock()
}

func acquireAndAwaitSoakSlot(t *testing.T, node *wp24TestNode, wantSlot int) {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		node.srv.leadership.tick()
		if node.srv.isExecutionLeader() && node.srv.leadership.slot() == wantSlot {
			return
		}
		time.Sleep(75 * time.Millisecond)
	}
	t.Fatalf("%s failed to become admitted on slot %d within 25s (leader=%v admitted=%v slot=%d)",
		node.srv.controllerID, wantSlot, node.srv.leadership.IsLeader(), node.srv.leadership.IsAdmitted(), node.srv.leadership.slot())
}

func startScaleOutSoakNode(
	t *testing.T,
	store *storage.SQLiteStore,
	controllerID string,
	keyPath string,
	maxSlots int,
	standbys int,
) *wp24TestNode {
	t.Helper()
	t.Setenv("APEXLOAD_CONTROLLER_ID", controllerID)
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		MaxConcurrent:         100,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      maxSlots,
		ScaleOutStandbys:      standbys,
		ScaleOutPeerKeyFile:   keyPath,
		ScaleOutPeerScheme:    "http",
		AllowedOrigins:        []string{"https://dashboard.example"},
	})
	srv.captureStartupAuthSettings()
	srv.interruptedRunResolutionSettle = 500 * time.Millisecond
	if !srv.awaitInstallationWrappingKey(context.Background()) {
		t.Fatalf("awaitInstallationWrappingKey(%s) failed", controllerID)
	}
	hs := httptest.NewServer(srv.httpServer.Handler)
	addr := strings.TrimPrefix(hs.URL, "http://")
	srv.setBoundAddr(addr)
	srv.startArchiveFinalizationRetry()
	bgCtx, bgCancel := context.WithCancel(context.Background())
	var bgWG sync.WaitGroup
	if srv.leadership != nil {
		jitterIdx := soakNodeJitterSeq.Add(1) % 9
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			wait := time.Duration(jitterIdx)*210*time.Millisecond + 100*time.Millisecond
			timer := time.NewTimer(wait)
			defer timer.Stop()
			for {
				select {
				case <-bgCtx.Done():
					return
				case <-timer.C:
					nextWait := 4 * time.Second
					gate := getOrCreateSoakRenewalGate(srv)
					gate.mu.Lock()
					if !gate.paused && srv.leadership.IsLeader() {
						if srv.leadership.tick() {
							nextWait = 600*time.Millisecond + time.Duration(jitterIdx)*75*time.Millisecond
						}
					}
					gate.mu.Unlock()
					timer.Reset(nextWait)
				}
			}
		}()
	}
	if backend, ok := srv.runner.getExecutionBackend().(*distributedExecutionBackend); ok && backend != nil {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			backend.maintainGeneratorExecutionEpoch(bgCtx, srv.runner)
		}()
	}
	t.Cleanup(func() {
		soakRenewalGates.Delete(srv)
		bgCancel()
		bgWG.Wait()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if srv.runner != nil {
			_ = srv.runner.stopActiveTests(cleanupCtx)
		}
		_ = srv.closeReplayManagers(cleanupCtx)
		srv.beginBackgroundShutdown()
		stopBackgroundWorkerWithDone(cleanupCtx, &srv.archiveFinalizationCancel, &srv.archiveFinalizationDone)
		_ = srv.waitForBackground(cleanupCtx)
		if srv.leadership != nil {
			srv.leadership.relinquish()
		}
		hs.Close()
	})
	return &wp24TestNode{srv: srv, http: hs}
}

type soakHTTPResult struct {
	code int
	raw  []byte
	err  error
}

func newSoakHTTPClient(t *testing.T) *http.Client {
	t.Helper()
	tr := &http.Transport{
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     30 * time.Second,
	}
	client := &http.Client{Timeout: 75 * time.Second, Transport: tr}
	t.Cleanup(func() { tr.CloseIdleConnections() })
	return client
}

func doSoakJSONRequest(client *http.Client, method, rawURL string, body any) (int, []byte, error) {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequest(method, rawURL, &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, append([]byte(nil), out.Bytes()...), nil
}

type soakOffsetClock struct {
	offsetNanos atomic.Int64
}

func (c *soakOffsetClock) Now() time.Time {
	return time.Now().UTC().Add(time.Duration(c.offsetNanos.Load()))
}

func (c *soakOffsetClock) Advance(d time.Duration) {
	c.offsetNanos.Add(int64(d))
}

func (c *soakOffsetClock) Reset() {
	c.offsetNanos.Store(0)
}

type soakLoopbackGenerator struct {
	slot    int
	genID   string
	addr    string
	clock   *soakOffsetClock
	service *generatorrpc.Service
	server  *grpc.Server
	lis     net.Listener
}

func startScaleOutSoakLoopbackGenerator(
	t *testing.T,
	slot int,
	lineage *generatorLineageTracker,
	recordErr func(error),
) *soakLoopbackGenerator {
	t.Helper()
	genID := fmt.Sprintf("d5-gen-slot-%d", slot)
	clock := &soakOffsetClock{}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback generator slot %d: %v", slot, err)
	}
	addr := lis.Addr().String()
	svc := generatorrpc.NewService(
		genID,
		200,
		generatorrpc.WithExecution(),
		generatorrpc.WithRunSupervisionRequired(3*time.Minute, 0),
		generatorrpc.WithClock(clock.Now),
		generatorrpc.WithExecutionEpochStatePath(filepath.Join(t.TempDir(), fmt.Sprintf("d5-slot-%d-epoch.json", slot))),
	)
	grpcSrv := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, callErr := handler(ctx, req)
		if callErr == nil {
			if claim, ok := req.(*pb.ExecutionEpochClaim); ok && claim != nil && strings.TrimSpace(claim.GetTestId()) == "" {
				if ack, okAck := resp.(*pb.ExecutionEpochAck); okAck && ack != nil && ack.GetAccepted() {
					if recErr := lineage.RecordClaim(addr, slot, claim.GetExecutionLeaseOwnerId(), claim.GetExecutionGeneration()); recErr != nil {
						recordErr(recErr)
					}
				}
			}
		}
		return resp, callErr
	}))
	pb.RegisterGeneratorControlServer(grpcSrv, svc)
	go func() {
		_ = grpcSrv.Serve(lis)
	}()
	t.Cleanup(func() {
		sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = svc.Shutdown(sCtx)
		grpcSrv.Stop()
		_ = lis.Close()
	})
	return &soakLoopbackGenerator{
		slot:    slot,
		genID:   genID,
		addr:    addr,
		clock:   clock,
		service: svc,
		server:  grpcSrv,
		lis:     lis,
	}
}

func TestScaleOutMultiSlotD5SoakPostgres(t *testing.T) {
	if !envBool("APEXLOAD_RUN_SCALEOUT_SOAK") {
		t.Skip("set APEXLOAD_RUN_SCALEOUT_SOAK=1 to run the multi-slot D5 scale-out soak")
	}
	cfg, err := parseScaleOutSoakConfig(os.Getenv)
	if err != nil {
		t.Fatalf("parseScaleOutSoakConfig: %v", err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_WRAPPING_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x7b}, 32)))
	t.Setenv("APEXLOAD_GENERATOR_ARCHIVE_MIN_FREE_BYTES", "1")
	t.Setenv("APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT", "20s")
	runtime.GC()

	ctx := context.Background()
	totalNodes := cfg.MaxSlots + 1 // 8 active slots (0..7) + 1 warm standby
	stores, pgSQL := openScaleOutSoakPostgresPools(t, totalNodes)

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0xa5}, 32), bytes.Repeat([]byte{0x5a}, 32))

	lineage := newGeneratorLineageTracker()
	var claimMu sync.Mutex
	var claimErrs []error
	recordClaimErr := func(err error) {
		claimMu.Lock()
		claimErrs = append(claimErrs, err)
		claimMu.Unlock()
	}

	// Start 8 real loopback TCP gRPC generators (one dedicated to each execution slot 0..MaxSlots-1).
	gens := make([]*soakLoopbackGenerator, cfg.MaxSlots)
	for s := 0; s < cfg.MaxSlots; s++ {
		gens[s] = startScaleOutSoakLoopbackGenerator(t, s, lineage, recordClaimErr)
		poolID := fmt.Sprintf("d5-pool-slot-%d", s)
		if err := stores[0].SaveFleetPool(&storage.FleetPool{
			ID:            poolID,
			Name:          poolID,
			CloudProvider: "static",
			Status:        "active",
			ExecutionSlot: s,
			MinSize:       1,
			MaxSize:       1,
			DesiredSize:   1,
		}); err != nil {
			t.Fatalf("SaveFleetPool(slot %d): %v", s, err)
		}
		if err := stores[0].SaveFleetPoolMembers(poolID, []*storage.FleetPoolMember{{
			ID:          fmt.Sprintf("d5-member-slot-%d", s),
			PoolID:      poolID,
			GeneratorID: gens[s].genID,
			Target:      gens[s].addr,
			Status:      "ready",
		}}); err != nil {
			t.Fatalf("SaveFleetPoolMembers(slot %d): %v", s, err)
		}
	}

	nodes := make([]*wp24TestNode, totalNodes)
	for i := 0; i < totalNodes; i++ {
		store := stores[i%len(stores)]
		node := startScaleOutSoakNode(t, store, fmt.Sprintf("d5-soak-ctrl-%d", i), keyPath, cfg.MaxSlots, 1)
		if i > 0 {
			// Gate workers/standby until autoscaling opens their slots.
			node.srv.leadership.setContendGate(func() bool { return false })
		}
		nodes[i] = node
	}

	primary := nodes[0]
	standby := nodes[totalNodes-1]
	acquireAndAwaitSoakSlot(t, primary, 0)
	_ = primary.srv.bindAndValidateSlotGeneratorTargets(0)
	if err := primary.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register primary: %v", err)
	}
	if err := standby.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register initial standby: %v", err)
	}

	// Configure D5 scaling thresholds + quota headroom.
	settings := primary.srv.runner.GetSystemSettings()
	settings.General.MaxConcurrentTests = 100
	settings.ControllerScaling.MaxSlots = cfg.MaxSlots
	standbyCount := 1
	settings.ControllerScaling.Standbys = &standbyCount
	settings.ControllerScaling.PlacementThreshold = 0.75
	settings.ControllerScaling.ScaleOutThreshold = 0.80
	settings.ControllerScaling.ReleaseHysteresis = 0.10
	settings.ControllerScaling.ScaleOutCooldownSeconds = 0
	settings.ControllerScaling.ScaleInCooldownSeconds = 0
	if _, err := primary.srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	soakProjects := []string{storage.DefaultProjectID, "soak-proj-2", "soak-proj-3", "soak-proj-4"}
	for idx, projID := range soakProjects[1:] {
		if err := stores[0].SaveProject(&storage.Project{
			ID:        projID,
			Name:      fmt.Sprintf("D5 Soak Project %d", idx+2),
			UpdatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatalf("SaveProject(%s): %v", projID, err)
		}
	}
	for _, n := range nodes {
		n.srv.runner.refreshSystemSettingsFromStore(true)
	}

	soakClient := newSoakHTTPClient(t)
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/load" {
			time.Sleep(250 * time.Millisecond)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	soakScripts := make(map[string]*StoredScript, len(soakProjects))
	for _, projID := range soakProjects {
		script, sErr := primary.srv.runner.StoreScriptDurable(&dsl.Script{
			ID:        "d5-soak-script-" + projID,
			Name:      "D5 Soak Script " + projID,
			Version:   "1.0.0",
			Protocol:  "http",
			ProjectID: projID,
			Config:    dsl.ScriptConfig{BaseURL: targetSrv.URL},
			Actions:   []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/load"}},
		})
		if sErr != nil {
			t.Fatalf("StoreScriptDurable(%s): %v", projID, sErr)
		}
		soakScripts[projID] = script
		for _, n := range nodes {
			n.srv.runner.mu.Lock()
			n.srv.runner.scripts[script.ID] = script
			n.srv.runner.mu.Unlock()
		}
	}

	upsertLoad := func(node *wp24TestNode, slot *int, state string, loadMilli int64) {
		t.Helper()
		store := stores[0]
		if _, err := store.UpsertControllerInstanceContext(ctx, storage.ControllerInstanceRecord{
			ID:                node.srv.controllerID,
			ProcessNonce:      node.srv.processNonce,
			InternalAddr:      node.srv.controllerInternalAddress(),
			ExecutionSlot:     slot,
			State:             state,
			WrappingKeyStatus: "healthy",
			LoadScoreMilli:    loadMilli,
			StartedAt:         time.Now().UTC().Add(-time.Minute),
			HeartbeatAt:       time.Now().UTC(),
		}, 5*time.Minute); err != nil {
			t.Fatalf("UpsertControllerInstanceContext(%s): %v", node.srv.controllerID, err)
		}
	}
	resetPeerRoutingCaches := func() {
		for _, n := range nodes {
			for _, peer := range nodes {
				n.srv.clearPeerUnreachable(peer.srv.controllerID, peer.srv.controllerInternalAddress())
			}
			for s := 0; s < cfg.MaxSlots; s++ {
				n.srv.invalidateExecutionLeaseForSlot(s)
				n.srv.invalidateSlotPeerCache(s)
			}
		}
	}
	refreshActiveSlotsForRouting := func(loadBase int64) {
		for s := 0; s < cfg.MaxSlots; s++ {
			if !nodes[s].srv.leadership.IsLeader() {
				acquireAndAwaitSoakSlot(t, nodes[s], s)
			}
			slotVal := s
			upsertLoad(nodes[s], &slotVal, "accepting", loadBase+int64(s*5))
		}
		upsertLoad(standby, nil, "standby", 10)
		resetPeerRoutingCaches()
	}

	tickClock := time.Now().UTC().Truncate(time.Microsecond)

	for cycle := 1; cycle <= cfg.Cycles; cycle++ {
		for i := 1; i < totalNodes; i++ {
			nodes[i].srv.leadership.setContendGate(func() bool { return false })
		}
		slot0Init := 0
		upsertLoad(primary, &slot0Init, "accepting", 100)
		upsertLoad(standby, nil, "standby", 10)
		// 1. Autoscaler scale-out from 1 slot up to MaxSlots (8), claiming each slot's real generator epoch.
		for openSlot := 1; openSlot < cfg.MaxSlots; openSlot++ {
			for s := 0; s < openSlot; s++ {
				slotVal := s
				upsertLoad(nodes[s], &slotVal, "saturated", 860)
			}
			for tickIdx := 0; tickIdx < 2; tickIdx++ {
				tickClock = tickClock.Add(5 * time.Second)
				st, evalErr := primary.srv.evaluateScaleOutOnce(ctx, tickClock)
				if evalErr != nil {
					t.Fatalf("cycle %d scale-out tick (%d): %v", cycle, openSlot, evalErr)
				}
				if tickIdx == 1 && st.DesiredSlots != openSlot+1 {
					t.Fatalf("cycle %d DesiredSlots = %d, want %d", cycle, st.DesiredSlots, openSlot+1)
				}
			}
			for _, n := range nodes {
				_, _ = n.srv.refreshScaleOutStateCache(ctx)
			}
			nodes[openSlot].srv.leadership.setContendGate(nil)
			acquireAndAwaitSoakSlot(t, nodes[openSlot], openSlot)
			_ = nodes[openSlot].srv.bindAndValidateSlotGeneratorTargets(openSlot)
			slotVal := openSlot
			upsertLoad(nodes[openSlot], &slotVal, "accepting", 100)
		}

		// Ensure every active slot's real generator has processed its current-term execution epoch claim.
		for s := 0; s < cfg.MaxSlots; s++ {
			slotTerm, termErr := nodes[s].srv.runner.captureExecutionLeaseTerm()
			if termErr != nil {
				t.Fatalf("cycle %d: captureExecutionLeaseTerm(slot %d): %v", cycle, s, termErr)
			}
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				snap := lineage.Snapshot()
				if claim, ok := snap[gens[s].addr]; ok && claim.OwnerID == slotTerm.ownerID && claim.Generation == slotTerm.generation {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			snap := lineage.Snapshot()
			if claim, ok := snap[gens[s].addr]; !ok || claim.OwnerID != slotTerm.ownerID || claim.Generation != slotTerm.generation {
				t.Fatalf("cycle %d: generator %s for slot %d claim = (%+v, ok=%v), want owner=%q gen=%d",
					cycle, gens[s].addr, s, claim, ok, slotTerm.ownerID, slotTerm.generation)
			}
		}

		// Reset all 8 active slots to balanced accepting load scores so session placement spreads cleanly.
		for s := 0; s < cfg.MaxSlots; s++ {
			slotVal := s
			upsertLoad(nodes[s], &slotVal, "accepting", 100+int64(s*5))
		}
		upsertLoad(standby, nil, "standby", 10)

		// 2. Start ~100 real interactive HTTP script-debug sessions distributed across slots 0..7.
		activeSessionIDs := make([]string, 0, cfg.Sessions)
		dbgReqs := make([]ScriptDebugStartRequest, cfg.Sessions)
		dbgEpURLs := make([]string, cfg.Sessions)
		dbgEpIDs := make([]string, cfg.Sessions)
		dbgResults := make([]soakHTTPResult, cfg.Sessions)
		dbgSem := make(chan struct{}, 4)
		var dbgWG sync.WaitGroup
		for i := 0; i < cfg.Sessions; i++ {
			proj := soakProjects[i%len(soakProjects)]
			entrypoint := nodes[i%totalNodes]
			dbgReqs[i] = ScriptDebugStartRequest{
				ProjectID:   proj,
				StartPaused: true,
				Script: &dsl.Script{
					Name:     fmt.Sprintf("D5 Soak Debug c%d-%03d", cycle, i),
					Version:  "1.0.0",
					Protocol: "http",
					Config:   dsl.ScriptConfig{BaseURL: targetSrv.URL},
					Actions:  []dsl.Action{{Name: "step", Type: "request", Method: "GET", Target: "/sess"}},
				},
			}
			dbgEpURLs[i] = entrypoint.http.URL
			dbgEpIDs[i] = entrypoint.srv.controllerID
			dbgWG.Add(1)
			go func(idx int, urlStr string, reqBody ScriptDebugStartRequest) {
				defer dbgWG.Done()
				dbgSem <- struct{}{}
				defer func() { <-dbgSem }()
				code, raw, rErr := doSoakJSONRequest(soakClient, http.MethodPost, urlStr+"/api/v1/scripts/debug/sessions", reqBody)
				dbgResults[idx] = soakHTTPResult{code: code, raw: raw, err: rErr}
			}(i, dbgEpURLs[i], dbgReqs[i])
		}
		dbgWG.Wait()
		for i := 0; i < cfg.Sessions; i++ {
			res := dbgResults[i]
			if res.err != nil || res.code == http.StatusServiceUnavailable {
				dbgDeadline := time.Now().Add(30 * time.Second)
				for {
					if res.err == nil && res.code != http.StatusServiceUnavailable {
						break
					}
					if !time.Now().Before(dbgDeadline) {
						break
					}
					refreshActiveSlotsForRouting(100)
					time.Sleep(200 * time.Millisecond)
					res.code, res.raw, res.err = doSoakJSONRequest(soakClient, http.MethodPost, dbgEpURLs[i]+"/api/v1/scripts/debug/sessions", dbgReqs[i])
				}
			}
			if res.err != nil {
				t.Fatalf("POST /scripts/debug/sessions via %s: %v", dbgEpIDs[i], res.err)
			}
			if res.code != http.StatusOK {
				t.Fatalf("POST /scripts/debug/sessions via %s = %d body=%s", dbgEpIDs[i], res.code, string(res.raw))
			}
			var out ScriptDebugStartResponse
			if uErr := json.Unmarshal(res.raw, &out); uErr != nil || strings.TrimSpace(out.DebugSessionID) == "" {
				t.Fatalf("decode debug session start response: err=%v body=%s", uErr, string(res.raw))
			}
			activeSessionIDs = append(activeSessionIDs, out.DebugSessionID)
		}

		// 3. Create and start D5 concurrent distributed tests (64 by default), steering runs
		// across slots 0..7 so every active slot owns real gRPC generator work.
		runIDs := make([]string, 0, cfg.Runs)
		runPolicies := make(map[string]string, cfg.Runs)
		enteredByID := make(map[string]int, cfg.Runs)
		for targetSlot := 0; targetSlot < cfg.MaxSlots; targetSlot++ {
			for s := 0; s < cfg.MaxSlots; s++ {
				slotVal := s
				if s == targetSlot {
					upsertLoad(nodes[s], &slotVal, "accepting", 100)
				} else {
					upsertLoad(nodes[s], &slotVal, "saturated", 800)
				}
			}
			upsertLoad(standby, nil, "standby", 10)
			resetPeerRoutingCaches()

			type slotRunItem struct {
				id     string
				policy string
				epURL  string
				epID   string
			}
			slotRuns := make([]slotRunItem, 0, (cfg.Runs/cfg.MaxSlots)+1)
			for i := targetSlot; i < cfg.Runs; i += cfg.MaxSlots {
				policy := "fail"
				if (i/cfg.MaxSlots)%2 == 1 {
					policy = "continue"
				}
				runProj := soakProjects[((i/cfg.MaxSlots)+(i%cfg.MaxSlots))%len(soakProjects)]
				created, cErr := primary.srv.runner.CreateTest(CreateTestRequest{
					Name:      fmt.Sprintf("D5 Soak Run c%d-%03d", cycle, i),
					ProjectID: runProj,
					Duration:  "20m",
					Assignment: &GeneratorAssignmentSettings{
						FailoverPolicy: policy,
					},
					Groups: []CreateGroupEntry{{
						Name:     "load",
						ScriptID: soakScripts[runProj].ID,
						VUsers:   1,
					}},
				})
				if cErr != nil {
					t.Fatalf("CreateTest(%d): %v", i, cErr)
				}
				entrypoint := nodes[(i+3)%totalNodes]
				slotRuns = append(slotRuns, slotRunItem{
					id:     created.ID,
					policy: policy,
					epURL:  entrypoint.http.URL,
					epID:   entrypoint.srv.controllerID,
				})
			}

			startResults := make([]soakHTTPResult, len(slotRuns))
			startSem := make(chan struct{}, 2)
			var startWG sync.WaitGroup
			for idx, item := range slotRuns {
				startWG.Add(1)
				go func(pos int, it slotRunItem) {
					defer startWG.Done()
					startSem <- struct{}{}
					defer func() { <-startSem }()
					code, raw, rErr := doSoakJSONRequest(soakClient, http.MethodPost, it.epURL+"/api/v1/tests/"+it.id+"/start", map[string]any{})
					startResults[pos] = soakHTTPResult{code: code, raw: raw, err: rErr}
				}(idx, item)
			}
			startWG.Wait()

			for idx, item := range slotRuns {
				res := startResults[idx]
				startCode := res.code
				startRaw := res.raw
				startErr := res.err
				startDeadline := time.Now().Add(60 * time.Second)
				for {
					if startErr == nil && (startCode == http.StatusOK || startCode == http.StatusAccepted) {
						break
					}
					cur, gErr := stores[0].GetTest(item.id)
					if gErr == nil && cur != nil && ((cur.Status != "QUEUED" && !runcontract.TerminalRunStatuses.Contains(cur.Status)) || cur.PlacementState == "granted" || cur.PlacementState == "in_window") {
						startErr = nil
						startCode = http.StatusAccepted
						break
					}
					if (startErr == nil && startCode != http.StatusServiceUnavailable) || !time.Now().Before(startDeadline) {
						break
					}
					if !primary.srv.leadership.IsLeader() {
						acquireAndAwaitSoakSlot(t, primary, 0)
					}
					slot0 := 0
					if targetSlot == 0 {
						upsertLoad(primary, &slot0, "accepting", 100)
					} else {
						upsertLoad(primary, &slot0, "saturated", 800)
						if !nodes[targetSlot].srv.leadership.IsLeader() {
							acquireAndAwaitSoakSlot(t, nodes[targetSlot], targetSlot)
						}
						slotVal := targetSlot
						upsertLoad(nodes[targetSlot], &slotVal, "accepting", 100)
					}
					upsertLoad(standby, nil, "standby", 10)
					resetPeerRoutingCaches()
					primary.srv.runner.refreshTestsForHARead()
					primary.srv.sweepGrantPlacementCycle(ctx, true)
					if targetSlot > 0 {
						nodes[targetSlot].srv.runner.refreshTestsForHARead()
						nodes[targetSlot].srv.sweepGrantPlacementCycle(ctx, true)
					}
					time.Sleep(250 * time.Millisecond)
					startCode, startRaw, startErr = doSoakJSONRequest(soakClient, http.MethodPost, item.epURL+"/api/v1/tests/"+item.id+"/start", map[string]any{})
				}
				if startErr != nil {
					t.Fatalf("POST /tests/%s/start via %s: %v", item.id, item.epID, startErr)
				}
				if startCode != http.StatusOK && startCode != http.StatusAccepted {
					cur, _ := stores[0].GetTest(item.id)
					t.Fatalf("POST /tests/%s/start via %s = %d body=%s durable=%+v", item.id, item.epID, startCode, string(startRaw), cur)
				}
				runIDs = append(runIDs, item.id)
				runPolicies[item.id] = item.policy
				if rec, gErr := stores[0].GetTest(item.id); gErr == nil && rec != nil && rec.Status == "RUNNING" && rec.PlacementState == "in_window" {
					enteredByID[item.id] = rec.ExecutionSlot
				}
			}
		}

		// Wait until all 64 runs enter real distributed RUNNING execution across slots 0..7.
		waitDeadline := time.Now().Add(120 * time.Second)
		for len(enteredByID) < cfg.Runs && time.Now().Before(waitDeadline) {
			for _, n := range nodes {
				n.srv.runner.refreshTestsForHARead()
				n.srv.sweepGrantPlacementCycle(ctx, true)
			}
			terminalEarly := false
			for _, id := range runIDs {
				if _, ok := enteredByID[id]; ok {
					continue
				}
				rec, gErr := stores[0].GetTest(id)
				if gErr == nil && rec != nil {
					if rec.Status == "RUNNING" && rec.PlacementState == "in_window" {
						enteredByID[id] = rec.ExecutionSlot
					} else if runcontract.TerminalRunStatuses.Contains(rec.Status) {
						terminalEarly = true
					}
				}
			}
			if terminalEarly {
				break
			}
			if len(enteredByID) < cfg.Runs {
				time.Sleep(200 * time.Millisecond)
			}
		}
		if len(enteredByID) != cfg.Runs {
			var missing []string
			for _, id := range runIDs {
				if _, ok := enteredByID[id]; ok {
					continue
				}
				rec, gErr := stores[0].GetTest(id)
				if rec != nil {
					missing = append(missing, fmt.Sprintf("%s(status=%s,placement=%s,grantSlot=%d,execSlot=%d)", id, rec.Status, rec.PlacementState, rec.GrantSlot, rec.ExecutionSlot))
				} else {
					missing = append(missing, fmt.Sprintf("%s(err=%v)", id, gErr))
				}
			}
			t.Fatalf("cycle %d: only %d/%d runs entered RUNNING; missing=%v", cycle, len(enteredByID), cfg.Runs, missing)
		}
		for s := 0; s < cfg.MaxSlots; s++ {
			slotCount := 0
			for _, gotSlot := range enteredByID {
				if gotSlot == s {
					slotCount++
				}
			}
			if slotCount == 0 {
				t.Fatalf("cycle %d: expected active soak runs on slot %d, got 0 (%v)", cycle, s, enteredByID)
			}
		}

		// Restore balanced accepting load across all slots.
		for s := 0; s < cfg.MaxSlots; s++ {
			slotVal := s
			upsertLoad(nodes[s], &slotVal, "accepting", 150)
		}

		// 4. Failover under real distributed load:
		// Cycle 1 uses graceful relinquish(); cycle >= 2 exercises ungraceful
		// lease TTL expiry where standby steals slot 3 before oldWorker3 steps
		// and discovers the stolen lease. In both modes, standby adopts slot 3
		// continue-policy runs cleanly while fail-policy runs finalize FAILED.
		oldWorker3 := nodes[3]
		oldWorker3.srv.leadership.setContendGate(func() bool { return false })
		if cycle == 1 {
			oldWorker3.srv.leadership.relinquish()
		} else {
			setSoakNodeRenewalPaused(oldWorker3.srv, true)
			slot3LeaseName, lErr := storage.ExecutionLeaseNameForSlot(3)
			if lErr != nil {
				setSoakNodeRenewalPaused(oldWorker3.srv, false)
				t.Fatalf("ExecutionLeaseNameForSlot(3): %v", lErr)
			}
			expTx, txErr := pgSQL.BeginTx(ctx, nil)
			if txErr != nil {
				setSoakNodeRenewalPaused(oldWorker3.srv, false)
				t.Fatalf("cycle %d begin expire slot 3 lease tx: %v", cycle, txErr)
			}
			if _, cfgErr := expTx.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); cfgErr != nil {
				_ = expTx.Rollback()
				setSoakNodeRenewalPaused(oldWorker3.srv, false)
				t.Fatalf("cycle %d set slot_aware for expire slot 3 lease: %v", cycle, cfgErr)
			}
			res, expErr := expTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - interval '1 second' WHERE name = $1`, slot3LeaseName)
			if expErr != nil {
				_ = expTx.Rollback()
				setSoakNodeRenewalPaused(oldWorker3.srv, false)
				t.Fatalf("cycle %d expire slot 3 lease in SQL: %v", cycle, expErr)
			}
			if n, rErr := res.RowsAffected(); rErr != nil || n != 1 {
				_ = expTx.Rollback()
				setSoakNodeRenewalPaused(oldWorker3.srv, false)
				t.Fatalf("cycle %d expire slot 3 lease rowsAffected = (%d, %v), want 1", cycle, n, rErr)
			}
			if cErr := expTx.Commit(); cErr != nil {
				setSoakNodeRenewalPaused(oldWorker3.srv, false)
				t.Fatalf("cycle %d commit expire slot 3 lease tx: %v", cycle, cErr)
			}
		}
		gens[3].clock.Advance(16 * time.Second)
		standby.srv.leadership.setContendGate(nil)
		acquireAndAwaitSoakSlot(t, standby, 3)
		if cycle >= 2 {
			oldWorker3.srv.leadership.tick()
			oldWorker3.srv.leadership.mu.Lock()
			oldWorker3.srv.leadership.waitLeadershipCleanupLocked(true)
			if !oldWorker3.srv.leadership.leader.Load() && oldWorker3.srv.leadership.pendingLoss == 0 && oldWorker3.srv.leadership.pendingReleases == 0 {
				oldWorker3.srv.leadership.setTargetSlotLocked(0)
			}
			oldWorker3.srv.leadership.mu.Unlock()
			setSoakNodeRenewalPaused(oldWorker3.srv, false)
		}
		slot3Val := 3
		upsertLoad(standby, &slot3Val, "accepting", 150)
		nodes[3] = standby
		standby = oldWorker3
		nodes[totalNodes-1] = standby
		upsertLoad(standby, nil, "standby", 10)

		failDeadline := time.Now().Add(25 * time.Second)
		for _, id := range runIDs {
			slot := enteredByID[id]
			policy := runPolicies[id]
			if slot == 3 {
				if policy == "fail" {
					for time.Now().Before(failDeadline) {
						rec, gErr := stores[0].GetTest(id)
						if gErr == nil && rec != nil && rec.Status == "FAILED" {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
					rec, gErr := stores[0].GetTest(id)
					if gErr != nil || rec == nil || rec.Status != "FAILED" || rec.ExecutionSlot != 3 {
						t.Fatalf("slot 3 fail-policy run %s after worker failover = (%+v, err=%v), want FAILED on slot 3", id, rec, gErr)
					}
				} else {
					for time.Now().Before(failDeadline) {
						mt, ok := nodes[3].srv.runner.GetTest(id)
						if ok && mt != nil && mt.Status == "RUNNING" {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
					rec, gErr := stores[0].GetTest(id)
					if gErr != nil || rec == nil || rec.Status != "RUNNING" || rec.ExecutionSlot != 3 {
						t.Fatalf("slot 3 continue-policy run %s after worker failover = (%+v, err=%v), want adopted RUNNING on slot 3", id, rec, gErr)
					}
				}
				continue
			}
			rec, gErr := stores[0].GetTest(id)
			if gErr != nil || rec == nil || rec.Status != "RUNNING" || rec.ExecutionSlot != slot {
				t.Fatalf("worker failover disturbed run %s (policy=%s) on slot %d: rec=%+v err=%v", id, policy, slot, rec, gErr)
			}
		}

		// Primary failover: old primary relinquishes slot 0 -> advance gen 0 clock ->
		// current standby takes slot 0 and adopts slot-0 continue-policy runs cleanly.
		oldPrimary := nodes[0]
		oldPrimary.srv.leadership.setContendGate(func() bool { return false })
		oldPrimary.srv.leadership.relinquish()
		gens[0].clock.Advance(16 * time.Second)
		standby.srv.leadership.setContendGate(nil)
		acquireAndAwaitSoakSlot(t, standby, 0)
		slot0Val := 0
		upsertLoad(standby, &slot0Val, "accepting", 150)
		nodes[0] = standby
		primary = standby
		standby = oldPrimary
		nodes[totalNodes-1] = standby
		upsertLoad(standby, nil, "standby", 10)

		failDeadline = time.Now().Add(25 * time.Second)
		for _, id := range runIDs {
			slot := enteredByID[id]
			policy := runPolicies[id]
			if slot == 0 || slot == 3 {
				if policy == "fail" {
					for time.Now().Before(failDeadline) {
						rec, gErr := stores[0].GetTest(id)
						if gErr == nil && rec != nil && rec.Status == "FAILED" {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
					rec, gErr := stores[0].GetTest(id)
					if gErr != nil || rec == nil || rec.Status != "FAILED" || rec.ExecutionSlot != slot {
						t.Fatalf("slot %d fail-policy run %s after failover = (%+v, err=%v), want FAILED", slot, id, rec, gErr)
					}
				} else {
					for time.Now().Before(failDeadline) {
						mt, ok := nodes[slot].srv.runner.GetTest(id)
						if ok && mt != nil && mt.Status == "RUNNING" {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
					rec, gErr := stores[0].GetTest(id)
					if gErr != nil || rec == nil || rec.Status != "RUNNING" || rec.ExecutionSlot != slot {
						t.Fatalf("slot %d continue-policy run %s after failover = (%+v, err=%v), want adopted RUNNING", slot, id, rec, gErr)
					}
				}
				continue
			}
			rec, gErr := stores[0].GetTest(id)
			if gErr != nil || rec == nil || rec.Status != "RUNNING" || rec.ExecutionSlot != slot {
				t.Fatalf("primary failover disturbed run %s (policy=%s) on slot %d: rec=%+v err=%v", id, policy, slot, rec, gErr)
			}
		}

		// 5. Stop all remaining active runs via HTTP (verifying 1-hop owner forwarding on slots 1..7),
		// wait for clean termination + archive finalization, and close all 100 debug sessions via HTTP.
		refreshActiveSlotsForRouting(150)
		if err := primary.srv.runner.reloadStoredTests(); err != nil {
			t.Fatalf("reloadStoredTests(new primary): %v", err)
		}
		fanOutPostWith503Retry := func(paths []string, allowStatus func(int) bool) {
			results := make([]soakHTTPResult, len(paths))
			sem := make(chan struct{}, 4)
			var wg sync.WaitGroup
			baseURL := primary.http.URL
			for i, p := range paths {
				wg.Add(1)
				go func(idx int, path string) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					code, raw, rErr := doSoakJSONRequest(soakClient, http.MethodPost, baseURL+path, nil)
					results[idx] = soakHTTPResult{code: code, raw: raw, err: rErr}
				}(i, p)
			}
			wg.Wait()
			for i, p := range paths {
				res := results[i]
				if res.err != nil || res.code == http.StatusServiceUnavailable {
					deadline := time.Now().Add(20 * time.Second)
					for {
						if res.err == nil && res.code != http.StatusServiceUnavailable {
							break
						}
						if !time.Now().Before(deadline) {
							break
						}
						refreshActiveSlotsForRouting(150)
						time.Sleep(200 * time.Millisecond)
						res.code, res.raw, res.err = doSoakJSONRequest(soakClient, http.MethodPost, baseURL+p, nil)
					}
				}
				if res.err != nil {
					t.Fatalf("POST %s: %v", p, res.err)
				}
				if !allowStatus(res.code) {
					t.Fatalf("POST %s = %d body=%s", p, res.code, string(res.raw))
				}
			}
		}
		stopPaths := make([]string, 0, len(runIDs))
		for _, id := range runIDs {
			rec, _ := stores[0].GetTest(id)
			if rec != nil && !runcontract.TerminalRunStatuses.Contains(rec.Status) {
				stopPaths = append(stopPaths, "/api/v1/tests/"+id+"/stop")
			}
		}
		fanOutPostWith503Retry(stopPaths, func(code int) bool {
			return code == http.StatusOK || code == http.StatusConflict
		})
		termDeadline := time.Now().Add(45 * time.Second)
		for _, id := range runIDs {
			for time.Now().Before(termDeadline) {
				rec, gErr := stores[0].GetTest(id)
				if gErr == nil && rec != nil && runcontract.TerminalRunStatuses.Contains(rec.Status) {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			rec, _ := stores[0].GetTest(id)
			if rec == nil || !runcontract.TerminalRunStatuses.Contains(rec.Status) {
				t.Fatalf("cycle %d: run %s stuck non-terminal after stop: %+v", cycle, id, rec)
			}
		}
		// Wait for asynchronous post-stop archive finalization / collection jobs to drain,
		// advancing the collection retry clock so interrupted/failover intents settle cleanly.
		archDeadline := time.Now().Add(30 * time.Second)
		archClock := time.Now().UTC().Add(2 * time.Minute)
		pendingJobs, pendingIntents := 0, 0
		for time.Now().Before(archDeadline) {
			for _, n := range nodes {
				_ = n.srv.runner.retryRunArchiveCollections(ctx, archClock)
				n.srv.wakeArchiveFinalizationRetry()
			}
			archClock = archClock.Add(2 * time.Minute)
			_ = pgSQL.QueryRowContext(ctx, `SELECT
				(SELECT count(*) FROM archive_finalization_jobs),
				(SELECT count(*) FROM run_archive_collection_intents WHERE resolved = 0 AND exhausted = 0)`).Scan(&pendingJobs, &pendingIntents)
			if pendingJobs == 0 && pendingIntents == 0 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if pendingJobs != 0 || pendingIntents != 0 {
			t.Fatalf("cycle %d: archive work did not drain after stop (archive_finalization_jobs=%d unresolved_collection_intents=%d)", cycle, pendingJobs, pendingIntents)
		}

		sessStopPaths := make([]string, len(activeSessionIDs))
		for i, sid := range activeSessionIDs {
			sessStopPaths[i] = "/api/v1/script-debug/sessions/" + sid + "/stop"
		}
		fanOutPostWith503Retry(sessStopPaths, func(code int) bool {
			return code == http.StatusOK || code == http.StatusGone || code == http.StatusNotFound
		})
		if _, err := primary.srv.sweepDeadSlotReplaySessionLeases(ctx); err != nil {
			t.Fatalf("sweepDeadSlotReplaySessionLeases: %v", err)
		}
		for _, n := range nodes {
			if err := n.srv.runner.reloadStoredTests(); err != nil {
				t.Fatalf("reloadStoredTests(%s): %v", n.srv.controllerID, err)
			}
			_, _ = n.srv.refreshScaleOutStateCache(ctx)
		}

		// 6. Scale-in from MaxSlots back down to DesiredSlots = 1 (draining -> retired -> released).
		prevDesired := cfg.MaxSlots
		retiredStandbys := make(map[string]bool)
		for step := 0; step < cfg.MaxSlots*24; step++ {
			for s := 0; s < prevDesired; s++ {
				if retiredStandbys[nodes[s].srv.controllerID] {
					continue
				}
				if nodes[s].srv.leadership.slot() == s && nodes[s].srv.leadership.IsLeader() {
					slotVal := s
					upsertLoad(nodes[s], &slotVal, "accepting", 50)
				} else {
					upsertLoad(nodes[s], nil, "standby", 10)
				}
			}
			for _, n := range nodes {
				if retiredStandbys[n.srv.controllerID] {
					continue
				}
				if n.srv.leadership.slot() < 0 || !n.srv.leadership.IsLeader() {
					upsertLoad(n, nil, "standby", 10)
				}
			}
			tickClock = tickClock.Add(5 * time.Second)
			st, evalErr := primary.srv.evaluateScaleOutOnce(ctx, tickClock)
			if evalErr != nil {
				t.Fatalf("scale-in eval(step=%d, prevDesired=%d): %v", step, prevDesired, evalErr)
			}
			if st.DesiredSlots > prevDesired {
				t.Fatalf("scale-in step %d increased DesiredSlots from %d to %d: %+v", step, prevDesired, st.DesiredSlots, st)
			}
			prevDesired = st.DesiredSlots
			for _, n := range nodes {
				_, _ = n.srv.refreshScaleOutStateCache(ctx)
				n.srv.maybeReleaseRetiredWorkerSlot()
				if !retiredStandbys[n.srv.controllerID] && (n.srv.leadership.slot() < 0 || !n.srv.leadership.IsLeader()) {
					upsertLoad(n, nil, "standby", 10)
				}
			}
			// Simulate KEDA pod removal once primary designates a retiring standby instance.
			if st.RetiringInstanceID != "" {
				retiredStandbys[st.RetiringInstanceID] = true
				if _, dErr := pgSQL.ExecContext(ctx, `DELETE FROM controller_instances WHERE id = $1`, st.RetiringInstanceID); dErr != nil {
					t.Fatalf("delete retiring standby %s: %v", st.RetiringInstanceID, dErr)
				}
			}
			if st.DesiredSlots == 1 && len(st.DrainingSlots) == 0 && len(st.RetiredSlots) == 0 && st.RetiringInstanceID == "" {
				break
			}
		}

		// Final tick clearing RetiringInstanceID / HeldDesiredReplicas when standbys stabilize.
		tickClock = tickClock.Add(5 * time.Second)
		_, _ = primary.srv.evaluateScaleOutOnce(ctx, tickClock)
		finalState, err := stores[0].GetControllerScaleStateContext(ctx)
		if err != nil {
			t.Fatalf("GetControllerScaleStateContext(final): %v", err)
		}
		if finalState.DesiredSlots != 1 || len(finalState.DrainingSlots) != 0 || len(finalState.RetiredSlots) != 0 {
			t.Fatalf("cycle %d final scale_state not back to 1 clean slot: %+v", cycle, finalState)
		}
		for s := 1; s < cfg.MaxSlots; s++ {
			emptiness, eErr := stores[0].CheckWorkerSlotEmptinessContext(ctx, s)
			if eErr != nil || !emptiness.WorkEmpty() || emptiness.LiveLease {
				t.Fatalf("cycle %d worker slot %d leaked state: %+v err=%v", cycle, s, emptiness, eErr)
			}
		}
	}

	// Hard D5 Exit Invariants across PostgreSQL metadata + generator lineage tracker:
	claimMu.Lock()
	errs := append([]error(nil), claimErrs...)
	claimMu.Unlock()
	if len(errs) > 0 {
		t.Fatalf("generator lineage claim violations: %v", errs)
	}
	if snap := lineage.Snapshot(); len(snap) < cfg.MaxSlots {
		t.Fatalf("expected lineage claims across all %d slots, got %d (%+v)", cfg.MaxSlots, len(snap), snap)
	}
	for table, query := range map[string]string{
		"open_tests":                `SELECT count(*) FROM tests WHERE status NOT IN ('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED') OR placement_state IN ('granted','in_window')`,
		"test_quota_reservations":   `SELECT count(*) FROM test_quota_reservations`,
		"pod_capacity_reservations": `SELECT count(*) FROM pod_capacity_reservations`,
		"replay_session_leases":     `SELECT count(*) FROM replay_session_leases WHERE state = 'active' AND expires_at > clock_timestamp()`,
		"archive_finalization_jobs": `SELECT count(*) FROM archive_finalization_jobs`,
		"open_archive_collection":   `SELECT count(*) FROM run_archive_collection_intents WHERE resolved = 0 AND exhausted = 0`,
		"non_slot0_active_leases":   `SELECT count(*) FROM scheduler_leases WHERE name LIKE 'controller-execution-slot-%' AND owner_id <> '' AND expires_at > clock_timestamp()`,
	} {
		var count int
		if err := pgSQL.QueryRowContext(ctx, query).Scan(&count); err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("D5 soak exit invariant %s = %d, want 0", table, count)
		}
	}
}
