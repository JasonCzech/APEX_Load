package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// courseRun is a run of ten-minute load levels joined by ramps in which Checkout's p95
// is slow at some of the times, as the engine detects it beside other series.
type courseRun struct {
	loads []float64
	scope string
	// slow says whether Checkout is slow at a level and time into it.
	slow   func(level int, into time.Duration) bool
	change func(*rca.DetectionInput)
}

const courseLevel, courseRamp = 10 * time.Minute, 2*time.Minute + 30*time.Second

// assessment detects the run's changes and has one hypothesis explain all of Checkout's.
func (r courseRun) assessment(t *testing.T) *rca.Assessment {
	t.Helper()
	const bucket = 10 * time.Second
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	series := func(name string, value func(level, n int) (float64, bool)) (rca.Series, []rca.LoadLevel) {
		s := rca.Series{ID: "transaction/" + name + "/p95_ms", Kind: rca.SeriesLatency, Unit: "ms", Bucket: bucket}
		var levels []rca.LoadLevel
		for i, load := range r.loads {
			from := start.Add(time.Duration(i) * (courseLevel + courseRamp))
			levels = append(levels, rca.LoadLevel{Start: from, End: from.Add(courseLevel), VUsers: load})
			for n := range int(courseLevel / bucket) {
				v, ok := value(i, n)
				s.Points = append(s.Points, rca.SeriesPoint{At: from.Add(time.Duration(n) * bucket), Value: v, Valid: ok})
			}
		}
		return s, levels
	}
	usual := func(_, n int) (float64, bool) { return 400 + float64(n%5), true }
	run, levels := series("Checkout", func(level, n int) (float64, bool) {
		v, _ := usual(level, n)
		if r.slow(level, time.Duration(n)*bucket) {
			v += 300
		}
		return v, true
	})
	before, _ := series("Checkout", usual)
	browse, _ := series("Browse", usual)
	input := rca.DetectionInput{Levels: levels, Series: []rca.Series{run, browse}}
	if r.scope == rca.ScopeLoad {
		input.Baseline = &rca.DetectionBaseline{TestID: "before", Qualification: rca.BaselineQualified, Levels: slices.Clone(levels), Series: []rca.Series{before, browse}}
	}
	if r.change != nil {
		r.change(&input)
	}
	a := &rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion}
	a.Anomalies, a.Detection, a.Limitations = rca.Detect(input, rca.DefaultDetectParams, nil)
	var ids []string
	for _, x := range a.Anomalies {
		if x.Scope == r.scope && x.Series == run.ID {
			ids = append(ids, x.ID)
		}
	}
	if len(ids) == 0 {
		t.Fatalf("no change: %+v", a.Limitations)
	}
	a.Outcome = rca.OutcomeSupported
	a.Hypotheses = []rca.Hypothesis{{ID: "h", Rank: 1, Signature: "slow_query", Confidence: rca.ConfidenceMedium, Symptoms: ids, ConfidenceSymptom: ids[0]}}
	return a
}

// Beside Checkout, series that say nothing of it: one with too few values to judge and
// one of events whose bursts were cut.
var courseBystanders = map[string]func(*testing.T, *rca.DetectionInput) string{
	"alone": func(*testing.T, *rca.DetectionInput) string { return "" },
	"beside a sparse series": func(_ *testing.T, in *rca.DetectionInput) string {
		s := rca.Series{ID: "transaction/Export/p95_ms", Kind: rca.SeriesLatency, Unit: "ms", Bucket: 10 * time.Second}
		for _, l := range in.Levels {
			for n := range 3 {
				s.Points = append(s.Points, rca.SeriesPoint{At: l.Start.Add(time.Duration(n) * 3 * time.Minute), Value: 900, Valid: true})
			}
		}
		in.Series = append(in.Series, s)
		if in.Baseline != nil {
			in.Baseline.Series = append(in.Baseline.Series, s)
		}
		return rca.LimitationInsufficientBaseline
	},
	"beside a cut event series": func(_ *testing.T, in *rca.DetectionInput) string {
		s := rca.Series{ID: "device/crashes", Kind: rca.SeriesDevice, Unit: rca.SeriesUnitEvents, Bucket: 2 * time.Second}
		for _, l := range in.Levels {
			for n := range int(courseLevel / s.Bucket) {
				s.Points = append(s.Points, rca.SeriesPoint{At: l.Start.Add(time.Duration(n) * s.Bucket), Value: float64(n % 2), Valid: true})
			}
		}
		in.Series = append(in.Series, s)
		return rca.LimitationAnomaliesTruncated
	},
}

// How often a change came and how long it was there is told from what the engine judged
// of that series alone, and every surface tells the same.
func TestRCACourseOfRealisticRuns(t *testing.T) {
	const m = time.Minute
	during := func(level int, from, to time.Duration) func(int, time.Duration) bool {
		return func(l int, into time.Duration) bool { return l == level && into >= from && into < to }
	}
	any := func(of ...func(int, time.Duration) bool) func(int, time.Duration) bool {
		return func(l int, into time.Duration) bool {
			return slices.ContainsFunc(of, func(f func(int, time.Duration) bool) bool { return f(l, into) })
		}
	}
	always := func(int, time.Duration) bool { return true }
	steps := []float64{10, 20, 30}
	ends := any(during(0, 8*m, 10*m), during(2, 8*m, 10*m))
	old := func(a *rca.Assessment) {
		for i := range a.Anomalies {
			a.Anomalies[i].SincePrevious = ""
		}
	}
	const left, leftLast = "not recovered when its load level ended", "not recovered the last time when its load level ended"
	note := func(seen string) string {
		return "seen changed for " + seen + " in all; whether it lasted in between is not known"
	}
	for name, tc := range map[string]struct {
		run      courseRun
		stored   func(*rca.Assessment)
		changes  int
		episodes int
		recovery string
		note     string
		// impact is how the impact line begins.
		impact string
	}{
		"slow throughout": {courseRun{steps, rca.ScopeLoad, always, nil}, nil, 3, 0, left, note("30 min"),
			"It had " + left + ". It was " + note("30 min") + "."},
		"from the middle of the first level on": {courseRun{steps, rca.ScopeLoad, func(l int, into time.Duration) bool { return l > 0 || into >= 5*m }, nil}, nil, 3, 0, left, note("25 min"),
			"It had " + left + ". It was " + note("25 min") + "."},
		"at the ends of the first and the third level": {courseRun{steps, rca.ScopeLoad, ends, nil}, nil, 2, 2, leftLast, "",
			"It came in 2 episodes, for 4 min in all over 27 min, and had " + leftLast + "."},
		"at the ends of the first and the third level, without a baseline run": {courseRun{steps, rca.ScopeTime, ends, nil}, nil, 2, 0, left, note("4 min"),
			"It had " + left + ". It was " + note("4 min") + "."},
		"from the start of the third level again": {courseRun{steps, rca.ScopeLoad, any(during(0, 8*m, 10*m), during(2, 0, 10*m)), nil}, nil, 2, 2, leftLast, "",
			"It came in 2 episodes, for 12 min in all over 27 min, and had " + leftLast + "."},
		"with a level the baseline run did not have": {courseRun{steps, rca.ScopeLoad, any(during(0, 0, 10*m), during(2, 0, 10*m)), func(in *rca.DetectionInput) {
			in.Baseline.Levels = slices.Delete(in.Baseline.Levels, 1, 2)
		}}, nil, 2, 0, left, note("20 min"), "It had " + left + ". It was " + note("20 min") + "."},
		"with a level where it was not measured": {courseRun{steps, rca.ScopeLoad, any(during(0, 0, 10*m), during(2, 0, 10*m)), func(in *rca.DetectionInput) {
			for i := range in.Series[0].Points {
				if p := &in.Series[0].Points[i]; !p.At.Before(in.Levels[1].Start) && p.At.Before(in.Levels[1].End) {
					p.Valid = false
				}
			}
		}}, nil, 2, 0, left, note("20 min"), "It had " + left + ". It was " + note("20 min") + "."},
		"twice within a level": {courseRun{steps, rca.ScopeTime, any(during(0, 4*m, 5*m), during(0, 7*m, 8*m)), nil}, nil, 2, 2, "recovered each time", "",
			"It came in 2 episodes, for 2 min in all over 4 min, and had recovered each time."},
		"a recovery and a return": {courseRun{steps, rca.ScopeTime, any(during(0, 4*m, 6*m), during(2, 5*m, 10*m)), nil}, nil, 2, 2, leftLast, "",
			"It came in 2 episodes, for 7 min in all over 31 min, and had " + leftLast + "."},
		"a recovery and then one left": {courseRun{steps, rca.ScopeTime, any(during(0, 4*m, 5*m), ends), nil}, nil, 3, 2, leftLast, note("5 min"),
			"It came in at least 2 episodes and had " + leftLast + ". It was " + note("5 min") + "."},
		"back at the load, still slow": {courseRun{[]float64{10, 20, 10}, rca.ScopeTime, func(l int, into time.Duration) bool { return l > 0 || into >= 5*m }, nil}, nil, 2, 0, left, note("15 min"),
			"It had " + left + ". It was " + note("15 min") + "."},
		"back at the load, not slow at first": {courseRun{[]float64{10, 20, 10}, rca.ScopeTime, any(during(0, 5*m, 10*m), during(2, 5*m, 10*m)), nil}, nil, 2, 2, leftLast, "",
			"It came in 2 episodes, for 10 min in all over 30 min, and had " + leftLast + "."},
		"an old analysis of the first and the third level": {courseRun{steps, rca.ScopeLoad, ends, nil}, old, 2, 0, left, note("4 min"),
			"It had " + left + ". It was " + note("4 min") + "."},
		"an old analysis of a recovery and a return": {courseRun{steps, rca.ScopeTime, any(during(0, 4*m, 6*m), during(2, 5*m, 10*m)), nil}, old, 2, 2, leftLast, "",
			"It came in 2 episodes, for 7 min in all over 31 min, and had " + leftLast + "."},
	} {
		for beside, add := range courseBystanders {
			t.Run(name+" "+beside, func(t *testing.T) {
				run, limited := tc.run, ""
				run.change = func(in *rca.DetectionInput) {
					if tc.run.change != nil {
						tc.run.change(in)
					}
					limited = add(t, in)
				}
				a := run.assessment(t)
				if limited != "" && !slices.ContainsFunc(a.Limitations, func(l rca.Limitation) bool { return l.Code == limited }) {
					t.Fatalf("the bystander brought no %s: %+v", limited, a.Limitations)
				}
				if tc.stored != nil {
					tc.stored(a)
				}
				h := a.Hypotheses[0]
				course, _ := rcaCourseOf(a, h.Symptoms, h.Symptoms[0])
				if len(h.Symptoms) != tc.changes || course.episodes() != tc.episodes || course.recovery() != tc.recovery || course.durationNote() != tc.note {
					t.Errorf("%d changes, %d episodes, %q, %q", len(h.Symptoms), course.episodes(), course.recovery(), course.durationNote())
				}
				view := reportRootCauseFromV2(a, nil)
				if got := rcaLastedLine(a, h, &rca.Impact{}); got != tc.impact {
					t.Errorf("impact line %q", got)
				}
				count := ""
				if tc.episodes > 0 {
					count = strings.TrimPrefix(strings.Split(strings.Split(tc.impact, " episodes")[0], "It came ")[1], " ") + " episodes"
				}
				handoff := newRCAHandoff(a, &view, view.Hypotheses[0])
				for surface, text := range map[string]string{
					"narrative": strings.Join(narrativeLines(view.Narrative), "\n"),
					"hand-off":  renderRCAHandoffMarkdown(&handoff),
					"CI line":   rcaAnswerLine(a, nil),
				} {
					if strings.Contains(strings.ToLower(text), "seen changed") != (tc.note != "") || !strings.Contains(strings.ToLower(text), tc.note) || strings.Contains(text, "episodes") != (count != "") || !strings.Contains(text, count) {
						t.Errorf("%s: %s", surface, text)
					}
				}
				if got := view.Hypotheses[0]; got.DurationNote != tc.note || got.Episodes != tc.episodes {
					t.Errorf("view: %q, %d", got.DurationNote, got.Episodes)
				}
			})
		}
	}
}
