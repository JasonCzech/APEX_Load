//go:build postgres_integration

package storage

import (
	"database/sql"
	"net/url"
	"os"
	"testing"
	"time"
)

// TestReviewAUAPostgresDumpRestoreStarts (audit proof, Auditor A): the
// runbook's only way back across a schema version is a restored backup
// ("daily logical dumps", "test restore into an isolated database"). The
// suite never starts a controller on a pg_dump/psql restore of a baseline
// schema. Two phases, driven from outside (AUA_RESTORE_PHASE):
//
//	build:  create schema aua_dump_src in the test database, build the
//	        baseline there, write one run, leave it for pg_dump.
//	verify: open the restored copy (database aua_restore, same schema name):
//	        the start must be "at the baseline", report no drift, and a run
//	        write must still bump the run change revision (triggers and
//	        functions restored and wired).
func TestReviewAUAPostgresDumpRestoreStarts(t *testing.T) {
	base := os.Getenv("APEXLOAD_TEST_POSTGRES_URL")
	phase := os.Getenv("AUA_RESTORE_PHASE")
	if base == "" || phase == "" {
		t.Skip("set APEXLOAD_TEST_POSTGRES_URL and AUA_RESTORE_PHASE=build|verify")
	}
	const schema = "aua_dump_src"
	switch phase {
	case "build":
		admin, err := sql.Open("pgx", base)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		if _, err := admin.Exec(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE`); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
			t.Fatal(err)
		}
		store, err := NewPostgresStore(postgresIntegrationURLWithSearchPath(t, base, schema), StoreConnectionOptions{}, false)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		defer store.Close()
		now := time.Now().UTC().Truncate(time.Second)
		if err := store.SaveTest(&TestRecord{ID: "aua-run-1", Name: "aua-run-1", Status: "QUEUED", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
	case "verify":
		parsed, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		parsed.Path = "/aua_restore"
		restored := postgresIntegrationURLWithSearchPath(t, parsed.String(), schema)
		store, err := NewPostgresStore(restored, StoreConnectionOptions{}, false)
		if err != nil {
			t.Fatalf("start on the restored database: %v", err)
		}
		defer store.Close()
		status, err := store.SchemaStatus()
		if err != nil {
			t.Fatal(err)
		}
		for _, drift := range status.Drift {
			t.Errorf("drift after restore: %s", drift)
		}
		if len(status.PendingIndexes) != 0 {
			t.Errorf("pending indexes after restore: %+v", status.PendingIndexes)
		}
		before, err := store.GetRunChangeHead()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := store.GetTest("aua-run-1"); err != nil || got == nil {
			t.Fatalf("restored run: %v %v", got, err)
		}
		now := time.Now().UTC().Truncate(time.Second)
		if err := store.SaveTest(&TestRecord{ID: "aua-run-2", Name: "aua-run-2", Status: "QUEUED", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
			t.Fatalf("write after restore: %v", err)
		}
		after, err := store.GetRunChangeHead()
		if err != nil {
			t.Fatal(err)
		}
		if after.Revision <= before.Revision {
			t.Errorf("run change revision did not advance after restore: %d -> %d", before.Revision, after.Revision)
		}
		if err := store.SaveAuditEvent(&AuditEvent{ID: "aua-audit-1", Action: "review", CreatedAt: now}); err != nil {
			t.Errorf("audit insert after restore (insert_seq sequence): %v", err)
		}
	default:
		t.Fatalf("unknown phase %q", phase)
	}
}
