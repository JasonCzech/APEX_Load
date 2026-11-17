package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// seedLinkWarningDataPool stores the data pool "Accounts" with a declared
// column the rows lag behind: an active row adds "region", an inactive one
// "retired", and the schema lists a key no row carries.
func seedLinkWarningDataPool(t *testing.T, store *storage.SQLiteStore) {
	t.Helper()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Accounts",
		Columns: []string{"email"}, Schema: map[string]string{"schema_only": "string"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []*storage.SharedDataPoolRow{
		{ID: "row-active", PoolID: "pool-here", Data: map[string]string{"email": "a@example.test", "region": "west"}},
		{ID: "row-used", PoolID: "pool-here", Status: "consumed", Data: map[string]string{"retired": "x"}},
	} {
		if err := store.SaveDataPoolRow(row); err != nil {
			t.Fatal(err)
		}
	}
}

// linkWarningSources links "users" to a data pool named like one here, and
// "orders" to one this project does not have.
func linkWarningSources() []dsl.DataSource {
	return []dsl.DataSource{
		{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: "Accounts", Strategy: "sequential"},
		{Name: "orders", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-gone", PoolName: "Nowhere", Strategy: "sequential"},
	}
}

func assertRelinkedWithWarning(t *testing.T, script *dsl.Script, warnings []string, scriptName string) {
	t.Helper()
	if script == nil || len(script.DataSources) != 2 {
		t.Fatalf("stored script = %#v", script)
	}
	users, orders := script.DataSources[0], script.DataSources[1]
	if users.PoolID != "pool-here" || users.PoolName != "Accounts" || !reflect.DeepEqual(users.Columns, []string{"email", "region"}) {
		t.Fatalf("relinked by name = %#v; want pool-here with its declared and active rows' columns", users)
	}
	if orders.PoolID != "" || orders.PoolName != "Nowhere" {
		t.Fatalf("unresolved link = %#v", orders)
	}
	want := `script "` + scriptName + `": dataset "orders" links the data pool "Nowhere", which this project does not have`
	if len(warnings) != 1 || !strings.Contains(warnings[0], want) {
		t.Fatalf("warnings = %q; want one containing %q", warnings, want)
	}
}

// Every import commit relinks an arriving link and answers with a warning
// naming the script and dataset whose data pool must be chosen again.
func TestImportBatchCommitsReturnDataPoolLinkWarnings(t *testing.T) {
	for _, adapter := range []struct{ name, path, previewPath, profile string }{
		{"asyncapi", "/api/v1/scripts/import/asyncapi/commit-batch", "/api/v1/scripts/import/asyncapi", "asyncapi"},
		{"generic", "/api/v1/scripts/import/commit-batch", "/api/v1/scripts/import/raml", "raml"},
		{"enterprise", "/api/v1/scripts/import/enterprise-script-archive/save", "/api/v1/scripts/import/enterprise-script-archive", "loadrunner"},
		{"jmeter", "/api/v1/scripts/import/jmeter/save", "/api/v1/scripts/import/jmeter", "jmeter"},
	} {
		t.Run(adapter.name, func(t *testing.T) {
			store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "w.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			seedLinkWarningDataPool(t, store)
			server := NewServer(ServerConfig{Store: store})
			var script *dsl.Script
			switch adapter.name {
			case "asyncapi":
				script = asyncAPIBatchScriptWithCredential("Linked", "secret-value-1")
			case "generic":
				script = genericImportBatchScriptWithCredential("Linked", "secret-value-1")
			default:
				script = &dsl.Script{
					Name: "Linked", Version: "1.0.0", Protocol: "http", ProjectID: storage.DefaultProjectID,
					Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: adapter.profile, Preserved: map[string]any{}}},
					Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
					Actions: []dsl.Action{{Name: "Request", Type: "request", Method: http.MethodGet, Target: "/",
						HeaderList: dsl.HeaderList{{Name: "Authorization", Value: "Bearer secret-value-1"}}}},
				}
			}
			script.DataSources = linkWarningSources()
			preview := server.newScriptImportResponseWithSourceSecrets(
				httptest.NewRequest(http.MethodPost, adapter.previewPath, nil),
				scriptImportResponseOptions{Script: script, Scripts: []*dsl.Script{script}},
			)
			masked, ok := preview["scripts"].([]any)
			if !ok || len(masked) != 1 {
				t.Fatalf("preview scripts = %#v", preview["scripts"])
			}
			payload := map[string]any{"scripts": masked}
			if adapter.name != "jmeter" {
				payload["operation_id"] = "op-warnings"
			}
			if adapter.name == "generic" {
				payload["source_profile"] = adapter.profile
			}
			response := serveLinkTestJSON(t, server, http.MethodPost, adapter.path, payload)
			if response.Code != http.StatusCreated {
				t.Fatalf("commit = %d %.400s", response.Code, response.Body.String())
			}
			var answer ImportBatchCommitResponse
			if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
				t.Fatal(err)
			}
			if len(answer.Scripts) != 1 {
				t.Fatalf("answer scripts = %#v", answer.Scripts)
			}
			stored, ok := server.runner.GetScript(answer.Scripts[0].ID)
			if !ok {
				t.Fatal("committed script is not stored")
			}
			assertRelinkedWithWarning(t, stored.Script, answer.Warnings, stored.Name)
		})
	}
}

// The single-script commit (OpenAPI, Postman, AsyncAPI) answers with the same
// warnings, on create and on replace.
func TestImportCommitReturnsDataPoolLinkWarnings(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "single.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedLinkWarningDataPool(t, store)
	server := NewServer(ServerConfig{Store: store})
	const path = "/api/v1/scripts/import/openapi/commit"
	script := &dsl.Script{
		Name: "Single linked", Version: "1.0.0", Protocol: "http", ProjectID: storage.DefaultProjectID,
		Config: dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions: []dsl.Action{{Name: "List", Type: "request", Method: http.MethodGet, Target: "/records",
			Headers: map[string]string{"Authorization": "Bearer single-linked-secret"}}},
		DataSources: linkWarningSources(),
	}
	submitted := attestedImportCommitDraft(t, server, path, script)
	response := serveLinkTestJSON(t, server, http.MethodPost, path, map[string]any{"script": submitted})
	if response.Code != http.StatusCreated {
		t.Fatalf("commit = %d %.400s", response.Code, response.Body.String())
	}
	var answer struct {
		StoredScript StoredScript `json:"stored_script"`
		Warnings     []string     `json:"warnings"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	stored, ok := server.runner.GetScript(answer.StoredScript.ID)
	if !ok {
		t.Fatal("committed script is not stored")
	}
	assertRelinkedWithWarning(t, stored.Script, answer.Warnings, stored.Name)

	replacement := cloneScriptDefinition(script)
	replacement.ID = stored.ID
	submitted = attestedImportCommitDraft(t, server, path, replacement)
	response = serveLinkTestJSON(t, server, http.MethodPost, path, map[string]any{"script": submitted, "mode": "replace", "target_script_id": stored.ID})
	if response.Code != http.StatusOK {
		t.Fatalf("replace = %d %.400s", response.Code, response.Body.String())
	}
	answer.Warnings = nil
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Warnings) != 1 || !strings.Contains(answer.Warnings[0], `dataset "orders" links the data pool "Nowhere"`) {
		t.Fatalf("replace warnings = %q", answer.Warnings)
	}
}

// A recording handed over from another controller is an import: a foreign
// link is relinked by name, or left to choose again with a warning, instead
// of refusing the handoff.
func TestBrowserRecordingHandoffRelinksDataPoolLinks(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "handoff.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedLinkWarningDataPool(t, store)
	server := NewServer(ServerConfig{Store: store})
	script := dsl.Script{
		Name: "Handed over", Version: "1.0.0", Protocol: "http",
		Config:      dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: http.MethodGet, Target: "/"}},
		DataSources: linkWarningSources(),
	}
	response := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/scripts/import/browser-recorder/attest", map[string]any{
		"project_id": storage.DefaultProjectID, "scripts": []dsl.Script{script},
	})
	if response.Code != http.StatusOK {
		t.Fatalf("handoff = %d %.400s", response.Code, response.Body.String())
	}
	var answer struct {
		Scripts  []dsl.Script `json:"scripts"`
		Warnings []string     `json:"warnings"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Scripts) != 1 {
		t.Fatalf("handoff scripts = %#v", answer.Scripts)
	}
	assertRelinkedWithWarning(t, &answer.Scripts[0], answer.Warnings, "Handed over")
}

// A relink by name records the columns runs read: the declared ones plus the
// keys of active rows, never a schema-only key or an inactive row's key.
func TestRelinkedDataPoolColumnsReadDeclaredAndActiveRowKeys(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "columns.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedLinkWarningDataPool(t, store)
	pool, err := store.GetDataPool("pool-here")
	if err != nil {
		t.Fatal(err)
	}
	if got := relinkedDataPoolColumns(store, pool); !reflect.DeepEqual(got, []string{"email", "region"}) {
		t.Fatalf("columns = %q", got)
	}
}

// linkWriteTestScript is a stored-shaped script with one link, users, to
// poolID, and the record of the operation that wrote it when identity is set.
func linkWriteTestScript(id, poolID, poolName, identity string) *dsl.Script {
	script := &dsl.Script{
		ID: id, Name: "Linked " + id, Version: "1", Protocol: "http", ProjectID: storage.DefaultProjectID,
		Config:      dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: http.MethodGet, Target: "/"}},
		Metadata:    &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: "raml", Preserved: map[string]any{}}},
		DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: poolID, PoolName: poolName, Strategy: "sequential"}},
	}
	if identity != "" {
		script.Metadata.Import.Preserved[importLinkWriteMetadataKey] = importLinkWriteDigest(identity, id, script)
	}
	return script
}

// A retry restores the links its earlier attempt wrote only with proof: the
// stored script carries this operation's record of the links, unchanged. A
// script the attempt never wrote (another actor's later version included), a
// write put back by a rollback, or links changed since are relinked as a
// first attempt is.
func TestImportRetryRestoresLinksOnlyWithProofOfItsWrite(t *testing.T) {
	const identity = "direct-import-receipt:receipt-1"
	arriving := func() *dsl.Script {
		return &dsl.Script{ID: "arriving", Name: "Arriving", ProjectID: storage.DefaultProjectID, Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: "raml"}},
			DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: "Accounts", Strategy: "sequential"}}}
	}
	for _, test := range []struct {
		name   string
		stored func() *dsl.Script
		want   string
	}{
		// This operation wrote a link still to choose; a data pool named like it appeared since.
		{"proven write", func() *dsl.Script { return linkWriteTestScript("target", "", "Accounts", identity) }, ""},
		// The first attempt never wrote; another actor's later version (a rename, say) has no record.
		{"never written", func() *dsl.Script {
			s := linkWriteTestScript("target", "", "Accounts", "")
			s.Name = "Renamed by someone"
			return s
		}, "pool-here"},
		// A rollback put back the version from before, written by another operation.
		{"rolled back", func() *dsl.Script {
			return linkWriteTestScript("target", "", "Accounts", "direct-import-receipt:receipt-0")
		}, "pool-here"},
		// Someone cleared the link this operation wrote: the record no longer
		// matches, so the retry does not restore the cleared link.
		{"changed since", func() *dsl.Script {
			s := linkWriteTestScript("target", "pool-here", "Accounts", identity)
			s.DataSources[0].PoolID = ""
			return s
		}, "pool-here"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "proof.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			seedLinkWarningDataPool(t, store)
			if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-chosen", ProjectID: storage.DefaultProjectID, Name: "Chosen"}); err != nil {
				t.Fatal(err)
			}
			server := NewServer(ServerConfig{Store: store})
			if _, _, err := server.runner.CreateImportedScriptDurableReportingReplay(test.stored(), "raml"); err != nil {
				t.Fatal(err)
			}
			stored, _, _ := server.runner.GetScriptDurable("target")
			target := &importUpdateTarget{ScriptID: "target", ExpectedUpdatedAt: stored.Script.UpdatedAt.Add(-time.Hour)}
			draft := arriving()
			server.relinkImportDraft(draft, target, importLinkOperation{identity: identity, retry: true})
			if got := draft.DataSources[0].PoolID; got != test.want {
				t.Fatalf("link = %q, want %q", got, test.want)
			}
			// The retry records its own write for the next one.
			if !importLinkWriteProven(importLinkOperation{identity: identity}, "target", draft) {
				t.Fatal("the retry did not record the links it writes")
			}
		})
	}
}

// The single-script commit's idempotent create replay relinks as the stored
// script did, with proof; a create at a caller-supplied id never takes the
// links of the script that id names.
func TestImportCreateReplayRelinksAsTheStoredScript(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "replay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedLinkWarningDataPool(t, store)
	server := NewServer(ServerConfig{Store: store})
	arriving := &dsl.Script{
		ID: "replayed-script", Name: "Replayed", Version: "1", Protocol: "http", ProjectID: storage.DefaultProjectID,
		Config:      dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: http.MethodGet, Target: "/"}},
		DataSources: linkWarningSources(),
	}
	op := importLinkOperation{identity: "protected-import-create:replayed-script", scriptID: "replayed-script", retry: true}
	first := cloneScriptDefinition(arriving)
	if warnings := server.relinkImportDraft(first, nil, op); len(warnings) != 1 {
		t.Fatalf("first relink warnings = %q", warnings)
	}
	if _, _, err := server.runner.CreateImportedScriptDurableReportingReplay(first, "raml"); err != nil {
		t.Fatal(err)
	}
	committed, _ := server.runner.GetScript(first.ID)
	// The data pool is renamed, gains a column and a twin, and "Nowhere" appears.
	now := time.Now().UTC()
	for _, pool := range []*storage.SharedDataPool{
		{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Customer accounts", Columns: []string{"email", "tier"}, ArchivedAt: &now},
		{ID: "pool-twin", ProjectID: storage.DefaultProjectID, Name: "Accounts"},
		{ID: "pool-nowhere", ProjectID: storage.DefaultProjectID, Name: "Nowhere"},
	} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatal(err)
		}
	}
	retry := cloneScriptDefinition(arriving)
	warnings := server.relinkImportDraft(retry, nil, op)
	if !reflect.DeepEqual(retry.DataSources, committed.Script.DataSources) ||
		retry.Metadata.Import.Preserved[importLinkWriteMetadataKey] != committed.Script.Metadata.Import.Preserved[importLinkWriteMetadataKey] {
		t.Fatalf("retry = %#v; committed %#v", retry.DataSources, committed.Script.DataSources)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `dataset "orders" links the data pool "Nowhere"`) {
		t.Fatalf("retry warnings = %q", warnings)
	}
	// A caller-supplied id is no operation: the draft keeps its own relink.
	caller := cloneScriptDefinition(arriving)
	server.relinkImportDraft(caller, nil, importLinkOperation{scriptID: "replayed-script"})
	if caller.DataSources[1].PoolID != "pool-nowhere" {
		t.Fatalf("a caller-supplied id took the stored script's links: %#v", caller.DataSources)
	}
}

// failingGitHubImportStore refuses the first GitHub import commits as a link
// to a data pool that went away, and records what each commit carried.
type failingGitHubImportStore struct {
	*storage.SQLiteStore
	failures  int
	committed []*dsl.Script
}

func (s *failingGitHubImportStore) CommitGitHubScriptImport(script *dsl.Script, link *storage.GitHubScriptLink, expectedUpdatedAt time.Time) (storage.GitHubScriptImportOutcome, error) {
	s.committed = append(s.committed, cloneScriptDefinition(script))
	if s.failures > 0 {
		s.failures--
		return storage.GitHubScriptImportConflict, fmt.Errorf("commit github import: %w: data source %q links %q, which is not a data pool in this project", storage.ErrScriptDataPoolLink, "users", "pool-gone")
	}
	return s.SQLiteStore.CommitGitHubScriptImport(script, link, expectedUpdatedAt)
}

func githubNamelessLinkFile(t *testing.T) githubBulkImportFile {
	t.Helper()
	body, err := json.Marshal(map[string]any{"script": &dsl.Script{
		ID: "nameless-script", Name: "Nameless", Version: "1.0.0", Protocol: "http",
		Config:      dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
		DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return githubBulkImportFile{Path: "imports/nameless.json", SHA: "blob-nameless", Body: body}
}

// A retry after a data pool went away relinks the file's own script, not the
// one the first relink rewrote: a nameless link took the dataset's name as
// its display name, and must not attach now to a data pool of that name.
func TestGitHubImportRetryRelinksTheArrivingScript(t *testing.T) {
	stub := newGitHubBulkImportStub(t, []githubBulkImportFile{githubNamelessLinkFile(t)})
	server := newGitHubTestServer(t, stub.server.URL)
	if err := server.store.SaveDataPool(&storage.SharedDataPool{ID: "pool-users", ProjectID: "team-a", Name: "users"}); err != nil {
		t.Fatal(err)
	}
	failing := &failingGitHubImportStore{SQLiteStore: server.store.(*storage.SQLiteStore), failures: 1}
	server.runner.scriptStore = failing
	job := runGitHubBulkImport(t, server, stub.server.URL)
	if job.Errors != 0 || job.Conflicts != 0 || job.Created != 1 || len(failing.committed) != 2 {
		t.Fatalf("import = %#v commits %d %s", job, len(failing.committed), job.SummaryJSON)
	}
	stored, ok := server.runner.GetScript("nameless-script")
	if !ok {
		t.Fatal("the file was not imported")
	}
	if link := stored.Script.DataSources[0]; link.PoolID != "" {
		t.Fatalf("the retry attached the nameless link to %#v", link)
	}
	var summary githubSyncSummary
	if err := json.Unmarshal([]byte(job.SummaryJSON), &summary); err != nil {
		t.Fatal(err)
	}
	if len(summary.Warnings) != 1 || !strings.Contains(summary.Warnings[0].Error, "links a data pool with no name") {
		t.Fatalf("warnings = %#v", summary.Warnings)
	}
}

// A link refusal the retry cannot clear is reported without the storage
// sentinel's prefix, as every other path words it.
func TestGitHubImportLinkRefusalOmitsTheSentinelPrefix(t *testing.T) {
	stub := newGitHubBulkImportStub(t, []githubBulkImportFile{githubNamelessLinkFile(t)})
	server := newGitHubTestServer(t, stub.server.URL)
	server.runner.scriptStore = &failingGitHubImportStore{SQLiteStore: server.store.(*storage.SQLiteStore), failures: 2}
	job := runGitHubBulkImport(t, server, stub.server.URL)
	if job.Errors != 1 || !strings.Contains(job.SummaryJSON, `which is not a data pool in this project`) || strings.Contains(job.SummaryJSON, storage.ErrScriptDataPoolLink.Error()) {
		t.Fatalf("import = %#v %s", job, job.SummaryJSON)
	}
}

// The GitHub write is fenced on the version its data pool links were relinked
// against: a link chosen in the editor after that read is not overwritten.
func TestGitHubImportStoreIsFencedOnTheRelinkedVersion(t *testing.T) {
	stub := newGitHubBulkImportStub(t, []githubBulkImportFile{githubNamelessLinkFile(t)})
	server := newGitHubTestServer(t, stub.server.URL)
	if err := server.store.SaveDataPool(&storage.SharedDataPool{ID: "pool-chosen", ProjectID: "team-a", Name: "Customers"}); err != nil {
		t.Fatal(err)
	}
	if job := runGitHubBulkImport(t, server, stub.server.URL); job.Errors != 0 || job.Created != 1 {
		t.Fatalf("first sync = %#v", job)
	}
	observed, _ := server.runner.GetScript("nameless-script")
	arriving := cloneScriptDefinition(observed.Script)
	arriving.Actions[0].Target = "/newer"
	clearUnresolvedDataPoolLinks(server.store, arriving, observed.Script)
	// The author chooses a data pool after the import read the script.
	chosen := cloneScriptDefinition(observed.Script)
	chosen.DataSources[0].PoolID = "pool-chosen"
	chosen.DataSources[0].PoolName = "Customers"
	if _, _, err := server.runner.UpdateScriptDurable(chosen.ID, chosen); err != nil {
		t.Fatal(err)
	}
	link := &storage.GitHubScriptLink{Owner: "octocat", Repo: "scripts", Branch: "main", Path: "imports/nameless.json", LastCommitSHA: "blob-2", RemoteBlobSHA: "blob-2"}
	_, outcome, err := server.runner.StoreGitHubScriptImportDurable(arriving, link, observed.Script)
	if !errors.Is(err, errScriptConcurrentChange) || outcome != storage.GitHubScriptImportConflict {
		t.Fatalf("stale write = %v, %v; want a concurrent change", outcome, err)
	}
	// A script that appeared after the read is fenced too.
	if _, _, err := server.runner.StoreGitHubScriptImportDurable(arriving, link, nil); !errors.Is(err, errScriptConcurrentChange) {
		t.Fatalf("write over an unobserved script = %v", err)
	}
	after, _ := server.runner.GetScript("nameless-script")
	if after.Script.DataSources[0].PoolID != "pool-chosen" || after.Script.Actions[0].Target != "/" {
		t.Fatalf("the choice was overwritten: %#v", after.Script)
	}
}

// A link refusal in the native Bruno commit is a conflict that names the
// dataset, without the storage sentinel's prefix.
func TestBrunoCommitAnswersALinkRefusalWithConflict(t *testing.T) {
	refusal := fmt.Errorf("commit bruno batch: %w", fmt.Errorf("%w: data source %q links %q, which is not a data pool in this project", storage.ErrScriptDataPoolLink, "users", "pool-gone"))
	code, message := brunoCommitFailureText(refusal, true)
	if brunoCommitErrorStatus(refusal) != http.StatusConflict || brunoCommitErrorReason(refusal) != "data_pool_link" ||
		code != "bruno_native_data_pool_link" || message != `data source "users" links "pool-gone", which is not a data pool in this project` {
		t.Fatalf("status %d reason %q code %q message %q", brunoCommitErrorStatus(refusal), brunoCommitErrorReason(refusal), code, message)
	}
	if code, _ := brunoCommitFailureText(errors.New("disk full"), false); code != "bruno_native_commit_failed" {
		t.Fatalf("other failure code %q", code)
	}
}

// A retried import's id that spells another script's reference key does not
// restore that script's links.
func TestImportRelinkIgnoresAReferenceKeyShapedID(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "refkey.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedLinkWarningDataPool(t, store)
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-chosen", ProjectID: storage.DefaultProjectID, Name: "Customers"}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store})
	other, err := server.runner.CreateScriptDurable(&dsl.Script{
		Name: "Other", Version: "1", Protocol: "http", ProjectID: storage.DefaultProjectID,
		Config:      dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: http.MethodGet, Target: "/"}},
		DataSources: []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-chosen", PoolName: "Customers"}},
	})
	if err != nil || other.RefKey == "" {
		t.Fatalf("other script = %#v, %v", other, err)
	}
	draft := &dsl.Script{ID: other.RefKey, ProjectID: storage.DefaultProjectID, DataSources: linkWarningSources()[:1]}
	server.relinkImportDraft(draft, nil, importLinkOperation{identity: "direct-import-receipt:r", scriptID: other.RefKey, retry: true})
	if link := draft.DataSources[0]; link.PoolID != "pool-here" {
		t.Fatalf("the draft took another script's link: %#v", link)
	}
}

// A data pool read can count the rows a run reads, leaving out rows runs
// skip, for the editor's replay check; only a read that asks counts them.
func TestDataPoolReadCountsActiveRowsOnRequest(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "active.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedLinkWarningDataPool(t, store)
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-off", PoolID: "pool-here", Status: " Disabled ", Data: map[string]string{"email": "c@example.test"}}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store})
	var detail struct {
		Total       int  `json:"total"`
		ActiveTotal *int `json:"active_total"`
	}
	response := serveLinkTestJSON(t, server, http.MethodGet, "/api/v1/data-pools/pool-here?limit=1&active_total=true", nil)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &detail) != nil || detail.Total != 3 || detail.ActiveTotal == nil || *detail.ActiveTotal != 1 {
		t.Fatalf("detail = %d %s", response.Code, response.Body.String())
	}
	detail.ActiveTotal = nil
	response = serveLinkTestJSON(t, server, http.MethodGet, "/api/v1/data-pools/pool-here?limit=1", nil)
	if json.Unmarshal(response.Body.Bytes(), &detail) != nil || detail.ActiveTotal != nil {
		t.Fatalf("an unasked read counted active rows: %s", response.Body.String())
	}
}

// A link arriving with an empty list (columns: []) reads back without one;
// the record of the write proves itself all the same once stored.
func TestImportLinkWriteRecordSurvivesStorageOfEmptyFields(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	const identity = "direct-import-receipt:receipt-empty"
	script := linkWriteTestScript("empty-fields", "", "Accounts", "")
	script.DataSources[0].Columns = []string{}
	script.DataSources[0].Strategy = ""
	script.Metadata.Import.Preserved[importLinkWriteMetadataKey] = importLinkWriteDigest(identity, "empty-fields", script)
	if _, _, err := server.runner.CreateImportedScriptDurableReportingReplay(script, "raml"); err != nil {
		t.Fatal(err)
	}
	stored, _, err := server.runner.GetScriptDurable("empty-fields")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Script.DataSources[0].Columns != nil {
		t.Fatalf("columns read back as %#v; the test needs them absent", stored.Script.DataSources[0].Columns)
	}
	if !importLinkWriteProven(importLinkOperation{identity: identity}, "empty-fields", stored.Script) {
		t.Fatal("the stored record does not prove the write of an empty column list")
	}
}

// The record is server-owned: reads never show it, an edit cannot set or
// change it, and the library hash leaves it out.
func TestImportLinkWriteRecordIsServerOwned(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "owned.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	const identity = "direct-import-receipt:receipt-owned"
	script := linkWriteTestScript("owned", "", "Accounts", identity)
	recorded := script.Metadata.Import.Preserved[importLinkWriteMetadataKey]
	if _, _, err := server.runner.CreateImportedScriptDurableReportingReplay(script, "raml"); err != nil {
		t.Fatal(err)
	}
	read := serveLinkTestJSON(t, server, http.MethodGet, "/api/v1/scripts/owned", nil)
	if read.Code != http.StatusOK || strings.Contains(read.Body.String(), importLinkWriteMetadataKey) {
		t.Fatalf("a read shows the record: %d %.300s", read.Code, read.Body.String())
	}
	// An edit that forges another record keeps the stored one.
	stored, _, _ := server.runner.GetScriptDurable("owned")
	edited := cloneScriptDefinition(stored.Script)
	edited.Actions[0].Target = "/edited"
	edited.Metadata.Import.Preserved[importLinkWriteMetadataKey] = "forged"
	if _, _, err := server.runner.UpdateScriptDurable(edited.ID, edited); err != nil {
		t.Fatal(err)
	}
	after, _, _ := server.runner.GetScriptDurable("owned")
	if got := after.Script.Metadata.Import.Preserved[importLinkWriteMetadataKey]; got != recorded {
		t.Fatalf("an edit changed the record to %v", got)
	}
	// The library hash leaves the record out, as it leaves out the link's choice.
	withoutRecord := cloneScriptDefinition(after.Script)
	stripImportLinkWrite(withoutRecord)
	if hashLibraryScript(after.Script) != hashLibraryScript(withoutRecord) {
		t.Fatal("the library hash includes the record")
	}
	// An import update that changes only the links and their record keeps it too.
	relinked := cloneScriptDefinition(after.Script)
	relinked.DataSources[0].PoolID, relinked.DataSources[0].PoolName = "pool-here", "Accounts"
	relinked.Metadata.Import.Preserved[importLinkWriteMetadataKey] = importLinkWriteDigest("direct-import-receipt:other", "owned", relinked)
	if hashLibraryScript(after.Script) != hashLibraryScript(relinked) {
		t.Fatal("the library hash changed with only the links and their record")
	}
	// A library bundle or repository file never carries one, out or in.
	if bundled := cloneScriptForLibrary(after.Script); bundled.Metadata.Import.Preserved[importLinkWriteMetadataKey] != nil {
		t.Fatal("a library bundle copy carries the record")
	}
	if file, _, err := githubScriptEnvelope(after.Script); err != nil || strings.Contains(string(file), importLinkWriteMetadataKey) {
		t.Fatalf("a repository file carries the record (%v)", err)
	}
	if after.Script.Metadata.Import.Preserved[importLinkWriteMetadataKey] != recorded {
		t.Fatal("writing a repository file changed the stored script")
	}
	// Nor does any other output that serializes the script: a download, an
	// export to file, a clone draft, or an outgoing library bundle.
	for _, output := range []struct{ name, method, path string }{
		{"download", http.MethodGet, "/api/v1/scripts/owned/download"},
		{"clone draft", http.MethodPost, "/api/v1/scripts/owned/clone-draft"},
	} {
		response := serveLinkTestJSON(t, server, output.method, output.path, map[string]any{})
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), importLinkWriteMetadataKey) {
			t.Fatalf("%s: %d carries the record or failed: %.300s", output.name, response.Code, response.Body.String())
		}
	}
	t.Setenv("APEXLOAD_EXPORT_DIR", t.TempDir())
	exported := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/scripts/owned/export", map[string]any{})
	if exported.Code != http.StatusOK {
		t.Fatalf("export: %d %.300s", exported.Code, exported.Body.String())
	}
	var exportAnswer struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(exported.Body.Bytes(), &exportAnswer) != nil || exportAnswer.Path == "" {
		t.Fatalf("export answer %s", exported.Body.String())
	}
	if file, err := os.ReadFile(exportAnswer.Path); err != nil || strings.Contains(string(file), importLinkWriteMetadataKey) {
		t.Fatalf("the exported file carries the record (%v)", err)
	}
	item, err := server.libraryScriptBundleItem(after.ID)
	if err != nil || item.Script.Metadata.Import.Preserved[importLinkWriteMetadataKey] != nil {
		t.Fatalf("the library bundle item carries the record (%v)", err)
	}
	if stored, _, _ := server.runner.GetScriptDurable("owned"); stored.Script.Metadata.Import.Preserved[importLinkWriteMetadataKey] != recorded {
		t.Fatal("an output changed the stored script")
	}
}

// The record is server-owned on an ordinary (not credential-preserving)
// script too: an edit that forges one keeps the stored record, and a
// recording handed over from another controller never brings one in.
func TestImportLinkWriteRecordIsServerOwnedOnOrdinaryScripts(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "ordinary.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedLinkWarningDataPool(t, store)
	server := NewServer(ServerConfig{Store: store})
	script := linkWriteTestScript("ordinary", "", "Accounts", "direct-import-receipt:receipt-ordinary")
	script.Metadata.Import.Source = ""
	recorded := script.Metadata.Import.Preserved[importLinkWriteMetadataKey]
	if err := store.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	stored, _, err := server.runner.GetScriptDurable("ordinary")
	if err != nil || isCredentialPreservingImport(stored.Script) {
		t.Fatalf("the stored script must be ordinary: %v", err)
	}
	edited := cloneScriptDefinition(stored.Script)
	edited.Actions[0].Target = "/edited"
	edited.Metadata.Import.Preserved[importLinkWriteMetadataKey] = "forged"
	if _, _, err := server.runner.UpdateScriptDurable(edited.ID, edited); err != nil {
		t.Fatal(err)
	}
	after, _, _ := server.runner.GetScriptDurable("ordinary")
	if got := after.Script.Metadata.Import.Preserved[importLinkWriteMetadataKey]; got != recorded || after.Script.Actions[0].Target != "/edited" {
		t.Fatalf("an ordinary edit changed the record to %v", got)
	}

	handed := dsl.Script{
		Name: "Handed over", Version: "1.0.0", Protocol: "http",
		Config:      dsl.ScriptConfig{BaseURL: "https://api.example.test"},
		Actions:     []dsl.Action{{Name: "Home", Type: "request", Method: http.MethodGet, Target: "/"}},
		Metadata:    &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Preserved: map[string]any{importLinkWriteMetadataKey: "forged"}}},
		DataSources: linkWarningSources(),
	}
	response := serveLinkTestJSON(t, server, http.MethodPost, "/api/v1/scripts/import/browser-recorder/attest", map[string]any{
		"project_id": storage.DefaultProjectID, "scripts": []dsl.Script{handed},
	})
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), importLinkWriteMetadataKey) || strings.Contains(response.Body.String(), "forged") {
		t.Fatalf("handoff = %d %.400s", response.Code, response.Body.String())
	}
}
