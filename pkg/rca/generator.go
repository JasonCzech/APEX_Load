package rca

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// SeriesGenerator is a load generator's own resource use from the run's
// archived samples: generator/<target>/<metric>.
const SeriesGenerator = "generator"

// The generators' node, which every transaction is driven by and which
// contains each generator, and the name their pooled series carry.
const (
	NodeGenerator    = "generator"
	GeneratorsNodeID = "generators"
	AllGenerators    = "all generators"
	// EdgeDrivenBy links a transaction to the generators that ran it.
	EdgeDrivenBy        = "driven_by"
	ProvenanceGenerator = "generator_samples"
)

// GeneratorNodeID is one load generator's node.
func GeneratorNodeID(target string) string { return NodeGenerator + ":" + target }

// SeriesContinuity prefixes the event series of what the run itself went
// through: controller failovers and VUsers started again.
const SeriesContinuity = SeriesEvent + "/continuity/"

// EvidenceRunEvent is a reference to such an event.
const EvidenceRunEvent = "run_event"

// SeriesGeneratorRefusals is the share of requests the generators' own limits
// refused or closed, over all of them.
const SeriesGeneratorRefusals = "refused_requests_pct"

const (
	// MaxGenerators bounds the generators whose samples become series: those
	// closest to a limit.
	MaxGenerators = 50
	// GeneratorPressureShare of a validity limit is how high a generator's use
	// must rise to be a cause: from 20% to 40% CPU slows nothing.
	GeneratorPressureShare = 0.8
	// GeneratorPacketRate is that for packets dropped or sent again, per
	// second.
	GeneratorPacketRate = 10
	// maxSlightGenerators bounds the reasons that name rises below that.
	maxSlightGenerators = 3
)

// GeneratorMetric is one use of a load generator's resources.
type GeneratorMetric struct {
	Name, Unit string
	// Limit is where validity finds a generator suspect, 0 when it has no
	// such rule, and Pressing how high the use must be to be a cause.
	Limit, Pressing float64
	// Shared says the host or the network the generator shares with others
	// can move it.
	Shared bool
}

// GeneratorMetrics are the uses read from a generator's samples.
var GeneratorMetrics = func() []GeneratorMetric {
	limited := func(name string, limit float64) GeneratorMetric {
		return GeneratorMetric{Name: name, Unit: "%", Limit: limit, Pressing: limit * GeneratorPressureShare}
	}
	r := DefaultValidityRules
	return []GeneratorMetric{
		limited("cpu_pct", r.CPUPct), limited("memory_pct", r.MemoryPct), limited("gc_pause_pct", r.GCPausePct), limited("ephemeral_port_pct", r.PortPct),
		limited("steal_pct", r.StealPct), limited("throttled_pct", r.ThrottledFraction*100),
		{Name: "net_drops", Unit: "1/s", Pressing: GeneratorPacketRate, Shared: true}, {Name: "retransmits", Unit: "1/s", Pressing: GeneratorPacketRate, Shared: true},
	}
}()

// generatorFit is how far a change on the load generators can explain a
// symptom, of a run that generators of them drove. A generator that is short
// of something slows what it runs at once, and no longer once it is not.
func generatorFit(a, symptom Anomaly, s Series, generators int) dependencyFit {
	if s.Kind == SeriesEvent {
		return dependencyFit{ceiling: ConfidenceLow, reason: "the run went through this event, but nothing shows how it reached the symptom"}
	}
	if a.End.Before(symptom.Onset.Add(-a.OnsetUncertainty - symptom.OnsetUncertainty)) {
		return dependencyFit{slight: true, reason: fmt.Sprintf("%s was back to normal %s before the symptom began", s.ID, symptom.Onset.Sub(a.End).Round(time.Second))}
	}
	if strings.HasSuffix(s.ID, "/"+SeriesGeneratorRefusals) {
		// The generators refused these requests themselves.
		return dependencyFit{ceiling: ConfidenceHigh}
	}
	name := strings.TrimPrefix(s.ID, SeriesGenerator+"/")
	target, metric := name, name
	if i := strings.LastIndex(name, "/"); i >= 0 {
		target, metric = name[:i], name[i+1:]
	}
	i := slices.IndexFunc(GeneratorMetrics, func(m GeneratorMetric) bool { return m.Name == metric })
	if i < 0 {
		return dependencyFit{ceiling: ConfidenceMedium, reason: s.ID + " has no known limit"}
	}
	m := GeneratorMetrics[i]
	if reached := a.from + a.Effect; reached < m.Pressing {
		return dependencyFit{slight: true, reason: fmt.Sprintf("%s of %s only reached %s, below the %s that can slow a run", metric, target, amount(reached, m.Unit), amount(m.Pressing, m.Unit))}
	}
	switch {
	case m.Shared:
		return dependencyFit{ceiling: ConfidenceMedium, reason: metric + " of " + target + " counts its whole host's packets, and the network or the system can cause it too"}
	case generators > 1:
		return dependencyFit{ceiling: ConfidenceMedium, reason: "the run had several load generators, and its results do not say which of them the symptom came through"}
	}
	return dependencyFit{ceiling: ConfidenceHigh}
}

func amount(value float64, unit string) string {
	if unit == "%" {
		return fmt.Sprintf("%.0f%%", value)
	}
	return fmt.Sprintf("%.0f/s", value)
}

// aboutSystem reports whether a signature names something in the system under
// test that was measured: a run whose only evidence is of its generators, or a
// provider's events, has not been shown what its system did.
func aboutSystem(signature string) bool {
	return signature != signatures.ProviderEvent.Name && signature != signatures.LoadGenerator.Name
}

// ConfidenceCap says why a hypothesis is less certain than its evidence
// allows. Window is the stretch of the symptom's time it comes from, absent
// when it holds for the whole run.
type ConfidenceCap struct {
	Reason string     `json:"reason"`
	Window *TimeRange `json:"window,omitempty"`
}

// validityDoubt is a reason not to trust the run: verdict at some time, or
// throughout.
type validityDoubt struct {
	TimeRange
	verdict string
	rules   []string
	// others is the verdict without what is the generators' own trouble, which
	// makes a hypothesis about them more likely, not less.
	others string
}

// generatorTrouble reports whether a rule says that a load generator could not
// carry its load, rather than that evidence was lost.
func generatorTrouble(rule string) bool {
	switch rule {
	case RuleDroppedResults, RuleDataExhausted, RuleGeneratorStatsMissing, RuleEvidenceIncomplete, RuleNoIntervals:
		return false
	}
	return true
}

// doubt records an interval that was not trustworthy, joined to the last when
// it goes on from it.
func (v *Validity) doubt(from, to time.Time, verdict string, findings []ValidityFinding) {
	d := validityDoubt{TimeRange: TimeRange{Start: from, End: to}, verdict: verdict, others: ValidityValid}
	for _, f := range findings {
		if f.Rule == RuleGeneratorStatsMissing {
			continue
		}
		d.rules = append(d.rules, f.Rule)
		if !generatorTrouble(f.Rule) {
			d.others = worseVerdict(d.others, ruleVerdict(f.Rule))
		}
	}
	d.rules = uniqueSorted(d.rules)
	if n := len(v.doubts); n > 0 {
		if last := &v.doubts[n-1]; !from.After(last.End) && last.verdict == verdict && last.others == d.others && slices.Equal(last.rules, d.rules) {
			last.End = to
			return
		}
	}
	v.doubts = append(v.doubts, d)
}

// doubtAll records a reason that holds for the whole run.
func (v *Validity) doubtAll(verdict, rule string) {
	if v.runWide.verdict == "" || ValidityRank(verdict) > ValidityRank(v.runWide.verdict) {
		v.runWide.verdict = verdict
	}
	v.runWide.rules = uniqueSorted(append(v.runWide.rules, rule))
}

// doubtDuring is what the generators' verdict takes from a symptom: the
// ceiling on the confidence of its causes, and why. generator asks for a
// hypothesis about the load generators themselves. byGenerator says the
// ceiling comes from their trouble in the symptom's own time.
func (v *Validity) doubtDuring(symptom Anomaly, generator bool) (ceiling string, reason ConfidenceCap, byGenerator bool) {
	ceiling = ConfidenceHigh
	if v == nil {
		return ceiling, reason, false
	}
	of := func(verdict string) string {
		switch verdict {
		case "", ValidityValid:
			return ConfidenceHigh
		case ValidityInvalid:
			return ConfidenceLow
		}
		return ConfidenceMedium
	}
	whole := v.runWide
	if !v.assessed {
		// A verdict from elsewhere says nothing of when.
		whole = validityDoubt{verdict: v.Verdict, rules: v.Reasons}
	}
	if ceiling = of(whole.verdict); ceiling != ConfidenceHigh {
		why := ""
		if len(whole.rules) > 0 {
			why = " (" + strings.Join(whole.rules, ", ") + ")"
		}
		reason.Reason = "the run is " + whole.verdict + why + " throughout, so its symptoms may come from the load generators or lost evidence rather than the system"
		if whole.verdict == ValidityUnknown {
			reason.Reason = "the run's validity is unknown" + why + ", so its symptoms may partly come from the load generators"
		}
	}
	from := symptom.Onset.Add(-symptom.OnsetUncertainty)
	var during validityDoubt
	for _, d := range v.doubts {
		if d.End.Before(from) || !d.Start.Before(symptom.End) {
			continue
		}
		verdict := d.verdict
		if generator {
			verdict = d.others
		}
		if of(verdict) == ConfidenceHigh {
			continue
		}
		byGenerator = byGenerator || slices.ContainsFunc(d.rules, generatorTrouble)
		if during.verdict == "" {
			during.Start, during.verdict = d.Start, verdict
		}
		during.End, during.verdict = d.End, worseVerdict(during.verdict, verdict)
		during.rules = uniqueSorted(append(slices.Clone(during.rules), d.rules...))
	}
	if c := of(during.verdict); c != ConfidenceHigh && confidenceOrder(c) >= confidenceOrder(ceiling) {
		ceiling = c
		reason = ConfidenceCap{Window: &TimeRange{Start: during.Start, End: during.End}, Reason: fmt.Sprintf("the run was %s from %s to %s (%s), during the symptom, so it may come from the load generators rather than the system",
			during.verdict, during.Start.UTC().Format(time.TimeOnly), during.End.UTC().Format(time.TimeOnly), strings.Join(during.rules, ", "))}
	}
	return ceiling, reason, byGenerator
}

// capByValidity lowers what a hypothesis for one symptom may claim, and
// records what its own evidence earned for the ranking.
func (h *Hypothesis) capByValidity(v *Validity, symptom Anomaly) {
	h.earned = h.Confidence
	ceiling, reason, byGenerator := v.doubtDuring(symptom, h.Signature == signatures.LoadGenerator.Name)
	h.doubted = byGenerator
	if confidenceOrder(h.Confidence) >= confidenceOrder(ceiling) {
		return
	}
	h.Confidence, h.ConfidenceCap = ceiling, &reason
	h.ConfidenceReasons = append(h.ConfidenceReasons, reason.Reason)
}

// validityCapLimitation says that validity capped some of the hypotheses.
func validityCapLimitation(hypotheses []Hypothesis) (Limitation, bool) {
	whole, during := "", 0
	for _, h := range hypotheses {
		switch {
		case h.ConfidenceCap == nil:
		case h.ConfidenceCap.Window == nil:
			whole = h.ConfidenceCap.Reason
		default:
			during++
		}
	}
	var details []string
	if whole != "" {
		details = append(details, whole)
	}
	if during > 0 {
		details = append(details, fmt.Sprintf("%d of %d hypotheses explain symptoms seen while the run was suspect or invalid, and are less certain for it", during, len(hypotheses)))
	}
	return Limitation{Code: LimitationValidityCapsConfidence, Detail: strings.Join(details, "; ")}, len(details) > 0
}

// overlapping names the validity anomalies seen during a symptom while no
// generator was in trouble.
func (v *Validity) overlapping(symptom Anomaly) []string {
	if v == nil || slices.ContainsFunc(v.doubts, func(d validityDoubt) bool { return !d.End.Before(symptom.Onset) && d.Start.Before(symptom.End) }) {
		return nil
	}
	var names []string
	for _, a := range v.Anomalies {
		if a.End.After(symptom.Onset) && a.Start.Before(symptom.End) {
			names = append(names, a.Kind)
		}
	}
	return uniqueSorted(names)
}
