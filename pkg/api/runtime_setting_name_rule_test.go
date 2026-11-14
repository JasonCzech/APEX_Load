package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/scrub"
)

func TestRuntimeSettingNameCarriesCredentialNarrowsBareSessionAndAuth(t *testing.T) {
	for name, want := range map[string]bool{
		"session_id":                       false,
		"session.timeout.ms":               false,
		"Solace_JMS_Authentication_Scheme": false,
		"auth":                             false,
		"token_url":                        false,
		"session_token":                    true,
		"auth_token":                       true,
		"sessionToken":                     true,
		"password":                         true,
		"client_secret":                    true,
	} {
		if got := runtimeSettingNameCarriesCredential(name, sensitiveEnvKey); got != want {
			t.Errorf("property %q: got %v, want %v", name, got, want)
		}
	}
	for name, want := range map[string]bool{
		"x-session-affinity":   false,
		"x-auth-request-email": false,
		"authorization":        true,
		"x-session-id":         true,
		"x-auth-token":         true,
		"x-api-key":            true,
	} {
		if got := runtimeMetadataNameCarriesCredential(name); got != want {
			t.Errorf("metadata %q: got %v, want %v (header rule %v)", name, got, want, scrub.Policy{}.SensitiveHeader(name))
		}
	}
}
