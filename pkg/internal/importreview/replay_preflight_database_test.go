package importreview

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// An imported Oracle, MySQL or ODBC driver is kept on the script, but no build
// links it: replay is refused, as run creation refuses it, until the driver is
// changed. The check follows the live script, so the restamped preflight
// passes once the driver is postgres or sqlite.
func TestReplayPreflightRefusesDatabaseDriverNotInBuild(t *testing.T) {
	database := func(driver string) *dsl.Script {
		return &dsl.Script{Name: "orders", Version: "1.0", Protocol: "database",
			Config:  dsl.ScriptConfig{Database: dsl.DatabaseConfig{Driver: driver, DSN: "DSN=orders"}},
			Actions: []dsl.Action{{Name: "select", Type: "db_query", Target: "SELECT 1"}}}
	}
	check := func(preflight *ReplayPreflight) ReplayPreflightCheck {
		for _, c := range preflight.Checks {
			if c.ID == "database_driver" {
				return c
			}
		}
		t.Fatalf("no database_driver check in %+v", preflight.Checks)
		return ReplayPreflightCheck{}
	}
	for _, driver := range []string{"odbc", "oracle", "MySQL"} {
		preflight := BuildReplayPreflight(database(driver), nil, nil, nil)
		if preflight.Valid {
			t.Fatalf("%s: preflight valid", driver)
		}
		if got := check(preflight); got.Status != "fail" || !strings.Contains(got.Detail, "not included in this build") {
			t.Fatalf("%s: check = %+v", driver, got)
		}
		if !strings.Contains(strings.Join(preflight.Issues, "\n"), dsl.UnsupportedDatabaseDriverMessage(driver)) {
			t.Fatalf("%s: issues = %v", driver, preflight.Issues)
		}
	}
	for _, driver := range []string{"postgres", "sqlite", "sqlite3"} {
		preflight := BuildReplayPreflight(database(driver), nil, nil, nil)
		if !preflight.Valid || check(preflight).Status != "pass" {
			t.Fatalf("%s: preflight = %+v", driver, preflight)
		}
	}
}
