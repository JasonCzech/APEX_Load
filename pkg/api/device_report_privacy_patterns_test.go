package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// readDashboardFixture reads a file the dashboard's tests read too.
func readDashboardFixture(t *testing.T, name string, into any) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(parityFixtureDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, into); err != nil {
		t.Fatal(err)
	}
}

// The dashboard words a report without the plain reason itself. The same cases
// hold it (deviceAnswerModel.test.ts).
func TestDashboardWordsDeviceReasonsAsTheServerDoes(t *testing.T) {
	var cases []struct{ Said, Reason string }
	readDashboardFixture(t, "deviceReasons.json", &cases)
	if len(cases) < 40 {
		t.Fatalf("%d cases", len(cases))
	}
	for _, tc := range cases {
		if got := plainDeviceSessionReason(tc.Said); got != tc.Reason {
			t.Errorf("%q: %q, want %q", tc.Said, got, tc.Reason)
		}
	}
}

// A driver's error can name the device. The failed rows of a device script go
// into the error patterns, and with them into every export, the findings, the
// brief a CI job prints and the dashboard's card, in APEX's words only.
func TestReportsOfFailedDeviceRowsLeaveTheDriversWordsOut(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	about := " on " + reasonName + " (" + reasonSerial + ", " + reasonUDID + ")"
	const web = `Get "http://shop.test/cart": start the appium session: appium unknown error: got 503`
	row := func(vuser int, name, dependency, said string) *protocol.Result {
		return &protocol.Result{Group: "iPad", VUserID: vuser, ActionName: name, DependencyType: dependency, StartTime: at.Add(time.Duration(vuser) * time.Second), Duration: time.Second, ErrorMessage: said}
	}
	unopened := row(1, "Device session", "appium", "start the appium session: appium session not created: Unknown device or simulator UDID: '"+reasonUDID+"'"+about+" (after 3 s)")
	unopened.Phase, unopened.Duration = "init", 0
	order := row(3, "Order", "appium", "appium unknown error: the screen is locked"+about)
	order.BusinessTransaction = true
	http := row(8, "Cart", "http", web)
	http.Group = "Web"
	rows := []*protocol.Result{
		unopened,
		row(2, "Open order", "appium", `timeout: no element matched accessibility id "`+reasonName+`" within 15s`),
		row(3, "Search", "appium", "appium unknown error: the screen is locked"+about),
		order,
		row(4, "Pay", "appium", "session_lost: the appium session ended: appium invalid session id: gone"+about),
		row(5, "session renewal", "", "session_lost: could not reopen the appium session (attempt 2): start the appium session: appium session not created: No devices connected"+about),
		row(6, "Type", "appium", "appium POST /session/s/element: Post \"http://127.0.0.1:4723/session/s/element\": context deadline exceeded"),
		row(7, "Swipe", "appium", "mobile: startActivity: am start reported"+about),
		http,
	}
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-privacy", Name: "Observer"}, RunArchiveProvenance{Groups: []TestGroup{{Name: "iPad", Protocol: "appium"}, {Name: "Web", Protocol: "http"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range rows {
		if err := writer.RecordResult(result); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := writer.Finalize("COMPLETE", at.Add(20*time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}

	// The card's own test shows these patterns (errorPatterns.block.test.ts).
	patterns := slices.Clone(report.ErrorPatterns)
	slices.SortFunc(patterns, func(a, b RunArchiveErrorPattern) int { return a.FirstSeen.Compare(b.FirstSeen) })
	var want []RunArchiveErrorPattern
	readDashboardFixture(t, "deviceErrorPatterns.json", &want)
	got, _ := json.MarshalIndent(patterns, "", "  ")
	if expected, _ := json.MarshalIndent(want, "", "  "); string(got) != string(expected) {
		t.Fatalf("patterns:\n%s\nwant\n%s", got, expected)
	}
	requireNoDeviceWords(t, string(got))
	if last := patterns[len(patterns)-1]; last.Sample != web || last.Signature != errorPatternSignature(web, 0) {
		t.Fatalf("an HTTP error changed: %+v", last)
	}

	// A part of the run is grouped anew from its rows.
	from, to := at, at.Add(20*time.Second)
	scoped, err := buildScopedRunArchiveReportFromRows(context.Background(), archive, report, &archiveIntervalMatcher{scope: archiveIntervalScope{from: from, to: to}, spans: []archiveTimeSpan{{start: from, end: to}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped.ErrorPatterns) != len(patterns) {
		t.Fatalf("scoped patterns: %+v", scoped.ErrorPatterns)
	}
	scopedPatterns, _ := json.Marshal(scoped.ErrorPatterns)
	requireNoDeviceWords(t, string(scopedPatterns))

	attachReportVerdictAndSLA(report)
	// The report document keeps the full error for the run's own Device tab.
	document := *report
	document.DeviceExperience, document.DeviceSessionsUnopened = nil, nil
	rest, _ := json.Marshal(document)
	requireNoDeviceWords(t, string(rest))
	const why = "the device session did not open: the Appium server did not find the device"
	for _, profile := range []string{"engineer", "executive"} {
		for format, text := range deviceReportExportsOf(t, report, profile) {
			if format == "API" {
				continue
			}
			if profile == "engineer" && format != "PowerPoint" && !strings.Contains(strings.Join(strings.Fields(text), " "), why) {
				t.Errorf("%s lacks %q", format, why)
			}
			requireNoDeviceWords(t, text)
		}
	}
	findings, _ := json.Marshal([]any{deriveReportFindings(report), buildRunRootCauseSummary("device-privacy", report), defaultRiskComment(report)})
	if !strings.Contains(string(findings), "Recurring error pattern") || !strings.Contains(string(findings), "Dominant error pattern") {
		t.Fatalf("findings: %s", findings)
	}
	requireNoDeviceWords(t, string(findings))

	for _, detail := range []string{agentDetailSummary, agentDetailStandard, agentDetailFull} {
		brief, err := buildAgentBrief(agentBriefInputs{Report: report, BaselineSelection: agentBaselineSelectionNone}, agentBriefOptions{Detail: detail})
		if err != nil {
			t.Fatal(err)
		}
		content, _ := json.Marshal(brief)
		requireNoDeviceWords(t, string(content)+renderAgentBriefMarkdown(brief))
		if detail == agentDetailFull && !strings.Contains(string(content), why) {
			t.Errorf("the brief lacks %q: %s", why, content)
		}
		for _, finding := range brief.Findings {
			if one, ok := buildAgentFindingDetail(brief, report, finding.ID); ok {
				content, _ := json.Marshal(one)
				requireNoDeviceWords(t, string(content)+renderAgentFindingMarkdown(one))
			}
		}
	}
}

// deviceErrorReport is the report of a run that wrote these rows.
func deviceErrorReport(t *testing.T, rows []*protocol.Result) *RunArchiveReport {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-errors", Name: "Observer"}, RunArchiveProvenance{Groups: []TestGroup{{Name: "iPad", Protocol: "appium"}, {Name: "Web", Protocol: "http"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range rows {
		if err := writer.RecordResult(result); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := writer.Finalize("COMPLETE", rows[0].StartTime.Add(time.Minute), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// A script may call its own step or transaction "Device session". Only the
// engine's row, in init and without a duration, is a session that did not open.
// A renewal refused without asking again says why, as the first one did.
func TestDeviceErrorPatternsTellSessionsFromSteps(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	const missing = "appium no such element: An element could not be located"
	const refused = "Appium opened a simulator that the script does not name, so the session was closed: write the iPad's udid as appium:udid, or the simulator's own udid to test on it"
	row := func(name, phase, said string, took time.Duration, transaction bool) *protocol.Result {
		return &protocol.Result{Group: "iPad", ActionName: name, Phase: phase, DependencyType: "appium", StartTime: at, Duration: took, BusinessTransaction: transaction, ErrorMessage: said}
	}
	renewal := func(attempt, opening string) *protocol.Result {
		return &protocol.Result{Group: "iPad", ActionName: "session renewal", StartTime: at, ErrorMessage: "session_lost: could not reopen the appium session (attempt " + attempt + "): " + opening + refused}
	}
	report := deviceErrorReport(t, []*protocol.Result{
		row("Device session", "init", "start the appium session: appium session not created: No devices connected (after 3 s)", 0, false),
		row("Device session", "action", missing, time.Second, false),
		row("Device session", "init", missing, time.Second, false),
		row("Device session", "action", missing, 0, true),
		renewal("1", "start the appium session: "),
		renewal("2", ""),
		renewal("3", ""),
	})
	got := map[string]map[string]int64{}
	for _, pattern := range report.ErrorPatterns {
		got[pattern.Sample] = pattern.CountsByPopulation
	}
	want := map[string]map[string]int64{
		"the device session did not open: the Appium server did not find the device":                                                                           {"action": 1},
		"the Appium server reported an error on the step: no such element":                                                                                     {"action": 2, "transaction": 1},
		"the device session ended and could not be opened again: Appium opened a simulator that the script does not name: write the iPad's udid in the script": {"action": 3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("patterns %v, want %v", got, want)
	}
}

// APEX's reason for a failed device step does not say which step it was: the
// PDF, which has no column of actions as HTML and Word have, adds them. Other
// protocols' lines stay.
func TestPDFNamesTheActionsOfADevicePattern(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	row := func(group, name, dependency, said string) *protocol.Result {
		return &protocol.Result{Group: group, ActionName: name, DependencyType: dependency, StartTime: at, Duration: time.Second, ErrorMessage: said}
	}
	unopened := row("iPad", "Device session", "appium", "start the appium session: appium session not created: No devices connected")
	unopened.Phase, unopened.Duration = "init", 0
	report := deviceErrorReport(t, []*protocol.Result{
		row("iPad", "Pay", "appium", `timeout: no element matched accessibility id "`+reasonName+`" within 15s`),
		row("iPad", "Open order", "appium", `timeout: no element matched accessibility id "Order" within 15s`),
		row("iPad", "Search", "appium", "appium unknown error: the screen is locked on "+reasonName),
		row("iPad", "Swipe", "appium", "mobile: swipe reported "+reasonName),
		unopened,
		row("Web", "Cart", "http", "connection refused"),
		row("Web", "Checkout", "http", "transaction failed"),
	})
	var lines []string
	reportSectionRegistry["errors"].PDF(&runArchiveHTMLReportData{Report: report}, &lines)
	for _, want := range []string{
		"- no element matched within 15s (2 occurrences; actions: Open order, Pay)",
		"- the Appium server reported an error on the step: unknown error (1 occurrence; actions: Search)",
		"- the device step failed (1 occurrence; actions: Swipe)",
		"- the device session did not open: the Appium server did not find the device (1 occurrence)",
		"- connection refused (1 occurrence)",
		"- transaction failed (1 occurrence)",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("no line %q in %q", want, lines)
		}
	}
	requireNoDeviceWords(t, strings.Join(lines, "\n"))
	exports := deviceReportExportsOf(t, report, "engineer")
	if !strings.Contains(exports["PDF"], "no element matched within 15s (2 occurrences; actions: Open order, Pay)") {
		t.Error("the PDF does not name the actions")
	}
	if !strings.Contains(exports["Word"], "Open order, Pay") {
		t.Error("Word does not name the actions")
	}
}
