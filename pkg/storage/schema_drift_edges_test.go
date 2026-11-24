package storage

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Edge cases of the drift report found in review (PR 3B round 1), kept as
// regression tests.

func execOnStore(t *testing.T, store *SQLiteStore, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// TestSQLiteIndexCollationChangeIsDrift: an index re-created with the same
// name and key but another collation is reported.
func TestSQLiteIndexCollationChangeIsDrift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "collate.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	execOnStore(t, store, `DROP INDEX idx_admin_support_requests_project_id`,
		`CREATE INDEX idx_admin_support_requests_project_id ON admin_support_requests (project_id COLLATE NOCASE)`)
	_ = store.Close()
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(driftKeys(status.Drift), "\n"); got != "changed index admin_support_requests idx_admin_support_requests_project_id" {
		t.Fatalf("drift = %q", got)
	}
}

// TestSQLiteForeignKeyOnUpdateChangeIsDrift: a foreign key whose ON UPDATE
// action changed is reported (the comparison keys on ON DELETE and ON
// UPDATE).
func TestSQLiteForeignKeyOnUpdateChangeIsDrift(t *testing.T) {
	want := &SchemaCatalog{Tables: map[string]*CatalogTable{"t": {Name: "t", ForeignKeys: []CatalogForeignKey{{Columns: []string{"p"}, ParentTable: "p", ParentColumns: []string{"id"}, OnDelete: "CASCADE", OnUpdate: "NO ACTION"}}}}}
	got := &SchemaCatalog{Tables: map[string]*CatalogTable{"t": {Name: "t", ForeignKeys: []CatalogForeignKey{{Columns: []string{"p"}, ParentTable: "p", ParentColumns: []string{"id"}, OnDelete: "CASCADE", OnUpdate: "CASCADE"}}}}}
	if drift := compareSchemaCatalogs(want, got, schemaCompareOptions{}); len(drift) != 1 || drift[0].Problem != "changed" {
		t.Fatalf("drift = %v", drift)
	}
}

// TestDriftReappearingInProcessIsLoggedAgain: drift that a clean start
// cleared and that comes back within one process is logged again.
func TestDriftReappearingInProcessIsLoggedAgain(t *testing.T) {
	var buffer syncLogBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	path := filepath.Join(t.TempDir(), "relog.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	const drop = `DROP INDEX idx_tests_status_start_time`
	var create string
	if err := store.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'idx_tests_status_start_time'`).Scan(&create); err != nil {
		t.Fatal(err)
	}
	execOnStore(t, store, drop)
	_ = store.Close()
	reopen := func(statements ...string) {
		t.Helper()
		s, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatal(err)
		}
		execOnStore(t, s, statements...)
		_ = s.Close()
	}
	reopen()
	if !strings.Contains(buffer.String(), "differs from this build") {
		t.Fatalf("first drift not logged:\n%s", buffer.String())
	}
	buffer.Reset()
	reopen()
	if strings.Contains(buffer.String(), "differs from this build") {
		t.Fatal("the same drift was logged again on the next start")
	}
	reopen(create) // the start that re-creates it still saw it
	reopen()       // clean
	reopen(drop)   // clean start, then dropped again
	buffer.Reset()
	reopen()
	if !strings.Contains(buffer.String(), "differs from this build") {
		t.Fatal("the same drift, gone and back again, was not logged the second time")
	}
}

// TestUnverifiedGoldenLogsOnce: a golden catalog of another head is logged
// once per process and database, not on every start.
func TestUnverifiedGoldenLogsOnce(t *testing.T) {
	withSchemaGolden(t, storeDialectSQLite, schemaGoldenCatalog{Dialect: "sqlite", Version: baselineSchemaVersion, Fingerprint: "other"})
	var buffer syncLogBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	path := filepath.Join(t.TempDir(), "unverified.db")
	for range 3 {
		store, err := NewSQLiteStore(path)
		if err != nil {
			t.Fatal(err)
		}
		_ = store.Close()
	}
	if n := strings.Count(buffer.String(), "golden catalog describes schema version"); n != 1 {
		t.Fatalf("the unverified comparison was logged %d times:\n%s", n, buffer.String())
	}
}

// TestReadOnlyStoreMarksNothingRepairable: on a database this process may
// not write, a missing index is not repairable, and its detail says why.
func TestReadOnlyStoreMarksNothingRepairable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	execOnStore(t, store, `DROP INDEX idx_tests_status_start_time`)
	_ = store.Close()
	if err := makeReadOnly(t, path); err != nil {
		t.Skip(err)
	}
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Drift) != 1 || status.Drift[0].Repairable || !strings.Contains(status.Drift[0].Detail, "read-only") {
		t.Fatalf("drift = %+v", status.Drift)
	}
}

// TestUnverifiedGoldenStillMarksAMissingTrackingTriggerRepairable: without a
// golden comparison a missing tracking trigger is reported as a trigger and
// marked repairable, as repair mode re-creates it.
func TestUnverifiedGoldenStillMarksAMissingTrackingTriggerRepairable(t *testing.T) {
	withSchemaGolden(t, storeDialectSQLite, schemaGoldenCatalog{Dialect: "sqlite", Version: baselineSchemaVersion, Fingerprint: "other"})
	path := filepath.Join(t.TempDir(), "unv.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	execOnStore(t, store, `DROP TRIGGER apexload_scheduler_content_scripts_INSERT`)
	_ = store.Close()
	status, err := reopenSQLiteForDrift(t, path).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range status.Drift {
		if item.Name == "apexload_scheduler_content_scripts_INSERT" {
			found = true
			if item.Kind != "trigger" || item.Problem != "missing" || !item.Repairable {
				t.Errorf("missing trigger reported as %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("missing trigger not reported: %v", status.Drift)
	}
}

// TestSchemaStatusSaysWhenDriftWasChecked: the drift carries the time of
// this controller's check.
func TestSchemaStatusSaysWhenDriftWasChecked(t *testing.T) {
	before := time.Now().UTC().Add(-time.Second)
	status, err := reopenSQLiteForDrift(t, filepath.Join(t.TempDir(), "at.db")).SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status.DriftCheckedAt == nil || status.DriftCheckedAt.Before(before) || status.DriftCheckedAt.After(time.Now().UTC().Add(time.Second)) {
		t.Fatalf("drift checked at %v", status.DriftCheckedAt)
	}
}

// TestTimescaleExclusionsCoverOnlyWhatTimescaleCreates: on a hypertable
// only TimescaleDB's own time index and insert blocker are excluded; another
// unexpected index or trigger there is still drift.
func TestTimescaleExclusionsCoverOnlyWhatTimescaleCreates(t *testing.T) {
	want := &SchemaCatalog{Tables: map[string]*CatalogTable{"test_interval_summaries": {Name: "test_interval_summaries",
		Columns: []CatalogColumn{{Name: "timestamp", Type: "timestamp with time zone", Nullable: true}}}}}
	got := &SchemaCatalog{Tables: map[string]*CatalogTable{"test_interval_summaries": {Name: "test_interval_summaries",
		Columns: []CatalogColumn{{Name: "timestamp", Type: "timestamp with time zone"}},
		Indexes: []CatalogIndex{
			{Name: "test_interval_summaries_timestamp_idx", Columns: []string{"timestamp"}, Origin: CatalogIndexOriginCreateIndex},
			{Name: "stray_index", Columns: []string{"timestamp"}, Origin: CatalogIndexOriginCreateIndex},
		},
		Triggers: []string{"stray_trigger", "ts_insert_blocker"}}}}
	drift := compareSchemaCatalogs(want, got, schemaCompareOptions{hypertables: map[string]string{"test_interval_summaries": "timestamp"}})
	if keys := strings.Join(driftKeys(drift), "\n"); keys != "unexpected index test_interval_summaries stray_index\nunexpected trigger test_interval_summaries stray_trigger" {
		t.Fatalf("drift = %s", keys)
	}
}

// syncLogBuffer is a bytes.Buffer safe for a slog handler and a reader.
type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}
