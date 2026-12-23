package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/protocol"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

// sqlStore owns the shared relational persistence implementation. Exported
// SQLiteStore remains a compatibility alias; backend construction selects a
// dialect explicitly rather than implying SQLite semantics for PostgreSQL.
type sqlStore struct {
	db          *storeDB
	backend     StoreBackendInfo
	timescaleDB bool
	// historyTrims paces the interval-history trim; see SaveHistory.
	historyTrims historyTrimCounters
	// historyFinishers runs the end-of-run trims; Close waits for them.
	historyFinishers historyFinishers
	// onlineSchema builds, after a PostgreSQL start, the index changes init()
	// left to it; Close stops it (schema_online_indexes.go).
	onlineSchema onlineSchemaBuilder
	// connectionOptions are the PostgreSQL options the store was opened
	// with; the online builder opens its own session with them.
	connectionOptions StoreConnectionOptions
	// browse caches the table structure the admin database browser reads
	// (table_browser.go).
	browse browseCatalogCache
	// boot is what init() knows about the live schema while it runs, nil
	// otherwise (schema_boot.go).
	boot *schemaBootState
	// initDeadline bounds PostgreSQL initialization: waiting for the
	// initialization lock and retrying DDL that hit lock_timeout.
	initDeadline time.Time
	// readOnlyOpen is set when this process may not write the SQLite file:
	// mode=ro, immutable=1, or a file it may not write. Repair mode then
	// reports only, and nothing is marked repairable.
	readOnlyOpen bool
	// schemaDrift is what the last init() found different from the golden
	// catalog and the tracking checks, and when (schema_repair.go).
	schemaDrift atomic.Pointer[schemaDriftRecord]
	// hypertables are the TimescaleDB hypertables the last drift check
	// found (nil before it ran), for the online builder.
	hypertables atomic.Pointer[map[string]bool]

	sweptSessionTombstonesMu sync.Mutex
	sweptSessionTombstones   map[string]SweptReplaySessionTombstone

	dataPoolCommitDigestsMu sync.Mutex
	dataPoolCommitDigests   map[string]string
	dataPoolCommitPending   map[string]string
	dataPoolCommitOrder     []string
}

type SQLiteStore = sqlStore

type PostgresStore struct {
	*SQLiteStore
}

type StoreBackendInfo struct {
	Type               string `json:"type"`
	Driver             string `json:"driver"`
	MigrationVersion   string `json:"migration_version"`
	LeaseCapability    bool   `json:"lease_capability"`
	TimescaleDBEnabled bool   `json:"timescaledb_enabled"`
	DSN                string `json:"-"`
}

type storeDialect string

const (
	storeDialectSQLite   storeDialect = "sqlite"
	storeDialectPostgres storeDialect = "postgres"
)

// versionTimestamp stamps a row's updated_at version, or the created_at that
// is its incarnation, at microseconds, the precision PostgreSQL keeps, so the
// copy a writer holds after saving compares equal to the stored value on every
// backend. Optimistic writes and identity checks compare these exactly.
func versionTimestamp() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

// localVersionTimestamp is versionTimestamp in the local zone, for stores
// that have always stamped local times. SQLite keeps a timestamp as text with
// its zone and orders rows by that text, so a store keeps one zone for all of
// its rows.
func localVersionTimestamp() time.Time {
	return time.Now().Truncate(time.Microsecond)
}

// newRowTimestamp is the created_at an insert of a new row stores: the
// caller's value at versionTimestamp's precision, or a fresh stamp. Only an
// insert may do this. A row that already exists can still hold nanoseconds in
// SQLite, and a caller's copy read from it must keep matching it.
func newRowTimestamp(createdAt time.Time) time.Time {
	if createdAt.IsZero() {
		return versionTimestamp()
	}
	return createdAt.Truncate(time.Microsecond)
}

type storeDB struct {
	db      *sql.DB
	dialect storeDialect
	// Used only before a PostgreSQL store is published to callers. Every
	// initialization query/transaction stays on the advisory-lock session.
	initializationConn *sql.Conn
	// schemaBuild is set only while init() builds the baseline in an empty
	// database (schema_baseline.go): every statement then runs in its one
	// transaction, and BeginTx opens a savepoint inside it.
	schemaBuild *schemaBuildTx
	// localFences holds the lease holders' local-deadline providers that
	// bound fenced transactions (scheduler_lease_local_fence.go).
	localFences *schedulerLeaseLocalFences
	// leaseDB is a small pool reserved for scheduler lease acquire, renew,
	// read and release on PostgreSQL (nil elsewhere): fenced writes and other
	// work that exhaust the main pool cannot starve a healthy leader's renewal
	// of a connection (HA-19, R-01). See leasePool.
	leaseDB *storeDB
	// leaseConnector is the connector of the lease pool (set on leaseDB only).
	leaseConnector *leaseConnector
}

// postgresLeasePoolConns is the size of the PostgreSQL lease pool: one lease
// call at a time per lease holder, plus one so a release or read is not
// queued behind a renewal.
const postgresLeasePoolConns = 2

// ExecutionLeaseName is the scheduler lease that elects the execution leader.
// Its holder's fenced writes are bounded by its local lease deadline (HA-19),
// and its renewals use the reserved PostgreSQL lease pool.
const ExecutionLeaseName = "controller-execution-leader"

// leasePoolFor is the pool the scheduler lease calls for lease name use: the
// reserved lease pool for the execution leases (primary slot 0 or worker
// slots) when there is one, else this pool. Only the execution leases are
// reserved: other leases (the scenario scheduler, secret-reference mutations)
// may wait on a row lock without a deadline and must not take the connections
// execution lease renewals need. SQLite has a single connection, which every
// statement shares, so there is nothing to reserve there.
func (db *storeDB) leasePoolFor(name string) *storeDB {
	if db != nil && db.leaseDB != nil {
		if _, isExecutionLease := ExecutionSlotForLeaseName(name); isExecutionLease {
			return db.leaseDB
		}
	}
	return db
}

// storeTxHandle is what a storeTx runs on: a *sql.Tx, or a savepoint inside
// the baseline build transaction (schemaSavepoint).
type storeTxHandle interface {
	statementRunner
	Commit() error
	Rollback() error
}

type storeTx struct {
	tx      storeTxHandle
	dialect storeDialect
	// readOnly records sql.TxOptions{ReadOnly: true} so read transactions skip
	// slot-awareness GUC initialization on PostgreSQL.
	readOnly          bool
	slotAwareDeclared bool
	// ended is set by the first Commit or Rollback, so only that one is
	// reported to the query observer (observedTxEnd).
	ended atomic.Bool
	// localFences, cancel and the fence fields bound a fenced transaction by
	// its writer's local lease deadline (scheduler_lease_local_fence.go).
	// cancel ends the BeginTx context, which makes database/sql roll the
	// transaction back; it is nil for a schema-build savepoint.
	localFences        *schedulerLeaseLocalFences
	cancel             context.CancelFunc
	fenceMu            sync.Mutex
	fence              *storeTxLeaseFence
	fenceCancels       []context.CancelFunc
	fenceRollbackStops []func() bool
	statementParent    context.Context
	statementCtx       context.Context
}

const (
	intervalSummarySchemaVersionV1 = "apexload.interval-summary.v1"
	intervalSummarySchemaVersion   = "apexload.interval-summary.v9"
	archiveRecordSchemaVersion     = "apexload.archive.v1"
	scriptRecordingSchemaVersion   = "apexload.recording.v2"
)

type BrowserMetricsSummaryRecord struct {
	Samples              int64   `json:"samples"`
	DocumentLoads        int64   `json:"document_loads,omitempty"`
	AvgFCPMs             float64 `json:"avg_fcp_ms,omitempty"`
	AvgLCPMs             float64 `json:"avg_lcp_ms,omitempty"`
	AvgCLSScore          float64 `json:"avg_cls_score,omitempty"`
	AvgINPMs             float64 `json:"avg_inp_ms,omitempty"`
	AvgTTFBMs            float64 `json:"avg_ttfb_ms,omitempty"`
	AvgBlockingResources float64 `json:"avg_blocking_resources,omitempty"`
	AvgLongTaskCount     float64 `json:"avg_long_task_count,omitempty"`
	AvgJSHeapUsedMB      float64 `json:"avg_js_heap_used_mb,omitempty"`
	AvgBrowserProcessCPU float64 `json:"avg_browser_process_cpu_pct,omitempty"`
	AvgBrowserProcessMem float64 `json:"avg_browser_process_mem_mb,omitempty"`
}

type BrowserDeviceMetricsRecord struct {
	DeviceProfile        string  `json:"device_profile,omitempty"`
	DevicePlatform       string  `json:"device_platform,omitempty"`
	DeviceTier           string  `json:"device_tier,omitempty"`
	BrowserEngine        string  `json:"browser_engine,omitempty"`
	Samples              int64   `json:"samples"`
	DocumentLoads        int64   `json:"document_loads,omitempty"`
	AvgFCPMs             float64 `json:"avg_fcp_ms,omitempty"`
	AvgLCPMs             float64 `json:"avg_lcp_ms,omitempty"`
	AvgCLSScore          float64 `json:"avg_cls_score,omitempty"`
	AvgINPMs             float64 `json:"avg_inp_ms,omitempty"`
	AvgTTFBMs            float64 `json:"avg_ttfb_ms,omitempty"`
	AvgBlockingResources float64 `json:"avg_blocking_resources,omitempty"`
	AvgLongTaskCount     float64 `json:"avg_long_task_count,omitempty"`
	AvgJSHeapUsedMB      float64 `json:"avg_js_heap_used_mb,omitempty"`
	AvgBrowserProcessCPU float64 `json:"avg_browser_process_cpu_pct,omitempty"`
	AvgBrowserProcessMem float64 `json:"avg_browser_process_mem_mb,omitempty"`
}

type NetworkLatencySummaryRecord struct {
	Targets []NetworkLatencyTargetRecord `json:"targets"`
}

type NetworkLatencyTargetRecord struct {
	Name           string    `json:"name"`
	Endpoint       string    `json:"endpoint"`
	LatencyMs      float64   `json:"latency_ms"`
	ProbeTotalMs   float64   `json:"probe_total_ms,omitempty"`
	DNSMs          float64   `json:"dns_ms,omitempty"`
	ConnectMs      float64   `json:"connect_ms,omitempty"`
	TLSMs          float64   `json:"tls_ms,omitempty"`
	TTFBMs         float64   `json:"ttfb_ms,omitempty"`
	HTTPStatus     int       `json:"http_status,omitempty"`
	ProbeMethod    string    `json:"probe_method,omitempty"`
	IP             string    `json:"ip,omitempty"`
	Hops           int       `json:"hops,omitempty"`
	LastSuccess    bool      `json:"last_success"`
	JitterMs       float64   `json:"jitter_ms,omitempty"`
	SuccessRatePct float64   `json:"success_rate_pct,omitempty"`
	SampleCount    int       `json:"sample_count,omitempty"`
	RouteStatus    string    `json:"route_status,omitempty"`
	Error          string    `json:"error,omitempty"`
	Timestamp      time.Time `json:"timestamp"`
}

type IntervalSummaryRecord struct {
	LLM                 json.RawMessage                        `json:"llm,omitempty"`
	JavaHTTP            *protocol.JavaHTTPActions              `json:"java_http,omitempty"`
	MessagingProgress   *protocol.MessagingProgressSnapshot    `json:"messaging_progress,omitempty"`
	Messaging           map[string]*protocol.MessagingSummary  `json:"messaging,omitempty"`
	NativeEvidence      *NativeIntervalEvidence                `json:"native_evidence,omitempty"`
	CompletedIterations int64                                  `json:"completed_iterations,omitempty"`
	SchemaVersion       string                                 `json:"schema_version,omitempty"`
	Timestamp           time.Time                              `json:"timestamp"`
	ActiveVUsers        int64                                  `json:"active_vusers"`
	TPS                 float64                                `json:"tps"`
	AvgResponseMs       float64                                `json:"avg_response_ms"`
	ErrorPct            float64                                `json:"error_pct"`
	TotalTx             int64                                  `json:"total_transactions"`
	TotalErrors         int64                                  `json:"total_errors"`
	SLAEligible         *int64                                 `json:"sla_eligible,omitempty"`
	SLAMissed           *int64                                 `json:"sla_missed,omitempty"`
	P50Ms               float64                                `json:"p50_ms"`
	P90Ms               float64                                `json:"p90_ms"`
	P95Ms               float64                                `json:"p95_ms"`
	P99Ms               float64                                `json:"p99_ms"`
	Transactions        map[string]*IntervalTransactionRecord  `json:"transactions,omitempty"`
	ByRegion            map[string]*IntervalTransactionRecord  `json:"by_region,omitempty"`
	Browser             *BrowserMetricsSummaryRecord           `json:"browser,omitempty"`
	BrowserByDevice     map[string]*BrowserDeviceMetricsRecord `json:"browser_by_device,omitempty"`
	// Device is the interval's device observer summary (device_json,
	// migration 123); nil on rows written before it, read as unknown.
	Device                   *protocol.DeviceSummary      `json:"device,omitempty"`
	Latency                  *NetworkLatencySummaryRecord `json:"latency,omitempty"`
	NetworkPhases            *IntervalNetworkPhasesRecord `json:"network_phases,omitempty"`
	DroppedResultsAvailable  bool                         `json:"dropped_results_available,omitempty"`
	DroppedResults           int64                        `json:"dropped_results,omitempty"`
	WebsocketClients         int                          `json:"websocket_clients,omitempty"`
	WebsocketDroppedMessages int64                        `json:"websocket_dropped_messages,omitempty"`
	WebsocketDroppedEvents   int64                        `json:"websocket_dropped_events,omitempty"`
	GeneratorPublishedAt     time.Time                    `json:"generator_published_at,omitempty"`
	ControllerReceivedAt     time.Time                    `json:"controller_received_at,omitempty"`
	CollectedAt              time.Time                    `json:"collected_at,omitempty"`
	PublishedAt              time.Time                    `json:"published_at,omitempty"`
	GeneratorProcessingLagMs float64                      `json:"generator_processing_lag_ms,omitempty"`
	TransportLagMs           float64                      `json:"transport_lag_ms,omitempty"`
	ControllerFanoutLagMs    float64                      `json:"controller_fanout_lag_ms,omitempty"`
	SampleAgeMs              float64                      `json:"sample_age_ms,omitempty"`
}

// IntervalNetworkPhasesRecord is the fleet network-phase breakdown of one
// live interval: the phase averages over every sample, the server and
// no-response split derived from them, and the phase observation counts that
// tell a skipped phase from a fast one. A nil record means the interval
// carried no phase data (a row written before this column existed, or a
// sample with no phases), which reads back as unknown, never as zero.
// PhaseObserved is kept verbatim as the engine's JSON so storage does not
// pin its shape; AvgServerMs and AvgNoResponseMs are nil when it is unknown.
type IntervalNetworkPhasesRecord struct {
	AvgDNSMs        float64         `json:"avg_dns_ms"`
	AvgConnectMs    float64         `json:"avg_connect_ms"`
	AvgTLSMs        float64         `json:"avg_tls_ms"`
	AvgTTFBMs       float64         `json:"avg_ttfb_ms"`
	AvgWaitMs       float64         `json:"avg_wait_ms"`
	AvgServerMs     *float64        `json:"avg_server_ms,omitempty"`
	AvgNoResponseMs *float64        `json:"avg_no_response_ms,omitempty"`
	PhaseObserved   json.RawMessage `json:"phase_observed,omitempty"`
	// PhasePercentiles is the engine's per-phase percentile set, kept
	// verbatim. Absent means unknown, never zero.
	PhasePercentiles json.RawMessage `json:"phase_percentiles,omitempty"`
}

// IntervalTransactionRecord is the bounded, chart-focused transaction
// breakdown stored with a live interval summary. Count is the number of
// attempts, Errors is a subset of Count, and TPS is the successful transaction
// rate for the interval.
type IntervalTransactionRecord struct {
	Name        string  `json:"name"`
	TPS         float64 `json:"tps"`
	Count       int64   `json:"count"`
	Errors      int64   `json:"errors"`
	AvgMs       float64 `json:"avg_ms"`
	NotTimed    int64   `json:"not_timed,omitempty"` // in Count, not in AvgMs
	SLAEligible *int64  `json:"sla_eligible,omitempty"`
	SLAMissed   *int64  `json:"sla_missed,omitempty"`
}

// sqliteDSN adds pragmas for integrity and the controller's high-read,
// single-writer shape. Foreign-key enforcement makes the declared ownership
// graph real, busy_timeout waits out brief read/write overlap, WAL lets readers
// continue while a writer commits, and synchronous=NORMAL avoids fsyncing every
// page while keeping WAL recovery semantics. Existing query parameters on the
// path are preserved and caller-provided pragmas win.
func sqliteDSN(path string) string {
	if strings.TrimSpace(path) == "" {
		return path
	}
	for _, pragma := range []struct {
		key   string
		value string
	}{
		{key: "_pragma=foreign_keys", value: "_pragma=foreign_keys(ON)"},
		{key: "_pragma=busy_timeout", value: "_pragma=busy_timeout(5000)"},
		{key: "_pragma=journal_mode", value: "_pragma=journal_mode(WAL)"},
		{key: "_pragma=synchronous", value: "_pragma=synchronous(NORMAL)"},
	} {
		if strings.Contains(path, pragma.key) {
			continue
		}
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + pragma.value
	}
	return path
}

func nullableString(value string) any {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return value
}

func nullableStringPointer(value *string) any {
	if value == nil {
		return nil
	}
	return nullableString(*value)
}

// sqliteStartBusyRetries bounds how often NewSQLiteStore starts again after
// SQLITE_BUSY. A new file's first connection switches it to WAL under an
// exclusive lock, and a concurrent start's first read can be refused with
// SQLITE_BUSY without busy_timeout applying; every step before the build is
// read-only and the build is one transaction, so starting again is safe.
// Only such a fast refusal is retried: an attempt that already waited out
// busy_timeout (another process keeps the database locked) is reported, and
// all attempts together stop at sqliteStartBusyDeadline.
const (
	sqliteStartBusyRetries  = 20
	sqliteStartFastBusy     = time.Second
	sqliteStartBusyDeadline = 10 * time.Second
)

func NewSQLiteStore(path string) (*SQLiteStore, error) {
	started := time.Now()
	var lastErr error
	for attempt := 0; attempt <= sqliteStartBusyRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
		}
		attemptStarted := time.Now()
		store, err := openSQLiteStore(path)
		if err == nil || !isSQLiteBusy(err) || time.Since(attemptStarted) >= sqliteStartFastBusy || time.Since(started) >= sqliteStartBusyDeadline {
			return store, err
		}
		lastErr = err
	}
	return nil, lastErr
}

// isSQLiteBusy reports SQLITE_BUSY (primary result code 5).
func isSQLiteBusy(err error) bool {
	var coded interface{ Code() int }
	return errors.As(err, &coded) && coded.Code()&0xff == 5
}

func openSQLiteStore(path string) (*SQLiteStore, error) {
	// A refused file is refused before the store's pragmas touch it
	// (sqlite_preflight.go).
	preflight, err := inspectSQLiteFileBeforeOpening(path)
	if err != nil {
		return nil, err
	}
	dsn := sqliteDSN(path)
	readOnlyOpen := preflight.location.readOnly || preflight.exists && preflight.readOnly
	if preflight.exists && (preflight.immutable || preflight.readOnly && (!preflight.wal || preflight.location.readOnly)) {
		readOnlyOpen = true
		// journal_mode(WAL) would have to rewrite a read-only rollback-journal
		// file (a VACUUM INTO backup kept read-only, say): open it read-only;
		// a clean WAL file in a read-only directory also immutable=1.
		if dsn, err = sqliteReadOnlyDSN(preflight.location, preflight.immutable); err != nil {
			return nil, fmt.Errorf("failed to open sqlite db: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite db: %w", err)
	}
	// Single connection: modernc.org/sqlite + WAL is serialized on one writer,
	// and a single pooled connection avoids "database is locked" contention.
	//
	// INVARIANT: with one connection, an open *sql.Rows pins it, so no store
	// method may run a SECOND query before it has closed the rows from the first
	// (the pool wait has no deadline — the goroutine would block forever waiting
	// for the connection it itself holds). Always drain/Close rows before issuing
	// a nested query: collect the row values into a slice first, then run the
	// per-row follow-up queries (see ListUsers, which reads all users before
	// calling ListUserRoleBindings for each).
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := requireSQLiteForeignKeys(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	s := newSQLStore(db, storeDialectSQLite, StoreBackendInfo{
		Type:             "sqlite",
		Driver:           "modernc.org/sqlite",
		MigrationVersion: currentSchemaVersionLabel(),
		LeaseCapability:  true,
		DSN:              path,
	})
	s.readOnlyOpen = readOnlyOpen
	if err := s.init(); err != nil {
		_ = db.Close()
		return nil, err
	}

	return s, nil
}

// ErrSQLiteForeignKeysOff refuses a SQLite database path whose pragmas turn
// foreign-key enforcement off (_pragma=foreign_keys(0), say). The schema's
// ownership graph is its foreign keys: run, project and scenario deletes rely
// on ON DELETE CASCADE and SET NULL (no manual child deletes remain), so with
// enforcement off a delete would leave orphaned rows behind.
var ErrSQLiteForeignKeysOff = errors.New("the SQLite database path turns foreign keys off (a _pragma=foreign_keys setting); APEX Load needs foreign-key enforcement: remove that setting from the database path")

// requireSQLiteForeignKeys checks, before the store reads or writes
// anything, that the connection enforces foreign keys.
func requireSQLiteForeignKeys(db *sql.DB) error {
	var enabled int
	if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&enabled); err != nil {
		return fmt.Errorf("failed to open sqlite db: read foreign_keys: %w", err)
	}
	if enabled != 1 {
		return ErrSQLiteForeignKeysOff
	}
	return nil
}

func NewPostgresStore(databaseURL string, options StoreConnectionOptions, timescaleDB bool) (*PostgresStore, error) {
	databaseURL = strings.TrimSpace(databaseURL)
	if databaseURL == "" {
		return nil, errors.New("postgres database url is required")
	}
	if err := options.validatePostgres(); err != nil {
		return nil, err
	}
	db, err := openPostgresDB(databaseURL, options)
	if err != nil {
		return nil, fmt.Errorf("failed to open postgres db: %w", err)
	}
	applyConnectionOptions(db, options)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to ping postgres db: %w", err)
	}
	s := newSQLStore(db, storeDialectPostgres, StoreBackendInfo{
		Type:               "postgres",
		Driver:             "github.com/jackc/pgx/v5/stdlib",
		MigrationVersion:   currentSchemaVersionLabel(),
		LeaseCapability:    true,
		TimescaleDBEnabled: timescaleDB,
		DSN:                databaseURL,
	})
	s.connectionOptions = options
	if err := s.initializePostgres(options.InitializationTimeout); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Scheduler lease calls get their own small pool, so a main pool held by
	// fenced writes (or anything else) cannot keep a renewal from a connection.
	// Its connections are opened within a connect timeout (leaseConnector), so
	// a dial that hangs after a failover fails while the term leaves time to
	// dial again; a pooled connection that may have gone dead with a lease
	// call given up is checked within that timeout before reuse
	// (leaseConnector.checkPooled). The main pool is left as configured. The startup check
	// below gets the longer startup bound: a slow lookup here would stop the
	// controller, not just delay a lease call.
	leaseConnector, err := postgresLeaseConnector(databaseURL, options)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to open postgres lease pool: %w", err)
	}
	leaseConns := sql.OpenDB(leaseConnector)
	leaseConns.SetMaxOpenConns(postgresLeasePoolConns)
	leaseConns.SetMaxIdleConns(postgresLeasePoolConns)
	leaseConns.SetConnMaxLifetime(options.ConnMaxLifetime)
	leaseConns.SetConnMaxIdleTime(options.ConnMaxIdleTime)
	if err := leaseConns.PingContext(withSchedulerLeaseStartupConnect(context.Background())); err != nil {
		_ = leaseConns.Close()
		_ = db.Close()
		return nil, fmt.Errorf("failed to ping postgres lease pool: %w", err)
	}
	s.db.leaseDB = &storeDB{db: leaseConns, dialect: storeDialectPostgres, localFences: s.db.localFences, leaseConnector: leaseConnector}
	// After initializePostgres returned: its session and lock are released.
	s.startOnlineSchemaBuilder()
	return &PostgresStore{SQLiteStore: s}, nil
}

// StoreConnectionOptions tunes the PostgreSQL pool and session. A zero field
// means "not configured": the pool fields then take the defaults in
// withPostgresPoolDefaults, and the two timeouts stay off.
type StoreConnectionOptions struct {
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
	// StatementTimeout and LockTimeout set PostgreSQL's statement_timeout and
	// lock_timeout on every session when positive and the DSN does not set
	// them. They are opt-in: long deletes and project locks legitimately wait.
	// Schema initialization clears both on its own session
	// (withPostgresInitializationLock).
	StatementTimeout time.Duration
	LockTimeout      time.Duration
	// DisableSessionDefaults stops the store adding application_name and
	// idle_in_transaction_session_timeout to the session, for poolers such as
	// PgBouncer or RDS Proxy that reject unknown startup parameters. The
	// opt-in timeouts above still apply when set.
	DisableSessionDefaults bool
	// InitializationTimeout bounds schema initialization at startup: waiting
	// for another controller that holds the initialization lock, and retrying
	// schema changes that time out waiting for a table lock. Zero means 10
	// minutes (APEXLOAD_DATABASE_INIT_TIMEOUT).
	InitializationTimeout time.Duration

	// envErr records variables StoreConfigFromEnv could not parse.
	// NewPostgresStore reports it, so a typo fails startup instead of
	// silently dropping the setting; SQLite ignores these options.
	envErr error
}

// applyConnectionOptions bounds the PostgreSQL pool. Before this default an
// unset APEXLOAD_DATABASE_MAX_OPEN_CONNS left the pool unbounded, so a burst
// of requests could exhaust the server's max_connections.
func applyConnectionOptions(db *sql.DB, options StoreConnectionOptions) {
	if db == nil {
		return
	}
	options = options.withPostgresPoolDefaults()
	// Open before idle: database/sql caps max idle at max open, so an explicit
	// MaxOpenConns below the idle default (say 4) still yields 4 idle, not 5.
	db.SetMaxOpenConns(options.MaxOpenConns)
	db.SetMaxIdleConns(options.MaxIdleConns)
	db.SetConnMaxIdleTime(options.ConnMaxIdleTime)
	if options.ConnMaxLifetime > 0 {
		db.SetConnMaxLifetime(options.ConnMaxLifetime)
	}
}

func newSQLStore(db *sql.DB, dialect storeDialect, info StoreBackendInfo) *SQLiteStore {
	return &SQLiteStore{
		db: &storeDB{
			db:          db,
			dialect:     dialect,
			localFences: &schedulerLeaseLocalFences{},
		},
		backend:     info,
		timescaleDB: info.TimescaleDBEnabled,
	}
}

func (s *SQLiteStore) BackendInfo() StoreBackendInfo {
	if s == nil {
		return StoreBackendInfo{}
	}
	return s.backend
}

func (s *PostgresStore) BackendInfo() StoreBackendInfo {
	if s == nil || s.SQLiteStore == nil {
		return StoreBackendInfo{}
	}
	return s.SQLiteStore.BackendInfo()
}

func (db *storeDB) initializationConnection(ctx context.Context) (*sql.Conn, error) {
	return db.db.Conn(ctx)
}

func (db *storeDB) Exec(query string, args ...any) (sql.Result, error) {
	return db.ExecContext(context.Background(), query, args...)
}

func (db *storeDB) Query(query string, args ...any) (*sql.Rows, error) {
	return db.QueryContext(context.Background(), query, args...)
}

func (db *storeDB) QueryRow(query string, args ...any) *sql.Row {
	return db.QueryRowContext(context.Background(), query, args...)
}

// ExecContext/QueryContext/QueryRowContext are the context-carrying half of the
// storeDB surface. Without them a caller that already holds a context has to
// reach through to db.db and hand-write rewriteSQL at the call site, and one
// forgotten rewrite silently ships SQLite-only SQL (`?` placeholders, DATETIME,
// integer booleans) to PostgreSQL. TestStorageQueriesGoThroughTheDialectWrapper
// keeps that bypass from reappearing.
//
// Every method also times the statement, logs it when slow and reports it to
// the query observer, as do BeginTx and storeTx.Commit/Rollback
// (query_observability.go).
func (db *storeDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return observedExecContext(ctx, db.executor(), db.dialect, rewriteSQL(query, db.dialect), args...)
}

func (db *storeDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return observedQueryContext(ctx, db.executor(), db.dialect, rewriteSQL(query, db.dialect), args...)
}

func (db *storeDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return observedQueryRowContext(ctx, db.executor(), db.dialect, rewriteSQL(query, db.dialect), args...)
}

// execNativeContext runs a statement that is already written for the store's
// dialect and must skip rewriteSQL (the PostgreSQL foreign-key DDL), while
// still timing and observing it like every other statement.
func (db *storeDB) execNativeContext(ctx context.Context, statement string, args ...any) (sql.Result, error) {
	return observedExecContext(ctx, db.executor(), db.dialect, statement, args...)
}

func (db *storeDB) Begin() (*storeTx, error) {
	return db.BeginTx(context.Background(), nil)
}

func (db *storeDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*storeTx, error) {
	if db.schemaBuild != nil {
		return db.schemaBuild.savepoint(ctx, db.dialect)
	}
	var beginner interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	} = db.db
	if db.initializationConn != nil {
		beginner = db.initializationConn
	}
	if ctx == nil {
		ctx = context.Background()
	}
	txCtx, cancel := context.WithCancel(ctx)
	tx, err := observedBeginTx(txCtx, beginner, db.dialect, opts)
	if err != nil {
		cancel()
		return nil, err
	}
	return &storeTx{
		tx:          tx,
		dialect:     db.dialect,
		readOnly:    opts != nil && opts.ReadOnly,
		localFences: db.localFences,
		cancel:      cancel,
	}, nil
}

// ensureSlotAware declares apexload.slot_aware = '1' transaction-locally on
// PostgreSQL before the first mutating statement touching a slot-guarded table.
// PostgreSQL triggers read current_setting('apexload.slot_aware', true) to
// reject pre-WP2.1 builds that do not honor multi-controller slot ownership.
func (tx *storeTx) ensureSlotAware(ctx context.Context, query string) error {
	if tx == nil || tx.dialect != storeDialectPostgres || tx.readOnly || tx.slotAwareDeclared {
		return nil
	}
	if !statementTouchesSlotGuardedTable(query) {
		return nil
	}
	if _, err := observedExecContext(tx.statementContext(ctx), tx.tx, tx.dialect, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
		return err
	}
	tx.slotAwareDeclared = true
	return nil
}

func statementTouchesSlotGuardedTable(query string) bool {
	cleaned := sqlCodeOnly(query)
	return postgresDMLStatement.MatchString(cleaned) && postgresSlotGuardedTables.MatchString(cleaned)
}

// statementHasReturning reports whether query carries a top-level RETURNING
// clause so read-write transactions running INSERT/UPDATE/DELETE ... RETURNING
// via QueryContext/QueryRowContext also declare slot awareness first.
func statementHasReturning(query string) bool {
	return postgresReturningClause.MatchString(sqlCodeOnly(query))
}

func statementIsRollbackToSavepoint(query string) bool {
	return postgresRollbackToSavepoint.MatchString(sqlCodeOnly(query))
}

func (db *storeDB) Close() error {
	err := db.db.Close()
	if db.leaseDB != nil {
		err = errors.Join(err, db.leaseDB.Close())
	}
	return err
}

func (db *storeDB) Ping() error {
	return db.db.Ping()
}

// The context-free storeTx methods use context.Background(), exactly as
// (*sql.Tx).Exec/Query/QueryRow do.
func (tx *storeTx) Exec(query string, args ...any) (sql.Result, error) {
	return tx.ExecContext(context.Background(), query, args...)
}

func (tx *storeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := tx.ensureSlotAware(ctx, query); err != nil {
		return nil, tx.leaseDeadlineError(err)
	}
	if tx.dialect == storeDialectPostgres && !tx.readOnly && statementIsRollbackToSavepoint(query) {
		// ROLLBACK TO SAVEPOINT undoes any transaction-local set_config calls
		// made inside the savepoint, so force the next slot-guarded write to
		// re-declare apexload.slot_aware = '1'.
		tx.slotAwareDeclared = false
	}
	result, err := observedExecContext(tx.statementContext(ctx), tx.tx, tx.dialect, rewriteSQL(query, tx.dialect), args...)
	return result, tx.leaseDeadlineError(err)
}

func (tx *storeTx) Query(query string, args ...any) (*sql.Rows, error) {
	return tx.QueryContext(context.Background(), query, args...)
}

func (tx *storeTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if tx.dialect == storeDialectPostgres && !tx.readOnly && !tx.slotAwareDeclared && statementHasReturning(query) {
		if err := tx.ensureSlotAware(ctx, query); err != nil {
			return nil, tx.leaseDeadlineError(err)
		}
	}
	rows, err := observedQueryContext(tx.statementContext(ctx), tx.tx, tx.dialect, rewriteSQL(query, tx.dialect), args...)
	return rows, tx.leaseDeadlineError(err)
}

func (tx *storeTx) QueryRow(query string, args ...any) *sql.Row {
	return tx.QueryRowContext(context.Background(), query, args...)
}

func (tx *storeTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if tx.dialect == storeDialectPostgres && !tx.readOnly && !tx.slotAwareDeclared && statementHasReturning(query) {
		if err := tx.ensureSlotAware(ctx, query); err != nil {
			failedCtx, cancel := context.WithCancelCause(tx.statementContext(ctx))
			cancel(err)
			return observedQueryRowContext(failedCtx, tx.tx, tx.dialect, rewriteSQL(query, tx.dialect), args...)
		}
	}
	return observedQueryRowContext(tx.statementContext(ctx), tx.tx, tx.dialect, rewriteSQL(query, tx.dialect), args...)
}

// Commit refuses a fenced transaction whose writer's local lease deadline has
// passed: it rolls it back and returns ErrSchedulerLeaseLocalDeadline, so a
// deposed writer never sends a COMMIT after its own lease has ended. A COMMIT
// sent before the deadline is not cancelled when the deadline passes while
// it is in flight, so its reported outcome is the database's. The rollback is
// disarmed first and the deadline checked after, so no COMMIT leaves once the
// deadline has passed.
func (tx *storeTx) Commit() error {
	defer tx.releaseLeaseFence()
	disarmed := tx.disarmLeaseRollback()
	if !disarmed || tx.leaseDeadlinePassed() {
		_ = observedTxEnd(tx, tx.tx.Rollback, QueryOperationRollback, "ROLLBACK")
		return ErrSchedulerLeaseLocalDeadline
	}
	// A COMMIT that was sent reports the database's outcome as it is, never
	// relabelled: it may be ambiguous, and only the refusal above is known
	// to have rolled back.
	return observedTxEnd(tx, tx.tx.Commit, QueryOperationCommit, "COMMIT")
}

func (tx *storeTx) Rollback() error {
	defer tx.releaseLeaseFence()
	return observedTxEnd(tx, tx.tx.Rollback, QueryOperationRollback, "ROLLBACK")
}

var (
	insertOrIgnorePrefix = regexp.MustCompile(`(?is)^(\s*)INSERT\s+OR\s+IGNORE\s+INTO\s+`)
	inlineReferences     = regexp.MustCompile(`(?i)\s+REFERENCES\s+[a-zA-Z_][a-zA-Z0-9_]*\s*\([^)]*\)(?:\s+ON\s+DELETE\s+(?:CASCADE|SET\s+NULL|RESTRICT|NO\s+ACTION))?`)
	trailingCreateComma  = regexp.MustCompile(`,\s*\)`)
	// postgresSQLRewrites translates SQLite SQL into Postgres SQL by SUBSTRING
	// match: every entry is pinned to one column name written one exact way.
	// New boolean DDL uses explicit dialect constructors. This compatibility
	// path still supports older callers and queries: a boolean column that
	// deviates from a pattern here (extra NOT NULL, a different default, a new
	// name) silently stays INTEGER on Postgres while Go binds a real bool — a
	// runtime-only break no SQLite test can see. Three guards keep the list
	// self-policing against the live schema and the live SQL; extend the matching
	// one whenever you add an entry:
	//   - TestPostgresSchemaBooleanColumnsRewriteToBoolean (factory_test.go):
	//     DDL column types + COALESCE(bool_col, 0|1) reads.
	//   - TestPostgresBooleanColumnPredicatesAreDialectSafe
	//     (postgres_boolean_predicate_test.go): `bool_col = 0|1` DML predicates,
	//     including the bare `AND bool_col = 1` fragments this package appends to
	//     base queries. It does NOT cover positional integer literals inside
	//     INSERT ... VALUES (...), which are equally fatal on Postgres — bind
	//     those with s.boolValue rather than writing 0/1 into the literal.
	//   - TestPostgresRewrittenSchemaIsWellFormed
	//     (postgres_schema_wellformed_test.go): the rewritten DDL still parses.
	postgresSQLRewrites = []struct {
		pattern     *regexp.Regexp
		replacement string
	}{
		{regexp.MustCompile(`(?i)\bDATETIME\b`), "TIMESTAMPTZ"},
		{regexp.MustCompile(`(?i)\bshakeout_enabled\s+INTEGER\s+DEFAULT\s+0\b`), "shakeout_enabled BOOLEAN DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\bauto_promote_on_heal\s+INTEGER\s+DEFAULT\s+0\b`), "auto_promote_on_heal BOOLEAN DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\bresource_baseline_enabled\s+INTEGER\s+DEFAULT\s+0\b`), "resource_baseline_enabled BOOLEAN DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\benabled\s+INTEGER\s+DEFAULT\s+1\b`), "enabled BOOLEAN DEFAULT TRUE"},
		{regexp.MustCompile(`(?i)\bbaseline_pinned\s+INTEGER\s+DEFAULT\s+0\b`), "baseline_pinned BOOLEAN DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\bbase_missing\s+INTEGER\s+NOT\s+NULL\s+DEFAULT\s+0\b`), "base_missing BOOLEAN NOT NULL DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\bactive\s+INTEGER\s+NOT\s+NULL\s+DEFAULT\s+1\b`), "active BOOLEAN NOT NULL DEFAULT TRUE"},
		// run_monitor_jobs' promoted payload flags (WP5.6), always bound as Go bools.
		{regexp.MustCompile(`(?i)\bhas_provider_cursor\s+INTEGER\s+NOT\s+NULL\s+DEFAULT\s+0\b`), "has_provider_cursor BOOLEAN NOT NULL DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\bretired_continuations_pending\s+INTEGER\s+NOT\s+NULL\s+DEFAULT\s+0\b`), "retired_continuations_pending BOOLEAN NOT NULL DEFAULT FALSE"},
		// tests.scenario_auto_assigned (scripts-only run scenarios), bound as a Go bool.
		{regexp.MustCompile(`(?i)\bscenario_auto_assigned\s+INTEGER\s+NOT\s+NULL\s+DEFAULT\s+0\b`), "scenario_auto_assigned BOOLEAN NOT NULL DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)shakeout_enabled\s*,\s*0\s*\)`), "COALESCE(${1}shakeout_enabled, FALSE)"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)resource_baseline_enabled\s*,\s*0\s*\)`), "COALESCE(${1}resource_baseline_enabled, FALSE)"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)auto_promote_on_heal\s*,\s*0\s*\)`), "COALESCE(${1}auto_promote_on_heal, FALSE)"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)enabled\s*,\s*1\s*\)`), "COALESCE(${1}enabled, TRUE)"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)baseline_pinned\s*,\s*0\s*\)`), "COALESCE(${1}baseline_pinned, FALSE)"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)base_missing\s*,\s*0\s*\)`), "COALESCE(${1}base_missing, FALSE)"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)scenario_auto_assigned\s*,\s*0\s*\)`), "COALESCE(${1}scenario_auto_assigned, FALSE)"},
		// scheduler_leases.slot_aware (migration 105), bound as a Go bool.
		{regexp.MustCompile(`(?i)\bslot_aware\s+INTEGER\s+NOT\s+NULL\s+DEFAULT\s+0\b`), "slot_aware BOOLEAN NOT NULL DEFAULT FALSE"},
		{regexp.MustCompile(`(?i)\bCOALESCE\s*\(\s*((?:[a-z_][a-z0-9_]*\s*\.\s*)?)slot_aware\s*,\s*0\s*\)`), "COALESCE(${1}slot_aware, FALSE)"},
		{regexp.MustCompile(`(?i)\bactive\s*=\s*1\b`), "active = TRUE"},
	}
	postgresReturningClause     = regexp.MustCompile(`(?i)\bRETURNING\b`)
	postgresRollbackToSavepoint = regexp.MustCompile(`(?i)^\s*ROLLBACK\s+(?:TRANSACTION\s+|WORK\s+)?TO\b`)
	postgresDMLStatement        = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE)\b`)
	postgresSlotGuardedTables   = regexp.MustCompile(`(?i)\b(tests|scheduler_leases|projects|capacity_reservations|replay_session_leases|test_quota_reservations|fleet_pools|execution_targets|provisioning_requests|capacity_instance_intents|controller_scale_state|live_tables)\b`)
	// postgresDDLIntegerType widens every remaining DDL INTEGER to BIGINT. SQLite
	// INTEGER is a 64-bit type, so the schema freely stores int64 values in it
	// (duration_ns, cumulative_pause_ns, byte sizes, unix-ms stamps, lease
	// generations); a literal Postgres INTEGER is int4 and rejects anything past
	// 2^31-1, which made every test longer than ~2.1s unsavable. It runs after
	// postgresSQLRewrites so the BOOLEAN entries above claim their columns first,
	// and only on DDL: DML casts such as CAST(value AS INTEGER) are unchanged.
	postgresDDLIntegerType = regexp.MustCompile(`(?i)\bINTEGER\b`)
	// postgresDDLRealType widens every DDL REAL to DOUBLE PRECISION (WP3.6).
	// SQLite REAL is an 8-byte IEEE float; a literal PostgreSQL real is
	// float4 (about 7 significant digits), so 123456.789 would read back as
	// 123456.79. Like the INTEGER widening it runs only on DDL code segments:
	// quoted identifiers, string literals and comments are never touched, and
	// the word boundary leaves identifiers such as real_time alone (an
	// underscore is a word character).
	postgresDDLRealType = regexp.MustCompile(`(?i)\bREAL\b`)
	// postgresTableDDLStatement recognises the statements the DDL-only
	// rewrites apply to: CREATE or ALTER TABLE with any whitespace (newlines,
	// tabs) between the words and an optional GLOBAL/LOCAL and
	// TEMP/TEMPORARY/UNLOGGED modifier. Word boundaries keep identifiers such
	// as alter_table_log from counting.
	postgresTableDDLStatement = regexp.MustCompile(`(?i)\b(?:CREATE|ALTER)\s+(?:(?:GLOBAL|LOCAL)\s+)?(?:(?:TEMP|TEMPORARY|UNLOGGED)\s+)?TABLE\b`)
)

func rewriteSQL(query string, dialect storeDialect) string {
	if dialect != storeDialectPostgres {
		return query
	}
	return postgresRewriteCache.rewrite(query, rewritePostgresSQL)
}

// rewritePostgresSQL is the uncached SQLite-to-PostgreSQL translation. Call
// rewriteSQL instead; it memoises this function's output
// (sql_rewrite_cache.go).
func rewritePostgresSQL(query string) string {
	rewritten := query
	insertOrIgnore := insertOrIgnorePrefix.MatchString(rewritten)
	if insertOrIgnore {
		rewritten = insertOrIgnorePrefix.ReplaceAllString(rewritten, "${1}INSERT INTO ")
	}
	ddl := false
	rewriteSQLCodeSegments(rewritten, func(code string) string {
		ddl = ddl || postgresTableDDLStatement.MatchString(code)
		return code
	})
	rewritten = rewriteSQLCodeSegments(rewritten, func(code string) string {
		if ddl {
			code = stripPostgresForeignKeyReferences(code)
		}
		for _, rewrite := range postgresSQLRewrites {
			code = rewrite.pattern.ReplaceAllString(code, rewrite.replacement)
		}
		if ddl {
			code = postgresDDLIntegerType.ReplaceAllString(code, "BIGINT")
			code = postgresDDLRealType.ReplaceAllString(code, "DOUBLE PRECISION")
		}
		return code
	})
	if insertOrIgnore {
		rewritten = appendPostgresOnConflict(rewritten)
	}
	return rewriteQuestionPlaceholders(rewritten)
}

func appendPostgresOnConflict(query string) string {
	trimmed := strings.TrimRightFunc(query, unicode.IsSpace)
	trailing := query[len(trimmed):]
	if strings.HasSuffix(trimmed, ";") {
		return strings.TrimSuffix(trimmed, ";") + " ON CONFLICT DO NOTHING;" + trailing
	}
	return trimmed + " ON CONFLICT DO NOTHING" + trailing
}

// rewriteSQLCodeSegments applies transform only to executable SQL. Quoted
// values/identifiers, line and block comments, and PostgreSQL dollar-quoted
// bodies are copied byte-for-byte so dialect translation cannot corrupt user
// values or procedural bodies that happen to contain schema-like text.
func rewriteSQLCodeSegments(query string, transform func(string) string) string {
	var output strings.Builder
	output.Grow(len(query) + 16)
	codeStart := 0
	flushCode := func(end int) {
		if end > codeStart {
			output.WriteString(transform(query[codeStart:end]))
		}
	}
	for index := 0; index < len(query); {
		start := index
		var end int
		switch {
		case query[index] == '\'' || query[index] == '"':
			quote := query[index]
			index++
			for index < len(query) {
				if query[index] != quote {
					index++
					continue
				}
				index++
				if index < len(query) && query[index] == quote {
					index++
					continue
				}
				break
			}
			end = index
		case index+1 < len(query) && query[index:index+2] == "--":
			if newline := strings.IndexByte(query[index:], '\n'); newline >= 0 {
				end = index + newline + 1
			} else {
				end = len(query)
			}
			index = end
		case index+1 < len(query) && query[index:index+2] == "/*":
			index += 2
			depth := 1
			for index < len(query) && depth > 0 {
				switch {
				case index+1 < len(query) && query[index:index+2] == "/*":
					depth++
					index += 2
				case index+1 < len(query) && query[index:index+2] == "*/":
					depth--
					index += 2
				default:
					index++
				}
			}
			end = index
		case query[index] == '$':
			tagEnd := index + 1
			for tagEnd < len(query) && ((query[tagEnd] >= 'a' && query[tagEnd] <= 'z') || (query[tagEnd] >= 'A' && query[tagEnd] <= 'Z') || (query[tagEnd] >= '0' && query[tagEnd] <= '9') || query[tagEnd] == '_') {
				tagEnd++
			}
			if tagEnd >= len(query) || query[tagEnd] != '$' {
				index++
				continue
			}
			tag := query[index : tagEnd+1]
			bodyEnd := strings.Index(query[tagEnd+1:], tag)
			if bodyEnd < 0 {
				index++
				continue
			}
			end = tagEnd + 1 + bodyEnd + len(tag)
			index = end
		default:
			index++
			continue
		}
		flushCode(start)
		output.WriteString(query[start:end])
		codeStart = end
	}
	flushCode(len(query))
	return output.String()
}

func stripPostgresForeignKeyReferences(query string) string {
	lines := strings.Split(query, "\n")
	filtered := lines[:0]
	for _, line := range lines {
		if strings.Contains(strings.ToUpper(line), "FOREIGN KEY") {
			continue
		}
		filtered = append(filtered, inlineReferences.ReplaceAllString(line, ""))
	}
	query = strings.Join(filtered, "\n")
	for trailingCreateComma.MatchString(query) {
		query = trailingCreateComma.ReplaceAllString(query, ")")
	}
	return query
}

func rewriteQuestionPlaceholders(query string) string {
	placeholder := 1
	return rewriteSQLCodeSegments(query, func(code string) string {
		var builder strings.Builder
		builder.Grow(len(code) + 8)
		for index := 0; index < len(code); index++ {
			if code[index] != '?' {
				builder.WriteByte(code[index])
				continue
			}
			builder.WriteByte('$')
			builder.WriteString(strconv.Itoa(placeholder))
			placeholder++
		}
		return builder.String()
	})
}

// timescaleHypertable describes a table to convert into a TimescaleDB hypertable
// and the time column it is partitioned by.
type timescaleHypertable struct {
	table      string
	timeColumn string
}

// timescaleHypertables is the set of tables converted when TimescaleDB is enabled.
//
// Only test_interval_summaries is wired today: it has no unique/primary-key
// constraints, so it can be converted cleanly. usage_accounting_snapshots
// (PRIMARY KEY id) and archive-resident resource samples require a composite key
// that includes the partition column before they can be converted; they are left
// as documented, gated extensions (see docs/ENTERPRISE_PLATFORM_RUNBOOK.md).
var timescaleHypertables = []timescaleHypertable{
	{table: "test_interval_summaries", timeColumn: "timestamp"},
}

// timescaleSetupStatements returns the (Postgres-only) statements that enable the
// TimescaleDB extension and convert the configured tables into hypertables. It is
// pure and side-effect free so the SQL contract can be unit-tested without a live
// TimescaleDB instance.

// applyTimescaleDB enables TimescaleDB hypertables when the operator has opted in
// (APEXLOAD_TIMESCALEDB=true) and the backend is PostgreSQL. It is a no-op for
// SQLite and whenever TimescaleDB is disabled, which is the default.

func normalizeProjectID(projectID string) string {
	if projectID == "" {
		return DefaultProjectID
	}
	return projectID
}

func normalizeDomainID(domainID string) string {
	if domainID == "" {
		return DefaultDomainID
	}
	return domainID
}

func normalizeRepositoryID(repositoryID string) string {
	if repositoryID == "" {
		return DefaultApplicationRepositoryID
	}
	return repositoryID
}

func normalizeRepositoryCategoryID(categoryID string) string {
	if categoryID == "" {
		return DefaultRepositoryCategoryID
	}
	return categoryID
}

func normalizeApplicationID(applicationID string) string {
	if applicationID == "" {
		return LegacyApplicationID
	}
	return applicationID
}

func normalizeReleaseID(releaseID string) string {
	if releaseID == "" {
		return LegacyReleaseID
	}
	return releaseID
}

type scanner interface {
	Scan(dest ...any) error
}

func normalizeTelemetrySchemaVersion(version string, fallback string) string {
	if strings.TrimSpace(version) == "" {
		return fallback
	}
	return version
}

type userScanner interface {
	Scan(dest ...any) error
}

func boolToSQLite(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *SQLiteStore) boolValue(value bool) any {
	if s != nil && s.db != nil && s.db.dialect == storeDialectPostgres {
		return value
	}
	return boolToSQLite(value)
}

func sqlBool(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case int32:
		return typed != 0
	case []byte:
		return sqlBool(string(typed))
	case string:
		normalized := strings.TrimSpace(strings.ToLower(typed))
		return normalized == "1" || normalized == "t" || normalized == "true" || normalized == "yes" || normalized == "on"
	default:
		return false
	}
}

// DatabasePoolStats summarizes live connection-pool usage for the primary
// database handle and, on PostgreSQL, the reserved execution-lease pool.
type DatabasePoolStats struct {
	PrimaryOpen         int
	PrimaryInUse        int
	PrimaryIdle         int
	PrimaryMaxOpen      int
	PrimaryWaitCount    int64
	PrimaryWaitDuration time.Duration
	HasLeasePool        bool
	LeaseOpen           int
	LeaseInUse          int
	LeaseIdle           int
	LeaseMaxOpen        int
	LeaseWaitCount      int64
	LeaseWaitDuration   time.Duration
}

// DatabasePoolStats returns the current connection-pool statistics for the store.
func (s *SQLiteStore) DatabasePoolStats() DatabasePoolStats {
	if s == nil || s.db == nil || s.db.db == nil {
		return DatabasePoolStats{}
	}
	primary := s.db.db.Stats()
	out := DatabasePoolStats{
		PrimaryOpen:         primary.OpenConnections,
		PrimaryInUse:        primary.InUse,
		PrimaryIdle:         primary.Idle,
		PrimaryMaxOpen:      primary.MaxOpenConnections,
		PrimaryWaitCount:    primary.WaitCount,
		PrimaryWaitDuration: primary.WaitDuration,
	}
	if s.db.leaseDB != nil && s.db.leaseDB.db != nil {
		lease := s.db.leaseDB.db.Stats()
		out.HasLeasePool = true
		out.LeaseOpen = lease.OpenConnections
		out.LeaseInUse = lease.InUse
		out.LeaseIdle = lease.Idle
		out.LeaseMaxOpen = lease.MaxOpenConnections
		out.LeaseWaitCount = lease.WaitCount
		out.LeaseWaitDuration = lease.WaitDuration
	}
	return out
}

func (s *SQLiteStore) Close() error {
	s.onlineSchema.close()
	s.historyFinishers.close()
	return s.db.Close()
}
