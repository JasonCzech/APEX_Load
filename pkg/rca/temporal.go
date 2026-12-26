package rca

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Temporal parameters: what tells a cause from its effect where their onsets
// are too close together to order.
const (
	// LagMinPairs is the fewest independent pairs of buckets a correlation
	// rests on, and LagMinCorrelation the least it may be.
	LagMinPairs       = 8
	LagMinCorrelation = 0.6
	// LagMinSigmas is how many standard errors from none the best of the many
	// lags tried must be: with few pairs some lag always fits by chance.
	LagMinSigmas = 3.0
	// LagPeakWidth is how much less than the best a lag's correlation may be
	// and still be the lag.
	LagPeakWidth = 0.05
	// LagMinSideShare is how much of what a lag explains better than none, among
	// the rises or among the falls, the other of the two must share.
	LagMinSideShare = 0.35
	// LagStretches is how many stretches the pairs are cut into, none of which
	// may carry the correlation alone.
	LagStretches = 4
	// MaxLevelShifts bounds how many other levels each is compared with.
	MaxLevelShifts = 5
	// LagMaxShifts bounds the lags tried between -LeadMargin and LeadMargin.
	LagMaxShifts = 120
	// LagMinCoverage is the share of a wide bucket its finer ones must fill.
	LagMinCoverage = 0.75
	// CoRecoveryBuckets is how many buckets after its symptom a cause may end
	// and still have ended with it.
	CoRecoveryBuckets = 3
	// MaxTemporalCauses and MaxTemporalPairs bound the pairs compared, for each
	// symptom and in all, the strongest first.
	MaxTemporalCauses = 32
	MaxTemporalPairs  = 2000
)

// LimitationTemporalPairsCapped: more causes were unordered with their symptom
// than were compared over time.
const LimitationTemporalPairsCapped = "temporal_pairs_capped"

// Order bases of a chain step whose onsets are unordered.
const (
	OrderByLag   = "lag"
	OrderUnknown = "unknown"
)

// Temporal is what a cause and its symptom show of their order beyond their
// onsets, which were too close together to say.
type Temporal struct {
	// OrderBasis is lag when the symptom's changes follow the cause's, by more
	// than their clocks may differ, and unknown otherwise.
	OrderBasis string       `json:"order_basis"`
	Lag        *TemporalLag `json:"lag,omitempty"`
	// Dose is the rank correlation of how large the two were while both lasted,
	// absent when they were not larger together.
	Dose float64 `json:"dose,omitempty"`
	// CoRecovered says both ended, the cause with the symptom or before.
	CoRecovered bool `json:"co_recovered,omitempty"`
}

// TemporalLag is how far the symptom's changes follow the cause's; negative
// when they lead.
type TemporalLag struct {
	Seconds     float64 `json:"seconds"`
	LowSeconds  float64 `json:"low_seconds"`
	HighSeconds float64 `json:"high_seconds"`
	Correlation float64 `json:"correlation"`
	// Pairs are the pairs of buckets it rests on, less those that only repeat
	// the ones before them.
	Pairs int `json:"pairs"`
}

func (t *Temporal) lagText() string {
	return fmt.Sprintf("%.0f to %.0f s", t.Lag.LowSeconds, t.Lag.HighSeconds)
}

// temporalJudge compares causes with symptoms over the run, each pair once
// however many graphs the hypotheses are judged on.
type temporalJudge struct {
	// lead is Params.LeadMargin.
	lead     time.Duration
	levels   []LoadLevel
	budgeter *Budgeter
	series   map[string]Series
	bounded  map[string]Series
	// allowed is how many causes each symptom may be compared with.
	allowed map[string]int
	judged  map[temporalPair]*Temporal
}

// temporalPair identifies a comparison. A cause may be dated anew for a symptom
// (generatorFit), so its times are part of it.
type temporalPair struct {
	symptom, cause string
	onset, end     int64
}

func newTemporalJudge(anomalies []Anomaly, all []Series, graph Graph, levels []LoadLevel, lead time.Duration, budgeter *Budgeter) *temporalJudge {
	series := make(map[string]Series, len(all))
	for _, s := range all {
		series[s.ID] = s
	}
	j := &temporalJudge{lead: lead, levels: levels, budgeter: budgeter, series: series, bounded: map[string]Series{}, allowed: map[string]int{}, judged: map[temporalPair]*Temporal{}}
	var symptoms []Anomaly
	causes := map[string]bool{}
	for _, a := range anomalies {
		if s := series[a.Series]; a.Scope == ScopeLevel {
			continue
		} else if symptomKind(a, s) != "" {
			symptoms = append(symptoms, a)
		} else if s.role() == RoleCause && s.eventRule() == "" {
			causes[a.ID] = true
		}
	}
	slices.SortStableFunc(symptoms, func(a, b Anomaly) int {
		return cmp.Or(cmp.Compare(math.Abs(b.PeakZ), math.Abs(a.PeakZ)), cmp.Compare(a.ID, b.ID))
	})
	left := MaxTemporalPairs
	walker := newGraphWalker(graph)
	reached := map[string]map[string]bool{}
	for _, symptom := range symptoms {
		if reached[symptom.Series] == nil {
			reached[symptom.Series] = walker.from(seriesNodes(series[symptom.Series])).reach()
		}
		offered := 0
		for _, cause := range newEarlierEpisodes(symptom, anomalies, series).changes {
			if !causes[cause.ID] || cause.Scope != symptom.Scope || onsetOrder(cause, symptom) != signatures.Unordered {
				continue
			}
			// grade leaves out what is measured on the symptom's own requests.
			if s := series[cause.Series]; !sameRequests(s, walker.connected(seriesNodes(s), reached[symptom.Series])) {
				offered++
			}
		}
		j.allowed[symptom.ID] = min(MaxTemporalCauses, left)
		left -= min(offered, j.allowed[symptom.ID])
	}
	return j
}

// grade compares a symptom with the causes whose onsets are unordered with it,
// connected ones first and then the strongest, and marks the observations with
// what it found. It returns that by cause, how many pairs were left out over
// the bound, and whether the budget ran out first.
func (j *temporalJudge) grade(symptom Anomaly, observations []signatures.Observation, causes map[string]Anomaly) (map[string]*Temporal, int, bool) {
	var unordered []*signatures.Observation
	for i := range observations {
		if o := &observations[i]; o.Order == signatures.Unordered && !o.SameRequests && j.series[o.Series].eventRule() == "" {
			unordered = append(unordered, o)
		}
	}
	if len(unordered) == 0 {
		return nil, 0, false
	}
	slices.SortStableFunc(unordered, func(a, b *signatures.Observation) int {
		if a.Connected != b.Connected {
			if a.Connected {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(math.Abs(b.PeakZ), math.Abs(a.PeakZ)), cmp.Compare(a.AnomalyID, b.AnomalyID))
	})
	kept := unordered[:min(len(unordered), j.allowed[symptom.ID])]
	out := map[string]*Temporal{}
	var track *lagTrack
	for _, o := range kept {
		found, ok := j.compare(causes[o.AnomalyID], symptom, &track)
		if !ok {
			return out, 0, true
		}
		if found != nil {
			out[o.AnomalyID] = found
			o.Lagged, o.Dose, o.CoRecovered = found.OrderBasis == OrderByLag, found.Dose > 0, found.CoRecovered
		}
	}
	return out, len(unordered) - len(kept), false
}

// compare says what a cause and a symptom, or two causes, show of their order
// over the run, and false when the budget ran out first. track keeps the
// symptom's for its next comparison, and may be nil.
func (j *temporalJudge) compare(cause, symptom Anomaly, track **lagTrack) (*Temporal, bool) {
	key := temporalPair{symptom.ID, cause.ID, cause.Onset.UnixNano(), cause.End.UnixNano()}
	if found, known := j.judged[key]; known {
		return found, true
	}
	if j.budgeter != nil && j.budgeter.Exhausted() {
		return nil, false
	}
	if track == nil {
		track = new(*lagTrack)
	}
	if *track == nil {
		*track = j.track(symptom)
	}
	found := compareOverTime(cause, symptom, j.track(cause), *track, j.lead)
	j.judged[key] = found
	return found, true
}

// lagTrack is a series as its correlation over time reads it: how each bucket
// ranks once what the load and the change itself account for is taken out.
type lagTrack struct {
	spans  [][]lagPoint
	widths []time.Duration
	// starts are when the levels began.
	starts []time.Time
	// width is the bucket at the change, and clock how far its times may be off.
	width, clock time.Duration
	// unsure says nothing tells how far.
	unsure bool
	// behind is how long before its time a value may describe: half a
	// snapshot's step, or half the window it is a rate or an average over.
	behind time.Duration
}

// lagPoint is a bucket by its middle.
type lagPoint struct {
	at   time.Time
	rank float64
}

// track prepares the series an anomaly is of. Each level's buckets inside the
// anomaly and outside it are measured from their own medians: two series that
// each only stepped once, with the load or by themselves, are then flat, for
// that one step is what their onsets already tell. Ranks keep one shared
// outlier from being the whole correlation.
func (j *temporalJudge) track(a Anomaly) *lagTrack {
	s, known := j.bounded[a.Series]
	if !known {
		s = boundedSeries(j.series[a.Series], NewBudgeter(DefaultBudget, nil, nil))
		j.bounded[a.Series] = s
	}
	out := &lagTrack{spans: make([][]lagPoint, len(j.levels)), widths: make([]time.Duration, len(j.levels)), width: s.BucketAt(a.Onset), clock: s.ClockUncertainty, unsure: s.ClockUnmeasured}
	snapshot := s.Observation == ObservationSnapshot && s.Native == 0
	if snapshot {
		out.behind = max(out.width, s.Window) / 2
	}
	for _, l := range j.levels {
		out.starts = append(out.starts, l.Start)
	}
	var all []*lagPoint
	for i, points := range segments(s, j.levels) {
		width := s.over(j.levels[i]).Bucket
		out.widths[i] = width
		var parts [2][]float64
		inside := func(p SeriesPoint) int {
			if !p.At.Before(a.Onset) && p.At.Before(a.End) {
				return 1
			}
			return 0
		}
		for _, p := range points {
			if usable(p) {
				parts[inside(p)] = append(parts[inside(p)], p.Value)
			}
		}
		sort.Float64s(parts[0])
		sort.Float64s(parts[1])
		medians := [2]float64{medianSorted(parts[0]), medianSorted(parts[1])}
		for _, p := range points {
			if !usable(p) {
				continue
			}
			at := p.At
			if !snapshot {
				at = at.Add(width / 2)
			}
			out.spans[i] = append(out.spans[i], lagPoint{at, p.Value - medians[inside(p)]})
		}
		for k := range out.spans[i] {
			all = append(all, &out.spans[i][k])
		}
	}
	slices.SortStableFunc(all, func(a, b *lagPoint) int { return cmp.Compare(a.rank, b.rank) })
	for from := 0; from < len(all); {
		to := from + 1
		for to < len(all) && all[to].rank == all[from].rank {
			to++
		}
		rank := float64(from+to-1) / 2
		for ; from < to; from++ {
			all[from].rank = rank
		}
	}
	return out
}

// lagPairs are the wide buckets of one series beside what the finer one was
// over the same width, shifted in time.
type lagPairs struct {
	x, y []float64
	// level and index place each pair, to know which follow one another, and at
	// is the middle of the wide bucket.
	level, index []int
	at           []time.Time
}

// pairAt pairs the wide buckets with the finer series shift later, reusing
// into's memory.
func pairAt(coarse, fine *lagTrack, shift time.Duration, into lagPairs) lagPairs {
	out := lagPairs{into.x[:0], into.y[:0], into.level[:0], into.index[:0], into.at[:0]}
	for i, wide := range coarse.spans {
		width, step := coarse.widths[i], fine.widths[i]
		if step <= 0 || step > width+width/10 {
			continue
		}
		need := max(1, LagMinCoverage*float64(width)/float64(step))
		points := fine.spans[i]
		first, next, sum := 0, 0, 0.0
		for k, p := range wide {
			from := p.at.Add(shift - width/2)
			to := from.Add(width)
			for ; next < len(points) && points[next].at.Before(to); next++ {
				sum += points[next].rank
			}
			for ; first < next && points[first].at.Before(from); first++ {
				sum -= points[first].rank
			}
			if n := float64(next - first); n >= need {
				// A bucket centred on an edge is half in: were it counted at one
				// end only, the window would lie to that side.
				total, weight := sum, n
				if points[first].at.Equal(from) {
					total, weight = total-points[first].rank/2, weight-0.5
				}
				if next < len(points) && points[next].at.Equal(to) {
					total, weight = total+points[next].rank/2, weight+0.5
				}
				out.x, out.y = append(out.x, p.rank), append(out.y, total/weight)
				out.level, out.index, out.at = append(out.level, i), append(out.index, k), append(out.at, p.at)
			}
		}
	}
	return out
}

// independent is how many of the pairs count: buckets that repeat those before
// them, in both series, are no new observation of how the two move together
// (Bartlett's formula, over every distance at which both repeat themselves by
// more than chance: a cycle does so again and again).
func (p lagPairs) independent() float64 {
	n := len(p.x)
	repeat := func(values []float64, k int) (float64, bool) {
		mean, sum, total, count := 0.0, 0.0, 0.0, 0
		for _, v := range values {
			mean += v / float64(n)
		}
		for i, v := range values {
			total += (v - mean) * (v - mean)
			// The k-th before it, where none between them is missing.
			if i >= k && p.level[i] == p.level[i-k] && p.index[i]-p.index[i-k] == k {
				sum += (v - mean) * (values[i-k] - mean)
				count++
			}
		}
		if count < 3 || total == 0 {
			return 0, false
		}
		r := sum / total * float64(n) / float64(count)
		if math.Abs(r) < 2/math.Sqrt(float64(count)) {
			r = 0
		}
		return r, true
	}
	sum := 0.0
	for k := 1; k < n; k++ {
		x, okX := repeat(p.x, k)
		y, okY := repeat(p.y, k)
		if !okX || !okY {
			break
		}
		if x*y <= 0 {
			continue
		}
		sum += (1 - float64(k)/float64(n)) * math.Min(x*y, 1)
		if float64(n)/(1+2*sum) < LagMinPairs {
			break
		}
	}
	return float64(n) / (1 + 2*sum)
}

// compareOverTime says what a cause and a symptom show of their order over the
// run, nil when that is nothing.
func compareOverTime(cause, symptom Anomaly, of, on *lagTrack, lead time.Duration) *Temporal {
	sign := 1.0
	if cause.Direction != symptom.Direction {
		sign = -1
	}
	out := Temporal{OrderBasis: OrderUnknown, CoRecovered: coRecovered(cause, symptom, max(of.width, on.width), of.clock+on.clock, lead)}
	// The wider buckets stay as they are and the finer series is measured over
	// their width, shifted by its own bucket: that tells lags well below the
	// wide one apart. toLag turns a shift of the finer into the symptom's lag.
	coarse, fine, toLag := of, on, 1.0
	if of.width < on.width {
		coarse, fine, toLag = on, of, -1.0
	}
	var shift time.Duration
	if lag, at, firm := measureLag(coarse, fine, sign, toLag, lead); lag != nil {
		out.Lag = lag
		// A snapshot's value, a rate over a window above all, describes the
		// time before it.
		lag.HighSeconds += of.behind.Seconds()
		lag.LowSeconds -= on.behind.Seconds()
		// The onsets leave the order open, yet not every lag.
		gap, tolerance := symptom.Onset.Sub(cause.Onset).Seconds(), (cause.OnsetUncertainty + symptom.OnsetUncertainty).Seconds()
		if firm && !of.unsure && !on.unsure && lag.LowSeconds > (of.clock+on.clock).Seconds() && lag.LowSeconds <= gap+tolerance && lag.HighSeconds >= gap-tolerance {
			out.OrderBasis, shift = OrderByLag, at
		}
	}
	out.Dose = dose(pairAt(coarse, fine, shift, lagPairs{}), sign, latest(cause.Onset, symptom.Onset), earliest(cause.End, symptom.End))
	if out.Lag == nil && out.Dose == 0 && !out.CoRecovered {
		return nil
	}
	return &out
}

// measureLag finds the shift at which two series move together best. It is nil
// when they do so at none, or as well at the furthest shift tried: then where
// the best ends was not seen. What the two do again after every step of the load
// (stepResponse) is the load's doing and is taken off. firm says the lag holds
// for the whole of what they share, not only part of it (holdsThroughout).
func measureLag(coarse, fine *lagTrack, sign, toLag float64, lead time.Duration) (lag *TemporalLag, shift time.Duration, firm bool) {
	if fine.width <= 0 {
		return nil, 0, false
	}
	step := fine.width
	if least := 2 * lead / LagMaxShifts; step < least {
		step *= time.Duration(int64((least + step - 1) / step))
	}
	reach := int(lead / step)
	if reach < 1 {
		return nil, 0, false
	}
	var pairs lagPairs
	correlations, counts, most := make([]float64, 2*reach+1), make([]int, 2*reach+1), 0
	again, seen := make([]float64, 2*reach+1), make([]float64, 2*reach+1)
	for i := range correlations {
		pairs = pairAt(coarse, fine, time.Duration(i-reach)*step, pairs)
		counts[i] = len(pairs.x)
		most = max(most, counts[i])
		if r, ok := analysis.PearsonValues(pairs.x, pairs.y); ok {
			correlations[i] = sign * r
		}
	}
	if slices.Max(correlations) < LagMinCorrelation {
		return nil, 0, false
	}
	for _, other := range fine.otherLevels() {
		for i := range correlations {
			pairs = pairAt(coarse, other, time.Duration(i-reach)*step, pairs)
			if r, ok := analysis.PearsonValues(pairs.x, pairs.y); ok && len(pairs.x) >= LagMinPairs {
				again[i] += sign * r
				seen[i]++
			}
		}
	}
	for i := range correlations {
		if seen[i] > 0 {
			correlations[i] -= max(0, again[i]/seen[i])
		}
	}
	best := -1
	for i, r := range correlations {
		if counts[i] < LagMinPairs || 2*counts[i] < most {
			continue
		}
		if best < 0 || r > correlations[best] || r == correlations[best] && absInt(i-reach) < absInt(best-reach) {
			best = i
		}
	}
	if best < 0 || correlations[best] < LagMinCorrelation {
		return nil, 0, false
	}
	at := time.Duration(best-reach) * step
	r, independent := correlations[best], pairAt(coarse, fine, at, pairs).independent()
	if independent < LagMinPairs || math.Atanh(r)*math.Sqrt(independent-3) < LagMinSigmas {
		return nil, 0, false
	}
	first, last := best, best
	for i, other := range correlations {
		if other >= r-LagPeakWidth {
			first, last = min(first, i), max(last, i)
		}
	}
	if first == 0 || last == len(correlations)-1 {
		return nil, 0, false
	}
	// The lag lies up to half a step either side of those tried.
	lagAt, half := func(i int) float64 { return toLag * float64(i-reach) * step.Seconds() }, step.Seconds()/2
	return &TemporalLag{Seconds: lagAt(best), LowSeconds: math.Min(lagAt(first), lagAt(last)) - half, HighSeconds: math.Max(lagAt(first), lagAt(last)) + half, Correlation: math.Round(sign*r*1000) / 1000, Pairs: int(independent)}, at,
		holdsThroughout(pairAt(coarse, fine, 0, lagPairs{}), pairAt(coarse, fine, at, lagPairs{}), sign, max(1, int(at.Abs()/max(coarse.width, 1))))
}

// otherLevels are the track with each level's buckets put in another's place,
// as long after its start, once for every distance between the two up to
// MaxLevelShifts. What a series still shares with another then is what both do
// after any step of the load: warming up, overshooting, settling.
func (t *lagTrack) otherLevels() []*lagTrack {
	var out []*lagTrack
	n := len(t.spans)
	for by := 1; by < n && by <= MaxLevelShifts; by++ {
		moved := *t
		moved.spans, moved.widths = make([][]lagPoint, n), make([]time.Duration, n)
		for i := range moved.spans {
			from := (i + by) % n
			moved.widths[i] = t.widths[from]
			for _, p := range t.spans[from] {
				moved.spans[i] = append(moved.spans[i], lagPoint{p.at.Add(t.starts[i].Sub(t.starts[from])), p.rank})
			}
		}
		out = append(out, &moved)
	}
	return out
}

// holdsThroughout reports whether the pairs at a lag fit better than those at
// none both where the series rise and where they fall, and correlate without any
// one stretch of the run. Episodes that begin together and end one after the
// other fit a lag by their ends alone, and one episode is one observation.
func holdsThroughout(none, lagged lagPairs, sign float64, reach int) bool {
	for k := range LagStretches {
		from, to := k*len(lagged.x)/LagStretches, (k+1)*len(lagged.x)/LagStretches
		r, ok := analysis.PearsonValues(slices.Concat(lagged.x[:from], lagged.x[to:]), slices.Concat(lagged.y[:from], lagged.y[to:]))
		if !ok || sign*r < LagMinCorrelation {
			return false
		}
	}
	type place struct{ level, index int }
	level := func(p lagPairs) map[place]float64 {
		x, y := standardized(p.x), standardized(p.y)
		out := make(map[place]float64, len(x))
		for i := range x {
			out[place{p.level[i], p.index[i]}] = (x[i] - sign*y[i]) * (x[i] - sign*y[i])
		}
		return out
	}
	before, after := level(none), level(lagged)
	at := make(map[place]float64, len(lagged.x))
	for i, x := range lagged.x {
		at[place{lagged.level[i], lagged.index[i]}] = x
	}
	rises, falls := 0.0, 0.0
	// In the pairs' order: a sum of floats depends on it.
	for i, x := range lagged.x {
		p := place{lagged.level[i], lagged.index[i]}
		from, okFrom := at[place{p.level, p.index - reach}]
		to, okTo := at[place{p.level, p.index + reach}]
		if !okFrom {
			from = x
		}
		if !okTo {
			to = x
		}
		without, both := before[p]
		if !both {
			continue
		}
		if gain := without - after[p]; to > from {
			rises += gain
		} else if to < from {
			falls += gain
		}
	}
	return min(rises, falls) > 0 && min(rises, falls) >= LagMinSideShare*max(rises, falls)
}

// standardized are values less their mean, over their standard deviation.
func standardized(values []float64) []float64 {
	mean, square := 0.0, 0.0
	for _, v := range values {
		mean += v / float64(len(values))
	}
	for _, v := range values {
		square += (v - mean) * (v - mean) / float64(len(values))
	}
	out := make([]float64, len(values))
	if square > 0 {
		for i, v := range values {
			out[i] = (v - mean) / math.Sqrt(square)
		}
	}
	return out
}

// dose is the rank correlation of two changes' sizes while both lasted, 0 when
// they were not larger together or lasted too briefly to say. Load levels are
// no doses: the load moves both.
func dose(pairs lagPairs, sign float64, from, to time.Time) float64 {
	var both lagPairs
	for i, at := range pairs.at {
		if !at.Before(from) && at.Before(to) {
			both.x, both.y = append(both.x, pairs.x[i]), append(both.y, pairs.y[i])
			both.level, both.index = append(both.level, pairs.level[i]), append(both.index, pairs.index[i])
		}
	}
	r, ok := analysis.PearsonValues(both.x, both.y)
	if r *= sign; !ok || r < LagMinCorrelation || both.independent() < LagMinPairs {
		return 0
	}
	return math.Round(r*1000) / 1000
}

// coRecovered reports whether both changes ended and the cause's end fits the
// symptom's: no later than detection could place it, and no longer before than
// a cause may begin before its symptom.
func coRecovered(cause, symptom Anomaly, bucket, clock, lead time.Duration) bool {
	return cause.Recovered && symptom.Recovered && !cause.End.After(symptom.End.Add(CoRecoveryBuckets*bucket+clock)) && !cause.End.Before(symptom.End.Add(-lead))
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
