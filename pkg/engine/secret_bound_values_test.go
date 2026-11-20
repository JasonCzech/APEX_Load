package engine

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func boundValuesTestResolver() SecretResolver {
	values := map[string]string{
		"CRM_LOGIN":          "pw-secret-1",
		"CRM_LOGIN:username": "svc_load",
		"db.login:UserName":  "db_user",
	}
	return SecretResolverFunc(func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})
}

func boundValuesTestScript() *dsl.Script {
	return &dsl.Script{
		Name: "bound", Protocol: "http",
		Config: dsl.ScriptConfig{BaseURL: "https://example.test", HTTP: dsl.HTTPConfig{
			Auth:  dsl.AuthConfig{Type: "basic", Username: "{{secret.CRM_LOGIN:username}}", Password: "{{secret.CRM_LOGIN}}"},
			Proxy: dsl.ProxyConfig{Username: "{{secret.PROXY:username}}"},
		}},
		Actions: []dsl.Action{{Name: "Call", Type: "request", Target: "/", Headers: map[string]string{"X-DB": "{{secret.db.login:UserName}}"}}},
	}
}

func TestSecretResolutionKeyCollectors(t *testing.T) {
	script := boundValuesTestScript()
	check := func(name string, collect func(*dsl.Script) ([]string, error), want []string) {
		t.Helper()
		got, err := collect(script)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %v, %v; want %v", name, got, err, want)
		}
	}
	check("ReferencedSecretNames", ReferencedSecretNames, []string{"CRM_LOGIN"})
	check("RequiredSecretNames", RequiredSecretNames, []string{"CRM_LOGIN"})
	check("ReferencedSecretBoundValues", ReferencedSecretBoundValues, []string{"CRM_LOGIN:username", "PROXY:username", "db.login:UserName"})
	// The HTTP proxy is not in Custom mode, so its user name is not required.
	check("RequiredSecretBoundValues", RequiredSecretBoundValues, []string{"CRM_LOGIN:username", "db.login:UserName"})
	check("RequiredSecretResolutionKeys", RequiredSecretResolutionKeys, []string{"CRM_LOGIN", "CRM_LOGIN:username", "db.login:UserName"})

	for _, invalid := range []string{"{{secret.CRM_LOGIN:}}", "{{secret.CRM_LOGIN:user:name}}", "{{secret.CRM_LOGIN :username}}"} {
		bad := &dsl.Script{Name: "bad", Protocol: "http", Actions: []dsl.Action{{Name: "Call", Type: "request", Target: "/?u=" + invalid}}}
		if _, err := ReferencedSecretResolutionKeys(bad); err == nil {
			t.Errorf("%s was accepted", invalid)
		}
	}
	seen := map[string]struct{}{}
	if err := collectExecutableSecretNames(map[string]any{"dsn_secret": "{{secret.DB:username}}"}, "", false, false, seen, nil); err == nil {
		t.Fatal("a bound value in a secret-name field was accepted")
	}
}

func TestSnapshotExcludesBoundValuesFromMask(t *testing.T) {
	script := boundValuesTestScript()
	snapshot, maskValues, err := snapshotReferencedSecretsContext(context.Background(), script, boundValuesTestResolver())
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(maskValues, "pw-secret-1") || containsString(maskValues, "svc_load") || containsString(maskValues, "db_user") {
		t.Fatalf("mask values = %v; want the secret value only", maskValues)
	}
	if value, ok := snapshot.Resolve("CRM_LOGIN:username"); !ok || value != "svc_load" {
		t.Fatalf("snapshot bound value = %q, %t", value, ok)
	}
}

func TestBoundValueCompositeOrigin(t *testing.T) {
	script := boundValuesTestScript()
	values := runtimeProtocolAuthCompositeValues(script, boundValuesTestResolver())
	if !containsString(values, "svc_load:pw-secret-1") || !containsString(values, base64.StdEncoding.EncodeToString([]byte("svc_load:pw-secret-1"))) {
		t.Fatalf("composites = %v; a bound user name with a stored password must still register the pair", values)
	}
	if containsString(values, "svc_load") {
		t.Fatalf("composites = %v; the bare bound user name must never be registered", values)
	}
	script.Config.HTTP.Auth.Password = "literal-pw"
	for _, value := range runtimeProtocolAuthCompositeValues(script, boundValuesTestResolver()) {
		if strings.Contains(value, "svc_load") || strings.Contains(value, base64.StdEncoding.EncodeToString([]byte("svc_load:literal-pw"))) {
			t.Fatalf("a bound user name with a script literal registered platform material: %q", value)
		}
	}
}

func TestBoundReferenceRedactedTwinIsClear(t *testing.T) {
	vu := &VUser{Variables: map[string]string{}, SecretResolver: boundValuesTestResolver()}
	actual, redacted := vu.interpolateWithSecrets("u={{secret.CRM_LOGIN:username}} p={{secret.CRM_LOGIN}}")
	if actual != "u=svc_load p=pw-secret-1" {
		t.Fatalf("actual = %q", actual)
	}
	if redacted != "u=svc_load p=[REDACTED]" {
		t.Fatalf("redacted = %q; want the bound value in clear and the secret hidden", redacted)
	}
}

func TestMissingBoundValuesWording(t *testing.T) {
	script := &dsl.Script{Name: "s", Protocol: "http"}
	err := MissingSecretsError(script, "configure: ", []string{"CRM_LOGIN:username"})
	if err == nil || !strings.Contains(err.Error(), "bound value(s) not set: CRM_LOGIN:username") || strings.Contains(err.Error(), "configure: ") {
		t.Fatalf("bound-only error = %v", err)
	}
	err = MissingSecretsError(script, "configure: ", []string{"CRM_LOGIN", "CRM_LOGIN:username"})
	if err == nil || err.Error() != "configure: CRM_LOGIN" {
		t.Fatalf("a bound value of a missing secret must fold into it: %v", err)
	}
}

func TestDefaultResolverRefusesBoundValueKeys(t *testing.T) {
	delegate := SecretResolverFunc(func(string) (string, bool) { return "env-value", true })
	guarded := withoutBoundValueKeys(delegate)
	if _, ok := guarded.Resolve("CRM_LOGIN:username"); ok {
		t.Fatal("a bound value key reached the environment namespace")
	}
	if value, ok := guarded.Resolve("CRM_LOGIN"); !ok || value != "env-value" {
		t.Fatalf("value key = %q, %t", value, ok)
	}
}

func TestSplitURLUserinfoKeepsTemplatesWhole(t *testing.T) {
	user, password, ok := splitURLUserinfo("https://{{secret.X:username}}:{{secret.X}}@host.example/path")
	if !ok || user != "{{secret.X:username}}" || password != "{{secret.X}}" {
		t.Fatalf("split = %q, %q, %t", user, password, ok)
	}
	user, password, ok = splitURLUserinfo("https://alice:pw@host.example/")
	if !ok || user != "alice" || password != "pw" {
		t.Fatalf("plain split = %q, %q, %t", user, password, ok)
	}
}

// Every place the engine tells a secret reference apart must decide whether
// it is the secret's value or one of its plain bound values. A new raw
// "secret." prefix check silently treats {{secret.NAME:field}} as a secret;
// use isSecretValueExpression or ParseSecretReferenceKey instead, or add the
// site here when it really is namespace-only (it passes the key through to a
// resolver unchanged).
var rawSecretPrefixCheck = regexp.MustCompile(`HasPrefix\([^()]*(?:\([^()]*\))?[^()]*, "secret\."\)`)

func TestRawSecretPrefixChecksAreAccountedFor(t *testing.T) {
	allowed := map[string]int{
		"runtime_preflight.go": 1, // passes the key to the resolver
		"secrets.go":           1, // interpolateSecretReferences passes the key through
		"secret_references.go": 2, // isSecretValueExpression and the reference collector
		"vuser_resolve.go":     3, // unresolved-reference note, bound twin branch, resolveTemplateValue
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		count := len(rawSecretPrefixCheck.FindAllIndex(source, -1))
		if count != allowed[file] {
			t.Errorf("%s has %d raw \"secret.\" prefix checks, want %d; see this test's comment", file, count, allowed[file])
		}
	}
}

func TestStoreSourcedConnectionStringDoesNotMaskItsBoundUserName(t *testing.T) {
	script := &dsl.Script{Name: "db", Protocol: "database", Config: dsl.ScriptConfig{Database: dsl.DatabaseConfig{
		Driver: "postgres", DSN: "postgres://db.example/app?user={{secret.DB:username}}&password={{secret.DB}}",
	}}}
	resolver := SecretResolverFunc(func(name string) (string, bool) {
		switch name {
		case "DB":
			return "db-secret-pw", true
		case "DB:username":
			return "svc_app", true
		}
		return "", false
	})
	values := runtimeProtocolAuthCompositeValues(script, resolver)
	if containsString(values, "svc_app") {
		t.Fatalf("composites = %v; a bound user name must not become a bare mask", values)
	}
	if !containsString(values, "db-secret-pw") {
		t.Fatalf("composites = %v; the stored password must still be registered", values)
	}
}

func TestConditionEvidenceShowsBoundValueOperands(t *testing.T) {
	if conditionOperandContainsSensitiveReference("{{secret.CRM_LOGIN:region}}") {
		t.Fatal("a bound value operand was treated as a secret; its evaluated value is plain")
	}
	if !conditionOperandContainsSensitiveReference("{{secret.CRM_LOGIN}}") {
		t.Fatal("a secret value operand must keep its template text")
	}
}
