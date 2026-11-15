package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func databaseDriverRunScript(driver string) *dsl.Script {
	return &dsl.Script{
		ID: "db-" + driver, Name: "db", Protocol: "database", Version: "1.0",
		Config:  dsl.ScriptConfig{Database: dsl.DatabaseConfig{Driver: driver, DSN: "file:orders?mode=memory"}},
		Actions: []dsl.Action{{Name: "ping", Type: "db_query", Target: "SELECT 1"}},
	}
}

func TestRunCreationRefusesDatabaseDriverNotInBuild(t *testing.T) {
	source := databaseDriverRunScript("mysql")
	if issues := validateStoredExecutionScript(source); len(issues) != 0 {
		t.Fatalf("a stored mysql script must keep validating: %v", issues)
	}
	runner := originalAuthoredRunner(source)
	_, _, err := runner.compileManagedTestGroupLocked(0, 1, CreateGroupEntry{Name: "db", ScriptID: source.ID, VUsers: 1}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `config.database.driver "mysql" is not included in this build`) {
		t.Fatalf("run creation error = %v, want the driver blocker", err)
	}

	// A runtime override that switches to a linked driver lets the run start.
	_, _, err = runner.compileManagedTestGroupLocked(0, 1, CreateGroupEntry{Name: "db", ScriptID: source.ID, VUsers: 1},
		&RuntimeSettingsOverride{Database: &dsl.DatabaseConfig{Driver: "sqlite", DSN: "file:orders?mode=memory"}}, nil)
	if err != nil && strings.Contains(err.Error(), "not included in this build") {
		t.Fatalf("override to sqlite still blocked: %v", err)
	}

	linked := databaseDriverRunScript("sqlite")
	runner = originalAuthoredRunner(linked)
	if _, _, err := runner.compileManagedTestGroupLocked(0, 1, CreateGroupEntry{Name: "db", ScriptID: linked.ID, VUsers: 1}, nil, nil); err != nil {
		t.Fatalf("sqlite script refused: %v", err)
	}
}
