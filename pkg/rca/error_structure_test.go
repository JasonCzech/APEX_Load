package rca

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// errorRun is a checkout in 200 buckets of 100 instances each: failures gives
// a bucket's failures by class and status, success its successes' p95.
func errorRun(failures func(i int) []ErrorCount, success func(i int) float64) *ErrorEvidence {
	e := &ErrorEvidence{Series: []ErrorSeries{{ID: "transaction/checkout", SuccessP95: func(in []bool) (float64, int) {
		sum, n := 0.0, 0
		for i, marked := range in {
			if marked {
				sum, n = sum+success(i), n+1
			}
		}
		return sum / math.Max(float64(n), 1), n * 50
	}}}}
	for i := 0; i < 200; i++ {
		at := detectStart.Add(time.Duration(i) * detectBucket)
		e.Windows = append(e.Windows, StepWindow{Start: at, End: at.Add(detectBucket)})
		cell := ErrorCell{Window: i, Count: 100, Errors: failures(i)}
		for _, c := range cell.Errors {
			cell.First = append(cell.First, FirstFailure{At: at, Class: c.Class, StatusCode: c.Status})
		}
		e.Series[0].Cells = append(e.Series[0].Cells, cell)
	}
	return e
}

func errorRateSeries(before, after float64) Series {
	s := detectSeries("transaction/checkout/error_rate", stepped(rand.New(rand.NewSource(12)), 200, 100, before, after, .3))
	s.Kind, s.Unit = SeriesErrorRate, "%"
	return s
}

func TestErrorClassesAgainstEarlierIntervalsAndTheBaselineRun(t *testing.T) {
	// 4xx failures were there all along; connection errors rose.
	run := errorRun(func(i int) []ErrorCount {
		out := []ErrorCount{{Class: "http_4xx", Status: 404, Count: 10}}
		if i >= 100 {
			out = append(out, ErrorCount{Class: "connection", Count: 30})
		}
		return out
	}, flat(200))
	_, a := checkoutAnomaly(t, AnalysisInput{Detection: DetectionInput{Series: []Series{errorRateSeries(10, 40)}, Levels: oneLevel(200)}, Errors: run})
	if len(a.Errors) != 2 || a.Errors[0].Class != "connection" || math.Abs(a.Errors[0].SharePct-75) > .01 || math.Abs(a.Errors[0].DeltaPts-30) > .01 ||
		a.Errors[1].StatusCode != 404 || math.Abs(a.Errors[1].DeltaPts) > .01 {
		t.Fatalf("%+v", a.Errors)
	}
	if a.FirstFailure == nil || a.FirstFailure.Class != "connection" || !a.FirstFailure.At.Equal(detectStart.Add(100*detectBucket)) || a.SuccessShift != "" {
		t.Fatalf("%+v", a)
	}
	if got := dominantErrorClass(a.Errors); got != signatures.ErrorsConnection {
		t.Fatalf("dominant %q", got)
	}
	// The same rate throughout, against a run without connection errors.
	run = errorRun(func(int) []ErrorCount {
		return []ErrorCount{{Class: "http_4xx", Status: 429, Count: 25}, {Class: "http_4xx", Status: 404, Count: 5}}
	}, flat(200))
	baseline := errorRun(func(int) []ErrorCount { return []ErrorCount{{Class: "http_4xx", Status: 404, Count: 5}} }, flat(200))
	_, a = checkoutAnomaly(t, AnalysisInput{Detection: DetectionInput{Series: []Series{errorRateSeries(30, 30)}, Levels: oneLevel(200),
		Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(200), Series: []Series{errorRateSeries(5, 5)}}}, Errors: run, BaselineErrors: baseline})
	if a.Scope != ScopeLoad || len(a.Errors) != 1 || math.Abs(a.Errors[0].DeltaPts-25) > .01 || a.Errors[0].StatusCode != 429 || dominantErrorClass(a.Errors) != signatures.ErrorsRateLimited {
		t.Fatalf("%+v", a)
	}
}

func TestSuccessShift(t *testing.T) {
	failing := func(i int) []ErrorCount {
		if i >= 100 {
			return []ErrorCount{{Class: "timeout", Count: 20}}
		}
		return nil
	}
	for name, c := range map[string]struct {
		before, after float64
		run           *ErrorEvidence
		want          string
	}{
		"only failures":              {200, 900, errorRun(failing, flat(200)), SuccessFailuresOnly},
		"successes too":              {200, 900, errorRun(failing, stepAt(200, 500)), SuccessAlsoSlowed},
		"fast failures":              {200, 50, errorRun(failing, flat(200)), SuccessFailuresOnly},
		"successes got faster":       {200, 50, errorRun(failing, stepAt(200, 50)), ""},
		"nothing failed":             {200, 900, errorRun(func(int) []ErrorCount { return nil }, stepAt(200, 900)), ""},
		"nothing measured to divide": {200, 900, &ErrorEvidence{Windows: errorRun(failing, flat(1)).Windows, Series: []ErrorSeries{{ID: "transaction/checkout", Cells: errorRun(failing, flat(1)).Series[0].Cells}}}, SuccessInsufficient},
	} {
		s := detectSeries("transaction/checkout/p95_ms", stepped(rand.New(rand.NewSource(13)), 200, 100, c.before, c.after, 3))
		if _, a := checkoutAnomaly(t, AnalysisInput{Detection: DetectionInput{Series: []Series{s}, Levels: oneLevel(200)}, Errors: c.run}); a.SuccessShift != c.want || len(a.Errors) != 0 {
			t.Errorf("%s: %q, want %q", name, a.SuccessShift, c.want)
		}
	}
}

// The kind of failure that rose favours the signature that explains it, but
// supports none by itself.
func TestDominantErrorClassFavoursItsSignature(t *testing.T) {
	judge := func(class string, observations ...signatures.Observation) signatures.Result {
		return signatures.DownstreamErrors.Judge(signatures.Context{
			Symptom:      signatures.Observation{Kind: signatures.KindErrors, Direction: signatures.Increase},
			Available:    map[string]signatures.Availability{signatures.KindDownstreamErrors: {Any: true, Connected: true}},
			Observations: observations, ErrorClass: class,
		})
	}
	cause := signatures.Observation{Kind: signatures.KindDownstreamErrors, Direction: signatures.Increase, PeakZ: 9, Order: signatures.Precedes, Connected: true}
	plain, favoured, other := judge("", cause), judge(signatures.ErrorsHTTP5xx, cause), judge(signatures.ErrorsConnection, cause)
	if math.Abs(favoured.Score-plain.Score-.5) > 1e-9 || len(favoured.Notes) != 1 || other.Score != plain.Score {
		t.Fatalf("%+v %+v %+v", plain, favoured, other)
	}
	if r := judge(signatures.ErrorsHTTP5xx); r.Verdict != signatures.Contradicted {
		t.Fatalf("%+v", r)
	}
}

func TestKeepErrorClassesKeepsTheLargestRises(t *testing.T) {
	in := []Anomaly{{ID: "a", Errors: []ErrorClassShare{{Class: "timeout"}, {Class: "other"}}}, {ID: "b"}}
	out := KeepErrorClasses(in, 1)
	if len(out[0].Errors) != 1 || out[0].Errors[0].Class != "timeout" || len(in[0].Errors) != 2 {
		t.Fatalf("%+v %+v", out, in)
	}
}
