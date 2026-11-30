package scripts_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// HA-15: the failover harness polled /api/v1/health, a route that does not
// exist, so it always waited its full timeout. Every controller route the
// harness calls must be one the controller serves, as the generated endpoint
// catalog lists them.
func TestHAFailoverHarnessCallsOnlyServedRoutes(t *testing.T) {
	script, err := os.ReadFile("ha-failover-harness.sh")
	if err != nil {
		t.Fatalf("read harness: %v", err)
	}
	catalogBytes, err := os.ReadFile(filepath.Join("..", "docs", "api-endpoint-catalog.json"))
	if err != nil {
		t.Fatalf("read endpoint catalog: %v", err)
	}
	var catalog struct {
		Routes []struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"routes"`
	}
	if err := json.Unmarshal(catalogBytes, &catalog); err != nil {
		t.Fatalf("decode endpoint catalog: %v", err)
	}
	// Catalog paths name their parameters ({id}); the harness substitutes
	// shell variables ($TID). Both collapse to one placeholder segment.
	catalogParam := regexp.MustCompile(`\{[^}/]+\}`)
	served := map[string]bool{}
	for _, route := range catalog.Routes {
		served[catalogParam.ReplaceAllString(route.Path, "{}")] = true
	}

	routeRef := regexp.MustCompile(`/api/v1/[A-Za-z0-9_./${}-]*`)
	shellVar := regexp.MustCompile(`\$\{?[A-Za-z_][A-Za-z0-9_]*\}?`)
	seen := 0
	for _, raw := range routeRef.FindAllString(string(script), -1) {
		path := strings.TrimRight(raw, ".")
		path = shellVar.ReplaceAllString(path, "{}")
		seen++
		if !served[path] {
			t.Errorf("ha-failover-harness.sh calls %s, which the controller does not serve (docs/api-endpoint-catalog.json)", raw)
		}
	}
	if seen == 0 {
		t.Fatal("found no /api/v1 route in the harness; the pattern no longer matches how it builds URLs")
	}
	if !strings.Contains(string(script), "/api/v1/system/health") {
		t.Error("the harness no longer waits on /api/v1/system/health for each controller")
	}
}
