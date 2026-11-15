package dsl

import (
	"strings"
	"testing"
)

func TestEffectiveNetworkProfileModeInfersFromValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile NetworkSimulationConfig
		want    string
	}{
		{"explicit mode wins", NetworkSimulationConfig{Mode: "max", Preset: "dsl", LatencyMs: 10}, "max"},
		{"preset only", NetworkSimulationConfig{Preset: "dsl"}, "preset"},
		{"bandwidth and latency", NetworkSimulationConfig{BandwidthKbps: 750, LatencyMs: 200}, "custom"},
		{"latency only", NetworkSimulationConfig{LatencyMs: 200}, "custom"},
		{"jitter only keeps inheriting", NetworkSimulationConfig{JitterMs: 5}, ""},
		{"empty keeps inheriting", NetworkSimulationConfig{}, ""},
	} {
		if got := EffectiveNetworkProfileMode(tc.profile); got != tc.want {
			t.Fatalf("%s: mode = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func networkProfileScript(profiles ...NetworkProfileWeight) *Script {
	return &Script{
		Name:     "web-profiles",
		Protocol: "http",
		Config: ScriptConfig{
			BaseURL:    "https://example.test",
			WebRuntime: WebRuntimeConfig{NetworkProfiles: profiles},
		},
		Actions: []Action{{Name: "home", Type: "request", Method: "GET", Target: "/"}},
	}
}

func TestValidateScriptIssues_NetworkProfilePresetModeRequiresPreset(t *testing.T) {
	issues := ValidateScriptIssues(networkProfileScript(NetworkProfileWeight{Name: "slow", Weight: 1, NetworkSimulationConfig: NetworkSimulationConfig{Mode: "preset"}}))
	if len(issues) != 1 || !strings.Contains(issues[0], "network_profiles[0].preset is required when mode is preset") {
		t.Fatalf("issues = %v, want the missing preset", issues)
	}
}

func TestValidateScriptIssues_NetworkProfileRejectsUnknownModeAndPreset(t *testing.T) {
	issues := ValidateScriptIssues(networkProfileScript(
		NetworkProfileWeight{Name: "a", Weight: 1, NetworkSimulationConfig: NetworkSimulationConfig{Mode: "turbo"}},
		NetworkProfileWeight{Name: "b", Weight: 1, NetworkSimulationConfig: NetworkSimulationConfig{Preset: "5g"}},
	))
	joined := strings.Join(issues, "\n")
	if !strings.Contains(joined, "network_profiles[0].mode must be max, preset, or custom") || !strings.Contains(joined, "network_profiles[1].preset must be 56k, dsl, t1, or 10mbps") {
		t.Fatalf("issues = %v, want the unknown mode and preset", issues)
	}
}

func TestValidateScriptIssues_NetworkProfileWithoutModeIsAccepted(t *testing.T) {
	issues := ValidateScriptIssues(networkProfileScript(
		NetworkProfileWeight{Name: "dsl", Weight: 3, NetworkSimulationConfig: NetworkSimulationConfig{Preset: "dsl"}},
		NetworkProfileWeight{Name: "3g", Weight: 7, NetworkSimulationConfig: NetworkSimulationConfig{LatencyMs: 200, BandwidthKbps: 750}},
		NetworkProfileWeight{Name: "plain", Weight: 1},
	))
	if len(issues) != 0 {
		t.Fatalf("issues = %v, want none", issues)
	}
}

func TestHTTP3GuardTreatsModelessShapedProfileAsShaped(t *testing.T) {
	script := http3Script("3")
	script.Config.WebRuntime.NetworkProfiles = []NetworkProfileWeight{{Name: "slow", Weight: 1, NetworkSimulationConfig: NetworkSimulationConfig{LatencyMs: 200}}}
	if issues := http3Issues(script); len(issues) != 1 || !strings.Contains(issues[0], "network_profiles[0]") {
		t.Fatalf("profile issues = %v, want the HTTP/3 shaping refusal", issues)
	}
}

func TestEffectiveNetworkSimulationModeInfersFromValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		sim  NetworkSimulationConfig
		want string
	}{
		{"explicit mode wins", NetworkSimulationConfig{Mode: "max", LatencyMs: 10}, "max"},
		{"preset only", NetworkSimulationConfig{Preset: "t1"}, "preset"},
		{"latency only", NetworkSimulationConfig{LatencyMs: 200}, "custom"},
		{"jitter only", NetworkSimulationConfig{JitterMs: 5}, "custom"},
		{"packet loss only", NetworkSimulationConfig{PacketLossPct: 1.5}, "custom"},
		{"empty", NetworkSimulationConfig{}, ""},
	} {
		if got := EffectiveNetworkSimulationMode(tc.sim); got != tc.want {
			t.Fatalf("%s: mode = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestValidateScriptIssues_ModelessNetworkSimulationValidatesItsImpliedMode(t *testing.T) {
	script := networkProfileScript()
	script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{Preset: "5g"}
	issues := ValidateScriptIssues(script)
	if len(issues) != 1 || !strings.Contains(issues[0], "network_simulation.preset must be 56k, dsl, t1, or 10mbps") {
		t.Fatalf("issues = %v, want the unknown preset", issues)
	}
	script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{LatencyMs: 200}
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("issues = %v, want none for a latency-only block", issues)
	}
}

func TestHTTP3GuardTreatsModelessShapedNetworkSimulationAsShaped(t *testing.T) {
	script := http3Script("3")
	script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{LatencyMs: 200}
	if issues := http3Issues(script); len(issues) != 1 || !strings.Contains(issues[0], "network_simulation cannot be combined") {
		t.Fatalf("issues = %v, want the HTTP/3 shaping refusal", issues)
	}
}
