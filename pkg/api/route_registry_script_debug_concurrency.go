package api

import "net/http"

// scriptDebugConcurrencyAPIRouteCatalog registers multi-VUser debug preflight
// endpoints with the same editor project access guard as script debug sessions.
var scriptDebugConcurrencyAPIRouteCatalog = apiRouteCatalog{
	Domain: "script-debug-concurrency",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/scripts/debug/concurrency/preflight", "handleScriptDebugConcurrencyPreflightDraft", editorProjectAccess(resolveDraftScriptProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleScriptDebugConcurrencyPreflightDraft)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/scripts/{id}/debug/concurrency/preflight", "handleScriptDebugConcurrencyPreflightStored", editorProjectAccess(resolveScriptProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleScriptDebugConcurrencyPreflightStored)
		}),
	},
}
