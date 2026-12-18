package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	yaml "gopkg.in/yaml.v3"
)

func doConcurrencyJSONRequest(t *testing.T, server *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.mux.ServeHTTP(rec, req)
	return rec
}

func waitForConcurrencyTerminalHTTP(t *testing.T, server *Server, sessionID string) *ScriptDebugSession {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+sessionID, nil))
		if rec.Code == http.StatusOK {
			var resp ScriptDebugSessionResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err == nil && resp.Session != nil {
				if replaySessionStatusTerminal(resp.Session.Status) && resp.Session.workerHasFinishedLocked() {
					return resp.Session
				}
				if replaySessionStatusTerminal(resp.Session.Status) {
					// Confirm summary arrived on terminal session.
					if resp.Session.Status != ScriptDebugRunning && (resp.Session.Concurrency == nil || resp.Session.Concurrency.Summary != nil || resp.Session.Status == ScriptDebugFailed) {
						return resp.Session
					}
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for concurrency session %s to finish", sessionID)
	return nil
}

func basicHTTPEchoScript(baseURL string, actions []dsl.Action) map[string]any {
	if len(actions) == 0 {
		actions = []dsl.Action{{Name: "get-ok", Type: "GET", Method: "GET", Target: "/ok"}}
	}
	return map[string]any{
		"name":     "Concurrency Echo",
		"version":  "1.0.0",
		"protocol": "http",
		"config": map[string]any{
			"base_url": baseURL,
		},
		"actions": actions,
	}
}

func TestScriptDebugConcurrencyPreflightAndRefusals(t *testing.T) {
	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	// Stored script for stored preflight route.
	stored := server.runner.StoreScript(&dsl.Script{
		Name:      "Stored Concurrency Script",
		Protocol:  "http",
		Version:   "1.0.0",
		ProjectID: "proj-preflight",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test", RunLogic: dsl.RunLogicConfig{Iterations: 2}},
		Actions:   []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
	})

	storedRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/concurrency/preflight", map[string]any{
		"project_id": "proj-preflight",
		"concurrency": map[string]any{
			"vusers": 4,
			"stop":   map[string]any{"mode": "duration", "duration_seconds": 10},
		},
	})
	if storedRec.Code != http.StatusOK {
		t.Fatalf("stored preflight status = %d body=%s", storedRec.Code, storedRec.Body.String())
	}
	var storedResp ScriptDebugConcurrencyPreflightResponse
	if err := json.Unmarshal(storedRec.Body.Bytes(), &storedResp); err != nil {
		t.Fatal(err)
	}
	if !storedResp.Valid || !storedResp.EffectiveSettings.IterationCapOverridden {
		t.Fatalf("stored preflight = %+v, want valid=true and iteration_cap_overridden=true", storedResp)
	}

	t.Run("protocol_compatibility", func(t *testing.T) {
		for _, proto := range []string{"browser", "database", "kafka"} {
			rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", map[string]any{
				"project_id": "proj-proto",
				"script": map[string]any{
					"name": "Unsupported", "version": "1.0.0", "protocol": proto,
					"config":  map[string]any{"base_url": "https://example.test"},
					"actions": []map[string]any{{"name": "act", "type": "query", "target": "/"}},
				},
				"concurrency": map[string]any{"vusers": 2, "stop": map[string]any{"mode": "iterations", "iterations_per_vuser": 1}},
			})
			var resp ScriptDebugConcurrencyPreflightResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Valid {
				t.Fatalf("protocol %q should be refused, got valid=true", proto)
			}
		}
		for _, proto := range []string{"http", "soap", "websocket", "grpc"} {
			action := map[string]any{"name": "act", "type": "GET", "method": "GET", "target": "https://example.test/"}
			switch proto {
			case "websocket":
				action = map[string]any{"name": "connect", "type": "ws_connect", "target": "wss://example.test/ws"}
			case "grpc":
				action = map[string]any{"name": "rpc", "type": "grpc_call", "target": "example.test:443", "method": "pkg.Svc/Call"}
			}
			rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", map[string]any{
				"project_id": "proj-proto",
				"script": map[string]any{
					"name": "Supported", "version": "1.0.0", "protocol": proto,
					"config":  map[string]any{"base_url": "https://example.test"},
					"actions": []map[string]any{action},
				},
				"concurrency": map[string]any{"vusers": 2, "stop": map[string]any{"mode": "iterations", "iterations_per_vuser": 1}},
			})
			var resp ScriptDebugConcurrencyPreflightResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			for _, iss := range resp.Issues {
				if strings.Contains(iss, "Multi-VUser debug supports") {
					t.Fatalf("protocol %q unexpectedly refused: %s", proto, iss)
				}
			}
		}
	})

	refusalCases := []struct {
		name      string
		scriptMod func(map[string]any)
		concMod   func(map[string]any)
		wantIssue string
	}{
		{
			name: "open_workload",
			scriptMod: func(s map[string]any) {
				s["config"].(map[string]any)["run_logic"] = map[string]any{"workload_model": "open", "arrival_rate": 5}
			},
			wantIssue: "Open-model",
		},
		{
			name: "distributed_rendezvous",
			scriptMod: func(s map[string]any) {
				s["actions"] = []map[string]any{{
					"name":   "sync",
					"type":   "rendezvous",
					"params": map[string]any{"scope": "distributed_group", "key": "checkout", "timeout_ms": 1000, "on_timeout": "fail"},
				}}
			},
			wantIssue: "Distributed rendezvous",
		},
		{
			name: "live_tables",
			scriptMod: func(s map[string]any) {
				s["actions"] = []map[string]any{{
					"name":   "read",
					"type":   "live_table",
					"params": map[string]any{"alias": "users_tbl", "operation": "next"},
				}}
			},
			wantIssue: "Live tables are not supported in multi-VUser debug runs; use a script shakeout run",
		},
		{
			name: "declared_live_table",
			scriptMod: func(s map[string]any) {
				s["data_sources"] = []map[string]any{{"name": "work", "type": "live_table", "columns": []string{"id"}, "first_row_header": false, "strategy": "", "live_table": map[string]any{"seed_policy": "empty"}}}
			},
			wantIssue: "Live tables are not supported in multi-VUser debug runs",
		},
		{
			name: "global_iterations_in_iterations_mode",
			scriptMod: func(s map[string]any) {
				s["config"].(map[string]any)["run_logic"] = map[string]any{"global_iterations": 10}
			},
			wantIssue: "global_iterations",
		},
		{
			name: "vusers_below_2",
			concMod: func(c map[string]any) {
				c["vusers"] = 1
			},
			wantIssue: "vusers",
		},
		{
			name: "vusers_above_default_50",
			concMod: func(c map[string]any) {
				c["vusers"] = 51
			},
			wantIssue: "exceeds",
		},
		{
			name: "ramp_ge_duration",
			concMod: func(c map[string]any) {
				c["stop"] = map[string]any{"mode": "duration", "duration_seconds": 10}
				c["ramp_up_seconds"] = 10
			},
			wantIssue: "ramp_up_seconds",
		},
		{
			name: "sampled_vusers_exceeds_vusers",
			concMod: func(c map[string]any) {
				c["vusers"] = 2
				c["capture"] = map[string]any{"sampled_vusers": 5}
			},
			wantIssue: "sampled_vusers",
		},
	}

	for _, tc := range refusalCases {
		t.Run(tc.name, func(t *testing.T) {
			scr := basicHTTPEchoScript("https://example.test", nil)
			if tc.scriptMod != nil {
				tc.scriptMod(scr)
			}
			conc := map[string]any{
				"vusers": 3,
				"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
			}
			if tc.concMod != nil {
				tc.concMod(conc)
			}
			body := map[string]any{
				"project_id":  "proj-refuse",
				"script":      scr,
				"concurrency": conc,
			}
			pre := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", body)
			if pre.Code != http.StatusOK {
				t.Fatalf("preflight status=%d body=%s", pre.Code, pre.Body.String())
			}
			var preResp ScriptDebugConcurrencyPreflightResponse
			if err := json.Unmarshal(pre.Body.Bytes(), &preResp); err != nil {
				t.Fatal(err)
			}
			if preResp.Valid {
				t.Fatalf("%s: expected preflight valid=false", tc.name)
			}
			if !strings.Contains(strings.ToLower(strings.Join(preResp.Issues, " | ")), strings.ToLower(tc.wantIssue)) {
				t.Fatalf("%s issues = %v, want substring %q", tc.name, preResp.Issues, tc.wantIssue)
			}
			start := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", body)
			if start.Code != http.StatusBadRequest {
				t.Fatalf("%s start status = %d, want 400 body=%s", tc.name, start.Code, start.Body.String())
			}
		})
	}

	t.Run("env_limits_and_hard_ceiling", func(t *testing.T) {
		t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_VUSERS", "600")
		t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION_SECONDS", "7200")
		t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_ITERATIONS", "2000")
		limits := currentScriptDebugConcurrencyLimits()
		if limits.MaxVUsers != 500 || limits.MaxDurationSeconds != 3600 || limits.MaxIterations != 1000 {
			t.Fatalf("clamped limits = %+v, want 500/3600/1000", limits)
		}
		t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_VUSERS", "60")
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", map[string]any{
			"project_id": "proj-limits",
			"script":     basicHTTPEchoScript("https://example.test", nil),
			"concurrency": map[string]any{
				"vusers": 55,
				"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
			},
		})
		var resp ScriptDebugConcurrencyPreflightResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Valid || resp.Limits.MaxVUsers != 60 {
			t.Fatalf("raised limit preflight = %+v, want valid with max_vusers=60", resp)
		}
	})

	t.Run("forbidden_single_user_fields_and_replay_route", func(t *testing.T) {
		for _, field := range []struct {
			key string
			val any
		}{
			{"breakpoints", []any{}},
			{"BreakPoints", []any{}},
			{"start_paused", false},
			{"break_on_failure", true},
			{"iterations", 1},
			{"iterations", 0},
			{"Iterations", 0},
			{"browser", map[string]any{"headless": true}},
			{"browser", nil},
			{"live_table_seeds", []map[string]any{{"alias": "t", "rows": []map[string]any{{"a": "1"}}}}},
			{"live_table_seeds", []any{}},
			{"Live_Table_Seeds", []any{}},
		} {
			body := map[string]any{
				"project_id": "proj-forbid",
				"script":     basicHTTPEchoScript("https://example.test", nil),
				"concurrency": map[string]any{
					"vusers": 2,
					"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
				},
			}
			body[field.key] = field.val
			rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("sessions key %s=%v status=%d, want 400 body=%s", field.key, field.val, rec.Code, rec.Body.String())
			}
			preRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", body)
			if preRec.Code != http.StatusBadRequest {
				t.Fatalf("preflight key %s=%v status=%d, want 400 body=%s", field.key, field.val, preRec.Code, preRec.Body.String())
			}
		}

		replayRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/replay/sessions", map[string]any{
			"project_id": "proj-forbid",
			"script":     basicHTTPEchoScript("https://example.test", nil),
			"concurrency": map[string]any{
				"vusers": 2,
				"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
			},
		})
		if replayRec.Code != http.StatusBadRequest {
			t.Fatalf("replay session with concurrency status=%d, want 400 body=%s", replayRec.Code, replayRec.Body.String())
		}
	})
}

func TestScriptDebugConcurrencyTotalsMatchIndependentTarget(t *testing.T) {
	runWithTarget := func(t *testing.T, vusers int, stop map[string]any, scriptIterCap int, slowStop bool) (*ScriptDebugSession, int64, int64) {
		t.Helper()
		var targetTotal atomic.Int64
		var targetFail atomic.Int64
		gate := make(chan struct{})
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if slowStop {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				case <-time.After(150 * time.Millisecond):
				}
			}
			n := targetTotal.Add(1)
			if r.URL.Path == "/fail" && n%2 == 0 {
				targetFail.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("boom"))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer func() {
			close(gate)
			target.Close()
		}()

		server := NewServer(ServerConfig{})
		defer server.scriptDebug.Close()

		actions := []dsl.Action{
			{Name: "start_checkout", Type: "source_transaction", Params: map[string]any{"function": "lr_start_transaction", "args": []any{"checkout"}}},
			{Name: "req_ok", Type: "GET", Method: "GET", Target: "/ok"},
		}
		if !slowStop {
			actions = append(actions, dsl.Action{Name: "req_fail", Type: "GET", Method: "GET", Target: "/fail"})
		}
		actions = append(actions, dsl.Action{Name: "end_checkout", Type: "source_transaction", Params: map[string]any{"function": "lr_end_transaction", "args": []any{"checkout"}}})

		continueTrue := true
		sid := uuid.NewString()
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        "proj-totals",
			"replay_session_id": sid,
			"continue_on_error": continueTrue,
			"script": map[string]any{
				"name": "Totals Script", "version": "1.0.0", "protocol": "http",
				"config": map[string]any{
					"base_url":  target.URL,
					"run_logic": map[string]any{"iterations": scriptIterCap},
				},
				"actions": actions,
			},
			"concurrency": map[string]any{
				"vusers":     vusers,
				"think_time": "ignore",
				"stop":       stop,
			},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
		}
		if slowStop {
			// Wait until at least one request hit the target, then issue immediate stop.
			deadline := time.Now().Add(5 * time.Second)
			for targetTotal.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			stop1 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+sid+"/stop", nil)
			if stop1.Code != http.StatusOK {
				t.Fatalf("stop1=%d", stop1.Code)
			}
			stop2 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+sid+"/stop", nil)
			if stop2.Code != http.StatusOK {
				t.Fatalf("stop2=%d", stop2.Code)
			}
		}
		sess := waitForConcurrencyTerminalHTTP(t, server, sid)
		return sess, targetTotal.Load(), targetFail.Load()
	}

	t.Run("iterations_mode", func(t *testing.T) {
		sess, total, fail := runWithTarget(t, 4, map[string]any{"mode": "iterations", "iterations_per_vuser": 5}, 1, false)
		sum := sess.Concurrency.Summary
		if sum == nil {
			t.Fatal("summary nil")
		}
		if sum.Schema != defaultScriptDebugConcurrencySummarySchema {
			t.Fatalf("schema = %q", sum.Schema)
		}
		if sum.Iterations.Expected != 20 || sum.Iterations.Completed != 20 {
			t.Fatalf("iterations = %+v, want 20/20", sum.Iterations)
		}
		if sum.Totals.Requests != total || sum.Totals.RequestFailures != fail {
			t.Fatalf("totals (%d req / %d fail) != target (%d / %d)", sum.Totals.Requests, sum.Totals.RequestFailures, total, fail)
		}
		if sum.Reconciliation.Status != "consistent" {
			t.Fatalf("reconciliation = %+v, want consistent", sum.Reconciliation)
		}
	})

	t.Run("duration_mode_overrides_iteration_cap", func(t *testing.T) {
		sess, total, fail := runWithTarget(t, 4, map[string]any{"mode": "duration", "duration_seconds": 1}, 1, false)
		sum := sess.Concurrency.Summary
		if sum == nil {
			t.Fatal("summary nil")
		}
		if sum.Iterations.Completed <= 4 {
			t.Fatalf("expected > 4 iterations when script cap=1 overridden in duration mode, got %d", sum.Iterations.Completed)
		}
		if sum.Totals.Requests+sum.Totals.RequestInterrupted < total-4 || sum.Totals.Requests > total {
			t.Fatalf("unexpected totals vs target: sum.Requests=%d interrupted=%d target=%d", sum.Totals.Requests, sum.Totals.RequestInterrupted, total)
		}
		if sum.Totals.RequestFailures > fail || sum.Totals.RequestFailures+sum.Totals.RequestInterrupted+sum.Iterations.Interrupted < fail {
			t.Fatalf("failures %d (reqInt=%d, iterInt=%d) inconsistent with target fail count %d (errGroups=%+v, requests=%+v)", sum.Totals.RequestFailures, sum.Totals.RequestInterrupted, sum.Iterations.Interrupted, fail, sum.ErrorGroups, sum.Requests)
		}
		if !strings.Contains(strings.Join(sum.Caveats, ","), "in_flight_excluded") {
			t.Fatalf("caveats = %v, want in_flight_excluded", sum.Caveats)
		}
		if sum.Reconciliation.Status == "inconsistent" {
			t.Fatalf("reconciliation inconsistent: %+v", sum.Reconciliation)
		}
	})

	t.Run("stopped_run", func(t *testing.T) {
		sess, total, fail := runWithTarget(t, 3, map[string]any{"mode": "duration", "duration_seconds": 10}, 0, true)
		sum := sess.Concurrency.Summary
		if sess.Status != ScriptDebugStopped || sum == nil || sum.Outcome != "stopped" {
			t.Fatalf("status=%s sum=%+v, want stopped", sess.Status, sum)
		}
		if sum.Totals.RequestFailures != fail {
			t.Fatalf("failures=%d != target=%d", sum.Totals.RequestFailures, fail)
		}
		if sum.Totals.Requests > total {
			t.Fatalf("requests=%d > target=%d", sum.Totals.Requests, total)
		}
	})
}

func TestScriptDebugConcurrencyTotalsExactUnderTinyRetentionEviction(t *testing.T) {
	retention := newConcurrencyRetentionBuffer(5, 8192, 2, 5, 4096)
	sess := &ScriptDebugSession{ID: "tiny-ret", Mode: "concurrency", LogLevel: "info"}
	plan := resolvedConcurrencyPlan{
		TerminationMode: "iterations",
		Options: ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 25},
		},
	}
	sink := newScriptDebugConcurrencySink(nil, sess, 2, 2, time.Now(), 0, "info", nil, retention)
	for vu := 0; vu < 2; vu++ {
		sink.OnVUserStarted(vu)
		for it := 1; it <= 25; it++ {
			sink.OnIterationStarted(vu, int64(it), time.Now())
			success := it%5 != 0
			status := 200
			errMsg := ""
			if !success {
				status = 500
				errMsg = "err"
			}
			_ = sink.RecordResult(&protocol.Result{
				ActionName: "step", Phase: "action", VUserID: vu, Iteration: int64(it),
				Duration: 5 * time.Millisecond, StatusCode: status, Success: success, ErrorMessage: errMsg,
			})
			vuID := vu
			sink.RecordDebugActionEvent(engine.ReplayActionEvent{
				ActionName: "step", Phase: "action", VUserID: &vuID, RunIteration: it,
				DurationMs: 5, StatusCode: status, Success: success, ErrorMessage: errMsg, CompletedAt: time.Now(),
			})
			sink.OnIterationCompleted(engine.IterationEvent{VUserID: vu, Iteration: int64(it), Duration: 5 * time.Millisecond, Passed: success})
		}
		sink.OnVUserFinished(vu)
	}
	sum := sink.BuildSummary(plan, "s1", "Tiny", "rev1", "hash1", time.Now(), &engine.MultiGroupRunResult{}, 50, nil, nil)
	if sum.Totals.Requests != 50 || sum.Totals.RequestFailures != 10 {
		t.Fatalf("totals=%+v, want 50 requests / 10 failures", sum.Totals)
	}
	if sum.Evidence.EventsRetained != 5 || sum.Evidence.FailureEventsRetained != 2 || sum.Evidence.EventsDropped != 45 {
		t.Fatalf("evidence=%+v, want retained=5 failureRetained=2 dropped=45", sum.Evidence)
	}
}

func TestScriptDebugConcurrencyPercentilesExactAndSketch(t *testing.T) {
	plan := resolvedConcurrencyPlan{
		TerminationMode: "iterations",
		Options: ScriptDebugConcurrencyOptions{
			VUsers: 5,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 20},
		},
	}

	t.Run("exact_below_20000", func(t *testing.T) {
		sess := &ScriptDebugSession{ID: "exact-pct", Mode: "concurrency", LogLevel: "error"}
		sink := newScriptDebugConcurrencySink(nil, sess, 5, 1, time.Now(), 0, "error", nil, nil)
		for vu := 0; vu < 5; vu++ {
			sink.OnVUserStarted(vu)
			for i := 1; i <= 20; i++ {
				ms := float64(vu*20 + i) // exact 1..100 ms
				_ = sink.RecordResult(&protocol.Result{
					ActionName: "op", Phase: "action", VUserID: vu, Iteration: int64(i),
					Duration: time.Duration(ms) * time.Millisecond, StatusCode: 200, Success: true,
				})
				sink.OnIterationCompleted(engine.IterationEvent{VUserID: vu, Iteration: int64(i), Passed: true})
			}
			sink.OnVUserFinished(vu)
		}
		sum := sink.BuildSummary(plan, "s1", "Exact", "", "", time.Now(), &engine.MultiGroupRunResult{}, 100, nil, nil)
		if len(sum.Requests) != 1 {
			t.Fatalf("requests len = %d", len(sum.Requests))
		}
		r := sum.Requests[0]
		if r.PercentileQuality != "" {
			t.Fatalf("percentile quality = %q, want empty exact", r.PercentileQuality)
		}
		if r.MinMs != 1 || r.MaxMs != 100 || math.Abs(r.AvgMs-50.5) > 0.01 {
			t.Fatalf("min/avg/max = %.2f/%.2f/%.2f, want 1/50.5/100", r.MinMs, r.AvgMs, r.MaxMs)
		}
		if math.Abs(r.P50Ms-50.5) > 1.0 || math.Abs(r.P95Ms-95.0) > 1.5 || math.Abs(r.P99Ms-99.0) > 1.5 {
			t.Fatalf("quantiles = P50:%.2f P90:%.2f P95:%.2f P99:%.2f", r.P50Ms, r.P90Ms, r.P95Ms, r.P99Ms)
		}
		for _, c := range sum.Caveats {
			if c == "sketch_percentiles" {
				t.Fatalf("unexpected sketch_percentiles caveat for 100 samples")
			}
		}
	})

	t.Run("sketch_above_20000", func(t *testing.T) {
		sess := &ScriptDebugSession{ID: "sketch-pct", Mode: "concurrency", LogLevel: "error"}
		sink := newScriptDebugConcurrencySink(nil, sess, 10, 1, time.Now(), 0, "error", nil, nil)
		for vu := 0; vu < 10; vu++ {
			sink.OnVUserStarted(vu)
			for i := 0; i < 2500; i++ {
				// Uniform integers 10..109 ms across 25,000 samples.
				ms := 10 + (vu*2500+i)%100
				_ = sink.RecordResult(&protocol.Result{
					ActionName: "op", Phase: "action", VUserID: vu, Iteration: 1,
					Duration: time.Duration(ms) * time.Millisecond, StatusCode: 200, Success: true,
				})
			}
			sink.OnVUserFinished(vu)
		}
		sum := sink.BuildSummary(plan, "s1", "Sketch", "", "", time.Now(), &engine.MultiGroupRunResult{}, 0, nil, nil)
		r := sum.Requests[0]
		if r.PercentileQuality != percentileQualityApproximate {
			t.Fatalf("percentile quality = %q, want %q", r.PercentileQuality, percentileQualityApproximate)
		}
		assertWithinHalfPct := func(name string, got, want float64) {
			if math.Abs(got-want)/want > 0.01 { // 0.5% sketch + integer discrete binning
				t.Fatalf("%s = %.2f, want ~%.2f", name, got, want)
			}
		}
		assertWithinHalfPct("P50", r.P50Ms, 59.5)
		assertWithinHalfPct("P90", r.P90Ms, 99.0)
		assertWithinHalfPct("P95", r.P95Ms, 104.0)
		assertWithinHalfPct("P99", r.P99Ms, 108.0)
		if !strings.Contains(strings.Join(sum.Caveats, ","), "sketch_percentiles") {
			t.Fatalf("caveats = %v, want sketch_percentiles", sum.Caveats)
		}
	})
}

func TestScriptDebugConcurrencyPacingAndThinkTime(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	runMode := func(thinkMode string) float64 {
		server := NewServer(ServerConfig{})
		defer server.scriptDebug.Close()
		sid := uuid.NewString()
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        "proj-pacing",
			"replay_session_id": sid,
			"script": map[string]any{
				"name": "Pacing Think", "version": "1.0.0", "protocol": "http",
				"config": map[string]any{
					"base_url":   target.URL,
					"pacing":     map[string]any{"type": "fixed_delay", "delay_ms": 60},
					"think_time": map[string]any{"type": "fixed", "min_percent": 100, "max_percent": 100, "mean_ms": 80},
				},
				"actions": []map[string]any{
					{"name": "s1", "type": "GET", "method": "GET", "target": "/1", "think_time": map[string]any{"type": "fixed", "mean_ms": 80}, "think_time_after": true},
					{"name": "s2", "type": "GET", "method": "GET", "target": "/2"},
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
		if sess.Concurrency.Summary.Outcome != "passed" {
			t.Fatalf("think=%s outcome=%s", thinkMode, sess.Concurrency.Summary.Outcome)
		}
		return sess.Concurrency.Summary.ElapsedMs
	}

	scriptElapsed := runMode("script")
	ignoreElapsed := runMode("ignore")
	// 2 pacing gaps >= 120ms always; with think_time (3 * 80ms = 240ms) scriptElapsed is substantially longer.
	if ignoreElapsed < 110 {
		t.Fatalf("ignoreElapsed = %.2f ms, expected pacing >= 110 ms", ignoreElapsed)
	}
	if scriptElapsed <= ignoreElapsed+120 {
		t.Fatalf("expected script think time (%.2f ms) > ignore think time (%.2f ms) + 120ms", scriptElapsed, ignoreElapsed)
	}
}

func TestScriptDebugConcurrencyUniqueDataDisjointAndInsufficient(t *testing.T) {
	var mu sync.Mutex
	seen := make([]string, 0, 6)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Query().Get("u"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	baseScript := map[string]any{
		"name": "Unique Data", "version": "1.0.0", "protocol": "http",
		"config": map[string]any{"base_url": target.URL},
		"parameters": []map[string]any{{
			"name": "user_tok", "type": "list", "selection": "unique", "update": "each_iteration",
			"on_exhaustion": "error",
			"values":        []string{"rowA", "rowB", "rowC", "rowD", "rowE", "rowF"},
		}},
		"actions": []map[string]any{{"name": "hit", "type": "GET", "method": "GET", "target": "/?u={{param.user_tok}}"}},
	}

	// Insufficient (3 * 3 = 9 > 6 available) -> 400 naming both 9 and 6.
	bad := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id": "proj-data",
		"script":     baseScript,
		"concurrency": map[string]any{
			"vusers": 3,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 3},
		},
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("insufficient status=%d, want 400 body=%s", bad.Code, bad.Body.String())
	}
	msg := bad.Body.String()
	if !strings.Contains(msg, "9") || !strings.Contains(msg, "6") {
		t.Fatalf("insufficient message = %s, want both 9 needed and 6 available", msg)
	}

	// Disjoint sufficient (3 * 2 = 6).
	sid := uuid.NewString()
	okResp := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-data",
		"replay_session_id": sid,
		"script":            baseScript,
		"concurrency": map[string]any{
			"vusers": 3,
			"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 2},
		},
	})
	if okResp.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", okResp.Code, okResp.Body.String())
	}
	sess := waitForConcurrencyTerminalHTTP(t, server, sid)
	if sess.Concurrency.Summary.Outcome != "passed" {
		t.Fatalf("outcome = %s reasons=%v", sess.Concurrency.Summary.Outcome, sess.Concurrency.Summary.OutcomeReasons)
	}
	mu.Lock()
	sort.Strings(seen)
	got := append([]string(nil), seen...)
	mu.Unlock()
	want := []string{"rowA", "rowB", "rowC", "rowD", "rowE", "rowF"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("seen rows = %v, want exact disjoint %v", got, want)
	}
}

func TestScriptDebugConcurrencyCapacityControlsTwoStageStopAndFenceLoss(t *testing.T) {
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_PER_PROJECT", "1")
	t.Setenv("APEXLOAD_DEBUG_CONCURRENCY_MAX_ACTIVE", "2")

	releaseCh := make(chan struct{})
	inFlight := make(chan struct{}, 20)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case inFlight <- struct{}{}:
		default:
		}
		select {
		case <-releaseCh:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer func() {
		close(releaseCh)
		target.Close()
	}()

	server := NewServer(ServerConfig{})
	server.scriptDebug.concurrencyGracefulStopTimeout = 100 * time.Millisecond
	defer server.scriptDebug.Close()

	startReq := func(proj, sid string) *httptest.ResponseRecorder {
		return doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
			"project_id":        proj,
			"replay_session_id": sid,
			"script":            basicHTTPEchoScript(target.URL, nil),
			"concurrency": map[string]any{
				"vusers": 2,
				"stop":   map[string]any{"mode": "duration", "duration_seconds": 30},
			},
		})
	}

	sid1 := uuid.NewString()
	if rec := startReq("proj-a", sid1); rec.Code != http.StatusOK {
		t.Fatalf("sid1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	<-inFlight

	// Same project -> 400
	if rec := startReq("proj-a", uuid.NewString()); rec.Code != http.StatusBadRequest {
		t.Fatalf("same project active status=%d, want 400 body=%s", rec.Code, rec.Body.String())
	}
	// Different project 2nd active -> 200
	sid2 := uuid.NewString()
	if rec := startReq("proj-b", sid2); rec.Code != http.StatusOK {
		t.Fatalf("sid2 status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 3rd global active -> 503 + Retry-After
	rec3 := startReq("proj-c", uuid.NewString())
	if rec3.Code != http.StatusServiceUnavailable || rec3.Header().Get("Retry-After") == "" {
		t.Fatalf("global cap status=%d headers=%v, want 503 with Retry-After", rec3.Code, rec3.Header())
	}

	// Control routes on concurrency -> 409 "Not available for a multi-VUser run"
	for _, tc := range []struct {
		method string
		suffix string
		body   any
	}{
		{http.MethodPost, "/pause", nil},
		{http.MethodPost, "/resume", nil},
		{http.MethodPost, "/step", map[string]any{"mode": "into"}},
		{http.MethodPatch, "/breakpoints", map[string]any{"breakpoints": []any{}}},
		{http.MethodPatch, "/options", map[string]any{"break_on_failure": true}},
	} {
		rec := doConcurrencyJSONRequest(t, server, tc.method, "/api/v1/script-debug/sessions/"+sid1+tc.suffix, tc.body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Not available for a multi-VUser run") {
			t.Fatalf("%s status=%d body=%s, want 409 Not available for a multi-VUser run", tc.suffix, rec.Code, rec.Body.String())
		}
	}

	// 1st Stop enters "stopping" via GracefulStop(), 100ms timeout hits hard Stop() -> "stopped".
	stopRec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+sid1+"/stop", nil)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stop status=%d", stopRec.Code)
	}
	var stopResp ScriptDebugSessionResponse
	if err := json.Unmarshal(stopRec.Body.Bytes(), &stopResp); err != nil {
		t.Fatal(err)
	}
	if stopResp.Session.Status != ScriptDebugRunning || stopResp.Session.Concurrency.Progress.Phase != "stopping" {
		t.Fatalf("after 1st stop status=%s phase=%+v", stopResp.Session.Status, stopResp.Session.Concurrency.Progress)
	}
	done1 := waitForConcurrencyTerminalHTTP(t, server, sid1)
	if done1.Status != ScriptDebugStopped || done1.Concurrency.Summary == nil || done1.Concurrency.Summary.Outcome != "stopped" {
		t.Fatalf("done1=%+v", done1)
	}

	// Leader/lease fence loss retires session without summary.
	leaseMgr := NewScriptDebugManager(NewHub())
	defer leaseMgr.Close()
	sig := newReplaySessionLeaseSignal()
	leaseMgr.setSessionIDReserver(func(_ context.Context, requestedID, _ string) (string, func(), *replaySessionLeaseSignal, error) {
		return requestedID, func() {}, sig, nil
	})
	lsid := uuid.NewString()
	_, err := leaseMgr.StartChecked("s-lease", &dsl.Script{
		Name: "Fence", Protocol: "http", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: target.URL},
		Actions: []dsl.Action{{Name: "wait", Type: "GET", Method: "GET", Target: "/"}},
	}, ScriptDebugStartRequest{
		ReplaySessionID: lsid,
		Concurrency: &ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "duration", DurationSeconds: 30},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sig.fail(errReplaySessionLeaseLost)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := leaseMgr.Get(lsid); !ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got, ok := leaseMgr.Get(lsid); ok {
		t.Fatalf("expected fenced session to be retired, still present status=%s summary=%+v", got.Status, got.Concurrency)
	}

	// Finish sid2 cleanly.
	doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+sid2+"/stop", nil)
	doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+sid2+"/stop", nil)
	waitForConcurrencyTerminalHTTP(t, server, sid2)
}

func TestScriptDebugConcurrencyFailureReserveUnder50VUsers(t *testing.T) {
	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("vu") == "47" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("vu47 upstream error"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	// Deterministic 50-VUser failure from unsampled VU using unique parameter rows 0..49.
	rows := make([]string, 50)
	for i := 0; i < 50; i++ {
		rows[i] = strconv.Itoa(i)
	}
	sid := uuid.NewString()
	continueFalse := false
	rec2 := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-50vu-fail",
		"replay_session_id": sid,
		"continue_on_error": continueFalse,
		"script": map[string]any{
			"name": "50VU Reserve Fail", "version": "1.0.0", "protocol": "http",
			"config": map[string]any{"base_url": target.URL},
			"parameters": []map[string]any{{
				"name": "vu_slot", "type": "list", "selection": "unique", "update": "once", "values": rows,
			}},
			"actions": []map[string]any{{"name": "ping", "type": "GET", "method": "GET", "target": "/?vu={{param.vu_slot}}"}},
		},
		"concurrency": map[string]any{
			"vusers":     50,
			"think_time": "ignore",
			"capture":    map[string]any{"sampled_vusers": 2},
			"stop":       map[string]any{"mode": "iterations", "iterations_per_vuser": 4},
		},
	})
	if rec2.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	done := waitForConcurrencyTerminalHTTP(t, server, sid)
	sum := done.Concurrency.Summary
	if sum == nil || sum.Outcome != "failed" {
		t.Fatalf("expected failed outcome, got %+v", sum)
	}
	if sum.Evidence.FailureEventsRetained < 1 {
		t.Fatalf("expected unsampled VU failure retained in failure reserve, evidence=%+v", sum.Evidence)
	}
	if len(sum.ErrorGroups) == 0 || len(sum.ErrorGroups[0].SampleEventIDs) == 0 {
		t.Fatalf("expected error group with sample_event_ids, got %+v", sum.ErrorGroups)
	}
	foundSampled := false
	for _, ev := range done.Events {
		if !ev.Success && ev.EventID == sum.ErrorGroups[0].SampleEventIDs[0] {
			foundSampled = true
		}
		if ev.Success && ev.VUserID != nil && *ev.VUserID >= 2 {
			t.Fatalf("unsampled VUser %d retained passing event", *ev.VUserID)
		}
	}
	if !foundSampled {
		t.Fatalf("sample_event_id %q not found in session.Events", sum.ErrorGroups[0].SampleEventIDs[0])
	}
}

func TestScriptDebugConcurrencyRedactionAllSurfaces(t *testing.T) {
	server, _, managed, projectID := newProjectSecretAPIServer(t)
	defer server.scriptDebug.Close()

	const (
		apiSecret    = "secret-token-ultra-9921"
		extractedTok = "session-token-resp-9922"
		authoredNote = "authored-secret-body-9923"
	)
	if _, err := managed.Create(context.Background(), projectID, "API_SECRET", apiSecret, "admin"); err != nil {
		t.Fatal(err)
	}
	basicHeader := base64.StdEncoding.EncodeToString([]byte("svcuser:" + apiSecret))

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"session_token":"` + extractedTok + `","err":"echo ` + apiSecret + ` ` + basicHeader + ` ` + authoredNote + `"}`))
	}))
	defer target.Close()

	redactTrue := true
	sid := uuid.NewString()
	rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        projectID,
		"replay_session_id": sid,
		"log_level":         "debug",
		"runtime_profile":   map[string]any{"capture_mode": "diagnostic", "har_options": map[string]any{"bodies": "both"}},
		"script": map[string]any{
			"name": "Redaction Check", "version": "1.0.0", "protocol": "http", "project_id": projectID,
			"config": map[string]any{
				"base_url": target.URL,
				"log":      map[string]any{"redact_run_evidence": redactTrue},
				"http": map[string]any{"auth": map[string]any{
					"type": "basic", "username": "svcuser", "password": "{{secret.API_SECRET}}",
				}},
			},
			"actions": []map[string]any{{
				"name":   "fail-leak",
				"type":   "POST",
				"method": "POST",
				"target": "/login?secret=" + authoredNote,
				"body":   authoredNote,
				"extract": []map[string]any{{
					"name": "session_token", "source": "body", "regex": `"session_token":"([^"]+)"`,
				}},
			}},
		},
		"concurrency": map[string]any{
			"vusers":     2,
			"think_time": "ignore",
			"stop":       map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
	}
	waitForConcurrencyTerminalHTTP(t, server, sid)

	for _, endpoint := range []string{
		"/api/v1/script-debug/sessions/" + sid,
		"/api/v1/script-debug/sessions/" + sid + "/export?format=json",
		"/api/v1/script-debug/sessions/" + sid + "/export?format=csv",
		"/api/v1/script-debug/sessions/" + sid + "/export?format=log",
	} {
		getRec := httptest.NewRecorder()
		server.mux.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, endpoint, nil))
		if getRec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", endpoint, getRec.Code, getRec.Body.String())
		}
		payload := getRec.Body.String()
		for _, secret := range []string{apiSecret, basicHeader, extractedTok, authoredNote} {
			if strings.Contains(payload, secret) {
				t.Fatalf("surface %s leaked secret %q: %s", endpoint, secret, payload)
			}
		}
	}

	// Verify CSV formula injection escaping.
	csvBytes := buildConcurrencySessionExportCSV(&ScriptDebugSession{
		ID:     "csv-safe",
		Mode:   "concurrency",
		Status: ScriptDebugCompleted,
		Concurrency: &ScriptDebugSessionConcurrency{
			Summary: &ScriptDebugConcurrencySummary{
				Schema:     defaultScriptDebugConcurrencySummarySchema,
				Outcome:    "failed",
				ScriptName: "=cmd|' /C calc'!A0",
				ErrorGroups: []ScriptDebugConcurrencyErrorGroup{{
					Class:   "http_5xx",
					Phase:   "action",
					Action:  "+badAction",
					Message: "@SUM(1+1)",
					Count:   1,
				}},
			},
		},
	})
	if strings.Contains(string(csvBytes), ",=cmd") || strings.Contains(string(csvBytes), ",+bad") || strings.Contains(string(csvBytes), ",@SUM") {
		t.Fatalf("CSV formula injection not sanitized:\n%s", string(csvBytes))
	}
}

func TestScriptDebugConcurrencyCursorsLogsAndExports(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer target.Close()

	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	sid := uuid.NewString()
	rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-cursor",
		"replay_session_id": sid,
		"log_level":         "debug",
		"runtime_profile":   map[string]any{"capture_mode": "diagnostic", "har_options": map[string]any{"bodies": "none"}},
		"script": map[string]any{
			"name": "Cursor Export", "version": "1.0.0", "protocol": "http",
			"config": map[string]any{"base_url": target.URL},
			"actions": []map[string]any{
				{"name": "a1", "type": "GET", "method": "GET", "target": "/one"},
				{"name": "a2", "type": "GET", "method": "GET", "target": "/two"},
			},
		},
		"concurrency": map[string]any{
			"vusers":     2,
			"think_time": "ignore",
			"capture":    map[string]any{"sampled_vusers": 2},
			"stop":       map[string]any{"mode": "iterations", "iterations_per_vuser": 2},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
	}
	full := waitForConcurrencyTerminalHTTP(t, server, sid)
	if len(full.Events) < 4 || len(full.Logs) < 4 {
		t.Fatalf("events=%d logs=%d, want >= 4", len(full.Events), len(full.Logs))
	}
	// Check VUserID tag + [VU N] raw log formatting.
	hasVUOutput := false
	for _, line := range full.RawOutput {
		if strings.Contains(line, "[VU 0]") || strings.Contains(line, "[VU 1]") {
			hasVUOutput = true
			break
		}
	}
	if !hasVUOutput {
		t.Fatalf("expected [VU N] prefix in RawOutput: %v", full.RawOutput)
	}

	// Cursor validation (negative -> 400).
	badCur := httptest.NewRecorder()
	server.mux.ServeHTTP(badCur, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"?events_after=-1", nil))
	if badCur.Code != http.StatusBadRequest {
		t.Fatalf("negative cursor status=%d, want 400", badCur.Code)
	}

	midEventIdx := full.Events[1].EventIndex
	midLogSeq := full.Logs[1].Seq
	deltaRec := httptest.NewRecorder()
	server.mux.ServeHTTP(deltaRec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/script-debug/sessions/%s?events_after=%d&logs_after=%d", sid, midEventIdx, midLogSeq), nil))
	if deltaRec.Code != http.StatusOK {
		t.Fatalf("delta status=%d body=%s", deltaRec.Code, deltaRec.Body.String())
	}
	var deltaResp ScriptDebugSessionResponse
	if err := json.Unmarshal(deltaRec.Body.Bytes(), &deltaResp); err != nil {
		t.Fatal(err)
	}
	for _, ev := range deltaResp.Session.Events {
		if ev.EventIndex <= midEventIdx {
			t.Fatalf("returned stale event %d <= %d", ev.EventIndex, midEventIdx)
		}
	}
	for _, lg := range deltaResp.Session.Logs {
		if lg.Seq <= midLogSeq {
			t.Fatalf("returned stale log seq %d <= %d", lg.Seq, midLogSeq)
		}
	}

	// Export JSON, CSV, Log, and HAR.
	jsonExp := httptest.NewRecorder()
	server.mux.ServeHTTP(jsonExp, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"/export?format=json", nil))
	if jsonExp.Code != http.StatusOK || !strings.Contains(jsonExp.Body.String(), defaultScriptDebugConcurrencyExportRunSchema) {
		t.Fatalf("json export status=%d body=%s", jsonExp.Code, jsonExp.Body.String())
	}

	csvExp := httptest.NewRecorder()
	server.mux.ServeHTTP(csvExp, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"/export?format=csv", nil))
	if csvExp.Code != http.StatusOK || !strings.Contains(csvExp.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv export status=%d ct=%s", csvExp.Code, csvExp.Header().Get("Content-Type"))
	}
	csvReader := csv.NewReader(strings.NewReader(csvExp.Body.String()))
	csvReader.FieldsPerRecord = -1
	csvRows, err := csvReader.ReadAll()
	if err != nil || len(csvRows) < 10 {
		t.Fatalf("csv parse err=%v rows=%d", err, len(csvRows))
	}

	harExp := httptest.NewRecorder()
	server.mux.ServeHTTP(harExp, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"/export?format=har", nil))
	if harExp.Code != http.StatusOK {
		t.Fatalf("har export status=%d body=%s", harExp.Code, harExp.Body.String())
	}

	// Non-concurrency CSV export returns 400.
	singleSID := uuid.NewString()
	server.scriptDebug.sessions[singleSID] = &ScriptDebugSession{ID: singleSID, Mode: "script_debug", Status: ScriptDebugCompleted}
	singleCSV := httptest.NewRecorder()
	server.mux.ServeHTTP(singleCSV, httptest.NewRequest(http.MethodGet, "/api/v1/script-debug/sessions/"+singleSID+"/export?format=csv", nil))
	if singleCSV.Code != http.StatusBadRequest {
		t.Fatalf("single-user csv status=%d, want 400", singleCSV.Code)
	}
}

func TestScriptDebugConcurrencySink50VUsersRace(t *testing.T) {
	sess := &ScriptDebugSession{ID: "race-50vu", Mode: "concurrency", LogLevel: "info"}
	sink := newScriptDebugConcurrencySink(nil, sess, 50, 3, time.Now(), 0, "info", nil, nil)
	plan := resolvedConcurrencyPlan{
		TerminationMode: "iterations",
		Options: ScriptDebugConcurrencyOptions{
			VUsers: 50,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 10},
		},
	}

	var wg sync.WaitGroup
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		for {
			select {
			case <-stopReaders:
				return
			default:
				_ = sink.snapshotProgress("steady", 0, nil)
				sink.retentionMu.Lock()
				_ = sink.retention.sliceEventsLocked(nil)
				_, _ = sink.retention.sliceLogsLocked(nil)
				sink.retentionMu.Unlock()
				time.Sleep(time.Millisecond)
			}
		}
	}()

	for vu := 0; vu < 50; vu++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sink.OnVUserStarted(id)
			for it := 1; it <= 10; it++ {
				sink.OnIterationStarted(id, int64(it), time.Now())
				ok := !(id == 25 && it == 5)
				_ = sink.RecordTransaction(&protocol.Result{
					ActionName: "tx", Phase: "action", VUserID: id, Iteration: int64(it),
					Duration: 2 * time.Millisecond, Success: ok, BusinessTransaction: true,
				})
				_ = sink.RecordResult(&protocol.Result{
					ActionName: "req", Phase: "action", VUserID: id, Iteration: int64(it),
					Duration: 2 * time.Millisecond, StatusCode: 200, Success: ok,
				})
				vuID := id
				sink.RecordDebugActionEvent(engine.ReplayActionEvent{
					ActionName: "req", Phase: "action", VUserID: &vuID, RunIteration: it,
					DurationMs: 2, StatusCode: 200, Success: ok, CompletedAt: time.Now(),
				})
				sink.OnIterationCompleted(engine.IterationEvent{VUserID: id, Iteration: int64(it), Passed: ok})
			}
			sink.OnVUserFinished(id)
		}(vu)
	}
	wg.Wait()
	close(stopReaders)
	readerWG.Wait()

	sum := sink.BuildSummary(plan, "s-race", "Race50", "", "", time.Now(), &engine.MultiGroupRunResult{
		TotalTransactions: 499,
		TotalErrors:       1,
	}, 500, nil, nil)
	if sum.VUsers.Started != 50 || sum.Iterations.Completed != 500 || sum.Totals.Requests != 500 || sum.Totals.RequestFailures != 1 {
		t.Fatalf("unexpected 50-VU summary: vusers=%+v iters=%+v totals=%+v", sum.VUsers, sum.Iterations, sum.Totals)
	}
	if sum.Reconciliation.Status != "consistent" || sum.Outcome != "failed" {
		t.Fatalf("reconciliation=%+v outcome=%s", sum.Reconciliation, sum.Outcome)
	}
}

func TestScriptDebugConcurrencyCancelSessionPreservesStopAndDrainingCapacity(t *testing.T) {
	mgr := NewScriptDebugManager(nil)
	defer mgr.Close()

	var releaseTarget atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for !releaseTarget.Load() {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	script := &dsl.Script{
		Name:      "Slow",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: "proj-cancel-drain",
		Config:    dsl.ScriptConfig{BaseURL: srv.URL},
		Actions:   []dsl.Action{{Name: "slow-get", Type: "GET", Method: "GET", Target: "/slow"}},
	}
	req := ScriptDebugStartRequest{
		Mode:   "script_debug",
		Script: script,
		Concurrency: &ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "duration", DurationSeconds: 10},
		},
	}
	sess, err := mgr.StartChecked("sc-cancel", script, req)
	if err != nil {
		t.Fatalf("StartChecked failed: %v", err)
	}

	// Cancel session server-side (e.g., idle timeout) while worker still drains.
	mgr.mu.Lock()
	live := mgr.sessions[sess.ID]
	live.mu.Lock()
	mgr.cancelSessionLocked(live, time.Now(), "idle timeout triggered")
	live.mu.Unlock()
	mgr.mu.Unlock()

	select {
	case <-live.workerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for workerDone")
	}
	finalSnap, ok := mgr.Get(sess.ID)
	if !ok {
		t.Fatal("missing session")
	}
	if finalSnap.Status != ScriptDebugStopped {
		t.Fatalf("status=%s after cancelSessionLocked, want stopped (not clobbered to completed)", finalSnap.Status)
	}
	if !strings.Contains(finalSnap.Error, "idle timeout triggered") {
		t.Fatalf("expected stop reason preserved in session.Error, got %q", finalSnap.Error)
	}
	if finalSnap.Concurrency != nil && finalSnap.Concurrency.Summary != nil {
		t.Fatalf("did not expect completed summary after server cancellation: %+v", finalSnap.Concurrency.Summary)
	}

	// Cancel in iterations mode must also stay stopped rather than failing on "iteration work incomplete".
	iterScript := &dsl.Script{
		Name:      "SlowIter",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: "proj-cancel-iter",
		Config:    dsl.ScriptConfig{BaseURL: srv.URL},
		Actions:   []dsl.Action{{Name: "slow-get", Type: "GET", Method: "GET", Target: "/slow"}},
	}
	iterSess, err := mgr.StartChecked("sc-cancel-iter", iterScript, ScriptDebugStartRequest{
		Mode:   "script_debug",
		Script: iterScript,
		Concurrency: &ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 10},
		},
	})
	if err != nil {
		t.Fatalf("StartChecked iter failed: %v", err)
	}
	mgr.mu.Lock()
	liveIter := mgr.sessions[iterSess.ID]
	liveIter.mu.Lock()
	mgr.cancelSessionLocked(liveIter, time.Now(), "idle iter cancel")
	liveIter.mu.Unlock()
	mgr.mu.Unlock()
	select {
	case <-liveIter.workerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for iter workerDone")
	}
	iterSnap, _ := mgr.Get(iterSess.ID)
	if iterSnap.Status != ScriptDebugStopped {
		t.Fatalf("iterations cancel status=%s, want stopped (err=%q)", iterSnap.Status, iterSnap.Error)
	}

	// Verify draining worker holds admission capacity until workerFinished becomes true.
	drainingSess := &ScriptDebugSession{
		ID:             "draining-1",
		Mode:           "concurrency",
		ProjectID:      "proj-admission-drain",
		Status:         ScriptDebugStopped,
		workerDone:     make(chan struct{}),
		workerFinished: false,
	}
	mgr.mu.Lock()
	mgr.sessions[drainingSess.ID] = drainingSess
	reason, globalCap, projCap := mgr.concurrencyAdmissionProblemLocked("proj-admission-drain", ScriptDebugConcurrencyLimits{MaxPerProject: 1, MaxActive: 5})
	mgr.mu.Unlock()
	if !projCap || globalCap || reason == "" {
		t.Fatalf("expected draining session to block project capacity: reason=%q global=%v proj=%v", reason, globalCap, projCap)
	}
	mgr.mu.Lock()
	drainingSess.mu.Lock()
	drainingSess.workerFinished = true
	drainingSess.mu.Unlock()
	_, _, projCapAfter := mgr.concurrencyAdmissionProblemLocked("proj-admission-drain", ScriptDebugConcurrencyLimits{MaxPerProject: 1, MaxActive: 5})
	delete(mgr.sessions, drainingSess.ID)
	mgr.mu.Unlock()
	if projCapAfter {
		t.Fatal("expected finished worker session to release project capacity")
	}
}

func TestScriptDebugConcurrencyEmptyResultActionNameAndLifecycleFailure(t *testing.T) {
	sess := &ScriptDebugSession{ID: "empty-action-name", Mode: "concurrency", LogLevel: "info"}
	sink := newScriptDebugConcurrencySink(nil, sess, 2, 1, time.Now(), 0, "info", nil, nil)
	sink.OnVUserStarted(0)
	vu0 := 0

	// 1. Named action, empty Result.ActionName on normal failure: must count once.
	_ = sink.RecordResult(&protocol.Result{
		ActionName: "", Phase: "action", VUserID: 0, Iteration: 1,
		Duration: 3 * time.Millisecond, StatusCode: 500, ErrorMessage: "boom", Success: false,
	})
	sink.RecordDebugActionEvent(engine.ReplayActionEvent{
		ActionName: "ws_send", Phase: "action", VUserID: &vu0, RunIteration: 1,
		DurationMs: 3, StatusCode: 500, ErrorMessage: "boom", Success: false, CompletedAt: time.Now(),
	})

	// 2. Named action, empty Result.ActionName on Interrupted failure: must NOT count as failure.
	_ = sink.RecordResult(&protocol.Result{
		ActionName: "", Phase: "action", VUserID: 0, Iteration: 2,
		Duration: 2 * time.Millisecond, StatusCode: 500, ErrorMessage: "cutoff", Success: false, Interrupted: true,
	})
	sink.RecordDebugActionEvent(engine.ReplayActionEvent{
		ActionName: "ws_send", Phase: "action", VUserID: &vu0, RunIteration: 2,
		DurationMs: 2, StatusCode: 500, ErrorMessage: "cutoff", Success: false, CompletedAt: time.Now(),
	})

	// 3. Publication-omitted failed action & interrupted action ("Action evidence unavailable") must not double-count or promote.
	_ = sink.RecordResult(&protocol.Result{
		ActionName: "secret_step", Phase: "action", VUserID: 0, Iteration: 3,
		Duration: 2 * time.Millisecond, StatusCode: 502, ErrorMessage: "bad gateway", Success: false,
	})
	sink.RecordDebugActionEvent(engine.ReplayActionEvent{
		ActionName: "Action evidence unavailable", Phase: "action", VUserID: &vu0, RunIteration: 3,
		DurationMs: 2, StatusCode: 502, ErrorMessage: "omitted", Success: false, CompletedAt: time.Now(),
	})
	_ = sink.RecordResult(&protocol.Result{
		ActionName: "secret_step", Phase: "action", VUserID: 0, Iteration: 4,
		Duration: 2 * time.Millisecond, StatusCode: 502, ErrorMessage: "aborted", Success: false, Interrupted: true,
	})
	sink.RecordDebugActionEvent(engine.ReplayActionEvent{
		ActionName: "Action evidence unavailable", Phase: "action", VUserID: &vu0, RunIteration: 4,
		DurationMs: 2, StatusCode: 502, ErrorMessage: "omitted", Success: false, CompletedAt: time.Now(),
	})

	// 4. StatusCode 0 with empty ErrorMessage normalizes cleanly to "status 0" across shard & sample IDs.
	_ = sink.RecordResult(&protocol.Result{
		ActionName: "dial_step", Phase: "action", VUserID: 0, Iteration: 5,
		Duration: time.Millisecond, StatusCode: 0, ErrorMessage: "", Success: false,
	})
	sink.RecordDebugActionEvent(engine.ReplayActionEvent{
		ActionName: "dial_step", Phase: "action", VUserID: &vu0, RunIteration: 5,
		DurationMs: 1, StatusCode: 0, ErrorMessage: "status 0", Success: false, CompletedAt: time.Now(),
	})

	// 5. Init failure without action failure must report non-zero init/teardown reason.
	_ = sink.RecordResult(&protocol.Result{
		ActionName: "login_init", Phase: "init", VUserID: -1, Iteration: 0,
		Duration: time.Millisecond, StatusCode: 401, ErrorMessage: "unauthorized", Success: false,
	})
	sink.RecordDebugActionEvent(engine.ReplayActionEvent{
		ActionName: "login_init", Phase: "init", VUserID: nil, RunIteration: 0,
		DurationMs: 1, StatusCode: 401, ErrorMessage: "unauthorized", Success: false, CompletedAt: time.Now(),
	})

	sink.OnVUserFinished(0)
	plan := resolvedConcurrencyPlan{
		TerminationMode: "iterations",
		Options:         ScriptDebugConcurrencyOptions{VUsers: 2, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
	}
	sum := sink.BuildSummary(plan, "s-empty", "EmptyName", "", "", time.Now(), nil, 0, nil, nil)
	if sum.Totals.RequestFailures != 3 || sum.Totals.RequestInterrupted != 2 {
		t.Fatalf("unexpected totals: failures=%d interrupted=%d (want 3 failures, 2 interrupted)", sum.Totals.RequestFailures, sum.Totals.RequestInterrupted)
	}
	var linkedEmptyActionSamples, linkedStatusZeroSamples int
	for _, eg := range sum.ErrorGroups {
		if eg.Phase == "action" && eg.Action == "action" && eg.StatusCode == 500 {
			linkedEmptyActionSamples = len(eg.SampleEventIDs)
		}
		if eg.Phase == "action" && eg.Action == "dial_step" && eg.Message == "status 0" {
			linkedStatusZeroSamples = len(eg.SampleEventIDs)
		}
	}
	if linkedEmptyActionSamples == 0 || linkedStatusZeroSamples == 0 {
		t.Fatalf("expected SampleEventIDs linked for empty Result.ActionName (%d) and status 0 (%d), groups=%+v", linkedEmptyActionSamples, linkedStatusZeroSamples, sum.ErrorGroups)
	}
	joinedReasons := strings.Join(sum.OutcomeReasons, " | ")
	if !strings.Contains(joinedReasons, "(1 in init/teardown)") {
		t.Fatalf("expected lifecycle init/teardown failure breakdown, got %v", sum.OutcomeReasons)
	}
}

func TestScriptDebugConcurrencyUniqueCounterAndStartCheckedValidation(t *testing.T) {
	script := &dsl.Script{
		Name:     "Counter",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "http://127.0.0.1:9",
			Log:     dsl.LogConfig{Level: "extended"},
		},
		Actions: []dsl.Action{{Name: "get-ok", Type: "GET", Method: "GET", Target: "/unused"}},
	}
	script.Parameters = []dsl.Parameter{
		{
			Name:      "order_id",
			Type:      "counter",
			Selection: "unique",
			Update:    "each_iteration",
			BlockSize: 10,
			Start:     100,
			Step:      1,
		},
	}
	contFalse := false
	plan := evaluateScriptDebugConcurrencyPreflight(
		nil,
		"default",
		script,
		ScriptDebugConcurrencyOptions{
			VUsers: 3,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 5},
		},
		nil,
		"",
		&contFalse,
		nil,
	)
	if !plan.Preflight.Valid {
		t.Fatalf("expected unique counter with block_size=10 to pass preflight, got issues=%v", plan.Preflight.Issues)
	}
	if plan.Preflight.EffectiveSettings.LogLevel != "debug" {
		t.Fatalf("expected DSL config.log.level=extended -> debug, got %q", plan.Preflight.EffectiveSettings.LogLevel)
	}
	if plan.Preflight.EffectiveSettings.ErrorHandling != "stop_on_error" {
		t.Fatalf("expected ContinueOnError=false -> stop_on_error, got %q", plan.Preflight.EffectiveSettings.ErrorHandling)
	}

	// Direct StartChecked without HTTP preflight must reject invalid scripts.
	mgr := NewScriptDebugManager(nil)
	defer mgr.Close()
	invalidScript := &dsl.Script{Name: "Empty", Protocol: "http"}
	if _, err := mgr.StartChecked("bad", invalidScript, ScriptDebugStartRequest{
		Mode:   "script_debug",
		Script: invalidScript,
		Concurrency: &ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1},
		},
	}); err == nil {
		t.Fatal("expected direct StartChecked with invalid empty script to fail validation")
	}
}

func TestScriptDebugConcurrencySkewedExactErrorCardinalityUTF8AndExportDeduplication(t *testing.T) {
	sess := &ScriptDebugSession{ID: "skew-cap", Mode: "concurrency", LogLevel: "info", ScriptID: "sc-1"}
	sink := newScriptDebugConcurrencySink(nil, sess, 2, 1, time.Now(), 0, "info", nil, nil)
	sink.OnVUserStarted(0)
	sink.OnVUserStarted(1)

	// Single skewed VU with 17,000 samples (< 20,000) must stay exact (not approximate).
	for i := 0; i < 17000; i++ {
		_ = sink.RecordResult(&protocol.Result{
			ActionName: "skewed", Phase: "action", VUserID: 0, Iteration: int64(i + 1),
			Duration: time.Duration(1+i%10) * time.Millisecond, StatusCode: 200, Success: true,
		})
	}
	// Trigger >200 distinct error groups and multi-byte UTF-8 truncation cleanly.
	longUTF8Prefix := strings.Repeat("é", 150) // 300 bytes > 256 byte limit
	for i := 0; i < maxConcurrencyTrackedErrorGroups+25; i++ {
		_ = sink.RecordResult(&protocol.Result{
			ActionName:   "err_act",
			Phase:        "action",
			VUserID:      1,
			Iteration:    int64(i + 1),
			Duration:     time.Millisecond,
			StatusCode:   500,
			ErrorMessage: fmt.Sprintf("%d-%s", i, longUTF8Prefix),
			Success:      false,
		})
	}
	sink.OnVUserFinished(0)
	sink.OnVUserFinished(1)

	plan := resolvedConcurrencyPlan{
		TerminationMode: "iterations",
		Options:         ScriptDebugConcurrencyOptions{VUsers: 2, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
	}
	sum := sink.BuildSummary(plan, "sc-1", "SecretScriptName", "", "", time.Now(), nil, 0, nil, nil)
	var skewedQuality string
	for _, r := range sum.Requests {
		if r.Name == "skewed" {
			skewedQuality = r.PercentileQuality
		}
	}
	if skewedQuality != "" {
		t.Fatalf("expected 17,000 skewed single-VU samples to remain exact, got quality=%q", skewedQuality)
	}
	if !sum.ErrorsTruncated || len(sum.ErrorGroups) > maxConcurrencyErrorGroups {
		t.Fatalf("expected bounded ErrorGroups with ErrorsTruncated=true, got len=%d truncated=%v", len(sum.ErrorGroups), sum.ErrorsTruncated)
	}
	for _, eg := range sum.ErrorGroups {
		if !utf8.ValidString(eg.Message) {
			t.Fatalf("invalid UTF-8 after truncation: %q", eg.Message)
		}
	}

	// Verify omitConcurrencySummaryEvidence redacts ScriptName and Action names too.
	omitConcurrencySummaryEvidence(sum)
	if sum.ScriptName != "Script name omitted" {
		t.Fatalf("expected ScriptName omitted, got %q", sum.ScriptName)
	}
	for _, r := range sum.Requests {
		if strings.Contains(r.Name, "skewed") || strings.Contains(r.Name, "err_act") {
			t.Fatalf("request row name leaked after omission: %q", r.Name)
		}
	}
	for _, eg := range sum.ErrorGroups {
		if eg.Action != "Action evidence unavailable" {
			t.Fatalf("error group action leaked after omission: %q", eg.Action)
		}
	}

	// Verify JSON export does not duplicate Events/Logs/Concurrency/FinalReport.Events inside "session".
	sess.Events = []engine.ReplayActionEvent{{EventID: "ev-1", EventIndex: 1, ActionName: "skewed"}}
	sess.Logs = []ScriptDebugLogEntry{{ID: "log-1", Seq: 1, Message: "hi"}}
	sess.FinalReport = &engine.ReplayReport{
		ReplaySessionID: sess.ID,
		Events:          []engine.ReplayActionEvent{{EventID: "ev-1", EventIndex: 1, ActionName: "skewed"}},
	}
	sess.Concurrency = &ScriptDebugSessionConcurrency{Config: plan.Options, Summary: sum}
	mgr := NewScriptDebugManager(nil)
	defer mgr.Close()
	mgr.mu.Lock()
	mgr.sessions[sess.ID] = sess
	mgr.mu.Unlock()
	rawJSON, _, ok, exportErr := mgr.ExportForProjectChecked(sess.ID, "", "json")
	if !ok || exportErr != nil {
		t.Fatalf("ExportForProjectChecked json ok=%v err=%v", ok, exportErr)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatal(err)
	}
	var nestedSession map[string]any
	if err := json.Unmarshal(decoded["session"], &nestedSession); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"events", "logs", "raw_output", "concurrency"} {
		if _, ok := nestedSession[forbidden]; ok {
			t.Fatalf("export session nested key %q should be omitted to avoid duplication", forbidden)
		}
	}
	fr, hasReport := nestedSession["report"].(map[string]any)
	if !hasReport {
		t.Fatalf("expected export session.report object, got %T", nestedSession["report"])
	}
	if ev, hasEvents := fr["events"]; hasEvents && ev != nil {
		t.Fatalf("expected export session.report.events omitted or null to avoid duplication, got %v", ev)
	}
	var exportedEvents []any
	if err := json.Unmarshal(decoded["events"], &exportedEvents); err != nil {
		t.Fatalf("decode top-level export events: %v", err)
	}
	if len(exportedEvents) == 0 {
		t.Fatal("expected non-empty top-level events in export JSON")
	}

	// Verify CSV export escapes leading whitespace and BOM formula cells via spreadsheetSafeCSVCell.
	sum.ScriptName = " =CMD()"
	if len(sum.ErrorGroups) > 0 {
		sum.ErrorGroups[0].Message = "\ufeff=HYPERLINK(\"http://evil\")"
	}
	csvRaw := string(buildConcurrencySessionExportCSV(sess))
	if !strings.Contains(csvRaw, "' =CMD()") || !strings.Contains(csvRaw, "'\ufeff=HYPERLINK") {
		t.Fatalf("expected formula-injection neutralization with leading whitespace/BOM in CSV, got %s", csvRaw)
	}
}

type staticConcurrencySecretResolver map[string]string

func (r staticConcurrencySecretResolver) Resolve(name string) (string, bool) {
	v, ok := r[name]
	return v, ok
}

func TestScriptDebugConcurrencyDurationModeOnIterationsScriptAndShortIdentitySecret(t *testing.T) {
	// Script explicitly authored with termination_mode="iterations" must succeed under duration mode.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	mgr := NewScriptDebugManager(nil)
	defer mgr.Close()

	iterAuthoredScript := &dsl.Script{
		Name:      "IterAuthoredDurationRun",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: "proj-iter-dur",
		Config: dsl.ScriptConfig{
			BaseURL: srv.URL,
			RunLogic: dsl.RunLogicConfig{
				WorkloadModel:   "closed",
				TerminationMode: dsl.TerminationIterations,
				Iterations:      5,
			},
		},
		Actions: []dsl.Action{{Name: "ok-get", Type: "GET", Method: "GET", Target: "/ok"}},
	}
	sess, err := mgr.StartChecked("sc-iter-dur", iterAuthoredScript, ScriptDebugStartRequest{
		Mode:   "script_debug",
		Script: iterAuthoredScript,
		Concurrency: &ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "duration", DurationSeconds: 1},
		},
	})
	if err != nil {
		t.Fatalf("StartChecked failed: %v", err)
	}
	mgr.mu.Lock()
	live := mgr.sessions[sess.ID]
	mgr.mu.Unlock()
	select {
	case <-live.workerDone:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for duration run on iterations-authored script")
	}
	doneSnap, _ := mgr.Get(sess.ID)
	if doneSnap.Status != ScriptDebugCompleted || doneSnap.Concurrency == nil || doneSnap.Concurrency.Summary == nil || doneSnap.Concurrency.Summary.Outcome != "passed" {
		t.Fatalf("expected duration run on iterations-authored script to pass, got status=%s err=%q summary=%+v", doneSnap.Status, doneSnap.Error, doneSnap.Concurrency)
	}

	// Short identity override username sealed under APEX_RUNTIME_OVERRIDE_* must NOT over-redact "db".
	overrideUserKey := engine.RuntimeOverrideSecretPrefix + "HTTP_USER"
	secretScript := &dsl.Script{
		Name:     "ShortID",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "{{secret." + overrideUserKey + "}}",
					Password: "{{secret.DB_PASS}}",
				},
			},
		},
		Actions: []dsl.Action{{Name: "ok-get", Type: "GET", Method: "GET", Target: "/ok"}},
	}
	cfg, err := buildConcurrencyRedactionConfig(
		secretScript,
		nil,
		map[string]string{overrideUserKey: "db"},
		staticConcurrencySecretResolver{overrideUserKey: "db", "DB_PASS": "super-secret-pass-123"},
	)
	if err != nil {
		t.Fatalf("buildConcurrencyRedactionConfig failed: %v", err)
	}
	scrubbed := cfg.ScrubText("debug db token=super-secret-pass-123")
	if !strings.Contains(scrubbed, "debug db") || strings.Contains(scrubbed, "super-secret-pass-123") {
		t.Fatalf("unexpected short identity scrub behavior: %q", scrubbed)
	}
}

func TestScriptDebugConcurrencyOpenAPIContractsTyped(t *testing.T) {
	raw, err := os.ReadFile(swaggerOutputPath)
	if err != nil {
		t.Fatalf("read swagger.yaml: %v", err)
	}
	var doc oasDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse swagger.yaml: %v", err)
	}
	for _, p := range []string{
		"/api/v1/scripts/debug/concurrency/preflight",
		"/api/v1/scripts/{id}/debug/concurrency/preflight",
	} {
		pathItem, ok := doc.Paths[p]
		if !ok || pathItem["post"].OperationID == "" {
			t.Fatalf("missing OpenAPI preflight path %s", p)
		}
		okResp, ok := pathItem["post"].Responses["200"]
		if !ok || okResp.Content["application/json"].Schema.Properties["valid"].Type != "boolean" {
			t.Fatalf("preflight 200 schema on %s not typed: %#v", p, okResp)
		}
	}
	sessGet := doc.Paths["/api/v1/script-debug/sessions/{session_id}"]["get"]
	seenCursorTypes := map[string]string{}
	for _, param := range sessGet.Parameters {
		if param.Name == "events_after" || param.Name == "logs_after" {
			seenCursorTypes[param.Name] = param.Schema.Type
		}
	}
	if seenCursorTypes["events_after"] != "integer" || seenCursorTypes["logs_after"] != "integer" {
		t.Fatalf("cursor params not typed integer: %+v", seenCursorTypes)
	}
	sessRespSchema := sessGet.Responses["200"].Content["application/json"].Schema
	concSchema := sessRespSchema.Properties["session"].Properties["concurrency"]
	sumSchema := concSchema.Properties["summary"]
	if concSchema.Properties["config"].Properties["stop"].Properties["mode"].Type != "string" {
		t.Fatalf("concurrency.config.stop truncated in OpenAPI: %#v", concSchema.Properties["config"])
	}
	if sumSchema.Properties["totals"].Properties["requests"].Type != "integer" ||
		sumSchema.Properties["error_groups"].Items == nil ||
		sumSchema.Properties["error_groups"].Items.Properties["count"].Type != "integer" {
		t.Fatalf("concurrency.summary truncated in OpenAPI: %#v", sumSchema.Properties)
	}
	storedPreflightReq := doc.Paths["/api/v1/scripts/{id}/debug/concurrency/preflight"]["post"].RequestBody
	if storedPreflightReq == nil || !storedPreflightReq.Required {
		t.Fatalf("stored concurrency preflight requestBody should be required, got %#v", storedPreflightReq)
	}
}

func TestScriptDebugConcurrencyPreRunErrorAndLeaseFence(t *testing.T) {
	badScript := &dsl.Script{
		Name:      "PreRunFail",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: "proj-prerun",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{
			{Name: "users", Type: "csv", Path: "missing-nonexistent-file.csv"},
		},
		Actions: []dsl.Action{{Name: "ok-get", Type: "GET", Method: "GET", Target: "/ok"}},
	}
	plan := resolvedConcurrencyPlan{
		TerminationMode:    dsl.TerminationIterations,
		IterationsPerVUser: 1,
		SampledVUsers:      1,
		Options:            ScriptDebugConcurrencyOptions{VUsers: 2, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
		Preflight:          ScriptDebugConcurrencyPreflightResponse{Valid: true},
	}

	t.Run("fenced_retains_terminal_lease", func(t *testing.T) {
		var retainedTTL time.Duration
		var released atomic.Bool
		sig := newReplaySessionLeaseSignal()
		sig.retainForTerminalFn = func(ttl time.Duration) error {
			retainedTTL = ttl
			return nil
		}
		mgr := NewScriptDebugManager(nil)
		defer mgr.Close()
		mgr.reserveID = func(_ context.Context, _ string, _ string) (string, func(), *replaySessionLeaseSignal, error) {
			return "sess-fenced-prerun", func() { released.Store(true) }, sig, nil
		}

		snap, err := mgr.StartConcurrencyChecked("sc-prerun-1", badScript, ScriptDebugStartRequest{
			Mode:        "script_debug",
			Script:      badScript,
			Concurrency: &plan.Options,
		}, plan, nil)
		if err != nil {
			t.Fatalf("StartConcurrencyChecked error: %v", err)
		}
		if snap.Status != ScriptDebugFailed {
			t.Fatalf("status=%s, want failed", snap.Status)
		}
		if retainedTTL != mgr.retention.terminalTTL {
			t.Fatalf("retainedTTL=%v, want %v", retainedTTL, mgr.retention.terminalTTL)
		}
		if !released.Load() {
			t.Fatal("expected finishWorker to release active reservation handle")
		}
		if _, ok := mgr.Get("sess-fenced-prerun"); !ok {
			t.Fatal("expected fenced failed session to remain retained until terminalTTL")
		}
	})

	t.Run("unfenced_omits_and_retires_session", func(t *testing.T) {
		var released atomic.Bool
		sig := newReplaySessionLeaseSignal()
		sig.fail(errReplaySessionLeaseLost)
		mgr := NewScriptDebugManager(nil)
		defer mgr.Close()
		mgr.reserveID = func(_ context.Context, _ string, _ string) (string, func(), *replaySessionLeaseSignal, error) {
			return "sess-unfenced-prerun", func() { released.Store(true) }, sig, nil
		}

		snap, err := mgr.StartConcurrencyChecked("sc-prerun-2", badScript, ScriptDebugStartRequest{
			Mode:        "script_debug",
			Script:      badScript,
			Concurrency: &plan.Options,
		}, plan, nil)
		if err != nil {
			t.Fatalf("StartConcurrencyChecked error: %v", err)
		}
		if snap.Status != ScriptDebugFailed || !snap.RuntimeEvidenceUnavailable {
			t.Fatalf("expected failed + omitted session on lost lease, got status=%s omitted=%v", snap.Status, snap.RuntimeEvidenceUnavailable)
		}
		if !released.Load() {
			t.Fatal("expected finishWorker to release reservation handle")
		}
		if _, ok := mgr.Get("sess-unfenced-prerun"); ok {
			t.Fatal("expected unfenced failed pre-run session to be retired from active map")
		}
	})
}

func TestScriptDebugConcurrencyPreflightValidationParityAndStoredEmptyBody(t *testing.T) {
	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	stored := server.runner.StoreScript(&dsl.Script{
		Name:      "Stored Preflight Validation",
		Protocol:  "http",
		Version:   "1.0.0",
		ProjectID: "proj-preflight-val",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:   []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/ok"}},
	})

	// Empty body on stored concurrency preflight returns 400.
	emptyReq := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/concurrency/preflight", strings.NewReader(""))
	emptyReq.Header.Set("Content-Type", "application/json")
	emptyRec := httptest.NewRecorder()
	server.mux.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusBadRequest || !strings.Contains(emptyRec.Body.String(), "request body is required") {
		t.Fatalf("stored empty body preflight = %d %s, want 400 request body is required", emptyRec.Code, emptyRec.Body.String())
	}

	// Invalid redaction_rules rejected at preflight with 400 (matching start).
	badRedact := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/concurrency/preflight", map[string]any{
		"concurrency": map[string]any{"vusers": 2, "stop": map[string]any{"mode": "iterations", "iterations_per_vuser": 1}},
		"redaction_rules": []map[string]any{
			{"name": "broken", "pattern": "[unclosed", "replacement": "X"},
		},
	})
	if badRedact.Code != http.StatusBadRequest || !strings.Contains(badRedact.Body.String(), "redaction config") {
		t.Fatalf("invalid redaction rules preflight = %d %s, want 400 redaction config", badRedact.Code, badRedact.Body.String())
	}

	// Invalid runtime_profile.har_options rejected at preflight with 400 (matching start).
	badHAR := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", map[string]any{
		"script":      basicHTTPEchoScript("https://example.test", nil),
		"concurrency": map[string]any{"vusers": 2, "stop": map[string]any{"mode": "iterations", "iterations_per_vuser": 1}},
		"runtime_profile": map[string]any{
			"har_options": map[string]any{"bodies": "invalid-mode"},
		},
	})
	if badHAR.Code != http.StatusBadRequest {
		t.Fatalf("invalid har_options preflight = %d %s, want 400", badHAR.Code, badHAR.Body.String())
	}

	// Combined redaction_rules + runtime_overrides.redaction_rules exceeding MaxRedactionRules fails parity at preflight.
	makeRules := func(prefix string, count int) []map[string]any {
		out := make([]map[string]any, 0, count)
		for i := 0; i < count; i++ {
			out = append(out, map[string]any{
				"name":        fmt.Sprintf("%s-%d", prefix, i),
				"pattern":     fmt.Sprintf("%s-token-%d", prefix, i),
				"replacement": "[X]",
			})
		}
		return out
	}
	tooManyCombined := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/concurrency/preflight", map[string]any{
		"concurrency":     map[string]any{"vusers": 2, "stop": map[string]any{"mode": "iterations", "iterations_per_vuser": 1}},
		"redaction_rules": makeRules("top", 100),
		"runtime_overrides": map[string]any{
			"redaction_rules": makeRules("ovr", 35),
		},
	})
	if tooManyCombined.Code != http.StatusBadRequest || !strings.Contains(tooManyCombined.Body.String(), "redaction config") {
		t.Fatalf("combined redaction rules overflow preflight = %d %s, want 400 redaction config", tooManyCombined.Code, tooManyCombined.Body.String())
	}

	// Unique each_occurrence parameter with control_parallel must fail preflight topology check.
	topoResp := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", map[string]any{
		"script": map[string]any{
			"name":     "ParallelUnique",
			"version":  "1.0.0",
			"protocol": "http",
			"config":   map[string]any{"base_url": "https://example.test"},
			"parameters": []map[string]any{
				{
					"name":       "item",
					"type":       "list",
					"values":     []string{"a", "b", "c", "d", "e", "f"},
					"selection":  "unique",
					"update":     "each_occurrence",
					"block_size": 3,
				},
			},
			"actions": []map[string]any{
				{
					"name": "par",
					"type": "control_parallel",
					"branches": []map[string]any{
						{"name": "b1", "actions": []map[string]any{{"name": "g1", "type": "GET", "method": "GET", "target": "/{{param.item}}"}}},
						{"name": "b2", "actions": []map[string]any{{"name": "g2", "type": "GET", "method": "GET", "target": "/{{param.item}}"}}},
					},
				},
			},
		},
		"concurrency": map[string]any{"vusers": 2, "stop": map[string]any{"mode": "iterations", "iterations_per_vuser": 1}},
	})
	if topoResp.Code != http.StatusOK {
		t.Fatalf("topology preflight status=%d body=%s", topoResp.Code, topoResp.Body.String())
	}
	var topoDecoded ScriptDebugConcurrencyPreflightResponse
	if err := json.Unmarshal(topoResp.Body.Bytes(), &topoDecoded); err != nil {
		t.Fatal(err)
	}
	if topoDecoded.Valid || !strings.Contains(strings.Join(topoDecoded.Issues, "; "), "parallel branch") {
		t.Fatalf("expected control_parallel topology rejection in preflight, got valid=%v issues=%v", topoDecoded.Valid, topoDecoded.Issues)
	}
}

func TestScriptDebugConcurrencyDefaultContinueOnErrorTimerAbandonAndSteadyFallbackRPS(t *testing.T) {
	// 1. Default omitted continue_on_error must run Action 2 after Action 1 fails.
	var okHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/step1" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/step2" {
			okHits.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	mgr := NewScriptDebugManager(nil)
	defer mgr.Close()
	defaultScript := &dsl.Script{
		Name:      "DefaultContinue",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: "proj-default-cont",
		Config:    dsl.ScriptConfig{BaseURL: srv.URL},
		Actions: []dsl.Action{
			{Name: "step1", Type: "GET", Method: "GET", Target: "/step1"},
			{Name: "step2", Type: "GET", Method: "GET", Target: "/step2"},
		},
	}
	sess, err := mgr.StartChecked("sc-cont", defaultScript, ScriptDebugStartRequest{
		Mode:   "script_debug",
		Script: defaultScript,
		Concurrency: &ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1},
		},
	})
	if err != nil {
		t.Fatalf("StartChecked failed: %v", err)
	}
	mgr.mu.RLock()
	live := mgr.sessions[sess.ID]
	mgr.mu.RUnlock()
	select {
	case <-live.workerDone:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for default continue_on_error run")
	}
	snap, _ := mgr.Get(sess.ID)
	if snap.Concurrency == nil || snap.Concurrency.Summary == nil {
		t.Fatal("expected summary")
	}
	if okHits.Load() != 2 || snap.Concurrency.Summary.Totals.Requests != 4 || snap.Concurrency.Summary.Totals.RequestFailures != 2 {
		t.Fatalf("expected Action 2 to run after Action 1 failed (okHits=%d totals=%+v)", okHits.Load(), snap.Concurrency.Summary.Totals)
	}

	// 2. armConcurrencyHardStopTimer must arm scheduleWorkerAbandonBackstopLocked and abandon stuck workers.
	mgrTimer := NewScriptDebugManager(nil)
	mgrTimer.retention.workerAbandonGrace = 60 * time.Millisecond
	mgrTimer.concurrencyGracefulStopTimeout = 25 * time.Millisecond
	defer mgrTimer.Close()

	var released atomic.Bool
	sig := newReplaySessionLeaseSignal()
	dummyMGE, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []engine.GroupConfig{{
			Name: "hung", VUsers: 1,
			Script: &dsl.Script{
				Name: "Hung", Version: "1.0.0", Protocol: "http",
				Config:  dsl.ScriptConfig{BaseURL: "https://example.test", RunLogic: dsl.RunLogicConfig{Iterations: 1}},
				Actions: []dsl.Action{{Name: "a", Type: "GET", Method: "GET", Target: "/a"}},
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	hungSess := &ScriptDebugSession{
		ID:                      "timer-abandon-1",
		Mode:                    "concurrency",
		ProjectID:               "proj-timer-abandon",
		Status:                  ScriptDebugRunning,
		concurrencyOperatorStop: true,
		concurrencyStopStage:    1,
		concurrencyEngine:       dummyMGE,
		reservation:             sig,
		releaseID:               func() { released.Store(true) },
		workerDone:              make(chan struct{}),
	}
	mgrTimer.mu.Lock()
	mgrTimer.sessions[hungSess.ID] = hungSess
	mgrTimer.mu.Unlock()
	mgrTimer.armConcurrencyHardStopTimer(hungSess, dummyMGE)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hungSess.mu.RLock()
		abandoned := hungSess.workerAbandoned
		armed := hungSess.abandonArmed
		hungSess.mu.RUnlock()
		if abandoned && armed && released.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	hungSess.mu.RLock()
	abandoned, armed := hungSess.workerAbandoned, hungSess.abandonArmed
	hungSess.mu.RUnlock()
	if !abandoned || !armed || !released.Load() {
		close(hungSess.workerDone)
		t.Fatalf("expected graceful timer escalation to arm and abandon hung worker: abandoned=%v armed=%v released=%v", abandoned, armed, released.Load())
	}
	close(hungSess.workerDone)

	// 3. Steady-state (nil, err) RecordDebugActionEvent increments steadyRequests and SteadyStateRPS.
	start := time.Now().Add(-2 * time.Second)
	steadySink := newScriptDebugConcurrencySink(nil, &ScriptDebugSession{ID: "steady-nil-err", Mode: "concurrency", LogLevel: "info"}, 2, 1, start, 500*time.Millisecond, "info", nil, nil)
	steadySink.OnVUserStarted(0)
	vu0 := 0
	steadySink.RecordDebugActionEvent(engine.ReplayActionEvent{
		ActionName: "pre_action_err", Phase: "action", VUserID: &vu0, RunIteration: 1,
		DurationMs: 2, ErrorMessage: "dial failed", Success: false, CompletedAt: start.Add(1500 * time.Millisecond),
	})
	steadySink.OnVUserFinished(0)
	sum := steadySink.BuildSummary(resolvedConcurrencyPlan{
		TerminationMode: "iterations",
		Options:         ScriptDebugConcurrencyOptions{VUsers: 2, RampUpSeconds: 0, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
	}, "sc-steady", "Steady", "", "", start.Add(2*time.Second), nil, 0, nil, nil)
	// Evaluate with non-zero RampUpMs in BuildSummary plan options:
	sumWithRamp := steadySink.BuildSummary(resolvedConcurrencyPlan{
		TerminationMode: "iterations",
		Options:         ScriptDebugConcurrencyOptions{VUsers: 2, RampUpSeconds: 1, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
	}, "sc-steady", "Steady", "", "", start.Add(2*time.Second), nil, 0, nil, nil)
	if sum.Totals.SteadyStateRPS <= 0 || sumWithRamp.Totals.SteadyStateRPS <= 0 {
		t.Fatalf("expected steady-state (nil, err) fallback to contribute to SteadyStateRPS, got %v / %v", sum.Totals.SteadyStateRPS, sumWithRamp.Totals.SteadyStateRPS)
	}
}

func TestScriptDebugConcurrencyUniqueWrapOnceAndPacingMinDelay(t *testing.T) {
	baseCfg := ScriptDebugConcurrencyOptions{
		VUsers: 2,
		Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 3},
	}

	// 1. Omitted on_exhaustion defaults to "wrap" and passes preflight when rows cover VUser starts.
	wrapScript := &dsl.Script{
		Name:     "UniqueWrap",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Parameters: []dsl.Parameter{{
			Name: "tok", Type: "list", Selection: "unique", Update: "each_iteration",
			BlockSize: 2, Values: []string{"a", "b", "c", "d"},
		}},
		Actions: []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/?t={{param.tok}}"}},
	}
	wrapPlan := evaluateScriptDebugConcurrencyPreflight(nil, "proj-u", wrapScript, baseCfg, nil, "", nil, nil)
	if !wrapPlan.Preflight.Valid {
		t.Fatalf("expected wrap exhaustion policy to pass preflight, got issues=%v", wrapPlan.Preflight.Issues)
	}
	if !strings.Contains(strings.Join(wrapPlan.Preflight.Warnings, " "), "exhaustion policy") {
		t.Fatalf("expected exhaustion warning for wrap policy, got warnings=%v", wrapPlan.Preflight.Warnings)
	}

	// 2. Explicit update: "once" with block_size=4 and 6 rows passes (needs (2-1)*4+1 = 5 <= 6).
	onceScript := &dsl.Script{
		Name:     "UniqueOnce",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Parameters: []dsl.Parameter{{
			Name: "tok", Type: "list", Selection: "unique", Update: "once",
			BlockSize: 4, Values: []string{"a", "b", "c", "d", "e", "f"},
		}},
		Actions: []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/?t={{param.tok}}"}},
	}
	oncePlan := evaluateScriptDebugConcurrencyPreflight(nil, "proj-u", onceScript, ScriptDebugConcurrencyOptions{
		VUsers: 2,
		Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1},
	}, nil, "", nil, nil)
	if !oncePlan.Preflight.Valid {
		t.Fatalf("expected update=once with block_size=4 and 6 rows to pass preflight, got issues=%v", oncePlan.Preflight.Issues)
	}

	// 3. random_delay with MinDelayMs > duration*1000 triggers pacing warning even when MaxDelayMs=0.
	pacingScript := &dsl.Script{
		Name:     "RandomPacingMin",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			Pacing:  dsl.PacingConfig{Type: "random_delay", MinDelayMs: 5000},
		},
		Actions: []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/ok"}},
	}
	pacingPlan := evaluateScriptDebugConcurrencyPreflight(nil, "proj-u", pacingScript, ScriptDebugConcurrencyOptions{
		VUsers: 2,
		Stop:   ScriptDebugConcurrencyStop{Mode: "duration", DurationSeconds: 2},
	}, nil, "", nil, nil)
	if !strings.Contains(strings.Join(pacingPlan.Preflight.Warnings, " "), "Configured pacing") {
		t.Fatalf("expected random_delay MinDelayMs warning, got warnings=%v", pacingPlan.Preflight.Warnings)
	}

	// 4. armConcurrencyHardStopTimer must no-op without installing timer if stage already escalated to 2.
	mgr := NewScriptDebugManager(nil)
	defer mgr.Close()
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		TerminationMode: dsl.TerminationDuration,
		Duration:        time.Second,
		Groups: []engine.GroupConfig{{
			Name: "noop", VUsers: 1,
			Script: &dsl.Script{
				Name: "Noop", Version: "1.0.0", Protocol: "http",
				Config:  dsl.ScriptConfig{BaseURL: "https://example.test"},
				Actions: []dsl.Action{{Name: "a", Type: "GET", Method: "GET", Target: "/a"}},
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	escalatedSess := &ScriptDebugSession{
		ID:                   "timer-noop",
		Mode:                 "concurrency",
		Status:               ScriptDebugRunning,
		concurrencyStopStage: 2,
	}
	mgr.armConcurrencyHardStopTimer(escalatedSess, mge)
	if escalatedSess.concurrencyStopTimer != nil {
		escalatedSess.concurrencyStopTimer.Stop()
		t.Fatal("expected armConcurrencyHardStopTimer not to install timer when concurrencyStopStage != 1")
	}
}

func TestScriptDebugConcurrencyAutoAllocateOversizedBlockAndAbandonCleanup(t *testing.T) {
	// 1. Unique AutoAllocate (block_size=0) with wrap & 6 rows for 3 VUs x 4 iters:
	// must reject cleanly WITHOUT contradictory "excess iterations will wrap" warning.
	autoInsufficient := &dsl.Script{
		Name:     "AutoWrapInsufficient",
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Parameters: []dsl.Parameter{{
			Name: "tok", Type: "list", Selection: "unique", Update: "each_iteration",
			AutoAllocate: true, Values: []string{"1", "2", "3", "4", "5", "6"},
		}},
		Actions: []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/?t={{param.tok}}"}},
	}
	autoPlan := evaluateScriptDebugConcurrencyPreflight(nil, "proj-u2", autoInsufficient, ScriptDebugConcurrencyOptions{
		VUsers: 3,
		Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 4},
	}, nil, "", nil, nil)
	if autoPlan.Preflight.Valid {
		t.Fatal("expected insufficient AutoAllocate unique rows to fail preflight")
	}
	if strings.Contains(strings.Join(autoPlan.Preflight.Warnings, " "), "exhaustion policy") {
		t.Fatalf("unexpected contradictory exhaustion warning on failing AutoAllocate preflight: %v", autoPlan.Preflight.Warnings)
	}

	// 2. BlockSize > evalIterations (block_size=5, 2 VUs x 2 iters, 7 rows) passes cleanly for both error & wrap.
	for _, exPolicy := range []string{"error", "wrap"} {
		oversizedScript := &dsl.Script{
			Name:     "OversizedBlock_" + exPolicy,
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
			Parameters: []dsl.Parameter{{
				Name: "tok", Type: "list", Selection: "unique", Update: "each_iteration",
				OnExhaustion: exPolicy, BlockSize: 5, Values: []string{"1", "2", "3", "4", "5", "6", "7"},
			}},
			Actions: []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/?t={{param.tok}}"}},
		}
		plan := evaluateScriptDebugConcurrencyPreflight(nil, "proj-u2", oversizedScript, ScriptDebugConcurrencyOptions{
			VUsers: 2,
			Stop:   ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 2},
		}, nil, "", nil, nil)
		if !plan.Preflight.Valid {
			t.Fatalf("exPolicy=%s: expected valid preflight for block_size=5, iters=2, 7 rows, got issues=%v", exPolicy, plan.Preflight.Issues)
		}
		if strings.Contains(strings.Join(plan.Preflight.Warnings, " "), "exhaustion policy") {
			t.Fatalf("exPolicy=%s: unexpected false exhaustion warning: %v", exPolicy, plan.Preflight.Warnings)
		}
	}

	// 3. abandonUnresponsiveWorker cleans timer, Progress, and marks sink unavailable;
	// stopForProject skips retention append when evidenceUnavailable is set.
	mgr := NewScriptDebugManager(nil)
	defer mgr.Close()
	ret := newConcurrencyRetentionBuffer(100, 1<<20, 10, 100, 1<<20)
	timer := time.AfterFunc(time.Hour, func() {})
	sessAbandon := &ScriptDebugSession{
		ID:                   "abandon-cleanup-1",
		Mode:                 "concurrency",
		ProjectID:            "proj-abandon",
		Status:               ScriptDebugRunning,
		concurrencyStopTimer: timer,
		concurrencyRetention: ret,
		workerDone:           make(chan struct{}),
		Concurrency: &ScriptDebugSessionConcurrency{
			Progress: &ScriptDebugConcurrencyProgress{Phase: "stopping"},
		},
	}
	sinkAbandon := newScriptDebugConcurrencySink(mgr, sessAbandon, 2, 1, time.Now(), 0, "info", nil, ret)
	sessAbandon.concurrencySink = sinkAbandon
	mgr.abandonUnresponsiveWorker(sessAbandon, time.Second)
	close(sessAbandon.workerDone)
	if !sinkAbandon.evidenceUnavailable.Load() {
		t.Fatal("expected abandonUnresponsiveWorker to mark sink evidenceUnavailable")
	}
	if sessAbandon.concurrencyStopTimer != nil || sessAbandon.Concurrency.Progress != nil {
		t.Fatalf("expected timer and Progress cleared on abandon, got timer=%v progress=%v", sessAbandon.concurrencyStopTimer, sessAbandon.Concurrency.Progress)
	}

	// Unavailable sink must not accept stop control logs in stopForProject.
	ret2 := newConcurrencyRetentionBuffer(100, 1<<20, 10, 100, 1<<20)
	sessOmit := &ScriptDebugSession{
		ID:                   "stop-omit-log-1",
		Mode:                 "concurrency",
		ProjectID:            "proj-stop-omit",
		Status:               ScriptDebugRunning,
		concurrencyRetention: ret2,
		workerDone:           make(chan struct{}),
		Concurrency:          &ScriptDebugSessionConcurrency{},
	}
	sinkOmit := newScriptDebugConcurrencySink(mgr, sessOmit, 2, 1, time.Now(), 0, "info", nil, ret2)
	sinkOmit.markEvidenceUnavailable()
	sessOmit.concurrencySink = sinkOmit
	mgr.mu.Lock()
	mgr.sessions[sessOmit.ID] = sessOmit
	mgr.mu.Unlock()
	if _, ok := mgr.StopForProject(sessOmit.ID, "proj-stop-omit"); !ok {
		t.Fatal("expected StopForProject to return ok")
	}
	sinkOmit.retentionMu.Lock()
	logsLen := len(ret2.logs)
	sinkOmit.retentionMu.Unlock()
	close(sessOmit.workerDone)
	if logsLen != 0 {
		t.Fatalf("expected 0 control logs appended when evidenceUnavailable is true, got %d", logsLen)
	}
}

func TestScriptDebugConcurrencyPreflightUniqueBlockSizeSmallerThanIterations(t *testing.T) {
	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	buildPayload := func(updateMode, onExhaustion string) map[string]any {
		scr := basicHTTPEchoScript("https://example.test", nil)
		scr["data_sources"] = []map[string]any{{
			"name":             "users",
			"type":             "csv",
			"inline_data":      "username\nu1\nu2\nu3\nu4\nu5\nu6\nu7\nu8\nu9\nu10\n",
			"strategy":         "unique",
			"first_row_header": true,
		}}
		scr["parameters"] = []map[string]any{{
			"name":          "username",
			"type":          "file",
			"data_source":   "users",
			"column":        "username",
			"selection":     "unique",
			"update":        updateMode,
			"on_exhaustion": onExhaustion,
			"block_size":    2,
		}}
		return map[string]any{
			"project_id": "proj-block-size",
			"script":     scr,
			"concurrency": map[string]any{
				"vusers": 2,
				"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": 3},
			},
		}
	}

	t.Run("each_iteration_wrap_warns", func(t *testing.T) {
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", buildPayload("each_iteration", "wrap"))
		if rec.Code != http.StatusOK {
			t.Fatalf("preflight status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp ScriptDebugConcurrencyPreflightResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Valid {
			t.Fatalf("expected valid=true under wrap exhaustion, issues=%v", resp.Issues)
		}
		if !strings.Contains(strings.Join(resp.Warnings, " | "), "block size 2 smaller than 3 planned iteration(s)") {
			t.Fatalf("expected block size exhaustion warning, got warnings=%v", resp.Warnings)
		}
		if len(resp.DataRequirements) != 1 {
			t.Fatalf("expected 1 data requirement, got %d", len(resp.DataRequirements))
		}
	})

	t.Run("each_iteration_error_blocks_and_omits_misleading_requirement", func(t *testing.T) {
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", buildPayload("each_iteration", "error"))
		if rec.Code != http.StatusOK {
			t.Fatalf("preflight status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp ScriptDebugConcurrencyPreflightResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Valid {
			t.Fatalf("expected valid=false under error exhaustion when block_size < iterations, warnings=%v", resp.Warnings)
		}
		if !strings.Contains(strings.Join(resp.Issues, " | "), "has a block smaller than the planned iteration requirement") {
			t.Fatalf("expected CompileParameterAllocation block size issue, got issues=%v", resp.Issues)
		}
		if len(resp.DataRequirements) != 0 {
			t.Fatalf("expected DataRequirements omitted when error block_size < iterations, got %+v", resp.DataRequirements)
		}
	})

	t.Run("each_occurrence_error_stays_valid_and_warns", func(t *testing.T) {
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", buildPayload("each_occurrence", "error"))
		if rec.Code != http.StatusOK {
			t.Fatalf("preflight status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp ScriptDebugConcurrencyPreflightResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Valid {
			t.Fatalf("expected valid=true for each_occurrence matching CompileParameterAllocation, issues=%v", resp.Issues)
		}
		if !strings.Contains(strings.Join(resp.Warnings, " | "), "block size 2 smaller than 3 planned iteration(s)") {
			t.Fatalf("expected block size exhaustion warning for each_occurrence, got warnings=%v", resp.Warnings)
		}
	})

	t.Run("same_line_follower_uses_root_master_update_policy", func(t *testing.T) {
		buildSameLine := func(masterUpdate, followerUpdate, csvRows string, iters int) map[string]any {
			scr := basicHTTPEchoScript("https://example.test", nil)
			scr["data_sources"] = []map[string]any{{
				"name":             "users",
				"type":             "csv",
				"inline_data":      csvRows,
				"first_row_header": true,
			}}
			scr["parameters"] = []map[string]any{
				{
					"name":        "url",
					"type":        "file",
					"data_source": "users",
					"column":      "url",
					"selection":   "sequential",
					"update":      masterUpdate,
				},
				{
					"name":          "user",
					"type":          "file",
					"data_source":   "users",
					"column":        "user",
					"selection":     "unique",
					"auto_allocate": true,
					"same_line_as":  "url",
					"update":        followerUpdate,
					"on_exhaustion": "error",
				},
			}
			return map[string]any{
				"project_id": "proj-same-line",
				"script":     scr,
				"concurrency": map[string]any{
					"vusers": 2,
					"stop":   map[string]any{"mode": "iterations", "iterations_per_vuser": iters},
				},
			}
		}

		// Once master with stale each_iteration follower: 2 rows suffice for 2 VUsers x 2 iterations.
		rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", buildSameLine("once", "each_iteration", "url,user\nu1,a\nu2,b\n", 2))
		if rec.Code != http.StatusOK {
			t.Fatalf("preflight status=%d body=%s", rec.Code, rec.Body.String())
		}
		var onceResp ScriptDebugConcurrencyPreflightResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &onceResp); err != nil {
			t.Fatal(err)
		}
		if !onceResp.Valid || len(onceResp.DataRequirements) != 1 {
			t.Fatalf("expected valid once master preflight with 1 requirement, got valid=%v issues=%v reqs=%+v", onceResp.Valid, onceResp.Issues, onceResp.DataRequirements)
		}
		if got, ok := onceResp.DataRequirements[0].RowsNeeded.(float64); !ok || got != 2 {
			t.Fatalf("expected RowsNeeded=2 for once master, got %#v", onceResp.DataRequirements[0].RowsNeeded)
		}

		// each_occurrence master with stale once follower: rejected and omits DataRequirements.
		rec = doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", buildSameLine("each_occurrence", "once", "url,user\nu1,a\nu2,b\nu3,c\nu4,d\n", 2))
		if rec.Code != http.StatusOK {
			t.Fatalf("preflight status=%d body=%s", rec.Code, rec.Body.String())
		}
		var occResp ScriptDebugConcurrencyPreflightResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &occResp); err != nil {
			t.Fatal(err)
		}
		if occResp.Valid || len(occResp.DataRequirements) != 0 {
			t.Fatalf("expected invalid preflight with omitted DataRequirements for each_occurrence master, got valid=%v issues=%v reqs=%+v", occResp.Valid, occResp.Issues, occResp.DataRequirements)
		}
		if !strings.Contains(strings.Join(occResp.Issues, " | "), "requires an explicit block size for each-occurrence allocation") {
			t.Fatalf("expected explicit block size issue, got issues=%v", occResp.Issues)
		}
	})
}

func TestScriptDebugConcurrencyNoSpuriousProgressBroadcastAfterTerminal(t *testing.T) {
	hub := NewHub()
	t.Cleanup(hub.Stop)
	mgr := NewScriptDebugManager(hub)
	defer mgr.Close()

	ret := newConcurrencyRetentionBuffer(100, 1<<20, 10, 100, 1<<20)
	now := time.Now().UTC()
	sess := &ScriptDebugSession{
		ID:                   "term-no-broadcast",
		Mode:                 "concurrency",
		ProjectID:            "proj-term-ws",
		Status:               ScriptDebugStopped,
		CompletedAt:          &now,
		concurrencyRetention: ret,
		workerDone:           make(chan struct{}),
		Concurrency: &ScriptDebugSessionConcurrency{
			Config:   ScriptDebugConcurrencyOptions{VUsers: 2, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
			Progress: &ScriptDebugConcurrencyProgress{Phase: "stopping"},
		},
	}
	sink := newScriptDebugConcurrencySink(mgr, sess, 2, 1, now, 0, "info", nil, ret)
	sess.concurrencySink = sink
	mgr.mu.Lock()
	mgr.sessions[sess.ID] = sess
	mgr.mu.Unlock()

	if _, ok := mgr.StopForProject(sess.ID, "proj-term-ws"); !ok {
		t.Fatal("expected StopForProject ok on terminal session")
	}
	plan := resolvedConcurrencyPlan{
		Options:            ScriptDebugConcurrencyOptions{VUsers: 2, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
		IterationsPerVUser: 1,
	}
	testScript := &dsl.Script{
		Name:     "S",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL:  "https://example.test",
			RunLogic: dsl.RunLogicConfig{Iterations: 1},
		},
		Actions: []dsl.Action{{Name: "act", Type: "GET", Method: "GET", Target: "/"}},
	}
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups:          []engine.GroupConfig{{Name: "default", VUsers: 2, Script: testScript}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	mgr.finalizeConcurrencyWorker(context.Background(), nil, sess, mge, sink, plan, testScript, "s-1", "rev-1", "hash-1", 0, nil, nil)
	close(sess.workerDone)

	var seenTypes []string
drainLoop:
	for {
		select {
		case raw := <-hub.broadcast:
			var env map[string]any
			if err := json.Unmarshal(raw.payload, &env); err == nil {
				if typ, _ := env["type"].(string); typ != "" {
					seenTypes = append(seenTypes, typ)
				}
			}
		default:
			break drainLoop
		}
	}
	for _, typ := range seenTypes {
		if typ == "script_debug_concurrency_progress" {
			t.Fatalf("unexpected spurious script_debug_concurrency_progress broadcast after terminal: %v", seenTypes)
		}
	}

	// Direct broadcast calls on terminal session or nil Progress must also be dropped.
	mgr.broadcast("script_debug_concurrency_progress", sess, -1, nil, nil, nil)
	sessNilProg := &ScriptDebugSession{
		ID:          "running-nil-progress",
		Mode:        "concurrency",
		Status:      ScriptDebugRunning,
		Concurrency: &ScriptDebugSessionConcurrency{},
	}
	mgr.broadcast("script_debug_concurrency_progress", sessNilProg, -1, nil, nil, nil)
	if len(hub.broadcast) != 0 {
		t.Fatalf("expected 0 progress broadcasts for terminal or nil-Progress sessions, got %d", len(hub.broadcast))
	}
}

func TestScriptDebugConcurrencyProgressPhaseMonotonicStopping(t *testing.T) {
	sess := &ScriptDebugSession{
		ID:                   "phase-monotonic-1",
		Mode:                 "concurrency",
		Status:               ScriptDebugRunning,
		concurrencyStopStage: 1,
		Concurrency: &ScriptDebugSessionConcurrency{
			Progress: &ScriptDebugConcurrencyProgress{Phase: "stopping"},
		},
	}
	staleProg := &ScriptDebugConcurrencyProgress{Phase: "steady"}
	if ok := applyConcurrencyProgressLocked(sess, staleProg); !ok {
		t.Fatal("expected applyConcurrencyProgressLocked to return true for running session")
	}
	if sess.Concurrency.Progress.Phase != "stopping" {
		t.Fatalf("expected Progress.Phase to stay stopping, got %q", sess.Concurrency.Progress.Phase)
	}

	sess.concurrencyStopStage = 0
	sess.Concurrency.Progress = &ScriptDebugConcurrencyProgress{Phase: "stopping"}
	rampingProg := &ScriptDebugConcurrencyProgress{Phase: "ramping"}
	if ok := applyConcurrencyProgressLocked(sess, rampingProg); !ok {
		t.Fatal("expected applyConcurrencyProgressLocked to return true when prior phase is stopping")
	}
	if sess.Concurrency.Progress.Phase != "stopping" {
		t.Fatalf("expected prior stopping phase preserved, got %q", sess.Concurrency.Progress.Phase)
	}

	sess.Status = ScriptDebugCompleted
	if ok := applyConcurrencyProgressLocked(sess, &ScriptDebugConcurrencyProgress{Phase: "steady"}); ok {
		t.Fatal("expected applyConcurrencyProgressLocked to return false on terminal session")
	}
}

func TestScriptDebugConcurrencyRuntimeProfileLogLevelParity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	server := NewServer(ServerConfig{})
	defer server.scriptDebug.Close()

	scr := basicHTTPEchoScript(srv.URL, nil)
	scr["config"].(map[string]any)["log"] = map[string]any{"level": "extended"}
	sid := uuid.NewString()
	rec := doConcurrencyJSONRequest(t, server, http.MethodPost, "/api/v1/scripts/debug/sessions", map[string]any{
		"project_id":        "proj-log-parity",
		"replay_session_id": sid,
		"script":            scr,
		"concurrency": map[string]any{
			"vusers":     2,
			"think_time": "ignore",
			"stop":       map[string]any{"mode": "iterations", "iterations_per_vuser": 1},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
	}
	sess := waitForConcurrencyTerminalHTTP(t, server, sid)
	if sess.LogLevel != "debug" || sess.RuntimeProfile.LogLevel != "debug" {
		t.Fatalf("expected LogLevel and RuntimeProfile.LogLevel == debug, got %q / %q", sess.LogLevel, sess.RuntimeProfile.LogLevel)
	}
}

func TestScriptDebugConcurrencyStopWhileFinalizingPreservesConsistency(t *testing.T) {
	hub := NewHub()
	t.Cleanup(hub.Stop)
	mgr := NewScriptDebugManager(hub)
	defer mgr.Close()

	ret := newConcurrencyRetentionBuffer(100, 1<<20, 10, 100, 1<<20)
	now := time.Now().UTC()
	sess := &ScriptDebugSession{
		ID:                    "finalizing-stop-guard-1",
		Mode:                  "concurrency",
		ProjectID:             "proj-fin-stop",
		Status:                ScriptDebugRunning,
		concurrencyFinalizing: true,
		concurrencyRetention:  ret,
		workerDone:            make(chan struct{}),
		Concurrency: &ScriptDebugSessionConcurrency{
			Config:   ScriptDebugConcurrencyOptions{VUsers: 2, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
			Progress: &ScriptDebugConcurrencyProgress{Phase: "finalizing"},
		},
	}
	sink := newScriptDebugConcurrencySink(mgr, sess, 2, 1, now, 0, "info", nil, ret)
	sess.concurrencySink = sink
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []engine.GroupConfig{{
			Name:   "default",
			VUsers: 2,
			Script: &dsl.Script{
				Name:     "S",
				Version:  "1.0.0",
				Protocol: "http",
				Config:   dsl.ScriptConfig{BaseURL: "https://example.test", RunLogic: dsl.RunLogicConfig{Iterations: 1}},
				Actions:  []dsl.Action{{Name: "act", Type: "GET", Method: "GET", Target: "/"}},
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	sess.concurrencyEngine = mge
	mgr.mu.Lock()
	mgr.sessions[sess.ID] = sess
	mgr.mu.Unlock()

	snap, ok := mgr.StopForProject(sess.ID, "proj-fin-stop")
	close(sess.workerDone)
	if !ok {
		t.Fatal("expected StopForProject to return ok")
	}
	if snap.Concurrency == nil || snap.Concurrency.Progress == nil || snap.Concurrency.Progress.Phase != "finalizing" {
		t.Fatalf("expected Progress.Phase to stay finalizing, got %+v", snap.Concurrency)
	}
	if sess.concurrencyOperatorStop || sink.stoppedByOperator.Load() || sess.concurrencyStopStage != 0 {
		t.Fatalf("expected stop flags untouched while finalizing: opStop=%v sinkStopped=%v stage=%d", sess.concurrencyOperatorStop, sink.stoppedByOperator.Load(), sess.concurrencyStopStage)
	}
	mgr.armConcurrencyHardStopTimer(sess, mge)
	if sess.concurrencyStopTimer != nil {
		t.Fatal("expected armConcurrencyHardStopTimer to no-op while finalizing")
	}
	if len(hub.broadcast) != 0 {
		t.Fatalf("expected 0 progress broadcasts while finalizing, got %d", len(hub.broadcast))
	}
}

func TestScriptDebugConcurrencyReleasesEngineAndAvoidsDuplicateRetention(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer target.Close()

	server, _ := newSavedRunsTestServer(t)

	stored, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID:        "conc-release-retention-script",
		Name:      "Release Retention Script",
		Version:   "1.0.0",
		Protocol:  "http",
		ProjectID: "proj-a",
		Config:    dsl.ScriptConfig{BaseURL: target.URL},
		Actions: []dsl.Action{
			{Name: "step-1", Type: "GET", Method: "GET", Target: "/one"},
			{Name: "step-2", Type: "GET", Method: "GET", Target: "/two"},
		},
	})
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}

	sid := uuid.NewString()
	rec := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/scripts/"+stored.ID+"/debug/sessions", "editor-a", "proj-a=editor", map[string]any{
		"project_id":        "proj-a",
		"replay_session_id": sid,
		"log_level":         "debug",
		"runtime_profile":   map[string]any{"capture_mode": "diagnostic", "har_options": map[string]any{"bodies": "none"}},
		"concurrency": map[string]any{
			"vusers":  2,
			"capture": map[string]any{"sampled_vusers": 2},
			"stop":    map[string]any{"mode": "iterations", "iterations_per_vuser": 2},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", rec.Code, rec.Body.String())
	}
	var full *ScriptDebugSession
	pollDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(pollDeadline) {
		g := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/script-debug/sessions/"+sid, "editor-a", "proj-a=editor", nil)
		if g.Code == http.StatusOK {
			var resp ScriptDebugSessionResponse
			if err := json.Unmarshal(g.Body.Bytes(), &resp); err == nil && resp.Session != nil {
				if replaySessionStatusTerminal(resp.Session.Status) && resp.Session.Concurrency != nil && resp.Session.Concurrency.Summary != nil {
					full = resp.Session
					break
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if full == nil {
		t.Fatalf("timed out waiting for terminal session %s", sid)
	}

	// Wait briefly for worker goroutine's deferred finishWorker to close workerDone.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		server.scriptDebug.mu.RLock()
		rawSess := server.scriptDebug.sessions[sid]
		server.scriptDebug.mu.RUnlock()
		if rawSess != nil {
			rawSess.mu.Lock()
			finished := rawSess.workerHasFinishedLocked()
			rawSess.mu.Unlock()
			if finished {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	server.scriptDebug.mu.RLock()
	liveSess := server.scriptDebug.sessions[sid]
	server.scriptDebug.mu.RUnlock()
	if liveSess == nil {
		t.Fatal("expected live session in manager")
	}

	liveSess.mu.Lock()
	hasEngine := liveSess.concurrencyEngine != nil
	rawLogsLen := len(liveSess.Logs)
	rawOutputLen := len(liveSess.RawOutput)
	rawEventsLen := len(liveSess.Events)
	var finalReportEventsLen int
	hasFinalReport := liveSess.FinalReport != nil
	if hasFinalReport {
		finalReportEventsLen = len(liveSess.FinalReport.Events)
	}
	sink := liveSess.concurrencySink
	liveSess.mu.Unlock()

	if hasEngine {
		t.Fatal("expected live session concurrencyEngine to be cleared after completion")
	}
	if !hasFinalReport {
		t.Fatal("expected live session FinalReport metadata to remain present")
	}
	if rawLogsLen != 0 || rawOutputLen != 0 || rawEventsLen != 0 || finalReportEventsLen != 0 {
		t.Fatalf("expected zero duplicate retained slices on live session: logs=%d raw=%d events=%d report.events=%d",
			rawLogsLen, rawOutputLen, rawEventsLen, finalReportEventsLen)
	}
	if sink == nil {
		t.Fatal("expected concurrencySink reference for retention reads")
	}
	sink.timelineMu.Lock()
	bucketsNil := sink.timelineBuckets == nil
	budgetNil := sink.timelineBudget == nil
	sink.timelineMu.Unlock()
	sink.retentionMu.Lock()
	errSamplesNil := sink.errorSampleIDs == nil
	sink.retentionMu.Unlock()
	if !bucketsNil || !budgetNil || !errSamplesNil {
		t.Fatalf("expected post-summary accumulators released: bucketsNil=%v budgetNil=%v errSamplesNil=%v",
			bucketsNil, budgetNil, errSamplesNil)
	}

	// Verify WebSocket terminal broadcast and terminalSnapshot preserve logs/raw_output
	// and terminal report events without retaining duplicates on liveSess.
	var (
		seenWSCompleted bool
		wsReportEvents  int
		wsSessionLogs   int
		wsSessionRaw    int
		wsSessionEvents int
		wsSessionReport *engine.ReplayReport
	)
drainHub:
	for {
		select {
		case msg := <-server.hub.broadcast:
			var wsMsg struct {
				Type            string               `json:"type"`
				ReplaySessionID string               `json:"replay_session_id"`
				Session         *ScriptDebugSession  `json:"session"`
				Report          *engine.ReplayReport `json:"report"`
			}
			if err := json.Unmarshal(msg.payload, &wsMsg); err == nil && wsMsg.ReplaySessionID == sid && wsMsg.Type == "script_debug_completed" {
				seenWSCompleted = true
				if wsMsg.Report != nil {
					wsReportEvents = len(wsMsg.Report.Events)
				}
				if wsMsg.Session != nil {
					wsSessionLogs = len(wsMsg.Session.Logs)
					wsSessionRaw = len(wsMsg.Session.RawOutput)
					wsSessionEvents = len(wsMsg.Session.Events)
					wsSessionReport = wsMsg.Session.FinalReport
				}
			}
		default:
			break drainHub
		}
	}
	if !seenWSCompleted {
		t.Fatal("expected script_debug_completed WebSocket broadcast on hub")
	}
	if wsReportEvents < 4 || wsSessionLogs < 4 || wsSessionRaw < 4 {
		t.Fatalf("WS terminal delivery missing evidence: report.events=%d session.logs=%d session.raw=%d", wsReportEvents, wsSessionLogs, wsSessionRaw)
	}
	if wsSessionEvents != 0 || wsSessionReport != nil {
		t.Fatalf("expected WS terminal session frame to omit duplicated events/report: events=%d report=%v", wsSessionEvents, wsSessionReport)
	}

	termSnap := liveSess.terminalSnapshot()
	if len(termSnap.Logs) < 4 || len(termSnap.RawOutput) < 4 || len(termSnap.Events) != 0 || termSnap.FinalReport != nil {
		t.Fatalf("unexpected terminalSnapshot: logs=%d raw=%d events=%d finalReport=%v", len(termSnap.Logs), len(termSnap.RawOutput), len(termSnap.Events), termSnap.FinalReport)
	}

	// Verify full GET, cursor GET, HAR availability/export, TXT/CSV/JSON exports, and saved run still work.
	if len(full.Events) < 4 || len(full.Logs) < 4 || len(full.RawOutput) < 4 {
		t.Fatalf("full snapshot missing retained evidence: events=%d logs=%d raw=%d", len(full.Events), len(full.Logs), len(full.RawOutput))
	}
	if !full.HAR.Available || full.HAR.RetainedRequestCount < 4 {
		t.Fatalf("expected HAR availability from concurrency retention, got %+v", full.HAR)
	}

	midEventIdx := full.Events[1].EventIndex
	midLogSeq := full.Logs[1].Seq
	cursorRec := doSavedRunTrustedReq(t, server, http.MethodGet, fmt.Sprintf("/api/v1/script-debug/sessions/%s?events_after=%d&logs_after=%d", sid, midEventIdx, midLogSeq), "editor-a", "proj-a=editor", nil)
	if cursorRec.Code != http.StatusOK {
		t.Fatalf("cursor GET status=%d body=%s", cursorRec.Code, cursorRec.Body.String())
	}
	var cursorResp ScriptDebugSessionResponse
	if err := json.Unmarshal(cursorRec.Body.Bytes(), &cursorResp); err != nil || cursorResp.Session == nil {
		t.Fatalf("decode cursor GET: %v", err)
	}
	if len(cursorResp.Session.Events) == 0 || len(cursorResp.Session.Logs) == 0 {
		t.Fatalf("expected cursor delta events and logs after mid cursors, got events=%d logs=%d", len(cursorResp.Session.Events), len(cursorResp.Session.Logs))
	}
	for _, ev := range cursorResp.Session.Events {
		if ev.EventIndex <= midEventIdx {
			t.Fatalf("cursor GET returned stale event %d <= %d", ev.EventIndex, midEventIdx)
		}
	}
	for _, lg := range cursorResp.Session.Logs {
		if lg.Seq <= midLogSeq {
			t.Fatalf("cursor GET returned stale log %d <= %d", lg.Seq, midLogSeq)
		}
	}

	jsonExp := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"/export?format=json", "editor-a", "proj-a=editor", nil)
	if jsonExp.Code != http.StatusOK || !strings.Contains(jsonExp.Body.String(), defaultScriptDebugConcurrencyExportRunSchema) {
		t.Fatalf("json export status=%d body=%s", jsonExp.Code, jsonExp.Body.String())
	}

	csvExp := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"/export?format=csv", "editor-a", "proj-a=editor", nil)
	if csvExp.Code != http.StatusOK || !strings.Contains(csvExp.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv export status=%d ct=%s", csvExp.Code, csvExp.Header().Get("Content-Type"))
	}

	harExp := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"/export?format=har", "editor-a", "proj-a=editor", nil)
	if harExp.Code != http.StatusOK || !strings.Contains(harExp.Body.String(), `"entries"`) {
		t.Fatalf("har export status=%d body=%s", harExp.Code, harExp.Body.String())
	}

	logExp := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/script-debug/sessions/"+sid+"/export?format=log", "editor-a", "proj-a=editor", nil)
	if logExp.Code != http.StatusOK || strings.TrimSpace(logExp.Body.String()) == "" {
		t.Fatalf("log export status=%d body=%s", logExp.Code, logExp.Body.String())
	}

	saveRec := doSavedRunTrustedReq(t, server, http.MethodPost, "/api/v1/script-debug/sessions/"+sid+"/save", "editor-a", "proj-a=editor", map[string]any{
		"name": "Saved Release Check",
	})
	if saveRec.Code != http.StatusCreated && saveRec.Code != http.StatusOK {
		t.Fatalf("save run status=%d body=%s", saveRec.Code, saveRec.Body.String())
	}
	var savedResp ScriptDebugSavedRunSaveResponse
	if err := json.Unmarshal(saveRec.Body.Bytes(), &savedResp); err != nil {
		t.Fatalf("decode saved run: %v", err)
	}
	evRec := doSavedRunTrustedReq(t, server, http.MethodGet, "/api/v1/scripts/"+stored.ID+"/debug/runs/"+savedResp.Run.ID+"/evidence", "editor-a", "proj-a=editor", nil)
	if evRec.Code != http.StatusOK || !strings.Contains(evRec.Body.String(), `"step-1"`) {
		t.Fatalf("saved evidence status=%d body=%s", evRec.Code, evRec.Body.String())
	}
}

func TestScriptDebugConcurrencySinkIgnoresLateCallbacksAfterSummaryRelease(t *testing.T) {
	now := time.Now().UTC()
	ret := newConcurrencyRetentionBuffer(32, 1<<20, 8, 32, 1<<20)
	sess := &ScriptDebugSession{
		ID:                   "late-callback-sess",
		Mode:                 "concurrency",
		ProjectID:            "proj-late",
		LogLevel:             "debug",
		concurrencyRetention: ret,
	}
	sink := newScriptDebugConcurrencySink(nil, sess, 4, 2, now, 0, "debug", nil, ret)
	sess.concurrencySink = sink

	vu0 := 0
	if err := sink.RecordResult(&protocol.Result{
		VUserID:    vu0,
		Phase:      "action",
		ActionName: "initial-ok",
		Success:    true,
		StartTime:  now,
		Duration:   10 * time.Millisecond,
	}); err != nil {
		t.Fatalf("RecordResult: %v", err)
	}
	sink.RecordDebugActionEvent(engine.ReplayActionEvent{
		VUserID:      &vu0,
		RunIteration: 1,
		Phase:        "action",
		ActionName:   "initial-ok",
		Success:      true,
		StartedAt:    now,
		CompletedAt:  now.Add(10 * time.Millisecond),
		DurationMs:   10,
	})
	logHandler := sink.NewLogHandler()
	_ = logHandler.Handle(context.Background(), slog.NewRecord(now, slog.LevelInfo, "before-release", 0))

	plan := resolvedConcurrencyPlan{
		Options:            ScriptDebugConcurrencyOptions{VUsers: 4, Stop: ScriptDebugConcurrencyStop{Mode: "iterations", IterationsPerVUser: 1}},
		IterationsPerVUser: 1,
	}
	_ = sink.BuildSummary(plan, "s-1", "S", "rev-1", "hash-1", now.Add(50*time.Millisecond), nil, 1, nil, nil)
	sink.releaseSummaryAccumulators()

	beforeReqs := sink.liveRequests.Load()
	beforeFails := sink.liveFailures.Load()
	sink.retentionMu.Lock()
	beforeEvents := len(ret.failureEvents) + len(ret.sampledEvents)
	beforeLogs := len(ret.logs)
	sink.retentionMu.Unlock()

	if logHandler.Enabled(context.Background(), slog.LevelError) {
		t.Fatal("expected slog handler Enabled to return false after summary release")
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		vu := g % 4
		wg.Add(1)
		go func(vuserID, workerIdx int) {
			defer wg.Done()
			v := vuserID
			_ = sink.RecordResult(&protocol.Result{
				VUserID:      v,
				Iteration:    int64(workerIdx + 2),
				Phase:        "action",
				ActionName:   "late-fail",
				StatusCode:   500,
				ErrorMessage: "late HTTP 500",
				Success:      false,
				StartTime:    now,
				Duration:     5 * time.Millisecond,
			})
			_ = sink.RecordTransaction(&protocol.Result{
				VUserID:             v,
				Iteration:           int64(workerIdx + 2),
				Phase:               "action",
				ActionName:          "late-tx",
				BusinessTransaction: true,
				Success:             false,
				StartTime:           now,
				Duration:            5 * time.Millisecond,
			})
			// Unmatched late failure event must not fall back into shard map allocation.
			sink.RecordDebugActionEvent(engine.ReplayActionEvent{
				VUserID:      &v,
				RunIteration: workerIdx + 10,
				Phase:        "action",
				ActionName:   "late-unmatched-fail",
				StatusCode:   502,
				ErrorMessage: "late bad gateway",
				Success:      false,
				StartedAt:    now,
				CompletedAt:  now.Add(5 * time.Millisecond),
				DurationMs:   5,
			})
			// Passing sampled event must not touch retention.
			sink.RecordDebugActionEvent(engine.ReplayActionEvent{
				VUserID:      &v,
				RunIteration: workerIdx + 20,
				Phase:        "action",
				ActionName:   "late-pass",
				Success:      true,
				StartedAt:    now,
				CompletedAt:  now.Add(5 * time.Millisecond),
				DurationMs:   5,
			})
			sink.recordTimelineSample(now.Add(2*time.Second), false, 12, true, false)
			_ = logHandler.Handle(context.Background(), slog.NewRecord(now, slog.LevelError, "late-log", 0))
		}(vu, g)
	}
	wg.Wait()

	if sink.liveRequests.Load() != beforeReqs || sink.liveFailures.Load() != beforeFails {
		t.Fatalf("late callbacks mutated live counters: reqs=%d->%d fails=%d->%d", beforeReqs, sink.liveRequests.Load(), beforeFails, sink.liveFailures.Load())
	}
	sink.retentionMu.Lock()
	afterEvents := len(ret.failureEvents) + len(ret.sampledEvents)
	afterLogs := len(ret.logs)
	errSamplesNil := sink.errorSampleIDs == nil
	sink.retentionMu.Unlock()
	if afterEvents != beforeEvents || afterLogs != beforeLogs || !errSamplesNil {
		t.Fatalf("late callbacks mutated retention: events=%d->%d logs=%d->%d errSamplesNil=%v", beforeEvents, afterEvents, beforeLogs, afterLogs, errSamplesNil)
	}
	sink.timelineMu.Lock()
	bucketsNil := sink.timelineBuckets == nil
	sink.timelineMu.Unlock()
	if !bucketsNil {
		t.Fatal("late callback re-allocated timelineBuckets")
	}
	for i := range sink.shards {
		sh := &sink.shards[i]
		sh.mu.Lock()
		clean := sh.requests == nil && sh.transactions == nil && sh.errorGroups == nil && sh.pendingResults == nil && sh.firstError == nil
		sh.mu.Unlock()
		if !clean {
			t.Fatalf("shard %d was mutated after release", i)
		}
	}
}
