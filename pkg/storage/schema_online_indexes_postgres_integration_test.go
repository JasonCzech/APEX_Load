//go:build postgres_integration

package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// PostgreSQL tests of the online index builder (WP2.1) and the index wave
// (WP2.2-WP2.4). Each opens stores on its own schema.

// holdOnlineSchemaBuilder installs a task hook that parks the builder before
// its first task until release is called (or the store closes), so a test can
// look at the database while the builder holds its lock and has built
// nothing. entered is closed when the builder reaches the hook.
func holdOnlineSchemaBuilder(t *testing.T) (entered <-chan struct{}, release func()) {
	t.Helper()
	reached := make(chan struct{})
	gate := make(chan struct{})
	var reachedOnce, releaseOnce sync.Once
	hook := func(ctx context.Context, _ onlineSchemaTask) error {
		reachedOnce.Do(func() { close(reached) })
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	onlineSchemaTaskTestHook.Store(&hook)
	release = func() { releaseOnce.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		release()
		onlineSchemaTaskTestHook.Store(nil)
	})
	return reached, release
}

func waitForSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func openRawPostgres(t *testing.T, scopedURL string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func postgresIndexValidity(t *testing.T, db *sql.DB, name string) (present, valid bool) {
	t.Helper()
	err := db.QueryRow(`SELECT x.indisvalid FROM pg_index x JOIN pg_class i ON i.oid = x.indexrelid
		JOIN pg_namespace n ON n.oid = i.relnamespace WHERE n.nspname = current_schema() AND i.relname = $1`, name).Scan(&valid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true, valid
}

func pendingIndexNames(t *testing.T, store *PostgresStore) []string {
	t.Helper()
	status, err := store.SchemaStatus()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, pending := range status.PendingIndexes {
		names = append(names, pending.Action+":"+pending.Name)
	}
	return names
}

func closePostgresStore(t *testing.T, store *PostgresStore) {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestOnlineIndexBuilderRepairsInvalidIndex: a CREATE INDEX CONCURRENTLY that
// failed leaves an invalid index under the declared name. The next start
// reports it pending, and the builder drops it and builds the declared index
// in its place.
func TestOnlineIndexBuilderRepairsInvalidIndex(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_repair")
	store := openPostgresBootStore(t, scopedURL)
	now := time.Now().UTC()
	for _, id := range []string{"dup-a", "dup-b"} {
		if err := store.SaveTest(&TestRecord{ID: id, ProjectID: DefaultProjectID, Name: "duplicate", Status: "COMPLETE", StartTime: now}); err != nil {
			t.Fatal(err)
		}
	}
	closePostgresStore(t, store)
	raw := openRawPostgres(t, scopedURL)
	const name = "idx_tests_project_id_start_time_id"
	if _, err := raw.Exec(`DROP INDEX ` + name); err != nil {
		t.Fatal(err)
	}
	// The unique build fails on the duplicate names and leaves an invalid
	// index behind, exactly as an interrupted online build would.
	if _, err := raw.Exec(`CREATE UNIQUE INDEX CONCURRENTLY ` + name + ` ON tests(name)`); err == nil {
		t.Fatal("the duplicate-key build succeeded; the test needs it to fail")
	}
	if present, valid := postgresIndexValidity(t, raw, name); !present || valid {
		t.Fatalf("leftover present=%t valid=%t, want an invalid index", present, valid)
	}

	entered, release := holdOnlineSchemaBuilder(t)
	store = openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	waitForSignal(t, entered, "the online builder")
	if got := pendingIndexNames(t, store); !slices.Equal(got, []string{"rebuild:" + name}) {
		t.Fatalf("pending indexes while the builder waits = %v", got)
	}
	release()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	if present, valid := postgresIndexValidity(t, raw, name); !present || !valid {
		t.Fatalf("after the repair present=%t valid=%t", present, valid)
	}
	catalog, err := store.LoadSchemaCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	index := catalog.Table("tests").Index(name)
	if index == nil || index.Unique || !slices.Equal(index.Columns, []string{"project_id", "start_time", "id"}) ||
		!slices.Equal(index.Descending, []bool{false, true, false}) {
		t.Fatalf("rebuilt index = %+v, want the declared (project_id, start_time DESC, id)", index)
	}
	if got := pendingIndexNames(t, store); len(got) != 0 {
		t.Fatalf("pending after the repair = %v", got)
	}
}

// TestOnlineIndexBuilderRunsOutsideTheInitializationLock: the builder starts
// only after NewPostgresStore returned, on its own session. While it holds its
// lock with work in progress, another controller can initialize (which needs
// the initialization lock) and leaves the work to it.
func TestOnlineIndexBuilderRunsOutsideTheInitializationLock(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_lock")
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	raw := openRawPostgres(t, scopedURL)
	const name = "idx_tests_status_start_time"
	if _, err := raw.Exec(`DROP INDEX ` + name); err != nil {
		t.Fatal(err)
	}
	// Record the backend that holds the initialization lock for the first
	// controller, then, inside the builder's first hook call (before it does
	// anything), check that the backend no longer holds an advisory lock: the
	// builder runs only after the initialization lock is released.
	var initPIDs []int
	var pidMu sync.Mutex
	recordInit := func(pid int) {
		pidMu.Lock()
		initPIDs = append(initPIDs, pid)
		pidMu.Unlock()
	}
	postgresInitSessionTestHook.Store(&recordInit)
	t.Cleanup(func() { postgresInitSessionTestHook.Store(nil) })
	reached := make(chan struct{})
	gate := make(chan struct{})
	var reachedOnce, releaseOnce sync.Once
	var lockHeldDuringBuild error
	hook := func(ctx context.Context, _ onlineSchemaTask) error {
		var checkErr error
		reachedOnce.Do(func() {
			pidMu.Lock()
			pid := initPIDs[len(initPIDs)-1]
			pidMu.Unlock()
			// Discarding the session releases its locks as the server ends
			// the backend, which may lag the client's close by a moment.
			deadline := time.Now().Add(2 * time.Second)
			for {
				var held int
				if err := raw.QueryRow(`SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND granted AND pid = $1`, pid).Scan(&held); err != nil {
					checkErr = err
					break
				}
				if held == 0 {
					break
				}
				if time.Now().After(deadline) {
					checkErr = errors.New("the initialization session still held its advisory lock when the builder started")
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			lockHeldDuringBuild = checkErr
			close(reached)
		})
		if checkErr != nil {
			return checkErr
		}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	onlineSchemaTaskTestHook.Store(&hook)
	release := func() { releaseOnce.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		release()
		onlineSchemaTaskTestHook.Store(nil)
	})
	first := openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, first)
	waitForSignal(t, reached, "the online builder")
	if lockHeldDuringBuild != nil {
		t.Fatal(lockHeldDuringBuild)
	}

	var builders int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND granted
		AND classid = $1::bigint::oid AND objid = (hashtext(current_schema())::bigint & 4294967295)::oid AND objsubid = 2`, int64(postgresOnlineIndexLockClass)).Scan(&builders); err != nil {
		t.Fatal(err)
	}
	if builders != 1 {
		t.Fatalf("%d sessions hold the online builder lock, want 1", builders)
	}
	// A second controller initializes while the first one's builder works:
	// init's lock is free, and the second builder yields to the first.
	opened := make(chan *PostgresStore, 1)
	go func() {
		second, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
		if err != nil {
			t.Errorf("second controller: %v", err)
		}
		opened <- second
	}()
	var second *PostgresStore
	select {
	case second = <-opened:
	case <-time.After(60 * time.Second):
		t.Fatal("a second controller could not initialize while the online builder held its lock")
	}
	if second == nil {
		return
	}
	if err := second.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatalf("the yielding builder reported %v", err)
	}
	if present, _ := postgresIndexValidity(t, raw, name); present {
		t.Fatal("the second controller built the index while the first one held the builder lock")
	}
	closePostgresStore(t, second)
	release()
	if err := first.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	// CREATE INDEX CONCURRENTLY refuses to run in a transaction block; a
	// valid index proves the builder ran it on an autocommit session.
	if present, valid := postgresIndexValidity(t, raw, name); !present || !valid {
		t.Fatalf("after the build present=%t valid=%t", present, valid)
	}
}

// TestOnlineIndexBuilderLeavesThePoolToRequests: the builder's session is a
// connection of its own, so a store whose pool allows one connection still
// serves requests while a build is in progress.
func TestOnlineIndexBuilderLeavesThePoolToRequests(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_pool")
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	raw := openRawPostgres(t, scopedURL)
	if _, err := raw.Exec(`DROP INDEX idx_tests_release_id`); err != nil {
		t.Fatal(err)
	}
	entered, release := holdOnlineSchemaBuilder(t)
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{MaxOpenConns: 1}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer closePostgresStore(t, store)
	waitForSignal(t, entered, "the online builder")
	served := make(chan error, 1)
	go func() {
		_, err := store.ListTests(AllProjects, nil)
		served <- err
	}()
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("a request waited for the pool's only connection while the online builder held a session")
	}
	release()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
}

// TestStartupSucceedsWhileIndexesArePending: a failed online build, or a
// builder lock another controller holds, never fails startup; the work stays
// in SchemaStatus and the next start does it.
func TestStartupSucceedsWhileIndexesArePending(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_pending")
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	raw := openRawPostgres(t, scopedURL)
	for _, name := range []string{"idx_tests_folder_id", "idx_scripts_folder_id"} {
		if _, err := raw.Exec(`DROP INDEX ` + name); err != nil {
			t.Fatal(err)
		}
	}
	failing := func(_ context.Context, task onlineSchemaTask) error {
		if task.name == "idx_tests_folder_id" {
			return errors.New("injected build failure")
		}
		return nil
	}
	onlineSchemaTaskTestHook.Store(&failing)
	t.Cleanup(func() { onlineSchemaTaskTestHook.Store(nil) })
	store := openPostgresBootStore(t, scopedURL)
	if err := store.waitForOnlineSchemaBuilder(); err == nil || !strings.Contains(err.Error(), "idx_tests_folder_id") {
		t.Fatalf("builder error = %v, want the injected failure", err)
	}
	if got := pendingIndexNames(t, store); !slices.Equal(got, []string{"create:idx_tests_folder_id"}) {
		t.Fatalf("pending after one failed build = %v", got)
	}
	// The store serves requests with the index missing.
	if err := store.SaveTest(&TestRecord{ID: "pending-run", ProjectID: DefaultProjectID, Name: "run", Status: "COMPLETE", StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if runs, err := store.ListTests(AllProjects, nil); err != nil || len(runs) != 1 {
		t.Fatalf("ListTests = %d runs, %v", len(runs), err)
	}
	closePostgresStore(t, store)
	onlineSchemaTaskTestHook.Store(nil)

	// Another controller holds the builder lock: this start leaves the work.
	holder, err := raw.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(t.Context(), `SELECT pg_advisory_lock($1, hashtext(current_schema()))`, postgresOnlineIndexLockClass); err != nil {
		t.Fatal(err)
	}
	store = openPostgresBootStore(t, scopedURL)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatalf("a builder that found the lock held reported %v", err)
	}
	if got := pendingIndexNames(t, store); !slices.Equal(got, []string{"create:idx_tests_folder_id"}) {
		t.Fatalf("pending while another builder holds the lock = %v", got)
	}
	closePostgresStore(t, store)
	if _, err := holder.ExecContext(t.Context(), `SELECT pg_advisory_unlock($1, hashtext(current_schema()))`, postgresOnlineIndexLockClass); err != nil {
		t.Fatal(err)
	}

	store = openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	if got := pendingIndexNames(t, store); len(got) != 0 {
		t.Fatalf("pending after a clean start = %v", got)
	}
}

// TestPostgresUpgradeBuildsIndexWaveOnline upgrades a database with the
// index shape of the release before the wave. init() creates the wave's
// small-table indexes itself and issues nothing for the online ones or the
// retired ones; the builder then creates and drops those after init()
// returned. The next start is quiet.
//
// This is how the Phase 1 exit test (TestPostgresUpToDateRestartIssuesNoDDL)
// treats online indexes: it measures init() only, on a database with nothing
// pending. A start with online work pending is not an up-to-date restart; its
// init() still issues no DDL for that work, which the builder does afterwards
// on its own session.
func TestPostgresUpgradeBuildsIndexWaveOnline(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_upgrade")
	store := openPostgresBootStore(t, scopedURL)
	rewindToBeforeIndexWave(t, store.SQLiteStore)
	closePostgresStore(t, store)

	entered, release := holdOnlineSchemaBuilder(t)
	// The hook parks the builder before its first statement of DDL, so every
	// DDL statement captured until it is reached came from init().
	events := captureBootStatements(t, func() {
		store = openPostgresBootStore(t, scopedURL)
		waitForSignal(t, entered, "the online builder")
	})
	defer closePostgresStore(t, store)
	online := map[string]bool{}
	var wantInit []string
	for _, index := range schemaIndexWave {
		if index.online {
			online[index.name] = true
		} else {
			wantInit = append(wantInit, index.name)
		}
	}
	var initCreated []string
	for _, event := range events {
		upper := strings.ToUpper(strings.TrimSpace(event.Statement))
		if strings.HasPrefix(upper, "DROP") || strings.Contains(upper, "CONCURRENTLY") {
			t.Errorf("init() issued %s", slowQueryStatementPreview(event.Statement))
		}
		if match := createIndexIfNotExistsPattern.FindStringSubmatch(event.Statement); match != nil {
			name := strings.ToLower(match[1])
			if online[name] {
				t.Errorf("init() built online index %s itself", name)
			}
			initCreated = append(initCreated, name)
		}
	}
	slices.Sort(initCreated)
	slices.Sort(wantInit)
	if !slices.Equal(initCreated, wantInit) {
		t.Errorf("init() created %d indexes, want the %d non-online wave indexes:\n got %v\nwant %v", len(initCreated), len(wantInit), initCreated, wantInit)
	}
	pending := pendingIndexNames(t, store)
	if want := len(online) + len(schemaDroppedIndexes); len(pending) != want {
		t.Errorf("pending while the builder waits = %v, want %d entries", pending, want)
	}
	release()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	assertIndexWaveShape(t, store.SQLiteStore)
	if got := pendingIndexNames(t, store); len(got) != 0 {
		t.Fatalf("pending after the build = %v", got)
	}
	closePostgresStore(t, store)
	assertQuietRestart(t, "PostgreSQL", reopenPostgresStoreObserved(t, scopedURL))
}

// TestPostgresFreshDatabaseHasNoPendingIndexes: init() builds online indexes
// on the tables it creates, so a fresh store starts no builder.
func TestPostgresFreshDatabaseHasNoPendingIndexes(t *testing.T) {
	store := openPostgresBootStore(t, postgresBootTestURL(t, "online_fresh"))
	defer closePostgresStore(t, store)
	if got := pendingIndexNames(t, store); len(got) != 0 {
		t.Fatalf("fresh database pending indexes = %v", got)
	}
	store.onlineSchema.mu.Lock()
	started := store.onlineSchema.cancel != nil
	store.onlineSchema.mu.Unlock()
	if started {
		t.Fatal("a fresh database started the online builder")
	}
	assertIndexWaveShape(t, store.SQLiteStore)
}

func TestPostgresGetTestPrefersIDOverRefKey(t *testing.T) {
	store := openPostgresBootStore(t, postgresBootTestURL(t, "get_test_id_first"))
	defer closePostgresStore(t, store)
	assertGetTestPrefersIDOverRefKey(t, store.SQLiteStore)
}

// blockOnlineBuilds holds ROW EXCLUSIVE on tests in an open transaction, so a
// CREATE INDEX CONCURRENTLY on tests waits for it. release ends it; the
// returned pid is the blocking backend.
func blockOnlineBuilds(t *testing.T, raw *sql.DB) (pid int, release func()) {
	t.Helper()
	tx, err := raw.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`LOCK TABLE tests IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release = func() { once.Do(func() { _ = tx.Rollback() }) }
	t.Cleanup(release)
	return pid, release
}

// onlineBuilderChildEnv carries "<mode>|<scoped URL>" to the child process of
// the two exit tests. Mode close closes the store before exiting; mode crash
// exits without closing it.
const onlineBuilderChildEnv = "APEXLOAD_ONLINE_BUILDER_CHILD"

const (
	onlineBuilderChildClose = "close"
	onlineBuilderChildCrash = "crash"
)

// builderSessionPID returns the backend that holds this schema's builder
// lock, or 0.
func builderSessionPID(db *sql.DB) (int, error) {
	var pid int
	err := db.QueryRow(`SELECT COALESCE(MAX(pid), 0) FROM pg_locks WHERE locktype = 'advisory' AND granted
		AND classid = $1::bigint::oid AND objid = (hashtext(current_schema())::bigint & 4294967295)::oid AND objsubid = 2`,
		int64(postgresOnlineIndexLockClass)).Scan(&pid)
	return pid, err
}

// waitForBuilderBuildToWait polls until this schema's builder is running a
// CONCURRENTLY build that waits on a lock, and returns its backend pid.
func waitForBuilderBuildToWait(db *sql.DB, within time.Duration) (int, error) {
	deadline := time.Now().Add(within)
	for {
		pid, err := builderSessionPID(db)
		if err != nil {
			return 0, err
		}
		if pid != 0 {
			var waiting int
			if err := db.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE pid = $1 AND state = 'active'
				AND wait_event_type = 'Lock' AND query ILIKE 'CREATE INDEX CONCURRENTLY%'`, pid).Scan(&waiting); err != nil {
				return 0, err
			}
			if waiting == 1 {
				return pid, nil
			}
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("the builder's CREATE INDEX CONCURRENTLY was not seen waiting on a lock within %s", within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// runOnlineBuilderChild is the child process: it opens the store, waits until
// its builder's CONCURRENTLY build waits behind the parent's transaction, and
// exits at once, after closing the store (close, as the controller does at
// shutdown, cmd/controller/main.go) or without it (crash).
//
// In close mode the builder's client_connection_check_interval is off, so
// only Close's cancel request can stop the build within the parent's window;
// in crash mode only the interval can.
func runOnlineBuilderChild(spec string) {
	fail := func(err error) {
		fmt.Println("child error:", err)
		os.Exit(2)
	}
	mode, scopedURL, ok := strings.Cut(spec, "|")
	if !ok || (mode != onlineBuilderChildClose && mode != onlineBuilderChildCrash) {
		fail(fmt.Errorf("bad %s %q", onlineBuilderChildEnv, spec))
	}
	if mode == onlineBuilderChildClose {
		onlineBuilderClientCheckInterval = "0"
	}
	raw, err := sql.Open("pgx", scopedURL)
	if err != nil {
		fail(err)
	}
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		fail(err)
	}
	pid, err := waitForBuilderBuildToWait(raw, 30*time.Second)
	if err != nil {
		fail(err)
	}
	fmt.Printf("child builder pid %d\n", pid)
	_ = raw.Close()
	if mode == onlineBuilderChildClose {
		_ = store.Close()
		fmt.Println("child closed")
	} else {
		fmt.Println("child crashed")
	}
	os.Exit(0)
}

// runOnlineBuilderChildAndAwaitCleanup starts the child in mode while a
// writer transaction blocks the build of idx_tests_folder_id, and asserts that
// within window after the child exited its builder backend is gone and the
// builder lock is free; then that the next start rebuilds the index.
func runOnlineBuilderChildAndAwaitCleanup(t *testing.T, test, mode string, window time.Duration) {
	t.Helper()
	scopedURL := postgresBootTestURL(t, "online_"+mode)
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	raw := openRawPostgres(t, scopedURL)
	const name = "idx_tests_folder_id"
	if _, err := raw.Exec(`DROP INDEX ` + name); err != nil {
		t.Fatal(err)
	}
	_, unblock := blockOnlineBuilds(t, raw)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+test+"$", "-test.count=1")
	child.Env = append(os.Environ(), onlineBuilderChildEnv+"="+mode+"|"+scopedURL)
	out, err := child.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("child "+map[string]string{onlineBuilderChildClose: "closed", onlineBuilderChildCrash: "crashed"}[mode])) {
		t.Fatalf("child: %v\n%s", err, out)
	}
	exited := time.Now()
	match := regexp.MustCompile(`child builder pid (\d+)`).FindSubmatch(out)
	if match == nil {
		t.Fatalf("child did not report its builder session:\n%s", out)
	}
	builderPID := string(match[1])
	// The build must be gone, not left running in an orphaned backend that
	// still holds the table and the builder lock.
	for {
		var alive int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE pid = $1::int`, builderPID).Scan(&alive); err != nil {
			t.Fatal(err)
		}
		holder, err := builderSessionPID(raw)
		if err != nil {
			t.Fatal(err)
		}
		if alive == 0 && holder == 0 {
			t.Logf("%s: builder backend %s gone %s after the child exited", mode, builderPID, time.Since(exited).Round(time.Millisecond))
			break
		}
		if time.Since(exited) > window {
			t.Fatalf("%s: %s after the child exited its builder backend %s is alive=%d and the builder lock is held by %d", mode, window, builderPID, alive, holder)
		}
		time.Sleep(50 * time.Millisecond)
	}
	unblock()
	// The stopped build left an invalid index; the next start rebuilds it.
	store := openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	if present, valid := postgresIndexValidity(t, raw, name); !present || !valid {
		t.Fatalf("after the next start present=%t valid=%t", present, valid)
	}
}

// TestOnlineIndexBuilderCloseStopsTheBuild: a controller that closes its store
// and exits while a CONCURRENTLY build waits behind another transaction
// leaves no build running and the builder lock free (WP2.1 review M1). The
// child turns client_connection_check_interval off, so this tests Close's
// cancel request alone.
func TestOnlineIndexBuilderCloseStopsTheBuild(t *testing.T) {
	if spec := os.Getenv(onlineBuilderChildEnv); spec != "" {
		runOnlineBuilderChild(spec)
		return
	}
	runOnlineBuilderChildAndAwaitCleanup(t, "TestOnlineIndexBuilderCloseStopsTheBuild", onlineBuilderChildClose, 3*time.Second)
}

// TestOnlineIndexBuilderCrashLeavesNoBuild: a controller that dies without
// Close leaves no build running for long: the builder session's
// client_connection_check_interval (2 s) lets the server notice the vanished
// client while the build waits on a lock.
func TestOnlineIndexBuilderCrashLeavesNoBuild(t *testing.T) {
	if spec := os.Getenv(onlineBuilderChildEnv); spec != "" {
		runOnlineBuilderChild(spec)
		return
	}
	runOnlineBuilderChildAndAwaitCleanup(t, "TestOnlineIndexBuilderCrashLeavesNoBuild", onlineBuilderChildCrash, 6*time.Second)
}

// TestOnlineIndexBuilderIgnoresTheOperatorsTimeouts: the opt-in lock_timeout
// and statement_timeout are for request traffic. A build that waits longer
// than both behind another transaction still succeeds, because the builder
// clears them on its session (WP2.1 review L3).
func TestOnlineIndexBuilderIgnoresTheOperatorsTimeouts(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_timeouts")
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	raw := openRawPostgres(t, scopedURL)
	const name = "idx_tests_scenario_id"
	if _, err := raw.Exec(`DROP INDEX ` + name); err != nil {
		t.Fatal(err)
	}
	_, unblock := blockOnlineBuilds(t, raw)
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{LockTimeout: 50 * time.Millisecond, StatementTimeout: 50 * time.Millisecond}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer closePostgresStore(t, store)
	// Release the blocker only once the build has been seen waiting on it,
	// then hold it well past both 50 ms timeouts.
	if _, err := waitForBuilderBuildToWait(raw, 30*time.Second); err != nil {
		if buildErr := store.waitForOnlineSchemaBuilder(); buildErr != nil {
			t.Fatalf("%v; the builder reported: %v", err, buildErr)
		}
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	unblock()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatalf("a build that waited 300 ms on a lock failed under 50 ms session timeouts: %v", err)
	}
	if present, valid := postgresIndexValidity(t, raw, name); !present || !valid {
		t.Fatalf("after the build present=%t valid=%t", present, valid)
	}
}

// syncBuffer is a bytes.Buffer safe for a slog handler and a reader.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestOnlineIndexBuildWaitIsVisible: while a build waits behind another
// transaction, SchemaStatus reports it as building (not a failed leftover)
// and the builder logs what blocks it (WP2.1 review L2).
func TestOnlineIndexBuildWaitIsVisible(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "online_visible")
	closePostgresStore(t, openPostgresBootStore(t, scopedURL))
	raw := openRawPostgres(t, scopedURL)
	const name = "idx_tests_application_id"
	if _, err := raw.Exec(`DROP INDEX ` + name); err != nil {
		t.Fatal(err)
	}
	blocker, unblock := blockOnlineBuilds(t, raw)
	previousInterval := onlineBuildWaitLogInterval
	onlineBuildWaitLogInterval = 100 * time.Millisecond
	t.Cleanup(func() { onlineBuildWaitLogInterval = previousInterval })
	logs := &syncBuffer{}
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	store := openPostgresBootStore(t, scopedURL)
	defer closePostgresStore(t, store)
	wantLog := regexp.MustCompile(`online index build still running.*index=` + name + `.*blocking_pids=\S*\b` + fmt.Sprint(blocker) + `\b`)
	deadline := time.Now().Add(30 * time.Second)
	sawBuilding := false
	for !(sawBuilding && wantLog.MatchString(logs.String())) {
		if !sawBuilding {
			sawBuilding = slices.Contains(pendingIndexNames(t, store), "building:"+name)
		}
		if time.Now().After(deadline) {
			t.Fatalf("building reported %t; logs:\n%s", sawBuilding, logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	unblock()
	if err := store.waitForOnlineSchemaBuilder(); err != nil {
		t.Fatal(err)
	}
	if got := pendingIndexNames(t, store); len(got) != 0 {
		t.Fatalf("pending after the build = %v", got)
	}
}
