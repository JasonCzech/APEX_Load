package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jasonczech/apexload/pkg/storage"
)

func resolveEffectiveInputsProjectID(r *http.Request, store storage.Store) (string, int, string) {
	var req EffectiveInputsRequest
	if err := decodeRequestBody(r, &req); err != nil {
		return "", http.StatusBadRequest, "invalid request body: " + err.Error()
	}

	resolvedProjectID := ""
	if rawProjectID := strings.TrimSpace(req.ProjectID); rawProjectID != "" {
		resolvedProjectID = normalizeProjectID(rawProjectID)
	}

	if scenarioID := strings.TrimSpace(req.ScenarioID); scenarioID != "" {
		scenarioReq := r.Clone(r.Context())
		scenarioReq.SetPathValue("id", scenarioID)
		scenarioProjectID, status, msg := resolveScenarioProjectID(scenarioReq, store)
		if status != 0 {
			// When caller already scoped the request to a project, authorize against
			// that project first before the handler rejects missing/foreign scenarios.
			if resolvedProjectID != "" && status == http.StatusNotFound {
				return resolvedProjectID, 0, ""
			}
			return "", status, msg
		}
		if resolvedProjectID == "" {
			resolvedProjectID = scenarioProjectID
		} else if normalizeProjectID(scenarioProjectID) != resolvedProjectID {
			// Preserve project isolation: let RBAC authorize resolvedProjectID and let the
			// handler return 404 rather than leaking whether scenarioID exists elsewhere.
			return resolvedProjectID, 0, ""
		}
	}

	explicitAnchor := strings.TrimSpace(req.ProjectID) != "" || strings.TrimSpace(req.ScenarioID) != ""
	hasMissingScript := false
	for _, grp := range req.Groups {
		scriptID := strings.TrimSpace(grp.ScriptID)
		if scriptID == "" {
			continue
		}
		if store == nil {
			return "", http.StatusServiceUnavailable, "script storage is not configured"
		}
		script, err := getPublishedImportScriptByIDOrRefKey(store, scriptID)
		if err != nil || script == nil {
			if !explicitAnchor {
				return "", http.StatusNotFound, "script not found"
			}
			hasMissingScript = true
			continue
		}
		candidate := normalizeProjectID(script.ProjectID)
		if resolvedProjectID == "" {
			resolvedProjectID = candidate
			continue
		}
		if candidate != resolvedProjectID {
			// A script of another project is answered exactly as a missing
			// one (with a project, the handler reports the group's script
			// unavailable), so a viewer cannot learn which script ids or ref
			// keys exist in another project.
			if !explicitAnchor {
				return "", http.StatusNotFound, "script not found"
			}
			hasMissingScript = true
			continue
		}
	}

	if resolvedProjectID == "" {
		if hasMissingScript {
			return "", http.StatusNotFound, "script not found"
		}
		return "", http.StatusBadRequest, "project_id or scenario_id is required"
	}
	return resolvedProjectID, 0, ""
}

// OpenAPI-Responses: 400, 404, 500
func (s *Server) handleEvaluateScenarioEffectiveInputs(w http.ResponseWriter, r *http.Request) {
	var req EffectiveInputsRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if len(req.DataPools) > 0 {
		writeScenarioDataBindingsRetired(w, http.StatusBadRequest, scenarioEffectiveInputsBindingsRetiredMessage)
		return
	}
	if authorizedProject, scoped := authorizedProjectFromRequest(r); scoped {
		req.ProjectID = authorizedProject
	}
	resp, err := s.runner.EvaluateEffectiveInputs(req, s.store)
	if err != nil {
		var notFound *effectiveInputsNotFoundError
		if errors.As(err, &notFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// OpenAPI-Responses: 404, 409, 500
func (s *Server) handleGetTestInputs(w http.ResponseWriter, r *http.Request) {
	resp, err := s.runner.GetTestEffectiveInputs(r.PathValue("id"), s.store)
	switch {
	case errors.Is(err, errTestInputsUnavailable):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeTestGroupSettingsError(w, err)
	default:
		writeJSON(w, http.StatusOK, resp)
	}
}
