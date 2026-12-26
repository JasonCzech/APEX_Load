package api

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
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
// used, in order, each packed into four bytes: the bucket above its count. A
// bucket with more than an entry counts has several.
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

// appendLatency appends a bucket's count, over as many entries as it takes.
func (h latencyHistogram) appendLatency(bucket, count int) latencyHistogram {
	full := max(count-1, 0) / latencyMaxCount
	h = append(h, packLatency(bucket, count-full*latencyMaxCount))
	for range full {
		h = append(h, packLatency(bucket, latencyMaxCount))
	}
	return h
}

func (b latencyBucket) bucket() int { return int(b >> latencyCountBits) }
func (b latencyBucket) count() int  { return int(b & latencyMaxCount) }

// value is the milliseconds the bucket stands for.
func (b latencyBucket) value() float64 {
	if b.bucket() == 0 {
		return 0
	}
	return latencyHistogramBase * math.Pow(latencyHistogramRatio, float64(b.bucket()))
}

// add counts a value and returns the bytes the histogram grew by.
func (h *latencyHistogram) add(ms float64) int { return h.addCount(ms, 1) }

// addCount counts a value n times.
func (h *latencyHistogram) addCount(ms float64, n int) int {
	bucket := 0
	if ms > latencyHistogramBase {
		bucket = int(min(max(math.Round(math.Log(ms/latencyHistogramBase)/math.Log(latencyHistogramRatio)), 1), latencyMaxBucket))
	}
	i, found := slices.BinarySearchFunc(*h, bucket, func(b latencyBucket, target int) int { return cmp.Compare(b.bucket(), target) })
	if found {
		if n += (*h)[i].count(); n <= latencyMaxCount {
			(*h)[i] = packLatency(bucket, n)
			return 0
		}
		(*h)[i] = packLatency(bucket, latencyMaxCount)
		n -= latencyMaxCount
	}
	before := cap(*h)
	for ; n > latencyMaxCount; n -= latencyMaxCount {
		*h = slices.Insert(*h, i, packLatency(bucket, latencyMaxCount))
	}
	*h = slices.Insert(*h, i, packLatency(bucket, n))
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
			out = out.appendLatency(h[i].bucket(), h[i].count()+other[j].count())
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
				return b.value()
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
	// peer is the collector of the run this one is compared with: at each
	// load both count a series on the wider of the widths they need, as
	// percentiles of few and of many requests differ by themselves.
	peer *dependencyCollector
	// maxPoints bounds each series' points (dependencySeriesPoints), set by series.
	maxPoints int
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
	// retrySquares, throttledSquares and byteSquares sum the squares of each
	// request's retries, throttled attempts and response bytes, for their
	// noise (samplingNoise).
	retrySquares, throttledSquares float64
	byteSquares                    [len(rcaByteContracts)]float64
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

// dependencyCell is one window. Its counts are 32 bits wide: a long run holds
// one for every second of every dependency.
type dependencyCell struct {
	server, total    latencyHistogram
	requests, errors int32
	phaseSums        [len(networkPhases)]float64
	phaseCounts      [len(networkPhases)]int32
	// attempted are the requests whose attempts the engine recorded, and
	// attempts, retries and throttled what they add up to.
	attempted, attempts, retries, throttled int32
	// bytes and sized are the successful requests' response bytes and their
	// number, per byte contract.
	bytes [len(rcaByteContracts)]int64
	sized [len(rcaByteContracts)]int32
	// versioned requests recorded their HTTP version; fellBack of them did
	// not get the one asked for.
	versioned, fellBack int32
	// opened and reused are the requests whose connection is known.
	opened, reused int32
}

// rcaByteContracts are the measured byte contracts. Each counts something
// else, so sizes are only ever averaged within one.
var rcaByteContracts = [...]string{protocol.ByteEvidenceHTTPBody, protocol.ByteEvidenceGRPCUncompressedPayload, protocol.ByteEvidenceWebSocketApplicationPayload}

func newDependencyCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *dependencyCollector {
	return &dependencyCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, dependencies: map[string]*dependencyStats{}, dropped: map[string]bool{}}
}

func (c *dependencyCollector) add(tx *TransactionEvent) {
	if deviceObserverRow(tx) {
		// A device step is made through the hub, not of it: what failed or took
		// long is the app's screen. The way there is device_harness/<hub>/.
		return
	}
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

// maxRowAttempts bounds the attempts one row may claim.
const maxRowAttempts = 1000

// servedFromCache reports whether a response's body came from the VUser's
// simulated cache.
func servedFromCache(tx *TransactionEvent) bool {
	for _, key := range []string{"response_content_source", "http_version_source"} {
		if source, ok := tx.ProtocolEvidence[key].(string); ok && strings.EqualFold(strings.TrimSpace(source), "cache") {
			return true
		}
	}
	return false
}

// observe counts what the client saw of a request besides its timing.
func (d *dependencyStats) observe(cell *dependencyCell, tx *TransactionEvent) {
	// Attempts are the engine's, retries of the whole action. AttemptCount
	// counts HTTP attempts inside one of them and is never added to it.
	if tx.Attempts > 0 {
		attempts := min(tx.Attempts, maxRowAttempts)
		throttled := min(max(tx.ThrottledAttempts, 0), attempts)
		cell.attempted++
		cell.attempts += int32(attempts)
		cell.retries += int32(attempts - 1)
		cell.throttled += int32(throttled)
		d.retrySquares += float64(attempts-1) * float64(attempts-1)
		d.throttledSquares += float64(throttled) * float64(throttled)
	}
	_, transfers := protocol.ExpectedByteEvidenceForProtocol(tx.DependencyType)
	evidence := strings.TrimSpace(tx.ByteEvidence)
	// What came from the client's cache, or only confirmed it, has no size.
	if tx.Success && !servedFromCache(tx) {
		if i := slices.Index(rcaByteContracts[:], evidence); i >= 0 {
			size := max(tx.BytesReceived, 0)
			cell.bytes[i] += size
			cell.sized[i]++
			d.sized[i]++
			d.byteSquares[i] += float64(size) * float64(size)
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
	c.boundPoints()
	if c.peer != nil {
		c.peer.boundPoints()
	}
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
		quiet := c.needsOf(d, dependencyMeasures[errorRateMeasure]).share() < 0.5
		joined := map[string]dependencyWindows{}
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
				// Recorded, but never enough of it in one window.
				quiet = quiet || measure.role == rca.RoleCause && measure.need > 1 && c.observations(d, measure) > 0
			case measure.role == rca.RoleDetail:
				detail = append(detail, s)
			default:
				causes = append(causes, s)
			}
		}
		if quiet {
			sparse++
		}
	}
	if sparse > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationDependencySparse, Detail: fmt.Sprintf("%d dependencies had fewer than %d requests in most windows, however wide, or never as many whose server time, retries or response size was recorded, so changes of those may be missed", sparse, rca.DependencyMinRequests)})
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
	// errorRateMeasure is the error rate's place in dependencyMeasures.
	errorRateMeasure = 1
)

// dependencyMeasure is one series a dependency gives. count is how many
// requests a window's value rests on, and need how many it takes, 0 when any
// window has a value; fewer is a gap. seconds is the window's width.
type dependencyMeasure struct {
	suffix, kind, measures, unit, role string
	need                               int
	count                              func(d *dependencyStats, cell *dependencyCell) int
	value                              func(d *dependencyStats, cell *dependencyCell, seconds float64) float64
	// noise is set for a rate or a mean of requests.
	noise *dependencyNoise
}

// dependencyNoise says how much each request of a rate or mean differs from
// the next: what a window's requests add up to, and the sum over the run of
// each one's square (nil for a yes or no, whose square is itself).
type dependencyNoise struct {
	mean    bool
	sum     func(d *dependencyStats, cell *dependencyCell) float64
	squares func(d *dependencyStats) float64
}

// setNoise states how far a series moves by chance, from cells of its own
// width.
func (m dependencyMeasure) setNoise(s *rca.Series, d *dependencyStats, cells []*dependencyCell) {
	if m.noise == nil {
		return
	}
	var n samplingNoise
	total := 0.0
	for _, cell := range cells {
		if cell != nil {
			sum := m.noise.sum(d, cell)
			n.window(sum, m.count(d, cell))
			total += sum
		}
	}
	if n.squares = total; m.noise.squares != nil {
		n.squares = m.noise.squares(d)
	}
	switch {
	case m.noise.mean:
		s.Noise = n.deviation()
	case total > 0:
		s.Dispersion = n.squares / total * 100
	}
}

// observations are how many requests a measure rests on over the run.
func (c *dependencyCollector) observations(d *dependencyStats, m dependencyMeasure) int {
	n := 0
	for _, cell := range d.cells {
		if cell != nil {
			n += m.count(d, cell)
		}
	}
	return n
}

// boundPoints shares the points the collector's series may have between them.
func (c *dependencyCollector) boundPoints() {
	n := 0
	ordered := c.busiest()
	for _, d := range ordered[:min(len(ordered), rca.MaxDependencies)] {
		for _, m := range dependencyMeasures {
			if c.observations(d, m) >= max(m.need, 1) {
				n++
			}
		}
	}
	c.maxPoints = dependencySeriesPoints(n)
}

var dependencyMeasures = func() []dependencyMeasure {
	const need = rca.DependencyMinRequests
	of := func(count func(*dependencyCell) int) func(*dependencyStats, *dependencyCell) int {
		return func(_ *dependencyStats, cell *dependencyCell) int { return count(cell) }
	}
	// percent is a rate of n in over; squares sums the squares of each
	// request's part of n (nil for a yes or no).
	percent := func(suffix, kind, measures, unit, role string, n, over func(*dependencyCell) int, squares func(*dependencyStats) float64) dependencyMeasure {
		return dependencyMeasure{suffix, kind, measures, unit, role, need, of(over),
			func(_ *dependencyStats, cell *dependencyCell, _ float64) float64 {
				return float64(n(cell)) / float64(max(over(cell), 1)) * 100
			},
			&dependencyNoise{false, func(_ *dependencyStats, cell *dependencyCell) float64 { return float64(n(cell)) }, squares}}
	}
	server := func(cell *dependencyCell) latencyHistogram { return cell.server }
	total := func(cell *dependencyCell) latencyHistogram { return cell.total }
	p95 := func(suffix, kind, role string, histogram func(*dependencyCell) latencyHistogram) dependencyMeasure {
		return dependencyMeasure{suffix, rca.SeriesLatency, kind, "ms", role, need,
			of(func(cell *dependencyCell) int { return histogram(cell).total() }),
			func(_ *dependencyStats, cell *dependencyCell, _ float64) float64 {
				return histogram(cell).quantile(.95)
			}, nil}
	}
	requests := func(cell *dependencyCell) int { return int(cell.requests) }
	out := []dependencyMeasure{
		p95("server_ms", signatures.KindDownstreamLatency, rca.RoleCause, server),
		percent("error_rate", rca.SeriesErrorRate, signatures.KindDownstreamErrors, "%", rca.RoleCause,
			func(cell *dependencyCell) int { return int(cell.errors) }, requests, nil),
	}
	for i, phase := range networkPhases {
		// An interval where every connection was reused is a gap.
		out = append(out, dependencyMeasure{phase.suffix, rca.SeriesLatency, phase.kind, "ms", rca.RoleCause, 1,
			of(func(cell *dependencyCell) int { return int(cell.phaseCounts[i]) }),
			func(_ *dependencyStats, cell *dependencyCell, _ float64) float64 {
				return cell.phaseSums[i] / float64(max(cell.phaseCounts[i], 1))
			}, nil})
	}
	attempted := func(cell *dependencyCell) int { return int(cell.attempted) }
	attempts := func(cell *dependencyCell) int { return int(cell.attempts) }
	versioned := func(cell *dependencyCell) int { return int(cell.versioned) }
	classed := func(cell *dependencyCell) int { return int(cell.opened + cell.reused) }
	sized := func(d *dependencyStats, cell *dependencyCell) int { return int(cell.sized[d.contract()]) }
	return append(out,
		percent("retry_rate", rca.SeriesClient, signatures.KindRetries, rca.SeriesUnitPer100Requests, rca.RoleCause,
			func(cell *dependencyCell) int { return int(cell.retries) }, attempted, func(d *dependencyStats) float64 { return d.retrySquares }),
		percent("throttled_rate", rca.SeriesClient, signatures.KindRateLimit, "%", rca.RoleCause,
			func(cell *dependencyCell) int { return int(cell.throttled) }, attempts, func(d *dependencyStats) float64 { return d.throttledSquares }),
		dependencyMeasure{"response_bytes", rca.SeriesClient, signatures.KindPayloadSize, "bytes", rca.RoleCause, need, sized,
			func(d *dependencyStats, cell *dependencyCell, _ float64) float64 {
				i := d.contract()
				return float64(cell.bytes[i]) / float64(max(cell.sized[i], 1))
			},
			&dependencyNoise{true, func(d *dependencyStats, cell *dependencyCell) float64 { return float64(cell.bytes[d.contract()]) },
				func(d *dependencyStats) float64 { return d.byteSquares[d.contract()] }}},
		percent("fallback_rate", rca.SeriesClient, "", "%", rca.RoleDetail,
			func(cell *dependencyCell) int { return int(cell.fellBack) }, versioned, nil),
		percent(rca.SeriesNewConnections, rca.SeriesClient, "", "%", rca.RoleDetail,
			func(cell *dependencyCell) int { return int(cell.opened) }, classed, nil),
		p95(dependencyTotalSuffix, "", rca.RoleDetail, total),
		// Few requests, or none, are a throughput like any other.
		dependencyMeasure{"throughput", rca.SeriesThroughput, "", "1/s", rca.RoleDetail, 0, of(requests),
			func(_ *dependencyStats, cell *dependencyCell, seconds float64) float64 {
				return float64(cell.requests) / seconds
			}, nil})
}()

// dependencyWindows are a dependency's cells on one grid of windows, from
// the first it was reached in.
type dependencyWindows struct {
	windows []rowWindow
	cells   []*dependencyCell
}

// first is the window a dependency was first reached in.
func (d *dependencyStats) first() int {
	return max(slices.IndexFunc(d.cells, func(cell *dependencyCell) bool { return cell != nil }), 0)
}

// needsOf is how wide a measure of a dependency needs its windows in this run.
func (c *dependencyCollector) needsOf(d *dependencyStats, m dependencyMeasure) rowNeeds {
	first := d.first()
	counts := make([]int, len(d.cells)-first)
	for i, cell := range d.cells[first:] {
		if cell != nil {
			counts[i] = m.count(d, cell)
		}
	}
	pool := 0
	if m.noise != nil {
		pool = rca.RatePoolRequests
	}
	return c.rows.needs(first, counts, max(m.need, 1), pool, c.maxPoints)
}

// gridOf is the windows a measure of a dependency is given on: what this run
// and the one it is compared with need.
func (c *dependencyCollector) gridOf(d *dependencyStats, m dependencyMeasure) rowGrid {
	needs := c.needsOf(d, m)
	if c.peer != nil {
		if other := c.peer.dependencies[d.label]; other != nil {
			theirs := c.peer.needsOf(other, m)
			return needs.agree(&theirs)
		}
	}
	return needs.agree(nil)
}

// compareDependencies has two runs' collectors count each series alike.
func compareDependencies(a, b *dependencyCollector) { a.peer, b.peer = b, a }

// measure builds one series of a dependency, and whether any interval had a
// value. A dependency first reached part way through starts there. joined
// keeps the cells of each grid between a dependency's measures.
func (c *dependencyCollector) measure(d *dependencyStats, m dependencyMeasure, joined map[string]dependencyWindows) (rca.Series, bool) {
	s := rca.Series{
		ID: rca.NodeDependency + "/" + d.label + "/" + m.suffix, Kind: m.kind, Unit: m.unit, Observation: rca.ObservationInterval,
		Measures: m.measures, Role: m.role, Nodes: []string{rca.DependencyNodeID(d.label)},
		Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#dependency=" + d.label},
	}
	if c.observations(d, m) < m.need {
		return s, false
	}
	grid := c.gridOf(d, m)
	key := fmt.Sprint(grid)
	at, done := joined[key]
	if !done {
		first := d.first()
		windows, to := c.rows.join(first, grid)
		if at = (dependencyWindows{windows, d.cells[first:]}); len(windows) < len(to) {
			at.cells = joinCells(at.cells, to)
		}
		joined[key] = at
	}
	if len(at.cells) == 0 {
		return s, false
	}
	s.Bucket, s.Widths = grid.widest, c.rows.levelWidths(grid)
	if m.measures == signatures.KindPayloadSize {
		s.Contract = rcaByteContracts[d.contract()]
	}
	m.setNoise(&s, d, at.cells)
	if !slices.ContainsFunc(at.cells, func(cell *dependencyCell) bool {
		return cell != nil && m.count(d, cell) >= m.need
	}) {
		return s, false
	}
	s.Points = make([]rca.SeriesPoint, 0, len(at.cells))
	for i, cell := range at.cells {
		if cell == nil {
			cell = &dependencyCell{}
		}
		point := rca.SeriesPoint{At: at.windows[i].start}
		if m.count(d, cell) >= m.need {
			point.Value, point.Valid = m.value(d, cell, at.windows[i].seconds), true
			if m.noise != nil {
				point.Count = int32(m.count(d, cell))
			}
		}
		s.Points = append(s.Points, point)
	}
	return s, true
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
	joint, dependencies, actions, failures, events, percentiles, phases := 0, 0, 0, 0, 0, 0, 0
	for _, s := range dropped {
		switch {
		case strings.HasPrefix(s.ID, rca.SeriesJointPrefix):
			joint++
		case s.Kind == rca.SeriesEvent:
			events++
		case strings.HasPrefix(s.ID, rca.NodeDependency+"/"):
			dependencies++
		case strings.HasSuffix(s.ID, "/p50_ms"), strings.HasSuffix(s.ID, "/p99_ms"):
			percentiles++
		case strings.HasPrefix(s.ID[strings.LastIndex(s.ID, "/")+1:], "phase_"):
			phases++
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
		out = append(out, rca.Limitation{Code: limitationDependencyDetailCut, Detail: fmt.Sprintf("%d dependency detail series (total time, throughput, protocol fallbacks, new connections and what protocols recorded besides time) gave way within the series budget", dependencies)})
	}
	if events > 0 {
		out = append(out, rca.Limitation{Code: limitationProviderEventsCut, Detail: fmt.Sprintf("%d series of pending alerts or console errors gave way within the series budget", events)})
	}
	if percentiles > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationPercentilesUnavailable, Detail: fmt.Sprintf("%d p50 and p99 series gave way within the series budget", percentiles)})
	}
	if phases > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationAttributionTruncated, Detail: fmt.Sprintf("%d series of transactions' time in one phase gave way within the series budget, so when those phases grew is not known", phases)})
	}
	if failures > 0 {
		out = append(out, rca.Limitation{Code: limitationErrorClassSeriesCut, Detail: fmt.Sprintf("%d series of kinds of failure and of successful requests gave way within the series budget", failures)})
	}
	if actions > 0 {
		out = append(out, rca.Limitation{Code: limitationActionDetailCut, Detail: fmt.Sprintf("%d action detail series gave way within the series budget", actions)})
	}
	return out
}
