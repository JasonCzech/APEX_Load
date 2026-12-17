package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	dataPoolCommitMaxBodyBytes       = 8 << 20
	dataPoolCommitMaxTargetNameBytes = 256
	dataPoolCommitMaxDescBytes       = 4096
)

type dataPoolCommitter interface {
	ApplyDataPoolCommit(spec storage.DataPoolCommitSpec) (storage.DataPoolCommitResult, error)
}

// DataPoolFilterQueryInput defines search, multi-select column filters, and
// sort parameters shared between filtered copy saves and live table snapshots.
type DataPoolFilterQueryInput struct {
	Search        string              `json:"search,omitempty"`
	SearchColumn  string              `json:"search_column,omitempty"`
	ColumnFilters map[string][]string `json:"column_filters,omitempty"`
	Sort          string              `json:"sort,omitempty"`
	Order         string              `json:"order,omitempty"`
}

// ProjectLiveTableFilterQuery mirrors DataPoolFilterQueryInput using strict
// value fields (no pointer/nullable fields) for closed OpenAPI schemas.
type ProjectLiveTableFilterQuery = DataPoolFilterQueryInput

// DataPoolCommitRequest commits staged data pool edits in place or saves a
// new pool copy (optionally filtered/sorted).
type DataPoolCommitRequest struct {
	Mode                      string                       `json:"mode"`
	DryRun                    bool                         `json:"dry_run,omitempty"`
	IdempotencyKey            string                       `json:"idempotency_key,omitempty"`
	IfUpdatedAt               string                       `json:"if_updated_at,omitempty"`
	IfRowsRevision            string                       `json:"if_rows_revision,omitempty"`
	IfColumns                 []string                     `json:"if_columns,omitempty"`
	Columns                   []string                     `json:"columns,omitempty"`
	HasColumns                bool                         `json:"has_columns,omitempty"`
	RemovedColumns            []string                     `json:"removed_columns,omitempty"`
	UpdatedRows               map[string]map[string]string `json:"updated_rows,omitempty"`
	DeletedRowIDs             []string                     `json:"deleted_row_ids,omitempty"`
	AddedRows                 []map[string]string          `json:"added_rows,omitempty"`
	FilterQuery               *DataPoolFilterQueryInput    `json:"filter_query,omitempty"`
	TargetName                string                       `json:"target_name,omitempty"`
	TargetDescription         string                       `json:"target_description,omitempty"`
	AllowBreakingScriptImpact bool                         `json:"allow_breaking_script_impact,omitempty"`
}

// DataPoolScriptImpactItem describes how a candidate data pool change affects
// one script dataset that links the pool.
type DataPoolScriptImpactItem struct {
	ScriptID       string   `json:"script_id"`
	ScriptName     string   `json:"script_name"`
	Dataset        string   `json:"dataset"`
	Archived       bool     `json:"archived,omitempty"`
	ReadColumns    []string `json:"read_columns,omitempty"`
	MissingColumns []string `json:"missing_columns,omitempty"`
	EmptyColumns   []string `json:"empty_columns,omitempty"`
	Problems       []string `json:"problems,omitempty"`
	Breaking       bool     `json:"breaking"`
}

// DataPoolScriptImpact summarizes the linked-script impact of a candidate change.
type DataPoolScriptImpact struct {
	LinkedScriptCount int                        `json:"linked_script_count"`
	Breaking          bool                       `json:"breaking"`
	HasNoActiveRows   bool                       `json:"has_no_active_rows"`
	AffectedScripts   []DataPoolScriptImpactItem `json:"affected_scripts"`
}

// DataPoolCommitResponse reports the committed (or dry-run) data pool state
// together with linked-script impact diagnostics.
type DataPoolCommitResponse struct {
	DataPool       *storage.SharedDataPool `json:"data_pool"`
	RowCount       int                     `json:"row_count"`
	ActiveRowCount int                     `json:"active_row_count"`
	Revision       string                  `json:"revision"`
	Replayed       bool                    `json:"replayed"`
	DryRun         bool                    `json:"dry_run,omitempty"`
	ScriptImpact   DataPoolScriptImpact    `json:"script_impact"`
}

type commitValidationError struct {
	err error
}

func (e *commitValidationError) Error() string { return e.err.Error() }
func (e *commitValidationError) Unwrap() error { return e.err }

type commitScriptImpactError struct {
	impact DataPoolScriptImpact
}

func (e *commitScriptImpactError) Error() string {
	return "saving these changes would break linked scripts; confirm replace anyway or save as a copy"
}

func parseFilterQueryInput(input *DataPoolFilterQueryInput) (*storage.DataPoolFilterSpec, string) {
	if input == nil {
		return nil, ""
	}
	search := strings.TrimSpace(input.Search)
	searchColumn := strings.TrimSpace(input.SearchColumn)
	sortCol := strings.TrimSpace(input.Sort)
	order := strings.ToLower(strings.TrimSpace(input.Order))
	if utf8.RuneCountInString(search) > maxDataPoolRowSearchChars {
		return nil, fmt.Sprintf("filter_query.search is limited to %d characters", maxDataPoolRowSearchChars)
	}
	if utf8.RuneCountInString(searchColumn) > maxDataPoolRowSearchColumnChars {
		return nil, fmt.Sprintf("filter_query.search_column is limited to %d characters", maxDataPoolRowSearchColumnChars)
	}
	if utf8.RuneCountInString(sortCol) > maxDataPoolRowSearchColumnChars {
		return nil, fmt.Sprintf("filter_query.sort is limited to %d characters", maxDataPoolRowSearchColumnChars)
	}
	if order != "" {
		if sortCol == "" {
			return nil, "filter_query.order requires filter_query.sort"
		}
		if order != "asc" && order != "desc" {
			return nil, "filter_query.order must be asc or desc"
		}
	}
	normalizedFilters, problem := normalizeColumnFilterMap(input.ColumnFilters)
	if problem != "" {
		return nil, problem
	}
	if search == "" && searchColumn == "" && len(normalizedFilters) == 0 && sortCol == "" {
		return nil, ""
	}
	return &storage.DataPoolFilterSpec{
		Search:        search,
		SearchColumn:  searchColumn,
		ColumnFilters: normalizedFilters,
		Sort:          sortCol,
		Order:         order,
	}, ""
}

func filterSpecDigest(spec *storage.DataPoolFilterSpec) string {
	if spec == nil {
		return ""
	}
	canonicalCols := make([]string, 0, len(spec.ColumnFilters))
	for col := range spec.ColumnFilters {
		canonicalCols = append(canonicalCols, col)
	}
	sort.Strings(canonicalCols)
	type canonicalFilter struct {
		Column string   `json:"column"`
		Values []string `json:"values"`
	}
	filters := make([]canonicalFilter, 0, len(canonicalCols))
	for _, col := range canonicalCols {
		vals := append([]string(nil), spec.ColumnFilters[col]...)
		sort.Strings(vals)
		filters = append(filters, canonicalFilter{Column: col, Values: vals})
	}
	payload, _ := json.Marshal(struct {
		Search       string            `json:"search,omitempty"`
		SearchColumn string            `json:"search_column,omitempty"`
		Filters      []canonicalFilter `json:"filters,omitempty"`
		Sort         string            `json:"sort,omitempty"`
		Order        string            `json:"order,omitempty"`
	}{
		Search:       spec.Search,
		SearchColumn: spec.SearchColumn,
		Filters:      filters,
		Sort:         spec.Sort,
		Order:        spec.Order,
	})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:6])
}

func assessDataPoolScriptImpact(pool *storage.SharedDataPool, candidateRows []*storage.SharedDataPoolRow, linkedScripts []storage.DataPoolScriptLink) DataPoolScriptImpact {
	impact := DataPoolScriptImpact{
		LinkedScriptCount: len(linkedScripts),
		AffectedScripts:   make([]DataPoolScriptImpactItem, 0, len(linkedScripts)),
	}
	if pool == nil {
		return impact
	}
	active := activeDataPoolRows(candidateRows)
	impact.HasNoActiveRows = len(active) == 0
	rowCols, _ := dataPoolRowColumns(active)
	hasActiveWithNoCols := len(active) > 0 && len(rowCols) == 0
	emptyCols := emptyDataPoolColumns(active, pool.Columns)
	emptySet := make(map[string]struct{}, len(emptyCols))
	for _, col := range emptyCols {
		emptySet[col] = struct{}{}
	}
	use := LinkedDataPoolUse{
		PoolID:       pool.ID,
		PoolName:     pool.Name,
		RowCount:     len(active),
		Columns:      rowCols,
		EmptyColumns: emptyCols,
	}

	for _, link := range linkedScripts {
		use.Dataset = link.Dataset
		item := DataPoolScriptImpactItem{
			ScriptID:    link.ScriptID,
			ScriptName:  link.ScriptName,
			Dataset:     link.Dataset,
			Archived:    link.Archived,
			ReadColumns: slices.Clone(link.ReadColumns),
		}
		if impact.HasNoActiveRows {
			item.Problems = append(item.Problems, fmt.Sprintf("data source %q links data pool %q, which has no active rows remaining", link.Dataset, pool.Name))
		} else if hasActiveWithNoCols {
			item.Problems = append(item.Problems, fmt.Sprintf("data source %q links data pool %q, which has active rows with no column values", link.Dataset, pool.Name))
		}
		for _, col := range link.ReadColumns {
			problem := linkedColumnProblem(use, col)
			if problem == "" {
				continue
			}
			item.Problems = append(item.Problems, problem)
			if _, isEmpty := emptySet[col]; isEmpty {
				item.EmptyColumns = append(item.EmptyColumns, col)
			} else {
				item.MissingColumns = append(item.MissingColumns, col)
			}
		}
		if !link.Archived && (impact.HasNoActiveRows || len(item.Problems) > 0) {
			item.Breaking = true
			impact.Breaking = true
		}
		if impact.HasNoActiveRows || len(item.Problems) > 0 {
			impact.AffectedScripts = append(impact.AffectedScripts, item)
		}
	}
	return impact
}

func (s *Server) handleCommitDataPool(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	committer, ok := s.store.(dataPoolCommitter)
	if !ok {
		writeError(w, http.StatusNotImplemented, "atomic data pool commit is not supported by this storage backend")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "data pool id is required")
		return
	}
	pool, err := s.store.GetDataPool(id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "data pool not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load data pool")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, dataPoolCommitMaxBodyBytes)
	var req DataPoolCommitRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "replace" && mode != "copy" && mode != "filtered_copy" {
		writeError(w, http.StatusBadRequest, `mode must be "replace", "copy", or "filtered_copy"`)
		return
	}
	targetName := strings.TrimSpace(req.TargetName)
	targetDesc := strings.TrimSpace(req.TargetDescription)
	if mode != "replace" && !req.DryRun {
		if targetName == "" || len(targetName) > dataPoolCommitMaxTargetNameBytes {
			writeError(w, http.StatusBadRequest, "target_name is required and must be 1..256 bytes")
			return
		}
	}
	if len(targetDesc) > dataPoolCommitMaxDescBytes {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("target_description is limited to %d bytes", dataPoolCommitMaxDescBytes))
		return
	}

	targetPoolID := ""
	if key := strings.TrimSpace(req.IdempotencyKey); key != "" {
		if mode == "replace" {
			writeError(w, http.StatusBadRequest, "idempotency_key is only supported for copy and filtered_copy modes")
			return
		}
		parsed, keyErr := uuid.Parse(key)
		if keyErr != nil || parsed == uuid.Nil || parsed.String() != key {
			writeError(w, http.StatusBadRequest, "idempotency_key must be a nonzero canonical lowercase UUID")
			return
		}
		targetPoolID = uuid.NewSHA1(uuid.NameSpaceURL, []byte("apexload:data-pool-commit:"+id+":"+key)).String()
	}

	filterSpec, problem := parseFilterQueryInput(req.FilterQuery)
	if problem != "" {
		writeError(w, http.StatusBadRequest, problem)
		return
	}

	var cols []string
	if req.HasColumns {
		cols, err = storage.NormalizeDataPoolColumns(req.Columns)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	ifColsRaw := ""
	if req.IfColumns != nil {
		encoded, marshalErr := json.Marshal(req.IfColumns)
		if marshalErr != nil {
			writeError(w, http.StatusBadRequest, "invalid if_columns")
			return
		}
		ifColsRaw = string(encoded)
	}
	var expect storage.DataPoolExpectation
	var conditional bool
	if !req.DryRun && mode != "replace" && targetPoolID != "" {
		// Copy/filtered_copy retries must resolve idempotency replay before evaluating
		// source-pool preconditions, so a retry after source updates still replays.
		var parseErr error
		expect, conditional, parseErr = parseDataPoolExpectation(req.IfUpdatedAt, req.IfRowsRevision, ifColsRaw)
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, parseErr.Error())
			return
		}
	} else {
		var ok bool
		expect, conditional, ok = dataPoolImportPreconditionsHold(w, s, pool, req.IfUpdatedAt, req.IfRowsRevision, ifColsRaw)
		if !ok {
			return
		}
	}
	var expectPtr *storage.DataPoolExpectation
	if conditional {
		expectPtr = &expect
	}

	if !req.DryRun && mode == "replace" && pool.ArchivedAt != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("data pool %q is archived; restore it before saving edits", pool.Name))
		return
	}

	var computedImpact DataPoolScriptImpact
	res, err := committer.ApplyDataPoolCommit(storage.DataPoolCommitSpec{
		PoolID:            id,
		Replace:           mode == "replace",
		DryRun:            req.DryRun,
		Expect:            expectPtr,
		Columns:           cols,
		HasColumns:        req.HasColumns,
		RemovedColumns:    req.RemovedColumns,
		UpdatedRows:       req.UpdatedRows,
		DeletedRowIDs:     req.DeletedRowIDs,
		AddedRows:         req.AddedRows,
		FilterQuery:       filterSpec,
		TargetPoolID:      targetPoolID,
		TargetName:        targetName,
		TargetDescription: targetDesc,
		Validate: func(txPool *storage.SharedDataPool, candidateRows []*storage.SharedDataPoolRow, linkedScripts []storage.DataPoolScriptLink) error {
			if shapeErr := validateCommittedDataPoolRows(txPool.Columns, candidateRows); shapeErr != nil {
				return &commitValidationError{err: fmt.Errorf("committed rows %v", shapeErr)}
			}
			computedImpact = assessDataPoolScriptImpact(txPool, candidateRows, linkedScripts)
			if mode == "replace" && !req.DryRun && computedImpact.Breaking && !req.AllowBreakingScriptImpact {
				return &commitScriptImpactError{impact: computedImpact}
			}
			return nil
		},
	})
	if err != nil {
		var valErr *commitValidationError
		var impactErr *commitScriptImpactError
		switch {
		case errors.As(err, &impactErr):
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":         impactErr.Error(),
				"code":          "data_pool_script_impact",
				"script_impact": impactErr.impact,
			})
		case errors.As(err, &valErr):
			writeError(w, http.StatusBadRequest, valErr.Error())
		case errors.Is(err, storage.ErrDataPoolChanged):
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": "data pool changed since it was read; refresh and review before saving",
				"code":  "data_pool_changed",
			})
		case errors.Is(err, storage.ErrDataPoolArchived):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, storage.ErrDataPoolIDExists):
			writeError(w, http.StatusConflict, "this idempotency key was already used with different options")
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, storage.ErrOwnedProjectNotFound):
			writeError(w, http.StatusNotFound, "data pool not found")
		default:
			writeError(w, http.StatusInternalServerError, "unable to commit data pool changes")
		}
		return
	}
	if res.Replayed {
		computedImpact = assessDataPoolScriptImpact(res.Pool, res.Rows, res.LinkedScripts)
	}

	if !req.DryRun && !res.Replayed {
		action := "data_pool.copy"
		if mode == "replace" {
			action = "data_pool.commit"
		}
		s.recordAuditEvent(r, action, "success", "data_pool", res.Pool.ID, res.Pool.ProjectID, map[string]any{
			"source_pool_id":        id,
			"mode":                  mode,
			"row_count":             res.RowCount,
			"active_row_count":      res.ActiveRowCount,
			"revision":              res.RowsRevision,
			"breaking_acknowledged": req.AllowBreakingScriptImpact && computedImpact.Breaking,
		})
	}

	resp := DataPoolCommitResponse{
		DataPool:       res.Pool,
		RowCount:       res.RowCount,
		ActiveRowCount: res.ActiveRowCount,
		Revision:       res.RowsRevision,
		Replayed:       res.Replayed,
		DryRun:         req.DryRun,
		ScriptImpact:   computedImpact,
	}
	if !req.DryRun && mode != "replace" && !res.Replayed {
		writeJSON(w, http.StatusCreated, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
