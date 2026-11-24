package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// WP4.3: report commentary, verdicts, notification claims and RCA admission
// intents live in run-owned tables, not in app_settings. Each check runs on
// both dialects (run_settings_tables_postgres_integration_test.go).

func TestRunFamiliesNeverWriteAppSettings(t *testing.T) {
	checkRunFamiliesNeverWriteAppSettings(t, newHAFencingStore(t))
	// No storage or API source names the retired key families.
	for _, dir := range []string{".", "../api"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			source, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			for _, family := range []string{"report:annotations:", "report:verdict:", "run:notifications:", "rca-auto-admission:"} {
				if strings.Contains(string(source), family) {
					t.Errorf("%s still names the app_settings family %q", filepath.Join(dir, name), family)
				}
			}
		}
	}
}

func checkRunFamiliesNeverWriteAppSettings(t *testing.T, s *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	before := appSettingsKeys(t, s)
	in, now := telemetryOutboxFixture(t, s, "families-run")
	writeRunFamilyRows(t, s, "families-run", now)
	if _, state, err := s.EnqueueTelemetryNotification(ctx, in, now); err != nil || state != "enqueued" {
		t.Fatalf("enqueue = %s %v", state, err)
	}
	intent, err := s.EnsureRCAAutoAdmission(ctx, "families-run")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRCAAutoAdmission(ctx, *intent); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTest("families-run"); err != nil {
		t.Fatal(err)
	}
	if after := appSettingsKeys(t, s); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("app_settings keys changed:\nbefore %v\nafter  %v", before, after)
	}
}

func appSettingsKeys(t *testing.T, s *SQLiteStore) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT key FROM app_settings`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(keys)
	return keys
}

// writeRunFamilyRows writes one row of every run family for a run.
func writeRunFamilyRows(t *testing.T, s *SQLiteStore, run string, now time.Time) {
	t.Helper()
	if err := s.SaveRunReportAnnotations(RunReportRecord{TestID: run, Profile: "engineer", PayloadJSON: `{"schema_version":1}`, UpdatedAt: now, UpdatedBy: "analyst"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CompareAndSwapRunReportVerdict(RunReportRecord{TestID: run, PayloadJSON: `{"schema_version":1}`, UpdatedAt: now}, ""); err != nil || !ok {
		t.Fatalf("verdict = %v %v", ok, err)
	}
	if ok, err := s.ClaimRunNotification(run, "run_validity:pass", now); err != nil || !ok {
		t.Fatalf("claim = %v %v", ok, err)
	}
}

func TestReportAnnotationCompareAndSwapPreserved(t *testing.T) {
	checkReportAnnotationCompareAndSwapPreserved(t, newHAFencingStore(t))
}

func checkReportAnnotationCompareAndSwapPreserved(t *testing.T, s *SQLiteStore) {
	t.Helper()
	_, now := telemetryOutboxFixture(t, s, "cas-run")
	first := `{"schema_version":1,"title":"a"}`
	second := `{"schema_version":1,"title":"b"}`
	type casFn func(payload, expected string) (bool, error)
	for name, cas := range map[string]casFn{
		"annotations": func(payload, expected string) (bool, error) {
			return s.CompareAndSwapRunReportAnnotations(RunReportRecord{TestID: "cas-run", Profile: "executive", PayloadJSON: payload, UpdatedAt: now}, expected)
		},
		"verdict": func(payload, expected string) (bool, error) {
			return s.CompareAndSwapRunReportVerdict(RunReportRecord{TestID: "cas-run", PayloadJSON: payload, UpdatedAt: now}, expected)
		},
	} {
		get := func() string {
			var raw string
			var err error
			if name == "verdict" {
				raw, err = s.GetRunReportVerdict("cas-run")
			} else {
				raw, err = s.GetRunReportAnnotations("cas-run", "executive")
			}
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
		for _, step := range []struct {
			payload, expected string
			want              bool
			stored            string
		}{
			{first, "", true, first},
			// An empty witness creates the row only while it is absent.
			{second, "", false, first},
			// The witness is the stored text: equal JSON spelled differently
			// is a different witness.
			{second, `{"title":"a","schema_version":1}`, false, first},
			{second, first + " ", false, first},
			{second, first, true, second},
			{first, first, false, second},
		} {
			got, err := cas(step.payload, step.expected)
			if err != nil || got != step.want {
				t.Fatalf("%s: cas(%q, %q) = %v %v, want %v", name, step.payload, step.expected, got, err, step.want)
			}
			if stored := get(); stored != step.stored {
				t.Fatalf("%s: stored %q, want %q", name, stored, step.stored)
			}
		}
	}
	// The profile is part of the key.
	if raw, err := s.GetRunReportAnnotations("cas-run", "engineer"); err != nil || raw != "" {
		t.Fatalf("other profile = %q %v", raw, err)
	}
}

func TestNotificationClaimAfterRunDeleteIsRefused(t *testing.T) {
	checkNotificationClaimAfterRunDeleteIsRefused(t, newHAFencingStore(t))
}

func checkNotificationClaimAfterRunDeleteIsRefused(t *testing.T, s *SQLiteStore) {
	t.Helper()
	_, now := telemetryOutboxFixture(t, s, "claim-run")
	if ok, err := s.ClaimRunNotification("claim-run", "telemetry_acceptance:fail", now); err != nil || !ok {
		t.Fatalf("first claim = %v %v", ok, err)
	}
	if err := s.DeleteTest("claim-run"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"telemetry_acceptance:fail", "run_validity:pass"} {
		if ok, err := s.ClaimRunNotification("claim-run", kind, now); err != nil || ok {
			t.Fatalf("claim %s after delete = %v %v, want false and no error", kind, ok, err)
		}
	}
	if ok, err := s.ClaimRunNotification("never-existed", "telemetry_acceptance:fail", now); err != nil || ok {
		t.Fatalf("claim for an unknown run = %v %v", ok, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM run_notification_claims`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("claims left = %d %v", count, err)
	}
}

func TestRCAAdmissionKeysetPaging(t *testing.T) {
	checkRCAAdmissionKeysetPaging(t, newHAFencingStore(t))
}

func checkRCAAdmissionKeysetPaging(t *testing.T, s *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	var want []string
	// Created out of order: the scan orders by run id, not insertion.
	for _, i := range []int{3, 0, 4, 1, 2} {
		id := fmt.Sprintf("page-%02d", i)
		telemetryOutboxFixture(t, s, id)
		if _, err := s.EnsureRCAAutoAdmission(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		if i != 2 {
			want = append(want, fmt.Sprintf("page-%02d", i))
		}
	}
	// An unsupported version is kept and skipped, but still moves the cursor.
	if _, err := s.db.Exec(`UPDATE rca_auto_admissions SET version=2 WHERE test_id='page-02'`); err != nil {
		t.Fatal(err)
	}
	var got, cursors []string
	cursor := ""
	for page := 0; page < 10; page++ {
		list, next, err := s.ListRCAAutoAdmissions(ctx, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range list {
			if in.Token == "" || in.ProjectID != DefaultProjectID || in.Version != 1 {
				t.Fatalf("intent = %+v", in)
			}
			got = append(got, in.TestID)
		}
		if next == "" {
			break
		}
		if next <= cursor {
			t.Fatalf("cursor %q did not move past %q", next, cursor)
		}
		cursors = append(cursors, next)
		cursor = next
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("paged %v, want %v", got, want)
	}
	if strings.Join(cursors, ",") != "page-01,page-03,page-04" {
		t.Fatalf("cursors = %v", cursors)
	}
	if list, next, err := s.ListRCAAutoAdmissions(ctx, "page-04", 2); err != nil || len(list) != 0 || next != "" {
		t.Fatalf("past the end = %v %q %v", list, next, err)
	}
}

func TestRunDeleteCascadesReportRows(t *testing.T) {
	checkRunDeleteCascadesReportRows(t, newHAFencingStore(t))
}

func checkRunDeleteCascadesReportRows(t *testing.T, s *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	project := &Project{ID: "cascade-project", Name: "Cascade"}
	if err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"cascade-run", "cascade-kept", "cascade-project-run"} {
		_, now := telemetryOutboxFixture(t, s, run)
		if run == "cascade-project-run" {
			if _, err := s.db.Exec(`UPDATE tests SET project_id=? WHERE id=?`, project.ID, run); err != nil {
				t.Fatal(err)
			}
		}
		writeRunFamilyRows(t, s, run, now)
		if _, err := s.EnsureRCAAutoAdmission(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteTest("cascade-run"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(project.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"run_report_annotations", "run_report_verdicts", "run_notification_claims", "rca_auto_admissions"} {
		for run, want := range map[string]int{"cascade-run": 0, "cascade-project-run": 0, "cascade-kept": 1} {
			var count int
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE test_id=?`, run).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != want {
				t.Fatalf("%s rows for %s = %d, want %d", table, run, count, want)
			}
		}
	}
}
