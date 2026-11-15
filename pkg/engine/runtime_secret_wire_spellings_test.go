package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

type secretWireSpellingMode struct {
	name       string
	redact     bool
	unredacted bool
}

var secretWireSpellingModes = []secretWireSpellingMode{
	{"setting off", false, false},
	{"setting on", true, false},
	{"unredacted debugger", false, true},
}

func secretWireSpellingServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte("ok"))
	}))
}

func replaySecretWireSpellingScript(
	t *testing.T,
	name string,
	mode secretWireSpellingMode,
	target string,
	secrets map[string]string,
) string {
	t.Helper()
	script := setRunEvidenceRedaction(&dsl.Script{
		Name:     name,
		Protocol: scopeHTTPProtocol,
		Config: dsl.ScriptConfig{ErrorHandling: dsl.ErrorHandlingConfig{
			ContinueOnError: dsl.ContinueOnErrorValue(true),
		}},
		Actions: []dsl.Action{{Name: "Get", Type: "GET", Target: target}},
	}, mode.redact)
	report, err := ReplayScript(context.Background(), script, platformDerivedReplayOptions(name+"-"+strings.ReplaceAll(mode.name, " ", "-"), mode.unredacted, secrets))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestSecretStorePasswordInURLUserinfoIsHiddenInNetURLSpelling(t *testing.T) {
	registerScriptRequestScope()
	const password = "P@ssw0rd$4471"
	server := secretWireSpellingServer()
	defer server.Close()
	target := strings.Replace(server.URL, "http://", "http://alice1:{{secret.pw}}@", 1) + "/path"
	for _, mode := range secretWireSpellingModes {
		t.Run(mode.name, func(t *testing.T) {
			encoded := replaySecretWireSpellingScript(t, "userinfo", mode, target, map[string]string{"pw": password})
			for _, spelling := range []string{password, "P%40ssw0rd$4471", "P%40ssw0rd%244471"} {
				if strings.Contains(encoded, spelling) {
					t.Fatalf("report carries the secret as %q", spelling)
				}
			}
		})
	}
}

func TestSecretStoreURLUserNameWithoutPasswordHidesBasicHeader(t *testing.T) {
	registerScriptRequestScope()
	server := secretWireSpellingServer()
	defer server.Close()
	target := strings.Replace(server.URL, "http://", "http://{{secret.key}}@", 1) + "/path"
	// The three lengths cover every alignment of base64(key+":") against
	// base64(key); only len%3 == 1 failed to contain the raw encoding.
	for _, key := range []string{"sk_live_ABCDEF1", "sk_live_ABCDEFG1", "sk_live_ABCDEFGH1"} {
		basic := base64.StdEncoding.EncodeToString([]byte(key + ":"))
		for _, mode := range secretWireSpellingModes {
			t.Run(mode.name+" "+key, func(t *testing.T) {
				encoded := replaySecretWireSpellingScript(t, "username-only", mode, target, map[string]string{"key": key})
				for _, spelling := range []string{key, basic} {
					if strings.Contains(encoded, spelling) {
						t.Fatalf("report carries the secret as %q", spelling)
					}
				}
			})
		}
	}
}

func TestScriptLiteralURLUserNameStaysVisibleWithSettingOff(t *testing.T) {
	registerScriptRequestScope()
	server := secretWireSpellingServer()
	defer server.Close()
	target := strings.Replace(server.URL, "http://", "http://literal-user-71@", 1) + "/path"
	encoded := replaySecretWireSpellingScript(t, "literal-username", secretWireSpellingModes[0], target, map[string]string{"other": "unused-platform-7793"})
	if !strings.Contains(encoded, "literal-user-71@") {
		t.Fatalf("script-literal user name was hidden with the setting off: %s", encoded)
	}
}

func TestSecretStoreValueInURLPathIsHiddenInNetURLSpelling(t *testing.T) {
	registerScriptRequestScope()
	const token = "ab;cd ef9917"
	server := secretWireSpellingServer()
	defer server.Close()
	for _, mode := range secretWireSpellingModes {
		t.Run(mode.name, func(t *testing.T) {
			encoded := replaySecretWireSpellingScript(t, "path", mode, server.URL+"/v1/{{secret.tok}}/x", map[string]string{"tok": token})
			for _, spelling := range []string{token, "ab;cd%20ef9917"} {
				if strings.Contains(encoded, spelling) {
					t.Fatalf("report carries the secret as %q", spelling)
				}
			}
		})
	}
}

func TestSecretStoreValueWithTrailingNewlineIsHiddenWhenTrimmedFromURL(t *testing.T) {
	registerScriptRequestScope()
	const trimmed = "TrailTok-8812"
	server := secretWireSpellingServer()
	defer server.Close()
	for _, mode := range secretWireSpellingModes {
		t.Run(mode.name, func(t *testing.T) {
			encoded := replaySecretWireSpellingScript(t, "trailing", mode, server.URL+"/p?k={{secret.t}}", map[string]string{"t": trimmed + "\n"})
			if strings.Contains(encoded, trimmed) {
				t.Fatalf("report carries the trimmed secret")
			}
		})
	}
}

func TestRuntimeSecretVariantsIncludeNetURLAndBasicSpellings(t *testing.T) {
	cases := map[string][]string{
		"P@ssw0rd$4471":   {"P%40ssw0rd$4471"},
		"ab;cd ef9917":    {"ab;cd%20ef9917"},
		"sk_live_ABCDEF1": {base64.StdEncoding.EncodeToString([]byte("sk_live_ABCDEF1:"))},
		"TrailTok-8812\n": {"TrailTok-8812"},
	}
	for value, want := range cases {
		variants := runtimeSecretRedactionVariants(value)
		for _, spelling := range want {
			if !slices.Contains(variants, spelling) {
				t.Errorf("variants of %q lack %q", value, spelling)
			}
		}
	}
}

func TestRuntimeSecretMatcherMasksCredentialPartsOfCompositeValues(t *testing.T) {
	config, err := WithSecretValueRedactionChecked(nil, []string{
		"Bearer Tok9xAbCdEfGh",
		"amqps://u:JmsPw9xAbCd@h",
		"Endpoint=sb://x/;SharedAccessKeyName=n;SharedAccessKey=EhKey9xAbCdEfGh==",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Tok9xAbCdEfGh", "JmsPw9xAbCd", "EhKey9xAbCdEfGh=="} {
		if got := config.ScrubText("echo " + part + " end"); strings.Contains(got, part) {
			t.Errorf("credential part %q survived: %q", part, got)
		}
	}
	// The policy name, the scheme word and short fragments are not credentials.
	for _, text := range []string{"Bearer scheme", "SharedAccessKeyName=n", "Endpoint=sb://x/"} {
		if got := config.ScrubText(text); got != text {
			t.Errorf("ordinary text %q was changed to %q", text, got)
		}
	}
}

func TestRuntimeSecretCredentialComponentsSkipShortParts(t *testing.T) {
	if got := runtimeSecretCredentialComponents("Bearer abc"); len(got) != 0 {
		t.Fatalf("short bearer credential registered as a part: %q", got)
	}
	if got := runtimeSecretCredentialComponents("amqps://u:pw@h"); len(got) != 0 {
		t.Fatalf("short URL password registered as a part: %q", got)
	}
}
