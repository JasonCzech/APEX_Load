package dsl

import (
	"slices"
	"strings"
	"testing"
)

func TestDatabaseDriverCatalogOffersOnlyLinkedDrivers(t *testing.T) {
	entry, ok := ConfigFieldForPath("config.database.driver")
	if !ok {
		t.Fatal("config.database.driver missing from the catalog")
	}
	if want := []string{"postgres", "sqlite", "sqlite3"}; !slices.Equal(entry.Options, want) {
		t.Fatalf("driver options = %v, want %v", entry.Options, want)
	}
	if !strings.Contains(entry.Description, "cannot run") {
		t.Fatalf("description must say unlinked stored drivers cannot run: %q", entry.Description)
	}
}

func TestDatabaseScriptWithUnlinkedDriverLoadsButCannotRun(t *testing.T) {
	for _, driver := range []string{"mysql", "Oracle", "odbc"} {
		script := &Script{Protocol: "database", Config: ScriptConfig{Database: DatabaseConfig{Driver: driver, DSN: "dsn"}}}
		if issues := validateDatabaseScriptIssues(script); len(issues) != 0 {
			t.Fatalf("%s: stored and imported scripts must keep validating, got %v", driver, issues)
		}
		issue := UnsupportedDatabaseDriverIssue(script)
		if !strings.Contains(issue, "not included in this build") || !strings.Contains(issue, driver) {
			t.Fatalf("%s: run-start issue = %q", driver, issue)
		}
	}
	for _, driver := range []string{"postgres", "sqlite", "SQLite3", ""} {
		script := &Script{Protocol: "database", Config: ScriptConfig{Database: DatabaseConfig{Driver: driver}}}
		if issue := UnsupportedDatabaseDriverIssue(script); issue != "" {
			t.Fatalf("%q: unexpected run-start issue %q", driver, issue)
		}
	}
	if issue := UnsupportedDatabaseDriverIssue(&Script{Protocol: "http", Config: ScriptConfig{Database: DatabaseConfig{Driver: "mysql"}}}); issue != "" {
		t.Fatalf("non-database script: %q", issue)
	}
	unknown := &Script{Protocol: "database", Config: ScriptConfig{Database: DatabaseConfig{Driver: "sqlserver", DSN: "dsn"}}}
	if issues := validateDatabaseScriptIssues(unknown); len(issues) == 0 {
		t.Fatal("an unknown driver must still fail validation")
	}
}
