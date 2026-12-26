package api

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Bounds of the charts stored with an analysis.
const (
	// maxRCAChartHypotheses is how many hypotheses, the leading one first, get a chart.
	maxRCAChartHypotheses = 5
	// maxRCAChartSeries is how many series one draws beside the load.
	maxRCAChartSeries = 6
	// maxRCAChartPoints is how many steps its window is divided into.
	maxRCAChartPoints = 120
	// rcaChartDefaultBucket stands in for a series of no known bucket.
	rcaChartDefaultBucket = 10 * time.Second
)

// rcaUnexplainedChartID stands in for a hypothesis's ID on the chart of what no
// hypothesis explains, which has symptoms and no cause.
const rcaUnexplainedChartID = "unexplained"

// rcaChartHypotheses are what an analysis has charts of: its leading hypotheses,
// and last, as if it were one, what none of them explains.
func rcaChartHypotheses(a *rca.Assessment) []rca.Hypothesis {
	leading := rcaLeadingFirst(a)
	out := slices.Clone(leading[:min(len(leading), maxRCAChartHypotheses)])
	if len(a.UnexplainedSymptoms) > 0 {
		out = append(out, rca.Hypothesis{ID: rcaUnexplainedChartID, Symptoms: a.UnexplainedSymptoms, ConfidenceSymptom: a.UnexplainedSymptoms[0]})
	}
	return out
}

// What a chart's series is to its hypothesis.
const (
	rcaChartSymptom       = "symptom"
	rcaChartCause         = "cause"
	rcaChartContradicting = "contradicting"
	rcaChartLoad          = "load"
)

var rcaChartRoleTitles = map[string]string{
	rcaChartSymptom:       "Symptom",
	rcaChartCause:         "Cause",
	rcaChartContradicting: "Against it",
	rcaChartLoad:          "Load",
}

// rcaChartFlatTitle names an indicator of the cause that did not move.
const rcaChartFlatTitle = "Stayed within its baseline"

// RCAHypothesisChart is one hypothesis's symptoms, its causes, what speaks
// against it and the run's load on one time axis. Every series has a value for
// each step from Start; each value is the median of what the series measured in
// that step, except the one its change began in, which is as measured, and those
// of a series with Extreme.
type RCAHypothesisChart struct {
	// HypothesisID is "unexplained" on the chart of what no hypothesis explains.
	HypothesisID string           `json:"hypothesis_id"`
	Start        time.Time        `json:"start"`
	StepMs       int64            `json:"step_ms"`
	Series       []RCAChartSeries `json:"series"`
	// LoadSteps are when the load moved to another level.
	LoadSteps []time.Time `json:"load_steps,omitempty"`
	// Sampled says it was made from the evidence excerpts of an analysis that
	// stored no chart: at most 24 points a change, around the change alone.
	Sampled bool `json:"sampled,omitempty"`
}

// RCAChartSeries is one series of a chart.
type RCAChartSeries struct {
	// Role is symptom, cause, contradicting or load.
	Role   string `json:"role"`
	Series string `json:"series"`
	// Title and RoleTitle name them for people. They are made for the response
	// and are not stored.
	Title     string `json:"title,omitempty"`
	RoleTitle string `json:"role_title,omitempty"`
	Unit      string `json:"unit,omitempty"`
	// Flat says it is another indicator of the cause, which stayed within its
	// baseline.
	Flat bool `json:"flat,omitempty"`
	// Values has null where nothing was measured or judged, and for the load
	// while it was not steady.
	Values []*float64 `json:"values"`
	// Onset is when its change began, give or take OnsetUncertaintyMs; absent
	// for one that did not change.
	Onset              *time.Time `json:"onset,omitempty"`
	OnsetUncertaintyMs int64      `json:"onset_uncertainty_ms,omitempty"`
	// ChangedThroughout says that nothing began at Onset: the series already
	// differed from the baseline run when its load level was first judged. It is
	// made for the response and is not stored.
	ChangedThroughout bool `json:"changed_throughout,omitempty"`
	// Episodes is how often a symptom came, absent when it came once. It is made
	// for the response and is not stored.
	Episodes int `json:"episodes,omitempty"`
	// DurationNote is as a hypothesis's (ReportRootCauseHypothesis.DurationNote). It is
	// made for the response and is not stored.
	DurationNote string `json:"duration_note,omitempty"`
	// Extreme is highest or lowest when each value is that of its step, not the
	// median, which would hide a change that came in bursts or in the tail.
	Extreme string `json:"extreme,omitempty"`
}

// What a chart's series has of each step in place of the median.
const (
	rcaChartHighest = "highest"
	rcaChartLowest  = "lowest"
)

// rcaChartExtreme is which values of a step show a change that no median of them
// does; "" for a step change.
func rcaChartExtreme(x *rca.Anomaly) string {
	switch {
	case x == nil || x.Pattern == "":
		return ""
	case x.Effect < 0:
		return rcaChartLowest
	}
	return rcaChartHighest
}

// RCAHypothesisCharts is a completed analysis's charts.
type RCAHypothesisCharts struct {
	AnalysisID string               `json:"analysis_id"`
	Charts     []RCAHypothesisChart `json:"charts"`
}

// rcaChartPick is a series chosen for a chart, with the change that puts it
// there.
type rcaChartPick struct {
	role   string
	series *rca.Series
	change *rca.Anomaly
	flat   bool
	// gap is the widest distance between the points of a sampled series, whose
	// points say nothing of what lies between them; zero for a whole series.
	gap time.Duration
}

// rcaHypothesisCharts makes the charts of an analysis's leading hypotheses
// from the series it judged. flat names the indicators of a hypothesis that did
// not move.
func rcaHypothesisCharts(a *rca.Assessment, series []rca.Series, levels []rca.LoadLevel, flat func(rca.Hypothesis) []string) []RCAHypothesisChart {
	return rcaChartsFrom(a, series, nil, levels, flat)
}

// rcaChartsFrom is rcaHypothesisCharts with the sampled series' widest gaps.
func rcaChartsFrom(a *rca.Assessment, series []rca.Series, gaps map[string]time.Duration, levels []rca.LoadLevel, flat func(rca.Hypothesis) []string) []RCAHypothesisChart {
	byID := make(map[string]*rca.Series, len(series))
	for i := range series {
		byID[series[i].ID] = &series[i]
	}
	var out []RCAHypothesisChart
	for _, h := range rcaChartHypotheses(a) {
		var quiet []string
		if flat != nil {
			quiet = flat(h)
		}
		picks := rcaChartPicks(a, h, byID, quiet)
		for i := range picks {
			picks[i].gap = gaps[picks[i].series.ID]
		}
		if chart, ok := rcaHypothesisChart(h, picks, levels, a.Detection.Params.LevelSettle); ok {
			out = append(out, chart)
		}
	}
	return out
}

// rcaChartPicks chooses the series of a hypothesis's chart: in turn the first
// of its symptoms, its causes and what speaks against it, then the second of
// each, so that none crowds out another. The symptom its confidence is for and
// the causes before that one come first.
func rcaChartPicks(a *rca.Assessment, h rca.Hypothesis, byID map[string]*rca.Series, flat []string) []rcaChartPick {
	changes := rcaChartChanges(a, h)
	var groups [3][]rcaChartPick
	taken := map[string]bool{}
	add := func(group int, pick rcaChartPick, id string) {
		if pick.series = byID[id]; pick.series != nil && len(pick.series.Points) > 0 && !taken[id] {
			taken[id] = true
			groups[group] = append(groups[group], pick)
		}
	}
	addChange := func(group int, role, id string) {
		if change := changes[id]; change != nil {
			add(group, rcaChartPick{role: role, change: change}, change.Series)
		}
	}
	symptoms := append([]string{rcaConfidenceSymptom(h)}, h.Symptoms...)
	for _, id := range symptoms {
		addChange(0, rcaChartSymptom, id)
		for _, s := range a.StateSymptoms {
			if s.Target.ID == id {
				add(0, rcaChartPick{role: rcaChartSymptom}, s.Target.SeriesID)
			}
		}
	}
	for _, first := range []bool{true, false} {
		for _, step := range h.Chain {
			// What leads to it is another hypothesis's evidence.
			if step.Relation != rca.RelationLeadsTo && (step.To == symptoms[0]) == first {
				addChange(1, rcaChartCause, step.From)
			}
		}
	}
	for _, e := range a.StateEvidence {
		if slices.Contains(h.States, e.ID) {
			add(1, rcaChartPick{role: rcaChartCause}, e.Series)
		}
	}
	cites := func(refs []rca.EvidenceRef, x rca.Anomaly) bool {
		return slices.ContainsFunc(x.Evidence, func(e rca.EvidenceRef) bool {
			return slices.ContainsFunc(refs, func(ref rca.EvidenceRef) bool { return ref.ID == e.ID })
		})
	}
	for _, x := range a.Anomalies {
		if cites(h.Contradicting, x) {
			addChange(2, rcaChartContradicting, x.ID)
		} else if cites(h.Supporting, x) {
			addChange(1, rcaChartCause, x.ID)
		}
	}
	for _, id := range flat {
		add(2, rcaChartPick{role: rcaChartContradicting, flat: true}, id)
	}
	var picks []rcaChartPick
	for i := 0; len(picks) < maxRCAChartSeries && i < max(len(groups[0]), len(groups[1]), len(groups[2])); i++ {
		for _, group := range groups {
			if i < len(group) && len(picks) < maxRCAChartSeries {
				picks = append(picks, group[i])
			}
		}
	}
	slices.SortStableFunc(picks, func(x, y rcaChartPick) int {
		return cmp.Compare(rcaChartRoleOrder(x.role), rcaChartRoleOrder(y.role))
	})
	return picks
}

// rcaChartChanges are an assessment's changes by ID, those a hypothesis explains
// and those it rests on each as its series's first onset and last end, as every
// text states them.
func rcaChartChanges(a *rca.Assessment, h rca.Hypothesis) map[string]*rca.Anomaly {
	var causes []string
	for _, step := range h.Chain {
		causes = append(causes, step.From)
	}
	changes := make(map[string]*rca.Anomaly, len(a.Anomalies))
	for i, x := range a.Anomalies {
		changes[x.ID] = &a.Anomalies[i]
	}
	for _, among := range [][]string{h.Symptoms, causes} {
		for _, id := range among {
			if course, ok := rcaCourseOf(a, among, id); ok {
				change := course.change()
				changes[id] = &change
			}
		}
	}
	return changes
}

func rcaChartRoleOrder(role string) int {
	return slices.Index([]string{rcaChartSymptom, rcaChartCause, rcaChartContradicting, rcaChartLoad}, role)
}

// rcaHypothesisChart puts the chosen series on one grid: from some time before
// the first change to a little after the last ended, as far as anything was
// measured, or over the whole run when nothing has an onset.
func rcaHypothesisChart(h rca.Hypothesis, picks []rcaChartPick, levels []rca.LoadLevel, settle time.Duration) (RCAHypothesisChart, bool) {
	if len(picks) == 0 {
		return RCAHypothesisChart{}, false
	}
	var from, to, first, last, anchor time.Time
	before := func(at *time.Time, t time.Time) {
		if at.IsZero() || t.Before(*at) {
			*at = t
		}
	}
	after := func(at *time.Time, t time.Time) {
		if t.After(*at) {
			*at = t
		}
	}
	finest, widest, gap := time.Duration(0), time.Duration(0), time.Duration(0)
	undated := false
	for _, pick := range picks {
		points := pick.series.Points
		bucket := rcaChartBucket(*pick.series, points[0].At)
		end := points[len(points)-1].At
		before(&first, points[0].At)
		after(&last, end.Add(rcaChartBucket(*pick.series, end)))
		if x := pick.change; x != nil {
			bucket = rcaChartBucket(*pick.series, x.Onset)
			before(&from, x.Onset.Add(-x.OnsetUncertainty))
			after(&to, x.End)
			if anchor.IsZero() {
				anchor = x.Onset
			}
		} else if pick.role != rcaChartContradicting {
			undated = true
		}
		if finest == 0 || bucket < finest {
			finest = bucket
		}
		widest, gap = max(widest, bucket), max(gap, pick.gap)
	}
	if from.IsZero() || undated {
		from, to = first, last
	} else {
		span := to.Sub(from)
		from, to = from.Add(-max(span/4, 12*widest)), to.Add(max(span/10, 4*widest))
		if from.Before(first) {
			from = first
		}
		if to.After(last) {
			to = last
		}
	}
	if anchor.IsZero() || anchor.Before(from) || anchor.After(to) {
		anchor = from
	}
	// A step boundary falls on the first symptom's onset, which costs up to one
	// more step at either end.
	// Each step of a sampled series is as wide as holds a sample.
	step := max(finest.Truncate(time.Millisecond), gap, time.Millisecond)
	if need := to.Sub(from) / (maxRCAChartPoints - 2); need > step {
		step *= (need + step - 1) / step //nolint:durationcheck // the factor is a count of steps
	}
	lead := (anchor.Sub(from) + step - 1) / step
	start := anchor.Add(-lead * step) //nolint:durationcheck // lead is a count of steps
	n := int((to.Sub(start) + step - 1) / step)
	if n < 2 {
		return RCAHypothesisChart{}, false
	}
	chart := RCAHypothesisChart{HypothesisID: h.ID, Start: start.UTC(), StepMs: step.Milliseconds(), Series: []RCAChartSeries{}}
	for _, pick := range picks {
		s := RCAChartSeries{Role: pick.role, Series: pick.series.ID, Unit: pick.series.Unit, Flat: pick.flat}
		if step > rcaChartBucket(*pick.series, start) {
			s.Extreme = rcaChartExtreme(pick.change)
		}
		s.Values = rcaChartValues(*pick.series, pick.gap > 0, s.Extreme, start, step, n)
		if x := pick.change; x != nil {
			onset := x.Onset.UTC()
			s.Onset, s.OnsetUncertaintyMs = &onset, x.OnsetUncertainty.Milliseconds()
			at := int(x.Onset.Sub(start) / step)
			if !x.Onset.Before(start) && at < n && s.Extreme == "" {
				if pick.gap > 0 {
					s.Values[at] = rcaChartFirst(*pick.series, x.Onset, start.Add(time.Duration(at+1)*step))
				} else if value := rcaChartValueAt(*pick.series, x.Onset); value != nil {
					s.Values[at] = value
				}
			}
		}
		if slices.ContainsFunc(s.Values, func(v *float64) bool { return v != nil }) {
			chart.Series = append(chart.Series, s)
		}
	}
	if len(chart.Series) == 0 {
		return RCAHypothesisChart{}, false
	}
	if load, ok := rcaChartLoadSeries(levels, start, step, n); ok {
		chart.Series = append(chart.Series, load)
		end := start.Add(time.Duration(n) * step)
		for i, level := range levels {
			// A level is read from when it had settled; the load moved before.
			at := level.Start.Add(-settle)
			if i > 0 && at.Before(levels[i-1].End) {
				at = levels[i-1].End
			}
			if i > 0 && level.Label() != levels[i-1].Label() && at.After(start) && at.Before(end) {
				chart.LoadSteps = append(chart.LoadSteps, at.UTC())
			}
		}
	}
	return chart, true
}

func rcaChartBucket(s rca.Series, at time.Time) time.Duration {
	if bucket := s.BucketAt(at); bucket > 0 {
		return bucket
	}
	return rcaChartDefaultBucket
}

// rcaChartLoadSeries is the run's steady load: its virtual users, or its
// arrival rate when it had no set number of them.
func rcaChartLoadSeries(levels []rca.LoadLevel, start time.Time, step time.Duration, n int) (RCAChartSeries, bool) {
	out := RCAChartSeries{Role: rcaChartLoad, Series: rcaChartLoad, Unit: "VUsers", Values: make([]*float64, n)}
	load := func(l rca.LoadLevel) float64 { return l.VUsers }
	if !slices.ContainsFunc(levels, func(l rca.LoadLevel) bool { return l.VUsers > 0 }) {
		out.Unit, load = "per second", func(l rca.LoadLevel) float64 { return l.Rate }
	}
	steady := false
	for i := range out.Values {
		middle := start.Add(time.Duration(i)*step + step/2)
		for _, l := range levels {
			if load(l) > 0 && !middle.Before(l.Start) && middle.Before(l.End) {
				out.Values[i], steady = rcaChartNumber(load(l)), true
			}
		}
	}
	return out, steady
}

// rcaChartValues are a series's values on a grid of n steps. A step holds the
// median of the points that began in it (or their extreme), or the value of a bucket from before
// that covers its middle; it is null where neither has a value. A sampled
// series' points hold for no longer than their own moment.
func rcaChartValues(s rca.Series, sampled bool, extreme string, start time.Time, step time.Duration, n int) []*float64 {
	out := make([]*float64, n)
	if sampled {
		// A sample taken a moment before its step is of that step: samplers drift by
		// milliseconds, which would leave a step empty and the next with two.
		start = start.Add(-step / 20)
	}
	next, _ := slices.BinarySearchFunc(s.Points, start, func(p rca.SeriesPoint, at time.Time) int { return p.At.Compare(at) })
	for i := range out {
		end := start.Add(time.Duration(i+1) * step)
		first := next
		var values []float64
		for ; next < len(s.Points) && s.Points[next].At.Before(end); next++ {
			if p := s.Points[next]; rcaChartUsable(p) {
				values = append(values, p.Value)
			}
		}
		switch {
		case len(values) > 0:
			slices.Sort(values)
			median := values[len(values)/2]
			if len(values)%2 == 0 {
				median = (median + values[len(values)/2-1]) / 2
			}
			switch extreme {
			case rcaChartHighest:
				median = values[len(values)-1]
			case rcaChartLowest:
				median = values[0]
			}
			out[i] = rcaChartNumber(median)
		case next == first && !sampled:
			out[i] = rcaChartValueAt(s, end.Add(-step/2))
		}
	}
	return out
}

// rcaChartFirst is the first value a series has in a span.
func rcaChartFirst(s rca.Series, from, to time.Time) *float64 {
	for _, p := range s.Points {
		if rcaChartUsable(p) && !p.At.Before(from) && p.At.Before(to) {
			return rcaChartNumber(p.Value)
		}
	}
	return nil
}

// rcaChartValueAt is what a series says of a moment: the value of the point
// whose bucket covers it.
func rcaChartValueAt(s rca.Series, at time.Time) *float64 {
	i, found := slices.BinarySearchFunc(s.Points, at, func(p rca.SeriesPoint, at time.Time) int { return p.At.Compare(at) })
	if !found {
		i--
	}
	if i < 0 || !rcaChartUsable(s.Points[i]) || at.Sub(s.Points[i].At) >= rcaChartBucket(s, s.Points[i].At) {
		return nil
	}
	return rcaChartNumber(s.Points[i].Value)
}

func rcaChartUsable(p rca.SeriesPoint) bool {
	return p.Valid && !math.IsNaN(p.Value) && !math.IsInf(p.Value, 0)
}

// rcaChartNumber keeps five digits, which is more than a chart shows.
func rcaChartNumber(v float64) *float64 {
	if rounded, err := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 5, 64), 64); err == nil {
		v = rounded
	}
	return &v
}

// rcaChartsOf are an analysis's charts, named for people. A leading hypothesis
// without a stored one, as in an analysis from before they were or one cut to
// fit, is drawn from its evidence excerpts.
func rcaChartsOf(payload rcaAnalysisPayload) []RCAHypothesisChart {
	a := payload.Assessment
	if a == nil {
		return nil
	}
	stored := map[string]RCAHypothesisChart{}
	for _, chart := range payload.Charts {
		stored[chart.HypothesisID] = chart
	}
	leading := rcaChartHypotheses(a)
	if slices.ContainsFunc(leading, func(h rca.Hypothesis) bool { return len(stored[h.ID].Series) == 0 }) && len(payload.Excerpts) > 0 {
		series, gaps := rcaExcerptSeries(payload.Excerpts)
		for _, chart := range rcaChartsFrom(a, series, gaps, a.Detection.Levels, nil) {
			if _, ok := stored[chart.HypothesisID]; !ok {
				chart.Sampled = true
				stored[chart.HypothesisID] = chart
			}
		}
	}
	words := newRCASeriesWords(a)
	var out []RCAHypothesisChart
	for _, h := range leading {
		chart, ok := stored[h.ID]
		if !ok {
			continue
		}
		chart.Series = slices.Clone(chart.Series)
		changes := rcaChartChanges(a, h)
		for i := range chart.Series {
			s := &chart.Series[i]
			s.Title, s.RoleTitle = words.title(s.Series), rcaChartRoleTitles[s.Role]
			if s.Flat {
				s.RoleTitle = rcaChartFlatTitle
			}
			if s.Role == rcaChartLoad {
				s.Title = "Steady load"
			}
			if s.Onset != nil {
				rcaChartOnset(a, h, changes, s)
			}
		}
		out = append(out, chart)
	}
	return out
}

// rcaChartOnset states a charted change as the texts do: its first onset, which a
// chart stored before they were one may not have, and how often it came. changes are
// the hypothesis's (rcaChartChanges).
func rcaChartOnset(a *rca.Assessment, h rca.Hypothesis, changes map[string]*rca.Anomaly, s *RCAChartSeries) {
	for _, x := range a.Anomalies {
		if x.Series != s.Series {
			continue
		}
		first := changes[x.ID]
		if !x.Onset.Equal(*s.Onset) && !first.Onset.Equal(*s.Onset) {
			continue
		}
		onset := first.Onset.UTC()
		s.Onset, s.OnsetUncertaintyMs, s.ChangedThroughout = &onset, first.OnsetUncertainty.Milliseconds(), rcaChangedThroughout(a, *first)
		if slices.Contains(h.Symptoms, x.ID) {
			if course, ok := rcaCourseOf(a, h.Symptoms, x.ID); ok {
				s.Episodes, s.DurationNote = course.episodes(), course.durationNote()
				return
			}
		}
	}
}

// rcaExcerptSeries are the excerpts as series, each with the usual distance
// between its points as its bucket, and the widest gap of each that was sampled.
func rcaExcerptSeries(excerpts []RCAEvidenceExcerpt) ([]rca.Series, map[string]time.Duration) {
	sampled := map[string]time.Duration{}
	points := map[string][]rca.SeriesPoint{}
	units := map[string]string{}
	var order []string
	for _, e := range excerpts {
		if _, seen := points[e.Series]; !seen {
			order = append(order, e.Series)
		}
		units[e.Series] = e.Unit
		for i := 1; e.Sampled && i < len(e.Points); i++ {
			sampled[e.Series] = max(sampled[e.Series], e.Points[i].At.Sub(e.Points[i-1].At))
		}
		for _, p := range e.Points {
			point := rca.SeriesPoint{At: p.At, Valid: p.Value != nil}
			if p.Value != nil {
				point.Value = *p.Value
			}
			points[e.Series] = append(points[e.Series], point)
		}
	}
	out := make([]rca.Series, 0, len(order))
	for _, id := range order {
		list := points[id]
		slices.SortStableFunc(list, func(x, y rca.SeriesPoint) int { return x.At.Compare(y.At) })
		list = slices.CompactFunc(list, func(x, y rca.SeriesPoint) bool { return x.At.Equal(y.At) })
		var gaps []time.Duration
		for i := 1; i < len(list); i++ {
			gaps = append(gaps, list[i].At.Sub(list[i-1].At))
		}
		slices.Sort(gaps)
		s := rca.Series{ID: id, Unit: units[id], Points: list}
		if len(gaps) > 0 {
			s.Bucket = gaps[len(gaps)/2]
		}
		out = append(out, s)
	}
	return out, sampled
}

// halveRCACharts drops charts from the end, the lowest-ranked hypotheses',
// until fits reports true. It reports whether it cut.
func halveRCACharts(charts *[]RCAHypothesisChart, fits func() bool) bool {
	cut := false
	for len(*charts) > 0 && !fits() {
		*charts, cut = (*charts)[:len(*charts)/2], true
	}
	if len(*charts) == 0 {
		*charts = nil
	}
	return cut
}

// handleGetRCACharts returns a completed analysis's charts, or the one of the
// hypothesis the request names, where rcaUnexplainedChartID names that of what no
// hypothesis explains. A hypothesis below the leading five has none.
func (s *Server) handleGetRCACharts(w http.ResponseWriter, r *http.Request) {
	analysis, ok := s.rcaAnalysisForRequest(w, r)
	if !ok {
		return
	}
	payload := rcaAnalysisPayloadOf(analysis)
	if analysis.State != storage.RCAStateCompleted || payload.Assessment == nil {
		writeError(w, http.StatusConflict, "root-cause analysis has not completed")
		return
	}
	out := RCAHypothesisCharts{AnalysisID: analysis.ID, Charts: append([]RCAHypothesisChart{}, rcaChartsOf(payload)...)}
	if id := strings.TrimSpace(r.URL.Query().Get("hypothesis")); id != "" {
		named := func(h rca.Hypothesis) bool { return h.ID == id }
		if !slices.ContainsFunc(payload.Assessment.Hypotheses, named) && !slices.ContainsFunc(rcaChartHypotheses(payload.Assessment), named) {
			writeError(w, http.StatusNotFound, "hypothesis not found")
			return
		}
		out.Charts = slices.DeleteFunc(out.Charts, func(c RCAHypothesisChart) bool { return c.HypothesisID != id })
	}
	writeJSON(w, http.StatusOK, out)
}

// Prefix of the document charts' IDs; the hypothesis's rank follows.
const rcaDocumentChartPrefix = "root-cause-"

// rcaDocumentChartSpec is a hypothesis's chart in a document: a panel for each
// series, one above another on one time axis. ok is false without a chart.
func rcaDocumentChartSpec(view *ReportRootCause, h ReportRootCauseHypothesis, location *time.Location) (reportDocumentChartSpec, bool) {
	if view == nil || h.ID == "" {
		return reportDocumentChartSpec{}, false
	}
	at := slices.IndexFunc(view.Charts, func(c RCAHypothesisChart) bool { return c.HypothesisID == h.ID })
	if at < 0 {
		return reportDocumentChartSpec{}, false
	}
	chart := view.Charts[at]
	step := time.Duration(chart.StepMs) * time.Millisecond
	n := 0
	for _, s := range chart.Series {
		n = max(n, len(s.Values))
	}
	if n < 2 || step <= 0 {
		return reportDocumentChartSpec{}, false
	}
	// Values are of the step they begin, so the axis ends where the last does.
	place := func(at time.Time) float64 {
		return min(max(float64(at.Sub(chart.Start))/float64(step), 0), float64(n-1))
	}
	spec := reportDocumentChartSpec{
		ID: rcaDocumentChartPrefix + strconv.Itoa(h.Rank), Title: fmt.Sprintf("#%d %s: cause against symptom", h.Rank, h.Title),
		StartLabel: formatReportDateTimeIn(chart.Start, location), EndLabel: formatReportDateTimeIn(chart.Start.Add(time.Duration(n-1)*step), location),
	}
	if h.ID == rcaUnexplainedChartID {
		spec.ID, spec.Title = rcaDocumentChartPrefix+rcaUnexplainedChartID, "Not explained: what changed"
	}
	if chart.Sampled {
		spec.Title += " (sampled)"
	}
	for _, at := range chart.LoadSteps {
		spec.Marks = append(spec.Marks, place(at))
	}
	for _, s := range chart.Series {
		panel := reportChartPanel{Title: s.RoleTitle + ": " + s.Title, Values: make([]float64, n), Color: reportChartAccent, Zoom: s.Onset != nil, Step: s.Role == rcaChartLoad}
		if s.Unit != "" {
			panel.Title += " (" + s.Unit + ")"
		}
		if s.Extreme != "" {
			panel.Title += ", " + s.Extreme + " of each step"
		}
		switch s.Role {
		case rcaChartCause:
			panel.Color = reportChartAccent2
		case rcaChartContradicting, rcaChartLoad:
			panel.Color = reportChartMuted
		}
		for i := range panel.Values {
			panel.Values[i] = math.NaN()
			if i < len(s.Values) && s.Values[i] != nil {
				panel.Values[i] = *s.Values[i]
			}
		}
		if s.ChangedThroughout {
			panel.Note = "already differed when first judged"
		} else if s.Onset != nil {
			uncertainty := time.Duration(s.OnsetUncertaintyMs) * time.Millisecond
			panel.Note = "began " + s.Onset.Round(time.Second).In(location).Format("3:04:05 PM") + rcaUncertaintyText(s.OnsetUncertaintyMs)
			if again := rcaEpisodesText(s.Episodes, s.DurationNote); again != "" {
				panel.Note += ", " + again
			}
			if !s.Onset.Before(chart.Start) {
				onset := place(*s.Onset)
				panel.Onset = &onset
				panel.Band = &reportChartBand{From: place(s.Onset.Add(-uncertainty)), To: place(s.Onset.Add(uncertainty))}
			}
		}
		spec.Panels = append(spec.Panels, panel)
	}
	spec.Height = reportChartPanelsHeight(len(spec.Panels))
	return spec, true
}

// rcaUnexplainedChartSpec is the chart of what no hypothesis explains.
func rcaUnexplainedChartSpec(view *ReportRootCause, location *time.Location) (reportDocumentChartSpec, bool) {
	return rcaDocumentChartSpec(view, ReportRootCauseHypothesis{ID: rcaUnexplainedChartID}, location)
}

// rcaDocumentChartSpecs are the charts of the hypotheses a profile shows, and of
// what none explains.
func rcaDocumentChartSpecs(report *RunArchiveReport, profile RunArchiveReportProfile) []reportDocumentChartSpec {
	if report == nil {
		return nil
	}
	var specs []reportDocumentChartSpec
	view := reportRootCauseForProfile(report.RootCauseView, profile)
	for _, h := range reportRootCauseHypotheses(view, profile) {
		if spec, ok := rcaDocumentChartSpec(view, h, reportTimeLocation(report)); ok {
			specs = append(specs, spec)
		}
	}
	if spec, ok := rcaUnexplainedChartSpec(view, reportTimeLocation(report)); ok {
		specs = append(specs, spec)
	}
	return specs
}
