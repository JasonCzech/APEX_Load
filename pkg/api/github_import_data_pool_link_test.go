package api

import (
	"encoding/json"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A directory import whose second file links a data pool that is not in the
// project fails in preflight: the first file is not committed either.
func TestGitHubBulkImportForeignDataPoolLinkFailsPreflightBeforeMutation(t *testing.T) {
	linked, err := json.Marshal(map[string]any{"script": &dsl.Script{
		ID: "linked-script", Name: "Linked", Version: "1.0.0", Protocol: "http",
		Config:      dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
		DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: "Accounts"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	stub := newGitHubBulkImportStub(t, []githubBulkImportFile{
		{Path: "imports/a-plain.json", SHA: "blob-plain", Body: githubBulkImportScriptJSON(t, "plain-script", "Plain")},
		{Path: "imports/b-linked.json", SHA: "blob-linked", Body: linked},
	})
	server := newGitHubTestServer(t, stub.server.URL)
	job := runGitHubBulkImport(t, server, stub.server.URL)
	if job.Errors == 0 || job.Created != 0 || job.Processed != 0 {
		t.Fatalf("import with a foreign link = %#v", job)
	}
	if scripts, err := server.store.ListScripts("team-a", nil); err != nil || len(scripts) != 0 {
		t.Fatalf("preflight left scripts = %#v, %v", scripts, err)
	}
}
