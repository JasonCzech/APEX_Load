package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
)

// Online index builder (data-model remediation WP2.1).
//
// A plain CREATE INDEX on PostgreSQL holds a SHARE lock that blocks every
// write to the table until the build ends, which on tests or audit_events of
// a live install is minutes of stalled runs. Index changes to a live table are
// therefore left to this builder, which runs after init() has returned and
// released the initialization lock. It knows three kinds of change:
//
//   - create: an online index (schemaIndex.online) missing from a table.
//   - rebuild: a declared index the catalog shows with indisvalid false,
//     the leftover of a CREATE INDEX CONCURRENTLY that failed or was
//     cancelled. The planner never uses it and IF NOT EXISTS would keep it.
//   - drop: an index that is to be removed.
//
// Since the fresh baseline (WP3.1) init() queues nothing: it builds every
// index of an empty database inside the baseline transaction, where the
// tables are empty, and issues no DDL against a database at the baseline.
// So nothing queues a task yet: the builder has no producer until WP3.2 wires
// the online indexes of migrations after the baseline to it.
//
// The builder works one index at a time on its own session (a connection
// outside the store's pool), with
// lock_timeout and statement_timeout off (a concurrent build waits for every
// transaction that can see the table, and a large build runs long), using
// CREATE INDEX CONCURRENTLY and DROP INDEX CONCURRENTLY. Neither may run in a
// transaction block, so each is a single autocommit statement on that
// session. A per-schema try-lock lets one replica build; another starting at
// the same time leaves the work to it. A failure is logged and left for the
// next start; it never fails startup, and SchemaStatus reports what is still
// pending.
//
// SQLite has no concurrent build and a single writer: every index there is
// built in place, online or not.
//
// TimescaleDB (README risk 6, WP2.1 stop condition): a hypertable does not
// support CONCURRENTLY. An index change on one is made with the plain
// statement, which blocks writes to the hypertable while it runs, and is
// logged as not verified on a live TimescaleDB. No index the index wave adds
// or drops is on a hypertable (test_interval_summaries is the only one).

type onlineSchemaAction string

const (
	onlineSchemaCreate  onlineSchemaAction = "create"
	onlineSchemaRebuild onlineSchemaAction = "rebuild"
	onlineSchemaDrop    onlineSchemaAction = "drop"
)

// onlineSchemaTask is one index change init() left to the builder.
type onlineSchemaTask struct {
	action onlineSchemaAction
	name   string
	table  string
	// query is the declared CREATE INDEX IF NOT EXISTS statement (create and
	// rebuild only), in SQLite spelling like every schemaIndexes entry.
	query string
}

// postgresOnlineIndexLockClass is the first key of the two-key advisory lock
// the builder tries; the second is hashtext(current_schema()), so builders
// for different schemas of one database never wait on each other. The two-key
// form shares no keys with the one-key initialization lock.
const postgresOnlineIndexLockClass int32 = 1095779404

// onlineSchemaTaskTestHook, when set, runs before each task once the builder
// holds its lock. A non-nil error fails that task. Tests use it to hold the
// builder or inject a failure; production never sets it.
var onlineSchemaTaskTestHook atomic.Pointer[func(context.Context, onlineSchemaTask) error]

// onlineSchemaBuilder holds the tasks init() queued and runs them once. At
// the fresh baseline init() queues none (WP3.2 adds what it needs).
type onlineSchemaBuilder struct {
	mu      sync.Mutex
	tasks   []onlineSchemaTask
	closed  bool
	cancel  context.CancelFunc
	running sync.WaitGroup
}

// start runs fn with the queued tasks in a tracked goroutine, unless there are
// none or the store is closing.
func (b *onlineSchemaBuilder) start(fn func(context.Context, []onlineSchemaTask) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	tasks := b.tasks
	b.tasks = nil
	if b.closed || len(tasks) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.running.Add(1)
	go func() {
		defer b.running.Done()
		_ = fn(ctx, tasks) // every failure is logged; the next start retries
	}()
}

// close stops a run in flight and waits for it. The builder session sends
// PostgreSQL a cancel request for its running statement when the context
// ends and waits until it is sent (openOnlineSchemaSession), so once close
// returns the server has stopped the build and the session is closed: a
// process that exits right after Close leaves no build running. A cancelled
// CREATE INDEX CONCURRENTLY leaves an invalid index, which the next start
// rebuilds.
func (b *onlineSchemaBuilder) close() {
	b.mu.Lock()
	b.closed = true
	cancel := b.cancel
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	b.running.Wait()
}

// startOnlineSchemaBuilder runs the tasks init() queued. NewPostgresStore
// calls it after initialization returned, so the initialization session and
// its lock are gone before the first build starts.
func (s *SQLiteStore) startOnlineSchemaBuilder() {
	s.onlineSchema.start(s.runOnlineSchemaTasks)
}

// runOnlineSchemaTasks is the builder's run. It returns the first failure for
// tests; every failure is also logged, and the remaining tasks still run.
func (s *SQLiteStore) runOnlineSchemaTasks(ctx context.Context, tasks []onlineSchemaTask) error {
	conn, closeSession, err := s.openOnlineSchemaSession(ctx)
	if err != nil {
		slog.Warn("online index builder could not open a database session; the next start retries", "pending", len(tasks), "error", err)
		return err
	}
	defer closeSession()
	// The operator's opt-in lock_timeout and statement_timeout are for
	// request traffic. A concurrent build first waits for every transaction
	// that can see the table and then may run for minutes; either timeout
	// would only turn that into a failure and an invalid index.
	if _, err := observedExecContext(ctx, conn, storeDialectPostgres,
		`SELECT set_config('lock_timeout', '0', false), set_config('statement_timeout', '0', false)`); err != nil {
		slog.Warn("online index builder could not clear its session timeouts; the next start retries", "pending", len(tasks), "error", err)
		return err
	}
	var pid, serverVersion int
	if err := observedQueryRowContext(ctx, conn, storeDialectPostgres,
		`SELECT pg_backend_pid(), current_setting('server_version_num')::int`).Scan(&pid, &serverVersion); err != nil {
		slog.Warn("online index builder could not read its session; the next start retries", "pending", len(tasks), "error", err)
		return err
	}
	// A backend notices a vanished client only when it next writes to it,
	// which a build waiting on another transaction never does. PostgreSQL 14
	// and later can check the socket while a statement runs.
	if serverVersion >= 140000 {
		if _, err := observedExecContext(ctx, conn, storeDialectPostgres,
			`SELECT set_config('client_connection_check_interval', $1, false)`, onlineBuilderClientCheckInterval); err != nil {
			slog.Warn("online index builder could not set client_connection_check_interval; continuing without it", "error", err)
		}
	}
	var locked bool
	if err := observedQueryRowContext(ctx, conn, storeDialectPostgres,
		`SELECT pg_try_advisory_lock($1, hashtext(current_schema()))`, postgresOnlineIndexLockClass).Scan(&locked); err != nil {
		slog.Warn("online index builder could not take its lock; the next start retries", "pending", len(tasks), "error", err)
		return err
	}
	if !locked {
		slog.Info("another controller is building this schema's indexes; this one leaves them to it", "pending", len(tasks))
		return nil
	}
	slog.Info("building schema indexes online", "pending", len(tasks))
	var first error
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.runOnlineSchemaTask(ctx, conn, pid, task); err != nil {
			slog.Warn("online schema index change failed; the next start retries it",
				"index", task.name, "table", task.table, "action", task.action, "error", err)
			if first == nil {
				first = fmt.Errorf("%s index %s: %w", task.action, task.name, err)
			}
		}
	}
	return first
}

// openOnlineSchemaSession opens the builder's session on a connection of its
// own, outside the store's pool: a build can hold its session for minutes,
// and with a small pool (APEXLOAD_DATABASE_MAX_OPEN_CONNS=1 is allowed) a
// pooled session would leave request traffic waiting for it. It is opened
// with the store's URL and connection options, so search_path and the
// session-default switch for poolers carry over. closeSession ends the
// session, which also releases the builder lock.
//
// When the run's context ends, pgx's default watcher only expires the socket
// deadline and sends PostgreSQL's cancel request from a goroutine nobody
// waits for; a process exiting right after Close can lose it, and a backend
// waiting on a lock does not notice its client is gone, so the build would
// run on, holding its table lock and the builder lock. The session's
// connections therefore use pgconn's CancelRequestContextWatcherHandler: the
// cancel request goes out at once, and the statement returns only after it
// was sent.
func (s *SQLiteStore) openOnlineSchemaSession(ctx context.Context) (*sql.Conn, func(), error) {
	db, err := openPostgresDBWith(s.backend.DSN, s.connectionOptions, func(config *pgx.ConnConfig) {
		config.BuildContextWatcherHandler = func(pgConn *pgconn.PgConn) ctxwatch.Handler {
			return &pgconn.CancelRequestContextWatcherHandler{Conn: pgConn, DeadlineDelay: onlineBuilderCancelDeadline}
		}
	})
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	return conn, func() {
		// Never hand the session back for reuse: it may still hold the
		// builder lock, and it carries session settings.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
		_ = db.Close()
	}, nil
}

// Builder session settings. onlineBuilderCancelDeadline bounds how long a
// cancelled statement may take to return (the socket deadline after the
// cancel request); onlineBuilderClientCheckInterval is the session's
// client_connection_check_interval on PostgreSQL 14 and later.
var (
	onlineBuilderCancelDeadline      = 5 * time.Second
	onlineBuilderClientCheckInterval = "2s"
	// onlineBuildWaitLogInterval is how often a running builder statement is
	// logged with what blocks it.
	onlineBuildWaitLogInterval = 30 * time.Second
)

// logOnlineBuildWhileRunning logs every onlineBuildWaitLogInterval, until
// stop is called, that the builder's statement is still running, with its
// wait event and the backends blocking it (pg_blocking_pids). A build waits
// without a timeout for every transaction that can see its table, so this
// is the only sign of one that never finishes. It reads through the store's
// pool, because the builder's own session is busy.
func (s *SQLiteStore) logOnlineBuildWhileRunning(ctx context.Context, pid int, task onlineSchemaTask) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	started := time.Now()
	go func() {
		defer close(finished)
		ticker := time.NewTicker(onlineBuildWaitLogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				var waitEvent, blocking string
				if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(wait_event_type, '') || ':' || COALESCE(wait_event, ''),
					COALESCE(array_to_string(pg_blocking_pids(pid), ','), '') FROM pg_stat_activity WHERE pid = ?`, pid).Scan(&waitEvent, &blocking); err != nil {
					waitEvent = "unknown: " + err.Error()
				}
				slog.Info("online index build still running", "index", task.name, "table", task.table, "action", task.action,
					"running_for", time.Since(started).Round(time.Second), "builder_pid", pid, "wait_event", waitEvent, "blocking_pids", blocking)
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// postgresIndexState is what pg_index says about one index of the current
// schema.
type postgresIndexState int

const (
	postgresIndexAbsent postgresIndexState = iota
	postgresIndexValid
	postgresIndexInvalid
)

func postgresIndexStateOf(ctx context.Context, conn *sql.Conn, name string) (postgresIndexState, error) {
	var valid bool
	err := observedQueryRowContext(ctx, conn, storeDialectPostgres, `SELECT x.indisvalid FROM pg_catalog.pg_index x
		JOIN pg_catalog.pg_class i ON i.oid = x.indexrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = i.relnamespace
		WHERE n.nspname = current_schema() AND i.relname = $1`, name).Scan(&valid)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return postgresIndexAbsent, nil
	case err != nil:
		return postgresIndexAbsent, err
	case valid:
		return postgresIndexValid, nil
	default:
		return postgresIndexInvalid, nil
	}
}

func (s *SQLiteStore) runOnlineSchemaTask(ctx context.Context, conn *sql.Conn, pid int, task onlineSchemaTask) error {
	if hook := onlineSchemaTaskTestHook.Load(); hook != nil {
		if err := (*hook)(ctx, task); err != nil {
			return err
		}
	}
	plain := s.onlineSchemaTableIsHypertable(task.table)
	if plain {
		slog.Warn("TimescaleDB hypertable: changing the index without CONCURRENTLY, which blocks writes to the table while it runs; not verified on a live TimescaleDB",
			"index", task.name, "table", task.table, "action", task.action)
	}
	state, err := postgresIndexStateOf(ctx, conn, task.name)
	if err != nil {
		return err
	}
	exec := func(statement string) error {
		stop := s.logOnlineBuildWhileRunning(ctx, pid, task)
		defer stop()
		_, err := observedExecContext(ctx, conn, storeDialectPostgres, statement)
		return err
	}
	if task.action == onlineSchemaDrop {
		if state == postgresIndexAbsent {
			return nil
		}
		return exec(onlineIndexDropStatement(task.name, plain))
	}
	switch state {
	case postgresIndexValid:
		// Another replica built it since this one's init() looked.
		return nil
	case postgresIndexInvalid:
		if err := exec(onlineIndexDropStatement(task.name, plain)); err != nil {
			return fmt.Errorf("drop invalid leftover: %w", err)
		}
	}
	statement, err := onlineIndexCreateStatement(task.query, plain)
	if err != nil {
		return err
	}
	if err := exec(statement); err != nil {
		return err
	}
	// IF NOT EXISTS succeeds on a name another session holds, valid or not.
	state, err = postgresIndexStateOf(ctx, conn, task.name)
	if err != nil {
		return err
	}
	if state != postgresIndexValid {
		return fmt.Errorf("index %s is still not valid after its build", task.name)
	}
	return nil
}

func (s *SQLiteStore) onlineSchemaTableIsHypertable(table string) bool {
	if !s.timescaleDB {
		return false
	}
	for _, hypertable := range timescaleHypertables {
		if hypertable.table == table {
			return true
		}
	}
	return false
}

var createIndexIfNotExistsPrefix = regexp.MustCompile(`(?is)^(\s*CREATE\s+(?:UNIQUE\s+)?)INDEX\s+IF\s+NOT\s+EXISTS\b`)

// onlineIndexCreateStatement renders a declared index for the builder:
// rewritten for PostgreSQL and, unless plain, built CONCURRENTLY.
func onlineIndexCreateStatement(query string, plain bool) (string, error) {
	statement := rewriteSQL(query, storeDialectPostgres)
	if !createIndexIfNotExistsPrefix.MatchString(statement) {
		return "", fmt.Errorf("not a CREATE INDEX IF NOT EXISTS statement: %s", slowQueryStatementPreview(statement))
	}
	if plain {
		return statement, nil
	}
	return createIndexIfNotExistsPrefix.ReplaceAllString(statement, "${1}INDEX CONCURRENTLY IF NOT EXISTS"), nil
}

func onlineIndexDropStatement(name string, plain bool) string {
	if plain {
		return `DROP INDEX IF EXISTS ` + quotePostgresIdentifier(name)
	}
	return `DROP INDEX CONCURRENTLY IF EXISTS ` + quotePostgresIdentifier(name)
}

// schemaPendingIndexBuilding is the SchemaPendingIndex action of a build in
// progress.
const schemaPendingIndexBuilding = "building"

// SchemaPendingIndex is an index change the online builder has not made yet.
type SchemaPendingIndex struct {
	Name  string `json:"name"`
	Table string `json:"table"`
	// Action is create (missing), building (a build is in progress: the
	// index is invalid and pg_stat_progress_create_index reports it), rebuild
	// (invalid with no build running: the leftover of one that failed) or
	// drop (retired but still present).
	Action string `json:"action"`
}

// pendingSchemaIndexes reads, in one statement, which declared indexes the
// PostgreSQL catalog lacks or shows invalid and which retired ones it still
// shows. SQLite builds and drops every index in init(), so nothing is ever
// pending there.
func (s *SQLiteStore) pendingSchemaIndexes(ctx context.Context) ([]SchemaPendingIndex, error) {
	if s.db.dialect != storeDialectPostgres {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT i.relname, x.indisvalid,
			EXISTS (SELECT 1 FROM pg_catalog.pg_stat_progress_create_index p WHERE p.index_relid = x.indexrelid)
		FROM pg_catalog.pg_index x
		JOIN pg_catalog.pg_class i ON i.oid = x.indexrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = i.relnamespace
		WHERE n.nspname = current_schema()`)
	if err != nil {
		return nil, fmt.Errorf("read index validity: %w", err)
	}
	valid := map[string]bool{}
	building := map[string]bool{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		var ok, inProgress bool
		if err := rows.Scan(&name, &ok, &inProgress); err != nil {
			return err
		}
		valid[name] = ok
		building[name] = inProgress
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read index validity: %w", err)
	}
	var pending []SchemaPendingIndex
	for _, index := range append(append([]schemaIndex(nil), schemaIndexes...), dataPoolRowsPageIndex) {
		match := createIndexIfNotExistsPattern.FindStringSubmatch(index.query)
		if match == nil {
			continue
		}
		ok, present := valid[index.name]
		switch {
		case !present:
			pending = append(pending, SchemaPendingIndex{Name: index.name, Table: strings.ToLower(match[2]), Action: string(onlineSchemaCreate)})
		case !ok && building[index.name]:
			pending = append(pending, SchemaPendingIndex{Name: index.name, Table: strings.ToLower(match[2]), Action: schemaPendingIndexBuilding})
		case !ok:
			pending = append(pending, SchemaPendingIndex{Name: index.name, Table: strings.ToLower(match[2]), Action: string(onlineSchemaRebuild)})
		}
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].Name < pending[j].Name })
	return pending, nil
}
