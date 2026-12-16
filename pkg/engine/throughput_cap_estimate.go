package engine

import (
	"math"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// maxTransactionEstimateDepth bounds the estimate's recursion into control
// bodies. Validated scripts are far shallower; a deeper one is estimated
// without the excess levels.
const maxTransactionEstimateDepth = 64

// EstimateScriptTransactionsPerIteration estimates, from the script alone, how
// many business transactions one iteration of its main actions records. A
// group's throughput cap starts from it so the first iterations of a script
// that records several transactions each are spaced for their cost (within the
// cap's bound on seeded spacing) rather than admitted at a multiple of the
// target before the group's own counters show the real figure.
//
// The estimate follows how the engine records transactions: one per
// iteration in per-iteration mode (and with no mode and no explicit
// transactions), otherwise one per transaction action, per transaction-
// recording HTTP sequence (none for one an open imported transaction owns, as
// the engine records only the imported transaction then), per imported
// transaction end and, in per-action mode, per ordinary action.
// Of the branches of an if or switch only the costliest counts; a counted
// loop multiplies its body (by its count, within max_iterations); a condition-driven or data-driven loop counts its
// body once, as its pass count is not known before the run. Zero means no
// estimate (no script, or no transaction the main actions record).
func EstimateScriptTransactionsPerIteration(script *dsl.Script) float64 {
	if script == nil {
		return 0
	}
	mode := normalizeAutoTransactionMode(script.Config.RunLogic.AutoTransactions)
	if mode == autoTransactionsPerIteration || (mode == autoTransactionsNone && !scriptHasExplicitTransactions(script)) {
		return 1
	}
	// An imported transaction started in init stays open into the main
	// iterations, where it owns a matching HTTP sequence just as one started
	// earlier in the iteration does.
	open := estimateOpenSourceTransactions{}
	estimateActionTransactions(script.Init, mode == autoTransactionsPerAction, 0, open)
	return estimateActionTransactions(script.Actions, mode == autoTransactionsPerAction, 0, open)
}

// estimateOpenSourceTransactions is the imported transactions open at a point
// of the estimate's walk, by lower-cased name, as the engine keys them.
type estimateOpenSourceTransactions map[string]bool

func (open estimateOpenSourceTransactions) clone() estimateOpenSourceTransactions {
	copied := make(estimateOpenSourceTransactions, len(open))
	for name := range open {
		copied[name] = true
	}
	return copied
}

// note follows the imported transaction starts and ends of the walk.
func (open estimateOpenSourceTransactions) note(action dsl.Action) {
	if sourceTransactionStarts(action) {
		if name, _, ok := sourceTransactionStartArguments(action); ok {
			open[strings.ToLower(strings.TrimSpace(name))] = true
		}
	} else if sourceTransactionEnds(action) {
		if name, _, ok := sourceTransactionEndArguments(action); ok {
			delete(open, strings.ToLower(strings.TrimSpace(name)))
		}
	}
}

// ownsHTTPSequence mirrors VUser.activeSourceTransactionOwnsHTTPSequence: a
// sequence whose metadata names an open imported transaction records nothing
// of its own.
func (open estimateOpenSourceTransactions) ownsHTTPSequence(action dsl.Action) bool {
	name := strings.ToLower(strings.TrimSpace(sourceTransactionName(action.Metadata)))
	return name != "" && open[name]
}

// estimateActionTransactions walks actions in order. The imported
// transactions a control body opens or closes are followed within the body
// only (each branch from a copy of the open set), since which branch runs,
// or how often, is not known before the run.
func estimateActionTransactions(actions []dsl.Action, perAction bool, depth int, open estimateOpenSourceTransactions) float64 {
	if depth > maxTransactionEstimateDepth {
		return 0
	}
	total := 0.0
	for _, action := range actions {
		total += estimateOneActionTransactions(action, perAction, depth, open)
		open.note(action)
		if total > 10000 || math.IsInf(total, 0) {
			return 10000
		}
	}
	return total
}

func estimateOneActionTransactions(action dsl.Action, perAction bool, depth int, open estimateOpenSourceTransactions) float64 {
	actionType := dsl.CanonicalActionType(strings.ToLower(strings.TrimSpace(action.Type)))
	switch actionType {
	case "control_if", "control_switch":
		if action.Control == nil {
			return 0
		}
		costliest := 0.0
		for _, branch := range action.Control.ActionBranches() {
			costliest = math.Max(costliest, estimateActionTransactions(branch.Actions, perAction, depth+1, open.clone()))
		}
		return costliest
	case "control_loop":
		if action.Control == nil {
			return 0
		}
		body := estimateActionTransactions(action.Control.Steps, perAction, depth+1, open.clone())
		if action.Control.ForEach == nil && action.Control.Count > 0 {
			body *= float64(min(action.Control.Count, controlLoopMaxPasses(action.Control)))
		}
		return body
	case "control_parallel":
		if action.Control == nil {
			return 0
		}
		sum := 0.0
		for _, branch := range action.Control.ActionBranches() {
			sum += estimateActionTransactions(branch.Actions, perAction, depth+1, open.clone())
		}
		return sum
	case "transaction":
		return 1
	case "source_transaction":
		// An imported transaction records once, at its end (or at an
		// lr_set_transaction); its start and status calls record nothing.
		if sourceTransactionEnds(action) || sourceTransactionRecordsImmediate(action) {
			return 1
		}
		return 0
	case "http_sequence":
		if open.ownsHTTPSequence(action) {
			return 0
		}
		if perAction || dsl.HTTPSequenceRecordsTransaction(action) {
			return 1
		}
		return 0
	case "java_vuser_run":
		if emits, _ := action.Metadata["emits_business_transactions"].(bool); emits {
			return 1
		}
	}
	if !perAction {
		return 0
	}
	if spec, ok := dsl.SpecForActionType(actionType); ok && spec.EngineAction() {
		return 0
	}
	return 1
}
