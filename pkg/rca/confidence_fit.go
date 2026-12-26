package rca

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// What the calibration trials must show before a word may be given, beside its
// target: the least the lower end of the Wilson 95% interval may be, of how often
// what is at least as probable was right.
const (
	TierHighLow   = 0.75
	TierMediumLow = 0.45
)

// ConfidenceRidge is the penalty on the squared slope, of scores in standard
// deviations from their mean. Without one, trials that a score divides perfectly
// would have an infinite slope. It is that of a slope thought to be about one
// before any trial is seen, so it matters little beside a few hundred trials.
const ConfidenceRidge = 1.0

// ConfidenceFit is a model fitted to a corpus, with what it was judged by.
type ConfidenceFit struct {
	Model ConfidenceModel `json:"model"`
	// Tiers are what the calibration trials show for high and medium, a word they
	// do not support included.
	Tiers []FittedTier `json:"tiers"`
	// Calibration is of the trials the model was fitted to, so it flatters it.
	// HeldOut is of the others, with the words the model leaves them.
	Calibration Reliability `json:"calibration"`
	HeldOut     Reliability `json:"held_out"`
}

// FittedTier is what the calibration trials show for one word. MinimumProbability
// and Precision are absent when no probability meets both targets.
type FittedTier struct {
	Word               string   `json:"word"`
	Target             float64  `json:"target"`
	LowTarget          float64  `json:"low_target"`
	MinimumProbability *float64 `json:"minimum_probability,omitempty"`
	Precision          *Rate    `json:"precision,omitempty"`
}

// FitConfidenceModel fits a model to the calibration trials' first hypotheses and
// takes each word's precision from the held-out ones. Only controlled trials
// count. The corpus must meet its minimums, and each assessment must be whole, of
// this build's engine, and have the words the rules gave.
func FitConfidenceModel(version string, manifest EvalManifest, assessments map[string]Assessment) (ConfidenceFit, error) {
	if strings.TrimSpace(version) == "" {
		return ConfidenceFit{}, errors.New("the model needs a version")
	}
	for _, split := range []string{SplitCalibration, SplitHeldOut} {
		scores, err := ScoreEvaluation(manifest, assessments, split)
		if err != nil {
			return ConfidenceFit{}, err
		}
		if !scores.CorpusReady {
			return ConfidenceFit{}, fmt.Errorf("the corpus is not ready to fit a model to: %s", strings.Join(scores.Gaps[:len(scores.Gaps)-len(scores.unmeasured())], "; "))
		}
	}
	engine := EngineVersion() + "+" + ArchiveAdapterVersion
	concluded := map[string][]Hypothesis{}
	// A field trial's run may be on a controller nobody can replay it with.
	controlled := slices.DeleteFunc(manifest.TrialsIn(SplitAll), func(t EvalTrial) bool { return t.origin() != OriginControlled })
	for _, t := range controlled {
		a := assessments[t.ID]
		switch {
		case a.Inputs.Engine != engine:
			return ConfidenceFit{}, fmt.Errorf("trial %s: its assessment is of engine %s, and this build's is %s: replay it", t.ID, a.Inputs.Engine, engine)
		case a.ConfidenceModel != nil:
			return ConfidenceFit{}, fmt.Errorf("trial %s: confidence model %s already lowered its words: replay it on a build without one", t.ID, a.ConfidenceModel.Version)
		}
		concluded[t.ID] = a.Hypotheses
	}
	digest, err := jsonDigest(struct {
		Trials     []EvalTrial
		Hypotheses map[string][]Hypothesis
	}{controlled, concluded})
	if err != nil {
		return ConfidenceFit{}, err
	}
	calibration, unlabelled := believedFirst(manifest, assessments, SplitCalibration, nil)
	scores, right := make([]float64, len(calibration)), make([]bool, len(calibration))
	for i, t := range calibration {
		scores[i], right[i] = t.hypothesis.Score, t.correct
	}
	intercept, slope, err := fitLogistic(scores, right, ConfidenceRidge)
	if err != nil {
		return ConfidenceFit{}, err
	}
	fit := ConfidenceFit{Model: ConfidenceModel{Version: version, CorpusDigest: "sha256:" + digest, ScoringFingerprint: DefaultParams.ConfidenceFingerprint(), CalibrationTrials: len(calibration), Intercept: round6(intercept), Slope: round6(slope)}}
	m := &fit.Model
	for i := range calibration {
		p := m.probability(calibration[i].hypothesis.Score)
		calibration[i].hypothesis.Probability = &p
	}
	for _, tier := range []FittedTier{{Word: ConfidenceHigh, Target: TargetHighPrecision, LowTarget: TierHighLow}, {Word: ConfidenceMedium, Target: TargetMediumPrecision, LowTarget: TierMediumLow}} {
		tier.fit(calibration)
		fit.Tiers = append(fit.Tiers, tier)
		if tier.MinimumProbability != nil {
			m.Tiers = append(m.Tiers, ConfidenceTier{Word: tier.Word, MinimumProbability: *tier.MinimumProbability})
		}
	}
	m.Tiers = append(m.Tiers, ConfidenceTier{Word: ConfidenceLow})
	for i := range calibration {
		m.judge(&calibration[i].hypothesis)
	}
	fit.Calibration = reliabilityOf(calibration, nil, unlabelled)

	heldOut, unlabelled := believedFirst(manifest, assessments, SplitHeldOut, m)
	m.HeldOutTrials = len(heldOut)
	fit.HeldOut = reliabilityOf(heldOut, nil, unlabelled)
	for i := range m.Tiers {
		at := slices.IndexFunc(fit.HeldOut.Words, func(w WordPrecision) bool { return w.Word == m.Tiers[i].Word })
		m.Tiers[i].Precision = fit.HeldOut.Words[at].Precision
	}
	// What the engine would refuse to load is no result.
	body, err := json.Marshal(m)
	if err != nil {
		return ConfidenceFit{}, err
	}
	if _, err := parseConfidenceModel(body); err != nil {
		return ConfidenceFit{}, err
	}
	return fit, nil
}

// believedFirst are the first hypotheses of a split's controlled trials whose
// label says whether they are right, and how many have one whose label does not.
// They are the ones ranked first, after a model lowered the words when there is one
// (reranked).
func believedFirst(manifest EvalManifest, assessments map[string]Assessment, split string, model *ConfidenceModel) (firsts []believed, unlabelled int) {
	for _, t := range manifest.TrialsIn(split) {
		j := judgeTrial(t, assessments[t.ID])
		if t.origin() != OriginControlled || len(j.ranked) == 0 {
			continue
		}
		if !t.saysWhatIsRight() {
			unlabelled++
			continue
		}
		first := model.reranked(j.ranked, j.a.Graph)[0]
		firsts = append(firsts, believed{first, j.expects(first)})
	}
	return firsts, unlabelled
}

// reranked are ranked hypotheses with the words the model leaves them, in the order
// an analysis gives those: the surer first, but a cause above the dependency it is
// behind and what follows from another after it. A nil model changes nothing.
func (m *ConfidenceModel) reranked(ranked []Hypothesis, graph Graph) []Hypothesis {
	if m == nil {
		return ranked
	}
	out := slices.Clone(ranked)
	for i := range out {
		m.judge(&out[i])
	}
	slices.SortStableFunc(out, func(a, b Hypothesis) int { return confidenceOrder(a.Confidence) - confidenceOrder(b.Confidence) })
	if placed := rankConsequences(rankDeeperFirst(out, newGraphWalker(graph))); len(placed) > 0 {
		return placed
	}
	return out // each follows from one that is not listed
}

// fit finds the lowest probability from which up the trials meet the targets. It is
// no lower than the target itself: trials that are nearly always right would else
// carry ones that are hardly ever, and both would be called high.
func (t *FittedTier) fit(trials []believed) {
	ordered := slices.Clone(trials)
	slices.SortStableFunc(ordered, func(a, b believed) int {
		switch pa, pb := *a.hypothesis.Probability, *b.hypothesis.Probability; {
		case pa > pb:
			return -1
		case pa < pb:
			return 1
		}
		return 0
	})
	right := 0
	for i, trial := range ordered {
		if trial.correct {
			right++
		}
		p := *trial.hypothesis.Probability
		if p < t.Target {
			return
		}
		if i+1 < len(ordered) && *ordered[i+1].hypothesis.Probability == p {
			continue
		}
		if rate := NewRate(right, i+1); rate.Value >= t.Target && rate.Low >= t.LowTarget {
			t.MinimumProbability, t.Precision = &p, &rate
		}
	}
}

// fitLogistic fits 1/(1+e^-(intercept+slope*score)) to whether each was right, by
// Newton's method on the log-likelihood less ridge/2 times the squared slope of
// the standardized scores. The intercept is not penalized.
func fitLogistic(scores []float64, right []bool, ridge float64) (intercept, slope float64, err error) {
	n := float64(len(scores))
	correct, mean := 0, 0.0
	for i, s := range scores {
		if math.IsNaN(s) || math.IsInf(s, 0) {
			return 0, 0, errors.New("a score is not a number")
		}
		mean += s / n
		if right[i] {
			correct++
		}
	}
	if correct == 0 || correct == len(scores) {
		return 0, 0, fmt.Errorf("%d of %d calibration trials' first hypotheses were right: a model needs both right and wrong ones", correct, len(scores))
	}
	spread := 0.0
	for _, s := range scores {
		spread += (s - mean) * (s - mean) / n
	}
	if spread = math.Sqrt(spread); spread < 1e-9 {
		return 0, 0, errors.New("every calibration trial's first hypothesis has the same score, which tells nothing apart")
	}
	loss := func(a, b float64) float64 {
		sum := ridge / 2 * b * b
		for i, s := range scores {
			z := a + b*(s-mean)/spread
			if right[i] {
				z = -z
			}
			// log(1+e^z), without overflow.
			sum += math.Max(z, 0) + math.Log1p(math.Exp(-math.Abs(z)))
		}
		return sum
	}
	a, b := math.Log(float64(correct)/(n-float64(correct))), 0.0
	at := loss(a, b)
	for range 100 {
		ga, gb, haa, hab, hbb := 0.0, ridge*b, 0.0, 0.0, ridge
		for i, s := range scores {
			x := (s - mean) / spread
			p := 1 / (1 + math.Exp(-(a + b*x)))
			off := p
			if right[i] {
				off--
			}
			w := p * (1 - p)
			ga, gb = ga+off, gb+off*x
			haa, hab, hbb = haa+w, hab+w*x, hbb+w*x*x
		}
		det := haa*hbb - hab*hab
		if math.Abs(ga)+math.Abs(gb) < 1e-9*n || det <= 0 {
			break
		}
		da, db := (hbb*ga-hab*gb)/det, (haa*gb-hab*ga)/det
		step := 1.0
		next := loss(a-da, b-db)
		for ; next > at && step > 1e-6; next = loss(a-step*da, b-step*db) {
			step /= 2
		}
		if next >= at {
			break
		}
		a, b, at = a-step*da, b-step*db, next
	}
	if b <= 0 {
		return 0, 0, errors.New("a higher score was not right more often in the calibration trials, so no model of the score is of use")
	}
	return a - b*mean/spread, b / spread, nil
}
