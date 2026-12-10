//go:build postgres_integration

package storage

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A run that fails or is aborted before launch reconciles its queued schedule
// occurrence (reconcileQueuedScenarioScheduleOccurrenceForTest). The deferred
// revision triggers take the singletons at commit in the order the
// transaction queued their events. These paths write the parent
// scenario_schedules row (scheduler content, then admission, by trigger name)
// before the occurrence (admission only), and nothing admission-only before
// either, so they take scheduler_content_revision before
// start_admission_revision, as a schedule edit or a run start does, with no
// explicit lock. If a change made them queue an admission-only event first,
// this test deadlocks.
//
// Each case holds scheduler_content_revision as a committing schedule edit
// does, lets the failure path reach its commit, then takes
// start_admission_revision. Neither side may be refused (40P01).
func TestPostgresFailedOccurrenceReconcileLocksRevisionSingletonsInOrder(t *testing.T) {
	cases := []struct {
		name  string
		write func(s *SQLiteStore, run string) error
	}{
		{"UpdateTestStatus FAILED", func(s *SQLiteStore, run string) error {
			end := time.Now().UTC()
			return s.UpdateTestStatus(run, "FAILED", &end, "provider down")
		}},
		{"UpdateTestStatusIfActive FAILED", func(s *SQLiteStore, run string) error {
			end := time.Now().UTC()
			_, err := s.UpdateTestStatusIfActive(run, "FAILED", &end, "provider down")
			return err
		}},
		{"SaveTest prelaunch abort", func(s *SQLiteStore, run string) error {
			stored, err := s.GetTest(run)
			if err != nil {
				return err
			}
			end := time.Now().UTC()
			stored.Status, stored.EndTime, stored.Error = "ABORTED", &end, "stopped"
			return s.SaveTest(stored)
		}},
	}
	for i, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			store := openRaceStore(t, fmt.Sprintf("race_occsing%d", i))
			s := store.SQLiteStore
			now := time.Now().UTC().Truncate(time.Microsecond)
			suffix := fmt.Sprintf("occsing-%d", i)
			scenarioID, scheduleID, runID := "sc-"+suffix, "sch-"+suffix, "run-"+suffix
			if err := s.SaveScenario(&Scenario{ID: scenarioID, Name: "occ", Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveTest(&TestRecord{ID: runID, Name: "occ", Status: "QUEUED", ScenarioID: scenarioID, ProjectID: DefaultProjectID,
				Duration: int64(time.Minute), StartTime: now, Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
			next := now.Add(5 * time.Minute)
			if err := s.SaveScenarioSchedule(&ScenarioSchedule{ID: scheduleID, ScenarioID: scenarioID, ProjectID: DefaultProjectID, Revision: 1,
				Name: "occ", CronExpr: "*/5 * * * *", Timezone: "UTC", Enabled: true, LastRunTestID: runID, NextRunAt: &next,
				CreatedAt: now.Add(-time.Hour), UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveScenarioScheduleOccurrence(&ScenarioScheduleOccurrence{ID: "occ-" + suffix, ScheduleID: scheduleID, ScenarioID: scenarioID,
				ProjectID: DefaultProjectID, ScheduleRevision: 1, PlannedAt: now, Status: "queued", ReasonCode: "start_retrying",
				TestID: runID, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			holder, err := s.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback() }()
			// A schedule edit or run start at commit: scheduler first.
			var revision int64
			if err := holder.QueryRow(`SELECT revision FROM scheduler_content_revision WHERE id = 1 FOR UPDATE`).Scan(&revision); err != nil {
				t.Fatal(err)
			}
			written := make(chan error, 1)
			go func() { written <- c.write(s, runID) }()
			waitForLockWaiters(t, store, 1)
			// ... then admission.
			holderErr := holder.QueryRow(`SELECT revision FROM start_admission_revision WHERE id = 1 FOR UPDATE`).Scan(&revision)
			_ = holder.Rollback()
			var writeErr error
			select {
			case writeErr = <-written:
			case <-time.After(20 * time.Second):
				t.Fatal("the failure path did not finish")
			}
			if holderErr != nil || writeErr != nil {
				t.Fatalf("schedule-edit side = %v\nfailure path = %v\nwant neither refused (admission taken before scheduler)", holderErr, writeErr)
			}
			occurrence, err := s.GetScenarioScheduleOccurrence("occ-" + suffix)
			if err != nil || !strings.EqualFold(occurrence.Status, "failed") {
				t.Fatalf("occurrence after the failure path = %+v, %v", occurrence, err)
			}
			schedule, err := s.GetScenarioSchedule(scheduleID)
			if err != nil || schedule.LastError == "" {
				t.Fatalf("the parent schedule was not written (the case would not exercise both singletons): %+v, %v", schedule, err)
			}
		})
	}
}
