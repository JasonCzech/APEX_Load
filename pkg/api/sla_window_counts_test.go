package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

func floatPtrPR4(v float64) *float64 { return &v }
func int64PtrPR4(v int64) *int64     { return &v }

func TestWindowSLACountsLocalArchiveSumEqualsCumulativeVerdict(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	start := time.Date(2026, time.November, 29, 14, 0, 0, 0, time.UTC)
	policy := dsl.ResolvedTransactionSLAPolicy{
		Transactions: map[string]dsl.ResolvedTransactionSLAEntry{
			"Login": {ThresholdMs: floatPtrPR4(500), RequiredMetPct: floatPtrPR4(95), ThresholdSource: dsl.TransactionSLASourceScript, RequiredMetPctSource: dsl.TransactionSLASourceBuiltin},
		},
	}
	judge := dsl.NewTransactionSLAJudgeFromResolved(policy, 0)
	mc := engine.NewMetricsCollector(20)
	mc.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"Auth": judge})

	test := &ManagedTest{
		ID:     "local-sla-sum",
		Name:   "Local SLA Sum",
		Status: "RUNNING",
		Groups: []TestGroup{{Name: "Auth", VUsers: 2, ResolvedTransactionSLA: &policy}},
	}
	writer, err := newRunArchiveWriter(test, RunArchiveProvenance{StartedAt: &start, Groups: test.Groups})
	if err != nil {
		t.Fatalf("newRunArchiveWriter: %v", err)
	}

	windowResults := [][]*protocol.Result{
		{
			{Group: "Auth", ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 400 * time.Millisecond, StartTime: start},
			{Group: "Auth", ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 700 * time.Millisecond, StartTime: start.Add(10 * time.Millisecond)},
			{Group: "Auth", ActionName: "Browse", BusinessTransaction: true, Success: true, Duration: 800 * time.Millisecond, StartTime: start.Add(20 * time.Millisecond)},
		},
		{
			{Group: "Auth", ActionName: "Login", BusinessTransaction: true, Success: false, Duration: 900 * time.Millisecond, StartTime: start.Add(time.Second)},
			{Group: "Auth", ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 900 * time.Millisecond, StartTime: start.Add(time.Second + 10*time.Millisecond), PropertyDimensions: map[string]string{protocol.BrowserIterationDimension: protocol.IterationCold}},
		},
		{
			{Group: "Auth", ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 500 * time.Millisecond, StartTime: start.Add(2 * time.Second)},
		},
	}

	for i, batch := range windowResults {
		wmc := engine.NewMetricsCollector(20)
		wmc.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"Auth": judge})
		wmc.Start(time.Hour)
		for _, r := range batch {
			wmc.Record(r)
			_ = writer.RecordResult(r)
		}
		wmc.Stop()
		snap, ok := wmc.LatestSnapshot()
		if !ok {
			t.Fatalf("window %d produced no snapshot", i)
		}
		live := buildLiveMetricsFromSnapshot(snap, map[string]int{"Auth": 2})
		live.Timestamp = start.Add(time.Duration(i) * time.Second)
		if err := writer.RecordIntervalSummary(live); err != nil {
			t.Fatalf("RecordIntervalSummary(%d): %v", i, err)
		}
	}

	manifest, err := writer.Finalize("COMPLETE", start.Add(3*time.Second), "", false, false, nil)
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	var manifestDoc RunArchiveManifest
	rawManifest, err := os.ReadFile(manifest.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawManifest, &manifestDoc); err != nil {
		t.Fatal(err)
	}
	if err := applyTransactionResponseTimeSLAs(manifest.ArchivePath, &manifestDoc); err != nil {
		t.Fatalf("applyTransactionResponseTimeSLAs: %v", err)
	}
	verdictMap := make(map[string]TransactionResponseTimeSLAResult)
	for _, r := range manifestDoc.TransactionResponseTimeSLAResults {
		verdictMap[r.Transaction] = r
	}
	loginVerdict := verdictMap["Login"]
	if loginVerdict.EligibleSuccessCount != 3 || loginVerdict.MissedCount != 1 {
		t.Fatalf("manifest verdict Login = %+v, want 3 eligible / 1 missed", loginVerdict)
	}

	summaries, err := readAllArchiveSummariesContext(context.Background(), manifest)
	if err != nil || len(summaries) != 3 {
		t.Fatalf("readAllArchiveSummaries: len=%d err=%v", len(summaries), err)
	}
	var sumFleetEligible, sumFleetMissed, sumLoginEligible, sumLoginMissed int64
	for i, row := range summaries {
		if row.SLAEligible == nil || row.SLAMissed == nil {
			t.Fatalf("interval %d missing fleet SLA counts", i)
		}
		sumFleetEligible += *row.SLAEligible
		sumFleetMissed += *row.SLAMissed
		login := row.Transactions["Login"]
		if login == nil || login.SLAEligible == nil || login.SLAMissed == nil {
			t.Fatalf("interval %d Login missing SLA counts (incl errors-only 0/0): %+v", i, login)
		}
		sumLoginEligible += *login.SLAEligible
		sumLoginMissed += *login.SLAMissed
		if browse := row.Transactions["Browse"]; browse != nil && (browse.SLAEligible != nil || browse.SLAMissed != nil) {
			t.Fatalf("unjudged tx Browse must keep nil SLA counts, got %+v", browse)
		}
	}
	if sumLoginEligible != loginVerdict.EligibleSuccessCount || sumLoginMissed != loginVerdict.MissedCount {
		t.Fatalf("sum(window Login) = (%d/%d), verdict = (%d/%d)", sumLoginEligible, sumLoginMissed, loginVerdict.EligibleSuccessCount, loginVerdict.MissedCount)
	}
	if sumFleetEligible != loginVerdict.EligibleSuccessCount || sumFleetMissed != loginVerdict.MissedCount {
		t.Fatalf("sum(window fleet) = (%d/%d), verdict = (%d/%d)", sumFleetEligible, sumFleetMissed, loginVerdict.EligibleSuccessCount, loginVerdict.MissedCount)
	}
	_ = mc
}

func TestWindowSLACountsDistributedExactPassAndMixedOlderGenerator(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, time.November, 29, 15, 0, 0, 0, time.UTC)
	policy := dsl.ResolvedTransactionSLAPolicy{
		Transactions: map[string]dsl.ResolvedTransactionSLAEntry{
			"Checkout": {ThresholdMs: floatPtrPR4(500), RequiredMetPct: floatPtrPR4(95), ThresholdSource: dsl.TransactionSLASourceScript, RequiredMetPctSource: dsl.TransactionSLASourceBuiltin},
		},
	}
	manifest := &RunArchiveManifest{
		TestID: "dist-sla-run",
		Provenance: RunArchiveProvenance{
			Groups: []TestGroup{{Name: "Buyers", VUsers: 2, ResolvedTransactionSLA: &policy}},
		},
	}

	writeGeneratorBundle := func(name string, includeSLA bool, events []TransactionEvent, summaries []IntervalSummaryRecord) remoteArchiveBundle {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		sumPath := filepath.Join(dir, "interval_summaries.jsonl")
		txPath := filepath.Join(dir, "transactions.jsonl")
		writeJSONL(t, sumPath, func() []any {
			out := make([]any, len(summaries))
			for i := range summaries {
				out[i] = summaries[i]
			}
			return out
		}()...)
		writeJSONL(t, txPath, func() []any {
			out := make([]any, len(events))
			for i := range events {
				out[i] = events[i]
			}
			return out
		}()...)
		manifestBytes, _ := json.Marshal(map[string]any{
			"test_id":                "dist-sla-run",
			"transaction_count":      len(events),
			"interval_summary_count": len(summaries),
			"execution_groups":       []string{"Buyers"},
		})
		return remoteArchiveBundle{
			target:           name,
			manifestData:     manifestBytes,
			manifest:         RunArchiveManifest{TestID: "dist-sla-run", TransactionCount: int64(len(events)), IntervalSummaryCount: int64(len(summaries))},
			summariesPath:    sumPath,
			transactionsPath: txPath,
		}
	}

	eventsA := []TransactionEvent{
		{Timestamp: base.Add(-100 * time.Millisecond), Group: "Buyers", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: 400},
		{Timestamp: base.Add(-50 * time.Millisecond), Group: "Buyers", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: 700},
	}
	eventsB := []TransactionEvent{
		{Timestamp: base.Add(-80 * time.Millisecond), Group: "Buyers", ActionName: "Checkout", BusinessTransaction: true, Success: false, DurationMs: 900},
		{Timestamp: base.Add(800 * time.Millisecond), Group: "Buyers", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: 800},
	}

	modernA := writeGeneratorBundle("gen-a", true, eventsA, []IntervalSummaryRecord{
		{
			Timestamp: base, TotalTx: 2, TotalErrors: 0, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(1),
			Transactions: map[string]*IntervalTransactionMetrics{"Checkout": {Name: "Checkout", Count: 2, TPS: 2, AvgMs: 550, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(1)}},
		},
		{Timestamp: base.Add(time.Second), TotalTx: 2, TotalErrors: 0, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0)},
	})
	modernB := writeGeneratorBundle("gen-b", true, eventsB, []IntervalSummaryRecord{
		{
			Timestamp: base, TotalTx: 0, TotalErrors: 1, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0),
			Transactions: map[string]*IntervalTransactionMetrics{"Checkout": {Name: "Checkout", Count: 1, Errors: 1, AvgMs: 900, SLAEligible: int64PtrPR4(0), SLAMissed: int64PtrPR4(0)}},
		},
		{
			Timestamp: base.Add(time.Second), TotalTx: 1, TotalErrors: 1, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(1),
			Transactions: map[string]*IntervalTransactionMetrics{"Checkout": {Name: "Checkout", Count: 1, TPS: 1, AvgMs: 800, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(1)}},
		},
	})

	exactDest := filepath.Join(root, "exact.jsonl")
	if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(exactDest, []remoteArchiveBundle{modernA, modernB}, nil, nil, manifest); err != nil {
		t.Fatalf("merge modern distributed summaries: %v", err)
	}
	exactRows := decodeArchiveSummaryJSONL(t, exactDest)
	if len(exactRows) != 2 {
		t.Fatalf("exact rows len = %d, want 2", len(exactRows))
	}
	var exactEligible, exactMissed int64
	for i, row := range exactRows {
		if row.SLAEligible == nil || row.SLAMissed == nil {
			t.Fatalf("exact row %d lost fleet SLA counts: %+v", i, row)
		}
		exactEligible += *row.SLAEligible
		exactMissed += *row.SLAMissed
	}
	// Cumulative verdict across all 4 raw events: 3 eligible (400, 700, 800), 2 missed (700, 800).
	if exactEligible != 3 || exactMissed != 2 {
		t.Fatalf("distributed exact sum = (%d/%d), want (3/2)", exactEligible, exactMissed)
	}

	// Mixed fleet with one older generator (missing SLA counts): exact pass and live merge both yield nil (absent).
	olderB := writeGeneratorBundle("gen-b-old", false, eventsB, []IntervalSummaryRecord{
		{Timestamp: base, TotalTx: 0, TotalErrors: 1, Transactions: map[string]*IntervalTransactionMetrics{"Checkout": {Name: "Checkout", Count: 1, Errors: 1, AvgMs: 900}}},
		{Timestamp: base.Add(time.Second), TotalTx: 1, TotalErrors: 1, Transactions: map[string]*IntervalTransactionMetrics{"Checkout": {Name: "Checkout", Count: 1, TPS: 1, AvgMs: 800}}},
	})
	mixedDest := filepath.Join(root, "mixed.jsonl")
	if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(mixedDest, []remoteArchiveBundle{modernA, olderB}, nil, nil, manifest); err != nil {
		t.Fatalf("merge mixed distributed summaries: %v", err)
	}
	for i, row := range decodeArchiveSummaryJSONL(t, mixedDest) {
		if row.SLAEligible != nil || row.SLAMissed != nil {
			t.Fatalf("mixed-version archived row %d must keep nil fleet SLA counts, got %+v", i, row)
		}
		if tx := row.Transactions["Checkout"]; tx != nil && (tx.SLAEligible != nil || tx.SLAMissed != nil) {
			t.Fatalf("mixed-version archived tx %d must keep nil SLA counts, got %+v", i, tx)
		}
	}

	// Live merge mixed version check: modern peer + older peer (TransactionSLACountsVersion == 0) clears SLA counts.
	combined, _, _ := aggregateDistributedMetricsBatches("dist-sla-run", map[string]generatorrpc.MetricsBatch{
		"gen-a": {
			TestID: "dist-sla-run", TimestampUnixMs: base.UnixMilli(), WindowMs: 1000,
			TransactionSLACountsVersion: generatorrpc.CurrentTransactionSLACountsVersion,
			GroupTransactionsVersion:    generatorrpc.CurrentGroupTransactionsVersion,
			SLAEligible:                 int64PtrPR4(2), SLAMissed: int64PtrPR4(1),
			FleetMetrics:       &generatorrpc.MetricAggregate{Name: "fleet", Count: 2, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(1)},
			TransactionMetrics: []generatorrpc.MetricAggregate{{Name: "Checkout", Count: 2, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(1)}},
			Groups:             []generatorrpc.GroupMetric{{Name: "Buyers", ActiveVUsers: 1, Metrics: &generatorrpc.MetricAggregate{Count: 2}}},
		},
		"gen-b-old": {
			TestID: "dist-sla-run", TimestampUnixMs: base.UnixMilli(), WindowMs: 1000,
			TransactionSLACountsVersion: 0,
			FleetMetrics:                &generatorrpc.MetricAggregate{Name: "fleet", Count: 1, Errors: 1},
			TransactionMetrics:          []generatorrpc.MetricAggregate{{Name: "Checkout", Count: 1, Errors: 1}},
			Groups:                      []generatorrpc.GroupMetric{{Name: "Buyers", ActiveVUsers: 1, Metrics: &generatorrpc.MetricAggregate{Count: 1, Errors: 1}}},
		},
	})
	if combined.TransactionSLACountsVersion != 0 || combined.SLAEligible != nil || combined.SLAMissed != nil {
		t.Fatalf("mixed-version live batch must clear SLA counts, got %+v", combined)
	}
	if len(combined.TransactionMetrics) != 1 || combined.TransactionMetrics[0].SLAEligible != nil || combined.TransactionMetrics[0].SLAMissed != nil {
		t.Fatalf("mixed-version live tx aggregate must clear SLA counts, got %+v", combined.TransactionMetrics)
	}
}

func TestArchiveFilteredReadDownsamplerPrunedReopenAndNonSLAByteIdentity(t *testing.T) {
	// 1. Non-SLA interval omits sla_eligible/sla_missed completely in JSON.
	raw, err := json.Marshal(IntervalSummaryRecord{
		Timestamp: time.Date(2026, time.November, 29, 10, 0, 0, 0, time.UTC),
		TestID:    "non-sla",
		TotalTx:   5,
		Transactions: map[string]*IntervalTransactionMetrics{
			"Browse": {Name: "Browse", TPS: 5, Count: 5, AvgMs: 10},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sla_eligible") || strings.Contains(string(raw), "sla_missed") {
		t.Fatalf("non-SLA interval JSON must omit SLA keys: %s", raw)
	}

	// 2. Filtered read + downsampler spike retention + pruned reopen.
	archiveDir := t.TempDir()
	start := time.Date(2026, time.November, 29, 16, 0, 0, 0, time.UTC)
	policyA := dsl.ResolvedTransactionSLAPolicy{
		Transactions: map[string]dsl.ResolvedTransactionSLAEntry{
			"Checkout": {ThresholdMs: floatPtrPR4(300), RequiredMetPct: floatPtrPR4(95)},
		},
	}
	groups := []TestGroup{
		{Name: "GroupA", VUsers: 1, ResolvedTransactionSLA: &policyA},
		{Name: "GroupB", VUsers: 1},
	}
	summaries := make([]any, 40)
	transactions := make([]any, 0, 80)
	for i := 0; i < 40; i++ {
		ts := start.Add(time.Duration(i) * time.Second)
		durA := 100.0
		missed := int64(0)
		if i == 24 {
			durA = 900.0
			missed = 1
		}
		summaries[i] = IntervalSummaryRecord{
			Timestamp: ts, TestID: "sla-filter-ds", TestName: "FilterDS", ActiveVUsers: 2, TPS: 2, TotalTx: int64((i + 1) * 2),
			SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(missed),
			Transactions: map[string]*IntervalTransactionMetrics{
				"Checkout": {Name: "Checkout", TPS: 2, Count: 2, AvgMs: (durA + 500) / 2, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(missed)},
			},
			Groups: map[string]*GroupLiveMetrics{"GroupA": {Name: "GroupA", VUsers: 1}, "GroupB": {Name: "GroupB", VUsers: 1}},
		}
		transactions = append(transactions,
			TransactionEvent{Timestamp: ts, TestID: "sla-filter-ds", Group: "GroupA", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: durA},
			TransactionEvent{Timestamp: ts, TestID: "sla-filter-ds", Group: "GroupB", ActionName: "Checkout", BusinessTransaction: true, Success: true, DurationMs: 500},
		)
	}
	writeJSONL(t, filepath.Join(archiveDir, "interval_summaries.jsonl"), summaries...)
	writeJSONL(t, filepath.Join(archiveDir, "transactions.jsonl"), transactions...)
	manifest := RunArchiveManifest{
		SchemaVersion:         archiveSchemaVersion,
		TestID:                "sla-filter-ds",
		TestName:              "FilterDS",
		Status:                "COMPLETE",
		CompletedAt:           start.Add(time.Minute),
		TransactionsFile:      "transactions.jsonl",
		IntervalSummariesFile: "interval_summaries.jsonl",
		TransactionCount:      int64(len(transactions)),
		IntervalSummaryCount:  40,
		Provenance:            RunArchiveProvenance{StartedAt: &start, Groups: groups},
	}
	manifestBytes, _ := json.Marshal(manifest)
	manifestPath := filepath.Join(archiveDir, runArchiveManifestFileName)
	if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &storage.RunArchiveRecord{
		TestID: "sla-filter-ds", SchemaVersion: archiveSchemaVersion, ArchiveBackend: archiveBackendFilesystem,
		ArchivePath: archiveDir, ManifestPath: manifestPath, ManifestSHA256: sha256BytesHex(manifestBytes), IntervalSummaryCount: 40,
	}

	// Filter to GroupA -> keeps SLA counts (1 eligible, 1 missed at index 24).
	filteredA, err := loadArchiveIntervalSummariesForFiltersContext(context.Background(), rec, "", groupFilterQuery{Names: []string{"GroupA"}, Explicit: true})
	if err != nil || len(filteredA) != 40 {
		t.Fatalf("filteredA len=%d err=%v", len(filteredA), err)
	}
	if row24 := filteredA[24]; row24.SLAEligible == nil || *row24.SLAEligible != 1 || row24.SLAMissed == nil || *row24.SLAMissed != 1 {
		t.Fatalf("filteredA[24] SLA = %v/%v, want 1/1", row24.SLAEligible, row24.SLAMissed)
	}
	// Filter to GroupB (no SLA) -> leaves SLA counts nil.
	filteredB, err := loadArchiveIntervalSummariesForFiltersContext(context.Background(), rec, "", groupFilterQuery{Names: []string{"GroupB"}, Explicit: true})
	if err != nil || len(filteredB) != 40 {
		t.Fatalf("filteredB len=%d err=%v", len(filteredB), err)
	}
	if filteredB[24].SLAEligible != nil || filteredB[24].SLAMissed != nil {
		t.Fatalf("GroupB has no SLA; expected nil SLA counts, got %+v", filteredB[24])
	}

	// Downsampler keeps the isolated SLA miss spike at index 24 even at minArchiveSampleLimit.
	sampled, total, err := loadArchiveIntervalSummariesDownsampled(rec, minArchiveSampleLimit)
	if err != nil || total != 40 {
		t.Fatalf("downsampled err=%v total=%d", err, total)
	}
	sawSpike := false
	for _, s := range sampled {
		if s.SLAMissed != nil && *s.SLAMissed == 1 {
			sawSpike = true
			break
		}
	}
	if !sawSpike {
		t.Fatalf("downsampler dropped SLA miss spike index 24 across %d samples", len(sampled))
	}

	// Live group filter checks attributed subset & unattributed nil safety.
	live := &LiveMetrics{
		SLAEligible: int64PtrPR4(3),
		SLAMissed:   int64PtrPR4(1),
		GroupMetrics: map[string]*GroupLiveMetrics{
			"GroupA": {Name: "GroupA", Transactions: 2},
			"GroupB": {Name: "GroupB", Transactions: 1},
		},
		Transactions: map[string]*TxMetrics{
			"Checkout": {
				Name: "Checkout", Count: 3, Groups: []string{"GroupA", "GroupB"},
				SLAEligible: int64PtrPR4(3), SLAMissed: int64PtrPR4(1),
				ByGroup: map[string]*TransactionGroupShare{
					"GroupA": {Count: 2, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(1)},
					"GroupB": {Count: 1},
				},
			},
		},
	}
	filteredLive := filterLiveMetricsForGroups(live, groupFilterQuery{Names: []string{"GroupA"}, Explicit: true})
	if filteredLive.SLAEligible == nil || *filteredLive.SLAEligible != 2 || filteredLive.SLAMissed == nil || *filteredLive.SLAMissed != 1 {
		t.Fatalf("filterLiveMetricsForGroups(GroupA) SLA = %v/%v, want 2/1", filteredLive.SLAEligible, filteredLive.SLAMissed)
	}
	if tx := filteredLive.Transactions["Checkout"]; tx == nil || tx.SLAEligible == nil || *tx.SLAEligible != 2 || *tx.SLAMissed != 1 {
		t.Fatalf("filteredLive Checkout = %+v", tx)
	}

	// Pruned archive history row reopen restores fleet and per-transaction SLA counts identically.
	var histRow archiveHistoryRow
	rowJSON, _ := json.Marshal(summaries[24])
	if err := json.Unmarshal(rowJSON, &histRow); err != nil {
		t.Fatal(err)
	}
	reopened := archiveHistoryRowToLiveMetrics(&histRow)
	if reopened.SLAEligible == nil || *reopened.SLAEligible != 1 || reopened.SLAMissed == nil || *reopened.SLAMissed != 1 {
		t.Fatalf("reopened SLA = %v/%v, want 1/1", reopened.SLAEligible, reopened.SLAMissed)
	}
	if tx := reopened.Transactions["Checkout"]; tx == nil || tx.SLAEligible == nil || *tx.SLAEligible != 1 || *tx.SLAMissed != 1 {
		t.Fatalf("reopened Checkout tx SLA = %+v, want 1/1", tx)
	}

	// HA takeover / persistence replay restores fleet & per-tx SLA counts identically.
	dbStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "ha_replay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dbStore.Close() }()
	haAt := start.Add(5 * time.Second)
	if err := dbStore.SaveTest(&storage.TestRecord{
		ID:        "ha-sla-run",
		Name:      "HA SLA Replay",
		Status:    "COMPLETE",
		ProjectID: storage.DefaultProjectID,
		StartTime: haAt,
		StartedAt: &haAt,
		Groups:    []any{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := dbStore.SaveHistory("ha-sla-run", haAt, &LiveMetrics{
		Timestamp:   haAt,
		TotalTx:     4,
		SLAEligible: int64PtrPR4(4),
		SLAMissed:   int64PtrPR4(1),
		Transactions: map[string]*TxMetrics{
			"Checkout": {Name: "Checkout", Count: 4, TPS: 4, AvgMs: 350, SLAEligible: int64PtrPR4(4), SLAMissed: int64PtrPR4(1)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	haRunner := NewTestRunner(2, NewHub(), dbStore)
	if window, ok := haRunner.GetTestMetricsWindow("ha-sla-run", nil, 0); !ok || len(window.History) != 1 {
		t.Fatalf("HA replay window = (%+v, ok=%v), want 1 point", window, ok)
	} else {
		pt := window.History[0]
		if pt.SLAEligible == nil || *pt.SLAEligible != 4 || pt.SLAMissed == nil || *pt.SLAMissed != 1 {
			t.Fatalf("HA replay fleet SLA = %v/%v, want 4/1", pt.SLAEligible, pt.SLAMissed)
		}
		if tx := pt.Transactions["Checkout"]; tx == nil || tx.SLAEligible == nil || *tx.SLAEligible != 4 || *tx.SLAMissed != 1 {
			t.Fatalf("HA replay Checkout SLA = %+v, want 4/1", tx)
		}
	}
	_ = math.NaN()
}

func decodeArchiveSummaryJSONL(t *testing.T, path string) []IntervalSummaryRecord {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []IntervalSummaryRecord
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec IntervalSummaryRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		out = append(out, rec)
	}
	return out
}

func TestPR4ReviewFindingRegressions(t *testing.T) {
	t.Run("heterogeneous staggered modern vs zero-attempt legacy and unknown manifest", func(t *testing.T) {
		root := t.TempDir()
		base := time.Date(2026, time.November, 29, 17, 0, 0, 0, time.UTC)
		policyA := dsl.ResolvedTransactionSLAPolicy{
			Transactions: map[string]dsl.ResolvedTransactionSLAEntry{
				"Pay": {ThresholdMs: floatPtrPR4(300), RequiredMetPct: floatPtrPR4(95), ThresholdSource: dsl.TransactionSLASourceScript, RequiredMetPctSource: dsl.TransactionSLASourceBuiltin},
			},
		}
		manifest := &RunArchiveManifest{
			TestID: "het-dist-sla",
			Provenance: RunArchiveProvenance{
				Groups: []TestGroup{
					{Name: "GroupA", VUsers: 1, ResolvedTransactionSLA: &policyA},
					{Name: "GroupB", VUsers: 1},
				},
			},
		}

		makeBundle := func(name string, execGroups []string, events []TransactionEvent, summaries []IntervalSummaryRecord) remoteArchiveBundle {
			dir := filepath.Join(root, name)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			sumPath := filepath.Join(dir, "interval_summaries.jsonl")
			txPath := filepath.Join(dir, "transactions.jsonl")
			var sumAny []any
			for i := range summaries {
				sumAny = append(sumAny, summaries[i])
			}
			writeJSONL(t, sumPath, sumAny...)
			var evAny []any
			for i := range events {
				evAny = append(evAny, events[i])
			}
			writeJSONL(t, txPath, evAny...)
			manifestObj := map[string]any{
				"test_id":                "het-dist-sla",
				"transaction_count":      len(events),
				"interval_summary_count": len(summaries),
			}
			if execGroups != nil {
				manifestObj["execution_groups"] = execGroups
			}
			manifestBytes, _ := json.Marshal(manifestObj)
			return remoteArchiveBundle{
				target: name, manifestData: manifestBytes,
				manifest:         RunArchiveManifest{TestID: "het-dist-sla", TransactionCount: int64(len(events)), IntervalSummaryCount: int64(len(summaries))},
				summariesPath:    sumPath,
				transactionsPath: txPath,
			}
		}

		// Case 1: GroupA finishes at window 1 (2/1), non-SLA GroupB runs alone in window 2 -> window 1 keeps (2,1) & window 2 gets (0,0) (never wiped by GroupB).
		bundleA := makeBundle("gen-a", []string{"GroupA"}, []TransactionEvent{
			{Timestamp: base.Add(-10 * time.Millisecond), Group: "GroupA", ActionName: "Pay", BusinessTransaction: true, Success: true, DurationMs: 100},
			{Timestamp: base.Add(-5 * time.Millisecond), Group: "GroupA", ActionName: "Pay", BusinessTransaction: true, Success: true, DurationMs: 500},
		}, []IntervalSummaryRecord{
			{
				Timestamp: base, TotalTx: 2, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(1),
				Groups:       map[string]*GroupLiveMetrics{"GroupA": {Name: "GroupA", Transactions: 2}},
				Transactions: map[string]*IntervalTransactionMetrics{"Pay": {Name: "Pay", Count: 2, TPS: 2, AvgMs: 300, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(1)}},
			},
		})
		bundleB := makeBundle("gen-b", []string{"GroupB"}, []TransactionEvent{
			{Timestamp: base.Add(-5 * time.Millisecond), Group: "GroupB", ActionName: "Browse", BusinessTransaction: true, Success: true, DurationMs: 50},
			{Timestamp: base.Add(800 * time.Millisecond), Group: "GroupB", ActionName: "Browse", BusinessTransaction: true, Success: true, DurationMs: 60},
		}, []IntervalSummaryRecord{
			{
				Timestamp: base, TotalTx: 1, Groups: map[string]*GroupLiveMetrics{"GroupB": {Name: "GroupB", Transactions: 1}},
				Transactions: map[string]*IntervalTransactionMetrics{"Browse": {Name: "Browse", Count: 1, TPS: 1, AvgMs: 50}},
			},
			{
				Timestamp: base.Add(time.Second), TotalTx: 2, Groups: map[string]*GroupLiveMetrics{"GroupB": {Name: "GroupB", Transactions: 1}},
				Transactions: map[string]*IntervalTransactionMetrics{"Browse": {Name: "Browse", Count: 1, TPS: 1, AvgMs: 60}},
			},
		})
		hetDest := filepath.Join(root, "het.jsonl")
		if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(hetDest, []remoteArchiveBundle{bundleA, bundleB}, nil, nil, manifest); err != nil {
			t.Fatal(err)
		}
		hetRows := decodeArchiveSummaryJSONL(t, hetDest)
		if len(hetRows) != 2 || hetRows[0].SLAEligible == nil || *hetRows[0].SLAEligible != 2 || *hetRows[0].SLAMissed != 1 {
			t.Fatalf("heterogeneous window 0 SLA = %+v, want 2/1", hetRows)
		}
		if hetRows[1].SLAEligible == nil || *hetRows[1].SLAEligible != 0 || *hetRows[1].SLAMissed != 0 {
			t.Fatalf("heterogeneous window 1 (GroupB-only) SLA = %v/%v, want 0/0", hetRows[1].SLAEligible, hetRows[1].SLAMissed)
		}
		if browse := hetRows[1].Transactions["Browse"]; browse != nil && (browse.SLAEligible != nil || browse.SLAMissed != nil) {
			t.Fatalf("unjudged tx Browse must keep nil SLA counts, got %+v", browse)
		}

		// Filtered read on the heterogeneous archive for GroupA must yield (0,0) in window 1, and nil for GroupB.
		recDir := filepath.Join(root, "filtered-het")
		if err := os.MkdirAll(recDir, 0o700); err != nil {
			t.Fatal(err)
		}
		mergedBytes, _ := os.ReadFile(hetDest)
		_ = os.WriteFile(filepath.Join(recDir, "interval_summaries.jsonl"), mergedBytes, 0o600)
		writeJSONL(t, filepath.Join(recDir, "transactions.jsonl"),
			TransactionEvent{Timestamp: base.Add(-10 * time.Millisecond), Group: "GroupA", ActionName: "Pay", BusinessTransaction: true, Success: true, DurationMs: 100},
			TransactionEvent{Timestamp: base.Add(-5 * time.Millisecond), Group: "GroupA", ActionName: "Pay", BusinessTransaction: true, Success: true, DurationMs: 500},
			TransactionEvent{Timestamp: base.Add(800 * time.Millisecond), Group: "GroupB", ActionName: "Browse", BusinessTransaction: true, Success: true, DurationMs: 60},
		)
		recManifest := *manifest
		recManifest.TransactionsFile = "transactions.jsonl"
		recManifest.IntervalSummariesFile = "interval_summaries.jsonl"
		recManifest.IntervalSummaryCount = 2
		mBytes, _ := json.Marshal(recManifest)
		mPath := filepath.Join(recDir, runArchiveManifestFileName)
		_ = os.WriteFile(mPath, mBytes, 0o600)
		hetRec := &storage.RunArchiveRecord{TestID: "het-dist-sla", SchemaVersion: archiveSchemaVersion, ArchiveBackend: archiveBackendFilesystem, ArchivePath: recDir, ManifestPath: mPath, ManifestSHA256: sha256BytesHex(mBytes), IntervalSummaryCount: 2}
		filteredGroupA, err := loadArchiveIntervalSummariesForFiltersContext(context.Background(), hetRec, "", groupFilterQuery{Names: []string{"GroupA"}, Explicit: true})
		if err != nil || len(filteredGroupA) != 2 || filteredGroupA[1].SLAEligible == nil || *filteredGroupA[1].SLAEligible != 0 {
			t.Fatalf("filtered GroupA window 1 must keep explicit 0/0, got %+v (err=%v)", filteredGroupA, err)
		}

		// Case 2: Zero-attempt legacy window 0 (execution_groups: ["GroupA"], SLAEligible: nil) wipes ALL windows to nil.
		legacyZero := makeBundle("gen-legacy-zero", []string{"GroupA"}, []TransactionEvent{
			{Timestamp: base.Add(800 * time.Millisecond), Group: "GroupA", ActionName: "Pay", BusinessTransaction: true, Success: true, DurationMs: 500},
		}, []IntervalSummaryRecord{
			{Timestamp: base.Add(-time.Second), TotalTx: 0, TotalErrors: 0},
			{Timestamp: base.Add(time.Second), TotalTx: 1, TotalErrors: 0},
		})
		legacyZeroDest := filepath.Join(root, "legacy-zero.jsonl")
		if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(legacyZeroDest, []remoteArchiveBundle{bundleA, legacyZero}, nil, nil, manifest); err != nil {
			t.Fatal(err)
		}
		for i, row := range decodeArchiveSummaryJSONL(t, legacyZeroDest) {
			if row.SLAEligible != nil || row.SLAMissed != nil {
				t.Fatalf("zero-attempt legacy run row %d must have nil SLA counts, got %+v", i, row)
			}
		}

		// Case 3: Bundle missing execution_groups (legacy manifest without field) with TotalTx > 0 & nil SLA wipes ALL windows to nil.
		noExecGroups := makeBundle("gen-no-exec-groups", nil, []TransactionEvent{
			{Timestamp: base.Add(800 * time.Millisecond), Group: "GroupA", ActionName: "Pay", BusinessTransaction: true, Success: true, DurationMs: 500},
		}, []IntervalSummaryRecord{
			{Timestamp: base.Add(time.Second), TotalTx: 1, TotalErrors: 0},
		})
		noExecDest := filepath.Join(root, "no-exec-groups.jsonl")
		if _, err := mergeRemoteArchiveIntervalSummariesWithCoverageAndManifest(noExecDest, []remoteArchiveBundle{bundleA, noExecGroups}, nil, nil, manifest); err != nil {
			t.Fatal(err)
		}
		for i, row := range decodeArchiveSummaryJSONL(t, noExecDest) {
			if row.SLAEligible != nil || row.SLAMissed != nil {
				t.Fatalf("unknown-execution_groups legacy row %d must have nil SLA counts, got %+v", i, row)
			}
		}
	})

	t.Run("distributed terminal lifecycle carry-over preserves prior SLAEligible and SLAMissed", func(t *testing.T) {
		backend := &distributedExecutionBackend{}
		tr := NewTestRunner(2, NewHub(), nil)
		run := &ManagedTest{ID: "dist-terminal-carry", Name: "TerminalCarry", Status: "RUNNING"}
		now := time.Now().UTC().UnixMilli()

		priorGen1 := generatorrpc.MetricsBatch{
			TestID: "dist-terminal-carry", GeneratorID: "gen-1", TimestampUnixMs: now, WindowMs: 1000, BatchSequence: 1,
			TransactionSLACountsVersion: generatorrpc.CurrentTransactionSLACountsVersion,
			GroupTransactionsVersion:    generatorrpc.CurrentGroupTransactionsVersion,
			SLAEligible:                 int64PtrPR4(5), SLAMissed: int64PtrPR4(1),
			FleetMetrics:       &generatorrpc.MetricAggregate{Name: "fleet", Count: 5, SLAEligible: int64PtrPR4(5), SLAMissed: int64PtrPR4(1)},
			TransactionMetrics: []generatorrpc.MetricAggregate{{Name: "Login", Count: 5, SLAEligible: int64PtrPR4(5), SLAMissed: int64PtrPR4(1)}},
			Groups:             []generatorrpc.GroupMetric{{Name: "A", ActiveVUsers: 1, Metrics: &generatorrpc.MetricAggregate{Count: 5}}},
		}
		if !backend.storeRemoteMetricsBatchOnly(tr, run, "gen-1", priorGen1) {
			t.Fatal("failed storing prior gen-1 batch")
		}
		// Terminal COMPLETE batch omits FleetMetrics and SLAEligible/SLAMissed.
		terminalGen1 := generatorrpc.MetricsBatch{
			TestID: "dist-terminal-carry", GeneratorID: "gen-1", TimestampUnixMs: now + 1000, WindowMs: 1000, BatchSequence: 2,
			LifecycleState:              "COMPLETE",
			TransactionSLACountsVersion: generatorrpc.CurrentTransactionSLACountsVersion,
		}
		idleGen2 := generatorrpc.MetricsBatch{
			TestID: "dist-terminal-carry", GeneratorID: "gen-2", TimestampUnixMs: now + 1000, WindowMs: 1000, BatchSequence: 1,
			TransactionSLACountsVersion: generatorrpc.CurrentTransactionSLACountsVersion,
			GroupTransactionsVersion:    generatorrpc.CurrentGroupTransactionsVersion,
			SLAEligible:                 int64PtrPR4(0), SLAMissed: int64PtrPR4(0),
			Groups: []generatorrpc.GroupMetric{{Name: "B", ActiveVUsers: 1}},
		}
		live, _, _, _, _ := backend.applyRemoteMetricsBatchWithFreshness(tr, run, "gen-1", terminalGen1, false)
		_ = backend.storeRemoteMetricsBatchOnly(tr, run, "gen-2", idleGen2)
		live, _, _, _, _ = backend.applyRemoteMetricsBatchWithFreshness(tr, run, "gen-2", idleGen2, true)
		if live == nil || live.SLAEligible == nil || *live.SLAEligible != 5 || live.SLAMissed == nil || *live.SLAMissed != 1 {
			t.Fatalf("terminal carry-over + idle peer fleet SLA = %v/%v, want 5/1", live.SLAEligible, live.SLAMissed)
		}
	})

	t.Run("downsampler preserves both ActiveVUsers and SLA miss spike at minArchiveSampleLimit and keeps 10k tx cap", func(t *testing.T) {
		items := make([]IntervalSummaryRecord, 60)
		start := time.Date(2026, time.November, 29, 18, 0, 0, 0, time.UTC)
		for i := range items {
			items[i] = IntervalSummaryRecord{
				Timestamp:    start.Add(time.Duration(i) * time.Second),
				ActiveVUsers: 5,
				TPS:          10,
				SLAEligible:  int64PtrPR4(10),
				SLAMissed:    int64PtrPR4(0),
				Transactions: map[string]*IntervalTransactionMetrics{
					"Fast": {Name: "Fast", TPS: 10, Count: 10, AvgMs: 20, SLAEligible: int64PtrPR4(10), SLAMissed: int64PtrPR4(0)},
					"Slow": {Name: "Slow", TPS: 2, Count: 2, AvgMs: 100, SLAEligible: int64PtrPR4(2), SLAMissed: int64PtrPR4(0)},
				},
			}
		}
		items[19].SLAMissed = int64PtrPR4(5)
		items[19].Transactions["Slow"].SLAMissed = int64PtrPR4(2)
		items[41].ActiveVUsers = 500

		sampled, err := downsampleIntervalSummaries(items, minArchiveSampleLimit)
		if err != nil {
			t.Fatalf("downsampleIntervalSummaries: %v", err)
		}
		var sawVUsersPeak, sawSLASpike bool
		for _, s := range sampled {
			if s.ActiveVUsers == 500 {
				sawVUsersPeak = true
			}
			if s.SLAMissed != nil && *s.SLAMissed == 5 {
				sawSLASpike = true
			}
		}
		if !sawVUsersPeak || !sawSLASpike {
			t.Fatalf("minArchiveSampleLimit downsampler lost extrema: activeVUsers=%v slaSpike=%v", sawVUsersPeak, sawSLASpike)
		}

		// Full 10,000 distinct transactions with SLA counts must still fit maxArchiveAnalysisDimensions.
		firstByName := make(map[string]int, maxArchiveAnalysisDimensions)
		firstSLA := -1
		txMap := make(map[string]*IntervalTransactionMetrics, maxArchiveAnalysisDimensions)
		for i := 0; i < maxArchiveAnalysisDimensions; i++ {
			name := fmt.Sprintf("tx-%05d", i)
			txMap[name] = &IntervalTransactionMetrics{Name: name, TPS: 1, Count: 1, AvgMs: 10, SLAEligible: int64PtrPR4(1), SLAMissed: int64PtrPR4(0)}
		}
		if err := recordFirstFiniteIntervalTransactionIndexes(firstByName, &firstSLA, &IntervalSummaryRecord{
			SLAEligible: int64PtrPR4(10), SLAMissed: int64PtrPR4(0), Transactions: txMap,
		}, 0); err != nil {
			t.Fatalf("10k transactions with SLA counts rejected by dimension cap: %v", err)
		}
	})

	t.Run("strict group live filter returns nil SLA counts when overflow bucket exists", func(t *testing.T) {
		live := &LiveMetrics{
			SLAEligible:  int64PtrPR4(10),
			SLAMissed:    int64PtrPR4(2),
			GroupMetrics: map[string]*GroupLiveMetrics{"GroupA": {Name: "GroupA"}, "GroupB": {Name: "GroupB"}},
			Transactions: map[string]*TxMetrics{
				"Pay":     {Name: "Pay", Count: 5, Groups: []string{"GroupA"}, SLAEligible: int64PtrPR4(5), SLAMissed: int64PtrPR4(1)},
				"__other__": {Name: "__other__", Count: 5, Groups: []string{"GroupA", "GroupB"}},
			},
		}
		filtered := filterLiveMetricsForGroups(live, groupFilterQuery{Names: []string{"GroupA"}, Explicit: true})
		if filtered.SLAEligible != nil || filtered.SLAMissed != nil {
			t.Fatalf("expected nil SLA counts when strict subset has overflow bucket, got %v/%v", filtered.SLAEligible, filtered.SLAMissed)
		}
	})
}
