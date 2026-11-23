package storage

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jasonczech/apexload/pkg/storage/schemacatalog"
)

// TableBrowser is the read-only admin view of the controller's own tables. It
// lists only tables that pkg/storage/schemacatalog assigns to a domain, never
// selects a value schemacatalog classifies as redacted or binary, accepts no
// SQL, and bounds every query: rows are paged by primary key (or by a capped
// offset), filters are equality on an indexed column, and pages are small.
//
// It is an optional extension, like BackendInfoProvider, so Store fakes need
// not implement it.
type TableBrowser interface {
	BrowseCatalog(ctx context.Context) (BrowseCatalog, error)
	BrowseTableRows(ctx context.Context, query BrowseRowsQuery) (BrowseRowsPage, error)
	BrowseTableRow(ctx context.Context, table, rowKey string) (BrowseRowDetail, error)
}

const (
	// BrowseMaxPageSize caps the rows one page returns.
	BrowseMaxPageSize = 200
	// BrowseDefaultPageSize is the page size when the caller asks for none.
	BrowseDefaultPageSize = 50
	// BrowseListCellChars cuts each value in a page of rows to this many
	// characters; the row detail returns up to BrowseDetailCellChars.
	BrowseListCellChars   = 2048
	BrowseDetailCellChars = 256 * 1024
	// BrowseMaxOffset is how far offset paging may go. Tables without a usable
	// primary key page by offset, and a deep offset still scans every row
	// before it, so past this the caller must filter.
	BrowseMaxOffset = 10000

	browsePagingKey    = "key"
	browsePagingOffset = "offset"

	// browseCatalogTTL bounds how long the table structure is cached. The
	// schema only changes when a controller release migrates it at startup.
	browseCatalogTTL = time.Minute
	// browseDefaultStatementTimeout applies on PostgreSQL when the caller's
	// context sets no deadline.
	browseDefaultStatementTimeout = 3 * time.Second
)

var (
	// ErrBrowseUnknownTable means the table does not exist or is not browsable.
	ErrBrowseUnknownTable = errors.New("unknown table")
	// ErrBrowseInvalidQuery wraps a rejected filter, cursor or row key.
	ErrBrowseInvalidQuery = errors.New("invalid browse query")
	// ErrBrowseRowNotFound means the row key names no row.
	ErrBrowseRowNotFound = errors.New("row not found")
	// ErrBrowseTimeout means the query ran past its deadline and was stopped.
	ErrBrowseTimeout = errors.New("browse query timed out")
	// ErrBrowseTooLarge means a page's values passed the query's MaxBytes.
	ErrBrowseTooLarge = errors.New("browse page is too large")
)

// BrowseCatalog lists the browsable tables.
type BrowseCatalog struct {
	Backend string        `json:"backend"`
	Tables  []BrowseTable `json:"tables"`
}

// BrowseTable describes one table.
type BrowseTable struct {
	Name       string         `json:"name"`
	Domain     string         `json:"domain"`
	Columns    []BrowseColumn `json:"columns"`
	PrimaryKey []string       `json:"primary_key"`
	// Paging is "key" when pages follow the primary key, or "offset" when the
	// table has no primary key the browser may expose.
	Paging string `json:"paging"`
	// EstimatedRows is PostgreSQL's planner estimate. SQLite keeps none, and
	// counting would scan the table on the controller's only connection.
	EstimatedRows *int64 `json:"estimated_rows,omitempty"`
}

// BrowseColumn describes one column.
type BrowseColumn struct {
	Name       string                    `json:"name"`
	Type       string                    `json:"type"`
	NotNull    bool                      `json:"not_null,omitempty"`
	Class      schemacatalog.ColumnClass `json:"class"`
	Filterable bool                      `json:"filterable,omitempty"`
	References *BrowseReference          `json:"references,omitempty"`
}

// BrowseReference is the table a column holds IDs of.
type BrowseReference struct {
	Table string `json:"table"`
	// Column is the referenced table's column the ID matches, when the
	// browser can open that row by filtering on it.
	Column string `json:"column,omitempty"`
	// Declared is true for a FOREIGN KEY; false for an ID the controller
	// maintains without a constraint, where the referenced row may be missing.
	Declared bool `json:"declared"`
}

// BrowseRowsQuery asks for one page of a table.
type BrowseRowsQuery struct {
	Table        string
	Cursor       string
	Limit        int
	FilterColumn string
	FilterValue  string
	Descending   bool
	// CellChars cuts each value to this many characters. Zero means
	// BrowseListCellChars; more than BrowseDetailCellChars is rejected.
	CellChars int
	// MaxBytes, when positive, stops the read with ErrBrowseTooLarge once the
	// values read for the page pass this many bytes, so a page of long values
	// cannot hold more in memory than the caller can use.
	MaxBytes int64
}

// BrowseCell is one value. Value is nil for NULL and for withheld values.
type BrowseCell struct {
	Value     *string `json:"value,omitempty"`
	Null      bool    `json:"null,omitempty"`
	Redacted  bool    `json:"redacted,omitempty"`
	Binary    bool    `json:"binary,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
	// Bytes is the stored size, given when the value is withheld or cut short.
	Bytes int64 `json:"bytes,omitempty"`
}

// BrowseRow is one row; Cells follow the page's Columns.
type BrowseRow struct {
	Key   string       `json:"key"`
	Cells []BrowseCell `json:"cells"`
}

// BrowseRowsPage is one page of rows.
type BrowseRowsPage struct {
	Table      string      `json:"table"`
	Columns    []string    `json:"columns"`
	Rows       []BrowseRow `json:"rows"`
	NextCursor string      `json:"next_cursor,omitempty"`
	HasMore    bool        `json:"has_more"`
}

// BrowseRowDetail is one row with longer values.
type BrowseRowDetail struct {
	Table   string    `json:"table"`
	Columns []string  `json:"columns"`
	Row     BrowseRow `json:"row"`
}

// browseTableShape is the cached structure of one table, with what the query
// builder needs beyond the public description.
type browseTableShape struct {
	BrowseTable
	columnIndex map[string]int
	// orderColumns order offset-paged tables (see offsetOrder), before the
	// row locator.
	orderColumns []string
}

type browseCatalogCache struct {
	mu       sync.Mutex
	loadedAt time.Time
	tables   []*browseTableShape
	byName   map[string]*browseTableShape
}

// BrowseCatalog lists every browsable table with its columns and classes.
func (s *sqlStore) BrowseCatalog(ctx context.Context) (BrowseCatalog, error) {
	tables, _, err := s.browseShapes(ctx)
	if err != nil {
		return BrowseCatalog{}, err
	}
	estimates := map[string]int64{}
	if s.db.dialect == storeDialectPostgres {
		estimates, err = s.browsePostgresEstimates(ctx)
		if err != nil {
			return BrowseCatalog{}, browseError(ctx, err)
		}
	}
	out := BrowseCatalog{Backend: s.backend.Type, Tables: make([]BrowseTable, 0, len(tables))}
	for _, shape := range tables {
		table := shape.BrowseTable
		table.Columns = append([]BrowseColumn(nil), shape.Columns...)
		table.PrimaryKey = append([]string(nil), shape.PrimaryKey...)
		if estimate, ok := estimates[table.Name]; ok {
			value := estimate
			table.EstimatedRows = &value
		}
		out.Tables = append(out.Tables, table)
	}
	return out, nil
}

// BrowseTableRows returns one page of a table.
func (s *sqlStore) BrowseTableRows(ctx context.Context, query BrowseRowsQuery) (BrowseRowsPage, error) {
	shape, err := s.browseShape(ctx, query.Table)
	if err != nil {
		return BrowseRowsPage{}, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = BrowseDefaultPageSize
	}
	if limit > BrowseMaxPageSize {
		return BrowseRowsPage{}, fmt.Errorf("%w: limit may be at most %d", ErrBrowseInvalidQuery, BrowseMaxPageSize)
	}
	cellChars := query.CellChars
	if cellChars <= 0 {
		cellChars = BrowseListCellChars
	}
	if cellChars > BrowseDetailCellChars {
		return BrowseRowsPage{}, fmt.Errorf("%w: values may be read up to %d characters", ErrBrowseInvalidQuery, BrowseDetailCellChars)
	}
	filter, err := shape.browseFilter(query.FilterColumn, query.FilterValue)
	if err != nil {
		return BrowseRowsPage{}, err
	}
	position, err := decodeBrowsePosition(query.Cursor)
	if err != nil {
		return BrowseRowsPage{}, err
	}
	plan := browsePlan{
		shape: shape, dialect: s.db.dialect, filter: filter, descending: query.Descending,
		cellChars: cellChars, limit: limit + 1, maxBytes: query.MaxBytes,
	}
	switch shape.Paging {
	case browsePagingKey:
		nullKeyCursor := len(position.Key) == 1 && position.Key[0] == nil
		if position.Offset != nil && !nullKeyCursor {
			return BrowseRowsPage{}, fmt.Errorf("%w: cursor does not belong to this table", ErrBrowseInvalidQuery)
		}
		switch {
		case nullKeyCursor:
			// SQLite allows NULL in a TEXT primary key, more than once, and
			// sorts it lowest. Keys cannot tell NULL rows apart, so a page
			// that ends among them carries how many NULL rows have been
			// shown; they are read in rowid order.
			plan.nullRegion = true
			if position.Offset != nil {
				plan.offset = *position.Offset
				plan.nullsSeen = *position.Offset
			}
			if plan.offset > BrowseMaxOffset {
				return BrowseRowsPage{}, fmt.Errorf("%w: too many rows have a NULL key", ErrBrowseInvalidQuery)
			}
		case position.Key != nil:
			if plan.after, err = shape.typedKey(position.Key); err != nil {
				return BrowseRowsPage{}, err
			}
		}
	default:
		if position.Key != nil {
			return BrowseRowsPage{}, fmt.Errorf("%w: cursor does not belong to this table", ErrBrowseInvalidQuery)
		}
		if position.Offset != nil {
			plan.offset = *position.Offset
		}
		if plan.offset > BrowseMaxOffset {
			return BrowseRowsPage{}, fmt.Errorf("%w: offset paging stops after %d rows; filter the table to see more", ErrBrowseInvalidQuery, BrowseMaxOffset)
		}
	}
	rows, err := s.browseRun(ctx, plan)
	if err != nil {
		return BrowseRowsPage{}, err
	}
	page := BrowseRowsPage{Table: shape.Name, Columns: shape.columnNames(), Rows: []BrowseRow{}}
	nullsSeen := plan.nullsSeen
	if len(rows) > limit {
		rows = rows[:limit]
		page.HasMore = true
	}
	for index, row := range rows {
		key := browsePosition{}
		if shape.Paging == browsePagingKey {
			key.Key = row.key
			if len(row.key) == 1 && row.key[0] == nil {
				nullsSeen++
			}
		} else {
			offset := plan.offset + index
			key = browsePosition{Offset: &offset, FilterColumn: query.FilterColumn, FilterValue: query.FilterValue, Descending: query.Descending}
		}
		page.Rows = append(page.Rows, BrowseRow{Key: key.encode(), Cells: row.cells})
	}
	if page.HasMore && len(rows) > 0 {
		next := browsePosition{}
		if shape.Paging == browsePagingKey {
			next.Key = rows[len(rows)-1].key
			if len(next.Key) == 1 && next.Key[0] == nil {
				next.Offset = &nullsSeen
			}
		} else {
			offset := plan.offset + len(rows)
			next.Offset = &offset
		}
		page.NextCursor = next.encode()
	}
	return page, nil
}

// BrowseTableRow returns the row a page's row key names, with values up to
// BrowseDetailCellChars long.
func (s *sqlStore) BrowseTableRow(ctx context.Context, table, rowKey string) (BrowseRowDetail, error) {
	shape, err := s.browseShape(ctx, table)
	if err != nil {
		return BrowseRowDetail{}, err
	}
	position, err := decodeBrowsePosition(rowKey)
	if err != nil {
		return BrowseRowDetail{}, err
	}
	plan := browsePlan{shape: shape, dialect: s.db.dialect, cellChars: BrowseDetailCellChars, limit: 1}
	switch {
	case shape.Paging == browsePagingKey && position.Key != nil:
		if plan.equal, err = shape.typedKey(position.Key); err != nil {
			return BrowseRowDetail{}, err
		}
	case shape.Paging == browsePagingOffset && position.Offset != nil:
		if plan.filter, err = shape.browseFilter(position.FilterColumn, position.FilterValue); err != nil {
			return BrowseRowDetail{}, err
		}
		plan.descending = position.Descending
		plan.offset = *position.Offset
		if plan.offset > BrowseMaxOffset {
			return BrowseRowDetail{}, fmt.Errorf("%w: offset paging stops after %d rows", ErrBrowseInvalidQuery, BrowseMaxOffset)
		}
	default:
		return BrowseRowDetail{}, fmt.Errorf("%w: row key does not belong to this table", ErrBrowseInvalidQuery)
	}
	rows, err := s.browseRun(ctx, plan)
	if err != nil {
		return BrowseRowDetail{}, err
	}
	if len(rows) == 0 {
		return BrowseRowDetail{}, ErrBrowseRowNotFound
	}
	return BrowseRowDetail{
		Table: shape.Name, Columns: shape.columnNames(),
		Row: BrowseRow{Key: rowKey, Cells: rows[0].cells},
	}, nil
}

func (s *sqlStore) browseShape(ctx context.Context, table string) (*browseTableShape, error) {
	_, byName, err := s.browseShapes(ctx)
	if err != nil {
		return nil, err
	}
	shape, ok := byName[strings.TrimSpace(table)]
	if !ok {
		return nil, ErrBrowseUnknownTable
	}
	return shape, nil
}

func (s *sqlStore) browseShapes(ctx context.Context) ([]*browseTableShape, map[string]*browseTableShape, error) {
	if s == nil || s.db == nil {
		return nil, nil, fmt.Errorf("storage is not initialized")
	}
	cache := &s.browse
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.byName != nil && time.Since(cache.loadedAt) < browseCatalogTTL {
		return cache.tables, cache.byName, nil
	}
	raw, err := s.loadBrowseSchema(ctx)
	if err != nil {
		return nil, nil, browseError(ctx, err)
	}
	tables, byName := buildBrowseShapes(raw)
	cache.tables, cache.byName, cache.loadedAt = tables, byName, time.Now()
	return tables, byName, nil
}

// browseRawSchema is the live catalog as either backend reports it.
type browseRawSchema struct {
	columns     map[string][]browseRawColumn
	primaryKeys map[string][]string
	foreignKeys map[string]map[string]browseRawForeignKey
	// indexes maps table → index name → ordered column names ("" for an
	// expression), partial indexes excluded.
	indexes map[string]map[string][]string
}

type browseRawColumn struct {
	name, typ string
	notNull   bool
}

type browseRawForeignKey struct{ parent, parentColumn string }

func (s *sqlStore) loadBrowseSchema(ctx context.Context) (browseRawSchema, error) {
	if s.db.dialect == storeDialectPostgres {
		return s.loadBrowsePostgresSchema(ctx)
	}
	return s.loadBrowseSQLiteSchema(ctx)
}

func newBrowseRawSchema() browseRawSchema {
	return browseRawSchema{
		columns:     map[string][]browseRawColumn{},
		primaryKeys: map[string][]string{},
		foreignKeys: map[string]map[string]browseRawForeignKey{},
		indexes:     map[string]map[string][]string{},
	}
}

func (raw browseRawSchema) addForeignKey(table, column, parent, parentColumn string) {
	if raw.foreignKeys[table] == nil {
		raw.foreignKeys[table] = map[string]browseRawForeignKey{}
	}
	raw.foreignKeys[table][column] = browseRawForeignKey{parent: parent, parentColumn: parentColumn}
}

func (raw browseRawSchema) addIndexColumn(table, index, column string) {
	if raw.indexes[table] == nil {
		raw.indexes[table] = map[string][]string{}
	}
	raw.indexes[table][index] = append(raw.indexes[table][index], column)
}

// Each catalog read is one statement whose rows are drained and closed before
// the next starts: SQLite runs on a single connection.
func (s *sqlStore) loadBrowseSQLiteSchema(ctx context.Context) (browseRawSchema, error) {
	raw := newBrowseRawSchema()
	pkPositions := map[string]map[int]string{}
	err := s.browseScan(ctx, `SELECT m.name, p.name, p.type, p."notnull", p.pk
		FROM sqlite_master AS m JOIN pragma_table_info(m.name) AS p
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
		ORDER BY m.name, p.cid`, nil, func(rows *sql.Rows) error {
		var table string
		var column browseRawColumn
		var pk int
		if err := rows.Scan(&table, &column.name, &column.typ, &column.notNull, &pk); err != nil {
			return err
		}
		raw.columns[table] = append(raw.columns[table], column)
		if pk > 0 {
			if pkPositions[table] == nil {
				pkPositions[table] = map[int]string{}
			}
			pkPositions[table][pk] = column.name
		}
		return nil
	})
	if err != nil {
		return raw, err
	}
	for table, positions := range pkPositions {
		for position := 1; position <= len(positions); position++ {
			raw.primaryKeys[table] = append(raw.primaryKeys[table], positions[position])
		}
	}
	// A composite FOREIGN KEY is not a link to one row by one column, so only
	// single-column keys are kept.
	err = s.browseScan(ctx, `SELECT m.name, f."from", f."table", COALESCE(f."to", '')
		FROM sqlite_master AS m JOIN pragma_foreign_key_list(m.name) AS f
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
			AND (SELECT COUNT(*) FROM pragma_foreign_key_list(m.name) AS g WHERE g.id = f.id) = 1`, nil, func(rows *sql.Rows) error {
		var table, column, parent, parentColumn string
		if err := rows.Scan(&table, &column, &parent, &parentColumn); err != nil {
			return err
		}
		raw.addForeignKey(table, column, parent, parentColumn)
		return nil
	})
	if err != nil {
		return raw, err
	}
	err = s.browseScan(ctx, `SELECT m.name, il.name, COALESCE(ii.name, '')
		FROM sqlite_master AS m JOIN pragma_index_list(m.name) AS il JOIN pragma_index_info(il.name) AS ii
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND il.partial = 0
		ORDER BY m.name, il.name, ii.seqno`, nil, func(rows *sql.Rows) error {
		var table, index, column string
		if err := rows.Scan(&table, &index, &column); err != nil {
			return err
		}
		raw.addIndexColumn(table, index, column)
		return nil
	})
	return raw, err
}

func (s *sqlStore) loadBrowsePostgresSchema(ctx context.Context) (browseRawSchema, error) {
	raw := newBrowseRawSchema()
	err := s.browseScan(ctx, `SELECT c.table_name, c.column_name, c.udt_name, c.is_nullable = 'NO'
		FROM information_schema.columns AS c
		JOIN information_schema.tables AS t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = current_schema() AND t.table_type = 'BASE TABLE'
		ORDER BY c.table_name, c.ordinal_position`, nil, func(rows *sql.Rows) error {
		var table string
		var column browseRawColumn
		if err := rows.Scan(&table, &column.name, &column.typ, &column.notNull); err != nil {
			return err
		}
		raw.columns[table] = append(raw.columns[table], column)
		return nil
	})
	if err != nil {
		return raw, err
	}
	err = s.browseScan(ctx, `SELECT cl.relname, a.attname
		FROM pg_constraint AS con
		JOIN pg_class AS cl ON cl.oid = con.conrelid
		JOIN pg_namespace AS n ON n.oid = cl.relnamespace
		CROSS JOIN LATERAL unnest(con.conkey) WITH ORDINALITY AS k(attnum, ord)
		JOIN pg_attribute AS a ON a.attrelid = cl.oid AND a.attnum = k.attnum
		WHERE con.contype = 'p' AND n.nspname = current_schema()
		ORDER BY cl.relname, k.ord`, nil, func(rows *sql.Rows) error {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			return err
		}
		raw.primaryKeys[table] = append(raw.primaryKeys[table], column)
		return nil
	})
	if err != nil {
		return raw, err
	}
	err = s.browseScan(ctx, `SELECT cl.relname, a.attname, pcl.relname, pa.attname
		FROM pg_constraint AS con
		JOIN pg_class AS cl ON cl.oid = con.conrelid
		JOIN pg_class AS pcl ON pcl.oid = con.confrelid
		JOIN pg_namespace AS n ON n.oid = cl.relnamespace
		JOIN pg_attribute AS a ON a.attrelid = cl.oid AND a.attnum = con.conkey[1]
		JOIN pg_attribute AS pa ON pa.attrelid = pcl.oid AND pa.attnum = con.confkey[1]
		WHERE con.contype = 'f' AND n.nspname = current_schema() AND array_length(con.conkey, 1) = 1`, nil, func(rows *sql.Rows) error {
		var table, column, parent, parentColumn string
		if err := rows.Scan(&table, &column, &parent, &parentColumn); err != nil {
			return err
		}
		raw.addForeignKey(table, column, parent, parentColumn)
		return nil
	})
	if err != nil {
		return raw, err
	}
	err = s.browseScan(ctx, `SELECT t.relname, i.relname, COALESCE(a.attname, '')
		FROM pg_index AS ix
		JOIN pg_class AS t ON t.oid = ix.indrelid
		JOIN pg_class AS i ON i.oid = ix.indexrelid
		JOIN pg_namespace AS n ON n.oid = t.relnamespace
		CROSS JOIN LATERAL unnest(ix.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord)
		LEFT JOIN pg_attribute AS a ON a.attrelid = t.oid AND a.attnum = k.attnum
		WHERE n.nspname = current_schema() AND ix.indpred IS NULL
		ORDER BY t.relname, i.relname, k.ord`, nil, func(rows *sql.Rows) error {
		var table, index, column string
		if err := rows.Scan(&table, &index, &column); err != nil {
			return err
		}
		raw.addIndexColumn(table, index, column)
		return nil
	})
	return raw, err
}

func (s *sqlStore) browsePostgresEstimates(ctx context.Context) (map[string]int64, error) {
	estimates := map[string]int64{}
	// A TimescaleDB hypertable keeps its rows in chunk tables that inherit
	// from it, so their estimates are added to the parent's.
	err := s.browseScan(ctx, `SELECT c.relname, c.reltuples::bigint,
			COALESCE(SUM(GREATEST(ch.reltuples, 0)), 0)::bigint, COUNT(ch.oid)
		FROM pg_class AS c JOIN pg_namespace AS n ON n.oid = c.relnamespace
		LEFT JOIN pg_inherits AS i ON i.inhparent = c.oid
		LEFT JOIN pg_class AS ch ON ch.oid = i.inhrelid
		WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p')
		GROUP BY c.oid, c.relname, c.reltuples`, nil, func(rows *sql.Rows) error {
		var table string
		var own, children, childCount int64
		if err := rows.Scan(&table, &own, &children, &childCount); err != nil {
			return err
		}
		// -1 means the table has never been analyzed.
		if own < 0 && childCount == 0 {
			return nil
		}
		estimates[table] = max(own, 0) + children
		return nil
	})
	return estimates, err
}

func buildBrowseShapes(raw browseRawSchema) ([]*browseTableShape, map[string]*browseTableShape) {
	byName := map[string]*browseTableShape{}
	tables := []*browseTableShape{}
	for _, domain := range schemacatalog.Domains {
		for _, name := range domain.Tables {
			columns, ok := raw.columns[name]
			if !ok || len(columns) == 0 {
				continue
			}
			shape := &browseTableShape{
				BrowseTable: BrowseTable{Name: name, Domain: domain.Title, PrimaryKey: append([]string(nil), raw.primaryKeys[name]...)},
				columnIndex: map[string]int{},
			}
			leading := map[string]bool{}
			for _, indexColumns := range raw.indexes[name] {
				if len(indexColumns) > 0 && indexColumns[0] != "" {
					leading[indexColumns[0]] = true
				}
			}
			if len(shape.PrimaryKey) > 0 {
				leading[shape.PrimaryKey[0]] = true
			}
			for _, column := range columns {
				class := schemacatalog.ClassifyColumn(name, column.name, column.typ)
				browseColumn := BrowseColumn{
					Name: column.name, Type: strings.ToUpper(column.typ), NotNull: column.notNull, Class: class,
					Filterable: leading[column.name] && class == schemacatalog.ColumnVisible && browseFilterKind(column.typ) != "",
				}
				shape.columnIndex[column.name] = len(shape.Columns)
				shape.Columns = append(shape.Columns, browseColumn)
			}
			shape.Paging = browsePagingKey
			if len(shape.PrimaryKey) == 0 {
				shape.Paging = browsePagingOffset
			}
			for _, key := range shape.PrimaryKey {
				index, ok := shape.columnIndex[key]
				if !ok || shape.Columns[index].Class != schemacatalog.ColumnVisible || browseFilterKind(shape.Columns[index].Type) == "" {
					shape.Paging = browsePagingOffset
				}
			}
			if shape.Paging == browsePagingOffset {
				shape.orderColumns = shape.offsetOrder(raw.indexes[name])
			}
			byName[name] = shape
			tables = append(tables, shape)
		}
	}
	for _, shape := range tables {
		for index := range shape.Columns {
			shape.Columns[index].References = browseReference(raw, byName, shape.Name, shape.Columns[index].Name)
		}
	}
	return tables, byName
}

// offsetOrder is the order an offset-paged table is read in, before the row
// locator that breaks ties. It uses only visible columns, so a redacted key is
// neither read nor allowed to decide the order: the visible key columns, or
// for a table without a key, the alphabetically first index whose columns are
// all visible.
func (shape *browseTableShape) offsetOrder(indexes map[string][]string) []string {
	visible := func(column string) bool {
		index, ok := shape.columnIndex[column]
		return ok && shape.Columns[index].Class == schemacatalog.ColumnVisible
	}
	if len(shape.PrimaryKey) > 0 {
		var order []string
		for _, key := range shape.PrimaryKey {
			if visible(key) {
				order = append(order, key)
			}
		}
		return order
	}
	names := make([]string, 0, len(indexes))
	for name := range indexes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		usable := len(indexes[name]) > 0
		for _, column := range indexes[name] {
			if !visible(column) {
				usable = false
			}
		}
		if usable {
			return append([]string(nil), indexes[name]...)
		}
	}
	return nil
}

func browseReference(raw browseRawSchema, byName map[string]*browseTableShape, table, column string) *BrowseReference {
	parent, declared, parentColumn := "", false, ""
	if fk, ok := raw.foreignKeys[table][column]; ok {
		parent, declared, parentColumn = fk.parent, true, fk.parentColumn
	} else if logical, ok := schemacatalog.LogicalRefs[schemacatalog.ColumnRef{Table: table, Column: column}]; ok {
		parent = logical
	} else if hub, ok := schemacatalog.HubColumns[column]; ok && hub != table {
		parent = hub
	}
	if parent == "" {
		return nil
	}
	reference := &BrowseReference{Table: parent, Declared: declared}
	target, ok := byName[parent]
	if !ok {
		return reference
	}
	if parentColumn == "" && len(target.PrimaryKey) == 1 {
		parentColumn = target.PrimaryKey[0]
	}
	if index, ok := target.columnIndex[parentColumn]; ok && target.Columns[index].Filterable {
		reference.Column = parentColumn
	}
	return reference
}

// browseFilterKind is "text" or "integer" for column types an equality filter
// can bind, and "" for every other type.
func browseFilterKind(declaredType string) string {
	typ := strings.ToUpper(strings.TrimSpace(declaredType))
	switch {
	case strings.Contains(typ, "CHAR"), strings.Contains(typ, "TEXT"), strings.Contains(typ, "CLOB"), typ == "NAME":
		return "text"
	case typ == "INTEGER", typ == "BIGINT", typ == "INT", typ == "SMALLINT", typ == "INT2", typ == "INT4", typ == "INT8":
		return "integer"
	}
	return ""
}

func (shape *browseTableShape) columnNames() []string {
	names := make([]string, len(shape.Columns))
	for index, column := range shape.Columns {
		names[index] = column.Name
	}
	return names
}

type browseFilterClause struct {
	column string
	value  any
}

func (shape *browseTableShape) browseFilter(column, value string) (*browseFilterClause, error) {
	column = strings.TrimSpace(column)
	if column == "" {
		return nil, nil
	}
	index, ok := shape.columnIndex[column]
	if !ok {
		return nil, fmt.Errorf("%w: %s has no column %q", ErrBrowseInvalidQuery, shape.Name, column)
	}
	if !shape.Columns[index].Filterable {
		return nil, fmt.Errorf("%w: %s.%s cannot be filtered; filter on an indexed text or integer column", ErrBrowseInvalidQuery, shape.Name, column)
	}
	typed, err := browseTypedValue(shape.Columns[index], value)
	if err != nil {
		return nil, err
	}
	return &browseFilterClause{column: column, value: typed}, nil
}

func (shape *browseTableShape) typedKey(values []*string) ([]any, error) {
	if len(values) != len(shape.PrimaryKey) {
		return nil, fmt.Errorf("%w: key does not match the primary key of %s", ErrBrowseInvalidQuery, shape.Name)
	}
	out := make([]any, len(values))
	for position, name := range shape.PrimaryKey {
		if values[position] == nil {
			return nil, fmt.Errorf("%w: this row's primary key is NULL, so it cannot be opened by key", ErrBrowseInvalidQuery)
		}
		typed, err := browseTypedValue(shape.Columns[shape.columnIndex[name]], *values[position])
		if err != nil {
			return nil, err
		}
		out[position] = typed
	}
	return out, nil
}

func browseTypedValue(column BrowseColumn, value string) (any, error) {
	if browseFilterKind(column.Type) == "integer" {
		parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: %s holds whole numbers", ErrBrowseInvalidQuery, column.Name)
		}
		return parsed, nil
	}
	return value, nil
}

// browsePosition is the decoded form of a page cursor or a row key. Key-paged
// tables carry primary key values; offset-paged ones carry the row's offset
// and, in a row key, the filter and order that offset counts under.
type browsePosition struct {
	// Key holds primary key values; null is a NULL value, which SQLite allows
	// in a primary key that is not an INTEGER PRIMARY KEY.
	Key          []*string `json:"k,omitempty"`
	Offset       *int      `json:"o,omitempty"`
	FilterColumn string    `json:"f,omitempty"`
	FilterValue  string    `json:"v,omitempty"`
	Descending   bool      `json:"d,omitempty"`
}

func (p browsePosition) encode() string {
	payload, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeBrowsePosition(value string) (browsePosition, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return browsePosition{}, nil
	}
	if len(value) > 16384 {
		return browsePosition{}, fmt.Errorf("%w: cursor is too long", ErrBrowseInvalidQuery)
	}
	payload, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return browsePosition{}, fmt.Errorf("%w: cursor is not valid", ErrBrowseInvalidQuery)
	}
	var position browsePosition
	if err := json.Unmarshal(payload, &position); err != nil {
		return browsePosition{}, fmt.Errorf("%w: cursor is not valid", ErrBrowseInvalidQuery)
	}
	nullKey := len(position.Key) == 1 && position.Key[0] == nil
	if position.Offset != nil && (*position.Offset < 0 || (position.Key != nil && !nullKey)) {
		return browsePosition{}, fmt.Errorf("%w: cursor is not valid", ErrBrowseInvalidQuery)
	}
	return position, nil
}

// browsePlan is one bounded SELECT.
type browsePlan struct {
	shape   *browseTableShape
	dialect storeDialect
	filter  *browseFilterClause
	after   []any // key paging: rows after (or before, descending) this key
	// nullRegion continues key paging among rows whose single-column key is
	// NULL (SQLite only). Going up they come first, so the query reads the
	// whole ordered table from offset nullsSeen; going down they come last,
	// so it reads only the NULL rows from that offset.
	nullRegion bool
	nullsSeen  int
	equal      []any // row detail: the row with this key
	offset     int
	descending bool
	cellChars  int
	limit      int
	// maxBytes, when positive, bounds the value bytes the read may hold.
	maxBytes int64
}

type browseResultRow struct {
	key   []*string // nil entries are NULL key values
	cells []BrowseCell
}

func browseQuoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// sql builds the statement. Identifiers come from the live catalog and are
// quoted; values are always bound. Redacted and binary columns select only
// their size, so their values are never read out of the database.
func (plan browsePlan) sql() (string, []any) {
	shape := plan.shape
	postgres := plan.dialect == storeDialectPostgres
	asText := func(expression string) string {
		if postgres {
			return expression + "::text"
		}
		return "CAST(" + expression + " AS TEXT)"
	}
	prefix := func(expression string) string {
		if postgres {
			return fmt.Sprintf("left(%s, %d)", asText(expression), plan.cellChars)
		}
		return fmt.Sprintf("substr(%s, 1, %d)", asText(expression), plan.cellChars)
	}
	size := func(expression string, binary bool) string {
		if postgres {
			if binary {
				return "octet_length(" + expression + ")"
			}
			return "octet_length(" + asText(expression) + ")"
		}
		return "length(CAST(" + expression + " AS BLOB))"
	}
	// Every output column gets an alias of its own. Unaliased, PostgreSQL
	// names "id"::text after the column, and ORDER BY "id" then sorts by that
	// text output instead of the column: integer keys page as 1, 10, 11, 2.
	var selects []string
	var args []any
	if shape.Paging == browsePagingKey {
		// Key paging needs the key values. An offset-paged table may have a
		// redacted key, which is never selected.
		for index, key := range shape.PrimaryKey {
			selects = append(selects, fmt.Sprintf(`%s AS "__browse_k%d"`, asText(browseQuoteIdentifier(key)), index))
		}
	}
	for _, column := range shape.Columns {
		quoted := browseQuoteIdentifier(column.Name)
		binary := strings.Contains(column.Type, "BYTEA") || strings.Contains(column.Type, "BLOB")
		switch column.Class {
		case schemacatalog.ColumnVisible:
			selects = append(selects, prefix(quoted))
		case schemacatalog.ColumnConditional:
			rule := schemacatalog.ConditionalColumns[schemacatalog.ColumnRef{Table: shape.Name, Column: column.Name}]
			keyColumn := browseQuoteIdentifier(rule.KeyColumn)
			var conditions []string
			if len(rule.VisibleKeys) > 0 {
				conditions = append(conditions, keyColumn+" IN ("+strings.TrimSuffix(strings.Repeat("?, ", len(rule.VisibleKeys)), ", ")+")")
				for _, key := range rule.VisibleKeys {
					args = append(args, key)
				}
			}
			for _, visiblePrefix := range rule.VisiblePrefixes {
				// substr, not LIKE: the prefixes contain LIKE wildcards.
				conditions = append(conditions, fmt.Sprintf("substr(%s, 1, %d) = ?", keyColumn, len(visiblePrefix)))
				args = append(args, visiblePrefix)
			}
			if _, ok := shape.columnIndex[rule.KeyColumn]; !ok || len(conditions) == 0 {
				selects = append(selects, "NULL")
				break
			}
			selects = append(selects, fmt.Sprintf("CASE WHEN %s THEN %s END", strings.Join(conditions, " OR "), prefix(quoted)))
		default:
			selects = append(selects, "NULL")
		}
		selects = append(selects, size(quoted, binary))
	}
	for index := range selects {
		if !strings.Contains(selects[index], ` AS "__browse_k`) {
			selects[index] = fmt.Sprintf(`%s AS "__browse_c%d"`, selects[index], index)
		}
	}
	query := "SELECT " + strings.Join(selects, ", ") + " FROM " + browseQuoteIdentifier(shape.Name)
	var where []string
	if plan.filter != nil {
		where = append(where, browseQuoteIdentifier(plan.filter.column)+" = ?")
		args = append(args, plan.filter.value)
	}
	keyList := func() string {
		quoted := make([]string, len(shape.PrimaryKey))
		for index, key := range shape.PrimaryKey {
			quoted[index] = browseQuoteIdentifier(key)
		}
		if len(quoted) == 1 {
			return quoted[0]
		}
		return "(" + strings.Join(quoted, ", ") + ")"
	}
	keyValues := func(values []any) string {
		if len(values) == 1 {
			return "?"
		}
		return "(" + strings.TrimSuffix(strings.Repeat("?, ", len(values)), ", ") + ")"
	}
	if plan.after != nil {
		operator := " > "
		if plan.descending {
			operator = " < "
		}
		condition := keyList() + operator + keyValues(plan.after)
		if plan.descending && len(shape.PrimaryKey) == 1 && !postgres {
			// SQLite allows a NULL in a TEXT primary key and sorts it lowest,
			// so going down, NULL keys come after every value.
			condition = "(" + condition + " OR " + keyList() + " IS NULL)"
		}
		where = append(where, condition)
		args = append(args, plan.after...)
	}
	if plan.nullRegion && plan.descending {
		where = append(where, browseQuoteIdentifier(shape.PrimaryKey[0])+" IS NULL")
	}
	if plan.equal != nil {
		where = append(where, keyList()+" = "+keyValues(plan.equal))
		args = append(args, plan.equal...)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	order := shape.PrimaryKey
	if shape.Paging == browsePagingKey && len(order) == 1 && !postgres {
		// rowid orders the NULL keys SQLite allows among themselves.
		order = append(append([]string(nil), order...), "")
	}
	if shape.Paging == browsePagingOffset {
		// "" stands for the row locator: rowid on SQLite, ctid on PostgreSQL.
		order = append(append([]string(nil), shape.orderColumns...), "")
	}
	direction := ""
	if plan.descending {
		direction = " DESC"
	}
	var orderBy []string
	for _, column := range order {
		switch {
		case column != "":
			orderBy = append(orderBy, browseQuoteIdentifier(column)+direction)
		case postgres:
			orderBy = append(orderBy, "ctid"+direction)
		default:
			orderBy = append(orderBy, "rowid"+direction)
		}
	}
	query += " ORDER BY " + strings.Join(orderBy, ", ") + " LIMIT ?"
	args = append(args, plan.limit)
	if plan.offset > 0 {
		query += " OFFSET ?"
		args = append(args, plan.offset)
	}
	return query, args
}

func (s *sqlStore) browseRun(ctx context.Context, plan browsePlan) ([]browseResultRow, error) {
	query, args := plan.sql()
	shape := plan.shape
	keys := 0
	if shape.Paging == browsePagingKey {
		keys = len(shape.PrimaryKey)
	}
	var out []browseResultRow
	var held int64
	err := s.browseScan(ctx, query, args, func(rows *sql.Rows) error {
		keyValues := make([]sql.NullString, keys)
		values := make([]sql.NullString, len(shape.Columns))
		sizes := make([]sql.NullInt64, len(shape.Columns))
		targets := make([]any, 0, keys+2*len(shape.Columns))
		for index := range keyValues {
			targets = append(targets, &keyValues[index])
		}
		for index := range shape.Columns {
			targets = append(targets, &values[index], &sizes[index])
		}
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		row := browseResultRow{cells: make([]BrowseCell, len(shape.Columns))}
		if keys > 0 {
			row.key = make([]*string, keys)
			for index, value := range keyValues {
				if value.Valid {
					text := value.String
					row.key[index] = &text
				}
			}
		}
		for index, column := range shape.Columns {
			row.cells[index] = browseCell(column, values[index], sizes[index])
			if row.cells[index].Value != nil {
				held += int64(len(*row.cells[index].Value))
			}
		}
		if plan.maxBytes > 0 && held > plan.maxBytes {
			return ErrBrowseTooLarge
		}
		out = append(out, row)
		return nil
	})
	if errors.Is(err, ErrBrowseTooLarge) {
		return nil, err
	}
	if err != nil {
		return nil, browseError(ctx, err)
	}
	return out, nil
}

func browseCell(column BrowseColumn, value sql.NullString, size sql.NullInt64) BrowseCell {
	if !size.Valid {
		return BrowseCell{Null: true}
	}
	switch {
	case column.Class == schemacatalog.ColumnBinary:
		return BrowseCell{Binary: true, Bytes: size.Int64}
	case !value.Valid:
		// A visible column always selects its value; a missing one with a
		// size is withheld, either by class or by a row-level rule.
		return BrowseCell{Redacted: true, Bytes: size.Int64}
	}
	text := value.String
	cell := BrowseCell{Value: &text}
	if int64(len(text)) < size.Int64 {
		cell.Truncated = true
		cell.Bytes = size.Int64
	}
	return cell
}

// browseScan runs one read and drains it before returning. On PostgreSQL the
// read runs in a READ ONLY transaction with a statement timeout taken from the
// context deadline, so the server stops it even if the client goes away.
func (s *sqlStore) browseScan(ctx context.Context, query string, args []any, scan func(*sql.Rows) error) error {
	if s.db.dialect != storeDialectPostgres {
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		return drainBrowseRows(rows, scan)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	timeout := browseDefaultStatementTimeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = time.Until(deadline)
	}
	if timeout < time.Millisecond {
		return context.DeadlineExceeded
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", timeout.Milliseconds())); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	return drainBrowseRows(rows, scan)
}

func drainBrowseRows(rows *sql.Rows, scan func(*sql.Rows) error) error {
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

// browseError reports a stopped query as ErrBrowseTimeout: the context ran out
// or was cancelled (SQLite interrupts the statement), or PostgreSQL cancelled
// it (57014).
func browseError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return fmt.Errorf("%w: %v", ErrBrowseTimeout, err)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" {
		return fmt.Errorf("%w: %v", ErrBrowseTimeout, err)
	}
	return err
}
