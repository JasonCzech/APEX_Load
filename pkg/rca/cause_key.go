package rca

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// CauseLocusChange starts the locus of a hypothesis that names what changed
// since the baseline: the kinds of change follow it.
const CauseLocusChange = "change:"

// causeLocusSeries starts the locus of evidence that names no lasting place: its
// normalized series follows it.
const causeLocusSeries = "series:"

// MaxMeasuredLoci bounds the places MeasuredCauses lists.
const MaxMeasuredLoci = 3000

// CauseKey names a cause across runs: its signature and where it is.
func CauseKey(signature, locus string) string { return stableID("cause", signature, locus) }

// locusKey names one kind of evidence, judged in a scope, at a place in
// MeasuredCauses, which may list many.
func locusKey(kind, scope, locus string) string { return stableID("at", kind, scope, locus) }

// keyCauses gives each hypothesis the locus and the key that name its cause in
// other runs of the scenario. nodes are what the series measure, where neither
// their IDs nor the anomalies say, and cohorts what kind of device each label is.
func (a *Assessment) keyCauses(nodes map[string][]string, cohorts map[string]string) {
	places := newLastingPlaces(a.Graph, cohorts)
	for i := range a.Hypotheses {
		h := &a.Hypotheses[i]
		h.CauseLocus = a.causeLocus(*h, places, nodes)
		h.CauseKey = CauseKey(h.Signature, h.CauseLocus+a.changedWhat(*h))
	}
}

// changedWhat tells what a hypothesis says changed since the baseline from other
// changes of the same kinds, and is empty for any other hypothesis: another build
// is another cause.
func (a *Assessment) changedWhat(h Hypothesis) string {
	if h.Signature != signatures.ChangeIntroduced.Name {
		return ""
	}
	var ids []string
	for _, ref := range a.changesBehind(h) {
		// Its ID is a digest of the change's kind, scope, subject, before and after.
		if strings.Contains(ref.Locator, "#provenance/") && ref.ID != "" {
			ids = append(ids, ref.ID)
		}
	}
	return "|" + strings.Join(uniqueSorted(ids), "+")
}

// changesBehind are the changes that tell what a hypothesis says changed: all that
// may be behind it, also those it does not name, but for those that come and go by
// themselves. The same build on other generators or phones, or with data loaded again,
// is the same cause. So is one beside what the run itself did not record, for that
// names no change; a build that only the baseline did not record is told from the
// next. Where there is nothing else, those tell it.
func (a *Assessment) changesBehind(h Hypothesis) []EvidenceRef {
	var telling, all []EvidenceRef
	for _, c := range a.Changes {
		if c.Context {
			continue
		}
		all = append(all, c.Evidence...)
		reloaded := c.Kind == ChangeData && c.Uncertain
		// Where the apps may not all be listed, one the run does not list was not recorded.
		unlisted := c.Kind == ChangeAppBuild && c.Uncertain && c.After == ChangeNone
		if !reloaded && !unlisted && c.After != ChangeUnrecorded && c.Kind != ChangeGenerators && c.Subject != ChangeSubjectDevices {
			telling = append(telling, c.Evidence...)
		}
	}
	if len(telling) > 0 {
		return telling
	}
	return append(all, h.Supporting...)
}

// KeyCauses names the causes of an analysis stored without keys.
func (a *Assessment) KeyCauses() {
	if a != nil && slices.ContainsFunc(a.Hypotheses, func(h Hypothesis) bool { return h.CauseKey == "" }) {
		a.keyCauses(nil, nil)
	}
}

// locatedEvidence is one series a hypothesis rests on and how much it moved.
type locatedEvidence struct {
	series   string
	strength float64
	nodes    []string
}

// causeLocus is where a hypothesis's cause is: the lasting place of the
// strongest evidence the graph connects to a symptom, else of its strongest
// evidence.
func (a *Assessment) causeLocus(h Hypothesis, places lastingPlaces, nodes map[string][]string) string {
	if h.Signature == signatures.ChangeIntroduced.Name {
		var kinds []string
		for _, ref := range a.changesBehind(h) {
			// manifest.json#provenance/<kind>/<scope>[/<subject>]
			if _, change, ok := strings.Cut(ref.Locator, "#provenance/"); ok {
				kind, _, _ := strings.Cut(change, "/")
				kinds = append(kinds, kind)
			}
		}
		return CauseLocusChange + strings.Join(uniqueSorted(kinds), "+")
	}
	evidence := a.locatedEvidence(h, nodes)
	if len(h.Path) > 0 {
		last := a.Graph.Resolve(h.Path[len(h.Path)-1])
		there := slices.DeleteFunc(slices.Clone(evidence), func(e locatedEvidence) bool {
			return !slices.ContainsFunc(e.nodes, func(n string) bool { return a.Graph.Resolve(n) == last })
		})
		if len(there) == 0 {
			there = []locatedEvidence{{nodes: []string{last}}}
		}
		if locus := places.best(there[0].nodes); locus != "" {
			return locus
		}
		// An unnamed source or a pod of no workload: what the way there leads
		// through.
		for _, n := range slices.Backward(h.Path) {
			if locus := places.best([]string{n}); locus != "" {
				return locus
			}
		}
	}
	if len(evidence) == 0 {
		if locus := places.best(h.Nodes); locus != "" {
			return locus
		}
		return causeLocusSeries
	}
	if locus := places.best(evidence[0].nodes); locus != "" {
		return locus
	}
	return causeLocusSeries + lastingSeries(evidence[0].series)
}

// locatedEvidence lists what a hypothesis rests on, the strongest first: the
// changes, or without any what stayed at its limit.
func (a *Assessment) locatedEvidence(h Hypothesis, nodes map[string][]string) []locatedEvidence {
	var out []locatedEvidence
	of := func(series string, known []string) []string {
		if len(known) == 0 {
			known = nodes[series]
		}
		return seriesNodes(Series{ID: series, Nodes: known})
	}
	for _, x := range a.Anomalies {
		if slices.ContainsFunc(h.Chain, func(step ChainStep) bool { return step.From == x.ID }) {
			out = append(out, locatedEvidence{series: x.Series, strength: math.Abs(x.PeakZ), nodes: of(x.Series, x.Nodes)})
		}
	}
	if len(out) == 0 {
		for _, e := range a.StateEvidence {
			if slices.Contains(h.States, e.ID) {
				out = append(out, locatedEvidence{series: e.Series, strength: e.Utilization, nodes: of(e.Series, nil)})
			}
		}
	}
	slices.SortFunc(out, func(x, y locatedEvidence) int {
		return cmp.Or(cmp.Compare(y.strength, x.strength), cmp.Compare(x.series, y.series))
	})
	return out
}

// lastingPlaces finds, for the graph nodes a series measures, the places that
// outlive a rollout and a change of device.
type lastingPlaces struct {
	graph      Graph
	types      map[string]string
	containers map[string][]string
	measuredBy map[string][]string
	cohorts    map[string]string
}

func newLastingPlaces(graph Graph, cohorts map[string]string) lastingPlaces {
	p := lastingPlaces{graph: graph, types: map[string]string{}, containers: map[string][]string{}, measuredBy: map[string][]string{}, cohorts: cohorts}
	for _, n := range graph.Nodes {
		p.types[n.ID] = n.Type
	}
	for _, e := range graph.walkable().edges {
		switch {
		case !e.Used:
		case e.Kind == EdgeContains:
			p.containers[e.To] = append(p.containers[e.To], e.From)
		case e.Kind == EdgeMeasuredBy:
			p.measuredBy[e.To] = append(p.measuredBy[e.To], e.From)
		}
	}
	return p
}

// How well a place says where a cause is, the best first.
const (
	placeIsService = iota
	placeIsWorkload
	placeIsDevice
	placeIsDependency
	placeIsInfrastructure
	placeIsOwnWork
)

type lastingPlace struct {
	id   string
	rank int
}

// best is the place that says best where nodes are, or "" when none lasts.
func (p lastingPlaces) best(nodes []string) string {
	if found := p.all(nodes); len(found) > 0 {
		return found[0].id
	}
	return ""
}

// all are the lasting places of nodes, the best first.
func (p lastingPlaces) all(nodes []string) []lastingPlace {
	var out []lastingPlace
	for _, id := range nodes {
		out = append(out, p.of(p.graph.Resolve(id), map[string]bool{})...)
	}
	slices.SortFunc(out, func(x, y lastingPlace) int { return cmp.Or(cmp.Compare(x.rank, y.rank), cmp.Compare(x.id, y.id)) })
	return slices.Compact(out)
}

func (p lastingPlaces) of(id string, seen map[string]bool) []lastingPlace {
	if id == "" || seen[id] {
		return nil
	}
	seen[id] = true
	if isSourceNode(id) {
		// A source is no place; what it is bound to is.
		return p.through(p.measuredBy[id], seen)
	}
	if kind, value, ok := infrastructureNode(id); ok {
		switch kind {
		case InfraService:
			return []lastingPlace{{id, placeIsService}}
		case InfraWorkload:
			return []lastingPlace{{id, placeIsWorkload}}
		case InfraPod:
			if in := p.through(p.containers[id], seen); len(in) > 0 {
				return in
			}
			namespace, name, both := strings.Cut(value, "/")
			if !both {
				namespace, name = "", value
			}
			// The name is a guess that one rollout after another gives alike.
			workloads := PodWorkloads(name)
			if len(workloads) == 0 {
				return nil
			}
			workload := workloads[0]
			if both {
				workload = namespace + "/" + workload
			}
			return []lastingPlace{{InfrastructureNodeID(InfraWorkload, workload), placeIsWorkload}}
		}
		return []lastingPlace{{id, placeIsInfrastructure}}
	}
	kind, rest, _ := strings.Cut(id, ":")
	switch kind {
	case NodeDevice:
		if cohort := p.cohorts[rest]; cohort != "" {
			id = DeviceNodeID(cohort)
		}
		return []lastingPlace{{id, placeIsDevice}}
	case NodeGenerator, GeneratorsNodeID:
		// Which generator ran short is the pool's matter of the day.
		return []lastingPlace{{GeneratorsNodeID, placeIsInfrastructure}}
	case NodeDependency:
		return []lastingPlace{{id, placeIsDependency}}
	case NodeTransaction, NodeAction:
		return []lastingPlace{{id, placeIsOwnWork}}
	}
	if entity, ok := strings.CutPrefix(id, entityNodePrefix); ok {
		_, entity, _ = strings.Cut(entity, ":")
		switch entityLife(entity, p.types[id]) {
		case "":
			return p.through(p.containers[id], seen)
		case InfraService:
			return []lastingPlace{{id, placeIsService}}
		case InfraWorkload:
			return []lastingPlace{{id, placeIsWorkload}}
		}
	}
	return []lastingPlace{{id, placeIsInfrastructure}}
}

func (p lastingPlaces) through(ids []string, seen map[string]bool) []lastingPlace {
	var out []lastingPlace
	for _, id := range ids {
		out = append(out, p.of(id, seen)...)
	}
	return out
}

// entityLife is what a provider's entity is as a place: InfraService,
// InfraWorkload, InfraHost for any other that lasts, or "" for an instance the
// next restart replaces. Its ID says, as Dynatrace's (SERVICE-1A2B) and
// AppDynamics' (tier:12) do, else its type.
func entityLife(id, kind string) string {
	if i := strings.LastIndex(id, "-"); i > 0 && kind == "" {
		kind = id[:i]
	} else if i := strings.Index(id, ":"); i > 0 && kind == "" {
		kind = id[:i]
	}
	if place := entityPlace(id); place == InfraPod {
		return ""
	} else if place != "" {
		return place
	}
	switch strings.ToUpper(kind) {
	case "SERVICE", "TIER", "APPLICATION":
		return InfraService
	case "PROCESS_GROUP", "CLOUD_APPLICATION", "CONTAINER_GROUP", "DEPLOYMENT", "STATEFULSET", "DAEMONSET", "BUSINESS_TRANSACTION":
		return InfraWorkload
	case "PROCESS_GROUP_INSTANCE", "PROCESS", "CONTAINER", "CONTAINER_GROUP_INSTANCE", "NODE", "POD", "SERVICE_INSTANCE", "KUBERNETES_POD", "K8S_POD", "CLOUD_APPLICATION_INSTANCE":
		return ""
	}
	return InfraHost
}

// lastingSeries is a series without what differs between runs that measured the
// same: its labels' digest, its source, its dataset and the thing an event was
// about.
func lastingSeries(id string) string {
	parts := strings.Split(id, "/")
	switch {
	case parts[0] == "monitor" && len(parts) >= 5:
		// monitor/<pack>/<source>/<metric>/<digest>
		parts = append([]string{parts[0], parts[1]}, parts[3:len(parts)-1]...)
	case parts[0] == "imported" && len(parts) >= 4:
		// imported/<dataset>/<metric>/<digest>
		parts = append([]string{parts[0]}, parts[2:len(parts)-1]...)
	case parts[0] == SeriesEvent && len(parts) >= 4:
		// event/<source>/<entity>/<kind>
		parts = []string{parts[0], parts[len(parts)-1]}
	}
	return strings.Join(parts, "/")
}

// MeasuredCauses is what an analysis could have found and what showed the causes
// it did: without it, a cause that is not among the hypotheses cannot be told from
// one nobody looked for.
type MeasuredCauses struct {
	// Run is the test analyzed, and Baseline the one it was compared with, if any.
	Run      string `json:"run,omitempty"`
	Baseline string `json:"baseline,omitempty"`
	// Signatures could be judged for every symptom they can explain, or, when
	// they can explain none of those there were, had their evidence measured.
	Signatures []string `json:"signatures"`
	// Loci are the keys of what kind of evidence was judged at which place and
	// against what, and LociCut says there were more. LociUnknown says the
	// analysis did not record them.
	Loci        []string `json:"loci,omitempty"`
	LociCut     bool     `json:"loci_cut,omitempty"`
	LociUnknown bool     `json:"loci_unknown,omitempty"`
	// HypothesesCut says more causes were found, or may have been, than are listed.
	HypothesesCut bool `json:"hypotheses_cut,omitempty"`
	// Beside are the keys of the causes that evidence of those found would name in
	// its other places: two databases behind one symptom are one cause, keyed by
	// the one that moved more.
	Beside []string `json:"beside,omitempty"`
	// Shown is what showed each cause found, by its key.
	Shown map[string][]CauseEvidence `json:"shown,omitempty"`
}

// CauseEvidence is one kind of evidence that showed a cause where it is, and the
// anomaly scope it was judged in, or causeHeld.
type CauseEvidence struct {
	Kind  string `json:"kind,omitempty"`
	Scope string `json:"scope"`
}

// causeHeld is the scope of evidence that stayed at its limit, without a change.
const causeHeld = "held"

// Why an analysis could not have found a cause that another one did.
const (
	// CauseNotMeasured: not all the evidence that showed it was judged there.
	CauseNotMeasured = "not_measured"
	// CauseBeside: a cause found has evidence there too, though it is keyed by
	// another place.
	CauseBeside = "beside_another"
	// CauseOtherBaseline: it showed against a baseline run, and this analysis had
	// none or another, which may have the cause itself.
	CauseOtherBaseline = "other_baseline"
)

// Missed says why an analysis could not have found the cause another one, by,
// did, or "" when it could: only then does the cause's absence say anything. It
// could when it judged every kind of evidence that showed the cause, where it
// was, against the same: what changed within a run by that run, and what differed
// from a baseline run by the same baseline. The baseline itself is what the other
// was compared with, so what it judged of its own run is enough.
func (m MeasuredCauses) Missed(by MeasuredCauses, key, signature, locus string) string {
	if slices.Contains(m.Beside, key) {
		return CauseBeside
	}
	shown := by.Shown[key]
	if m.HypothesesCut || len(shown) == 0 || !slices.Contains(m.Signatures, signature) {
		return CauseNotMeasured
	}
	reference := m.Run != "" && m.Run == by.Baseline
	for _, e := range shown {
		if e.Scope == ScopeLoad && !reference && (m.Baseline == "" || m.Baseline != by.Baseline) {
			return CauseOtherBaseline
		}
	}
	if strings.HasPrefix(locus, CauseLocusChange) {
		return ""
	}
	for _, e := range shown {
		scopes := []string{e.Scope}
		if e.Scope == ScopeLoad && reference {
			scopes = []string{ScopeTime, ScopeLoad, ScopeLevel}
		}
		if m.LociUnknown || !slices.ContainsFunc(scopes, func(scope string) bool { return slices.Contains(m.Loci, locusKey(e.Kind, scope, locus)) }) {
			return CauseNotMeasured
		}
	}
	return ""
}

// causeStages begin the details of the stage_skipped limitations of what causes
// are found by.
var causeStages = []string{"detection:", "state evidence and load response:", "load response:", "graph:", "hypotheses:", "temporal evidence:"}

// interrupted reports whether the budget ran out before every cause was looked for.
func (a *Assessment) interrupted() bool {
	return slices.ContainsFunc(a.Limitations, func(l Limitation) bool {
		return l.Code == LimitationStageSkipped && slices.ContainsFunc(causeStages, func(stage string) bool { return strings.HasPrefix(l.Detail, stage) })
	})
}

// MeasureCauses says which causes an analysis could have found, from what it
// judged, and what showed those it found.
func MeasureCauses(a *Assessment, input AnalysisInput) MeasuredCauses {
	out := MeasuredCauses{Signatures: []string{}}
	if a == nil || a.Detection.Status == DetectionUnavailable || a.Detection.Status == DetectionSkipped {
		return out
	}
	if input.Detection.Baseline != nil {
		out.Baseline = input.Detection.Baseline.TestID
	}
	out.HypothesesCut = a.HypothesesLeftOut()
	places, loci, kinds := newLastingPlaces(a.Graph, input.Graph.DeviceCohorts), map[string]bool{}, map[string]bool{}
	pressed := map[string]bool{}
	for _, e := range a.StateEvidence {
		pressed[e.Series] = true
	}
	// where are the places a series says something of.
	where := func(s Series) []string {
		var out []string
		for _, place := range places.all(seriesNodes(s)) {
			out = append(out, place.id)
		}
		if len(out) == 0 {
			out = []string{causeLocusSeries + lastingSeries(s.ID)}
		}
		return out
	}
	evidence := map[string]Series{}
	for _, s := range input.Detection.Series {
		cut := len(a.Detection.Judged.cut[s.ID]) > 0
		// What a dropped change had for a cause was not looked for.
		out.HypothesesCut = out.HypothesesCut || cut && s.role() == RoleSymptom
		kind := measures(s)
		if s.role() != RoleCause || kind == "" || !deviceEvidence(s, kind) {
			continue
		}
		evidence[s.ID] = s
		var scopes []string
		for _, scope := range []string{ScopeTime, ScopeLoad, ScopeLevel} {
			if !cut && a.Detection.Judged.Judged(scope, s.ID) {
				scopes = append(scopes, scope)
			}
		}
		if len(scopes) > 0 || pressed[s.ID] {
			scopes = append(scopes, causeHeld)
		}
		for _, scope := range scopes {
			kinds[kind] = true
			for _, place := range where(s) {
				loci[locusKey(kind, scope, place)] = true
			}
		}
	}
	out.Shown, out.Beside = a.shownCauses(evidence, where)
	if a.interrupted() {
		return out
	}
	out.Signatures = measuredSignatures(a, func(sig signatures.Signature) bool {
		if sig.Name == signatures.ChangeIntroduced.Name {
			return input.Detection.Baseline != nil
		}
		measured := func(kind string) bool { return kinds[kind] }
		if sig.RequiresAll {
			return len(sig.Required) > 0 && !slices.ContainsFunc(sig.Required, func(kind string) bool { return !kinds[kind] })
		}
		return slices.ContainsFunc(sig.Required, measured)
	})
	for key := range loci {
		out.Loci = append(out.Loci, key)
	}
	slices.Sort(out.Loci)
	if len(out.Loci) > MaxMeasuredLoci {
		out.Loci, out.LociCut = out.Loci[:MaxMeasuredLoci], true
	}
	return out
}

// shownCauses is what showed each hypothesis's cause at its locus: the changes of
// the kinds its signature is known by or, without any, what stayed at its limit.
// where are the places a series says something of; beside are the keys its
// causes would have at those of the rest of their evidence.
func (a *Assessment) shownCauses(series map[string]Series, where func(Series) []string) (shown map[string][]CauseEvidence, beside []string) {
	required := map[string][]string{}
	for _, sig := range signatures.All() {
		required[sig.Name] = sig.Required
	}
	out := map[string][]CauseEvidence{}
	for _, h := range a.Hypotheses {
		if h.CauseKey == "" {
			continue
		}
		if h.Signature == signatures.ChangeIntroduced.Name {
			out[h.CauseKey] = []CauseEvidence{{Scope: ScopeLoad}}
			continue
		}
		var found []CauseEvidence
		add := func(id, scope string) {
			s, ok := series[id]
			kind := measures(s)
			if !ok || !slices.Contains(required[h.Signature], kind) {
				return
			}
			if places := where(s); !slices.Contains(places, h.CauseLocus) {
				for _, place := range places {
					beside = append(beside, CauseKey(h.Signature, place))
				}
			} else {
				found = append(found, CauseEvidence{kind, scope})
			}
		}
		for _, x := range a.Anomalies {
			if slices.ContainsFunc(h.Chain, func(step ChainStep) bool { return step.From == x.ID }) {
				add(x.Series, x.Scope)
			}
		}
		if len(found) == 0 {
			scope := causeHeld
			if h.Signature == signatures.CapacityLimit.Name {
				scope = ScopeLevel
			}
			for _, e := range a.StateEvidence {
				if slices.Contains(h.States, e.ID) {
					add(e.Series, scope)
				}
			}
		}
		found = append(found, out[h.CauseKey]...)
		slices.SortFunc(found, func(x, y CauseEvidence) int {
			return cmp.Or(cmp.Compare(x.Kind, y.Kind), cmp.Compare(x.Scope, y.Scope))
		})
		if found = slices.Compact(found); len(found) > 0 {
			out[h.CauseKey] = found
		}
	}
	return out, uniqueSorted(beside)
}

// MeasuredCausesOf says which signatures a stored analysis that did not record
// it could judge, from its verdicts. Where it measured is not known.
func MeasuredCausesOf(a *Assessment) MeasuredCauses {
	out := MeasuredCauses{Signatures: []string{}, LociUnknown: true}
	if a != nil {
		out.HypothesesCut = a.HypothesesLeftOut()
		if !a.interrupted() {
			out.Signatures = measuredSignatures(a, func(signatures.Signature) bool { return false })
		}
	}
	return out
}

// HypothesesLeftOut reports whether more hypotheses were made than are listed, for
// their number or for the assessment's size.
func (a *Assessment) HypothesesLeftOut() bool {
	return a.HypothesesCut > 0 || slices.ContainsFunc(a.Limitations, func(l Limitation) bool { return l.Code == LimitationHypothesesTruncated })
}

// measuredSignatures are the signatures no symptom lacked the evidence for:
// those judged for one, and otherwise those whose evidence was measured.
func measuredSignatures(a *Assessment, measured func(signatures.Signature) bool) []string {
	judged, missing := map[string]bool{}, map[string]bool{}
	for _, symptom := range a.Verdicts {
		for _, v := range symptom.Signatures {
			if v.Verdict == signatures.MissingEvidence {
				missing[v.Signature] = true
			} else {
				judged[v.Signature] = true
			}
		}
	}
	out := []string{}
	for _, sig := range signatures.All() {
		// Only the baseline comparison judges what changed since it.
		if sig.Name == signatures.ChangeIntroduced.Name && measured(sig) || !missing[sig.Name] && (judged[sig.Name] || measured(sig)) {
			out = append(out, sig.Name)
		}
	}
	return out
}
