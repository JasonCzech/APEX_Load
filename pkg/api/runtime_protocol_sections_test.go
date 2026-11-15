package api

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
)

func intPtr(v int) *int { return &v }

// Every native protocol section is wired through each path by the same JSON
// key: the override and ScriptConfig share it, override_fields accepts it,
// apply-to-groups and the command center know it, and the legacy field list
// names it.
func TestRuntimeProtocolSectionsAreWiredEverywhere(t *testing.T) {
	want := []string{"kafka", "jms", "eventhubs", "grpc", "database", "network", "appium", "java_http"}
	if !slices.Equal(runtimeProtocolOverrideSections, want) {
		t.Fatalf("sections = %v, want %v", runtimeProtocolOverrideSections, want)
	}
	for _, key := range want {
		if !allowedScriptConfigOverrideSections[key] {
			t.Errorf("%s: override_fields rejects the section", key)
		}
		if !runtimeOverrideFieldKeys[key] || !commandCenterRuntimeFieldKeys[key] {
			t.Errorf("%s: not an apply-to-groups / command-center field", key)
		}
		if got, err := normalizeOneRuntimeOverrideField("config." + key); err != nil || got != key {
			t.Errorf("%s: normalize = %q, %v", key, got, err)
		}
	}
	o := &RuntimeSettingsOverride{
		Kafka: &dsl.KafkaConfig{Topic: "t"}, JMS: &dsl.JMSConfig{Destination: "q"}, EventHubs: &dsl.EventHubsConfig{EventHub: "h"},
		GRPC: &dsl.GRPCConfig{Authority: "a"}, Database: &dsl.DatabaseConfig{MaxRows: 1}, Network: &dsl.NetworkConfig{Host: "h"},
		Appium: &dsl.AppiumConfig{ElementTimeoutMs: 1}, JavaHTTP: &dsl.JavaHTTPConfig{Codec: "json"},
	}
	if got := effectiveLegacyOverrideFields(o); !slices.Equal(got, want) {
		t.Errorf("legacy fields = %v, want %v", got, want)
	}
	if got := runtimeOverrideFieldNames(o); !slices.Equal(got, want) {
		t.Errorf("archive field names = %v, want %v", got, want)
	}
	if runtimeSettingsOverrideEmpty(&RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{}}) {
		t.Error("an override carrying only an empty kafka section is not empty (v1 clears the section)")
	}
	if copied := replaceRuntimeFields(nil, o, []string{"database"}); copied == nil || copied.Database == nil || copied.Kafka != nil {
		t.Error("replaceRuntimeFields must copy only the requested section")
	}
}

func TestRuntimeProtocolSectionsV1ReplaceWholeSection(t *testing.T) {
	// No protocol: every section is wired at once, so none is skipped as
	// belonging to another protocol (withoutInapplicableRuntimeProtocolSections).
	script := &dsl.Script{Config: dsl.ScriptConfig{
		Kafka:    dsl.KafkaConfig{Topic: "a", ClientID: "keep-me", Properties: map[string]string{"x": "1"}},
		Database: dsl.DatabaseConfig{Driver: "sqlite", ReadOnly: true},
		JavaHTTP: dsl.JavaHTTPConfig{Codec: "json", Accept: "application/json"},
	}}
	overrides := &RuntimeSettingsOverride{
		Kafka:    &dsl.KafkaConfig{Topic: "b"},
		Database: &dsl.DatabaseConfig{},
	}
	original := *script
	if err := applyRuntimeOverrides(script, overrides); err != nil {
		t.Fatal(err)
	}
	if script.Config.Kafka.Topic != "b" || script.Config.Kafka.ClientID != "" || script.Config.Kafka.Properties != nil {
		t.Errorf("kafka = %+v, want whole-section replace", script.Config.Kafka)
	}
	if !reflect.DeepEqual(script.Config.Database, dsl.DatabaseConfig{}) {
		t.Errorf("an empty v1 database section must clear it, got %+v", script.Config.Database)
	}
	if script.Config.JavaHTTP.Accept != "application/json" {
		t.Errorf("an absent section must keep the script's, got %+v", script.Config.JavaHTTP)
	}
	if original.Config.Kafka.Topic != "a" || original.Config.Kafka.Properties["x"] != "1" {
		t.Error("applying overrides mutated the caller's script")
	}
	overrides.Kafka.Topic = "mutated"
	if script.Config.Kafka.Topic != "b" {
		t.Error("the applied section aliases the override")
	}
}

func TestRuntimeProtocolSectionsPartialOverrideFields(t *testing.T) {
	owner := int64(0)
	// No protocol: every section is wired at once, so none is skipped as
	// belonging to another protocol (withoutInapplicableRuntimeProtocolSections).
	script := &dsl.Script{Config: dsl.ScriptConfig{
		Kafka:     dsl.KafkaConfig{Topic: "a", ClientID: "keep", Properties: map[string]string{"keep": "1", "drop": "2"}, Producer: &dsl.KafkaProducerConfig{Retries: intPtr(3), LingerMs: intPtr(5)}},
		Database:  dsl.DatabaseConfig{Driver: "sqlite", ReadOnly: true, MaxRows: 10},
		EventHubs: dsl.EventHubsConfig{EventHub: "h"},
	}}
	overrides := &RuntimeSettingsOverride{
		Kafka:     &dsl.KafkaConfig{Topic: "b", ClientID: "ignored", Properties: map[string]string{"new": "3"}, Producer: &dsl.KafkaProducerConfig{Retries: intPtr(0)}},
		Database:  &dsl.DatabaseConfig{ReadOnly: false, MaxRows: 99},
		EventHubs: &dsl.EventHubsConfig{OwnerLevel: &owner},
		OverrideFields: []string{
			"config.kafka.topic", "kafka.producer.retries", "kafka.properties.new", "kafka.properties.drop",
			"database.read_only", "eventhubs.owner_level",
		},
	}
	if err := applyRuntimeOverrides(script, overrides); err != nil {
		t.Fatal(err)
	}
	k := script.Config.Kafka
	if k.Topic != "b" || k.ClientID != "keep" {
		t.Errorf("kafka topic/client_id = %q/%q", k.Topic, k.ClientID)
	}
	if want := map[string]string{"keep": "1", "new": "3"}; !reflect.DeepEqual(k.Properties, want) {
		t.Errorf("properties = %v, want %v", k.Properties, want)
	}
	if k.Producer == nil || k.Producer.Retries == nil || *k.Producer.Retries != 0 || k.Producer.LingerMs == nil || *k.Producer.LingerMs != 5 {
		t.Errorf("producer = %+v, want retries 0 (explicit) and linger kept", k.Producer)
	}
	if script.Config.Database.ReadOnly || script.Config.Database.MaxRows != 10 || script.Config.Database.Driver != "sqlite" {
		t.Errorf("database = %+v, want only read_only overridden to false", script.Config.Database)
	}
	if script.Config.EventHubs.OwnerLevel == nil || *script.Config.EventHubs.OwnerLevel != 0 || script.Config.EventHubs.EventHub != "h" {
		t.Errorf("eventhubs = %+v, want explicit owner_level 0", script.Config.EventHubs)
	}
}

func TestRuntimeProtocolSectionsMergeAndClone(t *testing.T) {
	base := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Topic: "base"}, Network: &dsl.NetworkConfig{Host: "base"}}
	group := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{ClientID: "group"}}
	merged := mergeRuntimeSettings(base, group)
	if merged.Kafka.ClientID != "group" || merged.Kafka.Topic != "" || merged.Network.Host != "base" {
		t.Errorf("v1 merge = kafka %+v network %+v; group section must replace, absent section inherit", merged.Kafka, merged.Network)
	}
	merged.Kafka.ClientID = "mutated"
	if group.Kafka.ClientID != "group" {
		t.Error("merge aliases the group section")
	}

	partialBase := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Topic: "base"}, OverrideFields: []string{"kafka.topic"}}
	partialGroup := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{ClientID: "group"}, OverrideFields: []string{"kafka.client_id"}}
	merged = mergeRuntimeSettings(partialBase, partialGroup)
	if merged.Kafka == nil || merged.Kafka.Topic != "base" || merged.Kafka.ClientID != "group" {
		t.Fatalf("partial merge kafka = %+v", merged.Kafka)
	}
	if !slices.Equal(merged.OverrideFields, []string{"kafka.topic", "kafka.client_id"}) {
		t.Errorf("partial merge fields = %v", merged.OverrideFields)
	}

	original := &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: map[string]any{"opts": map[string]any{"k": "v"}}}, GRPC: &dsl.GRPCConfig{Metadata: map[string]string{"a": "b"}}}
	clone := cloneRuntimeSettings(original)
	clone.GRPC.Metadata["a"] = "changed"
	clone.Appium.Capabilities["opts"].(map[string]any)["k"] = "changed"
	if original.GRPC.Metadata["a"] != "b" || original.Appium.Capabilities["opts"].(map[string]any)["k"] != "v" {
		t.Error("cloneRuntimeSettings shares protocol section maps")
	}
}

// Each WebSocket leaf listed alone changes only that leaf, and a v1 empty
// websocket section still clears the whole section.
func TestRuntimeWebSocketLeavesOverrideIndividually(t *testing.T) {
	base := dsl.WebSocketConfig{CallbackIntervalMs: 10, ReadTimeoutMs: 20, WriteTimeoutMs: 30, MaxMessageSize: 40, Subprotocol: "base", Origin: "https://base.example", Compression: true, Reconnect: dsl.BoolPtr(true)}
	for _, leaf := range []string{"callback_interval_ms", "read_timeout_ms", "write_timeout_ms", "max_message_size", "subprotocol", "origin", "compression", "reconnect"} {
		script := &dsl.Script{Protocol: "websocket", Config: dsl.ScriptConfig{WebSocket: base}}
		if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{WebSocket: &dsl.WebSocketConfig{}, OverrideFields: []string{"websocket." + leaf}}); err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(script.Config.WebSocket)
		var gotMap, baseMap map[string]any
		_ = json.Unmarshal(got, &gotMap)
		raw, _ := json.Marshal(base)
		_ = json.Unmarshal(raw, &baseMap)
		delete(baseMap, leaf)
		if leaf == "reconnect" {
			// reconnect was a plain omitempty bool: a listed path whose
			// value was dropped is the explicit off a stored row chose.
			baseMap[leaf] = false
		}
		if !reflect.DeepEqual(gotMap, baseMap) {
			t.Errorf("websocket.%s alone: got %v, want %v", leaf, gotMap, baseMap)
		}
	}
	script := &dsl.Script{Protocol: "websocket", Config: dsl.ScriptConfig{WebSocket: base}}
	if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{WebSocket: &dsl.WebSocketConfig{}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(script.Config.WebSocket, dsl.WebSocketConfig{}) {
		t.Errorf("v1 empty websocket section = %+v, want cleared", script.Config.WebSocket)
	}
}

func TestRuntimeJavaVuserTimeoutAndBraceOverrides(t *testing.T) {
	base := dsl.JavaVuserConfig{StartupTimeoutMs: 1000, ActionTimeoutMs: 2000, ParamLeftBrace: "<", ParamRightBrace: ">", JDKHome: "/jdk"}
	// v1: non-zero wins, zero keeps the script's value.
	script := &dsl.Script{Protocol: "java_vuser", Config: dsl.ScriptConfig{JavaVuser: base}}
	if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{ActionTimeoutMs: 5000, ParamLeftBrace: "[[", ParamRightBrace: "]]"}}); err != nil {
		t.Fatal(err)
	}
	j := script.Config.JavaVuser
	if j.StartupTimeoutMs != 1000 || j.ActionTimeoutMs != 5000 || j.ParamLeftBrace != "[[" || j.ParamRightBrace != "]]" || j.JDKHome != "/jdk" {
		t.Errorf("v1 java = %+v", j)
	}
	// Partial: listing a leaf resets it, even to zero.
	script = &dsl.Script{Protocol: "java_vuser", Config: dsl.ScriptConfig{JavaVuser: base}}
	if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{}, OverrideFields: []string{"java_vuser.startup_timeout_ms", "java_vuser.param_left_brace", "java_vuser.param_right_brace"}}); err != nil {
		t.Fatal(err)
	}
	j = script.Config.JavaVuser
	if j.StartupTimeoutMs != 0 || j.ActionTimeoutMs != 2000 || j.ParamLeftBrace != "" || j.ParamRightBrace != "" {
		t.Errorf("partial java = %+v", j)
	}
	// Group merge (v1) is per field.
	merged := mergeRuntimeSettings(
		&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{StartupTimeoutMs: 1, ParamLeftBrace: "<", ParamRightBrace: ">"}},
		&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{ActionTimeoutMs: 2, ParamRightBrace: "}}"}},
	)
	if got := *merged.JavaVuser; got.StartupTimeoutMs != 1 || got.ActionTimeoutMs != 2 || got.ParamLeftBrace != "<" || got.ParamRightBrace != "}}" {
		t.Errorf("merged java = %+v", got)
	}
	// Partial merge keeps listed leaves from both layers.
	merged = mergeRuntimeSettings(
		&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{StartupTimeoutMs: 7}, OverrideFields: []string{"java_vuser.startup_timeout_ms"}},
		&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{ActionTimeoutMs: 9}, OverrideFields: []string{"java_vuser.action_timeout_ms"}},
	)
	if got := *merged.JavaVuser; got.StartupTimeoutMs != 7 || got.ActionTimeoutMs != 9 {
		t.Errorf("partial merged java = %+v", got)
	}
	fields := effectiveLegacyOverrideFields(&RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{StartupTimeoutMs: 1, ActionTimeoutMs: 1, ParamLeftBrace: "<", ParamRightBrace: ">"}})
	if want := []string{"java_vuser.startup_timeout_ms", "java_vuser.action_timeout_ms", "java_vuser.param_left_brace", "java_vuser.param_right_brace"}; !slices.Equal(fields, want) {
		t.Errorf("legacy java fields = %v, want %v", fields, want)
	}
	if projected := runtimeJavaVuserOverrideFromConfig(dsl.JavaVuserConfig{ActionTimeoutMs: 3}); projected == nil || projected.ActionTimeoutMs != 3 {
		t.Errorf("script projection = %+v", projected)
	}
	for _, path := range []string{"java_vuser.startup_timeout_ms", "java_vuser.action_timeout_ms", "java_vuser.param_left_brace", "java_vuser.param_right_brace"} {
		if _, err := normalizeOneRuntimeOverrideField(path); err != nil {
			t.Errorf("%s rejected: %v", path, err)
		}
	}
}

func TestRuntimeProtocolFieldApplicability(t *testing.T) {
	for _, tc := range []struct {
		field, protocol string
		want            bool
	}{
		{"kafka", "kafka", true}, {"kafka", "http", false}, {"jms", "jms-solace", true}, {"jms", "jms-servicebus", true},
		{"jms", "kafka", false}, {"eventhubs", "eventhubs", true}, {"eventhubs", "kafka", false}, {"grpc", "grpc", true},
		{"database", "database", true}, {"network", "network", true}, {"appium", "appium", true},
		{"java_http", "java_http", true}, {"java_http", "http", false}, {"database", "browser", false},
	} {
		if got := fieldApplicableForProtocol(tc.field, tc.protocol); got != tc.want {
			t.Errorf("fieldApplicableForProtocol(%q, %q) = %v, want %v", tc.field, tc.protocol, got, tc.want)
		}
	}
}

// A partial row whose only listed paths belong to another protocol's section
// still applies the compact aliases (iterations, log_level, auto_transactions)
// and env it applies without listing them, and still leaves unlisted sections
// alone. The compact browser alias is a browser setting an HTTP script does
// not read, so it stays out of the HTTP script's config.
func TestStaleProtocolPathsKeepCompactAliasesOnPartialRow(t *testing.T) {
	headless := false
	script := httpScript("alias", "Alias")
	script.Config.Log.Level = "info"
	script.Config.RunLogic.Iterations = 1
	script.Config.HTTP.PageTimeoutMs = 1000
	overrides := &RuntimeSettingsOverride{
		OverrideFields:   []string{"kafka.topic"},
		Kafka:            &dsl.KafkaConfig{Topic: "orders"},
		Iterations:       intPtr(5),
		LogLevel:         "debug",
		AutoTransactions: "per_step",
		Browser:          &RuntimeBrowserOverride{Headless: &headless},
		HTTP:             &dsl.HTTPConfig{PageTimeoutMs: 9999},
	}
	if err := applyRuntimeOverrides(script, overrides); err != nil {
		t.Fatal(err)
	}
	cfg := script.Config
	if cfg.RunLogic.Iterations != 5 || cfg.Log.Level != "debug" || cfg.RunLogic.AutoTransactions != "per_step" {
		t.Errorf("compact aliases dropped: iterations=%d log=%q auto_transactions=%q", cfg.RunLogic.Iterations, cfg.Log.Level, cfg.RunLogic.AutoTransactions)
	}
	if cfg.Browser.Headless != nil {
		t.Errorf("the compact browser alias reached an http script: headless=%v", *cfg.Browser.Headless)
	}
	if cfg.HTTP.PageTimeoutMs != 1000 {
		t.Errorf("an unlisted http section applied: timeout=%d", cfg.HTTP.PageTimeoutMs)
	}
	if cfg.Kafka.Topic != "" {
		t.Errorf("a kafka path applied to an http script: %q", cfg.Kafka.Topic)
	}
	if len(overrides.OverrideFields) != 1 || overrides.Kafka == nil {
		t.Error("pruning modified the stored row")
	}
}

const protocolSecret = "Hunter2-protocol-secret"

func protocolSecretOverride() *RuntimeSettingsOverride {
	return &RuntimeSettingsOverride{
		Kafka: &dsl.KafkaConfig{
			SASLMechanism: "plain", SASLUsername: "kafka-user", SASLPassword: protocolSecret,
			OAuth:             &dsl.KafkaOAuthConfig{Mode: "client_credentials", ClientID: "cid", ClientSecret: protocolSecret},
			SchemaRegistryURL: "https://sr-user:" + protocolSecret + "@sr.example.test",
			Brokers:           []string{"k1.example.test:9092", "u:" + protocolSecret + "@k2.example.test:9092"},
			Properties: map[string]string{
				"sasl.jaas.config":   `org.apache.kafka.common.security.plain.PlainLoginModule required username="u" password="` + protocolSecret + `";`,
				"ssl.key.password":   protocolSecret,
				"request.timeout.ms": "45000",
			},
		},
		JMS:       &dsl.JMSConfig{Username: "jms-user", Password: protocolSecret, BrokerURL: "tcp://b:" + protocolSecret + "@broker.example.test:55555", Properties: map[string]string{"conn": "Endpoint=sb://ns/;SharedAccessKeyName=send;SharedAccessKey=" + protocolSecret}},
		EventHubs: &dsl.EventHubsConfig{ConnectionString: "Endpoint=sb://ns/;SharedAccessKey=" + protocolSecret, CheckpointContainerURL: "https://acct.blob.core.windows.net/c?sv=1&sig=" + protocolSecret},
		GRPC:      &dsl.GRPCConfig{Metadata: map[string]string{"authorization": "Bearer " + protocolSecret, "x-tenant": "east"}},
		Database:  &dsl.DatabaseConfig{Driver: "postgres", DSN: "postgres://app:" + protocolSecret + "@db.example.test/app"},
		Network:   &dsl.NetworkConfig{Username: "mail-user", Password: protocolSecret},
		Appium: &dsl.AppiumConfig{
			ServerURL:    "https://cloud-user:" + protocolSecret + "@hub.example.test/wd/hub",
			Capabilities: map[string]any{"platformName": "iOS", "cloud:options": map[string]any{"accessKey": protocolSecret, "build": "nightly"}},
		},
	}
}

func TestRuntimeProtocolSecretsAreProtectedForExecution(t *testing.T) {
	protected, values, err := protectRuntimeOverrideSecrets("scope", 0, nil, protocolSecretOverride(), false)
	if err != nil {
		t.Fatalf("protect: %v", err)
	}
	payload, _ := json.Marshal(protected)
	for _, leaked := range []string{protocolSecret, "kafka-user", "jms-user", "mail-user"} {
		if strings.Contains(string(payload), leaked) {
			t.Errorf("protected override still holds %q: %s", leaked, payload)
		}
	}
	for _, kept := range []string{"k1.example.test:9092", `"request.timeout.ms":"45000"`, `"x-tenant":"east"`, `"build":"nightly"`, `"platformName":"iOS"`, `"client_id":"cid"`} {
		if !strings.Contains(string(payload), kept) {
			t.Errorf("non-credential value %s was protected: %s", kept, payload)
		}
	}
	found := map[string]bool{}
	for _, value := range values {
		found[value] = true
	}
	for _, want := range []string{protocolSecret, "kafka-user", "postgres://app:" + protocolSecret + "@db.example.test/app", "Bearer " + protocolSecret} {
		if !found[want] {
			t.Errorf("runtime secret values lack %q", want)
		}
	}
	for _, ref := range []string{protected.Kafka.SASLPassword, protected.Kafka.OAuth.ClientSecret, protected.JMS.Password, protected.EventHubs.ConnectionString, protected.Database.DSN, protected.Network.Password, protected.Kafka.Brokers[1]} {
		if !isReservedRuntimeOverrideSecretReference(ref) {
			t.Errorf("%q is not a controller-owned reference", ref)
		}
	}
	// A username with no active credential is an identity, not a secret.
	plain, _, err := protectRuntimeOverrideSecrets("scope", 0, nil, &RuntimeSettingsOverride{Network: &dsl.NetworkConfig{Username: "ops"}, JMS: &dsl.JMSConfig{Username: "ops"}}, false)
	if err != nil || plain.Network.Username != "ops" || plain.JMS.Username != "ops" {
		t.Errorf("inactive usernames = %+v / %+v, %v", plain.Network, plain.JMS, err)
	}
}

func TestRuntimeProtocolSecretReferencesAndNameFields(t *testing.T) {
	ok := &RuntimeSettingsOverride{
		Kafka: &dsl.KafkaConfig{
			SASLPassword: "{{secret.KAFKA_PASSWORD}}", SASLPasswordSecret: "kafka_password",
			OAuth:      &dsl.KafkaOAuthConfig{ClientSecretRef: "{{secret.OAUTH_SECRET}}"},
			Properties: map[string]string{"sasl.jaas.config": `PlainLoginModule required username="u" password="{{secret.KAFKA_PASSWORD}}";`},
		},
		Database:  &dsl.DatabaseConfig{DSNSecret: "orders_dsn"},
		EventHubs: &dsl.EventHubsConfig{ConnectionStringSecret: "EH_CONN"},
		JMS:       &dsl.JMSConfig{TLS: &dsl.JMSTLSConfig{CACertSecret: "{{secret.CA}}"}},
	}
	protected, values, err := protectRuntimeOverrideSecrets("scope", 0, nil, ok, false)
	if err != nil || len(values) != 0 || !reflect.DeepEqual(protected.Kafka, ok.Kafka) {
		t.Fatalf("references must pass through unchanged: %+v values=%v err=%v", protected, values, err)
	}
	for name, bad := range map[string]*RuntimeSettingsOverride{
		"dsn literal in dsn_secret":           {Database: &dsl.DatabaseConfig{DSNSecret: "postgres://user:" + protocolSecret + "@db/app"}},
		"mysql dsn in dsn_secret":             {Database: &dsl.DatabaseConfig{DSNSecret: "app:" + protocolSecret + "@tcp(db:3306)/orders"}},
		"reserved name":                       {Kafka: &dsl.KafkaConfig{SASLPasswordSecret: runtimeOverrideSecretPrefix + "G1_ABC"}},
		"reserved reference":                  {EventHubs: &dsl.EventHubsConfig{ConnectionStringSecret: "{{secret." + runtimeOverrideSecretPrefix + "G1_ABC}}"}},
		"mixed literal and reference":         {Kafka: &dsl.KafkaConfig{SASLPassword: "x{{secret.A}}"}},
		"credential inside a capability list": {Appium: &dsl.AppiumConfig{Capabilities: map[string]any{"args": []any{"--token=" + protocolSecret}}}},
		"jaas literal beside reference":       {Kafka: &dsl.KafkaConfig{Properties: map[string]string{"sasl.jaas.config": `username="{{secret.U}}" password="` + protocolSecret + `";`}}},
	} {
		if _, _, err := protectRuntimeOverrideSecrets("scope", 0, nil, bad, false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRuntimeProtocolSecretsAreMaskedOnRead(t *testing.T) {
	input := protocolSecretOverride()
	before, _ := json.Marshal(input)
	for name, mask := range map[string]func(*RuntimeSettingsOverride) *RuntimeSettingsOverride{
		"stored": maskRuntimeSettings, "editor": maskRuntimeSettingsForEditor,
	} {
		masked := mask(input)
		payload, _ := json.Marshal(masked)
		for _, leaked := range []string{protocolSecret, "kafka-user", "jms-user", "mail-user"} {
			if strings.Contains(string(payload), leaked) {
				t.Errorf("%s mask leaks %q: %s", name, leaked, payload)
			}
		}
		if masked.Kafka.SASLPassword != scrub.Redacted || masked.Database.DSN != scrub.Redacted || masked.GRPC.Metadata["x-tenant"] != "east" || masked.Kafka.Brokers[0] != "k1.example.test:9092" {
			t.Errorf("%s mask = kafka %+v database %+v grpc %+v", name, masked.Kafka, masked.Database, masked.GRPC)
		}
	}
	after, _ := json.Marshal(input)
	if string(before) != string(after) {
		t.Error("masking mutated its input")
	}
	// The protected form stays masked.
	protected, _, _ := protectRuntimeOverrideSecrets("scope", 0, nil, protocolSecretOverride(), false)
	if masked := maskRuntimeSettingsForEditor(protected); masked.Kafka.SASLPassword != scrub.Redacted || masked.Kafka.Properties["ssl.key.password"] != scrub.Redacted {
		t.Errorf("reserved references are not masked: %+v", masked.Kafka)
	}
}

func TestRuntimeProtocolSecretsReconcileMaskedEcho(t *testing.T) {
	prior := protocolSecretOverride()
	incoming := maskRuntimeSettings(prior)
	incoming.Kafka.Topic = "edited"
	reconciled := reconcileGroupRuntimeSecrets(incoming, prior)
	priorJSON, _ := json.Marshal(prior.Kafka)
	reconciled.Kafka.Topic = ""
	gotJSON, _ := json.Marshal(reconciled.Kafka)
	if string(priorJSON) != string(gotJSON) {
		t.Errorf("kafka round trip = %s, want %s", gotJSON, priorJSON)
	}
	for _, pair := range [][2]any{
		{reconciled.JMS, prior.JMS}, {reconciled.EventHubs, prior.EventHubs}, {reconciled.GRPC, prior.GRPC},
		{reconciled.Database, prior.Database}, {reconciled.Network, prior.Network}, {reconciled.Appium, prior.Appium},
	} {
		got, _ := json.Marshal(pair[0])
		want, _ := json.Marshal(pair[1])
		if string(got) != string(want) {
			t.Errorf("round trip = %s, want %s", got, want)
		}
	}
	// "" clears; a sentinel with no prior is dropped, never stored.
	cleared := reconcileGroupRuntimeSecrets(&RuntimeSettingsOverride{
		Kafka:   &dsl.KafkaConfig{SASLPassword: "", Properties: map[string]string{"ssl.key.password": scrub.Redacted}, Brokers: []string{scrub.Redacted}},
		Network: &dsl.NetworkConfig{Password: scrub.Redacted},
	}, nil)
	if cleared.Kafka.SASLPassword != "" || len(cleared.Kafka.Properties) != 0 || len(cleared.Kafka.Brokers) != 0 || cleared.Network.Password != "" {
		t.Errorf("orphan sentinels kept: kafka %+v network %+v", cleared.Kafka, cleared.Network)
	}
	// A broker list whose length changed cannot restore by position: the
	// sentinel is kept so the save is refused rather than silently dropping
	// or misplacing a credential broker.
	reordered := reconcileGroupRuntimeSecrets(&RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Brokers: []string{scrub.Redacted}}}, prior)
	if len(reordered.Kafka.Brokers) != 1 || reordered.Kafka.Brokers[0] != scrub.Redacted {
		t.Errorf("broker sentinel restored across a length change: %v", reordered.Kafka.Brokers)
	}
	if _, _, _, err := protectLegacyRuntimeOverrideSecrets("scope", 0, nil, reordered); err == nil || !strings.Contains(err.Error(), "kafka.brokers.") || !strings.Contains(err.Error(), "the broker list changed") {
		t.Errorf("unmatched broker sentinel saved: %v", err)
	}
}

func TestExecutionPlanRejectsTypedProtocolCredentials(t *testing.T) {
	paths := executionPlanTypedCredentialPaths(protocolSecretOverride())
	for _, want := range []string{
		"kafka.sasl_password", "kafka.oauth.client_secret", "kafka.schema_registry_url", "kafka.brokers.1",
		"kafka.properties.sasl.jaas.config", "kafka.properties.ssl.key.password", "jms.password", "jms.broker_url",
		"jms.properties.conn", "eventhubs.connection_string", "eventhubs.checkpoint_container_url",
		"grpc.metadata.authorization", "database.dsn", "network.password", "appium.server_url",
		"appium.capabilities.cloud:options.accessKey",
	} {
		if !slices.Contains(paths, want) {
			t.Errorf("plan check misses %s (got %v)", want, paths)
		}
	}
	for _, unexpected := range []string{"kafka.sasl_username", "kafka.brokers.0", "kafka.properties.request.timeout.ms", "grpc.metadata.x-tenant", "network.username"} {
		if slices.Contains(paths, unexpected) {
			t.Errorf("plan check flags non-credential %s", unexpected)
		}
	}
	references := &RuntimeSettingsOverride{
		Kafka:    &dsl.KafkaConfig{SASLPassword: "{{secret.KAFKA}}", SASLPasswordSecret: "KAFKA", Properties: map[string]string{"sasl.jaas.config": `password="{{secret.KAFKA}}";`}},
		Database: &dsl.DatabaseConfig{DSN: "{{secret.DSN}}"},
		GRPC:     &dsl.GRPCConfig{Metadata: map[string]string{"authorization": "Bearer {{secret.TOKEN}}"}},
	}
	if got := executionPlanTypedCredentialPaths(references); len(got) != 0 {
		t.Errorf("references flagged: %v", got)
	}
	reserved := &RuntimeSettingsOverride{
		Database: &dsl.DatabaseConfig{DSN: "{{secret." + runtimeOverrideSecretPrefix + "G1_A}}", DSNSecret: "postgres://u:p@db/app"},
		Kafka:    &dsl.KafkaConfig{Properties: map[string]string{"x": "a {{secret." + runtimeOverrideSecretPrefix + "G1_A}}"}},
	}
	if got := executionPlanTypedCredentialPaths(reserved); !slices.Contains(got, "database.dsn") || !slices.Contains(got, "database.dsn_secret") || !slices.Contains(got, "kafka.properties.x") {
		t.Errorf("reserved references / literal secret names not flagged: %v", got)
	}
	// A stored row that predates the check is masked on read.
	row, _ := json.Marshal(protocolSecretOverride())
	masked, changed := maskExecutionPlanRuntimeOverridesRow(row)
	if !changed || strings.Contains(string(masked), protocolSecret) {
		t.Errorf("plan row mask leaks: changed=%v %s", changed, masked)
	}
}

// Apply-to-groups copies a section's settings but never its credentials: the
// target inherits them from its own script (override_fields leave them out),
// or keeps the credential its own prior override set.
func TestApplyToGroupsKeepsProtocolCredentialsLocal(t *testing.T) {
	source := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{
		Topic: "copied", SASLMechanism: "plain", SASLUsername: "src-user", SASLPassword: "src-secret",
		Properties: map[string]string{"ssl.key.password": "src-key", "acks": "all"},
	}}
	next := replaceRuntimeFields(nil, source, []string{"kafka"})
	next = keepTargetProtocolCredentials(next, nil, "kafka")
	if next.Kafka.SASLPassword != "" || next.Kafka.SASLUsername != "" || next.Kafka.Properties["ssl.key.password"] != "" || next.Kafka.Topic != "copied" {
		t.Fatalf("copied kafka = %+v", next.Kafka)
	}
	for _, path := range []string{"kafka.sasl_password", "kafka.sasl_username", "kafka.properties.ssl.key.password"} {
		if overrideFieldsCoverPath(next.OverrideFields, path) {
			t.Errorf("override_fields %v cover credential %s", next.OverrideFields, path)
		}
	}
	for _, path := range []string{"kafka.topic", "kafka.sasl_mechanism", "kafka.properties.acks"} {
		if !overrideFieldsCoverPath(next.OverrideFields, path) {
			t.Errorf("override_fields %v drop copied %s", next.OverrideFields, path)
		}
	}
	script := &dsl.Script{Protocol: "kafka", Config: dsl.ScriptConfig{Kafka: dsl.KafkaConfig{SASLUsername: "own-user", SASLPassword: "{{secret.OWN}}", Properties: map[string]string{"ssl.key.password": "{{secret.OWN_KEY}}"}}}}
	if err := applyRuntimeOverrides(script, next); err != nil {
		t.Fatal(err)
	}
	if k := script.Config.Kafka; k.SASLUsername != "own-user" || k.SASLPassword != "{{secret.OWN}}" || k.Properties["ssl.key.password"] != "{{secret.OWN_KEY}}" || k.Properties["acks"] != "all" || k.Topic != "copied" {
		t.Errorf("target kafka after copy = %+v", k)
	}

	prior := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{SASLPassword: "{{secret." + runtimeOverrideSecretPrefix + "G2_OWN}}"}}
	kept := keepTargetProtocolCredentials(replaceRuntimeFields(prior, source, []string{"kafka"}), prior, "kafka")
	if kept.Kafka.SASLPassword != prior.Kafka.SASLPassword {
		t.Errorf("target's own sealed password = %q, want kept", kept.Kafka.SASLPassword)
	}
	if !overrideFieldsCoverPath(kept.OverrideFields, "kafka.sasl_password") {
		t.Errorf("kept own password is not listed: %v", kept.OverrideFields)
	}
	// A section without credentials copies as v1.
	plain := keepTargetProtocolCredentials(replaceRuntimeFields(nil, &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Topic: "t"}}, []string{"kafka"}), nil, "kafka")
	if len(plain.OverrideFields) != 0 || plain.Kafka.Topic != "t" {
		t.Errorf("credential-free copy = %+v", plain)
	}
}

// Protected references pass script validation, so overriding a credential
// never turns a valid script invalid.
func TestProtectedProtocolOverridesStillValidate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		script    *dsl.Script
		overrides *RuntimeSettingsOverride
	}{
		{
			name:      "kafka sasl",
			script:    &dsl.Script{Name: "k", Protocol: "kafka", Config: dsl.ScriptConfig{Kafka: dsl.KafkaConfig{Mock: true, Topic: "orders"}}, Actions: []dsl.Action{{Name: "produce", Type: "kafka_produce", Body: "{}"}}},
			overrides: &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Mock: true, Topic: "orders", SecurityProtocol: "sasl_ssl", SASLMechanism: "plain", SASLUsername: "u", SASLPassword: protocolSecret}},
		},
		{
			name:      "database dsn",
			script:    &dsl.Script{Name: "d", Protocol: "database", Config: dsl.ScriptConfig{Database: dsl.DatabaseConfig{Driver: "postgres", DSNSecret: "orders_dsn"}}, Actions: []dsl.Action{{Name: "ping", Type: "db_query", Target: "SELECT 1"}}},
			overrides: &RuntimeSettingsOverride{Database: &dsl.DatabaseConfig{Driver: "postgres", DSN: "postgres://app:" + protocolSecret + "@db.example.test/app"}},
		},
		{
			name:      "kafka schema registry url",
			script:    &dsl.Script{Name: "k", Protocol: "kafka", Config: dsl.ScriptConfig{Kafka: dsl.KafkaConfig{Mock: true, Topic: "orders"}}, Actions: []dsl.Action{{Name: "produce", Type: "kafka_produce", Body: "{}"}}},
			overrides: &RuntimeSettingsOverride{OverrideFields: []string{"kafka.schema_registry_url"}, Kafka: &dsl.KafkaConfig{SchemaRegistryURL: "https://registry:" + protocolSecret + "@sr.example.test"}},
		},
		{
			name:      "partial database secret name over a script dsn",
			script:    &dsl.Script{Name: "d", Protocol: "database", Config: dsl.ScriptConfig{Database: dsl.DatabaseConfig{Driver: "postgres", DSN: "postgres://app:" + protocolSecret + "@script-db.example.test/app"}}, Actions: []dsl.Action{{Name: "ping", Type: "db_query", Target: "SELECT 1"}}},
			overrides: &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn_secret", "kafka.sasl_password"}, Database: &dsl.DatabaseConfig{DSNSecret: "ORDERS_DSN"}, Kafka: &dsl.KafkaConfig{SASLPassword: protocolSecret}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if issues := validateStoredExecutionScript(tc.script); len(issues) != 0 {
				t.Fatalf("fixture invalid: %v", issues)
			}
			protected, values, err := protectRuntimeOverrideSecrets("scope", 0, tc.script, tc.overrides, true)
			if err != nil || len(values) == 0 {
				t.Fatalf("protect: values=%v err=%v", values, err)
			}
			script := *tc.script
			if err := applyRuntimeOverrides(&script, protected); err != nil {
				t.Fatal(err)
			}
			if issues := validateStoredExecutionScript(&script); len(issues) != 0 {
				t.Fatalf("protected override invalidates the script: %v", issues)
			}
			payload, _ := json.Marshal(script)
			if strings.Contains(string(payload), protocolSecret) {
				t.Fatalf("executed script holds the credential: %s", payload)
			}
		})
	}
}

// A credential typed into a protocol-section override is sealed, and the
// sealed reference then travels the whole run path: the executed and the
// distributed script hold no plaintext, the distributed secret bundle carries
// every sealed value, and the redaction set built from that bundle (plus the
// protocol auth composites a generator derives) masks the raw value and the
// spellings a protocol error or trace would print.
func TestSealedProtocolSectionOverrideCredentialsReachBundleAndRedaction(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	kafkaScript := func(kafka dsl.KafkaConfig) *dsl.Script {
		kafka.Mock, kafka.Topic = true, "orders"
		return &dsl.Script{ID: "k", Name: "k", Protocol: "kafka", Version: "1.0", Config: dsl.ScriptConfig{Kafka: kafka}, Actions: []dsl.Action{{Name: "produce", Type: "kafka_produce", Body: "{}"}}}
	}
	databaseScript := &dsl.Script{ID: "d", Name: "d", Protocol: "database", Version: "1.0", Config: dsl.ScriptConfig{Database: dsl.DatabaseConfig{Driver: "postgres", DSNSecret: "orders_dsn"}}, Actions: []dsl.Action{{Name: "ping", Type: "db_query", Target: "SELECT 1"}}}
	for _, tc := range []struct {
		name      string
		script    *dsl.Script
		overrides *RuntimeSettingsOverride
		plaintext []string
		probes    []string
	}{
		{
			name:   "kafka sasl and schema registry, whole section",
			script: kafkaScript(dsl.KafkaConfig{}),
			overrides: &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Mock: true, Topic: "orders", SecurityProtocol: "sasl_ssl", SASLMechanism: "plain", SASLUsername: "kafka-user", SASLPassword: "KafkaPw9xAbCd",
				SchemaRegistryURL: "https://sr-user:SrPw9xAbCdEf@sr.example.test"}},
			plaintext: []string{"KafkaPw9xAbCd", "SrPw9xAbCdEf"},
			probes: []string{
				"auth failed for password KafkaPw9xAbCd",
				"401 for SrPw9xAbCdEf",
				"Authorization: Basic " + b64("sr-user:SrPw9xAbCdEf"),
				"GET https://sr-user:SrPw9xAbCdEf@sr.example.test/subjects",
			},
		},
		{
			name:      "kafka sasl password, partial row",
			script:    kafkaScript(dsl.KafkaConfig{SecurityProtocol: "sasl_ssl", SASLMechanism: "plain", SASLUsername: "script-user", SASLPasswordSecret: "KAFKA_PW"}),
			overrides: &RuntimeSettingsOverride{OverrideFields: []string{"kafka.sasl_password"}, Kafka: &dsl.KafkaConfig{SASLPassword: "KafkaPartPw9xAb"}},
			plaintext: []string{"KafkaPartPw9xAb"},
			probes:    []string{"pw=KafkaPartPw9xAb"},
		},
		{
			name:   "kafka oauth client secret",
			script: kafkaScript(dsl.KafkaConfig{}),
			overrides: &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Mock: true, Topic: "orders", SecurityProtocol: "sasl_ssl", SASLMechanism: "oauthbearer",
				OAuth: &dsl.KafkaOAuthConfig{Mode: "client_credentials", TokenURL: "https://idp.example.test/token", ClientID: "cid", ClientSecret: "OauthSecret9xAb", AuthenticationMethod: "client_secret_basic"}}},
			plaintext: []string{"OauthSecret9xAb"},
			probes:    []string{"client_secret=OauthSecret9xAb", "Basic " + b64("cid:OauthSecret9xAb")},
		},
		{
			name:      "database dsn url, whole section",
			script:    databaseScript,
			overrides: &RuntimeSettingsOverride{Database: &dsl.DatabaseConfig{Driver: "postgres", DSN: "postgres://app:DbPw%409xAbCd@db.example.test/app?sslmode=require"}},
			plaintext: []string{"DbPw%409xAbCd", "DbPw@9xAbCd"},
			probes: []string{
				"open postgres://app:DbPw%409xAbCd@db.example.test/app?sslmode=require failed",
				`pq: password "DbPw@9xAbCd" rejected`,
				"host=db.example.test user=app password=DbPw@9xAbCd",
			},
		},
		{
			name:      "database keyword dsn, partial row over a secret name",
			script:    databaseScript,
			overrides: &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn"}, Database: &dsl.DatabaseConfig{DSN: "host=db.example.test user=app password=DbKwPw9xAbCd dbname=app"}},
			plaintext: []string{"DbKwPw9xAbCd"},
			probes:    []string{"password authentication failed (DbKwPw9xAbCd)"},
		},
		{
			name:      "jms password and broker url",
			script:    &dsl.Script{ID: "j", Name: "j", Protocol: "jms-solace", Version: "1.0", Config: dsl.ScriptConfig{JMS: dsl.JMSConfig{Provider: "solace", Mock: true, Destination: "orders", DestinationType: "queue"}}, Actions: []dsl.Action{{Name: "publish", Type: "jms_publish", Body: "{}"}}},
			overrides: &RuntimeSettingsOverride{JMS: &dsl.JMSConfig{Provider: "solace", Mock: true, Destination: "orders", DestinationType: "queue", Username: "jms-user", Password: "JmsPw9xAbCdEf", BrokerURL: "amqps://url-user:JmsUrlPw9xAbCd@broker.example.test:5671"}},
			plaintext: []string{"JmsPw9xAbCdEf", "JmsUrlPw9xAbCd"},
			probes:    []string{"SASL failed JmsPw9xAbCdEf", "dial amqps://url-user:JmsUrlPw9xAbCd@broker.example.test:5671", "bad credentials JmsUrlPw9xAbCd"},
		},
		{
			name:      "event hubs connection string",
			script:    &dsl.Script{ID: "e", Name: "e", Protocol: "eventhubs", Version: "1.0", Config: dsl.ScriptConfig{EventHubs: dsl.EventHubsConfig{Mock: true, EventHub: "orders"}}, Actions: []dsl.Action{{Name: "send", Type: "eventhubs_produce", Body: "{}"}}},
			overrides: &RuntimeSettingsOverride{EventHubs: &dsl.EventHubsConfig{Mock: true, EventHub: "orders", ConnectionString: "Endpoint=sb://ns.servicebus.windows.net/;SharedAccessKeyName=send;SharedAccessKey=EhKey9xAbCdEfGh=="}},
			plaintext: []string{"EhKey9xAbCdEfGh=="},
			probes:    []string{"Endpoint=sb://ns.servicebus.windows.net/;SharedAccessKeyName=send;SharedAccessKey=EhKey9xAbCdEfGh==", "invalid key EhKey9xAbCdEfGh=="},
		},
		{
			name:      "grpc metadata",
			script:    &dsl.Script{ID: "g", Name: "g", Protocol: "grpc", Version: "1.0", Config: dsl.ScriptConfig{BaseURL: "dns:///grpc.example.test:443", GRPC: dsl.GRPCConfig{UseReflection: true}}, Actions: []dsl.Action{{Name: "call", Type: "grpc_unary", Target: "/payments.Service/Authorize", Body: "{}"}}},
			overrides: &RuntimeSettingsOverride{GRPC: &dsl.GRPCConfig{UseReflection: true, Metadata: map[string]string{"authorization": "Bearer GrpcTok9xAbCdEf", "x-tenant": "east"}}},
			plaintext: []string{"GrpcTok9xAbCdEf"},
			probes:    []string{"authorization: Bearer GrpcTok9xAbCdEf", `{"error":"token GrpcTok9xAbCdEf expired"}`},
		},
		{
			name:      "appium capability and server url",
			script:    &dsl.Script{ID: "a", Name: "a", Protocol: "appium", Version: "1.0", Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{ServerURL: "http://127.0.0.1:4723", Capabilities: map[string]any{"platformName": "iOS"}}}, Actions: []dsl.Action{{Name: "tap", Type: "appium_tap", Target: "~login"}}},
			overrides: &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{ServerURL: "https://cloud-user:AppUrlKey9xAbCd@hub.example.test/wd/hub", Capabilities: map[string]any{"platformName": "iOS", "sauce:options": map[string]any{"accessKey": "CapKey9xAbCdEf", "build": "nightly"}}}},
			plaintext: []string{"AppUrlKey9xAbCd", "CapKey9xAbCdEf"},
			probes:    []string{`{"accessKey":"CapKey9xAbCdEf"}`, "401 AppUrlKey9xAbCd", "Basic " + b64("cloud-user:AppUrlKey9xAbCd")},
		},
		{
			name:      "network smtp password",
			script:    &dsl.Script{ID: "n", Name: "n", Protocol: "network", Version: "1.0", Config: dsl.ScriptConfig{Network: dsl.NetworkConfig{Subprotocol: "smtp", Host: "mail.example.test", Port: 587}}, Actions: []dsl.Action{{Name: "send", Type: "smtp_send", Body: "hi"}}},
			overrides: &RuntimeSettingsOverride{Network: &dsl.NetworkConfig{Subprotocol: "smtp", Host: "mail.example.test", Port: 587, Username: "mail-user", Password: "MailPw9xAbCdEf", From: "a@example.test", To: []string{"b@example.test"}}},
			plaintext: []string{"MailPw9xAbCdEf"},
			probes:    []string{"535 MailPw9xAbCdEf", "AUTH PLAIN " + b64("\x00mail-user\x00MailPw9xAbCdEf")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if issues := validateStoredExecutionScript(tc.script); len(issues) != 0 {
				t.Fatalf("fixture invalid: %v", issues)
			}
			protected, values, err := protectRuntimeOverrideSecrets("scenario-1", 0, tc.script, tc.overrides, true)
			if err != nil || len(values) == 0 {
				t.Fatalf("protect: values=%d err=%v", len(values), err)
			}
			script := cloneScriptDefinition(tc.script)
			if err := applyRuntimeOverrides(script, protected); err != nil {
				t.Fatalf("apply: %v", err)
			}
			if issues := validateStoredExecutionScript(script); len(issues) != 0 {
				t.Fatalf("sealed override invalidates the script: %v", issues)
			}
			payload, _ := json.Marshal(script)
			staged, _, _, err := generatorrpc.PrepareDistributedScript(script)
			if err != nil {
				t.Fatalf("PrepareDistributedScript: %v", err)
			}
			for _, plain := range tc.plaintext {
				if strings.Contains(string(payload), plain) || strings.Contains(string(staged), plain) {
					t.Fatalf("executed or distributed script holds %q", plain)
				}
			}
			referenced, err := filterReferencedRuntimeSecretValues(script, values)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(referenced, values) {
				t.Fatalf("the executed script references %d of %d sealed values", len(referenced), len(values))
			}
			bundle, err := resolveDistributedSecretBundle(script, overlayRuntimeSecretResolver(referenced, nil))
			if err != nil {
				t.Fatalf("resolveDistributedSecretBundle: %v", err)
			}
			for name, value := range values {
				if bundle[name] != value {
					t.Fatalf("distributed bundle is missing sealed %s", name)
				}
			}
			// What a generator registers: the bundle values (short sealed
			// identities aside) plus the derived protocol auth composites.
			bundleResolver := engine.SecretResolverFunc(func(name string) (string, bool) {
				value, ok := bundle[name]
				return value, ok
			})
			redactValues := append(runtimeSecretValueList(engine.WithoutShortIdentityOverrideSecrets(script, bundle)), engine.RuntimeProtocolAuthCompositeValues(script, bundleResolver)...)
			matcher, err := engine.WithSecretValueRedactionChecked(nil, redactValues)
			if err != nil {
				t.Fatal(err)
			}
			for _, probe := range tc.probes {
				scrubbed := matcher.ScrubText(probe)
				if scrubbed == probe {
					t.Errorf("run evidence %q is not masked", probe)
				}
				for _, plain := range tc.plaintext {
					if strings.Contains(scrubbed, plain) {
						t.Errorf("run evidence %q still shows %q after masking: %q", probe, plain, scrubbed)
					}
				}
			}
		})
	}
}

func kafkaScriptForProtocolApply(id string) *dsl.Script {
	return &dsl.Script{
		ID: id, Name: id, Protocol: "kafka", Version: "1.0",
		Config:  dsl.ScriptConfig{Kafka: dsl.KafkaConfig{Mock: true, Topic: "orders"}},
		Actions: []dsl.Action{{Name: "produce", Type: "kafka_produce", Body: "{}"}},
	}
}

// A scenario stores a typed Kafka SASL password sealed, returns it masked,
// reconciles an echoed mask back to the sealed reference, and apply-to-groups
// copies the section without the source group's credential.
func TestScenarioKafkaOverrideCredentialLifecycle(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(kafkaScriptForProtocolApply("kafka-source"))
	server.runner.StoreScript(kafkaScriptForProtocolApply("kafka-target"))
	kafka := func(topic, password string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Mock: true, Topic: topic, SecurityProtocol: "sasl_ssl", SASLMechanism: "plain", SASLUsername: "kafka-user", SASLPassword: password}}
	}
	request := CreateScenarioRequest{
		Name: "Kafka credentials", Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "kafka-source", VUsers: 1, RuntimeSettings: kafka("copied-topic", "source-typed-secret")},
			{Name: "Target", ScriptID: "kafka-target", VUsers: 1, RuntimeSettings: kafka("target-topic", "target-typed-secret")},
		},
	}
	scenario, err := server.runner.StoreScenario(request)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	stored := server.runner.scenarios[scenario.ID]
	sourceRef := stored.Scripts[0].RuntimeSettings.Kafka.SASLPassword
	targetRef := stored.Scripts[1].RuntimeSettings.Kafka.SASLPassword
	if !isReservedRuntimeOverrideSecretReference(sourceRef) || !isReservedRuntimeOverrideSecretReference(targetRef) || sourceRef == targetRef {
		t.Fatalf("typed passwords must be sealed per group: %q / %q", sourceRef, targetRef)
	}
	masked, _ := json.Marshal(maskStoredScenarioForEditor(stored))
	if strings.Contains(string(masked), "typed-secret") || strings.Contains(string(masked), runtimeOverrideSecretPrefix) {
		t.Fatalf("scenario read leaks a credential or internal reference: %s", masked)
	}

	_, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"kafka"}})
	if err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	target := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	if target == nil || target.Kafka == nil || target.Kafka.Topic != "copied-topic" {
		t.Fatalf("target kafka = %+v, want the copied topic", target)
	}
	if target.Kafka.SASLPassword != targetRef {
		t.Fatalf("target password = %q, want its own sealed %q (never the source's %q)", target.Kafka.SASLPassword, targetRef, sourceRef)
	}
}

// Reconnect off must survive storage and layering: an explicit false in a
// partial row wins over a script's true, a stored partial row whose false was
// dropped by the old omitempty bool still reads as off, and a v1 whole-section
// row without the field keeps the adapter default (unset).
func TestRuntimeWebSocketReconnectOffOverridesScript(t *testing.T) {
	var decoded RuntimeSettingsOverride
	if err := json.Unmarshal([]byte(`{"override_fields":["websocket.reconnect"],"websocket":{"reconnect":false}}`), &decoded); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(decoded)
	if !strings.Contains(string(raw), `"reconnect":false`) {
		t.Fatalf("explicit reconnect false lost on round trip: %s", raw)
	}
	base := func() *dsl.Script {
		return &dsl.Script{Protocol: "websocket", Config: dsl.ScriptConfig{WebSocket: dsl.WebSocketConfig{ReadTimeoutMs: 20, Reconnect: dsl.BoolPtr(true)}}}
	}
	for name, override := range map[string]*RuntimeSettingsOverride{
		"explicit false":       &decoded,
		"stored without value": {OverrideFields: []string{"websocket.reconnect"}, WebSocket: &dsl.WebSocketConfig{}},
		"stored, no section":   {OverrideFields: []string{"config.websocket.reconnect"}},
	} {
		script := base()
		if err := applyRuntimeOverrides(script, override); err != nil {
			t.Fatal(err)
		}
		if r := script.Config.WebSocket.Reconnect; r == nil || *r || script.Config.WebSocket.ReadTimeoutMs != 20 {
			t.Errorf("%s: websocket = %+v (reconnect %v), want reconnect false and the script's other leaves", name, script.Config.WebSocket, r)
		}
	}

	script := base()
	if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{WebSocket: &dsl.WebSocketConfig{ReadTimeoutMs: 50}}); err != nil {
		t.Fatal(err)
	}
	if script.Config.WebSocket.Reconnect != nil {
		t.Errorf("v1 whole-section row without reconnect: reconnect = %v, want unset", *script.Config.WebSocket.Reconnect)
	}

	// Layering a group row on a scenario root that turned reconnect off keeps it off.
	root := &RuntimeSettingsOverride{OverrideFields: []string{"websocket.reconnect"}, WebSocket: &dsl.WebSocketConfig{}}
	group := &RuntimeSettingsOverride{OverrideFields: []string{"websocket.read_timeout_ms"}, WebSocket: &dsl.WebSocketConfig{ReadTimeoutMs: 75}}
	merged := mergeRuntimeSettings(root, group)
	script = base()
	if err := applyRuntimeOverrides(script, merged); err != nil {
		t.Fatal(err)
	}
	if r := script.Config.WebSocket.Reconnect; r == nil || *r || script.Config.WebSocket.ReadTimeoutMs != 75 {
		t.Errorf("merged root+group: websocket = %+v, want reconnect false and read timeout 75", script.Config.WebSocket)
	}
}

// A Kafka OAuth token endpoint carrying a credential query is refused with a
// message naming the query and the client secret fields, not sealed into a
// value the endpoint validation then calls a non-HTTPS URL.
func TestKafkaOAuthTokenURLCredentialQueryIsRefusedByName(t *testing.T) {
	override := &RuntimeSettingsOverride{
		OverrideFields: []string{"kafka.oauth.token_url"},
		Kafka:          &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{TokenURL: "https://idp.example.test/token?client_secret=" + protocolSecret}},
	}
	_, _, err := protectRuntimeOverrideSecrets("scope", 0, nil, override, true)
	if err == nil {
		t.Fatal("a token URL with a credential query was accepted")
	}
	for _, want := range []string{"kafka.oauth.token_url", "query", "kafka.oauth.client_secret", "client_secret_ref"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), protocolSecret) || strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("error %q", err)
	}

	// A credential in the user info is named as such, not as a query.
	userinfo := &RuntimeSettingsOverride{
		OverrideFields: []string{"kafka.oauth.token_url"},
		Kafka:          &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{TokenURL: "https://client:" + protocolSecret + "@idp.example.test/token"}},
	}
	_, _, err = protectRuntimeOverrideSecrets("scope", 0, nil, userinfo, true)
	if err == nil || !strings.Contains(err.Error(), "in its user info;") || strings.Contains(err.Error(), "query") || strings.Contains(err.Error(), protocolSecret) {
		t.Fatalf("user info credential error = %v", err)
	}
	both := &RuntimeSettingsOverride{
		OverrideFields: []string{"kafka.oauth.token_url"},
		Kafka:          &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{TokenURL: "https://client:" + protocolSecret + "@idp.example.test/token?client_secret=" + protocolSecret}},
	}
	_, _, err = protectRuntimeOverrideSecrets("scope", 0, nil, both, true)
	if err == nil || !strings.Contains(err.Error(), "in its user info and query;") {
		t.Fatalf("user info and query credential error = %v", err)
	}
	referenced := &RuntimeSettingsOverride{
		OverrideFields: []string{"kafka.oauth.token_url"},
		Kafka:          &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{TokenURL: "https://{{secret.IDP_USER}}:{{secret.IDP_PASS}}@idp.example.test/token?client_secret=" + protocolSecret}},
	}
	_, _, err = protectRuntimeOverrideSecrets("scope", 0, nil, referenced, true)
	if err == nil || !strings.Contains(err.Error(), "in its query;") || strings.Contains(err.Error(), "user info") {
		t.Fatalf("referenced user info with a query credential error = %v", err)
	}

	fragment := &RuntimeSettingsOverride{
		OverrideFields: []string{"kafka.oauth.token_url"},
		Kafka:          &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{TokenURL: "https://idp.example.test/token?audience=orders#access_token=" + protocolSecret}},
	}
	_, _, err = protectRuntimeOverrideSecrets("scope", 0, nil, fragment, true)
	if err == nil || !strings.Contains(err.Error(), "in its fragment;") || strings.Contains(err.Error(), "query") {
		t.Fatalf("fragment credential error = %v", err)
	}
	queryAndFragment := &RuntimeSettingsOverride{
		OverrideFields: []string{"kafka.oauth.token_url"},
		Kafka:          &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{TokenURL: "https://idp.example.test/token?client_secret=" + protocolSecret + "#access_token=" + protocolSecret}},
	}
	_, _, err = protectRuntimeOverrideSecrets("scope", 0, nil, queryAndFragment, true)
	if err == nil || !strings.Contains(err.Error(), "in its query and fragment;") {
		t.Fatalf("query and fragment credential error = %v", err)
	}

	plain := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{TokenURL: "https://idp.example.test/token?audience=orders"}}}
	if _, _, err := protectRuntimeOverrideSecrets("scope", 0, nil, plain, true); err != nil {
		t.Fatalf("a token URL without credentials was refused: %v", err)
	}
}

// Overrides take only a project secret name for the JMS CA certificate; a path
// or inline PEM is refused with a message about the CA certificate.
func TestJMSCACertificateOverrideRefusalNamesTheCertificate(t *testing.T) {
	for name, value := range map[string]string{
		"absolute path": "/etc/pki/corp-ca.pem",
		"inline pem":    "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----",
	} {
		override := &RuntimeSettingsOverride{JMS: &dsl.JMSConfig{TLS: &dsl.JMSTLSConfig{CACertSecret: value}}}
		_, _, err := protectRuntimeOverrideSecrets("scope", 0, nil, override, true)
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if !strings.Contains(err.Error(), "CA certificate") || strings.Contains(err.Error(), "credential itself") {
			t.Fatalf("%s: error %q", name, err)
		}
	}
}

// The HTTP transport, browser, web runtime and browser emulation sections are
// compiled only into scripts whose protocol reads them; the stored row keeps
// them. WebSocket and gRPC adapters read the HTTP section's headers, user
// agent and auth; an unknown protocol keeps every section.
func TestCompileDropsSharedSectionsTheProtocolDoesNotRead(t *testing.T) {
	on := true
	newOverride := func() *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{
			HTTP:             &dsl.HTTPConfig{RequestTimeoutMs: 4321, DefaultHeaders: map[string]string{"X-Probe": "1"}},
			BrowserConfig:    &dsl.BrowserConfig{Locale: "fr-FR"},
			Browser:          &RuntimeBrowserOverride{Headless: &on},
			WebRuntime:       &dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Preset: "3g"}},
			BrowserEmulation: &dsl.BrowserEmulationConfig{Language: "fr-FR"},
			Pacing:           &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 1500},
		}
	}
	const (
		httpRead = 1 << iota
		browserRead
		webRead
	)
	for protocol, reads := range map[string]int{
		"http": httpRead | webRead, "http/2": httpRead | webRead, "soap": httpRead | webRead, "java_http": httpRead | webRead,
		"browser":   httpRead | browserRead | webRead,
		"websocket": httpRead, "grpc": httpRead,
		"kafka": 0, "jms": 0, "eventhubs": 0, "database": 0, "network": 0, "appium": 0, "java_vuser": 0,
		"custom_test_protocol": httpRead | browserRead | webRead,
	} {
		t.Run(protocol, func(t *testing.T) {
			for _, partial := range []bool{false, true} {
				override := newOverride()
				if partial {
					override.OverrideFields = []string{"http.request_timeout_ms", "browser.locale", "browser.headless", "web_runtime.network_simulation", "browser_emulation.language", "pacing"}
				}
				stored := rowJSONForApply(t, override)
				pruned := withoutInapplicableRuntimeProtocolSections(override, protocol)
				if rowJSONForApply(t, override) != stored {
					t.Fatalf("partial=%v: the stored row was modified", partial)
				}
				if (pruned.HTTP != nil) != (reads&httpRead != 0) {
					t.Errorf("partial=%v: http kept = %v", partial, pruned.HTTP != nil)
				}
				if (pruned.BrowserConfig != nil || pruned.Browser != nil) != (reads&browserRead != 0) {
					t.Errorf("partial=%v: browser kept = %v/%v", partial, pruned.BrowserConfig != nil, pruned.Browser != nil)
				}
				if (pruned.WebRuntime != nil) != (reads&webRead != 0) || (pruned.BrowserEmulation != nil) != (reads&webRead != 0) {
					t.Errorf("partial=%v: web_runtime/browser_emulation kept = %v/%v", partial, pruned.WebRuntime != nil, pruned.BrowserEmulation != nil)
				}
				if pruned.Pacing == nil {
					t.Errorf("partial=%v: a universal section was dropped", partial)
				}
				if partial {
					for _, path := range pruned.OverrideFields {
						top := overrideFieldTopSection(path)
						if (top == "http" && reads&httpRead == 0) || (top == "browser" && reads&browserRead == 0) || ((top == "web_runtime" || top == "browser_emulation") && reads&webRead == 0) {
							t.Errorf("override_fields keep %s", path)
						}
					}
					if !slices.Contains(pruned.OverrideFields, "pacing") {
						t.Errorf("override_fields = %v, want pacing kept", pruned.OverrideFields)
					}
				}
			}
			script := &dsl.Script{Protocol: protocol}
			if err := applyRuntimeOverrides(script, newOverride()); err != nil {
				t.Fatal(err)
			}
			if got := script.Config.HTTP.RequestTimeoutMs == 4321; got != (reads&httpRead != 0) {
				t.Errorf("compiled http timeout applied = %v", got)
			}
			if got := script.Config.WebRuntime.NetworkSimulation.Preset == "3g"; got != (reads&webRead != 0) {
				t.Errorf("compiled network simulation applied = %v", got)
			}
		})
	}
}
