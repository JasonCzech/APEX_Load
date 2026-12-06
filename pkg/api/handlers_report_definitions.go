package api

import (
	"net/http"
	"strings"
)

// ReportDefinitionsResponse lists the report definitions a project can
// render, with the version of the block catalog they reference.
type ReportDefinitionsResponse struct {
	Definitions    []ReportDefinition `json:"definitions"`
	CatalogVersion string             `json:"catalog_version"`
}

// handleListReportDefinitions lists the built-in report definitions (project
// templates join in EX4.3). project_id is required, so the access rule does
// not change when project templates arrive.
func (s *Server) handleListReportDefinitions(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.URL.Query().Get("project_id")) == "" {
		writeError(w, http.StatusBadRequest, "project_id is required")
		return
	}
	writeJSON(w, http.StatusOK, ReportDefinitionsResponse{
		Definitions:    builtinReportDefinitions(),
		CatalogVersion: reportBlockCatalogVersion(),
	})
}
