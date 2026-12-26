package api

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/rca"
)

// maxPercentileCollectorBytes bounds what one archive's percentile collector
// holds; over it the windows widen, and then the least busy give way. A
// variable so tests can reach it.
var maxPercentileCollectorBytes = 64 << 20

// percentileCollector counts, per archived interval, how long each transaction
// took, in the single row pass. The interval distributions already say the p95
// of each interval, but an interval of a second seldom holds the results a
// percentile needs, and percentiles cannot be averaged into wider ones. These
// distributions can be joined. A run that authored no transaction is judged on
// its actions too, so they are counted until an authored transaction appears.
type percentileCollector struct {
	rows      rcaRowWindows
	file      string
	automatic map[string]bool
	authored  bool
	entries   map[string]*percentileStats
	dropped   map[string]bool
	bytes     int
	// peer is the collector of the run this one is compared with
	// (dependencyCollector.peer).
	peer *percentileCollector
}

// percentileStats is one transaction or action, by its series prefix.
type percentileStats struct {
	key, node    string
	count, bytes int
	cells        []*latencyHistogram
	// stored says they are of the interval distributions, not the rows.
	stored bool
}

func newPercentileCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *percentileCollector {
	return &percentileCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, automatic: automaticIterationTransactions(manifest),
		entries: map[string]*percentileStats{}, dropped: map[string]bool{}}
}

func (c *percentileCollector) add(tx *TransactionEvent) {
	if tx.ActionName == "" || tx.Interrupted {
		return
	}
	node := ""
	switch eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) {
	case "transaction":
		node = rca.NodeTransaction
		if !c.authored && !c.automatic[tx.ActionName] {
			c.authored = true
			for key, s := range c.entries {
				if s.node == rca.NodeAction {
					c.drop(key)
				}
			}
			clear(c.dropped)
		}
	case "action":
		if c.authored {
			return
		}
		node = rca.NodeAction
	default:
		return
	}
	window := c.rows.index(tx)
	if window < 0 {
		return
	}
	key := node + "/" + tx.ActionName
	s := c.entries[key]
	if s == nil {
		// What a dropped one had counted is gone, so none may return.
		if c.dropped[key] || len(c.dropped) >= maxDroppedSteps {
			return
		}
		s = &percentileStats{key: key, node: node, cells: make([]*latencyHistogram, len(c.rows.windows))}
		c.entries[key] = s
		c.grow(s, len(s.cells)*int(unsafe.Sizeof(s.cells[0])))
	}
	if s.cells[window] == nil {
		s.cells[window] = &latencyHistogram{}
		c.grow(s, int(unsafe.Sizeof(latencyHistogram{})))
	}
	s.count++
	c.grow(s, s.cells[window].add(timeAnatomyPos(tx.DurationMs)))
	if len(c.entries) > 2*rca.MaxPercentileTransactions || c.bytes > maxPercentileCollectorBytes {
		target := maxPercentileCollectorBytes / 4 * 3
		for c.bytes > target {
			to := c.rows.widen()
			if to == nil {
				break
			}
			c.join(to)
		}
		c.prune(target)
	}
}

func (c *percentileCollector) grow(s *percentileStats, bytes int) {
	s.bytes += bytes
	c.bytes += bytes
}

func (c *percentileCollector) drop(key string) {
	c.bytes -= c.entries[key].bytes
	c.dropped[key] = true
	delete(c.entries, key)
}

func (c *percentileCollector) join(to []int32) {
	c.bytes = 0
	for _, s := range c.entries {
		s.cells = joinHistograms(s.cells, to)
		s.bytes = len(s.cells) * int(unsafe.Sizeof(s.cells[0]))
		for _, h := range s.cells {
			if h != nil {
				s.bytes += int(unsafe.Sizeof(*h)) + cap(*h)*latencyBucketMem
			}
		}
		c.bytes += s.bytes
	}
}

// joinHistograms joins cells by the window each went to, without changing
// them.
func joinHistograms(cells []*latencyHistogram, to []int32) []*latencyHistogram {
	if len(cells) == 0 {
		return nil
	}
	out := make([]*latencyHistogram, to[len(cells)-1]+1)
	for from := 0; from < len(cells); {
		end := from + 1
		for end < len(cells) && to[end] == to[from] {
			end++
		}
		if joined := joinedHistogram(cells[from:end]); len(joined) > 0 {
			out[to[from]] = &joined
		}
		from = end
	}
	return out
}

// joinedHistogram is the counts of all cells together.
func joinedHistogram(cells []*latencyHistogram) latencyHistogram {
	counts := map[int]int{}
	for _, h := range cells {
		if h != nil {
			for _, b := range *h {
				counts[b.bucket()] += b.count()
			}
		}
	}
	out := make(latencyHistogram, 0, len(counts))
	for _, bucket := range slices.Sorted(maps.Keys(counts)) {
		out = out.appendLatency(bucket, counts[bucket])
	}
	return out
}

func (c *percentileCollector) ranked() []*percentileStats {
	return slices.SortedFunc(maps.Values(c.entries), func(a, b *percentileStats) int {
		return cmp.Or(cmp.Compare(b.count, a.count), cmp.Compare(a.key, b.key))
	})
}

// prune keeps the busiest entries, within MaxPercentileTransactions and bytes.
func (c *percentileCollector) prune(bytes int) {
	ordered := c.ranked()
	for i := len(ordered) - 1; i > 0 && (i >= rca.MaxPercentileTransactions || c.bytes > bytes); i-- {
		c.drop(ordered[i].key)
	}
}

func (c *percentileCollector) finish() { c.prune(maxPercentileCollectorBytes) }

// evidence is what the engine tells the shape of a change from, or nil when
// nothing was counted.
func (c *percentileCollector) evidence() *rca.PercentileEvidence {
	c.finish()
	if len(c.entries) == 0 {
		return nil
	}
	out := &rca.PercentileEvidence{Windows: c.rows.stepWindows()}
	for _, s := range c.ranked() {
		out.Series = append(out.Series, rca.PercentileSeries{ID: s.key, Merged: s.merged})
	}
	return out
}

// merged is the distribution of what completed in the marked windows.
func (s *percentileStats) merged(in []bool) rca.Distribution {
	var marked []*latencyHistogram
	for i, h := range s.cells {
		if h != nil && i < len(in) && in[i] {
			marked = append(marked, h)
		}
	}
	joined := joinedHistogram(marked)
	out := make(rca.Distribution, 0, len(joined))
	for i, b := range joined {
		if i > 0 && b.bucket() == joined[i-1].bucket() {
			out[len(out)-1].Count += b.count()
			continue
		}
		out = append(out, rca.DistributionBin{Value: b.value(), Count: b.count()})
	}
	return out
}

// percentileMeasures are the percentiles read from joined windows, each with
// the results a window needs for it.
var percentileMeasures = [...]struct {
	suffix   string
	quantile float64
	need     int
}{{"p50_ms", .5, rca.P50MinSamples}, {"p99_ms", .99, rca.P99MinSamples}}

// rowName is the name its rows have.
func (s *percentileStats) rowName() string {
	name, _ := streamedAction(s.key[len(s.node)+1:])
	return name
}

func (s *percentileStats) first() int {
	return max(slices.IndexFunc(s.cells, func(h *latencyHistogram) bool { return h != nil }), 0)
}

func (c *percentileCollector) needsOf(s *percentileStats, need, maxPoints int) rowNeeds {
	first := s.first()
	counts := make([]int, len(s.cells)-first)
	for i, h := range s.cells[first:] {
		if h != nil {
			counts[i] = h.total()
		}
	}
	return c.rows.needs(first, counts, need, 0, maxPoints)
}

// measure gives a series the points of one percentile, on windows wide enough
// for it in this run and its baseline. Those that hold too few are gaps, or
// kept with their count. It reports how many with results held too few, and
// how many had any.
func (c *percentileCollector) measure(s *percentileStats, series rca.Series, quantile float64, need, maxPoints int, keepThin bool) (out rca.Series, thin, used int) {
	needs := c.needsOf(s, need, maxPoints)
	grid := needs.agree(nil)
	if c.peer != nil {
		if other := c.peer.entries[s.key]; other != nil {
			theirs := c.peer.needsOf(other, need, maxPoints)
			grid = needs.agree(&theirs)
		}
	}
	first := s.first()
	windows, to := c.rows.join(first, grid)
	cells := s.cells[first:]
	if len(windows) < len(to) {
		cells = joinHistograms(cells, to)
	}
	series.Bucket, series.Widths, series.Native = grid.widest, c.rows.levelWidths(grid), 0
	series.Evidence = rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#" + s.node + "=" + s.rowName()}
	if s.stored {
		series.Evidence = rca.EvidenceRef{Kind: "interval", Locator: intervalDistributionsArchiveFileName + "#" + s.node + "=" + s.key[len(s.node)+1:]}
	}
	series.Points = make([]rca.SeriesPoint, len(windows))
	for i, w := range windows {
		series.Points[i].At = w.start
		if i >= len(cells) || cells[i] == nil {
			continue
		}
		n := cells[i].total()
		if used++; n < need {
			if thin++; !keepThin {
				continue
			}
		}
		series.Points[i].Value, series.Points[i].Valid, series.Points[i].Count = cells[i].quantile(quantile), true, int32(n)
	}
	return series, thin, used
}

// long reports whether a series has more intervals from its first result on
// than points, so that averaging would have joined them.
func (c *percentileCollector) long(key string, maxPoints int) bool {
	s := c.entries[key]
	if s == nil || maxPoints <= 0 {
		return false
	}
	first := int32(s.first())
	at := sort.Search(len(c.rows.of), func(i int) bool { return c.rows.of[i] >= first })
	return len(c.rows.of)-at > maxPoints
}

// streamedPrefixes start the names the engine gives a streamed protocol's
// results.
var streamedPrefixes = []string{"child:", "aggregate:"}

// streamedAction is the action a streamed protocol's series is of: the engine
// files those results under child:<action> or aggregate:<action>
// (metricActionDimension), while their rows say <action>.
func streamedAction(name string) (string, bool) {
	for _, prefix := range streamedPrefixes {
		if action, ok := strings.CutPrefix(name, prefix); ok {
			return action, true
		}
	}
	return name, false
}

// rowKey is the key the rows of a series' results are counted under, given its
// node and the rest of its ID.
func rowKey(node, name string) string {
	row, _ := streamedAction(name)
	return node + "/" + row
}

// nameStreamed gives the entries of streamed results the names of their
// series, here and in the run this one is compared with. Rows that two of the
// series could be of say nothing of either.
func (c *percentileCollector) nameStreamed(series []rca.Series) {
	named := map[string][]string{}
	for _, s := range series {
		key, found := strings.CutSuffix(s.ID, "/p95_ms")
		if node, name, _ := strings.Cut(key, "/"); found && (node == rca.NodeAction || node == rca.NodeTransaction) {
			row := rowKey(node, name)
			named[row] = append(named[row], key)
		}
	}
	for row, keys := range named {
		if len(keys) != 1 || keys[0] == row {
			continue
		}
		for _, collector := range []*percentileCollector{c, c.peer} {
			if collector == nil || collector.entries[row] == nil || collector.entries[keys[0]] != nil {
				continue
			}
			s := collector.entries[row]
			delete(collector.entries, row)
			s.key = keys[0]
			collector.entries[s.key] = s
		}
	}
}

// percentileSeries refines the run's latency series with its rows and adds the
// p50 and p99 of each transaction as detail. A p95's thin intervals become
// gaps, or stay when most are thin (rca.GapThinWindows): its onset is then
// sharper than wider windows would place it, and it is only in doubt when no
// window of up to a minute would hold enough either. One longer than its
// budget, which averaged its percentiles, is read from the rows on wider
// windows instead, and so is that of the run it is compared with: the p95 of a
// few results is lower than that of many. series and detail are changed in place.
func (c *percentileCollector) percentileSeries(series []rca.Series, detail [][]rca.Series, levels []rca.LoadLevel, maxPoints int) ([]rca.Series, []rca.Limitation) {
	c.finish()
	if c.peer != nil {
		c.peer.finish()
	}
	c.nameStreamed(series)
	rowPoints := rowSeriesPoints(len(percentileMeasures) * len(c.entries))
	gaps, gapped, kept, doubted, sparse, unknown := 0, 0, 0, 0, 0, 0
	var out []rca.Series
	refine := func(s *rca.Series, enough bool) {
		if n := rca.GapThinWindows(s, levels); n > 0 {
			gaps, gapped = gaps+n, gapped+1
		} else if s.Thin {
			kept++
			if s.Thin = !enough; s.Thin {
				doubted++
			}
		}
	}
	for _, group := range detail {
		for i := range group {
			if strings.HasSuffix(group[i].ID, "/p95_ms") {
				refine(&group[i], true)
			}
		}
	}
	for i := range series {
		s := &series[i]
		key, found := strings.CutSuffix(s.ID, "/p95_ms")
		if !found || !strings.HasPrefix(key, rca.NodeTransaction+"/") && !strings.HasPrefix(key, rca.NodeAction+"/") {
			continue
		}
		stats := c.entries[key]
		counted := 0
		for _, p := range s.Points {
			counted += int(p.Count)
		}
		if counted == 0 {
			continue
		}
		if stats == nil || float64(stats.count) < rca.PercentileMinRowShare*float64(counted) {
			// The rows are not all there.
			unknown++
			refine(s, false)
			continue
		}
		pooled, thin, used := c.measure(stats, *s, .95, rca.P95MinSamples, maxPoints, true)
		enough := used > 0 && float64(thin) <= rca.ThinSeriesShare*float64(used)
		if enough && (s.Native > 0 || c.long(key, maxPoints) || c.peer != nil && c.peer.long(key, maxPoints)) {
			*s = pooled
		}
		refine(s, enough)
		for _, m := range percentileMeasures {
			template := rca.Series{ID: key + "/" + m.suffix, Kind: rca.SeriesLatency, Unit: "ms", Observation: rca.ObservationInterval, ClockUncertainty: s.ClockUncertainty, Role: rca.RoleDetail,
				Nodes: []string{percentileNode(stats)}}
			built, thin, used := c.measure(stats, template, m.quantile, m.need, rowPoints, false)
			if thin == used {
				sparse++
				continue
			}
			out = append(out, built)
		}
	}
	var limitations []rca.Limitation
	if gaps > 0 || kept > 0 || sparse > 0 {
		var parts []string
		if gaps > 0 {
			parts = append(parts, fmt.Sprintf("%d windows of %d p95 series held fewer than %d results and are gaps", gaps, gapped, rca.P95MinSamples))
		}
		if kept > 0 {
			parts = append(parts, fmt.Sprintf("%d p95 series held fewer than %d results in most intervals and were judged as they are", kept, rca.P95MinSamples))
		}
		if doubted > 0 {
			parts = append(parts, fmt.Sprintf("%d of those would on wider windows too, or their results are not all in the archive's rows, so the confidence in what explains them is at most medium", doubted))
		}
		if sparse > 0 {
			parts = append(parts, fmt.Sprintf("%d series of a p50 (%d results in a window) or p99 (%d) could not be read in any window", sparse, rca.P50MinSamples, rca.P99MinSamples))
		}
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationThinBuckets, Detail: strings.Join(parts, "; ")})
	}
	if unknown > 0 {
		limitations = append(limitations, rca.Limitation{Code: rca.LimitationPercentilesUnavailable, Detail: fmt.Sprintf("the archive's rows do not hold all results of %d transactions, or they were among the least busy, so their p50 and p99 and the shape of their changes are not known", unknown)})
	}
	if c.rows.width > c.rows.base {
		limitations = append(limitations, rca.Limitation{Code: limitationRowWindowsWidened, Detail: fmt.Sprintf("transactions' percentiles were counted on windows of %s instead of %s, to stay within the collector's memory bound", c.rows.width, c.rows.base)})
	}
	return out, limitations
}

func percentileNode(s *percentileStats) string {
	name, _ := streamedAction(s.key[len(s.node)+1:])
	if s.node == rca.NodeAction {
		return rca.ActionNodeID(name)
	}
	return rca.TransactionNodeID(name)
}
