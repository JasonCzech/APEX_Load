package api

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestRenderBuiltinDefinitionEqualsProfileThroughHandlers: through the real
// handlers, definition=builtin:<id> answers byte for byte as profile=<id> in
// HTML, CSV, PDF (the built-in text renderer) and Word.
func TestRenderBuiltinDefinitionEqualsProfileThroughHandlers(t *testing.T) {
	pinReportGeneratedAt(t)
	previousPDFRenderer := reportPDFChromiumRenderer
	reportPDFChromiumRenderer = func(*RunArchiveReport, RunArchiveReportProfile, *ReportAnnotations, *TestRunManifest) ([]byte, error) {
		return nil, errors.New("chromium disabled for a byte comparison")
	}
	t.Cleanup(func() { reportPDFChromiumRenderer = previousPDFRenderer })
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	routes := []string{"/api/v1/tests/native/report?", "/api/v1/tests/native/archive/report?format=csv&", "/api/v1/tests/native/archive/report?format=pdf&", "/api/v1/tests/native/archive/report?format=docx&"}
	for _, profile := range []string{"executive", "engineer", "audit"} {
		for _, route := range routes {
			viaProfile := timeslotRequest(t, server, http.MethodGet, route+"profile="+profile, nil)
			viaDefinition := timeslotRequest(t, server, http.MethodGet, route+"definition=builtin:"+profile, nil)
			if viaProfile.Code != http.StatusOK || viaDefinition.Code != http.StatusOK {
				t.Fatalf("%s %s: status %d / %d %s", route, profile, viaProfile.Code, viaDefinition.Code, viaDefinition.Body.String())
			}
			if viaProfile.Body.Len() == 0 || !bytes.Equal(viaProfile.Body.Bytes(), viaDefinition.Body.Bytes()) {
				t.Fatalf("%s %s: the definition's answer differs from the profile's", route, profile)
			}
			if viaProfile.Header().Get("Content-Disposition") != viaDefinition.Header().Get("Content-Disposition") {
				t.Fatalf("%s %s: filenames differ", route, profile)
			}
		}
	}
}

// TestRenderDefinitionTitleReplacesNonRegistryHeading: a section whose PDF
// opens on its own heading (actions: "Top actions") gets the block title in
// place of that heading, not a second heading.
func TestRenderDefinitionTitleReplacesNonRegistryHeading(t *testing.T) {
	report := consistencyMatrixReport()
	if len(report.ByAction) == 0 {
		t.Fatal("the fixture has no actions")
	}
	profile := profileForDefinitionForTest(t, ReportDefinition{ID: "a", Name: "A", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "section.actions", Title: "Requests", Note: "Sorted by volume."},
	}})
	lines := buildRunArchiveReportPDFLines(report, profile, nil, nil)
	start := slices.Index(lines, "Requests")
	if start < 0 || lines[start+1] != reportPDFPlainLineMarker+"Note: Sorted by volume." {
		t.Fatalf("PDF lines: %v", lines)
	}
	if slices.Contains(lines, "Top actions") || slices.Contains(lines, reportSectionTitle("actions")) {
		t.Fatalf("the original heading is still there: %v", lines)
	}
}

// TestRenderDefinitionSystemUnderTestStatesCaveat: card.system_under_test
// without imported panels states the caveat sentence (§1.6) instead of
// landing under "Not captured".
func TestRenderDefinitionSystemUnderTestStatesCaveat(t *testing.T) {
	report := consistencyMatrixReport()
	report.DashboardPanels = nil
	report.Insights = []ReportInsight{{ID: insightSUTUnobserved, Severity: insightSeverityInfo, Sentence: "No server-side monitoring was attached: the system under test's resources were not observed in this run."}}
	profile := profileForDefinitionForTest(t, ReportDefinition{ID: "s", Name: "S", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "card.system_under_test", Title: "System under test"},
	}})
	body, err := renderRunArchiveHTMLReportForProfile(report, profile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if reportSectionMarkerCount(html, "dashboard_panels") != 1 || !strings.Contains(html, "<h2>System under test</h2>") ||
		!strings.Contains(html, "resources were not observed in this run.") {
		t.Fatalf("no caveat:\n%s", html)
	}
	if strings.Contains(html, "Not captured for this run") {
		t.Fatal("the card landed under Not captured")
	}
	lines := strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, nil), "\n")
	if !strings.Contains(lines, "System under test\nNo server-side monitoring was attached") {
		t.Fatalf("PDF lines:\n%s", lines)
	}
	report.Insights = nil
	if !strings.Contains(reportSystemUnderTestCaveat(&runArchiveHTMLReportData{Report: report}), "No imported dashboard panels") {
		t.Fatal("no fallback sentence")
	}
	// The imported dashboards card still names the inapplicable section.
	plain := profileForDefinitionForTest(t, ReportDefinition{ID: "p", Name: "P", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.imported_dashboards"}}})
	body, err = renderRunArchiveHTMLReportForProfile(report, plain, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "Not captured for this run: Imported dashboard panels.") {
		t.Fatal("imported dashboards without panels is not named under Not captured")
	}
}
