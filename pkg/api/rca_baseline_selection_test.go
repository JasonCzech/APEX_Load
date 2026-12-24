package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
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

func TestRCARunChanges(t *testing.T) {
	base := func() *RunArchiveManifest {
		group := rca.WorkloadGroup{ArrivalModel: rca.ArrivalClosed, Unit: rca.LoadUnitVUsers, Levels: []float64{5}, Pacing: "p", ScriptDigest: "v1:a", FlowDigest: "v1:a"}
		return &RunArchiveManifest{Provenance: RunArchiveProvenance{
			Groups:   []TestGroup{{Name: "shop", LinkedDataPools: []LinkedDataPoolUse{{Dataset: "users", PoolID: "1", PoolName: "Users", RowsRevision: "r1"}}}},
			Workload: &rca.WorkloadKey{Version: 1, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{"shop": group}},
			CI:       &RunArchiveCISource{Commit: "aaaaaaaaaaaaaaaa", Environment: "perf"}, ReleaseID: "r1", Inputs: &RunInputsSnapshot{},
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
		"a commit":           {func(m *RunArchiveManifest) { m.Provenance.CI.Commit = "bbbbbbbbbbbbbbbb" }, "build run  aaaaaaaaaaaa>bbbbbbbbbbbb"},
		"no commit":          {func(m *RunArchiveManifest) { m.Provenance.CI = nil }, "build run  aaaaaaaaaaaa>unrecorded"},
		"an environment":     {func(m *RunArchiveManifest) { m.Provenance.CI.Environment = "stage" }, "environment run  perf>stage"},
		"a release":          {func(m *RunArchiveManifest) { m.Provenance.ReleaseID = "" }, "release run  r1>none"},
		"the rows of a pool": {func(m *RunArchiveManifest) { m.Provenance.Groups[0].LinkedDataPools[0].RowsRevision = "r2" }, "data shop users >"},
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
			{Kind: rca.ChangeRuntimeSetting, Scope: "shop", Subject: "http.timeout_ms"}, {Kind: rca.ChangeGenerators, Scope: rca.ChangeScopeRun, Before: rca.ChangeUnrecorded, After: "x"}},
		BaselineSelection: &rca.RunBaselineSelection{Status: rca.BaselineSelected, SelectedTestID: "base", Acceptance: rca.AcceptancePassed, Rolling: make([]rca.BaselineRun, 3)},
	}
	view := reportRootCauseFromV2(a, nil)
	want := []string{"Script of shop changed from aaaa to bbbb, which may be of no consequence", "Build changed", "Runtime setting http.timeout_ms of shop changed", "Generators: not recorded for both runs, so it is not known whether it changed"}
	if !slices.Equal(view.Changes, want) {
		t.Fatalf("%q", view.Changes)
	}
	const chosen = "Run base was chosen as the baseline: the newest valid earlier run of the scenario at this load that passed its SLA. Its levels are judged by how 3 such runs differ."
	var printed []string
	pdfRootCauseLines(&printed, &view, view.Hypotheses)
	lines := strings.Join(printed, "\n")
	if view.BaselineSelection != chosen || !strings.Contains(lines, chosen) || !strings.Contains(lines, "Changed since the baseline: Build changed") || strings.Contains(lines, "cafe") {
		t.Fatalf("%q\n%s", view.BaselineSelection, lines)
	}
	for status, want := range map[string]string{rca.BaselineNoneQualified: "(0 listed, 0 opened)", rca.BaselineScenarioUnrecorded: "no saved scenario", rca.BaselineSelectionIncomplete: "could not be judged"} {
		if got := rcaBaselineSelectionText(&rca.RunBaselineSelection{Status: status}); !strings.Contains(got, want) {
			t.Errorf("%s: %q", status, got)
		}
	}
}
