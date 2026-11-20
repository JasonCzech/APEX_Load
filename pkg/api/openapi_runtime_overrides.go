package api

// runtimeOverrideFieldsDescription documents RuntimeSettingsOverride.override_fields,
// whose meaning the Go type cannot express.
const runtimeOverrideFieldsDescription = "Paths this override sets, such as http.version or config.kafka.timeout_ms (the config. prefix is optional). " +
	"Empty or omitted keeps v1 semantics: every section present in the override replaces that whole section, except web_runtime, java_vuser, the compact browser block and env, which merge the values given. " +
	"Non-empty applies only the listed paths over the lower layers; a listed path with no value clears what a lower layer sets, except that a listed websocket.reconnect with no value turns reconnect off (rows stored when reconnect was a plain boolean mean Disabled that way), and a listed env.KEY needs an env entry for KEY (without one, a request write refuses the row with 400, and library import, archive import and remote pull refuse the item as a 409 conflict and store nothing from the bundle) and \"\" clears it. " +
	"A value at a path the list does not name is ignored and not stored; scenario saves and run creates name such paths in ignored_runtime_fields. " +
	"GET /api/v1/dsl/config-catalog lists the valid paths; docs/RUNTIME_SETTINGS_PARITY.md#runtime-override-rows has the path grammar, implicit paths and layer order."

// sourceScenarioIDDescription documents CreateScenarioRequest.source_scenario_id.
const sourceScenarioIDDescription = "Copy only: the stored scenario this new scenario copies. A masked credential ([REDACTED]) in the copy's runtime rows is restored from the source's row of the same group (same script and name). " +
	"The source must be in the same project. Ignored on an update and never stored. A copy whose restored credential is retired while it is being copied is refused with 409; retry it."

// applyRuntimeSettingsOverrideDocs documents the partial-override field list
// and the scenario copy source.
func applyRuntimeSettingsOverrideDocs(pkg, name string, schema *oasSchema) {
	if schema == nil || (pkg != "" && pkg != "api") {
		return
	}
	if name == "CreateScenarioRequest" {
		if property, ok := schema.Properties["source_scenario_id"]; ok {
			property.Description = sourceScenarioIDDescription
			schema.Properties["source_scenario_id"] = property
		}
		return
	}
	if name != "RuntimeSettingsOverride" {
		return
	}
	if property, ok := schema.Properties["override_fields"]; ok {
		property.Description = runtimeOverrideFieldsDescription
		schema.Properties["override_fields"] = property
	}
}
