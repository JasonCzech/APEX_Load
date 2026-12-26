package rca

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// How a load response is fitted. Calibration should move KneeMinImprovement
// and KneeLevelError by the top-1 recovery of the capacity classes.
const (
	// KneeSlopeRatio: past a knee, what worsens with load does so at least
	// this many times as fast, and throughput gains at most that part of what
	// it did.
	KneeSlopeRatio = 3.0
	// MinKneeLevels distinct loads are needed for a fit: three points fit two
	// lines whatever they are.
	MinKneeLevels = 4
	// KneeMinImprovement is how much less the squared error, in standard
	// errors, must be with the bend than along one line. Chance passes it one time
	// in a hundred at one load, and more often at the best of several; with the
	// slopes and the rise a bend also needs, at most about three straight series in
	// two hundred are taken to bend (TestFitLoadResponseSeldomBendsALine).
	KneeMinImprovement = 6.6
	// KneeLevelError is how well a load's median is known at best, as a part
	// of it: two holds of one load differ by more than their buckets show.
	KneeLevelError = 0.03
	// KneeMinRise is the part of what the loads before predict that the
	// highest load must be away from it.
	KneeMinRise = 0.1
	// KneeStrongLevels are the loads a bend needs to be sure of where it is.
	KneeStrongLevels = 5
	// MaxLoadResponses are the responses, and the bends, an assessment lists.
	MaxLoadResponses = 200
	// MaxCapacityResources are the resources one hypothesis names.
	MaxCapacityResources = 5
)

// Qualities of a knee.
const (
	// KneeAdequate: it is there, but one load decides where, or whether.
	KneeAdequate = "adequate"
	// KneeStrong: leaving out any one load moves it by at most one.
	KneeStrong = "strong"
)

// How a series answers the load.
const (
	ResponseFlat         = "flat"
	ResponseExpected     = "expected_with_load"
	ResponseBends        = "bends"
	ResponseReachesBound = "reaches_bound"
)

// ScopeLevel is a change against what the lower loads of the run predict.
const ScopeLevel = "level"

// Limitations of load responses.
const (
	// LimitationLoadLevelsInsufficient: the run held several loads, but too
	// few of them to say whether anything bends.
	LimitationLoadLevelsInsufficient = "load_levels_insufficient"
	// LimitationLoadResponseTruncated: more series were fitted than listed.
	LimitationLoadResponseTruncated = "load_response_truncated"
)

// ResponseLevel is a series at one load: its median (its mean, for a rate of
// rare events), the values behind that and their spread, 0 when not known.
type ResponseLevel struct {
	Load    float64 `json:"load"`
	Value   float64 `json:"value"`
	Samples int     `json:"samples,omitempty"`
	Scale   float64 `json:"scale,omitempty"`
}

// LoadFit is where a series bends as the load grows. Without a bend there is
// a Reason, and both slopes are that of the one line.
type LoadFit struct {
	// The bend is between LastGoodLoad and FirstDegradedLoad.
	LastGoodLoad      *float64 `json:"last_good_load,omitempty"`
	FirstDegradedLoad *float64 `json:"first_degraded_load,omitempty"`
	SlopeBefore       float64  `json:"slope_before"`
	SlopeAfter        float64  `json:"slope_after"`
	Quality           string   `json:"quality,omitempty"`
	Reason            string   `json:"reason,omitempty"`

	// strength is the improvement over one line, and expected what the loads
	// before the bend predict at the highest.
	strength, expected float64
}

// RampUp is how many of the loads, in the order the run held them, lead up to
// its peak, a plateau there included. What a run does on its way down says
// more of what it had done to the system than of the load.
func RampUp(loads []float64, tolerance float64) int {
	peak := 0
	for i, load := range loads {
		if load > loads[peak] {
			peak = i
		}
	}
	end := peak + 1
	for end < len(loads) && loads[end] >= loads[peak]*(1-tolerance) {
		end++
	}
	return min(end, len(loads))
}

// FitLoadResponse finds where a series bends as the load grows: one line
// against two joined at a load, by squared error weighted by how well each
// level is known. A series that saturates (throughput) bends where it stops
// gaining, any other where it steepens. floor is the smallest change that
// matters in its unit. A load given twice counts once. It is the one knee
// computation: the archive's report, the capacity sweep and the assessment all
// call it.
func FitLoadResponse(levels []ResponseLevel, saturates bool, floor float64) LoadFit {
	return fitLoadResponse(levels, saturates, floor, KneeSlopeRatio)
}

// fitLoadResponse is FitLoadResponse with Params.KneeSlopeRatio.
func fitLoadResponse(levels []ResponseLevel, saturates bool, floor, ratio float64) LoadFit {
	levels = slices.Clone(levels)
	slices.SortStableFunc(levels, func(a, b ResponseLevel) int { return cmp.Compare(a.Load, b.Load) })
	levels = slices.CompactFunc(levels, func(a, b ResponseLevel) bool { return a.Load == b.Load })
	fit, at := bendOf(levels, saturates, floor, ratio)
	if at < 0 {
		return fit
	}
	fit.Quality = KneeAdequate
	if len(levels) >= KneeStrongLevels {
		fit.Quality = KneeStrong
		for i := range levels {
			_, without := bendOf(slices.Delete(slices.Clone(levels), i, i+1), saturates, floor, ratio)
			if without >= i {
				without++
			}
			if without < 0 || max(without-at, at-without) > 1 {
				fit.Quality = KneeAdequate
				break
			}
		}
	}
	return fit
}

// bendOf is the fit without its quality, and the index of the last good level,
// -1 for none. The loads are distinct and in order.
func bendOf(levels []ResponseLevel, saturates bool, floor, ratio float64) (LoadFit, int) {
	points := weigh(levels)
	slope, straight := fitLine(points)
	out := LoadFit{SlopeBefore: slope, SlopeAfter: slope}
	if len(levels) < MinKneeLevels {
		out.Reason = fmt.Sprintf("fewer than %d load levels to judge it by", MinKneeLevels)
		return out, -1
	}
	at, best := -1, math.Inf(1)
	last := len(points) - 1
	for b := 1; b < last; b++ {
		level, before, after, squared := fitHinge(points, b)
		span := points[last].x - points[b].x
		expected := level + before*span
		switch {
		case saturates && after > before/ratio, !saturates && (after <= 0 || after < ratio*before):
			continue
		case math.Abs(after-before)*span <= math.Max(floor, KneeMinRise*math.Abs(expected)), straight-squared < KneeMinImprovement, squared >= best:
			continue
		}
		at, best = b, squared
		out.SlopeBefore, out.SlopeAfter, out.strength, out.expected = before, after, straight-squared, expected
	}
	if at < 0 {
		out.Reason = fmt.Sprintf("no load level past which it clearly grows at least %g times as fast", ratio)
		if saturates {
			out.Reason = fmt.Sprintf("no load level past which it clearly gains at most 1/%g as much per added load", ratio)
		}
		return out, -1
	}
	good, degraded := levels[at].Load, levels[at+1].Load
	out.LastGoodLoad, out.FirstDegradedLoad = &good, &degraded
	return out, at
}

type weighted struct{ x, y, w float64 }

// weigh gives each level the weight of its standard error: a median's, or
// KneeLevelError when that is more.
func weigh(levels []ResponseLevel) []weighted {
	usual := 0.0
	for _, l := range levels {
		usual += math.Abs(l.Value) / float64(len(levels))
	}
	out := make([]weighted, len(levels))
	for i, l := range levels {
		e := KneeLevelError * math.Max(math.Abs(l.Value), usual)
		if l.Samples > 0 {
			e = math.Max(e, 1.2533*l.Scale/math.Sqrt(float64(l.Samples)))
		}
		if e <= 0 {
			e = 1 // all of it is zero
		}
		out[i] = weighted{l.Load, l.Value, 1 / (e * e)}
	}
	return out
}

// fitLine is the slope of the weighted least-squares line and its squared
// error.
func fitLine(points []weighted) (slope, squared float64) {
	var w, x, y float64
	for _, p := range points {
		w, x, y = w+p.w, x+p.w*p.x, y+p.w*p.y
	}
	if w == 0 {
		return 0, 0
	}
	x, y = x/w, y/w
	var xx, xy float64
	for _, p := range points {
		xx, xy = xx+p.w*(p.x-x)*(p.x-x), xy+p.w*(p.x-x)*(p.y-y)
	}
	if xx > 0 {
		slope = xy / xx
	}
	for _, p := range points {
		residual := p.y - y - slope*(p.x-x)
		squared += p.w * residual * residual
	}
	return slope, squared
}

// fitHinge fits two lines joined at point b: the value there, both slopes and
// the squared error. The first never falls: what a cold start slowed is not the
// start of a trend.
func fitHinge(points []weighted, b int) (level, before, after, squared float64) {
	var w, y, p, pp, py, q, qq, qy float64
	for _, of := range points {
		u := of.x - points[b].x
		w, y = w+of.w, y+of.w*of.y
		if u < 0 {
			p, pp, py = p+of.w*u, pp+of.w*u*u, py+of.w*u*of.y
		} else {
			q, qq, qy = q+of.w*u, qq+of.w*u*u, qy+of.w*u*of.y
		}
	}
	// The slopes given the level, put into its own equation.
	level = (y - p*py/pp - q*qy/qq) / (w - p*p/pp - q*q/qq)
	if before = (py - level*p) / pp; before < 0 {
		level, before = (y-q*qy/qq)/(w-q*q/qq), 0
	}
	after = (qy - level*q) / qq
	for _, of := range points {
		u := of.x - points[b].x
		residual := of.y - level - before*math.Min(u, 0) - after*math.Max(u, 0)
		squared += of.w * residual * residual
	}
	return level, before, after, squared
}

// LoadResponse is how one series answered the run's ramp up. Growth in step
// with the load explains nothing: what bends, or runs out, may.
type LoadResponse struct {
	Series   string          `json:"series"`
	Role     string          `json:"role"`
	Kind     string          `json:"kind"`
	Unit     string          `json:"unit,omitempty"`
	Class    string          `json:"class"`
	LoadUnit string          `json:"load_unit"`
	Levels   []ResponseLevel `json:"levels"`
	LoadFit
	// BoundAtLoad is the load from which on it stayed at its limit, having had
	// room at a lower one, and State the evidence of it there.
	BoundAtLoad *float64 `json:"bound_at_load,omitempty"`
	State       string   `json:"state,omitempty"`

	// bent and bound are the places, in order of load, of the first load it is
	// degraded at and of that it reached its limit at; -1 for none. bend is
	// its anomaly, with its evidence. pressed says it was at its limit at every
	// load it was judged at.
	bent, bound int
	pressed     bool
	bend        string
	evidence    []EvidenceRef
	held        StateEvidence
}

// loadAxis is the ramp up of a run in one unit of load.
type loadAxis struct {
	unit string
	// loads are the distinct loads, lowest first, each held at the levels of
	// members and of one load level group.
	loads   []float64
	members [][]int
	groups  []int
	end     time.Time
}

// axisOf puts the loads of a run on one axis: VUsers, else the arrival rate,
// whichever every level has and tells their loads apart. The two are never
// mixed.
func axisOf(levels []LoadLevel, tolerance float64) (loadAxis, bool) {
	groups := levelGroups(levels, tolerance)
	for _, unit := range []string{LoadUnitVUsers, LoadUnitRate} {
		loads := make([]float64, len(levels))
		for i, l := range levels {
			if loads[i] = l.VUsers; unit == LoadUnitRate {
				loads[i] = l.Rate
			}
		}
		if len(loads) == 0 || slices.Min(loads) <= 0 {
			continue
		}
		n := RampUp(loads, tolerance)
		axis := loadAxis{unit: unit, end: levels[n-1].End}
		order := []int{}
		for g, group := range groups {
			if group[0] < n {
				order = append(order, g)
			}
		}
		slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(loads[groups[a][0]], loads[groups[b][0]]) })
		apart := true
		for i, g := range order {
			load := loads[groups[g][0]]
			apart = apart && (i == 0 || load > axis.loads[i-1]*(1+tolerance))
			axis.loads, axis.groups = append(axis.loads, load), append(axis.groups, g)
			axis.members = append(axis.members, slices.DeleteFunc(slices.Clone(groups[g]), func(i int) bool { return i >= n }))
		}
		if apart {
			return axis, true
		}
	}
	return loadAxis{}, false
}

// loadResponses are how a run's series answered its ramp up.
type loadResponses struct {
	axis     loadAxis
	bySeries map[string]*LoadResponse
	// resources are those that can run out, in series order.
	resources []*LoadResponse
}

// respond fits every symptom and cause at the loads of the run's ramp up, and
// gives each that bends an anomaly. held are how near their limits they stayed.
func respond(series []Series, levels []LoadLevel, held map[string]heldLevels, judged *JudgedSeries, tuned Params, budgeter *Budgeter) (loadResponses, []Anomaly, []Limitation) {
	out, params := loadResponses{bySeries: map[string]*LoadResponse{}}, tuned.Detect
	if groups := len(levelGroups(levels, params.LevelTolerance)); groups < 2 {
		return out, nil, nil
	}
	axis, ok := axisOf(levels, params.LevelTolerance)
	if !ok {
		return out, nil, []Limitation{{Code: LimitationLoadLevelsInsufficient, Detail: "neither VUsers nor the arrival rate was set at every load and tells the loads apart, so nothing was fitted against the load"}}
	}
	if len(axis.loads) < MinKneeLevels {
		return out, nil, []Limitation{{Code: LimitationLoadLevelsInsufficient, Detail: fmt.Sprintf("the run held %d different loads on its way up, and it takes %d to say whether anything bends", len(axis.loads), MinKneeLevels)}}
	}
	out.axis = axis
	var bends []Anomaly
	var limitations []Limitation
	for i, s := range series {
		if i%64 == 63 && budgeter.Exhausted() {
			limitations = append(limitations, Limitation{Code: LimitationStageSkipped, Detail: fmt.Sprintf("load response: the analysis budget ran out after %d of %d series", i, len(series))})
			break
		}
		kind, role := measures(s), s.role()
		if kind == "" || role != RoleSymptom && role != RoleCause || !deviceEvidence(s, kind) || s.Observation == ObservationCumulative || s.Kind == SeriesBrowserDocument || s.eventRule() != "" {
			continue
		}
		s = inOrder(s)
		r := axis.fit(s, levels, held[s.ID], tuned)
		if r == nil {
			continue
		}
		judged.mark(ScopeLevel, s.ID)
		if r.bent >= 0 {
			a := axis.bend(s, *r, levels, params)
			r.bend, r.evidence = a.ID, a.Evidence
			bends = append(bends, a)
		}
		out.bySeries[s.ID] = r
		if role == RoleCause && slices.Contains(signatures.CapacityLimit.Required, kind) {
			out.resources = append(out.resources, r)
		}
	}
	if len(bends) > MaxLoadResponses {
		slices.SortStableFunc(bends, func(a, b Anomaly) int {
			first := func(a Anomaly) int {
				if a.Role == RoleSymptom {
					return 0
				}
				return 1
			}
			return cmp.Or(cmp.Compare(first(a), first(b)), cmp.Compare(math.Abs(b.PeakZ), math.Abs(a.PeakZ)), cmp.Compare(a.Series, b.Series))
		})
		for _, a := range bends[MaxLoadResponses:] {
			out.bySeries[a.Series].bend = ""
		}
		bends = bends[:MaxLoadResponses]
	}
	return out, bends, limitations
}

// worsensDown reports whether a series is worse the lower it is.
func worsensDown(s Series) bool { return s.Semantics.Polarity == signatures.LowerIsWorse }

// fit is how one series answered the loads, nil when too few of them have
// enough buckets.
func (x loadAxis) fit(s Series, levels []LoadLevel, held heldLevels, tuned Params) *LoadResponse {
	params := tuned.Detect
	r := &LoadResponse{Series: s.ID, Role: s.role(), Kind: measures(s), Unit: s.Unit, LoadUnit: x.unit, Levels: []ResponseLevel{}, bent: -1, bound: -1}
	spans := segments(s, levels)
	for i, group := range x.members {
		var points []SeriesPoint
		for _, index := range group {
			points = append(points, usablePoints(spans[index])...)
		}
		if len(points) < StateMinBuckets {
			continue
		}
		values := pointValues(points)
		median := medianOf(values)
		for i, v := range values {
			values[i] = math.Abs(v - median)
		}
		level := ResponseLevel{Load: x.loads[i], Value: median, Samples: len(points), Scale: math.Max(params.MADScale*medianOf(values), unitFloor(s, params))}
		if s.sampled() {
			// Most buckets of a rare event hold none.
			level.Value, _ = weightedMean(points)
		}
		r.Levels = append(r.Levels, level)
	}
	if len(r.Levels) < MinKneeLevels {
		return nil
	}
	fitted := r.Levels
	if worsensDown(s) {
		fitted = slices.Clone(fitted)
		for i := range fitted {
			fitted[i].Value = -fitted[i].Value
		}
	}
	saturates := r.Role == RoleSymptom && r.Kind == signatures.KindThroughput
	if r.LoadFit = fitLoadResponse(fitted, saturates, unitFloor(s, params), tuned.KneeSlopeRatio); worsensDown(s) {
		r.SlopeBefore, r.SlopeAfter, r.expected = -r.SlopeBefore, -r.SlopeAfter, -r.expected
	}
	if r.FirstDegradedLoad != nil {
		r.bent = slices.Index(x.loads, *r.FirstDegradedLoad)
	}
	x.reach(r, held)
	lowest, highest := math.Inf(1), math.Inf(-1)
	for _, l := range r.Levels {
		lowest, highest = min(lowest, l.Value), max(highest, l.Value)
	}
	switch {
	case r.bound >= 0:
		r.Class = ResponseReachesBound
	case r.bent >= 0:
		r.Class = ResponseBends
	case highest-lowest <= max(unitFloor(s, params), params.RelativeFloor*max(math.Abs(lowest), math.Abs(highest))):
		r.Class = ResponseFlat
	default:
		r.Class = ResponseExpected
	}
	return r
}

// reach finds the load from which on a resource stayed at its limit, having
// not been at a lower one. One that was full at any load reached nothing. What
// it was on the way down says nothing of one that was not clear there: it may have
// been slow to recover. A load that only the way down judged so is passed over.
func (x loadAxis) reach(r *LoadResponse, held heldLevels) {
	r.pressed = true
	for i := len(x.groups) - 1; i >= 0; i-- {
		at := slices.IndexFunc(held.levels, func(e StateEvidence) bool { return e.group == x.groups[i] })
		switch {
		case at < 0 || held.levels[at].climbing == "" && held.levels[at].State != StateHeadroom:
		case held.levels[at].State == StateSaturated && held.levels[at].climbing == StateSaturated:
			r.bound, r.held = i, held.levels[at]
		default:
			r.pressed = false
			if r.bound >= 0 {
				load := x.loads[r.bound]
				r.BoundAtLoad, r.State = &load, r.held.ID
			}
			return
		}
	}
	r.pressed = r.bound >= 0
	r.bound, r.held = -1, StateEvidence{}
}

// bend is the anomaly of a series that bends: from the first degraded load on,
// by what its highest load is away from what those before predict.
func (x loadAxis) bend(s Series, r LoadResponse, levels []LoadLevel, params DetectParams) Anomaly {
	index := x.members[r.bent][0]
	onset, uncertainty := levels[index].Start, params.LevelSettle
	if index > 0 {
		uncertainty = max(0, onset.Sub(levels[index-1].End))
	}
	effect := r.Levels[len(r.Levels)-1].Value - r.expected
	direction := DirectionIncrease
	if effect < 0 {
		direction = DirectionDecrease
	}
	window := fmt.Sprintf("%s?from=%s&to=%s", s.Evidence.Locator, onset.UTC().Format(time.RFC3339Nano), x.end.UTC().Format(time.RFC3339Nano))
	highest := r.Levels[len(r.Levels)-1].Value
	return Anomaly{
		ReferenceMedian: &r.expected, ObservedMedian: &highest,
		ID: stableID("anomaly", s.ID, ScopeLevel, direction, onset.UTC().Format(time.RFC3339Nano)), Series: s.ID, Role: r.Role,
		Onset: onset.UTC(), End: latest(x.end, levels[index].End).UTC(), OnsetUncertainty: uncertainty, Scope: ScopeLevel, Direction: direction, Level: levels[index].Label(),
		Effect: effect, from: r.expected, Unit: s.Unit, PeakZ: math.Copysign(math.Sqrt(r.strength), effect), Baseline: BaselineRef{Qualification: BaselineSameRun},
		Evidence: []EvidenceRef{{ID: stableID("evidence", window), Kind: s.Evidence.Kind, Locator: window}},
	}
}

// list is what an assessment keeps of them: what ran out or bends first, by
// how clearly.
func (l loadResponses) list() ([]LoadResponse, []Limitation) {
	out := make([]LoadResponse, 0, len(l.bySeries))
	for _, r := range l.bySeries {
		out = append(out, *r)
	}
	classes := []string{ResponseReachesBound, ResponseBends, ResponseExpected, ResponseFlat}
	slices.SortFunc(out, func(a, b LoadResponse) int {
		return cmp.Or(cmp.Compare(slices.Index(classes, a.Class), slices.Index(classes, b.Class)), cmp.Compare(b.strength, a.strength), cmp.Compare(a.Series, b.Series))
	})
	if len(out) <= MaxLoadResponses {
		return out, nil
	}
	return out[:MaxLoadResponses], []Limitation{{Code: LimitationLoadResponseTruncated, Detail: fmt.Sprintf("kept %d of %d series fitted against the load: those that ran out or bend, then those that grew with it", MaxLoadResponses, len(out))}}
}

// capacities are the latencies of transactions and actions against the load.
func (l loadResponses) capacities(series []Series) []Capacity {
	out := []Capacity{}
	for _, s := range series {
		r := l.bySeries[s.ID]
		if r == nil || r.Role != RoleSymptom || r.Kind != signatures.KindLatency {
			continue
		}
		c := Capacity{Series: r.Series, LoadUnit: r.LoadUnit, Levels: make([]CapacityLevel, len(r.Levels)), Knee: r.LastGoodLoad, LoadFit: r.LoadFit}
		for i, level := range r.Levels {
			c.Levels[i] = CapacityLevel{Load: level.Load, P95Ms: level.Value}
		}
		out = append(out, c)
	}
	return out
}

// ReasonLoadMovesBoth says why a bend is at most medium evidence.
const ReasonLoadMovesBoth = "the load moved both, so nothing shows which came first"

// bentResource is a resource that ran out, or bends, where a symptom does.
type bentResource struct {
	*LoadResponse
	series    Series
	ranOut    bool
	before    int
	connected bool
	placed    bool
	// doubt is why it is weak evidence, "" when it is not.
	doubt string
}

func (b bentResource) state(entity string) signatures.State {
	out := signatures.State{ID: b.bend, Series: b.Series, Kind: b.Kind, Entity: entity, Connected: b.connected, Placed: b.placed}
	if b.ranOut {
		out = b.held.signature(out)
	}
	return out
}

func (b bentResource) text(symptom Anomaly, unit string) string {
	how, load := "bends at", b.FirstDegradedLoad
	if b.ranOut {
		how, load = "reached its limit at", b.BoundAtLoad
	}
	where := "where " + symptom.Series + " bends"
	if b.before > 0 {
		where = "one load before " + symptom.Series + " bends"
	}
	return fmt.Sprintf("%s %s %g %s, %s", b.Series, how, *load, unit, where)
}

// near finds the resources that ran out or bend at a symptom's first degraded
// load, or one before: what ran out first, then the nearest, and last what is
// doubted. Those connected to
// the symptom decide, when any was fitted. The levels say what they did
// otherwise.
func (l loadResponses) near(symptom Anomaly, byID map[string]Series, walker graphWalker, walk symptomWalk, named entities) ([]bentResource, signatures.Levels) {
	at := l.bySeries[symptom.Series].bent
	reached := walk.reach()
	apart := walk.apart(reached)
	var found []bentResource
	var full []string
	said := signatures.Levels{}
	for _, r := range l.resources {
		s := byID[r.Series]
		connected := walker.connected(seriesNodes(s), reached)
		if walk.excludes(s.ID, r.Kind, connected) {
			continue
		}
		b := bentResource{LoadResponse: r, series: s, connected: connected, placed: walker.placed(seriesNodes(s), reached)}
		within := func(place int) bool { b.before = at - place; return place >= 0 && (b.before == 0 || b.before == 1) }
		b.ranOut = within(r.bound)
		bends := b.ranOut || r.bend != "" && within(r.bent)
		if limit, _ := signatures.LimitOf(r.Kind); b.ranOut && limit.Usual {
			b.doubt = fmt.Sprintf("%s near its limit is common in healthy systems, whose caches and heaps fill what they are given", signatures.KindLabel(r.Kind))
		}
		if connected {
			said.Connected = true
			if loose, is := walker.looselyConnected(s, r.Kind, reached, apart); is && b.doubt == "" {
				b.doubt = loose
			}
			switch {
			case bends:
			case r.pressed:
				full = append(full, r.Series+" was at its limit at every load, so nothing says from which one on that mattered")
			case s.Semantics.Blended && canRunOut(r.Kind) && r.Class != ResponseReachesBound:
				full = append(full, r.apart()+", but it stands for several, one of which may have run out")
			default:
				said.Clear = append(said.Clear, r.apart())
			}
		}
		if bends {
			found = append(found, b)
		}
	}
	if said.Connected {
		found = slices.DeleteFunc(found, func(b bentResource) bool { return !b.connected })
	} else if len(found) == 0 {
		said.Unsettled = []string{"no resource connected to the symptom was measured at enough loads"}
	}
	slices.SortStableFunc(found, func(a, b bentResource) int {
		first := func(b bentResource) int {
			switch {
			case b.doubt != "":
				return 2
			case b.ranOut:
				return 0
			}
			return 1
		}
		return cmp.Or(cmp.Compare(first(a), first(b)), cmp.Compare(a.before, b.before), cmp.Compare(a.Series, b.Series))
	})
	for _, b := range found {
		said.Saturated = append(said.Saturated, b.state(named.of(b.series)))
	}
	if len(full) > 0 {
		// What may have run out, all along or unseen, is not cleared by what did not.
		said.Connected, said.Unsettled, said.Clear = false, someReasons(append(full, said.Clear...)), nil
	}
	said.Clear = someReasons(said.Clear)
	return found, said
}

// canRunOut reports whether a kind of evidence has a limit.
func canRunOut(kind string) bool {
	_, limited := signatures.LimitOf(kind)
	return limited
}

// apart says what a resource did that does not go with a symptom's bend.
func (r LoadResponse) apart() string {
	switch r.Class {
	case ResponseReachesBound:
		return fmt.Sprintf("%s reached its limit at %g %s, away from the bend", r.Series, *r.BoundAtLoad, r.LoadUnit)
	case ResponseBends:
		return fmt.Sprintf("%s bends at %g %s, away from the symptom's", r.Series, *r.FirstDegradedLoad, r.LoadUnit)
	case ResponseFlat:
		return r.Series + " stayed flat as the load grew"
	}
	return r.Series + " changed only as the load did"
}

// capacityHypothesis names the resources a symptom's bend goes with. The load
// is a cause of both, so it is never more than medium. shifted says the symptom
// also changed while its first degraded load was held.
func (l loadResponses) capacityHypothesis(r signatures.Result, symptom Anomaly, found []bentResource, shifted bool, walk symptomWalk, named entities) Hypothesis {
	h := newHypothesis(signatures.CapacityLimit, r, symptom.ID)
	h.Confidence = ConfidenceLow
	knee := l.bySeries[symptom.Series]
	h.ConfidenceReasons = append(h.ConfidenceReasons, fmt.Sprintf("%s bends between %g and %g %s", symptom.Series, *knee.LastGoodLoad, *knee.FirstDegradedLoad, knee.LoadUnit))
	var doubts []string
	for i, b := range found {
		if i == MaxCapacityResources {
			h.Limitations = append(h.Limitations, fmt.Sprintf("%d more resources ran out or bend there", len(found)-i))
			break
		}
		if b.doubt != "" {
			doubts = append(doubts, b.doubt)
		} else if b.connected && !shifted {
			h.Confidence = ConfidenceMedium
		}
		h.ConfidenceReasons = append(h.ConfidenceReasons, b.text(symptom, knee.LoadUnit))
		h.Nodes = append(h.Nodes, named.nodesOf(b.series)...)
		if b.ranOut {
			h.States, h.Supporting = append(h.States, b.held.ID), append(h.Supporting, b.held.Evidence...)
		} else {
			h.Chain = append(h.Chain, ChainStep{From: b.bend, To: symptom.ID, Relation: RelationLoadCoincident})
			h.Supporting = append(h.Supporting, b.evidence...)
		}
	}
	if found[0].connected {
		h.Path = walk.path(named.nodesOf(found[0].series))
		h.ConfidenceReasons = append(h.ConfidenceReasons, "the evidence is connected to the symptom through the run's graph")
	} else {
		h.ConfidenceReasons = append(h.ConfidenceReasons, ReasonNoGraphPath)
	}
	h.ConfidenceReasons = append(h.ConfidenceReasons, ReasonLoadMovesBoth)
	if shifted {
		doubts = append(doubts, symptom.Series+" also changed while that load was held, which the load does not explain")
	}
	if knee.Quality == KneeAdequate {
		doubts = append(doubts, "one load level decides where the bend is")
	}
	h.ConfidenceReasons = append(h.ConfidenceReasons, uniqueSorted(doubts)...)
	return h
}

// shiftedAt reports whether a symptom also changed for the worse while its
// first degraded load was held.
func (l loadResponses) shiftedAt(symptom Anomaly, of []Anomaly, levels []LoadLevel, groups [][]int) bool {
	group := l.axis.groups[l.bySeries[symptom.Series].bent]
	return slices.ContainsFunc(of, func(a Anomaly) bool {
		return a.Scope == ScopeTime && a.Direction == symptom.Direction && groupAt(levels, groups, a.Onset) == group
	})
}

// sortByOnset orders anomalies as detection does.
func sortByOnset(anomalies []Anomaly) {
	slices.SortStableFunc(anomalies, func(a, b Anomaly) int { return cmp.Or(a.Onset.Compare(b.Onset), strings.Compare(a.ID, b.ID)) })
}
