package generatorrpc

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestSecretBundleCarriesBoundValuesButNeverMasksThem(t *testing.T) {
	bundle := map[string]string{"CRM_LOGIN": "pw-secret", "CRM_LOGIN:username": "svc_load"}
	if err := ValidateSecretBundle(bundle); err != nil {
		t.Fatalf("bundle with a bound value key = %v", err)
	}
	for _, bad := range []string{"CRM_LOGIN:", "CRM_LOGIN:user:name", "CRM LOGIN"} {
		if err := ValidateSecretBundle(map[string]string{bad: "v"}); err == nil {
			t.Errorf("bundle key %q accepted", bad)
		}
	}
	values := secretBundleValues(&dsl.Script{Name: "s"}, bundle)
	if len(values) != 1 || values[0] != "pw-secret" {
		t.Fatalf("redaction values = %v; want the secret value only", values)
	}
	resolver := secretBundleResolver(bundle)
	if value, ok := resolver.Resolve("CRM_LOGIN:username"); !ok || value != "svc_load" {
		t.Fatalf("bundle resolver bound value = %q, %t", value, ok)
	}
}
