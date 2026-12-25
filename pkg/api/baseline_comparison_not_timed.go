package api

import (
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	// baselineTooFewSuccesses qualifies a transaction row whose latency has
	// too few samples to judge.
	baselineTooFewSuccesses = "Fewer than 100 successful transaction samples"
	// baselineIdleWaitOneSide starts the qualification of a row of which one
	// side's times may include the mobile driver's idle wait and the other
	// side's do not.
	baselineIdleWaitOneSide = "Step times may include the driver's idle wait on one side only"
)

// baselineAttemptFindings are the findings over every attempt, timed or not.
var baselineAttemptFindings = []string{"throughput", "successful throughput", "error percentage points"}

// baselineAttemptMetric reports a regression metric over every attempt,
// timed or not. The others need timed samples.
func baselineAttemptMetric(metric string) bool {
	return metric == "successful_throughput" || metric == "error_rate_pct"
}

// attempts is how many attempts the throughput and the error share cover.
func (m *BaselineMeasurement) attempts() int64 {
	return max(m.Attempts, m.Samples)
}

// baselineTimesOnly reports a qualification that holds back a row's times and
// not its throughput or error share: one side's times may include the driver's
// idle wait, or the row's iPad was not in comparable conditions, or nothing says
// whether it was.
func baselineTimesOnly(qualification string) bool {
	return strings.HasPrefix(qualification, baselineIdleWaitOneSide) || strings.HasPrefix(qualification, baselineDeviceConditionsDiffer) || strings.HasPrefix(qualification, baselineDeviceConditionsUnknown)
}

// baselineCellLimited reports whether a cell's qualifications limit a
// finding. A finding over every attempt is not limited by what concerns the
// times only (baselineTimesOnly, and, when a side has attempts that were not
// timed, too few timed samples).
func baselineCellLimited(current, baseline *BaselineMeasurement, qualifications []string, attempts bool) bool {
	untimed := current.Attempts > 0 || baseline.Attempts > 0
	for _, q := range qualifications {
		if attempts && (baselineTimesOnly(q) || untimed && q == baselineTooFewSuccesses) {
			continue
		}
		return true
	}
	return false
}

// baselineIdleWaitOneSided qualifies a pair of which only one side's times
// may include the driver's idle wait ("" otherwise): a difference can be the
// wait and not the app.
func baselineIdleWaitOneSided(current, baseline int64) string {
	switch {
	case current > 0 && baseline == 0:
		return fmt.Sprintf("%s: %s of the current run", baselineIdleWaitOneSide, reportCountNoun(current, "time", "times"))
	case current == 0 && baseline > 0:
		return fmt.Sprintf("%s: %s of the baseline", baselineIdleWaitOneSide, reportCountNoun(baseline, "time", "times"))
	}
	return ""
}

// baselineIdleWaitWarning says which of two runs hold device step times that
// may include the driver's idle wait ("" when neither does).
func baselineIdleWaitWarning(current, baseline *baselineComparisonRun) string {
	runs := func(n int64) string { return reportCountNoun(n, "step run", "step runs") }
	switch {
	case current.idleWaitSteps > 0 && baseline.idleWaitSteps > 0:
		return fmt.Sprintf("%s: device step times of both runs may include the driver's wait for the app to be still (warning %s: %s of the current run, %s of this baseline), so a change can come from the wait and not from the app", baseline.identity.Name, protocol.WarningIdleWaitIncluded, runs(current.idleWaitSteps), runs(baseline.idleWaitSteps))
	case current.idleWaitSteps > 0:
		return fmt.Sprintf("%s: device step times of the current run may include the driver's wait for the app to be still (warning %s: %s) and this baseline's do not, so the times of those steps, and of the transactions holding one, are not judged", baseline.identity.Name, protocol.WarningIdleWaitIncluded, runs(current.idleWaitSteps))
	case baseline.idleWaitSteps > 0:
		return fmt.Sprintf("%s: device step times of this baseline may include the driver's wait for the app to be still (warning %s: %s) and the current run's do not, so the times of those steps, and of the transactions holding one, are not judged", baseline.identity.Name, protocol.WarningIdleWaitIncluded, runs(baseline.idleWaitSteps))
	}
	return ""
}
