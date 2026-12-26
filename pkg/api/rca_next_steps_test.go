package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

func stepKinds(steps []ReportNextStep) string {
	var out []string
	for _, step := range steps {
		out = append(out, step.Kind)
	}
	return strings.Join(out, " ")
}

// disprovenAssessment is the narrative's, whose leading hypothesis has a check
// that came out as status.
func disprovenAssessment(status, reason string, kinds, references []string) *rca.Assessment {
	a := narrativeTestAssessment(rca.ConfidenceMedium)
	a.Hypotheses[0].FalsificationResult = &rca.FalsificationResult{Status: status, Reason: reason, Kinds: kinds, References: references}
	return a
}

// The check reads the same in the model, the narrative and the exports, in
// words: no evidence kind or series is named by its code.
func TestRCADisproofCheckIsSaidEverywhere(t *testing.T) {
	const cpu = "monitor/dynatrace/dt-src/cpu.time/abcdef012345"
	for status, tc := range map[string]struct {
		reason, want, claim string
		kinds, references   []string
		kind                string
	}{
		signatures.FalsificationHolds: {cpu + " changed as the cause would", "what would disprove it was not seen. cpu.time · Dynatrace changed as the cause would.",
			"What would disprove it was looked for and was not seen: cpu.time · Dynatrace changed as the cause would.", nil, []string{"cpu"}, rcaClaimCertainty},
		signatures.FalsificationFails: {"cpu stayed within baseline on what the symptom depends on, where nothing measured db_wait", "met, as what would disprove it was seen. CPU stayed within baseline on what the symptom depends on, where nothing measured database waits.",
			"What would disprove it was observed: CPU stayed within baseline", []string{"cpu", "db_wait"}, []string{cpu}, rcaClaimCertainty},
		signatures.FalsificationNotChecked: {"nothing measured cpu or db_wait on what the symptom depends on", "not checked: nothing measured CPU or database waits on what the symptom depends on.",
			"Not checked: nothing measured CPU or database waits", []string{"cpu", "db_wait"}, nil, rcaClaimNextCheck},
	} {
		a := disprovenAssessment(status, tc.reason, tc.kinds, tc.references)
		view := reportRootCauseFromV2(a, nil)
		if h := view.Hypotheses[0]; h.Disproof != tc.want || h.DisproofStatus != status || h.Falsification == "" {
			t.Errorf("%s: %q", status, h.Disproof)
		}
		i := slices.IndexFunc(view.Narrative.Claims, func(c RCANarrativeClaim) bool { return c.Kind == tc.kind && strings.Contains(c.Text, tc.claim) })
		if i < 0 {
			t.Errorf("%s: no claim says %q: %v", status, tc.claim, narrativeLines(view.Narrative))
		} else if refs := view.Narrative.Claims[i].References; slices.Contains(refs, cpu) || status == signatures.FalsificationHolds && !slices.Contains(refs, "cpu") {
			t.Errorf("%s: references %v", status, refs)
		}
		// What was looked for is no longer to look for.
		if looks := strings.Contains(strings.Join(narrativeLines(view.Narrative), "\n"), "Look for what would disprove"); looks != (status == signatures.FalsificationNotChecked) {
			t.Errorf("%s: asks to look for it: %t", status, looks)
		}
		report := consistencyMatrixReport()
		report.RootCauseView = &view
		for format, text := range rcaExportTexts(t, report, "engineer") {
			// The PDF wraps its lines and has no middle dot.
			if want := "on what the symptom depends on"; status != signatures.FalsificationHolds && format != "pdf" && (!strings.Contains(text, want) || strings.Contains(text, "db_wait")) {
				t.Errorf("%s: %s does not say why", status, format)
			}
		}
	}
	// One from before the engine made the check says only what would disprove it.
	view := reportRootCauseFromV2(narrativeTestAssessment(rca.ConfidenceMedium), nil)
	if h := view.Hypotheses[0]; h.Disproof != "" || h.DisproofStatus != "" || h.Falsification == "" || len(h.NextSteps) == 0 {
		t.Errorf("an older analysis: %+v", h)
	}
}

func TestRCANextStepsAreBoundedAndOrdered(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceMedium)
	view := reportRootCauseFromV2(a, nil)
	h := view.Hypotheses[0]
	if got := stepKinds(h.NextSteps); got != "check check fix fix" && got != "check check check fix fix" {
		t.Errorf("without links: %s", got)
	}
	if !strings.HasPrefix(h.NextSteps[0].Text, "On Pixel 9, compare CPU and memory") || h.Owner == "" {
		t.Errorf("%+v", h.NextSteps)
	}
	if !slices.Equal(view.NextActions, h.nextStepTexts()) {
		t.Errorf("next actions %v", view.NextActions)
	}
	link := ReportNextStep{Kind: rcaStepLink, Text: "Open it.", URL: "https://apm.example.test"}
	plan := rcaPlanOf(a, a.Hypotheses[0])
	plan.connect = "Connect it."
	if got := stepKinds(plan.steps(link, link, link)); got != "check check check link fix" {
		t.Errorf("with links: %s", got)
	}
	// A cause whose disproof was observed is to be settled, not fixed.
	disproved := reportRootCauseFromV2(disprovenAssessment(signatures.FalsificationFails, "cpu stayed within baseline", []string{"cpu"}, nil), nil)
	if steps := disproved.Hypotheses[0].NextSteps; !strings.Contains(steps[0].Text, "disproof check was met") || strings.Contains(stepKinds(steps), rcaStepFix) {
		t.Errorf("disproved: %+v", steps)
	}
	// A run without a cause has none to act on.
	if healthy := reportRootCauseFromV2(noSymptomNarrativeAssessment(), nil); len(healthy.NextActions) != 0 {
		t.Errorf("a healthy run asks for %v", healthy.NextActions)
	}
}

// Every playbook reads as sentences, whatever the analysis names.
func TestRCAPlaybooksReadAsSteps(t *testing.T) {
	for _, s := range signatures.All() {
		a := &rca.Assessment{Graph: rca.Graph{Nodes: []rca.GraphNode{
			{ID: "t", Kind: rca.NodeTransaction, Label: "Checkout"}, {ID: "d", Kind: rca.NodeDependency, Label: "http:cart"}, {ID: "g", Kind: rca.NodeGenerator, Label: "gen-1"}, {ID: "v", Kind: rca.NodeDevice, Label: "Pixel 9"},
		}}}
		h := rca.Hypothesis{Signature: s.Name, Nodes: []string{"d", "g", "v"}, Path: []string{"t", "d"}}
		for _, named := range []bool{true, false} {
			if !named {
				h.Nodes, h.Path = nil, nil
			}
			steps := rcaPlanOf(a, h).steps()
			if len(steps) < 3 {
				t.Errorf("%s: %+v", s.Name, steps)
			}
			for _, step := range steps {
				if step.Text == "" || strings.ToUpper(step.Text[:1]) != step.Text[:1] || !strings.HasSuffix(step.Text, ".") || strings.HasSuffix(step.Text, "..") {
					t.Errorf("%s: %q", s.Name, step.Text)
				}
			}
			if signatures.AboutDevice(s.Name) && strings.Contains(steps[0].Text, "Pixel 9") != named {
				t.Errorf("%s names no device: %q", s.Name, steps[0].Text)
			}
		}
	}
}

// A check made on something else is not said to be made on what it is compared with.
func TestRCAComparisonsAreMadeElsewhere(t *testing.T) {
	a := &rca.Assessment{
		Graph: rca.Graph{Nodes: []rca.GraphNode{
			{ID: "d", Kind: rca.NodeDependency, Label: "http:cart"}, {ID: "g", Kind: rca.NodeGenerator, Label: "gen-1"}, {ID: "v", Kind: rca.NodeDevice, Label: "Pixel 9"},
		}},
		StateEvidence: []rca.StateEvidence{{ID: "s", Series: "monitor/Prometheus/pool_used"}, {ID: "other", Series: "monitor/Prometheus/disk"}},
	}
	for signature, want := range map[string][2]string{
		signatures.LoadGenerator.Name:          {"Run the same load from more generators than gen-1 and compare the results.", "Run the same load from more generators than this run used and compare the results."},
		signatures.DeviceThermal.Name:          {"Repeat the step on a cool device of the same model as Pixel 9.", "Repeat the step on a cool device of the same model as the device this was seen on."},
		signatures.DeviceResourcePressure.Name: {"Run the same step on a faster model than Pixel 9 and compare.", "Run the same step on a faster model than the device this was seen on and compare."},
		signatures.DeviceHarnessLatency.Name:   {"Run the same steps on a device attached to the load generator, and compare them with Pixel 9.", "Run the same steps on a device attached to the load generator, and compare them with the device this was seen on."},
		signatures.DeviceAppCrash.Name:         {"Repeat the step before the crash on the same model and app build as Pixel 9.", "Repeat the step before the crash on the same model and app build as the device this was seen on."},
		signatures.CapacityLimit.Name:          {"Run again with more room for Prometheus · pool used and see whether the bend moves.", "Run again with more room for what ran out and see whether the bend moves."},
	} {
		for i, h := range []rca.Hypothesis{{Signature: signature, Nodes: []string{"d", "g", "v"}, States: []string{"s"}}, {Signature: signature}} {
			if steps := rcaPlanOf(a, h).steps(); !slices.ContainsFunc(steps, func(s ReportNextStep) bool { return s.Text == want[i] }) {
				t.Errorf("%s: no %q in %+v", signature, want[i], steps)
			}
		}
	}
}

// Links open the hypothesis's window and its entities, in the run's own
// products, on the analysis's response alone.
func TestRCANextStepLinks(t *testing.T) {
	server, store := baselineTestServer(t)
	linkFixtureConnections(t, store)
	project := storage.DefaultProjectID
	path := "/api/v1/projects/" + project + "/monitoring/connection-links/dynatrace/dt-links"
	put := func(template string) (int, string) {
		t.Helper()
		var saved ConnectionLinksResponse
		reply := timeslotRequest(t, server, http.MethodGet, path, nil)
		if err := json.Unmarshal(reply.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		reply = timeslotRequest(t, server, http.MethodPut, path, map[string]any{"revision": saved.Revision, "entity_template": template, "window_template": "https://abc123.live.dynatrace.com/ui/problems?from={from_utc}&to={to_utc}"})
		return reply.Code, reply.Body.String()
	}
	for name, template := range map[string]string{
		"names no entity":  "https://abc123.live.dynatrace.com/ui/hosts",
		"needs a trace":    "https://abc123.live.dynatrace.com/ui/{entity_id}/{trace_id}",
		"off its hosts":    "https://evil.example.com/{entity_id}",
		"entity as a host": "https://{entity_id}.example.com/",
	} {
		if code, body := put(template); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := put("https://abc123.live.dynatrace.com/ui/entity/{entity_id}?from={from_utc}"); code != http.StatusOK || !strings.Contains(body, "entity_template") {
		t.Fatalf("%d %s", code, body)
	}
	server.runner.mu.Lock()
	server.runner.tests["step-run"] = &ManagedTest{ID: "step-run", ProjectID: project, Status: "COMPLETE", DynatraceCapture: &DynatraceCaptureConfig{ConnectionID: "dt-links"}}
	server.runner.mu.Unlock()

	a := narrativeTestAssessment(rca.ConfidenceHigh)
	entity := rca.EntityNodeID("dynatrace", "SERVICE-1")
	foreign, unsafe := rca.EntityNodeID("prometheus", "SERVICE-2"), rca.EntityNodeID("dynatrace", "a/../b")
	a.Graph.Nodes = append(a.Graph.Nodes, rca.GraphNode{ID: entity, Kind: rca.NodeProviderEntity, Provider: "dynatrace", Label: "cart-service"},
		rca.GraphNode{ID: foreign, Kind: rca.NodeProviderEntity, Provider: "prometheus", Label: "other"}, rca.GraphNode{ID: unsafe, Kind: rca.NodeProviderEntity, Provider: "dynatrace", Label: "unsafe"})
	a.Hypotheses[0].Nodes, a.CoverageGuidance = []string{entity, foreign, unsafe}, nil
	of := func() *RCAAnalysisResponse {
		view := reportRootCauseFromV2(a, nil)
		return &RCAAnalysisResponse{Assessment: a, View: &view}
	}
	out := of()
	server.attachRCANextStepLinks("step-run", out)
	steps := out.View.Hypotheses[0].NextSteps
	if got := stepKinds(steps); got != "check check link link fix" {
		t.Fatalf("%s: %+v", got, steps)
	}
	if steps[2].Text != "Open cart-service in Dynatrace." || !strings.Contains(steps[2].URL, "/ui/entity/SERVICE-1?from=2026-10-05T11") || steps[2].Provider != "dynatrace" {
		t.Errorf("entity: %+v", steps[2])
	}
	if !strings.Contains(steps[3].URL, "/ui/problems?from=2026-10-05T11") || !strings.Contains(steps[3].URL, "2026-10-05T12") {
		t.Errorf("window: %+v", steps[3])
	}
	// The next actions, which exports print, have no links.
	if strings.Contains(strings.Join(out.View.NextActions, " "), "Dynatrace") || strings.Contains(stepKinds(of().View.Hypotheses[0].NextSteps), rcaStepLink) {
		t.Error("links are in what is exported")
	}
	// A template that no longer fits its connection, as after its address changed,
	// gives no link, and the answer says whose and why.
	if len(out.LinkProblems) != 0 {
		t.Errorf("problems of sound templates: %+v", out.LinkProblems)
	}
	settings, revision, err := server.loadConnectionLinkSettings(project, "dynatrace", "dt-links")
	if err != nil {
		t.Fatal(err)
	}
	settings.EntityTemplate = "https://old.live.dynatrace.com/ui/entity/{entity_id}"
	body, _ := json.Marshal(settings)
	if _, err := store.SaveAnalysisDefinition(storage.AnalysisDefinition{ID: connectionLinksDefinitionID("dynatrace", "dt-links"), ProjectID: project, Kind: connectionLinksDefinitionKind, Name: "links", Definition: body}, revision); err != nil {
		t.Fatal(err)
	}
	moved := of()
	server.attachRCANextStepLinks("step-run", moved)
	if want := []RunLinkProblem{{Provider: "dynatrace", ConnectionID: "dt-links", Setting: linkSettingEntityTemplate, Reason: "link must point at its connection's own host"}}; !slices.Equal(moved.LinkProblems, want) || stepKinds(moved.View.Hypotheses[0].NextSteps) != "check check link fix fix" {
		t.Errorf("%+v %s", moved.LinkProblems, stepKinds(moved.View.Hypotheses[0].NextSteps))
	}
	// Neither an unknown run nor one without an onset fails.
	server.attachRCANextStepLinks("missing", out)
	a.Anomalies[1].Onset, a.Anomalies[1].End = time.Time{}, time.Time{}
	undated := of()
	server.attachRCANextStepLinks("step-run", undated)
	if strings.Contains(stepKinds(undated.View.Hypotheses[1].NextSteps), rcaStepLink) {
		t.Error("a hypothesis without a window has links")
	}
}
