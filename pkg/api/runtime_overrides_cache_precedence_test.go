package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func cachePrecedenceBool(v bool) *bool { return &v }

func scriptSimulatingCache() *dsl.Script {
	return &dsl.Script{
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			BrowserEmulation: &dsl.BrowserEmulationConfig{
				Cache: &dsl.BrowserCacheSimulationConfig{SimulateCache: cachePrecedenceBool(true)},
			},
		},
	}
}

func TestPartialHTTPCacheOverrideAlsoSetsScriptSimulateCache(t *testing.T) {
	script := scriptSimulatingCache()
	scenarioDefault := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{CacheEnabled: cachePrecedenceBool(false)},
		OverrideFields: []string{"http.cache_enabled"},
	}
	if err := applyRuntimeOverrides(script, mergeRuntimeSettings(scenarioDefault, nil)); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	cache := script.Config.BrowserEmulation.Cache
	if cache.SimulateCache == nil || *cache.SimulateCache {
		t.Fatalf("simulate_cache = %v, want false from the HTTP cache override", cache.SimulateCache)
	}
}

func TestPartialHTTPCacheOverrideOnGroupBeatsScenarioSimulateCache(t *testing.T) {
	script := &dsl.Script{Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}}
	scenarioDefault := &RuntimeSettingsOverride{
		BrowserEmulation: &dsl.BrowserEmulationConfig{Cache: &dsl.BrowserCacheSimulationConfig{SimulateCache: cachePrecedenceBool(true)}},
		OverrideFields:   []string{"browser_emulation.cache.simulate_cache"},
	}
	group := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{CacheEnabled: cachePrecedenceBool(false)},
		OverrideFields: []string{"http.cache_enabled"},
	}
	if err := applyRuntimeOverrides(script, mergeRuntimeSettings(scenarioDefault, group)); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	emu := script.Config.BrowserEmulation
	if emu == nil || emu.Cache == nil || emu.Cache.SimulateCache == nil || *emu.Cache.SimulateCache {
		t.Fatalf("browser_emulation = %#v, want simulate_cache false from the group's HTTP cache override", emu)
	}
}

func TestPartialOverrideListingSimulateCacheKeepsIt(t *testing.T) {
	script := scriptSimulatingCache()
	group := &RuntimeSettingsOverride{
		HTTP:             &dsl.HTTPConfig{CacheEnabled: cachePrecedenceBool(false)},
		BrowserEmulation: &dsl.BrowserEmulationConfig{Cache: &dsl.BrowserCacheSimulationConfig{SimulateCache: cachePrecedenceBool(true)}},
		OverrideFields:   []string{"http.cache_enabled", "browser_emulation.cache.simulate_cache"},
	}
	if err := applyRuntimeOverrides(script, group); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	if got := script.Config.BrowserEmulation.Cache.SimulateCache; got == nil || !*got {
		t.Fatalf("simulate_cache = %v, want the listed true kept", got)
	}
}

func TestV1HTTPSectionOverrideLeavesScriptSimulateCache(t *testing.T) {
	script := scriptSimulatingCache()
	v1 := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{CacheEnabled: cachePrecedenceBool(false)}}
	if err := applyRuntimeOverrides(script, v1); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	if got := script.Config.BrowserEmulation.Cache.SimulateCache; got == nil || !*got {
		t.Fatalf("simulate_cache = %v, want v1 whole-section semantics unchanged", got)
	}
}

func TestV1HTTPSectionGroupBesidePartialScenarioDefaultLeavesScriptSimulateCache(t *testing.T) {
	script := scriptSimulatingCache()
	scenarioDefault := &RuntimeSettingsOverride{LogLevel: "debug", OverrideFields: []string{"log.level"}}
	v1Group := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{CacheEnabled: cachePrecedenceBool(false)}}
	if err := applyRuntimeOverrides(script, mergeRuntimeSettings(scenarioDefault, v1Group)); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	if got := script.Config.BrowserEmulation.Cache.SimulateCache; got == nil || !*got {
		t.Fatalf("simulate_cache = %v, want the v1 group's whole-section semantics unchanged", got)
	}
}

func TestPartialHTTPCacheGroupOverV1HTTPScenarioDefaultSetsScriptSimulateCache(t *testing.T) {
	script := scriptSimulatingCache()
	v1ScenarioDefault := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{CacheEnabled: cachePrecedenceBool(true)}}
	group := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{CacheEnabled: cachePrecedenceBool(false)},
		OverrideFields: []string{"http.cache_enabled"},
	}
	if err := applyRuntimeOverrides(script, mergeRuntimeSettings(v1ScenarioDefault, group)); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	if got := script.Config.HTTP.CacheEnabled; got == nil || *got {
		t.Fatalf("http.cache_enabled = %v, want false from the group", got)
	}
	if got := script.Config.BrowserEmulation.Cache.SimulateCache; got == nil || *got {
		t.Fatalf("simulate_cache = %v, want false from the group's HTTP cache override", got)
	}
}
