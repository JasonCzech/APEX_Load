package rca

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Capacity parameters, recalibrated by the evaluation corpus.
const (
	// LittlesFlatFraction: a window's queue depth is flat when its trend
	// moves it by at most this share of its mean (or one message).
	LittlesFlatFraction = 0.10
	// LittlesMinPoints of each series a window needs.
	LittlesMinPoints = 3
	// MaxCapacityResults bounds each list.
	MaxCapacityResults = 200
)

// Load units of a knee.
const (
	LoadUnitRate = "rate"
)

// CapacityLevel is one qualified stable level's offered load and the
// series' median p95 there.
type CapacityLevel struct {
	Load  float64 `json:"load"`
	P95Ms float64 `json:"p95_ms"`
}

// Capacity is one transaction's latency against offered load, and where it
// bends (LoadFit). Knee is the last good load, absent when it does not.
type Capacity struct {
	Series   string          `json:"series"`
	LoadUnit string          `json:"load_unit"`
	Levels   []CapacityLevel `json:"levels"`
	Knee     *float64        `json:"knee,omitempty"`
	LoadFit
}

// LittlesLaw is one broker queue's check of depth = arrival rate x
// residence time in one steady level, or why it could not apply.
type LittlesLaw struct {
	Queue            string    `json:"queue"`
	Start            time.Time `json:"start,omitzero"`
	End              time.Time `json:"end,omitzero"`
	Eligible         bool      `json:"eligible"`
	Reason           string    `json:"reason,omitempty"`
	Depth            float64   `json:"depth,omitempty"`
	ArrivalRate      float64   `json:"arrival_rate_per_s,omitempty"`
	ResidenceSeconds float64   `json:"residence_s,omitempty"`
	Predicted        float64   `json:"predicted_depth,omitempty"`
	Ratio            float64   `json:"ratio,omitempty"`
}

// boundedResults are the first MaxCapacityResults of a list, and what was left out.
func boundedResults[T any](all []T, what string) ([]T, []Limitation) {
	if len(all) <= MaxCapacityResults {
		return all, nil
	}
	return all[:MaxCapacityResults], []Limitation{{Code: LimitationLoadResponseTruncated, Detail: fmt.Sprintf("kept the first %d of %d %s", MaxCapacityResults, len(all), what)}}
}

// LittlesLawChecks applies Little's law only at broker hops whose depth,
// arrival rate and residence time were all measured for the same queue, in
// steady levels whose depth trend is flat. Anything else is ineligible,
// with the reason.
func LittlesLawChecks(series []Series, levels []LoadLevel) []LittlesLaw {
	type queueSeries map[string]Series
	queues := map[string]queueSeries{}
	// A topic's subscriptions each have a depth of their own, and only a
	// single one is comparable with the topic's arrival rate.
	parts := map[string][]Series{}
	for _, s := range series {
		kind := measures(s)
		if kind != signatures.KindQueueDepth && kind != signatures.KindArrivalRate && kind != signatures.KindResidenceTime {
			continue
		}
		for _, node := range queueNodes(seriesNodes(s)) {
			if queues[node] == nil {
				queues[node] = queueSeries{}
			}
			if s.Part != "" {
				parts[node] = append(parts[node], s)
				continue
			}
			if _, taken := queues[node][kind]; !taken {
				queues[node][kind] = s
			}
		}
	}
	for node, of := range parts {
		if _, whole := queues[node][signatures.KindQueueDepth]; !whole && len(of) == 1 && measures(of[0]) == signatures.KindQueueDepth {
			queues[node][signatures.KindQueueDepth] = of[0]
		}
	}
	out := []LittlesLaw{}
	names := make([]string, 0, len(queues))
	for name := range queues {
		names = append(names, name)
	}
	sort.Strings(names)
	sorted := sortedLevels(levels)
	for _, queue := range names {
		q := queues[queue]
		var missing []string
		for _, kind := range []string{signatures.KindQueueDepth, signatures.KindArrivalRate, signatures.KindResidenceTime} {
			if _, ok := q[kind]; !ok {
				missing = append(missing, kind)
			}
		}
		if len(missing) > 0 {
			out = append(out, LittlesLaw{Queue: queue, Reason: "missing " + strings.Join(missing, ", ")})
			continue
		}
		scale, known := secondsPer(q[signatures.KindResidenceTime].Unit)
		if !known {
			out = append(out, LittlesLaw{Queue: queue, Reason: "the residence time's unit is not a time unit"})
			continue
		}
		period, known := ratePeriod(q[signatures.KindArrivalRate].Unit)
		if !known {
			out = append(out, LittlesLaw{Queue: queue, Reason: "the arrival rate's unit is not a count per time"})
			continue
		}
		depthSpans := segments(withSortedPoints(q[signatures.KindQueueDepth]), sorted)
		rateSpans := segments(withSortedPoints(q[signatures.KindArrivalRate]), sorted)
		residenceSpans := segments(withSortedPoints(q[signatures.KindResidenceTime]), sorted)
		for i, level := range sorted {
			check := LittlesLaw{Queue: queue, Start: level.Start, End: level.End}
			depth, rate, residence := usablePoints(depthSpans[i]), usablePoints(rateSpans[i]), usablePoints(residenceSpans[i])
			switch {
			case len(depth) < LittlesMinPoints || len(rate) < LittlesMinPoints || len(residence) < LittlesMinPoints:
				check.Reason = fmt.Sprintf("fewer than %d points of each series in the level", LittlesMinPoints)
			default:
				mean := meanValue(depth)
				if change := math.Abs(trendSlope(depth) * level.End.Sub(level.Start).Seconds()); change > math.Max(LittlesFlatFraction*mean, 1) {
					check.Reason = fmt.Sprintf("the depth trend moves it by %.1f across the level, so the queue is not in steady state", change)
					break
				}
				check.Eligible, check.Depth = true, mean
				check.ArrivalRate, check.ResidenceSeconds = meanValue(rate)/period, meanValue(residence)*scale
				check.Predicted = check.ArrivalRate * check.ResidenceSeconds
				if check.Predicted > 0 {
					check.Ratio = check.Depth / check.Predicted
				}
			}
			out = append(out, check)
		}
	}
	return out
}

// queueNodes are the nodes of a queue series that name a queue: queue
// infrastructure, or else provider entities. Hosts and pods in its
// dimensions are where the broker runs, not the queue.
func queueNodes(nodes []string) []string {
	var queues, entities []string
	for _, n := range nodes {
		switch {
		case strings.HasPrefix(n, InfrastructureNodeID("queue", "")):
			queues = append(queues, n)
		case strings.HasPrefix(n, entityNodePrefix):
			entities = append(entities, n)
		}
	}
	if len(queues) > 0 {
		return queues
	}
	return entities
}

func withSortedPoints(s Series) Series {
	s.Points = sortedPoints(s.Points)
	return s
}

func usablePoints(points []SeriesPoint) []SeriesPoint {
	out := make([]SeriesPoint, 0, len(points))
	for _, p := range points {
		if usable(p) {
			out = append(out, p)
		}
	}
	return out
}

func meanValue(points []SeriesPoint) float64 {
	if len(points) == 0 {
		return 0
	}
	var sum float64
	for _, p := range points {
		sum += p.Value
	}
	return sum / float64(len(points))
}

// trendSlope is the least-squares slope of the values per second.
func trendSlope(points []SeriesPoint) float64 {
	if len(points) < 2 {
		return 0
	}
	origin := points[0].At
	line := make([]weighted, len(points))
	for i, p := range points {
		line[i] = weighted{p.At.Sub(origin).Seconds(), p.Value, 1}
	}
	slope, _ := fitLine(line)
	return slope
}

// secondsPer converts a time unit to seconds.
func secondsPer(unit string) (float64, bool) {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "s", "second", "seconds":
		return analysis.DurationSeconds("s")
	case "ms", "millisecond", "milliseconds":
		return analysis.DurationSeconds("ms")
	case "us", "µs", "microsecond", "microseconds":
		return analysis.DurationSeconds("us")
	case "min", "minute", "minutes":
		return analysis.DurationSeconds("min")
	}
	return 0, false
}
