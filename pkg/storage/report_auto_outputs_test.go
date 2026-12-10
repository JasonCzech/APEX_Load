package storage

import (
	"database/sql"
	"errors"
	"strings"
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
	// A stale claim on the last attempt is listed (the sweep checks whether
	// its file reached the archive before it fails it) but never claimed; its
	// claim can still be finished, complete, by its attempt.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET status = 'generating', attempts = ?, updated_at = ? WHERE test_id = ? AND format = 'html'`, ReportAutoOutputMaxAttempts, time.Now().UTC().Add(-time.Hour), "retry-run"); err != nil {
		t.Fatal(err)
	}
	pending, err = s.ListPendingReportAutoOutputs(100, 0)
	if err != nil {
		t.Fatal(err)
	}
	listedStale := false
	for _, row := range pending {
		listedStale = listedStale || (row.Format == "html" && row.Status == ReportAutoOutputGenerating && row.Attempts == ReportAutoOutputMaxAttempts)
	}
	if !listedStale {
		t.Fatalf("a stale last claim was not listed: %+v", pending)
	}
	if _, claimed, err := s.ClaimReportAutoOutput("retry-run", "t-on", "html", 0); err != nil || claimed {
		t.Fatalf("a stale last claim was claimed again (%v, %v)", claimed, err)
	}
	if err := s.FinishReportAutoOutput("retry-run", "t-on", "html", ReportAutoOutputMaxAttempts, ReportAutoOutputComplete, "report-t-on.html", ""); err != nil {
		t.Fatalf("complete a stale last claim: %v", err)
	}
	if done := reportAutoOutputKeys(t, s, "retry-run")["t-on/html"]; done.Status != ReportAutoOutputComplete || done.Artifact != "report-t-on.html" {
		t.Fatalf("stale last claim = %+v", done)
	}
	if err := s.FinishReportAutoOutput("retry-run", "missing", "pdf", 1, ReportAutoOutputFailed, "", "x"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("finish of an unknown row = %v", err)
	}
	// The claim fence: a finish whose claim was taken over (a later attempt
	// holds the row), or whose row is no longer generating, is refused and
	// changes nothing.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET status = 'queued', attempts = 0, error = '', artifact = '' WHERE test_id = ? AND format = 'html'`, "retry-run"); err != nil {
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

// exerciseReportAutoOutputDeferAndRefresh: deferring a run moves its listed
// rows behind another run's without counting an attempt, and leaves a held
// claim alone; refreshing a claim keeps it from going stale, records an
// artifact that later attempts keep, and is refused once the claim is lost.
func exerciseReportAutoOutputDeferAndRefresh(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-defer", "defer-a", map[string]string{"t-doc": reportAutoTemplateDocOnly})
	now := time.Now().UTC()
	if err := s.SaveTest(&TestRecord{ID: "defer-b", Name: "defer-b", Status: "COMPLETE", ProjectID: "auto-defer", StartTime: now, EndTime: &now}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"defer-a", "defer-b"} {
		if err := s.SaveRunArchive(sampleReportAutoOutputArchive(id)); err != nil {
			t.Fatal(err)
		}
	}
	// defer-a's row is the older one.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ? WHERE test_id = ?`, now.Add(-time.Hour), "defer-a"); err != nil {
		t.Fatal(err)
	}
	first := func() string {
		t.Helper()
		pending, err := s.ListPendingReportAutoOutputs(1, 0)
		if err != nil || len(pending) != 1 {
			t.Fatalf("pending = %+v, %v", pending, err)
		}
		return pending[0].TestID
	}
	if got := first(); got != "defer-a" {
		t.Fatalf("head of the queue = %s, want defer-a", got)
	}
	if err := s.DeferReportAutoOutputs("defer-a", 0, 24*time.Hour, "manifest unreadable"); err != nil {
		t.Fatal(err)
	}
	if got := first(); got != "defer-b" {
		t.Fatalf("head of the queue after deferring defer-a = %s, want defer-b", got)
	}
	if row := reportAutoOutputKeys(t, s, "defer-a")["t-doc/docx"]; row.Status != ReportAutoOutputQueued || row.Attempts != 0 {
		t.Fatalf("deferring changed the row: %+v", row)
	}
	claim, claimed, err := s.ClaimReportAutoOutput("defer-b", "t-doc", "docx", 0)
	if err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	// A held (not stale) claim is not touched by a deferral.
	heldAt := now.Add(-10 * time.Minute)
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ? WHERE test_id = ?`, heldAt, "defer-b"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeferReportAutoOutputs("defer-b", 0, 24*time.Hour, "manifest unreadable"); err != nil {
		t.Fatal(err)
	}
	if row := reportAutoOutputKeys(t, s, "defer-b")["t-doc/docx"]; row.UpdatedAt.After(heldAt.Add(time.Second)) {
		t.Fatalf("deferring touched a held claim: %+v", row)
	}
	// A claim about to go stale is refreshed and records the artifact.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ? WHERE test_id = ?`, now.Add(-time.Hour), "defer-b"); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshReportAutoOutputClaim("defer-b", "t-doc", "docx", claim.Attempts, "Page title"); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, again, err := s.ClaimReportAutoOutput("defer-b", "t-doc", "docx", 0); err != nil || again {
		t.Fatalf("a refreshed claim was taken over (%v, %v)", again, err)
	}
	if err := s.RefreshReportAutoOutputClaim("defer-b", "t-doc", "docx", claim.Attempts, ""); err != nil {
		t.Fatal(err)
	}
	if row := reportAutoOutputKeys(t, s, "defer-b")["t-doc/docx"]; row.Artifact != "Page title" {
		t.Fatalf("an empty refresh cleared the artifact: %+v", row)
	}
	if err := s.FinishReportAutoOutput("defer-b", "t-doc", "docx", claim.Attempts, ReportAutoOutputFailed, "Page title", "transient"); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshReportAutoOutputClaim("defer-b", "t-doc", "docx", claim.Attempts, ""); !errors.Is(err, ErrReportAutoOutputClaimLost) {
		t.Fatalf("refresh of a finished claim = %v", err)
	}
	next, claimed, err := s.ClaimReportAutoOutput("defer-b", "t-doc", "docx", 0)
	if err != nil || !claimed || next.Artifact != "Page title" {
		t.Fatalf("the next attempt lost the recorded artifact: %+v, %v, %v", next, claimed, err)
	}
}

// exerciseReportAutoOutputDeferralIsBounded (round 3 #1, round 4 #3, #6): a
// deferred run is not listed (or claimed) again before its delay; a deferral
// queues a failed row and a stale claim with attempts left again, with the
// reason and the row's own last failure, without counting an attempt, and
// leaves a stale last claim to the sweep; once the rows were queued maxAge
// ago a deferral ends every deferred row that is not held failed with no
// attempt left, and never touches a live claim or a stale last claim (the
// sweep ends it after checking whether it was published).
func exerciseReportAutoOutputDeferralIsBounded(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-bound", "bound-run", map[string]string{"t-on": reportAutoTemplateOn, "t-doc": reportAutoTemplateDocOnly})
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("bound-run")); err != nil {
		t.Fatal(err)
	}
	listed := func() []ReportAutoOutput {
		t.Helper()
		pending, err := s.ListPendingReportAutoOutputs(100, 0)
		if err != nil {
			t.Fatal(err)
		}
		return pending
	}
	before := time.Now().UTC()
	if err := s.DeferReportAutoOutputs("bound-run", time.Hour, 24*time.Hour, "manifest unreadable"); err != nil {
		t.Fatal(err)
	}
	if pending := listed(); len(pending) != 0 {
		t.Fatalf("a deferred run was listed again before its delay: %+v", pending)
	}
	if _, claimed, err := s.ClaimReportAutoOutput("bound-run", "t-doc", "docx", 0); err != nil || claimed {
		t.Fatalf("a deferred row was claimed before its delay (%v, %v)", claimed, err)
	}
	for key, row := range reportAutoOutputKeys(t, s, "bound-run") {
		if row.Status != ReportAutoOutputQueued || row.Attempts != 0 || !strings.Contains(row.Error, "manifest unreadable") || row.UpdatedAt.Before(before.Add(59*time.Minute)) {
			t.Fatalf("deferred row %s = %+v", key, row)
		}
	}
	// Due again: html fails once, pdf goes stale on its last attempt, the
	// confluence claim goes stale on its first.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ? WHERE test_id = ?`, time.Now().UTC().Add(-time.Minute), "bound-run"); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := s.ClaimReportAutoOutput("bound-run", "t-on", "html", 0); err != nil || !claimed {
		t.Fatalf("claim html = %v, %v", claimed, err)
	}
	if err := s.FinishReportAutoOutput("bound-run", "t-on", "html", 1, ReportAutoOutputFailed, "", "transient"); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"pdf", "confluence"} {
		if _, claimed, err := s.ClaimReportAutoOutput("bound-run", "t-on", format, 0); err != nil || !claimed {
			t.Fatalf("claim %s = %v, %v", format, claimed, err)
		}
	}
	staleAt := time.Now().UTC().Add(-time.Hour)
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET attempts = ?, updated_at = ? WHERE test_id = ? AND format = 'pdf'`, ReportAutoOutputMaxAttempts, staleAt, "bound-run"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ? WHERE test_id = ? AND format = 'confluence'`, staleAt, "bound-run"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeferReportAutoOutputs("bound-run", 0, 24*time.Hour, "manifest unreadable"); err != nil {
		t.Fatal(err)
	}
	rows := reportAutoOutputKeys(t, s, "bound-run")
	if row := rows["t-on/html"]; row.Status != ReportAutoOutputQueued || row.Attempts != 1 || row.Error != "waiting to retry: manifest unreadable; last failure: transient" {
		t.Fatalf("a failed row was not queued again with its last failure: %+v", row)
	}
	if row := rows["t-on/confluence"]; row.Status != ReportAutoOutputQueued || row.Attempts != 1 {
		t.Fatalf("a stale claim with attempts left was not queued again: %+v", row)
	}
	if row := rows["t-on/pdf"]; row.Status != ReportAutoOutputGenerating || row.Attempts != ReportAutoOutputMaxAttempts || row.UpdatedAt.After(staleAt.Add(time.Second)) {
		t.Fatalf("a deferral touched a stale last claim: %+v", row)
	}
	// docx is held by a live claim from here on.
	if _, claimed, err := s.ClaimReportAutoOutput("bound-run", "t-doc", "docx", 0); err != nil || !claimed {
		t.Fatalf("claim docx = %v, %v", claimed, err)
	}
	// The bound: rows queued more than maxAge ago end.
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET created_at = ? WHERE test_id = ?`, time.Now().UTC().Add(-25*time.Hour), "bound-run"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeferReportAutoOutputs("bound-run", time.Hour, 24*time.Hour, "manifest unreadable"); err != nil {
		t.Fatal(err)
	}
	rows = reportAutoOutputKeys(t, s, "bound-run")
	if row := rows["t-on/pdf"]; row.Status != ReportAutoOutputGenerating || row.Attempts != ReportAutoOutputMaxAttempts || row.UpdatedAt.After(staleAt.Add(time.Second)) {
		t.Fatalf("the bound ended a stale last claim the sweep had not checked: %+v", row)
	}
	for _, key := range []string{"t-on/html", "t-on/confluence"} {
		row := rows[key]
		if row.Status != ReportAutoOutputFailed || row.Attempts != ReportAutoOutputMaxAttempts || !strings.Contains(row.Error, "gave up") || !strings.Contains(row.Error, "24 hours") || !strings.Contains(row.Error, "manifest unreadable") {
			t.Fatalf("row %s did not end at the bound: %+v", key, row)
		}
	}
	if row := rows["t-doc/docx"]; row.Status != ReportAutoOutputGenerating || row.Attempts != 1 {
		t.Fatalf("the bound ended a live claim: %+v", row)
	}
	for _, row := range listed() {
		if row.TestID == "bound-run" && row.Format != "pdf" {
			t.Fatalf("an ended row is still listed: %+v", row)
		}
	}
}

// exerciseReportAutoOutputBoundNeedsPriorDeferral (round 4 #2, #6): rows
// queued long ago (no drain for a day) are not ended by the run's first
// deferral, only queued with the reason; a later deferral ends them. A row's
// own last failure is kept after the waiting reason across deferrals.
func exerciseReportAutoOutputBoundNeedsPriorDeferral(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-first", "first-run", map[string]string{"t-on": reportAutoTemplateOn})
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("first-run")); err != nil {
		t.Fatal(err)
	}
	// html failed once, with attempts left.
	if _, claimed, err := s.ClaimReportAutoOutput("first-run", "t-on", "html", 0); err != nil || !claimed {
		t.Fatalf("claim html = %v, %v", claimed, err)
	}
	if err := s.FinishReportAutoOutput("first-run", "t-on", "html", 1, ReportAutoOutputFailed, "", "render failed: boom"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE report_auto_outputs SET created_at = ? WHERE test_id = ?`, time.Now().UTC().Add(-48*time.Hour), "first-run"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeferReportAutoOutputs("first-run", 0, 24*time.Hour, "blob store blip"); err != nil {
		t.Fatal(err)
	}
	rows := reportAutoOutputKeys(t, s, "first-run")
	for key, row := range rows {
		if row.Status != ReportAutoOutputQueued || strings.Contains(row.Error, "gave up") || !strings.HasPrefix(row.Error, "waiting to retry: blob store blip") {
			t.Fatalf("the first deferral of an old run ended row %s: %+v", key, row)
		}
	}
	if row := rows["t-on/html"]; row.Error != "waiting to retry: blob store blip; last failure: render failed: boom" || row.Attempts != 1 {
		t.Fatalf("the deferral lost the row's failure: %+v", row)
	}
	if row := rows["t-on/pdf"]; row.Error != "waiting to retry: blob store blip" {
		t.Fatalf("a row with no failure got one: %+v", row)
	}
	// A second deferral within the bound keeps the last failure, with the
	// new reason.
	if err := s.DeferReportAutoOutputs("first-run", 0, 72*time.Hour, "still unreadable"); err != nil {
		t.Fatal(err)
	}
	if row := reportAutoOutputKeys(t, s, "first-run")["t-on/html"]; row.Status != ReportAutoOutputQueued || row.Error != "waiting to retry: still unreadable; last failure: render failed: boom" {
		t.Fatalf("a second deferral lost the row's failure: %+v", row)
	}
	// Past the bound, a run already deferred ends.
	if err := s.DeferReportAutoOutputs("first-run", 0, 24*time.Hour, "still unreadable"); err != nil {
		t.Fatal(err)
	}
	for key, row := range reportAutoOutputKeys(t, s, "first-run") {
		if row.Status != ReportAutoOutputFailed || row.Attempts != ReportAutoOutputMaxAttempts || !strings.Contains(row.Error, "gave up") || !strings.Contains(row.Error, "still unreadable") {
			t.Fatalf("row %s did not end at the bound after a prior deferral: %+v", key, row)
		}
	}
}

// exerciseReportAutoOutputRequeueClaim (round 4 #7): a claim given back is
// queued again, due now, without counting its attempt; a claim no longer
// held is refused.
func exerciseReportAutoOutputRequeueClaim(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportAutoOutputRun(t, s, "auto-requeue", "requeue-run", map[string]string{"t-doc": reportAutoTemplateDocOnly})
	if err := s.SaveRunArchive(sampleReportAutoOutputArchive("requeue-run")); err != nil {
		t.Fatal(err)
	}
	claim, claimed, err := s.ClaimReportAutoOutput("requeue-run", "t-doc", "docx", 0)
	if err != nil || !claimed || claim.Attempts != 1 {
		t.Fatalf("claim = %+v, %v, %v", claim, claimed, err)
	}
	if err := s.RequeueReportAutoOutputClaim("requeue-run", "t-doc", "docx", 2); !errors.Is(err, ErrReportAutoOutputClaimLost) {
		t.Fatalf("requeue of another attempt = %v", err)
	}
	if err := s.RequeueReportAutoOutputClaim("requeue-run", "t-doc", "docx", claim.Attempts); err != nil {
		t.Fatalf("requeue: %v", err)
	}
	row := reportAutoOutputKeys(t, s, "requeue-run")["t-doc/docx"]
	if row.Status != ReportAutoOutputQueued || row.Attempts != 0 || row.Error != "" {
		t.Fatalf("requeued row = %+v", row)
	}
	if err := s.RequeueReportAutoOutputClaim("requeue-run", "t-doc", "docx", claim.Attempts); !errors.Is(err, ErrReportAutoOutputClaimLost) {
		t.Fatalf("second requeue = %v", err)
	}
	pending, err := s.ListPendingReportAutoOutputs(10, 0)
	if err != nil || len(pending) != 1 || pending[0].TestID != "requeue-run" {
		t.Fatalf("a requeued row is not due at once: %+v, %v", pending, err)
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

func TestReportAutoOutputDeferAndRefresh(t *testing.T) {
	exerciseReportAutoOutputDeferAndRefresh(t, openReportDefinitionStore(t))
}

func TestReportAutoOutputDeferralIsBounded(t *testing.T) {
	exerciseReportAutoOutputDeferralIsBounded(t, openReportDefinitionStore(t))
}

func TestReportAutoOutputBoundNeedsPriorDeferral(t *testing.T) {
	exerciseReportAutoOutputBoundNeedsPriorDeferral(t, openReportDefinitionStore(t))
}

func TestReportAutoOutputRequeueClaim(t *testing.T) {
	exerciseReportAutoOutputRequeueClaim(t, openReportDefinitionStore(t))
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
