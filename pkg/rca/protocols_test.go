package rca

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Page metrics are symptoms only when asked for and nothing else can be judged.
func TestBrowserSymptoms(t *testing.T) {
	start := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	const buckets = 120
	bucket := 10 * time.Second
	levels := []LoadLevel{{Start: start, End: start.Add(buckets * bucket), VUsers: 5}}
	page := func(metric string, step float64) Series {
		s := Series{ID: "browser_document/" + metric + "/abc/p75", Kind: SeriesBrowserDocument, Unit: "ms", Observation: ObservationInterval, Bucket: bucket, Nodes: []string{ActionNodeID("Open shop")},
			Document: &DocumentCohort{TimelineQualification: BrowserEvidenceQualified, ClockQualification: BrowserEvidenceQualified, SourceCoverageQualification: BrowserEvidenceQualified, Metric: metric, Windows: map[time.Time]DocumentWindow{}}}
		for i := range buckets {
			at, value := start.Add(time.Duration(i)*bucket), 1500+float64(i%7)*10
			if i >= 80 {
				value += step
			}
			s.Points = append(s.Points, SeriesPoint{At: at, Value: value, Valid: true, Count: 30})
			s.Document.Windows[at] = DocumentWindow{Start: at, End: at.Add(bucket - time.Second), MonotonicVerified: true, MonotonicVUsers: 5, MonotonicSpanID: "span"}
		}
		return s
	}
	transaction := Series{ID: "transaction/Open/p95_ms", Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: bucket}
	for i := range buckets {
		transaction.Points = append(transaction.Points, SeriesPoint{At: start.Add(time.Duration(i) * bucket), Value: 100 + float64(i%5), Valid: true})
	}
	host := Series{ID: "dependency/browser:tags.local/browser/total_ms", Kind: SeriesLatency, Measures: signatures.KindDownstreamLatency, Role: RoleCause, Unit: "ms", Observation: ObservationInterval, Bucket: bucket, Nodes: []string{DependencyNodeID("browser:tags.local")}}
	for i := range buckets {
		value := 50 + float64(i%5)
		if i >= 79 {
			value += 900
		}
		host.Points = append(host.Points, SeriesPoint{At: start.Add(time.Duration(i) * bucket), Value: value, Valid: true})
	}
	graph := GraphInput{Calls: []GraphCall{{Action: "Open shop", DependencyType: DependencyBrowser, Target: "tags.local"}}}
	run := func(asked bool, step float64, series ...Series) Assessment {
		return Analyze(AnalysisInput{BrowserSymptoms: asked, Graph: graph, Detection: DetectionInput{Levels: levels, Series: append([]Series{page("lcp", step), page("cls", step), host}, series...)}}, nil)
	}
	limited := func(a Assessment) bool {
		for _, l := range a.Limitations {
			if l.Code == LimitationBrowserSymptomsUnused {
				return true
			}
		}
		return false
	}
	if a := run(true, 900); len(a.Hypotheses) != 1 || a.Hypotheses[0].Signature != signatures.DownstreamSlowdown.Name || len(a.Hypotheses[0].Symptoms) != 1 || a.Hypotheses[0].Confidence == ConfidenceLow || limited(a) {
		t.Fatalf("%+v\n%+v\n%+v", a.Hypotheses, a.Anomalies, a.Limitations)
	}
	for name, a := range map[string]Assessment{"not asked": run(false, 900), "steady": run(true, 0)} {
		if len(a.Hypotheses) > 0 || limited(a) {
			t.Errorf("%s: %+v %+v", name, a.Hypotheses, a.Limitations)
		}
	}
	if a := run(true, 900, transaction); len(a.Hypotheses) > 0 || !limited(a) {
		t.Errorf("%+v", a.Hypotheses)
	}
}
