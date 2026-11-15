package api

import (
	"slices"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

// credentialSourceScript holds both forms of every credential pair so a test
// can keep the half it needs.
func credentialSourceScript(keep func(cfg *dsl.ScriptConfig)) *dsl.Script {
	script := &dsl.Script{Name: "s", Version: "1"}
	keep(&script.Config)
	return script
}

// A partial override that sets one half of a credential pair replaces the
// whole credential source: the half the script still holds no longer wins.
func TestPartialOverrideOfOneCredentialHalfReplacesTheScriptsOtherHalf(t *testing.T) {
	for _, tc := range []struct {
		name      string
		script    func(cfg *dsl.ScriptConfig)
		override  *RuntimeSettingsOverride
		owned     string
		wantOwned string
		sibling   string
	}{
		{
			name: "database secret name over a script dsn",
			script: func(cfg *dsl.ScriptConfig) {
				cfg.Database = dsl.DatabaseConfig{Driver: "postgres", DSN: "postgres://u:p@script-db/app"}
			},
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn_secret"}, Database: &dsl.DatabaseConfig{DSNSecret: "PROD_ORDERS_DSN"}},
			owned:     "database.dsn_secret",
			wantOwned: "{{secret.PROD_ORDERS_DSN}}",
			sibling:   "database.dsn",
		},
		{
			name: "database dsn over a script secret name",
			script: func(cfg *dsl.ScriptConfig) {
				cfg.Database = dsl.DatabaseConfig{Driver: "postgres", DSNSecret: "PROD_ORDERS_DSN"}
			},
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn"}, Database: &dsl.DatabaseConfig{DSN: "{{secret.OTHER_DSN}}"}},
			owned:     "database.dsn",
			wantOwned: "{{secret.OTHER_DSN}}",
			sibling:   "database.dsn_secret",
		},
		{
			name:      "kafka sasl secret name over a script password",
			script:    func(cfg *dsl.ScriptConfig) { cfg.Kafka = dsl.KafkaConfig{Topic: "t", SASLPassword: "script-pw"} },
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"kafka.sasl_password_secret"}, Kafka: &dsl.KafkaConfig{SASLPasswordSecret: "PROD_PW"}},
			owned:     "kafka.sasl_password_secret",
			wantOwned: "{{secret.PROD_PW}}",
			sibling:   "kafka.sasl_password",
		},
		{
			name:      "kafka sasl password over a script secret name",
			script:    func(cfg *dsl.ScriptConfig) { cfg.Kafka = dsl.KafkaConfig{Topic: "t", SASLPasswordSecret: "SCRIPT_PW"} },
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"kafka.sasl_password"}, Kafka: &dsl.KafkaConfig{SASLPassword: "{{secret.PROD_PW}}"}},
			owned:     "kafka.sasl_password",
			wantOwned: "{{secret.PROD_PW}}",
			sibling:   "kafka.sasl_password_secret",
		},
		{
			name: "kafka oauth client secret over a script secret name",
			script: func(cfg *dsl.ScriptConfig) {
				cfg.Kafka = dsl.KafkaConfig{Topic: "t", OAuth: &dsl.KafkaOAuthConfig{ClientSecretRef: "SCRIPT_REF"}}
			},
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"kafka.oauth.client_secret"}, Kafka: &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{ClientSecret: "{{secret.TYPED}}"}}},
			owned:     "kafka.oauth.client_secret",
			wantOwned: "{{secret.TYPED}}",
			sibling:   "kafka.oauth.client_secret_ref",
		},
		{
			name: "kafka oauth secret name over a script client secret",
			script: func(cfg *dsl.ScriptConfig) {
				cfg.Kafka = dsl.KafkaConfig{Topic: "t", OAuth: &dsl.KafkaOAuthConfig{ClientSecret: "script-secret"}}
			},
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"kafka.oauth.client_secret_ref"}, Kafka: &dsl.KafkaConfig{OAuth: &dsl.KafkaOAuthConfig{ClientSecretRef: "PROD_REF"}}},
			owned:     "kafka.oauth.client_secret_ref",
			wantOwned: "{{secret.PROD_REF}}",
			sibling:   "kafka.oauth.client_secret",
		},
		{
			name: "event hubs secret name over a script connection string",
			script: func(cfg *dsl.ScriptConfig) {
				cfg.EventHubs = dsl.EventHubsConfig{ConnectionString: "Endpoint=sb://script/"}
			},
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"eventhubs.connection_string_secret"}, EventHubs: &dsl.EventHubsConfig{ConnectionStringSecret: "PROD_EH"}},
			owned:     "eventhubs.connection_string_secret",
			wantOwned: "{{secret.PROD_EH}}",
			sibling:   "eventhubs.connection_string",
		},
		{
			name:      "event hubs connection string over a script secret name",
			script:    func(cfg *dsl.ScriptConfig) { cfg.EventHubs = dsl.EventHubsConfig{ConnectionStringSecret: "SCRIPT_EH"} },
			override:  &RuntimeSettingsOverride{OverrideFields: []string{"eventhubs.connection_string"}, EventHubs: &dsl.EventHubsConfig{ConnectionString: "{{secret.PROD_EH}}"}},
			owned:     "eventhubs.connection_string",
			wantOwned: "{{secret.PROD_EH}}",
			sibling:   "eventhubs.connection_string_secret",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := credentialSourceScript(tc.script)
			if err := applyRuntimeOverrides(script, tc.override); err != nil {
				t.Fatal(err)
			}
			if got := runtimeCredentialSourceField(&script.Config, tc.owned); got == nil || *got != tc.wantOwned {
				t.Fatalf("%s = %v, want %q", tc.owned, got, tc.wantOwned)
			}
			if got := runtimeCredentialSourceField(&script.Config, tc.sibling); got != nil && *got != "" {
				t.Fatalf("%s from the script survived the override: %q", tc.sibling, *got)
			}
		})
	}
}

func TestPartialCredentialHalfKeepsTheScriptsOtherHalfWhenNotReplacing(t *testing.T) {
	scriptDSN := "postgres://u:p@script-db/app"
	t.Run("listed empty half", func(t *testing.T) {
		script := credentialSourceScript(func(cfg *dsl.ScriptConfig) { cfg.Database = dsl.DatabaseConfig{Driver: "postgres", DSN: scriptDSN} })
		override := &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn_secret"}, Database: &dsl.DatabaseConfig{}}
		if err := applyRuntimeOverrides(script, override); err != nil {
			t.Fatal(err)
		}
		if script.Config.Database.DSN != scriptDSN {
			t.Fatalf("an empty listed half cleared the script dsn: %q", script.Config.Database.DSN)
		}
	})
	t.Run("both halves listed", func(t *testing.T) {
		script := credentialSourceScript(func(cfg *dsl.ScriptConfig) { cfg.Database = dsl.DatabaseConfig{Driver: "postgres", DSN: scriptDSN} })
		override := &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn", "database.dsn_secret"}, Database: &dsl.DatabaseConfig{DSN: "{{secret.A}}", DSNSecret: "B"}}
		if err := applyRuntimeOverrides(script, override); err != nil {
			t.Fatal(err)
		}
		if d := script.Config.Database; d.DSN != "{{secret.A}}" || d.DSNSecret != "{{secret.B}}" {
			t.Fatalf("both listed halves not kept as given: %+v", d)
		}
	})
	t.Run("whole-section v1 row", func(t *testing.T) {
		script := credentialSourceScript(func(cfg *dsl.ScriptConfig) { cfg.Database = dsl.DatabaseConfig{Driver: "postgres", DSN: scriptDSN} })
		override := &RuntimeSettingsOverride{Database: &dsl.DatabaseConfig{Driver: "postgres", DSNSecret: "PROD"}}
		if err := applyRuntimeOverrides(script, override); err != nil {
			t.Fatal(err)
		}
		if d := script.Config.Database; d.DSN != "" || d.DSNSecret != "{{secret.PROD}}" {
			t.Fatalf("v1 whole-section result changed: %+v", d)
		}
	})
}

// A scenario-root layer and a group layer merge so the group's half of a pair
// replaces the root's other half; a group that leaves the pair alone keeps
// the root's.
func TestMergedPartialLayersLetTheGroupsCredentialHalfWin(t *testing.T) {
	root := &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn"}, Database: &dsl.DatabaseConfig{DSN: "{{secret.ROOT_DSN}}"}}
	group := &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn_secret"}, Database: &dsl.DatabaseConfig{DSNSecret: "GROUP_DSN"}}
	merged := mergeRuntimeSettingsPartial(root, group)
	script := credentialSourceScript(func(cfg *dsl.ScriptConfig) {
		cfg.Database = dsl.DatabaseConfig{Driver: "postgres", DSN: "postgres://u:p@script-db/app"}
	})
	if err := applyRuntimeOverrides(script, merged); err != nil {
		t.Fatal(err)
	}
	if d := script.Config.Database; d.DSN != "" || d.DSNSecret != "{{secret.GROUP_DSN}}" {
		t.Fatalf("merged root dsn / group dsn_secret applied as %+v (fields %v)", d, merged.OverrideFields)
	}

	untouched := &RuntimeSettingsOverride{OverrideFields: []string{"database.max_open_conns"}, Database: &dsl.DatabaseConfig{MaxOpenConns: 4}}
	merged = mergeRuntimeSettingsPartial(root, untouched)
	script = credentialSourceScript(func(cfg *dsl.ScriptConfig) {
		cfg.Database = dsl.DatabaseConfig{Driver: "postgres", DSNSecret: "SCRIPT_DSN"}
	})
	if err := applyRuntimeOverrides(script, merged); err != nil {
		t.Fatal(err)
	}
	if d := script.Config.Database; d.DSN != "{{secret.ROOT_DSN}}" || d.DSNSecret != "" || d.MaxOpenConns != 4 {
		t.Fatalf("root dsn lost under a group that leaves the pair alone: %+v", d)
	}
}

// A typed credential replacing the script's secret name no longer makes the
// run require that unused project secret.
func TestTypedCredentialOverrideDropsTheScriptsSecretNameRequirement(t *testing.T) {
	script := &dsl.Script{Name: "d", Version: "1", Protocol: "database",
		Config:  dsl.ScriptConfig{Database: dsl.DatabaseConfig{Driver: "postgres", DSNSecret: "PROD_ORDERS_DSN"}},
		Actions: []dsl.Action{{Name: "ping", Type: "db_query", Target: "SELECT 1"}}}
	override := &RuntimeSettingsOverride{OverrideFields: []string{"database.dsn"}, Database: &dsl.DatabaseConfig{DSN: "postgres://app:" + protocolSecret + "@db.example.test/app"}}
	protected, values, err := protectRuntimeOverrideSecrets("scope", 0, script, override, true)
	if err != nil || len(values) == 0 {
		t.Fatalf("protect: values=%v err=%v", values, err)
	}
	if err := applyRuntimeOverrides(script, protected); err != nil {
		t.Fatal(err)
	}
	names, err := engine.RequiredSecretNames(script)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(names, "PROD_ORDERS_DSN") || len(names) != 1 {
		t.Fatalf("required secrets = %v, want only the sealed override", names)
	}
}
