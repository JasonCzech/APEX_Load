package api

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// The run report counts the sessions that withheld screenshots or HAR for run
// secret material, once per step, and ignores other warning codes.
func TestArchiveBrowserEvidenceWithheldRollup(t *testing.T) {
	rollup := newArchiveBrowserEvidenceWithheldAccumulator()
	rollup.merge(TransactionEvent{ProtocolEvidence: map[string]any{"warnings": []any{protocol.WarningBrowserHARUnavailableRuntimeSecrets, protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets, protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets}}})
	rollup.merge(TransactionEvent{ProtocolEvidence: map[string]any{"warnings": []string{protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets, "browser_network_tasks_dropped"}}})
	rollup.merge(TransactionEvent{})
	got := rollup.result()
	want := []BrowserEvidenceWithheld{
		{Code: protocol.WarningBrowserHARUnavailableRuntimeSecrets, Message: browserEvidenceWithheldMessage(protocol.WarningBrowserHARUnavailableRuntimeSecrets), Sessions: 1},
		{Code: protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets, Message: browserEvidenceWithheldMessage(protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets), Sessions: 2},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("rollup = %+v\nwant %+v", got, want)
	}
	for _, row := range got {
		if row.Message == "" {
			t.Fatalf("code %s has no readable text", row.Code)
		}
	}
	if newArchiveBrowserEvidenceWithheldAccumulator().result() != nil {
		t.Fatal("a run without withheld evidence lists some")
	}
}

// A step whose browser adapter recorded no protocol evidence still archives
// its evidence-withheld warning codes, and the run report lists both codes.
func TestArchiveKeepsBrowserEvidenceWithheldWarningsForTheRunReport(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	archive, err := newRunArchiveWriter(&ManagedTest{ID: "evidence-withheld", Name: "Withheld"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := archive.RecordResult(&protocol.Result{
		ActionName: "open home", Success: true, StartTime: now, Duration: time.Millisecond,
		WarningCodes: []string{protocol.WarningBrowserHARUnavailableRuntimeSecrets, protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets},
	}); err != nil {
		t.Fatal(err)
	}
	if err := archive.RecordResult(&protocol.Result{
		ActionName: "plain step", Success: true, StartTime: now, Duration: time.Millisecond,
		WarningCodes: []string{"browser_network_tasks_dropped"},
	}); err != nil {
		t.Fatal(err)
	}
	record, err := archive.Finalize("COMPLETE", now, "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.BrowserEvidenceWithheld) != 2 ||
		report.BrowserEvidenceWithheld[0].Code != protocol.WarningBrowserHARUnavailableRuntimeSecrets ||
		report.BrowserEvidenceWithheld[1].Code != protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets ||
		report.BrowserEvidenceWithheld[0].Sessions != 1 || report.BrowserEvidenceWithheld[1].Sessions != 1 {
		t.Fatalf("withheld evidence = %+v", report.BrowserEvidenceWithheld)
	}
}

// The HTML, PDF text and CSV reports list each withheld kind with readable
// text, even without page metrics.
func TestArchiveReportRendersBrowserEvidenceWithheld(t *testing.T) {
	report := consistencyMatrixReport()
	report.Overview.Browser = nil
	report.BrowserEvidenceWithheld = []BrowserEvidenceWithheld{
		{Code: protocol.WarningBrowserHARUnavailableRuntimeSecrets, Message: browserEvidenceWithheldMessage(protocol.WarningBrowserHARUnavailableRuntimeSecrets), Sessions: 2},
		{Code: protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets, Message: browserEvidenceWithheldMessage(protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets), Sessions: 3},
	}
	html, err := renderRunArchiveHTMLReportWithProfile(report, "engineer")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Browser evidence withheld", "No HAR was recorded", "Screenshots were not kept", protocol.WarningBrowserScreenshotUnavailableRuntimeSecrets} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("the HTML report lacks %q", want)
		}
	}
	var csv bytes.Buffer
	if err := writeRunArchiveReportCSV(report, &csv); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csv.String(), "browser_evidence_withheld") || !strings.Contains(csv.String(), "sessions=3") {
		t.Fatalf("CSV:\n%s", csv.String())
	}
	lines := []string{}
	buildReportSectionRegistry()["browser"].PDF(&runArchiveHTMLReportData{Report: report}, &lines)
	if text := strings.Join(lines, "\n"); !strings.Contains(text, "Screenshots were not kept") || !strings.Contains(text, "3 session(s)") {
		t.Fatalf("PDF lines:\n%s", text)
	}
}
