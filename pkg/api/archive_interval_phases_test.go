package api

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	localParquet "github.com/xitongsys/parquet-go-source/local"
	parquetReader "github.com/xitongsys/parquet-go/reader"
)

func archivePhaseClose(got, want float64) bool { return math.Abs(got-want) < 1e-9 }

// A completed run's chart reads archive interval summaries, so the archive
// must keep each interval's fleet network phases, and an interval without
// phases must stay unknown on every read path the dashboard uses.
func TestRunArchiveIntervalSummariesKeepNetworkPhases(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "archive-phases", Name: "phases"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	if err := writer.RecordIntervalSummary(&LiveMetrics{Timestamp: start, AvgResponseMs: 90, TotalTx: 3}); err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordIntervalSummary(&LiveMetrics{
		Timestamp: start.Add(time.Second), AvgResponseMs: 120, TotalTx: 10,
		AvgDNSMs: 1.5, AvgConnectMs: 4.5, AvgTLSMs: 9.25, AvgTTFBMs: 80, AvgWaitMs: 30,
		PhaseObserved: &engine.PhaseObservations{DNS: 2, Connect: 4, TLS: 4, NoTTFB: 1, NoTTFBSetupMs: 2.5, NoTTFBRemainderMs: 60},
		AvgServerMs:   float64Ptr(62), AvgNoResponseMs: float64Ptr(6),
	}); err != nil {
		t.Fatal(err)
	}
	record, err := writer.Finalize("COMPLETE", start.Add(2*time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	paged, _, err := loadArchiveIntervalSummaries(record, archivePage{Limit: 10}, "", groupFilterQuery{})
	if err != nil {
		t.Fatal(err)
	}
	downsampled, _, err := loadArchiveIntervalSummariesDownsampled(record, 10)
	if err != nil {
		t.Fatal(err)
	}
	for name, rows := range map[string][]IntervalSummaryRecord{"paged": paged, "downsampled": downsampled} {
		if len(rows) != 2 {
			t.Fatalf("%s summaries = %d rows, want 2", name, len(rows))
		}
		encoded, err := json.Marshal(rows[0])
		if err != nil {
			t.Fatal(err)
		}
		var legacy map[string]any
		if err := json.Unmarshal(encoded, &legacy); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"avg_dns_ms", "avg_connect_ms", "avg_tls_ms", "avg_ttfb_ms", "avg_wait_ms", "phase_observed", "avg_server_ms", "avg_no_response_ms", "phase_percentiles", "phase_sketches"} {
			if _, ok := legacy[key]; ok {
				t.Fatalf("%s: interval without phases invented %s: %s", name, key, encoded)
			}
		}
		got := rows[1]
		if got.AvgDNSMs != 1.5 || got.AvgConnectMs != 4.5 || got.AvgTLSMs != 9.25 || got.AvgTTFBMs != 80 || got.AvgWaitMs != 30 {
			t.Fatalf("%s: phase averages = %+v", name, got)
		}
		if got.PhaseObserved == nil || *got.PhaseObserved != (engine.PhaseObservations{DNS: 2, Connect: 4, TLS: 4, NoTTFB: 1, NoTTFBSetupMs: 2.5, NoTTFBRemainderMs: 60}) {
			t.Fatalf("%s: phase_observed = %+v", name, got.PhaseObserved)
		}
		if got.AvgServerMs == nil || *got.AvgServerMs != 62 || got.AvgNoResponseMs == nil || *got.AvgNoResponseMs != 6 {
			t.Fatalf("%s: split = %v / %v", name, got.AvgServerMs, got.AvgNoResponseMs)
		}
	}
	// A group/action-filtered summary has no phase dimension: unknown, not 0.
	filtered, _, err := loadArchiveIntervalSummaries(record, archivePage{Limit: 10}, "Search", groupFilterQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 2 {
		t.Fatalf("filtered summaries = %d rows, want 2", len(filtered))
	}
	for _, row := range filtered {
		if archiveIntervalHasPhases(row) {
			t.Fatalf("filtered summary carried fleet phases: %+v", row)
		}
	}
}

func writeArchivePhaseBundle(t *testing.T, target string, row any) remoteArchiveBundle {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "interval_summaries.jsonl")
	payload, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(payload, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return remoteArchiveBundle{target: target, summariesPath: path, manifest: RunArchiveManifest{IntervalSummaryCount: 1}}
}

func mergeArchivePhaseRows(t *testing.T, rows ...any) IntervalSummaryRecord {
	t.Helper()
	bundles := make([]remoteArchiveBundle, 0, len(rows))
	for index, row := range rows {
		bundles = append(bundles, writeArchivePhaseBundle(t, string(rune('a'+index)), row))
	}
	destination := filepath.Join(t.TempDir(), "merged.jsonl")
	count, err := mergeRemoteArchiveIntervalSummaries(destination, bundles)
	if err != nil || count != 1 {
		t.Fatalf("merge = %d, %v", count, err)
	}
	payload, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	var merged IntervalSummaryRecord
	if err := json.Unmarshal(payload, &merged); err != nil {
		t.Fatal(err)
	}
	return merged
}

// generatorArchivePhaseRow is a generator's archived HTTP window exactly as
// pkg/distributed/generatorrpc writes it (its golden test pins the same file):
// 3 attempts, one of which got no first byte.
func generatorArchivePhaseRow(t *testing.T, at time.Time) map[string]any {
	t.Helper()
	payload, err := os.ReadFile(filepath.Join("..", "distributed", "generatorrpc", "testdata", "archive_interval_phase_row.json"))
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(payload, &row); err != nil {
		t.Fatal(err)
	}
	row["timestamp"] = at.Format(time.RFC3339Nano)
	return row
}

// Distributed finalization merges generator rows into the fleet interval the
// way the live fleet merge does: attempt-weighted averages, summed
// observations, and the server/download/no-response split recomputed.
func TestMergeRemoteArchiveIntervalSummariesMergesNetworkPhases(t *testing.T) {
	at := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	a := generatorArchivePhaseRow(t, at)
	b := IntervalSummaryRecord{
		Timestamp: at, TestID: "phase-run", TotalTx: 6, AvgResponseMs: 200,
		AvgConnectMs: 2, AvgTLSMs: 4, AvgTTFBMs: 150, AvgWaitMs: 50,
		PhaseObserved: &engine.PhaseObservations{Connect: 3, TLS: 3},
		AvgServerMs:   float64Ptr(144), AvgNoResponseMs: float64Ptr(0),
	}

	merged := mergeArchivePhaseRows(t, a, b)
	// Weights: a has 3 attempts, b 6, so averages are over 9.
	if !archivePhaseClose(merged.AvgResponseMs, 1600.0/9) || !archivePhaseClose(merged.AvgDNSMs, 2.0/9) || !archivePhaseClose(merged.AvgConnectMs, 29.0/9) || !archivePhaseClose(merged.AvgTLSMs, 35.0/9) || !archivePhaseClose(merged.AvgTTFBMs, 1120.0/9) {
		t.Fatalf("merged averages = %+v", merged)
	}
	if merged.PhaseObserved == nil || *merged.PhaseObserved != (engine.PhaseObservations{DNS: 1, Connect: 6, TLS: 5, NoTTFB: 1, NoTTFBSetupMs: 10, NoTTFBRemainderMs: 90}) {
		t.Fatalf("merged phase_observed = %+v", merged.PhaseObserved)
	}
	// Over 9 attempts: no-response 90/9; server 1120/9 - (66/9 - 10/9);
	// download 1600/9 - 1120/9 - 10/9 - 10. A wrong attempt count changes all
	// three, and the stack adds up to the average.
	if merged.AvgNoResponseMs == nil || !archivePhaseClose(*merged.AvgNoResponseMs, 10) || merged.AvgServerMs == nil || !archivePhaseClose(*merged.AvgServerMs, 1064.0/9) || !archivePhaseClose(merged.AvgWaitMs, 380.0/9) {
		t.Fatalf("merged split = server %v no-response %v download %v", merged.AvgServerMs, merged.AvgNoResponseMs, merged.AvgWaitMs)
	}

	// A generator build that archived no phases (although it sent them live)
	// makes the fleet interval's phases unknown, not diluted toward 0.
	oldFormat := json.RawMessage(`{"timestamp":"2026-11-10T09:00:00Z","test_id":"phase-run","test_name":"Phases","active_vusers":2,"tps":6,` +
		`"avg_response_ms":200,"error_pct":0,"total_transactions":6,"total_errors":0,"p50_ms":0,"p90_ms":0,"p95_ms":0,"p99_ms":0}`)
	if mixed := mergeArchivePhaseRows(t, a, oldFormat); archiveIntervalHasPhases(mixed) || !archivePhaseClose(mixed.AvgResponseMs, 1600.0/9) {
		t.Fatalf("fleet with an old-format generator row = %+v, want unknown phases", mixed)
	}

	// Proto robustness: a row with averages but no observations keeps the
	// averages, and the split is unknown with download from the rows' own tails.
	averagesOnly := b
	averagesOnly.PhaseObserved, averagesOnly.AvgServerMs, averagesOnly.AvgNoResponseMs = nil, nil, nil
	partial := mergeArchivePhaseRows(t, a, averagesOnly)
	if partial.PhaseObserved != nil || partial.AvgServerMs != nil || partial.AvgNoResponseMs != nil {
		t.Fatalf("merge invented observations: %+v", partial)
	}
	if !archivePhaseClose(partial.AvgTTFBMs, 1120.0/9) || !archivePhaseClose(partial.AvgWaitMs, (80.0+50*6)/9) {
		t.Fatalf("averages-only merge = ttfb %v wait %v", partial.AvgTTFBMs, partial.AvgWaitMs)
	}

	// Rows without phases keep the fleet interval's phases unknown.
	plainB := oldFormat
	plainA := json.RawMessage(`{"timestamp":"2026-11-10T09:00:00Z","test_id":"phase-run","test_name":"Phases","active_vusers":1,"tps":2,` +
		`"avg_response_ms":100,"error_pct":33,"total_transactions":2,"total_errors":1,"p50_ms":0,"p90_ms":0,"p95_ms":0,"p99_ms":0}`)
	if plain := mergeArchivePhaseRows(t, plainA, plainB); archiveIntervalHasPhases(plain) {
		t.Fatalf("phase-less fleet invented phases: %+v", plain)
	}
}

// exactArchivePhaseInterval is one fleet window built from raw events: two first-byte
// requests and one that got none (10 ms setup, then 90 ms of nothing).
func exactArchivePhaseInterval(at time.Time) remoteArchiveFleetIntervalMetric {
	var raw remoteArchiveFleetRawMetric
	for _, event := range []TransactionEvent{
		{Timestamp: at, Success: true, DurationMs: 100, DNSMs: 2, ConnectMs: 4, TLSMs: 6, TTFBMs: 70},
		{Timestamp: at, Success: true, DurationMs: 200, ConnectMs: 3, TLSMs: 5, TTFBMs: 150},
		{Timestamp: at, Success: false, DurationMs: 100, ConnectMs: 10},
	} {
		addRemoteArchiveFleetRawMetric(&raw, event)
	}
	interval := remoteArchiveFleetIntervalMetric{}
	var durations []float64
	mergeRemoteArchiveFleetRawMetric(&interval, &durations, raw)
	return interval
}

// rewriteExactArchivePhases runs the exact pass over provisional fleet rows,
// each window rebuilt from exactArchivePhaseInterval's raw events.
func rewriteExactArchivePhases(t *testing.T, rows ...IntervalSummaryRecord) []IntervalSummaryRecord {
	t.Helper()
	dir := t.TempDir()
	provisional := filepath.Join(dir, "provisional.jsonl")
	var payload []byte
	intervals := make([]remoteArchiveFleetIntervalMetric, 0, len(rows))
	for _, row := range rows {
		line, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		payload = append(append(payload, line...), '\n')
		intervals = append(intervals, exactArchivePhaseInterval(row.Timestamp))
	}
	if err := os.WriteFile(provisional, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "final.jsonl")
	count, err := writeRemoteArchiveFleetSummaries(destination, provisional, intervals, true, nil)
	if err != nil || int(count) != len(rows) {
		t.Fatalf("writeRemoteArchiveFleetSummaries = %d, %v", count, err)
	}
	file, err := os.Open(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	out := make([]IntervalSummaryRecord, len(rows))
	for index := range out {
		if err := decoder.Decode(&out[index]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// requireExactArchivePhases checks a window rebuilt from the raw events: over
// 3 attempts, averages 2/3, 17/3, 11/3 and TTFB 220/3, and with observations
// the split adds up to the rewritten average 400/3.
func requireExactArchivePhases(t *testing.T, name string, row IntervalSummaryRecord, observed bool) {
	t.Helper()
	if !archivePhaseClose(row.AvgResponseMs, 400.0/3) || !archivePhaseClose(row.AvgDNSMs, 2.0/3) || !archivePhaseClose(row.AvgConnectMs, 17.0/3) || !archivePhaseClose(row.AvgTLSMs, 11.0/3) || !archivePhaseClose(row.AvgTTFBMs, 220.0/3) {
		t.Fatalf("%s: exact averages = %+v", name, row)
	}
	if !observed {
		if row.PhaseObserved != nil || row.AvgServerMs != nil || row.AvgNoResponseMs != nil || !archivePhaseClose(row.AvgWaitMs, 60) {
			t.Fatalf("%s: unknown observations restored: %+v", name, row)
		}
		return
	}
	if row.PhaseObserved == nil || *row.PhaseObserved != (engine.PhaseObservations{DNS: 1, Connect: 3, TLS: 2, NoTTFB: 1, NoTTFBSetupMs: 10, NoTTFBRemainderMs: 90}) {
		t.Fatalf("%s: exact phase_observed = %+v", name, row.PhaseObserved)
	}
	if row.AvgServerMs == nil || row.AvgNoResponseMs == nil {
		t.Fatalf("%s: exact split missing: %+v", name, row)
	}
	stack := row.AvgDNSMs + row.AvgConnectMs + row.AvgTLSMs + *row.AvgServerMs + row.AvgWaitMs + *row.AvgNoResponseMs
	if !archivePhaseClose(stack, row.AvgResponseMs) || !archivePhaseClose(*row.AvgNoResponseMs, 30) || !archivePhaseClose(*row.AvgServerMs, 200.0/3) || !archivePhaseClose(row.AvgWaitMs, 80.0/3) {
		t.Fatalf("%s: exact split = server %v download %v no-response %v, stack %v != avg %v", name, *row.AvgServerMs, row.AvgWaitMs, *row.AvgNoResponseMs, stack, row.AvgResponseMs)
	}
}

// When raw events let finalization rebuild a fleet interval exactly, the
// phases are rebuilt from the same events, so the stack still adds up to the
// rewritten average. Whether phases are known is decided for the whole fleet.
func TestWriteRemoteArchiveFleetSummariesRebuildsExactNetworkPhases(t *testing.T) {
	at := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	reported := func(offset int, cumulative int64) IntervalSummaryRecord {
		return IntervalSummaryRecord{
			Timestamp: at.Add(time.Duration(offset) * time.Second), TestID: "fleet", TotalTx: cumulative - 1, TotalErrors: 1, AvgResponseMs: 999,
			AvgConnectMs: 50, AvgTTFBMs: 500, AvgWaitMs: 400,
			PhaseObserved: &engine.PhaseObservations{Connect: 6}, AvgServerMs: float64Ptr(450), AvgNoResponseMs: float64Ptr(0),
		}
	}
	bare := func(offset int, cumulative int64) IntervalSummaryRecord {
		return IntervalSummaryRecord{Timestamp: at.Add(time.Duration(offset) * time.Second), TestID: "fleet", TotalTx: cumulative - 1, TotalErrors: 1, AvgResponseMs: 999}
	}

	// Every generator reported phases. The second window's provisional row
	// had no completions (so no phases), but its raw events, bucketed by start
	// time, give it attempts: it is rebuilt too.
	known := rewriteExactArchivePhases(t, reported(0, 6), bare(1, 6))
	requireExactArchivePhases(t, "reported window", known[0], true)
	requireExactArchivePhases(t, "window with no provisional completions", known[1], true)

	// A window whose generators sent no phases makes the fleet unknown in
	// every window: raw events from that generator can land in any window by
	// start time, including one whose provisional row carries another
	// generator's phases, so neither the provisional phases (computed against
	// the pre-rewrite average) nor a raw-event rebuild is kept.
	unknown := rewriteExactArchivePhases(t, reported(0, 6), bare(1, 12))
	for index, row := range unknown {
		if archiveIntervalHasPhases(row) {
			t.Fatalf("window %d of a fleet with an unreported generator kept phases: %+v", index, row)
		}
	}

	// Phases without observations: the averages are rebuilt, the observations
	// and split stay unknown, and download is avg - TTFB.
	averagesOnly := reported(0, 6)
	averagesOnly.PhaseObserved, averagesOnly.AvgServerMs, averagesOnly.AvgNoResponseMs = nil, nil, nil
	requireExactArchivePhases(t, "window without observations", rewriteExactArchivePhases(t, averagesOnly)[0], false)
}

// phaseEvent is one request's network timings (ms).
type phaseEvent struct{ dns, connect, tls, ttfb, duration float64 }

// phaseEvents builds n deterministic requests. Every third one spent no time
// in DNS, and every tenth got no first byte.
func phaseEvents(n, offset int) []phaseEvent {
	events := make([]phaseEvent, 0, n)
	for i := 0; i < n; i++ {
		k := float64(i + offset)
		event := phaseEvent{connect: 2 + math.Mod(k, 5), tls: 3 + math.Mod(k, 4), ttfb: 30 + k, duration: 45 + 2*k}
		if i%3 != 0 {
			event.dns = 1 + math.Mod(k, 3)
		}
		if i%10 == 9 {
			event.ttfb, event.duration = 0, 20+k
		}
		events = append(events, event)
	}
	return events
}

// archiveRowFromPhaseEvents is a generator's archived window over events, as
// the generator stages it: attempts, averages, observations and sketches.
func archiveRowFromPhaseEvents(at time.Time, events []phaseEvent, withSketches bool) IntervalSummaryRecord {
	var observed engine.PhaseObservations
	var recorder engine.PhaseSketchRecorder
	var dns, connect, tls, ttfb, duration float64
	for _, e := range events {
		observed.ObserveMs(e.dns, e.connect, e.tls, e.ttfb, e.duration)
		recorder.ObserveMs(e.dns, e.connect, e.tls, e.ttfb, e.duration)
		dns, connect, tls, ttfb, duration = dns+e.dns, connect+e.connect, tls+e.tls, ttfb+e.ttfb, duration+e.duration
	}
	n := float64(len(events))
	row := IntervalSummaryRecord{
		Timestamp: at, TestID: "phase-run", TotalTx: int64(len(events)), AvgResponseMs: duration / n,
		AvgDNSMs: dns / n, AvgConnectMs: connect / n, AvgTLSMs: tls / n, AvgTTFBMs: ttfb / n,
		PhaseObserved: &observed,
	}
	if withSketches {
		row.PhaseSketches = recorder.Snapshot()
	}
	return row
}

// referencePhaseSamples are the exact per-phase samples of events, by the
// PhaseObservations rules.
func referencePhaseSamples(events []phaseEvent) map[string][]float64 {
	out := map[string][]float64{}
	for _, e := range events {
		if e.dns > 0 {
			out[engine.PhaseDNS] = append(out[engine.PhaseDNS], e.dns)
		}
		if e.connect > 0 {
			out[engine.PhaseConnect] = append(out[engine.PhaseConnect], e.connect)
		}
		if e.tls > 0 {
			out[engine.PhaseTLS] = append(out[engine.PhaseTLS], e.tls)
		}
		if e.ttfb > 0 {
			out[engine.PhaseServer] = append(out[engine.PhaseServer], e.ttfb-e.dns-e.connect-e.tls)
			out[engine.PhaseDownload] = append(out[engine.PhaseDownload], e.duration-e.ttfb)
		}
	}
	return out
}

func requirePhasePercentilesMatch(t *testing.T, got *engine.PhasePercentileSet, events []phaseEvent) {
	t.Helper()
	if got == nil || got.Version != engine.PhaseSketchVersion {
		t.Fatalf("phase percentiles = %+v", got)
	}
	reference := referencePhaseSamples(events)
	for _, phase := range engine.NetworkPhases {
		samples := reference[phase]
		have := got.Phase(phase)
		if len(samples) == 0 {
			if have != nil {
				t.Fatalf("%s: invented percentiles %+v", phase, have)
			}
			continue
		}
		if have == nil || have.Samples != int64(len(samples)) {
			t.Fatalf("%s: percentiles = %+v, want %d samples", phase, have, len(samples))
		}
		sort.Float64s(samples)
		for _, q := range []struct {
			value float64
			rank  float64
		}{{have.P50Ms, 0.50}, {have.P90Ms, 0.90}, {have.P95Ms, 0.95}, {have.P99Ms, 0.99}} {
			// Any value between the neighbouring ranks is a valid percentile;
			// the sketch adds at most 0.5% on top.
			position := q.rank * float64(len(samples)-1)
			low, high := samples[int(math.Floor(position))], samples[int(math.Ceil(position))]
			if q.value < low*0.99-1e-9 || q.value > high*1.01+1e-9 {
				t.Fatalf("%s: p%.0f = %v outside [%v, %v] (+-0.5%% sketch error)", phase, q.rank*100, q.value, low, high)
			}
		}
	}
}

// The fleet interval's percentiles are the percentiles of the merged
// generator sketches, never an average of their percentiles; one generator
// row without usable sketches leaves them unknown (the averages still merge).
func TestMergeRemoteArchiveIntervalSummariesMergesPhasePercentiles(t *testing.T) {
	at := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	// Skewed so that averaging per-generator percentiles would be wrong.
	eventsA, eventsB := phaseEvents(120, 0), phaseEvents(40, 300)
	all := append(append([]phaseEvent(nil), eventsA...), eventsB...)

	merged := mergeArchivePhaseRows(t, archiveRowFromPhaseEvents(at, eventsA, true), archiveRowFromPhaseEvents(at, eventsB, true))
	requirePhasePercentilesMatch(t, merged.PhasePercentiles, all)
	if merged.PhaseSketches != nil {
		t.Fatal("staging sketches leaked into the fleet row")
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if _, ok := wire["phase_sketches"]; ok {
		t.Fatalf("fleet row serialized staging sketches: %s", encoded)
	}
	if percentiles, _ := wire["phase_percentiles"].(map[string]any); percentiles["version"] != 1.0 {
		t.Fatalf("phase_percentiles wire = %v", wire["phase_percentiles"])
	}

	tests := []struct {
		name string
		rows func() []any
	}{
		{"one generator without sketches (older build)", func() []any {
			return []any{archiveRowFromPhaseEvents(at, eventsA, true), archiveRowFromPhaseEvents(at, eventsB, false)}
		}},
		{"sketches that disagree with the observation counts", func() []any {
			wrong := archiveRowFromPhaseEvents(at, eventsB, true)
			wrong.PhaseSketches = archiveRowFromPhaseEvents(at, eventsB[:len(eventsB)/2], true).PhaseSketches
			return []any{archiveRowFromPhaseEvents(at, eventsA, true), wrong}
		}},
		{"every generator without sketches", func() []any {
			return []any{archiveRowFromPhaseEvents(at, eventsA, false), archiveRowFromPhaseEvents(at, eventsB, false)}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeArchivePhaseRows(t, tc.rows()...)
			if got.PhasePercentiles != nil {
				t.Fatalf("percentiles = %+v, want unknown", got.PhasePercentiles)
			}
			if got.PhaseObserved == nil || !archiveIntervalHasPhases(got) {
				t.Fatalf("averages must still merge: %+v", got)
			}
		})
	}
	// A single generator's row passes straight through the merge.
	single := mergeArchivePhaseRows(t, archiveRowFromPhaseEvents(at, eventsA, true))
	requirePhasePercentilesMatch(t, single.PhasePercentiles, eventsA)
}

// The exact pass rebuilds each window's percentiles from raw events with the
// same rules as the averages, under the same fleet-wide coverage.
func TestArchiveRawPhaseSumsApplyExactPercentiles(t *testing.T) {
	at := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	events := []TransactionEvent{
		{Timestamp: at, Success: true, DurationMs: 100, DNSMs: 2, ConnectMs: 4, TLSMs: 6, TTFBMs: 70},
		{Timestamp: at, Success: true, DurationMs: 200, ConnectMs: 3, TLSMs: 5, TTFBMs: 150},
		{Timestamp: at, Success: false, DurationMs: 100, ConnectMs: 10},
	}
	var sums archiveRawPhaseSums
	for _, event := range events {
		sums.observe(event)
	}
	near := func(got, want float64) bool { return math.Abs(got-want) <= want*0.01+1e-9 }

	t.Run("hand computed", func(t *testing.T) {
		var record IntervalSummaryRecord
		sums.applyExact(&record, 3, archiveFleetPhaseCoverage{phases: true, observed: true})
		got := record.PhasePercentiles
		if got == nil || got.Version != engine.PhaseSketchVersion {
			t.Fatalf("percentiles = %+v", got)
		}
		// DNS only for the sample that spent time in it; the third request has
		// no first byte, so server and download hold two samples.
		if got.DNS == nil || got.DNS.Samples != 1 || !near(got.DNS.P50Ms, 2) || !near(got.DNS.P99Ms, 2) {
			t.Fatalf("dns = %+v", got.DNS)
		}
		if got.Connect == nil || got.Connect.Samples != 3 || got.Connect.P50Ms < 3.9 || got.Connect.P50Ms > 4.1 || got.Connect.P99Ms < 9 || got.Connect.P99Ms > 10.1 {
			t.Fatalf("connect = %+v", got.Connect)
		}
		if got.TLS == nil || got.TLS.Samples != 2 || got.TLS.P50Ms < 4.9 || got.TLS.P99Ms > 6.1 {
			t.Fatalf("tls = %+v", got.TLS)
		}
		// Server = TTFB - setup: 70-12 = 58 and 150-8 = 142.
		if got.Server == nil || got.Server.Samples != 2 || got.Server.P50Ms < 57 || got.Server.P99Ms < 138 || got.Server.P99Ms > 143.5 {
			t.Fatalf("server = %+v", got.Server)
		}
		// Download = duration - TTFB: 30 and 50.
		if got.Download == nil || got.Download.Samples != 2 || got.Download.P50Ms < 29 || got.Download.P99Ms < 48 || got.Download.P99Ms > 50.5 {
			t.Fatalf("download = %+v", got.Download)
		}
	})
	t.Run("percentiles survive merging two partial sums", func(t *testing.T) {
		var first, second, whole archiveRawPhaseSums
		for index, event := range events {
			whole.observe(event)
			if index == 0 {
				first.observe(event)
			} else {
				second.observe(event)
			}
		}
		first.add(second)
		var merged, direct IntervalSummaryRecord
		first.applyExact(&merged, 3, archiveFleetPhaseCoverage{phases: true, observed: true})
		whole.applyExact(&direct, 3, archiveFleetPhaseCoverage{phases: true, observed: true})
		if !reflect.DeepEqual(merged.PhasePercentiles, direct.PhasePercentiles) {
			t.Fatalf("merged = %+v, direct = %+v", merged.PhasePercentiles, direct.PhasePercentiles)
		}
	})
	for _, tc := range []struct {
		name     string
		attempts int64
		coverage archiveFleetPhaseCoverage
	}{
		{"window with no attempts", 0, archiveFleetPhaseCoverage{phases: true, observed: true}},
		{"fleet without reported phases", 3, archiveFleetPhaseCoverage{}},
		{"fleet without observations", 3, archiveFleetPhaseCoverage{phases: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := IntervalSummaryRecord{
				PhasePercentiles: &engine.PhasePercentileSet{Version: 1},
				PhaseSketches:    &engine.PhaseSketches{},
			}
			sums.applyExact(&record, tc.attempts, tc.coverage)
			if record.PhasePercentiles != nil || record.PhaseSketches != nil {
				t.Fatalf("percentiles = %+v, want unknown", record.PhasePercentiles)
			}
		})
	}
}

// Through the whole finalization pass: percentiles from raw events, and none
// when the fleet is unknown.
func TestWriteRemoteArchiveFleetSummariesRebuildsExactPhasePercentiles(t *testing.T) {
	at := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	reported := IntervalSummaryRecord{
		Timestamp: at, TestID: "fleet", TotalTx: 5, TotalErrors: 1, AvgResponseMs: 999,
		AvgConnectMs: 50, AvgTTFBMs: 500, AvgWaitMs: 400,
		PhaseObserved: &engine.PhaseObservations{Connect: 6}, AvgServerMs: float64Ptr(450), AvgNoResponseMs: float64Ptr(0),
		PhasePercentiles: &engine.PhasePercentileSet{Version: 1, Connect: &engine.PhasePercentiles{Samples: 6, P50Ms: 999}},
	}
	row := rewriteExactArchivePhases(t, reported)[0]
	if row.PhasePercentiles == nil || row.PhasePercentiles.Connect == nil || row.PhasePercentiles.Connect.Samples != 3 || row.PhasePercentiles.Connect.P50Ms > 5 {
		t.Fatalf("exact percentiles = %+v (provisional values must not survive)", row.PhasePercentiles)
	}
	if row.PhasePercentiles.Server == nil || row.PhasePercentiles.Server.Samples != 2 {
		t.Fatalf("exact server percentiles = %+v", row.PhasePercentiles.Server)
	}
	bare := IntervalSummaryRecord{Timestamp: at, TestID: "fleet", TotalTx: 5, TotalErrors: 1, AvgResponseMs: 999}
	if unknown := rewriteExactArchivePhases(t, bare)[0]; unknown.PhasePercentiles != nil {
		t.Fatalf("fleet without phases got percentiles: %+v", unknown.PhasePercentiles)
	}
}

// Archives written before percentiles existed still decode, with none.
func TestIntervalSummaryRecordDecodesOldFormatWithoutPhasePercentiles(t *testing.T) {
	old := `{"timestamp":"2026-11-10T09:00:00Z","test_id":"r","test_name":"n","active_vusers":1,"tps":1,"avg_response_ms":10,"error_pct":0,` +
		`"total_transactions":1,"total_errors":0,"p50_ms":1,"p90_ms":1,"p95_ms":1,"p99_ms":1,"avg_ttfb_ms":5,"phase_observed":{"connect":1}}`
	var record IntervalSummaryRecord
	if err := json.Unmarshal([]byte(old), &record); err != nil {
		t.Fatal(err)
	}
	if record.PhasePercentiles != nil || record.PhaseSketches != nil || record.AvgTTFBMs != 5 {
		t.Fatalf("old-format record = %+v", record)
	}
	var withNew IntervalSummaryRecord
	payload := `{"timestamp":"2026-11-10T09:00:00Z","phase_percentiles":{"version":1,"tls":{"samples":2,"p50_ms":4,"p90_ms":5,"p95_ms":6,"p99_ms":7}}}`
	if err := json.Unmarshal([]byte(payload), &withNew); err != nil {
		t.Fatal(err)
	}
	want := &engine.PhasePercentileSet{Version: 1, TLS: &engine.PhasePercentiles{Samples: 2, P50Ms: 4, P90Ms: 5, P95Ms: 6, P99Ms: 7}}
	if !reflect.DeepEqual(withNew.PhasePercentiles, want) {
		t.Fatalf("decoded = %+v", withNew.PhasePercentiles)
	}
}

// The archive writer copies a live interval's phase percentiles (cloned, so a
// later change to the live point cannot alter the record) and writes none for
// an interval that has none.
func TestRunArchiveIntervalSummariesKeepPhasePercentiles(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "archive-percentiles", Name: "percentiles"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)
	percentiles := &engine.PhasePercentileSet{
		Version: 1,
		DNS:     &engine.PhasePercentiles{Samples: 2, P50Ms: 1, P90Ms: 2, P95Ms: 3, P99Ms: 4},
		Server:  &engine.PhasePercentiles{Samples: 5, P50Ms: 10, P90Ms: 20, P95Ms: 30, P99Ms: 40},
	}
	live := &LiveMetrics{Timestamp: start.Add(time.Second), AvgResponseMs: 120, TotalTx: 10, AvgTTFBMs: 80, PhasePercentiles: percentiles}
	if err := writer.RecordIntervalSummary(&LiveMetrics{Timestamp: start, AvgResponseMs: 90, TotalTx: 3}); err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordIntervalSummary(live); err != nil {
		t.Fatal(err)
	}
	live.PhasePercentiles.DNS.P50Ms = 12345
	record, err := writer.Finalize("COMPLETE", start.Add(2*time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	paged, _, err := loadArchiveIntervalSummaries(record, archivePage{Limit: 10}, "", groupFilterQuery{})
	if err != nil {
		t.Fatal(err)
	}
	downsampled, _, err := loadArchiveIntervalSummariesDownsampled(record, 10)
	if err != nil {
		t.Fatal(err)
	}
	for name, rows := range map[string][]IntervalSummaryRecord{"paged": paged, "downsampled": downsampled} {
		if len(rows) != 2 {
			t.Fatalf("%s: %d rows, want 2", name, len(rows))
		}
		if rows[0].IntervalAttempts == nil || *rows[0].IntervalAttempts != 3 || rows[1].IntervalAttempts == nil || *rows[1].IntervalAttempts != 10 {
			t.Fatalf("%s: interval_attempts = %v / %v, want 3 / 10", name, rows[0].IntervalAttempts, rows[1].IntervalAttempts)
		}
		if rows[0].PhasePercentiles != nil {
			t.Fatalf("%s: interval without percentiles invented %+v", name, rows[0].PhasePercentiles)
		}
		if got := rows[1].PhasePercentiles; got == nil || got.DNS == nil || got.DNS.P50Ms != 1 || got.Server == nil || got.Server.P99Ms != 40 || got.Connect != nil {
			t.Fatalf("%s: phase_percentiles = %+v", name, got)
		}
	}
	// A group/action-filtered row has no phase dimension: unknown, not 0.
	filtered, _, err := loadArchiveIntervalSummaries(record, archivePage{Limit: 10}, "Search", groupFilterQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range filtered {
		if row.PhasePercentiles != nil {
			t.Fatalf("filtered summary carried percentiles: %+v", row.PhasePercentiles)
		}
	}
}

// Interval-row retention restores a pruned run's history from the archive:
// the row keeps its phase percentiles, and a row without them has none.
func TestArchiveHistoryRowKeepsPhasePercentiles(t *testing.T) {
	percentiles := &engine.PhasePercentileSet{Version: 1, Download: &engine.PhasePercentiles{Samples: 4, P50Ms: 1, P90Ms: 2, P95Ms: 3, P99Ms: 4}}
	payload, err := json.Marshal(IntervalSummaryRecord{Timestamp: time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC), AvgTTFBMs: 80, PhasePercentiles: percentiles})
	if err != nil {
		t.Fatal(err)
	}
	var row archiveHistoryRow
	if err := json.Unmarshal(payload, &row); err != nil {
		t.Fatal(err)
	}
	if live := archiveHistoryRowToLiveMetrics(&row); !reflect.DeepEqual(live.PhasePercentiles, percentiles) || live.AvgTTFBMs != 80 {
		t.Fatalf("restored = %+v", live)
	}
	var bare archiveHistoryRow
	if err := json.Unmarshal([]byte(`{"timestamp":"2026-11-10T09:00:00Z","avg_ttfb_ms":80}`), &bare); err != nil {
		t.Fatal(err)
	}
	if live := archiveHistoryRowToLiveMetrics(&bare); live.PhasePercentiles != nil {
		t.Fatalf("invented percentiles: %+v", live.PhasePercentiles)
	}
}

func TestParquetSummariesKeepNetworkPhases(t *testing.T) {
	percentiles := &engine.PhasePercentileSet{
		Version: 1,
		DNS:     &engine.PhasePercentiles{Samples: 3, P50Ms: 1.5, P90Ms: 2.5, P95Ms: 3.0, P99Ms: 3.5},
	}
	server := 62.0
	noResp := 4.0
	observed := &engine.PhaseObservations{DNS: 3, Connect: 4}
	positiveAttempts := int64(12)
	zeroAttempts := int64(0)
	withPhases := IntervalSummaryRecord{
		Timestamp:        time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC),
		TestID:           "parquet-phases",
		IntervalAttempts: &positiveAttempts,
		AvgDNSMs:         1.5,
		AvgTTFBMs:        70,
		AvgWaitMs:        12,
		PhaseObserved:    observed,
		AvgServerMs:      &server,
		AvgNoResponseMs:  &noResp,
		PhasePercentiles: percentiles,
	}
	zeroInterval := IntervalSummaryRecord{
		Timestamp:        time.Date(2026, time.November, 10, 9, 0, 1, 0, time.UTC),
		TestID:           "parquet-phases",
		IntervalAttempts: &zeroAttempts,
	}
	bareLegacy := IntervalSummaryRecord{
		Timestamp:     time.Date(2026, time.November, 10, 9, 0, 2, 0, time.UTC),
		TestID:        "parquet-phases",
		AvgResponseMs: 50,
	}

	dir := t.TempDir()
	manifest := &RunArchiveManifest{
		TestID:                       "parquet-phases",
		CompletedAt:                  time.Date(2026, time.November, 10, 9, 1, 0, 0, time.UTC),
		TransactionsFile:             "transactions.jsonl",
		TransactionsParquetFile:      "transactions.parquet",
		ResourceSamplesFile:          "resources.jsonl",
		ResourceSamplesParquetFile:   "resources.parquet",
		IntervalSummariesFile:        "interval_summaries.jsonl",
		IntervalSummariesParquetFile: "interval_summaries.parquet",
		IntervalSummaryCount:         3,
	}
	for _, empty := range []string{"transactions.jsonl", "resources.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, empty), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var payload []byte
	for _, row := range []IntervalSummaryRecord{withPhases, zeroInterval, bareLegacy} {
		line, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		payload = append(append(payload, line...), '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.IntervalSummariesFile), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeArchiveParquetFiles(dir, manifest); err != nil {
		t.Fatalf("writeArchiveParquetFiles: %v", err)
	}
	parquetFile, err := localParquet.NewLocalFileReader(filepath.Join(dir, manifest.IntervalSummariesParquetFile))
	if err != nil {
		t.Fatal(err)
	}
	defer parquetFile.Close()
	pr, err := parquetReader.NewParquetReader(parquetFile, new(parquetIntervalSummary), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pr.ReadStop()
	rows := make([]parquetIntervalSummary, int(pr.GetNumRows()))
	if err := pr.Read(&rows); err != nil {
		t.Fatalf("parquet Read: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("parquet rows = %d, want 3", len(rows))
	}
	if rows[0].IntervalAttempts == nil || *rows[0].IntervalAttempts != 12 {
		t.Fatalf("row 0 interval_attempts = %v, want 12", rows[0].IntervalAttempts)
	}
	if rows[1].IntervalAttempts == nil || *rows[1].IntervalAttempts != 0 {
		t.Fatalf("row 1 interval_attempts = %v, want 0", rows[1].IntervalAttempts)
	}
	if rows[2].IntervalAttempts != nil {
		t.Fatalf("legacy row 2 invented interval_attempts = %v", *rows[2].IntervalAttempts)
	}
	if rows[1].NetworkPhasesJSON != "" || rows[2].NetworkPhasesJSON != "" {
		t.Fatalf("phase-less intervals invented network_phases_json: %q / %q", rows[1].NetworkPhasesJSON, rows[2].NetworkPhasesJSON)
	}
	var decoded parquetControllerNetworkPhases
	if err := json.Unmarshal([]byte(rows[0].NetworkPhasesJSON), &decoded); err != nil {
		t.Fatalf("decode network_phases_json: %v", err)
	}
	if decoded.AvgDNSMs != 1.5 || decoded.AvgServerMs == nil || *decoded.AvgServerMs != 62 || decoded.AvgNoResponseMs == nil || *decoded.AvgNoResponseMs != 4 || !reflect.DeepEqual(decoded.PhaseObserved, observed) || !reflect.DeepEqual(decoded.PhasePercentiles, percentiles) {
		t.Fatalf("decoded network_phases_json = %+v", decoded)
	}
}
