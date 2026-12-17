package storage

// SQLite store — datapools. Split from sqlite.go (same package, behavior-preserving).

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (s *SQLiteStore) SaveDataPool(pool *SharedDataPool) error {
	if pool == nil {
		return errors.New("data pool is required")
	}
	pool.ID = strings.TrimSpace(pool.ID)
	if pool.ID == "" {
		return errors.New("data pool id is required")
	}
	pool.Name = strings.TrimSpace(pool.Name)
	if pool.Name == "" {
		return errors.New("data pool name is required")
	}
	if pool.CreatedAt.IsZero() {
		pool.CreatedAt = time.Now()
	}
	// Postgres timestamptz stores microseconds; without truncation the value
	// returned to clients (nanoseconds) can never Equal the stored CAS token.
	pool.CreatedAt = pool.CreatedAt.Truncate(time.Microsecond)
	pool.ProjectID = normalizeProjectID(pool.ProjectID)
	pool.UpdatedAt = time.Now().Truncate(time.Microsecond)
	schemaJSON, err := json.Marshal(pool.Schema)
	if err != nil {
		return fmt.Errorf("marshal data pool schema: %w", err)
	}
	columnsJSON, err := encodeDataPoolColumns(pool)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := lockProjectForOwnedMutation(tx, pool.ProjectID); err != nil {
		return err
	}
	ownerQuery := `SELECT project_id, updated_at FROM shared_data_pools WHERE id = ?`
	if tx.dialect == storeDialectPostgres {
		ownerQuery += ` FOR UPDATE`
	}
	var existingProjectID string
	var existingUpdatedAt time.Time
	err = tx.QueryRow(ownerQuery, pool.ID).Scan(&existingProjectID, &existingUpdatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && normalizeProjectID(existingProjectID) != pool.ProjectID {
		return fmt.Errorf("data pool %q already belongs to project %q", pool.ID, normalizeProjectID(existingProjectID))
	}
	if err == nil && !pool.UpdatedAt.After(existingUpdatedAt) {
		pool.UpdatedAt = existingUpdatedAt.Add(time.Microsecond)
	}
	result, err := tx.Exec(`INSERT INTO shared_data_pools (id, name, description, schema_json, columns_json, project_id, created_at, updated_at, archived_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description, schema_json=excluded.schema_json, columns_json=excluded.columns_json, updated_at=excluded.updated_at, archived_at=excluded.archived_at
		WHERE shared_data_pools.project_id = excluded.project_id`,
		pool.ID, pool.Name, pool.Description, string(schemaJSON), columnsJSON, pool.ProjectID, pool.CreatedAt, pool.UpdatedAt, pool.ArchivedAt)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("data pool %q belongs to another project", pool.ID)
	}
	return tx.Commit()
}

// ErrDataPoolIDExists reports that InsertDataPool found its id taken, in any
// project: the caller answers with that alone, never naming the owner.
var ErrDataPoolIDExists = errors.New("a data pool with this id already exists")

// InsertDataPool creates a data pool and never touches an existing one: when
// its id is taken (by an earlier attempt of the same client, or anyone), it
// returns ErrDataPoolIDExists and changes nothing. Two concurrent creates of
// one id therefore create it once.
func (s *SQLiteStore) InsertDataPool(pool *SharedDataPool) error {
	if pool == nil {
		return errors.New("data pool is required")
	}
	pool.ID = strings.TrimSpace(pool.ID)
	if pool.ID == "" {
		return errors.New("data pool id is required")
	}
	pool.Name = strings.TrimSpace(pool.Name)
	if pool.Name == "" {
		return errors.New("data pool name is required")
	}
	if pool.CreatedAt.IsZero() {
		pool.CreatedAt = time.Now()
	}
	pool.CreatedAt = pool.CreatedAt.Truncate(time.Microsecond)
	pool.ProjectID = normalizeProjectID(pool.ProjectID)
	// updated_at starts equal to created_at, exactly: a client that lost the
	// answer can then tell a data pool nobody edited since it was created.
	pool.UpdatedAt = pool.CreatedAt
	pool.ArchivedAt = nil
	schemaJSON, err := json.Marshal(pool.Schema)
	if err != nil {
		return fmt.Errorf("marshal data pool schema: %w", err)
	}
	columnsJSON, err := encodeDataPoolColumns(pool)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := lockProjectForOwnedMutation(tx, pool.ProjectID); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO shared_data_pools (id, name, description, schema_json, columns_json, project_id, created_at, updated_at, archived_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)
		ON CONFLICT(id) DO NOTHING`,
		pool.ID, pool.Name, pool.Description, string(schemaJSON), columnsJSON, pool.ProjectID, pool.CreatedAt, pool.UpdatedAt)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrDataPoolIDExists
	}
	return tx.Commit()
}

// UpdateDataPoolIfUnchanged updates editor-owned fields only when the durable
// row still matches the snapshot loaded by the caller. Project ownership is an
// immutable authorization boundary and is deliberately never rewritten.
//
// It leaves the column order as stored, since imports maintain it without
// moving updated_at; on success pool.Columns holds the stored order.
func (s *SQLiteStore) UpdateDataPoolIfUnchanged(pool *SharedDataPool, expectedUpdatedAt time.Time) (bool, error) {
	return s.updateDataPoolIfUnchanged(pool, expectedUpdatedAt, false)
}

// UpdateDataPoolAndColumnsIfUnchanged is UpdateDataPoolIfUnchanged that also
// replaces the column order with pool.Columns, for an editor that changed it.
func (s *SQLiteStore) UpdateDataPoolAndColumnsIfUnchanged(pool *SharedDataPool, expectedUpdatedAt time.Time) (bool, error) {
	return s.updateDataPoolIfUnchanged(pool, expectedUpdatedAt, true)
}

func (s *SQLiteStore) updateDataPoolIfUnchanged(pool *SharedDataPool, expectedUpdatedAt time.Time, setColumns bool) (bool, error) {
	if pool == nil {
		return false, errors.New("data pool is required")
	}
	pool.ID = strings.TrimSpace(pool.ID)
	if pool.ID == "" {
		return false, errors.New("data pool id is required")
	}
	pool.Name = strings.TrimSpace(pool.Name)
	if pool.Name == "" {
		return false, errors.New("data pool name is required")
	}
	if expectedUpdatedAt.IsZero() {
		return false, errors.New("expected data pool updated_at is required")
	}
	schemaJSON, err := json.Marshal(pool.Schema)
	if err != nil {
		return false, fmt.Errorf("marshal data pool schema: %w", err)
	}
	// The order is validated and written only when the caller replaces it.
	var columnsJSON any
	if setColumns {
		if columnsJSON, err = encodeDataPoolColumns(pool); err != nil {
			return false, err
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	pool.ProjectID = normalizeProjectID(pool.ProjectID)
	if _, err := lockProjectForOwnedMutation(tx, pool.ProjectID); err != nil {
		return false, err
	}
	var currentProjectID, currentColumnsJSON string
	var currentUpdatedAt time.Time
	var currentUpdatedRaw string
	currentQuery := `SELECT project_id, updated_at, CAST(updated_at AS TEXT), COALESCE(columns_json, '') FROM shared_data_pools WHERE id = ?`
	if tx.dialect == storeDialectPostgres {
		currentQuery += ` FOR UPDATE`
	}
	if err := tx.QueryRow(currentQuery, pool.ID).Scan(&currentProjectID, &currentUpdatedAt, &currentUpdatedRaw, &currentColumnsJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if normalizeProjectID(currentProjectID) != normalizeProjectID(pool.ProjectID) || !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return false, nil
	}
	pool.ProjectID = normalizeProjectID(currentProjectID)
	if !setColumns {
		pool.Columns = nil
		if err := decodeDataPoolColumns(pool, currentColumnsJSON); err != nil {
			return false, err
		}
	}
	// Microsecond truncation keeps the returned token matchable on Postgres.
	pool.UpdatedAt = time.Now().Truncate(time.Microsecond)
	if !pool.UpdatedAt.After(currentUpdatedAt) {
		pool.UpdatedAt = currentUpdatedAt.Add(time.Microsecond)
	}
	var result sql.Result
	if setColumns {
		result, err = tx.Exec(`UPDATE shared_data_pools SET name = ?, description = ?, schema_json = ?, columns_json = ?, archived_at = ?, updated_at = ?
		WHERE id = ? AND CAST(updated_at AS TEXT) = ?`, pool.Name, pool.Description, string(schemaJSON), columnsJSON, pool.ArchivedAt, pool.UpdatedAt, pool.ID, currentUpdatedRaw)
	} else {
		result, err = tx.Exec(`UPDATE shared_data_pools SET name = ?, description = ?, schema_json = ?, archived_at = ?, updated_at = ?
		WHERE id = ? AND CAST(updated_at AS TEXT) = ?`, pool.Name, pool.Description, string(schemaJSON), pool.ArchivedAt, pool.UpdatedAt, pool.ID, currentUpdatedRaw)
	}
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}
	return true, tx.Commit()
}

// UpdateDataPoolColumnsIfUnchanged replaces a pool's column order when it
// still equals expected. The order is a display hint maintained by imports, so
// it leaves updated_at, the editor's token for name and archive changes, alone.
func (s *SQLiteStore) UpdateDataPoolColumnsIfUnchanged(poolID string, expected, columns []string) (bool, error) {
	expectedJSON, err := encodeDataPoolColumns(&SharedDataPool{Columns: expected})
	if err != nil {
		return false, err
	}
	columnsJSON, err := encodeDataPoolColumns(&SharedDataPool{Columns: columns})
	if err != nil {
		return false, err
	}
	expectedText, _ := expectedJSON.(string)
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := lockDataPoolParentForMutation(tx, poolID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	result, err := tx.Exec(`UPDATE shared_data_pools SET columns_json = ? WHERE id = ? AND COALESCE(columns_json, '') = ?`, columnsJSON, poolID, expectedText)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}
	return true, tx.Commit()
}

func (s *SQLiteStore) GetDataPool(id string) (*SharedDataPool, error) {
	var pool SharedDataPool
	var schemaJSON, columnsJSON string
	err := s.db.QueryRow(`SELECT id, name, COALESCE(description, ''), COALESCE(schema_json, ''), COALESCE(columns_json, ''), project_id, created_at, updated_at, archived_at FROM shared_data_pools WHERE id = ?`, id).Scan(
		&pool.ID, &pool.Name, &pool.Description, &schemaJSON, &columnsJSON, &pool.ProjectID, &pool.CreatedAt, &pool.UpdatedAt, &pool.ArchivedAt)
	if err != nil {
		return nil, err
	}
	pool.ProjectID = normalizeProjectID(pool.ProjectID)
	if schemaJSON != "" && schemaJSON != "null" {
		if err := json.Unmarshal([]byte(schemaJSON), &pool.Schema); err != nil {
			return nil, fmt.Errorf("decode data pool %s schema: %w", id, err)
		}
	}
	if err := decodeDataPoolColumns(&pool, columnsJSON); err != nil {
		return nil, err
	}
	return &pool, nil
}

func (s *SQLiteStore) ListDataPools(includeArchived bool) ([]*SharedDataPool, error) {
	entries, err := s.listDataPools(includeArchived, AllProjects)
	return dataPoolsOfEntries(entries), err
}

func (s *SQLiteStore) ListDataPoolsForProject(includeArchived bool, projectID string) ([]*SharedDataPool, error) {
	entries, err := s.listDataPools(includeArchived, normalizeProjectID(projectID))
	return dataPoolsOfEntries(entries), err
}

// DataPoolListEntry is a pool as a listing shows it: the pool and its stored
// row count. The count includes rows a run skips (consumed, disabled and the
// like); it is the same number a rows read reports as its total.
type DataPoolListEntry struct {
	Pool     *SharedDataPool
	RowCount int64
}

// ListDataPoolEntries lists pools with their row counts: every project's
// for AllProjects, as ListDataPools does, else that project's. An empty
// projectID is rejected with ErrProjectScopeRequired.
// Listings read the count here rather than from SharedDataPool so a client
// can never send one on create.
func (s *SQLiteStore) ListDataPoolEntries(includeArchived bool, projectID string) ([]DataPoolListEntry, error) {
	return s.listDataPools(includeArchived, projectID)
}

func dataPoolsOfEntries(entries []DataPoolListEntry) []*SharedDataPool {
	if entries == nil {
		return nil
	}
	pools := make([]*SharedDataPool, 0, len(entries))
	for _, entry := range entries {
		pools = append(pools, entry.Pool)
	}
	return pools
}

func (s *SQLiteStore) listDataPools(includeArchived bool, projectID string) ([]DataPoolListEntry, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	query := `SELECT id, name, COALESCE(description, ''), COALESCE(schema_json, ''), COALESCE(columns_json, ''), project_id, created_at, updated_at, archived_at, COALESCE(row_count, 0) FROM shared_data_pools`
	args := make([]any, 0, 2)
	if !allProjects {
		query += ` WHERE project_id = ?`
		args = append(args, normalizeProjectID(projectFilter))
	}
	if !includeArchived {
		if allProjects {
			query += ` WHERE archived_at IS NULL`
		} else {
			query += ` AND archived_at IS NULL`
		}
	}
	query += ` ORDER BY updated_at DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pools []DataPoolListEntry
	for rows.Next() {
		var pool SharedDataPool
		var schemaJSON, columnsJSON string
		var rowCount int64
		if err := rows.Scan(&pool.ID, &pool.Name, &pool.Description, &schemaJSON, &columnsJSON, &pool.ProjectID, &pool.CreatedAt, &pool.UpdatedAt, &pool.ArchivedAt, &rowCount); err != nil {
			return nil, err
		}
		pool.ProjectID = normalizeProjectID(pool.ProjectID)
		if schemaJSON != "" && schemaJSON != "null" {
			if err := json.Unmarshal([]byte(schemaJSON), &pool.Schema); err != nil {
				return nil, fmt.Errorf("decode data pool %s schema: %w", pool.ID, err)
			}
		}
		if err := decodeDataPoolColumns(&pool, columnsJSON); err != nil {
			return nil, err
		}
		pools = append(pools, DataPoolListEntry{Pool: &pool, RowCount: rowCount})
	}
	return pools, rows.Err()
}

// MaxDataPoolColumns matches the engine's per-data-source column cap.
const MaxDataPoolColumns = 4_096

// NormalizeDataPoolColumns trims names and drops blanks and repeats, keeping
// the first occurrence. Names are case-sensitive, like row keys.
func NormalizeDataPoolColumns(columns []string) ([]string, error) {
	if len(columns) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(columns))
	normalized := make([]string, 0, len(columns))
	for _, column := range columns {
		column = strings.TrimSpace(column)
		if column == "" {
			continue
		}
		if _, dup := seen[column]; dup {
			continue
		}
		seen[column] = struct{}{}
		normalized = append(normalized, column)
	}
	if len(normalized) > MaxDataPoolColumns {
		return nil, fmt.Errorf("a data pool can have at most %d columns", MaxDataPoolColumns)
	}
	if len(normalized) == 0 {
		return nil, nil
	}
	return normalized, nil
}

func encodeDataPoolColumns(pool *SharedDataPool) (any, error) {
	columns, err := NormalizeDataPoolColumns(pool.Columns)
	if err != nil {
		return nil, err
	}
	pool.Columns = columns
	if len(columns) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(columns)
	if err != nil {
		return nil, fmt.Errorf("marshal data pool columns: %w", err)
	}
	return string(encoded), nil
}

func decodeDataPoolColumns(pool *SharedDataPool, columnsJSON string) error {
	if columnsJSON == "" || columnsJSON == "null" {
		return nil
	}
	if err := json.Unmarshal([]byte(columnsJSON), &pool.Columns); err != nil {
		return fmt.Errorf("decode data pool %s columns: %w", pool.ID, err)
	}
	return nil
}

func (s *SQLiteStore) DeleteDataPool(id string) error {
	return s.deleteDataPool(id, nil)
}

// ErrDataPoolChanged reports that a conditional write found the data pool
// other than the caller expected.
var ErrDataPoolChanged = errors.New("the data pool changed since it was read")

// DataPoolExpectation is what a conditional write expects of a data pool:
// each set field must match, or the write changes nothing.
type DataPoolExpectation struct {
	// UpdatedAt is its edit token (updated_at), when set.
	UpdatedAt *time.Time
	// RowsRevision is its rows revision (as the row pages report it), when set.
	RowsRevision string
	// Columns is its column list, in order, when HasColumns.
	Columns    []string
	HasColumns bool
}

// DeleteDataPoolIfUnchanged deletes a data pool only while it is exactly as
// expected, checked under the same pool and project lock the delete takes:
// otherwise it returns ErrDataPoolChanged and deletes nothing.
func (s *SQLiteStore) DeleteDataPoolIfUnchanged(id string, expect DataPoolExpectation) error {
	return s.deleteDataPool(id, &expect)
}

// dataPoolMatchesTx reports whether the locked data pool is as expected.
func dataPoolMatchesTx(tx *storeTx, id string, expect DataPoolExpectation) (bool, error) {
	var updatedAt time.Time
	var revision int64
	var columnsJSON sql.NullString
	if err := tx.QueryRow(`SELECT updated_at, rows_revision, columns_json FROM shared_data_pools WHERE id = ?`, id).Scan(&updatedAt, &revision, &columnsJSON); err != nil {
		return false, err
	}
	if expect.UpdatedAt != nil && !updatedAt.Equal(*expect.UpdatedAt) {
		return false, nil
	}
	if expect.RowsRevision != "" && strconv.FormatInt(revision, 10) != expect.RowsRevision {
		return false, nil
	}
	if expect.HasColumns {
		current := &SharedDataPool{ID: id}
		if err := decodeDataPoolColumns(current, columnsJSON.String); err != nil {
			return false, err
		}
		if !slices.Equal(current.Columns, expect.Columns) {
			return false, nil
		}
	}
	return true, nil
}

func (s *SQLiteStore) deleteDataPool(id string, expect *DataPoolExpectation) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("data pool id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := lockDataPoolParentForMutation(tx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if expect != nil {
		matches, err := dataPoolMatchesTx(tx, id, *expect)
		if err != nil {
			return err
		}
		if !matches {
			return ErrDataPoolChanged
		}
	}
	// Scenario data bindings are retired (migration 107 deleted them), so
	// only script links keep a pool. A stray row an older controller wrote
	// during a rolling upgrade would still block the delete by foreign key:
	// it goes with the pool.
	if _, err := tx.Exec(`DELETE FROM scenario_data_pool_bindings WHERE pool_id = ?`, id); err != nil {
		return err
	}
	// The project row lock taken above pairs with script writes, which take it
	// before checking their links: no script can link this pool after the scan.
	linkingScripts, linkCount, err := scriptsLinkingDataPoolTx(tx, id)
	if err != nil {
		return err
	}
	if linkCount > 0 {
		return dataPoolLinkedError(linkingScripts, linkCount)
	}
	if _, err := tx.Exec(`DELETE FROM shared_data_pool_rows WHERE pool_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM shared_data_pools WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// DataPoolRowsMutationValidator validates the complete candidate pool snapshot
// inside the same parent-locked transaction as a direct row mutation.
type DataPoolRowsMutationValidator func(rows []*SharedDataPoolRow) error

// DataPoolSchemaRowsMutationValidator validates a candidate pool snapshot
// together with the pool's locked declared Columns inside the mutation tx.
type DataPoolSchemaRowsMutationValidator func(declaredColumns []string, rows []*SharedDataPoolRow) error

func readLockedDataPoolColumnsTx(tx *storeTx, poolID string) ([]string, error) {
	poolHeader := SharedDataPool{ID: poolID}
	var colsJSON string
	if err := tx.QueryRow(`SELECT COALESCE(columns_json, '') FROM shared_data_pools WHERE id = ?`, poolID).Scan(&colsJSON); err != nil {
		return nil, err
	}
	if err := decodeDataPoolColumns(&poolHeader, colsJSON); err != nil {
		return nil, err
	}
	return poolHeader.Columns, nil
}

func (s *SQLiteStore) SaveDataPoolRow(row *SharedDataPoolRow) error {
	return s.saveDataPoolRow(row, nil)
}

// SaveDataPoolRowIfValid rolls back the row write when validate rejects the
// resulting full-pool snapshot. The parent pool lock serializes this validation
// with every built-in direct and bulk row mutation.
func (s *SQLiteStore) SaveDataPoolRowIfValid(row *SharedDataPoolRow, validate DataPoolRowsMutationValidator) error {
	if validate == nil {
		return errors.New("data pool row validator is required")
	}
	return s.saveDataPoolRow(row, func(_ []string, rows []*SharedDataPoolRow) error {
		return validate(rows)
	})
}

// SaveDataPoolRowWithPoolValidator validates the candidate snapshot against the
// pool's authoritative locked Columns inside the same transaction.
func (s *SQLiteStore) SaveDataPoolRowWithPoolValidator(row *SharedDataPoolRow, validate DataPoolSchemaRowsMutationValidator) error {
	if validate == nil {
		return errors.New("data pool row validator is required")
	}
	return s.saveDataPoolRow(row, validate)
}

func (s *SQLiteStore) saveDataPoolRow(row *SharedDataPoolRow, validate DataPoolSchemaRowsMutationValidator) error {
	if row == nil {
		return errors.New("data pool row is required")
	}
	row.ID = strings.TrimSpace(row.ID)
	if row.ID == "" {
		return errors.New("data pool row id is required")
	}
	row.PoolID = strings.TrimSpace(row.PoolID)
	if row.PoolID == "" {
		return errors.New("data pool id is required")
	}
	if row.Data == nil {
		row.Data = map[string]string{}
	}
	if row.Status == "" {
		row.Status = "active"
	}
	if row.Version <= 0 {
		row.Version = 1
	}
	if row.CreatedAt.IsZero() {
		row.CreatedAt = time.Now()
	}
	row.CreatedAt = row.CreatedAt.Truncate(time.Microsecond)
	row.UpdatedAt = time.Now().Truncate(time.Microsecond)
	dataJSON, err := json.Marshal(row.Data)
	if err != nil {
		return fmt.Errorf("marshal data pool row: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := lockDataPoolParentForMutation(tx, row.PoolID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("data pool not found: %s", row.PoolID)
		}
		return err
	}
	var existingPoolID string
	rowQuery := `SELECT pool_id FROM shared_data_pool_rows WHERE id = ?`
	if tx.dialect == storeDialectPostgres {
		rowQuery += ` FOR UPDATE`
	}
	err = tx.QueryRow(rowQuery, row.ID).Scan(&existingPoolID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	isNew := errors.Is(err, sql.ErrNoRows)
	if err == nil && existingPoolID != row.PoolID {
		return fmt.Errorf("data pool row %q belongs to pool %q, not %q", row.ID, existingPoolID, row.PoolID)
	}
	if isNew {
		// A new row must sort after every existing row even when a prior bulk
		// import future-dated created_at with its base+i staggering.
		maxCreated, hasRows, maxErr := maxDataPoolRowCreatedAt(tx, row.PoolID)
		if maxErr != nil {
			return maxErr
		}
		if hasRows && !row.CreatedAt.After(maxCreated) {
			row.CreatedAt = maxCreated.Add(time.Microsecond)
			row.UpdatedAt = row.CreatedAt
		}
	}
	result, err := tx.Exec(`INSERT INTO shared_data_pool_rows (id, pool_id, data_json, status, version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET data_json=excluded.data_json, status=excluded.status, version=shared_data_pool_rows.version + 1, updated_at=excluded.updated_at
		WHERE shared_data_pool_rows.pool_id = excluded.pool_id`,
		row.ID, row.PoolID, string(dataJSON), row.Status, row.Version, row.CreatedAt, row.UpdatedAt)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected == 0 {
		return fmt.Errorf("data pool row %q belongs to another pool", row.ID)
	}
	if validate != nil {
		declaredCols, err := readLockedDataPoolColumnsTx(tx, row.PoolID)
		if err != nil {
			return err
		}
		rows, err := listDataPoolRowsTx(tx, row.PoolID)
		if err != nil {
			return err
		}
		if err := validate(declaredCols, rows); err != nil {
			return fmt.Errorf("validate data pool runtime shape: %w", err)
		}
	}
	countDelta := 0
	if isNew {
		countDelta = 1
	}
	if err := advanceDataPoolRowsPageState(tx, row.PoolID, countDelta); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateDataPoolRowIfVersion performs an ownership-scoped optimistic update.
// The row version is the public concurrency token; a stale editor cannot
// silently overwrite a newer row or move it between pools.
func (s *SQLiteStore) UpdateDataPoolRowIfVersion(poolID string, row *SharedDataPoolRow, expectedVersion int) (bool, error) {
	return s.updateDataPoolRowIfVersion(poolID, row, expectedVersion, nil)
}

// UpdateDataPoolRowIfVersionAndValid combines row-version CAS with whole-pool
// runtime validation. A stale version or invalid candidate leaves both the row
// and the O(1) paging counters unchanged.
func (s *SQLiteStore) UpdateDataPoolRowIfVersionAndValid(poolID string, row *SharedDataPoolRow, expectedVersion int, validate DataPoolRowsMutationValidator) (bool, error) {
	if validate == nil {
		return false, errors.New("data pool row validator is required")
	}
	return s.updateDataPoolRowIfVersion(poolID, row, expectedVersion, func(_ []string, rows []*SharedDataPoolRow) error {
		return validate(rows)
	})
}

// UpdateDataPoolRowIfVersionWithPoolValidator validates the updated snapshot
// against the pool's authoritative locked Columns inside the mutation tx.
func (s *SQLiteStore) UpdateDataPoolRowIfVersionWithPoolValidator(poolID string, row *SharedDataPoolRow, expectedVersion int, validate DataPoolSchemaRowsMutationValidator) (bool, error) {
	if validate == nil {
		return false, errors.New("data pool row validator is required")
	}
	return s.updateDataPoolRowIfVersion(poolID, row, expectedVersion, validate)
}

func (s *SQLiteStore) updateDataPoolRowIfVersion(poolID string, row *SharedDataPoolRow, expectedVersion int, validate DataPoolSchemaRowsMutationValidator) (bool, error) {
	if row == nil {
		return false, errors.New("data pool row is required")
	}
	row.ID = strings.TrimSpace(row.ID)
	poolID = strings.TrimSpace(poolID)
	row.PoolID = strings.TrimSpace(row.PoolID)
	if row.ID == "" {
		return false, errors.New("data pool row id is required")
	}
	if poolID == "" || row.PoolID != poolID {
		return false, errors.New("data pool id is required")
	}
	if expectedVersion <= 0 {
		return false, errors.New("expected data pool row version must be positive")
	}
	if row.Data == nil {
		row.Data = map[string]string{}
	}
	if row.Status == "" {
		row.Status = "active"
	}
	dataJSON, err := json.Marshal(row.Data)
	if err != nil {
		return false, fmt.Errorf("marshal data pool row: %w", err)
	}
	row.UpdatedAt = time.Now().Truncate(time.Microsecond)
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := lockDataPoolParentForMutation(tx, poolID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	result, err := tx.Exec(`UPDATE shared_data_pool_rows
		SET data_json = ?, status = ?, version = version + 1, updated_at = ?
		WHERE id = ? AND pool_id = ? AND version = ?`, string(dataJSON), row.Status, row.UpdatedAt, row.ID, poolID, expectedVersion)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}
	if validate != nil {
		declaredCols, err := readLockedDataPoolColumnsTx(tx, poolID)
		if err != nil {
			return false, err
		}
		rows, err := listDataPoolRowsTx(tx, poolID)
		if err != nil {
			return false, err
		}
		if err := validate(declaredCols, rows); err != nil {
			return false, fmt.Errorf("validate data pool runtime shape: %w", err)
		}
	}
	if err := advanceDataPoolRowsPageState(tx, poolID, 0); err != nil {
		return false, err
	}
	row.Version = expectedVersion + 1
	return true, tx.Commit()
}

func (s *SQLiteStore) ListDataPoolRows(poolID string) ([]*SharedDataPoolRow, error) {
	return s.listDataPoolRows(poolID, 0, 0)
}

// ListDataPoolRowsPage is the bounded API-facing projection. Internal load
// execution keeps using ListDataPoolRows because it intentionally consumes the
// complete pool.
func (s *SQLiteStore) ListDataPoolRowsPage(poolID string, limit, offset int) ([]*SharedDataPoolRow, error) {
	if limit <= 0 {
		return []*SharedDataPoolRow{}, nil
	}
	if offset < 0 {
		offset = 0
	}
	return s.listDataPoolRows(poolID, limit, offset)
}

func (s *SQLiteStore) listDataPoolRows(poolID string, limit, offset int) ([]*SharedDataPoolRow, error) {
	query := `SELECT id, pool_id, data_json, COALESCE(status, ''), COALESCE(version, 1), created_at, updated_at FROM shared_data_pool_rows WHERE pool_id = ? ORDER BY created_at ASC, id ASC`
	args := []any{poolID}
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}
	return s.scanDataPoolRows(query, args...)
}

// ListDataPoolRowsPageAfter returns the next page in the pool's stored sort
// order, so full-pool sweeps (export) avoid O(n²) OFFSET rescans. afterKey is
// the opaque cursor returned by the previous call ("" for the first page);
// afterID is the last row's id.
//
// On SQLite the cursor is the row's raw stored created_at text: legacy rows
// were written through time.String() and carry Go monotonic-clock suffixes
// ("… m=+1.23") that a re-bound time.Time can never equal, so only stored-text
// vs stored-text comparison is consistent with the column's own (text) sort
// order. Postgres stores real microsecond timestamps, so the cursor round-trips
// through RFC3339Nano and compares natively.
func (s *SQLiteStore) ListDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) ([]*SharedDataPoolRow, string, error) {
	return s.listDataPoolRowsPageAfter(poolID, afterKey, afterID, limit, false)
}

// inactiveDataPoolRowStatuses are the row statuses a run does not read.
// Matching trims spaces and ignores letter case.
var inactiveDataPoolRowStatuses = []string{"consumed", "used", "disabled", "inactive", "exhausted"}

// IsActiveDataPoolRowStatus reports whether a row with this status is one a
// run reads.
func IsActiveDataPoolRowStatus(status string) bool {
	normalized := strings.ToLower(strings.TrimSpace(status))
	for _, inactive := range inactiveDataPoolRowStatuses {
		if normalized == inactive {
			return false
		}
	}
	return true
}

// certainlyInactiveDataPoolRowSQL is true for a row whose status is one of
// inactiveDataPoolRowStatuses with only spaces around it and only ASCII
// letter case changed. Every such row is inactive by IsActiveDataPoolRowStatus
// too, so the database may skip it unread. The SQL is deliberately narrower
// than the Go rule, which also trims tabs, newlines and other Unicode spaces:
// TRIM removes only spaces, and LOWER is ASCII-only in SQLite and
// locale-dependent in Postgres, so neither is used to decide. Each letter is
// matched by an explicit [xX] class instead, which GLOB (SQLite) and SIMILAR
// TO (Postgres) read the same way. Callers apply the Go rule to what the
// database returns, so the two always agree.
func (s *SQLiteStore) certainlyInactiveDataPoolRowSQL() string {
	operator := "GLOB"
	if s.db.dialect == storeDialectPostgres {
		operator = "SIMILAR TO"
	}
	parts := make([]string, len(inactiveDataPoolRowStatuses))
	for i, status := range inactiveDataPoolRowStatuses {
		var pattern strings.Builder
		for _, letter := range status {
			pattern.WriteString("[" + string(letter) + strings.ToUpper(string(letter)) + "]")
		}
		parts[i] = "TRIM(COALESCE(status, '')) " + operator + " '" + pattern.String() + "'"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// ActiveDataPoolRowsPage is one page of ListActiveDataPoolRowsPageAfter.
type ActiveDataPoolRowsPage struct {
	// Rows are the page's active rows, by IsActiveDataPoolRowStatus.
	Rows []*SharedDataPoolRow
	// Scanned is how many rows the database returned for the page, active
	// or not (at most the limit); fewer than the limit means the end.
	Scanned int
	// NextKey and NextID continue after the last row scanned.
	NextKey string
	NextID  string
}

// ListActiveDataPoolRowsPageAfter pages a data pool's active rows in stored
// order, with the cursor ListDataPoolRowsPageAfter uses. The database skips
// rows whose status is plainly inactive, so a data pool whose first rows are
// all disabled is not read row by row to reach its active ones; a status the
// database cannot judge (one padded with tabs, say) is read and judged here.
func (s *SQLiteStore) ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) (ActiveDataPoolRowsPage, error) {
	rows, nextKey, err := s.listDataPoolRowsPageAfter(poolID, afterKey, afterID, limit, true)
	if err != nil {
		return ActiveDataPoolRowsPage{}, err
	}
	page := ActiveDataPoolRowsPage{Scanned: len(rows), NextKey: nextKey, NextID: afterID}
	if len(rows) > 0 {
		page.NextID = rows[len(rows)-1].ID
	}
	for _, row := range rows {
		if IsActiveDataPoolRowStatus(row.Status) {
			page.Rows = append(page.Rows, row)
		}
	}
	return page, nil
}

// CountActiveDataPoolRows counts a data pool's active rows, by
// IsActiveDataPoolRowStatus, without reading them: the database counts by
// status and the few distinct statuses are judged here.
func (s *SQLiteStore) CountActiveDataPoolRows(poolID string) (int, error) {
	rows, err := s.db.Query(`SELECT COALESCE(status, ''), COUNT(*) FROM shared_data_pool_rows
		WHERE pool_id = ? AND NOT `+s.certainlyInactiveDataPoolRowSQL()+`
		GROUP BY COALESCE(status, '')`, poolID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return 0, err
		}
		if IsActiveDataPoolRowStatus(status) {
			total += count
		}
	}
	return total, rows.Err()
}

// DataPoolRowsRevisionOf is DataPoolRowsRevision computed over rows already
// read with ListDataPoolRows (every status), so a caller can record the
// revision of exactly the rows it read without reading them twice.
func DataPoolRowsRevisionOf(rows []*SharedDataPoolRow) (string, error) {
	return dataPoolRowsRevision(rows)
}

func (s *SQLiteStore) listDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int, activeOnly bool) ([]*SharedDataPoolRow, string, error) {
	if limit <= 0 {
		return []*SharedDataPoolRow{}, afterKey, nil
	}
	var cursor any = afterKey
	if s.db.dialect == storeDialectPostgres {
		parsed := time.Time{}
		if afterKey != "" {
			var err error
			parsed, err = time.Parse(time.RFC3339Nano, afterKey)
			if err != nil {
				return nil, "", fmt.Errorf("invalid data pool row cursor %q: %w", afterKey, err)
			}
		}
		cursor = parsed
	}
	// The ORDER BY names the table: Postgres names the CAST output column
	// created_at too, which makes a bare created_at ambiguous there.
	statusFilter := ""
	if activeOnly {
		statusFilter = " AND NOT " + s.certainlyInactiveDataPoolRowSQL()
	}
	rows, err := s.db.Query(`SELECT id, pool_id, data_json, COALESCE(status, ''), COALESCE(version, 1), created_at, updated_at, CAST(created_at AS TEXT)
		FROM shared_data_pool_rows
		WHERE pool_id = ? AND (created_at > ? OR (created_at = ? AND id > ?))`+statusFilter+`
		ORDER BY shared_data_pool_rows.created_at ASC, shared_data_pool_rows.id ASC LIMIT ?`, poolID, cursor, cursor, afterID, limit)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []*SharedDataPoolRow
	nextKey := afterKey
	for rows.Next() {
		var row SharedDataPoolRow
		var dataJSON string
		var rawCreated string
		if err := rows.Scan(&row.ID, &row.PoolID, &dataJSON, &row.Status, &row.Version, &row.CreatedAt, &row.UpdatedAt, &rawCreated); err != nil {
			return nil, "", err
		}
		if dataJSON != "" && dataJSON != "null" {
			if err := json.Unmarshal([]byte(dataJSON), &row.Data); err != nil {
				return nil, "", fmt.Errorf("decode data pool row %s: %w", row.ID, err)
			}
		}
		if row.Data == nil {
			row.Data = map[string]string{}
		}
		out = append(out, &row)
		if s.db.dialect == storeDialectPostgres {
			nextKey = row.CreatedAt.Format(time.RFC3339Nano)
		} else {
			nextKey = rawCreated
		}
	}
	return out, nextKey, rows.Err()
}

func (s *SQLiteStore) scanDataPoolRows(query string, args ...any) ([]*SharedDataPoolRow, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	return scanDataPoolRowsResult(rows)
}

func listDataPoolRowsTx(tx *storeTx, poolID string) ([]*SharedDataPoolRow, error) {
	rows, err := tx.Query(`SELECT id, pool_id, data_json, COALESCE(status, ''), COALESCE(version, 1), created_at, updated_at
		FROM shared_data_pool_rows WHERE pool_id = ? ORDER BY created_at ASC, id ASC`, poolID)
	if err != nil {
		return nil, err
	}
	return scanDataPoolRowsResult(rows)
}

func scanDataPoolRowsResult(rows *sql.Rows) ([]*SharedDataPoolRow, error) {
	defer rows.Close()
	var out []*SharedDataPoolRow
	for rows.Next() {
		var row SharedDataPoolRow
		var dataJSON string
		if err := rows.Scan(&row.ID, &row.PoolID, &dataJSON, &row.Status, &row.Version, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		if dataJSON != "" && dataJSON != "null" {
			if err := json.Unmarshal([]byte(dataJSON), &row.Data); err != nil {
				return nil, fmt.Errorf("decode data pool row %s: %w", row.ID, err)
			}
		}
		if row.Data == nil {
			row.Data = map[string]string{}
		}
		out = append(out, &row)
	}
	return out, rows.Err()
}

// CountDataPoolRows returns the durable O(1) row count maintained by every
// supported mutation. The scalar subquery preserves the historical missing
// pool behavior (zero rows, nil error) of COUNT(*) on the child table.
func (s *SQLiteStore) CountDataPoolRows(poolID string) (int, error) {
	var count int
	if err := s.db.QueryRow(`SELECT COALESCE((SELECT row_count FROM shared_data_pools WHERE id = ?), 0)`, poolID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// DataPoolRowsPageState returns the durable O(1) generation and count used to
// fence keyset pages. Unlike DataPoolRowsRevision, it never scans or hashes the
// pool contents on a read path.
func (s *SQLiteStore) DataPoolRowsPageState(poolID string) (string, int, error) {
	var revision int64
	var count int
	if err := s.db.QueryRow(`SELECT rows_revision, row_count FROM shared_data_pools WHERE id = ?`, poolID).Scan(&revision, &count); err != nil {
		return "", 0, err
	}
	return strconv.FormatInt(revision, 10), count, nil
}

// DataPoolRowsRevision returns a content/version fingerprint and row count from
// one database statement. Bulk replace uses it as an optimistic token so a
// concurrent same-count update or delete+add cannot be silently erased.
func (s *SQLiteStore) DataPoolRowsRevision(poolID string) (string, int, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(status, ''), COALESCE(version, 1), data_json
		FROM shared_data_pool_rows WHERE pool_id = ? ORDER BY id ASC`, poolID)
	if err != nil {
		return "", 0, err
	}
	return scanDataPoolRowsRevision(rows)
}

func advanceDataPoolRowsPageState(tx *storeTx, poolID string, countDelta int) error {
	result, err := tx.Exec(`UPDATE shared_data_pools
		SET rows_revision = rows_revision + 1, row_count = row_count + ?
		WHERE id = ? AND row_count + ? >= 0`, countDelta, poolID, countDelta)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("failed to advance data pool row paging state for %q", poolID)
	}
	return nil
}

// BulkReplaceDataPoolRows inserts rows in a single transaction, optionally
// deleting the pool's existing rows first. It exists for CSV import: looping
// SaveDataPoolRow would open a transaction and take the project+pool locks per
// row. File order is preserved by staggering created_at, which the row listing
// orders on.
func (s *SQLiteStore) BulkReplaceDataPoolRows(poolID string, rows []*SharedDataPoolRow, replace bool) error {
	_, err := s.bulkReplaceDataPoolRows(poolID, rows, replace, -1, "", nil)
	return err
}

// BulkReplaceDataPoolRowsIfCount closes the import preparation window: the
// caller validates a snapshot, then this method verifies under the pool lock
// that no row was added or removed before applying the append/replace.
func (s *SQLiteStore) BulkReplaceDataPoolRowsIfCount(poolID string, rows []*SharedDataPoolRow, replace bool, expectedExistingRows int) (bool, error) {
	if expectedExistingRows < 0 {
		return false, errors.New("expected existing data pool row count must be non-negative")
	}
	return s.bulkReplaceDataPoolRows(poolID, rows, replace, expectedExistingRows, "", nil)
}

// BulkReplaceDataPoolRowsIfRevision applies a full replacement only when the
// pool's row identities, versions, statuses, and data still match the snapshot
// fingerprint captured while the import was prepared.
func (s *SQLiteStore) BulkReplaceDataPoolRowsIfRevision(poolID string, rows []*SharedDataPoolRow, expectedRevision string) (bool, error) {
	if strings.TrimSpace(expectedRevision) == "" {
		return false, errors.New("expected data pool row revision is required")
	}
	return s.bulkReplaceDataPoolRows(poolID, rows, true, -1, expectedRevision, nil)
}

// BulkAppendDataPoolRowsIfUnchanged protects the whole-pool shape check done by
// CSV append imports. A row update or a delete+add can leave COUNT(*) unchanged
// while changing columns or bytes enough to cross an engine limit, so count
// alone is not a sufficient optimistic token for append.
func (s *SQLiteStore) BulkAppendDataPoolRowsIfUnchanged(poolID string, rows, expectedExistingRows []*SharedDataPoolRow) (bool, error) {
	expectedRevision, err := dataPoolRowsRevision(expectedExistingRows)
	if err != nil {
		return false, err
	}
	return s.bulkReplaceDataPoolRows(poolID, rows, false, -1, expectedRevision, nil)
}

// DataPoolBulkWriteGuard is what a guarded bulk row write requires of a data
// pool and its rows. All of it is checked under the lock the write takes, so
// nothing can change between the check and the write.
type DataPoolBulkWriteGuard struct {
	// Expect is the data pool as the caller's client read it: its edit
	// token, rows revision and columns, each when set. A data pool that is
	// otherwise, or gone, is ErrDataPoolChanged.
	Expect DataPoolExpectation
	// ExistingRowCount, when HasExistingRowCount, is the number of rows the
	// caller prepared the write against.
	ExistingRowCount    int
	HasExistingRowCount bool
	// ExistingRowsFingerprint, when set, fingerprints the rows the caller
	// prepared the write against, as DataPoolRowsRevision and
	// DataPoolRowsRevisionOf do.
	ExistingRowsFingerprint string
}

// BulkWriteDataPoolRowsIfUnchanged is the bulk row write of an import whose
// client named the data pool as it read it. Under the same pool and project
// lock the write takes, it checks guard.Expect (ErrDataPoolChanged when the
// data pool is otherwise, and nothing is written), then the rows the caller
// prepared against (false, with nothing written, when they changed), and
// only then appends the rows or, with replace, replaces the existing ones.
func (s *SQLiteStore) BulkWriteDataPoolRowsIfUnchanged(poolID string, rows []*SharedDataPoolRow, replace bool, guard DataPoolBulkWriteGuard) (bool, error) {
	expectedExistingRows := -1
	if guard.HasExistingRowCount {
		if guard.ExistingRowCount < 0 {
			return false, errors.New("expected existing data pool row count must be non-negative")
		}
		expectedExistingRows = guard.ExistingRowCount
	}
	return s.bulkReplaceDataPoolRows(poolID, rows, replace, expectedExistingRows, strings.TrimSpace(guard.ExistingRowsFingerprint), &guard.Expect)
}

func (s *SQLiteStore) bulkReplaceDataPoolRows(poolID string, rows []*SharedDataPoolRow, replace bool, expectedExistingRows int, expectedRevision string, expect *DataPoolExpectation) (bool, error) {
	poolID = strings.TrimSpace(poolID)
	if poolID == "" {
		return false, errors.New("data pool id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := lockDataPoolParentForMutation(tx, poolID); err != nil {
		if expect != nil && errors.Is(err, sql.ErrNoRows) {
			// Deleted since the caller read it.
			return false, ErrDataPoolChanged
		}
		if expect != nil && errors.Is(err, ErrOwnedProjectNotFound) {
			// Its project went between the lookup and the lock. The project's
			// delete takes its data pools with it, so the data pool is gone
			// too: read again to tell that from a data pool whose project row
			// is simply missing (which the schema's foreign key rules out, and
			// which would not be a change the caller could read).
			var remaining int
			if scanErr := tx.QueryRow(`SELECT COUNT(*) FROM shared_data_pools WHERE id = ?`, poolID).Scan(&remaining); scanErr == nil && remaining == 0 {
				return false, ErrDataPoolChanged
			}
			return false, err
		}
		if errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("data pool not found: %s", poolID)
		}
		return false, err
	}
	if expect != nil {
		// Under the lock just taken: no edit of the data pool or its rows can
		// land between this check and the write below.
		matches, err := dataPoolMatchesTx(tx, poolID, *expect)
		if err != nil {
			return false, err
		}
		if !matches {
			return false, ErrDataPoolChanged
		}
	}
	var activePool int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM shared_data_pools WHERE id = ? AND archived_at IS NULL`, poolID).Scan(&activePool); err != nil {
		return false, err
	}
	if activePool != 1 {
		return false, fmt.Errorf("data pool %q is archived; restore it before importing rows", poolID)
	}
	var currentRowCount int
	if err := tx.QueryRow(`SELECT row_count FROM shared_data_pools WHERE id = ?`, poolID).Scan(&currentRowCount); err != nil {
		return false, err
	}
	if expectedExistingRows >= 0 {
		if currentRowCount != expectedExistingRows {
			return false, nil
		}
	}
	if expectedRevision != "" {
		currentRevision, err := dataPoolRowsRevisionTx(tx, poolID)
		if err != nil {
			return false, err
		}
		if currentRevision != expectedRevision {
			return false, nil
		}
	}
	if replace {
		if _, err := tx.Exec(`DELETE FROM shared_data_pool_rows WHERE pool_id = ?`, poolID); err != nil {
			return false, err
		}
	}
	// Appended rows must sort after every existing row even when a prior huge
	// import future-dated created_at past the wall clock (base+i staggering).
	base := time.Now().Truncate(time.Microsecond)
	if !replace {
		maxCreated, hasRows, err := maxDataPoolRowCreatedAt(tx, poolID)
		if err != nil {
			return false, err
		}
		if hasRows && !base.After(maxCreated) {
			base = maxCreated.Add(time.Microsecond)
		}
	}
	inserted := make([]*SharedDataPoolRow, 0, len(rows))
	for i, row := range rows {
		if row == nil {
			continue
		}
		row.ID = strings.TrimSpace(row.ID)
		if row.ID == "" {
			return false, fmt.Errorf("data pool row %d id is required", i)
		}
		row.PoolID = poolID
		if row.Data == nil {
			row.Data = map[string]string{}
		}
		if row.Status == "" {
			row.Status = "active"
		}
		if row.Version <= 0 {
			row.Version = 1
		}
		row.CreatedAt = base.Add(time.Duration(len(inserted)) * time.Microsecond)
		row.UpdatedAt = row.CreatedAt
		inserted = append(inserted, row)
	}
	// Multi-row VALUES batches keep the project/pool lock hold proportional to
	// batches, not rows. 100 rows × 7 params stays under every driver's
	// placeholder ceiling.
	const bulkInsertBatchRows = 100
	for start := 0; start < len(inserted); start += bulkInsertBatchRows {
		end := start + bulkInsertBatchRows
		if end > len(inserted) {
			end = len(inserted)
		}
		var query strings.Builder
		query.WriteString(`INSERT INTO shared_data_pool_rows (id, pool_id, data_json, status, version, created_at, updated_at) VALUES `)
		args := make([]any, 0, (end-start)*7)
		for i := start; i < end; i++ {
			if i > start {
				query.WriteString(", ")
			}
			query.WriteString("(?, ?, ?, ?, ?, ?, ?)")
			row := inserted[i]
			dataJSON, err := json.Marshal(row.Data)
			if err != nil {
				return false, fmt.Errorf("marshal data pool row %d: %w", i, err)
			}
			args = append(args, row.ID, row.PoolID, string(dataJSON), row.Status, row.Version, row.CreatedAt, row.UpdatedAt)
		}
		if _, err := tx.Exec(query.String(), args...); err != nil {
			return false, err
		}
	}
	countDelta := len(inserted)
	if replace {
		countDelta -= currentRowCount
	}
	if len(inserted) > 0 || (replace && currentRowCount > 0) {
		if err := advanceDataPoolRowsPageState(tx, poolID, countDelta); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

type dataPoolRowRevisionValue struct {
	ID      string            `json:"id"`
	Status  string            `json:"status"`
	Version int               `json:"version"`
	Data    map[string]string `json:"data"`
}

func dataPoolRowsRevision(rows []*SharedDataPoolRow) (string, error) {
	ordered := append([]*SharedDataPoolRow(nil), rows...)
	sort.Slice(ordered, func(left, right int) bool {
		if ordered[left] == nil {
			return ordered[right] != nil
		}
		if ordered[right] == nil {
			return false
		}
		return ordered[left].ID < ordered[right].ID
	})
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	for index, row := range ordered {
		if row == nil {
			return "", fmt.Errorf("expected data pool row %d is nil", index)
		}
		data := row.Data
		if data == nil {
			data = map[string]string{}
		}
		if err := encoder.Encode(dataPoolRowRevisionValue{
			ID: row.ID, Status: row.Status, Version: row.Version, Data: data,
		}); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func dataPoolRowsRevisionTx(tx *storeTx, poolID string) (string, error) {
	rows, err := tx.Query(`SELECT id, COALESCE(status, ''), COALESCE(version, 1), data_json
		FROM shared_data_pool_rows WHERE pool_id = ? ORDER BY id ASC`, poolID)
	if err != nil {
		return "", err
	}
	revision, _, err := scanDataPoolRowsRevision(rows)
	return revision, err
}

func scanDataPoolRowsRevision(rows *sql.Rows) (string, int, error) {
	defer rows.Close()
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	count := 0
	for rows.Next() {
		var value dataPoolRowRevisionValue
		var dataJSON string
		if err := rows.Scan(&value.ID, &value.Status, &value.Version, &dataJSON); err != nil {
			return "", 0, err
		}
		if dataJSON != "" && dataJSON != "null" {
			if err := json.Unmarshal([]byte(dataJSON), &value.Data); err != nil {
				return "", 0, fmt.Errorf("decode data pool row %s: %w", value.ID, err)
			}
		}
		if value.Data == nil {
			value.Data = map[string]string{}
		}
		if err := encoder.Encode(value); err != nil {
			return "", 0, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return "", 0, err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), count, nil
}

// GetDataPoolRowFromPool resolves a row only within its authorized parent pool
// without loading every row in a potentially large shared data set.
func (s *SQLiteStore) GetDataPoolRowFromPool(poolID string, id string) (*SharedDataPoolRow, error) {
	var row SharedDataPoolRow
	var dataJSON string
	err := s.db.QueryRow(`SELECT id, pool_id, data_json, COALESCE(status, ''), COALESCE(version, 1), created_at, updated_at
		FROM shared_data_pool_rows WHERE pool_id = ? AND id = ?`, poolID, id).Scan(
		&row.ID, &row.PoolID, &dataJSON, &row.Status, &row.Version, &row.CreatedAt, &row.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if dataJSON != "" && dataJSON != "null" {
		if err := json.Unmarshal([]byte(dataJSON), &row.Data); err != nil {
			return nil, err
		}
	}
	if row.Data == nil {
		row.Data = map[string]string{}
	}
	return &row, nil
}

func (s *SQLiteStore) DeleteDataPoolRow(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("data pool row id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var poolID string
	if err := tx.QueryRow(`SELECT pool_id FROM shared_data_pool_rows WHERE id = ?`, id).Scan(&poolID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if _, err := lockDataPoolParentForMutation(tx, poolID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	result, err := tx.Exec(`DELETE FROM shared_data_pool_rows WHERE id = ? AND pool_id = ?`, id, poolID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 1 {
		if err := advanceDataPoolRowsPageState(tx, poolID, -1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteDataPoolRowFromPool atomically scopes deletion to the authorized pool.
// The bool distinguishes a missing/mismatched row from a successful delete.
func (s *SQLiteStore) DeleteDataPoolRowFromPool(poolID string, id string) (bool, error) {
	poolID = strings.TrimSpace(poolID)
	id = strings.TrimSpace(id)
	if poolID == "" {
		return false, errors.New("data pool id is required")
	}
	if id == "" {
		return false, errors.New("data pool row id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := lockDataPoolParentForMutation(tx, poolID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	result, err := tx.Exec(`DELETE FROM shared_data_pool_rows WHERE id = ? AND pool_id = ?`, id, poolID)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if count > 0 {
		if err := advanceDataPoolRowsPageState(tx, poolID, -int(count)); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return count > 0, nil
}

// maxDataPoolRowCreatedAt returns the latest created_at in the pool in the
// column's own sort order, or hasRows=false for an empty pool. Callers hold the
// pool lock, so the value cannot move under them.
func maxDataPoolRowCreatedAt(tx *storeTx, poolID string) (time.Time, bool, error) {
	var maxCreated time.Time
	err := tx.QueryRow(`SELECT created_at FROM shared_data_pool_rows WHERE pool_id = ? ORDER BY created_at DESC LIMIT 1`, poolID).Scan(&maxCreated)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return maxCreated, true, nil
}

// lockDataPoolParentForMutation serializes a pool or row mutation with project
// and pool deletion. The first lookup is deliberately unlocked: the project is
// then locked before the pool, which matches the hierarchy deletion order.
func lockDataPoolParentForMutation(tx *storeTx, poolID string) (string, error) {
	poolID = strings.TrimSpace(poolID)
	if poolID == "" {
		return "", errors.New("data pool id is required")
	}
	var projectID string
	if err := tx.QueryRow(`SELECT project_id FROM shared_data_pools WHERE id = ?`, poolID).Scan(&projectID); err != nil {
		return "", err
	}
	projectID = normalizeProjectID(projectID)
	if _, err := lockProjectForOwnedMutation(tx, projectID); err != nil {
		return "", err
	}
	result, err := tx.Exec(`UPDATE shared_data_pools SET updated_at = updated_at
		WHERE id = ? AND project_id = ?`, poolID, projectID)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected != 1 {
		return "", sql.ErrNoRows
	}
	return projectID, nil
}
