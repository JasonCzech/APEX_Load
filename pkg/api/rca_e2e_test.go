package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// rcaE2E runs real local load against an in-process HTTP target and drives
// the root-cause feature through the controller's own handlers, with nothing
// faked. Its tests take minutes, so they are opt-in: APEXLOAD_RCA_E2E=1.
type rcaE2E struct {
	t      *testing.T
	server *Server
	store  *storage.SQLiteStore
	// slowFrom, when set, is the time from which the target answers in
	// 60 ms instead of 4 ms.
	slowFrom atomic.Int64
	// failFrom, when set, is the time from which the target refuses every
	// other request with a 503 in recurring bursts.
	failFrom atomic.Int64
	requests atomic.Int64
}

// The target's 503 bursts: how long each lasts and how far apart they start.
const (
	rcaE2EBurstLength = 12 * time.Second
	rcaE2EBurstPeriod = 30 * time.Second
)

// refuses reports whether the target answers a request with a 503.
func (h *rcaE2E) refuses() bool {
	from := h.failFrom.Load()
	since := time.Duration(time.Now().UnixNano() - from)
	return from != 0 && since >= 0 && since%rcaE2EBurstPeriod < rcaE2EBurstLength && h.requests.Add(1)%2 == 0
}

func newRCAE2E(t *testing.T) *rcaE2E {
	t.Helper()
	if os.Getenv("APEXLOAD_RCA_E2E") != "1" {
		t.Skip("set APEXLOAD_RCA_E2E=1 to run the root-cause end-to-end tests: APEXLOAD_RCA_E2E=1 go test ./pkg/api -run TestRCAEndToEnd -count=1 -timeout 30m")
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	t.Setenv("APEXLOAD_RCA_V2_PRESENT_PROJECTS", storage.DefaultProjectID)
	h := &rcaE2E{t: t}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delay := 4 * time.Millisecond
		if from := h.slowFrom.Load(); from != 0 && time.Now().UnixNano() >= from {
			delay = 60 * time.Millisecond
		}
		time.Sleep(delay)
		if h.refuses() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	h.store = store
	h.server = NewServer(ServerConfig{Store: store, MaxConcurrent: 2})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = h.server.Shutdown(ctx)
		_ = store.Close()
	})
	h.server.runner.StoreScript(&dsl.Script{
		ID: "rca-e2e", Name: "RCA end to end", Protocol: "http", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: target.URL},
		Actions: []dsl.Action{{Name: "orders", Type: "request", Method: "GET", Target: "/orders"}},
	})
	return h
}

// run runs a test to completion and waits for the finalize path to write
// the sidecars, which follow the archive's publication.
func (h *rcaE2E) run(req CreateTestRequest, started func()) (*ManagedTest, *RunArchiveManifest) {
	t := h.t
	t.Helper()
	req.ScriptID = "rca-e2e"
	run, err := h.server.runner.CreateTest(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.server.runner.StartTest(run.ID); err != nil {
		t.Fatal(err)
	}
	if started != nil {
		started()
	}
	waitForTestStatusWithin(t, h.server.runner, run.ID, 6*time.Minute, "COMPLETE")
	var last *RunArchiveManifest
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if r, err := h.store.GetRunArchive(run.ID); err == nil && r != nil {
			if m, err := loadRunArchiveManifestFromRecord(r); err == nil {
				last = m
				if m.ExemplarsFile != "" && m.PhaseEventsFile != "" {
					return run, m
				}
			}
		}
	}
	if last != nil {
		t.Fatalf("sidecars after a minute: distributions=%q exemplars=%q phase_events=%q", last.IntervalDistributionsFile, last.ExemplarsFile, last.PhaseEventsFile)
	}
	t.Fatal("the run was never archived")
	return nil, nil
}

// call sends a request through the controller's routes and decodes the reply.
func (h *rcaE2E) call(method, path string, body any, want int, out any) {
	t := h.t
	t.Helper()
	var encoded []byte
	if body != nil {
		encoded, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	h.server.mux.ServeHTTP(resp, req)
	if resp.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.Code, want, resp.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(resp.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

// analyze queues an analysis, runs it on the worker and returns it.
func (h *rcaE2E) analyze(testID string, request map[string]any) RCAAnalysisResponse {
	t := h.t
	t.Helper()
	base := "/api/v1/tests/" + testID + "/archive/root-cause/analyses"
	var queued RCAAnalysisResponse
	h.call(http.MethodPost, base, request, http.StatusAccepted, &queued)
	if ran, err := h.server.runNextRCAAnalysis(context.Background(), nil); err != nil || !ran {
		t.Fatalf("worker ran=%t err=%v", ran, err)
	}
	var done RCAAnalysisResponse
	h.call(http.MethodGet, base+"/"+queued.AnalysisID, nil, http.StatusOK, &done)
	if done.State != storage.RCAStateCompleted || done.Assessment == nil {
		t.Fatalf("analysis = %+v", done)
	}
	return done
}

func logAssessment(t *testing.T, a *rca.Assessment) {
	t.Helper()
	encoded, _ := json.MarshalIndent(struct {
		Outcome     string
		Verdict     string
		Anomalies   []rca.Anomaly
		Hypotheses  []rca.Hypothesis
		Coverage    []rca.Coverage
		Limitations []rca.Limitation
		Levels      []rca.LoadLevel
		Evaluated   int
	}{a.Outcome, a.Validity.Verdict, a.Anomalies, a.Hypotheses, a.Coverage, a.Limitations, a.Detection.Levels, a.Detection.SeriesEvaluated}, "", "  ")
	t.Logf("assessment:\n%s", encoded)
}

// TestRCAEndToEndFromARealRun: a run whose latency steps up mid-run, through
// the sidecars, a v2 analysis, the report's rca section, the bundle, the
// narration check, the exemplars and a comparison with a fast baseline run.
// It takes about four minutes.
func TestRCAEndToEndFromARealRun(t *testing.T) {
	h := newRCAE2E(t)
	baselineRun, _ := h.run(CreateTestRequest{Name: "RCA end to end baseline", VUsers: 4, Duration: "100s"}, nil)
	const stepAfter = 60 * time.Second
	var stepAt time.Time
	run, manifest := h.run(CreateTestRequest{Name: "RCA end to end", VUsers: 4, Duration: "100s"}, func() {
		stepAt = time.Now().Add(stepAfter)
		h.slowFrom.Store(stepAt.UnixNano())
	})
	t.Logf("sidecars: distributions=%d (%s) exemplars=%d phase_events=%d", manifest.IntervalDistributionCount, manifest.IntervalDistributionsSource, manifest.ExemplarCount, manifest.PhaseEventCount)
	// A run that held one level still archives its stop.
	if manifest.IntervalDistributionCount == 0 || manifest.ExemplarCount == 0 || manifest.PhaseEventCount == 0 {
		t.Fatalf("empty sidecars: %+v", manifest)
	}

	done := h.analyze(run.ID, map[string]any{})
	a := done.Assessment
	logAssessment(t, a)
	// The run held one steady level, which detection and validity judge.
	if len(a.Detection.Levels) != 1 || a.Detection.SeriesEvaluated == 0 || a.Validity.Verdict != rca.ValidityValid || done.ArchiveChanged {
		t.Fatalf("levels %+v, %d series evaluated, validity %s, archive changed %t", a.Detection.Levels, a.Detection.SeriesEvaluated, a.Validity.Verdict, done.ArchiveChanged)
	}
	for _, c := range a.Coverage {
		// Archived, but the analysis does not read them.
		if c.Evidence == "phase_events" && c.Status != rca.CoverageNotUsed {
			t.Fatalf("phase event coverage %+v", c)
		}
	}
	// The latency step is found on a p95 series, after the step. A script
	// without authored transactions is measured by the engine's automatic
	// per-iteration transaction and by its requests, which name what slowed.
	var step *rca.Anomaly
	named := false
	for i := range a.Anomalies {
		anomaly := &a.Anomalies[i]
		if !strings.HasSuffix(anomaly.Series, "/p95_ms") || anomaly.Direction != rca.DirectionIncrease {
			continue
		}
		if step == nil && (strings.HasPrefix(anomaly.Series, "transaction/") || strings.HasPrefix(anomaly.Series, "action/")) {
			step = anomaly
		}
		named = named || anomaly.Series == "action/orders/p95_ms"
	}
	if step == nil || !named {
		t.Fatalf("the latency step was not detected (named request %t)", named)
	}
	if gap := step.Onset.Sub(stepAt); gap < -10*time.Second || gap > 15*time.Second {
		t.Fatalf("onset %s is %s from the step at %s", step.Onset, gap, stepAt)
	}

	base := "/api/v1/tests/" + run.ID + "/archive"
	// The report presents this analysis in its rca section.
	var report RunArchiveReport
	h.call(http.MethodGet, base+"/report", nil, http.StatusOK, &report)
	if report.RootCauseView == nil || report.RootCauseView.Source != reportRootCauseV2 || report.RootCauseView.AnalysisID != done.AnalysisID || len(report.RootCauseView.Notes) != 0 {
		t.Fatalf("report root cause = %+v", report.RootCauseView)
	}
	if report.Validity == nil || report.Validity.Verdict != a.Validity.Verdict {
		t.Fatalf("report validity %+v differs from the analysis's %q", report.Validity, a.Validity.Verdict)
	}

	// The bundle carries the excerpt the anomaly's evidence names, and a
	// narrative quoting the bundle passes the check.
	var bundle RCABundle
	h.call(http.MethodGet, base+"/root-cause/analyses/"+done.AnalysisID+"/bundle", nil, http.StatusOK, &bundle)
	if len(step.Evidence) == 0 {
		t.Fatal("the anomaly cites no evidence")
	}
	var excerpt *RCAEvidenceExcerpt
	for i := range bundle.Excerpts {
		if bundle.Excerpts[i].RefID == step.Evidence[0].ID {
			excerpt = &bundle.Excerpts[i]
		}
	}
	if excerpt == nil || len(excerpt.Points) == 0 {
		t.Fatalf("no excerpt for %s in %d excerpts", step.Evidence[0].ID, len(bundle.Excerpts))
	}
	var check RCANarrationCheck
	narrative := "The p95 rose at " + step.Onset.UTC().Format(time.RFC3339) + " [" + step.Evidence[0].ID + "]."
	h.call(http.MethodPost, base+"/root-cause/analyses/"+done.AnalysisID+"/narration-check", map[string]any{"narrative": narrative}, http.StatusOK, &check)
	if !check.OK {
		t.Fatalf("narration %q failed: %+v", narrative, check.Issues)
	}

	// Exemplars name requests whose trace context was sent.
	var page ExemplarPage
	h.call(http.MethodGet, base+"/exemplars?name=orders", nil, http.StatusOK, &page)
	if page.Total == 0 || len(page.Exemplars) == 0 || len(page.Exemplars[0].TraceID) != 32 {
		t.Fatalf("exemplars = %+v", page)
	}

	// Against the fast baseline run, which offered the same workload, the
	// slow level is found at the same load.
	b := h.analyze(run.ID, map[string]any{"baseline_test_id": baselineRun.ID}).Assessment
	qualified := false
	for _, c := range b.Coverage {
		qualified = qualified || c.Evidence == "baseline" && strings.HasPrefix(c.Detail, rca.BaselineQualified)
	}
	loadScoped := false
	for _, anomaly := range b.Anomalies {
		loadScoped = loadScoped || anomaly.Scope == rca.ScopeLoad && strings.HasSuffix(anomaly.Series, "/p95_ms") && anomaly.Direction == rca.DirectionIncrease && anomaly.Baseline.TestID == baselineRun.ID
	}
	if !qualified || !loadScoped || b.Inputs.Baseline == "" {
		logAssessment(t, b)
		t.Fatalf("against the baseline: qualified %t, load-scoped %t; the baseline run's interval breaks (a busy host drops intervals, and a break ends a steady level): %v", qualified, loadScoped, h.intervalBreaks(baselineRun.ID))
	}
}

// intervalBreaks lists where a run's archived intervals do not follow one
// another, or their VUsers change.
func (h *rcaE2E) intervalBreaks(testID string) []string {
	h.t.Helper()
	record, err := h.store.GetRunArchive(testID)
	if err != nil {
		h.t.Fatal(err)
	}
	summaries, err := readAllArchiveSummaries(record)
	if err != nil {
		h.t.Fatal(err)
	}
	var breaks []string
	for i := 1; i < len(summaries); i++ {
		step, window := summaries[i].Timestamp.Sub(summaries[i-1].Timestamp).Seconds(), summaries[i].SampleWindowSeconds
		if math.Abs(step-window) > window*stableWindowContiguity || summaries[i].ActiveVUsers != summaries[i-1].ActiveVUsers {
			breaks = append(breaks, fmt.Sprintf("interval %d: %.2f s after the last for a %.2f s window, %d VUsers", i, step, window, summaries[i].ActiveVUsers))
		}
	}
	return breaks
}

// TestRCAEndToEndIntermittentErrors: a run whose target refuses half its
// requests in two bursts. Each burst is an error-rate anomaly of its own
// that starts with the burst and recovers after it. Nothing measured the
// target, so all that is said is that it failed, and not with high confidence.
// It takes about two minutes.
func TestRCAEndToEndIntermittentErrors(t *testing.T) {
	h := newRCAE2E(t)
	var firstBurst time.Time
	run, _ := h.run(CreateTestRequest{Name: "RCA intermittent 503s", VUsers: 4, Duration: "115s"}, func() {
		firstBurst = time.Now().Add(60 * time.Second)
		h.failFrom.Store(firstBurst.UnixNano())
	})
	a := h.analyze(run.ID, map[string]any{}).Assessment
	logAssessment(t, a)
	if len(a.Detection.Levels) != 1 || a.Validity.Verdict != rca.ValidityValid {
		t.Fatalf("levels %+v, validity %s; interval breaks (a busy host drops intervals, and a break ends a steady level): %v", a.Detection.Levels, a.Validity.Verdict, h.intervalBreaks(run.ID))
	}
	for burst := 0; burst < 2; burst++ {
		start := firstBurst.Add(time.Duration(burst) * rcaE2EBurstPeriod)
		found := false
		for _, anomaly := range a.Anomalies {
			if anomaly.Series != "action/orders/error_rate" || anomaly.Direction != rca.DirectionIncrease {
				continue
			}
			gap, length := anomaly.Onset.Sub(start), anomaly.End.Sub(anomaly.Onset)
			found = found || gap.Abs() <= 5*time.Second && anomaly.Recovered && anomaly.Effect > 25 && (length-rcaE2EBurstLength).Abs() <= 5*time.Second
		}
		if !found {
			t.Fatalf("burst %d at %s has no error-rate anomaly of its own", burst+1, start)
		}
	}
	// The errors say where it failed, and nothing says why.
	if len(a.Hypotheses) != 1 || a.Hypotheses[0].Signature != signatures.DownstreamErrors.Name || a.Hypotheses[0].Confidence == rca.ConfidenceHigh {
		t.Fatalf("want only that the target failed, and not with high confidence: %+v", a.Hypotheses)
	}
}

// TestRCAEndToEndStagedRun: a run that steps from two to four VUsers. Its
// stages are archived as load-phase events, detection finds both levels,
// and the load step itself is not reported as an onset. It takes about
// three and a half minutes.
func TestRCAEndToEndStagedRun(t *testing.T) {
	h := newRCAE2E(t)
	stages := []storage.LoadStage{
		{Type: "ramp_up", Duration: "2s", TargetVUsers: 2}, {Type: "hold", Duration: "100s", TargetVUsers: 2},
		{Type: "ramp_up", Duration: "2s", TargetVUsers: 4}, {Type: "hold", Duration: "100s", TargetVUsers: 4},
	}
	run, manifest := h.run(CreateTestRequest{Name: "RCA staged", Duration: "204s", Groups: []CreateGroupEntry{{Name: "buyers", ScriptID: "rca-e2e", VUsers: 4, Stages: stages}}}, nil)
	record, err := h.store.GetRunArchive(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(record.ArchivePath, manifest.PhaseEventsFile))
	if err != nil {
		t.Fatal(err)
	}
	reached := map[int]bool{}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var event PhaseEvent
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		if event.Kind == PhaseLevelReached && event.Level != nil {
			reached[*event.Level] = true
		}
	}
	if !reached[2] || !reached[4] {
		t.Fatalf("archived phase events %s", data)
	}

	a := h.analyze(run.ID, map[string]any{}).Assessment
	logAssessment(t, a)
	if len(a.Detection.Levels) != 2 || a.Detection.Levels[0].VUsers != 2 || a.Detection.Levels[1].VUsers != 4 {
		t.Fatalf("levels %+v", a.Detection.Levels)
	}
	// Every interval at a level is compared only with earlier intervals at
	// the same load, so stepping up is not an onset. A rise dated inside one
	// level is another matter: on a busy machine the local target can speed up
	// while the load holds, and that is a change of its own.
	stepFrom, stepTo := a.Detection.Levels[0].End, a.Detection.Levels[1].Start.Add(a.Detection.Params.LevelSettle)
	for _, anomaly := range a.Anomalies {
		if anomaly.Scope != rca.ScopeTime || !strings.HasSuffix(anomaly.Series, "/throughput") || anomaly.Direction != rca.DirectionIncrease {
			continue
		}
		if anomaly.Onset.Add(anomaly.OnsetUncertainty).Before(stepFrom) || anomaly.Onset.Add(-anomaly.OnsetUncertainty).After(stepTo) {
			t.Logf("throughput rose within a load level, away from the step: %s at %s (level %s)", anomaly.Series, anomaly.Onset.Format(time.RFC3339), anomaly.Level)
			continue
		}
		t.Fatalf("the load step was reported as an onset: %+v", anomaly)
	}
}

// TestRCAEndToEndProvisionalReading: a run that slows within its first load
// level. When the load steps up, the controller's own worker reads the ended
// level while the run is still under way, in guarded words and with low
// confidence at most. Neither the run's record nor its archive names the
// reading, and the archive's analysis replaces it. It takes about four minutes.
func TestRCAEndToEndProvisionalReading(t *testing.T) {
	h := newRCAE2E(t)
	h.server.startRCAProvisionalWorker()
	stages := []storage.LoadStage{
		{Type: "ramp_up", Duration: "2s", TargetVUsers: 2}, {Type: "hold", Duration: "140s", TargetVUsers: 2},
		{Type: "ramp_up", Duration: "2s", TargetVUsers: 4}, {Type: "hold", Duration: "60s", TargetVUsers: 4},
	}
	var stepAt time.Time
	var live RCAProvisionalResponse
	get := func(id string) (out RCAProvisionalResponse) {
		h.call(http.MethodGet, "/api/v1/tests/"+id+"/provisional-analysis", nil, http.StatusOK, &out)
		return out
	}
	run, _ := h.run(CreateTestRequest{Name: "RCA provisional", Duration: "204s", Groups: []CreateGroupEntry{{Name: "buyers", ScriptID: "rca-e2e", VUsers: 4, Stages: stages}}}, func() {
		stepAt = time.Now().Add(85 * time.Second)
		h.slowFrom.Store(stepAt.UnixNano())
		var id string
		h.server.runner.mu.RLock()
		for id = range h.server.runner.tests {
		}
		h.server.runner.mu.RUnlock()
		for deadline := time.Now().Add(190 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			if live = get(id); live.Available {
				break
			}
			if live.Reason != rcaProvisionalNoneYet {
				t.Fatalf("before a level ended: %+v", live)
			}
		}
		if test, ok := h.server.runner.GetTest(id); !ok || test.Status != "RUNNING" {
			t.Fatal("the run was over before a level of it was read")
		}
	})
	encoded, _ := json.MarshalIndent(live, "", "  ")
	t.Logf("provisional readings of the run in progress:\n%s", encoded)
	if !live.Available || live.Reason != "" || len(live.Readings) != 1 {
		t.Fatalf("no reading of the ended level; interval breaks (a busy host drops intervals, and a break ends a steady level): %v", h.intervalBreaks(run.ID))
	}
	reading := live.Readings[0]
	assertNoRootCause(t, reading)
	if reading.State != rcaProvisionalReadingState || reading.Label != "Provisional" || reading.Level.VUsers != 2 || reading.TestID != run.ID || len(reading.MissingEvidence) < len(rcaProvisionalAlwaysMissing) {
		t.Fatalf("reading %+v", reading)
	}
	slowed := false
	for _, change := range reading.Changes {
		slowed = slowed || strings.HasSuffix(change.Title, "p95 latency") && change.Direction == rca.DirectionIncrease && change.Onset.Sub(stepAt).Abs() <= 15*time.Second
	}
	if !slowed {
		t.Fatalf("the slowdown at %s is not among the changes", stepAt)
	}
	for _, explanation := range reading.PossibleExplanations {
		if explanation.Confidence != rca.ConfidenceLow {
			t.Fatalf("a provisional explanation is stated with more than low confidence: %+v", explanation)
		}
	}

	// The run ended: its viewers may still see the reading, but no file or
	// report of the run names it.
	if ended := get(run.ID); !ended.Available || ended.Reason != rcaProvisionalEnded {
		t.Fatalf("after the run: %+v", ended)
	}
	record, err := h.store.GetRunArchive(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	unnamed := func(what string, data []byte) {
		for _, name := range []string{rcaProvisionalSchema, rcaProvisionalMessage} {
			if bytes.Contains(data, []byte(name)) {
				t.Errorf("%s names a provisional reading", what)
			}
		}
	}
	files := 0
	if err := filepath.WalkDir(record.ArchivePath, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files++
		unnamed(filepath.Base(path), data)
		return err
	}); err != nil || files == 0 {
		t.Fatalf("read %d archive files: %v", files, err)
	}
	for _, path := range []string{"", "/archive/report", "/sla-status"} {
		var body json.RawMessage
		h.call(http.MethodGet, "/api/v1/tests/"+run.ID+path, nil, http.StatusOK, &body)
		unnamed("GET "+path, body)
	}

	// The archive's analysis finds the same slowdown and replaces the reading.
	a := h.analyze(run.ID, map[string]any{}).Assessment
	found := false
	for _, anomaly := range a.Anomalies {
		found = found || strings.HasSuffix(anomaly.Series, "/p95_ms") && anomaly.Direction == rca.DirectionIncrease && anomaly.Onset.Sub(stepAt).Abs() <= 15*time.Second
	}
	if !found {
		logAssessment(t, a)
		t.Fatal("the archive's analysis did not find the slowdown the reading showed")
	}
	if replaced := get(run.ID); replaced.Available || replaced.Reason != rcaProvisionalReplaced {
		t.Fatalf("after the analysis: %+v", replaced)
	}
}

// TestRCAEndToEndAutomaticAnalysis: in a project that analyzes every
// archived run, a real run's archive attach queues an automatic analysis
// with no request, the worker completes it, the report's summary presents
// it, and a later test note (an adjunct refresh that attaches the archive
// again) queues nothing new.
func TestRCAEndToEndAutomaticAnalysis(t *testing.T) {
	h := newRCAE2E(t)
	t.Setenv(envRCAAutoAnalyzeProjects, storage.DefaultProjectID)
	run, _ := h.run(CreateTestRequest{Name: "RCA automatic analysis", VUsers: 2, Duration: "30s"}, nil)
	project := storage.DefaultProjectID
	var automatic *storage.RCAAnalysis
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline) && automatic == nil; time.Sleep(100 * time.Millisecond) {
		analyses, err := h.store.LatestRCAAnalyses(project, []string{run.ID})
		if err != nil {
			t.Fatal(err)
		}
		automatic = analyses[run.ID].Latest
	}
	if automatic == nil || automatic.Origin != storage.RCAOriginAutomatic || automatic.State != storage.RCAStateQueued {
		t.Fatalf("automatic analysis after the archive attached: %+v", automatic)
	}
	if ran, err := h.server.runNextRCAAnalysis(context.Background(), nil); err != nil || !ran {
		t.Fatalf("worker ran=%t err=%v", ran, err)
	}
	var report RunArchiveReport
	h.call(http.MethodGet, "/api/v1/tests/"+run.ID+"/archive/report?include_release_trend=false", nil, http.StatusOK, &report)
	summary := report.RootCauseSummary
	if summary == nil || summary.State != storage.RCAStateCompleted || summary.AnalysisID != automatic.ID || summary.Origin != storage.RCAOriginAutomatic || summary.Outcome == "" || summary.ArchiveChanged {
		t.Fatalf("report summary %+v", summary)
	}
	t.Logf("automatic analysis %s: %s, validity %s, %d anomalies", automatic.ID, summary.Outcome, summary.Validity, summary.AnomalyCount)

	// A note rewrites the archive's adjuncts and attaches it again; the
	// evidence is unchanged, so no analysis is queued.
	h.call(http.MethodPost, "/api/v1/tests/"+run.ID+"/notes", map[string]any{"body": "Checked the latency step."}, http.StatusCreated, nil)
	refreshes := h.server.runner.archiveRefreshOutbox()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if refreshes == nil {
			break
		}
		if job, err := refreshes.GetArchiveRefreshJob(run.ID); err != nil || job == nil {
			break
		}
	}
	time.Sleep(2 * time.Second)
	analyses, err := h.store.LatestRCAAnalyses(project, []string{run.ID})
	if err != nil {
		t.Fatal(err)
	}
	if latest := analyses[run.ID].Latest; latest == nil || latest.ID != automatic.ID {
		t.Fatalf("a note queued another analysis: %+v", latest)
	}
	h.call(http.MethodGet, "/api/v1/tests/"+run.ID+"/archive/report?include_release_trend=false", nil, http.StatusOK, &report)
	if report.RootCauseSummary == nil || report.RootCauseSummary.ArchiveChanged {
		t.Fatalf("a note marked the analysis as judging a changed archive: %+v", report.RootCauseSummary)
	}
}
