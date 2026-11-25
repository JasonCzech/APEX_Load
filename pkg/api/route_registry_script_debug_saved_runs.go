package api

import "net/http"

var scriptDebugSavedRunsAPIRouteCatalog = apiRouteCatalog{
	Domain: "script-debug-saved-runs",
	Routes: []apiRouteSpec{
		newSpecializedAPIRoute(http.MethodPost, "/api/v1/script-debug/sessions/{session_id}/save", "handleSaveScriptDebugSession", "scriptDebugSessionEditAuth", func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleSaveScriptDebugSession)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/scripts/{id}/debug/runs", "handleListScriptDebugRuns", viewerProjectAccess(resolveScriptProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListScriptDebugRuns)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/scripts/{id}/debug/runs/{run_id}", "handleGetScriptDebugRun", viewerProjectAccess(resolveScriptProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetScriptDebugRun)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/scripts/{id}/debug/runs/{run_id}/evidence", "handleGetScriptDebugRunEvidence", withServiceAccountScope(editorProjectAccess(resolveScriptProjectID), "scripts:write"), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetScriptDebugRunEvidence)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/scripts/{id}/debug/runs/{run_id}/export", "handleExportScriptDebugRun", withServiceAccountScope(editorProjectAccess(resolveScriptProjectID), "scripts:write"), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleExportScriptDebugRun)
		}),
		newAuthenticatedAPIRoute(http.MethodDelete, "/api/v1/scripts/{id}/debug/runs/{run_id}", "handleDeleteScriptDebugRun", editorProjectAccess(resolveScriptProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleDeleteScriptDebugRun)
		}),
	},
}
