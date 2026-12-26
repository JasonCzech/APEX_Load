package rca

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Attribution parameters. A side needs PhaseMinInstances whose requests are
// known, PhaseMinJoinCoverage of all it had, and the added time must be
// PhaseMinDeltaMs and PhaseMinDeltaRatio of the reference, as for the run's
// whole time anatomy.
const (
	// AttributionTailShare is the slowest part of each side that is compared
	// when a p95 rose and the mean did not, and AttributionMinTail the fewest
	// instances it may be.
	AttributionTailShare = 0.05
	AttributionMinTail   = 10
	// AttributionMinErrors is how many standard errors the added time must be.
	AttributionMinErrors = 2.0
	// MaxAttributions bounds the changes divided, the largest first, and
	// MaxAttributionComponents the calls each names.
	MaxAttributions          = 40
	MaxAttributionComponents = 16
	// MaxAttributedTransactions are measured, each with at most
	// MaxAttributedCalls different calls; more are counted together.
	MaxAttributedTransactions = 200
	MaxAttributedCalls        = 256
)

// What an attribution's times are means of.
const (
	// AttributionMean is the mean instance.
	AttributionMean = "mean"
	// AttributionTailMean is the mean of the slowest 5% of the instances.
	AttributionTailMean = "tail_band_mean"
)

// Attribution limitations.
const (
	// LimitationAttributionThin: a change was not divided, for too few
	// instances or no measurable rise of what adds up.
	LimitationAttributionThin = "attribution_insufficient_samples"
	// LimitationAttributionTruncated: changes, calls or instances were left
	// out over a bound.
	LimitationAttributionTruncated = "attribution_truncated"
)

// The parts of an instance that are no request phase. An instance lasts as
// long as its requests' phases, plus the time outside them, less the time
// several ran at once.
const (
	PhaseUnsplit    = "unsplit"
	PhaseNonRequest = "non_request"
	PhaseOverlap    = "overlap"
)

// InstancePhases are the phases of a request as InstanceCall holds them: the
// last is time nothing divides.
var InstancePhases = [...]string{signatures.PhaseDNS, signatures.PhaseConnect, signatures.PhaseTLS, signatures.PhaseServer, signatures.PhaseDownload, PhaseUnsplit}

// PhaseTimes are milliseconds in each of InstancePhases.
type PhaseTimes [len(InstancePhases)]float64

func (p PhaseTimes) total() float64 {
	sum := 0.0
	for _, ms := range p {
		sum += ms
	}
	return sum
}

// InstanceEvidence is a run's transaction instances with what each spent its
// time on.
type InstanceEvidence struct {
	Windows      []StepWindow
	Transactions []TransactionInstances
}

// TransactionInstances are one transaction's completed instances, or an even
// sample of them.
type TransactionInstances struct {
	Name string
	// Calls are what InstanceCall.Call numbers. One without names is every
	// call past MaxAttributedCalls.
	Calls     []AttributedCall
	Instances []TransactionInstance
}

// AttributedCall is an action and the dependency it called (DependencyLabel),
// "" when it named none.
type AttributedCall struct{ Action, Dependency string }

// TransactionInstance is one instance. Joined says all of its requests are
// known; one that is not only counts against the coverage.
type TransactionInstance struct {
	Window     int32
	Joined     bool
	OverlapMs  float32
	DurationMs float64
	Calls      []InstanceCall
}

// InstanceCall is what an instance spent on one of its transaction's calls.
type InstanceCall struct {
	Call   uint16
	Count  uint16
	Phases [len(InstancePhases)]float32
}

// Attribution divides the time added to a transaction, once by phase and once
// by call. Both add up to ChangeMs: the phases by themselves, the components
// with ResidualMs.
type Attribution struct {
	// Symptom is the anomaly, Basis what the times are means of, and Against
	// what its window is compared with (Contribution.Basis).
	Symptom     string  `json:"symptom"`
	Transaction string  `json:"transaction"`
	Basis       string  `json:"basis"`
	Against     string  `json:"against"`
	ReferenceMs float64 `json:"reference_ms"`
	ChangeMs    float64 `json:"change_ms"`
	// ErrorMs is ChangeMs's standard error.
	ErrorMs    float64                `json:"error_ms"`
	Phases     []AttributionPhase     `json:"phases"`
	Components []AttributionComponent `json:"components"`
	// ResidualMs is what the components leave: other calls, time outside
	// requests, and less what ran at once.
	ResidualMs float64 `json:"residual_ms"`
	// Instances and ReferenceInstances are how many the means are over.
	Instances          int `json:"instances"`
	ReferenceInstances int `json:"reference_instances"`

	// spent is the change by dependency node.
	spent map[string]PhaseTimes
}

// AttributionPhase is one phase's part of the change. Shares are not
// normalized: beside a phase that got shorter another can pass 100%.
type AttributionPhase struct {
	Phase    string  `json:"phase"`
	DeltaMs  float64 `json:"delta_ms"`
	SharePct float64 `json:"share_pct"`
	// Onset is when the phase's own series began to rise, when it did.
	Onset *time.Time `json:"onset,omitempty"`
}

// AttributionComponent is one call's part of the change. CountMs is what the
// change in how often it was called added and TimeMs that in how long each
// took; they add up to DeltaMs.
type AttributionComponent struct {
	Action         string  `json:"action"`
	Dependency     string  `json:"dependency,omitempty"`
	Node           string  `json:"node,omitempty"`
	DeltaMs        float64 `json:"delta_ms"`
	SharePct       float64 `json:"share_pct"`
	Calls          float64 `json:"calls"`
	ReferenceCalls float64 `json:"reference_calls"`
	CountMs        float64 `json:"count_ms"`
	TimeMs         float64 `json:"time_ms"`
}

// instanceSide are the instances of one side of a comparison.
type instanceSide struct {
	calls     []AttributedCall
	instances []*TransactionInstance
}

func (e *InstanceEvidence) side(name string, spans []timeSpan) instanceSide {
	if e == nil {
		return instanceSide{}
	}
	at := slices.IndexFunc(e.Transactions, func(t TransactionInstances) bool { return t.Name == name })
	if at < 0 {
		return instanceSide{}
	}
	t, in := &e.Transactions[at], windowsWithin(e.Windows, spans)
	out := instanceSide{calls: t.Calls}
	for i := range t.Instances {
		if x := &t.Instances[i]; int(x.Window) < len(in) && in[x.Window] {
			out.instances = append(out.instances, x)
		}
	}
	return out
}

// callMean is what the mean instance spent on one call.
type callMean struct {
	count float64
	times PhaseTimes
}

// instanceMeans is the mean instance of a side.
type instanceMeans struct {
	instances int
	duration  float64
	// variance is that of the mean duration.
	variance float64
	overlap  float64
	calls    map[AttributedCall]callMean
}

func (m instanceMeans) phases() PhaseTimes {
	var out PhaseTimes
	for _, call := range slices.SortedFunc(maps.Keys(m.calls), compareCalls) {
		for i, ms := range m.calls[call].times {
			out[i] += ms
		}
	}
	return out
}

func compareCalls(a, b AttributedCall) int {
	return cmp.Or(cmp.Compare(a.Action, b.Action), cmp.Compare(a.Dependency, b.Dependency))
}

// slowest is the band of a side's slowest instances.
func (s instanceSide) slowest() instanceSide {
	ordered := slices.Clone(s.instances)
	slices.SortStableFunc(ordered, func(a, b *TransactionInstance) int { return cmp.Compare(b.DurationMs, a.DurationMs) })
	s.instances = ordered[:int(math.Ceil(AttributionTailShare*float64(len(ordered))))]
	return s
}

// means is the mean of a side's instances whose requests are known, or false
// when they are fewer than least or too few of all. of is the share of the
// run's instances the side is, 1 but for a band.
func (s instanceSide) means(least int, of float64) (instanceMeans, bool) {
	out := instanceMeans{calls: map[AttributedCall]callMean{}}
	squares, edge := 0.0, math.Inf(1)
	for _, x := range s.instances {
		edge = min(edge, x.DurationMs)
		if !x.Joined {
			continue
		}
		out.instances++
		delta := x.DurationMs - out.duration
		out.duration += delta / float64(out.instances)
		squares += delta * (x.DurationMs - out.duration)
		out.overlap += float64(x.OverlapMs)
		for _, c := range x.Calls {
			call := out.calls[s.calls[c.Call]]
			call.count += float64(c.Count)
			for i, ms := range c.Phases {
				call.times[i] += float64(ms)
			}
			out.calls[s.calls[c.Call]] = call
		}
	}
	n := float64(out.instances)
	if out.instances < max(least, 2) || n < PhaseMinJoinCoverage*float64(len(s.instances)) {
		return out, false
	}
	out.overlap /= n
	for name, call := range out.calls {
		call.count /= n
		for i := range call.times {
			call.times[i] /= n
		}
		out.calls[name] = call
	}
	// Where a band begins varies too: the variance of a tail's mean.
	out.variance = (squares/(n-1) + (1-of)*(out.duration-edge)*(out.duration-edge)) / n
	return out, true
}

// attributed is why a change was or was not divided.
type attributed int

const (
	attributionMade attributed = iota
	attributionThin
	attributionSmall
	// attributionTailThin: the mean did not rise, and too few of the slowest are
	// known to compare them.
	attributionTailThin
)

// divide compares two sides by their mean instance or, when that was compared and did not rise
// measurably, by the mean of the slowest of each. Percentiles do not add up;
// the means of a set of instances do.
func divide(after, before instanceSide) (*Attribution, attributed) {
	result := attributionThin
	for _, basis := range []struct {
		name  string
		least int
		share float64
	}{{AttributionMean, PhaseMinInstances, 1}, {AttributionTailMean, AttributionMinTail, AttributionTailShare}} {
		a, b := after, before
		if basis.share < 1 {
			a, b = a.slowest(), b.slowest()
		}
		now, enough := a.means(basis.least, basis.share)
		then, enoughBefore := b.means(basis.least, basis.share)
		if !enough || !enoughBefore {
			// Of a mean that was not compared, the slowest say nothing.
			if result == attributionSmall {
				result = attributionTailThin
			}
			return nil, result
		}
		change, deviation := now.duration-then.duration, math.Sqrt(now.variance+then.variance)
		if change < PhaseMinDeltaMs || change < PhaseMinDeltaRatio*then.duration || change < AttributionMinErrors*deviation {
			result = attributionSmall
			continue
		}
		out := attributionOf(now, then)
		out.Basis, out.ErrorMs = basis.name, deviation
		return out, attributionMade
	}
	return nil, result
}

func attributionOf(now, then instanceMeans) *Attribution {
	out := &Attribution{ReferenceMs: then.duration, ChangeMs: now.duration - then.duration, Phases: []AttributionPhase{}, Components: []AttributionComponent{},
		Instances: now.instances, ReferenceInstances: then.instances, spent: map[string]PhaseTimes{}}
	part := func(phase string, delta float64) {
		if delta != 0 {
			out.Phases = append(out.Phases, AttributionPhase{Phase: phase, DeltaMs: delta, SharePct: delta / out.ChangeMs * 100})
		}
	}
	after, before := now.phases(), then.phases()
	requests := 0.0
	for i, phase := range InstancePhases {
		part(phase, after[i]-before[i])
		requests += after[i] - before[i]
	}
	overlap := now.overlap - then.overlap
	part(PhaseNonRequest, out.ChangeMs-requests+overlap)
	part(PhaseOverlap, -overlap)
	slices.SortStableFunc(out.Phases, func(a, b AttributionPhase) int { return cmp.Compare(math.Abs(b.DeltaMs), math.Abs(a.DeltaMs)) })

	names := map[AttributedCall]bool{}
	for _, side := range []instanceMeans{now, then} {
		for name := range side.calls {
			names[name] = true
		}
	}
	for _, name := range slices.SortedFunc(maps.Keys(names), compareCalls) {
		a, b := now.calls[name], then.calls[name]
		c := AttributionComponent{Action: name.Action, Dependency: name.Dependency, DeltaMs: a.times.total() - b.times.total(), Calls: a.count, ReferenceCalls: b.count}
		if name.Dependency != "" {
			c.Node = DependencyNodeID(name.Dependency)
			spent := out.spent[c.Node]
			for i := range spent {
				spent[i] += a.times[i] - b.times[i]
			}
			out.spent[c.Node] = spent
		}
		if name == (AttributedCall{}) || c.DeltaMs == 0 {
			continue
		}
		c.SharePct = c.DeltaMs / out.ChangeMs * 100
		c.CountMs, c.TimeMs = countAndTime(a, b)
		out.Components = append(out.Components, c)
	}
	slices.SortStableFunc(out.Components, func(a, b AttributionComponent) int { return cmp.Compare(math.Abs(b.DeltaMs), math.Abs(a.DeltaMs)) })
	return out
}

// countAndTime divides a call's change between how often it was made and how
// long each took, each weighed by the middle of the other, which adds up
// exactly. A call only one side made took as long there as it would have.
func countAndTime(now, then callMean) (count, time float64) {
	each := func(c, other callMean) float64 {
		if c.count == 0 {
			c = other
		}
		if c.count == 0 {
			return 0
		}
		return c.times.total() / c.count
	}
	after, before := each(now, then), each(then, now)
	return (now.count - then.count) * (after + before) / 2, (after - before) * (now.count + then.count) / 2
}

// bound keeps the largest components, leaving the others to the residual, and
// reports whether there were any.
func (a *Attribution) bound(n int) bool {
	cut := len(a.Components) > n
	if cut {
		a.Components = a.Components[:n:n]
	}
	a.ResidualMs = a.ChangeMs
	for _, c := range a.Components {
		a.ResidualMs -= c.DeltaMs
	}
	return cut
}

// KeepAttributionComponents keeps the n largest components of each
// attribution, without changing those it is given.
func KeepAttributionComponents(attributions []Attribution, n int) []Attribution {
	out := slices.Clone(attributions)
	for i := range out {
		out[i].bound(n)
	}
	return out
}

// attribute divides the time added to each transaction whose p95 rose: its
// window against the buckets detection used as its baseline. It costs one pass
// over a transaction's instances per change.
func attribute(anomalies []Anomaly, references map[string][]timeSpan, run, baseline *InstanceEvidence, lead time.Duration, budgeter *Budgeter) ([]Attribution, []Limitation) {
	if run == nil {
		return nil, nil
	}
	var rose []*Anomaly
	for i := range anomalies {
		if _, latency, ok := contributedSeries(anomalies[i].Series); ok && latency && anomalies[i].Direction == DirectionIncrease {
			rose = append(rose, &anomalies[i])
		}
	}
	var limitations []Limitation
	if len(rose) > MaxAttributions {
		slices.SortStableFunc(rose, func(a, b *Anomaly) int { return cmp.Compare(b.Effect, a.Effect) })
		limitations = append(limitations, Limitation{Code: LimitationAttributionTruncated, Detail: fmt.Sprintf("the %d largest of %d latency changes were divided between phases and calls", MaxAttributions, len(rose))})
		rose = rose[:MaxAttributions]
	}
	var out []Attribution
	thin, small, tailThin, cut := 0, 0, 0, 0
	for _, a := range rose {
		if budgeter.Exhausted() {
			limitations = append(limitations, Limitation{Code: LimitationStageSkipped, Detail: "attributions: the analysis budget ran out first"})
			break
		}
		name, _, _ := contributedSeries(a.Series)
		before, against := run, ContributionEarlierIntervals
		if a.Scope == ScopeLoad {
			before, against = baseline, ContributionBaselineRun
		}
		found, result := divide(run.side(name, []timeSpan{{a.Onset, a.End}}), before.side(name, references[a.ID]))
		switch result {
		case attributionThin:
			thin++
			continue
		case attributionSmall:
			small++
			continue
		case attributionTailThin:
			tailThin++
			continue
		}
		found.Symptom, found.Transaction, found.Against = a.ID, name, against
		if found.bound(MaxAttributionComponents) {
			cut++
		}
		for i := range found.Phases {
			if found.Phases[i].DeltaMs > 0 {
				found.Phases[i].Onset = phaseOnset(anomalies, name, found.Phases[i].Phase, *a, lead)
			}
		}
		out = append(out, *found)
	}
	add := func(code string, n int, format string) {
		if n > 0 {
			limitations = append(limitations, Limitation{Code: code, Detail: fmt.Sprintf(format, n)})
		}
	}
	add(LimitationAttributionThin, thin, fmt.Sprintf("%%d latency changes were not divided between phases and calls: one side had fewer than %d instances, or the requests of too few of them are known", PhaseMinInstances))
	add(LimitationAttributionThin, small, "%d latency changes were not divided between phases and calls: neither the mean nor that of the slowest 5%% rose enough to tell from chance")
	add(LimitationAttributionThin, tailThin, fmt.Sprintf("%%d latency changes were not divided between phases and calls: the mean did not rise enough to tell from chance, and the slowest 5%%%% were not compared, for one side had fewer than %d of them, or the requests of too few of them are known", AttributionMinTail))
	add(LimitationAttributionTruncated, cut, fmt.Sprintf("%%d changes name only their %d largest calls; the others are in the remainder", MaxAttributionComponents))
	return out, limitations
}

// PhaseSeriesID is the detail series of a transaction's mean time in a phase.
func PhaseSeriesID(transaction, phase string) string {
	return NodeTransaction + "/" + transaction + "/phase_" + phase + "_ms"
}

// phaseOnset is when a phase first began to add time around a symptom, or up to
// lead before it, nil when
// it did not. Calls that ran side by side add it as their overlap falls.
func phaseOnset(anomalies []Anomaly, transaction, phase string, symptom Anomaly, lead time.Duration) *time.Time {
	var first *time.Time
	series, way := PhaseSeriesID(transaction, phase), DirectionIncrease
	if phase == PhaseOverlap {
		way = DirectionDecrease
	}
	for _, a := range anomalies {
		if a.Series == series && a.Scope == symptom.Scope && a.Direction == way && !a.Onset.Before(symptom.Onset.Add(-lead)) && !a.Onset.After(symptom.End) &&
			(first == nil || a.Onset.Before(*first)) {
			at := a.Onset
			first = &at
		}
	}
	return first
}

// slowedPhases are the phases a signature's cause slows in the calls it is
// behind, nil for all: evidence of the dependency itself is about its whole
// time. Nothing divides the time of a call without a first byte, so it is the
// server's.
func slowedPhases(sig signatures.Signature) []string {
	if signatures.Downstream(sig.Name) {
		return nil
	}
	var out []string
	for _, p := range sig.Phases {
		if p.NeedsHandshakes {
			continue
		}
		if out = append(out, p.Phase); p.Phase == signatures.PhaseServer {
			out = append(out, PhaseUnsplit)
		}
	}
	return out
}

// located are the symptom's dependencies a hypothesis's connected evidence is
// about: the one it measured or, for what lies behind one, the only one that
// leads there. What several lead to, or only a source's binding or a shared
// name connects, is about none.
func (w symptomWalk) located(supporting []signatures.Observation, byID map[string]Series, reached, apart map[string]bool) []string {
	var out []string
	behind := map[string]map[string]bool{}
	for _, o := range supporting {
		s := byID[o.Series]
		if !o.Connected {
			continue
		}
		if _, loosely := w.looselyConnected(s, o.Kind, reached, apart); loosely {
			continue
		}
		found := map[string]bool{}
		for _, node := range seriesNodes(s) {
			if node = w.graph.Resolve(node); slices.Contains(w.dependencies, node) {
				found = map[string]bool{node: true}
				break
			}
			if isSourceNode(node) {
				continue
			}
			for _, dependency := range w.dependencies {
				if behind[dependency] == nil {
					behind[dependency] = w.graphWalker.reach([]string{dependency})
				}
				if behind[dependency][node] {
					found[dependency] = true
				}
			}
		}
		if len(found) == 1 {
			out = slices.AppendSeq(out, maps.Keys(found))
		}
	}
	return uniqueSorted(out)
}

// explain states how much of the time added to a symptom was spent where the
// hypothesis says the cause is: in the phases it slows, nil for all, of the
// calls to the dependencies it is about. It is no proof of the cause.
func (h *Hypothesis) explain(a *Attribution, located, phases []string, resolve func(string) string) {
	spent := map[string]PhaseTimes{}
	for _, node := range slices.Sorted(maps.Keys(a.spent)) {
		at := spent[resolve(node)]
		for i, ms := range a.spent[node] {
			at[i] += ms
		}
		spent[resolve(node)] = at
	}
	total := 0.0
	var where []string
	for _, dependency := range located {
		times, known := spent[dependency]
		if !known {
			continue
		}
		for i, phase := range InstancePhases {
			if phases == nil || slices.Contains(phases, phase) {
				total += times[i]
			}
		}
		where = append(where, strings.TrimPrefix(dependency, NodeDependency+":"))
	}
	if len(where) == 0 {
		return
	}
	share := total / a.ChangeMs * 100
	h.ExplainsPct, h.ExplainsBasis, h.ExplainsSymptom, h.ExplainsWhere, h.ExplainsPhases = &share, a.Basis, a.Symptom, where, phases
	h.explained = a.ChangeMs
}

// adoptShare takes another instance's share when it is of a larger change.
func (h *Hypothesis) adoptShare(other Hypothesis) {
	if other.ExplainsPct != nil && other.explained > h.explained {
		h.ExplainsPct, h.ExplainsBasis, h.ExplainsSymptom, h.ExplainsWhere, h.ExplainsPhases, h.explained =
			other.ExplainsPct, other.ExplainsBasis, other.ExplainsSymptom, other.ExplainsWhere, other.ExplainsPhases, other.explained
	}
}

// explainedShare orders hypotheses the rest does not: none known is as none.
func (h Hypothesis) explainedShare() float64 {
	if h.ExplainsPct == nil {
		return 0
	}
	return max(*h.ExplainsPct, 0)
}

func attributionsBySymptom(attributions []Attribution) map[string]*Attribution {
	out := make(map[string]*Attribution, len(attributions))
	for i := range attributions {
		out[attributions[i].Symptom] = &attributions[i]
	}
	return out
}
