package rca

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"time"
)

// Patterns of a change that is not a step (Anomaly.Pattern).
const (
	// PatternBursts: short excursions kept coming.
	PatternBursts = "bursts"
	// PatternDispersion: values strayed further to either side of about the
	// same middle.
	PatternDispersion = "dispersion"
	// PatternTail: the slowest results slowed while typical ones did not.
	PatternTail = "tail"
)

// outlyingSigmas is how far from the line of its stretch a point counts at most when
// the noise's likeness is measured.
const outlyingSigmas = 3

// tailSuspect is the chance below which a pool of results may be slower.
const tailSuspect = 0.05

// excursion is a spike among a detector's points.
type excursion struct {
	indexSpan
	sign   float64
	median float64
}

// shapes finds what the CUSUM cannot in the current stretch of points: bursts,
// and then a change of spread. Neither is told of a stretch that a step, or an
// earlier pattern, covers.
func (d *detector) shapes() {
	d.bursts()
	d.spread()
}

func (d *detector) covered(s indexSpan) bool {
	return slices.ContainsFunc(d.steps, func(step indexSpan) bool { return s.from < step.to && step.from < s.to })
}

// pattern adds an anomaly of a stretch of points. It was over when more than
// quiet buckets without it followed. chance is that of a pattern as clear in a
// series without one.
func (d *detector) pattern(kind string, at indexSpan, quiet int, sign, from, effect, uncertainty, chance float64) {
	over := len(d.points)-at.to > quiet
	if !over {
		at.to = len(d.points)
	}
	d.steps = append(d.steps, at)
	last := d.points[at.to-1].At.Add(d.series.Bucket)
	peak := 0.0
	for _, z := range d.zs[at.from:at.to] {
		peak = math.Max(peak, sign*z)
	}
	a := d.o.anomaly(d.series, d.scope, sign, kind, d.points[at.from].At, last, over)
	a.OnsetUncertainty, a.Level, a.Baseline = time.Duration(uncertainty*float64(d.series.Bucket))+d.series.clock(), d.level, d.baseline
	a.moved(from, from+effect)
	a.Effect, a.PeakZ = effect, sign*peak
	if kind == PatternDispersion {
		values := pointValues(d.points[at.from:at.to])
		sort.Float64s(values)
		middle := medianSorted(values)
		a.ObservedMedian = &middle
	}
	d.o.anomalies = append(d.o.anomalies, a)
	d.o.refer(a, d.before, d.beforeBucket)
	d.showed(chance)
}

// patternReason limits the confidence of what rests on a change that is no step.
func patternReason(a Anomaly) string {
	what := "changed by a pattern rather than a step"
	switch a.Pattern {
	case PatternBursts:
		what = "came in short bursts rather than a step"
	case PatternDispersion:
		what = "varied more rather than stepped"
	case PatternTail:
		what = "slowed only in its slowest results"
	}
	return a.Series + " " + what + ", so when it began is less certain"
}

// lesser is the smaller of two chances, 0 standing for none.
func lesser(a, b float64) float64 {
	if a == 0 || b > 0 && b < a {
		return b
	}
	return a
}

// showed notes a pattern by the chance of one as clear in a series without any. Of a
// clear one among many results that is too small a number to hold, and 0 stands for
// no pattern.
func (t *levelTest) showed(chance float64) {
	t.patternP = lesser(t.patternP, math.Max(chance, minChance))
}

// bursts finds excursions to one side that came more often than the
// baseline's rate of them gives by chance.
func (d *detector) bursts() {
	p := d.o.params
	for _, sign := range []float64{1, -1} {
		var found []excursion
		for _, e := range d.excursions {
			if e.sign == sign && !d.covered(e.indexSpan) {
				found = append(found, e)
			}
		}
		for first := 0; first+p.BurstMin <= len(found); {
			next := first
			for next < len(found) && found[next].from < found[first].from+p.BurstWindow {
				next++
			}
			chance := binomialTail(p.BurstWindow, next-first, d.excursionRate(found[first], sign)) * d.windows(p.BurstWindow)
			if next-first < p.BurstMin || chance >= p.PatternP {
				first++
				continue
			}
			for next < len(found) && found[next].from < found[next-1].from+p.BurstWindow {
				next++
			}
			burst := found[first:next]
			span := indexSpan{burst[0].from, burst[len(burst)-1].to}
			first = next
			if d.covered(span) {
				d.showed(chance)
				continue
			}
			var values []float64
			quiet := 0
			for i, e := range burst {
				values = append(values, pointValues(d.points[e.from:e.to])...)
				if i > 0 {
					quiet = max(quiet, e.from-burst[i-1].to)
				}
			}
			d.pattern(PatternBursts, span, quiet, sign, burst[0].median, medianOf(values)-burst[0].median, 1, chance)
		}
	}
}

// usualExcursions counts the excursions a series made at one load, and the
// buckets it could have made them in. The baseline takes no spike in, so it
// cannot tell that they came at this rate all along. What a change covers is not
// usual.
type usualExcursions struct {
	// first are the buckets the baseline began with, which were not tested.
	first        []SeriesPoint
	buckets      int
	above, below int
}

// note adds a stretch the detector is done with.
func (u *usualExcursions) note(d *detector) {
	if u == nil {
		return
	}
	buckets, above, below := d.untouched(len(d.points))
	u.buckets, u.above, u.below = u.buckets+buckets, u.above+above, u.below+below
}

// untouched counts the buckets before one that no change covers, and the
// excursions among them to either side.
func (d *detector) untouched(end int) (buckets, above, below int) {
	buckets = end
	last := 0
	steps := slices.SortedFunc(slices.Values(d.steps), func(a, b indexSpan) int { return a.from - b.from })
	for _, s := range steps {
		from, to := max(s.from, last), min(s.to, end)
		if to > from {
			buckets, last = buckets-(to-from), to
		}
	}
	for _, e := range d.excursions {
		if e.to > end || d.covered(e.indexSpan) {
			continue
		}
		if e.sign > 0 {
			above++
		} else {
			below++
		}
	}
	return buckets, above, below
}

// excursionRate is how often the series strayed as far before an excursion: in
// the baseline run, or in all it did at this load.
func (d *detector) excursionRate(e excursion, sign float64) float64 {
	p := d.o.params
	var before []SeriesPoint
	buckets, out := 0, 0
	if d.usual == nil {
		before = d.before(d.points[e.from].At)
	} else {
		tested, above, below := d.untouched(e.from)
		before, buckets, out = d.usual.first, d.usual.buckets+tested, d.usual.above+above
		if sign < 0 {
			out = d.usual.below + below
		}
	}
	for _, b := range before {
		if sign*d.o.score(d.ref, b) >= p.SpikeH+p.K {
			out++
		}
	}
	return math.Max(p.BurstMinRate, float64(out)/math.Max(float64(buckets+len(before)), 1))
}

// erratic gives each step the chance that its buckets vary as differently from
// the baseline's as they do, where that is small: a change that is anything but
// flat is as little chance as one of spread that no step covers.
func (d *detector) erratic() {
	for _, s := range d.steps {
		usually := pointValues(d.before(d.points[s.from].At))
		if chance := brownForsythe(usually, pointValues(d.points[s.from:s.to])) * float64(d.tested); chance < d.o.params.PatternP {
			d.showed(chance)
		}
	}
}

// windows is how many stretches of a length apart from each other the level
// has had: as many chances for a pattern.
func (d *detector) windows(length int) float64 {
	return math.Max(1, float64(d.tested)/float64(length))
}

// spread finds stretches in which every SpreadWindow buckets vary clearly more
// than the baseline did, about the same middle as far as they tell it. One goes
// on until they vary less than halfway back. The level has as many chances for
// one as buckets.
func (d *detector) spread() {
	p := d.o.params
	n := p.SpreadWindow
	if n < 3 {
		return
	}
	at, scale := indexSpan{-1, -1}, 0.0
	var usual reference
	emit := func() {
		if at.from < 0 {
			return
		}
		usually := pointValues(d.before(d.points[at.from].At))
		if chance := brownForsythe(usually, pointValues(d.points[at.from:at.to])) * float64(d.tested); chance < p.PatternP {
			// The side it strayed further to is the one that matters.
			zs := d.zs[at.from:at.to]
			sign := 1.0
			if -slices.Min(zs) > slices.Max(zs) {
				sign = -1
			}
			d.pattern(PatternDispersion, at, 0, sign, usual.median, sign*(scale-usual.scale), float64(n), chance)
		}
		at = indexSpan{-1, -1}
	}
	window := make([]float64, n)
	for end := n; end <= len(d.zs); end++ {
		copy(window, d.zs[end-n:end])
		slices.Sort(window)
		middle := medianSorted(window)
		for i, z := range window {
			window[i] = math.Abs(z - middle)
		}
		slices.Sort(window)
		wide, need := p.MADScale*medianSorted(window), p.SpreadRatio
		if at.from >= 0 {
			need = (1 + need) / 2
		}
		span := indexSpan{end - n, end}
		if covered := d.covered(span); covered || wide < need || math.Abs(middle) > math.Max(1, wide/2) {
			if covered || span.from >= at.to {
				emit()
			}
			continue
		}
		if at.from < 0 {
			at, scale, usual = span, wide*d.ref.scale, d.ref
			continue
		}
		at.to = end
		scale = math.Max(scale, wide*d.ref.scale)
	}
	emit()
}

// tailInput is what a transaction's slowest results are compared by: its p95
// series and levels, and the results behind them in this run and in what it is
// compared with, the run itself where there is no earlier.
type tailInput struct {
	series       Series
	levels       []LoadLevel
	run, before  tailEvidence
	earlier      *Series
	beforeLevels []LoadLevel
	baseline     BaselineRef
}

// tailEvidence is a run's results by window, and by transaction.
type tailEvidence struct {
	windows []StepWindow
	byID    map[string]*PercentileSeries
}

func tailsOf(e *PercentileEvidence) tailEvidence {
	if e == nil {
		return tailEvidence{}
	}
	return tailEvidence{e.Windows, e.byID()}
}

func (e tailEvidence) within(key string, points []SeriesPoint, bucket time.Duration) Distribution {
	return e.byID[key].Merged(windowsWithin(e.windows, bucketSpans(points, bucket)))
}

// slowerTail finds where the slowest results of a transaction slowed and
// typical ones did not. A bucket's p99 rests on too few results to judge, so
// buckets are pooled until they hold TailSamples, and the share of a pool's
// results beyond the baseline's p99 (or p95) is compared, which needs nothing
// of how latencies are spread. Within the run the baseline is each load's first
// pool and, while there is room, the later ones that show nothing: neither a slower
// tail nor typical results that moved.
func (o *detectOutput) slowerTail(in tailInput) {
	key, latency, ok := explainedSeries(in.series.ID)
	if !ok || !latency || in.series.role() != RoleSymptom || in.run.byID[key] == nil || in.earlier != nil && in.before.byID[key] == nil {
		return
	}
	p, scope := o.params, ScopeTime
	var past [][]SeriesPoint
	if in.earlier != nil {
		scope, past = ScopeLoad, segments(*in.earlier, in.beforeLevels)
	} else {
		in.baseline = BaselineRef{Qualification: BaselineSameRun}
	}
	spans := segments(in.series, in.levels)
	for _, group := range levelGroups(in.levels, p.LevelTolerance) {
		s := in.series.over(in.levels[group[0]])
		var before Distribution
		var reference []SeriesPoint
		width := s.Bucket
		for i, level := range in.beforeLevels {
			if in.earlier != nil && sameLoad(in.levels[group[0]], level, p.LevelTolerance) {
				width = in.earlier.over(level).Bucket
				reference = append(reference, usablePoints(past[i])...)
			}
		}
		if in.earlier != nil {
			if before = in.before.within(key, reference, width); before.total() < p.TailSamples {
				// Nothing to compare this load with, so it is no test.
				continue
			}
		}
		for _, index := range group {
			pools := poolPoints(s, spans[index], p.TailSamples, p.minBaseline(s))
			if in.earlier == nil && reference == nil && len(pools) > 0 {
				reference = pools[0]
				before = in.run.within(key, reference, width)
				pools = pools[1:]
			}
			if len(pools) > 0 {
				o.testedAtAll(s.ID, scope, len(reference), len(pools))
			}
			var burst [][]SeriesPoint
			emit := func(recovered bool) {
				if len(burst) == 0 {
					return
				}
				points, tries := slices.Concat(burst...), float64(max(len(pools), 1))
				from, end := points[0].At, points[len(points)-1].At.Add(s.Bucket)
				moved := tailOf(before, in.run.within(key, points, s.Bucket), p)
				chance := moved.chance * tries
				pooled := time.Duration(len(burst[0])) * s.Bucket
				burst = nil
				if chance >= p.PatternP {
					return
				}
				// Whatever tells of it, that it slowed is no chance.
				for i := range o.tests {
					if t := &o.tests[i]; t.series == s.ID && t.scope == scope {
						t.showed(chance)
						break
					}
				}
				// It is told of once: by the rises found in it, or in their place. A
				// fall of the p95 tells of something else, and stays beside it. So does
				// a rise that began with typical results slower too, or that is mostly of
				// another time: the tail is then judged without it.
				tail, changes, whole := timeSpan{from, end}, []timeSpan(nil), []timeSpan(nil)
				rise := func(a Anomaly) bool {
					return a.Series == s.ID && a.Scope == scope && a.Direction == DirectionIncrease
				}
				without := func(points []SeriesPoint, spans []timeSpan) []SeriesPoint {
					return slices.DeleteFunc(slices.Clone(points), func(point SeriesPoint) bool {
						return slices.ContainsFunc(spans, func(c timeSpan) bool { return !point.At.Before(c.from) && point.At.Before(c.to) })
					})
				}
				for _, a := range o.anomalies {
					if rise(a) {
						changes = append(changes, timeSpan{a.Onset, a.End})
					}
				}
				if toldBy(changes, tail) {
					return
				}
				// Rises without which nothing looks slower are all there was of it. What
				// is left of a pool need not fill one.
				few := p
				few.TailSamples = 1
				if rest := without(points, changes); len(rest) < len(points) {
					if tailOf(before, in.run.within(key, rest, s.Bucket), few).chance >= tailSuspect {
						return
					}
					for _, c := range changes {
						// A rise mostly outside the tail is another change, whose end or
						// start it shares.
						if both := tail.shared(c); both > 0 && (2*both < c.to.Sub(c.from) || slowedWhole(before, in.run.within(key, firstPoints(s, spans[index], c, p.ConfirmBuckets), s.Bucket), p)) {
							whole = append(whole, c)
						}
					}
				}
				if len(whole) > 0 {
					points = without(points, whole)
					if moved = tailOf(before, in.run.within(key, points, s.Bucket), few); moved.chance*tries >= p.PatternP {
						return
					}
					from, end = points[0].At, points[len(points)-1].At.Add(s.Bucket)
				}
				o.anomalies = slices.DeleteFunc(o.anomalies, func(a Anomaly) bool {
					span := timeSpan{a.Onset, a.End}
					return rise(a) && tail.shared(span) > 0 && !slices.Contains(whole, span)
				})
				a := o.anomaly(s, scope, 1, PatternTail, from, end, recovered)
				a.OnsetUncertainty, a.Level, a.Baseline = pooled+s.clock(), in.levels[index].Label(), in.baseline
				// The standard score as unlikely as its chance.
				a.moved(moved.was, moved.is)
				a.PeakZ = math.Sqrt2 * math.Erfcinv(math.Max(2*moved.chance, minChance))
				o.anomalies = append(o.anomalies, a)
				o.refer(a, func(time.Time) []SeriesPoint { return reference }, width)
			}
			for _, pool := range pools {
				// Pools that may have slowed are judged together.
				results := in.run.within(key, pool, s.Bucket)
				if tailOf(before, results, p).chance < tailSuspect {
					burst = append(burst, pool)
					continue
				}
				emit(true)
				if in.earlier == nil && !typicalMoved(before, results, p) && len(reference)+len(pool) <= p.MaxBaselineBuckets {
					reference = append(slices.Clip(reference), pool...)
					before = in.run.within(key, reference, width)
				}
			}
			emit(false)
		}
	}
}

// shared is how long two spans have in common.
func (s timeSpan) shared(other timeSpan) time.Duration {
	return max(0, earliest(s.to, other.to).Sub(latest(s.from, other.from)))
}

// toldBy reports whether rises that do not overlap one another tell of a
// slower tail: together they cover at least half of it.
func toldBy(changes []timeSpan, tail timeSpan) bool {
	var covered time.Duration
	for _, c := range changes {
		covered += tail.shared(c)
	}
	return covered > 0 && 2*covered >= tail.to.Sub(tail.from)
}

// testedAtAll adds a test of a series that had none, its baseline too short for
// anything but its pooled results.
func (o *detectOutput) testedAtAll(series, scope string, baseline, pools int) {
	if !slices.ContainsFunc(o.tests, func(t levelTest) bool { return t.series == series && t.scope == scope }) {
		o.tests = append(o.tests, levelTest{series: series, scope: scope, tested: pools, baselineBuckets: max(baseline, 1)})
	}
}

// poolPoints joins consecutive buckets until each pool holds enough results
// and buckets. What is left at the end is no pool.
func poolPoints(s Series, points []SeriesPoint, samples, buckets int) [][]SeriesPoint {
	var out [][]SeriesPoint
	var pool []SeriesPoint
	held := 0
	for _, point := range points {
		if !usableForSeries(s, point) {
			continue
		}
		pool, held = append(pool, point), held+int(point.Count)
		if held >= samples && len(pool) >= buckets {
			out, pool, held = append(out, pool), nil, 0
		}
	}
	return out
}

// tailMove is how one of the slow percentiles moved, and the chance of it.
type tailMove struct{ was, is, chance float64 }

// firstPoints are the first n usable points of a series within a span.
func firstPoints(s Series, points []SeriesPoint, span timeSpan, n int) []SeriesPoint {
	var out []SeriesPoint
	for _, point := range points {
		if len(out) < n && !point.At.Before(span.from) && point.At.Before(span.to) && usableForSeries(s, point) {
			out = append(out, point)
		}
	}
	return out
}

// slowedWhole reports whether typical results slowed, by more than chance, and
// not only the slowest.
func slowedWhole(before, after Distribution, p DetectParams) bool {
	n, m := before.total(), after.total()
	if m == 0 || after.quantile(.5) <= before.quantile(.5) || !typicalMoved(before, after, p) {
		return false
	}
	then, now := before.beyond(before.quantile(.5)), after.beyond(before.quantile(.5))
	return binomialTail(then+now, now, float64(m)/float64(n+m)) < p.PatternP
}

// typicalMoved reports whether the median of two sets moved past the floors.
func typicalMoved(before, after Distribution, p DetectParams) bool {
	was := before.quantile(.5)
	return math.Abs(after.quantile(.5)-was) >= math.Max(p.RelativeFloor*was, p.LatencyFloorMs)
}

// tailOf compares the slowest results of two sets, and takes the likelier of a
// slower p95 and p99 to be one. Its chance is 1 when neither rose past the
// floors, or the median did.
func tailOf(before, after Distribution, p DetectParams) tailMove {
	out := tailMove{chance: 1}
	floor := func(was float64) float64 { return math.Max(p.RelativeFloor*was, p.LatencyFloorMs) }
	n, m := before.total(), after.total()
	if n < p.TailSamples || m < p.TailSamples {
		return out
	}
	if typicalMoved(before, after, p) {
		return out
	}
	for _, q := range []float64{.95, .99} {
		was, is := before.quantile(q), after.quantile(q)
		if is-was < floor(was) {
			continue
		}
		// Were the two alike, each result beyond the old percentile would be of
		// the later set with the chance of any result.
		then, now := before.beyond(was), after.beyond(was)
		if chance := binomialTail(then+now, now, float64(m)/float64(n+m)); chance < out.chance {
			out = tailMove{was, is, chance}
		}
	}
	return out
}

// beyond counts the results over a value.
func (d Distribution) beyond(value float64) int {
	n := 0
	for i := len(d) - 1; i >= 0 && d[i].Value > value; i-- {
		n += d[i].Count
	}
	return n
}

// binomialTail is the chance of at least k of n when each has chance p.
func binomialTail(n, k int, p float64) float64 {
	switch {
	case k <= 0 || p >= 1:
		return 1
	case k > n || p <= 0:
		return 0
	}
	return incompleteBeta(float64(k), float64(n-k+1), p)
}

// brownForsythe is the chance that two sets as differently spread around their
// medians vary alike.
func brownForsythe(a, b []float64) float64 {
	if len(a) < 3 || len(b) < 3 {
		return 1
	}
	var sum, squares [2]float64
	for i, values := range [][]float64{a, b} {
		middle := medianOf(slices.Clone(values))
		for _, v := range values {
			away := math.Abs(v - middle)
			sum[i], squares[i] = sum[i]+away, squares[i]+away*away
		}
	}
	n, m := float64(len(a)), float64(len(b))
	within := squares[0] - sum[0]*sum[0]/n + squares[1] - sum[1]*sum[1]/m
	apart := sum[0]/n - sum[1]/m
	between := apart * apart * n * m / (n + m)
	switch {
	case between <= 0:
		return 1
	case within <= 0:
		return 0
	}
	freedom := n + m - 2
	return incompleteBeta(freedom/2, .5, within/(within+between))
}

// incompleteBeta is the regularized incomplete beta function I_x(a, b), by its
// continued fraction.
func incompleteBeta(a, b, x float64) float64 {
	switch {
	case x <= 0:
		return 0
	case x >= 1:
		return 1
	case x > (a+1)/(a+b+2):
		return 1 - incompleteBeta(b, a, 1-x)
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(lab-la-lb+a*math.Log(x)+b*math.Log1p(-x)) / a
	const tiny = 1e-300
	nonzero := func(v float64) float64 {
		if math.Abs(v) < tiny {
			return tiny
		}
		return v
	}
	c, d := 1.0, 1/nonzero(1-(a+b)*x/(a+1))
	f := d
	for i := 1; i <= 500; i++ {
		m := float64(i)
		for _, term := range [2]float64{m * (b - m) * x / ((a + 2*m - 1) * (a + 2*m)), -(a + m) * (a + b + m) * x / ((a + 2*m) * (a + 2*m + 1))} {
			d = 1 / nonzero(1+term*d)
			c = nonzero(1 + term/c)
			f *= c * d
		}
		if math.Abs(c*d-1) < 1e-12 {
			break
		}
	}
	return front * f
}

// clock is how far the series' times may be off.
func (s Series) clock() time.Duration {
	if s.Document != nil {
		return max(s.ClockUncertainty, s.Document.ClockUncertainty)
	}
	return s.ClockUncertainty
}

// anomaly is a change of a series over a stretch of time, with its identity
// and evidence.
func (o *detectOutput) anomaly(s Series, scope string, sign float64, pattern string, onset, end time.Time, recovered bool) Anomaly {
	direction := DirectionIncrease
	if sign < 0 {
		direction = DirectionDecrease
	}
	from, to := onset.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano)
	of := []string{s.ID, scope, direction, from}
	if pattern != "" {
		of = append(of, pattern)
	}
	window := fmt.Sprintf("%s?from=%s&to=%s", s.Evidence.Locator, from, to)
	return Anomaly{
		ID: stableID("anomaly", of...), Series: s.ID, Role: s.role(), Onset: onset.UTC(), End: end.UTC(), Scope: scope, Direction: direction, Pattern: pattern, Recovered: recovered, Unit: s.Unit,
		Evidence: []EvidenceRef{{ID: stableID("evidence", window), Kind: s.Evidence.Kind, Locator: window}},
	}
}

// refer keeps the baseline buckets behind an anomaly that is explained.
func (o *detectOutput) refer(a Anomaly, before func(time.Time) []SeriesPoint, bucket time.Duration) {
	if _, _, ok := explainedSeries(a.Series); ok && before != nil {
		o.references[a.ID] = bucketSpans(before(a.Onset), bucket)
	}
}

// correlate adds the current stretch of points to what tells how alike
// neighbouring buckets are. A change makes them alike too, so each stretch
// between the ends of changes is measured from its own straight line.
func (d *detector) correlate() {
	if len(d.points) == 0 {
		return
	}
	cuts := []int{0, len(d.points)}
	for _, s := range d.steps {
		cuts = append(cuts, s.from, s.to)
	}
	sort.Ints(cuts)
	for i, to := range cuts[1:] {
		from := cuts[i]
		d.line(d.points[from:to])
	}
}

// maxCurveWeight is how many times the baseline's noise a stretch's may count as.
const maxCurveWeight = 2

// line measures one stretch from its own straight line.
func (t *levelTest) line(points []SeriesPoint) {
	if len(points) < 5 {
		return
	}
	rest := residuals(points)
	power, shared := 0.0, 0.0
	for j, r := range rest {
		power += r * r
		if j > 0 {
			shared += r * rest[j-1]
		}
	}
	if power <= 0 {
		return
	}
	// The curve of a large change is not how alike the noise is, so no stretch
	// counts for much more than the baseline's own noise, the first measured.
	each := power / float64(len(rest))
	if t.noise == 0 {
		t.noise = each
	}
	weight := math.Min(1, maxCurveWeight*t.noise/each)
	t.shared, t.power = t.shared+weight*shared, t.power+weight*power
	t.lines++
	t.lined += len(rest)
}

// residuals are the points' values less their least-squares line, those far
// out drawn in so that no spike hides what the rest do.
func residuals(points []SeriesPoint) []float64 {
	n := float64(len(points))
	middle, mean := (n-1)/2, 0.0
	for _, p := range points {
		mean += p.Value / n
	}
	up, along := 0.0, 0.0
	for i, p := range points {
		x := float64(i) - middle
		up, along = up+x*(p.Value-mean), along+x*x
	}
	out := make([]float64, len(points))
	away := make([]float64, len(points))
	for i, p := range points {
		out[i] = p.Value - mean - up/along*(float64(i)-middle)
		away[i] = math.Abs(out[i])
	}
	if limit := outlyingSigmas * DefaultDetectParams.MADScale * medianOf(away); limit > 0 {
		for i := range out {
			out[i] = math.Max(-limit, math.Min(limit, out[i]))
		}
	}
	return out
}
