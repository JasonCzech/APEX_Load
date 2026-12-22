package dsl

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/protocol/browsercontract"
	"github.com/jasonczech/apexload/pkg/protocol/httpcontract"
)

func catalogEntry(t *testing.T, path string) ConfigFieldMeta {
	t.Helper()
	meta, ok := ConfigFieldForPath(path)
	if !ok {
		t.Fatalf("missing catalog entry %s", path)
	}
	return meta
}

func flattenDefaultConfig(prefix string, node any, out map[string]any) {
	switch typed := node.(type) {
	case map[string]any:
		for key, value := range typed {
			flattenDefaultConfig(prefix+"."+key, value, out)
		}
	default:
		out[prefix] = typed
	}
}

// Every concrete value DefaultScriptConfig states (the runtime's own defaults,
// served by /api/v1/dsl/config-defaults) must be the catalog default too.
func TestConfigCatalogDefaultsMatchDefaultScriptConfig(t *testing.T) {
	raw, err := json.Marshal(DefaultScriptConfig())
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	leaves := map[string]any{}
	flattenDefaultConfig("config", tree, leaves)
	checked := 0
	for path, want := range leaves {
		meta, ok := ConfigFieldForPath(path)
		// An empty string is the unset zero value, not a stated default. An
		// unset orientation follows the device profile, so landscape is only
		// the fallback when no profile names one.
		if !ok || want == "" || path == "config.browser.orientation" {
			continue
		}
		checked++
		if fmt.Sprint(meta.Default) != fmt.Sprint(want) {
			t.Errorf("%s: catalog Default %v, DefaultScriptConfig %v", path, meta.Default, want)
		}
	}
	if checked < 10 {
		t.Fatalf("compared only %d DefaultScriptConfig leaves", checked)
	}
}

func TestConfigCatalogDefaultsMatchRuntimeBehavior(t *testing.T) {
	for _, tc := range []struct {
		path string
		want any
	}{
		{"config.http.max_idle_conns", httpcontract.DefaultMaxIdleConns},
		{"config.http.traceparent_sampled", true},
		{"config.soap.fault_handling.fail_on_fault", false},
		// The WebSocket adapter reconnects when the key is absent
		// (pkg/protocol/websocket boolConfigDefault(..., true)).
		{"config.websocket.reconnect", true},
		{"config.browser.viewport.width", browsercontract.DefaultViewportWidth},
		{"config.browser.viewport.height", browsercontract.DefaultViewportHeight},
		// Unset means a behaviour no explicit value reproduces, so the catalog
		// must not state one: automatic HTTP version, proxy URL routing,
		// content-bearing HTML discovery, headers the runtime never sends, and
		// the scenario's continue-on-error policy.
		{"config.http.version", nil},
		{"config.http.proxy_mode", nil},
		{"config.http.html_parse_mode", nil},
		{"config.http.user_agent", nil},
		{"config.http.accept_encoding", nil},
		{"config.http.accept_language", nil},
		{"config.error_handling.continue_on_error", nil},
		// A plain bool the runtime leaves off unless the script sets it.
		{"config.error_handling.snapshot_on_error", false},
		// Browser diagnostics and the per-iteration context are opt-in: the
		// adapter starts them off and the engine forwards only a set value.
		{"config.browser.client_metrics", false},
		{"config.browser.capture_document_metrics", false},
		{"config.browser.new_user_per_iteration", false},
		// The HTTP outcome policy starts with legacy checks on; the resource
		// policies have a distinct unset behaviour (failures are warnings),
		// which explicit false does not reproduce.
		{"config.http.legacy_html_checks", true},
		{"config.http.fail_noncritical_resources", nil},
		{"config.http.resource_timeout_as_warning", nil},
		{"config.http.quic.handshake_timeout_ms", httpcontract.QUICHandshakeTimeoutDefaultMS},
		{"config.http.quic.max_idle_timeout_ms", httpcontract.QUICMaxIdleTimeoutDefaultMS},
		{"config.http.quic.keep_alive_ms", 0},
		{"config.http.quic.broken_ttl_ms", httpcontract.QUICBrokenTTLDefaultMS},
		{"config.web_runtime.streaming.bandwidth_estimation", "rolling"},
		{"config.browser_emulation.cache.cache_content_urls", false},
		{"config.browser_emulation.cache.check_newer_versions", false},
		{"config.results.protocol_mix.max_fallback_ratio", DefaultProtocolMixMaxRatio},
		{"config.results.protocol_mix.max_quic_failure_ratio", DefaultProtocolMixMaxRatio},
		{"config.results.protocol_mix.min_samples", DefaultProtocolMixMinSamples},
		{"config.transaction_sla.default_required_met_pct", DefaultTransactionSLARequiredMetPct},
		{"config.grpc.max_recv_msg_size", MaxGRPCStreamBytes},
	} {
		if got := catalogEntry(t, tc.path).Default; got != tc.want {
			t.Errorf("%s: Default = %#v, want %#v", tc.path, got, tc.want)
		}
	}
	for _, path := range []string{"config.http.version", "config.http.proxy_mode", "config.http.html_parse_mode"} {
		if !slices.Contains(catalogEntry(t, path).Options, "") {
			t.Errorf("%s: the unset (automatic) mode must be selectable", path)
		}
	}
	for _, entry := range ConfigCatalog() {
		if entry.Type == ConfigFieldTypeSelect && entry.Default != nil && !slices.Contains(entry.Options, fmt.Sprint(entry.Default)) {
			t.Errorf("%s: Default %v is not one of its Options %v", entry.Path, entry.Default, entry.Options)
		}
	}
}

// catalogSelectUnprefixedIssues lists, for validators whose message does not
// start with the field path, a phrase that identifies a rejection of that
// path. TestConfigCatalogSelectOptionsPassValidators self-checks that every
// validator rejecting an invalid sentinel is attributed, so a new unprefixed
// message fails the test until it is listed here.
var catalogSelectUnprefixedIssues = map[string]string{
	"config.http.ip_version":                   "config.http: ip_version ",
	"config.http.html_parse_mode":              "config.http: html_parse_mode ",
	"config.http.aura_recorded_failures":       "config.http: aura_recorded_failures ",
	"config.kafka.oauth.authentication_method": "Kafka OAuth authentication_method",
	// min_version and max_version share one message; a probe sets only one.
	"config.kafka.tls.min_version":      "Kafka TLS version must be",
	"config.kafka.tls.max_version":      "Kafka TLS version must be",
	"config.eventhubs.consumer_mode":    "eventhubs consumer_mode must be",
	"config.run_logic.termination_mode": "termination_mode must be",
}

// catalogIssueRejectsPath reports whether a validator issue rejects path.
func catalogIssueRejectsPath(issue, path string) bool {
	if strings.HasPrefix(issue, path+" ") || strings.HasPrefix(issue, path+":") {
		return true
	}
	phrase, ok := catalogSelectUnprefixedIssues[path]
	return ok && strings.Contains(issue, phrase)
}

// catalogProbeIssues validates a script of protocol whose config carries
// value at path and returns every validator issue.
func catalogProbeIssues(t *testing.T, protocol, path, value string) []string {
	t.Helper()
	segments := strings.Split(path, ".")
	root := map[string]any{"name": "catalog-probe", "protocol": protocol}
	node := root
	for _, segment := range segments[:len(segments)-1] {
		child, ok := node[segment].(map[string]any)
		if !ok {
			child = map[string]any{}
			node[segment] = child
		}
		node = child
	}
	node[segments[len(segments)-1]] = value
	raw, _ := json.Marshal(root)
	var script Script
	if err := json.Unmarshal(raw, &script); err != nil {
		t.Fatalf("%s=%q for %s: %v", path, value, protocol, err)
	}
	return ValidateScriptIssues(&script)
}

// catalogSelectIssues validates a script of protocol whose config carries
// value at path, and returns the issues that reject that path: messages that
// start with the field path, or that carry the path's phrase in
// catalogSelectUnprefixedIssues.
func catalogSelectIssues(t *testing.T, protocol, path, value string) []string {
	t.Helper()
	var rejected []string
	for _, issue := range catalogProbeIssues(t, protocol, path, value) {
		if !catalogIssueRejectsPath(issue, path) {
			continue
		}
		// A value valid in itself but needing another field or context
		// (a schema registry, a TLS listener, a lower min_version, the
		// protocol variant, mock mode) is not a vocabulary rejection.
		if catalogCrossFieldIssue(issue) {
			continue
		}
		rejected = append(rejected, issue)
	}
	return rejected
}

const catalogInvalidSentinel = "zz_invalid_catalog_probe"

func catalogCrossFieldIssue(issue string) bool {
	for _, phrase := range []string{" requires ", "must not be lower than", "does not match protocol", "is not supported by real adapters"} {
		if strings.Contains(issue, phrase) {
			return true
		}
	}
	return false
}

// catalogClosedSelectVocabulary lists, for every select whose validator
// rejects values outside a closed vocabulary, the values to probe: every value
// the validator accepts, plus near-miss values it rejects. The catalog must
// offer exactly the accepted ones, so dropping an option (http.proxy_mode
// "pac") or offering a rejected one fails. TestConfigCatalogClosedSelects-
// HaveVocabulary requires a row here for every closed select.
var catalogClosedSelectVocabulary = map[string][]string{
	"config.appium.provider.name":                          {"generic", "local", "browserstack", "kobiton"},
	"config.appium.timing.settle":                          {"auto", "stable", "none"},
	"config.appium.timing.probe":                           {"source", "screenshot"},
	"config.think_time.type":                               {"none", "fixed", "recorded", "random_percentage", "gaussian", "normal", "uniform", "exponential"},
	"config.think_time.distribution":                       {"uniform", "exponential"},
	"config.pacing.type":                                   {"none", "fixed_delay", "random_delay", "fixed_interval", "random_interval", "tps", "quota"},
	"config.pacing.arrival_process":                        {"uniform", "poisson", "gamma"},
	"config.http.version":                                  {"1.1", "2", "auto+h3", "3"},
	"config.http.ip_version":                               {"auto", "ipv4", "ipv6"},
	"config.http.quic.alt_svc_cache":                       {"per_vuser", "per_iteration"},
	"config.http.tls.min_version":                          {"1.0", "1.1", "1.2", "1.3", "1.4", "tls1.2"},
	"config.http.tls.max_version":                          {"1.0", "1.1", "1.2", "1.3"},
	"config.http.proxy_mode":                               {"none", "system", "custom", "pac", "direct", "auto"},
	"config.http.auth.type":                                {"basic", "bearer", "digest", "ntlm", "negotiate", "negotiate_any"},
	"config.http.html_parse_mode":                          {"html", "text", "any"},
	"config.http.aura_recorded_failures":                   {"require_success", "accept_recorded"},
	"config.web_runtime.download_filters.mode":             {"none", "allow_list", "block_list"},
	"config.web_runtime.network_simulation.mode":           {"max", "preset", "custom"},
	"config.web_runtime.network_simulation.preset":         {"56k", "dsl", "t1", "10mbps"},
	"config.web_runtime.streaming.mode":                    {"adaptive", "fixed"},
	"config.web_runtime.streaming.bandwidth_estimation":    {"rolling", "instant"},
	"config.soap.version":                                  {"1.1", "1.2"},
	"config.soap.ws_security.username_token.password_type": {"text", "digest"},
	"config.java_http.codec":                               {"java_serialized_object_base64", "raw", "xml", "json", "java_serialized", "hessian"},
	"config.java_http.helper_mode":                         {"embedded", "sidecar", "none", "passthrough", "mapped"},
	"config.java_http.body_encoding":                       {"base64", "text", "hex"},
	"config.java_vuser.jdk_selection":                      {"internal", "specified"},
	"config.java_vuser.jvm_sharing":                        {"dedicated", "shared", "threads"},
	"config.database.driver":                               {"postgres", "mysql", "oracle", "odbc", "sqlite", "sqlite3", "sqlserver", "mssql"},
	"config.network.subprotocol":                           {"dns", "tcp", "udp", "winsock", "ftp", "smtp", "pop3", "imap", "ldap", "http"},
	"config.browser.engine":                                {"chromium", "webkit", "firefox"},
	"config.browser.device_profile":                        {"desktop_1080p", "galaxy_s24", "ipad_air", "iphone_15_pro", "iphone_se", "pixel_8", "nokia_3310"},
	"config.browser.orientation":                           {"portrait", "landscape"},
	"config.browser.quic":                                  {"auto", "off"},
	"config.browser.har_capture":                           {"off", "on_error", "on_sla_breach", "manual", "always", "redacted", "full"},
	"config.browser.capture_screenshots":                   {"off", "on_error", "per_action", "every_step"},
	"config.browser.download_resources":                    {"all", "recorded", "none", "html_only", "critical"},
	"config.browser.http_credentials.send":                 {"unauthorized", "always"},
	"config.browser.session.strategy":                      {"storage_state_pool", "salesforce_jwt", "login_steps"},
	"config.browser_emulation.mode":                        {"specific", "custom"},
	"config.sapgui.session_behavior":                       {"reuse", "attach", "new_session", "reset_per_iteration"},
	"config.jms.provider":                                  {"solace", "servicebus", "ibmmq"},
	"config.jms.destination_type":                          {"queue", "topic"},
	"config.jms.acknowledgement":                           {"auto", "dups_ok", "client", "transacted", "none"},
	"config.jms.delivery_mode":                             {"persistent", "non_persistent"},
	"config.kafka.profile":                                 {"eventhubs"},
	"config.kafka.auto_offset_reset":                       {"earliest", "latest"},
	"config.kafka.isolation_level":                         {"read_uncommitted", "read_committed"},
	"config.kafka.acks":                                    {"none", "leader", "all", "1", "-1"},
	"config.kafka.idempotence":                             {"enabled", "disabled"},
	"config.kafka.compression":                             {"none", "gzip", "snappy", "lz4", "zstd"},
	"config.kafka.partition_strategy":                      {"key-hash", "round-robin", "explicit"},
	"config.kafka.security_protocol":                       {"plaintext", "ssl", "sasl_plaintext", "sasl_ssl"},
	"config.kafka.sasl_mechanism":                          {"plain", "scram-sha-256", "scram-sha-512", "oauthbearer"},
	"config.kafka.oauth.mode":                              {"client_credentials", "device_code"},
	"config.kafka.oauth.authentication_method":             {"client_secret_basic", "client_secret_post", "kafka_3_3_1_basic"},
	"config.kafka.tls.min_version":                         {"1.2", "1.3"},
	"config.kafka.tls.max_version":                         {"1.2", "1.3"},
	"config.kafka.serialization":                           {"raw", "json_schema", "avro", "protobuf"},
	"config.eventhubs.auth_type":                           {"connection_string", "aad"},
	"config.eventhubs.consumer_mode":                       {"observer", "processor", "exclusive"},
	"config.eventhubs.start_position":                      {"latest", "earliest"},
	"config.error_handling.retry_backoff":                  {"fixed", "exponential", "retry_after", "linear", "jitter"},
	"config.results.message_detail.mode":                   {"off", "errors", "sampled", "adaptive"},
	"config.run_logic.termination_mode":                    {"duration", "iterations"},
	"config.run_logic.workload_model":                      {"closed", "open"},
	"config.run_logic.block_scheduling":                    {"sequential", "random", "percentage"},
	"config.observability.trace_carrier":                   {"none", "w3c"},
}

// catalogAcceptedNotOffered lists values a closed select's validator accepts
// on stored and imported scripts but the catalog deliberately does not offer.
// config.database.driver: importers map Oracle, MySQL and ODBC sources to
// these names and stored scripts must keep loading, but the build links only
// postgres and sqlite, so run creation refuses them instead.
var catalogAcceptedNotOffered = map[string][]string{
	"config.database.driver": {"mysql", "oracle", "odbc"},
}

// catalogProbeProtocol is the protocol a validator probe for entry runs as.
func catalogProbeProtocol(entry ConfigFieldMeta) string {
	for _, protocol := range entry.Protocols {
		if protocol != "*" && protocol != "" {
			return protocol
		}
	}
	return "http"
}

// A select whose validator has a closed vocabulary must carry a completeness
// row, so a new closed select cannot skip the two-way option check.
func TestConfigCatalogClosedSelectsHaveVocabulary(t *testing.T) {
	closed := 0
	for _, entry := range ConfigCatalog() {
		if entry.Type != ConfigFieldTypeSelect || !strings.HasPrefix(entry.Path, "config.") || len(entry.Scopes) == 0 {
			continue
		}
		if len(catalogSelectIssues(t, catalogProbeProtocol(entry), entry.Path, catalogInvalidSentinel)) == 0 {
			if _, listed := catalogClosedSelectVocabulary[entry.Path]; listed {
				t.Errorf("%s: listed in catalogClosedSelectVocabulary, but its validator accepts any value", entry.Path)
			}
			continue
		}
		closed++
		if _, listed := catalogClosedSelectVocabulary[entry.Path]; !listed {
			t.Errorf("%s: the validator has a closed vocabulary; add its accepted values to catalogClosedSelectVocabulary (options %v)", entry.Path, entry.Options)
		}
	}
	for path := range catalogClosedSelectVocabulary {
		if _, ok := ConfigFieldForPath(path); !ok {
			t.Errorf("%s: catalogClosedSelectVocabulary row has no catalog entry", path)
		}
	}
	if closed < 50 {
		t.Fatalf("found only %d closed selects", closed)
	}
}

// Every select entry's Options and Default must pass the script validator for
// every protocol the entry applies to, so the catalog an import-settings or
// Author editor offers cannot drift from validate.go. Where the accepted
// vocabulary is closed, the catalog must also offer every accepted value.
func TestConfigCatalogSelectOptionsPassValidators(t *testing.T) {
	checked := 0
	for _, entry := range ConfigCatalog() {
		if entry.Type != ConfigFieldTypeSelect || !strings.HasPrefix(entry.Path, "config.") || len(entry.Scopes) == 0 {
			continue
		}
		protocols := entry.Protocols
		if len(protocols) == 0 {
			protocols = []string{"http"}
		}
		values := slices.Clone(entry.Options)
		if entry.Default != nil {
			values = append(values, fmt.Sprint(entry.Default))
		}
		for _, protocol := range protocols {
			baseline := ""
			for _, value := range values {
				if value == "" {
					continue
				}
				if baseline == "" {
					baseline = value
				}
				checked++
				if issues := catalogSelectIssues(t, protocol, entry.Path, value); len(issues) > 0 {
					t.Errorf("%s (%s): catalog value %q rejected: %v", entry.Path, protocol, value, issues)
				}
			}
			// Self-check the filter: when the validator rejects an invalid
			// sentinel at all (an issue not raised for a catalog value), the
			// filter must attribute that rejection to this path, or a bad
			// catalog option would pass unseen. A validator that accepts any
			// value has nothing to detect.
			if baseline == "" {
				continue
			}
			baseIssues := catalogProbeIssues(t, protocol, entry.Path, baseline)
			var sentinelOnly []string
			for _, issue := range catalogProbeIssues(t, protocol, entry.Path, catalogInvalidSentinel) {
				if !slices.Contains(baseIssues, issue) && !catalogCrossFieldIssue(issue) {
					sentinelOnly = append(sentinelOnly, issue)
				}
			}
			if len(sentinelOnly) > 0 && len(catalogSelectIssues(t, protocol, entry.Path, catalogInvalidSentinel)) == 0 {
				t.Errorf("%s (%s): the validator rejects %q with %q, but the parity filter does not attribute it to the path; add a phrase to catalogSelectUnprefixedIssues", entry.Path, protocol, catalogInvalidSentinel, sentinelOnly)
			}
		}
	}
	if checked < 50 {
		t.Fatalf("checked only %d select values", checked)
	}
	for _, entry := range ConfigCatalog() {
		candidates, ok := catalogClosedSelectVocabulary[entry.Path]
		if !ok {
			continue
		}
		protocol := catalogProbeProtocol(entry)
		for _, candidate := range candidates {
			accepted := len(catalogSelectIssues(t, protocol, entry.Path, candidate)) == 0
			if accepted && slices.Contains(catalogAcceptedNotOffered[entry.Path], candidate) {
				if slices.Contains(entry.Options, candidate) {
					t.Errorf("%s: %q is accepted for storage only and must not be offered", entry.Path, candidate)
				}
				continue
			}
			if accepted != slices.Contains(entry.Options, candidate) {
				t.Errorf("%s: validator accepts %q = %v, but catalog options %v", entry.Path, candidate, accepted, entry.Options)
			}
		}
	}
}

func TestConfigCatalogOptionsMatchValidators(t *testing.T) {
	for _, option := range catalogEntry(t, "config.run_logic.termination_mode").Options {
		for _, issue := range ValidateWorkloadSettingsIssues(RunLogicConfig{TerminationMode: option, Iterations: 1, WorkloadModel: "closed"}, PacingConfig{}) {
			if strings.Contains(issue, "termination_mode") {
				t.Errorf("termination_mode option %q rejected: %s", option, issue)
			}
		}
	}
	for _, option := range catalogEntry(t, "config.http.auth.type").Options {
		if err := httpcontract.ValidateAuthType(option); err != nil {
			t.Errorf("auth.type option %q rejected: %v", option, err)
		}
	}
	for _, option := range catalogEntry(t, "config.http.version").Options {
		if err := httpcontract.ValidateVersion(option); err != nil {
			t.Errorf("http.version option %q rejected: %v", option, err)
		}
	}
	thinkOptions := catalogEntry(t, "config.think_time.type").Options
	for _, option := range thinkOptions {
		if issues := validateThinkTimeResourceIssues("config.think_time", ThinkTimeConfig{Type: option}); len(issues) > 0 {
			t.Errorf("think_time.type option %q rejected: %v", option, issues)
		}
	}
	for _, accepted := range []string{"none", "fixed", "recorded", "random_percentage", "gaussian", "normal", "uniform", "exponential"} {
		if !slices.Contains(thinkOptions, accepted) {
			t.Errorf("think_time.type omits validator-accepted %q", accepted)
		}
	}
	// network_simulation.mode: LoadRunner web imports emit "max" (the default
	// "Use maximum bandwidth"), so the catalog must offer every mode the
	// validator accepts and nothing it rejects.
	networkOptions := catalogEntry(t, "config.web_runtime.network_simulation.mode").Options
	networkModeRejected := func(mode string) []string {
		script := &Script{}
		script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{Mode: mode, Preset: "dsl", BandwidthKbps: 512}
		var rejected []string
		for _, issue := range validateWebRuntimeIssues(script) {
			if strings.Contains(issue, "network_simulation.mode") {
				rejected = append(rejected, issue)
			}
		}
		return rejected
	}
	for _, option := range networkOptions {
		if issues := networkModeRejected(option); len(issues) > 0 {
			t.Errorf("network_simulation.mode option %q rejected: %v", option, issues)
		}
	}
	for _, candidate := range []string{"max", "preset", "custom", "disabled", "none", "off", "unlimited"} {
		if len(networkModeRejected(candidate)) == 0 && !slices.Contains(networkOptions, candidate) {
			t.Errorf("network_simulation.mode omits validator-accepted %q (options %v)", candidate, networkOptions)
		}
	}
	// Web runtime string enums are selects offering exactly the values
	// validateWebRuntimeIssues accepts, plus the unset value.
	webRuntimeEnums := []struct {
		path       string
		accepted   []string
		candidates []string
		probe      func(value string) *Script
	}{
		{"config.web_runtime.network_simulation.preset", []string{"56k", "dsl", "t1", "10mbps"}, []string{"56k", "dsl", "t1", "10mbps", "3g", "lte", "cable"}, func(value string) *Script {
			script := &Script{}
			script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{Mode: "preset", Preset: value}
			return script
		}},
		{"config.web_runtime.streaming.mode", []string{"adaptive", "fixed"}, []string{"adaptive", "fixed", "abr", "constant"}, func(value string) *Script {
			script := &Script{}
			script.Config.WebRuntime.Streaming.Mode = value
			script.Config.WebRuntime.Streaming.FixedBitrateKbps = 512
			return script
		}},
		{"config.web_runtime.streaming.bandwidth_estimation", []string{"rolling", "instant"}, []string{"rolling", "instant", "ewma", "average"}, func(value string) *Script {
			script := &Script{}
			script.Config.WebRuntime.Streaming.BandwidthEstimation = value
			return script
		}},
	}
	for _, tc := range webRuntimeEnums {
		meta := catalogEntry(t, tc.path)
		if meta.Type != ConfigFieldTypeSelect {
			t.Errorf("%s: type %q, want select", tc.path, meta.Type)
		}
		if want := append([]string{""}, tc.accepted...); !slices.Equal(meta.Options, want) {
			t.Errorf("%s: options %v, want %v", tc.path, meta.Options, want)
		}
		for _, candidate := range tc.candidates {
			accepted := true
			for _, issue := range validateWebRuntimeIssues(tc.probe(candidate)) {
				if strings.HasPrefix(issue, tc.path+" ") {
					accepted = false
				}
			}
			if accepted != slices.Contains(meta.Options, candidate) {
				t.Errorf("%s: validator accepts %q = %v, but catalog options %v", tc.path, candidate, accepted, meta.Options)
			}
		}
	}
}

// config.think_time.force is honoured only on an action's think_time (the
// replay loop reads action.ThinkTime.Force), so the catalog must say so.
func TestConfigCatalogThinkTimeForceIsActionLevel(t *testing.T) {
	description := catalogEntry(t, "config.think_time.force").Description
	if !strings.Contains(strings.ToLower(description), "action-level think time") {
		t.Errorf("config.think_time.force description %q must say it only applies to action-level think time", description)
	}
}

// The SOAP runtime sends a wsu:Timestamp whenever the timestamp block is
// present and reads a TTL of 0 or less as five minutes, so the catalog must not
// promise that 0 turns the header off.
func TestConfigCatalogSOAPTimestampTTLDescribesTheRuntimeDefault(t *testing.T) {
	description := strings.ToLower(catalogEntry(t, "config.soap.ws_security.timestamp.ttl_seconds").Description)
	if strings.Contains(description, "omit") {
		t.Errorf("timestamp TTL description %q must not say 0 omits the timestamp", description)
	}
	if !strings.Contains(description, "300") {
		t.Errorf("timestamp TTL description %q must name the 300-second default", description)
	}
}

func TestConfigCatalogScenarioScopeFollowsOverrideSections(t *testing.T) {
	for _, path := range []string{"config.java_vuser.runner_command", "config.java_vuser.harness_jar", "config.java_vuser.enabled", "config.java_vuser.work_dir", "config.java_vuser.max_processes", "config.observability.trace_carrier"} {
		meta := catalogEntry(t, path)
		if slices.Contains(meta.Scopes, ConfigScopeScenario) {
			t.Errorf("%s: a scenario override cannot carry this field", path)
		}
		if !slices.Contains(meta.Scopes, ConfigScopeAuthor) {
			t.Errorf("%s: dropping scenario must keep the other scopes, got %v", path, meta.Scopes)
		}
	}
	for _, path := range []string{
		"config.http.version", "config.java_vuser.jdk_home", "config.soap.fault_handling.fail_on_fault", "config.base_url",
		// Native protocol sections a scenario override carries (Phase 4A).
		"config.kafka.brokers", "config.kafka.sasl_password", "config.kafka.oauth.client_secret", "config.kafka.producer.retries",
		"config.jms.broker_url", "config.jms.password", "config.eventhubs.connection_string", "config.grpc.metadata",
		"config.database.dsn", "config.network.password", "config.appium.server_url", "config.java_http.codec",
		"config.java_vuser.startup_timeout_ms", "config.java_vuser.action_timeout_ms",
		"config.java_vuser.param_left_brace", "config.java_vuser.param_right_brace",
	} {
		if !slices.Contains(catalogEntry(t, path).Scopes, ConfigScopeScenario) {
			t.Errorf("%s: scenario-overridable field lost the scenario scope", path)
		}
	}
	kafkaScenario := 0
	for _, entry := range ConfigCatalogForFilter("kafka", ConfigScopeScenario) {
		if strings.HasPrefix(entry.Path, "config.kafka.") {
			kafkaScenario++
		}
	}
	if kafkaScenario == 0 {
		t.Error("kafka scenario catalog lists no config.kafka.* field")
	}
	for _, section := range []string{"kafka", "jms", "eventhubs", "grpc", "database", "network", "appium", "java_http"} {
		if !scenarioOverridableConfigSections[section] {
			t.Errorf("section %s is not scenario-overridable", section)
		}
	}
}

func TestConfigCatalogSourceOwnedFieldsAreNotImportEditable(t *testing.T) {
	for _, entry := range ConfigCatalog() {
		if strings.HasPrefix(entry.Path, "config.jmeter.") || entry.Path == "config.sampler_schedules" {
			if slices.Contains(entry.Scopes, ConfigScopeImport) || slices.Contains(entry.Scopes, ConfigScopeScenario) {
				t.Errorf("%s: source-owned field has scopes %v", entry.Path, entry.Scopes)
			}
		}
	}
}

// Load runs pin the HAR directory from system settings and runtime overrides
// cannot change it, so only script authoring offers the field.
func TestConfigCatalogOffersManagedHARArtifactDirOnlyToAuthoring(t *testing.T) {
	for _, entry := range ConfigCatalog() {
		if entry.Path != "config.browser.har_artifact_dir" {
			continue
		}
		if !slices.Equal(entry.Scopes, []string{ConfigScopeAuthor}) {
			t.Fatalf("scopes = %v, want author only", entry.Scopes)
		}
		return
	}
	t.Fatal("config.browser.har_artifact_dir is missing from the catalog")
}

func TestConfigCatalogForFilterNormalizesVersionedHTTPProtocols(t *testing.T) {
	want := ConfigCatalogForFilter("http", ConfigScopeImport)
	if len(want) == 0 {
		t.Fatal("no http import fields")
	}
	for _, alias := range []string{"http/1.1", "http/2", "http/3", " HTTP/2 "} {
		got := ConfigCatalogForFilter(alias, ConfigScopeImport)
		if len(got) != len(want) {
			t.Errorf("protocol %q: %d fields, want %d (same as http)", alias, len(got), len(want))
		}
	}
	if got := ConfigCatalogForFilter("jms-solace", ""); len(got) == 0 {
		t.Error("provider-suffixed JMS protocol lost its fields")
	}
}

// Credential-bearing fields must be Secret-flagged: import settings rely on the
// flag to send plaintext to Credentials. Fields naming a stored secret
// (*_secret, *_ref), endpoint addresses, retired fields and durations or
// behaviours of a session are not credentials.
func TestConfigCatalogCredentialFieldsAreSecret(t *testing.T) {
	for _, entry := range ConfigCatalog() {
		leaf := entry.Path[strings.LastIndex(entry.Path, ".")+1:]
		if len(entry.Scopes) == 0 || credential.NonCredentialName(leaf) ||
			strings.HasSuffix(leaf, "_ref") || (strings.HasSuffix(leaf, "_secret") && leaf != "client_secret") ||
			strings.HasSuffix(leaf, "_ms") || leaf == "session_behavior" {
			continue
		}
		if credential.SensitiveName(leaf) && !entry.Secret {
			t.Errorf("%s: credential-named field is not Secret-flagged", entry.Path)
		}
	}
}

// Run-logic scheduling fields and web runtime attributes are kept from the
// imported source but do not drive execution (block order comes from
// run_logic.blocks); the catalog must say so, and name the one real effect the
// two run-logic fields have: disabling shared-JVM pooling for Java VUsers.
func TestConfigCatalogPreservedOnlyFieldsSayTheyDoNotExecute(t *testing.T) {
	for _, tc := range []struct {
		path      string
		javaNoted bool
	}{
		{"config.run_logic.block_scheduling", true},
		{"config.run_logic.action_sequence", true},
		{"config.web_runtime.additional_attributes", false},
	} {
		description := strings.ToLower(catalogEntry(t, tc.path).Description)
		if !strings.Contains(description, "preserved from the imported source") {
			t.Errorf("%s: description %q must say the value is preserved from the source", tc.path, description)
		}
		if strings.Contains(description, "executed by") || strings.Contains(description, "exposed to the script runtime") || strings.HasPrefix(description, "execution mode") {
			t.Errorf("%s: description %q still claims an execution effect", tc.path, description)
		}
		if tc.javaNoted != strings.Contains(description, "shared-jvm pooling") {
			t.Errorf("%s: description %q, Java shared-JVM note expected = %v", tc.path, description, tc.javaNoted)
		}
	}
}

// The built-in Solace AMQP adapter picks the VPN by listener port or SNI; only
// the sidecar adapter receives message_vpn.
func TestConfigCatalogSolaceMessageVPNSaysSidecarOnly(t *testing.T) {
	description := catalogEntry(t, "config.jms.message_vpn").Description
	for _, phrase := range []string{"sidecar", "properties.adapter=sidecar", "port", "SNI"} {
		if !strings.Contains(description, phrase) {
			t.Errorf("config.jms.message_vpn description %q must mention %q", description, phrase)
		}
	}
}

// String lists whose items the validator checks against a closed vocabulary
// list exactly that vocabulary as Options.
func TestConfigCatalogClosedStringListOptionsMatchValidators(t *testing.T) {
	retryOptions := catalogEntry(t, "config.error_handling.retry_on").Options
	for _, candidate := range []string{"429", "5xx", "timeout", "network", "4xx", "connection", "dns"} {
		issues := validateErrorHandlingResourceIssues(ErrorHandlingConfig{RetryOn: []string{candidate}})
		accepted := !slices.ContainsFunc(issues, func(issue string) bool { return strings.HasPrefix(issue, "config.error_handling.retry_on[") })
		if accepted != slices.Contains(retryOptions, candidate) {
			t.Errorf("retry_on: validator accepts %q = %v, catalog options %v", candidate, accepted, retryOptions)
		}
	}
	sequenceOptions := catalogEntry(t, "config.run_logic.action_sequence").Options
	for _, candidate := range []string{"init", "action", "teardown", "vuser_init", "vuser_end", "login", "end"} {
		script := &Script{Name: "probe", Protocol: "http"}
		script.Config.RunLogic.ActionSequence = []string{candidate}
		accepted := !slices.ContainsFunc(ValidateScriptIssues(script), func(issue string) bool {
			return strings.HasPrefix(issue, "config.run_logic.action_sequence[")
		})
		if accepted != slices.Contains(sequenceOptions, candidate) {
			t.Errorf("action_sequence: validator accepts %q = %v, catalog options %v", candidate, accepted, sequenceOptions)
		}
	}
}

// The browser emulation selects offer the browsers and platforms the emulation
// catalog (served by /api/v1/dsl/browser-emulation) defines.
func TestConfigCatalogBrowserEmulationOptionsMatchEmulationCatalog(t *testing.T) {
	var browsers []string
	for _, entry := range browserEmulationCatalog {
		browsers = append(browsers, entry.Type)
	}
	var platforms []string
	for _, platform := range browserEmulationPlatforms {
		platforms = append(platforms, platform.ID)
	}
	if got := catalogEntry(t, "config.browser_emulation.browser_type").Options; !slices.Equal(got, browsers) {
		t.Errorf("browser_type options %v, emulation catalog %v", got, browsers)
	}
	if got := catalogEntry(t, "config.browser_emulation.platform").Options; !slices.Equal(got, platforms) {
		t.Errorf("platform options %v, emulation catalog %v", got, platforms)
	}
}

// reviewedCatalogDefaults is every catalog Default that DefaultScriptConfig
// does not state, as fmt's %#v of the value. Each was checked against the
// runtime fallback it documents (the native-protocol ones are also pinned to
// adapter constants by pkg/engine TestConfigCatalogNativeProtocolDefaultsMatchAdapters).
// Adding, removing or changing a Default fails until this table is updated,
// so a catalog default cannot drift from the runtime without review.
var reviewedCatalogDefaults = map[string]string{
	"config.appium.provider.name":                              "\"generic\"", // deviceprovider.Lookup("")
	"config.appium.timing.settle":                              "\"auto\"",    // appium.parseTimingConfig
	"config.appium.timing.stable_ms":                           "500",         // appium.defaultStableWindow
	"config.appium.timing.probe":                               "\"source\"",  // appium.parseTimingConfig
	"config.appium.timing.hub_correction":                      "true",        // appium.parseTimingConfig
	"config.appium.metrics.interval_ms":                        "5000",        // appium.DefaultMetricsInterval
	"config.appium.evidence.relaunch_after_crash":              "true",        // appium.parseEvidenceConfig
	"config.appium.evidence.video":                             "false",       // appium.parseDeviceEvidence
	"config.appium.evidence.video_segment_seconds":             "120",         // appium.DefaultVideoSegment
	"config.appium.evidence.keep_pixels_after_sensitive_input": "false",       // appium.parseDeviceEvidence
	"config.appium.evidence.device_log":                        "false",       // appium.parseDeviceLogConfig
	"config.appium.element_timeout_ms":                         "15000",
	"config.appium.session_timeout_ms":                         "180000",
	"config.browser.available_screen_height":                   "0",
	"config.browser.available_screen_width":                    "0",
	"config.browser.capture_document_metrics":                  "false",
	"config.browser.capture_interactions":                      "false",
	"config.browser.capture_screenshots":                       "\"on_error\"",
	"config.browser.client_metrics":                            "false",
	"config.browser.ept_calibration":                           "false",
	"config.browser.experience_canary":                         "false",
	"config.browser.har_capture":                               "\"off\"",
	"config.browser.har_sla_threshold_ms":                      "0",
	"config.browser.new_user_per_iteration":                    "false",
	"config.browser.quic":                                      "\"auto\"",
	"config.browser.review_policy.allow_review_required":       "false",
	"config.browser.review_policy.allow_reviewed_javascript":   "false",
	"config.browser.session.start_gap_ms":                      "0",
	"config.browser.slow_mo_ms":                                "0",
	"config.browser.traceparent":                               "false",
	"config.browser_emulation.cache.cache_content_urls":        "false",
	"config.browser_emulation.cache.check_newer_versions":      "false",
	"config.browser_emulation.cache.clear_cache_for_new_user":  "true",
	"config.database.max_rows":                                 "100",
	"config.database.query_timeout_ms":                         "30000",
	"config.database.read_only":                                "false",
	"config.database.rollback_on_teardown":                     "false",
	"config.error_handling.fail_transaction_on_error_message":  "false",
	"config.error_handling.honor_retry_after":                  "false",
	"config.error_handling.max_retries":                        "0",
	"config.error_handling.retry_after_max_ms":                 "0",
	"config.error_handling.snapshot_on_error":                  "false",
	"config.eventhubs.consumer_group":                          "\"$Default\"",
	"config.eventhubs.consumer_mode":                           "\"observer\"",
	"config.eventhubs.mock":                                    "false",
	"config.eventhubs.observe_partition_tail":                  "false",
	"config.eventhubs.processor_max_partitions":                "32",
	"config.eventhubs.start_position":                          "\"latest\"",
	"config.eventhubs.tail_poll_interval_ms":                   "10000",
	"config.eventhubs.timeout_ms":                              "5000",
	"config.grpc.max_recv_msg_size":                            "8388608",
	"config.grpc.plain_text":                                   "false",
	"config.grpc.timeout_ms":                                   "30000",
	"config.grpc.use_reflection":                               "false",
	"config.http.aura_recorded_failures":                       "\"require_success\"",
	"config.http.cache_enabled":                                "false",
	"config.http.cache_max_unused_iterations":                  "0",
	"config.http.challenge_delay_ms":                           "0",
	"config.http.clear_cookies_per_iteration":                  "false",
	"config.http.content_check_error_limit":                    "0",
	"config.http.dns_cache":                                    "false",
	"config.http.http_errors_as_warnings":                      "false",
	"config.http.ip_version":                                   "\"auto\"",
	"config.http.legacy_html_checks":                           "true",
	"config.http.max_meta_refresh":                             "0",
	"config.http.page_timeout_ms":                              "0",
	"config.http.quic.alt_svc_cache":                           "\"per_vuser\"",
	"config.http.quic.broken_ttl_ms":                           "300000",
	"config.http.quic.handshake_timeout_ms":                    "5000",
	"config.http.quic.keep_alive_ms":                           "0",
	"config.http.quic.max_idle_timeout_ms":                     "30000",
	"config.http.receive_buffer_bytes":                         "0",
	"config.http.tls.insecure_skip_verify":                     "false",
	"config.http.tls.max_version":                              "\"1.3\"",
	"config.http.traceparent":                                  "true",
	"config.http.traceparent_sampled":                          "true",
	"config.java_http.body_encoding":                           "\"base64\"",
	"config.java_http.codec":                                   "\"java_serialized_object_base64\"",
	"config.java_http.content_type":                            "\"application/x-java-serialized-object\"",
	"config.java_http.helper_mode":                             "\"embedded\"",
	"config.java_http.preserve_binary_result":                  "false",
	"config.java_vuser.action_timeout_ms":                      "30000",
	"config.java_vuser.dedicated_class_loader":                 "false",
	"config.java_vuser.enabled":                                "false",
	"config.java_vuser.jdk_selection":                          "\"internal\"",
	"config.java_vuser.jvm_sharing":                            "\"dedicated\"",
	"config.java_vuser.param_left_brace":                       "\"{\"",
	"config.java_vuser.param_right_brace":                      "\"}\"",
	"config.java_vuser.skip_parameter_evaluation":              "false",
	"config.java_vuser.use_xbootclasspath":                     "false",
	"config.java_vuser.vusers_per_jvm":                         "0",
	"config.jmeter.context_confirmed":                          "false",
	"config.jms.acknowledgement":                               "\"auto\"",
	"config.jms.delivery_mode":                                 "\"persistent\"",
	"config.jms.destination_type":                              "\"queue\"",
	"config.jms.mock":                                          "false",
	"config.jms.timeout_ms":                                    "5000",
	"config.jms.tls.insecure_skip_verify":                      "false",
	"config.kafka.acks":                                        "\"all\"",
	"config.kafka.auto_offset_reset":                           "\"latest\"",
	"config.kafka.compression":                                 "\"none\"",
	"config.kafka.consumer_transactions":                       "false",
	"config.kafka.mock":                                        "false",
	"config.kafka.partition_strategy":                          "\"key-hash\"",
	"config.kafka.partitions":                                  "4",
	"config.kafka.schema_id":                                   "0",
	"config.kafka.security_protocol":                           "\"plaintext\"",
	"config.kafka.timeout_ms":                                  "5000",
	"config.kafka.tls.insecure_skip_verify":                    "false",
	"config.kafka.tls.max_version":                             "\"1.3\"",
	"config.kafka.tls.min_version":                             "\"1.2\"",
	"config.log.error_buffer_bytes":                            "0",
	"config.log.max_response_bytes":                            "0",
	"config.log.on_error_only":                                 "false",
	"config.network.timeout_ms":                                "30000",
	"config.network.tls":                                       "false",
	"config.pacing.arrival_process":                            "\"uniform\"",
	"config.pacing.burstiness":                                 "0",
	"config.pacing.delay_ms":                                   "0",
	"config.pacing.interval_ms":                                "0",
	"config.pacing.max_delay_ms":                               "0",
	"config.pacing.max_interval_ms":                            "0",
	"config.pacing.min_delay_ms":                               "0",
	"config.pacing.min_interval_ms":                            "0",
	"config.pacing.quota.adaptive_aimd":                        "false",
	"config.pacing.quota.burst_tokens":                         "0",
	"config.pacing.quota.default_tokens":                       "0",
	"config.pacing.quota.estimated_tokens_per_request":         "0",
	"config.pacing.quota.headroom_ratio":                       "0",
	"config.pacing.quota.rpm":                                  "0",
	"config.pacing.quota.tpm":                                  "0",
	"config.pacing.tps":                                        "0",
	"config.results.message_detail.include_resources":          "false",
	"config.results.message_detail.max_item_bytes":             "0",
	"config.results.message_detail.max_items":                  "0",
	"config.results.message_detail.max_total_bytes":            "0",
	"config.results.message_detail.mode":                       "\"off\"",
	"config.results.message_detail.sample_rate":                "0",
	"config.results.protocol_mix.max_fallback_ratio":           "0.05",
	"config.results.protocol_mix.max_quic_failure_ratio":       "0.05",
	"config.results.protocol_mix.min_samples":                  "20",
	"config.run_logic.block_scheduling":                        "\"sequential\"",
	"config.run_logic.global_iterations":                       "0",
	"config.run_logic.iterations":                              "0",
	"config.run_logic.max_in_flight":                           "0",
	"config.run_logic.max_transactions":                        "0",
	"config.sapgui.auto_logon":                                 "false",
	"config.sapgui.language":                                   "\"EN\"",
	"config.sapgui.session_behavior":                           "\"reuse\"",
	"config.sapgui.sync_timeout_ms":                            "30000",
	"config.soap.fault_handling.fail_on_fault":                 "false",
	"config.soap.version":                                      "\"1.1\"",
	"config.soap.ws_security.timestamp.ttl_seconds":            "0",
	"config.soap.ws_security.username_token.created":           "false",
	"config.soap.ws_security.username_token.nonce":             "false",
	"config.soap.ws_security.username_token.password_type":     "\"text\"",
	"config.think_time.distribution":                           "\"uniform\"",
	"config.think_time.force":                                  "false",
	"config.think_time.ignore":                                 "false",
	"config.think_time.limit_ms":                               "0",
	"config.think_time.max_ms":                                 "0",
	"config.think_time.max_percent":                            "0",
	"config.think_time.min_ms":                                 "0",
	"config.think_time.min_percent":                            "0",
	"config.think_time.multiplier":                             "1",
	"config.think_time.std_ms":                                 "0",
	"config.transaction_sla.default_required_met_pct":          "95",
	"config.web_runtime.data_formatting.auto_detect":           "false",
	"config.web_runtime.network_simulation.bandwidth_kbps":     "0",
	"config.web_runtime.network_simulation.jitter_ms":          "0",
	"config.web_runtime.network_simulation.latency_ms":         "0",
	"config.web_runtime.network_simulation.packet_loss_pct":    "0",
	"config.web_runtime.streaming.bandwidth_estimation":        "\"rolling\"",
	"config.web_runtime.streaming.buffer_size_seconds":         "0",
	"config.web_runtime.streaming.fixed_bitrate_kbps":          "0",
	"config.websocket.callback_interval_ms":                    "500",
	"config.websocket.compression":                             "false",
	"config.websocket.max_message_size":                        "1048576",
	"config.websocket.read_timeout_ms":                         "30000",
	"config.websocket.reconnect":                               "true",
	"config.websocket.write_timeout_ms":                        "10000",
}

func TestConfigCatalogDefaultsAreReviewed(t *testing.T) {
	raw, err := json.Marshal(DefaultScriptConfig())
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	leaves := map[string]any{}
	flattenDefaultConfig("config", tree, leaves)
	seen := map[string]bool{}
	for _, entry := range ConfigCatalog() {
		if entry.Default == nil {
			continue
		}
		// TestConfigCatalogDefaultsMatchDefaultScriptConfig compares these.
		if value, ok := leaves[entry.Path]; ok && value != "" && entry.Path != "config.browser.orientation" {
			continue
		}
		seen[entry.Path] = true
		got := fmt.Sprintf("%#v", entry.Default)
		want, ok := reviewedCatalogDefaults[entry.Path]
		switch {
		case !ok:
			t.Errorf("%s: Default %s is not reviewed; check it against the runtime fallback and add it to reviewedCatalogDefaults", entry.Path, got)
		case got != want:
			t.Errorf("%s: Default %s, reviewed value %s", entry.Path, got, want)
		}
	}
	for path := range reviewedCatalogDefaults {
		if !seen[path] {
			t.Errorf("%s: reviewed default no longer stated by the catalog", path)
		}
	}
}

// The Java VUser runner reads these from the operator environment, never from
// the script (pkg/engine appendJavaVuserConfig), so no import, debug or
// scenario surface offers them.
func TestConfigCatalogJavaRunnerSettingsAreOperatorOwned(t *testing.T) {
	for _, path := range []string{"config.java_vuser.enabled", "config.java_vuser.runner_command", "config.java_vuser.harness_jar", "config.java_vuser.work_dir", "config.java_vuser.max_processes"} {
		meta := catalogEntry(t, path)
		for _, scope := range []string{ConfigScopeImport, ConfigScopeDebug, ConfigScopeScenario} {
			if slices.Contains(meta.Scopes, scope) {
				t.Errorf("%s: operator-owned runner setting carries the %s scope", path, scope)
			}
		}
		if !strings.Contains(meta.Description, "operator") {
			t.Errorf("%s: description %q must say the operator sets it", path, meta.Description)
		}
	}
}
