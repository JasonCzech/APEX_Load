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
	// A baseline whose failures of it were left out explains nothing, and that
	// is said.
	assessment, a := checkoutAnomaly(t, AnalysisInput{Detection: DetectionInput{Series: []Series{errorRateSeries(30, 30)}, Levels: oneLevel(200),
		Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(200), Series: []Series{errorRateSeries(5, 5)}}}, Errors: run, BaselineErrors: &ErrorEvidence{Windows: baseline.Windows}})
	if len(a.Errors) != 0 || !hasLimitation(assessment.Limitations, LimitationErrorStructureCut) {
		t.Fatalf("%+v %+v", a, assessment.Limitations)
	}
}

func TestSuccessShift(t *testing.T) {
	once := func(at int) func(int) []ErrorCount {
		return func(i int) []ErrorCount {
			if i == at {
				return []ErrorCount{{Class: "timeout", Count: 1}}
			}
			return nil
		}
	}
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
		"fast failures hide it":      {200, 50, errorRun(failing, stepAt(200, 400)), SuccessSlowed},
		"faster beside failures":     {200, 900, errorRun(failing, stepAt(200, 100)), SuccessFailuresOnly},
		"in between":                 {200, 260, errorRun(failing, stepAt(200, 219)), ""},
		"a small rise, all of it":    {200, 216, errorRun(failing, stepAt(200, 216)), SuccessAlsoSlowed},
		"one failure, then none":     {200, 216, errorRun(once(50), stepAt(200, 216)), ""},
		"one failure, a larger rise": {1000, 1095, errorRun(once(150), stepAt(1000, 1095)), ""},
		"one failure, a fall":        {200, 184, errorRun(once(50), stepAt(200, 184)), ""},
		"nothing failed":             {200, 900, errorRun(func(int) []ErrorCount { return nil }, stepAt(200, 900)), ""},
		"nothing measured to divide": {200, 900, &ErrorEvidence{Windows: errorRun(failing, flat(1)).Windows, Series: []ErrorSeries{{ID: "transaction/checkout", Cells: errorRun(failing, flat(1)).Series[0].Cells}}}, SuccessInsufficient},
	} {
		s := detectSeries("transaction/checkout/p95_ms", stepped(rand.New(rand.NewSource(13)), 200, 100, c.before, c.after, 3))
		if _, a := checkoutAnomaly(t, AnalysisInput{Detection: DetectionInput{Series: []Series{s}, Levels: oneLevel(200)}, Errors: c.run}); a.SuccessShift != c.want || len(a.Errors) != 0 {
			t.Errorf("%s: %q, want %q", name, a.SuccessShift, c.want)
		}
	}
}

// Rate limiting is behind a rise only when the 429 responses themselves rose.
func TestRateLimitingMustBeWhatRose(t *testing.T) {
	for name, c := range map[string]struct {
		steady, added int
		want          string
		status        int
	}{"new 404s beside steady 429s": {429, 404, "http_4xx", 404}, "new 429s beside steady 404s": {404, 429, signatures.ErrorsRateLimited, 429}} {
		run := errorRun(func(i int) []ErrorCount {
			out := []ErrorCount{{Class: "http_4xx", Status: c.steady, Count: 15}}
			if i >= 100 {
				out = append(out, ErrorCount{Class: "http_4xx", Status: c.added, Count: 12})
			}
			return out
		}, flat(200))
		_, a := checkoutAnomaly(t, AnalysisInput{Detection: DetectionInput{Series: []Series{errorRateSeries(15, 27)}, Levels: oneLevel(200)}, Errors: run})
		if len(a.Errors) != 1 || math.Abs(a.Errors[0].DeltaPts-12) > .01 || a.Errors[0].StatusCode != c.status || dominantErrorClass(a.Errors) != c.want {
			t.Errorf("%s: %+v, dominant %q", name, a.Errors, dominantErrorClass(a.Errors))
		}
	}
	// A quarter of the rise is not most of it.
	run := errorRun(func(i int) []ErrorCount {
		if i < 100 {
			return nil
		}
		return []ErrorCount{{Class: "http_4xx", Status: 429, Count: 5}, {Class: "http_4xx", Status: 403, Count: 5}, {Class: "timeout", Count: 10}}
	}, flat(200))
	if _, a := checkoutAnomaly(t, AnalysisInput{Detection: DetectionInput{Series: []Series{errorRateSeries(0, 20)}, Levels: oneLevel(200)}, Errors: run}); dominantErrorClass(a.Errors) != "timeout" {
		t.Errorf("%+v, dominant %q", a.Errors, dominantErrorClass(a.Errors))
	}
}

// On one-second windows the request that fails a five-second checkout
// completes windows before it.
func TestFirstFailureIsTheRequestThatFailed(t *testing.T) {
	at := func(second float64) time.Time { return detectStart.Add(time.Duration(second * float64(time.Second))) }
	request := FirstFailure{At: at(101), Class: "http_5xx", StatusCode: 503, Action: "POST /pay", Started: at(100.5)}
	other := FirstFailure{At: at(103.2), Class: "http_5xx", StatusCode: 503, Action: "GET /cart", Started: at(103)}
	background := FirstFailure{At: at(60), Class: "http_5xx", StatusCode: 503, Action: "POST /pay", Started: at(59)}
	whole := FirstFailure{At: at(105), Class: "http_5xx", StatusCode: 503, Started: at(100)}
	cell := func(window int, first ...FirstFailure) ErrorCell {
		return ErrorCell{Window: window, Count: 1, Errors: []ErrorCount{{Class: "http_5xx", Status: 503, Count: 1}}, First: first}
	}
	for name, c := range map[string]struct {
		cells []ErrorCell
		from  int
		want  FirstFailure
	}{
		"counted when it completed":   {[]ErrorCell{cell(60, background), cell(101, request), cell(103, other), cell(105, whole)}, 105, request},
		"counted when it began":       {[]ErrorCell{cell(60, background), cell(100, whole), cell(101, request), cell(103, other)}, 100, request},
		"no request names it":         {[]ErrorCell{cell(60, background), cell(105, whole)}, 105, whole},
		"only a later one is counted": {[]ErrorCell{cell(105, whole), cell(106, FirstFailure{At: at(106), Class: "http_5xx", Action: "GET /cart"})}, 105, FirstFailure{At: at(106), Class: "http_5xx", Action: "GET /cart"}},
	} {
		in := make([]bool, 200)
		for i := c.from; i < len(in); i++ {
			in[i] = true
		}
		s := ErrorSeries{Cells: c.cells}
		if got := s.totals(in).first["http_5xx"]; got != c.want {
			t.Errorf("%s: %+v", name, got)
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
