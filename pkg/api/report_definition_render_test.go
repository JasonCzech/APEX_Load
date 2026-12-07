package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// pinReportGeneratedAt fixes the generated-at moment so two renders compare
// byte for byte.
func pinReportGeneratedAt(t *testing.T) {
	t.Helper()
	previous := reportGeneratedAt
	reportGeneratedAt = func() time.Time { return time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { reportGeneratedAt = previous })
}

func profileForDefinitionForTest(t *testing.T, def ReportDefinition) RunArchiveReportProfile {
	t.Helper()
	profile, err := reportProfileForDefinition(def)
	if err != nil {
		t.Fatal(err)
	}
	return profile
}

// TestRenderBuiltinDefinitionEqualsProfile: definition=builtin:<id> renders
// HTML, CSV and PDF text identical to profile=<id>.
func TestRenderBuiltinDefinitionEqualsProfile(t *testing.T) {
	pinReportGeneratedAt(t)
	report := consistencyMatrixReport()
	manifest := consistencyMatrixManifest()
	for _, def := range builtinReportDefinitions() {
		t.Run(def.ID, func(t *testing.T) {
			resolved := profileForDefinitionForTest(t, def)
			if resolved.definition != nil {
				t.Fatalf("a built-in definition carries a plan: %+v", resolved.definition)
			}
			base, _ := lookupRunArchiveReportProfile(def.BaseProfile)
			if !reflect.DeepEqual(resolved, base) {
				t.Fatalf("resolved profile %+v\nwant %+v", resolved, base)
			}
			wantHTML, err := renderRunArchiveHTMLReportWithAnnotations(report, def.BaseProfile, nil, manifest)
			if err != nil {
				t.Fatal(err)
			}
			gotHTML, err := renderRunArchiveHTMLReportForProfile(report, resolved, nil, manifest)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotHTML, wantHTML) {
				t.Fatal("HTML differs from the profile's")
			}
			var wantCSV, gotCSV bytes.Buffer
			if err := writeRunArchiveReportCSVWithProfileAndAnnotations(report, &wantCSV, def.BaseProfile, nil, manifest); err != nil {
				t.Fatal(err)
			}
			if err := writeRunArchiveReportCSVForProfile(report, &gotCSV, resolved, nil, manifest); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotCSV.Bytes(), wantCSV.Bytes()) {
				t.Fatal("CSV differs from the profile's")
			}
			if !reflect.DeepEqual(buildRunArchiveReportPDFLines(report, resolved, nil, manifest), buildRunArchiveReportPDFLines(report, base, nil, manifest)) {
				t.Fatal("PDF text differs from the profile's")
			}
		})
	}
}

func reportSectionMarkerCount(html, id string) int {
	return strings.Count(html, `data-report-section="`+id+`"`)
}

// TestRenderDefinitionDeduplicatesFallbackSections: cards that map to one
// section render it once, the first block's title heads it and every note
// prints under it.
func TestRenderDefinitionDeduplicatesFallbackSections(t *testing.T) {
	pinReportGeneratedAt(t)
	report := consistencyMatrixReport()
	def := ReportDefinition{ID: "dedup", Name: "Shape review", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "card.timeline", Title: "Load & latency", Note: "Hold steady after the ramp."},
		{ID: "b2", Block: "card.run_shape", Title: "Ignored second title", Note: "Breaches cluster at peak."},
		{ID: "b3", Block: "section.graphs"},
		{ID: "b4", Block: "card.errors_timeline"},
		{ID: "b5", Block: "card.sla_scoreboard"},
		{ID: "b6", Block: "card.sla_margin"},
		{ID: "b7", Block: "card.kpi_scorecard", Hidden: true},
	}}
	profile := profileForDefinitionForTest(t, def)
	if !reflect.DeepEqual(profile.SectionOrder, []string{"graphs", "sla_detail"}) || !reflect.DeepEqual(profile.IncludedSections, profile.SectionOrder) {
		t.Fatalf("sections = %v / %v", profile.SectionOrder, profile.IncludedSections)
	}
	if profile.ID != "engineer" || profile.Label != "Shape review" {
		t.Fatalf("profile = %s %q", profile.ID, profile.Label)
	}
	body, err := renderRunArchiveHTMLReportForProfile(report, profile, nil, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if reportSectionMarkerCount(html, "graphs") != 1 || reportSectionMarkerCount(html, "sla_detail") != 1 {
		t.Fatalf("graphs ×%d, sla_detail ×%d", reportSectionMarkerCount(html, "graphs"), reportSectionMarkerCount(html, "sla_detail"))
	}
	if reportSectionMarkerCount(html, "technical_overview") != 0 {
		t.Fatal("a hidden block rendered")
	}
	if !strings.Contains(html, "<h2>Load &amp; latency</h2>") || strings.Contains(html, "Ignored second title") {
		t.Fatal("the first block's title does not head the section")
	}
	if !strings.Contains(html, `<a href="#report-graphs">Load &amp; latency</a>`) {
		t.Fatal("the contents list does not carry the block title")
	}
	first, second := strings.Index(html, "Hold steady after the ramp."), strings.Index(html, "Breaches cluster at peak.")
	if first < 0 || second < first {
		t.Fatal("block notes are missing or out of order")
	}
	if strings.Contains(html, "Not captured for this run") {
		t.Fatal("a mapped card was named as not captured")
	}

	lines := buildRunArchiveReportPDFLines(report, profile, nil, consistencyMatrixManifest())
	joined := strings.Join(lines, "\n")
	// Notes are client text: plain lines, never headings or table rows.
	if !strings.Contains(joined, "Load & latency\n"+reportPDFPlainLineMarker+"Note: Hold steady after the ramp.\n"+reportPDFPlainLineMarker+"Note: Breaches cluster at peak.") {
		t.Fatalf("PDF heading and notes are wrong:\n%s", joined)
	}
	var csv bytes.Buffer
	if err := writeRunArchiveReportCSVForProfile(report, &csv, profile, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csv.String(), "graphs,,analyst_note,Hold steady after the ramp.") {
		t.Fatalf("CSV does not carry the note:\n%s", csv.String())
	}
	if strings.Contains(csv.String(), "\nverdict,") {
		t.Fatal("CSV wrote a section the definition does not place")
	}
}

// TestRenderDefinitionSkipsUnknownBlocksIntoNotCaptured: a block id this
// build does not know and a card with no server rendering are named under
// "Not captured"; the rest of the definition renders.
func TestRenderDefinitionSkipsUnknownBlocksIntoNotCaptured(t *testing.T) {
	pinReportGeneratedAt(t)
	report := consistencyMatrixReport()
	def := ReportDefinition{ID: "newer", Name: "From a newer build", BaseProfile: "executive", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "card.from_a_newer_build", Title: "Future card"},
		{ID: "b2", Block: "card.latency_distribution"},
		{ID: "b3", Block: "card.group_breakdown", View: &ReportBlockView{Mode: "stages"}},
		{ID: "b4", Block: "card.kpi_scorecard"},
		{ID: "b5", Block: "section.no_longer_registered"},
	}}
	profile := profileForDefinitionForTest(t, def)
	if !reflect.DeepEqual(profile.SectionOrder, []string{"executive_overview"}) {
		t.Fatalf("sections = %v", profile.SectionOrder)
	}
	want := []string{"Future card", "Latency distribution", "Group breakdown", "section.no_longer_registered"}
	if profile.definition == nil || !reflect.DeepEqual(profile.definition.NotCaptured, want) {
		t.Fatalf("not captured = %+v, want %v", profile.definition, want)
	}
	body, err := renderRunArchiveHTMLReportForProfile(report, profile, nil, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if !strings.Contains(html, "Not captured for this run: Future card, Latency distribution, Group breakdown, section.no_longer_registered") {
		t.Fatal("the not-captured line does not name the blocks")
	}
	if reportSectionMarkerCount(html, "executive_overview") != 1 {
		t.Fatal("the mapped card did not render")
	}
	lines := strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, nil), "\n")
	if !strings.Contains(lines, "Not captured for this run: Future card, Latency distribution") {
		t.Fatal("the PDF does not name the blocks")
	}
}

func TestReportProfileForDefinitionRejectsUnknownBaseProfile(t *testing.T) {
	if _, err := reportProfileForDefinition(ReportDefinition{ID: "x", BaseProfile: "marketing"}); err == nil {
		t.Fatal("an unknown base profile resolved")
	}
	if _, err := reportProfileForDefinition(ReportDefinition{ID: "x"}); err == nil {
		t.Fatal("an empty base profile resolved to the default")
	}
}

func TestReportRequestDefinitionResolution(t *testing.T) {
	cases := []struct {
		query     string
		present   bool
		status    int
		base      string
		integrity bool
	}{
		{"", false, 0, "", false},
		{"profile=audit", false, 0, "", true},
		{"profile=Audit", false, 0, "", true},
		{"definition=builtin:audit", true, 0, "audit", true},
		{"definition=builtin:audit&profile=audit", true, 0, "audit", true},
		{"definition=builtin:engineer", true, 0, "engineer", false},
		{"definition=builtin:engineer&profile=audit", true, http.StatusBadRequest, "", false},
		{"definition=builtin:nope", true, http.StatusBadRequest, "", false},
		{"definition=11111111-2222-3333-4444-555555555555", true, http.StatusBadRequest, "", false},
	}
	for _, test := range cases {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/tests/x/report?"+test.query, nil)
		def, present, status, _ := reportDefinitionFromQuery(r)
		if present != test.present || status != test.status || def.BaseProfile != test.base {
			t.Errorf("%q: present %v status %d base %q", test.query, present, status, def.BaseProfile)
			continue
		}
		if status == 0 && reportRequestNeedsIntegrity(r, def, present) != test.integrity {
			t.Errorf("%q: integrity = %v, want %v", test.query, !test.integrity, test.integrity)
		}
	}
}

// TestRenderDefinitionAuditVerifiesIntegrity: definition=builtin:audit
// re-verifies the archive like profile=audit, on both report routes, and a
// definition that disagrees with the profile is refused.
func TestRenderDefinitionAuditVerifiesIntegrity(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	for _, path := range []string{"/api/v1/tests/native/report", "/api/v1/tests/native/archive/report?format=csv&"} {
		join := "?"
		if strings.Contains(path, "?") {
			join = ""
		}
		viaProfile := timeslotRequest(t, server, http.MethodGet, path+join+"profile=audit", nil)
		viaDefinition := timeslotRequest(t, server, http.MethodGet, path+join+"definition=builtin:audit", nil)
		viaEngineer := timeslotRequest(t, server, http.MethodGet, path+join+"definition=builtin:engineer", nil)
		for name, reply := range map[string]*httptest.ResponseRecorder{"profile": viaProfile, "definition": viaDefinition, "engineer": viaEngineer} {
			if reply.Code != http.StatusOK {
				t.Fatalf("%s %s: status %d %s", path, name, reply.Code, reply.Body.String())
			}
		}
		if strings.HasSuffix(path, "report") {
			if strings.Contains(viaDefinition.Body.String(), "<b>Artifact integrity</b><span>Not verified</span>") {
				t.Fatal("the audit definition did not verify the archive")
			}
			if !strings.Contains(viaDefinition.Body.String(), "<b>Artifact integrity</b>") {
				t.Fatal("the audit definition did not render the audit summary")
			}
			continue
		}
		if !strings.Contains(viaDefinition.Body.String(), "artifact_integrity,,status,") || !strings.Contains(viaProfile.Body.String(), "artifact_integrity,,status,") {
			t.Fatalf("the audit CSV carries no verified integrity:\n%s", viaDefinition.Body.String())
		}
		if strings.Contains(viaEngineer.Body.String(), "artifact_integrity,,status,") {
			t.Fatal("the engineer definition rendered audit sections")
		}
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report?definition=builtin:audit&profile=engineer", nil); reply.Code != http.StatusBadRequest {
		t.Fatalf("disagreeing profile: status %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=pdf&definition=builtin:nope", nil); reply.Code != http.StatusBadRequest {
		t.Fatalf("unknown definition: status %d", reply.Code)
	}
}
