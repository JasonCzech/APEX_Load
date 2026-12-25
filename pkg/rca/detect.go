package rca

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Series kinds. Transaction series come from the archived interval
// distributions; provider series from archived monitor points; imported
// series from analysis datasets associated with the run; browser document
// series from the run's final document measurements (a document metric's
// p75 per measurement tuple).
const (
	SeriesLatency         = "latency"
	SeriesErrorRate       = "error_rate"
	SeriesThroughput      = "throughput"
	SeriesProvider        = "provider"
	SeriesImported        = "imported"
	SeriesBrowserDocument = "browser_document"
	// SeriesDevice is a mobile device's own event series from the run's
	// device observer: its app crashes and not-responding events per
	// bucket. Detection judges it as events (detectOutput.events), not
	// with the robust CUSUM.
	SeriesDevice = "device"
	// SeriesDeviceMetric (device.go) is what a device's observer sampled,
	// judged as any other measure is.
	// SeriesClient is what the run's own requests observed of a dependency
	// besides latency, errors and throughput: retries, throttling, response
	// sizes, connections. Its unit says what it counts.
	SeriesClient = "client"
	// SeriesEvent is a series of discrete events per bucket: a provider's
	// problems, alerts and error logs, or the run's own failovers. Events
	// says by which rule it is judged.
	SeriesEvent = "event"
	// SeriesBroker (messaging.go) is a message broker's own state.
)

// SeriesUnitPer100Requests is the unit of a rate that can pass 100%.
const SeriesUnitPer100Requests = "per 100 requests"

// SeriesUnitEvents is the unit of a count of rare events per bucket.
const SeriesUnitEvents = "events"

// SeriesJointPrefix starts the ID of a series measured on an exact action
// dimension tuple (joint interval evidence), never one synthesized from
// marginals.
const SeriesJointPrefix = "action_dimensions/"

// SeriesNewConnections ends the ID of a dependency's share of requests that
// opened a new connection.
const SeriesNewConnections = "new_connection_rate"

// Series observations. Interval and snapshot values can be compared bucket to
// bucket; cumulative values accumulate from an origin and cannot.
const (
	ObservationInterval   = "interval"
	ObservationSnapshot   = "snapshot"
	ObservationCumulative = "cumulative"
)

// Anomaly scopes: a change over time within one load level of the run, or a
// difference from the baseline run at the same level.
const (
	ScopeTime = "time"
	ScopeLoad = "load"
)

// Anomaly directions.
const (
	DirectionIncrease = "increase"
	DirectionDecrease = "decrease"
)

// BaselineSameRun qualifies a time-scoped anomaly: it was measured against
// earlier intervals at the same load in this run.
const BaselineSameRun = "same_run"

// Detection statuses.
const (
	DetectionComplete    = "complete"
	DetectionPartial     = "partial"
	DetectionSkipped     = "skipped"
	DetectionUnavailable = "unavailable"
)

// Detection limitations.
const (
	LimitationCumulativeExcluded    = "cumulative_series_excluded"
	LimitationLoadLevelsUnavailable = "load_levels_unavailable"
	LimitationInsufficientBaseline  = "insufficient_baseline"
	LimitationAnomaliesTruncated    = "anomalies_truncated"
	LimitationSpikesTruncated       = "spikes_truncated"
	LimitationBaselineUnmatched     = "baseline_series_unmatched"
)

// SeriesPoint is one bucket of a series. At is the bucket start for interval
// series and the evaluation time for snapshot series. An invalid point is a
// gap: the bucket was expected but held no usable value.
type SeriesPoint struct {
	At    time.Time
	Value float64
	Valid bool
	// Reset marks a counter sample whose bucket held a counter reset.
	Reset bool
	// Count is how many observations a valid value summarizes, when known
	// (browser document buckets, the run's own latencies, and rates and means
	// of requests); 0 otherwise. It is
	// an int32 so it packs
	// beside Valid and every point stays 40 bytes.
	Count int32
}

// Series is one measured quantity of the run, in time order.
type Series struct {
	ID          string
	Kind        string
	Unit        string
	Observation string
	Bucket      time.Duration
	// Part names what of its node the series is of, "" for all of it: one
	// subscription of a topic.
	Part string
	// ClockUncertainty widens every onset found in the series.
	ClockUncertainty time.Duration
	// ClockUnmeasured says its clock was never compared with the controller's,
	// and nothing bounds how far off it is.
	ClockUnmeasured bool
	// CountedAtStart says each result is counted when it started. All others are
	// when they completed, which for a transaction can be long after a call it made.
	CountedAtStart bool
	// Pauses is how long a transaction was paused inside, for think time, which its
	// times leave out: longer in one of twenty. PausesKnown says it was read.
	Pauses      time.Duration
	PausesKnown bool
	// Window is what each value is a rate or an average over, where that is
	// known and may be longer than Bucket.
	Window time.Duration
	// Evidence names where the series came from; anomalies cite it with
	// their window.
	Evidence EvidenceRef
	Points   []SeriesPoint
	// Dispersion and Noise say how far a value moves by chance alone, given a
	// point's Count. Dispersion is for a rate of rare events: the variance of
	// one observation per unit of the rate (100 for a percentage). Noise is
	// for a mean: the standard deviation of one observation around it. 0 when
	// they do not apply or are not known.
	Dispersion, Noise float64
	// Widths are the buckets a series has in each load level, when it was
	// counted from requests on windows that suit each level's rate. Bucket is
	// then the widest, and what it has outside them.
	Widths []LevelWidth
	// Native is the bucket the series had before it was coarsened to fit
	// its point budget, 0 when it was not.
	Native time.Duration
	// Per is the width a rated counter's values are counts per, 0 for any
	// other series.
	Per time.Duration
	// Role says what the hypothesis stage may do with the series; empty
	// takes the default for its ID and kind (role).
	Role string
	// Measures is the evidence kind the series measures (signatures.Kind*),
	// or "" when none applies; transaction series default by Kind.
	Measures string
	// Contract names what a size counts (a protocol byte evidence contract),
	// or "". Series of different contracts are never compared.
	Contract string
	// Semantics is how a provider series' kind and polarity were read;
	// Measures holds its kind.
	Semantics signatures.Semantics
	// Events is the rule an event series is judged by (EventsRare,
	// EventsNoisy); empty for a series that is not one. A device's crashes
	// are always rare events.
	Events string
	// Records are events behind the series, in time order, for its anomalies
	// to cite. There may be fewer than its points count.
	Records []SeriesEventRecord
	// Nodes are the graph nodes the series measures. Transaction, action
	// and dependency series default to their own node.
	Nodes []string
	// Identity is the versioned measurement identity (analysis
	// SeriesIdentity SHA-256) of what the series measures, when known.
	// Equal identities name the same measurement; they never by themselves
	// authorize a baseline comparison.
	Identity string
	// Measured is what a provider series was read as; nil for every other.
	Measured *Measured
	// Document describes a browser document series' cohort (browser
	// baseline, browser_baseline.v1); nil for every other series.
	Document *DocumentCohort
	// RunLevel marks a series that aggregates the whole run but is filed
	// under a transaction for want of a per-key one (the interval-summary
	// LLM fallback): it does not describe that transaction.
	RunLevel bool
	// HubTimeApart says the round trip to the devices' hub is not part of the
	// series' times: a transaction or action whose device steps are timed to
	// their settled screen, less that trip.
	HubTimeApart bool
	// Between is how far one device's usual value lies from another's of its
	// kind (one standard deviation), for a baseline series that stands for a
	// device the baseline did not drive; 0 for every other. A device's place
	// among its kind is one draw, however often it is measured, so
	// againstBaseline counts only what lies beyond it.
	Between float64
	// Thin marks a percentile most of whose buckets, and wider ones too, hold
	// too few results for it: what explains it is at most medium.
	Thin bool
	// MissingShare is the part of a device metric's samples that were due and
	// are known to be missing, when it is over
	// ValidityRules.DeviceSamplesMissing: such a series shows a rise less
	// surely, and that nothing rose not at all.
	MissingShare float64
}

// LevelWidth is the bucket a series has inside one load level.
type LevelWidth struct {
	Start, End time.Time
	Bucket     time.Duration
}

// BucketAt is the bucket the series has at a time.
func (s Series) BucketAt(at time.Time) time.Duration {
	for _, w := range s.Widths {
		if !at.Before(w.Start) && at.Before(w.End) {
			return w.Bucket
		}
	}
	return s.Bucket
}

// over is the series with the bucket it has in a load level.
func (s Series) over(level LoadLevel) Series {
	for _, w := range s.Widths {
		if !w.Start.After(level.Start) && !w.End.Before(level.End) {
			s.Bucket = w.Bucket
		}
	}
	return s
}

// Series roles.
const (
	// RoleSymptom is a change in what the run's users saw, to be explained.
	RoleSymptom = "symptom"
	// RoleCause may explain a symptom.
	RoleCause = "cause"
	// RoleDetail describes a symptom or cause and is neither.
	RoleDetail = "detail"
	// RoleContext is shown beside the analysis and takes no part in it.
	RoleContext = "context"
)

// role is the series' Role, or its default: transaction and action latency,
// errors and throughput are symptoms; providers, imported datasets,
// dependency timings, device events and rate limiting are causes; anything
// else is context.
func (s Series) role() string {
	if s.Role != "" {
		return s.Role
	}
	if strings.HasPrefix(s.ID, NodeTransaction+"/") || strings.HasPrefix(s.ID, NodeAction+"/") {
		switch measures(s) {
		case signatures.KindLatency, signatures.KindTTFT, signatures.KindTPOT, signatures.KindErrors, signatures.KindThroughput:
			return RoleSymptom
		}
	}
	if s.External() || s.Kind == SeriesBroker || s.Kind == SeriesDeviceMetric || s.eventRule() != "" || strings.HasPrefix(s.ID, NodeDependency+"/") || measures(s) == signatures.KindRateLimit {
		return RoleCause
	}
	return RoleContext
}

// External reports whether a series measures the system under test from
// outside the run's own results: a provider or an imported dataset.
func (s Series) External() bool {
	return s.Kind == SeriesProvider || s.Kind == SeriesImported
}

// LoadLevel is one steady span of offered load, after its settle period.
// VUsers is the closed-model load, Rate the open-model target arrival rate;
// a mixed run sets both.
type LoadLevel struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	VUsers float64   `json:"vusers,omitempty"`
	Rate   float64   `json:"rate,omitempty"`
}

// Label names the level's load.
func (l LoadLevel) Label() string {
	var parts []string
	if l.VUsers > 0 {
		parts = append(parts, "vusers="+strconv.FormatFloat(math.Round(l.VUsers*100)/100, 'f', -1, 64))
	}
	if l.Rate > 0 {
		parts = append(parts, "rate="+strconv.FormatFloat(math.Round(l.Rate*100)/100, 'f', -1, 64)+"/s")
	}
	if len(parts) == 0 {
		return "unmeasured"
	}
	return strings.Join(parts, ",")
}

// sameLoad reports whether two levels offer the same load within tolerance.
func sameLoad(a, b LoadLevel, tolerance float64) bool {
	near := func(x, y float64) bool {
		if x <= 0 || y <= 0 {
			return x <= 0 && y <= 0
		}
		return math.Abs(x-y) <= math.Max(x, y)*tolerance+1e-9
	}
	return near(a.VUsers, b.VUsers) && near(a.Rate, b.Rate)
}

// DetectionBaseline is a workload-qualified baseline run's levels and series.
type DetectionBaseline struct {
	TestID        string
	Qualification string
	// QualificationReasons say why a partial baseline is partial.
	QualificationReasons []string
	// ScriptChangedGroups are the groups whose script differs from the run's
	// or is unrecorded; nil when unknown (every script reason then applies
	// to the whole run).
	ScriptChangedGroups map[string]bool
	// DocumentsIncomplete says the baseline's browser document evidence
	// was not fully read (unreadable, or cut by the series budget), so a
	// cohort missing from it may exist.
	DocumentsIncomplete bool
	Levels              []LoadLevel
	Series              []Series
	// History are more runs of the same load, for a rolling baseline.
	History []RunHistory
}

// DetectionInput is the frozen evidence onset detection reads.
type DetectionInput struct {
	Levels   []LoadLevel
	Series   []Series
	Baseline *DetectionBaseline
	// LeftOut are the series the caller had no room for (LeaveOut).
	LeftOut []Series
	// Limitations the caller found while building the series.
	Limitations []Limitation
	// DocumentsIncomplete says the run's own browser document evidence was
	// not fully read (dropped observations or series the budget left out);
	// DocumentsUnreadable that it could not be read at all.
	DocumentsIncomplete bool
	DocumentsUnreadable bool
	// BrowserPolicy is what the run's pinned browser_policy sets for its
	// browser baselines; nil when the run pinned none.
	BrowserPolicy *BrowserBaselinePolicy
	// percentiles and targets are AnalysisInput's: what tells a slower tail,
	// and the limits whose breach is never set aside as chance.
	percentiles, baselinePercentiles *PercentileEvidence
	targets                          []Target
	// lead is Params.LeadMargin, which only decides the event bursts kept when
	// there are too many, and null the null table; unset they are the defaults.
	lead time.Duration
	null *nullTable
}

// LeaveOut records series the caller had no room for, without their points, so
// that they count as never looked at (DetectionTests.Skipped).
func (i *DetectionInput) LeaveOut(series ...Series) {
	for _, s := range series {
		s.Points, s.Widths = nil, nil
		i.LeftOut = append(i.LeftOut, s)
	}
}

// JudgedSeries records, per scope, the series detection compared with a
// baseline. A series it never judged says nothing by staying quiet, and
// neither does one over a time span whose anomalies detection cut.
type JudgedSeries struct {
	scopes map[string]map[string]bool
	// spans are, per scope and series, the stretches of time it judged.
	spans map[string]map[string][]timeSpan
	// cut are, per series, the time spans of anomalies detection dropped
	// over a bound.
	cut map[string][]timeSpan
}

// timeSpan is a closed stretch of a series' time.
type timeSpan struct{ from, to time.Time }

// Judged reports whether detection judged a series in a scope.
func (j JudgedSeries) Judged(scope, series string) bool { return j.scopes[scope][series] }

// JudgedOver reports whether detection judged a series in a scope over
// [from, to]: it judged the series, and cut none of its anomalies there.
func (j JudgedSeries) JudgedOver(scope, series string, from, to time.Time) bool {
	return j.Judged(scope, series) && !j.CutWithin(series, from, to)
}

// CutWithin reports whether detection dropped one of a series' anomalies
// inside a span.
func (j JudgedSeries) CutWithin(series string, from, to time.Time) bool {
	for _, span := range j.cut[series] {
		if !span.to.Before(from) && !span.from.After(to) {
			return true
		}
	}
	return false
}

func (j *JudgedSeries) mark(scope, series string) {
	if j.scopes == nil {
		j.scopes = map[string]map[string]bool{}
	}
	if j.scopes[scope] == nil {
		j.scopes[scope] = map[string]bool{}
	}
	j.scopes[scope][series] = true
}

// markSpan records that detection judged a series over one bucket.
func (j *JudgedSeries) markSpan(scope, series string, from, to time.Time) {
	j.mark(scope, series)
	if j.spans == nil {
		j.spans = map[string]map[string][]timeSpan{}
	}
	if j.spans[scope] == nil {
		j.spans[scope] = map[string][]timeSpan{}
	}
	spans := j.spans[scope][series]
	// Coalesce consecutive buckets, allowing a tenth of a bucket of jitter.
	if n := len(spans); n > 0 && !from.Before(spans[n-1].from) && !from.After(spans[n-1].to.Add(to.Sub(from)/10)) {
		if to.After(spans[n-1].to) {
			spans[n-1].to = to
		}
		return
	}
	j.spans[scope][series] = append(spans, timeSpan{from, to})
}

// JudgedThrough reports whether detection judged a series in a scope through
// [from, to]: at least minimum of the part of it inside a load level, with no
// anomaly cut there. Ramps between levels are never judged, so they do not
// count.
func (j JudgedSeries) JudgedThrough(scope, series string, from, to time.Time, levels []LoadLevel, minimum float64) bool {
	if !j.JudgedOver(scope, series, from, to) {
		return false
	}
	var steady, judged time.Duration
	for _, l := range levels {
		start, end := latest(from, l.Start), earliest(to, l.End)
		if !end.After(start) {
			continue
		}
		steady += end.Sub(start)
		spans := j.spans[scope][series]
		// Spans are recorded in time order.
		for _, span := range spans[sort.Search(len(spans), func(i int) bool { return spans[i].to.After(start) }):] {
			if !span.from.Before(end) {
				break
			}
			if overlap := earliest(end, span.to).Sub(latest(start, span.from)); overlap > 0 {
				judged += overlap
			}
		}
	}
	return steady > 0 && float64(judged) >= minimum*float64(steady)
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// markCut records that detection dropped a series' anomaly over a span.
func (j *JudgedSeries) markCut(series string, from, to time.Time) {
	if j.cut == nil {
		j.cut = map[string][]timeSpan{}
	}
	spans := j.cut[series]
	if n := len(spans); n > 0 && !from.After(spans[n-1].to) && !to.Before(spans[n-1].from) {
		// Overlapping the last span: widen it.
		if from.Before(spans[n-1].from) {
			spans[n-1].from = from
		}
		if to.After(spans[n-1].to) {
			spans[n-1].to = to
		}
		return
	}
	j.cut[series] = append(spans, timeSpan{from, to})
}

// Detection summarizes how onset detection ran.
type Detection struct {
	Status          string       `json:"status"`
	ParamsVersion   string       `json:"params_version"`
	Params          DetectParams `json:"params"`
	SeriesEvaluated int          `json:"series_evaluated"`
	SeriesExcluded  int          `json:"series_excluded"`
	Levels          []LoadLevel  `json:"levels"`
	// Spikes are excursions of one or two buckets: annotated, never onsets.
	Spikes []Spike `json:"spikes"`
	// Tests say, for the symptoms and for the causes, how many series were
	// tested and how many changes were set aside as chance.
	Tests []DetectionTests `json:"tests,omitempty"`
	// JudgedSeriesSeconds is how long the symptoms and causes were judged, by
	// kind, for detection's own accuracy to be measured. It is null once the
	// assessment was cut to fit a size, as changes may then be missing.
	JudgedSeriesSeconds []JudgedSeconds `json:"judged_series_seconds"`
	// Judged is what detection compared with a baseline; it is not part of
	// the assessment.
	Judged JudgedSeries `json:"-"`
	// references are, per anomaly of a transaction's or action's latency or
	// error rate, the baseline buckets it was measured against.
	references map[string][]timeSpan
}

// Spike is an excursion of one or two buckets with in-band neighbours. At is
// its first bucket, and Value and Z are of its furthest.
type Spike struct {
	Series string `json:"series"`
	// Role is the series' role (Anomaly.Role).
	Role  string    `json:"role,omitempty"`
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
	Z     float64   `json:"z"`
	Scope string    `json:"scope"`
	Level string    `json:"level"`
	// Buckets is how many buckets it lasted, and End when the last ended.
	Buckets int       `json:"buckets,omitempty"`
	End     time.Time `json:"end,omitzero"`
}

// Detect finds onsets in the run's series against both baselines: earlier
// intervals at the same load in this run, and the baseline run at the same
// level. It never fails; what it could not judge becomes a limitation.
func Detect(input DetectionInput, params DetectParams, budgeter *Budgeter) ([]Anomaly, Detection, []Limitation) {
	if budgeter == nil {
		budgeter = NewBudgeter(DefaultBudget, nil, nil)
	}
	detection := Detection{Status: DetectionComplete, ParamsVersion: params.Version, Params: params, Levels: sortedLevels(input.Levels), Spikes: []Spike{}, JudgedSeriesSeconds: []JudgedSeconds{}}
	limitations := append([]Limitation{}, input.Limitations...)
	anomalies := []Anomaly{}
	if len(detection.Levels) == 0 {
		detection.Status = DetectionUnavailable
		limitations = append(limitations, Limitation{Code: LimitationLoadLevelsUnavailable, Detail: "no steady load level was measured, so no interval has a same-load baseline"})
		return anomalies, detection, limitations
	}
	series, excluded := comparableSeries(input.Series)
	detection.SeriesExcluded = excluded
	if excluded > 0 {
		limitations = append(limitations, Limitation{Code: LimitationCumulativeExcluded, Detail: fmt.Sprintf("%d cumulative series accumulate from an origin and are not compared bucket to bucket", excluded)})
	}
	// Those from reached on are never looked at.
	offered, reached := series, len(series)
	if keep := budgeter.Series(len(series)); keep < len(series) {
		reached = keep
		series, detection.Status = series[:keep], DetectionPartial
	}
	var baseline map[string]Series
	var baselineLevels []LoadLevel
	if b := input.Baseline; b != nil && b.Qualification != BaselineUnqualified {
		baselineLevels = sortedLevels(b.Levels)
		comparable, _ := comparableSeries(b.Series)
		baseline = make(map[string]Series, len(comparable))
		for _, s := range comparable {
			// Browser document series are compared with the baseline by
			// browser_baseline.v1, which refuses cohorts whose authored
			// pages changed; here they are judged within the run only, so
			// the two never disagree about one cohort.
			if s.Kind == SeriesBrowserDocument {
				continue
			}
			baseline[s.ID] = boundedSeries(s, budgeter)
		}
	}
	tails, baselineTails := tailsOf(input.percentiles), tailsOf(input.baselinePercentiles)
	out := &detectOutput{params: params, lead: cmp.Or(input.lead, LeadMargin), null: cmp.Or(input.null, nullScores()), judged: JudgedSeries{}, insufficient: map[string]bool{}, references: map[string][]timeSpan{}}
	// matched counts the series compared with the baseline's: those that can
	// be a symptom apart from the rest, as only they start an analysis.
	matched, symptomSeries, symptomsMatched := 0, 0, 0
	baselineComparableEvaluated := 0
	qualificationSeen := map[string]bool{}
	coarsened, widest := 0, time.Duration(0)
	for i, s := range series {
		if budgeter.Exhausted() {
			detection.Status, reached = DetectionPartial, i
			break
		}
		if s.Kind == SeriesBrowserDocument {
			limits := browserDocumentQualificationLimitations(s.Document, false)
			docUncertainty := s.ClockUncertainty
			if s.Document != nil && s.Document.ClockUncertainty > docUncertainty {
				docUncertainty = s.Document.ClockUncertainty
			}
			if s.Document != nil && (s.Document.TimelineQualification != BrowserEvidenceQualified || s.Document.Incomplete || s.Observation != ObservationInterval || s.Bucket <= 0 || docUncertainty < 0 || docUncertainty >= s.Bucket || !browserBucketGridValid(sortedPoints(s.Points), s.Bucket)) {
				limits = append(limits, Limitation{Code: BrowserTimelineUnavailable, Detail: "bounded browser load attribution does not establish alignment with the telemetry timeline"})
			}
			if len(limits) > 0 {
				detection.Status = DetectionPartial
				detection.SeriesExcluded++
				for _, limit := range limits {
					if !qualificationSeen[limit.Code] {
						limitations = append(limitations, limit)
						qualificationSeen[limit.Code] = true
					}
				}
				continue
			}
		}
		points := len(s.Points)
		if s = boundedSeries(s, budgeter); len(s.Points) < points && s.Native == 0 {
			detection.Status = DetectionPartial
		}
		if s.Native > 0 {
			coarsened++
			widest = max(widest, s.Bucket)
		}
		detection.SeriesEvaluated++
		if s.Kind != SeriesBrowserDocument {
			baselineComparableEvaluated++
		}
		if rule := s.eventRule(); rule != "" {
			// Events are judged on their own; a baseline run's crashes say
			// nothing about this run's.
			if rule == EventsNoisy {
				out.noisyEvents(s, detection.Levels)
			} else {
				out.events(s, detection.Levels)
			}
			continue
		}
		out.inRun(s, detection.Levels)
		out.slowerTail(tailInput{series: s, levels: detection.Levels, run: tails})
		if s.role() == RoleSymptom {
			symptomSeries++
		}
		if b, ok := baseline[s.ID]; ok && b.Contract == s.Contract {
			matched++
			if s.role() == RoleSymptom {
				symptomsMatched++
			}
			if unlikePercentiles(s, b) {
				out.insufficient[s.ID] = true
				continue
			}
			run, b := comparable(s, b)
			out.againstBaseline(run, detection.Levels, b, baselineLevels, BaselineRef{TestID: input.Baseline.TestID, Qualification: input.Baseline.Qualification}, input.Baseline.History)
			out.slowerTail(tailInput{series: run, levels: detection.Levels, run: tails, before: baselineTails, earlier: &b, beforeLevels: baselineLevels,
				baseline: BaselineRef{TestID: input.Baseline.TestID, Qualification: input.Baseline.Qualification}})
		}
	}
	switch {
	case baseline == nil || baselineComparableEvaluated == 0:
	case matched == 0:
		limitations = append(limitations, Limitation{Code: LimitationBaselineUnmatched, Detail: "no series of the baseline run matches one of this run's, so no level was compared with the baseline"})
	case symptomSeries > 0 && symptomsMatched == 0:
		limitations = append(limitations, Limitation{Code: LimitationBaselineUnmatched, Detail: "no transaction or action of the baseline run matches one of this run's, so none was compared with the baseline"})
	}
	if coarsened > 0 {
		limitations = append(limitations, Limitation{Code: LimitationSeriesCoarsened, Detail: fmt.Sprintf("%d series were longer than their point budget and were judged on buckets up to %s wide", coarsened, widest)})
	}
	if len(out.insufficient) > 0 {
		limitations = append(limitations, Limitation{Code: LimitationInsufficientBaseline, Detail: fmt.Sprintf("%d series had fewer baseline buckets at some level than their resolution needs (%d buckets, or enough to span %s, at least %d)", len(out.insufficient), params.MinBaselineBuckets, params.MinBaselineSpan, params.MinBaselineBucketsFloor)})
	}
	kindOf := make(map[string]Series, len(series))
	for _, s := range series {
		kindOf[s.ID] = s
	}
	isDevice := func(a Anomaly) bool { return kindOf[a.Series].eventRule() != "" }
	isSymptom := func(a Anomaly) bool { return symptomKind(a, kindOf[a.Series]) != "" }
	isDetail := func(a Anomaly) bool { return kindOf[a.Series].role() == RoleDetail }
	var untested *Limitation
	if detection.Tests, untested = out.controlDiscoveries(offered[:reached], slices.Concat(offered[reached:], input.LeftOut), input.targets); untested != nil {
		limitations = append(limitations, *untested)
	}
	out.boundDeviceBursts(isDevice, isSymptom)
	found, chance := splitChance(out.anomalies)
	anomalies, cut, _ := keepAnomalies(found, params.MaxAnomalies, isSymptom, isDetail, out.lead)
	// What chance explains fills only the room all the rest leaves.
	if room := params.MaxAnomalies - len(anomalies); room > 0 || params.MaxAnomalies <= 0 {
		kept, left := strongest(chance, room, func(a Anomaly) float64 { return math.Abs(a.PeakZ) }, func(a Anomaly) string { return a.ID })
		anomalies, cut = append(slices.Clip(anomalies), kept...), cut+left
	} else {
		cut += len(chance)
	}
	// A series says nothing over an anomaly that was cut: it did not stay
	// flat there.
	for _, a := range dropped(out.anomalies, anomalies) {
		out.judged.markCut(a.Series, a.Onset, a.End)
	}
	// Nor did it over one that may be chance.
	for _, a := range chance {
		out.judged.markCut(a.Series, a.Onset, a.End)
	}
	if out.burstsCut > 0 {
		limitations = append(limitations, Limitation{Code: LimitationAnomaliesTruncated, Detail: fmt.Sprintf("an event series with more than %d bursts kept every burst a symptom needs, its first and last, and up to %d of the rest spread evenly by onset, those that keep coming back only in the room the others leave; %d bursts cut, and those series say nothing over the cut bursts' time", maxDeviceBursts+2, maxDeviceBursts, out.burstsCut)})
	}
	if cut > 0 {
		limitations = append(limitations, Limitation{Code: LimitationAnomaliesTruncated, Detail: fmt.Sprintf("kept %d of %d anomalies: the primary series' largest first, then the event bursts each kept primary anomaly's window needs, then the strongest other event bursts, then joint action-dimension slices, then detail series, then bursts that keep coming back, then changes chance explains", len(anomalies), len(anomalies)+cut)})
	}
	sort.SliceStable(anomalies, func(i, j int) bool {
		if !anomalies[i].Onset.Equal(anomalies[j].Onset) {
			return anomalies[i].Onset.Before(anomalies[j].Onset)
		}
		return anomalies[i].ID < anomalies[j].ID
	})
	// As for anomalies, detail fills only the room symptoms and causes leave.
	var primarySpikes, detailSpikes []Spike
	for _, spike := range out.spikes {
		if spike.Role == RoleDetail || spike.Role == RoleContext {
			detailSpikes = append(detailSpikes, spike)
		} else {
			primarySpikes = append(primarySpikes, spike)
		}
	}
	size := func(s Spike) float64 { return math.Abs(s.Z) }
	key := func(s Spike) string { return s.Series + s.Scope + s.At.Format(time.RFC3339Nano) }
	spikes, cut := strongest(primarySpikes, params.MaxSpikes, size, key)
	if room := params.MaxSpikes - len(spikes); room > 0 || params.MaxSpikes <= 0 {
		kept, cutDetail := strongest(detailSpikes, room, size, key)
		spikes, cut = append(spikes, kept...), cut+cutDetail
	} else {
		cut += len(detailSpikes)
	}
	if cut > 0 {
		limitations = append(limitations, Limitation{Code: LimitationSpikesTruncated, Detail: fmt.Sprintf("kept the %d largest of %d spikes, detail series' last", len(spikes), len(spikes)+cut)})
	}
	sort.SliceStable(spikes, func(i, j int) bool {
		if !spikes[i].At.Equal(spikes[j].At) {
			return spikes[i].At.Before(spikes[j].At)
		}
		return spikes[i].Series+spikes[i].Scope < spikes[j].Series+spikes[j].Scope
	})
	detection.Spikes, detection.Judged, detection.references = spikes, out.judged, out.references
	detection.JudgedSeriesSeconds = judgedSeconds(series, out.judged, detection.Levels)
	if anomalies == nil {
		anomalies = []Anomaly{}
	}
	return anomalies, detection, limitations
}

func sortedLevels(levels []LoadLevel) []LoadLevel {
	out := make([]LoadLevel, 0, len(levels))
	for _, l := range levels {
		if l.End.After(l.Start) {
			out = append(out, LoadLevel{Start: l.Start.UTC(), End: l.End.UTC(), VUsers: l.VUsers, Rate: l.Rate})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// comparableSeries drops cumulative series and orders the rest by rank, so a
// series budget keeps what the run measured itself, then by ID.
func comparableSeries(series []Series) ([]Series, int) {
	out := make([]Series, 0, len(series))
	excluded := 0
	for _, s := range series {
		if s.Observation == ObservationCumulative {
			excluded++
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := seriesRank(out[i]), seriesRank(out[j]); ri != rj {
			return ri < rj
		}
		return out[i].ID < out[j].ID
	})
	return out, excluded
}

// seriesRank orders series for the budget: transactions and actions, then
// the run's own dependency timing, then providers and imported datasets,
// then joint action-dimension slices, then detail series, which no
// conclusion rests on.
func seriesRank(s Series) int {
	switch {
	case s.role() == RoleDetail:
		return 4
	case strings.HasPrefix(s.ID, SeriesJointPrefix):
		return 3
	case s.External(), s.Kind == SeriesEvent, s.Kind == SeriesDeviceMetric, strings.HasPrefix(s.ID, SeriesBroker+"/"), strings.HasPrefix(s.ID, SeriesGenerator+"/"):
		return 2
	case strings.HasPrefix(s.ID, NodeDependency+"/"), s.Kind == SeriesDevice:
		return 1
	}
	return 0
}

// unlikePercentiles reports whether only one of two runs' percentiles was read
// from the results of joined windows, and the other's from windows of another
// width: percentiles of few and of many results differ by themselves, and
// averaging does not make up for it.
func unlikePercentiles(run, baseline Series) bool {
	if run.Kind != SeriesLatency || run.sampled() || len(run.Widths) > 0 == (len(baseline.Widths) > 0) {
		return false
	}
	return run.Native > 0 || baseline.Native > 0 || max(run.Bucket, baseline.Bucket)*10 > min(run.Bucket, baseline.Bucket)*11
}

// comparable puts a run series and its baseline on one footing. When either
// was coarsened to fit its budget, the finer one is coarsened too, or the
// averaging alone would read as a change; and counts per different widths
// are rescaled to the run's. Counters sampled at clearly different cadences
// are widened the same way, while the jitter of an inferred width is left.
func comparable(run, baseline Series) (Series, Series) {
	unlike := run.Per > 0 && baseline.Per > 0 && max(run.Bucket, baseline.Bucket)*10 > min(run.Bucket, baseline.Bucket)*11
	if run.Native > 0 || baseline.Native > 0 || unlike {
		width := max(run.Bucket, baseline.Bucket)
		run, baseline = coarsenTo(run, width), coarsenTo(baseline, width)
	}
	if run.Per > 0 && baseline.Per > 0 && run.Per != baseline.Per {
		scale := float64(run.Per) / float64(baseline.Per)
		baseline.Points = slices.Clone(baseline.Points)
		for i := range baseline.Points {
			baseline.Points[i].Value *= scale
		}
		baseline.Per = run.Per
	}
	return run, baseline
}

// boundedSeries orders a series' points and fits them to their budget,
// coarsening a longer series, and infers a missing bucket width from the
// point spacing. A browser document series, whose evidence is kept per
// bucket, keeps its earliest points instead.
func boundedSeries(s Series, budgeter *Budgeter) Series {
	points := sortedPoints(s.Points)
	if s.Kind == SeriesBrowserDocument {
		points = points[:budgeter.SeriesPoints(len(points))]
	} else if limit := budgeter.budget.MaxSeriesPoints; limit > 0 && len(points) > limit {
		wide := s
		wide.Points, wide.Widths = nil, nil
		var c Coarsening
		for _, p := range points {
			c.Append(&wide, p, limit)
		}
		s, points = wide, wide.Points
	}
	if s.Bucket <= 0 {
		// The median spacing: one extra poll must not shrink the bucket.
		s.Bucket = MedianStep(points)
	}
	s.Points = points
	return s
}

// sortedPoints returns the points in time order, copying only when the
// input is out of order; the input is never modified.
func sortedPoints(points []SeriesPoint) []SeriesPoint {
	less := func(i, j int) bool { return points[i].At.Before(points[j].At) }
	if sort.SliceIsSorted(points, less) {
		return points
	}
	out := append([]SeriesPoint(nil), points...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// keepAnomalies keeps at most n anomalies, the largest first. Anomalies of
// series that can be a symptom or a cause come first: joint action-dimension
// slices (which no hypothesis uses) fill only the room left, so they never
// push out a cause, and detail series' anomalies fill what those leave.
// Device event bursts fill the room relevance-first: for
// each kept primary anomaly and device series, the burst its hypothesis
// would use (relevantBursts), then the strongest others. Recurring bursts,
// needed ones first, get only the room all the rest leaves. It returns the
// device bursts it cut, whose series say nothing over their time.
func keepAnomalies(anomalies []Anomaly, n int, isSymptom, isDetail func(Anomaly) bool, lead time.Duration) ([]Anomaly, int, []Anomaly) {
	if n <= 0 || len(anomalies) <= n {
		return anomalies, 0, nil
	}
	// Primary series first, so however many crash bursts a run has they
	// never push a symptom out; device event bursts next, joint
	// action-dimension slices last.
	var primary, joint, detail, device []Anomaly
	for _, anomaly := range anomalies {
		switch {
		case isDetail != nil && isDetail(anomaly):
			detail = append(detail, anomaly)
		case strings.HasPrefix(anomaly.Series, SeriesJointPrefix):
			joint = append(joint, anomaly)
		case deviceEvents(anomaly.Series), strings.HasPrefix(anomaly.Series, SeriesEvent+"/"):
			device = append(device, anomaly)
		default:
			primary = append(primary, anomaly)
		}
	}
	score := func(a Anomaly) float64 { return math.Abs(a.PeakZ) }
	key := func(a Anomaly) string { return a.ID }
	kept, _ := strongest(primary, n, score, key)
	var neededRecurring, recurring []Anomaly
	if len(device) > 0 {
		room := max(n-len(kept), 0)
		// Symptoms' bursts first, then the other primary anomalies'.
		var symptoms, causes []Anomaly
		for _, a := range kept {
			if isSymptom != nil && isSymptom(a) {
				symptoms = append(symptoms, a)
			} else {
				causes = append(causes, a)
			}
		}
		var needed []Anomaly
		taken := map[string]bool{}
		for _, a := range slices.Concat(relevantBursts(symptoms, device, lead), relevantBursts(causes, device, lead)) {
			switch {
			case taken[a.ID]:
				continue
			case a.Recurring:
				neededRecurring = append(neededRecurring, a)
			default:
				needed = append(needed, a)
			}
			taken[a.ID] = true
		}
		needed = needed[:min(room, len(needed))]
		var others []Anomaly
		for _, a := range device {
			switch {
			case taken[a.ID]:
			case a.Recurring:
				recurring = append(recurring, a)
			default:
				others = append(others, a)
			}
		}
		var fill []Anomaly
		if rest := room - len(needed); rest > 0 {
			fill, _ = strongest(others, rest, score, key)
		}
		kept = append(append(kept, needed...), fill...)
	}
	fillWith := func(last []Anomaly) {
		if room := n - len(kept); room > 0 {
			fill, _ := strongest(last, room, score, key)
			kept = append(kept, fill...)
		}
	}
	fillWith(joint)
	fillWith(detail)
	// In the order of what needs them, not by their own strength.
	kept = append(kept, neededRecurring[:min(max(n-len(kept), 0), len(neededRecurring))]...)
	fillWith(recurring)
	return kept, len(anomalies) - len(kept), dropped(device, kept)
}

// dropped are the anomalies not kept, in onset order.
func dropped(all, kept []Anomaly) []Anomaly {
	keep := make(map[string]bool, len(kept))
	for _, a := range kept {
		keep[a.ID] = true
	}
	var out []Anomaly
	for _, a := range all {
		if !keep[a.ID] {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Onset.Before(out[j].Onset) })
	return out
}

// relevantBursts are, for each primary anomaly (the strongest first) and
// each device series, the burst a hypothesis about it would use: in
// [onset − lead, End], the strongest at or before its onset, else the
// strongest after it (betterDeviceBurst). Each burst once.
func relevantBursts(primary, device []Anomaly, lead time.Duration) []Anomaly {
	bySeries := map[string][]Anomaly{}
	var names []string
	for _, a := range device {
		if bySeries[a.Series] == nil {
			names = append(names, a.Series)
		}
		bySeries[a.Series] = append(bySeries[a.Series], a)
	}
	sort.Strings(names)
	for _, name := range names {
		bursts := bySeries[name]
		sort.SliceStable(bursts, func(i, j int) bool { return bursts[i].Onset.Before(bursts[j].Onset) })
	}
	ordered := append([]Anomaly(nil), primary...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if math.Abs(ordered[i].PeakZ) != math.Abs(ordered[j].PeakZ) {
			return math.Abs(ordered[i].PeakZ) > math.Abs(ordered[j].PeakZ)
		}
		return ordered[i].ID < ordered[j].ID
	})
	seen := map[string]bool{}
	var out []Anomaly
	for _, p := range ordered {
		from := p.Onset.Add(-lead)
		for _, name := range names {
			bursts := bySeries[name]
			var best *Anomaly
			for i := sort.Search(len(bursts), func(i int) bool { return !bursts[i].Onset.Before(from) }); i < len(bursts) && !bursts[i].Onset.After(p.End); i++ {
				if bursts[i].Scope == p.Scope && (best == nil || betterDeviceBurst(bursts[i], *best, p)) {
					best = &bursts[i]
				}
			}
			if best != nil && !seen[best.ID] {
				seen[best.ID] = true
				out = append(out, *best)
			}
		}
	}
	return out
}

// strongest keeps the n items with the largest score, ties broken by key.
func strongest[T any](items []T, n int, score func(T) float64, key func(T) string) ([]T, int) {
	if n <= 0 || len(items) <= n {
		return items, 0
	}
	sorted := append([]T(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if score(sorted[i]) != score(sorted[j]) {
			return score(sorted[i]) > score(sorted[j])
		}
		return key(sorted[i]) < key(sorted[j])
	})
	return sorted[:n], len(items) - n
}

type detectOutput struct {
	judged JudgedSeries
	params DetectParams
	// lead is Params.LeadMargin.
	lead time.Duration
	// null is the null table; nil is the embedded one.
	null      *nullTable
	anomalies []Anomaly
	spikes    []Spike
	// insufficient names the series that lacked baseline at some level, in
	// either scope, each once.
	insufficient map[string]bool
	// references are the baseline buckets behind each explained anomaly
	// (explainedSeries).
	references map[string][]timeSpan
	// tests are how far each series strayed in each level judged.
	tests []levelTest
	// burstsCut counts the device bursts events() dropped over its bound.
	burstsCut int
	// Scratch space for robust references, reused across series.
	sorted, deviations []float64
}

// reference is a robust location and scale. Where a value's movement by
// chance is known, the location is the mean by count and noise the standard
// deviation of one observation.
type reference struct {
	median, scale, noise float64
	// count is the usual number of results behind a bucket of a percentile, 0
	// when it does not matter (countWeight).
	count float64
	// spread is the scale before its floors, and buckets how many it was
	// estimated from.
	spread  float64
	buckets int
	// apart is how far from the median a value may lie and say nothing: a
	// device's place among its kind (Series.Between).
	apart float64
	// stepped says the values go up and down by single completions, so the
	// location is their mean and a change of it is judged on several buckets
	// together (completionSteps). unstepped is the scale without the steps, and
	// empties how many buckets in a row may have nothing in them: one more than
	// that is no step of the rate (detector.score).
	stepped   bool
	unstepped float64
	empties   int
}

func (o *detectOutput) reference(points []SeriesPoint, s Series) reference {
	sorted := o.sorted[:0]
	for _, p := range points {
		sorted = append(sorted, p.Value)
	}
	sort.Float64s(sorted)
	median := medianSorted(sorted)
	deviations := o.deviations[:0]
	for _, v := range sorted {
		deviations = append(deviations, math.Abs(v-median))
	}
	sort.Float64s(deviations)
	o.sorted, o.deviations = sorted, deviations
	p := o.params
	relative := p.RelativeFloor
	if s.Measures == signatures.KindPayloadSize {
		relative = p.PayloadRelativeFloor
	}
	of := math.Abs(median)
	if whole := wholeOf(s); whole > 0 && of <= whole {
		// A hit ratio of 99% that falls to 97% trebles the misses, which is
		// what a cache's worth is lost by.
		of = math.Min(of, whole-of)
	}
	spread := p.MADScale * medianSorted(deviations)
	scale := math.Max(spread, math.Max(relative*of, unitFloor(s, p)))
	if scale <= 0 {
		scale = p.UnitFloor
	}
	out := reference{median: median, scale: scale, unstepped: scale, noise: s.Noise, spread: spread, buckets: len(points)}
	if mean, deviation, ok := completionSteps(s, sorted, median, spread); ok {
		least := math.Max(relative*mean, unitFloor(s, p))
		out.median, out.spread, out.stepped, out.unstepped, out.empties = mean, deviation, true, least, emptyRun(points, p.ConfirmBuckets)
		out.scale = math.Max(least, math.Max(deviation, completionScaleFloor/s.Bucket.Seconds()))
	}
	if s.Kind == SeriesLatency && !s.sampled() {
		if n := len(sorted); n > 0 {
			upper := sorted[int(p.UpperSpread*float64(n-1))] - median
			out.scale, out.spread = math.Max(out.scale, upper), math.Max(out.spread, upper)
			out.unstepped = out.scale
		}
		counts := sorted[:0]
		for _, p := range points {
			if p.Count > 0 {
				counts = append(counts, float64(p.Count))
			}
		}
		sort.Float64s(counts)
		out.count = medianSorted(counts)
	}
	if s.sampled() {
		// Most buckets of a rare event hold none, so their median says
		// nothing of its rate.
		mean, n := o.usualMean(points, s, out)
		out.median = mean
		if s.Dispersion > 0 {
			// As if one more had happened: none so far is not never.
			out.noise = math.Sqrt(s.Dispersion * (mean + s.Dispersion/n))
		}
	}
	return out
}

// sampled reports whether how far the series moves by chance is known.
func (s Series) sampled() bool { return s.Dispersion > 0 || s.Noise > 0 }

// Buckets further than incidentZ standard errors from a baseline's mean are an
// incident in it, not its usual level, unless they are more than
// incidentMaxShare of it.
const (
	incidentZ        = 5
	incidentMaxShare = 0.25
)

// usualMean is the mean of a baseline's points by count, and the sum of their
// counts, without a brief incident: one outage must neither raise what later
// failures are measured from nor widen its noise. robust is the points' median
// and its scale.
func (o *detectOutput) usualMean(points []SeriesPoint, s Series, robust reference) (float64, float64) {
	mean, n := weightedMean(points)
	all, total := mean, n
	if robust.median > 0 {
		// An incident may hold most of what the mean adds up.
		mean = robust.median
	}
	kept := -1
	// Each pass measures every point from the mean of those the last one
	// kept; it settles within a few.
	for range 20 {
		noise := s.Noise
		if s.Dispersion > 0 {
			noise = math.Sqrt(s.Dispersion * mean)
		}
		sum, count, used := 0.0, 0.0, 0
		for _, p := range points {
			weight := float64(max(p.Count, 1))
			// One event more is never an incident, however rare they are.
			if math.Abs(p.Value-mean) > incidentZ*math.Max(robust.scale, noise/math.Sqrt(weight))+s.Dispersion/weight {
				continue
			}
			sum, count, used = sum+p.Value*weight, count+weight, used+1
		}
		if float64(len(points)-used) > incidentMaxShare*float64(len(points)) {
			return all, total
		}
		next := sum / math.Max(count, 1)
		if used == kept && next == mean {
			break
		}
		mean, n, kept = next, math.Max(count, 1), used
	}
	return mean, n
}

// weightedMean is the points' mean by their counts, and the sum of those.
func weightedMean(points []SeriesPoint) (float64, float64) {
	sum, n := 0.0, 0.0
	for _, p := range points {
		weight := float64(max(p.Count, 1))
		sum, n = sum+p.Value*weight, n+weight
	}
	n = math.Max(n, 1)
	return sum / n, n
}

// score is a point's robust z against a reference, never scaled below the
// point's own sampling error where that is known.
func (o *detectOutput) score(ref reference, point SeriesPoint) float64 {
	scale := ref.scale
	if ref.noise > 0 && point.Count > 0 {
		scale = math.Max(scale, o.params.SamplingErrors*ref.noise/math.Sqrt(float64(point.Count)))
	}
	away := point.Value - ref.median
	if ref.apart > 0 {
		away = math.Copysign(math.Max(math.Abs(away)-ref.apart, 0), away)
	}
	return away / scale
}

func medianSorted(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// wholeOf is the whole a cache's hit ratio is a share of, in its unit, 0 for
// every other series.
func wholeOf(s Series) float64 {
	if s.Measures != signatures.KindCacheHit {
		return 0
	}
	switch strings.ToLower(strings.TrimSpace(s.Unit)) {
	case "%", "percent":
		return 100
	case "ratio", "1":
		return 1
	}
	return 0
}

// Scale floors of kinds whose unit has none of its own.
const (
	// evictionFloor finds one pod more: an evicted pod stays until it is
	// collected.
	evictionFloor = 0.2
	// waitFloor is seconds waited per second: a twentieth of one session.
	waitFloor = 0.05
)

// unitFloor is the smallest scale a series' unit allows: 5 ms of latency, 0.5
// points of error rate, a tenth of a request per second, 1 KiB of response, 10
// messages of backlog.
func unitFloor(s Series, p DetectParams) float64 {
	switch {
	case s.Measures == signatures.KindPayloadSize:
		return p.PayloadFloorBytes
	case s.Unit == SeriesUnitMessages && (s.Measures == signatures.KindQueueDepth || s.Measures == signatures.KindConsumerLag):
		return p.BacklogFloor
	case s.Measures == signatures.KindEviction && (s.Unit == "pods" || s.Unit == "count"):
		return evictionFloor
	case s.Measures == signatures.KindDBWait && strings.Contains(s.Unit, "/") && timed(s):
		of, _, _ := strings.Cut(strings.ToLower(s.Unit), "/")
		seconds, _ := secondsPer(of)
		return waitFloor / seconds
	case s.Measures == signatures.KindCacheHit && wholeOf(s) == 1:
		return p.ErrorRateFloorPct / 100
	}
	switch s.Kind {
	case SeriesLatency:
		return p.LatencyFloorMs
	case SeriesErrorRate:
		if s.Unit == "ratio" {
			return p.ErrorRateFloorPct / 100
		}
		return p.ErrorRateFloorPct
	case SeriesThroughput:
		return p.ThroughputFloor
	}
	switch strings.ToLower(strings.TrimSpace(s.Unit)) {
	case "ms", "millisecond", "milliseconds":
		return p.LatencyFloorMs
	case "s", "second", "seconds":
		return p.LatencyFloorMs / 1e3
	case "us", "µs", "microsecond", "microseconds":
		return p.LatencyFloorMs * 1e3
	case "ns", "nanosecond", "nanoseconds":
		return p.LatencyFloorMs * 1e6
	case "%", "percent", SeriesUnitPer100Requests, SeriesUnitPer100Messages:
		return p.ErrorRateFloorPct
	case "score":
		return p.ScoreFloor
	}
	return 0
}

// completionSteps is the mean and standard deviation of a rate's usual buckets
// (sorted) when they go up and down by single completions, as those of a steady
// rate that is no whole number per bucket do for good. The median and the deviation
// from it are then those of whole completions: they jump by one, or say that nothing
// varies. A rate that was always the same has no steps: one completion less is a
// change of it. An incident among the buckets is left out. Where half of the buckets
// or more have nothing in them, completions may come several at once, as those of
// VUsers in lockstep do: the steps are then as large as such a group usually is. A
// few buckets say little of how these vary, and it is taken to be by as much as
// groups at random do, as if one more had come.
func completionSteps(s Series, sorted []float64, usual, spread float64) (mean, deviation float64, ok bool) {
	if s.Kind != SeriesThroughput || s.Unit != "1/s" || s.Bucket <= 0 || s.sampled() || usual < 0 || len(sorted) == 0 {
		return 0, 0, false
	}
	one := 1 / s.Bucket.Seconds()
	step, empty := one, sorted[(len(sorted)-1)/2] == 0
	if empty {
		held := sorted[sort.Search(len(sorted), func(i int) bool { return sorted[i] > 0 }):]
		usual, spread, step = 0, 0, math.Max(one, medianSorted(held))
	}
	if spread > completionMaxSpread*one {
		return 0, 0, false
	}
	stepped, n, sum, squares := 0, 0.0, 0.0, 0.0
	for _, v := range sorted {
		away := v - usual
		if math.Abs(away) > baselineAdmitZ*math.Max(step, spread) {
			continue
		}
		n, sum, squares = n+1, sum+away, squares+away*away
		if math.Abs(away) > one/4 && (empty || math.Abs(away) < one*3/2) {
			stepped++
		}
	}
	if stepped == 0 || float64(stepped) < completionStepShare*float64(len(sorted)) {
		return 0, 0, false
	}
	mean, deviation = usual+sum/n, math.Sqrt(math.Max(0, squares/n-sum/n*sum/n))
	if empty {
		deviation = math.Max(deviation, math.Sqrt((mean+step/n)*step))
	}
	return mean, deviation, true
}

// emptyRun is how many buckets in a row may have nothing in them: the most that
// did, or as many as chance strings together where they fall anywhere. Where most
// are empty such runs are common, and a longer one is asked for. One run that is
// longer than that by the other buckets, and long enough to confirm a change, was an
// outage, not what is usual. Two such are how the rate goes, and so is one that is
// much of the baseline.
func emptyRun(points []SeriesPoint, confirm int) int {
	most, second, run, empty := 0, 0, 0, 0
	for i, p := range points {
		if p.Value == 0 {
			run, empty = run+1, empty+1
		}
		if p.Value != 0 || i == len(points)-1 {
			most, second, run = max(most, run), max(second, min(most, run)), 0
		}
	}
	if empty == 0 || empty == len(points) {
		return most
	}
	if most >= confirm && float64(most) <= incidentMaxShare*float64(len(points)) {
		// As if one more had been empty: none in the rest is not never.
		if usual := chanceEmptyRun(empty-most+1, len(points)-most+1); most > usual && second <= usual {
			return usual
		}
	}
	return max(most, chanceEmptyRun(empty, len(points)))
}

// chanceEmptyRun is the longest run of empty buckets that chance makes of so many
// of n.
func chanceEmptyRun(empty, n int) int {
	share, chance := float64(empty)/float64(n), emptyRunChance
	if share > 0.5 {
		chance = mostlyEmptyRunChance
	}
	return int(math.Ceil(math.Log(chance)/math.Log(share))) - 1
}

// segments splits a series' time-ordered points into the level spans that
// contain them, without copying. Points outside every span (ramps, pauses)
// are never judged; a span's points still include gaps, which usable skips.
func segments(s Series, levels []LoadLevel) [][]SeriesPoint {
	out := make([][]SeriesPoint, len(levels))
	for i, level := range levels {
		s := s.over(level)
		first := sort.Search(len(s.Points), func(j int) bool { return !s.Points[j].At.Before(level.Start) })
		last := first
		for last < len(s.Points) && s.within(s.Points[last], level) {
			last++
		}
		out[i] = s.Points[first:last]
	}
	return out
}

// within reports whether a point's bucket lies inside a level span.
func (s Series) within(p SeriesPoint, level LoadLevel) bool {
	// A coarsened bucket holds samples to its end, so it must fit whole.
	if s.Observation == ObservationSnapshot && s.Native == 0 {
		return p.At.Before(level.End)
	}
	return !p.At.Add(s.Bucket).After(level.End.Add(time.Millisecond))
}

// usable reports whether a point holds a value to judge.
func usable(p SeriesPoint) bool {
	return p.Valid && !math.IsNaN(p.Value) && !math.IsInf(p.Value, 0)
}

// usableForSeries reports whether a point holds a value to judge for s.
// Browser document series require a present, valid DocumentWindow at the
// bucket's UTC timestamp so invalid or pause-bridging buckets are excluded.
func usableForSeries(s Series, p SeriesPoint) bool {
	if !usable(p) {
		return false
	}
	if s.Kind == SeriesBrowserDocument {
		if s.Document == nil {
			return false
		}
		w, ok := s.Document.Windows[p.At.UTC()]
		if !ok || w.Invalid {
			return false
		}
	}
	return true
}

// levelGroups groups level indexes that offer the same load, in order of
// their first span.
func levelGroups(levels []LoadLevel, tolerance float64) [][]int {
	var groups [][]int
	for i, l := range levels {
		placed := false
		for g := range groups {
			if sameLoad(levels[groups[g][0]], l, tolerance) {
				groups[g] = append(groups[g], i)
				placed = true
				break
			}
		}
		if !placed {
			groups = append(groups, []int{i})
		}
	}
	return groups
}

// LevelGroups groups the indexes of levels detection judges as one load.
func LevelGroups(levels []LoadLevel) [][]int {
	return levelGroups(levels, DefaultDetectParams.LevelTolerance)
}

// SameLevel reports whether detection compares two levels.
func SameLevel(a, b LoadLevel) bool { return sameLoad(a, b, DefaultDetectParams.LevelTolerance) }

// inRun compares each bucket with earlier buckets at the same load in this
// run. The baseline is the first buckets of the level, so a slow drift is
// measured against where the level began.
func (o *detectOutput) inRun(s Series, levels []LoadLevel) {
	p, whole := o.params, s
	spans := segments(s, levels)
	short := false
	groups := levelGroups(levels, p.LevelTolerance)
	if s.Kind == SeriesBrowserDocument {
		groups = make([][]int, len(levels))
		for i := range levels {
			groups[i] = []int{i}
		}
	}
	for _, group := range groups {
		// Levels of one load share their baseline, and so their bucket.
		s := whole.over(levels[group[0]])
		minimum := p.minBaseline(s)
		var baseline []SeriesPoint
		var ref reference
		// Whether the level ever had enough baseline to judge; an onset can
		// later prune it below the minimum.
		judged := false
		usual := &usualExcursions{}
		skippedInvalidWindow := false
		rebuild := func() reference {
			return o.reference(baseline, s)
		}
		for _, index := range group {
			if s.Kind == SeriesBrowserDocument {
				var usableSpan []SeriesPoint
				for _, point := range spans[index] {
					if usableForSeries(s, point) {
						usableSpan = append(usableSpan, point)
					}
				}
				if len(usableSpan) > 0 && !browserSourceWindowsWithin(s, usableSpan, levels[index]) {
					skippedInvalidWindow = true
					continue
				}
			}
			label := levels[index].Label()
			d := o.newDetector(s, ScopeTime, label, BaselineRef{Qualification: BaselineSameRun}, len(spans[index]))
			d.before = func(at time.Time) []SeriesPoint {
				return baseline[:sort.Search(len(baseline), func(i int) bool { return !baseline[i].At.Before(at) })]
			}
			d.usual, d.baselineBuckets = usual, max(len(baseline), minimum)
			if judged {
				d.line(baseline)
			}
			for _, point := range spans[index] {
				if !usableForSeries(s, point) {
					continue
				}
				if !judged {
					baseline = append(baseline, point)
					usual.first = append(usual.first, point)
					if len(baseline) == minimum {
						ref, judged = rebuild(), true
						d.line(baseline)
					}
					d.skip(point)
					continue
				}
				d.ref = ref
				z := d.score(ref, point)
				onset := d.observe(point, z)
				if !onset.IsZero() {
					// Buckets from the onset on were never baseline.
					kept := baseline[:0]
					for _, b := range baseline {
						if b.At.Before(onset) {
							kept = append(kept, b)
						}
					}
					baseline = kept
					if len(baseline) >= minimum {
						ref = rebuild()
					}
				}
				if len(baseline) < p.MaxBaselineBuckets && d.quiet() && math.Abs(z) <= baselineAdmitZ {
					baseline = append(baseline, point)
					ref = rebuild()
				}
			}
			d.done()
		}
		if !judged && !skippedInvalidWindow {
			short = true
		}
	}
	if short {
		o.insufficient[s.ID] = true
	}
}

// baselineAdmitZ is how far a quiet bucket may sit from the baseline and
// still join it; onsetSupport how far below the best change point's score a
// start may be and still widen the onset's uncertainty. arrivalShare is how much
// of the difference between two levels a change must make at once to begin
// where the second does (arrival).
const (
	baselineAdmitZ = 3
	onsetSupport   = 4
	arrivalShare   = 0.5
	// completionStepShare is the share of a baseline's buckets that differ by one
	// completion where its rate goes up and down by them (completionSteps), and
	// completionMaxSpread the robust spread, in completions, over which the steps
	// no longer matter. completionScaleFloor is the least scale of such a rate, in
	// completions a bucket: the buckets of a steady rate hardly vary where few of
	// them differ, and one that comes late would then be a change.
	completionStepShare  = 0.05
	completionMaxSpread  = 1.5
	completionScaleFloor = 0.4
	// emptyRunChance is that of a run of empty buckets long enough to say that a
	// rate stopped, were they independent, and mostlyEmptyRunChance that where most
	// buckets are empty anyway.
	emptyRunChance       = 0.01
	mostlyEmptyRunChance = 0.001
)

// maxDeviceBursts bounds the bursts one device series keeps (plus its first
// and last).
const maxDeviceBursts = 200

// boundDeviceBursts bounds each device series' bursts, after detection so
// the symptoms are known: a series keeps every burst a symptom's hypothesis
// would use (relevantBursts), its first and last, and up to maxDeviceBursts
// in all of the rest spread evenly over the run by onset, recurring ones only
// in the room the others leave. The cut bursts' time is marked: the series
// says nothing there.
func (o *detectOutput) boundDeviceBursts(isDevice, isSymptom func(Anomaly) bool) {
	bySeries := map[string][]Anomaly{}
	var symptoms []Anomaly
	for _, a := range o.anomalies {
		switch {
		case isDevice(a):
			bySeries[a.Series] = append(bySeries[a.Series], a)
		case isSymptom(a):
			symptoms = append(symptoms, a)
		}
	}
	cut := map[string]bool{}
	for _, series := range sortedKeys(bySeries) {
		bursts := bySeries[series]
		if len(bursts) <= maxDeviceBursts+2 {
			continue
		}
		sort.SliceStable(bursts, func(i, j int) bool { return bursts[i].Onset.Before(bursts[j].Onset) })
		keep := map[string]bool{bursts[0].ID: true, bursts[len(bursts)-1].ID: true}
		for _, a := range relevantBursts(symptoms, bursts, o.lead) {
			keep[a.ID] = true
		}
		var fresh, recurring []Anomaly
		for _, a := range bursts {
			switch {
			case keep[a.ID]:
			case a.Recurring:
				recurring = append(recurring, a)
			default:
				fresh = append(fresh, a)
			}
		}
		for _, rest := range [][]Anomaly{fresh, recurring} {
			// Evenly by onset: the i-th of slots picks rest[i*len/slots].
			slots := min(maxDeviceBursts+2-len(keep), len(rest))
			for i := range max(slots, 0) {
				keep[rest[i*len(rest)/slots].ID] = true
			}
		}
		for _, a := range bursts {
			if !keep[a.ID] {
				cut[a.ID] = true
				o.burstsCut++
				o.judged.markCut(series, a.Onset, a.End)
			}
		}
	}
	if len(cut) == 0 {
		return
	}
	kept := o.anomalies[:0]
	for _, a := range o.anomalies {
		if !cut[a.ID] {
			kept = append(kept, a)
		}
	}
	o.anomalies = kept
}

// againstBaseline compares each bucket of a level with the baseline run's
// buckets at the same load, and with those of the runs before it where enough
// of them compare.
func (o *detectOutput) againstBaseline(s Series, levels []LoadLevel, b Series, baselineLevels []LoadLevel, ref BaselineRef, history []RunHistory) {
	p, whole, wholeBaseline := o.params, s, b
	spans := segments(s, levels)
	baselineSpans := segments(b, baselineLevels)
	whole.Dispersion, whole.Noise = max(s.Dispersion, b.Dispersion), max(s.Noise, b.Noise)
	short := false
	for index, level := range levels {
		if len(spans[index]) == 0 {
			continue
		}
		s, b := whole.over(level), wholeBaseline
		minimum := p.minBaseline(s)
		var used []SeriesPoint
		for bi, bl := range baselineLevels {
			if sameLoad(level, bl, p.LevelTolerance) {
				b = wholeBaseline.over(bl)
				if len(s.Widths) > 0 && len(b.Widths) > 0 && !s.sampled() && max(s.Bucket, b.Bucket)*10 > min(s.Bucket, b.Bucket)*11 {
					// Percentiles of few and of many requests differ by
					// themselves.
					continue
				}
				for _, point := range baselineSpans[bi] {
					if usableForSeries(b, point) {
						used = append(used, point)
					}
				}
			}
		}
		if len(used) < minimum {
			short = true
			continue
		}
		refs := []reference{o.reference(used, s)}
		for _, run := range history {
			if b.Between > 0 {
				// They hold other devices of its name, or none.
				break
			}
			if r, ok := run.at(s, level, p.LevelTolerance); ok {
				refs = append(refs, r)
			}
		}
		usual, runs := o.rolling(refs)
		ref.Runs = runs
		d := o.newDetector(s, ScopeLoad, level.Label(), ref, len(spans[index]))
		d.before, d.beforeBucket = func(time.Time) []SeriesPoint { return used }, b.Bucket
		d.baselineBuckets = len(used)
		d.line(used)
		d.ref = usual
		d.ref.apart = DeviceApartSDs * b.Between
		if runs > 0 {
			d.newest = &refs[0].median
		}
		for _, point := range spans[index] {
			if usableForSeries(s, point) {
				d.observe(point, d.score(d.ref, point))
			}
		}
		d.done()
	}
	if short {
		o.insufficient[s.ID] = true
	}
}

func pointValues(points []SeriesPoint) []float64 {
	out := make([]float64, len(points))
	for i, p := range points {
		out[i] = p.Value
	}
	return out
}

// detector runs a two-sided CUSUM over one level span of one series.
type detector struct {
	o        *detectOutput
	series   Series
	scope    string
	level    string
	baseline BaselineRef
	ref      reference
	points   []SeriesPoint
	zs       []float64
	last     time.Time
	dirs     [2]direction
	// before gives the baseline buckets a change at a time is measured from,
	// in time order, and beforeBucket their width.
	before       func(at time.Time) []SeriesPoint
	beforeBucket time.Duration
	// steps and excursions are what the current stretch of points held.
	steps      []indexSpan
	excursions []excursion
	// empty counts the latest buckets with nothing in them.
	empty int
	// usual is what went before at this load, nil where that is another run's.
	usual *usualExcursions
	// newest is the baseline run's own usual value, where ref is that of
	// several runs.
	newest *float64
	levelTest
}

// indexSpan is a run of a detector's points, to exclusive.
type indexSpan struct{ from, to int }

// direction is one side of the CUSUM: index 0 watches increases, 1 decreases.
type direction struct {
	sign     float64
	sum      float64
	lastZero int
	// alarmRun counts consecutive buckets beyond K from the one that brought
	// the sum to H, or alone added SpikeH.
	alarmRun int
	// high is the bucket since which the sum has been at H, -1 for none, and
	// highSum the sum there.
	high    int
	highSum float64
	// The first bucket of an excursion that may yet be a spike, -1 for none,
	// and the sum and run before it.
	spike    int
	spikeSum float64
	spikeRun scoreRun
	// run is of the scores since the CUSUM was last zero.
	run         scoreRun
	active      bool
	onset       int
	uncertainty time.Duration
	ref         reference
	against     []timeSpan
	peak        float64
	inBand      int
}

func (o *detectOutput) newDetector(s Series, scope, level string, baseline BaselineRef, capacity int) *detector {
	d := &detector{o: o, series: s, scope: scope, level: level, baseline: baseline, beforeBucket: s.Bucket, points: make([]SeriesPoint, 0, capacity), zs: make([]float64, 0, capacity)}
	d.dirs[0] = direction{sign: 1, lastZero: -1, spike: -1, high: -1}
	d.dirs[1] = direction{sign: -1, lastZero: -1, spike: -1, high: -1}
	return d
}

// skip notes a bucket that was not tested, so gaps are measured from it.
func (d *detector) skip(point SeriesPoint) { d.last = point.At }

// quiet reports whether neither side holds an anomaly, an alarm or a pending
// spike. Ordinary noise beyond K stays quiet, so the baseline keeps its spread.
func (d *detector) quiet() bool {
	for _, dir := range d.dirs {
		if dir.active || dir.sum >= d.o.params.QuietH || dir.spike >= 0 {
			return false
		}
	}
	return true
}

// score is a bucket's robust z against a reference. With more buckets in a row
// empty than its baseline ever had, a rate has stopped, however few completions a
// bucket has: that is no step from one to the next.
func (d *detector) score(ref reference, point SeriesPoint) float64 {
	if d.empty++; point.Value != 0 {
		d.empty = 0
	}
	if d.empty <= ref.empties {
		return d.o.score(ref, point)
	}
	ref.scale = ref.unstepped
	z := d.o.score(ref, point)
	if d.empty == ref.empties+1 {
		// It had stopped since the first of them, which is where the onset is.
		for i := len(d.zs) - 1; i >= 0 && i > len(d.zs)-d.empty; i-- {
			d.zs[i] = z
		}
		// Too few of them had looked unusual to keep the sum above zero, so the
		// onset may lie before it last was, but in no earlier anomaly.
		began := max(len(d.zs)-d.empty, -1)
		for _, step := range d.steps {
			began = max(began, step.to-1)
		}
		for k := range d.dirs {
			if dir := &d.dirs[k]; dir.sign < 0 && !dir.active && dir.spike < 0 {
				dir.lastZero = min(dir.lastZero, began)
			}
		}
	}
	return z
}

// observe tests one bucket and returns the onset time when it confirms one.
func (d *detector) observe(point SeriesPoint, z float64) time.Time {
	p := d.o.params
	// Archived windows are not all exactly as wide, so half a bucket is allowed.
	if !d.last.IsZero() && d.series.Bucket > 0 && point.At.Sub(d.last) > time.Duration(p.MaxGapBuckets+1)*d.series.Bucket+d.series.Bucket/2 {
		// Too long without data to call anything continuous.
		d.finish()
		d.points, d.zs, d.steps, d.excursions = d.points[:0], d.zs[:0], d.steps[:0], d.excursions[:0]
		for i := range d.dirs {
			d.dirs[i] = direction{sign: d.dirs[i].sign, lastZero: -1, spike: -1, high: -1}
		}
	}
	d.last = point.At
	d.o.judged.markSpan(d.scope, d.series.ID, point.At, point.At.Add(d.series.Bucket))
	d.points = append(d.points, point)
	d.zs = append(d.zs, z)
	i := len(d.points) - 1
	weight := countWeight(d.ref, point)
	var confirmed time.Time
	d.tested++
	for k := range d.dirs {
		dir := &d.dirs[k]
		if d.step(dir, i, weight) {
			confirmed = d.points[dir.onset].At
		}
		// An excursion still pending may be a spike, which is no change.
		if dir.spike < 0 {
			d.strayed = math.Max(d.strayed, d.ref.strayed(dir.run))
		}
	}
	return confirmed
}

// step tests bucket i on one side, and reports whether it confirms an onset.
func (d *detector) step(dir *direction, i int, weight float64) bool {
	p := d.o.params
	x := dir.sign * d.zs[i]
	previous := dir.sum
	dir.sum = math.Max(0, dir.sum+weight*(x-p.K))
	run := dir.run
	dir.run.add(weight * x)
	defer func() {
		if dir.sum == 0 {
			dir.run = scoreRun{}
		}
	}()
	if dir.active {
		dir.peak = math.Max(dir.peak, x)
		if x <= p.K {
			dir.inBand++
		} else {
			dir.inBand = 0
		}
		if dir.inBand >= p.RecoveryBuckets {
			d.close(dir, i-p.RecoveryBuckets+1, i, true)
			dir.sum, dir.lastZero, dir.alarmRun, dir.high = 0, i, 0, -1
		}
		return false
	}
	if dir.spike >= 0 {
		furthest := 0.0
		for _, z := range d.zs[dir.spike:i] {
			furthest = math.Max(furthest, dir.sign*z)
		}
		if x <= math.Max(p.K, p.SpikeReturn*furthest) {
			// The excursion was too short for an onset.
			d.spikeAt(dir, i)
			// Its contribution leaves the CUSUM, and no later change point
			// may start at or before it.
			dir.sum = math.Max(0, dir.spikeSum+weight*(x-p.K))
			dir.run = dir.spikeRun
			dir.run.add(weight * x)
			dir.lastZero = max(dir.lastZero, i-1)
			dir.spike, dir.alarmRun, dir.high = -1, 0, -1
			if dir.sum == 0 {
				dir.lastZero = i
			}
			return false
		}
		if i-dir.spike >= p.SpikeBuckets {
			dir.spike = -1
		}
	}
	// Only buckets beyond K confirm an onset, from the one that raised the
	// alarm or was far out alone, so noise that happened to precede a change
	// cannot complete it.
	alone := weight*(x-p.K) >= p.SpikeH
	if x > p.K && (dir.sum >= p.H || alone || dir.alarmRun > 0) {
		dir.alarmRun++
	} else {
		dir.alarmRun = 0
	}
	switch {
	case dir.sum < p.H:
		dir.high = -1
	case dir.high < 0:
		dir.high, dir.highSum = i, dir.sum
	}
	// Steps of single completions leave some buckets of a changed rate within K for
	// good. There those after the alarm confirm it together: they are beyond K on
	// average where the sum still grew.
	together := d.ref.stepped && dir.high >= 0 && i-dir.high >= p.ConfirmBuckets && dir.sum > dir.highSum
	opened := (dir.alarmRun >= p.ConfirmBuckets || together) && dir.sum >= p.H
	switch {
	case opened:
		d.open(dir, i)
	case dir.alarmRun == 1 && alone:
		// This bucket alone is far out; those after it decide whether it was
		// a spike.
		dir.spike, dir.spikeSum, dir.spikeRun = i, previous, run
	}
	if dir.sum == 0 {
		dir.lastZero = i
	}
	return opened
}

// open declares an onset confirmed at bucket i. The onset is the maximum-
// likelihood change point of a mean shift in the standardized scores since
// the CUSUM last left zero: the start t maximizing S(t)^2/n(t) over the
// suffix from t to i. Every start within two log-likelihood units of the
// best widens the onset's uncertainty.
func (d *detector) open(dir *direction, i int) {
	floor := dir.lastZero + 1
	scores := make([]float64, i-floor+1)
	best, onset, sum := 0.0, i, 0.0
	for j := i; j >= floor; j-- {
		sum += dir.sign * d.zs[j]
		if sum > 0 {
			scores[j-floor] = sum * sum / float64(i-j+1)
		}
		if scores[j-floor] > best {
			best, onset = scores[j-floor], j
		}
	}
	var spread time.Duration
	for j := floor; j <= i; j++ {
		if scores[j-floor] > 0 && best-scores[j-floor] <= onsetSupport {
			spread = max(spread, absDuration(d.points[j].At.Sub(d.points[onset].At)))
		}
	}
	s := d.series
	dir.active, dir.onset, dir.ref, dir.inBand, dir.alarmRun, dir.high = true, onset, d.ref, 0, 0, -1
	dir.spike = -1
	dir.uncertainty = spread + s.Bucket + s.clock()
	if _, _, ok := explainedSeries(s.ID); ok && d.before != nil {
		dir.against = bucketSpans(d.before(d.points[onset].At), d.beforeBucket)
	}
	// The buckets before the onset, noise that kept the sum above zero, are no
	// part of what changed.
	dir.peak, dir.run = 0, scoreRun{}
	for j := onset; j <= i; j++ {
		dir.peak = math.Max(dir.peak, dir.sign*d.zs[j])
		dir.run.add(countWeight(d.ref, d.points[j]) * dir.sign * d.zs[j])
	}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// close ends an active anomaly at bucket end (exclusive); recovered says
// whether in-band buckets ended it rather than the span. When the series was back
// long before, it ends there instead, and the buckets from there to last are
// watched again, so the side may be active once more.
func (d *detector) close(dir *direction, end, last int, recovered bool) {
	back := d.returned(dir, end, last)
	if back > 0 {
		end, recovered = back, true
	}
	if back > 0 && end-dir.onset < d.o.params.ConfirmBuckets {
		// As short as this it is no change.
		dir.spike = dir.onset
		d.spikeAt(dir, end)
	} else {
		d.settle(dir, end, recovered)
	}
	dir.against, dir.active = nil, false
	if back > 0 {
		dir.sum, dir.run, dir.lastZero, dir.alarmRun, dir.spike, dir.high = 0, scoreRun{}, back-1, 0, -1, -1
		for i := back; i <= last; i++ {
			d.step(dir, i, countWeight(d.ref, d.points[i]))
		}
	}
}

// returned is the bucket from which a series was back at its reference before
// its anomaly ended, 0 for none. An anomaly ends once RecoveryBuckets in a row are
// back, which one that keeps going up and down about its usual level may never
// have. It is back on average where as many buckets as a baseline takes are
// within K of the baseline's own average, by a standard error more, and what
// follows bears it out (stayedBack).
func (d *detector) returned(dir *direction, end, last int) int {
	p := d.o.params
	n := p.minBaseline(d.series)
	if last+1-n <= dir.onset {
		return 0
	}
	usual := d.usualScore(dir)
	most, sum, squares := usual+p.K, 0.0, 0.0
	// away is the sum of the scores from the onset to the window.
	away, next := dir.sign*d.zs[dir.onset], 0
	for i := dir.onset + 1; i <= last; i++ {
		x := dir.sign * d.zs[i]
		sum, squares = sum+x, squares+x*x
		from := i - n + 1
		if from <= dir.onset {
			continue
		}
		if from >= end {
			return 0
		}
		mean := sum / float64(n)
		if from >= next && mean+math.Sqrt(math.Max(0, squares/float64(n)-mean*mean)/float64(n)) <= most {
			back, until := d.stayedBack(dir, from, last, usual, away/float64(from-dir.onset))
			if back {
				return from
			}
			// Nor is it back from any bucket up to there.
			next = until + 1
		}
		x = dir.sign * d.zs[from]
		sum, squares, away = sum-x, squares-x*x, away+x
	}
	return 0
}

// stayedBack reports whether the buckets from from on say that a series is at its
// usual score rather than still at the level of its anomaly, and else the bucket
// that spoke for the latter. A few of a mild change look usual by chance, or by
// turns, so the less it was the more of them it takes: the likelihood of the one
// against that of the other must reach what an onset takes (H).
func (d *detector) stayedBack(dir *direction, from, last int, usual, level float64) (bool, int) {
	apart, sum := level-usual, 0.0
	for i := from; i <= last; i++ {
		sum += apart * (usual + apart/2 - dir.sign*d.zs[i])
		if sum >= d.o.params.H {
			return true, i
		}
		if sum <= 0 {
			return false, i
		}
	}
	return false, last
}

// usualScore is how far to an anomaly's side its baseline's own buckets lie on
// average, which is not nothing where they go up and down by steps, or further to
// one side. Between several runs' baselines it is taken as nothing.
func (d *detector) usualScore(dir *direction) float64 {
	if d.before == nil || d.newest != nil {
		return 0
	}
	points, sum := d.before(d.points[dir.onset].At), 0.0
	for _, point := range points {
		sum += math.Max(-baselineAdmitZ, math.Min(dir.sign*d.o.score(dir.ref, point), baselineAdmitZ))
	}
	return math.Max(0, sum/math.Max(1, float64(len(points))))
}

// settle records an anomaly that ended at bucket end (exclusive).
func (d *detector) settle(dir *direction, end int, recovered bool) {
	s := d.series
	onsetAt := d.points[dir.onset].At
	var endAt time.Time
	if recovered {
		endAt = d.points[end].At
	} else {
		endAt = d.points[len(d.points)-1].At.Add(s.Bucket)
		end = len(d.points)
	}
	at, spread := d.arrival(dir, end)
	if at == 0 {
		d.record(dir, dir.onset, end, onsetAt, endAt, recovered, dir.uncertainty, dir.peak)
	} else {
		peakOf := func(from, to int) float64 {
			peak := 0.0
			for _, z := range d.zs[from:to] {
				peak = math.Max(peak, dir.sign*z)
			}
			return peak
		}
		changed := d.points[at].At
		d.record(dir, dir.onset, at, onsetAt, changed, false, dir.uncertainty, peakOf(dir.onset, at))
		d.o.anomalies[len(d.o.anomalies)-1].Superseded = true
		d.record(dir, at, end, changed, endAt, recovered, spread+s.Bucket+s.clock(), peakOf(at, end))
	}
}

// arrival is the bucket at which a change began in earnest within an anomaly
// that noise opened, 0 for none, and how far off it may be. Noise keeps an
// anomaly open until RecoveryBuckets in a row are back, and a change that
// arrives before then would take the noise's onset. It is where two levels fit
// the scores best, the later one farther out, when
//   - what came before is no further out than a baseline's own buckets go,
//   - the two levels differ by what one bucket far out alone adds (SpikeH),
//     and the buckets on either side by arrivalShare of that, so that a gradual
//     change keeps its start.
func (d *detector) arrival(dir *direction, end int) (int, time.Duration) {
	p := d.o.params
	zs, n := d.zs[dir.onset:end], end-dir.onset
	side := p.ConfirmBuckets
	if n < 2*side {
		return 0, 0
	}
	mean := func(from, to int) float64 {
		sum := 0.0
		for _, z := range zs[from:to] {
			sum += dir.sign * z
		}
		return sum / float64(to-from)
	}
	total := mean(0, n) * float64(n)
	gains := make([]float64, n)
	at, best, before := 0, 0.0, 0.0
	for t := 1; t < n; t++ {
		before += dir.sign * zs[t-1]
		if t < side || n-t < side {
			continue
		}
		low, high := before/float64(t), (total-before)/float64(n-t)
		if high > low {
			gains[t] = float64(t) * float64(n-t) / float64(n) * (high - low) * (high - low)
		}
		if gains[t] > best {
			at, best = t, gains[t]
		}
	}
	if at == 0 {
		return 0, 0
	}
	low, high := mean(0, at), mean(at, n)
	jump := mean(at, at+side) - mean(at-side, at)
	if low > baselineAdmitZ || high-low < p.SpikeH || jump < arrivalShare*(high-low) {
		return 0, 0
	}
	var spread time.Duration
	for t, gain := range gains {
		if gain > 0 && best-gain <= onsetSupport {
			spread = max(spread, absDuration(d.points[dir.onset+t].At.Sub(d.points[dir.onset+at].At)))
		}
	}
	return dir.onset + at, spread
}

// record adds the anomaly of the buckets from from to end (exclusive).
func (d *detector) record(dir *direction, from, end int, onsetAt, endAt time.Time, recovered bool, uncertainty time.Duration, peak float64) {
	s := d.series
	values := pointValues(d.points[from:end])
	sort.Float64s(values)
	level := medianSorted(values)
	if dir.ref.stepped {
		level = 0
		for _, v := range values {
			level += v / float64(len(values))
		}
	} else if s.sampled() {
		level, _ = weightedMean(d.points[from:end])
	}
	d.steps = append(d.steps, indexSpan{from, end})
	a := d.o.anomaly(s, d.scope, dir.sign, "", onsetAt, endAt, recovered)
	a.OnsetUncertainty, a.Level, a.Baseline = uncertainty, d.level, d.baseline
	a.PeakZ = dir.sign * peak
	a.moved(dir.ref.median, level)
	a.asBaseline = d.newest != nil && dir.sign*(level-*d.newest) < dir.sign*a.Effect/2
	d.o.anomalies = append(d.o.anomalies, a)
	if dir.against != nil {
		d.o.references[a.ID] = dir.against
	}
}

// bucketSpans is the time a series' points cover, consecutive buckets
// joined.
func bucketSpans(points []SeriesPoint, bucket time.Duration) []timeSpan {
	out := []timeSpan{}
	for _, p := range points {
		from, to := p.At, p.At.Add(bucket)
		if n := len(out); n > 0 && !from.After(out[n-1].to) {
			out[n-1].to = latest(out[n-1].to, to)
			continue
		}
		out = append(out, timeSpan{from, to})
	}
	return out
}

// spikeAt records the pending excursion, which ended before bucket end.
func (d *detector) spikeAt(dir *direction, end int) {
	peak := dir.spike
	for i := dir.spike; i < end; i++ {
		if dir.sign*d.zs[i] > dir.sign*d.zs[peak] {
			peak = i
		}
	}
	d.excursions = append(d.excursions, excursion{indexSpan{dir.spike, end}, dir.sign, d.ref.median})
	d.o.spikes = append(d.o.spikes, Spike{Series: d.series.ID, Role: d.series.role(), At: d.points[dir.spike].At.UTC(), Value: d.points[peak].Value, Z: d.zs[peak], Scope: d.scope, Level: d.level,
		Buckets: end - dir.spike, End: d.points[end-1].At.Add(d.series.Bucket).UTC()})
}

// done ends a level: what is still open closes, and how far the series strayed
// joins the tests.
func (d *detector) done() {
	d.finish()
	if d.tested > 0 {
		d.levelTest.series, d.levelTest.scope = d.series.ID, d.scope
		d.o.tests = append(d.o.tests, d.levelTest)
	}
}

// finish closes what is still open when a stretch of points ends.
func (d *detector) finish() {
	for k := range d.dirs {
		dir := &d.dirs[k]
		for dir.active {
			d.close(dir, len(d.points), len(d.points)-1, false)
		}
		if dir.spike >= 0 {
			// No later bucket arrived; as far as the span shows, it was short.
			d.spikeAt(dir, len(d.points))
			dir.spike = -1
		}
	}
	d.correlate()
	d.erratic()
	d.shapes()
	d.usual.note(d)
}

// stableID derives an ID from the values that identify the object, so the
// same inputs always name it the same way.
func stableID(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return prefix + "-" + hex.EncodeToString(sum[:8])
}
