package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

// scenarioRun archives a valid run of the checkout, hours before rca-run, which
// met its SLA. It spent extra ms on every checkout outside its requests.
func scenarioRun(t *testing.T, server *Server, store *storage.SQLiteStore, id, scenario string, hours int, extra float64, set func(*RunArchiveManifest)) {
	t.Helper()
	steps := checkoutSteps(60)
	steps[1].ms = func(i int) float64 { return 60 + float64((i*7+hours)%5) }
	shift := -time.Duration(hours) * time.Hour
	start, end := exemplarFixtureStart.Add(shift), exemplarFixtureStart.Add(shift+6*time.Minute)
	row := &storage.TestRecord{ID: id, Name: id, ProjectID: storage.DefaultProjectID, ScenarioID: scenario, Status: "COMPLETE", Groups: []any{}, StartTime: start, EndTime: &end,
		InitialProvenance: map[string]any{"run_incarnation": "incarnation-" + id}}
	// How a run began is kept from its first save.
	if err := store.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	row.ApplicationID = stored.ApplicationID
	record := checkoutArchiveFixture(t, server, store, id, steps)
	var rows []TransactionEvent
	if err := forEachArchiveTransactionContext(context.Background(), record, func(tx *TransactionEvent) error {
		moved := *tx
		moved.Timestamp = tx.Timestamp.Add(shift)
		if tx.ActionName == "Checkout" {
			moved.DurationMs += extra
		}
		rows = append(rows, moved)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	summaries, samples := secondWindows(360), generatorSamples(360, func(_ int, s *ResourceSample) { s.Timestamp = s.Timestamp.Add(shift) }, "")
	for i := range summaries {
		summaries[i].Timestamp = summaries[i].Timestamp.Add(shift)
	}
	writeArchiveSidecar(t, record, "transactions.jsonl", rows, func(*RunArchiveManifest) {})
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, func(m *RunArchiveManifest) { m.IntervalSummaryCount = 360 })
	writeArchiveSidecar(t, record, "resource_samples.jsonl", samples, func(m *RunArchiveManifest) {
		m.ResourceSamplesFile, m.ResourceSampleCount = "resource_samples.jsonl", int64(len(samples))
		m.CreatedAt, m.CompletedAt = start, end
		m.SLAEvaluated, m.SLADetails = true, []string{"p95 within its limit"}
		p := &m.Provenance
		p.ProjectID, p.ScenarioID, p.RunIncarnation, p.StartedAt, p.RequestedAt = storage.DefaultProjectID, scenario, "incarnation-"+id, &start, start
		p.ApplicationID, p.Groups = row.ApplicationID, []TestGroup{{Name: "shop", VUsers: 5}}
		p.Workload = &rca.WorkloadKey{Version: rca.WorkloadKeyVersion, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{
			"shop": {ArrivalModel: rca.ArrivalClosed, Unit: rca.LoadUnitVUsers, Levels: []float64{5}, Pacing: "p", ScriptDigest: "v1:script-one", FlowDigest: "v1:flow-one"}}}
		if set != nil {
			set(m)
		}
	})
	if err := store.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(record.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	record.CreatedAt, record.CompletedAt, record.ManifestSHA256 = start, *row.EndTime, sha256BytesHex(manifest)
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	server.runner.archives[id] = record
}

// automaticAnalysis runs the automatic analysis of rca-run and returns it.
func automaticAnalysis(t *testing.T, server *Server, store *storage.SQLiteStore) (*storage.RCAAnalysis, rcaAnalysisPayload) {
	t.Helper()
	t.Setenv(envRCAV2Projects, storage.DefaultProjectID)
	t.Setenv(envRCAAutoAnalyzeProjects, storage.DefaultProjectID)
	server.autoQueueRCAAnalysis("rca-run")
	if ran, err := server.runNextRCAAnalysis(context.Background(), nil); err != nil || !ran {
		t.Fatalf("run: %v %v", ran, err)
	}
	latest, err := store.LatestRCAAnalyses(storage.DefaultProjectID, []string{"rca-run"})
	if err != nil || latest["rca-run"].Latest == nil {
		t.Fatal("nothing queued", err)
	}
	analysis, err := store.GetRCAAnalysis(storage.DefaultProjectID, "rca-run", latest["rca-run"].Latest.ID)
	if err != nil {
		t.Fatal(err)
	}
	payload := rcaAnalysisPayloadOf(analysis)
	if payload.Assessment == nil {
		t.Fatalf("%s %s", analysis.State, payload.Error)
	}
	return analysis, payload
}

func changeFlow(m *RunArchiveManifest) {
	group := m.Provenance.Workload.Groups["shop"]
	group.ScriptDigest, group.FlowDigest = "v1:script-two", "v1:flow-two"
	m.Provenance.Workload.Groups["shop"] = group
}

const secretSetting = "do-not-print-me"

func TestRCAAutomaticBaselineNamesWhatChanged(t *testing.T) {
	setTimeout := func(m *RunArchiveManifest) {
		m.Provenance.RuntimeSettings = &RuntimeSettingsOverride{Env: map[string]string{"CHECKOUT_MODE": secretSetting}, OverrideFields: []string{"env.CHECKOUT_MODE"}}
		m.Provenance.Workload.RuntimeDigest = ""
	}
	for name, tc := range map[string]struct {
		slow       float64
		change     func(*RunArchiveManifest)
		confidence string
		kinds      []string
	}{
		"one script change": {100, changeFlow, rca.ConfidenceMedium, []string{rca.ChangeScript}},
		"two changes":       {100, func(m *RunArchiveManifest) { changeFlow(m); setTimeout(m) }, rca.ConfidenceLow, []string{rca.ChangeScript, rca.ChangeRuntimeSetting}},
		"nothing changed":   {100, nil, "", nil},
		"healthy":           {0, changeFlow, "", []string{rca.ChangeScript}},
	} {
		t.Run(name, func(t *testing.T) {
			server, store := baselineTestServer(t)
			scenarioRun(t, server, store, "rca-run", "scenario", 0, tc.slow, func(m *RunArchiveManifest) {
				if tc.change != nil {
					tc.change(m)
				}
			})
			scenarioRun(t, server, store, "failed", "scenario", 1, 0, func(m *RunArchiveManifest) { m.SLABreached = true })
			scenarioRun(t, server, store, "other", "", 2, 0, nil)
			for i := range 3 {
				scenarioRun(t, server, store, fmt.Sprintf("good-%d", i+1), "scenario", 3+i, 0, nil)
			}
			analysis, payload := automaticAnalysis(t, server, store)
			a, selection := payload.Assessment, payload.BaselineSelection
			if selection == nil || selection.SelectedTestID != "good-1" || len(selection.Rolling) != 3 || selection.InventoryCount != 4 || payload.Request.BaselineTestID != "good-1" ||
				payload.Inputs.Baseline != selection.SelectedDigest || payload.Inputs.BaselineSelection == "" || payload.Inputs.BaselineSet == "" || a.BaselineSelection == nil {
				t.Fatalf("%+v\n%+v", selection, payload.Inputs)
			}
			if !slices.ContainsFunc(selection.Rejected, func(r rca.BrowserCandidateRejection) bool {
				return r.TestID == "failed" && slices.Contains(r.Reasons, rca.ReasonSLANotPassed)
			}) {
				t.Fatalf("%+v", selection.Rejected)
			}
			var kinds []string
			for _, c := range a.Changes {
				kinds = append(kinds, c.Kind)
			}
			if !slices.Equal(kinds, tc.kinds) {
				t.Fatalf("%+v", a.Changes)
			}
			h := rcaHypothesis(a, "change_introduced")
			if tc.confidence == "" && h != nil || tc.confidence != "" && (h == nil || h.Confidence != tc.confidence) {
				t.Fatalf("%+v\n%+v\n%+v", h, a.Hypotheses, a.Limitations)
			}
			if h != nil && !slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.Scope == rca.ScopeLoad && x.Baseline.Runs == 3 }) {
				t.Fatalf("%+v", a.Anomalies)
			}
			view := reportRootCauseFromV2(a, nil)
			text, _ := json.Marshal([]any{payload, view})
			if strings.Contains(string(text), secretSetting) {
				t.Fatal("a runtime setting's value was printed")
			}
			// Asking again, by hand or for the same baseline, is the same question.
			for _, body := range []rcaAnalysisRequest{{}, {BaselineTestID: "good-1"}} {
				again, created, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], body, storage.RCAOriginRequested)
				if err != nil || created || again.ID != analysis.ID {
					t.Fatalf("%v %v", created, err)
				}
			}
			other, created, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{BaselineTestID: "good-2"}, storage.RCAOriginRequested)
			if err != nil || !created || rcaAnalysisPayloadOf(other).BaselineSelection != nil {
				t.Fatalf("an explicit baseline: %v %v", created, err)
			}
		})
	}
}

// Without a baseline to choose, or when choosing fails, the analysis runs and
// says so.
func TestRCAAutomaticAnalysisWithoutABaseline(t *testing.T) {
	for name, tc := range map[string]struct {
		scenario string
		set      func(*RunArchiveManifest)
		others   bool
		status   string
	}{
		"no earlier run":     {"scenario", nil, false, rca.BaselineNoneQualified},
		"no scenario":        {"", nil, true, rca.BaselineScenarioUnrecorded},
		"cannot be verified": {"scenario", func(m *RunArchiveManifest) { m.Provenance.ScenarioID = "another" }, true, rca.BaselineSelectionIncomplete},
		"another load": {"scenario", func(m *RunArchiveManifest) {
			group := m.Provenance.Workload.Groups["shop"]
			group.Levels = []float64{50}
			m.Provenance.Workload.Groups["shop"] = group
		}, true, rca.BaselineNoneQualified},
	} {
		t.Run(name, func(t *testing.T) {
			server, store := baselineTestServer(t)
			scenarioRun(t, server, store, "rca-run", tc.scenario, 0, 0, tc.set)
			if tc.others {
				scenarioRun(t, server, store, "good", "scenario", 2, 0, nil)
			}
			_, payload := automaticAnalysis(t, server, store)
			if payload.BaselineSelection == nil || payload.BaselineSelection.Status != tc.status || payload.Request.BaselineTestID != "" || payload.Inputs.Baseline != "" || !rcaLimitation(payload.Assessment, rca.LimitationNoQualifiedBaseline) {
				t.Fatalf("%+v\n%+v", payload.BaselineSelection, payload.Assessment.Limitations)
			}
		})
	}
}

func TestRCABaselineSelectionFrozenReceipt(t *testing.T) {
	for name, edit := range map[string]func(*rcaAnalysisPayload){
		"unchanged":        func(*rcaAnalysisPayload) {},
		"receipt changed":  func(p *rcaAnalysisPayload) { p.BaselineSelection.InventoryCount++ },
		"runs changed":     func(p *rcaAnalysisPayload) { p.BaselineSelection.Rolling = nil },
		"receipt removed":  func(p *rcaAnalysisPayload) { p.BaselineSelection = nil },
		"baseline changed": func(p *rcaAnalysisPayload) { p.Request.BaselineTestID = "other" },
		"digest changed":   func(p *rcaAnalysisPayload) { p.Inputs.Baseline = "other" },
	} {
		p := rcaAnalysisPayload{BaselineSelection: &rca.RunBaselineSelection{Version: rca.BaselineSelectionVersion, Status: rca.BaselineSelected, SelectedTestID: "base", SelectedDigest: "digest", Rolling: []rca.BaselineRun{{TestID: "base", Digest: "digest"}}}}
		p.Request.BaselineTestID, p.Inputs.Baseline = "base", "digest"
		freezeRCABaselineSelection(&p.Inputs, p.BaselineSelection)
		edit(&p)
		if err := validateRCABaselineSelection(p); (err == nil) != (name == "unchanged") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := validateRCABaselineSelection(rcaAnalysisPayload{}); err != nil {
		t.Fatal(err)
	}
}

// A run made in another environment is no fair comparison, however new.
func TestRCAAutomaticBaselineKeepsToTheEnvironment(t *testing.T) {
	in := func(environment string) func(*RunArchiveManifest) {
		return func(m *RunArchiveManifest) {
			if environment != "" {
				m.Provenance.CI = &RunArchiveCISource{Commit: "aaaaaaaaaaaaaaaa", Environment: environment}
			}
		}
	}
	server, store := baselineTestServer(t)
	scenarioRun(t, server, store, "rca-run", "scenario", 0, 0, in("Production"))
	scenarioRun(t, server, store, "staging", "scenario", 1, 0, in("staging"))
	scenarioRun(t, server, store, "production", "scenario", 2, 0, in("production"))
	scenarioRun(t, server, store, "unrecorded", "scenario", 3, 0, in(""))
	_, payload := automaticAnalysis(t, server, store)
	selection := payload.BaselineSelection
	if selection == nil || selection.SelectedTestID != "production" || len(selection.Rolling) != 2 || len(selection.Rejected) != 1 ||
		selection.Rejected[0].TestID != "staging" || !slices.Equal(selection.Rejected[0].Reasons, []string{rca.ReasonEnvironmentChanged}) {
		t.Fatalf("%+v", selection)
	}
}

func TestRCARunChanges(t *testing.T) {
	base := func() *RunArchiveManifest {
		group := rca.WorkloadGroup{ArrivalModel: rca.ArrivalClosed, Unit: rca.LoadUnitVUsers, Levels: []float64{5}, Pacing: "p", ScriptDigest: "v1:a", FlowDigest: "v1:a"}
		return &RunArchiveManifest{Provenance: RunArchiveProvenance{
			Groups:   []TestGroup{{Name: "shop", LinkedDataPools: []LinkedDataPoolUse{{Dataset: "users", PoolID: "1", PoolName: "Users", RowsRevision: "r1"}}}},
			Workload: &rca.WorkloadKey{Version: 1, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{"shop": group}},
			CI:       &RunArchiveCISource{Commit: "aaaaaaaaaaaaaaaa", Environment: "perf"}, ReleaseID: "r1", Inputs: &RunInputsSnapshot{},
			TrafficProfile: &TrafficProfile{RuntimeTarget: "tps", TargetDuration: "10m", RefreshedAt: time.Unix(1, 0),
				Mappings: []TrafficProfileMapping{{GroupName: "shop", Points: []trafficprofile.RuntimePoint{{Target: 5}}}}},
			GeneratorInventory: []GeneratorInventoryEntry{{Target: "g1", Version: "1.0"}, {Target: "idle", Version: "0.9"}}, GeneratorShards: []GeneratorShardSummary{{Target: "g1"}},
		}}
	}
	group := func(m *RunArchiveManifest, edit func(*rca.WorkloadGroup)) {
		g := m.Provenance.Workload.Groups["shop"]
		edit(&g)
		m.Provenance.Workload.Groups["shop"] = g
	}
	timeout := func(m *RunArchiveManifest) {
		m.Provenance.Groups[0].RuntimeSettings = &RuntimeSettingsOverride{Env: map[string]string{"MODE": secretSetting}, OverrideFields: []string{"env.MODE"}}
		group(m, func(g *rca.WorkloadGroup) { g.ScriptDigest = "v1:b" })
	}
	for name, tc := range map[string]struct {
		edit func(*RunArchiveManifest)
		want string
	}{
		"nothing": {func(*RunArchiveManifest) {}, ""},
		"what the script does": {func(m *RunArchiveManifest) {
			group(m, func(g *rca.WorkloadGroup) { g.ScriptDigest, g.FlowDigest = "v1:b", "v1:b" })
		}, "script shop  a>b"},
		"something else in a script": {func(m *RunArchiveManifest) { group(m, func(g *rca.WorkloadGroup) { g.ScriptDigest = "v1:b" }) }, "script shop  a>b ?"},
		"an unrecorded script":       {func(m *RunArchiveManifest) { group(m, func(g *rca.WorkloadGroup) { g.ScriptDigest = "" }) }, "script shop  unrecorded>unrecorded"},
		"a setting, by its path":     {timeout, "runtime_setting shop env.MODE >"},
		"pacing": {func(m *RunArchiveManifest) {
			group(m, func(g *rca.WorkloadGroup) { g.Pacing, g.ScriptDigest = "q", "v1:b" })
		}, "pacing shop  >"},
		"a commit":                         {func(m *RunArchiveManifest) { m.Provenance.CI.Commit = "bbbbbbbbbbbbbbbb" }, "build run  aaaaaaaaaaaa>bbbbbbbbbbbb"},
		"no commit":                        {func(m *RunArchiveManifest) { m.Provenance.CI = nil }, "build run  aaaaaaaaaaaa>unrecorded"},
		"an environment":                   {func(m *RunArchiveManifest) { m.Provenance.CI.Environment = "stage" }, "environment run  perf>stage"},
		"an environment written otherwise": {func(m *RunArchiveManifest) { m.Provenance.CI.Environment = "Perf" }, ""},
		"the rows and the use of a pool": {func(m *RunArchiveManifest) {
			m.Provenance.Groups[0].LinkedDataPools[0].RowsRevision = "r2"
			m.Provenance.Inputs = &RunInputsSnapshot{Groups: []EffectiveInputsGroup{{Name: "shop", Data: []EffectiveDataNeed{{Alias: "users", Strategy: "random"}}}}}
		}, "data shop users >"},
		"a release":          {func(m *RunArchiveManifest) { m.Provenance.ReleaseID = "" }, "release run  r1>none"},
		"the rows of a pool": {func(m *RunArchiveManifest) { m.Provenance.Groups[0].LinkedDataPools[0].RowsRevision = "r2" }, "data shop users > ?"},
		"another pool": {func(m *RunArchiveManifest) {
			m.Provenance.Groups[0].LinkedDataPools[0].PoolID, m.Provenance.Groups[0].LinkedDataPools[0].PoolName = "2", "Guests"
		}, "data shop users Users>Guests"},
		"a parameter": {func(m *RunArchiveManifest) {
			m.Provenance.Inputs = &RunInputsSnapshot{Groups: []EffectiveInputsGroup{{Name: "shop", Parameters: []EffectiveParameter{{Name: "sku", Effective: dsl.Parameter{Name: "sku", Values: []string{secretSetting}}, OverriddenFields: map[string]string{"values": "run"}}}}}}
		}, "data shop parameter sku >"},
		"one more group": {func(m *RunArchiveManifest) {
			m.Provenance.Groups = append(m.Provenance.Groups, TestGroup{Name: "tiny"})
		}, "workload tiny  absent>present"},
		"a generator": {func(m *RunArchiveManifest) { m.Provenance.GeneratorInventory[0].Version = "1.1" }, "generators run  1 with version 1.0>1 with version 1.1"},
		"an idle one": {func(m *RunArchiveManifest) { m.Provenance.GeneratorInventory[1].Version = "1.1" }, ""},
		"a generator that did not answer": {func(m *RunArchiveManifest) {
			m.Provenance.GeneratorInventory[0].Status, m.Provenance.GeneratorInventory[0].CPULimitCores = "unreachable", 0
		}, "generators run  1 with version 1.0>unrecorded"},
		"a generator that was gone": {func(m *RunArchiveManifest) {
			m.Provenance.GeneratorShards = append(m.Provenance.GeneratorShards, GeneratorShardSummary{Target: "g2"})
		}, "generators run  1 with version 1.0>unrecorded"},
		"how the load came on": {func(m *RunArchiveManifest) {
			g := &m.Provenance.Groups[0]
			g.RampUp, g.RampDown, g.TargetDuration, g.StartOffset, g.Initialization = "10s", "1m", "5m", "30s", "gradual"
		}, "workload shop duration none>5m0s; workload shop initialization none>gradual; workload shop ramp down none>1m0s; workload shop ramp up none>10s; workload shop start offset none>30s"},
		"a few more VUsers": {func(m *RunArchiveManifest) { m.Provenance.Groups[0].VUsers = 1 }, "workload shop VUsers 0>1"},
		"stages": {func(m *RunArchiveManifest) {
			m.Provenance.Groups[0].VUsers, m.Provenance.Groups[0].Stages = 9, []storage.LoadStage{{Type: "ramp", Duration: "1m", TargetVUsers: 9}}
		}, "workload shop VUsers 0>9; workload shop load stages >"},
		"the goal's rate": {func(m *RunArchiveManifest) {
			rate := 5.0
			m.Provenance.GoalConfig = &GoalConfig{TargetAverageTPS: &rate}
		}, "workload run goal >"},
		"the goal's limits": {func(m *RunArchiveManifest) {
			p95 := 500.0
			m.Provenance.GoalConfig = &GoalConfig{P95LatencyMs: &p95}
		}, ""},
		"a traffic profile's targets": {func(m *RunArchiveManifest) { m.Provenance.TrafficProfile.Mappings[0].Points[0].Target = 9 }, "workload run traffic profile >"},
		"a traffic profile derived again": {func(m *RunArchiveManifest) {
			p := m.Provenance.TrafficProfile
			p.RefreshedAt, p.Warnings, p.TargetDuration = time.Unix(9, 0), []string{"a gap was held"}, "600s"
			p.Source.Kind = "file"
			p.Mappings[0].ART = &TrafficProfileART{PeakARTMS: 5}
		}, ""},
		"no traffic profile": {func(m *RunArchiveManifest) { m.Provenance.TrafficProfile = nil }, "workload run traffic profile >"},
		"what a lost generator does": {func(m *RunArchiveManifest) {
			m.Provenance.Assignment = &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto, TolerateGeneratorLoss: true, RecoverySpareVUsers: 5, FailoverPolicy: failoverPolicyContinue}
		}, ""},
		"where generators run": {func(m *RunArchiveManifest) {
			m.Provenance.Assignment = &GeneratorAssignmentSettings{PoolID: "eu", SelectedTargets: []string{"g1"}}
		}, "workload run generator placement >"},
	} {
		current := base()
		tc.edit(current)
		var got []string
		for _, c := range rca.OrderRunChanges(rcaRunChanges(current, base())) {
			line := fmt.Sprintf("%s %s %s %s>%s", c.Kind, c.Scope, c.Subject, c.Before, c.After)
			if c.Uncertain {
				line += " ?"
			}
			got = append(got, line)
		}
		if text := strings.Join(got, "; "); text != tc.want || strings.Contains(text, secretSetting) {
			t.Errorf("%s: %q, want %q", name, text, tc.want)
		}
	}
}

// Placement is compared by where each group's load may go: the run's own counts
// only through the groups it places.
func TestRCARunChangesComparesEffectivePlacement(t *testing.T) {
	type placement struct {
		run    *GeneratorAssignmentSettings
		groups []*GeneratorAssignmentSettings
	}
	at := func(run *GeneratorAssignmentSettings, groups ...*GeneratorAssignmentSettings) placement {
		return placement{run, groups}
	}
	auto := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto}
	hosts := func(targets ...string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, SelectedTargets: targets}
	}
	regions := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeRegionWeighted, RegionWeights: map[string]int{"eu": 1}}
	pool := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, PoolID: "eu", SelectedTargets: []string{"g1"}}
	dedicated := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto, SharingMode: "dedicated"}
	poolOf := func(id string, targets ...string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeSpecificHosts, PoolID: id, SelectedTargets: targets}
	}
	onJava := func(a *GeneratorAssignmentSettings) *GeneratorAssignmentSettings {
		out := *a
		out.JavaHost = &JavaHostAssignmentSettings{ProfileID: "a"}
		return &out
	}
	labelled := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeAuto, RequiredLabels: map[string]string{"disk": "fast"}}
	sharded := hosts("g1", "g2")
	sharded.ShardStrategy = generatorShardStrategyCapacityWeighted
	java := func(profile string) *GeneratorAssignmentSettings {
		return &GeneratorAssignmentSettings{Mode: generatorAssignmentModeInherit, JavaHost: &JavaHostAssignmentSettings{ProfileID: profile}}
	}
	run, shop := []string{"run"}, []string{"shop"}
	for name, tc := range map[string]struct {
		before, after placement
		want          []string
	}{
		"auto where the run weighs regions":     {at(regions, nil), at(regions, auto), shop},
		"auto where the run names hosts":        {at(hosts("g1"), nil), at(hosts("g1"), auto), shop},
		"auto where the run has a pool":         {at(pool, nil), at(pool, auto), shop},
		"no longer auto where the run is":       {at(regions, auto), at(regions, nil), shop},
		"an empty mode inherits":                {at(regions, nil), at(regions, &GeneratorAssignmentSettings{}), nil},
		"auto where the run has none":           {at(nil, nil), at(nil, auto), nil},
		"auto where the run is auto":            {at(auto, nil), at(auto, auto), nil},
		"auto where the run is dedicated":       {at(dedicated, nil), at(dedicated, auto), nil},
		"the run's, which the group inherits":   {at(nil, nil), at(regions, nil), run},
		"the run's, which the group overrides":  {at(hosts("g1"), auto), at(regions, auto), nil},
		"the run's, and the group stays behind": {at(hosts("g1"), nil), at(regions, hosts("g1")), nil},
		"the run's, and the group leaves both":  {at(hosts("g1"), nil), at(regions, auto), run}, // One change, of both.
		"the group's hosts":                     {at(nil, hosts("g1")), at(nil, hosts("g2")), shop},
		"the group's Java hosts":                {at(regions, java("a")), at(regions, java("b")), shop},
		"the run's, which one group overrides":  {at(hosts("g1"), nil, auto), at(regions, nil, auto), shop},
		"the run's, which no group overrides":   {at(hosts("g1"), nil, nil), at(regions, nil, nil), run},
		"the run's, without a group":            {at(hosts("g1")), at(regions), run},
		"dedicated, where the group overrides":  {at(nil, auto), at(dedicated, auto), run},
		"shared, as it was":                     {at(nil, nil), at(&GeneratorAssignmentSettings{SharingMode: "shared"}, nil), nil},
		"Java hosts auto in the run's pool":     {at(pool, java("a")), at(pool, onJava(auto)), nil},
		"Java hosts auto in another pool":       {at(pool, onJava(auto)), at(poolOf("us", "g1"), onJava(auto)), run},
		"Java hosts auto with labels":           {at(pool, java("a")), at(pool, onJava(labelled)), shop},
		"Java hosts auto where regions weigh":   {at(regions, java("a")), at(regions, onJava(auto)), shop},
		"Java hosts named within the pool":      {at(poolOf("eu", "g1", "g2"), java("a")), at(poolOf("eu", "g1", "g2"), onJava(hosts("g1"))), shop},
		"Java hosts named beyond the pool":      {at(pool, onJava(hosts("g1"))), at(pool, onJava(hosts("g1", "g2"))), nil},
		"Java hosts named as the run does":      {at(hosts("g1", "g2"), java("a")), at(hosts("g1", "g2"), onJava(sharded)), nil},
		"other hosts named as the run does":     {at(hosts("g1", "g2"), nil), at(hosts("g1", "g2"), sharded), shop},
	} {
		manifest := func(p placement) *RunArchiveManifest {
			m := &RunArchiveManifest{Provenance: RunArchiveProvenance{Assignment: p.run,
				Workload: &rca.WorkloadKey{Version: 1, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{}}}}
			for i, assignment := range p.groups {
				name := []string{"shop", "till"}[i]
				m.Provenance.Groups = append(m.Provenance.Groups, TestGroup{Name: name, Assignment: assignment})
				m.Provenance.Workload.Groups[name] = rca.WorkloadGroup{ScriptDigest: "v1:a", FlowDigest: "v1:a"}
			}
			return m
		}
		var got []string
		for _, c := range rca.OrderRunChanges(rcaRunChanges(manifest(tc.after), manifest(tc.before))) {
			if c.Subject != "generator placement" {
				t.Errorf("%s: %+v", name, c)
			}
			got = append(got, c.Scope)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A setting is compared as each group applies it, and by itself.
func TestRCARunChangesComparesEffectiveSettings(t *testing.T) {
	number := func(n int) *int { return &n }
	mode := func(value string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{Env: map[string]string{"MODE": value}, OverrideFields: []string{"env.MODE"}}
	}
	several := func(iterations int, level string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{BaseURL: "https://shop.local", Env: map[string]string{"MODE": "a"}, Iterations: number(iterations), LogLevel: level, OverrideFields: []string{"base_url", "env.MODE"}}
	}
	type layers struct {
		run    *RuntimeSettingsOverride
		groups []*RuntimeSettingsOverride
	}
	for name, tc := range map[string]struct {
		before, after layers
		want          []string
	}{
		"moved from the scenario to its only group": {layers{mode("a"), []*RuntimeSettingsOverride{nil}}, layers{nil, []*RuntimeSettingsOverride{mode("a")}}, nil},
		"changed where every group overrides it":    {layers{mode("a"), []*RuntimeSettingsOverride{mode("x"), mode("y")}}, layers{mode("b"), []*RuntimeSettingsOverride{mode("x"), mode("y")}}, nil},
		"changed for the run":                       {layers{mode("a"), []*RuntimeSettingsOverride{nil, nil}}, layers{mode("b"), []*RuntimeSettingsOverride{nil, nil}}, []string{"run env.MODE"}},
		"changed where one group overrides it":      {layers{mode("a"), []*RuntimeSettingsOverride{nil, mode("x")}}, layers{mode("b"), []*RuntimeSettingsOverride{nil, mode("x")}}, []string{"g0 env.MODE"}},
		"changed for a group":                       {layers{nil, []*RuntimeSettingsOverride{mode("a"), nil}}, layers{nil, []*RuntimeSettingsOverride{mode("b"), nil}}, []string{"g0 env.MODE"}},
		"only its iterations":                       {layers{several(10, "info"), []*RuntimeSettingsOverride{nil}}, layers{several(5, "info"), []*RuntimeSettingsOverride{nil}}, []string{"run run_logic.iterations"}},
		"only its log level":                        {layers{several(10, "info"), []*RuntimeSettingsOverride{nil}}, layers{several(10, "debug"), []*RuntimeSettingsOverride{nil}}, []string{"run log.level"}},
	} {
		manifest := func(l layers) *RunArchiveManifest {
			m := &RunArchiveManifest{Provenance: RunArchiveProvenance{RuntimeSettings: l.run, Workload: &rca.WorkloadKey{Version: 1, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{}}}}
			for i, row := range l.groups {
				id := fmt.Sprintf("g%d", i)
				m.Provenance.Groups = append(m.Provenance.Groups, TestGroup{Name: id, RuntimeSettings: row})
				m.Provenance.Workload.Groups[id] = rca.WorkloadGroup{ScriptDigest: "v1:a", FlowDigest: "v1:a"}
			}
			return m
		}
		var got []string
		for _, c := range rca.OrderRunChanges(rcaRunChanges(manifest(tc.after), manifest(tc.before))) {
			got = append(got, c.Scope+" "+c.Subject)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// Where only that something changed is said, the next change of it is told from this
// one all the same, whatever kind of thing it is.
func TestRCARunChangesTellsOneChangeFromTheNext(t *testing.T) {
	manifest := func(value string, n int) *RunArchiveManifest {
		rate := float64(n)
		return &RunArchiveManifest{Provenance: RunArchiveProvenance{
			GoalConfig:     &GoalConfig{TargetAverageTPS: &rate},
			TrafficProfile: &TrafficProfile{Mappings: []TrafficProfileMapping{{GroupName: "shop", Points: []trafficprofile.RuntimePoint{{Target: rate}}}}},
			Assignment:     &GeneratorAssignmentSettings{PoolID: value},
			Groups: []TestGroup{{Name: "shop", Stages: []storage.LoadStage{{TargetVUsers: n, Duration: "1m"}},
				LinkedDataPools: []LinkedDataPoolUse{{Dataset: "rows", PoolID: "p", PoolName: "users", RowsRevision: value}, {Dataset: "pool", PoolID: value, PoolName: "users"}},
				RuntimeSettings: &RuntimeSettingsOverride{Env: map[string]string{"MODE": value}, OverrideFields: []string{"env.MODE"}}}},
			Inputs: &RunInputsSnapshot{Groups: []EffectiveInputsGroup{{Name: "shop", Data: []EffectiveDataNeed{{Alias: "need", PoolID: value}},
				Parameters: []EffectiveParameter{{Name: "region", Effective: dsl.Parameter{Name: "region", Values: []string{value}}, OverriddenFields: map[string]string{"values": "run"}}}}}},
			Workload: &rca.WorkloadKey{Version: 1, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{"shop": {Pacing: value, ScriptDigest: "v1:a", FlowDigest: "v1:a"}}},
		}}
	}
	keys := func(before, after *RunArchiveManifest) map[string]string {
		out := map[string]string{}
		for _, c := range rca.OrderRunChanges(rcaRunChanges(after, before)) {
			if c.Before != c.After {
				t.Fatalf("%+v", c)
			}
			a := &rca.Assessment{Changes: []rca.RunChange{c}, Hypotheses: []rca.Hypothesis{{ID: "h1", Signature: signatures.ChangeIntroduced.Name, Supporting: c.Evidence}}}
			a.KeyCauses()
			out[c.Kind+" "+c.Subject] = a.Hypotheses[0].CauseKey
		}
		return out
	}
	first, again := keys(manifest("a", 1), manifest("b", 2)), keys(manifest("a", 1), manifest("b", 2))
	want := []string{"data need", "data parameter region", "data pool", "data rows", "pacing ", "runtime_setting env.MODE", "workload generator placement", "workload goal", "workload load stages", "workload traffic profile"}
	if got := slices.Sorted(maps.Keys(first)); !slices.Equal(got, want) || !maps.Equal(first, again) {
		t.Fatalf("%q\n%v\n%v", got, first, again)
	}
	for name, next := range map[string]map[string]string{"another value": keys(manifest("a", 1), manifest("c", 3)), "from another": keys(manifest("c", 3), manifest("b", 2)), "back": keys(manifest("b", 2), manifest("a", 1))} {
		for of, key := range first {
			if next[of] == "" || next[of] == key {
				t.Errorf("%s, %s: %s, then %s", name, of, key, next[of])
			}
		}
	}
}

// A baseline that cannot be read now costs one analysis its comparison, not
// every later one.
func TestRCAAFailedSelectionIsMadeAgain(t *testing.T) {
	setup := func(t *testing.T) (*Server, *storage.SQLiteStore) {
		server, store := baselineTestServer(t)
		scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
		for i := range 4 {
			scenarioRun(t, server, store, fmt.Sprintf("good-%d", i+1), "scenario", 3+i, 0, nil)
		}
		if _, payload := automaticAnalysis(t, server, store); payload.Request.BaselineTestID != "good-1" {
			t.Fatalf("%+v", payload.BaselineSelection)
		}
		return server, store
	}
	ask := func(t *testing.T, server *Server, enrich bool) rcaAnalysisPayload {
		t.Helper()
		analysis, _, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{Enrich: enrich}, storage.RCAOriginRequested)
		if err != nil {
			t.Fatal(err)
		}
		return rcaAnalysisPayloadOf(analysis)
	}
	t.Run("a receipt of nothing is not kept to", func(t *testing.T) {
		server, store := setup(t)
		empty := rcaAnalysisPayload{BaselineSelection: unavailableRCABaseline(reasonSelectedBaselineChanged)}
		first := ask(t, server, false)
		empty.Inputs = first.Inputs
		empty.Inputs.Baseline, empty.Inputs.BaselineSet, empty.Inputs.EvidenceRevision = "", "", 0
		freezeRCABaselineSelection(&empty.Inputs, empty.BaselineSelection)
		body, _ := json.Marshal(empty)
		if _, created, err := store.CreateRCAAnalysisWithOrigin(storage.DefaultProjectID, "rca-run", sha256BytesHex([]byte("of nothing")), storage.RCAOriginRequested, body, time.Now()); err != nil || !created {
			t.Fatal(created, err)
		}
		if again := ask(t, server, false); again.Request.BaselineTestID != "good-1" || again.BaselineSelection == nil || again.BaselineSelection.Status != rca.BaselineSelected {
			t.Fatalf("%+v", again.BaselineSelection)
		}
	})
	t.Run("one that cannot be read now is asked for again", func(t *testing.T) {
		server, _ := setup(t)
		restore := unreadableFile(t, server.runner.archives["good-1"].ManifestPath)
		_, _, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{}, storage.RCAOriginRequested)
		var refused *rcaRequestError
		if !errors.As(err, &refused) || refused.Status != http.StatusServiceUnavailable {
			t.Fatal(err)
		}
		restore()
		if again := ask(t, server, false); again.Request.BaselineTestID != "good-1" {
			t.Fatalf("%+v", again.BaselineSelection)
		}
	})
	t.Run("a changed archive has its own", func(t *testing.T) {
		server, _ := setup(t)
		before := ask(t, server, false)
		record := server.runner.archives["rca-run"]
		writeArchiveSidecar(t, record, "resource_samples.jsonl", generatorSamples(300, nil, ""), func(m *RunArchiveManifest) { m.ResourceSampleCount = 300 })
		manifest, err := os.ReadFile(record.ManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		record.ManifestSHA256 = sha256BytesHex(manifest)
		again := ask(t, server, false)
		if again.Inputs.Archive == before.Inputs.Archive || again.Request.BaselineTestID != "good-1" || again.BaselineSelection == nil || again.BaselineNamed {
			t.Fatalf("%+v %+v", again.Request, again.BaselineSelection)
		}
	})
	t.Run("another run takes the place of one that is gone", func(t *testing.T) {
		server, store := setup(t)
		delete(server.runner.archives, "good-1")
		if err := store.DeleteTest("good-1"); err != nil {
			t.Fatal(err)
		}
		if again := ask(t, server, false); again.Request.BaselineTestID != "good-2" || again.BaselineSelection == nil || again.BaselineSelection.SelectedTestID != "good-2" {
			t.Fatalf("%+v %+v", again.Request, again.BaselineSelection)
		}
	})
}

// unreadableFile makes a file fail to open, as a store that does not answer
// does, until the returned function is called.
func unreadableFile(t *testing.T, path string) func() {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads files whatever their mode")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	restore := func() { _ = os.Chmod(path, info.Mode()) }
	t.Cleanup(restore)
	return restore
}

// One whose archive is gone or corrupt will not be read later either: the
// selection says what the others lacked, and is not made again.
func TestRCABrokenCandidateSettlesTheSelection(t *testing.T) {
	for name, damage := range map[string]func(path string) error{
		"gone":    os.Remove,
		"corrupt": func(path string) error { return os.WriteFile(path, []byte("{"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			server, store := baselineTestServer(t)
			scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
			scenarioRun(t, server, store, "missed", "scenario", 3, 0, func(m *RunArchiveManifest) { m.SLABreached, m.SLADetails = true, []string{"p95 over its limit"} })
			scenarioRun(t, server, store, "broken", "scenario", 4, 0, nil)
			if err := damage(server.runner.archives["broken"].ManifestPath); err != nil {
				t.Fatal(err)
			}
			_, payload := automaticAnalysis(t, server, store)
			if s := payload.BaselineSelection; s == nil || s.Status != rca.BaselineNoneQualified || len(s.Rejected) != 2 {
				t.Fatalf("%+v", s)
			}
		})
	}
}

// A run that has a baseline keeps it, though a run that would have come before it
// could not be read then: selecting again, while the store still fails, would
// leave it with no comparison. The receipt names the other, for a request to name.
func TestRCAChosenBaselineOutlivesAnUnreadableNewerRun(t *testing.T) {
	server, store := baselineTestServer(t)
	scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
	scenarioRun(t, server, store, "newer", "scenario", 3, 0, nil)
	scenarioRun(t, server, store, "older", "scenario", 5, 0, nil)
	restore := unreadableFile(t, server.runner.archives["newer"].ManifestPath)
	_, first := automaticAnalysis(t, server, store)
	if s := first.BaselineSelection; s == nil || s.SelectedTestID != "older" || len(s.Rejected) != 1 || s.Rejected[0].TestID != "newer" || !slices.Equal(s.Rejected[0].Reasons, []string{rca.ReasonArchiveUnreadable}) {
		t.Fatalf("%+v", s)
	}
	ask := func(baseline string) rcaAnalysisPayload {
		t.Helper()
		analysis, _, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{BaselineTestID: baseline}, storage.RCAOriginRequested)
		if err != nil {
			t.Fatal(err)
		}
		return rcaAnalysisPayloadOf(analysis)
	}
	if again := ask(""); again.Request.BaselineTestID != "older" || again.Inputs != first.Inputs {
		t.Fatalf("%+v", again.BaselineSelection)
	}
	restore()
	if named := ask("newer"); named.Request.BaselineTestID != "newer" {
		t.Fatalf("%+v", named)
	}
}

// What is said of a chosen baseline is what the selection knew. It is the newest
// run that was found valid, which says nothing of one that was not read; each of
// those that may have been chosen instead is named, with what its manifest said, and
// is offered for a request only when it may still be read.
func TestRCABaselineSaysWhatCouldNotBeRead(t *testing.T) {
	noSLA := func(m *RunArchiveManifest) { m.SLAEvaluated, m.SLADetails = false, nil }
	otherLoad := func(m *RunArchiveManifest) {
		group := m.Provenance.Workload.Groups["shop"]
		group.Levels = []float64{50}
		m.Provenance.Workload.Groups["shop"] = group
	}
	notMeasured := func(m *RunArchiveManifest) { m.ResourceSamplesFile, m.ResourceSampleCount = "", 0 }
	type earlier struct {
		id     string
		set    func(*RunArchiveManifest)
		unread string
	}
	const (
		passed = "found valid and passed its SLA"
		none   = "found valid. None of those found valid had passed an SLA"
		then   = " could not be read when the baseline was chosen, so it is not known whether "
		never  = " can no longer be read, so it is not known whether "
		it     = "it should have been the baseline"
		one    = "one of them should have been the baseline"
	)
	for name, tc := range map[string]struct {
		runs    []earlier // The newest first; b is chosen.
		which   string
		unread  string // What is said of the runs that may still be read.
		gone    string // What is said of those that will not.
		rolling string
	}{
		"all read": {[]earlier{{id: "b"}, {id: "c"}}, passed, "", "", ""},
		// The baseline passed its SLA: only a newer one comes before it.
		"passed; a newer manifest":              {[]earlier{{"a", nil, "manifest"}, {id: "b"}}, passed, "run a" + then + it, "", "1 run, and 1 more"},
		"passed; a newer run's intervals":       {[]earlier{{"a", nil, "summaries"}, {id: "b"}}, passed, "run a (which passed its SLA)" + then + it, "", "1 run, and 1 more"},
		"passed; two newer":                     {[]earlier{{"a", nil, "manifest"}, {"a2", nil, "summaries"}, {id: "b"}}, passed, "runs a and a2 (which passed its SLA)" + then + one, "", "1 run, and 2 more"},
		"passed; more newer than are named":     {[]earlier{{"a", nil, "manifest"}, {"a2", nil, "manifest"}, {"a3", nil, "manifest"}, {"a4", nil, "manifest"}, {"a5", nil, "manifest"}, {id: "b"}}, passed, "runs a, a2, a3 and 2 more" + then + one, "", "1 run, and 5 more"},
		"passed; a newer manifest gone":         {[]earlier{{"a", nil, "manifest gone"}, {id: "b"}}, passed, "", "run a" + never + it, ""},
		"passed; a newer archive deleted":       {[]earlier{{"a", nil, "deleted"}, {id: "b"}}, passed, "", "run a" + never + it, ""},
		"passed; a newer run's intervals gone":  {[]earlier{{"a", nil, "summaries gone"}, {id: "b"}}, passed, "", "", ""},
		"passed; one gone and one not":          {[]earlier{{"a", nil, "manifest gone"}, {"a2", nil, "manifest"}, {id: "b"}}, passed, "run a2" + then + it, "run a" + never + it, "1 run, and 1 more"},
		"passed; an older manifest":             {[]earlier{{id: "b"}, {id: "c"}, {id: "d"}, {"e", nil, "manifest"}}, passed, "", "", "3 runs, and 1 more"},
		"passed; an older manifest gone":        {[]earlier{{id: "b"}, {"c", nil, "manifest gone"}}, passed, "", "", ""},
		"passed; an older one, past a full set": {[]earlier{{id: "b"}, {id: "c"}, {id: "d"}, {id: "e"}, {id: "f"}, {"g", nil, "manifest"}}, passed, "", "", ""},
		"passed; a newer one had no SLA":        {[]earlier{{"a", noSLA, "summaries"}, {id: "b"}}, passed, "", "", ""},
		// The baseline had no SLA: one that passed comes before it at any age.
		"no SLA; an older manifest":                      {[]earlier{{id: "b", set: noSLA}, {"c", nil, "manifest"}}, none, "run c" + then + it, "", "1 run, and 1 more"},
		"no SLA; an older manifest gone":                 {[]earlier{{id: "b", set: noSLA}, {"c", nil, "manifest gone"}}, none, "", "run c" + never + it, ""},
		"no SLA; an older one that passed":               {[]earlier{{id: "b", set: noSLA}, {"c", nil, "summaries"}}, none, "run c (which passed its SLA)" + then + it, "", ""},
		"no SLA; an older one that passed is gone":       {[]earlier{{id: "b", set: noSLA}, {"c", nil, "summaries gone"}}, none, "", "", ""},
		"no SLA; a newer one that passed":                {[]earlier{{"a", nil, "summaries"}, {id: "b", set: noSLA}}, none, "run a (which passed its SLA)" + then + it, "", ""},
		"no SLA; an older one that had none either":      {[]earlier{{id: "b", set: noSLA}, {"c", noSLA, "summaries"}}, none, "", "", "1 run, and 1 more"},
		"no SLA; an older one that had none is gone":     {[]earlier{{id: "b", set: noSLA}, {"c", noSLA, "summaries gone"}}, none, "", "", ""},
		"no SLA; a newer one that had none either":       {[]earlier{{"a", noSLA, "summaries"}, {id: "b", set: noSLA}}, none, "run a (which had no SLA)" + then + it, "", "1 run, and 1 more"},
		"no SLA; a newer manifest and an older one":      {[]earlier{{"a", nil, "manifest"}, {id: "b", set: noSLA}, {"c", nil, "summaries"}}, none, "runs a and c (which passed its SLA)" + then + one, "", "1 run, and 1 more"},
		"no SLA; one that passed another load was read":  {[]earlier{{"a", otherLoad, ""}, {id: "b", set: noSLA}}, none, "", "", ""},
		"no SLA; one that passed has no samples":         {[]earlier{{"a", notMeasured, ""}, {id: "b", set: noSLA}}, none, "", "", ""},
		"no SLA; one of another load whose rest is gone": {[]earlier{{"a", otherLoad, "summaries gone"}, {id: "b", set: noSLA}}, none, "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			server, store := baselineTestServer(t)
			scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
			for i, r := range tc.runs {
				scenarioRun(t, server, store, r.id, "scenario", 2+i, 0, r.set)
				manifest := server.runner.archives[r.id].ManifestPath
				summaries := filepath.Join(filepath.Dir(manifest), "interval_summaries.jsonl")
				var err error
				switch r.unread {
				case "manifest":
					unreadableFile(t, manifest)
				case "summaries":
					unreadableFile(t, summaries)
				case "manifest gone":
					err = os.Remove(manifest)
				case "summaries gone":
					err = os.Remove(summaries)
				case "deleted":
					err = store.DeleteRunArchive(r.id)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			_, payload := automaticAnalysis(t, server, store)
			if payload.Request.BaselineTestID != "b" {
				t.Fatalf("%+v", payload.BaselineSelection)
			}
			view := reportRootCauseFromV2(payload.Assessment, nil)
			want := "Run b was chosen as the baseline: the newest earlier run of the scenario at this load that was " + tc.which
			if n := len(payload.BaselineSelection.Rolling); n >= rca.RollingMinRuns {
				want += fmt.Sprintf(". Its levels are judged by how %d such runs differ", n)
			}
			var limits []string
			if tc.unread != "" {
				want += ". R" + tc.unread[1:]
				limits = append(limits, tc.unread+". Once a run can be read, an analysis can be requested with it as the baseline")
			}
			if tc.gone != "" {
				want += ". R" + tc.gone[1:]
				limits = append(limits, tc.gone)
			}
			if tc.rolling != "" {
				limits = append(limits, "the rolling baseline has "+tc.rolling+" that may belong to it could not be read when it was chosen. Later analyses that keep this baseline keep to the same runs")
			}
			if got := view.BaselineSelection; got != want+"." {
				t.Errorf("got  %s\nwant %s.", got, want)
			}
			var got []string
			for _, l := range payload.Assessment.Limitations {
				if l.Code == rca.LimitationEarlierRunsUnread {
					got = append(got, l.Detail)
				}
			}
			if !slices.Equal(got, limits) {
				t.Errorf("got  %q\nwant %q", got, limits)
			}
			// It is as true of the next answer, which keeps the baseline, and does not
			// make the request analyze the run again.
			if rca.CutByBudget(payload.Assessment.Limitations) {
				t.Errorf("%+v", payload.Assessment.Limitations)
			}
		})
	}
	unlisted := rcaBaselineSelectionText(&rca.RunBaselineSelection{Status: rca.BaselineSelected, SelectedTestID: "b", Acceptance: rca.AcceptancePassed, InventoryIncomplete: true})
	if !strings.Contains(unlisted, "that was found valid") || !strings.Contains(unlisted, "more completed runs") {
		t.Errorf("%s", unlisted)
	}
}

// Each kind of evidence is counted by itself: what other evidence, or the
// engine's own budget, cost earlier analyses says nothing of this one.
func TestRCAReadsAreCountedByKind(t *testing.T) {
	passing := []rca.Limitation{
		{Code: rca.LimitationStageSkipped, Detail: detailBaselineComparison + "not read"},
		{Code: rca.LimitationStageSkipped, Detail: detailImportedSeries + "not read"},
		{Code: rca.LimitationRollingInterrupted, Detail: "2 of the 4 runs could not be read just then"},
		{Code: limitationPhaseAttributionInterrupted, Detail: detailRunAnatomy + " was not built"},
		{Code: limitationPhaseAttributionInterrupted, Detail: detailBaselineAnatomy + " was not built"},
	}
	for i, l := range passing {
		read := rcaRepeatedReads[i]
		others := map[string]int{}
		for _, other := range rcaRepeatedReads {
			if other.what != read.what {
				others[other.what] = 5
			}
		}
		if got := settleRCAReads([]rca.Limitation{l}, others); got[0] != l || !rca.CutByBudget(got) {
			t.Errorf("%s, after others failed: %+v", read.what, got)
		}
		before := map[string]int{}
		for n := 1; n <= maxRCAReadAttempts+1; n++ {
			got := settleRCAReads([]rca.Limitation{l}, before)
			if last := n >= maxRCAReadAttempts; rca.CutByBudget(got) == last || last && (got[0].Code != read.standing || !strings.Contains(got[0].Detail, fmt.Sprintf("in at least %d analyses, so it alone does not make", n))) {
				t.Errorf("%s, time %d: %+v", read.what, n, got)
			}
			// A settled one counts too, so that the next says how often it was so.
			unread := rcaUnreadEvidence(got)
			if _, ok := unread[read.what]; !ok || len(unread) != 1 {
				t.Errorf("%s, time %d: %v", read.what, n, unread)
			}
			before[read.what]++
		}
	}
	for _, l := range []rca.Limitation{
		{Code: rca.LimitationStageSkipped, Detail: "hypotheses: the analysis budget ran out first"},
		{Code: limitationRollingBaselineCut, Detail: "1 of the 4 runs could not be read whole"},
		{Code: rca.LimitationBudgetTruncated, Detail: rca.BudgetWallTime + ": 1.0 s allowed, 2.0 s used"},
	} {
		if unread := rcaUnreadEvidence([]rca.Limitation{l}); len(unread) != 0 {
			t.Errorf("%+v: %v", l, unread)
		}
		if got := settleRCAReads([]rca.Limitation{l}, map[string]int{"baseline": 5, "rolling baseline": 5}); got[0] != l {
			t.Errorf("%+v", got)
		}
	}
}

// A baseline that cannot be read just then costs one analysis its comparison,
// not the run: the same request makes it, unless it failed so often that the
// next would only read the run again to say the same.
func TestRCABaselineUnreadableWhileAnalyzed(t *testing.T) {
	setup := func(t *testing.T) (*Server, *storage.SQLiteStore, string) {
		server, store := baselineTestServer(t)
		scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
		scenarioRun(t, server, store, "good", "scenario", 3, 0, nil)
		t.Setenv(envRCAV2Projects, storage.DefaultProjectID)
		t.Setenv(envRCAAutoAnalyzeProjects, storage.DefaultProjectID)
		return server, store, filepath.Join(server.runner.archives["good"].ArchivePath, "transactions.jsonl")
	}
	analyze := func(t *testing.T, server *Server, store *storage.SQLiteStore, request rcaAnalysisRequest) (*storage.RCAAnalysis, rcaAnalysisPayload, bool) {
		t.Helper()
		analysis, created, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], request, storage.RCAOriginRequested)
		if err != nil {
			t.Fatal(err)
		}
		if created {
			if ran, err := server.runNextRCAAnalysis(context.Background(), nil); err != nil || !ran {
				t.Fatal(ran, err)
			}
		}
		if analysis, err = store.GetRCAAnalysis(storage.DefaultProjectID, "rca-run", analysis.ID); err != nil {
			t.Fatal(err)
		}
		return analysis, rcaAnalysisPayloadOf(analysis), created
	}
	automatic := func(t *testing.T, server *Server, store *storage.SQLiteStore) (rcaAnalysisPayload, bool) {
		t.Helper()
		// The first is queued as the run ends; what is asked for later keeps
		// to the baseline that chose.
		if latest, err := store.LatestRCAAnalyses(storage.DefaultProjectID, []string{"rca-run"}); err != nil {
			t.Fatal(err)
		} else if latest["rca-run"].Latest == nil {
			_, payload := automaticAnalysis(t, server, store)
			return payload, true
		}
		_, payload, created := analyze(t, server, store, rcaAnalysisRequest{})
		if payload.Assessment == nil || payload.Request.BaselineTestID != "good" {
			t.Fatalf("%+v", payload)
		}
		return payload, created
	}
	t.Run("the same request compares once it can be read", func(t *testing.T) {
		server, store, path := setup(t)
		restore := unreadableFile(t, path)
		if first, _ := automatic(t, server, store); !rcaLimitation(first.Assessment, rca.LimitationStageSkipped) {
			t.Fatalf("%+v", first.Assessment)
		}
		restore()
		if again, created := automatic(t, server, store); !created || rcaLimitation(again.Assessment, rca.LimitationStageSkipped) || len(again.Assessment.Changes) == 0 {
			t.Fatalf("%v %+v", created, again.Assessment.Limitations)
		}
	})
	t.Run("not forever", func(t *testing.T) {
		server, store, path := setup(t)
		restore := unreadableFile(t, path)
		for attempt := range maxRCAReadAttempts {
			payload, created := automatic(t, server, store)
			if last := attempt == maxRCAReadAttempts-1; !created || rcaLimitation(payload.Assessment, rca.LimitationStageSkipped) == last || rcaLimitation(payload.Assessment, limitationDetectionEvidenceCut) != last {
				t.Fatalf("attempt %d: %v %+v", attempt, created, payload.Assessment.Limitations)
			}
		}
		if _, created := automatic(t, server, store); created {
			t.Fatal("analyzed again")
		}
		// Naming the baseline has all of the read time, so it is another request.
		restore()
		if _, named, created := analyze(t, server, store, rcaAnalysisRequest{BaselineTestID: "good"}); !created || named.Assessment == nil || len(named.Assessment.Changes) == 0 || rcaLimitation(named.Assessment, limitationDetectionEvidenceCut) {
			t.Fatalf("%v %+v", created, named)
		}
		// Who does not name it is given that comparison too.
		if again, created := automatic(t, server, store); created || len(again.Assessment.Changes) == 0 {
			t.Fatalf("%v %+v", created, again.Assessment.Limitations)
		}
	})
	t.Run("who names none is given a comparison that lacks something else", func(t *testing.T) {
		server, store, path := setup(t)
		scenarioRun(t, server, store, "good-2", "scenario", 4, 0, nil)
		scenarioRun(t, server, store, "good-3", "scenario", 5, 0, nil)
		restore := unreadableFile(t, path)
		for range maxRCAReadAttempts {
			automatic(t, server, store)
		}
		restore()
		// The baseline is read, but not a run of its rolling baseline.
		again := unreadableFile(t, filepath.Join(server.runner.archives["good-2"].ArchivePath, "transactions.jsonl"))
		named, payload, created := analyze(t, server, store, rcaAnalysisRequest{BaselineTestID: "good"})
		if !created || !rcaLimitation(payload.Assessment, rca.LimitationRollingInterrupted) || len(payload.Assessment.Changes) == 0 {
			t.Fatalf("%v %+v", created, payload.Assessment.Limitations)
		}
		if got, _, created := analyze(t, server, store, rcaAnalysisRequest{}); created || got.ID != named.ID {
			t.Fatalf("%v: %s, not %s", created, got.ID, named.ID)
		}
		// One that lacks nothing comes before it.
		again()
		whole, payload, created := analyze(t, server, store, rcaAnalysisRequest{BaselineTestID: "good"})
		if !created || rca.CutByBudget(payload.Assessment.Limitations) {
			t.Fatalf("%v %+v", created, payload.Assessment.Limitations)
		}
		if got, _, created := analyze(t, server, store, rcaAnalysisRequest{}); created || got.ID != whole.ID {
			t.Fatalf("%v: %s, not %s", created, got.ID, whole.ID)
		}
	})
	t.Run("its first failure is not final after the engine's budget cut others", func(t *testing.T) {
		server, store, path := setup(t)
		for i := range maxRCAReadAttempts {
			origin := storage.RCAOriginRequested
			if i == 0 {
				origin = storage.RCAOriginAutomatic
			}
			analysis, created, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{}, origin)
			if err != nil || !created {
				t.Fatal(created, err)
			}
			now, payload := time.Now(), rcaAnalysisPayloadOf(analysis)
			if _, err := store.ClaimRCAAnalysis("w", now, time.Minute); err != nil {
				t.Fatal(err)
			}
			payload.Assessment = &rca.Assessment{Limitations: []rca.Limitation{{Code: rca.LimitationBudgetTruncated, Detail: rca.BudgetWallTime + ": 1.0 s allowed, 2.0 s used"}}}
			body, _ := json.Marshal(payload)
			if ok, err := store.CompleteRCAAnalysisFenced(analysis.ID, "w", storage.RCAStateCompleted, body, now, "", "", 0); err != nil || !ok {
				t.Fatal(ok, err)
			}
		}
		restore := unreadableFile(t, path)
		if payload, created := automatic(t, server, store); !created || !rcaLimitation(payload.Assessment, rca.LimitationStageSkipped) || rcaLimitation(payload.Assessment, limitationDetectionEvidenceCut) {
			t.Fatalf("%v %+v", created, payload.Assessment.Limitations)
		}
		restore()
		if payload, created := automatic(t, server, store); !created || payload.Unread["baseline"] != 1 || len(payload.Assessment.Changes) == 0 {
			t.Fatalf("%v %+v", created, payload)
		}
	})
	t.Run("a named one fails, to be asked again", func(t *testing.T) {
		server, store, path := setup(t)
		restore := unreadableFile(t, path)
		if analysis, payload, _ := analyze(t, server, store, rcaAnalysisRequest{BaselineTestID: "good"}); analysis.State != storage.RCAStateFailed || !strings.Contains(payload.Error, "request the analysis again") {
			t.Fatalf("%s %q", analysis.State, payload.Error)
		}
		restore()
		if _, payload, _ := analyze(t, server, store, rcaAnalysisRequest{BaselineTestID: "good"}); payload.Assessment == nil || len(payload.Assessment.Changes) == 0 {
			t.Fatalf("%+v", payload)
		}
	})
}

// An earlier run that cannot be read just now is not said to be no baseline.
func TestRCAUnreadableCandidateIsNoRefusal(t *testing.T) {
	for _, file := range []string{"manifest", "summaries"} {
		t.Run(file, func(t *testing.T) {
			server, store := baselineTestServer(t)
			scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
			scenarioRun(t, server, store, "good", "scenario", 3, 0, nil)
			path := server.runner.archives["good"].ManifestPath
			if file == "summaries" {
				path = filepath.Join(filepath.Dir(path), "interval_summaries.jsonl")
			}
			restore := unreadableFile(t, path)
			_, payload := automaticAnalysis(t, server, store)
			s := payload.BaselineSelection
			if s == nil || s.Status != rca.BaselineSelectionIncomplete || len(s.Rejected) != 1 || !slices.Equal(s.Rejected[0].Reasons, []string{rca.ReasonArchiveUnreadable}) {
				t.Fatalf("%+v", s)
			}
			restore()
			analysis, _, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{}, storage.RCAOriginRequested)
			if err != nil {
				t.Fatal(err)
			}
			if again := rcaAnalysisPayloadOf(analysis); again.Request.BaselineTestID != "good" {
				t.Fatalf("%+v", again.BaselineSelection)
			}
		})
	}
}

// A browser policy that chooses no run leaves the automatic baseline, which its
// receipt then does not claim.
func TestRCAAutomaticBaselineFollowsABrowserPolicyThatChoseNone(t *testing.T) {
	server, store := baselineTestServer(t)
	policy := e1Policy(e1LCP)
	policy.Baseline = BrowserPolicyBaseline{Mode: "latest_compatible"}
	pin := saveBrowserPolicy(t, store, "web", 1, policy)
	scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, func(m *RunArchiveManifest) {
		changeFlow(m)
		m.Provenance.PolicyPins = []RunPolicyPin{pin}
	})
	scenarioRun(t, server, store, "good", "scenario", 3, 0, nil)
	_, payload := automaticAnalysis(t, server, store)
	if payload.BrowserSelection == nil || payload.BrowserSelection.Status != "current_unqualified" || payload.Inputs.BrowserSelection == "" ||
		payload.BaselineSelection == nil || payload.Request.BaselineTestID != "good" || payload.Inputs.Baseline != payload.BaselineSelection.SelectedDigest || len(payload.Assessment.Changes) == 0 {
		t.Fatalf("%+v %+v", payload.BrowserSelection, payload.BaselineSelection)
	}
	if err := validateRCABrowserSelection(payload); err != nil {
		t.Fatal(err)
	}
	if !rcaBrowserBaselineMatchesPolicyDefinition(&RunArchiveManifest{Provenance: RunArchiveProvenance{PolicyPins: []RunPolicyPin{pin}}}, payload, BrowserPolicyRef{ID: pin.ID, Revision: pin.Revision, SHA256: pin.SHA256}, policy) {
		t.Fatal("the analysis is not the policy's")
	}
	payload.Request.BaselineTestID = "other"
	if validateRCABrowserSelection(payload) == nil {
		t.Fatal("a baseline neither receipt chose was accepted")
	}
}

// A run of the rolling baseline that was not read whole is no member of it.
func TestRCABaselineHistoryLeavesOutWhatWasCut(t *testing.T) {
	server, store := baselineTestServer(t)
	scenarioRun(t, server, store, "rca-run", "scenario", 0, 0, nil)
	for i := range 5 {
		scenarioRun(t, server, store, fmt.Sprintf("good-%d", i+1), "scenario", 3+i, 0, nil)
	}
	var kept []IntervalDistributionRecord
	cut := server.runner.archives["good-4"]
	if _, err := reconstructIntervalDistributions(context.Background(), cut, func(r IntervalDistributionRecord) error { kept = append(kept, r); return nil }); err != nil {
		t.Fatal(err)
	}
	writeArchiveSidecar(t, cut, intervalDistributionsArchiveFileName, kept, func(m *RunArchiveManifest) {
		m.IntervalDistributionsFile, m.IntervalDistributionCount, m.IntervalDistributionsTruncated = intervalDistributionsArchiveFileName, int64(len(kept)), true
	})
	changed, err := os.ReadFile(cut.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	cut.ManifestSHA256 = sha256BytesHex(changed)
	selection := &rca.RunBaselineSelection{SelectedTestID: "good-1"}
	for i := range 5 {
		id := fmt.Sprintf("good-%d", i+1)
		manifest, err := loadRunArchiveManifestFromRecord(server.runner.archives[id])
		if err != nil {
			t.Fatal(err)
		}
		digest, err := rcaEvidenceDigest(manifest)
		if err != nil {
			t.Fatal(err)
		}
		selection.Rolling = append(selection.Rolling, rca.BaselineRun{TestID: id, Digest: digest})
	}
	history, limitations := server.readRCABaselineHistory(context.Background(), selection, rca.DefaultBudget)
	if len(history) != 3 || len(limitations) != 1 || limitations[0].Code != limitationRollingBaselineCut {
		t.Fatalf("%d runs, %+v", len(history), limitations)
	}
	// Out of time, the comparison with the newest run is left.
	late, cancel := context.WithCancel(context.Background())
	cancel()
	if history, limitations := server.readRCABaselineHistory(late, selection, rca.DefaultBudget); history != nil || len(limitations) != 1 || limitations[0].Code != rca.LimitationRollingInterrupted || !rca.CutByBudget(limitations) {
		t.Fatalf("%d runs, %+v", len(history), limitations)
	}
	for detail, want := range map[string]error{detailIntervalsStopped: errRCABaselineRunInterrupted, detailIntervalsTruncated: errRCABaselineRunUnusable, "": nil} {
		if got := rcaHistoryCut([]rca.Limitation{{Detail: detail}}); got != want {
			t.Fatalf("%q: %v", detail, got)
		}
	}
	// Nor one whose archive is gone; one that a passing failure hid is.
	for want, errs := range map[error][]error{
		errRCABaselineRunUnusable:    {nil, os.ErrNotExist, markRunArchiveUnreadable(errors.New("corrupt"))},
		errRCABaselineRunInterrupted: {context.DeadlineExceeded, errors.New("disk I/O error"), markRunArchiveLookupTransient(errors.New("database is locked"))},
	} {
		for _, err := range errs {
			if got := rcaBaselineReadFailure(err); got != want {
				t.Errorf("%v: %v", err, got)
			}
		}
	}
	// What a run lost for good is no reason to read it again.
	if _, limitations := server.readRCABaselineHistory(context.Background(), selection, rca.DefaultBudget); rca.CutByBudget(limitations) {
		t.Fatalf("%+v", limitations)
	}
}

// slowRunArchives does not answer for the runs named before the reader gives up.
type slowRunArchives struct {
	archiveService
	slow []string
}

func (s slowRunArchives) GetRunArchiveContext(ctx context.Context, id string) (*storage.RunArchiveRecord, bool) {
	if slices.Contains(s.slow, id) {
		<-ctx.Done()
		return nil, false
	}
	return s.archiveService.GetRunArchiveContext(ctx, id)
}

// A history that takes all of its time costs the history and not the analysis,
// which still compares with the newest run and reads where the time went.
func TestRCASlowHistoryLeavesTheAnalysis(t *testing.T) {
	server, store := baselineTestServer(t)
	scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
	for i := range 3 {
		scenarioRun(t, server, store, fmt.Sprintf("good-%d", i+1), "scenario", 3+i, 0, nil)
	}
	t.Setenv(envRCAV2Projects, storage.DefaultProjectID)
	t.Setenv(envRCAAutoAnalyzeProjects, storage.DefaultProjectID)
	server.autoQueueRCAAnalysis("rca-run")
	server.archiveService = slowRunArchives{server.archiveDomainService(), []string{"good-2", "good-3"}}
	limit := rcaMaxEvidenceReadTime
	t.Cleanup(func() { rcaMaxEvidenceReadTime = limit })
	rcaMaxEvidenceReadTime = 10 * time.Second
	if !runRCA(t, server) {
		t.Fatal("nothing ran")
	}
	_, payload := latestRCA(t, store)
	a := payload.Assessment
	if a == nil || !rcaLimitation(a, rca.LimitationRollingInterrupted) || payload.BaselineSelection.SelectedTestID != "good-1" || rcaHypothesis(a, "change_introduced") == nil {
		t.Fatalf("%s: %+v", payload.Error, a)
	}
	if slices.ContainsFunc(a.Limitations, func(l rca.Limitation) bool { return l.Code == rca.LimitationPhaseAttributionInterrupted }) {
		t.Fatalf("no time was left to say where the time went: %+v", a.Limitations)
	}
}

// The commit and environment a CI job started a run for are in its archive
// from the start.
func TestRunArchiveKeepsItsCISource(t *testing.T) {
	encode := func(source ciRunSource) string {
		key, err := encodeCIRunMetadata(ciRunMetadata{SchemaVersion: ciRunSchemaVersion, Source: source})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	push := ciRunSource{Repository: "acme/shop", SHA: strings.Repeat("A", 40), Environment: "perf", EventName: "push"}
	pull := push
	pull.EventName, pull.HeadSHA = "pull_request", strings.Repeat("b", 40)
	for _, tc := range []struct {
		key  string
		want *RunArchiveCISource
	}{
		{encode(push), &RunArchiveCISource{Commit: strings.Repeat("a", 40), Environment: "perf"}},
		{encode(pull), &RunArchiveCISource{Commit: strings.Repeat("b", 40), Environment: "perf"}},
		{"plan-entry", nil},
	} {
		got := buildRunArchiveProvenanceFromSnapshotWithoutInputs(&ManagedTest{MaterializationKey: tc.key}).CI
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%+v, want %+v", got, tc.want)
		}
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), "acme") {
			t.Error("the repository was recorded")
		}
	}
	kept := &RunArchiveProvenance{CI: &RunArchiveCISource{Commit: "c"}}
	if got := buildRunArchiveProvenanceFromSnapshotWithoutInputs(&ManagedTest{initialArchiveProvenance: kept}).CI; got == nil || got.Commit != "c" || got == kept.CI {
		t.Errorf("%+v", got)
	}
}

// Refused runs go first when an assessment is cut, and never what a
// hypothesis rests on, nor from the receipt the payload froze.
func TestTrimRCABaselineSelectionAndChanges(t *testing.T) {
	receipt := &rca.RunBaselineSelection{Status: rca.BaselineSelected, SelectedTestID: "base", Rolling: []rca.BaselineRun{{TestID: "base"}}}
	for i := range 16 {
		receipt.Rejected = append(receipt.Rejected, rca.BrowserCandidateRejection{TestID: fmt.Sprint("r", i)})
	}
	changes := []rca.RunChange{{Kind: rca.ChangeScript, Evidence: []rca.EvidenceRef{{ID: "a"}}}, {Kind: rca.ChangeData, Evidence: []rca.EvidenceRef{{ID: "b"}}}}
	a := &rca.Assessment{BaselineSelection: receipt, Changes: changes, Coverage: []rca.Coverage{{Sources: []rca.CoverageSource{{}}}},
		Hypotheses: []rca.Hypothesis{{ID: "h", Supporting: []rca.EvidenceRef{{ID: "b"}}}}}
	if !trimRCAAssessment(a, func() bool { return len(a.BaselineSelection.Rejected) <= 4 }) || len(a.BaselineSelection.Rejected) != 4 || len(a.Coverage[0].Sources) != 1 || len(receipt.Rejected) != 16 {
		t.Fatalf("%+v", a)
	}
	if !trimRCAAssessment(a, func() bool { return len(a.Changes) <= 1 }) || a.Changes[0].Kind != rca.ChangeData || a.BaselineSelection.SelectedTestID != "base" || len(a.BaselineSelection.Rolling) != 1 || len(a.Hypotheses) != 1 {
		t.Fatalf("%+v", a)
	}
}

func TestReportSaysWhatChangedSinceTheBaseline(t *testing.T) {
	a := &rca.Assessment{
		Changes: []rca.RunChange{{Kind: rca.ChangeScript, Scope: "shop", Before: "aaaa", After: "bbbb", Uncertain: true}, {Kind: rca.ChangeBuild, Scope: rca.ChangeScopeRun, Before: "cafecafe", After: "beefbeef"},
			{Kind: rca.ChangeRuntimeSetting, Scope: "shop", Subject: "http.timeout_ms"}, {Kind: rca.ChangeGenerators, Scope: rca.ChangeScopeRun, Before: rca.ChangeUnrecorded, After: "x"},
			{Kind: rca.ChangeAppBuild, Scope: "phones", Subject: "com.example.shop", Before: "4.2.0 (120)", After: "4.3.0 (131)", Uncertain: true}, {Kind: rca.ChangeRuntimeSetting, Scope: "phones", Subject: "web_runtime.network_profiles", Context: true}},
		BaselineSelection: &rca.RunBaselineSelection{Status: rca.BaselineSelected, SelectedTestID: "base", Acceptance: rca.AcceptancePassed, Rolling: make([]rca.BaselineRun, 3)},
	}
	view := reportRootCauseFromV2(a, nil)
	want := []string{"Script of shop changed from aaaa to bbbb, which may be of no consequence", "Build changed", "Runtime setting http.timeout_ms of shop changed", "Generators: not recorded for both runs, so it is not known whether it changed",
		"App build com.example.shop of phones changed from 4.2.0 (120) to 4.3.0 (131), though nothing confirms that this is what the devices ran", "Runtime setting web_runtime.network_profiles of phones changed, for context: it shapes the load generators' own traffic, not the devices' link"}
	if !slices.Equal(view.Changes, want) {
		t.Fatalf("%q", view.Changes)
	}
	// Only the analysis's own response names the commits; a report's view has
	// no such list.
	if view.ChangesWithBuild != nil {
		t.Fatalf("%q", view.ChangesWithBuild)
	}
	payload, err := json.Marshal(rcaAnalysisPayload{Assessment: a})
	if err != nil {
		t.Fatal(err)
	}
	want[1] = "Build changed from cafecafe to beefbeef"
	if own := rcaAnalysisResponse(&storage.RCAAnalysis{State: storage.RCAStateCompleted, Payload: payload}, AnalysisGates{}).View; !slices.Equal(own.ChangesWithBuild, want) || own.Changes[1] != "Build changed" {
		t.Fatalf("%q %q", own.ChangesWithBuild, own.Changes)
	}
	const chosen = "Run base was chosen as the baseline: the newest earlier run of the scenario at this load that was found valid and passed its SLA. Its levels are judged by how 3 such runs differ."
	var printed []string
	pdfRootCauseLines(&printed, &view, view.Hypotheses, time.UTC)
	lines := strings.Join(printed, "\n")
	if view.BaselineSelection != chosen || !strings.Contains(lines, chosen) || !strings.Contains(lines, "Changed since the baseline:\n  Script of shop changed") || !strings.Contains(lines, "\n  Build changed\n") || strings.Contains(lines, "cafe") {
		t.Fatalf("%q\n%s", view.BaselineSelection, lines)
	}
	for status, want := range map[string]string{rca.BaselineNoneQualified: "(0 listed, 0 opened)", rca.BaselineScenarioUnrecorded: "no saved scenario", rca.BaselineSelectionIncomplete: "could not all be judged"} {
		if got := rcaBaselineSelectionText(&rca.RunBaselineSelection{Status: status}); !strings.Contains(got, want) {
			t.Errorf("%s: %q", status, got)
		}
	}
}

// Naming the baseline that was chosen before keeps its receipt, and says that
// the comparison was asked for.
func TestRCANamedAutomaticBaselineIsAskedFor(t *testing.T) {
	server, store := baselineTestServer(t)
	scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
	scenarioRun(t, server, store, "good", "scenario", 3, 0, nil)
	if _, payload := automaticAnalysis(t, server, store); payload.Request.BaselineTestID != "good" || payload.BaselineNamed {
		t.Fatalf("%+v", payload)
	}
	for baseline, named := range map[string]bool{"": false, "good": true} {
		// Enriching captures evidence afresh, so this is a new analysis.
		analysis, created, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{BaselineTestID: baseline, Enrich: true}, storage.RCAOriginRequested)
		if err != nil || !created {
			t.Fatal(created, err)
		}
		if payload := rcaAnalysisPayloadOf(analysis); payload.BaselineSelection == nil || payload.Request.BaselineTestID != "good" || payload.BaselineNamed != named {
			t.Fatalf("%q: %+v", baseline, payload)
		}
	}
}

// Naming the baseline of an analysis that is already queued changes nothing in
// it; once that one lost its comparison, asking again is a new analysis.
func TestRCANamingAQueuedAnalysisBaseline(t *testing.T) {
	server, store := baselineTestServer(t)
	scenarioRun(t, server, store, "rca-run", "scenario", 0, 100, changeFlow)
	scenarioRun(t, server, store, "good", "scenario", 3, 0, nil)
	t.Setenv(envRCAV2Projects, storage.DefaultProjectID)
	ask := func(baseline, origin string) (*storage.RCAAnalysis, bool) {
		t.Helper()
		analysis, created, err := server.queueRCAAnalysis(context.Background(), storage.DefaultProjectID, "rca-run", server.runner.archives["rca-run"], rcaAnalysisRequest{BaselineTestID: baseline}, origin)
		if err != nil {
			t.Fatal(err)
		}
		return analysis, created
	}
	first, _ := ask("", storage.RCAOriginAutomatic)
	same, created := ask("good", storage.RCAOriginRequested)
	payload := rcaAnalysisPayloadOf(same)
	if created || same.ID != first.ID || payload.BaselineNamed || payload.Request.BaselineTestID != "good" {
		t.Fatalf("%v %+v", created, payload)
	}
	now := time.Now()
	if _, err := store.ClaimRCAAnalysis("w", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	payload.Assessment = &rca.Assessment{Limitations: []rca.Limitation{{Code: rca.LimitationStageSkipped}}}
	body, _ := json.Marshal(payload)
	if ok, err := store.CompleteRCAAnalysisFenced(first.ID, "w", storage.RCAStateCompleted, body, now, "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if again, created := ask("good", storage.RCAOriginRequested); !created || !rcaAnalysisPayloadOf(again).BaselineNamed {
		t.Fatalf("%v %+v", created, again)
	}
}
