package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

type windowedFixtureOptions struct {
	id               string
	withIntervalDist bool
	withExemplars    bool
	start            time.Time
	end              time.Time
}

func buildWindowedArchiveServerFixture(t *testing.T, opts windowedFixtureOptions) (*Server, *storage.RunArchiveRecord) {
	t.Helper()
	server, store := baselineTestServer(t)
	start := opts.start
	if start.IsZero() {
		start = time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	}
	end := opts.end
	if end.IsZero() {
		end = start.Add(40 * time.Second)
	}

	groups := []TestGroup{
		{Name: "2611+ICD+T3", Protocol: "http", VUsers: 10, ScriptID: "icd"},
		{Name: "2611+IDWOL", Protocol: "http", VUsers: 10, ScriptID: "idwol"},
	}
	rtRules := []TransactionResponseTimeSLAResult{
		{
			Transaction:    "InquireCollectionData",
			ThresholdMs:    200,
			RequiredMetPct: 90,
		},
	}
	p := RunArchiveProvenance{
		ProjectID:   storage.DefaultProjectID,
		ScenarioID:  "scenario",
		StartedAt:   &start,
		TotalVUsers: 20,
		Duration:    "40s",
		Groups:      groups,
	}
	manifest := RunArchiveManifest{
		SchemaVersion:                     archiveSchemaVersion,
		TestID:                            opts.id,
		TestName:                          opts.id,
		Status:                            "COMPLETE",
		CreatedAt:                         start,
		CompletedAt:                       end,
		Provenance:                        p,
		InitialProvenance:                 &p,
		TransactionResponseTimeSLAResults: rtRules,
		TransactionsFile:                  "transactions.jsonl",
		ResourceSamplesFile:               "resources.jsonl",
		IntervalSummariesFile:             "interval_summaries.jsonl",
	}
	if opts.withIntervalDist {
		manifest.IntervalDistributionsFile = intervalDistributionsArchiveFileName
	}
	if opts.withExemplars {
		manifest.ExemplarsFile = exemplarsArchiveFileName
	}

	root := t.TempDir()
	writeLines := func(name string, encodeFn func(*json.Encoder) error) {
		t.Helper()
		f, err := os.Create(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		enc := json.NewEncoder(f)
		if err := encodeFn(enc); err != nil {
			t.Fatal(err)
		}
	}

	// Four 10s intervals:
	//   t+10s: group A = 1, group B = 1 -> total 2 VUsers  (fast: 50ms, 100ms)
	//   t+20s: group A = 5, group B = 5 -> total 10 VUsers (mid: 120ms, 150ms)
	//   t+30s: group A = 10, group B = 10 -> total 20 VUsers (breach on ICD: 400ms, IDWOL: 140ms)
	//   t+40s: group A = 10, group B = 10 -> total 20 VUsers (fast again: 80ms, 90ms)
	t1 := start.Add(10 * time.Second)
	t2 := start.Add(20 * time.Second)
	t3 := start.Add(30 * time.Second)
	t4 := start.Add(40 * time.Second)

	eligOne := int64(2)
	missedZero := int64(0)
	missedTwo := int64(2)

	summaries := []IntervalSummaryRecord{
		{
			Timestamp:           t1,
			TestID:              opts.id,
			TestName:            opts.id,
			ActiveVUsers:        2,
			TPS:                 0.4,
			AvgResponseMs:       75,
			ErrorPct:            0,
			TotalTx:             4,
			SampleWindowSeconds: 10,
			Groups: map[string]*GroupLiveMetrics{
				"2611+ICD+T3": {Name: "2611+ICD+T3", VUsers: 1, Transactions: 2, TPS: 0.2, AvgResponseMs: 50},
				"2611+IDWOL":  {Name: "2611+IDWOL", VUsers: 1, Transactions: 2, TPS: 0.2, AvgResponseMs: 100},
			},
			Transactions: map[string]*IntervalTransactionMetrics{
				"InquireCollectionData":        {Count: 2, TPS: 0.2, AvgMs: 50, SLAEligible: &eligOne, SLAMissed: &missedZero},
				"InquireDispatchWorkOrderList": {Count: 2, TPS: 0.2, AvgMs: 100},
			},
			LoadLevels: []ActiveLoadLevel{
				{Group: "2611+ICD+T3", StageIndex: 0, TargetVUsers: 1, Duration: "10s", StartedAt: start},
				{Group: "2611+IDWOL", StageIndex: 0, TargetVUsers: 1, Duration: "10s", StartedAt: start},
			},
		},
		{
			Timestamp:           t2,
			TestID:              opts.id,
			TestName:            opts.id,
			ActiveVUsers:        10,
			TPS:                 0.4,
			AvgResponseMs:       135,
			ErrorPct:            0,
			TotalTx:             4,
			SampleWindowSeconds: 10,
			Groups: map[string]*GroupLiveMetrics{
				"2611+ICD+T3": {Name: "2611+ICD+T3", VUsers: 5, Transactions: 2, TPS: 0.2, AvgResponseMs: 120},
				"2611+IDWOL":  {Name: "2611+IDWOL", VUsers: 5, Transactions: 2, TPS: 0.2, AvgResponseMs: 150},
			},
			Transactions: map[string]*IntervalTransactionMetrics{
				"InquireCollectionData":        {Count: 2, TPS: 0.2, AvgMs: 120, SLAEligible: &eligOne, SLAMissed: &missedZero},
				"InquireDispatchWorkOrderList": {Count: 2, TPS: 0.2, AvgMs: 150},
			},
			LoadLevels: []ActiveLoadLevel{
				{Group: "2611+ICD+T3", StageIndex: 1, TargetVUsers: 5, Duration: "10s", StartedAt: t1},
				{Group: "2611+IDWOL", StageIndex: 1, TargetVUsers: 5, Duration: "10s", StartedAt: t1},
			},
		},
		{
			Timestamp:           t3,
			TestID:              opts.id,
			TestName:            opts.id,
			ActiveVUsers:        20,
			TPS:                 0.4,
			AvgResponseMs:       270,
			ErrorPct:            25,
			TotalTx:             4,
			TotalErrors:         1,
			SampleWindowSeconds: 10,
			Groups: map[string]*GroupLiveMetrics{
				"2611+ICD+T3": {Name: "2611+ICD+T3", VUsers: 10, Transactions: 2, Errors: 1, TPS: 0.2, AvgResponseMs: 400},
				"2611+IDWOL":  {Name: "2611+IDWOL", VUsers: 10, Transactions: 2, Errors: 0, TPS: 0.2, AvgResponseMs: 140},
			},
			Transactions: map[string]*IntervalTransactionMetrics{
				"InquireCollectionData":        {Count: 2, Errors: 1, TPS: 0.2, AvgMs: 400, SLAEligible: &eligOne, SLAMissed: &missedTwo},
				"InquireDispatchWorkOrderList": {Count: 2, Errors: 0, TPS: 0.2, AvgMs: 140},
			},
			LoadLevels: []ActiveLoadLevel{
				{Group: "2611+ICD+T3", StageIndex: 2, TargetVUsers: 10, Duration: "20s", StartedAt: t2},
				{Group: "2611+IDWOL", StageIndex: 2, TargetVUsers: 10, Duration: "20s", StartedAt: t2},
			},
		},
		{
			Timestamp:           t4,
			TestID:              opts.id,
			TestName:            opts.id,
			ActiveVUsers:        20,
			TPS:                 0.4,
			AvgResponseMs:       85,
			ErrorPct:            0,
			TotalTx:             4,
			SampleWindowSeconds: 10,
			Groups: map[string]*GroupLiveMetrics{
				"2611+ICD+T3": {Name: "2611+ICD+T3", VUsers: 10, Transactions: 2, TPS: 0.2, AvgResponseMs: 80},
				"2611+IDWOL":  {Name: "2611+IDWOL", VUsers: 10, Transactions: 2, TPS: 0.2, AvgResponseMs: 90},
			},
			Transactions: map[string]*IntervalTransactionMetrics{
				"InquireCollectionData":        {Count: 2, TPS: 0.2, AvgMs: 80, SLAEligible: &eligOne, SLAMissed: &missedZero},
				"InquireDispatchWorkOrderList": {Count: 2, TPS: 0.2, AvgMs: 90},
			},
			LoadLevels: []ActiveLoadLevel{
				{Group: "2611+ICD+T3", StageIndex: 2, TargetVUsers: 10, Duration: "20s", StartedAt: t2},
				{Group: "2611+IDWOL", StageIndex: 2, TargetVUsers: 10, Duration: "20s", StartedAt: t2},
			},
		},
	}

	txEvents := []TransactionEvent{
		// t1 (t+5s inside interval 1 ending t1)
		{EventID: "e1", Timestamp: t1.Add(-2 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 50},
		{EventID: "e2", Timestamp: t1.Add(-1 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 50},
		{EventID: "e3", Timestamp: t1.Add(-2 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 100},
		{EventID: "e4", Timestamp: t1.Add(-1 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 100},
		{EventID: "r1", Timestamp: t1.Add(-1 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "POST /icd", Population: "action", SourceTransaction: "InquireCollectionData", Success: true, DurationMs: 40},
		// t2 (VUsers=10 total, 5 per group)
		{EventID: "e5", Timestamp: t2.Add(-2 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 120},
		{EventID: "e6", Timestamp: t2.Add(-1 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 120},
		{EventID: "e7", Timestamp: t2.Add(-2 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 150},
		{EventID: "e8", Timestamp: t2.Add(-1 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 150},
		{EventID: "r2", Timestamp: t2.Add(-1 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "POST /idwol", Population: "action", SourceTransaction: "InquireDispatchWorkOrderList", Success: true, DurationMs: 110},
		// t3 (VUsers=20 total, 10 per group, 1 error on ICD)
		{EventID: "e9", Timestamp: t3.Add(-2 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 400},
		{EventID: "e10", Timestamp: t3.Add(-1 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: false, StatusCode: 500, ErrorMessage: "upstream timeout", DurationMs: 400},
		{EventID: "e11", Timestamp: t3.Add(-2 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 140},
		{EventID: "e12", Timestamp: t3.Add(-1 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 140},
		{EventID: "r3", Timestamp: t3.Add(-1 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "POST /icd", Population: "action", SourceTransaction: "InquireCollectionData", Success: false, StatusCode: 500, ErrorMessage: "upstream timeout", DurationMs: 390},
		// t4 (VUsers=20 total, 10 per group, fast)
		{EventID: "e13", Timestamp: t4.Add(-2 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 80},
		{EventID: "e14", Timestamp: t4.Add(-1 * time.Second), TestID: opts.id, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 80},
		{EventID: "e15", Timestamp: t4.Add(-2 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 90},
		{EventID: "e16", Timestamp: t4.Add(-1 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "InquireDispatchWorkOrderList", Population: "transaction", Success: true, DurationMs: 90},
		{EventID: "r4", Timestamp: t4.Add(-1 * time.Second), TestID: opts.id, Group: "2611+IDWOL", ActionName: "POST /idwol", Population: "action", SourceTransaction: "InquireDispatchWorkOrderList", Success: true, DurationMs: 70},
	}

	resources := []ResourceSample{
		{Timestamp: t1, ActiveVUsers: 2, CPUProcessPct: 12, MemProcessMB: 100},
		{Timestamp: t2, ActiveVUsers: 10, CPUProcessPct: 24, MemProcessMB: 120},
		{Timestamp: t3, ActiveVUsers: 20, CPUProcessPct: 88, MemProcessMB: 210},
		{Timestamp: t4, ActiveVUsers: 20, CPUProcessPct: 45, MemProcessMB: 180},
	}

	manifest.TransactionCount = int64(len(txEvents))
	manifest.ResourceSampleCount = int64(len(resources))
	manifest.IntervalSummaryCount = int64(len(summaries))

	if opts.withIntervalDist {
		icdErrMetric := latencyMetric(400, 400)
		icdErrMetric.Errors = 1
		reqErrMetric := latencyMetric(390)
		reqErrMetric.Errors = 1

		distRecords := []IntervalDistributionRecord{
			{
				Schema: intervalDistributionSchema, Timestamp: t1, WindowSeconds: 10, Source: intervalDistributionSourceNative, EvidenceVersion: 3, DigestUnit: intervalDistributionDigestUnit,
				Dimensions: map[string]map[string]IntervalDistributionMetric{
					"transaction": {"InquireCollectionData": latencyMetric(50, 50), "InquireDispatchWorkOrderList": latencyMetric(100, 100)},
					"action":      {"POST /icd": latencyMetric(40)},
				},
			},
			{
				Schema: intervalDistributionSchema, Timestamp: t2, WindowSeconds: 10, Source: intervalDistributionSourceNative, EvidenceVersion: 3, DigestUnit: intervalDistributionDigestUnit,
				Dimensions: map[string]map[string]IntervalDistributionMetric{
					"transaction": {"InquireCollectionData": latencyMetric(120, 120), "InquireDispatchWorkOrderList": latencyMetric(150, 150)},
					"action":      {"POST /idwol": latencyMetric(110)},
				},
			},
			{
				Schema: intervalDistributionSchema, Timestamp: t3, WindowSeconds: 10, Source: intervalDistributionSourceNative, EvidenceVersion: 3, DigestUnit: intervalDistributionDigestUnit,
				Dimensions: map[string]map[string]IntervalDistributionMetric{
					"transaction": {"InquireCollectionData": icdErrMetric, "InquireDispatchWorkOrderList": latencyMetric(140, 140)},
					"action":      {"POST /icd": reqErrMetric},
				},
			},
			{
				Schema: intervalDistributionSchema, Timestamp: t4, WindowSeconds: 10, Source: intervalDistributionSourceNative, EvidenceVersion: 3, DigestUnit: intervalDistributionDigestUnit,
				Dimensions: map[string]map[string]IntervalDistributionMetric{
					"transaction": {"InquireCollectionData": latencyMetric(80, 80), "InquireDispatchWorkOrderList": latencyMetric(90, 90)},
					"action":      {"POST /idwol": latencyMetric(70)},
				},
			},
		}
		manifest.IntervalDistributionCount = int64(len(distRecords))
		writeLines(manifest.IntervalDistributionsFile, func(enc *json.Encoder) error {
			for _, rec := range distRecords {
				if err := enc.Encode(rec); err != nil {
					return err
				}
			}
			return nil
		})
	}

	if opts.withExemplars {
		exemplars := []ArchiveExemplar{
			{Schema: exemplarSchema, Population: "transaction", Group: "2611+ICD+T3", Name: "InquireCollectionData", IntervalStart: start, IntervalEnd: t1, Reason: "near_median", TraceID: "trace-1", DurationMs: 50, Success: true, Timestamp: t1.Add(-1 * time.Second)},
			{Schema: exemplarSchema, Population: "transaction", Group: "2611+IDWOL", Name: "InquireDispatchWorkOrderList", IntervalStart: t1, IntervalEnd: t2, Reason: "near_median", TraceID: "trace-2", DurationMs: 150, Success: true, Timestamp: t2.Add(-1 * time.Second)},
			{Schema: exemplarSchema, Population: "transaction", Group: "2611+ICD+T3", Name: "InquireCollectionData", IntervalStart: t2, IntervalEnd: t3, Reason: "error", TraceID: "trace-3", DurationMs: 400, Success: false, StatusCode: 500, Timestamp: t3.Add(-1 * time.Second)},
			{Schema: exemplarSchema, Population: "transaction", Group: "2611+IDWOL", Name: "InquireDispatchWorkOrderList", IntervalStart: t2, IntervalEnd: t3, Reason: "slowest_success", TraceID: "trace-4", DurationMs: 140, Success: true, Timestamp: t3.Add(-2 * time.Second)},
		}
		writeLines(manifest.ExemplarsFile, func(enc *json.Encoder) error {
			for _, ex := range exemplars {
				if err := enc.Encode(ex); err != nil {
					return err
				}
			}
			return nil
		})
	}

	writeLines(runArchiveManifestFileName, func(enc *json.Encoder) error { return enc.Encode(manifest) })
	writeLines(manifest.TransactionsFile, func(enc *json.Encoder) error {
		for _, tx := range txEvents {
			if err := enc.Encode(tx); err != nil {
				return err
			}
		}
		return nil
	})
	writeLines(manifest.ResourceSamplesFile, func(enc *json.Encoder) error {
		for _, res := range resources {
			if err := enc.Encode(res); err != nil {
				return err
			}
		}
		return nil
	})
	writeLines(manifest.IntervalSummariesFile, func(enc *json.Encoder) error {
		for _, sum := range summaries {
			if err := enc.Encode(sum); err != nil {
				return err
			}
		}
		return nil
	})

	test := &ManagedTest{
		ID:          opts.id,
		Name:        opts.id,
		ProjectID:   storage.DefaultProjectID,
		ScenarioID:  "scenario",
		Status:      "COMPLETE",
		Groups:      groups,
		TotalVUsers: 20,
		DurationStr: "40s",
		CreatedAt:   start,
		StartedAt:   &start,
		EndedAt:     &end,
	}
	if err := store.SaveTest(&storage.TestRecord{
		ID:         opts.id,
		Name:       opts.id,
		ProjectID:  storage.DefaultProjectID,
		ScenarioID: "scenario",
		Status:     "COMPLETE",
		Groups:     []any{},
		StartTime:  start,
	}); err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{
		TestID:               opts.id,
		SchemaVersion:        archiveSchemaVersion,
		ArchivePath:          root,
		ManifestPath:         filepath.Join(root, runArchiveManifestFileName),
		CreatedAt:            start,
		CompletedAt:          end,
		TransactionCount:     int64(len(txEvents)),
		ResourceSampleCount:  int64(len(resources)),
		IntervalSummaryCount: int64(len(summaries)),
	}
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	server.runner.tests[opts.id] = test
	server.runner.archives[opts.id] = record
	return server, record
}

func TestArchiveReportWindowAndVUsersScoping(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	for _, withDist := range []bool{true, false} {
		name := "row_fallback"
		if withDist {
			name = "sketch_backed"
		}
		t.Run(name, func(t *testing.T) {
			server, record := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
				id:               "win-" + name,
				withIntervalDist: withDist,
				start:            start,
			})

			// 1. Prime whole-run report cache and verify un-filtered totals.
			baseReply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/"+record.TestID+"/archive/report", nil)
			if baseReply.Code != http.StatusOK {
				t.Fatalf("base report failed: status=%d body=%s", baseReply.Code, baseReply.Body.String())
			}
			var baseReport RunArchiveReport
			if err := json.Unmarshal(baseReply.Body.Bytes(), &baseReport); err != nil {
				t.Fatal(err)
			}
			if baseReport.Overview.Transactions != 20 || baseReport.Overview.Errors != 2 {
				t.Fatalf("unexpected whole-run overview totals: tx=%d err=%d", baseReport.Overview.Transactions, baseReport.Overview.Errors)
			}
			if baseReport.MetricPopulations["transaction"].Transactions != 16 || baseReport.MetricPopulations["transaction"].Errors != 1 {
				t.Fatalf("unexpected whole-run tx population totals: %+v", baseReport.MetricPopulations["transaction"])
			}

			// 2. Time-window request [t+15s, t+30s] captures intervals t2 (10 VUsers) and t3 (20 VUsers).
			// In t2+t3: 8 tx rows + 2 request rows = 10 total, 2 errors (1 tx + 1 req); tx population = 8, 1 err.
			from := start.Add(15 * time.Second).Format(time.RFC3339)
			to := start.Add(30 * time.Second).Format(time.RFC3339)
			winReply := timeslotRequest(t, server, http.MethodGet,
				fmt.Sprintf("/api/v1/tests/%s/archive/report?from=%s&to=%s", record.TestID, from, to), nil)
			if winReply.Code != http.StatusOK {
				t.Fatalf("windowed report failed: status=%d body=%s", winReply.Code, winReply.Body.String())
			}
			var winReport RunArchiveReport
			if err := json.Unmarshal(winReply.Body.Bytes(), &winReport); err != nil {
				t.Fatal(err)
			}
			if winReport.Overview.Transactions != 10 || winReport.Overview.Errors != 2 {
				t.Fatalf("windowed overview totals: got tx=%d err=%d, want 10 and 2", winReport.Overview.Transactions, winReport.Overview.Errors)
			}
			if winReport.MetricPopulations["transaction"].Transactions != 8 || winReport.MetricPopulations["transaction"].Errors != 1 {
				t.Fatalf("windowed tx population: got %+v, want 8 tx 1 err", winReport.MetricPopulations["transaction"])
			}
			if len(winReport.SummaryTimeline) != 2 {
				t.Fatalf("windowed summary timeline points = %d, want 2", len(winReport.SummaryTimeline))
			}

			// 3. Deduplicated VUser group filter: repeating 2611+ICD+T3 must NOT double-count VUsers!
			// With 2611+ICD+T3 selected alone (max 10 VUsers), [4, 6] VUsers matches only t2 (5 VUsers -> 4 tx + 1 req = 5 total, 0 errors).
			// Passing both 2611+ICD+T3 (x2) and 2611+IDWOL sums them once each (5+5=10 at t2, 10+10=20 at t3),
			// so vusers_min=15&vusers_max=20 matches t3 & t4 (8 tx + 2 req = 10 total, 2 errors, CPU peak 88%).
			singleGroupReply := timeslotRequest(t, server, http.MethodGet,
				fmt.Sprintf("/api/v1/tests/%s/archive/report?vusers_min=4&vusers_max=6&vuser_group=2611%%2BICD%%2BT3&vuser_group=2611%%2BICD%%2BT3", record.TestID), nil)
			if singleGroupReply.Code != http.StatusOK {
				t.Fatalf("single-group VUsers report failed: status=%d body=%s", singleGroupReply.Code, singleGroupReply.Body.String())
			}
			var singleGroupReport RunArchiveReport
			if err := json.Unmarshal(singleGroupReply.Body.Bytes(), &singleGroupReport); err != nil {
				t.Fatal(err)
			}
			if singleGroupReport.Overview.Transactions != 5 || singleGroupReport.Overview.Errors != 0 {
				t.Fatalf("single-group [4..6] VUsers totals: got tx=%d err=%d, want 5 and 0", singleGroupReport.Overview.Transactions, singleGroupReport.Overview.Errors)
			}
			if singleGroupReport.Overview.PeakActiveVUsers != 5 {
				t.Fatalf("single-group [4..6] PeakActiveVUsers = %d, want 5", singleGroupReport.Overview.PeakActiveVUsers)
			}

			twoGroupReply := timeslotRequest(t, server, http.MethodGet,
				fmt.Sprintf("/api/v1/tests/%s/archive/report?vusers_min=15&vusers_max=20&vuser_group=2611%%2BICD%%2BT3&vuser_group=2611%%2BIDWOL&vuser_group=2611%%2BICD%%2BT3", record.TestID), nil)
			if twoGroupReply.Code != http.StatusOK {
				t.Fatalf("two-group VUsers report failed: status=%d body=%s", twoGroupReply.Code, twoGroupReply.Body.String())
			}
			var twoGroupReport RunArchiveReport
			if err := json.Unmarshal(twoGroupReply.Body.Bytes(), &twoGroupReport); err != nil {
				t.Fatal(err)
			}
			if twoGroupReport.Overview.Transactions != 10 || twoGroupReport.Overview.Errors != 2 {
				t.Fatalf("two-group [15..20] VUsers totals: got tx=%d err=%d, want 10 and 2", twoGroupReport.Overview.Transactions, twoGroupReport.Overview.Errors)
			}
			if twoGroupReport.MetricPopulations["transaction"].Transactions != 8 || twoGroupReport.MetricPopulations["transaction"].Errors != 1 {
				t.Fatalf("two-group tx population: got %+v, want 8 tx 1 err", twoGroupReport.MetricPopulations["transaction"])
			}
			if twoGroupReport.ResourcePeaks.CPUProcessPct != 88 {
				t.Fatalf("two-group [15..20] CPUProcessPct = %.1f, want 88", twoGroupReport.ResourcePeaks.CPUProcessPct)
			}
			if len(twoGroupReport.TransactionResponseTimeSLAResults) != 1 || twoGroupReport.TransactionResponseTimeSLAResults[0].MissedCount == 0 {
				t.Fatalf("expected window-scoped RT SLA missed count > 0, got %+v", twoGroupReport.TransactionResponseTimeSLAResults)
			}

			// 4. Whole-run cache must remain unpolluted after scoped queries.
			cachedAfter := server.archiveReadCaches().reports.peek(runArchiveReportCacheKey(record))
			if cachedAfter == nil || cachedAfter.Overview.Transactions != 20 {
				t.Fatalf("whole-run cached report mutated! got %+v", cachedAfter)
			}
		})
	}
}

func TestArchiveWindowQueryValidation(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	server, record := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
		id:               "win-validation",
		withIntervalDist: true,
		withExemplars:    true,
		start:            start,
	})

	cases := []struct {
		name string
		path string
	}{
		{
			name: "report to before from",
			path: fmt.Sprintf("/api/v1/tests/%s/archive/report?from=%s&to=%s", record.TestID, start.Add(20*time.Second).Format(time.RFC3339), start.Add(10*time.Second).Format(time.RFC3339)),
		},
		{
			name: "report vusers_min exceeds vusers_max",
			path: fmt.Sprintf("/api/v1/tests/%s/archive/report?vusers_min=20&vusers_max=10", record.TestID),
		},
		{
			name: "report negative vusers_min",
			path: fmt.Sprintf("/api/v1/tests/%s/archive/report?vusers_min=-1", record.TestID),
		},
		{
			name: "latency distribution invalid population",
			path: fmt.Sprintf("/api/v1/tests/%s/archive/latency-distribution?population=bogus", record.TestID),
		},
		{
			name: "exemplars vusers_min exceeds vusers_max",
			path: fmt.Sprintf("/api/v1/tests/%s/archive/exemplars?vusers_min=9&vusers_max=2", record.TestID),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply := timeslotRequest(t, server, http.MethodGet, tc.path, nil)
			if reply.Code != http.StatusBadRequest {
				t.Fatalf("%s: status=%d, want 400; body=%s", tc.name, reply.Code, reply.Body.String())
			}
		})
	}
}

func TestArchiveMultiNameAndVUsersEndpoints(t *testing.T) {
	start := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	server, record := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
		id:               "win-multi",
		withIntervalDist: true,
		withExemplars:    true,
		start:            start,
	})

	t.Run("latency-distribution multi-name and VUsers", func(t *testing.T) {
		reply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/latency-distribution?population=script&name=InquireCollectionData&name=InquireDispatchWorkOrderList&vusers_min=10&vusers_max=20", record.TestID), nil)
		if reply.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", reply.Code, reply.Body.String())
		}
		var dist ArchiveLatencyDistribution
		if err := json.Unmarshal(reply.Body.Bytes(), &dist); err != nil {
			t.Fatal(err)
		}
		// Intervals t2 (10 VUsers), t3 (20 VUsers), t4 (20 VUsers) have 4 script samples each = 12.
		if dist.Count != 12 || dist.Errors != 1 {
			t.Fatalf("dist count=%d err=%d, want 12 and 1", dist.Count, dist.Errors)
		}
	})

	t.Run("exemplars multi-name and VUsers", func(t *testing.T) {
		reply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/exemplars?name=InquireCollectionData&name=InquireDispatchWorkOrderList&vusers_min=10&vusers_max=20", record.TestID), nil)
		if reply.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", reply.Code, reply.Body.String())
		}
		var page ExemplarPage
		if err := json.Unmarshal(reply.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != 3 {
			t.Fatalf("exemplars total=%d, want 3 (t1 VUsers=2 excluded)", page.Total)
		}
	})

	t.Run("transactions multi action_exact and VUsers", func(t *testing.T) {
		reply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/transactions?population=transaction&action_exact=InquireCollectionData&action_exact=InquireDispatchWorkOrderList&vusers_min=15&vusers_max=20", record.TestID), nil)
		if reply.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", reply.Code, reply.Body.String())
		}
		var page struct {
			Transactions []TransactionEvent `json:"transactions"`
			Total        int64              `json:"total"`
		}
		if err := json.Unmarshal(reply.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != 8 {
			t.Fatalf("transactions total=%d, want 8", page.Total)
		}
	})

	t.Run("analysis multi action_exact and VUsers", func(t *testing.T) {
		reply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/analysis?population=transaction&action_exact=InquireCollectionData&vusers_min=5&vusers_max=5&vuser_group=2611%%2BICD%%2BT3", record.TestID), nil)
		if reply.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", reply.Code, reply.Body.String())
		}
		var resp RunArchiveAnalysisResponse
		if err := json.Unmarshal(reply.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Total != 2 {
			t.Fatalf("analysis filtered total=%d, want 2 (only ICD at 5 group VUsers)", resp.Total)
		}
	})

	t.Run("sub-interval to boundary and scoped CSV export", func(t *testing.T) {
		// [t+15s, t+28s] overlaps t2 (t+10s..t+20s, VUsers=10) and t3 (t+20s..t+30s, VUsers=20).
		// With vusers_min=10, exemplars at t2@19s and t3@28s inside [t+15s, t+28s] must be included while t3@29s is excluded.
		subFrom := start.Add(15 * time.Second).Format(time.RFC3339)
		subTo := start.Add(28 * time.Second).Format(time.RFC3339)
		exReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/exemplars?from=%s&to=%s&vusers_min=10", record.TestID, subFrom, subTo), nil)
		if exReply.Code != http.StatusOK {
			t.Fatalf("sub-interval exemplars failed: status=%d body=%s", exReply.Code, exReply.Body.String())
		}
		var page ExemplarPage
		if err := json.Unmarshal(exReply.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != 2 {
			t.Fatalf("sub-interval exemplars total=%d, want 2 (t2@19s and t3@28s)", page.Total)
		}

		csvReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/report?format=csv&from=%s&to=%s&vusers_min=15", record.TestID, start.Add(15*time.Second).Format(time.RFC3339), start.Add(30*time.Second).Format(time.RFC3339)), nil)
		if csvReply.Code != http.StatusOK {
			t.Fatalf("scoped CSV export failed: status=%d body=%s", csvReply.Code, csvReply.Body.String())
		}
		body := csvReply.Body.String()
		if !strings.Contains(body, "InquireDispatchWorkOrderList") {
			t.Fatalf("scoped CSV missing expected transaction InquireDispatchWorkOrderList: %s", body)
		}
		// t3 alone (vusers_min=15 inside [15s,30s]) has 5 total archive rows, never the whole-run 20.
		if strings.Contains(body, ",transactions,20") || strings.Contains(body, "transactions,,20") {
			t.Fatalf("scoped CSV leaked whole-run transaction total: %s", body)
		}
		if !strings.Contains(body, "filtered window") && !strings.Contains(body, "5") {
			t.Fatalf("unexpected scoped CSV export body: %s", body)
		}
	})

	t.Run("sketch missing per-interval SLA counters mark SLA not_evaluated", func(t *testing.T) {
		serverNoSLA, recordNoSLA := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
			id:               "win-no-interval-sla",
			withIntervalDist: true,
			start:            start,
		})
		baseReport, err := buildRunArchiveReport(recordNoSLA)
		if err != nil {
			t.Fatal(err)
		}
		// Strip per-interval SLA counters on summaries to simulate legacy interval summaries.
		manifestNoSLA, err := loadRunArchiveManifestFromRecord(recordNoSLA)
		if err != nil {
			t.Fatal(err)
		}
		summaries, err := readAllArchiveSummaries(recordNoSLA)
		if err != nil {
			t.Fatal(err)
		}
		for i := range summaries {
			for k, tx := range summaries[i].Transactions {
				if tx != nil {
					tx.SLAEligible = nil
					tx.SLAMissed = nil
					summaries[i].Transactions[k] = tx
				}
			}
		}
		raw, err := os.Create(filepath.Join(recordNoSLA.ArchivePath, manifestNoSLA.IntervalSummariesFile))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range summaries {
			line, _ := json.Marshal(s)
			_, _ = raw.Write(append(line, '\n'))
		}
		_ = raw.Close()
		_ = serverNoSLA

		scoped, err := buildScopedRunArchiveReport(t.Context(), recordNoSLA, baseReport, archiveIntervalScope{
			from: start.Add(15 * time.Second),
			to:   start.Add(30 * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(scoped.TransactionResponseTimeSLAResults) != 1 || scoped.TransactionResponseTimeSLAResults[0].Status != "not_evaluated" || scoped.TransactionResponseTimeSLAResults[0].MissedCount != 0 {
			t.Fatalf("expected not_evaluated with zeroed counts when interval SLA counters are absent, got %+v", scoped.TransactionResponseTimeSLAResults)
		}
	})

	t.Run("row fallback populates Scalability and ThroughputAttainment", func(t *testing.T) {
		serverRows, recordRows := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
			id:               "win-rows-insights",
			withIntervalDist: false,
			start:            start,
		})
		reply := timeslotRequest(t, serverRows, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/report?from=%s&to=%s", recordRows.TestID, start.Add(15*time.Second).Format(time.RFC3339), start.Add(30*time.Second).Format(time.RFC3339)), nil)
		if reply.Code != http.StatusOK {
			t.Fatalf("row fallback report failed: status=%d body=%s", reply.Code, reply.Body.String())
		}
		var rep RunArchiveReport
		if err := json.Unmarshal(reply.Body.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if rep.IntervalScope == nil {
			t.Fatalf("expected IntervalScope populated on scoped row fallback report")
		}
		if rep.Overview.IntervalSummaries != 2 {
			t.Fatalf("expected Overview.IntervalSummaries=2 on row fallback, got %d", rep.Overview.IntervalSummaries)
		}
		if len(rep.SummaryTimeline) != 2 {
			t.Fatalf("expected SummaryTimeline len=2, got %d", len(rep.SummaryTimeline))
		}
		if len(rep.LoadLevelSummaries) == 0 || rep.Scalability == nil {
			t.Fatalf("expected LoadLevelSummaries and Scalability populated on row fallback, got summaries=%d scalability=%v",
				len(rep.LoadLevelSummaries), rep.Scalability)
		}
	})

	t.Run("healthy sub-window verdict ignores whole-run manifest SLABreached and intended VUsers", func(t *testing.T) {
		p95Limit := 300.0
		maxErr := 5.0
		base := &RunArchiveReport{
			Manifest: &RunArchiveManifest{
				TestID:            "verdict-scope",
				TerminationReason: "workload_completed",
				SLABreached:       true,
				SLAEvaluated:      true,
				SLADetails:        []string{"whole-run p95 exceeded 300ms"},
				Provenance: RunArchiveProvenance{
					TotalVUsers: 20,
					GoalConfig: &GoalConfig{
						P95LatencyMs: &p95Limit,
						MaxErrorPct:  &maxErr,
					},
				},
			},
		}
		serverSub, recordSub := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
			id:               "win-healthy-sub",
			withIntervalDist: true,
			start:            start,
		})
		_ = serverSub
		realBase, err := buildRunArchiveReport(recordSub)
		if err != nil {
			t.Fatal(err)
		}
		realBase.Manifest.TerminationReason = base.Manifest.TerminationReason
		realBase.Manifest.SLABreached = true
		realBase.Manifest.SLAEvaluated = true
		realBase.Manifest.SLADetails = base.Manifest.SLADetails
		realBase.Manifest.Provenance.TotalVUsers = 20
		realBase.Manifest.Provenance.GoalConfig = base.Manifest.Provenance.GoalConfig
		// t1..t2 ([0s, 20s]) has VUsers <= 10 (< TotalVUsers 20) and P95 <= 150ms (< 300ms), 0% errors.
		scoped, err := buildScopedRunArchiveReport(t.Context(), recordSub, realBase, archiveIntervalScope{
			from: start,
			to:   start.Add(20 * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		if scoped.IntervalScope == nil || scoped.Verdict == nil {
			t.Fatalf("expected IntervalScope and Verdict, got scope=%v verdict=%v", scoped.IntervalScope, scoped.Verdict)
		}
		if scoped.Verdict.Failed {
			t.Fatalf("expected healthy sub-window verdict not to fail from whole-run Manifest.SLABreached, got %+v", scoped.Verdict)
		}
		if strings.Contains(scoped.Verdict.Explanation, "intended VUser load") {
			t.Fatalf("expected scoped verdict not to warn on intended VUser load, got %q", scoped.Verdict.Explanation)
		}
	})

	t.Run("compose route applies interval scope query params", func(t *testing.T) {
		composeBody := ComposeRequest{Definition: ReportDefinition{ID: "builtin:engineer"}}
		// Scope to healthy [t0, t2] where upstream timeout at t3 (t+29s) did not occur.
		reply := timeslotRequest(t, server, http.MethodPost,
			fmt.Sprintf("/api/v1/tests/%s/report/compose?format=html&from=%s&to=%s&vusers_max=10",
				record.TestID, start.Format(time.RFC3339), start.Add(20*time.Second).Format(time.RFC3339)),
			composeBody)
		if reply.Code != http.StatusOK {
			t.Fatalf("scoped compose failed: status=%d body=%s", reply.Code, reply.Body.String())
		}
		html := reply.Body.String()
		if !strings.Contains(html, "InquireDispatchWorkOrderList") {
			t.Fatalf("expected composed HTML to render scoped report content")
		}
		if strings.Contains(html, "upstream timeout") {
			t.Fatalf("expected composed HTML for healthy window [0s,20s] to exclude t3 error pattern 'upstream timeout'")
		}
	})

	t.Run("scoped verdict evaluates per-transaction RT SLA without leaking whole-run details or note", func(t *testing.T) {
		_, recordRT := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
			id:               "win-rt-verdict",
			withIntervalDist: true,
			start:            start,
		})
		realBase, err := buildRunArchiveReport(recordRT)
		if err != nil {
			t.Fatal(err)
		}
		// Only per-transaction RT SLA is configured; no global P95LatencyMs or MaxErrorPct.
		realBase.Manifest.TerminationReason = "workload_completed"
		realBase.Manifest.SLABreached = true
		realBase.Manifest.SLAEvaluated = true
		realBase.Manifest.SLADetails = []string{"whole-run out-of-window detail"}
		realBase.Manifest.Provenance.TotalVUsers = 20
		realBase.Manifest.Provenance.GoalConfig = nil
		realBase.Completeness = RunArchiveCompletenessScore{Status: "complete", ScorePct: 100}

		healthy, err := buildScopedRunArchiveReport(t.Context(), recordRT, realBase, archiveIntervalScope{
			from: start,
			to:   start.Add(20 * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		if healthy.Verdict == nil || healthy.Verdict.Status != reportVerdictPass {
			t.Fatalf("expected Pass on healthy RT-SLA window [0s,20s], got %+v", healthy.Verdict)
		}

		// Force whole-run manifest SLABreached=false to verify Fail branch does not leak disagreement note.
		realBase.Manifest.SLABreached = false
		breaching, err := buildScopedRunArchiveReport(t.Context(), recordRT, realBase, archiveIntervalScope{
			from: start.Add(20 * time.Second),
			to:   start.Add(30 * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		if breaching.Verdict == nil || breaching.Verdict.Status != reportVerdictFail || len(breaching.Verdict.Reasons) == 0 {
			t.Fatalf("expected Fail with RT SLA reason on breaching window [20s,30s], got %+v", breaching.Verdict)
		}
		if breaching.Verdict.Note != "" || strings.Contains(breaching.Verdict.Explanation, "out-of-window") {
			t.Fatalf("expected no leaked whole-run SLADetails or disagreement note, got %+v", breaching.Verdict)
		}
	})

	t.Run("exact interval-end from boundary matches report, latency-distribution, transactions, and analysis uniformly", func(t *testing.T) {
		exactFrom := start.Add(10 * time.Second).Format(time.RFC3339) // exact t1 end
		exactTo := start.Add(20 * time.Second).Format(time.RFC3339)   // exact t2 end
		repReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/report?from=%s&to=%s", record.TestID, exactFrom, exactTo), nil)
		if repReply.Code != http.StatusOK {
			t.Fatalf("report status=%d body=%s", repReply.Code, repReply.Body.String())
		}
		var rep RunArchiveReport
		if err := json.Unmarshal(repReply.Body.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		// Only t2 belongs to (t1, t2]; t1 belongs to (t0, t1] and must be excluded.
		if rep.Overview.Transactions != 5 || rep.ByTransaction["InquireCollectionData"].Transactions != 2 {
			t.Fatalf("expected t2-only counts (overview=5, ICD=2), got overview=%d ICD=%d avgRate=%v",
				rep.Overview.Transactions, rep.ByTransaction["InquireCollectionData"].Transactions, rep.MetricPopulations["transaction"].AverageRate)
		}
		distReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/latency-distribution?population=transaction&from=%s&to=%s", record.TestID, exactFrom, exactTo), nil)
		if distReply.Code != http.StatusOK {
			t.Fatalf("dist status=%d body=%s", distReply.Code, distReply.Body.String())
		}
		var dist ArchiveLatencyDistribution
		if err := json.Unmarshal(distReply.Body.Bytes(), &dist); err != nil {
			t.Fatal(err)
		}
		if dist.Count != 4 || dist.Intervals != 1 {
			t.Fatalf("expected 1 interval / 4 tx samples from latency-distribution at (t1,t2], got count=%d intervals=%d", dist.Count, dist.Intervals)
		}
		txReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/transactions?population=transaction&from=%s&to=%s", record.TestID, exactFrom, exactTo), nil)
		if txReply.Code != http.StatusOK {
			t.Fatalf("transactions status=%d body=%s", txReply.Code, txReply.Body.String())
		}
		var txPage struct {
			Total int `json:"total"`
		}
		if err := json.Unmarshal(txReply.Body.Bytes(), &txPage); err != nil {
			t.Fatal(err)
		}
		if txPage.Total != 4 {
			t.Fatalf("expected /archive/transactions from=t1&to=t2 total=4, got %d", txPage.Total)
		}
		anReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/analysis?population=transaction&from=%s&to=%s", record.TestID, exactFrom, exactTo), nil)
		if anReply.Code != http.StatusOK {
			t.Fatalf("analysis status=%d body=%s", anReply.Code, anReply.Body.String())
		}
		var anResp RunArchiveAnalysisResponse
		if err := json.Unmarshal(anReply.Body.Bytes(), &anResp); err != nil {
			t.Fatal(err)
		}
		if anResp.Total != 4 {
			t.Fatalf("expected /archive/analysis from=t1&to=t2 total=4, got %d", anResp.Total)
		}
		// Add an event and exemplar AT exact Timestamp == t1; half-open (t1, t2] must exclude both on every endpoint.
		manifestRec, err := loadRunArchiveManifestFromRecord(record)
		if err != nil {
			t.Fatal(err)
		}
		exactBoundaryTime := start.Add(10 * time.Second)
		txFile, err := os.OpenFile(filepath.Join(record.ArchivePath, manifestRec.TransactionsFile), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		txEnc := json.NewEncoder(txFile)
		if err := txEnc.Encode(TransactionEvent{EventID: "e-exact-t1", Timestamp: exactBoundaryTime, TestID: record.TestID, Group: "2611+ICD+T3", ActionName: "InquireCollectionData", Population: "transaction", Success: true, DurationMs: 55}); err != nil {
			t.Fatal(err)
		}
		_ = txFile.Close()
		exFile, err := os.OpenFile(filepath.Join(record.ArchivePath, manifestRec.ExemplarsFile), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		exEnc := json.NewEncoder(exFile)
		if err := exEnc.Encode(ArchiveExemplar{Schema: exemplarSchema, Population: "transaction", Group: "2611+ICD+T3", Name: "InquireCollectionData", IntervalStart: start, IntervalEnd: exactBoundaryTime, Reason: "near_median", TraceID: "trace-exact-t1", DurationMs: 55, Success: true, Timestamp: exactBoundaryTime}); err != nil {
			t.Fatal(err)
		}
		_ = exFile.Close()

		txBoundaryReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/transactions?population=transaction&from=%s&to=%s", record.TestID, exactFrom, exactTo), nil)
		if err := json.Unmarshal(txBoundaryReply.Body.Bytes(), &txPage); err != nil {
			t.Fatal(err)
		}
		if txPage.Total != 4 {
			t.Fatalf("expected /archive/transactions to exclude Timestamp==t1 on from=t1&to=t2, got total=%d", txPage.Total)
		}
		anBoundaryReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/analysis?population=transaction&from=%s&to=%s", record.TestID, exactFrom, exactTo), nil)
		if err := json.Unmarshal(anBoundaryReply.Body.Bytes(), &anResp); err != nil {
			t.Fatal(err)
		}
		if anResp.Total != 4 {
			t.Fatalf("expected /archive/analysis to exclude Timestamp==t1 on from=t1&to=t2, got total=%d", anResp.Total)
		}
		exBoundaryReply := timeslotRequest(t, server, http.MethodGet,
			fmt.Sprintf("/api/v1/tests/%s/archive/exemplars?population=transaction&from=%s&to=%s", record.TestID, exactFrom, exactTo), nil)
		if exBoundaryReply.Code != http.StatusOK {
			t.Fatalf("exemplars status=%d body=%s", exBoundaryReply.Code, exBoundaryReply.Body.String())
		}
		var exPage ExemplarPage
		if err := json.Unmarshal(exBoundaryReply.Body.Bytes(), &exPage); err != nil {
			t.Fatal(err)
		}
		if exPage.Total != 1 {
			t.Fatalf("expected /archive/exemplars to exclude Timestamp==t1 (only t2 exemplar kept), got total=%d", exPage.Total)
		}
	})

	t.Run("scoped report clears whole-run MetricSLAResults and MetricSLARollup across API and export helpers", func(t *testing.T) {
		_, recordM := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
			id:               "win-metric-sla",
			withIntervalDist: true,
			start:            start,
		})
		realBase, err := buildRunArchiveReport(recordM)
		if err != nil {
			t.Fatal(err)
		}
		realBase.Manifest.TerminationReason = "workload_completed"
		realBase.Manifest.SLABreached = true
		realBase.Manifest.SLAEvaluated = true
		realBase.Manifest.Provenance.GoalConfig = nil
		realBase.Manifest.MetricSLAResults = []analysis.MetricSLAResult{{
			SLA:      analysis.ResolvedMetricSLA{MetricSLA: scenarioMetricSLA("cpu")},
			Observed: ptrFloat64(95),
			Status:   analysis.MetricSLAStatusFail,
		}}
		realBase.Completeness = RunArchiveCompletenessScore{Status: "complete", ScorePct: 100}

		scoped, err := buildScopedRunArchiveReport(t.Context(), recordM, realBase, archiveIntervalScope{
			from: start,
			to:   start.Add(20 * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		if scoped.IntervalScope == nil {
			t.Fatal("expected IntervalScope on scoped report")
		}
		if scoped.MetricSLAResults != nil || scoped.MetricSLARollup != nil {
			t.Fatalf("expected scoped MetricSLAResults and MetricSLARollup cleared, got results=%+v rollup=%+v", scoped.MetricSLAResults, scoped.MetricSLARollup)
		}
		if got := reportArchiveMetricSLAResults(scoped); len(got) != 0 {
			t.Fatalf("expected reportArchiveMetricSLAResults(scoped) empty, got %+v", got)
		}
		if scoped.Verdict == nil || scoped.Verdict.Failed {
			t.Fatalf("expected whole-run metric SLA breach not to fail healthy RT-SLA sub-window, got %+v", scoped.Verdict)
		}
	})

	t.Run("sketch-backed Overview.AvgResponseMs matches row fallback across transaction and action populations", func(t *testing.T) {
		serverSketch, recordSketch := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
			id:               "win-avg-sketch",
			withIntervalDist: true,
			start:            start,
		})
		serverRows, recordRows := buildWindowedArchiveServerFixture(t, windowedFixtureOptions{
			id:               "win-avg-rows",
			withIntervalDist: false,
			start:            start,
		})
		query := fmt.Sprintf("?from=%s&to=%s", start.Format(time.RFC3339), start.Add(40*time.Second).Format(time.RFC3339))

		sketchReply := timeslotRequest(t, serverSketch, http.MethodGet, fmt.Sprintf("/api/v1/tests/%s/archive/report%s", recordSketch.TestID, query), nil)
		rowsReply := timeslotRequest(t, serverRows, http.MethodGet, fmt.Sprintf("/api/v1/tests/%s/archive/report%s", recordRows.TestID, query), nil)
		if sketchReply.Code != http.StatusOK || rowsReply.Code != http.StatusOK {
			t.Fatalf("unexpected report status sketch=%d rows=%d", sketchReply.Code, rowsReply.Code)
		}
		var repSketch, repRows RunArchiveReport
		if err := json.Unmarshal(sketchReply.Body.Bytes(), &repSketch); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rowsReply.Body.Bytes(), &repRows); err != nil {
			t.Fatal(err)
		}
		if repSketch.Overview.Transactions != repRows.Overview.Transactions {
			t.Fatalf("Transactions mismatch: sketch=%d rows=%d", repSketch.Overview.Transactions, repRows.Overview.Transactions)
		}
		diff := repSketch.Overview.AvgResponseMs - repRows.Overview.AvgResponseMs
		if diff < 0 {
			diff = -diff
		}
		// DurationSketch relative accuracy is 0.5%; allow tiny sketch quantization tolerance.
		if diff > 1.5 {
			t.Fatalf("AvgResponseMs diverged: sketch=%.3f rows=%.3f", repSketch.Overview.AvgResponseMs, repRows.Overview.AvgResponseMs)
		}
	})
}
