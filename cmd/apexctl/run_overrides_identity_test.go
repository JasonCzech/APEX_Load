package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

func TestShortOverrideUserNameDoesNotGarbleCLIOutput(t *testing.T) {
	for _, username := range []string{"u", "api"} {
		values, err := runtimeOverrideCredentials(&cliRuntimeSettingsOverride{
			HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: username, Password: "p-77"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		matcher, err := engine.WithSecretValueRedactionChecked(nil, values)
		if err != nil {
			t.Fatal(err)
		}
		got := matcher.ScrubText("api user refused: status 403, password p-77")
		if !strings.Contains(got, "api user refused") || !strings.Contains(got, "status") {
			t.Errorf("user name %q garbled the message: %q", username, got)
		}
		if strings.Contains(got, "p-77") {
			t.Errorf("password survived: %q", got)
		}
	}
}

func TestLongOverrideUserNameIsStillScrubbedByCLI(t *testing.T) {
	values, err := runtimeOverrideCredentials(&cliRuntimeSettingsOverride{
		HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "svc-orders-writer", Password: "p-77"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(values, "svc-orders-writer") {
		t.Fatalf("a user name at the floor is no longer scrubbed: %q", values)
	}
}

func TestCLISessionAndAuthNamedSettingsAreNotScrubbed(t *testing.T) {
	values, err := runtimeOverrideCredentials(&cliRuntimeSettingsOverride{
		JMS:  &dsl.JMSConfig{Properties: map[string]string{"session_id": "orders-7", "session_token": "jms-session-tok-1"}},
		GRPC: &dsl.GRPCConfig{Metadata: map[string]string{"x-session-affinity": "node-3", "authorization": "Bearer grpc-token-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"orders-7", "node-3"} {
		if slices.Contains(values, value) {
			t.Errorf("setting value %q is scrubbed as a credential", value)
		}
	}
	for _, value := range []string{"jms-session-tok-1", "Bearer grpc-token-1"} {
		if !slices.Contains(values, value) {
			t.Errorf("credential %q is not scrubbed", value)
		}
	}
}
