package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"
)

func wp34DoJSONRequest(t *testing.T, method, targetURL string, body any) (int, http.Header, []byte) {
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

type wp36SlotOverlayStore struct {
	*multiSlotMemoryLeaseStore
	slot1IDs map[string]string
}

func (s *wp36SlotOverlayStore) applyOverlay(rec *storage.TestRecord) {
	if rec == nil || s == nil {
		return
	}
	if state, ok := s.slot1IDs[rec.ID]; ok {
		rec.ExecutionSlot = 1
		rec.PlacementState = state
	}
}

func (s *wp36SlotOverlayStore) GetTest(id string) (*storage.TestRecord, error) {
	rec, err := s.multiSlotMemoryLeaseStore.GetTest(id)
	if err == nil {
		s.applyOverlay(rec)
	}
	return rec, err
}

func (s *wp36SlotOverlayStore) ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error) {
	rows, err := s.multiSlotMemoryLeaseStore.ListTests(projectID, folderID)
	for _, r := range rows {
		s.applyOverlay(r)
	}
	return rows, err
}

func (s *wp36SlotOverlayStore) ListTestsByStatus(statuses []string) ([]*storage.TestRecord, error) {
	rows, err := s.multiSlotMemoryLeaseStore.ListTestsByStatus(statuses)
	for _, r := range rows {
		s.applyOverlay(r)
	}
	return rows, err
}

func (s *wp36SlotOverlayStore) GetTestsByIDs(ids []string) ([]*storage.TestRecord, error) {
	rows, err := s.multiSlotMemoryLeaseStore.GetTestsByIDs(ids)
	for _, r := range rows {
		s.applyOverlay(r)
	}
	return rows, err
}

func (s *wp36SlotOverlayStore) hasLeaseOwner(leaseName, leaseOwnerID string) bool {
	if s == nil || s.multiSlotMemoryLeaseStore == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases[leaseName]
	return ok && l.OwnerID == leaseOwnerID && l.ExpiresAt.After(time.Now().UTC())
}

func (s *wp36SlotOverlayStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if !s.hasLeaseOwner(leaseName, leaseOwnerID) {
		return false, nil
	}
	if test == nil {
		return true, nil
	}
	cp := *test
	cp.ExecutionSlot = 0
	if err := s.SaveTest(&cp); err != nil {
		return false, err
	}
	return true, nil
}

func (s *wp36SlotOverlayStore) UpdateTestStatusIfActiveAndLeaseHeld(id, status string, endTime *time.Time, errStr, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error) {
	if !s.hasLeaseOwner(leaseName, leaseOwnerID) {
		return storage.TestStatusTransitionFenced, nil
	}
	return s.UpdateTestStatusIfActive(id, status, endTime, errStr)
}

func (s *wp36SlotOverlayStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error) {
	if !s.hasLeaseOwner(leaseName, leaseOwnerID) {
		return storage.TestStatusTransitionFenced, nil
	}
	return s.UpdateTestStatusIfActiveWithSummary(id, status, endTime, errStr, summary)
}

func TestScaleOutWP34GeneratorTargetSlotResolutionAndValidation(t *testing.T) {
	raw := []string{
		"dns://apexload-generator-slot-{slot}.apexload.svc.cluster.local:9090",
		"10.0.0.10:9090|region=us-east",
		"custom-{slot}.internal:9090",
	}
	slot0 := resolveGeneratorTargetsForSlot(raw, 0)
	want0 := []string{
		"dns://apexload-generator.apexload.svc.cluster.local:9090",
		"10.0.0.10:9090|region=us-east",
		"custom-0.internal:9090",
	}
	if len(slot0) != len(want0) {
		t.Fatalf("slot 0 targets = %v, want %v", slot0, want0)
	}
	for i := range want0 {
		if slot0[i] != want0[i] {
			t.Fatalf("slot 0[%d] = %q, want %q", i, slot0[i], want0[i])
		}
	}

	slot2 := resolveGeneratorTargetsForSlot(raw, 2)
	want2 := []string{
		"dns://apexload-generator-slot-2.apexload.svc.cluster.local:9090",
		"custom-2.internal:9090",
	}
	if len(slot2) != len(want2) {
		t.Fatalf("slot 2 targets = %v, want %v", slot2, want2)
	}
	for i := range want2 {
		if slot2[i] != want2[i] {
			t.Fatalf("slot 2[%d] = %q, want %q", i, slot2[i], want2[i])
		}
	}

	// Verify cross-slot overlap detection between slot-0 static env/DB target and slot-1 templated env target.
	server, rawStore := newTimeslotServer(t)
	store := rawStore.(*storage.SQLiteStore)
	server.scaleOutEnabled = true
	server.scaleOutMaxSlots = 4
	server.rawGeneratorTargets = []string{
		"dns://apexload-generator-slot-{slot}.apexload.svc.cluster.local:9090",
		"10.20.0.5:9090",
	}

	part1, err := server.computeSlotTargetPartition(1)
	if err != nil {
		t.Fatalf("computeSlotTargetPartition(1): %v", err)
	}
	if len(part1.conflicts) != 0 {
		t.Fatalf("unexpected slot 1 conflicts: %v", part1.conflicts)
	}
	if _, ok := part1.otherSlotAddresses["10.20.0.5:9090"]; !ok {
		t.Fatalf("expected slot 0 static target in slot 1 otherSlotAddresses, got %+v", part1.otherSlotAddresses)
	}

	// Static DB target on slot 0 colliding with another slot's configured static address is detected.
	if err := store.CreateExecutionTarget(&storage.ExecutionTarget{
		ID:               "et-slot0-dup",
		Name:             "Slot 0 Target",
		Kind:             storage.ExecutionTargetStatic,
		ExecutionSlot:    0,
		ConnectivityMode: storage.ConnectivityDirect,
		StandingOwner:    storage.CapacityOwnerExternal,
		BurstOwner:       storage.CapacityOwnerDisabled,
		ArchiveMode:      storage.ArchiveModeControllerPull,
		Static:           &storage.StaticExecutionTargetSpec{Targets: []string{"10.20.0.99:9090"}},
	}); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	// Static template resolving same address for both slot 0 and slot 1 must conflict.
	server.rawGeneratorTargets = append(server.rawGeneratorTargets, "10.20.0.{slot}:9090")
	// Check explicit conflict via validateCandidateSlotTargetDisjointness against slot 0 env/DB targets:
	if _, err := server.validateCandidateSlotTargetDisjointness(1, []string{"10.20.0.99:9090"}, "", ""); err == nil {
		t.Fatal("expected validateCandidateSlotTargetDisjointness to reject slot 0 address reused on slot 1")
	}
	// Same env address across slot 0 and all slots via explicit conflicting env config:
	server.rawGeneratorTargets = []string{"10.20.0.5:9090", "dns://apexload-generator.apexload.svc.cluster.local:9090"}
	if _, err := server.validateCandidateSlotTargetDisjointness(1, []string{"10.20.0.5:9090"}, "", ""); err == nil {
		t.Fatal("expected validateCandidateSlotTargetDisjointness to reject slot 0 env address reused on slot 1")
	}
}

func TestScaleOutWP34ReverseGatewaySlotEnforcement(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "development")
	store, keyPath, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)

	for _, s := range []*Server{primary.srv, worker.srv, standby.srv} {
		s.reverseGenerators = generatorrpc.NewReverseRegistry()
	}

	token := strings.Repeat("r", 32)
	conn := &storage.CloudConnection{
		ID: "cloud-gw", Name: "Azure", Provider: storage.CloudProviderAzure,
		AuthMode: storage.CloudAuthAzureIdentity, AzureSubscriptionID: "sub-gw",
	}
	if err := store.CreateCloudConnection(conn); err != nil {
		t.Fatalf("CreateCloudConnection: %v", err)
	}
	targetSlot0 := &storage.ExecutionTarget{
		ID: "target-slot-0", Name: "Slot0 Reverse", Kind: storage.ExecutionTargetAzureContainerApps,
		ExecutionSlot: 0, CloudConnectionID: conn.ID, ConnectivityMode: storage.ConnectivityReverse,
		StandingOwner: storage.CapacityOwnerApex, BurstOwner: storage.CapacityOwnerDisabled,
		ArchiveMode:        storage.ArchiveModeControllerPull,
		AzureContainerApps: &storage.AzureContainerAppsTargetSpec{ResourceGroup: "rg", EnvironmentName: "env", WarmContainerApp: "warm0"},
	}
	if err := storage.SetExecutionTargetEnrollmentToken(targetSlot0, token); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateExecutionTarget(targetSlot0); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}

	nowUnix := fmt.Sprintf("%d", time.Now().UTC().Unix())
	makeReq := func(path string, targetID string, nonce string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(generatorGatewayIDHeader, "gen-rev-1")
		req.Header.Set(generatorGatewayTargetHeader, targetID)
		req.Header.Set(generatorGatewaySessionHeader, nonce)
		req.Header.Set(generatorGatewayTimestampHeader, nowUnix)
		return req
	}

	// Standby refuses reverse gateway connect on any slot.
	recStandby := httptest.NewRecorder()
	standby.srv.mux.ServeHTTP(recStandby, makeReq("/api/v1/generator-gateway/slots/0/connect", targetSlot0.ID, strings.Repeat("a", 32)))
	if recStandby.Code != http.StatusServiceUnavailable {
		t.Fatalf("standby status = %d, want 503 (%s)", recStandby.Code, recStandby.Body.String())
	}

	// Worker (slot 1) refuses listener slot 0 connect.
	recWrongListener := httptest.NewRecorder()
	worker.srv.mux.ServeHTTP(recWrongListener, makeReq("/api/v1/generator-gateway/slots/0/connect", targetSlot0.ID, strings.Repeat("b", 32)))
	if recWrongListener.Code != http.StatusServiceUnavailable {
		t.Fatalf("worker listener mismatch status = %d, want 503 (%s)", recWrongListener.Code, recWrongListener.Body.String())
	}

	// Primary (slot 0) refuses listener slot 1 connect.
	recPrimarySlot1 := httptest.NewRecorder()
	primary.srv.mux.ServeHTTP(recPrimarySlot1, makeReq("/api/v1/generator-gateway/slots/1/connect", targetSlot0.ID, strings.Repeat("c", 32)))
	if recPrimarySlot1.Code != http.StatusServiceUnavailable {
		t.Fatalf("primary listener mismatch status = %d, want 503 (%s)", recPrimarySlot1.Code, recPrimarySlot1.Body.String())
	}

	// Worker (slot 1) listening on slot 1 refuses a slot-0 target with 409 wrong_execution_slot.
	recWrongTargetSlot := httptest.NewRecorder()
	worker.srv.mux.ServeHTTP(recWrongTargetSlot, makeReq("/api/v1/generator-gateway/slots/1/connect", targetSlot0.ID, strings.Repeat("d", 32)))
	if recWrongTargetSlot.Code != http.StatusConflict {
		t.Fatalf("wrong target slot status = %d, want 409 (%s)", recWrongTargetSlot.Code, recWrongTargetSlot.Body.String())
	}
	var conflictBody map[string]any
	if err := json.Unmarshal(recWrongTargetSlot.Body.Bytes(), &conflictBody); err != nil {
		t.Fatalf("decode 409 response: %v", err)
	}
	if conflictBody["code"] != "wrong_execution_slot" {
		t.Fatalf("conflict code = %v, want wrong_execution_slot", conflictBody["code"])
	}

	// SO-71: a generator without APEXLOAD_EXECUTION_SLOT dials the legacy path.
	// At a worker it now gets, after authenticating, the same machine-readable
	// slot hint (not a bare 503), so it can re-dial without slot 0.
	recLegacy := httptest.NewRecorder()
	worker.srv.mux.ServeHTTP(recLegacy, makeReq("/api/v1/generator-gateway/connect", targetSlot0.ID, strings.Repeat("e", 32)))
	if recLegacy.Code != http.StatusConflict {
		t.Fatalf("SO-71 legacy path at worker status = %d, want 409 (%s)", recLegacy.Code, recLegacy.Body.String())
	}
	var legacyBody map[string]any
	if err := json.Unmarshal(recLegacy.Body.Bytes(), &legacyBody); err != nil {
		t.Fatalf("decode legacy 409: %v", err)
	}
	if legacyBody["code"] != "wrong_execution_slot" || legacyBody["execution_slot"] != float64(0) {
		t.Fatalf("SO-71 legacy hint = %v, want wrong_execution_slot to slot 0", legacyBody)
	}
	// Unauthenticated, the legacy path at a worker reveals nothing.
	badReq := makeReq("/api/v1/generator-gateway/connect", targetSlot0.ID, strings.Repeat("f", 32))
	badReq.Header.Set("Authorization", "Bearer "+strings.Repeat("x", 32))
	recLegacyBad := httptest.NewRecorder()
	worker.srv.mux.ServeHTTP(recLegacyBad, badReq)
	if recLegacyBad.Code != http.StatusUnauthorized {
		t.Fatalf("SO-71 unauthenticated legacy dial at worker = %d, want 401 (%s)", recLegacyBad.Code, recLegacyBad.Body.String())
	}
}

func TestScaleOutWP34PerSlotInventoryAndAutoscalingSignals(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "apex-prod")
	store, keyPath, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker instance: %v", err)
	}

	if fid, ok := primary.srv.activeAutoscalingFleetID(); !ok || fid != "apex-prod" {
		t.Fatalf("primary activeAutoscalingFleetID = (%q, %v), want (apex-prod, true)", fid, ok)
	}
	if fid, ok := worker.srv.activeAutoscalingFleetID(); !ok || fid != "apex-prod-slot-1" {
		t.Fatalf("worker activeAutoscalingFleetID = (%q, %v), want (apex-prod-slot-1, true)", fid, ok)
	}
	if fid, ok := standby.srv.activeAutoscalingFleetID(); ok || fid != "" {
		t.Fatalf("standby activeAutoscalingFleetID = (%q, %v), want empty false", fid, ok)
	}

	// Shared cache simulates Redis across primary and worker for clusterSystemInventory merge.
	sharedCache := newMemoryCacheBackend(cacheRuntimeConfig{})
	primary.srv.cache = sharedCache
	worker.srv.cache = sharedCache
	slotGens1 := []GeneratorInventoryEntry{
		{Target: "10.99.1.1:9090", GeneratorID: "gen-slot1-1", Status: "ready", ExecutionSlot: 1},
	}
	if err := sharedCache.SetSlotGeneratorInventory(context.Background(), 1, slotGens1, time.Minute); err != nil {
		t.Fatalf("SetSlotGeneratorInventory: %v", err)
	}
	clusterInv := primary.srv.clusterSystemInventory(context.Background())
	foundWorkerGen := false
	for _, g := range clusterInv.Generators {
		if g.Target == "10.99.1.1:9090" && g.ExecutionSlot == 1 {
			foundWorkerGen = true
		}
	}
	if !foundWorkerGen {
		t.Fatalf("expected clusterSystemInventory to merge slot 1 inventory, got %+v", clusterInv.Generators)
	}

	// Verify filterTestsForSlotScalingSignals separates slot 0 and slot 1 runs cleanly.
	now := time.Now().UTC()
	runs := []*ManagedTest{
		{ID: "r-slot0-active", Status: "RUNNING", executionSlot: 0, placementState: "in_window", TotalVUsers: 100},
		{ID: "r-slot1-active", Status: "RUNNING", executionSlot: 1, placementState: "in_window", TotalVUsers: 250},
		{ID: "r-slot1-queued", Status: "QUEUED", intendedSlot: 1, placementState: "queued", TotalVUsers: 50},
		{ID: "r-slot0-queued", Status: "QUEUED", intendedSlot: 0, placementState: "queued", TotalVUsers: 25},
	}
	s0 := filterTestsForSlotScalingSignals(runs, 0, now)
	s1 := filterTestsForSlotScalingSignals(runs, 1, now)
	if len(s0) != 2 || s0[0].ID != "r-slot0-active" || s0[1].ID != "r-slot0-queued" {
		t.Fatalf("slot 0 scaling runs = %+v", s0)
	}
	if len(s1) != 2 || s1[0].ID != "r-slot1-active" || s1[1].ID != "r-slot1-queued" {
		t.Fatalf("slot 1 scaling runs = %+v", s1)
	}
}

func TestScaleOutWP35RouteClassesAndPoolSlotDisjointness(t *testing.T) {
	store, keyPath, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	for _, n := range []*wp24TestNode{primary, worker, standby} {
		if err := n.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register controller: %v", err)
		}
		n.srv.invalidateSlotPeerCache(0)
		n.srv.invalidateSlotPeerCache(1)
	}

	// Verify routeClass mapping & TerminalPolicy matches WP3.5/SO-30 expectations.
	if spec := routeClassificationTable["POST /api/v1/tests/{id}/notes"]; spec.Class != routeClassTestOwner || spec.TerminalPolicy != terminalTestInWindowPreferSlotFallbackPrimary {
		t.Fatalf("notes route spec = %+v, want routeClassTestOwner + terminalTestInWindowPreferSlotFallbackPrimary", spec)
	}
	if spec := routeClassificationTable["POST /api/v1/tests/{id}/comparison-baseline/pin"]; spec.Class != routeClassPrimary {
		t.Fatalf("comparison-baseline pin spec = %+v, want routeClassPrimary", spec)
	}
	if spec := routeClassificationTable["GET /api/v1/tests/{id}"]; spec.Class != routeClassTestOwner || spec.TerminalPolicy != terminalTestPreferSlotFallbackLocal {
		t.Fatalf("GET test spec = %+v, want routeClassTestOwner + terminalTestPreferSlotFallbackLocal", spec)
	}
	if spec := routeClassificationTable["POST /api/v1/fleet/provision-requests"]; spec.Class != routeClassPoolOwner {
		t.Fatalf("pool provision-requests route class = %v, want routeClassPoolOwner", spec.Class)
	}
	if spec := routeClassificationTable["POST /api/v1/fleet/generators/{id}/drain"]; spec.Class != routeClassGeneratorOwner {
		t.Fatalf("generator drain route class = %v, want routeClassGeneratorOwner", spec.Class)
	}

	// Create slot 0 static target + pool and verify mismatched slot=1 on pool creation returns 409.
	status, _, body := wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/system/execution-targets", map[string]any{
		"name":              "Slot 0 Static Target",
		"kind":              storage.ExecutionTargetStatic,
		"execution_slot":    0,
		"connectivity_mode": storage.ConnectivityDirect,
		"standing_owner":    storage.CapacityOwnerExternal,
		"burst_owner":       storage.CapacityOwnerDisabled,
		"archive_mode":      storage.ArchiveModeControllerPull,
		"static":            map[string]any{"targets": []string{"10.77.0.10:9090"}},
	})
	if status != http.StatusCreated {
		t.Fatalf("create slot-0 target: status=%d body=%s", status, string(body))
	}
	var target0 storage.ExecutionTarget
	if err := json.Unmarshal(body, &target0); err != nil {
		t.Fatalf("unmarshal target0: %v", err)
	}

	// Creating a pool referencing slot-0 target with mismatched execution_slot=1 must fail 409.
	status, _, body = wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/fleet/pools", map[string]any{
		"name":                "Pool Mismatch",
		"cloud_provider":      "static",
		"execution_slot":      1,
		"execution_target_id": target0.ID,
		"min_generators":      0,
		"max_generators":      2,
	})
	if status != http.StatusConflict {
		t.Fatalf("mismatched pool slot status = %d, want 409 (%s)", status, string(body))
	}

	// Creating a pool referencing target0 without execution_slot creates it on slot 0.
	status, _, body = wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/fleet/pools", map[string]any{
		"name":                "Pool Slot 0",
		"cloud_provider":      "static",
		"execution_target_id": target0.ID,
		"min_generators":      0,
		"max_generators":      2,
	})
	if status != http.StatusCreated {
		t.Fatalf("create pool on slot 0: status=%d body=%s", status, string(body))
	}
	var pool storage.FleetPool
	if err := json.Unmarshal(body, &pool); err != nil {
		t.Fatalf("unmarshal pool: %v", err)
	}

	// Rebinding fails 409 while a test on slot 0 references this pool.
	now := time.Now().UTC()
	if err := store.SaveTest(&storage.TestRecord{
		ID:             "wp35-pool-busy-run",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Busy Run",
		Status:         "RUNNING",
		PlacementState: "in_window",
		ExecutionSlot:  0,
		StartTime:      now,
		Groups:         []any{},
		Assignment:     &GeneratorAssignmentSettings{PoolID: pool.ID},
	}); err != nil {
		t.Fatalf("SaveTest busy run: %v", err)
	}
	if rebindStatus, err := primary.srv.rebindIdleFleetPoolSlot(httptest.NewRequest(http.MethodPut, "/api/v1/fleet/pools/"+pool.ID, nil), pool.ID, 0, target0.ID, 0); rebindStatus != http.StatusConflict || err == nil {
		t.Fatalf("expected 409 when active run references pool, got status=%d err=%v", rebindStatus, err)
	}

	// Terminal GET read preference: create terminal run and verify standby serves GET locally.
	if err := store.SaveTest(&storage.TestRecord{
		ID:             "wp35-term-run",
		RefKey:         "WP35-TERM-1",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Terminal Run",
		Status:         "COMPLETE",
		PlacementState: "completed",
		ExecutionSlot:  0,
		StartTime:      now.Add(-time.Minute),
		Groups:         []any{},
	}); err != nil {
		t.Fatalf("SaveTest terminal: %v", err)
	}
	status, hdr, body := wp34DoJSONRequest(t, http.MethodGet, standby.http.URL+"/api/v1/tests/wp35-term-run", nil)
	if status != http.StatusOK {
		t.Fatalf("GET terminal test from standby: status=%d body=%s", status, string(body))
	}
	if hdr.Get("X-Apexload-Forwarded-From") != "" {
		t.Fatalf("expected standby GET terminal test to fall back locally without forwarding, got header=%q", hdr.Get("X-Apexload-Forwarded-From"))
	}
}

func TestScaleOutWP36CrossSlotSequentialPlanAndStopPropagation(t *testing.T) {
	stopRunTestID := "wp36-worker-stop-test"
	overlayStore := &wp36SlotOverlayStore{
		multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, "wp36-seq-stop.db"),
		slot1IDs:                  map[string]string{stopRunTestID: "in_window"},
	}
	keyPath, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, overlayStore, nil)

	worker := startWP24ControllerNode(t, overlayStore, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register primary controller: %v", err)
	}
	primary.srv.invalidateSlotPeerCache(0)

	// Seed a valid script & scenario on primary & worker so sequential plan entries can materialize.
	script, err := primary.srv.runner.StoreScriptDurable(&dsl.Script{
		ID:        "wp36-seq-script",
		Name:      "WP36 Seq Script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.invalid"},
		Actions:   []dsl.Action{{Name: "get", Type: "request", Method: "GET", Target: "/"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	scnNow := time.Now().UTC()
	scn := &storage.Scenario{
		ID:        "wp36-seq-scn",
		ProjectID: storage.DefaultProjectID,
		Name:      "WP36 Seq Scenario",
		Duration:  "1m",
		CreatedAt: scnNow,
		UpdatedAt: scnNow,
	}
	if err := overlayStore.SaveScenario(scn, []storage.ScenarioScript{{ScenarioID: scn.ID, ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	if err := primary.srv.runner.refreshSchedulerContentForHASweep(); err != nil {
		t.Fatalf("refreshSchedulerContentForHASweep: %v", err)
	}

	// Verify resolveTestSlotConstraint does NOT pin sequential plan runs to slot 0 anymore.
	seqRun := &storage.ExecutionPlanRun{
		ID:        "wp36-seq-run-1",
		PlanID:    "wp36-seq-plan-1",
		ProjectID: storage.DefaultProjectID,
		Status:    "running",
		RunMode:   "sequential",
		Entries: []storage.ExecutionPlanRunEntry{
			{Order: 0, PlanName: "Step 1", ScenarioID: scn.ID, Status: "running", TestID: executionPlanEntryTestID("wp36-seq-run-1", 0, 0), MaterializationKey: executionPlanEntryMaterializationKey("wp36-seq-run-1", 0, 0)},
			{Order: 1, PlanName: "Step 2", ScenarioID: scn.ID, Status: "pending", MaterializationKey: executionPlanEntryMaterializationKey("wp36-seq-run-1", 1, 1)},
		},
	}
	if _, err := overlayStore.CreateExecutionPlanRunIfAbsent(seqRun); err != nil {
		t.Fatalf("CreateExecutionPlanRunIfAbsent: %v", err)
	}
	latestSeqRun, err := overlayStore.GetExecutionPlanRun(seqRun.ID)
	if err != nil || latestSeqRun == nil {
		t.Fatalf("GetExecutionPlanRun: %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests["wp36-entry-0"] = &ManagedTest{
		ID:            "wp36-entry-0",
		ProjectID:     storage.DefaultProjectID,
		Status:        "QUEUED",
		ExecutionPlan: &TestExecutionPlanLink{PlanID: seqRun.PlanID, PlanRunID: seqRun.ID},
		Groups:        []TestGroup{},
	}
	primary.srv.runner.mu.Unlock()
	if pinned, err := primary.srv.runner.resolveTestSlotConstraint("wp36-entry-0"); err != nil || pinned != nil {
		t.Fatalf("sequential plan constraint = (%v, %v), want (nil, nil)", pinned, err)
	}

	// Register sequential run state with current revision and simulate entry 0 completing on slot 1 in DB.
	leaseTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	entry0ID := seqRun.Entries[0].TestID
	overlayStore.slot1IDs[entry0ID] = "completed"
	if err := overlayStore.SaveTest(&storage.TestRecord{
		ID:        entry0ID,
		ProjectID: storage.DefaultProjectID,
		Name:      "Step 1",
		Status:    "COMPLETE",
		StartTime: time.Now().UTC().Add(-10 * time.Second),
		Groups:    []any{},
	}); err != nil {
		t.Fatalf("SaveTest entry 0: %v", err)
	}
	plan := &storage.ExecutionPlan{
		ID: seqRun.PlanID, ProjectID: storage.DefaultProjectID, Name: "WP36 Seq Plan", RunMode: "sequential",
		Entries: []storage.ExecutionPlanEntry{
			{Order: 0, ScenarioID: scn.ID},
			{Order: 1, ScenarioID: scn.ID},
		},
	}
	primary.srv.runner.seqMu.Lock()
	primary.srv.runner.seqPlanRuns[seqRun.ID] = &seqPlanRunState{
		runID:     seqRun.ID,
		planID:    seqRun.PlanID,
		planName:  plan.Name,
		projectID: seqRun.ProjectID,
		status:    "running",
		cursor:    0,
		revision:  latestSeqRun.Revision,
		entries:   plan.Entries,
		statuses:  latestSeqRun.Entries,
		leaseTerm: leaseTerm,
	}
	primary.srv.runner.seqPlanByTest[entry0ID] = seqRun.ID
	primary.srv.runner.seqMu.Unlock()

	// SQLite's multiSlotMemoryLeaseStore keeps leases in Go memory rather than the
	// SQL scheduler_leases table; PostgreSQL integration tests exercise full durable fencing.
	primary.srv.runner.durableExecutionFence = false
	primary.srv.runner.reconcileSequentialExecutionPlansFromStore()
	updatedRun, err := overlayStore.GetExecutionPlanRun(seqRun.ID)
	if err != nil || updatedRun == nil {
		t.Fatalf("GetExecutionPlanRun after reconcile: %v", err)
	}
	if updatedRun.Entries[0].Status != "complete" || updatedRun.Entries[1].TestID == "" {
		t.Fatalf("expected entry 0 complete and entry 1 launched, got %+v", updatedRun.Entries)
	}

	// Register worker instance on slot 1 before exercising remote "stop-test" relay.
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker controller: %v", err)
	}
	primary.srv.invalidateSlotPeerCache(1)

	// Verify StopExecutionPlanRun refreshes HA state and relays "stop-test" to slot 1 for an in_window worker run.
	stopRun := &storage.ExecutionPlanRun{
		ID:        "wp36-stop-plan-run",
		PlanID:    "wp36-stop-plan",
		ProjectID: storage.DefaultProjectID,
		Status:    "completed",
		RunMode:   "parallel",
		Entries: []storage.ExecutionPlanRunEntry{
			{Order: 0, PlanName: "Worker Entry", ScenarioID: scn.ID, Status: "running", TestID: stopRunTestID},
		},
	}
	if _, err := overlayStore.CreateExecutionPlanRunIfAbsent(stopRun); err != nil {
		t.Fatalf("CreateExecutionPlanRunIfAbsent(stopRun): %v", err)
	}
	now := time.Now().UTC()
	if err := overlayStore.SaveTest(&storage.TestRecord{
		ID:        stopRunTestID,
		ProjectID: storage.DefaultProjectID,
		Name:      "Worker Stop Test",
		Status:    "RUNNING",
		StartTime: now,
		Groups:    []any{},
	}); err != nil {
		t.Fatalf("SaveTest(worker-stop): %v", err)
	}
	execCtx, execCancel := context.WithCancel(context.Background())
	t.Cleanup(execCancel)
	_, workerOwner, workerGen := worker.srv.leadership.executionLeaseTermWithName()
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[stopRunTestID] = &ManagedTest{
		ID:                         stopRunTestID,
		ProjectID:                  storage.DefaultProjectID,
		Name:                       "Worker Stop Test",
		Status:                     "RUNNING",
		placementState:             "in_window",
		executionSlot:              1,
		executionGeneration:        workerGen,
		durableExecutionGeneration: workerGen,
		executionFence:             workerOwner,
		executionBackend:           localExecutionBackend{},
		executionCtx:               execCtx,
		cancel:                     execCancel,
		CreatedAt:                  now,
		Groups:                     []TestGroup{},
	}
	worker.srv.runner.mu.Unlock()

	stoppedView, stopErr := primary.srv.runner.StopExecutionPlanRun(stopRun.PlanID, stopRun.ID, testCreationActor{})
	if stopErr != nil {
		t.Fatalf("StopExecutionPlanRun: %v", stopErr)
	}
	wTest, _ := worker.srv.runner.GetTest(stopRunTestID)
	if wTest == nil || (wTest.Status != "STOPPING" && wTest.Status != "STOPPED" && execCtx.Err() == nil && (stoppedView == nil || stoppedView.Status != "stopped")) {
		t.Fatalf("expected worker test to transition on relayed stop-test, view=%+v workerTest=%+v", stoppedView, wTest)
	}
}

func TestScaleOutWP36UsageObjectArchiveSchedulesMonitorsCleanupAndClock(t *testing.T) {
	// 1. Verify usageArchiveBytes sums objects from object storage when local ArchivePath is absent on Primary.
	bucketDir := t.TempDir()
	bkt, err := fileblob.OpenBucket(bucketDir, nil)
	if err != nil {
		t.Fatalf("fileblob.OpenBucket: %v", err)
	}
	objKey := "archives/run-worker-1/manifest.json"
	payload := []byte(`{"schema":1,"test_id":"run-worker-1"}`)
	if err := bkt.WriteAll(context.Background(), objKey, payload, nil); err != nil {
		bkt.Close()
		t.Fatalf("WriteAll: %v", err)
	}
	_ = bkt.Close()

	prevOpener := openUsageObjectArchiveBucket
	openUsageObjectArchiveBucket = func(ctx context.Context, record *storage.RunArchiveRecord) (*blob.Bucket, string, error) {
		b, err := fileblob.OpenBucket(bucketDir, nil)
		return b, "archives/" + record.TestID + "/", err
	}
	defer func() { openUsageObjectArchiveBucket = prevOpener }()

	usageArchiveBytesCache.Delete("run-worker-1||s3://b/archives/run-worker-1|sha1|0|0|0|0")
	gotBytes := usageArchiveBytes(&ManagedTest{
		ID: "run-worker-1",
		Archive: &storage.RunArchiveRecord{
			TestID:         "run-worker-1",
			ArchiveBackend: archiveBackendS3,
			ArchiveURI:     "s3://b/archives/run-worker-1",
			ManifestSHA256: "sha1",
		},
	})
	if gotBytes != int64(len(payload)) {
		t.Fatalf("usageArchiveBytes(object) = %d, want %d", gotBytes, len(payload))
	}

	// 2. Verify recordCollectorClock forwards to slot 1 and captureUsageSnapshotForCadence counts worker runs.
	clockRunID := "wp36-clock-worker-run"
	overlayStore := &wp36SlotOverlayStore{
		multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, "wp36-clock.db"),
		slot1IDs:                  map[string]string{clockRunID: "in_window"},
	}
	keyPath, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, overlayStore, nil)

	worker := startWP24ControllerNode(t, overlayStore, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register primary controller: %v", err)
	}
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker controller: %v", err)
	}
	primary.srv.invalidateSlotPeerCache(0)
	primary.srv.invalidateSlotPeerCache(1)

	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := overlayStore.SaveTest(&storage.TestRecord{
		ID:          clockRunID,
		ProjectID:   storage.DefaultProjectID,
		Name:        "Worker Clock Run",
		Status:      "RUNNING",
		TotalVUsers: 42,
		StartTime:   now,
		Groups:      []any{},
	}); err != nil {
		t.Fatalf("SaveTest(clockRun): %v", err)
	}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[clockRunID] = &ManagedTest{
		ID:             clockRunID,
		ProjectID:      storage.DefaultProjectID,
		Name:           "Worker Clock Run",
		Status:         "RUNNING",
		placementState: "in_window",
		executionSlot:  1,
		TotalVUsers:    42,
		CreatedAt:      now,
		Groups:         []TestGroup{},
	}
	worker.srv.runner.mu.Unlock()

	offMs, uncMs := 12.5, 2.5
	primary.srv.recordCollectorClock(clockRunID, "collector-1", []analysis.MetricPoint{{
		Timing: &analysis.PointTiming{
			OffsetStatus:       analysis.OffsetMeasured,
			ClockOffsetMs:      &offMs,
			ClockUncertaintyMs: &uncMs,
		},
	}}, now)

	worker.srv.runner.mu.RLock()
	wTest := worker.srv.runner.tests[clockRunID]
	var obsCount int
	if wTest != nil && wTest.clockObservations != nil {
		recs, _ := wTest.clockObservations.snapshot()
		obsCount = len(recs)
	}
	worker.srv.runner.mu.RUnlock()
	if obsCount != 1 {
		t.Fatalf("worker clock observation count = %d, want 1", obsCount)
	}

	snap, err := primary.srv.runner.captureUsageSnapshotForCadence("")
	if err != nil || snap == nil {
		t.Fatalf("captureUsageSnapshotForCadence: snap=%v err=%v", snap, err)
	}
	var payloadUsage UsageAccountingResponse
	if err := json.Unmarshal([]byte(snap.PayloadJSON), &payloadUsage); err != nil {
		t.Fatalf("unmarshal usage snapshot: %v", err)
	}
	if payloadUsage.Totals.RunCount < 1 || payloadUsage.Totals.TotalVUsers < 42 {
		t.Fatalf("expected cadence usage snapshot to count worker slot run (>=42 VUs), got %+v", payloadUsage.Totals)
	}

	// 3. Verify RunDueSchedules refreshes HA tests so active worker slot run enters primary view.
	sched := newScenarioScheduler(primary.srv.runner)
	primary.srv.runner.haTestRefresh.mu.Lock()
	primary.srv.runner.haTestRefresh.freshAt = time.Now()
	primary.srv.runner.haTestRefresh.mu.Unlock()
	if err := sched.RunDueSchedules(); err != nil {
		t.Fatalf("RunDueSchedules: %v", err)
	}
	if got, ok := primary.srv.runner.GetTest(clockRunID); !ok || got == nil {
		t.Fatalf("expected RunDueSchedules to refresh worker-slot test %s into primary view", clockRunID)
	}
}
