package api

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
)

// A partial runtime row (non-empty override_fields) applies only the paths it
// lists. A value the client also sent at a path the list does not name is
// dropped when the row is stored. That is the partial contract, not an error,
// because a whole section sent beside a narrower list is a legitimate shape,
// but the write response names those paths (ignored_runtime_fields) so a
// caller that forgot to list one learns its value did not apply. A row
// without override_fields is a v1 row whose sections all apply, so it never
// reports anything.

// runtimeOverrideCompactAliasKeys are the top-level keys a partial row applies
// without listing them (appendImplicitCompactOverrideFields), plus the env
// map and redaction rules, which a partial row applies when present, and the
// field list itself. The env map applies whole only while no env path is
// listed; once one is, only listed keys apply, so its other keys are checked
// on their own below.
var runtimeOverrideCompactAliasKeys = map[string]bool{
	"iterations":        true,
	"log_level":         true,
	"auto_transactions": true,
	"browser":           true,
	"env":               true,
	"redaction_rules":   true,
	"override_fields":   true,
}

// ignoredRuntimeOverrideValuePaths lists, sorted, the canonical paths of
// values a partial row holds that its override_fields do not cover. It
// returns nil for a nil row, a v1 row, or a row whose list is unreadable
// (that row is refused elsewhere).
func ignoredRuntimeOverrideValuePaths(row *RuntimeSettingsOverride) []string {
	if row == nil || len(row.OverrideFields) == 0 {
		return nil
	}
	if _, err := normalizeRuntimeOverrideFields(row.OverrideFields); err != nil {
		return nil
	}
	listed := resolveEffectiveOverrideFields(row)
	covered := func(path string) bool {
		for _, field := range listed {
			if runtimeOverridePathCovers(field, path) || strings.HasPrefix(field, path+".") {
				return true
			}
		}
		return false
	}
	var ignored []string
	value := reflect.ValueOf(row).Elem()
	rowType := value.Type()
	for i := 0; i < rowType.NumField(); i++ {
		field := rowType.Field(i)
		name := jsonTagName(field)
		if field.PkgPath != "" || name == "" || runtimeOverrideCompactAliasKeys[name] {
			continue
		}
		// browser_config is the browser section of the script config.
		prefix := name
		if name == "browser_config" {
			prefix = "browser"
		}
		for _, path := range runtimeOverrideSetValuePaths(prefix, value.Field(i), false) {
			if !covered(path) {
				ignored = append(ignored, path)
			}
		}
	}
	for key := range row.Env {
		if path := "env." + key; !covered(path) {
			ignored = append(ignored, path)
		}
	}
	sort.Strings(ignored)
	return ignored
}

// runtimeOverrideSetValuePaths lists the paths under prefix that hold a value
// a client sent: a scalar that is not its zero value or that a non-nil
// pointer holds (an explicit false or 0), a non-empty list, and each key of
// a non-empty map.
func runtimeOverrideSetValuePaths(prefix string, value reflect.Value, viaPointer bool) []string {
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface:
		if value.IsNil() {
			return nil
		}
		return runtimeOverrideSetValuePaths(prefix, value.Elem(), true)
	case reflect.Struct:
		var paths []string
		valueType := value.Type()
		for i := 0; i < valueType.NumField(); i++ {
			field := valueType.Field(i)
			name := jsonTagName(field)
			if field.PkgPath != "" || name == "" {
				continue
			}
			paths = append(paths, runtimeOverrideSetValuePaths(prefix+"."+name, value.Field(i), false)...)
		}
		return paths
	case reflect.Map:
		if value.Len() == 0 {
			return nil
		}
		paths := make([]string, 0, value.Len())
		for _, key := range value.MapKeys() {
			paths = append(paths, prefix+"."+fmt.Sprint(key.Interface()))
		}
		return paths
	case reflect.Slice, reflect.Array:
		if value.Len() == 0 {
			return nil
		}
		return []string{prefix}
	default:
		if viaPointer || !value.IsZero() {
			return []string{prefix}
		}
		return nil
	}
}

// ignoredRuntimeFieldsForRequest names the ignored values of a scenario or
// run write: the root row under runtime_settings and each group's row under
// groups[N].runtime_settings.
func ignoredRuntimeFieldsForRequest(root *RuntimeSettingsOverride, groups []CreateGroupEntry) []string {
	var out []string
	for _, path := range withAuthorOnlyRuntimePaths(root, ignoredRuntimeOverrideValuePaths(root)) {
		out = append(out, "runtime_settings."+path)
	}
	for index, group := range groups {
		for _, path := range withAuthorOnlyRuntimePaths(group.RuntimeSettings, ignoredRuntimeOverrideValuePaths(group.RuntimeSettings)) {
			out = append(out, fmt.Sprintf("groups[%d].runtime_settings.%s", index, path))
		}
	}
	return out
}

// withAuthorOnlyRuntimePaths adds to ignored the author-only paths a row
// sets or names (keep_pixels_after_sensitive_input, D-K8): the row is
// stored, but no override changes them, so the write response warns that
// the value does not apply.
func withAuthorOnlyRuntimePaths(row *RuntimeSettingsOverride, ignored []string) []string {
	if row == nil || slices.Contains(ignored, authorOnlyPixelsOverridePath) {
		return ignored
	}
	named := row.Appium != nil && row.Appium.Evidence.KeepPixelsAfterSecret != nil
	for _, field := range row.OverrideFields {
		named = named || strings.TrimPrefix(strings.TrimSpace(field), "config.") == authorOnlyPixelsOverridePath
	}
	if !named {
		return ignored
	}
	ignored = append(ignored, authorOnlyPixelsOverridePath)
	sort.Strings(ignored)
	return ignored
}
