package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// PostgreSQL pool defaults, used when the matching APEXLOAD_DATABASE_* variable
// is unset or zero.
const (
	defaultPostgresMaxOpenConns    = 20
	defaultPostgresMaxIdleConns    = 5
	defaultPostgresConnMaxIdleTime = 5 * time.Minute
)

// Session parameters the controller sets on every PostgreSQL connection unless
// the DSN (or the libpq environment pgx reads, such as PGAPPNAME and
// PGOPTIONS) already sets them, or APEXLOAD_DATABASE_SESSION_DEFAULTS is off.
const (
	postgresApplicationName               = "apexload-controller"
	postgresIdleInTransactionTimeoutValue = "10min"
)

func (options StoreConnectionOptions) withPostgresPoolDefaults() StoreConnectionOptions {
	if options.MaxOpenConns <= 0 {
		options.MaxOpenConns = defaultPostgresMaxOpenConns
	}
	if options.MaxIdleConns <= 0 {
		options.MaxIdleConns = defaultPostgresMaxIdleConns
	}
	if options.ConnMaxIdleTime <= 0 {
		options.ConnMaxIdleTime = defaultPostgresConnMaxIdleTime
	}
	return options
}

// openPostgresDB opens the pool through pgx's connector instead of
// sql.Open("pgx", dsn) so the session defaults can be added to the parsed
// connection config.
//
// The defaults go into ConnConfig.RuntimeParams, which pgx sends in the
// startup packet. That works the same for URL and keyword/value DSNs, because
// pgx.ParseConfig already normalises both (plus PG* environment variables and
// the service file) into RuntimeParams: a parameter the DSN sets is present
// there and is left alone, so a test's search_path and any operator override
// survive. Startup parameters also cost no extra round trip and are in force
// before the first statement, including the initialization advisory lock.
//
// sql.Open("pgx", dsn) re-parsed the DSN for every new connection, re-reading
// the password file and environment each time. BeforeConnect keeps that: it
// parses afresh per connection and applies the same defaults. The up-front
// parse only reports a malformed DSN early.
func openPostgresDB(databaseURL string, options StoreConnectionOptions) (*sql.DB, error) {
	return openPostgresDBWith(databaseURL, options, nil)
}

// openPostgresDBWith is openPostgresDB with adjust applied to every
// connection's config (nil for none).
func openPostgresDBWith(databaseURL string, options StoreConnectionOptions, adjust func(*pgx.ConnConfig)) (*sql.DB, error) {
	connector, err := postgresConnector(databaseURL, options, adjust)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector), nil
}

// postgresConnector is the connector openPostgresDBWith opens its pool on.
func postgresConnector(databaseURL string, options StoreConnectionOptions, adjust func(*pgx.ConnConfig)) (driver.Connector, error) {
	var adjustContext func(context.Context, *pgx.ConnConfig)
	if adjust != nil {
		adjustContext = func(_ context.Context, config *pgx.ConnConfig) { adjust(config) }
	}
	return postgresConnectorContext(databaseURL, options, adjustContext)
}

// postgresConnectorContext is postgresConnector with an adjustment that sees
// the context of the dial it adjusts the config for (context.Background()
// for the connector's up-front config), and further stdlib options (extra).
func postgresConnectorContext(databaseURL string, options StoreConnectionOptions, adjust func(context.Context, *pgx.ConnConfig), extra ...stdlib.OptionOpenDB) (driver.Connector, error) {
	config, err := postgresConnConfig(databaseURL, options)
	if err != nil {
		return nil, err
	}
	if adjust != nil {
		adjust(context.Background(), config)
	}
	return stdlib.GetConnector(*config, append([]stdlib.OptionOpenDB{stdlib.OptionBeforeConnect(func(ctx context.Context, connConfig *pgx.ConnConfig) error {
		fresh, err := postgresConnConfig(databaseURL, options)
		if err != nil {
			return err
		}
		if adjust != nil {
			adjust(ctx, fresh)
		}
		*connConfig = *fresh
		return nil
	})}, extra...)...), nil
}

func postgresConnConfig(databaseURL string, options StoreConnectionOptions) (*pgx.ConnConfig, error) {
	config, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	if config.RuntimeParams == nil {
		config.RuntimeParams = map[string]string{}
	}
	applyPostgresSessionDefaults(config.RuntimeParams, options)
	return config, nil
}

// applyPostgresSessionDefaults adds the controller's session parameters to
// params, skipping any the connection string already sets directly or through
// the libpq "options" parameter (-c name=value / --name=value).
//
// DisableSessionDefaults (APEXLOAD_DATABASE_SESSION_DEFAULTS=off) drops the
// two controller defaults for poolers that reject unknown startup parameters;
// the opt-in timeouts are still added because the operator asked for them.
func applyPostgresSessionDefaults(params map[string]string, options StoreConnectionOptions) {
	var defaults []postgresSessionSetting
	if !options.DisableSessionDefaults {
		defaults = append(defaults,
			postgresSessionSetting{name: "application_name", value: postgresApplicationName},
			postgresSessionSetting{name: "idle_in_transaction_session_timeout", value: postgresIdleInTransactionTimeoutValue},
		)
	}
	if options.StatementTimeout > 0 {
		defaults = append(defaults, postgresSessionSetting{name: "statement_timeout", value: postgresMillisecondsSetting(options.StatementTimeout)})
	}
	if options.LockTimeout > 0 {
		defaults = append(defaults, postgresSessionSetting{name: "lock_timeout", value: postgresMillisecondsSetting(options.LockTimeout)})
	}
	// PostgreSQL parameter names are case-insensitive, so a DSN that writes
	// Application_Name still counts as setting application_name.
	alreadySet := postgresOptionsParameterNames(params["options"])
	for name := range params {
		alreadySet[strings.ToLower(name)] = struct{}{}
	}
	for _, setting := range defaults {
		if _, set := alreadySet[setting.name]; set {
			continue
		}
		params[setting.name] = setting.value
	}
}

type postgresSessionSetting struct {
	name  string
	value string
}

// postgresMillisecondsSetting renders a positive duration as a PostgreSQL time
// setting in milliseconds (the unit-less unit of statement_timeout and
// lock_timeout).
func postgresMillisecondsSetting(value time.Duration) string {
	return strconv.FormatInt(postgresTimeoutMilliseconds(value), 10)
}

// postgresTimeoutMilliseconds rounds a positive duration up to whole
// milliseconds. A sub-millisecond duration becomes 1 ms rather than 0, which
// PostgreSQL reads as "disabled".
func postgresTimeoutMilliseconds(value time.Duration) int64 {
	ms := value.Milliseconds()
	if value%time.Millisecond != 0 {
		ms++
	}
	return max(ms, 1)
}

// postgresMaxTimeoutMilliseconds is the largest statement_timeout or
// lock_timeout PostgreSQL accepts (INT_MAX milliseconds, about 24.8 days). A
// larger startup parameter makes every connection fail with FATAL.
const postgresMaxTimeoutMilliseconds = 2147483647

// validatePostgres rejects connection options that would fail every
// PostgreSQL connection or silently not take effect.
func (options StoreConnectionOptions) validatePostgres() error {
	if options.envErr != nil {
		return options.envErr
	}
	for _, timeout := range []struct {
		name  string
		value time.Duration
	}{
		{"APEXLOAD_DATABASE_STATEMENT_TIMEOUT (statement_timeout)", options.StatementTimeout},
		{"APEXLOAD_DATABASE_LOCK_TIMEOUT (lock_timeout)", options.LockTimeout},
	} {
		if timeout.value < 0 {
			return fmt.Errorf("%s must not be negative, got %s", timeout.name, timeout.value)
		}
		if timeout.value > 0 && postgresTimeoutMilliseconds(timeout.value) > postgresMaxTimeoutMilliseconds {
			return fmt.Errorf("%s %s exceeds PostgreSQL's limit of %d ms (about 24.8 days)", timeout.name, timeout.value, postgresMaxTimeoutMilliseconds)
		}
	}
	return nil
}

// postgresOptionsParameterNames lists the parameter names a libpq "options"
// value sets: "-c name=value", "-cname=value" and "--name=value". PostgreSQL
// treats '-' and '_' in these names alike, so names are normalised to '_'.
// Backslash-escaped spaces inside a value do not split a token's name.
func postgresOptionsParameterNames(options string) map[string]struct{} {
	names := map[string]struct{}{}
	fields := strings.Fields(options)
	for index := 0; index < len(fields); index++ {
		field := fields[index]
		var assignment string
		switch {
		case field == "-c" && index+1 < len(fields):
			index++
			assignment = fields[index]
		case strings.HasPrefix(field, "--"):
			assignment = field[2:]
		case strings.HasPrefix(field, "-c"):
			assignment = field[2:]
		default:
			continue
		}
		name, _, ok := strings.Cut(assignment, "=")
		if !ok || name == "" {
			continue
		}
		names[strings.ToLower(strings.ReplaceAll(name, "-", "_"))] = struct{}{}
	}
	return names
}
