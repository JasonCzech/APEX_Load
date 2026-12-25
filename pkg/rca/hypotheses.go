package rca

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Hypothesis parameters.
const (
	// LeadMargin is how long before a symptom's onset a cause may begin.
	LeadMargin = 5 * time.Minute
	// MaxGraphHops bounds the walk from a symptom through the run's graph.
	MaxGraphHops = 8
	// MaxHypotheses bounds the ranked list; the best ranked are kept.
	MaxHypotheses = 100
	// FlatMinJudged is the share of the symptom's window a series must have
	// been judged through before its silence counts.
	FlatMinJudged = 0.9
	// FlatLookback is how long before a symptom's onset an indicator that
	// had already moved is not called flat.
	FlatLookback = 15 * time.Minute
)

// Bounds on the per-dependency series a run's own requests give.
const (
	// MaxDependencyCandidates are the dependencies measured, and
	// MaxDependencies the busiest of them whose series are judged.
	MaxDependencyCandidates = 256
	MaxDependencies         = 64
	// DependencyMinRequests is the fewest requests a bucket needs for a
	// dependency's percentiles and error rate; fewer is a gap.
	DependencyMinRequests = 5
	// RatePoolRequests is how many requests a bucket of a rate or a mean
	// should hold where windows can be widened: with fewer, one request
	// moves it by more than the changes worth finding. Pooling never takes
	// more than RatePoolBaselineShare of a load level for its baseline.
	RatePoolRequests      = 20
	RatePoolBaselineShare = 1.0 / 3
	// MaxRowSeriesPoints bounds what all the series of a run's dependencies
	// hold together, and MaxRowDetailPoints those each other family read from
	// its rows or its generators' samples does; with more series each has
	// fewer, wider buckets. All families of a run and its baseline together
	// stay within half of the analysis's heap budget.
	MaxRowSeriesPoints = 1 << 20
	MaxRowDetailPoints = 1 << 18
	// A series whose intervals hold too few requests is measured on wider
	// ones, for each load level by itself: up to MaxRowWindow, while the
	// level still holds a baseline and a confirmed onset, until
	// RowWindowMinShare of those with any request hold enough.
	MaxRowWindow      = time.Minute
	RowWindowMinShare = 0.9
	// RowWindowRoom is how many windows more than confirm an onset a level
	// must hold.
	RowWindowRoom = 2
)

// Confidence levels.
const (
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceLow    = "low"
)

// Chain relations between a cause's onset and its symptom's.
const (
	RelationPrecedes  = signatures.Precedes
	RelationUnordered = signatures.Unordered
	// RelationPrecedesByLag: the onsets are unordered, and through the run the
	// symptom's changes follow the cause's.
	RelationPrecedesByLag  = "precedes_by_lag"
	RelationLoadCoincident = "load_coincident"
	// RelationSameRequests: the two are measured on the same requests, so which
	// of them seems to begin first says nothing.
	RelationSameRequests = "same_requests"
)

// Hypothesis limitations.
const (
	LimitationValidityCapsConfidence = "validity_caps_confidence"
	LimitationNoSymptoms             = "no_symptoms"
	LimitationHypothesesTruncated    = "hypotheses_truncated"
	LimitationSignaturesUnmeasured   = "signatures_unmeasured"
)

// betterDeviceBurst reports whether burst a is better evidence for the
// symptom than b: one not following the symptom beats one that does, then
// one that does not recur, then the stronger, then the earlier.
func betterDeviceBurst(a, b, symptom Anomaly) bool {
	aFollows, bFollows := onsetOrder(a, symptom) == signatures.Follows, onsetOrder(b, symptom) == signatures.Follows
	switch {
	case aFollows != bFollows:
		return !aFollows
	case a.Recurring != b.Recurring:
		return b.Recurring
	case math.Abs(a.PeakZ) != math.Abs(b.PeakZ):
		return math.Abs(a.PeakZ) > math.Abs(b.PeakZ)
	}
	return a.Onset.Before(b.Onset)
}

// deviceEvidence reports whether a series may stand as evidence of its kind:
// an app crash is evidence only on a device's own series (SeriesDevice),
// never on a backend counter the classifier calls a crash, and a depth only on
// a queue (queueEvidence).
func deviceEvidence(s Series, evidence string) bool {
	return (evidence != signatures.KindAppCrash || s.Kind == SeriesDevice) && queueEvidence(s, evidence)
}

// measures is the evidence kind a series measures.
func measures(s Series) string {
	if s.Measures != "" {
		return s.Measures
	}
	switch s.Kind {
	case SeriesLatency:
		return signatures.KindLatency
	case SeriesErrorRate:
		return signatures.KindErrors
	case SeriesThroughput:
		return signatures.KindThroughput
	}
	return ""
}

// seriesNodes is the graph nodes a series measures; a transaction, action or
// dependency series defaults to its own node.
func seriesNodes(s Series) []string {
	if len(s.Nodes) > 0 {
		return s.Nodes
	}
	parts := strings.SplitN(s.ID, "/", 2)
	if len(parts) != 2 {
		return nil
	}
	name := parts[1]
	if i := strings.LastIndex(name, "/"); i > 0 {
		name = name[:i]
	}
	switch parts[0] {
	case NodeTransaction:
		return []string{TransactionNodeID(name)}
	case NodeAction:
		return []string{ActionNodeID(name)}
	case NodeDependency:
		return []string{DependencyNodeID(name)}
	case SeriesDevice:
		return []string{DeviceNodeID(name)}
	}
	return nil
}

// symptomKind is the symptom an anomaly on a transaction or action series
// is: rising latency, TTFT, TPOT or errors, or falling throughput; "" otherwise.
func symptomKind(a Anomaly, s Series) string {
	if s.role() != RoleSymptom {
		return ""
	}
	switch kind := measures(s); {
	case kind == signatures.KindLatency && a.Direction == DirectionIncrease,
		kind == signatures.KindTTFT && a.Direction == DirectionIncrease,
		kind == signatures.KindTPOT && a.Direction == DirectionIncrease,
		kind == signatures.KindErrors && a.Direction == DirectionIncrease,
		kind == signatures.KindThroughput && a.Direction == DirectionDecrease:
		return kind
	}
	return ""
}

// graphWalker walks the graph's used edges: calls, runs_on and maps_to forward;
// contains forward, and back between provider nodes so an entity reaches its
// instances and parents; shares_infrastructure both ways so co-located
// entities meet, except back from a cluster node to the pods whose labels
// placed them there: with a few replicas each, every workload would reach
// every other. measured_by leads forward to a source and ends there, for
// monitors is not walked.
type graphWalker struct {
	graph Graph
	next  map[string][]string
	// generators is how many load generators drove the run.
	generators int
	// broad are the bound sources that cover many workloads or hosts.
	broad map[string]int
	// shared are the nodes that stand for more than one thing of their name.
	shared map[string]bool
}

func newGraphWalker(g Graph) graphWalker {
	walk := g.walkable()
	kinds := walk.kinds
	provider := func(id string) bool {
		return kinds[id] == NodeProviderEntity || kinds[id] == NodeInfrastructure
	}
	next := map[string][]string{}
	generators := 0
	for id, kind := range kinds {
		if kind == NodeGenerator && id != GeneratorsNodeID {
			generators++
		}
	}
	for _, e := range walk.edges {
		if !e.Used {
			continue
		}
		switch e.Kind {
		case EdgeCalls, EdgeRunsOn, EdgeMapsTo, EdgeMeasuredBy:
			next[e.From] = append(next[e.From], e.To)
		case EdgeContains:
			next[e.From] = append(next[e.From], e.To)
			if provider(e.From) && provider(e.To) {
				next[e.To] = append(next[e.To], e.From)
			}
		case EdgeSharesInfrastructure:
			next[e.From] = append(next[e.From], e.To)
			if !strings.HasPrefix(e.To, InfraNode+":") {
				next[e.To] = append(next[e.To], e.From)
			}
		}
	}
	return graphWalker{graph: g, next: next, generators: generators, broad: walk.broad, shared: walk.shared}
}

// reach returns the nodes within MaxGraphHops of the start nodes.
func (w graphWalker) reach(start []string) map[string]bool {
	return w.reachBy(start, func(id string) []string { return w.next[id] })
}

func (w graphWalker) reachBy(start []string, next func(string) []string) map[string]bool {
	reached := map[string]bool{}
	frontier := []string{}
	for _, id := range start {
		if id = w.graph.Resolve(id); !reached[id] {
			reached[id] = true
			frontier = append(frontier, id)
		}
	}
	for hop := 0; hop < MaxGraphHops && len(frontier) > 0; hop++ {
		var following []string
		for _, id := range frontier {
			for _, to := range next(id) {
				if !reached[to] {
					reached[to] = true
					following = append(following, to)
				}
			}
		}
		frontier = following
	}
	return reached
}

// pathBy is the shortest way from the start nodes to one of the targets, both
// ends included, or nil when none is within MaxGraphHops.
func (w graphWalker) pathBy(start, targets []string, next func(string) []string) []string {
	wanted := map[string]bool{}
	for _, id := range targets {
		wanted[w.graph.Resolve(id)] = true
	}
	parent := map[string]string{}
	var frontier []string
	for _, id := range start {
		id = w.graph.Resolve(id)
		if _, seen := parent[id]; !seen {
			parent[id] = ""
			frontier = append(frontier, id)
		}
	}
	for hop := 0; hop <= MaxGraphHops && len(frontier) > 0; hop++ {
		var following []string
		for _, id := range frontier {
			if wanted[id] {
				out := []string{id}
				for at := parent[id]; at != ""; at = parent[at] {
					out = append(out, at)
				}
				slices.Reverse(out)
				return out
			}
			for _, to := range next(id) {
				if _, seen := parent[to]; !seen {
					parent[to] = id
					following = append(following, to)
				}
			}
		}
		frontier = following
	}
	return nil
}

// callEvidence reports whether evidence is of one dependency as the run's own
// requests found it, so it explains only what calls that dependency.
// Connection timing is not: a slow resolver or network path is shared.
func callEvidence(series, evidence string) bool {
	if !strings.HasPrefix(series, NodeDependency+"/") {
		return false
	}
	switch evidence {
	case signatures.KindDownstreamLatency, signatures.KindDownstreamErrors, signatures.KindPayloadSize, signatures.KindRetries, signatures.KindRateLimit,
		signatures.KindConsumerLag, signatures.KindQueueDepth, signatures.KindDeadLetters:
		return true
	}
	return false
}

// ownRequests reports whether a series is what the run's own requests to a
// dependency measured, given what it measures. A symptom of a transaction or an
// action that made them is measured on them too. What a queue holds, and what a
// provider says of a dependency, are measured apart.
func ownRequests(s Series, evidence string) bool {
	if !strings.HasPrefix(s.ID, NodeDependency+"/") || s.Kind == SeriesBroker || s.eventRule() != "" {
		return false
	}
	switch evidence {
	case signatures.KindDownstreamLatency, signatures.KindDownstreamErrors, signatures.KindDNS, signatures.KindConnect, signatures.KindTLS,
		signatures.KindPayloadSize, signatures.KindRetries, signatures.KindRateLimit:
		return true
	}
	return false
}

// overBefore reports whether a cause's change had ended before a symptom began, by
// more than both onsets' uncertainty.
func overBefore(cause, symptom Anomaly) bool {
	return !cause.End.Add(cause.OnsetUncertainty + symptom.OnsetUncertainty).After(symptom.Onset)
}

// callLag is how long after a call the result of the transaction that made it may be
// counted.
type callLag struct {
	// longest is how long the transactions took, with their pauses: the p95 as the
	// symptom began, or before if that was longer. known says anything measured it,
	// and paused that the pauses are in it.
	longest       time.Duration
	known, paused bool
}

// callLagOf is the lag of a symptom's own calls. A result is counted when it
// completes, after the rest of the transaction's steps and pauses.
func callLagOf(symptom Anomaly, series map[string]Series, confirm int) callLag {
	s := series[symptom.Series]
	if s.CountedAtStart {
		return callLag{known: true, paused: true}
	}
	timed := s
	if i := strings.LastIndex(s.ID, "/"); i >= 0 {
		timed = series[s.ID[:i]+"/p95_ms"]
	}
	if timed.Kind != SeriesLatency || timed.Unit != "ms" {
		return callLag{}
	}
	var usual []float64
	longest, began := 0.0, 0
	for _, p := range timed.Points {
		if !usable(p) {
			continue
		}
		if p.At.Before(symptom.Onset) {
			usual = append(usual, p.Value)
		} else if began < confirm {
			began, longest = began+1, math.Max(longest, p.Value)
		}
	}
	if len(usual) == 0 && began == 0 {
		return callLag{}
	}
	sort.Float64s(usual)
	longest = math.Max(longest, medianSorted(usual))
	return callLag{longest: time.Duration(longest*float64(time.Millisecond)) + timed.Pauses, known: true, paused: timed.PausesKnown}
}

// holds reports whether the symptom's requests may hold a change that was over
// before it began: a transaction can complete that long after its call.
func (l callLag) holds(cause, symptom Anomaly) bool {
	return l.known && !cause.End.Add(l.longest+cause.OnsetUncertainty+symptom.OnsetUncertainty).Before(symptom.Onset)
}

// stepsApart reports whether most calls the symptom's transactions made of a
// dependency as they show in its windows may be from after its change: then how
// these calls changed over those windows does not say what it added. It does where
// most of the symptom is from after any call that it changed could complete.
func (l callLag) stepsApart(cause, symptom Anomaly) bool {
	return l.known && cause.End.Sub(symptom.Onset) < l.longest && cause.End.Before(symptom.End) &&
		2*symptom.End.Sub(l.reach(cause, symptom)) <= symptom.End.Sub(symptom.Onset)
}

// reach is until when the symptom's transactions may complete that a cause's change
// is in.
func (l callLag) reach(cause, symptom Anomaly) time.Time {
	return cause.End.Add(l.longest + cause.OnsetUncertainty + symptom.OnsetUncertainty)
}

// outlived says why a cause's change is not shown to be most of the symptom's, or "":
// the symptom went on for longer after it than its transactions take. later are the
// changes of the cause's series in time order. What it became, or came back as before
// then, is still it, unless it was far less. Noise can put the end of a change off by
// some buckets: slack is how much of that is let pass, up to a quarter of the symptom.
func (l callLag) outlived(cause, symptom Anomaly, later []Anomaly, slack time.Duration) string {
	last, reach := cause, l.reach(cause, symptom)
	for _, e := range later {
		if e.Scope == cause.Scope && e.Direction == cause.Direction && e.End.After(last.End) && !e.Onset.After(reach) && math.Abs(e.Effect) >= DependencyMostShare*math.Abs(cause.Effect) {
			last, reach = e, l.reach(e, symptom)
		}
	}
	if symptom.End.Sub(reach) <= min(slack, symptom.End.Sub(symptom.Onset)/4) {
		return ""
	}
	was := " was back to usual "
	if !last.Recovered {
		was = " was last seen to be changed "
	}
	reason := cause.Series + was + symptom.End.Sub(last.End).Round(time.Second).String() + " before the symptom was over"
	switch {
	case !l.known:
		reason += ", and how long the symptom's transactions take is not known"
	case !l.paused:
		reason += fmt.Sprintf(", longer than those transactions took (p95 %s without pauses, whose length is not known)", l.longest.Round(time.Millisecond))
	default:
		reason += fmt.Sprintf(", longer than those transactions took (p95 %s)", l.longest.Round(time.Millisecond))
	}
	return reason + ", so most of the change is not shown to be in those requests"
}

// ended says why a change that the symptom's requests do not hold is no evidence,
// and whether it is evidence against its cause.
func (l callLag) ended(cause, symptom Anomaly) (reason string, against bool) {
	switch {
	case !cause.Recovered:
		// What ended with its load level, or in a gap, was not seen to go back.
		return cause.Series + ReasonNotSeenAtOnset, false
	case !l.known:
		return cause.Series + ReasonOverBefore + ", and how long the symptom's transactions take is not known, so nothing shows the change to be in them", false
	}
	reason = fmt.Sprintf("%s%s by %s, longer than those transactions took (p95 %s", cause.Series, ReasonOverBefore, symptom.Onset.Sub(cause.End).Round(time.Second), l.longest.Round(time.Millisecond))
	if !l.paused {
		return reason + " without pauses, whose length is not known), so nothing shows the change to be in them", false
	}
	return reason + "), so the change is not shown to be in them", true
}

// sharedOrder is onsetOrder for a cause measured on the symptom's own requests.
// Their series put those on different windows and in different numbers, so which
// seems to begin first is chance. A dependency that changed only once the symptom
// was under way is still not where that began. One that was back by then may be, for
// as long as a transaction takes after its call (callLag).
func sharedOrder(cause, symptom Anomaly) string {
	if order := onsetOrder(cause, symptom); order != signatures.Precedes {
		return order
	}
	return signatures.Unordered
}

// beside looks at the dependencies the symptom calls besides those of nodes, by
// their series of one evidence kind. steady names one that was judged throughout
// and had not changed when the symptom began, changed those that had risen by
// enough to matter to it, and unseen those of which nothing judged says either.
func (w symptomWalk) beside(symptom Anomaly, nodes []string, kind, evidence string, series []Series, changes map[string][]Anomaly, unjudged func(Series) bool) (steady string, changed, unseen []string) {
	seen := map[string]bool{}
	comparable := kind == signatures.KindLatency && evidence == signatures.KindDownstreamLatency || kind == signatures.KindErrors && evidence == signatures.KindDownstreamErrors
	for _, s := range series {
		if !ownRequests(s, evidence) || measures(s) != evidence || s.role() != RoleCause {
			continue
		}
		of := seriesNodes(s)
		if len(of) == 0 || !slices.Contains(w.dependencies, of[0]) || slices.Contains(nodes, of[0]) {
			continue
		}
		moved, rose := false, false
		for _, a := range changes[s.ID] {
			if a.Scope != symptom.Scope || !a.End.After(symptom.Onset.Add(-FlatLookback)) || onsetOrder(a, symptom) == signatures.Follows {
				continue
			}
			moved = true
			rose = rose || observed(a, s) == DirectionIncrease && (!comparable || a.Effect >= DependencyMinShare*symptom.Effect)
		}
		name := strings.TrimPrefix(of[0], NodeDependency+":")
		seen[of[0]] = seen[of[0]] || moved || !unjudged(s)
		switch {
		case rose:
			changed = append(changed, name)
		case !moved && steady == "" && !unjudged(s):
			steady = name
		}
	}
	for _, name := range w.unmeasured(seen) {
		if !slices.Contains(nodes, DependencyNodeID(name)) {
			unseen = append(unseen, name)
		}
	}
	if w.placementUnknown() {
		unseen = append(unseen, "dependencies whose calls were not placed in a transaction")
	}
	return steady, uniqueSorted(changed), unseen
}

// connected reports whether any of a series' nodes, through the graph's
// aliases, was reached.
func (w graphWalker) connected(nodes []string, reached map[string]bool) bool {
	for _, n := range nodes {
		if reached[w.graph.Resolve(n)] {
			return true
		}
	}
	return false
}

// entities names what each series measures, for grouping replicas: its
// graph node, rolled up to the node that contains it when that is a provider
// entity or infrastructure; a series on no node but its monitor source is named
// by its ID without the last segment (the source and metric of a provider
// series).
type entities struct {
	graph  Graph
	parent map[string]string
	// mapped are the provider entities a dependency is known to be.
	mapped map[string][]string
	// known are the graph's nodes.
	known map[string]bool
}

func newEntities(g Graph) entities {
	walk := g.walkable()
	kinds := walk.kinds
	parent, mapped := map[string]string{}, map[string][]string{}
	for _, e := range walk.edges {
		if e.Used && e.Kind == EdgeMapsTo {
			from := g.Resolve(e.From)
			mapped[from] = append(mapped[from], g.Resolve(e.To))
		}
		if !e.Used || e.Kind != EdgeContains || (kinds[e.From] != NodeProviderEntity && kinds[e.From] != NodeInfrastructure) {
			continue
		}
		child, from := g.Resolve(e.To), g.Resolve(e.From)
		if current, has := parent[child]; child != from && (!has || from < current) {
			parent[child] = from
		}
	}
	known := make(map[string]bool, len(kinds))
	for id := range kinds {
		known[id] = true
	}
	return entities{graph: g, parent: parent, mapped: mapped, known: known}
}

func (e entities) of(s Series) string {
	var names []string
	for _, n := range seriesNodes(s) {
		if n = e.graph.Resolve(n); isSourceNode(n) {
			continue
		}
		if up, has := e.parent[n]; has {
			n = up
		}
		names = append(names, n)
	}
	if len(names) > 0 {
		sort.Strings(names)
		return names[0]
	}
	if i := strings.LastIndex(s.ID, "/"); i > 0 {
		return s.ID[:i]
	}
	return s.ID
}

// nodesOf are the graph nodes a hypothesis on a series names: its first, and the
// others but for infrastructure the graph does not hold.
func (e entities) nodesOf(s Series) []string {
	var out []string
	for _, n := range seriesNodes(s) {
		if n = e.graph.Resolve(n); len(out) == 0 || e.known[n] || !observedInfrastructure(n) {
			out = append(out, n)
		}
	}
	return out
}

// movement is how one series moved around a symptom: within the look-back
// and the symptom, inside the load level group the symptom began in, so
// anomalies against another load's baseline are not read.
func movement(anomalies []Anomaly, s Series, symptom Anomaly, windowStart time.Time, group []LoadLevel) signatures.Availability {
	var state signatures.Availability
	from := symptom.Onset.Add(-FlatLookback)
	for _, a := range anomalies {
		if a.Scope != symptom.Scope || !a.End.After(from) || a.Onset.After(symptom.End) {
			continue
		}
		if len(group) > 0 && !slices.ContainsFunc(group, func(l LoadLevel) bool { return a.End.After(l.Start) && a.Onset.Before(l.End) }) {
			continue
		}
		var lead time.Duration
		if a.Onset.Before(windowStart) {
			lead = symptom.Onset.Sub(a.Onset)
		}
		if observed(a, s) == DirectionDecrease {
			state.Down, state.EarlierDown = true, max(state.EarlierDown, lead)
		} else {
			state.Up, state.EarlierUp = true, max(state.EarlierUp, lead)
		}
	}
	return state
}

// levelGroupAt returns the levels of the load level group a time falls in,
// none when it falls in no level.
func levelGroupAt(levels []LoadLevel, groups [][]int, at time.Time) []LoadLevel {
	var out []LoadLevel
	for _, indexes := range groups {
		for _, i := range indexes {
			if !at.Before(levels[i].Start) && at.Before(levels[i].End) {
				for _, j := range indexes {
					out = append(out, levels[j])
				}
			}
		}
	}
	return out
}

// addMovement folds one series' movement into a kind's: any movement counts,
// and the kind is judged only when every series was. Counted
// holds for series of one thing; onlyCounted tells it of several.
func addMovement(into *signatures.Availability, state signatures.Availability) {
	// One series that times what the others only count is enough.
	into.Counted = state.Counted && (into.Counted || !into.Any)
	into.Any = true
	into.Unjudged = into.Unjudged || state.Unjudged
	into.Up, into.Down = into.Up || state.Up, into.Down || state.Down
	into.EarlierUp, into.EarlierDown = max(into.EarlierUp, state.EarlierUp), max(into.EarlierDown, state.EarlierDown)
}

// observed is the direction a change is in as evidence: a measure of what is
// left worsens as it falls, so its fall reads as a rise. The anomaly keeps
// its raw direction.
func observed(a Anomaly, s Series) string {
	if s.Semantics.Polarity != signatures.LowerIsWorse {
		return a.Direction
	}
	if a.Direction == DirectionDecrease {
		return DirectionIncrease
	}
	return DirectionDecrease
}

// growth is how many times its baseline value a change went to, 0 when that
// was nothing.
func (a Anomaly) growth() float64 {
	if a.from <= 0 {
		return 0
	}
	return (a.from + a.Effect) / a.from
}

// onsetOrder orders an observation's onset against a symptom's: a precedes
// b only when b began later by more than both uncertainties.
func onsetOrder(cause, symptom Anomaly) string {
	gap := symptom.Onset.Sub(cause.Onset)
	tolerance := cause.OnsetUncertainty + symptom.OnsetUncertainty
	switch {
	case gap > tolerance:
		return signatures.Precedes
	case -gap > tolerance:
		return signatures.Follows
	}
	return signatures.Unordered
}

// seriesDirection is a series and the way it changed.
type seriesDirection struct{ series, direction string }

// earlierEpisodes are the causes' episodes that were over when a symptom began and
// that something else accounts for, so they say nothing of it.
type earlierEpisodes struct {
	symptom Anomaly
	// underWay is what had changed, and not gone back, as the symptom began.
	underWay map[seriesDirection]bool
	// before are the symptom's own episodes that were over by then.
	before []Anomaly
}

func newEarlierEpisodes(symptom Anomaly, anomalies []Anomaly) earlierEpisodes {
	out := earlierEpisodes{symptom: symptom, underWay: map[seriesDirection]bool{}}
	for _, a := range anomalies {
		switch {
		case a.ID == symptom.ID || a.Scope != symptom.Scope:
		case a.End.After(symptom.Onset):
			if onsetOrder(a, symptom) != signatures.Follows {
				out.underWay[seriesDirection{a.Series, a.Direction}] = true
			}
		case a.Series == symptom.Series && a.Direction == symptom.Direction && !a.Superseded:
			// A superseded one did not end: the symptom is what it became.
			out.before = append(out.before, a)
		}
	}
	return out
}

// accountsFor reports whether an episode of a symptom is what became of a cause's:
// they overlapped, and it lasted as long as the cause did, or through most of it. A
// brief one early in a long cause leaves the rest of that to explain what came
// later.
func accountsFor(symptom, cause Anomaly) bool {
	if !cause.Onset.Before(symptom.End) || !symptom.Onset.Before(cause.End) {
		return false
	}
	if !symptom.End.Add(symptom.OnsetUncertainty + cause.OnsetUncertainty).Before(cause.End) {
		return true
	}
	from := latest(symptom.Onset, cause.Onset)
	return 2*symptom.End.Sub(from) > cause.End.Sub(cause.Onset)
}

// explain reports whether an episode was over when the symptom began, and either
// its series had changed again, the same way, by then, or an earlier episode of the
// symptom accounts for it, which reason then says. Without either it may be what
// the symptom came of, later.
func (e earlierEpisodes) explain(a Anomaly) (explained bool, reason string) {
	if a.End.After(e.symptom.Onset) {
		return false, ""
	}
	if e.underWay[seriesDirection{a.Series, a.Direction}] {
		return true, ""
	}
	if overBefore(a, e.symptom) && slices.ContainsFunc(e.before, func(b Anomaly) bool {
		return accountsFor(b, a)
	}) {
		return true, a.Series + " changed with an earlier episode of the symptom, and was back when this one began"
	}
	return false, ""
}

// loadCoincident reports whether an onset fell at a load step: within its
// uncertainty of the settle period that starts a level.
func loadCoincident(a Anomaly, levels []LoadLevel, settle time.Duration) bool {
	for _, l := range levels {
		step := l.Start.Add(-settle)
		if !a.Onset.Before(step.Add(-a.OnsetUncertainty)) && !a.Onset.After(l.Start.Add(a.OnsetUncertainty)) {
			return true
		}
	}
	return false
}

// Hypothesize judges every signature for every symptom and returns the
// supported hypotheses, ranked, with the assessment's outcome: supported
// when any hypothesis is; insufficient_evidence when no signature's
// evidence was measured; no_supported_hypothesis otherwise, including when
// there is no symptom to explain. Only series detection judged in a
// symptom's scope count as measured, and one cause behind several symptoms
// is one hypothesis.
func Hypothesize(anomalies []Anomaly, series []Series, judged JudgedSeries, graph Graph, levels []LoadLevel, params DetectParams) ([]Hypothesis, string, []Limitation) {
	return HypothesizeWithPhases(anomalies, series, judged, graph, levels, params, nil)
}

// HypothesizeWithPhases is Hypothesize with the run's phase attributions:
// where each symptom transaction's extra time went corroborates or weakens
// the signatures its other evidence judges, and is cited with them.
func HypothesizeWithPhases(anomalies []Anomaly, series []Series, judged JudgedSeries, graph Graph, levels []LoadLevel, params DetectParams, attributions []PhaseAttribution) ([]Hypothesis, string, []Limitation) {
	tuned := DefaultParams
	tuned.Detect = params
	hypotheses, _, outcome, limitations := hypothesize(anomalies, series, judged, graph, levels, tuned, attributions, nil, nil, runStates{})
	return hypotheses, outcome, limitations
}

// hypothesize is HypothesizeWithPhases with every signature's verdict for
// each symptom. changes are what the steps say of the symptoms' own calls,
// and validity whether the load generators could carry the run, nil when it
// was not judged. states are how near their limits the run's resources stayed,
// its breaches without an onset, and what orders causes whose onsets do not.
func hypothesize(anomalies []Anomaly, series []Series, judged JudgedSeries, graph Graph, levels []LoadLevel, tuned Params, attributions []PhaseAttribution, changes map[string]*stepChange, validity *Validity, states runStates) ([]Hypothesis, []SymptomVerdicts, string, []Limitation) {
	params := tuned.Detect
	shifts, shiftRefs := phaseShifts(attributions)
	streamed := streamedTransactions(series)
	var transfer []string
	unconnected := unconnectedEvents{}
	byID := make(map[string]Series, len(series))
	for _, s := range series {
		byID[s.ID] = s
	}
	if states.temporal == nil {
		states.temporal = newTemporalJudge(anomalies, series, levels, tuned.LeadMargin, nil)
	}
	uncompared, unfinished := 0, false
	walker := newGraphWalker(graph)
	walks := map[string]symptomWalk{}
	// measuredBy are, per scope and evidence kind, the dependencies with a
	// judged series.
	measuredBy := map[[2]string]map[string]bool{}
	for _, s := range series {
		if !strings.HasPrefix(s.ID, NodeDependency+"/") || s.role() != RoleCause {
			continue
		}
		for _, scope := range []string{ScopeTime, ScopeLoad} {
			if !judged.Judged(scope, s.ID) {
				continue
			}
			key := [2]string{scope, measures(s)}
			if measuredBy[key] == nil {
				measuredBy[key] = map[string]bool{}
			}
			for _, n := range seriesNodes(s) {
				measuredBy[key][n] = true
			}
		}
	}
	readyReplicas := map[string]Series{}
	for _, s := range series {
		if place := replicaPlace(s, graph); place != "" && measures(s) == signatures.KindReplicasReady {
			readyReplicas[place] = s
		}
	}
	named := newEntities(graph)
	all := signatures.All()
	merged := map[string]*Hypothesis{}
	// loose are those whose evidence nothing connects to their symptom: what
	// they become depends on every other symptom's.
	var loose []looseHypothesis
	merge := func(h Hypothesis, r signatures.Result) string {
		if support, connected := decidingSeries(r); len(support) > 0 && len(connected) == 0 {
			loose = append(loose, looseHypothesis{h, r})
			return ""
		}
		return mergeHypothesis(merged, h, r)
	}
	var limitations []Limitation
	var verdicts []SymptomVerdicts
	peak := map[string]float64{}
	symptoms, measured := 0, 0
	bySeries := map[string][]Anomaly{}
	for _, a := range anomalies {
		bySeries[a.Series] = append(bySeries[a.Series], a)
	}
	groups := levelGroups(levels, params.LevelTolerance)
	for _, symptom := range anomalies {
		kind := symptomKind(symptom, byID[symptom.Series])
		if kind == "" || symptom.Scope == ScopeLevel {
			continue
		}
		symptoms++
		walk, ok := walks[symptom.Series]
		if !ok {
			walk = walker.from(seriesNodes(byID[symptom.Series]))
			walks[symptom.Series] = walk
		}
		reached := walk.reach()
		apart := walk.apart(reached)
		devices := walker.reachedDevices(reached)
		ctx := signatures.Context{
			Symptom:   signatures.Observation{AnomalyID: symptom.ID, Series: symptom.Series, Kind: kind, Direction: symptom.Direction, PeakZ: symptom.PeakZ, LoadCoincident: loadCoincident(symptom, levels, params.LevelSettle), Recovered: symptom.Recovered, Superseded: symptom.Superseded},
			Available: map[string]signatures.Availability{},
			Weights:   &tuned.Signatures,
		}
		if kind == signatures.KindErrors {
			ctx.ErrorClass = dominantErrorClass(symptom.Errors)
		}
		var phaseRef *EvidenceRef
		// Only latency symptoms (TTFT and TPOT included) read the anatomy: an
		// error-rate or throughput symptom says nothing about where time went.
		if shift, node := symptomPhaseShift(kind, byID[symptom.Series], shifts); shift != nil {
			if streamed[node] {
				shift = withoutDownload(shift)
			}
			ctx.Phase = shift
			ref := shiftRefs[node]
			phaseRef = &ref
		}
		windowStart := symptom.Onset.Add(-tuned.LeadMargin)
		loadGroup := levelGroupAt(levels, groups, symptom.Onset)
		symptomGroup := groupAt(levels, groups, symptom.Onset)
		held := map[string]*kindLevels{}
		noLimit := map[string]*[2]bool{}
		around := map[string]*[2]signatures.Availability{}
		moved := map[string]signatures.Availability{}
		// The wait series connected, and all of them.
		var waits [2][]Series
		// Each event series gives one observation per symptom: its
		// strongest burst at or before the onset (unordered with it), else
		// its strongest after it, so bursts neither flood nor inflate.
		bursts := map[string]Anomaly{}
		for _, a := range anomalies {
			s := byID[a.Series]
			if s.eventRule() == "" || a.Scope != symptom.Scope || a.Onset.Before(windowStart) || a.Onset.After(symptom.End) {
				continue
			}
			if best, seen := bursts[a.Series]; !seen || betterDeviceBurst(a, best, symptom) {
				bursts[a.Series] = a
			}
		}
		movementOf := func(s Series) signatures.Availability {
			state := movement(bySeries[s.ID], s, symptom, windowStart, loadGroup)
			// A movement dropped anywhere in the look-back leaves "stayed
			// flat" unproven, as does a window not judged through.
			state.Unjudged = judged.CutWithin(s.ID, symptom.Onset.Add(-FlatLookback), symptom.End) ||
				!judged.JudgedThrough(symptom.Scope, s.ID, windowStart, symptom.End, levels, FlatMinJudged) || s.MissingShare > 0
			return state
		}
		way := wayThere{kind: kind, apart: byID[symptom.Series].HubTimeApart || DeviceSeries(symptom.Series)}
		for _, s := range series {
			if timesScreens(s) && walker.connected(seriesNodes(s), reached) {
				addMovement(&way.screens, movementOf(s))
			}
		}
		for _, s := range series {
			evidence := measures(s)
			if evidence == "" || !deviceEvidence(s, evidence) || s.role() != RoleCause || !judged.Judged(symptom.Scope, s.ID) {
				continue
			}
			connected := walker.connected(seriesNodes(s), reached)
			if walk.excludes(s.ID, evidence, connected) || walk.excludesDevice(s, connected) || providerEvent(s, evidence) && !connected {
				continue
			}
			available := ctx.Available[evidence]
			if burst, has := bursts[s.ID]; s.eventRule() != "" && !has && !judged.JudgedOver(symptom.Scope, s.ID, windowStart, symptom.End) {
				// Detection cut some of its bursts in this window: its
				// silence here says nothing.
				available.Partial = true
				ctx.Available[evidence] = available
				continue
			} else if s.eventRule() != "" && has && onsetOrder(burst, symptom) == signatures.Follows && !judged.JudgedOver(symptom.Scope, s.ID, windowStart, partialCheckEnd(symptom, burst, s.Bucket)) {
				// Only an after-onset burst was kept, and some before it
				// were cut (before the onset, or within its uncertainty just
				// after): an earlier, better one may be missing.
				available.Partial = true
			}
			if _, has := bursts[s.ID]; !has && hubEvents(s) {
				// That every session opened says nothing of how fast the hub was.
				continue
			}
			available.Any = true
			available.Connected = available.Connected || connected
			if connected && len(available.ConnectedSeries) < signatures.MaxFalsificationReferences {
				available.ConnectedSeries = append(available.ConnectedSeries, s.ID)
			}
			ctx.Available[evidence] = available
			// Only the connected series say what a kind did, when any is
			// connected.
			group := around[evidence]
			if group == nil {
				group = &[2]signatures.Availability{}
				around[evidence] = group
			}
			if level, known := states.series[s.ID]; known {
				if held[evidence] == nil {
					held[evidence], noLimit[evidence] = &kindLevels{}, &[2]bool{}
				}
				unknown := &noLimit[evidence][0]
				if connected {
					unknown = &noLimit[evidence][1]
				}
				level.flat(held[evidence].of(connected), symptomGroup, connected, named.of(s), unknown)
			}
			state := movementOf(s)
			state.Any, state.Counted = true, evidence == signatures.KindDBWait && !timed(s)
			moved[s.ID] = state
			addMovement(&group[1], state)
			if connected {
				addMovement(&group[0], state)
			}
			if evidence == signatures.KindDBWait {
				waits[1] = append(waits[1], s)
				if connected {
					waits[0] = append(waits[0], s)
				}
			}
		}
		for kind, group := range around {
			available := ctx.Available[kind]
			state, of := group[1], waits[1]
			if available.Connected {
				state, of = group[0], waits[0]
			}
			if kind == signatures.KindDBWait {
				state.Counted = onlyCounted(of, graph)
			}
			available.Unjudged, available.Up, available.Down, available.EarlierUp, available.EarlierDown = state.Unjudged, state.Up, state.Down, state.EarlierUp, state.EarlierDown
			available.Counted = state.Counted
			if level := held[kind]; level != nil {
				said, unknown := level.others, noLimit[kind][0]
				if available.Connected {
					said, unknown = level.connected, noLimit[kind][1]
				}
				silence(&available, said, unknown)
				ctx.States = append(ctx.States, said.Saturated...)
			}
			ctx.Available[kind] = available
		}
		// A dependency the symptom calls that nothing measured may be the
		// cause: the others' silence does not rule it out.
		for _, kind := range []string{signatures.KindDownstreamLatency, signatures.KindDownstreamErrors} {
			if available, has := ctx.Available[kind]; has {
				available.Unmeasured = nameSome(walk.unmeasured(measuredBy[[2]string{symptom.Scope, kind}]))
				ctx.Available[kind] = available
			}
		}
		if names := validity.overlapping(symptom); len(names) > 0 {
			ctx.Available[signatures.KindValidityAnomaly] = signatures.Availability{Any: true, Names: names}
		}
		episodes := newEarlierEpisodes(symptom, anomalies)
		lag := callLagOf(symptom, byID, params.ConfirmBuckets)
		causes := map[string]Anomaly{}
		fits := map[string]dependencyFit{}
		causeNodes := map[string][]string{}
		for _, a := range anomalies {
			if s := byID[a.Series]; s.eventRule() != "" && bursts[a.Series].ID != a.ID {
				continue
			}
			s := byID[a.Series]
			evidence := measures(s)
			if a.ID == symptom.ID || a.Scope != symptom.Scope || evidence == "" || !deviceEvidence(s, evidence) || s.role() != RoleCause ||
				evidence == signatures.KindLatency || evidence == signatures.KindTTFT || evidence == signatures.KindTPOT || evidence == signatures.KindErrors || evidence == signatures.KindThroughput {
				continue
			}
			pressure := evidence == signatures.KindGeneratorPressure && a.Direction == DirectionIncrease
			strained := s.Kind == SeriesDeviceMetric && a.Direction == DirectionIncrease
			if a.Onset.Before(windowStart) && (!pressure && !strained || s.Kind == SeriesEvent || !a.End.After(symptom.Onset)) || a.Onset.After(symptom.End) {
				continue
			}
			connected := walker.connected(seriesNodes(s), reached)
			if explained, reason := episodes.explain(a); explained && s.eventRule() == "" && s.Kind != SeriesEvent {
				// Another episode is the evidence, or the symptom's own earlier
				// one was its effect: this one orders nothing. Events are over
				// at once, and their burst was chosen above.
				if reason != "" && !walk.excludes(s.ID, evidence, connected) && !walk.excludesDevice(s, connected) {
					available := ctx.Available[evidence]
					available.Slight = append(available.Slight, reason)
					available.SlightConnected = available.SlightConnected || connected
					ctx.Available[evidence] = available
				}
				continue
			}
			if providerEvent(s, evidence) && !connected {
				// What happened to something else is said, not blamed.
				if onsetOrder(a, symptom) != signatures.Follows {
					unconnected.add(a)
				}
				continue
			}
			if walk.excludes(s.ID, evidence, connected) || walk.excludesDevice(s, connected) {
				continue
			}
			// That its requests are the symptom's is known only where a call of it is.
			shared := connected && ownRequests(s, evidence) && !DeviceSeries(symptom.Series)
			reason, against := drained(a, symptom, evidence), connected
			over := shared && overBefore(a, symptom)
			if over && !lag.holds(a, symptom) {
				reason, against = lag.ended(a, symptom)
			}
			if reason != "" {
				available := ctx.Available[evidence]
				available.Slight = append(available.Slight, reason)
				available.SlightConnected = available.SlightConnected || against
				ctx.Available[evidence] = available
				continue
			}
			if connected && callEvidence(s.ID, evidence) && observed(a, s) == DirectionIncrease {
				steps := changes[symptom.ID]
				if shared && lag.stepsApart(a, symptom) {
					steps = walk.leftFor(DependencyNodeID(causeDependency(a.Series, seriesNodes(s))), kind, steps)
				}
				fit := walk.fit(symptom, a, seriesNodes(s), kind, evidence, steps)
				if fit.slight {
					available := ctx.Available[evidence]
					available.Slight = append(available.Slight, fit.reason)
					available.SlightConnected = available.SlightConnected || connected
					ctx.Available[evidence] = available
					continue
				}
				fits[a.ID] = fit
			}
			if note := queueFull(a, symptom, s, evidence, params.ConfirmBuckets); note != "" && observed(a, s) == DirectionIncrease {
				fit := fits[a.ID]
				fit.note = note
				fits[a.ID] = fit
			}
			atBound := false
			if evidence == signatures.KindThreads && observed(a, s) == DirectionIncrease {
				fit := threadFit(a, symptom, s, params.ConfirmBuckets)
				if fit.slight {
					available := ctx.Available[evidence]
					available.Slight = append(available.Slight, fit.reason)
					available.SlightConnected = available.SlightConnected || connected
					ctx.Available[evidence] = available
					continue
				}
				fits[a.ID], atBound = fit, fit.ceiling == ""
			}
			if observed(a, s) == DirectionIncrease {
				if ceiling, reason := saturationFit(a, symptom, s, evidence, params.ConfirmBuckets); ceiling != "" {
					fits[a.ID] = fits[a.ID].capped(ceiling, reason)
				}
			}
			if pressure {
				fit, dated, early := generatorFit(a, symptom, s, kind, walker.generators, windowStart, tuned)
				if fit.slight {
					if available := ctx.Available[evidence]; len(available.Slight) < maxSlightGenerators {
						available.Slight = append(available.Slight, fit.reason)
						available.SlightConnected = available.SlightConnected || connected
						ctx.Available[evidence] = available
					}
					continue
				}
				if early {
					// Too early to count: movement says so.
					continue
				}
				a, fits[a.ID] = dated, fit
			}
			if strained {
				fit, dated := deviceFit(a, symptom, s, devices, way, windowStart, tuned)
				if fit.slight {
					if available := ctx.Available[evidence]; len(available.Slight) < maxSlightGenerators {
						available.Slight = append(available.Slight, fit.reason)
						available.SlightConnected = available.SlightConnected || connected
						ctx.Available[evidence] = available
					}
					continue
				}
				a, fits[a.ID] = dated, fit
			}
			if hubEvents(s) {
				fits[a.ID] = fits[a.ID].capped(refusedSessions(s))
			}
			if evidence == signatures.KindAppCrash && devices.several() {
				fits[a.ID] = fits[a.ID].capped(ConfidenceMedium, devices.unknown())
			}
			if ceiling := fits[a.ID].ceiling; connected && (ceiling == "" || ceiling == ConfidenceHigh) {
				if reason, loosely := walker.looselyConnected(s, evidence, reached, apart); loosely {
					fits[a.ID] = fits[a.ID].capped(ConfidenceMedium, reason)
				}
			}
			if ceiling := fits[a.ID].ceiling; a.Pattern != "" && (ceiling == "" || ceiling == ConfidenceHigh) {
				fits[a.ID] = fits[a.ID].capped(ConfidenceMedium, patternReason(a))
			}
			if a.Recurring {
				fits[a.ID] = fits[a.ID].capped(ConfidenceLow, "surges like that of "+a.Series+" kept coming back before it, so it may have nothing to do with the symptom")
			}
			causes[a.ID] = a
			causeNodes[a.ID] = named.nodesOf(s)
			order := onsetOrder(a, symptom)
			if shared {
				order = sharedOrder(a, symptom)
				fit := fits[a.ID]
				if over {
					fit.note = fmt.Sprintf("%s was back to usual %s before the symptom began, which a transaction that called it before then can take to complete (p95 %s)", a.Series, symptom.Onset.Sub(a.End).Round(time.Second), lag.longest.Round(time.Millisecond))
				}
				fit.steady, fit.changed, fit.unseen = walk.beside(symptom, seriesNodes(s), kind, evidence, series, bySeries, func(other Series) bool {
					return !judged.Judged(symptom.Scope, other.ID) || movementOf(other).Unjudged
				})
				if !fit.measured {
					// Its steps would have said how much of the whole symptom it was.
					of := byID[symptom.Series]
					slack := max(time.Duration(params.minBaseline(of))*of.Bucket, time.Duration(params.minBaseline(s))*s.Bucket)
					fit.outlived = lag.outlived(a, symptom, bySeries[a.Series], slack)
				}
				fits[a.ID] = fit
			}
			ctx.Observations = append(ctx.Observations, signatures.Observation{
				AnomalyID: a.ID, Series: a.Series, Kind: evidence, Direction: observed(a, s), PeakZ: a.PeakZ,
				Order: order, SameRequests: shared, LoadCoincident: loadCoincident(a, levels, params.LevelSettle), Connected: connected,
				Entity: named.of(s), Growth: a.growth(), Minor: fits[a.ID].ceiling == ConfidenceLow, AtBound: atBound,
			})
			if s.Kind != SeriesEvent && s.eventRule() == "" && a.Recovered {
				ctx.Observations[len(ctx.Observations)-1].Outlasted = max(0, symptom.End.Sub(a.End))
			}
			switch o := &ctx.Observations[len(ctx.Observations)-1]; {
			case connected && evidence == signatures.KindPayloadSize:
				o.DownloadMs, o.DownloadKnown = walk.downloadBefore(seriesNodes(s), ctx.Phase)
			case evidence == signatures.KindReplicasDesired:
				o.Replicas = replicaGap(s, a, symptom, readyReplicas[replicaPlace(s, graph)])
			case evidence == signatures.KindDBQueryTime:
				o.Beside = beside(s, signatures.KindDBWait, series, moved, graph)
			case evidence == signatures.KindCPUThrottle:
				o.Beside = beside(s, signatures.KindCPU, series, moved, graph)
			case evidence == signatures.KindDeviceTemperature:
				o.Beside = deviceBeside(s, series, moved)
			}
		}
		temporal, left, stopped := states.temporal.grade(symptom, ctx.Observations, causes)
		uncompared, unfinished = uncompared+left, unfinished || stopped
		results := make(map[string]signatures.Result, len(all))
		var supported []string
		for _, sig := range all {
			r := sig.Judge(ctx)
			results[sig.Name] = r
			// What providers recorded as events, and how the generators fared,
			// say little of what was measured of the system.
			if r.Verdict != signatures.MissingEvidence && r.Verdict != signatures.NotApplicable && aboutSystem(sig.Name) && sig.Name != signatures.DeploymentChange.Name {
				measured++
			}
			if r.Verdict == signatures.Supported {
				supported = append(supported, sig.Name)
			}
		}
		// Responses that grew as much as the download time account for it;
		// otherwise what does is not known.
		if payload := results[signatures.PayloadGrowth.Name]; ctx.Phase != nil && ctx.Phase.Dominant == signatures.PhaseDownload && (payload.Verdict != signatures.Supported || !payload.PhaseExplained) {
			transfer = append(transfer, ctx.Phase.Transaction)
		}
		// A provider's event on what a metric signature is about supports that
		// signature rather than competing with it.
		corroborated := named.corroborate(all, results, causes, byID)
		if len(corroborated.absorbed) > 0 {
			supported = slices.DeleteFunc(supported, func(name string) bool { return name == signatures.ProviderEvent.Name })
		}
		became := map[string]string{}
		for _, sig := range all {
			if r := results[sig.Name]; r.Verdict == signatures.Supported {
				h := buildHypothesis(sig, r, symptom, causes, causeNodes, results, supported, phaseRef, fits, temporal, walk, ctx.Available, tuned.Signatures)
				if best := strongestConnected(r.Supporting, tuned.Signatures); best != nil {
					h.Path = walk.path(causeNodes[best.AnomalyID])
				}
				if sig.Name == signatures.ProviderEvent.Name && len(corroborated.absorbed) > 0 {
					continue
				}
				corroborated.cite(&h, r)
				h.FalsificationResult = falsificationResult(sig.Falsify(ctx, r))
				if sig.Name == signatures.NetworkPhase.Name {
					citeNewConnections(&h, r.Supporting, bySeries, symptom, windowStart)
				}
				inferenceDetail{series: series, changes: bySeries, symptom: symptom, from: windowStart, about: func(s Series) bool {
					return walker.connected(seriesNodes(s), reached) || shareNode(seriesNodes(s), h.Nodes, graph)
				}, flat: func(s Series) bool {
					did := movementOf(s)
					return !did.Unjudged && !did.Up && !did.Down
				}}.cite(&h)
				if s := byID[symptom.Series]; s.Thin && confidenceOrder(h.Confidence) < confidenceOrder(ConfidenceMedium) {
					h.Confidence = ConfidenceMedium
					h.ConfidenceReasons = append(h.ConfidenceReasons, thinReason(s))
				}
				if symptom.Pattern != "" && confidenceOrder(h.Confidence) < confidenceOrder(ConfidenceMedium) {
					h.Confidence = ConfidenceMedium
					h.ConfidenceReasons = append(h.ConfidenceReasons, patternReason(symptom))
				}
				h.capByValidity(validity, symptom)
				if attribution := states.attributions[symptom.ID]; attribution != nil {
					h.explain(attribution, walk.located(r.Supporting, byID, reached, apart), slowedPhases(sig), graph.Resolve)
				}
				became[sig.Name] = merge(h, r)
				if slices.Contains(corroborated.absorbed, sig.Name) && became[signatures.ProviderEvent.Name] == "" {
					became[signatures.ProviderEvent.Name] = became[sig.Name]
				}
			}
		}
		verdicts = append(verdicts, symptomVerdicts(symptom, all, results, became))
		peak[symptom.ID] = math.Abs(symptom.PeakZ)
	}
	// What bends as the load grew has no moment to compare onsets with: it is
	// explained by what ran out, or bends too, at that load.
	for _, symptom := range anomalies {
		if symptom.Scope != ScopeLevel || symptomKind(symptom, byID[symptom.Series]) == "" || states.load.bySeries[symptom.Series] == nil {
			continue
		}
		symptoms++
		walk, ok := walks[symptom.Series]
		if !ok {
			walk = walker.from(seriesNodes(byID[symptom.Series]))
			walks[symptom.Series] = walk
		}
		found, said := states.load.near(symptom, byID, walker, walk, named)
		r := signatures.CapacityLimit.JudgeBend(tuned.Signatures, said, len(states.load.resources) > 0)
		if r.Verdict != signatures.MissingEvidence {
			measured++
		}
		results := make(map[string]signatures.Result, len(all))
		for _, sig := range all {
			results[sig.Name] = signatures.Result{Signature: sig.Name, Verdict: signatures.NotApplicable}
		}
		results[r.Signature] = r
		became := map[string]string{}
		if r.Verdict == signatures.Supported {
			h := states.load.capacityHypothesis(r, symptom, found, states.load.shiftedAt(symptom, bySeries[symptom.Series], levels, groups), walk, named)
			h.capByValidity(validity, symptom)
			became[r.Signature] = merge(h, r)
		}
		verdicts = append(verdicts, symptomVerdicts(symptom, all, results, became))
		peak[symptom.ID] = math.Abs(symptom.PeakZ)
	}
	breached := breachedSymptoms(anomalies)
	for _, s := range states.symptoms {
		symptom, ok := s.steady(byID, levels, groups, params)
		if !ok {
			continue
		}
		symptoms++
		walk, ok := walks[symptom.Series]
		if !ok {
			walk = walker.from(seriesNodes(byID[symptom.Series]))
			walks[symptom.Series] = walk
		}
		reached := walk.reach()
		apart := walk.apart(reached)
		kinds := map[string]*kindLevels{}
		cited, nodes, weak := map[string]StateEvidence{}, map[string][]string{}, map[string]string{}
		for _, of := range series {
			level, known := states.series[of.ID]
			evidence := measures(of)
			connected := known && walker.connected(seriesNodes(of), reached)
			if !known || walk.excludes(of.ID, evidence, connected) {
				continue
			}
			if kinds[evidence] == nil {
				kinds[evidence] = &kindLevels{}
			}
			level.levelsFor(symptom, connected, named.of(of), levels, groups, kinds[evidence].of(connected), weak, of)
			loose := ""
			if connected {
				loose, _ = walker.looselyConnected(of, evidence, reached, apart)
			}
			for _, e := range level.levels {
				cited[e.ID], nodes[e.ID] = e, named.nodesOf(of)
				if loose != "" {
					weak[e.ID] = loose
				}
			}
		}
		said := map[string]signatures.Levels{}
		for kind, level := range kinds {
			said[kind] = level.decide()
		}
		results := make(map[string]signatures.Result, len(all))
		var supported []string
		for _, sig := range all {
			r := sig.JudgeState(tuned.Signatures, symptom.kind, said)
			results[sig.Name] = r
			if r.Verdict == signatures.Supported || r.Verdict == signatures.Contradicted {
				measured++
			}
			if r.Verdict == signatures.Supported {
				supported = append(supported, sig.Name)
			}
		}
		became := map[string]string{}
		for _, sig := range all {
			r := results[sig.Name]
			if r.Verdict != signatures.Supported {
				continue
			}
			h := stateHypothesis(sig, r, symptom, cited, nodes, weak)
			h.compete(sig, results, supported)
			h.FalsificationResult = falsificationResult(sig.FalsifyState(said, r))
			if best := strongestState(r.States); best != nil {
				h.Path = walk.path(nodes[best.ID])
			}
			h.capByValidity(validity, symptom.Anomaly)
			became[sig.Name] = merge(h, r)
		}
		verdicts = append(verdicts, symptomVerdicts(symptom.Anomaly, all, results, became))
		breached[symptom.ID] = s.Target.Status == TargetFail && !s.Target.Ambiguous
	}
	placeLoose(merged, loose, verdicts)
	hypotheses := make([]Hypothesis, 0, len(merged))
	explainsBreach := func(h Hypothesis) bool {
		return slices.ContainsFunc(h.Symptoms, func(id string) bool { return breached[id] })
	}
	for _, h := range merged {
		h.tidy()
		states.confidence.judge(h)
		hypotheses = append(hypotheses, *h)
	}
	sort.SliceStable(hypotheses, func(i, j int) bool {
		a, b := hypotheses[i], hypotheses[j]
		switch {
		case confidenceOrder(a.Confidence) != confidenceOrder(b.Confidence):
			return confidenceOrder(a.Confidence) < confidenceOrder(b.Confidence)
		case a.doubted != b.doubted:
			// The load generators were in trouble when these symptoms began.
			return b.doubted
		case confidenceOrder(a.earned) != confidenceOrder(b.earned):
			return confidenceOrder(a.earned) < confidenceOrder(b.earned)
		case a.Score != b.Score:
			return a.Score > b.Score
		case a.explainedShare() != b.explainedShare():
			return a.explainedShare() > b.explainedShare()
		case explainsBreach(a) != explainsBreach(b):
			return explainsBreach(a)
		case len(a.Symptoms) != len(b.Symptoms):
			return len(a.Symptoms) > len(b.Symptoms)
		}
		return a.ID < b.ID
	})
	// Which of them are one, and which follow from another.
	linker := newChainLinker(anomalies, byID, graph, states, tuned.LeadMargin)
	hypotheses, taken := linker.cluster(hypotheses)
	linker.link(hypotheses[:min(len(hypotheses), MaxHypotheses)])
	limitations = append(limitations, linker.limitations()...)
	for i := range verdicts {
		for j := range verdicts[i].Signatures {
			v := &verdicts[i].Signatures[j]
			v.HypothesisID = cmp.Or(taken[v.HypothesisID], v.HypothesisID)
		}
	}
	hypotheses = rankConsequences(rankDeeperFirst(hypotheses, walker))
	dropRelated(hypotheses)
	for i := range hypotheses {
		hypotheses[i].sayBreadth()
	}
	if len(hypotheses) > MaxHypotheses {
		limitations = append(limitations, Limitation{Code: LimitationHypothesesTruncated, Detail: fmt.Sprintf("kept the %d best ranked of %d hypotheses", MaxHypotheses, len(hypotheses))})
		hypotheses = keepHypotheses(hypotheses, MaxHypotheses)
	}
	for i := range hypotheses {
		hypotheses[i].Rank = i + 1
	}
	if uncompared > 0 {
		limitations = append(limitations, Limitation{Code: LimitationTemporalPairsCapped, Detail: fmt.Sprintf("%d causes that began at about the same time as their symptom were not compared with it over the run: at most %d for a symptom and %d in all are, connected ones and then the strongest first", uncompared, MaxTemporalCauses, MaxTemporalPairs)})
	}
	if unfinished {
		limitations = append(limitations, Limitation{Code: LimitationStageSkipped, Detail: "temporal evidence: the analysis budget ran out before every symptom was compared with its causes"})
	}
	if limitation, capped := validityCapLimitation(hypotheses); capped {
		limitations = append(limitations, limitation)
	}
	verdicts, cut := boundVerdicts(verdicts, peak, hypotheses)
	limitations = append(limitations, cut...)
	if limitation, ok := unconnected.limitation(); ok {
		limitations = append(limitations, limitation)
	}
	if limitation, ok := transferLimitation(transfer); ok {
		limitations = append(limitations, limitation)
	}
	switch {
	case symptoms == 0:
		limitations = append(limitations, Limitation{Code: LimitationNoSymptoms, Detail: "no transaction latency, error or throughput anomaly, or breach of a target for them, to explain"})
		return hypotheses, verdicts, OutcomeNoSupportedHypothesis, limitations
	case len(hypotheses) > 0:
		return hypotheses, verdicts, OutcomeSupported, limitations
	case measured == 0:
		limitations = append(limitations, Limitation{Code: LimitationSignaturesUnmeasured, Detail: fmt.Sprintf("none of the %d signatures had its required evidence measured through a symptom's window", len(all))})
		return hypotheses, verdicts, OutcomeInsufficientEvidence, limitations
	}
	return hypotheses, verdicts, OutcomeNoSupportedHypothesis, limitations
}

// falsificationResult is a signature's as a hypothesis keeps it.
func falsificationResult(f signatures.Falsification) *FalsificationResult {
	return &FalsificationResult{Status: f.Status, Reason: f.Reason, Kinds: f.Kinds, References: f.References}
}

// newHypothesis starts a hypothesis. Its falsification check is not made until
// what the signature was judged on says otherwise.
func newHypothesis(sig signatures.Signature, r signatures.Result, symptom string) Hypothesis {
	return Hypothesis{
		FalsificationResult: falsificationResult(sig.Falsify(signatures.Context{}, signatures.Result{})),
		Signature:           sig.Name, Symptoms: []string{symptom},
		Score: math.Round(r.Score*1000) / 1000, Falsification: sig.Falsification,
		Chain: []ChainStep{}, Supporting: []EvidenceRef{}, Contradicting: []EvidenceRef{}, Competing: []string{}, Limitations: []string{}, ConfidenceReasons: []string{}, Nodes: []string{},
	}
}

// compete names the other supported causes, and those competing with this one
// that could not be judged.
func (h *Hypothesis) compete(sig signatures.Signature, results map[string]signatures.Result, supported []string) {
	for _, other := range supported {
		if other != sig.Name {
			h.Competing = append(h.Competing, other)
		}
	}
	for _, name := range sig.Competing {
		if results[name].Verdict == signatures.MissingEvidence {
			h.Limitations = append(h.Limitations, fmt.Sprintf("competing %s could not be judged: %s", name, missingDetail(results[name])))
		}
	}
}

// buildHypothesis turns a supported verdict for one symptom into a
// hypothesis: its chain of onsets, the evidence for and against it, the
// hypotheses competing with it and how confident the evidence allows it to
// be.
func buildHypothesis(sig signatures.Signature, r signatures.Result, symptom Anomaly, causes map[string]Anomaly, causeNodes map[string][]string, results map[string]signatures.Result, supported []string, phaseRef *EvidenceRef, fits map[string]dependencyFit, temporal map[string]*Temporal, walk symptomWalk, available map[string]signatures.Availability, weights signatures.Weights) Hypothesis {
	h := newHypothesis(sig, r, symptom.ID)
	for _, state := range r.States {
		h.States = append(h.States, state.ID)
	}
	connected, precedes, allFollow := false, false, len(r.Supporting) > 0
	// qualifying is the strongest observation that is itself both connected
	// and first, by its onset or by the lag through the run: only one series
	// that is both allows high confidence. ceiling is the most any connected
	// observation's size allows.
	var qualifying *signatures.Observation
	ceiling := ConfidenceLow
	var sized, noted, lagged []string
	// located is the strongest observation measured on the symptom's own requests
	// that is shown to be where its change is. It stands in for one that came first.
	// spread says of the others why they are not. apart says some connected evidence
	// was measured on other things.
	var located *signatures.Observation
	var spread []string
	apart := false
	for _, o := range r.Supporting {
		apart = apart || o.Connected && !o.SameRequests
		allFollow = allFollow && o.Order == signatures.Follows
		h.Nodes = append(h.Nodes, causeNodes[o.AnomalyID]...)
		relation := o.Order
		if o.Order == signatures.Unordered && o.Lagged {
			relation = RelationPrecedesByLag
			lagged = append(lagged, lagReason(o, temporal[o.AnomalyID]))
		} else if o.LoadCoincident {
			relation = RelationLoadCoincident
		}
		if o.SameRequests && o.Order == signatures.Unordered {
			relation = RelationSameRequests
		}
		h.Chain = append(h.Chain, ChainStep{From: o.AnomalyID, To: symptom.ID, Relation: relation, Temporal: temporal[o.AnomalyID]})
		h.Supporting = append(h.Supporting, causes[o.AnomalyID].Evidence...)
		connected = connected || o.Connected
		precedes = precedes || o.Order == signatures.Precedes
		fit := fits[o.AnomalyID]
		if fit.reason != "" {
			sized = append(sized, fit.reason)
		}
		if fit.note != "" {
			noted = append(noted, fit.note)
		}
		if o.Connected && (fit.ceiling == "" || confidenceOrder(fit.ceiling) < confidenceOrder(ceiling)) {
			if ceiling = fit.ceiling; ceiling == "" {
				ceiling = ConfidenceHigh
			}
		}
		if fit.ceiling != "" && fit.ceiling != ConfidenceHigh {
			continue
		}
		if o.Connected && o.First() && (qualifying == nil || weights.Of(o) > weights.Of(*qualifying) ||
			weights.Of(o) == weights.Of(*qualifying) && o.Series < qualifying.Series) {
			qualifying = &o
		}
		if !o.SameRequests || o.Order == signatures.Follows {
			continue
		}
		if !fit.located(r.PhaseShare(o.Kind)) {
			if reason := fit.spread(causeDependency(o.Series, causeNodes[o.AnomalyID]), r.PhaseShare(o.Kind)); reason != "" {
				spread = append(spread, reason)
			}
		} else if located == nil || weights.Of(o) > weights.Of(*located) || weights.Of(o) == weights.Of(*located) && o.Series < located.Series {
			located = &o
		}
	}
	h.LocatesOnly = connected && !apart && locates(sig.Name)
	for _, o := range r.Contradicting {
		h.Contradicting = append(h.Contradicting, causes[o.AnomalyID].Evidence...)
	}
	// The symptom transaction's time anatomy is cited where it decided.
	if phaseRef != nil && r.PhaseSupported {
		h.Supporting = append(h.Supporting, *phaseRef)
	}
	if phaseRef != nil && r.PhaseContradicted {
		h.Contradicting = append(h.Contradicting, *phaseRef)
	}
	h.compete(sig, results, supported)
	clean := len(r.Contradicting) == 0 && len(r.Reasons) == 0
	switch {
	case allFollow:
		// Evidence that only began after the symptom's onset is never
		// better than weak, whatever connects it.
		h.Confidence = ConfidenceLow
	case (qualifying != nil || located != nil) && clean:
		h.Confidence = ConfidenceHigh
	case connected:
		h.Confidence = ConfidenceMedium
	default:
		h.Confidence = ConfidenceLow
	}
	if connected && confidenceOrder(h.Confidence) < confidenceOrder(ceiling) {
		h.Confidence = ceiling
	}
	if sig.Ceiling != "" && confidenceOrder(h.Confidence) < confidenceOrder(sig.Ceiling) {
		h.Confidence = sig.Ceiling
		h.ConfidenceReasons = append(h.ConfidenceReasons, sig.CeilingReason)
	}
	if qualifying != nil && qualifying.Order != signatures.Precedes {
		h.ConfidenceReasons = append(h.ConfidenceReasons, qualifying.Series+" is connected to the symptom through the run's graph", lagReason(*qualifying, temporal[qualifying.AnomalyID]))
	} else if qualifying != nil {
		h.ConfidenceReasons = append(h.ConfidenceReasons, qualifying.Series+" is connected to the symptom through the run's graph and began before the symptom by more than both onsets' uncertainty")
	} else {
		if connected {
			h.ConfidenceReasons = append(h.ConfidenceReasons, "the evidence is connected to the symptom through the run's graph")
		} else if !slices.ContainsFunc(r.Supporting, func(o signatures.Observation) bool { return !callEvidence(o.Series, o.Kind) }) {
			h.ConfidenceReasons = append(h.ConfidenceReasons, walk.unconnectedReason())
		} else if sig.Name == signatures.DeviceHarnessLatency.Name {
			h.ConfidenceReasons = append(h.ConfidenceReasons, walk.unconnectedReason())
		} else if signatures.AboutDevice(sig.Name) {
			h.ConfidenceReasons = append(h.ConfidenceReasons, ReasonDeviceUnplaced)
		} else {
			h.ConfidenceReasons = append(h.ConfidenceReasons, ReasonNoGraphPath)
		}
		if located != nil {
			h.ConfidenceReasons = append(h.ConfidenceReasons, "most of the change is in the symptom's own requests to "+causeDependency(located.Series, causeNodes[located.AnomalyID])+": those to "+fits[located.AnomalyID].steady+" had not changed when it began")
		} else {
			h.ConfidenceReasons = append(h.ConfidenceReasons, uniqueSorted(spread)...)
		}
		switch {
		case connected && !apart && !allFollow:
			if h.LocatesOnly && h.Confidence != ConfidenceLow {
				h.ConfidenceReasons = append(h.ConfidenceReasons, ReasonLocatesOnly)
			} else {
				h.ConfidenceReasons = append(h.ConfidenceReasons, ReasonSameRequests)
			}
		case precedes && connected && len(sized) > 0:
			h.ConfidenceReasons = append(h.ConfidenceReasons, "the evidence began before the symptom by more than both onsets' uncertainty")
		case precedes && connected:
			h.ConfidenceReasons = append(h.ConfidenceReasons, "no single series is both connected and earlier: the one that began before the symptom is not the connected one")
		case precedes:
			h.ConfidenceReasons = append(h.ConfidenceReasons, "the evidence began before the symptom by more than both onsets' uncertainty")
		case allFollow:
			h.ConfidenceReasons = append(h.ConfidenceReasons, "the evidence began after the symptom, while it was under way")
		case len(lagged) > 0:
			h.ConfidenceReasons = append(h.ConfidenceReasons, uniqueSorted(lagged)...)
		default:
			h.ConfidenceReasons = append(h.ConfidenceReasons, "the evidence and the symptom began within their onsets' uncertainty, so their order is unknown")
		}
	}
	h.ConfidenceReasons = slices.Concat(h.ConfidenceReasons, uniqueSorted(sized), uniqueSorted(noted), r.Notes, r.Reasons)
	if signatures.Downstream(sig.Name) {
		for _, indicator := range sig.Indicators {
			if names := available[indicator.Kind].Unmeasured; names != "" {
				h.Limitations = append(h.Limitations, indicator.Kind+" was not measured for "+names+", which the symptom also calls")
			}
		}
	}
	if len(r.Partial) > 0 {
		h.Limitations = append(h.Limitations, strings.Join(r.Partial, ", ")+" partly cut in the symptom's window: detection dropped some of its series' events there")
	}
	return h
}

// Reasons a hypothesis gives for evidence measured on the symptom's own requests.
const (
	ReasonLocatesOnly = "the evidence is measured on the symptom's own requests: it says where the change is, not what came first, and the cause inside the dependency is not known from it"
	// ReasonOverBefore and ReasonNotSeenAtOnset follow the name of a series.
	ReasonOverBefore     = " is measured on the symptom's own requests and was back to usual before the symptom began"
	ReasonNotSeenAtOnset = " is measured on the symptom's own requests and was not seen to be changed when the symptom began, so nothing shows the change to be in them"
	ReasonSameRequests   = "the evidence is measured on the symptom's own requests, so which of the two came first is not known"
)

// locates reports whether what a signature is of is a place: a dependency, or a
// part of the calls to one. Retries and throttling say what happened too.
func locates(signature string) bool {
	return signatures.Downstream(signature) || signature == signatures.NetworkPhase.Name || signature == signatures.PayloadGrowth.Name
}

// lagReason says what orders an observation whose onset does not.
func lagReason(o signatures.Observation, t *Temporal) string {
	return "the symptom's changes follow those of " + o.Series + " by " + t.lagText() + " through the run, though the two began too close together to order"
}

// citeNewConnections adds to a network hypothesis the dependencies behind it
// that also began to open new connections for more requests, which is why
// connection set-up costs more. It never changes the score.
func citeNewConnections(h *Hypothesis, supporting []signatures.Observation, bySeries map[string][]Anomaly, symptom Anomaly, windowStart time.Time) {
	cited := map[string]bool{}
	for _, o := range supporting {
		cut := strings.LastIndex(o.Series, "/")
		if cut < 0 || !strings.HasPrefix(o.Series, NodeDependency+"/") {
			continue
		}
		id := o.Series[:cut+1] + SeriesNewConnections
		if cited[id] {
			continue
		}
		for _, a := range bySeries[id] {
			if a.Scope != symptom.Scope || a.Direction != DirectionIncrease || a.Onset.Before(windowStart) || a.Onset.After(symptom.End) {
				continue
			}
			h.Supporting = append(h.Supporting, a.Evidence...)
			if !cited[id] {
				cited[id] = true
				h.ConfidenceReasons = append(h.ConfidenceReasons, id+" rose too: more requests opened a new connection")
			}
		}
	}
}

// shareNode reports whether two lists of nodes name one of them alike.
func shareNode(a, b []string, graph Graph) bool {
	return slices.ContainsFunc(a, func(id string) bool {
		return slices.ContainsFunc(b, func(other string) bool { return graph.Resolve(id) == graph.Resolve(other) })
	})
}

// strongestConnected is the heaviest supporting observation the graph
// connects to the symptom, or nil.
func strongestConnected(supporting []signatures.Observation, weights signatures.Weights) *signatures.Observation {
	var best *signatures.Observation
	for i := range supporting {
		o := &supporting[i]
		if o.Connected && (best == nil || weights.Of(*o) > weights.Of(*best) || weights.Of(*o) == weights.Of(*best) && o.Series < best.Series) {
			best = o
		}
	}
	return best
}

// strongestState is the connected state furthest at its limit, or nil.
func strongestState(states []signatures.State) *signatures.State {
	var best *signatures.State
	for i := range states {
		if s := &states[i]; s.Connected && (best == nil || s.Excess > best.Excess || s.Excess == best.Excess && s.Series < best.Series) {
			best = s
		}
	}
	return best
}

// rankDeeperFirst lifts a hypothesis about something behind a dependency just
// above the one that only names the dependency, when they share a symptom:
// the deeper cause says why the dependency slowed or failed.
func rankDeeperFirst(hypotheses []Hypothesis, walker graphWalker) []Hypothesis {
	for i := 0; i < len(hypotheses); i++ {
		if !signatures.Downstream(hypotheses[i].Signature) {
			continue
		}
		behind := walker.reach(hypotheses[i].Nodes)
		for _, id := range hypotheses[i].Nodes {
			delete(behind, id)
		}
		deeper := func(h Hypothesis) bool {
			return !signatures.Downstream(h.Signature) && aboutSystem(h.Signature) && slices.ContainsFunc(h.Nodes, func(id string) bool { return behind[id] }) &&
				slices.ContainsFunc(h.Symptoms, func(id string) bool { return slices.Contains(hypotheses[i].Symptoms, id) })
		}
		var above, below []Hypothesis
		var names []string
		behindIt := ""
		for j, h := range hypotheses {
			if j != i && deeper(h) {
				names, behindIt = append(names, h.Signature), cmp.Or(behindIt, h.ID)
			}
			switch {
			case j <= i:
			case deeper(h):
				above = append(above, h)
			default:
				below = append(below, h)
			}
		}
		if len(names) == 0 {
			continue
		}
		named := hypotheses[i]
		named.behind = behindIt
		named.ConfidenceReasons = append(slices.Clone(named.ConfidenceReasons), ReasonCauseBehind+strings.Join(uniqueSorted(names), ", "))
		hypotheses = slices.Concat(hypotheses[:i], above, []Hypothesis{named}, below)
		i += len(above)
	}
	return hypotheses
}

// partialCheckEnd ends the span checked for cut bursts when a device's kept
// burst follows the symptom: the onset plus its uncertainty and one bucket
// (a cut burst there may have been unordered with the onset), or the kept
// burst's onset, whichever is later.
func partialCheckEnd(symptom, kept Anomaly, bucket time.Duration) time.Time {
	end := symptom.Onset.Add(symptom.OnsetUncertainty + bucket)
	if kept.Onset.After(end) {
		return kept.Onset
	}
	return end
}

// missingDetail says why a signature lacked evidence: kinds not measured,
// and kinds whose series detection partly cut in the window.
func missingDetail(r signatures.Result) string {
	if len(r.Missing) == 0 && len(r.Unjudged) == 0 && len(r.Reasons) > 0 {
		// Levels were measured and settled nothing.
		return strings.Join(someReasons(r.Reasons), "; ")
	}
	var unmeasured, cut []string
	for _, kind := range r.Missing {
		if slices.Contains(r.Partial, kind) {
			cut = append(cut, kind)
		} else {
			unmeasured = append(unmeasured, kind)
		}
	}
	var parts []string
	if len(unmeasured) > 0 {
		parts = append(parts, strings.Join(unmeasured, ", ")+" not measured")
	}
	if len(cut) > 0 {
		parts = append(parts, strings.Join(cut, ", ")+" partly cut")
	}
	if len(r.Unjudged) > 0 {
		parts = append(parts, strings.Join(r.Unjudged, ", ")+" not judged through the symptom's window")
	}
	return strings.Join(parts, "; ")
}

func confidenceOrder(c string) int {
	switch c {
	case ConfidenceHigh:
		return 0
	case ConfidenceMedium:
		return 1
	}
	return 2
}

// ReasonConnectedElsewhere is why a supported verdict became no hypothesis.
const ReasonConnectedElsewhere = "nothing connects this evidence to the symptom, which a connected cause explains; it is connected to another symptom"

// looseHypothesis is a hypothesis for one symptom that nothing connects its
// evidence to, with the verdict behind it.
type looseHypothesis struct {
	Hypothesis
	result signatures.Result
}

// placeLoose merges the hypotheses nothing connects to their symptom, once every
// other is known. One whose evidence is connected to another symptom never
// joins that hypothesis, whose confidence is not for this symptom: it stays apart, or is
// dropped when a connected cause already explains its symptom.
func placeLoose(merged map[string]*Hypothesis, loose []looseHypothesis, verdicts []SymptomVerdicts) {
	behind, explained := map[string]map[string]bool{}, map[string]bool{}
	for _, h := range merged {
		if !h.connected {
			continue
		}
		if behind[h.Signature] == nil {
			behind[h.Signature] = map[string]bool{}
		}
		for _, series := range h.decisive {
			behind[h.Signature][series] = true
		}
		// One that only names the dependency leaves its cause open.
		if h.Confidence != ConfidenceLow && aboutSystem(h.Signature) && !signatures.Downstream(h.Signature) {
			for _, id := range h.Symptoms {
				explained[id] = true
			}
		}
	}
	dropped := map[string]map[string]bool{}
	for _, l := range loose {
		support, _ := decidingSeries(l.result)
		elsewhere := func(series string) bool { return behind[l.Signature][series] }
		symptom, id := l.Symptoms[0], ""
		if explained[symptom] && !slices.ContainsFunc(support, func(series string) bool { return !elsewhere(series) }) {
			if dropped[l.Signature] == nil {
				dropped[l.Signature] = map[string]bool{}
			}
			dropped[l.Signature][symptom] = true
		} else {
			l.apart = slices.ContainsFunc(support, elsewhere)
			id = mergeHypothesis(merged, l.Hypothesis, l.result)
		}
		for i := range verdicts {
			if verdicts[i].Symptom != symptom {
				continue
			}
			for j := range verdicts[i].Signatures {
				v := &verdicts[i].Signatures[j]
				if v.Signature != l.Signature {
					continue
				}
				if v.HypothesisID = id; id == "" {
					v.Reasons = append(v.Reasons, ReasonConnectedElsewhere)
				}
			}
		}
	}
	// A dropped one competes with none, unless it is supported for another
	// symptom they share.
	for _, h := range merged {
		h.Competing = slices.DeleteFunc(h.Competing, func(name string) bool {
			return slices.ContainsFunc(h.Symptoms, func(id string) bool { return dropped[name][id] }) && !anySharing(merged, name, h.Symptoms)
		})
	}
}

// anySharing reports whether a hypothesis of the signature explains one of the
// symptoms.
func anySharing(merged map[string]*Hypothesis, signature string, symptoms []string) bool {
	for _, h := range merged {
		if h.Signature == signature && shareAny(h.Symptoms, symptoms) {
			return true
		}
	}
	return false
}

// decidingSeries are the series a verdict rests on, and those of them connected
// to its symptom: of its changes, or of its levels without any.
func decidingSeries(r signatures.Result) (support, connected []string) {
	add := func(series string, isConnected bool) {
		support = append(support, series)
		if isConnected {
			connected = append(connected, series)
		}
	}
	for _, o := range r.Supporting {
		add(o.Series, o.Connected)
	}
	if len(support) == 0 {
		for _, state := range r.States {
			add(state.Series, state.Connected)
		}
	}
	return uniqueSorted(support), uniqueSorted(connected)
}

// mergeHypothesis folds a symptom's hypothesis into the one with the same
// signature and supporting series: one cause behind several symptoms, or
// seen both over time and against the baseline, is one hypothesis, as
// strong as its strongest instance.
func mergeHypothesis(merged map[string]*Hypothesis, h Hypothesis, r signatures.Result) string {
	h.ConfidenceSymptom, h.confidenceScore = h.Symptoms[0], h.Score
	support, connected := decidingSeries(r)
	identity := []string{h.Signature, strings.Join(support, ",")}
	h.decisive, h.connected = support, len(connected) > 0
	if h.apart {
		identity = append(identity, "unconnected")
	}
	if len(connected) > 0 && len(connected) < len(support) {
		// The same series, connected to other symptoms otherwise, are another
		// cause: each of two databases is behind what calls it.
		identity, h.decisive = append(identity, strings.Join(connected, ",")), connected
	}
	key := strings.Join(identity, "\x00")
	existing := merged[key]
	if existing == nil {
		h.ID = stableID("hypothesis", identity...)
		merged[key] = &h
		return h.ID
	}
	existing.fold(h)
	if h.Score > existing.Score {
		existing.Score = h.Score
	}
	if h.surerThan(*existing) {
		existing.Confidence, existing.ConfidenceReasons, existing.ConfidenceCap = h.Confidence, h.ConfidenceReasons, h.ConfidenceCap
		existing.ConfidenceSymptom, existing.confidenceScore = h.ConfidenceSymptom, h.confidenceScore
		existing.FalsificationResult = h.FalsificationResult
	}
	if confidenceOrder(h.earned) < confidenceOrder(existing.earned) {
		existing.earned = h.earned
	}
	existing.doubted = existing.doubted && h.doubted
	return existing.ID
}

// surerThan reports whether one symptom's instance, rather than what was merged
// before it, decides the confidence: the more confident, then the one the run's
// validity does not cap, then the higher score.
func (h Hypothesis) surerThan(existing Hypothesis) bool {
	if a, b := confidenceOrder(h.Confidence), confidenceOrder(existing.Confidence); a != b {
		return a < b
	}
	if capped := h.ConfidenceCap != nil; capped != (existing.ConfidenceCap != nil) {
		return !capped
	}
	return h.confidenceScore > existing.confidenceScore
}

// fold adds what another hypothesis of the signature explains and rests on.
func (h *Hypothesis) fold(other Hypothesis) {
	h.Symptoms = append(h.Symptoms, other.Symptoms...)
	h.States = append(h.States, other.States...)
	h.Chain = append(h.Chain, other.Chain...)
	h.Supporting = append(h.Supporting, other.Supporting...)
	h.Contradicting = append(h.Contradicting, other.Contradicting...)
	h.Competing = append(h.Competing, other.Competing...)
	h.Limitations = append(h.Limitations, other.Limitations...)
	h.Nodes = append(h.Nodes, other.Nodes...)
	if len(h.Path) == 0 || other.Score > h.Score && len(other.Path) > 0 {
		h.Path = other.Path
	}
	h.LocatesOnly = h.LocatesOnly && other.LocatesOnly
	h.adoptShare(other)
}

// tidy orders and de-duplicates a merged hypothesis's lists.
func (h *Hypothesis) tidy() {
	h.Symptoms = uniqueSorted(h.Symptoms)
	h.States = uniqueSorted(h.States)
	h.Competing = uniqueSorted(h.Competing)
	h.Limitations = uniqueSorted(h.Limitations)
	h.Nodes = uniqueSorted(h.Nodes)
	sort.SliceStable(h.Chain, func(i, j int) bool {
		if h.Chain[i].To != h.Chain[j].To {
			return h.Chain[i].To < h.Chain[j].To
		}
		return h.Chain[i].From < h.Chain[j].From
	})
	h.Chain = uniqueBy(h.Chain, func(c ChainStep) string { return c.From + "\x00" + c.To })
	h.Supporting = uniqueBy(h.Supporting, func(e EvidenceRef) string { return e.ID })
	h.Contradicting = uniqueBy(h.Contradicting, func(e EvidenceRef) string { return e.ID })
}

// sayBreadth adds how much the hypothesis explains, and how many others do too.
func (h *Hypothesis) sayBreadth() {
	if len(h.Symptoms) > 1 {
		h.ConfidenceReasons = append(h.ConfidenceReasons, fmt.Sprintf("the same evidence explains %d symptoms", len(h.Symptoms)))
	}
	if len(h.Competing) > 0 {
		h.ConfidenceReasons = append(h.ConfidenceReasons, fmt.Sprintf("%d other hypotheses are also supported for these symptoms", len(h.Competing)))
	}
}

// uniqueBy keeps the first of each key, in order.
func uniqueBy[T any](items []T, key func(T) string) []T {
	seen := map[string]bool{}
	out := items[:0:0]
	for _, item := range items {
		if k := key(item); !seen[k] {
			seen[k] = true
			out = append(out, item)
		}
	}
	return out
}
