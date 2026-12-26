package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	provisionalRunID  = "provisional-run"
	provisionalWindow = 10 * time.Second
)

// provisionalFixture is a server with a run it drives, that began two hours
// ago, whose load the provisional service follows. No worker runs: tests read
// levels themselves.
type provisionalFixture struct {
	t       *testing.T
	server  *Server
	service *rcaProvisionalService
	run     *ManagedTest
	started time.Time
	points  int
	db      string
}

// newProvisionalFixture has no store, which takes long to create under the race
// detector; newStoredProvisionalFixture has one.
func newProvisionalFixture(t *testing.T) *provisionalFixture {
	t.Helper()
	return provisionalFixtureOf(t, ServerConfig{}, "")
}

func newStoredProvisionalFixture(t *testing.T) *provisionalFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "provisional.db")
	store, err := storage.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return provisionalFixtureOf(t, ServerConfig{Store: store}, path)
}

func provisionalFixtureOf(t *testing.T, config ServerConfig, db string) *provisionalFixture {
	t.Helper()
	server := NewServer(config)
	t.Setenv(envRCAV2Projects, storage.DefaultProjectID)
	t.Setenv(envRCAV2PresentProjects, storage.DefaultProjectID)
	f := &provisionalFixture{t: t, server: server, service: server.rcaProvisional, db: db, started: time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)}
	f.follow()
	f.run = f.add(provisionalRunID)
	return f
}

func (f *provisionalFixture) follow() {
	observe := f.service.observe
	f.server.runner.rcaProvisionalObserver.Store(&observe)
}

func (f *provisionalFixture) add(id string) *ManagedTest {
	started := f.started
	run := &ManagedTest{ID: id, Name: "Shop", Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartedAt: &started}
	if f.db == "" {
		// Only the runner knows the run.
	} else if err := f.server.store.SaveTest(&storage.TestRecord{ID: id, Name: run.Name, Status: run.Status, ProjectID: run.ProjectID, StartedAt: &started}); err != nil {
		f.t.Fatal(err)
	}
	f.server.runner.mu.Lock()
	f.server.runner.tests[id] = run
	f.server.runner.mu.Unlock()
	return run
}

// provisionalPoint is one interval of a shop whose checkout takes checkout ms.
func provisionalPoint(at time.Time, i int, vusers int64, checkout float64) *LiveMetrics {
	jitter := float64(i*7%5) - 2
	metric := func(p95 float64) storage.NativeIntervalMetric {
		return storage.NativeIntervalMetric{Count: 200, Avg: p95 * .7, P50: p95 * .6, P90: p95 * .9, P95: p95, P99: p95 * 1.1}
	}
	return &LiveMetrics{
		Timestamp: at, SampleWindowSeconds: provisionalWindow.Seconds(), ActiveVUsers: vusers, TPS: 40, TotalTx: 400, AvgResponseMs: 100, P95Ms: 150,
		Resources: &engine.SystemResources{CPUProcessPct: 20 + jitter, ContainerMemoryUsagePct: 30 + jitter},
		NativeEvidence: &storage.NativeIntervalEvidence{Version: 3, WindowSeconds: provisionalWindow.Seconds(), Dimensions: map[string]map[string]storage.NativeIntervalMetric{
			"transaction": {"Checkout": metric(checkout + jitter), "Search": metric(80 + jitter)},
		}},
	}
}

// publish installs the next intervals of a run as the runner does, with the
// run's active clock where those intervals would have it.
func (f *provisionalFixture) publish(run *ManagedTest, count int, vusers int64, checkout func(i int) float64) {
	f.t.Helper()
	for range count {
		f.points++
		f.publishPoint(run, provisionalPoint(f.at(f.points), f.points, vusers, checkout(f.points)))
	}
}

func (f *provisionalFixture) publishPoint(run *ManagedTest, live *LiveMetrics) {
	f.t.Helper()
	f.server.runner.mu.Lock()
	run.CumulativePause = time.Since(live.Timestamp)
	f.server.runner.mu.Unlock()
	if !f.server.runner.publishLiveMetrics(run, live, nil) {
		f.t.Fatal("the interval was not published")
	}
}

func (f *provisionalFixture) at(i int) time.Time {
	return f.started.Add(time.Duration(i) * provisionalWindow)
}

// readAll reads every queued level.
func (f *provisionalFixture) readAll() {
	for f.service.readNext(context.Background()) {
	}
}

func (f *provisionalFixture) get() RCAProvisionalResponse {
	f.t.Helper()
	reply := timeslotRequest(f.t, f.server, http.MethodGet, "/api/v1/tests/"+f.run.ID+"/provisional-analysis", nil)
	if reply.Code != http.StatusOK {
		f.t.Fatalf("%d %s", reply.Code, reply.Body)
	}
	var out RCAProvisionalResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *provisionalFixture) set(change func(*ManagedTest)) {
	f.server.runner.mu.Lock()
	defer f.server.runner.mu.Unlock()
	change(f.run)
}

func steadyCheckout(int) float64 { return 100 }

func slowerFrom(from int) func(int) float64 {
	return func(i int) float64 {
		if i >= from {
			return 400
		}
		return 100
	}
}

func TestRCAProvisionalReadingOfALevelThatSlowed(t *testing.T) {
	f := newStoredProvisionalFixture(t)
	f.server.hub.broadcast = make(chan hubBroadcast, 1024)
	f.publish(f.run, 60, 50, slowerFrom(40))
	f.readAll()
	if got := f.get(); got.Available || got.Reason != rcaProvisionalNoneYet {
		t.Fatalf("a level still under way was read: %+v", got)
	}
	f.publish(f.run, 1, 100, slowerFrom(40))
	f.readAll()
	got := f.get()
	if !got.Available || got.Reason != "" || len(got.Readings) != 1 {
		t.Fatalf("%+v", got)
	}
	reading := got.Readings[0]
	if reading.State != rcaProvisionalReadingState || reading.Sequence != 1 || reading.Level.VUsers != 50 || reading.Level.Label != "50 VUsers" || !reading.Level.End.Equal(f.at(60)) {
		t.Fatalf("%+v", reading)
	}
	i := slices.IndexFunc(reading.Changes, func(c RCAProvisionalChange) bool { return c.Title == "Checkout · p95 latency" })
	if i < 0 || reading.Changes[i].Direction != rca.DirectionIncrease || reading.Changes[i].Onset.Sub(f.at(39)).Abs() > time.Minute || slices.ContainsFunc(reading.Changes, func(c RCAProvisionalChange) bool { return strings.HasPrefix(c.Title, "Search") }) {
		t.Fatalf("changes: %+v", reading.Changes)
	}
	for _, e := range reading.PossibleExplanations {
		if e.Confidence != rca.ConfidenceLow {
			t.Errorf("%s has %s confidence", e.Title, e.Confidence)
		}
	}
	for _, missing := range rcaProvisionalAlwaysMissing {
		if !slices.Contains(reading.MissingEvidence, missing) {
			t.Errorf("missing evidence does not list %q", missing)
		}
	}
	// It reached the run's viewers, in a message that is not a run status.
	sent := 0
	for len(f.server.hub.broadcast) > 0 {
		message := <-f.server.hub.broadcast
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(message.payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if string(envelope["type"]) != `"rca_provisional"` {
			if bytes.Contains(bytes.ToLower(message.payload), []byte("provisional")) && !bytes.Contains(message.payload, []byte(provisionalRunID)) {
				t.Errorf("another message holds a reading: %s", message.payload)
			}
			continue
		}
		sent++
		var body RCAProvisionalReading
		if err := json.Unmarshal(envelope["data"], &body); err != nil || !reflect.DeepEqual(body, reading) {
			t.Errorf("sent %+v, holds %+v (%v)", body, reading, err)
		}
		if envelope["status"] != nil || message.testID != provisionalRunID || message.projectID != storage.DefaultProjectID || message.broadcastAll {
			t.Errorf("message %s to %q %q", message.payload, message.testID, message.projectID)
		}
	}
	if sent != 1 {
		t.Errorf("%d readings sent", sent)
	}
	assertNoRootCause(t, reading)
}

// assertNoRootCause checks everything a viewer reads but the schema's name.
func assertNoRootCause(t *testing.T, reading RCAProvisionalReading) {
	t.Helper()
	reading.SchemaVersion = ""
	text, err := json.Marshal(reading)
	if err != nil {
		t.Fatal(err)
	}
	if provisionalRootCause.Match(text) {
		t.Errorf("a reading speaks of a root cause: %s", text)
	}
}

var provisionalRootCause = regexp.MustCompile(`(?i)root[ _-]?cause`)

func TestRCAProvisionalWordsNeverSayRootCause(t *testing.T) {
	texts := []string{rca.ReasonProvisional}
	for _, signature := range signatures.All() {
		texts = append(texts, rcaSignatureTitle(signature.Name), signature.CeilingReason)
	}
	for _, code := range slices.Sorted(func(yield func(string) bool) {
		for reason := range validityReasonWordings {
			if !yield(reason) {
				return
			}
		}
	}) {
		texts = append(texts, rcaValidityReasonText(code))
	}
	level := rca.ProvisionalInput{Level: rca.LoadLevel{VUsers: 5}}
	for _, skipped := range []string{"", rca.ProvisionalNoEvidence, rca.ProvisionalOverBudget} {
		assertNoRootCause(t, rcaProvisionalReading(rcaProvisionalSnapshot{}, level, rca.ProvisionalResult{Skipped: skipped}, nil, time.Now()))
	}
	for _, text := range texts {
		if provisionalRootCause.MatchString(text) {
			t.Errorf("%q", text)
		}
	}
}

func TestRCAProvisionalHealthyLevelsFindNothing(t *testing.T) {
	f := newProvisionalFixture(t)
	for level := range 3 {
		f.publish(f.run, 60, int64(50*(level+1)), steadyCheckout)
	}
	f.publish(f.run, 1, 10, steadyCheckout)
	f.readAll()
	// Waiting levels gave way to the newest.
	got := f.get()
	if len(got.Readings) != 1 || got.Readings[0].Level.VUsers != 150 {
		t.Fatalf("%+v", got)
	}
	if r := got.Readings[0]; r.State != rcaProvisionalNothingFound || len(r.Changes)+len(r.PossibleExplanations) != 0 || r.Validity == nil {
		t.Fatalf("%+v", r)
	}
}

func TestRCAProvisionalBudgetBreachKeepsNothing(t *testing.T) {
	for name, breach := range map[string]func(*rcaProvisionalService){
		"time": func(p *rcaProvisionalService) {
			calls, start := 0, time.Now()
			p.elapsed = func() time.Time { calls++; return start.Add(time.Duration(calls) * 400 * time.Millisecond) }
		},
		"memory": func(p *rcaProvisionalService) {
			p.budget.MaxHeapBytes = 60 * uint64(summaryRecordBytes)
		},
		"slow pass": func(p *rcaProvisionalService) {
			p.budget.MaxWallTime = 20 * time.Millisecond
			analyze := p.analyze
			p.analyze = func(input rca.ProvisionalInput, params rca.Params, b *rca.Budgeter) rca.ProvisionalResult {
				time.Sleep(40 * time.Millisecond)
				return analyze(input, params, b)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProvisionalFixture(t)
			breach(f.service)
			f.publish(f.run, 60, 50, slowerFrom(40))
			f.publish(f.run, 1, 100, slowerFrom(40))
			f.readAll()
			got := f.get()
			if len(got.Readings) != 1 {
				t.Fatalf("%+v", got)
			}
			if r := got.Readings[0]; r.State != rcaProvisionalSkipped || r.SkippedReason == "" || r.Validity != nil || len(r.Changes)+len(r.PossibleExplanations) != 0 {
				t.Fatalf("%+v", r)
			}
			// The level is not tried again.
			f.service.mu.Lock()
			last := f.service.runs[provisionalRunID].levelEnd
			f.service.mu.Unlock()
			f.service.read(context.Background(), provisionalRunID, f.identity(), rcaProvisionalBoundary{end: f.at(60)}, last)
			if again := f.get(); len(again.Readings) != 1 {
				t.Fatalf("read again: %+v", again)
			}
		})
	}
}

func (f *provisionalFixture) identity() rcaProvisionalIdentity {
	f.server.runner.mu.RLock()
	defer f.server.runner.mu.RUnlock()
	return rcaProvisionalIdentityOf(f.run)
}

// A pass that hangs or panics is the worker's own trouble: intervals keep being
// published and the run is as it was.
func TestRCAProvisionalNeverDelaysOrBreaksPublishing(t *testing.T) {
	f := newProvisionalFixture(t)
	f.server.runner.rcaProvisionalObserver.Store(nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	f.service.analyze = func(input rca.ProvisionalInput, params rca.Params, b *rca.Budgeter) rca.ProvisionalResult {
		switch calls.Add(1) {
		case 1:
			close(entered)
			<-release
			panic("a bad pass")
		default:
			return rca.AnalyzeProvisional(input, params, b)
		}
	}
	f.service.budget.MaxWallTime = time.Hour
	f.server.startRCAProvisionalWorker()
	defer f.server.rcaProvisionalCancel()

	f.publish(f.run, 60, 50, steadyCheckout)
	f.publish(f.run, 1, 100, steadyCheckout)
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("no pass began")
	}
	// The worker is stuck. Fill its queue with other runs and keep publishing.
	for i := range maxRCAProvisionalQueue + 5 {
		id := rcaProvisionalIdentity{started: f.started.UnixMicro()}
		for n := 1; n <= 12; n++ {
			vusers := int64(5)
			if n > 10 {
				vusers = 50
			}
			f.service.observe(rcaProvisionalSample{id: fmt.Sprintf("other-%d", i), identity: id, at: f.at(n), window: 10, active: float64(n * 10), vusers: vusers})
		}
	}
	f.service.mu.Lock()
	queued, waiting := len(f.service.queue), ""
	for id, run := range f.service.runs {
		if !run.boundary.end.IsZero() && !slices.Contains(f.service.queue, id) {
			waiting = id
		}
	}
	f.service.queue = f.service.queue[1:]
	f.service.mu.Unlock()
	if queued != maxRCAProvisionalQueue || waiting == "" {
		t.Fatalf("queued %d, waiting %q", queued, waiting)
	}
	// A level the queue had no room for is lined up at a later interval.
	f.service.observe(rcaProvisionalSample{id: waiting, identity: rcaProvisionalIdentity{started: f.started.UnixMicro()}, at: f.at(13), window: 10, active: 130, vusers: 50})
	f.service.mu.Lock()
	lined := slices.Contains(f.service.queue, waiting)
	f.service.mu.Unlock()
	if !lined {
		t.Fatalf("%s lost its level", waiting)
	}
	published := make(chan struct{})
	go func() {
		defer close(published)
		f.publish(f.run, 59, 100, steadyCheckout)
		f.publish(f.run, 1, 10, steadyCheckout)
	}()
	select {
	case <-published:
	case <-time.After(60 * time.Second):
		t.Fatal("publishing waited for a reading")
	}
	f.server.runner.mu.RLock()
	history, status := len(f.run.History), f.run.Status
	f.server.runner.mu.RUnlock()
	if history != 121 || status != "RUNNING" {
		t.Fatalf("%d intervals, %s", history, status)
	}
	// Once the stuck pass has panicked the worker goes on.
	f.service.mu.Lock()
	f.service.queue = f.service.queue[:0]
	for id := range f.service.runs {
		if id != provisionalRunID {
			delete(f.service.runs, id)
		}
	}
	f.service.runs[provisionalRunID].boundary = rcaProvisionalBoundary{}
	f.service.mu.Unlock()
	close(release)
	f.publish(f.run, 12, 200, steadyCheckout)
	f.publish(f.run, 1, 10, steadyCheckout)
	for deadline := time.Now().Add(30 * time.Second); len(f.get().Readings) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the worker did not go on after a panic")
		}
	}
}

func TestRCAProvisionalPanicHoldsNothing(t *testing.T) {
	f := newProvisionalFixture(t)
	f.service.analyze = func(rca.ProvisionalInput, rca.Params, *rca.Budgeter) rca.ProvisionalResult { panic("a bad pass") }
	f.publish(f.run, 60, 50, steadyCheckout)
	f.publish(f.run, 1, 100, steadyCheckout)
	f.readAll()
	if got := f.get(); got.Available || got.Reason != rcaProvisionalNoneYet {
		t.Fatalf("%+v", got)
	}
}

// Whatever a run's state, storage and API say of it is the same after a reading
// as before it.
func TestRCAProvisionalChangesNothingAboutTheRun(t *testing.T) {
	f := newStoredProvisionalFixture(t)
	f.publish(f.run, 60, 50, slowerFrom(40))
	f.publish(f.run, 1, 100, slowerFrom(40))
	seen := func() map[string]string {
		out := map[string]string{}
		for _, path := range []string{"", "/sla-status", "/metrics", "/report", "/notes", "/archive/root-cause/v2", "/inputs", "/manifest"} {
			reply := timeslotRequest(t, f.server, http.MethodGet, "/api/v1/tests/"+f.run.ID+path, nil)
			out[path] = strconv.Itoa(reply.Code) + provisionalVolatile.ReplaceAllString(reply.Body.String(), "")
		}
		ci := timeslotRequest(t, f.server, http.MethodGet, "/api/v1/ci/runs/"+f.run.ID, nil)
		out["ci"] = strconv.Itoa(ci.Code) + provisionalVolatile.ReplaceAllString(ci.Body.String(), "")
		f.server.runner.mu.RLock()
		history, err := json.Marshal(f.run.History)
		state := fmt.Sprintf("%s %v %d %d", f.run.Status, f.run.EndedAt, len(f.run.errorPatterns), f.run.historyBytes)
		f.server.runner.mu.RUnlock()
		if err != nil {
			t.Fatal(err)
		}
		out["history"], out["state"] = string(history), state
		// Nothing was written to the store at all.
		for _, suffix := range []string{"", "-wal"} {
			data, err := os.ReadFile(f.db + suffix)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			out["database"+suffix] = sha256BytesHex(data)
		}
		return out
	}
	seen()
	before := seen()
	f.readAll()
	after := seen()
	if len(f.get().Readings) != 1 {
		t.Fatal("no reading was made")
	}
	for name := range before {
		if before[name] != after[name] {
			t.Errorf("%s changed:\n%.400s\n%.400s", name, before[name], after[name])
		}
		if strings.Contains(after[name], rcaProvisionalSchema) || strings.Contains(after[name], "Provisional") {
			t.Errorf("%s holds a reading", name)
		}
	}
}

// provisionalVolatile are what every reply computes from the clock.
var provisionalVolatile = regexp.MustCompile(`"(computed_at|generated_at|elapsed_seconds|active_runtime_seconds|server_time|exported_at|request_id|now)":("[^"]*"|[0-9.e+-]+),?|Generated[^<]*|\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d[^"< ]*`)

func TestRCAProvisionalAccessAndGates(t *testing.T) {
	f := newStoredProvisionalFixture(t)
	f.publish(f.run, 60, 50, steadyCheckout)
	f.publish(f.run, 1, 100, steadyCheckout)
	f.readAll()
	if len(f.get().Readings) != 1 {
		t.Fatal("no reading")
	}
	if reply := timeslotRequest(t, f.server, http.MethodGet, "/api/v1/tests/unknown/provisional-analysis", nil); reply.Code != http.StatusNotFound {
		t.Errorf("unknown run: %d", reply.Code)
	}
	// Either gate off shows nothing and drops what was held.
	for _, env := range []string{envRCAV2PresentProjects, envRCAV2Projects} {
		t.Setenv(env, "")
		if got := f.get(); got.Available || got.Reason != rcaProvisionalDisabled || len(got.Readings) != 0 {
			t.Errorf("%s off: %+v", env, got)
		}
		t.Setenv(env, storage.DefaultProjectID)
		if got := f.get(); got.Reason != rcaProvisionalNoneYet {
			t.Errorf("%s on again: %+v", env, got)
		}
	}
	// Turned off while a pass is under way, the pass gives nothing.
	f.publish(f.run, 60, 50, steadyCheckout)
	f.service.analyze = func(input rca.ProvisionalInput, params rca.Params, b *rca.Budgeter) rca.ProvisionalResult {
		t.Setenv(envRCAV2PresentProjects, "")
		return rca.AnalyzeProvisional(input, params, b)
	}
	f.publish(f.run, 1, 100, steadyCheckout)
	f.readAll()
	t.Setenv(envRCAV2PresentProjects, storage.DefaultProjectID)
	if got := f.get(); got.Available {
		t.Errorf("read after the project turned it off: %+v", got)
	}

	enableTrustedHeaderAuth(t, f.server)
	route := "/api/v1/tests/" + f.run.ID + "/provisional-analysis"
	if reply := harDownloadRequest(t, f.server, route, "a-viewer", storage.DefaultProjectID+"="+RoleViewer); reply.Code != http.StatusOK {
		t.Errorf("project viewer: %d %s", reply.Code, reply.Body)
	}
	if reply := harDownloadRequest(t, f.server, route, "another-editor", "another-project="+RoleEditor); reply.Code != http.StatusForbidden {
		t.Errorf("another project's editor: %d", reply.Code)
	}
}

func TestRCAProvisionalLifetime(t *testing.T) {
	read := func(t *testing.T, fixture func(*testing.T) *provisionalFixture) *provisionalFixture {
		f := fixture(t)
		f.publish(f.run, 60, 50, steadyCheckout)
		f.publish(f.run, 1, 100, steadyCheckout)
		f.readAll()
		if len(f.get().Readings) != 1 {
			t.Fatal("no reading")
		}
		return f
	}
	holds := func(f *provisionalFixture) bool {
		f.service.mu.Lock()
		defer f.service.mu.Unlock()
		return f.service.runs[provisionalRunID] != nil
	}
	t.Run("ended", func(t *testing.T) {
		f := read(t, newProvisionalFixture)
		ended := time.Now()
		f.set(func(run *ManagedTest) { run.Status, run.EndedAt = "COMPLETE", &ended })
		f.service.sweep(context.Background())
		if got := f.get(); !got.Available || got.Reason != rcaProvisionalEnded {
			t.Fatalf("%+v", got)
		}
		f.service.now = func() time.Time { return ended.Add(rcaProvisionalRetention) }
		f.service.sweep(context.Background())
		if holds(f) {
			t.Fatal("kept past its time")
		}
		if got := f.get(); got.Available || got.Reason != rcaProvisionalEnded {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("ended without a reading", func(t *testing.T) {
		f := newProvisionalFixture(t)
		f.publish(f.run, 60, 50, steadyCheckout)
		f.set(func(run *ManagedTest) { run.Status = "COMPLETE" })
		f.readAll()
		f.service.sweep(context.Background())
		if holds(f) {
			t.Fatal("a tracker outlived its run")
		}
	})
	t.Run("ended during a pass", func(t *testing.T) {
		f := newProvisionalFixture(t)
		f.service.analyze = func(input rca.ProvisionalInput, params rca.Params, b *rca.Budgeter) rca.ProvisionalResult {
			f.set(func(run *ManagedTest) { run.Status = "STOPPING" })
			return rca.AnalyzeProvisional(input, params, b)
		}
		f.publish(f.run, 60, 50, steadyCheckout)
		f.publish(f.run, 1, 100, steadyCheckout)
		f.readAll()
		if got := f.get(); got.Available {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		f := read(t, newProvisionalFixture)
		f.server.runner.mu.Lock()
		delete(f.server.runner.tests, provisionalRunID)
		f.server.runner.mu.Unlock()
		f.service.sweep(context.Background())
		if holds(f) {
			t.Fatal("kept after the run was deleted")
		}
	})
	t.Run("another execution", func(t *testing.T) {
		f := read(t, newProvisionalFixture)
		f.set(func(run *ManagedTest) { run.executionGeneration = 2 })
		if got := f.get(); got.Available || holds(f) {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("leadership lost", func(t *testing.T) {
		f := read(t, newProvisionalFixture)
		f.server.runner.leadership = &executionLeadership{now: time.Now}
		f.service.sweep(context.Background())
		if holds(f) {
			t.Fatal("kept by a follower")
		}
		f.service.runs[provisionalRunID] = &rcaProvisionalRun{identity: f.identity()}
		f.service.read(context.Background(), provisionalRunID, f.identity(), rcaProvisionalBoundary{end: f.at(60)}, time.Time{})
		if len(f.service.runs[provisionalRunID].readings) != 0 {
			t.Fatal("a follower read a level")
		}
	})
	t.Run("replaced", func(t *testing.T) {
		f := read(t, newStoredProvisionalFixture)
		store := f.server.store.(storage.RCAStore)
		now := time.Now()
		queued, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, provisionalRunID, strings.Repeat("a", 64), []byte(`{}`), now)
		if err != nil {
			t.Fatal(err)
		}
		if claimed, err := store.ClaimRCAAnalysis("controller", now.Add(time.Second), time.Minute); err != nil || claimed == nil {
			t.Fatal(claimed, err)
		}
		if ok, err := store.CompleteRCAAnalysisFenced(queued.ID, "controller", storage.RCAStateCompleted, []byte(`{}`), now.Add(2*time.Second), "", "", 0); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if got := f.get(); got.Available || got.Reason != rcaProvisionalReplaced || holds(f) {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("another slot", func(t *testing.T) {
		f := read(t, newProvisionalFixture)
		f.set(func(run *ManagedTest) { run.executionSlot = 1 })
		if _, ok := f.server.runner.rcaProvisionalSnapshot(provisionalRunID); ok {
			t.Fatal("read a run another slot drives")
		}
	})
}

func TestRCAProvisionalMemoryIsBounded(t *testing.T) {
	f := newProvisionalFixture(t)
	p := f.service
	for i := range maxRCAProvisionalRuns + 3 {
		id := fmt.Sprintf("run-%d", i)
		p.runs[id] = &rcaProvisionalRun{}
		for n := range maxRCAProvisionalReadings + 2 {
			if _, ok := p.hold(id, rcaProvisionalIdentity{}, RCAProvisionalReading{ComputedAt: f.at(i*10 + n)}); !ok {
				t.Fatal("not held")
			}
		}
	}
	held := 0
	for id, run := range p.runs {
		if len(run.readings) > 0 {
			held++
			if len(run.readings) != maxRCAProvisionalReadings || run.readings[0].Sequence != maxRCAProvisionalReadings+2 {
				t.Errorf("%s: %+v", id, run.readings)
			}
		}
	}
	if held != maxRCAProvisionalRuns || len(p.runs["run-0"].readings) != 0 {
		t.Errorf("%d runs held", held)
	}
	if _, ok := p.hold("run-9", rcaProvisionalIdentity{generation: 3}, RCAProvisionalReading{}); ok {
		t.Error("held for another execution")
	}
}

// A level of as many intervals and series as a pass takes is read within its
// time and memory.
func TestRCAProvisionalReadsALevelOfRealisticSize(t *testing.T) {
	b := defaultRCAProvisionalBudget
	if full := uint64(b.MaxSeriesPoints*summaryRecordBytes + defaultRCAProvisionalLimits.points*metricPointBytes + b.MaxSeries*b.MaxSeriesPoints*seriesPointBytes); full >= b.MaxHeapBytes {
		t.Fatalf("the evidence the bounds allow takes %d bytes of %d", full, b.MaxHeapBytes)
	}
	const intervals = 3500
	f := newProvisionalFixture(t)
	for i := range intervals + 1 {
		vusers, checkout := int64(50), 100.0
		if i >= intervals {
			vusers = 100
		}
		if i >= intervals*2/3 {
			checkout = 400
		}
		f.points++
		live := provisionalPoint(f.at(f.points), f.points, vusers, checkout)
		transactions := live.NativeEvidence.Dimensions["transaction"]
		for n := range 90 {
			transactions[fmt.Sprintf("Step %02d", n)] = transactions["Search"]
		}
		f.publishPoint(f.run, live)
	}
	began := time.Now()
	f.readAll()
	took := time.Since(began)
	got := f.get()
	if len(got.Readings) != 1 || got.Readings[0].State != rcaProvisionalReadingState || len(got.Readings[0].Changes) == 0 {
		t.Fatalf("%s: %+v", took, got)
	}
	t.Logf("read in %s", took)
}

func TestRCAProvisionalReadingFitsItsBound(t *testing.T) {
	long := strings.Repeat("réponse \"<x>\" ", 2000)
	r := RCAProvisionalReading{Validity: &RCAProvisionalValidity{Reasons: []string{long}}, MissingEvidence: slices.Repeat([]string{long}, 40)}
	for range maxRCAProvisionalChanges {
		r.Changes = append(r.Changes, RCAProvisionalChange{Title: long})
	}
	for range maxRCAProvisionalExplanations {
		r.PossibleExplanations = append(r.PossibleExplanations, RCAProvisionalExplanation{Title: long, Reasons: slices.Repeat([]string{long}, 40), Evidence: slices.Repeat([]string{long}, 40)})
	}
	got := r.bounded()
	data, err := json.Marshal(got)
	if err != nil || len(data) > maxRCAProvisionalBytes || len(got.Changes) != maxRCAProvisionalChanges {
		t.Fatalf("%d bytes, %d changes, %v", len(data), len(got.Changes), err)
	}
}

// The live tracker ends a level where the archive's rule does, over loads that
// step, drift, pause and go missing, for either kind of load.
func TestRCAProvisionalTrackerFindsTheArchivesLevels(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	type interval struct {
		vusers int64
		rate   float64
		paused bool
		gap    int
	}
	steps := func(spec ...interval) []interval { return spec }
	repeat := func(n int, i interval) []interval { return slices.Repeat([]interval{i}, n) }
	for name, tc := range map[string]struct {
		model     string
		intervals []interval
	}{
		"closed":      {rca.ArrivalClosed, slices.Concat(repeat(20, interval{vusers: 10}), repeat(20, interval{vusers: 20}), repeat(3, interval{vusers: 30}), repeat(15, interval{vusers: 40}), repeat(1, interval{vusers: 1}))},
		"open":        {rca.ArrivalOpen, slices.Concat(repeat(20, interval{vusers: 10, rate: 50}), repeat(20, interval{vusers: 11, rate: 100}), repeat(1, interval{vusers: 11, rate: 5}))},
		"mixed":       {rca.ArrivalMixed, slices.Concat(repeat(20, interval{vusers: 10, rate: 50}), repeat(20, interval{vusers: 10, rate: 100}), repeat(20, interval{vusers: 30, rate: 100}), repeat(1, interval{vusers: 90, rate: 9}))},
		"paused":      {rca.ArrivalClosed, slices.Concat(repeat(20, interval{vusers: 10}), repeat(4, interval{vusers: 10, paused: true}), repeat(20, interval{vusers: 10}), repeat(1, interval{vusers: 50}))},
		"gap":         {rca.ArrivalClosed, slices.Concat(repeat(20, interval{vusers: 10}), steps(interval{vusers: 10, gap: 3}), repeat(20, interval{vusers: 10}), repeat(1, interval{vusers: 50}))},
		"drift":       {rca.ArrivalClosed, slices.Concat(repeat(20, interval{vusers: 100}), repeat(20, interval{vusers: 104}), repeat(20, interval{vusers: 112}), repeat(1, interval{vusers: 5}))},
		"never still": {rca.ArrivalClosed, slices.Concat(repeat(8, interval{vusers: 10}), repeat(8, interval{vusers: 20}), repeat(8, interval{vusers: 30}))},
	} {
		t.Run(name, func(t *testing.T) {
			p := newRCAProvisionalService(nil)
			identity := rcaProvisionalIdentity{started: started.UnixMicro()}
			at, active := started, 0.0
			var summaries []IntervalSummaryRecord
			var read []rca.LoadLevel
			last := time.Time{}
			for _, i := range tc.intervals {
				at = at.Add(time.Duration(i.gap+1) * provisionalWindow)
				if !i.paused {
					active += provisionalWindow.Seconds() * float64(i.gap+1)
				}
				clock := active
				summaries = append(summaries, IntervalSummaryRecord{Timestamp: at, SampleWindowSeconds: 10, ActiveVUsers: i.vusers, TargetTPS: i.rate, ActiveRuntimeSeconds: &clock})
				p.observe(rcaProvisionalSample{id: "r", identity: identity, at: at, window: 10, rate: i.rate, active: active, vusers: i.vusers})
				run := p.runs["r"]
				if run.boundary.end.IsZero() {
					continue
				}
				if level, _, ok := rcaProvisionalLevel(archiveLoadLevels(summaries, started, tc.model), run.boundary.end, last); ok {
					// What it followed is the level the archive finds.
					if followed, _, _, ok := run.boundary.levelAt(started, level.End, tc.model); !ok || followed.Start.Sub(level.Start).Abs() > time.Millisecond || followed.End != level.End || math.Abs(followed.VUsers-level.VUsers)+math.Abs(followed.Rate-level.Rate) > .05*(level.VUsers+level.Rate) {
						t.Errorf("followed %+v, found %+v", followed, level)
					}
					read, last = append(read, level), level.End
				}
				run.boundary, p.queue = rcaProvisionalBoundary{}, nil
			}
			// The last interval ends every level before it.
			want := archiveLoadLevels(summaries, started, tc.model)
			if !reflect.DeepEqual(read, want) && len(read)+len(want) > 0 {
				t.Fatalf("read %+v\nwant %+v", read, want)
			}
			if (name != "never still") != (len(want) > 0) {
				t.Fatalf("levels: %+v", want)
			}
		})
	}
}

// What a level's intervals say live is what the archive of the same intervals
// says of it.
func TestRCAProvisionalSeriesAreTheArchives(t *testing.T) {
	f := newStoredProvisionalFixture(t)
	f.publish(f.run, 60, 50, slowerFrom(40))
	run, ok := f.server.runner.rcaProvisionalSnapshot(provisionalRunID)
	if !ok {
		t.Fatal("not readable")
	}
	var records []IntervalDistributionRecord
	reader, ok := f.server.store.(storage.NativeIntervalEvidenceReader)
	if !ok {
		t.Fatal("the store reads no native evidence")
	}
	if _, err := copyNativeIntervalDistributions(context.Background(), reader, provisionalRunID, func(r IntervalDistributionRecord) error {
		records = append(records, r)
		return nil
	}); err != nil || len(records) != 60 {
		t.Fatalf("%d records, %v", len(records), err)
	}
	archive, manifest := latencyDistributionArchive(t, records)
	manifest.Provenance.ProjectID = storage.DefaultProjectID
	want, _, _, _, err := readTransactionSeries(context.Background(), archive, manifest, rca.NewBudgeter(rca.Budget{}, nil, nil), -1, 3600, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	live := newTransactionCollector(run.manifest(nil), -1, 3600, map[string]bool{}, "")
	run.eachDistribution(f.at(60), func(r IntervalDistributionRecord) bool { live.add(r); return true })
	got, _, _ := live.finish()
	if len(want.list()) == 0 || !reflect.DeepEqual(got.list(), want.list()) {
		t.Fatalf("live %+v\narchive %+v", got.list(), want.list())
	}
}

func provisionalMonitorJob(id, pack string, sequence int64, started time.Time) storage.RunMonitorJob {
	return storage.RunMonitorJob{ID: id, StartedAt: started, NextSequence: sequence, Source: storage.MonitorSource{ID: "source-" + id, Name: "Source " + id, Pack: pack, IntervalSeconds: 10}}
}

func TestRCAProvisionalReadsTheNewestMonitorBatches(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run := rcaProvisionalSnapshot{id: "r", project: "p", started: started}
	monitors := &liveMonitors{evidence: map[string][]analysis.MetricPoint{}}
	value := 1.0
	const batches = 450
	for i := range int64(batches) {
		at := started.Add(time.Duration(i) * provisionalWindow)
		key := "batch-" + strconv.FormatInt(i, 10)
		monitors.evidence[key] = []analysis.MetricPoint{{SchemaVersion: analysis.SchemaVersion, ProjectID: "p", RunID: "r", Source: "source-a", MetricName: "cpu", Kind: analysis.KindGauge, Host: "host-1", Unit: "percent", TimestampUTC: at, Value: &value, Quality: analysis.QualityValid}}
		monitors.receipts = append(monitors.receipts, storage.MonitorBatchReceipt{JobID: "a", Sequence: i, ArtifactKey: key, SampleCount: 1, ReceivedAt: at.Add(time.Second)})
	}
	level := rca.LoadLevel{Start: started.Add(4000 * time.Second), End: started.Add(4400 * time.Second)}
	job := provisionalMonitorJob("a", "host", batches, started)
	points, missing := rcaProvisionalMonitorPoints(context.Background(), run, []storage.RunMonitorJob{job}, level, monitors.sources(), defaultRCAProvisionalLimits)
	if len(missing) != 0 || len(points) != 44 || !points[0].TimestampUTC.Equal(level.Start.Add(-30*time.Second)) || !points[len(points)-1].TimestampUTC.Equal(level.End) {
		t.Fatalf("%d points, missing %q", len(points), missing)
	}
	// Over the limit, out of time or unreadable, a source is named, not cut.
	for want, change := range map[string]func(*rcaProvisionalLimits, *liveMonitors){
		rcaProvisionalSourceLarge:  func(l *rcaProvisionalLimits, _ *liveMonitors) { l.receipts = 10 },
		rcaProvisionalSourceSlow:   func(l *rcaProvisionalLimits, _ *liveMonitors) { l.monitors = 0 },
		rcaProvisionalSourceUnread: func(_ *rcaProvisionalLimits, m *liveMonitors) { m.unreadable = map[string]bool{"batch-430": true} },
	} {
		limits, other := defaultRCAProvisionalLimits, *monitors
		change(&limits, &other)
		points, missing := rcaProvisionalMonitorPoints(context.Background(), run, []storage.RunMonitorJob{job}, level, other.sources(), limits)
		if len(points) != 0 || len(missing) != 1 || missing[0] != "Monitor source Source a: "+want {
			t.Errorf("%s: %d points, %q", want, len(points), missing)
		}
	}
	limits := defaultRCAProvisionalLimits
	limits.points = 20
	if points, missing := rcaProvisionalMonitorPoints(context.Background(), run, []storage.RunMonitorJob{job}, level, monitors.sources(), limits); len(points) != 0 || len(missing) != 1 {
		t.Errorf("over the point limit: %d points, %q", len(points), missing)
	}
}

// A collection that fails sends no batch at all, so only the source can be named.
func TestRCAProvisionalNamesASourceThatGaveNothing(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run := rcaProvisionalSnapshot{id: "r", project: "p", started: started}
	level := rca.LoadLevel{Start: started.Add(10 * time.Minute), End: started.Add(14 * time.Minute)}
	const provider = monitorprovider.PackPrometheusQuery
	value := 1.0
	for name, tc := range map[string]struct {
		pack   string
		at     []int // seconds from the level's start
		bucket int   // seconds, of a provider's points
		silent bool
	}{
		"failed before the level":              {"linux-hosts", []int{-300, -200, -100}, 0, true},
		"failed as the level settled":          {"linux-hosts", []int{-40, -20}, 0, true},
		"never delivered":                      {"linux-hosts", nil, 0, true},
		"one sample in the level":              {"linux-hosts", []int{-40, 40}, 0, false},
		"only after the level":                 {"linux-hosts", []int{241}, 0, true},
		"cloud minute reaches in":              {"cloudwatch", []int{-80, -20}, 0, false},
		"cloud minute ends at the start":       {"cloudwatch", []int{-60}, 0, true},
		"azure minute reaches in":              {"azure-monitor", []int{-20}, 0, false},
		"provider with earlier points only":    {provider, []int{-120, -60}, 60, true},
		"provider's bucket reaches in":         {provider, []int{-10}, 300, false},
		"provider that never gave a point":     {provider, nil, 0, true},
		"provider with a point in the level":   {provider, []int{60}, 60, false},
		"provider's reading before the level":  {provider, []int{-10}, 0, true},
		"provider's points are after it alone": {provider, []int{300}, 60, true},
	} {
		t.Run(name, func(t *testing.T) {
			monitors := &liveMonitors{evidence: map[string][]analysis.MetricPoint{}, provider: map[string][]analysis.MetricPoint{}}
			for i, seconds := range tc.at {
				at := level.Start.Add(time.Duration(seconds) * time.Second)
				point := analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: "p", RunID: "r", Source: "source-a", MetricName: "cpu", Kind: analysis.KindGauge, Host: "host-1", Unit: "percent", TimestampUTC: at, Value: &value, Quality: analysis.QualityValid}
				if tc.pack == provider {
					point.Provider = &analysis.ProviderMeasurement{Name: "prometheus", MetricID: "cpu"}
					if tc.bucket > 0 {
						point.Provider.BucketStart, point.Provider.BucketEnd = at, at.Add(time.Duration(tc.bucket)*time.Second)
					}
					monitors.provider["source-a"] = append(monitors.provider["source-a"], point)
					continue
				}
				key := "batch-" + strconv.Itoa(i)
				monitors.evidence[key] = []analysis.MetricPoint{point}
				monitors.receipts = append(monitors.receipts, storage.MonitorBatchReceipt{JobID: "a", Sequence: int64(i), ArtifactKey: key, SampleCount: 1, ReceivedAt: at.Add(time.Second)})
			}
			job := provisionalMonitorJob("a", tc.pack, int64(len(monitors.receipts)), started)
			_, missing := rcaProvisionalMonitorPoints(context.Background(), run, []storage.RunMonitorJob{job}, level, monitors.sources(), defaultRCAProvisionalLimits)
			var want []string
			if tc.silent {
				want = []string{"Monitor sources from which nothing was read for this level: Source a"}
			}
			if !slices.Equal(missing, want) {
				t.Fatalf("missing %q, want %q", missing, want)
			}
		})
	}
	// Many of them take one line, so they do not crowd out what else is missing.
	var jobs []storage.RunMonitorJob
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		jobs = append(jobs, provisionalMonitorJob(id, "linux-hosts", 0, started))
	}
	_, missing := rcaProvisionalMonitorPoints(context.Background(), run, jobs, level, (&liveMonitors{}).sources(), defaultRCAProvisionalLimits)
	if len(missing) != 1 || !strings.HasSuffix(missing[0], ": Source a, Source b, Source c, 2 more") {
		t.Fatalf("%q", missing)
	}
}

// A source that gives only events, logs or traces never has a metric point, so it is
// not silent for lacking one. One that is to give any metric still is.
func TestRCAProvisionalEventSourceIsNotSilent(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run := rcaProvisionalSnapshot{id: "r", project: "p", started: started}
	level := rca.LoadLevel{Start: started.Add(10 * time.Minute), End: started.Add(14 * time.Minute)}
	for name, tc := range map[string]struct {
		source storage.MonitorSource
		silent bool
	}{
		"kubernetes":            {storage.MonitorSource{Pack: monitorprovider.PackKubernetes, Kubernetes: &storage.KubernetesSelection{Namespaces: []string{"shop"}}}, false},
		"elastic logs":          {storage.MonitorSource{Pack: monitorprovider.PackElastic, Elastic: &elastic.Selection{Logs: true, Errors: true, Queries: []elastic.Query{{Name: "slow", Kind: "log"}}}}, false},
		"elastic metric":        {storage.MonitorSource{Pack: monitorprovider.PackElastic, Elastic: &elastic.Selection{Logs: true, Metrics: []elastic.MetricSelection{{Name: "cpu"}}}}, true},
		"elastic health":        {storage.MonitorSource{Pack: monitorprovider.PackElastic, Elastic: &elastic.Selection{ClusterHealth: true}}, true},
		"elastic query":         {storage.MonitorSource{Pack: monitorprovider.PackElasticQuery, ElasticQuery: &storage.ElasticQuerySelection{}}, true},
		"log analytics":         {storage.MonitorSource{Pack: monitorprovider.PackLogAnalytics, LogAnalytics: &storage.LogAnalyticsSelection{}}, true},
		"dynatrace problems":    {storage.MonitorSource{Pack: monitorprovider.PackDynatrace, Dynatrace: &dynatrace.Selection{Problems: true, Grail: []dynatrace.GrailQuery{{Name: "errors", Kind: "log"}}}}, false},
		"dynatrace metric":      {storage.MonitorSource{Pack: monitorprovider.PackDynatrace, Dynatrace: &dynatrace.Selection{Problems: true, Metrics: []dynatrace.MetricSelection{{Name: "cpu"}}}}, true},
		"dynatrace grail value": {storage.MonitorSource{Pack: monitorprovider.PackDynatrace, Dynatrace: &dynatrace.Selection{Grail: []dynatrace.GrailQuery{{Name: "cpu", Kind: "metric"}}}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			tc.source.ID, tc.source.Name = "source-a", "Source a"
			job := storage.RunMonitorJob{ID: "a", StartedAt: started, NextSequence: 1, Source: tc.source}
			_, missing := rcaProvisionalMonitorPoints(context.Background(), run, []storage.RunMonitorJob{job}, level, (&liveMonitors{}).sources(), defaultRCAProvisionalLimits)
			var want []string
			if tc.silent {
				want = []string{rcaProvisionalSourcesSilent + "Source a"}
			}
			if !slices.Equal(missing, want) {
				t.Fatalf("missing %q, want %q", missing, want)
			}
		})
	}
}

// A healthy counter polled every two minutes has one sample in a short level, and its
// only rate is timed before it.
func TestRCAProvisionalSlowCounterIsMeasured(t *testing.T) {
	f := newProvisionalFixture(t)
	f.publish(f.run, 20, 100, steadyCheckout)
	f.publish(f.run, 1, 10, steadyCheckout)
	run, ok := f.server.runner.rcaProvisionalSnapshot(provisionalRunID)
	if !ok {
		t.Fatal("not readable")
	}
	summaries := run.summaries()
	level, levels, ok := rcaProvisionalLevel(archiveLoadLevels(summaries, run.started, archiveArrivalModel(run.workload)), f.at(20), time.Time{})
	if !ok {
		t.Fatal("no level")
	}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{provisionalMonitorJob("a", "linux-hosts", 3, run.started)}, evidence: map[string][]analysis.MetricPoint{}}
	monitors.jobs[0].Source.IntervalSeconds = 120
	for i := range 3 {
		at, key, value := level.Start.Add(time.Duration(i*120-20)*time.Second), "batch-"+strconv.Itoa(i), float64(1000+100*i)
		monitors.evidence[key] = []analysis.MetricPoint{{SchemaVersion: analysis.SchemaVersion, ProjectID: run.project, RunID: run.id, Source: "source-a", MetricName: "disk_read_bytes", Kind: analysis.KindCounter, Host: "host-1", Unit: "bytes", TimestampUTC: at, Value: &value, Quality: analysis.QualityValid}}
		monitors.receipts = append(monitors.receipts, storage.MonitorBatchReceipt{JobID: "a", Sequence: int64(i), ArtifactKey: key, SampleCount: 1, ReceivedAt: at.Add(time.Second)})
	}
	use := &rcaProvisionalUse{}
	budgeter := rca.NewBudgeter(f.service.budget, nil, use.bytes)
	input, missing := rcaProvisionalInput(context.Background(), run, summaries, level, levels, monitors.sources(), nil, defaultRCAProvisionalLimits, f.service.budget, budgeter, use)
	rated := false
	for i := range input.Detection.Series {
		if s := &input.Detection.Series[i]; strings.HasPrefix(s.ID, "monitor/") {
			s.Role = rca.RoleCause // whatever this metric is known as
			rated = s.Observation == rca.ObservationInterval && len(s.Points) == 1 && s.Points[0].At.Before(level.Start)
		}
	}
	if !rated {
		t.Fatalf("level %+v, series %+v", level, input.Detection.Series)
	}
	reading := rcaProvisionalReading(run, input, rca.AnalyzeProvisional(input, rca.DefaultParams, budgeter), missing, time.Now())
	if reading.State == rcaProvisionalSkipped || !slices.ContainsFunc(reading.MissingEvidence, func(text string) bool { return strings.HasPrefix(text, rcaProvisionalUnjudgedIs) }) {
		t.Fatalf("%s, missing %q", reading.State, reading.MissingEvidence)
	}
	for _, text := range reading.MissingEvidence {
		if strings.HasPrefix(text, rcaProvisionalUnmeasured) || strings.HasPrefix(text, rcaProvisionalSourcesSilent) {
			t.Errorf("%q", text)
		}
	}
}

func TestRCAProvisionalGeneratorSamplesOfADistributedRun(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	run := rcaProvisionalSnapshot{started: started}
	sample := func(target string, at int, cpu float64) *GeneratorResourceSnapshot {
		return &GeneratorResourceSnapshot{Target: target, Timestamp: started.Add(time.Duration(at) * time.Second), Resources: &engine.SystemResources{CPUProcessPct: cpu}}
	}
	for i := 1; i <= 4; i++ {
		// The second generator reports half as often, so its sample repeats.
		run.history = append(run.history, &LiveMetrics{Timestamp: started.Add(time.Duration(i) * time.Second), Resources: &engine.SystemResources{CPUProcessPct: math.NaN()},
			GeneratorResources: map[string]*GeneratorResourceSnapshot{"gen-1": sample("gen-1", i, 10), "gen-2": sample("gen-2", i/2*2, 20)}})
	}
	got := run.resources(started.Add(3 * time.Second))
	counts := map[string]int{}
	for _, r := range got {
		counts[r.Generator]++
	}
	if len(got) != 5 || counts["gen-1"] != 3 || counts["gen-2"] != 2 {
		t.Fatalf("%v", counts)
	}
}

// provisionalMention is any name of the feature.
var provisionalMention = regexp.MustCompile(`(?i)rca_?provisional|AnalyzeProvisional|Provisional(Input|Result|OverBudget|NoEvidence)|root_cause_provisional|provisional-analysis|provisionalIdentity|ReasonProvisional`)

// Nothing provisional may reach what stops, judges, checks, notifies, stores or
// exports. Only the feature's own files may name it, and beside them the lines
// that feed it, start and stop it and route to it, each listed here: a new
// reader of a reading fails this test.
func TestRCAProvisionalIsNamedNowhereElse(t *testing.T) {
	own := map[string]bool{"pkg/api/rca_provisional.go": true, "pkg/api/rca_provisional_evidence.go": true, "pkg/rca/provisional.go": true}
	allowed := map[string][]string{
		"pkg/api/metrics.go": {
			"provisionalIdentity := rcaProvisionalIdentityOf(test)",
			"tr.observeRCAProvisionalLoad(testID, provisionalIdentity, publishedLive)",
		},
		"pkg/api/runner.go": {
			"// rcaProvisionalObserver sees the load of each published interval (display",
			"// only; see rca_provisional.go); nil on a controller that serves no viewers.",
			"rcaProvisionalObserver atomic.Pointer[func(rcaProvisionalSample)]",
		},
		"pkg/api/server.go": {
			"// Provisional readings of runs in progress (rca_provisional.go).",
			"rcaProvisional       *rcaProvisionalService",
			"rcaProvisionalCancel context.CancelFunc",
			"s.rcaProvisional = newRCAProvisionalService(s)",
			"s.startRCAProvisionalWorker()",
			"&s.rcaProvisionalCancel,",
			`s.mux.Handle("GET /api/v1/tests/{id}/provisional-analysis", cors(log(s.withOwnerRouting("GET /api/v1/tests/{id}/provisional-analysis", auth(http.HandlerFunc(s.handleGetRCAProvisional))))))`,
		},
		"pkg/api/route_classes.go": {
			`"GET /api/v1/tests/{id}/provisional-analysis":              {Class: routeClassTestOwner, AuthProfile: routeAuthGeneric, TerminalPolicy: terminalTestPreferSlotFallbackLocal},`,
		},
	}
	// Descriptions of the API, generated from the route and its types.
	generated := []string{"pkg/api/apidocs/", "pkg/api/swagger", "pkg/api/openapi", "pkg/api/static/", "api/"}
	root := filepath.Join("..", "..")
	found := map[string][]string{}
	for _, dir := range []string{"pkg", "cmd", "api", "desktop", "mcp", "runners", "scripts"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "node_modules" || entry.Name() == "testdata" || strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !slices.Contains([]string{".go", ".py", ".sh", ".js", ".mjs", ".ts"}, filepath.Ext(path)) || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			name := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
			if own[name] || slices.ContainsFunc(generated, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(data), "\n") {
				if provisionalMention.MatchString(line) {
					found[name] = append(found[name], strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, lines := range found {
		for _, line := range lines {
			if !slices.Contains(allowed[name], line) {
				t.Errorf("%s names a provisional reading: %s", name, line)
			}
		}
	}
	for name, lines := range allowed {
		for _, line := range lines {
			if !slices.Contains(found[name], line) {
				t.Errorf("%s no longer has: %s", name, line)
			}
		}
	}
}

// The feature's own files call nothing that stops, judges, notifies, stores,
// critiques or exports.
func TestRCAProvisionalCallsNothingThatActs(t *testing.T) {
	acts := regexp.MustCompile(`(?i)^(save|create|update|delete|put|append(run|audit)|record|persist|complete|claim|enqueue|queue|stop|cancel(run|test)|abort|notify|wake|dispatch|publish|cache|export|finaliz|ensure|critique|narrat|evaluate|audit|broadcast)|notification|critique|verdictfor|githubcheck|breach`)
	// A ticker's Stop and the deletion from maps and slices of its own, and the
	// one message to the run's viewers.
	allowed := map[string]bool{"BroadcastScopedJSON": true, "Stop": true, "delete": true, "DeleteFunc": true}
	for _, name := range []string{"rca_provisional.go", "rca_provisional_evidence.go", "../rca/provisional.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			called := ""
			switch f := call.Fun.(type) {
			case *ast.Ident:
				called = f.Name
			case *ast.SelectorExpr:
				called = f.Sel.Name
			}
			if acts.MatchString(called) && !allowed[called] {
				t.Errorf("%s calls %s", name, called)
			}
			return true
		})
	}
}

// No reading can be stored, archived, judged or exported inside something else:
// none of these can hold one.
func TestRCAProvisionalTypesAreUnreachable(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(path string, typ reflect.Type)
	walk = func(path string, typ reflect.Type) {
		// The runner and the server own the feature; they are not data.
		if seen[typ] || typ == reflect.TypeFor[TestRunner]() || typ == reflect.TypeFor[Server]() {
			return
		}
		seen[typ] = true
		if strings.Contains(typ.Name(), "RCAProvisional") || strings.Contains(typ.Name(), "rcaProvisional") || typ == reflect.TypeFor[rca.ProvisionalResult]() || typ == reflect.TypeFor[rca.ProvisionalInput]() {
			t.Errorf("%s holds %s", path, typ)
			return
		}
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
			walk(path, typ.Elem())
		case reflect.Map:
			walk(path, typ.Key())
			walk(path, typ.Elem())
		case reflect.Struct:
			for i := range typ.NumField() {
				walk(path+"."+typ.Field(i).Name, typ.Field(i).Type)
			}
		}
	}
	for _, typ := range []reflect.Type{
		reflect.TypeFor[LiveMetrics](), reflect.TypeFor[ManagedTest](), reflect.TypeFor[RunLiveStateSnapshot](), reflect.TypeFor[IntervalSummaryRecord](), reflect.TypeFor[RunArchiveManifest](),
		reflect.TypeFor[RCABundle](), reflect.TypeFor[RCAAnalysisResponse](), reflect.TypeFor[rca.Assessment](), reflect.TypeFor[ReportRootCause](), reflect.TypeFor[SLABreachReport](), reflect.TypeFor[ciRunResponse](),
		reflect.TypeFor[storage.TestRecord](), reflect.TypeFor[storage.RCAAnalysis](), reflect.TypeFor[runArtifacts](), reflect.TypeFor[notificationDispatcher](),
	} {
		walk(typ.String(), typ)
	}
	if len(seen) < 100 {
		t.Fatalf("only %d types were looked at", len(seen))
	}
}

// cut drops all but the latest intervals of the run's history, as its bounds do.
func (f *provisionalFixture) cut(keep int) {
	f.set(func(run *ManagedTest) { trimManagedTestHistoryToLimits(run, keep, maxManagedTestHistoryBytes) })
}

// A level longer than the history held is said to be cut, with its true start,
// and never to be one in which nothing changed.
func TestRCAProvisionalLevelLongerThanTheHistory(t *testing.T) {
	for name, tc := range map[string]struct {
		slowFrom, keep int
		read           bool
	}{
		"slow since before what is held": {100, 150, false},
		"slowed within what is held":     {250, 150, true},
		"hardly any of it held":          {100, 5, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProvisionalFixture(t)
			f.publish(f.run, 300, 50, slowerFrom(tc.slowFrom))
			f.publish(f.run, 1, 100, slowerFrom(tc.slowFrom))
			f.cut(tc.keep)
			f.readAll()
			got := f.get()
			if len(got.Readings) != 1 {
				t.Fatalf("%+v", got)
			}
			r := got.Readings[0]
			if !r.Level.Start.Equal(f.at(3)) || !r.Level.End.Equal(f.at(300)) || r.Level.VUsers != 50 || r.Level.Label != "50 VUsers" {
				t.Errorf("level %+v", r.Level)
			}
			if !tc.read {
				if r.State != rcaProvisionalSkipped || r.SkippedReason != rcaProvisionalStartGone || r.Validity != nil || r.Level.ReadFrom != nil || len(r.MissingEvidence) == 0 {
					t.Fatalf("%+v", r)
				}
				return
			}
			if r.State != rcaProvisionalReadingState || r.Level.ReadFrom == nil || !r.Level.ReadFrom.After(f.at(151)) || len(r.Changes) == 0 {
				t.Fatalf("%+v", r)
			}
			// The part that was not read may not have carried its load.
			if r.Validity == nil || r.Validity.Verdict != rca.ValidityUnknown || !slices.ContainsFunc(r.MissingEvidence, func(text string) bool { return strings.Contains(text, "carry the level's first part") }) {
				t.Fatalf("validity %+v, missing %q", r.Validity, r.MissingEvidence)
			}
		})
	}
	// History cut before the level began says nothing of the level.
	f := newProvisionalFixture(t)
	f.publish(f.run, 60, 50, steadyCheckout)
	f.publish(f.run, 60, 100, steadyCheckout)
	f.publish(f.run, 1, 10, steadyCheckout)
	f.cut(70)
	f.readAll()
	if got := f.get(); len(got.Readings) != 1 || got.Readings[0].State != rcaProvisionalNothingFound || got.Readings[0].Level.ReadFrom != nil || !got.Readings[0].Level.Start.Equal(f.at(63)) {
		t.Fatalf("%+v", got)
	}
}

// A level with too few intervals to judge, or nothing to judge, is not one in
// which nothing changed.
func TestRCAProvisionalLevelThatCouldNotBeJudged(t *testing.T) {
	for name, publish := range map[string]func(*provisionalFixture){
		"a 20x slowdown in a level of a few long intervals": func(f *provisionalFixture) {
			f.publish(f.run, 12, 50, func(i int) float64 {
				if i > 8 {
					return 2000
				}
				return 100
			})
		},
		"no evidence of transactions or generators": func(f *provisionalFixture) {
			for range 60 {
				f.points++
				live := provisionalPoint(f.at(f.points), f.points, 50, 100)
				live.NativeEvidence, live.Resources = nil, nil
				f.publishPoint(f.run, live)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProvisionalFixture(t)
			publish(f)
			f.publish(f.run, 1, 100, steadyCheckout)
			f.readAll()
			got := f.get()
			if len(got.Readings) != 1 || got.Readings[0].State != rcaProvisionalSkipped || got.Readings[0].SkippedReason != rcaProvisionalTooLittle {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// A collector is read back to the level's start only, so one that stopped giving
// values under load is not said to have given none in the whole run.
func TestRCAProvisionalSourceThatBrokeInTheLevel(t *testing.T) {
	f := newProvisionalFixture(t)
	f.publish(f.run, 60, 100, steadyCheckout)
	f.publish(f.run, 60, 200, steadyCheckout)
	f.publish(f.run, 1, 10, steadyCheckout)
	run, ok := f.server.runner.rcaProvisionalSnapshot(provisionalRunID)
	if !ok {
		t.Fatal("not readable")
	}
	summaries := run.summaries()
	level, levels, ok := rcaProvisionalLevel(archiveLoadLevels(summaries, run.started, archiveArrivalModel(run.workload)), f.at(120), time.Time{})
	if !ok || level.VUsers != 200 || len(levels) != 2 {
		t.Fatalf("level %+v of %+v", level, levels)
	}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{provisionalMonitorJob("a", "linux-hosts", 120, run.started)}, evidence: map[string][]analysis.MetricPoint{}}
	value := 30.0
	for i := range 120 {
		at, key := f.at(i+1), "batch-"+strconv.Itoa(i)
		point := analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: run.project, RunID: run.id, Source: "source-a", MetricName: "cpu", Kind: analysis.KindGauge, Host: "host-1", Unit: "percent", TimestampUTC: at, Value: &value, Quality: analysis.QualityValid}
		if i >= 60 {
			point.Value, point.Quality = nil, analysis.QualityMissing
		}
		monitors.evidence[key] = []analysis.MetricPoint{point}
		monitors.receipts = append(monitors.receipts, storage.MonitorBatchReceipt{JobID: "a", Sequence: int64(i), ArtifactKey: key, SampleCount: 1, ReceivedAt: at.Add(time.Second)})
	}
	use := &rcaProvisionalUse{}
	budgeter := rca.NewBudgeter(f.service.budget, nil, use.bytes)
	input, missing := rcaProvisionalInput(context.Background(), run, summaries, level, levels, monitors.sources(), nil, defaultRCAProvisionalLimits, f.service.budget, budgeter, use)
	reading := rcaProvisionalReading(run, input, rca.AnalyzeProvisional(input, rca.DefaultParams, budgeter), missing, time.Now())
	said := slices.DeleteFunc(slices.Clone(reading.MissingEvidence), func(text string) bool { return !strings.Contains(strings.ToLower(text), "cpu") })
	if len(said) != 1 || !strings.HasPrefix(said[0], "No usable value in what was read of this level: ") {
		t.Fatalf("%q", reading.MissingEvidence)
	}
	for _, text := range reading.MissingEvidence {
		if strings.Contains(text, "in this run") || strings.Contains(text, "so far") {
			t.Errorf("claims more than was read: %q", text)
		}
	}
}

// A provider series of more places than one names says so here too.
func TestRCAProvisionalBoundsTheNodesOfASeries(t *testing.T) {
	f := newProvisionalFixture(t)
	f.publish(f.run, 60, 100, steadyCheckout)
	f.publish(f.run, 1, 10, steadyCheckout)
	run, ok := f.server.runner.rcaProvisionalSnapshot(provisionalRunID)
	if !ok {
		t.Fatal("not readable")
	}
	summaries := run.summaries()
	level, levels, ok := rcaProvisionalLevel(archiveLoadLevels(summaries, run.started, archiveArrivalModel(run.workload)), f.at(60), time.Time{})
	if !ok {
		t.Fatal("no level")
	}
	entities := map[string]string{}
	for i := range maxProviderSeriesNodes + 8 {
		entities[fmt.Sprintf("dt.entity.service.%d", i)] = fmt.Sprintf("SERVICE-%d", i)
	}
	monitors := &liveMonitors{jobs: []storage.RunMonitorJob{provisionalMonitorJob("a", monitorprovider.PackPrometheusQuery, 0, run.started)}, provider: map[string][]analysis.MetricPoint{}}
	value := 30.0
	for i := range 60 {
		at := f.at(i + 1)
		monitors.provider["source-a"] = append(monitors.provider["source-a"], analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: run.project, RunID: run.id, Source: "source-a", MetricName: "cpu", Kind: analysis.KindGauge, Unit: "percent", TimestampUTC: at, Value: &value, Quality: analysis.QualityValid,
			Provider: &analysis.ProviderMeasurement{Name: "prometheus", MetricID: "cpu", EntityIDs: entities}})
	}
	use := &rcaProvisionalUse{}
	input, missing := rcaProvisionalInput(context.Background(), run, summaries, level, levels, monitors.sources(), nil, defaultRCAProvisionalLimits, f.service.budget, rca.NewBudgeter(f.service.budget, nil, use.bytes), use)
	most := 0
	for _, s := range input.Detection.Series {
		most = max(most, len(s.Nodes))
	}
	if most != maxProviderSeriesNodes || !slices.ContainsFunc(missing, func(text string) bool { return strings.HasPrefix(text, "Run graph cut short: 1 provider series") }) {
		t.Fatalf("%d nodes, %q", most, missing)
	}
}

func TestRCAProvisionalNamesWhatWasNotJudged(t *testing.T) {
	result := rca.ProvisionalResult{
		Unjudged:    []string{"transaction/Checkout/p95_ms", "transaction/Search/p95_ms", "transaction/Pay/p95_ms", "transaction/Login/p95_ms", "monitor/dynatrace/src/cpu/abc"},
		Unmeasured:  []string{"transaction/Chat/ttft_p95_ms"},
		Limitations: []rca.Limitation{{Code: rca.LimitationSeriesCoarsened, Detail: "2 series were longer than their point budget"}, {Code: rca.LimitationInsufficientBaseline, Detail: "said by name"}},
	}
	reading := rcaProvisionalReading(rcaProvisionalSnapshot{}, rca.ProvisionalInput{}, result, []string{"a source"}, time.Now())
	want := append(slices.Clone(rcaProvisionalAlwaysMissing), rcaProvisionalUnjudgedIs+"Checkout · p95 latency, Search · p95 latency, Pay · p95 latency, 2 more", rcaProvisionalUnmeasured+rcaSeriesTitle("transaction/Chat/ttft_p95_ms"), rcaLimitationText(result.Limitations[0]), "a source")
	if !slices.Equal(reading.MissingEvidence, want) {
		t.Fatalf("%q", reading.MissingEvidence)
	}
	if !slices.ContainsFunc(want, func(text string) bool { return strings.Contains(text, "came with the load step") }) {
		t.Error("a change that came with the load step is not said to be missed")
	}
	assertNoRootCause(t, reading)
}

// Which change was first is only said when the evidence tells, and a change that
// is no step is not said to be one.
func TestRCAProvisionalChangesSayHowSureTheyAre(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 3, 0, 0, time.UTC)
	change := func(id string, after, uncertainty time.Duration, pattern string, effect float64) rca.Anomaly {
		return rca.Anomaly{ID: id, Series: "transaction/" + id + "/p95_ms", Role: rca.RoleSymptom, Unit: "ms", Direction: rca.DirectionIncrease, Pattern: pattern, Effect: effect, Onset: at.Add(after), OnsetUncertainty: uncertainty}
	}
	read := func(changes ...rca.Anomaly) RCAProvisionalReading {
		return rcaProvisionalReading(rcaProvisionalSnapshot{}, rca.ProvisionalInput{}, rca.ProvisionalResult{Changes: changes}, nil, at)
	}
	got := read(change("CPU", 0, time.Minute, "", 40), change("Checkout", 20*time.Second, time.Second, "", 300), change("Search", 3*time.Minute, time.Second, "", 10))
	if !got.OrderUnclear || !got.Changes[0].MayBeFirst || !got.Changes[1].MayBeFirst || got.Changes[2].MayBeFirst || got.Changes[0].OnsetUncertaintyMs != 60_000 {
		t.Errorf("%+v", got)
	}
	if got := read(change("CPU", 0, time.Second, "", 40), change("Checkout", 20*time.Second, time.Second, "", 300)); got.OrderUnclear || !got.Changes[0].MayBeFirst || got.Changes[1].MayBeFirst {
		t.Errorf("%+v", got)
	}
	// One left out of the list may have been first too.
	many := []rca.Anomaly{}
	for i := range maxRCAProvisionalChanges {
		many = append(many, change(strconv.Itoa(i), time.Duration(i)*10*time.Second, time.Second, "", 1))
	}
	if got := read(append(many, change("late", time.Minute, 2*time.Minute, "", 1))...); !got.OrderUnclear || got.MoreChanges != 1 {
		t.Errorf("%+v", got)
	}
	got = read(change("A", 0, 0, rca.PatternDispersion, -40), change("B", 0, 0, rca.PatternTail, 40), change("C", 0, 0, rca.PatternBursts, 40), change("D", 0, 0, "", 40))
	for i, want := range []RCAProvisionalChange{{Pattern: rca.PatternDispersion, Amount: "+40 ms spread"}, {Pattern: rca.PatternTail, Amount: "+40 ms"}, {Pattern: rca.PatternBursts, Amount: "+40 ms"}, {Amount: "+40 ms"}} {
		if c := got.Changes[i]; c.Pattern != want.Pattern || c.Amount != want.Amount {
			t.Errorf("%+v, want %+v", c, want)
		}
	}
}

// What an archive would tell of a level's validity and a run in progress cannot
// is said, and keeps the level from being called valid, or invalid for it.
func TestRCAProvisionalValidityOfWhatIsNotMeasured(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	level := rca.LoadLevel{Start: started.Add(30 * time.Second), End: started.Add(200 * time.Second), VUsers: 50}
	judge := func(change func(*rcaProvisionalSnapshot, []IntervalSummaryRecord)) (rca.Validity, []string) {
		run := rcaProvisionalSnapshot{id: "r", project: "p", started: started}
		var summaries []IntervalSummaryRecord
		var resources []ResourceSample
		for i := 1; i <= 20; i++ {
			at := started.Add(time.Duration(i) * provisionalWindow)
			summaries = append(summaries, IntervalSummaryRecord{Timestamp: at, SampleWindowSeconds: 10, ActiveVUsers: 50, TotalTx: 200, Telemetry: &TelemetryHealth{DroppedResultsAvailable: true}})
			resources = append(resources, ResourceSample{Timestamp: at, CPUProcessPct: 20})
		}
		change(&run, summaries)
		input, missing := rcaProvisionalValidity(run, run.manifest(nil), level, summaries, resources)
		input.SteadyLevels = []rca.TimeRange{{Start: level.Start, End: level.End}}
		return rca.AssessValidity(input, rca.DefaultValidityRules), missing
	}
	dropFrom := func(from int) func(*rcaProvisionalSnapshot, []IntervalSummaryRecord) {
		return func(_ *rcaProvisionalSnapshot, summaries []IntervalSummaryRecord) {
			for i := from; i < len(summaries); i++ {
				summaries[i].Telemetry.DroppedResults = 1
			}
		}
	}
	for name, tc := range map[string]struct {
		change  func(*rcaProvisionalSnapshot, []IntervalSummaryRecord)
		verdict string
		missing int
	}{
		"nothing amiss":                      {func(*rcaProvisionalSnapshot, []IntervalSummaryRecord) {}, rca.ValidityValid, 0},
		"one of thousands of results lost":   {dropFrom(10), rca.ValidityUnknown, 1},
		"results lost before the level":      {dropFrom(0), rca.ValidityValid, 0},
		"device sessions nobody has counted": {func(run *rcaProvisionalSnapshot, _ []IntervalSummaryRecord) { run.devices = true }, rca.ValidityUnknown, 1},
		"a live table that held VUsers back": {func(run *rcaProvisionalSnapshot, _ []IntervalSummaryRecord) {
			run.tables = []RunArchiveLiveTableSummary{{TableID: "t", Observations: &livetable.Observations{Version: 1, Throttled: 1, Events: []livetable.ObservationEvent{{Kind: "capacity_rejection", First: level.Start, Last: level.Start, Count: 1}}}}}
		}, rca.ValiditySuspect, 0},
		"a live table that held VUsers back at an unknown time": {func(run *rcaProvisionalSnapshot, _ []IntervalSummaryRecord) {
			run.tables = []RunArchiveLiveTableSummary{{TableID: "t", Observations: &livetable.Observations{Version: 1, Throttled: 3}}}
		}, rca.ValidityUnknown, 1},
		"a live table that held VUsers back before the level": {func(run *rcaProvisionalSnapshot, _ []IntervalSummaryRecord) {
			run.tables = []RunArchiveLiveTableSummary{{TableID: "t", Observations: &livetable.Observations{Version: 1, Throttled: 1, Events: []livetable.ObservationEvent{{Kind: "capacity_rejection", First: started, Last: started, Count: 1}}}}}
		}, rca.ValidityValid, 0},
	} {
		if got, missing := judge(tc.change); got.Verdict != tc.verdict || len(missing) != tc.missing {
			t.Errorf("%s: %s %q, missing %q", name, got.Verdict, got.Reasons, missing)
		}
	}
}

// A live table's counters are of the whole run, so a level is only doubted for
// what its events place in it, or cannot place outside it.
func TestRCAProvisionalLiveTablesAreJudgedOnTheLevel(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	at := func(seconds int) time.Time { return started.Add(time.Duration(seconds) * time.Second) }
	level := rca.LoadLevel{Start: at(300), End: at(600), VUsers: 100}
	event := func(kind string, first, last int, count uint64) livetable.ObservationEvent {
		return livetable.ObservationEvent{Kind: kind, First: at(first), Last: at(last), Count: count}
	}
	const rejected, lost, lostPop, gap = "capacity_rejection", "unknown_outcome", "unknown_pop_attempt", "recovery_observation_gap"
	const within, untimed, unobserved = "within", "untimed", "unobserved"
	for name, tc := range map[string]struct {
		observed livetable.Observations
		want     []string
	}{
		"nothing":                              {livetable.Observations{WaitCount: 9, EmptyOutcomes: 4}, nil},
		"rejected in an earlier level":         {livetable.Observations{Throttled: 1, Events: []livetable.ObservationEvent{event(rejected, 100, 100, 1)}}, nil},
		"rejected in the ramp":                 {livetable.Observations{Throttled: 5, Events: []livetable.ObservationEvent{event(rejected, 280, 299, 5)}}, nil},
		"rejected after the level":             {livetable.Observations{Throttled: 1, Events: []livetable.ObservationEvent{event(rejected, 601, 601, 1)}}, nil},
		"once before and once after":           {livetable.Observations{Throttled: 2, Events: []livetable.ObservationEvent{event(rejected, 100, 700, 2)}}, nil},
		"before, after and perhaps in between": {livetable.Observations{Throttled: 3, Events: []livetable.ObservationEvent{event(rejected, 100, 700, 3)}}, []string{untimed}},
		"rejected in the level":                {livetable.Observations{Throttled: 1, Events: []livetable.ObservationEvent{event(rejected, 400, 400, 1)}}, []string{within}},
		"from before into the level":           {livetable.Observations{Throttled: 2, Events: []livetable.ObservationEvent{event(rejected, 100, 400, 2)}}, []string{within}},
		"outcome lost in the level":            {livetable.Observations{UnknownOutcomes: 1, Events: []livetable.ObservationEvent{event(lost, 400, 400, 1)}}, []string{within}},
		"pop lost before the level":            {livetable.Observations{UnknownOutcomes: 1, UnknownPopAttempts: 1, Events: []livetable.ObservationEvent{event(lostPop, 100, 100, 1)}}, nil},
		"dropped events, all before the level": {livetable.Observations{Throttled: 7, EmptyOutcomes: 9, DroppedEvents: 3, Events: []livetable.ObservationEvent{event("empty", 200, 700, 4)}}, nil},
		"dropped events, perhaps in the level": {livetable.Observations{Throttled: 7, EmptyOutcomes: 9, DroppedEvents: 3, Events: []livetable.ObservationEvent{event("empty", 500, 700, 4)}}, []string{untimed}},
		"restored before the level":            {livetable.Observations{Incomplete: true, RecoveryGaps: 1, Events: []livetable.ObservationEvent{event(gap, 100, 200, 1)}}, nil},
		"restored in the level":                {livetable.Observations{Incomplete: true, RecoveryGaps: 1, Events: []livetable.ObservationEvent{event(gap, 200, 400, 1)}}, []string{unobserved}},
		"restored without older observations":  {livetable.Observations{Incomplete: true, RecoveryGaps: 1, Events: []livetable.ObservationEvent{event(gap, 700, 700, 1)}}, []string{unobserved}},
	} {
		tc.observed.Version = 1
		in, when, lacking := rcaProvisionalTables([]RunArchiveLiveTableSummary{{TableID: "t", Alias: "orders", Observations: &tc.observed}}, level)
		var got []string
		if len(in) > 0 {
			got = append(got, within)
		}
		if len(when) > 0 {
			got = append(got, untimed)
		}
		if len(lacking) > 0 {
			got = append(got, unobserved)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if _, _, lacking := rcaProvisionalTables([]RunArchiveLiveTableSummary{{TableID: "t", Alias: "orders", State: "unavailable"}}, level); !slices.Equal(lacking, []string{"orders"}) {
		t.Errorf("a table without observations: %q", lacking)
	}
}

// A VUser that waits on a live table while the level is read lost no evidence.
func TestRCAProvisionalLiveTableOperationUnderWayIsNoGap(t *testing.T) {
	runner, _, test := newLiveRuntimeFixture(t, "memory", "discard")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, table := runner.liveClient(test.ID, "local"), liveTableID(test.ID, "work")
	for i := range uint64(2) {
		if _, err := client.Execute(ctx, table, livetable.Request{ClientID: "worker", Sequence: i + 1, Operation: livetable.OpPop}); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = client.Execute(ctx, table, livetable.Request{ClientID: "waiting", Sequence: 1, Operation: livetable.OpPop, Wait: 20 * time.Second})
	}()
	deadline := time.Now().Add(10 * time.Second)
	tables := runner.liveTableArchiveSummaries(test.ID)
	for ; len(tables) != 1 || tables[0].Observations == nil || !tables[0].Observations.Incomplete; tables = runner.liveTableArchiveSummaries(test.ID) {
		if time.Now().After(deadline) {
			t.Fatalf("no operation is under way: %+v", tables)
		}
		time.Sleep(time.Millisecond)
	}
	now := time.Now().UTC()
	level := rca.LoadLevel{Start: now.Add(-5 * time.Minute), End: now}
	run := rcaProvisionalSnapshot{id: test.ID, started: level.Start.Add(-30 * time.Second), tables: tables}
	input, missing := rcaProvisionalValidity(run, run.manifest(nil), level, nil, nil)
	if len(input.SharedData)+len(input.EvidenceGaps)+len(missing) != 0 {
		t.Errorf("shared data %+v, gaps %q, missing %q", input.SharedData, input.EvidenceGaps, missing)
	}
	cancel()
	<-done
}

// provisionalGateStore is a store whose projects cannot always be read.
type provisionalGateStore struct {
	*storage.SQLiteStore
	fails atomic.Bool
}

func (s *provisionalGateStore) GetProjectContext(ctx context.Context, id string) (*storage.Project, error) {
	if s.fails.Load() {
		return nil, errors.New("database is locked")
	}
	return s.SQLiteStore.GetProjectContext(ctx, id)
}

// A project whose settings cannot be read has not turned the feature off.
func TestRCAProvisionalUnreadableSettingsDropNothing(t *testing.T) {
	f := newStoredProvisionalFixture(t)
	store := &provisionalGateStore{SQLiteStore: f.server.store.(*storage.SQLiteStore)}
	project, err := store.GetProject(storage.DefaultProjectID)
	if err != nil {
		t.Fatal(err)
	}
	project.Settings.Analysis = &storage.ProjectAnalysisSettings{RootCause: storage.ProjectRootCauseSettings{Enabled: true, Present: true}}
	if err := store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envRCAV2Projects, "")
	t.Setenv(envRCAV2PresentProjects, "")
	f.server.store = sqliteOverlay(store)
	now := time.Now()
	f.service.now = func() time.Time { return now }

	f.publish(f.run, 60, 50, steadyCheckout)
	f.publish(f.run, 1, 100, steadyCheckout)
	f.readAll()
	if len(f.get().Readings) != 1 {
		t.Fatal("no reading")
	}
	store.fails.Store(true)
	if reply := timeslotRequest(t, f.server, http.MethodGet, "/api/v1/tests/"+f.run.ID+"/provisional-analysis", nil); reply.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", reply.Code, reply.Body)
	}
	f.service.sweep(context.Background())
	// A level that ends meanwhile is not shown, and is read once they can be.
	f.publish(f.run, 59, 100, steadyCheckout)
	f.publish(f.run, 1, 10, steadyCheckout)
	f.readAll()
	f.service.sweep(context.Background())
	f.readAll()
	store.fails.Store(false)
	if got := f.get(); len(got.Readings) != 1 {
		t.Fatalf("%+v", got)
	}
	now = now.Add(rcaProvisionalSweepInterval)
	f.service.sweep(context.Background())
	f.readAll()
	if got := f.get(); len(got.Readings) != 2 || got.Readings[0].Level.VUsers != 100 {
		t.Fatalf("%+v", got)
	}
	// Turned off, they are dropped.
	project, err = store.GetProject(storage.DefaultProjectID)
	if err != nil {
		t.Fatal(err)
	}
	project.Settings.Analysis.RootCause.Present = false
	if err := store.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	f.service.sweep(context.Background())
	if f.service.runs[provisionalRunID] != nil {
		t.Fatal("kept after the project turned it off")
	}
}

// The last interval of a run has no VUser left. It ends the last level, which is
// not read, however soon the worker looks; a pause ends one that is.
func TestRCAProvisionalLastIntervalQueuesNothing(t *testing.T) {
	f := newProvisionalFixture(t)
	f.publish(f.run, 60, 50, steadyCheckout)
	f.publish(f.run, 1, 0, steadyCheckout)
	f.service.sweep(context.Background())
	f.readAll()
	if got := f.get(); got.Available {
		t.Fatalf("%+v", got)
	}
	f.publish(f.run, 1, 0, steadyCheckout)
	f.readAll()
	if got := f.get(); len(got.Readings) != 1 || got.Readings[0].Level.VUsers != 50 {
		t.Fatalf("the run went on: %+v", got)
	}
}

// A controller that did not drive an ended run does not say its readings are gone.
func TestRCAProvisionalEndedRunOfAnotherController(t *testing.T) {
	f := newProvisionalFixture(t)
	ended := time.Now()
	f.set(func(run *ManagedTest) { run.Status, run.EndedAt = "COMPLETE", &ended })
	if got := f.get(); got.Reason != rcaProvisionalEnded {
		t.Fatalf("%+v", got)
	}
	f.set(func(run *ManagedTest) { run.executionSlot = 1 })
	if got := f.get(); got.Reason != rcaProvisionalNotHeld {
		t.Fatalf("another slot's: %+v", got)
	}
	f.set(func(run *ManagedTest) { run.executionSlot = 0 })
	f.server.runner.leadership = &executionLeadership{now: time.Now}
	if got := f.get(); got.Reason != rcaProvisionalNotHeld {
		t.Fatalf("a follower's: %+v", got)
	}
}
