package api

import (
	"errors"
	"net/http"
)

// Scenario-level data bindings are retired: a script links its own data (a
// data pool or a live table), and execution plan entries and runs carry their
// own bindings. A scenario stores no bindings and refuses requests that send
// some.
const (
	scenarioDataBindingsRetiredCode = "scenario_data_bindings_retired"

	// scenarioDataBindingsRetiredMessage answers scenario writes.
	scenarioDataBindingsRetiredMessage = "scenario data bindings are retired: link the data in the script instead (script editor, Data tab: link a data pool or a live table). To supply a data name for one run, send data_pools on an execution plan entry or on POST /api/v1/tests"

	// scenarioEffectiveInputsBindingsRetiredMessage answers effective-inputs previews.
	scenarioEffectiveInputsBindingsRetiredMessage = "scenario-level data_pools are retired on this preview: put bindings under plan_entry.data_pools or run.data_pools, or link the data in the script"
)

// errScenarioDataBindingsRetired is returned by the scenario save path when a
// request still carries bindings.
var errScenarioDataBindingsRetired = errors.New(scenarioDataBindingsRetiredMessage)

func writeScenarioDataBindingsRetired(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message, "code": scenarioDataBindingsRetiredCode})
}
