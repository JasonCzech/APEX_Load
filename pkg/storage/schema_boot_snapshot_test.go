package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// updateFreshSchemaFixture regenerates testdata/fresh_schema_*.json from the
// current build. The fixtures were captured from origin/main at schema v93,
// before the quiet-boot change (Phase 1), so the comparison proves that the
// catalog-guarded, marker-gated init() builds exactly the schema and seed rows
// the converge-everything init() built. A later schema change regenerates them:
//
//	go test ./pkg/storage -run FreshSchemaMatchesFixture -update-fresh-schema-fixture
//	APEXLOAD_TEST_POSTGRES_URL=... go test -tags postgres_integration ./pkg/storage \
//		-run FreshSchemaMatchesFixture -update-fresh-schema-fixture
var updateFreshSchemaFixture = flag.Bool("update-fresh-schema-fixture", false, "rewrite testdata/fresh_schema_*.json from the current build")

// freshSchemaSnapshot is a dialect-specific, deterministic description of a
// database: every schema object's definition (hashed, so the fixture stays
// small but a difference still names the object) and the rows of the tables
// init() seeds. Time-valued columns and random revision nonces are left out of
// the rows; everything else is compared verbatim.
type freshSchemaSnapshot struct {
	Dialect string              `json:"dialect"`
	Objects map[string]string   `json:"objects"`
	Rows    map[string][]string `json:"rows"`
}

// freshSchemaSeedTables are the tables a fresh init() writes rows into.
// schema_migrations is excluded (its row set grows with every release) and so
// is schema_backfills (it did not exist before Phase 1).
var freshSchemaSeedTables = []string{
	"application_repositories", "applications", "domains", "object_activity_migrations",
	"projects", "releases", "repository_categories", "scenarios", "scheduler_content_revision",
	"start_admission_revision",
}

func hashSchemaDefinition(definition string) string {
	sum := sha256.Sum256([]byte(definition))
	return hex.EncodeToString(sum[:])
}

func captureFreshSchemaSnapshot(t *testing.T, s *SQLiteStore) freshSchemaSnapshot {
	t.Helper()
	ctx := context.Background()
	snapshot := freshSchemaSnapshot{Dialect: string(s.db.dialect), Objects: map[string]string{}, Rows: map[string][]string{}}
	add := func(key, definition string) {
		if _, dup := snapshot.Objects[key]; dup {
			t.Fatalf("duplicate snapshot object %s", key)
		}
		snapshot.Objects[key] = hashSchemaDefinition(definition)
	}
	collect := func(query string, scan func(*sql.Rows) error) {
		t.Helper()
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			t.Fatalf("snapshot query %q: %v", query, err)
		}
		if err := collectRows(rows, scan); err != nil {
			t.Fatalf("snapshot query %q: %v", query, err)
		}
	}
	if s.db.dialect == storeDialectSQLite {
		collect(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_stat%' ORDER BY type, name`, func(rows *sql.Rows) error {
			var kind, name, table, definition string
			if err := rows.Scan(&kind, &name, &table, &definition); err != nil {
				return err
			}
			add(kind+":"+name, table+"\x00"+definition)
			return nil
		})
	} else {
		var schema string
		if err := s.db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			t.Fatal(err)
		}
		local := func(text string) string { return strings.ReplaceAll(text, schema+".", "{schema}.") }
		columns := map[string][]string{}
		collect(`SELECT table_name, column_name, data_type, is_nullable, COALESCE(column_default, ''), ordinal_position
			FROM information_schema.columns WHERE table_schema = current_schema() ORDER BY table_name, ordinal_position`, func(rows *sql.Rows) error {
			var table, column, dataType, nullable, defaultValue string
			var position int
			if err := rows.Scan(&table, &column, &dataType, &nullable, &defaultValue, &position); err != nil {
				return err
			}
			columns[table] = append(columns[table], fmt.Sprintf("%d|%s|%s|%s|%s", position, column, dataType, nullable, local(defaultValue)))
			return nil
		})
		for table, list := range columns {
			add("table:"+table, strings.Join(list, "\n"))
		}
		collect(`SELECT c.relname, k.conname, pg_get_constraintdef(k.oid), k.convalidated
			FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() ORDER BY c.relname, k.conname`, func(rows *sql.Rows) error {
			var table, name, definition string
			var validated bool
			if err := rows.Scan(&table, &name, &definition, &validated); err != nil {
				return err
			}
			add("constraint:"+table+"."+name, fmt.Sprintf("%s|validated=%t", local(definition), validated))
			return nil
		})
		collect(`SELECT tablename, indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema() ORDER BY indexname`, func(rows *sql.Rows) error {
			var table, name, definition string
			if err := rows.Scan(&table, &name, &definition); err != nil {
				return err
			}
			add("index:"+name, table+"\x00"+local(definition))
			return nil
		})
		collect(`SELECT c.relname, t.tgname, pg_get_triggerdef(t.oid), t.tgenabled::text
			FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() AND NOT t.tgisinternal ORDER BY c.relname, t.tgname`, func(rows *sql.Rows) error {
			var table, name, definition, enabled string
			if err := rows.Scan(&table, &name, &definition, &enabled); err != nil {
				return err
			}
			add("trigger:"+table+"."+name, local(definition)+"|"+enabled)
			return nil
		})
		collect(`SELECT p.oid::regprocedure::text, pg_get_functiondef(p.oid)
			FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = current_schema() ORDER BY 1`, func(rows *sql.Rows) error {
			var name, definition string
			if err := rows.Scan(&name, &definition); err != nil {
				return err
			}
			add("function:"+local(name), local(definition))
			return nil
		})
		collect(`SELECT c.relname, COALESCE(pg_get_serial_sequence(d.refobjid::regclass::text, a.attname), '')
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			LEFT JOIN pg_depend d ON d.objid = c.oid AND d.deptype = 'a' AND d.refclassid = 'pg_class'::regclass
			LEFT JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
			WHERE n.nspname = current_schema() AND c.relkind = 'S' ORDER BY c.relname`, func(rows *sql.Rows) error {
			var name, owner string
			if err := rows.Scan(&name, &owner); err != nil {
				return err
			}
			add("sequence:"+name, local(owner))
			return nil
		})
	}
	for _, table := range freshSchemaSeedTables {
		rows, err := s.db.QueryContext(ctx, `SELECT * FROM `+table)
		if err != nil {
			t.Fatalf("snapshot rows of %s: %v", table, err)
		}
		names, err := rows.Columns()
		if err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rendered := []string{}
		if err := collectRows(rows, func(rows *sql.Rows) error {
			values := make([]any, len(names))
			pointers := make([]any, len(names))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				return err
			}
			fields := make([]string, 0, len(names))
			for i, name := range names {
				if strings.HasSuffix(name, "_at") || name == "content_revision" {
					continue
				}
				if _, isTime := values[i].(time.Time); isTime {
					continue
				}
				value := values[i]
				if raw, ok := value.([]byte); ok {
					value = string(raw)
				}
				fields = append(fields, fmt.Sprintf("%s=%v", name, value))
			}
			rendered = append(rendered, strings.Join(fields, "|"))
			return nil
		}); err != nil {
			t.Fatalf("snapshot rows of %s: %v", table, err)
		}
		sort.Strings(rendered)
		snapshot.Rows[table] = rendered
	}
	return snapshot
}

func freshSchemaFixturePath(dialect storeDialect) string {
	return filepath.Join("testdata", "fresh_schema_"+string(dialect)+".json")
}

func writeFreshSchemaFixture(t *testing.T, snapshot freshSchemaSnapshot) {
	t.Helper()
	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("testdata", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshSchemaFixturePath(storeDialect(snapshot.Dialect)), append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFreshSchemaFixture(t *testing.T, dialect storeDialect) freshSchemaSnapshot {
	t.Helper()
	encoded, err := os.ReadFile(freshSchemaFixturePath(dialect))
	if err != nil {
		t.Fatalf("read fresh-schema fixture: %v", err)
	}
	var snapshot freshSchemaSnapshot
	if err := json.Unmarshal(encoded, &snapshot); err != nil {
		t.Fatalf("decode fresh-schema fixture: %v", err)
	}
	return snapshot
}
