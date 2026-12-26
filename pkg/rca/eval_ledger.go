package rca

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// EvalLedgerSchema versions the held-out ledger.
const EvalLedgerSchema = "apexload.rca_eval_ledger.v1"

// EvalLedger lists each time the held-out trials were scored. They stay a fair
// test only while nobody tunes by them, so an engine version is judged by them
// once: a second result for it is refused.
type EvalLedger struct {
	Schema      string              `json:"schema"`
	Evaluations []HeldOutEvaluation `json:"evaluations"`
}

// HeldOutEvaluation is one scoring of the held-out trials.
type HeldOutEvaluation struct {
	Engine      string    `json:"engine"`
	EvaluatedAt time.Time `json:"evaluated_at"`
	Trials      int       `json:"trials"`
	// TrialsSHA256 identifies the controlled held-out trials and their labels, and
	// AssessmentsSHA256 what the engine concluded about them. Bars are how that
	// was scored then: scoring it otherwise later is no other result.
	TrialsSHA256      string      `json:"trials_sha256"`
	AssessmentsSHA256 string      `json:"assessments_sha256"`
	Bars              []BarResult `json:"bars"`
}

// ControlledHeldOut are the held-out trials that an engine is judged by. Field
// trials count toward no bar and come later, so they are not among them.
func (m EvalManifest) ControlledHeldOut() []EvalTrial {
	return slices.DeleteFunc(m.TrialsIn(SplitHeldOut), func(t EvalTrial) bool { return t.origin() != OriginControlled })
}

// NewHeldOutEvaluation is the ledger's entry for the controlled held-out trials'
// assessments and their scores.
func NewHeldOutEvaluation(manifest EvalManifest, assessments map[string]Assessment, scores EvalScores, at time.Time) (HeldOutEvaluation, error) {
	trials := manifest.ControlledHeldOut()
	switch {
	case scores.Split != SplitHeldOut:
		return HeldOutEvaluation{}, errors.New("only held-out scores are logged")
	case len(trials) == 0:
		return HeldOutEvaluation{}, errors.New("no corpus: the manifest has no held-out trials")
	case len(scores.Engines) != 1 || scores.Engines[0] == "":
		return HeldOutEvaluation{}, fmt.Errorf("the held-out assessments must come from one engine version, not %d: %s", len(scores.Engines), strings.Join(scores.Engines, ", "))
	}
	concluded := make(map[string]Assessment, len(trials))
	for _, t := range trials {
		a, ok := assessments[t.ID]
		if !ok {
			return HeldOutEvaluation{}, fmt.Errorf("trial %s has no assessment", t.ID)
		}
		// Another analysis of the same evidence differs in its name only.
		a.AnalysisID, a.Revision, a.Inputs = "", 0, InputDigests{Engine: a.Inputs.Engine}
		concluded[t.ID] = a
	}
	e := HeldOutEvaluation{Engine: scores.Engines[0], EvaluatedAt: at.UTC().Truncate(time.Second), Trials: len(trials), Bars: scores.Bars}
	var err error
	if e.TrialsSHA256, err = jsonDigest(trials); err != nil {
		return HeldOutEvaluation{}, err
	}
	e.AssessmentsSHA256, err = jsonDigest(concluded)
	return e, err
}

func jsonDigest(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Find returns the evaluation of an engine version, or nil.
func (l EvalLedger) Find(engine string) *HeldOutEvaluation {
	if i := slices.IndexFunc(l.Evaluations, func(e HeldOutEvaluation) bool { return e.Engine == engine }); i >= 0 {
		return &l.Evaluations[i]
	}
	return nil
}

// Record adds an evaluation, and reports whether it did: the same result again
// adds nothing, and another one of the same engine version is an error.
func (l *EvalLedger) Record(e HeldOutEvaluation) (bool, error) {
	if prior := l.Find(e.Engine); prior != nil {
		if prior.TrialsSHA256 == e.TrialsSHA256 && prior.AssessmentsSHA256 == e.AssessmentsSHA256 {
			return false, nil
		}
		return false, fmt.Errorf("engine %s was judged on the held-out trials on %s, with other assessments or other trials; an engine version is judged by them once", e.Engine, prior.EvaluatedAt.Format(time.DateOnly))
	}
	l.Schema = EvalLedgerSchema
	l.Evaluations = append(l.Evaluations, e)
	return true, nil
}

// Validate checks a ledger.
func (l EvalLedger) Validate() error {
	if l.Schema != EvalLedgerSchema {
		return fmt.Errorf("ledger schema must be %s", EvalLedgerSchema)
	}
	engines := map[string]bool{}
	for _, e := range l.Evaluations {
		if e.Engine == "" || engines[e.Engine] {
			return fmt.Errorf("evaluation of %q: missing or duplicate engine version", e.Engine)
		}
		engines[e.Engine] = true
		if e.EvaluatedAt.IsZero() || e.Trials < 1 || len(e.Bars) == 0 {
			return fmt.Errorf("evaluation of %s: its time, trials and bars are required", e.Engine)
		}
		for _, digest := range []string{e.TrialsSHA256, e.AssessmentsSHA256} {
			if raw, err := hex.DecodeString(digest); err != nil || len(raw) != sha256.Size {
				return fmt.Errorf("evaluation of %s: %q is not a SHA-256", e.Engine, digest)
			}
		}
	}
	return nil
}
