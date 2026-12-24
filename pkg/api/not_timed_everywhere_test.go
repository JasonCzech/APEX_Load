package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// untimedCommandMs is how long a command takes whose screen was already
// there; the timed steps of these tests take at most a tenth of it. No
// response time may be near it.
const untimedCommandMs = 500

// screenStepProtocol reports device steps with the times and marks the Appium
// protocol gives them. A step with params.ms 0 finds its screen already there;
// one with params.alternate does so in every second run.
type screenStepProtocol struct{ runs map[string]int }

var registerScreenSteps sync.Once

func (*screenStepProtocol) Name() string                               { return "screen_steps_test" }
func (*screenStepProtocol) Init(context.Context, map[string]any) error { return nil }
func (*screenStepProtocol) Teardown(context.Context) error             { return nil }
func (*screenStepProtocol) HealthCheck(context.Context) error          { return nil }
func (p *screenStepProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	started := time.Now()
	p.runs[action.Name]++
	ms, _ := action.Params["ms"].(int)
	alternate, _ := action.Params["alternate"].(bool)
	idle, _ := action.Params["idle_wait"].(bool)
	step := map[string]any{"settle": "ready"}
	if idle {
		step[protocol.DeviceStepIdleWaitIncludedKey] = true
	}
	if ms == 0 || alternate && p.runs[action.Name]%2 == 0 {
		ms = untimedCommandMs
		step[protocol.DeviceStepReadyBeforeTapKey] = true
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
	return &protocol.Result{ActionName: action.Name, StartTime: started, Duration: time.Since(started), Success: true,
		DeviceTransition: true, ProtocolEvidence: map[string]any{"device_step": step}}, nil
}

// runScreenSteps runs the steps on one device for a few seconds and archives
// the rows and interval summaries as a local run does.
func runScreenSteps(t *testing.T, goal *GoalConfig, iterations int, steps ...dsl.Action) (*storage.RunArchiveRecord, []*LiveMetrics) {
	t.Helper()
	registerScreenSteps.Do(func() {
		protocol.Register("screen_steps_test", func() protocol.Protocol { return &screenStepProtocol{runs: map[string]int{}} })
	})
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	threshold := 2000.0
	archive, err := newRunArchiveWriter(&ManagedTest{ID: "screens", Name: "Screens"}, RunArchiveProvenance{GoalConfig: goal, Groups: []TestGroup{{
		Name: "Mobile", Protocol: "appium", VUsers: 1, ResolvedTransactionSLA: &dsl.ResolvedTransactionSLAPolicy{DefaultThresholdMs: &threshold, DefaultRequiredMetPct: 95}}}})
	if err != nil {
		t.Fatal(err)
	}
	script := &dsl.Script{ID: "screens", Name: "Screens", Protocol: "screen_steps_test", Actions: steps,
		Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: iterations, AutoTransactions: "per_action"}}}
	run, err := engine.NewMultiGroup(engine.MultiGroupConfig{Duration: 30 * time.Second, Groups: []engine.GroupConfig{{Name: "Mobile", Script: script, VUsers: 1, ResultSink: archive, RunID: "screens"}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := run.Run(ctx)
		finished <- err
	}()
	var windows []*LiveMetrics
	var last time.Time
	record := func() {
		snap, ok := run.LatestSnapshot()
		if !ok || !snap.Timestamp.After(last) {
			return
		}
		last = snap.Timestamp
		live := buildLiveMetricsFromSnapshot(snap, map[string]int{"Mobile": 1})
		windows = append(windows, live)
		if err := archive.RecordIntervalSummary(live); err != nil {
			t.Error(err)
		}
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for running := true; running; {
		select {
		case err := <-finished:
			if err != nil {
				t.Fatal(err)
			}
			running = false
		case <-ticker.C:
		}
		record()
	}
	stored, err := archive.Finalize("COMPLETE", time.Now().UTC(), "", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	return stored, windows
}

func screenStep(name string, params map[string]any) dsl.Action {
	return dsl.Action{Name: name, Type: "appium_tap", Target: name, Params: params}
}

// One run from the engine to every export: a step that is never timed, one
// that is timed in every second run and one that always is. The time of a
// command whose screen was already there is in the rows and in no response
// time anywhere else.
func TestCommandTimesAppearInNoResponseTime(t *testing.T) {
	const iterations, limitMs = 8, untimedCommandMs / 2
	p95 := float64(limitMs)
	record, windows := runScreenSteps(t, &GoalConfig{P95LatencyMs: &p95}, iterations,
		screenStep("Never", map[string]any{"ms": 0}), screenStep("Mixed", map[string]any{"ms": 25, "alternate": true}), screenStep("Always", map[string]any{"ms": 50}))

	// The rows keep what each command took. These are its forms in a report.
	rows, err := os.ReadFile(filepath.Join(record.ArchivePath, "transactions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var forms []string
	for _, line := range strings.Split(strings.TrimSpace(string(rows)), "\n") {
		var row TransactionEvent
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		if !protocol.DeviceRowNotTimed(row.PropertyDimensions) {
			if row.BusinessTransaction && row.DurationMs >= limitMs {
				t.Skipf("a %s step of 50 ms took %.0f ms on this machine", row.ActionName, row.DurationMs)
			}
			continue
		}
		if row.DurationMs < untimedCommandMs {
			t.Fatalf("a row lost its command time: %+v", row)
		}
		for _, format := range []string{"%.1f", "%.2f", "%.3f", "%.0f ms", ">%.0f<"} {
			forms = append(forms, regexp.QuoteMeta(fmt.Sprintf(format, row.DurationMs)))
		}
	}
	if len(forms) == 0 {
		t.Fatal("no row was not timed")
	}
	commandTime := regexp.MustCompile(`(^|[^0-9A-Za-z.])(` + strings.Join(forms, "|") + `)([^0-9]|$)`)
	drawing := regexp.MustCompile(`(?s)<svg.*?</svg>|data:[a-z/+-]+;base64,[A-Za-z0-9+/=]+`)
	absent := func(where, text string) {
		t.Helper()
		text = drawing.ReplaceAllString(text, "")
		if at := commandTime.FindStringIndex(text); at != nil {
			t.Errorf("%s shows a command's time: %q", where, text[max(0, at[0]-120):min(len(text), at[1]+40)])
		}
	}
	// Every response time in a document is one of a timed step. Spans of whole
	// iterations and the targets are not response times.
	responseTime := regexp.MustCompile(`^(avg|mean|min|max|p\d+)(_response|_duration)?_ms$`)
	var check func(where string, value any)
	check = func(where string, value any) {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				check(where, item)
			}
		case map[string]any:
			for key, item := range typed {
				if key == "span" {
					continue
				}
				if ms, ok := item.(float64); ok && responseTime.MatchString(key) && ms >= limitMs {
					t.Errorf("%s: %s.%s is %v ms", where, where, key, ms)
				}
				check(where+"."+key, item)
			}
		}
	}
	document := func(where string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		absent(where, string(data))
		var decoded any
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		check(where, decoded)
	}

	// Live windows, and the diagnostics that mark a slow transaction.
	slowNever := false
	for _, live := range windows {
		document("live window", live)
		if tx := live.Transactions["Never"]; tx != nil && tx.Count > 0 && (tx.NotTimed != tx.Count || tx.AvgMs != 0 || tx.P95Ms != 0 || tx.PercentileQuality != archivePercentileQualityUnavailable) {
			t.Fatalf("live Never %+v", tx)
		}
		samples, _, _, _, _ := sampleTransactionDiagnostics(&ManagedTest{GoalConfig: &GoalConfig{P95LatencyMs: &p95}}, live)
		slowNever = slowNever || slices.ContainsFunc(samples, func(sample DiagnosticSample) bool { return sample.Transaction == "Never" })
	}
	if len(windows) == 0 || slowNever {
		t.Fatalf("%d windows, Never slow: %v", len(windows), slowNever)
	}

	report, err := buildRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	attachReportVerdictAndSLA(report)
	attachReportKPIs(report)
	never, mixed, always := report.ByTransaction["Never"], report.ByTransaction["Mixed"], report.ByTransaction["Always"]
	if never.Transactions != iterations || never.NotTimed != iterations || never.AvgResponseMs != 0 || never.P95Ms != 0 || never.PercentileQuality != archivePercentileQualityUnavailable {
		t.Fatalf("Never %+v", never)
	}
	if mixed.Transactions != iterations || mixed.NotTimed != iterations/2 || mixed.MinResponseMs < 25 || mixed.MaxResponseMs >= limitMs || mixed.AvgResponseMs < 25 || mixed.P95Ms < 25 {
		t.Fatalf("Mixed %+v", mixed)
	}
	if always.Transactions != iterations || always.NotTimed != 0 || always.AvgResponseMs < 50 || always.P95Ms < 50 {
		t.Fatalf("Always %+v", always)
	}
	for name, want := range map[string]string{"Never": "not_timed", "Mixed": "pass", "Always": "pass"} {
		if got := report.SLARows[name].ResultKind; got != want {
			t.Fatalf("%s is %q, want %q", name, got, want)
		}
	}

	// A device section lists what commands took, as command times.
	report.DeviceExperience = nil
	document("report", report)
	brief, err := buildAgentBrief(agentBriefInputs{Report: report}, agentBriefOptions{Detail: agentDetailFull, Unbounded: true})
	if err != nil {
		t.Fatal(err)
	}
	document("agent brief", brief)
	absent("agent brief text", renderAgentBriefMarkdown(brief))
	document("ctrf", buildAgentCTRF(brief))
	absent("confluence", confluencePageBody(report, ""))
	if !strings.Contains(confluencePageBody(report, ""), "<td>Never</td><td>8</td><td>0</td><td>Not timed</td>") {
		t.Error("confluence gives Never a time")
	}
	html, err := renderRunArchiveHTMLReportWithProfile(report, "engineer")
	if err != nil {
		t.Fatal(err)
	}
	absent("html", string(html))
	profile := mustReportProfile(t, "engineer")
	light, _, err := renderLightDashboardHTML(report, profile, nil, nil, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	absent("light html", string(light))
	if !regexp.MustCompile(`"name":"Never"[^}]*"avg_response_ms":null,"min_response_ms":null`).Match(light) {
		t.Error("the light page gives Never a time")
	}
	absent("pdf", strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, nil), "\n"))
	var csv, docx, summaries bytes.Buffer
	if err := writeRunArchiveReportCSVWithProfile(report, &csv, "engineer"); err != nil {
		t.Fatal(err)
	}
	absent("csv", csv.String())
	if err := writeRunArchiveReportDOCXWithProfileAndAnnotations(report, &docx, "engineer", nil, nil); err != nil {
		t.Fatal(err)
	}
	absent("word", notTimedZipText(t, docx.Bytes(), "word/document.xml"))
	deck, err := renderReportAutoOutputPPTX(report, profile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	absent("powerpoint", notTimedZipText(t, deck, "ppt/slides/"))

	// The archived intervals, and the distributions rebuilt from the rows.
	intervals, err := readAllArchiveSummaries(record)
	if err != nil || len(intervals) != len(windows) {
		t.Fatalf("%d intervals of %d windows: %v", len(intervals), len(windows), err)
	}
	document("intervals", intervals)
	if err := writeArchiveSummariesCSV(intervals, &summaries); err != nil {
		t.Fatal(err)
	}
	absent("interval csv", summaries.String())
	total, untimed := int64(0), int64(0)
	if _, err := reconstructIntervalDistributions(t.Context(), record, func(interval IntervalDistributionRecord) error {
		for _, metric := range interval.Dimensions["transaction"] {
			total, untimed = total+metric.Count, untimed+metric.NotTimed
			if metric.timed() == 0 && (metric.DurationSketch != nil || metric.P95 != 0) || metric.P99 >= limitMs {
				t.Errorf("distribution %+v", metric)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if total != 3*iterations || untimed != iterations+iterations/2 {
		t.Fatalf("distributions of %d attempts, %d not timed", total, untimed)
	}
}

// The latency distribution card, whose limit is the scoreboard's, holds the
// timed attempts: from the interval distributions, and for a group from rows.
func TestLatencyDistributionLeavesOutStepsThatWereNotTimed(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 1, 0, time.UTC)
	mixed := latencyMetric(20, 30)
	mixed.Count, mixed.NotTimed = 5, 3
	record, manifest := latencyDistributionArchive(t, []IntervalDistributionRecord{latencyRecord(at, map[string]map[string]IntervalDistributionMetric{"transaction": {
		"Never": {Count: 4, NotTimed: 4, PercentileQuality: archivePercentileQualityUnavailable}, "Mixed": mixed}})})
	manifest.TransactionsFile = "transactions.jsonl"
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record.ManifestPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var rows []any
	add := func(name string, ms float64, dimensions map[string]string) {
		rows = append(rows, TransactionEvent{Timestamp: at.Add(-500 * time.Millisecond), Group: "Mobile", Population: "transaction", BusinessTransaction: true, ActionName: name, Success: true, DurationMs: ms, PropertyDimensions: dimensions})
	}
	notTimed := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
	for range 4 {
		add("Never", untimedCommandMs, notTimed)
	}
	for range 3 {
		add("Mixed", untimedCommandMs, notTimed)
	}
	add("Mixed", 20, nil)
	add("Mixed", 30, nil)
	writeJSONL(t, filepath.Join(record.ArchivePath, "transactions.jsonl"), rows...)
	for _, group := range []string{"", "Mobile"} {
		for name, want := range map[string]struct{ count, notTimed int64 }{"Never": {4, 4}, "Mixed": {5, 3}, "": {9, 7}} {
			card, err := buildArchiveLatencyDistribution(t.Context(), record, manifest, latencyDistributionQuery{population: latencyPopulationTransaction, name: name, group: group, bins: 10, slaMs: untimedCommandMs / 2})
			if err != nil {
				t.Fatal(err)
			}
			timed := want.count > want.notTimed
			if card.Count != want.count || card.NotTimed != want.notTimed || (len(card.PercentileCurve) > 0) != timed || (card.Histogram != nil) != timed || card.OverSlaCount != nil && *card.OverSlaCount != 0 {
				t.Errorf("distribution of %q in group %q: %+v", name, group, card)
			}
			for _, point := range card.PercentileCurve {
				if point.Ms > 31 {
					t.Errorf("distribution of %q in group %q: P%v is %v ms", name, group, point.P, point.Ms)
				}
			}
		}
	}
}

func TestPowerBIRowsLeaveOutTimesThatWereNotTaken(t *testing.T) {
	report := &RunArchiveReport{Manifest: &RunArchiveManifest{TestID: "run"}, ByAction: map[string]RunArchiveActionStats{
		"Never": {Transactions: 4, NotTimed: 4}, "Mixed": {Transactions: 4, NotTimed: 2, AvgResponseMs: 25, P95Ms: 30}}}
	rows := buildPowerBITransactionRows(report, "publish", time.Now())
	if len(rows) != 2 || rows[0]["name"] != "Mixed" || rows[0]["p95_ms"] != 30.0 || rows[1]["p95_ms"] != nil || rows[1]["avg_ms"] != nil || rows[1]["count"] != int64(4) {
		t.Fatalf("rows %v", rows)
	}
}

// The other readers of live windows and archived intervals: each takes its
// times from the timed attempts and has none where nothing was timed.
func TestReadersOfWindowsLeaveOutStepsThatWereNotTimed(t *testing.T) {
	untimed := &LiveMetrics{TotalTx: 5, NotTimed: 5, PercentileQuality: archivePercentileQualityUnavailable}

	t.Run("selected groups", func(t *testing.T) {
		live := &LiveMetrics{}
		applySelectedGroupAggregate(live, []*GroupLiveMetrics{{Transactions: 10, NotTimed: 9, AvgResponseMs: 100, P95Ms: 100}, {Transactions: 1, AvgResponseMs: 300, P95Ms: 300}, {Transactions: 5, NotTimed: 5}})
		if live.TotalTx != 16 || live.NotTimed != 14 || live.AvgResponseMs != 200 || live.P95Ms != 200 {
			t.Fatalf("selection %+v", live)
		}
		applySelectedGroupAggregate(live, []*GroupLiveMetrics{{Transactions: 5, NotTimed: 5}})
		if !live.noResponseTime() || live.AvgResponseMs != 0 {
			t.Fatalf("selection without a timed attempt %+v", live)
		}
	})
	t.Run("merged generator groups", func(t *testing.T) {
		merged := mergeRemoteArchiveSummaryGroups(map[string]*GroupLiveMetrics{"Mobile": {Transactions: 10, NotTimed: 9, AvgResponseMs: 100}}, map[string]*GroupLiveMetrics{"Mobile": {Transactions: 1, AvgResponseMs: 300}})
		if group := merged["Mobile"]; group.Transactions != 11 || group.NotTimed != 9 || group.AvgResponseMs != 200 {
			t.Fatalf("group %+v", group)
		}
	})
	t.Run("generator aggregates", func(t *testing.T) {
		merged := mergeGeneratorMetricAggregates([]generatorrpc.MetricAggregate{{Count: 10, NotTimed: 9, AvgMs: 100, P95Ms: 100}, {Count: 1, AvgMs: 300, P95Ms: 300}, {Count: 5, NotTimed: 5}})
		if merged.Count != 16 || merged.NotTimed != 14 || merged.AvgMs != 200 || merged.P95Ms != 200 {
			t.Fatalf("fleet %+v", merged)
		}
		if merged := mergeGeneratorMetricAggregates([]generatorrpc.MetricAggregate{{Count: 5, NotTimed: 5}, {Count: 2, NotTimed: 2}}); merged.AvgMs != 0 || merged.PercentileQuality != archivePercentileQualityUnavailable {
			t.Fatalf("fleet without a timed attempt %+v", merged)
		}
	})
	t.Run("stored interval", func(t *testing.T) {
		observed, err := json.Marshal(engine.PhaseObservations{NotTimed: 5})
		if err != nil {
			t.Fatal(err)
		}
		live := &LiveMetrics{TotalTx: 5}
		applyIntervalNetworkPhases(live, &storage.IntervalNetworkPhasesRecord{PhaseObserved: observed})
		if !live.noResponseTime() {
			t.Fatalf("restored %+v", live)
		}
	})
	t.Run("load zones", func(t *testing.T) {
		run := func(live *LiveMetrics) *ManagedTest {
			return &ManagedTest{Status: "RUNNING", TotalVUsers: 10, LiveMetrics: live, Assignment: &GeneratorAssignmentSettings{Mode: generatorAssignmentModeLoadZoneWeighted, LoadZoneWeights: map[string]int{"us-east": 100}}}
		}
		zones := buildFleetLoadZones(SystemInventoryResponse{Generators: []GeneratorInventoryEntry{{GeneratorID: "a", Region: "us-east"}}}, []*ManagedTest{run(untimed), run(&LiveMetrics{TotalTx: 5, P95Ms: 300})}, "")
		if len(zones) != 1 || zones[0].P95Ms != 300 {
			t.Fatalf("zones %+v", zones)
		}
	})
	t.Run("statistical findings", func(t *testing.T) {
		start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		window := func(i int, avg float64) *LiveMetrics {
			return &LiveMetrics{Timestamp: start.Add(time.Duration(i) * time.Second), ActiveRuntimeSeconds: float64(i + 1), TotalTx: 10, ActiveVUsers: 10, SampleWindowSeconds: 1, TPS: 10, AvgResponseMs: avg}
		}
		var history []*LiveMetrics
		for i := range 30 {
			history = append(history, window(i, 500+float64(i%2)))
		}
		current := window(30, 0)
		if len(statisticalFindings("p", "r", current, history)) == 0 {
			t.Fatal("an average of 0 ms is no finding")
		}
		current.NotTimed, current.PercentileQuality = 10, archivePercentileQualityUnavailable
		if findings := statisticalFindings("p", "r", current, history); len(findings) != 0 {
			t.Fatalf("findings of a window without a timed attempt %+v", findings)
		}
	})
	t.Run("validity", func(t *testing.T) {
		summaries := []IntervalSummaryRecord{{TotalTx: 5, AvgResponseMs: 400}, {TotalTx: 5, NotTimed: 5, PercentileQuality: archivePercentileQualityUnavailable}, {TotalTx: 5, AvgResponseMs: 600}}
		for i := range summaries {
			summaries[i].Timestamp, summaries[i].SampleWindowSeconds = time.Date(2026, 12, 23, 10, 0, i+1, 0, time.UTC), 1
		}
		intervals := archiveValidityIntervals(&RunArchiveManifest{}, summaries)
		if len(intervals) != 3 || intervals[1].AvgLatencyMs != 500 {
			t.Fatalf("intervals %+v", intervals)
		}
	})
	t.Run("analysis series", func(t *testing.T) {
		record, start := nativeSeriesFixture(t)
		notTimed := map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
		writeJSONL(t, filepath.Join(record.ArchivePath, "transactions.jsonl"),
			TransactionEvent{Timestamp: start.Add(time.Second), Population: "action", ActionName: "Open list", Success: true, DurationMs: 20},
			TransactionEvent{Timestamp: start.Add(2 * time.Second), Population: "action", ActionName: "Open list", Success: true, DurationMs: untimedCommandMs, PropertyDimensions: notTimed},
			TransactionEvent{Timestamp: start.Add(11 * time.Second), Population: "action", ActionName: "Open list", Success: true, DurationMs: untimedCommandMs, PropertyDimensions: notTimed})
		query := storage.AnalyticsQuery{Population: "action", Metric: "response_time", Aggregation: "max", BucketSeconds: 10, EndSeconds: 20}
		series, err := buildNativeArchiveSeries(t.Context(), record, query)
		if err != nil {
			t.Fatal(err)
		}
		if first, second := series.Buckets[0], series.Buckets[1]; first.Count != 2 || first.Value == nil || *first.Value != 20 || second.Count != 1 || second.Value != nil || !slices.Contains(series.Warnings, nativeNotTimedWarning) {
			t.Fatalf("series %+v", series)
		}
		grouped, err := buildNativeGroupedArchive(t.Context(), record, nativeEvidenceQuery("archive"))
		if err != nil {
			t.Fatal(err)
		}
		if first, second := grouped.Series[0].Points[0], grouped.Series[0].Points[1]; first.Count != 2 || first.Value == nil || *first.Value != 20 || second.Count != 1 || second.Value != nil {
			t.Fatalf("grouped series %+v", grouped)
		}
		// Stored live evidence tells the rows by the sketch it holds.
		sketch := func(values ...float64) *engine.DurationSketchSnapshot {
			out := engine.NewDurationSketch()
			for _, ms := range values {
				out.Add(ms * float64(time.Millisecond))
			}
			snapshot := out.Snapshot()
			return &snapshot
		}
		window := func(second int, count int64, avg float64, sketch *engine.DurationSketchSnapshot) *LiveMetrics {
			return &LiveMetrics{Timestamp: start.Add(time.Duration(second) * time.Second), NativeEvidence: &storage.NativeIntervalEvidence{Version: 2, WindowSeconds: 1,
				Dimensions: map[string]map[string]storage.NativeIntervalMetric{"action": {"Open list": {Count: count, Avg: avg, P95: avg, DurationSketch: sketch}}}}}
		}
		history := []*LiveMetrics{window(1, 10, 100, sketch(100)), window(2, 1, 300, sketch(300)), window(12, 5, 0, sketch())}
		for mode, average := range map[string]float64{"merged": 200, "": 100} {
			query := nativeEvidenceQuery("live")
			query.LiveBucketMode, query.Aggregation = mode, "avg"
			live, err := buildNativeLiveEvidence(t.Context(), start, history, query)
			if err != nil {
				t.Fatal(err)
			}
			points := live.Series[0].Points
			if first, last := points[0], points[len(points)-1]; first.Value == nil || *first.Value != average || last.Count != 5 || last.Value != nil {
				t.Fatalf("live %q: %+v", mode, points)
			}
		}
	})
	t.Run("release trend", func(t *testing.T) {
		if deltas := computeTrendDeltas(ReleaseTrendPoint{AvgResponseMs: 400}, ReleaseTrendPoint{ResponseNotTimed: true}); deltas.AvgResponseMsDelta != 0 || deltas.AvgResponsePctDelta != 0 {
			t.Fatalf("deltas %+v", deltas)
		}
	})
	t.Run("goal sizing", func(t *testing.T) {
		report := &RunArchiveReport{ByGroup: map[string]RunArchiveActionStats{"Mobile": {Transactions: 5, NotTimed: 5}}}
		if _, _, err := baselineGroupART(report, "Mobile", true); err == nil || !strings.Contains(err.Error(), "was timed") {
			t.Fatalf("sizing from a group without a timed step: %v", err)
		}
	})
}

// An interval of which no attempt was timed is a gap in the P95: between two
// intervals over the limit it does not end the breach, and reads as no time.
func TestAnIntervalWithoutATimedAttemptIsAGap(t *testing.T) {
	limit := 2000.0
	summaries := breachSummaries(4000, 0, 4000)
	summaries[1].NotTimed, summaries[1].PercentileQuality = 10, archivePercentileQualityUnavailable
	windows := buildRunArchiveBreachWindows(breachTestReport(&limit, nil), summaries)
	if len(windows.Raw) != 1 || windows.Raw[0].StartMs != breachMs(0) || windows.Raw[0].EndMs != breachMs(2) {
		t.Fatalf("breach periods %+v", windows.Raw)
	}
	if len(windows.Sustained) != 1 {
		t.Fatalf("sustained %+v", windows.Sustained)
	}
	// An interval that measured 0 ms still ends it.
	summaries[1].NotTimed, summaries[1].PercentileQuality = 0, ""
	if windows := buildRunArchiveBreachWindows(breachTestReport(&limit, nil), summaries); len(windows.Raw) != 2 {
		t.Fatalf("breach periods of timed intervals %+v", windows.Raw)
	}

	summaries[1].NotTimed, summaries[1].PercentileQuality = 10, archivePercentileQualityUnavailable
	var csv bytes.Buffer
	if err := writeArchiveSummariesCSV(summaries, &csv); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(csv.String(), "\n"); !strings.Contains(lines[2], ",,,,,unavailable,") && !strings.Contains(lines[2], ",,,,unavailable,") {
		t.Fatalf("csv %q", lines[2])
	}
	if point := reportIntervalPointFrom(summaries[1]); point.HasAverage || point.Percentiles {
		t.Fatalf("chart point %+v", point)
	}
	report := &RunArchiveReport{SummaryTimeline: []RunArchiveSummaryPoint{{Timestamp: summaries[0].Timestamp, TotalTx: 10, P95Ms: 4000}, {Timestamp: summaries[1].Timestamp, TotalTx: 10, NotTimed: 10, PercentileQuality: archivePercentileQualityUnavailable}, {Timestamp: summaries[2].Timestamp, TotalTx: 10, P95Ms: 4000}}}
	if chart := string(buildReportCharts(report).ResponseTime); chart == "" || strings.Contains(chart, "NaN") {
		t.Fatalf("the response-time chart is not drawn with a gap: %q", chart)
	}
	if !slices.ContainsFunc(reportDocumentChartSpecs(report), func(spec reportDocumentChartSpec) bool {
		return spec.ID == "response-time" && reportChartHasGaps(spec.Series[0].Values)
	}) {
		t.Fatal("the document chart has no gap")
	}
	series := agentFindingSeries(report, AgentFinding{})
	if series == nil || len(series.Points) != 2 {
		t.Fatalf("agent series %+v", series)
	}

	// A sustained P99 stop neither counts such a window nor starts again.
	consecutive := 2
	runner := &TestRunner{}
	test := &ManagedTest{Status: "RUNNING"}
	thresholds := ThresholdSettings{MaxP99LatencyMs: &limit, P99LatencyStopConsecutiveSamples: &consecutive}
	stops := []bool{}
	for _, live := range []*LiveMetrics{{TotalTx: 1, P99Ms: 4000}, {TotalTx: 1, NotTimed: 1, PercentileQuality: archivePercentileQualityUnavailable}, {TotalTx: 1, P99Ms: 4000}} {
		stops = append(stops, runner.shouldStopForSustainedP99(test, live, thresholds))
	}
	if !slices.Equal(stops, []bool{false, false, true}) {
		t.Fatalf("stops %v", stops)
	}
}

// A stage's P95 is over its timed attempts, so the stage at which the limit
// was crossed is the one whose screens were too slow.
func TestLoadStagesLeaveOutStepsThatWereNotTimed(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	sketch := func(ms int, n int) *engine.DurationSketchSnapshot {
		out := engine.NewDurationSketch()
		for range n {
			out.Add(float64(time.Duration(ms) * time.Millisecond))
		}
		snapshot := out.Snapshot()
		return &snapshot
	}
	stage := func(index, vusers int, ms, timed int, notTimed int64) IntervalSummaryRecord {
		record := IntervalSummaryRecord{Timestamp: at.Add(time.Duration(index+1) * time.Second), SampleWindowSeconds: 1, TotalTx: int64(timed) + notTimed, NotTimed: notTimed,
			LoadLevels: []ActiveLoadLevel{{Group: "Mobile", StageIndex: index, TargetVUsers: vusers, Duration: "1s"}},
			Groups:     map[string]*GroupLiveMetrics{"Mobile": {Transactions: int64(timed) + notTimed, NotTimed: notTimed, TPS: 1}}}
		if timed > 0 {
			record.LoadLevelDurationSketches = map[string]*engine.DurationSketchSnapshot{"Mobile": sketch(ms, timed)}
		}
		return record
	}
	levels := buildRunArchiveLoadLevelSummaries([]IntervalSummaryRecord{stage(0, 1, 500, 10, 0), stage(1, 2, 3000, 2, 98), stage(2, 3, 3000, 0, 50)})
	if len(levels) != 3 || levels[1].P95Ms < 2900 || levels[1].P95Ms > 3100 || levels[2].hasP95() || levels[2].NotTimed != 50 {
		t.Fatalf("levels %+v", levels)
	}
	curve := buildRunArchiveScalability(levels, nil, nil, 2000)
	if curve.SLACrossedAtVUsers == nil || *curve.SLACrossedAtVUsers != 2 || curve.Points[1].NotTimed || !curve.Points[2].NotTimed {
		t.Fatalf("scalability %+v", curve)
	}
	view := (&runArchiveHTMLReportData{Report: &RunArchiveReport{Scalability: curve}}).ScalabilityView()
	if view == nil || view.Rows[2].P95 != "Not timed" || view.Rows[1].P95 == "Not timed" {
		t.Fatalf("view %+v", view)
	}
}

// The load comparison weights an average by the attempts that were timed.
func TestLoadComparisonAveragesTimedAttempts(t *testing.T) {
	interval := transactionIntervalAccumulator{Distribution: &loadComparisonDistribution{}}
	interval.add(TransactionEvent{Success: true, DurationMs: 900})
	interval.add(TransactionEvent{Success: true, DurationMs: untimedCommandMs, PropertyDimensions: map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}})
	if interval.Transactions != 2 || interval.NotTimed != 1 || interval.DurationTotal != 900 {
		t.Fatalf("interval %+v", interval)
	}
}

// Rows of transactions the engine recorded around a step that may include
// the driver's idle wait say so: a comparison with a run without the wait
// does not judge their times.
func TestBaselineDoesNotJudgeEngineTransactionsHoldingTheIdleWait(t *testing.T) {
	record, _ := runScreenSteps(t, nil, 2, screenStep("Waits", map[string]any{"ms": 20, "idle_wait": true}), screenStep("Settles", map[string]any{"ms": 20}))
	data, err := os.ReadFile(filepath.Join(record.ArchivePath, "transactions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	engineRows := map[string]TransactionEvent{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var row TransactionEvent
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		if row.BusinessTransaction {
			engineRows[row.ActionName] = row
		}
	}
	if len(engineRows) != 2 {
		t.Fatalf("engine rows %v", engineRows)
	}
	server, store := baselineTestServer(t)
	request := BaselineComparisonRequest{Population: "transaction", RegressionMetrics: []string{"successful_p95"}}
	policy := defaultBaselineComparisonPolicy()
	read := func(id, step string, latency float64) *baselineComparisonRun {
		test := comparisonArchiveFixture(t, server, store, id, latency, 100)
		path := filepath.Join(server.runner.archives[id].ArchivePath, "transactions.jsonl")
		fixture, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var rows []any
		for _, line := range strings.Split(strings.TrimSpace(string(fixture)), "\n") {
			var planned TransactionEvent
			if err := json.Unmarshal([]byte(line), &planned); err != nil {
				t.Fatal(err)
			}
			row := engineRows[step]
			row.Timestamp, row.Group, row.DurationMs, row.ActionName = planned.Timestamp, planned.Group, planned.DurationMs, "Open list"
			rows = append(rows, row)
		}
		writeJSONL(t, path, rows...)
		run, err := server.readBaselineComparisonRun(t.Context(), test, request, policy)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	waits, settles, slower := read("waits", "Waits", 200), read("settles", "Settles", 100), read("slower", "Settles", 200)
	for name, test := range map[string]struct {
		current *baselineComparisonRun
		status  string
	}{"one side waits": {waits, "not_evaluated"}, "neither waits": {slower, "regressed"}} {
		request.BaselineIDs = []string{"settles"}
		out := compareBaselineRuns(test.current, []*baselineComparisonRun{settles}, request, policy)
		if out == nil || len(out.Verdict.Evidence) == 0 {
			t.Fatalf("%s: %+v", name, out)
		}
		for _, evidence := range out.Verdict.Evidence {
			if evidence.Status != test.status || strings.HasPrefix(evidence.Reason, baselineIdleWaitOneSide) != (test.status == "not_evaluated") {
				t.Fatalf("%s: %+v", name, evidence)
			}
		}
	}
}

// A window without a timed attempt neither starts nor ends a breach of the
// live P95 goal, and stops no run by itself.
func TestLiveP95GoalHoldsItsBreachAcrossAWindowThatWasNotTimed(t *testing.T) {
	limit, maxErrors := 2000.0, 5.0
	config := &GoalConfig{P95LatencyMs: &limit, MaxErrorPct: &maxErrors, StopOnSLABreach: true, SLABreachWindow: "30s"}
	slow := &LiveMetrics{P95Ms: 4000, TotalTx: 1}
	fast := &LiveMetrics{P95Ms: 500, TotalTx: 1}
	untimed := &LiveMetrics{TotalTx: 1, NotTimed: 1, PercentileQuality: archivePercentileQualityUnavailable}
	untimedFailed := &LiveMetrics{TotalTx: 1, TotalErrors: 1, ErrorPct: 100, NotTimed: 1, NotTimedErrors: 1, PercentileQuality: archivePercentileQualityUnavailable}
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		windows []*LiveMetrics // ten seconds apart
		stopAt  int            // -1: never
		breach  bool           // after the last window
	}{
		"held":                {[]*LiveMetrics{slow, untimed, slow, untimed, slow}, 4, true},
		"held through error":  {[]*LiveMetrics{slow, untimedFailed, untimed, slow}, 3, true},
		"no stop on untimed":  {[]*LiveMetrics{slow, untimed, untimed, untimed, untimed}, -1, true},
		"ended by a fast one": {[]*LiveMetrics{slow, untimed, fast, slow, untimed}, -1, true},
		"not another goal's":  {[]*LiveMetrics{slow, untimed, untimed, untimed, untimedFailed}, -1, true},
		"none started":        {[]*LiveMetrics{fast, untimed, untimed, untimed, untimed}, -1, false},
		"error breach ends":   {[]*LiveMetrics{untimedFailed, untimed, untimed, untimed, untimed}, -1, false},
	} {
		t.Run(name, func(t *testing.T) {
			state, stopped := &goalControllerState{}, -1
			var last goalControllerUpdate
			for index, live := range tc.windows {
				last = evaluateGoalController(start.Add(time.Duration(index)*10*time.Second), 1, live, config, state)
				if last.ShouldStop && stopped < 0 {
					stopped = index
				}
			}
			if stopped != tc.stopAt || last.Status.BreachActive != tc.breach || last.Status.LatencyBreached != tc.breach {
				t.Fatalf("stopped at %d, want %d; last status %+v, want breach %v", stopped, tc.stopAt, last.Status, tc.breach)
			}
		})
	}
}

// An error breach in between does not make a P95 breach forget itself.
func TestP95BreachPeriodSurvivesAnUntimedIntervalWithErrors(t *testing.T) {
	limit, maxErrors, high, low, none, all := 2000.0, 5.0, 4000.0, 500.0, 0.0, 100.0
	windows := rawBreachWindows([]breachPoint{
		{t: 0, p95: &high, errorPct: &none}, {t: 1000, errorPct: &all, notTimed: true}, {t: 2000, errorPct: &none, notTimed: true},
		{t: 3000, p95: &high, errorPct: &none}, {t: 4000, p95: &low, errorPct: &none},
	}, &limit, &maxErrors)
	if len(windows) != 1 || windows[0].StartMs != 0 || windows[0].EndMs != 3000 {
		t.Fatalf("breach periods = %+v, want one from 0 to 3000", windows)
	}
	// A period that ended, by a fast interval or a lost one, holds nothing.
	for name, end := range map[string]breachPoint{"fast": {t: 1000, p95: &low, errorPct: &none}, "lost": {t: 1000, gap: true}} {
		windows = rawBreachWindows([]breachPoint{
			{t: 0, p95: &high, errorPct: &none}, end, {t: 2000, errorPct: &all, notTimed: true},
			{t: 3000, errorPct: &none, notTimed: true}, {t: 4000, errorPct: &all, notTimed: true},
		}, &limit, &maxErrors)
		if len(windows) != 3 {
			t.Fatalf("%s: breach periods = %+v, want three", name, windows)
		}
	}
}

// Transactions stored under one name keep their count of untimed attempts.
func TestStoredTransactionsKeepTheirNotTimedCount(t *testing.T) {
	restored := intervalTransactionRecordsToLiveMetrics(map[string]*storage.IntervalTransactionRecord{"Open": {Name: "Open", Count: 20, AvgMs: 2000, NotTimed: 10}})
	// Evidence without a sketch cannot tell, and must not overwrite the count.
	live := &LiveMetrics{NotTimed: 10, Transactions: restored, NativeEvidence: &storage.NativeIntervalEvidence{
		Dimensions: map[string]map[string]storage.NativeIntervalMetric{"transaction": {"Open": {Count: 20}}}}}
	restoreTransactionsNotTimed(live)
	if got := live.Transactions["Open"]; got == nil || got.NotTimed != 10 || got.AvgMs != 2000 || got.PercentileQuality == archivePercentileQualityUnavailable {
		t.Fatalf("restored transaction = %+v", got)
	}
}
