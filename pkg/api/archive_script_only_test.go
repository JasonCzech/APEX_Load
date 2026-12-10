package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// writeReportFixtureArchive writes a minimal archive with the given
// transaction events and interval summaries and returns its record.
func writeReportFixtureArchive(t *testing.T, manifest RunArchiveManifest, events []TransactionEvent, summaries []IntervalSummaryRecord) *storage.RunArchiveRecord {
	t.Helper()
	dir := t.TempDir()
	manifest.TransactionsFile = "transactions.jsonl"
	manifest.ResourceSamplesFile = "resources.jsonl"
	manifest.IntervalSummariesFile = "interval_summaries.jsonl"
	writeLines := func(name string, encode func(*json.Encoder) error) {
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := encode(json.NewEncoder(file)); err != nil {
			file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	writeLines(manifest.TransactionsFile, func(encoder *json.Encoder) error {
		for _, event := range events {
			if err := encoder.Encode(event); err != nil {
				return err
			}
		}
		return nil
	})
	writeLines(manifest.IntervalSummariesFile, func(encoder *json.Encoder) error {
		for _, summary := range summaries {
			if err := encoder.Encode(summary); err != nil {
				return err
			}
		}
		return nil
	})
	if err := os.WriteFile(filepath.Join(dir, manifest.ResourceSamplesFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return &storage.RunArchiveRecord{TestID: manifest.TestID, ArchivePath: dir, ManifestPath: manifestPath}
}

// wrapperFixtureEvents is one iteration per element of wrapperMs: a request,
// the automatic transaction that carries the request's name, and the script
// transaction that wraps it. Iterations are a second apart from start.
func wrapperFixtureEvents(start time.Time, group, wrapper, request string, wrapperMs []float64, failed map[int]bool) []TransactionEvent {
	events := make([]TransactionEvent, 0, 3*len(wrapperMs))
	for index, duration := range wrapperMs {
		at := start.Add(time.Duration(index) * time.Second)
		ok := !failed[index]
		events = append(events,
			TransactionEvent{Timestamp: at, Group: group, ActionName: request, Population: "action", DependencyType: "http", StatusCode: 200, DurationMs: duration - 20, Success: ok},
			TransactionEvent{Timestamp: at, Group: group, ActionName: request, Population: "transaction", BusinessTransaction: true, StatusCode: 200, DurationMs: duration - 10, Success: ok},
			TransactionEvent{Timestamp: at, Group: group, ActionName: wrapper, Population: "transaction", BusinessTransaction: true, DurationMs: duration, Success: ok},
		)
	}
	return events
}

func TestTransactionRowsCarryOrigin(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	events := wrapperFixtureEvents(start, "Pay", "Checkout", "Checkout_POST_pay", []float64{100, 120}, nil)
	// A request seen only after its automatic transaction still marks it.
	events = append(events,
		TransactionEvent{Timestamp: start, Group: "Pay", ActionName: "GET /late", Population: "transaction", BusinessTransaction: true, DurationMs: 30, Success: true},
		TransactionEvent{Timestamp: start.Add(time.Second), Group: "Pay", ActionName: "GET /late", Population: "action", DependencyType: "http", DurationMs: 25, Success: true},
	)
	report, err := buildRunArchiveReport(writeReportFixtureArchive(t, RunArchiveManifest{TestID: "origin"}, events, nil))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"Checkout":          archiveTransactionOriginScript,
		"Checkout_POST_pay": archiveTransactionOriginAutoRequest,
		"GET /late":         archiveTransactionOriginAutoRequest,
	} {
		if got := report.ByTransaction[name].Origin; got != want {
			t.Errorf("by_transaction[%q].origin = %q, want %q", name, got, want)
		}
	}
	if len(report.ByTransaction) != 3 {
		t.Fatalf("by_transaction = %v, want the three named rows", report.ByTransaction)
	}
	// Only named-transaction rows carry an origin.
	for name, stats := range report.ByRequest {
		if stats.Origin != "" {
			t.Errorf("by_request[%q].origin = %q, want none", name, stats.Origin)
		}
	}
	for name, stats := range report.ByAction {
		if stats.Origin != "" {
			t.Errorf("by_action[%q].origin = %q, want none", name, stats.Origin)
		}
	}
	encoded, err := json.Marshal(report.ByTransaction["Checkout"])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"origin":"script"`) {
		t.Fatalf("by_transaction row JSON = %s, want origin script", encoded)
	}
	if encoded, err = json.Marshal(report.ByRequest["Checkout_POST_pay"]); err != nil || strings.Contains(string(encoded), `"origin"`) {
		t.Fatalf("by_request row JSON = %s (%v), want no origin", encoded, err)
	}
}

func TestScriptOnlyPopulationExcludesAutomaticRows(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	completed := start.Add(10 * time.Second)
	// Two script transactions, each wrapping one request. Checkout runs once a
	// second for four seconds; Search runs twice in the third second.
	checkoutMs := []float64{100, 200, 300, 400}
	searchMs := []float64{50, 150}
	events := wrapperFixtureEvents(start.Add(500*time.Millisecond), "Pay", "Checkout", "Checkout_POST_pay", checkoutMs, map[int]bool{3: true})
	events = append(events, wrapperFixtureEvents(start.Add(2500*time.Millisecond), "Browse", "Search", "Search_GET_items", searchMs[:1], nil)...)
	events = append(events, wrapperFixtureEvents(start.Add(2600*time.Millisecond), "Browse", "Search", "Search_GET_items", searchMs[1:], nil)...)
	summaries := make([]IntervalSummaryRecord, 0, 4)
	for second := 1; second <= 4; second++ {
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: start.Add(time.Duration(second) * time.Second), TestID: "script-only"})
	}
	manifest := RunArchiveManifest{TestID: "script-only", CompletedAt: completed, Provenance: RunArchiveProvenance{StartedAt: &start}}
	report, err := buildRunArchiveReport(writeReportFixtureArchive(t, manifest, events, summaries))
	if err != nil {
		t.Fatal(err)
	}

	population := report.MetricPopulations["transaction"]
	if population.Transactions != 12 || population.Errors != 2 {
		t.Fatalf("transaction population = %d records, %d errors; want all 12 recorded rows with 2 errors", population.Transactions, population.Errors)
	}
	// The third second holds one Checkout and two Search iterations: six
	// recorded rows, three of them script transactions.
	if population.PeakTPS != 6 {
		t.Fatalf("transaction population peak = %v, want 6", population.PeakTPS)
	}
	script := population.ScriptOnly
	if script == nil {
		t.Fatal("script_only missing on a run with script transactions")
	}
	if script.Transactions != 6 || script.Errors != 1 {
		t.Fatalf("script_only = %d records, %d errors; want the 6 script transactions with 1 error", script.Transactions, script.Errors)
	}
	scriptMs := sortedGateSamples(append(append([]float64(nil), checkoutMs...), searchMs...))
	for name, pair := range map[string][2]float64{
		"p50": {script.P50Ms, percentileFromSortedSamples(scriptMs, 0.50)},
		"p90": {script.P90Ms, percentileFromSortedSamples(scriptMs, 0.90)},
		"p95": {script.P95Ms, percentileFromSortedSamples(scriptMs, 0.95)},
		"p99": {script.P99Ms, percentileFromSortedSamples(scriptMs, 0.99)},
		"min": {script.MinResponseMs, 50},
		"max": {script.MaxResponseMs, 400},
		"avg": {script.AvgResponseMs, 200},
	} {
		if pair[0] != pair[1] {
			t.Errorf("script_only %s = %v, want %v over the script rows only", name, pair[0], pair[1])
		}
	}
	if script.PercentileQuality != "" {
		t.Errorf("script_only percentile quality = %q, want exact", script.PercentileQuality)
	}
	if script.P95Ms == population.P95Ms {
		t.Errorf("script_only p95 = %v equals the whole population's; the fixture should tell them apart", script.P95Ms)
	}
	if script.PeakTPS != 3 {
		t.Errorf("script_only peak = %v, want 3", script.PeakTPS)
	}
	if script.AverageRate == nil || *script.AverageRate != 0.6 {
		t.Errorf("script_only average rate = %v, want 6 over the 10-second run", script.AverageRate)
	}
	if script.ErrorPct != 100.0/6 {
		t.Errorf("script_only error pct = %v, want one in six", script.ErrorPct)
	}
	// Requests are not a transaction population: nothing to remove from them.
	if report.MetricPopulations["action"].ScriptOnly != nil {
		t.Error("script_only set on the request population")
	}
	for group, breakdown := range report.GroupBreakdown["transaction"] {
		if breakdown.Totals.ScriptOnly != nil {
			t.Errorf("script_only set on group %q totals", group)
		}
	}
}

func TestScriptOnlyPopulationMergeMatchesOnePass(t *testing.T) {
	// Merged script rows must read as if one accumulator had seen every
	// sample, whether the rows are exact or already sketched.
	for _, tc := range []struct {
		name        string
		rows        []int
		wantQuality string
	}{
		{"exact rows", []int{600, 700}, ""},
		{"exact rows past the gate limit", []int{archiveGateExactQuantileLimit - 10, 600}, percentileQualityApproximate},
		{"a sketched row", []int{archiveGateExactQuantileLimit + 500, 600}, percentileQualityApproximate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := newArchiveQuantileBudget()
			onePass := newArchiveGatePopulationAccumulator(newArchiveQuantileBudget())
			named := map[string]*archivePopulationAccumulator{"request": newArchiveGatePopulationAccumulator(budget)}
			named["request"].add(TransactionEvent{DurationMs: 1, Success: true})
			seed := int64(11)
			for index, count := range tc.rows {
				name := string(rune('a' + index))
				named[name] = newArchiveGatePopulationAccumulator(budget)
				for sampleIndex, sample := range gateSweepSamples(seed+int64(index), count, 0.02) {
					event := TransactionEvent{DurationMs: sample, Success: sampleIndex%7 != 0}
					named[name].add(event)
					onePass.add(event)
				}
			}
			requests := map[string]*archivePopulationAccumulator{"request": {}}
			got := archiveScriptOnlyPopulation(named, requests, ArchiveMetricPopulation{}, budget, time.Minute, nil, nil)
			want := onePass.finish(time.Minute)
			if got == nil {
				t.Fatal("script_only missing")
			}
			if got.Transactions != want.Transactions || got.Errors != want.Errors || got.MinResponseMs != want.MinResponseMs || got.MaxResponseMs != want.MaxResponseMs {
				t.Fatalf("merged counts = %+v, want %+v", got.RunArchiveActionStats, want.RunArchiveActionStats)
			}
			if got.P50Ms != want.P50Ms || got.P90Ms != want.P90Ms || got.P95Ms != want.P95Ms || got.P99Ms != want.P99Ms {
				t.Fatalf("merged percentiles = %v/%v/%v/%v, want %v/%v/%v/%v", got.P50Ms, got.P90Ms, got.P95Ms, got.P99Ms, want.P50Ms, want.P90Ms, want.P95Ms, want.P99Ms)
			}
			if got.PercentileQuality != tc.wantQuality || want.PercentileQuality != tc.wantQuality {
				t.Fatalf("percentile quality = %q (one pass %q), want %q", got.PercentileQuality, want.PercentileQuality, tc.wantQuality)
			}
		})
	}
}

func TestScriptOnlyOmittedWithoutScriptRows(t *testing.T) {
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	completed := start.Add(4 * time.Second)
	manifest := RunArchiveManifest{TestID: "no-script", CompletedAt: completed, Provenance: RunArchiveProvenance{StartedAt: &start}}

	// Every named row is an automatic per-request transaction.
	var automatic []TransactionEvent
	for index, duration := range []float64{80, 90, 100} {
		at := start.Add(time.Duration(index) * time.Second)
		automatic = append(automatic,
			TransactionEvent{Timestamp: at, Group: "Pay", ActionName: "POST /pay", Population: "action", DependencyType: "http", DurationMs: duration, Success: true},
			TransactionEvent{Timestamp: at, Group: "Pay", ActionName: "POST /pay", Population: "transaction", BusinessTransaction: true, DurationMs: duration + 5, Success: true},
		)
	}
	report, err := buildRunArchiveReport(writeReportFixtureArchive(t, manifest, automatic, nil))
	if err != nil {
		t.Fatal(err)
	}
	population := report.MetricPopulations["transaction"]
	if population.Transactions != 3 {
		t.Fatalf("transaction population = %d, want the 3 automatic rows", population.Transactions)
	}
	if population.ScriptOnly != nil {
		t.Fatalf("script_only = %+v, want it omitted without script transactions", population.ScriptOnly)
	}
	encoded, err := json.Marshal(report.MetricPopulations)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "script_only") {
		t.Fatalf("metric_populations JSON = %s, want no script_only", encoded)
	}

	// With no automatic rows the script-only totals are the population's own.
	scripted := []TransactionEvent{{Timestamp: start, Group: "Pay", ActionName: "POST /pay", Population: "action", DependencyType: "http", DurationMs: 70, Success: true}}
	for index, duration := range []float64{80, 90, 100} {
		scripted = append(scripted, TransactionEvent{Timestamp: start.Add(time.Duration(index) * time.Second), Group: "Pay", ActionName: "Checkout", Population: "transaction", BusinessTransaction: true, DurationMs: duration, Success: index != 1})
	}
	report, err = buildRunArchiveReport(writeReportFixtureArchive(t, manifest, scripted, nil))
	if err != nil {
		t.Fatal(err)
	}
	population = report.MetricPopulations["transaction"]
	script := population.ScriptOnly
	if script == nil {
		t.Fatal("script_only missing on a run of script transactions only")
	}
	if script.Transactions != population.Transactions || script.Errors != population.Errors || script.P95Ms != population.P95Ms || script.PeakTPS != population.PeakTPS ||
		script.AverageRate == nil || population.AverageRate == nil || *script.AverageRate != *population.AverageRate {
		t.Fatalf("script_only = %+v, want the population's own totals %+v", script, population)
	}
}

func TestScriptOnlyCoversARunWithoutRequestEvents(t *testing.T) {
	// Script transactions and no request events of any kind, classified or
	// not: nothing could have been taken for a script row by mistake, so
	// every row is one.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	var events []TransactionEvent
	for index, duration := range []float64{80, 90, 100} {
		at := start.Add(time.Duration(index) * time.Second)
		events = append(events,
			TransactionEvent{Timestamp: at, Group: "Pay", ActionName: "Checkout", Population: "transaction", BusinessTransaction: true, DurationMs: duration, Success: true},
			TransactionEvent{Timestamp: at, Group: "Pay", ActionName: "Confirm", BusinessTransaction: true, DurationMs: duration + 10, Success: index != 2},
		)
	}
	report, err := buildRunArchiveReport(writeReportFixtureArchive(t, RunArchiveManifest{TestID: "no-requests"}, events, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.ByRequest) != 0 || len(report.ByUnknown) != 0 {
		t.Fatalf("fixture: by_request %v, by_unknown %v; want neither", report.ByRequest, report.ByUnknown)
	}
	for _, name := range []string{"Checkout", "Confirm"} {
		if got := report.ByTransaction[name].Origin; got != archiveTransactionOriginScript {
			t.Errorf("by_transaction[%q].origin = %q, want script", name, got)
		}
	}
	population := report.MetricPopulations["transaction"]
	script := population.ScriptOnly
	if script == nil {
		t.Fatal("script_only missing on a run of script transactions with no requests")
	}
	if script.Transactions != 6 || script.Errors != 1 || script.P95Ms != population.P95Ms || script.MaxResponseMs != 110 {
		t.Fatalf("script_only = %+v, want the population's own six rows", script.RunArchiveActionStats)
	}
}

func TestScriptOnlyOmittedWithoutRequestPopulation(t *testing.T) {
	// A legacy archive whose requests carry no classification: they are
	// unknown records, not the request population, so nothing identifies the
	// automatic rows. Calling every row a script transaction would present the
	// doubled population as script-only.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	var events []TransactionEvent
	for index, duration := range []float64{80, 90, 100} {
		at := start.Add(time.Duration(index) * time.Second)
		events = append(events,
			TransactionEvent{Timestamp: at, Group: "Pay", ActionName: "POST /pay", DurationMs: duration, Success: true},
			TransactionEvent{Timestamp: at, Group: "Pay", ActionName: "POST /pay", BusinessTransaction: true, DurationMs: duration + 5, Success: true},
			TransactionEvent{Timestamp: at, Group: "Pay", ActionName: "Checkout", BusinessTransaction: true, DurationMs: duration + 10, Success: true},
		)
	}
	report, err := buildRunArchiveReport(writeReportFixtureArchive(t, RunArchiveManifest{TestID: "legacy"}, events, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.ByRequest) != 0 || report.ByUnknown["POST /pay"].Transactions != 3 {
		t.Fatalf("fixture: by_request %v, by_unknown %v; want the requests unclassified", report.ByRequest, report.ByUnknown)
	}
	population := report.MetricPopulations["transaction"]
	if population.Transactions != 6 {
		t.Fatalf("transaction population = %d, want the 6 recorded rows", population.Transactions)
	}
	if population.ScriptOnly != nil {
		t.Fatalf("script_only = %+v, want it omitted when automatic rows cannot be recognised", population.ScriptOnly)
	}
	for name, stats := range report.ByTransaction {
		if stats.Origin != "" {
			t.Errorf("by_transaction[%q].origin = %q, want none", name, stats.Origin)
		}
	}
}
