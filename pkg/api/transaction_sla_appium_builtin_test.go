package api

import (
	"path/filepath"
	"reflect"
	"sort"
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
