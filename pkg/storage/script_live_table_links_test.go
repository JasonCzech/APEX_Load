package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func liveSeedLink(name, poolID string) dsl.DataSource {
	return dsl.DataSource{Name: name, Type: dsl.DataSourceTypeLiveTable, PoolID: poolID, PoolName: "Accounts", LiveTable: &dsl.LiveTableLink{}}
}

func projectTableLink(name, tableID string) dsl.DataSource {
	return dsl.DataSource{Name: name, Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: dsl.LiveTableScopeProject, ProjectTableID: tableID, ProjectTableName: "Orders"}}
}

// A live table seeded from a data pool keeps that pool from being deleted, as
// a data pool link does; an empty table and a project table name no pool.
func TestDeleteDataPoolRefusedForLiveTableSeed(t *testing.T) {
	exerciseDeleteDataPoolRefusedForLiveTableSeed(t, newDataPoolLinkStore(t))
}

func exerciseDeleteDataPoolRefusedForLiveTableSeed(t *testing.T, store *SQLiteStore) {
	t.Helper()
	empty := dsl.DataSource{Name: "scratch", Type: dsl.DataSourceTypeLiveTable, Columns: []string{"id"}, LiveTable: &dsl.LiveTableLink{SeedPolicy: "empty"}}
	if err := store.SaveScript(linkedScript("seeded", "links-a", liveSeedLink("work", "pool-a"), empty)); err != nil {
		t.Fatalf("a live table seeded from the project's own pool must save: %v", err)
	}
	err := store.DeleteDataPool("pool-a")
	var inUse *DataPoolInUseError
	if !errors.As(err, &inUse) || !strings.Contains(err.Error(), `"Script seeded"`) {
		t.Fatalf("delete of a seed pool: err = %v, want DataPoolInUseError naming the script", err)
	}
	stored, getErr := store.GetScript("seeded")
	if getErr != nil {
		t.Fatal(getErr)
	}
	if got := stored.DataSources[0].Type; got != dsl.DataSourceTypeLiveTable {
		t.Fatalf("stored type = %q", got)
	}
	// Removing the declaration releases the pool.
	if err := store.SaveScript(linkedScript("seeded", "links-a", empty)); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPool("pool-a"); err != nil {
		t.Fatalf("delete after the seed was removed: %v", err)
	}
	// A seed pool outside the project is refused like a link.
	err = store.SaveScript(linkedScript("foreign-seed", "links-a", liveSeedLink("work", "pool-b")))
	if !errors.Is(err, ErrScriptDataPoolLink) || !strings.Contains(err.Error(), "not a data pool in this project") {
		t.Fatalf("foreign seed pool: err = %v", err)
	}
}

// The stored text spells live_table one way, as it does data_pool.
func TestStoredLiveTableTypeIsCanonical(t *testing.T) {
	store := newDataPoolLinkStore(t)
	source := liveSeedLink("work", "pool-a")
	source.Type = " Live_Table "
	if err := store.SaveScript(linkedScript("spelled", "links-a", source)); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetScript("spelled")
	if err != nil {
		t.Fatal(err)
	}
	if stored.DataSources[0].Type != dsl.DataSourceTypeLiveTable {
		t.Fatalf("stored type = %q, want %q", stored.DataSources[0].Type, dsl.DataSourceTypeLiveTable)
	}
}

// A script may link only a project live table of its own project; an unchosen
// link saves.
func TestScriptSaveRefusesProjectLiveTableOutsideItsProject(t *testing.T) {
	store := newHAFencingStore(t)
	exerciseScriptProjectLiveTableLinks(t, store)
}

func exerciseScriptProjectLiveTableLinks(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	if err := store.SaveProject(&Project{ID: "other-project", Name: "other", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	input, term := projectTableFixture(t, store)
	if _, err := store.CreateProjectLiveTable(ctx, input, term); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScript(linkedScript("own-table", DefaultProjectID, projectTableLink("orders", "project-table"))); err != nil {
		t.Fatalf("a link to the project's own table must save: %v", err)
	}
	unchosen := dsl.DataSource{Name: "orders", Type: dsl.DataSourceTypeLiveTable, LiveTable: &dsl.LiveTableLink{Scope: dsl.LiveTableScopeProject, ProjectTableName: "Orders"}}
	if err := store.SaveScript(linkedScript("unchosen-table", DefaultProjectID, unchosen)); err != nil {
		t.Fatalf("an unchosen link must save: %v", err)
	}
	for _, tc := range []struct{ id, project, table string }{
		{"foreign-table", "other-project", "project-table"},
		{"missing-table", DefaultProjectID, "project-table-missing"},
	} {
		err := store.SaveScript(linkedScript(tc.id, tc.project, projectTableLink("orders", tc.table)))
		if !errors.Is(err, ErrScriptDataPoolLink) || !strings.Contains(err.Error(), "not a project live table in this project") {
			t.Fatalf("%s: err = %v", tc.id, err)
		}
		if _, getErr := store.GetScript(tc.id); getErr == nil {
			t.Fatalf("refused script %s was stored", tc.id)
		}
	} // Shared assets lists the scripts that link each table; an unchosen
	// link names none.
	links, err := store.ListProjectLiveTableScriptLinks(DefaultProjectID)
	if err != nil || len(links) != 1 || links[0].TableID != "project-table" || links[0].ScriptID != "own-table" || links[0].Dataset != "orders" {
		t.Fatalf("live table script links = %#v, err %v", links, err)
	}
}
