package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/dsl"
)

type AuthoringReceiptFaultBoundary string

const (
	AuthoringReceiptFaultPreClaim                     AuthoringReceiptFaultBoundary = "pre_claim"
	AuthoringReceiptFaultPostClaimPreResourceInsert   AuthoringReceiptFaultBoundary = "post_claim_pre_resource_insert"
	AuthoringReceiptFaultPostResourceInsertPreBinding AuthoringReceiptFaultBoundary = "post_resource_insert_pre_binding_commit"
	AuthoringReceiptFaultPostCommitDroppedResponse    AuthoringReceiptFaultBoundary = "post_commit_dropped_response"
)

type AuthoringReceiptFaultHook func(boundary AuthoringReceiptFaultBoundary, purpose, resourceID string) error

var (
	authoringReceiptFaultMu   sync.RWMutex
	authoringReceiptFaultHook AuthoringReceiptFaultHook
)

// SetAuthoringReceiptFaultHook installs a deterministic crash-boundary fault
// hook for receipt tests and returns a function that restores the prior hook.
func SetAuthoringReceiptFaultHook(hook AuthoringReceiptFaultHook) func() {
	authoringReceiptFaultMu.Lock()
	prev := authoringReceiptFaultHook
	authoringReceiptFaultHook = hook
	authoringReceiptFaultMu.Unlock()
	return func() {
		authoringReceiptFaultMu.Lock()
		authoringReceiptFaultHook = prev
		authoringReceiptFaultMu.Unlock()
	}
}

// CheckAuthoringReceiptFault invokes the active crash-boundary fault hook, if
// any, for the given boundary, purpose, and resource ID.
func CheckAuthoringReceiptFault(boundary AuthoringReceiptFaultBoundary, purpose, resourceID string) error {
	authoringReceiptFaultMu.RLock()
	hook := authoringReceiptFaultHook
	authoringReceiptFaultMu.RUnlock()
	if hook == nil {
		return nil
	}
	return hook(boundary, strings.TrimSpace(purpose), strings.TrimSpace(resourceID))
}

const (
	AuthoringReceiptPending  = "pending"
	AuthoringReceiptComplete = "complete"

	AuthoringPurposeScriptCreate   = "script_create"
	AuthoringPurposeScenarioCreate = "scenario_create"
	// AuthoringPurposeTestCreate fences retries of a run create, such as a
	// queued run's revised copy. Its receipts keep contract 1.
	AuthoringPurposeTestCreate = "test_create"

	// AuthoringReceiptOutcomeLegacy receipts record only the created resource
	// and its revision; a replay returns the resource as it is now.
	AuthoringReceiptOutcomeLegacy = 1
	// AuthoringReceiptOutcomeOriginal receipts complete in the create's own
	// transaction and keep the disclosure-safe original outcome, which a
	// replay returns instead of the current resource.
	AuthoringReceiptOutcomeOriginal = 2
)

var (
	ErrAuthoringReceiptConflict   = errors.New("idempotency key was already used with a different request")
	ErrAuthoringReceiptBusy       = errors.New("idempotent request is already in progress")
	ErrAuthoringReceiptExpired    = errors.New("idempotency key has expired")
	ErrAuthoringReceiptTombstoned = errors.New("the resource created with this idempotency key was deleted")
	// ErrAuthoringReceiptLost means the create's transaction no longer held
	// the pending receipt it claimed (another attempt resumed it, or it was
	// tombstoned), so the create was rolled back.
	ErrAuthoringReceiptLost = errors.New("idempotency receipt is no longer held by this request")
	// ErrAuthoringReceiptFaultBeforeCommit indicates a crash boundary injected
	// after receipt claim and before transaction commit.
	ErrAuthoringReceiptFaultBeforeCommit = errors.New("authoring receipt fault injected before commit")
	// ErrAuthoringReceiptFaultPostCommit indicates a dropped response injected
	// after the create transaction committed.
	ErrAuthoringReceiptFaultPostCommit = errors.New("authoring receipt fault injected after commit")
)

// AuthoringMutationReceipt fences retries of an ordinary authoring create.
// KeyHash and RequestDigest are keyed digests computed by the caller; raw keys,
// request bodies and credentials are never stored. ResourceID is fixed when
// the receipt is first claimed, so a retry creates (or finds) the same object.
type AuthoringMutationReceipt struct {
	ID               string
	ProjectID        string
	Actor            string
	Purpose          string
	KeyHash          string
	RequestDigest    string
	ResourceType     string
	ResourceID       string
	ResourceRevision string
	// OutcomeVersion is the replay contract the receipt was claimed under.
	OutcomeVersion int
	// OriginalOutcome is the disclosure-safe original outcome of an
	// AuthoringReceiptOutcomeOriginal receipt, written in the create's own
	// transaction; empty for legacy receipts and pending ones.
	OriginalOutcome string
	State           string
	OwnerToken      string
	LeaseExpiresAt  *time.Time
	ExpiresAt       time.Time
	TombstonedAt    *time.Time
	TombstoneReason string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type AuthoringMutationReceiptClaimInput struct {
	ProjectID     string
	Actor         string
	Purpose       string
	KeyHash       string
	RequestDigest string
	ResourceType  string
	ResourceID    string
	OwnerToken    string
	// OutcomeVersion selects the replay contract; zero claims a legacy
	// receipt. Only the first claim records it: a later claim under another
	// version finds the receipt as first claimed.
	OutcomeVersion int
	// LegacyRequestDigest, when set, is the same request's digest under an
	// earlier digest scheme. An existing receipt that recorded it is the
	// same request, so a scheme change never turns a retry into a conflict.
	LegacyRequestDigest string
	// Retention is how long the key is guaranteed to replay; after it a retry
	// is refused rather than treated as a new request.
	Retention time.Duration
}

// AuthoringMutationReceiptClaim reports how a claim resolved. Created is a
// fresh reservation; Replay is a completed receipt whose resource should be
// returned; neither means a stale pending receipt was taken over and the
// create must be resumed (the fixed ResourceID makes resumption safe).
type AuthoringMutationReceiptClaim struct {
	Receipt *AuthoringMutationReceipt
	Created bool
	Replay  bool
}

// AuthoringMutationReceiptStore is optional; lightweight stores do not emulate
// durable retry fencing and callers refuse an Idempotency-Key without it.
type AuthoringMutationReceiptStore interface {
	ClaimAuthoringMutationReceipt(in AuthoringMutationReceiptClaimInput, now time.Time, lease time.Duration) (*AuthoringMutationReceiptClaim, error)
	CompleteAuthoringMutationReceipt(id, ownerToken, resourceRevision string, now time.Time) (bool, error)
	AbandonAuthoringMutationReceipt(id, ownerToken string) (bool, error)
	ReleaseAuthoringMutationReceiptLease(id, ownerToken string) (bool, error)
	TombstoneAuthoringMutationReceipts(resourceType, resourceID, reason string, now time.Time) error
	RestoreAuthoringMutationReceiptTombstones(resourceType, resourceID, reason string, at time.Time) error
	RenewAuthoringMutationReceiptTombstones(resourceType, resourceID, reason string, now time.Time) error
}

// AuthoringReceiptCreateStore creates a script or scenario and completes an
// original-outcome receipt in one transaction. Stores without it cannot offer
// the original-outcome replay contract.
type AuthoringReceiptCreateStore interface {
	CreateScriptAuthoringCompletingReceipt(*dsl.Script, AuthoringReceiptCompletion, func(*ScriptAuthoringSnapshot) (string, error)) (*ScriptAuthoringMutationResult, error)
	CreateScenarioAuthoringCompletingReceipt(*Scenario, []ScenarioScript, []ScenarioDataPoolBinding, AuthoringReceiptCompletion, func(*ScenarioAuthoringSnapshot) (string, error)) (*ScenarioAuthoringMutationResult, error)
	ScrubExpiredAuthoringReceipts(now time.Time) (int64, error)
}

// ScrubExpiredAuthoringReceipts clears the request digest and stored original
// outcome of every receipt past its replay lifetime. Neither is used again: a
// claim answers such a key as deleted or expired without comparing requests
// or reading an outcome, and the row itself keeps refusing the key. An empty
// request digest marks a scrubbed receipt (a claim never records one).
func (s *SQLiteStore) ScrubExpiredAuthoringReceipts(now time.Time) (int64, error) {
	result, err := s.db.Exec(`UPDATE authoring_mutation_receipts SET request_digest = '', original_outcome = '', updated_at = ?
		WHERE request_digest <> '' AND expires_at <= ?`, now.UTC(), now.UTC())
	if err != nil {
		return 0, fmt.Errorf("scrub expired authoring receipts: %w", err)
	}
	return result.RowsAffected()
}

var (
	_ AuthoringMutationReceiptStore = (*SQLiteStore)(nil)
	_ AuthoringReceiptCreateStore   = (*SQLiteStore)(nil)
)

const authoringReceiptColumns = `id, project_id, actor, purpose, key_hash, request_digest, resource_type, resource_id,
	resource_revision, COALESCE(outcome_version, 1), COALESCE(original_outcome, ''), state, owner_token, lease_expires_at, expires_at,
	tombstoned_at, tombstone_reason, created_at, updated_at`

// MaxAuthoringReceiptOutcomeBytes bounds a stored original outcome. Callers
// render an outcome that omits a larger projection (and says so); a replay
// never substitutes the current resource for it.
const MaxAuthoringReceiptOutcomeBytes = 4 << 20

// AuthoringReceiptCompletion completes a claimed original-outcome receipt
// inside the create's own transaction, with an outcome rendered from the state
// that transaction read. When the receipt is no longer the caller's pending
// reservation the whole create rolls back with ErrAuthoringReceiptLost.
type AuthoringReceiptCompletion struct {
	ReceiptID  string
	OwnerToken string
	Now        time.Time
}

func (s *SQLiteStore) ClaimAuthoringMutationReceipt(in AuthoringMutationReceiptClaimInput, now time.Time, lease time.Duration) (_ *AuthoringMutationReceiptClaim, resultErr error) {
	in.ProjectID = normalizeProjectID(strings.TrimSpace(in.ProjectID))
	for _, field := range []*string{&in.Actor, &in.Purpose, &in.KeyHash, &in.RequestDigest, &in.ResourceType, &in.ResourceID, &in.OwnerToken} {
		*field = strings.TrimSpace(*field)
	}
	if in.Actor == "" || in.Purpose == "" || in.KeyHash == "" || in.RequestDigest == "" || in.ResourceType == "" || in.ResourceID == "" || in.OwnerToken == "" {
		return nil, errors.New("authoring receipt requires actor, purpose, key hash, request digest, resource and owner token")
	}
	switch in.OutcomeVersion {
	case 0:
		in.OutcomeVersion = AuthoringReceiptOutcomeLegacy
	case AuthoringReceiptOutcomeLegacy, AuthoringReceiptOutcomeOriginal:
	default:
		return nil, fmt.Errorf("authoring receipt outcome version %d is unsupported", in.OutcomeVersion)
	}
	if lease <= 0 || in.Retention <= 0 {
		return nil, errors.New("authoring receipt lease and retention must be positive")
	}
	if err := CheckAuthoringReceiptFault(AuthoringReceiptFaultPreClaim, in.Purpose, in.ResourceID); err != nil {
		return nil, fmt.Errorf("pre-claim authoring receipt: %w", err)
	}
	now = now.UTC()
	leaseExpiresAt := now.Add(lease)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin authoring receipt claim: %w", err)
	}
	defer func() {
		if resultErr != nil {
			_ = tx.Rollback()
		}
	}()
	insert, err := tx.Exec(`INSERT OR IGNORE INTO authoring_mutation_receipts (
		id, project_id, actor, purpose, key_hash, request_digest, resource_type, resource_id,
		resource_revision, outcome_version, original_outcome, state, owner_token, lease_expires_at, expires_at, tombstoned_at, tombstone_reason, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, '', ?, ?, ?, ?, NULL, '', ?, ?)`,
		uuid.NewString(), in.ProjectID, in.Actor, in.Purpose, in.KeyHash, in.RequestDigest, in.ResourceType, in.ResourceID,
		in.OutcomeVersion, AuthoringReceiptPending, in.OwnerToken, leaseExpiresAt, now.Add(in.Retention), now, now)
	if err != nil {
		return nil, fmt.Errorf("reserve authoring receipt: %w", err)
	}
	inserted, err := insert.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("inspect authoring receipt reservation: %w", err)
	}
	receipt, err := scanAuthoringMutationReceipt(tx.QueryRow(`SELECT `+authoringReceiptColumns+`
		FROM authoring_mutation_receipts WHERE project_id = ? AND actor = ? AND purpose = ? AND key_hash = ?`,
		in.ProjectID, in.Actor, in.Purpose, in.KeyHash))
	if err != nil {
		return nil, fmt.Errorf("load authoring receipt: %w", err)
	}
	commit := func(claim *AuthoringMutationReceiptClaim) (*AuthoringMutationReceiptClaim, error) {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit authoring receipt claim: %w", err)
		}
		return claim, nil
	}
	if inserted == 1 {
		return commit(&AuthoringMutationReceiptClaim{Receipt: receipt, Created: true})
	}
	// Refusals are ordered so a deleted resource is reported even after the
	// key expires, and a changed request never learns about the original.
	// A scrubbed receipt has no request to compare; it can only be deleted
	// or expired, and is answered as such below.
	scrubbed := receipt.RequestDigest == ""
	sameRequest := scrubbed || receipt.RequestDigest == in.RequestDigest || (strings.TrimSpace(in.LegacyRequestDigest) != "" && receipt.RequestDigest == strings.TrimSpace(in.LegacyRequestDigest))
	if !sameRequest || receipt.ResourceType != in.ResourceType {
		return nil, ErrAuthoringReceiptConflict
	}
	if receipt.TombstonedAt != nil {
		return nil, ErrAuthoringReceiptTombstoned
	}
	// A scrubbed receipt is expired whatever this replica's clock says: the
	// scrub ran by another clock, and it no longer holds a request to match.
	if scrubbed || !now.Before(receipt.ExpiresAt) {
		return nil, ErrAuthoringReceiptExpired
	}
	if receipt.State == AuthoringReceiptComplete {
		return commit(&AuthoringMutationReceiptClaim{Receipt: receipt, Replay: true})
	}
	if receipt.LeaseExpiresAt != nil && receipt.LeaseExpiresAt.After(now) {
		return nil, ErrAuthoringReceiptBusy
	}
	update, err := tx.Exec(`UPDATE authoring_mutation_receipts SET owner_token = ?, lease_expires_at = ?, updated_at = ?
		WHERE id = ? AND state = ? AND tombstoned_at IS NULL AND (lease_expires_at IS NULL OR lease_expires_at <= ?)`,
		in.OwnerToken, leaseExpiresAt, now, receipt.ID, AuthoringReceiptPending, now)
	if err != nil {
		return nil, fmt.Errorf("take over stale authoring receipt: %w", err)
	}
	if updated, err := update.RowsAffected(); err != nil || updated != 1 {
		if err != nil {
			return nil, fmt.Errorf("inspect stale authoring receipt takeover: %w", err)
		}
		return nil, ErrAuthoringReceiptBusy
	}
	receipt.OwnerToken, receipt.LeaseExpiresAt, receipt.UpdatedAt = in.OwnerToken, &leaseExpiresAt, now
	return commit(&AuthoringMutationReceiptClaim{Receipt: receipt})
}

// completeAuthoringReceiptTx completes the caller's pending original-outcome
// receipt inside a create transaction. Zero rows means the reservation is no
// longer this request's, or its key can no longer replay (it expired or was
// scrubbed, so an outcome stored now would never be scrubbed), and the create
// must roll back.
func completeAuthoringReceiptTx(tx *storeTx, completion *AuthoringReceiptCompletion, resourceRevision, outcome string) error {
	if completion == nil {
		return nil
	}
	id, owner := strings.TrimSpace(completion.ReceiptID), strings.TrimSpace(completion.OwnerToken)
	if id == "" || owner == "" {
		return errors.New("authoring receipt completion requires id and owner token")
	}
	if len(outcome) > MaxAuthoringReceiptOutcomeBytes {
		return fmt.Errorf("authoring receipt outcome exceeds %d bytes", MaxAuthoringReceiptOutcomeBytes)
	}
	now := completion.Now
	if now.IsZero() {
		now = time.Now()
	}
	result, err := tx.Exec(`UPDATE authoring_mutation_receipts
		SET state = ?, owner_token = '', lease_expires_at = NULL, resource_revision = ?, original_outcome = ?, updated_at = ?
		WHERE id = ? AND state = ? AND owner_token = ? AND tombstoned_at IS NULL AND COALESCE(outcome_version, 1) = ?
			AND request_digest <> '' AND expires_at > ?`,
		AuthoringReceiptComplete, strings.TrimSpace(resourceRevision), outcome, now.UTC(), id, AuthoringReceiptPending, owner, AuthoringReceiptOutcomeOriginal, now.UTC())
	if err != nil {
		return fmt.Errorf("complete authoring receipt: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect authoring receipt completion: %w", err)
	}
	if rows != 1 {
		return ErrAuthoringReceiptLost
	}
	return nil
}

func (s *SQLiteStore) CompleteAuthoringMutationReceipt(id, ownerToken, resourceRevision string, now time.Time) (bool, error) {
	id, ownerToken = strings.TrimSpace(id), strings.TrimSpace(ownerToken)
	if id == "" || ownerToken == "" {
		return false, errors.New("authoring receipt completion requires id and owner token")
	}
	result, err := s.db.Exec(`UPDATE authoring_mutation_receipts
		SET state = ?, owner_token = '', lease_expires_at = NULL, resource_revision = ?, updated_at = ?
		WHERE id = ? AND state = ? AND owner_token = ? AND tombstoned_at IS NULL`,
		AuthoringReceiptComplete, strings.TrimSpace(resourceRevision), now.UTC(), id, AuthoringReceiptPending, ownerToken)
	if err != nil {
		return false, fmt.Errorf("complete authoring receipt: %w", err)
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// ReleaseAuthoringMutationReceiptLease keeps a pending reservation but drops
// its owner and lease, so the next retry resumes it at once and its durable
// read decides between adopting a committed resource and creating it.
func (s *SQLiteStore) ReleaseAuthoringMutationReceiptLease(id, ownerToken string) (bool, error) {
	id, ownerToken = strings.TrimSpace(id), strings.TrimSpace(ownerToken)
	if id == "" || ownerToken == "" {
		return false, errors.New("authoring receipt lease release requires id and owner token")
	}
	result, err := s.db.Exec(`UPDATE authoring_mutation_receipts SET owner_token = '', lease_expires_at = NULL, updated_at = ? WHERE id = ? AND state = ? AND owner_token = ?`,
		time.Now().UTC(), id, AuthoringReceiptPending, ownerToken)
	if err != nil {
		return false, fmt.Errorf("release authoring receipt lease: %w", err)
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// AbandonAuthoringMutationReceipt removes a pending reservation whose create
// definitely did not happen (for example a validation failure), so the same
// key can be retried with a corrected request. A reservation whose key can no
// longer replay (expired or scrubbed) is kept: removing it would let a retry
// claim the key afresh instead of being answered as expired.
func (s *SQLiteStore) AbandonAuthoringMutationReceipt(id, ownerToken string) (bool, error) {
	id, ownerToken = strings.TrimSpace(id), strings.TrimSpace(ownerToken)
	if id == "" || ownerToken == "" {
		return false, errors.New("authoring receipt abandonment requires id and owner token")
	}
	result, err := s.db.Exec(`DELETE FROM authoring_mutation_receipts WHERE id = ? AND state = ? AND owner_token = ?
		AND request_digest <> '' AND expires_at > ?`,
		id, AuthoringReceiptPending, ownerToken, time.Now().UTC())
	if err != nil {
		return false, fmt.Errorf("abandon authoring receipt: %w", err)
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// AuthoringReceiptUndoneCreateStore removes a receipt its create completed in
// the create's own transaction when the controller then removed the created
// resource itself (a scenario copy refused after commit), so the same key can
// make the resource again instead of replaying an outcome whose resource is
// gone.
type AuthoringReceiptUndoneCreateStore interface {
	AbandonCompletedAuthoringMutationReceipt(id string) (bool, error)
}

// AbandonCompletedAuthoringMutationReceipt deletes a completed receipt only
// while its resource is absent and it is not tombstoned: a resource a user
// deleted keeps its tombstone, and one that exists keeps its replay. As with
// AbandonAuthoringMutationReceipt, a receipt whose key can no longer replay
// (expired or scrubbed) is kept.
func (s *SQLiteStore) AbandonCompletedAuthoringMutationReceipt(id string) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, errors.New("authoring receipt abandonment requires id")
	}
	result, err := s.db.Exec(`DELETE FROM authoring_mutation_receipts WHERE id = ? AND state = ? AND tombstoned_at IS NULL
		AND request_digest <> '' AND expires_at > ?
		AND ((resource_type = 'scenario' AND NOT EXISTS (SELECT 1 FROM scenarios WHERE scenarios.id = authoring_mutation_receipts.resource_id))
			OR (resource_type = 'script' AND NOT EXISTS (SELECT 1 FROM scripts WHERE scripts.id = authoring_mutation_receipts.resource_id)))`,
		id, AuthoringReceiptComplete, time.Now().UTC())
	if err != nil {
		return false, fmt.Errorf("abandon completed authoring receipt: %w", err)
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// TombstoneAuthoringMutationReceipts records that a resource was deleted, so
// a later retry of the request that created it can never recreate it. Callers
// tombstone before deleting and withdraw the tombstone when the delete is
// definitely refused; a delete whose outcome is unknown keeps it, which
// refuses retries but never duplicates or resurrects a resource.
func (s *SQLiteStore) TombstoneAuthoringMutationReceipts(resourceType, resourceID, reason string, now time.Time) error {
	resourceType, resourceID = strings.TrimSpace(resourceType), strings.TrimSpace(resourceID)
	if resourceType == "" || resourceID == "" {
		return errors.New("authoring receipt tombstone requires resource type and id")
	}
	_, err := s.db.Exec(`UPDATE authoring_mutation_receipts SET tombstoned_at = ?, tombstone_reason = ?, owner_token = '', lease_expires_at = NULL, updated_at = ?
		WHERE resource_type = ? AND resource_id = ? AND tombstoned_at IS NULL`,
		now.UTC(), strings.TrimSpace(reason), now.UTC(), resourceType, resourceID)
	if err != nil {
		return fmt.Errorf("tombstone authoring receipts: %w", err)
	}
	return nil
}

// RestoreAuthoringMutationReceiptTombstones withdraws the tombstones written
// at exactly at for this resource, after its delete was definitely refused,
// and only while the resource still exists: a refused delete that raced a
// successful one must not withdraw the tombstone the deleted resource needs.
// Earlier tombstones are untouched. A withdrawn pending receipt has no owner
// or lease, so the next retry resumes it and adopts the live resource.
func (s *SQLiteStore) RestoreAuthoringMutationReceiptTombstones(resourceType, resourceID, reason string, at time.Time) error {
	resourceType, resourceID = strings.TrimSpace(resourceType), strings.TrimSpace(resourceID)
	if resourceType == "" || resourceID == "" {
		return errors.New("authoring receipt tombstone restore requires resource type and id")
	}
	table := ""
	switch resourceType {
	case "scenario":
		table = "scenarios"
	case "script":
		table = "scripts"
	default:
		return fmt.Errorf("authoring receipt tombstone restore: unsupported resource type %q", resourceType)
	}
	_, err := s.db.Exec(`UPDATE authoring_mutation_receipts SET tombstoned_at = NULL, tombstone_reason = '', updated_at = ?
		WHERE resource_type = ? AND resource_id = ? AND tombstoned_at = ? AND tombstone_reason = ?
		AND EXISTS (SELECT 1 FROM `+table+` WHERE id = ?)`,
		time.Now().UTC(), resourceType, resourceID, at.UTC(), strings.TrimSpace(reason), resourceID)
	if err != nil {
		return fmt.Errorf("restore authoring receipt tombstones: %w", err)
	}
	return nil
}

// RenewAuthoringMutationReceiptTombstones tombstones every receipt of a
// resource whose delete committed, at a fresh time, whether or not it is
// already tombstoned. A refused delete's restore matches only its own
// tombstone time, so once this runs that restore matches nothing; one already
// waiting on the row re-checks its condition after this commits (PostgreSQL
// READ COMMITTED) and skips it too, and one that ran before is overwritten.
func (s *SQLiteStore) RenewAuthoringMutationReceiptTombstones(resourceType, resourceID, reason string, now time.Time) error {
	return renewAuthoringMutationReceiptTombstones(s.db, resourceType, resourceID, reason, now)
}

func renewAuthoringMutationReceiptTombstones(db interface {
	Exec(query string, args ...any) (sql.Result, error)
}, resourceType, resourceID, reason string, now time.Time) error {
	resourceType, resourceID = strings.TrimSpace(resourceType), strings.TrimSpace(resourceID)
	if resourceType == "" || resourceID == "" {
		return errors.New("authoring receipt tombstone renewal requires resource type and id")
	}
	// The delete committed (or may have): the stored original outcome is
	// never served for a deleted resource, so it is not kept either.
	_, err := db.Exec(`UPDATE authoring_mutation_receipts SET tombstoned_at = ?, tombstone_reason = ?, owner_token = '', lease_expires_at = NULL, original_outcome = '', updated_at = ?
		WHERE resource_type = ? AND resource_id = ?`,
		now.UTC(), strings.TrimSpace(reason), now.UTC(), resourceType, resourceID)
	if err != nil {
		return fmt.Errorf("renew authoring receipt tombstones: %w", err)
	}
	return nil
}

func scanAuthoringMutationReceipt(row scanner) (*AuthoringMutationReceipt, error) {
	var receipt AuthoringMutationReceipt
	var leaseExpiresAt, tombstonedAt sql.NullTime
	if err := row.Scan(&receipt.ID, &receipt.ProjectID, &receipt.Actor, &receipt.Purpose, &receipt.KeyHash, &receipt.RequestDigest,
		&receipt.ResourceType, &receipt.ResourceID, &receipt.ResourceRevision, &receipt.OutcomeVersion, &receipt.OriginalOutcome, &receipt.State, &receipt.OwnerToken,
		&leaseExpiresAt, &receipt.ExpiresAt, &tombstonedAt, &receipt.TombstoneReason, &receipt.CreatedAt, &receipt.UpdatedAt); err != nil {
		return nil, err
	}
	if leaseExpiresAt.Valid {
		value := leaseExpiresAt.Time
		receipt.LeaseExpiresAt = &value
	}
	if tombstonedAt.Valid {
		value := tombstonedAt.Time
		receipt.TombstonedAt = &value
	}
	return &receipt, nil
}
