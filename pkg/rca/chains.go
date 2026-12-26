package rca

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

const (
	// MaxChainHops is how many links lead from a fault's root to its furthest
	// consequence.
	MaxChainHops = 4
	// SecondaryFactor scales the score of a hypothesis that follows from
	// another.
	SecondaryFactor = 0.5
	// ClusterOverlap is the share of their series two hypotheses of one
	// signature have in common, of all that either has, to be one.
	ClusterOverlap = 0.5
	// MaxChainEvidence is how many changes behind a hypothesis are compared with
	// those behind another, the strongest, and MaxChainComparisons how many pairs
	// of them over the run, where their onsets do not say which came first.
	MaxChainEvidence    = 20
	MaxChainComparisons = 200
	// MaxUnexplainedSymptoms bounds the unexplained symptoms listed.
	MaxUnexplainedSymptoms = 100
)

// RelationLeadsTo links a change behind one hypothesis to one behind a
// hypothesis that follows from it: it came first, and its signature is known to
// lead to the other's.
const RelationLeadsTo = "leads_to"

const (
	// LimitationChainTruncated: consequences further from their root than
	// MaxChainHops are reported as faults of their own.
	LimitationChainTruncated = "chain_truncated"
	// LimitationUnexplainedTruncated: more symptoms are unexplained than listed.
	LimitationUnexplainedTruncated = "unexplained_symptoms_truncated"
)

// HypothesisVariant is a hypothesis of the same signature on mostly the same
// evidence, taken into a stronger one.
type HypothesisVariant struct {
	ID         string   `json:"id"`
	Symptoms   []string `json:"symptoms"`
	Confidence string   `json:"confidence"`
	Score      float64  `json:"score"`
}

// Fault is a hypothesis that follows from no other, with those that do follow
// from it. Several faults that explain one symptom compete to explain it.
type Fault struct {
	// Root is a hypothesis's ID, and Members are the fault's hypotheses, the root
	// first and then as ranked.
	Root    string   `json:"root"`
	Members []string `json:"members"`
	// Symptoms are what any member explains.
	Symptoms []string `json:"symptoms"`
}

// evidencePiece is one change behind a hypothesis, or one level a resource
// stayed at, which has no onset.
type evidencePiece struct {
	series     string
	change     *Anomaly
	start, end time.Time
}

// chainLinker finds which hypotheses follow from which.
type chainLinker struct {
	leads    map[string][]string
	changes  map[string]Anomaly
	levels   map[string]StateEvidence
	series   map[string]Series
	graph    *chainGraph
	temporal *temporalJudge
	// lead is Params.LeadMargin.
	lead time.Duration

	compared, uncompared int
	unfinished           bool
	tooFar               int
}

func newChainLinker(anomalies []Anomaly, series map[string]Series, graph Graph, states runStates, lead time.Duration) *chainLinker {
	l := &chainLinker{leads: map[string][]string{}, changes: make(map[string]Anomaly, len(anomalies)), levels: map[string]StateEvidence{}, series: series, graph: newChainGraph(graph), temporal: states.temporal, lead: lead}
	for _, sig := range signatures.All() {
		l.leads[sig.Name] = sig.LeadsTo
	}
	for _, a := range anomalies {
		l.changes[a.ID] = a
	}
	for _, held := range states.series {
		for _, e := range held.levels {
			l.levels[e.ID] = e
		}
	}
	return l
}

// pieces are what a hypothesis rests on: its changes, else its levels, those of
// the series that decide it, the strongest first.
func (l *chainLinker) pieces(h Hypothesis) []evidencePiece {
	var out []evidencePiece
	seen := map[string]bool{}
	for _, step := range h.Chain {
		if a, ok := l.changes[step.From]; ok && !seen[a.ID] && slices.Contains(h.decisive, a.Series) {
			seen[a.ID] = true
			out = append(out, evidencePiece{a.Series, &a, a.Onset, a.End})
		}
	}
	slices.SortStableFunc(out, func(a, b evidencePiece) int {
		return cmp.Or(cmp.Compare(math.Abs(b.change.PeakZ), math.Abs(a.change.PeakZ)), cmp.Compare(a.change.ID, b.change.ID))
	})
	if len(out) == 0 {
		for _, id := range h.States {
			if e, ok := l.levels[id]; ok && slices.Contains(h.decisive, e.Series) {
				out = append(out, evidencePiece{series: e.Series, start: e.Start, end: e.End})
			}
		}
	}
	return out
}

// cluster takes each hypothesis into the best ranked one of its signature that
// it, and all taken in before it, overlap in time and in most of their series,
// and that is connected to its symptoms if it is.
// It returns those left, and where each of the others went.
func (l *chainLinker) cluster(ranked []Hypothesis) ([]Hypothesis, map[string]string) {
	type member struct {
		series []string
		pieces []evidencePiece
	}
	members := map[int][]member{}
	bySignature := map[string][]int{}
	into := map[string]string{}
	var out []Hypothesis
	for _, h := range ranked {
		this := member{h.decisive, l.pieces(h)}
		home := slices.IndexFunc(bySignature[h.Signature], func(i int) bool {
			// What nothing connects to its symptom is no finding of a cause that
			// is connected to others.
			return out[i].connected == h.connected && !slices.ContainsFunc(members[i], func(m member) bool {
				return overlapShare(m.series, this.series) < ClusterOverlap || !overlapInTime(m.pieces, this.pieces)
			})
		})
		if home < 0 {
			bySignature[h.Signature] = append(bySignature[h.Signature], len(out))
			members[len(out)] = []member{this}
			out = append(out, h)
			continue
		}
		i := bySignature[h.Signature][home]
		members[i] = append(members[i], this)
		kept := &out[i]
		kept.Variants = append(kept.Variants, HypothesisVariant{ID: h.ID, Symptoms: h.Symptoms, Confidence: h.Confidence, Score: h.Score})
		kept.fold(h)
		// What follows from another cause must do so in all it now rests on.
		kept.decisive = uniqueSorted(slices.Concat(kept.decisive, h.decisive))
		kept.tidy()
		into[h.ID] = kept.ID
	}
	return out, into
}

// overlapShare is what two sorted lists share, of all in either.
func overlapShare(a, b []string) float64 {
	shared := 0
	for _, s := range a {
		if _, both := slices.BinarySearch(b, s); both {
			shared++
		}
	}
	if all := len(a) + len(b) - shared; all > 0 {
		return float64(shared) / float64(all)
	}
	return 0
}

func overlapInTime(a, b []evidencePiece) bool {
	return slices.ContainsFunc(a, func(x evidencePiece) bool {
		return slices.ContainsFunc(b, func(y evidencePiece) bool { return !x.start.After(y.end) && !y.start.After(x.end) })
	})
}

// link finds, for each hypothesis, the best ranked one it follows from: whose
// signature leads to its own, that explains one of the same symptoms, is
// no less certain, and has a change before each of its own. It is then scored
// lower. One that only may come before it is named, and changes nothing.
func (l *chainLinker) link(ranked []Hypothesis) {
	pieces := make([][]evidencePiece, len(ranked))
	for i, h := range ranked {
		pieces[i] = l.pieces(h)
		pieces[i] = pieces[i][:min(len(pieces[i]), MaxChainEvidence)]
	}
	parent := map[string]*Hypothesis{}
	for i := range ranked {
		effect := &ranked[i]
		var steps []ChainStep
		for j := range ranked {
			cause := &ranked[j]
			if !slices.Contains(l.leads[cause.Signature], effect.Signature) || !shareAny(cause.Symptoms, effect.Symptoms) {
				continue
			}
			found, all := l.follows(pieces[j], pieces[i])
			if all && parent[effect.ID] == nil && confidenceOrder(cause.earned) <= confidenceOrder(effect.earned) {
				parent[effect.ID], steps = cause, found
			} else if all || found != nil {
				effect.PossibleUpstream = append(effect.PossibleUpstream, cause.ID)
			}
		}
		if parent[effect.ID] != nil {
			effect.SecondaryTo = parent[effect.ID].ID
			effect.Chain = append(slices.Clone(effect.Chain), steps...)
		}
	}
	// How far each is from its root, the nearest settled first.
	depth := map[string]int{}
	var settle func(h *Hypothesis) int
	settle = func(h *Hypothesis) int {
		if d, known := depth[h.ID]; known {
			return d
		}
		d := 0
		if up := parent[h.ID]; up != nil {
			if d = settle(up) + 1; d > MaxChainHops {
				h.SecondaryTo, d = "", 0
				h.Chain = slices.DeleteFunc(h.Chain, func(s ChainStep) bool { return s.Relation == RelationLeadsTo })
				h.PossibleUpstream = append([]string{up.ID}, h.PossibleUpstream...)
				l.tooFar++
			}
		}
		depth[h.ID] = d
		return d
	}
	for i := range ranked {
		if h := &ranked[i]; settle(h) > 0 {
			h.Score = math.Round(h.Score*SecondaryFactor*1000) / 1000
		}
	}
}

// follows compares what is behind two hypotheses. All of the effect's must have
// begun after something of the cause's that was still under way, or had begun at
// most Params.LeadMargin earlier, and that the graph puts behind it or in front of it;
// the steps say which. Where only some did, or which came first or whether they
// are related is not known, all is false and the steps are not nil.
func (l *chainLinker) follows(causes, effects []evidencePiece) (steps []ChainStep, all bool) {
	all, compared := true, false
	for _, effect := range effects {
		comparable, maybe := false, false
		var first *ChainStep
		var unordered []evidencePiece
		before := effect.earlier(effects)
		for _, cause := range causes {
			if cause.change != nil && effect.change != nil {
				if cause.change.Scope != effect.change.Scope {
					continue
				}
				seen := cause.change.asOf(*effect.change, before)
				cause = evidencePiece{cause.series, &seen, seen.Onset, seen.End}
			}
			comparable = true
			tie := l.graph.tie(l.series[cause.series], l.series[effect.series])
			if tie == notTied {
				continue
			}
			switch order := l.pieceOrder(cause, effect); {
			case order == signatures.Precedes && tie == firmlyTied:
				if first == nil {
					first = &ChainStep{From: cause.change.ID, To: effect.change.ID, Relation: RelationLeadsTo}
				}
			case order == signatures.Precedes:
				maybe = true
			case order == signatures.Unordered:
				maybe = true
				if tie == firmlyTied && cause.change != nil && effect.change != nil {
					unordered = append(unordered, cause)
				}
			}
		}
		for _, cause := range unordered {
			if first != nil {
				break
			}
			if t := l.lag(*cause.change, *effect.change); t != nil {
				first = &ChainStep{From: cause.change.ID, To: effect.change.ID, Relation: RelationLeadsTo, Temporal: t}
			}
		}
		compared = compared || comparable
		switch {
		case first != nil:
			steps = append(steps, *first)
		case maybe:
			all = false
			if steps == nil {
				steps = []ChainStep{}
			}
		case comparable:
			all = false
		}
	}
	return steps, all && compared
}

// earlier are the episodes of a piece's own series that were over before it.
func (p evidencePiece) earlier(all []evidencePiece) []Anomaly {
	var out []Anomaly
	for _, other := range all {
		if p.change != nil && other.change != nil && other.series == p.series && other.change.Scope == p.change.Scope && other.change.Direction == p.change.Direction &&
			!other.change.Superseded && other.change.ID != p.change.ID && !other.end.After(p.start) {
			out = append(out, *other.change)
		}
	}
	return out
}

// pieceOrder orders a cause's evidence against an effect's. One that had ended,
// and begun longer ago than a cause may, is no cause: it reads as following.
func (l *chainLinker) pieceOrder(cause, effect evidencePiece) string {
	if cause.change == nil || effect.change == nil {
		return signatures.Unordered
	}
	if cause.start.Before(effect.start.Add(-l.lead)) && !cause.end.After(effect.start) {
		return signatures.Follows
	}
	if a, b := l.series[cause.series], l.series[effect.series]; ownRequests(a) && ownRequests(b) {
		return sharedOrder(*cause.change, *effect.change)
	}
	return onsetOrder(*cause.change, *effect.change)
}

// lag is what orders two changes whose onsets do not, nil when nothing does.
func (l *chainLinker) lag(cause, effect Anomaly) *Temporal {
	if l.temporal == nil || l.series[cause.Series].eventRule() != "" || l.series[effect.Series].eventRule() != "" {
		return nil
	}
	if a, b := l.series[cause.Series], l.series[effect.Series]; ownRequests(a) && ownRequests(b) {
		return nil
	}
	if l.compared == MaxChainComparisons {
		l.uncompared++
		return nil
	}
	l.compared++
	found, ok := l.temporal.compare(cause, effect, nil)
	l.unfinished = l.unfinished || !ok
	if found == nil || found.OrderBasis != OrderByLag {
		return nil
	}
	return found
}

func (l *chainLinker) limitations() []Limitation {
	var out []Limitation
	if l.uncompared > 0 {
		out = append(out, Limitation{Code: LimitationTemporalPairsCapped, Detail: fmt.Sprintf("%d pairs of causes that began at about the same time were not compared with each other over the run: at most %d are", l.uncompared, MaxChainComparisons)})
	}
	if l.unfinished {
		out = append(out, Limitation{Code: LimitationStageSkipped, Detail: "chains of causes: the analysis budget ran out before every pair was compared"})
	}
	if l.tooFar > 0 {
		out = append(out, Limitation{Code: LimitationChainTruncated, Detail: fmt.Sprintf("%d hypotheses follow from a cause more than %d steps away and are reported as faults of their own", l.tooFar, MaxChainHops)})
	}
	return out
}

func shareAny(a, b []string) bool {
	return slices.ContainsFunc(a, func(s string) bool { return slices.Contains(b, s) })
}

// rankConsequences puts each hypothesis that follows from another directly
// after it and what else follows from it, and leaves the rest in order.
func rankConsequences(hypotheses []Hypothesis) []Hypothesis {
	following := map[string][]Hypothesis{}
	for _, h := range hypotheses {
		following[h.SecondaryTo] = append(following[h.SecondaryTo], h)
	}
	out := make([]Hypothesis, 0, len(hypotheses))
	var place func(of string)
	place = func(of string) {
		for _, h := range following[of] {
			out = append(out, h)
			place(h.ID)
		}
	}
	place("")
	return out
}

// faultRoots maps each hypothesis to the one its fault starts at. One that only
// names a dependency belongs with the best ranked cause found behind it.
func faultRoots(hypotheses []Hypothesis) map[string]string {
	up := make(map[string]string, len(hypotheses))
	for _, h := range hypotheses {
		up[h.ID] = cmp.Or(h.SecondaryTo, h.behind)
	}
	roots := make(map[string]string, len(hypotheses))
	for _, h := range hypotheses {
		root := h.ID
		for {
			next := up[root]
			if _, listed := up[next]; !listed {
				break
			}
			root = next
		}
		roots[h.ID] = root
	}
	return roots
}

// dropRelated leaves out of each hypothesis's competitors those of its own
// fault, unless another fault has one of that signature for the same symptoms.
func dropRelated(hypotheses []Hypothesis) {
	roots := faultRoots(hypotheses)
	for i := range hypotheses {
		h := &hypotheses[i]
		h.Competing = slices.DeleteFunc(h.Competing, func(name string) bool {
			related, apart := false, false
			for _, other := range hypotheses {
				if other.Signature == name && shareAny(other.Symptoms, h.Symptoms) {
					related, apart = related || roots[other.ID] == roots[h.ID], apart || roots[other.ID] != roots[h.ID]
				}
			}
			return related && !apart
		})
	}
}

// faultsOf groups ranked hypotheses into faults, in the order of their roots.
func faultsOf(hypotheses []Hypothesis) []Fault {
	roots := faultRoots(hypotheses)
	at := map[string]int{}
	var out []Fault
	for _, h := range hypotheses {
		if roots[h.ID] == h.ID {
			at[h.ID] = len(out)
			out = append(out, Fault{Root: h.ID, Members: []string{h.ID}, Symptoms: slices.Clone(h.Symptoms)})
		}
	}
	for _, h := range hypotheses {
		if root := roots[h.ID]; root != h.ID {
			f := &out[at[root]]
			f.Members, f.Symptoms = append(f.Members, h.ID), append(f.Symptoms, h.Symptoms...)
		}
	}
	for i := range out {
		out[i].Symptoms = uniqueSorted(out[i].Symptoms)
	}
	return out
}

// keepHypotheses keeps the n best ranked, without the names of the others. It
// does not modify the hypotheses it is given.
func keepHypotheses(hypotheses []Hypothesis, n int) []Hypothesis {
	kept := slices.Clone(hypotheses[:min(n, len(hypotheses))])
	listed := make(map[string]bool, len(kept))
	for _, h := range kept {
		listed[h.ID] = true
	}
	for i := range kept {
		kept[i].PossibleUpstream = slices.DeleteFunc(slices.Clone(kept[i].PossibleUpstream), func(id string) bool { return !listed[id] })
	}
	return kept
}

// KeepHypotheses keeps the n best ranked hypotheses and what the faults say of
// them, and counts the others as cut. A fault whose root is gone starts at its
// best ranked member.
func (a *Assessment) KeepHypotheses(n int) {
	a.HypothesesCut += max(0, len(a.Hypotheses)-n)
	a.Hypotheses = keepHypotheses(a.Hypotheses, n)
	symptoms := make(map[string][]string, len(a.Hypotheses))
	for _, h := range a.Hypotheses {
		symptoms[h.ID] = h.Symptoms
	}
	var faults []Fault
	for _, f := range a.Faults {
		kept := Fault{}
		for _, id := range f.Members {
			if of, listed := symptoms[id]; listed {
				kept.Members, kept.Symptoms = append(kept.Members, id), append(kept.Symptoms, of...)
			}
		}
		if len(kept.Members) > 0 {
			kept.Root, kept.Symptoms = kept.Members[0], uniqueSorted(kept.Symptoms)
			faults = append(faults, kept)
		}
	}
	a.Faults = faults
}

// describeFaults groups the hypotheses into faults and lists the symptoms none
// of them explains, breached targets first and then the largest changes.
func (a *Assessment) describeFaults(series []Series) {
	a.Faults = faultsOf(a.Hypotheses)
	for _, s := range a.StateSymptoms {
		if !slices.ContainsFunc(a.Hypotheses, func(h Hypothesis) bool { return slices.Contains(h.Symptoms, s.Target.ID) }) {
			a.UnexplainedSymptoms = append(a.UnexplainedSymptoms, s.Target.ID)
		}
	}
	changes := a.unexplainedChanges(series)
	slices.SortStableFunc(changes, func(x, y Anomaly) int {
		return cmp.Or(cmp.Compare(math.Abs(y.PeakZ), math.Abs(x.PeakZ)), cmp.Compare(x.ID, y.ID))
	})
	for _, x := range changes {
		a.UnexplainedSymptoms = append(a.UnexplainedSymptoms, x.ID)
	}
	if total := len(a.UnexplainedSymptoms); total > MaxUnexplainedSymptoms {
		a.UnexplainedSymptoms = a.UnexplainedSymptoms[:MaxUnexplainedSymptoms]
		a.Limitations = append(a.Limitations, Limitation{Code: LimitationUnexplainedTruncated, Detail: fmt.Sprintf("listed %d of %d symptoms no hypothesis explains", MaxUnexplainedSymptoms, total)})
	}
}

// chainTie is how surely the graph relates what two series measure.
type chainTie int

const (
	notTied chainTie = iota
	// looselyTied: only through a name several things have or a source that
	// covers many, or on one node whose labels tell the two apart.
	looselyTied
	// firmlyTied: they measure one thing, or one lies behind the other.
	firmlyTied
)

// chainGraph follows the graph's used edges one way only. Two things on one host
// or in one group are not related by that, as they are to a symptom that
// depends on both.
type chainGraph struct {
	graph Graph
	// down leads to what a node calls, is, contains, runs on or is measured by;
	// held to those but what it contains.
	down, held map[string][]string
	// up leads to what contains a node or is bound to a source.
	up      map[string][]string
	broad   map[string]int
	shared  map[string]bool
	reached map[string][2]map[string]bool
	ties    map[[2]string]chainTie
}

func newChainGraph(graph Graph) *chainGraph {
	walk := graph.walkable()
	g := &chainGraph{graph: graph, down: map[string][]string{}, held: map[string][]string{}, up: map[string][]string{}, broad: walk.broad, shared: walk.shared,
		reached: map[string][2]map[string]bool{}, ties: map[[2]string]chainTie{}}
	for _, e := range walk.edges {
		if !e.Used {
			continue
		}
		from, to := graph.Resolve(e.From), graph.Resolve(e.To)
		provider := walk.kinds[e.From] == NodeProviderEntity || walk.kinds[e.From] == NodeInfrastructure
		g.down[from] = append(g.down[from], to)
		if e.Kind != EdgeContains {
			g.held[from] = append(g.held[from], to)
		}
		if e.Kind == EdgeMeasuredBy || e.Kind == EdgeContains && provider {
			g.up[to] = append(g.up[to], from)
		}
	}
	return g
}

// nodes are what a series measures. A source bound to nothing is no place.
func (g *chainGraph) nodes(s Series) []string {
	var out []string
	for _, n := range seriesNodes(s) {
		if n = g.graph.Resolve(n); !isSourceNode(n) || len(g.up[n]) > 0 {
			out = append(out, n)
		}
	}
	return out
}

func (g *chainGraph) tie(a, b Series) chainTie {
	key := [2]string{a.ID, b.ID}
	if known, ok := g.ties[key]; ok {
		return known
	}
	found := g.relate(a, b)
	g.ties[key] = found
	return found
}

func (g *chainGraph) relate(a, b Series) chainTie {
	of, other := g.nodes(a), g.nodes(b)
	if sameThing(a, b, g.graph) {
		// Their source alone makes them one thing only when it is bound to one.
		if len(namedNodes(a, g.graph)) > 0 || slices.ContainsFunc(of, func(n string) bool { return g.broad[n] == 0 }) {
			return firmlyTied
		}
		return looselyTied
	}
	behind := func(from Series, to, own []string, firmly int) bool {
		reached := g.reach(from)[firmly]
		return slices.ContainsFunc(to, func(n string) bool { return reached[n] && !slices.Contains(own, n) })
	}
	switch {
	case behind(b, of, other, 1) || behind(a, other, of, 1):
		return firmlyTied
	case shareAny(of, other) || behind(b, of, other, 0) || behind(a, other, of, 0):
		return looselyTied
	}
	return notTied
}

// reach is what lies behind what a series measures, or behind what contains
// that, and what of it is so without a name several things have or a source that
// covers many.
func (g *chainGraph) reach(s Series) [2]map[string]bool {
	if known, ok := g.reached[s.ID]; ok {
		return known
	}
	walk := func(skip func(string) bool) map[string]bool {
		// own is what the series measures, and false what only contains it.
		own := map[string]bool{}
		spread := func(from map[string]bool, next func(string) []string) map[string]bool {
			seen, frontier := maps.Clone(from), slices.Sorted(maps.Keys(from))
			for hop := 0; hop < MaxGraphHops && len(frontier) > 0; hop++ {
				var following []string
				for _, id := range frontier {
					for _, to := range next(id) {
						if !seen[to] && !skip(to) {
							seen[to] = true
							following = append(following, to)
						}
					}
				}
				frontier = following
			}
			return seen
		}
		for _, n := range g.nodes(s) {
			if !skip(n) {
				own[n] = true
			}
		}
		holders := spread(own, func(id string) []string { return g.up[id] })
		return spread(holders, func(id string) []string {
			if holders[id] && !own[id] {
				return g.held[id]
			}
			return g.down[id]
		})
	}
	found := [2]map[string]bool{
		walk(func(string) bool { return false }),
		walk(func(id string) bool { return g.shared[id] || g.broad[id] > 0 }),
	}
	g.reached[s.ID] = found
	return found
}
