package rca

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// How a resource's level at one load is judged against its limit.
const (
	// StateMinShare is the part of a load's buckets that must be at the limit,
	// or have room, for the resource to have been so at that load.
	StateMinShare = 0.8
	// StateMinBuckets is the fewest buckets a load is judged by.
	StateMinBuckets = 5
	// StateLimitAge is how many buckets old a measured limit may be.
	StateLimitAge = 2
	// MaxStateEvidence are the levels an assessment lists.
	MaxStateEvidence = 200
)

// States of a resource at one load.
const (
	StateSaturated = "saturated"
	StateNear      = "near"
	StateHeadroom  = "headroom"
)

// BoundMeasured is the source of a limit that another series measures.
const BoundMeasured = "measured"

// Limitations of state evidence.
const (
	// LimitationStateBoundUnknown: resources whose limit is not known, so
	// neither is how near it they stayed.
	LimitationStateBoundUnknown = "state_bound_unknown"
	// LimitationStateEvidenceTruncated: more levels were judged than listed.
	LimitationStateEvidenceTruncated = "state_evidence_truncated"
)

// StateEvidence is how near its limit one series stayed at one load, over all
// of the run's levels of that load. It needs no change: a pool that was full
// from the first request on never has an onset.
type StateEvidence struct {
	ID     string `json:"id"`
	Series string `json:"series"`
	Kind   string `json:"kind"`
	// Level labels the load; Start and End are from its first level to its last.
	Level string    `json:"level"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Bound is the limit, its median when it varied, and BoundSource says
	// whether the metric declares it, an operator decided it or BoundSeries
	// measured it. For a measure of what is left it is the whole.
	Bound       float64 `json:"bound"`
	BoundSource string  `json:"bound_source"`
	BoundSeries string  `json:"bound_series,omitempty"`
	Polarity    string  `json:"polarity"`
	Unit        string  `json:"unit,omitempty"`
	// Median is of the values, and Utilization of the part of the limit in use
	// in each bucket; Headroom is the rest, never below 0.
	Median      float64 `json:"median"`
	Utilization float64 `json:"utilization"`
	Headroom    float64 `json:"headroom"`
	// SaturatedShare is the part of the Buckets that were at the limit.
	SaturatedShare float64 `json:"saturated_share"`
	Buckets        int     `json:"buckets"`
	State          string  `json:"state"`
	// Throughout says it was saturated at every load it was judged at.
	Throughout bool          `json:"throughout,omitempty"`
	Evidence   []EvidenceRef `json:"evidence"`

	// group is the load level group, and judged how much of its time the
	// buckets cover.
	group  int
	judged time.Duration
	// climbing is the State over the levels of the ramp up alone, "" when those
	// say nothing by themselves.
	climbing string
}

// heldLevels are the levels of one series, by load level group.
type heldLevels struct {
	levels []StateEvidence
	// noLimit says its limit is not known.
	noLimit bool
	// blended says the values stand for several things (Semantics.Blended).
	blended bool
}

// runStates are the levels of a run's resources, by series, and its symptoms
// without an onset, which they may explain.
type runStates struct {
	series   map[string]heldLevels
	symptoms []StateSymptom
	// load is how everything answered the load as it grew.
	load loadResponses
	// temporal compares causes with symptoms over the run.
	temporal *temporalJudge
	// attributions divide the symptoms' added time, by anomaly.
	attributions map[string]*Attribution
	// confidence says how probable a hypothesis is, nil when that is not known.
	confidence *ConfidenceModel
}

// judgeStates judges the level of every series that may be a cause and whose
// kind has a limit, at each load. It is linear in the points.
func judgeStates(series []Series, levels []LoadLevel, params DetectParams) map[string]heldLevels {
	groups := levelGroups(levels, params.LevelTolerance)
	axis, _ := axisOf(levels, params.LevelTolerance)
	limitSeries := map[[2]string][]Series{}
	for _, s := range series {
		if s.Measured != nil && s.Semantics.Metric != "" && s.Observation != ObservationCumulative {
			key := [2]string{s.Measured.Source, s.Semantics.Metric}
			limitSeries[key] = append(limitSeries[key], s)
		}
	}
	out := map[string]heldLevels{}
	var noLimit []Series
	known := map[string]bool{}
	for _, s := range series {
		kind := measures(s)
		limit, limited := signatures.LimitOf(kind)
		if !limited || s.role() != RoleCause || !deviceEvidence(s, kind) || s.Observation == ObservationCumulative || s.eventRule() != "" {
			continue
		}
		s = inOrder(s)
		use := s.utilization(limitSeries)
		if use == nil {
			if slices.ContainsFunc(s.Points, usable) {
				noLimit = append(noLimit, s)
			}
			continue
		}
		held := heldLevels{blended: s.Semantics.Blended}
		for g, spans := 0, segments(s, levels); g < len(groups); g++ {
			if e, ok := use.level(s, kind, limit, levels, spans, groups[g]); ok {
				e.group, e.climbing = g, e.State
				if i := slices.Index(axis.groups, g); i >= 0 && len(axis.members[i]) < len(groups[g]) {
					up, _ := use.level(s, kind, limit, levels, spans, axis.members[i])
					e.climbing = up.State
				}
				held.levels = append(held.levels, e)
			}
		}
		if len(held.levels) == 0 {
			continue
		}
		if !slices.ContainsFunc(held.levels, func(e StateEvidence) bool { return e.State != StateSaturated }) {
			for i := range held.levels {
				held.levels[i].Throughout = true
			}
		}
		out[s.ID] = held
		known[s.measuredThing()] = true
	}
	// What waits for a pool has no limit to know: that of its use says it.
	for _, s := range noLimit {
		if !known[s.measuredThing()] {
			out[s.ID] = heldLevels{noLimit: true}
		}
	}
	return out
}

// measuredThing names what a series is of, apart from what else is measured
// of it: its source, kind and labels, but for those of its parts, or itself
// when it does not say.
func (s Series) measuredThing() string {
	if s.Measured == nil {
		return s.ID
	}
	of := maps.Clone(s.Measured.Dimensions)
	maps.DeleteFunc(of, func(label, _ string) bool { return PartDimensions[label] })
	if len(of) == 0 {
		of = nil
	}
	body, _ := json.Marshal([]any{s.Measured.Source, measures(s), of, s.Nodes})
	return string(body)
}

// inOrder is a series with its points in time order and its bucket known, as
// detection reads it.
func inOrder(s Series) Series {
	s.Points = sortedPoints(s.Points)
	if s.Bucket <= 0 {
		s.Bucket = MedianStep(s.Points)
	}
	return s
}

// limitUse reads what part of its limit a series' values use.
type limitUse struct {
	source, series string
	// free says the values are what is left of the limit, down to floor.
	free         bool
	floor, whole float64
	// over are the measured limits, in time order, for one that may vary.
	over []SeriesPoint
	age  time.Duration
}

// utilization finds the limit of a series, or is nil when it is not known. A
// measure of what is left has its bound where nothing is; what it is left of
// is the whole of a share, or measured. Several series that may be the limit
// are none.
func (s Series) utilization(limits map[[2]string][]Series) *limitUse {
	bound := s.Semantics.Bound
	free := s.Semantics.Polarity == signatures.LowerIsWorse
	known := bound.Source != ""
	switch {
	case known && !free && bound.Value > 0:
		return &limitUse{source: bound.Source, whole: bound.Value}
	case known && free && shareOf(s.Unit) > bound.Value:
		if s.Semantics.Summed {
			return nil
		}
		return &limitUse{source: bound.Source, free: true, floor: bound.Value, whole: shareOf(s.Unit)}
	case s.Measured == nil || s.Semantics.LimitedBy == "" || free && !known:
		return nil
	}
	var found *Series
	for _, limit := range limits[[2]string{s.Measured.Source, s.Semantics.LimitedBy}] {
		if limit.Unit != s.Unit || !labelsWithin(limit.Measured.Dimensions, s.Measured.Dimensions) {
			continue
		}
		if found != nil {
			return nil
		}
		found = &limit
	}
	if found == nil {
		return nil
	}
	limit := inOrder(*found)
	points := slices.DeleteFunc(slices.Clone(limit.Points), func(p SeriesPoint) bool { return !usable(p) || !isLimit(p.Value, measures(s)) })
	if len(points) == 0 {
		return nil
	}
	return &limitUse{source: BoundMeasured, series: limit.ID, free: free, floor: bound.Value, over: points, age: StateLimitAge * max(limit.Bucket, s.Bucket)}
}

// isLimit reports whether a measured limit is one. None is written as zero or
// less, or as the largest number its type holds: an executor that may have
// 2147483647 threads, a container that may use 2^63 bytes. Which of the two
// follows from the kind it limits: a query's unit is optional, and one unit has
// several names.
func isLimit(value float64, kind string) bool {
	most := float64(math.MaxInt32)
	if kind == signatures.KindMemory {
		most = 1 << 60
	}
	return value > 0 && value < most
}

// shareOf is the whole a unit is a share of, 0 for one that is not a share.
func shareOf(unit string) float64 {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "%", "percent":
		return 100
	case "ratio", "1":
		return 1
	}
	return 0
}

// labelsWithin reports whether every label of one set is in the other.
func labelsWithin(some, all map[string]string) bool {
	for label, value := range some {
		if own, ok := all[label]; !ok || own != value {
			return false
		}
	}
	return true
}

// at is the limit at a time, false when it was not measured near it.
func (u *limitUse) at(at time.Time) (float64, bool) {
	if u.over == nil {
		return u.whole, true
	}
	i, found := slices.BinarySearchFunc(u.over, at, func(p SeriesPoint, at time.Time) int { return p.At.Compare(at) })
	if !found {
		// The last one before, else the first after: two reads of one poll
		// need not be of one moment.
		if i > 0 {
			i--
		} else if i == len(u.over) {
			return 0, false
		}
	}
	return u.over[i].Value, absDuration(at.Sub(u.over[i].At)) <= u.age
}

// level judges a series at the levels of one load, false when too few buckets
// say anything there.
func (u *limitUse) level(s Series, kind string, limit signatures.Limit, levels []LoadLevel, spans [][]SeriesPoint, group []int) (StateEvidence, bool) {
	var values, uses, bounds []float64
	var judged time.Duration
	saturated, used := 0, 0
	for _, i := range group {
		n := 0
		for _, p := range spans[i] {
			whole, known := u.at(p.At)
			if !known || whole <= u.floor || !usableForSeries(s, p) {
				continue
			}
			use := p.Value / whole
			if u.free {
				use = 1 - (p.Value-u.floor)/(whole-u.floor)
			}
			values, uses, bounds = append(values, p.Value), append(uses, use), append(bounds, whole)
			if use >= limit.Saturated {
				saturated++
			}
			if use > limit.Clear {
				used++
			}
			n++
		}
		if n > 0 {
			// A level seldom starts and ends with a bucket.
			judged += min(time.Duration(n+1)*s.BucketAt(levels[i].Start), levels[i].End.Sub(levels[i].Start))
		}
	}
	if len(uses) < StateMinBuckets {
		return StateEvidence{}, false
	}
	n := float64(len(uses))
	first, last := levels[group[0]], levels[group[len(group)-1]]
	e := StateEvidence{Series: s.ID, Kind: kind, Level: first.Label(), Start: first.Start, End: last.End, Unit: s.Unit,
		Bound: medianOf(bounds), BoundSource: u.source, BoundSeries: u.series, Polarity: cmp.Or(s.Semantics.Polarity, signatures.HigherIsWorse),
		Median: medianOf(values), Utilization: medianOf(uses), SaturatedShare: float64(saturated) / n, Buckets: len(uses), State: StateNear, judged: judged}
	e.Headroom = math.Max(0, 1-e.Utilization)
	switch {
	case e.SaturatedShare >= StateMinShare:
		e.State = StateSaturated
	case float64(used) <= (1-StateMinShare)*n+1e-9:
		e.State = StateHeadroom
	}
	window := fmt.Sprintf("%s?from=%s&to=%s", s.Evidence.Locator, e.Start.UTC().Format(time.RFC3339Nano), e.End.UTC().Format(time.RFC3339Nano))
	e.ID = stableID("state", s.ID, e.Level, e.Start.UTC().Format(time.RFC3339Nano))
	e.Evidence = []EvidenceRef{{ID: stableID("evidence", window), Kind: s.Evidence.Kind, Locator: window}}
	return e, true
}

// text says how near its limit the series stayed.
func (e StateEvidence) text() string {
	of := fmt.Sprintf("%s was at %.0f%% of its limit at %s", e.Series, e.Utilization*100, e.Level)
	if limit, _ := signatures.LimitOf(e.Kind); e.State == StateHeadroom && limit.Spare {
		return of + fmt.Sprintf(": it had %.0f%% headroom", e.Headroom*100)
	}
	return of
}

// blendedText says why the room of a value that stands for several is not each
// one's.
func (e StateEvidence) blendedText() string {
	return fmt.Sprintf("%s was at %.0f%% of its limit at %s, but it stands for several, one of which may have run out", e.Series, e.Utilization*100, e.Level)
}

// kindLevels gathers what a kind's series say of one symptom, apart for those
// connected to it.
type kindLevels struct{ connected, others signatures.Levels }

func (k *kindLevels) of(connected bool) *signatures.Levels {
	k.connected.Connected = true
	if connected {
		return &k.connected
	}
	return &k.others
}

// decide are the connected series' levels, when any is connected: what is
// constantly busy elsewhere is no more than a coincidence beside them.
func (k *kindLevels) decide() signatures.Levels {
	if len(k.connected.Saturated)+len(k.connected.Clear)+len(k.connected.Unsettled) > 0 {
		return k.connected
	}
	return k.others
}

// flat says what a series' level at one load adds to its not having changed.
func (h heldLevels) flat(into *signatures.Levels, group int, of signatures.State, noLimit *bool) {
	if h.noLimit {
		*noLimit = true
		return
	}
	i := slices.IndexFunc(h.levels, func(e StateEvidence) bool { return e.group == group })
	if i < 0 {
		return
	}
	switch e := h.levels[i]; e.State {
	case StateHeadroom:
		if h.blended {
			into.Unsettled = append(into.Unsettled, e.blendedText())
			return
		}
		into.Clear = append(into.Clear, e.text())
	case StateSaturated:
		into.Saturated = append(into.Saturated, e.signature(of))
		fallthrough
	default:
		into.Unsettled = append(into.Unsettled, e.text()+" before the change too")
	}
}

// signature is the level as a signature sees it, of what a series measures.
func (e StateEvidence) signature(of signatures.State) signatures.State {
	limit, _ := signatures.LimitOf(e.Kind)
	of.ID, of.Series, of.Kind, of.Excess = e.ID, e.Series, e.Kind, limit.Excess(e.Utilization)
	return of
}

// silence records on a kind that did not move what the levels of its series
// say: one near its limit is not flat for want of a part in it.
func silence(available *signatures.Availability, l signatures.Levels, noLimit bool) {
	available.NoLimit = noLimit
	switch {
	case len(l.Unsettled) > 0:
		available.Held = strings.Join(someReasons(l.Unsettled), "; ")
	case len(l.Clear) > 0 && !noLimit:
		available.Room = strings.Join(someReasons(l.Clear), "; ")
	}
}

// someReasons bounds the series one reason names.
func someReasons(reasons []string) []string {
	reasons = uniqueSorted(slices.Clone(reasons))
	if more := len(reasons) - maxNamedDependencies; more > 0 {
		reasons = append(reasons[:maxNamedDependencies:maxNamedDependencies], fmt.Sprintf("%d more like it", more))
	}
	return reasons
}

// groupAt is the load level group a time falls in, -1 for none.
func groupAt(levels []LoadLevel, groups [][]int, at time.Time) int {
	return slices.IndexFunc(groups, func(group []int) bool {
		return slices.ContainsFunc(group, func(i int) bool { return !at.Before(levels[i].Start) && at.Before(levels[i].End) })
	})
}

// steadySymptom is a breach without an onset as a signature explains it: the
// loads it held at, and what makes the evidence for it weak.
type steadySymptom struct {
	Anomaly
	kind string
	// at are the load level groups it held at, and better those where what it
	// is about was better.
	at, better map[int]bool
	doubt      string
}

// steady reads a breached target without an onset as a symptom to explain:
// the latency, errors or throughput of a transaction or action. One that
// depended on the load held at the loads past its limit or, where the series
// does not tell those, nearer its worst than its best; throughput that was too
// low held where more load gave no more of it (heldBack).
func (s StateSymptom) steady(series map[string]Series, levels []LoadLevel, groups [][]int, params DetectParams) (steadySymptom, bool) {
	of, ok := series[s.Target.SeriesID]
	if !ok || len(levels) == 0 {
		return steadySymptom{}, false
	}
	worsens := s.Target.Worsens()
	if role := of.role(); role != RoleSymptom && role != RoleDetail || !strings.HasPrefix(of.ID, NodeTransaction+"/") && !strings.HasPrefix(of.ID, NodeAction+"/") {
		return steadySymptom{}, false
	}
	asSymptom := of
	asSymptom.Role = RoleSymptom
	kind := symptomKind(Anomaly{Direction: worsens}, asSymptom)
	if kind == "" {
		return steadySymptom{}, false
	}
	out := steadySymptom{kind: kind, at: map[int]bool{}, better: map[int]bool{}, Anomaly: Anomaly{
		ID: s.Target.ID, Series: of.ID, Role: RoleSymptom, Onset: levels[0].Start, End: levels[len(levels)-1].End, Scope: ScopeTime, Direction: worsens, Unit: of.Unit, Targets: []Target{s.Target}}}
	for g := range groups {
		out.at[g] = true
	}
	switch s.State {
	case StateNotJudged:
		out.doubt = "whether the symptom was there throughout or began during the run is not known"
	case StateLoadDependent:
		for _, measured := range s.Target.measuredBy() {
			of := series[measured.ID]
			if limitedByLoad(of, measured.Worsens) {
				at, better := heldBack(of, levels, groups, params)
				if len(at) == 0 {
					continue
				}
				out.at, out.better = at, better
				break
			}
			usual := usualByLoad(of, levels, groups, params)
			if past := s.Target.past(of, usual); len(past) > 0 {
				for g := range usual {
					out.at[g], out.better[g] = past[g], !past[g]
				}
				break
			}
			if !apartByLoad(of, measured.Worsens, usual, params) {
				continue
			}
			lowest, highest := spread(usual)
			for g, value := range usual {
				if worse := value > (lowest+highest)/2; worse != (measured.Worsens != DirectionDecrease) {
					out.at[g], out.better[g] = false, true
				}
			}
			break
		}
	}
	return out, true
}

// levelsFor is what a series' level says of a symptom that held at some loads:
// it must have been at its limit at all of them to explain it, and have had
// room at all of them to be ruled out.
func (h heldLevels) levelsFor(symptom steadySymptom, of signatures.State, levels []LoadLevel, groups [][]int, into *signatures.Levels, weak map[string]string, s Series) {
	if h.noLimit {
		into.Unsettled = append(into.Unsettled, "the limit of "+s.ID+" is not known, so neither is how near it that stayed")
		return
	}
	var steady, judged time.Duration
	for g, group := range groups {
		if symptom.at[g] {
			for _, i := range group {
				steady += levels[i].End.Sub(levels[i].Start)
			}
		}
	}
	states := map[string]int{}
	var most StateEvidence
	elsewhere := false
	for _, e := range h.levels {
		elsewhere = elsewhere || symptom.better[e.group] && e.State == StateSaturated
		if !symptom.at[e.group] {
			continue
		}
		judged += e.judged
		if states[e.State]++; most.ID == "" || e.Utilization > most.Utilization {
			most = e
		}
	}
	whole := float64(judged) >= FlatMinJudged*float64(steady)
	switch {
	case len(states) == 0:
		into.Unsettled = append(into.Unsettled, s.ID+" had too few values at the loads of the symptom to judge")
	case len(states) == 1 && states[StateSaturated] > 0:
		limit, _ := signatures.LimitOf(most.Kind)
		switch {
		case symptom.doubt != "":
			weak[most.ID] = symptom.doubt
		case !whole:
			weak[most.ID] = fmt.Sprintf("%s was measured for only %.0f%% of the symptom's steady time", s.ID, 100*float64(judged)/float64(steady))
		case elsewhere:
			weak[most.ID] = s.ID + " was at its limit at the loads without the symptom too"
		case limit.Usual:
			weak[most.ID] = fmt.Sprintf("%s near its limit is common in healthy systems, whose caches and heaps fill what they are given", signatures.KindLabel(most.Kind))
		}
		into.Saturated = append(into.Saturated, most.signature(of))
	case len(states) == 1 && states[StateHeadroom] > 0 && h.blended:
		into.Unsettled = append(into.Unsettled, most.blendedText())
	case len(states) == 1 && states[StateHeadroom] > 0 && whole:
		into.Clear = append(into.Clear, most.text())
	default:
		into.Unsettled = append(into.Unsettled, most.text()+", and neither at its limit nor clear of it through all of the symptom")
	}
}

// boundStates lists the levels an assessment keeps: those a hypothesis rests
// on, then the nearest their limit.
func boundStates(held map[string]heldLevels, hypotheses []Hypothesis) ([]StateEvidence, []Limitation) {
	cited := map[string]bool{}
	for _, h := range hypotheses {
		for _, id := range h.States {
			cited[id] = true
		}
	}
	var out []StateEvidence
	for _, id := range slices.Sorted(maps.Keys(held)) {
		out = append(out, held[id].levels...)
	}
	rank := func(e StateEvidence) int {
		if cited[e.ID] {
			return 0
		}
		return 1 + slices.Index([]string{StateSaturated, StateNear, StateHeadroom}, e.State)
	}
	slices.SortStableFunc(out, func(a, b StateEvidence) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.Utilization, a.Utilization), cmp.Compare(a.Series, b.Series), a.Start.Compare(b.Start))
	})
	if len(out) <= MaxStateEvidence {
		return out, nil
	}
	return out[:MaxStateEvidence], []Limitation{{Code: LimitationStateEvidenceTruncated, Detail: fmt.Sprintf("kept %d of %d levels of resources with a limit: those a hypothesis rests on, then the nearest their limit", MaxStateEvidence, len(out))}}
}

// unknownLimits says which monitored resources have no known limit.
func unknownLimits(held map[string]heldLevels) (Limitation, bool) {
	var names []string
	for _, id := range slices.Sorted(maps.Keys(held)) {
		if held[id].noLimit {
			names = append(names, id)
		}
	}
	if len(names) == 0 {
		return Limitation{}, false
	}
	return Limitation{Code: LimitationStateBoundUnknown, Detail: fmt.Sprintf("the limit of %d monitored series is not known, so neither is how near it they stayed: %s; a metric decision that gives the limit settles it", len(names), nameSome(names))}, true
}

// stateHypothesis is the explanation of a symptom that was there throughout,
// by what stayed at its limit. Nothing shows an order, so it is never more
// than medium.
func stateHypothesis(sig signatures.Signature, r signatures.Result, symptom steadySymptom, held map[string]StateEvidence, nodes map[string][]string, weak map[string]string) Hypothesis {
	h := newHypothesis(sig, r, symptom.ID)
	h.Confidence = ConfidenceLow
	connected := false
	var doubts []string
	for _, state := range r.States {
		h.States = append(h.States, state.ID)
		h.Supporting = append(h.Supporting, held[state.ID].Evidence...)
		h.Nodes = append(h.Nodes, nodes[state.ID]...)
		connected = connected || state.Connected
		if doubt := weak[state.ID]; doubt != "" {
			doubts = append(doubts, doubt)
		} else if state.Connected {
			h.Confidence = ConfidenceMedium
		}
	}
	if connected {
		h.ConfidenceReasons = append(h.ConfidenceReasons, "the evidence is connected to the symptom through the run's graph")
	} else {
		h.ConfidenceReasons = append(h.ConfidenceReasons, ReasonNoGraphPath)
	}
	h.ConfidenceReasons = slices.Concat(h.ConfidenceReasons, []string{ReasonStateOnly}, uniqueSorted(doubts))
	return h
}

// ReasonStateOnly says why a state alone is at most medium evidence.
const ReasonStateOnly = "the symptom has no onset and neither has this evidence, so nothing shows which came first"
