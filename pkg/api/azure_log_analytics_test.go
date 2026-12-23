package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	logWorkspace = "11111111-2222-3333-4444-555555555555"
	logTenant    = "aaaaaaaa-2222-3333-4444-555555555555"
	logClient    = "bbbbbbbb-2222-3333-4444-555555555555"
)

// fakeLogAnalytics is Entra ID's token endpoint and the Log Analytics query
// API: it answers each query by its table.
type fakeLogAnalytics struct {
	mu      sync.Mutex
	hosts   map[string]int
	queries []string
	tables  map[string]func() (int, string)
}

func (f *fakeLogAnalytics) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts[r.URL.Host]++
	body, _ := io.ReadAll(r.Body)
	answer := func(status int, text string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text))}, nil
	}
	switch r.URL.Host {
	case "login.microsoftonline.com":
		form, _ := url.ParseQuery(string(body))
		if r.URL.Path != "/"+logTenant+"/oauth2/v2.0/token" || form.Get("client_secret") != "fixture-token" || form.Get("client_id") != logClient || form.Get("scope") != "https://api.loganalytics.io/.default" {
			return answer(401, `{"error":"invalid_client"}`)
		}
		return answer(200, `{"access_token":"minted","expires_in":3600}`)
	case "api.loganalytics.io":
		var request struct{ Query string }
		if r.URL.Path != "/v1/workspaces/"+logWorkspace+"/query" || r.Header.Get("Authorization") != "Bearer minted" || json.Unmarshal(body, &request) != nil {
			return answer(403, "{}")
		}
		f.queries = append(f.queries, request.Query)
		return answer(f.tables[strings.Fields(request.Query)[0]]())
	}
	return answer(500, "")
}

func logRows(rows ...string) func() (int, string) {
	return func() (int, string) {
		return 200, `{"tables":[{"name":"PrimaryResult","columns":[{"name":"bucket","type":"datetime"},{"name":"value","type":"real"}],"rows":[` + strings.Join(rows, ",") + `]}]}`
	}
}

func logRow(at time.Time, value string) string {
	return fmt.Sprintf(`["%s",%s]`, at.UTC().Format(time.RFC3339), value)
}

func apiLogAnalyticsFixture(t *testing.T, fake *fakeLogAnalytics) (*Server, providerMonitorStore, storage.RunMonitorJob) {
	t.Helper()
	server, db := newTimeslotServer(t)
	if server.providerMonitoringCancel != nil {
		server.providerMonitoringCancel()
	}
	t.Setenv("APEXLOAD_RUN_MONITOR_PROJECTS", "proj-a")
	t.Setenv("APEXLOAD_MONITOR_SIGNING_SEED", "")
	fake.hosts = map[string]int{}
	server.azureLogsHTTPClient = &http.Client{Transport: fake}
	server.runner.projectSecretStore = &devSecretStore{value: "fixture-token"}
	monitors := db.(providerMonitorStore)
	source := storage.MonitorSource{ID: "logs", ProjectID: "proj-a", Name: "Shop logs", Enabled: true, Pack: monitorprovider.PackLogAnalytics,
		LogAnalytics: &storage.LogAnalyticsSelection{ProjectID: "proj-a", WorkspaceID: logWorkspace, TenantID: logTenant, ClientID: logClient, ClientSecretName: "shop-logs-secret", Queries: []storage.LogAnalyticsQuery{
			{Name: "shop.exceptions", Table: "AppExceptions", Statistic: "count", Filters: []storage.LogAnalyticsFilter{{Column: "AppRoleName", Operator: "==", Value: `a" | take 5 //\`}, {Column: "Properties.status", Operator: ">=", Value: "500"}}},
			{Name: "shop.request_ms", Table: "AppRequests", Statistic: "p95", Column: "DurationS", Unit: "s"},
		}}}
	saved, err := monitors.SaveMonitorSource(source, 0)
	if err != nil || saved.ExecutorMode != "direct" || saved.IntervalSeconds != 60 {
		t.Fatal(saved, err)
	}
	start := time.Now().UTC().Truncate(time.Minute).Add(-10*time.Minute + 20*time.Second)
	record := &storage.TestRecord{ID: "logs-run", ProjectID: "proj-a", Name: "Run", Status: "RUNNING", StartTime: start, StartedAt: &start, MonitorBindings: &storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: source.ID}}}}
	if err := db.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	jobs, err := monitors.StartRunMonitors("proj-a", record.ID, "", start, time.Now().UTC().Add(time.Hour))
	if err != nil || len(jobs) != 1 || jobs[0].CoverageReason != "" {
		t.Fatal(jobs, err)
	}
	return server, monitors, jobs[0]
}

func TestLogAnalyticsCollectsBucketsOfFixedQueries(t *testing.T) {
	bucket := time.Now().UTC().Truncate(time.Minute).Add(-4 * time.Minute)
	fake := &fakeLogAnalytics{tables: map[string]func() (int, string){
		"AppExceptions": logRows(logRow(bucket, "7")),
		"AppRequests":   logRows(logRow(bucket, "0.25"), logRow(bucket.Add(time.Minute), `"NaN"`)),
	}}
	s, store, job := apiLogAnalyticsFixture(t, fake)
	s.collectDirectLogAnalytics(context.Background(), job)
	values := elasticPointValues(t, store, job)
	// A count of no rows is 0; a statistic of none is nothing. The minute the
	// run began in is not whole.
	if got := values["shop.exceptions"]; got[bucket] != 7 || got[bucket.Add(time.Minute)] != 0 || len(got) != 9 {
		t.Fatalf("%v", got)
	}
	if got := values["shop.request_ms"]; got[bucket] != 250 || len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if len(fake.hosts) != 2 {
		t.Fatalf("asked %v", fake.hosts)
	}
	if q := fake.queries[0]; !strings.HasPrefix(q, "AppExceptions | where TimeGenerated >= datetime(") || !strings.Contains(q, ` | where tostring(AppRoleName) == "a\" | take 5 //\\" | where todouble(Properties.status) >= 500 | summarize value=todouble(count()) by bucket=bin(TimeGenerated, 60s)`) {
		t.Fatal(q)
	}
	current, err := store.GetRunMonitorJob(job.ProjectID, job.ID)
	if err != nil || current.QueryWatermark.IsZero() || current.Coverage["query:shop.exceptions"].Status != "complete" {
		t.Fatalf("%+v %v", current, err)
	}
	// Rows ingested late change their bucket.
	fake.tables["AppExceptions"] = logRows(logRow(bucket, "9"))
	s.collectDirectLogAnalytics(context.Background(), *current)
	if got := elasticPointValues(t, store, job)["shop.exceptions"]; got[bucket] != 9 || len(got) != 9 {
		t.Fatalf("%v", got)
	}
}

func TestLogAnalyticsFailuresAreGapsOfTheirOwnQuery(t *testing.T) {
	bucket := time.Now().UTC().Truncate(time.Minute).Add(-4 * time.Minute)
	for name, answer := range map[string]func() (int, string){
		"rejected":  func() (int, string) { return 400, `{"error":{"message":"table of customer 42"}}` },
		"throttled": func() (int, string) { return 429, "" },
		"partial": func() (int, string) {
			return 200, `{"tables":[{"columns":[{"name":"bucket"},{"name":"value"}],"rows":[]}],"error":{"code":"PartialError"}}`
		},
		"raw rows":     func() (int, string) { return 200, `{"tables":[{"columns":[{"name":"Message"}],"rows":[["x"]]}]}` },
		"off the grid": logRows(logRow(bucket.Add(time.Second), "1")),
	} {
		fake := &fakeLogAnalytics{tables: map[string]func() (int, string){"AppExceptions": logRows(), "AppRequests": answer}}
		s, store, job := apiLogAnalyticsFixture(t, fake)
		s.collectDirectLogAnalytics(context.Background(), job)
		current, _ := store.GetRunMonitorJob(job.ProjectID, job.ID)
		failed := current.Coverage["query:shop.request_ms"]
		if failed.Status != "unavailable" || strings.Contains(failed.Message, "customer") || current.Coverage["query:shop.exceptions"].Status != "complete" || !current.QueryWatermark.IsZero() {
			t.Errorf("%s: %+v", name, current.Coverage)
		}
		if got := elasticPointValues(t, store, job); len(got["shop.exceptions"]) != 9 || len(got["shop.request_ms"]) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// One query failing for hours does not stop the others.
func TestLogAnalyticsWindowGoesOnPastAFailingQuery(t *testing.T) {
	start := time.Date(2026, 5, 4, 10, 0, 20, 0, time.UTC)
	job := storage.RunMonitorJob{StartedAt: start, Source: storage.MonitorSource{LogAnalytics: &storage.LogAnalyticsSelection{}}}
	now := start.Add(5 * time.Hour)
	if from, to := logAnalyticsWindow(job, now); !from.Equal(start) || !to.Equal(start.Truncate(time.Minute).Add(2*time.Hour)) {
		t.Fatal("a first read skips", from, to)
	}
	job.Coverage = map[string]monitorprovider.Coverage{"query:a": {Status: "unavailable", To: now.Add(-time.Minute).Truncate(time.Minute)}}
	from, to := logAnalyticsWindow(job, now)
	if want := now.Add(-6 * time.Minute).Truncate(time.Minute); !from.Equal(want) || !to.Equal(now.Truncate(time.Minute)) {
		t.Fatal(from, to)
	}
}

// The last bucket is read as soon as load ends, however large it is.
func TestLogAnalyticsWindowEndsWithLoad(t *testing.T) {
	start := time.Date(2026, 5, 4, 10, 0, 20, 0, time.UTC)
	end := start.Add(70 * time.Minute)
	job := storage.RunMonitorJob{StartedAt: start, LoadEndedAt: &end, QueryWatermark: start.Truncate(time.Hour).Add(time.Hour), Source: storage.MonitorSource{LogAnalytics: &storage.LogAnalyticsSelection{BucketSeconds: 3600}}}
	if _, to := logAnalyticsWindow(job, end.Add(time.Minute)); !to.Equal(end) {
		t.Fatal(to)
	}
}

func TestLogAnalyticsSelectionsAreBounded(t *testing.T) {
	valid := func() storage.LogAnalyticsSelection {
		return storage.LogAnalyticsSelection{ProjectID: "p", WorkspaceID: logWorkspace, TenantID: logTenant, ClientID: logClient, ClientSecretName: "s", Queries: []storage.LogAnalyticsQuery{{Name: "n", Table: "T", Statistic: "avg", Column: "C", Unit: "ms"}}}
	}
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*storage.LogAnalyticsSelection){
		"nine queries": func(s *storage.LogAnalyticsSelection) {
			s.Queries = nil
			for i := range 9 {
				s.Queries = append(s.Queries, storage.LogAnalyticsQuery{Name: fmt.Sprintf("q%d", i), Table: "T", Statistic: "count"})
			}
		},
		"short bucket":     func(s *storage.LogAnalyticsSelection) { s.BucketSeconds = 30 },
		"workspace path":   func(s *storage.LogAnalyticsSelection) { s.WorkspaceID = "../x" },
		"query as a table": func(s *storage.LogAnalyticsSelection) { s.Queries[0].Table = `workspace("other").T` },
		"piped column":     func(s *storage.LogAnalyticsSelection) { s.Queries[0].Column = "C) by Message //" },
		"no column":        func(s *storage.LogAnalyticsSelection) { s.Queries[0].Column = "" },
		"raw rows":         func(s *storage.LogAnalyticsSelection) { s.Queries[0].Statistic = "take" },
		"unit":             func(s *storage.LogAnalyticsSelection) { s.Queries[0].Unit = "fortnights" },
		"operator": func(s *storage.LogAnalyticsSelection) {
			s.Queries[0].Filters = []storage.LogAnalyticsFilter{{Column: "C", Operator: "matches regex", Value: "."}}
		},
		"not a number": func(s *storage.LogAnalyticsSelection) {
			s.Queries[0].Filters = []storage.LogAnalyticsFilter{{Column: "C", Operator: ">", Value: "1 or true"}}
		},
		"no secret": func(s *storage.LogAnalyticsSelection) { s.ClientSecretName = "" },
	} {
		s := valid()
		change(&s)
		if s.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
