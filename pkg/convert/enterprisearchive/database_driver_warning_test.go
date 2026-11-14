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

func TestConvertDatabaseWarnsWhenJavaJDBCDriverIsNotInBuild(t *testing.T) {
	for _, tc := range []struct {
		url, driver string
		warn        bool
	}{
		{url: "jdbc:mysql://db.example.test:3306/orders", driver: "mysql", warn: true},
		{url: "jdbc:postgresql://db.example.test:5432/orders", driver: "postgres", warn: false},
	} {
		driver, dsn, reason, _ := javaJDBCDriverAndDSN(tc.url, "", "", false)
		if driver != tc.driver {
			t.Fatalf("%s: JDBC driver = %q, want %q", tc.url, driver, tc.driver)
		}
		actions := []*ParsedAction{{Filename: "Actions.java", Phase: "action", Functions: []ParsedFunction{
			{Name: "java_sql_connect", Filename: "Actions.java", LineNumber: 4, Phase: "action",
				javaJDBCConnection: &javaJDBCConnection{Driver: driver, DSN: dsn, ReviewReason: reason}},
			{Name: "java_sql_execute", Body: "select 1", Filename: "Actions.java", LineNumber: 5, Phase: "action"},
		}}}
		result, err := ConvertDatabase(actions, ConvertOptions{}, DetectedProtocol{
			CanonicalSourceProtocol: "java_jdbc", APEXLoadProtocol: "database", ImportMode: ImportModeExecutable,
		})
		if err != nil || result.Script == nil {
			t.Fatalf("%s: ConvertDatabase = %v / %v", tc.url, result, err)
		}
		if got := result.Script.Config.Database.Driver; got != tc.driver {
			t.Fatalf("%s: script driver = %q, want %q (import preserves the source driver)", tc.url, got, tc.driver)
		}
		warned := false
		for _, warning := range result.Warnings {
			if strings.Contains(warning, "not included in this build") && strings.Contains(warning, tc.driver) {
				warned = true
			}
		}
		if warned != tc.warn {
			t.Fatalf("%s: driver warning = %v, want %v (warnings %v)", tc.url, warned, tc.warn, result.Warnings)
		}
	}
}
