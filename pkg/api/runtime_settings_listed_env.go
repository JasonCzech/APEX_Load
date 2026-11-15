package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Writes refuse a runtime settings row whose override_fields lists env.KEY
// with no env entry for KEY, as debug and replay starts do
// (requireListedRuntimeOverrideEnvValues). Other listed paths with no value
// clear to an engine default, but an env template has none: the run would
// put an empty string into URLs and bodies, so a missing entry is far more
// often a forgotten value than a wish to clear. An explicit empty string
// still clears it. Stored rows are read and run as before (the run blanks
// the value).

// listedRuntimeEnvWithoutValue returns the refusal for the first runtime
// settings object in a write body (decoded into dst's type) that lists
// env.KEY with no value, naming the object's JSON path, or "".
func listedRuntimeEnvWithoutValue(body []byte, dst any) string {
	t := reflect.TypeOf(dst)
	if t == nil {
		return ""
	}
	refusal := ""
	forEachRuntimeSettingsObject(bytes.TrimSpace(body), t, "", func(path string, raw []byte) bool {
		refusal = runtimeRowListedEnvWithoutValue(raw, path)
		return refusal == ""
	})
	return refusal
}

// runtimeRowListedEnvWithoutValue checks one raw runtime settings row. A row
// that does not decode or whose override_fields do not parse is left to the
// checks that report those.
func runtimeRowListedEnvWithoutValue(raw []byte, path string) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var row RuntimeSettingsOverride
	if json.Unmarshal(raw, &row) != nil || len(row.OverrideFields) == 0 {
		return ""
	}
	normalized, err := normalizeRuntimeOverrideFields(row.OverrideFields)
	if err != nil {
		return ""
	}
	if err := requireListedRuntimeOverrideEnvValues(normalized, row.Env); err != nil {
		if path == "" {
			return err.Error()
		}
		return path + ": " + err.Error()
	}
	return ""
}

// forEachRuntimeSettingsObject calls visit with the JSON path and raw bytes of
// every runtime settings object a body of type t carries, in key order, until
// visit returns false. It walks the body as collectUnknownRuntimeSettingsKeys
// does and reports false when visit stopped it.
func forEachRuntimeSettingsObject(raw []byte, t reflect.Type, path string, visit func(path string, raw []byte) bool) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return true
	}
	if t == runtimeSettingsOverrideReflectType {
		return visit(path, raw)
	}
	if !runtimeSettingsReachable(t) {
		return true
	}
	switch t.Kind() {
	case reflect.Struct:
		var object map[string]json.RawMessage
		if raw[0] != '{' || json.Unmarshal(raw, &object) != nil {
			return true
		}
		fields := jsonStructFields(t)
		for _, key := range sortedRawKeys(object) {
			field, ok := matchJSONStructField(fields, key)
			if !ok {
				continue
			}
			if !forEachRuntimeSettingsObject(bytes.TrimSpace(object[key]), field.typ, joinRuntimeSettingsKeyPath(path, key), visit) {
				return false
			}
		}
	case reflect.Map:
		var object map[string]json.RawMessage
		if raw[0] != '{' || json.Unmarshal(raw, &object) != nil {
			return true
		}
		for _, key := range sortedRawKeys(object) {
			if !forEachRuntimeSettingsObject(bytes.TrimSpace(object[key]), t.Elem(), path+"["+strconv.Quote(key)+"]", visit) {
				return false
			}
		}
	case reflect.Slice, reflect.Array:
		var items []json.RawMessage
		if raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
			return true
		}
		for index, item := range items {
			if !forEachRuntimeSettingsObject(bytes.TrimSpace(item), t.Elem(), path+"["+strconv.Itoa(index)+"]", visit) {
				return false
			}
		}
	}
	return true
}

func sortedRawKeys(object map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// executionPlanEntryListedEnvWithoutValue is listedRuntimeEnvWithoutValue for
// plan entry rows. As with stored unknown keys, a refusal the stored plan
// (existing, nil on create) already earns on an entry for the same scenario
// is kept: sending back what was read must not fail.
func executionPlanEntryListedEnvWithoutValue(plan, existing *storage.ExecutionPlan) string {
	if plan == nil {
		return ""
	}
	stored := map[string]map[string]bool{} // scenario ID -> stored refusals
	if existing != nil {
		for _, entry := range existing.Entries {
			if refusal := runtimeRowListedEnvWithoutValue(entry.RuntimeOverrides, "runtime_overrides"); refusal != "" {
				scenarioID := strings.TrimSpace(entry.ScenarioID)
				if stored[scenarioID] == nil {
					stored[scenarioID] = map[string]bool{}
				}
				stored[scenarioID][refusal] = true
			}
		}
	}
	for index, entry := range plan.Entries {
		refusal := runtimeRowListedEnvWithoutValue(entry.RuntimeOverrides, "runtime_overrides")
		if refusal == "" || stored[strings.TrimSpace(entry.ScenarioID)][refusal] {
			continue
		}
		return fmt.Sprintf("entry %d (%s): %s", index+1, executionEntryLabel(entry), refusal)
	}
	return ""
}
