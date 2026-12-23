package dsl

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol/httpcontract"
)

// FeatureNetworkLinksV1 is the generator capability for the network presets
// added with asymmetric links (3g, 4g, lte, 5g_sub6, 5g_mmwave, fiber) and for
// the per-direction rates download_kbps and upload_kbps. An older generator
// refuses the new preset names when it stages the work and silently ignores
// the direction rates, so in a mixed fleet the same run would be shaped on
// some generators and not on others. Placement and evacuation require it.
const FeatureNetworkLinksV1 = "network_links_v1"

// legacyNetworkPresets are the presets every generator resolves the same way.
// Any other preset name needs FeatureNetworkLinksV1.
var legacyNetworkPresets = []string{"56k", "dsl", "t1", "10mbps"}

// validNetworkPreset reports whether name is one of the shared network
// presets (httpcontract.NetworkPresetNames). Validation matches the stored
// name exactly, as it always has.
func validNetworkPreset(name string) bool {
	return isAllowedValue(name, httpcontract.NetworkPresetNames()...)
}

// networkPresetList names the presets for a validation message, e.g.
// "56k, dsl, t1, or fiber".
func networkPresetList() string {
	names := httpcontract.NetworkPresetNames()
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + ", or " + names[len(names)-1]
}

// RequiredNetworkRuntimeFeatures admits a script whose network simulation
// uses a setting an older generator would refuse or ignore only on generators
// that advertise FeatureNetworkLinksV1. Each block is judged by the mode it
// runs with (EffectiveNetworkSimulationMode, EffectiveNetworkProfileMode), so
// values left over from another mode gate only where they still apply:
//   - max gates nothing in config.web_runtime.network_simulation;
//   - preset gates a preset other than 56k, dsl, t1 or 10mbps, and
//     download_kbps or upload_kbps (a browser lets them win over the preset);
//   - custom gates download_kbps or upload_kbps, not a leftover preset.
//
// A network_profiles row gates the same way, and also gates a new preset in
// any mode, because an older generator refuses a profile row naming one. The
// script block's direction rates also gate when a profile row runs in preset
// or custom mode, since its values are layered under the row's. Pass the
// effective script, after scenario, group and test overrides.
func RequiredNetworkRuntimeFeatures(script *Script) []string {
	if script == nil {
		return nil
	}
	web := script.Config.WebRuntime
	scriptMode := EffectiveNetworkSimulationMode(web.NetworkSimulation)
	if networkSimulationNeedsLinksV1(web.NetworkSimulation, scriptMode) {
		return []string{FeatureNetworkLinksV1}
	}
	scriptRates := networkDirectionRatesSet(web.NetworkSimulation)
	for _, profile := range web.NetworkProfiles {
		sim := profile.NetworkSimulationConfig
		mode := EffectiveNetworkProfileMode(sim)
		if networkSimulationNeedsLinksV1(sim, mode) || newNetworkPreset(sim.Preset) || (scriptRates && shapesWithNetworkRates(mode)) {
			return []string{FeatureNetworkLinksV1}
		}
	}
	return nil
}

// networkSimulationNeedsLinksV1 reports whether sim, run in mode, uses a new
// preset or a direction rate.
func networkSimulationNeedsLinksV1(sim NetworkSimulationConfig, mode string) bool {
	switch mode {
	case "preset":
		return newNetworkPreset(sim.Preset) || networkDirectionRatesSet(sim)
	case "custom":
		return networkDirectionRatesSet(sim)
	}
	return false
}

func shapesWithNetworkRates(mode string) bool {
	return mode == "preset" || mode == "custom"
}

func networkDirectionRatesSet(sim NetworkSimulationConfig) bool {
	return sim.DownloadKbps != 0 || sim.UploadKbps != 0
}

// newNetworkPreset reports whether preset names a preset an older generator
// does not know.
func newNetworkPreset(preset string) bool {
	preset = strings.ToLower(strings.TrimSpace(preset))
	return preset != "" && !isAllowedValue(preset, legacyNetworkPresets...)
}
