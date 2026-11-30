package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
	"gopkg.in/yaml.v3"
)

// nestedCapabilityRow is a plan entry row whose appium.capabilities value
// nests levels objects deep, ending in a credential-named string.
func nestedCapabilityRow(levels int) string {
	var builder strings.Builder
	builder.WriteString(`{"appium":{"capabilities":`)
	for range levels {
		builder.WriteString(`{"a":`)
	}
	builder.WriteString(`{"accessKey":"hunter2","note":"{{secret.KEEP}}"}`)
	for range levels {
		builder.WriteString(`}`)
	}
	builder.WriteString(`}}`)
	return builder.String()
}

// A plan entry row nested past the write limit is refused with a 400 naming
// the entry; a row of ordinary depth is not refused for its depth.
func TestValidateExecutionPlanRefusesDeeplyNestedRuntimeOverrides(t *testing.T) {
	status, message := validateExecutionPlanRawRow(t, nestedCapabilityRow(maxExecutionPlanRowWriteDepth+1))
	if status != http.StatusBadRequest || !strings.Contains(message, "nests deeper than") || !strings.Contains(message, "entry 1") {
		t.Fatalf("deep row validation = (%d, %q), want 400 naming the nesting limit", status, message)
	}
	shallow := `{"appium":{"capabilities":{"lt:options":{"build":{"name":"x"}}}}}`
	if _, message := validateExecutionPlanRawRow(t, shallow); strings.Contains(message, "nests deeper than") {
		t.Fatalf("shallow row refused for depth: %q", message)
	}
}

// Masking a stored row is linear in its nesting depth: a 2,000-level
// capability chain (already in storage, so the write limit does not apply)
// is masked without allocating memory quadratic in the depth, and the
// credential at the bottom is still redacted.
func TestMaskExecutionPlanRowIsLinearInNestingDepth(t *testing.T) {
	row := json.RawMessage(nestedCapabilityRow(2000))
	// Warm up lazily built caches outside the measurement.
	maskExecutionPlanRuntimeOverridesRow(json.RawMessage(nestedCapabilityRow(2)))
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	masked, changed := maskExecutionPlanRuntimeOverridesRow(row)
	runtime.ReadMemStats(&after)
	if !changed || strings.Contains(string(masked), "hunter2") || !strings.Contains(string(masked), "{{secret.KEEP}}") {
		t.Fatalf("deep row not masked (changed %v): %.200s", changed, masked)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 8<<20 {
		t.Fatalf("masking a 2000-level row allocated %d bytes, want under 8 MB", allocated)
	}
}

// The linear walk keeps each leaf's path, location and set/remove behavior.
func TestAnyMapLeavesReportsPathsAndLocations(t *testing.T) {
	values := map[string]any{
		"lt:options": map[string]any{"accessKey": "k", "list": []any{"x", map[string]any{"deep.key": "y"}}},
		"plain":      "p",
	}
	leaves := anyMapLeaves("appium.capabilities", values, "appium", "capabilities")
	type got struct {
		path, fieldPath, key string
		location             []any
		inList               bool
	}
	var report []got
	for _, leaf := range leaves {
		report = append(report, got{leaf.path, leaf.fieldPath, leaf.key, leaf.location, leaf.inAnyList})
	}
	sort.Slice(report, func(i, j int) bool { return report[i].path < report[j].path })
	want := []got{
		{`appium.capabilities.plain`, "appium.capabilities.plain", "plain", []any{"appium", "capabilities", executionPlanMapKey("plain")}, false},
		{`appium.capabilities.lt:options.accessKey`, "appium.capabilities.lt:options", "accessKey", []any{"appium", "capabilities", executionPlanMapKey("lt:options"), executionPlanMapKey("accessKey")}, false},
		{`appium.capabilities.lt:options.list.0`, "appium.capabilities.lt:options", "list", []any{"appium", "capabilities", executionPlanMapKey("lt:options"), executionPlanMapKey("list"), 0}, true},
		{`appium.capabilities.lt:options.list.1["deep.key"]`, "appium.capabilities.lt:options", "deep.key", []any{"appium", "capabilities", executionPlanMapKey("lt:options"), executionPlanMapKey("list"), 1, executionPlanMapKey("deep.key")}, true},
	}
	sort.Slice(want, func(i, j int) bool { return want[i].path < want[j].path })
	if !reflect.DeepEqual(report, want) {
		t.Fatalf("leaves = %#v\nwant %#v", report, want)
	}
	for _, leaf := range leaves {
		if leaf.path == `appium.capabilities.lt:options.accessKey` {
			leaf.set("{{secret.K}}")
			if leaf.get() != "{{secret.K}}" || values["lt:options"].(map[string]any)["accessKey"] != "{{secret.K}}" {
				t.Fatalf("set did not write through: %#v", values)
			}
			leaf.remove()
			if _, ok := values["lt:options"].(map[string]any)["accessKey"]; ok {
				t.Fatalf("remove did not delete: %#v", values)
			}
		}
	}
}

// A stored row that no longer decodes into RuntimeSettingsOverride is never
// returned verbatim: every string is redacted except references.
func TestMaskExecutionPlanRowRedactsUndecodableRow(t *testing.T) {
	row := json.RawMessage(`{"http":{"auth":{"password":"hunter2"},"request_timeout_ms":"abc"},"env":{"REF":"{{secret.X}}"}}`)
	masked, changed := maskExecutionPlanRuntimeOverridesRow(row)
	if !changed || strings.Contains(string(masked), "hunter2") || !strings.Contains(string(masked), "{{secret.X}}") {
		t.Fatalf("undecodable row mask = %s (changed %v), want redacted with the reference kept", masked, changed)
	}
	masked, changed = maskExecutionPlanRuntimeOverridesRow(json.RawMessage(`{"http":{"auth":{"password":"hunter2"}}`))
	if !changed || string(masked) != "null" {
		t.Fatalf("malformed row mask = %s (changed %v), want null", masked, changed)
	}
}

// A row stamped with a schema newer than this build is refused at run
// rather than run with the keys this build does not know dropped.
func TestBuildPlanEntryCreateRequestRefusesNewerRuntimeOverridesSchema(t *testing.T) {
	_, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, storage.ExecutionPlanEntry{
		ScenarioID:             "scenario",
		RuntimeOverrides:       json.RawMessage(`{"http":{"request_timeout_ms":1000}}`),
		RuntimeOverridesSchema: 99,
	})
	if err == nil || !strings.Contains(err.Error(), "schema 99") {
		t.Fatalf("newer-schema entry error = %v, want a refusal naming schema 99", err)
	}
}

// A plan write that echoes a schema newer than this build is refused: the
// row was written by a newer controller and this one would drop its keys.
func TestValidateExecutionPlanRefusesNewerRuntimeOverridesSchema(t *testing.T) {
	server := &Server{}
	status, message := server.validateExecutionPlan(&storage.ExecutionPlan{
		Name: "plan",
		Entries: []storage.ExecutionPlanEntry{{
			ScenarioID:             "scenario",
			RuntimeOverrides:       json.RawMessage(`{"http":{"request_timeout_ms":1000}}`),
			RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema + 1,
		}},
	})
	if status != http.StatusBadRequest || !strings.Contains(message, "schema") {
		t.Fatalf("newer-schema write = (%d, %q), want 400", status, message)
	}
}

// executionPlanSchemaKeySnapshot is every JSON key a plan entry row can set
// (top level plus java_vuser) under executionPlanRuntimeOverridesSchema. A
// key added to RuntimeSettingsOverride changes what legacy rows that carry
// it inertly would do, so it must come with a schema bump (and an entry in
// prepareExecutionPlanEntryRuntimeOverrides for older rows) and a new
// snapshot here.
var executionPlanSchemaKeySnapshot = map[int]struct{ top, javaVuser []string }{
	1: {
		top: []string{
			"appium", "auto_transactions", "base_url", "browser", "browser_config", "browser_emulation", "database", "env",
			"error_handling", "eventhubs", "grpc", "http", "iterations", "java_http", "java_vuser", "jms", "kafka", "log",
			"log_level", "network", "override_fields", "pacing", "redaction_rules", "results", "run_logic", "soap",
			"think_time", "web_runtime", "websocket",
		},
		javaVuser: []string{
			"action_timeout_ms", "additional_vm_parameters", "classpath", "dedicated_class_loader", "jdk_home",
			"jdk_selection", "jvm_sharing", "param_left_brace", "param_right_brace", "skip_parameter_evaluation",
			"startup_timeout_ms", "use_xbootclasspath", "vusers_per_jvm",
		},
	},
	2: {
		top: []string{
			"appium", "auto_transactions", "base_url", "browser", "browser_config", "browser_emulation", "database", "env",
			"error_handling", "eventhubs", "grpc", "http", "iterations", "java_http", "java_vuser", "jms", "kafka", "log",
			"log_level", "network", "override_fields", "pacing", "redaction_rules", "results", "run_logic", "soap",
			"think_time", "transaction_sla", "web_runtime", "websocket",
		},
		javaVuser: []string{
			"action_timeout_ms", "additional_vm_parameters", "classpath", "dedicated_class_loader", "jdk_home",
			"jdk_selection", "jvm_sharing", "param_left_brace", "param_right_brace", "skip_parameter_evaluation",
			"startup_timeout_ms", "use_xbootclasspath", "vusers_per_jvm",
		},
	},
}

func runtimeOverrideJSONKeys(typ reflect.Type) []string {
	fields := executionPlanJSONFields(typ)
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestRuntimeOverridesSchemaCoversEveryOverrideKey(t *testing.T) {
	snapshot, ok := executionPlanSchemaKeySnapshot[executionPlanRuntimeOverridesSchema]
	if !ok {
		t.Fatalf("no key snapshot for runtime overrides schema %d: add one", executionPlanRuntimeOverridesSchema)
	}
	top := runtimeOverrideJSONKeys(reflect.TypeOf(RuntimeSettingsOverride{}))
	field, _ := reflect.TypeOf(RuntimeSettingsOverride{}).FieldByName("JavaVuser")
	javaVuserType := field.Type
	for javaVuserType.Kind() == reflect.Pointer {
		javaVuserType = javaVuserType.Elem()
	}
	java := runtimeOverrideJSONKeys(javaVuserType)
	if !reflect.DeepEqual(top, snapshot.top) || !reflect.DeepEqual(java, snapshot.javaVuser) {
		t.Fatalf("RuntimeSettingsOverride keys changed under schema %d.\n top: %q\n java_vuser: %q\nBump executionPlanRuntimeOverridesSchema (teaching prepareExecutionPlanEntryRuntimeOverrides to drop the new keys from older rows) and record the new key set here.",
			executionPlanRuntimeOverridesSchema, top, java)
	}
}

// The schema marker is server-set, so the contract marks it readOnly on the
// plan write body and on plan reads.
func TestExecutionPlanOpenAPIMarksRuntimeOverridesSchemaReadOnly(t *testing.T) {
	data, err := GenerateOpenAPIYAML("server.go")
	if err != nil {
		t.Fatal(err)
	}
	var doc oasDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ path, method string }{{"/api/v1/execution-plans", "post"}, {"/api/v1/execution-plans/{id}", "put"}} {
		operation := doc.Paths[route.path][route.method]
		if operation.RequestBody == nil {
			t.Fatalf("%s %s has no request body", route.method, route.path)
		}
		entry := operation.RequestBody.Content["application/json"].Schema.Properties["entries"].Items
		if entry == nil {
			t.Fatalf("%s %s entries are undocumented", route.method, route.path)
		}
		schema, ok := entry.Properties["runtime_overrides_schema"]
		if !ok || !schema.ReadOnly || schema.Type != "integer" {
			t.Fatalf("%s %s runtime_overrides_schema = %#v, want a readOnly integer", route.method, route.path, schema)
		}
	}
}

// A schema-0 row (written without the marker) runs with the keys the marker
// introduced dropped, and the controller logs which ones; the keys that
// pre-date the marker (soap, override_fields) still apply.
func TestBuildPlanEntryCreateRequestLogsKeysDroppedFromSchemaZeroRows(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	req, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, storage.ExecutionPlanEntry{
		ScenarioID: "scenario",
		RuntimeOverrides: json.RawMessage(`{"kafka":{"topic":"orders"},"java_vuser":{"startup_timeout_ms":5000},` +
			`"soap":{"fault_handling":{"fail_on_fault":true}},"http":{"request_timeout_ms":1000}}`),
	})
	if err != nil {
		t.Fatalf("schema-0 entry: %v", err)
	}
	if req.RuntimeSettings == nil || req.RuntimeSettings.Kafka != nil {
		t.Fatalf("schema-0 row kept its kafka section: %+v", req.RuntimeSettings)
	}
	if req.RuntimeSettings.SOAP == nil || req.RuntimeSettings.SOAP.FaultHandling.FailOnFault == nil || !*req.RuntimeSettings.SOAP.FaultHandling.FailOnFault {
		t.Fatalf("schema-0 row lost its soap section: %+v", req.RuntimeSettings.SOAP)
	}
	logged := logs.String()
	if !strings.Contains(logged, "schema marker") || !strings.Contains(logged, "kafka") || !strings.Contains(logged, "java_vuser.startup_timeout_ms") {
		t.Fatalf("no warning naming the dropped keys: %q", logged)
	}
	if strings.Contains(logged, "soap") {
		t.Fatalf("warning names a key that still applies: %q", logged)
	}

	// A schema-0 partial row keeps soap and override_fields, which pre-date
	// the marker, and loses nothing it lists.
	logs.Reset()
	partial, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, storage.ExecutionPlanEntry{
		ScenarioID: "scenario",
		RuntimeOverrides: json.RawMessage(`{"soap":{"fault_handling":{"fail_on_fault":true}},"http":{"request_timeout_ms":1000},` +
			`"override_fields":["soap.fault_handling.fail_on_fault","http.request_timeout_ms"]}`),
	})
	if err != nil || partial.RuntimeSettings == nil || partial.RuntimeSettings.SOAP == nil || len(partial.RuntimeSettings.OverrideFields) != 2 {
		t.Fatalf("schema-0 partial row: err=%v settings=%+v", err, partial.RuntimeSettings)
	}
	if logs.Len() != 0 {
		t.Fatalf("schema-0 partial row that drops nothing logged: %q", logs.String())
	}

	// A schema-0 partial row that lists the whole java_vuser section applied
	// that section without the fields schema 1 added, so they are dropped and
	// named like a v1 row's.
	logs.Reset()
	section, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, storage.ExecutionPlanEntry{
		ScenarioID: "scenario",
		RuntimeOverrides: json.RawMessage(`{"java_vuser":{"startup_timeout_ms":5000,"param_left_brace":"<<"},` +
			`"override_fields":["config.java_vuser"]}`),
	})
	if err != nil || section.RuntimeSettings == nil || section.RuntimeSettings.JavaVuser == nil {
		t.Fatalf("schema-0 partial java_vuser row: err=%v settings=%+v", err, section.RuntimeSettings)
	}
	if jv := section.RuntimeSettings.JavaVuser; jv.StartupTimeoutMs != 0 || jv.ParamLeftBrace != "" {
		t.Fatalf("schema-0 partial row kept fields schema 1 added: %+v", jv)
	}
	logged = logs.String()
	if !strings.Contains(logged, "java_vuser.startup_timeout_ms") || !strings.Contains(logged, "java_vuser.param_left_brace") {
		t.Fatalf("no warning naming the java_vuser fields a whole-section partial row dropped: %q", logged)
	}

	// A current row drops nothing and logs nothing.
	logs.Reset()
	if _, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, storage.ExecutionPlanEntry{
		ScenarioID:             "scenario",
		RuntimeOverrides:       json.RawMessage(`{"kafka":{"topic":"orders"}}`),
		RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema,
	}); err != nil || logs.Len() != 0 {
		t.Fatalf("current-schema entry: err=%v logs=%q", err, logs.String())
	}

	// Duplicate case-variant keys inside transaction_sla.transactions must be
	// rejected on execution-plan validation just like HTTP/gRPC case-insensitive maps.
	if status, msg := validateExecutionPlanRawRow(t, `{"transaction_sla":{"transactions":{"Login":{"threshold_ms":300},"login":{"threshold_ms":500}}}}`); status != http.StatusBadRequest {
		t.Fatalf("duplicate case-variant keys in transaction_sla.transactions = (%d, %q), want 400", status, msg)
	}
	// Per-key partial overrides with invalid SLA bounds must be rejected on save,
	// while re-enabling a lower-layer disabled transaction without repeating thresholds succeeds.
	if status, msg := validateExecutionPlanRawRow(t, `{"override_fields":["transaction_sla.transactions.Checkout"],"transaction_sla":{"transactions":{"Checkout":{"threshold_ms":-1}}}}`); status != http.StatusBadRequest {
		t.Fatalf("negative threshold_ms on per-key transaction_sla plan override = (%d, %q), want 400", status, msg)
	}
	if status, msg := validateExecutionPlanRawRow(t, `{"override_fields":["transaction_sla.transactions.Checkout"],"transaction_sla":{"transactions":{"Checkout":{"disabled":false}}}}`); status != 0 || msg != "" {
		t.Fatalf("re-enabling disabled transaction on plan override = (%d, %q), want accepted (0, \"\")", status, msg)
	}
}
