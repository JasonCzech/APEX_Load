package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"gopkg.in/yaml.v3"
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
		sum := sha256.Sum256([]byte(trial.ID))
		trial.EvidenceDigest = hex.EncodeToString(sum[:])
		if trial.Class != rca.HealthyClass {
			trial.FaultStart = &start
		}
		if trial.ExpectedSignature != "" {
			trial.TargetEntity, trial.Targets = "service:orders", []rca.EvalTarget{{Entity: "checkout", Role: rca.RoleSymptom}}
			a.Hypotheses = slices.Clone(a.Hypotheses)
			for i := range a.Hypotheses {
				a.Hypotheses[i].Nodes = []string{trial.TargetEntity}
			}
		}
		manifest.Trials = append(manifest.Trials, trial)
		a.SchemaVersion, a.Inputs.Engine, a.Inputs.Archive = rca.AssessmentSchemaVersion, engine, trial.EvidenceDigest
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

// emptyRCALedger gives a corpus the ledger the committed one starts with.
func emptyRCALedger(t *testing.T, corpus string) []byte {
	t.Helper()
	path := filepath.Join(corpus, "ledger.json")
	writeJSONFile(t, path, rca.EvalLedger{Schema: rca.EvalLedgerSchema, Evaluations: []rca.HeldOutEvaluation{}})
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestRCAGateFailsOnASeededRegression(t *testing.T) {
	good := rcaGateCorpus(t, rcaBuildEngine(), 0)
	unjudged := emptyRCALedger(t, good)
	// It is not logged yet, and the gate does not log it.
	_, err := rcaEval(good, "--gate")
	wantRCAVerdict(t, err, "not in ledger.json")
	if body, err := os.ReadFile(filepath.Join(good, "ledger.json")); err != nil || !bytes.Equal(body, unjudged) {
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
	for _, args := range [][]string{{"--split", "held_out", "--require-bars"}, {"--gate"}} {
		if args[0] == "--gate" {
			// Without its ledger, no corpus is known never to have been judged.
			var verdict *verdictError
			if _, err := rcaEval(empty, args...); err == nil || errors.As(err, &verdict) || strings.Contains(err.Error(), "no corpus") || !strings.Contains(err.Error(), "ledger") {
				t.Fatalf("a corpus without a ledger: %v", err)
			}
			emptyRCALedger(t, empty)
		}
		out, err := rcaEval(empty, args...)
		wantRCAVerdict(t, err, "no corpus")
		if out != "" {
			t.Fatalf("scores without a corpus: %s", out)
		}
	}
	if ledger, err := readRCALedger(empty); err != nil || len(ledger.Evaluations) != 0 {
		t.Fatal("an evaluation of nothing was logged")
	}
	if manifest, err := readRCAEvalManifest(committed); err != nil {
		t.Fatal(err)
	} else if len(manifest.TrialsIn(rca.SplitHeldOut)) == 0 {
		_, err := rcaEval(committed, "--gate")
		wantRCAVerdict(t, err, "no corpus")
	}
	// While trials are being collected there is no corpus to judge by either. Once an
	// engine was judged, or none is missing, there is.
	partial := rcaGateCorpus(t, rcaBuildEngine(), 0)
	editRCACorpus(t, partial, func(m *rca.EvalManifest) { m.Trials = m.Trials[:40] })
	emptyRCALedger(t, partial)
	_, err := rcaEval(partial, "--gate")
	wantRCAVerdict(t, err, "no corpus: its trials are still being collected")
	if _, err := rcaEval(partial, "--split", "held_out", "--unfinished"); err != nil {
		t.Fatal(err)
	}
	if _, err = rcaEval(partial, "--gate"); strings.Contains(err.Error(), "no corpus") {
		t.Fatalf("a corpus an engine was judged by: %v", err)
	}
	// Taking the ledger away does not make it one that is still being collected.
	if err := os.Remove(filepath.Join(partial, "ledger.json")); err != nil {
		t.Fatal(err)
	}
	if _, err = rcaEval(partial, "--gate"); err == nil || strings.Contains(err.Error(), "no corpus") {
		t.Fatalf("a corpus whose ledger is gone: %v", err)
	}
	// Assessments of another engine say nothing about this build's.
	old := rcaGateCorpus(t, "e1", 0)
	if _, err := rcaEval(old, "--split", "held_out"); err != nil {
		t.Fatal(err)
	}
	_, err = rcaEval(old, "--gate")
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

// editRCACorpus changes a corpus's manifest.
func editRCACorpus(t *testing.T, corpus string, edit func(*rca.EvalManifest)) {
	t.Helper()
	path := filepath.Join(corpus, "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest rca.EvalManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	edit(&manifest)
	writeJSONFile(t, path, manifest)
}

// An assessment is scored for the trial whose pinned evidence it read, and for no
// other, by the gate and without it.
func TestRCAEvalScoresOnlyTheTrialsOwnAssessment(t *testing.T) {
	other := strings.Repeat("cd", 32)
	assess := func(corpus string, trial rca.EvalTrial, change func(*rca.Assessment)) {
		a, err := readRCAEvalAssessment(corpus, trial.Assessment)
		if err != nil {
			t.Fatal(err)
		}
		change(&a)
		writeJSONFile(t, filepath.Join(corpus, trial.Assessment), map[string]any{"state": "completed", "assessment": a})
	}
	for name, tc := range map[string]struct {
		trial func(corpus string, held []*rca.EvalTrial)
		want  string
	}{
		"its own":              {func(string, []*rca.EvalTrial) {}, ""},
		"another trial's file": {func(_ string, held []*rca.EvalTrial) { held[1].Assessment = held[0].Assessment }, "is trial"},
		"the same file, spelled otherwise": {func(_ string, held []*rca.EvalTrial) {
			held[1].Assessment = "assessments/./x/../" + strings.TrimPrefix(held[0].Assessment, "assessments/")
		}, "is trial"},
		"a copy of another trial's": {func(corpus string, held []*rca.EvalTrial) {
			a, _ := readRCAEvalAssessment(corpus, held[0].Assessment)
			assess(corpus, *held[1], func(mine *rca.Assessment) { *mine = a })
		}, "evidence digest mismatch"},
		"a trial pinned again": {func(_ string, held []*rca.EvalTrial) { held[0].EvidenceDigest = other }, "evidence digest mismatch"},
		"one that names no evidence": {func(corpus string, held []*rca.EvalTrial) {
			assess(corpus, *held[0], func(a *rca.Assessment) { a.Inputs.Archive = "" })
		}, "evidence digest mismatch"},
		"a baseline it does not have": {func(corpus string, held []*rca.EvalTrial) {
			assess(corpus, *held[0], func(a *rca.Assessment) { a.Inputs.Baseline = other })
		}, "baseline evidence"},
		"another baseline": {func(corpus string, held []*rca.EvalTrial) {
			held[0].BaselineRunID, held[0].BaselineEvidenceDigest = "base", strings.Repeat("ef", 32)
			assess(corpus, *held[0], func(a *rca.Assessment) { a.Inputs.Baseline = other })
		}, "baseline evidence"},
		"a pin an earlier engine made": {func(_ string, held []*rca.EvalTrial) {
			held[0].EvidenceDigest, held[0].ReplayedDigests = other, map[string]string{other: held[0].EvidenceDigest}
		}, ""},
		"what was noted of another pin": {func(_ string, held []*rca.EvalTrial) {
			held[0].EvidenceDigest, held[0].ReplayedDigests = other, map[string]string{strings.Repeat("ef", 32): held[0].EvidenceDigest}
		}, "does not pin"},
	} {
		corpus := rcaGateCorpus(t, rcaBuildEngine(), 0)
		editRCACorpus(t, corpus, func(m *rca.EvalManifest) {
			var held []*rca.EvalTrial
			for i := range m.Trials {
				if rca.EvalSplit(m.Trials[i].Seed) == rca.SplitHeldOut {
					held = append(held, &m.Trials[i])
				}
			}
			tc.trial(corpus, held)
		})
		_, err := rcaEval(corpus, "--split", "held_out")
		if _, stat := os.Stat(filepath.Join(corpus, "ledger.json")); os.IsNotExist(stat) {
			emptyRCALedger(t, corpus)
		} else if tc.want != "" {
			t.Errorf("%s was logged", name)
		}
		_, gate := rcaEval(corpus, "--gate")
		if tc.want == "" {
			if err != nil || gate != nil {
				t.Errorf("%s: %v, %v", name, err, gate)
			}
			continue
		}
		for _, err := range []error{err, gate} {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

// A bundle that lost hypotheses may have lost a wrong one, so no gate passes on it.
// The weekly workflow warns while a corpus is being collected and fails of anything
// else. Its own script decides that by what this command says.
func TestTheAccuracyWorkflowTellsACorpusBeingCollectedFromAFailure(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil || runtime.GOOS == "windows" {
		t.Skip("bash is required")
	}
	workflow, err := os.ReadFile("../../.github/workflows/rca-accuracy.yml")
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Jobs map[string]struct {
			Steps []struct {
				Env map[string]string
				Run string
			}
		}
	}
	if err := yaml.Unmarshal(workflow, &parsed); err != nil {
		t.Fatal(err)
	}
	script := ""
	for _, step := range parsed.Jobs["gate"].Steps {
		if strings.Contains(step.Run, "rca eval") {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("the workflow does not run the gate")
	}
	empty := t.TempDir()
	for name, body := range map[string]string{"manifest.json": `{"schema":"apexload.rca_eval_manifest.v2","trials":[]}`, "ledger.json": `{"schema":"apexload.rca_eval_ledger.v1","evaluations":[]}`} {
		if err := os.WriteFile(filepath.Join(empty, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	collecting := rcaGateCorpus(t, rcaBuildEngine(), 0)
	editRCACorpus(t, collecting, func(m *rca.EvalManifest) { m.Trials = m.Trials[:40] })
	emptyRCALedger(t, collecting)
	unknown := rcaGateCorpus(t, rcaBuildEngine(), 0)
	editRCACorpus(t, unknown, func(m *rca.EvalManifest) { m.Trials = m.Trials[:40] })
	judged := rcaGateCorpus(t, rcaBuildEngine(), 0)
	editRCACorpus(t, judged, func(m *rca.EvalManifest) { m.Trials = m.Trials[:40] })
	if _, err := rcaEval(judged, "--split", "held_out", "--unfinished"); err != nil {
		t.Fatal(err)
	}
	gone := rcaGateCorpus(t, rcaBuildEngine(), 0)
	if _, err := rcaEval(gone, "--split", "held_out"); err != nil {
		t.Fatal(err)
	}
	editRCACorpus(t, gone, func(m *rca.EvalManifest) { m.Trials = nil })
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "manifest.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		corpus, event string
		red           bool
	}{
		"no trial yet":               {empty, "schedule", false},
		"some trials":                {collecting, "schedule", false},
		"some trials, on request":    {collecting, "workflow_dispatch", true},
		"an engine was judged by it": {judged, "schedule", true},
		"its ledger is gone":         {unknown, "schedule", true},
		"its trials are gone":        {gone, "schedule", true},
		"a manifest that is broken":  {broken, "schedule", true},
	} {
		t.Run(name, func(t *testing.T) {
			_, verdict := rcaEval(tc.corpus, "--gate")
			if verdict == nil {
				t.Fatal("the gate passed")
			}
			// The build is a stand-in that says what this command says.
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			corpus := filepath.Join(root, "docs", "qa", "rca-eval")
			for _, dir := range []string{bin, corpus} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"manifest.json", "ledger.json"} {
				if data, err := os.ReadFile(filepath.Join(tc.corpus, name)); err == nil {
					if err := os.WriteFile(filepath.Join(corpus, name), data, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			said := filepath.Join(root, "said.txt")
			if err := os.WriteFile(said, []byte("Error: "+verdict.Error()+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			build := "#!/bin/sh\nprintf '#!/bin/sh\\ncat \"%s\" >&2\\nexit 1\\n' '" + said + "' > \"$3\"\nchmod +x \"$3\"\n"
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte(build), 0o700); err != nil {
				t.Fatal(err)
			}
			summary := filepath.Join(root, "summary.md")
			command := exec.Command("bash", "-c", script)
			command.Dir = root
			command.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "RUNNER_TEMP="+root, "GITHUB_STEP_SUMMARY="+summary, "EVENT="+tc.event)
			output, err := command.CombinedOutput()
			if (err != nil) != tc.red || strings.Contains(string(output), "::warning") == tc.red {
				t.Errorf("red=%v: %v\n%s", tc.red, err, output)
			}
			if text, _ := os.ReadFile(summary); !strings.Contains(string(text), strings.TrimSpace(verdict.Error())) {
				t.Errorf("the summary does not say why: %s", text)
			}
		})
	}
}

func TestRCAGateNeedsEveryHypothesis(t *testing.T) {
	corpus := rcaGateCorpus(t, rcaBuildEngine(), 0)
	manifest, err := readRCAEvalManifest(corpus)
	if err != nil {
		t.Fatal(err)
	}
	trial := manifest.TrialsIn(rca.SplitHeldOut)[0]
	a, err := readRCAEvalAssessment(corpus, trial.Assessment)
	if err != nil {
		t.Fatal(err)
	}
	a.HypothesesCut = 9
	writeJSONFile(t, filepath.Join(corpus, trial.Assessment), map[string]any{"truncated": true, "assessment": a})
	// The engine's one evaluation is not spent on it unasked.
	out, err := rcaEval(corpus, "--split", "held_out")
	wantRCAVerdict(t, err, "lost hypotheses to a size limit")
	if _, err := os.Stat(filepath.Join(corpus, "ledger.json")); !os.IsNotExist(err) || out != "" {
		t.Fatalf("it was logged: %v %s", err, out)
	}
	out, err = rcaEval(corpus, "--split", "held_out", "--unfinished")
	if err != nil || !strings.Contains(out, "lost hypotheses to a size limit") {
		t.Fatalf("%v %s", err, out)
	}
	// What was judged may be shown again: that spends nothing.
	if _, err := rcaEval(corpus, "--split", "held_out"); err != nil {
		t.Fatal(err)
	}
	_, err = rcaEval(corpus, "--gate")
	wantRCAVerdict(t, err, "unsupported_high_confidence")
}
