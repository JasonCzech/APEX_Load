package storage

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// assertSchemaCatalogFacts checks one declared fact per catalog feature, so a
// loader that drops or misreads any of them fails on both dialects.
func assertSchemaCatalogFacts(t *testing.T, catalog *SchemaCatalog) {
	t.Helper()
	deliveries := catalog.Table("telemetry_notification_deliveries")
	if deliveries == nil {
		t.Fatal("telemetry_notification_deliveries missing from catalog")
	}
	// Composite primary key, in key order, mirrored on the columns.
	if !slices.Equal(deliveries.PrimaryKey, []string{"event_id", "destination"}) {
		t.Errorf("deliveries primary key = %v", deliveries.PrimaryKey)
	}
	if c := deliveries.Column("destination"); c == nil || c.PrimaryKeyPosition != 2 || c.Nullable {
		t.Errorf("deliveries.destination = %+v, want primary-key position 2, NOT NULL", c)
	}
	if c := deliveries.Column("attempts"); c == nil || c.PrimaryKeyPosition != 0 || c.Nullable || schemaLintTypeFamily(catalog.Dialect, c.Type) != "int64" {
		t.Errorf("deliveries.attempts = %+v, want NOT NULL integer outside the key", c)
	}
	// Primary-key-backed index is tagged with its origin.
	var pkIndex *CatalogIndex
	for i := range deliveries.Indexes {
		if deliveries.Indexes[i].Origin == CatalogIndexOriginPrimaryKey {
			pkIndex = &deliveries.Indexes[i]
		}
	}
	if pkIndex == nil || !pkIndex.Unique || !slices.Equal(pkIndex.Columns, []string{"event_id", "destination"}) {
		t.Errorf("deliveries primary-key index = %+v", pkIndex)
	}
	// Foreign key with its delete action and parent columns.
	if len(deliveries.ForeignKeys) != 1 {
		t.Fatalf("deliveries foreign keys = %+v", deliveries.ForeignKeys)
	}
	if key := deliveries.ForeignKeys[0]; !slices.Equal(key.Columns, []string{"event_id"}) || key.ParentTable != "telemetry_notification_events" ||
		!slices.Equal(key.ParentColumns, []string{"id"}) || key.OnDelete != "CASCADE" {
		t.Errorf("deliveries foreign key = %+v", key)
	}
	// Plain non-unique index, columns in order.
	if index := deliveries.Index("idx_telemetry_notification_due"); index == nil || index.Unique || index.Partial || index.Expression ||
		index.Origin != CatalogIndexOriginCreateIndex || !slices.Equal(index.Columns, []string{"state", "next_attempt", "event_id", "destination"}) {
		t.Errorf("idx_telemetry_notification_due = %+v", index)
	}

	// Partial unique index with its predicate.
	jobs := catalog.Table("feature_evaluation_jobs")
	if index := jobs.Index("idx_feature_evaluation_jobs_key"); index == nil || !index.Unique || !index.Partial || index.Predicate == "" ||
		!slices.Equal(index.Columns, []string{"project_id", "actor", "kind", "idempotency_key_hash"}) {
		t.Errorf("idx_feature_evaluation_jobs_key = %+v", index)
	}

	// Expression index: expression keys are empty, column keys keep their names.
	tests := catalog.Table("tests")
	if index := tests.Index("idx_tests_browser_baseline_inventory_v2"); index == nil || !index.Expression ||
		!slices.Equal(index.Columns, []string{"project_id", "", "", "status", "id"}) || len(index.Expressions) != 5 ||
		index.Expressions[0] != "" || !strings.Contains(index.Expressions[2], "scenario_id") ||
		index.Expressions[3] != "" {
		t.Errorf("idx_tests_browser_baseline_inventory_v2 = %+v", index)
	}

	// Per-key sort direction.
	if index := catalog.Table("releases").Index("idx_releases_project_group_updated"); index == nil ||
		!slices.Equal(index.Columns, []string{"project_id", "group_id", "updated_at", "id"}) ||
		!slices.Equal(index.Descending, []bool{false, false, true, false}) {
		t.Errorf("idx_releases_project_group_updated = %+v", index)
	}

	// UNIQUE(project_id, name) in the table definition is a unique constraint.
	var unique bool
	for _, index := range catalog.Table("dynatrace_connections").Indexes {
		unique = unique || (index.Origin == CatalogIndexOriginUnique && index.Unique && slices.Equal(index.Columns, []string{"project_id", "name"}))
	}
	if !unique {
		t.Errorf("dynatrace_connections UNIQUE(project_id, name) not read: %+v", catalog.Table("dynatrace_connections").Indexes)
	}

	// A table without a primary key, whose run key cascades (WP4.6), and a
	// foreign key with no delete action.
	history := catalog.Table("test_history")
	if history == nil || len(history.PrimaryKey) != 0 {
		t.Fatalf("test_history = %+v, want no primary key", history)
	}
	if len(history.ForeignKeys) != 1 || history.ForeignKeys[0].OnDelete != "CASCADE" || history.ForeignKeys[0].ParentTable != "tests" {
		t.Errorf("test_history foreign keys = %+v", history.ForeignKeys)
	}
	if policies := catalog.Table("domain_feature_policies"); policies == nil || len(policies.ForeignKeys) != 1 ||
		policies.ForeignKeys[0].OnDelete != "NO ACTION" || policies.ForeignKeys[0].ParentTable != "domains" {
		t.Errorf("domain_feature_policies foreign keys = %+v", policies)
	}
	if c := history.Column("test_id"); c == nil || !c.Nullable {
		t.Errorf("test_history.test_id = %+v, want nullable", c)
	}

	// Defaults are reported, and absent defaults are distinguishable.
	connections := catalog.Table("prometheus_connections")
	if c := connections.Column("verified_revision"); c == nil || !c.HasDefault || c.Default != "0" {
		t.Errorf("prometheus_connections.verified_revision = %+v, want default 0", c)
	}
	if c := connections.Column("name"); c == nil || c.HasDefault {
		t.Errorf("prometheus_connections.name = %+v, want no default", c)
	}

	// Triggers attach to their table.
	if scripts := catalog.Table("scripts"); scripts == nil || len(scripts.Triggers) == 0 {
		t.Errorf("scripts triggers = %+v, want the content-revision triggers", scripts)
	}
}

func TestSchemaCatalogSQLiteReadsKeysIndexesAndTriggers(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "schema-catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Dialect != string(storeDialectSQLite) {
		t.Fatalf("dialect = %q", catalog.Dialect)
	}
	assertSchemaCatalogFacts(t, catalog)
	if !slices.Contains(catalog.Table("scripts").Triggers, "apexload_script_content_insert") {
		t.Errorf("scripts triggers = %v", catalog.Table("scripts").Triggers)
	}
	for _, name := range catalog.TableNames() {
		if len(name) >= 7 && name[:7] == "sqlite_" {
			t.Errorf("catalog lists SQLite internal table %s", name)
		}
	}

	// The catalog reflects the live database, not the declared DDL: an index
	// created after boot appears, with an expression key and a predicate.
	if _, err := store.db.Exec(`CREATE INDEX schema_catalog_probe ON test_history(substr(metrics_json, 1, 4) DESC, test_id COLLATE NOCASE ASC) WHERE test_id IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	probe := reloaded.Table("test_history").Index("schema_catalog_probe")
	if probe == nil || !probe.Expression || !probe.Partial || probe.Predicate != "test_id IS NOT NULL" ||
		!slices.Equal(probe.Columns, []string{"", "test_id"}) || probe.Origin != CatalogIndexOriginCreateIndex ||
		!slices.Equal(probe.Descending, []bool{true, false}) || !slices.Equal(probe.Expressions, []string{"substr(metrics_json, 1, 4)", ""}) {
		t.Fatalf("probe index = %+v", probe)
	}

	// A bracket-quoted column and a comment holding a comma must not shift the
	// expression text onto the wrong key.
	if _, err := store.db.Exec("CREATE INDEX schema_catalog_probe_quoted ON test_history([test_id], lower(metrics_json) /* a, b */)"); err != nil {
		t.Fatal(err)
	}
	reloaded, err = store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	quoted := reloaded.Table("test_history").Index("schema_catalog_probe_quoted")
	if quoted == nil || !slices.Equal(quoted.Columns, []string{"test_id", ""}) || !slices.Equal(quoted.Expressions, []string{"", "lower(metrics_json)"}) {
		t.Fatalf("quoted probe index = %+v", quoted)
	}
}

func TestSchemaCatalogSplitsSQLiteIndexKeyTexts(t *testing.T) {
	for _, tc := range []struct {
		ddl  string
		want []string
	}{
		{`CREATE INDEX i ON t(a, lower(b), c DESC)`, []string{"a", "lower(b)", "c"}},
		{`CREATE INDEX i ON [my table]([a,b], substr(x, 1, 2))`, []string{"[a,b]", "substr(x, 1, 2)"}},
		{"CREATE INDEX i ON `t`(`a,b`, c)", []string{"`a,b`", "c"}},
		{`CREATE INDEX i ON "t"(coalesce(x, ','), y COLLATE NOCASE ASC)`, []string{"coalesce(x, ',')", "y"}},
		{"CREATE INDEX i ON t(a /* x, y */, b -- c, d\n, e)", []string{"a", "b", "e"}},
		{`CREATE INDEX i ON t(a) WHERE b IN (1, 2)`, []string{"a"}},
		{`CREATE INDEX i ON t(a, 'it''s, quoted')`, []string{"a", "'it''s, quoted'"}},
		{`CREATE INDEX i ON t(a, b`, nil},
		{"CREATE INDEX i ON t(a /* unterminated", nil},
		{``, nil},
	} {
		if got := sqliteIndexKeyTexts(tc.ddl); !slices.Equal(got, tc.want) {
			t.Errorf("sqliteIndexKeyTexts(%q) = %q, want %q", tc.ddl, got, tc.want)
		}
	}
}

func TestSchemaCatalogNormalisesDeleteActions(t *testing.T) {
	for input, want := range map[string]string{
		"c": "CASCADE", "CASCADE": "CASCADE", "n": "SET NULL", "SET  NULL": "SET NULL", "d": "SET DEFAULT",
		"r": "RESTRICT", "RESTRICT": "RESTRICT", "a": "NO ACTION", "NO ACTION": "NO ACTION", "": "NO ACTION",
	} {
		if got := normaliseForeignKeyAction(input); got != want {
			t.Errorf("normaliseForeignKeyAction(%q) = %q, want %q", input, got, want)
		}
	}
}
