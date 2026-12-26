package rca

import (
	"math"
	"slices"
	"sort"
)

// ReliabilityBins is how many bins the trials are divided into.
const ReliabilityBins = 5

// What the bins of a Reliability are ordered by.
const (
	ReliabilityByProbability = "probability"
	ReliabilityByScore       = "score"
)

// Whether enough trials had a word to state its precision.
const (
	PrecisionMeasured    = "measured"
	PrecisionNotMeasured = "not_measured"
)

// Reliability says how far the first hypothesis of a trial can be believed. Only
// the first counts, so that one trial is one observation. It is right when the
// trial expects it, as a root or a consequence.
type Reliability struct {
	// Trials are those with a hypothesis whose label says whether it is right.
	Trials int `json:"trials"`
	// Unlabelled are those with a hypothesis whose label does not: they expect
	// only a validity verdict, or some supported outcome.
	Unlabelled int `json:"unlabelled"`
	// Basis is probability when every one of the hypotheses states one, else
	// score. A score is no probability: its bins only show whether a higher one
	// is right more often.
	Basis string `json:"basis"`
	// BrierScore is the mean squared distance between the probability and what
	// was true (1 or 0), and CalibrationError the mean distance between the
	// bins' probability and share right, weighted by their trials. Both are 0
	// at best, and absent when Basis is score.
	BrierScore       *float64         `json:"brier_score,omitempty"`
	CalibrationError *float64         `json:"calibration_error,omitempty"`
	Bins             []ReliabilityBin `json:"bins"`
	// Words are the precision of high, medium and low, in that order.
	Words []WordPrecision `json:"words"`
	// WordsOrdered says whether no word was right more often than a stronger
	// one, of those measured; absent with fewer than two.
	WordsOrdered *bool `json:"words_ordered,omitempty"`
}

// How often a word should be right, to begin with.
const (
	TargetHighPrecision   = 0.90
	TargetMediumPrecision = 0.60
)

// ReliabilityBin is a run of trials next to each other by Basis, about as many
// as in every other bin: equal values are never divided.
type ReliabilityBin struct {
	Low     float64 `json:"low"`
	High    float64 `json:"high"`
	Mean    float64 `json:"mean"`
	Correct Rate    `json:"correct"`
}

// WordPrecision is how often a confidence word was right. Precision is absent,
// and Status not_measured, below MinWordTrials.
type WordPrecision struct {
	Word      string `json:"word"`
	Trials    int    `json:"trials"`
	Correct   int    `json:"correct"`
	Status    string `json:"status"`
	Precision *Rate  `json:"precision,omitempty"`
	// Target is the least Precision should be, absent for low, and TargetMet
	// whether it is, absent when it was not measured.
	Target    float64 `json:"target,omitempty"`
	TargetMet *bool   `json:"target_met,omitempty"`
	// Listed counts every hypothesis with the word, whatever its rank, and
	// Matching those that match any label. Those of one trial are not
	// independent, so MatchingShare has no interval; it is absent when Listed
	// is 0.
	Listed        int      `json:"listed"`
	Matching      int      `json:"matching"`
	MatchingShare *float64 `json:"matching_share,omitempty"`
}

// believed is a trial's hypothesis and whether it was right.
type believed struct {
	hypothesis Hypothesis
	correct    bool
}

// saysWhatIsRight reports whether a trial's label decides if a hypothesis is
// right: it names signatures, or expects no hypothesis at all.
func (t EvalTrial) saysWhatIsRight() bool {
	return t.Class == HealthyClass || len(t.expected(EvalRoleRoot)) > 0 ||
		t.ExpectedOutcome == OutcomeInsufficientEvidence || t.ExpectedOutcome == OutcomeNoSupportedHypothesis
}

// reliabilityOf measures the first hypotheses of trials, and counts all of those
// listed.
func reliabilityOf(trials, listed []believed, unlabelled int) Reliability {
	r := Reliability{Trials: len(trials), Unlabelled: unlabelled, Basis: ReliabilityByScore, Bins: []ReliabilityBin{}, Words: []WordPrecision{}}
	var stronger *Rate
	for _, word := range []string{ConfidenceHigh, ConfidenceMedium, ConfidenceLow} {
		p := WordPrecision{Word: word, Status: PrecisionNotMeasured}
		for _, t := range trials {
			if t.hypothesis.Confidence == word {
				p.Trials++
				if t.correct {
					p.Correct++
				}
			}
		}
		for _, t := range listed {
			if t.hypothesis.Confidence == word {
				p.Listed++
				if t.correct {
					p.Matching++
				}
			}
		}
		if p.Listed > 0 {
			share := round6(float64(p.Matching) / float64(p.Listed))
			p.MatchingShare = &share
		}
		p.Target = map[string]float64{ConfidenceHigh: TargetHighPrecision, ConfidenceMedium: TargetMediumPrecision}[word]
		if p.Trials >= MinWordTrials {
			rate := NewRate(p.Correct, p.Trials)
			p.Status, p.Precision = PrecisionMeasured, &rate
			if p.Target > 0 {
				met := rate.Value >= p.Target
				p.TargetMet = &met
			}
			if stronger != nil {
				ordered := (r.WordsOrdered == nil || *r.WordsOrdered) && stronger.Value >= rate.Value
				r.WordsOrdered = &ordered
			}
			stronger = p.Precision
		}
		r.Words = append(r.Words, p)
	}
	if len(trials) == 0 {
		return r
	}
	value := func(t believed) float64 { return t.hypothesis.Score }
	if !slices.ContainsFunc(trials, func(t believed) bool { return t.hypothesis.Probability == nil }) {
		r.Basis = ReliabilityByProbability
		value = func(t believed) float64 { return *t.hypothesis.Probability }
	}
	ordered := slices.Clone(trials)
	sort.SliceStable(ordered, func(i, j int) bool { return value(ordered[i]) < value(ordered[j]) })
	var squares, apart float64
	from := 0
	for bin := 1; bin <= ReliabilityBins; bin++ {
		to := int(math.Round(float64(bin*len(ordered)) / ReliabilityBins))
		for to > 0 && to < len(ordered) && value(ordered[to]) == value(ordered[to-1]) {
			to++
		}
		if to <= from {
			continue
		}
		var sum float64
		correct := 0
		for _, t := range ordered[from:to] {
			truth := 0.0
			if t.correct {
				truth = 1
				correct++
			}
			sum += value(t)
			squares += (value(t) - truth) * (value(t) - truth)
		}
		n := float64(to - from)
		apart += math.Abs(sum - float64(correct))
		r.Bins = append(r.Bins, ReliabilityBin{Low: value(ordered[from]), High: value(ordered[to-1]), Mean: round6(sum / n), Correct: NewRate(correct, to-from)})
		from = to
	}
	if r.Basis == ReliabilityByProbability {
		brier, calibration := round6(squares/float64(len(ordered))), round6(apart/float64(len(ordered)))
		r.BrierScore, r.CalibrationError = &brier, &calibration
	}
	return r
}
