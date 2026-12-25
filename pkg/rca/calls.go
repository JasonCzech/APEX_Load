package rca

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// How much of a symptom a dependency's change must account for.
const (
	// DependencyMinShare of a symptom's change is the least a dependency's
	// own change may be worth and still support a cause.
	DependencyMinShare = 0.05
	// DependencyMaterialShare is the least that allows more than low
	// confidence.
	DependencyMaterialShare = 0.25
	// DependencyMostShare is the least that shows a symptom's change to be in its
	// requests to one dependency (dependencyFit.located).
	DependencyMostShare = 0.5
	// DependencyPlausibleShare is the most of a symptom's change that one call each
	// may seem to account for. A dependency that changed by more was not called so by
	// each transaction, and how much of the change is there is not known.
	DependencyPlausibleShare = 1.5
	// DependencyAssumedCalls is how often a transaction is taken to call a
	// dependency when only the two changes are known, not its own calls.
	DependencyAssumedCalls = 5
	// maxNamedDependencies bounds the dependencies a sentence names.
	maxNamedDependencies = 3
)

// GraphNesting is one transaction that ran inside another.
type GraphNesting struct{ Outer, Inner string }

// recordedCall is an action and the dependency node it reached, "" for an
// action that reached none.
type recordedCall struct{ action, dependency string }

// callMembership is which transaction made which call, as the rows recorded
// it. The graph cannot say: its action nodes are shared by every transaction
// that uses the name, and the stored graph is cut to its budgets.
type callMembership struct {
	// calls and nested are by transaction name, actions by action name. A
	// call outside any transaction is under "".
	calls   map[string][]recordedCall
	nested  map[string][]string
	actions map[string][]string
	// callers are the transactions that call a dependency node themselves.
	callers map[string][]string
	// incomplete says some calls could not be placed in a transaction.
	incomplete bool
	// runs are, by action, the devices that ran it, and devices the nodes of
	// all of them. devicesIncomplete says some rows of a device were placed on
	// none.
	runs              map[string][]GraphRun
	devices           map[string]bool
	devicesIncomplete bool
	// sharedDevices are the labels of GraphInput.SharedDevices.
	sharedDevices map[string]bool
}

func newCallMembership(input GraphInput) *callMembership {
	m := &callMembership{calls: map[string][]recordedCall{}, nested: map[string][]string{}, actions: map[string][]string{}, callers: map[string][]string{}, incomplete: input.CallsIncomplete,
		runs: map[string][]GraphRun{}, devices: map[string]bool{}, devicesIncomplete: input.DevicesIncomplete, sharedDevices: map[string]bool{}}
	for _, label := range input.SharedDevices {
		m.sharedDevices[label] = true
	}
	for _, r := range input.Runs {
		if r.Action != "" && r.Device != "" {
			m.runs[r.Action] = append(m.runs[r.Action], r)
			m.devices[DeviceNodeID(r.Device)] = true
		}
	}
	placed := map[recordedCall]bool{}
	var unplaced []recordedCall
	type member struct {
		transaction string
		call        recordedCall
	}
	seen := map[member]bool{}
	add := func(transaction string, call recordedCall) {
		if !seen[member{transaction, call}] {
			seen[member{transaction, call}] = true
			m.calls[transaction] = append(m.calls[transaction], call)
		}
		if call.dependency != "" && !slices.Contains(m.callers[call.dependency], transaction) {
			m.callers[call.dependency] = append(m.callers[call.dependency], transaction)
		}
	}
	for _, c := range input.Calls {
		if c.Action == "" {
			continue
		}
		call := recordedCall{action: c.Action}
		if c.Target != "" {
			call.dependency = DependencyNodeID(DependencyLabel(c.DependencyType, c.Target))
			if !slices.Contains(m.actions[c.Action], call.dependency) {
				m.actions[c.Action] = append(m.actions[c.Action], call.dependency)
			}
		}
		if c.Transaction == "" {
			unplaced = append(unplaced, call)
			continue
		}
		placed[call] = true
		add(c.Transaction, call)
	}
	for _, call := range unplaced {
		if !placed[call] {
			add("", call)
		}
	}
	for _, n := range input.Nested {
		if n.Outer != "" && n.Inner != "" && n.Outer != n.Inner {
			m.nested[n.Outer] = append(m.nested[n.Outer], n.Inner)
		}
	}
	return m
}

// within lists a transaction and those that ran inside it.
func (m *callMembership) within(transaction string) []string {
	out := []string{transaction}
	for i := 0; i < len(out); i++ {
		for _, inner := range m.nested[out[i]] {
			if !slices.Contains(out, inner) {
				out = append(out, inner)
			}
		}
	}
	return out
}

// around lists the transactions a transaction ran inside, at any depth.
func (m *callMembership) around(transaction string) []string {
	var out []string
	for outer := range m.nested {
		if outer != transaction && slices.Contains(m.within(outer), transaction) {
			out = append(out, outer)
		}
	}
	slices.Sort(out)
	return out
}

// reachedBy lists the dependencies an action reached in a transaction, "" for
// any.
func (m *callMembership) reachedBy(transaction, action string) []string {
	if transaction == "" {
		return m.actions[action]
	}
	var out []string
	for _, call := range m.calls[transaction] {
		if call.action == action {
			out = append(out, call.dependency)
		}
	}
	return out
}

// symptomWalk walks the graph from one symptom: through the calls its own
// transaction or action recorded, then the graph's edges.
type symptomWalk struct {
	graphWalker
	start []string
	// own replaces the graph's edges of the symptom's transactions and their
	// actions.
	own map[string][]string
	// ran are the devices that ran the symptom's actions, by action node.
	ran map[string][]string
	// inside are the transactions the symptom covers; action is the action a
	// symptom on an action is about.
	// around are those that ran around it.
	inside, around []string
	action         string
	// dependencies are the dependency nodes its calls reached, in order.
	dependencies []string
}

func (w graphWalker) from(start []string) symptomWalk {
	out := symptomWalk{graphWalker: w, start: start, own: map[string][]string{}, ran: map[string][]string{}}
	linked := map[[2]string]bool{}
	link := func(from, to string) {
		if to != "" && !linked[[2]string{from, to}] {
			linked[[2]string{from, to}] = true
			out.own[from] = append(out.own[from], to)
		}
	}
	if m := w.graph.calls; m != nil {
		for _, id := range start {
			if name, ok := strings.CutPrefix(id, NodeTransaction+":"); ok {
				inside := m.within(name)
				out.inside = append(out.inside, inside...)
				out.around = append(out.around, m.around(name)...)
				for _, transaction := range inside {
					node := TransactionNodeID(transaction)
					out.own[node] = nil
					for _, call := range m.calls[transaction] {
						// An action that reached nothing here reaches nothing,
						// whatever another transaction's of its name did.
						if _, seen := out.own[ActionNodeID(call.action)]; !seen {
							out.own[ActionNodeID(call.action)] = nil
						}
						action := ActionNodeID(call.action)
						out.ran[action] = uniqueSorted(append(out.ran[action], m.devicesOf(transaction, call.action)...))
						link(node, action)
						link(action, call.dependency)
					}
					for _, inner := range m.nested[transaction] {
						link(node, TransactionNodeID(inner))
					}
				}
			} else if name, ok := strings.CutPrefix(id, NodeAction+":"); ok {
				out.action = name
				out.own[id] = slices.Clone(m.actions[name])
				out.ran[id] = m.devicesOf("", name)
			} else if m.devices[id] {
				// What a device's own times are about is what it ran, on it alone.
				for _, action := range slices.Sorted(maps.Keys(m.runs)) {
					for _, r := range m.runs[action] {
						if DeviceNodeID(r.Device) != id {
							continue
						}
						node := ActionNodeID(action)
						link(id, node)
						if _, seen := out.own[node]; !seen {
							out.own[node] = nil
						}
						for _, dependency := range m.reachedBy(r.Transaction, action) {
							link(node, dependency)
						}
					}
				}
			}
		}
	}
	for id := range out.reach() {
		if strings.HasPrefix(id, NodeDependency+":") {
			out.dependencies = append(out.dependencies, id)
		}
	}
	slices.Sort(out.dependencies)
	return out
}

func (w symptomWalk) following(id string) []string {
	to, ok := w.own[id]
	if !ok {
		to = w.next[id]
	} else if ran := w.ran[id]; len(ran) > 0 {
		to = slices.Concat(to, ran)
	}
	if w.generators > 0 && slices.Contains(w.start, id) {
		// Whatever the symptom is, the load generators drove it.
		to = append(slices.Clone(to), GeneratorsNodeID)
	}
	return to
}

// reach returns the nodes within MaxGraphHops of the symptom.
func (w symptomWalk) reach() map[string]bool { return w.reachBy(w.start, w.following) }

// path is the shortest way from the symptom to one of the targets.
func (w symptomWalk) path(targets []string) []string {
	return w.pathBy(w.start, targets, w.following)
}

// excludes reports whether evidence is of a dependency the symptom is known
// not to call: every call was placed in its transaction, the symptom made
// some, and none reached this dependency. Otherwise the evidence stays,
// unconnected.
func (w symptomWalk) excludes(series, evidence string, connected bool) bool {
	return !connected && len(w.dependencies) > 0 && !w.placementUnknown() && callEvidence(series, evidence)
}

func (w symptomWalk) placementUnknown() bool {
	return w.graph.calls != nil && w.graph.calls.incomplete
}

// unconnectedReason says why evidence about a dependency is not connected.
func (w symptomWalk) unconnectedReason() string {
	if w.placementUnknown() {
		return ReasonCallsUnplaced
	}
	return ReasonNoCallRecorded
}

// Reasons a hypothesis gives for evidence nothing connects to the symptom.
const (
	// ReasonCauseBehind is followed by the names of the signatures.
	ReasonCauseBehind    = "a supported cause lies behind this dependency: "
	ReasonNoCallRecorded = "the run recorded no call from the symptom to any dependency, so nothing connects this one to it"
	ReasonCallsUnplaced  = "the archive does not say which transaction made every call, so nothing connects this dependency to the symptom"
	ReasonDeviceUnplaced = "the run's rows do not say that this device ran what the symptom is about"
	ReasonNoGraphPath    = "no used graph path connects the evidence to the symptom; approve the dependency's mapping to connect it, or bind the monitor source to the dependency"
)

// unmeasured names the symptom's dependencies without a judged series of an
// evidence kind. The hub of a run's devices is the run's own, and measured apart.
func (w symptomWalk) unmeasured(judged map[string]bool) []string {
	var out []string
	for _, id := range w.dependencies {
		if !judged[id] && !strings.HasPrefix(id, DependencyNodeID("appium:")) {
			out = append(out, strings.TrimPrefix(id, NodeDependency+":"))
		}
	}
	return out
}

// otherCallers is how many callers of a dependency, apart from the symptom,
// share its pooled series.
func (w symptomWalk) otherCallers(dependency string) int {
	m := w.graph.calls
	if m == nil {
		return 0
	}
	n := 0
	if w.action != "" {
		for action, dependencies := range m.actions {
			if action != w.action && slices.Contains(dependencies, dependency) {
				n++
			}
		}
		return n
	}
	for _, transaction := range m.callers[dependency] {
		if !slices.Contains(w.inside, transaction) && !w.madeInside(transaction, dependency) {
			n++
		}
	}
	return n
}

// madeInside reports whether what a transaction around the symptom called of
// a dependency was all called inside the symptom: a call placed by time is
// recorded under every transaction open then.
func (w symptomWalk) madeInside(transaction, dependency string) bool {
	m := w.graph.calls
	return slices.Contains(w.around, transaction) && !slices.ContainsFunc(m.calls[transaction], func(call recordedCall) bool {
		return call.dependency == dependency && !slices.ContainsFunc(w.inside, func(inner string) bool { return slices.Contains(m.calls[inner], call) })
	})
}

// downloadBefore is how long the symptom's own calls to a dependency took to
// download before the change, in ms per transaction, when its time anatomy
// says so. known is false when it does not for all of them: time it only has
// for several actions together may be theirs.
func (w symptomWalk) downloadBefore(nodes []string, shift *signatures.PhaseShift) (float64, bool) {
	m := w.graph.calls
	if m == nil || shift == nil || len(nodes) == 0 {
		return 0, false
	}
	seen := map[string]bool{}
	total := 0.0
	for _, transaction := range w.inside {
		for _, call := range m.calls[transaction] {
			if call.dependency != nodes[0] || seen[call.action] {
				continue
			}
			ms, known := shift.Downloads[call.action]
			// Its action reached other dependencies too: whose bytes these
			// were is not known.
			if !known || slices.ContainsFunc(w.own[ActionNodeID(call.action)], func(id string) bool { return id != nodes[0] }) {
				return 0, false
			}
			seen[call.action] = true
			total += ms
		}
	}
	folded := shift.Downloads[""]
	return total, len(seen) > 0 && folded <= DependencyMaterialShare*total
}

// ownChange is how much more the symptom's own calls to a dependency cost it,
// when its steps say so: in ms per transaction, and in failures.
func (w symptomWalk) ownChange(dependency string, change *stepChange) (ms, failures float64, known bool) {
	m := w.graph.calls
	if m == nil || change == nil || len(w.inside) == 0 {
		return 0, 0, false
	}
	seen := map[string]bool{}
	for i, transaction := range w.inside {
		for _, call := range m.calls[transaction] {
			if call.dependency != dependency || seen[call.action] {
				continue
			}
			// A nested transaction's steps are not the symptom's.
			if _, measured := change.ms[call.action]; i > 0 || !measured {
				return 0, 0, false
			}
			// A page's action waits for many hosts, and its time is not all of
			// one of them.
			if strings.HasPrefix(dependency, DependencyNodeID(DependencyBrowser+":")) && slices.ContainsFunc(w.own[ActionNodeID(call.action)], func(id string) bool { return id != dependency }) {
				return 0, 0, false
			}
			seen[call.action], known = true, true
			ms += change.ms[call.action]
			failures += change.errors[call.action]
		}
	}
	return ms, failures, known
}

// leftFor is what a symptom's steps say of its calls to a dependency where they may
// be of other calls than those that changed: these added no more than its other steps
// leave of the change. nil where that is most of it, which says nothing.
func (w symptomWalk) leftFor(dependency, kind string, change *stepChange) *stepChange {
	if _, _, known := w.ownChange(dependency, change); !known {
		return nil
	}
	left := stepChange{totalMs: change.totalMs, totalErrors: change.addedFailures(), ms: map[string]float64{}, errors: map[string]float64{}, atMost: true}
	own := ""
	for _, call := range w.graph.calls.calls[w.inside[0]] {
		if call.dependency == dependency {
			own = call.action
			left.ms[own], left.errors[own] = 0, 0
		}
	}
	restMs, restErrors := left.totalMs, left.totalErrors
	for action, ms := range change.ms {
		if _, is := left.ms[action]; !is {
			restMs -= math.Max(ms, 0)
			restErrors -= math.Max(change.errors[action], 0)
		}
	}
	left.ms[own], left.errors[own] = math.Max(restMs, 0), math.Max(restErrors, 0)
	if kind == signatures.KindErrors && restErrors >= DependencyMostShare*left.totalErrors || kind != signatures.KindErrors && restMs >= DependencyMostShare*left.totalMs {
		return nil
	}
	return &left
}

// dependencyFit is how far a dependency's change can explain a symptom's.
type dependencyFit struct {
	// slight says it is too small to be a cause at all.
	slight bool
	// ceiling is the confidence it allows, and reason why it is not high.
	ceiling, reason string
	// note is what else is to be said of it.
	note string
	// share is how much of the symptom's change its own calls account for, 0 when
	// not known: as its steps measured, or else at one call each. atMost says that
	// they only measured what is left for these calls.
	share            float64
	measured, atMost bool
	// excess is how many times the symptom's change one call each would have made,
	// where that is too much to be so (DependencyPlausibleShare); else 0.
	excess float64
	// outlived is why the change is not shown to be most of the symptom's, which went
	// on long after it (callLag.outlived), or "".
	outlived string
	// steady names another dependency it calls that had not changed, and changed
	// those that had.
	steady  string
	changed []string
	// unseen are the others it calls, or may call, of which it is not known
	// whether they had changed.
	unseen []string
}

// located reports whether the symptom's change is shown to be in its calls to the
// dependency: they hold most of it, for as long as it lasted, and of the others it
// calls one was flat and none had changed. Unless its steps measured their share,
// every other dependency must have been flat: how often it called this one is not
// known then, and the time may be another's. The phases of its time that the signature
// is of count over all its calls, and say it only where nothing else tells the share.
func (f dependencyFit) located(phases float64) bool {
	if f.steady == "" || len(f.changed) > 0 || f.outlived != "" || !f.measured && len(f.unseen) > 0 {
		return false
	}
	return f.share >= DependencyMostShare || f.byPhases(phases)
}

// byPhases reports whether only the phases say how much of the change is of the
// dependency's kind, and that it is most of it.
func (f dependencyFit) byPhases(phases float64) bool {
	return !f.measured && f.share == 0 && phases >= DependencyMostShare
}

// spread says why a change is not located, or "".
func (f dependencyFit) spread(dependency string, phases float64) string {
	switch {
	case len(f.changed) > 0:
		return "the change is not in the symptom's requests to one dependency alone: those to " + nameSome(uniqueSorted(append([]string{dependency}, f.changed...))) + " had all changed by then"
	case f.outlived != "":
		return f.outlived
	case f.measured && f.share < DependencyMostShare:
		return fmt.Sprintf("the symptom's own requests to %s account for %s%.0f%% of its change; where the rest is was not found", dependency, atMost(f.atMost), f.share*100)
	case !f.measured && f.share >= DependencyMostShare && len(f.unseen) > 0:
		return "the change is not shown to be in the symptom's requests to " + dependency + ": how often it made them is not known, nor whether those to " + nameSome(f.unseen) + " had changed"
	case f.byPhases(phases) && len(f.unseen) > 0:
		return "the change is not shown to be in the symptom's requests to " + dependency + ": whether those to " + nameSome(f.unseen) + " had changed is not known"
	case f.excess > 0:
		return fmt.Sprintf("at one request each, those to %s would have changed the symptom by %.1f times as much as it did, so not every transaction made one, and how much of the change is in them is not known", dependency, f.excess)
	case f.share > 0 && f.share < DependencyMostShare:
		return fmt.Sprintf("at one request each, those to %s account for %.0f%% of the symptom's change; where the rest is was not found", dependency, f.share*100)
	}
	return ""
}

func atMost(is bool) string {
	if is {
		return "at most "
	}
	return ""
}

// capped lowers what a fit allows, and keeps what else is to be said of it.
func (f dependencyFit) capped(ceiling, reason string) dependencyFit {
	f.ceiling, f.reason = ceiling, reason
	return f
}

// fit compares a change of a dependency the symptom calls with the symptom's
// own. A dependency's series pools every call to it, so one that others call
// too may have changed only for them.
func (w symptomWalk) fit(symptom, cause Anomaly, nodes []string, kind, evidence string, change *stepChange) dependencyFit {
	name := causeDependency(cause.Series, nodes)
	dependency := DependencyNodeID(name)
	others := w.otherCallers(dependency)
	ms, failures, known := w.ownChange(dependency, change)
	if w.action != "" && slices.Equal(w.dependencies, []string{dependency}) {
		// Everything the action measured was calls to it.
		others = 0
	}
	bySize := func(share float64, reason string, slight bool) dependencyFit {
		switch {
		case share < DependencyMinShare && slight:
			return dependencyFit{slight: true, reason: reason}
		case share < DependencyMaterialShare:
			return dependencyFit{ceiling: ConfidenceLow, reason: reason}
		}
		if !known {
			return dependencyFit{ceiling: ConfidenceHigh}
		}
		return dependencyFit{ceiling: ConfidenceHigh, share: share, measured: true, atMost: change.atMost}
	}
	shared := dependencyFit{ceiling: ConfidenceHigh}
	if others > 0 {
		shared = dependencyFit{ceiling: ConfidenceMedium, reason: fmt.Sprintf("%s is also called outside the symptom (%d other callers), and nothing shows that the symptom's own calls to it changed", name, others)}
	}
	if queueState(evidence) {
		// A queue's state is the same for all of its clients.
		shared = dependencyFit{ceiling: ConfidenceHigh}
	}
	// One call each, where nobody else makes them.
	alone := 0.0
	if others == 0 && symptom.Effect > 0 {
		alone = math.Max(0, cause.Effect/symptom.Effect)
	}
	atOneEach := func(f dependencyFit) dependencyFit {
		if alone > DependencyPlausibleShare {
			f.excess = alone
		} else {
			f.share = alone
		}
		return f
	}
	slowed := evidence == signatures.KindDownstreamLatency || evidence == signatures.KindPayloadSize
	failed := evidence == signatures.KindDownstreamErrors
	switch {
	case kind == signatures.KindLatency && slowed && known && change.grew(symptom.Effect):
		return bySize(ms/change.totalMs, fmt.Sprintf("the symptom's own calls to %s account for %s%s of the %s its mean changed by (%.0f%%)", name, atMost(change.atMost), millis(ms), millis(change.totalMs), ms/change.totalMs*100), true)
	case kind == signatures.KindErrors && failed && known && change.addedFailures() >= ContributionMinFailures:
		added := change.addedFailures()
		return bySize(failures/added, fmt.Sprintf("the symptom's own calls to %s account for %s%.0f of its %.0f added failures (%.0f%%)", name, atMost(change.atMost), math.Max(failures, 0), added, math.Max(failures/added*100, 0)), true)
	case kind == signatures.KindLatency && (evidence == signatures.KindDownstreamLatency || evidence == signatures.KindConsumerLag && cause.Unit == "ms") && symptom.Effect > 0:
		// Pooled with other callers, a small rise may hide the symptom's own.
		f := bySize(cause.Effect*DependencyAssumedCalls/symptom.Effect, fmt.Sprintf("%s rose by %s against the symptom's %s, too little to explain it unless each transaction calls it many times", name, millis(cause.Effect), millis(symptom.Effect)), others == 0)
		if f.ceiling == ConfidenceHigh {
			return atOneEach(shared)
		}
		return f
	case others > 0 && known && (slowed && evidence == signatures.KindDownstreamLatency && ms >= cause.Effect*DependencyMaterialShare || failed && failures >= ContributionMinFailures):
		return dependencyFit{ceiling: ConfidenceHigh}
	case kind == signatures.KindErrors && failed:
		return atOneEach(shared)
	}
	return shared
}

func millis(v float64) string {
	if math.Abs(v) >= 10 {
		return fmt.Sprintf("%.0f ms", v)
	}
	return fmt.Sprintf("%.1f ms", v)
}

// nameSome lists the first few names and counts the rest.
func nameSome(names []string) string {
	if len(names) <= maxNamedDependencies {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNamedDependencies], ", "), len(names)-maxNamedDependencies)
}
