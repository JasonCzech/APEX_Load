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
// their deadline, and then be written.
func TestArchiveOfARunEndedByItsStatusAloneGetsWritten(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sinceEnd  time.Duration
		wantErr   error
		wantState string
	}{
		{"within the deadline", time.Minute, errMonitoringPending, "reconciling"},
		{"past the deadline", 6 * time.Minute, nil, "incomplete"},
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
