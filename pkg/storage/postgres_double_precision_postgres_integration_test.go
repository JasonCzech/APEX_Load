//go:build postgres_integration

package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// w3dPostgresURL is a URL whose search_path is a new w3d_ schema, dropped
// after the test.
func w3dPostgresURL(t *testing.T, label string) string {
	t.Helper()
	admin, databaseURL := baselinePostgresAdmin(t)
	name := fmt.Sprintf("w3d_%s_%d", label, time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + quotePostgresIdentifier(name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(name) + " CASCADE"); err != nil {
			t.Errorf("drop %s: %v", name, err)
		}
	})
	return postgresURLWithSearchPath(t, databaseURL, name)
}

// wp36FloatColumns are the baseline's floating-point columns (WP3.6), in
// name order.
var wp36FloatColumns = []string{
	"scenario_scripts.transaction_response_time_sla_ms",
	"test_interval_summaries.avg_response_ms",
	"test_interval_summaries.controller_fanout_lag_ms",
	"test_interval_summaries.error_pct",
	"test_interval_summaries.generator_processing_lag_ms",
	"test_interval_summaries.p50_ms",
	"test_interval_summaries.p90_ms",
	"test_interval_summaries.p95_ms",
	"test_interval_summaries.p99_ms",
	"test_interval_summaries.sample_age_ms",
	"test_interval_summaries.tps",
	"test_interval_summaries.transport_lag_ms",
}

// TestPostgresFloatColumnsAreEightByte (WP3.6): every floating-point column of
// a fresh PostgreSQL baseline is float8, as SQLite REAL is; none is float4.
func TestPostgresFloatColumnsAreEightByte(t *testing.T) {
	scoped := w3dPostgresURL(t, "float_catalog")
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	raw := openRawPostgres(t, scoped)
	rows, err := raw.Query(`SELECT c.relname || '.' || a.attname, t.typname
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_type t ON t.oid = a.atttypid
		WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p')
		  AND a.attnum > 0 AND NOT a.attisdropped
		  AND t.typname IN ('float4', 'float8', 'numeric')
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var column, typeName string
		if err := rows.Scan(&column, &typeName); err != nil {
			t.Fatal(err)
		}
		if typeName != "float8" {
			t.Errorf("%s is %s, want float8", column, typeName)
		}
		got = append(got, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, wp36FloatColumns) {
		t.Fatalf("floating-point columns = %v, want %v", got, wp36FloatColumns)
	}

	// The catalog loader agrees: no column of type real.
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range catalog.Tables {
		for _, column := range table.Columns {
			if column.Type == "real" {
				t.Errorf("catalog reports %s.%s as real", table.Name, column.Name)
			}
		}
	}
}

// TestPostgresFloatColumnsRoundTripEightBytePrecision (WP3.6): 123456.789
// survives a write and a read on PostgreSQL, through the store's own history
// path and on every float column (a 4-byte real reads it back as 123456.79).
func TestPostgresFloatColumnsRoundTripEightBytePrecision(t *testing.T) {
	const value = 123456.789
	store := openPostgresBootStore(t, w3dPostgresURL(t, "float_round_trip"))
	defer closePostgresStore(t, store)
	if err := store.SaveTest(&TestRecord{ID: "wp36", Name: "WP3.6", Status: "RUNNING", StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	timestamp := time.Date(2026, time.November, 23, 12, 0, 0, 0, time.UTC)
	if err := store.SaveHistory("wp36", timestamp, map[string]any{
		"timestamp": timestamp, "tps": value, "avg_response_ms": value, "error_pct": value,
		"p50_ms": value, "p90_ms": value, "p95_ms": value, "p99_ms": value,
	}); err != nil {
		t.Fatal(err)
	}
	history, err := store.GetHistory("wp36")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 {
		t.Fatalf("history length = %d, want 1", len(history))
	}
	record, ok := history[0].(IntervalSummaryRecord)
	if !ok {
		t.Fatalf("expected a typed interval summary, got %#v", history[0])
	}
	for name, got := range map[string]float64{
		"tps": record.TPS, "avg_response_ms": record.AvgResponseMs, "error_pct": record.ErrorPct,
		"p50_ms": record.P50Ms, "p90_ms": record.P90Ms, "p95_ms": record.P95Ms, "p99_ms": record.P99Ms,
	} {
		if got != value {
			t.Errorf("%s read back as %v, want %v", name, got, value)
		}
	}

	// Every float column, including the lag columns and the scenario
	// script SLA, on a raw write and read.
	if _, err := store.db.Exec(`INSERT INTO scenarios (id, project_id, name, duration, created_at, updated_at) VALUES ('wp36-scenario', 'unassigned', 'WP3.6', '1m', ?, ?)`, timestamp, timestamp); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO scripts (id, name, project_id) VALUES ('wp36-script', 'WP3.6', 'unassigned')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO scenario_scripts (scenario_id, sort_order, script_id) VALUES ('wp36-scenario', 0, 'wp36-script')`); err != nil {
		t.Fatal(err)
	}
	for _, column := range wp36FloatColumns {
		table, name, _ := strings.Cut(column, ".")
		if _, err := store.db.Exec(`UPDATE `+table+` SET `+name+` = ?`, value); err != nil {
			t.Fatalf("write %s: %v", column, err)
		}
		var got float64
		if err := store.db.QueryRow(`SELECT ` + name + ` FROM ` + table).Scan(&got); err != nil {
			t.Fatalf("read %s: %v", column, err)
		}
		if got != value {
			t.Errorf("%s read back as %v, want %v", column, got, value)
		}
	}
}
