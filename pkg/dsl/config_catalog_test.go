package dsl

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func TestConfigCatalogReflectionCoverageAndInvariants(t *testing.T) {
	groups := ConfigGroups()
	if len(groups) != 7 {
		t.Fatalf("len(ConfigGroups()) = %d, want 7", len(groups))
	}
	validGroups := make(map[string]bool, len(groups))
	for _, g := range groups {
		if g.ID == "" || g.Label == "" || g.Description == "" {
			t.Fatalf("incomplete ConfigGroupMeta: %+v", g)
		}
		if !isSentenceCaseConfigLabel(g.Label) {
			t.Errorf("group %q label %q is not sentence case", g.ID, g.Label)
		}
		validGroups[g.ID] = true
	}

	validTypes := map[string]bool{
		ConfigFieldTypeString:      true,
		ConfigFieldTypeInt:         true,
		ConfigFieldTypeFloat:       true,
		ConfigFieldTypeBoolean:     true,
		ConfigFieldTypeSelect:      true,
		ConfigFieldTypeStringList:  true,
		ConfigFieldTypeKeyValueMap: true,
		ConfigFieldTypeObjectList:  true,
		ConfigFieldTypeObject:      true,
	}
	validUnits := map[string]bool{
		"":      true,
		"ms":    true,
		"s":     true,
		"bytes": true,
		"pct":   true,
	}
	validScopes := map[string]bool{
		ConfigScopeImport:   true,
		ConfigScopeAuthor:   true,
		ConfigScopeDebug:    true,
		ConfigScopeScenario: true,
	}

	catalog := ConfigCatalog()
	if len(catalog) == 0 {
		t.Fatal("ConfigCatalog() returned empty slice")
	}

	byPath := make(map[string]ConfigFieldMeta, len(catalog))
	for _, entry := range catalog {
		if entry.Path == "" || !strings.HasPrefix(entry.Path, "config.") {
			t.Errorf("invalid catalog path %q", entry.Path)
		}
		if _, dup := byPath[entry.Path]; dup {
			t.Errorf("duplicate catalog path %q", entry.Path)
		}
		byPath[entry.Path] = entry

		if !validGroups[entry.Group] {
			t.Errorf("%s: unknown group %q", entry.Path, entry.Group)
		}
		if entry.Label == "" {
			t.Errorf("%s: empty label", entry.Path)
		} else if !isSentenceCaseConfigLabel(entry.Label) {
			t.Errorf("%s: label %q is not sentence case", entry.Path, entry.Label)
		}
		if entry.ShortLabel != "" && !isSentenceCaseConfigLabel(entry.ShortLabel) {
			t.Errorf("%s: short label %q is not sentence case", entry.Path, entry.ShortLabel)
		}
		if entry.ShortLabel == entry.Label && entry.ShortLabel != "" {
			t.Errorf("%s: short label repeats the label; leave it empty", entry.Path)
		}
		if !validTypes[entry.Type] {
			t.Errorf("%s: invalid type %q", entry.Path, entry.Type)
		}
		if entry.Type == ConfigFieldTypeSelect && len(entry.Options) == 0 {
			t.Errorf("%s: select field must declare non-empty Options", entry.Path)
		}
		if !validUnits[entry.Unit] {
			t.Errorf("%s: invalid unit %q", entry.Path, entry.Unit)
		}
		if len(entry.Protocols) == 0 {
			t.Errorf("%s: empty protocols", entry.Path)
		}
		for _, s := range entry.Scopes {
			if !validScopes[s] {
				t.Errorf("%s: invalid scope %q", entry.Path, s)
			}
		}
		if strings.HasPrefix(entry.Path, "config.jmeter.") || entry.Path == "config.sampler_schedules" {
			if slices.Contains(entry.Scopes, ConfigScopeScenario) {
				t.Errorf("%s: compatibility field must not include scenario scope", entry.Path)
			}
		}
		if lookedUp, ok := ConfigFieldForPath(entry.Path); !ok || lookedUp.Path != entry.Path {
			t.Errorf("ConfigFieldForPath(%q) failed", entry.Path)
		}
	}

	reflected := make(map[string]reflect.Type)
	collectScriptConfigPaths(t, reflect.TypeOf(ScriptConfig{}), "config", reflected)
	if len(reflected) == 0 {
		t.Fatal("reflection found 0 fields on ScriptConfig")
	}

	for path, fieldType := range reflected {
		meta, ok := byPath[path]
		if !ok {
			t.Errorf("missing ConfigCatalog() entry for ScriptConfig field %s (%v)", path, fieldType)
			continue
		}
		checkCatalogFieldTypeMatchesGoType(t, path, meta, fieldType)
	}

	for path := range byPath {
		if _, ok := reflected[path]; !ok {
			t.Errorf("ConfigCatalog() entry %s does not correspond to any exported JSON field on ScriptConfig", path)
		}
	}
}

func collectScriptConfigPaths(t *testing.T, typ reflect.Type, prefix string, out map[string]reflect.Type) {
	t.Helper()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		jsonTag := field.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}
		jsonName, _, _ := strings.Cut(jsonTag, ",")
		jsonName = strings.TrimSpace(jsonName)
		if jsonName == "" {
			if field.Anonymous {
				collectScriptConfigPaths(t, field.Type, prefix, out)
			}
			continue
		}
		fullPath := prefix + "." + jsonName
		ft := field.Type
		elem := ft
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		if elem.Kind() == reflect.Struct {
			collectScriptConfigPaths(t, elem, fullPath, out)
			continue
		}
		out[fullPath] = ft
	}
}

func checkCatalogFieldTypeMatchesGoType(t *testing.T, path string, meta ConfigFieldMeta, goType reflect.Type) {
	t.Helper()
	isPtr := goType.Kind() == reflect.Pointer
	elem := goType
	for elem.Kind() == reflect.Pointer {
		elem = elem.Elem()
	}
	switch elem.Kind() {
	case reflect.Bool:
		if meta.Type != ConfigFieldTypeBoolean {
			t.Errorf("%s: Go bool must have catalog type boolean, got %q", path, meta.Type)
		}
		if isPtr != meta.TriState {
			t.Errorf("%s: Go *bool=%v must match TriState=%v", path, isPtr, meta.TriState)
		}
	case reflect.Int, reflect.Int64:
		if meta.Type != ConfigFieldTypeInt {
			t.Errorf("%s: Go int/int64 must have catalog type int, got %q", path, meta.Type)
		}
	case reflect.Float64:
		if meta.Type != ConfigFieldTypeFloat {
			t.Errorf("%s: Go float64 must have catalog type float, got %q", path, meta.Type)
		}
	case reflect.String:
		if meta.Type != ConfigFieldTypeString && meta.Type != ConfigFieldTypeSelect {
			t.Errorf("%s: Go string must have catalog type string or select, got %q", path, meta.Type)
		}
	case reflect.Slice:
		if elem.Elem().Kind() == reflect.String {
			if meta.Type != ConfigFieldTypeStringList {
				t.Errorf("%s: Go []string must have catalog type string_list, got %q", path, meta.Type)
			}
		} else if meta.Type != ConfigFieldTypeObjectList {
			t.Errorf("%s: Go slice of structs must have catalog type object_list, got %q", path, meta.Type)
		}
	case reflect.Map:
		if elem.Elem().Kind() == reflect.String {
			if meta.Type != ConfigFieldTypeKeyValueMap {
				t.Errorf("%s: Go map[string]string must have catalog type key_value_map, got %q", path, meta.Type)
			}
		} else if meta.Type != ConfigFieldTypeObject && meta.Type != ConfigFieldTypeKeyValueMap {
			t.Errorf("%s: Go map[string]any must have catalog type object or key_value_map, got %q", path, meta.Type)
		}
	default:
		t.Errorf("%s: unexpected Go kind %v", path, elem.Kind())
	}
}

var allowedLabelAcronyms = map[string]bool{
	"URL": true, "URLs": true, "HTTP": true, "HTTP/2": true, "HTTP/3": true,
	"TLS": true, "SSL": true, "mTLS": true, "QUIC": true, "TCP": true, "UDP": true,
	"IP": true, "DNS": true, "MIME": true, "HTML": true, "XML": true, "JSON": true,
	"CSV": true, "PAC": true, "NTLM": true, "W3C": true, "SOAP": true, "WS-Security": true,
	"VUser": true, "VUsers": true, "JVM": true, "JVMs": true, "JDK": true, "JAR": true,
	"Java": true, "JavaScript": true, "gRPC": true, "RPC": true, "Protobuf": true,
	"WebSocket": true, "SQL": true, "DSN": true, "LDAP": true, "DN": true, "SMTP": true,
	"Appium": true, "WebDriver": true, "HAR": true, "SLA": true, "EPT": true,
	"Salesforce": true, "Aura": true, "JWT": true, "OAuth": true, "SASL": true,
	"SAS": true, "JMS": true, "JMSReplyTo": true, "Solace": true, "VPN": true,
	"Kafka": true, "Schema": true, "Registry": true, "Event": true, "Hubs": true,
	"Hub": true, "Blob": true, "SAP": true, "GUI": true, "JMeter": true, "Bruno": true,
	"TPS": true, "NO_PROXY": true, "Windows": true,
	"SHA-256": true, "ID": true, "IDs": true, "PRNG": true, "AIMD": true, "TTL": true,
	"CA": true, "Alt-Svc": true, "User-Agent": true, "Accept-Encoding": true,
	"Accept-Language": true, "Content-Type": true, "Accept": true, "Origin": true,
	"Retry-After": true, "-Xbootclasspath": true, "(HTML)": true, "(DSN)": true,
	"Fault": true, "Playwright": true,
}

func isSentenceCaseConfigLabel(label string) bool {
	words := strings.Fields(label)
	if len(words) == 0 {
		return false
	}
	first := []rune(words[0])
	if !unicode.IsUpper(first[0]) && first[0] != '-' {
		return false
	}
	for _, word := range words[1:] {
		cleaned := strings.Trim(word, "(),:;\"'")
		if cleaned == "" || allowedLabelAcronyms[cleaned] || allowedLabelAcronyms[word] {
			continue
		}
		// Hyphenated tokens like "non-HTML" or "keep-alive"
		if strings.Contains(cleaned, "-") {
			parts := strings.Split(cleaned, "-")
			allValid := true
			for _, part := range parts {
				if part == "" || allowedLabelAcronyms[part] {
					continue
				}
				r := []rune(part)
				if unicode.IsUpper(r[0]) {
					allValid = false
					break
				}
			}
			if allValid {
				continue
			}
		}
		r := []rune(cleaned)
		if unicode.IsUpper(r[0]) {
			return false
		}
	}
	return true
}

func TestConfigCatalogForFilter(t *testing.T) {
	soapImport := ConfigCatalogForFilter("soap", ConfigScopeImport)
	if len(soapImport) == 0 {
		t.Fatal("expected SOAP import fields")
	}
	var sawSOAPFault, sawHTTPTLS, sawBaseURL bool
	for _, entry := range soapImport {
		switch entry.Path {
		case "config.soap.fault_handling.fail_on_fault":
			sawSOAPFault = true
		case "config.http.tls.max_version":
			sawHTTPTLS = true
		case "config.base_url":
			sawBaseURL = true
		case "config.kafka.brokers":
			t.Errorf("unexpected kafka field in soap filter: %s", entry.Path)
		case "config.bruno.bundle_ref":
			t.Errorf("unexpected retired bruno field in import scope: %s", entry.Path)
		}
	}
	if !sawSOAPFault || !sawHTTPTLS || !sawBaseURL {
		t.Fatalf("missing expected SOAP/shared HTTP fields: fault=%v tls=%v base_url=%v", sawSOAPFault, sawHTTPTLS, sawBaseURL)
	}

	scenarioFields := ConfigCatalogForFilter("", ConfigScopeScenario)
	for _, entry := range scenarioFields {
		if strings.HasPrefix(entry.Path, "config.jmeter.") || entry.Path == "config.sampler_schedules" {
			t.Errorf("unexpected non-scenario field %s in scenario filter", entry.Path)
		}
	}
}

func catalogPathsFor(protocol, scope string) map[string]bool {
	out := map[string]bool{}
	for _, entry := range ConfigCatalogForFilter(protocol, scope) {
		out[entry.Path] = true
	}
	return out
}

func TestConfigCatalogBaseURLFollowsValidatorAndAdapters(t *testing.T) {
	// Every protocol whose scripts the validator rejects without a base URL
	// must find the field in the catalog, and so must the browser, whose
	// adapter resolves relative navigation against it.
	for _, protocol := range []string{"http", "http/2", "https", "soap", "java_http", "websocket", "grpc", "browser"} {
		if !catalogPathsFor(protocol, "")["config.base_url"] {
			t.Errorf("ConfigCatalogForFilter(%q) is missing config.base_url", protocol)
		}
		if !protocolAllowsEmptyBaseURL(protocol) && !catalogPathsFor(protocol, ConfigScopeImport)["config.base_url"] {
			t.Errorf("import catalog for %q omits config.base_url although validation requires it", protocol)
		}
	}
	for _, protocol := range []string{"kafka", "jms-solace", "database", "network", "java_vuser", "appium"} {
		if catalogPathsFor(protocol, "")["config.base_url"] {
			t.Errorf("ConfigCatalogForFilter(%q) lists config.base_url, which that adapter never reads", protocol)
		}
	}
}

func TestConfigCatalogBrowserReadsSharedHTTPRuntimeSettings(t *testing.T) {
	browser := catalogPathsFor("browser", "")
	for _, path := range []string{
		"config.http.http_errors_as_warnings",
		"config.web_runtime.download_filters.mode",
		"config.web_runtime.download_filters.hosts",
		"config.web_runtime.network_simulation.mode",
		"config.web_runtime.network_simulation.preset",
		"config.web_runtime.network_simulation.bandwidth_kbps",
		"config.web_runtime.network_simulation.latency_ms",
		// The engine maps the new-user cache pair onto the browser's
		// per-iteration context policy.
		"config.browser_emulation.cache.new_user_each_iteration",
		"config.browser_emulation.cache.clear_cache_for_new_user",
	} {
		if !browser[path] {
			t.Errorf("browser catalog is missing %s, which the browser adapter applies", path)
		}
	}
	for _, path := range []string{"config.web_runtime.network_simulation.jitter_ms", "config.browser_emulation.cache.simulate_cache"} {
		if browser[path] {
			t.Errorf("browser catalog lists %s, which the browser adapter ignores", path)
		}
	}
}

func TestConfigCatalogLegacyHTTPSpellingsReturnHTTPFields(t *testing.T) {
	want := catalogPathsFor("http", "")
	for _, alias := range []string{"https", "web", "web_http", "HTTPS"} {
		got := catalogPathsFor(alias, "")
		if len(got) != len(want) {
			t.Errorf("ConfigCatalogForFilter(%q) returned %d fields, want the %d http fields", alias, len(got), len(want))
		}
	}
}

func TestConfigCatalogWebSocketSettingsFollowWebSocketSteps(t *testing.T) {
	stepProtocols := map[string]bool{}
	for _, spec := range AllActionSpecs() {
		if strings.HasPrefix(spec.Type, "ws_") {
			for _, p := range spec.Protocols {
				stepProtocols[p] = true
			}
		}
	}
	if len(stepProtocols) == 0 {
		t.Fatal("no ws_* actions in the action catalog")
	}
	for _, entry := range ConfigCatalogForFilter("", "") {
		if !strings.HasPrefix(entry.Path, "config.websocket.") {
			continue
		}
		got := map[string]bool{}
		for _, p := range entry.Protocols {
			got[p] = true
		}
		for p := range stepProtocols {
			if !got[p] {
				t.Errorf("%s omits protocol %q, whose scripts run ws_* steps on it", entry.Path, p)
			}
		}
		for p := range got {
			if !stepProtocols[p] {
				t.Errorf("%s lists protocol %q, which has no ws_* steps", entry.Path, p)
			}
		}
	}
	if !catalogPathsFor("http", ConfigScopeImport)["config.websocket.callback_interval_ms"] {
		t.Error("http import catalog omits config.websocket.callback_interval_ms")
	}
	if catalogPathsFor("soap", "")["config.websocket.read_timeout_ms"] {
		t.Error("soap catalog lists WebSocket settings although SOAP scripts have no ws_* steps")
	}
}

func TestConfigCatalogExchangeCaptureIsHTTPFamilyOnly(t *testing.T) {
	if catalogPathsFor("kafka", "")["config.results.message_detail.mode"] {
		t.Error("kafka catalog offers exchange capture mode, whose sampled/adaptive options the engine rejects")
	}
	if !catalogPathsFor("kafka", "")["config.results.property_analytics"] {
		t.Error("property analytics applies to every protocol")
	}
	if !catalogPathsFor("soap", "")["config.results.message_detail.mode"] {
		t.Error("soap catalog is missing exchange capture mode")
	}
}

func TestConfigCatalogCopyUsesSentenceCaseAndTheVUserTerm(t *testing.T) {
	vuserMisspelling := regexp.MustCompile(`\bVuser|\bvirtual users?\b|\bVirtual users?\b`)
	for _, entry := range ConfigCatalog() {
		if entry.Subgroup != "" {
			subgroup := entry.Subgroup
			// A subgroup may lead with a lower-case product name such as gRPC.
			if first := strings.Fields(subgroup)[0]; allowedLabelAcronyms[first] {
				subgroup = "X " + strings.Join(strings.Fields(subgroup)[1:], " ")
			}
			if !isSentenceCaseConfigLabel(subgroup) {
				t.Errorf("%s: subgroup %q is not sentence case", entry.Path, entry.Subgroup)
			}
		}
		for field, text := range map[string]string{"label": entry.Label, "short label": entry.ShortLabel, "subgroup": entry.Subgroup, "description": entry.Description} {
			if vuserMisspelling.MatchString(text) {
				t.Errorf("%s: %s %q does not use the product term VUser", entry.Path, field, text)
			}
		}
	}
	for _, group := range ConfigGroups() {
		if !isSentenceCaseConfigLabel(group.Label) {
			t.Errorf("group %s: label %q is not sentence case", group.ID, group.Label)
		}
		if vuserMisspelling.MatchString(group.Description) {
			t.Errorf("group %s: description %q does not use the product term VUser", group.ID, group.Description)
		}
	}
}

func TestConfigCatalogDescribesJavaHTTPResponseMappingAsVariableToRegex(t *testing.T) {
	entry, ok := ConfigFieldForPath("config.java_http.response_mapping")
	if !ok {
		t.Fatal("config.java_http.response_mapping is missing")
	}
	if !strings.Contains(entry.Description, "variable name") || !strings.Contains(entry.Description, "regular expression") {
		t.Errorf("response mapping description %q must say the key is a variable name and the value a regular expression", entry.Description)
	}
	if strings.Contains(entry.Description, "property path") {
		t.Errorf("response mapping description %q still calls the key a property path", entry.Description)
	}
}

func TestConfigCatalogShowsNoDefaultWhereZeroMeansUnset(t *testing.T) {
	for _, path := range []string{"config.network.port", "config.java_vuser.max_processes"} {
		entry, ok := ConfigFieldForPath(path)
		if !ok {
			t.Fatalf("%s is missing", path)
		}
		if entry.Default != nil {
			t.Errorf("%s: default %v reads as a value; zero means unset", path, entry.Default)
		}
	}
	proto, _ := ConfigFieldForPath("config.grpc.proto_files")
	if strings.Contains(proto.Description, "reflection is disabled") {
		t.Errorf("proto_files description %q says descriptor files load only without reflection; they always load at start", proto.Description)
	}
}
