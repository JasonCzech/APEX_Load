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

// dataPoolRowQueryBatch is how many rows one database read of a row query
// returns. The scan reads the pool in keyset batches rather than one long
// statement: SQLite has a single connection, and an open result set would
// hold it (and every other store call) for the whole scan. Tests lower it.
var dataPoolRowQueryBatch = 1000

// ErrDataPoolRowSortWindow refuses a sorted query that starts at or past
// MaxDataPoolRowSortWindow; one that only reaches past it is cut short.
var ErrDataPoolRowSortWindow = errors.New("sorted data pool rows can be paged only within the sort window")

// DataPoolRowQuery filters and sorts one data pool's rows.
type DataPoolRowQuery struct {
	// Search keeps rows with a value containing it, ignoring letter case.
	// Empty keeps every row.
	Search string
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
	if lowerNeedle == "" {
		return true
	}
	for _, value := range data {
		if strings.Contains(strings.ToLower(value), lowerNeedle) {
			return true
		}
	}
	return false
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
	needle := strings.ToLower(q.Search)
	result := DataPoolRowQueryResult{Rows: []*SharedDataPoolRow{}}
	best := &worstFirstDataPoolRows{descending: q.Descending}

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
			if !dataPoolRowMatches(row.Data, needle) {
				continue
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
