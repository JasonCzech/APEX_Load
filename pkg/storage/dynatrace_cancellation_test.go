package storage

import (
	"fmt"
	"github.com/jasonczech/apexload/pkg/analysis"
	"slices"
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
	expired := pastDrain(t, s, source.ProjectID, job.ID)
	if err := s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", expired); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PollDynatraceCancellationJobs(expired, 2)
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
	if pending, err := s.PollDynatraceCancellationJobs(expired, 2); err != nil || len(pending) != 0 {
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

// A request whose window reaches past the load's end is given up when the run
// ends, and cancelled once the monitor has ended too.
func TestDynatraceRequestGivenUpAtTheRunsEndIsCancelled(t *testing.T) {
	s, source, start := dynatraceMonitorFixture(t)
	jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	until := start.Add(2 * time.Minute)
	const cursor = "private-given-up-cursor"
	acceptDynatraceFixture(t, s, source, 0, ProviderMonitorBatch{QueryFromUTC: start, QueryUntilUTC: until, Progress: &analysis.ProviderQueryProgress{NextQuery: 0, TotalQueries: 1, Cursor: cursor}}, until)
	run, _ := s.GetTest("monitor-run")
	end := until.Add(-time.Minute)
	run.Status, run.EndTime = "COMPLETE", &end
	if _, err := s.SaveTestWithRunMonitors(run, "", "", true); err != nil {
		t.Fatal(err)
	}
	job, err := s.GetRunMonitorJob(source.ProjectID, jobs[0].ID)
	if err != nil || job.State != "reconciling" || job.ProviderCursor != "" || job.AbandonedCursor != cursor {
		t.Fatalf("%+v %v", job, err)
	}
	expired := pastDrain(t, s, source.ProjectID, job.ID)
	if err := s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", expired); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.PollDynatraceCancellationJobs(expired, 2); err != nil || len(pending) != 1 || pending[0].AbandonedCursor != cursor {
		t.Fatalf("%+v %v", pending, err)
	}
	if ok, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, job.ID, cursor, "", "", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if pending, err := s.PollDynatraceCancellationJobs(expired, 2); err != nil || len(pending) != 0 {
		t.Fatalf("%+v %v", pending, err)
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
		if ended, err := s.ListEndedRunsCollecting(EndedRun{}, 10); err != nil || !slices.Contains(ended, EndedRun{source.ProjectID, run}) {
			t.Fatalf("%s: ended runs whose monitors collect: %v, %v", run, ended, err)
		}
		if later, err := s.ListEndedRunsCollecting(EndedRun{source.ProjectID, run}, 10); err != nil || slices.Contains(later, EndedRun{source.ProjectID, run}) {
			t.Fatalf("%s: ended runs after it: %v, %v", run, later, err)
		}
		if before, err := s.ListEndedRunsCollecting(EndedRun{source.ProjectID, "status-onl"}, 1); err != nil || !slices.Equal(before, []EndedRun{{source.ProjectID, run}}) {
			t.Fatalf("%s: ended runs after one before it: %v, %v", run, before, err)
		}
		// The sources have their whole time from when the run was found over, and a
		// second look must not move that, or the deadline would never come.
		for _, now := range []time.Time{found, found.Add(time.Minute)} {
			job := closeAt(now)
			if job.State != "reconciling" || job.LoadEndedAt == nil || !job.LoadEndedAt.Equal(want) || !job.ExpiresAt.Equal(found.Add(5*time.Minute)) {
				t.Fatalf("%s: ended run's monitor: %+v", run, job)
			}
		}
		if job := closeAt(found.Add(6 * time.Minute)); job.State != "incomplete" {
			t.Fatalf("%s: past its deadline the monitor is %s", run, job.State)
		}
	}
}

// A run may be found over long after it ended: its archives are collected first,
// or the controller that ended it is gone. Its sources can still answer then.
func TestARunFoundOverLateStillReconcilesItsMonitors(t *testing.T) {
	s, source, start := dynatraceMonitorFixture(t)
	jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	end := start.Add(time.Minute)
	if ended, err := s.ListEndedRunsCollecting(EndedRun{}, 10); err != nil || len(ended) != 0 {
		t.Fatalf("a run that goes on is called over: %v, %v", ended, err)
	}
	if _, err := s.UpdateTestStatusIfActive("monitor-run", "FAILED", &end, "no archive"); err != nil {
		t.Fatal(err)
	}
	if ended, err := s.ListEndedRunsCollecting(EndedRun{}, 10); err != nil || len(ended) != 1 || ended[0] != (EndedRun{source.ProjectID, "monitor-run"}) {
		t.Fatalf("ended runs whose monitors collect: %v, %v", ended, err)
	}
	found := end.Add(8 * time.Minute)
	if err := s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", found); err != nil {
		t.Fatal(err)
	}
	job, err := s.GetRunMonitorJob(source.ProjectID, jobs[0].ID)
	if err != nil || job.State != "reconciling" || !job.LoadEndedAt.Equal(end) || !job.ExpiresAt.Equal(found.Add(5*time.Minute)) || !job.DrainDeadline.Equal(job.ExpiresAt) {
		t.Fatalf("monitor of a run found over late: %+v, %v", job, err)
	}
	if ended, err := s.ListEndedRunsCollecting(EndedRun{}, 10); err != nil || len(ended) != 0 {
		t.Fatalf("a run already put right is listed again: %v, %v", ended, err)
	}
	// Its pass is accepted.
	acceptDynatraceFixture(t, s, source, 0, ProviderMonitorBatch{Points: []analysis.MetricPoint{dynatracePoint(source, start, 1)}, QueryFromUTC: start, QueryUntilUTC: end,
		Progress: &analysis.ProviderQueryProgress{NextQuery: 0, TotalQueries: 1, Cursor: "reading"}}, found.Add(time.Second))
}

// A run may be saved as over long after its end: its sources have their whole time
// from then.
func TestARunSavedAsOverLateStillReconcilesItsMonitors(t *testing.T) {
	s, source, start := dynatraceMonitorFixture(t)
	jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.GetTest("monitor-run")
	if err != nil {
		t.Fatal(err)
	}
	end := start.Add(time.Minute)
	run.Status, run.EndTime = "COMPLETE", &end
	before := time.Now().UTC()
	if before.Sub(end) < 5*time.Minute {
		t.Fatalf("the run ended only %s ago", before.Sub(end))
	}
	if _, err := s.SaveTestWithRunMonitors(run, "", "", true); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	job, err := s.GetRunMonitorJob(source.ProjectID, jobs[0].ID)
	if err != nil || job.State != "reconciling" || !job.LoadEndedAt.Equal(end) || job.ExpiresAt.Before(before.Add(5*time.Minute)) || job.ExpiresAt.After(time.Now().UTC().Add(5*time.Minute)) {
		t.Fatalf("monitor of a run saved late: %+v, %v", job, err)
	}
}

// pastDrain is a time just past when a run's monitor must have been reconciled.
func pastDrain(t *testing.T, s *SQLiteStore, project, job string) time.Time {
	t.Helper()
	j, err := s.GetRunMonitorJob(project, job)
	if err != nil || j == nil || j.DrainDeadline == nil {
		t.Fatalf("monitor %s has no deadline: %+v, %v", job, j, err)
	}
	return j.DrainDeadline.Add(time.Second)
}

// A query window opened after the load ended, while the run still counted as
// running, is given up: none of its batches would be accepted.
func TestAWindowPastTheLoadEndDoesNotHoldUpReconciliation(t *testing.T) {
	for _, past := range []bool{true, false} {
		s, source, start := dynatraceMonitorFixture(t)
		jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		end := start.Add(2 * time.Minute)
		until := end.Add(-20 * time.Second)
		if past {
			until = end.Add(20 * time.Second)
		}
		acceptDynatraceFixture(t, s, source, 0, ProviderMonitorBatch{Points: []analysis.MetricPoint{dynatracePoint(source, start, 1)}, QueryFromUTC: start, QueryUntilUTC: until,
			Progress: &analysis.ProviderQueryProgress{NextQuery: 1, TotalQueries: 2, Cursor: "of-the-window"}}, until)
		if _, err := s.UpdateTestStatusIfActive("monitor-run", "COMPLETE", &end, ""); err != nil {
			t.Fatal(err)
		}
		found := end.Add(time.Minute)
		if err := s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", found); err != nil {
			t.Fatal(err)
		}
		job, err := s.GetRunMonitorJob(source.ProjectID, jobs[0].ID)
		if err != nil || job.State != "reconciling" {
			t.Fatal(job, err)
		}
		next := ProviderMonitorBatch{QueryFromUTC: start, QueryUntilUTC: until, Progress: &analysis.ProviderQueryProgress{NextQuery: 1, TotalQueries: 2, Cursor: "again"}}
		if past {
			if !job.QueryUntilUTC.IsZero() || job.QueryOffset != 0 || job.ProviderCursor != "" {
				t.Fatalf("the window past the load's end stays: %+v", job)
			}
			next.QueryUntilUTC, next.Progress.NextQuery = end, 0
		} else if !job.QueryUntilUTC.Equal(until) || job.QueryOffset != 1 || job.ProviderCursor != "of-the-window" {
			t.Fatalf("the window within the load was given up: %+v", job)
		}
		acceptDynatraceFixture(t, s, source, 1, next, found.Add(time.Second))
	}
}
