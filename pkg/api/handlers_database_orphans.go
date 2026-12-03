package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

// The orphan audit (data-model remediation WP4.4 and WP4.12) reports rows
// whose unconstrained reference names a missing parent, and facts stored twice
// that disagree. pkg/storage/orphan_audit.go decides what is checked and what a
// repair may do; this layer exposes it to system administrators, admits one
// audit or repair at a time, audits repairs, and logs a warning summary once
// after the controller has started.

const (
	// orphanAuditRequestBudget bounds an audit run from the admin endpoint;
	// checks that do not fit are reported as not run.
	orphanAuditRequestBudget = 60 * time.Second
	// orphanRepairRequestBudget bounds one repair call.
	orphanRepairRequestBudget = 30 * time.Second
	// orphanBootAuditDefaultDelay keeps the boot audit out of startup: it
	// runs once, this long after Start, in the background.
	orphanBootAuditDefaultDelay = 2 * time.Minute
	// orphanBootAuditBudget bounds the boot audit.
	orphanBootAuditBudget = 2 * time.Minute

	envOrphanAuditBootDelay = "APEXLOAD_ORPHAN_AUDIT_BOOT_DELAY"

	auditActionOrphanAudit  = "system.database.orphan_audit"
	auditActionOrphanRepair = "system.database.orphan_repair"
	orphanRepairMaxBody     = 4096
)

var databaseOrphanAuditAPIRouteCatalog = apiRouteCatalog{
	Domain: "system-database-orphans",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/system/database/orphans", "handleGetDatabaseOrphanAudit", accessRequirement{
			GlobalRoles: []string{RoleSystemAdmin}, RefuseServiceAccounts: true,
		}, func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetDatabaseOrphanAudit)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/system/database/orphans/repair", "handleRepairDatabaseOrphans", accessRequirement{
			GlobalRoles: []string{RoleSystemAdmin}, RefuseServiceAccounts: true, MaxBodyBytes: orphanRepairMaxBody,
		}, func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleRepairDatabaseOrphans)
		}),
	},
}

// DatabaseOrphanRepairRequest names one reference ("table.column", as the
// audit's check name reports it). Repairs are dry runs unless dry_run is
// false.
type DatabaseOrphanRepairRequest struct {
	Reference string `json:"reference"`
	DryRun    *bool  `json:"dry_run,omitempty"`
	BatchSize int    `json:"batch_size,omitempty"`
}

func (s *Server) orphanAuditor() (storage.OrphanAuditor, bool) {
	if s == nil || s.store == nil {
		return nil, false
	}
	auditor, ok := s.store.(storage.OrphanAuditor)
	return auditor, ok && auditor != nil
}

// handleGetDatabaseOrphanAudit runs the orphan audit and returns its report.
//
// OpenAPI-Responses: 404, 429, 500, 503
func (s *Server) handleGetDatabaseOrphanAudit(w http.ResponseWriter, r *http.Request) {
	// Like the database browser: the findings name rows, and the audit trail
	// names the person who read them, so API keys are refused.
	if s.refuseServiceAccountRequest(w, r, "service accounts cannot read the orphan audit") {
		return
	}
	auditor, ok := s.orphanAuditor()
	if !ok {
		writeError(w, http.StatusNotFound, "this controller's store has no orphan audit")
		return
	}
	if !s.orphanAudit.TryLock() {
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusTooManyRequests, "an orphan audit or repair is already running; try again shortly")
		return
	}
	defer s.orphanAudit.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), orphanAuditRequestBudget)
	defer cancel()
	report, err := auditor.AuditOrphans(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Every run is recorded (runs are one at a time, so no throttle); when
	// the event cannot be stored the findings are withheld, as the browser
	// withholds rows.
	if err := s.persistAuditEventWithProjectSnapshot(r, auditActionOrphanAudit, "success", "database", "orphan_audit", "", "", map[string]any{
		"checks": len(report.Checks), "findings": report.Findings, "complete": report.Complete, "duration_ms": report.DurationMS,
	}); err != nil {
		logServerErrorDetail(w, http.StatusServiceUnavailable, "orphan audit event: "+err.Error())
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "the audit trail is unavailable, so the findings are withheld",
			"code":  "orphan_audit_event_unavailable",
		})
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// handleRepairDatabaseOrphans repairs one batch of one reference, a dry run
// unless dry_run is false.
//
// OpenAPI-Responses: 400, 404, 409, 429, 500, 503
func (s *Server) handleRepairDatabaseOrphans(w http.ResponseWriter, r *http.Request) {
	// A repair changes rows and its audit event names the person who asked,
	// so API keys are refused like the database browser refuses them.
	if s.refuseServiceAccountRequest(w, r, "service accounts cannot repair database references") {
		return
	}
	auditor, ok := s.orphanAuditor()
	if !ok {
		writeError(w, http.StatusNotFound, "this controller's store has no orphan audit")
		return
	}
	var body DatabaseOrphanRepairRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	body.Reference = strings.TrimSpace(body.Reference)
	if body.Reference == "" {
		writeError(w, http.StatusBadRequest, "reference is required (table.column, as the audit names it)")
		return
	}
	dryRun := body.DryRun == nil || *body.DryRun
	if !s.orphanAudit.TryLock() {
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusTooManyRequests, "an orphan audit or repair is already running; try again shortly")
		return
	}
	defer s.orphanAudit.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), orphanRepairRequestBudget)
	defer cancel()
	actorType, actorSubject, actorDisplayName := s.resolveAuditActor(r)
	request := storage.OrphanRepairRequest{Reference: body.Reference, DryRun: dryRun, BatchSize: body.BatchSize}
	if !dryRun {
		request.Audit = &storage.AuditEvent{
			ID: uuid.New().String(), Action: auditActionOrphanRepair,
			ActorType: actorType, ActorSubject: actorSubject, ActorDisplayName: actorDisplayName,
			ProjectID: storage.DefaultProjectID, ResourceType: "database_reference", ResourceID: body.Reference,
			Status: "success", CreatedAt: time.Now().UTC(),
		}
	}
	result, err := auditor.RepairOrphans(ctx, request)
	if err != nil {
		if status := orphanRepairFailureAuditStatus(dryRun, err); status != "" {
			// Recorded outside the repair's transaction, best effort.
			_ = s.persistAuditEventWithProjectSnapshot(r, auditActionOrphanRepair, status, "database_reference", body.Reference, "", "", map[string]any{
				"reference": body.Reference, "batch_size": body.BatchSize, "error": err.Error(),
			})
		}
		writeOrphanRepairError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// orphanRepairFailureAuditStatus is the status of the audit event for a
// failed repair, or "" when none is written: a dry run, or a request refused
// before anything ran, changed nothing. A failed commit may have stored the
// changes and their own success event, so it is recorded as outcome_unknown,
// never as a failure.
func orphanRepairFailureAuditStatus(dryRun bool, err error) string {
	switch {
	case dryRun || err == nil:
		return ""
	case errors.Is(err, storage.ErrOrphanReferenceUnknown), errors.Is(err, storage.ErrOrphanRepairInvalid), errors.Is(err, storage.ErrOrphanRepairRefused):
		return ""
	case errors.Is(err, storage.ErrOrphanRepairOutcomeUnknown):
		return "outcome_unknown"
	}
	return "failure"
}

func writeOrphanRepairError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrOrphanRepairOutcomeUnknown):
		logServerErrorDetail(w, http.StatusServiceUnavailable, "orphan repair commit: "+err.Error())
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "the repair's commit failed, so its outcome is unknown; re-run the audit to check",
			"code":  "orphan_repair_outcome_unknown",
		})
	case errors.Is(err, storage.ErrOrphanReferenceUnknown):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, storage.ErrOrphanRepairRefused):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, storage.ErrOrphanRepairInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, storage.ErrOrphanRepairTimeout) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "the repair took longer than " + orphanRepairRequestBudget.String() + " and was rolled back; retry with a smaller batch_size",
			"code":  "orphan_repair_timeout",
		})
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// orphanBootAuditDelay reads APEXLOAD_ORPHAN_AUDIT_BOOT_DELAY: a Go duration
// (default 2m), or off/false/disabled (or a negative duration) to skip the
// boot audit.
func orphanBootAuditDelay() (time.Duration, bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(envOrphanAuditBootDelay)))
	switch raw {
	case "":
		return orphanBootAuditDefaultDelay, true
	case "off", "false", "disabled", "no":
		return 0, false
	}
	delay, err := time.ParseDuration(raw)
	if err != nil {
		slog.Warn("invalid "+envOrphanAuditBootDelay+"; using the default", "value", raw, "default", orphanBootAuditDefaultDelay)
		return orphanBootAuditDefaultDelay, true
	}
	if delay < 0 {
		return 0, false
	}
	return delay, true
}

// startOrphanBootAudit schedules one audit after startup. It issues no
// statement itself: the audit runs in a background task after the delay,
// bounded by orphanBootAuditBudget, so it never adds to startup or blocks it.
func (s *Server) startOrphanBootAudit() {
	if s == nil || s.orphanBootAuditCancel != nil {
		return
	}
	auditor, ok := s.orphanAuditor()
	if !ok {
		return
	}
	delay, enabled := orphanBootAuditDelay()
	if !enabled {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	if !s.launchBackground(func() { s.runOrphanBootAudit(ctx, auditor, delay, orphanBootAuditBudget, slog.Default()) }) {
		cancel()
		return
	}
	s.orphanBootAuditCancel = cancel
}

// runOrphanBootAudit waits for delay, then (on the execution leader only, so
// HA replicas do not each scan) runs the audit and logs one warning line per
// check that found rows or failed. It never returns an error: a failed audit
// is a warning, not a reason to stop.
func (s *Server) runOrphanBootAudit(ctx context.Context, auditor storage.OrphanAuditor, delay, budget time.Duration, logger *slog.Logger) {
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return
	case <-timer.C:
	}
	if !s.isPrimaryExecutionLeader() {
		logger.Info("orphan audit skipped at boot: this controller is not the primary execution leader")
		return
	}
	if !s.orphanAudit.TryLock() {
		logger.Info("orphan audit skipped at boot: an audit or repair is already running")
		return
	}
	defer s.orphanAudit.Unlock()
	auditCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	report, err := auditor.AuditOrphans(auditCtx)
	if err != nil {
		logger.Warn("orphan audit failed", "error", err)
		return
	}
	logOrphanAuditReport(logger, report)
}

func logOrphanAuditReport(logger *slog.Logger, report storage.OrphanAuditReport) {
	failed := 0
	for _, check := range report.Checks {
		switch {
		case check.Error != "":
			failed++
			logger.Warn("orphan audit check did not finish", "check", check.Name, "error", check.Error)
		case check.Count > 0:
			logger.Warn("orphan audit found rows", "check", check.Name, "kind", check.Kind, "count", check.Count,
				"sample_ids", strings.Join(check.SampleIDs, ","), "repair", string(check.Repair))
		}
	}
	logger.Info("orphan audit finished", "checks", len(report.Checks), "findings", report.Findings,
		"incomplete_checks", failed, "duration_ms", report.DurationMS,
		"detail", "GET /api/v1/system/database/orphans")
}
