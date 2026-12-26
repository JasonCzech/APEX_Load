package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// writeRCACorpus writes a two-trial corpus: a CPU fault recovered first and
// a quiet healthy control, one saved bare and one as an analysis response.
func writeRCACorpus(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	manifest := rca.EvalManifest{Schema: rca.EvalManifestSchema, Trials: []rca.EvalTrial{
		{ID: "cpu-1", Seed: "seed-cpu-1", Class: "cpu_stress", RunID: "run-cpu", BaselineRunID: "run-base", FaultStart: &start, ExpectedSignature: "resource_pressure", Assessment: "assessments/cpu-1.json"},
		{ID: "ok-1", Seed: "seed-ok-1", Class: rca.HealthyClass, RunID: "run-ok", Assessment: "assessments/ok-1.json"},
	}}
	write := func(name string, value any) {
		data, _ := json.Marshal(value)
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", manifest)
	recovered := rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeSupported, Inputs: rca.InputDigests{Engine: "e1"},
		Anomalies:  []rca.Anomaly{{ID: "cause", Onset: start.Add(10 * time.Second)}},
		Hypotheses: []rca.Hypothesis{{ID: "h", Signature: "resource_pressure", Rank: 1, Confidence: rca.ConfidenceHigh, Chain: []rca.ChainStep{{From: "cause", To: "s"}}}}}
	write("assessments/cpu-1.json", recovered)
	write("assessments/ok-1.json", map[string]any{"state": "completed", "assessment": rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeNoSupportedHypothesis, Inputs: rca.InputDigests{Engine: "e1"}}})
	return dir
}

func TestRCAEvalReadsSeveralExpectedSignatures(t *testing.T) {
	corpus := writeRCACorpus(t)
	path := filepath.Join(corpus, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	several := strings.Replace(string(raw), `"expected_signature":"resource_pressure"`,
		`"expected_signatures":[{"signature":"garbage_collection","role":"root"},{"signature":"resource_pressure","role":"consequence"}]`, 1)
	for name, tc := range map[string]struct {
		manifest, want string
	}{
		"a consequence is no root and no wrong conclusion": {several, ""},
		"the first manifest version":                       {strings.Replace(string(raw), rca.EvalManifestSchema, rca.EvalManifestSchemaV1, 1), ""},
		"which has one signature":                          {strings.Replace(several, rca.EvalManifestSchema, rca.EvalManifestSchemaV1, 1), "expected_signatures"},
	} {
		if err := os.WriteFile(path, []byte(tc.manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "all", "--unfinished"}, &out)
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: %v", name, err)
			}
			continue
		}
		var scores rca.EvalScores
		if err != nil || json.Unmarshal(out.Bytes(), &scores) != nil {
			t.Fatalf("%s: %v %s", name, err, out.String())
		}
		root := 1
		if tc.manifest == several {
			root = 0
		}
		if scores.Top1.Successes != root || scores.Top1.Total != 1 || scores.UnsupportedHighConfidence.Successes != 0 {
			t.Fatalf("%s: %+v", name, scores)
		}
	}
}

func TestRCAEvalScoresACorpusDeterministically(t *testing.T) {
	corpus := writeRCACorpus(t)
	var first, second bytes.Buffer
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "all", "--unfinished"}, &first); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "scores.json")
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "all", "--unfinished", "--out", out}, &second); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(out)
	if first.String() != second.String() || string(saved) != second.String() {
		t.Fatal("scores differ between runs")
	}
	var scores rca.EvalScores
	if err := json.Unmarshal(first.Bytes(), &scores); err != nil || scores.Top1.Successes != 1 || scores.FalseAttribution.Successes != 0 || scores.CorpusReady {
		t.Fatalf("%v %+v", err, scores)
	}
	// The release gate is judged on the held-out split only.
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "all", "--unfinished", "--require-bars"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "held_out") {
		t.Fatalf("require bars on all: %v", err)
	}
	// Two trials are far short of the corpus minimums, so the bars fail.
	err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "held_out", "--require-bars"}, &bytes.Buffer{})
	var verdict *verdictError
	if !errors.As(err, &verdict) || verdict.code != exitCodeTestFailure {
		t.Fatalf("require bars: %v", err)
	}
}

func TestRCAEvalRefusesPathsOutsideTheCorpus(t *testing.T) {
	corpus := writeRCACorpus(t)
	manifest, _ := os.ReadFile(filepath.Join(corpus, "manifest.json"))
	escaped := strings.Replace(string(manifest), "assessments/cpu-1.json", "../outside.json", 1)
	if err := os.WriteFile(filepath.Join(corpus, "manifest.json"), []byte(escaped), 0o644); err != nil {
		t.Fatal(err)
	}
	err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "all", "--unfinished"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "leaves the corpus") {
		t.Fatalf("%v", err)
	}
}

func TestRCAEvalReplaysTrialsThroughTheController(t *testing.T) {
	corpus := writeRCACorpus(t)
	previous := rcaEvalPollInterval
	rcaEvalPollInterval = time.Millisecond
	defer func() { rcaEvalPollInterval = previous }()
	var polls atomic.Int32
	baselines := map[string]string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			var request map[string]string
			_ = json.NewDecoder(r.Body).Decode(&request)
			baselines[r.URL.Path] = request["baseline_test_id"]
			w.Write([]byte(`{"analysis_id":"a1","state":"queued"}`))
			return
		}
		// The first poll finds it still running.
		if polls.Add(1)%2 == 1 {
			w.Write([]byte(`{"analysis_id":"a1","state":"running"}`))
			return
		}
		response, _ := json.Marshal(map[string]any{"analysis_id": "a1", "state": "completed", "assessment": rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeNoSupportedHypothesis, Inputs: rca.InputDigests{Engine: "e2"}}})
		w.Write(response)
	}))
	defer s.Close()
	var output bytes.Buffer
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "all", "--unfinished", "--replay", "--api", s.URL}, &output); err != nil {
		t.Fatal(err)
	}
	var scores rca.EvalScores
	if err := json.Unmarshal(output.Bytes(), &scores); err != nil || len(scores.Engines) != 1 || scores.Engines[0] != "e2" || scores.Top1.Successes != 0 {
		t.Fatalf("%v %+v", err, scores)
	}
	saved, err := os.ReadFile(filepath.Join(corpus, "assessments", "cpu-1.json"))
	if err != nil || !strings.Contains(string(saved), `"e2"`) {
		t.Fatalf("replayed assessment not saved: %v %s", err, saved)
	}
	// Each trial is replayed against its own baseline, if it has one.
	if baselines["/api/v1/tests/run-cpu/archive/root-cause/analyses"] != "run-base" || baselines["/api/v1/tests/run-ok/archive/root-cause/analyses"] != "" {
		t.Fatalf("baselines %v", baselines)
	}
}

// Once the replayed assessments are in the corpus they can be read, so an evaluation
// that could not be logged says how to log it, and not to replay again.
func TestRCAEvalSaysHowToLogWhatItSaved(t *testing.T) {
	corpus := writeRCACorpus(t)
	previous := rcaEvalPollInterval
	rcaEvalPollInterval = time.Millisecond
	defer func() { rcaEvalPollInterval = previous }()
	// Saving this one puts a directory where the ledger goes.
	path := filepath.Join(corpus, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(raw, []byte("assessments/ok-1.json"), []byte("ledger.json/ok-1.json"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"analysis_id": "a1", "state": "completed", "assessment": rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeNoSupportedHypothesis, Inputs: rca.InputDigests{Engine: "e2"}}})
	}))
	defer s.Close()
	out, err := rcaEval(corpus, "--split", "all", "--unfinished", "--replay", "--api", s.URL)
	if err == nil || out != "" || !strings.Contains(err.Error(), "not in its ledger") || !strings.Contains(err.Error(), "without --replay") {
		t.Fatalf("%v %s", err, out)
	}
	if saved, err := os.ReadFile(filepath.Join(corpus, "assessments", "cpu-1.json")); err != nil || !strings.Contains(string(saved), `"e2"`) {
		t.Fatalf("%v %s", err, saved)
	}
}

// Targets, providers and origin are read from the manifest, and a bundle that was
// cut is not scored on what detection found.
func TestRCAEvalScoresDetection(t *testing.T) {
	corpus := writeRCACorpus(t)
	path := filepath.Join(corpus, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	labelled := strings.Replace(string(raw), `"expected_signature":"resource_pressure"`, `"expected_signature":"resource_pressure","targets":[{"entity":"checkout","role":"symptom"}],"providers":["prometheus"],"origin":"controlled"`, 1)
	if err := os.WriteFile(path, []byte(labelled), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	assessment := rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeNoSupportedHypothesis, Inputs: rca.InputDigests{Engine: "e1"},
		Anomalies: []rca.Anomaly{{ID: "s", Series: "transaction/checkout/p95_ms", Role: rca.RoleSymptom, Scope: rca.ScopeTime, Onset: start.Add(20 * time.Second)}},
		Detection: rca.Detection{JudgedSeriesSeconds: []rca.JudgedSeconds{{Kind: rca.SeriesLatency, Role: rca.RoleSymptom, Scope: rca.ScopeTime, Series: 1, Seconds: 1200, From: start.Add(-10 * time.Minute), SliceSeconds: 600, Slices: []float64{600, 600}}}}}
	score := func(bundle map[string]any) rca.EvalScores {
		t.Helper()
		data, _ := json.Marshal(bundle)
		if err := os.WriteFile(filepath.Join(corpus, "assessments", "cpu-1.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		var scores rca.EvalScores
		if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", corpus, "--split", "all", "--unfinished"}, &out); err != nil || json.Unmarshal(out.Bytes(), &scores) != nil {
			t.Fatalf("%v %s", err, out.String())
		}
		return scores
	}
	// The control's assessment is of an older engine.
	scores := score(map[string]any{"assessment": assessment})
	if scores.Schema != rca.EvalScoresSchema || scores.MissedOnsets.Symptom == nil || scores.MissedOnsets.Symptom.Successes != 0 || scores.FalseOnsets.BeforeFault == nil ||
		scores.FalseOnsets.BeforeFault.Onsets != 0 || scores.DetectionUnscorable != 1 || len(scores.PerProvider) != 1 || scores.PerProvider[0].Name != "prometheus" {
		t.Fatalf("%+v", scores)
	}
	assessment.Detection.JudgedSeriesSeconds = nil
	if scores = score(map[string]any{"truncated": true, "assessment": assessment}); scores.MissedOnsets.Symptom != nil || scores.DetectionUnscorable != 2 {
		t.Fatalf("%+v", scores)
	}
}

// Looking at the held-out trials of a corpus that is not whole would use up the
// engine's one evaluation, so it takes a flag that says so.
func TestRCAEvalKeepsTheHeldOutTrialsForAWholeCorpus(t *testing.T) {
	corpus := writeRCACorpus(t)
	for _, args := range [][]string{{"--split", "all"}, {"--split", "held_out"}, {"--split", "all", "--replay", "--api", "http://127.0.0.1:1"}} {
		out, err := rcaEval(corpus, args...)
		if err == nil || !strings.Contains(err.Error(), "--unfinished") || out != "" {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(corpus, "ledger.json")); !os.IsNotExist(err) {
		t.Fatalf("it was logged: %v", err)
	}
	if _, err := rcaEval(corpus, "--split", "calibration"); err != nil {
		t.Fatal(err)
	}
	if _, err := rcaEval(corpus, "--split", "all", "--unfinished"); err != nil {
		t.Fatal(err)
	}
}

func TestReadBesideNamesWhatNoTrialPins(t *testing.T) {
	saved := rca.InputDigests{Archive: "a", Enrichment: "e1", Mapping: "m", MetricKinds: "k", Engine: "one"}
	now := saved
	if now.Engine = "two"; len(rca.ReadBesideOf(saved).Differing(rca.ReadBesideOf(now))) != 0 {
		t.Fatal("another engine is no other evidence")
	}
	now.Enrichment, now.Mapping = "", "m2"
	if got := strings.Join(rca.ReadBesideOf(saved).Differing(rca.ReadBesideOf(now)), "; "); !strings.Contains(got, "enrichment") || !strings.Contains(got, "mapping") || strings.Contains(got, "metric-kind") {
		t.Fatal(got)
	}
}

func TestRCAActionsAreAllListed(t *testing.T) {
	err := executeWorkflowCommand(context.Background(), "rca", []string{"nothing", "--id", "run-1"}, &bytes.Buffer{})
	for _, action := range []string{"analyze", "status", "show", "bundle", "mappings", "metric-kinds", "eval", "trial", "confidence"} {
		if err == nil || !strings.Contains(err.Error(), action) {
			t.Errorf("%s is not listed: %v", action, err)
		}
	}
}
