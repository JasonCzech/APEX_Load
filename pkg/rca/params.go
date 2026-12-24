package rca

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Params are the values an analysis is tuned by. Only calibration analyzes with
// others than DefaultParams, to compare them; adopting one changes the default
// and the version that names it.
//
// The evidence is read before the analysis, with the defaults: how rows are
// pooled into buckets and which loads are one level follow
// DefaultDetectParams, so a candidate may not move ConfirmBuckets,
// MaxGapBuckets, LevelTolerance or the baseline's bucket counts.
type Params struct {
	Detect     DetectParams       `json:"detect"`
	Validity   ValidityRules      `json:"validity"`
	Signatures signatures.Weights `json:"signature_weights"`
	// LeadMargin is how long before a symptom's onset a cause may begin.
	LeadMargin time.Duration `json:"lead_margin_ns"`
	// KneeSlopeRatio is how many times as fast what worsens with load must do
	// so past a knee.
	KneeSlopeRatio float64 `json:"knee_slope_ratio"`

	// null is the null table for Detect, nil for the embedded one, and
	// nullDigest identifies it.
	null       *nullTable
	nullDigest string
}

// DefaultParams are the engine's.
var DefaultParams = Params{Detect: DefaultDetectParams, Validity: DefaultValidityRules, Signatures: signatures.DefaultWeights, LeadMargin: LeadMargin, KneeSlopeRatio: KneeSlopeRatio}

// WithNullTable gives parameters a null table simulated with them. Without one,
// other alarm values than the default's have no known chance, and nothing is set
// aside as chance (LimitationFDRNotApplied).
func (p Params) WithNullTable(data []byte) (Params, error) {
	var table nullTable
	if err := json.Unmarshal(data, &table); err != nil {
		return p, fmt.Errorf("null table: %w", err)
	}
	if table.stale(p.Detect) {
		return p, errors.New("null table: it was simulated with other detection parameters, or is not whole")
	}
	sum := sha256.Sum256(data)
	p.null, p.nullDigest = &table, hex.EncodeToString(sum[:6])
	return p, nil
}

// ChanceKnown reports whether a null table is of these parameters.
func (p Params) ChanceKnown() bool { return !p.nullTable().stale(p.Detect) }

func (p Params) nullTable() *nullTable {
	if p.null != nil {
		return p.null
	}
	return nullScores()
}

func (p Params) nullTableDigest() string {
	if p.null != nil {
		return p.nullDigest
	}
	return nullTableDigest()
}
