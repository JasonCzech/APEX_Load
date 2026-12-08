package storage

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

// seedReportAutoOutputRun stores a terminal run of the project and a
// template of the project for each given definition JSON (id -> json).
func seedReportAutoOutputRun(t *testing.T, s *SQLiteStore, projectID, testID string, templates map[string]string) {
	t.Helper()
	seedReportDefinitionProject(t, s, projectID)
	for id, definition := range templates {
		def := &StoredReportDefinition{ID: id, ProjectID: projectID, Name: "Template " + id, Owner: "analyst", DefinitionJSON: definition}
		if err := s.CreateReportDefinition(def); err != nil {
			t.Fatalf("create template %s: %v", id, err)
		}
	}
	now := time.Now().UTC()
	if err := s.SaveTest(&TestRecord{ID: testID, Name: testID, Status: "COMPLETE", ProjectID: projectID, StartTime: now, EndTime: &now}); err != nil {
		t.Fatalf("save run: %v", err)
	}
}

func sampleReportAutoOutputArchive(testID string) *RunArchiveRecord {
	now := time.Now().UTC()
	return &RunArchiveRecord{TestID: testID, ArchivePath: "/tmp/" + testID, ManifestPath: "/tmp/" + testID + "/manifest.json", CreatedAt: now, CompletedAt: now}
}

const (
	reportAutoTemplateOn      = `{"name":"On","auto":{"on_run_end":true,"formats":["html","pdf","HTML"],"confluence":true}}`
	reportAutoTemplateOff     = `{"name":"Off","auto":{"on_run_end":false,"formats":["html"],"confluence":true}}`
	reportAutoTemplateNoAuto  = `{"name":"None"}`
	reportAutoTemplateDocOnly = `{"name":"Doc","auto":{"on_run_end":true,"formats":["docx"]}}`
)

func reportAutoOutputKeys(t *testing.T, s *SQLiteStore, testID string) map[string]ReportAutoOutput {
	t.Helper()
	rows, err := s.ListReportAutoOutputs(testID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	out := map[string]ReportAutoOutput{}
	for _, row := range rows {
		out[row.DefinitionID+"/"+row.Format] = row
	}
	return out
}

// exerciseReportAutoOutputEnqueuedAtArchiveCommit: the run's first archive
// commit queues a row per template that generates at run end and per format
// (deduplicated, plus confluence); a re-save queues nothing new and keeps the
// state of the rows already there; a template of another project, one with
// auto off and one with no auto queue nothing; an archive saved without auto
// publishing (an imported run) queues nothing.
func exerciseReportAutoOutputEnqueuedAtArchiveCommit(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-a", "auto-run", map[string]string{"t-on": reportAutoTemplateOn, "t-off": reportAutoTemplateOff, "t-none": reportAutoTemplateNoAuto, "t-doc": reportAutoTemplateDocOnly})
	seedReportAutoOutputRun(t, s, "auto-b", "other-run", map[string]string{"t-other": reportAutoTemplateOn})
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("auto-run")); err != nil {
		t.Fatalf("save archive: %v", err)
	}
	got := reportAutoOutputKeys(t, s, "auto-run")
	want := []string{"t-on/html", "t-on/pdf", "t-on/confluence", "t-doc/docx"}
	if len(got) != len(want) {
		t.Fatalf("queued %v, want %v", got, want)
	}
	for _, key := range want {
		row, ok := got[key]
		if !ok || row.Status != ReportAutoOutputQueued || row.Attempts != 0 || row.CreatedAt.IsZero() {
			t.Fatalf("row %s = %+v (present %v)", key, row, ok)
		}
	}
	// A claimed row keeps its state through a re-save; nothing is queued twice.
	if _, claimed, err := s.ClaimReportAutoOutput("auto-run", "t-on", "html", time.Minute); err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("auto-run")); err != nil {
		t.Fatalf("re-save archive: %v", err)
	}
	again := reportAutoOutputKeys(t, s, "auto-run")
	if len(again) != len(want) || again["t-on/html"].Status != ReportAutoOutputGenerating || again["t-on/html"].Attempts != 1 {
		t.Fatalf("after re-save %+v", again)
	}
	if rows, err := s.ListReportAutoOutputs("other-run"); err != nil || len(rows) != 0 {
		t.Fatalf("another run's queue = %v, %v", rows, err)
	}
	// An imported archive (no automatic publishing) queues nothing.
	if err := s.SaveRunArchiveWithoutAutoPublish(sampleReportAutoOutputArchive("other-run")); err != nil {
		t.Fatalf("save imported archive: %v", err)
	}
	if rows, err := s.ListReportAutoOutputs("other-run"); err != nil || len(rows) != 0 {
		t.Fatalf("imported run queued %v, %v", rows, err)
	}
}

// exerciseReportAutoOutputReEnqueueIsIdempotent: a second first-commit path
// over the same rows (the finalization commit after a catalog save) inserts
// nothing twice, and a re-save after the template was switched on queues
// nothing (only the first commit is a run end).
func exerciseReportAutoOutputReEnqueueIsIdempotent(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-idem", "idem-run", map[string]string{"t-doc": reportAutoTemplateDocOnly})
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("idem-run")); err != nil {
		t.Fatalf("save archive: %v", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := enqueueReportAutoOutputsTx(tx, "idem-run", "auto-idem"); err != nil {
			_ = tx.Rollback()
			t.Fatalf("enqueue again: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ListReportAutoOutputs("idem-run"); err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v, %v", rows, err)
	}
	late := &StoredReportDefinition{ID: "t-late", ProjectID: "auto-idem", Name: "Late", DefinitionJSON: reportAutoTemplateOn}
	if err := s.CreateReportDefinition(late); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("idem-run")); err != nil {
		t.Fatalf("re-save archive: %v", err)
	}
	if rows, err := s.ListReportAutoOutputs("idem-run"); err != nil || len(rows) != 1 {
		t.Fatalf("a re-save queued a template added after the run ended: %v, %v", rows, err)
	}
}

// exerciseReportAutoOutputRetriesAreBounded: each claim counts an attempt; a
// failed row is retried after the delay, never more than three times, and a
// stale claim on the last attempt ends failed; a complete row is never
// claimed again and a give-up never overwrites it.
func exerciseReportAutoOutputRetriesAreBounded(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-retry", "retry-run", map[string]string{"t-on": reportAutoTemplateOn})
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("retry-run")); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= ReportAutoOutputMaxAttempts; attempt++ {
		pending, err := s.ListPendingReportAutoOutputs(100, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range pending {
			found = found || (row.DefinitionID == "t-on" && row.Format == "pdf")
		}
		if !found {
			t.Fatalf("attempt %d: pdf row not pending in %+v", attempt, pending)
		}
		row, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "pdf", 0)
		if err != nil || !claimed || row.Attempts != attempt || row.Status != ReportAutoOutputGenerating {
			t.Fatalf("attempt %d: claim %+v %v %v", attempt, row, claimed, err)
		}
		if _, again, err := s.ClaimReportAutoOutput("retry-run", "t-on", "pdf", 0); err != nil || again {
			t.Fatalf("attempt %d: a held claim was claimed again (%v, %v)", attempt, again, err)
		}
		if err := s.FinishReportAutoOutput("retry-run", "t-on", "pdf", attempt, ReportAutoOutputFailed, "", "render failed"); err != nil {
			t.Fatal(err)
		}
	}
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "pdf", 0); err != nil || claimed {
		t.Fatalf("a fourth attempt was claimed (%v, %v)", claimed, err)
	}
	pending, err := s.ListPendingReportAutoOutputs(100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range pending {
		if row.Format == "pdf" {
			t.Fatalf("an exhausted row is still pending: %+v", row)
		}
	}
	final := reportAutoOutputKeys(t, s, "retry-run")["t-on/pdf"]
	if final.Status != ReportAutoOutputFailed || final.Attempts != ReportAutoOutputMaxAttempts || final.Error != "render failed" {
		t.Fatalf("final row %+v", final)
	}
	// A failed row waits for the retry delay.
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "html", time.Hour); err != nil || !claimed {
		t.Fatalf("claim html = %v, %v", claimed, err)
	}
	if err := s.FinishReportAutoOutput("retry-run", "t-on", "html", 1, ReportAutoOutputFailed, "", "transient"); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "html", time.Hour); err != nil || claimed {
		t.Fatalf("a failed row was retried before its delay (%v, %v)", claimed, err)
	}
	// A complete row stays complete.
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "confluence", 0); err != nil || !claimed {
		t.Fatal(err)
	}
	if err := s.FinishReportAutoOutput("retry-run", "t-on", "confluence", 1, ReportAutoOutputComplete, "https://wiki/page", "ignored"); err != nil {
		t.Fatal(err)
	}
	if err := s.GiveUpReportAutoOutput("retry-run", "t-on", "confluence", ReportAutoOutputAbandoned, "gone"); err != nil {
		t.Fatal(err)
	}
	done := reportAutoOutputKeys(t, s, "retry-run")["t-on/confluence"]
	if done.Status != ReportAutoOutputComplete || done.Artifact != "https://wiki/page" || done.Error != "" {
		t.Fatalf("complete row = %+v", done)
	}
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "confluence", 0); err != nil || claimed {
		t.Fatalf("a complete row was claimed (%v, %v)", claimed, err)
	}
	// A stale claim on the last attempt ends failed.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET status = 'generating', attempts = ?, updated_at = ? WHERE test_id = ? AND format = 'html'`, ReportAutoOutputMaxAttempts, time.Now().UTC().Add(-time.Hour), "retry-run"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListPendingReportAutoOutputs(100, 0); err != nil {
		t.Fatal(err)
	}
	if stale := reportAutoOutputKeys(t, s, "retry-run")["t-on/html"]; stale.Status != ReportAutoOutputFailed || stale.Error == "" {
		t.Fatalf("stale last claim = %+v", stale)
	}
	if err := s.FinishReportAutoOutput("retry-run", "missing", "pdf", 1, ReportAutoOutputFailed, "", "x"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("finish of an unknown row = %v", err)
	}
	// The claim fence: a finish whose claim was taken over (a later attempt
	// holds the row), or whose row is no longer generating, is refused and
	// changes nothing.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET status = 'queued', attempts = 0, error = '' WHERE test_id = ? AND format = 'html'`, "retry-run"); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "html", 0); err != nil || !claimed {
		t.Fatalf("claim html = %v, %v", claimed, err)
	}
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ? WHERE test_id = ? AND format = 'html'`, time.Now().UTC().Add(-time.Hour), "retry-run"); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "html", 0); err != nil || !claimed {
		t.Fatalf("take over a stale claim = %v, %v", claimed, err)
	}
	if err := s.FinishReportAutoOutput("retry-run", "t-on", "html", 1, ReportAutoOutputComplete, "stale", ""); !errors.Is(err, ErrReportAutoOutputClaimLost) {
		t.Fatalf("finish under a lost claim = %v", err)
	}
	if row := reportAutoOutputKeys(t, s, "retry-run")["t-on/html"]; row.Status != ReportAutoOutputGenerating || row.Attempts != 2 || row.Artifact != "" {
		t.Fatalf("a lost claim changed the row: %+v", row)
	}
	if err := s.FinishReportAutoOutput("retry-run", "t-on", "html", 2, ReportAutoOutputComplete, "current", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishReportAutoOutput("retry-run", "t-on", "html", 2, ReportAutoOutputFailed, "", "late"); !errors.Is(err, ErrReportAutoOutputClaimLost) {
		t.Fatalf("a second finish of one claim = %v", err)
	}
	if row := reportAutoOutputKeys(t, s, "retry-run")["t-on/html"]; row.Status != ReportAutoOutputComplete || row.Artifact != "current" {
		t.Fatalf("row after the fenced finishes = %+v", row)
	}
}

// exerciseReportAutoOutputsDeletedWithRun: rows go with their run.
func exerciseReportAutoOutputsDeletedWithRun(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-del", "del-run", map[string]string{"t-doc": reportAutoTemplateDocOnly})
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("del-run")); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTest("del-run"); err != nil {
		t.Fatalf("delete run: %v", err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM report_auto_outputs WHERE test_id = ?`, "del-run").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rows left after the run was deleted: %d, %v", count, err)
	}
}

func TestReportAutoOutputEnqueuedAtArchiveCommit(t *testing.T) {
	exerciseReportAutoOutputEnqueuedAtArchiveCommit(t, openReportDefinitionStore(t))
}

func TestReportAutoOutputReEnqueueIsIdempotent(t *testing.T) {
	exerciseReportAutoOutputReEnqueueIsIdempotent(t, openReportDefinitionStore(t))
}

func TestReportAutoOutputRetriesAreBounded(t *testing.T) {
	exerciseReportAutoOutputRetriesAreBounded(t, openReportDefinitionStore(t))
}

func TestReportAutoOutputsDeletedWithRun(t *testing.T) {
	exerciseReportAutoOutputsDeletedWithRun(t, openReportDefinitionStore(t))
}

func TestReportAutoOutputFormatsFor(t *testing.T) {
	cases := map[string][]string{
		reportAutoTemplateOn:     {"html", "pdf", "confluence"},
		reportAutoTemplateOff:    nil,
		reportAutoTemplateNoAuto: nil,
		`not json`:               nil,
		`{"auto":{"on_run_end":true,"formats":["../x","confluence","pptx"]}}`: {"pptx"},
	}
	for input, want := range cases {
		got := reportAutoOutputFormatsFor(input)
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", input, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: %v, want %v", input, got, want)
			}
		}
	}
}
