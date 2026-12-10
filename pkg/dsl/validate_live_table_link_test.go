package dsl

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestLiveTableLinkJSONRoundTrip(t *testing.T) {
	source := DataSource{
		Name: "work", Type: DataSourceTypeLiveTable, PoolID: "pool-1", PoolName: "Work", Columns: []string{"id", "state"},
		LiveTable: &LiveTableLink{
			Scope: "run", Selection: "lease", Profile: "native_queue", SeedPolicy: "current_at_start", Durability: "durable",
			EndMode: "save_as_new", OutputPoolName: "Work after run", EmptyPolicy: "wait", WaitMS: 500, OperationTimeoutMS: 120000,
			LeaseTTLMS: 30000, MaxLeaseLifetimeMS: 300000, MaxDeliveryAttempts: 5, MaxRows: 100, MaxBytes: 4096,
			MaxResultBytes: 1024, RetryWindowMS: 600000, MaxReceipts: 10,
		},
	}
	data, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	var decoded DataSource
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, source) {
		t.Fatalf("round trip changed the declaration:\n got %#v\nwant %#v", decoded, source)
	}

	minimal, err := json.Marshal(DataSource{Name: "work", Type: DataSourceTypeLiveTable, PoolID: "pool-1", LiveTable: &LiveTableLink{}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(minimal), `"live_table":{}`) {
		t.Fatalf("unset link fields must be omitted, got %s", minimal)
	}
	plain, err := json.Marshal(DataSource{Name: "users", Type: "csv"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "live_table") {
		t.Fatalf("a source without a link must not carry live_table, got %s", plain)
	}
}

func TestDataSourcePredicates(t *testing.T) {
	cases := []struct {
		name                                    string
		source                                  DataSource
		poolLink, live, refsPool, project, ctrl bool
	}{
		{"csv", DataSource{Type: "csv"}, false, false, false, false, false},
		{"file", DataSource{Type: "file"}, false, false, false, false, false},
		{"data pool", DataSource{Type: "data_pool"}, true, false, true, false, true},
		{"live run seeded", DataSource{Type: "live_table", LiveTable: &LiveTableLink{}}, false, true, true, false, true},
		{"live run seeded explicit", DataSource{Type: "live_table", LiveTable: &LiveTableLink{SeedPolicy: "current_at_start"}}, false, true, true, false, true},
		{"live run empty", DataSource{Type: "live_table", LiveTable: &LiveTableLink{SeedPolicy: "empty"}}, false, true, false, false, true},
		{"live project", DataSource{Type: "live_table", LiveTable: &LiveTableLink{Scope: "project"}}, false, true, false, true, true},
		{"live without object", DataSource{Type: "live_table"}, false, true, true, false, true},
		{"odd casing", DataSource{Type: " Live_Table ", LiveTable: &LiveTableLink{Scope: " Project "}}, false, true, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := []bool{tc.source.IsDataPoolLink(), tc.source.IsLiveTableLink(), tc.source.ReferencesDataPool(), tc.source.ReferencesProjectLiveTable(), tc.source.IsControllerSupplied()}
			want := []bool{tc.poolLink, tc.live, tc.refsPool, tc.project, tc.ctrl}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("predicates = %v, want %v (pool link, live, references pool, project, controller supplied)", got, want)
			}
		})
	}

	script := &Script{DataSources: []DataSource{
		{Name: "users", Type: "csv"},
		{Name: "work", Type: "live_table", PoolID: "p", Columns: []string{"id"}, LiveTable: &LiveTableLink{Selection: "next"}},
	}}
	links := ScriptLiveTableLinks(script)
	if len(links) != 1 || links[0].Name != "work" {
		t.Fatalf("ScriptLiveTableLinks = %#v", links)
	}
	links[0].Columns[0] = "changed"
	links[0].LiveTable.Selection = "pop"
	if script.DataSources[1].Columns[0] != "id" || script.DataSources[1].LiveTable.Selection != "next" {
		t.Fatal("ScriptLiveTableLinks must return copies")
	}
	if !ScriptHasLiveTableLinks(script) || !ScriptReferencesDataPools(script) || ScriptHasDataPoolLinks(script) {
		t.Fatal("script helpers disagree with the declared sources")
	}
	if ScriptHasLiveTableLinks(nil) || ScriptReferencesDataPools(nil) || ScriptLiveTableLinks(nil) != nil {
		t.Fatal("nil script helpers must report nothing")
	}
}

func TestValidateLiveTableLinkIssues(t *testing.T) {
	seeded := func(mutate func(*DataSource)) DataSource {
		source := DataSource{Name: "work", Type: "live_table", PoolID: "pool-1", PoolName: "Work", LiveTable: &LiveTableLink{}}
		if mutate != nil {
			mutate(&source)
		}
		return source
	}
	cases := []struct {
		name   string
		source DataSource
		want   string // empty: valid
	}{
		{"run seeded", seeded(nil), ""},
		{"run seeded unchosen", seeded(func(s *DataSource) { s.PoolID = "" }), ""},
		{"run empty", DataSource{Name: "work", Type: "live_table", Columns: []string{"id", "state"}, LiveTable: &LiveTableLink{SeedPolicy: "empty"}}, ""},
		{"project", DataSource{Name: "work", Type: "live_table", LiveTable: &LiveTableLink{Scope: "project", ProjectTableID: "project-table-1", Selection: "lease", EmptyPolicy: "wait", WaitMS: 100, OperationTimeoutMS: 5000}}, ""},
		{"project unchosen", DataSource{Name: "work", Type: "live_table", LiveTable: &LiveTableLink{Scope: "project", ProjectTableName: "Orders"}}, ""},
		{"spelling", seeded(func(s *DataSource) { s.Type = "Live_Table" }), `type must be written "live_table"`},
		{"object missing", seeded(func(s *DataSource) { s.LiveTable = nil }), "needs a live_table object"},
		{"name", seeded(func(s *DataSource) { s.Name = "9work" }), "at most 64 characters"},
		{"long name", seeded(func(s *DataSource) { s.Name = strings.Repeat("w", 65) }), "at most 64 characters"},
		{"strategy", seeded(func(s *DataSource) { s.Strategy = "sequential" }), "cannot set strategy; use live_table.selection"},
		{"content fields", seeded(func(s *DataSource) { s.InlineData = "id\n1\n"; s.FirstRowHeader = true }), "holds no data of its own and cannot set inline_data, first_row_header"},
		{"scope", seeded(func(s *DataSource) { s.LiveTable.Scope = "group" }), "live_table.scope must be run or project"},
		{"selection", seeded(func(s *DataSource) { s.LiveTable.Selection = "sequential" }), "live_table.selection must be manual, next, pop, or lease"},
		{"original seed", seeded(func(s *DataSource) { s.LiveTable.SeedPolicy = "original_seed" }), "original_seed names a run"},
		{"profile", seeded(func(s *DataSource) { s.LiveTable.Profile = "vts" }), "live_table.profile must be one of native_queue, vts_columns"},
		{"durability", seeded(func(s *DataSource) { s.LiveTable.Durability = "disk" }), "live_table.durability must be one of memory, durable"},
		{"end mode", seeded(func(s *DataSource) { s.LiveTable.EndMode = "keep" }), "live_table.end_mode must be one of discard, save_as_new, write_back"},
		{"empty policy", seeded(func(s *DataSource) { s.LiveTable.EmptyPolicy = "block" }), "live_table.empty_policy must be one of error, skip, wait"},
		{"run with table fields", seeded(func(s *DataSource) { s.LiveTable.ProjectTableID = "project-table-1" }), "project_table_id and project_table_name require live_table.scope project"},
		{"project extra options", DataSource{Name: "work", Type: "live_table", LiveTable: &LiveTableLink{Scope: "project", ProjectTableID: "t", EndMode: "discard"}}, "only accepts selection, empty_policy, wait_ms and operation_timeout_ms"},
		{"project with pool", DataSource{Name: "work", Type: "live_table", PoolID: "p", LiveTable: &LiveTableLink{Scope: "project", ProjectTableID: "t"}}, "cannot set pool_id, pool_name or columns"},
		{"project with columns", DataSource{Name: "work", Type: "live_table", Columns: []string{"id"}, LiveTable: &LiveTableLink{Scope: "project", ProjectTableID: "t"}}, "cannot set pool_id, pool_name or columns"},
		{"project unchosen without name", DataSource{Name: "work", Type: "live_table", LiveTable: &LiveTableLink{Scope: "project"}}, "needs project_table_id or project_table_name"},
		{"project table id shape", DataSource{Name: "work", Type: "live_table", LiveTable: &LiveTableLink{Scope: "project", ProjectTableID: " t"}}, "project_table_id must be an unpadded id"},
		{"seeded no pool", seeded(func(s *DataSource) { s.PoolID = ""; s.PoolName = "" }), "seeded from a data pool needs pool_id or pool_name"},
		{"empty with pool", seeded(func(s *DataSource) { s.LiveTable.SeedPolicy = "empty"; s.Columns = []string{"id"} }), "an empty live table cannot set pool_id or pool_name"},
		{"empty no columns", DataSource{Name: "work", Type: "live_table", LiveTable: &LiveTableLink{SeedPolicy: "empty"}}, "an empty live table requires columns"},
		{"duplicate columns", seeded(func(s *DataSource) { s.Columns = []string{"id", "id"} }), "columns must be unique, nonempty names"},
		{"padded column", seeded(func(s *DataSource) { s.Columns = []string{" id"} }), "columns must be unique, nonempty names"},
		{"pool id shape", seeded(func(s *DataSource) { s.PoolID = "p " }), "pool_id must be an unpadded id"},
		{"link on csv", DataSource{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true, LiveTable: &LiveTableLink{}}, "live_table is only used by live_table sources"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := validateDataSourceIssues(&Script{DataSources: []DataSource{tc.source}})
			joined := strings.Join(issues, "\n")
			if tc.want == "" {
				if len(issues) != 0 {
					t.Fatalf("expected no issues, got:\n%s", joined)
				}
				return
			}
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("expected an issue containing %q, got:\n%s", tc.want, joined)
			}
			if !strings.HasPrefix(joined, `data_sources[0] "`) {
				t.Fatalf("issues must be prefixed with the source label, got:\n%s", joined)
			}
		})
	}

	t.Run("count", func(t *testing.T) {
		script := &Script{}
		for i := 0; i <= MaxLiveTableBindings; i++ {
			script.DataSources = append(script.DataSources, DataSource{Name: fmt.Sprintf("t%d", i), Type: "live_table", PoolID: "p", LiveTable: &LiveTableLink{}})
		}
		joined := strings.Join(validateDataSourceIssues(script), "\n")
		if !strings.Contains(joined, "data_sources: at most 16 live_table sources") {
			t.Fatalf("expected the count issue, got:\n%s", joined)
		}
	})
}
