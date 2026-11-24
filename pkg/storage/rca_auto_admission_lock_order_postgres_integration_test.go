//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// EnsureRCAAutoAdmission locks the run row and then, through the new
// rca_auto_admissions.project_id foreign key, key-shares the project row.
// Project deletion locks the project row first and then the project's runs:
// the opposite order, so the two deadlock on PostgreSQL.
func TestPostgresRCAAdmissionDoesNotDeadlockProjectDelete(t *testing.T) {
	store, url := newPostgresTestStore(t, "rca_admission_project_delete")
	s := store.SQLiteStore
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.SaveProject(&Project{ID: "rca-lock-project", Name: "P", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTest(&TestRecord{ID: "rca-lock-run", ProjectID: "rca-lock-project", Name: "rca-lock-run", Status: "COMPLETE", StartTime: now.Add(-time.Minute), EndTime: &now, InitialProvenance: map[string]any{"run_incarnation": "inc"}}); err != nil {
		t.Fatal(err)
	}
	db2, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	deleter, err := db2.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer deleter.Rollback()
	// lockProjectDeletionRows, step 1: the project row.
	if _, err := deleter.ExecContext(ctx, `SELECT id FROM projects WHERE id = $1 FOR UPDATE`, "rca-lock-project"); err != nil {
		t.Fatal(err)
	}
	ensured := make(chan error, 1)
	go func() {
		_, err := s.EnsureRCAAutoAdmission(ctx, "rca-lock-run")
		ensured <- err
	}()
	time.Sleep(700 * time.Millisecond)
	// lockProjectDeletionRows, step 2: the project's runs.
	_, deleteErr := deleter.ExecContext(ctx, `SELECT id, COALESCE(status, '') FROM tests WHERE project_id = $1 ORDER BY id FOR UPDATE`, "rca-lock-project")
	_ = deleter.Rollback()
	ensureErr := <-ensured
	if deleteErr != nil || ensureErr != nil {
		t.Fatalf("project delete and RCA admission deadlocked: delete=%v ensure=%v", deleteErr, ensureErr)
	}
}
