package rca

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// EvalTarget is something a trial's fault is known to change.
type EvalTarget struct {
	// Entity is a graph node's ID, or the entity ID that ends one, as a
	// target_entity is: a transaction's name, or a provider's entity.
	Entity string `json:"entity"`
	// Role is symptom for what the run's users saw of it, cause for what the
	// fault acted on.
	Role string `json:"role"`
}

// OnsetRate is how many onsets were found in the time judged. Series change
// together, so their count has no simple interval, and none is given.
type OnsetRate struct {
	Trials      int     `json:"trials"`
	Onsets      int     `json:"onsets"`
	SeriesHours float64 `json:"series_hours"`
	// PerSeriesHour is Onsets over SeriesHours.
	PerSeriesHour float64 `json:"per_series_hour"`
}

// FalseOnsets are the changes found where nothing had been injected: at any
// time in a healthy control, and before the fault in a fault trial. All of them
// are counted, then the symptoms and the causes apart, and the two places. Each
// is absent when no time was judged. Changes set aside as chance are not
// counted, nor are those against the load (scope level), which are not tested
// over time.
type FalseOnsets struct {
	All             *OnsetRate `json:"all,omitempty"`
	Symptom         *OnsetRate `json:"symptom,omitempty"`
	Cause           *OnsetRate `json:"cause,omitempty"`
	HealthyControls *OnsetRate `json:"healthy_controls,omitempty"`
	BeforeFault     *OnsetRate `json:"before_fault,omitempty"`
}

// MissedOnsets are the fault trials in which none of the labelled targets of a
// role changed within OnsetTolerance of the fault's start.
type MissedOnsets struct {
	Symptom *Rate `json:"symptom,omitempty"`
	Cause   *Rate `json:"cause,omitempty"`
}

// onsetTally adds up an OnsetRate.
type onsetTally struct {
	trials, onsets int
	seconds        float64
}

func (t *onsetTally) add(onsets int, seconds float64) {
	if seconds <= 0 {
		return
	}
	t.trials, t.onsets, t.seconds = t.trials+1, t.onsets+onsets, t.seconds+seconds
}

func (t onsetTally) rate() *OnsetRate {
	if t.seconds <= 0 {
		return nil
	}
	hours := t.seconds / 3600
	return &OnsetRate{Trials: t.trials, Onsets: t.onsets, SeriesHours: round6(hours), PerSeriesHour: round6(float64(t.onsets) / hours)}
}

// detectionTally adds up what detection found and missed over trials.
type detectionTally struct {
	all, symptom, cause, healthy, before onsetTally
	// missed and labelled are, by role, the trials without an onset on a target
	// and those with a target.
	missed, labelled map[string]int
	unscorable       int
}

// detectionScorable reports whether an assessment lists every change detection
// found, and how long it judged. One cut to fit a size or a count loses changes
// no hypothesis cites, which would pass for fewer false onsets; an older one
// does not say how long it judged.
func detectionScorable(a Assessment) bool {
	return a.Detection.JudgedSeriesSeconds != nil && !slices.ContainsFunc(a.Limitations, func(l Limitation) bool {
		return l.Code == LimitationAssessmentTrimmed || l.Code == LimitationAnomaliesTruncated
	})
}

// add scores one trial's detection.
func (d *detectionTally) add(t EvalTrial, a Assessment) {
	if !detectionScorable(a) {
		d.unscorable++
		return
	}
	healthy := t.Class == HealthyClass
	began := t.began()
	onsets, seconds := map[string]int{}, map[string]float64{}
	for _, j := range a.Detection.JudgedSeriesSeconds {
		if healthy {
			seconds[j.Role] += j.Seconds
		} else {
			seconds[j.Role] += j.before(began)
		}
	}
	for _, x := range a.Anomalies {
		if !x.FDRRejected && x.Scope != ScopeLevel && (healthy || x.Onset.Add(x.OnsetUncertainty).Before(began)) {
			onsets[x.Role]++
		}
	}
	symptoms, causes := onsets[RoleSymptom], onsets[RoleCause]
	total, judged := symptoms+causes, seconds[RoleSymptom]+seconds[RoleCause]
	d.symptom.add(symptoms, seconds[RoleSymptom])
	d.cause.add(causes, seconds[RoleCause])
	d.all.add(total, judged)
	if healthy {
		d.healthy.add(total, judged)
		return
	}
	d.before.add(total, judged)
	for _, role := range []string{RoleSymptom, RoleCause} {
		targets := t.targetsOf(role)
		if len(targets) == 0 {
			continue
		}
		if d.labelled == nil {
			d.missed, d.labelled = map[string]int{}, map[string]int{}
		}
		d.labelled[role]++
		if !slices.ContainsFunc(targets, func(s EvalSignature) bool { return changed(a, role, s) }) {
			d.missed[role]++
		}
	}
}

func (d detectionTally) falseOnsets() FalseOnsets {
	return FalseOnsets{All: d.all.rate(), Symptom: d.symptom.rate(), Cause: d.cause.rate(), HealthyControls: d.healthy.rate(), BeforeFault: d.before.rate()}
}

func (d detectionTally) missedOnsets() MissedOnsets {
	return MissedOnsets{Symptom: optionalRate(d.missed[RoleSymptom], d.labelled[RoleSymptom]), Cause: optionalRate(d.missed[RoleCause], d.labelled[RoleCause])}
}

// began is when the first of a fault trial's faults did.
func (t EvalTrial) began() time.Time {
	var first time.Time
	if t.FaultStart != nil {
		first = *t.FaultStart
	}
	for _, s := range t.ExpectedSignatures {
		if s.FaultStart != nil && (first.IsZero() || s.FaultStart.Before(first)) {
			first = *s.FaultStart
		}
	}
	return first
}

// targetsOf are what a fault trial's label says changed, with when: its targets
// of a role, and what its roots are about, which are causes.
func (t EvalTrial) targetsOf(role string) []EvalSignature {
	var out []EvalSignature
	for _, target := range t.Targets {
		if target.Role == role {
			start := t.began()
			out = append(out, EvalSignature{TargetEntity: target.Entity, FaultStart: &start})
		}
	}
	if role == RoleCause {
		for _, s := range t.expected(EvalRoleRoot) {
			if s.TargetEntity != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// changed reports whether something of a target may have begun to change within
// OnsetTolerance of the fault's start, given how surely its onset is known.
// A bend against the load begins where a load level does, whatever the fault did,
// so it is no more a detection than it is a false onset.
func changed(a Assessment, role string, target EvalSignature) bool {
	from, to := *target.FaultStart, target.FaultStart.Add(OnsetTolerance)
	return slices.ContainsFunc(a.Anomalies, func(x Anomaly) bool {
		if x.Role != role || x.FDRRejected || x.Scope == ScopeLevel || x.Onset.Add(x.OnsetUncertainty).Before(from) || x.Onset.Add(-x.OnsetUncertainty).After(to) {
			return false
		}
		return slices.ContainsFunc(seriesNodes(Series{ID: x.Series, Nodes: x.Nodes}), func(node string) bool {
			return IsEntity(node, target.TargetEntity) || IsEntity(a.Graph.Resolve(node), target.TargetEntity)
		})
	})
}

// IsEntity reports whether a node is an entity: by its whole ID, by the entity
// ID that ends it, or as a pod of the workload the entity is. A label is written
// before the pods are, and every restart renames them.
func IsEntity(node, entity string) bool {
	if node == entity || strings.HasSuffix(node, ":"+entity) {
		return true
	}
	workload, isWorkload := strings.CutPrefix(entity, InfraWorkload+":")
	pod, isPod := strings.CutPrefix(node, InfraPod+":")
	suffix, named := strings.CutPrefix(pod, workload+"-")
	return isWorkload && isPod && named && podSuffix.MatchString(suffix)
}

// podSuffix is what Kubernetes puts after a workload's name: a Deployment's
// template hash and five characters, a DaemonSet's five, or a StatefulSet's
// ordinal. The characters are those it generates names of.
var podSuffix = regexp.MustCompile(`^(?:(?:[bcdfghjklmnpqrstvwxz2456789]{1,10}-)?[bcdfghjklmnpqrstvwxz2456789]{5}|[0-9]+)$`)
