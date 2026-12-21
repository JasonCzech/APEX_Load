package dsl

import (
	"crypto/sha256"
	"encoding/hex"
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

// legacyNetworkSimulationConfig is NetworkSimulationConfig as it was before
// download_kbps and upload_kbps existed.
type legacyNetworkSimulationConfig struct {
	Mode          string  `json:"mode,omitempty"`
	Preset        string  `json:"preset,omitempty"`
	BandwidthKbps int     `json:"bandwidth_kbps,omitempty"`
	LatencyMs     int     `json:"latency_ms,omitempty"`
	JitterMs      int     `json:"jitter_ms,omitempty"`
	PacketLossPct float64 `json:"packet_loss_pct,omitempty"`
}

type legacyNetworkProfileWeight struct {
	Name   string `json:"name"`
	Weight int    `json:"weight"`
	legacyNetworkSimulationConfig
}

func toLegacyNetworkSimulation(sim NetworkSimulationConfig) legacyNetworkSimulationConfig {
	return legacyNetworkSimulationConfig{Mode: sim.Mode, Preset: sim.Preset, BandwidthKbps: sim.BandwidthKbps, LatencyMs: sim.LatencyMs, JitterMs: sim.JitterMs, PacketLossPct: sim.PacketLossPct}
}

// canonicalScriptDigest hashes a stored script's JSON in canonical form
// (decoded and re-encoded, so key order does not matter), as content digests
// of stored scripts are taken.
func canonicalScriptDigest(t *testing.T, stored []byte) string {
	t.Helper()
	var canonical any
	if err := json.Unmarshal(stored, &canonical); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(canonical)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// legacyStoredScript is the JSON the pre-change types wrote for script: its
// network_simulation block and network_profiles rows encoded with the legacy
// shapes, everything else as stored.
func legacyStoredScript(t *testing.T, script Script) []byte {
	t.Helper()
	stored, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(stored, &tree); err != nil {
		t.Fatal(err)
	}
	reencode := func(value any) any {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var out any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	web := tree["config"].(map[string]any)["web_runtime"].(map[string]any)
	web["network_simulation"] = reencode(toLegacyNetworkSimulation(script.Config.WebRuntime.NetworkSimulation))
	rows := make([]legacyNetworkProfileWeight, 0, len(script.Config.WebRuntime.NetworkProfiles))
	for _, row := range script.Config.WebRuntime.NetworkProfiles {
		rows = append(rows, legacyNetworkProfileWeight{Name: row.Name, Weight: row.Weight, legacyNetworkSimulationConfig: toLegacyNetworkSimulation(row.NetworkSimulationConfig)})
	}
	web["network_profiles"] = reencode(rows)
	legacy, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return legacy
}

func TestScriptDigestStableWithoutDirectionalFields(t *testing.T) {
	// A script saved before download_kbps and upload_kbps existed must keep
	// its stored bytes, and so its content digest: zero directions are
	// omitted from the script block and from every profile row.
	script := Script{
		Name:     "legacy-network",
		Protocol: "http",
		Config: ScriptConfig{
			BaseURL: "https://app.example.test",
			WebRuntime: WebRuntimeConfig{
				NetworkSimulation: NetworkSimulationConfig{Mode: "custom", BandwidthKbps: 750, LatencyMs: 200, JitterMs: 5},
				NetworkProfiles: []NetworkProfileWeight{
					{Name: "office", Weight: 70, NetworkSimulationConfig: NetworkSimulationConfig{Mode: "preset", Preset: "dsl"}},
					{Name: "dialup", Weight: 30, NetworkSimulationConfig: NetworkSimulationConfig{BandwidthKbps: 56, LatencyMs: 120, PacketLossPct: 0.5}},
				},
			},
		},
		Actions: []Action{{Name: "home", Type: "GET", Target: "/"}},
	}
	stored, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	want := canonicalScriptDigest(t, legacyStoredScript(t, script))
	if got := canonicalScriptDigest(t, stored); got != want {
		t.Fatalf("stored script digest = %s, want the pre-change digest %s\n%s", got, want, stored)
	}
	// Loading the stored script and saving it again keeps the digest.
	var loaded Script
	if err := json.Unmarshal(stored, &loaded); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if got := canonicalScriptDigest(t, again); got != want {
		t.Fatalf("reloaded script digest = %s, want %s", got, want)
	}
	// The comparison can tell: a set direction changes the digest.
	script.Config.WebRuntime.NetworkProfiles[1].UploadKbps = 33
	if changed, err := json.Marshal(script); err != nil || canonicalScriptDigest(t, changed) == want {
		t.Fatalf("an upload rate left the digest unchanged (err %v)", err)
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
