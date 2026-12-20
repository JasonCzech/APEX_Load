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
