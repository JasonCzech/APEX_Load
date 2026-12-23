package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

func TestTransactionSLAPolicyAcceptanceEndToEnd(t *testing.T) {
	runner := NewTestRunner(10, NewHub(), nil)
	script := &dsl.Script{
		ID:       "tx-sla-script",
		Name:     "Order Flow",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			TransactionSLA: &dsl.TransactionSLAConfig{
				Transactions: map[string]dsl.TransactionSLATarget{
					"Login": {ThresholdMs: float64Pointer(500)},
				},
			},
		},
		Actions: []dsl.Action{
			dsl.TransactionMarker("Login", true),
			{Name: "GET /login", Type: "GET", Target: "/login"},
			dsl.TransactionMarker("Login", false),
			dsl.TransactionMarker("Checkout", true),
			{Name: "POST /checkout", Type: "POST", Target: "/checkout"},
			dsl.TransactionMarker("Checkout", false),
		},
	}
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}

	// Acceptance 1: script-only Login=500ms, no blanket -> feature gated, others not judged, Login source=script.
	t1, err := runner.CreateTest(CreateTestRequest{
		Name:     "Script only SLA",
		Duration: "1m",
		Groups:   []CreateGroupEntry{{Name: "Load", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(groupRequiredRuntimeFeature(t1.Groups[0]), dsl.FeatureTransactionSLAV1) {
		t.Fatalf("per-name script must require %s: %q", dsl.FeatureTransactionSLAV1, groupRequiredRuntimeFeature(t1.Groups[0]))
	}
	if !managedTestHasTransactionResponseTimeSLA(t1) {
		t.Fatal("expected managedTestHasTransactionResponseTimeSLA=true")
	}
	root := t.TempDir()
	events := []TransactionEvent{
		{Group: "Load", ActionName: "Login", BusinessTransaction: true, DurationMs: 450, Success: true},
		{Group: "Load", ActionName: "Login", BusinessTransaction: true, DurationMs: 600, Success: true}, // 50% < 95% -> fail
		{Group: "Load", ActionName: "Checkout", BusinessTransaction: true, DurationMs: 9000, Success: true},
	}
	writeTxJSONL(t, filepath.Join(root, "tx1.jsonl"), events)
	m1 := RunArchiveManifest{
		TransactionsFile: "tx1.jsonl",
		Provenance:       RunArchiveProvenance{Groups: cloneArchiveTestGroups(t1.Groups)},
	}
	if err := applyTransactionResponseTimeSLAs(root, &m1); err != nil {
		t.Fatal(err)
	}
	if len(m1.TransactionResponseTimeSLAResults) != 1 || !m1.SLABreached || !m1.SLAEvaluated {
		t.Fatalf("acceptance 1 manifest = %+v (results=%+v)", m1.SLABreached, m1.TransactionResponseTimeSLAResults)
	}
	if r := m1.TransactionResponseTimeSLAResults[0]; r.Transaction != "Login" || r.ThresholdMs != 500 || r.ThresholdSource != dsl.TransactionSLASourceScript || r.Status != "fail" {
		t.Fatalf("acceptance 1 Login result = %+v", r)
	}

	// Acceptance 2 & 3 & 4: scenario blanket 2000ms + group override of Login pass share only (99%) + group disables Checkout.
	t2, err := runner.CreateTest(CreateTestRequest{
		Name:       "Mixed layers",
		Duration:   "1m",
		GoalConfig: &GoalConfig{TransactionResponseTimeSLAMs: float64Pointer(2000)},
		Groups: []CreateGroupEntry{{
			Name:     "Load",
			ScriptID: script.ID,
			VUsers:   1,
			RuntimeSettings: &RuntimeSettingsOverride{
				OverrideFields: []string{"transaction_sla.transactions.login", "transaction_sla.transactions.Checkout"},
				TransactionSLA: &dsl.TransactionSLAConfig{
					Transactions: map[string]dsl.TransactionSLATarget{
						"login":    {RequiredMetPct: float64Pointer(99)},
						"Checkout": {Disabled: true},
					},
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	compiledCfg := t2.Groups[0].script.Config.TransactionSLA
	if compiledCfg == nil || compiledCfg.DefaultThresholdMs == nil || *compiledCfg.DefaultThresholdMs != 2000 {
		t.Fatalf("compiled default threshold = %+v, want 2000", compiledCfg)
	}
	if _, exists := compiledCfg.Transactions["Login"]; !exists {
		t.Fatalf("expected Login reconciled to script spelling, got %+v", compiledCfg.Transactions)
	}
	writeTxJSONL(t, filepath.Join(root, "tx2.jsonl"), []TransactionEvent{
		{Group: "Load", ActionName: "Login", BusinessTransaction: true, DurationMs: 400, Success: true},
		{Group: "Load", ActionName: "Checkout", BusinessTransaction: true, DurationMs: 9000, Success: true},
		{Group: "Load", ActionName: "Browse", BusinessTransaction: true, DurationMs: 2500, Success: true},
	})
	m2 := RunArchiveManifest{
		TransactionsFile: "tx2.jsonl",
		Provenance:       RunArchiveProvenance{GoalConfig: t2.GoalConfig, Groups: cloneArchiveTestGroups(t2.Groups)},
	}
	if err := applyTransactionResponseTimeSLAs(root, &m2); err != nil {
		t.Fatal(err)
	}
	byTx := map[string]TransactionResponseTimeSLAResult{}
	for _, r := range m2.TransactionResponseTimeSLAResults {
		byTx[r.Transaction] = r
	}
	if _, disabled := byTx["Checkout"]; disabled {
		t.Fatalf("Checkout should be excluded when disabled=true: %+v", byTx)
	}
	if got := byTx["Login"]; got.ThresholdMs != 500 || got.ThresholdSource != dsl.TransactionSLASourceScript || got.RequiredMetPct != 99 || got.RequiredMetPctSource != dsl.TransactionSLASourceGroupOverride || got.Status != "pass" {
		t.Fatalf("Login result = %+v", got)
	}
	if got := byTx["Browse"]; got.ThresholdMs != 2000 || got.ThresholdSource != dsl.TransactionSLASourceScenarioDefault || got.Status != "fail" {
		t.Fatalf("Browse result = %+v", got)
	}

	// Acceptance 5: blanket-only 95% run must NOT require FeatureTransactionSLAV1.
	plain := httpScript("plain-script", "Plain")
	if _, err := runner.StoreScriptDurable(plain); err != nil {
		t.Fatal(err)
	}
	tBlanket, err := runner.CreateTest(CreateTestRequest{
		Name:       "Blanket only",
		Duration:   "1m",
		GoalConfig: &GoalConfig{TransactionResponseTimeSLAMs: float64Pointer(1500)},
		Groups:     []CreateGroupEntry{{Name: "Load", ScriptID: plain.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(groupRequiredRuntimeFeature(tBlanket.Groups[0]), dsl.FeatureTransactionSLAV1) {
		t.Fatalf("blanket-only run should stay placeable on old generators: %q", groupRequiredRuntimeFeature(tBlanket.Groups[0]))
	}
}

func TestTransactionSLANotObservedStatusAndReportVerdictEnrichment(t *testing.T) {
	runner := NewTestRunner(10, NewHub(), nil)
	script := &dsl.Script{
		ID:       "tx-sla-unobserved",
		Name:     "Unobserved Flow",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			TransactionSLA: &dsl.TransactionSLAConfig{
				Transactions: map[string]dsl.TransactionSLATarget{
					"Login":  {ThresholdMs: float64Pointer(500)},
					"RareTx": {ThresholdMs: float64Pointer(300)},
				},
			},
		},
		Actions: []dsl.Action{{Name: "GET /", Type: "GET", Target: "/"}},
	}
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	test, err := runner.CreateTest(CreateTestRequest{
		Name:     "Unobserved test",
		Duration: "1m",
		Groups:   []CreateGroupEntry{{Name: "A", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	writeTxJSONL(t, filepath.Join(root, "tx.jsonl"), []TransactionEvent{
		{Group: "A", ActionName: "Login", BusinessTransaction: true, DurationMs: 200, Success: true},
	})
	manifest := RunArchiveManifest{
		TransactionsFile: "tx.jsonl",
		Provenance:       RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)},
	}
	if err := applyTransactionResponseTimeSLAs(root, &manifest); err != nil {
		t.Fatal(err)
	}
	if !manifest.SLAEvaluated || manifest.SLABreached {
		t.Fatalf("not_observed must neither breach nor flip SLAEvaluated: evaluated=%v breached=%v", manifest.SLAEvaluated, manifest.SLABreached)
	}
	if len(manifest.TransactionResponseTimeSLAResults) != 2 {
		t.Fatalf("results = %+v, want 2 rows", manifest.TransactionResponseTimeSLAResults)
	}
	var rare TransactionResponseTimeSLAResult
	for _, r := range manifest.TransactionResponseTimeSLAResults {
		if r.Transaction == "RareTx" {
			rare = r
		}
	}
	if rare.Status != "not_observed" || rare.TotalCount != 0 {
		t.Fatalf("RareTx = %+v, want status=not_observed", rare)
	}

	report := &RunArchiveReport{
		Manifest: &manifest,
		ByAction: map[string]RunArchiveActionStats{
			"Login": {Transactions: 1, P95Ms: 200},
		},
		TransactionResponseTimeSLAResults: manifest.TransactionResponseTimeSLAResults,
	}
	rows := buildSLAComplianceRows(report)
	if len(rows) != 2 {
		t.Fatalf("enriched SLA compliance rows = %+v, want 2 rows (Login + RareTx not_observed)", rows)
	}
	if rows[0].Name != "Login" || rows[0].ResponseTimeSLAMs == nil || *rows[0].ResponseTimeSLAMs != 500 || rows[0].ResponseTimeSLAStatus != "pass" || rows[0].ResponseTimeSLAThresholdSource != "script" {
		t.Fatalf("rows[0] = %+v, want Login pass 500ms script", rows[0])
	}
	if rows[1].Name != "RareTx" || rows[1].ResultKind != "not_observed" || rows[1].ResponseTimeSLAMs == nil || *rows[1].ResponseTimeSLAMs != 300 || rows[1].ResponseTimeSLAStatus != "not_observed" || rows[1].ResponseTimeSLAThresholdSource != "script" {
		t.Fatalf("rows[1] = %+v, want RareTx not_observed 300ms script", rows[1])
	}
}

func TestTransactionSLADistributedPerTransactionRebuildAndPartialOverrides(t *testing.T) {
	runner := NewTestRunner(10, NewHub(), nil)
	script := &dsl.Script{
		ID:       "dist-sla-script",
		Name:     "Distributed Flow",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			TransactionSLA: &dsl.TransactionSLAConfig{
				DefaultThresholdMs: float64Pointer(2000),
				Transactions: map[string]dsl.TransactionSLATarget{
					"Checkout.Flow": {ThresholdMs: float64Pointer(500), RequiredMetPct: float64Pointer(99)},
					"Checkout||Pay": {ThresholdMs: float64Pointer(300)},
				},
			},
		},
		Actions: []dsl.Action{{Name: "GET /", Type: "GET", Target: "/"}},
	}
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}

	// Partial merge + cleared key check: group clears Checkout||Pay (listed with no map entry) and changes Checkout.Flow threshold only.
	scriptCopy := *script
	err := applyRuntimeOverrides(&scriptCopy, &RuntimeSettingsOverride{
		OverrideFields: []string{"transaction_sla.transactions.Checkout.Flow", "transaction_sla.transactions.Checkout||Pay"},
		TransactionSLA: &dsl.TransactionSLAConfig{
			Transactions: map[string]dsl.TransactionSLATarget{
				"Checkout.Flow": {ThresholdMs: float64Pointer(450)},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cf := scriptCopy.Config.TransactionSLA.Transactions["Checkout.Flow"]
	if cf.ThresholdMs == nil || *cf.ThresholdMs != 450 || cf.RequiredMetPct == nil || *cf.RequiredMetPct != 99 {
		t.Fatalf("expected field-level merge preserving 99%% on Checkout.Flow, got %+v", cf)
	}
	if pay, ok := scriptCopy.Config.TransactionSLA.Transactions["Checkout||Pay"]; !ok || *pay.ThresholdMs != 300 {
		t.Fatalf("cleared override path must leave script Checkout||Pay intact, got %+v (ok=%v)", pay, ok)
	}

	// Schema v1 plan row rejecting/dropping transaction_sla
	if _, err := prepareExecutionPlanEntryRuntimeOverrides(&RuntimeSettingsOverride{
		OverrideFields: []string{"transaction_sla.default_threshold_ms"},
	}, 1); err == nil {
		t.Fatal("expected schema 1 plan row with transaction_sla path to fail")
	}
	dropped, err := prepareExecutionPlanEntryRuntimeOverrides(&RuntimeSettingsOverride{
		TransactionSLA: &dsl.TransactionSLAConfig{DefaultThresholdMs: float64Pointer(1000)},
	}, 1)
	if err != nil || len(dropped) != 1 || dropped[0] != "transaction_sla" {
		t.Fatalf("v1 schema 1 drop = (%v, %v), want [transaction_sla]", dropped, err)
	}

	// Distributed batch rebuild validates per-(group, tx) threshold & required_met_pct
	testRun, err := runner.CreateTest(CreateTestRequest{
		Name:     "Distributed SLA",
		Duration: "1m",
		Groups:   []CreateGroupEntry{{Name: "G1", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	testRun.remoteMetricsBatchesByTarget = map[string]generatorrpc.MetricsBatch{
		"gen-1": {
			TransactionResponseTimeSLA: []generatorrpc.TransactionResponseTimeSLACompliance{
				{Group: "G1", Transaction: "Checkout.Flow", ThresholdMs: 500, RequiredMetPct: 99, TotalCount: 100, EligibleSuccessCount: 100, MissedCount: 2},
				{Group: "G1", Transaction: "Checkout.Flow", ThresholdMs: 999, RequiredMetPct: 99, TotalCount: 50, EligibleSuccessCount: 50, MissedCount: 0}, // wrong threshold -> rejected
				{Group: "G1", Transaction: "OtherTx", ThresholdMs: 2000, RequiredMetPct: 95, TotalCount: 10, EligibleSuccessCount: 10, MissedCount: 0},
			},
		},
	}
	rebuildRemoteTransactionResponseTimeSLA(testRun)
	results := remoteTransactionResponseTimeSLAResults(testRun)
	byTx := map[string]TransactionResponseTimeSLAResult{}
	for _, r := range results {
		byTx[r.Transaction] = r
	}
	if got := byTx["Checkout.Flow"]; got.TotalCount != 100 || got.RequiredMetPct != 99 || got.Status != "fail" {
		t.Fatalf("distributed Checkout.Flow = %+v", got)
	}
	if got := byTx["OtherTx"]; got.ThresholdMs != 2000 || got.Status != "pass" {
		t.Fatalf("distributed OtherTx = %+v", got)
	}
	if got := byTx["Checkout||Pay"]; got.Status != "not_observed" {
		t.Fatalf("distributed Checkout||Pay = %+v, want not_observed", got)
	}

	// Check handlers /sla-status includes transaction_response_time_sla_results even without goal_config
	testRun.LiveMetrics = &LiveMetrics{TransactionResponseTimeSLA: results}
	srv := NewServer(ServerConfig{})
	srv.runner.mu.Lock()
	srv.runner.tests[testRun.ID] = testRun
	srv.runner.mu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testRun.ID+"/sla-status", nil)
	req.SetPathValue("id", testRun.ID)
	rec := httptest.NewRecorder()
	srv.handleGetTestSLAStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET sla-status = %d: %s", rec.Code, rec.Body.String())
	}
	var report SLABreachReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.TransactionResponseTimeSLAResults) != 3 {
		t.Fatalf("sla-status returned %d rows, want 3: %+v", len(report.TransactionResponseTimeSLAResults), report.TransactionResponseTimeSLAResults)
	}
}

func TestTransactionSLAArchiveVerdictNotObservedAndSwitchGoalConfig(t *testing.T) {
	// 1. Archive with only not_observed rows must leave SLAEvaluated=false and yield conditional (never pass).
	root1 := t.TempDir()
	writeTxJSONL(t, filepath.Join(root1, "transactions.jsonl"), nil)
	manifest1 := RunArchiveManifest{
		TestID:            "sla-not-observed",
		TerminationReason: "workload_completed",
		TransactionsFile:  "transactions.jsonl",
		Provenance: RunArchiveProvenance{
			Groups: []TestGroup{
				{
					Name: "G1",
					ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{
						DefaultRequiredMetPct:       95,
						DefaultRequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
						Transactions: map[string]dsl.ResolvedTransactionSLAEntry{
							"MissingTx": {
								Name:                 "MissingTx",
								ThresholdMs:          float64Pointer(500),
								ThresholdSource:      dsl.TransactionSLASourceScript,
								RequiredMetPct:       float64Pointer(95),
								RequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
							},
						},
					},
				},
			},
		},
	}
	if err := applyTransactionResponseTimeSLAs(root1, &manifest1); err != nil {
		t.Fatal(err)
	}
	if manifest1.SLAEvaluated {
		t.Fatal("expected SLAEvaluated=false when all rows are not_observed")
	}
	if got := timeAnatomySLAStatus(&manifest1)["MissingTx"]; got != "" {
		t.Fatalf("timeAnatomySLAStatus marked not_observed as %q, want empty", got)
	}
	verdict1 := deriveReportVerdict(&RunArchiveReport{
		Manifest:     &manifest1,
		Completeness: RunArchiveCompletenessScore{Status: "complete"},
	})
	if verdict1.Status != reportVerdictConditional {
		t.Fatalf("not_observed-only verdict = %+v, want conditional", verdict1)
	}

	// 2. GoalConfig with only execution switches (StopOnSLABreach) + config.transaction_sla
	// must evaluate the transaction_sla verdict instead of returning not_assessed.
	root2 := t.TempDir()
	writeTxJSONL(t, filepath.Join(root2, "transactions.jsonl"), []TransactionEvent{
		{Group: "G1", ActionName: "Login", BusinessTransaction: true, Success: true, DurationMs: 200},
	})
	manifest2 := RunArchiveManifest{
		TestID:            "sla-switch-goal",
		TerminationReason: "workload_completed",
		TransactionsFile:  "transactions.jsonl",
		Provenance: RunArchiveProvenance{
			GoalConfig: &GoalConfig{StopOnSLABreach: true},
			Groups: []TestGroup{
				{
					Name: "G1",
					ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{
						DefaultRequiredMetPct:       95,
						DefaultRequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
						Transactions: map[string]dsl.ResolvedTransactionSLAEntry{
							"Login": {
								Name:                 "Login",
								ThresholdMs:          float64Pointer(500),
								ThresholdSource:      dsl.TransactionSLASourceScript,
								RequiredMetPct:       float64Pointer(95),
								RequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
							},
						},
					},
				},
			},
		},
	}
	if err := applyTransactionResponseTimeSLAs(root2, &manifest2); err != nil {
		t.Fatal(err)
	}
	if !manifest2.SLAEvaluated || manifest2.SLABreached {
		t.Fatalf("manifest2 SLA flags = evaluated:%v breached:%v", manifest2.SLAEvaluated, manifest2.SLABreached)
	}
	verdict2 := deriveReportVerdict(&RunArchiveReport{
		Manifest:     &manifest2,
		Completeness: RunArchiveCompletenessScore{Status: "complete"},
	})
	if verdict2.Status != reportVerdictPass {
		t.Fatalf("switch-only GoalConfig + transaction_sla verdict = %+v, want pass", verdict2)
	}

	// 3. Reconciling and applying overrides with colliding case variants preserves
	// both keys so validation rejects the ambiguity.
	errColl := func() error {
		dst := dsl.ScriptConfig{}
		src := dsl.ScriptConfig{
			TransactionSLA: &dsl.TransactionSLAConfig{
				Transactions: map[string]dsl.TransactionSLATarget{
					"Login": {ThresholdMs: float64Pointer(300)},
					"login": {ThresholdMs: float64Pointer(500)},
				},
			},
		}
		applyTransactionSLAPathOverride(&dst, &src, "transaction_sla.transactions.login")
		if len(dst.TransactionSLA.Transactions) != 2 {
			t.Fatalf("expected both colliding variants preserved, got %+v", dst.TransactionSLA.Transactions)
		}
		if issues := dsl.ValidateTransactionSLAConfigIssues(dst.TransactionSLA); len(issues) == 0 {
			t.Fatal("expected case-collision validation issue")
		}
		reconcileTransactionSLACase(&src.TransactionSLA, &dsl.Script{Actions: []dsl.Action{{Type: "transaction", Name: "Login"}}})
		if len(src.TransactionSLA.Transactions) != 2 {
			t.Fatalf("reconcile collapsed case collision: %+v", src.TransactionSLA.Transactions)
		}
		return nil
	}()
	if errColl != nil {
		t.Fatal(errColl)
	}
}

func writeTxJSONL(t *testing.T, path string, events []TransactionEvent) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// stripFeatureServer is a generator that does not advertise feature, as an
// older generator would not.
type stripFeatureServer struct {
	pb.GeneratorControlServer
	feature string
}

type stripFeatureHeartbeatStream struct {
	pb.GeneratorControl_HeartbeatServer
	feature string
}

func (s stripFeatureHeartbeatStream) Send(pong *pb.HeartbeatPong) error {
	cloned := proto.Clone(pong).(*pb.HeartbeatPong)
	cloned.CompatibleFeatures = slices.DeleteFunc(append([]string(nil), pong.GetCompatibleFeatures()...), func(f string) bool {
		return strings.EqualFold(f, s.feature)
	})
	return s.GeneratorControl_HeartbeatServer.Send(cloned)
}

func (s stripFeatureServer) Heartbeat(stream pb.GeneratorControl_HeartbeatServer) error {
	return s.GeneratorControlServer.Heartbeat(stripFeatureHeartbeatStream{GeneratorControl_HeartbeatServer: stream, feature: s.feature})
}

func dialTransactionSLATestPeer(t *testing.T, id string, maxVUsers int, stripFeature bool) generatorClient {
	t.Helper()
	if stripFeature {
		return dialFeatureStrippedTestPeer(t, id, maxVUsers, dsl.FeatureTransactionSLAV1)
	}
	return dialFeatureStrippedTestPeer(t, id, maxVUsers, "")
}

// dialFeatureStrippedTestPeer dials an executing generator that does not
// advertise strippedFeature (none when it is empty).
func dialFeatureStrippedTestPeer(t *testing.T, id string, maxVUsers int, strippedFeature string) generatorClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	epochPath := filepath.Join(t.TempDir(), id+"-epoch.json")
	var handler pb.GeneratorControlServer = generatorrpc.NewService(
		id,
		maxVUsers,
		generatorrpc.WithExecution(),
		generatorrpc.WithExecutionEpochStatePath(epochPath),
	)
	if strippedFeature != "" {
		handler = stripFeatureServer{GeneratorControlServer: handler, feature: strippedFeature}
	}
	pb.RegisterGeneratorControlServer(server, handler)
	go func() {
		_ = server.Serve(listener)
	}()
	conn, err := grpc.NewClient(
		"passthrough:///"+id,
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		server.Stop()
		_ = listener.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		server.Stop()
		_ = listener.Close()
	})
	return generatorrpc.NewClient(conn)
}

func TestTransactionSLAReEnableOverrideEvacuationAndGitHubCheck(t *testing.T) {
	sut := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(sut.Close)

	// 1. Re-enabling a script-disabled transaction via {"disabled": false} without
	// repeating threshold_ms validates and inherits the scenario/group blanket.
	runner := NewTestRunner(10, NewHub(), nil)
	script := &dsl.Script{
		ID:       "tx-reenable-script",
		Name:     "Re-enable Flow",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: sut.URL,
			TransactionSLA: &dsl.TransactionSLAConfig{
				DefaultThresholdMs: float64Pointer(1500),
				Transactions: map[string]dsl.TransactionSLATarget{
					"Checkout": {Disabled: true},
				},
			},
		},
		Actions: []dsl.Action{
			dsl.TransactionMarker("Checkout", true),
			{Name: "home", Type: "GET", Target: "/"},
			dsl.TransactionMarker("Checkout", false),
		},
	}
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}

	created, err := runner.CreateTest(CreateTestRequest{
		Name:     "Re-enable test",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "G1",
				ScriptID: script.ID,
				VUsers:   1,
				RuntimeSettings: &RuntimeSettingsOverride{
					OverrideFields: []string{"transaction_sla.transactions.Checkout"},
					TransactionSLA: &dsl.TransactionSLAConfig{
						Transactions: map[string]dsl.TransactionSLATarget{
							"Checkout": {Disabled: false},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("expected re-enable without threshold_ms to compile cleanly, got: %v", err)
	}
	scriptCopy := *created.Groups[0].script
	if entry, ok := scriptCopy.Config.TransactionSLA.Transactions["Checkout"]; !ok || entry.Disabled || entry.ThresholdMs == nil || *entry.ThresholdMs != 1500 {
		t.Fatalf("expected Checkout re-enabled with inherited 1500ms target, got %+v (ok=%v)", entry, ok)
	}
	if got := created.Groups[0].ResolvedTransactionSLA.Transactions["Checkout"]; got.Disabled || got.ThresholdMs == nil || *got.ThresholdMs != 1500 {
		t.Fatalf("expected resolved policy Checkout re-enabled with 1500ms target, got %+v", got)
	}

	// 2. HA evacuation rejects replacement generators lacking FeatureTransactionSLAV1
	// and places cleanly on a replacement advertising it.
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_GENERATOR_ARCHIVE_MIN_FREE_BYTES", "1")
	oldReplacementClient := dialTransactionSLATestPeer(t, "gen-b-old", 10, true)
	replacementClient, _ := newTestGeneratorRPCClient(t, "gen-b", 10, generatorrpc.WithExecution())
	const leaseTTL = time.Second
	makeEvacTest := func(t *testing.T, id string, execGen uint64, targetClient generatorClient) (*TestRunner, *distributedExecutionBackend, *ManagedTest, context.CancelFunc) {
		t.Helper()
		leaseName := fmt.Sprintf("loss-evacuation/%d", execGen)
		source := &deadSourceEvacuationClient{evacuationFakeGeneratorClient: newEvacuationFakeGeneratorClient("gen-a")}
		backend := newDistributedExecutionBackend([]string{"gen-a", "gen-b"}, 750*time.Millisecond, func(_ context.Context, target string) (generatorClient, error) {
			if target != "gen-b" {
				return nil, fmt.Errorf("lost generator %q is unreachable", target)
			}
			return targetClient, nil
		})
		runCtx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		started := time.Now()
		test := &ManagedTest{
			ID:           id,
			Name:         "Evac SLA",
			Status:       "RUNNING",
			Duration:     time.Minute,
			StartedAt:    &started,
			executionCtx: runCtx,
			cancel:       cancel,
			Assignment:   &GeneratorAssignmentSettings{TolerateGeneratorLoss: true},
			Groups:       []TestGroup{{Name: "buyers", ScriptID: script.ID, ScriptName: script.Name, Protocol: "http", VUsers: 2, script: &scriptCopy}},
			distributedTestRuntime: distributedTestRuntime{
				remoteGroupShards:            map[string][]GeneratorShardSummary{"buyers": {{Group: "buyers", Target: "gen-a", VUsers: 2}}},
				remoteClientsByTarget:        map[string]generatorClient{"gen-a": source},
				remoteMetricsStreamsByTarget: make(map[string]*generatorrpc.MetricsStream),
				remoteMetricsBatchesByTarget: make(map[string]generatorrpc.MetricsBatch),
				remoteTargetStates:           map[string]string{"gen-a": "RUNNING"},
				remoteLifecycleCtx:           runCtx,
				remoteActivated:              true,
			},
			executionBackend: backend,
		}
		h := NewHub()
		go h.Run()
		t.Cleanup(h.Stop)
		tr := NewTestRunner(1, h, nil)
		tr.tests[test.ID] = test
		configureEvacuationExecutionLease(tr, test, execGen, leaseName, leaseTTL)
		leaseCtx, stopLeaseRenewal := context.WithCancel(context.Background())
		go func() {
			ticker := time.NewTicker(leaseTTL / 10)
			defer ticker.Stop()
			for {
				select {
				case <-leaseCtx.Done():
					return
				case <-ticker.C:
					tr.leadership.mu.Lock()
					tr.leadership.localLeaseDeadline = time.Now().Add(leaseTTL)
					tr.leadership.mu.Unlock()
				}
			}
		}()
		t.Cleanup(stopLeaseRenewal)
		return tr, backend, test, stopLeaseRenewal
	}

	trOld, backendOld, testOld, stopOld := makeEvacTest(t, "evac-tx-sla-old", 85, oldReplacementClient)
	_, oldErr := backendOld.evacuateGenerator(trOld, testOld, "gen-a", false, true)
	stopOld()
	if oldErr == nil || !strings.Contains(oldErr.Error(), dsl.FeatureTransactionSLAV1) {
		t.Fatalf("expected HA evacuation to reject generator lacking transaction_sla_v1, got: %v", oldErr)
	}
	trNew, backendNew, testNew, stopNew := makeEvacTest(t, "evac-tx-sla-new", 86, replacementClient)
	impacts, err := backendNew.evacuateGenerator(trNew, testNew, "gen-a", false, true)
	stopNew()
	if err != nil {
		t.Fatalf("expected HA evacuation onto generator with transaction_sla_v1 to succeed, got: %v", err)
	}
	if len(impacts) != 1 || len(impacts[0].ToShards) != 1 || impacts[0].ToShards[0].Target != "gen-b" {
		t.Fatalf("unexpected evacuation impacts: %+v", impacts)
	}

	// 3. GitHub Checks and CI archive evidence include TransactionResponseTimeSLAResults
	// even when GoalConfig is nil.
	ciResp := ciRunResponse{TestID: "ci-tx-sla", Status: "COMPLETE"}
	mergeCIRunArchiveEvidence(&ciResp, &ciValidatedArchiveEvidence{
		Manifest: &RunArchiveManifest{
			SLAEvaluated: true,
			SLABreached:  true,
			TransactionResponseTimeSLAResults: []TransactionResponseTimeSLAResult{
				{
					Group:                "G1",
					Transaction:          "Checkout",
					ThresholdMs:          500,
					ThresholdSource:      dsl.TransactionSLASourceScript,
					RequiredMetPct:       99,
					RequiredMetPctSource: dsl.TransactionSLASourceScript,
					EligibleSuccessCount: 100,
					MissedCount:          5,
					MetPct:               95,
					Status:               "fail",
				},
			},
		},
	})
	if len(ciResp.TransactionResponseTimeSLAResults) != 1 || !ciResp.SLABreached {
		t.Fatalf("mergeCIRunArchiveEvidence response = %+v", ciResp)
	}
	checkRows := ciGitHubCheckSLARows(&ManagedTest{ID: "ci-tx-sla", Status: "COMPLETE"}, ciResp)
	if len(checkRows) != 1 || !strings.Contains(checkRows[0].metric, "Checkout") || checkRows[0].result != "FAIL" {
		t.Fatalf("ciGitHubCheckSLARows = %+v", checkRows)
	}
	subTxResp := ciRunResponse{
		TestID: "ci-subtx",
		Status: "COMPLETE",
		TransactionResponseTimeSLAResults: []TransactionResponseTimeSLAResult{
			{Group: "G1", Transaction: "Checkout||Pay", ThresholdMs: 500, RequiredMetPct: 95, Status: "pass"},
		},
	}
	subRows := ciGitHubCheckSLARows(&ManagedTest{ID: "ci-subtx", Status: "COMPLETE"}, subTxResp)
	if len(subRows) != 1 || !strings.Contains(subRows[0].metric, `Checkout\|\|Pay`) {
		t.Fatalf("expected pipe-escaped sub-transaction name in GitHub check row, got %+v", subRows)
	}
	disabledOnlyTest := &ManagedTest{
		Groups: []TestGroup{{
			ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{
				Transactions: map[string]dsl.ResolvedTransactionSLAEntry{"OptOut": {Name: "OptOut", Disabled: true}},
			},
		}},
	}
	if managedTestHasTransactionResponseTimeSLA(disabledOnlyTest) {
		t.Fatal("disabled-only resolved policy must not report managedTestHasTransactionResponseTimeSLA=true")
	}
	disabledOnlyManifest := &RunArchiveManifest{
		Provenance: RunArchiveProvenance{Groups: disabledOnlyTest.Groups},
	}
	if got := archiveSLAState(disabledOnlyManifest); got != archiveSLANotConfigured {
		t.Fatalf("disabled-only archiveSLAState = %q, want %q", got, archiveSLANotConfigured)
	}
	if policies := effectiveTransactionResponseTimeSLAPolicies(disabledOnlyManifest); len(policies) != 0 {
		t.Fatalf("disabled-only effectiveTransactionResponseTimeSLAPolicies = %+v, want empty", policies)
	}

	// 4. Partial override rows ignore invalid unlisted transaction_sla values (consistent
	// with Execution Plan validation).
	partialIgnored, err := runner.CreateTest(CreateTestRequest{
		Name:     "Partial ignores unlisted SLA",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "G1",
				ScriptID: script.ID,
				VUsers:   1,
				RuntimeSettings: &RuntimeSettingsOverride{
					OverrideFields: []string{"transaction_sla.transactions.Checkout"},
					TransactionSLA: &dsl.TransactionSLAConfig{
						DefaultThresholdMs: float64Pointer(-100),
						Transactions: map[string]dsl.TransactionSLATarget{
							"Checkout": {Disabled: false},
							"Unlisted": {ThresholdMs: float64Pointer(-1)},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("partial row with invalid unlisted transaction_sla should ignore unlisted fields, got: %v", err)
	}
	if got := partialIgnored.Groups[0].ResolvedTransactionSLA.Transactions["Checkout"]; got.Disabled || got.ThresholdMs == nil || *got.ThresholdMs != 1500 {
		t.Fatalf("partialIgnored Checkout = %+v", got)
	}
}

func TestApplyScenarioRuntimeToGroupsTransactionSLA(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)

	sourceScript := httpScript("apply-sla-src", "SourceSLA")
	sourceScript.Config.TransactionSLA = &dsl.TransactionSLAConfig{
		DefaultThresholdMs:    float64Pointer(2000),
		DefaultRequiredMetPct: float64Pointer(98),
		Transactions: map[string]dsl.TransactionSLATarget{
			"Login": {ThresholdMs: float64Pointer(500), RequiredMetPct: float64Pointer(99)},
		},
	}
	targetScript := httpScript("apply-sla-dst", "TargetSLA")
	targetScript.Config.TransactionSLA = &dsl.TransactionSLAConfig{
		Transactions: map[string]dsl.TransactionSLATarget{
			"OldTarget": {ThresholdMs: float64Pointer(9000)},
		},
	}
	server.runner.StoreScript(sourceScript)
	server.runner.StoreScript(targetScript)

	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Apply SLA Scenario",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{
				Name:     "Source",
				ScriptID: sourceScript.ID,
				VUsers:   1,
				RuntimeSettings: &RuntimeSettingsOverride{
					OverrideFields: []string{"transaction_sla.transactions.Login"},
					TransactionSLA: &dsl.TransactionSLAConfig{
						Transactions: map[string]dsl.TransactionSLATarget{
							"Login": {ThresholdMs: float64Pointer(400)},
						},
					},
				},
			},
			{
				Name:     "Target",
				ScriptID: targetScript.ID,
				VUsers:   1,
				RuntimeSettings: &RuntimeSettingsOverride{
					OverrideFields: []string{"transaction_sla.transactions.StaleTx"},
					TransactionSLA: &dsl.TransactionSLAConfig{
						Transactions: map[string]dsl.TransactionSLATarget{
							"StaleTx": {ThresholdMs: float64Pointer(700)},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	resp, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{
		SourceGroup:  0,
		TargetGroups: []int{1},
		Fields:       []string{"transaction_sla"},
	})
	if err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups err=%v ok=%v", err, ok)
	}
	if resp.Applied != 1 {
		t.Fatalf("Applied = %d, want 1", resp.Applied)
	}
	targetRuntime := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if targetRuntime == nil || targetRuntime.TransactionSLA == nil {
		t.Fatalf("target RuntimeSettings.TransactionSLA = %+v, want populated copy", targetRuntime)
	}
	if targetRuntime.TransactionSLA.DefaultThresholdMs == nil || *targetRuntime.TransactionSLA.DefaultThresholdMs != 2000 {
		t.Fatalf("target DefaultThresholdMs = %v, want 2000", targetRuntime.TransactionSLA.DefaultThresholdMs)
	}
	if login := targetRuntime.TransactionSLA.Transactions["Login"]; login.ThresholdMs == nil || *login.ThresholdMs != 400 || login.RequiredMetPct == nil || *login.RequiredMetPct != 99 {
		t.Fatalf("target copied Login = %+v, want 400ms / 99%%", login)
	}
	if _, staleKept := targetRuntime.TransactionSLA.Transactions["StaleTx"]; staleKept {
		t.Fatalf("stale target SLA entry was not replaced: %+v", targetRuntime.TransactionSLA.Transactions)
	}
}
