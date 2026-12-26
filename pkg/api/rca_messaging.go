package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Messaging limitations: queues left out, intervals or polls that lost part of
// what they measured, observations too old to use, broker entities no request
// of the run names, and brokers' series the series budget had no room for.
const (
	limitationMessagingDimensionsCut = "messaging_dimensions_cut"
	limitationMessagingIncomplete    = "messaging_evidence_incomplete"
	limitationBrokerSnapshotStale    = "broker_snapshot_stale"
	limitationBrokerEntityUnmatched  = "broker_entity_unmatched"
	limitationManagementSeriesCut    = "management_series_truncated"
)

// managementMetricVersion marks the monitor points that repeat what the
// management snapshots hold.
const managementMetricVersion = "apexload.messaging_management.v1"

// maxMessagingCells bounds the per-interval counts one run's client messaging
// holds (48 bytes each); over it the windows widen, and then the least busy
// queues give way. A variable so tests can reach it.
var maxMessagingCells = 1 << 19

// messagingFamily is the protocol family a messaging summary files a
// dependency type under, or "".
func messagingFamily(dependencyType string) string {
	kind := strings.ToLower(strings.TrimSpace(dependencyType))
	for _, family := range []string{"kafka", "eventhubs", "jms"} {
		if strings.HasPrefix(kind, family) {
			return family
		}
	}
	return ""
}

// messagingTarget is a queue, topic or hub as one protocol family's summaries
// name it.
type messagingTarget struct{ family, source string }

// messagingMeasures are what the clients measured of their messages, in the
// order of messagingCell's fields.
var messagingMeasures = [...]struct {
	name, kind, unit string
	of               func(protocol.MessagingDimension) (sum float64, count int64, peak float64)
}{
	{"ack_ms", signatures.KindDownstreamLatency, "ms", func(d protocol.MessagingDimension) (float64, int64, float64) {
		return d.Ack.Sum, d.Ack.Count, d.Ack.Max
	}},
	{"age_ms", signatures.KindConsumerLag, "ms", func(d protocol.MessagingDimension) (float64, int64, float64) {
		return d.Age.Sum, d.Age.Count, d.Age.Max
	}},
	{"offset_lag", signatures.KindConsumerLag, rca.SeriesUnitMessages, func(d protocol.MessagingDimension) (float64, int64, float64) {
		return d.Offset.Sum, d.Offset.Count, d.Offset.Max
	}},
	{messagingRedeliveryRate, signatures.KindRetries, rca.SeriesUnitPer100Messages, func(d protocol.MessagingDimension) (float64, int64, float64) {
		return float64(d.Redelivered) * 100, d.Received, 0
	}},
}

const messagingRedeliveryRate = "redelivery_rate"

// messagingCell is one window: each measure's sum and how many messages it is
// over.
type messagingCell struct {
	sums   [len(messagingMeasures)]float64
	counts [len(messagingMeasures)]int32
}

func (c *messagingCell) join(other messagingCell) {
	for i := range messagingMeasures {
		c.sums[i] += other.sums[i]
		c.counts[i] = addCount(c.counts[i], int64(other.counts[i]))
	}
}

func addCount(a int32, b int64) int32 { return int32(min(int64(a)+b, math.MaxInt32)) }

// messagingQueue is one dependency's messages as the run's clients saw them.
type messagingQueue struct {
	label, family string
	nodes         []string
	operations    int64
	cells         []messagingCell
	totals        messagingCell
	peaks         [len(messagingMeasures)]float64
	// noise is how far one message is from the mean of its window.
	noise [len(messagingMeasures)]float64
}

// messagingCollector reads the interval summaries' messaging measures as series
// of the dependencies the run's rows named. The summaries know a queue by its
// name and protocol family alone; which dependency that is comes from the rows.
type messagingCollector struct {
	rows      rcaRowWindows
	summaries []IntervalSummaryRecord
	file      string
	// labels are the dependencies each action's rows named per target, and
	// targets those of every action.
	labels  map[string]map[messagingTarget][]string
	targets map[messagingTarget][]string
	peer    *messagingCollector

	built     bool
	queues    map[string]*messagingQueue
	maxPoints int
	// left and overflow are the queues over the bounds, and lossy the
	// intervals that dropped some of what they saw.
	left, overflow, lossy int
}

func newMessagingCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *messagingCollector {
	c := &messagingCollector{rows: newRCARowWindows(manifest, summaries), file: firstNonEmpty(manifest.IntervalSummariesFile, "interval_summaries.jsonl"),
		labels: map[string]map[messagingTarget][]string{}, targets: map[messagingTarget][]string{}, queues: map[string]*messagingQueue{}}
	c.summaries = slices.Clone(summaries)
	// The order rcaRowWindows numbers them in.
	sort.SliceStable(c.summaries, func(i, j int) bool { return c.summaries[i].Timestamp.Before(c.summaries[j].Timestamp) })
	return c
}

func (c *messagingCollector) add(tx *TransactionEvent) {
	family := messagingFamily(tx.DependencyType)
	if family == "" && !brokerDependency(tx.DependencyType) || tx.DependencyTarget == "" {
		return
	}
	target := messagingTarget{family, strings.TrimSpace(tx.DependencyTarget)}
	label := rca.DependencyLabel(tx.DependencyType, tx.DependencyTarget)
	if slices.Contains(c.labels[tx.ActionName][target], label) {
		return
	}
	if _, known := c.targets[target]; !known && len(c.targets) >= rca.MaxMessagingCandidates {
		return
	}
	if !slices.Contains(c.targets[target], label) {
		c.targets[target] = append(c.targets[target], label)
	}
	if c.labels[tx.ActionName] == nil {
		if len(c.labels) >= rca.MaxMessagingCandidates {
			return
		}
		c.labels[tx.ActionName] = map[messagingTarget][]string{}
	}
	c.labels[tx.ActionName][target] = append(c.labels[tx.ActionName][target], label)
}

// dependency is the one dependency an action's messages of a target belong to,
// or, when its rows do not say which, a label for all of the target's.
func (c *messagingCollector) dependency(action string, target messagingTarget) (string, []string) {
	for _, prefix := range []string{"child:", "aggregate:"} {
		action = strings.TrimPrefix(action, prefix)
	}
	if labels := c.labels[action][target]; len(labels) == 1 {
		return labels[0], []string{rca.DependencyNodeID(labels[0])}
	}
	label := rca.DependencyLabel(target.family, target.source)
	nodes := []string{}
	for _, l := range slices.Sorted(slices.Values(c.targets[target])) {
		nodes = append(nodes, rca.DependencyNodeID(l))
	}
	if len(nodes) == 0 {
		nodes = []string{rca.DependencyNodeID(label)}
	}
	return label, nodes
}

// each visits every measured dimension with the native window it fell in.
func (c *messagingCollector) each(visit func(window int, queue string, nodes []string, d protocol.MessagingDimension)) {
	type key struct {
		action string
		target messagingTarget
	}
	type owner struct {
		label string
		nodes []string
	}
	owners := map[key]owner{}
	for i, w := range c.rows.native {
		messaging := c.summaries[w.summary].Messaging
		for _, action := range slices.Sorted(maps.Keys(messaging)) {
			if action == "__other__" || messaging[action] == nil {
				continue
			}
			for _, d := range messaging[action].Dimensions {
				if d.Source == "" || d.Protocol == "" {
					continue
				}
				k := key{action, messagingTarget{d.Protocol, d.Source}}
				o, seen := owners[k]
				if !seen {
					o.label, o.nodes = c.dependency(action, k.target)
					if len(owners) < rca.MaxMessagingCandidates {
						owners[k] = o
					}
				}
				visit(i, o.label, o.nodes, d)
			}
		}
	}
}

// messagingLoss reports whether a summary dropped some of what it saw, apart
// from single measures it says were not observed.
func messagingLoss(s *protocol.MessagingSummary) bool {
	if s == nil || !s.Incomplete {
		return false
	}
	return len(s.Dimensions) == 0 || len(s.Dimensions) >= protocol.MaxMessagingDimensions ||
		!slices.ContainsFunc(s.Dimensions, func(d protocol.MessagingDimension) bool { return d.Evidence != nil && d.Evidence.Incomplete })
}

// build counts the busiest queues' messages per window, once.
func (c *messagingCollector) build() {
	if c.built {
		return
	}
	c.built = true
	for _, w := range c.rows.native {
		for action, s := range c.summaries[w.summary].Messaging {
			if messagingLoss(s) || action == "__other__" {
				c.lossy++
				break
			}
		}
	}
	over := map[string]bool{}
	c.each(func(_ int, label string, nodes []string, d protocol.MessagingDimension) {
		q := c.queues[label]
		if q == nil {
			if len(c.queues) >= rca.MaxMessagingCandidates {
				if len(over) < rca.MaxMessagingCandidates {
					over[label] = true
				}
				return
			}
			q = &messagingQueue{label: label, family: d.Protocol, nodes: nodes}
			c.queues[label] = q
		}
		q.operations += d.Operations
	})
	c.overflow = len(over)
	ordered := slices.SortedFunc(maps.Values(c.queues), func(a, b *messagingQueue) int {
		return cmp.Or(cmp.Compare(b.operations, a.operations), cmp.Compare(a.label, b.label))
	})
	keep := min(len(ordered), rca.MaxMessagingDimensions)
	for keep > 1 && keep*len(c.rows.windows) > maxMessagingCells {
		if c.rows.widen() == nil {
			keep = max(maxMessagingCells/len(c.rows.windows), 1)
			break
		}
	}
	for _, q := range ordered[keep:] {
		delete(c.queues, q.label)
		c.left++
	}
	for _, q := range ordered[:keep] {
		q.cells = make([]messagingCell, len(c.rows.windows))
	}
	c.each(func(native int, label string, _ []string, d protocol.MessagingDimension) {
		q := c.queues[label]
		if q == nil {
			return
		}
		var cell messagingCell
		for i, m := range messagingMeasures {
			sum, count, peak := m.of(d)
			cell.sums[i], cell.counts[i] = sum, addCount(0, count)
			q.peaks[i] = max(q.peaks[i], peak)
		}
		q.cells[c.rows.of[native]].join(cell)
		q.totals.join(cell)
	})
	series := 0
	for _, q := range c.queues {
		for i := range messagingMeasures {
			q.noise[i] = q.messageNoise(i)
			if q.totals.counts[i] >= rca.DependencyMinRequests {
				series++
			}
		}
	}
	c.maxPoints = rowSeriesPoints(series)
}

// messageNoise estimates how far one message is from its window's mean. The
// summaries keep no squares, so it comes from how much the means of windows
// next to each other differ for the number of messages in them.
func (q *messagingQueue) messageNoise(measure int) float64 {
	sum, pairs := 0.0, 0
	for i := 1; i < len(q.cells); i++ {
		a, b := &q.cells[i-1], &q.cells[i]
		if a.counts[measure] == 0 || b.counts[measure] == 0 {
			continue
		}
		n, m := float64(a.counts[measure]), float64(b.counts[measure])
		diff := a.sums[measure]/n - b.sums[measure]/m
		sum += diff * diff / (1/n + 1/m)
		pairs++
	}
	if pairs == 0 {
		return 0
	}
	return math.Sqrt(sum / float64(pairs))
}

func (c *messagingCollector) needsOf(q *messagingQueue, measure int) (int, rowNeeds) {
	first := max(slices.IndexFunc(q.cells, func(cell messagingCell) bool { return cell.counts[measure] > 0 }), 0)
	counts := make([]int, len(q.cells)-first)
	for i := range counts {
		counts[i] = int(q.cells[first+i].counts[measure])
	}
	return first, c.rows.needs(first, counts, rca.DependencyMinRequests, rca.RatePoolRequests, c.maxPoints)
}

// series are the busiest queues' client measures, each a mean over its
// window's messages.
func (c *messagingCollector) series() ([]rca.Series, []rca.Limitation) {
	c.build()
	if c.peer != nil {
		c.peer.build()
	}
	var out []rca.Series
	var limitations []rca.Limitation
	sparse := 0
	ordered := slices.SortedFunc(maps.Values(c.queues), func(a, b *messagingQueue) int {
		return cmp.Or(cmp.Compare(b.operations, a.operations), cmp.Compare(a.label, b.label))
	})
	for _, q := range ordered {
		for i, m := range messagingMeasures {
			total := q.totals.counts[i]
			// Kafka and Event Hubs consumers are not told of a redelivery.
			if total == 0 || m.name == messagingRedeliveryRate && q.family != "jms" && q.totals.sums[i] == 0 {
				continue
			}
			if total < rca.DependencyMinRequests {
				sparse++
				continue
			}
			first, needs := c.needsOf(q, i)
			if needs.share() < 0.5 {
				sparse++
			}
			grid := needs.agree(nil)
			if c.peer != nil {
				if other := c.peer.queues[q.label]; other != nil && other.totals.counts[i] > 0 {
					_, theirs := c.peer.needsOf(other, i)
					grid = needs.agree(&theirs)
				}
			}
			windows, to := c.rows.join(first, grid)
			cells := make([]messagingCell, len(windows))
			for at, cell := range q.cells[first:] {
				cells[to[at]].join(cell)
			}
			locator := c.file + "#messaging=" + url.QueryEscape(q.label) + "&metric=" + m.name
			if q.peaks[i] > 0 {
				locator += fmt.Sprintf("&max=%.0f", q.peaks[i])
			}
			s := rca.Series{ID: rca.NodeDependency + "/" + q.label + "/" + rca.SeriesMessaging + "/" + m.name, Kind: rca.SeriesClient, Unit: m.unit, Observation: rca.ObservationInterval,
				Bucket: grid.widest, Widths: c.rows.levelWidths(grid), Measures: m.kind, Role: rca.RoleCause, Nodes: slices.Clone(q.nodes),
				Evidence: rca.EvidenceRef{Kind: "interval", Locator: locator}, Points: make([]rca.SeriesPoint, len(cells))}
			if m.name == messagingRedeliveryRate {
				// A message was delivered before or it was not.
				s.Dispersion = 100
			} else {
				s.Noise = q.noise[i]
			}
			valid := false
			for at, cell := range cells {
				s.Points[at].At = windows[at].start
				if n := cell.counts[i]; n >= rca.DependencyMinRequests {
					s.Points[at].Value, s.Points[at].Valid, s.Points[at].Count = cell.sums[i]/float64(n), true, n
					valid = true
				}
			}
			if !valid {
				sparse++
				continue
			}
			out = append(out, s)
		}
	}
	if cut := c.left + c.overflow; cut > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationMessagingDimensionsCut, Detail: fmt.Sprintf("the client measures of the %d busiest queues and topics were judged; those of at least %d more were left out", len(ordered), cut)})
	}
	if c.lossy > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationMessagingIncomplete, Detail: fmt.Sprintf("%d of %d intervals dropped part of what the clients measured of their messages, so their means are over the rest", c.lossy, len(c.rows.native))})
	}
	if sparse > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationMessagingIncomplete, Detail: fmt.Sprintf("%d client measures of a queue had fewer than %d messages in most windows, however wide, so changes of those may be missed", sparse, rca.DependencyMinRequests)})
	}
	if len(out) > 0 && c.rows.width > c.rows.base {
		limitations = append(limitations, rca.Limitation{Code: limitationRowWindowsWidened, Detail: fmt.Sprintf("the clients' messaging was counted on windows of %s instead of %s, to stay within the collector's memory bound", c.rows.width, c.rows.base)})
	}
	return out, limitations
}

// brokerDependency reports whether a dependency type is a message broker's.
func brokerDependency(dependencyType string) bool {
	kind := strings.ToLower(dependencyType)
	return messagingFamily(kind) != "" || slices.ContainsFunc([]string{"servicebus", "service_bus", "solace", "amqp", "ibmmq", "ibm_mq"}, func(name string) bool { return strings.HasPrefix(kind, name) })
}

// brokerEntity is one queue, subscription or consumer group of one source.
type brokerEntity struct {
	source, scope, kind string
	// name is the queue's or topic's, topic says which, and part the
	// subscription or consumer group.
	name, part string
	topic      bool
}

func brokerEntityOf(source string, e analysis.ManagementEntity) brokerEntity {
	out := brokerEntity{source: source, kind: e.Kind()}
	switch {
	case e.Kafka != nil:
		out.name, out.part, out.topic = e.Kafka.Topic, e.Kafka.Group, true
	case e.ServiceBus != nil && e.ServiceBus.Queue != "":
		out.name = e.ServiceBus.Queue
	case e.ServiceBus != nil:
		out.name, out.part, out.topic = e.ServiceBus.Topic, e.ServiceBus.Subscription, true
	case e.Solace != nil:
		out.scope, out.name = e.Solace.VPN, e.Solace.Queue
		if out.name == "" {
			out.name, out.topic = e.Solace.TopicEndpoint, true
		}
	case e.IBMMQ != nil:
		out.scope, out.name = e.IBMMQ.QueueManager, e.IBMMQ.Queue
	}
	return out
}

// takes reports whether a dependency label is of this entity by its type.
func (e brokerEntity) takes(label string) bool {
	kind, _, _ := strings.Cut(strings.ToLower(label), ":")
	if (e.kind == analysis.ManagementKindKafka) != strings.HasPrefix(kind, "kafka") || strings.HasPrefix(kind, "eventhubs") {
		return false
	}
	return e.kind == analysis.ManagementKindKafka || !strings.Contains(kind, "queue") && !strings.Contains(kind, "topic") || strings.Contains(kind, "topic") == e.topic
}

// subscriptionPath is the address a Service Bus subscription is consumed
// under, "" for anything else. Its topic's own name is a publisher's.
func (e brokerEntity) subscriptionPath() string {
	if e.kind != analysis.ManagementKindServiceBus || e.part == "" {
		return ""
	}
	return e.name + "/subscriptions/" + e.part
}

// names are what a client can call the entity: its name and, for IBM MQ, the
// queue URIs that JMS writes.
func (e brokerEntity) names() []string {
	if e.kind != analysis.ManagementKindIBMMQ {
		return []string{e.name}
	}
	return []string{e.name, "queue:///" + e.name, "queue://" + e.scope + "/" + e.name}
}

// targetsOf are the labels of the dependencies reached under a name an entity
// has. Service Bus does not tell names apart by case, nor by a slash at an end.
func (c *messagingCollector) targetsOf(e brokerEntity, target messagingTarget) []string {
	if e.kind != analysis.ManagementKindServiceBus {
		return c.targets[target]
	}
	var out []string
	for known, labels := range c.targets {
		if known.family == target.family && strings.EqualFold(strings.Trim(known.source, "/"), target.source) {
			out = append(out, labels...)
		}
	}
	return out // dependencies sorts them.
}

// dependencies are the labels of the dependencies the run reached under the
// entity's name. A subscription's consumer comes before what its topic's
// name alone matches.
func (c *messagingCollector) dependencies(e brokerEntity) []string {
	var out []string
	if path := e.subscriptionPath(); path != "" {
		for _, family := range []string{"jms", ""} {
			out = append(out, c.targetsOf(e, messagingTarget{family, path})...)
		}
		if len(out) > 0 {
			slices.Sort(out)
			return out
		}
	}
	for _, family := range []string{"kafka", "jms", ""} {
		for _, name := range e.names() {
			for _, label := range c.targetsOf(e, messagingTarget{family, name}) {
				if e.takes(label) {
					out = append(out, label)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func (e brokerEntity) describe() string {
	name := printableSource(e.name)
	if e.part != "" {
		name += " (" + printableSource(e.part) + ")"
	}
	return name + " of " + printableSource(e.source)
}

// brokerStats is what a first pass over the snapshots learns of an entity.
type brokerStats struct {
	entity brokerEntity
	labels []string
	peak   float64
	// transfer says a message the queue forwards could not be delivered.
	transfer bool
	// seen are the partitions listed, and lags how often each one's lag was
	// known per isolation.
	seen map[int32]bool
	lags [len(kafkaIsolations)]map[int32]int
	// isolation and partitions are what choose settled on.
	isolation  string
	partitions map[int32]bool
	// most is the most messages the queue could hold when last read.
	most float64
}

// kafkaIsolations are the two ends of a partition a lag can be measured to. A
// snapshot does not say which its source chose, so one of them serves an
// entity throughout: the high watermark, unless that was seen less often.
var kafkaIsolations = [...]string{"read_uncommitted", "read_committed"}

// choose settles which end of its partitions a group's lag is measured to, and
// the partitions it is over: those known at least half as often as the best
// known one, so that a partition hardly ever committed to does not leave the
// whole group without a lag.
func (s *brokerStats) choose() {
	best, total := 0, [len(kafkaIsolations)]int{}
	for i, lags := range s.lags {
		for _, n := range lags {
			total[i] += n
		}
		if total[i] > total[best] {
			best = i
		}
	}
	s.isolation, s.partitions = kafkaIsolations[best], map[int32]bool{}
	most := 0
	for _, n := range s.lags[best] {
		most = max(most, n)
	}
	for partition, n := range s.lags[best] {
		if 2*n >= most {
			s.partitions[partition] = true
		}
	}
}

func observedInteger(v analysis.ManagementInteger) (float64, bool) {
	if v.State != analysis.ManagementStateObserved || v.Value == nil {
		return 0, false
	}
	n, err := analysis.ParseManagementInteger(*v.Value)
	return float64(n), err == nil
}

// brokerPoll is what one snapshot says of one entity.
type brokerPoll struct {
	depth, lag, dead, transfer, age        float64
	hasDepth, hasDead, hasTransfer, hasAge bool
	partitions                             map[int32]bool
}

// readBrokerSeries reads the message brokers' own state of the run's queues
// from the management snapshots: their depth, a consumer group's lag over all
// of its partitions, and dead letters, those of forwarded messages apart. An entity named exactly as a dependency
// of the run belongs to it. A poll that observed nothing, or only what was
// older than the time between polls, is a gap.
func readBrokerSeries(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, clients *messagingCollector, budgeter *rca.Budgeter, limit, maxPoints int) (series, leftOut []rca.Series, limits []rca.Limitation, err error) {
	if manifest.MonitorManagementFile == "" || clients == nil {
		return nil, nil, nil, nil
	}
	var limitations []rca.Limitation
	read := 0
	each := func(visit func(*MonitorManagementRecord, *analysis.MessagingManagementSnapshot)) error {
		err := forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.MonitorManagementFile }, func(r *MonitorManagementRecord) error {
			if read++; read%200 == 0 && budgeter.Exhausted() {
				return errRCADetectionStopped
			}
			if s := r.Evidence.MessagingManagement; s != nil && !s.CompletedAt.IsZero() {
				visit(r, s)
			}
			return ctx.Err()
		})
		return err
	}
	stopped := func(err error) error {
		if errors.Is(err, errRCADetectionStopped) {
			limitations = append(limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: "the analysis budget stopped the read of the brokers' state before every poll was collected"})
			return nil
		}
		return err
	}
	stats := map[brokerEntity]*brokerStats{}
	intervals := map[string]int{}
	// clocks is the least time between a poll and its receipt per source: the
	// collector's clock is off by no more than the transport adds to that.
	clocks := map[string]time.Duration{}
	overflow, polls := 0, 0
	if err := stopped(each(func(r *MonitorManagementRecord, s *analysis.MessagingManagementSnapshot) {
		polls++
		intervals[s.SourceID] = max(intervals[s.SourceID], s.IntervalSeconds)
		if off := r.ReceivedAt.Sub(s.CompletedAt).Abs(); !r.ReceivedAt.IsZero() {
			if least, seen := clocks[s.SourceID]; !seen || off < least {
				clocks[s.SourceID] = off
			}
		}
		for _, row := range s.Rows {
			entity := brokerEntityOf(s.SourceID, row.Entity)
			e := stats[entity]
			if e == nil {
				if len(stats) >= rca.MaxMessagingCandidates {
					overflow++
					continue
				}
				e = &brokerStats{entity: entity, labels: clients.dependencies(entity), seen: map[int32]bool{}}
				stats[entity] = e
			}
			if row.Entity.Kafka != nil {
				e.seen[row.Entity.Kafka.Partition] = true
			}
			switch {
			case row.KafkaOffsets != nil:
				for i, isolation := range kafkaIsolations {
					if lag, err := row.KafkaOffsets.Lag(isolation); err == nil {
						if v, ok := observedInteger(lag); ok {
							if e.lags[i] == nil {
								e.lags[i] = map[int32]int{}
							}
							e.lags[i][row.Entity.Kafka.Partition]++
							e.peak = max(e.peak, v)
						}
					}
				}
			case row.ServiceBusRuntime != nil:
				active, _ := observedInteger(row.ServiceBusRuntime.Active)
				dead, _ := observedInteger(row.ServiceBusRuntime.DeadLetter)
				transfer, _ := observedInteger(row.ServiceBusRuntime.TransferDeadLetter)
				e.transfer = e.transfer || transfer > 0
				e.peak = max(e.peak, active, dead, transfer)
			case row.SolaceSEMP != nil:
				depth, _ := observedInteger(row.SolaceSEMP.Depth)
				e.peak = max(e.peak, depth)
			case row.IBMMQQueue != nil:
				depth, _ := observedInteger(row.IBMMQQueue.Depth)
				e.peak = max(e.peak, depth)
				if most, ok := observedInteger(row.IBMMQQueue.MaxDepth); ok {
					e.most = most
				}
			}
		}
	})); err != nil || len(limitations) > 0 {
		return nil, nil, limitations, err
	}
	if len(stats) == 0 {
		if polls > 0 {
			limitations = append(limitations, rca.Limitation{Code: limitationBrokerSnapshotStale, Detail: fmt.Sprintf("none of %d polls of the brokers observed anything", polls)})
		}
		return nil, nil, limitations, nil
	}
	// A name two brokers share does not say which of them the run used.
	brokers := map[string]map[[2]string]bool{}
	for _, e := range stats {
		for _, label := range e.labels {
			if brokers[label] == nil {
				brokers[label] = map[[2]string]bool{}
			}
			brokers[label][[2]string{e.entity.source, e.entity.scope}] = true
		}
	}
	ordered := slices.Collect(maps.Values(stats))
	for _, e := range ordered {
		if slices.ContainsFunc(e.labels, func(label string) bool { return len(brokers[label]) > 1 }) {
			e.labels = nil
		}
	}
	slices.SortFunc(ordered, func(a, b *brokerStats) int {
		x, y := a.entity, b.entity
		return cmp.Or(cmp.Compare(min(len(b.labels), 1), min(len(a.labels), 1)), cmp.Compare(b.peak, a.peak), cmp.Compare(x.source, y.source), cmp.Compare(x.scope, y.scope),
			cmp.Compare(x.name, y.name), cmp.Compare(x.part, y.part))
	})
	if cut := len(ordered) - rca.MaxBrokerEntities + min(overflow, 1); cut > 0 && len(ordered) > rca.MaxBrokerEntities {
		limitations = append(limitations, rca.Limitation{Code: limitationMessagingDimensionsCut, Detail: fmt.Sprintf("the broker's state of %d queues, subscriptions and consumer groups was judged, those of the run's own first; %d more were left out", rca.MaxBrokerEntities, cut)})
		ordered = ordered[:rca.MaxBrokerEntities]
	}
	unmatched, silent := []string{}, 0
	kept := map[brokerEntity]*brokerStats{}
	bySource := map[string][]*brokerStats{}
	for _, e := range ordered {
		kept[e.entity] = e
		bySource[e.entity.source] = append(bySource[e.entity.source], e)
		if len(e.labels) == 0 {
			unmatched = append(unmatched, e.entity.describe())
		}
		e.choose()
		silent += len(e.seen) - len(e.partitions)
	}
	reader := newRCASeriesReader(limit, min(rowSeriesPoints(2*len(ordered)), max(maxPoints, 1)))
	templates := map[brokerEntity]map[string]*rca.Series{}
	template := func(e *brokerStats, measure, kind string) *rca.Series {
		if found := templates[e.entity][measure]; found != nil {
			return found
		}
		if templates[e.entity] == nil {
			templates[e.entity] = map[string]*rca.Series{}
		}
		s := brokerSeries(e, measure, kind, manifest.MonitorManagementFile, time.Duration(intervals[e.entity.source])*time.Second, clocks[e.entity.source])
		templates[e.entity][measure] = &s
		return &s
	}
	staleness := map[string][2]int{}
	if err := stopped(each(func(_ *MonitorManagementRecord, s *analysis.MessagingManagementSnapshot) {
		oldest := int64(s.IntervalSeconds) * 1000 * rca.BrokerMaxAgePolls
		polls := map[brokerEntity]*brokerPoll{}
		stale := len(s.Rows) == 0
		for _, row := range s.Rows {
			entity := brokerEntityOf(s.SourceID, row.Entity)
			e := kept[entity]
			if e == nil {
				continue
			}
			p := polls[entity]
			if p == nil {
				p = &brokerPoll{partitions: map[int32]bool{}}
				polls[entity] = p
			}
			if row.State != analysis.ManagementStateObserved || row.ObservationAgeMS == nil || *row.ObservationAgeMS > oldest {
				stale = true
				continue
			}
			switch {
			case row.KafkaOffsets != nil:
				if lag, err := row.QualifiedKafkaLag(e.isolation, oldest); err == nil {
					if v, ok := observedInteger(lag); ok && e.partitions[row.Entity.Kafka.Partition] && !p.partitions[row.Entity.Kafka.Partition] {
						p.lag += v
						p.partitions[row.Entity.Kafka.Partition] = true
					}
				}
			case row.ServiceBusRuntime != nil:
				p.depth, p.hasDepth = observedInteger(row.ServiceBusRuntime.Active)
				p.dead, p.hasDead = observedInteger(row.ServiceBusRuntime.DeadLetter)
				p.transfer, p.hasTransfer = observedInteger(row.ServiceBusRuntime.TransferDeadLetter)
			case row.SolaceSEMP != nil:
				p.depth, p.hasDepth = observedInteger(row.SolaceSEMP.Depth)
			case row.IBMMQQueue != nil:
				p.depth, p.hasDepth = observedInteger(row.IBMMQQueue.Depth)
				p.age, p.hasAge = observedInteger(row.IBMMQQueue.OldestMessageAgeSeconds)
			}
		}
		at := s.CompletedAt.UTC()
		for _, e := range bySource[s.SourceID] {
			p := polls[e.entity]
			if p == nil {
				p = &brokerPoll{}
			}
			point := func(measure, kind string, value float64, valid bool) {
				reader.add(template(e, measure, kind), rca.SeriesPoint{At: at, Value: value, Valid: valid})
			}
			if e.entity.kind == analysis.ManagementKindKafka {
				if len(e.partitions) > 0 {
					// The lag of some partitions is not the group's.
					point("lag", signatures.KindConsumerLag, p.lag, len(p.partitions) == len(e.partitions))
				}
				continue
			}
			point("depth", signatures.KindQueueDepth, p.depth, p.hasDepth)
			if e.entity.kind == analysis.ManagementKindIBMMQ {
				point("oldest_age_ms", signatures.KindConsumerLag, p.age*1000, p.hasAge)
			}
			if e.entity.kind == analysis.ManagementKindServiceBus {
				point("dead_letter", signatures.KindDeadLetters, p.dead, p.hasDead)
				if e.transfer {
					point("transfer_dead_letter", signatures.KindDeadLetters, p.transfer, p.hasTransfer)
				}
			}
		}
		count := staleness[s.SourceID]
		count[1]++
		if stale {
			count[0]++
		}
		staleness[s.SourceID] = count
	})); err != nil {
		return nil, nil, limitations, err
	}
	var old []string
	for _, source := range slices.Sorted(maps.Keys(staleness)) {
		if count := staleness[source]; count[0] > 0 {
			old = append(old, fmt.Sprintf("%s: %d of %d", printableSource(source), count[0], count[1]))
		}
	}
	if len(old) > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationBrokerSnapshotStale, Detail: "polls of a broker that failed, or observed something longer ago than the time between polls, are gaps in its series: " + listSome(old, "; ")})
	}
	if len(unmatched) > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationBrokerEntityUnmatched, Detail: fmt.Sprintf("%d broker queues, subscriptions or consumer groups have the name of no dependency of the run, or one that several brokers use, so nothing connects them to a transaction: %s", len(unmatched), listSome(unmatched, ", "))})
	}
	if silent > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationMessagingIncomplete, Detail: fmt.Sprintf("%d partitions seldom or never reported both a committed offset and an end, so they are not in their consumer group's lag", silent)})
	}
	if len(reader.left) > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationManagementSeriesCut, Detail: fmt.Sprintf("the series budget left out %d series of the brokers' state", len(reader.left))})
	}
	out := slices.DeleteFunc(reader.list(), func(s rca.Series) bool {
		return !slices.ContainsFunc(s.Points, func(p rca.SeriesPoint) bool { return p.Valid })
	})
	return out, reader.leftOut(), limitations, nil
}

// listSome names the first items and counts the rest.
func listSome(items []string, separator string) string {
	if more := len(items) - maxRCAListedSources; more > 0 {
		items = append(slices.Clone(items[:maxRCAListedSources]), fmt.Sprintf("%d more", more))
	}
	return strings.Join(items, separator)
}

// brokerSeries is one measure of an entity, without its points.
func brokerSeries(e *brokerStats, measure, kind, file string, interval, clock time.Duration) rca.Series {
	id, nodes := rca.SeriesBroker+"/"+e.entity.source+"/", []string{}
	if len(e.labels) > 0 {
		id = rca.NodeDependency + "/" + e.labels[0] + "/" + rca.SeriesBroker + "/"
		for _, label := range e.labels {
			nodes = append(nodes, rca.DependencyNodeID(label))
		}
	} else {
		if e.entity.scope != "" {
			id += e.entity.scope + "/"
		}
		id += e.entity.name + "/"
	}
	if e.entity.part != "" {
		id += e.entity.part + "/"
	}
	locator := file + "#source=" + url.QueryEscape(e.entity.source) + "&entity=" + url.QueryEscape(e.entity.name)
	if e.entity.part != "" {
		locator += "&part=" + url.QueryEscape(e.entity.part)
	}
	locator += "&metric=" + measure
	if measure == "lag" {
		locator += "&isolation=" + e.isolation
	}
	part := ""
	if e.entity.kind == analysis.ManagementKindServiceBus {
		part = e.entity.part
	}
	unit, semantics := rca.SeriesUnitMessages, signatures.Semantics{}
	if measure == "oldest_age_ms" {
		unit = "ms"
	} else if measure == "depth" && e.most > 0 {
		semantics.Bound = signatures.Bound{Value: e.most, Source: signatures.BoundDeclared}
	}
	return rca.Series{ID: id + measure, Kind: rca.SeriesBroker, Part: part, Unit: unit, Semantics: semantics, Observation: rca.ObservationSnapshot, Bucket: interval, ClockUncertainty: min(clock, interval),
		Measures: kind, Role: rca.RoleCause, Nodes: append(nodes, rca.InfrastructureNodeID("queue", e.entity.name)),
		Evidence: rca.EvidenceRef{Kind: "monitor_series", Locator: locator}}
}
