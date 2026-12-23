package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// Rows that were not timed (IOS1). An iPad step whose screen was already
// there before its command is counted and has no screen time: its row's
// duration is the time its command took. The report's response times
// (average, minimum, maximum, percentiles) leave such rows out, and with them
// every goal that judges those figures. Counts, errors and throughput keep
// them.

// observe counts tx in the stats and, when it belongs there, its time in the
// minimum, the maximum, sum and digest. A row that was not timed gives its
// time only while no other row has: a name with none timed still shows how
// long its command took, and the first timed row discards those times.
func (s *RunArchiveActionStats) observe(tx TransactionEvent, sum *float64, digest *archiveQuantileAccumulator) {
	onlyNotTimed := s.NotTimed == s.Transactions
	first := s.Transactions == 0
	s.Transactions++
	if !tx.Success {
		s.Errors++
	}
	if protocol.DeviceRowNotTimed(tx.PropertyDimensions) {
		s.NotTimed++
		if !tx.Success {
			s.NotTimedErrors++
		}
		if !onlyNotTimed {
			return
		}
	} else if onlyNotTimed && !first {
		s.discardTimes(sum, digest)
		first = true
	}
	*sum += tx.DurationMs
	digest.Add(tx.DurationMs)
	if first || tx.DurationMs < s.MinResponseMs {
		s.MinResponseMs = tx.DurationMs
	}
	if tx.DurationMs > s.MaxResponseMs {
		s.MaxResponseMs = tx.DurationMs
	}
}

func (s *RunArchiveActionStats) discardTimes(sum *float64, digest *archiveQuantileAccumulator) {
	s.MinResponseMs, s.MaxResponseMs, *sum = 0, 0, 0
	digest.reset()
}

// responseTimes is how many rows the response times are taken over.
func (s RunArchiveActionStats) responseTimes() int64 {
	if timed := s.Transactions - s.NotTimed; timed > 0 {
		return timed
	}
	return s.Transactions
}

// latencyNotTimed reports that rows were not timed and no success was: a
// latency goal then has nothing to judge, as a failure's time alone is not
// the response time of a transaction that passed.
func (s RunArchiveActionStats) latencyNotTimed() bool {
	notTimed := s.NotTimed - s.NotTimedErrors
	return notTimed > 0 && s.Transactions-s.Errors <= notTimed
}

// reset empties the accumulator and returns its exact samples to the budget.
func (acc *archiveQuantileAccumulator) reset() {
	if acc == nil {
		return
	}
	if acc.gate {
		acc.budget.release(int64(max(len(acc.exact)-acc.ordinaryExactLimit(), 0)) * archiveGateExactSampleBytes)
	}
	acc.exact, acc.sketch = nil, nil
}

// livePercentilesNotTimed reports that the live window's percentiles hold no
// success: every one held a step that was not timed. A controller that merges
// its generators' histograms does not know, and leaves NotTimed zero.
func livePercentilesNotTimed(live *LiveMetrics) bool {
	if live == nil {
		return false
	}
	notTimed := live.NotTimed - live.NotTimedErrors
	return notTimed > 0 && live.TotalTx <= notTimed
}

// applyLatencyGoalNotTimed marks a run whose P95 goal had nothing to judge:
// it recorded successful transactions and timed none of them. Live checks of
// a run on generators cannot see that, so the archive settles it. Only a run
// with a P95 goal and an Appium group is read.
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
