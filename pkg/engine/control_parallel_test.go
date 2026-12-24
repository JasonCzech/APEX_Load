package engine

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	_ "github.com/jasonczech/apexload/pkg/protocol/soap"
)

const parallelTestProtocolName = "control-parallel-test"

type parallelTestProtocol struct{}

var parallelTeardownFails atomic.Bool

func (*parallelTestProtocol) Name() string                               { return parallelTestProtocolName }
func (*parallelTestProtocol) ParallelSafe() bool                         { return true }
func (*parallelTestProtocol) Init(context.Context, map[string]any) error { return nil }
func (*parallelTestProtocol) Teardown(context.Context) error {
	if parallelTeardownFails.Load() {
		return errors.New("injected teardown failure")
	}
	return nil
}
func (*parallelTestProtocol) HealthCheck(context.Context) error { return nil }
func (*parallelTestProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	if action.Name == "transport-error" {
		return nil, errors.New("injected branch failure")
	}
	if action.Name == "refused" {
		return &protocol.Result{ActionName: action.Name, StartTime: time.Now(), Duration: time.Millisecond, ErrorMessage: "injected refusal"}, nil
	}
	return &protocol.Result{
		ActionName:  action.Name,
		StartTime:   time.Now(),
		Duration:    time.Millisecond,
		Success:     true,
		Extractions: map[string]string{"observed": action.Target},
	}, nil
}

func init() {
	protocol.Register(parallelTestProtocolName, func() protocol.Protocol { return &parallelTestProtocol{} })
}

func TestParallelBranchesMergeExtractionsInDeclarationNamespaces(t *testing.T) {
	vu := &VUser{
		ID: 3, Group: "parallel", Proto: &parallelTestProtocol{},
		Variables: map[string]string{"seed": "snapshot"},
		Metrics:   NewMetricsCollector(32),
		Script:    &dsl.Script{Protocol: parallelTestProtocolName, Config: dsl.ScriptConfig{}, Actions: []dsl.Action{{Name: "unused", Type: "GET", Target: "/"}}},
	}
	control := &dsl.ControlFlow{Concurrency: 2, Branches: []dsl.ParallelBranch{
		{Name: "catalog", Steps: []dsl.Action{{Name: "catalog-call", Type: "GET", Target: "/{{var.seed}}/catalog"}}},
		{Name: "cart", Steps: []dsl.Action{{Name: "cart-call", Type: "GET", Target: "/{{var.seed}}/cart"}}},
	}}
	if !vu.runParallelBranches(context.Background(), control, "action") {
		t.Fatal("parallel branches failed")
	}
	if got := vu.Variables["parallel.catalog.observed"]; got != "/snapshot/catalog" {
		t.Fatalf("catalog extraction = %q", got)
	}
	if got := vu.Variables["parallel.cart.observed"]; got != "/snapshot/cart" {
		t.Fatalf("cart extraction = %q", got)
	}
	if got := vu.Variables["observed"]; got != "" {
		t.Fatalf("branch extraction leaked into parent namespace: %q", got)
	}
}

func TestParallelBranchesInheritManagedRunIdentity(t *testing.T) {
	vu := &VUser{
		ID: 3, Group: "parallel", RunID: "managed-test", Proto: &parallelTestProtocol{},
		Variables: map[string]string{}, Metrics: NewMetricsCollector(32),
		Script: &dsl.Script{Protocol: parallelTestProtocolName,
			Actions: []dsl.Action{{Name: "unused", Type: "GET", Target: "/"}}},
	}
	control := &dsl.ControlFlow{Concurrency: 2, Branches: []dsl.ParallelBranch{
		{Name: "catalog", Steps: []dsl.Action{{Name: "catalog-call", Type: "GET", Target: "/{{run.id}}/catalog"}}},
		{Name: "cart", Steps: []dsl.Action{{Name: "cart-call", Type: "GET", Target: "/{{run.id}}/cart"}}},
	}}
	if !vu.runParallelBranches(context.Background(), control, "action") {
		t.Fatal("parallel branches failed")
	}
	for key, want := range map[string]string{"parallel.catalog.observed": "/managed-test/catalog", "parallel.cart.observed": "/managed-test/cart"} {
		if got := vu.Variables[key]; got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestParallelRuntimeSafetyRejectsNestedParallel(t *testing.T) {
	branches := []dsl.ParallelBranch{{Name: "unsafe", Steps: []dsl.Action{{
		Name: "nested", Type: "control_parallel", Control: &dsl.ControlFlow{},
	}}}}
	if parallelActionsRuntimeSafe(branches) {
		t.Fatal("nested parallel block was accepted")
	}
}

func TestParallelBranchTeardownFailureFailsContainer(t *testing.T) {
	parallelTeardownFails.Store(true)
	t.Cleanup(func() { parallelTeardownFails.Store(false) })
	vu := &VUser{
		ID: 1, Group: "parallel", Proto: &parallelTestProtocol{}, Variables: map[string]string{},
		Metrics: NewMetricsCollector(8), Script: &dsl.Script{Protocol: parallelTestProtocolName},
	}
	control := &dsl.ControlFlow{Branches: []dsl.ParallelBranch{
		{Name: "one", Steps: []dsl.Action{{Name: "one", Type: "GET", Target: "/one"}}},
		{Name: "two", Steps: []dsl.Action{{Name: "two", Type: "GET", Target: "/two"}}},
	}}
	if vu.runParallelBranches(context.Background(), control, "action") {
		t.Fatal("parallel container succeeded after branch protocol teardown failed")
	}
}

func TestParallelBranchDoesNotInitializeParentSecretResolver(t *testing.T) {
	vu := &VUser{ID: 1, Script: &dsl.Script{Protocol: parallelTestProtocolName}, Variables: map[string]string{}, Metrics: NewMetricsCollector(8)}
	result := vu.runParallelBranch(context.Background(), 0, dsl.ParallelBranch{Name: "one", Steps: []dsl.Action{{Name: "one", Type: "GET", Target: "/one"}}}, "action")
	if result.failed || result.err != nil {
		t.Fatalf("branch failed: %v", result.err)
	}
	if vu.SecretResolver != nil {
		t.Fatal("branch mutated the parent secret resolver")
	}
}

func TestParallelBranchesInheritSourceIterationValue(t *testing.T) {
	script := scheduleScript("plan", 42)
	script.Protocol = parallelTestProtocolName
	script.Parameters = []dsl.Parameter{{Name: "counter", Type: "counter", Scope: "source_engine", ScopeID: "counter-node", Update: "each_iteration", Start: 1, End: 100, Step: 1}}
	state, err := newSourceParameterState([]*dsl.Script{script})
	if err != nil {
		t.Fatal(err)
	}
	vu := &VUser{Script: script, Proto: &parallelTestProtocol{}, Metrics: NewMetricsCollector(32), Variables: map[string]string{}, sourceParameters: state}
	if err := vu.prepareRuntimeState(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result := vu.runParallelBranch(context.Background(), 0, dsl.ParallelBranch{Name: "branch", Steps: []dsl.Action{{Name: "get", Type: "GET", Target: "/{{param.counter}}"}}}, "action")
		if result.failed || result.err != nil || result.variables["observed"] != "/1" {
			t.Fatalf("branch lost source iteration: %+v", result)
		}
	}
	value, ok := state.next("plan", script.Parameters[0])
	if !ok || value != "2" {
		t.Fatalf("branches advanced shared counter: %q", value)
	}
}

// SOAP actions run as parallel branches: each branch sends its own SOAPAction
// and envelope, and a SOAP Fault in one branch fails the container when the
// script fails on faults.
func TestParallelSOAPBranchesSendTheirActionsAndFailOnAFault(t *testing.T) {
	var mu sync.Mutex
	received := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		action := strings.Trim(r.Header.Get("SOAPAction"), `"`)
		mu.Lock()
		received[action] = string(body)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		if action == "urn:orders#Cancel" {
			_, _ = io.WriteString(w, `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><soapenv:Fault><faultcode>soapenv:Client</faultcode><faultstring>not cancellable</faultstring></soapenv:Fault></soapenv:Body></soapenv:Envelope>`)
			return
		}
		_, _ = io.WriteString(w, `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><ok/></soapenv:Body></soapenv:Envelope>`)
	}))
	defer server.Close()
	branch := func(name, soapAction, operation string) dsl.ParallelBranch {
		return dsl.ParallelBranch{Name: name, Steps: []dsl.Action{{
			Name: name, Type: "POST", Target: "/orders",
			Body: `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><` + operation + `/></soapenv:Body></soapenv:Envelope>`,
			SOAP: &dsl.SOAPActionConfig{Action: soapAction, Operation: operation, BodyMode: "raw_xml"},
		}}}
	}
	script := &dsl.Script{
		Name: "parallel soap", Protocol: "soap",
		Config: dsl.ScriptConfig{BaseURL: server.URL, SOAP: dsl.SOAPConfig{Version: "1.1", FaultHandling: dsl.SOAPFaultHandlingConfig{FailOnFault: dsl.BoolPtr(true)}}},
		Actions: []dsl.Action{{Name: "fan-out", Type: "control_parallel", Control: &dsl.ControlFlow{Concurrency: 2, Branches: []dsl.ParallelBranch{
			branch("submit", "urn:orders#Submit", "SubmitOrder"),
			branch("cancel", "urn:orders#Cancel", "CancelOrder"),
		}}}},
	}
	report, err := ReplayScript(context.Background(), script, ReplayOptions{})
	if err != nil {
		t.Fatalf("ReplayScript: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(received["urn:orders#Submit"], "<SubmitOrder/>") || !strings.Contains(received["urn:orders#Cancel"], "<CancelOrder/>") {
		t.Fatalf("branches did not each send their SOAPAction and envelope: %v", received)
	}
	if report.Success {
		t.Fatalf("a SOAP Fault in a parallel branch did not fail the replay: %+v", report)
	}
}

// Analysis reads from the block's own row which sessions its branches ended, so the
// row follows theirs, starts before them, and says what it is.
func TestFailedParallelBlockRowFollowsItsBranches(t *testing.T) {
	sink := &identitySink{}
	vu := &VUser{
		ID: 3, Group: "parallel", Proto: &parallelTestProtocol{}, ResultSink: sink,
		Variables: map[string]string{}, Metrics: NewMetricsCollector(32),
		Script: &dsl.Script{Protocol: parallelTestProtocolName, Actions: []dsl.Action{{Name: "unused", Type: "GET", Target: "/"}}},
	}
	block := dsl.Action{Name: "both", Type: "control_parallel", Control: &dsl.ControlFlow{Concurrency: 2, Branches: []dsl.ParallelBranch{
		{Name: "a", Steps: []dsl.Action{{Name: "refused", Type: "GET", Target: "/a"}}},
		{Name: "b", Steps: []dsl.Action{{Name: "refused", Type: "GET", Target: "/b"}}},
	}}}
	if vu.executeParallelBlock(context.Background(), block, "action") {
		t.Fatal("the block did not fail")
	}
	rows := sink.results
	if len(rows) != 3 {
		t.Fatalf("%d rows", len(rows))
	}
	last := rows[2]
	if last.ActionName != "both" || last.Success || last.ErrorMessage != protocol.ParallelBranchesFailed || last.DependencyType != "" {
		t.Fatalf("%+v", last)
	}
	for _, row := range rows[:2] {
		if row.StartTime.Before(last.StartTime) {
			t.Fatalf("a branch's row starts before its block: %+v", row)
		}
	}
}
