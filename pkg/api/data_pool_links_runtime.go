package api

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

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

// materializeDataPool reads a data pool's active rows as CSV, for a link.
func materializeDataPool(store dataPoolPersistence, poolID, projectID string) (materializedDataPool, error) {
	pool, rows, err := readLinkedDataPoolRows(store, poolID, projectID)
	if err != nil {
		return materializedDataPool{pool: pool}, err
	}
	if columns, colErr := dataPoolRowColumns(rows); colErr != nil || len(columns) == 0 {
		return materializedDataPool{pool: pool}, errDataPoolRowsNoColumns
	}
	inlineData, columns, err := inlineCSVFromDataPoolRows(rows)
	if err != nil {
		slog.Warn("linked data pool rows could not be prepared", "pool_id", poolID, "error", err)
		return materializedDataPool{pool: pool}, errDataPoolRowsUnreadable
	}
	return materializedDataPool{pool: pool, inlineData: inlineData, columns: columns, emptyColumns: emptyDataPoolColumns(rows, pool.Columns), rowCount: len(rows)}, nil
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
	pool, rows, err := readLinkedDataPoolRows(store, poolID, projectID)
	if err != nil {
		return materializedDataPool{pool: pool}, err
	}
	columns, err := dataPoolRowColumns(rows)
	if err != nil {
		return materializedDataPool{pool: pool}, errDataPoolRowsNoColumns
	}
	return materializedDataPool{pool: pool, columns: columns, emptyColumns: emptyDataPoolColumns(rows, pool.Columns), rowCount: len(rows)}, nil
}

// readLinkedDataPoolRows loads a linked data pool and its active rows,
// refusing one outside the project, archived, or with no active rows.
func readLinkedDataPoolRows(store dataPoolPersistence, poolID, projectID string) (*storage.SharedDataPool, []*storage.SharedDataPoolRow, error) {
	if store == nil {
		return nil, nil, errDataPoolRowsUnreadable
	}
	pool, err := store.GetDataPool(poolID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("linked data pool could not be read", "pool_id", poolID, "error", err)
		return nil, nil, errDataPoolRowsUnreadable
	}
	if pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(projectID) {
		return nil, nil, errDataPoolRowsMissing
	}
	if pool.ArchivedAt != nil {
		return pool, nil, errDataPoolRowsArchived
	}
	rows, err := store.ListDataPoolRows(poolID)
	if err != nil {
		slog.Warn("linked data pool rows could not be read", "pool_id", poolID, "error", err)
		return pool, nil, errDataPoolRowsUnreadable
	}
	rows = activeDataPoolRows(rows)
	if len(rows) == 0 {
		return pool, nil, errDataPoolRowsEmpty
	}
	return pool, rows, nil
}

// dataPoolLinkResolver turns a test's data_pool links into rows, reading each
// data pool once per test build, so every group that links one runs the same
// rows.
type dataPoolLinkResolver struct {
	store     dataPoolPersistence
	projectID string
	cache     map[string]materializedDataPool
	failures  map[string]error
}

func newDataPoolLinkResolver(store dataPoolPersistence, projectID string) *dataPoolLinkResolver {
	return &dataPoolLinkResolver{store: store, projectID: projectID, cache: map[string]materializedDataPool{}, failures: map[string]error{}}
}

// seedFromRevisionSource makes a revision read the rows its source test
// copied for each data pool, in every group, new groups included.
func (r *dataPoolLinkResolver) seedFromRevisionSource(source *ManagedTest) {
	if r == nil || source == nil {
		return
	}
	for gi := range source.Groups {
		group := &source.Groups[gi]
		for _, use := range group.LinkedDataPools {
			if _, seeded := r.cache[use.PoolID]; seeded {
				continue
			}
			if frozen, _, ok := frozenLinkedDataPool(group, dsl.DataSource{Name: use.Dataset, Type: dsl.DataSourceTypeDataPool, PoolID: use.PoolID}); ok {
				r.cache[use.PoolID] = materializedDataPool{
					pool:         &storage.SharedDataPool{ID: use.PoolID, Name: use.PoolName},
					inlineData:   frozen.InlineData,
					columns:      append([]string(nil), use.Columns...),
					emptyColumns: append([]string(nil), use.EmptyColumns...),
					rowCount:     use.RowCount,
					frozen:       true,
				}
			}
		}
	}
}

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

func linkRowStrategy(link dsl.DataSource) string {
	if strategy := strings.TrimSpace(link.Strategy); strategy != "" {
		return strategy
	}
	return "sequential"
}

// resolveDataPoolLinks replaces every data_pool link in sources with the rows
// of the data pool it links, as inline CSV under the link's own name and row
// strategy. A revision reuses the rows its source group copied, so it runs the
// same data. Without a resolver (a structural compile) links are left as they
// are; the engine refuses one that reaches a run.
func resolveDataPoolLinks(sources []dsl.DataSource, resolver *dataPoolLinkResolver, revisionGroup *TestGroup) ([]dsl.DataSource, []LinkedDataPoolUse, error) {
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
		if frozen, use, ok := frozenLinkedDataPool(revisionGroup, link); ok {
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
		pool, err := resolver.load(poolID)
		if err != nil {
			return nil, nil, dataPoolLinkError(link, pool.pool, err)
		}
		resolved[i] = dsl.DataSource{
			Name:           link.Name,
			Type:           "csv",
			InlineData:     pool.inlineData,
			Strategy:       linkRowStrategy(link),
			FirstRowHeader: true,
			Columns:        append([]string(nil), pool.columns...),
		}
		uses = append(uses, LinkedDataPoolUse{
			Dataset:      link.Name,
			PoolID:       poolID,
			PoolName:     pool.pool.Name,
			RowCount:     pool.rowCount,
			Columns:      append([]string(nil), pool.columns...),
			EmptyColumns: append([]string(nil), pool.emptyColumns...),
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
				frozen := cloneDataSources([]dsl.DataSource{source})[0]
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
				return fmt.Sprintf("data source %q reads the column %q of the data pool %q, but none of the first %d rows that replay reads has a value for it", use.Dataset, column, use.PoolName, use.RowCount)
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
		return fmt.Sprintf("data source %q reads the column %q, which none of the first %d rows of the data pool %q that replay reads has", use.Dataset, column, use.RowCount, use.PoolName)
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

// checkLinkedDataBudget refuses, when a test is created, data a run could not
// load: the engine's limits on datasets, bytes, rows, columns and values.
func checkLinkedDataBudget(sources []dsl.DataSource, uses []LinkedDataPoolUse) error {
	limits := engine.DataLimits()
	if len(sources) > limits.Sources {
		return fmt.Errorf("the script's datasets and linked data pools number more than %d, the most a run can read", limits.Sources)
	}
	var bytes int64
	for _, source := range sources {
		bytes += int64(len(source.InlineData))
	}
	if bytes > limits.InputBytes {
		return fmt.Errorf("the script's datasets and linked data pools hold more than %d MiB, the most a run can read", limits.InputBytes>>20)
	}
	var cells int64
	for _, source := range sources {
		for _, use := range uses {
			if strings.EqualFold(strings.TrimSpace(source.Name), strings.TrimSpace(use.Dataset)) && int64(len(source.InlineData)) > limits.SourceBytes {
				return fmt.Errorf("data source %q: the rows of the data pool %q hold more than %d MiB, the most a run reads from one dataset", use.Dataset, use.PoolName, limits.SourceBytes>>20)
			}
		}
	}
	for _, use := range uses {
		// The engine counts the header as a record.
		if use.RowCount+1 > limits.Records {
			return fmt.Errorf("data source %q: the data pool %q has more than %d rows, the most a run reads from one dataset", use.Dataset, use.PoolName, limits.Records)
		}
		if len(use.Columns) > limits.Columns {
			return fmt.Errorf("data source %q: the data pool %q has more than %d columns, the most a run reads from one dataset", use.Dataset, use.PoolName, limits.Columns)
		}
		useCells := int64(use.RowCount+1) * int64(len(use.Columns))
		if useCells > limits.SourceCells {
			return fmt.Errorf("data source %q: the data pool %q holds more than %d values, the most a run reads from one dataset", use.Dataset, use.PoolName, limits.SourceCells)
		}
		cells += useCells
	}
	if cells > limits.Cells {
		return fmt.Errorf("the script's linked data pools hold more than %d values, the most a run can read", limits.Cells)
	}
	return nil
}

// dataPoolLinkMode tells effective inputs how to treat links: skipped (a
// binding check, which judges only bindings) or, for a created test, as the
// rows it copied.
type dataPoolLinkMode struct {
	skip   bool
	frozen []LinkedDataPoolUse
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
// also refuse: a link to choose again, a data pool that is gone, in another
// project or archived, or a column the script reads that the rows cannot
// serve.
func evaluateDataPoolLinkNeed(poolStore dataPoolPersistence, projectID, groupName string, link dsl.DataSource, readColumns []string, need *EffectiveDataNeed, frozen *LinkedDataPoolUse) ([]string, []EffectiveInputsIssue) {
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
		pool, err := linkedDataPoolShape(poolStore, poolID, projectID)
		if pool.pool != nil && strings.TrimSpace(pool.pool.Name) != "" {
			need.PoolName = pool.pool.Name
		}
		if err != nil {
			var rowsErr *dataPoolRowsError
			if errors.As(err, &rowsErr) && rowsErr.unreadable {
				return nil, nil
			}
			code := effectiveInputsIssueLinkMissing
			if errors.Is(err, errDataPoolRowsArchived) {
				code = effectiveInputsIssueLinkArchived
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
	// replayLinkedScanLimit bounds the rows read to find active ones, so a
	// data pool of mostly disabled rows is not paged end to end.
	replayLinkedScanLimit = 50_000
)

// dataPoolRowPager pages a data pool's rows in stored order.
type dataPoolRowPager interface {
	ListDataPoolRowsPageAfter(poolID, afterKey, afterID string, limit int) ([]*storage.SharedDataPoolRow, string, error)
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
// data pool in stored order. truncated is true when rows were left out;
// scanCapped when it stopped at replayLinkedScanLimit stored rows.
func replayDataPoolSample(store dataPoolPersistence, poolID string, limit, budget int) (rows []*storage.SharedDataPoolRow, used int, truncated bool, err error) {
	rows, used, truncated, _, err = replayDataPoolSampleWithScan(store, poolID, limit, budget)
	return rows, used, truncated, err
}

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

// resolveReplayDataPoolLinks gives a replay or debug session the rows of the
// data pools its script links: a bounded sample read from the start of each
// data pool, as inline CSV under the link's name and row strategy. It checks
// the data pool's project itself, because a draft replay is never stored. A
// link it cannot serve is an issue, which refuses the replay.
func resolveReplayDataPoolLinks(store dataPoolPersistence, script *dsl.Script) (*dsl.Script, []string, []string) {
	if script == nil || !dsl.ScriptHasDataPoolLinks(script) {
		return script, nil, nil
	}
	if store == nil {
		return script, nil, []string{"data pool storage is not configured, so data pool links cannot be read"}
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
	var warnings, issues []string
	var uses []LinkedDataPoolUse
	for i, link := range script.DataSources {
		if !link.IsDataPoolLink() {
			continue
		}
		poolID := strings.TrimSpace(link.PoolID)
		if poolID == "" {
			issues = append(issues, fmt.Sprintf("data source %q links a data pool that must be chosen again", link.Name))
			continue
		}
		pool, err := store.GetDataPool(poolID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("linked data pool could not be read for replay", "pool_id", poolID, "error", err)
			issues = append(issues, dataPoolLinkError(link, nil, errDataPoolRowsUnreadable).Error())
			continue
		}
		if pool == nil || normalizeProjectID(pool.ProjectID) != normalizeProjectID(script.ProjectID) {
			issues = append(issues, dataPoolLinkError(link, nil, errDataPoolRowsMissing).Error())
			continue
		}
		if pool.ArchivedAt != nil {
			issues = append(issues, dataPoolLinkError(link, pool, errDataPoolRowsArchived).Error())
			continue
		}
		rows, _, truncated, scanCapped, err := replayDataPoolSampleWithScan(store, poolID, replayLinkedRowLimit, share)
		if err != nil {
			slog.Warn("linked data pool rows could not be read for replay", "pool_id", poolID, "error", err)
			issues = append(issues, dataPoolLinkError(link, pool, errDataPoolRowsUnreadable).Error())
			continue
		}
		if len(rows) == 0 {
			if scanCapped {
				issues = append(issues, fmt.Sprintf("data source %q: none of the first %d rows of the data pool %q is active, and replay reads no further", link.Name, replayLinkedScanLimit, pool.Name))
			} else if truncated {
				issues = append(issues, fmt.Sprintf("data source %q: a row of the data pool %q is larger than the %d KiB a replay reads from it", link.Name, pool.Name, share>>10))
			} else {
				issues = append(issues, dataPoolLinkError(link, pool, errDataPoolRowsEmpty).Error())
			}
			continue
		}
		if sampleColumns, colErr := dataPoolRowColumns(rows); colErr != nil || len(sampleColumns) == 0 {
			issues = append(issues, dataPoolLinkError(link, pool, errDataPoolRowsNoColumns).Error())
			continue
		}
		inlineData, columns, err := inlineCSVFromDataPoolRows(rows)
		// The estimate counts the values a row holds; the CSV writes a cell
		// for every column. Trim until the CSV itself fits the share.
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
		if err == nil && len(inlineData) > share {
			issues = append(issues, fmt.Sprintf("data source %q: a row of the data pool %q is larger than the %d KiB a replay reads from it", link.Name, pool.Name, share>>10))
			continue
		}
		if err != nil {
			issues = append(issues, dataPoolLinkError(link, pool, errDataPoolRowsUnreadable).Error())
			continue
		}
		if truncated {
			warnings = append(warnings, fmt.Sprintf("data source %q: replay reads only the first %d rows of the data pool %q", link.Name, len(rows), pool.Name))
		}
		resolved.DataSources[i] = dsl.DataSource{Name: link.Name, Type: "csv", InlineData: inlineData, Strategy: linkRowStrategy(link), FirstRowHeader: true, Columns: columns}
		uses = append(uses, LinkedDataPoolUse{Dataset: link.Name, PoolID: poolID, PoolName: pool.Name, RowCount: len(rows), Columns: columns, EmptyColumns: emptyDataPoolColumns(rows, pool.Columns), sampled: truncated})
	}
	if len(issues) == 0 {
		if err := validateLinkedDataPoolColumns(&resolved, uses); err != nil {
			issues = append(issues, err.Error())
		}
	}
	if len(issues) > 0 {
		return script, warnings, issues
	}
	return &resolved, warnings, nil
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
