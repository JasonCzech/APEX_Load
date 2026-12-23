package api

import (
	"cmp"
	"slices"

	"github.com/jasonczech/apexload/pkg/rca"
)

// maxStepCells bounds the per-interval counts one archive's step collector
// holds (24 bytes each); the least busy steps give way. A variable so tests
// can reach it.
var maxStepCells = 2 << 20

// Bounds on what the collector remembers beside the steps it keeps.
const (
	maxDroppedSteps = 100_000
	// maxDetailActions are the busiest actions whose series are kept as
	// detail when a run authored business transactions.
	maxDetailActions = 100
)

// rcaRowCollectors read an archive's rows in the one pass an analysis makes
// over them. Each keeps its own bounds and names what they cut.
type rcaRowCollectors struct {
	dependencies *dependencyCollector
	steps        *stepCollector
	errors       *errorCollector
}

func newRCARowCollectors(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *rcaRowCollectors {
	return &rcaRowCollectors{dependencies: newDependencyCollector(manifest, summaries), steps: newStepCollector(manifest, summaries),
		errors: newErrorCollector(manifest, summaries)}
}

func (c *rcaRowCollectors) add(tx *TransactionEvent) {
	c.dependencies.add(tx)
	c.steps.add(tx)
	c.errors.add(tx)
}

type stepKey struct{ transaction, action string }

type stepCount struct {
	count int
	cells []rca.StepCell
}

// add counts one row in a window. Rows arrive nearly in time order.
func (s *stepCount) add(window int, ms float64, failed bool) (grew int) {
	at := len(s.cells)
	if at > 0 && s.cells[at-1].Window >= int32(window) {
		at, _ = slices.BinarySearchFunc(s.cells, int32(window), func(c rca.StepCell, w int32) int { return cmp.Compare(c.Window, w) })
	}
	if at == len(s.cells) || s.cells[at].Window != int32(window) {
		s.cells = slices.Insert(s.cells, at, rca.StepCell{Window: int32(window)})
		grew = 1
	}
	c := &s.cells[at]
	c.Count++
	c.SumMs += ms
	if failed {
		c.Errors++
	}
	s.count++
	return grew
}

// stepCollector counts, per archived interval, the run's authored
// transactions and the requests that name one as theirs, in the single row
// pass. A request counts under its transaction's name, so an action several
// transactions use is a step of each. Background and asynchronous requests
// are left out: the transaction did not wait for them.
type stepCollector struct {
	rows      rcaRowWindows
	automatic map[string]bool
	steps     map[stepKey]*stepCount
	dropped   map[stepKey]bool
	cells     int
	// actions counts every action's requests, for the detail series.
	actions map[string]int
}

func newStepCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *stepCollector {
	return &stepCollector{rows: newRCARowWindows(manifest, summaries), automatic: automaticIterationTransactions(manifest),
		steps: map[stepKey]*stepCount{}, dropped: map[stepKey]bool{}, actions: map[string]int{}}
}

func (c *stepCollector) add(tx *TransactionEvent) {
	if tx.ActionName == "" || tx.Interrupted {
		return
	}
	key := stepKey{transaction: tx.ActionName}
	switch eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) {
	case "transaction":
	case "action":
		if _, seen := c.actions[tx.ActionName]; seen || len(c.actions) < maxRCAActionNames {
			c.actions[tx.ActionName]++
		}
		// The graph's rule: an action naming itself has no transaction.
		if tx.SourceTransaction == "" || tx.SourceTransaction == tx.ActionName || timeAnatomyRequestExcluded(tx) {
			return
		}
		key = stepKey{transaction: tx.SourceTransaction, action: tx.ActionName}
	default:
		return
	}
	if c.automatic[key.transaction] || c.dropped[key] {
		return
	}
	window := c.rows.index(tx)
	if window < 0 {
		return
	}
	step := c.steps[key]
	if step == nil {
		// What a dropped step had counted is gone, so none may return; past
		// the ones that can be remembered, no new step starts.
		if len(c.dropped) >= maxDroppedSteps {
			return
		}
		step = &stepCount{}
		c.steps[key] = step
	}
	c.cells += step.add(window, timeAnatomyPos(tx.DurationMs), !tx.Success)
	if len(c.steps) > 2*rca.MaxStepPairs || c.cells > maxStepCells {
		c.prune(maxStepCells / 4 * 3)
	}
}

// prune keeps the busiest pairs, within the pair bound and cells.
func (c *stepCollector) prune(cells int) {
	keys := c.busiest()
	for i := len(keys) - 1; i > 0 && (i >= rca.MaxStepPairs || c.cells > cells); i-- {
		c.cells -= len(c.steps[keys[i]].cells)
		c.dropped[keys[i]] = true
		delete(c.steps, keys[i])
	}
}

func (c *stepCollector) busiest() []stepKey {
	keys := make([]stepKey, 0, len(c.steps))
	for key := range c.steps {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b stepKey) int {
		return cmp.Or(cmp.Compare(c.steps[b].count, c.steps[a].count), cmp.Compare(a.transaction, b.transaction), cmp.Compare(a.action, b.action))
	})
	return keys
}

// evidence is what the engine divides a transaction's change with, or nil
// when the run authored no transaction.
func (c *stepCollector) evidence() *rca.StepEvidence {
	if c == nil || len(c.steps) == 0 {
		return nil
	}
	c.prune(maxStepCells)
	out := &rca.StepEvidence{Dropped: len(c.dropped)}
	for _, w := range c.rows.windows {
		out.Windows = append(out.Windows, rca.StepWindow{Start: w.start, End: w.end})
	}
	for _, key := range c.busiest() {
		out.Series = append(out.Series, rca.StepSeries{Transaction: key.transaction, Action: key.action, Cells: c.steps[key].cells})
	}
	return out
}

// detailActions are the busiest actions, or nil (every action) when no more
// than maxDetailActions were seen or the rows were not read.
func (c *stepCollector) detailActions() map[string]bool {
	if c == nil || len(c.actions) <= maxDetailActions {
		return nil
	}
	names := make([]string, 0, len(c.actions))
	for name := range c.actions {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(c.actions[b], c.actions[a]), cmp.Compare(a, b))
	})
	out := make(map[string]bool, maxDetailActions)
	for _, name := range names[:maxDetailActions] {
		out[name] = true
	}
	return out
}
