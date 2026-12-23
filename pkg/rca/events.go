package rca

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Event rules: how a series of discrete events is judged.
const (
	// EventsRare: any event is an onset (crashes, problems, firing alerts).
	EventsRare = "rare"
	// EventsNoisy: some events are usual (error logs), so only a count well
	// above the usual one is an onset.
	EventsNoisy = "noisy"
)

// EvidenceProviderEvent is the kind of a reference to one event a monitoring
// provider recorded.
const EvidenceProviderEvent = "provider_event"

// LimitationProviderEventsUnconnected: events near a symptom are on entities
// the run's graph does not connect to it.
const LimitationProviderEventsUnconnected = "provider_events_unconnected"

// Bounds on event evidence.
const (
	// MaxEventSeries and MaxEventRecords bound the event series and the rare
	// events the providers' diagnostics give one analysis.
	MaxEventSeries  = 200
	MaxEventRecords = 5000
	// EventMinBucket is the narrowest bucket provider events are counted in.
	EventMinBucket = 10 * time.Second
	// EventPollUncertainty is how much later than it began a state that is
	// only polled may first have been seen.
	EventPollUncertainty = time.Minute
	// A rare event is news only while its series was mostly quiet: with
	// events in eventHabitMin of the eventHabitStretches stretches of
	// LeadMargin before it, more of them is how the series usually is.
	eventHabitStretches = 3
	eventHabitMin       = 2
	// eventHabitSize is how much of a burst of noisy events, in all and at its
	// highest, an earlier burst must have had to be another of the same: a
	// surge that keeps coming back in the time those stretches cover is how
	// the series usually is.
	eventHabitSize = 0.5
	// A surge also comes back on a schedule, however long its period: as long
	// after the last one of its size as that came after the one before, to
	// within eventScheduleBuckets.
	eventScheduleBuckets = 2
	// eventLoadShare of the distance between two surges is how much further
	// into its load level one may have come for both to be the load's doing.
	eventLoadShare = 0.25
	// maxEventCitations bounds the events one anomaly cites by themselves.
	maxEventCitations = 3
	// maxUnconnectedEvents bounds the unconnected series a limitation names.
	maxUnconnectedEvents = 5
)

// SeriesEventRecord is one event behind an event series.
type SeriesEventRecord struct {
	At  time.Time
	Ref EvidenceRef
}

// eventRule is the rule an event series is judged by, "" for any other.
func (s Series) eventRule() string {
	if s.Events == "" && s.Kind == SeriesDevice {
		return EventsRare
	}
	return s.Events
}

// eventLevels are the levels an event series is read over. An alert raised
// while the load ramps leads what follows as much as one raised after, so the
// time before each level belongs to it, up to LeadMargin before the first. A
// device's crashes are read inside the levels only.
func (s Series) eventLevels(levels []LoadLevel) []LoadLevel {
	if s.Kind != SeriesEvent {
		return levels
	}
	out := slices.Clone(levels)
	for i := range out {
		if i == 0 {
			out[i].Start = out[i].Start.Add(-LeadMargin)
		} else if end := levels[i-1].End; end.Before(out[i].Start) {
			out[i].Start = end
		}
	}
	return out
}

// eventAnomaly is a burst of a series' events: from its first point to its
// last, with what it cites.
func (o *detectOutput) eventAnomaly(s Series, burst []SeriesPoint, label string, recovered bool, effect, peakZ float64) {
	onset, end := burst[0].At, burst[len(burst)-1].At.Add(s.Bucket)
	id := stableID("anomaly", s.ID, ScopeTime, DirectionIncrease, onset.UTC().Format(time.RFC3339Nano))
	window := fmt.Sprintf("%s?from=%s&to=%s", s.Evidence.Locator, onset.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano))
	evidence := []EvidenceRef{{ID: stableID("evidence", window), Kind: s.Evidence.Kind, Locator: window}}
	first := sort.Search(len(s.Records), func(i int) bool { return !s.Records[i].At.Before(onset) })
	for _, record := range s.Records[first:] {
		if !record.At.Before(end) || len(evidence) > maxEventCitations {
			break
		}
		evidence = append(evidence, record.Ref)
	}
	o.anomalies = append(o.anomalies, Anomaly{
		ID: id, Series: s.ID, Role: s.role(), Onset: onset.UTC(), End: end.UTC(), OnsetUncertainty: s.Bucket + s.ClockUncertainty,
		Scope: ScopeTime, Direction: DirectionIncrease, Recovered: recovered, Level: label,
		Effect: effect, Unit: s.Unit, PeakZ: peakZ, Baseline: BaselineRef{Qualification: BaselineSameRun}, Evidence: evidence,
	})
}

// events judges a series of rare events (a device's app crashes, a provider's
// problems). A healthy run counts 0 throughout, which robust statistics cannot
// scale, so any bucket with a count above zero is an onset and the quiet
// buckets after it a fresh baseline: consecutive buckets with events are one
// anomaly (a burst), and a later burst after a quiet bucket is another. Its
// peak z is the burst's largest count over DetectParams.EventFloor. A
// SeriesEvent that keeps having them is not news (habitual).
func (o *detectOutput) events(s Series, levels []LoadLevel) {
	floor := o.params.EventFloor
	if floor <= 0 {
		floor = DefaultDetectParams.EventFloor
	}
	// Every burst is kept here; boundDeviceBursts bounds the series once
	// the symptoms are known.
	var had []time.Time
	if s.Kind == SeriesEvent {
		for _, p := range s.Points {
			if usable(p) && p.Value > 0 {
				had = append(had, p.At)
			}
		}
	}
	for index, span := range segments(s, s.eventLevels(levels)) {
		label := levels[index].Label()
		var burst []SeriesPoint
		emit := func(recovered bool) {
			if len(burst) == 0 {
				return
			}
			total, peak := 0.0, 0.0
			for _, p := range burst {
				total += p.Value
				peak = math.Max(peak, p.Value)
			}
			if !habitual(had, burst[0].At) {
				o.eventAnomaly(s, burst, label, recovered, total, peak/floor)
			}
			burst = burst[:0]
		}
		for _, point := range span {
			if !usableForSeries(s, point) {
				continue
			}
			o.judged.markSpan(ScopeTime, s.ID, point.At, point.At.Add(s.Bucket))
			switch {
			case point.Value > 0 && (len(burst) == 0 || point.At.Sub(burst[len(burst)-1].At) <= s.Bucket):
				burst = append(burst, point)
			case point.Value > 0:
				emit(true)
				burst = append(burst, point)
			default:
				emit(true)
			}
		}
		emit(false)
	}
}

// habitual reports whether events (their buckets, in time order) had been
// happening most of the time before one of them.
func habitual(had []time.Time, at time.Time) bool {
	stretches := 0
	for i := range eventHabitStretches {
		to := at.Add(-time.Duration(i) * LeadMargin)
		from := to.Add(-LeadMargin)
		first := sort.Search(len(had), func(j int) bool { return !had[j].Before(from) })
		if first < len(had) && had[first].Before(to) {
			stretches++
		}
	}
	return stretches >= eventHabitMin
}

// noisyBurst is a surge of noisy events: how many more than usual there were
// in all and in its highest bucket, and what an anomaly says of it. One of a
// baseline has no points, for it is no onset.
type noisyBurst struct {
	at           time.Time
	excess, peak float64
	points       []SeriesPoint
	label        string
	recovered    bool
	z            float64
}

// usualBurst reports whether bursts as large as one kept coming before it, of
// those before it in time order: the last two such in the time the habit
// stretches cover, or on a schedule. Those that came with the load's own steps
// are not usual, whatever their distance.
func usualBurst(before []noisyBurst, b noisyBurst, bucket time.Duration, levels []LoadLevel) bool {
	var alike []time.Time // latest first
	for i := len(before) - 1; i >= 0 && len(alike) < eventHabitMin; i-- {
		if earlier := before[i]; earlier.excess >= b.excess*eventHabitSize && earlier.peak >= b.peak*eventHabitSize {
			alike = append(alike, earlier.at)
		}
	}
	if len(alike) < eventHabitMin || withLoad(levels, append([]time.Time{b.at}, alike...)) {
		return false
	}
	if !alike[eventHabitMin-1].Before(b.at.Add(-eventHabitStretches * LeadMargin)) {
		return true
	}
	return (b.at.Sub(alike[0]) - alike[0].Sub(alike[1])).Abs() <= eventScheduleBuckets*bucket
}

// withLoad reports whether bursts, latest first, each came in a load level of
// its own and as long into it as the others, to within eventLoadShare of the
// distance between the last two and at most LeadMargin: each step of the load
// may have caused its own.
func withLoad(levels []LoadLevel, bursts []time.Time) bool {
	within := min(time.Duration(float64(bursts[0].Sub(bursts[1]))*eventLoadShare), LeadMargin)
	next := len(levels)
	var least, most time.Duration
	for i, at := range bursts {
		level := sort.Search(len(levels), func(j int) bool { return levels[j].Start.After(at) }) - 1
		if level < 0 || level >= next {
			return false
		}
		next = level
		into := at.Sub(levels[level].Start)
		if i == 0 {
			least, most = into, into
		}
		least, most = min(least, into), max(most, into)
	}
	return most-least <= within
}

// noisyEvents judges a series of events of which some are usual. Like inRun it
// takes the usual count from the level's first buckets, and like it ends an
// anomaly after RecoveryBuckets back in range. A surge like those that kept
// coming before it (a batch that logs its errors every minute, or every hour),
// at whatever load, is not news, unless each came with a step of the load.
func (o *detectOutput) noisyEvents(s Series, levels []LoadLevel) {
	p := o.params
	spans := segments(s, levels)
	minimum := p.minBaseline(s)
	short := false
	var had []noisyBurst
	for _, group := range levelGroups(levels, p.LevelTolerance) {
		var baseline []SeriesPoint
		usual, margin := 0.0, 0.0
		rebuild := func() {
			robust := o.reference(baseline, Series{Unit: s.Unit})
			mean, _ := o.usualMean(baseline, Series{Dispersion: 1}, robust)
			spread := p.MADScale * medianSorted(o.deviations)
			usual = math.Max(robust.median, mean)
			margin = p.EventNoiseSigmas*math.Max(math.Sqrt(usual), spread) + p.EventNoiseMargin
		}
		judged := false
		for _, index := range group {
			// open is the anomaly, or the start of one, under way.
			var open []SeriesPoint
			confirmed, quiet := false, 0
			emit := func(recovered bool) {
				if last := len(open) - quiet; confirmed && last > 0 {
					excess, peak := 0.0, 0.0
					for _, point := range open[:last] {
						excess += point.Value - usual
						peak = math.Max(peak, point.Value-usual)
					}
					had = append(had, noisyBurst{at: open[0].At, excess: excess, peak: peak, points: open[:last], label: levels[index].Label(), recovered: recovered, z: peak / math.Max(margin/p.EventNoiseSigmas, 1)})
				}
				open, confirmed, quiet = nil, false, 0
			}
			for _, point := range spans[index] {
				if !usable(point) {
					continue
				}
				if !judged {
					if baseline = append(baseline, point); len(baseline) == minimum {
						rebuild()
						judged = true
						// The baseline's own surges came before too.
						var last time.Time
						for _, point := range baseline {
							if excess := point.Value - usual; excess > margin {
								if n := len(had); !last.IsZero() && point.At.Sub(last) <= s.Bucket {
									had[n-1].excess, had[n-1].peak = had[n-1].excess+excess, math.Max(had[n-1].peak, excess)
								} else {
									had = append(had, noisyBurst{at: point.At, excess: excess, peak: excess})
								}
								last = point.At
							}
						}
					}
					continue
				}
				o.judged.markSpan(ScopeTime, s.ID, point.At, point.At.Add(s.Bucket))
				above := point.Value > usual+margin && point.Value >= p.EventMinCount
				surge := point.Value > usual+p.EventSurge*margin && point.Value >= p.EventSurge*p.EventMinCount
				switch {
				case above:
					confirmed = confirmed || surge || len(open) > 0 && quiet == 0
					open, quiet = append(open, point), 0
					continue
				case confirmed && quiet+1 < p.RecoveryBuckets:
					open, quiet = append(open, point), quiet+1
					continue
				case confirmed:
					open, quiet = append(open, point), quiet+1
					emit(true)
				default:
					open = nil
				}
				if len(baseline) < p.MaxBaselineBuckets {
					baseline = append(baseline, point)
					rebuild()
				}
			}
			emit(false)
		}
		short = short || !judged
	}
	slices.SortStableFunc(had, func(a, b noisyBurst) int { return a.at.Compare(b.at) })
	for i, b := range had {
		if len(b.points) > 0 && !usualBurst(had[:i], b, s.Bucket, levels) {
			o.eventAnomaly(s, b.points, b.label, b.recovered, math.Round(b.excess), b.z)
		}
	}
	if short {
		o.insufficient[s.ID] = true
	}
}

// providerEvent reports whether a series is of events a provider recorded.
func providerEvent(evidence string) bool { return evidence == signatures.KindProviderEvent }

// bonusProviderEvent is added to a hypothesis when a provider recorded an
// event on the entity its evidence measures, no later than the symptom: it
// ranks it, and never makes one.
const bonusProviderEvent = 0.5

// unconnectedEvents are the provider event series that had an event near a
// symptom without any graph path to it.
type unconnectedEvents map[string]string

func (u unconnectedEvents) add(a Anomaly) {
	name := a.Series
	for _, ref := range a.Evidence {
		if ref.Kind == EvidenceProviderEvent && ref.Title != "" {
			name += " (" + ref.Title + ")"
			break
		}
	}
	if _, has := u[a.Series]; !has {
		u[a.Series] = name
	}
}

func (u unconnectedEvents) limitation() (Limitation, bool) {
	if len(u) == 0 {
		return Limitation{}, false
	}
	var names []string
	for _, id := range sortedKeys(u) {
		names = append(names, u[id])
	}
	more := ""
	if len(names) > maxUnconnectedEvents {
		names, more = names[:maxUnconnectedEvents], fmt.Sprintf(" and %d more", len(names)-maxUnconnectedEvents)
	}
	return Limitation{Code: LimitationProviderEventsUnconnected, Detail: fmt.Sprintf("%d series of provider events had one near a symptom, on something the run's graph does not connect to it, so no hypothesis rests on them: %s%s", len(u), strings.Join(names, "; "), more)}, true
}

// corroboration is, for one symptom, the provider events that support each
// supported signature, because they are on what its evidence measures.
type corroboration struct {
	events map[string][]Anomaly
	// absorbed are the supported signatures that took every provider event
	// there was; the events then make no hypothesis of their own.
	absorbed []string
}

// corroborate finds the provider events behind the symptom's provider_event
// verdict that are on an entity another supported signature's connected
// evidence measures.
func (e entities) corroborate(all []signatures.Signature, results map[string]signatures.Result, causes map[string]Anomaly, byID map[string]Series) corroboration {
	out := corroboration{events: map[string][]Anomaly{}}
	events := results[signatures.ProviderEvent.Name]
	if events.Verdict != signatures.Supported {
		return out
	}
	taken := map[string]bool{}
	var takers []string
	for _, sig := range all {
		r := results[sig.Name]
		if sig.Name == signatures.ProviderEvent.Name || r.Verdict != signatures.Supported {
			continue
		}
		on := map[string]bool{}
		for _, o := range r.Supporting {
			if o.Connected && o.Order != signatures.Follows {
				for _, name := range e.all(byID[o.Series]) {
					on[name] = true
				}
			}
		}
		for _, o := range events.Supporting {
			if slices.ContainsFunc(e.all(byID[o.Series]), func(name string) bool { return on[name] }) {
				taken[o.AnomalyID] = true
				out.events[sig.Name] = append(out.events[sig.Name], causes[o.AnomalyID])
			}
		}
		if len(out.events[sig.Name]) > 0 {
			takers = append(takers, sig.Name)
		}
	}
	if len(events.Supporting) > 0 && !slices.ContainsFunc(events.Supporting, func(o signatures.Observation) bool { return !taken[o.AnomalyID] }) {
		out.absorbed = takers
	}
	return out
}

// cite adds the events that corroborate a hypothesis to it.
func (c corroboration) cite(h *Hypothesis, r signatures.Result) {
	events := c.events[r.Signature]
	if len(events) == 0 {
		return
	}
	h.Score = math.Round((h.Score+bonusProviderEvent)*1000) / 1000
	for _, a := range events {
		h.Supporting = append(h.Supporting, a.Evidence...)
		h.ConfidenceReasons = append(h.ConfidenceReasons, "the monitoring provider also recorded "+a.Series+", no later than the symptom, on what this evidence measures")
	}
}

// all is every node a series measures, with the entities a dependency is and
// the nodes that contain them.
func (e entities) all(s Series) []string {
	var names []string
	for _, n := range seriesNodes(s) {
		n = e.graph.Resolve(n)
		names = append(append(names, n), e.mapped[n]...)
	}
	for _, n := range names {
		if up, has := e.parent[n]; has {
			names = append(names, up)
		}
	}
	return names
}
