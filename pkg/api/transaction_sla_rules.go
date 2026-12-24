package api

import (
	"fmt"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

// ValidateTransactionSLARules preserves the public API entry point.
func ValidateTransactionSLARules(rules []TransactionSLARule) error {
	return runcontract.ValidateTransactionSLARules(rules)
}

// Browser iterations a transaction SLA rule judges.
const (
	transactionSLAIterationsWarm = "warm"
	transactionSLAIterationsAll  = "all"
	transactionSLAIterationsCold = "cold"
)

// transactionSLARowNotTimed reports that a rule on the duration leaves an
// event out: it holds a device step that was not timed. Rules on counts and
// errors judge that row like any other.
func transactionSLARowNotTimed(rule TransactionSLARule, event TransactionEvent) bool {
	return strings.HasSuffix(rule.Metric, "_duration_ms") && protocol.DeviceRowNotTimed(event.PropertyDimensions)
}

// transactionSLARuleNotTimedMessage says why a duration rule was not
// evaluated when none of its transaction's successes was timed.
func transactionSLARuleNotTimedMessage(rule TransactionSLARule) string {
	return fmt.Sprintf("transaction %q%s was not timed for %s: %s", rule.Transaction, transactionSLAScope(rule), transactionSLAMetricLabel(rule), dsl.TransactionSLANotTimedReason)
}

// transactionRuleNotTimed reports a rule result that was not evaluated because
// nothing was timed.
func transactionRuleNotTimed(result TransactionSLARuleResult) bool {
	return result.Status == "not_evaluated" && result.Message == transactionSLARuleNotTimedMessage(result.Rule)
}

// transactionRuleStatusText is a rule result's status, with the reason when
// it was not evaluated because nothing was timed.
func transactionRuleStatusText(result TransactionSLARuleResult) string {
	if transactionRuleNotTimed(result) {
		return result.Status + ": " + dsl.TransactionSLANotTimedReason
	}
	return result.Status
}

// transactionSLAJudgesIteration reports whether a rule judges an event's
// browser iteration. Only iterations tagged cold differ: a session that
// never runs warm is not tagged, so every value but "cold" judges it.
func transactionSLAJudgesIteration(rule TransactionSLARule, event TransactionEvent) bool {
	cold := event.PropertyDimensions[protocol.BrowserIterationDimension] == protocol.IterationCold
	switch rule.Iterations {
	case transactionSLAIterationsAll:
		return true
	case transactionSLAIterationsCold:
		return cold
	}
	return !cold
}

func transactionSLASeverity(rule TransactionSLARule) string {
	if rule.Severity == "warning" {
		return "warning"
	}
	return "fail"
}
