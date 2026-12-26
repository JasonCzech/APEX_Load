package api

import (
	"context"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

func messagingRow(action, kind, target string) *TransactionEvent {
	return &TransactionEvent{Timestamp: exemplarFixtureStart.Add(time.Second), Population: "action", ActionName: action, DependencyType: kind, DependencyTarget: target, Success: true}
}

// consumed is one window in which a consumer took n messages of a mean age.
func consumed(family, source string, n int64, age float64) protocol.MessagingDimension {
	d := protocol.MessagingDimension{Protocol: family, Source: source, Operations: n, Received: n}
	d.Age.Sum, d.Age.Count, d.Age.Max = age*float64(n), n, age*2
	return d
}

func messagingWindows(seconds int, dimensions func(i int) []protocol.MessagingDimension) []IntervalSummaryRecord {
	out := secondWindows(seconds)
	for i := range out {
		if d := dimensions(i); len(d) > 0 {
			out[i].Messaging = map[string]*protocol.MessagingSummary{"Consume": {Dimensions: d}}
		}
	}
	return out
}

// On windows of a second holding a few messages each, a steady message age is
// no change however much single messages differ, and a rise is one.
func TestRCAMessageAgeOnSecondWindows(t *testing.T) {
	const seconds = 1800
	levels := []rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(seconds * time.Second), VUsers: 5}}
	for _, rate := range []float64{1, 3, 20} {
		constant, found := 0, 0
		for seed := range int64(10) {
			for _, rise := range []float64{0, 600} {
				rng := rand.New(rand.NewSource(seed))
				summaries := messagingWindows(seconds, func(i int) []protocol.MessagingDimension {
					var d protocol.MessagingDimension
					for at := rng.ExpFloat64() / rate; at < 1; at += rng.ExpFloat64() / rate {
						age := rng.ExpFloat64() * 200
						if i >= 1200 {
							age += rise
						}
						one := consumed("jms", "orders", 1, age)
						d.Protocol, d.Source, d.Operations, d.Received = one.Protocol, one.Source, d.Operations+1, d.Received+1
						d.Age.Sum, d.Age.Count, d.Age.Max = d.Age.Sum+age, d.Age.Count+1, max(d.Age.Max, age)
					}
					if d.Operations == 0 {
						return nil
					}
					return []protocol.MessagingDimension{d}
				})
				c := newMessagingCollector(&RunArchiveManifest{}, summaries)
				c.rows.levels = levels
				c.add(messagingRow("Consume", "jms_queue", "orders"))
				series, limitations := c.series()
				if len(limitations) > 0 {
					t.Fatalf("rate %v: %+v", rate, limitations)
				}
				anomalies, _, _ := rca.Detect(rca.DetectionInput{Series: series, Levels: levels}, rca.DefaultDetectParams, nil)
				for _, a := range anomalies {
					if a.Series != "dependency/jms_queue:orders/messaging/age_ms" {
						t.Fatalf("%+v", a)
					}
					if rise == 0 {
						constant++
					} else if a.Direction == rca.DirectionIncrease && a.Onset.Sub(levels[0].Start.Add(1200*time.Second)).Abs() <= 90*time.Second {
						found++
					}
				}
			}
		}
		if constant > 2 || found < 9 {
			t.Errorf("rate %v: %d changes in 10 steady runs, the rise found in %d of 10", rate, constant, found)
		}
	}
}

// Each measure is the mean over its messages, on the dependency its rows name.
func TestRCAMessagingSeries(t *testing.T) {
	summaries := messagingWindows(60, func(i int) []protocol.MessagingDimension {
		jms := consumed("jms", "orders", 25, 40)
		jms.Redelivered = 1
		kafka := protocol.MessagingDimension{Protocol: "kafka", Source: "events", Operations: 30, Received: 30}
		kafka.Offset.Sum, kafka.Offset.Count = 300, 30
		kafka.Ack.Sum, kafka.Ack.Count = 90, 30
		rare := consumed("jms", "audit", 1, 5)
		if i > 1 {
			return []protocol.MessagingDimension{jms, kafka}
		}
		return []protocol.MessagingDimension{jms, kafka, rare}
	})
	summaries[4].Messaging["__other__"] = &protocol.MessagingSummary{Dimensions: []protocol.MessagingDimension{consumed("jms", "hidden", 50, 1)}}
	c := newMessagingCollector(&RunArchiveManifest{}, summaries)
	c.add(messagingRow("Consume", "jms_queue", "orders"))
	c.add(messagingRow("Produce", "kafka_topic", "events"))
	c.add(messagingRow("Commit", "kafka_consumer_group", "events"))
	c.add(messagingRow("Get", "http", "shop"))
	series, limitations := c.series()
	byID := seriesByID(series)
	age, redelivered := byID["dependency/jms_queue:orders/messaging/age_ms"], byID["dependency/jms_queue:orders/messaging/redelivery_rate"]
	if len(series) != 4 || age.Points[3].Value != 40 || age.Points[3].Count != 25 || age.Unit != "ms" || age.Measures != signatures.KindConsumerLag || !strings.Contains(age.Evidence.Locator, "&max=80") ||
		redelivered.Points[3].Value != 4 || redelivered.Dispersion != 100 || redelivered.Measures != signatures.KindRetries {
		t.Fatalf("%d series: %+v", len(series), series)
	}
	// The rows of this action do not say which of the topic's two
	// dependencies its messages are of, so the series is of both; a Kafka
	// consumer is not told of redeliveries.
	lag, ack := byID["dependency/kafka:events/messaging/offset_lag"], byID["dependency/kafka:events/messaging/ack_ms"]
	if lag.Points[3].Value != 10 || ack.Points[3].Value != 3 || ack.Measures != signatures.KindDownstreamLatency ||
		!slices.Equal(lag.Nodes, []string{rca.DependencyNodeID("kafka_consumer_group:events"), rca.DependencyNodeID("kafka_topic:events")}) {
		t.Fatalf("%+v %+v", lag, ack)
	}
	if codes := limitationCodes(limitations); codes != limitationMessagingIncomplete+","+limitationMessagingIncomplete {
		t.Fatalf("%+v", limitations)
	}
}

func TestRCAMessagingBounds(t *testing.T) {
	var dimensions []protocol.MessagingDimension
	for i := range rca.MaxMessagingDimensions + 10 {
		dimensions = append(dimensions, consumed("jms", fmt.Sprintf("q%03d", i), int64(20+i), 10))
	}
	summaries := messagingWindows(240, func(int) []protocol.MessagingDimension { return dimensions })
	c := newMessagingCollector(&RunArchiveManifest{}, summaries)
	series, limitations := c.series()
	if len(c.queues) != rca.MaxMessagingDimensions || c.queues["jms:q000"] != nil || c.queues["jms:q137"] == nil || limitationCodes(limitations) != limitationMessagingDimensionsCut {
		t.Fatalf("%d queues, %d series, %+v", len(c.queues), len(series), limitations)
	}
	// Over the memory bound the windows widen, then queues give way.
	defer func(n int) { maxMessagingCells = n }(maxMessagingCells)
	maxMessagingCells = 60 * rca.MaxMessagingDimensions
	c = newMessagingCollector(&RunArchiveManifest{}, summaries)
	_, limitations = c.series()
	if len(c.queues) != rca.MaxMessagingDimensions || c.rows.width != 4*time.Second || !strings.Contains(limitationCodes(limitations), limitationRowWindowsWidened) {
		t.Fatalf("%d queues on %s: %+v", len(c.queues), c.rows.width, limitations)
	}
	maxMessagingCells = 40
	c = newMessagingCollector(&RunArchiveManifest{}, summaries)
	c.series()
	if cells := len(c.queues) * len(c.rows.windows); cells > maxMessagingCells {
		t.Fatalf("%d cells", cells)
	}
}

// A run is compared with its baseline on windows as wide.
func TestRCAMessagingComparesEqualWidths(t *testing.T) {
	run := func(n int64) *rcaRowCollectors {
		c := newRCARowCollectors(&RunArchiveManifest{}, messagingWindows(900, func(int) []protocol.MessagingDimension {
			return []protocol.MessagingDimension{consumed("jms", "orders", n, 10)}
		}), "")
		c.messaging.rows.levels = []rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(900 * time.Second), VUsers: 5}}
		return c
	}
	busy, quiet := run(40), run(1)
	busy.compareWith(quiet)
	a, _ := busy.messaging.series()
	b, _ := quiet.messaging.series()
	if len(a) != 2 || len(b) != 2 || !slices.Equal(a[0].Widths, b[0].Widths) || a[0].Widths[0].Bucket < 5*time.Second {
		t.Fatalf("%+v\n%+v", a, b)
	}
}

// brokerPolls are a source's snapshots every 10 s of a run, each with the rows
// of its poll.
func brokerPolls(source, kind string, seconds int, rows func(i int) []analysis.MessagingManagementRow) []MonitorManagementRecord {
	var out []MonitorManagementRecord
	for i := 10; i <= seconds; i += 10 {
		at := exemplarFixtureStart.Add(time.Duration(i) * time.Second)
		s := &analysis.MessagingManagementSnapshot{Version: analysis.MessagingManagementVersion, Kind: kind, Provider: "broker-approved", ScopeHash: strings.Repeat("a", 64), IdentityHash: strings.Repeat("b", 64),
			SourceID: source, SourceRevision: 1, CollectorID: "collector-1", CollectorInstanceID: "instance-1", Generation: "1", PollID: fmt.Sprint("poll-", i), PollSequence: fmt.Sprint(i), MissedTicks: "0",
			IntervalSeconds: 10, StartedAt: at, CompletedAt: at, CapturedAt: at, Rows: rows(i)}
		s.ExpectedEntities, s.InventoryComplete = max(len(s.Rows), 1), len(s.Rows) > 0
		if !s.InventoryComplete {
			s.Incomplete, s.UnavailableReason = true, "timeout"
		}
		for j := range s.Rows {
			row := &s.Rows[j]
			if row.State == "" {
				row.State = analysis.ManagementStateObserved
			}
			if row.ObservationAgeMS == nil && row.State == analysis.ManagementStateObserved {
				age := int64(0)
				row.ObservationAgeMS = &age
			}
			observed := at.Add(-time.Duration(func() int64 {
				if row.ObservationAgeMS == nil {
					return 0
				}
				return *row.ObservationAgeMS
			}()) * time.Millisecond)
			row.ObservedAt = &observed
		}
		out = append(out, MonitorManagementRecord{JobID: "job", Sequence: fmt.Sprint(i), ReceivedAt: at.Add(200 * time.Millisecond), Evidence: analysis.MonitorEvidenceEnvelope{Version: analysis.MonitorEvidenceVersion, MessagingManagement: s}})
	}
	return out
}

func observedCount(n float64) analysis.ManagementInteger {
	v, err := analysis.ObservedManagementInteger(int64(n))
	if err != nil {
		panic(err)
	}
	return v
}

func serviceBusRow(queue string, active, dead float64) analysis.MessagingManagementRow {
	missing := analysis.ManagementInteger{State: analysis.ManagementStateMissing, Reason: "not_observed"}
	return analysis.MessagingManagementRow{Entity: analysis.ManagementEntity{ServiceBus: &analysis.ServiceBusManagementEntity{Queue: queue}},
		ServiceBusRuntime: &analysis.ServiceBusRuntime{Active: observedCount(active), DeadLetter: observedCount(dead), Total: missing, Scheduled: missing, Transfer: missing, TransferDeadLetter: missing, SizeBytes: missing, Deferred: missing}}
}

func kafkaRow(topic, group string, partition int32, committed, end float64) analysis.MessagingManagementRow {
	missing := analysis.ManagementInteger{State: analysis.ManagementStateMissing, Reason: "not_observed"}
	offsets := &analysis.KafkaOffsets{CommittedNext: missing, HighWatermarkNext: observedCount(end), LastStableNext: missing, LogEndNext: missing, LeaderEpoch: missing, CommittedLeaderEpoch: missing}
	if committed >= 0 {
		offsets.CommittedNext = observedCount(committed)
	}
	return analysis.MessagingManagementRow{Entity: analysis.ManagementEntity{Kafka: &analysis.KafkaManagementEntity{Topic: topic, Partition: partition, Group: group}}, KafkaOffsets: offsets}
}

func readBrokers(t *testing.T, records []MonitorManagementRecord, limit int, rows ...*TransactionEvent) (map[string]rca.Series, []rca.Limitation) {
	t.Helper()
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "brokers", nil)
	writeArchiveSidecar(t, record, "monitor_management.v1.jsonl", records, func(m *RunArchiveManifest) { m.MonitorManagementFile = "monitor_management.v1.jsonl" })
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	c := newMessagingCollector(manifest, secondWindows(360))
	for _, tx := range rows {
		c.add(tx)
	}
	budgeter := rca.NewBudgeter(rca.DefaultBudget, nil, nil)
	series, _, limitations, err := readBrokerSeries(context.Background(), record, manifest, c, budgeter, limit, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return seriesByID(series), limitations
}

func TestRCABrokerSeries(t *testing.T) {
	missing := func(i int) bool { return i == 100 }
	kafka := brokerPolls("kafka-1", analysis.ManagementKindKafka, 360, func(i int) []analysis.MessagingManagementRow {
		n := float64(i)
		rows := []analysis.MessagingManagementRow{kafkaRow("orders", "billing", 0, n, n+7), kafkaRow("orders", "billing", 1, n, n+5), kafkaRow("orders", "reporting", 0, n, n+90), kafkaRow("orders", "billing", 2, -1, n)}
		if missing(i) {
			// One partition's offset was not read, so the group's lag is not known.
			rows[1] = kafkaRow("orders", "billing", 1, -1, n)
		}
		return rows
	})
	bus := brokerPolls("bus-1", analysis.ManagementKindServiceBus, 360, func(i int) []analysis.MessagingManagementRow {
		switch {
		case i == 50:
			return nil
		case i > 100 && i <= 140:
			// Read before the last poll was.
			old, row := int64(15_000), serviceBusRow("invoices", 500, 2)
			row.ObservationAgeMS = &old
			return []analysis.MessagingManagementRow{row, serviceBusRow("Orders", 1, 0)}
		}
		return []analysis.MessagingManagementRow{serviceBusRow("invoices", 4, 2), serviceBusRow("Orders", 1, 0)}
	})
	series, limitations := readBrokers(t, slices.Concat(kafka, bus), -1,
		messagingRow("Produce", "kafka_topic", "orders"), messagingRow("Consume", "kafka_consumer_group", "orders"), messagingRow("Send", "jms_queue", "invoices"))
	billing := series["dependency/kafka_consumer_group:orders/broker/billing/lag"]
	reporting := series["dependency/kafka_consumer_group:orders/broker/reporting/lag"]
	if len(billing.Points) != 36 || billing.Points[0].Value != 12 || !billing.Points[0].Valid || billing.Points[9].Valid || reporting.Points[0].Value != 90 || billing.Bucket != 10*time.Second ||
		billing.Observation != rca.ObservationSnapshot || billing.ClockUncertainty != 200*time.Millisecond || billing.Measures != signatures.KindConsumerLag ||
		!slices.Equal(billing.Nodes, []string{rca.DependencyNodeID("kafka_consumer_group:orders"), rca.DependencyNodeID("kafka_topic:orders"), rca.InfrastructureNodeID("queue", "orders")}) {
		t.Fatalf("%+v\n%+v", billing, reporting)
	}
	depth, dead := series["dependency/jms_queue:invoices/broker/depth"], series["dependency/jms_queue:invoices/broker/dead_letter"]
	gaps := 0
	for _, p := range depth.Points {
		if !p.Valid {
			gaps++
		} else if p.Value != 4 {
			t.Errorf("%+v", p)
		}
	}
	if gaps != 5 || len(depth.Points) != 36 || dead.Points[0].Value != 2 || dead.Measures != signatures.KindDeadLetters {
		t.Fatalf("%d gaps: %+v\n%+v", gaps, depth, dead)
	}
	// A Kafka topic of the name is not the Service Bus queue.
	if other, ok := series["broker/bus-1/Orders/depth"]; !ok || !slices.Equal(other.Nodes, []string{rca.InfrastructureNodeID("queue", "Orders")}) || len(series) != 6 {
		t.Fatalf("%d series: %+v", len(series), other)
	}
	if codes := limitationCodes(limitations); codes != strings.Join([]string{limitationBrokerSnapshotStale, limitationBrokerEntityUnmatched, limitationMessagingIncomplete}, ",") {
		t.Fatalf("%+v", limitations)
	}
}

// Service Bus takes a name in any case, and a client may write one with a slash
// at its end; IBM MQ does not.
func TestRCABrokerServiceBusNamesInAnyCase(t *testing.T) {
	polls := brokerPolls("bus-1", analysis.ManagementKindServiceBus, 60, func(int) []analysis.MessagingManagementRow {
		billing := serviceBusRow("", 7, 0)
		billing.Entity.ServiceBus = &analysis.ServiceBusManagementEntity{Topic: "Orders", Subscription: "Billing"}
		return []analysis.MessagingManagementRow{serviceBusRow("Invoices", 4, 0), billing}
	})
	series, _ := readBrokers(t, polls, -1, messagingRow("Send", "jms_queue", "invoices/"), messagingRow("Consume", "jms_topic", "orders/Subscriptions/billing"))
	for dependency, depth := range map[string]float64{rca.DependencyLabel("jms_queue", "invoices/"): 4, rca.DependencyLabel("jms_topic", "orders/Subscriptions/billing"): 7} {
		found := false
		for id, s := range series {
			found = found || strings.HasPrefix(id, "dependency/"+dependency+"/broker/") && strings.HasSuffix(id, "depth") && s.Points[0].Value == depth
		}
		if !found {
			t.Errorf("%s: %v", dependency, slices.Sorted(maps.Keys(series)))
		}
	}
	mq := brokerPolls("mq-1", analysis.ManagementKindIBMMQ, 60, func(int) []analysis.MessagingManagementRow {
		return []analysis.MessagingManagementRow{{Entity: analysis.ManagementEntity{IBMMQ: &analysis.IBMMQManagementEntity{QueueManager: "QM1", Queue: "INVOICES"}},
			IBMMQQueue: &analysis.IBMMQQueue{Depth: observedCount(4), MaxDepth: observedCount(5000), OldestMessageAgeSeconds: observedCount(1)}}}
	})
	for i := range mq {
		mq[i].Evidence.MessagingManagement.IntervalSeconds = 30
	}
	if series, _ := readBrokers(t, mq, -1, messagingRow("Send", "jms_queue", "invoices")); len(series) == 0 || slices.ContainsFunc(slices.Collect(maps.Keys(series)), func(id string) bool { return strings.HasPrefix(id, "dependency/") }) {
		t.Errorf("%v", slices.Sorted(maps.Keys(series)))
	}
}

func TestRCABrokerIBMMQ(t *testing.T) {
	polls := brokerPolls("mq-1", analysis.ManagementKindIBMMQ, 360, func(i int) []analysis.MessagingManagementRow {
		row := func(queue string, age analysis.ManagementInteger) analysis.MessagingManagementRow {
			return analysis.MessagingManagementRow{Entity: analysis.ManagementEntity{IBMMQ: &analysis.IBMMQManagementEntity{QueueManager: "QM1", Queue: queue}},
				IBMMQQueue: &analysis.IBMMQQueue{Depth: observedCount(float64(i)), MaxDepth: observedCount(5000), OldestMessageAgeSeconds: age}}
		}
		return []analysis.MessagingManagementRow{row("ORDERS.IN", observedCount(3)), row("AUDIT", analysis.ManagementInteger{State: analysis.ManagementStateUnsupported, Reason: "unsupported"})}
	})
	for i := range polls {
		polls[i].Evidence.MessagingManagement.IntervalSeconds = 30
	}
	series, _ := readBrokers(t, polls, -1, messagingRow("Send", "jms_queue", "queue://QM1/ORDERS.IN"))
	prefix := "dependency/" + rca.DependencyLabel("jms_queue", "queue://QM1/ORDERS.IN") + "/broker/"
	depth, age := series[prefix+"depth"], series[prefix+"oldest_age_ms"]
	if depth.Measures != signatures.KindQueueDepth || depth.Points[0].Value != 10 || depth.Semantics.Bound != (signatures.Bound{Value: 5000, Source: signatures.BoundDeclared}) {
		t.Fatalf("%v: %+v", slices.Sorted(maps.Keys(series)), depth)
	}
	if age.Measures != signatures.KindConsumerLag || age.Unit != "ms" || age.Points[0].Value != 3000 || age.Semantics.Bound.Source != "" {
		t.Fatalf("%+v", age)
	}
	// The other queue's age is not known, and is no series of zeros.
	if _, ok := series["broker/mq-1/QM1/AUDIT/depth"]; !ok || len(series) != 3 {
		t.Fatalf("%v", slices.Sorted(maps.Keys(series)))
	}
}

func TestRCABrokerBounds(t *testing.T) {
	polls := brokerPolls("bus-1", analysis.ManagementKindServiceBus, 60, func(int) []analysis.MessagingManagementRow {
		var rows []analysis.MessagingManagementRow
		for i := range rca.MaxBrokerEntities + 20 {
			rows = append(rows, serviceBusRow(fmt.Sprintf("q%03d", i), float64(i+1), 0))
		}
		return rows
	})
	// The run's own queue stays however little is in it.
	series, limitations := readBrokers(t, polls, -1, messagingRow("Send", "jms_queue", "q000"))
	if _, ok := series["dependency/jms_queue:q000/broker/depth"]; !ok || len(series) != 2*rca.MaxBrokerEntities || !strings.Contains(limitations[0].Detail, "20 more were left out") {
		t.Fatalf("%d series: %+v", len(series), limitations)
	}
	if series, limitations = readBrokers(t, polls, 3); len(series) != 3 || !strings.Contains(limitationCodes(limitations), limitationMessagingDimensionsCut+","+limitationBrokerEntityUnmatched) || !strings.Contains(limitationCodes(limitations), limitationManagementSeriesCut) {
		t.Fatalf("%d series: %+v", len(series), limitations)
	}
	// Two brokers with a queue of the same name do not say which was used, and
	// polls that all failed are said.
	both := slices.Concat(polls, brokerPolls("bus-2", analysis.ManagementKindServiceBus, 60, func(int) []analysis.MessagingManagementRow {
		return []analysis.MessagingManagementRow{serviceBusRow("q000", 1, 0)}
	}))
	if series, _ = readBrokers(t, both, -1, messagingRow("Send", "jms_queue", "q000")); len(series) != 2*rca.MaxBrokerEntities || series["broker/bus-1/q147/depth"].ID == "" || series["dependency/jms_queue:q000/broker/depth"].ID != "" {
		t.Fatalf("%d series", len(series))
	}
	failed := brokerPolls("bus-1", analysis.ManagementKindServiceBus, 60, func(int) []analysis.MessagingManagementRow { return nil })
	if series, limitations = readBrokers(t, failed, -1); len(series) != 0 || limitationCodes(limitations) != limitationBrokerSnapshotStale {
		t.Fatalf("%+v", limitations)
	}
}

// Messages a queue forwards are dead-lettered apart from its own, and only
// where some were.
func TestRCABrokerTransferDeadLetters(t *testing.T) {
	series, limitations := readBrokers(t, brokerPolls("bus-1", analysis.ManagementKindServiceBus, 60, func(i int) []analysis.MessagingManagementRow {
		forwards, quiet := serviceBusRow("orders", 1, 0), serviceBusRow("invoices", 1, 0)
		forwards.ServiceBusRuntime.TransferDeadLetter, quiet.ServiceBusRuntime.TransferDeadLetter = observedCount(float64(i/30)), observedCount(0)
		return []analysis.MessagingManagementRow{forwards, quiet}
	}), -1, messagingRow("Send", "jms_queue", "orders"), messagingRow("Send", "jms_queue", "invoices"))
	s := series["dependency/jms_queue:orders/broker/transfer_dead_letter"]
	if len(series) != 5 || s.Measures != signatures.KindDeadLetters || s.Points[0].Value != 0 || s.Points[len(s.Points)-1].Value != 2 || len(limitations) != 0 {
		t.Fatalf("%d series, %+v, %+v", len(series), s, limitations)
	}
}

// A queue that grew as the checkout slowed is its cause; one that did not is
// none.
func TestRCABrokerBacklogFromArchive(t *testing.T) {
	server, store := baselineTestServer(t)
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	for run, growth := range map[string]float64{"growing": 20, "healthy": 0} {
		record := checkoutArchiveFixture(t, server, store, run, []checkoutStep{{action: "Send order", target: "orders", ms: func(i int) float64 {
			if i >= 240 {
				return 900 + float64(i%7)
			}
			return 100 + float64(i%7)
		}, mutate: func(_ int, tx *TransactionEvent) { tx.DependencyType, tx.TTFBMs = "jms_queue", 0 }}})
		polls := brokerPolls("bus-1", analysis.ManagementKindServiceBus, 360, func(i int) []analysis.MessagingManagementRow {
			return []analysis.MessagingManagementRow{serviceBusRow("orders", float64(i/10%3)+growth*math.Max(0, float64(i-230)), 0)}
		})
		before, err := rcaArchiveDigest(record)
		if err != nil {
			t.Fatal(err)
		}
		writeArchiveSidecar(t, record, "monitor_management.v1.jsonl", polls, func(m *RunArchiveManifest) {
			m.MonitorManagementFile = "monitor_management.v1.jsonl"
			m.Artifacts = append(m.Artifacts, RunArchiveArtifact{Name: "monitor_management.v1.jsonl", SHA256: run})
		})
		if after, err := rcaArchiveDigest(record); err != nil || after == before {
			t.Fatalf("%s %v", after, err)
		}
		a := completedRCAAssessment(t, server, run, nil)
		h := rcaHypothesis(a, signatures.BrokerBacklog.Name)
		if growth == 0 {
			if h != nil {
				t.Errorf("%+v", h)
			}
			continue
		}
		if h == nil || h.Confidence == rca.ConfidenceLow || h.Supporting[0].Locator == "" || rcaLimitation(a, limitationBrokerSnapshotStale) || rcaLimitation(a, limitationBrokerEntityUnmatched) {
			t.Fatalf("%+v\n%+v\n%+v", h, a.Hypotheses, a.Limitations)
		}
	}
}
