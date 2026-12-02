//go:build multirun_audit

package multiproject

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMultirunAudit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h := newAuditHarness(t, ctx)
	h.preflightAndProvision()

	t.Run("C0_Calibration", func(t *testing.T) { h.t = t; h.runC0Calibration(t) })
	t.Run("C0_OverloadSelfCheck", func(t *testing.T) { h.t = t; h.runC0OverloadSelfCheck(t) })
	t.Run("C1_Ladder_ModeA", func(t *testing.T) { h.t = t; h.runC1Ladder(t, "modeA") })
	t.Run("C1_Ladder_ModeB", func(t *testing.T) { h.t = t; h.runC1Ladder(t, "modeB") })
	t.Run("C2_HistoryGrowth", func(t *testing.T) { h.t = t; h.runC2HistoryGrowth(t) })
	t.Run("C3_NoisyNeighbour", func(t *testing.T) { h.t = t; h.runC3NoisyNeighbour(t) })
	t.Run("C4_SharedStateCollisions", func(t *testing.T) { h.t = t; h.runC4Collisions(t) })
	t.Run("C5_AdmissionStorms", func(t *testing.T) { h.t = t; h.runC5AdmissionStorms(t) })
	t.Run("C6_ScopeIsolation", func(t *testing.T) { h.t = t; h.runC6ScopeIsolation(t) })
	t.Run("C7_ViewerLoad", func(t *testing.T) { h.t = t; h.runC7ViewerLoad(t) })
	t.Run("C8_FinalizationStorm", func(t *testing.T) { h.t = t; h.runC8FinalizationStorm(t) })
	t.Run("C9_Failover", func(t *testing.T) { h.t = t; h.runC9Failover(t) })
}

// --- C0: Solo Calibration & Lab Self-Check ---------------------------------

func (h *auditHarness) runC0Calibration(t *testing.T) {
	proj := h.env.Projects[0]
	type calCase struct {
		Name       string
		Mode       string
		DelayMS    int
		ExpectedRS float64
		VUsers     int
		Duration   string
		ScriptDoc  map[string]any
		GoalConfig map[string]any
	}
	cases := []calCase{
		{
			Name: "closed-0ms", Mode: "closed", DelayMS: 0, ExpectedRS: 40, VUsers: 10, Duration: "35s",
			ScriptDoc: h.closedScriptDoc("c0-closed-0ms", 250, 0, nil),
		},
		{
			Name: "closed-20ms", Mode: "closed", DelayMS: 20, ExpectedRS: 40, VUsers: 10, Duration: "35s",
			ScriptDoc: h.closedScriptDoc("c0-closed-20ms", 250, 20, nil),
		},
		{
			Name: "closed-200ms", Mode: "closed", DelayMS: 200, ExpectedRS: 40, VUsers: 10, Duration: "35s",
			ScriptDoc: h.closedScriptDoc("c0-closed-200ms", 250, 200, nil),
		},
		{
			Name: "open-20ms", Mode: "open", DelayMS: 20, ExpectedRS: 40, VUsers: 10, Duration: "35s",
			ScriptDoc: h.openScriptDoc("c0-open-20ms", 40, 20, 64),
		},
		{
			Name: "goal-20ms", Mode: "goal_oriented", DelayMS: 20, ExpectedRS: 40, VUsers: 10, Duration: "45s",
			ScriptDoc:  h.closedScriptDoc("c0-goal-20ms", 200, 20, nil),
			GoalConfig: map[string]any{"target_average_tps": 40.0, "min_vusers": 2, "max_vusers": 25},
		},
	}

	for _, cc := range cases {
		scriptID := h.createHTTPScript(proj, "c0-"+cc.Name, cc.Name, cc.ScriptDoc)
		for rep := 1; rep <= h.cfg.Reps; rep++ {
			expPath := filepath.Join("C0", cc.Name)
			h.runWithValidRetry(expPath, rep, func(repDir string) (map[string]any, map[string]any, string) {
				payload := map[string]any{
					"name":      fmt.Sprintf("%s-c0-%s-r%d", h.prefix, cc.Name, rep),
					"script_id": scriptID,
					"vusers":    cc.VUsers,
					"duration":  cc.Duration,
				}
				if cc.GoalConfig != nil {
					payload["scenario_mode"] = "goal_oriented"
					payload["goal_config"] = cc.GoalConfig
				}
				run := h.createRunWithPayload(proj, proj.Editor.Client, 0, payload)
				sampler := h.startSampler(repDir, []string{run.ID})
				defer h.quiesceAll(run)

				if err := h.startRun(run); err != nil {
					envV, _ := sampler.stop()
					return map[string]any{"error": err.Error()}, map[string]any{"status": "FAIL"}, envStatusOf(envV)
				}
				if err := h.waitRunning(run, 2*time.Minute); err != nil {
					envV, _ := sampler.stop()
					return map[string]any{"error": err.Error()}, map[string]any{"status": "FAIL"}, envStatusOf(envV)
				}
				_ = h.waitTargetTraffic(run, 45*time.Second)
				_, err := h.waitTerminal(run, 3*time.Minute)
				if err != nil {
					t.Errorf("C0 %s rep %d terminal: %v", cc.Name, rep, err)
				}
				report, repWait, repErr := h.waitReport(run, 2*time.Minute)
				if repErr != nil {
					t.Errorf("C0 %s rep %d report: %v", cc.Name, rep, repErr)
				}
				envV, tlSummary := sampler.stop()
				envSt := envStatusOf(envV)
				fid := h.evaluateRunFidelity(run, cc.ExpectedRS, report, repWait)
				status := "PASS"
				if fid.CountFlagged || (cc.Mode == "closed" && fid.RateFlagged) || run.FinalStatus != "COMPLETE" {
					status = "FAIL"
				}
				if envSt == "PASS" && status == "FAIL" {
					t.Errorf("C0 %s rep %d failed calibration: %+v", cc.Name, rep, fid)
				}
				meta := map[string]any{
					"mode": cc.Mode, "delay_ms": cc.DelayMS, "expected_rps": cc.ExpectedRS,
					"env": envV, "timeline_summary": tlSummary,
				}
				verdicts := map[string]any{
					"status": status,
					"run":    fid,
				}
				return meta, verdicts, envSt
			})
		}
	}
}

func (h *auditHarness) runC0OverloadSelfCheck(t *testing.T) {
	proj := h.env.Projects[0]
	scriptID := h.createHTTPScript(proj, "c0-overload", "c0-overload", h.closedScriptDoc("c0-overload", 100, 0, nil))
	repDir := filepath.Join(h.cfg.EvidenceRoot, "C0", "overload-selfcheck", "rep-1")
	run := h.createRunWithPayload(proj, proj.Editor.Client, 0, map[string]any{
		"name":      h.prefix + "-c0-overload",
		"script_id": scriptID,
		"vusers":    20,
		"duration":  "20s",
	})
	// Use a strict 5% aggregate VM CPU threshold while running active load so docker stats
	// reliably crosses the threshold for >= 5s and confirms ENV=INVALID detection.
	sampler := h.startSampler(repDir, []string{run.ID}, "--vm-cpu-ceiling-pct", "5.0")
	defer h.quiesceAll(run)

	if err := h.startRun(run); err != nil {
		t.Fatalf("overload selfcheck start: %v", err)
	}
	_ = h.waitRunning(run, 2*time.Minute)
	_ = h.waitTargetTraffic(run, 30*time.Second)
	_, _ = h.waitTerminal(run, 2*time.Minute)
	envV, tlSummary := sampler.stop()
	envSt := envStatusOf(envV)
	writeJSONFile(filepath.Join(repDir, "meta.json"), map[string]any{
		"experiment": "C0/overload-selfcheck", "rep": 1, "env": envV, "timeline_summary": tlSummary,
	})
	verdictStatus := "PASS"
	if envSt != "INVALID" {
		verdictStatus = "FAIL"
		t.Errorf("C0 overload self-check expected ENV=INVALID, got %q (%v)", envSt, envV)
	}
	writeJSONFile(filepath.Join(repDir, "verdicts.json"), map[string]any{
		"experiment": "C0/overload-selfcheck", "rep": 1, "status": verdictStatus,
		"observed_env_status": envSt, "reason": envV["reason"],
	})
}

// --- C1: Concurrency Ladder (N = 1, 2, 4, 8, 12, 16, 24) --------------------

func (h *auditHarness) runC1Ladder(t *testing.T, mode string) {
	ns := []int{1, 2, 4, 8, 12, 16, 24}
	scriptByProj := make(map[string]map[int]string)
	for _, p := range h.env.Projects {
		scriptByProj[p.ID] = map[int]string{}
	}
	for _, n := range ns {
		for _, p := range h.env.Projects {
			if _, ok := scriptByProj[p.ID][n]; !ok {
				scriptByProj[p.ID][n] = h.createHTTPScript(p, fmt.Sprintf("c1-%s-%d", mode, n), fmt.Sprintf("c1-%s-%d", mode, n), h.closedScriptDoc(fmt.Sprintf("c1-%s-p%d", mode, p.Index), 250, 20, nil))
			}
		}
		vusersPerRun := 5
		expectedRPSPerRun := 20.0
		if mode == "modeA" {
			vusersPerRun = 48 / n // 48, 24, 12, 6, 4, 3, 2 -> 192 req/s total
			expectedRPSPerRun = 192.0 / float64(n)
		}

		for rep := 1; rep <= h.cfg.Reps; rep++ {
			expName := filepath.Join("C1", fmt.Sprintf("%s-N%02d", mode, n))
			h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
				var runs []*auditRun
				var ids []string
				for i := 0; i < n; i++ {
					proj := h.env.Projects[i%len(h.env.Projects)]
					appIdx := (i / len(h.env.Projects)) % 2
					r := h.createRunWithPayload(proj, proj.Editor.Client, appIdx, map[string]any{
						"name":      fmt.Sprintf("%s-%s-n%d-r%d-i%d", h.prefix, mode, n, rep, i),
						"script_id": scriptByProj[proj.ID][n],
						"vusers":    vusersPerRun,
						"duration":  "45s",
					})
					runs = append(runs, r)
					ids = append(ids, r.ID)
				}
				sampler := h.startSampler(repDir, ids)
				defer h.quiesceAll(runs...)

				errs := h.startTogether(runs...)
				for i, e := range errs {
					if e != nil {
						t.Logf("%s N=%d start[%d] err: %v", mode, n, i, e)
					}
				}
				for _, r := range runs {
					if err := h.waitRunning(r, 3*time.Minute); err != nil {
						t.Logf("%s N=%d waitRunning %s: %v", mode, n, r.Name, err)
					}
				}
				// Mid-run follower check on run 0 while active
				midFollowerFrozen := false
				if h.rep1 != nil && h.rep2 != nil && len(runs) > 0 {
					time.Sleep(5 * time.Second)
					var m1, m2 map[string]any
					_ = h.rep1.get(h.ctx, "/api/v1/tests/"+runs[0].ID+"/metrics", &m1)
					_ = h.rep2.get(h.ctx, "/api/v1/tests/"+runs[0].ID+"/metrics", &m2)
					l1, _ := extractMetricsHistoryStats(m1)
					l2, _ := extractMetricsHistoryStats(m2)
					if (l1 > 0 && l2 == 0) || (l2 > 0 && l1 == 0) {
						midFollowerFrozen = true
					}
				}
				for _, r := range runs {
					if _, err := h.waitTerminal(r, 4*time.Minute); err != nil {
						t.Logf("%s N=%d waitTerminal %s: %v", mode, n, r.Name, err)
					}
				}
				var fids []runFidelity
				countFlags, rateFlags := 0, 0
				var p50s, p95s, p99s, startLatencies, repWaits []float64
				for _, r := range runs {
					report, rw, _ := h.waitReport(r, 3*time.Minute)
					f := h.evaluateRunFidelity(r, expectedRPSPerRun, report, rw)
					if f.CountFlagged {
						countFlags++
					}
					if f.RateFlagged {
						rateFlags++
					}
					if f.ReportP50MS > 0 {
						p50s = append(p50s, f.ReportP50MS)
						p95s = append(p95s, f.ReportP95MS)
						p99s = append(p99s, f.ReportP99MS)
					}
					if f.StartToFirstReqS > 0 {
						startLatencies = append(startLatencies, f.StartToFirstReqS)
					}
					repWaits = append(repWaits, f.ReportReadyWaitS)
					fids = append(fids, f)
				}
				envV, tlSummary := sampler.stop()
				envSt := envStatusOf(envV)
				meta := map[string]any{
					"mode": mode, "n": n, "vusers_per_run": vusersPerRun, "expected_rps_per_run": expectedRPSPerRun,
					"env": envV, "timeline_summary": tlSummary,
				}
				verdicts := map[string]any{
					"n":                       n,
					"mode":                    mode,
					"count_flagged_runs":      countFlags,
					"rate_flagged_runs":       rateFlags,
					"mid_run_follower_frozen": midFollowerFrozen,
					"p50_median_ms":           pctFloat(p50s, 0.50),
					"p95_median_ms":           pctFloat(p95s, 0.50),
					"p99_median_ms":           pctFloat(p99s, 0.50),
					"p99_max_ms":              pctFloat(p99s, 1.00),
					"start_to_first_req_p95":  pctFloat(startLatencies, 0.95),
					"report_wait_max_s":       pctFloat(repWaits, 1.00),
					"runs":                    fids,
				}
				return meta, verdicts, envSt
			})
		}
	}
}

// --- C2: History Growth (0, 500, 2000 finished runs in tr.tests) -----------

func (h *auditHarness) runC2HistoryGrowth(t *testing.T) {
	for _, p := range h.env.Projects {
		if p.ScriptIDs["c2-script"] == "" {
			h.createHTTPScript(p, "c2-script", "c2-script", h.closedScriptDoc("c2-script", 250, 20, nil))
		}
	}
	levels := []int{0, 500, 2000}
	seeded := 0
	for _, targetHist := range levels {
		if targetHist > seeded {
			delta := targetHist - seeded
			h.seedTerminalRunsAndRestartControllers(seeded, delta)
			seeded = targetHist
		}
		for rep := 1; rep <= h.cfg.Reps; rep++ {
			expName := filepath.Join("C2", fmt.Sprintf("hist-%04d", targetHist))
			h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
				var runs []*auditRun
				var ids []string
				for i := 0; i < 8; i++ {
					p := h.env.Projects[i%len(h.env.Projects)]
					sid := p.ScriptIDs["c2-script"]
					if sid == "" {
						sid = h.createHTTPScript(p, "c2-script", "c2-script", h.closedScriptDoc("c2-script", 250, 20, nil))
					}
					r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
						"name":      fmt.Sprintf("%s-c2-h%d-r%d-i%d", h.prefix, targetHist, rep, i),
						"script_id": sid,
						"vusers":    6,
						"duration":  "40s",
					})
					runs = append(runs, r)
					ids = append(ids, r.ID)
				}
				sampler := h.startSampler(repDir, ids)
				defer h.quiesceAll(runs...)

				_ = h.startTogether(runs...)
				for _, r := range runs {
					_ = h.waitRunning(r, 3*time.Minute)
				}
				// Measure GET /api/v1/tests/{id} latency while N=8 runs actively publish
				var pollMS []float64
				for k := 0; k < 20; k++ {
					t0 := time.Now()
					_ = h.admin.get(h.ctx, "/api/v1/tests/"+runs[k%len(runs)].ID, nil)
					pollMS = append(pollMS, float64(time.Since(t0).Nanoseconds())/1e6)
					time.Sleep(250 * time.Millisecond)
				}
				for _, r := range runs {
					_, _ = h.waitTerminal(r, 4*time.Minute)
				}
				var fids []runFidelity
				for _, r := range runs {
					report, rw, _ := h.waitReport(r, 3*time.Minute)
					fids = append(fids, h.evaluateRunFidelity(r, 24.0, report, rw))
				}
				envV, tlSummary := sampler.stop()
				return map[string]any{
						"history_runs_seeded": targetHist,
						"env":                 envV,
						"timeline_summary":    tlSummary,
					}, map[string]any{
						"history_runs_seeded": targetHist,
						"detail_poll_p50_ms":  pctFloat(pollMS, 0.50),
						"detail_poll_p95_ms":  pctFloat(pollMS, 0.95),
						"runs":                fids,
					}, envStatusOf(envV)
			})
		}
	}
}

func (h *auditHarness) seedTerminalRunsAndRestartControllers(offset, count int) {
	h.t.Helper()
	if h.cfg.ComposeProject == "" {
		return
	}
	p0 := h.env.Projects[0]
	app0 := p0.Apps[0]
	sql := fmt.Sprintf(`
INSERT INTO tests (id, project_id, application_id, release_id, name, status, total_vusers, duration_ns, start_time, started_at, end_time, error, groups_json, terminal_summary_json)
SELECT
  lpad(to_hex(i + (extract(epoch from clock_timestamp())::bigint %% 1000000)), 8, '0') || '-0000-4000-8000-' || lpad(to_hex(i), 12, '0'),
  '%s',
  '%s',
  '%s',
  'seed-hist-' || i,
  'COMPLETE',
  4,
  1000000000,
  NOW() - interval '1 hour',
  NOW() - interval '59 minutes',
  NOW() - interval '58 minutes',
  '',
  '[{"name":"g1","vusers":4}]',
  '{"total_requests":10,"failed_requests":0,"avg_response_ms":5.0,"min_response_ms":2.0,"max_response_ms":10.0,"p50_ms":5.0,"p95_ms":9.0,"p99_ms":10.0,"tps":10.0}'
FROM generate_series(%d, %d) AS s(i);
`, p0.ID, app0.ID, app0.ReleaseID, offset+1, offset+count)

	toolsCID := h.composeContainerID("audit-tools")
	if toolsCID == "" {
		toolsCID = h.composeContainerID("postgres")
	}
	cmd := exec.Command("docker", "exec", "-i", "-e", "PGPASSWORD="+h.cfg.PGPassword,
		toolsCID, "psql", "--no-psqlrc", "-h", "postgres", "-U", "apexload", "-d", "apexload", "-v", "ON_ERROR_STOP=1")
	cmd.Stdin = strings.NewReader(sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		h.t.Fatalf("seed %d terminal runs: %v: %s", count, err, string(out))
	}
	h.restartControllersAndRefreshEndpoints()
}

func (h *auditHarness) composeContainerID(service string) string {
	out, err := exec.Command("docker", "ps", "-a", "-q",
		"--filter", "label=com.docker.compose.project="+h.cfg.ComposeProject,
		"--filter", "label=com.docker.compose.service="+service).Output()
	if err != nil {
		return ""
	}
	lines := strings.Fields(string(out))
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func (h *auditHarness) composePort(service string, containerPort int) int {
	cid := h.composeContainerID(service)
	if cid == "" {
		return 0
	}
	out, err := exec.Command("docker", "port", cid, fmt.Sprintf("%d/tcp", containerPort)).Output()
	if err != nil {
		return 0
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ":")
	if len(parts) == 0 {
		return 0
	}
	p, _ := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	return p
}

func (h *auditHarness) restartControllersAndRefreshEndpoints() {
	h.t.Helper()
	for _, svc := range []string{"controller-1", "controller-2"} {
		cid := h.composeContainerID(svc)
		if cid == "" {
			h.t.Fatalf("missing container for %s", svc)
		}
		if out, err := exec.Command("docker", "restart", cid).CombinedOutput(); err != nil {
			h.t.Fatalf("restart %s: %v: %s", svc, err, string(out))
		}
	}
	p1 := h.composePort("controller-1", 8080)
	p2 := h.composePort("controller-2", 8080)
	m1 := h.composePort("controller-1", 9091)
	m2 := h.composePort("controller-2", 9091)
	if p1 > 0 && p2 > 0 {
		h.cfg.suite.ControllerURLs = []string{fmt.Sprintf("http://127.0.0.1:%d", p1), fmt.Sprintf("http://127.0.0.1:%d", p2)}
		h.rep1 = newAPIClient(h.cfg.suite.ControllerURLs[0], h.admin.id)
		h.rep2 = newAPIClient(h.cfg.suite.ControllerURLs[1], h.admin.id)
	}
	if m1 > 0 && m2 > 0 {
		h.cfg.MetricsURLs = []string{fmt.Sprintf("http://127.0.0.1:%d/metrics", m1), fmt.Sprintf("http://127.0.0.1:%d/metrics", m2)}
	}
	_ = eventually(h.ctx, 2*time.Minute, time.Second, func() (bool, error) {
		for _, cl := range []*apiClient{h.rep1, h.rep2} {
			if cl == nil {
				continue
			}
			if err := cl.get(h.ctx, "/api/v1/system/health", nil); err != nil {
				return false, err
			}
		}
		var ready map[string]any
		err := h.admin.get(h.ctx, "/api/v1/system/execution-readiness", &ready)
		return err == nil, err
	})
	// Wait until generators are rediscovered by the restarted leader
	_ = eventually(h.ctx, 90*time.Second, time.Second, func() (bool, error) {
		var capResp struct {
			TotalGenerators int `json:"total_generators"`
		}
		if err := h.admin.get(h.ctx, "/api/v1/fleet/capacity", &capResp); err != nil {
			return false, err
		}
		return capResp.TotalGenerators >= 3, nil
	})
}

// --- C3: Noisy Neighbour (Shared vs Disjoint Generators) --------------------

func (h *auditHarness) runC3NoisyNeighbour(t *testing.T) {
	gens := h.discoverGenerators()
	if len(gens) < 2 {
		t.Fatalf("need at least 2 generators for C3, got %d", len(gens))
	}
	pVictim := h.env.Projects[0]
	pAggr := h.env.Projects[1]

	vScript := h.createHTTPScript(pVictim, "c3-victim", "c3-victim", h.closedScriptDoc("c3-victim", 250, 20, nil))
	aggrProfiles := []struct {
		Name   string
		VUsers int
		Doc    map[string]any
	}{
		{
			Name: "high-vusers", VUsers: 120,
			Doc: h.closedScriptDoc("c3-high-vu", 50, 10, nil),
		},
		{
			Name: "response-budget-256m", VUsers: 22,
			Doc: h.closedScriptDoc("c3-resp-budget", 50, 0, map[string]any{
				"X-Apexload-Fault-Response-Bytes": "16777216",
				"X-Apexload-Fault-Body-Delay-MS":  "400",
			}),
		},
		{
			Name: "error-storm-500", VUsers: 40,
			Doc: h.closedScriptDoc("c3-err-500", 50, 0, map[string]any{
				"X-Apexload-Fault-Status": "500",
			}),
		},
		{
			Name: "arrival-overload", VUsers: 10,
			Doc: h.openScriptDoc("c3-arrival-overload", 250, 20, 128),
		},
	}

	for _, prof := range aggrProfiles {
		aggrScript := h.createHTTPScript(pAggr, "c3-"+prof.Name, "c3-"+prof.Name, prof.Doc)
		for _, placement := range []string{"shared", "disjoint"} {
			h.deleteAllFleetPools()
			poolVictim := h.createFleetPool("c3-pool-v", h.env.PrimaryDomainID, gens[:1])
			poolAggr := poolVictim
			if placement == "disjoint" {
				poolAggr = h.createFleetPool("c3-pool-a", h.env.PrimaryDomainID, gens[1:2])
			}
			for rep := 1; rep <= h.cfg.Reps; rep++ {
				expName := filepath.Join("C3", prof.Name+"-"+placement)
				h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
					victim := h.createRunWithPayload(pVictim, pVictim.Editor.Client, 0, map[string]any{
						"name":       fmt.Sprintf("%s-c3-v-%s-%s-r%d", h.prefix, prof.Name, placement, rep),
						"script_id":  vScript,
						"vusers":     4,
						"duration":   "35s",
						"assignment": map[string]any{"mode": "pool", "pool_id": poolVictim},
					})
					aggr := h.createRunWithPayload(pAggr, pAggr.Editor.Client, 0, map[string]any{
						"name":       fmt.Sprintf("%s-c3-a-%s-%s-r%d", h.prefix, prof.Name, placement, rep),
						"script_id":  aggrScript,
						"vusers":     prof.VUsers,
						"duration":   "35s",
						"assignment": map[string]any{"mode": "pool", "pool_id": poolAggr},
					})
					sampler := h.startSampler(repDir, []string{victim.ID, aggr.ID})
					defer h.quiesceAll(victim, aggr)

					_ = h.startTogether(victim, aggr)
					_ = h.waitRunning(victim, 2*time.Minute)
					_ = h.waitRunning(aggr, 2*time.Minute)
					_, _ = h.waitTerminal(victim, 3*time.Minute)
					_, _ = h.waitTerminal(aggr, 3*time.Minute)

					vRepTimeout := 2 * time.Minute
					if victim.FinalStatus == "FAILED" {
						vRepTimeout = 10 * time.Second
					}
					aRepTimeout := 2 * time.Minute
					if aggr.FinalStatus == "FAILED" {
						aRepTimeout = 10 * time.Second
					}
					vReport, vWait, _ := h.waitReport(victim, vRepTimeout)
					aReport, aWait, _ := h.waitReport(aggr, aRepTimeout)
					envV, tlSummary := sampler.stop()

					vFid := h.evaluateRunFidelity(victim, 16.0, vReport, vWait)
					aFid := h.evaluateRunFidelity(aggr, 0, aReport, aWait)
					return map[string]any{
							"profile": prof.Name, "placement": placement, "env": envV, "timeline_summary": tlSummary,
						}, map[string]any{
							"profile": prof.Name, "placement": placement,
							"victim":    vFid,
							"aggressor": aFid,
						}, envStatusOf(envV)
				})
			}
		}
	}
	h.deleteAllFleetPools()
}

// --- C4: Shared-State Collisions (H6, H7) -----------------------------------

func (h *auditHarness) runC4Collisions(t *testing.T) {
	gens := h.discoverGenerators()
	p1 := h.env.Projects[0]
	p2 := h.env.Projects[1]

	// 1. H7 script-cache collision: same script_id, different runtime_settings on 1-gen pool
	h.deleteAllFleetPools()
	oneGenPool := h.createFleetPool("c4-onegen", h.env.PrimaryDomainID, gens[:1])
	sharedScript := h.createHTTPScript(p1, "c4-h7", "c4-h7", h.closedScriptDoc("c4-h7", 250, 20, nil))

	for rep := 1; rep <= h.cfg.Reps; rep++ {
		expName := filepath.Join("C4", "script-cache-collision")
		h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
			runA := h.createRunWithPayload(p1, p1.Editor.Client, 0, map[string]any{
				"name":       fmt.Sprintf("%s-c4-h7-a-r%d", h.prefix, rep),
				"script_id":  sharedScript,
				"vusers":     2,
				"duration":   "30s",
				"assignment": map[string]any{"mode": "pool", "pool_id": oneGenPool},
			})
			runB := h.createRunWithPayload(p1, p1.Admin.Client, 1, map[string]any{
				"name":       fmt.Sprintf("%s-c4-h7-b-r%d", h.prefix, rep),
				"script_id":  sharedScript,
				"vusers":     2,
				"duration":   "20s",
				"assignment": map[string]any{"mode": "pool", "pool_id": oneGenPool},
				"runtime_settings": map[string]any{
					"pacing":          map[string]any{"type": "fixed_interval", "interval_ms": 300},
					"override_fields": []string{"pacing.type", "pacing.interval_ms"},
				},
			})
			sampler := h.startSampler(repDir, []string{runA.ID, runB.ID})
			defer h.quiesceAll(runA, runB)

			_ = h.startRun(runA)
			_ = h.waitRunning(runA, 2*time.Minute)
			_ = h.waitTargetTraffic(runA, 30*time.Second)

			_ = h.startRun(runB)
			trB, _ := h.waitTerminal(runB, 90*time.Second)
			_, _ = h.waitTerminal(runA, 2*time.Minute)
			envV, tlSummary := sampler.stop()

			collided := trB.Status == "FAILED" && strings.Contains(trB.Error, "pinned")
			return map[string]any{"env": envV, "timeline_summary": tlSummary},
				map[string]any{
					"run_a_status":      runA.FinalStatus,
					"run_b_status":      trB.Status,
					"run_b_error":       trB.Error,
					"h7_cache_collided": collided,
				}, envStatusOf(envV)
		})
	}

	// 2. Identical transaction names across two projects + slow WS subscriber forcing H6 drop bleed
	h.deleteAllFleetPools()
	s1 := h.createHTTPScript(p1, "c4-tx1", "c4-tx1", h.closedScriptDoc("checkout", 50, 0, nil))
	s2 := h.createHTTPScript(p2, "c4-tx2", "c4-tx2", h.closedScriptDoc("checkout", 500, 10, nil))

	for rep := 1; rep <= h.cfg.Reps; rep++ {
		expName := filepath.Join("C4", "drop-bleed-and-tx-names")
		h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
			var p1Runs []*auditRun
			var ids []string
			for i := 0; i < 10; i++ {
				hr := h.createRunWithPayload(p1, p1.Editor.Client, i%2, map[string]any{
					"name": fmt.Sprintf("%s-c4-heavy-r%d-%d", h.prefix, rep, i), "script_id": s1, "vusers": 2, "duration": "35s",
				})
				p1Runs = append(p1Runs, hr)
				ids = append(ids, hr.ID)
			}
			clean := h.createRunWithPayload(p2, p2.Editor.Client, 0, map[string]any{
				"name": fmt.Sprintf("%s-c4-clean-r%d", h.prefix, rep), "script_id": s2, "vusers": 2, "duration": "35s",
			})
			ids = append(ids, clean.ID)
			allRuns := append(append([]*auditRun(nil), p1Runs...), clean)
			sampler := h.startSampler(repDir, ids)
			defer h.quiesceAll(allRuns...)

			// Connect stalled WS subscribers ONLY to p1 on the leader replica (/api/v1/ws?project_id=<p1.ID>)
			// so 10 concurrent p1 runs overflow Client.send (64) without subscribing to p2 at all.
			leaderSvc, _ := h.identifyLeaderAndSurvivor()
			leaderURL := h.cfg.suite.ControllerURLs[0]
			if leaderSvc == "controller-2" && len(h.cfg.suite.ControllerURLs) >= 2 {
				leaderURL = h.cfg.suite.ControllerURLs[1]
			}
			stalledClosers := openStalledWebSockets(leaderURL, "", p1.ID, h.cfg.suite.AdminSubject, h.cfg.suite.ProxySecret, 4)
			defer func() {
				for _, c := range stalledClosers {
					_ = c.Close()
				}
			}()

			_ = h.startTogether(allRuns...)
			for _, r := range allRuns {
				_ = h.waitRunning(r, 2*time.Minute)
			}
			for _, r := range allRuns {
				_, _ = h.waitTerminal(r, 3*time.Minute)
			}
			hRep, hw, _ := h.waitReport(p1Runs[0], 2*time.Minute)
			cRep, cw, _ := h.waitReport(clean, 2*time.Minute)
			envV, tlSummary := sampler.stop()

			hFid := h.evaluateRunFidelity(p1Runs[0], 40, hRep, hw)
			cFid := h.evaluateRunFidelity(clean, 4, cRep, cw)
			return map[string]any{"env": envV, "timeline_summary": tlSummary},
				map[string]any{
					"heavy":                   hFid,
					"clean":                   cFid,
					"stalled_ws_count":        len(stalledClosers),
					"h6_clean_ws_drops_bleed": cFid.WSDroppedMessages > 0 || cFid.WSDroppedEvents > 0,
				}, envStatusOf(envV)
		})
	}
}

// --- C5: Admission & Fairness Storms (H4, H10, H11b) ------------------------

func (h *auditHarness) runC5AdmissionStorms(t *testing.T) {
	gens := h.discoverGenerators()
	h.deleteAllFleetPools()

	// Create foreign domain pool + project scripts
	foreignPool := h.createFleetPool("c5-foreign-pool", h.env.ForeignDomainID, gens[:1])
	defer h.deleteAllFleetPools()

	for _, p := range h.env.Projects {
		if p.ScriptIDs["c5"] == "" {
			h.createHTTPScript(p, "c5", "c5", h.closedScriptDoc("c5", 250, 10, nil))
		}
	}

	for rep := 1; rep <= h.cfg.Reps; rep++ {
		expName := filepath.Join("C5", "storms-and-caps")
		h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
			sampler := h.startSampler(repDir, nil)
			var allRuns []*auditRun
			defer func() {
				h.quiesceAll(allRuns...)
				h.setGlobalMaxConcurrentTests(32)
			}()

			// (a) 20 simultaneous starts within <1s across 6 projects
			var storm20 []*auditRun
			for i := 0; i < 20; i++ {
				p := h.env.Projects[i%len(h.env.Projects)]
				r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
					"name": fmt.Sprintf("%s-c5-storm20-r%d-%d", h.prefix, rep, i), "script_id": p.ScriptIDs["c5"], "vusers": 2, "duration": "25s",
				})
				storm20 = append(storm20, r)
				allRuns = append(allRuns, r)
			}
			stormT0 := time.Now()
			_ = h.startTogether(storm20...)
			stormElapsed := time.Since(stormT0).Seconds()
			for _, r := range storm20 {
				_, _ = h.waitTerminal(r, 3*time.Minute)
			}
			stormComplete := 0
			for _, r := range storm20 {
				if r.FinalStatus == "COMPLETE" {
					stormComplete++
				}
			}

			// (b) H4 generator VUser cap race: 2 runs of 130 VUs each (generator cap = 200) started simultaneously
			r1 := h.createRunWithPayload(h.env.Projects[0], nil, 0, map[string]any{
				"name": fmt.Sprintf("%s-c5-h4-a-r%d", h.prefix, rep), "script_id": h.env.Projects[0].ScriptIDs["c5"], "vusers": 130, "duration": "20s",
			})
			r2 := h.createRunWithPayload(h.env.Projects[1], nil, 0, map[string]any{
				"name": fmt.Sprintf("%s-c5-h4-b-r%d", h.prefix, rep), "script_id": h.env.Projects[1].ScriptIDs["c5"], "vusers": 130, "duration": "20s",
			})
			allRuns = append(allRuns, r1, r2)
			_ = h.startTogether(r1, r2)
			tr1, _ := h.waitTerminal(r1, 2*time.Minute)
			tr2, _ := h.waitTerminal(r2, 2*time.Minute)
			h4RaceFailed := (tr1.Status == "FAILED" && strings.Contains(tr1.Error, "capacity")) ||
				(tr2.Status == "FAILED" && strings.Contains(tr2.Error, "capacity"))

			// (c) H10 large-run starvation via project max_vusers backfill
			pStarve := h.env.Projects[2]
			_ = h.putProjectMaxVUsers(pStarve.ID, pStarve.Name, h.env.PrimaryDomainID, 20)
			small0 := h.createRunWithPayload(pStarve, nil, 0, map[string]any{
				"name": fmt.Sprintf("%s-c5-s0-r%d", h.prefix, rep), "script_id": pStarve.ScriptIDs["c5"], "vusers": 10, "duration": "25s",
			})
			largeBlocked := h.createRunWithPayload(pStarve, nil, 0, map[string]any{
				"name": fmt.Sprintf("%s-c5-large-r%d", h.prefix, rep), "script_id": pStarve.ScriptIDs["c5"], "vusers": 16, "duration": "15s",
			})
			smallBackfill := h.createRunWithPayload(pStarve, nil, 1, map[string]any{
				"name": fmt.Sprintf("%s-c5-s1-r%d", h.prefix, rep), "script_id": pStarve.ScriptIDs["c5"], "vusers": 8, "duration": "15s",
			})
			allRuns = append(allRuns, small0, largeBlocked, smallBackfill)
			_ = h.startRun(small0)
			_ = h.waitRunning(small0, 2*time.Minute)
			_ = h.startRun(largeBlocked)
			time.Sleep(1500 * time.Millisecond)
			_ = h.startRun(smallBackfill)
			_ = h.waitRunning(smallBackfill, 2*time.Minute)
			trLargeMid, _ := h.getRunFrom(h.admin, largeBlocked.ID)
			h10BackfillStarved := trLargeMid.Status == "PENDING"
			h.quiesceAll(small0, largeBlocked, smallBackfill)
			_ = h.putProjectMaxVUsers(pStarve.ID, pStarve.Name, h.env.PrimaryDomainID, 0)

			// (d) H11b cross-domain pool selection
			crossPoolRun, crossCreateErr := h.tryCreateRunWithPayload(h.env.Projects[0], nil, 0, map[string]any{
				"name":       fmt.Sprintf("%s-c5-crossdomain-r%d", h.prefix, rep),
				"script_id":  h.env.Projects[0].ScriptIDs["c5"],
				"vusers":     2,
				"duration":   "15s",
				"assignment": map[string]any{"mode": "pool", "pool_id": foreignPool},
			})
			var crossErr error
			var crossStatus string
			if crossCreateErr == nil && crossPoolRun != nil {
				allRuns = append(allRuns, crossPoolRun)
				crossErr = h.startRun(crossPoolRun)
				if crossErr == nil {
					trCross, _ := h.waitTerminal(crossPoolRun, 2*time.Minute)
					crossStatus = trCross.Status
				}
			}
			h11CrossDomainAllowed := crossCreateErr == nil && crossErr == nil && crossStatus == "COMPLETE"

			// (e) Unequal project demand + multi-project user flood under tight global concurrency cap (3)
			h.setGlobalMaxConcurrentTests(3)
			var slotHolders []*auditRun
			for i := 0; i < 3; i++ {
				ph := h.env.Projects[3+i]
				hr := h.createRunWithPayload(ph, ph.Editor.Client, 0, map[string]any{
					"name": fmt.Sprintf("%s-c5-hold-r%d-%d", h.prefix, rep, i), "script_id": ph.ScriptIDs["c5"], "vusers": 2, "duration": "15s",
				})
				slotHolders = append(slotHolders, hr)
				allRuns = append(allRuns, hr)
			}
			_ = h.startTogether(slotHolders...)
			for _, hr := range slotHolders {
				_ = h.waitRunning(hr, 2*time.Minute)
			}
			dualP1Client := h.userClient(h.env.DualUser.Subject)
			var qP1 []*auditRun
			for i := 0; i < 5; i++ {
				cl := h.env.Projects[0].Editor.Client
				if i%2 == 1 {
					cl = dualP1Client
				}
				qr := h.createRunWithPayload(h.env.Projects[0], cl, i%2, map[string]any{
					"name": fmt.Sprintf("%s-c5-qp1-r%d-%d", h.prefix, rep, i), "script_id": h.env.Projects[0].ScriptIDs["c5"], "vusers": 2, "duration": "12s",
				})
				_ = h.startRun(qr)
				qP1 = append(qP1, qr)
				allRuns = append(allRuns, qr)
				time.Sleep(150 * time.Millisecond)
			}
			qP2 := h.createRunWithPayload(h.env.Projects[1], h.env.Projects[1].Editor.Client, 0, map[string]any{
				"name": fmt.Sprintf("%s-c5-qp2-r%d", h.prefix, rep), "script_id": h.env.Projects[1].ScriptIDs["c5"], "vusers": 2, "duration": "12s",
			})
			qP3 := h.createRunWithPayload(h.env.Projects[2], h.env.Projects[2].Editor.Client, 0, map[string]any{
				"name": fmt.Sprintf("%s-c5-qp3-r%d", h.prefix, rep), "script_id": h.env.Projects[2].ScriptIDs["c5"], "vusers": 2, "duration": "12s",
			})
			allRuns = append(allRuns, qP2, qP3)
			_ = h.startRun(qP2)
			_ = h.startRun(qP3)

			fairnessOrder := make([]string, 0, 7)
			seenRunning := make(map[string]bool)
			tracked := append(append([]*auditRun(nil), qP1...), qP2, qP3)
			deadline := time.Now().Add(3 * time.Minute)
			for time.Now().Before(deadline) && len(seenRunning) < len(tracked) {
				for idx, trRun := range tracked {
					if seenRunning[trRun.ID] {
						continue
					}
					stRow, err := h.getRunFrom(h.admin, trRun.ID)
					if err == nil && (stRow.Status == "RUNNING" || auditTerminalStatuses[stRow.Status]) {
						seenRunning[trRun.ID] = true
						label := fmt.Sprintf("P1[%d]", idx)
						if trRun.ID == qP2.ID {
							label = "P2"
						} else if trRun.ID == qP3.ID {
							label = "P3"
						}
						fairnessOrder = append(fairnessOrder, label)
					}
				}
				if len(seenRunning) == len(tracked) {
					break
				}
				time.Sleep(250 * time.Millisecond)
			}
			h.quiesceAll(tracked...)
			h.quiesceAll(slotHolders...)
			h.setGlobalMaxConcurrentTests(32)

			envV, tlSummary := sampler.stop()
			return map[string]any{"env": envV, "timeline_summary": tlSummary},
				map[string]any{
					"storm20_complete":           stormComplete,
					"storm20_submit_s":           math.Round(stormElapsed*1000) / 1000,
					"h4_r1_status":               tr1.Status,
					"h4_r2_status":               tr2.Status,
					"h4_race_failed":             h4RaceFailed,
					"h10_backfill_skipped_large": h10BackfillStarved,
					"h11_cross_domain_pool_ran":  h11CrossDomainAllowed,
					"fairness_promotion_order":   fairnessOrder,
				}, envStatusOf(envV)
		})
	}
}

func (h *auditHarness) putProjectMaxVUsers(projectID, name, domainID string, maxVUsers int) error {
	_, err := h.admin.do(h.ctx, http.MethodPut, "/api/v1/projects/"+projectID, map[string]any{
		"name":      name,
		"domain_id": domainID,
		"settings": map[string]any{
			"max_concurrent_tests": 24,
			"max_vusers":           maxVUsers,
		},
	}, nil)
	return err
}

// --- C6: Scope Isolation Under Load (H11a, S-A2-1..3) -----------------------

func (h *auditHarness) runC6ScopeIsolation(t *testing.T) {
	var scripts []string
	for _, p := range h.env.Projects {
		scripts = append(scripts, h.createHTTPScript(p, "c6", "c6", h.closedScriptDoc("c6", 250, 20, nil)))
	}
	for rep := 1; rep <= h.cfg.Reps; rep++ {
		expName := filepath.Join("C6", "scope-isolation")
		h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
			var runs []*auditRun
			var ids []string
			for i, p := range h.env.Projects {
				r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
					"name": fmt.Sprintf("%s-c6-p%d-r%d", h.prefix, p.Index, rep), "script_id": scripts[i], "vusers": 4, "duration": "40s",
				})
				runs = append(runs, r)
				ids = append(ids, r.ID)
			}
			sampler := h.startSampler(repDir, ids)
			defer h.quiesceAll(runs...)

			_ = h.startTogether(runs...)
			for _, r := range runs {
				_ = h.waitRunning(r, 2*time.Minute)
			}

			// Probe cross-project access across both replicas
			crossReadDenied := true
			crossWriteDenied := true
			p1ViewerR1 := h.userClientOn(h.cfg.suite.ControllerURLs[0], h.env.Projects[0].Viewer.Subject)
			p1ViewerR2 := h.userClientOn(h.cfg.suite.ControllerURLs[1], h.env.Projects[0].Viewer.Subject)
			for _, cl := range []*apiClient{p1ViewerR1, p1ViewerR2} {
				if err := cl.get(h.ctx, "/api/v1/tests/"+runs[1].ID, nil); statusOf(err) != http.StatusForbidden && statusOf(err) != http.StatusNotFound {
					crossReadDenied = false
				}
				if err := cl.post(h.ctx, "/api/v1/tests/"+runs[1].ID+"/stop", map[string]any{}, nil); statusOf(err) != http.StatusForbidden && statusOf(err) != http.StatusNotFound {
					crossWriteDenied = false
				}
			}
			// Check H11a live capacity_status leakage in GET /tests/{own}/metrics + WS
			time.Sleep(3 * time.Second)
			var mOwn map[string]any
			_ = p1ViewerR1.get(h.ctx, "/api/v1/tests/"+runs[0].ID+"/metrics", &mOwn)
			capStatusLeak := false
			if met, ok := mOwn["metrics"].(map[string]any); ok {
				if capSt, ok := met["capacity_status"].(map[string]any); ok {
					if byProto, ok := capSt["by_protocol"].(map[string]any); ok {
						if httpVUs := asFloat(byProto["http"]); httpVUs > 4 {
							capStatusLeak = true
						}
					}
				}
			}
			// Check S-A2-1 unauthenticated :9091/metrics cross-tenant test_id labels
			promCrossTenantLeak := false
			if len(h.cfg.MetricsURLs) > 0 {
				resp, err := http.Get(h.cfg.MetricsURLs[0])
				if err == nil {
					body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
					resp.Body.Close()
					text := string(body)
					if resp.StatusCode == 200 && strings.Contains(text, runs[1].ID) {
						promCrossTenantLeak = true
					}
				}
			}
			// Check domain viewer /system/inventory & /fleet/alerts access (S-A2-2) and /run-calendar
			domInvCode := 0
			if err := h.env.DomainViewer.Client.get(h.ctx, "/api/v1/system/inventory", nil); err == nil {
				domInvCode = 200
			} else {
				domInvCode = statusOf(err)
			}
			domAlertsCode := 0
			if err := h.env.DomainViewer.Client.get(h.ctx, "/api/v1/fleet/alerts", nil); err == nil {
				domAlertsCode = 200
			} else {
				domAlertsCode = statusOf(err)
			}

			for _, r := range runs {
				_, _ = h.waitTerminal(r, 3*time.Minute)
			}
			envV, tlSummary := sampler.stop()
			return map[string]any{"env": envV, "timeline_summary": tlSummary},
				map[string]any{
					"cross_project_read_denied":      crossReadDenied,
					"cross_project_write_denied":     crossWriteDenied,
					"h11a_capacity_status_leak":      capStatusLeak,
					"prom_unauth_tenant_leak":        promCrossTenantLeak,
					"domain_viewer_inventory_status": domInvCode,
					"domain_viewer_alerts_status":    domAlertsCode,
				}, envStatusOf(envV)
		})
	}
}

// --- C7: Viewer Load & Replica Consistency (H12) ----------------------------

func (h *auditHarness) runC7ViewerLoad(t *testing.T) {
	viewerCounts := []int{0, 10, 40}
	for _, p := range h.env.Projects {
		if p.ScriptIDs["c7"] == "" {
			h.createHTTPScript(p, "c7", "c7", h.closedScriptDoc("c7", 250, 20, nil))
		}
	}
	for _, vc := range viewerCounts {
		for rep := 1; rep <= h.cfg.Reps; rep++ {
			expName := filepath.Join("C7", fmt.Sprintf("viewers-%02d", vc))
			h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
				var runs []*auditRun
				var ids []string
				for i := 0; i < 12; i++ {
					p := h.env.Projects[i%len(h.env.Projects)]
					r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
						"name": fmt.Sprintf("%s-c7-v%d-r%d-i%d", h.prefix, vc, rep, i), "script_id": p.ScriptIDs["c7"], "vusers": 4, "duration": "45s",
					})
					runs = append(runs, r)
					ids = append(ids, r.ID)
				}
				sampler := h.startSampler(repDir, ids)
				defer h.quiesceAll(runs...)

				_ = h.startTogether(runs...)
				for _, r := range runs {
					_ = h.waitRunning(r, 3*time.Minute)
				}

				var viewerCmd *exec.Cmd
				viewerOut := filepath.Join(repDir, "raw", "viewers_summary.json")
				if vc > 0 {
					var specs []map[string]any
					for v := 0; v < vc; v++ {
						r := runs[v%len(runs)]
						repIdx := v % len(h.cfg.suite.ControllerURLs)
						specs = append(specs, map[string]any{
							"replica_name": fmt.Sprintf("controller-%d", repIdx+1),
							"base_url":     h.cfg.suite.ControllerURLs[repIdx],
							"test_id":      r.ID,
							"project_id":   r.Project.ID,
							"headers": map[string]string{
								"X-Auth-Request-User":     r.Project.Viewer.Subject,
								"X-APEXLoad-Proxy-Secret": h.cfg.suite.ProxySecret,
							},
						})
					}
					cfgPath := filepath.Join(repDir, "raw", "viewers.json")
					writeJSONFile(cfgPath, specs)
					viewerScript := filepath.Join(".", "audit_viewers.py")
					if _, err := os.Stat(viewerScript); err != nil {
						viewerScript = filepath.Join("scripts", "multiproject", "audit_viewers.py")
					}
					viewerCmd = exec.Command("python3", viewerScript, "--config", cfgPath, "--out", viewerOut)
					if err := viewerCmd.Start(); err != nil {
						t.Fatalf("start audit_viewers.py: %v", err)
					}
				}

				time.Sleep(15 * time.Second)
				// Mid-run leader vs follower REST /metrics divergence check
				followerActiveMetricsEmpty := 0
				if h.rep1 != nil && h.rep2 != nil {
					for _, r := range runs[:4] {
						var m1, m2 map[string]any
						_ = h.rep1.get(h.ctx, "/api/v1/tests/"+r.ID+"/metrics", &m1)
						_ = h.rep2.get(h.ctx, "/api/v1/tests/"+r.ID+"/metrics", &m2)
						l1, _ := extractMetricsHistoryStats(m1)
						l2, _ := extractMetricsHistoryStats(m2)
						if (l1 > 0 && l2 == 0) || (l2 > 0 && l1 == 0) {
							followerActiveMetricsEmpty++
						}
					}
				}

				for _, r := range runs {
					_, _ = h.waitTerminal(r, 4*time.Minute)
				}
				if viewerCmd != nil && viewerCmd.Process != nil {
					_ = viewerCmd.Process.Signal(syscall.SIGTERM)
					_ = viewerCmd.Wait()
				}
				var viewerSummary map[string]any
				if raw, err := os.ReadFile(viewerOut); err == nil {
					_ = json.Unmarshal(raw, &viewerSummary)
				}
				var fids []runFidelity
				for _, r := range runs {
					repDoc, rw, _ := h.waitReport(r, 3*time.Minute)
					fids = append(fids, h.evaluateRunFidelity(r, 16.0, repDoc, rw))
				}
				envV, tlSummary := sampler.stop()
				return map[string]any{"viewers": vc, "env": envV, "timeline_summary": tlSummary},
					map[string]any{
						"viewers":                       vc,
						"follower_active_metrics_empty": followerActiveMetricsEmpty,
						"viewer_summary":                summarizeViewerReport(viewerSummary),
						"runs":                          fids,
					}, envStatusOf(envV)
			})
		}
	}
}

func summarizeViewerReport(doc map[string]any) map[string]any {
	if doc == nil {
		return map[string]any{}
	}
	list, _ := doc["viewers"].([]any)
	var gapP99s, pollP95s []float64
	var wsFrames, pollErrs int
	for _, item := range list {
		m, _ := item.(map[string]any)
		if g := asFloat(m["ws_gap_p99_s"]); g > 0 {
			gapP99s = append(gapP99s, g)
		}
		if p := asFloat(m["poll_p95_s"]); p > 0 {
			pollP95s = append(pollP95s, p)
		}
		wsFrames += int(asFloat(m["ws_frames"]))
		if pe, ok := m["poll_errors"].(map[string]any); ok {
			for _, v := range pe {
				pollErrs += int(asFloat(v))
			}
		}
	}
	return map[string]any{
		"sessions":     len(list),
		"ws_frames":    wsFrames,
		"ws_gap_p99_s": pctFloat(gapP99s, 0.95),
		"poll_p95_s":   pctFloat(pollP95s, 0.95),
		"poll_errors":  pollErrs,
	}
}

// --- C8: Finalization Storm (H13, S-A5-1) -----------------------------------

func (h *auditHarness) runC8FinalizationStorm(t *testing.T) {
	for _, p := range h.env.Projects {
		if p.ScriptIDs["c8"] == "" {
			h.createHTTPScript(p, "c8", "c8", h.closedScriptDoc("c8", 100, 10, nil))
		}
	}
	for rep := 1; rep <= h.cfg.Reps; rep++ {
		expName := filepath.Join("C8", "finalization-storm")
		h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
			var shortRuns, survivors, all []*auditRun
			var ids []string
			for i := 0; i < 12; i++ {
				p := h.env.Projects[i%len(h.env.Projects)]
				r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
					"name": fmt.Sprintf("%s-c8-short-r%d-i%d", h.prefix, rep, i), "script_id": p.ScriptIDs["c8"], "vusers": 4, "duration": "25s",
				})
				shortRuns = append(shortRuns, r)
				all = append(all, r)
				ids = append(ids, r.ID)
			}
			for i := 0; i < 4; i++ {
				p := h.env.Projects[i%len(h.env.Projects)]
				r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
					"name": fmt.Sprintf("%s-c8-surv-r%d-i%d", h.prefix, rep, i), "script_id": p.ScriptIDs["c8"], "vusers": 4, "duration": "65s",
				})
				survivors = append(survivors, r)
				all = append(all, r)
				ids = append(ids, r.ID)
			}
			sampler := h.startSampler(repDir, ids)
			defer h.quiesceAll(all...)

			_ = h.startTogether(all...)
			for _, r := range all {
				_ = h.waitRunning(r, 3*time.Minute)
			}
			// Wait for all 12 short runs to finish near-simultaneously while survivors continue
			for _, r := range shortRuns {
				_, _ = h.waitTerminal(r, 3*time.Minute)
			}
			var shortComplete, shortFailed, reportReady int
			var reportWaits []float64
			var shortFids, survFids []runFidelity
			for _, r := range shortRuns {
				reportTimeout := 2 * time.Minute
				if r.FinalStatus == "FAILED" {
					reportTimeout = 10 * time.Second
				}
				repDoc, rw, rErr := h.waitReport(r, reportTimeout)
				if r.FinalStatus == "COMPLETE" {
					shortComplete++
				} else {
					shortFailed++
				}
				if rErr == nil {
					reportReady++
					reportWaits = append(reportWaits, rw.Seconds())
				}
				shortFids = append(shortFids, h.evaluateRunFidelity(r, 40.0, repDoc, rw))
			}
			for _, r := range survivors {
				_, _ = h.waitTerminal(r, 3*time.Minute)
				repDoc, rw, _ := h.waitReport(r, 2*time.Minute)
				survFids = append(survFids, h.evaluateRunFidelity(r, 40.0, repDoc, rw))
			}
			envV, tlSummary := sampler.stop()
			return map[string]any{"env": envV, "timeline_summary": tlSummary},
				map[string]any{
					"short_complete":      shortComplete,
					"short_failed":        shortFailed,
					"short_reports_ready": reportReady,
					"report_wait_p95_s":   pctFloat(reportWaits, 0.95),
					"report_wait_max_s":   pctFloat(reportWaits, 1.00),
					"short_runs":          shortFids,
					"survivor_runs":       survFids,
				}, envStatusOf(envV)
		})
	}
}

// --- C9: Compact Multi-Run HA Failover (H14) --------------------------------

func (h *auditHarness) runC9Failover(t *testing.T) {
	for _, p := range h.env.Projects {
		if p.ScriptIDs["c9"] == "" {
			h.createHTTPScript(p, "c9", "c9", h.closedScriptDoc("c9", 200, 10, nil))
		}
	}
	modes := []string{"sigkill-steady", "sigkill-storm", "sigterm-graceful"}
	for _, mode := range modes {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			h.t = t
			for rep := 1; rep <= h.cfg.Reps; rep++ {
				expName := filepath.Join("C9", mode)
				h.runWithValidRetry(expName, rep, func(repDir string) (map[string]any, map[string]any, string) {
					h.setGlobalMaxConcurrentTests(8)
					defer h.setGlobalMaxConcurrentTests(32)

					var contRuns, failRuns, queuedRuns, all []*auditRun
					var ids []string
					for i := 0; i < 5; i++ {
						p := h.env.Projects[i%len(h.env.Projects)]
						r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
							"name":       fmt.Sprintf("%s-c9-cont-%s-r%d-i%d", h.prefix, mode, rep, i),
							"script_id":  p.ScriptIDs["c9"],
							"vusers":     4,
							"duration":   "75s",
							"assignment": map[string]any{"mode": "auto", "failover_policy": "continue"},
						})
						contRuns = append(contRuns, r)
						all = append(all, r)
						ids = append(ids, r.ID)
					}
					for i := 0; i < 3; i++ {
						p := h.env.Projects[(i+2)%len(h.env.Projects)]
						r := h.createRunWithPayload(p, p.Editor.Client, i%2, map[string]any{
							"name":       fmt.Sprintf("%s-c9-fail-%s-r%d-i%d", h.prefix, mode, rep, i),
							"script_id":  p.ScriptIDs["c9"],
							"vusers":     4,
							"duration":   "75s",
							"assignment": map[string]any{"mode": "auto", "failover_policy": "fail"},
						})
						failRuns = append(failRuns, r)
						all = append(all, r)
						ids = append(ids, r.ID)
					}
					for i := 0; i < 4; i++ {
						p := h.env.Projects[i%len(h.env.Projects)]
						r := h.createRunWithPayload(p, p.Editor.Client, 1, map[string]any{
							"name":       fmt.Sprintf("%s-c9-q-%s-r%d-i%d", h.prefix, mode, rep, i),
							"script_id":  p.ScriptIDs["c9"],
							"vusers":     3,
							"duration":   "20s",
							"assignment": map[string]any{"mode": "auto", "failover_policy": "continue"},
						})
						queuedRuns = append(queuedRuns, r)
						all = append(all, r)
						ids = append(ids, r.ID)
					}

					sampler := h.startSampler(repDir, ids)
					defer h.quiesceAll(all...)

					active := append(append([]*auditRun(nil), contRuns...), failRuns...)
					_ = h.startTogether(active...)
					if mode != "sigkill-storm" {
						for _, r := range active {
							_ = h.waitRunning(r, 3*time.Minute)
						}
						_ = h.startTogether(queuedRuns...)
						time.Sleep(5 * time.Second)
					} else {
						time.Sleep(1500 * time.Millisecond)
						_ = h.startTogether(queuedRuns...)
					}

					leaderSvc, survivorURL := h.identifyLeaderAndSurvivor()
					leaderCID := h.composeContainerID(leaderSvc)
					faultAt := time.Now()
					if mode == "sigterm-graceful" {
						_ = exec.Command("docker", "stop", "--time", "45", leaderCID).Run()
					} else {
						_ = exec.Command("docker", "kill", "--signal", "KILL", leaderCID).Run()
					}

					// Wait for survivor to acquire leadership
					survClient := newAPIClient(survivorURL, h.admin.id)
					var takeoverS float64
					_ = eventually(h.ctx, 90*time.Second, 250*time.Millisecond, func() (bool, error) {
						var ready map[string]any
						if err := survClient.get(h.ctx, "/api/v1/system/execution-readiness", &ready); err != nil {
							return false, err
						}
						takeoverS = time.Since(faultAt).Seconds()
						return true, nil
					})

					// Wait for all active & queued runs to finish within a bounded shared deadline
					termDeadline := time.Now().Add(4 * time.Minute)
					for _, r := range all {
						rem := time.Until(termDeadline)
						if rem < 5*time.Second {
							rem = 5 * time.Second
						}
						_, _ = h.waitTerminal(r, rem)
					}

					var contComplete, failStopped, queuedComplete int
					var contFids []runFidelity
					for _, r := range contRuns {
						if r.FinalStatus == "COMPLETE" {
							contComplete++
						}
						repDoc, rw, _ := h.waitReport(r, 2*time.Minute)
						contFids = append(contFids, h.evaluateRunFidelity(r, 20.0, repDoc, rw))
					}
					for _, r := range failRuns {
						if r.FinalStatus == "FAILED" || (mode == "sigterm-graceful" && r.FinalStatus == "ABORTED") {
							failStopped++
						}
					}
					var failStatuses []string
					for _, r := range failRuns {
						failStatuses = append(failStatuses, r.FinalStatus)
					}
					for _, r := range queuedRuns {
						if r.FinalStatus == "COMPLETE" {
							queuedComplete++
						}
					}
					envV, tlSummary := sampler.stop()

					// Ensure stopped/killed controller is running again and refresh ports before next rep
					if mode == "sigterm-graceful" {
						_ = exec.Command("docker", "start", leaderCID).Run()
					}
					h.restartControllersAndRefreshEndpoints()

					return map[string]any{"mode": mode, "lost_leader": leaderSvc, "env": envV, "timeline_summary": tlSummary},
						map[string]any{
							"mode":              mode,
							"lost_leader":       leaderSvc,
							"takeover_s":        math.Round(takeoverS*1000) / 1000,
							"continue_complete": contComplete,
							"fail_stopped":      failStopped,
							"fail_statuses":     failStatuses,
							"queued_complete":   queuedComplete,
							"continue_runs":     contFids,
						}, envStatusOf(envV)
				})
			}
		})
	}
}

func (h *auditHarness) identifyLeaderAndSurvivor() (string, string) {
	if len(h.cfg.suite.ControllerURLs) >= 2 {
		for idx, u := range h.cfg.suite.ControllerURLs {
			cl := newAPIClient(u, h.admin.id)
			if err := cl.get(h.ctx, "/api/v1/system/execution-readiness", nil); err == nil {
				other := h.cfg.suite.ControllerURLs[1-idx]
				return fmt.Sprintf("controller-%d", idx+1), other
			}
		}
	}
	return "controller-1", h.cfg.suite.ControllerURLs[1]
}

func envStatusOf(envV map[string]any) string {
	if envV == nil {
		return "INVALID"
	}
	if s, ok := envV["status"].(string); ok && s != "" {
		return s
	}
	return "INVALID"
}

func openStalledWebSockets(baseURL, testID, projectID, subject, proxySecret string, n int) []io.Closer {
	var closers []io.Closer
	for i := 0; i < n; i++ {
		if c := dialStalledWS(baseURL, testID, projectID, subject, proxySecret); c != nil {
			closers = append(closers, c)
		}
	}
	return closers
}

func dialStalledWS(baseURL, testID, projectID, subject, proxySecret string) io.Closer {
	hostPort := strings.TrimPrefix(strings.TrimPrefix(baseURL, "http://"), "https://")
	conn, err := net.DialTimeout("tcp", hostPort, 5*time.Second)
	if err != nil {
		return nil
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(1024)
	}
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	wsKey := base64.StdEncoding.EncodeToString(keyBytes[:])
	wsPath := "/api/v1/ws?project_id=" + projectID
	if testID != "" {
		wsPath = "/api/v1/ws?test_id=" + testID + "&project_id=" + projectID
	}
	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\n"+
			"Host: %s\r\n"+
			"Upgrade: websocket\r\n"+
			"Connection: Upgrade\r\n"+
			"Sec-WebSocket-Key: %s\r\n"+
			"Sec-WebSocket-Version: 13\r\n"+
			"Origin: http://%s\r\n"+
			"X-Auth-Request-User: %s\r\n"+
			"X-APEXLoad-Proxy-Secret: %s\r\n\r\n",
		wsPath, hostPort, wsKey, hostPort, subject, proxySecret,
	)
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil
	}
	// Read only the 101 handshake line/headers, then stop reading so the kernel
	// TCP receive buffer fills and Hub.Run's non-blocking send overflows.
	buf := make([]byte, 1024)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := conn.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "101 ") {
		_ = conn.Close()
		return nil
	}
	_ = conn.SetReadDeadline(time.Time{})
	return conn
}
