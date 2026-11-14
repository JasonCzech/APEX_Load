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
	if profile.BandwidthKbps > 0 || profile.LatencyMs > 0 {
		return "custom"
	}
	return ""
}
