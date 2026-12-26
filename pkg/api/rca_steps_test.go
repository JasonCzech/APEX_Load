package api

import (
	"fmt"
	"maps"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestRCAStepsAccountForTheSlowedTransaction(t *testing.T) {
	assessment := rcaCheckoutAssessment(t, 460)
	var symptom *rca.Anomaly
	for i, a := range assessment.Anomalies {
		if a.Series == "transaction/Checkout/p95_ms" {
			symptom = &assessment.Anomalies[i]
		}
	}
	if symptom == nil || len(symptom.Contributions) == 0 {
		t.Fatalf("%+v\n%+v", assessment.Anomalies, assessment.Limitations)
	}
	// The payment took all of the 400 ms.
	if top := symptom.Contributions[0]; top.Action != "POST /pay" || top.Node != rca.ActionNodeID("POST /pay") || math.Abs(top.SharePct-100) > 5 || math.Abs(top.DeltaMs-400) > 20 {
		t.Fatalf("%+v", symptom.Contributions)
	}
	// Its own series is detail: it changed, and is no hypothesis's symptom.
	detail := ""
	for _, a := range assessment.Anomalies {
		if a.Series == "action/POST /pay/p95_ms" {
			detail = a.ID
		}
	}
	if detail == "" {
		t.Fatalf("the slow step's series was not judged: %+v", assessment.Anomalies)
	}
	for _, h := range assessment.Hypotheses {
		for _, id := range h.Symptoms {
			if id == detail {
				t.Fatalf("detail as a symptom: %+v", h)
			}
		}
	}
	for _, code := range []string{rca.LimitationStepsCut, rca.LimitationStepsUnnamed, limitationActionDetailCut} {
		if rcaLimitation(assessment, code) {
			t.Fatalf("%s: %+v", code, assessment.Limitations)
		}
	}
}

func TestRCAStepsAgainstTheBaselineRun(t *testing.T) {
	server, store := baselineTestServer(t)
	steady := func(pay float64) []checkoutStep {
		steps := checkoutSteps(0)
		steps[1].ms = func(i int) float64 { return pay + float64(i%7) }
		return steps
	}
	checkoutArchiveFixture(t, server, store, "rca-run", steady(460))
	checkoutArchiveFixture(t, server, store, "rca-baseline", steady(60))
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	assessment := completedRCAAssessment(t, server, "rca-run", map[string]any{"baseline_test_id": "rca-baseline"})
	for _, a := range assessment.Anomalies {
		if a.Series == "transaction/Checkout/p95_ms" && a.Scope == rca.ScopeLoad && len(a.Contributions) > 0 {
			if top := a.Contributions[0]; top.Action != "POST /pay" || top.Basis != rca.ContributionBaselineRun || math.Abs(top.SharePct-100) > 5 {
				t.Fatalf("%+v", a.Contributions)
			}
			return
		}
	}
	t.Fatalf("%+v\n%+v", assessment.Anomalies, assessment.Limitations)
}

func stepRow(transaction, action string, ms float64) *TransactionEvent {
	tx := &TransactionEvent{Timestamp: exemplarFixtureStart.Add(5 * time.Second), Population: "action", ActionName: action, SourceTransaction: transaction, DependencyType: "http", DurationMs: ms, Success: true}
	if action == "" {
		tx.Population, tx.ActionName, tx.SourceTransaction, tx.BusinessTransaction = "transaction", transaction, "", true
	}
	return tx
}

func TestRCAStepCollectorCountsByTransaction(t *testing.T) {
	manifest := &RunArchiveManifest{Provenance: RunArchiveProvenance{Groups: []TestGroup{{ScriptName: "Shop script"}}}}
	c := newStepCollector(manifest, dependencyTestWindows(2))
	background := stepRow("Checkout", "GET /beacon", 900)
	background.ProtocolEvidence = map[string]any{"background_request": true}
	failed := stepRow("Browse", "GET /cart", 30)
	failed.Success = false
	for _, tx := range []*TransactionEvent{
		stepRow("Checkout", "", 100), stepRow("Checkout", "GET /cart", 40), failed, background,
		// The engine's own per-iteration transaction is not an authored one.
		stepRow("Shop script", "", 500),
		stepRow("", "GET /health", 5),
	} {
		c.add(tx)
	}
	got := map[string]rca.StepCell{}
	for _, s := range c.evidence().Series {
		got[s.Transaction+">"+s.Action] = s.Cells[0]
	}
	want := map[string]rca.StepCell{"Checkout>": {Count: 1, SumMs: 100}, "Checkout>GET /cart": {Count: 1, SumMs: 40}, "Browse>GET /cart": {Count: 1, Errors: 1, SumMs: 30}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// A run with only automatic transactions gives no steps.
	c = newStepCollector(manifest, dependencyTestWindows(2))
	c.add(stepRow("Shop script", "", 500))
	c.add(stepRow("", "GET /cart", 40))
	if c.evidence() != nil {
		t.Fatalf("%+v", c.evidence())
	}
	// Unless requests name it: an authored transaction can share its
	// script's name.
	c.add(stepRow("Shop script", "GET /cart", 40))
	if e := c.evidence(); e == nil || len(e.Series) != 2 {
		t.Fatalf("%+v", e)
	}
}

func TestRCAStepCollectorBounds(t *testing.T) {
	c := newStepCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	c.add(stepRow("Checkout", "", 100))
	c.add(stepRow("Checkout", "", 100))
	for i := 0; i < rca.MaxStepPairs+10; i++ {
		c.add(stepRow("Checkout", fmt.Sprintf("step-%05d", i), 1))
	}
	e := c.evidence()
	if len(e.Series) != rca.MaxStepPairs || len(e.Dropped) != 11 || e.Dropped[0].Transaction != "Checkout" || e.Dropped[0].Action == "" || e.Series[0].Action != "" {
		t.Fatalf("%d series, %d dropped, first %+v", len(e.Series), len(e.Dropped), e.Series[0])
	}
	if detail := c.detailActions(); len(detail) != maxDetailActions {
		t.Fatalf("%d detail actions", len(detail))
	}
	previous := maxStepCells
	maxStepCells = 40
	defer func() { maxStepCells = previous }()
	c = newStepCollector(&RunArchiveManifest{}, dependencyTestWindows(2))
	for i := 0; i < 100; i++ {
		c.add(stepRow("Checkout", fmt.Sprintf("step-%05d", i), 1))
	}
	if c.cells > maxStepCells || len(c.evidence().Dropped) == 0 {
		t.Fatalf("%d cells, %d dropped", c.cells, len(c.evidence().Dropped))
	}
}

func TestRCAContributionsAreTrimmedBeforeAnomalies(t *testing.T) {
	assessment := &rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion}
	for i := 0; i < 60; i++ {
		a := rca.Anomaly{ID: fmt.Sprintf("a-%04d", i), Series: "transaction/x/p95_ms", PeakZ: 5}
		for j := 0; j < 10; j++ {
			a.Contributions = append(a.Contributions, rca.Contribution{Action: strings.Repeat("s", 600), Node: "action:s", DeltaMs: float64(j), SharePct: float64(j)})
		}
		assessment.Anomalies = append(assessment.Anomalies, a)
	}
	assessment.Anomalies[0].Contributions[0].SharePct = 95
	bundle := boundRCABundle(RCABundle{Assessment: *assessment})
	kept := 0
	for _, a := range bundle.Assessment.Anomalies {
		kept += len(a.Contributions)
	}
	if len(bundle.Assessment.Anomalies) != 60 || kept == 0 || kept >= 600 || bundle.Assessment.Anomalies[0].Contributions[0].SharePct != 95 {
		t.Fatalf("%d anomalies, %d contributions", len(bundle.Assessment.Anomalies), kept)
	}
	if len(assessment.Anomalies[1].Contributions) != 10 {
		t.Fatal("the bundle's trim changed the stored assessment")
	}
}

func TestRCAStepCollectorNamesTheLoadGroups(t *testing.T) {
	c := newStepCollector(&RunArchiveManifest{}, nil)
	for _, row := range []TransactionEvent{
		{ActionName: "checkout", BusinessTransaction: true, Group: "shop"},
		{ActionName: "checkout", BusinessTransaction: true, Group: "api"},
		{ActionName: "search", BusinessTransaction: true, Group: "shop"},
		{ActionName: "login", BusinessTransaction: true},
		{ActionName: "login", BusinessTransaction: true, Group: "shop"},
		{ActionName: "GET /", DependencyType: "http", Group: "api"},
	} {
		c.add(&row)
	}
	want := map[string][]string{"transaction/checkout": {"api", "shop"}, "transaction/search": {"shop"}, "action/GET /": {"api"}}
	// A streamed protocol's series say child: or aggregate: before the name.
	for name, groups := range maps.Clone(want) {
		dimension, row, _ := strings.Cut(name, "/")
		want[dimension+"/child:"+row], want[dimension+"/aggregate:"+row] = groups, groups
	}
	if got := c.loadGroups(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}
