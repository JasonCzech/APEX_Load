package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// The every-start steps of startAtBaseline repair rows a current write path
// still leaves behind. Each test below writes that state, restarts the
// store, and fails if the step is no longer wired into the start.

func reopenBaselineStore(t *testing.T, path string, store *SQLiteStore) *SQLiteStore {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	return reopened
}

func newBaselineStoreAt(t *testing.T, name string) (*SQLiteStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	return store, path
}

// A project created at runtime gets a legacy release without a group; the
// next start gives it its own.
func TestRestartGroupsANewProjectsLegacyRelease(t *testing.T) {
	store, path := newBaselineStoreAt(t, "release-group.db")
	now := time.Now().UTC()
	const projectID = "grouped-project"
	if err := store.CreateProjectWithLegacyHierarchy(&Project{ID: projectID, Name: projectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	var before sql.NullString
	if err := store.db.QueryRow(`SELECT group_id FROM releases WHERE id = ?`, legacyReleaseID(projectID)).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before.String != "" {
		t.Skipf("project creation now sets the release group (%q); the start step is no longer needed for it", before.String)
	}
	store = reopenBaselineStore(t, path, store)
	var after sql.NullString
	if err := store.db.QueryRow(`SELECT group_id FROM releases WHERE id = ?`, legacyReleaseID(projectID)).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after.String != legacyReleaseID(projectID) {
		t.Fatalf("release group after restart = %#v, want %s", after, legacyReleaseID(projectID))
	}
}

// A member row added without updating the generator's legacy pool pointer
// is realigned on the next start.
func TestRestartAlignsGeneratorPoolPointers(t *testing.T) {
	store, path := newBaselineStoreAt(t, "pool-pointer.db")
	now := time.Now().UTC()
	for _, pool := range []string{"pool-a", "pool-b"} {
		if _, err := store.db.Exec(`INSERT INTO fleet_pools (id, name, cloud_provider, created_at, updated_at) VALUES (?, ?, 'static', ?, ?)`, pool, pool, now, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`INSERT INTO fleet_pool_members (id, pool_id, generator_id, target, joined_at) VALUES ('m1', 'pool-a', 'gen-1', 'gen-1:9090', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO generator_metadata (generator_id, target, fleet_pool_id, created_at, updated_at) VALUES ('gen-1', 'gen-1:9090', 'pool-b', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	store = reopenBaselineStore(t, path, store)
	var pointer string
	if err := store.db.QueryRow(`SELECT fleet_pool_id FROM generator_metadata WHERE generator_id = 'gen-1'`).Scan(&pointer); err != nil {
		t.Fatal(err)
	}
	if pointer != "pool-a" {
		t.Fatalf("generator pool pointer after restart = %q, want pool-a", pointer)
	}
}

// A cluster connection created at runtime is projected into an execution
// target on the next start.
func TestRestartProjectsClusterConnectionsIntoExecutionTargets(t *testing.T) {
	store, path := newBaselineStoreAt(t, "execution-target.db")
	if err := store.CreateClusterConnection(aksConnection("cluster-restart", "restart-cluster")); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM execution_targets WHERE cluster_connection_id = 'cluster-restart'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Skip("creating a cluster connection now projects its execution target; the start step is no longer needed for it")
	}
	store = reopenBaselineStore(t, path, store)
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM execution_targets WHERE cluster_connection_id = 'cluster-restart'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("execution targets for the cluster after restart = %d, want 1", count)
	}
}

// A content revision that is not a valid nonce stops the start (it is never
// replaced).
func TestRestartRefusesAnInvalidContentRevision(t *testing.T) {
	for _, table := range []string{"scripts", "scenarios"} {
		t.Run(table, func(t *testing.T) {
			store, path := newBaselineStoreAt(t, table+"-revision.db")
			now := time.Now().UTC()
			if table == "scripts" {
				if err := store.SaveScript(&dsl.Script{ID: "revision-row", Name: "Revision", ProjectID: DefaultProjectID}); err != nil {
					t.Fatal(err)
				}
			} else if err := store.SaveScenario(&Scenario{ID: "revision-row", Name: "Revision", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
				t.Fatal(err)
			}
			// content_revision is not an authored column, so no trigger
			// mints a new nonce over this one.
			if _, err := store.db.Exec(`UPDATE ` + table + ` SET content_revision = 'not-a-nonce' WHERE id = 'revision-row'`); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewSQLiteStore(path)
			if reopened != nil {
				_ = reopened.Close()
			}
			if err == nil {
				t.Fatalf("a start accepted an invalid %s content revision", table)
			}
		})
	}
}

// captureWarnings records slog warnings while it is installed.
func captureWarnings(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(warningWriter(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return buffer.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return buffer.String()
	}
}

type warningWriter func([]byte) (int, error)

func (write warningWriter) Write(p []byte) (int, error) { return write(p) }

// A start at the baseline reports, and does not repair, a missing tracking
// trigger and a row without a content revision.
func TestRestartAtBaselineReportsTrackingDrift(t *testing.T) {
	store, path := newBaselineStoreAt(t, "drift.db")
	if err := store.SaveScript(&dsl.Script{ID: "drifted", Name: "Drifted", ProjectID: DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	trigger := sqliteScriptRevisionTriggers()[0].name
	if _, err := store.db.Exec(`DROP TRIGGER ` + trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE scripts SET content_revision = NULL WHERE id = 'drifted'`); err != nil {
		t.Fatal(err)
	}
	warnings := captureWarnings(t)
	store = reopenBaselineStore(t, path, store)
	logged := warnings()
	for _, want := range []string{"missing trigger scripts " + trigger, "1 scripts rows have no content revision"} {
		if !strings.Contains(logged, want) {
			t.Errorf("restart did not report %q; logged:\n%s", want, logged)
		}
	}
	var present int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = ?`, trigger).Scan(&present); err != nil {
		t.Fatal(err)
	}
	if present != 0 {
		t.Fatal("a restart at the baseline re-created a dropped trigger")
	}
	if drift, err := store.schemaTrackingDrift(); err != nil || len(drift) != 2 {
		t.Fatalf("drift = %q, %v", drift, err)
	}
}

func TestFreshBaselineHasNoTrackingDrift(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	if drift, err := store.schemaTrackingDrift(); err != nil || len(drift) != 0 {
		t.Fatalf("fresh baseline drift = %q, %v", drift, err)
	}
}

// A read-only database at the baseline opens: every start step writes only
// when it has something to change.
func TestReadOnlySQLiteDatabaseAtBaselineOpens(t *testing.T) {
	path := baselineDatabaseWith(t)
	if err := makeReadOnly(t, path); err != nil {
		t.Skip(err)
	}
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open a read-only database at the baseline: %v", err)
	}
	_ = store.Close()
}

func TestReadOnlyPreBaselineDatabaseIsRefused(t *testing.T) {
	path := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
	if err := makeReadOnly(t, path); err != nil {
		t.Skip(err)
	}
	store, err := NewSQLiteStore(path)
	if store != nil {
		_ = store.Close()
	}
	if !errors.Is(err, ErrSchemaStartRefused) {
		t.Fatalf("read-only pre-baseline database: %v, want a refusal", err)
	}
}
