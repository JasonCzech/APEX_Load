//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func postgresShowSettings(t *testing.T, ctx context.Context, db *sql.DB, names ...string) map[string]string {
	t.Helper()
	// One pinned connection, so every SHOW reads the same session.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	settings := map[string]string{}
	for _, name := range names {
		var value string
		if err := conn.QueryRowContext(ctx, "SHOW "+name).Scan(&value); err != nil {
			t.Fatalf("SHOW %s: %v", name, err)
		}
		settings[name] = value
	}
	return settings
}

func requirePostgresSettings(t *testing.T, label string, got, want map[string]string) {
	t.Helper()
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s: SHOW %s = %q, want %q", label, name, got[name], value)
		}
	}
}

// postgresKeywordDSN renders a postgres:// URL as a keyword/value DSN, so the
// session defaults are proven for both DSN forms pgx accepts.
func postgresKeywordDSN(t *testing.T, databaseURL string, extra ...string) string {
	t.Helper()
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	quote := func(value string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value) + "'"
	}
	parts := []string{"host=" + quote(parsed.Hostname()), "dbname=" + quote(strings.TrimPrefix(parsed.Path, "/"))}
	if port := parsed.Port(); port != "" {
		parts = append(parts, "port="+quote(port))
	}
	if user := parsed.User; user != nil {
		parts = append(parts, "user="+quote(user.Username()))
		if password, ok := user.Password(); ok {
			parts = append(parts, "password="+quote(password))
		}
	}
	for key, values := range parsed.Query() {
		for _, value := range values {
			parts = append(parts, key+"="+quote(value))
		}
	}
	return strings.Join(append(parts, extra...), " ")
}

func withPostgresURLQuery(t *testing.T, databaseURL string, values map[string]string) string {
	t.Helper()
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	for key, value := range values {
		query.Set(key, value)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// TestPostgresSessionParametersRespectDSNOverrides reads the live session with
// SHOW: the controller's defaults are in force when the DSN is silent, a DSN
// value always wins, the opt-in timeouts stay off unless configured, and a
// test's search_path survives into a fully initialized store.
func TestPostgresSessionParametersRespectDSNOverrides(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	for _, name := range []string{"PGAPPNAME", "PGOPTIONS"} {
		t.Setenv(name, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	names := []string{"application_name", "idle_in_transaction_session_timeout", "statement_timeout", "lock_timeout", "search_path"}

	// A fully initialized store: defaults on, timeouts off, search_path kept.
	scopedURL := postgresIsolatedSchema(t, databaseURL, "session_params")
	schema := strings.TrimSpace(mustParseURL(t, scopedURL).Query().Get("search_path"))
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	requirePostgresSettings(t, "store defaults", postgresShowSettings(t, ctx, store.db.db, names...), map[string]string{
		"application_name":                    "apexload-controller",
		"idle_in_transaction_session_timeout": "10min",
		"statement_timeout":                   "0",
		"lock_timeout":                        "0",
		"search_path":                         schema,
	})
	if got := store.db.db.Stats().MaxOpenConnections; got != defaultPostgresMaxOpenConns {
		t.Errorf("store MaxOpenConnections = %d, want the default %d", got, defaultPostgresMaxOpenConns)
	}
	// The store's tables landed in the DSN's schema, so search_path was in
	// force during initialization too.
	var tables int
	if err := store.db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'tests'`, schema).Scan(&tables); err != nil || tables != 1 {
		t.Fatalf("tests table in %s = %d, %v; want 1", schema, tables, err)
	}

	for _, tc := range []struct {
		name    string
		dsn     string
		options StoreConnectionOptions
		want    map[string]string
	}{
		{
			name: "url overrides",
			dsn: withPostgresURLQuery(t, scopedURL, map[string]string{
				"application_name":                    "operator-app",
				"idle_in_transaction_session_timeout": "1min",
			}),
			want: map[string]string{
				"application_name":                    "operator-app",
				"idle_in_transaction_session_timeout": "1min",
				"search_path":                         schema,
			},
		},
		{
			name: "keyword defaults",
			dsn:  postgresKeywordDSN(t, scopedURL),
			want: map[string]string{
				"application_name":                    "apexload-controller",
				"idle_in_transaction_session_timeout": "10min",
				"search_path":                         schema,
			},
		},
		{
			name: "keyword options override",
			dsn:  postgresKeywordDSN(t, scopedURL, `application_name='operator app'`, `options='-c idle_in_transaction_session_timeout=0 -c statement_timeout=7s'`),
			// The DSN's statement_timeout beats the opt-in value.
			options: StoreConnectionOptions{StatementTimeout: time.Minute, LockTimeout: 3 * time.Second},
			want: map[string]string{
				"application_name":                    "operator app",
				"idle_in_transaction_session_timeout": "0",
				"statement_timeout":                   "7s",
				"lock_timeout":                        "3s",
				"search_path":                         schema,
			},
		},
		{
			name:    "opt-in timeouts",
			dsn:     scopedURL,
			options: StoreConnectionOptions{StatementTimeout: 90 * time.Second, LockTimeout: 2 * time.Second},
			want: map[string]string{
				"application_name":                    "apexload-controller",
				"idle_in_transaction_session_timeout": "10min",
				"statement_timeout":                   "90s",
				"lock_timeout":                        "2s",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := openPostgresDB(tc.dsn, tc.options)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			applyConnectionOptions(db, tc.options)
			requirePostgresSettings(t, tc.name, postgresShowSettings(t, ctx, db, names...), tc.want)
		})
	}
}

// TestPostgresSessionDefaultsCanBeDisabled is the pooler opt-out: with
// APEXLOAD_DATABASE_SESSION_DEFAULTS=off the session carries only what the DSN
// and the opt-in timeouts ask for.
func TestPostgresSessionDefaultsCanBeDisabled(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	for _, name := range []string{"PGAPPNAME", "PGOPTIONS", "APEXLOAD_DATABASE_STATEMENT_TIMEOUT", "APEXLOAD_DATABASE_LOCK_TIMEOUT"} {
		t.Setenv(name, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	names := []string{"application_name", "idle_in_transaction_session_timeout", "statement_timeout", "lock_timeout"}
	for _, tc := range []struct {
		env  string
		want map[string]string
	}{
		{"on", map[string]string{"application_name": "apexload-controller", "idle_in_transaction_session_timeout": "10min", "statement_timeout": "0", "lock_timeout": "0"}},
		{"off", map[string]string{"application_name": "", "idle_in_transaction_session_timeout": "0", "statement_timeout": "0", "lock_timeout": "0"}},
	} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv("APEXLOAD_DATABASE_SESSION_DEFAULTS", tc.env)
			options := StoreConfigFromEnv().Connections
			db, err := openPostgresDB(databaseURL, options)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			requirePostgresSettings(t, "session defaults "+tc.env, postgresShowSettings(t, ctx, db, names...), tc.want)
		})
	}
	t.Run("off keeps opt-in timeouts", func(t *testing.T) {
		db, err := openPostgresDB(databaseURL, StoreConnectionOptions{DisableSessionDefaults: true, StatementTimeout: 45 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		requirePostgresSettings(t, "off with timeout", postgresShowSettings(t, ctx, db, names...), map[string]string{
			"application_name":                    "",
			"idle_in_transaction_session_timeout": "0",
			"statement_timeout":                   "45s",
		})
	})
}

// TestPostgresConnectionsReparseTheDSN proves the BeforeConnect re-parse: like
// sql.Open("pgx", dsn) before it, each new connection re-reads the libpq
// environment (and so the password file), so credentials rotated on disk are
// picked up without a restart. A connection opened after PGAPPNAME changes
// carries the new value.
func TestPostgresConnectionsReparseTheDSN(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	t.Setenv("PGAPPNAME", "apexload-reparse-first")
	db, err := openPostgresDB(databaseURL, StoreConnectionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	showOn := func(conn *sql.Conn) string {
		t.Helper()
		var value string
		if err := conn.QueryRowContext(ctx, "SHOW application_name").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	first, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if got := showOn(first); got != "apexload-reparse-first" {
		t.Fatalf("first connection application_name = %q", got)
	}
	t.Setenv("PGAPPNAME", "apexload-reparse-second")
	// first is still held, so this is a new connection.
	second, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if got := showOn(second); got != "apexload-reparse-second" {
		t.Fatalf("new connection application_name = %q, want the PGAPPNAME value at connect time", got)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(fmt.Errorf("parse %q: %w", raw, err))
	}
	return parsed
}
