package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Writes that accept a runtime settings object refuse a key inside it that
// no runtime setting reads: encoding/json would drop it, so a credential or a
// setting the client meant to change would be lost without a word (and with
// override_fields a listed path whose value was dropped clears the setting).
// The rest of the request body stays tolerant (bodies may come from a client
// a version ahead). Stored rows are decoded leniently on read as before.

// maxReportedUnknownRuntimeSettingsKeys caps the paths one refusal names.
const maxReportedUnknownRuntimeSettingsKeys = 10

var (
	runtimeSettingsOverrideReflectType = reflect.TypeOf(RuntimeSettingsOverride{})
	jsonRawMessageReflectType          = reflect.TypeOf(json.RawMessage(nil))
	jsonUnmarshalerReflectType         = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
)

// errUnknownRuntimeSettingsKeys is a write that sent a runtime settings key
// this controller does not know; Error names each key by its JSON path.
type errUnknownRuntimeSettingsKeys struct {
	paths []string
}

func (e *errUnknownRuntimeSettingsKeys) Error() string {
	shown := e.paths
	more := ""
	if len(shown) > maxReportedUnknownRuntimeSettingsKeys {
		more = fmt.Sprintf(" (and %d more)", len(shown)-maxReportedUnknownRuntimeSettingsKeys)
		shown = shown[:maxReportedUnknownRuntimeSettingsKeys]
	}
	if len(e.paths) == 1 {
		return fmt.Sprintf("unknown runtime settings key %s: no runtime setting has that name at that place; remove it or correct its name", shown[0])
	}
	return fmt.Sprintf("unknown runtime settings keys %s%s: no runtime setting has those names at those places; remove them or correct their names", strings.Join(shown, ", "), more)
}

// unknownRuntimeSettingsKeys walks body as JSON shaped like dst and returns
// the JSON path of every key inside a runtime settings object
// (RuntimeSettingsOverride) that decoding into dst would drop. Keys outside
// runtime settings objects are not checked. Struct field names match the way
// encoding/json matches them (exact or any letter case); a type with its own
// UnmarshalJSON inside a runtime settings object decides for itself (as with
// the strict decoding of debug and replay starts).
func unknownRuntimeSettingsKeys(body []byte, dst any) []string {
	t := reflect.TypeOf(dst)
	if t == nil {
		return nil
	}
	var paths []string
	collectUnknownRuntimeSettingsKeys(bytes.TrimSpace(body), t, "", false, &paths)
	sort.Strings(paths)
	return paths
}

// unknownRuntimeSettingsOverrideKeys is unknownRuntimeSettingsKeys for a raw
// runtime settings object, its paths rooted at root.
func unknownRuntimeSettingsOverrideKeys(raw []byte, root string) []string {
	var paths []string
	collectUnknownRuntimeSettingsKeys(bytes.TrimSpace(raw), runtimeSettingsOverrideReflectType, root, true, &paths)
	sort.Strings(paths)
	return paths
}

func collectUnknownRuntimeSettingsKeys(raw []byte, t reflect.Type, path string, strict bool, paths *[]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return
	}
	if t == runtimeSettingsOverrideReflectType {
		strict = true
	}
	if !strict && !runtimeSettingsReachable(t) {
		return
	}
	if strict && t != runtimeSettingsOverrideReflectType && (t == jsonRawMessageReflectType || reflect.PointerTo(t).Implements(jsonUnmarshalerReflectType)) {
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		var object map[string]json.RawMessage
		if raw[0] != '{' || json.Unmarshal(raw, &object) != nil {
			return // a type mismatch, which ordinary decoding reports
		}
		fields := jsonStructFields(t)
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			field, ok := matchJSONStructField(fields, key)
			if !ok {
				if strict {
					*paths = append(*paths, joinRuntimeSettingsKeyPath(path, key))
				}
				continue
			}
			collectUnknownRuntimeSettingsKeys(bytes.TrimSpace(object[key]), field.typ, joinRuntimeSettingsKeyPath(path, key), strict, paths)
		}
	case reflect.Map:
		var object map[string]json.RawMessage
		if raw[0] != '{' || json.Unmarshal(raw, &object) != nil {
			return
		}
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			collectUnknownRuntimeSettingsKeys(bytes.TrimSpace(object[key]), t.Elem(), path+"["+strconv.Quote(key)+"]", strict, paths)
		}
	case reflect.Slice, reflect.Array:
		var items []json.RawMessage
		if raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
			return
		}
		for index, item := range items {
			collectUnknownRuntimeSettingsKeys(bytes.TrimSpace(item), t.Elem(), path+"["+strconv.Itoa(index)+"]", strict, paths)
		}
	}
}

func joinRuntimeSettingsKeyPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

type jsonStructField struct {
	name string
	typ  reflect.Type
}

var jsonStructFieldsCache sync.Map // reflect.Type -> []jsonStructField

// jsonStructFields lists the JSON object keys encoding/json decodes into t:
// exported fields under their tag or Go name, with an untagged embedded
// struct's fields promoted.
func jsonStructFields(t reflect.Type) []jsonStructField {
	if cached, ok := jsonStructFieldsCache.Load(t); ok {
		return cached.([]jsonStructField)
	}
	var fields []jsonStructField
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if field.Anonymous && name == "" {
			embedded := field.Type
			for embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				fields = append(fields, jsonStructFields(embedded)...)
				continue
			}
		}
		if !field.IsExported() {
			continue
		}
		if name == "" {
			name = field.Name
		}
		fields = append(fields, jsonStructField{name: name, typ: field.Type})
	}
	jsonStructFieldsCache.Store(t, fields)
	return fields
}

func matchJSONStructField(fields []jsonStructField, key string) (jsonStructField, bool) {
	for _, field := range fields {
		if field.name == key {
			return field, true
		}
	}
	for _, field := range fields {
		if strings.EqualFold(field.name, key) {
			return field, true
		}
	}
	return jsonStructField{}, false
}

var runtimeSettingsReachableCache sync.Map // reflect.Type -> bool

// runtimeSettingsReachable reports whether a value of type t can hold a
// runtime settings object, so the walk skips the rest of a large body.
func runtimeSettingsReachable(t reflect.Type) bool {
	return runtimeSettingsReachableFrom(t, map[reflect.Type]bool{})
}

func runtimeSettingsReachableFrom(t reflect.Type, visiting map[reflect.Type]bool) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == runtimeSettingsOverrideReflectType {
		return true
	}
	if cached, ok := runtimeSettingsReachableCache.Load(t); ok {
		return cached.(bool)
	}
	if visiting[t] {
		return false
	}
	visiting[t] = true
	reachable := false
	switch t.Kind() {
	case reflect.Struct:
		for _, field := range jsonStructFields(t) {
			if runtimeSettingsReachableFrom(field.typ, visiting) {
				reachable = true
				break
			}
		}
	case reflect.Map, reflect.Slice, reflect.Array:
		reachable = runtimeSettingsReachableFrom(t.Elem(), visiting)
	}
	delete(visiting, t)
	runtimeSettingsReachableCache.Store(t, reachable)
	return reachable
}

// decodeJSONBodyRefusingUnknownRuntimeSettings decodes a request body like
// decodeJSONBody, then refuses (400, naming each JSON path) a key inside any
// runtime settings object the body carries that no runtime setting reads, and
// (400, naming the object) a row that lists env.KEY with no value
// (listedRuntimeEnvWithoutValue).
func decodeJSONBodyRefusingUnknownRuntimeSettings(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r == nil || r.Body == nil {
		return decodeJSONBody(w, r, dst)
	}
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	if paths := unknownRuntimeSettingsKeys(body, dst); len(paths) > 0 {
		writeError(w, http.StatusBadRequest, (&errUnknownRuntimeSettingsKeys{paths: paths}).Error())
		return false
	}
	if refusal := listedRuntimeEnvWithoutValue(body, dst); refusal != "" {
		writeError(w, http.StatusBadRequest, refusal)
		return false
	}
	return true
}

// executionPlanEntryUnknownRuntimeKeys refuses a plan entry row holding a key
// no runtime setting reads: the row is stored as sent and every run of the
// entry would ignore the key. A key the stored plan (existing, nil on create)
// already carries in the row of an entry for the same scenario is kept: it
// was stored before writes checked keys, and sending back what was read must
// not fail. Entries have no other identity, and a reorder keeps the scenario;
// another scenario's entry cannot take the key over. It returns "" when every
// row passes, else the refusal naming the entry.
func executionPlanEntryUnknownRuntimeKeys(plan, existing *storage.ExecutionPlan) string {
	if plan == nil {
		return ""
	}
	stored := map[string]map[string]bool{} // scenario ID -> stored unknown paths
	if existing != nil {
		for _, entry := range existing.Entries {
			for _, path := range unknownRuntimeSettingsOverrideKeys(entry.RuntimeOverrides, "runtime_overrides") {
				scenarioID := strings.TrimSpace(entry.ScenarioID)
				if stored[scenarioID] == nil {
					stored[scenarioID] = map[string]bool{}
				}
				stored[scenarioID][path] = true
			}
		}
	}
	for index, entry := range plan.Entries {
		var refused []string
		kept := stored[strings.TrimSpace(entry.ScenarioID)]
		for _, path := range unknownRuntimeSettingsOverrideKeys(entry.RuntimeOverrides, "runtime_overrides") {
			if !kept[path] {
				refused = append(refused, path)
			}
		}
		if len(refused) > 0 {
			return fmt.Sprintf("entry %d (%s): %s", index+1, executionEntryLabel(entry), (&errUnknownRuntimeSettingsKeys{paths: refused}).Error())
		}
	}
	return ""
}
