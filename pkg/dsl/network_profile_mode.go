package dsl

import "strings"

// EffectiveNetworkProfileMode is the shaping mode a network_profiles entry runs
// with. An explicit mode wins. A profile saved without one (older scenario
// editors wrote none) takes "preset" when it names a preset and "custom" when
// it sets bandwidth or latency, so the values it carries shape its VUsers
// instead of resolving to no shaping. A profile with neither keeps "" and
// inherits the script-level network_simulation mode.
func EffectiveNetworkProfileMode(profile NetworkSimulationConfig) string {
	if mode := strings.TrimSpace(profile.Mode); mode != "" {
		return mode
	}
	if strings.TrimSpace(profile.Preset) != "" {
		return "preset"
	}
	if profile.BandwidthKbps > 0 || profile.DownloadKbps > 0 || profile.UploadKbps > 0 || profile.LatencyMs > 0 {
		return "custom"
	}
	return ""
}

// EffectiveNetworkSimulationMode is the shaping mode the script-level
// config.web_runtime.network_simulation block runs with. An explicit mode wins.
// A block saved without one (an override typed while the mode was left to
// inherit) shapes as entered: "preset" when it names a preset, otherwise
// "custom" when it sets any bandwidth, latency, jitter or packet loss. Unlike a
// profile there is no lower level left to inherit from, so values never resolve
// to a silently unshaped run.
func EffectiveNetworkSimulationMode(sim NetworkSimulationConfig) string {
	if mode := EffectiveNetworkProfileMode(sim); mode != "" {
		return mode
	}
	if sim.JitterMs > 0 || sim.PacketLossPct > 0 {
		return "custom"
	}
	return ""
}
