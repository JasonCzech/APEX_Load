package rca

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// podAssessment is a run whose checkout slowed after the CPU of one pod rose.
func podAssessment(t *testing.T, workload, pod string, labelled bool) (*Assessment, AnalysisInput) {
	t.Helper()
	nodes := []string{InfrastructureNodeID(InfraPod, pod)}
	anomalies, series, input := placesFixture(7*time.Minute, "", 1, nodes...)
	place := GraphPlacement{Pod: pod}
	infrastructure := map[string][]string{InfraPod: {pod}}
	if labelled {
		place.Workload, infrastructure[InfraWorkload] = workload, []string{workload}
	}
	input.Observations[0].Infrastructure, input.Observations[0].Placements = infrastructure, []GraphPlacement{place}
	input.Mappings = []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", NodeID: InfrastructureNodeID(InfraWorkload, workload), Decision: MappingApproved}}
	a := &Assessment{Anomalies: anomalies}
	a.Graph, _ = BuildGraph(input, nil)
	a.Detection.Judged = allJudged(series)
	a.Hypotheses, a.Verdicts, _, _ = hypothesize(anomalies, series, a.Detection.Judged, a.Graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
	nameNodes(a.Anomalies, series)
	a.keyCauses(causeNodes(series), nil)
	return a, AnalysisInput{Graph: input, Detection: DetectionInput{Series: series, Levels: oneLevel(200)}}
}

func podCause(t *testing.T, a *Assessment) Hypothesis {
	t.Helper()
	h := hypothesisFor(a.Hypotheses, "resource_pressure")
	if h == nil || h.CauseKey == "" {
		t.Fatalf("%+v", a.Hypotheses)
	}
	return *h
}

// A rollout renames every pod; the cause is still the workload's.
func TestCauseKeySurvivesAPodRename(t *testing.T) {
	for name, labelled := range map[string]bool{"workload labelled": true, "read from the pod's name": false} {
		t.Run(name, func(t *testing.T) {
			before, _ := podAssessment(t, "shop/api", "shop/api-6d5b8f7c9d-x2x4k", labelled)
			after, _ := podAssessment(t, "shop/api", "shop/api-7c9d6d5b8f-bbq7z", labelled)
			a, b := podCause(t, before), podCause(t, after)
			if a.CauseLocus != "workload:shop/api" || a.CauseKey != b.CauseKey {
				t.Fatalf("%s %s, then %s %s", a.CauseKey, a.CauseLocus, b.CauseKey, b.CauseLocus)
			}
			other, _ := podAssessment(t, "shop/cart", "shop/cart-6d5b8f7c9d-x2x4k", labelled)
			if c := podCause(t, other); c.CauseKey == a.CauseKey {
				t.Fatalf("another workload has the same key: %s", c.CauseLocus)
			}
		})
	}
}

// An analysis stored before keys gets those a new one would.
func TestKeyCausesOfAStoredAnalysis(t *testing.T) {
	a, _ := podAssessment(t, "shop/api", "shop/api-6d5b8f7c9d-x2x4k", true)
	want := podCause(t, a)
	for i := range a.Hypotheses {
		a.Hypotheses[i].CauseKey, a.Hypotheses[i].CauseLocus = "", ""
	}
	body, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var stored Assessment
	if err := json.Unmarshal(body, &stored); err != nil {
		t.Fatal(err)
	}
	stored.KeyCauses()
	if got := podCause(t, &stored); got.CauseKey != want.CauseKey || got.CauseLocus != want.CauseLocus {
		t.Fatalf("%s %s, want %s %s", got.CauseKey, got.CauseLocus, want.CauseKey, want.CauseLocus)
	}
	(*Assessment)(nil).KeyCauses()
}

func TestLastingPlaces(t *testing.T) {
	entity := func(id string) string { return EntityNodeID("dynatrace", id) }
	contains := func(from, to string) GraphEdge { return GraphEdge{Kind: EdgeContains, From: from, To: to, Used: true} }
	graph := Graph{
		Nodes:   []GraphNode{{ID: EntityNodeID("appdynamics", "node:7"), Type: "node"}, {ID: EntityNodeID("appdynamics", "tier:3"), Type: "tier"}},
		Aliases: map[string]string{entity("CLASSIC-1"): entity("SERVICE-1")},
		Edges: []GraphEdge{
			contains("workload:shop/api", "pod:shop/api-0"),
			contains(EntityNodeID("appdynamics", "tier:3"), EntityNodeID("appdynamics", "node:7")),
			contains(entity("PROCESS_GROUP-1"), entity("PROCESS_GROUP_INSTANCE-1")),
			// Two instances that name each other lead nowhere.
			contains(entity("PROCESS-1"), entity("PROCESS-2")), contains(entity("PROCESS-2"), entity("PROCESS-1")),
			{Kind: EdgeMeasuredBy, From: "dependency:jdbc:orders", To: SourceNodeID("bound"), Used: true},
			{Kind: EdgeMeasuredBy, From: "dependency:jdbc:offered", To: SourceNodeID("offered")},
		},
	}
	places := newLastingPlaces(graph, map[string]string{"Rack phone 4": "Pixel 8 · Android 15"})
	for name, c := range map[string]struct {
		nodes []string
		want  string
	}{
		"a service before its pod's workload": {[]string{"pod:shop/api-0", "service:api"}, "service:api"},
		"a pod's workload before its host":    {[]string{"infrastructure:host:10.0.0.4", "pod:shop/api-0"}, "workload:shop/api"},
		"a pod no workload can be read from":  {[]string{"pod:shop/standalone"}, ""},
		"a cluster node":                      {[]string{"node:worker-1"}, "node:worker-1"},
		"a classic ID":                        {[]string{entity("CLASSIC-1")}, entity("SERVICE-1")},
		"a process group's instance":          {[]string{entity("PROCESS_GROUP_INSTANCE-1")}, entity("PROCESS_GROUP-1")},
		"an instance of nothing":              {[]string{entity("PROCESS_GROUP_INSTANCE-2")}, ""},
		"instances of each other":             {[]string{entity("PROCESS-1")}, ""},
		"an AppDynamics node":                 {[]string{EntityNodeID("appdynamics", "node:7")}, EntityNodeID("appdynamics", "tier:3")},
		"a bound source":                      {[]string{SourceNodeID("bound")}, "dependency:jdbc:orders"},
		"a source offered a binding":          {[]string{SourceNodeID("offered")}, ""},
		"one load generator":                  {[]string{GeneratorNodeID("gen-2")}, GeneratorsNodeID},
		"a device of a known kind":            {[]string{DeviceNodeID("Rack phone 4")}, DeviceNodeID("Pixel 8 · Android 15")},
		"a device of no known kind":           {[]string{DeviceNodeID("Rack phone 5")}, DeviceNodeID("Rack phone 5")},
		"nothing":                             {nil, ""},
	} {
		if got := places.best(c.nodes); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestLastingSeries(t *testing.T) {
	for id, want := range map[string]string{
		"monitor/prometheus/src-1/http/errors/0123456789ab": "monitor/prometheus/http/errors",
		"imported/ds-1/queue depth/0123456789ab":            "imported/queue depth",
		"event/kube/shop/api-6d5b8f7c9d-x2x4k/pod_restart":  "event/pod_restart",
		"generator/gen-1/cpu":                               "generator/gen-1/cpu",
	} {
		if got := lastingSeries(id); got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
}

// What changed is placed by its kinds and keyed by the changes themselves: the
// next build is another cause, so accepting one says nothing of the next.
func TestCauseKeyOfAChangeSinceTheBaseline(t *testing.T) {
	key := func(changes ...RunChange) (string, string) {
		a := Assessment{Changes: OrderRunChanges(changes)}
		h := Hypothesis{Signature: signatures.ChangeIntroduced.Name}
		// A hypothesis names only the likeliest of them.
		for _, c := range a.Changes[:min(5, len(a.Changes))] {
			h.Supporting = append(h.Supporting, c.Evidence...)
		}
		a.Hypotheses = []Hypothesis{h}
		a.keyCauses(nil, nil)
		return a.Hypotheses[0].CauseKey, a.Hypotheses[0].CauseLocus
	}
	app, script := RunChange{Kind: ChangeAppBuild, Scope: "Phones", Before: "1", After: "2"}, RunChange{Kind: ChangeScript, Scope: ChangeScopeRun, Before: "a", After: "b"}
	first, locus := key(app, script)
	again, _ := key(script, app, RunChange{Kind: ChangePacing, Scope: ChangeScopeRun, Before: "1", After: "2", Context: true})
	if locus != "change:app_build+script" || first != again {
		t.Fatalf("%s: %s %s", locus, first, again)
	}
	next := script
	next.Before, next.After = "b", "c"
	unnamed := RunChange{Kind: ChangePacing, Scope: ChangeScopeRun, Before: "1", After: "2"}
	// What comes and goes by itself is no other cause, unless it is all there is.
	generators := RunChange{Kind: ChangeGenerators, Scope: ChangeScopeRun, Before: "2", After: "3"}
	doubtful, unsaid := RunChange{Kind: ChangeData, Scope: "shop", Subject: "users", Uncertain: true}, RunChange{Kind: ChangeBuild, Scope: ChangeScopeRun, Before: "c", After: ChangeUnrecorded}
	devices := RunChange{Kind: ChangeWorkload, Scope: "shop", Subject: ChangeSubjectDevices, Before: "2 Pixel 8", After: "3 Pixel 8"}
	unlisted := RunChange{Kind: ChangeAppBuild, Scope: "Phones", Subject: "com.example.till", Before: "7", After: ChangeNone, Uncertain: true, Unlisted: true}
	if same, at := key(app, script, unlisted); same != first || at != locus {
		t.Errorf("an app the run did not list made it another cause: %s", at)
	}
	removed := unlisted
	// Also where no device confirmed the build that was taken away.
	for _, removed.Uncertain = range []bool{true, false} {
		removed.Unlisted = false
		if other, _ := key(app, script, removed); other == first {
			t.Error("an app that was taken away is no change")
		}
	}
	if same, at := key(app, script, generators, devices, doubtful, unsaid); same != first || at != locus {
		t.Errorf("incidental differences made it another cause: %s", at)
	}
	// A build that nothing confirms, or that the baseline did not record, still names
	// the build: the next is another cause.
	for name, change := range map[string]func(string) RunChange{
		"an app build no device confirmed": func(v string) RunChange {
			return RunChange{Kind: ChangeAppBuild, Scope: "Phones", Before: "40", After: v, Uncertain: true}
		},
		"an app build of an unrecorded one": func(v string) RunChange {
			return RunChange{Kind: ChangeAppBuild, Scope: "Phones", Before: ChangeUnrecorded, After: v}
		},
		"a commit after an unrecorded one": func(v string) RunChange {
			return RunChange{Kind: ChangeBuild, Scope: ChangeScopeRun, Before: ChangeUnrecorded, After: v}
		},
		"a script that may only differ in a note": func(v string) RunChange {
			return RunChange{Kind: ChangeScript, Scope: "shop", Before: "aaaa", After: v, Uncertain: true}
		},
	} {
		tonight, _ := key(unnamed, change("41"))
		if again, _ := key(change("41"), unnamed); again != tonight {
			t.Errorf("%s: the same one is another cause", name)
		}
		if tomorrow, _ := key(unnamed, change("42")); tomorrow == tonight {
			t.Errorf("%s: the next one is the same cause", name)
		}
	}
	alone, _ := key(generators)
	if _, at := key(generators); at != "change:generators" {
		t.Error(at)
	}
	more := generators
	more.After = "4"
	if other, _ := key(more); other == alone {
		t.Error("three generators are four")
	}
	// Two changes of a setting whose values are not said are told apart.
	setting := func(versions string) RunChange {
		return RunChange{Kind: ChangeRuntimeSetting, Scope: "shop", Subject: "http.timeout_ms", Versions: versions}
	}
	one, _ := key(setting("a>b"))
	if same, _ := key(setting("a>b")); same != one {
		t.Error("the same change of a setting is another cause")
	}
	if next, _ := key(setting("b>c")); next == one {
		t.Error("the next change of a setting is the same cause")
	}
	// One setting changed in several groups is one change, told by what it was in each.
	of := func(group, versions string) RunChange {
		c := setting(versions)
		c.Scope = group
		return c
	}
	groups, _ := key(of("a", "1>2"), of("b", "3>4"))
	if same, _ := key(of("b", "3>4"), of("a", "1>2")); same != groups {
		t.Error("the order of the groups makes it another cause")
	}
	if other, _ := key(of("a", "1>2"), of("b", "3>5")); other == groups {
		t.Error("another change in the second group is the same cause")
	}
	if body, err := json.Marshal(OrderRunChanges([]RunChange{of("a", "1>2")})); err != nil || strings.Contains(string(body), "1>2") || strings.Contains(string(body), `1\u003e2`) || strings.Contains(strings.ToLower(string(body)), "versions") {
		t.Errorf("what the setting was is told: %s %v", body, err)
	}
	for name, changes := range map[string][]RunChange{"another script": {app, next}, "one more change": {app, script, unnamed}, "one alone": {script}} {
		if other, _ := key(changes...); other == first {
			t.Errorf("%s is the same cause", name)
		}
	}
}

// judgedBy reports whether an analysis could have found a cause that another did,
// each by its own run.
func judgedBy(m, by MeasuredCauses, signature, locus string) bool {
	return m.Missed(by, CauseKey(signature, locus), signature, locus) == ""
}

func TestMeasureCauses(t *testing.T) {
	a, input := podAssessment(t, "shop/api", "shop/api-6d5b8f7c9d-x2x4k", true)
	cause := podCause(t, a)
	measured := MeasureCauses(a, input)
	if !judgedBy(measured, measured, cause.Signature, cause.CauseLocus) {
		t.Fatalf("what was found was not judged: %+v", measured)
	}
	if judgedBy(measured, measured, cause.Signature, "workload:shop/cart") {
		t.Fatal("a workload nothing measured was judged")
	}
	// Other evidence at the place says nothing about this cause there.
	elsewhere := measured
	elsewhere.Loci = []string{locusKey(signatures.KindConsumerLag, ScopeTime, cause.CauseLocus)}
	if judgedBy(elsewhere, measured, cause.Signature, cause.CauseLocus) {
		t.Fatal("a cause was judged where only another kind of evidence was measured")
	}
	// Nor does a list that was cut.
	full := a.Limitations
	a.Limitations = append(slices.Clone(full), Limitation{Code: LimitationHypothesesTruncated})
	if judgedBy(MeasureCauses(a, input), measured, cause.Signature, cause.CauseLocus) || !judgedBy(measured, measured, cause.Signature, cause.CauseLocus) {
		t.Fatal("a cause that may have been cut was judged")
	}
	a.Limitations = full
	if judgedBy(measured, measured, signatures.ConsumerLag.Name, cause.CauseLocus) {
		t.Fatal("a signature without its evidence was judged")
	}
	if judgedBy(measured, measured, signatures.ChangeIntroduced.Name, "change:script") {
		t.Fatal("changes were judged without a baseline")
	}
	input.Detection.Baseline = &DetectionBaseline{TestID: "base"}
	since := *a
	since.Hypotheses = []Hypothesis{{Signature: signatures.ChangeIntroduced.Name, CauseLocus: "change:script", CauseKey: CauseKey(signatures.ChangeIntroduced.Name, "change:script")}}
	if changed := MeasureCauses(&since, input); !judgedBy(changed, changed, signatures.ChangeIntroduced.Name, "change:script") {
		t.Fatal("changes were not judged against the baseline")
	}
	input.Detection.Baseline = nil
	// A symptom whose evidence was missing may have had the cause.
	verdicts := slices.Clone(a.Verdicts)
	a.Verdicts = append(a.Verdicts, SymptomVerdicts{Symptom: "s2", Signatures: []SignatureVerdict{{Signature: cause.Signature, Verdict: signatures.MissingEvidence}}})
	if judgedBy(MeasureCauses(a, input), measured, cause.Signature, cause.CauseLocus) {
		t.Fatal("a signature one symptom lacked the evidence for was judged")
	}
	// Without any symptom, what was measured was judged.
	a.Verdicts = nil
	if !judgedBy(MeasureCauses(a, input), measured, cause.Signature, cause.CauseLocus) {
		t.Fatal("a run without symptoms judged nothing")
	}
	a.Verdicts = verdicts
	if stored := MeasuredCausesOf(a); !slices.Contains(stored.Signatures, cause.Signature) || judgedBy(stored, measured, cause.Signature, cause.CauseLocus) {
		t.Fatalf("an analysis that did not record where it measured: %+v", stored)
	}
	a.Detection.Status = DetectionSkipped
	if got := MeasureCauses(a, input); len(got.Signatures)+len(got.Loci) != 0 {
		t.Fatalf("detection did not run: %+v", got)
	}
	if got := MeasureCauses(nil, input); len(got.Signatures) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Whether an analysis could have found another's cause: every kind of evidence
// that showed it, where it was, against the same.
func TestMissedCauses(t *testing.T) {
	const run, before = "run-2", "run-1"
	signature, locus := signatures.ResourcePressure.Name, "workload:shop/api"
	key := CauseKey(signature, locus)
	cpu, memory := signatures.KindCPU, signatures.KindMemory
	by := func(baseline string, shown ...CauseEvidence) MeasuredCauses {
		return MeasuredCauses{Run: before, Baseline: baseline, Shown: map[string][]CauseEvidence{key: shown}}
	}
	at := func(baseline string, evidence ...CauseEvidence) MeasuredCauses {
		out := MeasuredCauses{Run: run, Baseline: baseline, Signatures: []string{signature}}
		for _, e := range evidence {
			out.Loci = append(out.Loci, locusKey(e.Kind, e.Scope, locus))
		}
		return out
	}
	within, against := CauseEvidence{cpu, ScopeTime}, CauseEvidence{cpu, ScopeLoad}
	cut := at("", within)
	cut.HypothesesCut = true
	beside := at("", within)
	beside.Beside = []string{key}
	for name, c := range map[string]struct {
		m, by MeasuredCauses
		want  string
	}{
		"judged the same":                      {at("", within), by("", within), ""},
		"only the other kind measured":         {at("", CauseEvidence{memory, ScopeTime}), by("", within), CauseNotMeasured},
		"one of two kinds measured":            {at("", within), by("", within, CauseEvidence{memory, ScopeTime}), CauseNotMeasured},
		"no baseline now":                      {at("", within), by("base", against), CauseOtherBaseline},
		"the run that had it is the baseline":  {at(before, within, against), by("base", against), CauseOtherBaseline},
		"the same baseline":                    {at("base", within, against), by("base", against), ""},
		"the same baseline, not judged":        {at("base", within), by("base", against), CauseNotMeasured},
		"it is the baseline the cause is over": {at("older", within), by(run, against), ""},
		"what showed it is not known":          {at("", within), by(""), CauseNotMeasured},
		"causes left out":                      {cut, by("", within), CauseNotMeasured},
		"part of a cause elsewhere":            {beside, by("", within), CauseBeside},
	} {
		if got := c.m.Missed(c.by, key, signature, locus); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// What an analysis did not get to, or dropped, it did not look for.
func TestUnfinishedAnalysesJudgeNoCause(t *testing.T) {
	a, input := podAssessment(t, "shop/api", "shop/api-6d5b8f7c9d-x2x4k", true)
	cause, whole := podCause(t, a), MeasureCauses(a, input)
	if len(whole.Shown[cause.CauseKey]) != 1 || whole.Shown[cause.CauseKey][0] != (CauseEvidence{signatures.KindCPU, ScopeTime}) {
		t.Fatalf("%+v", whole.Shown)
	}
	for name, c := range map[string]struct {
		change func(*Assessment)
		judged bool
	}{
		"whole": {func(*Assessment) {}, true},
		"no time for the reach": {func(a *Assessment) {
			a.Limitations = []Limitation{{Code: LimitationStageSkipped, Detail: "impact reach: x"}}
		}, true},
		"no time for the hypotheses": {func(a *Assessment) {
			a.Limitations = []Limitation{{Code: LimitationStageSkipped, Detail: "hypotheses: x"}}
		}, false},
		"no time for the graph": {func(a *Assessment) { a.Limitations = []Limitation{{Code: LimitationStageSkipped, Detail: "graph: x"}} }, false},
		"no time for all load responses": {func(a *Assessment) {
			a.Limitations = []Limitation{{Code: LimitationStageSkipped, Detail: "load response: x"}}
		}, false},
		"some of the cause's changes cut": {func(a *Assessment) {
			a.Detection.Judged.markCut(input.Detection.Series[1].ID, detectStart, detectStart)
		}, false},
		"some of the symptom's cut": {func(a *Assessment) { a.Detection.Judged.markCut(symptomSeries, detectStart, detectStart) }, false},
		"cut to fit its size":       {func(a *Assessment) { a.HypothesesCut = 1 }, false},
	} {
		later, input := podAssessment(t, "shop/api", "shop/api-7c9d6d5b8f-bbq7z", true)
		later.Hypotheses, later.Verdicts = nil, nil
		c.change(later)
		if got := judgedBy(MeasureCauses(later, input), whole, cause.Signature, cause.CauseLocus); got != c.judged {
			t.Errorf("%s: judged %t", name, got)
		}
	}
}

// Two databases behind one symptom are one cause, keyed by the one that moved more.
// Where the other did in another run, neither is said to be gone.
func TestACauseWithEvidenceInTwoPlaces(t *testing.T) {
	const x, y = "service:orders-db", "service:stock-db"
	run := func(ordersPeak, stockPeak float64) MeasuredCauses {
		a := Assessment{Hypotheses: []Hypothesis{{Signature: signatures.PoolExhaustion.Name, Chain: []ChainStep{{From: "x", To: "s"}, {From: "y", To: "s"}}}}}
		var input AnalysisInput
		for id, of := range map[string]struct {
			node string
			peak float64
		}{"x": {x, ordersPeak}, "y": {y, stockPeak}} {
			a.Graph.Nodes = append(a.Graph.Nodes, GraphNode{ID: of.node})
			a.Anomalies = append(a.Anomalies, Anomaly{ID: id, Series: "monitor/prometheus/" + id + "/pool/0", Scope: ScopeTime, PeakZ: of.peak, Nodes: []string{of.node}})
			input.Detection.Series = append(input.Detection.Series, Series{ID: "monitor/prometheus/" + id + "/pool/0", Kind: SeriesProvider, Role: RoleCause, Measures: signatures.KindPool, Nodes: []string{of.node}})
		}
		a.Detection.Judged = allJudged(input.Detection.Series)
		a.keyCauses(nil, nil)
		return MeasureCauses(&a, input)
	}
	before, after := run(20, 10), run(10, 20)
	for _, c := range []struct {
		m, by MeasuredCauses
		locus string
	}{{after, before, x}, {before, after, y}} {
		key := CauseKey(signatures.PoolExhaustion.Name, c.locus)
		if len(c.by.Shown[key]) == 0 {
			t.Fatalf("%s did not show: %+v", c.locus, c.by)
		}
		if got := c.m.Missed(c.by, key, signatures.PoolExhaustion.Name, c.locus); got != CauseBeside {
			t.Errorf("%s: %q", c.locus, got)
		}
	}
}
