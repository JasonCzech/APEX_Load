package api

import "net/http"

// goalCalibrationProbeMaxBodyBytes bounds the small JSON probe request.
const goalCalibrationProbeMaxBodyBytes = 16 << 10

// calibrateGoalScriptHandler is set in init: the probe prepares the script
// the way the debugger does, and that path reaches the route catalogs' own
// authorization, so naming it in the catalog below would be an
// initialization cycle.
var calibrateGoalScriptHandler func(*Server, http.ResponseWriter, *http.Request)

func init() {
	calibrateGoalScriptHandler = (*Server).runGoalCalibrationProbe
}

// handleCalibrateGoalScript serves POST /api/v1/scripts/{id}/calibrate-goal.
// It reaches the probe through calibrateGoalScriptHandler (see above), so the
// catalog can bind the method itself and keep its handler identity checkable.
func (s *Server) handleCalibrateGoalScript(w http.ResponseWriter, r *http.Request) {
	calibrateGoalScriptHandler(s, w, r)
}

// goalCalibrationAPIRouteCatalog probes a stored script from the goal
// worksheet. Editors of the script's project may run it: it sends real,
// rate-capped traffic to the script's targets, like the script debugger.
var goalCalibrationAPIRouteCatalog = apiRouteCatalog{Domain: "goal-calibration", Routes: []apiRouteSpec{
	newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/scripts/{id}/calibrate-goal", "handleCalibrateGoalScript", withServiceAccountScope(editorProjectAccessWithBodyLimit(resolveScriptProjectID, goalCalibrationProbeMaxBodyBytes), "scripts:write"), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleCalibrateGoalScript)
	}),
}}
