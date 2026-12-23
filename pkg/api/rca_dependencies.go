package api

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Dependency limitations: dependencies whose series are not judged because
// others are busier or the series budget ran out, and dependencies that were
// not measured at all.
const (
	limitationDependencySeriesCut     = "dependency_series_cut"
	limitationDependencyCandidatesCut = "dependency_candidates_cut"
)

// maxDependencyCollectorBytes bounds what one archive's dependency collector
// holds; the least busy candidates give way. A variable so tests can reach it.
var maxDependencyCollectorBytes = 64 << 20

// networkPhases are the archived request timings that can slow a call
// before the dependency answers.
var networkPhases = [...]struct {
	suffix, kind string
	value        func(*TransactionEvent) float64
}{
	{"dns_ms", signatures.KindDNS, func(tx *TransactionEvent) float64 { return tx.DNSMs }},
	{"connect_ms", signatures.KindConnect, func(tx *TransactionEvent) float64 { return tx.ConnectMs }},
	{"tls_ms", signatures.KindTLS, func(tx *TransactionEvent) float64 { return tx.TLSMs }},
}

// rcaRowWindows places archived rows in the run's interval windows, on the
// clock its transaction series use. A row's timestamp is its start. Live
// interval distributions count a result when it completes, so beside them a
// row belongs to the window it ended in; distributions rebuilt from rows
// count it where it started. Mixing the two would put a long request's
// dependency evidence ahead of the symptom it is part of.
type rcaRowWindows struct {
	windows    []intervalWindow
	completion bool
}

func newRCARowWindows(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) rcaRowWindows {
	ordered := slices.Clone(summaries)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Timestamp.Before(ordered[j].Timestamp) })
	return rcaRowWindows{windows: archiveIntervalWindows(ordered),
		completion: manifest.IntervalDistributionsFile != "" && manifest.IntervalDistributionsSource == intervalDistributionSourceNative}
}

// index is the window a row falls in, or -1.
func (w rcaRowWindows) index(tx *TransactionEvent) int {
	at := tx.Timestamp.UTC()
	if w.completion {
		span := min(max(timeAnatomyPos(tx.DurationMs), timeAnatomyPos(tx.ElapsedMs)), timeAnatomyMaxSpanMs)
		at = at.Add(time.Duration(timeAnatomyMsToNs(span)))
	}
	index := sort.Search(len(w.windows), func(i int) bool { return !w.windows[i].end.Before(at) })
	if index == len(w.windows) || !at.After(w.windows[index].start) {
		return -1
	}
	return index
}

// latencyHistogram counts millisecond values on buckets 1% apart, so a
// quantile is within 0.5% of the value at its rank. It holds only the buckets
// used, in order; bucket 0 is zero.
type latencyHistogram []latencyBucket

type latencyBucket struct {
	bucket uint16
	count  uint32
}

const (
	latencyHistogramBase  = 0.01
	latencyHistogramRatio = 1.01
)

// add counts a value and returns the bytes the histogram grew by.
func (h *latencyHistogram) add(ms float64) int {
	bucket := uint16(0)
	if ms > latencyHistogramBase {
		bucket = uint16(min(max(math.Round(math.Log(ms/latencyHistogramBase)/math.Log(latencyHistogramRatio)), 1), math.MaxUint16))
	}
	i, found := slices.BinarySearchFunc(*h, bucket, func(b latencyBucket, target uint16) int { return cmp.Compare(b.bucket, target) })
	if found {
		(*h)[i].count++
		return 0
	}
	before := cap(*h)
	*h = slices.Insert(*h, i, latencyBucket{bucket: bucket, count: 1})
	return (cap(*h) - before) * int(unsafe.Sizeof(latencyBucket{}))
}

func (h latencyHistogram) total() int {
	n := 0
	for _, b := range h {
		n += int(b.count)
	}
	return n
}

// quantile interpolates between the two values around rank q*(n-1).
func (h latencyHistogram) quantile(q float64) float64 {
	n := h.total()
	if n == 0 {
		return 0
	}
	at := func(rank int) float64 {
		seen := 0
		for _, b := range h {
			if seen += int(b.count); seen > rank {
				if b.bucket == 0 {
					return 0
				}
				return latencyHistogramBase * math.Pow(latencyHistogramRatio, float64(b.bucket))
			}
		}
		return 0
	}
	rank := q * float64(n-1)
	lower := int(rank)
	low, high := at(lower), at(min(lower+1, n-1))
	return low + (rank-float64(lower))*(high-low)
}

// dependencyCollector measures each dependency the run's requests reached,
// per archived interval: server time (time to first byte less connection
// set-up), total time, error rate, throughput, and mean DNS, connect and TLS
// time over the requests that spent any. Only action rows count: a
// transaction row copies its source action's dependency and phase times, so
// taking it too would count one request twice.
type dependencyCollector struct {
	rows         rcaRowWindows
	file         string
	dependencies map[string]*dependencyStats
	// dropped are candidates that gave way to busier ones; what they had
	// counted is gone, so they are not started again.
	dropped map[string]bool
	// overflow says requests reached dependencies beyond the candidates.
	overflow bool
	bytes    int
}

type dependencyStats struct {
	label    string
	requests int
	bytes    int
	cells    []*dependencyCell
}

type dependencyCell struct {
	requests, errors int
	server, total    latencyHistogram
	phaseSums        [len(networkPhases)]float64
	phaseCounts      [len(networkPhases)]int
}

func newDependencyCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *dependencyCollector {
	return &dependencyCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, dependencies: map[string]*dependencyStats{}, dropped: map[string]bool{}}
}

func (c *dependencyCollector) add(tx *TransactionEvent) {
	if tx.DependencyTarget == "" || eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) != "action" {
		return
	}
	index := c.rows.index(tx)
	if index < 0 {
		return
	}
	label := rca.DependencyLabel(tx.DependencyType, tx.DependencyTarget)
	d := c.dependencies[label]
	if d == nil {
		if c.dropped[label] {
			return
		}
		if len(c.dependencies)+len(c.dropped) >= rca.MaxDependencyCandidates {
			c.overflow = true
			return
		}
		d = &dependencyStats{label: label, cells: make([]*dependencyCell, len(c.rows.windows))}
		c.dependencies[label] = d
		c.grow(d, len(d.cells)*int(unsafe.Sizeof(d.cells[0])))
	}
	cell := d.cells[index]
	if cell == nil {
		cell = &dependencyCell{}
		d.cells[index] = cell
		c.grow(d, int(unsafe.Sizeof(*cell)))
	}
	d.requests++
	cell.requests++
	if !tx.Success {
		cell.errors++
	}
	split := archiveRequestPhaseSplitOf(tx)
	c.grow(d, cell.total.add(split.Duration))
	// Without a first byte the server's time is unknown, not zero.
	if split.Observed&timeAnatomyObservedTTFB != 0 {
		c.grow(d, cell.server.add(split.Parts[timeAnatomyPhaseServer]))
	}
	for i, phase := range networkPhases {
		if value := timeAnatomyPos(phase.value(tx)); value > 0 {
			cell.phaseSums[i] += value
			cell.phaseCounts[i]++
		}
	}
	if c.bytes > maxDependencyCollectorBytes {
		c.prune()
	}
}

func (c *dependencyCollector) grow(d *dependencyStats, bytes int) {
	d.bytes += bytes
	c.bytes += bytes
}

// busiest lists the dependencies by requests, then label.
func (c *dependencyCollector) busiest() []*dependencyStats {
	out := make([]*dependencyStats, 0, len(c.dependencies))
	for _, d := range c.dependencies {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b *dependencyStats) int {
		return cmp.Or(cmp.Compare(b.requests, a.requests), cmp.Compare(a.label, b.label))
	})
	return out
}

// prune drops the least busy dependencies until a quarter of the memory
// bound is free, always keeping the busiest.
func (c *dependencyCollector) prune() {
	ordered := c.busiest()
	for i := len(ordered) - 1; i > 0 && c.bytes > maxDependencyCollectorBytes/4*3; i-- {
		c.bytes -= ordered[i].bytes
		c.dropped[ordered[i].label] = true
		delete(c.dependencies, ordered[i].label)
	}
}

// series are the busiest dependencies' series, the busiest first: those that
// can be a cause, apart from the detail that describes them.
func (c *dependencyCollector) series() (causes, detail []rca.Series, limitations []rca.Limitation) {
	ordered := c.busiest()
	if len(ordered) > rca.MaxDependencies {
		limitations = append(limitations, rca.Limitation{Code: limitationDependencySeriesCut, Detail: fmt.Sprintf("the %d busiest of %d dependencies were judged", rca.MaxDependencies, len(ordered))})
		ordered = ordered[:rca.MaxDependencies]
	}
	if c.overflow {
		limitations = append(limitations, rca.Limitation{Code: limitationDependencyCandidatesCut, Detail: fmt.Sprintf("requests reached more than %d dependencies; those first reached after that many were not measured", rca.MaxDependencyCandidates)})
	}
	if n := len(c.dropped); n > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationDependencyCandidatesCut, Detail: fmt.Sprintf("%d of the least busy dependencies were not measured, to stay within the collector's memory bound", n)})
	}
	for _, d := range ordered {
		for _, measure := range dependencyMeasures {
			s, seen := c.measure(d, measure)
			switch {
			case !seen:
			case measure.role == rca.RoleDetail:
				detail = append(detail, s)
			default:
				causes = append(causes, s)
			}
		}
	}
	return causes, detail, limitations
}

// dependencyMeasure is one series a dependency gives. value reports false for
// a gap; seconds is the window's width.
type dependencyMeasure struct {
	suffix, kind, measures, unit, role string
	value                              func(cell *dependencyCell, seconds float64) (float64, bool)
}

var dependencyMeasures = func() []dependencyMeasure {
	p95 := func(of func(*dependencyCell) latencyHistogram) func(*dependencyCell, float64) (float64, bool) {
		return func(cell *dependencyCell, _ float64) (float64, bool) {
			h := of(cell)
			return h.quantile(.95), h.total() >= rca.DependencyMinRequests
		}
	}
	out := []dependencyMeasure{
		{"server_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, p95(func(cell *dependencyCell) latencyHistogram { return cell.server })},
		{"error_rate", rca.SeriesErrorRate, signatures.KindDownstreamErrors, "%", rca.RoleCause, func(cell *dependencyCell, _ float64) (float64, bool) {
			return float64(cell.errors) / float64(max(cell.requests, 1)) * 100, cell.requests >= rca.DependencyMinRequests
		}},
	}
	for i, phase := range networkPhases {
		// An interval where every connection was reused is a gap.
		out = append(out, dependencyMeasure{phase.suffix, rca.SeriesLatency, phase.kind, "ms", rca.RoleCause, func(cell *dependencyCell, _ float64) (float64, bool) {
			return cell.phaseSums[i] / float64(max(cell.phaseCounts[i], 1)), cell.phaseCounts[i] > 0
		}})
	}
	return append(out,
		dependencyMeasure{"total_ms", rca.SeriesLatency, "", "ms", rca.RoleDetail, p95(func(cell *dependencyCell) latencyHistogram { return cell.total })},
		// Few requests, or none, are a throughput like any other.
		dependencyMeasure{"throughput", rca.SeriesThroughput, "", "1/s", rca.RoleDetail, func(cell *dependencyCell, seconds float64) (float64, bool) {
			return float64(cell.requests) / seconds, true
		}})
}()

// measure builds one series of a dependency, and whether any interval had a
// value. A dependency first reached part way through starts there.
func (c *dependencyCollector) measure(d *dependencyStats, m dependencyMeasure) (rca.Series, bool) {
	s := rca.Series{
		ID: rca.NodeDependency + "/" + d.label + "/" + m.suffix, Kind: m.kind, Unit: m.unit, Observation: rca.ObservationInterval,
		Measures: m.measures, Role: m.role, Nodes: []string{rca.DependencyNodeID(d.label)},
		Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#dependency=" + d.label},
	}
	if len(c.rows.windows) > 0 {
		s.Bucket = c.rows.windows[0].end.Sub(c.rows.windows[0].start)
	}
	first := slices.IndexFunc(d.cells, func(cell *dependencyCell) bool { return cell != nil })
	if first < 0 {
		return s, false
	}
	seen := false
	s.Points = make([]rca.SeriesPoint, 0, len(d.cells)-first)
	for i, cell := range d.cells[first:] {
		window := c.rows.windows[first+i]
		if cell == nil {
			cell = &dependencyCell{}
		}
		point := rca.SeriesPoint{At: window.start}
		if value, ok := m.value(cell, window.end.Sub(window.start).Seconds()); ok {
			point.Value, point.Valid, seen = value, true, true
		}
		s.Points = append(s.Points, point)
	}
	return s, seen
}

// rcaYieldingSeries reports whether a series takes only the room the series
// budget leaves: joint action-dimension slices and detail series, on which no
// conclusion rests.
func rcaYieldingSeries(s rca.Series) bool {
	return s.Role == rca.RoleDetail || strings.HasPrefix(s.ID, rca.SeriesJointPrefix)
}

// rcaPrimarySeries counts the series that do not yield.
func rcaPrimarySeries(series []rca.Series) int {
	count := 0
	for _, s := range series {
		if !rcaYieldingSeries(s) {
			count++
		}
	}
	return count
}

// trimRCAYieldingSeries drops detail series and then joint slices, the last
// of each first, until at most limit series remain. It returns what it
// dropped.
func trimRCAYieldingSeries(series []rca.Series, limit int) (kept, dropped []rca.Series) {
	for _, detail := range []bool{true, false} {
		excess := len(series) - limit
		if excess <= 0 {
			break
		}
		out := make([]rca.Series, 0, len(series))
		for _, s := range slices.Backward(series) {
			if excess > 0 && rcaYieldingSeries(s) && (s.Role == rca.RoleDetail) == detail {
				excess--
				dropped = append(dropped, s)
				continue
			}
			out = append(out, s)
		}
		slices.Reverse(out)
		series = out
	}
	return series, dropped
}

// rcaYieldedLimitations say which series gave way within the series budget.
func rcaYieldedLimitations(dropped []rca.Series) []rca.Limitation {
	joint, dependencies, actions, failures := 0, 0, 0, 0
	for _, s := range dropped {
		switch {
		case strings.HasPrefix(s.ID, rca.SeriesJointPrefix):
			joint++
		case strings.HasPrefix(s.ID, rca.NodeDependency+"/"):
			dependencies++
		case s.Evidence.Kind == "archive_row":
			failures++
		case strings.HasPrefix(s.ID, rca.NodeAction+"/"):
			actions++
		}
	}
	var out []rca.Limitation
	if joint > 0 {
		out = append(out, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("%d joint action-dimension series gave way to other evidence within the series budget", joint)})
	}
	if dependencies > 0 {
		out = append(out, rca.Limitation{Code: limitationDependencySeriesCut, Detail: fmt.Sprintf("%d dependency detail series (total time, throughput) gave way within the series budget", dependencies)})
	}
	if failures > 0 {
		out = append(out, rca.Limitation{Code: limitationErrorClassSeriesCut, Detail: fmt.Sprintf("%d series of kinds of failure and of successful requests gave way within the series budget", failures)})
	}
	if actions > 0 {
		out = append(out, rca.Limitation{Code: limitationActionDetailCut, Detail: fmt.Sprintf("%d action detail series gave way within the series budget", actions)})
	}
	return out
}
