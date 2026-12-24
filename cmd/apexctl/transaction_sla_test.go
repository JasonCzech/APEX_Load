package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

func floatPtrCLI(v float64) *float64 { return &v }

func TestEvaluateLocalSLAIncludesResponseTimeSLAsAndUnobserved(t *testing.T) {
	result := &engine.RunResult{
		Duration:          5 * time.Second,
		TotalTransactions: 10,
		FinalSnapshot: engine.MetricsSnapshot{
			TransactionResponseTimeSLA: []engine.TransactionResponseTimeSLACompliance{
				{
					Group:                "",
					Transaction:          "Login",
					ThresholdMs:          500,
					RequiredMetPct:       99,
					TotalCount:           10,
					EligibleSuccessCount: 10,
					MissedCount:          1, // 90% met < 99% required -> fail
				},
				{
					Group:          "",
					Transaction:    "Rare",
					ThresholdMs:    300,
					RequiredMetPct: dsl.DefaultTransactionSLARequiredMetPct,
					TotalCount:     0, // not_observed
				},
			},
		},
	}

	summary := evaluateLocalSLA(result, nil)
	if summary == nil || !summary.Evaluated || !summary.Breached {
		t.Fatalf("summary = %+v, want Evaluated=true Breached=true", summary)
	}
	if len(summary.TransactionResponseTimeSLAResults) != 2 {
		t.Fatalf("results = %+v", summary.TransactionResponseTimeSLAResults)
	}
	if summary.TransactionResponseTimeSLAResults[0].Status != "fail" {
		t.Fatalf("Login status = %q, want fail", summary.TransactionResponseTimeSLAResults[0].Status)
	}
	if summary.TransactionResponseTimeSLAResults[1].Status != "not_observed" {
		t.Fatalf("Rare status = %q, want not_observed", summary.TransactionResponseTimeSLAResults[1].Status)
	}
	if !strings.Contains(strings.Join(summary.Details, "; "), "Login met its 500 ms response-time SLA for 90.0% of successful samples (required 99%)") {
		t.Fatalf("details = %v", summary.Details)
	}

	report := buildJUnitReport(junitInput{
		suiteName: "local",
		duration:  time.Second,
		sla:       summary,
	})
	if len(report.Suites) != 1 || report.Suites[0].Failures != 1 {
		t.Fatalf("junit suites = %+v", report.Suites)
	}
	rawProps, _ := json.Marshal(report.Suites[0].Properties)
	if !strings.Contains(string(rawProps), "transaction_response_time_sla.0") {
		t.Fatalf("expected transaction_response_time_sla property in junit: %s", rawProps)
	}
}

func TestRunPreparedTestAndResolveResultCarryTransactionSLAWithoutGoals(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
			_, _ = w.Write([]byte(`{"id":"script-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
			_, _ = w.Write([]byte(`{"id":"test-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests/test-1/start":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"RUNNING"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tests/test-1":
			_ = json.NewEncoder(w).Encode(runcontract.TestStatus{
				ID:     "test-1",
				Status: "COMPLETE",
				LiveMetrics: &runcontract.LiveMetrics{
					TotalTx: 10,
					TPS:     5,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tests/test-1/sla-status":
			_ = json.NewEncoder(w).Encode(runcontract.SLABreachReport{
				TestID:       "test-1",
				Status:       "COMPLETE",
				SLAEvaluated: true,
				SLABreached:  true,
				Details:      []string{"Default / Login missed SLA"},
				TransactionResponseTimeSLAResults: []runcontract.TransactionResponseTimeSLAResult{
					{Group: "Default", Transaction: "Login", ThresholdMs: 500, ThresholdSource: "script", RequiredMetPct: 95, RequiredMetPctSource: "builtin", Status: "fail"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := NewApiClient(ts.URL)
	scriptJSON := []byte(`{"id":"s1","protocol":"http","config":{"base_url":"https://example.test","transaction_sla":{"transactions":{"Login":{"threshold_ms":500}}}}}`)
	res, err := client.RunPreparedTest("flow", scriptJSON, 1, "5s", "0s", "json", nil)
	if err == nil || !strings.Contains(err.Error(), "SLA breached") {
		t.Fatalf("expected SLA breach error without GoalConfig, got err=%v", err)
	}
	if res == nil || res.SLASummary == nil || len(res.SLASummary.TransactionResponseTimeSLAResults) != 1 {
		t.Fatalf("expected TransactionResponseTimeSLAResults in SLASummary, got %+v", res)
	}

	resolved, resolveErr := client.resolveTestResultContext(context.Background(), "test-1", &runcontract.TestStatus{
		ID:     "test-1",
		Status: "COMPLETE",
	}, time.Second)
	if resolveErr != nil {
		t.Fatalf("resolveTestResultContext error = %v", resolveErr)
	}
	if resolved == nil || resolved.SLASummary == nil || len(resolved.SLASummary.TransactionResponseTimeSLAResults) != 1 {
		t.Fatalf("expected TransactionResponseTimeSLAResults from resolveTestResultContext, got %+v", resolved)
	}

	// Re-enabling a script-disabled transaction without repeating threshold_ms validates cleanly.
	if issues := dsl.ValidateTransactionSLAOverrideIssues(&dsl.TransactionSLAConfig{
		Transactions: map[string]dsl.TransactionSLATarget{
			"Checkout": {Disabled: false},
		},
	}); len(issues) != 0 {
		t.Fatalf("ValidateTransactionSLAOverrideIssues unexpected issues = %v", issues)
	}

	// Controller-backed CIRunResponse preserves TransactionResponseTimeSLAResults into CIResult.
	var decoded CIRunResponse
	rawCI := `{"schema_version":1,"test_id":"t-1","status":"COMPLETE","outcome":"passed","sla_evaluated":true,"sla_breached":false,"transaction_response_time_sla_results":[{"group":"G1","transaction":"Login","threshold_ms":500,"threshold_source":"script","required_met_pct":95,"required_met_pct_source":"builtin","status":"pass"}]}`
	if err := json.Unmarshal([]byte(rawCI), &decoded); err != nil {
		t.Fatal(err)
	}
	ciRes := ciResultFromResponse(&decoded)
	if len(ciRes.TransactionResponseTimeSLAResults) != 1 || ciRes.TransactionResponseTimeSLAResults[0].Transaction != "Login" {
		t.Fatalf("ciResultFromResponse lost TransactionResponseTimeSLAResults: %+v", ciRes)
	}
}

// A target whose transaction ran and was never timed is not evaluated, with
// its reason, and the P95 goal is not judged on command times.
func TestEvaluateLocalSLADoesNotJudgeUntimedDeviceSteps(t *testing.T) {
	limit := 2000.0
	row := engine.TransactionResponseTimeSLACompliance{Group: "ipads", Transaction: "Open list", ThresholdMs: 1500, RequiredMetPct: 95, TotalCount: 200}
	summary := evaluateLocalSLA(&engine.RunResult{
		TotalTransactions: 200, NotTimedTransactions: 200,
		FinalSnapshot: engine.MetricsSnapshot{Transactions: 5, NotTimed: 5, TransactionResponseTimeSLA: []engine.TransactionResponseTimeSLACompliance{row}},
	}, &runcontract.GoalConfig{P95LatencyMs: &limit})
	if summary.Evaluated || summary.Breached || len(summary.Details) != 0 {
		t.Fatalf("a run with only untimed steps was judged: %+v", summary)
	}
	if len(summary.Notes) != 1 || !strings.Contains(summary.Notes[0], "P95 latency was not judged") {
		t.Fatalf("notes = %v", summary.Notes)
	}
	result := summary.TransactionResponseTimeSLAResults[0]
	if result.Status != "not_evaluated" || responseTimeSLAStatus(result) != "not_evaluated: its screen was already there before the command or came at an unknown time" {
		t.Fatalf("row = %+v, printed %q", result, responseTimeSLAStatus(result))
	}
	ci := CIResult{Outcome: ciOutcomePassed, Status: "COMPLETE", Transactions: 200, SLANotes: summary.Notes, TransactionResponseTimeSLAResults: summary.TransactionResponseTimeSLAResults}
	if err := enforceCIRequirements(ciArgs{requireSLA: true}, &ci); err == nil || !strings.Contains(err.Error(), "ipads / Open list: not_evaluated: its screen was already there") {
		t.Fatalf("--require-sla error = %v", err)
	}

	failing := row
	failing.ExcludedErrorCount = 200
	mixed := evaluateLocalSLA(&engine.RunResult{
		TotalTransactions: 200, NotTimedTransactions: 100, TotalErrors: 200,
		FinalSnapshot: engine.MetricsSnapshot{Transactions: 5, NotTimed: 2, P95: 3 * time.Second, TransactionResponseTimeSLA: []engine.TransactionResponseTimeSLACompliance{failing}},
	}, &runcontract.GoalConfig{P95LatencyMs: &limit})
	if !mixed.Breached || len(mixed.Notes) != 0 {
		t.Fatalf("a run with timed steps judges its P95: %+v", mixed)
	}
	if got := responseTimeSLAStatus(mixed.TransactionResponseTimeSLAResults[0]); got != "not_evaluated" {
		t.Fatalf("a target with only errors gives the untimed reason: %q", got)
	}
}
