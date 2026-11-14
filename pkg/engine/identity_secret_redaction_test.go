package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

const (
	testOverrideUserName = RuntimeOverrideSecretPrefix + "G1_USERNAME"
	testOverridePassword = RuntimeOverrideSecretPrefix + "G1_PASSWORD"
)

func identityOverrideScript(target string) *dsl.Script {
	return &dsl.Script{
		Name:     "identity",
		Protocol: scopeHTTPProtocol,
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{Auth: dsl.AuthConfig{
				Type:     "basic",
				Username: "{{secret." + testOverrideUserName + "}}",
				Password: "{{secret." + testOverridePassword + "}}",
			}},
			ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: dsl.ContinueOnErrorValue(true)},
		},
		Actions: []dsl.Action{{Name: "Get", Type: "GET", Target: target}},
	}
}

func TestShortTypedOverrideUserNameIsNotRedactedAsBareSubstring(t *testing.T) {
	registerScriptRequestScope()
	server := secretWireSpellingServer()
	defer server.Close()
	const password = "override-pw-7731"
	for _, mode := range secretWireSpellingModes {
		t.Run(mode.name, func(t *testing.T) {
			script := setRunEvidenceRedaction(identityOverrideScript(server.URL+"/admin/items"), mode.redact)
			report, err := ReplayScript(context.Background(), script, platformDerivedReplayOptions("identity-"+strings.ReplaceAll(mode.name, " ", "-"), mode.unredacted, map[string]string{
				testOverrideUserName: "admin",
				testOverridePassword: password,
			}))
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(report)
			if !strings.Contains(string(encoded), "/admin/items") {
				t.Fatalf("the short override user name rewrote the URL: %s", encoded)
			}
			if strings.Contains(string(encoded), password) {
				t.Fatal("the override password is visible")
			}
		})
	}
}

func TestOverrideUserNameExemptionKeepsSecretsAndLongNames(t *testing.T) {
	script := identityOverrideScript("https://example.test/")
	resolve := func(values map[string]string) SecretResolver {
		return SecretResolverFunc(func(name string) (string, bool) {
			value, ok := values[name]
			return value, ok
		})
	}
	cases := []struct {
		name   string
		script *dsl.Script
		values map[string]string
		want   []string
	}{
		{"short user name is exempt", script, map[string]string{testOverrideUserName: "app", testOverridePassword: "pw-1234"}, []string{"pw-1234"}},
		{"user name at the floor is kept", script, map[string]string{testOverrideUserName: "svc-user", testOverridePassword: "pw-1234"}, []string{"svc-user", "pw-1234"}},
		{"user name equal to the password is kept", script, map[string]string{testOverrideUserName: "same1", testOverridePassword: "same1"}, []string{"same1", "same1"}},
	}
	projectSecret := identityOverrideScript("https://example.test/")
	projectSecret.Config.HTTP.Auth.Username = "{{secret.API_USER}}"
	cases = append(cases, struct {
		name   string
		script *dsl.Script
		values map[string]string
		want   []string
	}{"project secret user name is kept", projectSecret, map[string]string{"API_USER": "app", testOverridePassword: "pw-1234"}, []string{"app", "pw-1234"}})
	elsewhere := identityOverrideScript("https://example.test/{{secret." + testOverrideUserName + "}}")
	cases = append(cases, struct {
		name   string
		script *dsl.Script
		values map[string]string
		want   []string
	}{"user name referenced outside a user-name field is kept", elsewhere, map[string]string{testOverrideUserName: "app", testOverridePassword: "pw-1234"}, []string{"app", "pw-1234"}})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := make([]string, 0, len(tc.values))
			for _, value := range tc.values {
				values = append(values, value)
			}
			got := dropShortIdentityOverrideSecretValues(tc.script, resolve(tc.values), values)
			slices.Sort(got)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("kept %q, want %q", got, want)
			}
		})
	}
}
