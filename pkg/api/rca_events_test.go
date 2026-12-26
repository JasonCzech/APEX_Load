package api

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

func eventAt(seconds float64) time.Time {
	return exemplarFixtureStart.Add(time.Duration(seconds * float64(time.Second)))
}

// eventCollector is a run of one steady hour on one-second windows, settled
// after half a minute.
func eventCollector(coverage ...RunMonitorCoverage) *providerEvents {
	manifest := &RunArchiveManifest{MonitorDiagnosticsFile: "monitor_diagnostics.v1.jsonl", MonitorCoverage: coverage}
	return newProviderEvents(manifest, secondWindows(3600), []rca.LoadLevel{{Start: eventAt(30), End: eventAt(3600), VUsers: 5}}, nil)
}

func problemAt(id string, seconds float64, entities ...string) monitorprovider.Diagnostic {
	d := monitorprovider.Diagnostic{ID: id, Provider: monitorprovider.ProviderDynatrace, Kind: "problem", Status: "OPEN", Summary: "Response time degradation", TimestampUTC: eventAt(seconds), EntityIDs: map[string]string{}, DeepLink: "https://monitor.shop.local/#problems/problemdetails;pid=" + id}
	for i, e := range entities {
		d.EntityIDs[fmt.Sprintf("entity_%d", i)] = e
	}
	return d
}

func eventTotal(s rca.Series) (total float64) {
	for _, p := range s.Points {
		total += p.Value
	}
	return total
}

// Each event counts once, where it began, however often it was polled and by
// however many sources.
func TestRCAEventsCountOnceAtTheirStart(t *testing.T) {
	e := eventCollector(RunMonitorCoverage{SourceID: "dt"}, RunMonitorCoverage{SourceID: "dt-2"})
	e.add("dt", problemAt("p1", 1200, "SERVICE-1", "HOST-1"))
	e.add("dt-2", problemAt("p1", 1200, "SERVICE-1", "HOST-1"))
	e.add("dt", problemAt("before", -4000, "SERVICE-1"))
	alert := monitorprovider.Diagnostic{ID: "alert-1", Provider: monitorprovider.ProviderPrometheus, Kind: "alert", Status: "no_longer_observed", Summary: "HighLatency", TimestampUTC: eventAt(3500), EntityIDs: map[string]string{"job": "checkout", "alertname": "HighLatency"},
		Properties: map[string]string{"active_at": eventAt(2000).Format(time.RFC3339Nano), diagnosticFaultStarts: eventAt(900).Format(time.RFC3339Nano) + "," + eventAt(2000).Format(time.RFC3339Nano), diagnosticFaultCount: "2"}}
	e.add("prom", alert)
	pending := alert
	pending.ID, pending.Status, pending.Properties = "alert-2", "pending", map[string]string{"active_at": eventAt(1000).Format(time.RFC3339Nano), diagnosticFaultCount: "0"}
	e.add("prom", pending)
	down := monitorprovider.Diagnostic{ID: "target-1", Provider: monitorprovider.ProviderPrometheus, Kind: "target", Status: "down", TimestampUTC: eventAt(3500), EntityIDs: map[string]string{"job": "checkout", "instance": "10.0.0.7:9090"}}
	e.add("prom", down)
	series, limitations := e.series(-1)
	byID := seriesByID(series)
	problem := byID["event/dt/SERVICE-1 and 1 more/problem"]
	if eventTotal(problem) != 1 || len(problem.Nodes) != 2 || len(problem.Records) != 1 || problem.Records[0].Ref.Link == "" || problem.Records[0].Ref.Source != "dt" || !problem.Records[0].At.Equal(eventAt(1200)) {
		t.Fatalf("%+v", series)
	}
	if alert := byID["event/prom/checkout/alert"]; eventTotal(alert) != 2 || len(alert.Nodes) != 1 || alert.Role != rca.RoleCause {
		t.Fatalf("%+v", alert)
	}
	if pending := byID["event/prom/checkout/alert_pending"]; eventTotal(pending) != 1 || pending.Role != rca.RoleDetail {
		t.Fatalf("%+v", pending)
	}
	// An older archive's down target has no start to place it at.
	if len(series) != 3 || limitationCodes(limitations) != limitationProviderEventsCut || !strings.Contains(limitations[0].Detail, "1 alerts and targets whose start") {
		t.Fatalf("%d series %+v", len(series), limitations)
	}
}

// An alert's or a target's ID is of its labels alone, so two environments'
// alerts are told apart by when they fired. What two sources of one environment
// saw is one event, connected by either's binding.
func TestRCAEventsOfTwoEnvironmentsAreTwo(t *testing.T) {
	at := func(seconds float64) string { return eventAt(seconds).Format(time.RFC3339Nano) }
	fault := func(kind string, seconds ...float64) monitorprovider.Diagnostic {
		var starts []string
		for _, s := range seconds {
			starts = append(starts, at(s))
		}
		return monitorprovider.Diagnostic{ID: "labels", Provider: monitorprovider.ProviderPrometheus, Kind: kind, Status: "firing", TimestampUTC: eventAt(3500), EntityIDs: map[string]string{"job": "checkout"},
			Properties: map[string]string{"first_observed_utc": at(5), diagnosticFaultStarts: strings.Join(starts, ","), diagnosticFaultCount: fmt.Sprint(len(starts))}}
	}
	for name, c := range map[string]struct {
		one, two monitorprovider.Diagnostic
		// events are what each source's series counts, and bound whether each
		// is connected by the second source's binding.
		events [2]float64
		bound  [2]bool
	}{
		"one alert":             {fault("alert", 900), fault("alert", 900), [2]float64{1, 0}, [2]bool{true, false}},
		"alerts of two":         {fault("alert", 900), fault("alert", 901), [2]float64{1, 1}, [2]bool{false, true}},
		"one more seen by one":  {fault("alert", 900), fault("alert", 900, 2000), [2]float64{1, 1}, [2]bool{true, true}},
		"one target":            {fault("target", 900), fault("target", 930), [2]float64{1, 0}, [2]bool{true, false}},
		"targets of two":        {fault("target", 900), fault("target", 1200), [2]float64{1, 1}, [2]bool{false, true}},
		"a problem of one name": {problemAt("p1", 900, "SERVICE-1"), problemAt("p1", 900, "SERVICE-1"), [2]float64{1, 0}, [2]bool{true, false}},
	} {
		e := eventCollector()
		e.bindings = map[string]string{"two": "http:payments"}
		e.add("one", c.one)
		e.add("two", c.two)
		// Another row of the same event is not another event.
		e.add("two", c.two)
		series, _ := e.series(-1)
		var events [2]float64
		var bound [2]bool
		for _, s := range series {
			i := 0
			if strings.HasPrefix(s.ID, "event/two/") {
				i = 1
			}
			events[i] += eventTotal(s)
			bound[i] = slices.Contains(s.Nodes, rca.SourceNodeID("two"))
		}
		if events != c.events || bound != c.bound || e.cutRare != 0 {
			t.Errorf("%s: %v events, bound %v, %d cut", name, events, bound, e.cutRare)
		}
	}
}

// One event read by a Grail query, by another one and by the events API is one.
func TestRCAEventReadByTwoQueriesCountsOnce(t *testing.T) {
	event := func(id, backend string) monitorprovider.Diagnostic {
		d := problemAt(id, 900, "SERVICE-1")
		d.Kind, d.Backend = "event", backend
		d.Properties = map[string]string{"event_type": "RESOURCE_CONTENTION_EVENT", "display_id": "ev-1"}
		return d
	}
	e := eventCollector()
	e.add("dt", event("first query's", "grail"))
	e.add("dt", event("second query's", "grail"))
	classic := event("ev-1", "")
	delete(classic.Properties, "display_id")
	e.add("dt", classic)
	other := event("third", "grail")
	other.Properties["display_id"] = "ev-2"
	e.add("dt", other)
	series, _ := e.series(-1)
	total := 0.
	for _, s := range series {
		total += eventTotal(s)
	}
	if total != 2 {
		t.Fatalf("%v events: %+v", total, series)
	}
}

// Events that a source was asked for and did not read are not said to be all
// there were.
func TestRCAEventsOfARefusedReadAreNotComplete(t *testing.T) {
	type rows = map[string]monitorprovider.Coverage
	both := &dynatrace.Selection{Problems: true, Events: true, Grail: []dynatrace.GrailQuery{{Name: "errors", Kind: "log"}, {Name: "cpu", Kind: "metric"}}}
	logs := &ElasticMonitoringMetadata{Signals: []string{"error"}}
	for name, c := range map[string]struct {
		source RunMonitorCoverage
		want   string
	}{
		"read":                 {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"problems": {Status: "complete"}, "events": {Status: "empty"}, "topology": {Status: "permission_denied"}}}, ""},
		"problems refused":     {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"problems": {Status: "permission_denied"}, "events": {Status: "complete"}}}, "src (not read in full: problems)"},
		"never polled":         {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": {Status: "unavailable"}}}, "src (not read in full: the last polls)"},
		"error logs forbidden": {RunMonitorCoverage{Pack: "elastic", Elastic: logs, ProviderCoverage: rows{elasticErrorQuery(t): {Status: "forbidden"}}}, "src (not read in full: a log query)"},
		"another is forbidden": {RunMonitorCoverage{Pack: "elastic", Elastic: logs, ProviderCoverage: rows{elasticErrorQuery(t): {Status: "complete"}, "a07c": {Status: "forbidden"}}}, ""},
		"only metrics":         {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: &dynatrace.Selection{}, ProviderCoverage: rows{"executor": {Status: "unavailable"}}}, ""},
	} {
		c.source.SourceID = "src"
		if got := strings.Join(eventCollector(c.source).sampled, "; "); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func elasticErrorQuery(t *testing.T) string {
	t.Helper()
	definitions := elastic.QuerySignalDefinitions(elastic.Selection{Errors: true})
	if len(definitions) == 0 {
		t.Fatal("no error query")
	}
	return definitions[0].QueryID
}

// What an enrichment read of the time before its windows is no news, except for
// a problem that was still open in one.
func TestRCAEnrichmentReadsTheHabitOfAWindow(t *testing.T) {
	row := func(d monitorprovider.Diagnostic) RunMonitorDiagnostic {
		return RunMonitorDiagnostic{SourceID: "k8s", Diagnostic: d}
	}
	restart := func(second float64) RunMonitorDiagnostic {
		return row(monitorprovider.Diagnostic{ID: fmt.Sprint("r", second), Provider: monitorprovider.ProviderKubernetes, Kind: "event", Status: "Warning", TimestampUTC: eventAt(second), Summary: "BackOff",
			EntityIDs: map[string]string{"namespace": "shop", "pod": "web-1"}, Properties: map[string]string{"event_type": "BackOff", "reason": "BackOff"}})
	}
	open := problemAt("open", 700, "SERVICE-1")
	closed := problemAt("closed", 700, "SERVICE-2")
	closed.Status, closed.Properties = "CLOSED", map[string]string{"end_time": eventAt(800).Format(time.RFC3339Nano)}
	e := eventCollector()
	e.addEnrichment(&rcaEnrichment{Windows: []rcaEnrichmentWindow{{From: eventAt(1500), To: eventAt(1800)}}, Diagnostics: []RunMonitorDiagnostic{restart(900), restart(1150), restart(1390), restart(1640), row(open), row(closed)}})
	series, _ := e.series(-1)
	var got []string
	for _, s := range series {
		got = append(got, fmt.Sprintf("%s %v %d", s.ID, eventTotal(s), len(s.Earlier)))
	}
	slices.Sort(got)
	if len(got) != 2 || !strings.HasPrefix(got[0], "event/k8s/SERVICE-1/problem 1 0") || !strings.HasSuffix(got[1], " 1 3") {
		t.Fatalf("%q", got)
	}
}

// Titles are text anyone could have written, and links go only to web pages.
func TestRCAEventTitlesAndLinksAreBounded(t *testing.T) {
	e := eventCollector()
	d := problemAt("p1", 1200, "SERVICE-1")
	d.Summary = "failure\u202e at token=abcdef0123456789abcdef0123456789 \x1b[31m" + strings.Repeat("x", 4000)
	d.DeepLink = "javascript:alert(1)"
	ref := e.reference("dt", d)
	if ref.Link != "" || len([]rune(ref.Title)) > maxEventTitleRunes || strings.ContainsAny(ref.Title, "\u202e\x1b") || strings.Contains(ref.Title, "abcdef0123456789") {
		t.Fatalf("%+v", ref)
	}
	for _, link := range []string{"https://user:pw@monitor.shop.local/x", "file:///etc/hosts", "https://", strings.Repeat("https://a.local/", 100)} {
		if got := eventLink(link); got != "" {
			t.Errorf("%q kept as %q", link, got)
		}
	}
}

// More events and entities than an analysis takes are cut to the kinds that
// say most, and said to be.
func TestRCAEventsAreBounded(t *testing.T) {
	e := eventCollector(RunMonitorCoverage{SourceID: "dt", ProviderCoverage: map[string]monitorprovider.Coverage{"logs": {Status: "partial", Truncated: true, Evidence: 100}}})
	for i := range 2 * rca.MaxEventRecords {
		d := problemAt(fmt.Sprintf("e%d", i), float64(i%3000), fmt.Sprintf("SERVICE-%d", i%300))
		d.Kind, d.Properties = "event", map[string]string{"event_type": "CUSTOM_DEPLOYMENT"}
		e.add("dt", d)
	}
	e.add("dt", problemAt("p1", 1200, "SERVICE-1"))
	series, limitations := e.series(-1)
	points := 0
	for _, s := range series {
		points += len(s.Points)
	}
	if len(series) != rca.MaxEventSeries || seriesByID(series)["event/dt/SERVICE-1/problem"].ID == "" || points > rca.MaxRowSeriesPoints || limitationCodes(limitations) != limitationProviderEventsCut+","+limitationProviderEventSample {
		t.Fatalf("%d series, %d points, %+v", len(series), points, limitations)
	}
	if series, _ := e.series(3); len(series) != 3 || !strings.HasSuffix(series[0].ID, "/problem") {
		t.Fatalf("%d", len(series))
	}
	// A day keeps within the points too.
	day := newProviderEvents(&RunArchiveManifest{}, secondWindows(10), []rca.LoadLevel{{Start: eventAt(0), End: eventAt(24 * 3600)}}, nil)
	if n := int(day.to.Sub(day.from)/day.bucket) + 1; n > dependencySeriesPoints(rca.MaxEventSeries)+1 {
		t.Fatalf("%d points of %s", n, day.bucket)
	}
}

// eventRun archives the checkout run, whose payment slows at 200 s, with the
// given diagnostics, its payment service known to the provider and mapped.
func eventRun(t *testing.T, slowed float64, diagnostics []RunMonitorDiagnostic) *rca.Assessment {
	t.Helper()
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	server, store := baselineTestServer(t)
	record := checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(slowed))
	writeArchiveSidecar(t, record, "monitor_diagnostics.v1.jsonl", diagnostics, func(m *RunArchiveManifest) {
		m.MonitorDiagnosticsFile, m.MonitorDiagnosticsCount = "monitor_diagnostics.v1.jsonl", int64(len(diagnostics))
		m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "dt", Dynatrace: &dynatrace.Selection{}, Topology: []monitorprovider.Entity{{ID: "SERVICE-1", Name: "payments", Type: "SERVICE"}, {ID: "SERVICE-9", Name: "reports", Type: "SERVICE"}}}}
	})
	body, _ := json.Marshal(rcaMappingDefinition{Dependency: "http:payments.shop.local", Provider: monitorprovider.ProviderDynatrace, EntityID: "SERVICE-1", Decision: rca.MappingApproved})
	if response := timeslotRequest(t, server, "POST", "/api/v1/analysis/rca-mappings?project_id="+storage.DefaultProjectID, map[string]any{"name": "payments", "definition": json.RawMessage(body)}); response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	return completedRCAAssessment(t, server, "rca-run", map[string]any{})
}

func errorLogs(rng *rand.Rand, service string, perSecond func(second int) float64) []RunMonitorDiagnostic {
	var out []RunMonitorDiagnostic
	for second := range 360 {
		for at := rng.ExpFloat64() / perSecond(second); at < 1; at += rng.ExpFloat64() / perSecond(second) {
			out = append(out, RunMonitorDiagnostic{SourceID: "dt", Diagnostic: monitorprovider.Diagnostic{ID: fmt.Sprintf("log-%d-%f", second, at), Provider: monitorprovider.ProviderDynatrace, Kind: "log", Status: "ERROR",
				TimestampUTC: eventAt(float64(second) + at), EntityIDs: map[string]string{"dt.entity.service": service}, Summary: "payment declined"}})
		}
	}
	return out
}

func TestRCAProviderEventsInAnAnalysis(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	steady := func(int) float64 { return 2 }
	problem := RunMonitorDiagnostic{SourceID: "dt", Diagnostic: problemAt("p1", 150, "SERVICE-1")}
	elsewhere := RunMonitorDiagnostic{SourceID: "dt", Diagnostic: problemAt("p2", 150, "SERVICE-9")}

	a := eventRun(t, 460, append(errorLogs(rng, "SERVICE-1", steady), problem, elsewhere))
	slow := rcaHypothesis(a, "downstream_slowdown")
	if slow == nil || slow.Rank != 1 || rcaHypothesis(a, "provider_event") != nil {
		t.Fatalf("%+v", a.Hypotheses)
	}
	if i := slices.IndexFunc(slow.Supporting, func(e rca.EvidenceRef) bool { return e.Kind == rca.EvidenceProviderEvent }); i < 0 || slow.Supporting[i].Title != "Response time degradation" {
		t.Fatalf("%+v", slow.Supporting)
	}
	// The problem elsewhere is said, not blamed; steady logs are nothing.
	if !rcaLimitation(a, rca.LimitationProviderEventsUnconnected) {
		t.Fatalf("%+v", a.Limitations)
	}
	for _, x := range a.Anomalies {
		if strings.HasSuffix(x.Series, "/error_log") {
			t.Fatalf("steady logs: %+v", x)
		}
	}
	if i := slices.IndexFunc(a.Coverage, func(c rca.Coverage) bool { return c.Evidence == "provider_events" }); i < 0 || a.Coverage[i].Status != rca.CoverageComplete {
		t.Fatalf("%+v", a.Coverage)
	}
	// Logs that burst before the slowdown do support it.
	burst := func(second int) float64 {
		if second >= 170 && second < 230 {
			return 12
		}
		return 2
	}
	a = eventRun(t, 460, errorLogs(rng, "SERVICE-1", burst))
	if rcaAnomalyOf(a, "event/dt/SERVICE-1/error_log") == nil {
		t.Fatalf("no burst: %+v", a.Anomalies)
	}
	// A run that stayed well has nothing to blame a problem for.
	a = eventRun(t, 60, []RunMonitorDiagnostic{problem})
	if len(a.Hypotheses) != 0 || a.Outcome != rca.OutcomeNoSupportedHypothesis {
		t.Fatalf("healthy: %s %+v", a.Outcome, a.Hypotheses)
	}
}

// When an alert fired is kept when it stops being seen, however often it was
// polled, and where a target went down.
func TestRCADiagnosticFaultStartsSurvivePolling(t *testing.T) {
	job := storage.RunMonitorJob{PrometheusDiagnosticTimes: map[string]storage.PrometheusDiagnosticObservationTimes{"k": {First: eventAt(0), Last: eventAt(60), Faults: []time.Time{eventAt(10), eventAt(50)}, FaultCount: 2}}}
	d := projectPrometheusDiagnostic(monitorprovider.Diagnostic{Kind: "target", Status: "up", TimestampUTC: eventAt(60)}, eventAt(0), job, "k")
	if starts := eventFaultStarts(d); len(starts) != 2 || !starts[1].Equal(eventAt(50)) || d.Properties[diagnosticFaultCount] != "2" {
		t.Fatalf("%+v", d)
	}
}

// A target that was down when it was first looked at has no known start; one
// that went down later does.
func TestRCATargetDownAtTheFirstPollIsUndated(t *testing.T) {
	at := func(seconds float64) string { return eventAt(seconds).Format(time.RFC3339Nano) }
	target := func(first float64, count string, starts ...string) monitorprovider.Diagnostic {
		return monitorprovider.Diagnostic{ID: "t", Provider: monitorprovider.ProviderPrometheus, Kind: "target", Status: "down", TimestampUTC: eventAt(3500), EntityIDs: map[string]string{"job": "checkout"},
			Properties: map[string]string{"first_observed_utc": at(first), diagnosticFaultStarts: strings.Join(starts, ","), diagnosticFaultCount: count}}
	}
	for name, c := range map[string]struct {
		target  monitorprovider.Diagnostic
		events  float64
		undated int
	}{
		"down all along":           {target(5, "1", at(5)), 0, 1},
		"went down":                {target(5, "1", at(900)), 1, 0},
		"down all along and again": {target(5, "2", at(5), at(900)), 1, 1},
	} {
		e := eventCollector()
		e.add("prom", c.target)
		series, _ := e.series(-1)
		if got := eventTotal(seriesByID(series)["event/prom/checkout/target_down"]); got != c.events || e.undated != c.undated || e.cutRare != 0 {
			t.Errorf("%s: %v events, %d undated, %d cut", name, got, e.undated, e.cutRare)
		}
	}
	if d := target(5, "1", at(5)); d.Properties[diagnosticFaultCount] != "1" {
		t.Fatal("the diagnostic was changed")
	}
}

// One document that two of a source's queries match is one event.
func TestRCAErrorLogDocumentsCountOnce(t *testing.T) {
	e := eventCollector()
	for i := range 3 {
		for _, kind := range []string{"log", "error"} {
			e.add("elk", monitorprovider.Diagnostic{ID: fmt.Sprint(kind, i), Kind: kind, Status: "error", Index: "logs-1", DocumentID: fmt.Sprint("doc-", i), TimestampUTC: eventAt(1200), EntityIDs: map[string]string{"service": "checkout"}})
		}
	}
	series, _ := e.series(-1)
	if len(series) != 1 || eventTotal(series[0]) != 3 || e.repeated != 3 {
		t.Fatalf("%+v", series)
	}
}

// A log whose document no source names is one event however many queries
// return it, and as many as one query returned when several read the same.
func TestRCAErrorLogsWithoutADocumentCountOnce(t *testing.T) {
	grail := func(query, id, service, message string, seconds float64) monitorprovider.Diagnostic {
		return monitorprovider.Diagnostic{ID: query + id, Provider: monitorprovider.ProviderDynatrace, Backend: "grail", Kind: "log", Status: "ERROR", Summary: message, TimestampUTC: eventAt(seconds),
			EntityIDs: map[string]string{"dt.entity.service": service}, Properties: map[string]string{"query_name": query}}
	}
	withheld := func(query, id string) monitorprovider.Diagnostic {
		return monitorprovider.Diagnostic{ID: query + id, Provider: monitorprovider.ProviderElasticsearch, Kind: "log", Status: "error", Index: "logs-1", QueryID: query, DocumentID: "redacted:" + query + id, Summary: "declined", TimestampUTC: eventAt(1200), Service: "checkout"}
	}
	on := func(d monitorprovider.Diagnostic, host string) monitorprovider.Diagnostic {
		d.EntityIDs["dt.entity.host"] = host
		return d
	}
	from := func(source string, d monitorprovider.Diagnostic) monitorprovider.Diagnostic {
		d.Correlation = source // the source it is added from
		return d
	}
	nowhere := func(id string) monitorprovider.Diagnostic {
		d := grail("all", id, "", "declined", 1200)
		d.EntityIDs = nil
		return d
	}
	for name, c := range map[string]struct {
		logs []monitorprovider.Diagnostic
		want float64
	}{
		"overlapping queries":            {[]monitorprovider.Diagnostic{grail("all", "1", "S-1", "declined", 1200), grail("all", "2", "S-1", "declined", 1200.5), grail("checkout", "1", "S-1", "declined", 1200), grail("checkout", "2", "S-1", "declined", 1200.5)}, 2},
		"different logs":                 {[]monitorprovider.Diagnostic{grail("all", "1", "S-1", "declined", 1200), grail("checkout", "2", "S-1", "timed out", 1200), grail("checkout", "3", "S-2", "declined", 1200)}, 3},
		"hosts of a service":             {[]monitorprovider.Diagnostic{on(grail("a", "1", "S-1", "refused", 1200), "H-A"), on(grail("b", "1", "S-1", "refused", 1200), "H-B"), grail("all", "1", "S-1", "refused", 1200), grail("any", "1", "S-1", "refused", 1200)}, 2},
		"a host only one query names":    {[]monitorprovider.Diagnostic{grail("all", "1", "S-1", "refused", 1200), on(grail("a", "1", "S-1", "refused", 1200), "H-A"), on(grail("b", "1", "S-1", "refused", 1200), "H-B")}, 2},
		"two environments":               {[]monitorprovider.Diagnostic{from("one", nowhere("1")), from("two", nowhere("2"))}, 2},
		"two environments' services":     {[]monitorprovider.Diagnostic{from("one", withheld("a", "1")), from("two", withheld("b", "1"))}, 2},
		"two sources of one environment": {[]monitorprovider.Diagnostic{from("one", grail("a", "1", "S-1", "refused", 1200)), from("two", grail("b", "1", "S-1", "refused", 1200))}, 1},
		// As Grail's IDs are: one for a query's logs of one time and text.
		"hosts one query returns":       {[]monitorprovider.Diagnostic{on(grail("errors", "1", "S-1", "refused", 1200), "H-A"), on(grail("errors", "1", "S-1", "refused", 1200), "H-B"), on(grail("errors", "1", "S-1", "refused", 1200), "H-B")}, 2},
		"one query of two environments": {[]monitorprovider.Diagnostic{from("one", nowhere("1")), from("two", nowhere("1"))}, 2},
		"one query of two sources":      {[]monitorprovider.Diagnostic{from("one", grail("a", "1", "S-1", "refused", 1200)), from("two", grail("a", "1", "S-1", "refused", 1200))}, 1},
		"withheld documents":            {[]monitorprovider.Diagnostic{withheld("a", "1"), withheld("a", "2"), withheld("b", "1"), withheld("b", "2"), withheld("b", "3")}, 3},
	} {
		e := eventCollector()
		for _, d := range c.logs {
			e.add(firstNonEmpty(d.Correlation, "source"), d)
		}
		series, _ := e.series(-1)
		total := 0.0
		for _, s := range series {
			total += eventTotal(s)
		}
		refs := map[string]bool{}
		for _, s := range series {
			for _, r := range s.Records {
				if refs[r.Ref.ID] {
					t.Errorf("%s: two logs are cited as one", name)
				}
				refs[r.Ref.ID] = true
			}
		}
		if total != c.want || e.repeated != len(c.logs)-int(c.want) {
			t.Errorf("%s: %v events, %d repeated", name, total, e.repeated)
		}
	}
}

// A deployment a provider recorded measures the evidence of its own cause;
// other changes stay events.
func TestRCADeploymentEventsAreTheirOwnEvidence(t *testing.T) {
	e := eventCollector(RunMonitorCoverage{SourceID: "dt"})
	for i, eventType := range []string{"CUSTOM_DEPLOYMENT", "SERVICE_ROLLBACK", "PROCESS_RESTART", "CUSTOM_ALERT"} {
		d := problemAt(fmt.Sprintf("e%d", i), 1200, "SERVICE-1")
		d.Kind, d.Properties = "event", map[string]string{"event_type": eventType}
		e.add("dt", d)
	}
	series, _ := e.series(-1)
	got := seriesByID(series)
	for kind, measures := range map[string]string{"deployment": signatures.KindDeployEvent, "change_event": signatures.KindProviderEvent, "event": signatures.KindProviderEvent} {
		if s := got["event/dt/SERVICE-1/"+kind]; s.Measures != measures {
			t.Errorf("%s measures %q: %+v", kind, s.Measures, series)
		}
	}
}
