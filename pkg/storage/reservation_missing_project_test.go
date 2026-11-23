package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// On SQLite, as on PostgreSQL, a reservation naming a project that does not
// exist (deleted between the handler's check and the write) is refused, on
// create and on both edit paths; the default project is accepted.
func TestSQLiteReservationForMissingProjectIsRefused(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "reservations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC().Truncate(time.Second)
	err = store.SaveCapacityReservation(&CapacityReservation{ID: "ghost", ProjectID: "ghost-project", StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), CreatedAt: now, UpdatedAt: now})
	if !errors.Is(err, ErrCapacityReservationProjectNotFound) {
		t.Fatalf("create for a missing project: err = %v, want ErrCapacityReservationProjectNotFound", err)
	}
	if got, _ := store.GetCapacityReservation("ghost"); got != nil {
		t.Fatal("a reservation was stored for a missing project")
	}

	if err := store.SaveProject(&Project{ID: "doomed", Name: "doomed", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "slot", ProjectID: "doomed", StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), ApprovalState: "approved", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetCapacityReservation("slot")
	if err != nil {
		t.Fatal(err)
	}
	// The project goes, the loaded reservation is edited anyway.
	if _, err := store.db.Exec(`DELETE FROM projects WHERE id = 'doomed'`); err != nil {
		t.Fatal(err)
	}
	for _, resetApproval := range []bool{false, true} {
		edit := *current
		edit.EndAt = edit.EndAt.Add(time.Minute)
		if err := store.UpdateCapacityReservationDetails(&edit, resetApproval); !errors.Is(err, ErrCapacityReservationProjectNotFound) {
			t.Fatalf("edit (reset approval %v) for a missing project: err = %v, want ErrCapacityReservationProjectNotFound", resetApproval, err)
		}
	}

	if err := store.SaveCapacityReservation(&CapacityReservation{ID: "default", ProjectID: "", StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create on the default project: %v", err)
	}
}
