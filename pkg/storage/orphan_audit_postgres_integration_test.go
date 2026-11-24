//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The orphan audit's behaviour tests, on a freshly migrated PostgreSQL schema
// of their own. Run with:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' go test -tags postgres_integration \
//		./pkg/storage -run 'Orphan|DuplicateFact'

func TestOrphanAuditFindsSeededOrphansPostgres(t *testing.T) {
	testOrphanAuditFindsSeededOrphans(t, openSchemaLintPostgresStore(t, "orphan_audit").SQLiteStore)
}

func TestOrphanRepairDryRunChangesNothingPostgres(t *testing.T) {
	testOrphanRepairDryRunChangesNothing(t, openSchemaLintPostgresStore(t, "orphan_dry_run").SQLiteStore)
}

func TestOrphanRepairAppliesThePolicyPostgres(t *testing.T) {
	testOrphanRepairAppliesThePolicy(t, openSchemaLintPostgresStore(t, "orphan_repair").SQLiteStore)
}

func TestDuplicateFactReleaseProjectMatchesApplicationPostgres(t *testing.T) {
	testDuplicateFactReleaseProjectMatchesApplication(t, openSchemaLintPostgresStore(t, "fact_release").SQLiteStore)
}

func TestDuplicateFactTimeslotBindingAgreesBothWaysPostgres(t *testing.T) {
	testDuplicateFactTimeslotBindingAgreesBothWays(t, openSchemaLintPostgresStore(t, "fact_timeslot").SQLiteStore)
}

func TestDuplicateFactDataPoolRowCountPostgres(t *testing.T) {
	testDuplicateFactDataPoolRowCount(t, openSchemaLintPostgresStore(t, "fact_pool_rows").SQLiteStore)
}

// TestOrphanAuditReferencesMatchAcrossDialects: PostgreSQL derives the same
// references, blank handling and keys as SQLite.
func TestOrphanAuditReferencesMatchAcrossDialects(t *testing.T) {
	postgres := openSchemaLintPostgresStore(t, "orphan_refs").SQLiteStore
	pgReferences, pgSkipped, _ := orphanAuditCatalogReferences(t, postgres)
	sqliteReferences, sqliteSkipped, _ := orphanAuditCatalogReferences(t, newOrphanAuditSQLiteStore(t))
	describe := func(references []orphanReference) map[string]string {
		out := map[string]string{}
		for _, r := range references {
			out[r.name()] = r.parent + "." + r.parentKey + " " + r.source + " " + r.blanks + " " + string(r.policy.action)
		}
		return out
	}
	pg, lite := describe(pgReferences), describe(sqliteReferences)
	for name, want := range lite {
		if got, ok := pg[name]; !ok {
			t.Errorf("%s is checked on SQLite only", name)
		} else if got != want {
			t.Errorf("%s: PostgreSQL %q, SQLite %q", name, got, want)
		}
	}
	for name := range pg {
		if _, ok := lite[name]; !ok {
			t.Errorf("%s is checked on PostgreSQL only", name)
		}
	}
	if len(pgSkipped) != len(sqliteSkipped) {
		t.Errorf("skipped: PostgreSQL %d, SQLite %d", len(pgSkipped), len(sqliteSkipped))
	}
}

func TestOrphanAuditSkipsRuntimeSecretJournalsPostgres(t *testing.T) {
	testOrphanAuditSkipsRuntimeSecretJournals(t, openSchemaLintPostgresStore(t, "orphan_attempts").SQLiteStore)
}

func TestOrphanAuditCollectionLeasesPostgres(t *testing.T) {
	testOrphanAuditCollectionLeases(t, openSchemaLintPostgresStore(t, "orphan_leases").SQLiteStore)
}

func TestOrphanRepairClearAdvancesRevisionPostgres(t *testing.T) {
	testOrphanRepairClearAdvancesRevision(t, openSchemaLintPostgresStore(t, "orphan_revision").SQLiteStore)
}

func TestOrphanAuditDenormalisedCopiesPostgres(t *testing.T) {
	testOrphanAuditDenormalisedCopies(t, openSchemaLintPostgresStore(t, "orphan_copies").SQLiteStore)
}

// TestOrphanRepairStatementTimeoutPostgres: a repair blocked past its budget
// is stopped by PostgreSQL's statement_timeout (57014) and reported as the
// repair timeout, not as a driver error.
func TestOrphanRepairStatementTimeoutPostgres(t *testing.T) {
	store := openSchemaLintPostgresStore(t, "orphan_timeout").SQLiteStore
	members := withOrphanTestDeletePolicy(t)
	now := time.Now().UTC()
	orphanExec(t, store, `INSERT INTO fleet_pools (id, name, cloud_provider, domain_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"pool-locked", "locked", "local", "", now, now)
	orphanExec(t, store, `INSERT INTO fleet_pool_members (id, pool_id, generator_id, target, joined_at) VALUES (?, ?, ?, ?, ?)`,
		"member-locked", "pool-locked", "missing-generator", "member-locked:8080", now)
	holder, err := store.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.Exec(`SELECT id FROM fleet_pool_members WHERE id = ? FOR UPDATE`, "member-locked"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, err = store.RepairOrphans(ctx, OrphanRepairRequest{Reference: members})
	if !errors.Is(err, ErrOrphanRepairTimeout) {
		t.Fatalf("blocked repair: %v, want ErrOrphanRepairTimeout", err)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57014" {
		t.Errorf("timeout = %v, want PostgreSQL's statement timeout (57014) to stop it first", err)
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM fleet_pool_members`); got != 1 {
		t.Errorf("a timed-out repair left %d members, want 1", got)
	}
}
