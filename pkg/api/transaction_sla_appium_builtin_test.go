package api

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// appiumBuiltinTestScript is a synthetic Appium observer with per-step
// transactions and no SLA settings of any kind.
func appiumBuiltinTestScript(id string) *dsl.Script {
	return &dsl.Script{
		ID: id, Name: "Device observer", Version: "1.0", Protocol: "appium",
		Config: dsl.ScriptConfig{
			Appium: dsl.AppiumConfig{
				ServerURL:    "http://127.0.0.1:4723",
				Capabilities: map[string]any{"platformName": "Android", "appium:appPackage": "com.example.shop"},
			},
			RunLogic: dsl.RunLogicConfig{AutoTransactions: "per_action"},
		},
		Actions: []dsl.Action{
			{Name: "Open cart", Type: "appium_tap", Target: "~cart"},
			{Name: "Checkout", Type: "appium_tap", Target: "~checkout"},
		},
	}
}

func createAppiumBuiltinTest(t *testing.T, mutate func(*dsl.Script)) *ManagedTest {
	t.Helper()
	runner := NewTestRunner(10, NewHub(), nil)
	script := appiumBuiltinTestScript("appium-builtin-script")
	if mutate != nil {
		mutate(script)
	}
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	test, err := runner.CreateTest(CreateTestRequest{
		Name:     "Appium built-in",
		Duration: "1m",
		Groups:   []CreateGroupEntry{{Name: "Device", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return test
}

func TestStoredPolicyIncludesAppiumBuiltin(t *testing.T) {
	test := createAppiumBuiltinTest(t, nil)
	group := test.Groups[0]
	policy := group.ResolvedTransactionSLA
	if policy == nil || !policy.TransitionsOnly || policy.DefaultThresholdMs == nil || *policy.DefaultThresholdMs != dsl.BuiltinDeviceTransitionThresholdMs ||
		policy.DefaultThresholdSource != dsl.TransactionSLASourceBuiltin {
		t.Fatalf("stored policy = %+v, want the 2000 ms device-transition built-in", policy)
	}
	// The stored policy is the one the shared resolver gives the script.
	want := dsl.ResolveScriptTransactionSLAPolicy(group.script, nil, dsl.TransactionSLALayer{}, dsl.TransactionSLALayer{}, nil, nil)
	if !reflect.DeepEqual(*policy, want) {
		t.Fatalf("stored %+v, resolver %+v", *policy, want)
	}
	// The shipped copy carries no target and the generator gets no scalar:
	// both would judge every row against it.
	if group.script.Config.TransactionSLA != nil {
		t.Fatalf("shipped script config = %+v", group.script.Config.TransactionSLA)
	}
	if threshold, ok := effectiveTransactionResponseTimeSLAForTestGroup(test, "Device"); ok || threshold != 0 {
		t.Fatalf("generator scalar = %v (%v)", threshold, ok)
	}
	if got, ok := transactionSLAPolicyForTestGroup(test, "Device"); !ok || !got.TransitionsOnly {
		t.Fatalf("live policy = %+v (%v)", got, ok)
	}
	// A finished built-in run that started waits on its archive for the
	// SLA answer.
	started := time.Now()
	test.StartedAt = &started
	if !managedTestHasTransactionResponseTimeSLA(test) {
		t.Fatal("a built-in-only test does not wait on its archive for an SLA answer")
	}

	// An authored default replaces it everywhere.
	authored := createAppiumBuiltinTest(t, func(script *dsl.Script) {
		script.Config.TransactionSLA = &dsl.TransactionSLAConfig{DefaultThresholdMs: float64Pointer(3000)}
	})
	if got := authored.Groups[0].ResolvedTransactionSLA; got == nil || got.TransitionsOnly || *got.DefaultThresholdMs != 3000 || got.DefaultThresholdSource != dsl.TransactionSLASourceScriptDefault {
		t.Fatalf("authored policy = %+v", got)
	}
	if threshold, ok := effectiveTransactionResponseTimeSLAForTestGroup(authored, "Device"); !ok || threshold != 3000 {
		t.Fatalf("authored generator scalar = %v (%v)", threshold, ok)
	}
}

type slaCounts struct{ total, eligible, excluded, missed int64 }

func countDecisions(judge *dsl.TransactionSLAJudge, events []TransactionEvent) map[string]slaCounts {
	out := make(map[string]slaCounts)
	for _, event := range events {
		decision := judge.JudgeSample(event.BusinessTransaction, event.ActionName, event.Success, event.DurationMs, event.PropertyDimensions)
		counts := out[decision.Transaction]
		switch decision.Judgement {
		case dsl.TransactionSLAExcludedError:
			counts.excluded++
		case dsl.TransactionSLAMet:
			counts.eligible++
		case dsl.TransactionSLAMissed:
			counts.eligible++
			counts.missed++
		default:
			continue
		}
		counts.total++
		out[decision.Transaction] = counts
	}
	return out
}

func TestLiveAndArchiveJudgesAgreeOnAppiumBuiltin(t *testing.T) {
	test := createAppiumBuiltinTest(t, nil)
	group := test.Groups[0]
	transition := map[string]string{protocol.DeviceTransitionDimension: "true"}
	events := []TransactionEvent{
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 1200, PropertyDimensions: transition},
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 2600, PropertyDimensions: transition},
		{Group: "Device", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: 900, PropertyDimensions: transition},
		{Group: "Device", ActionName: "Checkout", BusinessTransaction: true, Success: false, DurationMs: 30000, PropertyDimensions: transition},
		// A step that never settled and the iteration are not judged.
		{Group: "Device", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: 9000},
		{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 15000},
		// A plain action row is not a transaction.
		{Group: "Device", ActionName: "Open cart", Success: true, DurationMs: 2600, PropertyDimensions: transition},
	}
	want := map[string]slaCounts{
		"Open cart": {total: 2, eligible: 2, missed: 1},
		"Checkout":  {total: 2, eligible: 1, excluded: 1},
	}

	// Live: the engine (single and multi-group) and the generator build
	// their judges from the shipped script and the scalar the controller
	// sends, all through dsl.NewTransactionSLAJudgeForScript.
	generatorScalar, _ := effectiveTransactionResponseTimeSLAForTestGroup(test, "Device")
	for name, judge := range map[string]*dsl.TransactionSLAJudge{
		"engine":    dsl.NewTransactionSLAJudgeForScript(group.script, 0),
		"group":     dsl.NewTransactionSLAJudgeForScript(group.script, 0),
		"generator": dsl.NewTransactionSLAJudgeForScript(group.script, generatorScalar),
		"stored":    dsl.NewTransactionSLAJudgeFromResolved(*group.ResolvedTransactionSLA, 0),
	} {
		if got := countDecisions(judge, events); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s judge counts = %+v, want %+v", name, got, want)
		}
	}

	// The controller accepts the generator's rows only when their target is
	// the stored policy's for that transaction.
	policy, ok := transactionSLAPolicyForTestGroup(test, "Device")
	if !ok {
		t.Fatal("no live policy")
	}
	for _, name := range []string{"Open cart", "Checkout"} {
		if threshold, pct, source, _, active := policy.Lookup(name); !active || threshold != 2000 || pct != 95 || source != dsl.TransactionSLASourceBuiltin {
			t.Fatalf("%s lookup = %v %v %q %v", name, threshold, pct, source, active)
		}
	}

	// Archive: the verdict pass over the same rows.
	root := t.TempDir()
	writeTxJSONL(t, filepath.Join(root, "tx.jsonl"), events)
	manifest := RunArchiveManifest{TransactionsFile: "tx.jsonl", Provenance: RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)}}
	if err := applyTransactionResponseTimeSLAs(root, &manifest); err != nil {
		t.Fatal(err)
	}
	got := make(map[string]slaCounts)
	var statuses []string
	for _, row := range manifest.TransactionResponseTimeSLAResults {
		got[row.Transaction] = slaCounts{total: row.TotalCount, eligible: row.EligibleSuccessCount, excluded: row.ExcludedErrorCount, missed: row.MissedCount}
		statuses = append(statuses, row.Transaction+"="+row.Status+"/"+row.ThresholdSource)
		if row.ThresholdMs != 2000 {
			t.Fatalf("archive row %+v", row)
		}
	}
	sort.Strings(statuses)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("archive counts = %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(statuses, []string{"Checkout=pass/builtin", "Open cart=fail/builtin"}) || !manifest.SLABreached || !manifest.SLAEvaluated {
		t.Fatalf("archive statuses = %v breached=%v evaluated=%v", statuses, manifest.SLABreached, manifest.SLAEvaluated)
	}

	// With no transition at all (an existing script with only its
	// iteration), the built-in adds no row and leaves the verdict alone.
	writeTxJSONL(t, filepath.Join(root, "iterations.jsonl"), events[5:6])
	quiet := RunArchiveManifest{TransactionsFile: "iterations.jsonl", SLAEvaluated: true, Provenance: RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)}}
	if err := applyTransactionResponseTimeSLAs(root, &quiet); err != nil {
		t.Fatal(err)
	}
	if len(quiet.TransactionResponseTimeSLAResults) != 0 || !quiet.SLAEvaluated || quiet.SLABreached {
		t.Fatalf("iteration-only archive = %+v evaluated=%v breached=%v", quiet.TransactionResponseTimeSLAResults, quiet.SLAEvaluated, quiet.SLABreached)
	}
	test.remoteTransactionResponseTimeSLA = nil
	if rows := remoteTransactionResponseTimeSLAResults(test); len(rows) != 0 {
		t.Fatalf("unobserved built-in live rows = %+v", rows)
	}
}

type slaRowCounts struct {
	thresholdMs, requiredMetPct       float64
	total, eligible, excluded, missed int64
}

// The same rows give the same per-transaction met/total in the engine's
// live snapshot (which is also what a generator streams), in the
// controller's acceptance of a generator's rows, and in the archive pass,
// for a policy mixing the built-in with an authored per-transaction target,
// an inherited target with an authored pass share, and a disabled entry.
func TestLiveAndArchiveAgreeOnMixedAppiumPolicy(t *testing.T) {
	test := createAppiumBuiltinTest(t, func(script *dsl.Script) {
		script.Config.TransactionSLA = &dsl.TransactionSLAConfig{Transactions: map[string]dsl.TransactionSLATarget{
			"Checkout":  {ThresholdMs: float64Pointer(3000)},
			"Open cart": {RequiredMetPct: float64Pointer(50)},
			"Scroll":    {Disabled: true},
		}}
	})
	group := test.Groups[0]
	if group.ResolvedTransactionSLA == nil || !group.ResolvedTransactionSLA.TransitionsOnly {
		t.Fatalf("stored policy = %+v", group.ResolvedTransactionSLA)
	}
	single := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	several := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionMultiple}
	type row struct {
		name string
		ok   bool
		ms   float64
		dims map[string]string
		txn  bool
	}
	rows := []row{
		{"Open cart", true, 1200, single, true},
		{"Open cart", true, 2600, single, true},
		{"Open cart", true, 1900, single, true},
		// The authored target judges every Checkout row, transition or not.
		{"Checkout", true, 2500, single, true},
		{"Checkout", true, 3500, nil, true},
		{"Checkout", true, 1000, several, true},
		{"Scroll", true, 5000, single, true},
		{"Search", true, 800, single, true},
		{"Search", false, 30000, single, true},
		{"Search", true, 500, several, true},
		{"Device observer", true, 15000, nil, true},
		{"Open cart", true, 9000, single, false},
	}
	want := map[string]slaRowCounts{
		"Open cart": {thresholdMs: 2000, requiredMetPct: 50, total: 3, eligible: 3, missed: 1},
		"Checkout":  {thresholdMs: 3000, requiredMetPct: 95, total: 3, eligible: 3, missed: 1},
		"Search":    {thresholdMs: 2000, requiredMetPct: 95, total: 2, eligible: 1, excluded: 1},
	}

	// Engine: the judge a group (or a generator's engine) builds from the
	// shipped script and the scalar the controller sends.
	scalar, _ := effectiveTransactionResponseTimeSLAForTestGroup(test, "Device")
	collector := engine.NewMetricsCollector(100)
	collector.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"Device": dsl.NewTransactionSLAJudgeForScript(group.script, scalar)})
	collector.Start(time.Hour)
	events := make([]TransactionEvent, 0, len(rows))
	for _, r := range rows {
		collector.Record(&protocol.Result{Group: "Device", ActionName: r.name, BusinessTransaction: r.txn, Success: r.ok,
			Duration: time.Duration(r.ms) * time.Millisecond, PropertyDimensions: r.dims})
		events = append(events, TransactionEvent{Group: "Device", ActionName: r.name, BusinessTransaction: r.txn, Success: r.ok, DurationMs: r.ms, PropertyDimensions: r.dims})
	}
	collector.Stop()
	snapshot, ok := collector.LatestSnapshot()
	if !ok {
		t.Fatal("no engine snapshot")
	}
	engineCounts := map[string]slaRowCounts{}
	remoteRows := make([]generatorrpc.TransactionResponseTimeSLACompliance, 0, len(snapshot.TransactionResponseTimeSLA))
	for _, r := range snapshot.TransactionResponseTimeSLA {
		engineCounts[r.Transaction] = slaRowCounts{r.ThresholdMs, r.RequiredMetPct, r.TotalCount, r.EligibleSuccessCount, r.ExcludedErrorCount, r.MissedCount}
		remoteRows = append(remoteRows, generatorrpc.TransactionResponseTimeSLACompliance{Group: r.Group, Transaction: r.Transaction, ThresholdMs: r.ThresholdMs,
			RequiredMetPct: r.RequiredMetPct, TotalCount: r.TotalCount, EligibleSuccessCount: r.EligibleSuccessCount, ExcludedErrorCount: r.ExcludedErrorCount, MissedCount: r.MissedCount})
	}
	if !reflect.DeepEqual(engineCounts, want) {
		t.Fatalf("engine rows = %+v, want %+v", engineCounts, want)
	}

	// Controller: accepts a generator's rows only where each target is the
	// stored policy's for that transaction (ToScriptConfig -> generator ->
	// Lookup round trip).
	test.remoteMetricsBatchesByTarget = map[string]generatorrpc.MetricsBatch{"generator-a": {TransactionResponseTimeSLA: remoteRows}}
	rebuildRemoteTransactionResponseTimeSLA(test)
	controllerCounts := map[string]slaRowCounts{}
	for _, r := range remoteTransactionResponseTimeSLAResults(test) {
		controllerCounts[r.Transaction] = slaRowCounts{r.ThresholdMs, r.RequiredMetPct, r.TotalCount, r.EligibleSuccessCount, r.ExcludedErrorCount, r.MissedCount}
	}
	if !reflect.DeepEqual(controllerCounts, want) {
		t.Fatalf("controller rows = %+v, want %+v", controllerCounts, want)
	}

	// Archive: the verdict pass over the same rows.
	root := t.TempDir()
	writeTxJSONL(t, filepath.Join(root, "tx.jsonl"), events)
	manifest := RunArchiveManifest{TransactionsFile: "tx.jsonl", Provenance: RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)}}
	if err := applyTransactionResponseTimeSLAs(root, &manifest); err != nil {
		t.Fatal(err)
	}
	archiveCounts := map[string]slaRowCounts{}
	for _, r := range manifest.TransactionResponseTimeSLAResults {
		archiveCounts[r.Transaction] = slaRowCounts{r.ThresholdMs, r.RequiredMetPct, r.TotalCount, r.EligibleSuccessCount, r.ExcludedErrorCount, r.MissedCount}
	}
	if !reflect.DeepEqual(archiveCounts, want) {
		t.Fatalf("archive rows = %+v, want %+v", archiveCounts, want)
	}
}

// An Appium run the built-in judged nothing for (only its iteration) was
// given no acceptance criterion: its verdict is "Not assessed", its windows
// report no SLA, and a finished run does not wait on its archive.
func TestAppiumRunWithoutTransitionsIsNotAssessed(t *testing.T) {
	test := createAppiumBuiltinTest(t, nil)
	root := t.TempDir()
	writeTxJSONL(t, filepath.Join(root, "tx.jsonl"), []TransactionEvent{
		{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 15000},
	})
	manifest := &RunArchiveManifest{TransactionsFile: "tx.jsonl", SLAEvaluated: true, TerminationReason: "workload_completed",
		Provenance: RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)}}
	if err := applyTransactionResponseTimeSLAs(root, manifest); err != nil {
		t.Fatal(err)
	}
	report := &RunArchiveReport{Manifest: manifest, Completeness: RunArchiveCompletenessScore{Status: "complete", ScorePct: 100},
		ByAction: map[string]RunArchiveActionStats{"Device observer": {Transactions: 1, P95Ms: 15000}}}
	if got := deriveReportVerdict(report); got.Status != reportVerdictNotAssessed {
		t.Fatalf("verdict = %+v, want %s", got, reportVerdictNotAssessed)
	}
	eligible, missed := int64(0), int64(0)
	summaries := stripUnjudgedBuiltinSLAFromSummariesWithManifest(manifest, []IntervalSummaryRecord{{SLAEligible: &eligible, SLAMissed: &missed,
		Transactions: map[string]*IntervalTransactionMetrics{"Device observer": {Name: "Device observer", SLAEligible: &eligible, SLAMissed: &missed}}}})
	if summaries[0].SLAEligible != nil || summaries[0].SLAMissed != nil || summaries[0].Transactions["Device observer"].SLAEligible != nil {
		t.Fatalf("window SLA counts = %+v", summaries[0])
	}

	// Once the built-in judged a transition, the run has a criterion, and
	// its windows keep their counts.
	writeTxJSONL(t, filepath.Join(root, "judged.jsonl"), []TransactionEvent{
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 900,
			PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}},
	})
	judged := &RunArchiveManifest{TransactionsFile: "judged.jsonl", SLAEvaluated: true, TerminationReason: "workload_completed",
		Provenance: RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)}}
	if err := applyTransactionResponseTimeSLAs(root, judged); err != nil {
		t.Fatal(err)
	}
	if !manifestHasTransactionResponseTimeSLACriteria(judged) || archiveSLAOnlyUnjudgedBuiltin(judged) {
		t.Fatalf("judged built-in is not a criterion: %+v", judged.TransactionResponseTimeSLAResults)
	}
	// An authored target beside the built-in is a criterion before judging.
	authored := createAppiumBuiltinTest(t, func(script *dsl.Script) {
		script.Config.TransactionSLA = &dsl.TransactionSLAConfig{Transactions: map[string]dsl.TransactionSLATarget{"Launch": {ThresholdMs: float64Pointer(8000)}}}
	})
	if !managedTestHasTransactionResponseTimeSLA(authored) {
		t.Fatal("an authored per-transaction target beside the built-in is not a criterion")
	}

	// A finished built-in run waits on its archive whatever its live data
	// say: a reload can drop the live rows of transitions it judged and
	// failed (an oversized terminal summary keeps only scalars, and those
	// are the last window's), which must not read as "no criteria".
	test.Status = "COMPLETE"
	startedAt := time.Now()
	test.StartedAt = &startedAt
	live := &LiveMetrics{SLAEligible: &eligible, SLAMissed: &missed,
		TransactionResponseTimeSLA: []TransactionResponseTimeSLAResult{{Group: "Device", Transaction: "Open cart", ThresholdMs: 2000, TotalCount: 3, EligibleSuccessCount: 3, MissedCount: 3}}}
	reloaded := (&terminalRunSummaryPoint{Metrics: live}).scalarOnly().Metrics
	if len(reloaded.TransactionResponseTimeSLA) != 0 {
		t.Fatal("scalar-only summary kept the rows; the reload case is not exercised")
	}
	for name, metrics := range map[string]*LiveMetrics{"intact": live, "reloaded": reloaded, "none": nil} {
		test.LiveMetrics = metrics
		if criteria := terminalSLACriteriaForTest(test); !criteria.transaction || !criteria.transactionFail {
			t.Fatalf("%s live data: built-in run does not wait on its archive: %+v", name, criteria)
		}
	}
	// Once the archive lands with nothing judged, it answers no criteria
	// (the verdict above), not "incomplete".
	if monitoringAcceptanceIncomplete(manifest) {
		t.Fatal("archive of a built-in run with nothing judged is incomplete")
	}
}

// A stored test that predates the built-in (no stored policy) gets the
// policy creation gives it now when it is restored before it starts.
func TestStoredAppiumTestAdoptsBuiltinBeforeStart(t *testing.T) {
	test := createAppiumBuiltinTest(t, nil)
	test.Groups[0].ResolvedTransactionSLA = nil
	adoptDeviceTransitionSLABuiltinForStoredTest(test)
	if got := test.Groups[0].ResolvedTransactionSLA; got == nil || !got.TransitionsOnly || *got.DefaultThresholdMs != dsl.BuiltinDeviceTransitionThresholdMs {
		t.Fatalf("restored policy = %+v", got)
	}
	started := createAppiumBuiltinTest(t, nil)
	started.Groups[0].ResolvedTransactionSLA = nil
	now := time.Now()
	started.StartedAt = &now
	adoptDeviceTransitionSLABuiltinForStoredTest(started)
	if started.Groups[0].ResolvedTransactionSLA != nil {
		t.Fatal("a started test's stored policy changed")
	}

	// A test stored before the built-in with per-transaction targets and no
	// default kept a policy naming only those; restored before it starts it
	// gets the policy a fresh creation gives it, and so the feature gate.
	authoredSLA := &dsl.TransactionSLAConfig{Transactions: map[string]dsl.TransactionSLATarget{
		"Launch":    {ThresholdMs: float64Pointer(8000)},
		"Open cart": {RequiredMetPct: float64Pointer(80)},
		"Scroll":    {Disabled: true},
	}}
	named := createAppiumBuiltinTest(t, func(script *dsl.Script) { script.Config.TransactionSLA = authoredSLA })
	fresh := *named.Groups[0].ResolvedTransactionSLA
	legacy := dsl.ResolveTransactionSLAPolicy(authoredSLA, dsl.TransactionSLALayer{}, dsl.TransactionSLALayer{}, nil, nil)
	if legacy.TransitionsOnly || legacy.DefaultThresholdMs != nil {
		t.Fatalf("pre-built-in policy = %+v", legacy)
	}
	named.Groups[0].ResolvedTransactionSLA = &legacy
	if containsRuntimeFeature(groupRequiredRuntimeFeature(named.Groups[0]), dsl.FeatureDeviceTransitionSLAV1) {
		t.Fatal("pre-built-in policy already requires the feature")
	}
	adoptDeviceTransitionSLABuiltinForStoredTest(named)
	if got := named.Groups[0].ResolvedTransactionSLA; got == nil || !reflect.DeepEqual(*got, fresh) {
		t.Fatalf("adopted policy = %+v, want the fresh %+v", got, fresh)
	}
	if legacy.TransitionsOnly || legacy.Transactions["Open cart"].ThresholdMs != nil {
		t.Fatal("adoption mutated the stored policy it read")
	}
	if !containsRuntimeFeature(groupRequiredRuntimeFeature(named.Groups[0]), dsl.FeatureDeviceTransitionSLAV1) {
		t.Fatal("adopted policy does not require the feature")
	}
}

// Placement and evacuation require the generator feature of the built-in
// only for a group judged by it.
func TestAppiumBuiltinRequiresDeviceTransitionSLAFeature(t *testing.T) {
	test := createAppiumBuiltinTest(t, nil)
	if got := groupRequiredRuntimeFeature(test.Groups[0]); !containsRuntimeFeature(got, dsl.FeatureDeviceTransitionSLAV1) {
		t.Fatalf("required features = %q", got)
	}
	authored := createAppiumBuiltinTest(t, func(script *dsl.Script) {
		script.Config.TransactionSLA = &dsl.TransactionSLAConfig{DefaultThresholdMs: float64Pointer(3000)}
	})
	if got := groupRequiredRuntimeFeature(authored.Groups[0]); containsRuntimeFeature(got, dsl.FeatureDeviceTransitionSLAV1) {
		t.Fatalf("authored default still requires the built-in feature: %q", got)
	}
}

func containsRuntimeFeature(required, feature string) bool {
	for _, part := range strings.Split(required, "+") {
		if part == feature {
			return true
		}
	}
	return false
}

// writeMixedSLAArchive writes an archive of an Appium group judged only by
// the built-in ("Device") beside a group with an authored 500 ms default
// ("Web"); every window carries the live judges' 0/0 SLA counts.
func writeMixedSLAArchive(t *testing.T, device []TransactionEvent) *storage.RunArchiveRecord {
	t.Helper()
	return writeAppiumSLAArchive(t, nil, true, device)
}

func writeAppiumSLAArchive(t *testing.T, mutate func(*dsl.Script), withWeb bool, device []TransactionEvent) *storage.RunArchiveRecord {
	t.Helper()
	test := createAppiumBuiltinTest(t, mutate)
	groups := cloneArchiveTestGroups(test.Groups)
	if withWeb {
		groups = append(groups, TestGroup{Name: "Web", TransactionResponseTimeSLAMs: float64Pointer(500)})
	}
	dir := t.TempDir()
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "mixed-sla", TransactionsFile: "transactions.jsonl",
		IntervalSummariesFile: "interval_summaries.jsonl", Provenance: RunArchiveProvenance{Groups: groups}}
	var events []TransactionEvent
	if withWeb {
		events = append(events, TransactionEvent{Group: "Web", ActionName: "Search", BusinessTransaction: true, Success: true, DurationMs: 100})
	}
	events = append(events, device...)
	summaries := make([]any, 0, len(events))
	transactions := make([]any, 0, len(events))
	for index := range events {
		zero, zeroMissed := int64(0), int64(0)
		events[index].Timestamp = start.Add(time.Duration(index) * time.Second)
		events[index].TestID = manifest.TestID
		transactions = append(transactions, events[index])
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: events[index].Timestamp, TestID: manifest.TestID, SLAEligible: &zero, SLAMissed: &zeroMissed,
			Groups: map[string]*GroupLiveMetrics{"Device": {Name: "Device"}, "Web": {Name: "Web"}}})
	}
	manifest.TransactionCount, manifest.IntervalSummaryCount = int64(len(transactions)), int64(len(summaries))
	writeJSONL(t, filepath.Join(dir, manifest.TransactionsFile), transactions...)
	writeJSONL(t, filepath.Join(dir, manifest.IntervalSummariesFile), summaries...)
	if err := applyTransactionResponseTimeSLAs(dir, &manifest); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, runArchiveManifestFileName)
	writeJSONL(t, manifestPath, manifest)
	return &storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: dir, ManifestPath: manifestPath}
}

func filteredSLAShown(t *testing.T, record *storage.RunArchiveRecord, action string, groups ...string) bool {
	t.Helper()
	items, err := loadArchiveIntervalSummariesForFilters(record, action, groupFilterQuery{Names: groups, Explicit: len(groups) > 0})
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, item := range items {
		shown = shown || item.SLAEligible != nil
	}
	return shown
}

// A filtered series shows SLA counts for a built-in selection only when the
// archive judged it: not for a group that judged nothing beside an authored
// group, and still for an action whose judged transitions all failed.
func TestFilteredSeriesReportBuiltinSLAOnlyWhenJudged(t *testing.T) {
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	iterationOnly := writeMixedSLAArchive(t, []TransactionEvent{
		{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 15000},
	})
	if filteredSLAShown(t, iterationOnly, "", "Device") {
		t.Fatal("a built-in group that judged nothing shows SLA counts")
	}
	if !filteredSLAShown(t, iterationOnly, "", "Web") || !filteredSLAShown(t, iterationOnly, "", "Device", "Web") {
		t.Fatal("the authored group's SLA counts are gone")
	}

	failedOnly := writeMixedSLAArchive(t, []TransactionEvent{
		{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 15000},
		{Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: false, DurationMs: 30000, PropertyDimensions: transition},
	})
	if !filteredSLAShown(t, failedOnly, "Open cart", "Device") || !filteredSLAShown(t, failedOnly, "", "Device") {
		t.Fatal("a built-in action whose judged transitions all failed shows no SLA")
	}
	if filteredSLAShown(t, failedOnly, "Device observer", "Device") {
		t.Fatal("the iteration shows built-in SLA counts")
	}
}

// An entry that only sets a pass share inherits the built-in's target, and,
// like the built-in default, is no criterion until it judges a transition:
// no "not observed" row in the archive, the controller's live rows or the
// engine's snapshot, a "Not assessed" verdict and no SLA line in the report.
// An entry with a target of its own is still reported unobserved.
func TestPassShareOnlyEntryIsNoCriterionUntilJudged(t *testing.T) {
	passShare := func(script *dsl.Script) {
		script.Config.TransactionSLA = &dsl.TransactionSLAConfig{Transactions: map[string]dsl.TransactionSLATarget{
			"Open cart": {RequiredMetPct: float64Pointer(80)},
		}}
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	shareTest := createAppiumBuiltinTest(t, passShare)
	archive, err := newRunArchiveWriter(&ManagedTest{ID: "pass-share-only", Name: "Pass share only"}, RunArchiveProvenance{Groups: cloneArchiveTestGroups(shareTest.Groups)})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := archive.RecordTransaction(&protocol.Result{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, StartTime: now, Duration: 15 * time.Second}); err != nil {
		t.Fatal(err)
	}
	zeroEligible, zeroMissed := int64(0), int64(0)
	if err := archive.RecordIntervalSummary(&LiveMetrics{Timestamp: now, TotalTx: 1, SLAEligible: &zeroEligible, SLAMissed: &zeroMissed}); err != nil {
		t.Fatal(err)
	}
	record, err := archive.Finalize("COMPLETE", now.Add(time.Second), "", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.TransactionResponseTimeSLAResults) != 0 || manifestHasTransactionResponseTimeSLACriteria(manifest) || !archiveSLAOnlyUnjudgedBuiltin(manifest) {
		t.Fatalf("archive rows = %+v", manifest.TransactionResponseTimeSLAResults)
	}
	// An archive written before this fix, with the unobserved row, reads
	// the same.
	legacy := *manifest
	legacy.TransactionResponseTimeSLAResults = []TransactionResponseTimeSLAResult{{Group: "Device", Transaction: "Open cart", ThresholdMs: 2000, ThresholdSource: dsl.TransactionSLASourceBuiltin, Status: "not_observed"}}
	if manifestHasTransactionResponseTimeSLACriteria(&legacy) {
		t.Fatal("an unobserved built-in row is a criterion")
	}
	report, err := buildRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.SummaryTimeline) == 0 {
		t.Fatal("no summary timeline")
	}
	for _, point := range report.SummaryTimeline {
		if point.SLAEligible != nil || point.SLAMissed != nil {
			t.Fatalf("report timeline point carries SLA counts: %+v", point)
		}
	}
	report.Manifest.TerminationReason = "workload_completed"
	report.Completeness = RunArchiveCompletenessScore{Status: "complete", ScorePct: 100}
	if got := deriveReportVerdict(report); got.Status != reportVerdictNotAssessed {
		t.Fatalf("verdict = %+v", got)
	}

	test := createAppiumBuiltinTest(t, func(script *dsl.Script) {
		script.Config.TransactionSLA = &dsl.TransactionSLAConfig{Transactions: map[string]dsl.TransactionSLATarget{
			"Open cart": {RequiredMetPct: float64Pointer(80)},
			"Launch":    {ThresholdMs: float64Pointer(8000)},
		}}
	})
	test.remoteTransactionResponseTimeSLA = nil
	var live []string
	for _, row := range remoteTransactionResponseTimeSLAResults(test) {
		live = append(live, row.Transaction)
	}
	if !reflect.DeepEqual(live, []string{"Launch"}) {
		t.Fatalf("unobserved live rows = %v, want Launch only", live)
	}
	collector := engine.NewMetricsCollector(10)
	collector.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"Device": dsl.NewTransactionSLAJudgeForScript(test.Groups[0].script, 0)})
	collector.Start(time.Hour)
	collector.Record(&protocol.Result{Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, Duration: 15 * time.Second})
	collector.Stop()
	snapshot, ok := collector.LatestSnapshot()
	if !ok {
		t.Fatal("no engine snapshot")
	}
	var engineRows []string
	for _, row := range snapshot.TransactionResponseTimeSLA {
		engineRows = append(engineRows, row.Transaction)
	}
	if !reflect.DeepEqual(engineRows, []string{"Launch"}) {
		t.Fatalf("engine unobserved rows = %v, want Launch only", engineRows)
	}
}

// A pre-built-in test restored before it starts has its shipped copy folded
// again, so generators judge a pass-share-only entry with the stored share.
func TestAdoptionRefoldsShippedSLAConfig(t *testing.T) {
	authoredSLA := &dsl.TransactionSLAConfig{Transactions: map[string]dsl.TransactionSLATarget{
		"Launch":    {ThresholdMs: float64Pointer(8000)},
		"Open cart": {RequiredMetPct: float64Pointer(80)},
	}}
	test := createAppiumBuiltinTest(t, func(script *dsl.Script) { script.Config.TransactionSLA = authoredSLA })
	legacy := dsl.ResolveTransactionSLAPolicy(authoredSLA, dsl.TransactionSLALayer{}, dsl.TransactionSLALayer{}, nil, nil)
	test.Groups[0].ResolvedTransactionSLA = &legacy
	oldCopy := *test.Groups[0].script
	oldCopy.Config.TransactionSLA = legacy.ToScriptConfig()
	if _, kept := oldCopy.Config.TransactionSLA.Transactions["Open cart"]; kept {
		t.Fatal("the old fold kept the pass-share-only entry; the case is not exercised")
	}
	test.Groups[0].script = &oldCopy
	adoptDeviceTransitionSLABuiltinForStoredTest(test)
	shipped := test.Groups[0].script
	if shipped == &oldCopy || oldCopy.Config.TransactionSLA.Transactions["Open cart"].RequiredMetPct != nil {
		t.Fatal("adoption changed the copy it read")
	}
	if got := shipped.Config.TransactionSLA.Transactions["Open cart"].RequiredMetPct; got == nil || *got != 80 {
		t.Fatalf("refolded Open cart = %+v", shipped.Config.TransactionSLA.Transactions["Open cart"])
	}
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	decision := dsl.NewTransactionSLAJudgeForScript(shipped, 0).JudgeSample(true, "Open cart", true, 1500, transition)
	stored := dsl.NewTransactionSLAJudgeFromResolved(*test.Groups[0].ResolvedTransactionSLA, 0).JudgeSample(true, "Open cart", true, 1500, transition)
	if decision.RequiredMetPct != 80 || decision != stored {
		t.Fatalf("generator %+v, controller %+v", decision, stored)
	}
}

// A finished built-in run waits on its archive only when it started and its
// script can emit a transaction the built-in judges, also after terminal
// compaction drops the script.
func TestBuiltinRunWaitsOnArchiveOnlyWhenItCanJudge(t *testing.T) {
	now := time.Now()
	perStep := createAppiumBuiltinTest(t, nil)
	if managedTestHasTransactionResponseTimeSLA(perStep) {
		t.Fatal("a run that never started waits on its archive")
	}
	perStep.StartedAt = &now
	if !managedTestHasTransactionResponseTimeSLA(perStep) {
		t.Fatal("a started per-step run does not wait on its archive")
	}
	iterationOnly := createAppiumBuiltinTest(t, func(script *dsl.Script) { script.Config.RunLogic.AutoTransactions = "" })
	iterationOnly.StartedAt = &now
	if managedTestHasTransactionResponseTimeSLA(iterationOnly) {
		t.Fatal("an iteration-only run waits on its archive")
	}
	blocks := createAppiumBuiltinTest(t, func(script *dsl.Script) {
		script.Config.RunLogic.AutoTransactions = ""
		script.Actions = append([]dsl.Action{dsl.TransactionMarker("Cart", true)}, append(script.Actions, dsl.TransactionMarker("Cart", false))...)
	})
	blocks.StartedAt = &now
	if !managedTestHasTransactionResponseTimeSLA(blocks) {
		t.Fatal("a run with transaction blocks does not wait on its archive")
	}
	for name, test := range map[string]*ManagedTest{"iteration-only": iterationOnly, "per-step": perStep} {
		test.Status = "COMPLETE"
		want := managedTestHasTransactionResponseTimeSLA(test)
		trimTerminalManagedTestRuntime(test)
		if got := managedTestHasTransactionResponseTimeSLA(test); test.Groups[0].script != nil || got != want {
			t.Fatalf("%s: after compaction waits=%v, want %v", name, got, want)
		}
	}
}

// A generator judged only by the built-in sends no SLA counts until its first
// judged transition. Merging its archive, those early windows are no SLA yet,
// not counts an older generator left out, so the later windows keep theirs.
func TestRemoteArchiveMergeKeepsBuiltinCountsAfterWindowsWithoutTransitions(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, time.December, 21, 9, 0, 0, 0, time.UTC)
	threshold := dsl.BuiltinDeviceTransitionThresholdMs
	policy := dsl.ResolvedTransactionSLAPolicy{
		DefaultThresholdMs:          &threshold,
		DefaultRequiredMetPct:       dsl.DefaultTransactionSLARequiredMetPct,
		DefaultThresholdSource:      dsl.TransactionSLASourceBuiltin,
		DefaultRequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
		TransitionsOnly:             true,
	}
	manifest := &RunArchiveManifest{TestID: "builtin-merge", Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: "Device", VUsers: 1, ResolvedTransactionSLA: &policy}}}}
	summaries := []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 1},
		{Timestamp: base.Add(time.Second), TotalTx: 2, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(1)},
	}
	sumPath := filepath.Join(root, "gen-a-interval_summaries.jsonl")
	txPath := filepath.Join(root, "gen-a-transactions.jsonl")
	writeJSONL(t, sumPath, summaries[0], summaries[1])
	writeJSONL(t, txPath,
		TransactionEvent{Timestamp: base.Add(-500 * time.Millisecond), Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 900},
		TransactionEvent{Timestamp: base.Add(400 * time.Millisecond), Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 900},
		TransactionEvent{Timestamp: base.Add(500 * time.Millisecond), Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 2600,
			PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: "true"}},
	)
	bundle := remoteArchiveBundle{
		target:           "gen-a",
		manifestData:     []byte(`{"test_id":"builtin-merge","transaction_count":3,"interval_summary_count":2,"execution_groups":["Device"]}`),
		manifest:         RunArchiveManifest{TestID: "builtin-merge", TransactionCount: 3, IntervalSummaryCount: 2},
		summariesPath:    sumPath,
		transactionsPath: txPath,
	}
	dest := filepath.Join(root, "merged.jsonl")
	if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(dest, []remoteArchiveBundle{bundle}, nil, nil, manifest); err != nil {
		t.Fatalf("merge: %v", err)
	}
	rows := decodeArchiveSummaryJSONL(t, dest)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if last := rows[1]; last.SLAEligible == nil || *last.SLAEligible != 1 || last.SLAMissed == nil || *last.SLAMissed != 1 {
		t.Fatalf("window with the judged transition = %s/%s, want 1/1", formatOptionalInt64(last.SLAEligible), formatOptionalInt64(last.SLAMissed))
	}
	// Before the first judged transition the run has no SLA yet, as the
	// engine's snapshots and a local archive report it: no SLA, not 0/0.
	if first := rows[0]; first.SLAEligible != nil || first.SLAMissed != nil {
		t.Fatalf("window before the first judged transition = %s/%s, want no SLA", formatOptionalInt64(first.SLAEligible), formatOptionalInt64(first.SLAMissed))
	}
}

// One generator runs three groups: Web with an authored SLA, Device judged
// only by the built-in and Plain with no SLA. It publishes one group's window
// at a time, each row listing every group, so Device's rows before its first
// judged transition and Plain's rows carry no SLA counts. Those are not counts
// an older generator left out: the merged archive keeps every window's SLA.
func TestRemoteArchiveMergeDecidesMissingSLAPerGroupInOneBundle(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, time.December, 21, 9, 0, 0, 0, time.UTC)
	threshold := dsl.BuiltinDeviceTransitionThresholdMs
	builtin := dsl.ResolvedTransactionSLAPolicy{
		DefaultThresholdMs:          &threshold,
		DefaultRequiredMetPct:       dsl.DefaultTransactionSLARequiredMetPct,
		DefaultThresholdSource:      dsl.TransactionSLASourceBuiltin,
		DefaultRequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
		TransitionsOnly:             true,
	}
	manifest := &RunArchiveManifest{TestID: "mixed-merge", Provenance: RunArchiveProvenance{Groups: []TestGroup{
		{Name: "Web", VUsers: 1, TransactionResponseTimeSLAMs: float64Pointer(500)},
		{Name: "Device", VUsers: 1, ResolvedTransactionSLA: &builtin},
		{Name: "Plain", VUsers: 1},
	}}}
	groupsWithWork := func(group string) map[string]*GroupLiveMetrics {
		groups := map[string]*GroupLiveMetrics{"Web": {Name: "Web"}, "Device": {Name: "Device"}, "Plain": {Name: "Plain"}}
		groups[group].Transactions = 1
		return groups
	}
	summaries := []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 1, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0), Groups: groupsWithWork("Web")},
		{Timestamp: base.Add(time.Second), TotalTx: 2, Groups: groupsWithWork("Device")},
		{Timestamp: base.Add(2 * time.Second), TotalTx: 3, Groups: groupsWithWork("Plain")},
		{Timestamp: base.Add(3 * time.Second), TotalTx: 4, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(1), Groups: groupsWithWork("Device")},
	}
	sumPath := filepath.Join(root, "gen-a-interval_summaries.jsonl")
	txPath := filepath.Join(root, "gen-a-transactions.jsonl")
	writeJSONL(t, sumPath, summaries[0], summaries[1], summaries[2], summaries[3])
	writeJSONL(t, txPath,
		TransactionEvent{Timestamp: base.Add(-500 * time.Millisecond), Group: "Web", ActionName: "Search", BusinessTransaction: true, Success: true, DurationMs: 100},
		TransactionEvent{Timestamp: base.Add(500 * time.Millisecond), Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 900},
		TransactionEvent{Timestamp: base.Add(1500 * time.Millisecond), Group: "Plain", ActionName: "Ping", BusinessTransaction: true, Success: true, DurationMs: 50},
		TransactionEvent{Timestamp: base.Add(2500 * time.Millisecond), Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 2600,
			PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: "true"}},
	)
	bundle := remoteArchiveBundle{
		target:           "gen-a",
		manifestData:     []byte(`{"test_id":"mixed-merge","transaction_count":4,"interval_summary_count":4,"execution_groups":["Web","Device","Plain"]}`),
		manifest:         RunArchiveManifest{TestID: "mixed-merge", TransactionCount: 4, IntervalSummaryCount: 4},
		summariesPath:    sumPath,
		transactionsPath: txPath,
	}
	dest := filepath.Join(root, "merged.jsonl")
	if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(dest, []remoteArchiveBundle{bundle}, nil, nil, manifest); err != nil {
		t.Fatalf("merge: %v", err)
	}
	rows := decodeArchiveSummaryJSONL(t, dest)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}
	want := [][2]int64{{1, 0}, {0, 0}, {0, 0}, {1, 1}}
	for index, row := range rows {
		if row.SLAEligible == nil || row.SLAMissed == nil || *row.SLAEligible != want[index][0] || *row.SLAMissed != want[index][1] {
			t.Fatalf("window %d SLA = %s/%s, want %d/%d", index, formatOptionalInt64(row.SLAEligible), formatOptionalInt64(row.SLAMissed), want[index][0], want[index][1])
		}
	}
}

// A local archive copies the engine's snapshots, which carry no SLA before
// the built-in's first judged sample (here the run's first attempt is the
// iteration). That window is not a missing count: a group or action series
// still reports the built-in's counts from the judged window on.
func TestLocalArchiveSeriesKeepBuiltinSLAAfterWindowsWithoutJudgedSamples(t *testing.T) {
	test := createAppiumBuiltinTest(t, nil)
	dir := t.TempDir()
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "builtin-local", TransactionsFile: "transactions.jsonl",
		IntervalSummariesFile: "interval_summaries.jsonl", Provenance: RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)}}
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	events := []any{
		TransactionEvent{Timestamp: start, TestID: manifest.TestID, Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 900},
		TransactionEvent{Timestamp: start.Add(time.Second), TestID: manifest.TestID, Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 900, PropertyDimensions: transition},
	}
	summaries := []any{
		IntervalSummaryRecord{Timestamp: start, TestID: manifest.TestID, TotalTx: 1, Groups: map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}},
		IntervalSummaryRecord{Timestamp: start.Add(time.Second), TestID: manifest.TestID, TotalTx: 2, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0),
			Groups: map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}},
	}
	manifest.TransactionCount, manifest.IntervalSummaryCount = int64(len(events)), int64(len(summaries))
	writeJSONL(t, filepath.Join(dir, manifest.TransactionsFile), events...)
	writeJSONL(t, filepath.Join(dir, manifest.IntervalSummariesFile), summaries...)
	if err := applyTransactionResponseTimeSLAs(dir, &manifest); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, runArchiveManifestFileName)
	writeJSONL(t, manifestPath, manifest)
	record := &storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: dir, ManifestPath: manifestPath}
	for _, filter := range []struct {
		action string
		groups []string
	}{{"", []string{"Device"}}, {"Open cart", nil}, {"Open cart", []string{"Device"}}} {
		items, err := loadArchiveIntervalSummariesForFilters(record, filter.action, groupFilterQuery{Names: filter.groups, Explicit: len(filter.groups) > 0})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 {
			t.Fatalf("%+v: items = %d, want 2", filter, len(items))
		}
		if items[0].SLAEligible != nil {
			t.Fatalf("%+v: window before the first judged sample = %s, want no SLA", filter, formatOptionalInt64(items[0].SLAEligible))
		}
		if items[1].SLAEligible == nil || *items[1].SLAEligible != 1 || items[1].SLAMissed == nil || *items[1].SLAMissed != 0 {
			t.Fatalf("%+v: judged window = %s/%s, want 1/0", filter, formatOptionalInt64(items[1].SLAEligible), formatOptionalInt64(items[1].SLAMissed))
		}
	}
}

func formatOptionalInt64(v *int64) string {
	if v == nil {
		return "nil"
	}
	return strconv.FormatInt(*v, 10)
}

func builtinTransitionPolicyForTest() *dsl.ResolvedTransactionSLAPolicy {
	threshold := dsl.BuiltinDeviceTransitionThresholdMs
	return &dsl.ResolvedTransactionSLAPolicy{
		DefaultThresholdMs:          &threshold,
		DefaultRequiredMetPct:       dsl.DefaultTransactionSLARequiredMetPct,
		DefaultThresholdSource:      dsl.TransactionSLASourceBuiltin,
		DefaultRequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
		TransitionsOnly:             true,
	}
}

// archiveSLAVerdictCounts sums the archive's per-transaction SLA results
// (eligible = met + missed) for one group, or every group when group is "".
func archiveSLAVerdictCounts(manifest *RunArchiveManifest, group string) (eligible, missed int64) {
	for _, row := range manifest.TransactionResponseTimeSLAResults {
		if group != "" && row.Group != group {
			continue
		}
		eligible += row.EligibleSuccessCount
		missed += row.MissedCount
	}
	return eligible, missed
}

func seriesSLACounts(rows []IntervalSummaryRecord) (eligible, missed int64) {
	for _, row := range rows {
		if row.SLAEligible != nil {
			eligible += *row.SLAEligible
		}
		if row.SLAMissed != nil {
			missed += *row.SLAMissed
		}
	}
	return eligible, missed
}

// A generator counts a transition in the window it completes, while the
// distributed archive's exact series re-buckets it by its start. A
// transition that starts one window before the first window with counts
// keeps its counts: the series reports SLA from its own first judged window,
// and the windows sum to the run's counts.
func TestRemoteArchiveMergeKeepsBuiltinTransitionStartedBeforeItsCountedWindow(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, time.December, 21, 9, 0, 0, 0, time.UTC)
	manifest := &RunArchiveManifest{TestID: "builtin-start", Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: "Device", VUsers: 1, ResolvedTransactionSLA: builtinTransitionPolicyForTest()}}}}
	device := func() map[string]*GroupLiveMetrics {
		return map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}
	}
	// The iteration completes in window 0; the transition starts in window 0
	// and completes in window 1, where the generator counted it.
	summaries := []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 1, Groups: device()},
		{Timestamp: base.Add(2 * time.Second), TotalTx: 1, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(1), Groups: device()},
	}
	sumPath := filepath.Join(root, "gen-a-interval_summaries.jsonl")
	txPath := filepath.Join(root, "gen-a-transactions.jsonl")
	writeJSONL(t, sumPath, summaries[0], summaries[1])
	writeJSONL(t, txPath,
		TransactionEvent{Timestamp: base.Add(-900 * time.Millisecond), Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 500},
		TransactionEvent{Timestamp: base.Add(-200 * time.Millisecond), Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 2100,
			PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}},
	)
	bundle := remoteArchiveBundle{
		target:           "gen-a",
		manifestData:     []byte(`{"test_id":"builtin-start","transaction_count":2,"interval_summary_count":2,"execution_groups":["Device"]}`),
		manifest:         RunArchiveManifest{TestID: "builtin-start", TransactionCount: 2, IntervalSummaryCount: 2},
		summariesPath:    sumPath,
		transactionsPath: txPath,
	}
	dest := filepath.Join(root, "merged.jsonl")
	if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(dest, []remoteArchiveBundle{bundle}, nil, nil, manifest); err != nil {
		t.Fatalf("merge: %v", err)
	}
	rows := decodeArchiveSummaryJSONL(t, dest)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	// Re-bucketed by start, the judged transition sits in window 0, which
	// therefore reports SLA; window 1 has none of its own.
	want := [][2]int64{{1, 1}, {0, 0}}
	for index, row := range rows {
		if row.SLAEligible == nil || row.SLAMissed == nil || *row.SLAEligible != want[index][0] || *row.SLAMissed != want[index][1] {
			t.Fatalf("window %d SLA = %s/%s, want %d/%d", index, formatOptionalInt64(row.SLAEligible), formatOptionalInt64(row.SLAMissed), want[index][0], want[index][1])
		}
	}
	if eligible, missed := seriesSLACounts(rows); eligible != 1 || missed != 1 {
		t.Fatalf("windows sum to %d/%d, want the run's 1/1", eligible, missed)
	}
}

// A local archive copies the engine's snapshots, which count a transition in
// the window it completes; a group or action series re-buckets the archived
// transactions by start. A transition that starts in the window before the
// first snapshot with SLA keeps its counts in the series, which sums to the
// archive's verdict.
func TestLocalArchiveSeriesKeepBuiltinTransitionStartedBeforeItsCountedWindow(t *testing.T) {
	test := createAppiumBuiltinTest(t, nil)
	dir := t.TempDir()
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "builtin-local-start", TransactionsFile: "transactions.jsonl",
		IntervalSummariesFile: "interval_summaries.jsonl", Provenance: RunArchiveProvenance{Groups: cloneArchiveTestGroups(test.Groups)}}
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	events := []any{
		TransactionEvent{Timestamp: start.Add(-900 * time.Millisecond), TestID: manifest.TestID, Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 500},
		// Starts in window 0, completes in window 1.
		TransactionEvent{Timestamp: start.Add(-200 * time.Millisecond), TestID: manifest.TestID, Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 900, PropertyDimensions: transition},
	}
	summaries := []any{
		IntervalSummaryRecord{Timestamp: start, TestID: manifest.TestID, TotalTx: 1, Groups: map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}},
		IntervalSummaryRecord{Timestamp: start.Add(time.Second), TestID: manifest.TestID, TotalTx: 2, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0),
			Groups: map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}},
	}
	manifest.TransactionCount, manifest.IntervalSummaryCount = int64(len(events)), int64(len(summaries))
	writeJSONL(t, filepath.Join(dir, manifest.TransactionsFile), events...)
	writeJSONL(t, filepath.Join(dir, manifest.IntervalSummariesFile), summaries...)
	if err := applyTransactionResponseTimeSLAs(dir, &manifest); err != nil {
		t.Fatal(err)
	}
	wantEligible, wantMissed := archiveSLAVerdictCounts(&manifest, "")
	if wantEligible != 1 || wantMissed != 0 {
		t.Fatalf("archive verdict counts = %d/%d, want 1/0", wantEligible, wantMissed)
	}
	manifestPath := filepath.Join(dir, runArchiveManifestFileName)
	writeJSONL(t, manifestPath, manifest)
	record := &storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: dir, ManifestPath: manifestPath}
	for _, filter := range []struct {
		action string
		groups []string
	}{{"", []string{"Device"}}, {"Open cart", nil}, {"Open cart", []string{"Device"}}} {
		items, err := loadArchiveIntervalSummariesForFilters(record, filter.action, groupFilterQuery{Names: filter.groups, Explicit: len(filter.groups) > 0})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 {
			t.Fatalf("%+v: items = %d, want 2", filter, len(items))
		}
		if items[0].SLAEligible == nil || *items[0].SLAEligible != 1 || items[0].SLAMissed == nil || *items[0].SLAMissed != 0 {
			t.Fatalf("%+v: window holding the transition's start = %s/%s, want 1/0", filter, formatOptionalInt64(items[0].SLAEligible), formatOptionalInt64(items[0].SLAMissed))
		}
		if items[1].SLAEligible == nil || *items[1].SLAEligible != 0 {
			t.Fatalf("%+v: later window = %s, want 0", filter, formatOptionalInt64(items[1].SLAEligible))
		}
		if eligible, missed := seriesSLACounts(items); eligible != wantEligible || missed != wantMissed {
			t.Fatalf("%+v: windows sum to %d/%d, want the verdict's %d/%d", filter, eligible, missed, wantEligible, wantMissed)
		}
	}
}

// In a run where Web has an authored SLA and Device only the built-in, the
// fleet has an SLA from the start, but a Device selection does not: a live
// group filter shows no SLA before Device's first judged transition, and so
// does the archived Device series. A Web selection keeps 0/0 throughout.
func TestLocalArchiveBuiltinOnlyGroupSeriesStartsAtItsFirstJudgedTransition(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "mixed-local", TransactionsFile: "transactions.jsonl",
		IntervalSummariesFile: "interval_summaries.jsonl", Provenance: RunArchiveProvenance{Groups: []TestGroup{
			{Name: "Web", VUsers: 1, TransactionResponseTimeSLAMs: float64Pointer(500)},
			{Name: "Device", VUsers: 1, ResolvedTransactionSLA: builtinTransitionPolicyForTest()},
		}}}
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	events := []any{
		TransactionEvent{Timestamp: start.Add(-500 * time.Millisecond), TestID: manifest.TestID, Group: "Web", ActionName: "Search", BusinessTransaction: true, Success: true, DurationMs: 100},
		TransactionEvent{Timestamp: start.Add(500 * time.Millisecond), TestID: manifest.TestID, Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 300},
		TransactionEvent{Timestamp: start.Add(1500 * time.Millisecond), TestID: manifest.TestID, Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 2600, PropertyDimensions: transition},
	}
	groups := func(name string) map[string]*GroupLiveMetrics {
		return map[string]*GroupLiveMetrics{name: {Name: name, Transactions: 1}}
	}
	summaries := []any{
		IntervalSummaryRecord{Timestamp: start, TestID: manifest.TestID, TotalTx: 1, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0), Groups: groups("Web")},
		IntervalSummaryRecord{Timestamp: start.Add(time.Second), TestID: manifest.TestID, TotalTx: 2, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0), Groups: groups("Device")},
		IntervalSummaryRecord{Timestamp: start.Add(2 * time.Second), TestID: manifest.TestID, TotalTx: 3, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(1), Groups: groups("Device")},
	}
	manifest.TransactionCount, manifest.IntervalSummaryCount = int64(len(events)), int64(len(summaries))
	writeJSONL(t, filepath.Join(dir, manifest.TransactionsFile), events...)
	writeJSONL(t, filepath.Join(dir, manifest.IntervalSummariesFile), summaries...)
	if err := applyTransactionResponseTimeSLAs(dir, &manifest); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, runArchiveManifestFileName)
	writeJSONL(t, manifestPath, manifest)
	record := &storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: dir, ManifestPath: manifestPath}
	for _, tc := range []struct {
		group string
		want  []*[2]int64
	}{
		{"Device", []*[2]int64{nil, nil, {1, 1}}},
		{"Web", []*[2]int64{{1, 0}, {0, 0}, {0, 0}}},
	} {
		items, err := loadArchiveIntervalSummariesForFilters(record, "", groupFilterQuery{Names: []string{tc.group}, Explicit: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != len(tc.want) {
			t.Fatalf("%s: items = %d, want %d", tc.group, len(items), len(tc.want))
		}
		for index, want := range tc.want {
			got := items[index]
			if want == nil {
				if got.SLAEligible != nil || got.SLAMissed != nil {
					t.Fatalf("%s window %d = %s/%s, want no SLA", tc.group, index, formatOptionalInt64(got.SLAEligible), formatOptionalInt64(got.SLAMissed))
				}
				continue
			}
			if got.SLAEligible == nil || got.SLAMissed == nil || *got.SLAEligible != want[0] || *got.SLAMissed != want[1] {
				t.Fatalf("%s window %d = %s/%s, want %d/%d", tc.group, index, formatOptionalInt64(got.SLAEligible), formatOptionalInt64(got.SLAMissed), want[0], want[1])
			}
		}
		wantEligible, wantMissed := archiveSLAVerdictCounts(&manifest, tc.group)
		if eligible, missed := seriesSLACounts(items); eligible != wantEligible || missed != wantMissed {
			t.Fatalf("%s: windows sum to %d/%d, want the verdict's %d/%d", tc.group, eligible, missed, wantEligible, wantMissed)
		}
	}
}

// A generator row with attempts whose listed groups show no work (a
// generator that does not split its rows by group) keeps the bundle's
// answer: without SLA counts it is a missing count. A row with no attempts
// and no group work is an idle window.
func TestRemoteArchiveRowExpectsSLA(t *testing.T) {
	judges := transactionSLAJudgesFromManifest(&RunArchiveManifest{Provenance: RunArchiveProvenance{Groups: []TestGroup{
		{Name: "Web", VUsers: 1, TransactionResponseTimeSLAMs: float64Pointer(500)},
		{Name: "Device", VUsers: 1, ResolvedTransactionSLA: builtinTransitionPolicyForTest()},
	}}})
	listed := func(work string) map[string]*GroupLiveMetrics {
		groups := map[string]*GroupLiveMetrics{"Web": {Name: "Web"}, "Device": {Name: "Device"}}
		if work != "" {
			groups[work].Transactions = 1
		}
		return groups
	}
	for _, tc := range []struct {
		name   string
		record IntervalSummaryRecord
		want   bool
	}{
		{"no groups", IntervalSummaryRecord{TotalTx: 1}, true},
		{"criterion group did work", IntervalSummaryRecord{TotalTx: 1, Groups: listed("Web")}, true},
		{"built-in group did work", IntervalSummaryRecord{TotalTx: 1, Groups: listed("Device")}, false},
		{"idle window", IntervalSummaryRecord{Groups: listed("")}, false},
		{"attempts without per-group work", IntervalSummaryRecord{TotalTx: 3, Groups: listed("")}, true},
		{"errors without per-group work", IntervalSummaryRecord{TotalErrors: 2, Groups: listed("")}, true},
	} {
		if got := remoteArchiveRowExpectsSLA(tc.record, judges); got != tc.want {
			t.Errorf("%s: remoteArchiveRowExpectsSLA = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// judgedSLACounts is the verdict the archive's judges give a run's
// transactions: eligible (met + missed) and missed, summed over every group.
func judgedSLACounts(manifest *RunArchiveManifest, events []TransactionEvent) (eligible, missed int64) {
	judges := transactionSLAJudgesFromManifest(manifest)
	byGroup := make(map[string][]TransactionEvent)
	for _, event := range events {
		byGroup[event.Group] = append(byGroup[event.Group], event)
	}
	for group, groupEvents := range byGroup {
		judge := judges[group]
		if judge == nil {
			continue
		}
		for _, counts := range countDecisions(judge, groupEvents) {
			eligible += counts.eligible
			missed += counts.missed
		}
	}
	return eligible, missed
}

// builtinRemoteBundle writes one generator's interval summaries, and its
// transactions when withTransactions is set (an exact merge; without them the
// merge keeps the generator's counts), for a run whose groups are listed.
func builtinRemoteBundle(t *testing.T, root, target, testID string, groups []string, summaries []IntervalSummaryRecord, transactions []TransactionEvent, withTransactions bool) remoteArchiveBundle {
	t.Helper()
	sumPath := filepath.Join(root, target+"-interval_summaries.jsonl")
	rows := make([]any, 0, len(summaries))
	for _, summary := range summaries {
		rows = append(rows, summary)
	}
	writeJSONL(t, sumPath, rows...)
	quoted := make([]string, 0, len(groups))
	for _, group := range groups {
		quoted = append(quoted, strconv.Quote(group))
	}
	transactionCount := 0
	txPath := ""
	if withTransactions {
		txPath = filepath.Join(root, target+"-transactions.jsonl")
		events := make([]any, 0, len(transactions))
		for _, transaction := range transactions {
			events = append(events, transaction)
		}
		writeJSONL(t, txPath, events...)
		transactionCount = len(transactions)
	}
	return remoteArchiveBundle{
		target: target,
		manifestData: []byte(`{"test_id":` + strconv.Quote(testID) + `,"transaction_count":` + strconv.Itoa(transactionCount) +
			`,"interval_summary_count":` + strconv.Itoa(len(summaries)) + `,"execution_groups":[` + strings.Join(quoted, ",") + `]}`),
		manifest:         RunArchiveManifest{TestID: testID, TransactionCount: int64(transactionCount), IntervalSummaryCount: int64(len(summaries))},
		summariesPath:    sumPath,
		transactionsPath: txPath,
	}
}

// assertSeriesSLA checks each window's SLA counts; a nil entry means the
// window reports no SLA.
func assertSeriesSLA(t *testing.T, label string, rows []IntervalSummaryRecord, want []*[2]int64) {
	t.Helper()
	if len(rows) != len(want) {
		t.Fatalf("%s: rows = %d, want %d", label, len(rows), len(want))
	}
	for index, expected := range want {
		got := rows[index]
		if expected == nil {
			if got.SLAEligible != nil || got.SLAMissed != nil {
				t.Fatalf("%s window %d = %s/%s, want no SLA", label, index, formatOptionalInt64(got.SLAEligible), formatOptionalInt64(got.SLAMissed))
			}
			continue
		}
		if got.SLAEligible == nil || got.SLAMissed == nil || *got.SLAEligible != expected[0] || *got.SLAMissed != expected[1] {
			t.Fatalf("%s window %d = %s/%s, want %d/%d", label, index, formatOptionalInt64(got.SLAEligible), formatOptionalInt64(got.SLAMissed), expected[0], expected[1])
		}
	}
}

// Without the generators' transactions the merge keeps their completion-window
// counts. A run judged only by the built-in has no SLA before the first window
// with counts: those windows stay no SLA, not 0/0, and the windows sum to the
// verdict.
func TestRemoteArchiveMergeWithoutTransactionsKeepsBuiltinWindowsBeforeCountsUnset(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, time.December, 21, 9, 0, 0, 0, time.UTC)
	manifest := &RunArchiveManifest{TestID: "builtin-inexact", Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: "Device", VUsers: 1, ResolvedTransactionSLA: builtinTransitionPolicyForTest()}}}}
	device := func() map[string]*GroupLiveMetrics {
		return map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}
	}
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	events := []TransactionEvent{
		{Timestamp: base.Add(-900 * time.Millisecond), Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 500},
		{Timestamp: base.Add(-200 * time.Millisecond), Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 900, PropertyDimensions: transition},
		{Timestamp: base.Add(1200 * time.Millisecond), Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 500},
	}
	summaries := []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 1, Groups: device()},
		{Timestamp: base.Add(time.Second), TotalTx: 2, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0), Groups: device()},
		{Timestamp: base.Add(2 * time.Second), TotalTx: 3, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0), Groups: device()},
	}
	bundle := builtinRemoteBundle(t, root, "gen-a", manifest.TestID, []string{"Device"}, summaries, events, false)
	dest := filepath.Join(root, "merged.jsonl")
	if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(dest, []remoteArchiveBundle{bundle}, nil, nil, manifest); err != nil {
		t.Fatalf("merge: %v", err)
	}
	rows := decodeArchiveSummaryJSONL(t, dest)
	assertSeriesSLA(t, "inexact merge", rows, []*[2]int64{nil, {1, 0}, {0, 0}})
	wantEligible, wantMissed := judgedSLACounts(manifest, events)
	if eligible, missed := seriesSLACounts(rows); eligible != wantEligible || missed != wantMissed {
		t.Fatalf("windows sum to %d/%d, want the verdict's %d/%d", eligible, missed, wantEligible, wantMissed)
	}
}

// builtinExcludedErrorFirstEvents: the built-in's first judged sample is a
// failed transition (an excluded error) that starts in window 0 and completes
// in window 1; a met transition follows in window 2.
func builtinExcludedErrorFirstEvents(base time.Time, testID string) []TransactionEvent {
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	return []TransactionEvent{
		{Timestamp: base.Add(-900 * time.Millisecond), TestID: testID, Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 500},
		{Timestamp: base.Add(-200 * time.Millisecond), TestID: testID, Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: false, DurationMs: 900, PropertyDimensions: transition},
		{Timestamp: base.Add(1200 * time.Millisecond), TestID: testID, Group: "Device", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: 500, PropertyDimensions: transition},
	}
}

// An excluded error is a judged sample: a merged series re-bucketed by start
// reports SLA (0/0) from the window holding its start, as live reports 0/0
// from the window it completes, and the windows sum to the verdict.
func TestRemoteArchiveMergeStartsBuiltinSLAAtAnExcludedErrorJudgedFirst(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, time.December, 21, 9, 0, 0, 0, time.UTC)
	manifest := &RunArchiveManifest{TestID: "builtin-error-first", Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: "Device", VUsers: 1, ResolvedTransactionSLA: builtinTransitionPolicyForTest()}}}}
	device := func() map[string]*GroupLiveMetrics {
		return map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}
	}
	events := builtinExcludedErrorFirstEvents(base, manifest.TestID)
	summaries := []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 1, Groups: device()},
		{Timestamp: base.Add(time.Second), TotalTx: 1, TotalErrors: 1, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0), Groups: device()},
		{Timestamp: base.Add(2 * time.Second), TotalTx: 2, TotalErrors: 1, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0), Groups: device()},
	}
	bundle := builtinRemoteBundle(t, root, "gen-a", manifest.TestID, []string{"Device"}, summaries, events, true)
	dest := filepath.Join(root, "merged.jsonl")
	if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(dest, []remoteArchiveBundle{bundle}, nil, nil, manifest); err != nil {
		t.Fatalf("merge: %v", err)
	}
	rows := decodeArchiveSummaryJSONL(t, dest)
	assertSeriesSLA(t, "exact merge", rows, []*[2]int64{{0, 0}, {0, 0}, {1, 0}})
	wantEligible, wantMissed := judgedSLACounts(manifest, events)
	if wantEligible != 1 || wantMissed != 0 {
		t.Fatalf("verdict = %d/%d, want 1/0", wantEligible, wantMissed)
	}
	if eligible, missed := seriesSLACounts(rows); eligible != wantEligible || missed != wantMissed {
		t.Fatalf("windows sum to %d/%d, want the verdict's %d/%d", eligible, missed, wantEligible, wantMissed)
	}
}

// The same run archived locally: a group or action series re-buckets by start
// and reports SLA from the window holding the excluded error's start.
func TestLocalArchiveSeriesStartBuiltinSLAAtAnExcludedErrorJudgedFirst(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "builtin-local-error-first", TransactionsFile: "transactions.jsonl",
		IntervalSummariesFile: "interval_summaries.jsonl", Provenance: RunArchiveProvenance{Groups: []TestGroup{
			{Name: "Device", VUsers: 1, ResolvedTransactionSLA: builtinTransitionPolicyForTest()},
		}}}
	device := func() map[string]*GroupLiveMetrics {
		return map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}
	}
	events := make([]any, 0, 3)
	for _, event := range builtinExcludedErrorFirstEvents(start, manifest.TestID) {
		events = append(events, event)
	}
	summaries := []any{
		IntervalSummaryRecord{Timestamp: start, TestID: manifest.TestID, TotalTx: 1, Groups: device()},
		IntervalSummaryRecord{Timestamp: start.Add(time.Second), TestID: manifest.TestID, TotalTx: 1, TotalErrors: 1, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0), Groups: device()},
		IntervalSummaryRecord{Timestamp: start.Add(2 * time.Second), TestID: manifest.TestID, TotalTx: 2, TotalErrors: 1, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0), Groups: device()},
	}
	manifest.TransactionCount, manifest.IntervalSummaryCount = int64(len(events)), int64(len(summaries))
	writeJSONL(t, filepath.Join(dir, manifest.TransactionsFile), events...)
	writeJSONL(t, filepath.Join(dir, manifest.IntervalSummariesFile), summaries...)
	if err := applyTransactionResponseTimeSLAs(dir, &manifest); err != nil {
		t.Fatal(err)
	}
	wantEligible, wantMissed := archiveSLAVerdictCounts(&manifest, "")
	if wantEligible != 1 || wantMissed != 0 {
		t.Fatalf("archive verdict counts = %d/%d, want 1/0", wantEligible, wantMissed)
	}
	manifestPath := filepath.Join(dir, runArchiveManifestFileName)
	writeJSONL(t, manifestPath, manifest)
	record := &storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: dir, ManifestPath: manifestPath}
	items, err := loadArchiveIntervalSummariesForFilters(record, "", groupFilterQuery{Names: []string{"Device"}, Explicit: true})
	if err != nil {
		t.Fatal(err)
	}
	assertSeriesSLA(t, "Device series", items, []*[2]int64{{0, 0}, {0, 0}, {1, 0}})
	if eligible, missed := seriesSLACounts(items); eligible != wantEligible || missed != wantMissed {
		t.Fatalf("windows sum to %d/%d, want the verdict's %d/%d", eligible, missed, wantEligible, wantMissed)
	}
}

// Two generators run the built-in-only group; only one judges a transition,
// the other runs only iterations and never sends SLA counts. Its rows are not
// missing counts: the merged series keeps the judging generator's counts from
// the first judged window on and sums to the verdict.
func TestRemoteArchiveMergeKeepsBuiltinCountsWhenOnlyOneGeneratorJudges(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, time.December, 21, 9, 0, 0, 0, time.UTC)
	manifest := &RunArchiveManifest{TestID: "builtin-two-gens", Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: "Device", VUsers: 2, ResolvedTransactionSLA: builtinTransitionPolicyForTest()}}}}
	device := func() map[string]*GroupLiveMetrics {
		return map[string]*GroupLiveMetrics{"Device": {Name: "Device", Transactions: 1}}
	}
	transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
	iteration := func(at time.Duration) TransactionEvent {
		return TransactionEvent{Timestamp: base.Add(at), Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 500}
	}
	judging := []TransactionEvent{
		iteration(-600 * time.Millisecond),
		{Timestamp: base.Add(200 * time.Millisecond), Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 600, PropertyDimensions: transition},
		iteration(1300 * time.Millisecond),
	}
	idle := []TransactionEvent{iteration(-600 * time.Millisecond), iteration(300 * time.Millisecond), iteration(1300 * time.Millisecond)}
	judgingRows := []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 1, Groups: device()},
		{Timestamp: base.Add(time.Second), TotalTx: 2, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0), Groups: device()},
		{Timestamp: base.Add(2 * time.Second), TotalTx: 3, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0), Groups: device()},
	}
	idleRows := []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 1, Groups: device()},
		{Timestamp: base.Add(time.Second), TotalTx: 2, Groups: device()},
		{Timestamp: base.Add(2 * time.Second), TotalTx: 3, Groups: device()},
	}
	for _, exact := range []bool{true, false} {
		dir := filepath.Join(root, strconv.FormatBool(exact))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		bundles := []remoteArchiveBundle{
			builtinRemoteBundle(t, dir, "gen-a", manifest.TestID, []string{"Device"}, judgingRows, judging, exact),
			builtinRemoteBundle(t, dir, "gen-b", manifest.TestID, []string{"Device"}, idleRows, idle, exact),
		}
		dest := filepath.Join(dir, "merged.jsonl")
		if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(dest, bundles, nil, nil, manifest); err != nil {
			t.Fatalf("exact=%v merge: %v", exact, err)
		}
		rows := decodeArchiveSummaryJSONL(t, dest)
		assertSeriesSLA(t, "exact="+strconv.FormatBool(exact), rows, []*[2]int64{nil, {1, 0}, {0, 0}})
		wantEligible, wantMissed := judgedSLACounts(manifest, append(append([]TransactionEvent(nil), judging...), idle...))
		if eligible, missed := seriesSLACounts(rows); eligible != wantEligible || missed != wantMissed {
			t.Fatalf("exact=%v: windows sum to %d/%d, want the verdict's %d/%d", exact, eligible, missed, wantEligible, wantMissed)
		}
	}
}

// archiveSLAVerdictCountsForTransaction sums the archive's SLA results for
// one transaction over every group.
func archiveSLAVerdictCountsForTransaction(manifest *RunArchiveManifest, transaction string) (eligible, missed int64) {
	for _, row := range manifest.TransactionResponseTimeSLAResults {
		if !strings.EqualFold(row.Transaction, transaction) {
			continue
		}
		eligible += row.EligibleSuccessCount
		missed += row.MissedCount
	}
	return eligible, missed
}

// An action selection with no group filter in a run where Web has an authored
// SLA and Device only the built-in: an action whose targets are all the
// built-in's starts at its own first judged transition, even though Web gives
// the run an SLA from the start; an action an authored target covers (Web's
// own, or any action when Web has an authored default) reports SLA from the
// start. Every series sums to that action's verdict.
func TestLocalArchiveActionOnlySeriesInMixedRun(t *testing.T) {
	searchOnly := &dsl.ResolvedTransactionSLAPolicy{
		DefaultRequiredMetPct: dsl.DefaultTransactionSLARequiredMetPct,
		Transactions: map[string]dsl.ResolvedTransactionSLAEntry{
			"search": {Name: "Search", ThresholdMs: float64Pointer(500), ThresholdSource: dsl.TransactionSLASourceScript},
		},
	}
	for _, tc := range []struct {
		name  string
		web   TestGroup
		cases map[string][]*[2]int64
	}{
		{
			name: "Web judges Search only",
			web:  TestGroup{Name: "Web", VUsers: 1, ResolvedTransactionSLA: searchOnly},
			cases: map[string][]*[2]int64{
				"Open cart": {nil, nil, {1, 1}},
				"Search":    {{1, 0}, {0, 0}, {0, 0}},
			},
		},
		{
			name: "Web has an authored default",
			web:  TestGroup{Name: "Web", VUsers: 1, TransactionResponseTimeSLAMs: float64Pointer(500)},
			cases: map[string][]*[2]int64{
				"Open cart": {{0, 0}, {0, 0}, {1, 1}},
				"Search":    {{1, 0}, {0, 0}, {0, 0}},
			},
		},
	} {
		dir := t.TempDir()
		start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
		manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "mixed-action", TransactionsFile: "transactions.jsonl",
			IntervalSummariesFile: "interval_summaries.jsonl", Provenance: RunArchiveProvenance{Groups: []TestGroup{
				tc.web,
				{Name: "Device", VUsers: 1, ResolvedTransactionSLA: builtinTransitionPolicyForTest()},
			}}}
		transition := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionSingle}
		events := []any{
			TransactionEvent{Timestamp: start.Add(-500 * time.Millisecond), TestID: manifest.TestID, Group: "Web", ActionName: "Search", BusinessTransaction: true, Success: true, DurationMs: 100},
			TransactionEvent{Timestamp: start.Add(500 * time.Millisecond), TestID: manifest.TestID, Group: "Device", ActionName: "Device observer", BusinessTransaction: true, Success: true, DurationMs: 300},
			TransactionEvent{Timestamp: start.Add(1500 * time.Millisecond), TestID: manifest.TestID, Group: "Device", ActionName: "Open cart", BusinessTransaction: true, Success: true, DurationMs: 2600, PropertyDimensions: transition},
		}
		groups := func(name string) map[string]*GroupLiveMetrics {
			return map[string]*GroupLiveMetrics{name: {Name: name, Transactions: 1}}
		}
		summaries := []any{
			IntervalSummaryRecord{Timestamp: start, TestID: manifest.TestID, TotalTx: 1, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0), Groups: groups("Web")},
			IntervalSummaryRecord{Timestamp: start.Add(time.Second), TestID: manifest.TestID, TotalTx: 2, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0), Groups: groups("Device")},
			IntervalSummaryRecord{Timestamp: start.Add(2 * time.Second), TestID: manifest.TestID, TotalTx: 3, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(1), Groups: groups("Device")},
		}
		manifest.TransactionCount, manifest.IntervalSummaryCount = int64(len(events)), int64(len(summaries))
		writeJSONL(t, filepath.Join(dir, manifest.TransactionsFile), events...)
		writeJSONL(t, filepath.Join(dir, manifest.IntervalSummariesFile), summaries...)
		if err := applyTransactionResponseTimeSLAs(dir, &manifest); err != nil {
			t.Fatal(err)
		}
		manifestPath := filepath.Join(dir, runArchiveManifestFileName)
		writeJSONL(t, manifestPath, manifest)
		record := &storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: dir, ManifestPath: manifestPath}
		for action, want := range tc.cases {
			items, err := loadArchiveIntervalSummariesForFilters(record, action, groupFilterQuery{})
			if err != nil {
				t.Fatal(err)
			}
			label := tc.name + ", action " + action
			assertSeriesSLA(t, label, items, want)
			wantEligible, wantMissed := archiveSLAVerdictCountsForTransaction(&manifest, action)
			if eligible, missed := seriesSLACounts(items); eligible != wantEligible || missed != wantMissed {
				t.Fatalf("%s: windows sum to %d/%d, want the verdict's %d/%d", label, eligible, missed, wantEligible, wantMissed)
			}
		}
	}
}
