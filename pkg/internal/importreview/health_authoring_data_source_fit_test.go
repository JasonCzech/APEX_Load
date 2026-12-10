package importreview

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestBuildDataSourceFitReportHonorsColumnRowCounts(t *testing.T) {
	maxVUsers := 3
	script := &dsl.Script{
		Name:     "jagged-fit",
		Version:  "1.0.0",
		Protocol: "http",
		GoalConfig: &dsl.GoalConfig{
			MaxVUsers: &maxVUsers,
		},
		Config: dsl.ScriptConfig{
			BaseURL:  "https://example.test",
			RunLogic: dsl.RunLogicConfig{Iterations: 1},
		},
		DataSources: []dsl.DataSource{{
			Name:           "merged_parameters",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "username,region\nu1,US\nu2,CA\nu3,\nu4,\n",
			ColumnRowCounts: map[string]int{
				"username": 4,
				"region":   2,
			},
		}},
		Parameters: []dsl.Parameter{
			{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "unique", OnExhaustion: "error"},
			{Name: "region", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "unique", OnExhaustion: "error"},
		},
		Actions: []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
	}

	report := BuildDataSourceFitReport(script)
	if report == nil {
		t.Fatal("expected fit report")
	}
	if report.Status != "blocked" {
		t.Fatalf("report.Status = %q, want blocked", report.Status)
	}
	if len(report.Items) != 2 {
		t.Fatalf("len(report.Items) = %d, want 2: %#v", len(report.Items), report.Items)
	}
	if report.Items[0].Parameter != "username" || report.Items[0].AvailableRows != 4 || report.Items[0].Status != "ready" {
		t.Fatalf("username fit = %#v, want available=4 ready", report.Items[0])
	}
	if report.Items[1].Parameter != "region" || report.Items[1].AvailableRows != 2 || report.Items[1].Status != "blocked" {
		t.Fatalf("region fit = %#v, want available=2 blocked", report.Items[1])
	}

	// Tab-delimited .dat with omitted delimiter, headerless col_1/col_2 naming,
	// and case-sensitive ColumnRowCounts parity with engine.loadDataSource.
	datScript := &dsl.Script{
		Name:       "jagged-dat-fit",
		Version:    "1.0.0",
		Protocol:   "http",
		GoalConfig: &dsl.GoalConfig{MaxVUsers: &maxVUsers},
		Config: dsl.ScriptConfig{
			BaseURL:  "https://example.test",
			RunLogic: dsl.RunLogicConfig{Iterations: 1},
		},
		DataSources: []dsl.DataSource{{
			Name:            "dat_source",
			Type:            "dat",
			FirstRowHeader:  false,
			InlineData:      "u1\tUS\nu2\tCA\nu3\t\nu4\t\n",
			ColumnRowCounts: map[string]int{"col_1": 4, "col_2": 2, "COL_1": 1},
		}},
		Parameters: []dsl.Parameter{
			{Name: "p1", Type: "file", DataSource: "dat_source", Column: "col_1", Selection: "unique", OnExhaustion: "error"},
			{Name: "p2", Type: "file", DataSource: "dat_source", Column: "col_2", Selection: "unique", OnExhaustion: "error"},
		},
		Actions: []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
	}
	datReport := BuildDataSourceFitReport(datScript)
	if datReport == nil || len(datReport.Items) != 2 {
		t.Fatalf("datReport = %#v, want 2 items", datReport)
	}
	if datReport.Items[0].AvailableRows != 4 || datReport.Items[0].Status != "ready" {
		t.Fatalf("p1 fit = %#v, want available=4 ready (case-sensitive col_1)", datReport.Items[0])
	}
	if datReport.Items[1].AvailableRows != 2 || datReport.Items[1].Status != "blocked" {
		t.Fatalf("p2 fit = %#v, want available=2 blocked", datReport.Items[1])
	}

	// Case-insensitive data_source lookup, exact trimmed column case check, leading-tab
	// preservation, and inline JSONL column/row shape resolution.
	edgeScript := &dsl.Script{
		Name:       "edge-fit",
		Version:    "1.0.0",
		Protocol:   "http",
		GoalConfig: &dsl.GoalConfig{MaxVUsers: &maxVUsers},
		Config: dsl.ScriptConfig{
			BaseURL:  "https://example.test",
			RunLogic: dsl.RunLogicConfig{Iterations: 1},
		},
		DataSources: []dsl.DataSource{
			{
				Name:            "Merged_Parameters",
				Type:            "csv",
				FirstRowHeader:  true,
				InlineData:      "username,Region\nu1,US\nu2,CA\nu3,\nu4,\n",
				ColumnRowCounts: map[string]int{"username": 4, "Region": 1},
			},
			{
				Name:           "leading_tab",
				Type:           "dat",
				Delimiter:      "tab",
				FirstRowHeader: false,
				InlineData:     "\tUS\nu2\tCA\nu3\tEU\n",
			},
			{
				Name:       "events_jsonl",
				Type:       "jsonl",
				InlineData: "{\"token\":\"t1\"}\n{\"token\":\"t2\"}\n{\"token\":\"t3\"}\n",
			},
		},
		Parameters: []dsl.Parameter{
			{Name: "wrong_case", Type: "file", DataSource: "MERGED_PARAMETERS", Column: "region", Selection: "unique", OnExhaustion: "error"},
			{Name: "empty_col", Type: "file", DataSource: "Merged_Parameters", Column: "", Selection: "unique", OnExhaustion: "error"},
			{Name: "generated_uuid", Type: "uuid", DataSource: "missing_leftover_source"},
			{Name: "omitted_type_blocked", Type: "", DataSource: "Merged_Parameters", Column: "Region", Selection: "unique", OnExhaustion: "error"},
			{Name: "tab_col2", Type: "file", DataSource: "leading_tab", Column: "col_2", Selection: "unique", OnExhaustion: "error"},
			{Name: "json_tok", Type: "file", DataSource: "events_jsonl", Column: "token", Selection: "unique", OnExhaustion: "error"},
		},
		Actions: []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
	}
	edgeReport := BuildDataSourceFitReport(edgeScript)
	if edgeReport == nil || len(edgeReport.Items) != 5 {
		t.Fatalf("edgeReport = %#v, want 5 items (including omitted Type='' parameter, ignoring generated uuid)", edgeReport)
	}
	if edgeReport.Items[0].Parameter != "wrong_case" || edgeReport.Items[0].Status != "blocked" || edgeReport.Items[0].AvailableRows != 0 {
		t.Fatalf("wrong_case fit = %#v, want single blocked item with AvailableRows=0", edgeReport.Items[0])
	}
	if edgeReport.Items[1].Parameter != "empty_col" || edgeReport.Items[1].Status != "blocked" || edgeReport.Items[1].AvailableRows != 0 {
		t.Fatalf("empty_col fit = %#v, want single blocked item with AvailableRows=0", edgeReport.Items[1])
	}
	if edgeReport.Items[2].Parameter != "omitted_type_blocked" || edgeReport.Items[2].Status != "blocked" || edgeReport.Items[2].AvailableRows != 1 {
		t.Fatalf("omitted_type_blocked fit = %#v, want blocked with AvailableRows=1", edgeReport.Items[2])
	}
	if edgeReport.Items[3].Parameter != "tab_col2" || edgeReport.Items[3].Status != "ready" || edgeReport.Items[3].AvailableRows != 3 {
		t.Fatalf("tab_col2 fit = %#v, want ready with AvailableRows=3", edgeReport.Items[3])
	}
	if edgeReport.Items[4].Parameter != "json_tok" || edgeReport.Items[4].Status != "ready" || edgeReport.Items[4].AvailableRows != 3 {
		t.Fatalf("json_tok fit = %#v, want ready with AvailableRows=3", edgeReport.Items[4])
	}
}
