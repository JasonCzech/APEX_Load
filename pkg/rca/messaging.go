package rca

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Bounds on messaging evidence.
const (
	// MaxMessagingDimensions are the queues, topics and hubs whose client
	// measures become series, and MaxMessagingCandidates those counted first.
	MaxMessagingDimensions = 128
	MaxMessagingCandidates = 4096
	// MaxBrokerEntities are the broker's own queues, subscriptions and
	// consumer groups whose state becomes series.
	MaxBrokerEntities = 128
	// BrokerMaxAgePolls is how many poll intervals old an observation may be
	// before its snapshot counts as stale.
	BrokerMaxAgePolls = 1
)

const (
	// SeriesBroker is a message broker's own state of a queue at each poll:
	// its depth, a consumer group's lag, its dead letters. Such a series
	// belongs to the dependency it was matched to; its ID starts with
	// SeriesBroker+"/" when it was matched to none.
	SeriesBroker = "broker"
	// SeriesMessaging is the segment of a dependency series' ID that says the
	// run's own clients measured it on its messages.
	SeriesMessaging = "messaging"
	// SeriesUnitMessages counts messages, and SeriesUnitPer100Messages is a
	// rate of them.
	SeriesUnitMessages       = "messages"
	SeriesUnitPer100Messages = "per 100 messages"
)

// queueState reports whether evidence is the state of a queue, which every
// client of it shares, rather than of the calls to it.
func queueState(evidence string) bool {
	return evidence == signatures.KindQueueDepth || evidence == signatures.KindConsumerLag || evidence == signatures.KindDeadLetters
}

// queueEvidence reports whether a series may stand as evidence of its kind: a
// depth or an arrival rate is a queue's only when the series names one, never
// a disk's or a thread pool's.
func queueEvidence(s Series, evidence string) bool {
	if evidence != signatures.KindQueueDepth && evidence != signatures.KindArrivalRate {
		return true
	}
	return slices.ContainsFunc(seriesNodes(s), func(id string) bool { return strings.HasPrefix(id, InfrastructureNodeID("queue", "")) })
}

// drained says that a queue had emptied again before the symptom began, or "".
func drained(a, symptom Anomaly, evidence string) string {
	if evidence != signatures.KindQueueDepth || !a.Recovered || !a.End.Before(symptom.Onset.Add(-a.OnsetUncertainty-symptom.OnsetUncertainty)) {
		return ""
	}
	return fmt.Sprintf("%s was back to normal %s before the symptom began", a.Series, symptom.Onset.Sub(a.End).Round(time.Second))
}

// QueueNearBound is the part of the most messages a queue can hold beyond
// which it is said to be nearly full.
const QueueNearBound = 0.9

// queueFull says that a queue was at or near the most messages it can hold as
// the symptom began, when its senders are refused, or "".
func queueFull(a, symptom Anomaly, s Series, evidence string, confirm int) string {
	bound := s.Semantics.Bound
	if evidence != signatures.KindQueueDepth || bound.Source == "" || bound.Value <= 0 {
		return ""
	}
	reached := a.from + a.Effect
	if use, known := useAround(s, symptom.Onset, a.OnsetUncertainty+symptom.OnsetUncertainty, confirm); known {
		reached = max(reached, use)
	}
	if reached < QueueNearBound*bound.Value {
		return ""
	}
	return fmt.Sprintf("%s was at %.0f of at most %.0f messages: a full queue refuses more", s.ID, reached, bound.Value)
}

// causeDependency is the dependency a cause was measured on: the one its nodes
// name, else the one in its ID.
func causeDependency(series string, nodes []string) string {
	for _, id := range nodes {
		if name, ok := strings.CutPrefix(id, NodeDependency+":"); ok {
			return name
		}
	}
	name := strings.TrimPrefix(series, NodeDependency+"/")
	if i := strings.LastIndex(name, "/"); i > 0 {
		name = name[:i]
	}
	return strings.TrimSuffix(name, "/"+SeriesMessaging)
}

// ratePeriod is the time in seconds a rate's unit counts over, so that a value
// divided by it is per second: 1 for "messages/s" and 15 for "per 15 s".
func ratePeriod(unit string) (float64, bool) {
	u := strings.ToLower(strings.TrimSpace(unit))
	if i := strings.LastIndex(u, "/"); i >= 0 {
		u = u[i+1:]
	} else {
		u = strings.NewReplacer("_", " ").Replace(u)
		i := strings.LastIndex(" "+u, " per ")
		if i < 0 {
			return 0, false
		}
		u = u[i+len("per "):]
	}
	u = strings.TrimSpace(u)
	digits := strings.IndexFunc(u, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if digits < 0 {
		return 0, false
	}
	count := 1.0
	if digits > 0 {
		n, err := strconv.ParseFloat(u[:digits], 64)
		if err != nil || n <= 0 {
			return 0, false
		}
		count = n
	}
	switch u = strings.TrimSpace(u[digits:]); u {
	case "sec", "secs":
		u = "s"
	case "mins":
		u = "min"
	case "h", "hr", "hour", "hours":
		count, u = count*60, "min"
	}
	seconds, ok := secondsPer(u)
	return count * seconds, ok
}
