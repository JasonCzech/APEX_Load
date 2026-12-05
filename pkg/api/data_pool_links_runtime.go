package api

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// LinkedDataPoolUse records a script dataset whose rows a test copied from
// the data pool it links, when the test was created. Later edits to the data
// pool do not change the test; a revision reuses these rows.
type LinkedDataPoolUse struct {
	// Dataset is the script's name for the link.
	Dataset  string `json:"dataset"`
	PoolID   string `json:"pool_id"`
	PoolName string `json:"pool_name"`
	RowCount int    `json:"row_count"`
	// Columns are the columns the copied rows carry.
	Columns []string `json:"columns"`
	// EmptyColumns are the columns the data pool lists or its rows carry that
	// no copied row has a value for. A script that reads one is refused.
	EmptyColumns []string `json:"empty_columns,omitempty"`
	// RowsRevision fingerprints every stored row of the data pool, of any
	// status, as the test read them: the value storage's
	// DataPoolRowsRevision returned for the data pool at that moment. Tests
	// created before it was recorded leave it empty.
	RowsRevision string `json:"rows_revision,omitempty"`
	// sampled is set for a replay, which reads only the first rows; frozen
	// for rows a created test already copied, which the data pool no longer
	// changes.
	sampled bool
	frozen  bool
}

func cloneLinkedDataPoolUses(uses []LinkedDataPoolUse) []LinkedDataPoolUse {
	if uses == nil {
		return nil
	}
	cloned := make([]LinkedDataPoolUse, len(uses))
	for i, use := range uses {
		cloned[i] = use
		cloned[i].Columns = append([]string(nil), use.Columns...)
		cloned[i].EmptyColumns = append([]string(nil), use.EmptyColumns...)
	}
	return cloned
}

// materializedDataPool is a data pool's active rows as CSV, with the columns
// the rows carry and the ones no row fills.
type materializedDataPool struct {
	pool         *storage.SharedDataPool
	inlineData   string
	columns      []string
	emptyColumns []string
	rowCount     int
	rowsRevision string
	// frozen marks rows a revision's source test copied.
	frozen bool
	// unsettledColumns, after a read that stopped before the last row
	// (linkedDataPoolShape), are the columns the data pool lists or a row
	// read carries that no row read has a value for: a later row may fill
	// them, so they are neither among emptyColumns nor known to be filled.
	unsettledColumns []string
}

// dataPoolRowsError says why a data pool cannot supply rows. The caller words
// it for its own subject.
type dataPoolRowsError struct {
	reason     string
	missing    bool
	unreadable bool
}

func (e *dataPoolRowsError) Error() string { return e.reason }

var (
	errDataPoolRowsMissing    = &dataPoolRowsError{reason: "is not in this project", missing: true}
	errDataPoolRowsArchived   = &dataPoolRowsError{reason: "is archived"}
	errDataPoolRowsEmpty      = &dataPoolRowsError{reason: "has no active rows"}
	errDataPoolRowsUnreadable = &dataPoolRowsError{reason: "could not be read; try again", unreadable: true}
	errDataPoolRowsNoColumns  = &dataPoolRowsError{reason: "has active rows with no columns"}
)

// emptyDataPoolColumns lists the columns, of those the data pool declares or
// its rows carry, that no row has a non-blank value for. CSV import stores a
// blank cell as "", so a key alone does not make a column filled.
func emptyDataPoolColumns(rows []*storage.SharedDataPoolRow, declared []string) []string {
	known := map[string]bool{}
	filled := map[string]bool{}
	for _, column := range declared {
		if column = strings.TrimSpace(column); column != "" {
			known[column] = true
		}
	}
	for _, row := range rows {
		for key, value := range row.Data {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			known[key] = true
			if strings.TrimSpace(value) != "" {
				filled[key] = true
			}
		}
	}
	var empty []string
	for column := range known {
		if !filled[column] {
			empty = append(empty, column)
		}
	}
	sort.Strings(empty)
	return empty
}

// dataPoolCSVSource is the dataset a run reads for a data pool's rows: the
// CSV inlineCSVFromDataPoolRows writes, under the dataset's name and row
// strategy. The delimiter is stated, because the engine would otherwise guess
// it from the content and read a value holding tabs as tab-separated.
func dataPoolCSVSource(name, strategy, inlineData string, columns []string) dsl.DataSource {
	return dsl.DataSource{
		Name:           name,
		Type:           "csv",
		InlineData:     inlineData,
		Strategy:       strategy,
		FirstRowHeader: true,
		Delimiter:      ",",
		Columns:        append([]string(nil), columns...),
	}
}

// withCommaDelimiter states the comma delimiter of data pool rows copied
// before the delimiter was recorded. inlineCSVFromDataPoolRows has always
// written commas; left unstated, the engine guesses from the content and
// reads values holding tabs as tab-separated.
func withCommaDelimiter(source dsl.DataSource) dsl.DataSource {
	if strings.TrimSpace(source.Delimiter) == "" && !source.IsControllerSupplied() && !strings.EqualFold(strings.TrimSpace(source.Type), "file") {
		source.Delimiter = ","
	}
	return source
}

// materializeDataPool reads a data pool's active rows as CSV, for a link or a
// binding.
func materializeDataPool(store dataPoolPersistence, poolID, projectID string) (materializedDataPool, error) {
	pool, rows, revision, err := readLinkedDataPoolRows(store, poolID, projectID, true)
	if err != nil {
		return materializedDataPool{pool: pool}, err
	}
	if columns, colErr := dataPoolRowColumns(rows); colErr != nil || len(columns) == 0 {
		return materializedDataPool{pool: pool}, errDataPoolRowsNoColumns
	}
	inlineData, columns, err := inlineCSVFromDataPoolRows(rows)
	if err != nil {
		slog.Warn("data pool rows could not be prepared", "pool_id", poolID, "error", err)
		return materializedDataPool{pool: pool}, errDataPoolRowsUnreadable
	}
	return materializedDataPool{pool: pool, inlineData: inlineData, columns: columns, emptyColumns: emptyDataPoolColumns(rows, pool.Columns), rowCount: len(rows), rowsRevision: revision}, nil
}

// dataPoolRunColumns is what a run reads of a data pool's columns, for an
// editor that shows a link: the same rules linkedColumnProblem applies when a
// test is created, over a bounded scan of the stored rows.
type dataPoolRunColumns struct {
	// Columns are the declared columns, then the other keys of active rows.
	Columns []string `json:"columns"`
	// RowColumns are the keys active rows carry (dataPoolRowColumns): a
	// different spelling is judged against these.
	RowColumns []string `json:"row_columns"`
	// EmptyColumns are the columns, declared or carried, no active row fills
	// (emptyDataPoolColumns).
	EmptyColumns []string `json:"empty_columns"`
	ActiveRows   int      `json:"active_rows"`
	ScannedRows  int      `json:"scanned_rows"`
	// Complete is false when the scan stopped before the last stored row, so
	// a column not seen, or seen with no value, may still be in later rows.
	Complete bool `json:"complete"`
}

// runColumnsAccumulator gathers what dataPoolRowColumns and
// emptyDataPoolColumns report, row by row, without keeping the rows.
type runColumnsAccumulator struct {
	keys   map[string]bool
	filled map[string]bool
	active int
}

func (acc *runColumnsAccumulator) add(rows []*storage.SharedDataPoolRow) {
	for _, row := range activeDataPoolRows(rows) {
		acc.active++
		for key, value := range row.Data {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			acc.keys[key] = true
			if strings.TrimSpace(value) != "" {
				acc.filled[key] = true
			}
		}
	}
}

// scanDataPoolRunColumns reads up to replayLinkedScanLimit stored rows of a
// data pool and reports its columns by the rules a run uses. It keeps only
// the column names and which of them a row fills, never the rows.
func scanDataPoolRunColumns(store dataPoolPersistence, pool *storage.SharedDataPool) (*dataPoolRunColumns, error) {
	acc := &runColumnsAccumulator{keys: map[string]bool{}, filled: map[string]bool{}}
	scanned, complete := 0, true
	if pager, paged := store.(dataPoolRowPager); paged {
		afterKey, afterID := "", ""
		for {
			if scanned >= replayLinkedScanLimit {
				// At the limit: only a further stored row makes the scan partial.
				more, _, err := pager.ListDataPoolRowsPageAfter(pool.ID, afterKey, afterID, 1)
				if err != nil {
					return nil, err
				}
				complete = len(more) == 0
				break
			}
			page, nextKey, err := pager.ListDataPoolRowsPageAfter(pool.ID, afterKey, afterID, replayLinkedPageSize)
			if err != nil {
				return nil, err
			}
			scanned += len(page)
			acc.add(page)
			if len(page) < replayLinkedPageSize {
				break
			}
			afterKey, afterID = nextKey, page[len(page)-1].ID
		}
	} else {
		all, err := store.ListDataPoolRows(pool.ID)
		if err != nil {
			return nil, err
		}
		scanned = len(all)
		acc.add(all)
	}
	// dataPoolRowColumns: the trimmed keys of active rows, sorted.
	rowColumns := make([]string, 0, len(acc.keys))
	for key := range acc.keys {
		rowColumns = append(rowColumns, key)
	}
	sort.Strings(rowColumns)
	columns := make([]string, 0, len(pool.Columns)+len(rowColumns))
	seen := map[string]bool{}
	for _, column := range append(append([]string(nil), pool.Columns...), rowColumns...) {
		if column = strings.TrimSpace(column); column != "" && !seen[column] {
			seen[column] = true
			columns = append(columns, column)
		}
	}
	// emptyDataPoolColumns: declared or carried columns no active row fills, sorted.
	empty := []string{}
	for column := range seen {
		if !acc.filled[column] {
			empty = append(empty, column)
		}
	}
	sort.Strings(empty)
	return &dataPoolRunColumns{Columns: columns, RowColumns: rowColumns, EmptyColumns: empty, ActiveRows: acc.active, ScannedRows: scanned, Complete: complete}, nil
}

// linkedDataPoolShape reads a data pool's columns, the ones no row fills,
// and its active row count, without building the CSV a run reads. It pages
// through the rows and keeps only what it learns of the columns, never the
// rows, and stops once the columns in wanted (the ones the caller's script
// reads) have each been seen with a value: see scanDataPoolColumns. What it
// says of a wanted column is exact. After an early stop its columns are
// those of the rows read: a column with no value in them is reported as
// unsettled, not as empty, and a column the data pool does not list and only
// later rows carry is missing. The scan is returned so a cache can tell
// whether it also answers another caller.
func linkedDataPoolShape(store dataPoolPersistence, poolID, projectID string, wanted []string) (materializedDataPool, *dataPoolColumnScan, error) {
	if store == nil {
		return materializedDataPool{}, nil, errDataPoolRowsUnreadable
	}
	pool, err := store.GetDataPool(poolID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("data pool could not be read", "pool_id", poolID, "error", err)
		return materializedDataPool{}, nil, errDataPoolRowsUnreadable
	}
	if pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
		return materializedDataPool{}, nil, errDataPoolRowsMissing
	}
	if pool.ArchivedAt != nil {
		return materializedDataPool{pool: pool}, nil, errDataPoolRowsArchived
	}
	scan, err := scanDataPoolColumns(store, poolID, dataPoolColumnWant{filled: wanted, declared: pool.Columns, values: true})
	if err != nil {
		slog.Warn("data pool rows could not be read", "pool_id", poolID, "error", err)
		return materializedDataPool{pool: pool}, nil, errDataPoolRowsUnreadable
	}
	if scan.activeRows == 0 {
		return materializedDataPool{pool: pool}, scan, errDataPoolRowsEmpty
	}
	columns := scan.columns()
	if len(columns) == 0 {
		return materializedDataPool{pool: pool}, scan, errDataPoolRowsNoColumns
	}
	shape := materializedDataPool{pool: pool, columns: columns, rowCount: scan.activeRows}
	if scan.complete {
		shape.emptyColumns = scan.emptyColumns(pool.Columns)
	} else {
		// Stopped early: a column with no value so far is not known to be
		// empty, only unsettled. None of them is a wanted column. A listed
		// column the rows spell in another letter case is not one either: a
		// read to the end would not list it, only the rows' spelling.
		for _, column := range scan.emptyColumns(pool.Columns) {
			if scan.keys[column] || !scan.carries(column) {
				shape.unsettledColumns = append(shape.unsettledColumns, column)
			}
		}
	}
	return shape, scan, nil
}

// dataPoolColumnSettleRows bounds how far scanDataPoolColumns reads on, once
// the columns its caller asked about are settled, to learn the rest of what
// it reports: the columns rows carry, and which have a value. It stops
// sooner only when nothing suggests a later row would add to that (see
// restSettled). A data pool of fewer rows than this is therefore read whole
// whenever something is still open. From this many rows on, a column with no
// value in the rows read stays unsettled, and a column the data pool does
// not list and no row read carried is not reported.
const dataPoolColumnSettleRows = 5_000

// dataPoolColumnWant names the columns a caller of scanDataPoolColumns needs
// an exact answer for.
type dataPoolColumnWant struct {
	// filled columns, spelled exactly as the engine reads them, are settled
	// when an active row has a value for them.
	filled []string
	// keys, in any letter case, are settled when an active row carries them.
	keys []string
	// declared are the columns the data pool lists, as far as the caller
	// knows them.
	declared []string
	// values: the caller also reports which columns have a value, not only
	// which columns the rows carry.
	values bool
}

// dataPoolColumnScan is what a scan of a data pool's active rows learned of
// its columns: what dataPoolRowColumns and emptyDataPoolColumns report of the
// rows it read, gathered page by page.
type dataPoolColumnScan struct {
	keys   map[string]bool
	filled map[string]bool
	// activeRows counts the data pool's active rows: the ones read when the
	// scan is complete; else what the store counts, never fewer than the rows
	// read, which is also the figure when the count fails.
	activeRows int
	// complete: every row was read, so a column not seen is not there.
	complete bool
}

func (scan *dataPoolColumnScan) add(rows []*storage.SharedDataPoolRow) {
	for _, row := range rows {
		if row == nil {
			continue
		}
		scan.activeRows++
		for key, value := range row.Data {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			scan.keys[key] = true
			if strings.TrimSpace(value) != "" {
				scan.filled[key] = true
			}
		}
	}
}

// columns is dataPoolRowColumns over the rows read.
func (scan *dataPoolColumnScan) columns() []string {
	columns := make([]string, 0, len(scan.keys))
	for key := range scan.keys {
		columns = append(columns, key)
	}
	sort.Strings(columns)
	return columns
}

// emptyColumns is emptyDataPoolColumns over the rows read.
func (scan *dataPoolColumnScan) emptyColumns(declared []string) []string {
	var empty []string
	seen := map[string]bool{}
	note := func(column string) {
		if column != "" && !seen[column] {
			seen[column] = true
			if !scan.filled[column] {
				empty = append(empty, column)
			}
		}
	}
	for _, column := range declared {
		note(strings.TrimSpace(column))
	}
	for key := range scan.keys {
		note(key)
	}
	sort.Strings(empty)
	return empty
}

// settles reports whether the rows read answer want exactly: reading on
// could not change what is known of a column it names.
func (scan *dataPoolColumnScan) settles(want dataPoolColumnWant) bool {
	if scan.complete {
		return true
	}
	if len(scan.keys) == 0 {
		return false
	}
	for _, column := range want.filled {
		if !scan.filled[column] {
			return false
		}
	}
	for _, column := range want.keys {
		if !scan.carries(column) {
			return false
		}
	}
	return true
}

// restSettled reports whether, beyond the columns the caller asked about,
// the rows read give no reason to read on: the data pool lists every column
// they carry (a data pool that lists none, or whose rows carry a column it
// does not list, may carry yet another further on), and, for a caller that
// reports values, every column it lists or they carry has one.
func (scan *dataPoolColumnScan) restSettled(want dataPoolColumnWant) bool {
	listed := make(map[string]bool, len(want.declared))
	for _, column := range want.declared {
		if column = strings.TrimSpace(column); column != "" {
			listed[column] = true
		}
	}
	if len(listed) == 0 {
		return false
	}
	for key := range scan.keys {
		if !listed[key] {
			return false
		}
	}
	return !want.values || len(scan.emptyColumns(want.declared)) == 0
}

func (scan *dataPoolColumnScan) carries(column string) bool {
	column = strings.TrimSpace(column)
	if scan.keys[column] {
		return true
	}
	for key := range scan.keys {
		if strings.EqualFold(key, column) {
			return true
		}
	}
	return false
}

// scanDataPoolColumns pages through a data pool's active rows and gathers its
// columns, holding one page of rows at a time. It stops before the last row
// once the rows read settle want and either nothing else is open
// (restSettled) or dataPoolColumnSettleRows rows were read; the active row
// count then comes from the store's count (or, if that fails, is the rows
// read). A store that cannot count reads every row.
func scanDataPoolColumns(store dataPoolPersistence, poolID string, want dataPoolColumnWant) (*dataPoolColumnScan, error) {
	scan := &dataPoolColumnScan{keys: map[string]bool{}, filled: map[string]bool{}}
	if active, ok := store.(activeDataPoolRowPager); ok {
		afterKey, afterID := "", ""
		scanned := 0
		for {
			page, err := active.ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID, replayLinkedPageSize)
			if err != nil {
				return nil, err
			}
			scan.add(page.Rows)
			scanned += page.Scanned
			if page.Scanned < replayLinkedPageSize {
				scan.complete = true
				return scan, nil
			}
			if scan.settles(want) && (scan.restSettled(want) || scanned >= dataPoolColumnSettleRows) {
				// The count is a second read, and no verdict rests on it: it
				// never reports fewer rows than were just read, and a count
				// that fails leaves the rows read as the figure.
				if total, err := active.CountActiveDataPoolRows(poolID); err != nil {
					slog.Warn("data pool active rows could not be counted", "pool_id", poolID, "error", err)
				} else {
					scan.activeRows = max(scan.activeRows, total)
				}
				return scan, nil
			}
			afterKey, afterID = page.NextKey, page.NextID
		}
	}
	if pager, ok := store.(dataPoolRowPager); ok {
		afterKey, afterID := "", ""
		for {
			page, nextKey, err := pager.ListDataPoolRowsPageAfter(poolID, afterKey, afterID, replayLinkedPageSize)
			if err != nil {
				return nil, err
			}
			scan.add(activeDataPoolRows(page))
			if len(page) < replayLinkedPageSize {
				scan.complete = true
				return scan, nil
			}
			afterKey, afterID = nextKey, page[len(page)-1].ID
		}
	}
	all, err := store.ListDataPoolRows(poolID)
	if err != nil {
		return nil, err
	}
	scan.add(activeDataPoolRows(all))
	scan.complete = true
	return scan, nil
}

// readLinkedDataPoolRows loads a data pool and its active rows, refusing one
// outside the project, archived, or with no active rows. withRevision also
// fingerprints every row read, as DataPoolRowsRevision does.
func readLinkedDataPoolRows(store dataPoolPersistence, poolID, projectID string, withRevision bool) (*storage.SharedDataPool, []*storage.SharedDataPoolRow, string, error) {
	if store == nil {
		return nil, nil, "", errDataPoolRowsUnreadable
	}
	pool, err := store.GetDataPool(poolID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("data pool could not be read", "pool_id", poolID, "error", err)
		return nil, nil, "", errDataPoolRowsUnreadable
	}
	if pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
		return nil, nil, "", errDataPoolRowsMissing
	}
	if pool.ArchivedAt != nil {
		return pool, nil, "", errDataPoolRowsArchived
	}
	all, err := store.ListDataPoolRows(poolID)
	if err != nil {
		slog.Warn("data pool rows could not be read", "pool_id", poolID, "error", err)
		return pool, nil, "", errDataPoolRowsUnreadable
	}
	revision := ""
	if withRevision {
		if revision, err = storage.DataPoolRowsRevisionOf(all); err != nil {
			slog.Warn("data pool rows revision could not be computed", "pool_id", poolID, "error", err)
			revision = ""
		}
	}
	rows := activeDataPoolRows(all)
	if len(rows) == 0 {
		return pool, nil, "", errDataPoolRowsEmpty
	}
	return pool, rows, revision, nil
}

// dataPoolLinkResolver turns a test's data pools into rows: the links of its
// scripts and the data pools its scenario binds. It reads each data pool once
// per test build, so a data pool bound and linked, or linked by several
// groups, supplies one snapshot of rows.
type dataPoolLinkResolver struct {
	store     dataPoolPersistence
	projectID string
	cache     map[string]materializedDataPool
	failures  map[string]error
	// seeded holds, by data pool id, the rows a revision's source test copied
	// for a link. Only links read them; a binding reads the data pool now.
	seeded map[string]materializedDataPool
	// bindingsFrozen: the build's bound datasets are the rows a revision's
	// source test copied, not rows this build read, whatever a link of the
	// same data pool reads meanwhile.
	bindingsFrozen bool
	// scriptBytes holds, by group index, the size of each compiled script
	// the build already measured for the per-group generator limit.
	scriptBytes map[int]int64
}

func newDataPoolLinkResolver(store dataPoolPersistence, projectID string) *dataPoolLinkResolver {
	return &dataPoolLinkResolver{store: store, projectID: projectID, cache: map[string]materializedDataPool{}, failures: map[string]error{}, seeded: map[string]materializedDataPool{}, scriptBytes: map[int]int64{}}
}

// seedFromRevisionSource makes a revision read the rows its source test
// copied for each linked data pool, in every group, new groups included.
func (r *dataPoolLinkResolver) seedFromRevisionSource(source *ManagedTest) {
	if r == nil || source == nil {
		return
	}
	for gi := range source.Groups {
		group := &source.Groups[gi]
		for _, use := range group.LinkedDataPools {
			if _, seeded := r.seeded[use.PoolID]; seeded {
				continue
			}
			if frozen, _, ok := frozenLinkedDataPool(group, dsl.DataSource{Name: use.Dataset, Type: dsl.DataSourceTypeDataPool, PoolID: use.PoolID}); ok {
				r.seeded[use.PoolID] = materializedDataPool{
					pool:         &storage.SharedDataPool{ID: use.PoolID, Name: use.PoolName},
					inlineData:   frozen.InlineData,
					columns:      append([]string(nil), use.Columns...),
					emptyColumns: append([]string(nil), use.EmptyColumns...),
					rowCount:     use.RowCount,
					rowsRevision: use.RowsRevision,
					frozen:       true,
				}
			}
		}
	}
}

// load reads a data pool's current rows, once per build.
func (r *dataPoolLinkResolver) load(poolID string) (materializedDataPool, error) {
	if pool, ok := r.cache[poolID]; ok {
		return pool, nil
	}
	if err, ok := r.failures[poolID]; ok {
		return materializedDataPool{}, err
	}
	pool, err := materializeDataPool(r.store, poolID, r.projectID)
	if err != nil {
		r.failures[poolID] = err
		return pool, err
	}
	r.cache[poolID] = pool
	return pool, nil
}

// loadLink is load for a link: a revision's link reads its source's rows.
func (r *dataPoolLinkResolver) loadLink(poolID string) (materializedDataPool, error) {
	if pool, ok := r.seeded[poolID]; ok {
		return pool, nil
	}
	return r.load(poolID)
}

// dataPoolLinkError words a data pool failure for the dataset that links it.
func dataPoolLinkError(link dsl.DataSource, pool *storage.SharedDataPool, err error) error {
	var rowsErr *dataPoolRowsError
	if !errors.As(err, &rowsErr) || rowsErr.unreadable {
		return fmt.Errorf("data source %q: its data pool could not be read; try again", link.Name)
	}
	if rowsErr.missing {
		return fmt.Errorf("data source %q links a data pool that %s; choose another data pool", link.Name, rowsErr.reason)
	}
	name := strings.TrimSpace(link.PoolName)
	if pool != nil && strings.TrimSpace(pool.Name) != "" {
		name = pool.Name
	}
	return fmt.Errorf("data source %q links the data pool %q, which %s", link.Name, name, rowsErr.reason)
}

// dataPoolBindingError words a data pool failure for the scenario binding
// that names it, in the same family as dataPoolLinkError.
func dataPoolBindingError(binding storage.ScenarioDataPoolBinding, pool *storage.SharedDataPool, err error) error {
	alias := strings.TrimSpace(binding.Alias)
	var rowsErr *dataPoolRowsError
	if !errors.As(err, &rowsErr) || rowsErr.unreadable {
		return fmt.Errorf("data binding %q: its data pool could not be read; try again", alias)
	}
	if rowsErr.missing {
		return fmt.Errorf("data binding %q names a data pool that %s; choose another data pool", alias, rowsErr.reason)
	}
	name := strings.TrimSpace(binding.PoolName)
	if pool != nil && strings.TrimSpace(pool.Name) != "" {
		name = pool.Name
	}
	if name == "" {
		name = strings.TrimSpace(binding.PoolID)
	}
	return fmt.Errorf("data binding %q binds the data pool %q, which %s", alias, name, rowsErr.reason)
}

func linkRowStrategy(link dsl.DataSource) string {
	if strategy := strings.TrimSpace(link.Strategy); strategy != "" {
		return strategy
	}
	return "sequential"
}

// resolveDataPoolLinks replaces every data_pool link in sources with the rows
// of the data pool it links, as inline CSV under the link's own name and row
// strategy. frozenSource, a revision's source group or the stored group a
// restart rebuilds, supplies the rows that group copied, so it runs the same
// data. Without a resolver (a structural compile) other links are left as
// they are; the engine refuses one that reaches a run.
func resolveDataPoolLinks(sources []dsl.DataSource, resolver *dataPoolLinkResolver, frozenSource *TestGroup) ([]dsl.DataSource, []LinkedDataPoolUse, error) {
	if !dataSourcesHaveLinks(sources) {
		return sources, nil, nil
	}
	resolved := make([]dsl.DataSource, len(sources))
	copy(resolved, sources)
	var uses []LinkedDataPoolUse
	for i, link := range sources {
		if !link.IsDataPoolLink() {
			continue
		}
		poolID := strings.TrimSpace(link.PoolID)
		if frozen, use, ok := frozenLinkedDataPool(frozenSource, link); ok {
			frozen.Strategy = linkRowStrategy(link)
			resolved[i] = frozen
			uses = append(uses, use)
			continue
		}
		if resolver == nil {
			continue
		}
		if poolID == "" {
			return nil, nil, fmt.Errorf("data source %q links a data pool that must be chosen again", link.Name)
		}
		pool, err := resolver.loadLink(poolID)
		if err != nil {
			return nil, nil, dataPoolLinkError(link, pool.pool, err)
		}
		resolved[i] = dataPoolCSVSource(link.Name, linkRowStrategy(link), pool.inlineData, pool.columns)
		uses = append(uses, LinkedDataPoolUse{
			Dataset:      link.Name,
			PoolID:       poolID,
			PoolName:     pool.pool.Name,
			RowCount:     pool.rowCount,
			Columns:      append([]string(nil), pool.columns...),
			EmptyColumns: append([]string(nil), pool.emptyColumns...),
			RowsRevision: pool.rowsRevision,
			frozen:       pool.frozen,
		})
	}
	return resolved, uses, nil
}

// frozenLinkedDataPool finds the rows a test group copied for a link to the
// same data pool under the same dataset name.
func frozenLinkedDataPool(group *TestGroup, link dsl.DataSource) (dsl.DataSource, LinkedDataPoolUse, bool) {
	if group == nil || group.script == nil {
		return dsl.DataSource{}, LinkedDataPoolUse{}, false
	}
	key := strings.ToLower(strings.TrimSpace(link.Name))
	for _, use := range group.LinkedDataPools {
		if strings.ToLower(strings.TrimSpace(use.Dataset)) != key || use.PoolID != strings.TrimSpace(link.PoolID) {
			continue
		}
		for _, source := range group.script.DataSources {
			if strings.ToLower(strings.TrimSpace(source.Name)) == key && !source.IsDataPoolLink() {
				frozen := withCommaDelimiter(cloneDataSources([]dsl.DataSource{source})[0])
				frozen.Name = link.Name
				copied := cloneLinkedDataPoolUses([]LinkedDataPoolUse{use})[0]
				copied.frozen = true
				return frozen, copied, true
			}
		}
	}
	return dsl.DataSource{}, LinkedDataPoolUse{}, false
}

func dataSourcesHaveLinks(sources []dsl.DataSource) bool {
	for _, source := range sources {
		if source.IsDataPoolLink() {
			return true
		}
	}
	return false
}

// linkedColumnProblem says why a linked dataset cannot serve a column the
// script reads, or "" when it can. Columns match exactly, as the engine
// reads them.
func linkedColumnProblem(use LinkedDataPoolUse, column string) string {
	for _, empty := range use.EmptyColumns {
		if empty == column {
			if use.sampled {
				return fmt.Sprintf("data source %q reads the column %q of the data pool %q, but none of the first %s rows that replay reads has a value for it", use.Dataset, column, use.PoolName, thousands(use.RowCount))
			}
			if use.frozen {
				return fmt.Sprintf("data source %q reads the column %q, but none of the rows this test copied from the data pool %q has a value for it; fill it in and create the test again (a revised copy reuses these rows)", use.Dataset, column, use.PoolName)
			}
			return fmt.Sprintf("data source %q reads the column %q of the data pool %q, but no row has a value for %q yet; fill in its values in Test data", use.Dataset, column, use.PoolName, column)
		}
	}
	for _, have := range use.Columns {
		if have == column {
			return ""
		}
	}
	for _, have := range use.Columns {
		if strings.EqualFold(have, column) {
			return fmt.Sprintf("data source %q reads the column %q, but the data pool %q spells it %q", use.Dataset, column, use.PoolName, have)
		}
	}
	if use.frozen {
		return fmt.Sprintf("data source %q reads the column %q, which the rows this test copied from the data pool %q do not have", use.Dataset, column, use.PoolName)
	}
	if use.sampled {
		return fmt.Sprintf("data source %q reads the column %q, which none of the first %s rows of the data pool %q that replay reads has", use.Dataset, column, thousands(use.RowCount), use.PoolName)
	}
	return fmt.Sprintf("data source %q reads the column %q, which the data pool %q does not have", use.Dataset, column, use.PoolName)
}

// markFrozen marks uses as rows a created test already copied.
func markFrozen(uses []LinkedDataPoolUse) []LinkedDataPoolUse {
	marked := cloneLinkedDataPoolUses(uses)
	for i := range marked {
		marked[i].frozen = true
	}
	return marked
}

// validateLinkedDataPoolColumns refuses a script that reads a column its
// linked data pool's rows cannot serve: one they lack, or one no row fills.
func validateLinkedDataPoolColumns(script *dsl.Script, uses []LinkedDataPoolUse) error {
	if script == nil || len(uses) == 0 {
		return nil
	}
	byDataset := make(map[string]LinkedDataPoolUse, len(uses))
	for _, use := range uses {
		byDataset[strings.ToLower(strings.TrimSpace(use.Dataset))] = use
	}
	for _, ref := range dsl.ScriptDataReferences(script) {
		use, ok := byDataset[strings.ToLower(strings.TrimSpace(ref.Alias))]
		if !ok {
			continue
		}
		// Every exact spelling: the engine looks each one up as written.
		columns := append([]string(nil), ref.ColumnSpellings...)
		sort.Strings(columns)
		for _, column := range columns {
			if problem := linkedColumnProblem(use, column); problem != "" {
				return errors.New(problem)
			}
		}
	}
	return nil
}

// boundDataPoolValues is what a binding's data pool holds, for the check that
// a column the script reads has a value in some active row.
type boundDataPoolValues struct {
	poolName     string
	columns      []string
	emptyColumns []string
	// frozen: judged on rows a test already copied (a revision's snapshot, a
	// created test's dataset), which filling in the data pool does not change.
	frozen bool
}

// emptyColumnServing reports whether column, read exactly as the engine
// reads it, is a column of the data pool that no row has a value for. A
// spelling the data pool does not have is a missing column, judged (as a
// warning) where it always was.
func (v boundDataPoolValues) emptyColumnServing(column string) (string, bool) {
	for _, empty := range v.emptyColumns {
		if empty == column {
			return empty, true
		}
	}
	return "", false
}

// boundDataPoolEmptyColumnProblem words a column a binding's data pool has no
// value for, in the family linkedColumnProblem uses for links.
func boundDataPoolEmptyColumnProblem(alias, poolName, column string) string {
	return fmt.Sprintf("data binding %q reads the column %q of the data pool %q, but no row has a value for %q yet; fill in its values in Test data", alias, column, poolName, column)
}

// frozenBoundDataPoolEmptyColumnProblem is boundDataPoolEmptyColumnProblem for
// rows a test already copied: the remedy is a new test, as for a link's
// copied rows, because filling in the data pool does not change them.
func frozenBoundDataPoolEmptyColumnProblem(alias, poolName, column string) string {
	return fmt.Sprintf("data binding %q reads the column %q, but none of the rows this test copied from the data pool %q has a value for it; fill it in and create the test again (a revised copy reuses these rows)", alias, column, poolName)
}

// emptyColumnsOfCSVSource reads a materialized dataset's header and rows and
// lists the columns no row has a non-blank value for, as the engine reads it.
// It answers for the columns in wanted only, and stops reading once each of
// them that the header has is seen with a value, so a caller that asks about
// the few columns a script reads does not parse a large dataset to its end.
func emptyColumnsOfCSVSource(source dsl.DataSource, wanted []string) ([]string, []string, bool) {
	if strings.TrimSpace(source.InlineData) == "" || !source.FirstRowHeader {
		return nil, nil, false
	}
	reader := csv.NewReader(strings.NewReader(source.InlineData))
	reader.Comma = dsl.ResolveDataSourceDelimiter(source, source.InlineData)
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = !unicode.IsSpace(reader.Comma)
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true
	header, err := reader.Read()
	if err != nil {
		return nil, nil, false
	}
	columns := make([]string, len(header))
	filled := make([]bool, len(header))
	// pending are the positions of wanted columns not yet seen with a value.
	// A name the header repeats is judged on every copy (the engine's row and
	// column views do not agree on which copy they read); the CSV a data pool
	// becomes never repeats one.
	var pending []int
	for i, column := range header {
		columns[i] = strings.TrimSpace(column)
		if slices.Contains(wanted, columns[i]) {
			pending = append(pending, i)
		}
	}
	for len(pending) > 0 {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, nil, false
		}
		remaining := pending[:0]
		for _, i := range pending {
			if i < len(record) && strings.TrimSpace(record[i]) != "" {
				filled[i] = true
				continue
			}
			remaining = append(remaining, i)
		}
		pending = remaining
	}
	var empty []string
	for _, i := range pending {
		if columns[i] != "" && !filled[i] {
			empty = append(empty, columns[i])
		}
	}
	return columns, empty, true
}

// validateBoundDataPoolValues refuses a script that reads, through a scenario
// binding, a column of the bound data pool that no active row has a value
// for: the rule a link follows. It checks the columns parameters read and
// the {{data.<alias>.<column>}} reads. A column the data pool lacks entirely
// is judged elsewhere, as it always was. pools holds the data pools this
// build read; a binding whose rows came from elsewhere (a revision's
// snapshot, a created test's own dataset) is judged from those rows, and the
// error says they are a copy that only a new test replaces. Only the bound
// datasets the script reads are looked at, and only as far as the columns it
// reads need.
func validateBoundDataPoolValues(script *dsl.Script, bindings []storage.ScenarioDataPoolBinding, shared []dsl.DataSource, pools *dataPoolLinkResolver) error {
	if script == nil || len(bindings) == 0 {
		return nil
	}
	refs := dsl.ScriptDataReferences(script)
	readByLower := make(map[string][]string, len(refs))
	for _, ref := range refs {
		if len(ref.ColumnSpellings) == 0 {
			continue
		}
		// Every exact spelling: the engine looks each one up as written.
		columns := append([]string(nil), ref.ColumnSpellings...)
		sort.Strings(columns)
		readByLower[strings.ToLower(strings.TrimSpace(ref.Alias))] = columns
	}
	if len(readByLower) == 0 {
		return nil
	}
	sharedByLower := make(map[string]dsl.DataSource, len(shared))
	for _, source := range shared {
		if name := strings.ToLower(strings.TrimSpace(source.Name)); name != "" {
			if _, exists := sharedByLower[name]; !exists {
				sharedByLower[name] = source
			}
		}
	}
	values := make(map[string]boundDataPoolValues, len(bindings))
	aliases := make(map[string]string, len(bindings))
	for _, binding := range bindings {
		alias := strings.TrimSpace(binding.Alias)
		lower := strings.ToLower(alias)
		if alias == "" || isLiveDataBinding(binding) || binding.AccessMode == "live" {
			continue
		}
		if _, seen := values[lower]; seen {
			continue
		}
		read, reads := readByLower[lower]
		if !reads {
			continue
		}
		poolID := strings.TrimSpace(binding.PoolID)
		source, bound := sharedByLower[lower]
		if !bound {
			continue
		}
		// Judged on the rows the run reads: what this build read from the
		// data pool when the binding's dataset is exactly those rows (which
		// also knows the columns the data pool lists but no row carries), else
		// the dataset itself (rows a test already copied).
		if pools != nil && !pools.bindingsFrozen {
			if pool, ok := pools.cache[poolID]; ok && pool.inlineData == source.InlineData {
				values[lower] = boundDataPoolValues{poolName: pool.pool.Name, columns: pool.columns, emptyColumns: pool.emptyColumns}
				aliases[lower] = alias
				continue
			}
		}
		if columns, empty, parsed := emptyColumnsOfCSVSource(source, read); parsed {
			name := strings.TrimSpace(binding.PoolName)
			if name == "" {
				name = poolID
			}
			values[lower] = boundDataPoolValues{poolName: name, columns: columns, emptyColumns: empty, frozen: true}
			aliases[lower] = alias
		}
	}
	// In alias order, so the first problem reported is the same one every
	// time.
	for _, ref := range refs {
		lower := strings.ToLower(strings.TrimSpace(ref.Alias))
		value, ok := values[lower]
		if !ok {
			continue
		}
		for _, column := range readByLower[lower] {
			if _, empty := value.emptyColumnServing(column); empty {
				if value.frozen {
					return errors.New(frozenBoundDataPoolEmptyColumnProblem(aliases[lower], value.poolName, column))
				}
				return errors.New(boundDataPoolEmptyColumnProblem(aliases[lower], value.poolName, column))
			}
		}
	}
	return nil
}

// checkDataSourceBudget refuses, when a test is created, data a run could not
// load: the engine's limits on datasets, bytes, rows, columns and values. It
// counts every dataset it can measure, inline ones and those copied from data
// pools; datasets read from a path or a storage reference are measured only
// when the run loads them.
func checkDataSourceBudget(sources []dsl.DataSource, uses []LinkedDataPoolUse) error {
	limits := engine.DataLimits()
	if len(sources) > limits.Sources {
		return fmt.Errorf("the script's datasets and linked data pools number more than %d, the most a run can read", limits.Sources)
	}
	linked := make(map[string]LinkedDataPoolUse, len(uses))
	for _, use := range uses {
		linked[strings.ToLower(strings.TrimSpace(use.Dataset))] = use
	}
	var linkedBytes, linkedCells int64
	for _, use := range uses {
		// The engine counts the header as a record.
		if use.RowCount+1 > limits.Records {
			return fmt.Errorf("data source %q: the data pool %q has more than %s rows, the most a run reads from one dataset", use.Dataset, use.PoolName, thousands(limits.Records))
		}
		if len(use.Columns) > limits.Columns {
			return fmt.Errorf("data source %q: the data pool %q has more than %d columns, the most a run reads from one dataset", use.Dataset, use.PoolName, limits.Columns)
		}
		useCells := int64(use.RowCount+1) * int64(len(use.Columns))
		if useCells > limits.SourceCells {
			return fmt.Errorf("data source %q: the data pool %q holds more than %d values, the most a run reads from one dataset", use.Dataset, use.PoolName, limits.SourceCells)
		}
		linkedCells += useCells
	}
	// Every inline dataset (a bound data pool's rows included) is held to the
	// engine's per-dataset limits and counted toward the aggregate ones.
	// Bounds first, so the common case parses nothing under the runner lock:
	// a dataset holds at most its byte length (a base64 file decodes smaller);
	// a CSV holds at most one value per byte plus one, one record per line
	// plus one, and, unquoted, one column per byte of its longest line plus
	// one. JSON lines can hold more values than bytes, so they are always
	// measured, as is any dataset a bound cannot clear; a dataset the engine
	// cannot load is refused with the engine's reason.
	type measuredSource struct {
		bytes, cells int64
		exact        bool
	}
	measure := func(source dsl.DataSource) (measuredSource, error) {
		sourceBytes, sourceCells, measured, err := engine.MeasureInlineDataSource(source)
		if err != nil {
			return measuredSource{}, fmt.Errorf("data source %q: %v", source.Name, err)
		}
		if !measured {
			return measuredSource{}, nil
		}
		return measuredSource{bytes: sourceBytes, cells: sourceCells, exact: true}, nil
	}
	var inline []dsl.DataSource
	var sizes []measuredSource
	upperBytes, upperCells := linkedBytes, linkedCells
	for _, source := range sources {
		if source.IsControllerSupplied() {
			continue
		}
		if use, ok := linked[strings.ToLower(strings.TrimSpace(source.Name))]; ok {
			if int64(len(source.InlineData)) > limits.SourceBytes {
				return fmt.Errorf("data source %q: the rows of the data pool %q hold more than %d MiB, the most a run reads from one dataset", use.Dataset, use.PoolName, limits.SourceBytes>>20)
			}
			linkedBytes += int64(len(source.InlineData))
			upperBytes += int64(len(source.InlineData))
			continue
		}
		if strings.TrimSpace(source.InlineData) == "" || strings.TrimSpace(source.StagedAsset) != "" {
			continue
		}
		length := int64(len(source.InlineData))
		size := measuredSource{bytes: length}
		file := strings.EqualFold(strings.TrimSpace(source.Type), "file")
		needExact := strings.EqualFold(strings.TrimSpace(source.Type), "jsonl") || length > limits.SourceBytes
		if !file && !needExact {
			size.cells = length + 1
			needExact = !inlineCSVWithinSourceLimits(source.InlineData, limits)
		}
		if needExact {
			exact, err := measure(source)
			if err != nil {
				return err
			}
			size = exact
		}
		inline = append(inline, source)
		sizes = append(sizes, size)
		upperBytes += size.bytes
		upperCells += size.cells
	}
	if upperBytes <= limits.InputBytes && upperCells <= limits.Cells {
		return nil
	}
	totalBytes, totalCells := linkedBytes, linkedCells
	for i, source := range inline {
		if !sizes[i].exact {
			exact, err := measure(source)
			if err != nil {
				return err
			}
			sizes[i] = exact
		}
		totalBytes += sizes[i].bytes
		totalCells += sizes[i].cells
	}
	if totalBytes > limits.InputBytes {
		return fmt.Errorf("the script's datasets and linked data pools hold more than %d MiB, the most a run can read", limits.InputBytes>>20)
	}
	if totalCells > limits.Cells {
		return fmt.Errorf("the script's datasets and linked data pools hold more than %d values, the most a run can read", limits.Cells)
	}
	return nil
}

// inlineCSVWithinSourceLimits reports whether inline delimited data is sure,
// from its bytes alone, to stay within the engine's per-dataset limits on
// records, columns and values.
func inlineCSVWithinSourceLimits(data string, limits engine.DataProviderLimits) bool {
	length := int64(len(data))
	if length+1 > limits.SourceCells {
		return false
	}
	lines, longest, current := 1, 0, 0
	quoted := false
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '\n':
			lines++
			current = 0
			continue
		case '"':
			quoted = true
		}
		current++
		if current > longest {
			longest = current
		}
	}
	if lines > limits.Records {
		return false
	}
	columns := int64(longest) + 1
	if quoted {
		// A quoted value may span lines, so a record may be longer than
		// any line.
		columns = length + 1
	}
	return columns <= int64(limits.Columns)
}

// checkGeneratorScriptBudget refuses a compiled script larger, as dispatched,
// than a load generator accepts: the limit APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES
// sets on this controller, which must match the generators' (64 MiB when
// unset). Data pool rows copied into the script, linked or bound, can push it
// past the limit, so only scripts that carry them are checked; others are
// dispatched as before.
func checkGeneratorScriptBudget(script *dsl.Script) error {
	_, err := measureGeneratorScriptBudget(script)
	return err
}

// measureGeneratorScriptBudget is checkGeneratorScriptBudget that also
// reports the script's size as dispatched, so a caller that goes on to total
// several scripts does not encode this one again.
func measureGeneratorScriptBudget(script *dsl.Script) (int64, error) {
	if script == nil {
		return 0, nil
	}
	encoded, err := json.Marshal(script)
	if err != nil {
		return 0, fmt.Errorf("the compiled script could not be measured: %w", err)
	}
	size := int64(len(encoded))
	limit := generatorrpc.GeneratorScriptMaxBytes()
	if size > limit {
		return size, fmt.Errorf("the compiled script, with its datasets and data pool rows, is %.1f MiB, more than the %.1f MiB a load generator accepts (APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES); read fewer rows or columns, or split the data", float64(size)/(1<<20), float64(limit)/(1<<20))
	}
	return size, nil
}

// generatorScriptLoad is one group's compiled script as a load generator
// caches it, with where the group may run.
type generatorScriptLoad struct {
	group    string
	scriptID string
	// script is the compiled copy, read only to tell copies of one script
	// id apart.
	script *dsl.Script
	bytes  int64
	// targets are the load generators the group is pinned to; none means it
	// may run on any.
	targets []string
	// carriesRows: the script holds data pool rows, linked or bound.
	carriesRows bool
}

// newGeneratorScriptLoad measures a group's compiled script as dispatched,
// unless its size is already known (measured is not negative).
func newGeneratorScriptLoad(group TestGroup, script *dsl.Script, measured int64, inherited *GeneratorAssignmentSettings, carriesRows bool) (generatorScriptLoad, error) {
	if measured < 0 {
		encoded, err := json.Marshal(script)
		if err != nil {
			return generatorScriptLoad{}, fmt.Errorf("the compiled script of group %q could not be measured: %w", group.Name, err)
		}
		measured = int64(len(encoded))
	}
	return generatorScriptLoad{
		group:       group.Name,
		scriptID:    strings.TrimSpace(group.ScriptID),
		script:      script,
		bytes:       measured,
		targets:     generatorScriptTargets(group, inherited),
		carriesRows: carriesRows,
	}, nil
}

// generatorScriptTargets lists the load generators placement confines a group
// to: the hosts it, or the test it inherits from, selects (a Java host group
// is confined the same way). It returns none for a group that may run on any
// generator, and for a source-affine test, whose groups all share one
// generator whatever hosts a group names.
func generatorScriptTargets(group TestGroup, inherited *GeneratorAssignmentSettings) []string {
	if inherited != nil && strings.TrimSpace(inherited.SourceAffinity) != "" {
		return nil
	}
	effective := inherited
	if !groupInheritsAssignment(group) {
		effective = group.Assignment
	}
	if effective == nil || effective.Mode != generatorAssignmentModeSpecificHosts {
		return nil
	}
	return orderedUniqueTargets(effective.SelectedTargets)
}

// checkGeneratorScriptTotalBudget refuses a test whose groups' compiled
// scripts are together larger than one load generator holds. A generator
// applies APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES to the total of the
// scripts its assignments pin, and one generator can run several groups of a
// test, so two groups that each fit can still be refused at run start. It
// caches each distinct compiled copy of a script once (see
// distributedStagedScriptID), so groups that run identical copies count
// once, and groups whose copies differ (per-group parameter overrides or
// runtime settings) count each copy. Groups pinned to specific load
// generators count only against the generators they name; any other group may
// land on any of them. As with one script, only a total that data pool rows
// (linked or bound) enlarge is refused. Scripts that other tests pin on the
// same generator are not known here and are not counted.
func checkGeneratorScriptTotalBudget(loads []generatorScriptLoad) error {
	if len(loads) < 2 {
		return nil
	}
	// The generators that could hold the most: each one a group names, and,
	// when a group is free to run anywhere, one that no group names.
	const anyGenerator = ""
	candidates := []string{}
	seen := map[string]bool{}
	for _, load := range loads {
		targets := load.targets
		if len(targets) == 0 {
			targets = []string{anyGenerator}
		}
		for _, target := range targets {
			if !seen[target] {
				seen[target] = true
				candidates = append(candidates, target)
			}
		}
	}
	sort.Strings(candidates)
	copyKeys, err := generatorScriptCopyKeys(loads)
	if err != nil {
		return err
	}
	limit := generatorrpc.GeneratorScriptMaxBytes()
	var worstTotal int64
	var worstGroups []string
	for _, candidate := range candidates {
		sizes := map[string]int64{}
		var groups []string
		carriesRows := false
		for index, load := range loads {
			if len(load.targets) > 0 && !slices.Contains(load.targets, candidate) {
				continue
			}
			key := copyKeys[index]
			if size, counted := sizes[key]; !counted || load.bytes > size {
				sizes[key] = load.bytes
			}
			groups = append(groups, load.group)
			carriesRows = carriesRows || load.carriesRows
		}
		if len(sizes) < 2 || !carriesRows {
			// One script is the per-group check's; a total without data pool
			// rows is dispatched as before.
			continue
		}
		var total int64
		for _, size := range sizes {
			total += size
		}
		if total > worstTotal {
			worstTotal, worstGroups = total, groups
		}
	}
	if worstTotal <= limit {
		return nil
	}
	return fmt.Errorf("the compiled scripts of groups %s, with their datasets and data pool rows, total %.1f MiB, more than the %.1f MiB a load generator accepts (APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES), and one load generator may run them all; read fewer rows or columns, split the data, or assign the groups to different load generators", quotedNameList(worstGroups), float64(worstTotal)/(1<<20), float64(limit)/(1<<20))
}

// generatorScriptCopyKeys names, for each load, the generator cache entry its
// compiled script takes: its script id, and, when several loads share the id,
// the copy's content too, so identical copies share an entry and different
// ones do not. Only scripts whose id is shared are encoded again.
func generatorScriptCopyKeys(loads []generatorScriptLoad) ([]string, error) {
	shared := map[string]int{}
	for _, load := range loads {
		if load.scriptID != "" {
			shared[load.scriptID]++
		}
	}
	keys := make([]string, len(loads))
	for index, load := range loads {
		switch {
		case load.scriptID == "":
			// No script id to share a cache entry under.
			keys[index] = fmt.Sprintf("\x00group-%d", index)
		case shared[load.scriptID] < 2 || load.script == nil:
			keys[index] = load.scriptID
		default:
			encoded, err := json.Marshal(load.script)
			if err != nil {
				return nil, fmt.Errorf("the compiled script of group %q could not be measured: %w", load.group, err)
			}
			sum := sha256.Sum256(encoded)
			keys[index] = load.scriptID + "\x00" + hex.EncodeToString(sum[:])
		}
	}
	return keys, nil
}

// quotedNameList joins names as "a", "b" and "c", naming at most five.
func quotedNameList(names []string) string {
	const most = 5
	quoted := make([]string, 0, most+1)
	for index, name := range names {
		if index == most {
			quoted = append(quoted, fmt.Sprintf("%d more", len(names)-most))
			break
		}
		quoted = append(quoted, fmt.Sprintf("%q", name))
	}
	if len(quoted) < 2 {
		return strings.Join(quoted, "")
	}
	return strings.Join(quoted[:len(quoted)-1], ", ") + " and " + quoted[len(quoted)-1]
}

// dataPoolShapeCache reads each data pool once per effective-inputs request:
// the shape a link sees and the columns a binding's active rows carry. A
// read may stop before the last row (scanDataPoolColumns), so the cache
// reads a data pool again only for a caller the first read does not settle.
type dataPoolShapeCache struct {
	store  dataPoolPersistence
	shapes map[string]*dataPoolShapeEntry
	exact  map[string]*dataPoolExactColumns
}

type dataPoolShapeEntry struct {
	pool   materializedDataPool
	err    error
	scan   *dataPoolColumnScan
	wanted []string
}

type dataPoolExactColumns struct {
	columns []string
	known   bool
	scan    *dataPoolColumnScan
	wanted  []string
}

func newDataPoolShapeCache(store dataPoolPersistence) *dataPoolShapeCache {
	return &dataPoolShapeCache{store: store, shapes: map[string]*dataPoolShapeEntry{}, exact: map[string]*dataPoolExactColumns{}}
}

// shape is linkedDataPoolShape, read once per data pool unless a later
// caller asks about a column the earlier read did not settle.
func (c *dataPoolShapeCache) shape(poolID, projectID string, wanted []string) (materializedDataPool, error) {
	key := normalizeProjectID(projectID) + "\x00" + poolID
	entry, ok := c.shapes[key]
	if ok && (entry.scan == nil || entry.scan.settles(dataPoolColumnWant{filled: wanted})) {
		// No scan: the data pool itself was refused, whatever the columns.
		return entry.pool, entry.err
	}
	if ok {
		wanted = append(append([]string(nil), entry.wanted...), wanted...)
	}
	pool, scan, err := linkedDataPoolShape(c.store, poolID, projectID, wanted)
	c.shapes[key] = &dataPoolShapeEntry{pool: pool, err: err, scan: scan, wanted: append([]string(nil), wanted...)}
	return pool, err
}

// exactColumns is exactDataPoolColumns, read once per data pool unless a
// later caller asks about a column the earlier read did not settle. listed
// are the columns the caller already knows the data pool to list; they
// decide how far a read goes, so a later caller that reuses an earlier read
// gets that read's reach, not one for its own list. complete is false when
// the read stopped before the last row: the columns then answer for wanted,
// and a column only later rows carry is missing.
func (c *dataPoolShapeCache) exactColumns(poolID string, wanted, listed []string) (columns []string, known, complete bool) {
	key := strings.TrimSpace(poolID)
	entry, ok := c.exact[key]
	if !ok || (entry.scan != nil && !entry.scan.settles(dataPoolColumnWant{keys: wanted})) {
		if ok {
			wanted = append(append([]string(nil), entry.wanted...), wanted...)
		}
		entry = &dataPoolExactColumns{wanted: append([]string(nil), wanted...)}
		entry.columns, entry.known, entry.scan = exactDataPoolColumns(c.store, key, wanted, listed)
		c.exact[key] = entry
	}
	return append([]string(nil), entry.columns...), entry.known, entry.scan == nil || entry.scan.complete
}

// dataPoolLinkMode tells effective inputs how to treat links: skipped (a
// binding check, which judges only bindings) or, for a created test, as the
// rows it copied. shapes memoizes data pool reads for one request, and
// checkBindingValues judges a bound data pool's empty columns as a run would.
type dataPoolLinkMode struct {
	skip               bool
	frozen             []LinkedDataPoolUse
	shapes             *dataPoolShapeCache
	checkBindingValues bool
}

func (m dataPoolLinkMode) frozenFor(dataset string) *LinkedDataPoolUse {
	key := strings.ToLower(strings.TrimSpace(dataset))
	for i := range m.frozen {
		if strings.ToLower(strings.TrimSpace(m.frozen[i].Dataset)) == key {
			use := markFrozen([]LinkedDataPoolUse{m.frozen[i]})[0]
			return &use
		}
	}
	return nil
}

// evaluateDataPoolLinkNeed describes, for effective inputs, the data pool a
// script dataset links: its name and the filled columns of its active rows
// (with those a partial read of a large data pool could not settle), or of
// the rows a created test copied. It returns error issues a run would
// also refuse: a link to choose again, a data pool that is gone or in another
// project (one code, so an issue never tells which), archived, with no active
// rows, unreadable, or a column the script reads that the rows cannot serve.
func evaluateDataPoolLinkNeed(shapes *dataPoolShapeCache, projectID, groupName string, link dsl.DataSource, readColumns []string, need *EffectiveDataNeed, frozen *LinkedDataPoolUse) ([]string, []EffectiveInputsIssue) {
	issue := func(code, message string) EffectiveInputsIssue {
		return EffectiveInputsIssue{Severity: effectiveInputsSeverityError, Code: code, Group: groupName, Alias: link.Name, Layer: "script", Message: message}
	}
	var use LinkedDataPoolUse
	var unsettled []string
	if frozen != nil {
		use = *frozen
		need.PoolID = use.PoolID
	} else {
		poolID := strings.TrimSpace(link.PoolID)
		if poolID == "" {
			return nil, []EffectiveInputsIssue{issue(effectiveInputsIssueLinkUnresolved, fmt.Sprintf("data source %q links a data pool that must be chosen again", link.Name))}
		}
		if shapes == nil {
			shapes = newDataPoolShapeCache(nil)
		}
		pool, err := shapes.shape(poolID, projectID, readColumns)
		if pool.pool != nil && strings.TrimSpace(pool.pool.Name) != "" {
			need.PoolName = pool.pool.Name
		}
		if err != nil {
			code := effectiveInputsIssueLinkMissing
			switch {
			case errors.Is(err, errDataPoolRowsUnreadable):
				code = effectiveInputsIssueLinkUnreadable
			case errors.Is(err, errDataPoolRowsArchived):
				code = effectiveInputsIssueLinkArchived
			case errors.Is(err, errDataPoolRowsEmpty), errors.Is(err, errDataPoolRowsNoColumns):
				code = effectiveInputsIssueLinkEmpty
			}
			return nil, []EffectiveInputsIssue{issue(code, dataPoolLinkError(link, pool.pool, err).Error())}
		}
		use = LinkedDataPoolUse{Dataset: link.Name, PoolID: poolID, PoolName: pool.pool.Name, RowCount: pool.rowCount, Columns: pool.columns, EmptyColumns: pool.emptyColumns}
		unsettled = pool.unsettledColumns
	}
	need.PoolName = use.PoolName
	empty := map[string]bool{}
	for _, column := range use.EmptyColumns {
		empty[column] = true
	}
	available := make([]string, 0, len(use.Columns)+len(unsettled))
	offered := map[string]bool{}
	for _, column := range use.Columns {
		if !empty[column] {
			available = append(available, column)
			offered[column] = true
		}
	}
	// A column a partial read could not settle stays on offer: a later row
	// may fill it, and a script that comes to read it is judged exactly.
	for _, column := range unsettled {
		if !offered[column] {
			available = append(available, column)
			offered[column] = true
		}
	}
	if len(unsettled) > 0 {
		sort.Strings(available)
	}
	var issues []EffectiveInputsIssue
	for _, column := range readColumns {
		if problem := linkedColumnProblem(use, column); problem != "" {
			issues = append(issues, issue(effectiveInputsIssueLinkMissCol, problem))
		}
	}
	return available, issues
}

// Replay and debug read at most this much of a script's linked data pools: a
// replay is one virtual user, and up to 100 replay sessions per project can be
// in flight on the controller. Each link gets an equal share of the bytes.
const (
	replayLinkedRowLimit   = 10_000
	replayLinkedByteBudget = 8 << 20
	replayLinkedPageSize   = 500
	// replayLinkedScanLimit bounds the rows replay reads to find active ones,
	// so a data pool of mostly inactive rows is not paged end to end. It
	// counts every row on a store that cannot skip inactive rows itself, and
	// only the rows whose status the database cannot judge (with the active
	// ones) on a store that can.
	replayLinkedScanLimit = 50_000
)

// dataPoolRowPager pages a data pool's rows in stored order.
type dataPoolRowPager interface {
	ListDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) ([]*storage.SharedDataPoolRow, string, error)
}

// activeDataPoolRowPager pages a data pool's active rows, letting the
// database skip plainly inactive ones, and counts them without reading them.
type activeDataPoolRowPager interface {
	ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) (storage.ActiveDataPoolRowsPage, error)
	CountActiveDataPoolRows(poolID string) (int, error)
}

// replayRowBytes approximates a row's size in the CSV a replay reads.
func replayRowBytes(row *storage.SharedDataPoolRow) int {
	size := 1
	for _, value := range row.Data {
		size += len(value) + 1
	}
	return size
}

// replayDataPoolSample reads up to limit active rows and budget bytes of a
// data pool in stored order. truncated is true when rows were left out.
func replayDataPoolSample(store dataPoolPersistence, poolID string, limit, budget int) (rows []*storage.SharedDataPoolRow, used int, truncated bool, err error) {
	rows, used, truncated, _, err = replayDataPoolSampleWithScan(store, poolID, limit, budget)
	return rows, used, truncated, err
}

// replayDataPoolSampleWithScan is replayDataPoolSample that also says when it
// stopped at replayLinkedScanLimit rows read with an active row beyond them.
func replayDataPoolSampleWithScan(store dataPoolPersistence, poolID string, limit, budget int) (rows []*storage.SharedDataPoolRow, used int, truncated, scanCapped bool, err error) {
	take := func(row *storage.SharedDataPoolRow) bool {
		size := replayRowBytes(row)
		if len(rows) >= limit || used+size > budget {
			truncated = true
			return false
		}
		rows = append(rows, row)
		used += size
		return true
	}
	if active, ok := store.(activeDataPoolRowPager); ok {
		// The database skips plainly inactive rows; rows whose status it
		// cannot judge are read and judged here, within the same scan limit.
		afterKey, afterID := "", ""
		scanned := 0
		for {
			if scanned >= replayLinkedScanLimit {
				// Stopped at the scan limit: only an active row past it
				// makes this a cap. The count judges every row by the rule
				// runs use, without reading them.
				total, countErr := active.CountActiveDataPoolRows(poolID)
				if countErr != nil {
					return nil, 0, false, false, countErr
				}
				if total <= len(rows) {
					return rows, used, truncated, false, nil
				}
				return rows, used, true, true, nil
			}
			page, pageErr := active.ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID, replayLinkedPageSize)
			if pageErr != nil {
				return nil, 0, false, false, pageErr
			}
			scanned += page.Scanned
			for _, row := range page.Rows {
				if !take(row) {
					return rows, used, true, false, nil
				}
			}
			if page.Scanned < replayLinkedPageSize {
				return rows, used, truncated, false, nil
			}
			afterKey, afterID = page.NextKey, page.NextID
		}
	}
	pager, paged := store.(dataPoolRowPager)
	if !paged {
		all, listErr := store.ListDataPoolRows(poolID)
		if listErr != nil {
			return nil, 0, false, false, listErr
		}
		for _, row := range activeDataPoolRows(all) {
			if !take(row) {
				break
			}
		}
		return rows, used, truncated, false, nil
	}
	afterKey, afterID := "", ""
	scanned := 0
	for {
		if scanned >= replayLinkedScanLimit {
			// Stopped at the scan limit: only an active row past it makes
			// this a cap. Look one page further for one; a full page with
			// none leaves it unknown, which is reported as a cap.
			probe, _, probeErr := pager.ListDataPoolRowsPageAfter(poolID, afterKey, afterID, replayLinkedPageSize)
			if probeErr != nil {
				return nil, 0, false, false, probeErr
			}
			if len(activeDataPoolRows(probe)) == 0 && len(probe) < replayLinkedPageSize {
				return rows, used, truncated, false, nil
			}
			return rows, used, true, true, nil
		}
		page, nextKey, pageErr := pager.ListDataPoolRowsPageAfter(poolID, afterKey, afterID, replayLinkedPageSize)
		if pageErr != nil {
			return nil, 0, false, false, pageErr
		}
		scanned += len(page)
		for _, row := range activeDataPoolRows(page) {
			if !take(row) {
				return rows, used, true, false, nil
			}
		}
		if len(page) < replayLinkedPageSize {
			return rows, used, truncated, false, nil
		}
		afterKey, afterID = nextKey, page[len(page)-1].ID
	}
}

// replayActiveRowTotal counts a data pool's active rows without reading
// them, for the "first N of M rows" a sampled replay reports.
func replayActiveRowTotal(store dataPoolPersistence, poolID string) (int, bool) {
	counter, ok := store.(activeDataPoolRowPager)
	if !ok {
		return 0, false
	}
	total, err := counter.CountActiveDataPoolRows(poolID)
	if err != nil {
		slog.Warn("linked data pool active rows could not be counted for replay", "pool_id", poolID, "error", err)
		return 0, false
	}
	return total, true
}

// replayPoolSample is one data pool's bounded sample for a replay, read once
// however many links name the data pool.
type replayPoolSample struct {
	pool *storage.SharedDataPool
	// failure is why the data pool supplies no rows (a dataPoolRowsError).
	failure error
	// rowTooLarge: the first active row alone is larger than the share.
	rowTooLarge bool
	// tooManyColumns: the first active row alone has more columns than a run
	// reads from one dataset.
	tooManyColumns bool
	// valuesNeeded, when not zero: the first active row alone, with its
	// header, needs this many values, more than replay reads from this
	// dataset.
	valuesNeeded int64
	// scanCapped: replay read replayLinkedScanLimit rows without finding an
	// active one, and active rows lie beyond.
	scanCapped   bool
	inlineData   string
	columns      []string
	emptyColumns []string
	rows         int
	truncated    bool
	total        int
	totalKnown   bool
}

// readReplayPoolSample reads a data pool's replay sample within a byte share
// and the most values the engine parses from one dataset.
func readReplayPoolSample(store dataPoolPersistence, poolID, projectID string, share int) replayPoolSample {
	return readReplayPoolSampleWithin(store, poolID, projectID, share, engine.DataLimits().SourceCells)
}

// replayDataPoolSampleAttempts bounds how often replay reads a data pool's
// sample again because its rows changed while it was read.
const replayDataPoolSampleAttempts = 3

// errDataPoolRowsChangedDuringRead: the rows kept changing while replay read
// its sample page by page.
var errDataPoolRowsChangedDuringRead = errors.New("data pool rows changed while they were read")

// replayDataPoolSampleOneVersion is replayDataPoolSampleWithScan read from one
// version of the data pool's rows. The sample is read a page per query, so a
// replace (or any row change) landing between two pages would mix old rows
// with new ones; on a store that keeps a rows revision, the revision is read
// before and after, and a sample read across a change is read again, then
// refused. A revision that cannot be read leaves the read unfenced, as on a
// store without one.
func replayDataPoolSampleOneVersion(store dataPoolPersistence, poolID string, share int) (rows []*storage.SharedDataPoolRow, truncated, scanCapped bool, err error) {
	fence, fenced := store.(dataPoolRowsPageStateReader)
	for attempt := 0; ; attempt++ {
		before := ""
		if fenced {
			var stateErr error
			if before, _, stateErr = fence.DataPoolRowsPageState(poolID); stateErr != nil {
				slog.Warn("data pool rows revision could not be read for replay", "pool_id", poolID, "error", stateErr)
				fenced = false
			}
		}
		rows, _, truncated, scanCapped, err = replayDataPoolSampleWithScan(store, poolID, replayLinkedRowLimit, share)
		if err != nil || !fenced {
			return rows, truncated, scanCapped, err
		}
		after, _, stateErr := fence.DataPoolRowsPageState(poolID)
		if stateErr != nil {
			slog.Warn("data pool rows revision could not be read for replay", "pool_id", poolID, "error", stateErr)
			return rows, truncated, scanCapped, nil
		}
		if after == before {
			return rows, truncated, scanCapped, nil
		}
		if attempt+1 >= replayDataPoolSampleAttempts {
			return nil, false, false, errDataPoolRowsChangedDuringRead
		}
	}
}

// readReplayPoolSampleWithin is readReplayPoolSample with the values (the
// CSV's cells, header included) this dataset may hold: its share of what the
// engine parses for one replay.
func readReplayPoolSampleWithin(store dataPoolPersistence, poolID, projectID string, share int, cellShare int64) replayPoolSample {
	pool, err := store.GetDataPool(poolID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("linked data pool could not be read for replay", "pool_id", poolID, "error", err)
		return replayPoolSample{failure: errDataPoolRowsUnreadable}
	}
	if pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
		return replayPoolSample{failure: errDataPoolRowsMissing}
	}
	if pool.ArchivedAt != nil {
		return replayPoolSample{pool: pool, failure: errDataPoolRowsArchived}
	}
	rows, truncated, scanCapped, err := replayDataPoolSampleOneVersion(store, poolID, share)
	if err != nil {
		slog.Warn("linked data pool rows could not be read for replay", "pool_id", poolID, "error", err)
		return replayPoolSample{pool: pool, failure: errDataPoolRowsUnreadable}
	}
	if len(rows) == 0 {
		switch {
		case scanCapped:
			return replayPoolSample{pool: pool, scanCapped: true}
		case truncated:
			return replayPoolSample{pool: pool, rowTooLarge: true}
		default:
			return replayPoolSample{pool: pool, failure: errDataPoolRowsEmpty}
		}
	}
	if sampleColumns, colErr := dataPoolRowColumns(rows); colErr != nil || len(sampleColumns) == 0 {
		return replayPoolSample{pool: pool, failure: errDataPoolRowsNoColumns}
	}
	inlineData, columns, err := inlineCSVFromDataPoolRows(rows)
	// The estimate counts the values a row holds; the CSV writes a cell for
	// every column. Trim until the CSV itself fits the share, and until the
	// engine can load it: it parses no more than cellShare values (the header
	// is a record too) and no more than columnLimit columns in a record. Fewer
	// rows can also mean fewer columns, when only some rows carry a column.
	columnLimit := engine.DataLimits().Columns
	for err == nil && len(rows) > 1 {
		keep := len(rows)
		if len(inlineData) > share {
			keep = min(keep, max(int(int64(len(rows))*int64(share)/int64(len(inlineData))), 1), len(rows)-1)
		}
		if int64(len(rows)+1)*int64(len(columns)) > cellShare {
			keep = min(keep, max(int(cellShare/int64(len(columns)))-1, 1))
		}
		if len(columns) > columnLimit {
			keep = min(keep, max(leadingRowsWithinColumns(rows, columnLimit), 1))
		}
		if keep >= len(rows) {
			break
		}
		rows, truncated = rows[:keep], true
		inlineData, columns, err = inlineCSVFromDataPoolRows(rows)
	}
	if err != nil {
		if kept, colErr := dataPoolRowColumns(rows); colErr != nil || len(kept) == 0 {
			// The rows that fit carry no column.
			return replayPoolSample{pool: pool, failure: errDataPoolRowsNoColumns}
		}
		return replayPoolSample{pool: pool, failure: errDataPoolRowsUnreadable}
	}
	if len(inlineData) > share {
		return replayPoolSample{pool: pool, rowTooLarge: true}
	}
	if len(columns) > columnLimit {
		return replayPoolSample{pool: pool, tooManyColumns: true}
	}
	if needed := int64(len(rows)+1) * int64(len(columns)); needed > cellShare {
		return replayPoolSample{pool: pool, valuesNeeded: needed}
	}
	sample := replayPoolSample{pool: pool, inlineData: inlineData, columns: columns, emptyColumns: emptyDataPoolColumns(rows, pool.Columns), rows: len(rows), truncated: truncated}
	if truncated {
		sample.total, sample.totalKnown = replayActiveRowTotal(store, poolID)
		// The count is a second read: rows changed in between must not make
		// the report say fewer rows exist than replay read and left out.
		if sample.totalKnown && sample.total <= sample.rows {
			sample.total = sample.rows + 1
		}
	}
	return sample
}

// leadingRowsWithinColumns counts the leading rows that together carry no
// more than limit columns, as dataPoolRowColumns counts them.
func leadingRowsWithinColumns(rows []*storage.SharedDataPoolRow, limit int) int {
	seen := map[string]struct{}{}
	for index, row := range rows {
		for key := range row.Data {
			if key = strings.TrimSpace(key); key != "" {
				seen[key] = struct{}{}
			}
		}
		if len(seen) > limit {
			return index
		}
	}
	return len(rows)
}

// replayLinkResolution is what a replay or debug start learns from the
// script's linked data pools: the script with their rows, the warnings and
// issues, and one preflight check per link.
type replayLinkResolution struct {
	script   *dsl.Script
	warnings []string
	issues   []string
	checks   []ReplayPreflightCheck
}

// thousands writes a count with thousands separators, as the editor does.
func thousands(n int) string { return groupThousands(strconv.Itoa(n)) }

// rowsText is "1 row" or "1,204 rows".
func rowsText(n int) string {
	if n == 1 {
		return "1 row"
	}
	return thousands(n) + " rows"
}

func linkedDataPoolCheck(dataset, status, detail string) ReplayPreflightCheck {
	return ReplayPreflightCheck{ID: "linked-data-pool:" + dataset, Label: fmt.Sprintf("Data pool for %q", dataset), Status: status, Detail: detail}
}

// replaySampleWarnings words what a sampled replay leaves out: the rows past
// the sample, and, specifically, a for_each loop over the dataset and a
// parameter that starts past the sample.
func replaySampleWarnings(script *dsl.Script, link dsl.DataSource, sample replayPoolSample) []string {
	if !sample.truncated {
		return nil
	}
	poolName := sample.pool.Name
	var warnings []string
	if sample.totalKnown {
		warnings = append(warnings, fmt.Sprintf("data source %q: replay used the first %s of %s rows of the data pool %q", link.Name, thousands(sample.rows), thousands(sample.total), poolName))
	} else {
		warnings = append(warnings, fmt.Sprintf("data source %q: replay used only the first %s rows of the data pool %q", link.Name, thousands(sample.rows), poolName))
	}
	for _, source := range dsl.ScriptForEachSources(script) {
		if !strings.EqualFold(strings.TrimSpace(source), strings.TrimSpace(link.Name)) {
			continue
		}
		if sample.totalKnown {
			warnings = append(warnings, fmt.Sprintf("data source %q: a for_each loop over it runs %s times in replay, not once for each of the %s rows of the data pool %q", link.Name, thousands(sample.rows), thousands(sample.total), poolName))
		} else {
			warnings = append(warnings, fmt.Sprintf("data source %q: a for_each loop over it runs %s times in replay, once for each row replay read, not for every row of the data pool %q", link.Name, thousands(sample.rows), poolName))
		}
	}
	for _, param := range script.Parameters {
		ct := dsl.CanonicalParameterType(param.Type)
		if len(param.Values) > 0 || (ct != "" && ct != "file" && ct != "list") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(param.DataSource), strings.TrimSpace(link.Name)) || param.StartRow <= sample.rows {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("parameter %q starts at row %s of data source %q, past the %s rows of the data pool %q that replay read", param.Name, thousands(param.StartRow), link.Name, thousands(sample.rows), poolName))
	}
	return warnings
}

// resolveReplayDataPoolLinks gives a replay or debug session the rows of the
// data pools its script links: a bounded sample read from the start of each
// data pool's active rows, as inline CSV under the link's name and row
// strategy. It checks the data pool's project itself, because a draft replay
// is never stored. A link it cannot serve is an issue, which refuses the
// replay.
func resolveReplayDataPoolLinks(store dataPoolPersistence, script *dsl.Script) (*dsl.Script, []string, []string) {
	resolution := resolveReplayDataPoolLinksDetailed(store, script)
	return resolution.script, resolution.warnings, resolution.issues
}

func resolveReplayDataPoolLinksDetailed(store dataPoolPersistence, script *dsl.Script) replayLinkResolution {
	if script == nil || !dsl.ScriptHasDataPoolLinks(script) {
		return replayLinkResolution{script: script}
	}
	if store == nil {
		return replayLinkResolution{script: script, issues: []string{"data pool storage is not configured, so data pool links cannot be read"}}
	}
	// Refused before any data pool is read: the engine loads no more.
	if limit := engine.DataLimits().Sources; len(script.DataSources) > limit {
		return replayLinkResolution{script: script, issues: []string{fmt.Sprintf("the script has %d datasets, more than the %d a replay can read", len(script.DataSources), limit)}}
	}
	links := 0
	for _, source := range script.DataSources {
		if source.IsDataPoolLink() {
			links++
		}
	}
	share := replayLinkedByteBudget / links
	// Each link is a dataset to the engine, which parses a bounded number of
	// values per dataset and for the whole replay. The script's own inline
	// datasets count toward the replay's values first; the links share what
	// is left. A dataset the engine cannot measure (one read from a path, or
	// one it cannot load, which it reports itself) takes nothing here.
	limits := engine.DataLimits()
	var ownCells int64
	for _, source := range script.DataSources {
		if strings.EqualFold(strings.TrimSpace(source.Type), "file") {
			// A file holds no values to parse.
			continue
		}
		if _, cells, measured, err := engine.MeasureInlineDataSource(source); err == nil && measured {
			ownCells += cells
		}
	}
	cellShare := min(limits.SourceCells, max(limits.Cells-ownCells, 0)/int64(links))
	if cellShare < 2 {
		// Not a header and one value for each link.
		message := fmt.Sprintf("the script's own datasets hold %d values, which leaves none of the %d a replay can read for its linked data pools; shorten the script's own datasets", ownCells, limits.Cells)
		out := replayLinkResolution{script: script, issues: []string{message}}
		for _, source := range script.DataSources {
			if source.IsDataPoolLink() {
				out.checks = append(out.checks, linkedDataPoolCheck(source.Name, "fail", message))
			}
		}
		return out
	}
	resolved := *script
	resolved.DataSources = append([]dsl.DataSource(nil), script.DataSources...)
	var out replayLinkResolution
	var uses []LinkedDataPoolUse
	samples := map[string]replayPoolSample{}
	for i, link := range script.DataSources {
		if !link.IsDataPoolLink() {
			continue
		}
		fail := func(message string) {
			out.issues = append(out.issues, message)
			out.checks = append(out.checks, linkedDataPoolCheck(link.Name, "fail", message))
		}
		poolID := strings.TrimSpace(link.PoolID)
		if poolID == "" {
			fail(fmt.Sprintf("data source %q links a data pool that must be chosen again", link.Name))
			continue
		}
		sample, read := samples[poolID]
		if !read {
			sample = readReplayPoolSampleWithin(store, poolID, script.ProjectID, share, cellShare)
			samples[poolID] = sample
		}
		switch {
		case sample.failure != nil:
			fail(dataPoolLinkError(link, sample.pool, sample.failure).Error())
			continue
		case sample.scanCapped:
			fail(fmt.Sprintf("data source %q: replay read %s rows of the data pool %q without finding an active one before its active rows, and reads no further", link.Name, thousands(replayLinkedScanLimit), sample.pool.Name))
			continue
		case sample.rowTooLarge:
			fail(fmt.Sprintf("data source %q: a row of the data pool %q is larger than the %d KiB a replay reads from it", link.Name, sample.pool.Name, share>>10))
			continue
		case sample.tooManyColumns:
			fail(fmt.Sprintf("data source %q: a row of the data pool %q has more than %d columns, the most a replay reads from one dataset", link.Name, sample.pool.Name, limits.Columns))
			continue
		case sample.valuesNeeded > 0:
			switch {
			case ownCells > 0 && links > 1:
				fail(fmt.Sprintf("data source %q: the header and first row of the data pool %q need %d values, and %d are left for it: the script's own datasets hold %d of the %d a replay can read, and its %d linked datasets share the rest; shorten the script's own datasets", link.Name, sample.pool.Name, sample.valuesNeeded, cellShare, ownCells, limits.Cells, links))
			case ownCells > 0:
				fail(fmt.Sprintf("data source %q: the header and first row of the data pool %q need %d values, and %d are left for it: the script's own datasets hold %d of the %d a replay can read; shorten the script's own datasets", link.Name, sample.pool.Name, sample.valuesNeeded, cellShare, ownCells, limits.Cells))
			default:
				// Not reachable with the engine's present limits (the most
				// columns, twice, fit the share of the most datasets); kept
				// so a change to them is still explained.
				fail(fmt.Sprintf("data source %q: the header and first row of the data pool %q need %d values, more than the %d a replay reads for each of the script's %d linked datasets", link.Name, sample.pool.Name, sample.valuesNeeded, cellShare, links))
			}
			continue
		}
		warnings := replaySampleWarnings(script, link, sample)
		out.warnings = append(out.warnings, warnings...)
		detail := fmt.Sprintf("Replay reads all %s of the data pool %q.", rowsText(sample.rows), sample.pool.Name)
		status := "pass"
		if sample.truncated {
			status = "warn"
			detail = strings.Join(warnings, "; ")
		}
		out.checks = append(out.checks, linkedDataPoolCheck(link.Name, status, detail))
		resolved.DataSources[i] = dataPoolCSVSource(link.Name, linkRowStrategy(link), sample.inlineData, sample.columns)
		uses = append(uses, LinkedDataPoolUse{Dataset: link.Name, PoolID: poolID, PoolName: sample.pool.Name, RowCount: sample.rows, Columns: sample.columns, EmptyColumns: sample.emptyColumns, sampled: sample.truncated})
	}
	if len(out.issues) == 0 {
		// The samples fit on their own; with the script's own datasets the
		// replay can still hold more than the engine loads.
		if err := checkDataSourceBudget(resolved.DataSources, uses); err != nil {
			out.issues = append(out.issues, err.Error())
			// The check of the dataset the refusal names fails; one that
			// names none is about them all.
			named := false
			for index := range out.checks {
				if strings.HasPrefix(err.Error(), fmt.Sprintf("data source %q: ", strings.TrimPrefix(out.checks[index].ID, "linked-data-pool:"))) {
					out.checks[index].Status, out.checks[index].Detail = "fail", err.Error()
					named = true
				}
			}
			for index := range out.checks {
				if !named {
					out.checks[index].Status, out.checks[index].Detail = "fail", err.Error()
				}
			}
		}
	}
	if len(out.issues) == 0 {
		if err := validateLinkedDataPoolColumns(&resolved, uses); err != nil {
			out.issues = append(out.issues, err.Error())
			for index := range out.checks {
				if strings.HasPrefix(err.Error(), fmt.Sprintf("data source %q ", strings.TrimPrefix(out.checks[index].ID, "linked-data-pool:"))) {
					out.checks[index].Status = "fail"
					out.checks[index].Detail = err.Error()
				}
			}
		}
	}
	if len(out.issues) > 0 {
		out.script = script
		return out
	}
	out.script = &resolved
	return out
}

// linkedDataPoolReadiness judges a script's links as a replay start would
// refuse them, cheaply enough to run as the editor validates: each data
// pool's record, and whether it has an active row, found with small pages
// that stop at the first one. It never counts rows or reads a sample.
func linkedDataPoolReadiness(store dataPoolPersistence, script *dsl.Script) ([]string, []ReplayPreflightCheck) {
	if script == nil || !dsl.ScriptHasDataPoolLinks(script) {
		return nil, nil
	}
	if store == nil {
		return []string{"data pool storage is not configured, so data pool links cannot be read"}, nil
	}
	if limit := engine.DataLimits().Sources; len(script.DataSources) > limit {
		return []string{fmt.Sprintf("the script has %d datasets, more than the %d a replay can read", len(script.DataSources), limit)}, nil
	}
	pager, canPage := store.(activeDataPoolRowPager)
	type poolState struct {
		pool    *storage.SharedDataPool
		failure error
	}
	states := map[string]poolState{}
	var issues []string
	var checks []ReplayPreflightCheck
	for _, link := range script.DataSources {
		if !link.IsDataPoolLink() {
			continue
		}
		fail := func(message string) {
			issues = append(issues, message)
			checks = append(checks, linkedDataPoolCheck(link.Name, "fail", message))
		}
		poolID := strings.TrimSpace(link.PoolID)
		if poolID == "" {
			fail(fmt.Sprintf("data source %q links a data pool that must be chosen again", link.Name))
			continue
		}
		state, seen := states[poolID]
		if !seen {
			pool, err := store.GetDataPool(poolID)
			switch {
			case err != nil && !errors.Is(err, sql.ErrNoRows):
				slog.Warn("linked data pool could not be read for validation", "pool_id", poolID, "error", err)
				state.failure = errDataPoolRowsUnreadable
			case pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(script.ProjectID):
				state.failure = errDataPoolRowsMissing
			case pool.ArchivedAt != nil:
				state.pool, state.failure = pool, errDataPoolRowsArchived
			default:
				state.pool = pool
				if canPage {
					if found, known := hasActiveDataPoolRow(pager, poolID); known && !found {
						state.failure = errDataPoolRowsEmpty
					}
				}
			}
			states[poolID] = state
		}
		if state.failure != nil {
			fail(dataPoolLinkError(link, state.pool, state.failure).Error())
			continue
		}
		detail := fmt.Sprintf("Replay reads the first active rows of the data pool %q (up to %s) when it starts, and checks the columns the script reads then.", state.pool.Name, thousands(replayLinkedRowLimit))
		checks = append(checks, linkedDataPoolCheck(link.Name, "pass", detail))
	}
	return issues, checks
}

// readinessProbePageSize is the page validation reads looking for an active
// row: the database skips plainly inactive rows, so the first page almost
// always settles it.
const readinessProbePageSize = 16

// hasActiveDataPoolRow reports whether a data pool has an active row,
// stopping at the first one. known is false when it read
// replayLinkedScanLimit rows without settling it, or the read failed; the
// replay start then decides.
func hasActiveDataPoolRow(pager activeDataPoolRowPager, poolID string) (found, known bool) {
	afterKey, afterID := "", ""
	for scanned := 0; scanned < replayLinkedScanLimit; {
		page, err := pager.ListActiveDataPoolRowsPageAfter(poolID, afterKey, afterID, readinessProbePageSize)
		if err != nil {
			slog.Warn("linked data pool rows could not be checked for validation", "pool_id", poolID, "error", err)
			return false, false
		}
		if len(page.Rows) > 0 {
			return true, true
		}
		if page.Scanned < readinessProbePageSize {
			return false, true
		}
		scanned += page.Scanned
		afterKey, afterID = page.NextKey, page.NextID
	}
	return false, false
}

// linkedDataSourcesFromUses turns the compiled copies of a test's linked
// datasets back into links, using what the test recorded about them.
func linkedDataSourcesFromUses(sources []dsl.DataSource, uses []LinkedDataPoolUse) []dsl.DataSource {
	if len(uses) == 0 {
		return sources
	}
	out := cloneDataSources(sources)
	for i := range out {
		for _, use := range uses {
			if strings.EqualFold(strings.TrimSpace(out[i].Name), strings.TrimSpace(use.Dataset)) && !out[i].IsDataPoolLink() {
				out[i] = dsl.DataSource{Name: out[i].Name, Type: dsl.DataSourceTypeDataPool, PoolID: use.PoolID, PoolName: use.PoolName, Strategy: out[i].Strategy, Columns: append([]string(nil), use.Columns...)}
			}
		}
	}
	return out
}

// inlineCSVFromDataPoolRows writes a data pool's rows as the CSV a run reads:
// a header of every column the rows carry, then one record per row with a
// cell for every column.
func inlineCSVFromDataPoolRows(rows []*storage.SharedDataPoolRow) (string, []string, error) {
	columns, err := dataPoolRowColumns(rows)
	if err != nil {
		return "", nil, err
	}

	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	if err := writer.Write(columns); err != nil {
		return "", nil, err
	}
	for _, row := range rows {
		values := make([]string, len(columns))
		for i, column := range columns {
			values[i] = canonicalDataPoolRowValue(row.Data, column)
		}
		if len(values) == 1 && values[0] == "" {
			// A lone empty field is written as an empty line, which a CSV
			// reader skips: quote it, so the row still counts.
			writer.Flush()
			if err := writer.Error(); err != nil {
				return "", nil, err
			}
			buf.WriteString("\"\"\n")
			continue
		}
		if err := writer.Write(values); err != nil {
			return "", nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return "", nil, err
	}
	return buf.String(), columns, nil
}
