package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

func rcaGetJSON(t *testing.T, server *Server, path string, out any) {
	t.Helper()
	if reply := timeslotRequest(t, server, http.MethodGet, path, nil); reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), out) != nil {
		t.Fatalf("%s: %d %s", path, reply.Code, reply.Body.String())
	}
}

// TestRootCauseAnswerIsOneForEveryConsumer: whether the project presents an
// analysis or not, the report, its CSV, the two run-summary routes, AI explain and
// the brief name the same leading cause, or all none.
func TestRootCauseAnswerIsOneForEveryConsumer(t *testing.T) {
	server, store := baselineTestServer(t)
	const run = "rca-one-answer"
	exemplarArchiveFixture(t, server, store, run, func(i int, tx *TransactionEvent) {
		tx.DurationMs = 100 + float64(i%7)
	})
	completeRCAHistoryAnalysis(t, server, store, run, rcaAnalysisPayload{Assessment: reportRootCauseTestAssessment()}, time.Now(), false)
	base := "/api/v1/tests/" + run + "/archive"

	// v1 is what the routes answered before there was a resolver.
	v1 := func(raw map[string]any) map[string]any {
		out := maps.Clone(raw)
		delete(out, "resolved")
		delete(out, "generated_at")
		return out
	}
	var before map[string]any
	check := func(source, cause string) {
		t.Helper()
		var report RunArchiveReport
		rcaGetJSON(t, server, base+"/report", &report)
		var summary, wrapped map[string]any
		rcaGetJSON(t, server, base+"/root-cause", &summary)
		rcaGetJSON(t, server, base+"/ai-root-cause?provider=openai", &wrapped)
		if wrapped["provider"] != defaultAIProvider {
			t.Errorf("deterministic text is credited to %v", wrapped["provider"])
		}
		if before == nil {
			before = v1(summary)
			archived, err := server.archiveReadCaches().cachedRunArchiveReport(server.runner.archives[run])
			if err != nil {
				t.Fatal(err)
			}
			var built map[string]any
			raw, _ := json.Marshal(buildRunRootCauseSummary(run, archived))
			_ = json.Unmarshal(raw, &built)
			if delete(built, "generated_at"); !equalJSON(before, built) {
				t.Errorf("the v1 response changed by more than an addition: %v, want %v", before, built)
			}
		} else if after := v1(summary); !equalJSON(before, after) {
			t.Errorf("the run summary depends on the analysis: %v, was %v", after, before)
		}
		var explained AIExplainResponse
		reply := timeslotRequest(t, server, http.MethodPost, "/api/v1/ai/explain", map[string]any{"target_type": "report", "target_id": run})
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &explained) != nil {
			t.Fatalf("explain: %d %s", reply.Code, reply.Body.String())
		}
		decode := func(raw any) *ResolvedRootCause {
			out := &ResolvedRootCause{}
			body, _ := json.Marshal(raw)
			_ = json.Unmarshal(body, out)
			return out
		}
		leading := ""
		if len(report.RootCauseView.Hypotheses) > 0 {
			leading = report.RootCauseView.Hypotheses[0].Title
		}
		if report.RootCauseView.Source != source || leading != cause {
			t.Errorf("report = %s %q, want %s %q", report.RootCauseView.Source, leading, source, cause)
		}
		for name, resolved := range map[string]*ResolvedRootCause{"root-cause": decode(summary["resolved"]), "ai-root-cause": decode(wrapped["resolved"]), "explain": explained.Resolved} {
			if resolved == nil || resolved.Source != source || resolved.TopHypothesis != cause || resolved.Headline != report.RootCauseView.Summary || resolved.Reason == "" || (resolved.Confidence != "") != (cause != "") {
				t.Errorf("%s resolved = %+v", name, resolved)
			}
		}
		titles := []string{}
		for _, section := range explained.Sections {
			titles = append(titles, section.Title)
		}
		if explained.Summary != report.RootCauseView.Summary || slices.Contains(titles, "Root Cause") != (source == reportRootCauseV2) || !slices.Contains(titles, "Run Summary") {
			t.Errorf("explain = %q %v", explained.Summary, titles)
		}
		var brief AgentBrief
		rcaGetJSON(t, server, base+"/agent-brief", &brief)
		finding := agentFindingByKind(&brief, agentKindRCAHypothesis)
		if (finding != nil) != (cause != "") || finding != nil && !strings.Contains(finding.Title, "Likely cause #1: "+cause) || brief.RCA.Source != source {
			t.Errorf("brief = %+v, finding %+v", brief.RCA, finding)
		}
		csv := timeslotRequest(t, server, http.MethodGet, base+"/report?format=csv&profile=engineer", nil).Body.String()
		if !strings.Contains(csv, "rca,,source,"+source) || strings.Contains(csv, "rca,hypothesis_1,title,"+cause) != (cause != "") || strings.Contains(csv, "rca,hypothesis_1") != (cause != "") {
			t.Errorf("csv lacks the answer %q", cause)
		}
	}
	check(reportRootCauseV1, "")
	t.Setenv("APEXLOAD_RCA_V2_PRESENT_PROJECTS", storage.DefaultProjectID)
	check(reportRootCauseV2, "Resource pressure")
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// TestRootCauseResolverSaysWhy: without a presented, completed analysis the run
// summary stands in and says what became of the analysis.
func TestRootCauseResolverSaysWhy(t *testing.T) {
	server, store := baselineTestServer(t)
	const run = "rca-reasons"
	if err := store.SaveTest(&storage.TestRecord{ID: run, ProjectID: storage.DefaultProjectID, Name: "Reasons", Status: "COMPLETE", StartTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	report := consistencyMatrixReport()
	report.Manifest = &RunArchiveManifest{TestID: run}
	resolve := func(want string, notes int) {
		t.Helper()
		got := server.resolveRootCause(run, report)
		if got.View.Source != reportRootCauseV1 || got.Reason != want || len(got.View.Notes) != notes || len(got.View.Hypotheses) != 0 {
			t.Errorf("source %s, reason %q, notes %v; want %q", got.View.Source, got.Reason, got.View.Notes, want)
		}
	}
	resolve(rootCauseReasonNotShown, 0)
	t.Setenv("APEXLOAD_RCA_V2_PRESENT_PROJECTS", storage.DefaultProjectID)
	resolve(rootCauseNoteNotAnalyzed, 1)
	queued, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, run, strings.Repeat("d", 64), []byte(`{}`), time.Now())
	if err != nil || queued.State != storage.RCAStateQueued {
		t.Fatalf("queue: %+v %v", queued, err)
	}
	resolve(rootCauseNotePending, 1)
	if _, err := store.CancelRCAAnalysis(storage.DefaultProjectID, run, queued.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	resolve(rootCauseNoteCancelled, 1)
	completeRCAHistoryAnalysis(t, server, store, run, rcaAnalysisPayload{}, time.Now(), false)
	resolve(rootCauseNoteUnreadable, 1)
	t.Setenv("APEXLOAD_RCA_V2_PRESENT_PROJECTS", "")
	resolve(rootCauseNoteSaved, 1)

	// A render has no store: it shows what is attached, else the run summary.
	if got := resolvedRootCauseOf(run, report); got.View.Source != reportRootCauseV1 || got.Reason != rootCauseReasonReport {
		t.Errorf("without a store: %+v", got)
	}
	report.RootCauseView = &ReportRootCause{Source: reportRootCauseV2, AnalysisID: "an-1", Summary: "S", Hypotheses: []ReportRootCauseHypothesis{{Title: "Retries", Confidence: "low"}}}
	if got := resolvedRootCauseOf(run, report).resolved(); got.TopHypothesis != "Retries" || got.Confidence != "low" || got.AnalysisID != "an-1" {
		t.Errorf("an attached analysis: %+v", got)
	}
	if got := resolvedRootCauseOf(run, nil); got.View.Outcome != "unknown" {
		t.Errorf("no report: %+v", got.View)
	}
}

// TestRootCauseObservations: a v2 analysis carries what the run summary found and
// it does not judge, and never as a hypothesis.
func TestRootCauseObservations(t *testing.T) {
	report := &RunArchiveReport{Manifest: &RunArchiveManifest{TestID: "run", SLABreached: true}}
	report.Overview.Errors, report.Overview.ErrorPct = 9, 9
	report.Overview.Telemetry = &RunArchiveTelemetrySummary{Status: "degraded", DroppedResults: 3}
	report.Overview.GoalAttainment = &RunArchiveGoalAttainment{Windows: 4, UnderWindows: 2}
	report.ErrorPatterns = []RunArchiveErrorPattern{{Sample: "HTTP 503", Count: 9}}
	report.StatisticalFindings = make([]StatisticalFinding, 1)
	report.Completeness.Status, report.Completeness.ScorePct = "partial", 70
	report.OracleDB = &RunArchiveOracleDBEvidence{Samples: 2, MetricStats: map[string]RunArchiveExternalMetricStats{"oracle.db.lock_waits": {Peak: 12}}}
	report.DeviceSessionsUnopened = []DeviceSessionUnopened{{Group: "shop app", VUserID: 1, FailureReason: "no device"}, {Group: "shop app", VUserID: 2, FailureReason: "timed out"}, {Group: "shop app", VUserID: 3, FailureReason: "timed out"}}
	report.DeviceSessionsUnopenedOmitted = 4
	categories := func(detection string) []string {
		a := reportRootCauseTestAssessment()
		a.Detection.Status = detection
		view := reportRootCauseFromV2(a, nil)
		_, findings := summarizeRunHealth("run", report)
		hypotheses := len(view.Hypotheses)
		view.observe(report, findings)
		if len(view.Hypotheses) != hypotheses {
			t.Error("an observation is ranked as a hypothesis")
		}
		var out []string
		for _, o := range view.Observations {
			if o.Title == "" || o.Text == "" || o.Severity == "" || len(o.Evidence) == 0 {
				t.Errorf("incomplete observation %+v", o)
			}
			out = append(out, o.Category)
		}
		slices.Sort(out)
		return out
	}
	want := []string{observationCompleteness, observationDevices, observationErrorPattern, observationGoal, observationOracle, observationTelemetry}
	if got := categories(rca.DetectionComplete); !slices.Equal(got, want) {
		t.Errorf("observations = %v, want %v", got, want)
	}
	if got := categories(rca.DetectionSkipped); !slices.Contains(got, observationStatistical) {
		t.Errorf("without detection the statistical findings are lost: %v", got)
	}
	if got := reportDeviceObservations(report)[0].Text; got != `7 VUsers opened no device session, in shop app. The commonest error was "timed out".` {
		t.Errorf("devices: %q", got)
	}

	// The brief has those with no kind of their own, whichever the source, and
	// quotes them as untrusted.
	answer := (*Server)(nil).resolveRootCause("run", report)
	report.RootCauseView = answer.View
	brief := agentObservationFindings("run", report)
	if len(brief) != 3 || len(agentRCAFindings("run", report)) != 0 {
		t.Errorf("brief = %+v", brief)
	}
	for _, f := range brief {
		if f.Kind != agentKindEnvironment || f.Untrusted == nil || strings.Contains(f.Title, "timed out") {
			t.Errorf("brief finding %+v", f)
		}
	}

	many := make([]RootCauseFinding, 40)
	for i := range many {
		many[i] = RootCauseFinding{Category: "protocol", Severity: "warning", Title: "Advisory", Detail: "x"}
	}
	view := ReportRootCause{Source: reportRootCauseV2}
	if view.observe(&RunArchiveReport{}, many); len(view.Observations) != reportObservationRows || len(view.Notes) != 1 {
		t.Errorf("%d observations, notes %v", len(view.Observations), view.Notes)
	}
}
