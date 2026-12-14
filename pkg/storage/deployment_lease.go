package storage

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

const DefaultDeploymentLeaseName = "controller-deployment"

var (
	ErrDeploymentLeaseActiveTests = errors.New("active tests prevent deployment lease acquisition")
	ErrDeploymentLeaseOwned       = errors.New("deployment lease is held by another owner")
	ErrDeploymentLeaseNotHeld     = errors.New("deployment lease is not held by this owner")
	ErrDeploymentLeaseExpired     = errors.New("deployment lease ownership has expired")
	ErrDeploymentLeaseActive      = errors.New("test start blocked by an active deployment lease")
)

// DeploymentLeaseContext is deliberately bounded to non-secret deployment
// provenance. Credentials and the lease token are never accepted as context.
type DeploymentLeaseContext struct {
	Release     string `json:"release,omitempty"`
	Environment string `json:"environment,omitempty"`
	Actor       string `json:"actor,omitempty"`
	Repository  string `json:"repository,omitempty"`
	ServerURL   string `json:"server_url,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	RunAttempt  string `json:"run_attempt,omitempty"`
	ApprovalID  string `json:"approval_id,omitempty"`
}

type DeploymentLease struct {
	Name       string                 `json:"name"`
	OwnerID    string                 `json:"owner_id,omitempty"`
	TokenHash  string                 `json:"-"`
	AcquiredAt time.Time              `json:"acquired_at,omitempty"`
	ExpiresAt  time.Time              `json:"expires_at,omitempty"`
	UpdatedAt  time.Time              `json:"updated_at,omitempty"`
	Active     bool                   `json:"active"`
	Context    DeploymentLeaseContext `json:"context,omitempty"`
}

// DeploymentLeaseStore is an optional storage capability used by deployment
// controllers and by the test-start fence. Production stores must implement it;
// callers fail closed if a configured store does not.
type DeploymentLeaseStore interface {
	AcquireDeploymentLease(name, ownerID, tokenHash string, ttl time.Duration, context DeploymentLeaseContext, allowActiveTests bool) (*DeploymentLease, int, error)
	RenewDeploymentLease(name, ownerID, tokenHash string, ttl time.Duration) (*DeploymentLease, error)
	ReleaseDeploymentLease(name, ownerID, tokenHash string) (*DeploymentLease, error)
	GetDeploymentLease(name string) (*DeploymentLease, error)
	SaveTestStartIfNoDeploymentLease(test *TestRecord, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) error
	SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test *TestRecord, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error)
}

func (s *SQLiteStore) AcquireDeploymentLease(name, ownerID, tokenHash string, ttl time.Duration, context DeploymentLeaseContext, allowActiveTests bool) (*DeploymentLease, int, error) {
	if err := validateDeploymentLeaseIdentity(name, ownerID, tokenHash, ttl); err != nil {
		return nil, 0, err
	}
	contextJSON, err := json.Marshal(context)
	if err != nil {
		return nil, 0, fmt.Errorf("encode deployment lease context: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	lease, now, err := lockDeploymentLeaseInTransaction(tx, s.db.dialect, name)
	if err != nil {
		return nil, 0, err
	}
	if lease.Active {
		if lease.OwnerID != ownerID || !deploymentLeaseTokenHashesEqual(lease.TokenHash, tokenHash) {
			return lease, 0, ErrDeploymentLeaseOwned
		}
		lease.ExpiresAt = now.Add(ttl)
		lease.UpdatedAt = now
		lease.Context = context
		if _, err := tx.Exec(`UPDATE deployment_leases SET expires_at=?, updated_at=?, context_json=? WHERE name=? AND owner_id=? AND token_hash=?`, lease.ExpiresAt, now, string(contextJSON), name, ownerID, tokenHash); err != nil {
			return nil, 0, err
		}
		if err := tx.Commit(); err != nil {
			return nil, 0, err
		}
		return lease, 0, nil
	}

	activeCount, err := countExecutingTestsInTransaction(tx)
	if err != nil {
		return nil, 0, fmt.Errorf("count active tests: %w", err)
	}
	if activeCount > 0 && !allowActiveTests {
		return lease, activeCount, ErrDeploymentLeaseActiveTests
	}
	expiresAt := now.Add(ttl)
	if _, err := tx.Exec(`UPDATE deployment_leases SET owner_id=?, token_hash=?, acquired_at=?, expires_at=?, updated_at=?, context_json=? WHERE name=?`, ownerID, tokenHash, now, expiresAt, now, string(contextJSON), name); err != nil {
		return nil, 0, err
	}
	lease = &DeploymentLease{Name: name, OwnerID: ownerID, TokenHash: tokenHash, AcquiredAt: now, ExpiresAt: expiresAt, UpdatedAt: now, Active: true, Context: context}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return lease, activeCount, nil
}

func (s *SQLiteStore) RenewDeploymentLease(name, ownerID, tokenHash string, ttl time.Duration) (*DeploymentLease, error) {
	if err := validateDeploymentLeaseIdentity(name, ownerID, tokenHash, ttl); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	lease, now, err := lockDeploymentLeaseInTransaction(tx, s.db.dialect, name)
	if err != nil {
		return nil, err
	}
	if lease.OwnerID == ownerID && deploymentLeaseTokenHashesEqual(lease.TokenHash, tokenHash) && !lease.Active {
		return lease, ErrDeploymentLeaseExpired
	}
	if !lease.Active || lease.OwnerID != ownerID || !deploymentLeaseTokenHashesEqual(lease.TokenHash, tokenHash) {
		return lease, ErrDeploymentLeaseNotHeld
	}
	lease.ExpiresAt = now.Add(ttl)
	lease.UpdatedAt = now
	if _, err := tx.Exec(`UPDATE deployment_leases SET expires_at=?, updated_at=? WHERE name=? AND owner_id=? AND token_hash=?`, lease.ExpiresAt, now, name, ownerID, tokenHash); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return lease, nil
}

func (s *SQLiteStore) ReleaseDeploymentLease(name, ownerID, tokenHash string) (*DeploymentLease, error) {
	if err := validateDeploymentLeaseIdentity(name, ownerID, tokenHash, time.Second); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	lease, now, err := lockDeploymentLeaseInTransaction(tx, s.db.dialect, name)
	if err != nil {
		return nil, err
	}
	if lease.OwnerID == ownerID && deploymentLeaseTokenHashesEqual(lease.TokenHash, tokenHash) && !lease.Active {
		// Preserve the ownership proof and make an explicit release identifiable
		// so a transport-level retry can receive the same successful outcome.
		// A naturally expired lease has expires_at later than updated_at and
		// remains distinguishable from this release marker.
		if lease.ExpiresAt.Equal(lease.UpdatedAt) {
			return lease, nil
		}
		return lease, ErrDeploymentLeaseExpired
	}
	if !lease.Active || lease.OwnerID != ownerID || !deploymentLeaseTokenHashesEqual(lease.TokenHash, tokenHash) {
		return lease, ErrDeploymentLeaseNotHeld
	}
	if _, err := tx.Exec(`UPDATE deployment_leases SET expires_at=?, updated_at=? WHERE name=? AND owner_id=? AND token_hash=?`, now, now, name, ownerID, tokenHash); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	lease.Active = false
	lease.ExpiresAt = now
	lease.UpdatedAt = now
	return lease, nil
}

func (s *SQLiteStore) GetDeploymentLease(name string) (*DeploymentLease, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("deployment lease name is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	lease, err := readDeploymentLeaseInTransaction(tx, s.db.dialect, name)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return lease, nil
}

// SaveTestStartIfNoDeploymentLease atomically commits the caller-owned Start
// record. On successful INITIALIZING commit, InitialProvenance is replaced with
// an owned decoded copy of the write-once winner read in that transaction. No
// InitialProvenance changes on failure. Callers must not share the mutable record.
func (s *SQLiteStore) SaveTestStartIfNoDeploymentLease(test *TestRecord, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) error {
	return s.saveTestStartIfNoDeploymentLease(test, "", "", deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash, false)
}

// SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease has the same owned
// InitialProvenance result contract, additionally fenced by execution leadership.
func (s *SQLiteStore) SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test *TestRecord, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	err := s.saveTestStartIfNoDeploymentLease(test, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash, true)
	if errors.Is(err, errExecutionLeaseNotHeld) {
		return false, nil
	}
	return err == nil, err
}

var errExecutionLeaseNotHeld = errors.New("execution lease is not held")

// ErrTestProjectRevisionChanged marks a start transition whose project policy
// or quota revision changed after controller admission was evaluated. Start
// callers may reload their evidence and retry; the SHAKEOUT/INITIALIZING row was
// not written because this check runs in the same transaction as the save.
var ErrTestProjectRevisionChanged = errors.New("test project changed before start commit")

// ErrTestStartAdmissionRevisionChanged marks a start transition whose durable
// launch inputs changed after the controller assembled its evidence snapshot.
// The caller may reload evidence and retry; no SHAKEOUT/INITIALIZING row was
// committed.
var ErrTestStartAdmissionRevisionChanged = errors.New("test start admission state changed before start commit")

// ErrTestStartIdentityChanged marks a start transition whose original durable
// row was deleted or replaced while the controller was preparing the commit.
// Start writes are updates of an existing incarnation; they must never recreate
// a deleted test through the full-row UPSERT used by ordinary metadata saves.
var ErrTestStartIdentityChanged = errors.New("test identity changed before start commit")

// TestStartGrantAcceptance binds a worker-slot start commit to a Primary-issued
// start grant and lease generation.
type TestStartGrantAcceptance struct {
	GrantID            string
	ExpectedGeneration uint64
}

// TestStartInlineShakeoutLaunch binds a single-step worker SHAKEOUT ->
// INITIALIZING commit to the grant and lease generation established at SHAKEOUT.
type TestStartInlineShakeoutLaunch struct {
	GrantID            string
	ExpectedGeneration uint64
}

type testStartPhase3Options struct {
	grantAcceptance *TestStartGrantAcceptance
	inlineShakeout  *TestStartInlineShakeoutLaunch
}

// SaveTestStartWithGrantAcceptance atomically accepts a Primary-issued start
// grant under the owning worker slot's execution lease term, transitioning
// placement_state from 'granted' -> 'in_window' and test_quota_reservations
// from 'granted' -> 'active'.
func (s *SQLiteStore) SaveTestStartWithGrantAcceptance(test *TestRecord, executionLeaseName, executionLeaseOwnerID string, grant TestStartGrantAcceptance, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	if strings.TrimSpace(grant.GrantID) == "" || grant.ExpectedGeneration == 0 {
		return false, fmt.Errorf("%w: grant_id and positive expected_generation are required", ErrTestGrantInvalid)
	}
	if test != nil {
		test.ExecutionGeneration = grant.ExpectedGeneration
	}
	err := s.saveTestStartWithPhase3Options(test, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash, true, &testStartPhase3Options{
		grantAcceptance: &grant,
	})
	if errors.Is(err, errExecutionLeaseNotHeld) {
		return false, nil
	}
	return err == nil, err
}

// SaveTestStartInlineShakeoutLaunch atomically completes an inline SHAKEOUT ->
// INITIALIZING launch on the owning worker slot under the established grant and
// execution generation, clearing transient grant columns on INITIALIZING.
func (s *SQLiteStore) SaveTestStartInlineShakeoutLaunch(test *TestRecord, executionLeaseName, executionLeaseOwnerID string, launch TestStartInlineShakeoutLaunch, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	if strings.TrimSpace(launch.GrantID) == "" || launch.ExpectedGeneration == 0 {
		return false, fmt.Errorf("%w: grant_id and positive expected_generation are required", ErrTestGrantInvalid)
	}
	if test == nil || !strings.EqualFold(strings.TrimSpace(test.Status), "INITIALIZING") {
		return false, errors.New("inline shakeout launch requires INITIALIZING target status")
	}
	test.ExecutionGeneration = launch.ExpectedGeneration
	err := s.saveTestStartWithPhase3Options(test, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash, true, &testStartPhase3Options{
		inlineShakeout: &launch,
	})
	if errors.Is(err, errExecutionLeaseNotHeld) {
		return false, nil
	}
	return err == nil, err
}

func (s *SQLiteStore) saveTestStartWithPhase3Options(test *TestRecord, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string, requireExecutionLease bool, opts *testStartPhase3Options) error {
	return s.saveTestStartIfNoDeploymentLeaseWithOpts(test, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash, requireExecutionLease, opts)
}

func (s *SQLiteStore) saveTestStartIfNoDeploymentLease(test *TestRecord, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string, requireExecutionLease bool) error {
	return s.saveTestStartIfNoDeploymentLeaseWithOpts(test, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash, requireExecutionLease, nil)
}

func (s *SQLiteStore) saveTestStartIfNoDeploymentLeaseWithOpts(test *TestRecord, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string, requireExecutionLease bool, opts *testStartPhase3Options) error {
	if test == nil {
		return errors.New("test is required")
	}
	switch strings.ToUpper(strings.TrimSpace(test.Status)) {
	case "SHAKEOUT", "INITIALIZING":
	default:
		return fmt.Errorf("deployment-fenced test save requires SHAKEOUT or INITIALIZING status, got %q", test.Status)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock Rank 1/2 (scheduler_leases) BEFORE Rank 3 (deployment_leases) to obey Global Lock Order.
	var fencedSlot int
	hasFencedSlot := false
	if requireExecutionLease {
		var slotErr error
		fencedSlot, slotErr = resolveFencedExecutionSlot(executionLeaseName)
		if slotErr != nil {
			return errExecutionLeaseNotHeld
		}
		hasFencedSlot = true
		var held bool
		if test.ExecutionGeneration > 0 {
			// The generation stamped below must be the lease's real term.
			held, err = schedulerLeaseTermHeldInTransaction(tx, s.db.dialect, strings.TrimSpace(executionLeaseName), strings.TrimSpace(executionLeaseOwnerID), test.ExecutionGeneration)
		} else {
			held, err = schedulerLeaseHeldInTransaction(tx, s.db.dialect, strings.TrimSpace(executionLeaseName), strings.TrimSpace(executionLeaseOwnerID))
		}
		if err != nil {
			return err
		}
		if !held {
			return errExecutionLeaseNotHeld
		}
	}
	if opts != nil && (opts.grantAcceptance != nil || opts.inlineShakeout != nil) {
		if !hasFencedSlot || fencedSlot < 1 {
			return errExecutionLeaseNotHeld
		}
	}
	lease, _, err := lockDeploymentLeaseInTransaction(tx, s.db.dialect, deploymentLeaseName)
	if err != nil {
		return err
	}
	authorized := strings.TrimSpace(authorizedDeploymentOwnerID) != "" &&
		strings.TrimSpace(authorizedDeploymentTokenHash) != "" &&
		lease.OwnerID == strings.TrimSpace(authorizedDeploymentOwnerID) &&
		deploymentLeaseTokenHashesEqual(lease.TokenHash, strings.TrimSpace(authorizedDeploymentTokenHash))
	if lease.Active && !authorized {
		return ErrDeploymentLeaseActive
	}
	// Normalize and validate the row before taking content locks (placement
	// reads the normalized fields). The write projection is prepared after
	// placement, which may set the run's scenario.
	if _, err := prepareTestSaveArgs(test); err != nil {
		return err
	}
	enforceLocalQuota := (opts == nil || (!hasFencedSlot || fencedSlot == 0)) && test.EnforceQuotaOnStart
	var quotaProjectSettings ProjectSettings
	// Lock Rank 5 (projects FOR UPDATE when enforcing local quota, or FOR KEY SHARE
	// otherwise; SQLite via UPDATE projects) BEFORE Rank 6 (capacity_reservations)
	// and Rank 7 (tests FOR UPDATE) to prevent FOR KEY SHARE -> FOR UPDATE upgrade
	// deadlocks and Rank 5 / Rank 6-7 lock-order inversions.
	if enforceLocalQuota {
		quotaProjectSettings, err = lockProjectSettingsForQuotaTx(context.Background(), tx, s.db.dialect, normalizeProjectID(test.ProjectID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return placementProjectNotFoundError{fmt.Sprintf("test project not found: %s", test.ProjectID)}
			}
			return err
		}
	} else {
		if err := lockPlacementParentTableRow(tx, "projects",
			`UPDATE projects SET updated_at = updated_at WHERE id = ?`, test.ProjectID, "test", "project"); err != nil {
			return err
		}
	}
	if !test.ExpectedProjectUpdatedAt.IsZero() {
		var projectUpdatedAt time.Time
		if err := tx.QueryRow(testProjectRevisionSelect, normalizeProjectID(test.ProjectID)).Scan(&projectUpdatedAt); err != nil {
			return err
		}
		if !projectUpdatedAt.Equal(test.ExpectedProjectUpdatedAt) {
			return fmt.Errorf("%w: project %q", ErrTestProjectRevisionChanged, normalizeProjectID(test.ProjectID))
		}
	}
	// SQLite's deployment-lease no-op write above already owns the database
	// writer lock, so compare before this transaction's immediate table triggers
	// advance the revision. PostgreSQL uses deferred triggers and compares only
	// after acquiring every admission-content row lock below, preserving the
	// content-row -> revision-row order used by concurrent writers.
	grantToShakeout := opts != nil && opts.grantAcceptance != nil && strings.EqualFold(strings.TrimSpace(test.Status), "SHAKEOUT")
	if s.db.dialect == storeDialectSQLite && !grantToShakeout {
		if err := validateExpectedStartAdmissionRevision(tx, s.db.dialect, test.ExpectedStartAdmissionRevision); err != nil {
			return err
		}
	}
	// A bound capacity reservation is part of launch authorization, not merely
	// display metadata. Lock and revalidate it in this transaction before the
	// full-row upsert can persist SHAKEOUT/INITIALIZING (and potentially restore a
	// stale timeslot_id cleared by a concurrent reject).
	slotID, err := validateCapacityReservationForTestStart(tx, s.db.dialect, test)
	if err != nil {
		return err
	}
	if slotID != "" && !grantToShakeout {
		result, err := tx.Exec(`UPDATE capacity_reservations SET bound_test_status = ?
			WHERE id = ? AND approval_state = 'approved' AND bound_test_id = ?`, test.Status, slotID, test.ID)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("%w: timeslot %q changed before test %q start commit", ErrCapacityReservationStartInvalid, slotID, test.ID)
		}
	}
	// Rank 7a (tests FOR UPDATE + source-active + start-identity CAS) -> Rank 7b (non-project parents).
	if err := s.validateExistingTestStartPlacement(tx, test); err != nil {
		return err
	}
	if err := applyPhase3StartPlacementTx(tx, s.db.dialect, test, executionLeaseOwnerID, hasFencedSlot, fencedSlot, opts); err != nil {
		return err
	}
	// Placement may have kept the run's existing scenario.
	preparedArgs, err := prepareTestSaveArgs(test)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(test.Status), "INITIALIZING") {
		if err := reconcileQueuedScenarioScheduleOccurrenceForTest(tx, test.ID, scenarioScheduleOccurrenceStarted, time.Time{}, "", false); err != nil {
			return fmt.Errorf("reconcile queued scenario occurrence at test start: %w", err)
		}
	}
	if s.db.dialect == storeDialectPostgres && !grantToShakeout {
		if err := validateExpectedPostgresStartAdmissionRevision(tx, test.ExpectedStartAdmissionRevision); err != nil {
			return err
		}
	}
	if hasFencedSlot {
		if err := s.writePreparedTestForExecutionSlotWithExecutor(tx, test, preparedArgs, &fencedSlot); err != nil {
			return err
		}
	} else {
		if err := s.writePreparedTestWithExecutor(tx, test, preparedArgs); err != nil {
			return err
		}
	}
	if requireExecutionLease && test.ExecutionGeneration > 0 {
		// The full-row write never touches this column; only Start and adoption
		// record which execution term runs the row, and only forward.
		res, err := tx.Exec(`UPDATE tests SET execution_generation = ? WHERE id = ? AND execution_slot = ? AND COALESCE(execution_generation, 0) <= ?`,
			int64(test.ExecutionGeneration), test.ID, fencedSlot, int64(test.ExecutionGeneration))
		if err != nil {
			return fmt.Errorf("record start execution generation: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("record start execution generation rows affected: %w", err)
		}
		if affected != 1 {
			return fmt.Errorf("%w: start execution generation stamp matched %d rows for test %q on slot %d",
				errExecutionLeaseNotHeld, affected, test.ID, fencedSlot)
		}
	}
	if (opts == nil || (!hasFencedSlot || fencedSlot == 0)) && !test.SkipQuotaLedgerOnStart {
		localSlot := 0
		if hasFencedSlot {
			localSlot = fencedSlot
		}
		if test.EnforceQuotaOnStart {
			reserved, poolID := computeTestQuotaCeilingAndPool(test)
			var existingVUsers int
			hasExisting := false
			resLookup := `SELECT COALESCE(reserved_vusers, 0) FROM test_quota_reservations WHERE test_id = ?`
			if s.db.dialect == storeDialectPostgres {
				resLookup += ` FOR UPDATE`
			}
			if scanErr := tx.QueryRow(resLookup, test.ID).Scan(&existingVUsers); scanErr == nil {
				hasExisting = true
			} else if !errors.Is(scanErr, sql.ErrNoRows) {
				return scanErr
			}
			additionalVUsers := reserved
			if hasExisting {
				additionalVUsers = max(0, reserved-max(0, existingVUsers))
			}
			bypassProjectVUserQuota := executionPlanApprovalValueAllowsQuotaBurst(test.ExecutionPlanApproval, reserved)
			if !bypassProjectVUserQuota {
				var rawApproval string
				if err := tx.QueryRow(`SELECT COALESCE(execution_plan_approval_json, '') FROM tests WHERE id = ?`, test.ID).Scan(&rawApproval); err == nil {
					bypassProjectVUserQuota = executionPlanApprovalAllowsQuotaBurst(rawApproval, reserved)
				}
			}
			if qErr := checkProjectAndGlobalQuotaTx(context.Background(), tx, s.db.dialect, quotaProjectSettings, normalizeProjectID(test.ProjectID), poolID, additionalVUsers, test.GlobalMaxConcurrentTests, test.ID, false, bypassProjectVUserQuota); qErr != nil {
				return qErr
			}
		}
		now, timeErr := preciseDatabaseTime(tx, s.db.dialect)
		if timeErr != nil {
			return timeErr
		}
		if err := upsertLocalActiveTestQuotaReservationTx(context.Background(), tx, test, localSlot, now); err != nil {
			return err
		}
	}
	// Read the exact CASE winner while the same transaction owns the test row.
	// A second read after commit could fail after execution-capable state is
	// durable, or observe a different incarnation. Decode before commit so a
	// corrupt prior receipt rolls back Start rather than exposing a candidate.
	var initial any
	initializing := strings.EqualFold(strings.TrimSpace(test.Status), "INITIALIZING")
	if initializing {
		var raw string
		if err := tx.QueryRow(`SELECT COALESCE(initial_provenance_json, '') FROM tests WHERE id = ? AND project_id = ?`, test.ID, test.ProjectID).Scan(&raw); err != nil {
			return fmt.Errorf("read committed Start provenance: %w", err)
		}
		if strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &initial); err != nil {
				return fmt.Errorf("decode committed Start provenance: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if initializing {
		test.InitialProvenance = initial
	}
	return nil
}

func applyPhase3StartPlacementTx(tx *storeTx, dialect storeDialect, test *TestRecord, leaseOwnerID string, hasFencedSlot bool, fencedSlot int, opts *testStartPhase3Options) error {
	var (
		durableStatus   string
		durableSlot     int
		durableGen      int64
		placementState  string
		grantSlot       int
		grantOwnerID    string
		grantGeneration int64
		grantID         string
		reservedVUsers  int
	)
	if err := tx.QueryRow(`SELECT UPPER(TRIM(COALESCE(status, ''))), COALESCE(execution_slot, 0), COALESCE(execution_generation, 0),
		COALESCE(placement_state, 'unbound'), COALESCE(grant_slot, 0), COALESCE(grant_owner_id, ''),
		COALESCE(grant_generation, 0), COALESCE(grant_id, ''), COALESCE(reserved_vusers, 0)
		FROM tests WHERE id = ?`, test.ID).Scan(
		&durableStatus, &durableSlot, &durableGen, &placementState,
		&grantSlot, &grantOwnerID, &grantGeneration, &grantID, &reservedVUsers,
	); err != nil {
		return err
	}
	now, err := preciseDatabaseTime(tx, dialect)
	if err != nil {
		return err
	}
	initializing := strings.EqualFold(strings.TrimSpace(test.Status), "INITIALIZING")

	if opts != nil && opts.grantAcceptance != nil {
		g := opts.grantAcceptance
		trimmedGrantID := strings.TrimSpace(g.GrantID)
		trimmedOwner := strings.TrimSpace(leaseOwnerID)
		if !runcontract.PreExecutionRunStatuses.Contains(durableStatus) {
			return fmt.Errorf("%w: test %q in status %q is not eligible for grant %q acceptance",
				errExecutionLeaseNotHeld, test.ID, durableStatus, trimmedGrantID)
		}
		if placementState != "granted" || grantSlot != fencedSlot ||
			strings.TrimSpace(grantOwnerID) != trimmedOwner ||
			grantGeneration != int64(g.ExpectedGeneration) || grantID != trimmedGrantID {
			return fmt.Errorf("%w: grant %q for test %q on slot %d is no longer valid (state=%s, grant_slot=%d, grant_id=%q)",
				errExecutionLeaseNotHeld, trimmedGrantID, test.ID, fencedSlot, placementState, grantSlot, grantID)
		}
		if initializing {
			if _, err := tx.Exec(`UPDATE tests
				SET execution_slot = ?, execution_generation = ?, placement_state = 'in_window', intended_slot = ?,
					grant_slot = 0, grant_owner_id = '', grant_generation = 0, grant_id = ''
				WHERE id = ?`, fencedSlot, int64(g.ExpectedGeneration), fencedSlot, test.ID); err != nil {
				return fmt.Errorf("accept grant for INITIALIZING: %w", err)
			}
			test.GrantSlot = 0
			test.GrantOwnerID = ""
			test.GrantGeneration = 0
			test.GrantID = ""
		} else {
			if _, err := tx.Exec(`UPDATE tests
				SET execution_slot = ?, execution_generation = ?, placement_state = 'in_window', intended_slot = ?
				WHERE id = ?`, fencedSlot, int64(g.ExpectedGeneration), fencedSlot, test.ID); err != nil {
				return fmt.Errorf("accept grant for SHAKEOUT: %w", err)
			}
		}
		res, err := tx.Exec(`UPDATE test_quota_reservations
			SET state = 'active', execution_slot = ?, updated_at = ?
			WHERE test_id = ? AND grant_id = ?`, fencedSlot, now, test.ID, trimmedGrantID)
		if err != nil {
			return fmt.Errorf("activate test quota reservation: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("%w: missing test_quota_reservations row for grant %q", errExecutionLeaseNotHeld, trimmedGrantID)
		}
		test.ExecutionSlot = fencedSlot
		test.ExecutionGeneration = g.ExpectedGeneration
		test.PlacementState = "in_window"
		test.IntendedSlot = fencedSlot
		test.ReservedVUsers = reservedVUsers
		return nil
	}

	if opts != nil && opts.inlineShakeout != nil {
		l := opts.inlineShakeout
		trimmedGrantID := strings.TrimSpace(l.GrantID)
		if durableStatus != "SHAKEOUT" || durableSlot != fencedSlot ||
			durableGen != int64(l.ExpectedGeneration) || placementState != "in_window" ||
			grantID != trimmedGrantID {
			return fmt.Errorf("%w: inline shakeout launch for test %q on slot %d does not match active SHAKEOUT grant %q",
				errExecutionLeaseNotHeld, test.ID, fencedSlot, trimmedGrantID)
		}
		if _, err := tx.Exec(`UPDATE tests
			SET grant_slot = 0, grant_owner_id = '', grant_generation = 0, grant_id = ''
			WHERE id = ?`, test.ID); err != nil {
			return fmt.Errorf("clear grant metadata on inline shakeout launch: %w", err)
		}
		if _, err := tx.Exec(`UPDATE test_quota_reservations SET state = 'active', execution_slot = ?, updated_at = ? WHERE test_id = ?`,
			fencedSlot, now, test.ID); err != nil {
			return fmt.Errorf("update quota reservation on inline shakeout launch: %w", err)
		}
		test.ExecutionSlot = fencedSlot
		test.ExecutionGeneration = l.ExpectedGeneration
		test.PlacementState = "in_window"
		test.IntendedSlot = fencedSlot
		test.GrantSlot = 0
		test.GrantOwnerID = ""
		test.GrantGeneration = 0
		test.GrantID = ""
		test.ReservedVUsers = reservedVUsers
		return nil
	}

	// Standard / legacy start path (slot 0 or unfenced standalone caller).
	if placementState == "granted" {
		return fmt.Errorf("%w: test %q currently holds an active start grant %q on slot %d", ErrTestGrantConflict, test.ID, grantID, grantSlot)
	}
	if !hasFencedSlot || fencedSlot == 0 {
		if durableSlot >= 1 && (placementState == "in_window" || placementState == "bound_idle") {
			return fmt.Errorf("%w: test %q is bound to worker slot %d (state=%s)", errExecutionLeaseNotHeld, test.ID, durableSlot, placementState)
		}
	} else if durableSlot != fencedSlot {
		return fmt.Errorf("%w: test %q belongs to execution slot %d, not %d", errExecutionLeaseNotHeld, test.ID, durableSlot, fencedSlot)
	}
	var targetSlot int
	if !hasFencedSlot || fencedSlot == 0 {
		targetSlot = 0
	} else {
		targetSlot = fencedSlot
	}
	if _, err := tx.Exec(`UPDATE tests SET execution_slot = ?, placement_state = 'in_window', intended_slot = ? WHERE id = ?`,
		targetSlot, targetSlot, test.ID); err != nil {
		return fmt.Errorf("promote test placement_state to in_window: %w", err)
	}
	test.ExecutionSlot = targetSlot
	test.PlacementState = "in_window"
	test.IntendedSlot = targetSlot
	return nil
}

func validateExistingTestStartIdentity(tx *storeTx, dialect storeDialect, test *TestRecord) error {
	if tx == nil || test == nil {
		return ErrTestStartIdentityChanged
	}
	var refKey, projectID string
	var startTime time.Time
	if err := tx.QueryRow(`SELECT COALESCE(ref_key, ''), project_id, start_time FROM tests WHERE id = ?`, test.ID).
		Scan(&refKey, &projectID, &startTime); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: test %q no longer exists", ErrTestStartIdentityChanged, test.ID)
		}
		return err
	}
	durableStart := startTime.UTC()
	requestedStart := test.StartTime.UTC()
	if dialect == storeDialectPostgres {
		durableStart = durableStart.Truncate(time.Microsecond)
		requestedStart = requestedStart.Truncate(time.Microsecond)
	}
	if strings.TrimSpace(refKey) != strings.TrimSpace(test.RefKey) ||
		normalizeProjectID(projectID) != normalizeProjectID(test.ProjectID) ||
		!durableStart.Equal(requestedStart) {
		return fmt.Errorf("%w: test %q was replaced", ErrTestStartIdentityChanged, test.ID)
	}
	return nil
}

func validateDeploymentLeaseIdentity(name, ownerID, tokenHash string, ttl time.Duration) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(tokenHash) == "" {
		return errors.New("deployment lease name, owner_id, and token hash are required")
	}
	if ttl <= 0 {
		return errors.New("deployment lease ttl must be positive")
	}
	return nil
}

func deploymentLeaseTokenHashesEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func lockDeploymentLeaseInTransaction(tx *storeTx, dialect storeDialect, name string) (*DeploymentLease, time.Time, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, time.Time{}, errors.New("deployment lease name is required")
	}
	epoch := time.Unix(0, 0).UTC()
	if _, err := tx.Exec(`INSERT INTO deployment_leases (name, owner_id, token_hash, acquired_at, expires_at, updated_at, context_json) VALUES (?, '', '', ?, ?, ?, '{}') ON CONFLICT(name) DO NOTHING`, name, epoch, epoch, epoch); err != nil {
		return nil, time.Time{}, err
	}
	// The no-op write takes SQLite's database writer lock. PostgreSQL uses an
	// explicit row lock below. The insert above also serializes first use.
	if dialect == storeDialectSQLite {
		if _, err := tx.Exec(`UPDATE deployment_leases SET updated_at=updated_at WHERE name=?`, name); err != nil {
			return nil, time.Time{}, err
		}
	}
	query := `SELECT name, owner_id, token_hash, acquired_at, expires_at, updated_at, context_json FROM deployment_leases WHERE name=?`
	if dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var lease DeploymentLease
	var contextJSON string
	if err := tx.QueryRow(query, name).Scan(&lease.Name, &lease.OwnerID, &lease.TokenHash, &lease.AcquiredAt, &lease.ExpiresAt, &lease.UpdatedAt, &contextJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, time.Time{}, errors.New("deployment lease guard row is missing")
		}
		return nil, time.Time{}, err
	}
	if strings.TrimSpace(contextJSON) != "" {
		if err := json.Unmarshal([]byte(contextJSON), &lease.Context); err != nil {
			return nil, time.Time{}, fmt.Errorf("decode deployment lease context: %w", err)
		}
	}
	now, err := preciseDatabaseTime(tx, dialect)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read deployment-lease database clock: %w", err)
	}
	lease.Active = lease.OwnerID != "" && lease.TokenHash != "" && lease.ExpiresAt.After(now)
	return &lease, now, nil
}

// readDeploymentLeaseInTransaction returns an inactive lease when no durable
// row exists, without installing a guard row or taking a writer lock. Guard
// creation and row fencing belong only to acquisition/start transitions; the
// status endpoint must not mutate durable state on every poll.
func readDeploymentLeaseInTransaction(tx *storeTx, dialect storeDialect, name string) (*DeploymentLease, error) {
	query := `SELECT name, owner_id, token_hash, acquired_at, expires_at, updated_at, context_json FROM deployment_leases WHERE name=?`
	var lease DeploymentLease
	var contextJSON string
	if err := tx.QueryRow(query, name).Scan(&lease.Name, &lease.OwnerID, &lease.TokenHash, &lease.AcquiredAt, &lease.ExpiresAt, &lease.UpdatedAt, &contextJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &DeploymentLease{Name: name}, nil
		}
		return nil, err
	}
	if strings.TrimSpace(contextJSON) != "" {
		if err := json.Unmarshal([]byte(contextJSON), &lease.Context); err != nil {
			return nil, fmt.Errorf("decode deployment lease context: %w", err)
		}
	}
	now, err := preciseDatabaseTime(tx, dialect)
	if err != nil {
		return nil, fmt.Errorf("read deployment-lease database clock: %w", err)
	}
	lease.Active = lease.OwnerID != "" && lease.TokenHash != "" && lease.ExpiresAt.After(now)
	return &lease, nil
}

func countExecutingTestsInTransaction(tx *storeTx) (int, error) {
	var count int
	err := tx.QueryRow(`SELECT COUNT(*) FROM tests WHERE status IN `+loadGeneratingRunStatusIn, loadGeneratingRunStatusArgs...).Scan(&count)
	return count, err
}
