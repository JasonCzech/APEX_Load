package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// exerciseCICheckSummaryRefresh takes a completed, successful Check through the
// analyses of its run: each reaches the summary once, whatever fails on the way,
// and the conclusion sent and stored is always the one the Check has.
func exerciseCICheckSummaryRefresh(t *testing.T, server *Server, store *storage.SQLiteStore, state *ciCheckStubState, run *ManagedTest) {
	t.Helper()
	t.Setenv(envRCAV2PresentProjects, run.ProjectID)
	server.runner.mu.Lock()
	managed := server.runner.tests[run.ID]
	previous := *managed
	managed.Status, managed.LiveMetrics = run.Status, run.LiveMetrics
	server.runner.mu.Unlock()
	t.Cleanup(func() {
		server.runner.mu.Lock()
		defer server.runner.mu.Unlock()
		if managed := server.runner.tests[run.ID]; managed != nil {
			managed.Status, managed.LiveMetrics = previous.Status, previous.LiveMetrics
		}
	})
	_, _, sent, _, _ := state.snapshot()
	// refreshed runs the periodic pass and returns the summaries it sent.
	refreshed := func() []string {
		t.Helper()
		server.reconcileIncompleteCIGitHubChecks(context.Background())
		_, _, count, _, updates := state.snapshot()
		var summaries []string
		for _, update := range updates[sent:count] {
			if update["status"] != "completed" || update["conclusion"] != "success" {
				t.Fatalf("a refresh sent %v %v", update["status"], update["conclusion"])
			}
			output, _ := update["output"].(map[string]any)
			summaries = append(summaries, fmt.Sprint(output["summary"]))
		}
		sent = count
		return summaries
	}
	link := func() *storage.GitHubCheckLink {
		t.Helper()
		stored, err := storedCIGitHubCheck(store, run.ID)
		if err != nil || stored == nil || stored.Status != "completed" || stored.Conclusion != "success" {
			t.Fatalf("%+v %v", stored, err)
		}
		return stored
	}
	refuse := func(answer func(http.ResponseWriter)) {
		state.mu.Lock()
		defer state.mu.Unlock()
		state.refuse = answer
	}
	retryNow := func() {
		server.ciCheckSummaries.mu.Lock()
		defer server.ciCheckSummaries.mu.Unlock()
		server.ciCheckSummaries.retries, server.ciCheckSummaries.pausedUntil = nil, time.Time{}
	}
	at := time.Now().UTC().Add(-time.Hour)
	analyze := func(state string, assessment *rca.Assessment) string {
		t.Helper()
		at = at.Add(time.Minute)
		body, err := json.Marshal(rcaAnalysisPayload{Assessment: assessment})
		if err != nil {
			t.Fatal(err)
		}
		created, _, err := store.CreateRCAAnalysis(run.ProjectID, run.ID, sha256BytesHex([]byte(at.String())), []byte(`{}`), at)
		if err != nil || state == storage.RCAStateQueued {
			if err != nil {
				t.Fatal(err)
			}
			return created.ID
		}
		if _, err := store.ClaimRCAAnalysis("w", at, time.Minute); err != nil {
			t.Fatal(err)
		}
		if ok, err := server.completeRCAAnalysis(store, created.ID, "w", state, body, at, "", "", 0, nil); err != nil || !ok {
			t.Fatal(ok, err)
		}
		return created.ID
	}
	if got := refreshed(); len(got) != 0 {
		t.Fatalf("refreshed without an analysis: %v", got)
	}

	// The analysis ends after the Check.
	first := analyze(storage.RCAStateCompleted, narrativeTestAssessment(rca.ConfidenceHigh))
	summaries := refreshed()
	if len(summaries) != 1 || link().SummaryAnalysisID != first {
		t.Fatalf("%d refreshes, marker %q", len(summaries), link().SummaryAnalysisID)
	}
	for _, want := range []string{`Checkout · p95 latency +300 ms`, "Root-cause impact:", "[Open the root cause](https://apex.example.test/#/report/" + run.ID, "| P95 latency |"} {
		if !strings.Contains(summaries[0], want) {
			t.Errorf("no %q in\n%s", want, summaries[0])
		}
	}
	if got := refreshed(); len(got) != 0 {
		t.Fatalf("published twice: %v", got)
	}
	// A crash before the marker was written repeats the refresh.
	if _, err := store.MarkGitHubCheckSummaryPublished(link().ID, "success", "before-the-crash"); err != nil {
		t.Fatal(err)
	}
	if got := refreshed(); len(got) != 1 || link().SummaryAnalysisID != first {
		t.Fatalf("after a crash: %d refreshes, marker %q", len(got), link().SummaryAnalysisID)
	}

	// A re-analysis is published when it ends, not before.
	reanalyzed := narrativeTestAssessment(rca.ConfidenceMedium)
	second := analyze(storage.RCAStateCompleted, reanalyzed)
	refuse(func(w http.ResponseWriter) { w.Header().Set("Retry-After", "120"); http.Error(w, "slow down", 429) })
	if got := refreshed(); len(got) != 1 || link().SummaryAnalysisID != first {
		t.Fatalf("rate limited: %d refreshes, marker %q", len(got), link().SummaryAnalysisID)
	}
	if wait := time.Until(server.ciCheckSummaries.pausedUntil); wait < time.Minute || wait > 2*time.Minute {
		t.Fatalf("paused for %s", wait)
	}
	refuse(nil)
	server.ciCheckSummaries.retries = nil
	if got := refreshed(); len(got) != 0 {
		t.Fatalf("sent during the pause: %v", got)
	}
	retryNow()
	// GitHub's answer is checked: another conclusion is not taken for this one's.
	refuse(func(w http.ResponseWriter) {
		writeJSON(w, http.StatusOK, map[string]any{"id": 77, "status": "completed", "conclusion": "failure", "html_url": "https://github.example/77", "external_id": run.ID, "head_sha": link().CommitSHA})
	})
	if got := refreshed(); len(got) != 1 || link().SummaryAnalysisID != first {
		t.Fatalf("a wrong answer: %d refreshes, marker %q", len(got), link().SummaryAnalysisID)
	}
	refuse(nil)
	if got := refreshed(); len(got) != 0 {
		t.Fatalf("retried at once: %v", got)
	}
	retryNow()
	if got := refreshed(); len(got) != 1 || !strings.Contains(got[0], "medium confidence") || link().SummaryAnalysisID != second {
		t.Fatalf("after the limit: %v, marker %q", got, link().SummaryAnalysisID)
	}

	// The run is judged otherwise now: the Check keeps what it says.
	third := analyze(storage.RCAStateCompleted, narrativeTestAssessment(rca.ConfidenceLow))
	server.runner.mu.Lock()
	server.runner.tests[run.ID].Status = "ABORTED"
	server.runner.mu.Unlock()
	if got := refreshed(); len(got) != 0 || link().SummaryAnalysisID != second {
		t.Fatalf("another conclusion: %v", got)
	}
	server.runner.mu.Lock()
	server.runner.tests[run.ID].Status = "COMPLETE"
	server.runner.mu.Unlock()
	retryNow()
	// So does one whose project no longer presents root cause.
	t.Setenv(envRCAV2PresentProjects, "another")
	if got := refreshed(); len(got) != 0 {
		t.Fatalf("not presented: %v", got)
	}
	t.Setenv(envRCAV2PresentProjects, run.ProjectID)
	retryNow()
	if got := refreshed(); len(got) != 1 || link().SummaryAnalysisID != third {
		t.Fatalf("%d refreshes, marker %q", len(got), link().SummaryAnalysisID)
	}
}

// A refresh may add the analysis to what a Check says, and change nothing else.
func TestCICheckSummaryRefusal(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/repos/octo/apex/check-runs/7") {
			http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": 7, "output": map[string]any{"summary": "a\n" + ciGitHubCheckOutcomeRow("sla_failed") + "\nb"}})
	}))
	defer stub.Close()
	client := &githubClient{http: stub.Client(), apiBase: stub.URL, allowed: map[string]struct{}{"127.0.0.1": {}}}
	for name, tc := range map[string]struct {
		outcome, conclusion string
		unverified          bool
		check               int64
		want                string
	}{
		"passed":                   {"passed", "success", false, 0, ""},
		"the same failure":         {"sla_failed", "failure", false, 7, ""},
		"another failure":          {"execution_error", "failure", false, 7, "not what the Check says"},
		"the Check cannot be read": {"sla_failed", "failure", false, 8, "404"},
		"passed now":               {"passed", "failure", false, 7, "not the Check's conclusion"},
		"no evidence now":          {"execution_error", "failure", true, 7, errCICheckSummaryWaits.Error()},
		"pending":                  {"monitoring_pending", "failure", false, 7, errCICheckSummaryWaits.Error()},
	} {
		err := ciCheckSummaryRefusal(ciRunResponse{Outcome: tc.outcome, terminalEvidenceVerified: !tc.unverified}, tc.conclusion, func() (*githubCheckRun, error) {
			return client.GetCheckRun(context.Background(), "octo", "apex", tc.check)
		})
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestRCAAnswerLine(t *testing.T) {
	sameDay, nextDay := time.Date(2026, 10, 5, 13, 0, 0, 0, time.UTC), time.Date(2026, 10, 6, 1, 0, 0, 0, time.UTC)
	baseline := 600.0
	for name, tc := range map[string]struct {
		edit func(*rca.Assessment)
		at   *time.Time
		want string
	}{
		"supported": {nil, &sameDay, "Checkout · p95 latency +300 ms from 12:03 UTC: Resource pressure, high confidence"},
		"baseline":  {func(a *rca.Assessment) { a.Anomalies[1].ReferenceMedian = &baseline }, &sameDay, "Checkout · p95 latency +300 ms (+50%) from 12:03 UTC: Resource pressure, high confidence"},
		"dated":     {nil, &nextDay, "Checkout · p95 latency +300 ms from 2026-10-05 12:03 UTC: Resource pressure, high confidence"},
		"tied": {func(a *rca.Assessment) {
			a.Hypotheses[1].SecondaryTo, a.Hypotheses[1].Score, a.Hypotheses[1].Confidence = "", a.Hypotheses[0].Score, a.Hypotheses[0].Confidence
		}, &sameDay, "Checkout · p95 latency +300 ms from 12:03 UTC: Resource pressure or Slow query, high confidence"},
		"invalid": {func(a *rca.Assessment) { a.Validity.Verdict = rca.ValidityInvalid }, &sameDay, "Invalid run: Checkout · p95 latency +300 ms from 12:03 UTC: Resource pressure, high confidence"},
		"unsupported": {func(a *rca.Assessment) {
			a.Outcome, a.Hypotheses, a.UnexplainedSymptoms = rca.OutcomeNoSupportedHypothesis, nil, []string{"slow", "login"}
		}, &sameDay, "Checkout · p95 latency +300 ms from 12:03 UTC: no cause supported"},
		"insufficient": {func(a *rca.Assessment) {
			a.Outcome, a.Hypotheses, a.UnexplainedSymptoms = rca.OutcomeInsufficientEvidence, nil, []string{"slow"}
		}, &sameDay, "Checkout · p95 latency +300 ms from 12:03 UTC: too little evidence to judge a cause"},
		"no symptom": {func(a *rca.Assessment) { *a = *noSymptomNarrativeAssessment() }, &sameDay, ""},
		"unknown symptom": {func(a *rca.Assessment) {
			a.Hypotheses[0].ConfidenceSymptom, a.Hypotheses[0].Symptoms = "gone", []string{"gone"}
		}, &sameDay, ""},
	} {
		a := narrativeTestAssessment(rca.ConfidenceHigh)
		if tc.edit != nil {
			tc.edit(a)
		}
		if got := rcaAnswerLine(a, tc.at); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestGitHubRetryAfterReadsRateLimits(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		status int
		header http.Header
		want   time.Duration
	}{
		{429, nil, time.Minute},
		{429, http.Header{"Retry-After": {"90"}}, 90 * time.Second},
		{403, http.Header{"Retry-After": {"5"}}, time.Minute},
		{403, http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"1800000600"}}, 10 * time.Minute},
		{403, http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"9900000000"}}, time.Hour},
		{403, http.Header{"X-Ratelimit-Remaining": {"40"}}, 0},
		{500, http.Header{"Retry-After": {"90"}}, 0},
	} {
		if tc.header == nil {
			tc.header = http.Header{}
		}
		if got := githubRetryAfter(&http.Response{StatusCode: tc.status, Header: tc.header}, `{"message":"Resource not accessible by integration"}`, now); got != tc.want {
			t.Errorf("%d %v: %s, want %s", tc.status, tc.header, got, tc.want)
		}
	}
}

// GitHub may refuse for a secondary limit with a 403 that only its message explains.
func TestGitHubRetryAfterReadsSecondaryLimitText(t *testing.T) {
	refused := &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}}
	if got := githubRetryAfter(refused, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes"}`, time.Now()); got != time.Minute {
		t.Errorf("%s", got)
	}
}

// A name or a summary cannot mention a channel or make a link in Slack.
func TestSlackNotificationEscapesMarkup(t *testing.T) {
	event := NotificationEvent{Type: "test_completed", TestName: "<!channel> A&B", Summary: "<https://evil.test|open the report>", Conditions: []string{"<@U1>"}}
	payload := buildSlackNotificationPayload(event)
	text := fmt.Sprint(payload["text"], notificationSlackFields(event))
	if strings.ContainsAny(text, "<>") || !strings.Contains(text, "&lt;!channel&gt; A&amp;B") {
		t.Error(text)
	}
}

// Every channel opens the root cause where the controller knows its address, and
// says nothing of it otherwise.
func TestRCANotificationsLinkTheRootCause(t *testing.T) {
	event := func() NotificationEvent {
		return rcaAnalysisCompletedEvent(&storage.RCAAnalysis{ID: "analysis", TestID: "run", Revision: 1}, narrativeTestAssessment(rca.ConfidenceHigh), nil)
	}
	render := func(e NotificationEvent) map[string]string {
		out := map[string]string{}
		for name, payload := range map[string]any{
			"slack": buildSlackNotificationPayload(e), "teams": buildTeamsNotificationPayload(e), "grafana": buildGrafanaNotificationPayload(e),
			"dynatrace": buildDynatraceNotificationPayload(NotificationWebhookSettings{}, e), "webhook": e, "cloudevent": buildCloudEventNotificationPayload(NotificationWebhookSettings{}, e),
		} {
			var b strings.Builder
			encoder := json.NewEncoder(&b)
			encoder.SetEscapeHTML(false)
			if err := encoder.Encode(payload); err != nil {
				t.Fatal(err)
			}
			out[name] = b.String()
		}
		return out
	}
	for _, public := range []string{"", "apex.example.test"} {
		t.Setenv("APEXLOAD_PUBLIC_URL", public)
		e := event()
		if e.Links != nil {
			t.Fatalf("%q links %+v", public, e.Links)
		}
		for name, body := range render(e) {
			if strings.Contains(body, notificationLinkText) || strings.Contains(body, "root_cause_url") || strings.Contains(body, `"root_cause":`) {
				t.Errorf("%q %s: %s", public, name, body)
			}
		}
	}
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apex.example.test")
	e := event()
	link := "https://apex.example.test/" + rcaReportLink("run", "analysis", "h1")
	if e.Links == nil || e.Links.RootCause != link || !slices.Contains(e.Conditions, rcaReportCondition+link) {
		t.Fatalf("links %+v conditions %v", e.Links, e.Conditions)
	}
	escaped := strings.ReplaceAll(link, "&", "&amp;")
	for name, want := range map[string]string{
		"slack": "<" + escaped + "|" + notificationLinkText + ">", "teams": `"url":"` + link + `"`, "grafana": `<a href=\"` + escaped + `\">`,
		"dynatrace": `"apexload.root_cause_url":"` + link + `"`, "webhook": `"links":{"root_cause":"` + link + `"}`, "cloudevent": `"root_cause":"` + link + `"`,
	} {
		if body := render(e)[name]; !strings.Contains(body, want) {
			t.Errorf("%s lacks %q: %s", name, want, body)
		}
	}
}
