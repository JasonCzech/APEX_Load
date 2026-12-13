package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const MaxRunArchiveCollectionSources = 256

// RunArchiveCollectionIntent binds collection to one durable test incarnation
// and to the original supervised assignment on each expected generator. These
// digests grant no execution authority and remain private storage metadata.
type RunArchiveCollectionIntent struct {
	TestID          string
	ProjectID       string
	StartTime       time.Time
	IntentToken     string
	Sources         map[string]string
	CacheLimitBytes int64
	CachedSources   map[string]RunArchiveCollectionSource
	Attempts        int
	Exhausted       bool
	Resolved        bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// ReplacedSources are the expected sources the run fenced and replaced
	// (HA-17): a collection does not require their archives. Each is one of
	// Sources. Empty for a row written before migration 102.
	ReplacedSources []string
	// SourceProcesses names the generator process behind each source, when
	// the run recorded it (LC-15). Nil for a row written before migration 117.
	SourceProcesses map[string]RunArchiveSourceProcess
}

func validateArchiveCollectionSources(sources map[string]string) error {
	if len(sources) == 0 || len(sources) > MaxRunArchiveCollectionSources {
		return errors.New("invalid archive collection source count")
	}
	for target, identity := range sources {
		if strings.TrimSpace(target) != target || target == "" || len(target) > 1024 || strings.ContainsAny(target, "\x00\r\n") {
			return errors.New("invalid archive collection target")
		}
		if len(identity) != 64 {
			return errors.New("invalid archive collection identity")
		}
		for _, c := range identity {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return errors.New("invalid archive collection identity")
			}
		}
	}
	return nil
}

// validateArchiveCollectionReplacedSources requires replaced to be sorted,
// unique and drawn from sources.
func validateArchiveCollectionReplacedSources(sources map[string]string, replaced []string) error {
	if len(replaced) > len(sources) {
		return errors.New("invalid archive collection replaced-source count")
	}
	for i, target := range replaced {
		if _, ok := sources[target]; !ok {
			return errors.New("archive collection replaced source is not an expected source")
		}
		if i > 0 && replaced[i-1] >= target {
			return errors.New("archive collection replaced sources must be sorted and unique")
		}
	}
	return nil
}

// RecordRunArchiveCollectionReplacedSources stores the expected sources the
// run fenced and replaced (HA-17), replacing the stored set. Every target must
// be one of the intent's sources. A false result means the intent token is
// stale, the collection is closed, or the execution lease is not held.
func (s *SQLiteStore) RecordRunArchiveCollectionReplacedSources(testID, token string, replaced []string, leaseName, owner string) (bool, error) {
	if testID == "" || token == "" || (leaseName == "") != (owner == "") {
		return false, errors.New("invalid archive collection replaced-source update")
	}
	set := append([]string(nil), replaced...)
	slices.Sort(set)
	set = slices.Compact(set)
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, owner)
		if err != nil || !held {
			return false, err
		}
	}
	query := `SELECT sources_json FROM run_archive_collection_intents WHERE test_id = ? AND intent_token = ? AND resolved = 0 AND exhausted = 0`
	queryArgs := []any{testID, token}
	if expectedSlot != nil {
		// The primary may write the collection of a worker row whose slot
		// term has ended, which adopts the row onto slot 0 (SO-30); every
		// other caller only its own slot's rows.
		rowSlot, allowed, err := archiveWorkRowSlotTx(tx, testID, *expectedSlot)
		if err != nil || !allowed {
			return false, err
		}
		query += ` AND EXISTS (SELECT 1 FROM tests t WHERE t.id = run_archive_collection_intents.test_id AND t.execution_slot = ?)`
		queryArgs = append(queryArgs, rowSlot)
	}
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var raw string
	if err := tx.QueryRow(query, queryArgs...).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	var sources map[string]string
	if len(raw) > 512<<10 {
		return false, errors.New("archive collection metadata exceeds limit")
	}
	if err := json.Unmarshal([]byte(raw), &sources); err != nil {
		return false, err
	}
	if err := validateArchiveCollectionReplacedSources(sources, set); err != nil {
		return false, err
	}
	if set == nil {
		set = []string{}
	}
	data, err := json.Marshal(set)
	if err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE run_archive_collection_intents SET replaced_sources_json = ?, updated_at = ? WHERE test_id = ? AND intent_token = ? AND resolved = 0 AND exhausted = 0`, string(data), time.Now().UTC(), testID, token)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return count == 1, nil
}

// RetractRunArchiveCollectionSources removes targets from the intent's
// expected sources and adds restore to its replaced sources, in one
// transaction under the intent row's lock, so neither change is lost to a
// concurrent read-modify-write of the row. Each target is an evacuation
// replacement the run added before staging work on it whose staging was
// positively rolled back before any CommitWork, so it never ran any of the
// run's load and holds no archive the collection needs. Each restore target
// is such a candidate that the run had fenced and replaced earlier and then
// reused (HA-17): it goes back to the replaced set. A target or restore
// target that is no expected source is skipped. Retracting a replaced source
// (it ran earlier and was fenced) or one with a cached archive, restoring a
// target that is also retracted, or a retraction that would leave no source
// is refused with an error. The write is fenced like the cache writes: the
// intent token, an open collection with nothing published or pending, and
// the execution lease. A false result means one of those fences refused it.
//
// The lease fence checks the owner token, not the lease generation, like
// every other collection intent write: an owner token names one acquisition,
// so only a controller identity reused across acquisitions could slip past
// it, and the generation check would have to be added to all of them alike.
func (s *SQLiteStore) RetractRunArchiveCollectionSources(testID, token string, targets, restore []string, leaseName, owner string) (bool, error) {
	if len(targets)+len(restore) == 0 || len(targets) > MaxRunArchiveCollectionSources || len(restore) > MaxRunArchiveCollectionSources {
		return false, errors.New("invalid archive collection source retraction")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	job, err := s.lockCollectionCacheIntent(tx, testID, token, leaseName, owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	changed := false
	for _, target := range targets {
		if _, expected := job.Sources[target]; !expected {
			continue
		}
		if slices.Contains(job.ReplacedSources, target) {
			return false, errors.New("a replaced archive collection source cannot be retracted")
		}
		if _, cached := job.CachedSources[target]; cached {
			return false, errors.New("a cached archive collection source cannot be retracted")
		}
		delete(job.Sources, target)
		delete(job.SourceProcesses, target)
		changed = true
	}
	replaced := slices.Clone(job.ReplacedSources)
	for _, target := range restore {
		if slices.Contains(targets, target) {
			return false, errors.New("an archive collection source cannot be both retracted and restored as replaced")
		}
		if _, expected := job.Sources[target]; !expected || slices.Contains(replaced, target) {
			continue
		}
		replaced = append(replaced, target)
		changed = true
	}
	if !changed {
		return true, nil
	}
	if len(job.Sources) == 0 {
		return false, errors.New("archive collection retraction would leave no source")
	}
	slices.Sort(replaced)
	if err := validateArchiveCollectionReplacedSources(job.Sources, replaced); err != nil {
		return false, err
	}
	if replaced == nil {
		replaced = []string{}
	}
	sourcesData, err := json.Marshal(job.Sources)
	if err != nil {
		return false, err
	}
	replacedData, err := json.Marshal(replaced)
	if err != nil {
		return false, err
	}
	// A retracted source's process record goes with it; NULL stays NULL.
	var processesData any
	if job.SourceProcesses != nil {
		data, err := json.Marshal(job.SourceProcesses)
		if err != nil {
			return false, err
		}
		processesData = string(data)
	}
	result, err := tx.Exec(`UPDATE run_archive_collection_intents SET sources_json = ?, replaced_sources_json = ?, source_processes_json = ?, updated_at = ? WHERE test_id = ? AND intent_token = ? AND resolved = 0 AND exhausted = 0`, string(sourcesData), string(replacedData), processesData, time.Now().UTC(), testID, token)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return count == 1, nil
}

// PrepareRunArchiveCollection merges expected sources before dispatch. Existing
// target identities are immutable; token rotation must not rebind earlier files.
// A false result means the incarnation, status or execution lease is stale.
func (s *SQLiteStore) PrepareRunArchiveCollection(testID, projectID string, started time.Time, sources map[string]string, leaseName, owner string) (*RunArchiveCollectionIntent, bool, error) {
	if testID == "" || started.IsZero() {
		return nil, false, errors.New("archive collection run identity is required")
	}
	if err := validateArchiveCollectionSources(sources); err != nil {
		return nil, false, err
	}
	if (leaseName == "") != (owner == "") {
		return nil, false, errors.New("archive collection lease name and owner must be supplied together")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return nil, false, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, owner)
		if err != nil || !held {
			return nil, false, err
		}
	}
	if err := keyShareOwningProjectFirst(tx, projectID); err != nil {
		return nil, false, err
	}
	query := `SELECT project_id, start_time, status, execution_slot FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var storedProject, state string
	var storedStart time.Time
	var currentSlot int
	if err := tx.QueryRow(query, testID).Scan(&storedProject, &storedStart, &state, &currentSlot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if expectedSlot != nil && currentSlot != *expectedSlot {
		return nil, false, nil
	}
	canonical := started
	if s.db.dialect == storeDialectPostgres {
		canonical = canonical.Truncate(time.Microsecond)
	}
	if normalizeProjectID(storedProject) != normalizeProjectID(projectID) || !storedStart.Equal(canonical) || (state != "INITIALIZING" && state != "STARTING" && state != "RUNNING" && state != "PAUSED" && state != "STOPPING") {
		return nil, false, nil
	}
	now := time.Now().UTC()
	job := &RunArchiveCollectionIntent{TestID: testID, ProjectID: normalizeProjectID(storedProject), StartTime: storedStart, IntentToken: uuid.NewString(), Sources: make(map[string]string), CreatedAt: now, UpdatedAt: now}
	// The upsert below writes the whole merged source map, so the intent row
	// is locked while it is read: a retraction (or any other write of the
	// row) committed between this read and the upsert would otherwise be
	// overwritten. SQLite transactions begin immediate, so they are serialized.
	priorQuery := `SELECT ` + archiveCollectionColumns + ` FROM run_archive_collection_intents c WHERE c.test_id = ? AND c.project_id = ? AND c.test_start_time = ?`
	if s.db.dialect == storeDialectPostgres {
		priorQuery += ` FOR UPDATE`
	}
	prior, err := scanRunArchiveCollection(tx.QueryRow(priorQuery, testID, job.ProjectID, storedStart))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	if err == nil {
		if prior.Resolved || prior.Exhausted {
			return nil, false, nil
		}
		job = prior
		job.UpdatedAt = now
	}
	for target, identity := range sources {
		if prior, ok := job.Sources[target]; ok && prior != identity {
			return nil, false, errors.New("archive collection target identity cannot change")
		}
		job.Sources[target] = identity
	}
	if err := validateArchiveCollectionSources(job.Sources); err != nil {
		return nil, false, err
	}
	data, err := json.Marshal(job.Sources)
	if err != nil {
		return nil, false, err
	}
	if len(data) > 512<<10 {
		return nil, false, errors.New("archive collection metadata exceeds limit")
	}
	_, err = tx.Exec(`INSERT INTO run_archive_collection_intents(test_id, project_id, test_start_time, intent_token, sources_json, attempts, exhausted, created_at, updated_at)
 VALUES(?, ?, ?, ?, ?, 0, 0, ?, ?) ON CONFLICT(test_id) DO UPDATE SET sources_json = excluded.sources_json, updated_at = excluded.updated_at
 WHERE run_archive_collection_intents.project_id = excluded.project_id AND run_archive_collection_intents.test_start_time = excluded.test_start_time`, testID, job.ProjectID, storedStart, job.IntentToken, string(data), job.CreatedAt, now)
	if err != nil {
		return nil, false, err
	}
	// An existing different incarnation is never silently reset. Normal deletion
	// cascades the intent, so seeing it here indicates an unsupported ID reuse.
	var token string
	if err := tx.QueryRow(`SELECT intent_token FROM run_archive_collection_intents WHERE test_id = ?`, testID).Scan(&token); err != nil {
		return nil, false, err
	}
	if token != job.IntentToken {
		return nil, false, errors.New("archive collection belongs to another incarnation")
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return job, true, nil
}

const archiveCollectionColumns = `c.test_id, c.project_id, c.test_start_time, c.intent_token, c.sources_json, c.cache_limit_bytes, c.cached_sources_json, c.attempts, c.exhausted, c.resolved, c.created_at, c.updated_at, c.replaced_sources_json, c.source_processes_json`
const currentArchiveCollection = ` FROM run_archive_collection_intents c JOIN tests t ON t.id = c.test_id
 WHERE c.project_id = t.project_id AND c.test_start_time = t.start_time`

type collectionRowScanner interface{ Scan(...any) error }

func scanRunArchiveCollection(row collectionRowScanner) (*RunArchiveCollectionIntent, error) {
	var job RunArchiveCollectionIntent
	var raw, cached string
	var replaced, processes sql.NullString
	var exhausted, resolved int
	if err := row.Scan(&job.TestID, &job.ProjectID, &job.StartTime, &job.IntentToken, &raw, &job.CacheLimitBytes, &cached, &job.Attempts, &exhausted, &resolved, &job.CreatedAt, &job.UpdatedAt, &replaced, &processes); err != nil {
		return nil, err
	}
	if len(raw) > 512<<10 {
		return nil, errors.New("archive collection metadata exceeds limit")
	}
	if err := json.Unmarshal([]byte(raw), &job.Sources); err != nil {
		return nil, err
	}
	if err := validateArchiveCollectionSources(job.Sources); err != nil {
		return nil, err
	}
	if parsed, err := uuid.Parse(job.IntentToken); err != nil || parsed.String() != job.IntentToken {
		return nil, errors.New("invalid archive collection token")
	}
	if job.Attempts < 0 || job.Attempts > 100 || exhausted < 0 || exhausted > 1 || resolved < 0 || resolved > 1 || job.StartTime.IsZero() || job.CreatedAt.IsZero() || job.UpdatedAt.IsZero() {
		return nil, errors.New("invalid archive collection progress")
	}
	if len(cached) > 512<<10 {
		return nil, errors.New("archive collection cache metadata exceeds limit")
	}
	if err := json.Unmarshal([]byte(cached), &job.CachedSources); err != nil {
		return nil, err
	}
	if err := validateCollectionCacheMetadata(&job); err != nil {
		return nil, err
	}
	if replaced.Valid {
		if len(replaced.String) > 512<<10 {
			return nil, errors.New("archive collection replaced-source metadata exceeds limit")
		}
		if err := json.Unmarshal([]byte(replaced.String), &job.ReplacedSources); err != nil {
			return nil, err
		}
		if err := validateArchiveCollectionReplacedSources(job.Sources, job.ReplacedSources); err != nil {
			return nil, err
		}
	}
	decoded, err := decodeRunArchiveSourceProcesses(processes, job.Sources)
	if err != nil {
		return nil, err
	}
	job.SourceProcesses = decoded
	job.Exhausted = exhausted != 0
	job.Resolved = resolved != 0
	return &job, nil
}
func (s *SQLiteStore) GetRunArchiveCollection(testID string) (*RunArchiveCollectionIntent, error) {
	return scanRunArchiveCollection(s.db.QueryRow(`SELECT `+archiveCollectionColumns+currentArchiveCollection+` AND c.test_id = ?`, testID))
}

func (s *SQLiteStore) ListRunArchiveCollections(limit int, dueBefore time.Time) ([]*RunArchiveCollectionIntent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.Query(`SELECT `+archiveCollectionColumns+currentArchiveCollection+` AND t.status IN `+terminalRunStatusIn+` AND t.end_time IS NOT NULL
 AND c.resolved = 0 AND c.exhausted = 0 AND (c.attempts = 0 OR c.updated_at <= ?)
 AND NOT EXISTS(SELECT 1 FROM run_archives a WHERE a.test_id = c.test_id)
 AND NOT EXISTS(SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = c.test_id)
 ORDER BY c.updated_at, c.test_id LIMIT ?`, joinArgs(terminalRunStatusArgs, []any{dueBefore, limit})...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []*RunArchiveCollectionIntent
	for rows.Next() {
		job, err := scanRunArchiveCollection(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// ClaimRunArchiveCollectionAttempt counts attempts before any network I/O, so a
// crashing worker cannot reset the retry budget. The frozen token and attempt
// counter reject stale concurrent workers. Callers must additionally hold the
// shared source fence for the full I/O attempt.
func (s *SQLiteStore) ClaimRunArchiveCollectionAttempt(testID, token string, attempts int, leaseName, owner string) (bool, error) {
	if testID == "" || token == "" || attempts < 0 || attempts >= 100 || (leaseName == "") != (owner == "") {
		return false, errors.New("invalid collection attempt")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, owner)
		if err != nil || !held {
			return false, err
		}
	}
	slotCond := ""
	var slotArgs []any
	if expectedSlot != nil {
		// The primary may retry the collection of a worker row whose slot term
		// has ended, which adopts the row onto slot 0 (SO-30); every other
		// caller only its own slot's rows.
		rowSlot, allowed, err := archiveWorkRowSlotTx(tx, testID, *expectedSlot)
		if err != nil || !allowed {
			return false, err
		}
		slotCond = ` AND t.execution_slot = ?`
		slotArgs = []any{rowSlot}
	}
	result, err := tx.Exec(`UPDATE run_archive_collection_intents SET attempts = attempts + 1, updated_at = ?
 WHERE test_id = ? AND intent_token = ? AND attempts = ? AND exhausted = 0 AND resolved = 0
 AND EXISTS(SELECT 1 FROM tests t WHERE t.id = run_archive_collection_intents.test_id AND t.start_time = run_archive_collection_intents.test_start_time
 AND t.project_id = run_archive_collection_intents.project_id`+slotCond+` AND t.status IN `+terminalRunStatusIn+` AND t.end_time IS NOT NULL)
 AND NOT EXISTS(SELECT 1 FROM run_archives a WHERE a.test_id = run_archive_collection_intents.test_id)
 AND NOT EXISTS(SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = run_archive_collection_intents.test_id)`, joinArgs([]any{time.Now().UTC(), testID, token, attempts}, slotArgs, terminalRunStatusArgs)...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if count != 1 {
		// Nothing claimed: the primary's adoption of a worker row in this
		// transaction (archiveWorkRowSlotTx) is not committed without it.
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteStore) ExhaustRunArchiveCollection(testID, token string, attempts int, leaseName, owner string) (bool, error) {
	if testID == "" || token == "" || attempts <= 0 || attempts > 100 || (leaseName == "") != (owner == "") {
		return false, errors.New("invalid collection exhaustion")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, owner)
		if err != nil || !held {
			return false, err
		}
	}
	slotCond := ""
	var slotArgs []any
	if expectedSlot != nil {
		// Lock order as in completion: the run's project (key share) before
		// the test row.
		if err := keyShareRunProjectFirst(tx, testID); err != nil {
			return false, err
		}
		testQuery := `SELECT COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound') FROM tests WHERE id = ?`
		if s.db.dialect == storeDialectPostgres {
			testQuery += ` FOR UPDATE`
		}
		var currentSlot int
		var placementState string
		if err := tx.QueryRow(testQuery, testID).Scan(&currentSlot, &placementState); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
		// A worker row's collection is exhausted by its own slot while the row
		// is in its window or closed with archive work left (the rule
		// finalization applies to an initial job), or by the primary once the
		// slot's term has ended, which adopts the row onto slot 0 (SO-30).
		if currentSlot >= 1 && placementState != "in_window" && placementState != "completed" {
			return false, nil
		}
		if currentSlot != *expectedSlot {
			rowSlot, allowed, err := archiveWorkRowSlotTx(tx, testID, *expectedSlot)
			if err != nil || !allowed {
				return false, err
			}
			currentSlot = rowSlot
		}
		if currentSlot >= 1 {
			slotCond = ` AND t.execution_slot = ? AND (t.placement_state = 'in_window' OR t.placement_state = 'completed')`
		} else {
			slotCond = ` AND t.execution_slot = ?`
		}
		slotArgs = []any{currentSlot}
	}
	result, err := tx.Exec(`UPDATE run_archive_collection_intents SET exhausted = 1, updated_at = ? WHERE test_id = ? AND intent_token = ? AND attempts = ? AND exhausted = 0 AND resolved = 0 AND EXISTS(SELECT 1 FROM tests t WHERE t.id = run_archive_collection_intents.test_id AND t.start_time = run_archive_collection_intents.test_start_time
 AND t.project_id = run_archive_collection_intents.project_id`+slotCond+` AND t.status IN `+terminalRunStatusIn+` AND t.end_time IS NOT NULL)
 AND NOT EXISTS(SELECT 1 FROM run_archives a WHERE a.test_id = run_archive_collection_intents.test_id)
 AND NOT EXISTS(SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = run_archive_collection_intents.test_id)`, joinArgs([]any{time.Now().UTC(), testID, token, attempts}, slotArgs, terminalRunStatusArgs)...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if count == 1 {
		// Terminality already installed an unconfirmed archive marker in the
		// lifecycle transaction. Only after all bounded collection attempts are
		// exhausted can that marker become a definitive collection failure.
		if _, err := tx.Exec(`UPDATE run_archive_failures SET reason = ?, recorded_at = ?
			WHERE test_id = ? AND reason = ?`, RunArchiveFailureRemoteCollection,
			time.Now().UTC(), testID, RunArchiveFailureUnconfirmed); err != nil {
			return false, err
		}
		if err := closeTestPlacementWindowIfArchiveDoneTx(tx, testID); err != nil {
			return false, err
		}
	}
	if count != 1 {
		// Nothing exhausted: the primary's adoption of a worker row in this
		// transaction (archiveWorkRowSlotTx) is not committed without it.
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ReconcileExhaustedRunArchiveFailures upgrades terminal rows exhausted by an
// older controller that left only the atomic unconfirmed marker. The bounded
// repair is lease-fenced and never changes a published or pending archive.
func (s *SQLiteStore) ReconcileExhaustedRunArchiveFailures(leaseName, owner string, limit int) (int64, error) {
	if limit <= 0 || limit > 1000 || (leaseName == "") != (owner == "") {
		return 0, errors.New("invalid archive failure repair request")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var expectedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return 0, nil
		}
		expectedSlot = &slot
		held, err := schedulerLeaseHeldInTransaction(tx, s.db.dialect, leaseName, owner)
		if err != nil || !held {
			return 0, err
		}
	}
	slotCond := ""
	var args []any
	args = append(args, RunArchiveFailureRemoteCollection, time.Now().UTC(), RunArchiveFailureUnconfirmed, RunArchiveFailureUnconfirmed)
	if expectedSlot != nil {
		slotCond = ` AND t.execution_slot = ?`
		args = append(args, *expectedSlot)
	}
	args = append(args, limit)
	result, err := tx.Exec(`UPDATE run_archive_failures SET reason = ?, recorded_at = ?
		WHERE reason = ? AND test_id IN (
			SELECT f.test_id FROM run_archive_failures f
			JOIN run_archive_collection_intents c ON c.test_id = f.test_id
			JOIN tests t ON t.id = f.test_id
			WHERE f.reason = ? AND c.exhausted = 1 AND c.resolved = 0
			AND c.project_id = f.project_id AND c.test_start_time = f.test_start_time
			AND t.project_id = f.project_id
			AND t.start_time = f.test_start_time
			AND t.end_time = f.test_end_time AND t.status = f.test_status`+slotCond+`
			AND NOT EXISTS (SELECT 1 FROM run_archives a WHERE a.test_id = f.test_id)
			AND NOT EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = f.test_id)
			ORDER BY c.updated_at, f.test_id LIMIT ?
		)`, args...)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}
