package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A batch whose first attempt stored its scripts but lost the receipt
// recovers on a retry with the same operation id, also when it relinked a
// data pool link, and whatever happened to data pools in between: the retry
// takes the links the first attempt stored, so it never answers "use a new
// operation id" (which would duplicate the committed scripts).
func TestImportBatchRecoveryWithARelinkedDataPool(t *testing.T) {
	type recoveryCase struct{ variant, change string }
	cases := []recoveryCase{{"none", ""}, {"local", ""}, {"foreign", ""}}
	for _, change := range []string{"columns", "rename", "archive", "twin"} {
		cases = append(cases, recoveryCase{"foreign", change})
	}
	cases = append(cases, recoveryCase{"missing", ""}, recoveryCase{"missing", "appear"})
	for _, test := range cases {
		variant, change := test.variant, test.change
		for _, adapter := range []struct{ name, path, previewPath, profile string }{
			{"asyncapi", "/api/v1/scripts/import/asyncapi/commit-batch", "/api/v1/scripts/import/asyncapi", "asyncapi"},
			{"generic", "/api/v1/scripts/import/commit-batch", "/api/v1/scripts/import/raml", "raml"},
			{"enterprise", "/api/v1/scripts/import/enterprise-script-archive/save", "/api/v1/scripts/import/enterprise-script-archive", "loadrunner"},
		} {
			t.Run(variant+"/"+change+"/"+adapter.name, func(t *testing.T) {
				base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer base.Close()
				if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Accounts", Columns: []string{"email"}}); err != nil {
					t.Fatal(err)
				}
				store := &failOnceDirectImportReceiptStore{SQLiteStore: base, failComplete: true}
				firstServer := NewServer(ServerConfig{Store: sqliteOverlay(store)})
				var script *dsl.Script
				switch adapter.name {
				case "asyncapi":
					script = asyncAPIBatchScriptWithCredential("Recovery", "secret-value-1")
				case "generic":
					script = genericImportBatchScriptWithCredential("Recovery", "secret-value-1")
				default:
					script = &dsl.Script{
						Name: "Recovery", Version: "1.0.0", Protocol: "http", ProjectID: storage.DefaultProjectID,
						Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: "loadrunner", Preserved: map[string]any{}}},
						Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
						Actions: []dsl.Action{{Name: "Request", Type: "request", Method: http.MethodGet, Target: "/",
							HeaderList: dsl.HeaderList{{Name: "Authorization", Value: "Bearer secret-value-1"}}}},
					}
				}
				switch variant {
				case "local":
					script.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-here", PoolName: "Accounts", Columns: []string{"email"}, Strategy: "sequential"}}
				case "foreign":
					script.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: "Accounts", Strategy: "sequential"}}
				case "missing":
					script.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: "Nowhere", Strategy: "sequential"}}
				}
				preview := firstServer.newScriptImportResponseWithSourceSecrets(
					httptest.NewRequest(http.MethodPost, adapter.previewPath, nil),
					scriptImportResponseOptions{Script: script, Scripts: []*dsl.Script{script}},
				)
				masked, ok := preview["scripts"].([]any)
				if !ok || len(masked) != 1 {
					t.Fatalf("preview scripts = %#v", preview["scripts"])
				}
				payload := map[string]any{"operation_id": "op-1", "scripts": masked}
				if adapter.name == "generic" {
					payload["source_profile"] = adapter.profile
				}
				post := func(server *Server) *httptest.ResponseRecorder {
					body, _ := json.Marshal(payload)
					request := httptest.NewRequest(http.MethodPost, adapter.path, bytes.NewReader(body))
					request.Header.Set("Content-Type", "application/json")
					response := httptest.NewRecorder()
					server.mux.ServeHTTP(response, request)
					return response
				}
				first := post(firstServer)
				if first.Code != http.StatusInternalServerError {
					t.Fatalf("first = %d %.300s", first.Code, first.Body.String())
				}
				committed := firstServer.runner.ListScriptsFiltered(storage.DefaultProjectID, nil)
				if len(committed) != 1 {
					t.Fatalf("first attempt stored %d scripts", len(committed))
				}
				firstSources := committed[0].Script.DataSources
				// The data pools change between the lost response and the retry.
				now := time.Now().UTC()
				switch change {
				case "columns":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Accounts", Columns: []string{"email", "tier"}}); err != nil {
						t.Fatal(err)
					}
				case "rename":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Customer accounts", Columns: []string{"email"}}); err != nil {
						t.Fatal(err)
					}
				case "archive":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Accounts", Columns: []string{"email"}, ArchivedAt: &now}); err != nil {
						t.Fatal(err)
					}
				case "twin":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-twin", ProjectID: storage.DefaultProjectID, Name: "accounts", Columns: []string{"email"}}); err != nil {
						t.Fatal(err)
					}
				case "appear":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-nowhere", ProjectID: storage.DefaultProjectID, Name: "Nowhere", Columns: []string{"email"}}); err != nil {
						t.Fatal(err)
					}
				}
				restarted := NewServer(ServerConfig{Store: sqliteOverlay(store)})
				second := post(restarted)
				if second.Code != http.StatusCreated {
					t.Fatalf("retry = %d %.400s", second.Code, second.Body.String())
				}
				var answer ImportBatchCommitResponse
				if err := json.Unmarshal(second.Body.Bytes(), &answer); err != nil {
					t.Fatal(err)
				}
				recovered := restarted.runner.ListScriptsFiltered(storage.DefaultProjectID, nil)
				if len(recovered) != 1 || len(answer.Scripts) != 1 || answer.Scripts[0].ID != committed[0].ID {
					t.Fatalf("retry stored %d scripts, answered %#v; want the one first committed", len(recovered), answer.Scripts)
				}
				if !reflect.DeepEqual(recovered[0].Script.DataSources, firstSources) {
					t.Fatalf("retry changed the links: %#v, first stored %#v", recovered[0].Script.DataSources, firstSources)
				}
				switch variant {
				case "foreign":
					if firstSources[0].PoolID != "pool-here" {
						t.Fatalf("first attempt did not relink by name: %#v", firstSources[0])
					}
				case "missing":
					if firstSources[0].PoolID != "" {
						t.Fatalf("first attempt linked %#v", firstSources[0])
					}
					if len(answer.Warnings) != 1 || !strings.Contains(answer.Warnings[0], `script "Recovery": dataset "users" links the data pool "Nowhere"`) {
						t.Fatalf("retry warnings = %q", answer.Warnings)
					}
				}
				if variant != "missing" && len(answer.Warnings) != 0 {
					t.Fatalf("a resolved retry warned: %q", answer.Warnings)
				}
			})
		}
	}
}

// A retry of a lost save whose entry updates a script this operation already
// wrote restores that write's links, resolved or still to choose, whatever
// happened to data pools in between: it completes instead of answering that
// the script changed.
func TestImportBatchUpdateRecoveryWithARelinkedDataPool(t *testing.T) {
	type recoveryCase struct{ variant, change string }
	cases := []recoveryCase{{"foreign", "archive"}, {"foreign", "twin"}, {"missing", "appear"}, {"missing", "rename-script"}}
	for _, test := range cases {
		for _, adapter := range []struct{ name, path, previewPath, profile string }{
			{"asyncapi", "/api/v1/scripts/import/asyncapi/commit-batch", "/api/v1/scripts/import/asyncapi", "asyncapi"},
			{"generic", "/api/v1/scripts/import/commit-batch", "/api/v1/scripts/import/raml", "raml"},
			{"enterprise", "/api/v1/scripts/import/enterprise-script-archive/save", "/api/v1/scripts/import/enterprise-script-archive", "loadrunner"},
			{"jmeter", "/api/v1/scripts/import/jmeter/save", "/api/v1/scripts/import/jmeter", "jmeter"},
		} {
			t.Run(test.variant+"/"+test.change+"/"+adapter.name, func(t *testing.T) {
				base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "u.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer base.Close()
				if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Accounts", Columns: []string{"email"}}); err != nil {
					t.Fatal(err)
				}
				store := &failOnceDirectImportReceiptStore{SQLiteStore: base}
				server := NewServer(ServerConfig{Store: sqliteOverlay(store)})
				draft := func(target string) *dsl.Script {
					var script *dsl.Script
					switch adapter.name {
					case "asyncapi":
						script = asyncAPIBatchScriptWithCredential("Updated", "secret-value-1")
					case "generic":
						script = genericImportBatchScriptWithCredential("Updated", "secret-value-1")
					default:
						script = &dsl.Script{
							Name: "Updated", Version: "1.0.0", Protocol: "http", ProjectID: storage.DefaultProjectID,
							Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: adapter.profile, Preserved: map[string]any{}}},
							Config:   dsl.ScriptConfig{BaseURL: "https://api.example.test"},
							Actions: []dsl.Action{{Name: "Request", Type: "request", Method: http.MethodGet, Target: "/",
								HeaderList: dsl.HeaderList{{Name: "Authorization", Value: "Bearer secret-value-1"}}}},
						}
					}
					script.Actions[0].Target = target
					// No credential: the retry resends the draft without a one-shot
					// capability, as a lost save of a credential-free draft does.
					script.Actions[0].HeaderList = nil
					script.Metadata.Import.Preserved[dsl.ImportSourceDocumentKey] = "source/updated.json"
					poolName := "Accounts"
					if test.variant == "missing" {
						poolName = "Nowhere"
					}
					script.DataSources = []dsl.DataSource{{Name: "users", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-elsewhere", PoolName: poolName, Strategy: "sequential"}}
					return script
				}
				payloadFor := func(script *dsl.Script, operation string, target *StoredScript) []byte {
					preview := server.newScriptImportResponseWithSourceSecrets(
						httptest.NewRequest(http.MethodPost, adapter.previewPath, nil),
						scriptImportResponseOptions{Script: script, Scripts: []*dsl.Script{script}},
					)
					payload := map[string]any{"scripts": preview["scripts"]}
					if adapter.name != "jmeter" {
						payload["operation_id"] = operation
					}
					if adapter.name == "generic" {
						payload["source_profile"] = adapter.profile
					}
					if target != nil {
						payload["update_targets"] = []any{map[string]any{"script_id": target.ID, "expected_updated_at": target.Script.UpdatedAt}}
					}
					body, _ := json.Marshal(payload)
					return body
				}
				// A retry resends the exact request.
				post := func(body []byte, operation string) *httptest.ResponseRecorder {
					request := httptest.NewRequest(http.MethodPost, adapter.path, bytes.NewReader(body))
					request.Header.Set("Content-Type", "application/json")
					if adapter.name == "jmeter" {
						request.Header.Set("Idempotency-Key", operation)
					}
					response := httptest.NewRecorder()
					server.mux.ServeHTTP(response, request)
					return response
				}
				if created := post(payloadFor(draft("/first"), "op-create", nil), "op-create"); created.Code != http.StatusCreated {
					t.Fatalf("create = %d %.400s", created.Code, created.Body.String())
				}
				scripts := server.runner.ListScriptsFiltered(storage.DefaultProjectID, nil)
				if len(scripts) != 1 {
					t.Fatalf("created %d scripts", len(scripts))
				}
				original := scripts[0]
				// The update's response is lost after it committed.
				update := payloadFor(draft("/second"), "op-update", original)
				store.claims = 0
				store.failComplete = true
				if lost := post(update, "op-update"); lost.Code != http.StatusInternalServerError {
					t.Fatalf("lost update = %d %.400s", lost.Code, lost.Body.String())
				}
				written, _, err := server.runner.GetScriptDurable(original.ID)
				if err != nil || written.Script.Actions[0].Target != "/second" {
					t.Fatalf("the update did not commit before its receipt was lost: %v", err)
				}
				firstLinks := written.Script.DataSources
				now := time.Now().UTC()
				switch test.change {
				case "archive":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-here", ProjectID: storage.DefaultProjectID, Name: "Renamed", Columns: []string{"email", "tier"}, ArchivedAt: &now}); err != nil {
						t.Fatal(err)
					}
				case "twin":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-twin", ProjectID: storage.DefaultProjectID, Name: "accounts"}); err != nil {
						t.Fatal(err)
					}
				case "appear":
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-nowhere", ProjectID: storage.DefaultProjectID, Name: "Nowhere"}); err != nil {
						t.Fatal(err)
					}
				case "rename-script":
					// Another actor renames the script this operation wrote, and a
					// data pool named like its unresolved link appears.
					renamed := cloneScriptDefinition(written.Script)
					renamed.Name = "Renamed by someone"
					if _, _, err := server.runner.UpdateScriptDurable(renamed.ID, renamed); err != nil {
						t.Fatal(err)
					}
					if err := base.SaveDataPool(&storage.SharedDataPool{ID: "pool-nowhere", ProjectID: storage.DefaultProjectID, Name: "Nowhere"}); err != nil {
						t.Fatal(err)
					}
				}
				retried := post(update, "op-update")
				if retried.Code != http.StatusCreated {
					t.Fatalf("retry = %d %.400s", retried.Code, retried.Body.String())
				}
				after, _, err := server.runner.GetScriptDurable(original.ID)
				if err != nil || !reflect.DeepEqual(after.Script.DataSources, firstLinks) {
					t.Fatalf("retry changed the links: %#v, first wrote %#v (%v)", after.Script.DataSources, firstLinks, err)
				}
				if got := len(server.runner.ListScriptsFiltered(storage.DefaultProjectID, nil)); got != 1 {
					t.Fatalf("retry left %d scripts", got)
				}
				var answer struct {
					Warnings []string `json:"warnings"`
				}
				if err := json.Unmarshal(retried.Body.Bytes(), &answer); err != nil {
					t.Fatal(err)
				}
				if answer.Warnings == nil {
					t.Fatalf("warnings must always be a list: %s", retried.Body.String())
				}
				if (test.variant == "missing") != (len(answer.Warnings) == 1) {
					t.Fatalf("warnings = %q", answer.Warnings)
				}
			})
		}
	}
}
