package storage

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	StoreBackendSQLite   = "sqlite"
	StoreBackendPostgres = "postgres"
)

type StoreConfig struct {
	Backend     string
	SQLitePath  string
	DatabaseURL string
	Connections StoreConnectionOptions
	// TimescaleDB enables TimescaleDB hypertables for time-series tables when the
	// backend is PostgreSQL. Disabled by default; has no effect on SQLite.
	TimescaleDB bool
}

type BackendInfoProvider interface {
	BackendInfo() StoreBackendInfo
}

// SchemaStatusProvider exposes read-only migration inspection for callers that
// receive the broad Store interface from configuration.
type SchemaStatusProvider interface {
	SchemaStatus() (SchemaStatus, error)
}

func StoreConfigFromEnv() StoreConfig {
	backend := strings.TrimSpace(strings.ToLower(os.Getenv("APEXLOAD_STORE")))
	if backend == "" {
		backend = StoreBackendSQLite
	}
	sqlitePath := strings.TrimSpace(os.Getenv("APEXLOAD_DB"))
	if sqlitePath == "" {
		sqlitePath = "apexload.db"
	}
	statementTimeout, statementTimeoutErr := envPostgresTimeout("APEXLOAD_DATABASE_STATEMENT_TIMEOUT")
	lockTimeout, lockTimeoutErr := envPostgresTimeout("APEXLOAD_DATABASE_LOCK_TIMEOUT")
	sessionDefaults, sessionDefaultsErr := envSessionDefaults("APEXLOAD_DATABASE_SESSION_DEFAULTS")
	initTimeout, initTimeoutErr := databaseInitTimeoutFromEnv()
	connections := StoreConnectionOptions{
		InitializationTimeout:  initTimeout,
		MaxOpenConns:           envInt("APEXLOAD_DATABASE_MAX_OPEN_CONNS"),
		MaxIdleConns:           envInt("APEXLOAD_DATABASE_MAX_IDLE_CONNS"),
		ConnMaxLifetime:        envDuration("APEXLOAD_DATABASE_CONN_MAX_LIFETIME"),
		ConnMaxIdleTime:        envDuration("APEXLOAD_DATABASE_CONN_MAX_IDLE_TIME"),
		StatementTimeout:       statementTimeout,
		LockTimeout:            lockTimeout,
		DisableSessionDefaults: !sessionDefaults,
		envErr:                 errors.Join(statementTimeoutErr, lockTimeoutErr, sessionDefaultsErr, initTimeoutErr),
	}
	if connections.envErr == nil {
		// Range errors (a timeout above PostgreSQL's limit) are reported here
		// too, so the message names the variable; NewPostgresStore re-checks
		// options built in code.
		connections.envErr = connections.validatePostgres()
	}
	return StoreConfig{
		Backend:     backend,
		SQLitePath:  sqlitePath,
		DatabaseURL: strings.TrimSpace(os.Getenv("APEXLOAD_DATABASE_URL")),
		Connections: connections,
		TimescaleDB: envBool("APEXLOAD_TIMESCALEDB"),
	}
}

// envPostgresTimeout reads an opt-in PostgreSQL timeout. Unset or blank is
// off. Unlike envDuration it rejects what it cannot parse, because a unit-less
// "30" silently becoming "off" would remove a guard the operator asked for.
func envPostgresTimeout(name string) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q is not a duration with a unit, such as 30s or 2m: %w", name, raw, err)
	}
	if value < 0 {
		return 0, fmt.Errorf("%s=%q must not be negative", name, raw)
	}
	return value, nil
}

// envSessionDefaults reads the switch for the controller's PostgreSQL session
// defaults: on unless set to off, false, 0 or no.
func envSessionDefaults(name string) (bool, error) {
	switch raw := strings.TrimSpace(strings.ToLower(os.Getenv(name))); raw {
	case "", "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return true, fmt.Errorf("%s=%q must be on or off", name, os.Getenv(name))
	}
}

func NewConfiguredStore(config StoreConfig) (Store, error) {
	switch strings.TrimSpace(strings.ToLower(config.Backend)) {
	case "", StoreBackendSQLite:
		path := strings.TrimSpace(config.SQLitePath)
		if path == "" {
			path = "apexload.db"
		}
		return NewSQLiteStore(path)
	case StoreBackendPostgres, "postgresql":
		return NewPostgresStore(config.DatabaseURL, config.Connections, config.TimescaleDB)
	default:
		return nil, fmt.Errorf("unsupported apexload store backend %q", config.Backend)
	}
}

func NewStoreFromEnv() (Store, error) {
	return NewConfiguredStore(StoreConfigFromEnv())
}

func envInt(name string) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func envBool(name string) bool {
	switch strings.TrimSpace(strings.ToLower(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envDuration(name string) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value < 0 {
		return 0
	}
	return value
}
