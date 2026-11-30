package generatorrpc

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const archiveSLAGoldenRow = "testdata/archive_interval_sla_row.json"

func TestWindowSLACountsWireAndArchiveGoldenRow(t *testing.T) {
	threshold500 := 500.0
	judge := dsl.NewTransactionSLAJudgeFromScriptConfig(&dsl.TransactionSLAConfig{
		Transactions: map[string]dsl.TransactionSLATarget{
			"Login": {ThresholdMs: &threshold500},
			"Slow":  {ThresholdMs: &threshold500},
		},
	}, 0)

	buf := &transactionBuffer{
		slaJudge:    judge,
		lastDrainAt: time.Now().Add(-time.Second),
	}
	for _, res := range []*protocol.Result{
		{Group: "A", ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 400 * time.Millisecond},
		{Group: "A", ActionName: "Login", BusinessTransaction: true, Success: false, Duration: 900 * time.Millisecond},
		{Group: "A", ActionName: "Slow", BusinessTransaction: true, Success: true, Duration: 900 * time.Millisecond},
		{Group: "A", ActionName: "Slow", BusinessTransaction: true, Success: true, Duration: 900 * time.Millisecond, PropertyDimensions: map[string]string{protocol.BrowserIterationDimension: protocol.IterationCold}},
		{Group: "A", ActionName: "Browse", BusinessTransaction: true, Success: true, Duration: 200 * time.Millisecond},
	} {
		if err := buf.RecordTransaction(res); err != nil {
			t.Fatalf("RecordTransaction(%s): %v", res.ActionName, err)
		}
	}

	_, windowAgg, _ := buf.DrainWindow()
	set := windowAgg.finalize(1_000)
	if set.SLAEligible == nil || *set.SLAEligible != 2 || set.SLAMissed == nil || *set.SLAMissed != 1 {
		t.Fatalf("fleet SLA counts = %v/%v, want 2/1", set.SLAEligible, set.SLAMissed)
	}

	// Merge on pod with an empty non-SLA sibling group preserves counts; an older wire batch clears them.
	mergedPod := mergeMetricsAggregateSets(map[string]metricsAggregateSet{
		"A": set,
		"B": {},
	})
	pbBatch := (&Service{generatorID: "sla-gen"}).metricsBatchForMetrics(
		"sla-run", 1, GeneratorStats{ActiveVUsers: 2}, nil, mergedPod, false, map[string]int32{"A": 2}, "", "", &MetricsTelemetry{WindowMs: 1_000},
	)
	if pbBatch.GetTransactionSlaCountsVersion() != CurrentTransactionSLACountsVersion {
		t.Fatalf("wire TransactionSlaCountsVersion = %d, want %d", pbBatch.GetTransactionSlaCountsVersion(), CurrentTransactionSLACountsVersion)
	}
	wire := metricsBatchFromProto(pbBatch)
	if wire.SLAEligible == nil || *wire.SLAEligible != 2 || wire.SLAMissed == nil || *wire.SLAMissed != 1 {
		t.Fatalf("decoded wire fleet SLA = %v/%v, want 2/1", wire.SLAEligible, wire.SLAMissed)
	}

	// Legacy peer downgrade (version == 0) must drop all SLA counts rather than leave 0s.
	legacyProto := &pb.MetricsBatch{
		TestId:                      pbBatch.TestId,
		FleetMetrics:                pbBatch.FleetMetrics,
		TransactionMetrics:          pbBatch.TransactionMetrics,
		Groups:                      pbBatch.Groups,
		SlaEligible:                 pbBatch.SlaEligible,
		SlaMissed:                   pbBatch.SlaMissed,
		TransactionSlaCountsVersion: 0,
	}
	legacyDecoded := metricsBatchFromProto(legacyProto)
	if legacyDecoded.SLAEligible != nil || legacyDecoded.SLAMissed != nil {
		t.Fatalf("legacy wire decode must nil fleet SLA, got %v/%v", legacyDecoded.SLAEligible, legacyDecoded.SLAMissed)
	}
	for _, tx := range legacyDecoded.TransactionMetrics {
		if tx.SLAEligible != nil || tx.SLAMissed != nil {
			t.Fatalf("legacy wire tx %q must nil SLA counts, got %v/%v", tx.Name, tx.SLAEligible, tx.SLAMissed)
		}
	}

	// Archive golden row check.
	// Adjust Login/Slow to omit cold sample duplication distortion so counts align cleanly:
	buf2 := &transactionBuffer{slaJudge: judge, lastDrainAt: time.Now().Add(-time.Second)}
	for _, res := range []*protocol.Result{
		{Group: "A", ActionName: "Login", BusinessTransaction: true, Success: true, Duration: 400 * time.Millisecond},
		{Group: "A", ActionName: "Login", BusinessTransaction: true, Success: false, Duration: 900 * time.Millisecond},
		{Group: "A", ActionName: "Slow", BusinessTransaction: true, Success: true, Duration: 900 * time.Millisecond},
		{Group: "A", ActionName: "Browse", BusinessTransaction: true, Success: true, Duration: 200 * time.Millisecond},
	} {
		if err := buf2.RecordTransaction(res); err != nil {
			t.Fatalf("RecordTransaction(%s): %v", res.ActionName, err)
		}
	}
	_, agg2, _ := buf2.DrainWindow()
	batch2 := (&Service{generatorID: "sla-gen"}).metricsBatchForMetrics(
		"sla-run", 1, GeneratorStats{ActiveVUsers: 2}, nil, agg2.finalize(1_000), false, map[string]int32{"A": 2}, "", "", &MetricsTelemetry{WindowMs: 1_000},
	)

	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv(envGeneratorArchiveMinFree, "1")
	writer, err := newArchiveRecorder("sla-gen", "sla-run", "SLA Counts")
	if err != nil {
		t.Fatalf("newArchiveRecorder: %v", err)
	}
	at := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	batch2.TimestampUnixMs = at.UnixMilli()
	(&Service{}).recordMetricsBatch("sla-run", writer, batch2)
	rec, err := writer.Finalize("COMPLETE", at.Add(time.Second), "")
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	file, err := os.Open(filepath.Join(rec.ArchivePath, "interval_summaries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		t.Fatalf("expected archived interval row, err=%v", scanner.Err())
	}
	var got map[string]any
	if err := json.Unmarshal(scanner.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	delete(got, "timestamp")
	delete(got, "duration_digest")
	delete(got, "duration_sketch")
	delete(got, "groups")
	delete(got, "avg_dns_ms")
	delete(got, "avg_connect_ms")
	delete(got, "avg_tls_ms")
	delete(got, "avg_ttfb_ms")
	delete(got, "avg_wait_ms")
	delete(got, "avg_server_ms")
	delete(got, "avg_no_response_ms")
	delete(got, "phase_observed")

	rawGolden, err := os.ReadFile(archiveSLAGoldenRow)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(rawGolden, &want); err != nil {
		t.Fatal(err)
	}
	// Notice total_transactions reflects only Fleet/Business counts; normalize TPS/AvgResponse which vary with exact DurationSketch float formatting only if needed.
	gotTx := got["transactions"].(map[string]any)
	wantTx := want["transactions"].(map[string]any)
	if !reflect.DeepEqual(gotTx, wantTx) {
		t.Fatalf("archived transactions mismatch:\ngot:  %#v\nwant: %#v", gotTx, wantTx)
	}
	if got["sla_eligible"] != want["sla_eligible"] || got["sla_missed"] != want["sla_missed"] {
		t.Fatalf("archived fleet SLA = (%v, %v), want (%v, %v)", got["sla_eligible"], got["sla_missed"], want["sla_eligible"], want["sla_missed"])
	}
	if _, hasBrowseEligible := gotTx["Browse"].(map[string]any)["sla_eligible"]; hasBrowseEligible {
		t.Fatalf("unconfigured transaction Browse must omit sla_eligible, got %#v", gotTx["Browse"])
	}
}
