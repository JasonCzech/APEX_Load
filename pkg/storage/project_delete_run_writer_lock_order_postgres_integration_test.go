//go:build postgres_integration

package storage

import (
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// Writers that lock a run (or another project row) and then write a
// project-keyed row key-share the owning project first, so they wait for
// DeleteProject instead of crossing it. DeleteProject takes the project row
// FOR UPDATE, then every run of the project FOR UPDATE, then deletes the
// graph (reservations, releases among it). A writer that held the run while
// waiting on the project would be aborted (40P01) with the delete.
//
// Each case holds DeleteProject's first lock, starts the writer, waits until
// it blocks, then takes DeleteProject's later locks. Neither side may be
// refused.
func TestPostgresRunWritersDoNotDeadlockProjectDelete(t *testing.T) {
	type fixture struct {
		project, run, release, reservation string
	}
	runLock := `SELECT id FROM tests WHERE project_id = ? ORDER BY id FOR UPDATE`
	cases := []struct {
		name  string
		later []string
		write func(s *SQLiteStore, f fixture) error
	}{
		{"CreateTestNoteAndArchiveRefresh", []string{runLock}, func(s *SQLiteStore, f fixture) error {
			now := time.Now().UTC()
			return s.CreateTestNoteAndArchiveRefresh(&TestNote{ID: "note-" + f.run, TestID: f.run, Body: "n", CreatedAt: now, UpdatedAt: now})
		}},
		{"BumpArchiveRefreshJob", []string{runLock}, func(s *SQLiteStore, f fixture) error {
			_, err := s.BumpArchiveRefreshJob(f.run)
			return err
		}},
		{"SaveArchiveFinalizationJob", []string{runLock}, func(s *SQLiteStore, f fixture) error {
			return s.SaveArchiveFinalizationJob(&ArchiveFinalizationJob{TestID: f.run, ProjectID: f.project,
				ArchiveRecord: RunArchiveRecord{TestID: f.run, ArchivePath: "/tmp/a", ManifestPath: "/tmp/a/manifest.json"}, PersistArtifacts: true})
		}},
		{"SaveGrafanaDashboardSnapshot", []string{runLock}, func(s *SQLiteStore, f fixture) error {
			return s.SaveGrafanaDashboardSnapshot(&GrafanaDashboardSnapshot{TestID: f.run, ProjectID: f.project, Payload: []byte(`{"dashboard":{}}`)})
		}},
		{"UpdateTestStatus", []string{runLock}, func(s *SQLiteStore, f fixture) error {
			end := time.Now().UTC()
			return s.UpdateTestStatus(f.run, "FAILED", &end, "boom")
		}},
		{"SaveRunArchive", []string{runLock}, func(s *SQLiteStore, f fixture) error {
			now := time.Now().UTC()
			return s.SaveRunArchive(&RunArchiveRecord{TestID: f.run, ArchivePath: "/tmp/a", ManifestPath: "/tmp/a/manifest.json", CreatedAt: now, CompletedAt: now})
		}},
		{"SaveReleaseSLAWaiver", []string{runLock, `SELECT id FROM releases WHERE project_id = ? FOR UPDATE`}, func(s *SQLiteStore, f fixture) error {
			return s.SaveReleaseSLAWaiver(&ReleaseSLAWaiver{ID: "waiver-" + f.release, ReleaseID: f.release, ProjectID: f.project, Reason: "r"})
		}},
		{"BindCapacityReservationToTest", []string{runLock, `SELECT id FROM capacity_reservations WHERE project_id = ? FOR UPDATE`}, func(s *SQLiteStore, f fixture) error {
			_, err := s.BindCapacityReservationToTest(f.reservation, f.run, time.Now().UTC())
			return err
		}},
		{"CreateTestAndBindCapacityReservation", []string{runLock, `SELECT id FROM capacity_reservations WHERE project_id = ? FOR UPDATE`}, func(s *SQLiteStore, f fixture) error {
			slot := f.reservation
			record := &TestRecord{ID: f.run + "-new", Name: "new", ProjectID: f.project, Status: "SCHEDULED", StartTime: time.Now().UTC().Add(time.Hour), TimeslotID: &slot, Groups: []any{}}
			_, err := s.CreateTestAndBindCapacityReservation(record, f.reservation, time.Now().UTC())
			return err
		}},
	}
	for i, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			store := openRaceStore(t, fmt.Sprintf("race_pdw%d", i))
			s := store.SQLiteStore
			f := fixture{project: fmt.Sprintf("pdw-%d", i)}
			f.run, f.release, f.reservation = f.project+"-run", f.project+"-rel", f.project+"-slot"
			now := time.Now().UTC()
			if err := s.SaveProject(&Project{ID: f.project, Name: f.project, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			started := now.Add(-time.Minute)
			if err := s.SaveTest(&TestRecord{ID: f.run, Name: "run", ProjectID: f.project, Status: "RUNNING", StartTime: started, StartedAt: &started, Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveApplication(&Application{ID: f.project + "-app", ProjectID: f.project, Name: "app", CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveRelease(&Release{ID: f.release, ApplicationID: f.project + "-app", ProjectID: f.project, Name: "rel", CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveCapacityReservation(&CapacityReservation{ID: f.reservation, ProjectID: f.project, StartAt: now.Add(-time.Hour), EndAt: now.Add(2 * time.Hour), ApprovalState: "approved"}); err != nil {
				t.Fatal(err)
			}
			tx, err := s.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			// DeleteProject's first lock (lockProjectDeletionRows).
			if _, err := tx.Exec(`SELECT id FROM projects WHERE id = ? FOR UPDATE`, f.project); err != nil {
				t.Fatal(err)
			}
			written := make(chan error, 1)
			go func() { written <- c.write(s, f) }()
			waitForLockWaiters(t, store, 1)
			var deleteErr error
			for _, query := range c.later {
				rows, err := tx.Query(query, f.project)
				if err == nil {
					err = collectRows(rows, func(*sql.Rows) error { return nil })
				}
				if err != nil {
					deleteErr = err
					break
				}
			}
			_ = tx.Rollback()
			var writeErr error
			select {
			case writeErr = <-written:
			case <-time.After(20 * time.Second):
				t.Fatal("the writer did not finish")
			}
			if deleteErr != nil || writeErr != nil {
				t.Fatalf("project delete's later locks = %v\nwriter = %v\nwant neither refused", deleteErr, writeErr)
			}
		})
	}
}

// A reservation that an execution plan references after reservation
// retention's statement snapshot refuses that statement (23503). Retention
// then deletes the batch one reservation at a time and keeps only the newly
// referenced one, instead of rolling back the whole batch.
func TestPostgresReservationRetentionSkipsReservationReferencedMidBatch(t *testing.T) {
	store := openRaceStore(t, "race_resret")
	s := store.SQLiteStore
	now := time.Now().UTC()
	const project = "resret"
	if err := s.SaveProject(&Project{ID: project, Name: project, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"resret-a", "resret-b", "resret-c"} {
		if err := s.SaveCapacityReservation(&CapacityReservation{ID: id, ProjectID: project, StartAt: now.Add(-3 * time.Hour), EndAt: now.Add(-2 * time.Hour), ApprovalState: "approved"}); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO execution_plans (id, project_id, name, run_mode, timeslot_id, created_at, updated_at) VALUES (?, ?, ?, 'parallel', ?, ?, ?)`,
		"resret-plan", project, "plan", "resret-b", now, now); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		n   int64
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		n, err := s.DeleteCapacityReservationsEndedBefore(now)
		done <- outcome{n, err}
	}()
	waitForLockWaiters(t, store, 1)
	// A competing pass must wait on the first pass, before either can
	// acquire the same reservations in the opposite order.
	second := make(chan outcome, 1)
	go func() {
		n, err := s.DeleteCapacityReservationsEndedBefore(now)
		second <- outcome{n, err}
	}()
	waitForLockWaiters(t, store, 2)
	var waiting int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'advisory' AND ` + postgresOwnSessionCondition("application_name", "current_setting('application_name')")).Scan(&waiting); err != nil || waiting != 1 {
		t.Fatalf("waiting retention passes = %d, %v, want one advisory lock waiter", waiting, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var got outcome
	select {
	case got = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("retention did not finish")
	}
	if got.err != nil || got.n != 2 {
		t.Fatalf("retention = %d, %v; want 2 deleted, the referenced one kept", got.n, got.err)
	}
	select {
	case next := <-second:
		if next.err != nil || next.n != 0 {
			t.Fatalf("second retention = %d, %v, want no deletions", next.n, next.err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("second retention did not finish")
	}
	if kept, err := s.GetCapacityReservation("resret-b"); err != nil || kept == nil {
		t.Fatalf("referenced reservation: %v, %v", kept, err)
	}
}

// Deleting a run that does not exist takes no project or run lock (there is
// no row), so it must not walk the run's graph: its cleanup inserts and its
// final DELETE would wait on a concurrent create of the same id, and with a
// second delete or the creator waiting back, deadlock (seen in the stress
// test as deleteRun victims "while deleting tuple in relation tests" and
// "while inserting index tuple in analysis_cleanup_jobs"). It returns at once.
// The open transaction holds what a concurrent delete or create of the same
// id holds: the run's analysis cleanup key, uncommitted.
func TestPostgresDeleteOfMissingRunDoesNotWaitOnItsRecreation(t *testing.T) {
	store := openRaceStore(t, "race_delmissing")
	s := store.SQLiteStore
	now := time.Now().UTC()
	creator, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = creator.Rollback() }()
	if _, err := creator.Exec(`INSERT INTO tests (id, name, status, project_id, start_time) VALUES (?, ?, 'QUEUED', ?, ?)`, "delmissing-run", "run", DefaultProjectID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := creator.Exec(`INSERT INTO analysis_cleanup_jobs (kind, project_id, resource_id, not_before) VALUES ('monitor', ?, ?, ?)`, DefaultProjectID, "delmissing-run", now); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.DeleteTest("delmissing-run") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("DeleteTest of a missing run = %v", err)
		}
	case <-time.After(5 * time.Second):
		_ = creator.Rollback()
		<-done
		t.Fatal("DeleteTest of a missing run waited on a concurrent create of the same id")
	}
	if err := creator.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM tests WHERE id = ?`, "delmissing-run"); n != 1 {
		t.Fatalf("the run created meanwhile: %d rows", n)
	}
}
