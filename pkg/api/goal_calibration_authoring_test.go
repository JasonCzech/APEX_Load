package api

import (
	"encoding/json"
	"fmt"
	"github.com/jasonczech/apexload/pkg/storage"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func postGoalCalibration(t *testing.T, server *Server, scriptID, body string) (*httptest.ResponseRecorder, GoalCalibrationProbeResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/"+scriptID+"/calibrate-goal", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	var decoded GoalCalibrationProbeResponse
	if resp.Code == http.StatusOK {
		if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("decode %s: %v", resp.Body.String(), err)
		}
	}
	return resp, decoded
}

func TestCalibrateGoalScriptDryRunNamesHostsWithoutTraffic(t *testing.T) {
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name:     "Checkout",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://shop.example.test"},
		Actions:  []dsl.Action{{Name: "cart", Type: "GET", Method: "GET", Target: "/cart"}, {Name: "pay", Type: "POST", Method: "POST", Target: "https://pay.example.test/charge"}},
	})
	resp, got := postGoalCalibration(t, server, stored.ID, `{"group":"Checkout","peak_tps":100,"dry_run":true}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("dry run = %d %s", resp.Code, resp.Body.String())
	}
	if !got.DryRun || got.Receipt != nil || got.DeferredReason != "" {
		t.Fatalf("dry run response %+v, want a plan and no receipt", got)
	}
	if strings.Join(got.TargetHosts, ",") != "pay.example.test,shop.example.test" {
		t.Fatalf("target hosts = %v, want both hosts sorted", got.TargetHosts)
	}
	// Step 0 is the single warm-up iteration, at most step 1's longest.
	if len(got.Steps) != 3 || got.Steps[0].Step != 0 || got.Steps[0].TPS != 5 || got.Steps[0].Seconds != 10 ||
		got.Steps[1].TPS != 5 || got.Steps[2].TPS != 18 || got.Steps[1].Seconds < 4 || got.Steps[2].Seconds != 5 {
		t.Fatalf("steps = %+v, want a warm-up, then 5 TPS then 18 TPS, about 4 s and 5 s", got.Steps)
	}
}

func TestCalibrateGoalScriptRefusesBadRequestsAndDefersOpenWorkloads(t *testing.T) {
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name: "Open", Protocol: "http", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://shop.example.test", RunLogic: dsl.RunLogicConfig{WorkloadModel: "open"}, Pacing: dsl.PacingConfig{Type: "tps", TPS: 5}},
		Actions: []dsl.Action{{Name: "cart", Type: "GET", Method: "GET", Target: "/cart"}},
	})
	for _, body := range []string{`{"peak_tps":0}`, `{"peak_tps":-5}`, `{"peak_tps":2000000}`, `{"peak_tps":10,"max_vusers":-1}`} {
		if resp, _ := postGoalCalibration(t, server, stored.ID, body); resp.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", body, resp.Code)
		}
	}
	if resp, _ := postGoalCalibration(t, server, "missing-script", `{"peak_tps":10}`); resp.Code != http.StatusNotFound {
		t.Fatalf("missing script = %d, want 404", resp.Code)
	}
	// An open workload is deferred: the plan has no steps and the probe,
	// even with the plan's revision, sends nothing.
	resp, plan := postGoalCalibration(t, server, stored.ID, `{"peak_tps":10,"dry_run":true}`)
	if resp.Code != http.StatusOK || plan.DeferredReason == "" || len(plan.Steps) != 0 {
		t.Fatalf("open workload plan = %d %+v, want deferred", resp.Code, plan)
	}
	resp, got := postGoalCalibration(t, server, stored.ID, fmt.Sprintf(`{"peak_tps":10,"expected_content_revision":%q,"expected_target_hosts":[]}`, plan.ContentRevision))
	if resp.Code != http.StatusOK || got.DeferredReason == "" || got.Receipt != nil || len(got.Steps) != 0 {
		t.Fatalf("open workload = %d %+v, want deferred with no probe", resp.Code, got)
	}
}

func TestCalibrateGoalScriptProbesAndReturnsAReceipt(t *testing.T) {
	if testing.Short() {
		t.Skip("runs timed probe steps")
	}
	defer func(timing goalCalibrationTiming) { goalCalibrationAuthoringTiming = timing }(goalCalibrationAuthoringTiming)
	goalCalibrationAuthoringTiming = goalCalibrationTiming{Step1: time.Second, Step1Max: time.Second, Step2: time.Second}

	var hits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		time.Sleep(5 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "goal-calibration.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	server := NewServer(ServerConfig{Store: store})
	script := &dsl.Script{
		Name: "Local", Protocol: "http", Version: "1.0.0", ProjectID: storage.DefaultProjectID,
		Config:  dsl.ScriptConfig{BaseURL: target.URL},
		Actions: []dsl.Action{{Name: "cart", Type: "GET", Method: "GET", Target: "/cart"}},
	}
	script.Config.RunLogic.AutoTransactions = "per_action"
	first, err := server.runner.CreateScriptAuthoringDurable(script)
	if err != nil {
		t.Fatal(err)
	}

	// A probe needs the revision a dry run planned, and refuses a script
	// changed since: it sends traffic only to the hosts that plan listed.
	if resp, _ := postGoalCalibration(t, server, first.ID, `{"group":"Local","peak_tps":20}`); resp.Code != http.StatusBadRequest {
		t.Fatalf("probe without a planned revision = %d, want 400", resp.Code)
	}
	resp, stalePlan := postGoalCalibration(t, server, first.ID, `{"group":"Local","peak_tps":20,"dry_run":true}`)
	if resp.Code != http.StatusOK || stalePlan.ContentRevision == "" || stalePlan.ContentRevision != first.ContentRevision {
		t.Fatalf("plan = %d %+v, want the stored revision %q", resp.Code, stalePlan, first.ContentRevision)
	}
	revised := *first.Script
	revised.Actions = []dsl.Action{{Name: "cart", Type: "GET", Method: "GET", Target: "/basket"}}
	stored, _, err := server.runner.UpdateScriptAuthoringDurable(first.ID, &revised, scriptAuthoringPrecondition(first))
	if err != nil {
		t.Fatal(err)
	}
	if resp, _ := postGoalCalibration(t, server, stored.ID, fmt.Sprintf(`{"group":"Local","peak_tps":20,"expected_content_revision":%q,"expected_target_hosts":["127.0.0.1"]}`, stalePlan.ContentRevision)); resp.Code != http.StatusConflict {
		t.Fatalf("probe of a changed script = %d, want 409", resp.Code)
	}
	if resp, _ := postGoalCalibration(t, server, stored.ID, `{"group":"Local","peak_tps":20,"expected_content_revision":"","expected_target_hosts":["127.0.0.1"]}`); resp.Code != http.StatusConflict {
		t.Fatalf("probe with an empty revision = %d, want 409", resp.Code)
	}
	resp, plan := postGoalCalibration(t, server, stored.ID, `{"group":"Local","peak_tps":20,"dry_run":true}`)
	if resp.Code != http.StatusOK || plan.ContentRevision != stored.ContentRevision {
		t.Fatalf("replanned = %d %+v, want revision %q", resp.Code, plan, stored.ContentRevision)
	}
	if hits.Load() != 0 {
		t.Fatalf("refused probes sent %d requests", hits.Load())
	}
	// Hosts other than the ones the author confirmed are refused too.
	if resp, _ := postGoalCalibration(t, server, stored.ID, fmt.Sprintf(`{"group":"Local","peak_tps":20,"expected_content_revision":%q,"expected_target_hosts":["elsewhere.example.test"]}`, plan.ContentRevision)); resp.Code != http.StatusConflict {
		t.Fatalf("probe of unconfirmed hosts = %d, want 409", resp.Code)
	}
	probe := fmt.Sprintf(`{"group":"Local","peak_tps":20,"expected_content_revision":%q,"expected_target_hosts":["127.0.0.1"]}`, plan.ContentRevision)

	// A full controller refuses with Retry-After instead of queueing.
	for range cap(goalCalibrationAuthoringSlots) {
		goalCalibrationAuthoringSlots <- struct{}{}
	}
	resp, _ = postGoalCalibration(t, server, stored.ID, probe)
	for range cap(goalCalibrationAuthoringSlots) {
		<-goalCalibrationAuthoringSlots
	}
	if resp.Code != http.StatusServiceUnavailable || resp.Header().Get("Retry-After") == "" {
		t.Fatalf("full controller = %d (Retry-After %q), want 503 with Retry-After", resp.Code, resp.Header().Get("Retry-After"))
	}
	if hits.Load() != 0 {
		t.Fatalf("a refused probe sent %d requests", hits.Load())
	}

	resp, got := postGoalCalibration(t, server, stored.ID, probe)
	if resp.Code != http.StatusOK || got.Receipt == nil {
		t.Fatalf("probe = %d %s, want a receipt", resp.Code, resp.Body.String())
	}
	receipt := got.Receipt
	if receipt.Deferred || receipt.Group != "Local" || receipt.PeakTPS != 20 || !(receipt.TransactionsPerIter > 0) || receipt.CalibratedCycleMs <= 0 {
		t.Fatalf("receipt = %+v, want a calibrated Local receipt for 20 TPS", receipt)
	}
	if hits.Load() == 0 {
		t.Fatal("the probe sent no traffic")
	}
	if receipt.ScriptFingerprint != goalCalibrationScriptFingerprint(stored.Script) {
		t.Fatal("a worksheet receipt must carry the library script's fingerprint")
	}
}
