package generatorrpc

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Every generator that can shape both directions and resolve the new presets
// says so; the requirement is process-level, so staging does not look for it
// among a protocol instance's runtime capabilities.
func TestNetworkLinksFeatureAdvertisedAndProcessLevel(t *testing.T) {
	_, features := runtimeAdvertisement(context.Background(), false)
	if !slices.Contains(features, dsl.FeatureNetworkLinksV1) {
		t.Fatalf("generator capabilities missing %s: %v", dsl.FeatureNetworkLinksV1, features)
	}
	script := &dsl.Script{Name: "lte", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://app.example.test"},
		Actions: []dsl.Action{{Name: "home", Type: "GET", Target: "/"}}}
	script.Config.WebRuntime.NetworkProfiles = []dsl.NetworkProfileWeight{{Name: "mobile", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Preset: "lte"}}}
	if got := requiredRuntimeFeature(script); !strings.Contains(got, dsl.FeatureNetworkLinksV1) {
		t.Fatalf("requiredRuntimeFeature = %q, want %s", got, dsl.FeatureNetworkLinksV1)
	}
	if got := requiredProtocolRuntimeFeature(script); got != "" {
		t.Fatalf("requiredProtocolRuntimeFeature = %q, want empty", got)
	}
	script.Config.WebRuntime.NetworkProfiles[0].Preset = "dsl"
	if got := requiredRuntimeFeature(script); strings.Contains(got, dsl.FeatureNetworkLinksV1) {
		t.Fatalf("an old preset required %q", got)
	}
}
