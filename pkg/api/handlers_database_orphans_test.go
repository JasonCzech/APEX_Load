package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const orphanAuditStatementMarker = "apexload:orphan-audit"

// newOrphanAuditTestServer returns a server whose store holds one orphan that
// the repair policy clears (execution_plan_schedules.last_run_run_id) and one that is
// report only (fleet_pools.domain_id).
func newOrphanAuditTestServer(t *testing.T) (*Server, *storage.SQLiteStore, *sql.DB) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "orphans.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	raw, err := sql.Open("sqlite", store.BackendInfo().DSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	now := time.Now().UTC()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO execution_plans (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{"plan-orphans", storage.DefaultProjectID, "plan", now, now}},
		{`INSERT INTO execution_plan_schedules (id, plan_id, project_id, name, cron_expr, last_run_run_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"sched-orphan", "plan-orphans", storage.DefaultProjectID, "nightly", "0 0 * * *", "missing-run", now, now}},
		{`INSERT INTO fleet_pools (id, name, cloud_provider, domain_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"pool-orphan-domain", "orphan", "local", "missing-domain", now, now}},
	} {
		if _, err := raw.Exec(statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	return &Server{store: store}, store, raw
}

func serveOrphanAudit(server *Server, request *http.Request) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	for _, route := range databaseOrphanAuditAPIRouteCatalog.Routes {
		mux.Handle(route.Method+" "+route.Path, route.Handler(server))
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

func orphanRepairRequest(t *testing.T, body string, resolution authResolution) *http.Request {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/system/database/orphans/repair", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	return withAuthenticatedContext(request, resolution)
}

func TestDatabaseOrphanRoutesAreSystemAdminOnly(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "access.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	admin := databaseBrowserAdmin()
	nonAdmin := authResolution{User: &AuthenticatedUser{Subject: "editor", GlobalRoles: map[string]struct{}{RoleViewer: {}, RoleEditor: {}, RoleProjectAdmin: {}}}}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/system/database/orphans"},
		{http.MethodPost, "/api/v1/system/database/orphans/repair"},
	} {
		request := httptest.NewRequest(route.method, route.path, nil)
		requirement, ok := accessRequirementForRequest(request)
		if !ok {
			t.Fatalf("%s %s has no access requirement", route.method, route.path)
		}
		if len(requirement.GlobalRoles) != 1 || requirement.GlobalRoles[0] != RoleSystemAdmin || len(requirement.ProjectRoles) != 0 || len(requirement.DomainRoles) != 0 {
			t.Errorf("%s %s requirement = %+v, want system_admin only", route.method, route.path, requirement)
		}
		refused := httptest.NewRecorder()
		if authorizeAccessRequirement(refused, request, store, nonAdmin, requirement) {
			t.Errorf("%s %s admitted a non-admin", route.method, route.path)
		}
		if refused.Code != http.StatusForbidden {
			t.Errorf("%s %s non-admin status = %d, want 403", route.method, route.path, refused.Code)
		}
		if !authorizeAccessRequirement(httptest.NewRecorder(), request, store, admin, requirement) {
			t.Errorf("%s %s refused a system admin", route.method, route.path)
		}
		// Service accounts are refused at the middleware, whatever their
		// scopes, and the docs say so rather than naming a scope.
		if !requirement.RefuseServiceAccounts {
			t.Errorf("%s %s does not refuse service accounts", route.method, route.path)
		}
		account := authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: "svc", Name: "CI", Scopes: []string{"*"}}}
		scopeRefused := httptest.NewRecorder()
		if grantIfScopeAllows(scopeRefused, request, store, account, requirement) || scopeRefused.Code != http.StatusForbidden {
			t.Errorf("%s %s admitted a service account (status %d)", route.method, route.path, scopeRefused.Code)
		}
		if access := renderAccessRoles(requirement); !strings.Contains(access, "service accounts refused") || strings.Contains(access, "service-account scope") {
			t.Errorf("%s %s access text = %q", route.method, route.path, access)
		}
	}
}

func TestDatabaseOrphanAuditEndpointReturnsFindings(t *testing.T) {
	server, store, _ := newOrphanAuditTestServer(t)
	response := serveOrphanAudit(server, databaseBrowserRequest("/api/v1/system/database/orphans", databaseBrowserAdmin()))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	var report storage.OrphanAuditReport
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.Complete || report.Findings != 2 || report.Backend != "sqlite" {
		t.Errorf("report complete=%v findings=%d backend=%s", report.Complete, report.Findings, report.Backend)
	}
	found := map[string]storage.OrphanCheck{}
	for _, check := range report.Checks {
		found[check.Name] = check
	}
	if check := found["execution_plan_schedules.last_run_run_id"]; check.Count != 1 || check.Repair != storage.OrphanRepairClear || len(check.SampleIDs) != 1 || check.SampleIDs[0] != "sched-orphan" {
		t.Errorf("execution_plan_schedules.last_run_run_id = %+v", check)
	}
	if check := found["fleet_pools.domain_id"]; check.Count != 1 || check.Repair != storage.OrphanRepairReportOnly {
		t.Errorf("fleet_pools.domain_id = %+v", check)
	}
	if _, ok := found["fact:shared_data_pools.row_count"]; !ok {
		t.Errorf("duplicate-fact checks are missing from the report")
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: auditActionOrphanAudit, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ActorSubject != "admin@example.test" || events[0].Details["findings"] != float64(2) {
		t.Errorf("audit events for the run = %+v", events)
	}

	// Service-account keys are refused, as by the database browser.
	refused := serveOrphanAudit(server, databaseBrowserRequest("/api/v1/system/database/orphans",
		authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: "svc", Name: "CI", Scopes: []string{"*"}}}))
	if refused.Code != http.StatusForbidden {
		t.Errorf("service account status = %d, want 403", refused.Code)
	}

	// One audit or repair at a time.
	server.orphanAudit.Lock()
	busy := serveOrphanAudit(server, databaseBrowserRequest("/api/v1/system/database/orphans", databaseBrowserAdmin()))
	server.orphanAudit.Unlock()
	if busy.Code != http.StatusTooManyRequests {
		t.Errorf("concurrent audit status = %d, want 429", busy.Code)
	}
}

func TestDatabaseOrphanRepairEndpoint(t *testing.T) {
	server, store, raw := newOrphanAuditTestServer(t)
	admin := databaseBrowserAdmin()
	pointer := func() sql.NullString {
		var value sql.NullString
		if err := raw.QueryRow(`SELECT last_run_run_id FROM execution_plan_schedules WHERE id = 'sched-orphan'`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	repairEvents := func() []*storage.AuditEvent {
		events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: auditActionOrphanRepair, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return events
	}

	// Dry run is the default: nothing changes and nothing is audited.
	response := serveOrphanAudit(server, orphanRepairRequest(t, `{"reference":"execution_plan_schedules.last_run_run_id"}`, admin))
	if response.Code != http.StatusOK {
		t.Fatalf("dry run status = %d: %s", response.Code, response.Body.String())
	}
	var result storage.OrphanRepairResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.DryRun || result.Matched != 1 || result.Affected != 0 || len(result.SelectedIDs) != 1 {
		t.Errorf("dry run = %+v", result)
	}
	if got := pointer(); !got.Valid || got.String != "missing-run" {
		t.Errorf("dry run changed the pointer to %+v", got)
	}
	if events := repairEvents(); len(events) != 0 {
		t.Errorf("dry run wrote %d audit events", len(events))
	}

	// Refusals change nothing.
	for _, tc := range []struct {
		body       string
		resolution authResolution
		want       int
	}{
		{`{"reference":"fleet_pools.domain_id","dry_run":false}`, admin, http.StatusConflict},
		{`{"reference":"no_such.reference","dry_run":false}`, admin, http.StatusNotFound},
		{`{"reference":"","dry_run":false}`, admin, http.StatusBadRequest},
		{`{"reference":"execution_plan_schedules.last_run_run_id","dry_run":false,"batch_size":100000}`, admin, http.StatusBadRequest},
		{`{"reference":"execution_plan_schedules.last_run_run_id","dry_run":false}`,
			authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: "svc", Name: "CI", Scopes: []string{"*"}}}, http.StatusForbidden},
	} {
		if got := serveOrphanAudit(server, orphanRepairRequest(t, tc.body, tc.resolution)); got.Code != tc.want {
			t.Errorf("%s status = %d, want %d: %s", tc.body, got.Code, tc.want, got.Body.String())
		}
	}
	if got := pointer(); !got.Valid {
		t.Fatalf("a refused repair cleared the pointer")
	}

	// Applied: the pointer is cleared and one audit event names the admin.
	response = serveOrphanAudit(server, orphanRepairRequest(t, `{"reference":"execution_plan_schedules.last_run_run_id","dry_run":false}`, admin))
	if response.Code != http.StatusOK {
		t.Fatalf("repair status = %d: %s", response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.DryRun || result.Affected != 1 || result.Remaining != 0 || result.AuditEventID == "" {
		t.Errorf("repair = %+v", result)
	}
	if got := pointer(); got.Valid {
		t.Errorf("pointer = %q after repair, want NULL", got.String)
	}
	events := repairEvents()
	if len(events) != 1 || events[0].ID != result.AuditEventID || events[0].ActorSubject != "admin@example.test" ||
		events[0].Status != "success" || events[0].ResourceID != "execution_plan_schedules.last_run_run_id" {
		t.Fatalf("repair audit events = %+v", events)
	}
	if events[0].Details["affected"] != float64(1) || events[0].Details["action"] != "clear" {
		t.Errorf("repair audit details = %+v", events[0].Details)
	}
}

// captureOrphanAuditStatements counts the orphan-audit statements issued
// while run executes.
func captureOrphanAuditStatements(run func()) int {
	var mu sync.Mutex
	marked := 0
	previous := storage.SetQueryObserver(func(event storage.QueryEvent) {
		if strings.Contains(event.Statement, orphanAuditStatementMarker) {
			mu.Lock()
			marked++
			mu.Unlock()
		}
	})
	defer storage.SetQueryObserver(previous)
	run()
	mu.Lock()
	defer mu.Unlock()
	return marked
}

// TestOrphanBootAuditRunsInTheBackgroundAfterStartup: scheduling the boot
// audit issues no statement, cancelling it before the delay runs none, and
// "off" schedules nothing.
func TestOrphanBootAuditRunsInTheBackgroundAfterStartup(t *testing.T) {
	server, _, _ := newOrphanAuditTestServer(t)
	t.Setenv(envOrphanAuditBootDelay, "1h")
	marked := captureOrphanAuditStatements(func() {
		server.startOrphanBootAudit()
		if server.orphanBootAuditCancel == nil {
			t.Fatal("boot audit was not scheduled")
		}
		server.orphanBootAuditCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.waitForBackground(ctx); err != nil {
			t.Fatalf("boot audit task did not stop: %v", err)
		}
	})
	if marked != 0 {
		t.Errorf("scheduling and cancelling the boot audit issued %d audit statements", marked)
	}

	off, _, _ := newOrphanAuditTestServer(t)
	t.Setenv(envOrphanAuditBootDelay, "off")
	off.startOrphanBootAudit()
	if off.orphanBootAuditCancel != nil {
		t.Errorf("APEXLOAD_ORPHAN_AUDIT_BOOT_DELAY=off still scheduled the boot audit")
	}
}

// TestOrphanBootAuditLogsOneWarningPerFinding runs the boot audit with no
// delay and checks its log lines.
func TestOrphanBootAuditLogsOneWarningPerFinding(t *testing.T) {
	server, store, _ := newOrphanAuditTestServer(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	marked := captureOrphanAuditStatements(func() {
		server.runOrphanBootAudit(context.Background(), store, 0, time.Minute, logger)
	})
	if marked == 0 {
		t.Fatalf("the boot audit issued no audit statements")
	}
	var warnings []string
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if strings.Contains(line, "level=WARN") {
			warnings = append(warnings, line)
		}
	}
	if len(warnings) != 2 {
		t.Fatalf("warnings = %d, want 2:\n%s", len(warnings), logs.String())
	}
	for _, check := range []string{"check=execution_plan_schedules.last_run_run_id", "check=fleet_pools.domain_id"} {
		if !strings.Contains(logs.String(), check) {
			t.Errorf("no warning for %s:\n%s", check, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "orphan audit finished") || !strings.Contains(logs.String(), "findings=2") {
		t.Errorf("no summary line:\n%s", logs.String())
	}
}

// TestOrphanRepairTimeoutIsServiceUnavailable: a stopped repair statement,
// including PostgreSQL's statement timeout, answers 503 with the timeout code.
func TestOrphanRepairTimeoutIsServiceUnavailable(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("%w: canceling statement due to statement timeout (SQLSTATE 57014)", storage.ErrOrphanRepairTimeout),
		context.DeadlineExceeded,
	} {
		response := httptest.NewRecorder()
		writeOrphanRepairError(response, err)
		if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "orphan_repair_timeout") {
			t.Errorf("%v -> %d %s", err, response.Code, response.Body.String())
		}
	}
}

// TestOrphanRepairOutcomeUnknownIsNotAFailure: a failed commit answers 503
// "outcome unknown" (not "rolled back") and is audited as outcome_unknown,
// even when the commit failed because time ran out.
func TestOrphanRepairOutcomeUnknownIsNotAFailure(t *testing.T) {
	unknown := fmt.Errorf("%w: orphan repair: commit: %w", storage.ErrOrphanRepairOutcomeUnknown, context.DeadlineExceeded)
	response := httptest.NewRecorder()
	writeOrphanRepairError(response, unknown)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "orphan_repair_outcome_unknown") ||
		strings.Contains(response.Body.String(), "rolled back") {
		t.Errorf("outcome unknown -> %d %s", response.Code, response.Body.String())
	}
	for _, tc := range []struct {
		dryRun bool
		err    error
		want   string
	}{
		{false, unknown, "outcome_unknown"},
		{false, fmt.Errorf("%w: x", storage.ErrOrphanRepairTimeout), "failure"},
		{false, errors.New("disk full"), "failure"},
		{false, fmt.Errorf("%w: x", storage.ErrOrphanRepairRefused), ""},
		{false, fmt.Errorf("%w: x", storage.ErrOrphanReferenceUnknown), ""},
		{false, fmt.Errorf("%w: x", storage.ErrOrphanRepairInvalid), ""},
		{true, unknown, ""},
	} {
		if got := orphanRepairFailureAuditStatus(tc.dryRun, tc.err); got != tc.want {
			t.Errorf("audit status for (dry run %v, %v) = %q, want %q", tc.dryRun, tc.err, got, tc.want)
		}
	}
}
