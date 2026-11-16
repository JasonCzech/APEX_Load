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
	IdempotencyKey     string `json:"idempotency_key"`
	ExpectedInstanceID string `json:"expected_instance_id"`
	OutputPoolName     string `json:"output_pool_name"`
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
	Revision string                  `json:"revision,omitempty"`
	Replayed bool                    `json:"replayed"`
}

// The snapshot reads at one revision. A table that changes between pages is
// read again from the start, a bounded number of times.
const projectTableSnapshotAttempts = 3

var (
	errProjectTableSnapshotTooLarge = errors.New("project live table snapshot exceeds the data pool bounds")
	// errProjectTableSnapshotChanged is the only error a save retries: the
	// table moved to another revision while it was read.
	errProjectTableSnapshotChanged = errors.New("project live table changed while it was read")
)

// projectTableSnapshotPoolID is the pool a save request creates. The same
// table, instance and idempotency key always name the same pool, so a retry
// after a lost response finds it instead of making a second one.
func projectTableSnapshotPoolID(tableID, instanceID, key string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("apexload:project-live-table-pool:"+tableID+":"+instanceID+":"+key)).String()
}

// readProjectTableSnapshot reads every row of the instance at one revision.
// It never mixes rows of two revisions: a change during the read is a conflict.
func readProjectTableSnapshot(ctx context.Context, core *livetable.Table) ([]livetable.Row, []string, uint64, error) {
	revision := core.Stats().Revision
	rows := []livetable.Row{}
	var columns []string
	bytes := 0
	limit := 100
	for offset := 0; ; {
		if err := ctx.Err(); err != nil {
			return nil, nil, 0, err
		}
		page, err := core.Inspect(offset, limit, revision)
		if livetable.CodeOf(err) == livetable.CodeConflict {
			return nil, nil, 0, errProjectTableSnapshotChanged
		}
		if livetable.CodeOf(err) == livetable.CodeCapacity && limit > 1 {
			// Large cells may not fit a full page; keep the revision and offset.
			limit = max(1, limit/2)
			continue
		}
		if livetable.CodeOf(err) == livetable.CodeInvalid && limit > 1 {
			// A table with a small row limit or many columns admits smaller pages.
			limit = max(1, limit/2)
			continue
		}
		if err != nil {
			return nil, nil, 0, err
		}
		if page.Revision != revision {
			return nil, nil, 0, errProjectTableSnapshotChanged
		}
		columns = page.Columns
		for _, row := range page.Rows {
			for key, value := range row.Values {
				bytes += len(key) + len(value)
			}
			if bytes > 8<<20 || len(rows) >= storage.MaxLiveTableSeedRows {
				return nil, nil, 0, errProjectTableSnapshotTooLarge
			}
			rows = append(rows, row)
		}
		if len(page.Rows) == 0 || offset+len(page.Rows) >= int(page.Count) {
			break
		}
		offset += len(page.Rows)
	}
	// Revision 0 is not checked page by page, so check the whole read once.
	if core.Stats().Revision != revision {
		return nil, nil, 0, errProjectTableSnapshotChanged
	}
	return rows, columns, revision, nil
}

// projectTableSnapshotRows turns table rows into pool rows. Rows a worker had
// leased are copied as available rows; quarantined work stays out of runs.
func projectTableSnapshotRows(rows []livetable.Row) []*storage.SharedDataPoolRow {
	out := make([]*storage.SharedDataPoolRow, 0, len(rows))
	for _, row := range rows {
		status := "available"
		if row.State == "quarantined" {
			status = "disabled"
		}
		values := make(map[string]string, len(row.Values))
		for key, value := range row.Values {
			values[key] = value
		}
		out = append(out, &storage.SharedDataPoolRow{ID: row.ID, Data: values, Status: status, Version: 1})
	}
	return out
}

func (s *Server) handleSaveProjectLiveTableAsPool(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), projectLiveTableServiceTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	project, ok := s.projectTableRequest(w, r)
	if !ok {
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
	poolID := projectTableSnapshotPoolID(table, input.ExpectedInstanceID, input.IdempotencyKey)
	writeAccess := withServiceAccountScope(editorProjectAccess(resolveProjectIDFromPath), liveTablePersistenceServiceAccountScope)
	readAccess := withServiceAccountScope(viewerProjectAccess(resolveProjectIDFromPath), "read")
	// Copying rows reads the table and writes a pool: both grants, before any
	// audit or read. They are checked again just before the write.
	if !s.reauthorizeProjectTableAccess(w, r, project, writeAccess) || !s.reauthorizeProjectTableAccess(w, r, project, readAccess) || !s.requireProjectTableSaveScopes(w, r) {
		return
	}

	// A retry of a request that already committed answers from the pool it made,
	// whatever the table holds now.
	if existing, getErr := s.store.GetDataPool(poolID); getErr == nil && existing != nil {
		if normalizeProjectID(existing.ProjectID) != normalizeProjectID(project) || existing.Name != name {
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
		if !errors.Is(err, errProjectTableSnapshotChanged) {
			break
		}
	}
	switch {
	case errors.Is(err, errProjectTableSnapshotTooLarge):
		if fail("too_large", nil) {
			writeError(w, 409, "the table holds more than a data pool saved from it may (8 MiB of values or 100,000 rows)")
		}
		return
	case errors.Is(err, errProjectTableSnapshotChanged):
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
	poolRows := projectTableSnapshotRows(rows)
	if err := validateExecutableDataPoolRows(poolRows); err != nil {
		if fail("invalid_rows", nil) {
			writeError(w, 409, "the table's rows exceed executable data pool limits")
		}
		return
	}
	// The audit and the reads can take a while. Copying values into a pool both
	// reads the table and writes a pool, so both grants must still hold now.
	if !s.reauthorizeProjectTableAccess(w, r, project, writeAccess) || !s.reauthorizeProjectTableAccess(w, r, project, readAccess) || !s.requireProjectTableSaveScopes(w, r) {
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
	result, err := seeds.SaveLiveTableSnapshotAsPool(saveCtx, storage.LiveTableSnapshotPoolRequest{PoolID: poolID, ProjectID: project, Name: name, Columns: columns, Rows: poolRows}, liveStorageTerm(term))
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
		rowCount, savedRevision = s.projectTableSnapshotPoolRowCount(result.Pool.ID), ""
	}
	details := map[string]any{"instance_id": input.ExpectedInstanceID, "output_pool_id": result.Pool.ID, "row_count": rowCount, "revision": savedRevision, "replayed": result.Replayed}
	if err := s.completeRequiredAuditOperation(r, auditID, "project_live_table.save_as_pool", "success", "success", "project_live_table", table, project, details); err != nil {
		// The pool exists; a retry with the same key answers from it.
		writeError(w, 503, "save audit is unavailable; retry with the same idempotency key")
		return
	}
	status := 201
	if result.Replayed {
		status = 200
	}
	writeJSON(w, status, ProjectLiveTableSaveAsPoolResponse{DataPool: result.Pool, RowCount: rowCount, Revision: savedRevision, Replayed: result.Replayed})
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

// requireProjectTableSaveScopes holds a service account to both scopes a save
// needs. The route admits scripts:write; the re-checks above match scopes to
// the route, not to their requirement, so the read scope is checked here.
func (s *Server) requireProjectTableSaveScopes(w http.ResponseWriter, r *http.Request) bool {
	settings := s.authSettingsForRequest()
	if _, _, ok := devPreviewResolutionForRequest(settings, r); ok || isAuthBypassMode(settings.Mode) {
		return true
	}
	resolution, err := resolveRequestAuth(r, settings, s.store, s.activeLocalAuthGeneration())
	if err != nil {
		writeError(w, 403, "project table permission is no longer available")
		return false
	}
	if !serviceAccountAllowsScopes(resolution.ServiceAccount, []string{liveTablePersistenceServiceAccountScope, "read"}) {
		writeError(w, http.StatusForbidden, "service account token scope does not allow this operation; saving a table needs scripts:write and read")
		return false
	}
	return true
}
