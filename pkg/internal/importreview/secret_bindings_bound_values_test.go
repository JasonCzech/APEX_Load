package importreview

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A secret the script reads only through a bound value still exists: an
// import never suggests its name for a new credential.
func TestReserveExistingSecretNamesIncludesBoundValueSecrets(t *testing.T) {
	script := &dsl.Script{Name: "s", Protocol: "http", Actions: []dsl.Action{{Name: "Call", Type: "request", Target: "/",
		Headers: map[string]string{"X-User": "{{secret.crm_login:username}}"}}}}
	registry := NewSecretSuggestionRegistry()
	ReserveExistingSecretNames(script, registry)
	if got := registry.Allocate("CRM_LOGIN"); got != "CRM_LOGIN_2" {
		t.Fatalf("suggested name = %q; want the bound-only secret's name reserved", got)
	}
}
