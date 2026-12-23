package api

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Dependency limitations: dependencies whose series are not judged because
// others are busier or the series budget ran out, and dependencies that were
// not measured at all.
const (
	limitationDependencySeriesCut     = "dependency_series_cut"
	limitationDependencyCandidatesCut = "dependency_candidates_cut"
	// limitationDependencyDetailCut: series that only describe a dependency
	// were left out; no conclusion rests on them.
	limitationDependencyDetailCut = "dependency_series_detail_cut"
	// limitationDependencySparse: dependencies with too few requests for a
	// percentile or an error rate even on the widest windows.
	limitationDependencySparse = "dependency_requests_sparse"
	// limitationRowWindowsWidened: rows were counted on wider windows than the
	// archive's, to stay within a collector's memory bound.
	limitationRowWindowsWidened = "row_windows_widened"
	// Response sizes, or whether connections were new, were not recorded.
	limitationByteEvidenceMissing    = "byte_evidence_missing"
	limitationConnectionClassUnknown = "connection_class_unknown"
)

// maxDependencyCollectorBytes bounds what one archive's dependency collector
// holds. Over it the total-time detail goes first, then the windows widen,
// and only then do the least busy candidates give way. A variable so tests can
// reach it.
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

// latencyHistogram counts millisecond values on buckets 1% apart, so a
// quantile is within 0.5% of the value at its rank. It holds only the buckets
// used, in order, each packed into four bytes: the bucket above its count.
// Bucket 0 is zero; the last holds everything from about two hours up.
type latencyHistogram []latencyBucket

type latencyBucket uint32

const (
	latencyHistogramBase  = 0.01
	latencyHistogramRatio = 1.01

	latencyCountBits = 21
	latencyMaxCount  = 1<<latencyCountBits - 1
	latencyMaxBucket = 1<<(32-latencyCountBits) - 1
	latencyBucketMem = int(unsafe.Sizeof(latencyBucket(0)))
)

func packLatency(bucket, count int) latencyBucket {
	return latencyBucket(bucket<<latencyCountBits | min(count, latencyMaxCount))
}

func (b latencyBucket) bucket() int { return int(b >> latencyCountBits) }
func (b latencyBucket) count() int  { return int(b & latencyMaxCount) }

// add counts a value and returns the bytes the histogram grew by.
func (h *latencyHistogram) add(ms float64) int {
	bucket := 0
	if ms > latencyHistogramBase {
		bucket = int(min(max(math.Round(math.Log(ms/latencyHistogramBase)/math.Log(latencyHistogramRatio)), 1), latencyMaxBucket))
	}
	i, found := slices.BinarySearchFunc(*h, bucket, func(b latencyBucket, target int) int { return cmp.Compare(b.bucket(), target) })
	if found {
		(*h)[i] = packLatency(bucket, (*h)[i].count()+1)
		return 0
	}
	before := cap(*h)
	*h = slices.Insert(*h, i, packLatency(bucket, 1))
	return (cap(*h) - before) * latencyBucketMem
}

// joined is both histograms' counts together.
func (h latencyHistogram) joined(other latencyHistogram) latencyHistogram {
	if len(h) == 0 || len(other) == 0 {
		if len(h) == 0 {
			h = other
		}
		return slices.Clone(h)
	}
	out := make(latencyHistogram, 0, len(h)+len(other))
	i, j := 0, 0
	for i < len(h) || j < len(other) {
		switch {
		case j == len(other) || i < len(h) && h[i].bucket() < other[j].bucket():
			out = append(out, h[i])
			i++
		case i == len(h) || other[j].bucket() < h[i].bucket():
			out = append(out, other[j])
			j++
		default:
			out = append(out, packLatency(h[i].bucket(), h[i].count()+other[j].count()))
			i, j = i+1, j+1
		}
	}
	return slices.Clip(slices.Clone(out))
}

func (h latencyHistogram) total() int {
	n := 0
	for _, b := range h {
		n += b.count()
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
			if seen += b.count(); seen > rank {
				if b.bucket() == 0 {
					return 0
				}
				return latencyHistogramBase * math.Pow(latencyHistogramRatio, float64(b.bucket()))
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
// time over the requests that spent any; and what the client saw besides:
// retries, throttled attempts, response sizes, protocol fallbacks and new
// connections. Only action rows count: a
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
	// totalsCut says the total-time distributions gave way.
	totalsCut bool
	bytes     int
	// peer is the collector of the run this one is compared with: both count
	// a series on the wider of the widths they need, as percentiles of few
	// and of many requests differ by themselves.
	peer *dependencyCollector
}

type dependencyStats struct {
	label    string
	requests int
	bytes    int
	cells    []*dependencyCell
	// sized are the successful requests with a measured response size, per
	// contract, and unsized those of a protocol that measures it without one.
	sized   [len(rcaByteContracts)]int
	unsized int
	// connected are the requests of a protocol that holds connections, and
	// unclassed those of them whose connection is not known.
	connected, unclassed int
}

// contract is the byte contract most of the dependency's sizes are in.
func (d *dependencyStats) contract() int {
	best := 0
	for i, n := range d.sized {
		if n > d.sized[best] {
			best = i
		}
	}
	return best
}

type dependencyCell struct {
	requests, errors int
	server, total    latencyHistogram
	phaseSums        [len(networkPhases)]float64
	phaseCounts      [len(networkPhases)]int
	// attempted are the requests whose attempts the engine recorded, and
	// attempts, retries and throttled what they add up to.
	attempted, attempts, retries, throttled int
	// bytes and sized are the successful requests' response bytes and their
	// number, per byte contract.
	bytes [len(rcaByteContracts)]int64
	sized [len(rcaByteContracts)]int
	// versioned requests recorded their HTTP version; fellBack of them did
	// not get the one asked for.
	versioned, fellBack int
	// opened and reused are the requests whose connection is known.
	opened, reused int
}

// rcaByteContracts are the measured byte contracts. Each counts something
// else, so sizes are only ever averaged within one.
var rcaByteContracts = [...]string{protocol.ByteEvidenceHTTPBody, protocol.ByteEvidenceGRPCUncompressedPayload, protocol.ByteEvidenceWebSocketApplicationPayload}

func newDependencyCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *dependencyCollector {
	return &dependencyCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, dependencies: map[string]*dependencyStats{}, dropped: map[string]bool{}}
}

func (c *dependencyCollector) add(tx *TransactionEvent) {
	// The engine marks failures the target did not cause: a stopping VUser, or
	// the generator's own limits.
	if tx.DependencyTarget == "" || tx.Interrupted || eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) != "action" {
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
	if !c.totalsCut {
		c.grow(d, cell.total.add(split.Duration))
	}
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
	d.observe(cell, tx)
	if c.bytes > maxDependencyCollectorBytes {
		c.relieve()
	}
}

// join adds another window's counts to the cell's.
func (cell *dependencyCell) join(other *dependencyCell) {
	cell.requests += other.requests
	cell.errors += other.errors
	cell.server, cell.total = cell.server.joined(other.server), cell.total.joined(other.total)
	for i := range networkPhases {
		cell.phaseSums[i] += other.phaseSums[i]
		cell.phaseCounts[i] += other.phaseCounts[i]
	}
	cell.attempted += other.attempted
	cell.attempts += other.attempts
	cell.retries += other.retries
	cell.throttled += other.throttled
	for i := range rcaByteContracts {
		cell.bytes[i] += other.bytes[i]
		cell.sized[i] += other.sized[i]
	}
	cell.versioned += other.versioned
	cell.fellBack += other.fellBack
	cell.opened += other.opened
	cell.reused += other.reused
}

// joinCells joins cells by the window each went to, without changing them.
func joinCells(cells []*dependencyCell, to []int32) []*dependencyCell {
	if len(cells) == 0 {
		return nil
	}
	out := make([]*dependencyCell, to[len(cells)-1]+1)
	for i, cell := range cells {
		if cell == nil {
			continue
		}
		into := out[to[i]]
		if into == nil {
			joined := *cell
			joined.server, joined.total = slices.Clone(cell.server), slices.Clone(cell.total)
			out[to[i]] = &joined
			continue
		}
		into.join(cell)
	}
	return out
}

// size is what a dependency holds in memory.
func (d *dependencyStats) size() int {
	bytes := cap(d.cells) * int(unsafe.Sizeof(d.cells[0]))
	for _, cell := range d.cells {
		if cell != nil {
			bytes += int(unsafe.Sizeof(*cell)) + (cap(cell.server)+cap(cell.total))*latencyBucketMem
		}
	}
	return bytes
}

// relieve frees a quarter of the memory bound, the least load-bearing first:
// the total-time detail, then resolution in time, then whole dependencies.
func (c *dependencyCollector) relieve() {
	target := maxDependencyCollectorBytes / 4 * 3
	resize := func(change func(*dependencyStats)) {
		c.bytes = 0
		for _, d := range c.dependencies {
			change(d)
			d.bytes = d.size()
			c.bytes += d.bytes
		}
	}
	if !c.totalsCut {
		c.totalsCut = true
		resize(func(d *dependencyStats) {
			for _, cell := range d.cells {
				if cell != nil {
					cell.total = nil
				}
			}
		})
	}
	for c.bytes > target {
		to := c.rows.widen()
		if to == nil {
			break
		}
		resize(func(d *dependencyStats) { d.cells = joinCells(d.cells, to) })
	}
	c.prune()
}

// observe counts what the client saw of a request besides its timing.
func (d *dependencyStats) observe(cell *dependencyCell, tx *TransactionEvent) {
	// Attempts are the engine's, retries of the whole action. AttemptCount
	// counts HTTP attempts inside one of them and is never added to it.
	if tx.Attempts > 0 {
		cell.attempted++
		cell.attempts += tx.Attempts
		cell.retries += tx.Attempts - 1
		cell.throttled += min(max(tx.ThrottledAttempts, 0), tx.Attempts)
	}
	_, transfers := protocol.ExpectedByteEvidenceForProtocol(tx.DependencyType)
	evidence := strings.TrimSpace(tx.ByteEvidence)
	if tx.Success {
		if i := slices.Index(rcaByteContracts[:], evidence); i >= 0 {
			cell.bytes[i] += max(tx.BytesReceived, 0)
			cell.sized[i]++
			d.sized[i]++
		} else if transfers && evidence != protocol.ByteEvidenceNone {
			d.unsized++
		}
	}
	if tx.HTTPVersion != "" {
		cell.versioned++
		if tx.HTTPVersionFallback != "" {
			cell.fellBack++
		}
	}
	class, _ := timeAnatomyConnectionClass(tx)
	switch class {
	case timeAnatomyConnectionNew:
		cell.opened++
	case timeAnatomyConnectionReused:
		cell.reused++
	default:
		if transfers {
			d.unclassed++
		}
	}
	if transfers || class != timeAnatomyConnectionUnknown {
		d.connected++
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
		limitations = append(limitations, rca.Limitation{Code: limitationDependencyCandidatesCut, Detail: fmt.Sprintf("%d dependencies, the least busy, were not measured at all, although the run called them: even on windows of %s the others filled the collector's memory bound", n, c.rows.width)})
	}
	if c.totalsCut {
		limitations = append(limitations, rca.Limitation{Code: limitationDependencyDetailCut, Detail: "the dependencies' total time gave way to their server time within the collector's memory bound"})
	}
	if c.rows.width > c.rows.base {
		limitations = append(limitations, rca.Limitation{Code: limitationRowWindowsWidened, Detail: fmt.Sprintf("dependencies were measured on windows of %s instead of %s, to stay within the collector's memory bound", c.rows.width, c.rows.base)})
	}
	unsized, sizeless, unclassed, sparse := 0, 0, 0, 0
	for _, d := range ordered {
		if d.unsized > 0 {
			unsized += d.unsized
			sizeless++
		}
		// Most connections unknown: the rest say nothing about them.
		connectionsUnknown := 2*d.unclassed > d.connected
		if connectionsUnknown {
			unclassed++
		}
		if _, share := c.widthOf(d, dependencyErrorRate); share < 0.5 {
			sparse++
		}
		joined := map[time.Duration]dependencyWindows{}
		for _, measure := range dependencyMeasures {
			if c.totalsCut && measure.suffix == dependencyTotalSuffix {
				continue
			}
			if connectionsUnknown && measure.suffix == rca.SeriesNewConnections {
				continue
			}
			s, seen := c.measure(d, measure, joined)
			switch {
			case !seen:
			case measure.role == rca.RoleDetail:
				detail = append(detail, s)
			default:
				causes = append(causes, s)
			}
		}
	}
	if sparse > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationDependencySparse, Detail: fmt.Sprintf("%d dependencies had fewer than %d requests in most windows, however wide, so changes of their server time and error rate may be missed", sparse, rca.DependencyMinRequests)})
	}
	if sizeless > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationByteEvidenceMissing, Detail: fmt.Sprintf("%d successful requests to %d dependencies recorded no measured response size and are not in their mean response size", unsized, sizeless)})
	}
	if unclassed > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationConnectionClassUnknown, Detail: fmt.Sprintf("%d dependencies did not record for most requests whether the connection was new or reused, so how many opened one is not judged", unclassed)})
	}
	return causes, detail, limitations
}

const (
	dependencyTotalSuffix = "total_ms"
	dependencyErrorRate   = "error_rate"
)

// dependencyMeasure is one series a dependency gives. count is how many
// requests a window's value rests on, and need how many it takes, 0 when any
// window has a value; fewer is a gap. seconds is the window's width.
type dependencyMeasure struct {
	suffix, kind, measures, unit, role string
	need                               int
	count                              func(d *dependencyStats, cell *dependencyCell) int
	value                              func(d *dependencyStats, cell *dependencyCell, seconds float64) float64
}

var dependencyMeasures = func() []dependencyMeasure {
	const need = rca.DependencyMinRequests
	of := func(count func(*dependencyCell) int) func(*dependencyStats, *dependencyCell) int {
		return func(_ *dependencyStats, cell *dependencyCell) int { return count(cell) }
	}
	percent := func(n, of func(*dependencyCell) int) func(*dependencyStats, *dependencyCell, float64) float64 {
		return func(_ *dependencyStats, cell *dependencyCell, _ float64) float64 {
			return float64(n(cell)) / float64(max(of(cell), 1)) * 100
		}
	}
	server := func(cell *dependencyCell) latencyHistogram { return cell.server }
	total := func(cell *dependencyCell) latencyHistogram { return cell.total }
	p95 := func(suffix, kind, role string, histogram func(*dependencyCell) latencyHistogram) dependencyMeasure {
		return dependencyMeasure{suffix, rca.SeriesLatency, kind, "ms", role, need,
			of(func(cell *dependencyCell) int { return histogram(cell).total() }),
			func(_ *dependencyStats, cell *dependencyCell, _ float64) float64 {
				return histogram(cell).quantile(.95)
			}}
	}
	requests := func(cell *dependencyCell) int { return cell.requests }
	out := []dependencyMeasure{
		p95("server_ms", signatures.KindDownstreamLatency, rca.RoleCause, server),
		{dependencyErrorRate, rca.SeriesErrorRate, signatures.KindDownstreamErrors, "%", rca.RoleCause, need, of(requests),
			percent(func(cell *dependencyCell) int { return cell.errors }, requests)},
	}
	for i, phase := range networkPhases {
		// An interval where every connection was reused is a gap.
		out = append(out, dependencyMeasure{phase.suffix, rca.SeriesLatency, phase.kind, "ms", rca.RoleCause, 1,
			of(func(cell *dependencyCell) int { return cell.phaseCounts[i] }),
			func(_ *dependencyStats, cell *dependencyCell, _ float64) float64 {
				return cell.phaseSums[i] / float64(max(cell.phaseCounts[i], 1))
			}})
	}
	attempted := func(cell *dependencyCell) int { return cell.attempted }
	attempts := func(cell *dependencyCell) int { return cell.attempts }
	versioned := func(cell *dependencyCell) int { return cell.versioned }
	classed := func(cell *dependencyCell) int { return cell.opened + cell.reused }
	return append(out,
		dependencyMeasure{"retry_rate", rca.SeriesClient, signatures.KindRetries, rca.SeriesUnitPer100Requests, rca.RoleCause, need, of(attempted),
			percent(func(cell *dependencyCell) int { return cell.retries }, attempted)},
		dependencyMeasure{"throttled_rate", rca.SeriesClient, signatures.KindRateLimit, "%", rca.RoleCause, need, of(attempts),
			percent(func(cell *dependencyCell) int { return cell.throttled }, attempts)},
		dependencyMeasure{"response_bytes", rca.SeriesClient, signatures.KindPayloadSize, "bytes", rca.RoleCause, need,
			func(d *dependencyStats, cell *dependencyCell) int { return cell.sized[d.contract()] },
			func(d *dependencyStats, cell *dependencyCell, _ float64) float64 {
				i := d.contract()
				return float64(cell.bytes[i]) / float64(max(cell.sized[i], 1))
			}},
		dependencyMeasure{"fallback_rate", rca.SeriesClient, "", "%", rca.RoleDetail, need, of(versioned),
			percent(func(cell *dependencyCell) int { return cell.fellBack }, versioned)},
		dependencyMeasure{rca.SeriesNewConnections, rca.SeriesClient, "", "%", rca.RoleDetail, need, of(classed),
			percent(func(cell *dependencyCell) int { return cell.opened }, classed)},
		p95(dependencyTotalSuffix, "", rca.RoleDetail, total),
		// Few requests, or none, are a throughput like any other.
		dependencyMeasure{"throughput", rca.SeriesThroughput, "", "1/s", rca.RoleDetail, 0, of(requests),
			func(_ *dependencyStats, cell *dependencyCell, seconds float64) float64 {
				return float64(cell.requests) / seconds
			}})
}()

// dependencyWindows are a dependency's cells on windows of one width, from
// the first it was reached in.
type dependencyWindows struct {
	windows []rowWindow
	cells   []*dependencyCell
}

// reached are a dependency's own windows and cells from its first request.
func (c *dependencyCollector) reached(d *dependencyStats) dependencyWindows {
	first := slices.IndexFunc(d.cells, func(cell *dependencyCell) bool { return cell != nil })
	if first < 0 {
		return dependencyWindows{}
	}
	return dependencyWindows{c.rows.windows[first:], d.cells[first:]}
}

// widthOf is the width a measure of a dependency needs in this run, and the
// share of its windows that then hold enough requests.
func (c *dependencyCollector) widthOf(d *dependencyStats, suffix string) (time.Duration, float64) {
	m := dependencyMeasures[slices.IndexFunc(dependencyMeasures, func(m dependencyMeasure) bool { return m.suffix == suffix })]
	at := c.reached(d)
	counts := make([]int, len(at.cells))
	for i, cell := range at.cells {
		if cell != nil {
			counts[i] = m.count(d, cell)
		}
	}
	return widthFor(at.windows, counts, c.rows.width, c.rows.base, max(m.need, 1))
}

// width is the width a measure of a dependency is given on: the wider of what
// this run and the one it is compared with need.
func (c *dependencyCollector) width(d *dependencyStats, m dependencyMeasure) time.Duration {
	if m.need == 0 {
		width := c.rows.width
		if c.peer != nil {
			width = max(width, c.peer.rows.width)
		}
		return width
	}
	width, _ := c.widthOf(d, m.suffix)
	if c.peer != nil {
		if other := c.peer.dependencies[d.label]; other != nil {
			theirs, _ := c.peer.widthOf(other, m.suffix)
			width = max(width, theirs)
		}
	}
	return width
}

// compareDependencies has two runs' collectors count each series alike.
func compareDependencies(a, b *dependencyCollector) { a.peer, b.peer = b, a }

// measure builds one series of a dependency, and whether any interval had a
// value. A dependency first reached part way through starts there. joined
// keeps the cells of each width between a dependency's measures.
func (c *dependencyCollector) measure(d *dependencyStats, m dependencyMeasure, joined map[time.Duration]dependencyWindows) (rca.Series, bool) {
	s := rca.Series{
		ID: rca.NodeDependency + "/" + d.label + "/" + m.suffix, Kind: m.kind, Unit: m.unit, Observation: rca.ObservationInterval,
		Measures: m.measures, Role: m.role, Nodes: []string{rca.DependencyNodeID(d.label)},
		Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#dependency=" + d.label},
	}
	width := c.width(d, m)
	at, done := joined[width]
	if !done {
		at = c.reached(d)
		if width > c.rows.width {
			windows, to := regroup(at.windows, width, c.rows.base)
			at = dependencyWindows{windows, joinCells(at.cells, to)}
		}
		joined[width] = at
	}
	if len(at.cells) == 0 {
		return s, false
	}
	s.Bucket = width
	if m.measures == signatures.KindPayloadSize {
		s.Contract = rcaByteContracts[d.contract()]
	}
	seen := false
	s.Points = make([]rca.SeriesPoint, 0, len(at.cells))
	for i, cell := range at.cells {
		if cell == nil {
			cell = &dependencyCell{}
		}
		point := rca.SeriesPoint{At: at.windows[i].start}
		if m.count(d, cell) >= m.need {
			point.Value, point.Valid, seen = m.value(d, cell, at.windows[i].seconds), true, true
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
		out = append(out, rca.Limitation{Code: limitationDependencyDetailCut, Detail: fmt.Sprintf("%d dependency detail series (total time, throughput, protocol fallbacks, new connections) gave way within the series budget", dependencies)})
	}
	if failures > 0 {
		out = append(out, rca.Limitation{Code: limitationErrorClassSeriesCut, Detail: fmt.Sprintf("%d series of kinds of failure and of successful requests gave way within the series budget", failures)})
	}
	if actions > 0 {
		out = append(out, rca.Limitation{Code: limitationActionDetailCut, Detail: fmt.Sprintf("%d action detail series gave way within the series budget", actions)})
	}
	return out
}
