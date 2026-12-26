package rca

import (
	"testing"
	"time"
)

// What is known of the time between two changes is judged by the series' own spans.
func TestSincePrevious(t *testing.T) {
	const m, bucket = time.Minute, 10 * time.Second
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	at := func(minutes float64) time.Time { return start.Add(time.Duration(minutes * float64(m))) }
	levels := []LoadLevel{{Start: at(0), End: at(10), VUsers: 10}, {Start: at(12), End: at(22), VUsers: 20}, {Start: at(24), End: at(34), VUsers: 10}, {Start: at(36), End: at(46), VUsers: 30}}
	change := func(from, to float64, recovered bool) Anomaly {
		return Anomaly{Series: "s", Scope: ScopeTime, Onset: at(from), End: at(to), OnsetUncertainty: bucket, Recovered: recovered, Effect: 1}
	}
	all := []timeSpan{{at(0), at(10)}, {at(12), at(22)}, {at(24), at(34)}, {at(36), at(46)}}
	load := func(x Anomaly) Anomaly { x.Scope = ScopeLoad; return x }
	pattern := func(x Anomaly) Anomaly { x.Pattern = PatternTail; return x }
	fell := func(x Anomaly) Anomaly { x.Effect = -1; return x }
	for name, tc := range map[string]struct {
		before, x Anomaly
		spans     []timeSpan
		cut       []timeSpan
		kind      string
		want      string
	}{
		"touching":                         {before: change(5, 7, false), x: change(7, 10, false), spans: all, want: ""},
		"the other way":                    {before: change(5, 7, true), x: fell(change(8, 10, false)), spans: all, want: ""},
		"recovered":                        {before: change(5, 7, true), x: change(8, 10, false), spans: all, want: SincePreviousQuiet},
		"over a ramp, against a baseline":  {before: load(change(5, 10, false)), x: load(change(12, 22, false)), spans: all, want: SincePreviousNotJudged},
		"a few buckets into the next":      {before: load(change(5, 10, false)), x: load(change(12.5, 22, false)), spans: all, want: SincePreviousNotJudged},
		"quiet for a minute of the next":   {before: load(change(5, 10, false)), x: load(change(13, 22, false)), spans: all, want: SincePreviousQuiet},
		"a quiet level":                    {before: load(change(5, 10, false)), x: load(change(24, 34, false)), spans: all, want: SincePreviousQuiet},
		"a level that was not judged":      {before: load(change(5, 10, false)), x: load(change(24, 34, false)), spans: []timeSpan{all[0], all[2]}, want: SincePreviousNotJudged},
		"a level whose change was cut":     {before: load(change(5, 10, false)), x: load(change(24, 34, false)), spans: all, cut: []timeSpan{{at(12), at(22)}}, want: SincePreviousNotJudged},
		"another load, within the run":     {before: change(5, 10, false), x: change(20, 22, false), spans: all, want: SincePreviousNotComparable},
		"two loads on, within the run":     {before: change(14, 22, false), x: change(44, 46, false), spans: all, want: SincePreviousNotComparable},
		"back at the load":                 {before: change(5, 10, false), x: change(30, 34, false), spans: all, want: SincePreviousQuiet},
		"back at the load, from its start": {before: change(5, 10, false), x: change(24, 34, false), spans: all, want: SincePreviousNotJudged},
		// The load came back and was quiet, whatever a third one is measured against.
		"quiet at the load, then another": {before: change(5, 10, false), x: change(44, 46, false), spans: all, want: SincePreviousQuiet},
		"a pattern left":                  {before: pattern(load(change(5, 10, false))), x: load(change(24, 34, false)), spans: all, want: SincePreviousNotJudged},
		"browser documents":               {before: change(5, 10, false), x: change(30, 34, false), spans: all, kind: SeriesBrowserDocument, want: SincePreviousNotComparable},
		"rare events":                     {before: change(5, 10, false), x: change(20, 21, true), spans: all, kind: SeriesDevice, want: SincePreviousQuiet},
	} {
		judged := JudgedSeries{spans: map[string]map[string][]timeSpan{tc.x.Scope: {"s": tc.spans}}, cut: map[string][]timeSpan{"s": tc.cut}}
		// The engine lists changes by their onset, those of other series among them.
		anomalies := []Anomaly{tc.x, {Series: "other", Scope: tc.x.Scope, Onset: at(6), End: at(11), Effect: 1}, tc.before}
		judged.sincePrevious(anomalies, map[string]Series{"s": {ID: "s", Kind: tc.kind, Bucket: bucket}}, levels, DefaultDetectParams)
		if got := anomalies[0].SincePrevious; got != tc.want || anomalies[1].SincePrevious != "" || anomalies[2].SincePrevious != "" {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
