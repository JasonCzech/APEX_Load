package api

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Scenario drafts are stored and returned as written to every project viewer,
// so the runtime override rows inside one (the builder's form.runtime_settings
// and each form.groups[].runtimeSettings, and their baselineForm copies) are
// checked with the same typed-credential classifier execution plan rows use
// (executionPlanTypedCredentials): every catalog credential leaf, header,
// env value, URL and native protocol credential must be a {{secret.NAME}}
// reference. The name-list walk (scenarioDraftInlineCredential) still runs
// beside it for anything outside those rows.

// scenarioDraftRuntimeRowKeys are the keys under which the builder keeps a
// runtime override row: the scenario's (runtime_settings) and a group's
// (runtimeSettings).
var scenarioDraftRuntimeRowKeys = map[string]bool{"runtime_settings": true, "runtimeSettings": true}

// scenarioDraftWithheldCredentialsKey is the document key a draft read adds
// when it withheld typed credentials stored before drafts refused them. It
// lists where they were, so the builder can say what to re-enter.
const scenarioDraftWithheldCredentialsKey = "withheldCredentials"

// scenarioDraftRuntimeRow is one runtime override row of a draft document and
// its place in the document.
type scenarioDraftRuntimeRow struct {
	path   string
	object map[string]any
}

// scenarioDraftRuntimeRows finds the runtime override rows of a decoded
// draft document.
func scenarioDraftRuntimeRows(document any) []scenarioDraftRuntimeRow {
	type frame struct {
		path  string
		value any
	}
	var rows []scenarioDraftRuntimeRow
	stack := []frame{{value: document}}
	join := func(prefix, key string) string {
		if prefix == "" {
			return key
		}
		return prefix + "." + key
	}
	for visited := 0; len(stack) > 0 && visited <= 100_000; visited++ {
		item := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch typed := item.value.(type) {
		case []any:
			for index, child := range typed {
				stack = append(stack, frame{path: join(item.path, strconv.Itoa(index)), value: child})
			}
		case map[string]any:
			for key, child := range typed {
				path := join(item.path, key)
				if object, isObject := child.(map[string]any); isObject && scenarioDraftRuntimeRowKeys[key] {
					rows = append(rows, scenarioDraftRuntimeRow{path: path, object: object})
					continue
				}
				stack = append(stack, frame{path: path, value: child})
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].path < rows[j].path })
	return rows
}

// scenarioDraftRowCredentials classifies one runtime override row. The
// builder's form row is the wire row plus UI-only keys, so it is decoded
// leniently: a field of another shape is skipped, and the name-list walk
// still covers it. encoding/json skips a plain type mismatch but abandons the
// rest of the document when a field's own decoder fails (config.http.quic
// must be an object), so each member is decoded on its own, and a member that
// fails is decoded again member by member down to its leaves: one bad field
// never hides the credentials beside or after it.
func scenarioDraftRowCredentials(row map[string]any) []executionPlanTypedCredential {
	var found []executionPlanTypedCredential
	seen := map[string]bool{}
	var visit func(wrap func(any) any, value any, depth int)
	visit = func(wrap func(any) any, value any, depth int) {
		raw, err := json.Marshal(wrap(value))
		if err != nil {
			return
		}
		var override RuntimeSettingsOverride
		decodeErr := json.Unmarshal(raw, &override)
		for _, credential := range executionPlanTypedCredentials(&override) {
			key := fmt.Sprint(credential.location...)
			if !seen[key] {
				seen[key] = true
				found = append(found, credential)
			}
		}
		if decodeErr == nil || depth >= 32 {
			return
		}
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				key := key
				visit(func(inner any) any { return wrap(map[string]any{key: inner}) }, child, depth+1)
			}
		case []any:
			for index, child := range typed {
				index, length := index, len(typed)
				// Nulls keep the element at its index, so paths stay right.
				visit(func(inner any) any {
					elements := make([]any, length)
					elements[index] = inner
					return wrap(elements)
				}, child, depth+1)
			}
		}
	}
	keys := make([]string, 0, len(row))
	for key := range row {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		visit(func(inner any) any { return map[string]any{key: inner} }, row[key], 0)
	}
	return found
}

// withoutRedactionMasks copies a decoded document without the redaction
// placeholder a masked scenario read returns: an object member whose string
// carries it is dropped, an array string that carries it becomes empty (so
// indices stay). The placeholder carries no secret; a scenario save restores
// it from the stored row.
func withoutRedactionMasks(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if text, isString := child.(string); isString && containsRedactionSentinel(text) {
				continue
			}
			out[key] = withoutRedactionMasks(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, child := range typed {
			if text, isString := child.(string); isString && containsRedactionSentinel(text) {
				out[index] = ""
				continue
			}
			out[index] = withoutRedactionMasks(child)
		}
		return out
	default:
		return value
	}
}

// scenarioDraftStoredCredentialStandIn takes the place of a masked http.auth
// password or token when a row is classified without its placeholders: the
// placeholder stands for a stored credential, so the block's username is not
// its only credential (httpAuthUsernameIsSoleCredential).
const scenarioDraftStoredCredentialStandIn = "{{secret.REDACTED}}"

// scenarioDraftMaskPattern matches the redaction placeholder inside a string,
// raw or percent-encoded, in any case (containsRedactionSentinel).
var scenarioDraftMaskPattern = regexp.MustCompile(`(?i)\[REDACTED\]|%5BREDACTED%5D`)

// withPartialMasksAsReferences copies a decoded row with each placeholder
// inside a longer string (a masked URL userinfo or query value, a masked
// cookie pair) replaced by a reference stand-in, so the rest of the string,
// which the user may have typed into, is still classified. A string that is
// only the placeholder is dropped as withoutRedactionMasks drops it.
func withPartialMasksAsReferences(value any) any {
	partial := func(text string) (string, bool) {
		if !containsRedactionSentinel(text) {
			return text, false
		}
		replaced := scenarioDraftMaskPattern.ReplaceAllString(text, scenarioDraftStoredCredentialStandIn)
		if strings.TrimSpace(replaced) == scenarioDraftStoredCredentialStandIn || containsRedactionSentinel(replaced) {
			return "", true
		}
		return replaced, false
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if text, isString := child.(string); isString {
				replaced, drop := partial(text)
				if !drop {
					out[key] = replaced
				}
				continue
			}
			out[key] = withPartialMasksAsReferences(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, child := range typed {
			if text, isString := child.(string); isString {
				replaced, _ := partial(text)
				out[index] = replaced
				continue
			}
			out[index] = withPartialMasksAsReferences(child)
		}
		return out
	default:
		return value
	}
}

// scenarioDraftRowWithoutMasks is withoutRedactionMasks of one runtime
// override row for the credential classifier: a masked http.auth password or
// token is kept as a reference stand-in instead of dropped, and a
// placeholder inside a longer string is replaced by one
// (withPartialMasksAsReferences), so a typed credential beside it is found.
func scenarioDraftRowWithoutMasks(row map[string]any) map[string]any {
	stripped, _ := withPartialMasksAsReferences(row).(map[string]any)
	httpSection, _ := row["http"].(map[string]any)
	auth, _ := httpSection["auth"].(map[string]any)
	strippedHTTP, _ := stripped["http"].(map[string]any)
	strippedAuth, _ := strippedHTTP["auth"].(map[string]any)
	if auth == nil || strippedAuth == nil {
		return stripped
	}
	for _, key := range []string{"password", "token"} {
		if text, isString := auth[key].(string); isString && containsRedactionSentinel(text) {
			strippedAuth[key] = scenarioDraftStoredCredentialStandIn
		}
	}
	return stripped
}

// scenarioDraftTypedCredentialPaths lists the typed credentials of a draft
// document's runtime override rows, as document paths.
func scenarioDraftTypedCredentialPaths(document any) []string {
	var paths []string
	for _, row := range scenarioDraftRuntimeRows(document) {
		for _, credential := range scenarioDraftRowCredentials(row.object) {
			paths = append(paths, row.path+"."+credential.path)
		}
	}
	sort.Strings(paths)
	return paths
}

// scenarioDraftCredentialProblem says why a draft document may not be
// stored, or "" when it may. A draft that edits a scenario may echo the
// value-free redaction placeholder of that scenario's stored credentials.
func scenarioDraftCredentialProblem(document any, editsScenario bool) string {
	checked := document
	if editsScenario {
		checked = withoutRedactionMasks(document)
	}
	// The typed check first: it names the fields.
	var paths []string
	if editsScenario {
		for _, row := range scenarioDraftRuntimeRows(document) {
			for _, credential := range scenarioDraftRowCredentials(scenarioDraftRowWithoutMasks(row.object)) {
				paths = append(paths, row.path+"."+credential.path)
			}
		}
		sort.Strings(paths)
	} else {
		paths = scenarioDraftTypedCredentialPaths(checked)
	}
	if len(paths) > 0 {
		return fmt.Sprintf("drafts are visible to the whole project, so they cannot hold typed credentials (%s); use {{secret.NAME}} references to project credentials", strings.Join(paths, ", "))
	}
	return scenarioDraftInlineCredential(checked)
}

// withholdScenarioDraftCredentials blanks the typed credentials of a stored
// draft (one saved before drafts refused them) and records where they were
// under scenarioDraftWithheldCredentialsKey. It returns the document to send,
// unchanged when it holds none.
func withholdScenarioDraftCredentials(document string) string {
	var parsed any
	if json.Unmarshal([]byte(document), &parsed) != nil {
		return document
	}
	object, isObject := parsed.(map[string]any)
	if !isObject {
		return document
	}
	var withheld []string
	for _, row := range scenarioDraftRuntimeRows(object) {
		// Placeholders are not credentials; their places are left as they are.
		for _, credential := range scenarioDraftRowCredentials(scenarioDraftRowWithoutMasks(row.object)) {
			if setExecutionPlanRowValue(row.object, credential.location, "") {
				withheld = append(withheld, row.path+"."+credential.path)
			}
		}
	}
	if len(withheld) == 0 {
		return document
	}
	sort.Strings(withheld)
	object[scenarioDraftWithheldCredentialsKey] = withheld
	out, err := json.Marshal(object)
	if err != nil {
		// Never send a document whose credentials could not be withheld.
		return `{}`
	}
	return string(out)
}
