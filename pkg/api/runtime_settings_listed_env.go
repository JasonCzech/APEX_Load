package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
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

// scenarioRequestListedEnvWithoutValue is listedRuntimeEnvWithoutValue for a
// decoded scenario request (a library bundle's), naming the row by its JSON
// path.
func scenarioRequestListedEnvWithoutValue(req CreateScenarioRequest) string {
	check := func(row *RuntimeSettingsOverride, path string) string {
		if row == nil {
			return ""
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return ""
		}
		return runtimeRowListedEnvWithoutValue(raw, path)
	}
	if refusal := check(req.RuntimeSettings, "runtime_settings"); refusal != "" {
		return refusal
	}
	for index, group := range req.Groups {
		if refusal := check(group.RuntimeSettings, "groups["+strconv.Itoa(index)+"].runtime_settings"); refusal != "" {
			return refusal
		}
	}
	return ""
}

// runtimeRowListedEnvWithoutValue checks one raw runtime settings row. A row
// that does not decode or whose override_fields do not parse is left to the
// checks that report those.
func runtimeRowListedEnvWithoutValue(raw []byte, path string) string {
	return runtimeRowListedEnvRefusal(path, runtimeRowListedEnvKeysWithoutValue(raw), nil)
}

// runtimeRowListedEnvKeysWithoutValue lists the env keys a raw runtime
// settings row's override_fields list with no env entry, in list order.
func runtimeRowListedEnvKeysWithoutValue(raw []byte) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var row RuntimeSettingsOverride
	if json.Unmarshal(raw, &row) != nil || len(row.OverrideFields) == 0 {
		return nil
	}
	normalized, err := normalizeRuntimeOverrideFields(row.OverrideFields)
	if err != nil {
		return nil
	}
	var keys []string
	for _, field := range normalized {
		if !strings.HasPrefix(field, "env.") {
			continue
		}
		key := strings.TrimPrefix(field, "env.")
		if _, ok := row.Env[key]; !ok && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// runtimeRowListedEnvRefusal is the refusal for the first of keys not in
// kept (requireListedRuntimeOverrideEnvValues' text), prefixed with path, or
// "" when every key is kept.
func runtimeRowListedEnvRefusal(path string, keys []string, kept map[string]bool) string {
	for _, key := range keys {
		if kept[key] {
			continue
		}
		refusal := requireListedRuntimeOverrideEnvValues([]string{"env." + key}, nil).Error()
		if path == "" {
			return refusal
		}
		return path + ": " + refusal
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
// plan entry rows. As with stored unknown keys, a row the stored plan
// (existing, nil on create) already holds is kept: sending back what was read
// must not fail. Each stored entry keeps one entry of the update for the same
// scenario whose listed-without-value env keys are all among its own, so an
// update can neither add such a key to a stored row nor add another entry
// carrying one. Entries are paired by a full matching, not first fit, so a
// reorder of the stored entries is accepted however their key sets nest.
func executionPlanEntryListedEnvWithoutValue(plan, existing *storage.ExecutionPlan) string {
	if plan == nil {
		return ""
	}
	stored := map[string][][]string{} // scenario ID -> each stored entry's keys
	if existing != nil {
		for _, entry := range existing.Entries {
			if keys := runtimeRowListedEnvKeysWithoutValue(entry.RuntimeOverrides); len(keys) > 0 {
				scenarioID := strings.TrimSpace(entry.ScenarioID)
				stored[scenarioID] = append(stored[scenarioID], keys)
			}
		}
	}
	// owner[scenario][j] is the update entry index stored entry j keeps, or -1.
	owner := map[string][]int{}
	for scenarioID, held := range stored {
		owner[scenarioID] = slices.Repeat([]int{-1}, len(held))
	}
	updateKeys := make([][]string, len(plan.Entries))
	for index, entry := range plan.Entries {
		updateKeys[index] = runtimeRowListedEnvKeysWithoutValue(entry.RuntimeOverrides)
	}
	covers := func(storedKeys, keys []string) bool {
		for _, key := range keys {
			if !slices.Contains(storedKeys, key) {
				return false
			}
		}
		return true
	}
	// assign finds stored entry j of the scenario for update entry u, moving
	// an earlier update entry to another stored entry when that frees one
	// (an augmenting path). It tries the closest fit first.
	var assign func(scenarioID string, u int, visited []bool) bool
	assign = func(scenarioID string, u int, visited []bool) bool {
		held := stored[scenarioID]
		candidates := make([]int, 0, len(held))
		for j, storedKeys := range held {
			if covers(storedKeys, updateKeys[u]) {
				candidates = append(candidates, j)
			}
		}
		slices.SortStableFunc(candidates, func(a, b int) int { return len(held[a]) - len(held[b]) })
		for _, j := range candidates {
			if visited[j] {
				continue
			}
			visited[j] = true
			if previous := owner[scenarioID][j]; previous < 0 || assign(scenarioID, previous, visited) {
				owner[scenarioID][j] = u
				return true
			}
		}
		return false
	}
	for index, entry := range plan.Entries {
		keys := updateKeys[index]
		if len(keys) == 0 {
			continue
		}
		scenarioID := strings.TrimSpace(entry.ScenarioID)
		held := stored[scenarioID]
		if assign(scenarioID, index, make([]bool, len(held))) {
			continue
		}
		// Name a key no free stored entry for the scenario holds when there
		// is one; otherwise (another entry carrying a stored row's key) the
		// first key.
		kept := map[string]bool{}
		for j, storedKeys := range held {
			if owner[scenarioID][j] >= 0 {
				continue
			}
			for _, key := range storedKeys {
				kept[key] = true
			}
		}
		refusal := runtimeRowListedEnvRefusal("runtime_overrides", keys, kept)
		if refusal == "" {
			refusal = runtimeRowListedEnvRefusal("runtime_overrides", keys, nil)
		}
		return fmt.Sprintf("entry %d (%s): %s", index+1, executionEntryLabel(entry), refusal)
	}
	return ""
}
