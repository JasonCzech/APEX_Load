//go:build postgres_integration

package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Auditor B: the WP5.4 follower reader tests exist for SQLite only. These run
// the same three scenarios on PostgreSQL, where the revision is taken by a
// deferred trigger at commit.

func openReviewAUBPostgres(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("aub_follower_%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("invalid PostgreSQL integration URL")
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	query.Set("application_name", schema)
	parsed.RawQuery = query.Encode()
	store, err := storage.NewPostgresStore(parsed.String(), storage.StoreConnectionOptions{MaxOpenConns: 4}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store.SQLiteStore
}

func TestReviewAUBFollowerAppliesOnlyChangedRunsPostgres(t *testing.T) {
	store := openReviewAUBPostgres(t)
	const runs = 60
	seedFollowerRuns(t, store, runs)
	follower := bootSettledFollower(t, store, store)

	idle := followerRefresh(t, follower)
	if got := totalStatements(idle); got != 1 {
		t.Fatalf("idle refresh ran %d statements, want 1 (the head): %v", got, idle)
	}
	changed := []string{"follow-run-0003", "follow-run-0030", "follow-run-0059"}
	for _, id := range changed {
		renameStoredRun(t, store, id, "Renamed "+id)
	}
	incremental := followerRefresh(t, follower)
	if got, want := totalStatements(incremental), 3; got != want {
		t.Fatalf("refresh of %d changed runs ran %d statements, want %d: %v", len(changed), got, want, incremental)
	}
	if fullListings(incremental) != 0 {
		t.Fatalf("incremental refresh listed every run: %v", incremental)
	}
	for _, id := range changed {
		if name, _ := followerRunName(follower, id); name != "Renamed "+id {
			t.Fatalf("%s name = %q after refresh", id, name)
		}
	}
	if got := totalStatements(followerRefresh(t, follower)); got != 1 {
		t.Fatalf("refresh after applying ran %d statements, want 1", got)
	}
	ended := setBasedBootEpoch.Add(time.Hour)
	if err := store.SaveTest(&storage.TestRecord{ID: "follow-new", Name: "New", Status: "COMPLETE", ProjectID: storage.DefaultProjectID,
		StartTime: setBasedBootEpoch, EndTime: &ended, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	if counts := followerRefresh(t, follower); fullListings(counts) != 0 {
		t.Fatalf("new run refresh listed every run: %v", counts)
	}
	if _, ok := followerRunName(follower, "follow-new"); !ok {
		t.Fatal("follower did not load the new run")
	}
}

func TestReviewAUBFollowerFallsBackPastHorizonPostgres(t *testing.T) {
	store := openReviewAUBPostgres(t)
	seedFollowerRuns(t, store, 20)
	follower := bootSettledFollower(t, store, store)
	renameStoredRun(t, store, "follow-run-0001", "Renamed")
	if _, err := store.PruneRunChangeLog(time.Now().Add(time.Hour), runChangeLogPruneBatch); err != nil {
		t.Fatal(err)
	}
	head, err := store.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	if follower.runChangeSync.revision >= head.PrunedThrough {
		t.Fatalf("cursor %d is not behind the pruned horizon %d", follower.runChangeSync.revision, head.PrunedThrough)
	}
	counts := followerRefresh(t, follower)
	if fullListings(counts) != 1 {
		t.Fatalf("refresh past the horizon did not reload in full: %v", counts)
	}
	if name, _ := followerRunName(follower, "follow-run-0001"); name != "Renamed" {
		t.Fatalf("full reload left name %q", name)
	}
}

func TestReviewAUBDeletedRunDisappearsFromFollowerPostgres(t *testing.T) {
	store := openReviewAUBPostgres(t)
	seedFollowerRuns(t, store, 10)
	follower := bootSettledFollower(t, store, store)
	if err := store.DeleteTest("follow-run-0005"); err != nil {
		t.Fatal(err)
	}
	counts := followerRefresh(t, follower)
	if fullListings(counts) != 0 {
		t.Fatalf("delete refresh listed every run: %v", counts)
	}
	if _, ok := followerRunName(follower, "follow-run-0005"); ok {
		t.Fatal("deleted run is still on the follower")
	}
	if _, ok := followerRunName(follower, "follow-run-0006"); !ok {
		t.Fatal("follower lost an undeleted run")
	}
}
