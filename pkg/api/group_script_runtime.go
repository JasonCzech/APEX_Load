package api

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// groupScriptRuntime records the script layer of a group's effective runtime
// settings: the script's own config before run, scenario and group overrides,
// and the saved revision it came from. A run report lays the recorded override
// rows over it to name every setting's effective value and the layer that
// supplied it, long after the executable script graph has been released.
type groupScriptRuntime struct {
	// Config is masked as script reads mask it (maskScriptSecrets): inline
	// credentials never reach it, and secret-store values never enter a script.
	Config *dsl.ScriptConfig `json:"config,omitempty"`
	// Version is the script's authored version.
	Version string `json:"version,omitempty"`
	// SavedAt is when the script content the run compiled was saved.
	SavedAt *time.Time `json:"saved_at,omitempty"`
	// ContentRevision is the durable content revision (scr-v1) of the saved
	// script the run compiled, when the controller could read it.
	ContentRevision string `json:"content_revision,omitempty"`
}

// newGroupScriptRuntime captures the script layer from the script a group
// compiles, before any runtime override is applied to its copy. It returns nil
// when the config cannot be masked, so nothing unmasked is ever recorded.
func newGroupScriptRuntime(script *dsl.Script) *groupScriptRuntime {
	if script == nil {
		return nil
	}
	masked := maskScriptSecrets(&dsl.Script{ID: script.ID, Name: script.Name, Protocol: script.Protocol, Version: script.Version, Config: script.Config})
	if masked == nil {
		return nil
	}
	config := masked.Config
	// The controller replaces the HAR directory with its own managed path at
	// compile; neither the script's path nor the controller's is a setting.
	config.Browser.HARArtifactDir = ""
	// A script read shows the udids the script names; a run's record does not.
	maskAppiumDevices(&config.Appium)
	maskAppiumCapabilities(&config.Appium, "")
	snapshot := &groupScriptRuntime{Config: &config, Version: strings.TrimSpace(script.Version)}
	if !script.UpdatedAt.IsZero() {
		savedAt := script.UpdatedAt.UTC()
		snapshot.SavedAt = &savedAt
	}
	return snapshot
}

// maskDeviceList masks the recorded device list again, from the script it was
// captured from, for the provider the group runs on: overrides may choose
// another one than the script, and a cloud's device names stay readable
// (scriptLayerProvider). An empty provider leaves the list as it is.
func (snapshot *groupScriptRuntime) maskDeviceList(script *dsl.Script, provider string) {
	if snapshot != nil && snapshot.Config != nil && provider != "" {
		appium := &snapshot.Config.Appium
		provider = scriptLayerProvider(script.Config.Appium.Provider.Name, provider)
		appium.Devices = maskedDevices(script.Config.Appium.Devices, provider)
		if restored, unknown := deviceprovider.RestoreCapabilities(appium.Capabilities, script.Config.Appium.Capabilities); unknown == "" {
			appium.Capabilities = deviceprovider.MaskCapabilities(provider, restored)
		}
	}
}

func cloneGroupScriptRuntime(snapshot *groupScriptRuntime) *groupScriptRuntime {
	if snapshot == nil {
		return nil
	}
	clone := &groupScriptRuntime{Config: cloneScriptConfigValue(snapshot.Config), Version: snapshot.Version, SavedAt: cloneTimePtr(snapshot.SavedAt), ContentRevision: snapshot.ContentRevision}
	if snapshot.Config != nil && clone.Config == nil {
		return nil
	}
	return clone
}

func cloneScriptConfigValue(config *dsl.ScriptConfig) *dsl.ScriptConfig {
	if config == nil {
		return nil
	}
	payload, err := json.Marshal(config)
	if err != nil {
		return nil
	}
	var cloned dsl.ScriptConfig
	if err := json.Unmarshal(payload, &cloned); err != nil {
		return nil
	}
	return &cloned
}

// maskGroupScriptRuntimeConfig re-applies the script read mask to a recorded
// config on its way out, so a manifest persisted under an older mask still
// leaves with today's. provider is the one the group's device list runs on, if
// any. A config that cannot be masked is dropped.
func maskGroupScriptRuntimeConfig(protocol, provider string, config *dsl.ScriptConfig) *dsl.ScriptConfig {
	if config == nil {
		return nil
	}
	masked := maskScriptSecrets(&dsl.Script{Protocol: protocol, Config: *config})
	if masked == nil {
		return nil
	}
	out := masked.Config
	out.Browser.HARArtifactDir = ""
	provider = scriptLayerProvider(out.Appium.Provider.Name, provider)
	out.Appium.Devices = maskedDevices(out.Appium.Devices, provider)
	maskAppiumCapabilities(&out.Appium, provider)
	return &out
}
