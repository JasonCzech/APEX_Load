package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rcaGateCorpus is an invented corpus that meets every minimum, whose held-out
// trials of the first `missed` faults of each class found nothing. It only
// exercises the gate: it says nothing about the engine.
func rcaGateCorpus(t *testing.T, engine string, missed int) string {
	t.Helper()
	dir := t.TempDir()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	manifest := rca.EvalManifest{Schema: rca.EvalManifestSchema}
	if err := os.Mkdir(filepath.Join(dir, "assessments"), 0o755); err != nil {
		t.Fatal(err)
	}
	add := func(trial rca.EvalTrial, a rca.Assessment) {
		trial.Seed, trial.RunID, trial.Assessment = "seed-"+trial.ID, "run-"+trial.ID, "assessments/"+trial.ID+".json"
		trial.EvidenceDigest = strings.Repeat("ab", 32)
		if trial.Class != rca.HealthyClass {
			trial.FaultStart = &start
		}
		manifest.Trials = append(manifest.Trials, trial)
		a.SchemaVersion, a.Inputs.Engine = rca.AssessmentSchemaVersion, engine
		writeJSONFile(t, filepath.Join(dir, trial.Assessment), a)
	}
	quiet := rca.Assessment{Outcome: rca.OutcomeNoSupportedHypothesis}
	found := rca.Assessment{Outcome: rca.OutcomeSupported, Anomalies: []rca.Anomaly{{ID: "cause", Onset: start.Add(10 * time.Second)}},
		Hypotheses: []rca.Hypothesis{{ID: "h", Signature: "retries", Rank: 1, Confidence: rca.ConfidenceMedium, Chain: []rca.ChainStep{{From: "cause", To: "s"}}}}}
	for c := range rca.MinFaultClasses {
		left := missed
		for i := range rca.MinTrialsPerClass {
			trial := rca.EvalTrial{ID: fmt.Sprintf("c%d-%02d", c, i), Class: fmt.Sprintf("class-%d", c), ExpectedSignature: "retries"}
			if left > 0 && rca.EvalSplit("seed-"+trial.ID) == rca.SplitHeldOut {
				left--
				add(trial, quiet)
				continue
			}
			add(trial, found)
		}
	}
	for i := range rca.MinHealthyControls {
		add(rca.EvalTrial{ID: fmt.Sprintf("ok-%03d", i), Class: rca.HealthyClass}, quiet)
	}
	insufficient, suspect := quiet, quiet
	insufficient.Outcome, suspect.Validity.Verdict = rca.OutcomeInsufficientEvidence, rca.ValiditySuspect
	add(rca.EvalTrial{ID: "missing", Class: "dns_delay", Case: rca.CaseMissingEvidence, ExpectedOutcome: rca.OutcomeInsufficientEvidence}, insufficient)
	add(rca.EvalTrial{ID: "bottleneck", Class: "generator_cpu", Case: rca.CaseGeneratorBottleneck, ExpectedValidity: rca.ValiditySuspect}, suspect)
	add(rca.EvalTrial{ID: "misleading", Class: "class-0", Case: rca.CaseMisleadingCorrelation, ExpectedSignature: "retries"}, found)
	writeJSONFile(t, filepath.Join(dir, "manifest.json"), manifest)
	return dir
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func rcaEval(corpus string, args ...string) (string, error) {
	var out bytes.Buffer
	err := executeWorkflowCommand(context.Background(), "rca", append([]string{"eval", "--corpus", corpus}, args...), &out)
	return out.String(), err
}

func wantRCAVerdict(t *testing.T, err error, says string) {
	t.Helper()
	var verdict *verdictError
	if !errors.As(err, &verdict) || verdict.code != exitCodeTestFailure || !strings.Contains(err.Error(), says) {
		t.Fatalf("want a failed gate saying %q, got %v", says, err)
	}
}

func TestRCAGateFailsOnASeededRegression(t *testing.T) {
	good := rcaGateCorpus(t, rcaBuildEngine(), 0)
	// It is not logged yet, and the gate does not log it.
	_, err := rcaEval(good, "--gate")
	wantRCAVerdict(t, err, "not in ledger.json")
	if _, err := os.Stat(filepath.Join(good, "ledger.json")); !os.IsNotExist(err) {
		t.Fatalf("the gate wrote the ledger: %v", err)
	}
	if _, err := rcaEval(good, "--split", "held_out"); err != nil {
		t.Fatal(err)
	}
	logged, err := os.ReadFile(filepath.Join(good, "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := rcaEval(good, "--gate")
	if err != nil {
		t.Fatal(err)
	}
	var scores rca.EvalScores
	if err := json.Unmarshal([]byte(out), &scores); err != nil {
		t.Fatal(err)
	}
	// Nothing wrong among so many trials is still no proof of none.
	for _, bar := range scores.Bars {
		if bar.Rate == nil || bar.Rate.High-bar.Rate.Low <= 0 {
			t.Errorf("%s states no interval", bar.Name)
		}
	}
	if again, _ := os.ReadFile(filepath.Join(good, "ledger.json")); !bytes.Equal(again, logged) {
		t.Fatal("the gate changed the ledger")
	}

	// Four or more of about fourteen held-out trials of each class miss.
	regressed := rcaGateCorpus(t, rcaBuildEngine(), 5)
	if _, err := rcaEval(regressed, "--split", "held_out"); err != nil {
		t.Fatal(err)
	}
	_, err = rcaEval(regressed, "--gate")
	wantRCAVerdict(t, err, "top1_recovery")
	if !strings.Contains(err.Error(), "95% interval") {
		t.Fatalf("no interval beside the result: %v", err)
	}

	// The same engine may not be judged a second time, however it is asked.
	if err := os.WriteFile(filepath.Join(regressed, "ledger.json"), logged, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--gate"}, {"--split", "held_out"}, {"--split", "all"}} {
		if out, err := rcaEval(regressed, args...); err == nil || !strings.Contains(err.Error(), "once") || out != "" {
			t.Fatalf("%v: %v %q", args, err, out)
		}
	}
}

func TestRCAGateFailsClosed(t *testing.T) {
	committed := filepath.Join("..", "..", "docs", "qa", "rca-eval")
	empty := t.TempDir()
	writeJSONFile(t, filepath.Join(empty, "manifest.json"), rca.EvalManifest{Schema: rca.EvalManifestSchema, Trials: []rca.EvalTrial{}})
	for _, args := range [][]string{{"--gate"}, {"--split", "held_out", "--require-bars"}} {
		out, err := rcaEval(empty, args...)
		wantRCAVerdict(t, err, "no corpus")
		if out != "" {
			t.Fatalf("scores without a corpus: %s", out)
		}
	}
	if _, err := os.Stat(filepath.Join(empty, "ledger.json")); !os.IsNotExist(err) {
		t.Fatal("an evaluation of nothing was logged")
	}
	if manifest, err := readRCAEvalManifest(committed); err != nil {
		t.Fatal(err)
	} else if len(manifest.TrialsIn(rca.SplitHeldOut)) == 0 {
		_, err := rcaEval(committed, "--gate")
		wantRCAVerdict(t, err, "no corpus")
	}
	// Assessments of another engine say nothing about this build's.
	old := rcaGateCorpus(t, "e1", 0)
	if _, err := rcaEval(old, "--split", "held_out"); err != nil {
		t.Fatal(err)
	}
	_, err := rcaEval(old, "--gate")
	wantRCAVerdict(t, err, "this build's")
	for _, args := range [][]string{{"--gate", "--replay"}, {"--gate", "--split", "all"}} {
		if _, err := rcaEval(old, args...); err == nil {
			t.Fatalf("%v was taken", args)
		}
	}
	if err := os.WriteFile(filepath.Join(old, "ledger.json"), []byte(`{"schema":"other"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := rcaEval(old, "--split", "held_out"); err == nil || !strings.Contains(err.Error(), "ledger.json") || out != "" {
		t.Fatalf("a broken ledger: %v", err)
	}
	// Calibration trials are scored as often as one likes.
	if _, err := rcaEval(old, "--split", "calibration"); err != nil {
		t.Fatal(err)
	}
}
