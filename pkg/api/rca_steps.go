package api

import (
	"cmp"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca"
)

// maxStepCells bounds the per-interval counts one archive's step collector
// holds (24 bytes each). Over it the windows widen, and only then do the least
// busy steps give way. A variable so tests can reach it.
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
	messaging    *messagingCollector
	percentiles  *percentileCollector
	protocols    *protocolCollector
	instances    *instanceCollector
	names        *targetNames
	devices      *deviceCollector
	validity     *deviceValidityCollector
	llm          *llmCollector
}

// newRCARowCollectors reads a run whose load levels, those detection judges,
// its arrival model decides.
func newRCARowCollectors(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, arrivalModel string) *rcaRowCollectors {
	c := &rcaRowCollectors{dependencies: newDependencyCollector(manifest, summaries), steps: newStepCollector(manifest, summaries),
		errors: newErrorCollector(manifest, summaries), messaging: newMessagingCollector(manifest, summaries), percentiles: newPercentileCollector(manifest, summaries), instances: newInstanceCollector(manifest, summaries), names: newTargetNames(), devices: newDeviceCollector(manifest, summaries), validity: newDeviceValidityCollector(manifest, summaries)}
	levels := archiveLoadLevels(summaries, archiveRunStarted(manifest), arrivalModel)
	c.dependencies.rows.levels, c.errors.rows.levels, c.messaging.rows.levels = levels, levels, levels
	c.percentiles.rows.levels, c.instances.rows.levels = levels, levels
	c.protocols = newProtocolCollector(manifest, summaries, levels)
	c.llm = newLLMCollector(summaries, levels)
	return c
}

func (c *rcaRowCollectors) add(tx *TransactionEvent) {
	c.validity.add(tx)
	c.devices.add(tx)
	if deviceSessionFailure(tx) {
		// A session that did not open is the device hub's failure.
		return
	}
	c.dependencies.add(tx)
	c.steps.add(tx)
	c.errors.add(tx)
	c.messaging.add(tx)
	c.percentiles.add(tx)
	c.protocols.add(tx)
	c.instances.add(tx)
	c.names.add(tx)
}

// compareWith has two runs' collectors count each series on windows as wide.
func (c *rcaRowCollectors) compareWith(baseline *rcaRowCollectors) {
	aliasDatabaseDriver(c, baseline)
	compareDependencies(c.dependencies, baseline.dependencies)
	c.errors.peer, baseline.errors.peer = baseline.errors, c.errors
	c.messaging.peer, baseline.messaging.peer = baseline.messaging, c.messaging
	c.percentiles.peer, baseline.percentiles.peer = baseline.percentiles, c.percentiles
	c.protocols.peer, baseline.protocols.peer = baseline.protocols, c.protocols
	c.instances.peer, baseline.instances.peer = baseline.instances, c.instances
	c.llm.peer, baseline.llm.peer = baseline.llm, c.llm
	c.devices.peer, baseline.devices.peer, baseline.devices.baseline = baseline.devices, c.devices, true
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
	// groups are the load groups that ran each transaction and action, and cut says
	// that more did than are remembered.
	groups map[ranIn]bool
	cut    bool
}

// ranIn is a load group that ran a transaction or an action.
type ranIn struct{ dimension, name, group string }

func (c *stepCollector) ran(dimension string, tx *TransactionEvent) {
	key := ranIn{dimension, tx.ActionName, tx.Group}
	if c.groups[key] {
		return
	}
	if len(c.groups) >= 2*maxRCAActionNames {
		c.cut = true
		return
	}
	c.groups[key] = true
}

// loadGroups are the groups of each transaction and action, by the start of its
// series' IDs, without those some of whose rows name none. What a streamed
// protocol's series are called (streamedAction) is there too.
func (c *stepCollector) loadGroups() map[string][]string {
	if c == nil || c.cut {
		return nil
	}
	out, unnamed := map[string][]string{}, map[string]bool{}
	for key := range c.groups {
		name, group := key.dimension+"/"+key.name, strings.TrimSpace(key.group)
		unnamed[name] = unnamed[name] || group == ""
		out[name] = append(out[name], group)
	}
	for name := range out {
		if unnamed[name] {
			delete(out, name)
			continue
		}
		slices.Sort(out[name])
		out[name] = slices.Compact(out[name])
	}
	for _, name := range slices.Collect(maps.Keys(out)) {
		dimension, row, _ := strings.Cut(name, "/")
		for _, prefix := range streamedPrefixes {
			if series := dimension + "/" + prefix + row; out[series] == nil && !unnamed[series] {
				out[series] = out[name]
			}
		}
	}
	return out
}

// stepOfTransaction reports whether a request row is a step of the
// transaction it names. One an asynchronous dispatch made is not: the engine
// gives it only to a transaction opened in that same dispatch
// (sourceTransactionTakes), which a name alone does not tell.
func stepOfTransaction(tx *TransactionEvent) bool {
	return tx.SourceTransaction != "" && !timeAnatomyRequestExcluded(tx) && timeAnatomyDispatchEpoch(tx) == 0
}

func newStepCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *stepCollector {
	return &stepCollector{rows: newRCARowWindows(manifest, summaries), automatic: automaticIterationTransactions(manifest),
		steps: map[stepKey]*stepCount{}, dropped: map[stepKey]bool{}, actions: map[string]int{}, groups: map[ranIn]bool{}}
}

func (c *stepCollector) add(tx *TransactionEvent) {
	if tx.ActionName == "" || tx.Interrupted {
		return
	}
	key := stepKey{transaction: tx.ActionName}
	switch eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) {
	case "transaction":
		c.ran(rca.NodeTransaction, tx)
	case "action":
		c.ran(rca.NodeAction, tx)
		if _, seen := c.actions[tx.ActionName]; seen || len(c.actions) < maxRCAActionNames {
			c.actions[tx.ActionName]++
		}
		if !stepOfTransaction(tx) {
			return
		}
		key = stepKey{transaction: tx.SourceTransaction, action: tx.ActionName}
	default:
		return
	}
	if c.dropped[key] {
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
		for c.cells > maxStepCells/4*3 {
			to := c.rows.widen()
			if to == nil {
				break
			}
			c.join(to)
		}
		c.prune(maxStepCells / 4 * 3)
	}
}

// join moves every count to the wider window its own went to.
func (c *stepCollector) join(to []int32) {
	c.cells = 0
	for _, step := range c.steps {
		out := step.cells[:0]
		for _, cell := range step.cells {
			cell.Window = to[cell.Window]
			if n := len(out); n > 0 && out[n-1].Window == cell.Window {
				out[n-1].Count += cell.Count
				out[n-1].Errors += cell.Errors
				out[n-1].SumMs += cell.SumMs
				continue
			}
			out = append(out, cell)
		}
		step.cells = slices.Clone(out)
		c.cells += len(step.cells)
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
// when the run authored no transaction. A transaction the engine opened by
// itself around an iteration is not one, unless requests name it: an authored
// transaction may share its script's name.
func (c *stepCollector) evidence() *rca.StepEvidence {
	if c == nil {
		return nil
	}
	named := map[string]bool{}
	for _, keys := range []iter.Seq[stepKey]{maps.Keys(c.steps), maps.Keys(c.dropped)} {
		for key := range keys {
			if key.action != "" {
				named[key.transaction] = true
			}
		}
	}
	authored := func(key stepKey) bool { return !c.automatic[key.transaction] || named[key.transaction] }
	c.prune(maxStepCells)
	out := &rca.StepEvidence{Windows: c.rows.stepWindows(), MoreDropped: len(c.dropped) >= maxDroppedSteps}
	for _, key := range c.busiest() {
		if authored(key) {
			out.Series = append(out.Series, rca.StepSeries{Transaction: key.transaction, Action: key.action, Cells: c.steps[key].cells})
		}
	}
	if len(out.Series) == 0 {
		return nil
	}
	for key := range c.dropped {
		if authored(key) {
			out.Dropped = append(out.Dropped, rca.StepPair{Transaction: key.transaction, Action: key.action})
		}
	}
	slices.SortFunc(out.Dropped, func(a, b rca.StepPair) int {
		return cmp.Or(cmp.Compare(a.Transaction, b.Transaction), cmp.Compare(a.Action, b.Action))
	})
	return out
}

// limitations say what the collector's bound cost in resolution.
func (c *stepCollector) limitations() []rca.Limitation {
	if c.rows.width <= c.rows.base || len(c.steps) == 0 {
		return nil
	}
	return []rca.Limitation{{Code: limitationRowWindowsWidened, Detail: fmt.Sprintf("transaction steps were counted on windows of %s instead of %s, to stay within the collector's memory bound, so a change about as short is not divided between steps, or not sharply", c.rows.width, c.rows.base)}}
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
