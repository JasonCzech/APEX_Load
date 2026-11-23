//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestPostgresScriptGoalConfigWritersAndReopen(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("apexload_script_goals_%d", time.Now().UnixNano())
	quoted := quotePostgresIdentifier(schema)
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanup, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	url := postgresIntegrationURLWithSearchPath(t, databaseURL, schema)
	store, err := NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	legacy := &dsl.Script{ID: "legacy-goals", Name: "Legacy", ProjectID: DefaultProjectID}
	if err := store.SaveScript(legacy); err != nil {
		store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	requireScriptGoals(t, store.SQLiteStore, legacy.ID, nil)
	exerciseScriptGoalConfigWriters(t, store.SQLiteStore)
	exerciseScriptGoalConfigGitHub(t, store.SQLiteStore)
	now := time.Now().UTC()
	if err := store.SaveProject(&Project{ID: "project-bruno", Name: "Bruno", CreatedAt: now, UpdatedAt: now}); err != nil {
		store.Close()
		t.Fatal(err)
	}
	if err := store.SaveFolder(&Folder{ID: "native-folder", ProjectID: "project-bruno", Name: "Imports", Category: "scripts", CreatedAt: now, UpdatedAt: now}); err != nil {
		store.Close()
		t.Fatal(err)
	}
	exerciseScriptGoalConfigBruno(t, store.SQLiteStore)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = NewPostgresStore(url, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	requireScriptGoals(t, store.SQLiteStore, "goals-create-only", scriptGoalsFixture())
	requireScriptGoals(t, store.SQLiteStore, "github-goals", nil)
	requireScriptGoals(t, store.SQLiteStore, "native-script-1", scriptGoalsFixture())
}
