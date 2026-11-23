package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// unreachablePostgresURL never connects: openPostgresDB and the pool settings
// only parse the DSN, and nothing here pings.
const unreachablePostgresURL = "postgres://apexload@127.0.0.1:1/apexload?sslmode=disable&connect_timeout=1"

func TestPostgresPoolDefaultsApplyWhenUnset(t *testing.T) {
	for _, name := range []string{
		"APEXLOAD_DATABASE_MAX_OPEN_CONNS",
		"APEXLOAD_DATABASE_MAX_IDLE_CONNS",
		"APEXLOAD_DATABASE_CONN_MAX_LIFETIME",
		"APEXLOAD_DATABASE_CONN_MAX_IDLE_TIME",
		"APEXLOAD_DATABASE_STATEMENT_TIMEOUT",
		"APEXLOAD_DATABASE_LOCK_TIMEOUT",
		"APEXLOAD_DATABASE_SESSION_DEFAULTS",
	} {
		t.Setenv(name, "")
	}
	options := StoreConfigFromEnv().Connections
	if options != (StoreConnectionOptions{}) {
		t.Fatalf("unset environment produced connection options %+v, want zero", options)
	}
	resolved := options.withPostgresPoolDefaults()
	want := StoreConnectionOptions{MaxOpenConns: 20, MaxIdleConns: 5, ConnMaxIdleTime: 5 * time.Minute}
	if resolved != want {
		t.Fatalf("defaults = %+v, want %+v", resolved, want)
	}

	db, err := openPostgresDB(unreachablePostgresURL, options)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyConnectionOptions(db, options)
	if got := db.Stats().MaxOpenConnections; got != 20 {
		t.Fatalf("MaxOpenConnections = %d, want the default 20 (0 means unbounded)", got)
	}
}

func TestPostgresPoolSettingsHonourEnvironment(t *testing.T) {
	t.Setenv("APEXLOAD_DATABASE_MAX_OPEN_CONNS", "4")
	t.Setenv("APEXLOAD_DATABASE_MAX_IDLE_CONNS", "3")
	t.Setenv("APEXLOAD_DATABASE_CONN_MAX_LIFETIME", "30m")
	t.Setenv("APEXLOAD_DATABASE_CONN_MAX_IDLE_TIME", "90s")
	t.Setenv("APEXLOAD_DATABASE_STATEMENT_TIMEOUT", "2m")
	t.Setenv("APEXLOAD_DATABASE_LOCK_TIMEOUT", "1500ms")
	t.Setenv("APEXLOAD_DATABASE_SESSION_DEFAULTS", "")
	options := StoreConfigFromEnv().Connections
	want := StoreConnectionOptions{
		MaxOpenConns:     4,
		MaxIdleConns:     3,
		ConnMaxLifetime:  30 * time.Minute,
		ConnMaxIdleTime:  90 * time.Second,
		StatementTimeout: 2 * time.Minute,
		LockTimeout:      1500 * time.Millisecond,
	}
	if options != want {
		t.Fatalf("options = %+v, want %+v", options, want)
	}
	if resolved := options.withPostgresPoolDefaults(); resolved != want {
		t.Fatalf("explicit options were replaced by defaults: %+v", resolved)
	}

	db, err := openPostgresDB(unreachablePostgresURL, options)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyConnectionOptions(db, options)
	if got := db.Stats().MaxOpenConnections; got != 4 {
		t.Fatalf("MaxOpenConnections = %d, want 4", got)
	}
}

func TestPostgresSessionDefaultsRespectConnectionString(t *testing.T) {
	// pgx folds these libpq variables into RuntimeParams; keep the host's
	// environment out of the expected maps.
	for _, name := range []string{"PGAPPNAME", "PGOPTIONS", "PGTZ", "PGSERVICE", "PGSERVICEFILE"} {
		t.Setenv(name, "")
	}
	defaults := map[string]string{
		"application_name":                    "apexload-controller",
		"idle_in_transaction_session_timeout": "10min",
	}
	with := func(extra map[string]string) map[string]string {
		params := map[string]string{}
		for key, value := range defaults {
			params[key] = value
		}
		for key, value := range extra {
			if value == "" {
				delete(params, key)
				continue
			}
			params[key] = value
		}
		return params
	}
	for _, tc := range []struct {
		name    string
		dsn     string
		options StoreConnectionOptions
		want    map[string]string
	}{
		{"url defaults", unreachablePostgresURL, StoreConnectionOptions{}, defaults},
		{"keyword defaults", "host=127.0.0.1 port=1 user=apexload dbname=apexload sslmode=disable", StoreConnectionOptions{}, defaults},
		{
			"url search_path survives",
			unreachablePostgresURL + "&search_path=apexload_test_schema",
			StoreConnectionOptions{},
			with(map[string]string{"search_path": "apexload_test_schema"}),
		},
		{
			"url overrides win",
			unreachablePostgresURL + "&application_name=custom&idle_in_transaction_session_timeout=0",
			StoreConnectionOptions{},
			map[string]string{"application_name": "custom", "idle_in_transaction_session_timeout": "0"},
		},
		{
			"keyword overrides win",
			"host=127.0.0.1 port=1 user=apexload dbname=apexload application_name='operator app' search_path=s1",
			StoreConnectionOptions{},
			map[string]string{"application_name": "operator app", "idle_in_transaction_session_timeout": "10min", "search_path": "s1"},
		},
		{
			"mixed-case parameter name counts as set",
			unreachablePostgresURL + "&Application_Name=custom",
			StoreConnectionOptions{},
			map[string]string{"Application_Name": "custom", "idle_in_transaction_session_timeout": "10min"},
		},
		{
			"libpq options parameter counts as set",
			"host=127.0.0.1 port=1 user=apexload dbname=apexload options='-c idle-in-transaction-session-timeout=0 --statement_timeout=5s -clock_timeout=1s'",
			StoreConnectionOptions{StatementTimeout: time.Minute, LockTimeout: time.Minute},
			map[string]string{
				"application_name": "apexload-controller",
				"options":          "-c idle-in-transaction-session-timeout=0 --statement_timeout=5s -clock_timeout=1s",
			},
		},
		{
			"opt-in timeouts",
			unreachablePostgresURL,
			StoreConnectionOptions{StatementTimeout: 90 * time.Second, LockTimeout: 1500 * time.Microsecond},
			with(map[string]string{"statement_timeout": "90000", "lock_timeout": "2"}),
		},
		{
			"dsn timeout beats opt-in",
			unreachablePostgresURL + "&statement_timeout=0",
			StoreConnectionOptions{StatementTimeout: time.Minute},
			with(map[string]string{"statement_timeout": "0"}),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := postgresConnConfig(tc.dsn, tc.options)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(config.RuntimeParams, tc.want) {
				t.Fatalf("runtime params = %v, want %v", config.RuntimeParams, tc.want)
			}
		})
	}

	t.Run("PGAPPNAME counts as set", func(t *testing.T) {
		t.Setenv("PGAPPNAME", "from-environment")
		config, err := postgresConnConfig(unreachablePostgresURL, StoreConnectionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := config.RuntimeParams["application_name"]; got != "from-environment" {
			t.Fatalf("application_name = %q, want the PGAPPNAME value", got)
		}
	})
}

func TestPostgresMillisecondsSetting(t *testing.T) {
	for _, tc := range []struct {
		in   time.Duration
		want string
	}{
		{time.Nanosecond, "1"},
		{time.Millisecond, "1"},
		{1500 * time.Microsecond, "2"},
		{2 * time.Second, "2000"},
		{10 * time.Minute, "600000"},
	} {
		if got := postgresMillisecondsSetting(tc.in); got != tc.want {
			t.Errorf("postgresMillisecondsSetting(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestPostgresPoolIdleDefaultsTakeEffect checks the idle bound and idle
// timeout on a real *sql.DB. applyConnectionOptions only configures
// database/sql, so a SQLite handle shows the same pool behaviour without a
// PostgreSQL server.
func TestPostgresPoolIdleDefaultsTakeEffect(t *testing.T) {
	open := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(t.TempDir(), "pool.db")))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	holdAndRelease := func(t *testing.T, db *sql.DB, count int) {
		t.Helper()
		ctx := context.Background()
		conns := make([]*sql.Conn, 0, count)
		for index := 0; index < count; index++ {
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			conns = append(conns, conn)
		}
		for _, conn := range conns {
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("at most five idle by default", func(t *testing.T) {
		db := open(t)
		applyConnectionOptions(db, StoreConnectionOptions{})
		holdAndRelease(t, db, 8)
		stats := db.Stats()
		if stats.Idle != 5 || stats.MaxIdleClosed != 3 {
			t.Fatalf("after releasing 8 connections: idle = %d, closed for the idle bound = %d; want 5 and 3", stats.Idle, stats.MaxIdleClosed)
		}
	})

	t.Run("five-minute idle time by default", func(t *testing.T) {
		// database/sql exposes no getter and five minutes is too long to wait,
		// so read the configured value; the subtest below proves the setting is
		// enforced.
		db := open(t)
		applyConnectionOptions(db, StoreConnectionOptions{})
		field := reflect.ValueOf(db).Elem().FieldByName("maxIdleTime")
		if !field.IsValid() || field.Kind() != reflect.Int64 {
			t.Fatalf("database/sql.DB has no int64 maxIdleTime field any more; rewrite this check")
		}
		if got := time.Duration(field.Int()); got != 5*time.Minute {
			t.Fatalf("configured idle time = %v, want 5m", got)
		}
	})

	t.Run("idle time closes idle connections", func(t *testing.T) {
		db := open(t)
		applyConnectionOptions(db, StoreConnectionOptions{ConnMaxIdleTime: 20 * time.Millisecond})
		holdAndRelease(t, db, 3)
		// The database/sql cleaner runs at most once a second.
		deadline := time.Now().Add(5 * time.Second)
		for db.Stats().MaxIdleTimeClosed == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("no idle connection was closed for exceeding the idle time: %+v", db.Stats())
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}

func TestPostgresTimeoutsAreValidated(t *testing.T) {
	resetEnv := func(t *testing.T) {
		for _, name := range []string{"APEXLOAD_DATABASE_STATEMENT_TIMEOUT", "APEXLOAD_DATABASE_LOCK_TIMEOUT", "APEXLOAD_DATABASE_SESSION_DEFAULTS"} {
			t.Setenv(name, "")
		}
	}
	for _, name := range []string{"APEXLOAD_DATABASE_STATEMENT_TIMEOUT", "APEXLOAD_DATABASE_LOCK_TIMEOUT"} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				raw     string
				wantErr string
			}{
				{"30", "not a duration with a unit"},
				{"soon", "not a duration with a unit"},
				{"-5s", "must not be negative"},
				{"720h", "exceeds PostgreSQL's limit"},
				{"2147483648ms", "exceeds PostgreSQL's limit"},
				{"2147483647ms", ""},
				{"0", ""},
				{"30s", ""},
			} {
				resetEnv(t)
				t.Setenv(name, tc.raw)
				options := StoreConfigFromEnv().Connections
				err := options.validatePostgres()
				if tc.wantErr == "" {
					if err != nil {
						t.Fatalf("%s=%q: unexpected error %v", name, tc.raw, err)
					}
					continue
				}
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), name) {
					t.Fatalf("%s=%q: error = %v, want one naming the variable and containing %q", name, tc.raw, err, tc.wantErr)
				}
				// The store refuses to start before it tries to connect.
				if store, err := NewPostgresStore(unreachablePostgresURL, options, false); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					if store != nil {
						_ = store.Close()
					}
					t.Fatalf("%s=%q: NewPostgresStore error = %v, want %q", name, tc.raw, err, tc.wantErr)
				}
			}
		})
	}

	// Options built in code get the same range check.
	for _, options := range []StoreConnectionOptions{
		{StatementTimeout: 720 * time.Hour},
		{LockTimeout: 720 * time.Hour},
		{LockTimeout: postgresMaxTimeoutMilliseconds*time.Millisecond + time.Microsecond},
		{StatementTimeout: -time.Second},
	} {
		if _, err := NewPostgresStore(unreachablePostgresURL, options, false); err == nil || strings.Contains(err.Error(), "ping") {
			t.Fatalf("NewPostgresStore(%+v) error = %v, want a validation error before connecting", options, err)
		}
	}
	if err := (StoreConnectionOptions{StatementTimeout: postgresMaxTimeoutMilliseconds * time.Millisecond, LockTimeout: time.Nanosecond}).validatePostgres(); err != nil {
		t.Fatalf("limit values rejected: %v", err)
	}
}

func TestPostgresSessionDefaultsSwitch(t *testing.T) {
	for _, name := range []string{"PGAPPNAME", "PGOPTIONS", "PGTZ", "PGSERVICE", "PGSERVICEFILE", "APEXLOAD_DATABASE_STATEMENT_TIMEOUT", "APEXLOAD_DATABASE_LOCK_TIMEOUT"} {
		t.Setenv(name, "")
	}
	for _, tc := range []struct {
		raw      string
		disabled bool
		wantErr  bool
	}{
		{"", false, false},
		{"on", false, false},
		{"TRUE", false, false},
		{"1", false, false},
		{"off", true, false},
		{" False ", true, false},
		{"0", true, false},
		{"no", true, false},
		{"sometimes", false, true},
	} {
		t.Setenv("APEXLOAD_DATABASE_SESSION_DEFAULTS", tc.raw)
		options := StoreConfigFromEnv().Connections
		if options.DisableSessionDefaults != tc.disabled {
			t.Errorf("APEXLOAD_DATABASE_SESSION_DEFAULTS=%q: disabled = %v, want %v", tc.raw, options.DisableSessionDefaults, tc.disabled)
		}
		if err := options.validatePostgres(); (err != nil) != tc.wantErr {
			t.Errorf("APEXLOAD_DATABASE_SESSION_DEFAULTS=%q: validation error = %v, want error %v", tc.raw, err, tc.wantErr)
		}
	}

	config, err := postgresConnConfig(unreachablePostgresURL+"&search_path=s1", StoreConnectionOptions{DisableSessionDefaults: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"search_path": "s1"}; !reflect.DeepEqual(config.RuntimeParams, want) {
		t.Fatalf("defaults off: runtime params = %v, want %v", config.RuntimeParams, want)
	}
	config, err = postgresConnConfig(unreachablePostgresURL, StoreConnectionOptions{DisableSessionDefaults: true, StatementTimeout: time.Minute, LockTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"statement_timeout": "60000", "lock_timeout": "1000"}; !reflect.DeepEqual(config.RuntimeParams, want) {
		t.Fatalf("defaults off with opt-in timeouts: runtime params = %v, want %v", config.RuntimeParams, want)
	}
}

func TestOpenPostgresDBRejectsMalformedDSN(t *testing.T) {
	if db, err := openPostgresDB("postgres://apexload@127.0.0.1:notaport/apexload", StoreConnectionOptions{}); err == nil {
		_ = db.Close()
		t.Fatal("malformed DSN opened")
	}
}
