package dsl

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Every pointer scalar under ScriptConfig distinguishes unset from zero, so its
// catalog row is nullable; a value leaf is not.
func TestConfigCatalogMarksEveryPointerScalarNullable(t *testing.T) {
	reflected := make(map[string]reflect.Type)
	collectScriptConfigPaths(t, reflect.TypeOf(ScriptConfig{}), "config", reflected)
	for path, goType := range reflected {
		meta, ok := ConfigFieldForPath(path)
		if !ok {
			continue // reported by the reflection coverage test
		}
		pointerScalar := goType.Kind() == reflect.Pointer && goType.Elem().Kind() != reflect.Struct &&
			goType.Elem().Kind() != reflect.Slice && goType.Elem().Kind() != reflect.Map
		if pointerScalar != meta.Nullable {
			t.Errorf("%s: Go type %v, catalog Nullable=%v", path, goType, meta.Nullable)
		}
	}
	for _, path := range []string{"config.http.max_redirects", "config.http.quic.broken_ttl_ms", "config.pacing.seed", "config.http.keep_alive"} {
		if !catalogEntry(t, path).Nullable {
			t.Errorf("%s: pointer leaf must be nullable", path)
		}
	}
}

// Numeric bounds come from the field's jsonschema tag, so a client can show the
// valid range before the save round-trip.
func TestConfigCatalogNumericBoundsFollowSchemaTags(t *testing.T) {
	ttl := catalogEntry(t, "config.http.quic.broken_ttl_ms")
	if ttl.Min == nil || *ttl.Min != 0 || ttl.Max == nil || *ttl.Max != 600000 {
		t.Fatalf("broken_ttl_ms bounds = %v..%v, want 0..600000", ttl.Min, ttl.Max)
	}
	multiplier := catalogEntry(t, "config.think_time.multiplier")
	if multiplier.Min == nil || *multiplier.Min != 0 || !multiplier.ExclusiveMin || multiplier.Max == nil || *multiplier.Max != 100 {
		t.Fatalf("think_time.multiplier bounds = %+v", multiplier)
	}
	if base := catalogEntry(t, "config.base_url"); base.Min != nil || base.Max != nil {
		t.Fatalf("string field carries numeric bounds: %+v", base)
	}
	// The bounds are served data: ConfigCatalog hands out copies.
	first := ConfigCatalog()
	for i := range first {
		if first[i].Path == "config.http.quic.broken_ttl_ms" {
			*first[i].Max = 1
		}
	}
	if again := catalogEntry(t, "config.http.quic.broken_ttl_ms"); *again.Max != 600000 {
		t.Fatalf("mutating a returned bound changed the catalog: %v", *again.Max)
	}
}

// A clear-only row is one validation refuses whenever it holds a value: the
// catalog says so, and the claim is checked against the validator.
func TestConfigCatalogClearOnlyRowsAreRejectedByValidation(t *testing.T) {
	want := []string{"config.java_http.extractor_type", "config.java_http.object_schema", "config.java_http.request_mapping", "config.kafka.properties"}
	var got []string
	for _, entry := range ConfigCatalog() {
		if entry.ClearOnly {
			got = append(got, entry.Path)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("clear-only rows = %v, want %v", got, want)
	}
	values := map[string]any{
		"config.java_http.extractor_type":  "regex",
		"config.java_http.object_schema":   "com.example.Order",
		"config.java_http.request_mapping": map[string]string{"id": "order.id"},
		"config.kafka.properties":          map[string]string{"linger.ms": "5"},
	}
	protocols := map[string]string{"java_http": "java_http", "kafka": "kafka"}
	for _, path := range want {
		section, leaf, _ := strings.Cut(strings.TrimPrefix(path, "config."), ".")
		raw, err := json.Marshal(map[string]any{
			"protocol": protocols[section],
			"config":   map[string]any{section: map[string]any{leaf: values[path]}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var script Script
		if err := json.Unmarshal(raw, &script); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		rejected := false
		for _, issue := range ValidateScriptIssues(&script) {
			if strings.Contains(issue, path) {
				rejected = true
			}
		}
		if !rejected {
			t.Errorf("%s: validation accepts a value, so the row is not clear-only", path)
		}
	}
	if description := catalogEntry(t, "config.kafka.properties").Description; strings.Contains(description, "passed to the Kafka adapter") {
		t.Errorf("kafka.properties description still claims the adapter reads it: %q", description)
	}
}

// The debug scope advertises only what a debug-session override (a
// RuntimeSettingsOverride, the scenario override path) can carry.
func TestConfigCatalogDebugScopeFollowsOverrideSections(t *testing.T) {
	for _, entry := range ConfigCatalog() {
		if slices.Contains(entry.Scopes, ConfigScopeDebug) && !scenarioOverridableConfigPath(entry.Path) {
			t.Errorf("%s: debug-scoped but a debug-session override cannot carry it", entry.Path)
		}
	}
	for _, path := range []string{"config.java_vuser.runner_command", "config.jmeter.compatibility", "config.sampler_schedules"} {
		meta, ok := ConfigFieldForPath(path)
		if !ok {
			continue
		}
		if slices.Contains(meta.Scopes, ConfigScopeDebug) {
			t.Errorf("%s: still debug-scoped: %v", path, meta.Scopes)
		}
	}
	if !slices.Contains(catalogEntry(t, "config.http.version").Scopes, ConfigScopeDebug) {
		t.Error("config.http.version lost the debug scope")
	}
}

// The script-level think_time.force is a no-op, so no override surface offers it.
func TestConfigCatalogThinkTimeForceIsNotOverridable(t *testing.T) {
	scopes := catalogEntry(t, "config.think_time.force").Scopes
	if !slices.Equal(scopes, []string{ConfigScopeImport, ConfigScopeAuthor}) {
		t.Fatalf("think_time.force scopes = %v, want [import author]", scopes)
	}
	for _, scope := range []string{ConfigScopeScenario, ConfigScopeDebug} {
		for _, entry := range ConfigCatalogForFilter("", scope) {
			if entry.Path == "config.think_time.force" {
				t.Errorf("scope %s lists config.think_time.force", scope)
			}
		}
	}
}

func TestConfigCatalogDescriptionsUseProductTerms(t *testing.T) {
	for _, entry := range ConfigCatalog() {
		for _, text := range []string{entry.Label, entry.Description} {
			if strings.Contains(strings.ToLower(text), "virtual user") {
				t.Errorf("%s: %q says virtual users; the product term is VUsers", entry.Path, text)
			}
		}
	}
	if description := catalogEntry(t, "config.http.receive_buffer_bytes").Description; strings.Contains(strings.ToLower(description), "socket") {
		t.Errorf("receive_buffer_bytes is the response body copy buffer, not a socket buffer: %q", description)
	}
	if description := catalogEntry(t, "config.pacing.quota.default_tokens").Description; !strings.Contains(description, "estimated_tokens_per_request") {
		t.Errorf("default_tokens description must name the estimate it backs: %q", description)
	}
	if description := catalogEntry(t, "config.run_logic.termination_mode").Description; !strings.Contains(strings.ToLower(description), "scenario") {
		t.Errorf("termination_mode description must say the run ends by the scenario's own termination setting: %q", description)
	}
	if description := catalogEntry(t, "config.jms.provider").Description; !strings.Contains(description, "script protocol") {
		t.Errorf("jms.provider description must say it matches the script protocol: %q", description)
	}
}

func TestConfigCatalogForFilterServesUniversalRowsAndExactJMSVariants(t *testing.T) {
	universalScenario := 0
	for _, entry := range ConfigCatalog() {
		if slices.Contains(entry.Protocols, "*") && slices.Contains(entry.Scopes, ConfigScopeScenario) {
			universalScenario++
		}
	}
	if universalScenario == 0 {
		t.Fatal("no universal scenario rows")
	}
	// sap_gui's own rows are author-only, but it is a live protocol.
	got := ConfigCatalogForFilter("sap_gui", ConfigScopeScenario)
	if len(got) != universalScenario {
		t.Errorf("sap_gui scenario: %d rows, want the %d universal ones", len(got), universalScenario)
	}
	for _, entry := range got {
		if !slices.Contains(entry.Protocols, "*") {
			t.Errorf("sap_gui scenario: unexpected protocol row %s", entry.Path)
		}
	}
	// Unknown protocols and retired ones (every bruno row is retired) get nothing.
	for _, protocol := range []string{"no-such-protocol", "bruno"} {
		if got := ConfigCatalogForFilter(protocol, ""); got != nil {
			t.Errorf("%s returned %d rows", protocol, len(got))
		}
	}
	if got := ConfigCatalogForFilter("jms-foo", ""); got != nil {
		t.Errorf("unknown jms variant returned %d rows", len(got))
	}
	has := func(entries []ConfigFieldMeta, path string) bool {
		return slices.ContainsFunc(entries, func(entry ConfigFieldMeta) bool { return entry.Path == path })
	}
	if has(ConfigCatalogForFilter("jms-ibmmq", ""), "config.jms.message_vpn") {
		t.Error("jms-ibmmq lists the Solace message VPN")
	}
	if !has(ConfigCatalogForFilter("jms-solace", ""), "config.jms.message_vpn") {
		t.Error("jms-solace lost the Solace message VPN")
	}
	bare := ConfigCatalogForFilter("jms", "")
	for _, path := range []string{"config.jms.message_vpn", "config.jms.provider", "config.jms.broker_url"} {
		if !has(bare, path) {
			t.Errorf("bare jms lost %s", path)
		}
	}
	for _, scope := range []string{"", ConfigScopeImport, ConfigScopeAuthor, ConfigScopeDebug, ConfigScopeScenario, " Scenario "} {
		if !ValidConfigScope(scope) {
			t.Errorf("ValidConfigScope(%q) = false", scope)
		}
	}
	if ValidConfigScope("bogus") {
		t.Error("ValidConfigScope(bogus) = true")
	}
}

// The import reference marker adds to the secret marker: it sits only on
// import-scope, non-secret string rows (a secret already takes only a reference).
func TestConfigCatalogImportReferenceMarkerShape(t *testing.T) {
	for _, entry := range ConfigCatalog() {
		if !entry.ImportReference {
			continue
		}
		if entry.Secret || entry.Type != ConfigFieldTypeString || !slices.Contains(entry.Scopes, ConfigScopeImport) {
			t.Errorf("%s: import_reference on a secret, non-string or non-import row", entry.Path)
		}
	}
}

// The sealed marker values are the two the API documents.
func TestConfigCatalogSealedMarkerValues(t *testing.T) {
	for _, entry := range ConfigCatalog() {
		switch entry.Sealed {
		case "", ConfigSealedAlways, ConfigSealedConditional:
		default:
			t.Errorf("%s: unknown sealed marker %q", entry.Path, entry.Sealed)
		}
		if entry.Sealed != "" && !slices.Contains(entry.Scopes, ConfigScopeScenario) {
			t.Errorf("%s: sealed marker on a row no override can carry", entry.Path)
		}
	}
	// Proxy usernames are always sealed by the override lifecycle but are not
	// credential values for import (decision: script values are not secrets).
	for _, path := range []string{"config.http.proxy.username", "config.browser.proxy.username"} {
		meta := catalogEntry(t, path)
		if meta.Sealed != ConfigSealedAlways || meta.Secret {
			t.Errorf("%s: sealed=%q secret=%v, want sealed always and not secret", path, meta.Sealed, meta.Secret)
		}
	}
}

// A group's description names the topics it holds; a topic named in one
// group's description must not live in another group.
func TestConfigGroupDescriptionsNameOnlyTheirOwnFields(t *testing.T) {
	topics := map[string]string{
		"browser identity":   "config.http.user_agent",
		"redirects":          "config.http.max_redirects",
		"cookies":            "config.http.cookies_enabled",
		"dns caching":        "config.http.dns_cache",
		"connection pooling": "config.http.max_conns_per_host",
		"timeouts":           "config.http.request_timeout_ms",
		"tls version":        "config.http.tls.min_version",
		"base target url":    "config.base_url",
	}
	for _, group := range ConfigGroups() {
		description := strings.ToLower(group.Description)
		for topic, path := range topics {
			if !strings.Contains(description, topic) {
				continue
			}
			field, ok := ConfigFieldForPath(path)
			if !ok {
				t.Fatalf("topic %q: no catalog field %s", topic, path)
			}
			if field.Group != group.ID {
				t.Errorf("group %s describes %q, but %s is in group %s", group.ID, topic, path, field.Group)
			}
		}
	}
}
