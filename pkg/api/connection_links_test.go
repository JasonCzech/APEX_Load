package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func linkFixtureConnections(t *testing.T, store *storage.SQLiteStore) {
	t.Helper()
	project := storage.DefaultProjectID
	if err := store.CreateDynatraceConnection(&storage.DynatraceConnection{ID: "dt-links", ProjectID: project, Name: "Dynatrace", Enabled: true, EnvironmentURL: "https://abc123.live.dynatrace.com", EnvironmentTokenSecret: "token", ProblemsEnabled: true, PollIntervalSeconds: 60}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateELKConnection(&storage.ELKConnection{ID: "elk-links", ProjectID: project, Name: "Logs", Enabled: true, Endpoint: "https://es.example.test:9200", IndexPattern: "logs-*", TimestampField: "@timestamp", TraceIDField: "trace.id", AuthType: storage.ELKAuthAPIKey, APIKeySecretName: "elk-key"}); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionLinkSettingsRejectUnsafeTemplates(t *testing.T) {
	server, store := baselineTestServer(t)
	linkFixtureConnections(t, store)
	path := "/api/v1/projects/" + storage.DefaultProjectID + "/monitoring/connection-links/dynatrace/dt-links"
	for name, template := range map[string]string{
		"host mismatch":           "https://evil.example.com/trace/{trace_id}",
		"non-https scheme":        "http://abc123.live.dynatrace.com/trace/{trace_id}",
		"injected into the host":  "https://{trace_id}.live.dynatrace.com/",
		"unknown placeholder":     "https://abc123.live.dynatrace.com/{secret}",
		"credentials in the link": "https://user@abc123.live.dynatrace.com/{trace_id}",
	} {
		if reply := timeslotRequest(t, server, http.MethodPut, path, map[string]any{"revision": 0, "trace_template": template}); reply.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, reply.Code, reply.Body.String())
		}
	}
	// Kibana is not the search endpoint, so its host must be declared first.
	elkPath := "/api/v1/projects/" + storage.DefaultProjectID + "/monitoring/connection-links/elk/elk-links"
	if reply := timeslotRequest(t, server, http.MethodPut, elkPath, map[string]any{"revision": 0, "trace_template": "https://kibana.example.test/app/discover#/?q={trace_id}"}); reply.Code != http.StatusBadRequest {
		t.Fatalf("undeclared Kibana host: %d %s", reply.Code, reply.Body.String())
	}
	for name, uiURL := range map[string]string{
		"plain http":             "http://kibana.example.test",
		"brace breaks default":   "https://kibana.example.test/a}b",
		"placeholder in the URL": "https://kibana.example.test/{to_utc}",
		"default link too long":  "https://kibana.example.test/" + strings.Repeat("a", 1950),
	} {
		if reply := timeslotRequest(t, server, http.MethodPut, elkPath, map[string]any{"revision": 0, "ui_url": uiURL}); reply.Code != http.StatusBadRequest {
			t.Fatalf("%s UI URL: %d %s", name, reply.Code, reply.Body.String())
		}
	}
	// Dynatrace links stay on the connection's own environment and platform.
	if reply := timeslotRequest(t, server, http.MethodPut, path, map[string]any{"revision": 0, "ui_url": "https://evil.example.com", "trace_template": "https://evil.example.com/{trace_id}"}); reply.Code != http.StatusBadRequest {
		t.Fatalf("Dynatrace UI URL: %d %s", reply.Code, reply.Body.String())
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/projects/"+storage.DefaultProjectID+"/monitoring/connection-links/elk/missing", nil); reply.Code != http.StatusNotFound {
		t.Fatalf("missing connection: %d", reply.Code)
	}
}

// A refusal names the template at fault, and saved templates say when they no
// longer fit the connection.
func TestConnectionLinkSettingsNameTheTemplateAtFault(t *testing.T) {
	server, store := baselineTestServer(t)
	linkFixtureConnections(t, store)
	path := "/api/v1/projects/" + storage.DefaultProjectID + "/monitoring/connection-links/dynatrace/dt-links"
	for field, value := range map[string]string{"trace_template": "{trace_id}", "window_template": "{from_utc}", "entity_template": "{entity_id}"} {
		reply := timeslotRequest(t, server, http.MethodPut, path, map[string]any{"revision": 0, field: "https://evil.example.com/" + value})
		if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), field+": link must point at") {
			t.Errorf("%s: %d %s", field, reply.Code, reply.Body.String())
		}
	}
	if reply := timeslotRequest(t, server, http.MethodPut, path, map[string]any{"revision": 0, "entity_template": "https://abc123.live.dynatrace.com/{entity_id}"}); reply.Code != http.StatusOK || strings.Contains(reply.Body.String(), "problem") {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
	connection, err := store.GetDynatraceConnection("dt-links")
	if err != nil {
		t.Fatal(err)
	}
	connection.EnvironmentURL = "https://xyz789.live.dynatrace.com"
	if ok, err := store.UpdateDynatraceConnectionIfUnchanged(connection, connection.UpdatedAt); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if reply := timeslotRequest(t, server, http.MethodGet, path, nil); reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), `"problem":"entity_template: link must point at`) {
		t.Fatalf("%d %s", reply.Code, reply.Body.String())
	}
}

// failingJobsStore fails run monitor job listing on demand.
type failingJobsStore struct {
	SQLiteStore *storage.SQLiteStore
	fail        atomic.Bool
}

func (s *failingJobsStore) ListRunMonitorJobs(project, run string) ([]storage.RunMonitorJob, error) {
	if s.fail.Load() {
		return nil, errors.New("storage offline")
	}
	return s.SQLiteStore.ListRunMonitorJobs(project, run)
}

func TestExemplarAPIReturnsWorkingDeepLinks(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	wrapped := &failingJobsStore{SQLiteStore: store}
	server := NewServer(ServerConfig{Store: sqliteOverlay(wrapped)})
	// The run gets a live direct-mode monitor job; keep the poller off it.
	if server.providerMonitoringCancel != nil {
		server.providerMonitoringCancel()
	}
	linkFixtureConnections(t, store)
	record := exemplarArchiveFixture(t, server, store, "linked-run", nil)
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	admitArchiveForTest(t, record)
	if err := server.runner.persistExemplarArchive(context.Background(), record, manifest); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Dynatrace comes from the legacy capture, Elasticsearch from a
	// trace-lookup monitor source.
	server.runner.mu.Lock()
	server.runner.tests["linked-run"] = &ManagedTest{ID: "linked-run", ProjectID: storage.DefaultProjectID, Status: "COMPLETE",
		DynatraceCapture: &DynatraceCaptureConfig{ConnectionID: "dt-links"}}
	server.runner.mu.Unlock()
	source := storage.MonitorSource{ID: "elastic-links", ProjectID: storage.DefaultProjectID, Name: "Log buckets", Enabled: true, Pack: "elastic-query", ExecutorMode: "direct", ConnectionID: "elk-links", IntervalSeconds: 30, ElasticQuery: &storage.ElasticQuerySelection{ProjectID: storage.DefaultProjectID}}
	if _, err := store.SaveMonitorSource(source, 0); err != nil {
		t.Fatal(err)
	}
	run, err := store.GetTest("linked-run")
	if err != nil {
		t.Fatal(err)
	}
	run.MonitorBindings = &storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: source.ID}}}
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	if jobs, err := store.StartRunMonitors(storage.DefaultProjectID, "linked-run", "", exemplarFixtureStart, exemplarFixtureStart.Add(time.Hour)); err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}

	elkPath := "/api/v1/projects/" + storage.DefaultProjectID + "/monitoring/connection-links/elk/elk-links"
	saved := timeslotRequest(t, server, http.MethodPut, elkPath, map[string]any{"revision": 0, "ui_url": "https://kibana.example.test"})
	var links ConnectionLinksResponse
	if saved.Code != http.StatusOK || json.Unmarshal(saved.Body.Bytes(), &links) != nil || links.Revision != 1 || !strings.HasPrefix(links.TraceTemplate, "https://kibana.example.test/app/discover#/") {
		t.Fatalf("save Kibana UI: %d %s", saved.Code, saved.Body.String())
	}

	readPage := func(query string) ExemplarPage {
		t.Helper()
		reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/linked-run/archive/exemplars?"+query, nil)
		var page ExemplarPage
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &page) != nil {
			t.Fatalf("exemplars %s: %d %s", query, reply.Code, reply.Body.String())
		}
		return page
	}
	page := readPage("limit=5")
	if len(page.Exemplars) != 5 || page.Total <= 5 || page.Total != len(archivedTraceIDs(t, record, manifest)) {
		t.Fatalf("page of %d from %d", len(page.Exemplars), page.Total)
	}
	// Under sort=time (the archive's file order) the second page starts at
	// the sixth archived exemplar; the last page is short.
	next := readPage("limit=5&offset=5&sort=time")
	if next.Total != page.Total || len(next.Exemplars) != 5 || next.Exemplars[0].TraceID == page.Exemplars[0].TraceID || next.Exemplars[0].TraceID != archivedTraceIDs(t, record, manifest)[5] {
		t.Fatalf("second page %v", next.Exemplars)
	}
	if last := readPage(fmt.Sprintf("limit=5&offset=%d", page.Total-2)); len(last.Exemplars) != 2 {
		t.Fatalf("last page has %d", len(last.Exemplars))
	}
	for _, exemplar := range page.Exemplars {
		providers := map[string]*url.URL{}
		for _, link := range exemplar.Links {
			u, err := url.Parse(link.URL)
			if err != nil {
				t.Fatal(err)
			}
			providers[link.Provider] = u
		}
		dynatrace, kibana := providers["dynatrace"], providers["elasticsearch"]
		if dynatrace == nil || dynatrace.Host != "abc123.live.dynatrace.com" || dynatrace.Query().Get("traceId") != exemplar.TraceID {
			t.Fatalf("Dynatrace link %v for trace %s", dynatrace, exemplar.TraceID)
		}
		if kibana == nil || kibana.Host != "kibana.example.test" || !strings.Contains(kibana.Fragment, `query:'trace.id:"`+exemplar.TraceID+`"'`) || !strings.Contains(kibana.Fragment, "from:'"+exemplar.Timestamp.Add(-exemplarLinkWindow).UTC().Format("2006-01-02T15:04:05Z")+"'") {
			t.Fatalf("Kibana link %v for trace %s at %s", kibana, exemplar.TraceID, exemplar.Timestamp)
		}
	}
	// Filtering by group and transaction keeps paging consistent.
	if filtered := readPage("name=missing"); filtered.Total != 0 || len(filtered.Exemplars) != 0 {
		t.Fatalf("filtered: %+v", filtered)
	}
	if grouped := readPage("group=shop&name=GET%20/cart&limit=1"); grouped.Total != page.Total || len(grouped.Exemplars) != 1 {
		t.Fatalf("group filter: %d of %d", len(grouped.Exemplars), grouped.Total)
	}
	if other := readPage("group=admin&name=GET%20/cart"); other.Total != 0 || other.LinksUnavailable {
		t.Fatalf("another group: %+v", other)
	}
	// Population and a time window narrow the same scan, so total still
	// counts every match.
	archived := archivedExemplars(t, record, manifest)
	at := archived[len(archived)/2].Timestamp.UTC()
	inWindow, ofPopulation := 0, 0
	for _, exemplar := range archived {
		if !exemplar.Timestamp.Before(at) && !exemplar.Timestamp.After(at.Add(10*time.Second)) {
			inWindow++
		}
		if exemplar.Population == archived[0].Population {
			ofPopulation++
		}
	}
	windowed := readPage("from=" + url.QueryEscape(at.Format(time.RFC3339Nano)) + "&to=" + url.QueryEscape(at.Add(10*time.Second).Format(time.RFC3339Nano)))
	if windowed.Total != inWindow || inWindow == 0 || inWindow == len(archived) {
		t.Fatalf("window: %d of %d, want %d", windowed.Total, len(archived), inWindow)
	}
	for _, exemplar := range windowed.Exemplars {
		if exemplar.Timestamp.Before(at) || exemplar.Timestamp.After(at.Add(10*time.Second)) {
			t.Fatalf("exemplar at %s outside the window", exemplar.Timestamp)
		}
	}
	if populated := readPage("population=" + url.QueryEscape(archived[0].Population)); populated.Total != ofPopulation {
		t.Fatalf("population: %d, want %d", populated.Total, ofPopulation)
	}
	if none := readPage("population=no-such-population"); none.Total != 0 {
		t.Fatalf("unknown population: %+v", none)
	}
	if bad := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/linked-run/archive/exemplars?from=yesterday", nil); bad.Code != http.StatusBadRequest {
		t.Fatalf("bad from: %d %s", bad.Code, bad.Body.String())
	}
	// Unreadable link settings leave the exemplars readable, unlinked.
	wrapped.fail.Store(true)
	if degraded := readPage("limit=5"); !degraded.LinksUnavailable || len(degraded.Exemplars) != 5 || degraded.Total != page.Total || len(degraded.Exemplars[0].Links) != 0 {
		t.Fatalf("degraded page: %+v", degraded)
	}
}

// exemplarRouteServer archives the exemplar fixture (slow requests between
// 120 s and 240 s) and returns a reader for the exemplar route.
func exemplarRouteServer(t *testing.T, mutate func(i int, tx *TransactionEvent)) ([]ArchiveExemplar, func(query string) (int, ExemplarPage)) {
	t.Helper()
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "ranked-run", mutate)
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	admitArchiveForTest(t, record)
	if err := server.runner.persistExemplarArchive(context.Background(), record, manifest); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.tests["ranked-run"] = &ManagedTest{ID: "ranked-run", ProjectID: storage.DefaultProjectID, Status: "COMPLETE"}
	server.runner.mu.Unlock()
	return archivedExemplars(t, record, manifest), func(query string) (int, ExemplarPage) {
		t.Helper()
		reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/ranked-run/archive/exemplars?"+query, nil)
		var page ExemplarPage
		if reply.Code == http.StatusOK && json.Unmarshal(reply.Body.Bytes(), &page) != nil {
			t.Fatalf("exemplars %s: %s", query, reply.Body.String())
		}
		return reply.Code, page
	}
}

func TestExemplarsSortByDurationAcrossRun(t *testing.T) {
	archived, read := exemplarRouteServer(t, nil)
	slowStart, slowEnd := exemplarFixtureStart.Add(120*time.Second), exemplarFixtureStart.Add(240*time.Second)
	// The file starts with the run's first intervals, all fast.
	if archived[0].Timestamp.After(slowStart) || archived[0].DurationMs >= 2000 {
		t.Fatalf("fixture file order starts at %s (%v ms)", archived[0].Timestamp, archived[0].DurationMs)
	}
	code, page := read("limit=10")
	if code != http.StatusOK || page.Sort != exemplarSortDuration || page.Total != len(archived) || len(page.Exemplars) != 10 {
		t.Fatalf("default page: %d sort=%q %d of %d", code, page.Sort, len(page.Exemplars), page.Total)
	}
	// Slowest first across the whole run, not the first intervals.
	maxDuration := 0.0
	for _, exemplar := range archived {
		maxDuration = math.Max(maxDuration, exemplar.DurationMs)
	}
	if page.Exemplars[0].DurationMs != maxDuration {
		t.Fatalf("first exemplar %v ms, want the run's slowest %v ms", page.Exemplars[0].DurationMs, maxDuration)
	}
	for i, exemplar := range page.Exemplars {
		if exemplar.Timestamp.Before(slowStart) || !exemplar.Timestamp.Before(slowEnd) {
			t.Fatalf("exemplar %d at %s is outside the slow stretch", i, exemplar.Timestamp)
		}
		if i > 0 && exemplar.DurationMs > page.Exemplars[i-1].DurationMs {
			t.Fatalf("exemplar %d (%v ms) is slower than the one before (%v ms)", i, exemplar.DurationMs, page.Exemplars[i-1].DurationMs)
		}
	}
	// Pages of the ranked order neither overlap nor skip: together they are
	// every archived exemplar once.
	seen := map[string]bool{}
	previous := math.Inf(1)
	for offset := 0; offset < len(archived); offset += 7 {
		_, next := read(fmt.Sprintf("limit=7&offset=%d", offset))
		if next.Total != len(archived) {
			t.Fatalf("offset %d total %d", offset, next.Total)
		}
		for _, exemplar := range next.Exemplars {
			key := exemplar.TraceID + "|" + exemplar.Reason
			if seen[key] || exemplar.DurationMs > previous {
				t.Fatalf("offset %d: %s repeated or out of order", offset, key)
			}
			seen[key], previous = true, exemplar.DurationMs
		}
	}
	if len(seen) != len(archived) {
		t.Fatalf("pages returned %d of %d exemplars", len(seen), len(archived))
	}
	// Page 1 followed by page 2 is the same as one page of both.
	_, first := read("limit=6")
	_, second := read("limit=6&offset=6")
	_, both := read("limit=12")
	joined := append(append([]LinkedExemplar{}, first.Exemplars...), second.Exemplars...)
	if len(joined) != 12 || len(both.Exemplars) != 12 {
		t.Fatalf("pages of %d and %d", len(joined), len(both.Exemplars))
	}
	for i := range joined {
		if joined[i].TraceID != both.Exemplars[i].TraceID || joined[i].Reason != both.Exemplars[i].Reason {
			t.Fatalf("position %d: paged %s, single page %s", i, joined[i].TraceID, both.Exemplars[i].TraceID)
		}
	}
	if code, _ := read("sort=slowest"); code != http.StatusBadRequest {
		t.Fatalf("unknown sort: %d", code)
	}
}

func TestExemplarsDefaultSortBreaksTiesByFileOrder(t *testing.T) {
	// Thirty transactions each have one request, all equally slow at the
	// same instant: only the file line orders them.
	archived, read := exemplarRouteServer(t, func(i int, tx *TransactionEvent) {
		if i < 30 {
			tx.Timestamp = exemplarFixtureStart.Add(5500 * time.Millisecond)
			tx.DurationMs = 5000
			tx.ActionName = fmt.Sprintf("GET /tie/%02d", 29-i)
		}
	})
	var ties []ArchiveExemplar
	for _, exemplar := range archived {
		if exemplar.DurationMs == 5000 {
			ties = append(ties, exemplar)
		}
	}
	if len(ties) != 30 {
		t.Fatalf("fixture archived %d tied exemplars", len(ties))
	}
	var paged []LinkedExemplar
	for offset := 0; offset < 30; offset += 4 {
		_, page := read(fmt.Sprintf("limit=4&offset=%d", offset))
		paged = append(paged, page.Exemplars...)
	}
	for i, tie := range ties {
		if paged[i].TraceID != tie.TraceID {
			t.Fatalf("tie %d = %s (%s), want file order %s (%s)", i, paged[i].TraceID, paged[i].Name, tie.TraceID, tie.Name)
		}
	}
}

func TestExemplarsSortTimeKeepsFileOrder(t *testing.T) {
	archived, read := exemplarRouteServer(t, nil)
	_, page := read("sort=time&limit=12&offset=3")
	if page.Sort != exemplarSortTime || page.Total != len(archived) || len(page.Exemplars) != 12 {
		t.Fatalf("time page: sort=%q %d of %d", page.Sort, len(page.Exemplars), page.Total)
	}
	for i, exemplar := range page.Exemplars {
		if exemplar.TraceID != archived[3+i].TraceID || exemplar.Reason != archived[3+i].Reason {
			t.Fatalf("exemplar %d = %s, want file order %s", i, exemplar.TraceID, archived[3+i].TraceID)
		}
	}
}

func TestExemplarsDefaultSortPutsErrorsFirst(t *testing.T) {
	// One fast failure late in the run, after the slow stretch.
	archived, read := exemplarRouteServer(t, func(i int, tx *TransactionEvent) {
		if i == 300 {
			tx.Success, tx.StatusCode, tx.ErrorMessage = false, 500, "internal server error"
		}
	})
	errorCount := 0
	for _, exemplar := range archived {
		if exemplar.Reason == exemplarReasonError {
			errorCount++
		}
	}
	if errorCount != 1 {
		t.Fatalf("fixture archived %d errors", errorCount)
	}
	_, page := read("limit=3")
	if len(page.Exemplars) != 3 || page.Exemplars[0].Reason != exemplarReasonError || page.Exemplars[0].Success || page.Exemplars[1].DurationMs < 2000 {
		t.Fatalf("errors-first page: %+v", page.Exemplars)
	}
	// Under sort=time the error keeps its place late in the file.
	_, timed := read("sort=time&limit=3")
	if timed.Exemplars[0].Reason == exemplarReasonError {
		t.Fatalf("sort=time moved the error first")
	}
}

func TestExemplarsReasonFilter(t *testing.T) {
	archived, read := exemplarRouteServer(t, func(i int, tx *TransactionEvent) {
		if i%45 == 0 {
			tx.Success, tx.StatusCode, tx.ErrorMessage = false, 503, "unavailable"
		}
	})
	byReason := map[string]int{}
	for _, exemplar := range archived {
		byReason[exemplar.Reason]++
	}
	if byReason[exemplarReasonError] == 0 || byReason[exemplarReasonSlowest] == 0 {
		t.Fatalf("fixture reasons %v", byReason)
	}
	for _, reason := range []string{exemplarReasonError, exemplarReasonSlowest} {
		for _, order := range []string{exemplarSortDuration, exemplarSortTime} {
			code, page := read("reason=" + reason + "&sort=" + order + "&limit=1000")
			// total is the count for the applied filters: "50 of N".
			if code != http.StatusOK || page.Total != byReason[reason] || len(page.Exemplars) != byReason[reason] {
				t.Fatalf("reason=%s sort=%s: %d, %d of %d, want %d", reason, order, code, len(page.Exemplars), page.Total, byReason[reason])
			}
			for _, exemplar := range page.Exemplars {
				if exemplar.Reason != reason {
					t.Fatalf("reason=%s returned %s", reason, exemplar.Reason)
				}
			}
		}
	}
	// Combined with a time window, total counts only both filters' matches.
	from, to := exemplarFixtureStart.Add(120*time.Second), exemplarFixtureStart.Add(240*time.Second)
	want := 0
	for _, exemplar := range archived {
		if exemplar.Reason == exemplarReasonSlowest && !exemplar.Timestamp.Before(from) && !exemplar.Timestamp.After(to) {
			want++
		}
	}
	if _, page := read("reason=slowest_success&limit=5&from=" + url.QueryEscape(from.Format(time.RFC3339Nano)) + "&to=" + url.QueryEscape(to.Format(time.RFC3339Nano))); page.Total != want || len(page.Exemplars) != 5 {
		t.Fatalf("reason and window: %d of %d, want total %d", len(page.Exemplars), page.Total, want)
	}
	if code, _ := read("reason=fastest"); code != http.StatusBadRequest {
		t.Fatalf("unknown reason: %d", code)
	}
}

// archivedTraceIDs reads the archived exemplars' trace IDs in file order.
func archivedTraceIDs(t *testing.T, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) []string {
	t.Helper()
	var ids []string
	for _, exemplar := range archivedExemplars(t, record, manifest) {
		ids = append(ids, exemplar.TraceID)
	}
	return ids
}

// archivedExemplars reads the archived exemplars in file order.
func archivedExemplars(t *testing.T, record *storage.RunArchiveRecord, manifest *RunArchiveManifest) []ArchiveExemplar {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(record.ArchivePath, manifest.ExemplarsFile))
	if err != nil {
		t.Fatal(err)
	}
	var out []ArchiveExemplar
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var exemplar ArchiveExemplar
		if err := json.Unmarshal([]byte(line), &exemplar); err != nil {
			t.Fatal(err)
		}
		out = append(out, exemplar)
	}
	return out
}
