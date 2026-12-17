package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrDataPoolArchived reports that an in-place commit targeted an archived pool.
var ErrDataPoolArchived = errors.New("data pool is archived")

// DataPoolCommitSpec describes an atomic in-place replacement or new-pool copy
// (optionally filtered/sorted) of a data pool and its rows.
type DataPoolCommitSpec struct {
	PoolID            string
	Replace           bool
	DryRun            bool
	Expect            *DataPoolExpectation
	Columns           []string
	HasColumns        bool
	RemovedColumns    []string
	UpdatedRows       map[string]map[string]string
	DeletedRowIDs     []string
	AddedRows         []map[string]string
	FilterQuery       *DataPoolFilterSpec
	TargetPoolID      string
	TargetName        string
	TargetDescription string
	Validate          func(txPool *SharedDataPool, candidateRows []*SharedDataPoolRow, linkedScripts []DataPoolScriptLink) error
}

// DataPoolCommitResult summarizes the committed or dry-run candidate state.
type DataPoolCommitResult struct {
	Pool           *SharedDataPool
	Rows           []*SharedDataPoolRow
	LinkedScripts  []DataPoolScriptLink
	RowCount       int
	ActiveRowCount int
	RowsRevision   string
	Replayed       bool
}

const dataPoolCommitBatchSize = 100

// ApplyDataPoolCommit atomically validates and applies staged row/column edits
// to a data pool in place, or writes the resulting (optionally filtered) rows
// into a new data pool copy.
func (s *SQLiteStore) ApplyDataPoolCommit(spec DataPoolCommitSpec) (DataPoolCommitResult, error) {
	spec.PoolID = strings.TrimSpace(spec.PoolID)
	if spec.PoolID == "" {
		return DataPoolCommitResult{}, errors.New("data pool id is required")
	}
	targetName := strings.TrimSpace(spec.TargetName)
	targetPoolID := strings.TrimSpace(spec.TargetPoolID)
	if !spec.Replace {
		if targetName == "" && !spec.DryRun {
			return DataPoolCommitResult{}, errors.New("target data pool name is required")
		}
		if targetPoolID == "" {
			targetPoolID = uuid.New().String()
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return DataPoolCommitResult{}, err
	}
	defer tx.Rollback()

	sourceProjectID, err := lockDataPoolParentForMutation(tx, spec.PoolID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if spec.Expect != nil {
				return DataPoolCommitResult{}, ErrDataPoolChanged
			}
			return DataPoolCommitResult{}, sql.ErrNoRows
		}
		if errors.Is(err, ErrOwnedProjectNotFound) {
			var remaining int
			if scanErr := tx.QueryRow(`SELECT COUNT(*) FROM shared_data_pools WHERE id = ?`, spec.PoolID).Scan(&remaining); scanErr == nil && remaining == 0 {
				if spec.Expect != nil {
					return DataPoolCommitResult{}, ErrDataPoolChanged
				}
				return DataPoolCommitResult{}, sql.ErrNoRows
			}
			return DataPoolCommitResult{}, err
		}
		return DataPoolCommitResult{}, err
	}

	var normSpecCols []string
	if spec.HasColumns {
		normSpecCols, err = NormalizeDataPoolColumns(spec.Columns)
		if err != nil {
			return DataPoolCommitResult{}, err
		}
	}

	targetDesc := strings.TrimSpace(spec.TargetDescription)
	if !spec.Replace && !spec.DryRun {
		requestDigest := dataPoolCommitDigest(spec, targetName, targetDesc, normSpecCols)
		var existingProjectID, existingName, existingDesc, existingSchemaJSON, existingColsJSON string
		var existingRev int64
		var existingCreatedAt, existingUpdatedAt time.Time
		var existingArchivedAt *time.Time
		err := tx.QueryRow(`SELECT project_id, name, COALESCE(description, ''), COALESCE(schema_json, '{}'), COALESCE(columns_json, ''), rows_revision, created_at, updated_at, archived_at FROM shared_data_pools WHERE id = ?`, targetPoolID).
			Scan(&existingProjectID, &existingName, &existingDesc, &existingSchemaJSON, &existingColsJSON, &existingRev, &existingCreatedAt, &existingUpdatedAt, &existingArchivedAt)
		switch {
		case err == nil:
			if normalizeProjectID(existingProjectID) != normalizeProjectID(sourceProjectID) ||
				existingName != targetName ||
				strings.TrimSpace(existingDesc) != targetDesc {
				return DataPoolCommitResult{}, ErrDataPoolIDExists
			}
			existingPool := &SharedDataPool{
				ID:          targetPoolID,
				Name:        existingName,
				Description: existingDesc,
				ProjectID:   normalizeProjectID(existingProjectID),
				CreatedAt:   existingCreatedAt,
				UpdatedAt:   existingUpdatedAt,
				ArchivedAt:  existingArchivedAt,
			}
			if existingSchemaJSON != "" && existingSchemaJSON != "null" {
				if err := json.Unmarshal([]byte(existingSchemaJSON), &existingPool.Schema); err != nil {
					return DataPoolCommitResult{}, fmt.Errorf("decode data pool %s schema: %w", existingPool.ID, err)
				}
			}
			if err := decodeDataPoolColumns(existingPool, existingColsJSON); err != nil {
				return DataPoolCommitResult{}, err
			}
			if spec.HasColumns && !slices.Equal(existingPool.Columns, normSpecCols) {
				return DataPoolCommitResult{}, ErrDataPoolIDExists
			}
			digestStatus := s.checkCommitDigest(targetPoolID, requestDigest)
			if digestStatus == commitDigestMismatch {
				return DataPoolCommitResult{}, ErrDataPoolIDExists
			}
			existingRows, rowsErr := listDataPoolRowsTx(tx, targetPoolID)
			if rowsErr != nil {
				return DataPoolCommitResult{}, rowsErr
			}
			if digestStatus == commitDigestUnknown && spec.TargetPoolID != "" {
				sourceMatches := spec.Expect == nil
				if spec.Expect != nil {
					if m, mErr := dataPoolMatchesTx(tx, spec.PoolID, *spec.Expect); mErr == nil {
						sourceMatches = m
					}
				}
				if sourceMatches {
					sourceCols, colsQueryErr := readLockedDataPoolColumnsTx(tx, spec.PoolID)
					if colsQueryErr != nil {
						return DataPoolCommitResult{}, colsQueryErr
					}
					expectedCols, removedSet, colsErr := resolveCandidateDataPoolColumns(sourceCols, spec)
					if colsErr != nil || !slices.Equal(existingPool.Columns, expectedCols) {
						return DataPoolCommitResult{}, ErrDataPoolIDExists
					}
					sourceRows, sRowsErr := listDataPoolRowsTx(tx, spec.PoolID)
					if sRowsErr != nil {
						return DataPoolCommitResult{}, sRowsErr
					}
					expectedRows, _, _, _, candErr := buildCandidateDataPoolRows(sourceRows, removedSet, spec.UpdatedRows, spec.DeletedRowIDs, spec.AddedRows, spec.FilterQuery, time.Time{})
					if candErr != nil || !dataPoolRowsEqualDataAndStatus(existingRows, expectedRows) {
						return DataPoolCommitResult{}, ErrDataPoolIDExists
					}
				}
			}
			existingActive := 0
			for _, row := range existingRows {
				if row != nil && IsActiveDataPoolRowStatus(row.Status) {
					existingActive++
				}
			}
			linkedScripts, linksErr := listDataPoolScriptLinksTx(tx, s.db.dialect, spec.PoolID)
			if linksErr != nil {
				return DataPoolCommitResult{}, linksErr
			}
			if err := tx.Commit(); err != nil {
				return DataPoolCommitResult{}, err
			}
			return DataPoolCommitResult{
				Pool:           existingPool,
				Rows:           existingRows,
				LinkedScripts:  linkedScripts,
				RowCount:       len(existingRows),
				ActiveRowCount: existingActive,
				RowsRevision:   strconv.FormatInt(existingRev, 10),
				Replayed:       true,
			}, nil
		case !errors.Is(err, sql.ErrNoRows):
			return DataPoolCommitResult{}, err
		}
	}

	if spec.Replace && !spec.DryRun {
		// Pair with validateScriptDataPoolLinksTx so a concurrent script save
		// cannot link or unlink this pool without seeing this commit.
		if _, err := lockProjectForOwnedMutation(tx, sourceProjectID); err != nil {
			return DataPoolCommitResult{}, err
		}
	}

	var sourcePool SharedDataPool
	var schemaJSON, columnsJSON string
	var sourceRev int64
	var sourceRowCount int
	if err := tx.QueryRow(`SELECT id, name, COALESCE(description, ''), COALESCE(schema_json, ''), COALESCE(columns_json, ''), project_id, rows_revision, row_count, created_at, updated_at, archived_at
		FROM shared_data_pools WHERE id = ?`, spec.PoolID).Scan(
		&sourcePool.ID, &sourcePool.Name, &sourcePool.Description, &schemaJSON, &columnsJSON, &sourcePool.ProjectID,
		&sourceRev, &sourceRowCount, &sourcePool.CreatedAt, &sourcePool.UpdatedAt, &sourcePool.ArchivedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DataPoolCommitResult{}, sql.ErrNoRows
		}
		return DataPoolCommitResult{}, err
	}
	sourcePool.ProjectID = normalizeProjectID(sourcePool.ProjectID)
	if schemaJSON != "" && schemaJSON != "null" {
		if err := json.Unmarshal([]byte(schemaJSON), &sourcePool.Schema); err != nil {
			return DataPoolCommitResult{}, fmt.Errorf("decode data pool %s schema: %w", sourcePool.ID, err)
		}
	}
	if err := decodeDataPoolColumns(&sourcePool, columnsJSON); err != nil {
		return DataPoolCommitResult{}, err
	}

	if spec.Expect != nil {
		matches, matchErr := dataPoolMatchesTx(tx, spec.PoolID, *spec.Expect)
		if matchErr != nil {
			return DataPoolCommitResult{}, matchErr
		}
		if !matches {
			return DataPoolCommitResult{}, ErrDataPoolChanged
		}
	}
	if !spec.DryRun && spec.Replace && sourcePool.ArchivedAt != nil {
		return DataPoolCommitResult{}, fmt.Errorf("%w: data pool %q is archived; restore it before saving edits", ErrDataPoolArchived, sourcePool.Name)
	}

	finalColumns, removedColumns, err := resolveCandidateDataPoolColumns(sourcePool.Columns, spec)
	if err != nil {
		return DataPoolCommitResult{}, err
	}

	existingRows, err := listDataPoolRowsTx(tx, spec.PoolID)
	if err != nil {
		return DataPoolCommitResult{}, err
	}

	now := time.Now().Truncate(time.Microsecond)
	candidateRows, updatedExisting, addedRows, deletedIDs, err := buildCandidateDataPoolRows(existingRows, removedColumns, spec.UpdatedRows, spec.DeletedRowIDs, spec.AddedRows, func() *DataPoolFilterSpec {
		if spec.Replace {
			return nil
		}
		return spec.FilterQuery
	}(), now)
	if err != nil {
		return DataPoolCommitResult{}, err
	}
	for i := range addedRows {
		addedRows[i].PoolID = spec.PoolID
	}

	activeCount := 0
	for _, row := range candidateRows {
		if row != nil && IsActiveDataPoolRowStatus(row.Status) {
			activeCount++
		}
	}

	var resultPool SharedDataPool
	if spec.Replace {
		resultPool = sourcePool
		resultPool.Columns = finalColumns
		resultPool.UpdatedAt = now
		if !resultPool.UpdatedAt.After(sourcePool.UpdatedAt) {
			resultPool.UpdatedAt = sourcePool.UpdatedAt.Add(time.Microsecond)
		}
	} else {
		resultPool = SharedDataPool{
			ID:          targetPoolID,
			Name:        targetName,
			Description: targetDesc,
			Schema:      sourcePool.Schema,
			Columns:     finalColumns,
			ProjectID:   sourceProjectID,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
	}

	linkedScripts, err := listDataPoolScriptLinksTx(tx, s.db.dialect, spec.PoolID)
	if err != nil {
		return DataPoolCommitResult{}, err
	}

	if spec.Validate != nil {
		if err := spec.Validate(&resultPool, candidateRows, linkedScripts); err != nil {
			return DataPoolCommitResult{}, err
		}
	}

	if spec.DryRun {
		return DataPoolCommitResult{
			Pool:           &resultPool,
			Rows:           candidateRows,
			LinkedScripts:  linkedScripts,
			RowCount:       len(candidateRows),
			ActiveRowCount: activeCount,
			RowsRevision:   strconv.FormatInt(sourceRev, 10),
		}, nil
	}

	if spec.Replace {
		for start := 0; start < len(deletedIDs); start += liveRowLookupBatch {
			end := min(start+liveRowLookupBatch, len(deletedIDs))
			args := make([]any, 0, 1+end-start)
			args = append(args, spec.PoolID)
			for _, id := range deletedIDs[start:end] {
				args = append(args, id)
			}
			if _, err := tx.Exec(`DELETE FROM shared_data_pool_rows WHERE pool_id = ? AND id IN (`+sqlPlaceholderList(end-start)+`)`, args...); err != nil {
				return DataPoolCommitResult{}, err
			}
		}
		for _, row := range updatedExisting {
			dataJSON, err := json.Marshal(row.Data)
			if err != nil {
				return DataPoolCommitResult{}, fmt.Errorf("marshal updated data pool row %s: %w", row.ID, err)
			}
			if _, err := tx.Exec(`UPDATE shared_data_pool_rows SET data_json = ?, version = ?, updated_at = ? WHERE id = ? AND pool_id = ?`,
				string(dataJSON), row.Version, row.UpdatedAt, row.ID, spec.PoolID); err != nil {
				return DataPoolCommitResult{}, err
			}
		}
		if err := insertDataPoolRowsBatchTx(tx, spec.PoolID, addedRows); err != nil {
			return DataPoolCommitResult{}, err
		}

		encodedCols, err := encodeDataPoolColumns(&resultPool)
		if err != nil {
			return DataPoolCommitResult{}, err
		}
		nextRev := sourceRev + 1
		if _, err := tx.Exec(`UPDATE shared_data_pools SET columns_json = ?, updated_at = ?, rows_revision = ?, row_count = ? WHERE id = ?`,
			encodedCols, resultPool.UpdatedAt, nextRev, len(candidateRows), spec.PoolID); err != nil {
			return DataPoolCommitResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return DataPoolCommitResult{}, err
		}
		return DataPoolCommitResult{
			Pool:           &resultPool,
			LinkedScripts:  linkedScripts,
			RowCount:       len(candidateRows),
			ActiveRowCount: activeCount,
			RowsRevision:   strconv.FormatInt(nextRev, 10),
		}, nil
	}

	// Copy / filtered-copy: mint fresh row IDs and staggered CreatedAt so order
	// matches the copied/filtered sequence.
	copyRows := make([]*SharedDataPoolRow, 0, len(candidateRows))
	for i, row := range candidateRows {
		if row == nil {
			continue
		}
		ts := now.Add(time.Duration(i) * time.Microsecond)
		status := row.Status
		if status == "" {
			status = "active"
		}
		copyRows = append(copyRows, &SharedDataPoolRow{
			ID:        uuid.New().String(),
			PoolID:    targetPoolID,
			Data:      cloneStringMap(row.Data),
			Status:    status,
			Version:   1,
			CreatedAt: ts,
			UpdatedAt: ts,
		})
	}
	encodedCols, err := encodeDataPoolColumns(&resultPool)
	if err != nil {
		return DataPoolCommitResult{}, err
	}
	encodedSchema, err := json.Marshal(resultPool.Schema)
	if err != nil {
		return DataPoolCommitResult{}, fmt.Errorf("marshal data pool schema: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO shared_data_pools (id, name, description, schema_json, columns_json, project_id, rows_revision, row_count, created_at, updated_at, archived_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, NULL)`,
		resultPool.ID, resultPool.Name, resultPool.Description, string(encodedSchema), encodedCols, resultPool.ProjectID, len(copyRows), resultPool.CreatedAt, resultPool.UpdatedAt); err != nil {
		if strings.TrimSpace(spec.TargetPoolID) != "" {
			_ = tx.Rollback()
			var existingID int
			if qErr := s.db.QueryRow(`SELECT COUNT(*) FROM shared_data_pools WHERE id = ?`, resultPool.ID).Scan(&existingID); qErr == nil && existingID > 0 {
				return DataPoolCommitResult{}, ErrDataPoolIDExists
			}
		}
		return DataPoolCommitResult{}, err
	}
	if err := insertDataPoolRowsBatchTx(tx, resultPool.ID, copyRows); err != nil {
		return DataPoolCommitResult{}, err
	}
	var requestDigest string
	if strings.TrimSpace(spec.TargetPoolID) != "" {
		requestDigest = dataPoolCommitDigest(spec, targetName, targetDesc, normSpecCols)
		s.reservePendingCommitDigest(targetPoolID, requestDigest)
		defer s.releasePendingCommitDigest(targetPoolID)
	}
	if err := tx.Commit(); err != nil {
		return DataPoolCommitResult{}, err
	}
	if requestDigest != "" {
		s.recordCommitDigest(targetPoolID, requestDigest)
	}
	return DataPoolCommitResult{
		Pool:           &resultPool,
		LinkedScripts:  linkedScripts,
		RowCount:       len(copyRows),
		ActiveRowCount: activeCount,
		RowsRevision:   "1",
	}, nil
}

type commitDigestStatus uint8

const (
	commitDigestUnknown commitDigestStatus = iota
	commitDigestMatch
	commitDigestMismatch
)

func (s *SQLiteStore) checkCommitDigest(targetPoolID, digest string) commitDigestStatus {
	if targetPoolID == "" || digest == "" {
		return commitDigestUnknown
	}
	s.dataPoolCommitDigestsMu.Lock()
	defer s.dataPoolCommitDigestsMu.Unlock()
	if prev, ok := s.dataPoolCommitDigests[targetPoolID]; ok {
		if prev == digest {
			return commitDigestMatch
		}
		return commitDigestMismatch
	}
	if prev, ok := s.dataPoolCommitPending[targetPoolID]; ok {
		if prev == digest {
			return commitDigestMatch
		}
		return commitDigestMismatch
	}
	return commitDigestUnknown
}

func (s *SQLiteStore) reservePendingCommitDigest(targetPoolID, digest string) {
	if targetPoolID == "" || digest == "" {
		return
	}
	s.dataPoolCommitDigestsMu.Lock()
	defer s.dataPoolCommitDigestsMu.Unlock()
	if s.dataPoolCommitPending == nil {
		s.dataPoolCommitPending = make(map[string]string)
	}
	s.dataPoolCommitPending[targetPoolID] = digest
}

func (s *SQLiteStore) releasePendingCommitDigest(targetPoolID string) {
	if targetPoolID == "" {
		return
	}
	s.dataPoolCommitDigestsMu.Lock()
	defer s.dataPoolCommitDigestsMu.Unlock()
	delete(s.dataPoolCommitPending, targetPoolID)
}

func (s *SQLiteStore) recordCommitDigest(targetPoolID, digest string) {
	if targetPoolID == "" || digest == "" {
		return
	}
	s.dataPoolCommitDigestsMu.Lock()
	defer s.dataPoolCommitDigestsMu.Unlock()
	delete(s.dataPoolCommitPending, targetPoolID)
	if s.dataPoolCommitDigests == nil {
		s.dataPoolCommitDigests = make(map[string]string)
	}
	if _, exists := s.dataPoolCommitDigests[targetPoolID]; !exists {
		if len(s.dataPoolCommitOrder) >= 4096 {
			oldest := s.dataPoolCommitOrder[0]
			s.dataPoolCommitOrder = s.dataPoolCommitOrder[1:]
			delete(s.dataPoolCommitDigests, oldest)
		}
		s.dataPoolCommitOrder = append(s.dataPoolCommitOrder, targetPoolID)
	}
	s.dataPoolCommitDigests[targetPoolID] = digest
}

func dataPoolCommitDigest(spec DataPoolCommitSpec, targetName, targetDesc string, normSpecCols []string) string {
	deleted := slices.Clone(spec.DeletedRowIDs)
	sort.Strings(deleted)
	removed := slices.Clone(spec.RemovedColumns)
	sort.Strings(removed)
	cols := spec.Columns
	if spec.HasColumns {
		cols = normSpecCols
	}
	payload, err := json.Marshal(struct {
		PoolID         string                       `json:"pool_id"`
		TargetName     string                       `json:"target_name"`
		TargetDesc     string                       `json:"target_desc"`
		HasColumns     bool                         `json:"has_columns"`
		Columns        []string                     `json:"columns"`
		RemovedColumns []string                     `json:"removed_columns"`
		UpdatedRows    map[string]map[string]string `json:"updated_rows"`
		DeletedRowIDs  []string                     `json:"deleted_row_ids"`
		AddedRows      []map[string]string          `json:"added_rows"`
		FilterQuery    *DataPoolFilterSpec          `json:"filter_query"`
	}{
		PoolID:         spec.PoolID,
		TargetName:     targetName,
		TargetDesc:     targetDesc,
		HasColumns:     spec.HasColumns,
		Columns:        cols,
		RemovedColumns: removed,
		UpdatedRows:    spec.UpdatedRows,
		DeletedRowIDs:  deleted,
		AddedRows:      spec.AddedRows,
		FilterQuery:    spec.FilterQuery,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func resolveCandidateDataPoolColumns(sourceColumns []string, spec DataPoolCommitSpec) ([]string, map[string]struct{}, error) {
	removedColumns := map[string]struct{}{}
	for _, col := range spec.RemovedColumns {
		if trimmed := strings.TrimSpace(col); trimmed != "" {
			removedColumns[trimmed] = struct{}{}
		}
	}
	if spec.HasColumns {
		normalizedCols, normErr := NormalizeDataPoolColumns(spec.Columns)
		if normErr != nil {
			return nil, nil, normErr
		}
		keptSet := make(map[string]struct{}, len(normalizedCols))
		for _, col := range normalizedCols {
			keptSet[col] = struct{}{}
			delete(removedColumns, col)
		}
		for _, oldCol := range sourceColumns {
			trimmed := strings.TrimSpace(oldCol)
			if trimmed == "" {
				continue
			}
			if _, ok := keptSet[trimmed]; !ok {
				removedColumns[trimmed] = struct{}{}
			}
		}
		return normalizedCols, removedColumns, nil
	}
	if len(removedColumns) == 0 {
		return append([]string(nil), sourceColumns...), removedColumns, nil
	}
	finalColumns := make([]string, 0, len(sourceColumns))
	for _, oldCol := range sourceColumns {
		trimmed := strings.TrimSpace(oldCol)
		if trimmed == "" {
			continue
		}
		if _, removed := removedColumns[trimmed]; !removed {
			finalColumns = append(finalColumns, oldCol)
		}
	}
	return finalColumns, removedColumns, nil
}

func buildCandidateDataPoolRows(
	existingRows []*SharedDataPoolRow,
	removedColumns map[string]struct{},
	updatedRows map[string]map[string]string,
	deletedRowIDs []string,
	addedRaw []map[string]string,
	filterQuery *DataPoolFilterSpec,
	now time.Time,
) ([]*SharedDataPoolRow, []*SharedDataPoolRow, []*SharedDataPoolRow, []string, error) {
	deletedSet := map[string]struct{}{}
	for _, id := range deletedRowIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			deletedSet[trimmed] = struct{}{}
		}
	}
	var maxCreated time.Time
	var deletedIDs []string
	candidateRows := make([]*SharedDataPoolRow, 0, len(existingRows)+len(addedRaw))
	updatedExisting := make([]*SharedDataPoolRow, 0, len(updatedRows))
	seenUpdated := map[string]struct{}{}
	for _, existing := range existingRows {
		if existing == nil {
			continue
		}
		if existing.CreatedAt.After(maxCreated) {
			maxCreated = existing.CreatedAt
		}
		if _, deleted := deletedSet[existing.ID]; deleted {
			deletedIDs = append(deletedIDs, existing.ID)
			continue
		}
		cloned := &SharedDataPoolRow{
			ID:        existing.ID,
			PoolID:    existing.PoolID,
			Status:    existing.Status,
			Version:   existing.Version,
			CreatedAt: existing.CreatedAt,
			UpdatedAt: existing.UpdatedAt,
		}
		rowModified := false
		if replacement, edited := updatedRows[existing.ID]; edited {
			seenUpdated[existing.ID] = struct{}{}
			cloned.Data = cleanDataPoolRowData(replacement, removedColumns)
			rowModified = true
		} else {
			cloned.Data, rowModified = cloneDataWithoutRemovedColumns(existing.Data, removedColumns)
		}
		if rowModified {
			cloned.Version = existing.Version + 1
			cloned.UpdatedAt = now
			updatedExisting = append(updatedExisting, cloned)
		}
		candidateRows = append(candidateRows, cloned)
	}
	for updatedID := range updatedRows {
		if _, deleted := deletedSet[updatedID]; deleted {
			continue
		}
		if _, seen := seenUpdated[updatedID]; !seen {
			return nil, nil, nil, nil, ErrDataPoolChanged
		}
	}
	addBase := now
	if !maxCreated.IsZero() && !addBase.After(maxCreated) {
		addBase = maxCreated.Add(time.Microsecond)
	}
	addedRows := make([]*SharedDataPoolRow, 0, len(addedRaw))
	for i, raw := range addedRaw {
		ts := addBase.Add(time.Duration(i) * time.Microsecond)
		row := &SharedDataPoolRow{
			ID:        uuid.New().String(),
			Data:      cleanDataPoolRowData(raw, removedColumns),
			Status:    "active",
			Version:   1,
			CreatedAt: ts,
			UpdatedAt: ts,
		}
		addedRows = append(addedRows, row)
		candidateRows = append(candidateRows, row)
	}
	if filterQuery != nil {
		candidateRows = FilterAndSortDataPoolRows(candidateRows, filterQuery)
	}
	return candidateRows, updatedExisting, addedRows, deletedIDs, nil
}

func dataPoolRowsEqualDataAndStatus(a, b []*SharedDataPoolRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		sa := strings.TrimSpace(a[i].Status)
		if sa == "" {
			sa = "active"
		}
		sb := strings.TrimSpace(b[i].Status)
		if sb == "" {
			sb = "active"
		}
		if sa != sb || !maps.Equal(a[i].Data, b[i].Data) {
			return false
		}
	}
	return true
}

func insertDataPoolRowsBatchTx(tx *storeTx, poolID string, rows []*SharedDataPoolRow) error {
	for start := 0; start < len(rows); start += dataPoolCommitBatchSize {
		end := min(start+dataPoolCommitBatchSize, len(rows))
		var query strings.Builder
		query.WriteString(`INSERT INTO shared_data_pool_rows (id, pool_id, data_json, status, version, created_at, updated_at) VALUES `)
		args := make([]any, 0, (end-start)*7)
		for i := start; i < end; i++ {
			if i > start {
				query.WriteString(", ")
			}
			query.WriteString("(?, ?, ?, ?, ?, ?, ?)")
			row := rows[i]
			data := row.Data
			if data == nil {
				data = map[string]string{}
			}
			dataJSON, err := json.Marshal(data)
			if err != nil {
				return fmt.Errorf("marshal data pool row %d: %w", i, err)
			}
			status := row.Status
			if status == "" {
				status = "active"
			}
			version := row.Version
			if version <= 0 {
				version = 1
			}
			args = append(args, row.ID, poolID, string(dataJSON), status, version, row.CreatedAt, row.UpdatedAt)
		}
		if _, err := tx.Exec(query.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

func cleanDataPoolRowData(raw map[string]string, removedColumns map[string]struct{}) map[string]string {
	out := make(map[string]string, len(raw))
	for key, val := range raw {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if _, removed := removedColumns[trimmed]; removed {
			continue
		}
		out[trimmed] = val
	}
	return out
}

func cloneDataWithoutRemovedColumns(raw map[string]string, removedColumns map[string]struct{}) (map[string]string, bool) {
	if len(raw) == 0 {
		return map[string]string{}, false
	}
	out := make(map[string]string, len(raw))
	changed := false
	for key, val := range raw {
		if _, removed := removedColumns[strings.TrimSpace(key)]; removed {
			changed = true
			continue
		}
		out[key] = val
	}
	return out, changed
}

func cloneStringMap(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		out[k] = v
	}
	return out
}
