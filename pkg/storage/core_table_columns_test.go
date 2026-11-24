package storage

import (
	"slices"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// TestCoreTableColumnListsMatchTheSchema: every column a core table's list
// names is a column of that table, none twice, and each value helper returns
// one value per column (WP3.5).
func TestCoreTableColumnListsMatchTheSchema(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	columnsOf := func(table string) []string {
		rows, err := store.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return names
	}
	for _, list := range []struct {
		table, name string
		columns     []string
	}{
		{"scripts", "scriptRowColumnNames", scriptRowColumnNames},
		{"scripts", "scriptBodyColumnNames", scriptBodyColumnNames},
		{"scenarios", "scenarioRowColumnNames", scenarioRowColumnNames},
		{"scenarios", "scenarioUpdateColumnNames", scenarioUpdateColumnNames},
		{"projects", "projectRowColumnNames", projectRowColumnNames},
		{"projects", "projectUpdateColumnNames", projectUpdateColumnNames},
		{"tests", "testRowColumnNames", testRowColumnNames},
	} {
		schema := columnsOf(list.table)
		seen := map[string]bool{}
		for _, column := range list.columns {
			if !slices.Contains(schema, column) {
				t.Errorf("%s names %s, which is not a column of %s", list.name, column, list.table)
			}
			if seen[column] {
				t.Errorf("%s names %s twice", list.name, column)
			}
			seen[column] = true
		}
	}

	script, encoded := &dsl.Script{}, storedScriptJSON{}
	scenario, project := &Scenario{}, &Project{}
	for _, check := range []struct {
		name          string
		values, names int
	}{
		{"scriptRowValues", len(scriptRowValues(script, encoded)), len(scriptRowColumnNames)},
		{"scriptRowScanTargets", len(scriptRowScanTargets(script, &encoded)), len(scriptRowColumnNames)},
		// The ref_key is bound twice, ahead of the body columns.
		{"scriptBodyUpdateValues", len(scriptBodyUpdateValues(script, encoded)), len(scriptBodyColumnNames) + 2},
		{"scenarioRowValues", len(scenarioRowValues(scenario, nil, nil, nil, nil, nil)), len(scenarioRowColumnNames)},
		{"scenarioUpdateValues", len(scenarioUpdateValues(scenario, nil, nil, nil, nil, nil)), len(scenarioUpdateColumnNames)},
		{"projectRowValues", len(projectRowValues(project, nil)), len(projectRowColumnNames)},
		{"projectUpdateValues", len(projectUpdateValues(project, nil)), len(projectUpdateColumnNames)},
	} {
		if check.values != check.names {
			t.Errorf("%s returns %d values for %d columns", check.name, check.values, check.names)
		}
	}
	args, err := prepareTestSaveArgs(&TestRecord{ID: "column-list", Name: "column list"})
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != len(testRowColumnNames) {
		t.Errorf("prepareTestSaveArgs returns %d values for %d columns", len(args), len(testRowColumnNames))
	}
}
