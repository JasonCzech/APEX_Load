package api

import "net/http"

// reportsAPIRouteCatalog holds the report definition routes (export track
// EX1.5): listing is project-scoped so the access rule stays the same when
// project templates join the built-ins (EX4.3).
var reportsAPIRouteCatalog = apiRouteCatalog{Domain: "reports", Routes: []apiRouteSpec{
	newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/reports/definitions", "handleListReportDefinitions", viewerProjectAccess(resolveProjectIDFromQuery), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleListReportDefinitions)
	}),
	// Compose only reads (EX2.4): a viewer-level POST, like the batch
	// archive reports route, with the §1.5 body cap.
	newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/report/compose", "handleComposeTestReport", viewerProjectAccessWithBodyLimit(resolveTestProjectID, reportComposeMaxBodyBytes), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleComposeTestReport)
	}),
}}
