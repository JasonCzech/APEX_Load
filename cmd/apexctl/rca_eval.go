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
//	    [--replay [--field] --api URL] [--out FILE] [--unfinished] [--require-bars | --gate]
//
// With --replay it first re-analyzes each controlled trial's frozen run archive
// with the controller's current engine. A run that is gone, or whose evidence is not
// what the trial pins, fails it. The assessments are saved in the corpus together,
// once all are in and the ledger takes them: until then it is as it was. With
// --field the field trials are replayed instead, whose runs may be on another
// controller, and scored alone: they are no part of an evaluation.
// Replayed or not, only an assessment of the evidence its trial pins is scored.
// The default split is calibration; held-out labels are scored only when
// asked for, and each time is logged in the corpus's ledger.json before the
// scores are shown: once for each engine version. So a corpus that is short of its
// minimums is refused, before anything is replayed, and so are assessments that are
// not fit to be judged by, unless --unfinished says that the engine's one
// evaluation is to be spent on them.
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
	field := flags.Bool("field", false, "with --replay: replay and score the field trials alone, not the controlled ones")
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
		return errors.New("usage: apexctl rca eval --corpus DIR [--split calibration|held_out|all] [--replay [--field] --api URL] [--out FILE] [--unfinished] [--require-bars | --gate]")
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
	if *field && (!*replay || *requireBars) {
		return errors.New("--field goes with --replay, and field trials meet no bars")
	}
	if *requireBars && *split != rca.SplitHeldOut {
		// The release gate is judged on trials the parameters never saw.
		return errors.New("--require-bars needs --split held_out")
	}
	if *field {
		manifest.Trials = slices.DeleteFunc(manifest.Trials, func(t rca.EvalTrial) bool { return t.Origin != rca.OriginField })
		if len(manifest.TrialsIn(*split)) == 0 {
			return errors.New("the split has no field trials")
		}
	}
	if *gate {
		if err := checkRCACollected(*corpus, manifest); err != nil {
			return err
		}
	}
	trials := manifest.TrialsIn(*split)
	if *requireBars && len(trials) == 0 {
		return &verdictError{exitCodeTestFailure, rcaNoCorpus + ": the manifest has no held-out trials, so nothing was judged"}
	}
	if gaps := manifest.CorpusGaps(); *split != rca.SplitCalibration && !*gate && !*unfinished && len(gaps) > 0 && len(manifest.ControlledHeldOut()) > 0 {
		return &verdictError{exitCodeTestFailure, "the corpus is not ready, and an engine version is judged by the held-out trials once: " + strings.Join(gaps, "; ") +
			". Score --split calibration meanwhile, or add --unfinished to spend this engine's evaluation on what there is"}
	}
	replayed := rcaReplay{}
	if *replay {
		// Outside the corpus: what a refused replay concluded of held-out trials is not
		// left there to be read.
		if replayed.dir, err = os.MkdirTemp("", "apexctl-rca-replay-*"); err != nil {
			return err
		}
		defer os.RemoveAll(replayed.dir)
		client := NewApiClient(*endpoint)
		client.Client.Timeout = rcaTrialRequestTimeout
		for i, t := range trials {
			if (t.Origin == rca.OriginField) != *field {
				continue
			}
			if trials[i], err = replayed.trial(ctx, client, *corpus, t, *timeout); err != nil {
				return fmt.Errorf("trial %s: %w", t.ID, err)
			}
			manifest.Trials[slices.IndexFunc(manifest.Trials, func(known rca.EvalTrial) bool { return known.ID == t.ID })] = trials[i]
		}
	}
	assessments, err := readRCAEvalAssessments(*corpus, trials, replayed)
	if err != nil {
		return err
	}
	scores, err := rca.ScoreEvaluation(manifest, assessments, *split)
	if err != nil {
		return err
	}
	// What the ledger refuses is not saved, and what could not be saved is not
	// logged: the engine version's one evaluation is then still to be had. Nothing is
	// shown before both are done.
	ledger, err := checkRCALedger(*corpus, manifest, assessments, *split, *gate, *unfinished)
	if err != nil {
		return err
	}
	if err := replayed.save(*corpus); err != nil {
		return err
	}
	if err := writeRCALedger(*corpus, ledger); err != nil {
		if len(replayed.trials) > 0 {
			return fmt.Errorf("the replayed assessments are saved in the corpus, but this evaluation of them is not in its ledger. Run the same command without --replay to score and log them; another replay would replace a result that can be read already: %w", err)
		}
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

// readRCALedger reads a corpus's ledger, which is empty where there is none.
func readRCALedger(corpus string) (rca.EvalLedger, error) {
	ledger := rca.EvalLedger{Schema: rca.EvalLedgerSchema}
	data, err := readBounded(filepath.Join(corpus, "ledger.json"), maxRCAEvalManifestBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return ledger, nil
	}
	if err != nil {
		return ledger, err
	}
	if err := errors.Join(decodeStrictly(data, &ledger), ledger.Validate()); err != nil {
		return ledger, fmt.Errorf("ledger.json: %w", err)
	}
	return ledger, nil
}

// rcaNoCorpus begins the verdict on a corpus that was never judged because it is
// not whole. The weekly accuracy workflow warns of that and fails of all else.
const rcaNoCorpus = "no corpus"

// checkRCACollected fails while a corpus is being collected: no engine was ever
// judged by it, and it is short of its minimums. Once one was, anything it lacks is
// a failure like any other.
func checkRCACollected(corpus string, manifest rca.EvalManifest) error {
	gaps := manifest.CorpusGaps()
	// The committed corpus has a ledger from the start. Without it nobody can tell
	// that no engine was judged yet.
	if _, err := os.Stat(filepath.Join(corpus, "ledger.json")); err != nil {
		return fmt.Errorf("the corpus's ledger of evaluations cannot be read: %w", err)
	}
	ledger, err := readRCALedger(corpus)
	if err != nil || len(gaps) == 0 || len(ledger.Evaluations) > 0 {
		return err
	}
	return &verdictError{exitCodeTestFailure, rcaNoCorpus + ": its trials are still being collected, so nothing was judged: " + strings.Join(gaps, "; ")}
}

// checkRCALedger returns the ledger with a scoring that includes held-out trials
// added, for writeRCALedger, or nil when there is nothing to add. With gate it
// checks that the scoring is logged and of this build's engine. What is not fit to
// judge an engine by is refused unless unfinished says so.
func checkRCALedger(corpus string, manifest rca.EvalManifest, assessments map[string]rca.Assessment, split string, gate, unfinished bool) (*rca.EvalLedger, error) {
	if split == rca.SplitCalibration || len(manifest.ControlledHeldOut()) == 0 {
		return nil, nil
	}
	scores, err := rca.ScoreEvaluation(manifest, assessments, rca.SplitHeldOut)
	if err != nil {
		return nil, err
	}
	evaluation, err := rca.NewHeldOutEvaluation(manifest, assessments, scores, time.Now())
	if err != nil {
		return nil, err
	}
	ledger, err := readRCALedger(corpus)
	if err != nil {
		return nil, err
	}
	added, err := ledger.Record(evaluation)
	switch {
	case gate && evaluation.Engine != rcaBuildEngine():
		return nil, &verdictError{exitCodeTestFailure, fmt.Sprintf("the held-out assessments are of engine %s, and this build's is %s: replay them on the lab's controller", evaluation.Engine, rcaBuildEngine())}
	case err != nil:
		return nil, err
	case !added:
		return nil, nil
	case gate:
		return nil, &verdictError{exitCodeTestFailure, "the held-out assessments are not in ledger.json: score them with --split held_out, and commit it with them"}
	case !unfinished && !scores.CorpusReady:
		return nil, &verdictError{exitCodeTestFailure, "the assessments are not fit to judge an engine version by, which is done once: " + strings.Join(scores.Gaps, "; ") +
			". Nothing was logged. Put that right, or add --unfinished to spend this engine's evaluation on what there is"}
	}
	return &ledger, nil
}

// writeRCALedger logs what checkRCALedger returned, if anything.
func writeRCALedger(corpus string, ledger *rca.EvalLedger) error {
	if ledger == nil {
		return nil
	}
	body, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(corpus, "ledger.json"), append(body, '\n'))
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

// readRCAEvalAssessments reads the assessments of trials, those just replayed where
// there are any, each of which has to be of the evidence its trial pins.
func readRCAEvalAssessments(corpus string, trials []rca.EvalTrial, replayed rcaReplay) (map[string]rca.Assessment, error) {
	assessments := make(map[string]rca.Assessment, len(trials))
	for _, t := range trials {
		from := corpus
		if replayed.has(t.ID) {
			from = replayed.dir
		}
		a, err := readRCAEvalAssessment(from, t.Assessment)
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

// rcaReplay holds what a replay concluded until all of it is saved in the corpus.
type rcaReplay struct {
	// dir has the assessments, by the paths the corpus has them at.
	dir    string
	trials []rca.EvalTrial
}

func (r rcaReplay) has(id string) bool {
	return slices.ContainsFunc(r.trials, func(t rca.EvalTrial) bool { return t.ID == id })
}

// trial has the controller analyze a trial's run archive with its current engine, and
// returns the trial with what that engine takes its pinned digests to be. It fails
// when the run or its archive is gone or is not the evidence the trial pins.
func (r *rcaReplay) trial(ctx context.Context, client *ApiClient, corpus string, t rca.EvalTrial, timeout time.Duration) (rca.EvalTrial, error) {
	path, err := corpusPath(r.dir, t.Assessment)
	if err != nil {
		return t, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var archive, baseline string
	if t.EvidenceDigest != "" {
		if archive, err = checkRCAEvidence(ctx, client, t.RunID, t.EvidenceDigest); err != nil {
			return t, err
		}
	}
	if t.BaselineEvidenceDigest != "" {
		if baseline, err = checkRCAEvidence(ctx, client, t.BaselineRunID, t.BaselineEvidenceDigest); err != nil {
			return t, fmt.Errorf("baseline: %w", err)
		}
	}
	analysis, err := analyzeRCARun(ctx, client, t.RunID, t.BaselineRunID)
	if err != nil {
		return t, err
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
		return t, fmt.Errorf("analysis %s read other evidence than the trial pins: %w", analysis.AnalysisID, err)
	}
	noteOtherRCAInputs(corpus, t, analysis.Inputs)
	body := analysis.body
	if t.Origin == rca.OriginField {
		if body, err = fieldRCAAssessment(analysis); err != nil {
			return t, err
		}
	}
	if err := replaceFile(path, body); err != nil {
		return t, err
	}
	r.trials = append(r.trials, t)
	return t, nil
}

// noteOtherRCAInputs warns when a replay read other things beside the archives than
// the analysis the trial was recorded with did, or the saved assessment where the
// trial does not say. The scores count such trials.
func noteOtherRCAInputs(corpus string, t rca.EvalTrial, now rca.InputDigests) {
	was := t.ReadBeside
	if was == nil {
		saved, err := readRCAEvalAssessment(corpus, t.Assessment)
		if err != nil {
			return
		}
		beside := rca.ReadBesideOf(saved.Inputs)
		was = &beside
	}
	if differ := was.Differing(rca.ReadBesideOf(now)); len(differ) > 0 {
		fmt.Fprintf(os.Stderr, "warning: trial %s: the replay did not read what the trial was recorded with: %s differ, so a change of its score need not be the engine's\n", t.ID, strings.Join(differ, ", "))
	}
}

// save puts the replayed assessments in the corpus, and in its manifest what the
// replaying engine takes the pinned digests to be, so that each is known as its
// trial's. One that is stopped halfway is mended by replaying again: not every
// assessment is there to be read. Once all are, scoring them without a replay logs
// the result they are.
func (r rcaReplay) save(corpus string) error {
	if len(r.trials) == 0 {
		return nil
	}
	_, err := changeRCAManifest(corpus, func(manifest rca.EvalManifest) (rca.EvalManifest, bool, error) {
		changed := false
		for _, t := range r.trials {
			at := slices.IndexFunc(manifest.Trials, func(known rca.EvalTrial) bool { return known.ID == t.ID })
			if at < 0 || manifest.Trials[at].EvidenceDigest != t.EvidenceDigest || manifest.Trials[at].BaselineEvidenceDigest != t.BaselineEvidenceDigest {
				return manifest, false, errors.New("the manifest changed during the replay")
			}
			if !maps.Equal(manifest.Trials[at].ReplayedDigests, t.ReplayedDigests) {
				manifest.Trials[at].ReplayedDigests, changed = t.ReplayedDigests, true
			}
		}
		if err := manifest.Validate(); err != nil {
			return manifest, false, err
		}
		for _, t := range r.trials {
			from, err := corpusPath(r.dir, t.Assessment)
			if err != nil {
				return manifest, false, err
			}
			to, err := corpusPath(corpus, t.Assessment)
			if err != nil {
				return manifest, false, err
			}
			body, err := os.ReadFile(from)
			if err == nil {
				err = replaceFile(to, body)
			}
			if err != nil {
				return manifest, false, err
			}
		}
		return manifest, changed, nil
	})
	if err != nil {
		return err
	}
	for _, t := range r.trials {
		// The names are not kept, so nobody but the curator can look for them.
		if t.Origin == rca.OriginField {
			fmt.Fprintf(os.Stderr, "warning: trial %s: %s is new and was not searched for customers' names; check it before it is committed\n", t.ID, t.Assessment)
		}
	}
	return nil
}
