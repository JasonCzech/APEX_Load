package dsl

import (
	"strings"
	"testing"
)

// A run seals a PAC URL that carries a query credential as one whole
// {{secret.NAME}} reference; validation leaves it to the PAC fetch, which
// checks the resolved URL, while a literal PAC URL is still checked here.
func TestValidatePACURLAcceptsWholeSecretReference(t *testing.T) {
	for _, tc := range []struct {
		pacURL string
		valid  bool
	}{
		{"{{secret.APEX_RUNTIME_OVERRIDE_G1_ABCDEF}}", true},
		{" {{secret.PAC_URL}} ", true},
		{"https://pac.example.test/p.pac", true},
		{"https://user:pass@pac.example.test/p.pac", false},
		{"ftp://pac.example.test/p.pac", false},
		{"{{secret.PAC_URL}}/p.pac", false},
	} {
		script := &Script{Protocol: "http"}
		script.Config.HTTP.ProxyMode = "pac"
		script.Config.HTTP.Proxy.PACURL = tc.pacURL
		found := false
		for _, issue := range validateWebRuntimeIssues(script) {
			if strings.Contains(issue, "pac_url") {
				found = true
			}
		}
		if found == tc.valid {
			t.Errorf("pac_url %q: pac_url issue reported = %v, want %v", tc.pacURL, found, !tc.valid)
		}
	}
}
