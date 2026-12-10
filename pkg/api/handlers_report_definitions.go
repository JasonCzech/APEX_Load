package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

// ReportDefinitionsResponse lists the report definitions a project can
// render, with the version of the block catalog they reference: the built-in
// definitions, then the project's saved templates by name (EX4.3).
type ReportDefinitionsResponse struct {
	Definitions    []ReportDefinition `json:"definitions"`
	Templates      []ReportTemplate   `json:"templates"`
	TemplateLimit  int                `json:"template_limit"`
	CatalogVersion string             `json:"catalog_version"`
}

// ReportTemplate is a project's saved report definition with its revision,
// the compare-and-swap token of an update or delete.
type ReportTemplate struct {
	Definition ReportDefinition `json:"definition"`
	ProjectID  string           `json:"project_id"`
	Owner      string           `json:"owner,omitempty"`
	Revision   int64            `json:"revision"`
	CreatedAt  time.Time        `json:"created_at"`
	UpdatedAt  time.Time        `json:"updated_at"`
}

// ReportTemplateUpdateRequest replaces a template at the revision the editor
// loaded.
type ReportTemplateUpdateRequest struct {
	Definition       ReportDefinition `json:"definition"`
	ExpectedRevision int64            `json:"expected_revision"`
}

// ReportTemplateDeleteResponse names the deleted template.
type ReportTemplateDeleteResponse struct {
	Deleted string `json:"deleted"`
}

func (s *Server) reportTemplateStore() (storage.ReportDefinitionStore, bool) {
	store, ok := s.store.(storage.ReportDefinitionStore)
	return store, ok
}

// reportTemplateFromStored decodes a stored template. Its id and name are the
// row's. A stored definition is not re-validated: one that names a block this
// build does not know still renders, with the block under "Not captured".
func reportTemplateFromStored(row storage.StoredReportDefinition) (ReportTemplate, error) {
	var def ReportDefinition
	if err := json.Unmarshal([]byte(row.DefinitionJSON), &def); err != nil {
		return ReportTemplate{}, fmt.Errorf("decode report template %s: %w", row.ID, err)
	}
	def.ID, def.Name = row.ID, row.Name
	if def.Blocks == nil {
		def.Blocks = []ReportBlockRef{}
	}
	return ReportTemplate{Definition: def, ProjectID: row.ProjectID, Owner: row.Owner, Revision: row.Revision, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, nil
}

// normalizeReportTemplate validates a template for writing under id: the
// definition rules, the compose text rule (a template is composed later), and
// relative windows only (open decision 2: an absolute window belongs to one
// run and would be silently wrong on the next).
func normalizeReportTemplate(def ReportDefinition, id string) (ReportDefinition, error) {
	def.ID = id
	normalized, err := normalizeReportDefinition(def)
	if err != nil {
		return ReportDefinition{}, err
	}
	if err := composeCheckDefinitionText(normalized); err != nil {
		return ReportDefinition{}, err
	}
	for index, block := range normalized.Blocks {
		if block.View != nil && block.View.Window != nil && block.View.Window.Mode == reportViewWindowAbsolute {
			return ReportDefinition{}, fmt.Errorf("blocks[%d]: a template keeps relative windows only (full or steady); an absolute window belongs to one run", index)
		}
	}
	return normalized, nil
}

// handleListReportDefinitions lists the built-in report definitions and the
// project's templates. project_id is required.
//
// OpenAPI-Responses: 400, 500
func (s *Server) handleListReportDefinitions(w http.ResponseWriter, r *http.Request) {
	queryProject := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if queryProject == "" {
		writeError(w, http.StatusBadRequest, "project_id is required")
		return
	}
	templates := []ReportTemplate{}
	if store, ok := s.reportTemplateStore(); ok {
		rows, err := store.ListReportDefinitions(authorizedProjectOr(r, queryProject))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list report templates: "+err.Error())
			return
		}
		for _, row := range rows {
			template, err := reportTemplateFromStored(row)
			if err != nil {
				slog.Warn("report templates: skipping an unreadable template", "id", row.ID, "err", err)
				continue
			}
			templates = append(templates, template)
		}
	}
	writeJSON(w, http.StatusOK, ReportDefinitionsResponse{
		Definitions:    builtinReportDefinitions(),
		Templates:      templates,
		TemplateLimit:  storage.MaxReportDefinitionsPerProject,
		CatalogVersion: reportBlockCatalogVersion(),
	})
}

// handleCreateReportDefinition saves a project report template. The server
// assigns its id; the body's id must be empty.
//
// OpenAPI-Responses: 400, 403, 409, 413, 500, 503
func (s *Server) handleCreateReportDefinition(w http.ResponseWriter, r *http.Request) {
	store, ok := s.reportTemplateStore()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	var def ReportDefinition
	if !decodeStrictReportJSON(w, r, &def) {
		return
	}
	if id := strings.TrimSpace(def.ID); id != "" {
		if strings.HasPrefix(strings.ToLower(id), reportDefinitionBuiltinPrefix) {
			writeError(w, http.StatusForbidden, "the built-in report definitions are read-only")
			return
		}
		writeError(w, http.StatusBadRequest, "id is assigned by the server; send the template without one")
		return
	}
	normalized, err := normalizeReportTemplate(def, uuid.NewString())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid report template: "+err.Error())
		return
	}
	payload, err := json.Marshal(normalized)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode the report template: "+err.Error())
		return
	}
	_, subject, _ := s.resolveAuditActor(r)
	row := storage.StoredReportDefinition{ID: normalized.ID, ProjectID: authorizedProjectOr(r, r.URL.Query().Get("project_id")), Name: normalized.Name, Owner: subject, DefinitionJSON: string(payload)}
	if err := store.CreateReportDefinition(&row); err != nil {
		writeReportTemplateSaveError(w, err)
		return
	}
	template, err := reportTemplateFromStored(row)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordAuditEvent(r, "report.template.create", "success", "report_definition", row.ID, row.ProjectID, map[string]any{"name": row.Name})
	writeJSON(w, http.StatusCreated, template)
}

// handleUpdateReportDefinition replaces a project template at its expected
// revision. A built-in id is read-only (403); a template of another project
// is not found (404).
//
// definition.auto (run-end outputs) is kept as stored when the body leaves
// it out, so an editor that does not know it never clears it; an explicit
// "auto": null, or an auto that generates nothing ({}), clears it. Values
// stored before the run-end formats were narrowed are normalized rather than
// refused: a format the server no longer renders is dropped when the stored
// template already had it, and an on_run_end left with nothing to generate
// (as stored) is turned off. A new unsupported value is still a 400.
//
// OpenAPI-Responses: 400, 403, 404, 409, 413, 500, 503
func (s *Server) handleUpdateReportDefinition(w http.ResponseWriter, r *http.Request) {
	current, store, ok := s.loadReportTemplateForWrite(w, r)
	if !ok {
		return
	}
	var body bytes.Buffer
	if r.Body != nil {
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(r.Body, &body), r.Body}
	}
	var request ReportTemplateUpdateRequest
	if !decodeStrictReportJSON(w, r, &request) {
		return
	}
	var storedAuto *ReportDefinitionAuto
	if stored, err := reportTemplateFromStored(current); err == nil {
		storedAuto = stored.Definition.Auto
	}
	if !reportTemplateUpdateSendsAuto(body.Bytes()) {
		request.Definition.Auto = storedAuto
	}
	request.Definition.Auto = reconcileStoredReportAuto(request.Definition.Auto, storedAuto)
	if request.ExpectedRevision <= 0 {
		writeError(w, http.StatusBadRequest, "expected_revision is required")
		return
	}
	if id := strings.TrimSpace(request.Definition.ID); id != "" && id != current.ID {
		writeError(w, http.StatusBadRequest, "definition.id differs from the template being updated")
		return
	}
	if request.ExpectedRevision != current.Revision {
		writeError(w, http.StatusConflict, reportTemplateConflictMessage)
		return
	}
	normalized, err := normalizeReportTemplate(request.Definition, current.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid report template: "+err.Error())
		return
	}
	if auto := normalized.Auto; auto != nil && !auto.OnRunEnd && len(auto.Formats) == 0 && !auto.Confluence {
		normalized.Auto = nil
	}
	payload, err := json.Marshal(normalized)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode the report template: "+err.Error())
		return
	}
	row := storage.StoredReportDefinition{ID: current.ID, ProjectID: current.ProjectID, Name: normalized.Name, DefinitionJSON: string(payload)}
	updated, err := store.UpdateReportDefinitionIfRevision(&row, request.ExpectedRevision)
	if err != nil {
		writeReportTemplateSaveError(w, err)
		return
	}
	if !updated {
		writeError(w, http.StatusConflict, reportTemplateConflictMessage)
		return
	}
	template, err := reportTemplateFromStored(row)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordAuditEvent(r, "report.template.update", "success", "report_definition", row.ID, row.ProjectID, map[string]any{"name": row.Name, "revision": row.Revision})
	writeJSON(w, http.StatusOK, template)
}

// handleDeleteReportDefinition deletes a project template at the revision
// named by ?revision=. A built-in id is read-only (403); a template of
// another project is not found (404).
//
// OpenAPI-Responses: 400, 403, 404, 409, 500, 503
func (s *Server) handleDeleteReportDefinition(w http.ResponseWriter, r *http.Request) {
	current, store, ok := s.loadReportTemplateForWrite(w, r)
	if !ok {
		return
	}
	revision, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("revision")), 10, 64)
	if err != nil || revision <= 0 {
		writeError(w, http.StatusBadRequest, "revision is required")
		return
	}
	deleted, err := store.DeleteReportDefinitionIfRevision(current.ID, current.ProjectID, revision)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete the report template: "+err.Error())
		return
	}
	if !deleted {
		// Deleted by someone else since it was loaded: gone, not changed.
		if _, err := store.GetReportDefinition(current.ID); errors.Is(err, storage.ErrReportDefinitionNotFound) {
			writeError(w, http.StatusNotFound, "report template not found")
			return
		}
		writeError(w, http.StatusConflict, reportTemplateConflictMessage)
		return
	}
	s.recordAuditEvent(r, "report.template.delete", "success", "report_definition", current.ID, current.ProjectID, map[string]any{"name": current.Name})
	writeJSON(w, http.StatusOK, ReportTemplateDeleteResponse{Deleted: current.ID})
}

const reportTemplateConflictMessage = "the report template was changed since it was loaded; reload it and try again"

// loadReportTemplateForWrite resolves the path's template for a write in the
// query's project: a built-in id is 403, an unknown template or one of
// another project 404 (never 403, so a template id says nothing across
// projects).
func (s *Server) loadReportTemplateForWrite(w http.ResponseWriter, r *http.Request) (storage.StoredReportDefinition, storage.ReportDefinitionStore, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if strings.HasPrefix(strings.ToLower(id), reportDefinitionBuiltinPrefix) {
		writeError(w, http.StatusForbidden, "the built-in report definitions are read-only")
		return storage.StoredReportDefinition{}, nil, false
	}
	store, ok := s.reportTemplateStore()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return storage.StoredReportDefinition{}, nil, false
	}
	row, err := store.GetReportDefinition(id)
	if errors.Is(err, storage.ErrReportDefinitionNotFound) || err == nil && normalizeProjectID(row.ProjectID) != authorizedProjectOr(r, r.URL.Query().Get("project_id")) {
		writeError(w, http.StatusNotFound, "report template not found")
		return storage.StoredReportDefinition{}, nil, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the report template: "+err.Error())
		return storage.StoredReportDefinition{}, nil, false
	}
	return row, store, true
}

// writeReportTemplateSaveError answers a duplicate name 409, a template the
// project cannot take (its limit, a missing project) 400, and a store failure
// 500.
func writeReportTemplateSaveError(w http.ResponseWriter, err error) {
	var refused *storage.ReportDefinitionRefused
	switch {
	case errors.Is(err, storage.ErrReportDefinitionNameTaken):
		writeError(w, http.StatusConflict, "the project already has a report template of that name; choose another name or update that template")
	case errors.As(err, &refused):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "failed to save the report template: "+err.Error())
	}
}

// reportTemplateForRun resolves a stored template id for a report of the run
// in the path: only a template of the run's own project resolves; any other,
// like an unknown id, is not found.
func (s *Server) reportTemplateForRun(r *http.Request, id string) (ReportDefinition, int, string) {
	notFound := fmt.Sprintf("report template %q not found in the run's project", truncateComposeText(id))
	store, ok := s.reportTemplateStore()
	if !ok || len(id) > maxReportDefinitionIDBytes {
		return ReportDefinition{}, http.StatusNotFound, notFound
	}
	projectID, status, message := resolveTestProjectID(r, s.store)
	if status != 0 {
		return ReportDefinition{}, status, message
	}
	row, err := store.GetReportDefinition(id)
	if errors.Is(err, storage.ErrReportDefinitionNotFound) || err == nil && normalizeProjectID(row.ProjectID) != projectID {
		return ReportDefinition{}, http.StatusNotFound, notFound
	}
	if err != nil {
		return ReportDefinition{}, http.StatusInternalServerError, "failed to load the report template: " + err.Error()
	}
	template, err := reportTemplateFromStored(row)
	if err != nil {
		return ReportDefinition{}, http.StatusInternalServerError, err.Error()
	}
	return template.Definition, 0, ""
}

// resolveComposeDefinitionForRun is resolveComposeDefinition with stored
// templates: an id outside the built-in namespace names a template of the
// run's project. With no blocks it renders the template; with blocks, they
// must be the template's.
func (s *Server) resolveComposeDefinitionForRun(r *http.Request, def ReportDefinition) (ReportDefinition, int, error) {
	id := strings.TrimSpace(def.ID)
	if id == "" || strings.HasPrefix(strings.ToLower(id), reportDefinitionBuiltinPrefix) {
		resolved, err := resolveComposeDefinition(def)
		if err != nil {
			return ReportDefinition{}, http.StatusBadRequest, err
		}
		return resolved, 0, nil
	}
	template, status, message := s.reportTemplateForRun(r, id)
	if status != 0 {
		return ReportDefinition{}, status, errors.New(message)
	}
	if err := composeCheckDefinitionText(template); err != nil {
		return ReportDefinition{}, http.StatusBadRequest, fmt.Errorf("report template %q: %w", truncateComposeText(id), err)
	}
	if len(def.Blocks) == 0 {
		return template, 0, nil
	}
	inline, err := normalizeReportDefinitionShape(def)
	if err != nil {
		return ReportDefinition{}, http.StatusBadRequest, fmt.Errorf("definition: %w", err)
	}
	inline.ID = template.ID
	stored, err := normalizeReportDefinitionShape(template)
	if err != nil || !reflect.DeepEqual(inline, stored) {
		return ReportDefinition{}, http.StatusBadRequest, fmt.Errorf("the inline definition differs from the stored template %q; omit its blocks or send it without an id", truncateComposeText(id))
	}
	return template, 0, nil
}

// reportTemplateUpdateSendsAuto reports whether an update body names
// definition.auto at all (null included). The JSON decoder matches field
// names without regard to case, so this does too.
func reportTemplateUpdateSendsAuto(body []byte) bool {
	var request struct {
		Definition map[string]json.RawMessage `json:"definition"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		return false
	}
	for key := range request.Definition {
		if strings.EqualFold(key, "auto") {
			return true
		}
	}
	return false
}

// reconcileStoredReportAuto normalizes, on an update, run-end values the
// stored template already held from before the formats were narrowed: a
// format no longer rendered is dropped when the stored auto had it, and an
// on_run_end left with nothing to generate is turned off when the stored
// auto generated nothing either. Anything new is left to validation.
func reconcileStoredReportAuto(requested, stored *ReportDefinitionAuto) *ReportDefinitionAuto {
	if requested == nil || stored == nil {
		return requested
	}
	legacy := map[string]bool{}
	storedGenerates := stored.Confluence
	for _, format := range stored.Formats {
		format = strings.ToLower(strings.TrimSpace(format))
		if reportAutoFormatSupported(format) {
			storedGenerates = true
		} else {
			legacy[format] = true
		}
	}
	out := *requested
	out.Formats = make([]string, 0, len(requested.Formats))
	for _, format := range requested.Formats {
		if legacy[strings.ToLower(strings.TrimSpace(format))] {
			continue
		}
		out.Formats = append(out.Formats, format)
	}
	if out.OnRunEnd && len(out.Formats) == 0 && !out.Confluence && stored.OnRunEnd && !storedGenerates {
		out.OnRunEnd = false
	}
	return &out
}
