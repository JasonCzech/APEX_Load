package rca

import (
	"math"
	"slices"
	"time"
)

// LimitationSeriesCoarsened: series too long for their point budget were
// judged on wider buckets, over the whole run.
const LimitationSeriesCoarsened = "series_coarsened"

// Coarsening keeps one series within a point budget by widening its bucket,
// so a long run is judged to its end at lower resolution rather than only at
// its start. Buckets merge by the mean of their valid points, by their
// counts where those are known, by sum for event counts, and by the later sample for cumulative counters. The zero
// value is ready to use.
type Coarsening struct {
	origin time.Time
	// weights are how many native points each kept bucket averages, or results
	// (weightOf).
	weights []int32
}

// Append adds a point to s, doubling s.Bucket whenever the series would
// exceed limit points. A limit of zero or less, or a series whose bucket
// cannot be told, is left unbounded.
func (c *Coarsening) Append(s *Series, p SeriesPoint, limit int) {
	if c.weights == nil {
		if limit <= 0 || len(s.Points) < limit {
			s.Points = append(s.Points, p)
			return
		}
		bucket := s.Bucket
		if bucket <= 0 {
			bucket = MedianStep(s.Points)
		}
		if bucket <= 0 {
			s.Points = append(s.Points, p)
			return
		}
		// A series coarsened before keeps its native width.
		if s.Native == 0 {
			s.Native = bucket
		}
		s.Bucket = bucket
		c.origin = s.Points[0].At
		c.weights = make([]int32, len(s.Points))
		for i, point := range s.Points {
			if point.At.Before(c.origin) {
				c.origin = point.At
			}
			c.weights[i] = weightOf(point)
		}
		// Kept in slot order from here, so a late point finds its bucket.
		c.widen(s, bucket)
	}
	c.add(s, p, weightOf(p))
	for limit > 0 && len(s.Points) > limit {
		c.widen(s, 2*s.Bucket)
	}
}

// weightOf is what a point counts for in a mean of buckets: the results behind it,
// where that is known. The merged bucket is taken to rest on all of them, so one
// that held a single slow result must not make half of it.
func weightOf(p SeriesPoint) int32 {
	if !p.Valid {
		return 0
	}
	return max(p.Count, 1)
}

// add merges a point into its bucket, else starts one in slot order.
func (c *Coarsening) add(s *Series, p SeriesPoint, weight int32) {
	slot := c.slot(p.At, s.Bucket)
	i, found := len(s.Points), false
	if i > 0 && !c.slot(s.Points[i-1].At, s.Bucket).Before(slot) {
		i, found = slices.BinarySearchFunc(s.Points, slot, func(q SeriesPoint, slot time.Time) int { return c.slot(q.At, s.Bucket).Compare(slot) })
	}
	if found {
		merge(*s, &s.Points[i], &c.weights[i], p, weight)
		return
	}
	// A counter that fell since the bucket before has reset; later samples
	// of this bucket must not hide that.
	if s.Observation == ObservationCumulative && i > 0 && p.Valid && s.Points[i-1].Valid && p.Value < s.Points[i-1].Value {
		p.Reset = true
	}
	// A cumulative sample keeps its own time: it is rated over the time
	// between samples.
	if s.Observation != ObservationCumulative {
		p.At = slot
	}
	s.Points, c.weights = slices.Insert(s.Points, i, p), slices.Insert(c.weights, i, weight)
}

// widen re-buckets the series onto a wider grid from the same origin.
func (c *Coarsening) widen(s *Series, bucket time.Duration) {
	order := make([]int, len(s.Points))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return s.Points[a].At.Compare(s.Points[b].At) })
	points, weights := s.Points, c.weights
	s.Bucket, s.Points, c.weights = bucket, make([]SeriesPoint, 0, len(points)/2+1), make([]int32, 0, len(points)/2+1)
	for _, i := range order {
		c.add(s, points[i], weights[i])
	}
}

// slot is the start of the bucket holding a time.
func (c *Coarsening) slot(at time.Time, bucket time.Duration) time.Time {
	n := int64(at.Sub(c.origin) / bucket)
	if at.Before(c.origin.Add(time.Duration(n) * bucket)) {
		n--
	}
	return c.origin.Add(time.Duration(n) * bucket)
}

// merge folds a point into a kept bucket.
func merge(s Series, into *SeriesPoint, weight *int32, p SeriesPoint, w int32) {
	if !p.Valid {
		return
	}
	switch {
	case s.Observation == ObservationCumulative:
		// The later sample stands for the bucket. A fall between the two is
		// a counter reset, which the later one must not hide.
		reset := into.Reset || p.Reset
		if into.Valid {
			earlier, later := into.Value, p.Value
			if p.At.Before(into.At) {
				earlier, later = later, earlier
			}
			reset = reset || later < earlier
		}
		if !into.Valid || !p.At.Before(into.At) {
			into.At, into.Value = p.At, p.Value
		}
		into.Reset = reset
	case s.Unit == SeriesUnitEvents:
		if into.Valid {
			into.Value += p.Value
		} else {
			into.Value = p.Value
		}
	case into.Valid:
		into.Value = (into.Value*float64(*weight) + p.Value*float64(w)) / float64(*weight+w)
	default:
		into.Value, *weight = p.Value, 0
	}
	if s.Observation != ObservationCumulative {
		into.Count = int32(min(int64(into.Count)+int64(p.Count), math.MaxInt32))
	}
	into.Valid = true
	*weight = int32(min(int64(*weight)+int64(w), math.MaxInt32))
}

// coarsenTo re-buckets a series onto at least the given width.
func coarsenTo(s Series, bucket time.Duration) Series {
	if s.Bucket <= 0 || bucket < s.Bucket || bucket == s.Bucket && len(s.Widths) == 0 || len(s.Points) == 0 {
		return s
	}
	s.Widths = nil
	c := Coarsening{origin: s.Points[0].At, weights: make([]int32, len(s.Points))}
	for i, p := range s.Points {
		c.weights[i] = weightOf(p)
	}
	if s.Native == 0 {
		s.Native = s.Bucket
	}
	s.Points = slices.Clone(s.Points)
	c.widen(&s, bucket)
	return s
}

// MedianStep is the median positive gap between points in time order, 0 with
// fewer than two distinct times.
func MedianStep(points []SeriesPoint) time.Duration {
	sorted := sortedPoints(points)
	var steps []time.Duration
	for i := 1; i < len(sorted); i++ {
		if step := sorted[i].At.Sub(sorted[i-1].At); step > 0 {
			steps = append(steps, step)
		}
	}
	if len(steps) == 0 {
		return 0
	}
	slices.Sort(steps)
	return steps[len(steps)/2]
}
