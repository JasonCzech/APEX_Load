//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPostgresSchedulerLeaseOwnerAndPreparationOwnerFence(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema := fmt.Sprintf("apexload_lease_owner_%d", time.Now().UnixNano())
	quoted := quotePostgresIdentifier(schema)
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := db.ExecContext(cleanupCtx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	store, err := NewPostgresStore(postgresIntegrationURLWithSearchPath(t, databaseURL, schema), StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkSchedulerLeaseOwnerAndPreparationOwnerFence(t, store.SQLiteStore)
}

// Review round 16: the PostgreSQL upsert takes an existing row only while it
// still names the owner the caller's plain read found, so the previous owner
// it reports is exact: a row that changed hands after that read is left alone.
func TestPostgresSchedulerLeaseUpsertRequiresTheOwnerItRead(t *testing.T) {
	f := newSlowLeaseHolderFixture(t)
	const leaseName = "r16-upsert-expected-owner"
	ctx := context.Background()
	if acquired, _, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-a", time.Time{}, 30*time.Second); err != nil || !acquired {
		t.Fatalf("acquire = (%v, %v)", acquired, err)
	}
	if err := f.a.ReleaseSchedulerLeaseContext(ctx, leaseName, "owner-a"); err != nil {
		t.Fatal(err)
	}
	upsert := func(expected string) error {
		var name, owner string
		return f.a.db.QueryRowContext(ctx, postgresSchedulerLeaseUpsert,
			leaseName, "owner-b", leaseName, int64(30_000_000), int64(0), int64(0), "0",
			int64(30_000_000), maxLeaseGeneration, expected).
			Scan(&name, &owner, new(int64), new(time.Time), new(time.Time), new(time.Time), new(time.Time))
	}
	// The released row names owner-a; an upsert that read another owner
	// (the row changed hands since) does not take it.
	if err := upsert("owner-peer"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("upsert expecting another owner = %v, want no row changed", err)
	}
	if owner, _, err := f.a.SchedulerLeaseOwnerContext(ctx, leaseName); err != nil || owner != "owner-a" {
		t.Fatalf("holder = (%q, %v), want owner-a unchanged", owner, err)
	}
	if err := upsert("owner-a"); err != nil {
		t.Fatalf("upsert expecting the row's owner: %v", err)
	}
	acquired, term, err := f.a.TryAcquireSchedulerLeaseTerm(leaseName, "owner-b", time.Time{}, 30*time.Second)
	if err != nil || !acquired || !term.PreviousOwnerKnown || term.PreviousOwnerID != "owner-b" {
		t.Fatalf("renewal = (%v, %+v, %v), want renewed with previous owner owner-b", acquired, term, err)
	}
}
