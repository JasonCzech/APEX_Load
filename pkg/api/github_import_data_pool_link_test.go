package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A directory import whose file links a data pool of another project still
// imports: the link takes the one data pool of this project with its name,
// or waits to be chosen again, and the job says which.
func TestGitHubBulkImportRelinksOrClearsForeignDataPoolLinks(t *testing.T) {
	linked := func(id, poolName string) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{"script": &dsl.Script{
			ID: id, Name: "Linked " + id, Version: "1.0.0", Protocol: "http",
			Config:      dsl.ScriptConfig{BaseURL: "https://example.test"},
			Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
			DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: poolName}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	stub := newGitHubBulkImportStub(t, []githubBulkImportFile{
		{Path: "imports/a-plain.json", SHA: "blob-plain", Body: githubBulkImportScriptJSON(t, "plain-script", "Plain")},
		{Path: "imports/b-linked.json", SHA: "blob-linked", Body: linked("relinked-script", "Accounts")},
		{Path: "imports/c-linked.json", SHA: "blob-unknown", Body: linked("unresolved-script", "Orders")},
	})
	server := newGitHubTestServer(t, stub.server.URL)
	if err := server.store.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: "team-a", Name: "Accounts"}); err != nil {
		t.Fatal(err)
	}
	job := runGitHubBulkImport(t, server, stub.server.URL)
	if job.Errors != 0 || job.Conflicts != 0 || job.Created != 3 {
		t.Fatalf("import with foreign links = %#v", job)
	}
	links := map[string]dsl.DataSource{}
	scripts, err := server.store.ListScripts("team-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, script := range scripts {
		if len(script.DataSources) > 0 {
			links[script.ID] = script.DataSources[0]
		}
	}
	if got := links["relinked-script"]; got.PoolID != "pool-here" {
		t.Fatalf("relinked = %#v", got)
	}
	if got := links["unresolved-script"]; got.PoolID != "" || got.PoolName != "Orders" || !got.IsDataPoolLink() {
		t.Fatalf("unresolved = %#v", got)
	}
	var summary githubSyncSummary
	if err := json.Unmarshal([]byte(job.SummaryJSON), &summary); err != nil {
		t.Fatal(err)
	}
	if len(summary.Warnings) != 1 || summary.Warnings[0].Path != "imports/c-linked.json" || !strings.Contains(summary.Warnings[0].Error, `links the data pool "Orders", which this project does not have`) {
		t.Fatalf("warnings = %#v", summary.Warnings)
	} // A sync that changes nothing still names the link waiting to be chosen.
	again := runGitHubBulkImport(t, server, stub.server.URL)
	var resummary githubSyncSummary
	if err := json.Unmarshal([]byte(again.SummaryJSON), &resummary); err != nil {
		t.Fatalf("re-sync summary %q: %v", again.SummaryJSON, err)
	}
	if again.Created != 0 || len(resummary.Warnings) != 1 || resummary.Warnings[0].Path != "imports/c-linked.json" {
		t.Fatalf("re-sync = %#v warnings %#v", again, resummary.Warnings)
	}
}

// A single file saved from "Import from GitHub" (the generic import batch
// commit) relinks a foreign data pool link by name instead of refusing it.
func TestGenericImportBatchRelinksAForeignDataPoolLink(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/generic-batch-link.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Accounts", Columns: []string{"email"}}); err != nil {
		t.Fatal(err)
	}
	script := genericImportBatchTestScript("GitHub linked", storage.DefaultProjectID, "")
	setGenericImportBatchTestScriptProfile(script, "github")
	script["data_sources"] = []any{map[string]any{"name": "users", "type": "data_pool", "pool_id": "pool-elsewhere", "pool_name": "ACCOUNTS", "strategy": "sequential"}}
	response := postGenericImportBatch(t, server, map[string]any{"operation_id": "github-linked", "source_profile": "github", "scripts": []any{script}})
	if response.Code != http.StatusCreated {
		t.Fatalf("commit = %d %s", response.Code, response.Body.String())
	}
	scripts, err := store.ListScripts(storage.DefaultProjectID, nil)
	if err != nil || len(scripts) != 1 {
		t.Fatalf("scripts = %#v, %v", scripts, err)
	}
	if link := scripts[0].DataSources[0]; link.PoolID != "pool-here" || link.PoolName != "Accounts" || len(link.Columns) != 1 {
		t.Fatalf("link = %#v", link)
	}
}

// A file the sync imported before keeps the data pool the author chose here
// on the next sync, even when another data pool here has the arriving name.
func TestGitHubResyncKeepsTheLinkChosenInThisProject(t *testing.T) {
	file := func(sha string) githubBulkImportFile {
		body, err := json.Marshal(map[string]any{"script": &dsl.Script{
			ID: "linked-script", Name: "Linked", Version: "1.0.0", Protocol: "http",
			Config:      dsl.ScriptConfig{BaseURL: "https://example.test"},
			Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/" + sha}},
			DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: "Accounts"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return githubBulkImportFile{Path: "imports/linked.json", SHA: sha, Body: body}
	}
	stub := newGitHubBulkImportStub(t, []githubBulkImportFile{file("blob-1")})
	server := newGitHubTestServer(t, stub.server.URL)
	for _, pool := range []*storage.SharedDataPool{{ID: "pool-named", ProjectID: "team-a", Name: "Accounts"}, {ID: "pool-chosen", ProjectID: "team-a", Name: "Customers"}} {
		if err := server.store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
	}
	if job := runGitHubBulkImport(t, server, stub.server.URL); job.Errors != 0 || job.Created != 1 {
		t.Fatalf("first sync = %#v", job)
	}
	stored, ok := server.runner.GetScript("linked-script")
	if !ok || stored.Script.DataSources[0].PoolID != "pool-named" {
		t.Fatalf("first sync link = %#v", stored)
	}
	chosen := cloneScriptDefinition(stored.Script)
	chosen.DataSources[0].PoolID = "pool-chosen"
	chosen.DataSources[0].PoolName = "Customers"
	if _, _, err := server.runner.UpdateScriptDurable(chosen.ID, chosen); err != nil {
		t.Fatal(err)
	}
	stub.mu.Lock()
	stub.files = []githubBulkImportFile{file("blob-2")}
	stub.mu.Unlock()
	if job := runGitHubBulkImport(t, server, stub.server.URL); job.Errors != 0 || job.Conflicts != 0 {
		t.Fatalf("re-sync = %#v %s", job, job.SummaryJSON)
	}
	stored, _ = server.runner.GetScript("linked-script")
	if link := stored.Script.DataSources[0]; link.PoolID != "pool-chosen" || stored.Script.Actions[0].Target != "/blob-2" {
		t.Fatalf("re-sync link = %#v target %q", link, stored.Script.Actions[0].Target)
	}
}

// A batch re-import that updates a script keeps the data pool the author
// chose for it here, even when a data pool here has the arriving name.
func TestGenericImportBatchUpdateKeepsTheLinkChosenInThisProject(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/generic-batch-update-link.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	for _, pool := range []*storage.SharedDataPool{{ID: "pool-named", ProjectID: storage.DefaultProjectID, Name: "Accounts"}, {ID: "pool-chosen", ProjectID: storage.DefaultProjectID, Name: "Customers"}} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
	}
	draft := func() map[string]any {
		script := genericImportBatchTestScript("GitHub linked", storage.DefaultProjectID, "")
		setGenericImportBatchTestScriptProfile(script, "github")
		script["data_sources"] = []any{map[string]any{"name": "users", "type": "data_pool", "pool_id": "pool-elsewhere", "pool_name": "Accounts", "strategy": "sequential"}}
		// The same source file both times, so the second save may update the first.
		preserved := script["metadata"].(map[string]any)["import"].(map[string]any)["preserved"].(map[string]any)
		preserved[dsl.ImportSourceDocumentKey] = "octocat/scripts/imports/linked.json"
		return script
	}
	if response := postGenericImportBatch(t, server, map[string]any{"operation_id": "first", "source_profile": "github", "scripts": []any{draft()}}); response.Code != http.StatusCreated {
		t.Fatalf("first commit = %d %s", response.Code, response.Body.String())
	}
	scripts, _ := store.ListScripts(storage.DefaultProjectID, nil)
	if len(scripts) != 1 || scripts[0].DataSources[0].PoolID != "pool-named" {
		t.Fatalf("first commit = %#v", scripts)
	}
	chosen := cloneScriptDefinition(scripts[0])
	chosen.DataSources[0].PoolID = "pool-chosen"
	chosen.DataSources[0].PoolName = "Customers"
	updated, _, err := server.runner.UpdateScriptDurable(chosen.ID, chosen)
	if err != nil {
		t.Fatal(err)
	}
	response := postGenericImportBatch(t, server, map[string]any{
		"operation_id": "second", "source_profile": "github", "scripts": []any{draft()},
		"update_targets": []any{map[string]any{"script_id": updated.ID, "expected_updated_at": updated.Script.UpdatedAt}},
	})
	if response.Code != http.StatusCreated && response.Code != http.StatusOK {
		t.Fatalf("update commit = %d %s", response.Code, response.Body.String())
	}
	got, _ := server.runner.GetScript(updated.ID)
	if link := got.Script.DataSources[0]; link.PoolID != "pool-chosen" {
		t.Fatalf("update link = %#v", link)
	}
}
