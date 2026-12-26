package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/rcafixture"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

var rcaChartRun = time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)

func rcaChartTestSeries(id string, bucket, length time.Duration, value func(time.Duration) float64) rca.Series {
	s := rca.Series{ID: id, Bucket: bucket, Unit: "ms"}
	for at := time.Duration(0); at < length; at += bucket {
		v := value(at)
		s.Points = append(s.Points, rca.SeriesPoint{At: rcaChartRun.Add(at), Value: v, Valid: !math.IsNaN(v)})
	}
	return s
}

func rcaChartStep(from, to, before, during float64) func(time.Duration) float64 {
	return func(at time.Duration) float64 {
		if m := at.Minutes(); m >= from && m < to {
			return during
		}
		return before
	}
}

// rcaChartFixture is an eight-hour run whose checkout is slow for six of them,
// after its service's CPU rose; the memory beside it stayed as it was.
func rcaChartFixture() (*rca.Assessment, []rca.Series, []rca.LoadLevel) {
	const run = 8 * time.Hour
	series := []rca.Series{
		rcaChartTestSeries("transaction/checkout/p95_ms", 10*time.Second, run, func(at time.Duration) float64 {
			if at == 90*time.Minute {
				return 777 // the bucket the change began in
			}
			return rcaChartStep(90, 450, 100, 900)(at)
		}),
		rcaChartTestSeries("monitor/prometheus/src/cpu_usage/abcd", time.Minute, run, rcaChartStep(88, 450, 30, 95)),
		rcaChartTestSeries("monitor/prometheus/src/memory_usage/abcd", 5*time.Minute, run, func(time.Duration) float64 { return 40 }),
	}
	change := func(id, series string, from float64) rca.Anomaly {
		return rca.Anomaly{ID: id, Series: series, Onset: rcaChartRun.Add(time.Duration(from) * time.Minute), End: rcaChartRun.Add(450 * time.Minute), OnsetUncertainty: 20 * time.Second,
			Scope: rca.ScopeTime, Direction: rca.DirectionIncrease, Unit: "ms", Evidence: []rca.EvidenceRef{{ID: "e-" + id, Kind: "interval", Locator: series}}}
	}
	a := &rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeSupported,
		Anomalies: []rca.Anomaly{change("symptom", series[0].ID, 90), change("cpu", series[1].ID, 88)},
		Hypotheses: []rca.Hypothesis{{ID: "h1", Rank: 1, Signature: "resource_pressure", Confidence: rca.ConfidenceHigh, Symptoms: []string{"symptom"}, ConfidenceSymptom: "symptom",
			Chain: []rca.ChainStep{{From: "cpu", To: "symptom", Relation: rca.RelationPrecedes}}, Supporting: []rca.EvidenceRef{{ID: "e-cpu"}}}},
	}
	a.Detection.Params = rca.DefaultDetectParams
	levels := []rca.LoadLevel{
		{Start: rcaChartRun.Add(30 * time.Second), End: rcaChartRun.Add(80 * time.Minute), VUsers: 50},
		{Start: rcaChartRun.Add(81 * time.Minute), End: rcaChartRun.Add(run), VUsers: 100},
	}
	a.Detection.Levels = levels
	return a, series, levels
}

func rcaChartSeriesOf(chart RCAHypothesisChart, id string) *RCAChartSeries {
	for i := range chart.Series {
		if chart.Series[i].Series == id {
			return &chart.Series[i]
		}
	}
	return nil
}

func TestRCAChartOfALongAnomalyShowsItsOnset(t *testing.T) {
	a, series, levels := rcaChartFixture()
	charts := rcaHypothesisCharts(a, series, levels, func(rca.Hypothesis) []string { return []string{series[2].ID} })
	if len(charts) != 1 || len(charts[0].Series) != 4 {
		t.Fatalf("%+v", charts)
	}
	chart := charts[0]
	step := time.Duration(chart.StepMs) * time.Millisecond
	symptom, cause, flat, load := &chart.Series[0], &chart.Series[1], &chart.Series[2], &chart.Series[3]
	if symptom.Role != rcaChartSymptom || cause.Role != rcaChartCause || flat.Role != rcaChartContradicting || !flat.Flat || load.Role != rcaChartLoad {
		t.Fatalf("roles: %+v", chart.Series)
	}
	for _, s := range chart.Series {
		if len(s.Values) != len(symptom.Values) || len(s.Values) > maxRCAChartPoints || len(s.Values) < 60 {
			t.Fatalf("%s has %d values", s.Series, len(s.Values))
		}
	}
	// The step the change began in is as measured, and starts at the onset.
	onset := int(symptom.Onset.Sub(chart.Start) / step)
	if chart.Start.Add(time.Duration(onset)*step) != rcaChartRun.Add(90*time.Minute) || *symptom.Values[onset] != 777 || *symptom.Values[onset-1] != 100 || *symptom.Values[onset+1] != 900 || symptom.OnsetUncertaintyMs != 20_000 {
		t.Fatalf("onset at step %d of %v: %v", onset, step, *symptom.Values[onset])
	}
	if !chart.Start.Before(rcaChartRun.Add(60*time.Minute)) || chart.Start.Add(time.Duration(len(symptom.Values))*step).Before(rcaChartRun.Add(450*time.Minute)) {
		t.Fatalf("window from %s, %d steps of %s", chart.Start, len(symptom.Values), step)
	}
	// A flat indicator is drawn though nothing in it changed, without gaps
	// though its bucket is wider than the step.
	for i, v := range flat.Values {
		if at := chart.Start.Add(time.Duration(i) * step); (v == nil || *v != 40) && !at.Before(rcaChartRun) && at.Before(rcaChartRun.Add(8*time.Hour)) {
			t.Fatalf("flat step %d: %v", i, v)
		}
	}
	if flat.Onset != nil || load.Unit != "VUsers" || len(chart.LoadSteps) != 1 || chart.LoadSteps[0] != rcaChartRun.Add(80*time.Minute+30*time.Second) {
		t.Fatalf("load steps %v", chart.LoadSteps)
	}
}

func TestRCAChartKeepsGapsAndBounds(t *testing.T) {
	a, series, _ := rcaChartFixture()
	for i, p := range series[0].Points {
		if at := p.At.Sub(rcaChartRun); at >= 200*time.Minute && at < 230*time.Minute {
			series[0].Points[i].Valid = false
		}
	}
	// Nine symptoms do not crowd out the cause, or what speaks against it.
	h := &a.Hypotheses[0]
	for i := range 8 {
		id := fmt.Sprintf("transaction/t%d/p95_ms", i)
		series = append(series, rcaChartTestSeries(id, 10*time.Second, 8*time.Hour, rcaChartStep(90, 450, 1, 2)))
		x := a.Anomalies[0]
		x.ID, x.Series, x.Evidence = fmt.Sprint("s", i), id, nil
		a.Anomalies = append(a.Anomalies, x)
		h.Symptoms = append(h.Symptoms, x.ID)
	}
	for range 7 {
		a.Hypotheses = append(a.Hypotheses, a.Hypotheses[0])
	}
	charts := rcaHypothesisCharts(a, series, nil, func(rca.Hypothesis) []string { return []string{series[2].ID} })
	if len(charts) != maxRCAChartHypotheses || len(charts[0].Series) != maxRCAChartSeries {
		t.Fatalf("%d charts, %d series", len(charts), len(charts[0].Series))
	}
	chart := charts[0]
	if rcaChartSeriesOf(chart, series[1].ID) == nil || rcaChartSeriesOf(chart, series[2].ID) == nil {
		t.Fatalf("%+v", chart.Series)
	}
	middle := int(rcaChartRun.Add(215*time.Minute).Sub(chart.Start) / (time.Duration(chart.StepMs) * time.Millisecond))
	if v := chart.Series[0].Values[middle]; v != nil {
		t.Fatalf("a gap reads %v", *v)
	}
}

// A hypothesis about a breached target without an onset is drawn over the run.
func TestRCAChartWithoutAnOnset(t *testing.T) {
	a, series, levels := rcaChartFixture()
	a.Anomalies = nil
	a.StateSymptoms = []rca.StateSymptom{{Target: rca.Target{ID: "target", SeriesID: series[0].ID}, State: rca.StateNoOnset}}
	a.StateEvidence = []rca.StateEvidence{{ID: "held", Series: series[1].ID, State: rca.StateSaturated}}
	a.Hypotheses[0].Symptoms, a.Hypotheses[0].ConfidenceSymptom, a.Hypotheses[0].Chain, a.Hypotheses[0].States = []string{"target"}, "target", nil, []string{"held"}
	charts := rcaHypothesisCharts(a, series, levels, nil)
	if len(charts) != 1 || len(charts[0].Series) != 3 || charts[0].Series[0].Onset != nil || charts[0].Series[1].Role != rcaChartCause || charts[0].Start != rcaChartRun {
		t.Fatalf("%+v", charts)
	}
}

// A value is drawn for its own bucket and no longer: a step nothing was measured
// in is null, and so is what lies between the samples of an excerpt.
func TestRCAChartValuesHoldForTheirBucket(t *testing.T) {
	at := func(seconds int) time.Time { return rcaChartRun.Add(time.Duration(seconds) * time.Second) }
	s := rca.Series{ID: "s", Bucket: 10 * time.Second}
	for _, second := range []int{0, 10, 30, 40} {
		s.Points = append(s.Points, rca.SeriesPoint{At: at(second), Value: float64(second + 1), Valid: true})
	}
	line := func(values []*float64) string {
		var out []string
		for _, v := range values {
			if v == nil {
				out = append(out, "-")
			} else {
				out = append(out, fmt.Sprint(*v))
			}
		}
		return strings.Join(out, " ")
	}
	for name, tc := range map[string]struct {
		sampled        bool
		start, step, n int
		want           string
	}{
		"a missing bucket":        {false, 0, 10, 5, "1 11 - 31 41"},
		"steps off the buckets":   {false, 7, 10, 4, "11 - 31 41"},
		"finer steps":             {false, 0, 5, 10, "1 1 11 11 - - 31 31 41 41"},
		"finer steps of a sample": {true, 0, 5, 10, "1 - 11 - - - 31 - 41 -"},
	} {
		if got := line(rcaChartValues(s, tc.sampled, "", at(tc.start), time.Duration(tc.step)*time.Second, tc.n)); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
	// Sampled every 100 s or 200 s, and changed between two samples.
	onset := at(550)
	v := func(x float64) *float64 { return &x }
	excerpt := RCAEvidenceExcerpt{Series: "transaction/a/p95_ms", Sampled: true}
	for _, second := range []int{0, 100, 200, 400, 500, 700, 800, 1000, 1100} {
		value := 1.0
		if second > 550 {
			value = 9
		}
		excerpt.Points = append(excerpt.Points, RCAExcerptPoint{At: at(second), Value: v(value)})
	}
	a := &rca.Assessment{Anomalies: []rca.Anomaly{{ID: "s", Series: excerpt.Series, Onset: onset, End: at(1100)}}, Hypotheses: []rca.Hypothesis{{ID: "h", Rank: 1, Symptoms: []string{"s"}, ConfidenceSymptom: "s"}}}
	charts := rcaChartsOf(rcaAnalysisPayload{Assessment: a, Excerpts: []RCAEvidenceExcerpt{excerpt}})
	if len(charts) != 1 || charts[0].StepMs != 200_000 {
		t.Fatalf("%+v", charts)
	}
	for i, value := range charts[0].Series[0].Values {
		from := charts[0].Start.Add(time.Duration(i) * 200 * time.Second)
		if value == nil && !from.After(at(1100)) || value != nil && (*value == 9) != !from.Before(onset) {
			t.Errorf("at %s: %s", from, line(charts[0].Series[0].Values))
		}
	}
}

// An analysis from before charts were stored is drawn from its excerpts.
func TestRCAChartsFallBackToExcerpts(t *testing.T) {
	a, series, levels := rcaChartFixture()
	payload := rcaAnalysisPayload{Assessment: a, Excerpts: rcaEvidenceExcerpts(a, series)}
	old := rcaChartsOf(payload)
	if len(old) != 1 || !old[0].Sampled || len(old[0].Series) != 3 || old[0].Series[0].Title != "checkout · p95 latency" || old[0].Series[0].RoleTitle != "Symptom" {
		t.Fatalf("%+v", old)
	}
	gaps := 0
	for _, v := range old[0].Series[0].Values {
		if v == nil {
			gaps++
		}
	}
	if gaps > 1 {
		t.Fatalf("%d gaps between sampled points", gaps)
	}
	payload.Charts = rcaHypothesisCharts(a, series, levels, nil)
	if now := rcaChartsOf(payload); len(now) != 1 || now[0].Sampled || payload.Charts[0].Series[0].Title != "" {
		t.Fatalf("%+v", now)
	}
}

func TestStoredRCAChartsGoBeforeTheExcerpts(t *testing.T) {
	a, series, levels := rcaChartFixture()
	payload := rcaAnalysisPayload{Assessment: a, Excerpts: rcaEvidenceExcerpts(a, series), Charts: rcaHypothesisCharts(a, series, levels, nil)}
	excerpts := len(payload.Excerpts)
	body, err := boundStoredRCAPayload(&payload)
	if err != nil || len(payload.Charts) != 1 || len(a.Limitations) != 0 || !strings.Contains(string(body), `"charts"`) {
		t.Fatalf("within the limit: %v %d", err, len(payload.Charts))
	}
	payload.Charts[0].Series[0].Title = strings.Repeat("x", storage.MaxRCAPayloadBytes)
	if _, err := boundStoredRCAPayload(&payload); err != nil || payload.Charts != nil || len(payload.Excerpts) != excerpts || len(a.Hypotheses) != 1 || !rcaLimitation(a, limitationAssessmentTrimmed) {
		t.Fatalf("over it: %v, %d charts, %d excerpts", err, len(payload.Charts), len(payload.Excerpts))
	}
	// What was cut before does not spare the SLA details that must go too.
	payload.Charts = rcaHypothesisCharts(a, series, levels, nil)
	a.Acceptance.Details = []string{strings.Repeat("x", storage.MaxRCAPayloadBytes), "y"}
	if _, err := boundStoredRCAPayload(&payload); err != nil || len(a.Acceptance.Details) != 0 {
		t.Fatalf("%v, %d details", err, len(a.Acceptance.Details))
	}
}

// TestRCAChartsRoute: an analysis of an archived run keeps charts, a flat
// indicator of the cause among them, and its bundle leaves them out.
func TestRCAChartsRoute(t *testing.T) {
	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	run := syntheticArchive(t, server, store, rcafixture.ShapeStep, 1, nil)
	a := completedRCAAssessment(t, server, run.id, map[string]any{})
	h := rcaHypothesis(a, "resource_pressure")
	if h == nil {
		t.Fatalf("%+v", a.Hypotheses)
	}
	get := func(path string) (int, []byte) {
		reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/"+run.id+"/archive/root-cause/analyses/"+a.AnalysisID+path, nil)
		return reply.Code, reply.Body.Bytes()
	}
	code, body := get("/charts?hypothesis=" + h.ID)
	var out RCAHypothesisCharts
	if code != http.StatusOK || json.Unmarshal(body, &out) != nil || out.AnalysisID != a.AnalysisID || len(out.Charts) != 1 || out.Charts[0].Sampled {
		t.Fatalf("%d %s", code, body)
	}
	var roles []string
	for _, s := range out.Charts[0].Series {
		roles = append(roles, fmt.Sprintf("%s %t %s", s.Role, s.Flat, s.Title))
	}
	if !strings.HasPrefix(roles[0], "symptom false") || !slices.ContainsFunc(roles, func(r string) bool { return strings.HasPrefix(r, "cause false ") && strings.Contains(r, "cpu") }) ||
		!slices.ContainsFunc(roles, func(r string) bool { return strings.HasPrefix(r, "contradicting true ") && strings.Contains(r, "mem") }) {
		t.Fatalf("%q in\n%s", roles, describeSynthetic(run, a))
	}
	if code, _ := get("/charts?hypothesis=unknown"); code != http.StatusNotFound {
		t.Fatalf("unknown hypothesis: %d", code)
	}
	if code, body := get("/bundle"); code != http.StatusOK || strings.Contains(string(body), `"charts"`) {
		t.Fatalf("bundle: %d", code)
	}
	if view, err := server.latestRootCauseV2(storage.DefaultProjectID, run.id); err != nil || len(view.Charts) == 0 {
		t.Fatalf("report: %v", err)
	}
}

// TestRootCauseChartsInDocuments: each format draws the charts of the
// hypotheses its profile shows, and no other.
func TestRootCauseChartsInDocuments(t *testing.T) {
	a, series, levels := rcaChartFixture()
	second := a.Hypotheses[0]
	second.ID, second.Rank, second.Signature = "h2", 2, "garbage_collection"
	a.Hypotheses = append(a.Hypotheses, second)
	view := reportRootCauseFromV2(a, nil)
	view.Charts = rcaChartsOf(rcaAnalysisPayload{Assessment: a, Charts: rcaHypothesisCharts(a, series, levels, func(rca.Hypothesis) []string { return []string{series[2].ID} })})
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	for profileID, want := range map[string]int{"engineer": 2, "executive": 1} {
		profile, _ := lookupRunArchiveReportProfile(profileID)
		if !slices.Contains(profile.IncludedSections, "rca") {
			t.Fatalf("%s has no root cause", profileID)
		}
		charts, err := buildReportDocumentChartsForProfile(report, profile)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, chart := range charts {
			if strings.HasPrefix(chart.ID, rcaDocumentChartPrefix) {
				ids = append(ids, chart.ID)
			}
		}
		if len(ids) != want {
			t.Fatalf("%s: %q", profileID, ids)
		}
		texts := rcaExportTexts(t, report, profileID)
		flat := "Stayed within its baseline: memory_usage"
		if profileID == "executive" {
			flat = "Stayed within its baseline: what the monitoring measured of "
		}
		if n := strings.Count(texts["html"], `<svg xmlns="http://www.w3.org/2000/svg" data-chart-id="root-cause-`); n != want || !strings.Contains(texts["html"], "data-onset-band") ||
			!strings.Contains(texts["html"], "data-load-step") || !strings.Contains(texts["html"], flat) {
			t.Fatalf("%s: %d charts in HTML", profileID, n)
		}
		if n := strings.Count(texts["docx"], `descr="#`); n != want {
			t.Fatalf("%s: %d charts in Word", profileID, n)
		}
		if n := strings.Count(texts["light"], "data:image/svg+xml;base64,"); n != want {
			t.Fatalf("%s: %d charts in light HTML", profileID, n)
		}
		if n := strings.Count(strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, consistencyMatrixManifest()), "\n"), reportDocumentChartMarker+rcaDocumentChartPrefix); n != want {
			t.Fatalf("%s: %d charts in PDF", profileID, n)
		}
		if !strings.Contains(texts["pptx"], "cause against symptom") {
			t.Fatalf("%s: no chart in PowerPoint", profileID)
		}
	}
}

// A change that came in bursts, or in the tail, shows although a step holds
// several buckets and most of them are as before.
func TestRCAChartShowsBursts(t *testing.T) {
	a, series, levels := rcaChartFixture()
	series[0] = rcaChartTestSeries(series[0].ID, 10*time.Second, 8*time.Hour, func(at time.Duration) float64 {
		if at >= 90*time.Minute && at < 450*time.Minute && at%time.Minute == 0 {
			return 900
		}
		return 100
	})
	a.Anomalies[0].Pattern, a.Anomalies[0].Effect = rca.PatternBursts, 800
	chart := rcaChartsOf(rcaAnalysisPayload{Assessment: a, Charts: rcaHypothesisCharts(a, series, levels, nil)})[0]
	step := time.Duration(chart.StepMs) * time.Millisecond
	symptom := chart.Series[0]
	if after := int(rcaChartRun.Add(200*time.Minute).Sub(chart.Start) / step); symptom.Extreme != rcaChartHighest || *symptom.Values[after] != 900 || *symptom.Values[0] != 100 {
		t.Fatalf("%q %v", symptom.Extreme, *symptom.Values[after])
	}
	if chart.Series[1].Extreme != "" {
		t.Error("a step change is not of its extremes")
	}
	view := reportRootCauseFromV2(a, nil)
	view.Charts = []RCAHypothesisChart{chart}
	if spec, ok := rcaDocumentChartSpec(&view, view.Hypotheses[0], time.UTC); !ok || !strings.Contains(spec.Panels[0].Title, "highest of each step") {
		t.Errorf("%+v", spec.Panels)
	}
}

// Nothing began at the onset of a change that was there throughout: no surface
// draws or names one.
func TestRootCauseOfARunSlowThroughoutHasNoOnset(t *testing.T) {
	a, series, levels := rcaChartFixture()
	onset := a.Anomalies[0].Onset
	a.Anomalies[0].Scope = rca.ScopeLoad
	a.Detection.Levels = []rca.LoadLevel{{Start: onset.Add(-30 * time.Second), End: onset.Add(6 * time.Hour)}}
	view := reportRootCauseFromV2(a, nil)
	view.Charts = rcaChartsOf(rcaAnalysisPayload{Assessment: a, Charts: rcaHypothesisCharts(a, series, levels, nil)})
	h := view.Hypotheses[0]
	spec, ok := rcaDocumentChartSpec(&view, h, time.UTC)
	if symptom, cause := spec.Panels[0], spec.Panels[1]; !ok || symptom.Onset != nil || symptom.Band != nil || strings.Contains(symptom.Note, "began") || cause.Onset == nil || !strings.Contains(cause.Note, "began") {
		t.Errorf("%+v", spec.Panels)
	}
	for _, row := range reportHypothesisRows(&view, h, time.UTC) {
		if row.Label == "Onset" {
			t.Errorf("%+v", row)
		}
	}
	page := renderRCAHandoffMarkdown(&RCAHandoff{When: RCAHandoffWhen{Onset: h.Onset, ChangedThroughout: h.ChangedThroughout}})
	if strings.Contains(page, "Began") || !strings.Contains(page, rcaThroughoutTitle) {
		t.Error(page)
	}
}

// A small change of a large value shows; an indicator that stayed flat keeps zero.
func TestReportChartPanelZoom(t *testing.T) {
	values := []float64{1000, 1000, 1050, 1050}
	if low, high := (reportChartPanel{Values: values, Zoom: true}).scale(); low <= 900 || high != 1050 {
		t.Errorf("zoomed from %v to %v", low, high)
	}
	if low, _ := (reportChartPanel{Values: values}).scale(); low != 0 {
		t.Errorf("not zoomed from %v", low)
	}
	if low, _ := (reportChartPanel{Values: []float64{100, 900}, Zoom: true}).scale(); low != 0 {
		t.Errorf("a large change from %v", low)
	}
	for note, want := range map[string]string{"": "Cause: x (ms); the axis starts at 499, not at 0", "it began at 1:02 PM": "Cause: x (ms), it began at 1:02 PM; the axis starts at 499, not at 0"} {
		if got := (reportChartPanel{Title: "Cause: x (ms)", Note: note, Values: []float64{500, 504}, Zoom: true}).heading(); got != want {
			t.Errorf("heading %q", got)
		}
	}
	if got := (reportChartPanel{Title: "Cause: x (ms)", Values: []float64{100, 900}, Zoom: true}).heading(); got != "Cause: x (ms)" {
		t.Errorf("heading from zero %q", got)
	}
	p := reportChartPanel{Values: []float64{99.92, 99.99}, Zoom: true}
	if low, high := p.scale(); p.tick(low) == p.tick(high) || p.tick(high) != "99.99" {
		t.Errorf("ticks %s and %s", p.tick(low), p.tick(high))
	}
}
