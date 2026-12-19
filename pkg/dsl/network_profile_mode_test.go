package dsl

import (
	"encoding/json"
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
		{"upload only", NetworkSimulationConfig{UploadKbps: 768}, "custom"},
		{"download only", NetworkSimulationConfig{DownloadKbps: 1600}, "custom"},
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
	if !strings.Contains(joined, "network_profiles[0].mode must be max, preset, or custom") || !strings.Contains(joined, "network_profiles[1].preset must be 56k, dsl, t1, 10mbps, 3g, 4g, lte, 5g_sub6, 5g_mmwave, or fiber") {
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
	if len(issues) != 1 || !strings.Contains(issues[0], "network_simulation.preset must be 56k, dsl, t1, 10mbps, 3g, 4g, lte, 5g_sub6, 5g_mmwave, or fiber") {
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

func TestScriptDigestStableWithoutDirectionalFields(t *testing.T) {
	// Scripts saved before download_kbps and upload_kbps existed must keep
	// their bytes, and so their content digests: zero directions are omitted.
	stored := `{"mode":"custom","bandwidth_kbps":750,"latency_ms":200}`
	var sim NetworkSimulationConfig
	if err := json.Unmarshal([]byte(stored), &sim); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(sim)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != stored {
		t.Fatalf("round trip = %s, want %s", again, stored)
	}
}

func TestValidateScriptIssues_NetworkDirections(t *testing.T) {
	script := networkProfileScript(NetworkProfileWeight{Name: "up", Weight: 1, NetworkSimulationConfig: NetworkSimulationConfig{DownloadKbps: -1, UploadKbps: 200_000_000}})
	script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{Mode: "custom", UploadKbps: 768}
	issues := strings.Join(ValidateScriptIssues(script), "\n")
	if strings.Contains(issues, "custom mode requires") {
		t.Fatalf("an upload rate alone must satisfy custom mode: %s", issues)
	}
	for _, want := range []string{"network_profiles[0].download_kbps must be between 0 and 100000000", "network_profiles[0].upload_kbps must be between 0 and 100000000"} {
		if !strings.Contains(issues, want) {
			t.Fatalf("issues missing %q:\n%s", want, issues)
		}
	}
	script = networkProfileScript()
	script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{Mode: "custom", DownloadKbps: -5}
	if issues := strings.Join(ValidateScriptIssues(script), "\n"); !strings.Contains(issues, "network_simulation.download_kbps must be zero or greater") {
		t.Fatalf("negative download not reported:\n%s", issues)
	}
	script.Config.WebRuntime.NetworkSimulation = NetworkSimulationConfig{Mode: "preset", Preset: "5g_mmwave"}
	if issues := ValidateScriptIssues(script); len(issues) != 0 {
		t.Fatalf("5g_mmwave preset rejected: %v", issues)
	}
}
