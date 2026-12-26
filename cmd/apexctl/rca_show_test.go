package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func rcaShowOutput(t *testing.T, body string, args ...string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/tests/run/archive/root-cause/v2" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	var out bytes.Buffer
	if err := executeWorkflowCommand(context.Background(), "rca", append([]string{"show", "--id", "run", "--api", server.URL}, args...), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

const rcaShowBody = `{"analysis_id":"a1","revision":2,"state":"completed","completed_at":"2026-12-20T15:00:00Z",
	"assessment":{"outcome":"supported"},
	"view":{"outcome":"supported","summary":"Checkout slowed.","decision":"Hold the release.","validity":"suspect","validity_reasons":["generator_cpu"],"acceptance":"breached",
		"hypotheses":[{"rank":1,"title":"Database *wait*","confidence":"medium","severity":"major","onset":"2026-12-20T14:05:00Z","accepted":{"text":"Accepted until Monday."},
			"explains":["Checkout p95"],"impact":["Devices: 2 of 3"],"chain":["Database waits rose 20 s before."],"reasons":["The evidence began after the symptom."],"falsification":"Waits that stay flat.","disproof":"Not met. Waits rose.","probability_text":"about 80% were right","contradicting":["CPU was idle."],
			"next_steps":[{"kind":"check","text":"Read the slow queries"},{"kind":"link","text":"Open the dashboard","url":"https://apm.example/d_1"},{"kind":"link","text":"Do not open","url":"javascript:alert(1)"}],"owner":"Database team"},
			{"rank":2,"title":"Slow dependency","confidence":"medium","place_only":true,"consequence":true,"relation":["Follows from #1 Database wait"],"limitations":["Only the place is known."],"added_time":"80% of it was in the call."}],
		"faults":["#1 Database wait, with #2 Slow dependency"],"load_response":["Checkout stopped growing at 40 users."],"unexplained":["Login p95"],"limitations":["Short run."],"notes":["The archive changed since."],"baseline_selection":"Run b1 was chosen.","changes":["The build differs."],"changes_with_build":["The build differs (commit abc)."],
		"targets":[{"target":"Checkout p95 under 2 s","status":"fail","findings":["It rose at 14:05.","And again."]}],"confidence_model":["Model m1."],"change_tests":["Symptoms: 4 tests for a change."],"narrative":{"claims":[{"kind":"what","text":"Checkout slowed."},{"kind":"certainty","text":"Suspect run (a load generator held high CPU)."},{"kind":"missing","text":"No database metrics."}]},
		"causes_summary":"3 known causes were considered.","causes":[{"title":"Database wait","status":"supported","reason":"Waits rose."},{"title":"CPU or memory pressure","status":"ruled_out","reason":"CPU stayed flat."},{"title":"Garbage collection","status":"not_measured","reason":"Nothing measured it.","measure_with":["Connect the JVM pack."]}]},
	"device_excerpts":[{"device":"Tablet A","vuser_id":3,"from":"2026-12-20T14:04:55Z","to":"2026-12-20T14:05:05Z","omitted_lines":4,"incomplete":true,"lines":[{"line":1,"at":"2026-12-20T14:05:00Z","level":"E","text":"crash \u001b[31m| <b>"}]}],
	"device_media":[{"device":"Tablet A","vuser_id":3,"kind":"video","artifact":"session.mp4","at":"2026-12-20T14:05:00Z","action":"Pay"}]}`

func TestRCAShowFormats(t *testing.T) {
	if got := rcaShowOutput(t, rcaShowBody); got != rcaShowBody+"\n" {
		t.Fatalf("the default is not the controller's JSON:\n%s", got)
	}
	table := rcaShowOutput(t, rcaShowBody, "--format", "table")
	for _, want := range []string{"Checkout slowed.\n", "Decision: Hold the release.", "RANK  CAUSE", "1     Database *wait*  ", "2026-12-20 14:05:00 UTC", "Accepted until Monday.", "- Devices: 2 of 3",
		"- CPU was idle.", "- Open the dashboard: https://apm.example/d_1", "- Do not open\n", "Database team", "- Login p95", "Probability: about 80% were right", "How it was judged\nHow confidence was measured\n  - Model m1.\nChanges tested against chance\n  - Symptoms: 4 tests for a change.\n", "- No database metrics.", "- Short run.", "Log of Tablet A, VUser 3", "14:05:00.000 E crash [31m| <b>", "(4 more)",
		"does not hold all", "video of Tablet A, VUser 3, at 2026-12-20 14:05:00 UTC, Pay: session.mp4", "Analysis a1, revision 2, completed 2026-12-20 15:00:00 UTC."} {
		if !strings.Contains(table, want) {
			t.Errorf("no %q in\n%s", want, table)
		}
	}
	for _, want := range []string{"How sure\n  - Suspect run (a load generator held high CPU).\n", "Evidence for it\n  - Database waits rose 20 s before.\n", "Confidence\n  - The evidence began after the symptom.\n", "Would disprove it: Waits that stay flat.\nDisproof check: Not met. Waits rose.\n",
		"Causes considered\n3 known causes were considered.\nRuled out\n  - CPU or memory pressure: CPU stayed flat.\nNot measured\n  - Garbage collection: Nothing measured it. Connect the JVM pack.\n"} {
		if !strings.Contains(table, want) {
			t.Errorf("no %q in\n%s", want, table)
		}
	}
	for _, want := range []string{"Checkout slowed.\nNote\n  - The archive changed since.\n", "Baseline\n  - Run b1 was chosen.\n", "What differs from the baseline's setup\n  - The build differs (commit abc).\n",
		"Limits breached\n  - Checkout p95 under 2 s (fail): It rose at 14:05.; And again.\n"} {
		if !strings.Contains(table, want) {
			t.Errorf("no %q in\n%s", want, table)
		}
	}
	for _, want := range []string{"2     Slow dependency (where, not why) (follows from another)  medium", "\nFaults and what follows from them\n  - #1 Database wait, with #2 Slow dependency\n", "2. Slow dependency\nRelated causes\n  - Follows from #1 Database wait\n",
		"Added time: 80% of it was in the call.\n", "Limits of this finding\n  - Only the place is known.\n", "As the load grew\nWhat ran out or bent\n  - Checkout stopped growing at 40 users.\n"} {
		if !strings.Contains(table, want) {
			t.Errorf("no %q in\n%s", want, table)
		}
	}
	if strings.Contains(table, "generator_cpu") {
		t.Errorf("a code is shown:\n%s", table)
	}
	if strings.ContainsRune(table, 0x1b) || strings.Contains(table, "javascript") {
		t.Errorf("unsafe text:\n%q", table)
	}
	markdown := rcaShowOutput(t, rcaShowBody, "--format", "markdown", "--wait", "1s")
	for _, want := range []string{"## Root cause\n\nCheckout slowed.\n\n**Note**\n\n- The archive changed since.\n", "| Rank | Cause | Confidence | Severity | Since |\n|---|---|---|---|---|\n| 1 | Database \\*wait\\* | medium |", "### 1. Database \\*wait\\*\n",
		"- [Open the dashboard](https://apm.example/d_1)\n", `crash \[31m\| \<b\>`} {
		if !strings.Contains(markdown, want) {
			t.Errorf("no %q in\n%s", want, markdown)
		}
	}
	file := filepath.Join(t.TempDir(), "rca.md")
	if got := rcaShowOutput(t, rcaShowBody, "--format", "markdown", "--out", file); got != "" {
		t.Fatalf("written to both: %q", got)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != markdown {
		t.Fatalf("%v\n%s", err, data)
	}
}

// Everything the controller's view says changes what is shown, or is left out here
// with the reason why. The view is made from the API's own document, one of each
// property and of each list's items, and each is taken out in turn.
func TestRCAShowLeavesNothingOut(t *testing.T) {
	document, err := os.ReadFile(filepath.Join("..", "..", "docs", "swagger.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// The path's own lines: the whole document takes seconds to decode.
	_, after, found := strings.Cut(string(document), "\n  /api/v1/tests/{id}/archive/root-cause/v2:\n")
	if !found {
		t.Fatal("the document has no such path")
	}
	own, _, _ := strings.Cut(after, "\n  /")
	type schema struct {
		Type       string             `yaml:"type"`
		Format     string             `yaml:"format"`
		Items      *schema            `yaml:"items"`
		Properties map[string]*schema `yaml:"properties"`
	}
	var path struct {
		Get struct {
			Responses map[string]struct {
				Content map[string]struct {
					Schema schema `yaml:"schema"`
				} `yaml:"content"`
			} `yaml:"responses"`
		} `yaml:"get"`
	}
	if err := yaml.Unmarshal([]byte(own), &path); err != nil {
		t.Fatal(err)
	}
	view := path.Get.Responses["200"].Content["application/json"].Schema.Properties["view"]
	if view == nil || view.Properties["hypotheses"] == nil || view.Properties["hypotheses"].Items == nil {
		t.Fatal("the document has no view with hypotheses")
	}
	const (
		program   = "a name or a count for programs"
		engine    = "says which engine it is of"
		response  = "shown from the response"
		summary   = "the run summary's, which this route never gives"
		reference = "where in the archive the evidence is, for the bundle"
		ranks     = "which causes explain the change, as those say themselves"
	)
	leftOut := map[string]string{
		"analysis_id": response, "completed_at": response, "revision": response,
		"source": engine, "schema_version": engine, "engine": engine,
		"confidence":        summary,
		"next_actions":      "the leading cause's next steps, shown with it",
		"changes":           "changes_with_build says more, and is shown instead where it is given",
		"considered":        "what each cause made of each symptom; causes says what became of it over all of them, as the reports do",
		"coverage_guidance": "causes says what to connect for those that were not measured, as the reports do",

		"narrative.headline": "the summary says it", "narrative.template": program, "narrative.version": program,
		"narrative.claims.hypothesis_id": program, "narrative.claims.references": reference, "narrative.claims.values": "in the claim's text",

		"hypotheses.cause_key": program, "hypotheses.disproof_status": "said by disproof",
		"hypotheses.detail":    summary,
		"hypotheses.competing": "each is a cause of its own in the list", "hypotheses.path": "the evidence names its places",
		"hypotheses.evidence":               reference,
		"hypotheses.window_end":             "when what is known of the change ends, for charts; the recovery says when it ended",
		"hypotheses.probability":            "said by probability_text",
		"hypotheses.confidence_limit.times": "in the text of the reason",
		"hypotheses.onset_symptom":          "one of those it explains",
		"hypotheses.accepted.accepted_by":   "in its text", "hypotheses.accepted.expires_at": "in its text", "hypotheses.accepted.reason": "in its text",
		"hypotheses.next_steps.kind": program, "hypotheses.next_steps.connection_id": program, "hypotheses.next_steps.provider": program,

		"causes.signature": program, "causes.symptom_count": program, "causes.applicable_symptom_count": program, "causes.references": reference,
		"attributions.hypotheses": ranks, "contributions.hypotheses": ranks, "errors.hypotheses": ranks,
		"observations.category": program, "observations.evidence": reference,
		"coverage.sources": "its detail says what is lacking",

		"browser_baseline.version": program, "browser_baseline.status": "said by its summary", "browser_baseline.baseline": "said by its summary",
		"browser_baseline.anomalies": "said by its summary", "browser_baseline.compared": "said by its summary", "browser_baseline.unscored": "said by its summary",
		"browser_selection.version": program, "browser_selection.status": "said by its summary", "browser_selection.policy": "said by its summary", "browser_selection.inventory_count": "said by its summary",
		"browser_selection.selected_test_id": "said by its summary", "browser_selection.selected_digest": program, "browser_selection.receipt_digest": program, "browser_selection.rejected.digest": program,
	}
	// What is shown of these goes by what they say.
	values := map[string]string{"causes.status": "ruled_out", "coverage.status": "partial", "narrative.claims.kind": "missing", "hypotheses.next_steps.url": "https://apm.example/d",
		"hypotheses.id": "h1", "attention_hypothesis_id": "h1"}
	var sample func(at string, of *schema) any
	sample = func(at string, of *schema) any {
		switch {
		case of.Type == "object":
			out := map[string]any{}
			for name, property := range of.Properties {
				out[name] = sample(strings.TrimPrefix(at+"."+name, "."), property)
			}
			return out
		case of.Type == "array":
			return []any{sample(at, of.Items)}
		case at == "hypotheses.confidence_limit.reason":
			return 0 // Of the one reason there is.
		case of.Type == "integer" || of.Type == "number":
			return 7
		case of.Type == "boolean":
			return true
		case values[at] != "":
			return values[at]
		case of.Format == "date-time":
			return "2026-12-20T14:05:00Z"
		}
		return "the " + at
	}
	said := sample("", view).(map[string]any)
	show := func() string {
		body, err := json.Marshal(map[string]any{"state": "completed", "view": said})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := writeRCAShown(&out, body, "table"); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	whole, seen := show(), map[string]bool{}
	var check func(at string, of *schema, in map[string]any)
	check = func(at string, of *schema, in map[string]any) {
		for name, property := range of.Properties {
			at, had := strings.TrimPrefix(at+"."+name, "."), in[name]
			delete(in, name)
			shown := show() != whole
			in[name] = had
			why := leftOut[at]
			seen[at] = true
			if shown == (why != "") {
				t.Errorf("%s: shown %v, left out because %q", at, shown, why)
			}
			if why != "" {
				continue
			}
			if property.Type == "array" {
				property, had = property.Items, had.([]any)[0]
			}
			if property.Type == "object" {
				check(at, property, had.(map[string]any))
			}
		}
	}
	check("", view, said)
	for at := range leftOut {
		if !seen[at] {
			t.Errorf("%s is left out, and the view has none", at)
		}
	}
}

// A row of the coverage is said once, whether or not the narrative says some of them.
func TestRCAShowSaysAGapOnce(t *testing.T) {
	const rows = `"coverage":[{"evidence":"monitor_sources","status":"partial","detail":"1 of 2 sources"},{"evidence":"traces","status":"missing"},{"evidence":"logs","status":"complete"}]`
	const claims = `"narrative":{"claims":[{"kind":"missing","text":"Evidence with gaps: monitor sources (partial, 1 of 2 sources); 1 more."},{"kind":"missing","text":"The app's build is not known."}]}`
	const listed = "Evidence coverage gaps\nEvidence that was not whole\n  - monitor sources: partial, 1 of 2 sources\n  - traces: missing\n"
	for view, want := range map[string]string{
		rows + "," + claims: "Missing\nWhat the analysis did not have\n  - The app's build is not known.\n\n" + listed,
		rows:                listed,
		// Without the rows the narrative is all there is.
		claims: "What the analysis did not have\n  - Evidence with gaps: monitor sources (partial, 1 of 2 sources); 1 more.\n  - The app's build is not known.\n",
	} {
		got := rcaShowOutput(t, `{"state":"completed","view":{`+view+`}}`, "--format", "table")
		if !strings.Contains(got, want) || strings.Count(got, "1 of 2 sources") != 1 || strings.Contains(got, "logs") {
			t.Errorf("no %q once in\n%s", want, got)
		}
	}
}

// Which cause to look at once the leading one is accepted, and which reason holds a
// confidence down.
func TestRCAShowMarksWhatMatters(t *testing.T) {
	const causes = `"hypotheses":[{"id":"h1","rank":1,"title":"Database wait","accepted":{"text":"Accepted."}},{"id":"h2","rank":2,"title":"Slow dependency"},
		{"id":"h3","rank":3,"title":"Lock wait","reasons":["It began first.","The run was suspect."],"confidence_limit":{"reason":1}}]`
	got := rcaShowOutput(t, `{"state":"completed","view":{"attention_hypothesis_id":"h3",`+causes+`}}`, "--format", "table")
	if !strings.Contains(got, "3     Lock wait (needs attention next)") || strings.Count(got, "needs attention") != 1 || !strings.Contains(got, "Confidence\n  - It began first.\n  - Holds the confidence down: The run was suspect.\n") {
		t.Error(got)
	}
	// None is named while the leading one is not accepted, nor by an older controller.
	if got := rcaShowOutput(t, `{"state":"completed","view":{"hypotheses":[{"rank":1,"title":"Lock wait","reasons":["It began first."]}]}}`, "--format", "table"); strings.Contains(got, "attention") || strings.Contains(got, "Holds") {
		t.Error(got)
	}
}

// How often a cause's symptom came, and whether it is over.
func TestRCAShowSaysWhetherACauseIsOver(t *testing.T) {
	for more, want := range map[string][2]string{
		``: {"2026-12-20 14:05:00 UTC\n", ""},
		`,"episodes":3,"recovery":"recovered each time","ended_at":"2026-12-20T14:09:00Z"`:                                   {"2026-12-20 14:05:00 UTC, in 3 episodes\n", "Recovery: Recovered each time by 2026-12-20 14:09:00 UTC\n"},
		`,"recovery":"not recovered when its load level ended","ended_at":"2026-12-20T14:09:00Z"`:                            {"2026-12-20 14:05:00 UTC\n", "Recovery: Not recovered when its load level ended, at 2026-12-20 14:09:00 UTC\n"},
		`,"recovery":"recovered","duration_note":"seen changed for 4 min in all; whether it lasted in between is not known"`: {"2026-12-20 14:05:00 UTC\n", "Recovery: Recovered\nDuration: Seen changed for 4 min in all; whether it lasted in between is not known\n"},
		`,"episodes":2,"recovery":"recovered","duration_note":"seen changed for 4 min in all"`:                               {"2026-12-20 14:05:00 UTC, in at least 2 episodes\n", "Duration: Seen changed for 4 min in all\n"},
		`,"recovery":"recovered"`: {"2026-12-20 14:05:00 UTC\n", "Recovery: Recovered\n"},
	} {
		got := rcaShowOutput(t, `{"state":"completed","view":{"hypotheses":[{"rank":1,"title":"Database wait","onset":"2026-12-20T14:05:00Z"`+more+`}]}}`, "--format", "table")
		if !strings.Contains(got, want[0]) || !strings.Contains(got, want[1]) || strings.Contains(got, "Recovery") != (want[1] != "") {
			t.Errorf("%s: no %q in\n%s", more, want, got)
		}
	}
}

func TestRCAShowFormatsOfOtherAnswers(t *testing.T) {
	for body, want := range map[string]string{
		`{"state":"none"}`:                                        "has not been analyzed",
		`{"state":"none","auto_analyze":true}`:                    "has not started yet",
		`{"state":"queued","analysis_id":"a"}`:                    "The analysis is queued.",
		`{"state":"failed","error":"too big"}`:                    "The analysis failed: too big",
		`{"state":"completed","device_evidence_restricted":true}`: "for the project's editors",
		// A controller that sends no view.
		`{"state":"completed","assessment":{"outcome":"supported","validity":{"verdict":"valid"},"hypotheses":[{"id":"h","signature":"db_wait","confidence":"high"}]}}`: "1     db_wait  high",
	} {
		if got := rcaShowOutput(t, body, "--format", "table"); !strings.Contains(got, want) {
			t.Errorf("%s: no %q in\n%s", body, want, got)
		}
	}
	for _, args := range [][]string{{"show", "--id", "run", "--format", "yaml"}, {"status", "--id", "run", "--analysis-id", "a", "--format", "table"}} {
		if err := executeWorkflowCommand(context.Background(), "rca", append(args, "--api", "http://127.0.0.1:1"), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--format") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// A run's analysis can be asked for as the dashboard asks for it.
func TestRCAAnalyzeAsksForBrowserSymptoms(t *testing.T) {
	var asked string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = string(body)
		_, _ = io.WriteString(w, `{"analysis_id":"a1","state":"queued"}`)
	}))
	defer server.Close()
	for flag, want := range map[string]string{"--browser-symptoms": `{"baseline_test_id":"","browser_symptoms":true,"enrich":false}`, "--enrich": `{"baseline_test_id":"","enrich":true}`} {
		if err := executeWorkflowCommand(context.Background(), "rca", []string{"analyze", "--id", "run", flag, "--api", server.URL}, &bytes.Buffer{}); err != nil || asked != want {
			t.Errorf("%s: %v %s", flag, err, asked)
		}
	}
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"show", "--id", "run", "--browser-symptoms", "--api", server.URL}, &bytes.Buffer{}); err == nil {
		t.Error("show took --browser-symptoms")
	}
}
