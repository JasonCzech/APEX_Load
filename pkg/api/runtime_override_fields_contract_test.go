package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// An override_fields path the controller does not know is a request error
// about the path list, not a credential-protection failure.
func TestRuntimeOverrideUnknownFieldPathIsReportedAsOverrideFieldsError(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("fields-script", "Group"))
	bad := func() *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 5}, OverrideFields: []string{"nope.field"}}
	}
	assertFieldsError := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("unknown override_fields path accepted")
		}
		message := err.Error()
		if !strings.Contains(message, "override_fields") || !strings.Contains(message, `"nope.field"`) {
			t.Fatalf("error does not name override_fields and the path: %q", message)
		}
		if strings.Contains(message, "credential") {
			t.Fatalf("path error reported as a credential failure: %q", message)
		}
	}
	t.Run("scenario root", func(t *testing.T) {
		_, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "bad-root", Duration: "1m", ScenarioMode: "vuser_driven", RuntimeSettings: bad(),
			Groups: []CreateGroupEntry{{Name: "Group", ScriptID: "fields-script", VUsers: 1}}})
		assertFieldsError(t, err)
	})
	t.Run("scenario group", func(t *testing.T) {
		_, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "bad-group", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: []CreateGroupEntry{{Name: "Group", ScriptID: "fields-script", VUsers: 1, RuntimeSettings: bad()}}})
		assertFieldsError(t, err)
	})
	t.Run("run root", func(t *testing.T) {
		_, err := server.runner.CreateTest(CreateTestRequest{Name: "bad-run-root", Duration: "1m", RuntimeSettings: bad(),
			Groups: []CreateGroupEntry{{Name: "Group", ScriptID: "fields-script", VUsers: 1}}})
		assertFieldsError(t, err)
	})
	t.Run("run group", func(t *testing.T) {
		_, err := server.runner.CreateTest(CreateTestRequest{Name: "bad-run-group", Duration: "1m",
			Groups: []CreateGroupEntry{{Name: "Group", ScriptID: "fields-script", VUsers: 1, RuntimeSettings: bad()}}})
		assertFieldsError(t, err)
	})
}

// A partial row's values at paths override_fields does not list are dropped
// when the row is stored; the write still succeeds and names those paths.
func TestRuntimeOverridePartialRowNamesIgnoredUnlistedValues(t *testing.T) {
	cases := []struct {
		name string
		row  *RuntimeSettingsOverride
		want []string
	}{
		{name: "nil row", row: nil},
		{
			name: "v1 row applies every section",
			row:  &RuntimeSettingsOverride{BaseURL: "https://other.test", HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 5}},
		},
		{
			name: "unlisted base_url and think_time",
			row: &RuntimeSettingsOverride{
				HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 45000},
				BaseURL:        "https://other.test",
				ThinkTime:      &dsl.ThinkTimeConfig{Type: "fixed"},
				OverrideFields: []string{"http.request_timeout_ms"},
			},
			want: []string{"base_url", "think_time.type"},
		},
		{
			name: "explicit false at an unlisted pointer leaf",
			row: &RuntimeSettingsOverride{
				HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 45000, KeepAlive: new(bool)},
				OverrideFields: []string{"config.http.request_timeout_ms"},
			},
			want: []string{"http.keep_alive"},
		},
		{
			name: "listed section covers its leaves",
			row: &RuntimeSettingsOverride{
				HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 45000, KeepAlive: new(bool)},
				OverrideFields: []string{"http"},
			},
		},
		{
			name: "listed map key and compact aliases",
			row: &RuntimeSettingsOverride{
				HTTP:           &dsl.HTTPConfig{DefaultHeaders: map[string]string{"X-One": "1", "X-Two": "2"}},
				LogLevel:       "debug",
				Iterations:     intPtr(3),
				Env:            map[string]string{"HOST": "h"},
				OverrideFields: []string{"http.default_headers.X-One"},
			},
			want: []string{"http.default_headers.X-Two"},
		},
		{
			name: "env applies whole only when no env path is listed",
			row: &RuntimeSettingsOverride{
				Env:            map[string]string{"A": "1", "B": "2"},
				OverrideFields: []string{"env.A"},
			},
			want: []string{"env.B"},
		},
		{
			name: "browser_config is the browser section",
			row: &RuntimeSettingsOverride{
				BrowserConfig:  &dsl.BrowserConfig{Headless: new(bool), Engine: "firefox"},
				OverrideFields: []string{"browser_config.headless"},
			},
			want: []string{"browser.engine"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ignoredRuntimeOverrideValuePaths(tc.row); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ignored paths = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestScenarioWriteResponseNamesIgnoredRuntimeFields(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("ignored-script", "Group"))
	partial := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 45000},
		BaseURL:        "https://other.test",
		ThinkTime:      &dsl.ThinkTimeConfig{Type: "fixed"},
		OverrideFields: []string{"http.request_timeout_ms"},
	}
	request := CreateScenarioRequest{
		Name: "Ignored fields", Duration: "1m", ScenarioMode: "vuser_driven", RuntimeSettings: partial,
		Groups: []CreateGroupEntry{{Name: "Group", ScriptID: "ignored-script", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
			Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 1000},
			Log:            &dsl.LogConfig{Level: "debug"},
			OverrideFields: []string{"log.level"},
		}}},
	}
	created := idempotentCreateRequest(t, server, "/api/v1/scenarios", request, "ignored-fields-scenario")
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	var body StoredScenario
	if err := json.Unmarshal(created.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := []string{"runtime_settings.base_url", "runtime_settings.think_time.type", "groups[0].runtime_settings.pacing.type", "groups[0].runtime_settings.pacing.delay_ms"}
	if !sameStringSet(body.IgnoredRuntimeFields, want) {
		t.Fatalf("ignored_runtime_fields = %v, want %v", body.IgnoredRuntimeFields, want)
	}
	// A keyed retry replays the scenario and still names what was ignored.
	replayed := idempotentCreateRequest(t, server, "/api/v1/scenarios", request, "ignored-fields-scenario")
	var replayBody StoredScenario
	if replayed.Code != http.StatusCreated || replayed.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay status=%d replayed=%q body=%s", replayed.Code, replayed.Header().Get("Idempotent-Replayed"), replayed.Body.String())
	}
	if err := json.Unmarshal(replayed.Body.Bytes(), &replayBody); err != nil {
		t.Fatal(err)
	}
	if replayBody.ID != body.ID || !sameStringSet(replayBody.IgnoredRuntimeFields, want) {
		t.Fatalf("replayed id=%q ignored_runtime_fields = %v, want %q %v", replayBody.ID, replayBody.IgnoredRuntimeFields, body.ID, want)
	}
	stored, ok := server.runner.GetScenario(body.ID)
	if !ok || stored.RuntimeSettings == nil {
		t.Fatal("scenario not stored")
	}
	if stored.RuntimeSettings.BaseURL != "" || stored.RuntimeSettings.ThinkTime != nil {
		t.Fatalf("unlisted values were stored: base_url=%q think_time=%v", stored.RuntimeSettings.BaseURL, stored.RuntimeSettings.ThinkTime)
	}
	if stored.RuntimeSettings.HTTP == nil || stored.RuntimeSettings.HTTP.RequestTimeoutMs != 45000 {
		t.Fatalf("listed value not stored: %+v", stored.RuntimeSettings.HTTP)
	}
	if len(stored.IgnoredRuntimeFields) != 0 {
		t.Fatalf("ignored paths leaked into the stored scenario: %v", stored.IgnoredRuntimeFields)
	}

	// A save without override_fields over the stored partial row is a v1 row:
	// accepted, every section applies, nothing is reported.
	v1 := request
	v1.RuntimeSettings = &RuntimeSettingsOverride{BaseURL: "https://v1.test", HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 1000}}
	v1.Groups = []CreateGroupEntry{{Name: "Group", ScriptID: "ignored-script", VUsers: 1}}
	updated := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+body.ID, v1, created.Header().Get("ETag"))
	if updated.Code != http.StatusOK {
		t.Fatalf("v1 update status=%d body=%s", updated.Code, updated.Body.String())
	}
	var updatedBody StoredScenario
	if err := json.Unmarshal(updated.Body.Bytes(), &updatedBody); err != nil {
		t.Fatal(err)
	}
	if len(updatedBody.IgnoredRuntimeFields) != 0 {
		t.Fatalf("v1 save reported ignored paths: %v", updatedBody.IgnoredRuntimeFields)
	}
	stored, _ = server.runner.GetScenario(body.ID)
	if stored.RuntimeSettings == nil || stored.RuntimeSettings.BaseURL != "https://v1.test" || len(stored.RuntimeSettings.OverrideFields) != 0 {
		t.Fatalf("v1 save not applied with whole-section semantics: %+v", stored.RuntimeSettings)
	}
}

func TestRunCreateResponseNamesIgnoredRuntimeFields(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("ignored-run-script", "Group"))
	request := CreateTestRequest{
		Name: "Ignored run fields", Duration: "1m",
		RuntimeSettings: &RuntimeSettingsOverride{
			HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: 45000},
			BaseURL:        "https://other.test",
			OverrideFields: []string{"http.request_timeout_ms"},
		},
		Groups: []CreateGroupEntry{{Name: "Group", ScriptID: "ignored-run-script", VUsers: 1}},
	}
	type runBody struct {
		ID                   string   `json:"id"`
		IgnoredRuntimeFields []string `json:"ignored_runtime_fields"`
	}
	// The first create and a keyed retry that replays it both name what was
	// ignored.
	var first runBody
	for attempt, wantReplay := range []string{"", "true"} {
		created := idempotentCreateRequest(t, server, "/api/v1/tests", request, "ignored-fields-run")
		if created.Code != http.StatusCreated || created.Header().Get("Idempotent-Replayed") != wantReplay {
			t.Fatalf("attempt %d status=%d replayed=%q body=%s", attempt, created.Code, created.Header().Get("Idempotent-Replayed"), created.Body.String())
		}
		var body runBody
		if err := json.Unmarshal(created.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(body.IgnoredRuntimeFields, []string{"runtime_settings.base_url"}) {
			t.Fatalf("attempt %d ignored_runtime_fields = %v", attempt, body.IgnoredRuntimeFields)
		}
		if attempt == 0 {
			first = body
		} else if body.ID != first.ID {
			t.Fatalf("replay returned run %q, want %q", body.ID, first.ID)
		}
	}
}

func sameStringSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := make(map[string]int, len(want))
	for _, value := range want {
		seen[value]++
	}
	for _, value := range got {
		seen[value]--
		if seen[value] < 0 {
			return false
		}
	}
	return true
}

// Every path the ignored-value walk names is an override_fields path the
// controller accepts unchanged, so a caller can list exactly what it reports.
func TestIgnoredRuntimeOverrideValuePathsAreListableOverrideFields(t *testing.T) {
	row := &RuntimeSettingsOverride{}
	fillRuntimeOverrideForPathTest(reflect.ValueOf(row).Elem(), 0)
	row.OverrideFields = []string{"base_url"}
	paths := ignoredRuntimeOverrideValuePaths(row)
	if len(paths) < 50 {
		t.Fatalf("walk named only %d paths of a filled row: %v", len(paths), paths)
	}
	for _, path := range paths {
		canonical, err := normalizeOneRuntimeOverrideField(path)
		if err != nil {
			t.Errorf("reported path %q is not a listable override field: %v", path, err)
			continue
		}
		if canonical != path {
			t.Errorf("reported path %q normalizes to %q", path, canonical)
		}
	}
	row.OverrideFields = append(paths, "base_url")
	if leftover := ignoredRuntimeOverrideValuePaths(row); len(leftover) > 0 {
		t.Fatalf("listing every reported path still leaves %v", leftover)
	}
}

func fillRuntimeOverrideForPathTest(value reflect.Value, depth int) {
	if depth > 6 {
		return
	}
	switch value.Kind() {
	case reflect.Pointer:
		if value.Type().Elem().Kind() == reflect.Struct && value.Type().Elem().PkgPath() == "time" {
			return
		}
		value.Set(reflect.New(value.Type().Elem()))
		fillRuntimeOverrideForPathTest(value.Elem(), depth+1)
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			field := value.Type().Field(i)
			name := jsonTagName(field)
			if field.PkgPath != "" || name == "" || (depth == 0 && runtimeOverrideCompactAliasKeys[name]) {
				continue
			}
			fillRuntimeOverrideForPathTest(value.Field(i), depth+1)
		}
	case reflect.String:
		value.SetString("x")
	case reflect.Bool:
		value.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		value.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		value.SetUint(1)
	case reflect.Float32, reflect.Float64:
		value.SetFloat(1)
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String {
			return
		}
		entry := reflect.New(value.Type().Elem()).Elem()
		fillRuntimeOverrideForPathTest(entry, depth+1)
		value.Set(reflect.MakeMap(value.Type()))
		value.SetMapIndex(reflect.ValueOf("key").Convert(value.Type().Key()), entry)
	case reflect.Slice:
		value.Set(reflect.MakeSlice(value.Type(), 1, 1))
	}
}

// The plan write refusal names each typed credential path, in the number the
// path count calls for.
func TestExecutionPlanCredentialRefusalAgreesInNumberWithItsPaths(t *testing.T) {
	one := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "svc", Password: "hunter2"}}}
	err := validateExecutionPlanRuntimeOverrideSecrets(one)
	if err == nil || !strings.Contains(err.Error(), "http.auth.password must be a {{secret.NAME}} reference to a project credential;") {
		t.Fatalf("one typed credential: %v", err)
	}
	two := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "bearer", Password: "hunter2", Token: "tok-abcdef"}}}
	err = validateExecutionPlanRuntimeOverrideSecrets(two)
	if err == nil || !strings.Contains(err.Error(), "http.auth.password, http.auth.token must be {{secret.NAME}} references to project credentials;") {
		t.Fatalf("two typed credentials: %v", err)
	}
}

// A typed credential inside a capability list is refused with advice the
// caller can act on, naming the list element.
func TestRuntimeOverrideListCredentialRefusalNamesTheElementAndTheFix(t *testing.T) {
	row := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: map[string]any{
		"lt:options": map[string]any{"list": []any{map[string]any{"password": "Hunter2Plain"}}},
	}}}
	_, _, err := protectRuntimeOverrideSecrets("scope", 0, nil, row, false)
	if err == nil {
		t.Fatal("typed credential inside a list accepted")
	}
	message := err.Error()
	if !strings.Contains(message, "appium.capabilities.lt:options.list.0.password") || !strings.Contains(message, "use an exact {{secret.NAME}} reference") {
		t.Fatalf("list refusal = %q", message)
	}
	if strings.Contains(message, "Hunter2Plain") {
		t.Fatalf("list refusal echoes the value: %q", message)
	}
}

// An override that sets or names keep_pixels_after_sensitive_input is
// accepted but never applied (D-K8): the write response names it among the
// ignored runtime fields.
func TestAuthorOnlyPixelsOverrideIsNamedAsIgnored(t *testing.T) {
	keep := true
	cases := []struct {
		name  string
		root  *RuntimeSettingsOverride
		group *RuntimeSettingsOverride
		want  []string
	}{
		{name: "no appium value", root: &RuntimeSettingsOverride{BaseURL: "https://other.test"}},
		{name: "v1 row sets it", root: &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Evidence: dsl.AppiumEvidenceConfig{KeepPixelsAfterSecret: &keep}}},
			want: []string{"runtime_settings." + authorOnlyPixelsOverridePath}},
		{name: "partial row lists it", group: &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Evidence: dsl.AppiumEvidenceConfig{KeepPixelsAfterSecret: &keep}}, OverrideFields: []string{"config." + authorOnlyPixelsOverridePath}},
			want: []string{"groups[0].runtime_settings." + authorOnlyPixelsOverridePath}},
		{name: "partial row holds it unlisted", root: &RuntimeSettingsOverride{BaseURL: "https://other.test", Appium: &dsl.AppiumConfig{Evidence: dsl.AppiumEvidenceConfig{KeepPixelsAfterSecret: &keep}}, OverrideFields: []string{"base_url"}},
			want: []string{"runtime_settings." + authorOnlyPixelsOverridePath}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var groups []CreateGroupEntry
			if tc.group != nil {
				groups = []CreateGroupEntry{{Name: "Mobile", RuntimeSettings: tc.group}}
			}
			if got := ignoredRuntimeFieldsForRequest(tc.root, groups); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ignored = %v, want %v", got, tc.want)
			}
		})
	}
}
