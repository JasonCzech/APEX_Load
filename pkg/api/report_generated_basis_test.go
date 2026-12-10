package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

// getNarrativeResponse is getNarrative with the whole response, basis
// included.
func getNarrativeResponse(t *testing.T, server *Server, query string) reportAnnotationsResponse {
	t.Helper()
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/v1/tests/narrative-run/report/annotations?"+query, nil))
	var out reportAnnotationsResponse
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &out) != nil {
		t.Fatalf("GET %s: %d %s", query, resp.Code, resp.Body.String())
	}
	return out
}

func decodeAnnotationsResponse(t *testing.T, resp *httptest.ResponseRecorder) reportAnnotationsResponse {
	t.Helper()
	var out reportAnnotationsResponse
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &out) != nil {
		t.Fatalf("PUT: %d %s", resp.Code, resp.Body.String())
	}
	return out
}

// makeNarrativeArchiveUnreadable denies the run's manifest to this user and
// drops the cached report, so building the archive report fails with an
// archive-caused transient error.
func makeNarrativeArchiveUnreadable(t *testing.T, server *Server) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not deny this user a read")
	}
	server.runner.mu.Lock()
	record := server.runner.archives["narrative-run"]
	server.runner.mu.Unlock()
	if err := os.Chmod(record.ManifestPath, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(record.ManifestPath, 0o644) })
	server.archiveReadCaches().reports.deleteTest("narrative-run")
}

// A read names each field it shows with generated text; a save that sends
// that basis back stores the generated text resent unedited empty, keeps the
// analyst's edits, and never needs the archive: with the archive unreadable
// it is saved, not refused, and nothing is counted toward the bound. The same
// save without a basis (an older or API client) is still refused.
func TestGeneratedBasisSaveNeedsNoArchive(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	loaded := getNarrativeResponse(t, server, "profile=engineer&population=action")
	shown, basis := loaded.Annotations, loaded.GeneratedBasis
	if basis == nil || basis.ExecutiveNarrative == nil || basis.ExecutiveNarrative.Population != "action" || basis.Title == "" {
		t.Fatalf("read basis = %+v, want the generated narrative (action) and title", basis)
	}
	for id, text := range shown.SectionComments {
		if _, ok := basis.SectionComments[id]; ok != (strings.TrimSpace(text) != "") {
			t.Fatalf("basis for section %q = %v, shown %q: only non-empty generated text has an entry", id, ok, text)
		}
	}
	makeNarrativeArchiveUnreadable(t, server)

	sent := resendWithVerdict(shown, "", "")
	sent.SectionComments = map[string]string{
		"overview":    "Hand-written overview.",
		"performance": shown.SectionComments["performance"],
		"sla":         "  " + shown.SectionComments["sla"] + "\n",
	}
	legacy := putReportAnnotations(t, server, "narrative-run", "engineer", sent)
	if legacy.Code != http.StatusServiceUnavailable || reportAnnotationsErrorBody(t, legacy)["code"] != reportArchiveUnavailableCode {
		t.Fatalf("save without a basis while the archive cannot be read = %d %s, want 503", legacy.Code, legacy.Body.String())
	}
	server.archiveUnavailable.succeeded("narrative-run")

	sent.GeneratedBasis = basis
	saved := decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", sent))
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored == nil {
		t.Fatalf("stored = %+v %v", stored, err)
	}
	if stored.ExecutiveNarrative != "" || stored.Title != "" || stored.SectionComments["performance"] != "" || stored.SectionComments["sla"] != "" {
		t.Fatalf("stored %+v, want the generated text left out", stored)
	}
	if stored.SectionComments["overview"] != "Hand-written overview." {
		t.Fatalf("stored overview %q, want the analyst's text", stored.SectionComments["overview"])
	}
	server.archiveUnavailable.mu.Lock()
	streaks := len(server.archiveUnavailable.streaks)
	server.archiveUnavailable.mu.Unlock()
	if streaks != 0 {
		t.Fatalf("a save with a basis counted %d archive failures", streaks)
	}
	// The response shows what was sent, with the generated narrative's
	// population, and names the generated fields for the next save.
	if saved.Annotations.ExecutiveNarrative != shown.ExecutiveNarrative || saved.Annotations.NarrativePopulation != "action" || saved.Annotations.Title != shown.Title {
		t.Fatalf("response shows %+v", saved.Annotations)
	}
	next := saved.GeneratedBasis
	if next == nil || next.ExecutiveNarrative == nil || *next.ExecutiveNarrative != *basis.ExecutiveNarrative || next.Title != basis.Title ||
		next.SectionComments["performance"] != basis.SectionComments["performance"] || next.SectionComments["sla"] != basis.SectionComments["sla"] {
		t.Fatalf("response basis = %+v, want the generated fields of the read", next)
	}
	if _, ok := next.SectionComments["overview"]; ok {
		t.Fatal("response basis names the analyst's overview as generated")
	}

	// The response's basis carries the next save: an edit to the
	// performance comment is stored, the rest stays generated.
	again := resendWithVerdict(saved.Annotations, "", "")
	again.SectionComments["performance"] = "Throughput was fine."
	again.GeneratedBasis = next
	decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", again))
	stored, _ = loadReportAnnotations(server.store, "narrative-run", "engineer")
	if stored.ExecutiveNarrative != "" || stored.Title != "" || stored.SectionComments["sla"] != "" || stored.SectionComments["performance"] != "Throughput was fine." {
		t.Fatalf("second save stored %+v", stored)
	}
}

// Text the basis does not name is the analyst's, even when it is generated
// text of another population or the archive would have recognised it: a
// narrative generated for another population than the basis entry's, a
// basis entry whose population was changed, an edited title.
func TestGeneratedBasisOnlyMatchesItsOwnText(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	actionRead := getNarrativeResponse(t, server, "profile=engineer&population=action")
	transactionRead := getNarrativeResponse(t, server, "profile=engineer&population=transaction")
	if actionRead.Annotations.ExecutiveNarrative == transactionRead.Annotations.ExecutiveNarrative {
		t.Fatal("fixture populations generate the same narrative")
	}

	// The transaction narrative sent with the action read's basis.
	sent := resendWithVerdict(transactionRead.Annotations, "", "")
	sent.Title = actionRead.Annotations.Title + " (draft)"
	sent.GeneratedBasis = actionRead.GeneratedBasis
	saved := decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", sent))
	stored, _ := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if stored.ExecutiveNarrative != transactionRead.Annotations.ExecutiveNarrative || stored.NarrativePopulation != "transaction" {
		t.Fatalf("narrative not named by the basis stored as (%s) %q, want the analyst's", stored.NarrativePopulation, stored.ExecutiveNarrative)
	}
	if stored.Title != sent.Title {
		t.Fatalf("edited title stored as %q", stored.Title)
	}
	// The response carries the read's entries forward (the generated text
	// those fields have), not digests of the analyst's text.
	if n := saved.GeneratedBasis.ExecutiveNarrative; n == nil || *n != *actionRead.GeneratedBasis.ExecutiveNarrative || saved.GeneratedBasis.Title != actionRead.GeneratedBasis.Title {
		t.Fatalf("response basis %+v, want the read's entries carried forward", saved.GeneratedBasis)
	}
}

// Generated text restored after an analyst edit is generated again: the
// read's basis covers every field with generated text, the analyst's saved
// fields included, and a save's response keeps the entries of the fields it
// edited, so restoring the generated text with either basis stores it empty,
// without the archive.
func TestGeneratedBasisRestoredGeneratedTextIsStoredEmpty(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	original := getNarrativeResponse(t, server, "profile=engineer&population=action")
	shown, basis := original.Annotations, original.GeneratedBasis

	edited := resendWithVerdict(shown, "", "")
	edited.Title = "Analyst title"
	edited.ExecutiveNarrative = "Analyst narrative."
	edited.NarrativePopulation = "action"
	edited.SectionComments = map[string]string{"performance": "Analyst performance note.", "sla": shown.SectionComments["sla"]}
	edited.GeneratedBasis = basis
	saved := decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", edited))
	stored, _ := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if stored.Title != "Analyst title" || stored.ExecutiveNarrative != "Analyst narrative." || stored.SectionComments["performance"] != "Analyst performance note." {
		t.Fatalf("edit stored %+v", stored)
	}
	next := saved.GeneratedBasis
	if next == nil || next.Title != basis.Title || next.ExecutiveNarrative == nil || *next.ExecutiveNarrative != *basis.ExecutiveNarrative ||
		next.SectionComments["performance"] != basis.SectionComments["performance"] {
		t.Fatalf("response basis %+v dropped the edited fields' entries (read basis %+v)", next, basis)
	}

	// A read of the saved commentary still names the generated text of the
	// fields that now show the analyst's.
	reread := getNarrativeResponse(t, server, "profile=engineer&population=action")
	if reread.Annotations.Title != "Analyst title" || reread.GeneratedBasis.Title != basis.Title ||
		reread.GeneratedBasis.ExecutiveNarrative == nil || *reread.GeneratedBasis.ExecutiveNarrative != *basis.ExecutiveNarrative ||
		reread.GeneratedBasis.SectionComments["performance"] != basis.SectionComments["performance"] {
		t.Fatalf("read of saved fields: basis %+v, want the generated entries %+v", reread.GeneratedBasis, basis)
	}
	// Restoring needs no archive.
	makeNarrativeArchiveUnreadable(t, server)

	for name, restoreBasis := range map[string]*reportGeneratedBasis{"save response": next, "read": reread.GeneratedBasis} {
		latest, _ := loadReportAnnotations(server.store, "narrative-run", "engineer")
		restored := resendWithVerdict(saved.Annotations, "", "")
		restored.ExpectedUpdatedAt = latest.UpdatedAt
		restored.Title = shown.Title
		restored.ExecutiveNarrative = shown.ExecutiveNarrative
		restored.NarrativePopulation = "action"
		restored.SectionComments = map[string]string{"performance": shown.SectionComments["performance"], "sla": shown.SectionComments["sla"]}
		restored.GeneratedBasis = restoreBasis
		decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", restored))
		stored, _ = loadReportAnnotations(server.store, "narrative-run", "engineer")
		if stored.Title != "" || stored.ExecutiveNarrative != "" || stored.SectionComments["performance"] != "" {
			t.Fatalf("%s basis: restored generated text stored as %+v, want empty", name, stored)
		}
		// Edit again for the next case.
		again := resendWithVerdict(saved.Annotations, "", "")
		again.ExpectedUpdatedAt = stored.UpdatedAt
		again.GeneratedBasis = next
		decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", again))
	}
}

// An edited narrative sent with a basis but no population keeps the
// population, and the meaning, of the saved narrative it replaces; with no
// saved narrative it takes the basis entry's. Never "" when one is known.
func TestGeneratedBasisEditedNarrativeWithoutPopulation(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	read := getNarrativeResponse(t, server, "profile=engineer&population=action")
	makeNarrativeArchiveUnreadable(t, server)

	// No saved narrative: the generated one the basis names was edited.
	first := resendWithVerdict(read.Annotations, "", "")
	first.ExecutiveNarrative, first.NarrativePopulation = "First edit.", ""
	first.GeneratedBasis = read.GeneratedBasis
	saved := decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", first))
	stored, _ := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if stored.NarrativePopulation != "action" || stored.NarrativePopulationVersion != reportNarrativePopulationVersion {
		t.Fatalf("edit of the generated narrative stored as %q v%d, want action v%d", stored.NarrativePopulation, stored.NarrativePopulationVersion, reportNarrativePopulationVersion)
	}

	// A saved narrative (here one saved before EX5, "transaction" with no
	// version) edited without a population keeps its population and meaning,
	// not the basis entry's.
	stored.NarrativePopulation, stored.NarrativePopulationVersion = "transaction", 0
	if err := saveReportAnnotations(server.store, stored); err != nil {
		t.Fatal(err)
	}
	second := resendWithVerdict(saved.Annotations, "", "")
	second.ExpectedUpdatedAt = stored.UpdatedAt
	second.ExecutiveNarrative, second.NarrativePopulation = "Second edit.", ""
	second.GeneratedBasis = saved.GeneratedBasis
	decodeAnnotationsResponse(t, putReportAnnotations(t, server, "narrative-run", "engineer", second))
	stored, _ = loadReportAnnotations(server.store, "narrative-run", "engineer")
	if stored.ExecutiveNarrative != "Second edit." || stored.NarrativePopulation != "transaction" || stored.NarrativePopulationVersion != 0 {
		t.Fatalf("edit of a saved narrative stored as (%q v%d) %q, want transaction v0", stored.NarrativePopulation, stored.NarrativePopulationVersion, stored.ExecutiveNarrative)
	}
}

// A basis entry relabelled to another population does not match the text
// generated for the one it was read under.
func TestGeneratedBasisRelabelledPopulationDoesNotMatch(t *testing.T) {
	server2, _ := narrativeRouteServer(t)
	read := getNarrativeResponse(t, server2, "profile=engineer&population=action")
	forged := *read.GeneratedBasis
	narrative := *forged.ExecutiveNarrative
	narrative.Population = "transaction"
	forged.ExecutiveNarrative = &narrative
	relabelled := resendWithVerdict(read.Annotations, "", "")
	relabelled.GeneratedBasis = &forged
	decodeAnnotationsResponse(t, putReportAnnotations(t, server2, "narrative-run", "engineer", relabelled))
	stored, _ := loadReportAnnotations(server2.store, "narrative-run", "engineer")
	if stored.ExecutiveNarrative != read.Annotations.ExecutiveNarrative {
		t.Fatalf("relabelled basis entry matched: stored narrative %q", stored.ExecutiveNarrative)
	}
	// The title entry was untouched: still recognised.
	if stored.Title != "" {
		t.Fatalf("title stored as %q, want the generated title left out", stored.Title)
	}
}

// A malformed basis is refused before anything is read or written.
func TestGeneratedBasisMalformedIsRefused(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	read := getNarrativeResponse(t, server, "profile=engineer")
	valid := strings.Repeat("a", 64)
	cases := map[string]*reportGeneratedBasis{
		"short digest":       {Title: "abc"},
		"uppercase digest":   {Title: strings.Repeat("A", 64)},
		"non-hex digest":     {SectionComments: map[string]string{"sla": strings.Repeat("g", 64)}},
		"unknown section":    {SectionComments: map[string]string{"decision": valid}},
		"empty section":      {SectionComments: map[string]string{"sla": ""}},
		"narrative digest":   {ExecutiveNarrative: &reportGeneratedNarrativeBasis{Population: "action"}},
		"invalid population": {ExecutiveNarrative: &reportGeneratedNarrativeBasis{Population: "requests", Digest: valid}},
	}
	for name, basis := range cases {
		sent := resendWithVerdict(read.Annotations, "", "")
		sent.GeneratedBasis = basis
		resp := putReportAnnotations(t, server, "narrative-run", "engineer", sent)
		if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "generated_basis") {
			t.Errorf("%s: PUT = %d %s, want 400", name, resp.Code, resp.Body.String())
		}
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer"); err != nil || stored != nil {
		t.Fatalf("refused saves stored %+v %v", stored, err)
	}
}

// The digest binds the run, the audience, the field and the narrative's
// population, and compares text trimmed.
func TestGeneratedDigestBindsItsField(t *testing.T) {
	base := reportGeneratedDigest("run", "engineer", "executive_narrative", "action", "Text.")
	if !validReportGeneratedDigest(base) {
		t.Fatalf("digest %q is not 64 lowercase hex digits", base)
	}
	if reportGeneratedDigest("run", "engineer", "executive_narrative", "action", "  Text.\n") != base {
		t.Fatal("digest is not of the trimmed text")
	}
	for name, other := range map[string]string{
		"run":        reportGeneratedDigest("other-run", "engineer", "executive_narrative", "action", "Text."),
		"profile":    reportGeneratedDigest("run", "executive", "executive_narrative", "action", "Text."),
		"field":      reportGeneratedDigest("run", "engineer", "title", "action", "Text."),
		"population": reportGeneratedDigest("run", "engineer", "executive_narrative", "transaction", "Text."),
		"text":       reportGeneratedDigest("run", "engineer", "executive_narrative", "action", "Text"),
		// Length prefixes keep parts from running into each other.
		"boundary": reportGeneratedDigest("run", "engineer", "executive_narrative", "actionT", "ext."),
	} {
		if other == base {
			t.Errorf("digest ignores the %s", name)
		}
	}
	var nilBasis *reportGeneratedBasis
	if nilBasis.matchesTitle("run", "engineer", "T") || nilBasis.matchNarrative("run", "engineer", "T") != nil || nilBasis.matchesSection("run", "engineer", "sla", "T") {
		t.Fatal("a nil basis matched")
	}
}
