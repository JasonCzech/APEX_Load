package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
)

func networkLinksTestScript(protocolName string, web dsl.WebRuntimeConfig) *dsl.Script {
	return &dsl.Script{
		Name:     "network-links",
		Protocol: protocolName,
		Config:   dsl.ScriptConfig{BaseURL: "https://app.example.test", WebRuntime: web},
		Actions:  []dsl.Action{{Name: "home", Type: "GET", Target: "/"}},
	}
}

// A run whose shaping uses a new preset or a direction rate must not land
// on a generator that would ignore those settings; a run using only the old
// presets and symmetric bandwidth still places on any generator.
func TestNetworkLinksPlacementNeedsGeneratorFeature(t *testing.T) {
	loads := map[string]generatorLoadSnapshot{
		"gen-old": {Target: "gen-old", HeartbeatOK: true, AvailableCapacity: 100, SupportedProtocols: []string{"http", "browser"}},
		"gen-new": {Target: "gen-new", HeartbeatOK: true, AvailableCapacity: 100, SupportedProtocols: []string{"http", "browser"}, CompatibleFeatures: []string{dsl.FeatureNetworkLinksV1}},
	}
	oldLoads := map[string]generatorLoadSnapshot{"gen-old": loads["gen-old"]}
	oldOnly := newGeneratorCompatibilityIndex([]generatorTargetSpec{{Address: "gen-old", Protocols: []string{"http", "browser"}}}, oldLoads)
	both := newGeneratorCompatibilityIndex([]generatorTargetSpec{
		{Address: "gen-old", Protocols: []string{"http", "browser"}},
		{Address: "gen-new", Protocols: []string{"http", "browser"}, Features: []string{dsl.FeatureNetworkLinksV1}},
	}, loads)

	gated := []struct {
		name     string
		protocol string
		web      dsl.WebRuntimeConfig
	}{
		{"http new preset", "http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "3g"}}},
		{"http upload rate", "http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "custom", BandwidthKbps: 2000, UploadKbps: 512}}},
		{"http download rate without mode", "http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{DownloadKbps: 4000}}},
		{"browser 4g preset", "browser", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "4g"}}},
		{"browser preset with direction rate", "browser", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "dsl", UploadKbps: 256}}},
		{"profile row new preset", "http", dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{
			{Name: "wired", Weight: 70, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Preset: "dsl"}},
			{Name: "mobile", Weight: 30, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "lte"}},
		}}},
		{"profile row direction rate", "browser", dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{
			{Name: "uplink", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "custom", UploadKbps: 768}},
		}}},
		// An older generator refuses a profile row naming a new preset in any
		// mode.
		{"max profile row with leftover new preset", "http", dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{
			{Name: "unshaped", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "max", Preset: "lte"}},
		}}},
		{"custom profile row with leftover new preset", "http", dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{
			{Name: "wired", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "custom", BandwidthKbps: 2000, Preset: "5g_sub6"}},
		}}},
		// The script block's rates are layered under a shaping profile row.
		{"max script rates under a preset profile row", "browser", dsl.WebRuntimeConfig{
			NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "max", DownloadKbps: 1600},
			NetworkProfiles: []dsl.NetworkProfileWeight{
				{Name: "office", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "dsl"}},
			},
		}},
	}
	for _, tc := range gated {
		t.Run(tc.name, func(t *testing.T) {
			group := TestGroup{Name: "users", Protocol: tc.protocol, VUsers: 10, script: networkLinksTestScript(tc.protocol, tc.web)}
			if required := groupRequiredRuntimeFeature(group); !strings.Contains(required, dsl.FeatureNetworkLinksV1) {
				t.Fatalf("required feature = %q, want %s", required, dsl.FeatureNetworkLinksV1)
			}
			if target := chooseGeneratorTargetForGroup(group, oldLoads, []string{"gen-old"}, nil, oldOnly, nil); target != "" {
				t.Fatalf("placed on %q, a generator without %s", target, dsl.FeatureNetworkLinksV1)
			}
			if target := chooseGeneratorTargetForGroup(group, loads, []string{"gen-old", "gen-new"}, nil, both, nil); target != "gen-new" {
				t.Fatalf("placed on %q, want gen-new", target)
			}
			specs := []generatorTargetSpec{{Address: "gen-old", Protocols: []string{"http", "browser"}}}
			if message := generatorPlacementRejectionMessage(group, oldLoads, specs, nil); !strings.Contains(message, "gen-old does not advertise required runtime feature") || !strings.Contains(message, dsl.FeatureNetworkLinksV1) {
				t.Fatalf("rejection = %q, want the generator and %s named", message, dsl.FeatureNetworkLinksV1)
			}
		})
	}

	legacy := []struct {
		name     string
		protocol string
		web      dsl.WebRuntimeConfig
	}{
		{"no shaping", "http", dsl.WebRuntimeConfig{}},
		{"http old preset", "http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "10mbps"}}},
		{"http symmetric bandwidth", "http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "custom", BandwidthKbps: 1536, LatencyMs: 40}}},
		{"browser old preset", "browser", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "56k"}}},
		{"old profile rows", "http", dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{
			{Name: "slow", Weight: 30, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Preset: "t1"}},
			{Name: "fast", Weight: 70, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "custom", BandwidthKbps: 20000}},
		}}},
		// Values left over from another mode (the mode select keeps them)
		// gate only where the mode still applies them.
		{"max with leftover new preset and rates", "browser", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "max", Preset: "3g", DownloadKbps: 1600, UploadKbps: 768}}},
		{"custom with leftover new preset", "http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "custom", Preset: "lte", BandwidthKbps: 2000, LatencyMs: 40}}},
		{"max profile row with leftover rates", "http", dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{
			{Name: "unshaped", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "max", DownloadKbps: 1600, UploadKbps: 768}},
		}}},
		{"max script rates under a max profile row", "browser", dsl.WebRuntimeConfig{
			NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "max", UploadKbps: 768},
			NetworkProfiles: []dsl.NetworkProfileWeight{
				{Name: "unshaped", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Mode: "max"}},
			},
		}},
	}
	for _, tc := range legacy {
		t.Run(tc.name, func(t *testing.T) {
			group := TestGroup{Name: "users", Protocol: tc.protocol, VUsers: 10, script: networkLinksTestScript(tc.protocol, tc.web)}
			if required := groupRequiredRuntimeFeature(group); strings.Contains(required, dsl.FeatureNetworkLinksV1) {
				t.Fatalf("required feature = %q, want no %s", required, dsl.FeatureNetworkLinksV1)
			}
			if target := chooseGeneratorTargetForGroup(group, oldLoads, []string{"gen-old"}, nil, oldOnly, nil); target != "gen-old" {
				t.Fatalf("placed on %q, want gen-old", target)
			}
		})
	}
}

// A scenario or group override that adds a direction rate or a new preset to
// a script that uses only the old settings gates the effective script.
func TestNetworkLinksFeatureFollowsRuntimeOverrides(t *testing.T) {
	script := networkLinksTestScript("http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "dsl"}})
	if required := groupRequiredRuntimeFeature(TestGroup{Protocol: "http", script: script}); strings.Contains(required, dsl.FeatureNetworkLinksV1) {
		t.Fatalf("base script required %q", required)
	}
	for _, override := range []*RuntimeSettingsOverride{
		{WebRuntime: &dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "5g_sub6"}}},
		{WebRuntime: &dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "custom", DownloadKbps: 1600, UploadKbps: 768}}},
		{WebRuntime: &dsl.WebRuntimeConfig{NetworkProfiles: []dsl.NetworkProfileWeight{{Name: "fiber", Weight: 1, NetworkSimulationConfig: dsl.NetworkSimulationConfig{Preset: "fiber"}}}}},
	} {
		effective := networkLinksTestScript("http", script.Config.WebRuntime)
		if err := applyRuntimeOverrides(effective, override); err != nil {
			t.Fatalf("apply: %v", err)
		}
		if required := groupRequiredRuntimeFeature(TestGroup{Protocol: "http", script: effective}); !strings.Contains(required, dsl.FeatureNetworkLinksV1) {
			t.Fatalf("override %+v: required feature = %q, want %s", override.WebRuntime, required, dsl.FeatureNetworkLinksV1)
		}
	}
}

// The built test group carries the effective script, so a group override
// set at test creation is what placement gates on.
func TestNetworkLinksFeatureOnCreatedGroupWithOverride(t *testing.T) {
	sut := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(sut.Close)
	runner := NewTestRunner(10, NewHub(), nil)
	script := networkLinksTestScript("http", dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "dsl"}})
	script.ID = "network-links-script"
	script.Config.BaseURL = sut.URL
	if _, err := runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	create := func(override *RuntimeSettingsOverride) TestGroup {
		t.Helper()
		created, err := runner.CreateTest(CreateTestRequest{
			Name:     "network links",
			Duration: "1m",
			Groups:   []CreateGroupEntry{{Name: "G1", ScriptID: script.ID, VUsers: 1, RuntimeSettings: override}},
		})
		if err != nil {
			t.Fatalf("create test: %v", err)
		}
		return created.Groups[0]
	}
	if required := groupRequiredRuntimeFeature(create(nil)); strings.Contains(required, dsl.FeatureNetworkLinksV1) {
		t.Fatalf("old preset required %q", required)
	}
	group := create(&RuntimeSettingsOverride{
		OverrideFields: []string{"web_runtime.network_simulation"},
		WebRuntime:     &dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "3g"}},
	})
	if required := groupRequiredRuntimeFeature(group); !strings.Contains(required, dsl.FeatureNetworkLinksV1) {
		t.Fatalf("3g override: required feature = %q, want %s", required, dsl.FeatureNetworkLinksV1)
	}
}

// featureEvacuationRun is a running test whose group "users" (2 VUsers) ran
// on gen-a, which is lost, with the given survivors to evacuate it to.
func featureEvacuationRun(t *testing.T, id string, execGen uint64, script *dsl.Script, survivors map[string]generatorClient) (*TestRunner, *distributedExecutionBackend, *ManagedTest) {
	t.Helper()
	const leaseTTL = time.Second
	source := &deadSourceEvacuationClient{evacuationFakeGeneratorClient: newEvacuationFakeGeneratorClient("gen-a")}
	targets := []string{"gen-a"}
	for target := range survivors {
		targets = append(targets, target)
	}
	sort.Strings(targets[1:])
	backend := newDistributedExecutionBackend(targets, 750*time.Millisecond, func(_ context.Context, target string) (generatorClient, error) {
		if client, ok := survivors[target]; ok {
			return client, nil
		}
		return nil, fmt.Errorf("lost generator %q is unreachable", target)
	})
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	started := time.Now()
	test := &ManagedTest{
		ID:           id,
		Name:         "Evacuation features",
		Status:       "RUNNING",
		Duration:     time.Minute,
		StartedAt:    &started,
		executionCtx: runCtx,
		cancel:       cancel,
		Assignment:   &GeneratorAssignmentSettings{TolerateGeneratorLoss: true},
		Groups:       []TestGroup{{Name: "users", ScriptID: script.ID, ScriptName: script.Name, Protocol: script.Protocol, VUsers: 2, script: script}},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards:            map[string][]GeneratorShardSummary{"users": {{Group: "users", Target: "gen-a", VUsers: 2}}},
			remoteClientsByTarget:        map[string]generatorClient{"gen-a": source},
			remoteMetricsStreamsByTarget: make(map[string]*generatorrpc.MetricsStream),
			remoteMetricsBatchesByTarget: make(map[string]generatorrpc.MetricsBatch),
			remoteTargetStates:           map[string]string{"gen-a": "RUNNING"},
			remoteLifecycleCtx:           runCtx,
			remoteActivated:              true,
		},
		executionBackend: backend,
	}
	h := NewHub()
	go h.Run()
	t.Cleanup(h.Stop)
	tr := NewTestRunner(1, h, nil)
	tr.tests[test.ID] = test
	configureEvacuationExecutionLease(tr, test, execGen, fmt.Sprintf("loss-evacuation/%d", execGen), leaseTTL)
	leaseCtx, stopLeaseRenewal := context.WithCancel(context.Background())
	go func() {
		ticker := time.NewTicker(leaseTTL / 10)
		defer ticker.Stop()
		for {
			select {
			case <-leaseCtx.Done():
				return
			case <-ticker.C:
				tr.leadership.mu.Lock()
				tr.leadership.localLeaseDeadline = time.Now().Add(leaseTTL)
				tr.leadership.mu.Unlock()
			}
		}
	}()
	t.Cleanup(stopLeaseRenewal)
	return tr, backend, test
}

// Evacuation moves a group to a survivor that advertises every runtime
// feature the group needs, even when an older survivor has more room, and
// refuses when no survivor advertises them. The same applies to
// network_links_v1 and transaction_sla_v1.
func TestEvacuationChoosesSurvivorWithGroupRuntimeFeatures(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_GENERATOR_ARCHIVE_MIN_FREE_BYTES", "1")
	sut := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(sut.Close)
	threshold := 1500.0
	cases := []struct {
		name    string
		feature string
		script  *dsl.Script
	}{
		{"network_links_v1", dsl.FeatureNetworkLinksV1, &dsl.Script{
			ID: "evac-network-links", Name: "Mobile link", Protocol: "http",
			Config:  dsl.ScriptConfig{BaseURL: sut.URL, WebRuntime: dsl.WebRuntimeConfig{NetworkSimulation: dsl.NetworkSimulationConfig{Mode: "preset", Preset: "4g"}}},
			Actions: []dsl.Action{{Name: "home", Type: "GET", Target: "/"}},
		}},
		{"transaction_sla_v1", dsl.FeatureTransactionSLAV1, &dsl.Script{
			ID: "evac-transaction-sla", Name: "Checkout", Protocol: "http",
			Config: dsl.ScriptConfig{BaseURL: sut.URL, TransactionSLA: &dsl.TransactionSLAConfig{
				Transactions: map[string]dsl.TransactionSLATarget{"Checkout": {ThresholdMs: &threshold}},
			}},
			Actions: []dsl.Action{dsl.TransactionMarker("Checkout", true), {Name: "home", Type: "GET", Target: "/"}, dsl.TransactionMarker("Checkout", false)},
		}},
	}
	for index, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if required := groupRequiredRuntimeFeature(TestGroup{Protocol: "http", script: tc.script}); !strings.Contains(required, tc.feature) {
				t.Fatalf("required feature = %q, want %s", required, tc.feature)
			}
			generation := uint64(120 + 2*index)

			// gen-old has more room but lacks the feature: gen-new is chosen.
			tr, backend, test := featureEvacuationRun(t, "evac-"+tc.name+"-mixed", generation, tc.script, map[string]generatorClient{
				"gen-old": dialFeatureStrippedTestPeer(t, "gen-old-"+tc.name, 50, tc.feature),
				"gen-new": dialFeatureStrippedTestPeer(t, "gen-new-"+tc.name, 10, ""),
			})
			impacts, err := backend.evacuateGenerator(tr, test, "gen-a", false, true)
			if err != nil {
				t.Fatalf("evacuation with an upgraded survivor: %v", err)
			}
			if len(impacts) != 1 || impacts[0].Refused || len(impacts[0].ToShards) != 1 || impacts[0].ToShards[0].Target != "gen-new" {
				t.Fatalf("impacts = %+v, want the group moved to gen-new", impacts)
			}

			// Only an older survivor: the evacuation is refused, naming the
			// feature, before anything is staged.
			tr, backend, test = featureEvacuationRun(t, "evac-"+tc.name+"-old", generation+1, tc.script, map[string]generatorClient{
				"gen-old": dialFeatureStrippedTestPeer(t, "gen-only-old-"+tc.name, 50, tc.feature),
			})
			impacts, err = backend.evacuateGenerator(tr, test, "gen-a", false, true)
			if err == nil || !strings.Contains(err.Error(), "advertises the runtime features the group requires") || !strings.Contains(err.Error(), tc.feature) {
				t.Fatalf("evacuation onto an older survivor only: err = %v, want a refusal naming %s", err, tc.feature)
			}
			if len(impacts) != 1 || !impacts[0].Refused || len(impacts[0].ToShards) != 0 {
				t.Fatalf("impacts = %+v, want one refused impact", impacts)
			}
		})
	}
}
