package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Storage's timeslot refusals reach the client as named 400s and 409s, not
// a generic error.
func TestWriteTimeslotRefusalNamesStorageRefusals(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("%w: timeslot %q", storage.ErrScheduleTimeslotInvalid, "s"), http.StatusBadRequest, timeslotInvalidCode},
		{fmt.Errorf("%w: timeslot %q", storage.ErrExecutionPlanTimeslotInvalid, "s"), http.StatusBadRequest, timeslotInvalidCode},
		{fmt.Errorf("%w: r", storage.ErrCapacityReservationProjectChanged), http.StatusConflict, capacityReservationProjectChangedCode},
	}
	for _, c := range cases {
		recorder := httptest.NewRecorder()
		if !writeTimeslotRefusal(recorder, c.err) {
			t.Fatalf("%v: not written", c.err)
		}
		var body map[string]string
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		if recorder.Code != c.status || body["code"] != c.code {
			t.Errorf("%v: %d %v, want %d %s", c.err, recorder.Code, body, c.status, c.code)
		}
	}
	if writeTimeslotRefusal(httptest.NewRecorder(), errors.New("other")) {
		t.Fatal("an unrelated error was answered")
	}
}
