package api

import "net/http"

// reportsAPIRouteCatalog holds the report definition routes (export track
// EX1.5, EX4): listing and template writes are project-scoped by ?project_id=
// (a template of another project is not found); a run's draft is scoped by the
// run's project like its report commentary.
var reportsAPIRouteCatalog = apiRouteCatalog{Domain: "reports", Routes: []apiRouteSpec{
	newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/reports/definitions", "handleListReportDefinitions", viewerProjectAccess(resolveProjectIDFromQuery), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleListReportDefinitions)
	}),
	newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/reports/definitions", "handleCreateReportDefinition", editorImportAccess(resolveProjectIDFromQuery, maxReportDefinitionStoredBytes), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleCreateReportDefinition)
	}),
	newAuthenticatedAPIRoute(http.MethodPut, "/api/v1/reports/definitions/{id}", "handleUpdateReportDefinition", editorImportAccess(resolveProjectIDFromQuery, maxReportDefinitionStoredBytes), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleUpdateReportDefinition)
	}),
	newAuthenticatedAPIRoute(http.MethodDelete, "/api/v1/reports/definitions/{id}", "handleDeleteReportDefinition", editorImportAccess(resolveProjectIDFromQuery, maxReportDefinitionStoredBytes), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleDeleteReportDefinition)
	}),
	// The run's working draft (EX4.1): read as the run's commentary is read,
	// written by its editors.
	newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/report/draft", "handleGetReportDraft", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleGetReportDraft)
	}),
	newAuthenticatedAPIRoute(http.MethodPut, "/api/v1/tests/{id}/report/draft", "handleSaveReportDraft", editorProjectAccessWithBodyLimit(resolveTestProjectID, reportDraftMaxRequestBytes), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleSaveReportDraft)
	}),
	// The run-end reports project templates generate (EX6.4), with their
	// state and last error: read as the run's report is read.
	newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/report/auto-outputs", "handleListReportAutoOutputs", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleListReportAutoOutputs)
	}),
	// Compose only reads (EX2.4): a viewer-level POST, like the batch
	// archive reports route, with the §1.5 body cap.
	newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/report/compose", "handleComposeTestReport", viewerProjectAccessWithBodyLimit(resolveTestProjectID, reportComposeMaxBodyBytes), func(s *Server) http.Handler {
		return http.HandlerFunc(s.handleComposeTestReport)
	}),
}}
