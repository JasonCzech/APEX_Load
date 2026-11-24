package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/storage"
)

// The database browser is a read-only view of the controller's own tables for
// system administrators. The storage layer (pkg/storage/table_browser.go)
// decides what may be read: it never selects a redacted value, accepts no SQL
// and bounds every query. This layer adds the operator switch, refuses service
// accounts, admits one query at a time, applies the deadline and audits views.

const (
	// databaseBrowseTimeout stops a browse query that runs long. SQLite has a
	// single connection, so a slow query delays every other store call.
	databaseBrowseTimeout = 3 * time.Second
	// databaseBrowseAuditWindow folds repeated views of one table by one
	// person into one audit event.
	databaseBrowseAuditWindow = 5 * time.Minute

	auditActionDatabaseBrowse = "system.database.browse"
)

var databaseBrowserAPIRouteCatalog = apiRouteCatalog{
	Domain: "system-database-browser",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/system/database/capabilities", "handleGetDatabaseBrowserCapabilities", databaseBrowserAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetDatabaseBrowserCapabilities)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/system/database/tables", "handleListDatabaseTables", databaseBrowserAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListDatabaseTables)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/system/database/tables/{table}/rows", "handleListDatabaseTableRows", databaseBrowserAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListDatabaseTableRows)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/system/database/tables/{table}/rows/{key}", "handleGetDatabaseTableRow", databaseBrowserAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetDatabaseTableRow)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/system/database/tables/{table}/export.csv", "handleExportDatabaseTableCSV", databaseBrowserAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleExportDatabaseTableCSV)
		}),
	},
}

// databaseBrowserAccess admits system administrators and refuses every
// service account at the middleware (the handlers refuse them too, and also
// catch a dev-mode key): browsing is for a person, and the audit trail names
// that person.
func databaseBrowserAccess() accessRequirement {
	return accessRequirement{GlobalRoles: []string{RoleSystemAdmin}, RefuseServiceAccounts: true}
}

// DatabaseBrowserCapabilities tells the dashboard whether the browser is on.
type DatabaseBrowserCapabilities struct {
	Enabled        bool   `json:"enabled"`
	DisabledReason string `json:"disabled_reason,omitempty"`
	ReadOnly       bool   `json:"read_only"`
	Backend        string `json:"backend,omitempty"`
	// SchemaVersion is the schema release this controller runs;
	// AppliedSchemaVersion is the newest one recorded in the database.
	SchemaVersion        int `json:"schema_version,omitempty"`
	AppliedSchemaVersion int `json:"applied_schema_version,omitempty"`
	PendingMigrations    int `json:"pending_migrations,omitempty"`
	// Drift is where the live schema differed from this build's golden
	// catalog, and what the revision-tracking checks found, when the store
	// started (storage.SchemaDrift). It comes from memory and is reported
	// whether or not the browser is on; it never blocks a start.
	Drift []storage.SchemaDrift `json:"drift,omitempty"`
	// DriftCheckedAt is when this controller's start checked: the drift is
	// the database as this replica saw it then.
	DriftCheckedAt *time.Time `json:"drift_checked_at,omitempty"`
	MaxPageSize    int        `json:"max_page_size"`
	TimeoutSeconds int        `json:"timeout_seconds"`
}

func (s *Server) databaseBrowser() (storage.TableBrowser, string) {
	if !config.DatabaseBrowserEnabled(s.desktopMode) {
		return nil, "The database browser is off. Set " + config.EnvDatabaseBrowserEnabled + "=true on the controller to turn it on."
	}
	browser, ok := s.store.(storage.TableBrowser)
	if !ok || browser == nil {
		return nil, "This controller's store cannot be browsed."
	}
	return browser, ""
}

// refuseDatabaseBrowseServiceAccount keeps API keys out: browsing is for a
// person, and its audit trail names that person. In the dev auth mode no
// account is resolved into the context, so a presented key that belongs to a
// service account is looked up the way the audit trail would name it.
func (s *Server) refuseDatabaseBrowseServiceAccount(w http.ResponseWriter, r *http.Request) bool {
	return s.refuseServiceAccountRequest(w, r, "service accounts cannot use the database browser")
}

// refuseServiceAccountRequest writes 403 with message when the request is
// authenticated by a service account (see refuseDatabaseBrowseServiceAccount).
func (s *Server) refuseServiceAccountRequest(w http.ResponseWriter, r *http.Request, message string) bool {
	_, refused := AuthenticatedServiceAccountFromContext(r.Context())
	// Outside the dev mode the auth middleware has already resolved any key.
	if !refused && s.store != nil && isAuthBypassMode(s.authSettingsForRequest().Mode) {
		if key := extractAPIKey(r); key != "" {
			account, err := s.store.GetServiceAccountByKeyHash(hashAPIKey(key))
			refused = err == nil && account != nil
		}
	}
	if refused {
		writeError(w, http.StatusForbidden, message)
	}
	return refused
}

func (s *Server) handleGetDatabaseBrowserCapabilities(w http.ResponseWriter, r *http.Request) {
	if s.refuseDatabaseBrowseServiceAccount(w, r) {
		return
	}
	caps := DatabaseBrowserCapabilities{
		ReadOnly: true, MaxPageSize: storage.BrowseMaxPageSize, TimeoutSeconds: int(databaseBrowseTimeout / time.Second),
	}
	_, caps.DisabledReason = s.databaseBrowser()
	caps.Enabled = caps.DisabledReason == ""
	// The drift the store recorded at its start: no database read.
	if provider, ok := s.store.(storage.SchemaDriftProvider); ok {
		caps.Drift = provider.SchemaDriftReport()
		if at := provider.SchemaDriftCheckedAt(); !at.IsZero() {
			caps.DriftCheckedAt = &at
		}
	}
	if caps.Enabled {
		if provider, ok := s.store.(storage.BackendInfoProvider); ok {
			caps.Backend = provider.BackendInfo().Type
		}
		if provider, ok := s.store.(storage.SchemaStatusProvider); ok {
			if status, err := provider.SchemaStatus(); err == nil {
				caps.SchemaVersion = status.CurrentVersion
				caps.AppliedSchemaVersion = status.AppliedVersion
				caps.PendingMigrations = len(status.Pending)
			}
		}
	}
	writeJSON(w, http.StatusOK, caps)
}

// beginDatabaseBrowse runs the checks every data route shares and admits the
// request with the browse deadline. The caller must call the returned release.
func (s *Server) beginDatabaseBrowse(w http.ResponseWriter, r *http.Request) (storage.TableBrowser, context.Context, func(), bool) {
	browser, unlock, ok := s.admitDatabaseBrowse(w, r)
	if !ok {
		return nil, nil, nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), databaseBrowseTimeout)
	return browser, ctx, func() {
		cancel()
		unlock()
	}, true
}

// admitDatabaseBrowse runs the checks every data route shares and takes the
// browse slot, which the caller releases by calling the returned func.
func (s *Server) admitDatabaseBrowse(w http.ResponseWriter, r *http.Request) (storage.TableBrowser, func(), bool) {
	if _, ok := AuthenticatedServiceAccountFromContext(r.Context()); ok {
		writeError(w, http.StatusForbidden, "service accounts cannot use the database browser")
		return nil, nil, false
	}
	browser, reason := s.databaseBrowser()
	if browser == nil {
		writeError(w, http.StatusNotFound, reason)
		return nil, nil, false
	}
	if !s.databaseBrowse.TryLock() {
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "another database browser query is running; try again in a moment")
		return nil, nil, false
	}
	// The dev-mode key lookup is a store read, so it runs only once this
	// request holds the browse slot.
	if s.refuseDatabaseBrowseServiceAccount(w, r) {
		s.databaseBrowse.Unlock()
		return nil, nil, false
	}
	return browser, s.databaseBrowse.Unlock, true
}

// parseDatabaseBrowseOrder reads the order parameter; false means it answered
// with a 400.
func parseDatabaseBrowseOrder(w http.ResponseWriter, raw string) (descending, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "asc":
		return false, true
	case "desc":
		return true, true
	}
	writeError(w, http.StatusBadRequest, "order must be asc or desc")
	return false, false
}

func (s *Server) handleListDatabaseTables(w http.ResponseWriter, r *http.Request) {
	browser, ctx, release, ok := s.beginDatabaseBrowse(w, r)
	if !ok {
		return
	}
	defer release()
	catalog, err := browser.BrowseCatalog(ctx)
	if err != nil {
		writeDatabaseBrowseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, catalog)
}

func (s *Server) handleListDatabaseTableRows(w http.ResponseWriter, r *http.Request) {
	browser, ctx, release, ok := s.beginDatabaseBrowse(w, r)
	if !ok {
		return
	}
	defer release()
	query := r.URL.Query()
	limit := 0
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive whole number")
			return
		}
		limit = parsed
	}
	descending, ok := parseDatabaseBrowseOrder(w, query.Get("order"))
	if !ok {
		return
	}
	request := storage.BrowseRowsQuery{
		Table:        r.PathValue("table"),
		Cursor:       query.Get("cursor"),
		Limit:        limit,
		FilterColumn: query.Get("filter_column"),
		FilterValue:  query.Get("filter_value"),
		Descending:   descending,
	}
	if strings.TrimSpace(request.FilterColumn) == "" && request.FilterValue != "" {
		writeError(w, http.StatusBadRequest, "filter_value needs a filter_column")
		return
	}
	page, err := browser.BrowseTableRows(ctx, request)
	if err != nil {
		writeDatabaseBrowseError(w, err)
		return
	}
	if !s.auditDatabaseBrowse(w, r, page.Table, "rows", request.FilterColumn) {
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleGetDatabaseTableRow(w http.ResponseWriter, r *http.Request) {
	browser, ctx, release, ok := s.beginDatabaseBrowse(w, r)
	if !ok {
		return
	}
	defer release()
	detail, err := browser.BrowseTableRow(ctx, r.PathValue("table"), r.PathValue("key"))
	if err != nil {
		writeDatabaseBrowseError(w, err)
		return
	}
	if !s.auditDatabaseBrowse(w, r, detail.Table, "row", "") {
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// auditDatabaseBrowse records who viewed which table before the rows are
// returned, and withholds them when the event cannot be stored. Filter values
// are not recorded: they can be the very data being looked up.
func (s *Server) auditDatabaseBrowse(w http.ResponseWriter, r *http.Request, table, view, filterColumn string) bool {
	_, subject, _ := s.resolveAuditActor(r)
	key := strings.Join([]string{subject, table, view, strings.TrimSpace(filterColumn)}, "|")
	if !s.databaseBrowseAudit.allow(key, time.Now().UTC(), databaseBrowseAuditWindow) {
		return true
	}
	details := map[string]any{"view": view}
	if filterColumn = strings.TrimSpace(filterColumn); filterColumn != "" {
		details["filter_column"] = filterColumn
	}
	if err := s.persistAuditEventWithProjectSnapshot(r, auditActionDatabaseBrowse, "success", "database_table", table, "", "", details); err != nil {
		s.databaseBrowseAudit.forget(key)
		logServerErrorDetail(w, http.StatusServiceUnavailable, "database browse audit: "+err.Error())
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "the audit trail is unavailable, so the rows are withheld",
			"code":  "database_browse_audit_unavailable",
		})
		return false
	}
	return true
}

func writeDatabaseBrowseError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrBrowseUnknownTable):
		writeError(w, http.StatusNotFound, "no such table")
	case errors.Is(err, storage.ErrBrowseRowNotFound):
		writeError(w, http.StatusNotFound, "no such row")
	case errors.Is(err, storage.ErrBrowseInvalidQuery):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, storage.ErrBrowseTimeout):
		// writeError hides 5xx messages; this one is safe and tells the
		// admin what to do.
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "the query took longer than " + databaseBrowseTimeout.String() + " and was stopped; filter the table to narrow it",
			"code":  "database_browse_timeout",
		})
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
