package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/testlog"
	"github.com/jasonczech/apexload/pkg/protocol"
	_ "github.com/jasonczech/apexload/pkg/protocol/http"
)

type recordedDebugEvidenceSink struct {
	mu     sync.Mutex
	events []ReplayActionEvent
}

func (s *recordedDebugEvidenceSink) RecordDebugActionEvent(event ReplayActionEvent) {
	s.mu.Lock()
	s.events = append(s.events, event)
	s.mu.Unlock()
}

func (s *recordedDebugEvidenceSink) snapshot() []ReplayActionEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReplayActionEvent, len(s.events))
	copy(out, s.events)
	return out
}

type recordedIterationSink struct {
	mu         sync.Mutex
	started    []int
	initFailed map[int]error
	iterStarts []int64
	completed  []IterationEvent
	aborted    []int64
	finished   []int
}

func newRecordedIterationSink() *recordedIterationSink {
	return &recordedIterationSink{initFailed: make(map[int]error)}
}

func (s *recordedIterationSink) OnVUserStarted(vuserID int) {
	s.mu.Lock()
	s.started = append(s.started, vuserID)
	s.mu.Unlock()
}

func (s *recordedIterationSink) OnVUserInitFailed(vuserID int, err error) {
	s.mu.Lock()
	s.initFailed[vuserID] = err
	s.mu.Unlock()
}

func (s *recordedIterationSink) OnIterationStarted(_ int, iteration int64, _ time.Time) {
	s.mu.Lock()
	s.iterStarts = append(s.iterStarts, iteration)
	s.mu.Unlock()
}

func (s *recordedIterationSink) OnIterationCompleted(ev IterationEvent) {
	s.mu.Lock()
	s.completed = append(s.completed, ev)
	s.mu.Unlock()
}

func (s *recordedIterationSink) OnIterationAborted(_ int, iteration int64, _ time.Time, _ time.Duration, _ bool) {
	s.mu.Lock()
	s.aborted = append(s.aborted, iteration)
	s.mu.Unlock()
}

func (s *recordedIterationSink) OnVUserFinished(vuserID int) {
	s.mu.Lock()
	s.finished = append(s.finished, vuserID)
	s.mu.Unlock()
}

type countingResultSink struct {
	mu      sync.Mutex
	results []*protocol.Result
	txs     []*protocol.Result
}

func (s *countingResultSink) RecordResult(r *protocol.Result) error {
	s.mu.Lock()
	s.results = append(s.results, r)
	s.mu.Unlock()
	return nil
}

func (s *countingResultSink) RecordTransaction(r *protocol.Result) error {
	s.mu.Lock()
	s.txs = append(s.txs, r)
	s.mu.Unlock()
	return nil
}

func TestDebugSeamsCaptureKeysSampledVUsersOnlyAndNeverMutateBaseConfig(t *testing.T) {
	// Also inspect raw Init configs via a custom protocol.
	protoName := fmt.Sprintf("capture-inspect-%d", time.Now().UnixNano())
	var seenMu sync.Mutex
	seenConfigs := make(map[int]map[string]any)
	var nextOrdinal atomic.Int32
	protocol.Register(protoName, func() protocol.Protocol {
		idx := int(nextOrdinal.Add(1) - 1)
		return &replayTestProtocol{
			initConfig: func(cfg map[string]any) {
				cloned := make(map[string]any, len(cfg))
				for k, v := range cfg {
					cloned[k] = v
				}
				seenMu.Lock()
				seenConfigs[idx] = cloned
				seenMu.Unlock()
			},
			execute: func(action *protocol.Action) (*protocol.Result, error) {
				return &protocol.Result{ActionName: action.Name, StartTime: time.Now(), Success: true}, nil
			},
		}
	})

	script := &dsl.Script{
		Name:     "capture-keys",
		Protocol: protoName,
		Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
		Actions:  []dsl.Action{{Name: "ping", Type: "request", Target: "/ping"}},
	}
	baseProto := buildProtoConfig(script)
	if _, ok := baseProto[protocol.ReplayNetworkCaptureConfigKey]; ok {
		t.Fatal("base proto config already has ReplayNetworkCaptureConfigKey")
	}

	sink := &recordedDebugEvidenceSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:          "g",
			Script:        script,
			VUsers:        5,
			VUserIDOffset: 100, // Even with a non-zero offset, ordinal < K governs sampling.
			DebugEvidence: &DebugEvidenceOptions{
				SampledVUsers: 2,
				HAROptions:    DefaultDebugReplayHAROptions(),
				Sink:          sink,
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	seenMu.Lock()
	defer seenMu.Unlock()
	if len(seenConfigs) != 5 {
		t.Fatalf("initialized %d protocols, want 5", len(seenConfigs))
	}
	sampledCount := 0
	for _, cfg := range seenConfigs {
		if _, hasCorr := cfg[protocol.CorrelationEvidenceCaptureConfigKey]; hasCorr {
			t.Fatalf("CorrelationEvidenceCaptureConfigKey must never be set")
		}
		if netCap, _ := cfg[protocol.ReplayNetworkCaptureConfigKey].(bool); netCap {
			sampledCount++
			if traceCap, _ := cfg[protocol.ReplayNetworkTraceConfigKey].(bool); !traceCap {
				t.Fatalf("sampled VUser missing ReplayNetworkTraceConfigKey")
			}
			if protocol.ReplayHARCaptureFromConfig(cfg) == nil {
				t.Fatalf("sampled VUser missing ReplayHARCaptureConfigKey")
			}
		} else {
			if _, hasTrace := cfg[protocol.ReplayNetworkTraceConfigKey]; hasTrace {
				t.Fatalf("unsampled VUser received ReplayNetworkTraceConfigKey")
			}
			if protocol.ReplayHARCaptureFromConfig(cfg) != nil {
				t.Fatalf("unsampled VUser received ReplayHARCaptureConfigKey")
			}
		}
	}
	if sampledCount != 2 {
		t.Fatalf("sampled config count = %d, want 2", sampledCount)
	}

	// Verify real HTTP protocol produces NetworkEntries ONLY for sampled VUsers.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	httpScript := &dsl.Script{
		Name:     "http-capture",
		Protocol: "http",
		Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
		Actions:  []dsl.Action{{Name: "get", Type: "GET", Target: srv.URL}},
	}
	resSink := &countingResultSink{}
	httpEvSink := &recordedDebugEvidenceSink{}
	httpMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:       "http",
			Script:     httpScript,
			VUsers:     4,
			ResultSink: resSink,
			DebugEvidence: &DebugEvidenceOptions{
				SampledVUsers: 2,
				Sink:          httpEvSink,
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup http: %v", err)
	}
	if _, err := httpMGE.Run(context.Background()); err != nil {
		t.Fatalf("Run http: %v", err)
	}
	events := httpEvSink.snapshot()
	if len(events) != 2 {
		t.Fatalf("sampled events = %d, want 2", len(events))
	}
	sampledUsers := make(map[int]bool)
	for _, ev := range events {
		if ev.VUserID == nil {
			t.Fatalf("expected non-nil VUserID on multi-vuser event")
		}
		sampledUsers[*ev.VUserID] = true
		if len(ev.Network) == 0 {
			t.Fatalf("expected NetworkEntries on sampled VUser %d", *ev.VUserID)
		}
	}
	for _, res := range resSink.results {
		if !sampledUsers[res.VUserID] && len(res.NetworkEntries) > 0 {
			t.Fatalf("unsampled VUser %d retained NetworkEntries: %#v", res.VUserID, res.NetworkEntries)
		}
	}

	// SampledVUsers == 0: no VUser receives NetworkEntries even when DebugEvidence is non-nil.
	zeroEvSink := &recordedDebugEvidenceSink{}
	zeroResSink := &countingResultSink{}
	zeroMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:       "zero-sampled",
			Script:     httpScript,
			VUsers:     2,
			ResultSink: zeroResSink,
			DebugEvidence: &DebugEvidenceOptions{
				SampledVUsers: 0,
				Sink:          zeroEvSink,
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup zero-sampled: %v", err)
	}
	if _, err := zeroMGE.Run(context.Background()); err != nil {
		t.Fatalf("Run zero-sampled: %v", err)
	}
	if got := len(zeroEvSink.snapshot()); got != 0 {
		t.Fatalf("SampledVUsers=0 passing run emitted %d events, want 0", got)
	}
	for _, res := range zeroResSink.results {
		if len(res.NetworkEntries) > 0 {
			t.Fatalf("SampledVUsers=0 retained NetworkEntries on VUser %d", res.VUserID)
		}
	}

	// SampledVUsers > VUsers: all VUsers sampled and receive NetworkEntries.
	overEvSink := &recordedDebugEvidenceSink{}
	overMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:          "over-sampled",
			Script:        httpScript,
			VUsers:        2,
			VUserIDOffset: 10,
			DebugEvidence: &DebugEvidenceOptions{
				SampledVUsers: 5,
				Sink:          overEvSink,
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup over-sampled: %v", err)
	}
	if _, err := overMGE.Run(context.Background()); err != nil {
		t.Fatalf("Run over-sampled: %v", err)
	}
	if overEvents := overEvSink.snapshot(); len(overEvents) != 2 {
		t.Fatalf("SampledVUsers>VUsers emitted %d events, want 2", len(overEvents))
	} else {
		for _, ev := range overEvents {
			if ev.VUserID == nil || (*ev.VUserID != 10 && *ev.VUserID != 11) {
				t.Fatalf("unexpected VUserID with offset 10: %v", ev.VUserID)
			}
			if len(ev.Network) == 0 {
				t.Fatalf("SampledVUsers>VUsers missing NetworkEntries for VUser %d", *ev.VUserID)
			}
		}
	}
}

func TestDebugSeamsEventHookSampledAndFailuresOnlyOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "fail=1") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	// Exercise init, action (including http_sequence sequential & concurrent + control_parallel), and teardown.
	script := &dsl.Script{
		Name:     "hook-coverage",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			RunLogic:      dsl.RunLogicConfig{Iterations: 2},
			ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: dsl.ContinueOnErrorValue(true)},
		},
		Parameters: []dsl.Parameter{{
			Name:      "fail_flag",
			Type:      "list",
			Values:    []string{"0", "0", "1", "0"},
			Selection: "unique",
			BlockSize: 1,
			Update:    "once",
		}},
		Init: []dsl.Action{{Name: "init_ping", Type: "GET", Target: srv.URL + "/init"}},
		Actions: []dsl.Action{
			{Name: "main_req", Type: "GET", Target: srv.URL + "/item?fail={{param.fail_flag}}"},
			{
				Name: "seq_group",
				Type: "http_sequence",
				Params: map[string]any{
					"requests": []any{
						map[string]any{"name": "seq_a", "method": "GET", "target": srv.URL + "/seq-a"},
						map[string]any{"name": "seq_b", "method": "GET", "target": srv.URL + "/seq-b"},
					},
				},
			},
			{
				Name: "conc_group",
				Type: "http_sequence",
				Params: map[string]any{
					"execution_mode": "concurrent",
					"concurrency":    2,
					"requests": []any{
						map[string]any{"name": "conc_a", "method": "GET", "target": srv.URL + "/conc-a"},
						map[string]any{"name": "conc_b", "method": "GET", "target": srv.URL + "/conc-b"},
					},
				},
			},
			{
				Name: "par_group",
				Type: "control_parallel",
				Control: &dsl.ControlFlow{
					Concurrency: 2,
					Branches: []dsl.ParallelBranch{
						{Name: "b1", Steps: []dsl.Action{{Name: "branch_req_1", Type: "GET", Target: srv.URL + "/b1"}}},
						{Name: "b2", Steps: []dsl.Action{{Name: "branch_req_2", Type: "GET", Target: srv.URL + "/b2"}}},
					},
				},
			},
		},
		Teardown: []dsl.Action{{Name: "teardown_ping", Type: "GET", Target: srv.URL + "/teardown"}},
	}

	evSink := &recordedDebugEvidenceSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:   "hooks",
			Script: script,
			VUsers: 4, // 0 is sampled; 1,2,3 are unsampled (VUser 2 fails main_req twice)
			DebugEvidence: &DebugEvidenceOptions{
				SampledVUsers: 1,
				Sink:          evSink,
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	events := evSink.snapshot()
	// VUser 0 (sampled):
	//   init: init_ping (1, run_iteration=0)
	//   2 iterations * (main_req + seq_a + seq_b + conc_a + conc_b + branch_req_1 + branch_req_2 + par_group) = 2 * 8 = 16 events
	//   teardown: teardown_ping (1, run_iteration=0)
	// Unsampled VUser 2: fails main_req in both iterations = 2 failure events!
	// Passing unsampled VUsers (1, 3, and passing actions of 2) emit 0 events.
	sampledCount := 0
	unsampledFailCount := 0
	for _, ev := range events {
		if ev.VUserID == nil {
			t.Fatalf("missing VUserID on event %q", ev.ActionName)
		}
		if ev.CorrelationEvidence != nil || ev.Snapshot != nil || ev.Diagnosis != nil || len(ev.RepairSuggestions) > 0 {
			t.Fatalf("event %q leaked restricted fields", ev.ActionName)
		}
		switch *ev.VUserID {
		case 0:
			sampledCount++
			if (ev.Phase == "init" || ev.Phase == "teardown") && ev.RunIteration != 0 {
				t.Fatalf("lifecycle event %q had RunIteration=%d, want 0", ev.ActionName, ev.RunIteration)
			}
			if ev.Phase == "action" && (ev.RunIteration < 1 || ev.RunIteration > 2) {
				t.Fatalf("action event %q had RunIteration=%d, want 1..2", ev.ActionName, ev.RunIteration)
			}
		case 2:
			if ev.Success {
				t.Fatalf("passing unsampled event leaked for VUser 2: %q", ev.ActionName)
			}
			unsampledFailCount++
		default:
			t.Fatalf("unexpected event from passing unsampled VUser %d: %#v", *ev.VUserID, ev)
		}
	}
	if sampledCount != 18 {
		t.Fatalf("sampled event count = %d, want 18", sampledCount)
	}
	if unsampledFailCount != 2 {
		t.Fatalf("unsampled failure count = %d, want 2", unsampledFailCount)
	}
	// Verify ActionIndex, ParentActionName, RequestIndex, and StepPath identity.
	sawBranch := 0
	sawSeq := 0
	sawConc := 0
	for _, ev := range events {
		if ev.VUserID == nil || *ev.VUserID != 0 {
			continue
		}
		switch ev.ActionName {
		case "seq_a", "seq_b":
			sawSeq++
			if ev.ActionIndex != 1 || ev.ParentActionName != "seq_group" || ev.RequestIndex == nil || ev.RequestCount != 2 {
				t.Fatalf("seq child %q identity mismatch: %#v", ev.ActionName, ev)
			}
		case "conc_a", "conc_b":
			sawConc++
			if ev.ActionIndex != 2 || ev.ParentActionName != "conc_group" || ev.RequestIndex == nil || ev.RequestCount != 2 {
				t.Fatalf("conc child %q identity mismatch: %#v", ev.ActionName, ev)
			}
		case "branch_req_1", "branch_req_2", "par_group":
			sawBranch++
			if ev.ActionIndex != 3 {
				t.Fatalf("parallel action %q got ActionIndex=%d, want 3", ev.ActionName, ev.ActionIndex)
			}
		}
	}
	if sawSeq != 4 || sawConc != 4 || sawBranch != 6 {
		t.Fatalf("sawSeq=%d sawConc=%d sawBranch=%d, want 4/4/6", sawSeq, sawConc, sawBranch)
	}

	// Verify (nil, err) protocol errors still emit failed ReplayActionEvents in main, init, and sequential http_sequence.
	errProtoName := fmt.Sprintf("err-proto-%d", time.Now().UnixNano())
	protocol.Register(errProtoName, func() protocol.Protocol {
		return &replayTestProtocol{
			execute: func(action *protocol.Action) (*protocol.Result, error) {
				return nil, fmt.Errorf("transport boom on %s", action.Name)
			},
		}
	})
	errEvSink := &recordedDebugEvidenceSink{}
	errInitMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name: "err-nil-init",
			Script: &dsl.Script{
				Name:     "err-init-return",
				Protocol: errProtoName,
				Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
				Init:     []dsl.Action{{Name: "init_fail", Type: "request", Target: "/boom-init"}},
				Actions:  []dsl.Action{{Name: "raw_fail", Type: "request", Target: "/boom"}},
			},
			VUsers:        2,
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: errEvSink},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup err-nil-init: %v", err)
	}
	_, _ = errInitMGE.Run(context.Background())

	errMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name: "err-nil-result",
			Script: &dsl.Script{
				Name:     "err-return",
				Protocol: errProtoName,
				Config: dsl.ScriptConfig{
					RunLogic:      dsl.RunLogicConfig{Iterations: 1},
					ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: dsl.ContinueOnErrorValue(true)},
				},
				Actions: []dsl.Action{
					{Name: "raw_fail", Type: "request", Target: "/boom"},
				},
			},
			VUsers:        2,
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: errEvSink},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup err-nil-result: %v", err)
	}
	_, _ = errMGE.Run(context.Background())
	if got := len(errEvSink.snapshot()); got != 4 {
		t.Fatalf("unsampled (nil, err) failures emitted %d events, want 4 (init+action x 2 VUsers)", got)
	}
	var initNilErrs, mainNilErrs int
	for _, ev := range errEvSink.snapshot() {
		if ev.Success || !strings.Contains(ev.ErrorMessage, "transport boom") {
			t.Fatalf("unexpected (nil, err) event: %#v", ev)
		}
		if ev.Phase == "init" {
			initNilErrs++
		} else if ev.Phase == "action" {
			mainNilErrs++
		}
	}
	if initNilErrs != 2 || mainNilErrs != 2 {
		t.Fatalf("expected 2 init and 2 action (nil, err) events, got init=%d action=%d", initNilErrs, mainNilErrs)
	}
	seqErrSink := &recordedDebugEvidenceSink{}
	seqErrMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name: "seq-nil-err",
			Script: &dsl.Script{
				Name:     "seq-nil-err",
				Protocol: "http",
				Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
				Actions: []dsl.Action{{
					Name: "SeqInvalidTarget",
					Type: "http_sequence",
					Params: map[string]any{
						"execution_mode": "sequential",
						"requests": []any{
							map[string]any{"name": "bad_child", "type": "GET", "target": "://bad-url"},
						},
					},
				}},
			},
			VUsers:        1,
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: seqErrSink},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup seq-nil-err: %v", err)
	}
	_, _ = seqErrMGE.Run(context.Background())
	if seqEvents := seqErrSink.snapshot(); len(seqEvents) != 1 || seqEvents[0].Success {
		t.Fatalf("sequential http_sequence failure events = %#v, want 1 failed event", seqEvents)
	}

	// Verify cutOffByStop results do NOT trigger debugSink.
	stopEvSink := &recordedDebugEvidenceSink{}
	hardCtx, cancelHard := context.WithCancel(context.Background())
	cancelHard()
	vu := &VUser{
		ID:          0,
		debugSink:   stopEvSink,
		HardStopCtx: hardCtx,
		Script:      &dsl.Script{Name: "cut", Protocol: "http"},
	}
	_ = vu.recordResult(&protocol.Result{ActionName: "cancelled", Success: false, ErrorMessage: "context canceled"}, dsl.ErrorHandlingConfig{}, dsl.LogConfig{})
	if got := len(stopEvSink.snapshot()); got != 0 {
		t.Fatalf("cutOffByStop result fired debugSink %d times, want 0", got)
	}
}

func TestDebugSeamsEventScrubParityWithRedactedReplay(t *testing.T) {
	const secret = "vault-super-secret-8899"
	const sensitiveHeaderVal = "bearer-authored-xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"echo_secret":"%s","echo_auth":"%s"}`, secret, sensitiveHeaderVal)
	}))
	defer srv.Close()

	for _, redactRunEvidence := range []bool{false, true} {
		name := fmt.Sprintf("redact_run_evidence=%v", redactRunEvidence)
		t.Run(name, func(t *testing.T) {
			redactFlag := redactRunEvidence
			script := &dsl.Script{
				Name:     "parity",
				Protocol: "http",
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{Iterations: 1},
					Log:      dsl.LogConfig{Level: "standard", RedactRunEvidence: &redactFlag},
				},
				Actions: []dsl.Action{{
					Name:   "CallAPI",
					Type:   "POST",
					Target: srv.URL + "/submit?secret={{secret.api_key}}&authorization={{param.auth}}",
					Headers: map[string]string{
						"Authorization": sensitiveHeaderVal,
						"X-Secret":      "{{secret.api_key}}",
						"X-Plain":       "plain-value",
					},
					Body: `{"password":"literal-pw","secret":"{{secret.api_key}}","ok":"hello"}`,
					Extractors: []dsl.Extractor{{
						Name: "extracted_secret", Source: "body", Type: "regex", Expression: `"echo_secret":"([^"]+)"`,
					}},
				}},
				Parameters: []dsl.Parameter{{
					Name: "auth", Type: "list", Values: []string{sensitiveHeaderVal},
				}},
			}
			resolver := SecretResolverFunc(func(k string) (string, bool) {
				return secret, k == "api_key"
			})

			report, err := ReplayScript(context.Background(), script, ReplayOptions{
				UnredactedDebug: false,
				SecretResolver:  resolver,
			})
			if err != nil {
				t.Fatalf("ReplayScript: %v", err)
			}
			if len(report.Events) != 1 {
				t.Fatalf("replay events = %d, want 1", len(report.Events))
			}
			// Single-user ReplayScript must omit vuser_id and run_iteration in JSON.
			replayJSON, err := json.Marshal(report.Events[0])
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(replayJSON), `"vuser_id"`) || strings.Contains(string(replayJSON), `"run_iteration"`) {
				t.Fatalf("single-user replay JSON unexpectedly included multi-VUser fields: %s", replayJSON)
			}

			evSink := &recordedDebugEvidenceSink{}
			mge, err := NewMultiGroup(MultiGroupConfig{
				TerminationMode: dsl.TerminationIterations,
				Groups: []GroupConfig{{
					Name:           "parity",
					Script:         script,
					VUsers:         1,
					SecretResolver: resolver,
					DebugEvidence:  &DebugEvidenceOptions{SampledVUsers: 1, Sink: evSink},
				}},
			})
			if err != nil {
				t.Fatalf("NewMultiGroup: %v", err)
			}
			if _, err := mge.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			events := evSink.snapshot()
			if len(events) != 1 {
				t.Fatalf("debug events = %d, want 1", len(events))
			}
			got, want := events[0], report.Events[0]
			if got.VUserID == nil || *got.VUserID != 0 || got.RunIteration != 1 {
				t.Fatalf("unexpected identity on multi-VUser event: vuser=%v iter=%d", got.VUserID, got.RunIteration)
			}
			gotJSON, _ := json.Marshal(got)
			if strings.Contains(string(gotJSON), secret) {
				t.Fatalf("secret-store value leaked in event JSON: %s", gotJSON)
			}
			if got.Target != want.Target {
				t.Errorf("Target mismatch:\n got: %q\nwant: %q", got.Target, want.Target)
			}
			if got.Body != want.Body {
				t.Errorf("Body mismatch:\n got: %q\nwant: %q", got.Body, want.Body)
			}
			if fmt.Sprint(got.Headers) != fmt.Sprint(want.Headers) {
				t.Errorf("Headers mismatch:\n got: %v\nwant: %v", got.Headers, want.Headers)
			}
			if fmt.Sprint(got.Extractions) != fmt.Sprint(want.Extractions) {
				t.Errorf("Extractions mismatch:\n got: %v\nwant: %v", got.Extractions, want.Extractions)
			}
		})
	}

	// Publication unavailable emits omitted evidence.
	sink := &recordedDebugEvidenceSink{}
	vu := &VUser{
		ID:                               0,
		debugSink:                        sink,
		debugSampled:                     true,
		concurrentPublicationUnavailable: true,
		Script:                           &dsl.Script{Name: "unavail", Protocol: "http"},
	}
	ev, ok := buildDebugReplayActionEvent(vu, &protocol.Result{ActionName: "secret_act", Success: true}, &debugActionMeta{
		Resolved: &protocol.Action{Method: "POST", Target: "https://example.test/secret", Headers: map[string]string{"Authorization": "raw"}, Body: []byte("raw")},
	})
	if !ok {
		t.Fatal("expected buildDebugReplayActionEvent to emit omitted event")
	}
	if ev.ActionName != "Action evidence unavailable" || ev.Target != "" || len(ev.Headers) != 0 || ev.Body != "" || ev.ResponseBodyState != "not_retained" {
		t.Fatalf("publication-unavailable event not omitted cleanly: %#v", ev)
	}
}

func TestDebugSeamsIterationHookMatchesCompletedIterationsAndAbortLifecycle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "fail-tx") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	modes := []struct {
		name             string
		autoTransactions string
		actions          []dsl.Action
	}{
		{
			name:             "per_iteration",
			autoTransactions: "per_iteration",
			actions:          []dsl.Action{{Name: "step", Type: "GET", Target: srv.URL + "/ok"}},
		},
		{
			name:             "per_action",
			autoTransactions: "per_action",
			actions:          []dsl.Action{{Name: "step", Type: "GET", Target: srv.URL + "/ok"}},
		},
		{
			name:             "explicit_transaction",
			autoTransactions: "none",
			actions: []dsl.Action{
				{Name: "checkout", Type: "source_transaction", Params: map[string]any{"function": "lr_start_transaction", "args": []any{"checkout"}}},
				{Name: "step", Type: "GET", Target: srv.URL + "/ok"},
				{Name: "checkout", Type: "source_transaction", Params: map[string]any{"function": "lr_end_transaction", "args": []any{"checkout", "LR_AUTO"}}},
			},
		},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			iterSink := newRecordedIterationSink()
			script := &dsl.Script{
				Name:     tc.name,
				Protocol: "http",
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{
						Iterations:       3,
						AutoTransactions: tc.autoTransactions,
					},
				},
				Actions: tc.actions,
			}
			mge, err := NewMultiGroup(MultiGroupConfig{
				TerminationMode: dsl.TerminationIterations,
				Groups: []GroupConfig{{
					Name:          tc.name,
					Script:        script,
					VUsers:        3,
					IterationSink: iterSink,
				}},
			})
			if err != nil {
				t.Fatalf("NewMultiGroup: %v", err)
			}
			if _, err := mge.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			iterSink.mu.Lock()
			defer iterSink.mu.Unlock()
			if int64(len(iterSink.completed)) != mge.CompletedIterations() || mge.CompletedIterations() != 9 {
				t.Fatalf("completed hook=%d CompletedIterations()=%d want 9", len(iterSink.completed), mge.CompletedIterations())
			}
			if len(iterSink.started) != 3 || len(iterSink.finished) != 3 {
				t.Fatalf("started=%d finished=%d want 3/3", len(iterSink.started), len(iterSink.finished))
			}
			if len(iterSink.iterStarts) != 9 || len(iterSink.aborted) != 0 {
				t.Fatalf("iterStarts=%d aborted=%d want 9/0", len(iterSink.iterStarts), len(iterSink.aborted))
			}
			for _, ev := range iterSink.completed {
				if ev.Iteration < 1 || ev.Iteration > 3 || ev.StartedAt.IsZero() || !ev.Passed || ev.Interrupted {
					t.Fatalf("unexpected IterationEvent fields: %#v", ev)
				}
			}
		})
	}

	// Verify prepareRuntimeState error redacts secret values before OnVUserInitFailed.
	prepFailSink := newRecordedIterationSink()
	const initSecret = "super-secret-init-err-token"
	prepRedaction, err := WithSecretValueRedactionChecked(nil, []string{initSecret})
	if err != nil {
		t.Fatal(err)
	}
	prepFailMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:            "prep-fail",
			Script:          &dsl.Script{Name: "p", Protocol: "http", Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}}, Actions: []dsl.Action{{Name: "a", Type: "GET", Target: srv.URL + "/ok"}}},
			VUsers:          1,
			RedactionConfig: prepRedaction,
			IterationSink:   prepFailSink,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = prepFailMGE
	testVU := &VUser{
		ID:              0,
		RedactionConfig: prepRedaction,
		iterationSink:   prepFailSink,
	}
	testVU.notifyVUserInitFailed(errors.New("connect failed with " + initSecret))
	prepFailSink.mu.Lock()
	if strings.Contains(prepFailSink.initFailed[0].Error(), initSecret) {
		prepFailSink.mu.Unlock()
		t.Fatalf("notifyVUserInitFailed leaked secret: %v", prepFailSink.initFailed[0])
	}
	prepFailSink.mu.Unlock()

	// Verify script Init action failure notifies OnVUserInitFailed.
	scriptInitFailSink := newRecordedIterationSink()
	mgeScriptInitFail, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name: "script-init-fail",
			Script: &dsl.Script{
				Name:     "sif",
				Protocol: "http",
				Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}, ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: dsl.ContinueOnErrorValue(false)}},
				Init:     []dsl.Action{{Name: "init_bad", Type: "GET", Target: srv.URL + "/fail-tx"}},
				Actions:  []dsl.Action{{Name: "ok", Type: "GET", Target: srv.URL + "/ok"}},
			},
			VUsers:        1,
			IterationSink: scriptInitFailSink,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mgeScriptInitFail.Run(context.Background())
	scriptInitFailSink.mu.Lock()
	if len(scriptInitFailSink.initFailed) != 1 {
		scriptInitFailSink.mu.Unlock()
		t.Fatalf("expected 1 script init failure notification, got %d", len(scriptInitFailSink.initFailed))
	}
	scriptInitFailSink.mu.Unlock()

	// Verify ExecutionGoals exhaustion marks OnIterationAborted as interrupted=true.
	goalAbortCh := make(chan bool, 4)
	goalScript := &dsl.Script{
		Name:     "goal-abort",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			RunLogic: dsl.RunLogicConfig{
				Iterations:       1,
				AutoTransactions: "per_action",
			},
		},
		Actions: []dsl.Action{
			{Name: "tx1", Type: "GET", Target: srv.URL + "/ok"},
			{Name: "tx2", Type: "GET", Target: srv.URL + "/ok"},
		},
	}
	goalRun := &vuserRun{
		vu: &VUser{
			ID:             0,
			Script:         goalScript,
			Metrics:        NewMetricsCollector(8),
			ExecutionGoals: NewExecutionGoalLimiter(dsl.RunLogicConfig{MaxTransactions: 1}, func() {}),
			iterationSink: &funcIterationSink{
				onAborted: func(interrupted bool) { goalAbortCh <- interrupted },
			},
		},
		cfg:                   &goalScript.Config,
		ctx:                   context.Background(),
		iterCtx:               context.Background(),
		entitledBoundaryCtx:   context.Background(),
		iterationBoundaryCtx:  context.Background(),
		actionTxMode:          true,
		iterationGoalEntitled: true,
		iterationStarted:      true,
	}
	goalRun.vu.ExecutionGoals.TryReserveTransaction() // exhaust the 1 transaction goal
	goalRun.notifyIterationAborted(!goalRun.iterationGenuineAbort || goalRun.vu.interruptedFailure() || goalRun.stopped() || goalRun.vu.ExecutionGoals.spent())
	if got := <-goalAbortCh; !got {
		t.Fatal("expected ExecutionGoals abort to set interrupted=true")
	}

	// Verify init failure & iteration abort notifications.
	initFailProto := fmt.Sprintf("init-fail-%d", time.Now().UnixNano())
	protocol.Register(initFailProto, func() protocol.Protocol {
		return &replayTestProtocol{initErr: errors.New("boom-init")}
	})
	initFailSink := newRecordedIterationSink()
	var groupLogBuf bytes.Buffer
	testlog.SetDefault(t, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgeFail, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:          "init-fail",
			Script:        &dsl.Script{Name: "f", Protocol: initFailProto, Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}}, Actions: []dsl.Action{{Name: "a", Type: "request"}}},
			VUsers:        1,
			IterationSink: initFailSink,
			LogHandler:    slog.NewTextHandler(&groupLogBuf, &slog.HandlerOptions{Level: slog.LevelDebug}),
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup init-fail: %v", err)
	}
	_, _ = mgeFail.Run(context.Background())
	initFailSink.mu.Lock()
	if len(initFailSink.initFailed) != 1 {
		initFailSink.mu.Unlock()
		t.Fatalf("expected 1 init failure notification, got %d", len(initFailSink.initFailed))
	}
	initFailSink.mu.Unlock()
	if !strings.Contains(groupLogBuf.String(), "failed to init protocol") {
		t.Fatalf("expected group init failure routed to group LogHandler, got %q", groupLogBuf.String())
	}

	// Iteration abort (continue_on_error = false).
	abortSink := newRecordedIterationSink()
	abortScript := &dsl.Script{
		Name:     "abort",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			RunLogic:      dsl.RunLogicConfig{Iterations: 2},
			ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: dsl.ContinueOnErrorValue(false)},
		},
		Actions: []dsl.Action{{Name: "bad", Type: "GET", Target: srv.URL + "/fail-tx"}},
	}
	mgeAbort, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:          "abort",
			Script:        abortScript,
			VUsers:        2,
			IterationSink: abortSink,
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup abort: %v", err)
	}
	_, _ = mgeAbort.Run(context.Background())
	abortSink.mu.Lock()
	defer abortSink.mu.Unlock()
	if int64(len(abortSink.completed)) != mgeAbort.CompletedIterations() || len(abortSink.aborted) != 2 {
		t.Fatalf("completed=%d engine=%d aborted=%d want 0/0/2", len(abortSink.completed), mgeAbort.CompletedIterations(), len(abortSink.aborted))
	}
}

func TestDebugSeamsGroupLogHandlerIsolationAndModes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "fail") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("err-body"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok-body"))
	}))
	defer srv.Close()

	runCase := func(level string, onErr bool, ext []string, path string) (groupText, defaultText string) {
		var defaultBuf, groupBuf bytes.Buffer
		testlog.SetDefault(t, slog.New(slog.NewTextHandler(&defaultBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
		script := &dsl.Script{
			Name:     "logs",
			Protocol: "http",
			Config: dsl.ScriptConfig{
				RunLogic:      dsl.RunLogicConfig{Iterations: 1},
				ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: dsl.ContinueOnErrorValue(true)},
				Log: dsl.LogConfig{
					Level:           level,
					OnErrorOnly:     onErr,
					ExtendedOptions: ext,
				},
			},
			Actions: []dsl.Action{{Name: "hit", Type: "GET", Target: srv.URL + path}},
		}
		mge, err := NewMultiGroup(MultiGroupConfig{
			TerminationMode: dsl.TerminationIterations,
			Groups: []GroupConfig{{
				Name:       "loggrp",
				Script:     script,
				VUsers:     1,
				LogHandler: slog.NewTextHandler(&groupBuf, &slog.HandlerOptions{Level: slog.LevelDebug}),
			}},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		if _, err := mge.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return groupBuf.String(), defaultBuf.String()
	}

	// Disabled emits nothing anywhere.
	g, d := runCase("disabled", false, nil, "/ok")
	if g != "" || d != "" {
		t.Fatalf("disabled logs leaked: group=%q default=%q", g, d)
	}

	// Extended emits attributes to group LogHandler only, zero to slog.Default.
	g, d = runCase("extended", false, []string{"parameter_substitution", "data_returned", "advanced_trace"}, "/ok")
	if d != "" {
		t.Fatalf("extended logs leaked to slog.Default: %q", d)
	}
	for _, wantAttr := range []string{"vuser=0", "group=loggrp", "action=hit", "status=200", "duration_ms=", "response_body=ok-body"} {
		if !strings.Contains(g, wantAttr) {
			t.Fatalf("extended log missing %q: %s", wantAttr, g)
		}
	}

	// on_error_only suppresses passing logs and flushes buffered log on failure to group handler only.
	gPass, dPass := runCase("standard", true, nil, "/ok")
	if gPass != "" || dPass != "" {
		t.Fatalf("on_error_only emitted logs on passing run: group=%q default=%q", gPass, dPass)
	}
	gFail, dFail := runCase("standard", true, nil, "/fail")
	if dFail != "" {
		t.Fatalf("on_error_only leaked to slog.Default: %q", dFail)
	}
	if !strings.Contains(gFail, "action failed") || !strings.Contains(gFail, "vuser=0") {
		t.Fatalf("on_error_only missing error log: %q", gFail)
	}
}

type funcIterationSink struct {
	onAborted func(interrupted bool)
}

func (f *funcIterationSink) OnVUserStarted(int)                       {}
func (f *funcIterationSink) OnVUserInitFailed(int, error)             {}
func (f *funcIterationSink) OnIterationStarted(int, int64, time.Time) {}
func (f *funcIterationSink) OnIterationCompleted(IterationEvent)      {}
func (f *funcIterationSink) OnIterationAborted(_ int, _ int64, _ time.Time, _ time.Duration, interrupted bool) {
	if f.onAborted != nil {
		f.onAborted(interrupted)
	}
}
func (f *funcIterationSink) OnVUserFinished(int) {}

func TestDebugSeamsParkedGroupVUserStackShrinksWithAllSeamsEnabled(t *testing.T) {
	pinParkedProcs(t)
	for _, phase := range []string{"action", "pacing", "init"} {
		t.Run(phase, func(t *testing.T) {
			const vusers = parkedVUsers
			for len(parkedStackExecuted) > 0 {
				<-parkedStackExecuted
			}
			parkedStackEnded.Store(0)
			iterSink := newRecordedIterationSink()
			evSink := &recordedDebugEvidenceSink{}
			mge, err := NewMultiGroup(MultiGroupConfig{
				Groups: []GroupConfig{{
					Name:   "parked-seams",
					Script: parkedStackScript(phase),
					VUsers: vusers,
					DebugEvidence: &DebugEvidenceOptions{
						SampledVUsers: 3,
						Sink:          evSink,
					},
					IterationSink: iterSink,
					LogHandler:    slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo}),
				}},
				Duration:     time.Minute,
				PostBaseline: time.Millisecond,
			})
			if err != nil {
				t.Fatalf("NewMultiGroup: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			defer func() {
				cancel()
				<-done
			}()
			assertParkedStacksShrink(t, vusers, parkedStackExecuted, &parkedStackEnded, func() {
				go func() {
					defer close(done)
					_, _ = mge.Run(ctx)
				}()
			})
		})
	}
}

type captureInspectProtocol struct {
	mu      sync.Mutex
	configs []map[string]any
}

func (p *captureInspectProtocol) Name() string { return "capture-inspect" }
func (p *captureInspectProtocol) Init(_ context.Context, cfg map[string]any) error {
	p.mu.Lock()
	cloned := make(map[string]any, len(cfg))
	for k, v := range cfg {
		cloned[k] = v
	}
	p.configs = append(p.configs, cloned)
	p.mu.Unlock()
	return nil
}
func (p *captureInspectProtocol) Execute(context.Context, *protocol.Action) (*protocol.Result, error) {
	return &protocol.Result{Success: true}, nil
}
func (p *captureInspectProtocol) Teardown(context.Context) error    { return nil }
func (p *captureInspectProtocol) HealthCheck(context.Context) error { return nil }

func TestDebugSeamsBindSourceSamplerBoundaryErrorDeliversInitFailed(t *testing.T) {
	iterSink := newRecordedIterationSink()
	vu := &VUser{
		ID:             0,
		Script:         &dsl.Script{Name: "jmeter-err", Protocol: "http", Config: dsl.ScriptConfig{JMeter: &dsl.JMeterCompatibility{SourceGroupID: "missing"}}},
		Metrics:        NewMetricsCollector(8),
		sourceSamplers: &sourceSamplerRuntime{groups: map[string]context.Context{}},
		iterationSink:  iterSink,
	}
	vu.Run(context.Background())

	iterSink.mu.Lock()
	defer iterSink.mu.Unlock()
	if err := iterSink.initFailed[0]; err == nil {
		t.Fatal("expected OnVUserInitFailed when bindSourceSamplerBoundary fails")
	}
}

func TestDebugSeamsConcurrentHTTPSequenceFailuresAndStopCutoff(t *testing.T) {
	t.Run("prepare failure emits aggregate failure without children", func(t *testing.T) {
		evSink := &recordedDebugEvidenceSink{}
		script := &dsl.Script{
			Name:     "concurrent-prep-fail",
			Protocol: "http",
			Config: dsl.ScriptConfig{
				RunLogic: dsl.RunLogicConfig{Iterations: 1},
				ErrorHandling: dsl.ErrorHandlingConfig{
					ContinueOnError: dsl.ContinueOnErrorValue(false),
				},
			},
			Actions: []dsl.Action{{
				Name: "EmptyConcurrent",
				Type: "http_sequence",
				Params: map[string]any{
					"execution_mode":  "concurrent",
					"max_concurrency": 2,
					"requests":        []any{},
				},
			}},
		}
		mge, err := NewMultiGroup(MultiGroupConfig{
			TerminationMode: dsl.TerminationIterations,
			Groups: []GroupConfig{{
				Name:          "prep-fail",
				Script:        script,
				VUsers:        1,
				DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: evSink},
			}},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		_, _ = mge.Run(context.Background())
		events := evSink.snapshot()
		if len(events) != 1 {
			t.Fatalf("events=%d, want 1 (%#v)", len(events), events)
		}
		if events[0].Success || events[0].ParentActionName != "" || events[0].ActionType != "http_sequence" {
			t.Fatalf("unexpected aggregate failure event: %#v", events[0])
		}
	})

	t.Run("post-join extraction limit failure emits aggregate failure on unsampled vuser", func(t *testing.T) {
		payload := strings.Repeat("x", 14*1024)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"v":"`+payload+`"}`)
		}))
		defer srv.Close()

		evSink := &recordedDebugEvidenceSink{}
		reqs := make([]any, 5)
		for i := range reqs {
			reqs[i] = map[string]any{
				"name":   fmt.Sprintf("req%d", i),
				"type":   "GET",
				"target": fmt.Sprintf("%s/%d", srv.URL, i),
				"extractors": []any{map[string]any{
					"name":       fmt.Sprintf("ext%d", i),
					"source":     "body",
					"type":       "jsonpath",
					"expression": "$.v",
				}},
			}
		}
		script := &dsl.Script{
			Name:     "concurrent-join-limit",
			Protocol: "http",
			Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
			Actions: []dsl.Action{{
				Name: "JoinLimitSeq",
				Type: "http_sequence",
				Params: map[string]any{
					"execution_mode":  "concurrent",
					"max_concurrency": 5,
					"requests":        reqs,
				},
			}},
		}
		mge, err := NewMultiGroup(MultiGroupConfig{
			TerminationMode: dsl.TerminationIterations,
			Groups: []GroupConfig{{
				Name:          "join-limit",
				Script:        script,
				VUsers:        1,
				DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: evSink},
			}},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		_, _ = mge.Run(context.Background())
		events := evSink.snapshot()
		if len(events) != 1 {
			t.Fatalf("events=%d, want 1 (%#v)", len(events), events)
		}
		if events[0].Success || events[0].ParentActionName != "" || events[0].ActionType != "http_sequence" || events[0].ActionName != "Action evidence unavailable" {
			t.Fatalf("unexpected post-join extraction retention failure event: %#v", events[0])
		}
	})

	t.Run("hard stop suppresses bogus unavailable evidence events", func(t *testing.T) {
		reached := make(chan struct{})
		var once sync.Once
		release := make(chan struct{})
		defer close(release)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() { close(reached) })
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer srv.Close()

		evSink := &recordedDebugEvidenceSink{}
		script := &dsl.Script{
			Name:     "concurrent-stop",
			Protocol: "http",
			Actions: []dsl.Action{{
				Name: "StopSeq",
				Type: "http_sequence",
				Params: map[string]any{
					"execution_mode":  "concurrent",
					"max_concurrency": 2,
					"requests": []any{
						map[string]any{"name": "hang1", "type": "GET", "target": srv.URL + "/1"},
						map[string]any{"name": "hang2", "type": "GET", "target": srv.URL + "/2"},
					},
				},
			}},
		}
		mge, err := NewMultiGroup(MultiGroupConfig{
			TerminationMode: dsl.TerminationDuration,
			Duration:        10 * time.Second,
			Groups: []GroupConfig{{
				Name:          "stop",
				Script:        script,
				VUsers:        1,
				DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: evSink},
			}},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		runDone := make(chan error, 1)
		go func() {
			_, runErr := mge.Run(context.Background())
			runDone <- runErr
		}()
		select {
		case <-reached:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for concurrent child request")
		}
		mge.Stop()
		select {
		case <-runDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Stop")
		}
		for _, ev := range evSink.snapshot() {
			t.Fatalf("unexpected debug event emitted on hard-stopped concurrent sequence: %#v", ev)
		}
	})
}

func TestDebugSeamsSampledResetProtocolForIterationPreservesCaptureKeys(t *testing.T) {
	har, err := protocol.NewReplayHARCapture(protocol.ReplayHAROptions{})
	if err != nil {
		t.Fatalf("NewReplayHARCapture: %v", err)
	}
	for _, sampled := range []bool{true, false} {
		proto := &captureInspectProtocol{}
		vu := &VUser{
			ID:              0,
			Proto:           proto,
			Script:          &dsl.Script{Name: "reset-proto", Protocol: "http"},
			Metrics:         NewMetricsCollector(8),
			debugSampled:    sampled,
			debugHARCapture: har,
		}
		if err := vu.resetProtocolForIteration(context.Background()); err != nil {
			t.Fatalf("resetProtocolForIteration(sampled=%v): %v", sampled, err)
		}
		if len(proto.configs) != 1 {
			t.Fatalf("Init calls=%d, want 1", len(proto.configs))
		}
		cfg := proto.configs[0]
		_, hasNet := cfg[protocol.ReplayNetworkCaptureConfigKey]
		_, hasTrace := cfg[protocol.ReplayNetworkTraceConfigKey]
		gotHAR := cfg[protocol.ReplayHARCaptureConfigKey]
		if sampled && (!hasNet || !hasTrace || gotHAR != har) {
			t.Fatalf("sampled resetProtocolForIteration missing capture keys: net=%v trace=%v har=%v", hasNet, hasTrace, gotHAR)
		}
		if !sampled && (hasNet || hasTrace || gotHAR != nil) {
			t.Fatalf("unsampled resetProtocolForIteration leaked capture keys: net=%v trace=%v har=%v", hasNet, hasTrace, gotHAR)
		}
	}
}

func TestDebugSeamsEndToEndGoalSpentAbortAndRuntimeInitFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// 1. ExecutionGoals MaxTransactions=1 with 2 actions per iteration interrupts iteration cleanly.
	var abortedCount atomic.Int32
	var abortedInterrupted atomic.Int32
	goalIterSink := &funcIterationSink{
		onAborted: func(interrupted bool) {
			abortedCount.Add(1)
			if interrupted {
				abortedInterrupted.Add(1)
			}
		},
	}
	goalMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationDuration,
		Duration:        5 * time.Second,
		Groups: []GroupConfig{{
			Name: "e2e-goal",
			Script: &dsl.Script{
				Name:     "e2e-goal",
				Protocol: "http",
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{
						AutoTransactions: "per_action",
						MaxTransactions:  1,
					},
				},
				Actions: []dsl.Action{
					{Name: "tx1", Type: "GET", Target: srv.URL + "/1"},
					{Name: "tx2", Type: "GET", Target: srv.URL + "/2"},
				},
			},
			VUsers:        1,
			IterationSink: goalIterSink,
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup(e2e-goal): %v", err)
	}
	if _, err := goalMGE.Run(context.Background()); err != nil {
		t.Fatalf("Run(e2e-goal): %v", err)
	}
	if abortedCount.Load() != 1 || abortedInterrupted.Load() != 1 {
		t.Fatalf("goal-spent abort count=%d interrupted=%d, want 1/1", abortedCount.Load(), abortedInterrupted.Load())
	}

	// 2. prepare()/prepareRuntimeState failure inside VUser.Run invokes OnVUserInitFailed E2E.
	initFailSink := newRecordedIterationSink()
	badProtoMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name: "e2e-prep-fail",
			Script: &dsl.Script{
				Name:     "e2e-prep-fail",
				Protocol: "http",
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{Iterations: 1},
					HTTP: dsl.HTTPConfig{
						ProxyMode: "custom",
						Proxy:     dsl.ProxyConfig{URL: "://bad-proxy-url"},
					},
				},
				Actions: []dsl.Action{{Name: "hit", Type: "GET", Target: srv.URL + "/ok"}},
			},
			VUsers:        1,
			IterationSink: initFailSink,
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup(e2e-prep-fail): %v", err)
	}
	_, _ = badProtoMGE.Run(context.Background())
	initFailSink.mu.Lock()
	badProtoErr := initFailSink.initFailed[0]
	initFailSink.mu.Unlock()
	if badProtoErr == nil {
		t.Fatal("expected OnVUserInitFailed when VUser prepare/proxy init fails E2E")
	}

	// 3. prepareRuntimeState() failure (live_table without runtime bindings) invokes OnVUserInitFailed inside VUser.Run.
	ltFailSink := newRecordedIterationSink()
	ltVU := &VUser{
		ID:      0,
		Metrics: NewMetricsCollector(8),
		Script: &dsl.Script{
			Name:     "lt-prep-fail",
			Protocol: "http",
			Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
			Actions: []dsl.Action{{
				Name:   "pop",
				Type:   "live_table",
				Params: map[string]any{"alias": "q", "operation": "pop"},
			}},
		},
		iterationSink: ltFailSink,
	}
	ltVU.Run(context.Background())
	ltFailSink.mu.Lock()
	ltFailErr := ltFailSink.initFailed[0]
	ltFailSink.mu.Unlock()
	if ltFailErr == nil {
		t.Fatal("expected OnVUserInitFailed when prepareRuntimeState (prepareLiveTables) fails")
	}
}

func TestDebugSeamsControlParallelHardStopAndBranchFailure(t *testing.T) {
	for _, sampled := range []int{0, 1} {
		t.Run(fmt.Sprintf("hard_stop_sampled_%d", sampled), func(t *testing.T) {
			reached := make(chan struct{})
			var once sync.Once
			release := make(chan struct{})
			defer close(release)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				once.Do(func() { close(reached) })
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}))
			defer srv.Close()

			evSink := &recordedDebugEvidenceSink{}
			script := &dsl.Script{
				Name:     "par-stop",
				Protocol: "http",
				Actions: []dsl.Action{{
					Name: "ParStop",
					Type: "control_parallel",
					Control: &dsl.ControlFlow{
						Concurrency: 2,
						Branches: []dsl.ParallelBranch{
							{Name: "b1", Steps: []dsl.Action{{Name: "slow1", Type: "GET", Target: srv.URL + "/1"}}},
							{Name: "b2", Steps: []dsl.Action{{Name: "slow2", Type: "GET", Target: srv.URL + "/2"}}},
						},
					},
				}},
			}
			mge, err := NewMultiGroup(MultiGroupConfig{
				TerminationMode: dsl.TerminationDuration,
				Duration:        10 * time.Second,
				Groups: []GroupConfig{{
					Name:          "par-stop",
					Script:        script,
					VUsers:        1,
					DebugEvidence: &DebugEvidenceOptions{SampledVUsers: sampled, Sink: evSink},
				}},
			})
			if err != nil {
				t.Fatalf("NewMultiGroup: %v", err)
			}
			runDone := make(chan error, 1)
			go func() {
				_, runErr := mge.Run(context.Background())
				runDone <- runErr
			}()
			select {
			case <-reached:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for parallel branch request")
			}
			mge.Stop()
			select {
			case <-runDone:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for Stop")
			}
			for _, ev := range evSink.snapshot() {
				t.Fatalf("unexpected debug event on hard-stopped control_parallel (sampled=%d): %#v", sampled, ev)
			}
		})
	}

	t.Run("non-stop branch failure still emits", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "fail") {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		evSink := &recordedDebugEvidenceSink{}
		script := &dsl.Script{
			Name:     "par-fail",
			Protocol: "http",
			Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
			Actions: []dsl.Action{{
				Name: "ParFail",
				Type: "control_parallel",
				Control: &dsl.ControlFlow{
					Concurrency: 2,
					Branches: []dsl.ParallelBranch{
						{Name: "b1", Steps: []dsl.Action{{Name: "ok_step", Type: "GET", Target: srv.URL + "/ok"}}},
						{Name: "b2", Steps: []dsl.Action{{Name: "fail_step", Type: "GET", Target: srv.URL + "/fail"}}},
					},
				},
			}},
		}
		mge, err := NewMultiGroup(MultiGroupConfig{
			TerminationMode: dsl.TerminationIterations,
			Groups: []GroupConfig{{
				Name:          "par-fail",
				Script:        script,
				VUsers:        1,
				DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: evSink},
			}},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		_, _ = mge.Run(context.Background())
		var sawParallelFailure bool
		for _, ev := range evSink.snapshot() {
			if ev.ActionType == "control_parallel" && !ev.Success {
				sawParallelFailure = true
			}
		}
		if !sawParallelFailure {
			t.Fatalf("expected control_parallel failure event, got %#v", evSink.snapshot())
		}
	})
}

func TestDebugSeamsSequentialHTTPSequenceExtractionRetentionFailure(t *testing.T) {
	payload := strings.Repeat("y", 14*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"v":"`+payload+`"}`)
	}))
	defer srv.Close()

	evSink := &recordedDebugEvidenceSink{}
	reqs := make([]any, 5)
	for i := range reqs {
		reqs[i] = map[string]any{
			"name":   fmt.Sprintf("seq_req%d", i),
			"type":   "GET",
			"target": fmt.Sprintf("%s/%d", srv.URL, i),
			"extractors": []any{map[string]any{
				"name":       fmt.Sprintf("ext%d", i),
				"source":     "body",
				"type":       "jsonpath",
				"expression": "$.v",
			}},
		}
	}
	script := &dsl.Script{
		Name:     "seq-extract-limit",
		Protocol: "http",
		Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
		Actions: []dsl.Action{{
			Name: "SeqLimit",
			Type: "http_sequence",
			Params: map[string]any{
				"execution_mode": "sequential",
				"requests":       reqs,
			},
		}},
	}
	mge, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:          "seq-limit",
			Script:        script,
			VUsers:        1,
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: evSink},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	_, _ = mge.Run(context.Background())
	events := evSink.snapshot()
	if len(events) != 1 {
		t.Fatalf("events=%d, want 1 (%#v)", len(events), events)
	}
	if events[0].Success || events[0].ActionType != "http_sequence" || events[0].ParentActionName != "" || !strings.Contains(events[0].ErrorMessage, "extraction retention failed") {
		t.Fatalf("unexpected sequential extraction limit event: %#v", events[0])
	}
}

func TestDebugSeamsConcurrentSampledHARCaptureRaceSafe(t *testing.T) {
	bodyPayload := strings.Repeat("b", 2048)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, bodyPayload)
	}))
	defer srv.Close()

	evSink := &recordedDebugEvidenceSink{}
	script := &dsl.Script{
		Name:     "har-concurrent",
		Protocol: "http",
		Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 2}},
		Actions:  []dsl.Action{{Name: "fetch", Type: "POST", Target: srv.URL + "/item", Body: `{"k":"` + strings.Repeat("a", 512) + `"}`}},
	}
	mge, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:   "har-race",
			Script: script,
			VUsers: 4,
			DebugEvidence: &DebugEvidenceOptions{
				SampledVUsers: 2,
				HAROptions:    protocol.ReplayHAROptions{Bodies: "both", MaxBodyBytes: 4096, MaxTotalBodyBytes: 8192},
				Sink:          evSink,
			},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	events := evSink.snapshot()
	if len(events) != 4 {
		t.Fatalf("sampled events=%d, want 4 (2 sampled VUsers * 2 iterations)", len(events))
	}
	for _, ev := range events {
		if ev.VUserID == nil || *ev.VUserID >= 2 {
			t.Fatalf("unexpected VUserID in sampled HAR events: %v", ev.VUserID)
		}
		if len(ev.Network) == 0 {
			t.Fatalf("expected captured network entries on sampled VUser %d", *ev.VUserID)
		}
	}
}

type asyncReadingResultSink struct {
	wg  sync.WaitGroup
	sum atomic.Int64
	mu  sync.Mutex
	res []*protocol.Result
}

func (s *asyncReadingResultSink) RecordResult(result *protocol.Result) error {
	if result == nil {
		return nil
	}
	s.mu.Lock()
	s.res = append(s.res, result)
	s.mu.Unlock()
	s.wg.Add(1)
	go func(r *protocol.Result) {
		defer s.wg.Done()
		for range 32 {
			s.sum.Add(int64(r.ProtocolEvidenceOmittedCount))
		}
	}(result)
	return nil
}

func TestDebugSeamsBuildProtocolEvidenceNoPostSinkMutationRaceAndPreservesOmissions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	// 1. Concurrent ResultSink reads on *protocol.Result after RecordResult must not race with emitDebugActionEvent.
	asyncSink := &asyncReadingResultSink{}
	evSink := &recordedDebugEvidenceSink{}
	mge, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:          "async-sink-race",
			Script:        &dsl.Script{Name: "async", Protocol: "http", Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 5}}, Actions: []dsl.Action{{Name: "get", Type: "GET", Target: srv.URL + "/ok"}}},
			VUsers:        3,
			ResultSink:    asyncSink,
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 3, Sink: evSink},
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	asyncSink.wg.Wait()
	if got := len(evSink.snapshot()); got != 15 {
		t.Fatalf("events=%d, want 15", got)
	}

	// 2. BuildProtocolEvidence omissions are accumulated onto event without mutating the source Result.
	vu := &VUser{ID: 0, debugSink: evSink, debugSampled: true, Script: &dsl.Script{Name: "omit", Protocol: "http"}}
	oversizedRes := &protocol.Result{
		ActionName:     "oversized",
		DependencyType: "grpc",
		Success:        true,
		ResponseBody:   strings.Repeat("z", 70*1024),
	}
	resolved := &protocol.Action{Type: "grpc_unary", Target: "https://example.test/big"}
	ev, ok := buildDebugReplayActionEvent(vu, oversizedRes, &debugActionMeta{Resolved: resolved})
	if !ok {
		t.Fatal("expected buildDebugReplayActionEvent to succeed")
	}
	if ev.ProtocolEvidenceOmittedCount == 0 {
		t.Fatalf("expected ProtocolEvidenceOmittedCount > 0 from BuildProtocolEvidence, got 0")
	}
	if oversizedRes.ProtocolEvidenceOmittedCount != 0 {
		t.Fatalf("buildDebugReplayActionEvent mutated source result ProtocolEvidenceOmittedCount=%d, want 0", oversizedRes.ProtocolEvidenceOmittedCount)
	}
}

type parallelReplayErrProto struct {
	replayTestProtocol
}

func (*parallelReplayErrProto) ParallelSafe() bool { return true }

type countingParallelSink struct {
	mu      sync.Mutex
	results []*protocol.Result
}

func (c *countingParallelSink) RecordResult(r *protocol.Result) error {
	if r != nil {
		c.mu.Lock()
		copied := *r
		c.results = append(c.results, &copied)
		c.mu.Unlock()
	}
	return nil
}

func TestDebugSeamsControlParallelTeardownNilErrIsolationAndFailFast(t *testing.T) {
	// 1. In teardown (ignoreErrors=true), a branch returning (nil, err) must not flip parent control_parallel ResultSink/Metrics to failed when DebugEvidence is enabled.
	protoName := fmt.Sprintf("par-teardown-%d", time.Now().UnixNano())
	protocol.Register(protoName, func() protocol.Protocol {
		return &parallelReplayErrProto{
			replayTestProtocol: replayTestProtocol{
				execute: func(action *protocol.Action) (*protocol.Result, error) {
					if strings.Contains(action.Target, "fail") {
						return nil, errors.New("branch teardown boom")
					}
					return &protocol.Result{Success: true, ActionName: action.Name}, nil
				},
			},
		}
	})
	makeTeardownScript := func() *dsl.Script {
		return &dsl.Script{
			Name:     "par-td",
			Protocol: protoName,
			Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
			Actions:  []dsl.Action{{Name: "main_ok", Type: "request", Target: "/ok"}},
			Teardown: []dsl.Action{{
				Name: "ParTd",
				Type: "control_parallel",
				Control: &dsl.ControlFlow{
					Concurrency: 2,
					Branches: []dsl.ParallelBranch{
						{Name: "b1", Steps: []dsl.Action{{Name: "td_ok", Type: "request", Target: "/ok"}}},
						{Name: "b2", Steps: []dsl.Action{{Name: "td_err", Type: "request", Target: "/fail"}}},
					},
				},
			}},
		}
	}

	sinkNoDebug := &countingParallelSink{}
	mgeNoDebug, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups:          []GroupConfig{{Name: "no-dbg", Script: makeTeardownScript(), VUsers: 1, ResultSink: sinkNoDebug}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgeNoDebug.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	sinkWithDebug := &countingParallelSink{}
	evSink := &recordedDebugEvidenceSink{}
	mgeWithDebug, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name:          "with-dbg",
			Script:        makeTeardownScript(),
			VUsers:        1,
			ResultSink:    sinkWithDebug,
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: evSink},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgeWithDebug.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	parSuccess := func(results []*protocol.Result) bool {
		for _, r := range results {
			if r.ActionName == "ParTd" {
				return r.Success
			}
		}
		t.Fatal("ParTd result missing")
		return false
	}
	if !parSuccess(sinkNoDebug.results) || !parSuccess(sinkWithDebug.results) {
		t.Fatalf("teardown control_parallel Success changed with DebugEvidence: noDbg=%v withDbg=%v", parSuccess(sinkNoDebug.results), parSuccess(sinkWithDebug.results))
	}
	if events := evSink.snapshot(); len(events) != 1 || events[0].Success || events[0].ActionName != "td_err" {
		t.Fatalf("expected 1 branch teardown failure debug event for td_err, got %#v", events)
	}

	// 2. FailFast=true semaphore cancellation still emits parent control_parallel failure when one branch fails.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "fail") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		time.Sleep(15 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer failSrv.Close()

	ffSink := &recordedDebugEvidenceSink{}
	ffMGE, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationIterations,
		Groups: []GroupConfig{{
			Name: "par-ff",
			Script: &dsl.Script{
				Name:     "par-ff",
				Protocol: "http",
				Config:   dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
				Actions: []dsl.Action{{
					Name: "ParFF",
					Type: "control_parallel",
					Control: &dsl.ControlFlow{
						Concurrency: 1,
						FailFast:    true,
						Branches: []dsl.ParallelBranch{
							{Name: "b1", Steps: []dsl.Action{{Name: "fail_b1", Type: "GET", Target: failSrv.URL + "/fail"}}},
							{Name: "b2", Steps: []dsl.Action{{Name: "slow_b2", Type: "GET", Target: failSrv.URL + "/slow"}}},
						},
					},
				}},
			},
			VUsers:        1,
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 0, Sink: ffSink},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ffMGE.Run(context.Background())
	var sawFFParallel bool
	for _, ev := range ffSink.snapshot() {
		if ev.ActionType == "control_parallel" && !ev.Success {
			sawFFParallel = true
		}
	}
	if !sawFFParallel {
		t.Fatalf("expected FailFast control_parallel failure event, got %#v", ffSink.snapshot())
	}
}

func TestDebugSeamsOpenWorkloadAndAtOnceLifecycleSeams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	evSink := &recordedDebugEvidenceSink{}
	iterSink := newRecordedIterationSink()
	var logBuf bytes.Buffer
	mge, err := NewMultiGroup(MultiGroupConfig{
		TerminationMode: dsl.TerminationDuration,
		Duration:        150 * time.Millisecond,
		Groups: []GroupConfig{{
			Name:         "open-atonce",
			VUsers:       2,
			InitStrategy: "at_once",
			Script: &dsl.Script{
				Name:     "open-atonce",
				Protocol: "http",
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{
						WorkloadModel: "open",
						Iterations:    3,
						MaxInFlight:   2,
					},
					Pacing: dsl.PacingConfig{Type: "tps", TPS: 100},
					Log:    dsl.LogConfig{Level: "extended"},
				},
				Init:     []dsl.Action{{Name: "init_once", Type: "GET", Target: srv.URL + "/init"}},
				Actions:  []dsl.Action{{Name: "work", Type: "GET", Target: srv.URL + "/work"}},
				Teardown: []dsl.Action{{Name: "td_once", Type: "GET", Target: srv.URL + "/td"}},
			},
			DebugEvidence: &DebugEvidenceOptions{SampledVUsers: 1, Sink: evSink},
			IterationSink: iterSink,
			LogHandler:    slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}),
		}},
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if _, err := mge.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var sawAtOnceInit, sawAtOnceTD, sawOpenAction bool
	for _, ev := range evSink.snapshot() {
		if ev.Phase == "init" && ev.VUserID != nil && *ev.VUserID == -1 {
			sawAtOnceInit = true
		}
		if ev.Phase == "teardown" && ev.VUserID != nil && *ev.VUserID == -1 {
			sawAtOnceTD = true
		}
		if ev.Phase == "action" && ev.VUserID != nil && *ev.VUserID == 0 {
			sawOpenAction = true
		}
	}
	if !sawAtOnceInit || !sawAtOnceTD || !sawOpenAction {
		t.Fatalf("missing open/at_once events: init(-1)=%v td(-1)=%v action(0)=%v events=%#v", sawAtOnceInit, sawAtOnceTD, sawOpenAction, evSink.snapshot())
	}
	iterSink.mu.Lock()
	completedCount := len(iterSink.completed)
	iterSink.mu.Unlock()
	if completedCount == 0 || mge.CompletedIterations() != int64(completedCount) {
		t.Fatalf("open workload completed=%d CompletedIterations=%d", completedCount, mge.CompletedIterations())
	}
	if !strings.Contains(logBuf.String(), "action ok") {
		t.Fatalf("expected group LogHandler output for open workload, got %q", logBuf.String())
	}
}

func TestMultiGroupPreRunHardStopPreventsExecution(t *testing.T) {
	for _, mode := range []string{dsl.TerminationDuration, dsl.TerminationIterations} {
		t.Run(mode, func(t *testing.T) {
			var hits atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			iters := 0
			var dur time.Duration
			if mode == dsl.TerminationIterations {
				iters = 3
			} else {
				dur = 500 * time.Millisecond
			}
			mge, err := NewMultiGroup(MultiGroupConfig{
				TerminationMode: mode,
				Duration:        dur,
				Groups: []GroupConfig{
					{
						Name:   "prerun-stop",
						VUsers: 2,
						Script: &dsl.Script{
							Name:     "PreRunStop",
							Version:  "1.0.0",
							Protocol: "http",
							Config: dsl.ScriptConfig{
								BaseURL: srv.URL,
								RunLogic: dsl.RunLogicConfig{
									WorkloadModel:   "closed",
									TerminationMode: mode,
									Iterations:      iters,
								},
							},
							Actions: []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/ok"}},
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("NewMultiGroup: %v", err)
			}
			mge.Stop()

			type runOutcome struct {
				res *MultiGroupRunResult
				err error
			}
			done := make(chan runOutcome, 1)
			go func() {
				res, err := mge.Run(context.Background())
				done <- runOutcome{res: res, err: err}
			}()

			select {
			case <-mge.Ready():
			case <-time.After(3 * time.Second):
				t.Fatal("Ready() did not close after pre-run Stop()")
			}

			var out runOutcome
			select {
			case out = <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("mge.Run did not exit after pre-run Stop()")
			}
			if hits.Load() != 0 {
				t.Fatalf("expected 0 hits after pre-run Stop(), got %d", hits.Load())
			}
			if mode == dsl.TerminationIterations {
				if out.err == nil || !strings.Contains(out.err.Error(), "completed 0 of 6") {
					t.Fatalf("expected incomplete iterations error, got res=%+v err=%v", out.res, out.err)
				}
			} else if out.err != nil {
				t.Fatalf("expected nil err for pre-run stopped duration run, got %v", out.err)
			}
		})
	}

	t.Run("iterations_graceful_stop_before_run", func(t *testing.T) {
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		mge, err := NewMultiGroup(MultiGroupConfig{
			TerminationMode: dsl.TerminationIterations,
			Groups: []GroupConfig{
				{
					Name:   "prerun-graceful-stop",
					VUsers: 2,
					Script: &dsl.Script{
						Name:     "PreRunGracefulStop",
						Version:  "1.0.0",
						Protocol: "http",
						Config: dsl.ScriptConfig{
							BaseURL: srv.URL,
							RunLogic: dsl.RunLogicConfig{
								WorkloadModel:   "closed",
								TerminationMode: dsl.TerminationIterations,
								Iterations:      3,
							},
						},
						Actions: []dsl.Action{{Name: "ok", Type: "GET", Method: "GET", Target: "/ok"}},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("NewMultiGroup: %v", err)
		}
		mge.GracefulStop()

		type runOutcome struct {
			res *MultiGroupRunResult
			err error
		}
		done := make(chan runOutcome, 1)
		go func() {
			res, err := mge.Run(context.Background())
			done <- runOutcome{res: res, err: err}
		}()

		select {
		case <-mge.Ready():
		case <-time.After(3 * time.Second):
			t.Fatal("Ready() did not close after pre-run GracefulStop()")
		}
		var out runOutcome
		select {
		case out = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("mge.Run did not exit after pre-run GracefulStop()")
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hits after pre-run GracefulStop(), got %d", hits.Load())
		}
		if out.err == nil || !strings.Contains(out.err.Error(), "completed 0 of 6") {
			t.Fatalf("expected incomplete iterations error on GracefulStop before Run in iterations mode, got res=%+v err=%v", out.res, out.err)
		}
	})
}
