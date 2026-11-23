package api

import (
	"errors"
	"net/http"

	"github.com/jasonczech/apexload/pkg/storage"
)

// scenarioDeletedWhileSaving is the 409 a write gets when a scenario it
// names was deleted while it waited for that scenario
// (storage.ErrScenarioDeletedConcurrently: the scripts-only run's auto
// scenario, removed with its last run).
const scenarioDeletedWhileSaving = "the scenario was deleted while saving; reload and retry"

// scenarioDeletedCode is that 409's body code, so a client can tell it from
// a revision conflict (the dashboard keeps the draft it was saving).
const scenarioDeletedCode = "scenario_deleted"

// writeScenarioDeletedConflict writes that 409 and reports true when err is
// storage.ErrScenarioDeletedConcurrently.
func writeScenarioDeletedConflict(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, storage.ErrScenarioDeletedConcurrently) {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]string{"error": scenarioDeletedWhileSaving, "code": scenarioDeletedCode})
	return true
}
