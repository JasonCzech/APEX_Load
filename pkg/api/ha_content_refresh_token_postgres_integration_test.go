//go:build postgres_integration

package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// The WP5.1 content-refresh exercises (ha_content_refresh_token_test.go) on
// PostgreSQL, where the scheduler content token is bumped by statement
// triggers and the replica is a second pgx pool on the same schema.

func openContentRefreshPostgres(t *testing.T) (*storage.SQLiteStore, *sql.DB, func(string) string) {
	t.Helper()
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Fatal("APEXLOAD_TEST_POSTGRES_URL is required for the PostgreSQL content refresh tests")
	}
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	// Generated letters, digits and underscores only.
	schema := fmt.Sprintf("content_refresh_%d", time.Now().UnixNano())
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
	// Closed after the replica (cleanups run last-in first-out).
	t.Cleanup(func() { _ = store.Close() })
	replica, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { replica.Close() })
	return store.SQLiteStore, replica, rebindPostgresPlaceholders
}

// rebindPostgresPlaceholders numbers ? placeholders as $1, $2, ... (the
// fixture's queries hold no ? inside literals).
func rebindPostgresPlaceholders(query string) string {
	var out strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			out.WriteString("$" + strconv.Itoa(n))
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

func TestContentRefreshSkipsReloadWhenTokenUnchangedPostgres(t *testing.T) {
	exerciseContentRefreshSkipsReloadWhenTokenUnchanged(t, openContentRefreshPostgres)
}

func TestContentRefreshWithoutTokenKeepsUnconditionalReloadPostgres(t *testing.T) {
	exerciseContentRefreshWithoutTokenKeepsUnconditionalReload(t, openContentRefreshPostgres)
}

func TestContentRefreshReloadsAfterEachCoveredTableChangesPostgres(t *testing.T) {
	exerciseContentRefreshReloadsAfterEachCoveredTableChanges(t, openContentRefreshPostgres)
}

func TestScriptContentRefreshReloadsAfterScriptTablesChangePostgres(t *testing.T) {
	exerciseScriptContentRefreshReloadsAfterScriptTablesChange(t, openContentRefreshPostgres)
}

func TestContentRefreshForcedCallChecksTokenWithinWindowPostgres(t *testing.T) {
	exerciseContentRefreshForcedCallChecksTokenWithinWindow(t, openContentRefreshPostgres)
}

func TestContentRefreshAfterDurableMismatchReloadsWithUnchangedTokenPostgres(t *testing.T) {
	exerciseContentRefreshAfterDurableMismatchReloadsWithUnchangedToken(t, openContentRefreshPostgres)
}
