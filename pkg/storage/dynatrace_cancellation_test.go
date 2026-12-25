package storage

import (
	"fmt"
	"github.com/jasonczech/apexload/pkg/analysis"
	"testing"
	"time"
)

func TestDynatracePendingWindowAndFencedCancellationSurviveTerminality(t *testing.T) {
	s, source, start := dynatraceMonitorFixture(t)
	jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	until := start.Add(2 * time.Minute)
	batch := ProviderMonitorBatch{Points: []analysis.MetricPoint{dynatracePoint(source, start, 1)}, QueryFromUTC: start, QueryUntilUTC: until, Progress: &analysis.ProviderQueryProgress{NextQuery: 0, TotalQueries: 1, Cursor: "private-pending-cursor"}}
	acceptDynatraceFixture(t, s, source, 0, batch, until)
	run, _ := s.GetTest("monitor-run")
	end := until.Add(time.Minute)
	run.Status = "COMPLETE"
	run.EndTime = &end
	if _, err := s.SaveTestWithRunMonitors(run, "", "", true); err != nil {
		t.Fatal(err)
	}
	job, err := s.GetRunMonitorJob(source.ProjectID, jobs[0].ID)
	if err != nil || job.ProviderCursor != batch.Progress.Cursor || !job.QueryUntilUTC.Equal(until) || job.State != "reconciling" {
		t.Fatal(job, err)
	}
	if pending, err := s.PollDynatraceCancellationJobs(end, 2); err != nil || len(pending) != 0 {
		t.Fatal("active reconciliation was cancelled", pending, err)
	}
	if err := s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", end.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PollDynatraceCancellationJobs(end.Add(6*time.Minute), 2)
	if err != nil || len(pending) != 1 || pending[0].ProviderCursor != batch.Progress.Cursor {
		t.Fatal(pending, err)
	}
	now := time.Now().UTC()
	const lease = "dynatrace-cancellation-owner"
	ok, old, err := s.TryAcquireSchedulerLeaseTerm(lease, "old", now, time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.ReleaseSchedulerLease(lease, "old"); err != nil {
		t.Fatal(err)
	}
	ok, current, err := s.TryAcquireSchedulerLeaseTerm(lease, "new", now, time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, job.ID, batch.Progress.Cursor, lease, "old", old.Generation); err == nil {
		t.Fatal("stale owner cleared cleanup cursor")
	}
	if ok, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, job.ID, "different-cursor", lease, "new", current.Generation); err != nil || ok {
		t.Fatal("stale cursor CAS cleared current token", ok, err)
	}
	if ok, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, job.ID, batch.Progress.Cursor, lease, "new", current.Generation); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if pending, err := s.PollDynatraceCancellationJobs(end.Add(6*time.Minute), 2); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	heads, err := s.ListProviderObservationHeads(source.ProjectID, "monitor-run", source.ID, "point", "", 10)
	if err != nil || len(heads) != 1 {
		t.Fatal("cleanup altered canonical evidence", heads, err)
	}
}

func TestDynatraceSingleControllerCancellationClearsOnlyTerminalCursor(t *testing.T) {
	s, source, start := dynatraceMonitorFixture(t)
	jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	until := start.Add(time.Minute)
	const cursor = "private-single-controller-cursor"
	batch := ProviderMonitorBatch{QueryFromUTC: start, QueryUntilUTC: until, Progress: &analysis.ProviderQueryProgress{NextQuery: 0, TotalQueries: 1, Cursor: cursor}}
	acceptDynatraceFixture(t, s, source, 0, batch, until)
	if ok, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, jobs[0].ID, cursor, "", "", 0); err != nil || ok {
		t.Fatal("active collection cursor was cleared", ok, err)
	}
	if err := s.StopRunMonitors(source.ProjectID, "monitor-run", until); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, jobs[0].ID, "different-cursor", "", "", 0); err != nil || ok {
		t.Fatal("single-controller cleanup bypassed cursor CAS", ok, err)
	}
	if ok, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, jobs[0].ID, cursor, "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	job, err := s.GetRunMonitorJob(source.ProjectID, jobs[0].ID)
	if err != nil || job.ProviderCursor != "" || job.State != "stopped" {
		t.Fatal(job, err)
	}
}

func TestARunEndedByItsStatusAloneReconcilesItsMonitors(t *testing.T) {
	s, source, start := dynatraceMonitorFixture(t)
	checkRunEndedByItsStatusAlone(t, s, source, start)
}

// A run the controller executes itself ends through a status write, not a save.
func checkRunEndedByItsStatusAlone(t *testing.T, s *SQLiteStore, source MonitorSource, start time.Time) {
	t.Helper()
	for _, withEnd := range []bool{true, false} {
		run := fmt.Sprintf("status-only-%t", withEnd)
		if err := s.SaveTest(&TestRecord{ID: run, ProjectID: source.ProjectID, Name: run, Status: "RUNNING", StartTime: start, StartedAt: &start,
			MonitorBindings: &MonitorBindings{Sources: []MonitorBinding{{SourceID: source.ID}}}}); err != nil {
			t.Fatal(run, err)
		}
		jobs, err := s.StartRunMonitors(source.ProjectID, run, "", start, start.Add(time.Hour))
		if err != nil || len(jobs) != 1 {
			t.Fatal(run, jobs, err)
		}
		closeAt := func(now time.Time) *RunMonitorJob {
			t.Helper()
			if err := s.CloseExpiredProviderMonitors(source.ProjectID, run, now); err != nil {
				t.Fatal(run, err)
			}
			job, err := s.GetRunMonitorJob(source.ProjectID, jobs[0].ID)
			if err != nil {
				t.Fatal(run, err)
			}
			return job
		}
		end := start.Add(time.Minute)
		if job := closeAt(end); job.State != "collecting" {
			t.Fatalf("%s: a run that goes on has its monitors %s", run, job.State)
		}
		// Without an end of its own, the run's load ended when it was first found over.
		ended, found := &end, end.Add(time.Second)
		want := end
		if !withEnd {
			ended, want = nil, found
		}
		if result, err := s.UpdateTestStatusIfActive(run, "COMPLETE", ended, ""); err != nil || result != TestStatusTransitionUpdated {
			t.Fatal(run, result, err)
		}
		// The second look must not move the end, or the deadline would never come.
		for _, now := range []time.Time{found, found.Add(time.Minute)} {
			job := closeAt(now)
			if job.State != "reconciling" || job.LoadEndedAt == nil || !job.LoadEndedAt.Equal(want) || !job.ExpiresAt.Equal(want.Add(5*time.Minute)) {
				t.Fatalf("%s: ended run's monitor: %+v", run, job)
			}
		}
		if job := closeAt(want.Add(6 * time.Minute)); job.State != "incomplete" {
			t.Fatalf("%s: past its deadline the monitor is %s", run, job.State)
		}
	}
}
