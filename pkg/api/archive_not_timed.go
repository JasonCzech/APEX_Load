package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// Rows that were not timed (IOS1). An iPad step whose screen was already
// there before its command is counted and has no screen time: its row's
// duration is the time its command took. The report's response times
// (average, minimum, maximum, percentiles) leave such rows out, and with them
// every goal that judges those figures. Counts, errors and throughput keep
// them.

// observe counts tx in the stats and adds its time to the minimum, the
// maximum, sum and digest, unless it was not timed.
func (s *RunArchiveActionStats) observe(tx TransactionEvent, sum *float64, digest *archiveQuantileAccumulator) {
	s.Transactions++
	if !tx.Success {
		s.Errors++
	}
	if protocol.DeviceRowNotTimed(tx.PropertyDimensions) {
		s.NotTimed++
		if !tx.Success {
			s.NotTimedErrors++
		}
		return
	}
	*sum += tx.DurationMs
	digest.Add(tx.DurationMs)
	if s.timed() == 1 || tx.DurationMs < s.MinResponseMs {
		s.MinResponseMs = tx.DurationMs
	}
	s.MaxResponseMs = max(s.MaxResponseMs, tx.DurationMs)
}

// timed is how many rows the response times are taken over.
func (s RunArchiveActionStats) timed() int64 {
	return engine.TimedCount(s.Transactions, s.NotTimed)
}

// noResponseTime reports count rows of which none was timed. They have no
// response time: their times are zero in the record, the percentile quality
// says "unavailable", and a reader shows a gap or "Not timed".
func noResponseTime(count, notTimed int64) bool {
	return notTimed > 0 && engine.TimedCount(count, notTimed) == 0
}

// notTimedQuality is a percentile quality, or "unavailable" when the figures
// are of rows of which none was timed.
func notTimedQuality(quality string, count, notTimed int64) string {
	if noResponseTime(count, notTimed) {
		return archivePercentileQualityUnavailable
	}
	return quality
}

// noResponseTime reports an interval of which no attempt was timed.
func (r IntervalSummaryRecord) noResponseTime() bool {
	return r.NotTimed > 0 && !archivePercentileAvailable(r.PercentileQuality)
}

// noResponseTime reports a live window of which no attempt was timed.
func (live *LiveMetrics) noResponseTime() bool {
	return live != nil && live.NotTimed > 0 && !archivePercentileAvailable(live.PercentileQuality)
}

// noResponseTime reports stats of which no row was timed.
func (s RunArchiveActionStats) noResponseTime() bool {
	return noResponseTime(s.Transactions, s.NotTimed)
}

// noResponseTime reports a run of which no row was timed.
func (o RunArchiveOverview) noResponseTime() bool {
	return noResponseTime(o.Transactions, o.NotTimed)
}

// noResponseTime reports a transaction row of which no sample was timed.
func (row SLAComplianceRow) noResponseTime() bool {
	return noResponseTime(row.Volume, row.NotTimed)
}

// noResponseTime reports a breakdown row of which no record was timed.
func (row reportKPIBreakdownRow) noResponseTime() bool {
	return noResponseTime(row.Count, row.NotTimed)
}

// noResponseTime reports a trend point whose average is of no response time.
func (point ReleaseTrendPoint) noResponseTime() bool { return point.ResponseNotTimed }

// noResponseTime reports a load stage of which no attempt was timed.
func (point RunArchiveScalabilityPoint) noResponseTime() bool { return point.NotTimed }

// noResponseTime reports a transaction of which no instance was timed.
func (tx RunArchiveTransactionAnatomy) noResponseTime() bool {
	return tx.Duration.Samples == 0 && !archivePercentileAvailable(tx.Duration.PercentileQuality)
}

// responseTimed is a report row whose attempts may all be not timed.
type responseTimed interface{ noResponseTime() bool }

// reportNotTimedText stands in report text for a response time that is none.
const reportNotTimedText = "Not timed"

// reportResponseTime is a response time of the row as report text.
func reportResponseTime(of responseTimed, value float64, format func(float64) string) string {
	if of.noResponseTime() {
		return reportNotTimedText
	}
	return format(value)
}

// csvResponseTime is a response time of the row as a CSV cell, empty when it
// has none.
func csvResponseTime(of responseTimed, value float64) string {
	if of.noResponseTime() {
		return ""
	}
	return formatCSVFloat(value)
}

// chartP95 is the point's P95 as a chart draws it, a gap when no attempt was
// timed; ok is false when the interval recorded none.
func (point RunArchiveSummaryPoint) chartP95() (value float64, ok bool) {
	if point.HasP95() {
		return point.P95Ms, true
	}
	return math.NaN(), point.NotTimed > 0
}

// latencyNotTimed reports that rows were not timed and no success was: a
// latency goal then has nothing to judge, as a failure's time alone is not
// the response time of a transaction that passed.
func (s RunArchiveActionStats) latencyNotTimed() bool {
	notTimed := s.NotTimed - s.NotTimedErrors
	return notTimed > 0 && s.Transactions-s.Errors <= notTimed
}

// livePercentilesNotTimed reports that the live window's percentiles hold no
// success: every one held a step that was not timed. Generators that predate
// the count send none, and their percentiles hold the times of those steps.
func livePercentilesNotTimed(live *LiveMetrics) bool {
	if live == nil {
		return false
	}
	notTimed := live.NotTimed - live.NotTimedErrors
	return notTimed > 0 && live.TotalTx <= notTimed
}

// applyLatencyGoalNotTimed marks a run whose P95 goal had nothing to judge:
// it recorded successful transactions and timed none of them. A live check
// judges one sample at a time, so the archive settles the run. Only a run with
// a P95 goal and an Appium group is read.
func applyLatencyGoalNotTimed(root string, manifest *RunArchiveManifest) error {
	goals, groups := transactionResponseTimeSLAConfig(manifest)
	if goals == nil || goals.P95LatencyMs == nil || strings.TrimSpace(manifest.TransactionsFile) == "" {
		return nil
	}
	appium := false
	for _, group := range groups {
		appium = appium || strings.EqualFold(strings.TrimSpace(group.Protocol), "appium")
	}
	if !appium {
		return nil
	}
	file, _, err := openArchiveArtifactForRead(root, manifest.TransactionsFile)
	if err != nil {
		return fmt.Errorf("open transaction evidence for the latency goal: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	notTimed := false
	for {
		var event TransactionEvent
		if err := decoder.Decode(&event); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("decode transaction evidence for the latency goal: %w", err)
		}
		if !event.BusinessTransaction || !event.Success {
			continue
		}
		if !protocol.DeviceRowNotTimed(event.PropertyDimensions) {
			return nil
		}
		notTimed = true
	}
	manifest.LatencyGoalNotTimed = notTimed
	manifest.settleLatencyGoalNotTimed()
	return nil
}

// settleLatencyGoalNotTimed keeps a run whose P95 goal judged nothing from
// reading as evaluated, whatever a live check recorded.
func (m *RunArchiveManifest) settleLatencyGoalNotTimed() {
	if m.LatencyGoalNotTimed {
		m.SLAEvaluated = false
	}
}

// scopeNotTimedSLARow gives a view window's response-time SLA row the
// window's own sample and error counts when the whole run's row holds samples
// that were not timed, so the row still tells "not timed" from "not
// observed". Other rows are left as they are.
func scopeNotTimedSLARow(item *TransactionResponseTimeSLAResult, whole TransactionResponseTimeSLAResult, total, failed int64) {
	if dsl.TransactionSLANotTimedCount(whole.TotalCount, whole.EligibleSuccessCount, whole.ExcludedErrorCount) == 0 {
		return
	}
	item.TotalCount, item.ExcludedErrorCount = total, failed
	if item.EligibleSuccessCount == 0 && total > 0 {
		item.Status = "not_evaluated"
	}
}

// responseTimeSLAOnlyNotTimed reports a response-time SLA row whose target
// was not evaluated because none of its successes was timed.
func responseTimeSLAOnlyNotTimed(row TransactionResponseTimeSLAResult) bool {
	return row.Status == "not_evaluated" && dsl.TransactionSLAOnlyNotTimed(row.TotalCount, row.EligibleSuccessCount, row.ExcludedErrorCount)
}

// responseTimeSLAStatusText is a response-time SLA row's status, with the
// reason when its target was not evaluated because nothing was timed.
func responseTimeSLAStatusText(row TransactionResponseTimeSLAResult) string {
	if responseTimeSLAOnlyNotTimed(row) {
		return row.Status + ": " + dsl.TransactionSLANotTimedReason
	}
	return row.Status
}

// reportNotTimedConcerns names the targets a report could not judge because
// no success was timed: transactions under the P95 goal, and response-time
// SLA rows.
func reportNotTimedConcerns(rollup RunArchiveSLARollup, results []TransactionResponseTimeSLAResult) []string {
	var concerns []string
	if rollup.NotTimed > 0 {
		concerns = append(concerns, fmt.Sprintf("%s not timed for the P95 goal (%s)",
			reportCountNoun(rollup.NotTimed, "transaction was", "transactions were"), dsl.TransactionSLANotTimedReason))
	}
	var names []string
	for _, result := range results {
		if responseTimeSLAOnlyNotTimed(result) {
			names = append(names, firstNonEmpty(result.Transaction, "All transactions"))
		}
	}
	if len(names) > 0 {
		shown := strings.Join(names[:min(len(names), maxNotTimedConcernNames)], ", ")
		if more := len(names) - maxNotTimedConcernNames; more > 0 {
			shown += fmt.Sprintf(" and %d more", more)
		}
		concerns = append(concerns, fmt.Sprintf("the response-time SLA of %s was not evaluated: %s", shown, dsl.TransactionSLANotTimedReason))
	}
	return concerns
}

// maxNotTimedConcernNames bounds the transactions a concern names.
const maxNotTimedConcernNames = 5
