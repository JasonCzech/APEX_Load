package api

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/rca"
)

// maxInstanceBytes bounds, about, the transaction instances one archive's
// collector holds; over it the transactions with the most keep an even sample
// of theirs. A variable so tests can reach it.
var maxInstanceBytes = 32 << 20

const (
	instanceBytes     = int(unsafe.Sizeof(rca.TransactionInstance{})) + 8
	instanceCallBytes = int(unsafe.Sizeof(rca.InstanceCall{}))
)

// instanceCollector joins each transaction instance with the requests made
// inside it, as the report's time anatomy does, and keeps what it spent on each
// phase of each call, in the single row pass. Whole instances are kept, not
// sums for each interval, so that the slowest of any window can be told from
// the rest; over the memory bound every instance of a transaction is as likely
// to stay as the next.
type instanceCollector struct {
	rows         rcaRowWindows
	file         string
	join         *archiveTimeAnatomyAccumulator
	ordinal      int64
	transactions map[string]*instanceStats
	// refused says transactions past rca.MaxAttributedTransactions were seen.
	refused bool
	bytes   int
	places  map[uint16]int
	peer    *instanceCollector
}

// instanceStats are the instances of one transaction. An instance stays while
// its priority, an even hash of its place in the archive, is under limit.
type instanceStats struct {
	name       string
	seen       int
	calls      []rca.AttributedCall
	numbers    map[rca.AttributedCall]uint16
	folded     bool
	instances  []rca.TransactionInstance
	priorities []uint64
	limit      uint64
	bytes      int
}

func newInstanceCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *instanceCollector {
	c := &instanceCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, join: newArchiveTimeAnatomyAccumulator(),
		transactions: map[string]*instanceStats{}, places: map[uint16]int{}}
	c.join.observe = c.observe
	return c
}

func (c *instanceCollector) add(tx *TransactionEvent) {
	if c.join != nil {
		c.join.merge(tx, eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType), c.ordinal)
	}
	c.ordinal++
}

// finish lets go of the requests that wait for a transaction: no more rows
// come.
func (c *instanceCollector) finish() { c.join = nil }

func (c *instanceCollector) observe(tx *TransactionEvent, ordinal int64, joined bool, vector timeAnatomyInstanceVector, pending []timeAnatomyPendingRequest, claims []int) {
	if tx.ActionName == "" {
		return
	}
	window := c.rows.index(tx)
	if window < 0 {
		return
	}
	t := c.transactions[tx.ActionName]
	if t == nil {
		if len(c.transactions) >= rca.MaxAttributedTransactions {
			c.refused = true
			return
		}
		t = &instanceStats{name: tx.ActionName, numbers: map[rca.AttributedCall]uint16{}, limit: math.MaxUint64}
		c.transactions[t.name] = t
	}
	t.seen++
	priority := timeAnatomyPriority(ordinal)
	if priority > t.limit {
		return
	}
	instance := rca.TransactionInstance{Window: int32(window), Joined: joined, DurationMs: timeAnatomyPos(tx.DurationMs), OverlapMs: float32(vector.Overlap)}
	clear(c.places)
	for _, index := range claims {
		child := &pending[index]
		number := t.number(rca.AttributedCall{Action: child.action, Dependency: child.dependency})
		at, seen := c.places[number]
		if !seen {
			at = len(instance.Calls)
			c.places[number] = at
			instance.Calls = append(instance.Calls, rca.InstanceCall{Call: number})
		}
		call := &instance.Calls[at]
		if call.Count < math.MaxUint16 {
			call.Count++
		}
		for phase, ms := range child.phases {
			call.Phases[phase] += float32(ms)
		}
	}
	instance.Calls = slices.Clip(instance.Calls)
	t.instances, t.priorities = append(t.instances, instance), append(t.priorities, priority)
	t.bytes += instanceBytes + len(instance.Calls)*instanceCallBytes
	c.bytes += instanceBytes + len(instance.Calls)*instanceCallBytes
	if c.bytes > maxInstanceBytes {
		c.thin()
	}
}

// number is a call's place among the transaction's; past the bound they share
// the last, which has no name.
func (t *instanceStats) number(call rca.AttributedCall) uint16 {
	if n, known := t.numbers[call]; known {
		return n
	}
	if len(t.calls) >= rca.MaxAttributedCalls {
		if !t.folded {
			t.folded, t.calls = true, append(t.calls, rca.AttributedCall{})
		}
		return uint16(len(t.calls) - 1)
	}
	t.calls = append(t.calls, call)
	t.numbers[call] = uint16(len(t.calls) - 1)
	return t.numbers[call]
}

// rename gives a dependency another label.
func (c *instanceCollector) rename(from, to string) {
	for _, t := range c.transactions {
		for i := range t.calls {
			if t.calls[i].Dependency == from {
				t.calls[i].Dependency = to
			}
		}
	}
}

// thin halves the samples of the transactions that hold the most until a
// quarter of the bound is free.
func (c *instanceCollector) thin() {
	for c.bytes > maxInstanceBytes/4*3 {
		t := slices.MaxFunc(slices.Collect(maps.Values(c.transactions)), func(a, b *instanceStats) int {
			return cmp.Or(cmp.Compare(a.bytes, b.bytes), cmp.Compare(b.name, a.name))
		})
		t.limit /= 2
		c.bytes -= t.bytes
		var instances []rca.TransactionInstance
		var priorities []uint64
		t.bytes = 0
		for i, priority := range t.priorities {
			if priority <= t.limit {
				instances, priorities = append(instances, t.instances[i]), append(priorities, priority)
				t.bytes += instanceBytes + len(t.instances[i].Calls)*instanceCallBytes
			}
		}
		t.instances, t.priorities = instances, priorities
		c.bytes += t.bytes
	}
}

func (c *instanceCollector) busiest() []*instanceStats {
	return slices.SortedFunc(maps.Values(c.transactions), func(a, b *instanceStats) int {
		return cmp.Or(cmp.Compare(b.seen, a.seen), cmp.Compare(a.name, b.name))
	})
}

// evidence is what the engine divides a transaction's added time with, or nil
// when no transaction completed.
func (c *instanceCollector) evidence() *rca.InstanceEvidence {
	if c == nil || len(c.transactions) == 0 {
		return nil
	}
	out := &rca.InstanceEvidence{Windows: c.rows.stepWindows()}
	for _, t := range c.busiest() {
		out.Transactions = append(out.Transactions, rca.TransactionInstances{Name: t.name, Calls: t.calls, Instances: t.instances})
	}
	return out
}

func (c *instanceCollector) limitations() []rca.Limitation {
	sampled, folded := 0, 0
	for _, t := range c.transactions {
		if t.limit < math.MaxUint64 {
			sampled++
		}
		if t.folded {
			folded++
		}
	}
	var out []rca.Limitation
	add := func(detail string) {
		out = append(out, rca.Limitation{Code: rca.LimitationAttributionTruncated, Detail: detail})
	}
	if c.refused {
		add(fmt.Sprintf("added time is divided between phases and calls only for the first %d transactions seen", rca.MaxAttributedTransactions))
	}
	if sampled > 0 {
		add(fmt.Sprintf("the time of %d transactions is divided over an even sample of their instances, to stay within the collector's memory bound", sampled))
	}
	if folded > 0 {
		add(fmt.Sprintf("%d transactions made more than %d different calls; the rest are counted together", folded, rca.MaxAttributedCalls))
	}
	return out
}

// instanceParts are the phases, then the time outside requests and what ran at
// once.
const instanceParts = timeAnatomyPhaseCount + 2

func instancePart(i int) string {
	switch i {
	case timeAnatomyPhaseCount:
		return rca.PhaseNonRequest
	case timeAnatomyPhaseCount + 1:
		return rca.PhaseOverlap
	}
	return rca.InstancePhases[i]
}

func instancePartsOf(x *rca.TransactionInstance) [instanceParts]float64 {
	var out [instanceParts]float64
	requests := 0.0
	for _, call := range x.Calls {
		for i, ms := range call.Phases {
			out[i] += float64(ms)
			requests += float64(ms)
		}
	}
	overlap := float64(x.OverlapMs)
	out[timeAnatomyPhaseCount], out[timeAnatomyPhaseCount+1] = x.DurationMs-requests+overlap, overlap
	return out
}

func (t *instanceStats) first() int {
	first := math.MaxInt32
	for i := range t.instances {
		if t.instances[i].Joined {
			first = min(first, int(t.instances[i].Window))
		}
	}
	return first
}

func (c *instanceCollector) needsOf(t *instanceStats, maxPoints int) rowNeeds {
	first := t.first()
	if first == math.MaxInt32 {
		return rowNeeds{}
	}
	counts := make([]int, len(c.rows.windows)-first)
	for i := range t.instances {
		if x := &t.instances[i]; x.Joined {
			counts[int(x.Window)-first]++
		}
	}
	return c.rows.needs(first, counts, rca.DependencyMinRequests, rca.RatePoolRequests, maxPoints)
}

// phaseSeries are the mean time the instances of each of the busiest judged
// transactions spent in each phase, so that when a phase grew is known. They
// are detail: the transaction's latency is the symptom, and what slowed its
// calls the cause.
func (c *instanceCollector) phaseSeries(judged []rca.Series) []rca.Series {
	symptoms := map[string]bool{}
	for _, s := range judged {
		symptoms[s.ID] = true
	}
	measured := slices.DeleteFunc(c.busiest(), func(t *instanceStats) bool {
		return !symptoms[rca.NodeTransaction+"/"+t.name+"/p95_ms"] || t.first() == math.MaxInt32
	})
	measured = measured[:min(len(measured), rca.MaxAttributions)]
	maxPoints := rowSeriesPoints(instanceParts * rca.MaxAttributions)
	var out []rca.Series
	for _, t := range measured {
		needs := c.needsOf(t, maxPoints)
		grid := needs.agree(nil)
		if c.peer != nil {
			if other := c.peer.transactions[t.name]; other != nil && other.first() != math.MaxInt32 {
				theirs := c.peer.needsOf(other, maxPoints)
				grid = needs.agree(&theirs)
			}
		}
		first := t.first()
		windows, to := c.rows.join(first, grid)
		counts, sums := make([]int, len(windows)), make([][instanceParts]float64, len(windows))
		var squares [instanceParts]float64
		for i := range t.instances {
			x := &t.instances[i]
			if !x.Joined {
				continue
			}
			at := to[int(x.Window)-first]
			counts[at]++
			for part, ms := range instancePartsOf(x) {
				sums[at][part] += ms
				squares[part] += ms * ms
			}
		}
		for part := range instanceParts {
			if squares[part] == 0 {
				continue
			}
			s := rca.Series{ID: rca.PhaseSeriesID(t.name, instancePart(part)), Kind: rca.SeriesLatency, Unit: "ms", Observation: rca.ObservationInterval, Role: rca.RoleDetail,
				Nodes: []string{rca.TransactionNodeID(t.name)}, Bucket: grid.widest, Widths: c.rows.levelWidths(grid),
				Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#" + rca.NodeTransaction + "=" + t.name},
				Points:   make([]rca.SeriesPoint, len(windows))}
			noise, valid := samplingNoise{squares: squares[part]}, false
			for i, w := range windows {
				noise.window(sums[i][part], counts[i])
				s.Points[i].At = w.start
				if counts[i] >= rca.DependencyMinRequests {
					s.Points[i].Value, s.Points[i].Valid, s.Points[i].Count = sums[i][part]/float64(counts[i]), true, int32(counts[i])
					valid = true
				}
			}
			if s.Noise = noise.deviation(); valid {
				out = append(out, s)
			}
		}
	}
	return out
}
