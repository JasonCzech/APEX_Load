package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	rcaVerdictTestPath  = "/api/v1/tests/night-1/archive/root-cause/analyses/"
	rcaAcceptedTestPath = "/api/v1/projects/" + storage.DefaultProjectID + "/root-cause/accepted-causes"
	rcaTestDevice       = "Pixel 8 · Android 15"
)

// rcaVerdictServer has a breached run whose analysis found two causes: retries at
// a service, and the memory of a kind of device.
func rcaVerdictServer(t *testing.T) (server *Server, store *storage.SQLiteStore, analysis string, payload rcaAnalysisPayload) {
	t.Helper()
	payload = rcaHistoryPayload(t, "e", nil, nil, [2]string{"retries", "orders"}, [2]string{"device_memory_growth", rcaTestDevice})
	device := &payload.Assessment.Hypotheses[1]
	device.CauseLocus = "device:" + rcaTestDevice
	device.CauseKey, device.Confidence = rca.CauseKey(device.Signature, device.CauseLocus), rca.ConfidenceMedium
	payload.Assessment.Acceptance.Status = rca.AcceptanceBreached
	payload.Inputs.Archive, payload.Inputs.Engine = strings.Repeat("a", 64), "e"
	server, store, analyses := rcaHistoryServer(t, true, payload)
	t.Setenv(envRCAV2PresentProjects, storage.DefaultProjectID)
	return server, store, analyses[0], payload
}

func readRCAReply[T any](t *testing.T, reply *httptest.ResponseRecorder, code int) (out T) {
	t.Helper()
	if reply.Code != code {
		t.Fatalf("%d, want %d: %s", reply.Code, code, reply.Body.String())
	}
	if err := json.Unmarshal(reply.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, reply.Body.String())
	}
	return out
}

func TestRCAVerdictsOfAnAnalysis(t *testing.T) {
	server, store, analysis, _ := rcaVerdictServer(t)
	path := rcaVerdictTestPath + analysis + "/verdicts"
	read := func() string {
		return timeslotRequest(t, server, http.MethodGet, rcaVerdictTestPath+analysis, nil).Body.String()
	}
	before := read()
	give := func(body map[string]any) RCAVerdict {
		t.Helper()
		return readRCAReply[RCAVerdict](t, timeslotRequest(t, server, http.MethodPost, path, body), http.StatusCreated)
	}
	first := give(map[string]any{"hypothesis_id": "h2", "verdict": "confirmed", "note": "Seen in the\nheap dump."})
	if first.Text != "Confirmed: "+rcaSignatureTitle("device_memory_growth")+" · "+rcaTestDevice || first.CauseKey == "" || first.Author == "" || first.Revision != 1 || first.Note != "Seen in the\nheap dump." {
		t.Fatalf("%+v", first)
	}
	give(map[string]any{"hypothesis_id": "h2", "verdict": "rejected"})
	give(map[string]any{"hypothesis_id": "h1", "verdict": "actual_cause", "actual_signature": "slow_query", "actual_cause": "a rollout", "fault_start": time.Now().Add(-48 * time.Hour)})
	give(map[string]any{"verdict": "rejected"})
	list := readRCAReply[RCAVerdictList](t, timeslotRequest(t, server, http.MethodGet, path, nil), http.StatusOK)
	var said []string
	for _, v := range list.Verdicts {
		text := v.Text
		if v.SupersededAt != nil {
			text += " (superseded)"
		}
		said = append(said, text)
	}
	retries, memory := rcaSignatureTitle("retries")+" · orders", rcaSignatureTitle("device_memory_growth")+" · "+rcaTestDevice
	want := []string{"Confirmed: " + memory + " (superseded)", "Rejected: " + memory, "The actual cause was " + rcaSignatureTitle("slow_query") + ": a rollout, not " + retries, "No hypothesis was right"}
	if !slices.Equal(said, want) {
		t.Fatalf("%q", said)
	}
	// No verdict changes what the analysis says.
	if after := read(); after != before {
		t.Fatalf("a verdict changed the analysis:\n%s\n%s", before, after)
	}
	stored, err := store.ListRCAVerdicts(storage.DefaultProjectID, "night-1", analysis)
	if err != nil || stored[0].EvidenceDigest != strings.Repeat("a", 64) || stored[0].Engine != "e" || stored[0].CauseLocus != "device:"+rcaTestDevice {
		t.Fatalf("%+v %v", stored, err)
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "rca.verdict.create", Limit: 10})
	if err != nil || len(events) != 4 {
		t.Fatalf("%d audit events, %v", len(events), err)
	}

	// A verdict stays with its revision.
	next := completeRCAHistoryAnalysis(t, server, store, "night-1", rcaHistoryPayload(t, "e", nil, nil), time.Now(), true)
	if list := readRCAReply[RCAVerdictList](t, timeslotRequest(t, server, http.MethodGet, rcaVerdictTestPath+next+"/verdicts", nil), http.StatusOK); len(list.Verdicts) != 0 {
		t.Fatalf("%+v", list)
	}
	if reply := timeslotRequest(t, server, http.MethodPost, rcaVerdictTestPath+next+"/verdicts", map[string]any{"verdict": "rejected"}); reply.Code != http.StatusBadRequest {
		t.Fatalf("rejecting no hypotheses: %d", reply.Code)
	}
}

func TestRCAVerdictRefusals(t *testing.T) {
	server, store, analysis, _ := rcaVerdictServer(t)
	path := rcaVerdictTestPath + analysis + "/verdicts"
	day := func(n int) time.Time { return time.Now().AddDate(0, 0, n) }
	for name, body := range map[string]map[string]any{
		"no verdict":                 {"hypothesis_id": "h1"},
		"another verdict":            {"hypothesis_id": "h1", "verdict": "maybe"},
		"another hypothesis":         {"hypothesis_id": "h9", "verdict": "confirmed"},
		"confirmed nothing":          {"verdict": "confirmed"},
		"confirmed something else":   {"hypothesis_id": "h1", "verdict": "confirmed", "actual_cause": "x"},
		"no actual cause":            {"hypothesis_id": "h1", "verdict": "actual_cause"},
		"an unknown signature":       {"verdict": "actual_cause", "actual_signature": "gremlins"},
		"a long cause":               {"verdict": "actual_cause", "actual_cause": strings.Repeat("x", 513)},
		"a long note":                {"hypothesis_id": "h1", "verdict": "rejected", "note": strings.Repeat("x", 4097)},
		"a note of controls":         {"hypothesis_id": "h1", "verdict": "rejected", "note": "a\x00b"},
		"an end without a start":     {"hypothesis_id": "h1", "verdict": "rejected", "fault_end": day(-1)},
		"an end before the start":    {"hypothesis_id": "h1", "verdict": "rejected", "fault_start": day(-1), "fault_end": day(-2)},
		"over before the run began":  {"hypothesis_id": "h1", "verdict": "rejected", "fault_start": day(-20), "fault_end": day(-19)},
		"a time that is not a time":  {"hypothesis_id": "h1", "verdict": "rejected", "fault_start": "yesterday"},
		"a body that is over limits": {"hypothesis_id": "h1", "verdict": "rejected", "note": strings.Repeat("x", 20<<10)},
	} {
		if reply := timeslotRequest(t, server, http.MethodPost, path, body); reply.Code != http.StatusBadRequest && reply.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: %d %s", name, reply.Code, reply.Body.String())
		}
	}
	queued, _, err := store.CreateRCAAnalysis(storage.DefaultProjectID, "night-1", strings.Repeat("c", 64), []byte(`{}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for at, code := range map[string]int{queued.ID: http.StatusConflict, "missing": http.StatusNotFound} {
		if reply := timeslotRequest(t, server, http.MethodPost, rcaVerdictTestPath+at+"/verdicts", map[string]any{"verdict": "rejected"}); reply.Code != code {
			t.Errorf("%s: %d", at, reply.Code)
		}
	}
	if all, _ := store.ListRCAVerdicts(storage.DefaultProjectID, "night-1", analysis); len(all) != 0 {
		t.Fatalf("stored %+v", all)
	}
}

func TestRCAAcceptedCauseIsLabelledUntilItExpires(t *testing.T) {
	server, store, analysis, payload := rcaVerdictServer(t)
	keys := []string{payload.Assessment.Hypotheses[0].CauseKey, payload.Assessment.Hypotheses[1].CauseKey}
	accept := func(body map[string]any) *httptest.ResponseRecorder {
		return timeslotRequest(t, server, http.MethodPut, rcaAcceptedTestPath, body)
	}
	expires := time.Now().UTC().AddDate(0, 0, 30).Truncate(time.Second)
	for name, c := range map[string]struct {
		body map[string]any
		code int
	}{
		"no cause":          {map[string]any{"reason": "known", "expires_at": expires}, http.StatusBadRequest},
		"no reason":         {map[string]any{"cause_key": keys[0], "expires_at": expires}, http.StatusBadRequest},
		"no expiry":         {map[string]any{"cause_key": keys[0], "reason": "known"}, http.StatusBadRequest},
		"already expired":   {map[string]any{"cause_key": keys[0], "reason": "known", "expires_at": time.Now().Add(-time.Hour)}, http.StatusBadRequest},
		"for good":          {map[string]any{"cause_key": keys[0], "reason": "known", "expires_at": time.Now().AddDate(2, 0, 0)}, http.StatusBadRequest},
		"nobody found it":   {map[string]any{"cause_key": "other", "reason": "known", "expires_at": expires}, http.StatusNotFound},
		"another's to name": {map[string]any{"cause_key": "other", "reason": "known", "expires_at": expires, "test_id": "night-1", "analysis_id": analysis}, http.StatusNotFound},
	} {
		if reply := accept(c.body); reply.Code != c.code {
			t.Errorf("%s: %d %s", name, reply.Code, reply.Body.String())
		}
	}

	current := func() RCAAnalysisResponse {
		t.Helper()
		return readRCAReply[RCAAnalysisResponse](t, timeslotRequest(t, server, http.MethodGet, rcaVerdictTestPath+analysis, nil), http.StatusOK)
	}
	summary := func() *ReportRootCauseSummary {
		return server.rootCauseSummaries(context.Background(), storage.DefaultProjectID, []string{"night-1"})["night-1"]
	}
	ci := func() string {
		return server.ciRunRootCause(context.Background(), &ManagedTest{ID: "night-1", ProjectID: storage.DefaultProjectID}).Headline
	}
	before, headline := current(), ci()
	if s := summary(); s.TopHypothesis.Accepted != nil || s.AttentionHypothesis != nil {
		t.Fatalf("%+v", s)
	}

	saved := readRCAReply[RCAAcceptedCause](t, accept(map[string]any{"cause_key": keys[0], "reason": "the retry storm of the old gateway", "expires_at": expires}), http.StatusOK)
	if !saved.Active || saved.Place != "orders" || saved.Title != rcaSignatureTitle("retries") || !saved.ExpiresAt.Equal(expires) || !strings.HasPrefix(saved.Text, "Accepted until "+expires.Format("2006-01-02 15:04 UTC")+" by ") || !strings.HasSuffix(saved.Text, ": the retry storm of the old gateway") {
		t.Fatalf("%+v", saved)
	}
	got := current()
	if a := got.View.Hypotheses[0].Accepted; a == nil || a.Text != saved.Text || got.View.Hypotheses[1].Accepted != nil {
		t.Fatalf("%+v", got.View.Hypotheses)
	}
	if strength := got.View.Hypotheses[0].Strength(); strength != "high confidence, accepted" {
		t.Errorf("%s", strength)
	}
	// It is a label: the assessment, its summary and the breach stay.
	if got.View.AttentionHypothesisID != "h2" {
		t.Errorf("attention %q", got.View.AttentionHypothesisID)
	}
	got.View.Hypotheses[0].Accepted, got.View.AttentionHypothesisID = nil, ""
	if !reflect.DeepEqual(got, before) || got.View.Acceptance != rca.AcceptanceBreached {
		t.Fatalf("accepting a cause changed the analysis")
	}
	s := summary()
	if s.TopHypothesis.Accepted == nil || s.AttentionHypothesis == nil || s.AttentionHypothesis.ID != "h2" || s.Headline != before.View.Summary {
		t.Fatalf("%+v", s)
	}
	if got := ci(); got != headline+" This cause is accepted until "+rcaAcceptedUntil(expires)+". Not accepted: rank 2, "+s.AttentionHypothesis.Title+", "+s.AttentionHypothesis.Confidence+" confidence." {
		t.Errorf("CI %q", got)
	}
	history := rcaHistoryOf(t, server, "")
	if history.Causes[0].Accepted == nil || history.Causes[1].Accepted != nil || history.Runs[0].Found[0].Accepted == nil {
		t.Errorf("%+v", history)
	}
	handoff := readRCAReply[RCAHandoff](t, timeslotRequest(t, server, http.MethodGet, rcaVerdictTestPath+analysis+"/handoff?format=json&hypothesis=h1", nil), http.StatusOK)
	if !slices.Contains(handoff.Notes, saved.Text) {
		t.Errorf("handoff notes %q", handoff.Notes)
	}
	view, err := server.latestRootCauseV2(storage.DefaultProjectID, "night-1")
	if err != nil {
		t.Fatal(err)
	}
	findings := agentRCAFindings("night-1", &RunArchiveReport{RootCauseView: view})
	if findings[0].Severity != agentSeverityInfo || !strings.HasSuffix(findings[0].Title, "(accepted until "+rcaAcceptedUntil(expires)+")") || strings.Contains(findings[0].Title, "gateway") || findings[1].Severity == agentSeverityInfo {
		t.Errorf("%+v", findings)
	}
	if cut := reportRootCauseForProfile(view, RunArchiveReportProfile{RootCauseDetail: reportRootCauseDecision}); cut.Hypotheses[0].Accepted == nil {
		t.Error("the executive report does not say that the cause is accepted")
	}

	// Both accepted, nothing is left to look at.
	readRCAReply[RCAAcceptedCause](t, accept(map[string]any{"cause_key": keys[1], "reason": "known leak", "expires_at": expires}), http.StatusOK)
	if s := summary(); s.TopHypothesis.Accepted == nil || s.AttentionHypothesis != nil {
		t.Fatalf("%+v", s)
	}

	// Expired, it is listed and hides nothing.
	if _, err := store.AcceptRCACause(storage.RCAAcceptedCause{ProjectID: storage.DefaultProjectID, CauseKey: keys[0], Signature: "retries", Place: "orders", Reason: "known", CreatedBy: "ann", CreatedAt: time.Now().Add(-2 * time.Hour), ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	list := readRCAReply[RCAAcceptedCauseList](t, timeslotRequest(t, server, http.MethodGet, rcaAcceptedTestPath, nil), http.StatusOK)
	if len(list.Causes) != 2 || list.Causes[0].Active || !strings.HasPrefix(list.Causes[0].Text, "Was accepted until ") || !list.Causes[1].Active || list.Causes[1].Place != rcaTestDevice {
		t.Fatalf("%+v", list)
	}
	if h := current().View.Hypotheses; h[0].Accepted != nil || h[1].Accepted == nil {
		t.Fatalf("%+v", h)
	}
	if s := summary(); s.TopHypothesis.Accepted != nil || s.AttentionHypothesis != nil {
		t.Fatalf("%+v", s)
	}

	remove := rcaAcceptedTestPath + "?cause_key=" + url.QueryEscape(keys[1])
	for _, code := range []int{http.StatusNoContent, http.StatusNotFound} {
		if reply := timeslotRequest(t, server, http.MethodDelete, remove, nil); reply.Code != code {
			t.Fatalf("%d %s", reply.Code, reply.Body.String())
		}
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, rcaAcceptedTestPath, nil); reply.Code != http.StatusBadRequest {
		t.Fatal(reply.Code)
	}
	if h := current().View.Hypotheses; h[1].Accepted != nil {
		t.Fatalf("%+v", h)
	}
	for action, n := range map[string]int{"rca.cause.accept": 2, "rca.cause.unaccept": 1} {
		if events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: action, Limit: 10}); err != nil || len(events) != n {
			t.Errorf("%s: %d events, %v", action, len(events), err)
		}
	}
}

// A cause from before the index is accepted by the analysis that names it.
func TestRCAAcceptsACauseFoundBeforeTheIndex(t *testing.T) {
	payload := rcaHistoryPayload(t, "e", nil, nil, [2]string{"retries", "orders"})
	server, _, analyses := rcaHistoryServer(t, false, payload)
	body := map[string]any{"cause_key": payload.Assessment.Hypotheses[0].CauseKey, "reason": "known", "expires_at": time.Now().AddDate(0, 0, 3)}
	if reply := timeslotRequest(t, server, http.MethodPut, rcaAcceptedTestPath, body); reply.Code != http.StatusNotFound {
		t.Fatal(reply.Code)
	}
	body["test_id"], body["analysis_id"] = "night-1", analyses[0]
	if saved := readRCAReply[RCAAcceptedCause](t, timeslotRequest(t, server, http.MethodPut, rcaAcceptedTestPath, body), http.StatusOK); saved.Place != "orders" {
		t.Fatalf("%+v", saved)
	}
}

// unreadableRCAAnalysisStore fails to read any one analysis.
type unreadableRCAAnalysisStore struct{ *storage.SQLiteStore }

func (unreadableRCAAnalysisStore) GetRCAAnalysis(string, string, string) (*storage.RCAAnalysis, error) {
	return nil, errors.New("database is locked")
}

// An analysis that cannot be read is not one that did not find the cause.
func TestRCAAcceptedCauseLookupFailureIsNotAMissingCause(t *testing.T) {
	payload := rcaHistoryPayload(t, "e", nil, nil, [2]string{"retries", "orders"})
	server, store, analyses := rcaHistoryServer(t, false, payload)
	body := map[string]any{
		"cause_key": payload.Assessment.Hypotheses[0].CauseKey, "reason": "known", "expires_at": time.Now().AddDate(0, 0, 3),
		"test_id": "night-1", "analysis_id": "not-one",
	}
	if reply := timeslotRequest(t, server, http.MethodPut, rcaAcceptedTestPath, body); reply.Code != http.StatusNotFound {
		t.Fatalf("an unknown analysis: %d", reply.Code)
	}
	server.store, body["analysis_id"] = sqliteOverlay(unreadableRCAAnalysisStore{store}), analyses[0]
	if reply := timeslotRequest(t, server, http.MethodPut, rcaAcceptedTestPath, body); reply.Code != http.StatusServiceUnavailable {
		t.Fatalf("an analysis that cannot be read: %d: %s", reply.Code, reply.Body.String())
	}
}

func TestRCAAnnouncementLeavesAcceptedCausesOut(t *testing.T) {
	_, _, _, payload := rcaVerdictServer(t)
	a := payload.Assessment
	keys := []string{a.Hypotheses[0].CauseKey, a.Hypotheses[1].CauseKey}
	accepted := func(keys ...string) map[string]*ReportAcceptedCause {
		out := map[string]*ReportAcceptedCause{}
		for _, key := range keys {
			out[key] = &ReportAcceptedCause{Text: "known"}
		}
		return out
	}
	event := func(acceptance, validity string, keys ...string) NotificationEvent {
		a.Acceptance.Status, a.Validity.Verdict = acceptance, validity
		return rcaAnalysisCompletedEvent(&storage.RCAAnalysis{ID: "analysis", TestID: "night-1", Revision: 1}, a, accepted(keys...))
	}
	named := func(e NotificationEvent) (out []string) {
		for _, c := range e.Conditions {
			if strings.HasPrefix(c, "hypothesis:") || strings.HasPrefix(c, "accepted:") {
				out = append(out, c)
			}
		}
		return out
	}
	retries, memory := "hypothesis:#1 "+rcaSignatureTitle("retries")+" (high confidence)", "hypothesis:#2 "+rcaSignatureTitle("device_memory_growth")+" (medium confidence)"
	const breach = "The run breached its acceptance criteria."

	all := event(rca.AcceptanceBreached, rca.ValidityValid)
	if !slices.Equal(named(all), []string{retries, memory}) || all.Severity != "warning" || strings.Contains(all.Summary, breach) {
		t.Fatalf("%+v", all)
	}
	one := event(rca.AcceptanceBreached, rca.ValidityValid, keys[0])
	if !slices.Equal(named(one), []string{memory, "accepted:1"}) || one.Severity != "warning" || !strings.HasSuffix(one.Summary, "1 accepted cause is left out. "+breach) || one.Summary == all.Summary ||
		!strings.Contains(one.Conditions[len(one.Conditions)-1], "h2") {
		t.Fatalf("%+v", one)
	}
	// Whatever is accepted, a breach and an invalid run are still said.
	none := event(rca.AcceptanceBreached, rca.ValidityValid, keys...)
	if !slices.Equal(named(none), []string{"accepted:2"}) || none.Severity != "warning" || none.Summary != "Every cause found is accepted for now. "+breach {
		t.Fatalf("%+v", none)
	}
	if invalid := event(rca.AcceptancePassed, rca.ValidityInvalid, keys...); invalid.Severity != "danger" || !strings.HasPrefix(invalid.Summary, "The run is invalid") {
		t.Fatalf("%+v", invalid)
	}
	if suspect := event(rca.AcceptancePassed, rca.ValiditySuspect, keys...); !strings.HasPrefix(suspect.Summary, "The run is suspect") {
		t.Fatalf("%+v", suspect)
	}
	if quiet := event(rca.AcceptancePassed, rca.ValidityValid, keys...); quiet.Severity != "info" || quiet.Summary != "Every cause found is accepted for now." || quiet.Status != rca.OutcomeSupported {
		t.Fatalf("%+v", quiet)
	}
	if len(a.Hypotheses) != 2 {
		t.Fatal("the announcement changed the assessment")
	}
}

func TestRCATrialCandidatesOfAProject(t *testing.T) {
	server, store, analysis, _ := rcaVerdictServer(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	start, end, n := at.Add(-10*time.Minute), at.Add(-5*time.Minute), 0
	give := func(author, kind, hypothesis, verdict string, change func(*storage.RCAVerdict)) {
		t.Helper()
		n++
		v := storage.RCAVerdict{ID: fmt.Sprint("v", n), ProjectID: storage.DefaultProjectID, TestID: "night-1", AnalysisID: analysis, Hypothesis: hypothesis, Verdict: verdict, CreatedBy: author, AuthorKind: kind, AuthorName: strings.ToUpper(author), CreatedAt: at.Add(time.Duration(n) * time.Second)}
		if hypothesis == "h2" {
			v.Signature, v.Place, v.CauseLocus = "device_memory_growth", rcaTestDevice, "device:"+rcaTestDevice
		}
		if change != nil {
			change(&v)
		}
		if _, err := store.CreateRCAVerdict(v); err != nil {
			t.Fatal(err)
		}
	}
	window := func(v *storage.RCAVerdict) { v.FaultStart, v.FaultEnd = &start, &end }
	give("ann", "user", "h2", "confirmed", window)
	give("bob", "user", "h2", "confirmed", nil)
	give("bot", "service_account", "h2", "confirmed", nil)
	give("bot", "service_account", "h1", "actual_cause", func(v *storage.RCAVerdict) { v.ActualCause = "a batch job" })
	give("cleo", "user", "h1", "rejected", nil)
	give("ann", "user", "h1", "confirmed", nil)

	out := readRCAReply[RCATrialCandidateList](t, timeslotRequest(t, server, http.MethodGet, "/api/v1/projects/"+storage.DefaultProjectID+"/root-cause/trial-candidates", nil), http.StatusOK)
	if out.Schema != rcaTrialCandidatesSchema || out.ProjectID != storage.DefaultProjectID || out.Truncated || len(out.Notes) != 3 || len(out.Candidates) != 4 {
		t.Fatalf("%+v", out)
	}
	told := map[string]RCATrialCandidate{}
	for _, c := range out.Candidates {
		told[c.HypothesisID+" "+c.Verdict] = c
	}
	needs := func(c RCATrialCandidate) (codes []string) {
		for _, need := range c.Needs {
			if need.Text == "" {
				t.Errorf("%s has no text", need.Code)
			}
			codes = append(codes, need.Code)
		}
		return codes
	}
	// One an import brought is told, and is no second reviewer.
	give("imported:author-1", rcaImportedAuthor, "h2", "confirmed", nil)
	if again := readRCAReply[RCATrialCandidateList](t, timeslotRequest(t, server, http.MethodGet, "/api/v1/projects/"+storage.DefaultProjectID+"/root-cause/trial-candidates", nil), http.StatusOK); !slices.ContainsFunc(again.Candidates, func(c RCATrialCandidate) bool {
		return c.HypothesisID == "h2" && len(c.Reviews) == 4 && slices.Equal(c.Reviewers, []string{"BOB", "ANN"})
	}) {
		t.Errorf("%+v", again.Candidates)
	}
	device := told["h2 confirmed"]
	if device.Status != "candidate" || !slices.Equal(device.Reviewers, []string{"BOB", "ANN"}) || len(device.Reviews) != 3 || device.FaultStart == nil || !device.FaultStart.Equal(start) || !device.FaultEnd.Equal(end) ||
		device.ActualSignature != "device_memory_growth" || device.TargetEntity != "device:"+rcaTestDevice || device.Place != rcaTestDevice || device.RunID != "night-1" || device.Revision != 1 || len(device.Evidence) != 0 ||
		!slices.Equal(needs(device), []string{rcaNeedEvidence, rcaNeedArchive, rcaNeedIdentifiers}) {
		t.Errorf("%+v", device)
	}
	if c := told["h1 rejected"]; c.Status != "disputed" || !slices.Equal(needs(c), []string{rcaNeedActualCause, rcaNeedSecondReviewer, rcaNeedEvidence, rcaNeedFaultWindow, rcaNeedArchive, rcaNeedIdentifiers}) {
		t.Errorf("%+v", c)
	}
	if c := told["h1 actual_cause"]; c.Status != "disputed" || len(c.Reviewers) != 0 || c.ActualCause != "a batch job" || !slices.Contains(needs(c), rcaNeedSecondReviewer) {
		t.Errorf("%+v", c)
	}
	// Nothing in it is a trial: what a trial needs is for somebody to choose.
	raw, _ := json.Marshal(out)
	for _, field := range []string{`"seed"`, `"class"`, `"assessment"`, `"origin"`} {
		if strings.Contains(string(raw), field) {
			t.Errorf("a candidate has %s", field)
		}
	}
}

// Who names the confirmed cause without choosing the hypothesis agrees with it, and
// only a person says when the fault was.
func TestRCATrialCandidatesOfOneCauseAreNotDisputed(t *testing.T) {
	at := time.Now()
	end := at.Add(time.Minute)
	verdict := func(author, hypothesis, verdict, signature, words string) storage.RCAProjectVerdict {
		v := storage.RCAProjectVerdict{RCAVerdict: storage.RCAVerdict{AnalysisID: "rca-1", CreatedBy: author, AuthorKind: "user", Hypothesis: hypothesis, Verdict: verdict, ActualCause: words}}
		if verdict == storage.RCAVerdictConfirmed {
			v.Signature = signature
		} else {
			v.ActualSignature = signature
		}
		return v
	}
	confirmed := verdict("ann", "h", storage.RCAVerdictConfirmed, "pool_exhaustion", "")
	for name, tc := range map[string]struct {
		other storage.RCAProjectVerdict
		want  string
	}{
		"the same cause":                {verdict("bob", "", storage.RCAVerdictActualCause, "pool_exhaustion", ""), "candidate"},
		"their own words":               {verdict("bob", "", storage.RCAVerdictActualCause, "", "The pool was full"), "candidate"},
		"another cause":                 {verdict("bob", "", storage.RCAVerdictActualCause, "garbage_collection", ""), "disputed"},
		"another than this hypothesis":  {verdict("bob", "h", storage.RCAVerdictActualCause, "", "The pool was full"), "disputed"},
		"none of the hypotheses is it":  {verdict("bob", "", storage.RCAVerdictRejected, "", ""), "disputed"},
		"another hypothesis is not one": {verdict("bob", "h2", storage.RCAVerdictRejected, "", ""), "candidate"},
		"another, and not hypothesis 2": {verdict("bob", "h2", storage.RCAVerdictActualCause, "garbage_collection", ""), "disputed"},
		"the same, not hypothesis 2":    {verdict("bob", "h2", storage.RCAVerdictActualCause, "pool_exhaustion", ""), "candidate"},
	} {
		for _, verdicts := range [][]storage.RCAProjectVerdict{{confirmed, tc.other}, {tc.other, confirmed}} {
			for _, c := range newRCATrialCandidates(verdicts) {
				if c.Status != tc.want {
					t.Errorf("%s: %s is %s", name, c.Verdict, c.Status)
				}
			}
		}
	}
	// Naming one of two confirmed causes contradicts neither. A robot confirms none.
	second := verdict("ann", "h9", storage.RCAVerdictConfirmed, "garbage_collection", "")
	for _, tc := range []struct{ kind, signature, want string }{{"user", "pool_exhaustion", "candidate"}, {"user", "garbage_collection", "candidate"}, {"user", "retries", "disputed"}, {"service_account", "garbage_collection", "disputed"}} {
		second.AuthorKind = tc.kind
		if tc.kind != "user" {
			second.CreatedBy = "robot"
		}
		for _, c := range newRCATrialCandidates([]storage.RCAProjectVerdict{confirmed, second, verdict("bob", "", storage.RCAVerdictActualCause, tc.signature, "")}) {
			if c.HypothesisID != "h9" && c.Status != tc.want {
				t.Errorf("%s names %s: %s %s is %s", tc.kind, tc.signature, c.HypothesisID, c.Verdict, c.Status)
			}
			if tc.want == "candidate" && c.Status != tc.want {
				t.Errorf("%s: %s is %s", tc.signature, c.HypothesisID, c.Status)
			}
		}
	}
	robot := confirmed
	robot.CreatedBy, robot.AuthorKind, robot.FaultStart, robot.FaultEnd = "robot", "service_account", &at, &end
	if got := newRCATrialCandidates([]storage.RCAProjectVerdict{robot, confirmed})[0]; got.FaultStart != nil || got.Reviews[0].FaultStart == nil ||
		!slices.ContainsFunc(got.Needs, func(n RCATrialNeed) bool { return n.Code == rcaNeedFaultWindow }) {
		t.Errorf("%+v", got)
	}
}

// An analysis that found nothing but accepted causes is not announced.
func TestRCAAcceptedCausesAloneAreNotAnnounced(t *testing.T) {
	server, store, analysis, payload := rcaVerdictServer(t)
	received := notificationCapture(t, server, notificationEventRCAAnalysisCompleted)
	a := payload.Assessment
	a.Validity.Verdict = rca.ValidityValid
	for _, h := range a.Hypotheses {
		if _, err := store.AcceptRCACause(storage.RCAAcceptedCause{ProjectID: storage.DefaultProjectID, CauseKey: h.CauseKey, Reason: "known", CreatedBy: "ann", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	done := &storage.RCAAnalysis{ID: analysis, ProjectID: storage.DefaultProjectID, TestID: "night-1", Revision: 1}
	a.Acceptance.Status = rca.AcceptancePassed
	server.notifyRCAAnalysisCompleted(done, a)
	expectNoNotification(t, received)
	a.Acceptance.Status = rca.AcceptanceBreached
	server.notifyRCAAnalysisCompleted(done, a)
	if text := fmt.Sprint(expectNotification(t, received)); !strings.Contains(text, "The run breached its acceptance criteria.") {
		t.Fatal(text)
	}
}

// The dashboard's browser test answers for the server, so it must say a verdict
// as the server does.
func TestRCAVerdictTextOfTheBrowserTest(t *testing.T) {
	spec, err := os.ReadFile(filepath.Join("..", "..", "dashboard", "e2e", "workflow-rca-investigation.spec.ts"))
	if err != nil {
		t.Fatal(err)
	}
	text := rcaVerdictView(storage.RCAVerdict{Hypothesis: "h", Signature: "garbage_collection", Place: "shop/cart", Verdict: storage.RCAVerdictRejected}, 1).Text
	if !strings.Contains(string(spec), "text: '"+text+"'") {
		t.Fatalf("workflow-rca-investigation.spec.ts does not answer with %q", text)
	}
}
