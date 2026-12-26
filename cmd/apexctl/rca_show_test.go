package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
			"next_steps":[{"kind":"check","text":"Read the slow queries"},{"kind":"link","text":"Open the dashboard","url":"https://apm.example/d_1"},{"kind":"link","text":"Do not open","url":"javascript:alert(1)"}],"owner":"Database team"}],
		"unexplained":["Login p95"],"limitations":["Short run."],"confidence_model":["Model m1."],"change_tests":["Symptoms: 4 tests for a change."],"narrative":{"claims":[{"kind":"what","text":"Checkout slowed."},{"kind":"certainty","text":"Suspect run (a load generator held high CPU)."},{"kind":"missing","text":"No database metrics."}]},
		"causes_summary":"3 known causes were considered.","causes":[{"title":"Database wait","status":"supported","reason":"Waits rose."},{"title":"CPU or memory pressure","status":"ruled_out","reason":"CPU stayed flat."},{"title":"Garbage collection","status":"not_measured","reason":"Nothing measured it.","measure_with":["Connect the JVM pack."]}]},
	"device_excerpts":[{"device":"Tablet A","vuser_id":3,"from":"2026-12-20T14:04:55Z","to":"2026-12-20T14:05:05Z","omitted_lines":4,"incomplete":true,"lines":[{"line":1,"at":"2026-12-20T14:05:00Z","level":"E","text":"crash \u001b[31m| <b>"}]}],
	"device_media":[{"device":"Tablet A","vuser_id":3,"kind":"video","artifact":"session.mp4","at":"2026-12-20T14:05:00Z","action":"Pay"}]}`

func TestRCAShowFormats(t *testing.T) {
	if got := rcaShowOutput(t, rcaShowBody); got != rcaShowBody+"\n" {
		t.Fatalf("the default is not the controller's JSON:\n%s", got)
	}
	table := rcaShowOutput(t, rcaShowBody, "--format", "table")
	for _, want := range []string{"Checkout slowed.\n", "Decision: Hold the release.", "RANK  CAUSE", "1     Database *wait*  medium", "2026-12-20 14:05:00 UTC", "Accepted until Monday.", "- Devices: 2 of 3",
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
	if strings.Contains(table, "generator_cpu") {
		t.Errorf("a code is shown:\n%s", table)
	}
	if strings.ContainsRune(table, 0x1b) || strings.Contains(table, "javascript") {
		t.Errorf("unsafe text:\n%q", table)
	}
	markdown := rcaShowOutput(t, rcaShowBody, "--format", "markdown", "--wait", "1s")
	for _, want := range []string{"## Root cause\n\nCheckout slowed.\n", "| Rank | Cause | Confidence | Severity | Since |\n|---|---|---|---|---|\n| 1 | Database \\*wait\\* | medium |", "### 1. Database \\*wait\\*\n",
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
