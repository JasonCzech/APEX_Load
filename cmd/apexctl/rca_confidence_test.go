package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// writeRCAFitCorpus writes a corpus that meets the minimums. A first hypothesis is
// right when its score is high, with one exception in ten.
func writeRCAFitCorpus(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	manifest := rca.EvalManifest{Schema: rca.EvalManifestSchema}
	cases := []string{rca.CaseMisleadingCorrelation, rca.CaseMissingEvidence, rca.CaseGeneratorBottleneck}
	add := func(trial rca.EvalTrial, n int) {
		trial.ID = fmt.Sprintf("%s-%03d", trial.Class, n)
		trial.Seed, trial.RunID, trial.Assessment, trial.EvidenceDigest = trial.ID, "run-"+trial.ID, trial.ID+".json", hexDigest("a")
		a := rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeNoSupportedHypothesis, Inputs: rca.InputDigests{Engine: rcaBuildEngine(), Archive: trial.EvidenceDigest}}
		if trial.Class != rca.HealthyClass {
			trial.FaultStart = &start
			score, name := float64(n%10)/5, trial.ExpectedSignature
			if (n%10 >= 4) == (n%11 == 0) {
				name = "dead_letters"
			}
			a.Outcome, a.Hypotheses = rca.OutcomeSupported, []rca.Hypothesis{{ID: "h", Signature: name, Rank: 1, Score: score, Confidence: rca.ConfidenceHigh, Nodes: []string{"service:orders"}}}
			trial.TargetEntity, trial.Targets = "service:orders", []rca.EvalTarget{{Entity: "checkout", Role: rca.RoleSymptom}}
		}
		manifest.Trials = append(manifest.Trials, trial)
		data, _ := json.Marshal(a)
		if err := os.WriteFile(filepath.Join(dir, trial.Assessment), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i, class := range []string{"resource_pressure", "garbage_collection", "pool_exhaustion", "database_wait", "cold_start", "consumer_lag", "rate_limited", "retries"} {
		for n := range 40 {
			trial := rca.EvalTrial{Class: class, ExpectedSignature: class}
			if n == 0 && i < len(cases) {
				trial.Case = cases[i]
			}
			add(trial, n)
		}
	}
	for n := range rca.MinHealthyControls {
		add(rca.EvalTrial{Class: rca.HealthyClass}, n)
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func fitRCAConfidence(corpus, model string) (string, error) {
	var out bytes.Buffer
	err := executeWorkflowCommand(context.Background(), "rca", []string{"confidence", "fit", "--corpus", corpus, "--model-version", "confidence.v1", "--out", model}, &out)
	return out.String(), err
}

func TestRCAConfidenceFitWritesAModel(t *testing.T) {
	corpus, model := writeRCAFitCorpus(t), filepath.Join(t.TempDir(), "confidence_model.json")
	printed, err := fitRCAConfidence(corpus, model)
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(model)
	if err != nil {
		t.Fatal(err)
	}
	var fit rca.ConfidenceFit
	var written rca.ConfidenceModel
	if json.Unmarshal([]byte(printed), &fit) != nil || json.Unmarshal(first, &written) != nil {
		t.Fatalf("%s\n%s", printed, first)
	}
	if written.Version != "confidence.v1" || written.ScoringFingerprint != rca.DefaultParams.ConfidenceFingerprint() || written.CalibrationTrials+written.HeldOutTrials != 320 || written.Slope <= 0 || fit.Model.CorpusDigest != written.CorpusDigest || fit.HeldOut.BrierScore == nil {
		t.Fatalf("%+v", fit)
	}
	// The held-out trials were read, and the ledger says so.
	ledger, err := os.ReadFile(filepath.Join(corpus, "ledger.json"))
	if err != nil || !strings.Contains(string(ledger), rcaBuildEngine()) {
		t.Fatalf("%v %s", err, ledger)
	}
	again, err := fitRCAConfidence(corpus, model)
	second, _ := os.ReadFile(model)
	if err != nil || again != printed || !bytes.Equal(first, second) {
		t.Fatalf("a second fit differs: %v", err)
	}
}

// Without a whole corpus nothing is fitted, written or logged.
func TestRCAConfidenceFitRefusesASmallCorpus(t *testing.T) {
	corpus, model := writeRCACorpus(t), filepath.Join(t.TempDir(), "confidence_model.json")
	if printed, err := fitRCAConfidence(corpus, model); err == nil || !strings.Contains(err.Error(), "not ready") || printed != "" {
		t.Fatalf("%v %s", err, printed)
	}
	for _, path := range []string{model, filepath.Join(corpus, "ledger.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, args := range [][]string{{"confidence"}, {"confidence", "show"}, {"confidence", "fit", "--corpus", corpus}} {
		if err := executeWorkflowCommand(context.Background(), "rca", args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
