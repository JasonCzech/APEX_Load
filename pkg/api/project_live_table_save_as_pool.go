package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/storage"
)

// ProjectLiveTableSaveAsPoolRequest saves one consistent snapshot of a project
// live table as a new data pool. The table is not changed.
type ProjectLiveTableSaveAsPoolRequest struct {
	IdempotencyKey     string                      `json:"idempotency_key"`
	ExpectedInstanceID string                      `json:"expected_instance_id"`
	OutputPoolName     string                      `json:"output_pool_name"`
	FilterQuery        ProjectLiveTableFilterQuery `json:"filter_query,omitempty"`
}

// ProjectLiveTableSaveAsPoolResponse names the pool. Replayed is true when an
// earlier attempt with the same idempotency key created it; RowCount is then
// the pool's current row count, and Revision is absent. The identity check
// compares the pool's name: after the pool is renamed, the same request is
// refused as "different options"; after it is deleted, the same request
// creates it again from the table's current rows.
type ProjectLiveTableSaveAsPoolResponse struct {
	DataPool *storage.SharedDataPool `json:"data_pool"`
	RowCount int                     `json:"row_count"`
	// LeasedRows were held by workers when the table was read. They are saved
	// as disabled rows, which runs skip, so in-flight work is not done twice.
	LeasedRows int    `json:"leased_rows,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Replayed   bool   `json:"replayed"`
}

// The snapshot reads at one revision. A table that changes between pages is
// read again from the start, a bounded number of times.
const projectTableSnapshotAttempts = 3

// projectTableSnapshotPoolID is the pool a save request creates. The same
// table, instance and idempotency key always name the same pool, so a retry
// after a lost response finds it instead of making a second one.
func projectTableSnapshotPoolID(tableID, instanceID, key string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("apexload:project-live-table-pool:"+tableID+":"+instanceID+":"+key)).String()
}

// readProjectTableSnapshot reads every row of an instance at its current
// revision. A variable so tests can stand in for a table that keeps changing.
var readProjectTableSnapshot = func(ctx context.Context, core *livetable.Table) ([]livetable.Row, []string, uint64, error) {
	revision := core.Stats().Revision
	rows, columns, err := liveTableExportRows(ctx, core, revision)
	return rows, columns, revision, err
}

// handleSaveProjectLiveTableAsPool saves one consistent snapshot of a
// project live table as a new data pool. Missing tables and instances, and
// shared live-table refusals, answer through writeProjectTableError.
//
// OpenAPI-Responses: 404, 409, 429, 503
func (s *Server) handleSaveProjectLiveTableAsPool(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), projectLiveTableServiceTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	project, ok := s.projectTableRequest(w, r)
	if !ok {
		return
	}
	if s.runner.runnerExecutionSlot() != 0 {
		writeProjectTableError(w, errProjectLiveTablesPrimaryOnly)
		return
	}
	var input ProjectLiveTableSaveAsPoolRequest
	if !decodeProjectTableBody(w, r, &input) {
		return
	}
	key, keyErr := uuid.Parse(input.IdempotencyKey)
	name := strings.TrimSpace(input.OutputPoolName)
	if keyErr != nil || key == uuid.Nil || key.String() != input.IdempotencyKey || input.ExpectedInstanceID == "" || name == "" || len(name) > 256 {
		writeError(w, 400, "saving requires a canonical UUID idempotency_key, expected_instance_id and an output_pool_name of 1..256 bytes")
		return
	}
	svc := s.runner.projectLiveTableService()
	definition, err := svc.Get(r.Context(), project, r.PathValue("tableID"))
	if err != nil {
		writeProjectTableError(w, err)
		return
	}
	table := definition.ID
	filterSpec, filterProblem := parseFilterQueryInput(&input.FilterQuery)
	if filterProblem != "" {
		writeError(w, 400, filterProblem)
		return
	}
	expectedDescription := "Saved from a project live table"
	if filterSpec != nil {
		expectedDescription = "Saved from a project live table (filtered: " + filterSpecDigest(filterSpec) + ")"
	}
	poolID := projectTableSnapshotPoolID(table, input.ExpectedInstanceID, input.IdempotencyKey)
	writeAccess := withServiceAccountScope(editorProjectAccess(resolveProjectIDFromPath), liveTablePersistenceServiceAccountScope)
	readAccess := withServiceAccountScope(viewerProjectAccess(resolveProjectIDFromPath), "read")
	// Copying rows reads the table and writes a pool: both grants, before any
	// audit or read. They are checked again just before the write.
	if !s.reauthorizeProjectTableAccess(w, r, project, writeAccess, readAccess) {
		return
	}

	// A retry of a request that already committed answers from the pool it made,
	// whatever the table holds now.
	if existing, getErr := s.store.GetDataPool(poolID); getErr == nil && existing != nil {
		existingDesc := strings.TrimSpace(existing.Description)
		if existingDesc == "" {
			existingDesc = "Saved from a project live table"
		}
		if normalizeProjectID(existing.ProjectID) != normalizeProjectID(project) || existing.Name != name || existingDesc != expectedDescription {
			writeError(w, 409, "this idempotency key was already used with different options")
			return
		}
		s.respondProjectTableSnapshotReplay(w, r, project, table, input.ExpectedInstanceID, existing)
		return
	}

	// The copied rows stay in memory across storage and audit I/O: hold the same
	// bounded raw-data slot as preview and export for the whole request.
	if !s.runner.liveTablesResponseMu.TryLock() {
		w.Header().Set("Retry-After", "1")
		writeError(w, 429, "table preview, export or save is busy; retry")
		return
	}
	defer s.runner.liveTablesResponseMu.Unlock()
	term, err := s.runner.captureProjectLiveTableTerm()
	if err != nil {
		writeProjectTableError(w, err)
		return
	}
	_, seeds, err := s.runner.liveStore()
	if err != nil {
		writeError(w, 503, "live table persistence is unavailable")
		return
	}
	auditID, err := s.beginRequiredAuditOperation(r, "project_live_table.save_as_pool", "project_live_table", table, project, map[string]any{"instance_id": input.ExpectedInstanceID, "output_pool_id": poolID})
	if err != nil {
		writeError(w, 503, "save audit is unavailable")
		return
	}
	fail := func(outcome string, details map[string]any) bool {
		if auditErr := s.completeRequiredAuditOperation(r, auditID, "project_live_table.save_as_pool", "failed", outcome, "project_live_table", table, project, details); auditErr != nil {
			writeError(w, 503, "save audit is unavailable")
			return false
		}
		return true
	}

	var rows []livetable.Row
	var columns []string
	var revision uint64
	for attempt := 0; attempt < projectTableSnapshotAttempts; attempt++ {
		err = svc.WithInspection(r.Context(), project, table, input.ExpectedInstanceID, func(ctx context.Context, core *livetable.Table) error {
			var readErr error
			rows, columns, revision, readErr = readProjectTableSnapshot(ctx, core)
			return readErr
		})
		if !errors.Is(err, errLiveTableExportChanged) {
			break
		}
	}
	switch {
	case errors.Is(err, errLiveTableExportTooLarge):
		if fail("too_large", nil) {
			writeError(w, 409, "the table holds more than a data pool saved from it may (8 MiB of values or 100,000 rows)")
		}
		return
	case errors.Is(err, errLiveTableExportChanged):
		if fail("changing", nil) {
			writeError(w, 409, "the table kept changing while it was read; quiesce it or try again")
		}
		return
	case err != nil:
		if fail("unavailable", nil) {
			writeProjectTableError(w, err)
		}
		return
	}
	poolRows, leasedRows := poolRowsFromLiveTable(rows)
	if filterSpec != nil {
		leasedByRow := make(map[*storage.SharedDataPoolRow]bool, len(rows))
		for i, row := range rows {
			if row.State == "leased" && i < len(poolRows) {
				leasedByRow[poolRows[i]] = true
			}
		}
		poolRows = storage.FilterAndSortDataPoolRows(poolRows, filterSpec)
		leasedRows = 0
		for _, poolRow := range poolRows {
			if leasedByRow[poolRow] {
				leasedRows++
			}
		}
	}
	if err := validateExecutableDataPoolRows(poolRows); err != nil {
		if fail("invalid_rows", nil) {
			writeError(w, 409, "the table's rows exceed executable data pool limits")
		}
		return
	}
	// The audit and the reads can take a while. Copying values into a pool both
	// reads the table and writes a pool, so both grants must still hold now.
	if !s.reauthorizeProjectTableAccess(w, r, project, writeAccess, readAccess) {
		// The re-check has already answered the request; only the audit is left.
		outcome := "forbidden"
		if r.Context().Err() != nil {
			outcome = "expired"
		}
		_ = s.completeRequiredAuditOperation(r, auditID, "project_live_table.save_as_pool", "failed", outcome, "project_live_table", table, project, nil)
		return
	}
	if !s.runner.projectLiveTableTermCurrent(term) {
		if fail("owner_changed", nil) {
			writeError(w, 409, "project live table owner changed; refresh before saving")
		}
		return
	}
	saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	defer saveCancel()
	result, err := seeds.SaveLiveTableSnapshotAsPool(saveCtx, storage.LiveTableSnapshotPoolRequest{PoolID: poolID, ProjectID: project, Name: name, Description: expectedDescription, Columns: columns, Rows: poolRows}, s.runner.liveStorageTerm(term))
	if err != nil {
		if fail("storage", nil) {
			if errors.Is(err, storage.ErrLiveTableConflict) {
				writeError(w, 409, "this idempotency key was already used with different options")
			} else {
				writeProjectTableError(w, err)
			}
		}
		return
	}
	rowCount, savedRevision := len(poolRows), strconv.FormatUint(revision, 10)
	if result.Replayed {
		// Another request with this identity committed first: describe its pool,
		// not the rows this request read.
		rowCount, savedRevision, leasedRows = s.projectTableSnapshotPoolRowCount(result.Pool.ID), "", 0
	}
	details := map[string]any{"instance_id": input.ExpectedInstanceID, "output_pool_id": result.Pool.ID, "row_count": rowCount, "leased_rows": leasedRows, "revision": savedRevision, "replayed": result.Replayed}
	if err := s.completeRequiredAuditOperation(r, auditID, "project_live_table.save_as_pool", "success", "success", "project_live_table", table, project, details); err != nil {
		// The pool exists; a retry with the same key answers from it.
		writeError(w, 503, "save audit is unavailable; retry with the same idempotency key")
		return
	}
	response := ProjectLiveTableSaveAsPoolResponse{DataPool: result.Pool, RowCount: rowCount, LeasedRows: leasedRows, Revision: savedRevision, Replayed: result.Replayed}
	// Literal statuses, so the generated contract types both answers.
	if result.Replayed {
		writeJSON(w, 200, response)
		return
	}
	writeJSON(w, 201, response)
}

// respondProjectTableSnapshotReplay answers a retry whose pool already exists.
// It is audited like the first attempt, so a save whose first success audit
// failed still leaves a success record when the retry finds its pool.
func (s *Server) respondProjectTableSnapshotReplay(w http.ResponseWriter, r *http.Request, project, table, instance string, pool *storage.SharedDataPool) {
	details := map[string]any{"instance_id": instance, "output_pool_id": pool.ID, "replayed": true}
	auditID, err := s.beginRequiredAuditOperation(r, "project_live_table.save_as_pool", "project_live_table", table, project, details)
	if err != nil {
		writeError(w, 503, "save audit is unavailable")
		return
	}
	response := ProjectLiveTableSaveAsPoolResponse{DataPool: pool, RowCount: s.projectTableSnapshotPoolRowCount(pool.ID), Replayed: true}
	details["row_count"] = response.RowCount
	if err := s.completeRequiredAuditOperation(r, auditID, "project_live_table.save_as_pool", "success", "replayed", "project_live_table", table, project, details); err != nil {
		writeError(w, 503, "save audit is unavailable; retry with the same idempotency key")
		return
	}
	writeJSON(w, 200, response)
}

func (s *Server) projectTableSnapshotPoolRowCount(poolID string) int {
	if counter, ok := s.store.(interface{ CountDataPoolRows(string) (int, error) }); ok {
		if count, err := counter.CountDataPoolRows(poolID); err == nil {
			return count
		}
	}
	return 0
}
