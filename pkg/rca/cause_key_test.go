package rca

import (
	"encoding/json"
	"slices"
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

// What changed is named by its kinds: the next change of the same kind is the
// same cause, whatever its values.
func TestCauseKeyOfAChangeSinceTheBaseline(t *testing.T) {
	key := func(changes ...RunChange) (string, string) {
		a := Assessment{}
		h := Hypothesis{Signature: signatures.ChangeIntroduced.Name}
		for _, c := range OrderRunChanges(changes) {
			h.Supporting = append(h.Supporting, c.Evidence...)
		}
		a.Hypotheses = []Hypothesis{h}
		a.keyCauses(nil, nil)
		return a.Hypotheses[0].CauseKey, a.Hypotheses[0].CauseLocus
	}
	first, locus := key(RunChange{Kind: ChangeAppBuild, Scope: "Phones", Before: "1", After: "2"}, RunChange{Kind: ChangeScript, Scope: ChangeScopeRun, Before: "a", After: "b"})
	again, _ := key(RunChange{Kind: ChangeScript, Scope: ChangeScopeRun, Before: "b", After: "c"}, RunChange{Kind: ChangeAppBuild, Scope: "Tablets", Before: "2", After: "3"})
	other, _ := key(RunChange{Kind: ChangePacing, Scope: ChangeScopeRun, Before: "1", After: "2"})
	if locus != "change:app_build+script" || first != again || first == other {
		t.Fatalf("%s: %s %s %s", locus, first, again, other)
	}
}

func TestMeasureCauses(t *testing.T) {
	a, input := podAssessment(t, "shop/api", "shop/api-6d5b8f7c9d-x2x4k", true)
	cause := podCause(t, a)
	measured := MeasureCauses(a, input)
	if !measured.Judged(cause.Signature, cause.CauseLocus) {
		t.Fatalf("what was found was not judged: %+v", measured)
	}
	if measured.Judged(cause.Signature, "workload:shop/cart") {
		t.Fatal("a workload nothing measured was judged")
	}
	// Other evidence at the place says nothing about this cause there.
	elsewhere := measured
	elsewhere.Loci = []string{locusKey(signatures.KindConsumerLag, cause.CauseLocus)}
	if elsewhere.Judged(cause.Signature, cause.CauseLocus) {
		t.Fatal("a cause was judged where only another kind of evidence was measured")
	}
	// Nor does a list that was cut.
	full := a.Limitations
	a.Limitations = append(slices.Clone(full), Limitation{Code: LimitationHypothesesTruncated})
	if MeasureCauses(a, input).Judged(cause.Signature, cause.CauseLocus) || !measured.Judged(cause.Signature, cause.CauseLocus) {
		t.Fatal("a cause that may have been cut was judged")
	}
	a.Limitations = full
	if measured.Judged(signatures.ConsumerLag.Name, cause.CauseLocus) {
		t.Fatal("a signature without its evidence was judged")
	}
	if measured.Judged(signatures.ChangeIntroduced.Name, "change:script") {
		t.Fatal("changes were judged without a baseline")
	}
	input.Detection.Baseline = &DetectionBaseline{}
	if !MeasureCauses(a, input).Judged(signatures.ChangeIntroduced.Name, "change:script") {
		t.Fatal("changes were not judged against the baseline")
	}
	// A symptom whose evidence was missing may have had the cause.
	verdicts := slices.Clone(a.Verdicts)
	a.Verdicts = append(a.Verdicts, SymptomVerdicts{Symptom: "s2", Signatures: []SignatureVerdict{{Signature: cause.Signature, Verdict: signatures.MissingEvidence}}})
	if MeasureCauses(a, input).Judged(cause.Signature, cause.CauseLocus) {
		t.Fatal("a signature one symptom lacked the evidence for was judged")
	}
	// Without any symptom, what was measured was judged.
	a.Verdicts = nil
	if !MeasureCauses(a, input).Judged(cause.Signature, cause.CauseLocus) {
		t.Fatal("a run without symptoms judged nothing")
	}
	a.Verdicts = verdicts
	if stored := MeasuredCausesOf(a); !slices.Contains(stored.Signatures, cause.Signature) || stored.Judged(cause.Signature, cause.CauseLocus) {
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
