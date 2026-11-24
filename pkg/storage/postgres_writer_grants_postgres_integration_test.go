//go:build postgres_integration

package storage

import (
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// What a writing login needs on the insertion-order sequences, and the
// runbook's grant example.

const grantsAuditInsert = `INSERT INTO audit_events (id, action, actor_type, actor_subject, actor_display_name, project_id, domain_id, resource_type, resource_id, status, details_json, created_at)
	VALUES ('grants-update', 'a', 'u', 's', 'd', 'p', 'd', 'r', 'i', 'ok', '{}', now())`

func revokeEdgeGrants(t *testing.T, admin *sql.DB, schema, role string) {
	t.Helper()
	q := quotePostgresIdentifier(schema)
	t.Cleanup(func() {
		_, _ = admin.Exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON ALL SEQUENCES IN SCHEMA " + q + " FROM " + role)
		_, _ = admin.Exec("REVOKE ALL ON SCHEMA " + q + " FROM " + role)
	})
}

func openAsLogin(t *testing.T, scoped, role string) error {
	t.Helper()
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if store != nil {
		_ = store.Close()
	}
	return err
}

// nextval takes USAGE or UPDATE: a login with UPDATE (no USAGE) on the
// sequences inserts, and the start accepts it.
func TestPostgresUpdateOnTheSequencesIsEnoughForNextval(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "sequpdate")
	role := postgresEdgeRole(t, admin)
	revokeEdgeGrants(t, admin, schema, role)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "+q+" TO "+role,
		"GRANT SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA "+q+" TO "+role)
	raw, err := sql.Open("pgx", postgresURLAs(t, scoped, role))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(grantsAuditInsert); err != nil {
		t.Fatalf("audit insert with UPDATE on the sequence: %v", err)
	}
	if err := openAsLogin(t, scoped, role); err != nil {
		t.Fatalf("the start refused a login whose inserts work: %v", err)
	}
}

// Each sequence is checked against INSERT on its own table: a login that
// may insert activity events but not audit events still needs the activity
// sequence, and the message names that one sequence.
func TestPostgresWriterWithoutAuditInsertStillNeedsTheActivitySequence(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "noaudit")
	role := postgresEdgeRole(t, admin)
	revokeEdgeGrants(t, admin, schema, role)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "+q+" TO "+role,
		"REVOKE INSERT ON "+q+".audit_events FROM "+role)
	err := openAsLogin(t, scoped, role)
	if err == nil || !strings.Contains(err.Error(), "has no USAGE on the sequence object_activity_events_insert_seq, so every object_activity_events insert") {
		t.Fatalf("open = %v, want a failure naming the activity sequence alone", err)
	}
}

// INSERT through a role membership, through PUBLIC, or on one column counts
// as writing; with one table writable only its sequence is named, in the
// singular.
func TestPostgresInsertViaMembershipPublicOrColumnCountsAsWriting(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "member")
	q := quotePostgresIdentifier(schema)
	group := fmt.Sprintf("edge_group_%d", time.Now().UnixNano())
	postgresEdgeExec(t, admin, "CREATE ROLE "+group+" NOLOGIN")
	t.Cleanup(func() {
		_, _ = admin.Exec("REVOKE ALL ON ALL TABLES IN SCHEMA " + q + " FROM " + group)
		_, _ = admin.Exec("DROP OWNED BY " + group)
		_, _ = admin.Exec("DROP ROLE " + group)
	})
	role := postgresEdgeRole(t, admin)
	revokeEdgeGrants(t, admin, schema, role)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "+q+" TO "+group,
		"GRANT "+group+" TO "+role)
	if err := openAsLogin(t, scoped, role); err == nil || !strings.Contains(err.Error(), "USAGE on the sequences") {
		t.Fatalf("membership: open = %v", err)
	}
	postgresEdgeExec(t, admin, "REVOKE "+group+" FROM "+role,
		"GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role,
		"GRANT INSERT ON "+q+".audit_events TO PUBLIC")
	t.Cleanup(func() { _, _ = admin.Exec("REVOKE INSERT ON " + q + ".audit_events FROM PUBLIC") })
	if err := openAsLogin(t, scoped, role); err == nil || !strings.Contains(err.Error(), "has no USAGE on the sequence audit_events_insert_seq, so") {
		t.Fatalf("public: open = %v", err)
	}
	postgresEdgeExec(t, admin, "REVOKE INSERT ON "+q+".audit_events FROM PUBLIC",
		"GRANT INSERT (id) ON "+q+".object_activity_events TO "+role)
	if err := openAsLogin(t, scoped, role); err == nil || !strings.Contains(err.Error(), "has no USAGE on the sequence object_activity_events_insert_seq, so") {
		t.Fatalf("column INSERT: open = %v", err)
	}
}

// SELECT on all but one column of a table is refused, naming the table.
func TestPostgresColumnSelectMissingOneColumnIsRefused(t *testing.T) {
	admin, _ := baselinePostgresAdmin(t)
	schema, scoped := postgresBuiltSchema(t, "colmiss")
	role := postgresEdgeRole(t, admin)
	revokeEdgeGrants(t, admin, schema, role)
	q := quotePostgresIdentifier(schema)
	postgresEdgeExec(t, admin, "GRANT USAGE ON SCHEMA "+q+" TO "+role, "GRANT SELECT ON ALL TABLES IN SCHEMA "+q+" TO "+role)
	var columns string
	if err := admin.QueryRow(`SELECT string_agg(quote_ident(column_name), ',') FROM information_schema.columns WHERE table_schema = $1 AND table_name = 'scripts' AND column_name <> 'content_revision'`, schema).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	postgresEdgeExec(t, admin, "REVOKE SELECT ON "+q+".scripts FROM "+role, "GRANT SELECT ("+columns+") ON "+q+".scripts TO "+role)
	if err := openAsLogin(t, scoped, role); err == nil || !strings.Contains(err.Error(), "scripts") || !strings.Contains(err.Error(), "may not read") {
		t.Fatalf("open = %v", err)
	}
}

// The runbook's GRANT example, run as printed (role name substituted) on a
// baseline in schema apexload of a new database, lets the login start and
// write.
func TestPostgresRunbookGrantExampleWorksAsPrinted(t *testing.T) {
	admin, databaseURL := baselinePostgresAdmin(t)
	stamp := time.Now().UnixNano()
	dbName := fmt.Sprintf("edge_rb_%d", stamp)
	role := fmt.Sprintf("edge_app_%d", stamp)
	postgresEdgeExec(t, admin, "CREATE DATABASE "+dbName)
	t.Cleanup(func() {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + dbName + " WITH (FORCE)")
		_, _ = admin.Exec("DROP ROLE IF EXISTS " + role)
	})
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + dbName
	dbURL := parsed.String()
	owner, err := sql.Open("pgx", dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	postgresEdgeExec(t, owner, "CREATE SCHEMA apexload")
	scoped := postgresURLWithSearchPath(t, dbURL, "apexload")
	closePostgresStore(t, openPostgresBootStore(t, scoped))
	postgresEdgeExec(t, admin, "CREATE ROLE "+role+" LOGIN PASSWORD 'edge-test-only'")
	t.Cleanup(func() { _, _ = owner.Exec("DROP OWNED BY " + role) })
	runbook := "GRANT USAGE ON SCHEMA apexload TO app; GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA apexload TO app; GRANT USAGE ON SEQUENCE apexload.audit_events_insert_seq, apexload.object_activity_events_insert_seq TO app;"
	for _, statement := range strings.Split(runbook, ";") {
		if strings.TrimSpace(statement) != "" {
			postgresEdgeExec(t, owner, strings.ReplaceAll(statement, " TO app", " TO "+role))
		}
	}
	store, err := NewPostgresStore(postgresURLAs(t, scoped, role), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("start as the runbook-granted login: %v", err)
	}
	defer closePostgresStore(t, store)
	if err := store.SaveAuditEvent(&AuditEvent{ID: "runbook", Action: "a", ActorType: "user", ActorSubject: "s", Status: "ok", CreatedAt: time.Now()}); err != nil {
		t.Fatalf("audit insert: %v", err)
	}
	if _, err := store.db.Exec(`INSERT INTO scripts (id, name, project_id) VALUES ('runbook', 'x', 'unassigned')`); err != nil {
		t.Fatalf("script insert: %v", err)
	}
}
