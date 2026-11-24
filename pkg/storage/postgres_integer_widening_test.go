package storage

import (
	"regexp"
	"strings"
	"testing"
)

func TestRewriteSQLWidensDDLIntegerToBigint(t *testing.T) {
	ddl := `CREATE TABLE IF NOT EXISTS tests (
		id TEXT PRIMARY KEY,
		shakeout_enabled INTEGER DEFAULT 0,
		duration_ns INTEGER,
		cumulative_pause_ns INTEGER NOT NULL DEFAULT 0,
		note TEXT DEFAULT 'INTEGER'
	)`
	got := rewriteSQL(ddl, storeDialectPostgres)
	for _, want := range []string{
		"shakeout_enabled BOOLEAN DEFAULT FALSE",
		"duration_ns BIGINT",
		"cumulative_pause_ns BIGINT NOT NULL DEFAULT 0",
		"DEFAULT 'INTEGER'",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rewritten DDL missing %q:\n%s", want, got)
		}
	}

	alter := `ALTER TABLE tests ADD COLUMN paused_ns INTEGER NOT NULL DEFAULT 0`
	if got := rewriteSQL(alter, storeDialectPostgres); !strings.Contains(got, "paused_ns BIGINT NOT NULL DEFAULT 0") {
		t.Fatalf("rewritten ALTER = %q, want BIGINT column", got)
	}

	// DML casts are small counters and must keep their original semantics.
	dml := `UPDATE app_settings SET value = CAST(value AS INTEGER) + 1 WHERE key = ?`
	if got := rewriteSQL(dml, storeDialectPostgres); !strings.Contains(got, "CAST(value AS INTEGER)") {
		t.Fatalf("DML cast was rewritten: %q", got)
	}

	if got := rewriteSQL(ddl, storeDialectSQLite); got != ddl {
		t.Fatalf("SQLite DDL must be unchanged, got %q", got)
	}
}

// TestPostgresSchemaDeclaresNoInt4Columns drives the real schema through the
// Postgres rewriter: no column may come out as int4, which cannot hold the
// int64 values the SQLite-first schema stores in INTEGER columns.
func TestPostgresSchemaDeclaresNoInt4Columns(t *testing.T) {
	stmts := append([]string{schemaMigrationLedgerDDL}, schemaCreateTableStatements()...)
	int4 := regexp.MustCompile(`(?i)\b(?:INTEGER|INT|INT4|SERIAL)\b`)
	for _, stmt := range stmts {
		rewritten := rewriteSQL(stmt, storeDialectPostgres)
		var code strings.Builder
		rewriteSQLCodeSegments(rewritten, func(segment string) string {
			code.WriteString(segment)
			code.WriteString(" ")
			return segment
		})
		if match := int4.FindString(code.String()); match != "" {
			t.Errorf("rewritten Postgres DDL still declares %q:\n%s", match, strings.TrimSpace(rewritten))
		}
	}
}

// TestRewriteSQLWidensDDLRealToDoublePrecision (WP3.6): DDL REAL becomes
// DOUBLE PRECISION on PostgreSQL, matching SQLite's 8-byte REAL, and nothing
// else that spells REAL changes: identifiers containing the word, quoted
// identifiers, string literals, comments and DML.
func TestRewriteSQLWidensDDLRealToDoublePrecision(t *testing.T) {
	ddl := `CREATE TABLE IF NOT EXISTS samples (
		id TEXT PRIMARY KEY,
		tps REAL,
		p99_ms real NOT NULL DEFAULT 0,
		real_time_ms INTEGER,
		surreal TEXT,
		"REAL" TEXT,
		note TEXT DEFAULT 'REAL', -- a REAL comment
		/* REAL */ unreal_ms TEXT
	)`
	got := rewriteSQL(ddl, storeDialectPostgres)
	for _, want := range []string{
		"tps DOUBLE PRECISION,",
		"p99_ms DOUBLE PRECISION NOT NULL DEFAULT 0",
		"real_time_ms BIGINT",
		"surreal TEXT",
		`"REAL" TEXT`,
		"DEFAULT 'REAL'",
		"-- a REAL comment",
		"/* REAL */ unreal_ms TEXT",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rewritten DDL missing %q:\n%s", want, got)
		}
	}

	alter := `ALTER TABLE samples ADD COLUMN sample_age_ms REAL`
	if got := rewriteSQL(alter, storeDialectPostgres); !strings.Contains(got, "sample_age_ms DOUBLE PRECISION") {
		t.Fatalf("rewritten ALTER = %q, want DOUBLE PRECISION column", got)
	}

	// DDL is recognised across whitespace and with table modifiers; both
	// widenings apply.
	for _, statement := range []string{
		"CREATE\nTABLE samples (tps REAL, n INTEGER)",
		"CREATE\t TABLE samples (tps REAL, n INTEGER)",
		"CREATE TEMP TABLE samples (tps REAL, n INTEGER)",
		"CREATE TEMPORARY TABLE samples (tps REAL, n INTEGER)",
		"CREATE UNLOGGED TABLE samples (tps REAL, n INTEGER)",
		"CREATE LOCAL TEMPORARY TABLE samples (tps REAL, n INTEGER)",
		"create table samples (tps real, n integer)",
		"ALTER\n\tTABLE samples ADD COLUMN tps REAL, ADD COLUMN n INTEGER",
	} {
		got := rewriteSQL(statement, storeDialectPostgres)
		if !strings.Contains(got, "tps DOUBLE PRECISION") || !strings.Contains(got, "n BIGINT") {
			t.Errorf("%q rewrote to %q, want DOUBLE PRECISION and BIGINT", statement, got)
		}
	}

	for _, dml := range []string{
		`SELECT CAST(tps AS REAL) FROM samples WHERE note = 'REAL'`,
		`SELECT CAST(tps AS REAL), CAST(n AS INTEGER) FROM samples WHERE note = 'x' -- CREATE TABLE`,
		`SELECT CAST(tps AS REAL), CAST(n AS INTEGER) FROM alter_table_log WHERE note = 'CREATE TABLE'`,
	} {
		if got := rewriteSQL(dml, storeDialectPostgres); !strings.Contains(got, "CAST(tps AS REAL)") {
			t.Errorf("DML was rewritten: %q", got)
		}
	}

	if got := rewriteSQL(ddl, storeDialectSQLite); got != ddl {
		t.Fatalf("SQLite DDL must be unchanged, got %q", got)
	}
}

// TestPostgresSchemaDeclaresNoFloat4Columns drives the real schema through
// the Postgres rewriter: no column may come out as a 4-byte float, and each
// REAL the SQLite DDL declares comes out as DOUBLE PRECISION.
func TestPostgresSchemaDeclaresNoFloat4Columns(t *testing.T) {
	stmts := append([]string{schemaMigrationLedgerDDL}, schemaCreateTableStatements()...)
	float4 := regexp.MustCompile(`(?i)\b(?:REAL|FLOAT4)\b`)
	float8 := regexp.MustCompile(`\bDOUBLE PRECISION\b`)
	declared, widened := 0, 0
	for _, stmt := range stmts {
		declared += countSQLCodeMatches(stmt, float4)
		rewritten := rewriteSQL(stmt, storeDialectPostgres)
		widened += countSQLCodeMatches(rewritten, float8)
		if countSQLCodeMatches(rewritten, float4) != 0 {
			t.Errorf("rewritten Postgres DDL still declares a 4-byte float:\n%s", strings.TrimSpace(rewritten))
		}
	}
	// The baseline declares 12 REAL columns: the 11 metric columns of
	// test_interval_summaries and scenario_scripts.transaction_response_time_sla_ms.
	if declared != 12 || widened != 12 {
		t.Fatalf("SQLite DDL declares %d REAL types and the rewrite produces %d DOUBLE PRECISION, want 12 and 12", declared, widened)
	}
}

// countSQLCodeMatches counts pattern matches in the executable SQL of stmt,
// outside quotes and comments.
func countSQLCodeMatches(stmt string, pattern *regexp.Regexp) int {
	count := 0
	rewriteSQLCodeSegments(stmt, func(segment string) string {
		count += len(pattern.FindAllString(segment, -1))
		return segment
	})
	return count
}
