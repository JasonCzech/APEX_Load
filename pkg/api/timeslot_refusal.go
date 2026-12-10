package api

import (
	"errors"
	"net/http"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	timeslotInvalidCode                   = "timeslot_invalid"
	capacityReservationProjectChangedCode = "capacity_reservation_project_changed"
)

// writeTimeslotRefusal answers storage's timeslot refusals by name: a
// schedule's or execution plan's timeslot that is not a reservation of its
// project (checked again in storage, so a reservation changed after the
// handler's own check is refused there) is a 400, and a reservation save
// naming another project's reservation is a 409. It reports whether it wrote
// the response.
func writeTimeslotRefusal(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, storage.ErrScheduleTimeslotInvalid), errors.Is(err, storage.ErrExecutionPlanTimeslotInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the timeslot is not a capacity reservation of this project", "code": timeslotInvalidCode})
		return true
	case errors.Is(err, storage.ErrCapacityReservationProjectChanged):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the capacity reservation belongs to another project", "code": capacityReservationProjectChangedCode})
		return true
	}
	return false
}
