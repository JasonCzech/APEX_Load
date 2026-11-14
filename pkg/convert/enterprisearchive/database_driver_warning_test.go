package enterprisearchive

import (
	"strings"
	"testing"
)

func TestConvertDatabaseWarnsWhenDriverIsNotInBuild(t *testing.T) {
	for _, tc := range []struct {
		source, driver string
		warn           bool
	}{
		{source: "ODBC", driver: "odbc", warn: true},
		{source: "Oracle 2-Tier", driver: "oracle", warn: true},
		{source: "PostgreSQL", driver: "postgres", warn: false},
	} {
		actions := []*ParsedAction{{Filename: "Action.c", Phase: "action", Functions: []ParsedFunction{
			{Name: "java_sql_execute", Body: "select 1", Filename: "Action.c", LineNumber: 3, Phase: "action"},
		}}}
		result, err := ConvertDatabase(actions, ConvertOptions{}, DetectedProtocol{
			SourceType: tc.source, APEXLoadProtocol: "database", ImportMode: ImportModeExecutable,
		})
		if err != nil || result.Script == nil {
			t.Fatalf("%s: ConvertDatabase = %v / %v", tc.source, result, err)
		}
		if got := result.Script.Config.Database.Driver; got != tc.driver {
			t.Fatalf("%s: driver = %q, want %q (import preserves the source driver)", tc.source, got, tc.driver)
		}
		warned := false
		for _, warning := range result.Warnings {
			if strings.Contains(warning, "not included in this build") && strings.Contains(warning, tc.driver) {
				warned = true
			}
		}
		if warned != tc.warn {
			t.Fatalf("%s: driver warning = %v, want %v (warnings %v)", tc.source, warned, tc.warn, result.Warnings)
		}
	}
}
