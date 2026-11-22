package engine

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestScriptRedactsRunEvidenceDefaultsOff(t *testing.T) {
	on, off := true, false
	tests := []struct {
		name   string
		script *dsl.Script
		want   bool
	}{
		{name: "nil script", script: nil, want: false},
		{name: "unset", script: &dsl.Script{}, want: false},
		{name: "explicit off", script: &dsl.Script{Config: dsl.ScriptConfig{Log: dsl.LogConfig{RedactRunEvidence: &off}}}, want: false},
		{name: "explicit on", script: &dsl.Script{Config: dsl.ScriptConfig{Log: dsl.LogConfig{RedactRunEvidence: &on}}}, want: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ScriptRedactsRunEvidence(test.script); got != test.want {
				t.Fatalf("ScriptRedactsRunEvidence() = %t, want %t", got, test.want)
			}
			// The engine gate every script-sourced producer consults must agree
			// with the exported setting exactly.
			if got := scriptRedactsRunEvidence(test.script); got != test.want {
				t.Fatalf("scriptRedactsRunEvidence() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestBuildForcedSupportBundleRedactionMasksAllCredentialsWhenFlagOff(t *testing.T) {
	off := false
	platformSecret := "plat-secret-token-998877"
	basicPassword := "svc-basic-secret-443322"
	literalHeaderSecret := "Bearer literal-script-jwt-abc123xyz"
	literalRawToken := "literal-script-jwt-abc123xyz"
	proxySecret := "proxy-secret-val-776655"

	scriptA := &dsl.Script{
		Config: dsl.ScriptConfig{
			BaseURL: "https://svc-user:inline-url-pw-5544@api.internal.example",
			Log:     dsl.LogConfig{RedactRunEvidence: &off},
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc-account",
					Password: "{{secret.SVC_PASSWORD}}",
				},
			},
		},
		Actions: []dsl.Action{
			{
				Type:   "GET",
				Target: "https://api.internal.example/orders",
				Headers: map[string]string{
					"Authorization": literalHeaderSecret,
					"Cookie":        "SESSIONID=recorded-cookie-991122",
				},
			},
		},
	}

	scriptB := &dsl.Script{
		Metadata: &dsl.ScriptMetadata{
			Import: &dsl.ImportMetadata{
				Preserved: map[string]any{
					dsl.ImportPreservedIgnoredProxyCredentialsKey: map[string]any{
						"version":       1,
						"values_base64": []string{base64.StdEncoding.EncodeToString([]byte(proxySecret))},
					},
				},
			},
		},
	}

	baseCfg, err := NewRedactionConfig([]RedactionRule{
		{Name: "order-id", Pattern: `ORD-\d{6}`, Replacement: "[ORDER]"},
	})
	if err != nil {
		t.Fatalf("NewRedactionConfig: %v", err)
	}
	baseCfg.authoredEvidenceVisible = true
	baseCfg.consoleShapesVisible = true

	resolver := SecretResolverFunc(func(name string) (string, bool) {
		switch name {
		case "SVC_PASSWORD":
			return basicPassword, true
		default:
			return "", false
		}
	})

	forced, err := BuildForcedSupportBundleRedaction(
		baseCfg,
		[]*dsl.Script{scriptA, scriptB},
		resolver,
		[]string{platformSecret, basicPassword},
	)
	if err != nil {
		t.Fatalf("BuildForcedSupportBundleRedaction: %v", err)
	}
	if forced.authoredEvidenceVisible || forced.consoleShapesVisible {
		t.Fatalf("expected authored/console visibility flags cleared, got authored=%t console=%t",
			forced.authoredEvidenceVisible, forced.consoleShapesVisible)
	}

	basicComposite := base64.StdEncoding.EncodeToString([]byte("svc-account:" + basicPassword))
	rawEvidence := strings.Join([]string{
		"order=ORD-123456",
		"platform=" + platformSecret,
		"basicComposite=" + basicComposite,
		"inlineURLPw=inline-url-pw-5544",
		"literalToken=" + literalRawToken,
		"cookie=recorded-cookie-991122",
		"proxy=" + proxySecret,
	}, " | ")

	scrubbed := forced.ScrubText(rawEvidence)
	for _, secret := range []string{
		"ORD-123456",
		platformSecret,
		basicPassword,
		basicComposite,
		"inline-url-pw-5544",
		literalRawToken,
		"recorded-cookie-991122",
		proxySecret,
	} {
		if strings.Contains(scrubbed, secret) {
			t.Fatalf("scrubbed output still leaked %q: %s", secret, scrubbed)
		}
	}
	if !strings.Contains(scrubbed, "[ORDER]") {
		t.Fatalf("expected custom rule replacement [ORDER] in %s", scrubbed)
	}
}

func TestBuildForcedSupportBundleRedactionFailsClosed(t *testing.T) {
	t.Run("nil script element", func(t *testing.T) {
		if _, err := BuildForcedSupportBundleRedaction(nil, []*dsl.Script{nil}, nil, nil); err == nil {
			t.Fatal("expected error for nil script element")
		}
	})

	t.Run("unavailable base config", func(t *testing.T) {
		if _, err := BuildForcedSupportBundleRedaction(unavailableRuntimePublicationConfig, nil, nil, nil); err == nil {
			t.Fatal("expected error for unavailable base config")
		}
	})

	t.Run("corrupted preserved credential locator", func(t *testing.T) {
		script := &dsl.Script{
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Preserved: map[string]any{
						dsl.ImportPreservedCredentialPolicyKey:          dsl.ImportPreservedCredentialPolicyPreserve,
						dsl.ImportPreservedCredentialTargetsMetadataKey: "not-an-array",
					},
				},
			},
		}
		if _, err := BuildForcedSupportBundleRedaction(nil, []*dsl.Script{script}, nil, nil); err == nil {
			t.Fatal("expected error for corrupted preserved credential locator")
		}
	})

	t.Run("malformed protected proxy envelope", func(t *testing.T) {
		script := &dsl.Script{
			Metadata: &dsl.ScriptMetadata{
				Import: &dsl.ImportMetadata{
					Preserved: map[string]any{
						dsl.ImportPreservedIgnoredProxyCredentialsKey: map[string]any{
							"version":       99,
							"values_base64": []string{"%%%"},
						},
					},
				},
			},
		}
		if _, err := BuildForcedSupportBundleRedaction(nil, []*dsl.Script{script}, nil, nil); err == nil {
			t.Fatal("expected error for malformed protected proxy envelope")
		}
	})

	t.Run("script-sourced matcher overflow fails closed instead of dropping", func(t *testing.T) {
		oversizedSecret := "Bearer " + strings.Repeat("s", maxRuntimeSecretRedactionRawBytes+64)
		script := &dsl.Script{
			Actions: []dsl.Action{
				{
					Type:   "GET",
					Target: "https://api.internal.example/ping",
					Headers: map[string]string{
						"Authorization": oversizedSecret,
					},
				},
			},
		}
		if _, err := BuildForcedSupportBundleRedaction(nil, []*dsl.Script{script}, nil, nil); err == nil {
			t.Fatal("expected fail-closed error when script-sourced credentials exceed matcher bound")
		}
	})

	t.Run("detaches ancestor visibility flags across runtimeParent chain", func(t *testing.T) {
		parent, err := WithSecretValueRedactionChecked(&RedactionConfig{
			authoredEvidenceVisible: true,
			consoleShapesVisible:    true,
		}, []string{"parent-secret-token-123"})
		if err != nil {
			t.Fatalf("WithSecretValueRedactionChecked: %v", err)
		}
		child := &RedactionConfig{runtimeParent: parent}
		forced, err := BuildForcedSupportBundleRedaction(child, nil, nil, nil)
		if err != nil {
			t.Fatalf("BuildForcedSupportBundleRedaction: %v", err)
		}
		if !forced.scrubsAuthoredEvidence() {
			t.Fatal("expected scrubsAuthoredEvidence() == true even when runtimeParent had authoredEvidenceVisible=true")
		}
		if !forced.ConsoleTextShapeScrubbing() {
			t.Fatal("expected ConsoleTextShapeScrubbing() == true even when runtimeParent had consoleShapesVisible=true")
		}
		if out := forced.ScrubText("header parent-secret-token-123"); strings.Contains(out, "parent-secret-token-123") {
			t.Fatalf("expected parent runtime secret to remain redacted after flattening, got %q", out)
		}
	})
}
