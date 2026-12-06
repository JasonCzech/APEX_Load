//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/storage"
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
	t.Cleanup(func() { _ = rawDB.Close() })
	return stores, rawDB
}

func startScaleOutSoakNode(
	t *testing.T,
	store *storage.SQLiteStore,
	controllerID string,
	keyPath string,
	maxSlots int,
	standbys int,
	backend *scaleOutSoakBackend,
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
	srv.runner.setExecutionBackend(backend)
	hs := httptest.NewServer(srv.httpServer.Handler)
	addr := strings.TrimPrefix(hs.URL, "http://")
	srv.setBoundAddr(addr)
	t.Cleanup(func() {
		if srv.leadership != nil {
			srv.leadership.relinquish()
		}
		hs.Close()
	})
	return &wp24TestNode{srv: srv, http: hs}
}

func TestScaleOutMultiSlotD5SoakPostgres(t *testing.T) {
	cfg, err := parseScaleOutSoakConfig(os.Getenv)
	if err != nil {
		t.Fatalf("parseScaleOutSoakConfig: %v", err)
	}
	ctx := context.Background()
	stores, pgSQL := openScaleOutSoakPostgresPools(t, 3)

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0xa5}, 32), bytes.Repeat([]byte{0x5a}, 32))

	lineage := newGeneratorLineageTracker()
	backend := newScaleOutSoakBackend(cfg.Runs+16, lineage)

	totalNodes := cfg.MaxSlots + 1 // 8 active slots (0..7) + 1 warm standby
	nodes := make([]*wp24TestNode, totalNodes)
	for i := 0; i < totalNodes; i++ {
		store := stores[i%len(stores)]
		node := startScaleOutSoakNode(t, store, fmt.Sprintf("d5-soak-ctrl-%d", i), keyPath, cfg.MaxSlots, 1, backend)
		if i > 0 {
			// Gate workers/standby until autoscaling opens their slots.
			node.srv.leadership.setContendGate(func() bool { return false })
		}
		nodes[i] = node
	}

	primary := nodes[0]
	standby := nodes[totalNodes-1]
	acquireAndAwaitWP24Slot(t, primary, 0)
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
	if err := stores[0].SaveProject(&storage.Project{
		ID:        "soak-proj-2",
		Name:      "D5 Soak Project 2",
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveProject(soak-proj-2): %v", err)
	}
	for _, n := range nodes {
		n.srv.runner.refreshSystemSettingsFromStore(true)
	}

	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	script, err := primary.srv.runner.StoreScriptDurable(&dsl.Script{
		ID:        "d5-soak-script",
		Name:      "D5 Soak Script",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: targetSrv.URL},
		Actions:   []dsl.Action{{Name: "hit", Type: "request", Method: "GET", Target: "/load"}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	for _, n := range nodes {
		n.srv.runner.mu.Lock()
		n.srv.runner.scripts[script.ID] = script
		n.srv.runner.mu.Unlock()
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
		}, 2*time.Minute); err != nil {
			t.Fatalf("UpsertControllerInstanceContext(%s): %v", node.srv.controllerID, err)
		}
	}

	tickClock := time.Now().UTC().Truncate(time.Microsecond)

	for cycle := 1; cycle <= cfg.Cycles; cycle++ {
		// 1. Autoscaler scale-out from 1 slot up to MaxSlots (8).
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
			acquireAndAwaitWP24Slot(t, nodes[openSlot], openSlot)
			slotVal := openSlot
			upsertLoad(nodes[openSlot], &slotVal, "accepting", 100)
		}

		// Reset all 8 active slots to balanced accepting load scores so placement
		// distributes across slots 0..MaxSlots-1.
		for s := 0; s < cfg.MaxSlots; s++ {
			slotVal := s
			upsertLoad(nodes[s], &slotVal, "accepting", 100+int64(s*5))
		}
		standbySlot := (*int)(nil)
		upsertLoad(standby, standbySlot, "standby", 10)

		// 2. Acquire ~100 interactive user session leases spread across slots 0..7.
		type sessionEntry struct {
			id      string
			owner   string
			project string
		}
		activeSessions := make([]sessionEntry, 0, cfg.Sessions)
		for i := 0; i < cfg.Sessions; i++ {
			slot := i % cfg.MaxSlots
			hostNode := nodes[slot]
			term, err := hostNode.srv.runner.captureExecutionLeaseTerm()
			if err != nil {
				t.Fatalf("captureExecutionLeaseTerm(slot %d): %v", slot, err)
			}
			proj := storage.DefaultProjectID
			if i%2 == 1 {
				proj = "soak-proj-2"
			}
			sid := fmt.Sprintf("d5-c%d-sess-%03d", cycle, i)
			hostOwner := fmt.Sprintf("%s/sess-%03d", hostNode.srv.controllerID, i)
			res, sErr := stores[slot%len(stores)].TryAcquireReplaySessionLeaseWithSlot(
				ctx, sid, hostOwner, proj, 10*time.Minute, 1024, 100, slot, term.ownerID,
			)
			if sErr != nil || res != storage.ReplaySessionLeaseAcquired {
				t.Fatalf("TryAcquireReplaySessionLeaseWithSlot(%s slot=%d): res=%v err=%v", sid, slot, res, sErr)
			}
			activeSessions = append(activeSessions, sessionEntry{id: sid, owner: hostOwner, project: proj})
		}

		// 3. Create and start D5 concurrent tests (64 by default), steering runs
		// across slots 0..7 by incrementing each slot's synthetic load score cleanly.
		runIDs := make([]string, 0, cfg.Runs)
		runPolicies := make(map[string]string, cfg.Runs)
		runsPerSlot := make(map[int]int, cfg.MaxSlots)
		slotLoads := make([]int64, cfg.MaxSlots)
		for s := 0; s < cfg.MaxSlots; s++ {
			slotLoads[s] = 100
		}
		for i := 0; i < cfg.Runs; i++ {
			targetSlot := i % cfg.MaxSlots
			// Make targetSlot temporarily lowest-load eligible open slot? Note
			// selectEligibleSlotForTest picks the LOWEST slot number under threshold,
			// so keeping slots < targetSlot above PlacementThreshold (or saturated)
			// steers unbound tests cleanly to targetSlot, verifying placement across
			// ALL 8 slots!
			for s := 0; s < cfg.MaxSlots; s++ {
				slotVal := s
				if s == targetSlot {
					upsertLoad(nodes[s], &slotVal, "accepting", slotLoads[s])
				} else {
					upsertLoad(nodes[s], &slotVal, "saturated", 800)
				}
			}

			policy := "fail"
			if (i/cfg.MaxSlots)%2 == 1 {
				policy = "continue"
			}
			created, cErr := primary.srv.runner.CreateTest(CreateTestRequest{
				Name:      fmt.Sprintf("D5 Soak Run c%d-%03d", cycle, i),
				ProjectID: storage.DefaultProjectID,
				Duration:  "5m",
				Assignment: &GeneratorAssignmentSettings{
					FailoverPolicy: policy,
				},
				Groups: []CreateGroupEntry{{
					Name:     "load",
					ScriptID: script.ID,
					VUsers:   1,
				}},
			})
			if cErr != nil {
				t.Fatalf("CreateTest(%d): %v", i, cErr)
			}
			entrypoint := nodes[(i+3)%totalNodes]
			startCode, _, startRaw := doWP32JSONRequest(t, http.MethodPost, entrypoint.http.URL+"/api/v1/tests/"+created.ID+"/start", map[string]any{})
			if startCode != http.StatusOK && startCode != http.StatusAccepted {
				t.Fatalf("POST /tests/%s/start via %s = %d body=%s", created.ID, entrypoint.srv.controllerID, startCode, string(startRaw))
			}
			runIDs = append(runIDs, created.ID)
			runPolicies[created.ID] = policy
			runsPerSlot[targetSlot]++
		}

		// Exercise real sampleControllerLoad() on every active slot controller.
		for s := 0; s < cfg.MaxSlots; s++ {
			snap := nodes[s].srv.sampleControllerLoad()
			if snap.Score < 0 || snap.Score > 1 {
				t.Fatalf("cycle %d slot %d sampleControllerLoad out of range: %+v", cycle, s, snap)
			}
		}

		// Wait until all 64 runs have entered the execution backend cleanly.
		enteredByID := make(map[string]int, cfg.Runs)
		waitDeadline := time.Now().Add(30 * time.Second)
		for len(enteredByID) < cfg.Runs && time.Now().Before(waitDeadline) {
			select {
			case ev := <-backend.entered:
				enteredByID[ev.testID] = ev.slot
			case <-time.After(100 * time.Millisecond):
			}
		}
		if len(enteredByID) != cfg.Runs {
			t.Fatalf("cycle %d: only %d/%d runs entered RUNNING", cycle, len(enteredByID), cfg.Runs)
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

		// 4. Failover under load: relinquish worker slot 3 -> standby takes slot 3
		// and reconciles only slot 3's runs; then relinquish slot 0 primary ->
		// former slot 3 controller takes slot 0 while other slots keep running.
		oldWorker3 := nodes[3]
		oldWorker3.srv.leadership.setContendGate(func() bool { return false })
		oldWorker3.srv.leadership.relinquish()
		standby.srv.leadership.setContendGate(nil)
		acquireAndAwaitWP24Slot(t, standby, 3)
		slot3Val := 3
		upsertLoad(standby, &slot3Val, "accepting", 150)
		nodes[3] = standby
		standby = oldWorker3
		upsertLoad(standby, nil, "standby", 10)

		// Verify EVERY slot including failed-over slot 3 (fail-closed without live
		// distributed generators, while all non-failed-over slots stay RUNNING).
		failDeadline := time.Now().Add(15 * time.Second)
		for _, id := range runIDs {
			slot := enteredByID[id]
			var rec *storage.TestRecord
			var gErr error
			if slot == 3 {
				for time.Now().Before(failDeadline) {
					rec, gErr = primary.srv.store.GetTest(id)
					if gErr == nil && rec != nil && rec.Status == "FAILED" {
						break
					}
					time.Sleep(15 * time.Millisecond)
				}
				if gErr != nil || rec == nil || rec.Status != "FAILED" || rec.ExecutionSlot != 3 {
					t.Fatalf("slot 3 run %s (policy=%s) after worker failover = (%+v, err=%v), want FAILED on slot 3", id, runPolicies[id], rec, gErr)
				}
				continue
			}
			rec, gErr = primary.srv.store.GetTest(id)
			if gErr != nil || rec == nil || rec.Status != "RUNNING" || rec.ExecutionSlot != slot {
				t.Fatalf("worker failover disturbed run %s (policy=%s) on slot %d: rec=%+v err=%v", id, runPolicies[id], slot, rec, gErr)
			}
		}

		// Primary failover: old primary relinquishes slot 0, current standby (oldWorker3) acquires slot 0.
		oldPrimary := nodes[0]
		oldPrimary.srv.leadership.setContendGate(func() bool { return false })
		oldPrimary.srv.leadership.relinquish()
		standby.srv.leadership.setContendGate(nil)
		acquireAndAwaitWP24Slot(t, standby, 0)
		slot0Val := 0
		upsertLoad(standby, &slot0Val, "accepting", 150)
		nodes[0] = standby
		primary = standby
		standby = oldPrimary
		upsertLoad(standby, nil, "standby", 10)

		// Verify ALL worker and primary slots including failed-over slot 0 and slot 3!
		for _, id := range runIDs {
			slot := enteredByID[id]
			var rec *storage.TestRecord
			var gErr error
			if slot == 0 || slot == 3 {
				for time.Now().Before(failDeadline) {
					rec, gErr = primary.srv.store.GetTest(id)
					if gErr == nil && rec != nil && rec.Status == "FAILED" {
						break
					}
					time.Sleep(15 * time.Millisecond)
				}
				if gErr != nil || rec == nil || rec.Status != "FAILED" || rec.ExecutionSlot != slot {
					t.Fatalf("slot %d run %s (policy=%s) after failover = (%+v, err=%v), want FAILED", slot, id, runPolicies[id], rec, gErr)
				}
				continue
			}
			rec, gErr = primary.srv.store.GetTest(id)
			if gErr != nil || rec == nil || rec.Status != "RUNNING" || rec.ExecutionSlot != slot {
				t.Fatalf("primary failover disturbed run %s (policy=%s) on slot %d: rec=%+v err=%v", id, runPolicies[id], slot, rec, gErr)
			}
		}

		// 5. Complete all remaining runs & release all 100 sessions before scale-in.
		backend.ReleaseAll()
		termDeadline := time.Now().Add(30 * time.Second)
		for _, id := range runIDs {
			for time.Now().Before(termDeadline) {
				rec, gErr := primary.srv.store.GetTest(id)
				if gErr == nil && rec != nil && runcontract.TerminalRunStatuses.Contains(rec.Status) {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			rec, _ := primary.srv.store.GetTest(id)
			if rec == nil || !runcontract.TerminalRunStatuses.Contains(rec.Status) {
				t.Fatalf("cycle %d: run %s stuck non-terminal after completion release: %+v", cycle, id, rec)
			}
		}
		for _, sess := range activeSessions {
			if _, rErr := stores[0].ReleaseReplaySessionLease(ctx, sess.id, sess.owner, sess.project); rErr != nil {
				t.Fatalf("ReleaseReplaySessionLease(%s): err=%v", sess.id, rErr)
			}
		}
		if _, err := primary.srv.sweepDeadSlotReplaySessionLeases(ctx); err != nil {
			t.Fatalf("sweepDeadSlotReplaySessionLeases: %v", err)
		}
		// Refresh worker caches before checking emptiness and releasing slots.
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
	if errs := backend.Errors(); len(errs) > 0 {
		t.Fatalf("backend / generator lineage violations: %v", errs)
	}
	if snap := lineage.Snapshot(); len(snap) < cfg.MaxSlots {
		t.Fatalf("expected lineage claims across all %d slots, got %d (%+v)", cfg.MaxSlots, len(snap), snap)
	}
	for table, query := range map[string]string{
		"open_tests":                   `SELECT count(*) FROM tests WHERE status NOT IN ('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED') OR placement_state IN ('granted','in_window')`,
		"test_quota_reservations":      `SELECT count(*) FROM test_quota_reservations`,
		"pod_capacity_reservations":    `SELECT count(*) FROM pod_capacity_reservations`,
		"replay_session_leases":        `SELECT count(*) FROM replay_session_leases`,
		"archive_finalization_jobs":    `SELECT count(*) FROM archive_finalization_jobs`,
		"open_archive_collection":      `SELECT count(*) FROM run_archive_collection_intents WHERE resolved = 0 AND exhausted = 0`,
		"non_slot0_active_leases":      `SELECT count(*) FROM scheduler_leases WHERE name LIKE 'controller-execution-slot-%' AND owner_id <> '' AND expires_at > clock_timestamp()`,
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
