package api

// runtimeOverrideFieldsDescription documents RuntimeSettingsOverride.override_fields,
// whose meaning the Go type cannot express.
const runtimeOverrideFieldsDescription = "Paths this override sets, such as http.version or config.kafka.timeout_ms (the config. prefix is optional). " +
	"Empty or omitted keeps v1 semantics: every section present in the override replaces that whole section. " +
	"Non-empty applies only the listed paths over the lower layers; a listed path with no value clears what a lower layer sets. " +
	"A value at a path the list does not name is ignored and not stored; scenario saves and run creates name such paths in ignored_runtime_fields."

// applyRuntimeSettingsOverrideDocs documents the partial-override field list.
func applyRuntimeSettingsOverrideDocs(pkg, name string, schema *oasSchema) {
	if schema == nil || (pkg != "" && pkg != "api") || name != "RuntimeSettingsOverride" {
		return
	}
	if property, ok := schema.Properties["override_fields"]; ok {
		property.Description = runtimeOverrideFieldsDescription
		schema.Properties["override_fields"] = property
	}
}
