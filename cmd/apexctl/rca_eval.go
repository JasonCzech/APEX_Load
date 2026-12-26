package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rcaEvalPollInterval is how often a replay asks whether an analysis ended.
var rcaEvalPollInterval = 2 * time.Second

const (
	maxRCAEvalManifestBytes   = 16 << 20
	maxRCAEvalAssessmentBytes = 8 << 20
)

// executeRCAEval scores a labelled corpus's assessments:
//
//	apexctl rca eval --corpus DIR [--split calibration|held_out|all]
//	    [--replay --api URL] [--out FILE] [--unfinished] [--require-bars | --gate]
//
// With --replay it first re-analyzes each trial's frozen run archive with
// the controller's current engine and saves the assessments in the corpus. A
// run that is gone, or whose evidence is not what the trial pins, fails it.
// Replayed or not, only an assessment of the evidence its trial pins is scored.
// The default split is calibration; held-out labels are scored only when
// asked for, and each time is logged in the corpus's ledger.json before the
// scores are shown: once for each engine version. So a corpus that is short of its
// minimums is refused, before anything is replayed, unless --unfinished says that
// the engine's one evaluation is to be spent on it.
//
// --gate judges the committed held-out assessments as --require-bars does, and
// also fails unless they are of this build's engine and in the ledger. It
// changes nothing in the corpus.
func executeRCAEval(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("rca eval", flag.ContinueOnError)
	flags.SetOutput(out)
	corpus := flags.String("corpus", "", "corpus directory holding manifest.json")
	split := flags.String("split", rca.SplitCalibration, "calibration, held_out or all")
	replay := flags.Bool("replay", false, "re-analyze each trial's run archive before scoring")
	endpoint := flags.String("api", "http://127.0.0.1:8080", "controller URL for --replay")
	timeout := flags.Duration("timeout", 10*time.Minute, "how long one trial's replay may take")
	outFile := flags.String("out", "", "also write the scores to this file")
	requireBars := flags.Bool("require-bars", false, "fail unless the corpus is ready and every release bar is met")
	unfinished := flags.Bool("unfinished", false, "score held-out trials though the corpus is short of its minimums: this uses up the engine version's one evaluation by them")
	gate := flags.Bool("gate", false, "as --split held_out --require-bars, for the corpus as it is committed: also fail unless its assessments are of this build's engine and logged; changes nothing")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *corpus == "" || flags.NArg() != 0 {
		return errors.New("usage: apexctl rca eval --corpus DIR [--split calibration|held_out|all] [--replay --api URL] [--out FILE] [--unfinished] [--require-bars | --gate]")
	}
	manifest, err := readRCAEvalManifest(*corpus)
	if err != nil {
		return err
	}
	if *split != rca.SplitCalibration && *split != rca.SplitHeldOut && *split != rca.SplitAll {
		return errors.New("--split must be calibration, held_out or all")
	}
	if *gate {
		if *replay || *split != rca.SplitCalibration && *split != rca.SplitHeldOut {
			return errors.New("--gate judges the committed held-out assessments; it takes no --replay and no other --split")
		}
		*requireBars, *split = true, rca.SplitHeldOut
	}
	if *requireBars && *split != rca.SplitHeldOut {
		// The release gate is judged on trials the parameters never saw.
		return errors.New("--require-bars needs --split held_out")
	}
	trials := manifest.TrialsIn(*split)
	if *requireBars && len(trials) == 0 {
		return &verdictError{exitCodeTestFailure, "no corpus: the manifest has no held-out trials, so nothing was judged"}
	}
	if gaps := manifest.CorpusGaps(); *split != rca.SplitCalibration && !*gate && !*unfinished && len(gaps) > 0 && len(manifest.ControlledHeldOut()) > 0 {
		return &verdictError{exitCodeTestFailure, "the corpus is not ready, and an engine version is judged by the held-out trials once: " + strings.Join(gaps, "; ") +
			". Score --split calibration meanwhile, or add --unfinished to spend this engine's evaluation on what there is"}
	}
	if *replay {
		client := NewApiClient(*endpoint)
		client.Client.Timeout = rcaTrialRequestTimeout
		for _, t := range trials {
			if err := replayRCATrial(ctx, client, *corpus, t, *timeout); err != nil {
				return fmt.Errorf("trial %s: %w", t.ID, err)
			}
			// The names are not kept, so nobody but the curator can look for them.
			if t.Origin == rca.OriginField {
				fmt.Fprintf(os.Stderr, "warning: trial %s: %s is new and was not searched for customers' names; check it before it is committed\n", t.ID, t.Assessment)
			}
		}
		// It may say now what this engine takes the pinned digests to be.
		if manifest, err = readRCAEvalManifest(*corpus); err != nil {
			return err
		}
		trials = manifest.TrialsIn(*split)
	}
	assessments, err := readRCAEvalAssessments(*corpus, trials)
	if err != nil {
		return err
	}
	scores, err := rca.ScoreEvaluation(manifest, assessments, *split)
	if err != nil {
		return err
	}
	if err := checkRCALedger(*corpus, manifest, assessments, *split, *gate); err != nil {
		return err
	}
	body, err := json.MarshalIndent(scores, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if _, err := out.Write(body); err != nil {
		return err
	}
	if *outFile != "" {
		if err := os.WriteFile(*outFile, body, 0o644); err != nil {
			return err
		}
	}
	if *requireBars {
		var unmet []string
		for _, bar := range scores.Bars {
			if !bar.Met {
				unmet = append(unmet, describeRCABar(bar))
			}
		}
		if !scores.CorpusReady || len(unmet) > 0 {
			return &verdictError{exitCodeTestFailure, fmt.Sprintf("release bars not met: corpus ready %v, unmet: %s", scores.CorpusReady, cmp.Or(strings.Join(unmet, "; "), "none"))}
		}
	}
	return nil
}

// describeRCABar states a bar's result beside its interval.
func describeRCABar(bar rca.BarResult) string {
	if bar.Rate == nil {
		return bar.Name + " not measured (bar " + bar.Bar + ")"
	}
	return fmt.Sprintf("%s %d of %d, 95%% interval %.1f%% to %.1f%% (bar %s)", bar.Name, bar.Rate.Successes, bar.Rate.Total, 100*bar.Rate.Low, 100*bar.Rate.High, bar.Bar)
}

// rcaBuildEngine is what a controller of this build stores as its engine.
func rcaBuildEngine() string { return rca.EngineVersion() + "+" + rca.ArchiveAdapterVersion }

// checkRCALedger logs a scoring that includes held-out trials, or with gate
// checks that it is logged and of this build's engine.
func checkRCALedger(corpus string, manifest rca.EvalManifest, assessments map[string]rca.Assessment, split string, gate bool) error {
	if split == rca.SplitCalibration || len(manifest.ControlledHeldOut()) == 0 {
		return nil
	}
	scores, err := rca.ScoreEvaluation(manifest, assessments, rca.SplitHeldOut)
	if err != nil {
		return err
	}
	evaluation, err := rca.NewHeldOutEvaluation(manifest, assessments, scores, time.Now())
	if err != nil {
		return err
	}
	path := filepath.Join(corpus, "ledger.json")
	ledger := rca.EvalLedger{Schema: rca.EvalLedgerSchema}
	data, err := readBounded(path, maxRCAEvalManifestBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := errors.Join(decodeStrictly(data, &ledger), ledger.Validate()); err != nil {
			return fmt.Errorf("ledger.json: %w", err)
		}
	}
	added, err := ledger.Record(evaluation)
	switch {
	case gate && evaluation.Engine != rcaBuildEngine():
		return &verdictError{exitCodeTestFailure, fmt.Sprintf("the held-out assessments are of engine %s, and this build's is %s: replay them on the lab's controller", evaluation.Engine, rcaBuildEngine())}
	case err != nil:
		return err
	case !added:
		return nil
	case gate:
		return &verdictError{exitCodeTestFailure, "the held-out assessments are not in ledger.json: score them with --split held_out, and commit it with them"}
	}
	body, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(path, append(body, '\n'))
}

func readRCAEvalManifest(corpus string) (rca.EvalManifest, error) {
	var manifest rca.EvalManifest
	data, err := readBounded(filepath.Join(corpus, "manifest.json"), maxRCAEvalManifestBytes)
	if err != nil {
		return manifest, err
	}
	if err := decodeStrictly(data, &manifest); err != nil {
		return manifest, fmt.Errorf("manifest.json: %w", err)
	}
	return manifest, manifest.Validate()
}

// corpusPath resolves a trial's file inside the corpus, refusing paths that
// leave it.
func corpusPath(corpus, name string) (string, error) {
	clean := filepath.Clean(name)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("assessment path %q leaves the corpus", name)
	}
	return filepath.Join(corpus, clean), nil
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	return data, nil
}

// readRCAEvalAssessments reads the assessments of trials, each of which has to be
// of the evidence its trial pins.
func readRCAEvalAssessments(corpus string, trials []rca.EvalTrial) (map[string]rca.Assessment, error) {
	assessments := make(map[string]rca.Assessment, len(trials))
	for _, t := range trials {
		a, err := readRCAEvalAssessment(corpus, t.Assessment)
		if err != nil {
			return nil, fmt.Errorf("trial %s: %w", t.ID, err)
		}
		if err := t.CheckAssessment(a); err != nil {
			return nil, fmt.Errorf("trial %s: %s: %w", t.ID, t.Assessment, err)
		}
		assessments[t.ID] = a
	}
	return assessments, nil
}

// readRCAEvalAssessment reads an assessment saved bare or as an analysis or
// bundle response, which carry it under "assessment".
func readRCAEvalAssessment(corpus, name string) (rca.Assessment, error) {
	var a rca.Assessment
	path, err := corpusPath(corpus, name)
	if err != nil {
		return a, err
	}
	data, err := readBounded(path, maxRCAEvalAssessmentBytes)
	if err != nil {
		return a, err
	}
	var wrapped struct {
		Assessment *rca.Assessment `json:"assessment"`
	}
	if json.Unmarshal(data, &wrapped) == nil && wrapped.Assessment != nil {
		return *wrapped.Assessment, nil
	}
	if err := json.Unmarshal(data, &a); err != nil || a.SchemaVersion != rca.AssessmentSchemaVersion {
		return a, fmt.Errorf("%s is not a %s assessment", name, rca.AssessmentSchemaVersion)
	}
	return a, nil
}

// replayRCATrial has the controller analyze a trial's run archive with its
// current engine and saves the assessment where the manifest names it. It fails,
// leaving the saved assessment as it was, when the run or its archive is gone or
// is not the evidence the trial pins.
func replayRCATrial(ctx context.Context, client *ApiClient, corpus string, t rca.EvalTrial, timeout time.Duration) error {
	path, err := corpusPath(corpus, t.Assessment)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var archive, baseline string
	if t.EvidenceDigest != "" {
		if archive, err = checkRCAEvidence(ctx, client, t.RunID, t.EvidenceDigest); err != nil {
			return err
		}
	}
	if t.BaselineEvidenceDigest != "" {
		if baseline, err = checkRCAEvidence(ctx, client, t.BaselineRunID, t.BaselineEvidenceDigest); err != nil {
			return fmt.Errorf("baseline: %w", err)
		}
	}
	analysis, err := analyzeRCARun(ctx, client, t.RunID, t.BaselineRunID)
	if err != nil {
		return err
	}
	t.ReplayedDigests = nil
	for pin, now := range map[string]string{t.EvidenceDigest: archive, t.BaselineEvidenceDigest: baseline} {
		if pin != now {
			if t.ReplayedDigests == nil {
				t.ReplayedDigests = map[string]string{}
			}
			t.ReplayedDigests[pin] = now
		}
	}
	// It may have been rewritten in between, or compared with a baseline the
	// trial does not have.
	if err := t.CheckAssessment(rca.Assessment{Inputs: analysis.Inputs}); err != nil {
		return fmt.Errorf("analysis %s read other evidence than the trial pins: %w", analysis.AnalysisID, err)
	}
	noteOtherRCAInputs(corpus, t, analysis.Inputs)
	body := analysis.body
	if t.Origin == rca.OriginField {
		if body, err = fieldRCAAssessment(analysis); err != nil {
			return err
		}
	}
	if err := replaceFile(path, body); err != nil {
		return err
	}
	return noteReplayedDigests(corpus, t)
}

// noteOtherRCAInputs warns when a replay read other evidence beside the archive than
// the saved assessment did. A trial does not pin it, so the two can differ without the
// engine having changed.
func noteOtherRCAInputs(corpus string, t rca.EvalTrial, now rca.InputDigests) {
	saved, err := readRCAEvalAssessment(corpus, t.Assessment)
	if err != nil {
		return
	}
	if differ := differingRCAInputs(saved.Inputs, now); len(differ) > 0 {
		fmt.Fprintf(os.Stderr, "warning: trial %s: the replay did not read what the saved assessment did: %s differ, so a change of its score need not be the engine's\n", t.ID, strings.Join(differ, ", "))
	}
}

// differingRCAInputs names what two analyses read differently that no trial pins.
func differingRCAInputs(saved, now rca.InputDigests) []string {
	var differ []string
	for _, of := range []struct{ name, was, is string }{
		{"the providers' answers (enrichment)", saved.Enrichment, now.Enrichment},
		{"the mapping decisions", saved.Mapping, now.Mapping},
		{"the metric-kind decisions", saved.MetricKinds, now.MetricKinds},
	} {
		if of.was != of.is {
			differ = append(differ, of.name)
		}
	}
	return differ
}

// noteReplayedDigests records in the manifest what the replaying engine takes a
// trial's pinned digests to be, so that the assessment is known as the trial's.
func noteReplayedDigests(corpus string, t rca.EvalTrial) error {
	_, err := changeRCAManifest(corpus, func(manifest rca.EvalManifest) (rca.EvalManifest, bool, error) {
		at := slices.IndexFunc(manifest.Trials, func(known rca.EvalTrial) bool { return known.ID == t.ID })
		if at < 0 || manifest.Trials[at].EvidenceDigest != t.EvidenceDigest || manifest.Trials[at].BaselineEvidenceDigest != t.BaselineEvidenceDigest {
			return manifest, false, errors.New("the manifest changed during the replay")
		}
		if maps.Equal(manifest.Trials[at].ReplayedDigests, t.ReplayedDigests) {
			return manifest, false, nil
		}
		manifest.Trials[at].ReplayedDigests = t.ReplayedDigests
		return manifest, true, manifest.Validate()
	})
	return err
}
