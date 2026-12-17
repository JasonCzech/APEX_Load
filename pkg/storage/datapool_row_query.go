package storage

import (
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MaxDataPoolRowSortWindow is how deep a sorted row query may page: a sorted
// query keeps at most offset+limit rows in memory, whatever the pool's size.
const MaxDataPoolRowSortWindow = 10000

// MaxDataPoolFacetValuesPerColumn caps the distinct values returned per column
// facet so wide or high-cardinality pools keep response sizes bounded.
const MaxDataPoolFacetValuesPerColumn = 250

const maxTrackedFacetDistinct = 2000

// dataPoolRowQueryBatch is how many rows one database read of a row query
// returns. The scan reads the pool in keyset batches rather than one long
// statement: SQLite has a single connection, and an open result set would
// hold it (and every other store call) for the whole scan. Tests lower it.
var dataPoolRowQueryBatch = 1000

// ErrDataPoolRowSortWindow refuses a sorted query that starts at or past
// MaxDataPoolRowSortWindow; one that only reaches past it is cut short.
var ErrDataPoolRowSortWindow = errors.New("sorted data pool rows can be paged only within the sort window")

// DataPoolColumnValueCount reports a distinct cell value and how many rows match
// it under all other active filters. An empty Value represents blank or unset.
type DataPoolColumnValueCount struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// DataPoolColumnFacet holds distinct value counts for a single column.
type DataPoolColumnFacet struct {
	Values    []DataPoolColumnValueCount `json:"values"`
	Truncated bool                       `json:"truncated,omitempty"`
}

// DataPoolFilterSpec captures portable search, column-filter, and sort criteria
// shared by row queries, filtered pool copies, and filtered live-table saves.
type DataPoolFilterSpec struct {
	Search        string              `json:"search,omitempty"`
	SearchColumn  string              `json:"search_column,omitempty"`
	ColumnFilters map[string][]string `json:"column_filters,omitempty"`
	Sort          string              `json:"sort,omitempty"`
	Order         string              `json:"order,omitempty"`
}

// DataPoolRowQuery filters and sorts one data pool's rows.
type DataPoolRowQuery struct {
	// Search keeps rows with a value containing it, ignoring letter case.
	// Empty keeps every row.
	Search string
	// SearchColumn scopes Search to one column when non-empty.
	SearchColumn string
	// ColumnFilters requires every named column's value to match one of its
	// allowed values ("" matches blank or unset cells).
	ColumnFilters map[string][]string
	// IncludeFacets collects per-column distinct values and counts across rows
	// matching Search and all other ColumnFilters.
	IncludeFacets bool
	// KnownColumns seeds the columns included in Facets even when unset.
	KnownColumns []string
	// SortColumn orders rows by that column's value; empty keeps stored order.
	SortColumn string
	// Descending reverses numbers and text; blank values stay last.
	Descending bool
	Limit      int
	Offset     int
}

// DataPoolRowQueryResult is one page of a DataPoolRowQuery.
type DataPoolRowQueryResult struct {
	Rows []*SharedDataPoolRow
	// Matched is how many rows match the search (every row without one).
	Matched int
	// Scanned is how many rows the query read: the pool's size.
	Scanned int
	// SortColumnSeen reports whether any row carries SortColumn.
	SortColumnSeen bool
	// Facets holds distinct value counts per column when IncludeFacets was set.
	Facets map[string]DataPoolColumnFacet
}

// DataPoolRowValue is a row's value for a column: the exact key, else the
// lexicographically first raw key whose trimmed form equals the column
// (legacy rows were stored with padded keys).
func DataPoolRowValue(data map[string]string, column string) string {
	value, _ := dataPoolRowLookup(data, column)
	return value
}

func dataPoolRowLookup(data map[string]string, column string) (string, bool) {
	if value, ok := data[column]; ok {
		return value, true
	}
	matchedKey := ""
	found := false
	for key := range data {
		if strings.TrimSpace(key) != column {
			continue
		}
		if !found || key < matchedKey {
			matchedKey = key
			found = true
		}
	}
	if !found {
		return "", false
	}
	return data[matchedKey], true
}

// dataPoolRowMatches reports whether any value of the row contains the
// needle, which the caller has already lower-cased. Keys, status, ids and
// timestamps are never searched.
func dataPoolRowMatches(data map[string]string, lowerNeedle string) bool {
	return DataPoolRowMatchesSearch(data, lowerNeedle, "")
}

// DataPoolRowMatchesSearch reports whether a row matches lowerNeedle across all
// values or scoped to searchColumn when non-empty.
func DataPoolRowMatchesSearch(data map[string]string, lowerNeedle, searchColumn string) bool {
	if lowerNeedle == "" {
		return true
	}
	if searchColumn != "" {
		return strings.Contains(strings.ToLower(DataPoolRowValue(data, searchColumn)), lowerNeedle)
	}
	for _, value := range data {
		if strings.Contains(strings.ToLower(value), lowerNeedle) {
			return true
		}
	}
	return false
}

func buildColumnFilterSets(columnFilters map[string][]string) ([]string, map[string]map[string]struct{}) {
	if len(columnFilters) == 0 {
		return nil, nil
	}
	sets := make(map[string]map[string]struct{}, len(columnFilters))
	cols := make([]string, 0, len(columnFilters))
	for rawCol, allowed := range columnFilters {
		col := strings.TrimSpace(rawCol)
		if col == "" || len(allowed) == 0 {
			continue
		}
		set, exists := sets[col]
		if !exists {
			set = make(map[string]struct{}, len(allowed))
			sets[col] = set
			cols = append(cols, col)
		}
		for _, value := range allowed {
			set[normalizeFilterValue(value)] = struct{}{}
		}
	}
	if len(cols) == 0 {
		return nil, nil
	}
	sort.Strings(cols)
	return cols, sets
}

func normalizeFilterValue(val string) string {
	if strings.TrimSpace(val) == "" {
		return ""
	}
	return val
}

// DataPoolRowMatchesQuery reports whether data satisfies search (optionally
// scoped to searchColumn) and all multi-select columnFilters.
func DataPoolRowMatchesQuery(data map[string]string, lowerNeedle, searchColumn string, columnFilters map[string][]string) bool {
	if !DataPoolRowMatchesSearch(data, lowerNeedle, searchColumn) {
		return false
	}
	cols, sets := buildColumnFilterSets(columnFilters)
	for _, col := range cols {
		val := normalizeFilterValue(DataPoolRowValue(data, col))
		if _, ok := sets[col][val]; !ok {
			return false
		}
	}
	return true
}

// FilterAndSortDataPoolRows filters rows by spec and optionally sorts them using
// the same ordering rules as QueryDataPoolRows.
func FilterAndSortDataPoolRows(rows []*SharedDataPoolRow, spec *DataPoolFilterSpec) []*SharedDataPoolRow {
	if spec == nil {
		return append([]*SharedDataPoolRow(nil), rows...)
	}
	needle := strings.ToLower(strings.TrimSpace(spec.Search))
	searchCol := strings.TrimSpace(spec.SearchColumn)
	filterCols, filterSets := buildColumnFilterSets(spec.ColumnFilters)
	matched := make([]*SharedDataPoolRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		if !DataPoolRowMatchesSearch(row.Data, needle, searchCol) {
			continue
		}
		ok := true
		for _, col := range filterCols {
			if _, has := filterSets[col][normalizeFilterValue(DataPoolRowValue(row.Data, col))]; !has {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, row)
		}
	}
	sortCol := strings.TrimSpace(spec.Sort)
	if sortCol == "" || len(matched) <= 1 {
		return matched
	}
	descending := strings.EqualFold(strings.TrimSpace(spec.Order), "desc")
	indexed := make([]sortedDataPoolRow, len(matched))
	for i, row := range matched {
		indexed[i] = sortedDataPoolRow{
			key: newDataPoolRowSortKey(DataPoolRowValue(row.Data, sortCol), i),
			row: row,
		}
	}
	sort.Slice(indexed, func(i, j int) bool {
		return dataPoolRowSortsBefore(indexed[i].key, indexed[j].key, descending)
	})
	out := make([]*SharedDataPoolRow, len(indexed))
	for i, entry := range indexed {
		out[i] = entry.row
	}
	return out
}

// CompareDataPoolCellSortOrder orders two cell values using DataPoolRowQuery's
// ascending/descending rules (blank values stay last; equal values preserve
// index order via i < j).
func CompareDataPoolCellSortOrder(a, b string, indexA, indexB int, descending bool) bool {
	return dataPoolRowSortsBefore(newDataPoolRowSortKey(a, indexA), newDataPoolRowSortKey(b, indexB), descending)
}

// Sort classes, ascending: numbers, then text, then blank values.
const (
	dataPoolSortNumber = iota
	dataPoolSortText
	dataPoolSortBlank
)

type dataPoolRowSortKey struct {
	class  int
	number float64
	lower  string
	raw    string
	// index is the row's position in stored order; it breaks every tie, so
	// equal values keep stored order in both directions.
	index int
}

func newDataPoolRowSortKey(value string, index int) dataPoolRowSortKey {
	trimmed := strings.TrimSpace(value)
	key := dataPoolRowSortKey{raw: value, index: index}
	if trimmed == "" {
		key.class = dataPoolSortBlank
		return key
	}
	if number, ok := parseDataPoolSortNumber(trimmed); ok {
		key.class = dataPoolSortNumber
		key.number = number
		return key
	}
	key.class = dataPoolSortText
	key.lower = strings.ToLower(trimmed)
	return key
}

// parseDataPoolSortNumber reads a plain decimal number. Hexadecimal forms,
// NaN and infinities sort as text.
func parseDataPoolSortNumber(trimmed string) (float64, bool) {
	if strings.ContainsAny(trimmed, "xX_") {
		return 0, false
	}
	number, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return number, true
}

// dataPoolRowSortsBefore reports whether a sorts before b. Ascending order is
// numbers by value, then text by lower-cased form then raw bytes, then blank.
// Descending reverses numbers and text (text first, each in reverse); blank
// values stay last. Ties keep stored order.
func dataPoolRowSortsBefore(a, b dataPoolRowSortKey, descending bool) bool {
	if a.class != b.class {
		if a.class == dataPoolSortBlank || b.class == dataPoolSortBlank {
			return b.class == dataPoolSortBlank
		}
		if descending {
			return a.class > b.class
		}
		return a.class < b.class
	}
	if cmp := compareDataPoolSortValues(a, b); cmp != 0 {
		if descending {
			return cmp > 0
		}
		return cmp < 0
	}
	return a.index < b.index
}

func compareDataPoolSortValues(a, b dataPoolRowSortKey) int {
	switch a.class {
	case dataPoolSortNumber:
		switch {
		case a.number < b.number:
			return -1
		case a.number > b.number:
			return 1
		}
		return compareExactDataPoolNumbers(a.raw, b.raw)
	case dataPoolSortText:
		if cmp := strings.Compare(a.lower, b.lower); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.raw, b.raw)
	}
	return 0
}

// maxExactDataPoolNumberChars bounds the exact comparison of numbers that
// tie as float64 (integers past 2^53, long account numbers).
const maxExactDataPoolNumberChars = 128

// compareExactDataPoolNumbers breaks a float64 tie between two plain
// decimals (no exponent, at most maxExactDataPoolNumberChars) exactly; any
// other tie stays a tie. Exponents are left out so a value such as
// 1e-999999999, which parses as 0, never builds a huge exact number.
func compareExactDataPoolNumbers(a, b string) int {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if len(a) > maxExactDataPoolNumberChars || len(b) > maxExactDataPoolNumberChars ||
		strings.ContainsAny(a, "eE") || strings.ContainsAny(b, "eE") {
		return 0
	}
	exactA, okA := new(big.Rat).SetString(a)
	exactB, okB := new(big.Rat).SetString(b)
	if !okA || !okB {
		return 0
	}
	return exactA.Cmp(exactB)
}

type sortedDataPoolRow struct {
	key dataPoolRowSortKey
	row *SharedDataPoolRow
}

// worstFirstDataPoolRows is a heap whose top is the row that sorts last, so
// a bounded window can drop it when a better row arrives.
type worstFirstDataPoolRows struct {
	rows       []sortedDataPoolRow
	descending bool
}

func (h *worstFirstDataPoolRows) Len() int { return len(h.rows) }
func (h *worstFirstDataPoolRows) Less(i, j int) bool {
	return dataPoolRowSortsBefore(h.rows[j].key, h.rows[i].key, h.descending)
}
func (h *worstFirstDataPoolRows) Swap(i, j int) { h.rows[i], h.rows[j] = h.rows[j], h.rows[i] }
func (h *worstFirstDataPoolRows) Push(x any)    { h.rows = append(h.rows, x.(sortedDataPoolRow)) }
func (h *worstFirstDataPoolRows) Pop() any {
	last := h.rows[len(h.rows)-1]
	h.rows = h.rows[:len(h.rows)-1]
	return last
}

// QueryDataPoolRows returns one page of a data pool's rows filtered by
// q.Search and ordered by q.SortColumn. It reads the whole pool in stored
// order, in keyset batches, and applies the rules in Go, so SQLite and
// PostgreSQL answer alike. Memory is bounded by the page, or by offset+limit
// rows when sorting (at most MaxDataPoolRowSortWindow). An unknown pool
// returns no rows and no error. Rows written while the scan runs may or may
// not be seen; callers fence the read with DataPoolRowsPageState.
func (s *SQLiteStore) QueryDataPoolRows(ctx context.Context, poolID string, q DataPoolRowQuery) (DataPoolRowQueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	if q.Limit < 0 {
		q.Limit = 0
	}
	sorting := q.SortColumn != ""
	if sorting {
		if q.Offset >= MaxDataPoolRowSortWindow {
			return DataPoolRowQueryResult{}, ErrDataPoolRowSortWindow
		}
		// A page reaching past the window is cut short at its end; compared
		// without adding, since a huge limit would overflow offset+limit.
		if q.Limit > MaxDataPoolRowSortWindow-q.Offset {
			q.Limit = MaxDataPoolRowSortWindow - q.Offset
		}
	}
	window := q.Offset + q.Limit
	needle := strings.ToLower(strings.TrimSpace(q.Search))
	searchCol := strings.TrimSpace(q.SearchColumn)
	filterCols, filterSets := buildColumnFilterSets(q.ColumnFilters)
	result := DataPoolRowQueryResult{Rows: []*SharedDataPoolRow{}}
	best := &worstFirstDataPoolRows{descending: q.Descending}

	var facetKnownCols []string
	var facetKnownSet map[string]struct{}
	var nonBlankCounts map[string]map[string]int
	var nonBlankTotal map[string]int
	var failOnlyCount map[string]int
	var truncatedCols map[string]bool
	eligibleTotal := 0
	if q.IncludeFacets {
		facetKnownSet = make(map[string]struct{}, len(q.KnownColumns)+len(filterCols))
		addFacetCol := func(raw string) {
			col := strings.TrimSpace(raw)
			if col == "" {
				return
			}
			if _, ok := facetKnownSet[col]; !ok {
				facetKnownSet[col] = struct{}{}
				facetKnownCols = append(facetKnownCols, col)
			}
		}
		for _, col := range q.KnownColumns {
			addFacetCol(col)
		}
		for _, col := range filterCols {
			addFacetCol(col)
		}
		nonBlankCounts = make(map[string]map[string]int)
		nonBlankTotal = make(map[string]int)
		failOnlyCount = make(map[string]int, len(filterCols))
		truncatedCols = make(map[string]bool)
	}
	recordFacetValue := func(col, val string) {
		if strings.TrimSpace(val) == "" {
			return
		}
		nonBlankTotal[col]++
		counts := nonBlankCounts[col]
		if counts == nil {
			counts = make(map[string]int)
			nonBlankCounts[col] = counts
		}
		if _, exists := counts[val]; exists || len(counts) < maxTrackedFacetDistinct {
			counts[val]++
		} else {
			truncatedCols[col] = true
		}
	}

	afterKey, afterID := "", ""
	for {
		if err := ctx.Err(); err != nil {
			return DataPoolRowQueryResult{}, err
		}
		batch, nextKey, err := s.dataPoolRowQueryBatchAfter(ctx, poolID, afterKey, afterID, dataPoolRowQueryBatch)
		if err != nil {
			return DataPoolRowQueryResult{}, err
		}
		for _, row := range batch {
			index := result.Scanned
			result.Scanned++
			if sorting && !result.SortColumnSeen {
				// A column is known when any row carries it, matched or not.
				_, result.SortColumnSeen = dataPoolRowLookup(row.Data, q.SortColumn)
			}
			if q.IncludeFacets {
				for key := range row.Data {
					col := strings.TrimSpace(key)
					if col != "" {
						if _, ok := facetKnownSet[col]; !ok {
							facetKnownSet[col] = struct{}{}
							facetKnownCols = append(facetKnownCols, col)
						}
					}
				}
			}
			if !DataPoolRowMatchesSearch(row.Data, needle, searchCol) {
				continue
			}
			failCount := 0
			firstFailedCol := ""
			for _, col := range filterCols {
				val := normalizeFilterValue(DataPoolRowValue(row.Data, col))
				if _, ok := filterSets[col][val]; !ok {
					failCount++
					firstFailedCol = col
					if failCount > 1 {
						break
					}
				}
			}
			if failCount == 1 {
				if q.IncludeFacets {
					failOnlyCount[firstFailedCol]++
					recordFacetValue(firstFailedCol, DataPoolRowValue(row.Data, firstFailedCol))
				}
				continue
			}
			if failCount > 1 {
				continue
			}
			if q.IncludeFacets {
				eligibleTotal++
				seenCols := make(map[string]struct{}, len(row.Data))
				for key := range row.Data {
					col := strings.TrimSpace(key)
					if col == "" {
						continue
					}
					if _, seen := seenCols[col]; seen {
						continue
					}
					seenCols[col] = struct{}{}
					recordFacetValue(col, DataPoolRowValue(row.Data, col))
				}
			}
			result.Matched++
			if !sorting {
				if result.Matched > q.Offset && len(result.Rows) < q.Limit {
					result.Rows = append(result.Rows, row)
				}
				continue
			}
			if window == 0 {
				continue
			}
			value := DataPoolRowValue(row.Data, q.SortColumn)
			candidate := sortedDataPoolRow{key: newDataPoolRowSortKey(value, index), row: row}
			if best.Len() < window {
				heap.Push(best, candidate)
				continue
			}
			if dataPoolRowSortsBefore(candidate.key, best.rows[0].key, q.Descending) {
				best.rows[0] = candidate
				heap.Fix(best, 0)
			}
		}
		if len(batch) < dataPoolRowQueryBatch {
			break
		}
		afterKey, afterID = nextKey, batch[len(batch)-1].ID
	}
	if sorting {
		ordered := best.rows
		// Ascending output order: the heap holds the window worst-first.
		sort.Slice(ordered, func(i, j int) bool {
			return dataPoolRowSortsBefore(ordered[i].key, ordered[j].key, q.Descending)
		})
		for i := q.Offset; i < len(ordered); i++ {
			result.Rows = append(result.Rows, ordered[i].row)
		}
	}
	if q.IncludeFacets {
		facets := make(map[string]DataPoolColumnFacet, len(facetKnownCols))
		for _, col := range facetKnownCols {
			eligible := eligibleTotal + failOnlyCount[col]
			blankCount := eligible - nonBlankTotal[col]
			if blankCount < 0 {
				blankCount = 0
			}
			counts := nonBlankCounts[col]
			type facetEntry struct {
				key   dataPoolRowSortKey
				count int
			}
			entries := make([]facetEntry, 0, len(counts))
			for val, count := range counts {
				entries = append(entries, facetEntry{key: newDataPoolRowSortKey(val, 0), count: count})
			}
			sort.Slice(entries, func(i, j int) bool {
				if dataPoolRowSortsBefore(entries[i].key, entries[j].key, false) {
					return true
				}
				if dataPoolRowSortsBefore(entries[j].key, entries[i].key, false) {
					return false
				}
				return entries[i].key.raw < entries[j].key.raw
			})
			values := make([]DataPoolColumnValueCount, 0, min(MaxDataPoolFacetValuesPerColumn, len(entries)+1))
			truncated := truncatedCols[col]
			for _, entry := range entries {
				if len(values) >= MaxDataPoolFacetValuesPerColumn {
					truncated = true
					break
				}
				values = append(values, DataPoolColumnValueCount{Value: entry.key.raw, Count: entry.count})
			}
			if blankCount > 0 {
				if len(values) < MaxDataPoolFacetValuesPerColumn {
					values = append(values, DataPoolColumnValueCount{Value: "", Count: blankCount})
				} else {
					truncated = true
				}
			}
			facets[col] = DataPoolColumnFacet{Values: values, Truncated: truncated}
		}
		result.Facets = facets
	}
	return result, nil
}

// dataPoolRowQueryBatchAfter reads the next batch of a row query's scan in
// stored order, with ListDataPoolRowsPageAfter's cursor. The keyset bound is a
// row-value comparison, which SQLite and PostgreSQL both seek on the
// (pool_id, created_at, id) index; the equivalent OR form makes SQLite walk the
// index from the pool's first row on every batch.
func (s *SQLiteStore) dataPoolRowQueryBatchAfter(ctx context.Context, poolID, afterKey, afterID string, limit int) ([]*SharedDataPoolRow, string, error) {
	query := `SELECT id, pool_id, data_json, COALESCE(status, ''), COALESCE(version, 1), created_at, updated_at, CAST(created_at AS TEXT)
		FROM shared_data_pool_rows WHERE pool_id = ?`
	args := []any{poolID}
	if afterKey != "" || afterID != "" {
		var cursor any = afterKey
		if s.db.dialect == storeDialectPostgres {
			parsed, err := time.Parse(time.RFC3339Nano, afterKey)
			if err != nil {
				return nil, "", fmt.Errorf("invalid data pool row cursor %q: %w", afterKey, err)
			}
			cursor = parsed
		}
		query += ` AND (created_at, id) > (?, ?)`
		args = append(args, cursor, afterID)
	}
	// The ORDER BY names the table: Postgres names the CAST output column
	// created_at too, which makes a bare created_at ambiguous there.
	query += ` ORDER BY shared_data_pool_rows.created_at ASC, shared_data_pool_rows.id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := make([]*SharedDataPoolRow, 0, limit)
	nextKey := afterKey
	for rows.Next() {
		var row SharedDataPoolRow
		var dataJSON, rawCreated string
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
