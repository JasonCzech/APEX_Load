// Package runcontract contains shared client/server contracts without controller runtime dependencies.
package runcontract

import (
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
)

type TransactionSLARuleResult struct {
	Rule         TransactionSLARule `json:"rule"`
	Status       string             `json:"status"`
	Observed     *float64           `json:"observed,omitempty"`
	MatchedCount int64              `json:"matched_count"`
	Message      string             `json:"message"`
	// PercentileQuality is "approximate" when a percentile rule's observed
	// value came from the duration sketch, within 0.5% of the value at its
	// rank, and empty when it used every matching observation.
	PercentileQuality string `json:"percentile_quality,omitempty"`
}

type TransactionResponseTimeSLAResult struct {
	Group                string  `json:"group"`
	Transaction          string  `json:"transaction"`
	ThresholdMs          float64 `json:"threshold_ms"`
	ThresholdSource      string  `json:"threshold_source,omitempty"`
	TotalCount           int64   `json:"total_count"`
	EligibleSuccessCount int64   `json:"eligible_success_count"`
	ExcludedErrorCount   int64   `json:"excluded_error_count"`
	MissedCount          int64   `json:"missed_count"`
	MissedPct            float64 `json:"missed_pct"`
	MetPct               float64 `json:"met_pct"`
	RequiredMetPct       float64 `json:"required_met_pct"`
	RequiredMetPctSource string  `json:"required_met_pct_source,omitempty"`
	Status               string  `json:"status"`
}

// MetricSLAProvisional describes a provisional metric SLA evaluation of an
// active run.
type MetricSLAProvisional struct {
	// EvaluatedThrough is how far the results can be relied on: the earliest
	// evidence watermark among the evidence streams they were judged on
	// (route latency probes, and each monitor source that supplied a
	// series). It never moves backwards between answers while one
	// controller keeps evaluating the run: when a source that was held back
	// rejoins with an older watermark, the earlier value stands (each series
	// is still judged only up to its own source's watermark). A restart, or
	// another replica, may answer with an earlier value. Absent when no
	// evidence has been judged yet.
	EvaluatedThrough *time.Time `json:"evaluated_through,omitempty"`
	// EvidenceFrom is set with PartialWindow: the timestamp of the oldest
	// interval row the store still retains for the run.
	EvidenceFrom *time.Time `json:"evidence_from,omitempty"`
	// PartialWindow is true when the store has trimmed the run's oldest
	// interval rows and the retained ones start more than one coverage bucket
	// after the run's start, so route latency results cover only the time
	// since EvidenceFrom.
	PartialWindow bool `json:"partial_window"`
	// Complete is false when this evaluation stopped at a work budget, is
	// still catching up on evidence already collected, or could not read
	// some evidence (including the run's monitor jobs); the affected SLAs are
	// reported not evaluated and the next request continues. A provider
	// source set aside does not make it false: one over the provisional
	// point budget (including one holding far more points than the budget in
	// any metric) or out of time on three consecutive refreshes. Its SLAs
	// are not evaluated until the run ends. SLAs held while route latency
	// probe spacing is being learned are not evaluated with Complete still
	// true.
	Complete   bool      `json:"complete"`
	ComputedAt time.Time `json:"computed_at"`
}

type SLABreachReport struct {
	TestID                            string                             `json:"test_id"`
	Status                            string                             `json:"status"`
	SLAEvaluated                      bool                               `json:"sla_evaluated"`
	SLABreached                       bool                               `json:"sla_breached"`
	Details                           []string                           `json:"details,omitempty"`
	TransactionRuleResults            []TransactionSLARuleResult         `json:"transaction_rule_results,omitempty"`
	TransactionResponseTimeSLAResults []TransactionResponseTimeSLAResult `json:"transaction_response_time_sla_results,omitempty"`
	// MetricSLAs is the run's metric SLA set: the frozen set once the run has
	// started (MetricSLAsFrozen), otherwise a preview resolved from current
	// settings. MetricSLAResults are the run-end results of a finished run.
	MetricSLAs       []analysis.ResolvedMetricSLA `json:"metric_slas,omitempty"`
	MetricSLAsFrozen bool                         `json:"metric_slas_frozen,omitempty"`
	MetricSLAResults []analysis.MetricSLAResult   `json:"metric_sla_results,omitempty"`
	// MetricSLAProvisional is present only while the run is active: the
	// MetricSLAResults beside it are then judged on the evidence collected so
	// far and are not the run's verdict.
	MetricSLAProvisional *MetricSLAProvisional `json:"metric_sla_provisional,omitempty"`
	// SLAIncomplete is set on a finished run whose acceptance evidence was
	// incomplete (for example a fail-severity metric SLA that could not be
	// judged): the report calls it Inconclusive and CI monitoring_incomplete.
	SLAIncomplete bool `json:"sla_incomplete,omitempty"`
	// DeviceNotes say which of a finished run's device sessions were
	// simulators or not confirmed to be real devices.
	DeviceNotes []string `json:"device_notes,omitempty"`
}
