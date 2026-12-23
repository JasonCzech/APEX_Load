package api

import (
	"cmp"
	"fmt"
	"slices"
	"time"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// Error structure limitations: transactions whose failures were not told
// apart, and failures left out because the load generator, not the system,
// refused the request.
const (
	limitationErrorClassSeriesCut  = "error_class_series_cut"
	limitationGeneratorFailuresOut = "generator_failures_excluded"
)

// maxErrorCollectorBytes bounds what one archive's error collector holds; the
// least busy transactions give way. A variable so tests can reach it.
var maxErrorCollectorBytes = 64 << 20

// maxErrorSignatureRunes bounds the error text a first failure keeps.
const maxErrorSignatureRunes = 200

// errorCollector counts, per archived interval, what each transaction
// completed and what its failures were, in the single row pass. A run that
// authored no transaction is judged on its actions too, so they are counted
// until an authored transaction appears.
type errorCollector struct {
	rows      rcaRowWindows
	file      string
	automatic map[string]bool
	authored  bool
	entries   map[string]*errorStats
	dropped   map[string]bool
	bytes     int
	// generatorFailures are requests the generator refused or closed to
	// protect itself: no evidence about the system.
	generatorFailures int
}

// errorStats is one transaction or action, by its series prefix.
type errorStats struct {
	key, node       string
	count, failures int
	bytes           int
	cells           []*errorCell
}

type errorCell struct {
	count  int
	errors []rca.ErrorCount
	first  []rca.FirstFailure
	// success are the durations of what succeeded.
	success latencyHistogram
}

func newErrorCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *errorCollector {
	return &errorCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, automatic: automaticIterationTransactions(manifest),
		entries: map[string]*errorStats{}, dropped: map[string]bool{}}
}

func (c *errorCollector) add(tx *TransactionEvent) {
	if tx.ActionName == "" {
		return
	}
	population := eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType)
	class, status := "", 0
	if !tx.Success {
		// A transaction often carries only the message of the request that
		// failed, with its status in it.
		status = errorStatusCode(tx.StatusCode, tx.ErrorMessage)
		class = engine.ClassifyError(status, tx.ErrorMessage, false)
		if class == engine.ErrorClassResourceLimit {
			if population == "action" {
				c.generatorFailures++
			}
			return
		}
	}
	if tx.Interrupted {
		return
	}
	window := c.rows.index(tx)
	if window < 0 {
		return
	}
	switch population {
	case "transaction":
		if !c.authored && !c.automatic[tx.ActionName] {
			c.authored = true
			for key, s := range c.entries {
				if s.node == rca.NodeAction {
					c.drop(key)
				}
			}
			// Actions are not judged beside authored transactions, so
			// nothing was cut.
			clear(c.dropped)
		}
		c.count(rca.NodeTransaction, tx.ActionName, window, tx, class, status)
	case "action":
		if !c.authored {
			c.count(rca.NodeAction, tx.ActionName, window, tx, class, status)
		}
		// The request that failed names its transaction.
		if class != "" && tx.SourceTransaction != "" && tx.SourceTransaction != tx.ActionName && !timeAnatomyRequestExcluded(tx) {
			if s := c.entry(rca.NodeTransaction, tx.SourceTransaction); s != nil {
				c.failed(s, c.cell(s, window), tx, class, status, tx.ActionName)
			}
		}
	default:
		return
	}
	if len(c.entries) > 2*rca.MaxErrorTransactions || c.bytes > maxErrorCollectorBytes {
		c.prune(maxErrorCollectorBytes / 4 * 3)
	}
}

func (c *errorCollector) count(dimension, name string, window int, tx *TransactionEvent, class string, status int) {
	s := c.entry(dimension, name)
	if s == nil {
		return
	}
	cell := c.cell(s, window)
	s.count++
	cell.count++
	if class == "" {
		c.grow(s, cell.success.add(timeAnatomyPos(tx.DurationMs)))
		return
	}
	s.failures++
	if i := slices.IndexFunc(cell.errors, func(e rca.ErrorCount) bool { return e.Class == class && e.Status == status }); i >= 0 {
		cell.errors[i].Count++
	} else {
		cell.errors = append(cell.errors, rca.ErrorCount{Class: class, Status: status, Count: 1})
		c.grow(s, int(unsafe.Sizeof(rca.ErrorCount{})))
	}
	action := ""
	if dimension == rca.NodeAction {
		action = name
	}
	c.failed(s, cell, tx, class, status, action)
}

// failed keeps a window's first failure of each class: the request that
// failed before the transaction it failed, then the earliest to complete.
func (c *errorCollector) failed(s *errorStats, cell *errorCell, tx *TransactionEvent, class string, status int, action string) {
	at := tx.Timestamp.UTC().Add(time.Duration(timeAnatomyMsToNs(min(max(timeAnatomyPos(tx.DurationMs), timeAnatomyPos(tx.ElapsedMs)), timeAnatomyMaxSpanMs))))
	i := slices.IndexFunc(cell.first, func(f rca.FirstFailure) bool { return f.Class == class })
	if i >= 0 {
		held := cell.first[i]
		if (held.Action != "") != (action != "") {
			if action == "" {
				return
			}
		} else if cmp.Or(at.Compare(held.At), cmp.Compare(tx.EventID, held.EventID)) >= 0 {
			return
		}
	}
	first := rca.FirstFailure{At: at, Class: class, StatusCode: status, Signature: rcaErrorSignature(tx.ErrorMessage), Action: action, EventID: timeAnatomyBoundedID(tx.EventID)}
	if i >= 0 {
		c.grow(s, len(first.Signature)-len(cell.first[i].Signature))
		cell.first[i] = first
		return
	}
	cell.first = append(cell.first, first)
	c.grow(s, int(unsafe.Sizeof(first))+len(first.Signature)+len(first.EventID))
}

// rcaErrorSignature is error text fit to publish: scrubbed again, whatever
// the archive did, with its numbers and IDs replaced.
func rcaErrorSignature(message string) string {
	return truncateRunes(normalizeArchiveErrorSignature(scrub.ValueLabel(message, scrub.Policy{})), maxErrorSignatureRunes)
}

// entry is a transaction's or action's counts, or nil once they gave way.
func (c *errorCollector) entry(dimension, name string) *errorStats {
	key := dimension + "/" + name
	s := c.entries[key]
	// What a dropped one had counted is gone, so none may return; past the
	// ones that can be remembered, no new one starts.
	if s == nil && !c.dropped[key] && len(c.dropped) < maxDroppedSteps {
		s = &errorStats{key: key, node: dimension, cells: make([]*errorCell, len(c.rows.windows))}
		c.entries[key] = s
		c.grow(s, len(s.cells)*int(unsafe.Sizeof(s.cells[0])))
	}
	return s
}

func (c *errorCollector) cell(s *errorStats, window int) *errorCell {
	if s.cells[window] == nil {
		s.cells[window] = &errorCell{}
		c.grow(s, int(unsafe.Sizeof(errorCell{})))
	}
	return s.cells[window]
}

func (c *errorCollector) grow(s *errorStats, bytes int) {
	s.bytes += bytes
	c.bytes += bytes
}

func (c *errorCollector) drop(key string) {
	c.bytes -= c.entries[key].bytes
	c.dropped[key] = true
	delete(c.entries, key)
}

// prune keeps the busiest entries, within MaxErrorTransactions and bytes.
func (c *errorCollector) prune(bytes int) {
	ordered := c.busiest()
	for i := len(ordered) - 1; i > 0 && (i >= rca.MaxErrorTransactions || c.bytes > bytes); i-- {
		c.drop(ordered[i].key)
	}
}

func (c *errorCollector) busiest() []*errorStats {
	out := make([]*errorStats, 0, len(c.entries))
	for _, s := range c.entries {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b *errorStats) int {
		return cmp.Or(cmp.Compare(b.count, a.count), cmp.Compare(a.key, b.key))
	})
	return out
}

// finish drops what only a failing request named, and what is over the bound.
func (c *errorCollector) finish() {
	for key, s := range c.entries {
		if s.count == 0 {
			c.bytes -= s.bytes
			delete(c.entries, key)
		}
	}
	c.prune(maxErrorCollectorBytes)
}

// evidence is what the engine describes failures with, or nil when nothing
// was counted.
func (c *errorCollector) evidence() *rca.ErrorEvidence {
	c.finish()
	if len(c.entries) == 0 {
		return nil
	}
	out := &rca.ErrorEvidence{}
	for _, w := range c.rows.windows {
		out.Windows = append(out.Windows, rca.StepWindow{Start: w.start, End: w.end})
	}
	for _, s := range c.busiest() {
		series := rca.ErrorSeries{ID: s.key, SuccessP95: s.successP95}
		for i, cell := range s.cells {
			if cell != nil {
				series.Cells = append(series.Cells, rca.ErrorCell{Window: i, Count: cell.count, Errors: cell.errors, First: cell.first})
			}
		}
		out.Series = append(out.Series, series)
	}
	return out
}

// successP95 is the p95 of the successes in the marked windows.
func (s *errorStats) successP95(in []bool) (float64, int) {
	counts := map[uint16]uint32{}
	for i, cell := range s.cells {
		if cell != nil && i < len(in) && in[i] {
			for _, b := range cell.success {
				counts[b.bucket] += b.count
			}
		}
	}
	merged := make(latencyHistogram, 0, len(counts))
	for bucket, count := range counts {
		merged = append(merged, latencyBucket{bucket: bucket, count: count})
	}
	slices.SortFunc(merged, func(a, b latencyBucket) int { return cmp.Compare(a.bucket, b.bucket) })
	return merged.quantile(.95), merged.total()
}

// series are, for each transaction that failed, the rate of each kind of
// failure over everything completed and the p95 of its successes, all detail.
func (c *errorCollector) series() ([]rca.Series, []rca.Limitation) {
	c.finish()
	var out []rca.Series
	for _, s := range c.busiest() {
		if s.failures == 0 {
			continue
		}
		totals := map[string]int{}
		for _, cell := range s.cells {
			if cell != nil {
				for _, e := range cell.errors {
					totals[e.Class] += e.Count
				}
			}
		}
		var classes []string
		for class, n := range totals {
			if n >= rca.ErrorClassMinFailures {
				classes = append(classes, class)
			}
		}
		slices.Sort(classes)
		for _, class := range classes {
			out = append(out, c.measure(s, "errors/"+class, rca.SeriesErrorRate, "%", func(cell *errorCell) (float64, bool) {
				n := 0
				for _, e := range cell.errors {
					if e.Class == class {
						n += e.Count
					}
				}
				return float64(n) / float64(max(cell.count, 1)) * 100, cell.count > 0
			}))
		}
		out = append(out, c.measure(s, "success_p95_ms", rca.SeriesLatency, "ms", func(cell *errorCell) (float64, bool) {
			return cell.success.quantile(.95), cell.success.total() >= rca.SuccessMinInstances
		}))
	}
	var limitations []rca.Limitation
	if n := len(c.dropped); n > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationErrorClassSeriesCut, Detail: fmt.Sprintf("the failures of the %d least busy transactions were not told apart", n)})
	}
	if c.generatorFailures > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationGeneratorFailuresOut, Detail: fmt.Sprintf("%d requests the load generator refused or closed to protect itself are not in the kinds of failure", c.generatorFailures)})
	}
	return out, limitations
}

func (c *errorCollector) measure(s *errorStats, suffix, kind, unit string, value func(*errorCell) (float64, bool)) rca.Series {
	name := s.key[len(s.node)+1:]
	node := rca.TransactionNodeID(name)
	if s.node == rca.NodeAction {
		node = rca.ActionNodeID(name)
	}
	out := rca.Series{ID: s.key + "/" + suffix, Kind: kind, Unit: unit, Observation: rca.ObservationInterval, Role: rca.RoleDetail, Nodes: []string{node},
		Bucket:   c.rows.windows[0].end.Sub(c.rows.windows[0].start),
		Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#" + s.node + "=" + name}}
	first := slices.IndexFunc(s.cells, func(cell *errorCell) bool { return cell != nil && cell.count > 0 })
	for i, cell := range s.cells[first:] {
		point := rca.SeriesPoint{At: c.rows.windows[first+i].start}
		if cell != nil {
			if v, ok := value(cell); ok {
				point.Value, point.Valid = v, true
			}
		}
		out.Points = append(out.Points, point)
	}
	return out
}
