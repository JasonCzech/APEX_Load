package engine

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Until runs can read bound values, a script that references one must be
// refused, not run with the reference unresolved.
func TestBoundValueReferencesAreNotYetExecutable(t *testing.T) {
	script := &dsl.Script{Name: "bound", Protocol: "http",
		Actions: []dsl.Action{{Name: "Call", Type: "request", Target: "https://example.test/?user={{secret.CRM_LOGIN:username}}"}}}
	if _, err := ReferencedSecretNames(script); err == nil {
		t.Fatal("a {{secret.NAME:field}} reference was accepted before runs can resolve bound values")
	}
}
