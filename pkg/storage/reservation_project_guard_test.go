package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openReservationGuardStore(t *testing.T) (*SQLiteStore, time.Time) {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "reservation-guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	for _, id := range []string{"guard-a", "guard-b"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "guard-slot", ProjectID: "guard-a", StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return store, now
}

// SaveCapacityReservation's upsert never moves a reservation to another
// project.
func TestSaveCapacityReservationCannotMoveToAnotherProject(t *testing.T) {
	store, now := openReservationGuardStore(t)
	err := store.SaveCapacityReservation(&CapacityReservation{ID: "guard-slot", ProjectID: "guard-b", StartAt: now.Add(time.Hour), EndAt: now.Add(3 * time.Hour)})
	if !errors.Is(err, ErrCapacityReservationProjectChanged) {
		t.Fatalf("save under another project = %v, want ErrCapacityReservationProjectChanged", err)
	}
	stored, err := store.GetCapacityReservation("guard-slot")
	if err != nil || stored.ProjectID != "guard-a" {
		t.Fatalf("stored reservation = %+v, %v", stored, err)
	}
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "guard-slot", ProjectID: "guard-a", StartAt: now.Add(time.Hour), EndAt: now.Add(3 * time.Hour)}); err != nil {
		t.Fatalf("save under its own project = %v", err)
	}
}

// Execution-plan timeslots are project-checked in storage, as schedules'
// are: the plan's own timeslot must be a reservation of the plan's project,
// and an entry's must not be another project's.
func TestSaveExecutionPlanRefusesAnotherProjectsTimeslot(t *testing.T) {
	store, now := openReservationGuardStore(t)
	slot := "guard-slot"
	missing := "guard-missing"
	cases := []struct {
		name string
		plan *ExecutionPlan
		want error
	}{
		{"foreign plan timeslot", &ExecutionPlan{ID: "plan-1", ProjectID: "guard-b", Name: "p", TimeslotID: &slot, CreatedAt: now, UpdatedAt: now}, ErrExecutionPlanTimeslotInvalid},
		{"missing plan timeslot", &ExecutionPlan{ID: "plan-2", ProjectID: "guard-a", Name: "p", TimeslotID: &missing, CreatedAt: now, UpdatedAt: now}, ErrReferenceConflict},
		{"foreign entry timeslot", &ExecutionPlan{ID: "plan-3", ProjectID: "guard-b", Name: "p", Entries: []ExecutionPlanEntry{{ScenarioID: "sc", TimeslotID: &slot}}, CreatedAt: now, UpdatedAt: now}, ErrExecutionPlanTimeslotInvalid},
		{"missing entry timeslot", &ExecutionPlan{ID: "plan-4", ProjectID: "guard-a", Name: "p", Entries: []ExecutionPlanEntry{{ScenarioID: "sc", TimeslotID: &missing}}, CreatedAt: now, UpdatedAt: now}, nil},
		{"own timeslot", &ExecutionPlan{ID: "plan-5", ProjectID: "guard-a", Name: "p", TimeslotID: &slot, CreatedAt: now, UpdatedAt: now}, nil},
	}
	for _, c := range cases {
		err := store.SaveExecutionPlan(c.plan)
		if c.want == nil && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	created, err := store.CreateExecutionPlanIfAbsent(&ExecutionPlan{ID: "plan-6", ProjectID: "guard-b", Name: "p", TimeslotID: &slot, CreatedAt: now, UpdatedAt: now})
	if created || !errors.Is(err, ErrExecutionPlanTimeslotInvalid) {
		t.Errorf("create with a foreign timeslot = %v, %v", created, err)
	}
}
