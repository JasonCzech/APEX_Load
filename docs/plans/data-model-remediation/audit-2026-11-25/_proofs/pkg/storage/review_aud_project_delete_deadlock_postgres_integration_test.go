//go:build postgres_integration

package storage

import (
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// TestReviewAUDRunWritersDeadlockProjectDelete (audit D, finding 1).
//
// WP4.5 gave archive_refresh_jobs and archive_finalization_jobs a project_id
// foreign key. Their writers lock the run row FOR UPDATE first and only then
// insert the job row, whose project key needs FOR KEY SHARE on the project.
// DeleteProject takes the project row FOR UPDATE and then every run of the
// project FOR UPDATE (lockProjectDeletionRows). A delete that starts while
// such a writer holds the run row deadlocks with it: PostgreSQL aborts one of
// the two with 40P01.
//
// Each case holds DeleteProject's first lock, starts the writer, waits until
// it blocks, then takes DeleteProject's second lock. The test fails when
// either side is refused.
func TestReviewAUDRunWritersDeadlockProjectDelete(t *testing.T) {
	cases := []struct {
		name  string
		write func(s *SQLiteStore, project, run string) error
	}{
		{"CreateTestNoteAndArchiveRefresh", func(s *SQLiteStore, project, run string) error {
			now := time.Now().UTC()
			return s.CreateTestNoteAndArchiveRefresh(&TestNote{ID: "note-" + run, TestID: run, Body: "n", CreatedAt: now, UpdatedAt: now})
		}},
		{"BumpArchiveRefreshJob", func(s *SQLiteStore, project, run string) error {
			_, err := s.BumpArchiveRefreshJob(run)
			return err
		}},
		{"SaveArchiveFinalizationJob", func(s *SQLiteStore, project, run string) error {
			return s.SaveArchiveFinalizationJob(&ArchiveFinalizationJob{TestID: run, ProjectID: project,
				ArchiveRecord: RunArchiveRecord{TestID: run, ArchivePath: "/tmp/a", ManifestPath: "/tmp/a/manifest.json"}, PersistArtifacts: true})
		}},
	}
	for i, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			store := openAUDStore(t, fmt.Sprintf("pd%d", i))
			s := store.SQLiteStore
			project := fmt.Sprintf("aud-pd-%d", i)
			run := project + "-run"
			now := time.Now().UTC()
			if err := s.SaveProject(&Project{ID: project, Name: project, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			end := now
			if err := s.SaveTest(&TestRecord{ID: run, Name: "run", ProjectID: project, Status: "COMPLETE", StartTime: now.Add(-time.Minute), EndTime: &end, Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
			tx, err := s.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			// DeleteProject's first lock (lockProjectDeletionRows).
			if _, err := tx.Exec(`SELECT id FROM projects WHERE id = ? FOR UPDATE`, project); err != nil {
				t.Fatal(err)
			}
			written := make(chan error, 1)
			go func() { written <- c.write(s, project, run) }()
			waitForLockWaiters(t, store, 1)
			// DeleteProject's second lock: every run of the project.
			var deleteErr error
			rows, deleteErr := tx.Query(`SELECT id, COALESCE(status, '') FROM tests WHERE project_id = ? ORDER BY id FOR UPDATE`, project)
			if deleteErr == nil {
				deleteErr = collectRows(rows, func(*sql.Rows) error { return nil })
			}
			_ = tx.Rollback()
			var writeErr error
			select {
			case writeErr = <-written:
			case <-time.After(20 * time.Second):
				t.Fatal("the writer did not finish")
			}
			if deleteErr != nil || writeErr != nil {
				t.Fatalf("project delete's run lock = %v\nwriter = %v\nwant neither refused (deadlock between a run-row-first writer and DeleteProject)", deleteErr, writeErr)
			}
		})
	}
}
