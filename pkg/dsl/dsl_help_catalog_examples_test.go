package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// helpExampleKey returns the JSON key a catalog Example fragment sets, such as
// "body" for `"body": "..."`.
func helpExampleKey(t *testing.T, example string) string {
	t.Helper()
	var fragment map[string]json.RawMessage
	if err := json.Unmarshal([]byte("{"+example+"}"), &fragment); err != nil {
		t.Fatalf("example %q is not a JSON object fragment: %v", example, err)
	}
	if len(fragment) != 1 {
		t.Fatalf("example %q sets %d keys, want 1", example, len(fragment))
	}
	for key := range fragment {
		return key
	}
	return ""
}

// helpExampleScript places one catalog Example fragment where it belongs in an
// otherwise minimal valid HTTP script. ok is false for a fragment that only
// makes sense inside a structure the script does not build.
func helpExampleScript(t *testing.T, scope, example string) (script string, ok bool) {
	t.Helper()
	const (
		config    = `"config": {"base_url": "https://shop.example.test"}`
		action    = `"name": "Example step", "type": "GET", "target": "/example"`
		extractor = `"name": "token", "type": "jsonpath", "expression": "$.token"`
	)
	wrap := func(root, cfg, act, ext string) string {
		extractors := ""
		if ext != "" {
			extractors = `, "extractors": [{` + ext + `}]`
		}
		// The {{file}} examples name this file data source.
		dataSources := `"data_sources": [{"name": "invoice_pdf", "type": "file", "file_name": "invoice.pdf", "inline_data": "JVBERi0=", "encoding": "base64"}]`
		return `{"name": "Help example", "version": "1.0", "protocol": "http"` + root + `, ` + cfg + `, ` + dataSources +
			`, "actions": [{` + act + extractors + `}]}`
	}
	key := helpExampleKey(t, example)
	switch scope {
	case "script":
		return wrap(", "+example, config, action, ""), true
	case "action":
		return wrap("", config, action+", "+example, ""), true
	case "extractor":
		return wrap("", config, action, extractor+", "+example), true
	case "data_source":
		if key == "live_table" {
			ds := `{"name": "work_queue", "type": "live_table", "pool_id": "pool-1", "pool_name": "Work queue", ` + example + `}`
			return `{"name": "Help example", "version": "1.0", "protocol": "http", ` + config + `, "data_sources": [` + ds + `], "actions": [{` + action + `}]}`, true
		}
		if key != "name" {
			ds := `{"name": "merged_parameters", "type": "csv", "first_row_header": true, "inline_data": "username,region\na,US\n", ` + example + `}`
			return `{"name": "Help example", "version": "1.0", "protocol": "http", ` + config + `, "data_sources": [` + ds + `], "actions": [{` + action + `}]}`, true
		}
	case "template":
		switch key {
		case "target", "headers", "body", "body_multipart", "body_file":
			return wrap("", config, action+", "+example, ""), true
		case "base_url":
			return wrap("", `"config": {`+example+`}`, action, ""), true
		}
	}
	return "", false
}

// Every catalog Example an author (or the AI agent, which is fed this text)
// can copy into a script must survive validation unchanged.
func TestHelpCatalogExamplesValidate(t *testing.T) {
	// Fragments that live inside a structure the minimal script does not build
	// (a parameter, an auth object, a multipart part), keyed by scope.
	notPlaceable := map[string]bool{
		"parameter.name":    true,
		"data_source.name":  true,
		"template.value":    true, // a multipart part or parameter value
		"template.password": true, // config.http.auth / step auth password
	}
	doc := HelpCatalog()
	checked := 0
	check := func(scope, key, example string) {
		if strings.TrimSpace(example) == "" {
			return
		}
		raw, ok := helpExampleScript(t, scope, example)
		if !ok {
			if !notPlaceable[scope+"."+helpExampleKey(t, example)] {
				t.Errorf("%s %q: example %q has no placement in this test; add one", scope, key, example)
			}
			return
		}
		checked++
		script, err := parseScript([]byte(raw))
		if err != nil {
			t.Errorf("%s %q: example %q does not parse: %v", scope, key, example, err)
			return
		}
		if issues := ValidateScriptIssues(script); len(issues) > 0 {
			t.Errorf("%s %q: example %q fails validation: %s", scope, key, example, strings.Join(issues, "; "))
		}
	}
	for _, kw := range doc.Keywords {
		check(kw.Scope, kw.Key, kw.Example)
	}
	for _, tpl := range doc.Templates {
		check("template", tpl.Key, tpl.Example)
	}
	if checked == 0 {
		t.Fatal("no catalog example was checked")
	}
}

// The help text for these settings once contradicted the engine. Pin the
// corrected facts so a later rewrite cannot reintroduce them.
func TestHelpCatalogMatchesEngineBehaviour(t *testing.T) {
	keyword := func(scope, key string) string {
		t.Helper()
		help, ok := LookupDSLKeywordHelp(scope, key)
		if !ok {
			t.Fatalf("no keyword help for %s.%s", scope, key)
		}
		text := help.Summary + " " + help.WhatItDoes + " " + help.Implications + " " + help.Example
		for option, note := range help.OptionNotes {
			text += " " + option + ": " + note
		}
		return text
	}
	template := func(key string) string {
		t.Helper()
		for _, tpl := range HelpCatalog().Templates {
			if tpl.Key == key {
				return tpl.Summary + " " + tpl.WhatItDoes + " " + tpl.Implications + " " + tpl.Example
			}
		}
		t.Fatalf("no template help for %s", key)
		return ""
	}
	config := func(path string) string {
		t.Helper()
		help, ok := ConfigRichHelpForPath(path)
		if !ok {
			t.Fatalf("no rich help for %s", path)
		}
		text := help.WhatItDoes + " " + help.Implications
		for option, note := range help.OptionNotes {
			text += " " + option + ": " + note
		}
		return text
	}
	forbid := func(where, text string, phrases ...string) {
		t.Helper()
		for _, phrase := range phrases {
			if strings.Contains(text, phrase) {
				t.Errorf("%s help still says %q: %s", where, phrase, text)
			}
		}
	}
	forbid("fn.random", template("fn.random"), "swap")
	forbid("fn.random_string", template("fn.random_string"), "default 12")
	forbid("fake.email", template("fake.email"), "example.com", "user-<hex>")
	forbid("fn.timestamp.iso8601", template("fn.timestamp.iso8601"), "UTC timestamp", "UTC time as")
	forbid("fn.timestamp.rfc3339", template("fn.timestamp.rfc3339"), "UTC timestamp")
	forbid("{{file}}", template("file"), `"body_file": "{{file`)
	forbid("action.think_time", keyword("action", "think_time"), "around this action", "before sending")
	forbid("action.think_time_after", keyword("action", "think_time_after"), "instead of before")
	forbid("action.type", keyword("action", "type"), "http_request", "transaction_start", "`think_time`, `control_loop`")
	forbid("action.method", keyword("action", "method"), "http_request", "soap_request")
	forbid("action.http_version", keyword("action", "http_version"), "leave unset", "HTTP/2 (`2`, `auto`)")
	forbid("action.body_file", keyword("action", "body_file"), "Avoids storing", "`{{file.<name>}}` data-source asset")
	forbid("control.op", keyword("control", "op"), "numeric equality", "non-empty value", "unset or empty")
	forbid("config_section.think_time", keyword("config_section", "think_time"), "`random`,")
	forbid("config.think_time.force", config("config.think_time.force"), "params.force", "`think_time` action")
	forbid("config.think_time.max_ms", config("config.think_time.max_ms"), "ceiling")
	forbid("config.database.driver", config("config.database.driver"), "database files")
	forbid("config.database.rollback_on_teardown", config("config.database.rollback_on_teardown"), "when an iteration ends")
	forbid("config.http.auth.username", config("config.http.auth.username"), "Use `{{data.*}}`")
	forbid("config.http.auth.token", config("config.http.auth.token"), "into a `{{var.*}}` per VUser rather")
	forbid("config.network.from", config("config.network.from"), "May use")
	forbid("config.eventhubs.partition_key", config("config.eventhubs.partition_key"), "vary with templates")

	// The think-time types the help names must all validate.
	for _, kind := range []string{"none", "recorded", "fixed", "random_percentage", "gaussian", "normal", "uniform", "exponential"} {
		if !strings.Contains(keyword("config_section", "think_time"), "`"+kind+"`") {
			t.Errorf("config_section.think_time help does not name type %q", kind)
		}
	}
}
