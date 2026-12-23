package api

import (
	"fmt"
	"sort"
	"time"
)

// ArchiveMetricPopulation keeps protocol actions separate from enclosing
// business transactions. Archive records remain available as raw evidence.
type ArchiveMetricPopulation struct {
	RunArchiveActionStats
	AverageRate *float64 `json:"average_rate_per_second,omitempty"`
	// ScriptOnly is the transaction population without its automatic
	// per-request rows; omitted when the run has no script transactions, when
	// its requests went unclassified so automatic rows cannot be recognised,
	// and on every other population.
	ScriptOnly *ArchiveScriptOnlyPopulation `json:"script_only,omitempty"`
}

// ArchiveScriptOnlyPopulation is a population's totals over its script rows
// only. Percentiles and the peak rate of a subset cannot be had by
// subtraction, so the report computes them.
type ArchiveScriptOnlyPopulation struct {
	RunArchiveActionStats
	AverageRate *float64 `json:"average_rate_per_second,omitempty"`
}

// Origins of a named-transaction row (RunArchiveActionStats.Origin).
const (
	// archiveTransactionOriginScript: a transaction the script names.
	archiveTransactionOriginScript = "script"
	// archiveTransactionOriginAutoRequest: an automatic per-request
	// transaction, which carries the name of a request of the same run.
	archiveTransactionOriginAutoRequest = "auto_request"
)

// archiveTransactionOrigin classifies a named-transaction row: automatic when
// the run's request population has an action of the same name. A script that
// names a transaction exactly like its request is therefore automatic too.
// The caller must first rule out an archive whose requests went unclassified
// (archiveTransactionOriginsKnown).
func archiveTransactionOrigin(name string, requests map[string]*archivePopulationAccumulator) string {
	if requests[name] != nil {
		return archiveTransactionOriginAutoRequest
	}
	return archiveTransactionOriginScript
}

// archiveTransactionOriginsKnown reports whether the request population can
// identify the automatic rows. It cannot when the archive has no request
// population but does have unclassified records: its requests may be among
// them, and every automatic row would pass for a script transaction. A run
// with neither recorded no requests at all, so every row is a script one.
func archiveTransactionOriginsKnown(requests, unknown map[string]*archivePopulationAccumulator) bool {
	return len(requests) > 0 || len(unknown) == 0
}

// archiveScriptOnlyPopulation totals the named transactions that are not
// automatic per-request rows, or returns nil when the run has none. total is
// the whole transaction population, which is the answer when no row is
// automatic; otherwise the script rows' accumulators are merged under the
// report's gate budget, and the peak rate is taken over their summed interval
// counts.
func archiveScriptOnlyPopulation(named, requests map[string]*archivePopulationAccumulator, total ArchiveMetricPopulation, budget *archiveQuantileBudget, window time.Duration, summaries []IntervalSummaryRecord, buckets map[string][]archiveActionSummaryBucket) *ArchiveScriptOnlyPopulation {
	scriptNames := make([]string, 0, len(named))
	for name := range named {
		if archiveTransactionOrigin(name, requests) == archiveTransactionOriginScript {
			scriptNames = append(scriptNames, name)
		}
	}
	if len(scriptNames) == 0 {
		return nil
	}
	if len(scriptNames) == len(named) {
		return &ArchiveScriptOnlyPopulation{RunArchiveActionStats: total.RunArchiveActionStats, AverageRate: total.AverageRate}
	}
	// Merge in name order so the shared budget is spent the same way each time.
	sort.Strings(scriptNames)
	acc := newArchiveGatePopulationAccumulator(budget)
	var combined []archiveActionSummaryBucket
	for _, name := range scriptNames {
		acc.merge(named[name])
		nameBuckets := buckets["transaction\x00"+name]
		if combined == nil && len(nameBuckets) > 0 {
			combined = make([]archiveActionSummaryBucket, len(nameBuckets))
		}
		for index := range nameBuckets {
			combined[index].transactions += nameBuckets[index].transactions
		}
	}
	metrics := acc.finish(window)
	metrics.PeakTPS = archiveActionPeakTPSFromBuckets(summaries, combined)
	return &ArchiveScriptOnlyPopulation{RunArchiveActionStats: metrics.RunArchiveActionStats, AverageRate: metrics.AverageRate}
}

// RunArchiveGroupBreakdown is one group's share of a metric population: its
// totals and each transaction (or request) recorded under it.
type RunArchiveGroupBreakdown struct {
	Totals ArchiveMetricPopulation            `json:"totals"`
	Items  map[string]ArchiveMetricPopulation `json:"items"`
}

// maxArchiveGroupBreakdownCells bounds each population's group and name
// pairs. Every pair holds a quantile accumulator, so the cap keeps one report
// build's memory bounded; populations have separate budgets so a run's
// requests cannot crowd out its transactions.
const maxArchiveGroupBreakdownCells = 2_000

// archiveGroupBreakdownAccumulator collects RunArchiveGroupBreakdown for
// every population. Past its cell budget a population keeps the pairs it has
// and is reported as truncated instead of failing the report; a group's
// totals still count every event of that group.
type archiveGroupBreakdownAccumulator struct {
	totals map[string]map[string]*archivePopulationAccumulator
	items  map[string]map[string]map[string]*archivePopulationAccumulator
	// shared names, per population, the one group whose cell for a name is the
	// report's own accumulator for that name (see add).
	shared map[string]map[string]string
	// budget bounds the exact samples of the cells the breakdown owns.
	budget    *archiveQuantileBudget
	cells     map[string]int
	maxCells  int
	truncated map[string]bool
}

func newArchiveGroupBreakdownAccumulator(maxCells int) *archiveGroupBreakdownAccumulator {
	return &archiveGroupBreakdownAccumulator{
		totals:    map[string]map[string]*archivePopulationAccumulator{},
		items:     map[string]map[string]map[string]*archivePopulationAccumulator{},
		shared:    map[string]map[string]string{},
		budget:    newArchiveQuantileBudget(),
		cells:     map[string]int{},
		maxCells:  maxCells,
		truncated: map[string]bool{},
	}
}

// ownCell returns a cell for a group and name that cannot share named. It is
// the same kind of accumulator, so a row of the transaction or request
// population keeps exact samples as long as a group-scoped transaction SLA
// rule does. Its exact samples are charged to the breakdown's own budget: a
// name that runs in several groups is held once per group, which must not
// push the per-name tables and the overview to the sketch sooner.
func (a *archiveGroupBreakdownAccumulator) ownCell(named *archivePopulationAccumulator) *archivePopulationAccumulator {
	if named != nil && named.digest.gate {
		return newArchiveGatePopulationAccumulator(a.budget)
	}
	return &archivePopulationAccumulator{}
}

// add counts tx under its group and name. named is the report's accumulator
// for the name across every group (the by_transaction, by_request or
// by_unknown row), offered before the caller adds tx to it; nil when there is
// none. While a name has run in one group only, that group's cell is named
// itself, so the group table, the per-name table and the SLA rows built from
// it read one set of percentiles and one percentile quality. A name that
// turns up in a second group is a different population in each, and each
// group then has a cell of its own.
func (a *archiveGroupBreakdownAccumulator) add(population string, tx TransactionEvent, named *archivePopulationAccumulator) {
	groups := a.items[population]
	if groups == nil {
		groups = map[string]map[string]*archivePopulationAccumulator{}
		a.items[population] = groups
		a.totals[population] = map[string]*archivePopulationAccumulator{}
		a.shared[population] = map[string]string{}
	}
	if owner, shared := a.shared[population][tx.ActionName]; shared && owner != tx.Group {
		// named is about to count another group's event: the owner keeps what
		// it has counted so far in a cell of its own.
		own := a.ownCell(named)
		own.merge(groups[owner][tx.ActionName])
		groups[owner][tx.ActionName] = own
		delete(a.shared[population], tx.ActionName)
	}
	names := groups[tx.Group]
	if names == nil {
		// A new group needs its totals cell and a cell for its first name.
		if a.cells[population]+2 > a.maxCells {
			a.truncated[population] = true
			return
		}
		a.cells[population]++
		names = map[string]*archivePopulationAccumulator{}
		groups[tx.Group] = names
		a.totals[population][tx.Group] = &archivePopulationAccumulator{}
	}
	a.totals[population][tx.Group].add(tx)
	item := names[tx.ActionName]
	if item == nil {
		if a.cells[population]+1 > a.maxCells {
			a.truncated[population] = true
			return
		}
		a.cells[population]++
		// Empty means no other group, and no pair past the cell budget, has
		// counted under this name.
		if named != nil && named.stats.Transactions == 0 {
			item = named
			a.shared[population][tx.ActionName] = tx.Group
		} else {
			item = a.ownCell(named)
		}
		names[tx.ActionName] = item
	}
	if item != named {
		item.add(tx)
	}
}

// result returns the breakdowns and, sorted, the populations that were cut.
func (a *archiveGroupBreakdownAccumulator) result(window time.Duration) (map[string]map[string]RunArchiveGroupBreakdown, []string) {
	var truncated []string
	for population := range a.truncated {
		truncated = append(truncated, population)
	}
	sort.Strings(truncated)
	if len(a.items) == 0 {
		return nil, truncated
	}
	result := make(map[string]map[string]RunArchiveGroupBreakdown, len(a.items))
	for population, groups := range a.items {
		breakdowns := make(map[string]RunArchiveGroupBreakdown, len(groups))
		for group, names := range groups {
			items := make(map[string]ArchiveMetricPopulation, len(names))
			for name, acc := range names {
				items[name] = acc.finish(window)
			}
			breakdowns[group] = RunArchiveGroupBreakdown{Totals: a.totals[population][group].finish(window), Items: items}
		}
		result[population] = breakdowns
	}
	return result, truncated
}

type archivePopulationAccumulator struct {
	stats  RunArchiveActionStats
	digest archiveQuantileAccumulator
	total  float64
}

// newArchiveGatePopulationAccumulator returns a population accumulator whose
// percentiles can decide a release gate.
func newArchiveGatePopulationAccumulator(budget *archiveQuantileBudget) *archivePopulationAccumulator {
	return &archivePopulationAccumulator{digest: archiveQuantileAccumulator{gate: true, budget: budget}}
}

func archiveEventPopulation(tx TransactionEvent) string {
	return eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType)
}

// eventPopulation classifies an event from the three fields that decide it.
func eventPopulation(population string, businessTransaction bool, dependencyType string) string {
	if population == "action" || population == "transaction" {
		return population
	}
	if businessTransaction {
		return "transaction"
	}
	// Dependency identity is positive protocol evidence. Lack of retained detail
	// is not evidence that a legacy event was an enclosing transaction.
	if dependencyType != "" {
		return "action"
	}
	return "unknown"
}

func (a *archivePopulationAccumulator) add(tx TransactionEvent) {
	a.stats.observe(tx, &a.total, &a.digest)
}

// merge adds another accumulator's events, as if each had been added here.
func (a *archivePopulationAccumulator) merge(other *archivePopulationAccumulator) {
	if other == nil || other.stats.Transactions == 0 {
		return
	}
	first := a.stats.Transactions == 0
	onlyNotTimed := a.stats.NotTimed == a.stats.Transactions
	otherOnlyNotTimed := other.stats.NotTimed == other.stats.Transactions
	a.stats.Transactions += other.stats.Transactions
	a.stats.Errors += other.stats.Errors
	a.stats.NotTimed += other.stats.NotTimed
	a.stats.NotTimedErrors += other.stats.NotTimedErrors
	switch {
	case otherOnlyNotTimed && !onlyNotTimed:
		// As observe: times of rows that were not timed join no others.
		return
	case onlyNotTimed && !otherOnlyNotTimed && !first:
		a.stats.discardTimes(&a.total, &a.digest)
		first = true
	}
	if first || other.stats.MinResponseMs < a.stats.MinResponseMs {
		a.stats.MinResponseMs = other.stats.MinResponseMs
	}
	if other.stats.MaxResponseMs > a.stats.MaxResponseMs {
		a.stats.MaxResponseMs = other.stats.MaxResponseMs
	}
	a.total += other.total
	a.digest.merge(&other.digest)
}

func (a *archivePopulationAccumulator) finish(window time.Duration) ArchiveMetricPopulation {
	result := ArchiveMetricPopulation{RunArchiveActionStats: a.stats}
	if window > 0 {
		rate := float64(a.stats.Transactions) / window.Seconds()
		result.AverageRate = &rate
	}
	if a.stats.Transactions == 0 {
		return result
	}
	result.AvgResponseMs = a.total / float64(a.stats.responseTimes())
	result.ErrorPct = 100 * float64(a.stats.Errors) / float64(a.stats.Transactions)
	result.P50Ms, result.P90Ms = a.digest.Quantile(.5), a.digest.Quantile(.9)
	result.P95Ms, result.P99Ms = a.digest.Quantile(.95), a.digest.Quantile(.99)
	result.PercentileQuality = a.digest.PercentileQuality()
	return result
}

// Use elapsed execution time, including pauses and idle/pacing time, for every
// population. Missing or invalid legacy timestamps cannot establish a rate.
func archivePopulationWindow(manifest *RunArchiveManifest) time.Duration {
	if manifest == nil || manifest.Provenance.StartedAt == nil || manifest.Provenance.StartedAt.IsZero() || archiveExecutionCompletedAt(manifest).IsZero() {
		return 0
	}
	if elapsed := archiveExecutionCompletedAt(manifest).Sub(*manifest.Provenance.StartedAt); elapsed > 0 {
		return elapsed
	}
	return 0
}

// reportPopulationPeakTPS matches the report screen, which shows the peak as
// unavailable when the archive recorded none.
func reportPopulationPeakTPS(population ArchiveMetricPopulation) string {
	if population.PeakTPS <= 0 {
		return "Unknown"
	}
	return formatCSVFloat(population.PeakTPS)
}

func reportPopulationRate(rate *float64) string {
	if rate == nil {
		return "Unknown"
	}
	return fmt.Sprintf("%.3f", *rate)
}
