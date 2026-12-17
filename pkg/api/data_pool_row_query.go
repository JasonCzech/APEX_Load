package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Data pool row search and sort read the whole pool on the controller
// (storage.QueryDataPoolRows), so both read routes admit at most
// dataPoolRowQueryConcurrency of them at once.
const (
	maxDataPoolRowSearchChars       = 200
	maxDataPoolRowSearchColumnChars = 128
	maxDataPoolFilterColumns        = 50
	maxDataPoolFilterValuesPerCol   = 500
	dataPoolRowQueryConcurrency     = 2
	dataPoolRowQueryGateWait        = 10 * time.Second
)

var (
	errDataPoolRowQueryUnsupported = errors.New("data pool row search and sort are not supported by this storage backend")
	errDataPoolRowQueryBusy        = errors.New("data pool row search is busy")
	errDataPoolRowQueryPoolMissing = errors.New("data pool not found")
)

type dataPoolRowQuerier interface {
	QueryDataPoolRows(ctx context.Context, poolID string, q storage.DataPoolRowQuery) (storage.DataPoolRowQueryResult, error)
}

type unknownDataPoolSortColumnError struct{ column string }

func (e unknownDataPoolSortColumnError) Error() string {
	return fmt.Sprintf("unknown sort column %q", e.column)
}

// dataPoolRowQueryParams are the search, sort and paging-fence parameters of
// the two row read routes. Each handler reads them with literal
// r.URL.Query().Get calls, so the OpenAPI inference lists them.
type dataPoolRowQueryParams struct {
	Search        string
	SearchColumn  string
	ColumnFilters map[string][]string
	IncludeFacets bool
	Sort          string
	Descending    bool
	// Revision is the revision a previous page returned; a different current
	// revision answers 409.
	Revision string
}

// queries reports whether the request searches, filters, computes facets, or sorts;
// without any of them, the unfiltered stored-order paths answer as before.
func (p dataPoolRowQueryParams) queries() bool {
	return p.Search != "" || len(p.ColumnFilters) > 0 || p.IncludeFacets || p.Sort != ""
}

// parseDataPoolRowQueryParams validates the parameters and returns the 400
// text for a refusal.
func parseDataPoolRowQueryParams(hasCursor bool, search, searchColumn, filtersRaw, facetsRaw, sortColumn, order, revision string) (dataPoolRowQueryParams, string) {
	params := dataPoolRowQueryParams{
		Search:       strings.TrimSpace(search),
		SearchColumn: strings.TrimSpace(searchColumn),
		Sort:         strings.TrimSpace(sortColumn),
		Revision:     strings.TrimSpace(revision),
	}
	order = strings.TrimSpace(order)
	filtersTrimmed := strings.TrimSpace(filtersRaw)
	facetsTrimmed := strings.TrimSpace(facetsRaw)
	if facetsTrimmed != "" {
		parsedFacets, err := strconv.ParseBool(facetsTrimmed)
		if err != nil {
			return params, "facets must be true or false"
		}
		params.IncludeFacets = parsedFacets
	}
	if filtersTrimmed != "" {
		var rawFilters map[string][]string
		if err := json.Unmarshal([]byte(filtersTrimmed), &rawFilters); err != nil {
			return params, "filters must be a JSON object mapping column names to string arrays"
		}
		normalized, problem := normalizeColumnFilterMap(rawFilters)
		if problem != "" {
			return params, problem
		}
		params.ColumnFilters = normalized
	}
	if hasCursor {
		if params.Search != "" || params.Sort != "" || order != "" || params.Revision != "" {
			return params, "cursor cannot be combined with search, sort, order or revision; use offset"
		}
		if params.SearchColumn != "" || len(params.ColumnFilters) > 0 || params.IncludeFacets {
			return params, "cursor cannot be combined with search_column, filters or facets; use offset"
		}
	}
	if order != "" {
		if params.Sort == "" {
			return params, "order requires sort"
		}
		switch strings.ToLower(order) {
		case "asc":
		case "desc":
			params.Descending = true
		default:
			return params, "order must be asc or desc"
		}
	}
	if utf8.RuneCountInString(params.Search) > maxDataPoolRowSearchChars {
		return params, fmt.Sprintf("search is limited to %d characters", maxDataPoolRowSearchChars)
	}
	if utf8.RuneCountInString(params.SearchColumn) > maxDataPoolRowSearchColumnChars {
		return params, fmt.Sprintf("search_column is limited to %d characters", maxDataPoolRowSearchColumnChars)
	}
	return params, ""
}

func normalizeColumnFilterMap(raw map[string][]string) (map[string][]string, string) {
	if len(raw) == 0 {
		return nil, ""
	}
	if len(raw) > maxDataPoolFilterColumns {
		return nil, fmt.Sprintf("filters is limited to %d columns", maxDataPoolFilterColumns)
	}
	cols := make([]string, 0, len(raw))
	for col := range raw {
		trimmed := strings.TrimSpace(col)
		if trimmed == "" {
			return nil, "filters cannot contain blank column names"
		}
		cols = append(cols, col)
	}
	sort.Strings(cols)
	out := make(map[string][]string, len(cols))
	for _, col := range cols {
		values := raw[col]
		if len(values) == 0 {
			continue
		}
		trimmedCol := strings.TrimSpace(col)
		seen := make(map[string]struct{}, len(values))
		dedup := append([]string(nil), out[trimmedCol]...)
		for _, existing := range dedup {
			seen[existing] = struct{}{}
		}
		for _, v := range values {
			if strings.TrimSpace(v) == "" {
				v = ""
			}
			if _, ok := seen[v]; ok {
				continue
			}
			if len(dedup) >= maxDataPoolFilterValuesPerCol {
				return nil, fmt.Sprintf("filter on column %q is limited to %d values", trimmedCol, maxDataPoolFilterValuesPerCol)
			}
			seen[v] = struct{}{}
			dedup = append(dedup, v)
		}
		out[trimmedCol] = dedup
	}
	if len(out) == 0 {
		return nil, ""
	}
	return out, ""
}

// dataPoolSortWindowProblem returns the 400 text when a sorted request
// starts past the sort window.
func dataPoolSortWindowProblem(params dataPoolRowQueryParams, offset int) string {
	if params.Sort != "" && offset >= storage.MaxDataPoolRowSortWindow {
		return fmt.Sprintf("sorted rows can be paged up to row %d; narrow the search", storage.MaxDataPoolRowSortWindow)
	}
	return ""
}

// clampDataPoolSortLimit cuts a sorted page short at the end of the sort
// window, so every row inside it can be read whatever the page size. It is
// compared without adding: a huge offset would overflow offset+limit.
func clampDataPoolSortLimit(params dataPoolRowQueryParams, limit, offset int) int {
	if params.Sort != "" && offset < storage.MaxDataPoolRowSortWindow && limit > storage.MaxDataPoolRowSortWindow-offset {
		return storage.MaxDataPoolRowSortWindow - offset
	}
	return limit
}

type dataPoolRowQueryPage struct {
	Rows            []*storage.SharedDataPoolRow
	Total           int
	UnfilteredTotal int
	Revision        string
	Facets          map[string]storage.DataPoolColumnFacet
}

// queryDataPoolRows answers one searched or sorted page. The pool's page
// state is read before and after the scan; a write in between retries the
// scan once, then answers stale (409). knownColumns are the pool's listed
// columns, which make a sort column known even when no row carries it.
func (s *Server) queryDataPoolRows(ctx context.Context, poolID string, knownColumns []string, params dataPoolRowQueryParams, limit, offset int) (dataPoolRowQueryPage, error) {
	querier, ok := s.store.(dataPoolRowQuerier)
	if !ok {
		return dataPoolRowQueryPage{}, errDataPoolRowQueryUnsupported
	}
	stateReader, ok := s.store.(dataPoolRowsPageStateReader)
	if !ok {
		return dataPoolRowQueryPage{}, errDataPoolRowQueryUnsupported
	}
	release, err := s.acquireDataPoolRowQuerySlot(ctx)
	if err != nil {
		return dataPoolRowQueryPage{}, err
	}
	defer release()

	query := storage.DataPoolRowQuery{
		Search:        params.Search,
		SearchColumn:  params.SearchColumn,
		ColumnFilters: params.ColumnFilters,
		IncludeFacets: params.IncludeFacets,
		KnownColumns:  knownColumns,
		SortColumn:    params.Sort,
		Descending:    params.Descending,
		Limit:         limit,
		Offset:        offset,
	}
	for attempt := 0; attempt < 2; attempt++ {
		revision, total, err := stateReader.DataPoolRowsPageState(poolID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return dataPoolRowQueryPage{}, errDataPoolRowQueryPoolMissing
			}
			return dataPoolRowQueryPage{}, fmt.Errorf("load data pool row revision: %w", err)
		}
		if params.Revision != "" && params.Revision != revision {
			return dataPoolRowQueryPage{}, errStaleDataPoolRowCursor
		}
		result, err := querier.QueryDataPoolRows(ctx, poolID, query)
		if err != nil {
			return dataPoolRowQueryPage{}, err
		}
		verifiedRevision, verifiedTotal, err := stateReader.DataPoolRowsPageState(poolID)
		if err != nil {
			// Deleting a data pool removes its rows without advancing the
			// revision: one deleted during the scan is gone, not a fault.
			if errors.Is(err, sql.ErrNoRows) {
				return dataPoolRowQueryPage{}, errDataPoolRowQueryPoolMissing
			}
			return dataPoolRowQueryPage{}, fmt.Errorf("verify data pool row revision: %w", err)
		}
		if verifiedRevision != revision || verifiedTotal != total {
			continue
		}
		if params.Sort != "" && !result.SortColumnSeen && !dataPoolListsColumn(knownColumns, params.Sort) {
			return dataPoolRowQueryPage{}, unknownDataPoolSortColumnError{column: params.Sort}
		}
		rows := result.Rows
		if rows == nil {
			rows = []*storage.SharedDataPoolRow{}
		}
		return dataPoolRowQueryPage{Rows: rows, Total: result.Matched, UnfilteredTotal: total, Revision: revision, Facets: result.Facets}, nil
	}
	return dataPoolRowQueryPage{}, errStaleDataPoolRowCursor
}

func dataPoolListsColumn(columns []string, column string) bool {
	for _, listed := range columns {
		if strings.TrimSpace(listed) == column {
			return true
		}
	}
	return false
}

// acquireDataPoolRowQuerySlot waits, bounded by the request, for one of the
// process's row query slots.
func (s *Server) acquireDataPoolRowQuerySlot(ctx context.Context) (func(), error) {
	s.dataPoolRowQuerySlotsOnce.Do(func() {
		s.dataPoolRowQuerySlots = make(chan struct{}, dataPoolRowQueryConcurrency)
	})
	// A request already gone takes no slot (select would pick at random).
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wait := s.dataPoolRowQueryWait
	if wait <= 0 {
		wait = dataPoolRowQueryGateWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case s.dataPoolRowQuerySlots <- struct{}{}:
		return func() { <-s.dataPoolRowQuerySlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, errDataPoolRowQueryBusy
	}
}

// writeDataPoolRowQueryError answers a failed row query. It takes the request
// so the OpenAPI call-graph walk reaches its statuses.
func writeDataPoolRowQueryError(w http.ResponseWriter, r *http.Request, err error) {
	var unknownColumn unknownDataPoolSortColumnError
	switch {
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		// The client went away (a search box that moved on, say): there is
		// no one to answer, and the access log records 499, not a fault.
		return
	case errors.Is(err, context.DeadlineExceeded):
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "data pool row search timed out; retry"})
	case errors.As(err, &unknownColumn):
		writeError(w, http.StatusBadRequest, unknownColumn.Error())
	case errors.Is(err, storage.ErrDataPoolRowSortWindow):
		writeError(w, http.StatusBadRequest, fmt.Sprintf("sorted rows can be paged up to row %d; narrow the search", storage.MaxDataPoolRowSortWindow))
	case errors.Is(err, errDataPoolRowQueryPoolMissing):
		writeError(w, http.StatusNotFound, "data pool not found")
	// writeError hides every 5xx message; these two are answers, not faults,
	// so they carry their own text.
	case errors.Is(err, errDataPoolRowQueryUnsupported):
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": errDataPoolRowQueryUnsupported.Error()})
	case errors.Is(err, errDataPoolRowQueryBusy):
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "data pool row search is busy; retry"})
	default:
		writeDataPoolRowCursorError(w, r, err)
	}
}

type plainDataPoolRowsPage struct {
	Rows     []*storage.SharedDataPoolRow
	Total    int
	Revision string
}

// listPlainDataPoolRowsPage answers an unfiltered offset page. The revision
// is read before the rows and verified after them, so the revision a page
// returns is the one its rows belong to; a write in between retries once,
// then answers stale (409) when the caller fences on a revision. A first
// page that keeps changing is still answered, with no revision, so nothing
// can fence on it. A requested revision that is not current is stale, and
// one naming a data pool that does not exist is not found. On a store
// without page state the page is read unfenced, as before.
func (s *Server) listPlainDataPoolRowsPage(poolID string, limit, offset int, requestedRevision string) (plainDataPoolRowsPage, error) {
	stateReader, fenced := s.store.(dataPoolRowsPageStateReader)
	var unverified plainDataPoolRowsPage
	for attempt := 0; attempt < 2; attempt++ {
		revision := ""
		if fenced {
			current, _, err := stateReader.DataPoolRowsPageState(poolID)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				// An unknown pool lists no rows, as it always has, unless
				// the caller fences on a revision it cannot have read.
				if requestedRevision != "" {
					return plainDataPoolRowsPage{}, errDataPoolRowQueryPoolMissing
				}
			case err != nil:
				// Unfenced pages are served without a revision, as before;
				// a fenced one cannot be checked.
				if requestedRevision != "" {
					return plainDataPoolRowsPage{}, fmt.Errorf("load data pool row revision: %w", err)
				}
			default:
				revision = current
			}
		}
		// A store without page state cannot check a revision; it ignores it.
		if fenced && requestedRevision != "" && requestedRevision != revision {
			return plainDataPoolRowsPage{}, errStaleDataPoolRowCursor
		}
		rows, err := s.listDataPoolRowsPage(poolID, limit, offset)
		if err != nil {
			return plainDataPoolRowsPage{}, fmt.Errorf("list data pool rows: %w", err)
		}
		if rows == nil {
			rows = []*storage.SharedDataPoolRow{}
		}
		total, err := s.dataPoolRowCount(poolID)
		if err != nil {
			return plainDataPoolRowsPage{}, fmt.Errorf("count data pool rows: %w", err)
		}
		if fenced && revision != "" {
			verified, _, err := stateReader.DataPoolRowsPageState(poolID)
			if errors.Is(err, sql.ErrNoRows) {
				return plainDataPoolRowsPage{}, errDataPoolRowQueryPoolMissing
			}
			if err != nil {
				if requestedRevision == "" {
					return plainDataPoolRowsPage{Rows: rows, Total: total}, nil
				}
				return plainDataPoolRowsPage{}, fmt.Errorf("verify data pool row revision: %w", err)
			}
			if verified != revision {
				unverified = plainDataPoolRowsPage{Rows: rows, Total: total}
				continue
			}
		}
		return plainDataPoolRowsPage{Rows: rows, Total: total, Revision: revision}, nil
	}
	if requestedRevision == "" {
		return unverified, nil
	}
	return plainDataPoolRowsPage{}, errStaleDataPoolRowCursor
}
