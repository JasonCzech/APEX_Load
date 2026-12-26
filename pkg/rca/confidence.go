package rca

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"
)

// What a reader must know of the confidence words, where one claims anything.
const (
	// LimitationConfidenceUncalibrated: the words come from rules, and how often
	// each is right was never measured.
	LimitationConfidenceUncalibrated = "confidence_uncalibrated"
	// LimitationConfidenceModelStale: that was measured, of an engine that
	// scored differently, so the words come from the rules alone.
	LimitationConfidenceModelStale = "confidence_model_stale"
)

// MinWordTrials is how many held-out trials a word's precision needs to be
// stated.
const MinWordTrials = 10

// ConfidenceModel turns a hypothesis's score into the probability that it is
// right, 1/(1+e^-(Intercept+Slope*score)), and says how probable one must be for
// each confidence word. It is fitted to the evaluation corpus's calibration
// split. It only ever lowers a word the rules gave.
type ConfidenceModel struct {
	Version string `json:"version"`
	// CorpusDigest identifies the corpus it was fitted to, and
	// ScoringFingerprint what scored it (Params.ConfidenceFingerprint).
	CorpusDigest       string  `json:"corpus_digest"`
	ScoringFingerprint string  `json:"scoring_fingerprint"`
	CalibrationTrials  int     `json:"calibration_trials"`
	HeldOutTrials      int     `json:"held_out_trials"`
	Intercept          float64 `json:"intercept"`
	Slope              float64 `json:"slope"`
	// Tiers are the words the calibration trials support. High or medium is
	// never given when it has none; low needs none.
	Tiers []ConfidenceTier `json:"tiers"`
}

// ConfidenceTier is what one confidence word stands for.
type ConfidenceTier struct {
	Word               string  `json:"word"`
	MinimumProbability float64 `json:"minimum_probability"`
	// Precision is how often the word was right on the held-out split, absent
	// when fewer than MinWordTrials had it.
	Precision *Rate `json:"precision,omitempty"`
}

// confidenceModelFile holds null until a model is fitted to a corpus.
//
//go:embed confidence_model.json
var confidenceModelFile []byte

// embeddedConfidence is the engine's model, nil when it has none. A file that
// does not parse is none; TestEmbeddedConfidenceModel keeps one from shipping.
var embeddedConfidence = sync.OnceValue(func() *ConfidenceModel {
	m, _ := parseConfidenceModel(confidenceModelFile)
	return m
})

// confidenceModelDigest identifies the embedded model, "" when there is none.
func confidenceModelDigest() string {
	if embeddedConfidence() == nil {
		return ""
	}
	sum := sha256.Sum256(confidenceModelFile)
	return hex.EncodeToString(sum[:6])
}

// parseConfidenceModel reads and checks a model; null is none.
func parseConfidenceModel(data []byte) (*ConfidenceModel, error) {
	var m *ConfidenceModel
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return nil, fmt.Errorf("confidence model: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("confidence model: something follows it")
	}
	if m == nil {
		return nil, nil
	}
	switch {
	case m.Version == "" || m.CorpusDigest == "" || m.ScoringFingerprint == "":
		return nil, errors.New("confidence model: version, corpus_digest and scoring_fingerprint are required")
	case m.CalibrationTrials <= 0 || m.HeldOutTrials < 0:
		return nil, errors.New("confidence model: calibration_trials must be positive and held_out_trials not negative")
	case m.Slope <= 0:
		return nil, errors.New("confidence model: a higher score must be more probable")
	}
	least := map[string]float64{}
	for _, t := range m.Tiers {
		_, twice := least[t.Word]
		switch {
		case t.Word != ConfidenceHigh && t.Word != ConfidenceMedium && t.Word != ConfidenceLow || twice:
			return nil, fmt.Errorf("confidence model: unknown or repeated word %q", t.Word)
		case t.MinimumProbability < 0 || t.MinimumProbability > 1 || t.Word == ConfidenceLow && t.MinimumProbability != 0:
			return nil, fmt.Errorf("confidence model: %s has a minimum probability of %g", t.Word, t.MinimumProbability)
		case t.Precision != nil && (t.Precision.Total < MinWordTrials || t.Precision.Total > m.HeldOutTrials || *t.Precision != NewRate(t.Precision.Successes, t.Precision.Total)):
			return nil, fmt.Errorf("confidence model: the precision of %s is not a rate of at least %d held-out trials", t.Word, MinWordTrials)
		}
		least[t.Word] = t.MinimumProbability
	}
	high, hasHigh := least[ConfidenceHigh]
	if medium, hasMedium := least[ConfidenceMedium]; hasHigh && hasMedium && high < medium {
		return nil, errors.New("confidence model: high needs less than medium")
	}
	return m, nil
}

// probability is that of a hypothesis with a score being right, to three
// decimals, as published.
func (m *ConfidenceModel) probability(score float64) float64 {
	return math.Round(1000/(1+math.Exp(-(m.Intercept+m.Slope*score)))) / 1000
}

// word is the most a probability supports.
func (m *ConfidenceModel) word(probability float64) string {
	for _, word := range []string{ConfidenceHigh, ConfidenceMedium} {
		if slices.ContainsFunc(m.Tiers, func(t ConfidenceTier) bool { return t.Word == word && probability >= t.MinimumProbability }) {
			return word
		}
	}
	return ConfidenceLow
}

// judge states a hypothesis's probability and lowers its word to what that
// supports. It is of the score the evidence gave, before the hypothesis is
// found to follow from another. earned stays: which of two came first is not a
// question of how probable they are. The reason gives no number, for only the
// leading cause's is stated (keepLeadingProbability). A nil model changes nothing.
func (m *ConfidenceModel) judge(h *Hypothesis) {
	if m == nil {
		return
	}
	probability := m.probability(h.Score)
	h.Probability = &probability
	word := m.word(probability)
	if confidenceOrder(h.Confidence) >= confidenceOrder(word) {
		return
	}
	h.ConfidenceReasons = append(slices.Clone(h.ConfidenceReasons), fmt.Sprintf("the labelled trials do not support %s confidence for a cause that scored like this one", h.Confidence))
	// What limits it now is no longer the run's validity.
	h.Confidence, h.ConfidenceCap = word, nil
}

// keepLeadingProbability leaves a probability on the first of the ranked
// hypotheses only: the model is fitted to and checked on each trial's first, and
// those behind it are wrong far more often. Their words were lowered all the
// same, which claims no more than the rules do.
func keepLeadingProbability(ranked []Hypothesis) {
	for i := range ranked {
		if i > 0 {
			ranked[i].Probability = nil
		}
	}
}

// ConfidenceFingerprint identifies all that decides the scores a model is fitted
// to: the engine, and how an archive is read into its inputs.
func (p Params) ConfidenceFingerprint() string {
	return p.ScoringFingerprint() + "+" + ArchiveAdapterVersion
}

// inEffect is the model when it was fitted to scores like this engine's, else
// nil.
func (m *ConfidenceModel) inEffect(params Params) *ConfidenceModel {
	if m == nil || m.ScoringFingerprint != params.ConfidenceFingerprint() {
		return nil
	}
	return m
}

// unmeasuredConfidence says that no model, or a stale one, stands behind the
// words. It is only news where a word claims something: low does not.
func (m *ConfidenceModel) unmeasuredConfidence(params Params, hypotheses []Hypothesis) (Limitation, bool) {
	if m.inEffect(params) != nil || !slices.ContainsFunc(hypotheses, func(h Hypothesis) bool { return h.Confidence != ConfidenceLow }) {
		return Limitation{}, false
	}
	if m != nil {
		return Limitation{Code: LimitationConfidenceModelStale, Detail: "how often each confidence level is right was measured on an engine that scored differently, so the levels here come from rules alone"}, true
	}
	return Limitation{Code: LimitationConfidenceUncalibrated, Detail: "confidence levels come from rules about the evidence; how often each is right has not been measured"}, true
}
