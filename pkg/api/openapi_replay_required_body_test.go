package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The draft replay, debug and browser replay starts refuse an empty body
// (requireNonEmptyReplayBody) before their tolerant decoder runs, so the
// contract marks their body required; the stored-script starts accept an
// empty body (the stored script is the input), so theirs stays optional.
func TestReplayStartContractsMarkABodyRequiredOnlyWhereTheHandlerRefusesAnEmptyOne(t *testing.T) {
	data, err := GenerateOpenAPIYAML("server.go")
	if err != nil {
		t.Fatal(err)
	}
	var doc oasDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	required := []string{
		"/api/v1/scripts/replay",
		"/api/v1/scripts/replay/sessions",
		"/api/v1/scripts/debug/sessions",
		"/api/v1/scripts/browser-replay/sessions",
	}
	optional := []string{
		"/api/v1/scripts/{id}/replay",
		"/api/v1/scripts/{id}/replay/sessions",
		"/api/v1/scripts/{id}/debug/sessions",
		"/api/v1/scripts/{id}/browser-replay/sessions",
	}
	for _, path := range required {
		operation, ok := doc.Paths[path]["post"]
		if !ok || operation.RequestBody == nil || !operation.RequestBody.Required {
			t.Errorf("POST %s request body is not required in the contract: %#v", path, operation.RequestBody)
		}
	}
	for _, path := range optional {
		operation, ok := doc.Paths[path]["post"]
		if !ok || operation.RequestBody == nil || operation.RequestBody.Required {
			t.Errorf("POST %s request body should be documented and optional: %#v", path, operation.RequestBody)
		}
	}

	server := NewServer(ServerConfig{})
	for _, path := range required {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(""))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "request body is required") {
			t.Errorf("POST %s with an empty body = %d %q, want 400 request body is required", path, resp.Code, resp.Body.String())
		}
	}
}
