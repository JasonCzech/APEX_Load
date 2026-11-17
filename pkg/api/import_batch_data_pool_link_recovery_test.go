package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A batch whose first attempt stored its scripts but lost the receipt
// recovers on a retry with the same operation id, also when it relinked a
// data pool link: early recovery compares against the relinked drafts.
func TestImportBatchRecoveryWithARelinkedDataPool(t *testing.T) {
	for _, variant := range []string{"none", "local", "foreign"} {
		for _, adapter := range []struct{ name, path, previewPath, profile string }{
			{"asyncapi", "/api/v1/scripts/import/asyncapi/commit-batch", "/api/v1/scripts/import/asyncapi", "asyncapi"},
			{"generic", "/api/v1/scripts/import/commit-batch", "/api/v1/scripts/import/raml", "raml"},
			{"enterprise", "/api/v1/scripts/import/enterprise-script-archive/save", "/api/v1/scripts/import/enterprise-script-archive", "loadrunner"},
		} {
			t.Run(variant+"/"+adapter.name, func(t *testing.T) {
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
				restarted := NewServer(ServerConfig{Store: sqliteOverlay(store)})
				second := post(restarted)
				if second.Code != http.StatusCreated {
					t.Errorf("retry = %d %.400s", second.Code, second.Body.String())
				}
			})
		}
	}
}
