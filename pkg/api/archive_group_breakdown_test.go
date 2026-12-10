package api

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestBuildRunArchiveReportBreaksPopulationsDownByGroup(t *testing.T) {
	tempDir := t.TempDir()
	manifest := RunArchiveManifest{
		TestID:                "test-group-breakdown",
		TestName:              "Group Breakdown Run",
		TransactionsFile:      "transactions.jsonl",
		ResourceSamplesFile:   "resources.jsonl",
		IntervalSummariesFile: "interval_summaries.jsonl",
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	event := func(group, name, population string, durationMs float64, success bool) TransactionEvent {
		return TransactionEvent{Timestamp: time.Now(), TestID: manifest.TestID, TestName: manifest.TestName, Group: group, ActionName: name, Population: population, DurationMs: durationMs, Success: success}
	}
	transactions := []TransactionEvent{
		event("Browse", "Login", "transaction", 100, true),
		event("Browse", "Login", "transaction", 300, false),
		event("Browse", "Search", "transaction", 50, true),
		event("Buy", "Login", "transaction", 200, true),
		event("Buy", "GET /cart", "action", 20, true),
	}
	txFile, err := os.Create(filepath.Join(tempDir, manifest.TransactionsFile))
	if err != nil {
		t.Fatalf("create transactions: %v", err)
	}
	encoder := json.NewEncoder(txFile)
	for _, tx := range transactions {
		if err := encoder.Encode(tx); err != nil {
			t.Fatalf("encode transaction: %v", err)
		}
	}
	if err := txFile.Close(); err != nil {
		t.Fatalf("close transactions: %v", err)
	}
	for _, name := range []string{manifest.ResourceSamplesFile, manifest.IntervalSummariesFile} {
		if err := os.WriteFile(filepath.Join(tempDir, name), nil, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	report, err := buildRunArchiveReport(&storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: tempDir, ManifestPath: filepath.Join(tempDir, "manifest.json")})
	if err != nil {
		t.Fatalf("buildRunArchiveReport returned error: %v", err)
	}
	if len(report.GroupBreakdownTruncated) != 0 {
		t.Fatalf("breakdown truncated for %v, want complete", report.GroupBreakdownTruncated)
	}
	named := report.GroupBreakdown["transaction"]
	browse := named["Browse"]
	if browse.Totals.Transactions != 3 || browse.Totals.Errors != 1 {
		t.Fatalf("Browse totals = %#v, want three transactions, one error", browse.Totals)
	}
	login := browse.Items["Login"]
	if login.Transactions != 2 || login.Errors != 1 || login.AvgResponseMs != 200 || login.ErrorPct != 50 {
		t.Fatalf("Browse/Login = %#v, want two transactions, one error, avg 200", login)
	}
	// The same transaction in another group is its own row.
	if buy := named["Buy"]; buy.Totals.Transactions != 1 || buy.Items["Login"].AvgResponseMs != 200 || len(buy.Items) != 1 {
		t.Fatalf("Buy = %#v, want only its own Login", buy)
	}
	// Requests stay in their own population.
	if requests := report.GroupBreakdown["action"]["Buy"]; requests.Items["GET /cart"].Transactions != 1 {
		t.Fatalf("action breakdown = %#v, want the Buy request", report.GroupBreakdown["action"])
	}
}

func TestArchiveGroupBreakdownTruncatesInsteadOfFailing(t *testing.T) {
	acc := newArchiveGroupBreakdownAccumulator(3)
	acc.add("transaction", TransactionEvent{Group: "A", ActionName: "one", DurationMs: 1, Success: true}, nil)
	acc.add("transaction", TransactionEvent{Group: "A", ActionName: "two", DurationMs: 1, Success: true}, nil)
	// The budget is spent: a new group needs two cells, a new name one.
	acc.add("transaction", TransactionEvent{Group: "B", ActionName: "one", DurationMs: 1, Success: true}, nil)
	acc.add("transaction", TransactionEvent{Group: "A", ActionName: "three", DurationMs: 9, Success: false}, nil)
	// Known pairs still count.
	acc.add("transaction", TransactionEvent{Group: "A", ActionName: "one", DurationMs: 3, Success: true}, nil)
	// Each population has its own budget.
	acc.add("action", TransactionEvent{Group: "B", ActionName: "GET /", DurationMs: 1, Success: true}, nil)
	result, truncated := acc.result(0)
	if len(truncated) != 1 || truncated[0] != "transaction" {
		t.Fatalf("truncated = %v, want [transaction]", truncated)
	}
	if _, ok := result["transaction"]["B"]; ok {
		t.Fatal("group B kept past the limit")
	}
	a := result["transaction"]["A"]
	if _, ok := a.Items["three"]; ok {
		t.Fatal("name three kept past the limit")
	}
	// A dropped name still counts in its group's totals.
	if a.Totals.Transactions != 4 || a.Totals.Errors != 1 || a.Items["one"].Transactions != 2 {
		t.Fatalf("group A = %#v, want four totals with one error and two for one", a)
	}
	if result["action"]["B"].Items["GET /"].Transactions != 1 {
		t.Fatalf("action breakdown = %#v, want its own budget", result["action"])
	}
}

func TestGroupBreakdownAndSLARowsShareQuantiles(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	samples := map[string][]float64{}
	var events []TransactionEvent
	add := func(group, name, population string, seed int64, count int) {
		for _, sample := range gateSweepSamples(seed, count, 0.02) {
			samples[group+"/"+population+"/"+name] = append(samples[group+"/"+population+"/"+name], sample)
			samples[population+"/"+name] = append(samples[population+"/"+name], sample)
			events = append(events, TransactionEvent{Timestamp: start, Group: group, ActionName: name, Population: population, BusinessTransaction: population == "transaction", DurationMs: sample, Success: true})
		}
	}
	// Each row holds more samples than an ordinary accumulator keeps exact and
	// fewer than a gate accumulator does, the range in which the group table
	// used to read a sketch while the SLA rows read exact samples.
	add("Pay", "Checkout_POST_pay", "action", 1, 3000)
	add("Pay", "Checkout_POST_pay", "transaction", 2, 3000)
	add("Pay", "Checkout", "transaction", 3, 3000)
	add("Browse", "Search_GET_items", "action", 4, 2500)
	add("Browse", "Search_GET_items", "transaction", 5, 2500)
	add("Browse", "Search", "transaction", 6, 2500)
	// Login runs in both groups, so each group's row is its own population.
	add("Pay", "Login", "transaction", 7, 1200)
	add("Browse", "Login", "transaction", 8, 800)
	add("Pay", "Login", "transaction", 9, 300)

	record := writeReportFixtureArchive(t, RunArchiveManifest{TestID: "shared-quantiles"}, events, nil)
	report, err := buildRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	attachReportVerdictAndSLA(report)

	type quantiles struct {
		p50, p90, p95, p99 float64
		quality            string
	}
	exactOf := func(key string) quantiles {
		sorted := sortedGateSamples(samples[key])
		return quantiles{percentileFromSortedSamples(sorted, 0.50), percentileFromSortedSamples(sorted, 0.90), percentileFromSortedSamples(sorted, 0.95), percentileFromSortedSamples(sorted, 0.99), ""}
	}
	ofStats := func(stats RunArchiveActionStats) quantiles {
		return quantiles{stats.P50Ms, stats.P90Ms, stats.P95Ms, stats.P99Ms, stats.PercentileQuality}
	}
	groupOf := map[string]string{"Checkout": "Pay", "Checkout_POST_pay": "Pay", "Search": "Browse", "Search_GET_items": "Browse"}
	if len(report.ByTransaction) != len(groupOf)+1 || len(report.SLARows) != len(report.ByTransaction) {
		t.Fatalf("by_transaction has %d rows and sla_rows %d, want %d each", len(report.ByTransaction), len(report.SLARows), len(groupOf)+1)
	}
	for name, group := range groupOf {
		want := exactOf("transaction/" + name)
		row := report.SLARows[name]
		item, ok := report.GroupBreakdown["transaction"][group].Items[name]
		if !ok {
			t.Fatalf("group_breakdown has no %s/%s row", group, name)
		}
		for source, got := range map[string]quantiles{
			"by_transaction":  ofStats(report.ByTransaction[name]),
			"sla_rows":        {row.P50Ms, row.P90Ms, row.P95Ms, row.P99Ms, row.PercentileQuality},
			"group_breakdown": ofStats(item.RunArchiveActionStats),
		} {
			if got != want {
				t.Errorf("%s %s P50-P99 = %+v, want %+v in every table", source, name, got, want)
			}
		}
	}
	// The request population shares its accumulators the same way.
	for name, group := range map[string]string{"Checkout_POST_pay": "Pay", "Search_GET_items": "Browse"} {
		want := exactOf("action/" + name)
		if got := ofStats(report.ByRequest[name]); got != want {
			t.Errorf("by_request %s = %+v, want %+v", name, got, want)
		}
		if got := ofStats(report.GroupBreakdown["action"][group].Items[name].RunArchiveActionStats); got != want {
			t.Errorf("group_breakdown request %s/%s = %+v, want %+v", group, name, got, want)
		}
	}
	// A name in two groups: the per-name row covers both, each group's row
	// only its own events, with its own percentile quality.
	if got, want := ofStats(report.ByTransaction["Login"]), exactOf("transaction/Login"); got != want || report.ByTransaction["Login"].Transactions != 2300 {
		t.Errorf("by_transaction Login = %+v over %d, want %+v over 2300", got, report.ByTransaction["Login"].Transactions, want)
	}
	browse := report.GroupBreakdown["transaction"]["Browse"].Items["Login"]
	if got, want := ofStats(browse.RunArchiveActionStats), exactOf("Browse/transaction/Login"); got != want || browse.Transactions != 800 {
		t.Errorf("Browse/Login = %+v over %d, want its own %+v over 800", got, browse.Transactions, want)
	}
	// Pay's row was the per-name accumulator until Browse ran Login, and holds
	// more samples than an ordinary accumulator keeps exact. It stays exact
	// like the per-name rows, so it agrees with a rule scoped to the group.
	pay := report.GroupBreakdown["transaction"]["Pay"].Items["Login"]
	if got, want := ofStats(pay.RunArchiveActionStats), exactOf("Pay/transaction/Login"); got != want || pay.Transactions != 1500 {
		t.Errorf("Pay/Login = %+v over %d, want its own exact %+v over 1500", got, pay.Transactions, want)
	}
	paySorted := sortedGateSamples(samples["Pay/transaction/Login"])
	if pay.MinResponseMs != paySorted[0] || pay.MaxResponseMs != paySorted[len(paySorted)-1] {
		t.Errorf("Pay/Login min/max = %v/%v, want its own %v/%v", pay.MinResponseMs, pay.MaxResponseMs, paySorted[0], paySorted[len(paySorted)-1])
	}
	manifest := RunArchiveManifest{TestID: "shared-quantiles", TransactionsFile: "transactions.jsonl", Provenance: RunArchiveProvenance{GoalConfig: &GoalConfig{
		TransactionRules: []TransactionSLARule{{Transaction: "Login", Group: "Pay", Metric: "p95_duration_ms", Comparator: "lte", Threshold: pay.P95Ms}},
	}}}
	if err := applyTransactionSLARules(record.ArchivePath, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.TransactionRuleResults) != 1 {
		t.Fatalf("rule results = %+v", manifest.TransactionRuleResults)
	}
	if rule := manifest.TransactionRuleResults[0]; rule.Observed == nil || *rule.Observed != pay.P95Ms || rule.Status != "pass" || rule.PercentileQuality != pay.PercentileQuality {
		t.Errorf("group-scoped rule = %s observed %v (%q), want pass at the group table's p95 %v (%q)", rule.Status, rule.Observed, rule.PercentileQuality, pay.P95Ms, pay.PercentileQuality)
	}
}

func TestGroupBreakdownSplitsASharedCellPastTheCellBudget(t *testing.T) {
	// Group A holds the whole budget. Its cell for "one" is the per-name
	// accumulator until group B, which the budget cannot admit, runs the same
	// name: A's row must not start counting B's events.
	acc := newArchiveGroupBreakdownAccumulator(2)
	named := &archivePopulationAccumulator{}
	add := func(group string, durationMs float64) {
		tx := TransactionEvent{Group: group, ActionName: "one", DurationMs: durationMs, Success: true}
		acc.add("transaction", tx, named)
		named.add(tx)
	}
	add("A", 10)
	add("A", 30)
	add("B", 500)
	add("A", 20)
	result, truncated := acc.result(0)
	if len(truncated) != 1 || truncated[0] != "transaction" {
		t.Fatalf("truncated = %v, want [transaction]", truncated)
	}
	if _, ok := result["transaction"]["B"]; ok {
		t.Fatal("group B kept past the limit")
	}
	one := result["transaction"]["A"].Items["one"]
	if one.Transactions != 3 || one.MaxResponseMs != 30 || one.AvgResponseMs != 20 || one.P50Ms != 20 {
		t.Fatalf("A/one = %+v, want only A's three events", one.RunArchiveActionStats)
	}
	if all := named.finish(0); all.Transactions != 4 || all.MaxResponseMs != 500 {
		t.Fatalf("per-name row = %+v, want all four events", all.RunArchiveActionStats)
	}

	// A name first counted past the budget is never shared afterwards.
	full := newArchiveGroupBreakdownAccumulator(3)
	full.add("transaction", TransactionEvent{Group: "A", ActionName: "one", DurationMs: 1, Success: true}, nil)
	late := &archivePopulationAccumulator{}
	for _, tx := range []TransactionEvent{
		{Group: "B", ActionName: "late", DurationMs: 900, Success: true},
		{Group: "A", ActionName: "late", DurationMs: 5, Success: true},
	} {
		full.add("transaction", tx, late)
		late.add(tx)
	}
	result, _ = full.result(0)
	if row := result["transaction"]["A"].Items["late"]; row.Transactions != 1 || row.MaxResponseMs != 5 {
		t.Fatalf("A/late = %+v, want only A's event", row.RunArchiveActionStats)
	}
}

func TestGroupBreakdownOwnCellsUseTheirOwnQuantileBudget(t *testing.T) {
	// A name that runs in three groups is held four times: once per name and
	// once per group. The group copies must not spend the budget that keeps
	// the per-name tables and the overview exact.
	const perGroup = 3000
	reportBudget := newArchiveQuantileBudget()
	named := newArchiveGatePopulationAccumulator(reportBudget)
	acc := newArchiveGroupBreakdownAccumulator(maxArchiveGroupBreakdownCells)
	groups := []string{"A", "B", "C"}
	for index, group := range groups {
		for _, sample := range gateSweepSamples(int64(31+index), perGroup, 0) {
			tx := TransactionEvent{Group: group, ActionName: "Login", DurationMs: sample, Success: true}
			acc.add("transaction", tx, named)
			named.add(tx)
		}
	}
	extraBytes := func(samples int) int64 {
		return int64(samples-archiveExactQuantileLimit) * archiveGateExactSampleBytes
	}
	if want := archiveGateQuantileBudgetBytes - extraBytes(len(groups)*perGroup); reportBudget.remainingBytes != want {
		t.Fatalf("report budget = %d bytes left, want %d: only the per-name row's samples charged to it", reportBudget.remainingBytes, want)
	}
	if want := archiveGateQuantileBudgetBytes - int64(len(groups))*extraBytes(perGroup); acc.budget.remainingBytes != want {
		t.Fatalf("breakdown budget = %d bytes left, want %d: each group's row charged to it", acc.budget.remainingBytes, want)
	}
	result, _ := acc.result(0)
	for _, group := range groups {
		if row := result["transaction"][group].Items["Login"]; row.Transactions != perGroup || row.PercentileQuality != "" {
			t.Errorf("%s/Login = %d rows, quality %q; want its own %d exact rows", group, row.Transactions, row.PercentileQuality, perGroup)
		}
	}
	if all := named.finish(0); all.Transactions != int64(len(groups)*perGroup) || all.PercentileQuality != "" {
		t.Errorf("per-name row = %d rows, quality %q; want all %d exact", all.Transactions, all.PercentileQuality, len(groups)*perGroup)
	}
}

func TestSLAVerdictUsesDisplayedP95(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	durations := gateSweepSamples(21, 5000, 0)
	exact := percentileFromSortedSamples(sortedGateSamples(durations), 0.95)
	// What the group table showed before it shared the SLA row's accumulator.
	ordinary := &archiveQuantileAccumulator{}
	events := make([]TransactionEvent, 0, len(durations))
	for _, duration := range durations {
		ordinary.Add(duration)
		events = append(events, TransactionEvent{Timestamp: start, Group: "Pay", ActionName: "Checkout", Population: "transaction", BusinessTransaction: true, DurationMs: duration, Success: true})
	}
	sketched := ordinary.Quantile(0.95)
	if sketched == exact {
		t.Fatalf("fixture: the sketch p95 %v equals the exact p95; pick samples that tell them apart", exact)
	}
	between := (exact + sketched) / 2
	betweenKind := "warn"
	if exact > between {
		betweenKind = "fail"
	}
	for _, tc := range []struct {
		name     string
		slaMs    float64
		wantKind string
	}{
		// Between the two values, a table reading the sketch and a verdict
		// reading exact samples would disagree about the same row.
		{"limit between the exact and sketch p95", between, betweenKind},
		{"limit equal to the displayed p95", exact, "warn"},
		{"limit just under the displayed p95", math.Nextafter(exact, 0), "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := RunArchiveManifest{TestID: "displayed-p95", Provenance: RunArchiveProvenance{GoalConfig: &GoalConfig{P95LatencyMs: ptr(tc.slaMs)}}}
			report, err := buildRunArchiveReport(writeReportFixtureArchive(t, manifest, events, nil))
			if err != nil {
				t.Fatal(err)
			}
			attachReportVerdictAndSLA(report)
			row := report.SLARows["Checkout"]
			displayed := report.GroupBreakdown["transaction"]["Pay"].Items["Checkout"]
			if displayed.P95Ms != row.P95Ms || report.ByTransaction["Checkout"].P95Ms != row.P95Ms || row.P95Ms != exact {
				t.Fatalf("p95: group table %v, by_transaction %v, SLA row %v; want %v in all three", displayed.P95Ms, report.ByTransaction["Checkout"].P95Ms, row.P95Ms, exact)
			}
			if displayed.PercentileQuality != row.PercentileQuality {
				t.Fatalf("percentile quality: group table %q, SLA row %q", displayed.PercentileQuality, row.PercentileQuality)
			}
			if row.ResultKind != tc.wantKind {
				t.Fatalf("SLA row result = %q (%s) at limit %v, want %q", row.ResultKind, row.Result, tc.slaMs, tc.wantKind)
			}
			// The verdict follows the number the tables show.
			if breached := displayed.P95Ms > tc.slaMs; breached != (row.ResultKind == "fail") || breached != report.Verdict.Failed {
				t.Fatalf("displayed p95 %v against limit %v: row %q, verdict failed %v", displayed.P95Ms, tc.slaMs, row.ResultKind, report.Verdict.Failed)
			}
		})
	}
}
