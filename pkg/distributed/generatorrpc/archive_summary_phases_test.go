package generatorrpc

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/engine"
)

// archivePhaseGoldenRow is the HTTP window's archived row, minus its duration
// distributions and timestamp. pkg/api's distributed merge test reads the same file, so the
// two packages are held to one wire row. Regenerate it with
// APEXLOAD_UPDATE_ARCHIVE_PHASE_GOLDEN=1 after an intended change.
const archivePhaseGoldenRow = "testdata/archive_interval_phase_row.json"

// windowFleet aggregates one generator window exactly as the generator does
// before it publishes a batch, and returns its fleet aggregate on the wire.
func windowFleet(transactions ...TransactionMetric) *pb.MetricAggregate {
	window := newTransactionWindowAggregate()
	for _, transaction := range transactions {
		window.add(transaction)
	}
	return metricAggregateToProto(window.finalize(1_000).Fleet)
}

// archivedGeneratorPhaseRows records one interval per fleet aggregate through
// the generator's own archive path and returns the JSON rows as written.
func archivedGeneratorPhaseRows(t *testing.T, fleets ...*pb.MetricAggregate) []map[string]any {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv(envGeneratorArchiveMinFree, "1")
	writer, err := newArchiveRecorder("phase-generator", "phase-run", "Phases")
	if err != nil {
		t.Fatalf("newArchiveRecorder: %v", err)
	}
	at := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	for index, fleet := range fleets {
		(&Service{}).recordMetricsBatch("phase-run", writer, &pb.MetricsBatch{
			TestId:          "phase-run",
			TimestampUnixMs: at.Add(time.Duration(index) * time.Second).UnixMilli(),
			WindowMs:        1_000,
			Stats:           &pb.GeneratorStats{ActiveVusers: 2},
			FleetMetrics:    fleet,
		})
	}
	record, err := writer.Finalize("COMPLETE", at.Add(time.Minute), "")
	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	file, err := os.Open(filepath.Join(record.ArchivePath, "interval_summaries.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var rows []map[string]any
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<24)
	for scanner.Scan() {
		var row map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(fleets) {
		t.Fatalf("archived %d rows, want %d", len(rows), len(fleets))
	}
	return rows
}

func phaseRowNumber(t *testing.T, row map[string]any, key string, want float64) {
	t.Helper()
	got, ok := row[key].(float64)
	if !ok || math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v (row %v)", key, row[key], want, row)
	}
}

// Distributed finalization builds the fleet archive from generator rows, so a
// generator must archive each window's network phases under the keys of
// api.IntervalSummaryRecord, with the split the controller derives live.
func TestGeneratorArchiveIntervalSummaryRecordsNetworkPhases(t *testing.T) {
	rows := archivedGeneratorPhaseRows(t,
		// An HTTP window: two first-byte requests and one that got none.
		windowFleet(
			TransactionMetric{Name: "Search", Success: true, DurationMs: 100, DNSMs: 2, ConnectMs: 4, TLSMs: 6, TTFBMs: 70},
			TransactionMetric{Name: "Search", Success: true, DurationMs: 200, ConnectMs: 3, TLSMs: 5, TTFBMs: 150},
			TransactionMetric{Name: "Search", DurationMs: 100, ConnectMs: 10},
		),
		// A protocol without TTFB (gRPC, JDBC): every sample is unsplit.
		windowFleet(
			TransactionMetric{Name: "Query", Success: true, DurationMs: 40},
			TransactionMetric{Name: "Query", Success: true, DurationMs: 60},
		),
		// Proto robustness, not a shape this build sends: averages from a
		// peer whose observations are missing.
		&pb.MetricAggregate{Count: 10, AvgMs: 160, AvgConnectMs: 2.8, AvgTtfbMs: 114},
	)

	http := rows[0]
	// Over 3 attempts: DNS 2/3, connect 17/3, TLS 11/3, TTFB 220/3; no-response
	// 90/3; server 220/3 - (30/3 - 10/3); download 400/3 - 220/3 - 10/3 - 30.
	phaseRowNumber(t, http, "avg_dns_ms", 2.0/3)
	phaseRowNumber(t, http, "avg_connect_ms", 17.0/3)
	phaseRowNumber(t, http, "avg_tls_ms", 11.0/3)
	phaseRowNumber(t, http, "avg_ttfb_ms", 220.0/3)
	phaseRowNumber(t, http, "avg_no_response_ms", 30)
	phaseRowNumber(t, http, "avg_server_ms", 200.0/3)
	phaseRowNumber(t, http, "avg_wait_ms", 80.0/3)
	counts, _ := http["phase_observed"].(map[string]any)
	if counts == nil || counts["dns"] != 1.0 || counts["connect"] != 3.0 || counts["tls"] != 2.0 || counts["no_ttfb"] != 1.0 || counts["no_ttfb_setup_ms"] != 10.0 || counts["no_ttfb_remainder_ms"] != 90.0 {
		t.Fatalf("phase_observed = %v", http["phase_observed"])
	}

	// No TTFB: no setup, no server or download time, and the whole average
	// is the unsplit remainder, as the live chart shows it.
	unsplit := rows[1]
	phaseRowNumber(t, unsplit, "avg_no_response_ms", 50)
	phaseRowNumber(t, unsplit, "avg_server_ms", 0)
	for _, key := range []string{"avg_dns_ms", "avg_connect_ms", "avg_tls_ms", "avg_ttfb_ms", "avg_wait_ms"} {
		if _, ok := unsplit[key]; ok {
			t.Fatalf("unsplit window has %s: %v", key, unsplit)
		}
	}
	if counts, _ := unsplit["phase_observed"].(map[string]any); counts == nil || counts["no_ttfb"] != 2.0 || counts["no_ttfb_remainder_ms"] != 100.0 {
		t.Fatalf("unsplit phase_observed = %v", unsplit["phase_observed"])
	}

	// Without observations the split is unknown and download falls back to
	// avg - TTFB, as the controller's live fleet does.
	older := rows[2]
	phaseRowNumber(t, older, "avg_connect_ms", 2.8)
	phaseRowNumber(t, older, "avg_ttfb_ms", 114)
	phaseRowNumber(t, older, "avg_wait_ms", 46)
	for _, key := range []string{"phase_observed", "avg_server_ms", "avg_no_response_ms"} {
		if _, ok := older[key]; ok {
			t.Fatalf("row without observations invented %s: %v", key, older)
		}
	}

	// The window's mergeable phase sketches are staged beside the averages so
	// the controller can derive fleet percentiles; they survive the JSON
	// round trip, and a window without them (an older peer) stages none.
	rawSketches, ok := http["phase_sketches"]
	if !ok {
		t.Fatalf("HTTP window staged no phase_sketches: %v", http)
	}
	encoded, err := json.Marshal(rawSketches)
	if err != nil {
		t.Fatal(err)
	}
	var staged engine.PhaseSketches
	if err := json.Unmarshal(encoded, &staged); err != nil {
		t.Fatalf("staged phase_sketches do not decode: %v", err)
	}
	percentiles := staged.Percentiles()
	for phase, samples := range map[string]int64{engine.PhaseDNS: 1, engine.PhaseConnect: 3, engine.PhaseTLS: 2, engine.PhaseServer: 2, engine.PhaseDownload: 2} {
		if got := percentiles.Phase(phase); got == nil || got.Samples != samples {
			t.Fatalf("staged %s percentiles = %+v, want %d samples", phase, got, samples)
		}
	}
	if _, ok := older["phase_sketches"]; ok {
		t.Fatalf("row without sketches invented phase_sketches: %v", older)
	}

	golden := map[string]any{}
	for key, value := range http {
		// The distributions are bulky and covered elsewhere; the timestamp is
		// written in the machine's zone.
		if key != "duration_digest" && key != "duration_sketch" && key != "phase_sketches" && key != "timestamp" {
			golden[key] = value
		}
	}
	if os.Getenv("APEXLOAD_UPDATE_ARCHIVE_PHASE_GOLDEN") == "1" {
		payload, err := json.MarshalIndent(golden, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(archivePhaseGoldenRow, append(payload, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	payload, err := os.ReadFile(archivePhaseGoldenRow)
	if err != nil {
		t.Fatalf("read golden row: %v", err)
	}
	var want map[string]any
	if err := json.Unmarshal(payload, &want); err != nil {
		t.Fatal(err)
	}
	if !archiveJSONEqual(golden, want, 1e-9) {
		t.Fatalf("archived HTTP row drifted from %s:\n got %v\nwant %v", archivePhaseGoldenRow, golden, want)
	}
}

func archiveJSONEqual(got, want any, tol float64) bool {
	switch w := want.(type) {
	case float64:
		g, ok := got.(float64)
		return ok && !math.IsNaN(g) && !math.IsNaN(w) && !math.IsInf(g, 0) && !math.IsInf(w, 0) && math.Abs(g-w) <= tol
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for key, wantValue := range w {
			gotValue, exists := g[key]
			if !exists || !archiveJSONEqual(gotValue, wantValue, tol) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for index := range w {
			if !archiveJSONEqual(g[index], w[index], tol) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(got, want)
	}
}

func TestArchiveJSONEqual(t *testing.T) {
	tests := []struct {
		name string
		got  any
		want any
		ok   bool
	}{
		{
			name: "accepts sub-1e-9 float ULP delta",
			got:  map[string]any{"p90_ms": 180.08940523608476, "nested": map[string]any{"connect": 3.0}, "tags": []any{"a", 1.0}},
			want: map[string]any{"p90_ms": 180.0894052360848, "nested": map[string]any{"connect": 3.0}, "tags": []any{"a", 1.0}},
			ok:   true,
		},
		{
			name: "rejects float drift beyond tolerance",
			got:  map[string]any{"p90_ms": 180.089406},
			want: map[string]any{"p90_ms": 180.0894052360848},
			ok:   false,
		},
		{
			name: "rejects NaN and Inf even when equal",
			got:  math.NaN(),
			want: math.NaN(),
			ok:   false,
		},
		{
			name: "rejects Inf",
			got:  math.Inf(1),
			want: math.Inf(1),
			ok:   false,
		},
		{
			name: "rejects extra map key",
			got:  map[string]any{"p90_ms": 180.0, "extra": 1.0},
			want: map[string]any{"p90_ms": 180.0},
			ok:   false,
		},
		{
			name: "rejects missing map key",
			got:  map[string]any{"p90_ms": 180.0},
			want: map[string]any{"p90_ms": 180.0, "missing": 1.0},
			ok:   false,
		},
		{
			name: "rejects type mismatch",
			got:  map[string]any{"p90_ms": "180.0"},
			want: map[string]any{"p90_ms": 180.0},
			ok:   false,
		},
		{
			name: "rejects slice length mismatch",
			got:  []any{1.0, 2.0},
			want: []any{1.0},
			ok:   false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := archiveJSONEqual(tc.got, tc.want, 1e-9); got != tc.ok {
				t.Fatalf("archiveJSONEqual() = %v, want %v", got, tc.ok)
			}
		})
	}
}

func TestGeneratorParquetSummariesKeepNetworkPhases(t *testing.T) {
	server := 55.0
	snap := engine.NewDurationSketch().Snapshot()
	sketches := &engine.PhaseSketches{Server: &snap}
	observed := &engine.PhaseObservations{Connect: 2}
	rows := toParquetSummaries([]archiveIntervalSummary{
		{
			Timestamp:     time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC),
			AvgConnectMs:  4.5,
			AvgTTFBMs:     60,
			PhaseObserved: observed,
			AvgServerMs:   &server,
			PhaseSketches: sketches,
		},
		{
			Timestamp:     time.Date(2026, time.November, 10, 9, 0, 1, 0, time.UTC),
			AvgResponseMs: 30,
		},
	})
	if len(rows) != 2 {
		t.Fatalf("toParquetSummaries = %d, want 2", len(rows))
	}
	if rows[1].NetworkPhasesJSON != "" {
		t.Fatalf("bare interval invented network_phases_json: %s", rows[1].NetworkPhasesJSON)
	}
	var decoded parquetGeneratorNetworkPhases
	if err := json.Unmarshal([]byte(rows[0].NetworkPhasesJSON), &decoded); err != nil {
		t.Fatalf("unmarshal network_phases_json: %v", err)
	}
	if decoded.AvgConnectMs != 4.5 || decoded.AvgServerMs == nil || *decoded.AvgServerMs != 55 || decoded.PhaseObserved == nil || decoded.PhaseObserved.Connect != 2 || decoded.PhaseSketches == nil {
		t.Fatalf("decoded generator network_phases_json = %+v", decoded)
	}
}
