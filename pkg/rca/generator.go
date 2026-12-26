package rca

import (
	"fmt"
	"slices"
	"sort"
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
	// GeneratorUseLookback is how far before a time a generator's use then is
	// read from, and GeneratorRiseShare of the pressing level how much it must
	// have risen, since then for a use that began long before, to be news.
	GeneratorUseLookback = time.Minute
	GeneratorRiseShare   = 0.1
	// GeneratorRefusedPct is the least rise of the share of requests the
	// generators refused, in points, that may be behind a slowdown or lost
	// throughput: less can only be a small part of it.
	GeneratorRefusedPct = 5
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
var GeneratorMetrics = generatorMetrics(DefaultValidityRules)

// generatorMetrics are those with the limits validity rules set.
func generatorMetrics(r ValidityRules) []GeneratorMetric {
	limited := func(name string, limit float64) GeneratorMetric {
		return GeneratorMetric{Name: name, Unit: "%", Limit: limit, Pressing: limit * GeneratorPressureShare}
	}
	return []GeneratorMetric{
		limited("cpu_pct", r.CPUPct), limited("memory_pct", r.MemoryPct), limited("gc_pause_pct", r.GCPausePct), limited("ephemeral_port_pct", r.PortPct),
		limited("steal_pct", r.StealPct), limited("throttled_pct", r.ThrottledFraction*100),
		{Name: "net_drops", Unit: "1/s", Pressing: GeneratorPacketRate, Shared: true}, {Name: "retransmits", Unit: "1/s", Pressing: GeneratorPacketRate, Shared: true},
	}
}

// generatorFit is how far a change on the load generators can explain a
// symptom, of a run that generators of them drove. A generator that is short
// of something slows what it runs at once, and no longer once it is not.
// What counts is its use as the symptom began, not what it came to later. It
// returns the change as dated by when the use got that high: the anomaly's own
// onset, unless it began before windowStart, which is then too early unless
// the use only passed the level since.
func generatorFit(a, symptom Anomaly, s Series, kind string, generators int, windowStart time.Time, params Params) (_ dependencyFit, dated Anomaly, early bool) {
	dated, early = a, a.Onset.Before(windowStart)
	fit := func(f dependencyFit) (dependencyFit, Anomaly, bool) { return f, dated, early }
	if s.Kind == SeriesEvent {
		return fit(dependencyFit{ceiling: ConfidenceLow, reason: "the run went through this event, but nothing shows how it reached the symptom"})
	}
	if a.End.Before(symptom.Onset.Add(-a.OnsetUncertainty - symptom.OnsetUncertainty)) {
		return fit(dependencyFit{slight: true, reason: fmt.Sprintf("%s was back to normal %s before the symptom began", s.ID, symptom.Onset.Sub(a.End).Round(time.Second))})
	}
	reached, known := useAround(s, symptom.Onset, a.OnsetUncertainty+symptom.OnsetUncertainty, params.Detect.ConfirmBuckets)
	if !known {
		reached = a.from + a.Effect
	}
	if strings.HasSuffix(s.ID, "/"+SeriesGeneratorRefusals) {
		// The generators refused these requests themselves.
		return fit(refusalFit(reached-a.from, symptom, kind))
	}
	name := strings.TrimPrefix(s.ID, SeriesGenerator+"/")
	target, metric := name, name
	if i := strings.LastIndex(name, "/"); i >= 0 {
		target, metric = name[:i], name[i+1:]
	}
	metrics := generatorMetrics(params.Validity)
	i := slices.IndexFunc(metrics, func(m GeneratorMetric) bool { return m.Name == metric })
	if i < 0 {
		return fit(dependencyFit{ceiling: ConfidenceMedium, reason: s.ID + " has no known limit"})
	}
	m := metrics[i]
	if reached < m.Pressing {
		return fit(dependencyFit{slight: true, reason: fmt.Sprintf("%s of %s was only at %s when the symptom began, below the %s that can slow a run", metric, target, amount(reached, m.Unit), amount(m.Pressing, m.Unit))})
	}
	if early {
		before, known := useBefore(s, windowStart, params.Detect.ConfirmBuckets)
		level := m.Pressing
		if before >= level && m.Limit > 0 && reached >= m.Limit {
			level = m.Limit
		}
		switch {
		case !known:
			return fit(dependencyFit{})
		case before < level && reached-before >= m.Pressing*GeneratorRiseShare:
			early = false
			dated.Onset = passed(s, level, windowStart, symptom.Onset, params.Detect.ConfirmBuckets)
		case m.Limit > 0 && reached >= m.Limit:
			// It went on at its limit, or came to it very slowly.
			early = false
			return fit(dependencyFit{ceiling: ConfidenceLow, reason: fmt.Sprintf("%s of %s was at %s when the symptom began, over its limit of %s, but already near it %s earlier", metric, target, amount(reached, m.Unit), amount(m.Limit, m.Unit), params.LeadMargin)})
		default:
			return fit(dependencyFit{})
		}
	} else if rose := usualDuring(s, a, symptom, reached, params.Detect.ConfirmBuckets) - a.from; rose < m.Pressing*GeneratorRiseShare {
		reason := fmt.Sprintf("%s of %s rose by only %s, to %s, when the symptom began", metric, target, amount(rose, m.Unit), amount(reached, m.Unit))
		if m.Limit > 0 && reached >= m.Limit {
			return fit(dependencyFit{ceiling: ConfidenceLow, reason: reason})
		}
		return fit(dependencyFit{slight: true, reason: reason})
	}
	switch {
	case m.Shared:
		return fit(dependencyFit{ceiling: ConfidenceMedium, reason: metric + " of " + target + " counts its whole host's packets, and the network or the system can cause it too"})
	case generators > 1:
		return fit(dependencyFit{ceiling: ConfidenceMedium, reason: "the run had several load generators, and its results do not say which of them the symptom came through"})
	case reached < m.Limit:
		return fit(dependencyFit{ceiling: ConfidenceMedium, reason: fmt.Sprintf("%s of %s was at %s when the symptom began, still within its limit of %s", metric, target, amount(reached, m.Unit), amount(m.Limit, m.Unit))})
	}
	return fit(dependencyFit{ceiling: ConfidenceHigh})
}

// refusalFit is how far requests the generators refused, by the points their
// share of all the run's requests rose, explain a symptom. They are failures
// themselves, so what is compared with a symptom of failures is how many of
// those it began with they are; how they slow the others is not measured.
func refusalFit(rise float64, symptom Anomaly, kind string) dependencyFit {
	if kind != signatures.KindErrors {
		fit := dependencyFit{ceiling: ConfidenceMedium, reason: "refused requests fail, and nothing measured shows that they slowed the others"}
		if rise < GeneratorRefusedPct {
			fit = dependencyFit{ceiling: ConfidenceLow, reason: fmt.Sprintf("the generators refused only %.1f%% more of the requests when the symptom began, and nothing measured shows that this slowed the others", rise)}
		}
		return fit
	}
	classes := symptom.onsetErrors
	if classes == nil {
		// None of its failures, at any time, may be a refusal, or they were
		// not told apart.
		classes = symptom.Errors
	}
	refused, unnamed, known := refusedShare(classes)
	reason := fmt.Sprintf("%.0f%% of the failures the symptom began with were requests the generators refused", refused*100)
	switch most := refused + unnamed; {
	case known && refused >= DependencyMaterialShare:
		return dependencyFit{ceiling: ConfidenceHigh}
	case known && most < DependencyMinShare:
		return dependencyFit{slight: true, reason: reason}
	case known && most < DependencyMaterialShare:
		return dependencyFit{ceiling: ConfidenceLow, reason: reason}
	}
	added := symptom.Effect
	if known {
		added = addedPoints(classes)
	}
	// The run's share says little of one transaction's: it may make many
	// requests, or be the only one refused, or not be refused at all.
	fit := dependencyFit{ceiling: ConfidenceMedium, reason: fmt.Sprintf("the generators refused %.1f%% more of all the run's requests when the symptom began and its failures rose by %.1f points, but what it failed with does not say whether that was why", rise, added)}
	if rise*DependencyAssumedCalls < added*DependencyMaterialShare {
		fit.ceiling = ConfidenceLow
	}
	return fit
}

// refusedShare is the part of a symptom's added failures that the generators'
// own limits caused, and the part whose text names no kind and may be more of
// them. It is not known where the failures were not told apart.
func refusedShare(classes []ErrorClassShare) (refused, unnamed float64, known bool) {
	total := addedPoints(classes)
	if total <= 0 {
		return 0, 0, false
	}
	for _, c := range classes {
		switch c.Class {
		case signatures.ErrorsResourceLimit:
			refused += max(c.DeltaPts, 0)
		case signatures.ErrorsOther:
			unnamed += max(c.DeltaPts, 0)
		}
	}
	return refused / total, unnamed / total, true
}

// useAround is the highest use a series held for n (DetectParams.ConfirmBuckets)
// buckets around a time that is uncertain by within.
func useAround(s Series, at time.Time, within time.Duration, n int) (float64, bool) {
	around := within + time.Duration(n)*s.Bucket
	points := usableBetween(s, at.Add(-around), at.Add(around))
	highest, known := 0.0, false
	for i := n; i <= len(points); i++ {
		if held := medianOf(pointValues(points[i-n : i])); !known || held > highest {
			highest, known = held, true
		}
	}
	return highest, known
}

// useBefore is a series' usual use just before a time.
func useBefore(s Series, at time.Time, n int) (float64, bool) {
	back := max(GeneratorUseLookback, time.Duration(n)*s.Bucket)
	points := usableBetween(s, at.Add(-back), at)
	if len(points) == 0 {
		return 0, false
	}
	return medianOf(pointValues(points)), true
}

// usualDuring is a series' usual use in the change's first minute with the symptom,
// or else what is given. The highest that useAround finds holds some noise, which
// is no rise.
func usualDuring(s Series, a, symptom Anomaly, otherwise float64, n int) float64 {
	from := latest(a.Onset, symptom.Onset.Add(-symptom.OnsetUncertainty))
	to := from.Add(max(GeneratorUseLookback, time.Duration(n)*s.Bucket))
	if a.End.Before(to) {
		to = a.End
	}
	if points := usableBetween(s, from, to); len(points) >= n {
		return medianOf(pointValues(points))
	}
	return otherwise
}

// passed is when a series first held a level between two times, or the later
// one.
func passed(s Series, level float64, from, to time.Time, n int) time.Time {
	points := usableBetween(s, from, to)
	for i := n; i <= len(points); i++ {
		if medianOf(pointValues(points[i-n:i])) >= level {
			return points[i-n].At
		}
	}
	return to
}

// usableBetween are a series' usable points from one time to before another.
func usableBetween(s Series, from, to time.Time) []SeriesPoint {
	first := sort.Search(len(s.Points), func(i int) bool { return !s.Points[i].At.Before(from) })
	var out []SeriesPoint
	for _, p := range s.Points[first:] {
		if !p.At.Before(to) {
			break
		}
		if usableForSeries(s, p) {
			out = append(out, p)
		}
	}
	return out
}

func amount(value float64, unit string) string {
	if unit == "%" {
		return fmt.Sprintf("%.0f%%", value)
	}
	return fmt.Sprintf("%.0f/s", value)
}

// aboutSystem reports whether a signature names something in the system under
// test that was measured: a run whose only evidence is of its generators, of
// the way to its devices, or a provider's events, has not been shown what its
// system did.
func aboutSystem(signature string) bool {
	switch signature {
	case signatures.ProviderEvent.Name, signatures.LoadGenerator.Name, signatures.DeviceHarnessLatency.Name:
		return false
	}
	return true
}

// ConfidenceCap says why a hypothesis is less certain than its evidence
// allows. Window is the stretch of the symptom's time it comes from, from the first
// to the last when Reason says there were several, absent when it holds for the
// whole run.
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
	// makes a hypothesis about them more likely, not less, and elsewhere that
	// without what is the devices' and their hub's.
	others, elsewhere string
}

// without is the verdict as it bears on a signature's hypotheses.
func (d validityDoubt) without(signature string) string {
	switch signature {
	case signatures.LoadGenerator.Name:
		return d.others
	case signatures.DeviceHarnessLatency.Name:
		return d.elsewhere
	}
	return d.verdict
}

// generatorTrouble reports whether a rule says that a load generator, or the
// devices it drives, could not carry its load, rather than that evidence was lost.
func generatorTrouble(rule string) bool {
	switch rule {
	case RuleDroppedResults, RuleDataExhausted, RuleGeneratorStatsMissing, RuleEvidenceIncomplete, RuleNoIntervals:
		return false
	}
	return true
}

// startAfter is where an interval starts, given the archived one before it. They
// do not meet exactly, so one that starts within a tenth of an interval after the
// other is said to start where that ended. The longer of the two is the measure,
// for a run's last interval may be short.
func (i ValidityInterval) startAfter(before ValidityInterval) time.Time {
	gap := i.Start.Sub(before.End)
	if gap > 0 && gap <= max(i.End.Sub(i.Start), before.End.Sub(before.Start))/10 {
		return before.End
	}
	return i.Start
}

// doubt records an interval that was not trustworthy, joined to the last when
// it goes on from it.
func (v *Validity) doubt(from, to time.Time, verdict string, findings []ValidityFinding) {
	d := validityDoubt{TimeRange: TimeRange{Start: from, End: to}, verdict: verdict, others: ValidityValid, elsewhere: ValidityValid}
	for _, f := range findings {
		if f.Rule == RuleGeneratorStatsMissing {
			continue
		}
		d.rules = append(d.rules, f.Rule)
		if !generatorTrouble(f.Rule) {
			d.others = worseVerdict(d.others, f.judged())
		}
		if !DeviceRule(f.Rule) {
			d.elsewhere = worseVerdict(d.elsewhere, f.judged())
		}
	}
	d.rules = uniqueSorted(d.rules)
	if n := len(v.doubts); n > 0 {
		last := &v.doubts[n-1]
		if !from.After(last.End) && last.verdict == verdict && last.others == d.others && last.elsewhere == d.elsewhere && slices.Equal(last.rules, d.rules) {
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
// ceiling on the confidence of its causes, and why, for a hypothesis of a
// signature. byGenerator says the ceiling comes from their trouble, or their
// devices', in the symptom's own time.
func (v *Validity) doubtDuring(symptom Anomaly, signature string) (ceiling string, reason ConfidenceCap, byGenerator bool) {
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
	// times are the separate stretches, for what lay between them was trustworthy.
	times := 0
	for _, d := range v.doubts {
		if d.End.Before(from) || !d.Start.Before(symptom.End) {
			continue
		}
		verdict := d.without(signature)
		if of(verdict) == ConfidenceHigh {
			continue
		}
		byGenerator = byGenerator || slices.ContainsFunc(d.rules, generatorTrouble)
		if during.verdict == "" {
			during.Start, during.verdict = d.Start, verdict
		}
		if times == 0 || d.Start.After(during.End) {
			times++
		}
		during.End, during.verdict = d.End, worseVerdict(during.verdict, verdict)
		during.rules = uniqueSorted(append(slices.Clone(during.rules), d.rules...))
	}
	if c := of(during.verdict); c != ConfidenceHigh && confidenceOrder(c) >= confidenceOrder(ceiling) {
		ceiling = c
		where := "the load generators"
		if !slices.ContainsFunc(during.rules, func(rule string) bool { return !DeviceRule(rule) }) {
			where = "the devices or the way to them"
		}
		often := ""
		if times > 1 {
			often = fmt.Sprintf("at %d separate times ", times)
		}
		reason = ConfidenceCap{Window: &TimeRange{Start: during.Start, End: during.End}, Reason: fmt.Sprintf("the run was %s %sfrom %s to %s (%s), during the symptom, so it may come from %s rather than the system",
			during.verdict, often, during.Start.UTC().Format(time.TimeOnly), during.End.UTC().Format(time.TimeOnly), strings.Join(during.rules, ", "), where)}
	}
	return ceiling, reason, byGenerator
}

// capByValidity lowers what a hypothesis for one symptom may claim, and
// records what its own evidence earned for the ranking.
func (h *Hypothesis) capByValidity(v *Validity, symptom Anomaly) {
	h.earned = h.Confidence
	ceiling, reason, byGenerator := v.doubtDuring(symptom, h.Signature)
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

func medianOf(values []float64) float64 {
	slices.Sort(values)
	return medianSorted(values)
}
