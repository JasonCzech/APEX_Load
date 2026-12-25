package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A run the controller executes itself ends through a status write alone, which
// leaves its monitors collecting. Its archive must wait for them only until
// their deadline, and then be written. They have their whole time from when the
// run is first found over, however long ago it ended.
func TestArchiveOfARunEndedByItsStatusAloneGetsWritten(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sinceEnd time.Duration
		// sinceFound is how long ago the run was found over, 0 for by its archive.
		sinceFound time.Duration
		wantErr    error
		wantState  string
	}{
		{"within the deadline", time.Minute, 0, errMonitoringPending, "reconciling"},
		{"its archives took long to collect", 6 * time.Minute, 0, errMonitoringPending, "reconciling"},
		{"past the deadline", 7 * time.Minute, 6 * time.Minute, nil, "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APEXLOAD_ARCHIVE_BACKEND", "filesystem")
			t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
			s, store, job, _ := apiPrometheusFixture(t)
			end := time.Now().UTC().Add(-tc.sinceEnd).Truncate(time.Millisecond)
			result, err := s.store.(interface {
				UpdateTestStatusIfActive(string, string, *time.Time, string) (storage.TestStatusTransitionResult, error)
			}).UpdateTestStatusIfActive(job.RunID, "COMPLETE", &end, "")
			if err != nil || result != storage.TestStatusTransitionUpdated {
				t.Fatal(result, err)
			}
			if before, err := store.GetRunMonitorJob(job.ProjectID, job.ID); err != nil || before.State != "collecting" {
				t.Fatalf("a status write alone left the monitor %+v, %v; want it collecting", before, err)
			}
			if tc.sinceFound > 0 {
				if err := store.CloseExpiredProviderMonitors(job.ProjectID, job.RunID, time.Now().UTC().Add(-tc.sinceFound)); err != nil {
					t.Fatal(err)
				}
			}

			root := filepath.Join(resolveArchiveRoot(), job.RunID)
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			archive := &storage.RunArchiveRecord{TestID: job.RunID, ArchivePath: root, ManifestPath: filepath.Join(root, runArchiveManifestFileName)}
			manifest := &RunArchiveManifest{TestID: job.RunID, CreatedAt: job.StartedAt, CompletedAt: end, Provenance: RunArchiveProvenance{StartedAt: &job.StartedAt}}
			budget, err := newArchiveAdjunctBudgetForRecord(context.Background(), archive)
			if err != nil {
				t.Fatal(err)
			}
			defer budget.close()
			if err := s.runner.persistRunMonitorArchive(job.ProjectID, job.RunID, archive, manifest, budget); !errors.Is(err, tc.wantErr) {
				t.Fatalf("archiving = %v; want %v", err, tc.wantErr)
			}
			after, err := store.GetRunMonitorJob(job.ProjectID, job.ID)
			if err != nil || after.State != tc.wantState || after.LoadEndedAt == nil || !after.LoadEndedAt.Equal(end) {
				t.Fatalf("monitor after archiving = %+v, %v; want %s, ended at %s", after, err, tc.wantState, end)
			}
			if tc.wantErr == nil && manifest.MonitoringStatus != "incomplete" {
				t.Fatalf("the archive calls its monitoring %q", manifest.MonitoringStatus)
			}
		})
	}
}

// A run that leaves no archive has nothing else to end its monitors, which would
// go on asking its sources.
func TestMonitorsOfAnEndedRunWithoutAnArchiveStopCollecting(t *testing.T) {
	s, store, job, _ := apiPrometheusFixture(t)
	state := func() *storage.RunMonitorJob {
		t.Helper()
		s.endMonitorsOfEndedRuns()
		got, err := store.GetRunMonitorJob(job.ProjectID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := state(); got.State != "collecting" {
		t.Fatalf("a run that goes on has its monitor %s", got.State)
	}
	end := time.Now().UTC().Add(-8 * time.Minute).Truncate(time.Millisecond)
	if _, err := s.store.(interface {
		UpdateTestStatusIfActive(string, string, *time.Time, string) (storage.TestStatusTransitionResult, error)
	}).UpdateTestStatusIfActive(job.RunID, "FAILED", &end, "disk full"); err != nil {
		t.Fatal(err)
	}
	if got := state(); got.State != "reconciling" || !got.LoadEndedAt.Equal(end) || time.Until(got.ExpiresAt) < 4*time.Minute {
		t.Fatalf("monitor of an ended run: %+v", got)
	}
}
