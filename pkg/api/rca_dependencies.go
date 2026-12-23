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
	// Response sizes, or whether connections were new, were not recorded.
	limitationByteEvidenceMissing    = "byte_evidence_missing"
	limitationConnectionClassUnknown = "connection_class_unknown"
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
	bytes    int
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
	d.observe(cell, tx)
	if c.bytes > maxDependencyCollectorBytes {
		c.prune()
	}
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
		limitations = append(limitations, rca.Limitation{Code: limitationDependencyCandidatesCut, Detail: fmt.Sprintf("%d of the least busy dependencies were not measured, to stay within the collector's memory bound", n)})
	}
	unsized, sizeless, unclassed := 0, 0, 0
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
		for _, measure := range dependencyMeasures {
			if connectionsUnknown && measure.suffix == rca.SeriesNewConnections {
				continue
			}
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
	if sizeless > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationByteEvidenceMissing, Detail: fmt.Sprintf("%d successful requests to %d dependencies recorded no measured response size and are not in their mean response size", unsized, sizeless)})
	}
	if unclassed > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationConnectionClassUnknown, Detail: fmt.Sprintf("%d dependencies did not record for most requests whether the connection was new or reused, so how many opened one is not judged", unclassed)})
	}
	return causes, detail, limitations
}

// dependencyMeasure is one series a dependency gives. value reports false for
// a gap; seconds is the window's width.
type dependencyMeasure struct {
	suffix, kind, measures, unit, role string
	value                              func(d *dependencyStats, cell *dependencyCell, seconds float64) (float64, bool)
}

var dependencyMeasures = func() []dependencyMeasure {
	p95 := func(of func(*dependencyCell) latencyHistogram) func(*dependencyStats, *dependencyCell, float64) (float64, bool) {
		return func(_ *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			h := of(cell)
			return h.quantile(.95), h.total() >= rca.DependencyMinRequests
		}
	}
	out := []dependencyMeasure{
		{"server_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, p95(func(cell *dependencyCell) latencyHistogram { return cell.server })},
		{"error_rate", rca.SeriesErrorRate, signatures.KindDownstreamErrors, "%", rca.RoleCause, func(_ *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			return float64(cell.errors) / float64(max(cell.requests, 1)) * 100, cell.requests >= rca.DependencyMinRequests
		}},
	}
	for i, phase := range networkPhases {
		// An interval where every connection was reused is a gap.
		out = append(out, dependencyMeasure{phase.suffix, rca.SeriesLatency, phase.kind, "ms", rca.RoleCause, func(_ *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			return cell.phaseSums[i] / float64(max(cell.phaseCounts[i], 1)), cell.phaseCounts[i] > 0
		}})
	}
	percent := func(n, of int) (float64, bool) {
		return float64(n) / float64(max(of, 1)) * 100, of >= rca.DependencyMinRequests
	}
	return append(out,
		dependencyMeasure{"retry_rate", rca.SeriesClient, signatures.KindRetries, rca.SeriesUnitPer100Requests, rca.RoleCause, func(_ *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			return percent(cell.retries, cell.attempted)
		}},
		dependencyMeasure{"throttled_rate", rca.SeriesClient, signatures.KindRateLimit, "%", rca.RoleCause, func(_ *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			return percent(cell.throttled, cell.attempts)
		}},
		dependencyMeasure{"response_bytes", rca.SeriesClient, signatures.KindPayloadSize, "bytes", rca.RoleCause, func(d *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			i := d.contract()
			return float64(cell.bytes[i]) / float64(max(cell.sized[i], 1)), cell.sized[i] >= rca.DependencyMinRequests
		}},
		dependencyMeasure{"fallback_rate", rca.SeriesClient, "", "%", rca.RoleDetail, func(_ *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			return percent(cell.fellBack, cell.versioned)
		}},
		dependencyMeasure{rca.SeriesNewConnections, rca.SeriesClient, "", "%", rca.RoleDetail, func(_ *dependencyStats, cell *dependencyCell, _ float64) (float64, bool) {
			return percent(cell.opened, cell.opened+cell.reused)
		}},
		dependencyMeasure{"total_ms", rca.SeriesLatency, "", "ms", rca.RoleDetail, p95(func(cell *dependencyCell) latencyHistogram { return cell.total })},
		// Few requests, or none, are a throughput like any other.
		dependencyMeasure{"throughput", rca.SeriesThroughput, "", "1/s", rca.RoleDetail, func(_ *dependencyStats, cell *dependencyCell, seconds float64) (float64, bool) {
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
	if m.measures == signatures.KindPayloadSize {
		s.Contract = rcaByteContracts[d.contract()]
	}
	seen := false
	s.Points = make([]rca.SeriesPoint, 0, len(d.cells)-first)
	for i, cell := range d.cells[first:] {
		window := c.rows.windows[first+i]
		if cell == nil {
			cell = &dependencyCell{}
		}
		point := rca.SeriesPoint{At: window.start}
		if value, ok := m.value(d, cell, window.end.Sub(window.start).Seconds()); ok {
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
		out = append(out, rca.Limitation{Code: limitationDependencySeriesCut, Detail: fmt.Sprintf("%d dependency detail series (total time, throughput, protocol fallbacks, new connections) gave way within the series budget", dependencies)})
	}
	if failures > 0 {
		out = append(out, rca.Limitation{Code: limitationErrorClassSeriesCut, Detail: fmt.Sprintf("%d series of kinds of failure and of successful requests gave way within the series budget", failures)})
	}
	if actions > 0 {
		out = append(out, rca.Limitation{Code: limitationActionDetailCut, Detail: fmt.Sprintf("%d action detail series gave way within the series budget", actions)})
	}
	return out
}
