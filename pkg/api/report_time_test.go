package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// EX5.4: a composed export states times in the viewer's zone and names it; a
// server-only render states UTC; every time column names its zone.
func TestReportTimeColumnsNameTheirZone(t *testing.T) {
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip("no zoneinfo: ", err)
	}
	at := time.Date(2026, 11, 28, 21, 3, 20, 0, time.UTC)
	report := &RunArchiveReport{
		Manifest:        &RunArchiveManifest{TestID: "zone-run", CompletedAt: at},
		SummaryTimeline: []RunArchiveSummaryPoint{{Timestamp: at, ActiveVUsers: 2, TPS: 1}},
		ErrorPatterns:   []RunArchiveErrorPattern{{Signature: "boom", Sample: "boom", Count: 1, FirstSeen: at, LatestSeen: at}},
	}
	render := func(section string, location *time.Location) string {
		t.Helper()
		report.TimeLocation = location
		data := buildRunArchiveReportRenderData(report, RunArchiveReportProfile{ID: "engineer"}, nil, nil)
		html, err := reportSectionRegistry[section].HTML(&data)
		if err != nil {
			t.Fatal(err)
		}
		return string(html)
	}
	if got := render("summary_timeline", nil); !strings.Contains(got, "Time (UTC)") || !strings.Contains(got, "21:03:20") {
		t.Errorf("server-only render: %s", got)
	}
	viewer := render("summary_timeline", chicago)
	if !strings.Contains(viewer, "Time (America/Chicago)") || !strings.Contains(viewer, "15:03:20") || strings.Contains(viewer, "UTC") {
		t.Errorf("viewer-zone render: %s", viewer)
	}
	if got := render("errors", chicago); !strings.Contains(got, "Nov 28, 2026, 3:03:20 PM CST") {
		t.Errorf("a time value names its zone: %s", got)
	}
	// A run across a daylight-saving change: each value names the zone it is
	// in, and the column header names the IANA zone, true for both halves.
	dst := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC) // 1:30 CDT; an hour later is 1:30 CST
	report.ErrorPatterns = []RunArchiveErrorPattern{{Signature: "boom", Sample: "boom", Count: 1, FirstSeen: dst, LatestSeen: dst.Add(time.Hour)}}
	report.SummaryTimeline = []RunArchiveSummaryPoint{{Timestamp: dst}, {Timestamp: dst.Add(time.Hour)}}
	if got := render("errors", chicago); !strings.Contains(got, "1:30:00 AM CDT") || !strings.Contains(got, "1:30:00 AM CST") {
		t.Errorf("values across a daylight-saving change: %s", got)
	}
	if got := render("summary_timeline", chicago); !strings.Contains(got, "Time (America/Chicago)") || strings.Contains(got, "(CDT)") || strings.Contains(got, "(CST)") {
		t.Errorf("the column header must name a zone true for every row: %s", got)
	}
	var lines []string
	appendPerformanceIntervalTableIn(&lines, []RunArchiveSummaryPoint{{Timestamp: at, ActiveVUsers: 2, TPS: 1}}, chicago)
	if !strings.Contains(strings.Join(lines, "\n"), "|Time (America/Chicago)|") || !strings.Contains(strings.Join(lines, "\n"), "28 Nov 15:03") {
		t.Errorf("PDF interval table: %v", lines)
	}

	// No template states a zone of its own, and every clock time sits in a
	// table whose header names the report's zone.
	for _, source := range []string{reportSectionTemplates.Tree.Root.String(), runArchiveReportShellTemplate.Tree.Root.String()} {
		if strings.Contains(source, "(UTC)") || strings.Contains(source, "formatTime") || strings.Contains(source, "clockTime") {
			t.Errorf("a template hard-codes a zone or the UTC-only time functions")
		}
	}
	for _, tmpl := range reportSectionTemplates.Templates() {
		if tmpl.Tree == nil {
			continue
		}
		source := tmpl.Tree.Root.String()
		if strings.Contains(source, "$.Clock") && !strings.Contains(source, "$.TimeZoneLabel") {
			t.Errorf("template %s prints clock times without naming the zone", tmpl.Name())
		}
	}
}

func TestReportTimeZoneNoteStatesUTC(t *testing.T) {
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip("no zoneinfo: ", err)
	}
	data := runArchiveHTMLReportData{GeneratedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), Report: &RunArchiveReport{}}
	if note := data.TimeZoneNote(); note != "" {
		t.Errorf("a UTC report states no zone note: %q", note)
	}
	data.Report.TimeLocation = chicago
	if note := data.TimeZoneNote(); note != "Times are in America/Chicago (CST); generated Dec 6, 2026, 12:00:00 PM UTC." {
		t.Errorf("zone note = %q", note)
	}
	if got := data.Time(data.GeneratedAt); got != "Dec 6, 2026, 6:00:00 AM CST" {
		t.Errorf("Time = %q", got)
	}
	if got := data.Time(nil); got != "Not recorded" {
		t.Errorf("no time = %q", got)
	}
}

// EX5.4: the generated root cause renders only where the page presents
// root-cause analysis: the project's gate is on, or a saved analysis exists.
func TestRCASectionFollowsProjectGate(t *testing.T) {
	server, store := baselineTestServer(t)
	exemplarArchiveFixture(t, server, store, "rca-gate-run", func(i int, tx *TransactionEvent) {
		tx.DurationMs = 100 + float64(i%7)
	})
	export := func() string {
		t.Helper()
		reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/rca-gate-run/report?profile=engineer", nil)
		if reply.Code != http.StatusOK {
			t.Fatalf("report: %d %s", reply.Code, reply.Body.String())
		}
		return reply.Body.String()
	}
	notCaptured := regexp.MustCompile(`Not captured for this run: [^<]*Root-cause analysis`)
	html := export()
	if strings.Contains(html, `data-report-section="rca"`) || !notCaptured.MatchString(html) {
		t.Fatal("rca renders for a project without root-cause analysis")
	}
	t.Setenv("APEXLOAD_RCA_V2_PRESENT_PROJECTS", storage.DefaultProjectID)
	if html := export(); !strings.Contains(html, `data-report-section="rca"`) || notCaptured.MatchString(html) {
		t.Fatal("rca is missing for a project that presents it")
	}
	// A saved analysis keeps the section after the gate is turned off.
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	completedRCAAssessment(t, server, "rca-gate-run", map[string]any{})
	t.Setenv("APEXLOAD_RCA_V2_PRESENT_PROJECTS", "")
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", "")
	if html := export(); !strings.Contains(html, `data-report-section="rca"`) {
		t.Fatal("rca is missing for a run with a saved analysis")
	}
	// The JSON report is unchanged: the gate only shapes exports.
	reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/rca-gate-run/archive/report", nil)
	var report map[string]json.RawMessage
	if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &report) != nil {
		t.Fatalf("json report: %d", reply.Code)
	}
	if _, ok := report["kpis"]; !ok {
		t.Error("the JSON report carries no kpis")
	}
	// Without a store the export cannot tell, and keeps the section.
	if !reportRootCauseApplies(&runArchiveHTMLReportData{Report: &RunArchiveReport{}}) {
		t.Error("an unknown gate drops the section")
	}
}
