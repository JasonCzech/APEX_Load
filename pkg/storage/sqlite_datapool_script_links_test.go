package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func newDataPoolLinkStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "links.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedDataPoolLinkStore(t, store)
	return store
}

func seedDataPoolLinkStore(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	for _, project := range []string{"links-a", "links-b"} {
		if err := store.SaveProject(&Project{ID: project, Name: project, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, pool := range []*SharedDataPool{
		{ID: "pool-a", ProjectID: "links-a", Name: "Accounts"},
		{ID: "pool-b", ProjectID: "links-b", Name: "Accounts"},
	} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
	}
}

func linkedScript(id, project string, sources ...dsl.DataSource) *dsl.Script {
	return &dsl.Script{
		ID: id, ProjectID: project, Name: "Script " + id, Version: "1", Protocol: "http",
		Config:      dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:     []dsl.Action{{Name: "request", Type: "request", Method: "GET", Target: "/"}},
		DataSources: sources,
	}
}

func poolLink(name, poolID string) dsl.DataSource {
	return dsl.DataSource{Name: name, Type: dsl.DataSourceTypeDataPool, PoolID: poolID, PoolName: "Accounts"}
}

func TestScriptSaveRefusesDataPoolLinksOutsideItsProject(t *testing.T) {
	store := newDataPoolLinkStore(t)
	if err := store.SaveScript(linkedScript("same-project", "links-a", poolLink("users", "pool-a"))); err != nil {
		t.Fatalf("a link to the project's own data pool must save: %v", err)
	}
	// A link waiting to be chosen again has no id and saves.
	if err := store.SaveScript(linkedScript("unresolved", "links-a", dsl.DataSource{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolName: "Accounts"})); err != nil {
		t.Fatalf("an unresolved link must save: %v", err)
	}
	for _, poolID := range []string{"pool-b", "pool-missing"} {
		err := store.SaveScript(linkedScript("bad-"+poolID, "links-a", poolLink("users", poolID)))
		if !errors.Is(err, ErrScriptDataPoolLink) || !strings.Contains(err.Error(), "not a data pool in this project") {
			t.Fatalf("link to %s: err = %v, want ErrScriptDataPoolLink", poolID, err)
		}
		if _, getErr := store.GetScript("bad-" + poolID); getErr == nil {
			t.Fatalf("refused script %s was stored", poolID)
		}
	}
	// A script that is not a link but carries a pool id is the DSL's problem,
	// not storage's: storage checks links only.
	if err := store.SaveScript(linkedScript("csv", "links-a", dsl.DataSource{Name: "rows", Type: "csv", InlineData: "a\n1\n", FirstRowHeader: true})); err != nil {
		t.Fatal(err)
	}
}

func TestDataPoolDeleteIsRefusedWhileAScriptLinksIt(t *testing.T) {
	exerciseDataPoolDeleteRefusedWhileLinked(t, newDataPoolLinkStore(t))
}

// exerciseDataPoolDeleteRefusedWhileLinked runs on a store seeded by
// seedDataPoolLinkStore, on either backend.
func exerciseDataPoolDeleteRefusedWhileLinked(t *testing.T, store *SQLiteStore) {
	t.Helper()
	if err := store.SaveScript(linkedScript("checkout", "links-a", poolLink("users", "pool-a"), poolLink("buyers", "pool-a"))); err != nil {
		t.Fatal(err)
	}
	err := store.DeleteDataPool("pool-a")
	if err == nil || !strings.Contains(err.Error(), `linked by the script "Script checkout"`) {
		t.Fatalf("delete of a linked data pool: err = %v", err)
	}
	if pool, getErr := store.GetDataPool("pool-a"); getErr != nil || pool == nil {
		t.Fatalf("linked data pool was deleted: %v", getErr)
	}

	// An archived script still links the data pool: restoring it must work.
	script, err := store.GetScript("checkout")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.SetObjectArchived("script", "checkout", script.UpdatedAt, true); err != nil || !ok {
		t.Fatalf("archive script: ok=%v err=%v", ok, err)
	}
	if err := store.DeleteDataPool("pool-a"); err == nil {
		t.Fatal("an archived script's link must still keep the data pool")
	}

	links, err := store.ListProjectDataPoolScriptLinks("links-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || links[0].Dataset != "users" || links[1].Dataset != "buyers" || !links[0].Archived || links[0].PoolID != "pool-a" {
		t.Fatalf("links = %#v", links)
	}
	if other, err := store.ListProjectDataPoolScriptLinks("links-b"); err != nil || len(other) != 0 {
		t.Fatalf("another project's links = %#v, %v", other, err)
	}

	// Once nothing links it, the data pool can be deleted.
	archived, err := store.GetScript("checkout")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.SetObjectArchived("script", "checkout", archived.UpdatedAt, false); err != nil || !ok {
		t.Fatalf("restore script: ok=%v err=%v", ok, err)
	}
	if err := store.SaveScript(linkedScript("checkout", "links-a", dsl.DataSource{Name: "users", Type: "csv", InlineData: "a\n1\n", FirstRowHeader: true})); err != nil {
		t.Fatal(err)
	}

	// The type is matched without regard to case, on both backends: a script
	// whose only link spells the type differently still keeps the data pool.
	mixedCase := poolLink("buyers", "pool-a")
	mixedCase.Type = "Data_Pool"
	if err := store.SaveScript(linkedScript("mixed", "links-a", mixedCase)); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPool("pool-a"); err == nil || !strings.Contains(err.Error(), `"Script mixed"`) {
		t.Fatalf("delete with a mixed-case link: err = %v", err)
	}
	if err := store.SaveScript(linkedScript("mixed", "links-a")); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPool("pool-a"); err != nil {
		t.Fatalf("delete after the link was removed: %v", err)
	}
}

func TestDataPoolDeleteNamesAtMostThreeLinkingScripts(t *testing.T) {
	store := newDataPoolLinkStore(t)
	for _, id := range []string{"s1", "s2", "s3", "s4"} {
		if err := store.SaveScript(linkedScript(id, "links-a", poolLink("users", "pool-a"))); err != nil {
			t.Fatal(err)
		}
	}
	err := store.DeleteDataPool("pool-a")
	if err == nil || !strings.Contains(err.Error(), `"Script s1", "Script s2", "Script s3" and 1 more`) {
		t.Fatalf("err = %v", err)
	}
}

// A script save that links a data pool and a delete of that pool, from two
// connections at once, never leave a script linking a missing pool.
func TestConcurrentLinkingScriptSaveAndDataPoolDeleteCannotLeaveADanglingLink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "link-race.db")
	first, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	now := time.Now().UTC()
	if err := first.SaveProject(&Project{ID: "race", Name: "Race", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 10; attempt++ {
		poolID := "race-pool-" + string(rune('a'+attempt))
		if err := first.SaveDataPool(&SharedDataPool{ID: poolID, ProjectID: "race", Name: "Race"}); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var saveErr, deleteErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			saveErr = retryWhileSQLiteBusy(func() error {
				return first.SaveScript(linkedScript("race-script", "race", poolLink("users", poolID)))
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			deleteErr = retryWhileSQLiteBusy(func() error { return second.DeleteDataPool(poolID) })
		}()
		close(start)
		wg.Wait()
		// Exactly one side wins, and the other is refused for the link, not
		// for a lock or any other reason: otherwise the race proved nothing.
		switch {
		case saveErr == nil && deleteErr == nil:
			t.Fatalf("attempt %d: both the linking save and the delete succeeded", attempt)
		case saveErr == nil:
			if !strings.Contains(deleteErr.Error(), "data pool is linked by the script") {
				t.Fatalf("attempt %d: delete refused for another reason: %v", attempt, deleteErr)
			}
		case deleteErr == nil:
			if !errors.Is(saveErr, ErrScriptDataPoolLink) {
				t.Fatalf("attempt %d: save refused for another reason: %v", attempt, saveErr)
			}
		default:
			t.Fatalf("attempt %d: both failed: save %v; delete %v", attempt, saveErr, deleteErr)
		}
		script, scriptErr := first.GetScript("race-script")
		pool, _ := first.GetDataPool(poolID)
		if scriptErr == nil && script != nil && len(script.DataSources) == 1 && script.DataSources[0].PoolID == poolID && pool == nil {
			t.Fatalf("attempt %d: the script links %s, which was deleted", attempt, poolID)
		}
		// Unlink before the next attempt so its pool can be deleted.
		if scriptErr == nil && script != nil {
			if err := first.SaveScript(linkedScript("race-script", "race")); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// retryWhileSQLiteBusy repeats a write that two connections' write locks made
// SQLite refuse, as a client would, so a race ends in the store's own answer.
func retryWhileSQLiteBusy(write func() error) error {
	for attempt := 0; ; attempt++ {
		err := write()
		if err == nil || attempt >= 200 || !strings.Contains(err.Error(), "SQLITE_BUSY") {
			return err
		}
		time.Sleep(time.Millisecond)
	}
}

// Rows that merely mention the link type do not keep a data pool; a script
// without a project id is a default-project script and is checked there.
func TestDataPoolDeleteIgnoresTextThatOnlyMentionsLinks(t *testing.T) {
	store := newDataPoolLinkStore(t)
	// The fields map is stored unescaped as "type":"data_pool", so this row
	// passes the text prefilter and is dropped only by the decode.
	mention := dsl.DataSource{Name: "notes", Type: "jsonl", InlineData: "{\"kind\":\"x\"}\n", Fields: map[string]string{"type": "data_pool"}}
	if err := store.SaveScript(linkedScript("mentions", "links-a", mention)); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPool("pool-a"); err != nil {
		t.Fatalf("text that mentions a link kept the data pool: %v", err)
	}

	if err := store.SaveDataPool(&SharedDataPool{ID: "pool-default", ProjectID: DefaultProjectID, Name: "Default"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScript(linkedScript("default-script", "", poolLink("users", "pool-default"))); err != nil {
		t.Fatalf("a default-project script linking a default-project pool: %v", err)
	}
	if err := store.DeleteDataPool("pool-default"); err == nil {
		t.Fatal("a default-project script's link must keep the data pool")
	}
	if err := store.SaveScript(linkedScript("default-foreign", "", poolLink("users", "pool-b"))); !errors.Is(err, ErrScriptDataPoolLink) {
		t.Fatalf("a default-project script linking another project's pool: %v", err)
	}
}

func TestListProjectDataPoolAndLiveTableScriptLinksIncludeReadColumns(t *testing.T) {
	store := newDataPoolLinkStore(t)
	poolScript := &dsl.Script{
		ID:        "reads-pool-cols",
		ProjectID: "links-a",
		Name:      "Reads pool columns",
		Version:   "1",
		Protocol:  "http",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{
			poolLink("users", "pool-a"),
		},
		Parameters: []dsl.Parameter{
			{Name: "Region", Type: "file", DataSource: "users", Column: "region"},
		},
		Actions: []dsl.Action{
			{Name: "get", Type: "request", Method: "GET", Target: "/u/{{data.users.customer_id}}"},
		},
	}
	if err := store.SaveScript(poolScript); err != nil {
		t.Fatal(err)
	}

	poolLinks, err := store.ListProjectDataPoolScriptLinks("links-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(poolLinks) != 1 || strings.Join(poolLinks[0].ReadColumns, ",") != "customer_id,region" {
		t.Fatalf("poolLinks = %#v, want ReadColumns=[customer_id region]", poolLinks)
	}

	liveStore := newHAFencingStore(t)
	input, term := projectTableFixture(t, liveStore)
	if _, err := liveStore.CreateProjectLiveTable(context.Background(), input, term); err != nil {
		t.Fatal(err)
	}
	liveScript := &dsl.Script{
		ID:        "reads-live-cols",
		ProjectID: DefaultProjectID,
		Name:      "Reads live columns",
		Version:   "1",
		Protocol:  "http",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{
			{
				Name: "work",
				Type: dsl.DataSourceTypeLiveTable,
				LiveTable: &dsl.LiveTableLink{
					Scope:          dsl.LiveTableScopeProject,
					ProjectTableID: "project-table",
				},
			},
		},
		Actions: []dsl.Action{
			{Name: "get", Type: "request", Method: "GET", Target: "/jobs/{{data.work.job_id}}"},
		},
	}
	if err := liveStore.SaveScript(liveScript); err != nil {
		t.Fatal(err)
	}

	liveLinks, err := liveStore.ListProjectLiveTableScriptLinks(DefaultProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(liveLinks) != 1 || strings.Join(liveLinks[0].ReadColumns, ",") != "job_id" {
		t.Fatalf("liveLinks = %#v, want ReadColumns=[job_id]", liveLinks)
	}
}
