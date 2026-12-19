package engine

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/httpcontract"
)

func mixProfiles() []dsl.NetworkProfileWeight {
	return []dsl.NetworkProfileWeight{
		{Name: "3g", Weight: 3, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "custom", LatencyMs: 200, BandwidthKbps: 750}},
		{Name: "4g", Weight: 7, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "custom", LatencyMs: 50, BandwidthKbps: 12000}},
	}
}

func TestNormalizeNetworkProfilesDropsInvalid(t *testing.T) {
	got := normalizeNetworkProfiles([]dsl.NetworkProfileWeight{
		{Name: " 3g ", Weight: 3},
		{Name: "", Weight: 5},     // no name
		{Name: "zero", Weight: 0}, // no weight
		{Name: "neg", Weight: -1}, // negative weight
	})
	if len(got) != 1 || got[0].Name != "3g" || got[0].Weight != 3 {
		t.Fatalf("unexpected normalized profiles: %#v", got)
	}
}

func TestAssignNetworkProfileWeightedDistribution(t *testing.T) {
	profiles := mixProfiles()
	counts := map[string]int{}
	for id := 0; id < 10; id++ {
		p, ok := assignNetworkProfile(profiles, id)
		if !ok {
			t.Fatalf("expected assignment for id %d", id)
		}
		counts[p.Name]++
	}
	// 3/10 ids on 3g, 7/10 on 4g.
	if counts["3g"] != 3 || counts["4g"] != 7 {
		t.Fatalf("distribution = %#v, want 3x3g / 7x4g", counts)
	}
	// Assignment is stable per id.
	a, _ := assignNetworkProfile(profiles, 5)
	b, _ := assignNetworkProfile(profiles, 5)
	if a.Name != b.Name {
		t.Fatalf("assignment should be stable per id, got %s then %s", a.Name, b.Name)
	}
}

func TestVuserProtoConfigInjectsNetworkProfile(t *testing.T) {
	base := map[string]any{
		"base_url":             "https://x",
		"web_network_profiles": mixProfiles(),
	}
	// id 0 -> 3g (latency 200), id 9 -> 4g (latency 50).
	c0 := vuserProtoConfig(base, 0)
	if c0["web_network_profile_label"] != "3g" {
		t.Fatalf("id 0 label = %v, want 3g", c0["web_network_profile_label"])
	}
	if c0["web_network_simulation_latency_ms"] != float64(200) {
		t.Fatalf("id 0 latency = %v, want 200", c0["web_network_simulation_latency_ms"])
	}
	c9 := vuserProtoConfig(base, 9)
	if c9["web_network_profile_label"] != "4g" || c9["web_network_simulation_latency_ms"] != float64(50) {
		t.Fatalf("id 9 profile mismatch: label=%v latency=%v", c9["web_network_profile_label"], c9["web_network_simulation_latency_ms"])
	}
	// base must not be mutated.
	if _, ok := base["web_network_profile_label"]; ok {
		t.Fatalf("base config mutated")
	}
}

func TestBuildProtoConfigEmitsNetworkProfiles(t *testing.T) {
	script := &dsl.Script{
		Config: dsl.ScriptConfig{
			BaseURL:    "https://x",
			WebRuntime: dsl.WebRuntimeConfig{NetworkProfiles: mixProfiles()},
		},
	}
	cfg := buildProtoConfig(script)
	profiles, ok := cfg["web_network_profiles"].([]dsl.NetworkProfileWeight)
	if !ok || len(profiles) != 2 {
		t.Fatalf("web_network_profiles missing/wrong: %#v", cfg["web_network_profiles"])
	}
}

func TestVuserProtoConfigShapesProfilesSavedWithoutMode(t *testing.T) {
	script := &dsl.Script{
		Config: dsl.ScriptConfig{
			BaseURL: "https://x",
			WebRuntime: dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{
				{Name: "dsl", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Preset: "dsl"}},
				{Name: "3g", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{LatencyMs: 200, BandwidthKbps: 750}},
			}},
		},
	}
	base := buildProtoConfig(script)
	for id, want := range map[int][2]int{0: {50, 1536}, 1: {200, 750}} {
		cfg := vuserProtoConfig(base, id)
		mode, _ := cfg["web_network_simulation_mode"].(string)
		preset, _ := cfg["web_network_simulation_preset"].(string)
		latency := protocol.ConfigInt(cfg, "web_network_simulation_latency_ms")
		bandwidth := protocol.ConfigInt(cfg, "web_network_simulation_bandwidth_kbps")
		link := httpcontract.ResolveNetworkLink(mode, preset, latency, bandwidth, protocol.ConfigInt(cfg, "web_network_simulation_download_kbps"), protocol.ConfigInt(cfg, "web_network_simulation_upload_kbps"))
		gotLatency, gotBandwidth := link.LatencyMS, link.DownloadKbps
		if gotLatency != want[0] || gotBandwidth != want[1] || link.UploadKbps != want[1] {
			t.Fatalf("vuser %d (%v): resolved latency/bandwidth = %d/%d, want %d/%d", id, cfg["web_network_profile_label"], gotLatency, gotBandwidth, want[0], want[1])
		}
	}
}

func TestVuserProtoConfigModelessProfileOverridesScriptMode(t *testing.T) {
	base := map[string]any{
		"web_network_simulation_mode":   "preset",
		"web_network_simulation_preset": "56k",
		"web_network_profiles": []dsl.NetworkProfileWeight{
			{Name: "slow", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{LatencyMs: 300, BandwidthKbps: 400}},
		},
	}
	cfg := vuserProtoConfig(base, 0)
	if cfg["web_network_simulation_mode"] != "custom" {
		t.Fatalf("mode = %v, want custom inferred from the profile's values", cfg["web_network_simulation_mode"])
	}
}

func TestVuserProtoConfigProfileWithoutShapingKeepsScriptMode(t *testing.T) {
	base := map[string]any{
		"web_network_simulation_mode":       "custom",
		"web_network_simulation_latency_ms": float64(10),
		"web_network_profiles":              []dsl.NetworkProfileWeight{{Name: "plain", Weight: 1}},
	}
	cfg := vuserProtoConfig(base, 0)
	if cfg["web_network_simulation_mode"] != "custom" || cfg["web_network_simulation_latency_ms"] != float64(10) {
		t.Fatalf("cfg = %#v, want the script-level simulation kept", cfg)
	}
}

func TestBuildProtoConfigShapesNetworkSimulationSavedWithoutMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		sim  dsl.NetworkSimulationConfig
		want [2]int
	}{
		{"latency only", dsl.NetworkSimulationConfig{LatencyMs: 300}, [2]int{300, 0}},
		{"preset only", dsl.NetworkSimulationConfig{Preset: "dsl"}, [2]int{50, 1536}},
		{"download only", dsl.NetworkSimulationConfig{DownloadKbps: 1600}, [2]int{0, 1600}},
	} {
		script := &dsl.Script{Config: dsl.ScriptConfig{BaseURL: "https://x", WebRuntime: dsl.WebRuntimeConfig{NetworkSimulation: tc.sim}}}
		cfg := buildProtoConfig(script)
		mode, _ := cfg["web_network_simulation_mode"].(string)
		preset, _ := cfg["web_network_simulation_preset"].(string)
		link := httpcontract.ResolveNetworkLink(mode, preset,
			protocol.ConfigInt(cfg, "web_network_simulation_latency_ms"), protocol.ConfigInt(cfg, "web_network_simulation_bandwidth_kbps"),
			protocol.ConfigInt(cfg, "web_network_simulation_download_kbps"), protocol.ConfigInt(cfg, "web_network_simulation_upload_kbps"))
		gotLatency, gotBandwidth := link.LatencyMS, link.DownloadKbps
		if gotLatency != tc.want[0] || gotBandwidth != tc.want[1] {
			t.Fatalf("%s: mode %q resolved latency/bandwidth = %d/%d, want %d/%d", tc.name, mode, gotLatency, gotBandwidth, tc.want[0], tc.want[1])
		}
	}
}

func TestNetworkProfileLayersDirectionsOverScriptValues(t *testing.T) {
	base := map[string]any{
		"web_network_simulation_mode":          "custom",
		"web_network_simulation_download_kbps": float64(50000),
		"web_network_simulation_upload_kbps":   float64(9000),
		"web_network_profiles": []dsl.NetworkProfileWeight{
			{Name: "slow", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{BandwidthKbps: 1000, UploadKbps: 200}},
		},
	}
	cfg := vuserProtoConfig(base, 0)
	link := httpcontract.ResolveNetworkLink(cfg["web_network_simulation_mode"].(string), "", 0,
		protocol.ConfigInt(cfg, "web_network_simulation_bandwidth_kbps"),
		protocol.ConfigInt(cfg, "web_network_simulation_download_kbps"),
		protocol.ConfigInt(cfg, "web_network_simulation_upload_kbps"))
	// Values layer one by one, as runtime overrides do: the script's download
	// still wins over the row's shared bandwidth; the row's own upload wins.
	if link.DownloadKbps != 50000 || link.UploadKbps != 200 {
		t.Fatalf("download/upload = %d/%d kbps, want 50000 (script) and 200 (row)", link.DownloadKbps, link.UploadKbps)
	}
}

func TestNetworkProfileLabelNamesDirections(t *testing.T) {
	got := networkProfileLabel(dsl.NetworkSimulationConfig{Mode: "custom", DownloadKbps: 1600, UploadKbps: 768, LatencyMs: 150})
	if got != "custom:down=1600kbps,up=768kbps,latency=150ms" {
		t.Fatalf("label = %q", got)
	}
	if got := networkProfileLabel(dsl.NetworkSimulationConfig{Mode: "preset", Preset: "3g"}); got != "preset:3g" {
		t.Fatalf("preset label = %q", got)
	}
}
