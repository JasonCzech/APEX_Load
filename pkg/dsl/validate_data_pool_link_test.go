package dsl

import (
	"strings"
	"testing"
)

func dataPoolLinkScript(sources []DataSource, params ...Parameter) *Script {
	return &Script{
		Name: "links", Version: "1", Protocol: "http",
		Config:      ScriptConfig{BaseURL: "https://example.test"},
		Actions:     []Action{{Name: "request", Type: "request", Method: "GET", Target: "/"}},
		DataSources: sources,
		Parameters:  params,
	}
}

func dataIssues(script *Script) []string {
	var out []string
	for _, issue := range ValidateScriptIssues(script) {
		if strings.HasPrefix(issue, "data_sources") || strings.HasPrefix(issue, "parameters") {
			out = append(out, issue)
		}
	}
	return out
}

func TestDataPoolLinkShape(t *testing.T) {
	valid := []DataSource{
		{Name: "users", Type: DataSourceTypeDataPool, PoolID: "pool-1", PoolName: "Accounts", Strategy: "random", Columns: []string{"email", "id"}},
		// Waiting to be chosen again: the id was cleared, the name is kept.
		{Name: "buyers", Type: DataSourceTypeDataPool, PoolName: "Buyers"},
		// The name copies the data pool's, which may be long or hold a tab.
		{Name: "sellers", Type: DataSourceTypeDataPool, PoolID: "pool-2", PoolName: strings.Repeat("Sellers\t", 64)},
	}
	if issues := dataIssues(dataPoolLinkScript(valid)); len(issues) != 0 {
		t.Fatalf("valid links: %v", issues)
	}

	cases := []struct {
		name   string
		source DataSource
		want   string
	}{
		{"no pool", DataSource{Name: "users", Type: DataSourceTypeDataPool}, "needs pool_id or pool_name"},
		{"spelling", DataSource{Name: "users", Type: " Data_Pool", PoolID: "p"}, `type must be written "data_pool"`},
		{"padded id", DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: " pool-1"}, "pool_id must be an unpadded id"},
		{"long id", DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: strings.Repeat("x", 257)}, "pool_id must be an unpadded id of at most 256 bytes"},
		{"rows in the script", DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: "p", InlineData: "id\n1\n", FirstRowHeader: true}, "cannot set inline_data, first_row_header"},
		{"file fields", DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: "p", Path: "users.csv", Delimiter: ",", Fields: map[string]string{"a": "b"}}, "cannot set path, delimiter, fields"},
		{"bad strategy", DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: "p", Strategy: "shuffle"}, "strategy must be sequential"},
		{"blank column", DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: "p", Columns: []string{"id", " "}}, "columns must be non-empty names"},
		{"duplicate column", DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: "p", Columns: []string{"id", "id"}}, `columns lists "id" more than once`},
		{"pool id on csv", DataSource{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true, PoolID: "p"}, "only used by data_pool and live_table sources"},
	}
	for _, tc := range cases {
		issues := strings.Join(dataIssues(dataPoolLinkScript([]DataSource{tc.source})), "; ")
		if !strings.Contains(issues, tc.want) {
			t.Errorf("%s: issues %q, want %q", tc.name, issues, tc.want)
		}
	}
}

// A link is still a named script dataset: parameters may read it, and names
// stay unique without regard to case.
func TestDataPoolLinkIsAScriptDataset(t *testing.T) {
	link := DataSource{Name: "users", Type: DataSourceTypeDataPool, PoolID: "pool-1"}
	param := Parameter{Name: "email", Type: "file", DataSource: "Users", Column: "email"}
	if issues := dataIssues(dataPoolLinkScript([]DataSource{link}, param)); len(issues) != 0 {
		t.Fatalf("parameter reading a link: %v", issues)
	}
	duplicate := DataSource{Name: "USERS", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true}
	if issues := strings.Join(dataIssues(dataPoolLinkScript([]DataSource{link, duplicate})), "; "); !strings.Contains(issues, "duplicate name") {
		t.Fatalf("duplicate name: %q", issues)
	}
}

func TestScriptDataPoolLinks(t *testing.T) {
	script := dataPoolLinkScript([]DataSource{
		{Name: "rows", Type: "csv", InlineData: "id\n1\n"},
		{Name: "users", Type: "DATA_POOL", PoolID: "pool-1", Columns: []string{"id"}},
	})
	links := ScriptDataPoolLinks(script)
	if len(links) != 1 || links[0].Name != "users" || !ScriptHasDataPoolLinks(script) {
		t.Fatalf("links = %#v", links)
	}
	links[0].Columns[0] = "changed"
	if script.DataSources[1].Columns[0] != "id" {
		t.Fatal("ScriptDataPoolLinks returned the script's own columns slice")
	}
	if ScriptHasDataPoolLinks(dataPoolLinkScript(nil)) || ScriptDataPoolLinks(nil) != nil {
		t.Fatal("a script without links reports links")
	}
}
