package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func storedIntervalRecords(t *testing.T, store *SQLiteStore, testID string) []IntervalSummaryRecord {
	t.Helper()
	rows, err := store.getTypedHistoryLimit(testID, 0)
	if err != nil {
		t.Fatal(err)
	}
	records := make([]IntervalSummaryRecord, 0, len(rows))
	for _, row := range rows {
		records = append(records, row.(IntervalSummaryRecord))
	}
	return records
}

// TestMigration123AddsDeviceJSON: migration 123 adds device_json to
// test_interval_summaries. A row written before it reads back with no
// device summary (unknown); one written after keeps its device series.
func TestMigration123AddsDeviceJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-123.db")
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	withSchemaMigrations(t, schemaMigrationsThrough(t, 122)...)
	at122, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open store at 122: %v", err)
	}
	if err := at122.SaveTest(&TestRecord{ID: "device-run", Name: "Device", Status: "RUNNING", StartTime: at}); err != nil {
		t.Fatal(err)
	}
	if _, err := at122.db.Exec(`INSERT INTO test_interval_summaries (test_id, schema_version, timestamp, active_vusers, tps, avg_response_ms, error_pct, total_transactions, total_errors, p50_ms, p90_ms, p95_ms, p99_ms)
		VALUES (?, ?, ?, 1, 3, 0, 0, 3, 0, 0, 0, 0, 0)`, "device-run", "apexload.interval-summary.v8", at); err != nil {
		t.Fatal(err)
	}
	if err := at122.Close(); err != nil {
		t.Fatal(err)
	}

	withSchemaMigrations(t, schemaMigrationsThrough(t, 123)...)
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("upgrade to 123: %v", err)
	}
	defer store.Close()
	device := &protocol.DeviceSummary{}
	device.AddSamples("Pixel 8", "com.example.app", []protocol.DeviceSample{{At: at.Add(time.Second), Values: map[string]float64{protocol.DeviceMetricCPUPct: 12.5}}})
	if err := store.SaveHistory("device-run", at.Add(time.Second), map[string]any{"timestamp": at.Add(time.Second), "tps": 4.0, "device": device}); err != nil {
		t.Fatal(err)
	}
	records := storedIntervalRecords(t, store, "device-run")
	if len(records) != 2 {
		t.Fatalf("%d rows", len(records))
	}
	if records[0].Device != nil {
		t.Fatalf("a row written before 123 reads back a device summary: %+v", records[0].Device)
	}
	got := records[1].Device
	if got == nil || got.SampleCount != 1 || got.Devices["Pixel 8"].Metrics[protocol.DeviceMetricCPUPct].Last != 12.5 {
		t.Fatalf("device = %+v", got)
	}
	if records[1].SchemaVersion != intervalSummarySchemaVersion {
		t.Fatalf("schema version %q", records[1].SchemaVersion)
	}
}

// Stored interval history keeps each browser summary's document_loads
// (the population FCP, LCP and TTFB average over), overall and per device.
func TestIntervalHistoryKeepsBrowserDocumentLoads(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if err := store.SaveTest(&TestRecord{ID: "browser-run", Name: "Browser", Status: "RUNNING", StartTime: at}); err != nil {
		t.Fatal(err)
	}
	metrics := map[string]any{
		"timestamp":         at,
		"browser":           map[string]any{"samples": 10, "document_loads": 4, "avg_fcp_ms": 800.0},
		"browser_by_device": map[string]any{"Pixel": map[string]any{"device_profile": "Pixel", "samples": 6, "document_loads": 2, "avg_fcp_ms": 900.0}},
	}
	if err := store.SaveHistory("browser-run", at, metrics); err != nil {
		t.Fatal(err)
	}
	records := storedIntervalRecords(t, store, "browser-run")
	if len(records) != 1 || records[0].Browser == nil || records[0].Browser.DocumentLoads != 4 {
		t.Fatalf("browser = %+v", records[0].Browser)
	}
	if device := records[0].BrowserByDevice["Pixel"]; device == nil || device.DocumentLoads != 2 {
		t.Fatalf("browser by device = %+v", device)
	}
}
