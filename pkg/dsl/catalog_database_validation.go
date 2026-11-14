package dsl

import (
	"fmt"
	"strings"
)

// databaseDriversInBuild are the config.database.driver values the shipped
// build links (pgx for postgres, modernc for sqlite; sqlite3 is an alias).
// Only these are offered and only these can run.
var databaseDriversInBuild = []string{"postgres", "sqlite", "sqlite3"}

// legacyDatabaseDrivers are accepted on stored and imported scripts so they
// keep loading and saving (importers map Oracle, MySQL and ODBC sources to
// them), but no build links them: run creation refuses them through
// UnsupportedDatabaseDriverIssue.
var legacyDatabaseDrivers = []string{"mysql", "odbc", "oracle"}

// DatabaseDriversInBuild returns the drivers the shipped build links.
func DatabaseDriversInBuild() []string {
	return append([]string(nil), databaseDriversInBuild...)
}

// DatabaseDriverInBuild reports whether driver can run in this build.
func DatabaseDriverInBuild(driver string) bool {
	return isAllowedValue(strings.ToLower(strings.TrimSpace(driver)), databaseDriversInBuild...)
}

// UnsupportedDatabaseDriverMessage explains why a stored driver cannot run.
func UnsupportedDatabaseDriverMessage(driver string) string {
	return fmt.Sprintf("config.database.driver %q is not included in this build; choose postgres or sqlite", strings.TrimSpace(driver))
}

// UnsupportedDatabaseDriverIssue returns the blocking run-start issue for a
// database script whose driver is accepted for storage but not linked in this
// build, or "" when the script can run.
func UnsupportedDatabaseDriverIssue(script *Script) string {
	if script == nil || script.Protocol != "database" {
		return ""
	}
	driver := strings.TrimSpace(script.Config.Database.Driver)
	if driver == "" || DatabaseDriverInBuild(driver) {
		return ""
	}
	return UnsupportedDatabaseDriverMessage(driver)
}

func validateDatabaseScriptIssues(script *Script) []string {
	var issues []string
	cfg := script.Config.Database
	if strings.TrimSpace(cfg.Driver) == "" {
		issues = append(issues, "config.database.driver is required")
	} else if !DatabaseDriverInBuild(cfg.Driver) && !isAllowedValue(strings.ToLower(strings.TrimSpace(cfg.Driver)), legacyDatabaseDrivers...) {
		issues = append(issues, fmt.Sprintf("config.database.driver %q is not supported", cfg.Driver))
	}
	if strings.TrimSpace(cfg.DSN) == "" && strings.TrimSpace(cfg.DSNSecret) == "" {
		issues = append(issues, "config.database.dsn is required")
	}
	if cfg.MaxOpenConns < 0 {
		issues = append(issues, "config.database.max_open_conns must be zero or greater")
	}
	if cfg.MaxIdleConns < 0 {
		issues = append(issues, "config.database.max_idle_conns must be zero or greater")
	}
	if cfg.ConnMaxLifetimeMs < 0 {
		issues = append(issues, "config.database.conn_max_lifetime_ms must be zero or greater")
	}
	if cfg.QueryTimeoutMs < 0 {
		issues = append(issues, "config.database.query_timeout_ms must be zero or greater")
	} else if cfg.QueryTimeoutMs > MaxConfiguredProtocolTimeoutMS {
		issues = append(issues, fmt.Sprintf("config.database.query_timeout_ms must not exceed %d", MaxConfiguredProtocolTimeoutMS))
	}
	if cfg.MaxRows < 0 {
		issues = append(issues, "config.database.max_rows must be zero or greater")
	}
	return issues
}
