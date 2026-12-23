//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// On Postgres, an interval's device summary (device_json) and its browser
// document_loads counts survive a controller restart.
func TestPostgresDeviceHistoryRestartAndRoundTrip(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if url == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("apexload_device_history_%d", time.Now().UnixNano())
	quoted := quotePostgresIdentifier(schema)
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(cleanup, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	scoped := postgresIntegrationURLWithSearchPath(t, url, schema)
	store, err := NewPostgresStore(scoped, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := store.SaveTest(&TestRecord{ID: "device", Name: "device", Status: "RUNNING", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	device := &protocol.DeviceSummary{}
	device.AddSamples("Pixel 8", "com.example.app", []protocol.DeviceSample{{At: now, Values: map[string]float64{protocol.DeviceMetricCPUPct: 12.5}}})
	device.AddCounters("Pixel 8", 2, 1)
	if err := store.SaveHistory("device", now, map[string]any{
		"timestamp": now, "tps": 3.0, "device": device,
		"browser": map[string]any{"samples": 4, "document_loads": 3, "avg_fcp_ms": 700.0},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = NewPostgresStore(scoped, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stored, err := store.GetHistory("device")
	if err != nil || len(stored) != 1 {
		t.Fatalf("history after restart: %d rows, %v", len(stored), err)
	}
	record := stored[0].(IntervalSummaryRecord)
	got := record.Device
	if got == nil || got.SampleCount != 1 || got.SkippedTicks != 2 || got.DroppedSamples != 1 {
		t.Fatalf("device after restart = %+v", got)
	}
	if cpu := got.Devices["Pixel 8"].Metrics[protocol.DeviceMetricCPUPct]; cpu == nil || cpu.Last != 12.5 {
		t.Fatalf("cpu after restart = %+v", cpu)
	}
	if record.Browser == nil || record.Browser.DocumentLoads != 3 {
		t.Fatalf("browser after restart = %+v", record.Browser)
	}
}

// TestPostgresMigration123AddsDeviceJSON: on PostgreSQL, migration 123 adds
// device_json to a version-122 test_interval_summaries. A row written
// before it reads back with no device summary (unknown); one written after
// keeps its device series.
func TestPostgresMigration123AddsDeviceJSON(t *testing.T) {
	scopedURL := newPostgresTestSchema(t, "device_migration_123")
	rawDB := openRawPostgresDBForTest(t, scopedURL)
	ctx := context.Background()
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	hasDeviceJSON := func() bool {
		t.Helper()
		var count int
		if err := rawDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'test_interval_summaries' AND column_name = 'device_json'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count == 1
	}

	withSchemaMigrations(t, schemaMigrationsThrough(t, 122)...)
	at122, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("open store at 122: %v", err)
	}
	if hasDeviceJSON() {
		t.Fatal("device_json exists before migration 123")
	}
	if err := at122.SaveTest(&TestRecord{ID: "device-run", Name: "Device", Status: "RUNNING", StartTime: at}); err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.ExecContext(ctx, `INSERT INTO test_interval_summaries (test_id, schema_version, timestamp, active_vusers, tps, avg_response_ms, error_pct, total_transactions, total_errors, p50_ms, p90_ms, p95_ms, p99_ms)
		VALUES ($1, $2, $3, 1, 3, 0, 0, 3, 0, 0, 0, 0, 0)`, "device-run", "apexload.interval-summary.v8", at); err != nil {
		t.Fatal(err)
	}
	if err := at122.Close(); err != nil {
		t.Fatal(err)
	}

	withSchemaMigrations(t, schemaMigrationsThrough(t, 123)...)
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("upgrade to 123: %v", err)
	}
	defer store.Close()
	if !hasDeviceJSON() {
		t.Fatal("migration 123 did not add device_json")
	}
	device := &protocol.DeviceSummary{}
	device.AddSamples("Pixel 8", "com.example.app", []protocol.DeviceSample{{At: at.Add(time.Second), Values: map[string]float64{protocol.DeviceMetricCPUPct: 12.5}}})
	if err := store.SaveHistory("device-run", at.Add(time.Second), map[string]any{"timestamp": at.Add(time.Second), "tps": 4.0, "device": device}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.GetHistory("device-run")
	if err != nil || len(rows) != 2 {
		t.Fatalf("history after the upgrade: %d rows, %v", len(rows), err)
	}
	before, after := rows[0].(IntervalSummaryRecord), rows[1].(IntervalSummaryRecord)
	if before.Device != nil {
		t.Fatalf("a row written before 123 reads back a device summary: %+v", before.Device)
	}
	if got := after.Device; got == nil || got.SampleCount != 1 || got.Devices["Pixel 8"].Metrics[protocol.DeviceMetricCPUPct].Last != 12.5 {
		t.Fatalf("device = %+v", got)
	}
	if after.SchemaVersion != intervalSummarySchemaVersion {
		t.Fatalf("schema version %q", after.SchemaVersion)
	}
}
