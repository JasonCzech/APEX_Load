package rca

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// Impact severities: how much what a hypothesis explains cost the run. They say
// nothing of how sure the hypothesis is.
const (
	// ImpactCritical: an SLA was breached, and at least ImpactCriticalSharePct of
	// what the run did meanwhile was affected, whether or not all of that has an SLA.
	ImpactCritical = "critical"
	// ImpactMajor: an SLA was breached.
	ImpactMajor = "major"
	// ImpactMinor: a material change without one, or an SLA that only warns.
	ImpactMinor = "minor"
	// ImpactInfo: neither.
	ImpactInfo = "info"
)

// Bounds and thresholds of an impact.
const (
	ImpactCriticalSharePct = 50.0
	// A change is material from ImpactMaterialPct of what it began at, or, for a
	// rate in percent, from ImpactMaterialPoints. One that began at nothing is.
	ImpactMaterialPct    = 10.0
	ImpactMaterialPoints = 1.0
	// MaxImpactNames are the names each part of an impact's reach lists.
	MaxImpactNames = 10
)

// What an impact's reach counts.
const (
	ImpactOfTransactions = "transactions"
	ImpactOfActions      = "actions"
)

// Impact is what a hypothesis's symptoms amounted to.
type Impact struct {
	Severity string `json:"severity"`
	// SeverityCapped says that the run was invalid, which leaves nothing above
	// minor.
	SeverityCapped bool `json:"severity_capped,omitempty"`
	// Symptom is the one of the hypothesis's Symptoms that Scope to ChangePct
	// are of: its ConfidenceSymptom.
	Symptom string `json:"symptom"`
	Scope   string `json:"scope,omitempty"`
	Unit    string `json:"unit,omitempty"`
	// Before and After are the anomaly's medians, and Change its Effect, in
	// Unit. ChangePct is Anomaly.ChangePct.
	Before    *float64 `json:"before,omitempty"`
	After     *float64 `json:"after,omitempty"`
	Change    *float64 `json:"change,omitempty"`
	ChangePct *float64 `json:"change_pct,omitempty"`
	// SLA is the breached limit that weighs most; absent without one.
	SLA *ImpactSLA `json:"sla,omitempty"`
	// Start and End span the symptoms, and Ongoing says that what ended last
	// had not recovered when its load level ended. Superseded says instead that a
	// larger change of the same series, which is none of the symptoms, began
	// then. All are absent when every symptom is a breach without a change.
	Start      *time.Time `json:"start,omitempty"`
	End        *time.Time `json:"end,omitempty"`
	Ongoing    bool       `json:"ongoing,omitempty"`
	Superseded bool       `json:"superseded,omitempty"`
	// Reach is how much of the run was affected; absent when that was not
	// judged, or when no transaction or action was.
	Reach *ImpactReach `json:"reach,omitempty"`
	// Devices are the mobile devices whose own measurements changed or that
	// missed a breached SLA, those that missed it most first.
	Devices *ImpactNames `json:"devices,omitempty"`
}

// ImpactSLA is a breached target and by how much it was.
type ImpactSLA struct {
	Target
	// Overshoot is how far Observed is on the wrong side of Threshold, in Unit,
	// and OvershootPct that of Threshold; the latter is absent for a limit in
	// percent, or of zero.
	Overshoot    *float64 `json:"overshoot,omitempty"`
	OvershootPct *float64 `json:"overshoot_pct,omitempty"`
}

// ImpactReach divides the run's transactions, or the actions of a run that
// authored none, over the impact's span (the steady run without one).
type ImpactReach struct {
	Of string `json:"of"`
	// SharePct is the affected ones' part of all of them that ran in the span,
	// where throughput that fell counts as what it was before; absent when not
	// every one's throughput is known.
	SharePct *float64    `json:"share_pct,omitempty"`
	Affected ImpactNames `json:"affected"`
	// Unaffected were judged the way the affected ones were and did not change.
	// Unjudged were not, so nothing is known of them. Otherwise changed or
	// breached a limit in the span without the hypothesis explaining it.
	Unaffected ImpactNames `json:"unaffected"`
	Unjudged   ImpactNames `json:"unjudged"`
	Otherwise  ImpactNames `json:"otherwise"`
}

// ImpactNames is how many there are and the first MaxImpactNames.
type ImpactNames struct {
	Count int      `json:"count"`
	Names []string `json:"names,omitempty"`
}

func impactNames(names []string) ImpactNames {
	return ImpactNames{Count: len(names), Names: slices.Clone(names[:min(len(names), MaxImpactNames)])}
}

// moved records what a series was and became.
func (a *Anomaly) moved(was, is float64) {
	a.from, a.Effect, a.ReferenceMedian, a.ObservedMedian = was, is-was, &was, &is
}

// percentScale is what turns a unit into percent, 0 for one that is no share.
func percentScale(unit string) float64 {
	switch unit {
	case "%":
		return 1
	case "ratio":
		return 100
	}
	return 0
}

// percentOf is a part of a whole in percent, nil when there is no whole.
func percentOf(part, whole float64) *float64 {
	pct := part / math.Abs(whole) * 100
	if whole == 0 || math.IsNaN(pct) || math.IsInf(pct, 0) {
		return nil
	}
	return &pct
}

// ChangePct is the change in percent of what the series was. There is none from
// zero or an unknown value, for a rate in percent, whose change is in points, and
// for a dispersion, whose middle did not move.
func (a Anomaly) ChangePct() *float64 {
	if a.ReferenceMedian == nil || a.Pattern == PatternDispersion || percentScale(a.Unit) > 0 {
		return nil
	}
	return percentOf(a.Effect, *a.ReferenceMedian)
}

// ForTheWorse reports whether a change of a result is one there is something to
// explain in: less throughput, or more of anything else. One whose direction is
// not known, or that breached a limit, is.
func (a Anomaly) ForTheWorse() bool {
	direction := a.Direction
	if direction == "" && a.Effect != 0 {
		direction = DirectionIncrease
		if a.Effect < 0 {
			direction = DirectionDecrease
		}
	}
	if direction == "" || len(a.Targets) > 0 {
		return true
	}
	_, _, metric := splitSeriesID(a.Series)
	return (direction == DirectionDecrease) == (metric == impactThroughput || metric == outputTokenRate)
}

// material reports whether a change is worth telling on its own.
func (a Anomaly) material() bool {
	size := math.Abs(a.Effect)
	if scale := percentScale(a.Unit); scale > 0 {
		return size*scale >= ImpactMaterialPoints
	}
	return a.ReferenceMedian == nil || size >= math.Abs(*a.ReferenceMedian)*ImpactMaterialPct/100
}

// NewImpactSLA measures a breached target.
func NewImpactSLA(t Target) ImpactSLA {
	t.Devices, t.MissedElsewhere = nil, 0
	out := ImpactSLA{Target: t}
	if t.Observed == nil {
		return out
	}
	over := *t.Observed - t.Threshold
	switch t.Comparator {
	case "gt", "gte":
		over = -over
	case "lt", "lte":
	default:
		return out
	}
	if over < 0 || math.IsNaN(over) || math.IsInf(over, 0) {
		return out
	}
	out.Overshoot = &over
	if percentScale(t.Unit) == 0 {
		out.OvershootPct = percentOf(over, t.Threshold)
	}
	return out
}

// weightiest is the breached target that says most of an impact: a failed one
// before a warning, one that is surely the symptom's before another group's,
// one of the primary symptom's, and then what is furthest past its limit.
func weightiest(targets []ImpactSLA, primary map[string]bool) *ImpactSLA {
	if len(targets) == 0 {
		return nil
	}
	first := func(is bool) int {
		if is {
			return 0
		}
		return 1
	}
	past := func(t ImpactSLA) float64 {
		if t.OvershootPct != nil {
			return *t.OvershootPct
		}
		return 0
	}
	out := slices.MinFunc(targets, func(x, y ImpactSLA) int {
		return cmp.Or(failuresFirst(x.Target, y.Target), cmp.Compare(first(!x.Ambiguous), first(!y.Ambiguous)), cmp.Compare(first(primary[x.ID]), first(primary[y.ID])),
			cmp.Compare(past(y), past(x)), cmp.Compare(x.ID, y.ID))
	})
	return &out
}

// ImpactOf is the impact of one of an assessment's hypotheses as far as its
// anomalies and targets tell it, without its reach: an assessment stored before
// engine v17 has no other.
func ImpactOf(a *Assessment, h Hypothesis) *Impact {
	out, _, _ := measureImpact(a, h)
	return out
}

func measureImpact(a *Assessment, h Hypothesis) (*Impact, []Anomaly, []Target) {
	if len(h.Symptoms) == 0 {
		return nil, nil, nil
	}
	out := &Impact{Symptom: h.Symptoms[0]}
	if slices.Contains(h.Symptoms, h.ConfidenceSymptom) {
		out.Symptom = h.ConfidenceSymptom
	}
	var changes []Anomaly
	var states, breached []Target
	for _, id := range h.Symptoms {
		if i := slices.IndexFunc(a.Anomalies, func(x Anomaly) bool { return x.ID == id }); i >= 0 {
			changes = append(changes, a.Anomalies[i])
			breached = append(breached, a.Anomalies[i].Targets...)
		} else if i := slices.IndexFunc(a.StateSymptoms, func(s StateSymptom) bool { return s.Target.ID == id }); i >= 0 {
			// It is in breach whichever group the target is of.
			state := a.StateSymptoms[i].Target
			state.Ambiguous = false
			states, breached = append(states, state), append(breached, state)
		}
	}
	if len(changes)+len(states) == 0 {
		return nil, nil, nil // Trimmed away.
	}
	primary, material := map[string]bool{out.Symptom: true}, false
	var last Anomaly
	for _, x := range changes {
		material = material || x.material()
		if out.Start == nil || x.Onset.Before(*out.Start) {
			out.Start = &x.Onset
		}
		if out.End == nil || x.End.After(*out.End) || x.End.Equal(*out.End) && x.outlook() > last.outlook() {
			last = x
			out.End = &last.End
		}
		if x.ID != out.Symptom {
			continue
		}
		out.Scope, out.Unit, out.Before, out.After, out.Change = x.Scope, x.Unit, x.ReferenceMedian, x.ObservedMedian, &x.Effect
		out.ChangePct = x.ChangePct()
		for _, t := range x.Targets {
			primary[t.ID] = true
		}
	}
	if out.End != nil {
		out.Ongoing, out.Superseded = last.outlook() == 2, last.outlook() == 1
	}
	slas := make([]ImpactSLA, 0, len(breached))
	for _, t := range breached {
		slas = append(slas, NewImpactSLA(t))
	}
	out.SLA = weightiest(slas, primary)
	if devices := impactDevices(changes, breached); len(devices) > 0 {
		names := impactNames(devices)
		out.Devices = &names
	}
	out.judge(material, a.Validity.Verdict)
	return out, changes, states
}

// outlook is how open an anomaly was at its end: 0 when it had recovered, 1 when
// a larger change took over, and 2 when its load level ended first.
func (a Anomaly) outlook() int {
	switch {
	case a.Recovered:
		return 0
	case a.Superseded:
		return 1
	}
	return 2
}

// judge is the severity of what is known of an impact.
func (i *Impact) judge(material bool, validity string) {
	switch {
	case i.SLA != nil && i.SLA.Status == TargetFail && !i.SLA.Ambiguous:
		i.Severity = ImpactMajor
		if i.Reach != nil && i.Reach.SharePct != nil && *i.Reach.SharePct >= ImpactCriticalSharePct {
			i.Severity = ImpactCritical
		}
	case i.SLA != nil || material:
		i.Severity = ImpactMinor
	default:
		i.Severity = ImpactInfo
	}
	if validity == ValidityInvalid && (i.Severity == ImpactCritical || i.Severity == ImpactMajor) {
		i.Severity, i.SeverityCapped = ImpactMinor, true
	}
}

// impactDevices are the devices a hypothesis's symptoms name.
func impactDevices(changes []Anomaly, breached []Target) []string {
	missed := map[string]int64{}
	for _, x := range changes {
		if of, name, _ := splitSeriesID(x.Series); of == SeriesDevice {
			missed[name] += 0
		}
	}
	for _, t := range breached {
		if t.DeviceLabel != "" {
			missed[t.DeviceLabel] += 0
		}
		for _, d := range t.Devices {
			missed[d.Label] = max(missed[d.Label], d.Missed)
		}
	}
	return slices.SortedFunc(maps.Keys(missed), func(x, y string) int {
		return cmp.Or(cmp.Compare(missed[y], missed[x]), strings.Compare(x, y))
	})
}

// splitSeriesID is what a run's own series measures: its dimension, the name of
// the thing, which may hold slashes, and the metric.
func splitSeriesID(id string) (of, name, metric string) {
	of, rest, _ := strings.Cut(id, "/")
	if i := strings.LastIndex(rest, "/"); i > 0 {
		return of, rest[:i], rest[i+1:]
	}
	return of, "", rest
}

// assessImpact gives every hypothesis its impact. The size, the SLA and what
// severity follows from them are read off the assessment and are always there;
// the reach is a stage of its own: linear in the points of the throughput
// series, once for each of at most MaxHypotheses.
func (a *Assessment) assessImpact(series []Series, targets []Target, budgeter *Budgeter) []Limitation {
	var reach *impactReacher
	skipped := 0
	for i := range a.Hypotheses {
		impact, changes, states := measureImpact(a, a.Hypotheses[i])
		a.Hypotheses[i].Impact = impact
		if impact == nil {
			continue
		}
		if budgeter.Exhausted() {
			skipped++
			continue
		}
		if reach == nil {
			reach = newImpactReacher(a, series, targets)
		}
		if impact.Reach = reach.of(changes, states); impact.Reach != nil {
			impact.SeverityCapped = false
			impact.judge(slices.ContainsFunc(changes, Anomaly.material), a.Validity.Verdict)
		}
	}
	if skipped == 0 {
		return nil
	}
	return []Limitation{{Code: LimitationStageSkipped, Detail: fmt.Sprintf("impact reach: the analysis budget ran out first, so how much of the run %d of %d hypotheses affected is not known", skipped, len(a.Hypotheses))}}
}

// impactThroughput is the metric that counts what completed.
const impactThroughput = "throughput"

// outputTokenRate is the metric of the tokens a model gave per second.
const outputTokenRate = "output_tokens_per_s"

// impactMember is one transaction or action and its series by metric.
type impactMember struct {
	name   string
	series map[string]*Series
}

// impactClass is one kind of member: nothing in it contains another of it that
// the run made by itself.
type impactClass struct {
	of      string
	members []impactMember
}

type impactReacher struct {
	a       *Assessment
	classes []impactClass
	// changed are the changes for the worse of each member, by series
	// dimension and name, and limits the evaluated targets on it.
	changed map[string][]Anomaly
	limits  map[string][]Target
	run     timeSpan
}

// newImpactReacher sorts what the run did into classes. Actions are symptoms
// only in a run that authored no transactions, whose transactions are then the
// automatic ones around whole iterations; and a transaction with the name of an
// action is the automatic one around that request. Either would count the same
// work twice.
func newImpactReacher(a *Assessment, series []Series, targets []Target) *impactReacher {
	r := &impactReacher{a: a, changed: map[string][]Anomaly{}, limits: map[string][]Target{}}
	members, actions := map[string]map[string]*Series{}, map[string]bool{}
	kinds := make(map[string]Series, len(series))
	for i := range series {
		s := &series[i]
		of, name, metric := splitSeriesID(s.ID)
		if of != NodeTransaction && of != NodeAction || name == "" {
			continue
		}
		kinds[s.ID] = *s
		if of == NodeAction {
			actions[name] = true
		}
		if s.role() != RoleSymptom {
			continue
		}
		key := of + "/" + name
		if members[key] == nil {
			members[key] = map[string]*Series{}
		}
		members[key][metric] = s
	}
	byClass := map[int][]impactMember{}
	const plainActions, childActions, aggregateActions, scriptTransactions, requestTransactions, all = 0, 1, 2, 3, 4, 5
	for _, key := range slices.Sorted(maps.Keys(members)) {
		of, name, _ := strings.Cut(key, "/")
		class := scriptTransactions
		switch {
		case of == NodeAction && strings.HasPrefix(name, "child:"):
			class = childActions
		case of == NodeAction && strings.HasPrefix(name, "aggregate:"):
			class = aggregateActions
		case of == NodeAction:
			class = plainActions
		case actions[name]:
			class = requestTransactions
		}
		byClass[class] = append(byClass[class], impactMember{name, members[key]})
	}
	for class := range all {
		if len(byClass[class]) > 0 {
			of := ImpactOfActions
			if class >= scriptTransactions {
				of = ImpactOfTransactions
			}
			r.classes = append(r.classes, impactClass{of, byClass[class]})
		}
	}
	for _, x := range a.Anomalies {
		if s, ok := kinds[x.Series]; ok && symptomKind(x, s) != "" {
			of, name, _ := splitSeriesID(x.Series)
			r.changed[of+"/"+name] = append(r.changed[of+"/"+name], x)
		}
	}
	for _, t := range targets {
		if t.breached() || t.Status == TargetPass {
			of, name, _ := splitSeriesID(t.SeriesID)
			r.limits[of+"/"+name] = append(r.limits[of+"/"+name], t)
		}
	}
	for i, l := range a.Detection.Levels {
		if i == 0 || l.Start.Before(r.run.from) {
			r.run.from = l.Start
		}
		r.run.to = latest(r.run.to, l.End)
	}
	return r
}

func (c impactClass) dimension() string {
	if c.of == ImpactOfActions {
		return NodeAction
	}
	return NodeTransaction
}

// of is how far symptoms reach, nil when they are of nothing that runs a number
// of times.
func (r *impactReacher) of(changes []Anomaly, states []Target) *ImpactReach {
	span, affected := timeSpan{}, map[string]bool{}
	type judgedAs struct{ scope, metric string }
	ways := map[judgedAs]bool{}
	for i, x := range changes {
		of, name, metric := splitSeriesID(x.Series)
		if of == NodeTransaction || of == NodeAction {
			affected[of+"/"+name] = true
			ways[judgedAs{x.Scope, metric}] = true
		}
		if i == 0 || x.Onset.Before(span.from) {
			span.from = x.Onset
		}
		span.to = latest(span.to, x.End)
	}
	for _, t := range states {
		of, name, _ := splitSeriesID(t.SeriesID)
		affected[of+"/"+name] = true
	}
	if len(changes) == 0 {
		span = r.run
	}
	at := slices.IndexFunc(r.classes, func(c impactClass) bool {
		return slices.ContainsFunc(c.members, func(m impactMember) bool { return affected[c.dimension()+"/"+m.name] })
	})
	if at < 0 {
		return nil
	}
	class := r.classes[at]
	var hit, still, unjudged, otherwise []string
	total, reached, known := 0.0, 0.0, true
	for _, m := range class.members {
		key := class.dimension() + "/" + m.name
		count, counted := m.completed(span, r.changed[key], r.a.Detection.Levels)
		known, total = known && counted, total+count
		switch {
		case affected[key]:
			hit, reached = append(hit, m.name), reached+count
		case slices.ContainsFunc(r.changed[key], func(x Anomaly) bool { return x.Onset.Before(span.to) && x.End.After(span.from) }),
			slices.ContainsFunc(r.limits[key], func(t Target) bool {
				return slices.ContainsFunc(r.a.StateSymptoms, func(s StateSymptom) bool { return s.Target.ID == t.ID })
			}):
			otherwise = append(otherwise, m.name)
		case len(changes) == 0:
			// A breach without a change is told by the limits others kept.
			if len(r.limits[key]) > 0 && !slices.ContainsFunc(r.limits[key], Target.breached) {
				still = append(still, m.name)
			} else {
				unjudged = append(unjudged, m.name)
			}
		default:
			judged := false
			for way := range ways {
				s := m.series[way.metric]
				if s == nil {
					continue // Nothing of it to judge: no tokens, say.
				}
				if judged = r.judged(way.scope, s.ID, span); !judged {
					break
				}
			}
			if judged {
				still = append(still, m.name)
			} else {
				unjudged = append(unjudged, m.name)
			}
		}
	}
	out := &ImpactReach{Of: class.of, Affected: impactNames(hit), Unaffected: impactNames(still), Unjudged: impactNames(unjudged), Otherwise: impactNames(otherwise)}
	if known && total > 0 {
		out.SharePct = percentOf(reached, total)
	}
	return out
}

// judged reports whether detection judged a series the way a symptom was.
func (r *impactReacher) judged(scope, series string, span timeSpan) bool {
	if scope == ScopeLevel {
		return r.a.Detection.Judged.Judged(ScopeLevel, series)
	}
	return r.a.Detection.Judged.JudgedThrough(scope, series, span.from, span.to, r.a.Detection.Levels, FlatMinJudged)
}

// completed is how many instances a member completed in a span, or while its
// throughput was down would have at the one it fell from, and whether that is known.
func (m impactMember) completed(span timeSpan, changes []Anomaly, levels []LoadLevel) (float64, bool) {
	s := m.series[impactThroughput]
	if s == nil {
		return 0, false
	}
	loadAt := func(at time.Time) LoadLevel {
		if i := slices.IndexFunc(levels, func(l LoadLevel) bool { return l.Holds(at) }); i >= 0 {
			return levels[i]
		}
		return LoadLevel{}
	}
	var highest LoadLevel
	for _, l := range levels {
		highest.VUsers, highest.Rate = max(highest.VUsers, l.VUsers), max(highest.Rate, l.Rate)
	}
	usual := func(from, to time.Time) float64 {
		out := 0.0
		for _, x := range changes {
			if x.Series != s.ID || x.ReferenceMedian == nil || x.Direction != DirectionDecrease || !x.Onset.Before(to) || !x.End.After(from) {
				continue
			}
			was := *x.ReferenceMedian
			if x.Scope == ScopeLevel {
				// What the loads before it predict of the highest one; a lower
				// load would have had its part of that.
				switch l := loadAt(from); {
				case l.VUsers > 0:
					was *= l.VUsers / highest.VUsers
				case l.Rate > 0:
					was *= l.Rate / highest.Rate
				default:
					continue
				}
			}
			out = max(out, was)
		}
		return out
	}
	count := 0.0
	for _, p := range s.Points {
		if p.At.Before(span.from) || !p.At.Before(span.to) || !usable(p) {
			continue
		}
		width := s.BucketAt(p.At)
		count += max(p.Value, usual(p.At, p.At.Add(width))) * width.Seconds()
	}
	return count, true
}
