package dsl

import "testing"

func TestIsHTTPFamilyProtocolAcceptsVersionedAliasesSOAPAndJavaHTTP(t *testing.T) {
	for _, protocol := range []string{"http", "HTTP", " http/1.1 ", "http/2", "HTTP/3", "soap", "java_http"} {
		if !IsHTTPFamilyProtocol(protocol) {
			t.Errorf("IsHTTPFamilyProtocol(%q) = false, want true", protocol)
		}
	}
	for _, protocol := range []string{"", "browser", "websocket", "grpc", "java_vuser", "jms-solace", "http/4"} {
		if IsHTTPFamilyProtocol(protocol) {
			t.Errorf("IsHTTPFamilyProtocol(%q) = true, want false", protocol)
		}
	}
}

// Every protocol the catalog lists for the clear-cookies row is one the
// engine's iteration reset honors, so the setting is never offered and then
// silently ignored.
func TestClearCookiesPerIterationCatalogProtocolsAreHTTPFamily(t *testing.T) {
	meta, ok := ConfigFieldForPath("config.http.clear_cookies_per_iteration")
	if !ok {
		t.Fatal("catalog has no http.clear_cookies_per_iteration row")
	}
	if len(meta.Protocols) == 0 {
		t.Fatal("http.clear_cookies_per_iteration lists no protocols")
	}
	for _, protocol := range meta.Protocols {
		if !IsHTTPFamilyProtocol(protocol) {
			t.Errorf("catalog offers clear_cookies_per_iteration for %q, which is not HTTP family", protocol)
		}
	}
	for _, alias := range []string{"http/1.1", "http/2", "http/3"} {
		found := false
		for _, entry := range ConfigCatalogForFilter(alias, "") {
			if entry.Path == "config.http.clear_cookies_per_iteration" {
				found = true
			}
		}
		if !found {
			t.Errorf("catalog filter for %q omits http.clear_cookies_per_iteration", alias)
		}
	}
}
