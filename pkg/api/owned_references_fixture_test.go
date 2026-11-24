package api

import (
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// saveBoundReservationFixture saves a reservation that a fixture binds to a
// run before the run is saved. Since WP4.5 bound_test_id references tests, so
// a placeholder run row is stored first when the run does not exist yet; the
// fixture's own SaveTest replaces it.
func saveBoundReservationFixture(store storage.Store, reservation *storage.CapacityReservation) error {
	if reservation.BoundTestID != nil && strings.TrimSpace(*reservation.BoundTestID) != "" {
		testID := strings.TrimSpace(*reservation.BoundTestID)
		if existing, err := store.GetTest(testID); err != nil || existing == nil {
			status := "QUEUED"
			if reservation.BoundTestStatus != nil && strings.TrimSpace(*reservation.BoundTestStatus) != "" {
				status = *reservation.BoundTestStatus
			}
			if err := store.SaveTest(&storage.TestRecord{ID: testID, Name: testID, Status: status, ProjectID: reservation.ProjectID, StartTime: time.Now().UTC()}); err != nil {
				return err
			}
		}
	}
	return store.SaveCapacityReservation(reservation)
}
