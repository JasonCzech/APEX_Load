package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestMultirunAudit_SA5_1_FifthConcurrentArchiveTransferExceedsBudget(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_TRANSFER_DIR", t.TempDir())
	ctx := context.Background()

	var leases []*archiveTransferLease
	defer func() {
		for _, l := range leases {
			_ = l.close()
		}
	}()

	// S-A5-1: distributed_archive.go unconditionally reserves 32 GiB (remoteArchiveTotalMaxBytes)
	// against a 128 GiB total ceiling regardless of actual manifest size, capping concurrent
	// finalizing runs to 4 and flipping the 5th+ run to FAILED.
	for i := 0; i < 4; i++ {
		l, err := reserveArchiveTransfer(ctx, remoteArchiveTotalMaxBytes)
		if err != nil {
			t.Fatalf("reservation %d unexpectedly failed: %v", i+1, err)
		}
		leases = append(leases, l)
	}
	fifth, err := reserveArchiveTransfer(ctx, remoteArchiveTotalMaxBytes)
	if err != nil {
		t.Fatalf("5th concurrent archive transfer failed (S-A5-1 cliff at N>=5): %v", err)
	}
	_ = fifth.close()
}

func TestMultirunAudit_H4_SimultaneousPlacementWithoutReservationsSelectsSameGenerator(t *testing.T) {
	server, _ := newTimeslotServer(t)
	settings := server.runner.GetSystemSettings()

	loads := map[string]generatorLoadSnapshot{
		"gen-a:9090": {Target: "gen-a:9090", AvailableCapacity: 200, MaxVUsers: 200, SupportedProtocols: []string{"http"}},
		"gen-b:9090": {Target: "gen-b:9090", AvailableCapacity: 200, MaxVUsers: 200, SupportedProtocols: []string{"http"}},
	}
	preferred := []string{"gen-a:9090", "gen-b:9090"}
	groupA := []TestGroup{{Name: "g1", Protocol: "http", VUsers: 130}}
	groupB := []TestGroup{{Name: "g1", Protocol: "http", VUsers: 130}}

	backend := newDistributedExecutionBackend(preferred, time.Second, nil)
	shardsMapA, _, releaseA := backend.reserveInitialPlacement(groupA, loads, preferred, preferred, nil, nil)
	defer releaseA()
	shardsMapB, _, releaseB := backend.reserveInitialPlacement(groupB, loads, preferred, preferred, nil, nil)
	defer releaseB()

	shardsA := shardsMapA["g1"]
	shardsB := shardsMapB["g1"]
	if len(shardsA) == 0 || len(shardsB) == 0 {
		t.Fatalf("unexpected empty placement: A=%+v B=%+v", shardsA, shardsB)
	}
	if !settings.CapacityPlanning.PodReservationsEnabled && shardsA[0].Target == shardsB[0].Target {
		t.Fatalf("PodReservationsEnabled=%v and simultaneous 130-VU runs both targeted %q (260 > 200 cap) while gen-b sat idle (H4)",
			settings.CapacityPlanning.PodReservationsEnabled, shardsA[0].Target)
	}
}

func TestMultirunAudit_H6_HubDropsBleedAcrossIsolatedProjectRuns(t *testing.T) {
	server, _ := newTimeslotServer(t)
	// Simulate a slow WS client on project-a overflowing the process-wide Hub counter.
	server.hub.droppedClientMsgs.Add(17)

	runB := &ManagedTest{
		ID:        "run-project-b",
		ProjectID: "proj-other",
		Status:    "RUNNING",
	}
	server.runner.mu.Lock()
	server.runner.tests[runB.ID] = runB
	server.runner.mu.Unlock()
	t.Cleanup(func() {
		server.runner.mu.Lock()
		runB.Status = "COMPLETE"
		server.runner.mu.Unlock()
	})

	ok := server.runner.publishLiveMetrics(runB, &LiveMetrics{
		Timestamp: time.Now().UTC(),
		Telemetry: &TelemetryHealth{CollectedAt: time.Now().UTC()},
	}, nil)
	if !ok {
		t.Fatal("publishLiveMetrics returned false")
	}
	if runB.LiveMetrics != nil && runB.LiveMetrics.Telemetry != nil && runB.LiveMetrics.Telemetry.WebsocketDroppedMessages > 0 {
		t.Fatalf("unrelated project-b run stamped with WebsocketDroppedMessages=%d from project-a (H6)",
			runB.LiveMetrics.Telemetry.WebsocketDroppedMessages)
	}
}

func TestMultirunAudit_H10_BackfillSkipsBlockedHeadOfLineLargeRun(t *testing.T) {
	server, store := newTimeslotServer(t)
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{
		ID:   "proj-a",
		Name: "Project A",
		Settings: storage.ProjectSettings{
			MaxConcurrentTests: 10,
			MaxVUsers:          20,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	startedAt := now.Add(-10 * time.Second)
	pendLarge := now.Add(-5 * time.Second)
	pendSmall := now.Add(-1 * time.Second)
	activeSmall := &ManagedTest{ID: "run-active", ProjectID: "proj-a", Status: "RUNNING", TotalVUsers: 10, StartedAt: &startedAt}
	largeHead := &ManagedTest{ID: "run-large-hol", ProjectID: "proj-a", Status: "PENDING", TotalVUsers: 16, PendingSince: &pendLarge, CreatedAt: pendLarge}
	smallLater := &ManagedTest{ID: "run-small-later", ProjectID: "proj-a", Status: "PENDING", TotalVUsers: 8, PendingSince: &pendSmall, CreatedAt: pendSmall}

	server.runner.mu.Lock()
	server.runner.tests[activeSmall.ID] = activeSmall
	server.runner.tests[largeHead.ID] = largeHead
	server.runner.tests[smallLater.ID] = smallLater
	t.Cleanup(func() {
		server.runner.mu.Lock()
		activeSmall.Status = "COMPLETE"
		largeHead.Status = "COMPLETE"
		smallLater.Status = "COMPLETE"
		server.runner.mu.Unlock()
	})
	state := map[string]pendingQueueMetadataState{
		largeHead.ID:  {test: largeHead, status: "PENDING", projectID: "proj-a", totalVUsers: 16},
		smallLater.ID: {test: smallLater, status: "PENDING", projectID: "proj-a", totalVUsers: 8},
	}
	server.runner.mu.Unlock()

	quotas := loadPendingProjectQuotaEvidence(store, state)

	server.runner.mu.Lock()
	picked := server.runner.nextPromotablePendingTestExcludingWithTimeslotsLocked(nil, now, nil, nil, quotas)
	server.runner.mu.Unlock()

	if picked != nil && picked.ID == smallLater.ID {
		t.Fatalf("backfill promoted younger 8-VU run %q ahead of blocked head-of-line 16-VU run %q with no reservation/aging (H10)",
			picked.ID, largeHead.ID)
	}
}

func TestMultirunAudit_H11a_LiveCapacityStatusLeaksCrossProjectVUsers(t *testing.T) {
	now := time.Now().UTC()
	runA := &ManagedTest{
		ID:          "run-proj-a",
		ProjectID:   "proj-a",
		Status:      "RUNNING",
		TotalVUsers: 4,
		Groups:      []TestGroup{{Name: "g1", Protocol: "http", VUsers: 4}},
		CapacityAdvisory: &CapacityAdvisory{
			AvailableGenerators:   3,
			RecommendedGenerators: 1,
		},
	}
	runB := &ManagedTest{
		ID:          "run-proj-b",
		ProjectID:   "proj-b",
		Status:      "RUNNING",
		TotalVUsers: 50,
		Groups:      []TestGroup{{Name: "g1", Protocol: "http", VUsers: 50}},
	}
	liveA := &LiveMetrics{Timestamp: now, ActiveVUsers: 4}
	status := buildLiveCapacityStatus(runA, liveA, []*ManagedTest{runA, runB})
	if status == nil {
		t.Fatal("buildLiveCapacityStatus returned nil")
	}
	if status.ByProtocol["http"] != nil && status.ByProtocol["http"].AllocatedVUsers > 4 {
		t.Fatalf("ByProtocol[http].AllocatedVUsers=%d leaked project-b's 50 VUsers onto project-a's payload (H11a)",
			status.ByProtocol["http"].AllocatedVUsers)
	}
}

func TestMultirunAudit_H11b_CrossDomainPoolSelectionAllowed(t *testing.T) {
	server, store := newTimeslotServer(t)
	now := time.Now().UTC()
	if err := store.SaveDomain(&storage.Domain{ID: "dom-a", Name: "Domain A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveDomain(dom-a): %v", err)
	}
	if err := store.SaveDomain(&storage.Domain{ID: "dom-b", Name: "Domain B", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveDomain(dom-b): %v", err)
	}
	if err := store.SaveFleetPool(&storage.FleetPool{
		ID:       "pool-dom-b",
		Name:     "Foreign Pool",
		DomainID: "dom-b",
		Status:   "active",
	}); err != nil {
		t.Fatalf("SaveFleetPool: %v", err)
	}
	if err := store.SaveFleetPoolMembers("pool-dom-b", []*storage.FleetPoolMember{
		{ID: "m1", PoolID: "pool-dom-b", GeneratorID: "gen-b", Target: "gen-b:9090", Status: "ready"},
	}); err != nil {
		t.Fatalf("SaveFleetPoolMembers: %v", err)
	}

	server.runner.mu.Lock()
	resolved, err := server.runner.resolvePoolAssignmentLocked(&GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto, PoolID: "pool-dom-b"})
	server.runner.mu.Unlock()
	if err == nil {
		t.Fatalf("cross-domain pool %q was resolved without checking caller project domain (%+v) (H11b)", "pool-dom-b", resolved)
	}
}

func TestMultirunAudit_H12_FollowerActiveRunMetricsEndpointReturnsEmpty(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/follower.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "proj-a", Name: "Project A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	testID := "active-run-follower"
	if err := store.SaveTest(&storage.TestRecord{
		ID:          testID,
		ProjectID:   "proj-a",
		Name:        "Active Follower Read",
		Status:      "RUNNING",
		TotalVUsers: 4,
		Duration:    int64(time.Minute),
		StartTime:   now.Add(-5 * time.Second),
		StartedAt:   &now,
		Groups:      []TestGroup{{Name: "g1", Protocol: "http", VUsers: 4}},
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	// Hold the execution lease under another controller so the standby follower boots as a
	// non-leader (`HAExecutionLeadership: true`) and leaves the RUNNING test active.
	if acquired, err := store.TryAcquireSchedulerLease(storage.ExecutionLeaseName, "leader-controller/1", now, time.Minute); err != nil || !acquired {
		t.Fatalf("TryAcquireSchedulerLease: acquired=%v err=%v", acquired, err)
	}
	follower := NewServer(ServerConfig{Store: store, MaxConcurrent: 4, Addr: ":8080", HAExecutionLeadership: true})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = follower.Shutdown(ctx)
	}()

	if _, _, err := follower.runner.GetTestMetricsWindowContext(context.Background(), testID, nil, 60); err != nil {
		t.Fatalf("initial follower warm read: %v", err)
	}
	if err := store.SaveHistory(testID, now, &LiveMetrics{Timestamp: now, ActiveVUsers: 4, TPS: 20, TotalTx: 100}); err != nil {
		t.Fatalf("SaveHistory: %v", err)
	}

	got, ok, err := follower.runner.GetTestMetricsWindowContext(context.Background(), testID, nil, 60)
	if err != nil || !ok {
		t.Fatalf("GetTestMetricsWindowContext ok=%v err=%v", ok, err)
	}
	if len(got.History) == 0 || got.LiveMetrics == nil {
		t.Fatalf("follower GetTestMetricsWindowContext returned empty History (len=%d) or nil LiveMetrics (%v) for active RUNNING test (H12)",
			len(got.History), got.LiveMetrics == nil)
	}
}

func TestMultirunAudit_SA2_1_PrometheusExposesCrossTenantTestIDsUnauthenticated(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	server := NewServer(ServerConfig{MaxConcurrent: 4, MetricsAddr: ":9091"})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	server.runner.tests["secret-tenant-run-uuid"] = &ManagedTest{
		ID:        "secret-tenant-run-uuid",
		ProjectID: "tenant-alpha",
		Status:    "RUNNING",
		LiveMetrics: &LiveMetrics{
			Timestamp: time.Now().UTC(),
			Telemetry: &TelemetryHealth{CollectedAt: time.Now().UTC()},
		},
	}

	resp := httptest.NewRecorder()
	server.handlePrometheusMetricsWithAuth(resp, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if resp.Code == http.StatusOK && strings.Contains(resp.Body.String(), "secret-tenant-run-uuid") {
		t.Fatalf("production metrics handler with unset APEXLOAD_METRICS_TOKEN returned HTTP 200 containing tenant test_id label %q (S-A2-1)", "secret-tenant-run-uuid")
	}
}
