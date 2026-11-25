//go:build postgres_integration

package storage

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestPostgresRunChangeLogRecordsStateChangesNotCheckpoints(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_change_states")
	exerciseRunChangeLogRecordsStateChangesNotCheckpoints(t, store.SQLiteStore)
}

func TestPostgresPruneRunChangeLogAdvancesPrunedThrough(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_change_prune")
	exercisePruneRunChangeLogAdvancesPrunedThrough(t, store.SQLiteStore)
}

// TestPostgresRunChangeLogTakesOneRevisionPerTransaction: one transaction
// changing three runs (one twice) takes one revision with one row per run.
func TestPostgresRunChangeLogTakesOneRevisionPerTransaction(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_change_per_tx")
	s := store.SQLiteStore
	now := time.Now().UTC()
	for _, id := range []string{"tx-a", "tx-b", "tx-c"} {
		if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: "QUEUED", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
	}
	before, err := s.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`UPDATE tests SET name = 'renamed' WHERE id IN ('tx-a', 'tx-b')`,
		`UPDATE tests SET error = 'x' WHERE id = 'tx-a'`,
		`DELETE FROM tests WHERE id = 'tx-c'`,
	} {
		if _, err := tx.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	changes, head := runChangesSince(t, s, before.Revision)
	if head.Revision != before.Revision+1 {
		t.Fatalf("one transaction moved the revision from %d to %d", before.Revision, head.Revision)
	}
	if got := describeRunChanges(changes); !slices.Equal(got, []string{"tx-a:upsert", "tx-b:upsert", "tx-c:delete"}) {
		t.Fatalf("logged %v", got)
	}
}

// TestConcurrentWritersProduceOrderedRevisions: concurrent writers each
// change three runs per transaction while a reader follows the log with a
// cursor. Every revision is one transaction's rows, the reader never sees a
// gap past its cursor (revision order is commit order), and it misses
// nothing.
func TestConcurrentWritersProduceOrderedRevisions(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_change_order")
	s := store.SQLiteStore
	const writers, transactions = 6, 40
	now := time.Now().UTC()
	runOf := func(writer, slot int) string { return fmt.Sprintf("order-w%d-r%d", writer, slot) }
	for writer := 0; writer < writers; writer++ {
		for slot := 0; slot < 3; slot++ {
			id := runOf(writer, slot)
			if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	start, err := s.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	var done atomic.Bool
	var readerErr error
	seen := map[int64][]string{}
	var readerWG sync.WaitGroup
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		cursor := start.Revision
		read := func() bool {
			changes, err := s.ListRunChangesAfter(cursor, 100000)
			if err != nil {
				readerErr = err
				return false
			}
			next := cursor + 1
			for _, change := range changes {
				if change.Revision != next && change.Revision != next-1 {
					readerErr = fmt.Errorf("reader at cursor %d saw revision %d after %d: a later transaction became visible first", cursor, change.Revision, next-1)
					return false
				}
				if change.Revision == next {
					next++
				}
				seen[change.Revision] = append(seen[change.Revision], change.TestID)
			}
			cursor = next - 1
			return true
		}
		for !done.Load() {
			if !read() {
				return
			}
		}
		read()
	}()
	var writerWG sync.WaitGroup
	errs := make(chan error, writers)
	for writer := 0; writer < writers; writer++ {
		writerWG.Add(1)
		go func(writer int) {
			defer writerWG.Done()
			for n := 0; n < transactions; n++ {
				tx, err := s.db.Begin()
				if err != nil {
					errs <- err
					return
				}
				for slot := 0; slot < 3; slot++ {
					if _, err := tx.Exec(`UPDATE tests SET name = ? WHERE id = ?`, fmt.Sprintf("n%d", n), runOf(writer, slot)); err != nil {
						_ = tx.Rollback()
						errs <- err
						return
					}
				}
				if err := tx.Commit(); err != nil {
					errs <- err
					return
				}
			}
		}(writer)
	}
	writerWG.Wait()
	done.Store(true)
	readerWG.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if readerErr != nil {
		t.Fatal(readerErr)
	}
	head, err := s.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	if got := head.Revision - start.Revision; got != writers*transactions {
		t.Fatalf("%d transactions took %d revisions", writers*transactions, got)
	}
	if len(seen) != writers*transactions {
		t.Fatalf("reader saw %d revisions, want %d", len(seen), writers*transactions)
	}
	for revision, ids := range seen {
		sort.Strings(ids)
		writer := strings.Split(ids[0], "-r")[0]
		if len(ids) != 3 || !strings.HasPrefix(ids[1], writer+"-r") || !strings.HasPrefix(ids[2], writer+"-r") {
			t.Fatalf("revision %d holds %v, want one writer's three runs", revision, ids)
		}
	}
}

// TestPostgresRunChangeSingletonLockOrder drives the three singletons
// (scheduler content, start admission, run change) concurrently from every
// transaction shape that takes more than one: run-start transactions that
// lock scheduler then admission explicitly, and writes of runs before or
// after scheduler-content and admission-content rows. run_change_revision is
// always taken last, so none of them may deadlock (40P01).
func TestPostgresRunChangeSingletonLockOrder(t *testing.T) {
	store, _ := newPostgresTestStore(t, "run_change_lock_order")
	committed, deadlocks := driveRunChangeSingletons(t, store.SQLiteStore, 4*time.Second)
	if deadlocks != 0 {
		t.Fatalf("%d of %d transactions deadlocked across the three singletons", deadlocks, deadlocks+committed)
	}
	t.Logf("%d transactions committed, no deadlock", committed)
}

// driveRunChangeSingletons runs every multi-singleton transaction shape
// concurrently for duration and returns the commits and the deadlocks.
func driveRunChangeSingletons(t *testing.T, s *SQLiteStore, duration time.Duration) (committed, deadlocks int64) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('system_settings', '{}', CURRENT_TIMESTAMP) ON CONFLICT(key) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	type shape struct {
		name       string
		statements func(worker, n int) []string
	}
	runOf := func(worker int) string { return fmt.Sprintf("lock-run-%d", worker) }
	scriptOf := func(worker int) string { return fmt.Sprintf("lock-script-%d", worker) }
	touchRun := func(worker, n int) string {
		return fmt.Sprintf(`UPDATE tests SET name = 'n%d' WHERE id = '%s'`, n, runOf(worker))
	}
	touchScript := func(worker, n int) string {
		return fmt.Sprintf(`UPDATE scripts SET name = 'n%d' WHERE id = '%s'`, n, scriptOf(worker))
	}
	touchAdmission := func(int, int) string {
		return `UPDATE app_settings SET updated_at = CURRENT_TIMESTAMP WHERE key = 'system_settings'`
	}
	locks := postgresStartAdmissionRevisionLockOrderSQL()
	shapes := []shape{
		{"start: run row, scheduler, admission, run write", func(w, n int) []string {
			return []string{`SELECT id FROM tests WHERE id = '` + runOf(w) + `' FOR UPDATE`, locks[0], locks[1], touchRun(w, n)}
		}},
		{"run then admission", func(w, n int) []string { return []string{touchRun(w, n), touchAdmission(w, n)} }},
		{"admission then run", func(w, n int) []string { return []string{touchAdmission(w, n), touchRun(w, n)} }},
		{"run then scheduler", func(w, n int) []string { return []string{touchRun(w, n), touchScript(w, n)} }},
		{"scheduler then run", func(w, n int) []string { return []string{touchScript(w, n), touchRun(w, n)} }},
		{"run, admission, scheduler", func(w, n int) []string {
			return []string{touchRun(w, n), touchAdmission(w, n), touchScript(w, n)}
		}},
		{"scheduler then admission", func(w, n int) []string { return []string{touchScript(w, n), touchAdmission(w, n)} }},
		{"run only", func(w, n int) []string { return []string{touchRun(w, n)} }},
	}
	const perShape = 2
	now := time.Now().UTC()
	for worker := 0; worker < len(shapes)*perShape; worker++ {
		if err := s.SaveTest(&TestRecord{ID: runOf(worker), Name: "lock", Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveScript(&dsl.Script{ID: scriptOf(worker), Name: "lock", Protocol: "http", ProjectID: DefaultProjectID}); err != nil {
			t.Fatal(err)
		}
	}
	before := map[string]int64{}
	for _, table := range []string{"scheduler_content_revision", "start_admission_revision", "run_change_revision"} {
		var revision int64
		if err := s.db.QueryRow(`SELECT revision FROM ` + table + ` WHERE id = 1`).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		before[table] = revision
	}
	deadline := time.Now().Add(duration)
	var commits, deadlocked atomic.Int64
	var wg sync.WaitGroup
	failures := make(chan error, len(shapes)*perShape)
	for worker := 0; worker < len(shapes)*perShape; worker++ {
		wg.Add(1)
		go func(worker int, shape shape) {
			defer wg.Done()
			for n := 0; time.Now().Before(deadline); n++ {
				err := func() error {
					tx, err := s.db.Begin()
					if err != nil {
						return err
					}
					defer tx.Rollback()
					for _, statement := range shape.statements(worker, n) {
						if _, err := tx.Exec(statement); err != nil {
							return err
						}
					}
					return tx.Commit()
				}()
				switch {
				case err == nil:
					commits.Add(1)
				case strings.Contains(err.Error(), "40P01") || strings.Contains(err.Error(), "deadlock detected"):
					deadlocked.Add(1)
				default:
					failures <- fmt.Errorf("%s: %w", shape.name, err)
					return
				}
			}
		}(worker, shapes[worker%len(shapes)])
	}
	wg.Wait()
	close(failures)
	var all []error
	for err := range failures {
		all = append(all, err)
	}
	if err := errors.Join(all...); err != nil {
		t.Fatal(err)
	}
	for table, revision := range before {
		var after int64
		if err := s.db.QueryRow(`SELECT revision FROM ` + table + ` WHERE id = 1`).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if after <= revision {
			t.Fatalf("%s did not move (%d): the test did not drive it", table, after)
		}
	}
	return commits.Load(), deadlocked.Load()
}
