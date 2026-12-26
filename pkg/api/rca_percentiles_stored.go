package api

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sort"
	"time"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// missesSourceRows reports whether an archive lacks the rows of a load
// generator that took part, as when it was lost, while the interval
// distributions it sent as the run went were kept. They are the only results
// an archive holds distributions of without the rows: distributions rebuilt
// from rows have nothing more, and results dropped before they were measured
// are missing from the intervals and not from the rows.
func missesSourceRows(manifest *RunArchiveManifest) bool {
	return manifest.IntervalDistributionsFile != "" && manifest.IntervalDistributionsSource == intervalDistributionSourceNative && manifest.SourceCoverage != nil &&
		slices.ContainsFunc(manifest.SourceCoverage.Sources, func(s RunArchiveSource) bool { return !s.Collected })
}

// storedPercentiles is one key's distributions of the archived intervals.
type storedPercentiles struct {
	percentileStats
	// results are all its intervals counted, those without a usable
	// distribution too.
	results int
}

// fillFromIntervals gives the transactions and actions whose rows were with a
// load generator that could not be collected their distributions from the
// archived intervals. Only a distribution that holds every result its interval
// counted is joined, and a transaction is only filled when they hold
// rca.PercentileMinRowShare of its results and the rows do not. What the rows
// gave up to stay within bounds stays out. Called after the last row.
func (c *percentileCollector) fillFromIntervals(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) error {
	if !missesSourceRows(manifest) || len(c.rows.windows) == 0 {
		return nil
	}
	stored, bytes := map[string]*storedPercentiles{}, 0
	gaveWay := map[string]bool{}
	drop := func(key string) {
		bytes -= stored[key].bytes
		delete(stored, key)
		gaveWay[key] = true
	}
	authored := c.authored
	err := forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.IntervalDistributionsFile }, func(r *IntervalDistributionRecord) error {
		window := c.rows.holding(r)
		if window < 0 {
			return ctx.Err()
		}
		for _, node := range []string{rca.NodeTransaction, rca.NodeAction} {
			if node == rca.NodeAction && authored {
				continue
			}
			for name, metric := range r.Dimensions[node] {
				if metric.Count <= 0 {
					continue
				}
				authored = authored || node == rca.NodeTransaction && !c.automatic[name]
				key := node + "/" + name
				if c.dropped[rowKey(node, name)] || gaveWay[key] {
					continue
				}
				s := stored[key]
				if s == nil {
					if len(gaveWay) >= maxDroppedSteps {
						continue
					}
					s = &storedPercentiles{percentileStats: percentileStats{key: key, node: node, stored: true, cells: make([]*latencyHistogram, len(c.rows.windows))}}
					s.bytes = len(s.cells) * int(unsafe.Sizeof(s.cells[0]))
					stored[key], bytes = s, bytes+s.bytes
				}
				s.results += int(metric.Count)
				sketch := engine.DurationSketchForCount(metric.DurationSketch, metric.Count)
				if sketch == nil || sketch.Collapsed() {
					continue
				}
				grew := 0
				if s.cells[window] == nil {
					s.cells[window] = &latencyHistogram{}
					grew = int(unsafe.Sizeof(latencyHistogram{}))
				}
				// Sketches hold nanoseconds.
				for ns, n := range sketch.Buckets {
					grew += s.cells[window].addCount(ns/1e6, int(n))
				}
				s.count += int(metric.Count)
				s.bytes, bytes = s.bytes+grew, bytes+grew
			}
		}
		// Beside what the rows hold, they share the collector's bound.
		if room := maxPercentileCollectorBytes - c.bytes; bytes > room {
			for _, key := range leastBusy(stored) {
				if bytes <= room/4*3 {
					break
				}
				drop(key)
			}
		}
		return ctx.Err()
	})
	if err != nil {
		// What cannot be read is said where the transactions' series are.
		return ctx.Err()
	}
	if authored && !c.authored {
		c.authored = true
		for key, s := range c.entries {
			if s.node == rca.NodeAction {
				c.drop(key)
			}
		}
		clear(c.dropped)
	}
	// The rows of a streamed protocol are named without what the engine puts
	// before its series' names, so those of two series can share one entry.
	counted := map[string]int{}
	for _, s := range stored {
		counted[rowKey(s.node, s.key[len(s.node)+1:])] += s.results
	}
	for key, s := range stored {
		enough := func(count, results int) bool { return float64(count) >= rca.PercentileMinRowShare*float64(results) }
		row := rowKey(s.node, s.key[len(s.node)+1:])
		rows := c.entries[row]
		if s.node == rca.NodeAction && c.authored || !enough(s.count, s.results) || rows != nil && enough(rows.count, counted[row]) {
			continue
		}
		if rows != nil {
			delete(c.entries, row)
			c.bytes -= rows.bytes
		}
		c.entries[key] = &s.percentileStats
		c.bytes += s.bytes
	}
	c.finish()
	return nil
}

// leastBusy are the keys with the fewest results first.
func leastBusy(stored map[string]*storedPercentiles) []string {
	return slices.SortedFunc(maps.Keys(stored), func(a, b string) int {
		return cmp.Or(cmp.Compare(stored[a].results, stored[b].results), cmp.Compare(b, a))
	})
}

// holding is the window an archived interval lies in, or -1.
func (w *rcaRowWindows) holding(r *IntervalDistributionRecord) int {
	if !(r.WindowSeconds > 0) {
		return -1
	}
	middle := r.Timestamp.UTC().Add(-time.Duration(r.WindowSeconds / 2 * float64(time.Second)))
	index := sort.Search(len(w.native), func(i int) bool { return !w.native[i].end.Before(middle) })
	if index == len(w.native) || !middle.After(w.native[index].start) {
		return -1
	}
	return int(w.of[index])
}
