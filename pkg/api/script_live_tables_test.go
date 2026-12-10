package api

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func jsonFieldNames(t *testing.T, typ reflect.Type) map[string]reflect.Kind {
	t.Helper()
	fields := make(map[string]reflect.Kind, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			t.Fatalf("%s.%s has no JSON name", typ.Name(), typ.Field(i).Name)
		}
		fields[name] = typ.Field(i).Type.Kind()
	}
	return fields
}

// A storage live table option that a script cannot declare must be added to
// dsl.LiveTableLink or excluded here by name.
func TestLiveTableLinkMirrorsStorageOptions(t *testing.T) {
	link := jsonFieldNames(t, reflect.TypeOf(dsl.LiveTableLink{}))
	options := jsonFieldNames(t, reflect.TypeOf(storage.LiveTableOptions{}))
	want := map[string]bool{}
	for name := range options {
		switch name {
		case "columns": // DataSource.Columns
		case "seed_run_id": // names a run; run-level override only
		default:
			want[name] = true
		}
	}
	for _, name := range []string{"scope", "project_table_id", "project_table_name", "selection"} {
		want[name] = true
	}
	got := map[string]bool{}
	for name := range link {
		got[name] = true
	}
	if !reflect.DeepEqual(got, want) {
		var missing, extra []string
		for name := range want {
			if !got[name] {
				missing = append(missing, name)
			}
		}
		for name := range got {
			if !want[name] {
				extra = append(extra, name)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		t.Fatalf("dsl.LiveTableLink drifted from storage.LiveTableOptions: missing %v, extra %v", missing, extra)
	}
	for name, kind := range link {
		if storageKind, ok := options[name]; ok && storageKind != kind {
			t.Errorf("%s: dsl kind %s, storage kind %s", name, kind, storageKind)
		}
	}
	if dsl.MaxLiveTableBindings != maxLiveTablesPerRun {
		t.Fatalf("dsl.MaxLiveTableBindings = %d, maxLiveTablesPerRun = %d", dsl.MaxLiveTableBindings, maxLiveTablesPerRun)
	}
}

func TestLiveTableAliasRuleParity(t *testing.T) {
	for _, name := range []string{"work", "_q", "Work-Queue_2", strings.Repeat("w", 64), strings.Repeat("w", 65), "9work", "work.queue", "work queue", "-work"} {
		script := &dsl.Script{DataSources: []dsl.DataSource{{Name: name, Type: dsl.DataSourceTypeLiveTable, PoolID: "pool-1", LiveTable: &dsl.LiveTableLink{}}}}
		dslAccepts := !strings.Contains(strings.Join(dsl.ValidateScriptIssues(script), "\n"), "at most 64 characters")
		if apiAccepts := liveTableAliasPattern.MatchString(name); dslAccepts != apiAccepts {
			t.Errorf("name %q: dsl accepts %v, controller accepts %v", name, dslAccepts, apiAccepts)
		}
	}
}

func TestScriptLiveTableBindings(t *testing.T) {
	script := func(sources ...dsl.DataSource) *dsl.Script { return &dsl.Script{DataSources: sources} }
	t.Run("run defaults are filled", func(t *testing.T) {
		got, err := scriptLiveTableBindings(script(
			dsl.DataSource{Name: "users", Type: "csv", InlineData: "id\n1\n", FirstRowHeader: true},
			dsl.DataSource{Name: "work", Type: "live_table", PoolID: "pool-1", PoolName: "Work", LiveTable: &dsl.LiveTableLink{Selection: "lease"}},
		))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Unresolved != "" {
			t.Fatalf("declarations = %#v", got)
		}
		binding := got[0].Binding
		if binding.Alias != "work" || binding.AccessMode != "live" || binding.Scope != "" || binding.PoolID != "pool-1" || binding.PoolName != "Work" || binding.SelectionStrategy != "lease" {
			t.Fatalf("binding = %#v", binding)
		}
		options := binding.LiveOptions
		if options == nil || options.Profile != "native_queue" || options.SeedPolicy != "current_at_start" || options.Durability != "memory" || options.EndMode != "discard" || options.EmptyPolicy != "error" || options.OperationTimeoutMS != 10000 || options.MaxRows != 10000 {
			t.Fatalf("defaults not filled: %#v", options)
		}
	})
	t.Run("project options are restricted", func(t *testing.T) {
		got, err := scriptLiveTableBindings(script(dsl.DataSource{Name: "orders", Type: "live_table", LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableID: "project-table-1", Selection: "next", EmptyPolicy: "wait", WaitMS: 100}}))
		if err != nil {
			t.Fatal(err)
		}
		binding := got[0].Binding
		if binding.Scope != "project" || binding.ProjectTableID != "project-table-1" || binding.PoolID != "" || binding.SelectionStrategy != "next" {
			t.Fatalf("binding = %#v", binding)
		}
		if binding.LiveOptions.EmptyPolicy != "wait" || binding.LiveOptions.WaitMS != 100 || binding.LiveOptions.OperationTimeoutMS != 120000 || binding.LiveOptions.Profile != "" {
			t.Fatalf("project options = %#v", binding.LiveOptions)
		}
	})
	t.Run("write back without a pool is refused", func(t *testing.T) {
		_, err := scriptLiveTableBindings(script(dsl.DataSource{Name: "work", Type: "live_table", Columns: []string{"id"}, LiveTable: &dsl.LiveTableLink{SeedPolicy: "empty", EndMode: "write_back"}}))
		if err == nil || !strings.Contains(err.Error(), `data source "work": write_back requires a native queue seeded from a data pool`) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("durable timeout rule", func(t *testing.T) {
		_, err := scriptLiveTableBindings(script(dsl.DataSource{Name: "work", Type: "live_table", PoolID: "p", LiveTable: &dsl.LiveTableLink{Durability: "durable", OperationTimeoutMS: 30000}}))
		if err == nil || !strings.Contains(err.Error(), "durable live table operation timeout must be at least 65000 ms") {
			t.Fatalf("err = %v", err)
		}
		got, err := scriptLiveTableBindings(script(dsl.DataSource{Name: "work", Type: "live_table", PoolID: "p", LiveTable: &dsl.LiveTableLink{Durability: "durable"}}))
		if err != nil || got[0].Binding.LiveOptions.OperationTimeoutMS != 120000 {
			t.Fatalf("durable default: %v %#v", err, got)
		}
	})
	t.Run("unresolved links are marked", func(t *testing.T) {
		got, err := scriptLiveTableBindings(script(
			dsl.DataSource{Name: "work", Type: "live_table", PoolName: "Work", LiveTable: &dsl.LiveTableLink{}},
			dsl.DataSource{Name: "orders", Type: "live_table", LiveTable: &dsl.LiveTableLink{Scope: "project", ProjectTableName: "Orders"}},
		))
		if err != nil {
			t.Fatal(err)
		}
		if got[0].Unresolved != scriptLiveTableUnresolvedPool || got[0].Binding.PoolID != "" || got[0].Binding.PoolName != "Work" {
			t.Fatalf("pool link = %#v", got[0])
		}
		if got[1].Unresolved != scriptLiveTableUnresolvedTable || got[1].Binding.ProjectTableID != "" {
			t.Fatalf("table link = %#v", got[1])
		}
	})
	t.Run("empty table needs no pool", func(t *testing.T) {
		got, err := scriptLiveTableBindings(script(dsl.DataSource{Name: "work", Type: "live_table", Columns: []string{"id", "state"}, LiveTable: &dsl.LiveTableLink{SeedPolicy: "empty"}}))
		if err != nil || got[0].Unresolved != "" || !reflect.DeepEqual(got[0].Binding.LiveOptions.Columns, []string{"id", "state"}) {
			t.Fatalf("got %#v, %v", got, err)
		}
	})
	t.Run("nil and no declarations", func(t *testing.T) {
		if got, err := scriptLiveTableBindings(nil); got != nil || err != nil {
			t.Fatalf("nil script: %#v %v", got, err)
		}
		if got, err := scriptLiveTableBindings(script(dsl.DataSource{Name: "users", Type: "csv"})); got != nil || err != nil {
			t.Fatalf("no declarations: %#v %v", got, err)
		}
	})
}
