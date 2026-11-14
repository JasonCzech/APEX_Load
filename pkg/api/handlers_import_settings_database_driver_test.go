package api

import (
	"slices"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func importDatabaseDraft(driver string) *dsl.Script {
	return &dsl.Script{
		Name: "db", Version: "1.0", Protocol: "database", ProjectID: "p",
		Config:  dsl.ScriptConfig{Database: dsl.DatabaseConfig{Driver: driver, DSN: "{{secret.database_dsn}}"}},
		Actions: []dsl.Action{{Name: "ping", Type: "db_query", Target: "SELECT 1"}},
	}
}

func TestImportSettingsDatabaseDriverOffersOnlyLinkedDrivers(t *testing.T) {
	for _, field := range widenedImportSettingFields("database") {
		if field.Path != "config.database.driver" {
			continue
		}
		for _, unlinked := range []string{"mysql", "oracle", "odbc"} {
			if slices.Contains(field.Options, unlinked) {
				t.Fatalf("import fields offer unlinked driver %q: %v", unlinked, field.Options)
			}
		}
		return
	}
	t.Fatal("config.database.driver missing from the database import fields")
}

func TestImportSettingsRefusesNewUnlinkedDatabaseDriverButKeepsImportedOne(t *testing.T) {
	if _, errs := applyImportSettings(importDatabaseDraft("sqlite"), "all", []ImportSettingsChange{settingChange("config.database.driver", `"mysql"`)}); len(errs) == 0 {
		t.Fatal("choosing mysql on an import draft must be refused")
	}
	if draft, errs := applyImportSettings(importDatabaseDraft("sqlite"), "all", []ImportSettingsChange{settingChange("config.database.driver", `"postgres"`)}); len(errs) != 0 || draft.Config.Database.Driver != "postgres" {
		t.Fatalf("postgres refused: %v", errs)
	}
	draft, errs := applyImportSettings(importDatabaseDraft("odbc"), "all", []ImportSettingsChange{settingChange("config.database.driver", `"odbc"`)})
	if len(errs) != 0 || draft.Config.Database.Driver != "odbc" {
		t.Fatalf("an unchanged imported driver must resubmit: errs=%v", errs)
	}
	if _, errs := applyImportSettings(importDatabaseDraft("odbc"), "all", []ImportSettingsChange{settingChange("config.database.driver", `"oracle"`)}); len(errs) == 0 {
		t.Fatal("switching to another unlinked driver must be refused")
	}
}
