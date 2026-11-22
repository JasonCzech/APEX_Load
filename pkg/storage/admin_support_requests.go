package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	AdminSupportCategoryAssistance = "assistance"
	AdminSupportCategoryBug        = "bug"

	AdminSupportSeverityNormal   = "normal"
	AdminSupportSeverityHigh     = "high"
	AdminSupportSeverityBlocking = "blocking"

	AdminSupportSourceOperatorUI  = "operator_ui"
	AdminSupportSourceAICompanion = "ai_companion"
	AdminSupportSourceAgentAPI    = "agent_api"
	AdminSupportSourceMCP         = "mcp"

	AdminSupportStatusOpen         = "open"
	AdminSupportStatusAcknowledged = "acknowledged"
	AdminSupportStatusResolved     = "resolved"

	AdminSupportDeliveryPending  = "pending"
	AdminSupportDeliveryAccepted = "accepted"
	AdminSupportDeliveryFailed   = "failed"

	AdminSupportReporterUser           = "user"
	AdminSupportReporterServiceAccount = "service_account"
	AdminSupportReporterDevMode        = "dev_mode"

	maxAdminSupportDiagnosticBundleBytes = 65536
)

var (
	ErrAdminSupportRequestNotFound     = errors.New("admin support request not found")
	ErrInvalidAdminSupportTransition   = errors.New("invalid admin support status transition")
	ErrAdminSupportIdempotencyConflict = errors.New("admin support idempotency key conflict")
)

type AdminSupportRequest struct {
	ID                     string     `json:"id"`
	Category               string     `json:"category"`
	Severity               string     `json:"severity"`
	Source                 string     `json:"source"`
	Status                 string     `json:"status"`
	StatusUpdatedBy        string     `json:"status_updated_by,omitempty"`
	StatusUpdatedAt        *time.Time `json:"status_updated_at,omitempty"`
	DeliveryStatus         string     `json:"delivery_status"`
	DeliveryAttempts       int        `json:"delivery_attempts"`
	DeliveryError          string     `json:"delivery_error,omitempty"`
	ReporterType           string     `json:"reporter_type"`
	ReporterID             string     `json:"reporter_id,omitempty"`
	ReporterSubject        string     `json:"reporter_subject"`
	ReporterDisplayName    string     `json:"reporter_display_name,omitempty"`
	ReporterEmail          string     `json:"reporter_email,omitempty"`
	ReporterContactNote    string     `json:"reporter_contact_note,omitempty"`
	ProjectID              string     `json:"project_id,omitempty"`
	TestID                 string     `json:"test_id,omitempty"`
	ScriptID               string     `json:"script_id,omitempty"`
	PageRoute              string     `json:"page_route,omitempty"`
	Title                  string     `json:"title"`
	Description            string     `json:"description"`
	DiagnosticBundleJSON   string     `json:"diagnostic_bundle_json,omitempty"`
	IdempotencyKeyHash     string     `json:"-"`
	IdempotencyRequestHash string     `json:"-"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

type AdminSupportRequestFilter struct {
	Status         string
	DeliveryStatus string
	Limit          int
	Offset         int
}

type AdminSupportRequestStore interface {
	CreateAdminSupportRequest(ctx context.Context, req *AdminSupportRequest) error
	CreateOrGetAdminSupportRequest(ctx context.Context, req *AdminSupportRequest) (*AdminSupportRequest, bool, error)
	GetAdminSupportRequest(ctx context.Context, id string) (*AdminSupportRequest, error)
	GetAdminSupportRequestByIdempotencyKey(ctx context.Context, keyHash string) (*AdminSupportRequest, error)
	ListAdminSupportRequests(ctx context.Context, filter AdminSupportRequestFilter) ([]AdminSupportRequest, int, error)
	ClaimAdminSupportRequestDeliveryAttempt(ctx context.Context, id string, expectedAttempts int, stalePendingBefore, now time.Time) (bool, error)
	CompleteAdminSupportRequestDeliveryAttempt(ctx context.Context, id string, attempts int, deliveryStatus, deliveryError string, updatedAt time.Time) error
	UpdateAdminSupportRequestStatusCAS(ctx context.Context, id, expectedStatus, nextStatus, updatedBy string, now time.Time) (*AdminSupportRequest, bool, error)
	PruneAdminSupportRequests(ctx context.Context, resolvedOlderThan time.Time, maxRetained int) (int64, error)
}

var _ AdminSupportRequestStore = (*SQLiteStore)(nil)

func IsValidAdminSupportCategory(category string) bool {
	switch category {
	case AdminSupportCategoryAssistance, AdminSupportCategoryBug:
		return true
	default:
		return false
	}
}

func IsValidAdminSupportSeverity(severity string) bool {
	switch severity {
	case AdminSupportSeverityNormal, AdminSupportSeverityHigh, AdminSupportSeverityBlocking:
		return true
	default:
		return false
	}
}

func IsValidAdminSupportSource(source string) bool {
	switch source {
	case AdminSupportSourceOperatorUI, AdminSupportSourceAICompanion, AdminSupportSourceAgentAPI, AdminSupportSourceMCP:
		return true
	default:
		return false
	}
}

func IsValidAdminSupportStatus(status string) bool {
	switch status {
	case AdminSupportStatusOpen, AdminSupportStatusAcknowledged, AdminSupportStatusResolved:
		return true
	default:
		return false
	}
}

func IsValidAdminSupportDeliveryStatus(status string) bool {
	switch status {
	case AdminSupportDeliveryPending, AdminSupportDeliveryAccepted, AdminSupportDeliveryFailed:
		return true
	default:
		return false
	}
}

func IsValidAdminSupportReporterType(reporterType string) bool {
	switch reporterType {
	case AdminSupportReporterUser, AdminSupportReporterServiceAccount, AdminSupportReporterDevMode:
		return true
	default:
		return false
	}
}

func IsValidAdminSupportStatusTransition(from, to string) bool {
	switch from {
	case AdminSupportStatusOpen:
		return to == AdminSupportStatusAcknowledged || to == AdminSupportStatusResolved
	case AdminSupportStatusAcknowledged:
		return to == AdminSupportStatusResolved
	case AdminSupportStatusResolved:
		return to == AdminSupportStatusOpen
	default:
		return false
	}
}

func normalizeAdminSupportTimestamp(ts time.Time) time.Time {
	if ts.IsZero() {
		ts = time.Now()
	}
	return ts.UTC().Truncate(time.Microsecond)
}

func nullableAdminSupportRef(value string) any {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return trimmed
}

const adminSupportListColumns = `
	id, category, severity, source, status,
	COALESCE(status_updated_by, ''), status_updated_at,
	delivery_status, delivery_attempts, COALESCE(delivery_error, ''),
	reporter_type, COALESCE(reporter_id, ''), COALESCE(reporter_subject, ''),
	COALESCE(reporter_display_name, ''), COALESCE(reporter_email, ''),
	COALESCE(reporter_contact_note, ''),
	COALESCE(project_id, ''), COALESCE(test_id, ''), COALESCE(script_id, ''),
	COALESCE(page_route, ''), title, description,
	COALESCE(idempotency_key_hash, ''), COALESCE(idempotency_request_hash, ''),
	created_at, updated_at`

func scanAdminSupportRequest(scanner interface{ Scan(...any) error }, includeBundle bool) (AdminSupportRequest, error) {
	var item AdminSupportRequest
	var statusUpdatedAt sql.NullTime
	dest := []any{
		&item.ID, &item.Category, &item.Severity, &item.Source, &item.Status,
		&item.StatusUpdatedBy, &statusUpdatedAt,
		&item.DeliveryStatus, &item.DeliveryAttempts, &item.DeliveryError,
		&item.ReporterType, &item.ReporterID, &item.ReporterSubject,
		&item.ReporterDisplayName, &item.ReporterEmail,
		&item.ReporterContactNote,
		&item.ProjectID, &item.TestID, &item.ScriptID,
		&item.PageRoute, &item.Title, &item.Description,
		&item.IdempotencyKeyHash, &item.IdempotencyRequestHash,
		&item.CreatedAt, &item.UpdatedAt,
	}
	if includeBundle {
		dest = append(dest, &item.DiagnosticBundleJSON)
	}
	if err := scanner.Scan(dest...); err != nil {
		return AdminSupportRequest{}, err
	}
	if statusUpdatedAt.Valid {
		ts := statusUpdatedAt.Time.UTC()
		item.StatusUpdatedAt = &ts
	}
	item.CreatedAt = item.CreatedAt.UTC()
	item.UpdatedAt = item.UpdatedAt.UTC()
	return item, nil
}

func (s *SQLiteStore) CreateAdminSupportRequest(ctx context.Context, req *AdminSupportRequest) error {
	_, created, err := s.CreateOrGetAdminSupportRequest(ctx, req)
	if err != nil {
		return err
	}
	if !created {
		return ErrAdminSupportIdempotencyConflict
	}
	return nil
}

func (s *SQLiteStore) CreateOrGetAdminSupportRequest(ctx context.Context, req *AdminSupportRequest) (*AdminSupportRequest, bool, error) {
	if req == nil {
		return nil, false, errors.New("admin support request is required")
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		return nil, false, errors.New("admin support request id is required")
	}
	req.IdempotencyKeyHash = strings.TrimSpace(req.IdempotencyKeyHash)
	req.IdempotencyRequestHash = strings.TrimSpace(req.IdempotencyRequestHash)
	if (req.IdempotencyKeyHash == "") != (req.IdempotencyRequestHash == "") {
		return nil, false, errors.New("admin support idempotency_key_hash and idempotency_request_hash must be set together")
	}
	if !IsValidAdminSupportCategory(req.Category) {
		return nil, false, fmt.Errorf("invalid admin support category %q", req.Category)
	}
	if !IsValidAdminSupportSeverity(req.Severity) {
		return nil, false, fmt.Errorf("invalid admin support severity %q", req.Severity)
	}
	if !IsValidAdminSupportSource(req.Source) {
		return nil, false, fmt.Errorf("invalid admin support source %q", req.Source)
	}
	if req.Status == "" {
		req.Status = AdminSupportStatusOpen
	}
	if !IsValidAdminSupportStatus(req.Status) {
		return nil, false, fmt.Errorf("invalid admin support status %q", req.Status)
	}
	if req.DeliveryStatus == "" {
		req.DeliveryStatus = AdminSupportDeliveryPending
	}
	if !IsValidAdminSupportDeliveryStatus(req.DeliveryStatus) {
		return nil, false, fmt.Errorf("invalid admin support delivery status %q", req.DeliveryStatus)
	}
	if !IsValidAdminSupportReporterType(req.ReporterType) {
		return nil, false, fmt.Errorf("invalid admin support reporter type %q", req.ReporterType)
	}
	if strings.TrimSpace(req.Title) == "" {
		return nil, false, errors.New("admin support request title is required")
	}
	if strings.TrimSpace(req.Description) == "" {
		return nil, false, errors.New("admin support request description is required")
	}
	if req.DiagnosticBundleJSON == "" {
		req.DiagnosticBundleJSON = "{}"
	}
	if len(req.DiagnosticBundleJSON) > maxAdminSupportDiagnosticBundleBytes {
		return nil, false, fmt.Errorf("admin support diagnostic bundle exceeds %d byte limit", maxAdminSupportDiagnosticBundleBytes)
	}

	now := normalizeAdminSupportTimestamp(req.CreatedAt)
	req.CreatedAt = now
	if req.UpdatedAt.IsZero() {
		req.UpdatedAt = now
	} else {
		req.UpdatedAt = normalizeAdminSupportTimestamp(req.UpdatedAt)
	}
	var statusUpdatedAt any
	if req.StatusUpdatedAt != nil && !req.StatusUpdatedAt.IsZero() {
		normalized := normalizeAdminSupportTimestamp(*req.StatusUpdatedAt)
		req.StatusUpdatedAt = &normalized
		statusUpdatedAt = normalized
	}

	const baseInsertSQL = `INSERT INTO admin_support_requests (
		id, category, severity, source, status,
		status_updated_by, status_updated_at,
		delivery_status, delivery_attempts, delivery_error,
		reporter_type, reporter_id, reporter_subject,
		reporter_display_name, reporter_email, reporter_contact_note,
		project_id, test_id, script_id,
		page_route, title, description, diagnostic_bundle_json,
		idempotency_key_hash, idempotency_request_hash,
		created_at, updated_at
	) VALUES (
		?, ?, ?, ?, ?,
		?, ?,
		?, ?, ?,
		?, ?, ?,
		?, ?, ?,
		(SELECT id FROM projects WHERE id = ?),
		(SELECT id FROM tests WHERE id = ?),
		(SELECT id FROM scripts WHERE id = ?),
		?, ?, ?, ?,
		?, ?,
		?, ?
	)`
	insertArgs := []any{
		req.ID, req.Category, req.Severity, req.Source, req.Status,
		req.StatusUpdatedBy, statusUpdatedAt,
		req.DeliveryStatus, req.DeliveryAttempts, req.DeliveryError,
		req.ReporterType, req.ReporterID, req.ReporterSubject,
		req.ReporterDisplayName, req.ReporterEmail, req.ReporterContactNote,
		nullableAdminSupportRef(req.ProjectID), nullableAdminSupportRef(req.TestID), nullableAdminSupportRef(req.ScriptID),
		req.PageRoute, req.Title, req.Description, req.DiagnosticBundleJSON,
		nullableAdminSupportRef(req.IdempotencyKeyHash), req.IdempotencyRequestHash,
		req.CreatedAt, req.UpdatedAt,
	}

	if req.IdempotencyKeyHash == "" {
		if _, err := s.db.ExecContext(ctx, baseInsertSQL, insertArgs...); err != nil {
			return nil, false, err
		}
		stored, err := s.GetAdminSupportRequest(ctx, req.ID)
		if err != nil {
			return nil, false, err
		}
		return stored, true, nil
	}

	for attempt := 0; attempt < 2; attempt++ {
		res, err := s.db.ExecContext(ctx, baseInsertSQL+` ON CONFLICT DO NOTHING`, insertArgs...)
		if err != nil {
			return nil, false, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return nil, false, err
		}
		if affected == 1 {
			stored, err := s.GetAdminSupportRequest(ctx, req.ID)
			if err != nil {
				return nil, false, err
			}
			return stored, true, nil
		}
		existing, err := s.GetAdminSupportRequestByIdempotencyKey(ctx, req.IdempotencyKeyHash)
		if errors.Is(err, ErrAdminSupportRequestNotFound) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if existing.IdempotencyRequestHash != req.IdempotencyRequestHash {
			return nil, false, ErrAdminSupportIdempotencyConflict
		}
		return existing, false, nil
	}
	return nil, false, errors.New("admin support request insert conflicted without matching idempotency key")
}

func (s *SQLiteStore) GetAdminSupportRequestByIdempotencyKey(ctx context.Context, keyHash string) (*AdminSupportRequest, error) {
	keyHash = strings.TrimSpace(keyHash)
	if keyHash == "" {
		return nil, ErrAdminSupportRequestNotFound
	}
	query := `SELECT ` + adminSupportListColumns + `, COALESCE(diagnostic_bundle_json, '{}')
		FROM admin_support_requests WHERE idempotency_key_hash = ?`
	item, err := scanAdminSupportRequest(s.db.QueryRowContext(ctx, query, keyHash), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAdminSupportRequestNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *SQLiteStore) GetAdminSupportRequest(ctx context.Context, id string) (*AdminSupportRequest, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrAdminSupportRequestNotFound
	}
	query := `SELECT ` + adminSupportListColumns + `, COALESCE(diagnostic_bundle_json, '{}')
		FROM admin_support_requests WHERE id = ?`
	item, err := scanAdminSupportRequest(s.db.QueryRowContext(ctx, query, id), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAdminSupportRequestNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *SQLiteStore) ListAdminSupportRequests(ctx context.Context, filter AdminSupportRequestFilter) ([]AdminSupportRequest, int, error) {
	var conditions []string
	var args []any

	if status := strings.TrimSpace(filter.Status); status != "" {
		if !IsValidAdminSupportStatus(status) {
			return nil, 0, fmt.Errorf("invalid admin support status filter %q", status)
		}
		conditions = append(conditions, `status = ?`)
		args = append(args, status)
	}
	if deliveryStatus := strings.TrimSpace(filter.DeliveryStatus); deliveryStatus != "" {
		if !IsValidAdminSupportDeliveryStatus(deliveryStatus) {
			return nil, 0, fmt.Errorf("invalid admin support delivery_status filter %q", deliveryStatus)
		}
		conditions = append(conditions, `delivery_status = ?`)
		args = append(args, deliveryStatus)
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " WHERE " + strings.Join(conditions, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_support_requests`+whereClause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	query := `SELECT ` + adminSupportListColumns + ` FROM admin_support_requests` + whereClause +
		` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	pageArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, query, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]AdminSupportRequest, 0)
	for rows.Next() {
		item, scanErr := scanAdminSupportRequest(rows, false)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *SQLiteStore) ClaimAdminSupportRequestDeliveryAttempt(ctx context.Context, id string, expectedAttempts int, stalePendingBefore, now time.Time) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" || expectedAttempts < 0 {
		return false, nil
	}
	nowNorm := normalizeAdminSupportTimestamp(now)
	staleNorm := normalizeAdminSupportTimestamp(stalePendingBefore)

	query := `UPDATE admin_support_requests
		SET delivery_attempts = delivery_attempts + 1,
		    delivery_status = ?,
		    updated_at = ?
		WHERE id = ?
		  AND delivery_attempts = ?
		  AND (
		      delivery_status IN ` + adminSupportFailedDeliveryIn + `
		      OR (delivery_status IN ` + adminSupportPendingDeliveryIn + ` AND (? = 0 OR updated_at <= ?))
		  )`
	args := joinArgs(
		[]any{AdminSupportDeliveryPending, nowNorm, id, expectedAttempts},
		adminSupportFailedDeliveryArgs,
		adminSupportPendingDeliveryArgs,
		[]any{expectedAttempts, staleNorm},
	)
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	return affected == 1, err
}

func (s *SQLiteStore) CompleteAdminSupportRequestDeliveryAttempt(ctx context.Context, id string, attempts int, deliveryStatus, deliveryError string, updatedAt time.Time) error {
	id = strings.TrimSpace(id)
	if id == "" || attempts <= 0 {
		return errors.New("admin support request id and positive attempts are required")
	}
	if !IsValidAdminSupportDeliveryStatus(deliveryStatus) {
		return fmt.Errorf("invalid admin support delivery status %q", deliveryStatus)
	}
	updatedNorm := normalizeAdminSupportTimestamp(updatedAt)
	_, err := s.db.ExecContext(ctx, `UPDATE admin_support_requests
		SET delivery_status = ?,
		    delivery_error = ?,
		    updated_at = ?
		WHERE id = ?
		  AND delivery_attempts = ?`,
		deliveryStatus, deliveryError, updatedNorm, id, attempts,
	)
	return err
}

func (s *SQLiteStore) UpdateAdminSupportRequestStatusCAS(ctx context.Context, id, expectedStatus, nextStatus, updatedBy string, now time.Time) (*AdminSupportRequest, bool, error) {
	id = strings.TrimSpace(id)
	expectedStatus = strings.TrimSpace(expectedStatus)
	nextStatus = strings.TrimSpace(nextStatus)
	updatedBy = strings.TrimSpace(updatedBy)

	if id == "" {
		return nil, false, ErrAdminSupportRequestNotFound
	}
	if !IsValidAdminSupportStatus(expectedStatus) || !IsValidAdminSupportStatus(nextStatus) || !IsValidAdminSupportStatusTransition(expectedStatus, nextStatus) {
		return nil, false, ErrInvalidAdminSupportTransition
	}
	nowNorm := normalizeAdminSupportTimestamp(now)

	res, err := s.db.ExecContext(ctx, `UPDATE admin_support_requests
		SET status = ?,
		    status_updated_by = ?,
		    status_updated_at = ?,
		    updated_at = ?
		WHERE id = ?
		  AND status = ?`,
		nextStatus, updatedBy, nowNorm, nowNorm, id, expectedStatus,
	)
	if err != nil {
		return nil, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	current, getErr := s.GetAdminSupportRequest(ctx, id)
	if getErr != nil {
		return nil, false, getErr
	}
	return current, affected == 1, nil
}

func (s *SQLiteStore) PruneAdminSupportRequests(ctx context.Context, resolvedOlderThan time.Time, maxRetained int) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var totalDeleted int64
	if !resolvedOlderThan.IsZero() {
		cutoff := normalizeAdminSupportTimestamp(resolvedOlderThan)
		ageQuery := `DELETE FROM admin_support_requests
			WHERE status IN ` + adminSupportResolvedIn + `
			  AND COALESCE(status_updated_at, updated_at) < ?`
		res, execErr := tx.ExecContext(ctx, ageQuery, joinArgs(adminSupportResolvedArgs, []any{cutoff})...)
		if execErr != nil {
			return 0, execErr
		}
		removed, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return 0, rowsErr
		}
		totalDeleted += removed
	}

	if maxRetained > 0 {
		var remaining int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_support_requests`).Scan(&remaining); err != nil {
			return 0, err
		}
		if excess := remaining - maxRetained; excess > 0 {
			capQuery := `DELETE FROM admin_support_requests
				WHERE id IN (
					SELECT id FROM admin_support_requests
					ORDER BY CASE WHEN status IN ` + adminSupportResolvedIn + ` THEN 0 ELSE 1 END ASC,
					         created_at ASC,
					         id ASC
					LIMIT ?
				)`
			res, execErr := tx.ExecContext(ctx, capQuery, joinArgs(adminSupportResolvedArgs, []any{excess})...)
			if execErr != nil {
				return 0, execErr
			}
			removed, rowsErr := res.RowsAffected()
			if rowsErr != nil {
				return 0, rowsErr
			}
			totalDeleted += removed
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return totalDeleted, nil
}
