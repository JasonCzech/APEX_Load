package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	_ "modernc.org/sqlite"
)

func TestAdminPortIsPrivate(t *testing.T) {
	for _, address := range []string{":9180", "0.0.0.0:9180", "10.0.0.4:9180", "[::]:9180", "localhost:9180", "9180"} {
		if l, err := listenAdmin(address); err == nil {
			l.Close()
			t.Errorf("listenAdmin(%q) opened a port others may reach", address)
		}
	}
	l, err := listenAdmin("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

func TestAdminClientChangesOnlyItsRolesSettings(t *testing.T) {
	f := newFaults(roleService)
	var seen []map[string]int
	f.changed = func(v map[string]int) { seen = append(seen, v) }
	server := httptest.NewServer(f.handler())
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "http://")
	admin := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := adminClient(context.Background(), address, args, &out)
		return out.String(), err
	}
	out, err := admin("set", "pool_max=2", "pool_hold_ms=200")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]int
	if err := json.Unmarshal([]byte(out), &got); err != nil || got[poolMax] != 2 || got[poolHoldMS] != 200 || got[delayMS] != 0 || len(got) != len(roleSettings[roleService]) {
		t.Fatalf("settings %s: %v", out, err)
	}
	// What is not named stays, and a refusal changes nothing.
	for _, bad := range [][]string{{"set", "delay_ms=5", "quota_rps=1"}, {"set", "delay_ms=5", "pool_max=-1"}, {"set", "delay_ms=5", "fail_percent=101"}, {"set", "delay_ms=x"}, {"set"}, {}} {
		if _, err := admin(bad...); err == nil {
			t.Errorf("admin %v was accepted", bad)
		}
	}
	if f.get(poolMax) != 2 || f.get(delayMS) != 0 || len(seen) != 1 {
		t.Fatalf("after refusals: %v, %d changes", f.all(), len(seen))
	}
}

// freeAddress is a loopback address nothing listened on a moment ago.
func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestProcessServesItsTwoPortsApart(t *testing.T) {
	admin, public := freeAddress(t), freeAddress(t)
	t.Setenv("APEXRCA_ADMIN", admin)
	t.Setenv("APEXRCA_LISTEN", public)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- run(ctx, []string{roleGateway}) }()
	status := func(address, path string) int {
		resp, err := http.Get("http://" + address + path)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	for deadline := time.Now().Add(10 * time.Second); status(public, "/healthz") != http.StatusOK; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the gateway did not start")
		}
	}
	if a, p := status(admin, "/faults"), status(public, "/faults"); a != http.StatusOK || p != http.StatusNotFound {
		t.Errorf("/faults: %d on the admin port, %d on the public one", a, p)
	}
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("run ended with %v", err)
	}
	t.Setenv("APEXRCA_ADMIN", "0.0.0.0:0")
	if err := run(context.Background(), []string{roleGateway}); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("an admin port others can reach: %v", err)
	}
}

func TestGatewayRetriesAndLimits(t *testing.T) {
	var calls atomic.Int32
	failing := int32(3)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/orders" {
			t.Errorf("upstream saw %s %s", r.Method, r.URL.Path)
		}
		if calls.Add(1) <= atomic.LoadInt32(&failing) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ordered\n"))
	}))
	defer upstream.Close()
	t.Setenv("APEXRCA_SERVICE_URL", upstream.URL)
	a, mux := newApp(roleGateway), http.NewServeMux()
	stop, err := startGateway(context.Background(), a, mux, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/orders", nil))
		return w
	}
	if w := post(); w.Code != http.StatusServiceUnavailable || calls.Load() != defaultAttempts {
		t.Fatalf("by default: %d after %d calls", w.Code, calls.Load())
	}
	calls.Store(0)
	if err := a.faults.set(map[string]int{retryAttempts: 6}); err != nil {
		t.Fatal(err)
	}
	if w := post(); w.Code != http.StatusOK || w.Body.String() != "ordered\n" || calls.Load() != 4 {
		t.Fatalf("with 6 attempts: %d %q after %d calls", w.Code, w.Body, calls.Load())
	}
	atomic.StoreInt32(&failing, 0)
	if err := a.faults.set(map[string]int{quotaRPS: 1}); err != nil {
		t.Fatal(err)
	}
	limited := 0
	for range 10 {
		if post().Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited < 7 {
		t.Fatalf("%d of 10 requests over a quota of 1 a second were refused", limited)
	}
	text := scrape(t, a)
	for _, want := range []string{"http_client_retries_total 4", `http_requests_total{code="429",route="orders"}`} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
}

func TestQuotaIsPerSecond(t *testing.T) {
	var q quota
	now := time.Unix(100, 0)
	for i, want := range []bool{true, true, false, false} {
		if got := q.take(2, now); got != want {
			t.Fatalf("request %d of a second with a quota of 2: %v", i+1, got)
		}
	}
	if !q.take(2, now.Add(time.Second)) {
		t.Fatal("the next second had no quota of its own")
	}
}

// testService is a service on a database of its own, with no broker.
func testService(t *testing.T) *service {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "lab.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{"CREATE TABLE inventory (sku int PRIMARY KEY, stock bigint NOT NULL)", "INSERT INTO inventory VALUES (0, 7)"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &service{app: newApp(roleService), db: db, began: time.Now(), work: make([]byte, workBytes)}
	s.faults.changed = s.apply
	t.Cleanup(s.load.stop)
	return s
}

func (s *service) get(h http.HandlerFunc) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, "/", nil))
	return w
}

func TestServiceFaultsChangeWhatACallerSees(t *testing.T) {
	s := testService(t)
	if w := s.get(s.catalog); w.Code != http.StatusOK || w.Body.Len() != defaultPayloadKiB<<10 {
		t.Fatalf("healthy: %d with %d bytes", w.Code, w.Body.Len())
	}
	set := func(v map[string]int) {
		t.Helper()
		if err := s.faults.set(v); err != nil {
			t.Fatal(err)
		}
	}
	set(map[string]int{payloadKiB: 512, delayMS: 60})
	began := time.Now()
	if w := s.get(s.catalog); w.Body.Len() != 512<<10 || time.Since(began) < 60*time.Millisecond {
		t.Fatalf("%d bytes in %s", w.Body.Len(), time.Since(began))
	}
	set(map[string]int{payloadKiB: 0, delayMS: 0, failPercent: 100})
	if w := s.get(s.catalog); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("failing: %d", w.Code)
	}
	// One connection, kept 80 ms each time: the last of three waits for two.
	set(map[string]int{failPercent: 0, poolMax: 1, poolHoldMS: 80})
	began = time.Now()
	done := make(chan struct{})
	for range 3 {
		go func() { s.get(s.catalog); done <- struct{}{} }()
	}
	for range 3 {
		<-done
	}
	if took := time.Since(began); took < 240*time.Millisecond || s.db.Stats().WaitCount == 0 {
		t.Fatalf("three requests for one connection took %s, %d waits", took, s.db.Stats().WaitCount)
	}
	set(map[string]int{poolMax: 0, poolHoldMS: 0})
	if n := s.db.Stats().MaxOpenConnections; n != defaultPool {
		t.Fatalf("cleared: %d connections", n)
	}
}

func TestColdStartWarmsUp(t *testing.T) {
	s := testService(t)
	s.warmup = time.Hour
	began := time.Now()
	s.begin(context.Background())
	if took := time.Since(began); took < coldDelay*9/10 {
		t.Fatalf("just started: %s", took)
	}
	s.began = time.Now().Add(-time.Hour)
	// A busy host may keep one call waiting, not each.
	took := time.Hour
	for range 5 {
		began = time.Now()
		s.begin(context.Background())
		took = min(took, time.Since(began))
	}
	if took > coldDelay/2 {
		t.Fatalf("warm: %s", took)
	}
}

// The heap the fault asks for is the heap it takes.
func TestANodeTakesWhatItIsCountedAs(t *testing.T) {
	const n = 100_000
	var before, after runtime.MemStats
	var live *node
	runtime.ReadMemStats(&before)
	for range n {
		live = &node{next: live}
	}
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(live)
	if got := float64(after.TotalAlloc-before.TotalAlloc) / n; math.Abs(got-nodeBytes) > 2 {
		t.Fatalf("a node takes %.1f bytes, and is counted as %d", got, nodeBytes)
	}
}

func TestCollectorFaultIsUndone(t *testing.T) {
	var b background
	defer b.stop()
	limit := func() int64 { return debug.SetMemoryLimit(-1) }
	var before, after debug.GCStats
	debug.ReadGCStats(&before)
	b.run(1, 8, 64)
	if got := limit(); got != 8<<20+gcRoom {
		t.Fatalf("memory limit %d", got)
	}
	for deadline := time.Now().Add(20 * time.Second); after.NumGC < before.NumGC+3; debug.ReadGCStats(&after) {
		if time.Now().After(deadline) {
			t.Fatal("the collector was not kept busy")
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.run(0, 0, 0)
	if got := limit(); got != math.MaxInt64 {
		t.Fatalf("memory limit %d once cleared", got)
	}
}

func scrape(t *testing.T, a *app) string {
	t.Helper()
	w := httptest.NewRecorder()
	promhttp.HandlerFor(a.metrics, promhttp.HandlerOpts{}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("metrics: %d %s", w.Code, w.Body)
	}
	return w.Body.String()
}

func TestExporterSaysWhatItCouldNotRead(t *testing.T) {
	a := newApp(roleExporter)
	kubernetes := func(_ context.Context, path string, into any) error {
		answer := `{"items":[{"metadata":{"name":"service","namespace":"rca-lab"},"spec":{"replicas":1},"status":{}}]}`
		if strings.HasSuffix(path, "/pods") {
			answer = `{"items":[{"metadata":{"name":"service-1","namespace":"rca-lab"},"status":{"startTime":"2026-12-01T10:00:00Z","containerStatuses":[{"name":"app","restartCount":2}]}},{"metadata":{"name":"service-2","namespace":"rca-lab"},"status":{}}]}`
		}
		return json.Unmarshal([]byte(answer), into)
	}
	a.metrics.MustRegister(&exporter{sources: map[string]func(context.Context) ([]metric, error){
		"kafka": func(context.Context) ([]metric, error) {
			return []metric{{"kafka_consumergroup_lag", nil, 0}}, errors.New("no broker")
		},
		"kubernetes": func(ctx context.Context) ([]metric, error) { return workloadMetrics(ctx, kubernetes) },
	}})
	text := scrape(t, a)
	for _, want := range []string{
		`lab_exporter_source_up{source="kafka"} 0`, `lab_exporter_source_up{source="kubernetes"} 1`,
		`kube_deployment_spec_replicas{deployment="service",namespace="rca-lab"} 1`,
		`kube_deployment_status_replicas_available{deployment="service",namespace="rca-lab"} 0`,
		`kube_pod_container_status_restarts_total{container="app",namespace="rca-lab",pod="service-1"} 2`,
		`kube_pod_start_time{namespace="rca-lab",pod="service-1"} 1.7961192e+09`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	if strings.Contains(text, `pod="service-2"`) {
		t.Error("a pod that has not started has a start time")
	}
	if strings.Contains(text, "kafka_consumergroup_lag") {
		t.Error("a lag that was not read is reported")
	}
}

func TestRetransmits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snmp")
	if err := os.WriteFile(path, []byte("Ip: Forwarding\nIp: 1\nTcp: RtoMin OutSegs RetransSegs InErrs\nTcp: 200 900 37 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := retransmits(path); n != 37 {
		t.Fatalf("retransmits = %d", n)
	}
	if n := retransmits(path + ".missing"); n != 0 {
		t.Fatalf("without the file: %d", n)
	}
}

// The lab's monitor queries must read what the lab emits, as the evidence the
// engine takes them for.
func TestLabQueriesAreTheEvidenceTheyClaim(t *testing.T) {
	data, err := os.ReadFile("../../scripts/rca-lab/queries.json")
	if err != nil {
		t.Fatal(err)
	}
	var queries []struct{ Name, Expression, Kind string }
	if err := json.Unmarshal(data, &queries); err != nil || len(queries) == 0 || len(queries) > 20 {
		t.Fatalf("%d queries (a source has 1 to 20): %v", len(queries), err)
	}
	var source strings.Builder
	files, _ := filepath.Glob("*.go")
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source.Write(text)
	}
	own := scrape(t, newApp(roleService))
	selected := regexp.MustCompile(`([a-z][a-z0-9_]+)(?:\{|\[|\))`)
	for _, q := range queries {
		reads := []string{}
		for _, m := range selected.FindAllStringSubmatch(q.Expression, -1) {
			if metric := m[1]; strings.Contains(metric, "_") {
				reads = append(reads, metric)
				if !strings.HasPrefix(metric, "container_") && !strings.Contains(source.String(), `"`+metric+`"`) && !strings.Contains(own, "\n"+metric+" ") {
					t.Errorf("%s reads %s, which the lab does not emit", q.Name, metric)
				}
			}
		}
		kind := signatures.Classify(q.Name)
		if entry, ok := metricsemantics.Query(q.Name, reads); ok {
			kind = entry.Kind
		}
		if len(reads) == 0 || kind != q.Kind {
			t.Errorf("%s (reads %v) is evidence of %q, not %q", q.Name, reads, kind, q.Kind)
		}
	}
}
