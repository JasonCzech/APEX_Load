package api

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	if strings.TrimSpace(source.Delimiter) == "" && !source.IsDataPoolLink() && !strings.EqualFold(strings.TrimSpace(source.Type), "file") {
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
// and its active row count, without building the CSV a run reads.
func linkedDataPoolShape(store dataPoolPersistence, poolID, projectID string) (materializedDataPool, error) {
	pool, rows, _, err := readLinkedDataPoolRows(store, poolID, projectID, false)
	if err != nil {
		return materializedDataPool{pool: pool}, err
	}
	columns, err := dataPoolRowColumns(rows)
	if err != nil {
		return materializedDataPool{pool: pool}, errDataPoolRowsNoColumns
	}
	return materializedDataPool{pool: pool, columns: columns, emptyColumns: emptyDataPoolColumns(rows, pool.Columns), rowCount: len(rows)}, nil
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
}

func newDataPoolLinkResolver(store dataPoolPersistence, projectID string) *dataPoolLinkResolver {
	return &dataPoolLinkResolver{store: store, projectID: projectID, cache: map[string]materializedDataPool{}, failures: map[string]error{}, seeded: map[string]materializedDataPool{}}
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

// emptyColumnsOfCSVSource reads a materialized dataset's header and rows and
// lists the columns no row has a non-blank value for, as the engine reads it.
func emptyColumnsOfCSVSource(source dsl.DataSource) ([]string, []string, bool) {
	if strings.TrimSpace(source.InlineData) == "" || !source.FirstRowHeader {
		return nil, nil, false
	}
	reader := csv.NewReader(strings.NewReader(source.InlineData))
	reader.Comma = dsl.ResolveDataSourceDelimiter(source, source.InlineData)
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = !unicode.IsSpace(reader.Comma)
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		return nil, nil, false
	}
	columns := make([]string, len(header))
	filled := make([]bool, len(header))
	for i, column := range header {
		columns[i] = strings.TrimSpace(column)
	}
	for {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, nil, false
		}
		for i := range columns {
			if i < len(record) && strings.TrimSpace(record[i]) != "" {
				filled[i] = true
			}
		}
	}
	var empty []string
	for i, column := range columns {
		if column != "" && !filled[i] {
			empty = append(empty, column)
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
// snapshot) is judged from those rows.
func validateBoundDataPoolValues(script *dsl.Script, bindings []storage.ScenarioDataPoolBinding, shared []dsl.DataSource, pools *dataPoolLinkResolver) error {
	if script == nil || len(bindings) == 0 {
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
		poolID := strings.TrimSpace(binding.PoolID)
		source, bound := sharedByLower[lower]
		if !bound {
			continue
		}
		// Judged on the rows the run reads: what this build read from the
		// data pool when the binding's dataset is exactly those rows (which
		// also knows the columns the data pool lists but no row carries), else
		// the dataset itself (a revision's snapshot).
		if pools != nil {
			if pool, ok := pools.cache[poolID]; ok && pool.inlineData == source.InlineData {
				values[lower] = boundDataPoolValues{poolName: pool.pool.Name, columns: pool.columns, emptyColumns: pool.emptyColumns}
				aliases[lower] = alias
				continue
			}
		}
		if columns, empty, parsed := emptyColumnsOfCSVSource(source); parsed {
			name := strings.TrimSpace(binding.PoolName)
			if name == "" {
				name = poolID
			}
			values[lower] = boundDataPoolValues{poolName: name, columns: columns, emptyColumns: empty}
			aliases[lower] = alias
		}
	}
	if len(values) == 0 {
		return nil
	}
	for _, ref := range dsl.ScriptDataReferences(script) {
		lower := strings.ToLower(strings.TrimSpace(ref.Alias))
		value, ok := values[lower]
		if !ok {
			continue
		}
		columns := append([]string(nil), ref.ColumnSpellings...)
		sort.Strings(columns)
		for _, column := range columns {
			if _, empty := value.emptyColumnServing(column); empty {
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
		if source.IsDataPoolLink() {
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
	if script == nil {
		return nil
	}
	encoded, err := json.Marshal(script)
	if err != nil {
		return fmt.Errorf("the compiled script could not be measured: %w", err)
	}
	limit := generatorrpc.GeneratorScriptMaxBytes()
	if int64(len(encoded)) > limit {
		return fmt.Errorf("the compiled script, with its datasets and data pool rows, is %.1f MiB, more than the %.1f MiB a load generator accepts (APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES); read fewer rows or columns, or split the data", float64(len(encoded))/(1<<20), float64(limit)/(1<<20))
	}
	return nil
}

// dataPoolShapeCache reads each data pool once per effective-inputs request:
// the shape a link sees and the columns a binding's active rows carry.
type dataPoolShapeCache struct {
	store  dataPoolPersistence
	shapes map[string]dataPoolShapeEntry
	exact  map[string]dataPoolExactColumns
}

type dataPoolShapeEntry struct {
	pool materializedDataPool
	err  error
}

type dataPoolExactColumns struct {
	columns []string
	known   bool
}

func newDataPoolShapeCache(store dataPoolPersistence) *dataPoolShapeCache {
	return &dataPoolShapeCache{store: store, shapes: map[string]dataPoolShapeEntry{}, exact: map[string]dataPoolExactColumns{}}
}

func (c *dataPoolShapeCache) shape(poolID, projectID string) (materializedDataPool, error) {
	key := normalizeProjectID(projectID) + "\x00" + poolID
	if entry, ok := c.shapes[key]; ok {
		return entry.pool, entry.err
	}
	pool, err := linkedDataPoolShape(c.store, poolID, projectID)
	c.shapes[key] = dataPoolShapeEntry{pool: pool, err: err}
	return pool, err
}

func (c *dataPoolShapeCache) exactColumns(poolID string) ([]string, bool) {
	key := strings.TrimSpace(poolID)
	if entry, ok := c.exact[key]; ok {
		return append([]string(nil), entry.columns...), entry.known
	}
	columns, known := exactDataPoolColumns(c.store, key)
	c.exact[key] = dataPoolExactColumns{columns: columns, known: known}
	return append([]string(nil), columns...), known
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
// script dataset links: its name and the filled columns of its active rows,
// or of the rows a created test copied. It returns error issues a run would
// also refuse: a link to choose again, a data pool that is gone or in another
// project (one code, so an issue never tells which), archived, with no active
// rows, unreadable, or a column the script reads that the rows cannot serve.
func evaluateDataPoolLinkNeed(shapes *dataPoolShapeCache, projectID, groupName string, link dsl.DataSource, readColumns []string, need *EffectiveDataNeed, frozen *LinkedDataPoolUse) ([]string, []EffectiveInputsIssue) {
	issue := func(code, message string) EffectiveInputsIssue {
		return EffectiveInputsIssue{Severity: effectiveInputsSeverityError, Code: code, Group: groupName, Alias: link.Name, Layer: "script", Message: message}
	}
	var use LinkedDataPoolUse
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
		pool, err := shapes.shape(poolID, projectID)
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
	}
	need.PoolName = use.PoolName
	empty := map[string]bool{}
	for _, column := range use.EmptyColumns {
		empty[column] = true
	}
	available := make([]string, 0, len(use.Columns))
	for _, column := range use.Columns {
		if !empty[column] {
			available = append(available, column)
		}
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

func readReplayPoolSample(store dataPoolPersistence, poolID, projectID string, share int) replayPoolSample {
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
	rows, _, truncated, scanCapped, err := replayDataPoolSampleWithScan(store, poolID, replayLinkedRowLimit, share)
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
	// every column. Trim until the CSV itself fits the share.
	for err == nil && len(inlineData) > share && len(rows) > 1 {
		keep := int(int64(len(rows)) * int64(share) / int64(len(inlineData)))
		if keep >= len(rows) {
			keep = len(rows) - 1
		}
		if keep < 1 {
			keep = 1
		}
		rows, truncated = rows[:keep], true
		inlineData, columns, err = inlineCSVFromDataPoolRows(rows)
	}
	if err != nil {
		return replayPoolSample{pool: pool, failure: errDataPoolRowsUnreadable}
	}
	if len(inlineData) > share {
		return replayPoolSample{pool: pool, rowTooLarge: true}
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
			sample = readReplayPoolSample(store, poolID, script.ProjectID, share)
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
