package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

func getArchiveFinalizationJobTx(tx *storeTx, testID string) (*ArchiveFinalizationJob, error) {
	var (
		job              ArchiveFinalizationJob
		recordJSON       string
		persistArtifacts int
	)
	err := tx.QueryRow(`SELECT test_id, project_id, archive_record_json,
		persist_artifacts, generation, COALESCE(intent_token, ''), COALESCE(refresh_token, ''), attempts, COALESCE(last_error, ''), created_at, updated_at, COALESCE(prepared_manifest_json, '')
		FROM archive_finalization_jobs WHERE test_id = ?`, strings.TrimSpace(testID)).Scan(
		&job.TestID, &job.ProjectID, &recordJSON, &persistArtifacts, &job.Generation, &job.IntentToken, &job.RefreshToken, &job.Attempts,
		&job.LastError, &job.CreatedAt, &job.UpdatedAt, &job.PreparedManifestJSON,
	)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(recordJSON), &job.ArchiveRecord); err != nil {
		return nil, fmt.Errorf("decode archive finalization record for %s: %w", job.TestID, err)
	}
	job.PersistArtifacts = persistArtifacts != 0
	return &job, nil
}

func listProjectArchiveFinalizationJobsTx(tx *storeTx, projectID string) ([]*ArchiveFinalizationJob, error) {
	rows, err := tx.Query(`SELECT test_id, project_id, archive_record_json,
		persist_artifacts, generation, COALESCE(intent_token, ''), COALESCE(refresh_token, ''), attempts, COALESCE(last_error, ''), created_at, updated_at
		FROM archive_finalization_jobs WHERE project_id = ? ORDER BY test_id`, normalizeProjectID(projectID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make([]*ArchiveFinalizationJob, 0)
	for rows.Next() {
		var (
			job              ArchiveFinalizationJob
			recordJSON       string
			persistArtifacts int
		)
		if err := rows.Scan(
			&job.TestID, &job.ProjectID, &recordJSON, &persistArtifacts, &job.Generation, &job.IntentToken, &job.RefreshToken, &job.Attempts,
			&job.LastError, &job.CreatedAt, &job.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(recordJSON), &job.ArchiveRecord); err != nil {
			return nil, fmt.Errorf("decode archive finalization record for %s: %w", job.TestID, err)
		}
		job.PersistArtifacts = persistArtifacts != 0
		jobs = append(jobs, &job)
	}
	return jobs, rows.Err()
}

func (s *SQLiteStore) SaveArchiveFinalizationJob(job *ArchiveFinalizationJob) error {
	if job == nil {
		return errors.New("archive finalization job is nil")
	}
	job.TestID = strings.TrimSpace(job.TestID)
	if job.TestID == "" {
		return errors.New("archive finalization test id is required")
	}
	if strings.TrimSpace(job.ArchiveRecord.TestID) == "" {
		job.ArchiveRecord.TestID = job.TestID
	}
	if job.ArchiveRecord.TestID != job.TestID {
		return fmt.Errorf("archive finalization record test id %q does not match job %q", job.ArchiveRecord.TestID, job.TestID)
	}
	job.ProjectID = normalizeProjectID(job.ProjectID)
	job.IntentToken = uuid.NewString()
	now := time.Now().UTC()
	if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	}
	job.UpdatedAt = now
	recordJSON, err := json.Marshal(job.ArchiveRecord)
	if err != nil {
		return fmt.Errorf("encode archive finalization record: %w", err)
	}
	persistArtifacts := 0
	if job.PersistArtifacts {
		persistArtifacts = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The job's project before the run row: DeleteProject locks the project,
	// then every run.
	if err := keyShareOwningProjectFirst(tx, job.ProjectID); err != nil {
		return err
	}
	projectQuery := `SELECT project_id FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		projectQuery += ` FOR UPDATE`
	}
	var durableProjectID string
	if err := tx.QueryRow(projectQuery, job.TestID).Scan(&durableProjectID); err != nil {
		return err
	}
	if normalizeProjectID(durableProjectID) != job.ProjectID {
		return fmt.Errorf("archive finalization project %q does not match durable test project %q", job.ProjectID, durableProjectID)
	}
	var cleanupExists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM archive_cleanup_jobs WHERE test_id = ?`, job.TestID).Scan(&cleanupExists); err != nil {
		return err
	}
	if cleanupExists != 0 {
		return ErrArchiveCleanupPending
	}
	err = tx.QueryRow(`INSERT INTO archive_finalization_jobs (
		test_id, project_id, archive_record_json, persist_artifacts, generation, intent_token, refresh_token, attempts, last_error, created_at, updated_at
	) VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(test_id) DO UPDATE SET
		project_id=excluded.project_id,
		archive_record_json=excluded.archive_record_json,
		persist_artifacts=excluded.persist_artifacts,
		generation=archive_finalization_jobs.generation + 1,
		intent_token=excluded.intent_token,
		refresh_token=excluded.refresh_token,
		prepared_manifest_json='',
		updated_at=excluded.updated_at
	RETURNING generation, intent_token, created_at, updated_at`,
		job.TestID, job.ProjectID, string(recordJSON), persistArtifacts, job.IntentToken, strings.TrimSpace(job.RefreshToken), job.Attempts,
		strings.TrimSpace(job.LastError), job.CreatedAt, job.UpdatedAt,
	).Scan(&job.Generation, &job.IntentToken, &job.CreatedAt, &job.UpdatedAt)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE run_archive_collection_intents SET resolved = 1 WHERE test_id = ?`, job.TestID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM run_archive_failures WHERE test_id = ?`, job.TestID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	job.PreparedManifestJSON = ""
	return nil
}

// SaveArchiveFinalizationJobIfOrphan is the create-only startup-recovery path.
// The durable test row is locked on PostgreSQL, and catalog/job absence is
// checked in the same transaction, so an orphan scan cannot overwrite a newer
// note refresh or resurrect publication after test deletion.
func (s *SQLiteStore) SaveArchiveFinalizationJobIfOrphan(job *ArchiveFinalizationJob) (bool, error) {
	_, created, err := s.saveArchiveFinalizationJobIfOrphanWithHold(job, time.Time{}, "", "", "")
	return created, err
}

// SaveArchiveFinalizationJobIfOrphanIfLeaseHeld atomically creates a create-only
// archive finalization intent only while the caller holds the execution lease
// owning the test row (SO-31).
func (s *SQLiteStore) SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job *ArchiveFinalizationJob, lease, owner string) (held bool, created bool, err error) {
	lease = strings.TrimSpace(lease)
	owner = strings.TrimSpace(owner)
	if lease == "" || owner == "" {
		return false, false, errors.New("execution lease and owner are required")
	}
	return s.saveArchiveFinalizationJobIfOrphanWithHold(job, time.Time{}, "", lease, owner)
}

// SaveArchiveFinalizationJobIfOrphanForRun atomically binds recovery to the
// terminal incarnation inspected by the caller and the current execution lease.
func (s *SQLiteStore) SaveArchiveFinalizationJobIfOrphanForRun(job *ArchiveFinalizationJob, requestedAt time.Time, status, lease, owner string) (bool, error) {
	if job == nil || requestedAt.IsZero() || job.ArchiveRecord.CreatedAt.IsZero() || job.ArchiveRecord.CompletedAt.IsZero() || (status != "COMPLETE" && status != "FAILED" && status != "ABORTED") || (lease == "") != (owner == "") {
		return false, errors.New("invalid orphan recovery identity")
	}
	_, created, err := s.saveArchiveFinalizationJobIfOrphanWithHold(job, requestedAt, status, lease, owner)
	return created, err
}

func (s *SQLiteStore) saveArchiveFinalizationJobIfOrphanWithHold(job *ArchiveFinalizationJob, requestedAt time.Time, status, lease, owner string) (bool, bool, error) {
	if job == nil {
		return false, false, errors.New("archive finalization job is nil")
	}
	job.TestID = strings.TrimSpace(job.TestID)
	if job.TestID == "" {
		return false, false, errors.New("archive finalization test id is required")
	}
	if strings.TrimSpace(job.ArchiveRecord.TestID) == "" {
		job.ArchiveRecord.TestID = job.TestID
	}
	if job.ArchiveRecord.TestID != job.TestID {
		return false, false, fmt.Errorf("archive finalization record test id %q does not match job %q", job.ArchiveRecord.TestID, job.TestID)
	}
	job.ProjectID = normalizeProjectID(job.ProjectID)
	intentToken := uuid.NewString()
	// Recovery may prepare a replacement manifest (a failed-over archive at the
	// durable end time). It is committed with the job, never written to the
	// source before this fence, and restored by finalization.
	if job.PreparedManifestJSON != "" {
		if err := validatePreparedArchiveManifest(job.TestID, &job.ArchiveRecord, job.PreparedManifestJSON); err != nil {
			return false, false, err
		}
	}
	recordJSON, err := json.Marshal(job.ArchiveRecord)
	if err != nil {
		return false, false, fmt.Errorf("encode archive finalization record: %w", err)
	}
	now := time.Now().UTC()
	if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	}
	job.UpdatedAt = now
	persistArtifacts := 0
	if job.PersistArtifacts {
		persistArtifacts = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if lease != "" {
		slot, slotErr := resolveFencedExecutionSlot(lease)
		if slotErr != nil {
			return false, false, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, lease, owner)
		if err != nil || !held {
			return false, false, err
		}
	}
	if err := keyShareOwningProjectFirst(tx, job.ProjectID); err != nil {
		return false, false, err
	}
	projectQuery := `SELECT project_id, start_time, end_time, status, COALESCE(initial_provenance_json, ''), COALESCE(execution_generation, 0), execution_slot, COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		projectQuery += ` FOR UPDATE`
	}
	var projectID, durableStatus, initialProvenance, durablePlacementState string
	var durableStart time.Time
	var durableEnd sql.NullTime
	var durableExecutionGeneration uint64
	var currentSlot int
	if err := tx.QueryRow(projectQuery, job.TestID).Scan(&projectID, &durableStart, &durableEnd, &durableStatus, &initialProvenance, &durableExecutionGeneration, &currentSlot, &durablePlacementState); err != nil {
		if status != "" && errors.Is(err, sql.ErrNoRows) {
			return lease != "", false, nil
		}
		return false, false, err
	}
	// The primary's initial job on a worker row whose term has ended adopts
	// the row onto slot 0 with the insert (SO-30).
	adoptWorkerRow := false
	if expectedSlot != nil {
		if *expectedSlot >= 1 {
			if currentSlot != *expectedSlot || (durablePlacementState != "in_window" && (durablePlacementState != "completed" || strings.TrimSpace(job.RefreshToken) != "")) {
				return false, false, nil
			}
		} else if currentSlot != 0 {
			adoptWorkerRow = currentSlot >= 1 && strings.TrimSpace(job.RefreshToken) == ""
			if durablePlacementState == "completed" {
				if strings.TrimSpace(job.RefreshToken) == "" && currentSlot >= 1 {
					workerLease, leaseErr := ExecutionLeaseNameForSlot(currentSlot)
					if leaseErr != nil || workerLease == "" {
						return false, false, leaseErr
					}
					workerEnded, endedErr := workerSlotTermEndedInTx(tx, workerLease)
					if endedErr != nil {
						return false, false, endedErr
					}
					if !workerEnded {
						return false, false, nil
					}
				}
			} else if strings.TrimSpace(job.RefreshToken) == "" && durablePlacementState == "in_window" && currentSlot >= 1 {
				workerLease, leaseErr := ExecutionLeaseNameForSlot(currentSlot)
				if leaseErr != nil || workerLease == "" {
					return false, false, leaseErr
				}
				workerEnded, endedErr := workerSlotTermEndedInTx(tx, workerLease)
				if endedErr != nil {
					return false, false, endedErr
				}
				if !workerEnded {
					return false, false, nil
				}
			} else {
				return false, false, nil
			}
		}
	}
	if status != "" {
		incarnation, err := testRunIncarnationJSON(initialProvenance)
		if err != nil {
			return false, false, err
		}
		if !durableEnd.Valid || durableStatus != status ||
			!archiveIdentityTimestampEqual(s.db.dialect, durableStart, requestedAt) ||
			incarnation != job.ArchiveRecord.RunIncarnation ||
			durableExecutionGeneration != job.ArchiveRecord.ExecutionGeneration ||
			!archiveIdentityTimestampEqual(s.db.dialect, durableEnd.Time, job.ArchiveRecord.CompletedAt) {
			return lease != "", false, nil
		}
	}
	if normalizeProjectID(projectID) != job.ProjectID {
		return false, false, fmt.Errorf("archive finalization project %q does not match durable test project %q", job.ProjectID, projectID)
	}
	// Re-verify lease after acquiring the run row lock before checking duplicate/existing state.
	if lease != "" {
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, lease, owner)
		if err != nil || !held {
			return false, false, err
		}
	}
	var cleanupExists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM archive_cleanup_jobs WHERE test_id = ?`, job.TestID).Scan(&cleanupExists); err != nil {
		return false, false, err
	}
	if cleanupExists != 0 {
		return true, false, nil
	}
	var catalogExists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM run_archives WHERE test_id = ?`, job.TestID).Scan(&catalogExists); err != nil {
		return false, false, err
	}
	if catalogExists != 0 {
		return true, false, nil
	}
	// Publication/retention permanently resolves collection. A leftover source
	// must never recreate work after its catalog and cleanup records disappear.
	var resolved int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM run_archive_collection_intents WHERE test_id = ? AND resolved = 1`, job.TestID).Scan(&resolved); err != nil {
		return false, false, err
	}
	if resolved != 0 {
		return true, false, nil
	}
	result, err := tx.Exec(`INSERT INTO archive_finalization_jobs (
		test_id, project_id, archive_record_json, persist_artifacts, generation, intent_token, refresh_token, attempts, last_error, prepared_manifest_json, created_at, updated_at
	) VALUES (?, ?, ?, ?, 1, ?, ?, 0, NULL, ?, ?, ?)
	ON CONFLICT(test_id) DO NOTHING`, job.TestID, job.ProjectID, string(recordJSON), persistArtifacts, intentToken, strings.TrimSpace(job.RefreshToken), job.PreparedManifestJSON, job.CreatedAt, job.UpdatedAt)
	if err != nil {
		return false, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if affected > 0 {
		if adoptWorkerRow {
			adopted, err := adoptWorkerArchiveRowToPrimaryTx(tx, job.TestID, currentSlot)
			if err != nil {
				return false, false, err
			}
			if !adopted {
				// Not terminal: nothing to adopt, and no job (rolled back).
				return true, false, nil
			}
		}
		if _, err := tx.Exec(`UPDATE run_archive_collection_intents SET resolved = 1 WHERE test_id = ?`, job.TestID); err != nil {
			return false, false, err
		}
		if _, err := tx.Exec(`DELETE FROM run_archive_failures WHERE test_id = ?`, job.TestID); err != nil {
			return false, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	if affected > 0 {
		job.IntentToken = intentToken
		job.Generation = 1
	}
	return true, affected > 0, nil
}

func (s *SQLiteStore) GetArchiveFinalizationJob(testID string) (*ArchiveFinalizationJob, error) {
	return s.GetArchiveFinalizationJobContext(context.Background(), testID)
}

// GetArchiveFinalizationJobContext includes database pool waits in the caller deadline.
func (s *SQLiteStore) GetArchiveFinalizationJobContext(ctx context.Context, testID string) (*ArchiveFinalizationJob, error) {
	var (
		job              ArchiveFinalizationJob
		recordJSON       string
		persistArtifacts int
	)
	err := s.db.QueryRowContext(ctx, `SELECT test_id, project_id, archive_record_json,
		persist_artifacts, generation, COALESCE(intent_token, ''), COALESCE(refresh_token, ''), attempts, COALESCE(last_error, ''), created_at, updated_at, COALESCE(prepared_manifest_json, '')
		FROM archive_finalization_jobs WHERE test_id = ?`, strings.TrimSpace(testID)).Scan(
		&job.TestID, &job.ProjectID, &recordJSON, &persistArtifacts, &job.Generation, &job.IntentToken, &job.RefreshToken, &job.Attempts,
		&job.LastError, &job.CreatedAt, &job.UpdatedAt, &job.PreparedManifestJSON,
	)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(recordJSON), &job.ArchiveRecord); err != nil {
		return nil, fmt.Errorf("decode archive finalization record for %s: %w", job.TestID, err)
	}
	job.PersistArtifacts = persistArtifacts != 0
	return &job, nil
}

func (s *SQLiteStore) ListArchiveFinalizationJobs(limit int) ([]*ArchiveFinalizationJob, error) {
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	rows, err := s.db.Query(`SELECT test_id, project_id, archive_record_json,
		persist_artifacts, generation, COALESCE(intent_token, ''), COALESCE(refresh_token, ''), attempts, COALESCE(last_error, ''), created_at, updated_at
		FROM archive_finalization_jobs ORDER BY updated_at ASC, test_id ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make([]*ArchiveFinalizationJob, 0)
	for rows.Next() {
		var (
			job              ArchiveFinalizationJob
			recordJSON       string
			persistArtifacts int
		)
		if err := rows.Scan(
			&job.TestID, &job.ProjectID, &recordJSON, &persistArtifacts, &job.Generation, &job.IntentToken, &job.RefreshToken, &job.Attempts,
			&job.LastError, &job.CreatedAt, &job.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(recordJSON), &job.ArchiveRecord); err != nil {
			return nil, fmt.Errorf("decode archive finalization record for %s: %w", job.TestID, err)
		}
		job.PersistArtifacts = persistArtifacts != 0
		jobs = append(jobs, &job)
	}
	return jobs, rows.Err()
}

// MarkArchiveFinalizationJobFailed preserves the legacy storage API while
// resolving the current token first; the conditional update still cannot
// annotate a replacement intent.
func (s *SQLiteStore) MarkArchiveFinalizationJobFailed(testID string, finalizationErr error, updatedAt time.Time) error {
	job, err := s.GetArchiveFinalizationJob(testID)
	if err != nil {
		return err
	}
	return s.MarkArchiveFinalizationJobFailedIfToken(testID, job.IntentToken, finalizationErr, updatedAt)
}

func (s *SQLiteStore) MarkArchiveFinalizationJobFailedIfToken(testID string, intentToken string, finalizationErr error, updatedAt time.Time) error {
	_, err := s.markArchiveFinalizationJobFailedIfTokenInternal(testID, intentToken, finalizationErr, updatedAt, "", "")
	return err
}

// MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld annotates a failed
// archive finalization attempt only while the caller holds the active
// execution lease (SO-31).
func (s *SQLiteStore) MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(testID, intentToken string, finalizationErr error, updatedAt time.Time, leaseName, leaseOwner string) (bool, error) {
	leaseName = strings.TrimSpace(leaseName)
	leaseOwner = strings.TrimSpace(leaseOwner)
	if leaseName == "" || leaseOwner == "" {
		return false, errors.New("execution lease and owner are required")
	}
	return s.markArchiveFinalizationJobFailedIfTokenInternal(testID, intentToken, finalizationErr, updatedAt, leaseName, leaseOwner)
}

func (s *SQLiteStore) markArchiveFinalizationJobFailedIfTokenInternal(testID, intentToken string, finalizationErr error, updatedAt time.Time, leaseName, leaseOwner string) (bool, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return false, errors.New("archive finalization test id is required")
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	lastError := ""
	if finalizationErr != nil {
		lastError = finalizationErr.Error()
		if len(lastError) > 4096 {
			lastError = lastError[:4096]
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwner)
		if err != nil || !held {
			return false, err
		}
		// Only the slot that owns the job may annotate it (SO-31): another
		// slot's failed or refused attempt must not spend the owner's retry
		// budget. The ownership rule is the one completion applies, but an
		// annotation never adopts a worker's job (round 3, L2): it can follow
		// an attempt that failed before the primary's finalization gate, whose
		// fence headroom past the worker's expiry an ended term alone does not
		// prove (a rebind ends a term at its expiry). The gate moves an adopted
		// run onto slot 0 first (AdoptWorkerArchiveRunIfLeaseHeld), so an
		// annotation after it finds the run the primary's.
		owned, err := archiveFinalizationJobOwnedBySlotTx(tx, s.db.dialect, testID, slot, false)
		if err != nil {
			return false, err
		}
		if !owned {
			return true, nil
		}
	}
	result, err := tx.Exec(`UPDATE archive_finalization_jobs
		SET attempts = attempts + 1, last_error = ?, updated_at = ? WHERE test_id = ? AND COALESCE(intent_token, '') = ?`,
		lastError, updatedAt.UTC(), testID, strings.TrimSpace(intentToken))
	if err != nil {
		return leaseName != "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return leaseName != "", err
	}
	if affected == 0 {
		return true, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// archiveFinalizationJobOwnedBySlotTx reports whether execution slot owns the
// archive finalization job of testID, by the rule completeArchiveFinalization
// applies: a worker owns its own row's initial job while the row is in its
// window or closed, and refresh jobs only in the window; the primary owns its
// own rows, refresh jobs on closed worker rows, and, with adopt, initial jobs
// on terminal worker rows whose slot term has ended, which it adopts here: the
// row moves to slot 0 in the caller's transaction
// (adoptWorkerArchiveRowToPrimaryTx), so the caller must commit only with its
// own write. Without adopt such a job is not the primary's yet. A missing job
// is reported as owned so the caller's token-conditional write reports it
// missing.
func archiveFinalizationJobOwnedBySlotTx(tx *storeTx, dialect storeDialect, testID string, slot int, adopt bool) (bool, error) {
	var refreshToken string
	if err := tx.QueryRow(`SELECT COALESCE(refresh_token, '') FROM archive_finalization_jobs WHERE test_id = ?`, testID).Scan(&refreshToken); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, err
	}
	// Lock order as in completion: the run's project (key share) before the
	// test row.
	if err := keyShareRunProjectFirst(tx, testID); err != nil {
		return false, err
	}
	testQuery := `SELECT COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
	if dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
	}
	var currentSlot int
	var placementState string
	if err := tx.QueryRow(testQuery, testID).Scan(&currentSlot, &placementState); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return slot == 0, nil
		}
		return false, err
	}
	initial := strings.TrimSpace(refreshToken) == ""
	if slot >= 1 {
		return currentSlot == slot && (placementState == "in_window" || (placementState == "completed" && initial)), nil
	}
	if currentSlot == 0 || (placementState == "completed" && !initial) {
		return true, nil
	}
	if !adopt || !initial || currentSlot < 1 {
		return false, nil
	}
	workerLease, err := ExecutionLeaseNameForSlot(currentSlot)
	if err != nil || workerLease == "" {
		return false, err
	}
	ended, err := workerSlotTermEndedInTx(tx, workerLease)
	if err != nil || !ended {
		return false, err
	}
	return adoptWorkerArchiveRowToPrimaryTx(tx, testID, currentSlot)
}

func (s *SQLiteStore) DeleteArchiveFinalizationJob(testID string) error {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return errors.New("archive finalization test id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := deleteArchiveFinalizationJobTx(tx, s.db.dialect, testID, "", nil); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) DeleteArchiveFinalizationJobIfToken(testID string, intentToken string) (bool, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return false, errors.New("archive finalization test id is required")
	}
	intentToken = strings.TrimSpace(intentToken)
	if intentToken == "" {
		return false, errors.New("archive finalization intent token is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	deleted, err := deleteArchiveFinalizationJobTx(tx, s.db.dialect, testID, intentToken, nil)
	if err != nil || !deleted {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// DeleteArchiveFinalizationJobIfLeaseHeld cancels/deletes an initial or
// refresh finalization job under execution-slot fencing and closes the run's
// placement window if deleting an initial job leaves zero pending archive work.
func (s *SQLiteStore) DeleteArchiveFinalizationJobIfLeaseHeld(testID, intentToken, leaseName, leaseOwner string) (held bool, deleted bool, err error) {
	testID = strings.TrimSpace(testID)
	intentToken = strings.TrimSpace(intentToken)
	leaseName = strings.TrimSpace(leaseName)
	leaseOwner = strings.TrimSpace(leaseOwner)
	if testID == "" || leaseName == "" || leaseOwner == "" {
		return false, false, errors.New("test_id, leaseName, and leaseOwner are required")
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	held, err = schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwner)
	if err != nil || !held {
		return false, false, err
	}
	deleted, err = deleteArchiveFinalizationJobTx(tx, s.db.dialect, testID, intentToken, &slot)
	if err != nil {
		return false, false, err
	}
	if !deleted {
		return true, false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func deleteArchiveFinalizationJobTx(tx *storeTx, dialect storeDialect, testID, intentToken string, expectedSlot *int) (bool, error) {
	testQuery := `SELECT COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
	jobQuery := `SELECT COALESCE(refresh_token, ''), COALESCE(intent_token, '') FROM archive_finalization_jobs WHERE test_id = ?`
	if dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
		jobQuery += ` FOR UPDATE`
	}
	var (
		currentSlot    int
		placementState string
		testExists     = true
	)
	if err := tx.QueryRow(testQuery, testID).Scan(&currentSlot, &placementState); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			testExists = false
		} else {
			return false, err
		}
	}
	var refreshToken, currentToken string
	if err := tx.QueryRow(jobQuery, testID).Scan(&refreshToken, &currentToken); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if intentToken != "" && currentToken != intentToken {
		return false, nil
	}
	isInitial := strings.TrimSpace(refreshToken) == ""
	if expectedSlot != nil {
		if *expectedSlot >= 1 {
			if !testExists || !isInitial || currentSlot != *expectedSlot || placementState != "in_window" {
				return false, nil
			}
		} else if testExists && currentSlot >= 1 {
			if isInitial {
				// The primary removes a worker row's initial job only once the
				// slot's term has ended (SO-30), as for adoption.
				workerLease, leaseErr := ExecutionLeaseNameForSlot(currentSlot)
				if leaseErr != nil || workerLease == "" {
					return false, leaseErr
				}
				workerEnded, err := workerSlotTermEndedInTx(tx, workerLease)
				if err != nil {
					return false, err
				}
				if !workerEnded {
					return false, nil
				}
			} else if placementState != "completed" {
				return false, nil
			}
		}
	}
	delQuery := `DELETE FROM archive_finalization_jobs WHERE test_id = ?`
	delArgs := []any{testID}
	if intentToken != "" {
		delQuery += ` AND intent_token = ?`
		delArgs = append(delArgs, intentToken)
	}
	result, err := tx.Exec(delQuery, delArgs...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return false, err
	}
	if testExists && isInitial {
		if err := closeTestPlacementWindowIfArchiveDoneTx(tx, testID); err != nil {
			return false, err
		}
	}
	return true, nil
}

// UpdateArchiveFinalizationRecordIfToken persists the exact publication
// pointer and refreshed manifest trust anchor before object I/O starts. The
// opaque token makes this a compare-and-swap: a stale leader cannot redirect a
// replacement intent or restore an intent canceled by retention/deletion.
func (s *SQLiteStore) UpdateArchiveFinalizationRecordIfToken(testID string, intentToken string, record *RunArchiveRecord) (bool, error) {
	_, updated, err := s.updateArchiveFinalizationRecordIfTokenAndLease(testID, intentToken, record, nil, "", "")
	return updated, err
}

// UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld is
// UpdateArchiveFinalizationRecordIfToken fenced like the job's other writes
// (SO-31): the caller holds leaseName as leaseOwner, and that slot owns the job
// (archiveFinalizationJobOwnedBySlotTx). held is false when the lease is not
// held or another slot owns the job; then nothing is written.
func (s *SQLiteStore) UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(testID, intentToken string, record *RunArchiveRecord, leaseName, leaseOwner string) (held bool, updated bool, err error) {
	leaseName = strings.TrimSpace(leaseName)
	leaseOwner = strings.TrimSpace(leaseOwner)
	if leaseName == "" || leaseOwner == "" {
		return false, false, errors.New("execution lease and owner are required")
	}
	return s.updateArchiveFinalizationRecordIfTokenAndLease(testID, intentToken, record, nil, leaseName, leaseOwner)
}

func (s *SQLiteStore) updateArchiveFinalizationRecordIfToken(testID string, intentToken string, record *RunArchiveRecord, prepared *string) (bool, error) {
	_, updated, err := s.updateArchiveFinalizationRecordIfTokenAndLease(testID, intentToken, record, prepared, "", "")
	return updated, err
}

// updateArchiveFinalizationRecordIfTokenAndLease writes the job's record (and
// prepared manifest) under its token. With leaseName it is fenced by that
// lease and the job's slot ownership; held is always true without a lease.
func (s *SQLiteStore) updateArchiveFinalizationRecordIfTokenAndLease(testID string, intentToken string, record *RunArchiveRecord, prepared *string, leaseName, leaseOwner string) (held bool, updated bool, err error) {
	testID = strings.TrimSpace(testID)
	intentToken = strings.TrimSpace(intentToken)
	if testID == "" || intentToken == "" || record == nil {
		return false, false, errors.New("valid archive finalization record update is required")
	}
	if strings.TrimSpace(record.TestID) != testID {
		return false, false, fmt.Errorf("archive record test id %q does not match finalization %q", record.TestID, testID)
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return false, false, fmt.Errorf("encode archive finalization record: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, false, nil
		}
		leaseHeld, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwner)
		if err != nil || !leaseHeld {
			return false, false, err
		}
		owned, err := archiveFinalizationJobOwnedBySlotTx(tx, s.db.dialect, testID, slot, true)
		if err != nil || !owned {
			return false, false, err
		}
	}

	testQuery := `SELECT 1 FROM tests WHERE id = ?`
	jobQuery := `SELECT COALESCE(intent_token, ''), archive_record_json,
		CASE WHEN LENGTH(COALESCE(prepared_manifest_json, '')) > 0 THEN 1 ELSE 0 END
		FROM archive_finalization_jobs WHERE test_id = ?`
	if s.db.dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
		jobQuery += ` FOR UPDATE`
	}
	var exists int
	if err := tx.QueryRow(testQuery, testID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return true, false, nil
	} else if err != nil {
		return false, false, err
	}
	var currentToken, currentRecordJSON string
	var hasPrepared int
	if err := tx.QueryRow(jobQuery, testID).Scan(&currentToken, &currentRecordJSON, &hasPrepared); errors.Is(err, sql.ErrNoRows) {
		return true, false, nil
	} else if err != nil {
		return false, false, err
	}
	if currentToken != intentToken {
		return true, false, nil
	}
	if prepared == nil && hasPrepared != 0 {
		var currentRecord RunArchiveRecord
		if err := json.Unmarshal([]byte(currentRecordJSON), &currentRecord); err != nil {
			return false, false, fmt.Errorf("decode prepared archive record: %w", err)
		}
		// A late record-only write must not detach a committed recovery marker
		// from its digest. Advancing that digest requires another atomic prepare.
		if !strings.EqualFold(strings.TrimSpace(record.ManifestSHA256), strings.TrimSpace(currentRecord.ManifestSHA256)) {
			return false, false, errors.New("archive manifest changed after durable preparation")
		}
	}
	var cleanupExists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM archive_cleanup_jobs WHERE test_id = ?`, testID).Scan(&cleanupExists); err != nil {
		return false, false, err
	}
	if cleanupExists != 0 {
		return true, false, nil
	}
	var result sql.Result
	if prepared == nil {
		result, err = tx.Exec(`UPDATE archive_finalization_jobs
			SET archive_record_json = ?, updated_at = ?
			WHERE test_id = ? AND intent_token = ?`, string(encoded), time.Now().UTC(), testID, intentToken)
	} else {
		result, err = tx.Exec(`UPDATE archive_finalization_jobs
			SET archive_record_json = ?, prepared_manifest_json = ?, updated_at = ?
			WHERE test_id = ? AND intent_token = ?`, string(encoded), *prepared, time.Now().UTC(), testID, intentToken)
	}
	if err != nil {
		return false, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if affected == 0 {
		return true, false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// CompleteArchiveFinalization atomically publishes the catalog pointer and
// acknowledges exactly the generation that produced it. A newer note refresh,
// retention cancellation, or test deletion makes the operation a no-op instead
// of allowing a stale worker to resurrect/overwrite archive metadata.
func (s *SQLiteStore) CompleteArchiveFinalization(testID string, intentToken string, refreshToken string, record *RunArchiveRecord) (bool, error) {
	return s.completeArchiveFinalization(testID, intentToken, refreshToken, record, nil, nil)
}

func (s *SQLiteStore) completeArchiveFinalization(testID string, intentToken string, refreshToken string, record *RunArchiveRecord, identity *ArchiveFinalizationRunIdentity, notification *TelemetryNotificationPublication) (bool, error) {
	testID = strings.TrimSpace(testID)
	intentToken = strings.TrimSpace(intentToken)
	if testID == "" || intentToken == "" || record == nil {
		return false, errors.New("valid archive finalization completion is required")
	}
	if strings.TrimSpace(record.TestID) != testID {
		return false, fmt.Errorf("archive record test id %q does not match completion %q", record.TestID, testID)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if identity != nil && identity.LeaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(identity.LeaseName)
		if slotErr != nil {
			return false, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, identity.LeaseName, identity.LeaseOwner)
		if err != nil || !held {
			return false, err
		}
	}
	if err := keyShareRunProjectFirst(tx, testID); err != nil {
		return false, err
	}
	testQuery := `SELECT project_id, start_time, end_time, status, COALESCE(initial_provenance_json, ''), COALESCE(execution_generation, 0), execution_slot, COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
	jobQuery := `SELECT COALESCE(intent_token, ''), project_id, archive_record_json FROM archive_finalization_jobs WHERE test_id = ?`
	if s.db.dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
		jobQuery += ` FOR UPDATE`
	}
	var durableProjectID, durableStatus, initialProvenance, durablePlacementState string
	var durableStart time.Time
	var durableEnd sql.NullTime
	var durableExecutionGeneration uint64
	var currentSlot int
	if err := tx.QueryRow(testQuery, testID).Scan(&durableProjectID, &durableStart, &durableEnd, &durableStatus, &initialProvenance, &durableExecutionGeneration, &currentSlot, &durablePlacementState); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if expectedSlot != nil {
		if *expectedSlot == 0 {
			if currentSlot != 0 && !(durablePlacementState == "completed" && strings.TrimSpace(refreshToken) != "") {
				// SO-29 / SO-30: Primary may also publish an initial job left on a worker
				// slot whose lease term has ended. A merely expired term may still be
				// renewed in place by its owner, which would then process the job too.
				if strings.TrimSpace(refreshToken) != "" || currentSlot < 1 {
					return false, nil
				}
				workerLease, leaseErr := ExecutionLeaseNameForSlot(currentSlot)
				if leaseErr != nil || workerLease == "" {
					return false, leaseErr
				}
				workerEnded, endedErr := workerSlotTermEndedInTx(tx, workerLease)
				if endedErr != nil {
					return false, endedErr
				}
				if !workerEnded {
					return false, nil
				}
				// Adopt the row onto slot 0 with the completion (rolled back
				// with it if the completion is refused below).
				adopted, adoptErr := adoptWorkerArchiveRowToPrimaryTx(tx, testID, currentSlot)
				if adoptErr != nil || !adopted {
					return false, adoptErr
				}
			}
		} else if currentSlot != *expectedSlot || (durablePlacementState != "in_window" && (durablePlacementState != "completed" || strings.TrimSpace(refreshToken) != "")) {
			return false, nil
		}
	}
	if identity != nil {
		incarnation, err := testRunIncarnationJSON(initialProvenance)
		if err != nil {
			return false, err
		}
		if incarnation != identity.RunIncarnation || durableExecutionGeneration != identity.ExecutionGeneration {
			return false, nil
		}
	}
	if identity != nil && (normalizeProjectID(durableProjectID) != identity.ProjectID ||
		!durableEnd.Valid || durableStatus != identity.Status ||
		!archiveIdentityTimestampEqual(s.db.dialect, durableStart, identity.StartTime) ||
		!archiveIdentityTimestampEqual(s.db.dialect, durableEnd.Time, identity.EndTime)) {
		return false, nil
	}
	var currentToken, jobProject, currentRecordJSON string
	if err := tx.QueryRow(jobQuery, testID).Scan(&currentToken, &jobProject, &currentRecordJSON); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if currentToken != intentToken || (identity != nil && normalizeProjectID(jobProject) != identity.ProjectID) {
		return false, nil
	}
	if identity != nil {
		var currentRecord RunArchiveRecord
		if err := json.Unmarshal([]byte(currentRecordJSON), &currentRecord); err != nil {
			return false, err
		}
		// The inspected proof must still be the one owned by this token. A
		// retry can prepare new bytes without changing its opaque intent token.
		if !strings.EqualFold(strings.TrimSpace(currentRecord.ManifestSHA256), strings.TrimSpace(record.ManifestSHA256)) ||
			archivePublicationPointer(&currentRecord) != archivePublicationPointer(record) || currentRecord.ManifestURI != record.ManifestURI {
			return false, nil
		}
	}
	var cleanupExists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM archive_cleanup_jobs WHERE test_id = ?`, testID).Scan(&cleanupExists); err != nil {
		return false, err
	}
	if cleanupExists != 0 {
		return false, nil
	}
	var superseded *RunArchiveRecord
	// Run-end reports are queued by the run's first archive commit only; an
	// adjunct refresh replaces a catalogued archive and queues nothing.
	firstPublication := false
	if current, err := getRunArchiveTx(tx, testID); err == nil {
		if archivePublicationPointer(current) != "" && archivePublicationPointer(current) != archivePublicationPointer(record) {
			superseded = current
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		firstPublication = true
	} else {
		return false, err
	}
	// Acquiring the test/job locks may have waited past the lease deadline.
	// Retaining the lease row lock prevents takeover, but does not extend its TTL.
	if identity != nil && identity.LeaseName != "" {
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, identity.LeaseName, identity.LeaseOwner)
		if err != nil || !held {
			return false, err
		}
	}
	record.SchemaVersion = normalizeTelemetrySchemaVersion(record.SchemaVersion, archiveRecordSchemaVersion)
	if superseded != nil {
		if err := enqueueArchiveVersionCleanupTx(tx, durableProjectID, superseded); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO run_archives (test_id, ref_key, schema_version, archive_backend, archive_path, manifest_path, manifest_sha256, archive_uri, manifest_uri, transaction_count, resource_sample_count, interval_summary_count, trend_point_json, created_at, completed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(test_id) DO UPDATE SET
			ref_key=excluded.ref_key,
			schema_version=excluded.schema_version,
			archive_backend=excluded.archive_backend,
			archive_path=excluded.archive_path,
			manifest_path=excluded.manifest_path,
			manifest_sha256=excluded.manifest_sha256,
			archive_uri=excluded.archive_uri,
			manifest_uri=excluded.manifest_uri,
			transaction_count=excluded.transaction_count,
			resource_sample_count=excluded.resource_sample_count,
			interval_summary_count=excluded.interval_summary_count,
			trend_point_json=excluded.trend_point_json,
			created_at=excluded.created_at,
			completed_at=excluded.completed_at`, record.TestID, record.RefKey, record.SchemaVersion,
		record.ArchiveBackend, record.ArchivePath, record.ManifestPath, record.ManifestSHA256,
		record.ArchiveURI, record.ManifestURI, record.TransactionCount, record.ResourceSampleCount,
		record.IntervalSummaryCount, record.TrendPointJSON, record.CreatedAt.UTC(), record.CompletedAt.UTC()); err != nil {
		return false, err
	}
	result, err := tx.Exec(`DELETE FROM archive_finalization_jobs WHERE test_id = ? AND intent_token = ?`, testID, intentToken)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		return false, nil
	}
	if _, err := tx.Exec(`UPDATE run_archive_collection_intents SET resolved = 1 WHERE test_id = ?`, testID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM run_archive_failures WHERE test_id = ?`, testID); err != nil {
		return false, err
	}
	// A terminal run is never adopted again: drop its controller recovery
	// payload with the archive commit instead of retaining it in the row.
	if _, err := tx.Exec(`UPDATE tests SET telemetry_checkpoint_json = NULL WHERE id = ? AND telemetry_checkpoint_json IS NOT NULL AND status IN `+terminalRunStatusIn, joinArgs([]any{testID}, terminalRunStatusArgs)...); err != nil {
		return false, err
	}
	// The archive now durably holds the evidence its accepted receipts
	// claim: they are published with it, in the same transaction, so a crash
	// after the commit cannot leave them accepted forever.
	if _, err := tx.Exec(`UPDATE run_evidence_receipts SET state = ?, updated_at = ? WHERE test_id = ? AND state = ?`, EvidenceReceiptPublished, time.Now().UTC(), testID, EvidenceReceiptAccepted); err != nil {
		return false, err
	}
	if identity != nil && identity.RequireAdjunctRefresh {
		// Catalog completion and recovery reconciliation are one transaction.
		// Preserve a newer dirty token, including one queued before the crash.
		now := time.Now().UTC()
		if _, err := tx.Exec(`INSERT INTO archive_refresh_jobs
			(test_id, project_id, generation, intent_token, created_at, updated_at)
			VALUES (?, ?, 1, ?, ?, ?) ON CONFLICT(test_id) DO NOTHING`,
			testID, durableProjectID, uuid.NewString(), now, now); err != nil {
			return false, err
		}
	} else if refreshToken = strings.TrimSpace(refreshToken); refreshToken != "" {
		if _, err := tx.Exec(`DELETE FROM archive_refresh_jobs WHERE test_id = ? AND intent_token = ?`, testID, refreshToken); err != nil {
			return false, err
		}
	}
	announce := identity == nil || !identity.AnnounceNothing
	if notification != nil && announce {
		if err := s.commitTelemetryNotificationPublicationTx(tx, testID, durableProjectID, record.ManifestSHA256, *notification); err != nil {
			return false, err
		}
	}
	if announce {
		if err := enqueueConfluencePublicationTx(tx, testID, durableProjectID); err != nil {
			return false, err
		}
	}
	if firstPublication {
		if err := enqueueReportAutoOutputsTx(tx, testID, durableProjectID); err != nil {
			return false, err
		}
	}
	if err := closeTestPlacementWindowIfArchiveDoneTx(tx, testID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func closeTestPlacementWindowIfArchiveDoneTx(tx *storeTx, testID string) error {
	var shouldClose int
	if err := tx.QueryRow(`SELECT CASE WHEN
		EXISTS (
			SELECT 1 FROM tests t
			WHERE t.id = ?
			  AND t.status IN `+terminalRunStatusIn+`
			  AND COALESCE(t.placement_state, 'unbound') = 'in_window'
		)
		AND NOT EXISTS (
			SELECT 1 FROM archive_finalization_jobs j
			WHERE j.test_id = ? AND COALESCE(j.refresh_token, '') = ''
		)
		AND NOT EXISTS (
			SELECT 1 FROM run_archive_collection_intents c
			WHERE c.test_id = ? AND c.resolved = 0 AND c.exhausted = 0
		)
		THEN 1 ELSE 0 END`, joinArgs([]any{testID}, terminalRunStatusArgs, []any{testID, testID})...).Scan(&shouldClose); err != nil {
		return fmt.Errorf("check archive window close eligibility for %q: %w", testID, err)
	}
	if shouldClose != 0 {
		if _, err := tx.Exec(`UPDATE tests SET placement_state = 'completed', reserved_vusers = 0 WHERE id = ? AND COALESCE(placement_state, 'unbound') = 'in_window'`, testID); err != nil {
			return fmt.Errorf("close archive placement window for %q: %w", testID, err)
		}
	}
	return nil
}

func archivePublicationPointer(record *RunArchiveRecord) string {
	if record == nil {
		return ""
	}
	if uri := strings.TrimSpace(record.ArchiveURI); uri != "" {
		return uri
	}
	if uri := strings.TrimSpace(record.ManifestURI); uri != "" {
		return uri
	}
	return strings.TrimSpace(record.ArchivePath)
}

// DeleteSettingsWithoutArchiveRefresh deletes the settings named prefix and a
// refresh token when neither a refresh nor a finalization job has that token
// any more. A setting written after its refresh job is never deleted early.
func (s *SQLiteStore) DeleteSettingsWithoutArchiveRefresh(prefix string) (int64, error) {
	if strings.TrimSpace(prefix) == "" {
		return 0, errors.New("a settings prefix is required")
	}
	// substr, not a range: a PostgreSQL collation may order punctuation otherwise.
	length := len([]rune(prefix))
	result, err := s.db.Exec(fmt.Sprintf(`DELETE FROM app_settings
		WHERE substr(app_settings.key, 1, %d) = ?
		  AND NOT EXISTS (SELECT 1 FROM archive_refresh_jobs r WHERE r.intent_token = substr(app_settings.key, %d))
		  AND NOT EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.refresh_token = substr(app_settings.key, %d))`,
		length, length+1, length+1), prefix)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
