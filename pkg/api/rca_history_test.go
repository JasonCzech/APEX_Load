package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// rcaHistoryPayload is a stored analysis that found causes, each the retries or
// other signature at a service, and could judge those it is told of.
func rcaHistoryPayload(t *testing.T, engine string, workload []float64, measured []string, causes ...[2]string) rcaAnalysisPayload {
	t.Helper()
	a := &rca.Assessment{Outcome: rca.OutcomeSupported, Acceptance: rca.Acceptance{Status: rca.AcceptancePassed}, Validity: rca.Validity{Verdict: rca.ValidityValid}, Inputs: rca.InputDigests{Engine: engine}}
	input := rca.AnalysisInput{}
	judged := map[string]bool{}
	for _, m := range measured {
		judged[m] = true
	}
	for i, c := range causes {
		locus := "service:" + c[1]
		var states []string
		if judged[c[1]] {
			states = []string{"state-" + c[1]}
		}
		a.Graph.Nodes = append(a.Graph.Nodes, rca.GraphNode{ID: locus, Label: c[1]})
		a.Hypotheses = append(a.Hypotheses, rca.Hypothesis{ID: fmt.Sprintf("h%d", i+1), Rank: i + 1, Signature: c[0], CauseLocus: locus, CauseKey: rca.CauseKey(c[0], locus), Confidence: rca.ConfidenceHigh, States: states})
	}
	// What the engine measured is told the way it is: from the state evidence.
	for _, service := range []string{"orders", "cart"} {
		if !judged[service] {
			continue
		}
		id := "monitor/prometheus/src/retries/" + service
		a.StateEvidence = append(a.StateEvidence, rca.StateEvidence{ID: "state-" + service, Series: id})
		input.Detection.Series = append(input.Detection.Series, rca.Series{ID: id, Kind: rca.SeriesProvider, Role: rca.RoleCause, Measures: signatures.KindRetries, Nodes: []string{"service:" + service}})
	}
	payload := rcaAnalysisPayload{Assessment: a, Inputs: a.Inputs, Record: &rcaCauseRecord{Measured: rca.MeasureCauses(a, input)}}
	if workload != nil {
		payload.Record.Workload = rca.WorkloadKey{Version: rca.WorkloadKeyVersion, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{"shop": {ArrivalModel: rca.ArrivalClosed, Unit: rca.LoadUnitVUsers, Levels: workload, ScriptDigest: "s"}}}
	}
	return payload
}

func rcaStatuses(findings []RCAHistoryFinding) string {
	var out []string
	for _, f := range findings {
		out = append(out, f.Place+" "+f.Status)
	}
	return strings.Join(out, ", ")
}

func TestRCAHistoryComparesRuns(t *testing.T) {
	const retries = "retries"
	orders, cart := [2]string{retries, "orders"}, [2]string{retries, "cart"}
	both := []string{"orders", "cart"}
	facts := func(engine string, measured []string, causes ...[2]string) rcaCauseFacts {
		return rcaCauseFactsOf(rcaHistoryPayload(t, engine, nil, measured, causes...))
	}
	invalid := facts("e2", both)
	invalid.validity = rca.ValidityInvalid
	cut := facts("e2", both)
	cut.measured.HypothesesCut = true
	previous := facts("e2", both, orders)
	// Cart's cause has evidence at orders too, which moved less this time.
	beside := facts("e2", both, cart)
	beside.measured.Beside = []string{rca.CauseKey(orders[0], "service:orders")}
	// Orders showed only against a baseline run, which this run has another of.
	key := rca.CauseKey(orders[0], "service:orders")
	against := facts("e2", both, orders)
	against.measured.Run, against.measured.Baseline = "night-1", "good"
	against.measured.Shown = map[string][]rca.CauseEvidence{key: {{Kind: signatures.KindRetries, Scope: rca.ScopeLoad}}}
	slow := facts("e2", both)
	slow.measured.Run, slow.measured.Baseline = "night-2", "night-1"
	for name, c := range map[string]struct {
		current     rcaCauseFacts
		previous    *rcaCauseFacts
		found, gone string
	}{
		"nothing before":           {facts("e2", both, orders), nil, "orders unknown", ""},
		"came back":                {facts("e2", both, orders), &previous, "orders recurring", ""},
		"another, and one gone":    {facts("e2", both, cart), &previous, "cart new", "orders resolved"},
		"part of another now":      {beside, &previous, "cart new", "orders unknown"},
		"not measured now":         {facts("e2", nil), &previous, "", "orders unknown"},
		"measured elsewhere now":   {facts("e2", []string{"cart"}), &previous, "", "orders unknown"},
		"an invalid run now":       {invalid, &previous, "", "orders unknown"},
		"more causes than listed":  {cut, &previous, "", "orders unknown"},
		"another engine now":       {facts("e3", both, orders, cart), &previous, "orders recurring, cart unknown", ""},
		"gone by another engine":   {facts("e3", both), &previous, "", "orders unknown"},
		"not measured before":      {facts("e2", both, cart), ptrTo(facts("e2", []string{"orders"}, orders)), "cart unknown", "orders resolved"},
		"nothing measured before":  {facts("e2", both, cart), ptrTo(facts("e2", nil)), "cart unknown", ""},
		"no baseline now":          {facts("e2", both), &against, "", "orders unknown"},
		"the slow run is baseline": {slow, &against, "", "orders unknown"},
		"nothing found either way": {facts("e2", both), ptrTo(facts("e2", both)), "", ""},
	} {
		found, gone := rcaCompareRuns(c.current, c.previous)
		if rcaStatuses(found) != c.found || rcaStatuses(gone) != c.gone {
			t.Errorf("%s: found %q, gone %q; want %q and %q", name, rcaStatuses(found), rcaStatuses(gone), c.found, c.gone)
		}
		for _, f := range slices.Concat(found, gone) {
			if f.StatusText == "" || f.Title == "" {
				t.Errorf("%s: %+v", name, f)
			}
		}
	}
}

// Two runs that differ from their baseline by other changes do not share a cause,
// and neither says that the other's is gone.
func TestRCAHistoryTellsChangesApart(t *testing.T) {
	facts := func(run, baseline, after string) rcaCauseFacts {
		changes := rca.OrderRunChanges([]rca.RunChange{{Kind: rca.ChangeBuild, Scope: rca.ChangeScopeRun, Before: "x", After: after}})
		a := &rca.Assessment{Changes: changes, Hypotheses: []rca.Hypothesis{{ID: "h1", Signature: signatures.ChangeIntroduced.Name, Supporting: changes[0].Evidence}}}
		a.KeyCauses()
		payload := rcaAnalysisPayload{Assessment: a, Record: &rcaCauseRecord{Measured: rca.MeasureCauses(a, rca.AnalysisInput{Detection: rca.DetectionInput{Baseline: &rca.DetectionBaseline{TestID: baseline}}})}}
		payload.Record.Measured.Run = run
		return rcaCauseFactsOf(payload)
	}
	before := facts("night-1", "good", "commit-a")
	for name, c := range map[string]struct {
		current     rcaCauseFacts
		found, gone string
	}{
		"the same commit":                     {facts("night-2", "good", "commit-a"), "build from x to commit-a recurring", ""},
		"another commit":                      {facts("night-2", "good", "commit-b"), "build from x to commit-b unknown", "build from x to commit-a unknown"},
		"another commit since the run before": {facts("night-2", "night-1", "commit-b"), "build from x to commit-b new", "build from x to commit-a unknown"},
	} {
		found, gone := rcaCompareRuns(c.current, &before)
		if rcaStatuses(found) != c.found || rcaStatuses(gone) != c.gone {
			t.Errorf("%s: found %+v, gone %+v", name, found, gone)
		}
	}
	// An accepted commit does not quiet the next one.
	accepted := map[string]*ReportAcceptedCause{before.causes[0].CauseKey: {Text: "known"}}
	if next := facts("night-2", "good", "commit-b"); accepted[next.causes[0].CauseKey] != nil {
		t.Fatal("accepting a build accepted another")
	}
}

// deletedRCAHistoryStore lists an analysis that is gone when it is indexed.
type deletedRCAHistoryStore struct {
	storage.RCAHistoryStore
	pending []*storage.RCAAnalysis
}

func (s deletedRCAHistoryStore) UnindexedRCAAnalyses(string, string, int) ([]*storage.RCAAnalysis, error) {
	return s.pending, nil
}

func TestRCAHistoryBackfillPassesOverADeletedAnalysis(t *testing.T) {
	server, store := baselineTestServer(t)
	if _, err := server.backfillRCAHistory(deletedRCAHistoryStore{store, []*storage.RCAAnalysis{{ID: "gone"}}}, storage.DefaultProjectID, "scenario"); err != nil {
		t.Fatal(err)
	}
}

// Runs that were not looked at may compare.
func TestRCAHistorySaysWhenItStoppedLooking(t *testing.T) {
	entry := func(id string, at int, level float64) rcaHistoryEntry {
		payload := rcaHistoryPayload(t, "e2", []float64{level}, []string{"orders"}, [2]string{"retries", "orders"})
		index := *rcaIndexOf(payload)
		index.TestID, index.RunStartedAt = id, exemplarFixtureStart.Add(time.Duration(at)*time.Hour)
		return rcaHistoryEntryOf(index)
	}
	entries := []rcaHistoryEntry{entry("night-2", 2, 5), entry("night-1", 1, 50)}
	for cut, want := range map[bool]string{false: "No earlier analyzed run offered a comparable load.", true: "None of the earlier analyzed runs that were looked at offered a comparable load; older ones were not looked at."} {
		all := newRCAHistory(entries, 2, cut, func(string) string { return "" })
		if all.Truncated != cut {
			t.Errorf("every run read is told of, and older ones may be left: %v, truncated %v", cut, all.Truncated)
		}
		run := newRCAHistory(entries, 1, cut, func(string) string { return "" }).Runs[0]
		if run.Comparison != want || len(run.Found) != 1 || strings.Contains(run.Found[0].StatusText, "There is no earlier") == cut {
			t.Errorf("cut %v: %+v", cut, run)
		}
	}
}

func TestRCAHistoryPlaces(t *testing.T) {
	a := &rca.Assessment{Graph: rca.Graph{Nodes: []rca.GraphNode{{ID: "entity:dynatrace:SERVICE-1", Label: "checkout"}}}}
	for locus, want := range map[string]string{
		"entity:dynatrace:SERVICE-1":           "checkout",
		"workload:shop/api":                    "shop/api",
		rca.GeneratorsNodeID:                   "the load generators",
		"device:Pixel 8 · Android 15":          "Pixel 8 · Android 15",
		"change:app_build+script":              "app build, script",
		"series:monitor/prometheus/http/total": "http/total · Prometheus",
		"series:event/pod_restart":             "pod restart",
	} {
		if got := rcaCausePlace(a, rca.Hypothesis{CauseLocus: locus}); got != want {
			t.Errorf("%s: %q, want %q", locus, got, want)
		}
	}
}

// What changed is named so that no two causes read alike, however much changed.
func TestRCAHistoryNamesWhatChanged(t *testing.T) {
	place := func(changes ...rca.RunChange) string {
		ordered := rca.OrderRunChanges(changes)
		a := &rca.Assessment{Changes: ordered, Hypotheses: []rca.Hypothesis{{Signature: signatures.ChangeIntroduced.Name, Supporting: ordered[0].Evidence}}}
		a.KeyCauses()
		return rcaCausePlace(a, a.Hypotheses[0])
	}
	setting := func(path, scope string) rca.RunChange {
		return rca.RunChange{Kind: rca.ChangeRuntimeSetting, Scope: scope, Subject: path}
	}
	build := rca.RunChange{Kind: rca.ChangeBuild, Scope: rca.ChangeScopeRun, Before: "1f2e3d", After: "a1b2c3"}
	if got := place(build, rca.RunChange{Kind: rca.ChangeGenerators, Scope: rca.ChangeScopeRun, Before: "2", After: "4", Context: true}); got != "build from 1f2e3d to a1b2c3" {
		t.Errorf("%q", got)
	}
	// A setting's values are not kept, so a part of the key stands for them.
	if got := place(setting("http.timeout", "buyers")); !strings.HasPrefix(got, "runtime setting http.timeout of buyers (") {
		t.Errorf("%q", got)
	}
	many := []rca.RunChange{build, setting("a", "run"), setting("b", "run"), setting("c", "run")}
	one, other := place(append(many, setting("d", "run"))...), place(append(many, setting("e", "run"))...)
	if one == other || !strings.Contains(one, " and 2 more (") {
		t.Errorf("%q, %q", one, other)
	}
	long := func(end string) rca.RunChange {
		return rca.RunChange{Kind: rca.ChangeRelease, Scope: rca.ChangeScopeRun, Before: "1", After: strings.Repeat("release-", 10) + end}
	}
	if one, other := place(long("a")), place(long("b")); one == other || len(one) > 200 {
		t.Errorf("%q, %q", one, other)
	}
}

// Runs against staging and production alternate at one load, and each is
// compared with the last one of its own environment.
func TestRCAHistoryKeepsEnvironmentsApart(t *testing.T) {
	orders, cart, load := [2]string{"retries", "orders"}, [2]string{"retries", "cart"}, []float64{10}
	in := func(environment string, causes ...[2]string) rcaAnalysisPayload {
		payload := rcaHistoryPayload(t, "e", load, []string{"orders", "cart"}, causes...)
		payload.Record.Environment = environment
		return payload
	}
	server, _, _ := rcaHistoryServer(t, true, in("Production", orders), in("staging"), in("production", orders), in("staging", cart), in("qa"), in(""))
	got := rcaHistoryOf(t, server, "")
	want := []string{"night-5", "", "night-2", "night-1", "", ""}
	for i, run := range got.Runs {
		previous := ""
		if run.Previous != nil {
			previous = run.Previous.TestID
		}
		if previous != want[i] {
			t.Errorf("%s: compared with %q, want %q: %s", run.TestID, previous, want[i], run.Comparison)
		}
	}
	if status := rcaStatuses(got.Runs[3].Found); status != "orders recurring" || !strings.HasSuffix(got.Runs[1].Comparison, "in the environment qa.") {
		t.Errorf("%s; %s", status, got.Runs[1].Comparison)
	}
	// The last good run is of the environment too.
	for run, want := range map[string]string{"night-4": "night-2", "night-5": "", "night-3": "night-1", "night-6": "night-5"} {
		got := rcaHistoryOf(t, server, "?run="+run)
		good := ""
		if got.LastGood != nil {
			good = got.LastGood.TestID
		}
		if good != want || good == "" && !strings.Contains(got.LastGoodText, "environment qa") {
			t.Errorf("%s: last good %q, want %q: %s", run, good, want, got.LastGoodText)
		}
	}
}

// The search for the last good run stops somewhere, and says that instead of that
// there is none. Of runs that started together it misses neither.
func TestRCAHistoryLastGoodRunBeyondWhatWasLookedAt(t *testing.T) {
	entry := func(id, environment string, ago int) rcaHistoryEntry {
		workload, err := json.Marshal(rcaIndexedWorkload{Environment: environment})
		if err != nil {
			t.Fatal(err)
		}
		return rcaHistoryEntryOf(storage.RCAAnalysisIndex{TestID: id, RunStartedAt: eventAt(float64(-60 * ago)), Acceptance: rca.AcceptancePassed, Validity: rca.ValidityValid, Workload: workload})
	}
	of := entry("this", "staging", 0)
	var elsewhere []rcaHistoryEntry
	for i := range rcaHistoryLookback {
		elsewhere = append(elsewhere, entry("c", "production", 6+i))
	}
	for name, tc := range map[string]struct {
		entries, beyond []rcaHistoryEntry
		good            string
		older           bool
	}{
		"none":                                 {nil, nil, "", false},
		"started together":                     {[]rcaHistoryEntry{entry("b", "production", 5), entry("a", "staging", 5)}, nil, "a", false},
		"beyond the entries":                   {[]rcaHistoryEntry{entry("b", "production", 5)}, []rcaHistoryEntry{entry("c", "production", 6), entry("d", "staging", 7)}, "d", false},
		"started together, beyond the entries": {nil, []rcaHistoryEntry{entry("d", "production", 6), entry("c", "staging", 6), entry("b", "staging", 7)}, "c", false},
		"started with the last of the entries": {[]rcaHistoryEntry{entry("b", "production", 5)}, []rcaHistoryEntry{entry("b", "production", 5), entry("a", "staging", 5), entry("c", "staging", 6)}, "a", false},
		"started with the run itself":          {[]rcaHistoryEntry{entry("b", "production", 0)}, []rcaHistoryEntry{entry("b", "production", 0), entry("a", "staging", 0), entry("c", "staging", 6)}, "c", false},
		"as many as are looked at":             {nil, elsewhere, "", false},
		"the last that is looked at":           {nil, append(slices.Clone(elsewhere), entry("d", "staging", 99)), "d", false},
		"beyond what is looked at":             {nil, append(slices.Clone(elsewhere), entry("d", "production", 98), entry("e", "staging", 99)), "", true},
	} {
		good, older, err := lastGoodRCARun(&goodRuns{left: tc.beyond}, "p", "s", append([]rcaHistoryEntry{of}, tc.entries...))
		id := ""
		if good != nil {
			id = good.TestID
		}
		if err != nil || id != tc.good || older != tc.older {
			t.Errorf("%s: %q, older %v, %v", name, id, older, err)
		}
	}
}

// goodRuns are the good runs a store has, the last test ID of those that started
// together first.
type goodRuns struct {
	storage.RCAHistoryStore
	left []rcaHistoryEntry
}

func (s *goodRuns) LastGoodRCARun(_, _ string, before time.Time, beforeTest, _, _ string) (*storage.RCAAnalysisIndex, error) {
	for _, e := range s.left {
		if at := e.index.RunStartedAt; at.Before(before) || at.Equal(before) && e.index.TestID < beforeTest {
			return &e.index, nil
		}
	}
	return nil, nil
}

// rcaHistoryServer has a scenario whose runs, an hour apart, each have an
// analysis; indexed says whether they were completed with their index.
func rcaHistoryServer(t *testing.T, indexed bool, payloads ...rcaAnalysisPayload) (*Server, *storage.SQLiteStore, []string) {
	t.Helper()
	server, store := baselineTestServer(t)
	now := time.Now().UTC().Truncate(time.Second).Add(-24 * time.Hour)
	if err := store.SaveScenario(&storage.Scenario{ID: "nightly", ProjectID: storage.DefaultProjectID, Name: "Nightly", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	var analyses []string
	for i, payload := range payloads {
		id, at := fmt.Sprintf("night-%d", i+1), now.Add(time.Duration(i)*time.Hour)
		if err := store.SaveTest(&storage.TestRecord{ID: id, ProjectID: storage.DefaultProjectID, ScenarioID: "nightly", Name: "Night " + fmt.Sprint(i+1), Status: "COMPLETE", StartTime: now, StartedAt: &at}); err != nil {
			t.Fatal(err)
		}
		analyses = append(analyses, completeRCAHistoryAnalysis(t, server, store, id, payload, at.Add(time.Minute), indexed))
	}
	server.runner.loadStoredTests()
	server.runner.loadStoredScenarios()
	return server, store, analyses
}

func completeRCAHistoryAnalysis(t *testing.T, server *Server, store *storage.SQLiteStore, run string, payload rcaAnalysisPayload, at time.Time, indexed bool) string {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, run, sha256BytesHex(append(body, at.String()...)), []byte(`{}`), at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRCAAnalysis("w", at, time.Minute); err != nil {
		t.Fatal(err)
	}
	var index *storage.RCAAnalysisIndex
	if indexed {
		index = rcaIndexOf(payload)
	}
	if ok, err := server.completeRCAAnalysis(store, created.ID, "w", storage.RCAStateCompleted, body, at, "", "", 0, index); err != nil || !ok {
		t.Fatal(ok, err)
	}
	return created.ID
}

func rcaHistoryOf(t *testing.T, server *Server, query string) RCAHistory {
	t.Helper()
	var out RCAHistory
	reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/projects/"+storage.DefaultProjectID+"/scenarios/nightly/root-cause/history"+query, nil)
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil || reply.Code != http.StatusOK {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	return out
}

func TestRCAHistoryOfAScenario(t *testing.T) {
	orders, cart := [2]string{"retries", "orders"}, [2]string{"retries", "cart"}
	both, load := []string{"orders", "cart"}, []float64{10, 20}
	breached := rcaHistoryPayload(t, "e", load, both, orders)
	breached.Assessment.Acceptance.Status = rca.AcceptanceBreached
	payloads := []rcaAnalysisPayload{
		rcaHistoryPayload(t, "e", load, both),
		breached,
		// Another load says nothing about the runs on either side of it.
		rcaHistoryPayload(t, "e", []float64{500}, both),
		rcaHistoryPayload(t, "e", load, both, orders, cart),
		rcaHistoryPayload(t, "e", load, both, cart),
	}
	for name, indexed := range map[string]bool{"indexed when completed": true, "indexed when read": false} {
		t.Run(name, func(t *testing.T) {
			server, store, _ := rcaHistoryServer(t, indexed, payloads...)
			got := rcaHistoryOf(t, server, "")
			want := []struct{ previous, found, gone string }{
				{"night-4", "cart recurring", "orders resolved"},
				{"night-2", "orders recurring, cart new", ""},
				{"", "", ""},
				{"night-1", "orders new", ""},
				{"", "", ""},
			}
			if len(got.Runs) != len(want) || got.ScenarioID != "nightly" || got.ProjectID != storage.DefaultProjectID || len(got.Notes) != 0 {
				t.Fatalf("%+v", got)
			}
			for i, w := range want {
				run, previous := got.Runs[i], ""
				if run.Previous != nil {
					previous = run.Previous.TestID
				}
				if run.TestID != fmt.Sprintf("night-%d", 5-i) || run.TestName != fmt.Sprintf("Night %d", 5-i) || previous != w.previous || rcaStatuses(run.Found) != w.found || rcaStatuses(run.Gone) != w.gone || run.Summary == "" || run.Comparison == "" {
					t.Errorf("run %d: %+v", i, run)
				}
			}
			if !strings.Contains(got.Runs[2].Comparison, "comparable load") {
				t.Errorf("%s", got.Runs[2].Comparison)
			}
			if len(got.Causes) != 2 || len(got.Causes[0].Tests) != 2 || got.Causes[0].Text != "Found in 2 of 5 analyzed runs" || !got.Causes[0].FirstFound.Before(got.Causes[0].LastFound) {
				t.Errorf("%+v", got.Causes)
			}
			if got.LastGood == nil || got.LastGood.TestID != "night-4" {
				t.Errorf("last good %+v", got.LastGood)
			}

			// As of an earlier run, what came later is not told.
			then := rcaHistoryOf(t, server, "?run=night-2&limit=1")
			if got.Truncated || !then.Truncated {
				t.Errorf("older runs than those told of: %v, %v", got.Truncated, then.Truncated)
			}
			if len(then.Runs) != 1 || then.Runs[0].TestID != "night-2" || rcaStatuses(then.Runs[0].Found) != "orders new" || then.LastGood == nil || then.LastGood.TestID != "night-1" {
				t.Errorf("%+v", then)
			}
			// The latest completed revision of a run is the one that counts.
			completeRCAHistoryAnalysis(t, server, store, "night-5", rcaHistoryPayload(t, "e", load, nil), time.Now(), indexed)
			if again := rcaHistoryOf(t, server, ""); again.Runs[0].Revision != 2 || rcaStatuses(again.Runs[0].Gone) != "orders unknown, cart unknown" {
				t.Errorf("%+v", again.Runs[0])
			}
		})
	}
}

func TestRCAHistoryRefusals(t *testing.T) {
	server, store, _ := rcaHistoryServer(t, true, rcaHistoryPayload(t, "e", nil, nil))
	if err := store.SaveTest(&storage.TestRecord{ID: "elsewhere", ProjectID: storage.DefaultProjectID, Name: "elsewhere", Status: "COMPLETE", StartTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	server.runner.loadStoredTests()
	base := "/api/v1/projects/" + storage.DefaultProjectID + "/scenarios/"
	for path, code := range map[string]int{
		base + "missing/root-cause/history":                             http.StatusNotFound,
		"/api/v1/projects/another/scenarios/nightly/root-cause/history": http.StatusNotFound,
		base + "nightly/root-cause/history?run=elsewhere":               http.StatusNotFound,
		base + "nightly/root-cause/history?limit=0":                     http.StatusBadRequest,
		base + "nightly/root-cause/history?limit=51":                    http.StatusBadRequest,
		base + "nightly/root-cause/history?limit=50":                    http.StatusOK,
	} {
		if reply := timeslotRequest(t, server, http.MethodGet, path, nil); reply.Code != code {
			t.Errorf("%s: %d %s", path, reply.Code, reply.Body.String())
		}
	}
}

func TestRCAHistoryRevisionDiff(t *testing.T) {
	orders, cart, api := [2]string{"retries", "orders"}, [2]string{"retries", "cart"}, [2]string{"retries", "api"}
	first := rcaHistoryPayload(t, "e", nil, nil, orders, cart)
	first.Inputs = rca.InputDigests{Archive: "a", EvidenceRevision: 1, Engine: "e"}
	second := rcaHistoryPayload(t, "e", nil, nil, cart, api)
	second.Inputs = rca.InputDigests{Archive: "a", EvidenceRevision: 2, Mapping: "m", Engine: "e"}
	second.Assessment.Hypotheses[0].Confidence = rca.ConfidenceMedium
	server, store, analyses := rcaHistoryServer(t, true, first)
	later := completeRCAHistoryAnalysis(t, server, store, "night-1", second, time.Now(), true)
	base := "/api/v1/tests/night-1/archive/root-cause/analyses/"
	read := func(path string, code int) RCARevisionDiff {
		t.Helper()
		var out RCARevisionDiff
		reply := timeslotRequest(t, server, http.MethodGet, base+path, nil)
		if reply.Code != code || json.Unmarshal(reply.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", path, reply.Code, reply.Body.String())
		}
		return out
	}
	got := read(later+"/diff", http.StatusOK)
	var said []string
	for _, h := range got.Hypotheses {
		said = append(said, h.Place+" "+h.Change+": "+h.Text)
	}
	want := []string{"cart changed: Ranked #1, was #2; medium confidence, was high", "api added: Added at #2 with high confidence", "orders removed: Removed; it was #1 with high confidence"}
	if !slices.Equal(said, want) || got.Against == nil || got.Against.Revision != 1 || got.Analysis.Revision != 2 || got.TestID != "night-1" ||
		got.Summary != "1 hypothesis added, 1 removed, 1 changed in rank or confidence." || len(got.Notes) != 0 {
		t.Fatalf("%v\n%+v", said, got)
	}
	if len(got.Inputs) != 2 || got.Inputs[0].Input != "evidence" || got.Inputs[1].Input != "mapping" {
		t.Fatalf("%+v", got.Inputs)
	}
	if same := read(later+"/diff?against="+later, http.StatusOK); len(same.Hypotheses)+len(same.Inputs) != 0 || !strings.Contains(same.Summary, "the same") {
		t.Fatalf("%+v", same)
	}
	if got.Revisions[0].AnalysisID != analyses[0] || len(got.Revisions) != 1 {
		t.Fatalf("%+v", got.Revisions)
	}
	if only := read(analyses[0]+"/diff", http.StatusOK); only.Against != nil || len(only.Revisions) != 1 || only.Revisions[0].Revision != 2 || !strings.Contains(only.Summary, "first") {
		t.Fatalf("%+v", only)
	}
	read(later+"/diff?against=missing", http.StatusNotFound)
	queued, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, "night-1", strings.Repeat("c", 64), []byte(`{}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	read(queued.ID+"/diff", http.StatusConflict)
	read(later+"/diff?against="+queued.ID, http.StatusConflict)
	// Another engine may judge the same evidence differently.
	second.Assessment.Inputs.Engine, second.Inputs.Engine = "e2", "e2"
	if other := newRCARevisionDiff(first, second); len(other.Notes) != 1 || other.Inputs[len(other.Inputs)-1].Input != "engine" {
		t.Fatalf("%+v", other)
	}
}

// A brief tells a cause by its key: what it is called and what else has its name
// do not matter, and one the other run could not have found is unknown.
func TestRCAHistoryInTheBrief(t *testing.T) {
	orders, cart := [2]string{"retries", "orders"}, [2]string{"retries", "cart"}
	view := func(measured []string, causes ...[2]string) *ReportRootCause {
		payload := rcaHistoryPayload(t, "e", nil, measured, causes...)
		out := reportRootCauseFromV2(payload.Assessment, nil)
		out.facts = rcaCauseFactsOf(payload)
		return &out
	}
	states := func(current, baseline *ReportRootCause) (string, int) {
		t.Helper()
		var ids []string
		for _, f := range agentRCAFindings("baseline", &RunArchiveReport{RootCauseView: baseline}) {
			ids = append(ids, f.ID)
		}
		findings := agentRCAFindings("run", &RunArchiveReport{RootCauseView: current})
		_, resolved := assignAgentBaselineState(findings, ids, true, agentUncomparedCauses(current, baseline))
		var out []string
		for _, f := range findings {
			out = append(out, f.BaselineState)
		}
		return strings.Join(out, " "), resolved
	}
	both := []string{"orders", "cart"}
	for name, c := range map[string]struct {
		current, baseline *ReportRootCause
		states            string
		resolved          int
	}{
		"one came back, one is new": {view(both, orders, cart), view(both, orders), "recurring new", 0},
		"one is gone":               {view(both, cart), view(both, orders, cart), "recurring", 1},
		"one was not measured now":  {view([]string{"cart"}, cart), view(both, orders, cart), "recurring", 0},
		"nor before":                {view(both, orders, cart), view([]string{"orders"}, orders), "recurring unknown", 0},
	} {
		if got, resolved := states(c.current, c.baseline); got != c.states || resolved != c.resolved {
			t.Errorf("%s: %q, %d resolved", name, got, resolved)
		}
	}
	old := &ReportRootCause{Source: reportRootCauseV1, Observations: []ReportObservation{{Title: "Retries"}}}
	if got, resolved := states(view(both, orders), old); got != "unknown" || resolved != 0 {
		t.Errorf("against a run summary: %q, %d resolved", got, resolved)
	}
	if got, resolved := states(old, old); got != "" || resolved != 0 {
		t.Errorf("two run summaries, which name no cause: %q, %d resolved", got, resolved)
	}
}

// An observation that the other run's list was too short for, or that its source
// does not look for, is neither new nor resolved.
func TestObservationsOfACutListInTheBrief(t *testing.T) {
	names := func(n int) (out []RootCauseFinding) {
		for i := range n {
			out = append(out, RootCauseFinding{Category: observationOracle, Severity: "warning", Title: fmt.Sprint("Oracle ", i)})
		}
		return out
	}
	v2 := func(findings []RootCauseFinding, report *RunArchiveReport) *ReportRootCause {
		view := &ReportRootCause{Source: reportRootCauseV2}
		view.observe(report, findings)
		return view
	}
	v1 := func(n int) *ReportRootCause {
		view := reportRootCauseFromV1(RunRootCauseSummary{TopFindings: names(n)})
		return &view
	}
	quiet, unopened := &RunArchiveReport{}, &RunArchiveReport{DeviceSessionsUnopened: []DeviceSessionUnopened{{Group: "g"}}}
	for name, tc := range map[string]struct {
		current, baseline         *ReportRootCause
		fresh, unknown, recurring int
		resolved                  int
	}{
		"both whole":                   {v2(names(3), quiet), v2(names(2), quiet), 1, 0, 2, 0},
		"one is gone":                  {v2(names(2), quiet), v2(names(3), quiet), 0, 0, 2, 1},
		"the baseline was cut":         {v2(append(names(25)[22:], names(2)...), quiet), v2(names(25), quiet), 0, 3, 2, 18},
		"this run was cut":             {v2(names(25), quiet), v2(names(25)[4:22], quiet), 4, 0, 16, 0},
		"a full summary":               {v2(names(8), quiet), v1(rootCauseMaxTopFindings), 0, 2, 6, 0},
		"a summary with room":          {v2(names(3), quiet), v1(2), 1, 0, 2, 0},
		"a summary names no devices":   {v2(names(1), unopened), v1(1), 0, 1, 1, 0},
		"devices of two analyses":      {v2(names(1), unopened), v2(names(1), quiet), 1, 0, 1, 0},
		"a baseline that says nothing": {v2(names(2), quiet), nil, 0, 2, 0, 0},
	} {
		ids := []string{}
		if tc.baseline != nil {
			for _, f := range agentObservationFindings("baseline", &RunArchiveReport{RootCauseView: tc.baseline}) {
				ids = append(ids, f.ID)
			}
		}
		findings := agentObservationFindings("run", &RunArchiveReport{RootCauseView: tc.current})
		_, resolved := assignAgentBaselineState(findings, ids, true, agentUncomparedCauses(tc.current, tc.baseline))
		states := map[string]int{}
		for _, f := range findings {
			states[f.BaselineState]++
		}
		if states[agentBaselineNew] != tc.fresh || states[agentBaselineUnknown] != tc.unknown || states[agentBaselineRecurring] != tc.recurring || resolved != tc.resolved {
			t.Errorf("%s: %v, %d resolved", name, states, resolved)
		}
	}
}

// What a stored analysis lost to its size is not said to be gone, or new.
func TestARevisionThatWasCutLosesNoCause(t *testing.T) {
	both := []string{"orders", "cart"}
	whole := rcaHistoryPayload(t, "e", nil, both, [2]string{"retries", "orders"}, [2]string{"retries", "cart"})
	cut := rcaHistoryPayload(t, "e", nil, both, [2]string{"retries", "orders"})
	whole.Assessment.Revision, cut.Assessment.Revision = 1, 3
	if diff := newRCARevisionDiff(whole, cut); !strings.Contains(diff.Summary, "1 removed") {
		t.Fatalf("%+v", diff)
	}
	cut.Assessment.HypothesesCut = 1
	for _, diff := range []RCARevisionDiff{newRCARevisionDiff(whole, cut), newRCARevisionDiff(cut, whole)} {
		if len(diff.Hypotheses) != 1 || !strings.Contains(diff.Hypotheses[0].Text, "revision 3 does not list all it found") || !strings.Contains(diff.Summary, "0 hypotheses added, 0 removed") {
			t.Errorf("%+v", diff)
		}
	}
	index := rcaIndexOf(cut)
	if index == nil || !strings.Contains(string(index.Measured), `"hypotheses_cut":true`) {
		t.Errorf("%+v", index)
	}
}
