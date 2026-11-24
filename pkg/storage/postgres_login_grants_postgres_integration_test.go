//go:build postgres_integration

package storage

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// What a controller's PostgreSQL login needs, and the exact remedy
// statements a refusal prints.

func postgresBuiltSchema(t *testing.T, label string) (string, string) {
	t.Helper()
	admin, databaseURL := baselinePostgresAdmin(t)
	schema := pgEdgeSchemaNamed(t, admin, label)
	scoped := postgresURLWithSearchPath(t, databaseURL, schema)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	return schema, scoped
}

// A login given table DML but no USAGE on the insertion-order sequences may
// write but could not insert audit or activity events: the start fails
// naming the sequences. With the advised grants it opens and inserts.
func TestPostgresWritingLoginNeedsTheInsertionOrderSequences(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "seqgrant")
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	t.Cleanup(func() {
		_, _ = admin.Exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON ALL SEQUENCES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON SCHEMA " + q + " FROM " + role)
	})
	loginURL := postgresURLAs(t, scoped, role)
	store, err := NewPostgresStore(loginURL, StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "audit_events_insert_seq") || !strings.Contains(err.Error(), "USAGE on the sequences") {
		t.Fatalf("open = %v, want a failure naming the sequences", err)
	}
	postgresEdgeExec(t, admin, "GRANT USAGE ON ALL SEQUENCES IN SCHEMA "+q+" TO "+role)
	store = openPostgresBootStore(t, loginURL)
	defer closePostgresStore(t, store)
	if _, err := store.db.Exec(`INSERT INTO audit_events (id, action, actor_type, actor_subject, actor_display_name, project_id, domain_id, resource_type, resource_id, status, details_json, created_at)
		VALUES ('grants', 'a', 'u', 's', 'd', 'p', 'd', 'r', 'i', 'ok', '{}', now())`); err != nil {
		t.Fatalf("audit insert with the advised grants: %v", err)
	}
}

// SELECT granted on every column of a table, not on the table, is enough to
// read it.
func TestPostgresColumnLevelSelectGrantIsAccepted(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "colgrant")
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	var columns string
	if err := admin.QueryRow(`SELECT string_agg(quote_ident(column_name), ',') FROM information_schema.columns WHERE table_schema = $1 AND table_name = 'scripts'`, schema).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	postgresEdgeExec(t, admin, "REVOKE SELECT ON "+q+".scripts FROM "+role, "GRANT SELECT ("+columns+") ON "+q+".scripts TO "+role)
	t.Cleanup(func() {
		_, _ = admin.Exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON SCHEMA " + q + " FROM " + role)
	})
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("column-level SELECT on every column refused: %v", err)
	}
	closePostgresStore(t, store)
}

// A dropped insertion-order sequence (which drops the column's default) is
// drift.
func TestPostgresDroppedInsertSeqSequenceIsDrift(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "seqdrop")
	postgresEdgeExec(t, admin, "DROP SEQUENCE "+quotePostgresIdentifier(schema)+".audit_events_insert_seq CASCADE")
	store := openPostgresBootStore(t, scoped)
	defer closePostgresStore(t, store)
	drift, err := store.schemaTrackingDrift()
	joined := strings.Join(drift, "\n")
	if err != nil || !strings.Contains(joined, "audit_events.insert_seq has no default") || !strings.Contains(joined, "sequence audit_events_insert_seq is missing") {
		t.Fatalf("drift = %q, %v", drift, err)
	}
}

// The trigger_functions_changed remedy prints the exact statements, the
// schema quoted: run as printed, they let a mixed-case renamed schema start.
func TestPostgresTriggerFunctionRemedyStatementsWorkAsPrinted(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	schema, _ := postgresBuiltSchema(t, "remedy")
	renamed := fmt.Sprintf(`Edge Renamed"Q_%d`, time.Now().UnixNano())
	postgresEdgeExec(t, admin, "ALTER SCHEMA "+quotePostgresIdentifier(schema)+" RENAME TO "+quotePostgresIdentifier(renamed))
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(renamed) + " CASCADE") })
	scoped := strings.ReplaceAll(postgresURLWithSearchPath(t, databaseURL, quotePostgresIdentifier(renamed)), "+", "%20")
	refusal := openPostgresExpectingRefusal(t, scoped, SchemaRefusalTriggerFunctionsChanged)
	statements := regexp.MustCompile(`ALTER FUNCTION [^;]+;`).FindAllString(refusal.Remedy, -1)
	if len(statements) != len(postgresBaselineFunctionNames()) {
		t.Fatalf("remedy = %q, want one statement per function", refusal.Remedy)
	}
	for _, statement := range statements {
		postgresEdgeExec(t, admin, statement)
	}
	closePostgresStore(t, openPostgresBootStore(t, scoped))
}

// default_transaction_read_only (a hot standby) at the baseline opens, the
// pending repair skipped.
func TestPostgresReadOnlyTransactionsOpen(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "rotx")
	postgresEdgeExec(t, admin, "UPDATE "+quotePostgresIdentifier(schema)+".releases SET group_id = NULL")
	parsed, err := url.Parse(scoped)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("default_transaction_read_only", "on")
	parsed.RawQuery = query.Encode()
	store, err := NewPostgresStore(parsed.String(), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("read-only transactions at the baseline: %v", err)
	}
	closePostgresStore(t, store)
}

// A SELECT-only login opens (it may not write, so needs no sequences), and a
// write then fails visibly.
func TestPostgresSelectOnlyLoginOpensAndWritesFail(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "selonly")
	postgresEdgeExec(t, admin, "UPDATE "+quotePostgresIdentifier(schema)+".releases SET group_id = NULL")
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	t.Cleanup(func() {
		_, _ = admin.Exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON SCHEMA " + q + " FROM " + role)
	})
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("select-only login: %v", err)
	}
	defer closePostgresStore(t, store)
	if _, err := store.db.Exec(`INSERT INTO scripts (id, name, project_id) VALUES ('selonly', 'x', 'unassigned')`); err == nil {
		t.Fatal("a write by a select-only login succeeded")
	}
}

// A schema name PostgreSQL truncates in the middle of a multibyte character
// builds and restarts in the truncated schema.
func TestPostgresMultibyteTruncatedSchema(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	long := "edge_" + strings.Repeat("é", 40)
	truncated := postgresTruncateIdentifier(long)
	postgresEdgeExec(t, admin, "CREATE SCHEMA "+quotePostgresIdentifier(truncated))
	t.Cleanup(func() { _, _ = admin.Exec("DROP SCHEMA IF EXISTS " + quotePostgresIdentifier(truncated) + " CASCADE") })
	scoped := postgresURLWithSearchPath(t, databaseURL, long)
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	var ledgers int
	if err := admin.QueryRow(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND relname = 'schema_migrations'`, truncated).Scan(&ledgers); err != nil || ledgers != 1 {
		t.Fatalf("ledger in %q: %d, %v", truncated, ledgers, err)
	}
}

// A login that is not the owner, with DML on every table and USAGE on the
// sequences, opens and writes.
func TestPostgresNonOwnerDMLLoginOpens(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "dml")
	role := postgresEdgeRole(t, admin)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "+q+" TO "+role,
		"GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA "+q+" TO "+role)
	t.Cleanup(func() {
		_, _ = admin.Exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON ALL SEQUENCES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON SCHEMA " + q + " FROM " + role)
	})
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("non-owner DML login: %v", err)
	}
	defer closePostgresStore(t, store)
	if _, err := store.db.Exec(`INSERT INTO scripts (id, name, project_id) VALUES ('dml', 'x', 'unassigned')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
}
