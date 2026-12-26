package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

const rcaEnrichPath = "/api/v1/tests/rca-run/archive/root-cause"

// enrichmentServer is the checkout run, whose payment slows at 200 s,
// monitored by a direct Dynatrace source that tenant answers for.
func enrichmentServer(t *testing.T, tenant http.RoundTripper) (*Server, *storage.SQLiteStore, storage.RunMonitorJob) {
	t.Helper()
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	server, store := baselineTestServer(t)
	record := checkoutArchiveFixture(t, server, store, "rca-run", checkoutSteps(900))
	c := &storage.DynatraceConnection{ID: "dt-enrich", ProjectID: storage.DefaultProjectID, Name: "Shop", Enabled: true, CollectionMode: "direct", EnvironmentURL: "https://shop.live.dynatrace.com", EnvironmentTokenSecret: "environment-token-ref", RequestsPerMinute: 60, MetricsEnabled: true, ProblemsEnabled: true, EventsEnabled: true, TopologyMode: "classic"}
	if err := store.CreateDynatraceConnection(c); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.UpdateDynatraceConnectionHealthIfRevision(c.ID, c.ProjectID, c.Revision, "connected", "", dynatrace.Capabilities{Metrics: true, Problems: true, Events: true, ClassicTopology: true}, time.Now().UTC()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	source := storage.MonitorSource{ID: "dt", ProjectID: c.ProjectID, Name: "Shop", Enabled: true, Pack: "dynatrace", ExecutorMode: "direct", ConnectionID: c.ID, IntervalSeconds: 60,
		Dynatrace: &dynatrace.Selection{ProjectID: c.ProjectID, Problems: true, Events: true, TopologyMode: "classic"}}
	if _, err := store.SaveMonitorSource(source, 0); err != nil {
		t.Fatal(err)
	}
	run, err := store.GetTest("rca-run")
	if err != nil {
		t.Fatal(err)
	}
	run.MonitorBindings = &storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: source.ID}}}
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.StartRunMonitors(c.ProjectID, "rca-run", "", exemplarFixtureStart, exemplarFixtureStart.Add(time.Hour))
	if err != nil || len(jobs) != 1 || jobs[0].DynatraceSnapshot == nil {
		t.Fatal(jobs, err)
	}
	writeArchiveSidecar(t, record, "monitor_diagnostics.v1.jsonl", []RunMonitorDiagnostic{}, func(m *RunArchiveManifest) {
		m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "dt", Dynatrace: &dynatrace.Selection{}}}
	})
	server.runner.projectSecretStore = &devSecretStore{value: "fixture-token"}
	server.dynatraceClient = func(cfg dynatrace.Config, credentials dynatrace.Credentials) (*dynatrace.Client, error) {
		return dynatrace.NewClientWithHTTPClient(cfg, credentials, &http.Client{Transport: tenant})
	}
	return server, store, jobs[0]
}

func dynatraceReply(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// shopTenant recorded a problem on the payment service as it slowed, and one
// at another time.
func shopTenant(calls *atomic.Int64) dynatraceRoundTripFunc {
	problem := func(id, title, entity string, seconds int) string {
		return fmt.Sprintf(`{"problemId":%q,"displayId":"P-1","title":%q,"severityLevel":"PERFORMANCE","status":"OPEN","affectedEntities":[{"entityId":{"id":%q,"type":"SERVICE"},"name":"payments"}],"startTime":%d,"endTime":-1}`,
			id, title, entity, exemplarFixtureStart.Add(time.Duration(seconds)*time.Second).UnixMilli())
	}
	return func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch r.URL.Path {
		case "/api/v2/problems":
			return dynatraceReply(200, `{"problems":[`+problem("p-1", "Response time degradation password=hunter2", "SERVICE-0000000000000001", 199)+`]}`)
		case "/api/v2/events":
			return dynatraceReply(200, `{"events":[]}`)
		case "/api/v2/entities":
			return dynatraceReply(200, `{"entities":[{"entityId":"SERVICE-0000000000000001","type":"SERVICE","displayName":"payments"}]}`)
		}
		return dynatraceReply(404, `{}`)
	}
}

func runRCA(t *testing.T, server *Server) bool {
	t.Helper()
	ran, err := server.runNextRCAAnalysis(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return ran
}

func latestRCA(t *testing.T, store *storage.SQLiteStore) (*storage.RCAAnalysis, rcaAnalysisPayload) {
	t.Helper()
	analysis, err := store.LatestCompletedRCAAnalysis(storage.DefaultProjectID, "rca-run")
	if err != nil || analysis == nil {
		t.Fatal(analysis, err)
	}
	return analysis, rcaAnalysisPayloadOf(analysis)
}

// The providers are asked after the first analysis, whose result stays as it
// was, and what they say makes one more analysis and no other.
func TestRCAEnrichmentAddsWhatProvidersRecorded(t *testing.T) {
	var calls atomic.Int64
	server, store, _ := enrichmentServer(t, shopTenant(&calls))
	post := func(body map[string]any) RCAAnalysisResponse {
		return decodeRCAResponse(t, timeslotRequest(t, server, http.MethodPost, rcaEnrichPath+"/analyses", body).Body.Bytes())
	}
	first := post(map[string]any{"enrich": true})
	if !runRCA(t, server) || calls.Load() != 0 {
		t.Fatalf("%d requests during the first analysis", calls.Load())
	}
	before := timeslotRequest(t, server, http.MethodGet, rcaEnrichPath+"/analyses/"+first.AnalysisID, nil).Body.String()
	if a := decodeRCAResponse(t, []byte(before)).Assessment; a == nil || rcaCoverageRow(a, "enrichment") != nil {
		t.Fatalf("%s", before)
	}
	if !runRCA(t, server) || runRCA(t, server) {
		t.Fatal("one enriched analysis, and no more")
	}
	if after := timeslotRequest(t, server, http.MethodGet, rcaEnrichPath+"/analyses/"+first.AnalysisID, nil).Body.String(); after != before {
		t.Fatalf("the first analysis changed\n%s\n%s", before, after)
	}
	enriched, payload := latestRCA(t, store)
	if enriched.ID == first.AnalysisID || payload.Inputs.Enrichment == "" || payload.Enrichment.Of != first.AnalysisID || payload.Inputs.EvidenceRevision == first.Inputs.EvidenceRevision {
		t.Fatalf("%+v", payload.Inputs)
	}
	row := rcaCoverageRow(payload.Assessment, "enrichment")
	if row == nil || row.Status != rca.CoverageComplete || calls.Load() == 0 || calls.Load() > rcaEnrichmentMaxCalls || rcaLimitation(payload.Assessment, limitationEnrichmentPartial) || rcaLimitation(payload.Assessment, limitationEnrichmentUnavailable) {
		t.Fatalf("%d calls, %+v, %+v", calls.Load(), row, payload.Assessment.Limitations)
	}
	found := false
	for _, a := range payload.Assessment.Anomalies {
		found = found || a.Series == "event/dt/SERVICE-0000000000000001/problem"
	}
	if body := string(enriched.Payload); !found || strings.Contains(body, "hunter2") {
		t.Fatalf("problem found: %v\n%+v", found, payload.Assessment.Anomalies)
	}
	// The same question again is answered by it, and asks nobody.
	asked := calls.Load()
	if again := post(map[string]any{}); again.AnalysisID != enriched.ID || runRCA(t, server) || calls.Load() != asked {
		t.Fatalf("%s, not %s; %d requests", again.AnalysisID, enriched.ID, calls.Load())
	}
	// The bundle says what was asked, without the records.
	var bundle RCABundle
	if err := json.Unmarshal(timeslotRequest(t, server, http.MethodGet, rcaEnrichPath+"/analyses/"+enriched.ID+"/bundle", nil).Body.Bytes(), &bundle); err != nil || bundle.Evidence == nil ||
		!strings.Contains(string(*bundle.Evidence), rcaEnrichmentSchema) || strings.Contains(string(*bundle.Evidence), `"diagnostics"`) {
		t.Fatalf("%v %+v", err, bundle.Evidence)
	}
}

func rcaCoverageRow(a *rca.Assessment, evidence string) *rca.Coverage {
	for i := range a.Coverage {
		if a.Coverage[i].Evidence == evidence {
			return &a.Coverage[i]
		}
	}
	return nil
}

// A provider that does not answer leaves the conclusions as they were, and is
// said to have been asked.
func TestRCAEnrichmentProviderFailure(t *testing.T) {
	server, store, _ := enrichmentServer(t, dynatraceRoundTripFunc(func(*http.Request) (*http.Response, error) { return dynatraceReply(503, `{}`) }))
	t.Setenv("APEXLOAD_RCA_AUTO_ENRICH_PROJECTS", storage.DefaultProjectID)
	first := completedRCAAssessment(t, server, "rca-run", map[string]any{})
	if !runRCA(t, server) || runRCA(t, server) {
		t.Fatal("one enriched analysis, and no more")
	}
	analysis, payload := latestRCA(t, store)
	if analysis.ID == first.AnalysisID || !rcaLimitation(payload.Assessment, limitationEnrichmentUnavailable) || payload.Assessment.Outcome != first.Outcome || len(payload.Assessment.Hypotheses) != len(first.Hypotheses) ||
		!server.enrichmentToldNothingNew(store, analysis, payload) {
		t.Fatalf("%+v", payload.Assessment)
	}
}

// A source that answered part of the first question is asked about the other
// windows.
func TestRCAEnrichmentKeepsAskingASourceThatAnsweredInPart(t *testing.T) {
	var calls, problems atomic.Int64
	shop := shopTenant(&calls)
	server, _, job := enrichmentServer(t, dynatraceRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v2/entities":
			return dynatraceReply(403, `{}`)
		case "/api/v2/problems":
			problems.Add(1)
		}
		return shop(r)
	}))
	plan := rcaEnrichmentPlan{Of: "first", Windows: []rcaEnrichmentWindow{{From: eventAt(60), To: eventAt(300)}, {From: eventAt(400), To: eventAt(500)}}}
	got := server.pullRCAEnrichment(context.Background(), "second", plan, []storage.RunMonitorJob{job})
	if got.Sources[0].State != enrichmentPartial || got.Sources[0].Reason == "" || problems.Load() != 2 || len(got.Diagnostics) != 1 {
		t.Fatalf("%d %+v", problems.Load(), got)
	}
}

// What the providers answered is known again once it was stored, whatever it
// holds.
func TestRCAEnrichmentDigestSurvivesStorage(t *testing.T) {
	long := strings.Repeat("a", 1023) + "遅い"
	if cut := scrubTextBounded(long, 1024); cut != long[:1023] {
		t.Errorf("cut within a character: %q", cut[1020:])
	}
	kept := &rcaEnrichment{Schema: rcaEnrichmentSchema, Diagnostics: []RunMonitorDiagnostic{{SourceID: "dt", Diagnostic: monitorprovider.Diagnostic{ID: "p", Summary: long[:1024]}}}}
	body, err := json.Marshal(kept)
	var read rcaEnrichment
	if err != nil || json.Unmarshal(body, &read) != nil || read.digest() != kept.digest() {
		t.Fatalf("%v: %s, not %s", err, read.digest(), kept.digest())
	}
}

// Without the project's gate or a request for it, nobody is asked; nor is a
// source whose connection changed after the run.
func TestRCAEnrichmentIsOnlyWhereAllowed(t *testing.T) {
	var calls atomic.Int64
	server, store, job := enrichmentServer(t, shopTenant(&calls))
	completedRCAAssessment(t, server, "rca-run", map[string]any{})
	if runRCA(t, server) || calls.Load() != 0 {
		t.Fatal("enriched without being asked to")
	}
	c, err := store.GetDynatraceConnection("dt-enrich")
	if err != nil {
		t.Fatal(err)
	}
	c.Enabled = false
	if ok, err := store.UpdateDynatraceConnectionIfRevision(c, c.Revision); err != nil || !ok {
		t.Fatal(ok, err)
	}
	plan := rcaEnrichmentPlan{Of: "first", Windows: []rcaEnrichmentWindow{{From: eventAt(60), To: eventAt(300)}}}
	collector := job
	collector.Source.ID, collector.Source.ExecutorMode = "remote", "collector"
	got := server.pullRCAEnrichment(context.Background(), "second", plan, []storage.RunMonitorJob{job, collector})
	if len(got.Sources) != 2 || got.Sources[0].State != enrichmentUnavailable || got.Sources[1].State != enrichmentUnavailable || got.Calls != 0 || calls.Load() != 0 {
		t.Fatalf("%+v", got)
	}
	if l := got.limitations(); len(l) != 1 || l[0].Code != limitationEnrichmentUnavailable || got.coverage().Status != rca.CoverageMissing {
		t.Fatalf("%+v", l)
	}
}

// Requests, time and what is kept are bounded, whatever the provider answers.
func TestRCAEnrichmentBounds(t *testing.T) {
	var calls atomic.Int64
	endless := dynatraceRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		var problems []string
		for i := range 100 {
			problems = append(problems, fmt.Sprintf(`{"problemId":"p-%d-%d","title":"slow","status":"OPEN","startTime":%d,"endTime":-1}`, n, i, exemplarFixtureStart.UnixMilli()))
		}
		return dynatraceReply(200, fmt.Sprintf(`{"nextPageKey":"page-%d","problems":[%s],"events":[],"entities":[]}`, n, strings.Join(problems, ",")))
	})
	server, _, job := enrichmentServer(t, endless)
	plan := rcaEnrichmentPlan{Of: "first"}
	for i := range 9 {
		plan.Windows = append(plan.Windows, rcaEnrichmentWindow{From: eventAt(float64(i * 300)), To: eventAt(float64(i*300 + 60))})
	}
	got := server.pullRCAEnrichment(context.Background(), "second", plan, []storage.RunMonitorJob{job})
	if calls.Load() != rcaEnrichmentMaxCalls || got.Calls != rcaEnrichmentMaxCalls || got.Stopped != "requests" || len(got.Windows) != rcaEnrichmentMaxWindows || len(got.Diagnostics) != rcaEnrichmentMaxDiagnostics {
		t.Fatalf("%d requests, stopped by %q, %d windows, %d diagnostics", calls.Load(), got.Stopped, len(got.Windows), len(got.Diagnostics))
	}
	if l := got.limitations(); len(l) != 1 || l[0].Code != limitationEnrichmentPartial {
		t.Fatalf("%+v", l)
	}

	limit := rcaEnrichmentMaxTime
	t.Cleanup(func() { rcaEnrichmentMaxTime = limit })
	rcaEnrichmentMaxTime = 50 * time.Millisecond
	server.dynatraceClient = func(cfg dynatrace.Config, credentials dynatrace.Credentials) (*dynatrace.Client, error) {
		return dynatrace.NewClientWithHTTPClient(cfg, credentials, &http.Client{Transport: dynatraceRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, errors.New("gave up")
		})})
	}
	began := time.Now()
	if got = server.pullRCAEnrichment(context.Background(), "second", plan, []storage.RunMonitorJob{job}); got.Stopped != "time" || got.Calls != 1 || time.Since(began) > 10*time.Second {
		t.Fatalf("%+v after %s", got, time.Since(began))
	}
}

// The events from before the windows only say which are usual, so however large they
// are they leave half of the room to those of the windows still to be asked about.
func TestRCAEnrichmentKeepsRoomForTheWindows(t *testing.T) {
	out := &rcaEnrichment{Windows: []rcaEnrichmentWindow{{From: eventAt(1000), To: eventAt(1060)}}}
	large := func(id string, at float64) monitorprovider.Diagnostic {
		return monitorprovider.Diagnostic{ID: id, Kind: "event", TimestampUTC: eventAt(at), Summary: strings.Repeat("x", 10<<10)}
	}
	var before, within []monitorprovider.Diagnostic
	for i := range 200 {
		before = append(before, large(fmt.Sprintf("before-%d", i), 500))
	}
	for i := range 45 {
		within = append(within, large(fmt.Sprintf("within-%d", i), 1030))
	}
	room := &enrichmentRoom{seen: map[string]bool{}}
	if !room.keep(out, "tenant", providerAnswer{Diagnostics: before}) || len(out.Diagnostics) < 40 {
		t.Fatalf("%d of the earlier events", len(out.Diagnostics))
	}
	earlier := len(out.Diagnostics)
	if room.keep(out, "tenant", providerAnswer{Diagnostics: within}) || len(out.Diagnostics) != earlier+len(within) {
		t.Fatalf("%d of the window's %d events, after %d earlier ones", len(out.Diagnostics)-earlier, len(within), earlier)
	}
}

func TestRCAEnrichmentWindows(t *testing.T) {
	anomaly := func(id, role string, from, to, z float64) rca.Anomaly {
		return rca.Anomaly{ID: id, Role: role, Onset: eventAt(from), End: eventAt(to), PeakZ: z}
	}
	a := &rca.Assessment{Hypotheses: []rca.Hypothesis{{Symptoms: []string{"led"}}}, Anomalies: []rca.Anomaly{
		anomaly("cause", rca.RoleCause, 9000, 9060, 90), anomaly("other", rca.RoleSymptom, 5000, 5060, -40), anomaly("led", rca.RoleSymptom, 1000, 1060, 4),
		// These two are apart until one between them joins them.
		anomaly("late", rca.RoleSymptom, 5700, 5760, 30), anomaly("between", rca.RoleSymptom, 5100, 5660, 20),
	}}
	got := enrichmentWindows(a)
	want := []rcaEnrichmentWindow{{eventAt(1000 - 120), eventAt(1060 + 120)}, {eventAt(5000 - 120), eventAt(5760 + 120)}, {eventAt(9000 - 120), eventAt(9060 + 120)}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v", got)
	}
	for i := range 20 {
		a.Anomalies = append(a.Anomalies, anomaly(fmt.Sprint(i), rca.RoleSymptom, float64(20000+1000*i), float64(20060+1000*i), 100))
	}
	if got = enrichmentWindows(a); len(got) != rcaEnrichmentMaxWindows || !got[0].From.Equal(want[0].From) {
		t.Fatalf("%v", got)
	}

	// A batch job's bursts are larger than the new change, and still last.
	a.Anomalies = []rca.Anomaly{anomaly("led", rca.RoleSymptom, 1000, 1060, 4), anomaly("cpu", rca.RoleCause, 9000, 9060, 12)}
	for i := range 6 {
		burst := anomaly(fmt.Sprint("batch", i), rca.RoleCause, float64(20000+2400*i), float64(20060+2400*i), 200)
		burst.Recurring = true
		a.Anomalies = append(a.Anomalies, burst)
	}
	// What chance explains is not asked about at all.
	chance := anomaly("chance", rca.RoleSymptom, 40000, 40060, 300)
	chance.FDRRejected = true
	if got := enrichmentWindows(&rca.Assessment{Anomalies: []rca.Anomaly{chance}}); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	a.Anomalies = append(a.Anomalies, chance)
	got = enrichmentWindows(a)
	if len(got) != rcaEnrichmentMaxWindows || !got[0].From.Equal(eventAt(1000-120)) || !got[1].From.Equal(eventAt(9000-120)) {
		t.Fatalf("%v", got)
	}
}
