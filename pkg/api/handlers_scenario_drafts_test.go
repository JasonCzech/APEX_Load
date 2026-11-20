package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestScenarioDraftsSaveToTheProjectAndNeverLaunch(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	now := time.Now().UTC()
	for _, id := range []string{"draft-p", "draft-other"} {
		if err := store.SaveProject(&storage.Project{ID: id, Name: id, CreatedAt: now}); err != nil {
			t.Fatalf("SaveProject: %v", err)
		}
	}
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var reader *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		r := httptest.NewRequest(method, path, reader)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		return w
	}
	decode := func(w *httptest.ResponseRecorder) ScenarioDraftResponse {
		t.Helper()
		var out ScenarioDraftResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", w.Body, err)
		}
		return out
	}
	document := map[string]any{"version": 3, "form": map[string]any{"name": "", "groups": []any{}}, "step": "scripts"}

	// An unnamed draft with no scripts still saves to the project.
	created := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "  ", "document": document})
	if created.Code != http.StatusCreated {
		t.Fatalf("create %d %s", created.Code, created.Body)
	}
	draft := decode(created)
	if draft.Name != "Untitled scenario" || draft.Revision != 1 || draft.ProjectID != "draft-p" || !strings.HasPrefix(draft.ID, "scenario-draft-") || !strings.Contains(string(draft.Document), `"step":"scripts"`) {
		t.Fatalf("created = %+v", draft)
	}

	// The list carries no documents; another project sees nothing.
	var listed ScenarioDraftListResponse
	list := call(http.MethodGet, "/api/v1/projects/draft-p/scenario-drafts", nil)
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil || listed.Count != 1 || listed.Drafts[0].ID != draft.ID || strings.Contains(list.Body.String(), `"document"`) {
		t.Fatalf("list %d %s", list.Code, list.Body)
	}
	if other := call(http.MethodGet, "/api/v1/projects/draft-other/scenario-drafts/"+draft.ID, nil); other.Code != http.StatusNotFound {
		t.Fatalf("other project read %d", other.Code)
	}

	// Saves need the revision they were made from.
	updated := call(http.MethodPut, "/api/v1/projects/draft-p/scenario-drafts/"+draft.ID, map[string]any{"name": "Checkout peak", "document": document, "revision": 1})
	if updated.Code != http.StatusOK || decode(updated).Revision != 2 {
		t.Fatalf("update %d %s", updated.Code, updated.Body)
	}
	if stale := call(http.MethodPut, "/api/v1/projects/draft-p/scenario-drafts/"+draft.ID, map[string]any{"name": "Lost", "document": document, "revision": 1}); stale.Code != http.StatusConflict {
		t.Fatalf("stale update %d %s", stale.Code, stale.Body)
	}
	if missing := call(http.MethodPut, "/api/v1/projects/draft-p/scenario-drafts/nope", map[string]any{"name": "x", "document": document, "revision": 1}); missing.Code != http.StatusNotFound {
		t.Fatalf("missing update %d", missing.Code)
	}
	if norev := call(http.MethodPut, "/api/v1/projects/draft-p/scenario-drafts/"+draft.ID, map[string]any{"name": "x", "document": document}); norev.Code != http.StatusBadRequest {
		t.Fatalf("update without revision %d", norev.Code)
	}

	// Drafts are visible to the project, so inline credentials are refused.
	for name, form := range map[string]any{
		"runtime env":    map[string]any{"runtime_settings": map[string]any{"env": map[string]any{"API_KEY": "plain"}}},
		"header":         map[string]any{"groups": []any{map[string]any{"runtimeSettings": map[string]any{"http": map[string]any{"default_headers": map[string]any{"Authorization": "Bearer x"}}}}}},
		"url user info":  map[string]any{"runtime_settings": map[string]any{"http": map[string]any{"proxy": map[string]any{"url": "http://user:pass@proxy:8080"}}}},
		"password field": map[string]any{"password": "hunter2"},
	} {
		refused := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "x", "document": map[string]any{"version": 3, "form": form}})
		if refused.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, refused.Code, refused.Body)
		}
	}
	// Secret references and empty maps are fine.
	allowed := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "Refs", "document": map[string]any{"version": 3, "form": map[string]any{"runtime_settings": map[string]any{"env": map[string]any{"API_KEY": "{{secret.API_KEY}}"}, "headers": map[string]any{}}}}})
	if allowed.Code != http.StatusCreated {
		t.Fatalf("secret references %d %s", allowed.Code, allowed.Body)
	}
	// With the spacing the runtime accepts, too.
	spaced := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "Spaced refs", "document": map[string]any{"version": 3, "form": map[string]any{"runtime_settings": map[string]any{"env": map[string]any{"API_KEY": "{{ secret.API_KEY }}"}}}}})
	if spaced.Code != http.StatusCreated {
		t.Fatalf("spaced secret references %d %s", spaced.Code, spaced.Body)
	}
	// A bound value reference ({{secret.NAME:field}}) is a reference too, in
	// env and in a credential field.
	bound := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "Bound refs", "document": map[string]any{"version": 3, "form": map[string]any{"runtime_settings": map[string]any{"env": map[string]any{"DB_USER": "{{secret.CRM_LOGIN:username}}"}, "token": "{{ secret.CRM_LOGIN:region }}"}}}})
	if bound.Code != http.StatusCreated {
		t.Fatalf("bound value references %d %s", bound.Code, bound.Body)
	}
	malformed := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "Malformed refs", "document": map[string]any{"version": 3, "form": map[string]any{"runtime_settings": map[string]any{"env": map[string]any{"DB_USER": "{{secret.CRM_LOGIN:user:name}}"}}}}})
	if malformed.Code != http.StatusBadRequest {
		t.Fatalf("malformed bound value reference %d %s", malformed.Code, malformed.Body)
	}
	// An edit draft names a scenario of its own project, never another's.
	scenarioIDs := map[string]string{}
	for _, projectID := range []string{"draft-p", "draft-other"} {
		s.runner.StoreScript(&dsl.Script{ID: projectID + "-script", Name: "S", Protocol: "http", Version: "1.0.0", ProjectID: projectID, Actions: []dsl.Action{{Name: "a", Type: "request", Target: "/"}}})
		scenario, err := s.runner.StoreScenario(CreateScenarioRequest{Name: projectID + " scenario", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: projectID + "-script", VUsers: 1}}})
		if err != nil {
			t.Fatalf("StoreScenario(%s): %v", projectID, err)
		}
		scenarioIDs[projectID] = scenario.ID
	}
	if edit := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "Checkout changes", "scenario_id": scenarioIDs["draft-p"], "document": document}); edit.Code != http.StatusCreated || decode(edit).ScenarioID != scenarioIDs["draft-p"] || decode(edit).ScenarioName != "draft-p scenario" {
		t.Fatalf("edit draft %d %s", edit.Code, edit.Body)
	}
	if foreign := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "x", "scenario_id": scenarioIDs["draft-other"], "document": document}); foreign.Code != http.StatusBadRequest || strings.Contains(foreign.Body.String(), "draft-other scenario") {
		t.Fatalf("draft of another project's scenario %d %s", foreign.Code, foreign.Body)
	}
	// A scenario deleted since the edit began leaves the work as a new scenario's draft.
	if orphan := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "Orphan", "scenario_id": "no-such-scenario", "document": document}); orphan.Code != http.StatusCreated || decode(orphan).ScenarioID != "" {
		t.Fatalf("draft of a deleted scenario %d %s", orphan.Code, orphan.Body)
	}
	if missing := call(http.MethodPost, "/api/v1/projects/no-such-project/scenario-drafts", map[string]any{"name": "x", "document": document}); missing.Code < 400 || missing.Code >= 500 {
		t.Fatalf("draft in a missing project %d %s", missing.Code, missing.Body)
	}
	for name, body := range map[string]any{
		"not an object":       map[string]any{"name": "x", "document": []any{1}},
		"name over 200 runes": map[string]any{"name": strings.Repeat("é", 201), "document": document},
	} {
		if refused := call(http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", body); refused.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, refused.Code, refused.Body)
		}
	}

	// A delete at an older revision keeps the work saved since.
	if stale := call(http.MethodDelete, "/api/v1/projects/draft-p/scenario-drafts/"+draft.ID+"?revision=1", nil); stale.Code != http.StatusConflict {
		t.Fatalf("stale delete %d %s", stale.Code, stale.Body)
	}
	if bad := call(http.MethodDelete, "/api/v1/projects/draft-p/scenario-drafts/"+draft.ID+"?revision=x", nil); bad.Code != http.StatusBadRequest {
		t.Fatalf("delete with a bad revision %d", bad.Code)
	}
	if deleted := call(http.MethodDelete, "/api/v1/projects/draft-p/scenario-drafts/"+draft.ID+"?revision=2", nil); deleted.Code != http.StatusOK {
		t.Fatalf("delete %d %s", deleted.Code, deleted.Body)
	}
	if again := call(http.MethodDelete, "/api/v1/projects/draft-p/scenario-drafts/"+draft.ID, nil); again.Code != http.StatusNotFound {
		t.Fatalf("delete again %d", again.Code)
	}

	// A draft is not a scenario: no run can name it.
	if run := call(http.MethodPost, "/api/v1/tests", map[string]any{"scenario_id": draft.ID, "project_id": "draft-p"}); run.Code < 400 {
		t.Fatalf("a run started from a draft id: %d %s", run.Code, run.Body)
	}
}

// scenarioDraftTestCall serves one request against the draft routes.
func scenarioDraftTestCall(t *testing.T, s *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	if body == nil {
		raw = nil
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	return w
}

// scenarioDraftCredentialRows are runtime override rows as the builder writes
// them, shared with the dashboard's draft guard test.
type scenarioDraftCredentialRow struct {
	Name      string          `json:"name"`
	Row       json.RawMessage `json:"row"`
	Path      string          `json:"path"`
	Reference json.RawMessage `json:"reference"`
}

func loadScenarioDraftCredentialRows(t *testing.T) []scenarioDraftCredentialRow {
	t.Helper()
	raw, err := os.ReadFile("testdata/scenario_draft_credential_rows.json")
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	var file struct {
		Rows []scenarioDraftCredentialRow `json:"rows"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Rows) == 0 {
		t.Fatalf("decode rows: %v", err)
	}
	return file.Rows
}

func TestScenarioDraftsRefuseTypedRuntimeCredentials(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	if err := store.SaveProject(&storage.Project{ID: "draft-p", Name: "draft-p", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	forms := map[string]func(row any) map[string]any{
		"scenario": func(row any) map[string]any {
			return map[string]any{"name": "", "runtime_settings": row, "groups": []any{}}
		},
		"group": func(row any) map[string]any {
			return map[string]any{"name": "", "groups": []any{map[string]any{"name": "g", "runtimeSettings": row}}}
		},
	}
	for _, tc := range loadScenarioDraftCredentialRows(t) {
		for place, form := range forms {
			var row any
			if err := json.Unmarshal(tc.Row, &row); err != nil {
				t.Fatalf("%s: %v", tc.Name, err)
			}
			refused := scenarioDraftTestCall(t, s, http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "x", "document": map[string]any{"version": 3, "form": form(row)}})
			if refused.Code != http.StatusBadRequest || strings.Contains(refused.Body.String(), "typed-1") {
				t.Errorf("%s in the %s row: %d %s", tc.Name, place, refused.Code, refused.Body)
			} else if !strings.Contains(refused.Body.String(), tc.Path) {
				t.Errorf("%s in the %s row: the refusal does not name %s: %s", tc.Name, place, tc.Path, refused.Body)
			}
			if len(tc.Reference) == 0 {
				continue
			}
			var reference any
			if err := json.Unmarshal(tc.Reference, &reference); err != nil {
				t.Fatalf("%s: %v", tc.Name, err)
			}
			if allowed := scenarioDraftTestCall(t, s, http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "refs", "document": map[string]any{"version": 3, "form": form(reference)}}); allowed.Code != http.StatusCreated {
				t.Errorf("%s reference in the %s row: %d %s", tc.Name, place, allowed.Code, allowed.Body)
			}
		}
	}
}

func TestScenarioDraftsOfAScenarioKeepItsMaskedCredentials(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	if err := store.SaveProject(&storage.Project{ID: "draft-p", Name: "draft-p", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	s.runner.StoreScript(&dsl.Script{ID: "masked-script", Name: "S", Protocol: "http", Version: "1.0.0", ProjectID: "draft-p", Actions: []dsl.Action{{Name: "a", Type: "request", Target: "/"}}})
	scenario, err := s.runner.StoreScenario(CreateScenarioRequest{Name: "masked", ProjectID: "draft-p", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: "masked-script", VUsers: 1}}})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	// What a masked scenario read hands the builder for stored credentials.
	masked := map[string]any{
		"http":            map[string]any{"auth": map[string]any{"type": "basic", "username": "u", "password": "[REDACTED]"}, "default_headers": map[string]any{"X-Api-Key": "[REDACTED]"}, "proxy": map[string]any{"url": "http://[REDACTED]@proxy:8080"}},
		"kafka":           map[string]any{"sasl_password": "[REDACTED]", "brokers": []any{"[REDACTED]@b:9092"}},
		"env":             map[string]any{"API_KEY": "[REDACTED]"},
		"override_fields": []any{"http", "kafka", "env"},
	}
	document := map[string]any{"version": 3, "form": map[string]any{"name": "masked", "runtime_settings": masked, "groups": []any{}}}
	if linked := scenarioDraftTestCall(t, s, http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "edit", "scenario_id": scenario.ID, "document": document}); linked.Code != http.StatusCreated {
		t.Fatalf("draft of the scenario with its masked credentials: %d %s", linked.Code, linked.Body)
	}
	// Reading it back keeps the username beside the masked password: the
	// placeholder stands for the stored password, so the username is not
	// the block's only credential.
	encoded, _ := json.Marshal(document)
	if read := withholdScenarioDraftCredentials(string(encoded)); strings.Contains(read, scenarioDraftWithheldCredentialsKey) || !strings.Contains(read, `"username":"u"`) {
		t.Fatalf("read of the masked draft withheld its username: %s", read)
	}
	// A new scenario's draft has no stored values behind a placeholder.
	if unlinked := scenarioDraftTestCall(t, s, http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "new", "document": document}); unlinked.Code != http.StatusBadRequest {
		t.Fatalf("new scenario draft with placeholders: %d %s", unlinked.Code, unlinked.Body)
	}
	// A placeholder does not excuse a typed credential beside it.
	masked["kafka"].(map[string]any)["properties"] = map[string]any{"ssl.key.password": "typed-2"}
	if mixed := scenarioDraftTestCall(t, s, http.MethodPost, "/api/v1/projects/draft-p/scenario-drafts", map[string]any{"name": "edit", "scenario_id": scenario.ID, "document": document}); mixed.Code != http.StatusBadRequest || strings.Contains(mixed.Body.String(), "typed-2") {
		t.Fatalf("typed credential beside placeholders: %d %s", mixed.Code, mixed.Body)
	}
}

func TestScenarioDraftReadsWithholdTypedCredentialsStoredEarlier(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	if err := store.SaveProject(&storage.Project{ID: "draft-p", Name: "draft-p", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	// Saved before drafts refused typed protocol credentials.
	stored := `{"version":3,"form":{"name":"old","runtime_settings":{"kafka":{"sasl_password":"typed-3","brokers":["b:9092"]},"http":{"auth":{"password":"[REDACTED]"}}},"groups":[{"name":"g","runtimeSettings":{"http":{"default_header_list":[{"name":"X-Api-Key","value":"typed-4"}]}}}]}}`
	if err := store.CreateScenarioDraft(&storage.ScenarioDraft{ID: "scenario-draft-old", ProjectID: "draft-p", Name: "old", Document: stored}); err != nil {
		t.Fatalf("CreateScenarioDraft: %v", err)
	}
	read := scenarioDraftTestCall(t, s, http.MethodGet, "/api/v1/projects/draft-p/scenario-drafts/scenario-draft-old", nil)
	if read.Code != http.StatusOK || strings.Contains(read.Body.String(), "typed-3") || strings.Contains(read.Body.String(), "typed-4") {
		t.Fatalf("read %d %s", read.Code, read.Body)
	}
	var response ScenarioDraftResponse
	if err := json.Unmarshal(read.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var document struct {
		Withheld []string `json:"withheldCredentials"`
		Form     struct {
			RuntimeSettings struct {
				Kafka struct {
					Brokers []string `json:"brokers"`
				} `json:"kafka"`
				HTTP struct {
					Auth struct {
						Password string `json:"password"`
					} `json:"auth"`
				} `json:"http"`
			} `json:"runtime_settings"`
		} `json:"form"`
	}
	if err := json.Unmarshal(response.Document, &document); err != nil {
		t.Fatalf("decode document: %v", err)
	}
	want := []string{"form.groups.0.runtimeSettings.http.default_header_list.X-Api-Key", "form.runtime_settings.kafka.sasl_password"}
	if strings.Join(document.Withheld, "|") != strings.Join(want, "|") {
		t.Fatalf("withheld = %v, want %v", document.Withheld, want)
	}
	// The rest of the draft, placeholders included, is kept.
	if len(document.Form.RuntimeSettings.Kafka.Brokers) != 1 || document.Form.RuntimeSettings.HTTP.Auth.Password != "[REDACTED]" {
		t.Fatalf("document = %s", response.Document)
	}
}

// A section whose own decoder fails (config.http.quic must be an object, and
// its fields numbers) must not hide the typed credentials of the sections
// after it, on save or on read.
func TestScenarioDraftCredentialsSurviveASectionThatFailsToDecode(t *testing.T) {
	rows := map[string]string{
		"form.runtime_settings.kafka.sasl_password":                      `{"http":{"quic":{"handshake_timeout_ms":""}},"kafka":{"sasl_password":"typed-5"}}`,
		"form.runtime_settings.soap.ws_security.username_token.password": `{"http":{"quic":"x"},"soap":{"ws_security":{"username_token":{"username":"u","password":"typed-5"}}}}`,
		"form.runtime_settings.http.default_header_list.X-Api-Key":       `{"http":{"quic":"x","default_header_list":[{"name":"Accept","value":"*/*"},{"name":"X-Api-Key","value":"typed-5"}]}}`,
	}
	for path, row := range rows {
		document := `{"version":3,"form":{"name":"x","runtime_settings":` + row + `,"groups":[]}}`
		var parsed any
		if err := json.Unmarshal([]byte(document), &parsed); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if problem := scenarioDraftCredentialProblem(parsed, false); !strings.Contains(problem, path) {
			t.Errorf("save of %s: problem = %q", row, problem)
		}
		read := withholdScenarioDraftCredentials(document)
		if strings.Contains(read, "typed-5") || !strings.Contains(read, path) {
			t.Errorf("read of %s = %s", row, read)
		}
	}
}

// A draft of a scenario echoes its masked credentials inside longer strings
// (a proxy URL's user info, a query value, a cookie pair, a broker). The
// echo itself is accepted, but a credential typed into the same string as a
// placeholder is refused on save and withheld on read.
func TestScenarioDraftsRefuseATypedCredentialBesideAMaskInOneString(t *testing.T) {
	stored := &RuntimeSettingsOverride{
		BaseURL: "https://api.example.test/v1?api_key=stored-key-1",
		HTTP: &dsl.HTTPConfig{
			Proxy:          dsl.ProxyConfig{URL: "http://proxy-user:proxy-pw@proxy.example.test:8080"},
			DefaultHeaders: map[string]string{"Cookie": "session=stored-cookie-1; theme=dark"},
		},
		Kafka: &dsl.KafkaConfig{Brokers: []string{"broker-user:broker-pw@b.example.test:9092"}},
	}
	encodedMask, err := json.Marshal(maskRuntimeSettingsForEditor(stored))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encodedMask), "[REDACTED]@proxy.example.test") {
		t.Fatalf("precondition: masked row %s has no partial proxy mask", encodedMask)
	}
	document := func(edit func(row map[string]any)) map[string]any {
		var row map[string]any
		if err := json.Unmarshal(encodedMask, &row); err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			edit(row)
		}
		return map[string]any{"version": 3, "form": map[string]any{"name": "edit", "runtime_settings": row}}
	}
	if problem := scenarioDraftCredentialProblem(document(nil), true); problem != "" {
		t.Fatalf("unmodified masked echo refused: %s (row %s)", problem, encodedMask)
	}
	for name, tc := range map[string]struct {
		edit func(row map[string]any)
		path string
	}{
		"query token appended to a masked proxy url": {func(row map[string]any) {
			proxy := row["http"].(map[string]any)["proxy"].(map[string]any)
			proxy["url"] = proxy["url"].(string) + "?token=typed-secret-1"
		}, "http.proxy.url"},
		"typed pair added to a masked cookie": {func(row map[string]any) {
			headers := row["http"].(map[string]any)["default_headers"].(map[string]any)
			headers["Cookie"] = headers["Cookie"].(string) + "; auth_token=typed-secret-2"
		}, "Cookie"},
	} {
		t.Run(name, func(t *testing.T) {
			edited := document(tc.edit)
			if problem := scenarioDraftCredentialProblem(edited, true); !strings.Contains(problem, tc.path) {
				t.Fatalf("problem = %q, want the typed credential at %s refused", problem, tc.path)
			}
			encoded, _ := json.Marshal(edited)
			if read := withholdScenarioDraftCredentials(string(encoded)); strings.Contains(read, "typed-secret") || !strings.Contains(read, scenarioDraftWithheldCredentialsKey) {
				t.Fatalf("read returned the typed credential: %s", read)
			}
		})
	}
}

// A draft of a scenario whose Java VM parameters and env values are all
// masked echoes them as placeholders; that echo saves, while a typed VM
// parameter is still refused.
func TestScenarioDraftsKeepAMaskedJavaVMParameterAndEnvEcho(t *testing.T) {
	stored := &RuntimeSettingsOverride{
		JavaVuser: &RuntimeJavaVuserOverride{AdditionalVMParameters: []string{"-Dapi.token=stored-token-1"}},
		Env:       map[string]string{"API_TOKEN": "stored-env-token-1"},
	}
	encodedMask, err := json.Marshal(maskRuntimeSettingsForEditor(stored))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encodedMask), "stored-") {
		t.Fatalf("precondition: masked row %s still holds a value", encodedMask)
	}
	document := func(edit func(row map[string]any)) map[string]any {
		var row map[string]any
		if err := json.Unmarshal(encodedMask, &row); err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			edit(row)
		}
		return map[string]any{"version": 3, "form": map[string]any{"name": "edit", "groups": []any{map[string]any{"name": "g", "runtimeSettings": row}}}}
	}
	if problem := scenarioDraftCredentialProblem(document(nil), true); problem != "" {
		t.Fatalf("unchanged masked echo refused: %s (row %s)", problem, encodedMask)
	}
	typed := document(func(row map[string]any) {
		java := row["java_vuser"].(map[string]any)
		java["additional_vm_parameters"] = append(java["additional_vm_parameters"].([]any), "-Dother.token=typed-secret-3")
	})
	if problem := scenarioDraftCredentialProblem(typed, true); problem == "" {
		t.Fatal("a typed VM parameter beside the masked one was accepted")
	}
}
