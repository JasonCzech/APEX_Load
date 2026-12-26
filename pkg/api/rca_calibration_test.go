package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/rcafixture"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Calibration compares candidate engine parameters over the archives of the
// corpus's calibration trials. It is opt-in, on the host with the lab
// controller's data, with that controller stopped:
//
//	APEXLOAD_RCA_CALIBRATION=docs/qa/rca-eval \
//	APEXLOAD_RCA_CALIBRATION_DB=/lab/apexload.db \
//	APEXLOAD_RCA_CALIBRATION_NULL_TABLES=/lab/null-tables \
//	APEXLOAD_RCA_CALIBRATION_OUT=/lab/calibration.json \
//	go test ./pkg/api -run '^TestRCACalibration$' -count=1 -timeout 24h -v
//
// It changes no parameter: it writes down what each did. Adopting one means
// changing the default and the version that names it, and a held-out evaluation.
const (
	envRCACalibration           = "APEXLOAD_RCA_CALIBRATION"
	envRCACalibrationDB         = "APEXLOAD_RCA_CALIBRATION_DB"
	envRCACalibrationNullTables = "APEXLOAD_RCA_CALIBRATION_NULL_TABLES"
	envRCACalibrationOut        = "APEXLOAD_RCA_CALIBRATION_OUT"
	// envRCACalibrationWorkdir is where that controller ran, for archive paths
	// it recorded relative to it.
	envRCACalibrationWorkdir = "APEXLOAD_RCA_CALIBRATION_WORKDIR"
)

// rcaMissedOnsetTolerance is how much worse than the defaults a candidate's
// share of missed onsets may be.
const rcaMissedOnsetTolerance = 0.02

type rcaCandidate struct {
	Name   string     `json:"name"`
	Params rca.Params `json:"-"`
}

// rcaCalibrationStage tries values of one group of parameters, the rest being
// what the stages before it chose.
type rcaCalibrationStage struct {
	name       string
	candidates func(from rca.Params) []rcaCandidate
}

func rcaCalibrationStages() []rcaCalibrationStage {
	stage := func(name string, values []float64, set func(p *rca.Params, value float64)) rcaCalibrationStage {
		return rcaCalibrationStage{name, func(from rca.Params) []rcaCandidate {
			var out []rcaCandidate
			for _, value := range values {
				p := from
				set(&p, value)
				out = append(out, rcaCandidate{fmt.Sprintf("%s=%g", name, value), p})
			}
			return out
		}}
	}
	stages := []rcaCalibrationStage{
		stage("alarm_threshold", []float64{5, 6, 8}, func(p *rca.Params, v float64) { p.Detect.H = v }),
		stage("floors", []float64{0.5, 1, 2}, func(p *rca.Params, v float64) {
			d := &p.Detect
			for _, floor := range []*float64{&d.RelativeFloor, &d.LatencyFloorMs, &d.ErrorRateFloorPct, &d.ThroughputFloor, &d.UnitFloor, &d.PayloadRelativeFloor, &d.PayloadFloorBytes, &d.BacklogFloor, &d.ScoreFloor} {
				*floor *= v
			}
		}),
		stage("lead_margin_minutes", []float64{2, 5, 10}, func(p *rca.Params, v float64) { p.LeadMargin = time.Duration(v * float64(time.Minute)) }),
		// How near its limit a generator may come: the room left below it.
		stage("validity_headroom", []float64{0.5, 1, 2}, func(p *rca.Params, v float64) {
			for _, pct := range []*float64{&p.Validity.CPUPct, &p.Validity.MemoryPct, &p.Validity.PortPct} {
				*pct = 100 - (100-*pct)*v
			}
		}),
		// How much time it may lose to steal, throttling and collection.
		stage("validity_pressure", []float64{0.5, 1, 2}, func(p *rca.Params, v float64) {
			for _, share := range []*float64{&p.Validity.StealPct, &p.Validity.ThrottledFraction, &p.Validity.GCPausePct} {
				*share *= v
			}
		}),
		stage("knee_ratio", []float64{2, 3, 4}, func(p *rca.Params, v float64) { p.KneeSlopeRatio = v }),
	}
	// Each weight is tried once, from its default, so none moves by more than
	// this quarter.
	weights := reflect.TypeOf(rca.DefaultParams.Signatures)
	for i := range weights.NumField() {
		name, _, _ := strings.Cut(weights.Field(i).Tag.Get("json"), ",")
		stages = append(stages, stage("weight."+name, []float64{0.75, 1, 1.25}, func(p *rca.Params, v float64) {
			field := reflect.ValueOf(&p.Signatures).Elem().Field(i)
			field.SetFloat(field.Float() * v)
		}))
	}
	return stages
}

// rcaCandidateResult is what a candidate scored.
type rcaCandidateResult struct {
	Name        string           `json:"name"`
	Fingerprint string           `json:"fingerprint"`
	FalseOnsets *rca.OnsetRate   `json:"false_onsets"`
	Missed      rca.MissedOnsets `json:"missed_onsets"`
	Unscorable  int              `json:"detection_unscorable"`
	WrongHigh   *rca.Rate        `json:"unsupported_high_confidence,omitempty"`
	FalseBlame  *rca.Rate        `json:"false_attribution,omitempty"`
	Validity    *rca.Rate        `json:"validity_agreement,omitempty"`
	Top1        *rca.Rate        `json:"top1,omitempty"`
	Top3        *rca.Rate        `json:"top3,omitempty"`
	Refused     string           `json:"refused,omitempty"`
}

func rcaCandidateResultOf(c rcaCandidate, s rca.EvalScores) rcaCandidateResult {
	return rcaCandidateResult{Name: c.Name, Fingerprint: c.Params.ScoringFingerprint(), FalseOnsets: s.FalseOnsets.All, Missed: s.MissedOnsets, Unscorable: s.DetectionUnscorable,
		WrongHigh: s.UnsupportedHighConfidence, FalseBlame: s.FalseAttribution, Validity: s.ValidityAgreement, Top1: s.Top1, Top3: s.Top3}
}

// refusal says why a candidate may not replace the defaults, whatever its false
// onsets are, or nothing.
func (r rcaCandidateResult) refusal(defaults rcaCandidateResult) string {
	switch {
	case r.FalseOnsets == nil || r.Missed.Symptom == nil || r.Missed.Cause == nil:
		return "its onsets could not be judged"
	case r.Unscorable > defaults.Unscorable:
		return "fewer of its trials can be judged"
	case r.Missed.Symptom.Value > defaults.Missed.Symptom.Value+rcaMissedOnsetTolerance:
		return "it misses more symptom onsets"
	case r.Missed.Cause.Value > defaults.Missed.Cause.Value+rcaMissedOnsetTolerance:
		return "it misses more cause onsets"
	}
	return ""
}

// betterThan orders candidates by false onsets first. What detection does not
// decide is then told apart by what was made of it: wrong conclusions, then
// right ones. An equal candidate does not displace what is there.
func (r rcaCandidateResult) betterThan(than rcaCandidateResult) bool {
	value := func(rate *rca.Rate) float64 {
		if rate == nil {
			return 0
		}
		return rate.Value
	}
	return cmp.Or(
		cmp.Compare(r.FalseOnsets.PerSeriesHour, than.FalseOnsets.PerSeriesHour),
		cmp.Compare(value(r.WrongHigh), value(than.WrongHigh)),
		cmp.Compare(value(r.FalseBlame), value(than.FalseBlame)),
		cmp.Compare(value(than.Validity), value(r.Validity)),
		cmp.Compare(value(than.Top1), value(r.Top1)),
		cmp.Compare(value(than.Top3), value(r.Top3)),
	) < 0
}

type rcaCalibrationStep struct {
	Stage      string               `json:"stage"`
	Candidates []rcaCandidateResult `json:"candidates"`
	Chosen     string               `json:"chosen"`
}

type rcaCalibrationReport struct {
	Engine string `json:"engine"`
	// Gaps are what the corpus lacks of its own minimums. With any, one trial that
	// falls otherwise by chance could decide a value, so none is chosen: Usable is
	// false, and Chosen and Params are the defaults.
	Gaps     []string             `json:"gaps,omitempty"`
	Usable   bool                 `json:"usable"`
	Trials   []string             `json:"trials"`
	Defaults rcaCandidateResult   `json:"defaults"`
	Steps    []rcaCalibrationStep `json:"steps"`
	Chosen   rcaCandidateResult   `json:"chosen"`
	Params   rca.Params           `json:"params"`
}

// calibrateRCA goes through the stages in order, keeping of each the candidate
// that does best. gaps are what the corpus lacks: with any, the candidates are
// compared and none is kept. prepare gives a candidate its null table.
func calibrateRCA(gaps []string, stages []rcaCalibrationStage, prepare func(rca.Params) (rca.Params, error), score func(rca.Params) (rca.EvalScores, error)) (*rcaCalibrationReport, error) {
	judge := func(c rcaCandidate) (rcaCandidateResult, error) {
		scores, err := score(c.Params)
		if err != nil {
			return rcaCandidateResult{}, fmt.Errorf("%s: %w", c.Name, err)
		}
		return rcaCandidateResultOf(c, scores), nil
	}
	incumbent := rcaCandidate{"defaults", rca.DefaultParams}
	defaults, err := judge(incumbent)
	if err != nil {
		return nil, err
	}
	if reason := defaults.refusal(defaults); reason != "" {
		return nil, fmt.Errorf("the defaults cannot be compared with anything: %s (the calibration trials need symptom and cause targets, and time to judge)", reason)
	}
	report := &rcaCalibrationReport{Engine: rcaEngineVersion, Gaps: gaps, Usable: len(gaps) == 0, Defaults: defaults}
	best := defaults
	for _, stage := range stages {
		step := rcaCalibrationStep{Stage: stage.name, Chosen: "unchanged"}
		if !report.Usable {
			step.Chosen = "none: the corpus, or its calibration split, is below its minimums"
		}
		from := incumbent.Params
		for _, c := range stage.candidates(from) {
			if c.Params, err = prepare(c.Params); err != nil {
				return nil, fmt.Errorf("%s: %w", c.Name, err)
			}
			if c.Params.ScoringFingerprint() == from.ScoringFingerprint() {
				continue // It is what the stages before chose.
			}
			result, err := judge(c)
			if err != nil {
				return nil, err
			}
			result.Refused = result.refusal(defaults)
			step.Candidates = append(step.Candidates, result)
			if report.Usable && result.Refused == "" && result.betterThan(best) {
				best, incumbent, step.Chosen = result, c, c.Name
			}
		}
		report.Steps = append(report.Steps, step)
	}
	report.Chosen, report.Params = best, incumbent.Params
	return report, nil
}

// rcaCalibrationTrials is the manifest of the trials calibration may read.
// Held-out ones are not among them, and refuseHeldOut stops one that is asked for
// by itself. Nor are field trials: their archives may be on another controller,
// and nothing is fitted to them.
func rcaCalibrationTrials(manifest rca.EvalManifest) (rca.EvalManifest, error) {
	if err := manifest.Validate(); err != nil {
		return rca.EvalManifest{}, err
	}
	manifest.Trials = slices.DeleteFunc(manifest.TrialsIn(rca.SplitCalibration), func(t rca.EvalTrial) bool { return t.Origin == rca.OriginField })
	if len(manifest.Trials) == 0 {
		return rca.EvalManifest{}, errors.New("no corpus: the manifest has no controlled calibration trials, so there is nothing to calibrate on")
	}
	return manifest, nil
}

// The fewest controlled trials of a fault class, and controls, of the calibration
// split that a value is chosen by: half of the split's share of the corpus's minimums,
// as seeds do not divide each class alike.
const (
	minRCACalibrationPerClass = rca.MinTrialsPerClass * rca.CalibrationPercent / 200
	minRCACalibrationControls = rca.MinHealthyControls * rca.CalibrationPercent / 200
)

// rcaCalibrationGaps are what the corpus lacks as a whole, and what the calibration
// split, the only trials a value is chosen by, lacks of it.
func rcaCalibrationGaps(manifest, calibration rca.EvalManifest) []string {
	gaps := manifest.CorpusGaps()
	had := map[string]int{rca.HealthyClass: 0}
	for _, t := range manifest.Trials {
		if t.Origin != rca.OriginField {
			had[t.Class] = 0
		}
	}
	for _, t := range calibration.Trials {
		had[t.Class]++
	}
	for _, class := range slices.Sorted(maps.Keys(had)) {
		switch n := had[class]; {
		case class == rca.HealthyClass && n < minRCACalibrationControls:
			gaps = append(gaps, fmt.Sprintf("%d healthy controls in the calibration split, fewer than %d", n, minRCACalibrationControls))
		case class != rca.HealthyClass && n < minRCACalibrationPerClass:
			gaps = append(gaps, fmt.Sprintf("class %s has %d trials in the calibration split, fewer than %d", class, n, minRCACalibrationPerClass))
		}
	}
	return gaps
}

func refuseHeldOut(t rca.EvalTrial, heldOut map[string]string) error {
	if split := rca.EvalSplit(t.Seed); split != rca.SplitCalibration {
		return fmt.Errorf("trial %s is %s: calibration may not read it", t.ID, split)
	}
	return refuseHeldOutRuns(heldOut, t.RunID, t.BaselineRunID)
}

// refuseHeldOutRuns fails when one of the runs is a held-out trial's
// (EvalManifest.HeldOutRuns): its evidence is as held out as its label, whatever
// it would be read as.
func refuseHeldOutRuns(heldOut map[string]string, runs ...string) error {
	for _, run := range runs {
		if trial := heldOut[run]; trial != "" {
			return fmt.Errorf("run %s is held-out trial %s's: calibration may not read it", run, trial)
		}
	}
	return nil
}

// rcaPayloadRuns are the other runs a queued analysis reads: its baseline and
// those of the rolling one.
func rcaPayloadRuns(payload rcaAnalysisPayload) []string {
	runs := []string{payload.Request.BaselineTestID}
	if payload.BaselineSelection != nil {
		for _, run := range payload.BaselineSelection.Rolling {
			runs = append(runs, run.TestID)
		}
	}
	return runs
}

// rcaCalibrationArchives looks archives up in the store alone. There is no test
// runner beside it, so nothing retires, prunes or rewrites the lab's archives.
type rcaCalibrationArchives struct {
	stubArchiveService
	store *storage.SQLiteStore
}

func (a *rcaCalibrationArchives) GetTestSummary(id string) (*ManagedTest, bool) {
	record, err := a.store.GetTest(id)
	if err != nil || record == nil {
		return nil, false
	}
	return managedTestFromRecord(record), true
}
func (a *rcaCalibrationArchives) GetTest(id string) (*ManagedTest, bool) { return a.GetTestSummary(id) }
func (a *rcaCalibrationArchives) GetRunArchive(id string) (*storage.RunArchiveRecord, bool) {
	return a.GetRunArchiveContext(context.Background(), id)
}
func (a *rcaCalibrationArchives) GetRunArchiveContext(ctx context.Context, id string) (*storage.RunArchiveRecord, bool) {
	record, err := a.store.GetRunArchiveContext(ctx, id)
	return record, err == nil && record != nil
}

// openRCACalibrationStore opens a copy of the lab controller's database: the
// analyses that freeze a trial's inputs are queued in it, never in the lab's.
func openRCACalibrationStore(path, dir string) (*Server, *storage.SQLiteStore, error) {
	copied := filepath.Join(dir, "apexload.db")
	for _, suffix := range []string{"", "-wal"} {
		if err := copyFileTo(path+suffix, copied+suffix); err != nil && (suffix == "" || !errors.Is(err, os.ErrNotExist)) {
			return nil, nil, err
		}
	}
	store, err := storage.NewSQLiteStore(copied)
	if err != nil {
		return nil, nil, err
	}
	return &Server{store: store, archiveService: &rcaCalibrationArchives{store: store}}, store, nil
}

func copyFileTo(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// checkRCAPinned fails unless a run's archive is whole and holds the evidence a
// trial pins.
func checkRCAPinned(ctx context.Context, s *Server, run, pinned string) error {
	if pinned == "" {
		return fmt.Errorf("run %s has no pinned evidence digest", run)
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, run)
	if !ok {
		return fmt.Errorf("run %s has no archive", run)
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return fmt.Errorf("run %s: %w", run, err)
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return fmt.Errorf("run %s: %w", run, err)
	}
	if report := verifyRunArchiveIntegrity(record, manifest); !report.Verified {
		return fmt.Errorf("the archive of run %s is %s: %s", run, report.Status, report.Summary)
	}
	digests, err := rcaEvidenceDigestsOf(manifest)
	if err != nil {
		return err
	}
	if pinned != digests.current && pinned != digests.earlier {
		return fmt.Errorf("evidence digest mismatch: run %s has %s, and the trial pins %s", run, digests.current, pinned)
	}
	return nil
}

// readRCACalibrationTrial freezes and reads a calibration trial's evidence once,
// for every candidate to be tried on. heldOut are the runs it may not read.
func readRCACalibrationTrial(ctx context.Context, s *Server, t rca.EvalTrial, heldOut map[string]string) (*rcaAnalysisEvidence, error) {
	if err := refuseHeldOut(t, heldOut); err != nil {
		return nil, err
	}
	if err := checkRCAPinned(ctx, s, t.RunID, t.EvidenceDigest); err != nil {
		return nil, err
	}
	if t.BaselineRunID != "" {
		if err := checkRCAPinned(ctx, s, t.BaselineRunID, t.BaselineEvidenceDigest); err != nil {
			return nil, fmt.Errorf("baseline: %w", err)
		}
	}
	test, ok := s.archiveDomainService().GetTestSummary(t.RunID)
	if !ok {
		return nil, fmt.Errorf("run %s not found", t.RunID)
	}
	record, _ := s.archiveDomainService().GetRunArchiveContext(ctx, t.RunID)
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	analysis, _, err := s.queueRCAAnalysis(ctx, normalizeProjectID(test.ProjectID), test.ID, record, rcaAnalysisRequest{BaselineTestID: t.BaselineRunID}, storage.RCAOriginRequested)
	if err != nil {
		return nil, err
	}
	payload := rcaAnalysisPayloadOf(analysis)
	// The controller may have chosen a baseline, and more runs beside it.
	if err := refuseHeldOutRuns(heldOut, rcaPayloadRuns(payload)...); err != nil {
		return nil, err
	}
	evidence, err := s.readRCAAnalysisEvidence(ctx, analysis, payload)
	if err != nil {
		return nil, err
	}
	if evidence.budgeter.Exhausted() {
		return nil, errors.New("the budget ended before its evidence was read")
	}
	return evidence, nil
}

// scoreRCACalibration analyzes every trial with the parameters and scores them.
func scoreRCACalibration(manifest rca.EvalManifest, evidence map[string]*rcaAnalysisEvidence, params rca.Params) (rca.EvalScores, error) {
	assessments := map[string]rca.Assessment{}
	for id, e := range evidence {
		// No heap limit: the other trials' evidence is in memory too.
		a := e.assess(params, rca.NewBudgeter(rca.DefaultBudget, nil, nil))
		if rca.CutByBudget(a.Limitations) {
			// What it left out depends on how busy this host is.
			return rca.EvalScores{}, fmt.Errorf("trial %s: the budget cut its analysis short; run calibration on an idle host", id)
		}
		assessments[id] = *a
	}
	return rca.ScoreEvaluation(manifest, assessments, rca.SplitCalibration)
}

// rcaNullTables gives a candidate the null table for its alarm threshold, from
// the directory's fdr_null_h<threshold>.json. A candidate judged without one
// would set nothing aside as chance and could not be compared.
func rcaNullTables(dir string) func(rca.Params) (rca.Params, error) {
	return func(p rca.Params) (rca.Params, error) {
		if p.ChanceKnown() {
			return p, nil
		}
		name := fmt.Sprintf("fdr_null_h%g.json", p.Detect.H)
		data, err := os.ReadFile(filepath.Join(dir, name))
		if dir == "" || err != nil {
			return p, fmt.Errorf("no null table for the alarm threshold %g; write %s with APEXLOAD_RCA_NULL_TABLE=write APEXLOAD_RCA_NULL_TABLE_H=%g APEXLOAD_RCA_NULL_TABLE_OUT=$PWD/%s go test ./pkg/rca -run TestNullTable -timeout 60m, and name its directory in %s", p.Detect.H, name, p.Detect.H, name, envRCACalibrationNullTables)
		}
		return p.WithNullTable(data)
	}
}

// checkRCANullTables names every table the stages need and that is missing: before
// hours of comparison and not after them.
func checkRCANullTables(stages []rcaCalibrationStage, prepare func(rca.Params) (rca.Params, error)) error {
	var missing []error
	for _, stage := range stages {
		for _, c := range stage.candidates(rca.DefaultParams) {
			if _, err := prepare(c.Params); err != nil {
				missing = append(missing, err)
			}
		}
	}
	return errors.Join(missing...)
}

func readRCACalibrationManifest(corpus string) (manifest rca.EvalManifest, err error) {
	data, err := os.ReadFile(filepath.Join(corpus, "manifest.json"))
	if err != nil {
		return manifest, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return manifest, decoder.Decode(&manifest)
}

func TestRCACalibration(t *testing.T) {
	corpus := os.Getenv(envRCACalibration)
	if corpus == "" {
		t.Skipf("set %s to the evaluation corpus to calibrate the root-cause engine; see docs/qa/rca-eval/README.md", envRCACalibration)
	}
	// go test runs in the package's directory; a relative path is meant from the
	// repository's root.
	abs := func(path string) string {
		if path == "" || filepath.IsAbs(path) {
			return path
		}
		root, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(root, path)
	}
	manifest, err := readRCACalibrationManifest(abs(corpus))
	if err != nil {
		t.Fatal(err)
	}
	calibration, err := rcaCalibrationTrials(manifest)
	if err != nil {
		t.Fatal(err)
	}
	trials := calibration.Trials
	db, out, tables := abs(os.Getenv(envRCACalibrationDB)), abs(os.Getenv(envRCACalibrationOut)), abs(os.Getenv(envRCACalibrationNullTables))
	if db == "" || out == "" {
		t.Fatalf("%s and %s are required", envRCACalibrationDB, envRCACalibrationOut)
	}
	if dir := abs(os.Getenv(envRCACalibrationWorkdir)); dir != "" {
		t.Chdir(dir)
	}
	server, store, err := openRCACalibrationStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// A project may have turned the analysis off since.
	var projects []string
	for _, trial := range trials {
		if test, ok := server.archiveDomainService().GetTestSummary(trial.RunID); ok {
			projects = append(projects, normalizeProjectID(test.ProjectID))
		}
	}
	t.Setenv(envRCAV2Projects, strings.Join(projects, ","))
	evidence := map[string]*rcaAnalysisEvidence{}
	for _, trial := range trials {
		if evidence[trial.ID], err = readRCACalibrationTrial(context.Background(), server, trial, manifest.HeldOutRuns()); err != nil {
			t.Fatalf("trial %s: %v", trial.ID, err)
		}
	}
	stages := rcaCalibrationStages()
	if err := checkRCANullTables(stages, rcaNullTables(tables)); err != nil {
		t.Fatal(err)
	}
	report, err := calibrateRCA(rcaCalibrationGaps(manifest, calibration), stages, rcaNullTables(tables), func(p rca.Params) (rca.EvalScores, error) {
		return scoreRCACalibration(calibration, evidence, p)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, trial := range trials {
		report.Trials = append(report.Trials, trial.ID)
	}
	body, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(body, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if !report.Usable {
		t.Logf("%d calibration trials; NOT USABLE, nothing was chosen: the corpus, or its calibration split, is below its minimums (%s); the comparison alone is written to %s", len(trials), strings.Join(report.Gaps, "; "), out)
		return
	}
	t.Logf("%d calibration trials; chosen %s, false onsets %+v (defaults %+v); written to %s", len(trials), report.Chosen.Name, *report.Chosen.FalseOnsets, *report.Defaults.FalseOnsets, out)
}

// calibrationFieldTrial is a valid field trial of the calibration split like a
// controlled one, of a run that is not on this controller.
func calibrationFieldTrial(trial rca.EvalTrial) rca.EvalTrial {
	end := trial.FaultStart.Add(time.Minute)
	trial.ID, trial.RunID, trial.Origin, trial.Assessment = "field", "elsewhere", rca.OriginField, "field.json"
	trial.FaultEnd, trial.EvidenceDigest = &end, strings.Repeat("a", 64)
	trial.Field = &rca.EvalField{AnalysisID: "rca-1", IdentifiersRemoved: true,
		Reviews:       []rca.EvalFieldReview{{Reviewer: "a", ReviewedAt: end, Independent: true}, {Reviewer: "b", ReviewedAt: end, Independent: true}},
		CauseEvidence: []rca.EvalCauseEvidence{{Kind: rca.EvidenceIncidentRecord, Reference: "INC-1"}}}
	for trial.Seed = "field/1"; rca.EvalSplit(trial.Seed) != rca.SplitCalibration; {
		trial.Seed += "+"
	}
	return trial
}

func TestRCACalibrationRefusesHeldOutTrials(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	manifest := rca.EvalManifest{Schema: rca.EvalManifestSchema}
	if _, err := rcaCalibrationTrials(manifest); err == nil || !strings.Contains(err.Error(), "no corpus") {
		t.Fatalf("an empty corpus: %v", err)
	}
	for i := range 40 {
		id := fmt.Sprintf("t%02d", i)
		manifest.Trials = append(manifest.Trials, rca.EvalTrial{ID: id, Seed: "seed-" + id, RunID: "run-" + id, Class: "pool", FaultStart: &start, ExpectedSignature: "pool_exhaustion", Assessment: id + ".json"})
	}
	calibration, err := rcaCalibrationTrials(manifest)
	trials := calibration.Trials
	if err != nil || len(trials) == 0 || len(trials) == len(manifest.Trials) {
		t.Fatal(len(trials), err)
	}
	heldOut := manifest.TrialsIn(rca.SplitHeldOut)
	for _, trial := range trials {
		if slices.ContainsFunc(heldOut, func(h rca.EvalTrial) bool { return h.ID == trial.ID }) || refuseHeldOut(trial, manifest.HeldOutRuns()) != nil {
			t.Fatalf("%s is held out", trial.ID)
		}
	}
	// One handed to the loader directly is refused before anything of its run is
	// looked up.
	if _, err := readRCACalibrationTrial(context.Background(), nil, heldOut[0], manifest.HeldOutRuns()); err == nil || !strings.Contains(err.Error(), "may not read it") {
		t.Fatalf("%v", err)
	}
	// Nor may one's run come in as another trial's baseline: named in the
	// manifest, or chosen by the controller, alone or in a rolling baseline.
	compared := trials[0]
	compared.BaselineRunID = heldOut[0].RunID
	if _, err := readRCACalibrationTrial(context.Background(), nil, compared, manifest.HeldOutRuns()); err == nil || !strings.Contains(err.Error(), "held-out trial "+heldOut[0].ID) {
		t.Fatalf("a held-out baseline: %v", err)
	}
	named := manifest
	named.Trials = append([]rca.EvalTrial{compared}, heldOut...)
	if _, err := rcaCalibrationTrials(named); err == nil || !strings.Contains(err.Error(), "held-out trial "+heldOut[0].ID) {
		t.Fatalf("a manifest with a held-out baseline: %v", err)
	}
	for name, payload := range map[string]rcaAnalysisPayload{
		"chosen":  {Request: rcaAnalysisRequest{BaselineTestID: heldOut[0].RunID}},
		"rolling": {Request: rcaAnalysisRequest{BaselineTestID: "other"}, BaselineSelection: &rca.RunBaselineSelection{Rolling: []rca.BaselineRun{{TestID: "other"}, {TestID: heldOut[0].RunID}}}},
	} {
		if refuseHeldOutRuns(manifest.HeldOutRuns(), rcaPayloadRuns(payload)...) == nil {
			t.Errorf("a %s held-out baseline was read", name)
		}
	}
	if err := refuseHeldOutRuns(manifest.HeldOutRuns(), rcaPayloadRuns(rcaAnalysisPayload{Request: rcaAnalysisRequest{BaselineTestID: trials[1].RunID}})...); err != nil {
		t.Error(err)
	}
	// A field trial is none to calibrate on, and is not scored either.
	field := calibrationFieldTrial(trials[0])
	mixed := manifest
	mixed.Trials = append(slices.Clone(manifest.Trials), field)
	if got, err := rcaCalibrationTrials(mixed); err != nil || !reflect.DeepEqual(got, calibration) {
		t.Fatalf("with a field trial: %v, %d trials", err, len(got.Trials))
	}
	mixed.Trials = []rca.EvalTrial{field}
	if _, err := rcaCalibrationTrials(mixed); err == nil || !strings.Contains(err.Error(), "no corpus") {
		t.Fatalf("a corpus of field trials only: %v", err)
	}
	manifest.Trials = heldOut
	if _, err := rcaCalibrationTrials(manifest); err == nil || !strings.Contains(err.Error(), "no corpus") {
		t.Fatalf("a corpus of held-out trials only: %v", err)
	}
}

// A corpus whose trials fell nearly all to the other split chooses nothing either.
func TestRCACalibrationGapsAreOfItsOwnSplit(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	manifest := rca.EvalManifest{Schema: rca.EvalManifestSchema}
	add := func(class, split string, n int) {
		for i := 0; n > 0; i++ {
			id := fmt.Sprintf("%s-%s-%d", class, split, i)
			if rca.EvalSplit(id) != split {
				continue
			}
			trial := rca.EvalTrial{ID: id, Seed: id, RunID: "run-" + id, Class: class, Assessment: id + ".json"}
			if class != rca.HealthyClass {
				trial.FaultStart, trial.ExpectedSignature = &start, "pool_exhaustion"
			}
			manifest.Trials = append(manifest.Trials, trial)
			n--
		}
	}
	add("enough", rca.SplitCalibration, minRCACalibrationPerClass)
	add("few", rca.SplitCalibration, minRCACalibrationPerClass-1)
	add("few", rca.SplitHeldOut, rca.MinTrialsPerClass)
	add("none", rca.SplitHeldOut, rca.MinTrialsPerClass)
	add(rca.HealthyClass, rca.SplitCalibration, minRCACalibrationControls-1)
	add(rca.HealthyClass, rca.SplitHeldOut, rca.MinHealthyControls)
	own := func() []string {
		t.Helper()
		calibration, err := rcaCalibrationTrials(manifest)
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(rcaCalibrationGaps(manifest, calibration), func(gap string) bool { return !strings.Contains(gap, "calibration split") })
	}
	if got, want := own(), []string{"class few has 2 trials in the calibration split, fewer than 3", "14 healthy controls in the calibration split, fewer than 15", "class none has 0 trials in the calibration split, fewer than 3"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	manifest.Trials = nil
	add("enough", rca.SplitCalibration, minRCACalibrationPerClass)
	add(rca.HealthyClass, rca.SplitCalibration, minRCACalibrationControls)
	if got := own(); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}

func TestRCACalibrationStagesCoverTheGrid(t *testing.T) {
	stages := rcaCalibrationStages()
	var order []string
	for _, stage := range stages {
		order = append(order, stage.name)
		usual := 0
		for _, c := range stage.candidates(rca.DefaultParams) {
			if c.Params.ScoringFingerprint() == rca.DefaultParams.ScoringFingerprint() {
				usual++
			}
			weights, defaults := reflect.ValueOf(c.Params.Signatures), reflect.ValueOf(rca.DefaultParams.Signatures)
			for i := range weights.NumField() {
				if ratio := weights.Field(i).Float() / defaults.Field(i).Float(); ratio < 0.75-1e-9 || ratio > 1.25+1e-9 {
					t.Errorf("%s moves a weight to %g of its default", c.Name, ratio)
				}
			}
		}
		if n := len(stage.candidates(rca.DefaultParams)); n != 3 || usual != 1 {
			t.Errorf("%s: %d candidates, %d of them the default", stage.name, n, usual)
		}
	}
	if want := []string{"alarm_threshold", "floors", "lead_margin_minutes", "validity_headroom", "validity_pressure", "knee_ratio"}; !slices.Equal(order[:6], want) || len(order) != 6+reflect.TypeOf(rca.DefaultParams.Signatures).NumField() {
		t.Fatal(order)
	}
}

// The search is judged on invented scores: what it chooses follows from them.
func TestRCACalibrationChoosesByFalseOnsetsWithinMissedOnsets(t *testing.T) {
	rate := func(n int) *rca.Rate { r := rca.NewRate(n, 100); return &r }
	scoresOf := func(falseOnsets float64, missed, top1 int) rca.EvalScores {
		var s rca.EvalScores
		s.FalseOnsets.All = &rca.OnsetRate{PerSeriesHour: falseOnsets}
		s.MissedOnsets = rca.MissedOnsets{Symptom: rate(missed), Cause: rate(missed)}
		s.Top1 = rate(top1)
		return s
	}
	keep := func(p rca.Params) (rca.Params, error) { return p, nil }
	score := func(p rca.Params) (rca.EvalScores, error) {
		d := rca.DefaultParams
		switch {
		case p.Detect.H == 5: // More misses than are allowed.
			return scoresOf(0.1, 13, 90), nil
		case p.Detect.H == 6 && p.Detect.RelativeFloor == d.Detect.RelativeFloor && p.LeadMargin == d.LeadMargin:
			return scoresOf(0.5, 12, 80), nil
		case p.Detect.RelativeFloor == 2*d.Detect.RelativeFloor && p.LeadMargin == d.LeadMargin:
			// Within reach of the choice before it, not of the defaults.
			return scoresOf(0.2, 14, 80), nil
		case p.LeadMargin == 10*time.Minute: // Detection is the same; the answers are better.
			return scoresOf(0.5, 12, 85), nil
		case p.LeadMargin == 2*time.Minute:
			return scoresOf(0.5, 12, 80), nil
		}
		return scoresOf(1, 10, 80), nil
	}
	report, err := calibrateRCA(nil, rcaCalibrationStages()[:3], keep, score)
	if err != nil || !report.Usable {
		t.Fatalf("%v %+v", err, report)
	}
	// A corpus below its own minimums gives a comparison and no choice.
	short, err := calibrateRCA([]string{"9 of 10 classes"}, rcaCalibrationStages()[:3], keep, score)
	if err != nil {
		t.Fatal(err)
	}
	if short.Usable || len(short.Gaps) != 1 || short.Chosen.Name != "defaults" || short.Params.ScoringFingerprint() != rca.DefaultParams.ScoringFingerprint() {
		t.Fatalf("%+v", short)
	}
	for _, step := range short.Steps {
		if len(step.Candidates) != 2 || !strings.HasPrefix(step.Chosen, "none") {
			t.Fatalf("%+v", step)
		}
	}
	if got := []string{report.Steps[0].Chosen, report.Steps[1].Chosen, report.Steps[2].Chosen}; !slices.Equal(got, []string{"alarm_threshold=6", "unchanged", "lead_margin_minutes=10"}) {
		t.Fatalf("%v", got)
	}
	if report.Steps[0].Candidates[0].Refused == "" || report.Params.Detect.H != 6 || report.Params.LeadMargin != 10*time.Minute || report.Params.Detect.RelativeFloor != rca.DefaultParams.Detect.RelativeFloor {
		t.Fatalf("%+v", report)
	}
	// Nothing to judge onsets by is no reason to choose anything.
	if _, err := calibrateRCA(nil, rcaCalibrationStages(), keep, func(rca.Params) (rca.EvalScores, error) { return rca.EvalScores{}, nil }); err == nil {
		t.Fatal("calibrated on nothing")
	}
	// Nor is another alarm threshold tried without its null table.
	if _, err := calibrateRCA(nil, rcaCalibrationStages()[:1], rcaNullTables(t.TempDir()), func(rca.Params) (rca.EvalScores, error) { return scoresOf(1, 10, 80), nil }); err == nil || !strings.Contains(err.Error(), "no null table") {
		t.Fatalf("%v", err)
	}
}

// Only the alarm threshold needs a null table made for it: every other candidate is
// judged with the one there is.
func TestRCACalibrationNeedsNullTablesForTheAlarmThresholdOnly(t *testing.T) {
	prepare := rcaNullTables(t.TempDir())
	for _, stage := range rcaCalibrationStages()[1:] {
		for _, c := range stage.candidates(rca.DefaultParams) {
			if _, err := prepare(c.Params); err != nil {
				t.Errorf("%s: %v", c.Name, err)
			}
		}
	}
}

// Calibration reads a trial's archive as the controller does, from a copy of its
// database, and analyzing it with one set of parameters leaves it as it was for
// the next.
func TestRCACalibrationReadsAnArchiveAsTheControllerDoes(t *testing.T) {
	slow := func(i int) float64 {
		if i >= 200 {
			return 900 + float64(i%11)
		}
		return 100 + float64(i%7)
	}
	server, store := rcaDetectionServer(t, map[string]func(int) float64{"calibration-run": slow})
	record, _ := store.GetRunArchive("calibration-run")
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"transactions.jsonl", "interval_summaries.jsonl", "resources.jsonl"} {
		sum, err := sha256File(filepath.Join(record.ArchivePath, name))
		if err != nil {
			t.Fatal(err)
		}
		manifest.Artifacts = append(manifest.Artifacts, RunArchiveArtifact{Name: name, SHA256: sum})
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	digest, err := rcaEvidenceDigest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	stored := completedRCAAssessment(t, server, "calibration-run", map[string]any{})

	seed := "calibration-run"
	for rca.EvalSplit(seed) != rca.SplitCalibration {
		seed += "+"
	}
	trial := rca.EvalTrial{ID: "one", Seed: seed, Class: "slow", RunID: "calibration-run", FaultStart: &exemplarFixtureStart, ExpectedSignature: "pool_exhaustion", EvidenceDigest: digest, Assessment: "one.json"}
	source := store.BackendInfo().DSN
	if i := strings.IndexByte(source, '?'); i >= 0 {
		source = source[:i]
	}
	copied, copiedStore, err := openRCACalibrationStore(strings.TrimPrefix(source, "file:"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer copiedStore.Close()
	ctx := context.Background()
	evidence, err := readRCACalibrationTrial(ctx, copied, trial, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The analysis is the copy's; the evidence revision and time of reading are
	// no part of what is compared.
	content := func(a *rca.Assessment) string {
		one := *a
		one.AnalysisID, one.Revision, one.Inputs = "", 0, rca.InputDigests{}
		one.Limitations = slices.DeleteFunc(slices.Clone(one.Limitations), func(l rca.Limitation) bool { return l.Code == rca.LimitationAssessmentTrimmed })
		body, err := json.Marshal(one)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	budgeter := func() *rca.Budgeter { return rca.NewBudgeter(rca.DefaultBudget, nil, nil) }
	first := content(evidence.assess(rca.DefaultParams, budgeter()))
	if len(stored.Anomalies) == 0 || first != content(stored) {
		t.Fatalf("calibration does not see what the controller did:\n%s\n%s", first, content(stored))
	}
	for _, stage := range rcaCalibrationStages() {
		for _, c := range stage.candidates(rca.DefaultParams) {
			evidence.assess(c.Params, budgeter())
		}
	}
	if content(evidence.assess(rca.DefaultParams, budgeter())) != first {
		t.Fatal("analyzing the evidence changed it")
	}
	if scores, err := scoreRCACalibration(rca.EvalManifest{Schema: rca.EvalManifestSchema, Trials: []rca.EvalTrial{trial}}, map[string]*rcaAnalysisEvidence{"one": evidence}, rca.DefaultParams); err != nil || scores.FaultTrials != 1 {
		t.Fatalf("%v %+v", err, scores)
	}

	for name, change := range map[string]func(*rca.EvalTrial){
		"mismatch":   func(t *rca.EvalTrial) { t.EvidenceDigest = strings.Repeat("ab", 32) },
		"no pinned":  func(t *rca.EvalTrial) { t.EvidenceDigest = "" },
		"no archive": func(t *rca.EvalTrial) { t.RunID = "gone" },
	} {
		other := trial
		change(&other)
		if _, err := readRCACalibrationTrial(ctx, copied, other, nil); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(record.ArchivePath, "transactions.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRCACalibrationTrial(ctx, copied, trial, nil); err == nil || !strings.Contains(err.Error(), "tampered") {
		t.Errorf("a changed archive: %v", err)
	}
}

// Calibration goes through every stage and writes its report, over a small corpus of
// generated runs and as an operator starts it. APEXLOAD_RCA_CALIBRATION_NULL_TABLES may
// name simulated tables; the test makes some of the default's numbers otherwise,
// which say nothing true of another threshold but are asked for by the same names.
func TestRCACalibrationCompletesOnASmallCorpus(t *testing.T) {
	tables := os.Getenv(envRCACalibrationNullTables)
	if tables == "" {
		tables = t.TempDir()
		data, err := os.ReadFile(filepath.Join("..", "rca", "fdr_null.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range []float64{5, 6} {
			body := bytes.Replace(data, fmt.Appendf(nil, " h=%g ", rca.DefaultDetectParams.H), fmt.Appendf(nil, " h=%g ", h), 1)
			if err := os.WriteFile(filepath.Join(tables, fmt.Sprintf("fdr_null_h%g.json", h)), body, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	manifest := rca.EvalManifest{Schema: rca.EvalManifestSchema}
	for _, shape := range []rcafixture.Shape{rcafixture.ShapeStep, rcafixture.ShapeHealthy} {
		run := syntheticArchive(t, server, store, shape, 1, nil)
		record, _ := store.GetRunArchive(run.id)
		archived, err := loadRunArchiveManifestFromRecord(record)
		if err != nil {
			t.Fatal(err)
		}
		// Every file has its digest once a run is finished.
		archived.Artifacts = nil
		files, err := os.ReadDir(record.ArchivePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if file.Name() == filepath.Base(record.ManifestPath) {
				continue
			}
			sum, err := sha256File(filepath.Join(record.ArchivePath, file.Name()))
			if err != nil {
				t.Fatal(err)
			}
			archived.Artifacts = append(archived.Artifacts, RunArchiveArtifact{Name: file.Name(), SHA256: sum})
		}
		data, _ := json.Marshal(archived)
		if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		digest, err := rcaEvidenceDigest(archived)
		if err != nil {
			t.Fatal(err)
		}
		trial := rca.EvalTrial{ID: string(shape), Seed: string(shape), Class: string(shape), RunID: run.id, EvidenceDigest: digest, Assessment: string(shape) + ".json"}
		for rca.EvalSplit(trial.Seed) != rca.SplitCalibration {
			trial.Seed += "+"
		}
		if run.Truth.Control() {
			trial.Class = rca.HealthyClass
		} else {
			want := run.Truth.ExpectedSignatures[0]
			trial.FaultStart, trial.ExpectedSignature, trial.TargetEntity = &want.FaultStart, want.Signature, want.TargetEntity
			trial.Targets = []rca.EvalTarget{{Entity: run.Truth.Targets[0].Transaction, Role: rca.RoleSymptom}, {Entity: want.TargetEntity, Role: rca.RoleCause}}
		}
		manifest.Trials = append(manifest.Trials, trial)
	}
	// A field trial's archive is on another controller.
	field := calibrationFieldTrial(manifest.Trials[slices.IndexFunc(manifest.Trials, func(t rca.EvalTrial) bool { return t.FaultStart != nil })])
	manifest.Trials = append(manifest.Trials, field)
	corpus := t.TempDir()
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(corpus, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	db, _, _ := strings.Cut(strings.TrimPrefix(store.BackendInfo().DSN, "file:"), "?")
	out := filepath.Join(t.TempDir(), "calibration.json")
	for name, value := range map[string]string{envRCACalibration: corpus, envRCACalibrationDB: db, envRCACalibrationNullTables: tables, envRCACalibrationOut: out} {
		t.Setenv(name, value)
	}
	TestRCACalibration(t)

	var report rcaCalibrationReport
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Usable || len(report.Gaps) == 0 || report.Chosen.Name != "defaults" {
		t.Fatalf("two trials chose %s: %v", report.Chosen.Name, report.Gaps)
	}
	if len(report.Trials) != 2 || len(report.Steps) != len(rcaCalibrationStages()) {
		t.Fatalf("%v, %d stages", report.Trials, len(report.Steps))
	}
	for _, step := range report.Steps {
		if len(step.Candidates) < 2 {
			t.Errorf("%s tried %d candidates", step.Stage, len(step.Candidates))
		}
	}
}

// A missing table is said before anything is compared.
func TestRCACalibrationNamesEveryMissingNullTable(t *testing.T) {
	err := checkRCANullTables(rcaCalibrationStages(), rcaNullTables(t.TempDir()))
	if err == nil {
		t.Fatal("none is missing")
	}
	if text := err.Error(); strings.Count(text, "no null table") != 2 || !strings.Contains(text, "write fdr_null_h5.json with") || !strings.Contains(text, "write fdr_null_h6.json with") {
		t.Error(text)
	}
}
