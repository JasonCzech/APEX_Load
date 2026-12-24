package api

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestWorkloadGroupDescribesPlannedLoad(t *testing.T) {
	tps := 40.0
	open := &dsl.Script{Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{WorkloadModel: "open"}, Pacing: dsl.PacingConfig{Type: "tps", TPS: 20}}}
	closed := &dsl.Script{Config: dsl.ScriptConfig{Pacing: dsl.PacingConfig{Type: "fixed_interval", IntervalMs: 1000}}}
	tests := []struct {
		name   string
		group  TestGroup
		script *dsl.Script
		model  string
		unit   string
		levels []float64
	}{
		{name: "plain closed group", group: TestGroup{Name: "g", VUsers: 25}, script: closed, model: rca.ArrivalClosed, unit: rca.LoadUnitVUsers, levels: []float64{25}},
		{
			name: "staged closed group drops ramp-down and repeated targets",
			group: TestGroup{Name: "g", VUsers: 100, Stages: []storage.LoadStage{
				{Type: "ramp_up", Duration: "1m", TargetVUsers: 50}, {Type: "hold", Duration: "5m", TargetVUsers: 50},
				{Type: "ramp_up", Duration: "1m", TargetVUsers: 100}, {Type: "hold", Duration: "5m", TargetVUsers: 100},
				{Type: "ramp_down", Duration: "1m"},
			}},
			script: closed, model: rca.ArrivalClosed, unit: rca.LoadUnitVUsers, levels: []float64{50, 100},
		},
		{name: "open arrival rate", group: TestGroup{Name: "g"}, script: open, model: rca.ArrivalOpen, unit: rca.LoadUnitTPS, levels: []float64{20}},
		{
			name:   "goal-oriented rate stages",
			group:  TestGroup{Name: "g", VUsers: 10, Stages: []storage.LoadStage{{Type: "hold", Duration: "5m", TargetTPS: &tps}}},
			script: closed, model: rca.ArrivalClosed, unit: rca.LoadUnitTPS, levels: []float64{40},
		},
		{name: "derived without the compiled script", group: TestGroup{Name: "g", VUsers: 25}, model: rca.ArrivalUnknown, unit: rca.LoadUnitVUsers, levels: []float64{25}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := workloadGroup(tt.group, tt.script, nil)
			if got.ArrivalModel != tt.model || got.Unit != tt.unit || !reflect.DeepEqual(got.Levels, tt.levels) {
				t.Fatalf("group = %+v, want %s %s %v", got, tt.model, tt.unit, tt.levels)
			}
		})
	}
	// The open model's rate is its offered load, so pacing never repeats it.
	if strings.Contains(workloadGroup(TestGroup{Name: "g"}, open, nil).Pacing, `"tps":20`) {
		t.Fatal("open pacing policy repeats the offered rate")
	}
}

func TestCaptureBaselineComparisonMetadataFreezesWorkload(t *testing.T) {
	script := &dsl.Script{Name: "API", Protocol: "http", Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{WorkloadModel: "open"}, Pacing: dsl.PacingConfig{Type: "tps", TPS: 15}}}
	groups := []TestGroup{{Name: "api", Protocol: "http", script: script}}
	p := RunArchiveProvenance{Groups: groups}
	captureBaselineComparisonMetadata(&p, &ManagedTest{Groups: groups})
	if p.Workload == nil || p.Workload.Source != rca.WorkloadKeyFrozen || !p.Workload.Recorded() || p.Workload.RuntimeDigest == "" {
		t.Fatalf("workload = %+v", p.Workload)
	}
	group := p.Workload.Groups["api"]
	if group.ArrivalModel != rca.ArrivalOpen || !reflect.DeepEqual(group.Levels, []float64{15}) || group.ScriptDigest == "" {
		t.Fatalf("api group = %+v", group)
	}
}

func TestBaselineComparisonQualifiesWorkload(t *testing.T) {
	server, store := baselineTestServer(t)
	current := comparisonArchiveFixture(t, server, store, "current", 200, 150)
	baseline := comparisonArchiveFixture(t, server, store, "baseline", 100, 100)
	request := BaselineComparisonRequest{BaselineIDs: []string{baseline.ID}, Population: "transaction"}
	p := defaultBaselineComparisonPolicy()
	a, err := server.readBaselineComparisonRun(context.Background(), current, request, p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := server.readBaselineComparisonRun(context.Background(), baseline, request, p)
	if err != nil {
		t.Fatal(err)
	}
	// Archives from before keys were frozen get a derived key: the load matches,
	// but the arrival model and scripts cannot be confirmed.
	legacy := compareBaselineRuns(a, []*baselineComparisonRun{b}, request, p)
	got := legacy.Workload.Baselines[baseline.ID]
	if got.Status != rca.BaselinePartial || !reflect.DeepEqual(got.Reasons, []string{rca.ReasonArrivalModelUnrecorded, rca.ReasonScriptUnrecorded}) {
		t.Fatalf("legacy qualification = %+v", got)
	}
	if got.AchievedThroughput == nil {
		t.Fatal("achieved throughput not reported")
	}
	if legacy.Workload.Current.Population != "transaction" || legacy.Workload.Current.Source != rca.WorkloadKeyDerived {
		t.Fatalf("current workload = %+v", legacy.Workload.Current)
	}

	frozen := func(run *baselineComparisonRun, pacing string) {
		key := &rca.WorkloadKey{Version: rca.WorkloadKeyVersion, Source: rca.WorkloadKeyFrozen, RuntimeDigest: "v1:runtime", Groups: map[string]rca.WorkloadGroup{}}
		for _, name := range []string{"checkout", "search"} {
			key.Groups[name] = rca.WorkloadGroup{ArrivalModel: rca.ArrivalClosed, Unit: rca.LoadUnitVUsers, Levels: []float64{100}, Pacing: pacing, ScriptDigest: "v1:" + name}
		}
		initial := *run.manifest.InitialProvenance
		initial.Workload = key
		run.manifest.InitialProvenance = &initial
	}
	frozen(a, "fixed_interval:1000")
	frozen(b, "fixed_interval:1000")
	if got := compareBaselineRuns(a, []*baselineComparisonRun{b}, request, p).Workload.Baselines[baseline.ID]; got.Status != rca.BaselineQualified {
		t.Fatalf("same frozen workload = %+v", got)
	}
	frozen(b, "fixed_interval:2000")
	paced := compareBaselineRuns(a, []*baselineComparisonRun{b}, request, p)
	if got := paced.Workload.Baselines[baseline.ID]; got.Status != rca.BaselinePartial || !reflect.DeepEqual(got.Reasons, []string{rca.ReasonPacingChanged}) {
		t.Fatalf("different pacing = %+v", got)
	}
	// The block is additive: row qualifications and findings are untouched.
	for _, row := range paced.Transactions {
		for _, reason := range row.Baselines[baseline.ID].Qualification {
			if strings.Contains(reason, "pacing") {
				t.Fatalf("workload reason leaked into row qualification: %v", row.Baselines[baseline.ID].Qualification)
			}
		}
	}
	if !reflect.DeepEqual(paced.Findings, legacy.Findings) {
		t.Fatal("workload qualification changed the findings")
	}

	// Group mappings rename baseline groups before comparison.
	p.GroupMappings = map[string]string{baseline.ID + "/search": "lookup", current.ID + "/search": "lookup"}
	mapped := comparisonWorkloadKey(b, p.GroupMappings, "transaction")
	if _, ok := mapped.Groups["lookup"]; !ok || len(mapped.Groups) != 2 {
		t.Fatalf("mapped groups = %v", mapped.Groups)
	}
}

func TestAchievedComparisonTPSWeightsActiveIntervals(t *testing.T) {
	start := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	summaries := comparisonSummaries(start, []int{10, 10, 0, 10})
	for i, tps := range []float64{10, 20, 500, 30} {
		summaries[i].TPS = tps
	}
	// The idle interval is excluded; the three active 5-second intervals average.
	if got := achievedComparisonTPS(summaries, start); got != 20 {
		t.Fatalf("achieved TPS = %v, want 20", got)
	}
	if got := achievedComparisonTPS(nil, start); got != 0 {
		t.Fatalf("empty achieved TPS = %v", got)
	}
}

func TestWorkloadRuntimeDigestFollowsGroupMappings(t *testing.T) {
	runtime := &RuntimeSettingsOverride{Log: &dsl.LogConfig{Level: "debug"}}
	run := func(id, group string) *baselineComparisonRun {
		r := &baselineComparisonRun{identity: BaselineRunIdentity{ID: id}}
		r.manifest = &RunArchiveManifest{Provenance: RunArchiveProvenance{Groups: []TestGroup{{Name: group, VUsers: 10, RuntimeSettings: runtime}}}}
		return r
	}
	current, baseline := run("current", "checkout-v2"), run("baseline", "checkout")
	mappings := map[string]string{"baseline/checkout": "checkout-v2"}
	got := rca.QualifyBaseline(comparisonWorkloadKey(current, mappings, "transaction"), comparisonWorkloadKey(baseline, mappings, "transaction"))
	for _, reason := range got.Reasons {
		if reason == rca.ReasonConfigChanged {
			t.Fatalf("a renamed group with identical runtime settings reported %v", got.Reasons)
		}
	}
	// Without the mapping the groups are different groups, and so is the config.
	got = rca.QualifyBaseline(comparisonWorkloadKey(current, nil, "transaction"), comparisonWorkloadKey(baseline, nil, "transaction"))
	if !slicesContains(got.Reasons, rca.ReasonConfigChanged) {
		t.Fatalf("unmapped groups = %v, want config_changed", got.Reasons)
	}
}

// A run archived before the capabilities' device was masked is compared with
// one archived since: the same setup shows no difference.
func TestCapabilityDeviceInAnOlderArchiveIsNoDifference(t *testing.T) {
	capabilities := func(udid string) *RuntimeSettingsOverride {
		named := ipadCapabilities()
		named["udid"], named["appium:options"] = udid, map[string]any{"udid": udid}
		return &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: named}, OverrideFields: []string{"appium.capabilities"}}
	}
	script := &dsl.Script{Protocol: "appium", Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{Capabilities: ipadCapabilities()}}}
	run := func(id, udid, provider string) *baselineComparisonRun {
		provenance := RunArchiveProvenance{
			ScenarioID: "s", RuntimeSettings: capabilities(udid),
			Groups: []TestGroup{{Name: "iPads", Protocol: "appium", VUsers: 1, DeviceProvider: provider, RuntimeSettings: capabilities(udid)}},
		}
		initial := provenance
		// An archive without the provider is older than the mask.
		if provider != "" {
			provenance, initial = maskRunArchiveProvenance(provenance), maskRunArchiveProvenance(provenance)
		}
		return &baselineComparisonRun{identity: BaselineRunIdentity{ID: id}, manifest: &RunArchiveManifest{Provenance: provenance, InitialProvenance: &initial}}
	}
	digest := func(r *baselineComparisonRun) string {
		return comparisonWorkloadKey(r, nil, "transaction").RuntimeDigest
	}
	runtimeFields := func(a, b *baselineComparisonRun) []string {
		var fields []string
		for _, difference := range baselineSetupDifferences(a, b) {
			if strings.Contains(strings.ToLower(difference.Field), "runtime") || strings.Contains(difference.Field, "configuration changes") {
				fields = append(fields, difference.Field)
			}
		}
		return fields
	}
	now, older := run("now", markerUDID, "generic"), run("older", markerUDID, "")
	if digest(now) != digest(older) {
		t.Error("the same setup has two runtime digests")
	}
	if fields := runtimeFields(now, older); len(fields) != 0 {
		t.Errorf("the same setup differs in %q", fields)
	}
	other := run("other", "00008120-000C1D2E3F4A5B6C", "generic")
	if digest(other) == digest(older) || len(runtimeFields(other, older)) == 0 {
		t.Error("another iPad is no difference")
	}

	fingerprint := func(provider string, devices int) string {
		p := RunArchiveProvenance{Groups: []TestGroup{{Name: "iPads", Protocol: "appium", VUsers: 1, DeviceCount: devices, DeviceProvider: provider}}}
		captureBaselineComparisonMetadata(&p, &ManagedTest{Groups: []TestGroup{{Name: "iPads", script: script}}})
		if p.Groups[0].DeviceProvider != provider {
			t.Fatalf("the record lost its provider: %+v", p.Groups[0])
		}
		return p.ComparisonFingerprint
	}
	if fingerprint("local", 0) != fingerprint("", 0) {
		t.Error("the provider of a group without a list changes the fingerprint")
	}
	if fingerprint("local", 1) == fingerprint("", 1) {
		t.Error("the provider of a device list left the fingerprint")
	}
}

// A cloud's device name is a model name and stays readable, but an older
// archive does not say that its group ran on a cloud.
func TestCloudDeviceNameInAnOlderArchiveIsNoDifference(t *testing.T) {
	row := func(model string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: map[string]any{"platformName": "Android", "appium:deviceName": model}}, OverrideFields: []string{"appium.capabilities"}}
	}
	for name, tc := range map[string]struct{ onGroup, onRun bool }{"group": {onGroup: true}, "run": {onRun: true}} {
		t.Run(name, func(t *testing.T) {
			run := func(id, model, provider string) *baselineComparisonRun {
				provenance := RunArchiveProvenance{ScenarioID: "s", Groups: []TestGroup{{Name: "Phones", Protocol: "appium", VUsers: 1, DeviceProvider: provider}}}
				if tc.onGroup {
					provenance.Groups[0].RuntimeSettings = row(model)
				}
				if tc.onRun {
					provenance.RuntimeSettings = row(model)
				}
				if provider != "" {
					provenance = maskRunArchiveProvenance(provenance)
				}
				initial := provenance
				return &baselineComparisonRun{identity: BaselineRunIdentity{ID: id}, manifest: &RunArchiveManifest{Provenance: provenance, InitialProvenance: &initial}}
			}
			compare := func(a, b *baselineComparisonRun) (sameDigest bool, fields []string) {
				for _, difference := range baselineSetupDifferences(a, b) {
					if strings.Contains(strings.ToLower(difference.Field), "runtime") || strings.Contains(difference.Field, "configuration changes") {
						fields = append(fields, difference.Field)
					}
				}
				return comparisonWorkloadKey(a, nil, "transaction").RuntimeDigest == comparisonWorkloadKey(b, nil, "transaction").RuntimeDigest, fields
			}
			now := run("now", "Samsung Galaxy S24", "browserstack")
			if same, fields := compare(now, run("older", "Samsung Galaxy S24", "")); !same || len(fields) != 0 {
				t.Errorf("the same setup: one digest %v, differs in %q", same, fields)
			}
			if same, fields := compare(now, run("other", "Google Pixel 8", "")); same || len(fields) == 0 {
				t.Errorf("another model: one digest %v, differs in %q", same, fields)
			}
		})
	}
}

// A stored fingerprint cannot be taken again, so a device that a row names is
// in it as older archives have it, while the record itself shows a tag.
func TestFingerprintKeepsItsFormOverCapabilities(t *testing.T) {
	row := func() *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: ipadCapabilities()}, OverrideFields: []string{"appium.capabilities"}}
	}
	script := &dsl.Script{Protocol: "appium", Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{Capabilities: ipadCapabilities()}}}
	provenance := buildRunArchiveProvenanceFromSnapshot(&ManagedTest{
		RuntimeSettings: row(),
		Groups:          []TestGroup{{Name: "iPads", Protocol: "appium", VUsers: 1, DeviceProvider: "local", RuntimeSettings: row(), script: script}},
	})
	if recorded, err := json.Marshal([]any{provenance.RuntimeSettings, provenance.Groups}); err != nil || strings.Contains(string(recorded), markerUDID) {
		t.Fatalf("the record holds the udid: %s, %v", recorded, err)
	}
	group := provenance.Groups[0]
	group.DeviceProvider, group.RuntimeSettings = "", maskRuntimeSettings(row())
	want := comparisonDigest(struct {
		Groups  []TestGroup
		Runtime any
		Scripts map[string]string
	}{[]TestGroup{group}, maskRuntimeSettings(row()), map[string]string{"iPads": provenance.Workload.Groups["iPads"].ScriptDigest}})
	if provenance.ComparisonFingerprint != want {
		t.Errorf("fingerprint %s, an older archive's %s", provenance.ComparisonFingerprint, want)
	}
}

func slicesContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestWorkloadRuntimeDigestComparesWhatRowsApply(t *testing.T) {
	digest := func(row *RuntimeSettingsOverride) string {
		return workloadRuntimeDigest(&RunArchiveProvenance{Groups: []TestGroup{{Name: "g", RuntimeSettings: row}}}, nil)
	}
	row := func(timeout int, fields ...string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{
			HTTP:           &dsl.HTTPConfig{RequestTimeoutMs: timeout},
			Log:            &dsl.LogConfig{Level: "debug"},
			OverrideFields: fields,
		}
	}
	v1 := digest(row(5000))
	withPacing := row(5000, "http", "log", "pacing.type")
	withPacing.Pacing = &dsl.PacingConfig{Type: "fixed_interval", IntervalMs: 1000}
	for name, other := range map[string]*RuntimeSettingsOverride{
		"partial equivalent": row(5000, "http", "log"),
		"paths reordered":    row(5000, "log", "http"),
		"pacing path added":  withPacing,
	} {
		if got := digest(other); got != v1 {
			t.Errorf("%s digest = %s, want the v1 row's %s", name, got, v1)
		}
	}
	if got := digest(row(6000, "http", "log")); got == v1 {
		t.Fatal("a row with a different request timeout digests the same")
	}
	// A whole section and a leaf apply differently, so they stay distinct.
	if got := digest(row(5000, "http.request_timeout_ms", "log")); got == v1 {
		t.Fatal("a leaf path digests the same as its whole section")
	}
	pacingOnly := &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_interval", IntervalMs: 1000}, ThinkTime: &dsl.ThinkTimeConfig{Type: "ignore"}}
	if got, none := digest(pacingOnly), digest(nil); got != none {
		t.Fatalf("pacing-only row digest = %s, want the no-row digest %s", got, none)
	}
	partialPacingOnly := &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{TPS: 5}, OverrideFields: []string{"pacing.tps"}}
	if got, none := digest(partialPacingOnly), digest(nil); got != none {
		t.Fatalf("partial pacing-only row digest = %s, want the no-row digest %s", got, none)
	}
}

func TestDerivedWorkloadGroupReadsOnlyAppliedPaths(t *testing.T) {
	// A partial row listing only pacing.tps does not apply the open workload
	// model it happens to carry, so the arrival model stays unknown.
	partial := &RuntimeSettingsOverride{
		Pacing:         &dsl.PacingConfig{Type: "tps", TPS: 10},
		RunLogic:       &dsl.RunLogicConfig{WorkloadModel: "open"},
		OverrideFields: []string{"pacing.tps"},
	}
	if got := workloadGroup(TestGroup{Name: "g", VUsers: 5, RuntimeSettings: partial}, nil, nil); got.ArrivalModel != rca.ArrivalUnknown {
		t.Fatalf("partial row arrival model = %s, want unknown", got.ArrivalModel)
	}
	// The scenario row's open model applies beneath a group's pacing.
	root := &RuntimeSettingsOverride{RunLogic: &dsl.RunLogicConfig{WorkloadModel: "open"}, OverrideFields: []string{"run_logic.workload_model"}}
	group := &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "tps", TPS: 10}, OverrideFields: []string{"pacing"}}
	got := workloadGroup(TestGroup{Name: "g", VUsers: 5, RuntimeSettings: group}, nil, root)
	if got.ArrivalModel != rca.ArrivalOpen || !reflect.DeepEqual(got.Levels, []float64{10}) {
		t.Fatalf("layered row group = %+v, want open at 10 TPS", got)
	}
	// A v1 row keeps whole-section reads.
	v1 := &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "tps", TPS: 10}, RunLogic: &dsl.RunLogicConfig{WorkloadModel: "open"}}
	if got := workloadGroup(TestGroup{Name: "g", VUsers: 5, RuntimeSettings: v1}, nil, nil); got.ArrivalModel != rca.ArrivalOpen {
		t.Fatalf("v1 row arrival model = %s, want open", got.ArrivalModel)
	}
}
