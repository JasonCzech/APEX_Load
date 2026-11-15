package api

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// runtimeCredentialSourcePairs are the protocol credentials a script can supply
// in two ways: a literal (or {{secret.*}} text) and a project secret name. The
// adapters read one before the other (database, Kafka SASL and Event Hubs take
// the literal first; Kafka OAuth takes the secret name first), so a partial
// override that sets only one half would lose to the other half the layers
// below still hold. A partial layer that sets one half therefore replaces the
// whole credential source: the sibling from below is cleared.
var runtimeCredentialSourcePairs = [][2]string{
	{"database.dsn", "database.dsn_secret"},
	{"kafka.sasl_password", "kafka.sasl_password_secret"},
	{"kafka.oauth.client_secret", "kafka.oauth.client_secret_ref"},
	{"eventhubs.connection_string", "eventhubs.connection_string_secret"},
}

// runtimeCredentialSourceField addresses one half of a credential pair in cfg.
// It returns nil when the half's parent block is absent (no Kafka OAuth).
func runtimeCredentialSourceField(cfg *dsl.ScriptConfig, path string) *string {
	if cfg == nil {
		return nil
	}
	switch path {
	case "database.dsn":
		return &cfg.Database.DSN
	case "database.dsn_secret":
		return &cfg.Database.DSNSecret
	case "kafka.sasl_password":
		return &cfg.Kafka.SASLPassword
	case "kafka.sasl_password_secret":
		return &cfg.Kafka.SASLPasswordSecret
	case "kafka.oauth.client_secret":
		if cfg.Kafka.OAuth == nil {
			return nil
		}
		return &cfg.Kafka.OAuth.ClientSecret
	case "kafka.oauth.client_secret_ref":
		if cfg.Kafka.OAuth == nil {
			return nil
		}
		return &cfg.Kafka.OAuth.ClientSecretRef
	case "eventhubs.connection_string":
		return &cfg.EventHubs.ConnectionString
	case "eventhubs.connection_string_secret":
		return &cfg.EventHubs.ConnectionStringSecret
	}
	return nil
}

// shadowedRuntimeCredentialSources lists the pair halves a partial layer
// replaces: the layer lists the other half with a value and does not list
// this one. A listed empty half copies absence and replaces nothing, and a
// layer listing both halves sets both as given.
func shadowedRuntimeCredentialSources(fields []string, layer *dsl.ScriptConfig) []string {
	var shadowed []string
	for _, pair := range runtimeCredentialSourcePairs {
		for _, orientation := range [][2]string{{pair[0], pair[1]}, {pair[1], pair[0]}} {
			owned, sibling := orientation[0], orientation[1]
			if !overrideFieldsCoverPath(fields, owned) || overrideFieldsCoverPath(fields, sibling) {
				continue
			}
			if value := runtimeCredentialSourceField(layer, owned); value == nil || strings.TrimSpace(*value) == "" {
				continue
			}
			shadowed = append(shadowed, sibling)
		}
	}
	return shadowed
}

// clearShadowedRuntimeCredentialSources clears in dst the pair halves the
// partial layer (fields over layer) replaces.
func clearShadowedRuntimeCredentialSources(dst *dsl.ScriptConfig, fields []string, layer *dsl.ScriptConfig) {
	for _, path := range shadowedRuntimeCredentialSources(fields, layer) {
		if value := runtimeCredentialSourceField(dst, path); value != nil {
			*value = ""
		}
	}
}
