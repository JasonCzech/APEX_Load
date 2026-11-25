package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

type section7FaultTarget struct {
	baseURL       string
	runID         string
	loadToken     string
	observerToken string
}

type section7FaultSnapshot struct {
	TargetRequests uint64 `json:"target_requests"`
}

type safeLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startSection7ApexfaultTarget(t *testing.T) section7FaultTarget {
	t.Helper()
	binDir := t.TempDir()
	targetBin := filepath.Join(binDir, "apexfault-target")
	if runtime.GOOS == "windows" {
		targetBin += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", targetBin, ".")
	buildCmd.Dir = filepath.Join("..", "..", "cmd", "apexfault-target")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build cmd/apexfault-target: %v\n%s", err, out)
	}

	const (
		runID         = "0123456789abcdef"
		loadToken     = "section7-load-token-0123456789abcdef0123456789"
		observerToken = "section7-observer-token-0123456789abcdef012345"
	)
	cfgPath := filepath.Join(binDir, "target.json")
	cfgBytes, err := json.Marshal(map[string]string{
		"run_id":         runID,
		"load_token":     loadToken,
		"observer_token": observerToken,
	})
	if err != nil {
		t.Fatalf("marshal target config: %v", err)
	}
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatalf("write target config: %v", err)
	}

	stopProcess := func(cmd *exec.Cmd, cancel context.CancelFunc) {
		defer cancel()
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			cancel()
			<-done
		}
	}

	client := &http.Client{Timeout: 500 * time.Millisecond}
	var lastFailure error
	for attempt := 0; attempt < 3; attempt++ {
		ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
		if listenErr != nil {
			lastFailure = fmt.Errorf("attempt %d listen: %w", attempt+1, listenErr)
			continue
		}
		listenAddr := ln.Addr().String()
		_ = ln.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, targetBin, "-config", cfgPath, "-listen", listenAddr)
		logBuf := &safeLogBuffer{}
		cmd.Stdout = logBuf
		cmd.Stderr = logBuf
		if startErr := cmd.Start(); startErr != nil {
			cancel()
			lastFailure = fmt.Errorf("attempt %d start: %w", attempt+1, startErr)
			continue
		}

		baseURL := "http://" + listenAddr
		deadline := time.Now().Add(5 * time.Second)
		healthy := false
		for time.Now().Before(deadline) {
			resp, reqErr := client.Get(baseURL + "/healthz")
			if reqErr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusNoContent {
					healthy = true
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		if healthy {
			t.Cleanup(func() { stopProcess(cmd, cancel) })
			return section7FaultTarget{
				baseURL:       baseURL,
				runID:         runID,
				loadToken:     loadToken,
				observerToken: observerToken,
			}
		}
		stopProcess(cmd, cancel)
		lastFailure = fmt.Errorf("attempt %d healthz timeout: logs=%s", attempt+1, logBuf.String())
	}
	t.Fatalf("apexfault-target failed to become healthy: %v", lastFailure)
	return section7FaultTarget{}
}

func (ft section7FaultTarget) querySnapshot(t *testing.T, testID string) section7FaultSnapshot {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ft.baseURL+"/snapshot", nil)
	if err != nil {
		t.Fatalf("new snapshot request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+ft.observerToken)
	req.Header.Set("X-Apexload-Fault-Test", testID)
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("snapshot GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot status = %d, body=%s", resp.StatusCode, body)
	}
	var snap section7FaultSnapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatalf("decode snapshot: %v body=%s", err, body)
	}
	return snap
}

func waitForSingleUserDebugTerminalHTTP(t *testing.T, server *Server, sessionID string) *ScriptDebugSession {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+sessionID, nil))
		if rec.Code == http.StatusOK {
			var resp ScriptDebugSessionResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err == nil && resp.Session != nil {
				if replaySessionStatusTerminal(resp.Session.Status) && resp.Session.FinalReport != nil {
					return resp.Session
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for single-user debug session %s", sessionID)
	return nil
}

func TestSection7ConcurrencyApexfaultTargetIndependentCounts(t *testing.T) {
	ft := startSection7ApexfaultTarget(t)
	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	makeScript := func(testID string, delayMS int) map[string]any {
		cfg := map[string]any{"base_url": ft.baseURL}
		if delayMS > 0 {
			cfg["pacing"] = map[string]any{"type": "fixed_delay", "delay_ms": delayMS}
		}
		return map[string]any{
			"name":     "Fault Target " + testID,
			"version":  "1.0.0",
			"protocol": "http",
			"config":   cfg,
			"actions": []map[string]any{{
				"name":   "load-hit",
				"type":   "GET",
				"method": "GET",
				"target": "/load",
				"headers": map[string]string{
					"Authorization":         "Bearer " + ft.loadToken,
					"X-Apexload-Fault-Run":  ft.runID,
					"X-Apexload-Fault-Test": testID,
				},
			}},
		}
	}

	t.Run("iterations", func(t *testing.T) {
		sid := uuid.NewString()
		testID := "section7-iters"
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        "proj-s7-fault-iters",
			"replay_session_id": sid,
			"script":            makeScript(testID, 0),
			"concurrency": map[string]any{
				"vusers": 4,
				"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 5},
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
		}
		sess := waitForConcurrencyTerminalHTTP(t, server, sid)
		sum := sess.Concurrency.Summary
		if sum == nil || sum.Outcome != "passed" {
			t.Fatalf("unexpected outcome=%+v", sum)
		}
		snap := ft.querySnapshot(t, testID)
		if snap.TargetRequests != 20 || sum.Totals.Requests != int64(snap.TargetRequests) {
			t.Fatalf("iterations summary.Totals.Requests=%d vs apexfault-target=%d (want 20)", sum.Totals.Requests, snap.TargetRequests)
		}
	})

	t.Run("duration", func(t *testing.T) {
		sid := uuid.NewString()
		testID := "section7-dur"
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        "proj-s7-fault-dur",
			"replay_session_id": sid,
			"script":            makeScript(testID, 1100),
			"concurrency": map[string]any{
				"vusers": 4,
				"stop":   map[string]any{"mode": "duration", "duration_seconds": 3},
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
		}
		sess := waitForConcurrencyTerminalHTTP(t, server, sid)
		sum := sess.Concurrency.Summary
		if sum == nil || sum.Outcome != "passed" {
			t.Fatalf("unexpected outcome=%+v", sum)
		}
		snap := ft.querySnapshot(t, testID)
		inFlightExcluded := int64(snap.TargetRequests) - (sum.Totals.Requests + sum.Totals.RequestInterrupted)
		if sum.Totals.Requests < 8 || inFlightExcluded < 0 || inFlightExcluded > 4 || sum.Totals.RequestInterrupted > 4 {
			t.Fatalf("duration summary.Totals.Requests=%d interrupted=%d vs apexfault-target=%d (inFlightExcluded=%d)", sum.Totals.Requests, sum.Totals.RequestInterrupted, snap.TargetRequests, inFlightExcluded)
		}
	})

	t.Run("stopped", func(t *testing.T) {
		sid := uuid.NewString()
		testID := "section7-stop"
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        "proj-s7-fault-stop",
			"replay_session_id": sid,
			"script":            makeScript(testID, 250),
			"concurrency": map[string]any{
				"vusers": 4,
				"stop":   map[string]any{"mode": "duration", "duration_seconds": 12},
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
		}

		deadline := time.Now().Add(5 * time.Second)
		sawTraffic := false
		for time.Now().Before(deadline) {
			if snap := ft.querySnapshot(t, testID); snap.TargetRequests >= 4 {
				sawTraffic = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !sawTraffic {
			t.Fatalf("apexfault-target never observed >= 4 requests before stop (last=%+v)", ft.querySnapshot(t, testID))
		}
		stopRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+sid+"/stop", nil)
		if stopRec.Code != http.StatusOK && stopRec.Code != http.StatusAccepted {
			t.Fatalf("stop status=%d body=%s", stopRec.Code, stopRec.Body.String())
		}
		sess := waitForConcurrencyTerminalHTTP(t, server, sid)
		sum := sess.Concurrency.Summary
		if sum == nil || sum.Outcome != "stopped" {
			t.Fatalf("unexpected stopped outcome=%+v", sum)
		}
		snap := ft.querySnapshot(t, testID)
		if snap.TargetRequests < 4 || sum.Totals.RequestInterrupted != 0 || sum.Totals.Requests != int64(snap.TargetRequests) {
			t.Fatalf("stopped summary.Totals.Requests=%d interrupted=%d vs apexfault-target=%d", sum.Totals.Requests, sum.Totals.RequestInterrupted, snap.TargetRequests)
		}
	})
}

func TestSection7ConcurrencyUniqueDataContentionFixture(t *testing.T) {
	var (
		inFlight atomic.Int64
		seenMu   sync.Mutex
		seen     []string
	)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Query().Get("u")
		seenMu.Lock()
		seen = append(seen, tok)
		seenMu.Unlock()

		cur := inFlight.Add(1)
		time.Sleep(45 * time.Millisecond)
		after := inFlight.Load()
		inFlight.Add(-1)

		if cur > 1 || after > 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("concurrent contention on non-thread-safe endpoint"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "section7-race-unique-script",
		Name:      "Section 7 Contention",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: "proj-s7-race",
		Config:    dsl.ScriptConfig{BaseURL: target.URL},
		Parameters: []dsl.Parameter{{
			Name:         "user_tok",
			Type:         "list",
			Selection:    "unique",
			Update:       "once",
			OnExhaustion: "error",
			Values:       []string{"tok1", "tok2", "tok3", "tok4", "tok5"},
		}},
		Actions: []dsl.Action{{
			Name:   "Contended Step",
			Type:   "GET",
			Method: "GET",
			Target: "/?u={{param.user_tok}}",
		}},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}

	// 1) Single-user run uses tok1 sequentially with zero contention -> passes.
	singleSID := uuid.NewString()
	singleRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/sessions", map[string]any{
		"project_id":        "proj-s7-race",
		"replay_session_id": singleSID,
	})
	if singleRec.Code != http.StatusOK {
		t.Fatalf("single-user start=%d body=%s", singleRec.Code, singleRec.Body.String())
	}
	singleSess := waitForSingleUserDebugTerminalHTTP(t, server, singleSID)
	if singleSess.Status != ScriptDebugCompleted || singleSess.FinalReport == nil || !singleSess.FinalReport.Success {
		t.Fatalf("single-user run failed unexpectedly: status=%s report=%+v", singleSess.Status, singleSess.FinalReport)
	}

	// Reset seen tokens before 4-VUser run (4 VUsers x 1 iter = 4 unique rows <= 5 available).
	seenMu.Lock()
	seen = nil
	seenMu.Unlock()

	concSID := uuid.NewString()
	concRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/sessions", map[string]any{
		"project_id":        "proj-s7-race",
		"replay_session_id": concSID,
		"concurrency": map[string]any{
			"vusers": 4,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if concRec.Code != http.StatusOK {
		t.Fatalf("concurrency start=%d body=%s", concRec.Code, concRec.Body.String())
	}
	concSess := waitForConcurrencyTerminalHTTP(t, server, concSID)
	sum := concSess.Concurrency.Summary
	if sum == nil || sum.Outcome != "failed" {
		t.Fatalf("expected concurrency failure on non-thread-safe endpoint, got %+v", sum)
	}
	if len(sum.ErrorGroups) != 1 {
		t.Fatalf("expected 1 grouped error row, got %d: %+v", len(sum.ErrorGroups), sum.ErrorGroups)
	}

	// Attribution check: ErrorGroups[0].VUsersAffected must equal exact failed VUsers in VUserRows.
	var failedRowVUsers []int
	for _, row := range sum.VUserRows {
		if row.Failures > 0 {
			failedRowVUsers = append(failedRowVUsers, row.VUserID)
		}
	}
	sort.Ints(failedRowVUsers)
	groupVUsers := append([]int(nil), sum.ErrorGroups[0].VUsersAffected...)
	sort.Ints(groupVUsers)
	if len(failedRowVUsers) == 0 || !slices.Equal(failedRowVUsers, groupVUsers) {
		t.Fatalf("error group VUser attribution mismatch: failedRows=%v vs groupVUsers=%v", failedRowVUsers, groupVUsers)
	}
	if sum.ErrorGroups[0].Action != "Contended Step" || sum.ErrorGroups[0].StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unexpected error group fields: %+v", sum.ErrorGroups[0])
	}

	// Unique parameter integrity: 4 VUsers received 4 strictly disjoint tokens.
	seenMu.Lock()
	gotTokens := append([]string(nil), seen...)
	seenMu.Unlock()
	if len(gotTokens) != 4 {
		t.Fatalf("expected 4 requests, got %d (%v)", len(gotTokens), gotTokens)
	}
	uniq := make(map[string]struct{}, len(gotTokens))
	for _, tok := range gotTokens {
		if tok == "" {
			t.Fatalf("empty unique token observed in %v", gotTokens)
		}
		if _, dup := uniq[tok]; dup {
			t.Fatalf("duplicate unique token %q across VUsers (%v)", tok, gotTokens)
		}
		uniq[tok] = struct{}{}
	}
}

func TestSection7ConcurrencyRuntimeSettingsTimelineAndThinkTime(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	runWithThinkMode := func(thinkMode string) *ScriptDebugConcurrencySummary {
		server := NewServer(ServerConfig{})
		defer server.scriptDebug.Close()
		sid := uuid.NewString()
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        "proj-s7-timeline",
			"replay_session_id": sid,
			"script": map[string]any{
				"name":     "Section 7 Timeline Pacing & Think",
				"version":  "1.0.0",
				"protocol": "http",
				"config": map[string]any{
					"base_url":   target.URL,
					"pacing":     map[string]any{"type": "fixed_delay", "delay_ms": 400},
					"think_time": map[string]any{"type": "fixed", "min_percent": 100, "max_percent": 100, "mean_ms": 450},
				},
				"actions": []map[string]any{
					{"name": "step-1", "type": "GET", "method": "GET", "target": "/a", "think_time": map[string]any{"type": "fixed", "mean_ms": 450}, "think_time_after": true},
					{"name": "step-2", "type": "GET", "method": "GET", "target": "/b"},
				},
			},
			"concurrency": map[string]any{
				"vusers":     2,
				"think_time": thinkMode,
				"stop":       map[string]any{"mode": "iterations", "iterations_per_vuser": 3},
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("think=%s start=%d body=%s", thinkMode, rec.Code, rec.Body.String())
		}
		sess := waitForConcurrencyTerminalHTTP(t, server, sid)
		if sess.Concurrency.Summary == nil || sess.Concurrency.Summary.Outcome != "passed" {
			t.Fatalf("think=%s failed: %+v", thinkMode, sess.Concurrency.Summary)
		}
		return sess.Concurrency.Summary
	}

	scriptSum := runWithThinkMode("script")
	ignoreSum := runWithThinkMode("ignore")

	// With 2 VUsers x 3 iters (2 fixed 400ms pacing gaps = 800ms) + 3 * 450ms think times = ~2150ms total.
	nonZeroBuckets := 0
	var bucketReqTotal int64
	for _, b := range scriptSum.Timeline {
		if b.Requests > 0 {
			nonZeroBuckets++
		}
		bucketReqTotal += b.Requests
	}
	if len(scriptSum.Timeline) < 2 || nonZeroBuckets < 2 {
		t.Fatalf("expected >= 2 non-zero 1s timeline buckets matching pacing+think spacing, got %d of %d (%+v)", nonZeroBuckets, len(scriptSum.Timeline), scriptSum.Timeline)
	}
	if bucketReqTotal != scriptSum.Totals.Requests {
		t.Fatalf("timeline bucket request total (%d) != summary.Totals.Requests (%d)", bucketReqTotal, scriptSum.Totals.Requests)
	}
	if ignoreSum.ElapsedMs < 750 {
		t.Fatalf("ignore mode elapsed=%.2fms < 750ms; fixed pacing was not preserved cleanly", ignoreSum.ElapsedMs)
	}
	if scriptSum.ElapsedMs < 2050 {
		t.Fatalf("expected script think time elapsed (%.2fms) >= 2050ms", scriptSum.ElapsedMs)
	}
	if !raceDetectorEnabled && (ignoreSum.ElapsedMs >= 1500 || scriptSum.ElapsedMs <= ignoreSum.ElapsedMs) {
		t.Fatalf("expected ignore elapsed (%.2fms) < 1500ms and < script elapsed (%.2fms)", ignoreSum.ElapsedMs, scriptSum.ElapsedMs)
	}
}

func TestSection7ConcurrencyLimitsAndEnvOverrides(t *testing.T) {
	// Ensure clean default limits across all six concurrency limit overrides.
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_VUSERS", "")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION_SECONDS", "")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION", "")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_ITERATIONS", "")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_PER_PROJECT", "")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_ACTIVE", "")

	release1 := make(chan struct{})
	release2 := make(chan struct{})
	var release1Once, release2Once sync.Once
	entered1 := make(chan struct{}, 8)
	entered2 := make(chan struct{}, 8)
	enteredFast := make(chan struct{}, 64)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fast":
			select {
			case enteredFast <- struct{}{}:
			default:
			}
		case "/block-1":
			select {
			case entered1 <- struct{}{}:
			default:
			}
			select {
			case <-release1:
			case <-r.Context().Done():
			}
		case "/block-2":
			select {
			case entered2 <- struct{}{}:
			default:
			}
			select {
			case <-release2:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer func() {
		release1Once.Do(func() { close(release1) })
		release2Once.Do(func() { close(release2) })
		target.Close()
	}()

	waitForEntered := func(ch <-chan struct{}, label string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for target request (%s)", label)
		}
	}

	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	waitForWorkerDrained := func(sessionID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			server.scriptDebug.mu.RLock()
			sess := server.scriptDebug.sessions[sessionID]
			server.scriptDebug.mu.RUnlock()
			if sess == nil {
				return
			}
			sess.mu.Lock()
			finished := sess.workerHasFinishedLocked()
			sess.mu.Unlock()
			if finished {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for worker finish cleanup on session %s", sessionID)
	}

	makePathScript := func(path string, delayMS int) map[string]any {
		cfg := map[string]any{"base_url": target.URL}
		if delayMS > 0 {
			cfg["pacing"] = map[string]any{"type": "fixed_delay", "delay_ms": delayMS}
		}
		return map[string]any{
			"name":     "Section7 Limits",
			"version":  "1.0.0",
			"protocol": "http",
			"config":   cfg,
			"actions":  []map[string]any{{"name": "hit", "type": "GET", "method": "GET", "target": path}},
		}
	}

	// 1) > 50 VUsers and > 10 minutes refused with clear messages under default ceilings.
	overVU := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id": "proj-s7-limits",
		"script":     makePathScript("/block-1", 0),
		"concurrency": map[string]any{
			"vusers": 51,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if overVU.Code != http.StatusBadRequest || !strings.Contains(overVU.Body.String(), "50") {
		t.Fatalf("vusers=51 status=%d body=%s, want 400 naming ceiling 50", overVU.Code, overVU.Body.String())
	}

	overDur := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id": "proj-s7-limits",
		"script":     makePathScript("/block-1", 0),
		"concurrency": map[string]any{
			"vusers": 2,
			"stop":   map[string]any{"mode": "duration", "duration_seconds": 601},
		},
	})
	if overDur.Code != http.StatusBadRequest || !strings.Contains(overDur.Body.String(), "600") {
		t.Fatalf("duration=601 status=%d body=%s, want 400 naming ceiling 600", overDur.Code, overDur.Body.String())
	}

	// 2) Second active run in the same project is refused cleanly while first runs.
	sid1 := uuid.NewString()
	run1 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-s7-limits",
		"replay_session_id": sid1,
		"script":            makePathScript("/block-1", 0),
		"concurrency": map[string]any{
			"vusers": 2,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if run1.Code != http.StatusOK {
		t.Fatalf("run1 start=%d body=%s", run1.Code, run1.Body.String())
	}
	waitForEntered(entered1, "run1 initial slot block")

	run2 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-s7-limits",
		"replay_session_id": uuid.NewString(),
		"script":            makePathScript("/block-1", 0),
		"concurrency": map[string]any{
			"vusers": 2,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if run2.Code != http.StatusBadRequest || !strings.Contains(run2.Body.String(), "already has") {
		t.Fatalf("second active project run status=%d body=%s, want 400", run2.Code, run2.Body.String())
	}

	// Release run1 and wait for full worker drain before testing raised environment ceilings.
	release1Once.Do(func() { close(release1) })
	waitForConcurrencyTerminalHTTP(t, server, sid1)
	waitForWorkerDrained(sid1)

	// 3) Raise ceilings via environment variables and verify previously refused settings work end-to-end.
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_VUSERS", "60")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION_SECONDS", "900")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_PER_PROJECT", "2")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_ACTIVE", "4")

	pf := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", map[string]any{
		"project_id": "proj-s7-limits",
		"script":     makePathScript("/fast", 50),
		"concurrency": map[string]any{
			"vusers": 55,
			"stop":   map[string]any{"mode": "duration", "duration_seconds": 700},
		},
	})
	if pf.Code != http.StatusOK {
		t.Fatalf("raised preflight status=%d body=%s", pf.Code, pf.Body.String())
	}
	var pfResp ScriptDebugConcurrencyPreflightResponse
	if err := json.Unmarshal(pf.Body.Bytes(), &pfResp); err != nil {
		t.Fatal(err)
	}
	if !pfResp.Valid || pfResp.Limits.MaxVUsers != 60 || pfResp.Limits.MaxDurationSeconds != 900 || pfResp.Limits.MaxPerProject != 2 {
		t.Fatalf("raised preflight limits mismatch: %+v", pfResp)
	}

	// Start and stop an actual session exceeding default 50 VUsers & 600s ceilings.
	raisedBigSID := uuid.NewString()
	raisedBigStart := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-s7-limits",
		"replay_session_id": raisedBigSID,
		"script":            makePathScript("/fast", 50),
		"concurrency": map[string]any{
			"vusers": 55,
			"stop":   map[string]any{"mode": "duration", "duration_seconds": 700},
		},
	})
	if raisedBigStart.Code != http.StatusOK {
		t.Fatalf("raised 55-VU 700s session start=%d body=%s", raisedBigStart.Code, raisedBigStart.Body.String())
	}
	waitForEntered(enteredFast, "raised 55-VU 700s session")
	stopBig := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+raisedBigSID+"/stop", nil)
	if stopBig.Code != http.StatusOK && stopBig.Code != http.StatusAccepted {
		t.Fatalf("stop raised 55-VU session status=%d body=%s", stopBig.Code, stopBig.Body.String())
	}
	waitForConcurrencyTerminalHTTP(t, server, raisedBigSID)
	waitForWorkerDrained(raisedBigSID)

	// Two concurrent runs in the same project now succeed simultaneously under MAX_PER_PROJECT=2.
	raisedSID1 := uuid.NewString()
	raisedSID2 := uuid.NewString()
	r1 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-s7-limits",
		"replay_session_id": raisedSID1,
		"script":            makePathScript("/block-2", 0),
		"concurrency": map[string]any{
			"vusers": 2,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if r1.Code != http.StatusOK {
		t.Fatalf("raised concurrent run1 failed: status=%d body=%s", r1.Code, r1.Body.String())
	}
	waitForEntered(entered2, "r1 vuser-0 active")
	waitForEntered(entered2, "r1 vuser-1 active")

	r2 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-s7-limits",
		"replay_session_id": raisedSID2,
		"script":            makePathScript("/block-2", 0),
		"concurrency": map[string]any{
			"vusers": 2,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if r2.Code != http.StatusOK {
		t.Fatalf("raised concurrent run2 failed: status=%d body=%s", r2.Code, r2.Body.String())
	}
	waitForEntered(entered2, "r2 vuser-0 active")
	waitForEntered(entered2, "r2 vuser-1 active")
	r3 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-s7-limits",
		"replay_session_id": uuid.NewString(),
		"script":            makePathScript("/block-2", 0),
		"concurrency": map[string]any{
			"vusers": 2,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if r3.Code != http.StatusBadRequest || !strings.Contains(r3.Body.String(), "limit 2") {
		t.Fatalf("third active project run status=%d body=%s, want 400 naming limit 2", r3.Code, r3.Body.String())
	}
	release2Once.Do(func() { close(release2) })
	waitForConcurrencyTerminalHTTP(t, server, raisedSID1)
	waitForConcurrencyTerminalHTTP(t, server, raisedSID2)
}

func runSection7EngineSinkLatencyPair(t *testing.T, targetURL string, targetHits *atomic.Int64, vusers int, iterations int, captureOn bool) (time.Duration, int64) {
	t.Helper()
	script := &dsl.Script{
		Name:     "Section7 Engine Latency",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: targetURL,
			RunLogic: dsl.RunLogicConfig{
				WorkloadModel:   "closed",
				TerminationMode: dsl.TerminationIterations,
				Iterations:      iterations,
			},
			ErrorHandling: dsl.ErrorHandlingConfig{
				ContinueOnError: dsl.ContinueOnErrorValue(true),
			},
		},
		Actions: []dsl.Action{{
			Name:   "fast-ok",
			Type:   "GET",
			Method: "GET",
			Target: "/ok",
		}},
	}
	redactionCfg, err := engine.NewRedactionConfig(nil)
	if err != nil {
		t.Fatalf("NewRedactionConfig: %v", err)
	}
	groupCfg := engine.GroupConfig{
		Name:            "s7-bench",
		Script:          script,
		VUsers:          vusers,
		RunID:           "s7-bench-run",
		RedactionConfig: redactionCfg,
	}
	if captureOn {
		sess := &ScriptDebugSession{ID: uuid.NewString(), Mode: "concurrency", LogLevel: "info"}
		retention := newConcurrencyRetentionBuffer(
			defaultScriptDebugConcurrencyMaxEvents,
			defaultScriptDebugConcurrencyMaxEventBytes,
			defaultScriptDebugConcurrencyFailureReserve,
			defaultScriptDebugConcurrencyMaxLogs,
			defaultScriptDebugConcurrencyMaxLogBytes,
		)
		sink := newScriptDebugConcurrencySink(nil, sess, vusers, 3, time.Now(), 0, "info", redactionCfg, retention)
		groupCfg.ResultSink = sink
		groupCfg.IterationSink = sink
		groupCfg.LogHandler = sink.NewLogHandler()
		groupCfg.DebugEvidence = &engine.DebugEvidenceOptions{
			SampledVUsers: 3,
			HAROptions:    engine.DefaultDebugReplayHAROptions(),
			Sink:          sink,
		}
	}

	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		TerminationMode:      dsl.TerminationIterations,
		MaxRetainedSnapshots: 2,
		Groups:               []engine.GroupConfig{groupCfg},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup(capture=%t): %v", captureOn, err)
	}
	beforeHits := targetHits.Load()
	start := time.Now()
	_, err = mge.Run(context.Background())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("MultiGroup.Run(capture=%t): %v", captureOn, err)
	}
	totalReqs := targetHits.Load() - beforeHits
	return elapsed, totalReqs
}

func currentHeapAllocMiB() float64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(ms.HeapAlloc) / (1024 * 1024)
}

func buildConcurrencyCursorURL(sid string, eventsAfter int, logsAfter int64) string {
	reqURL := "/api/v1/script-debug/sessions/" + sid
	if eventsAfter < 0 && logsAfter < 0 {
		return reqURL
	}
	params := make([]string, 0, 2)
	if eventsAfter >= 0 {
		params = append(params, fmt.Sprintf("events_after=%d", eventsAfter))
	}
	if logsAfter >= 0 {
		params = append(params, fmt.Sprintf("logs_after=%d", logsAfter))
	}
	return reqURL + "?" + strings.Join(params, "&")
}

func runSection7DirectSinkPerOpMs(vusers, iters int) float64 {
	redactionCfg, _ := engine.NewRedactionConfig(nil)
	sess := &ScriptDebugSession{ID: uuid.NewString(), Mode: "concurrency", LogLevel: "info"}
	retention := newConcurrencyRetentionBuffer(
		defaultScriptDebugConcurrencyMaxEvents,
		defaultScriptDebugConcurrencyMaxEventBytes,
		defaultScriptDebugConcurrencyFailureReserve,
		defaultScriptDebugConcurrencyMaxLogs,
		defaultScriptDebugConcurrencyMaxLogBytes,
	)
	now := time.Now()
	sink := newScriptDebugConcurrencySink(nil, sess, vusers, 3, now, 0, "info", redactionCfg, retention)

	start := time.Now()
	var wg sync.WaitGroup
	for vu := 0; vu < vusers; vu++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			v := id
			for it := 1; it <= iters; it++ {
				_ = sink.RecordResult(&protocol.Result{
					VUserID:    v,
					Iteration:  int64(it),
					Phase:      "action",
					ActionName: "fast-ok",
					StatusCode: http.StatusOK,
					Success:    true,
					StartTime:  now,
					Duration:   time.Millisecond,
				})
				sink.RecordDebugActionEvent(engine.ReplayActionEvent{
					VUserID:      &v,
					RunIteration: it,
					Phase:        "action",
					ActionName:   "fast-ok",
					StatusCode:   http.StatusOK,
					Success:      true,
					StartedAt:    now,
					CompletedAt:  now.Add(time.Millisecond),
					DurationMs:   1.0,
				})
			}
		}(vu)
	}
	wg.Wait()
	elapsed := time.Since(start)
	totalOps := vusers * iters
	return float64(elapsed.Microseconds()) / 1000.0 / float64(totalOps)
}

func TestSection7Concurrency50VUsersMemoryBoundAndSinkOverhead(t *testing.T) {
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	// 1) Sink capture-on (3 sampled VUsers + logs + iterations) vs capture-off latency check across interleaved 50-VUser trials.
	_, _ = runSection7EngineSinkLatencyPair(t, target.URL, &targetHits, 50, 10, true)
	_, _ = runSection7EngineSinkLatencyPair(t, target.URL, &targetHits, 50, 10, false)

	var captureOnTotal, captureOffTotal time.Duration
	var captureOnReqs, captureOffReqs int64
	const (
		itersPerTrial = 40
		latencyRounds = 5
	)
	roundDeltas := make([]float64, 0, latencyRounds)
	for round := 0; round < latencyRounds; round++ {
		var dOn, dOff time.Duration
		var rOn, rOff int64
		if round%2 == 0 {
			dOn, rOn = runSection7EngineSinkLatencyPair(t, target.URL, &targetHits, 50, itersPerTrial, true)
			dOff, rOff = runSection7EngineSinkLatencyPair(t, target.URL, &targetHits, 50, itersPerTrial, false)
		} else {
			dOff, rOff = runSection7EngineSinkLatencyPair(t, target.URL, &targetHits, 50, itersPerTrial, false)
			dOn, rOn = runSection7EngineSinkLatencyPair(t, target.URL, &targetHits, 50, itersPerTrial, true)
		}
		captureOnTotal += dOn
		captureOffTotal += dOff
		captureOnReqs += rOn
		captureOffReqs += rOff
		if rOn > 0 && rOff > 0 {
			roundOnMs := float64(dOn.Microseconds()) / 1000.0 / float64(rOn)
			roundOffMs := float64(dOff.Microseconds()) / 1000.0 / float64(rOff)
			roundDeltas = append(roundDeltas, roundOnMs-roundOffMs)
		}
	}
	if captureOnReqs == 0 || captureOffReqs == 0 || len(roundDeltas) != latencyRounds {
		t.Fatalf("expected non-zero requests in all latency rounds: on=%d off=%d deltas=%d", captureOnReqs, captureOffReqs, len(roundDeltas))
	}
	sort.Float64s(roundDeltas)
	medianDeltaPerReqMs := roundDeltas[len(roundDeltas)/2]
	perReqOnMs := float64(captureOnTotal.Microseconds()) / 1000.0 / float64(captureOnReqs)
	perReqOffMs := float64(captureOffTotal.Microseconds()) / 1000.0 / float64(captureOffReqs)
	directSinkMs := runSection7DirectSinkPerOpMs(50, 100)
	t.Logf("Section7 50-VUser sink latency: capture_on=%v (%d reqs, %.4f ms/req) capture_off=%v (%d reqs, %.4f ms/req) medianDelta=%.4f ms/req directSink=%.4f ms/req",
		captureOnTotal, captureOnReqs, perReqOnMs, captureOffTotal, captureOffReqs, perReqOffMs, medianDeltaPerReqMs, directSinkMs)
	if !raceDetectorEnabled && medianDeltaPerReqMs > 0.35 {
		t.Fatalf("sink added excessive per-request median latency: %.4f ms/req (> 0.35 ms/req)", medianDeltaPerReqMs)
	}
	if !raceDetectorEnabled && directSinkMs > 0.35 {
		t.Fatalf("direct 50-goroutine sink latency exceeded bound: %.4f ms/req (> 0.35 ms/req)", directSinkMs)
	}

	// 2) Full-controller 50-VUser memory bound check (10 sampled VUsers x 6 actions x 100 iters = 6,000 events > 5,000 cap).
	runFullController50VU := func(iters int) (*ScriptDebugConcurrencySummary, float64) {
		server := NewServer(ServerConfig{})
		defer server.scriptDebug.Close()
		sid := uuid.NewString()
		actions := make([]dsl.Action, 0, 6)
		for i := 1; i <= 6; i++ {
			actions = append(actions, dsl.Action{
				Name:   fmt.Sprintf("get-ok-%d", i),
				Type:   "GET",
				Method: "GET",
				Target: "/ok",
			})
		}
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        fmt.Sprintf("proj-s7-mem-%d", iters),
			"replay_session_id": sid,
			"script":            basicHTTPEchoScript(target.URL, actions),
			"concurrency": map[string]any{
				"vusers":  50,
				"capture": map[string]any{"sampled_vusers": 10},
				"stop":    map[string]any{"mode": "iterations", "iterations_per_vuser": iters},
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("start 50-VU (%d iters) = %d %s", iters, rec.Code, rec.Body.String())
		}
		var sum *ScriptDebugConcurrencySummary
		eventsAfter, logsAfter := -1, int64(-1)
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			g := httptest.NewRecorder()
			reqURL := buildConcurrencyCursorURL(sid, eventsAfter, logsAfter)
			server.mux.ServeHTTP(g, httptest.NewRequest(http.MethodGet, reqURL, nil))
			if g.Code != http.StatusOK {
				t.Fatalf("50-VU (%d iters) GET %s = %d %s", iters, reqURL, g.Code, g.Body.String())
			}
			var resp ScriptDebugSessionResponse
			if err := json.Unmarshal(g.Body.Bytes(), &resp); err == nil && resp.Session != nil {
				for _, ev := range resp.Session.Events {
					if ev.EventIndex > eventsAfter {
						eventsAfter = ev.EventIndex
					}
				}
				for _, lg := range resp.Session.Logs {
					if lg.Seq > logsAfter {
						logsAfter = lg.Seq
					}
				}
				if replaySessionStatusTerminal(resp.Session.Status) && resp.Session.Concurrency != nil && resp.Session.Concurrency.Summary != nil {
					sum = resp.Session.Concurrency.Summary
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		if sum == nil {
			t.Fatalf("50-VU (%d iters) session %s did not finish within 60s", iters, sid)
		}
		heapAfter := currentHeapAllocMiB()
		if sum.Outcome != "passed" {
			t.Fatalf("50-VU (%d iters) failed: %+v", iters, sum)
		}
		return sum, heapAfter
	}

	baselineHeap := currentHeapAllocMiB()
	sumShort, heapShort := runFullController50VU(40)
	sumLong, heapLong := runFullController50VU(100)
	if sumShort.Evidence.EventsRetained > defaultScriptDebugConcurrencyMaxEvents || sumLong.Evidence.EventsRetained > defaultScriptDebugConcurrencyMaxEvents {
		t.Fatalf("retained events exceeded ring cap (%d): short=%d long=%d",
			defaultScriptDebugConcurrencyMaxEvents, sumShort.Evidence.EventsRetained, sumLong.Evidence.EventsRetained)
	}
	if sumShort.Evidence.EventsDropped != 0 || sumLong.Evidence.EventsDropped == 0 {
		t.Fatalf("expected short run dropped=0 (got %d) and long run dropped>0 (got %d, retained=%d)",
			sumShort.Evidence.EventsDropped, sumLong.Evidence.EventsDropped, sumLong.Evidence.EventsRetained)
	}
	heapGrowthMiB := heapLong - baselineHeap
	t.Logf("Section7 50-VUser controller memory: baseline=%.2f MiB, 40-iter=%.2f MiB (retained=%d/%d dropped=%d), 100-iter=%.2f MiB (retained=%d/%d dropped=%d), netGrowth=%.2f MiB",
		baselineHeap, heapShort, sumShort.Evidence.EventsRetained, sumShort.Totals.Requests, sumShort.Evidence.EventsDropped,
		heapLong, sumLong.Evidence.EventsRetained, sumLong.Totals.Requests, sumLong.Evidence.EventsDropped, heapGrowthMiB)
	if heapGrowthMiB > 64.0 {
		t.Fatalf("controller retained memory grew excessively across 50-VUser runs: +%.2f MiB", heapGrowthMiB)
	}

	// 3) Opt-in full 50-VUser 10-minute controller soak (enable via APEXLOAD_RUN_10M_CONCURRENCY_SOAK=1).
	if os.Getenv("APEXLOAD_RUN_10M_CONCURRENCY_SOAK") != "1" {
		return
	}

	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()
	sid := uuid.NewString()
	soakScript := map[string]any{
		"name":     "Section 7 50-VU 10m Soak",
		"version":  "1.0.0",
		"protocol": "http",
		"config": map[string]any{
			"base_url": target.URL,
			"pacing":   map[string]any{"type": "fixed_delay", "delay_ms": 100},
		},
		"actions": []map[string]any{{
			"name": "fast-ok", "type": "GET", "method": "GET", "target": "/ok",
		}},
	}
	soakRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-s7-10m-soak",
		"replay_session_id": sid,
		"script":            soakScript,
		"concurrency": map[string]any{
			"vusers":  50,
			"capture": map[string]any{"sampled_vusers": 3},
			"stop":    map[string]any{"mode": "duration", "duration_seconds": 600},
		},
	})
	if soakRec.Code != http.StatusOK {
		t.Fatalf("10m soak start=%d body=%s", soakRec.Code, soakRec.Body.String())
	}

	var (
		min1HeapMiB  float64
		maxHeapMiB   float64
		finalHeapMiB float64
		soakSummary  *ScriptDebugConcurrencySummary
		eventsAfter        = -1
		logsAfter    int64 = -1
	)
	soakDeadline := time.Now().Add(11 * time.Minute)
	soakStart := time.Now()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for time.Now().Before(soakDeadline) {
		rec := httptest.NewRecorder()
		reqURL := buildConcurrencyCursorURL(sid, eventsAfter, logsAfter)
		server.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, reqURL, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("10m soak GET %s failed: status=%d body=%s", reqURL, rec.Code, rec.Body.String())
		}
		var resp ScriptDebugSessionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err == nil && resp.Session != nil {
			for _, ev := range resp.Session.Events {
				if ev.EventIndex > eventsAfter {
					eventsAfter = ev.EventIndex
				}
			}
			for _, lg := range resp.Session.Logs {
				if lg.Seq > logsAfter {
					logsAfter = lg.Seq
				}
			}
			if replaySessionStatusTerminal(resp.Session.Status) && resp.Session.Concurrency != nil && resp.Session.Concurrency.Summary != nil {
				soakSummary = resp.Session.Concurrency.Summary
				break
			}
		}
		select {
		case <-ticker.C:
			elapsed := time.Since(soakStart)
			h := currentHeapAllocMiB()
			if elapsed >= 55*time.Second && min1HeapMiB == 0 {
				min1HeapMiB = h
			}
			if h > maxHeapMiB {
				maxHeapMiB = h
			}
			t.Logf("10m soak sample elapsed=%v heapAlloc=%.2f MiB", elapsed.Round(time.Second), h)
		case <-time.After(1 * time.Second):
		}
	}
	if soakSummary == nil {
		t.Fatalf("10m soak session did not finish within deadline")
	}
	func() {
		fullRec := httptest.NewRecorder()
		server.mux.ServeHTTP(fullRec, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+sid, nil))
		if fullRec.Code != http.StatusOK {
			t.Fatalf("10m soak full GET=%d body=%s", fullRec.Code, fullRec.Body.String())
		}
		var fullResp ScriptDebugSessionResponse
		if err := json.Unmarshal(fullRec.Body.Bytes(), &fullResp); err != nil || fullResp.Session == nil {
			t.Fatalf("decode 10m soak full GET: %v", err)
		}
		if len(fullResp.Session.Events) != defaultScriptDebugConcurrencyMaxEvents {
			t.Fatalf("10m soak full GET events=%d, want %d", len(fullResp.Session.Events), defaultScriptDebugConcurrencyMaxEvents)
		}
		if !fullResp.Session.HAR.Available {
			t.Fatalf("expected 10m soak HAR availability to be true, got %+v", fullResp.Session.HAR)
		}
	}()
	finalHeapMiB = currentHeapAllocMiB()
	sum := soakSummary
	t.Logf("10m 50-VUser soak completed: outcome=%s requests=%d failures=%d retainedEvents=%d droppedEvents=%d reconciliation=%s min1Heap=%.2f MiB maxHeap=%.2f MiB finalHeap=%.2f MiB",
		sum.Outcome, sum.Totals.Requests, sum.Totals.RequestFailures,
		sum.Evidence.EventsRetained, sum.Evidence.EventsDropped,
		sum.Reconciliation.Status, min1HeapMiB, maxHeapMiB, finalHeapMiB)
	if sum.Outcome != "passed" || sum.Totals.RequestFailures != 0 || sum.Totals.Requests < 100000 {
		t.Fatalf("unexpected 10m soak summary: %+v", sum)
	}
	if sum.Evidence.EventsRetained != defaultScriptDebugConcurrencyMaxEvents || sum.Evidence.EventsDropped == 0 {
		t.Fatalf("unexpected 10m soak evidence stats: %+v", sum.Evidence)
	}
	if min1HeapMiB > 0 && ((maxHeapMiB-min1HeapMiB) > 48.0 || (finalHeapMiB-min1HeapMiB) > 48.0) {
		t.Fatalf("10m soak heap grew excessively between minute 1 (%.2f MiB), max (%.2f MiB), and completion (%.2f MiB)", min1HeapMiB, maxHeapMiB, finalHeapMiB)
	}
}
