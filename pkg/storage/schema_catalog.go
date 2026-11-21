package storage

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// SchemaCatalog is a dialect-neutral snapshot of the live database schema: what
// the database itself reports after migrations ran, not what the DDL source
// says. The schema lint reads it to check index coverage, keys and dialect
// parity, and boot-time convergence checks can compare it against the declared
// schema without issuing DDL. LoadSchemaCatalog reads it inside one read-only
// transaction (REPEATABLE READ on PostgreSQL), so every statement sees the
// same schema state.
//
// Names are reported as the database stores them. Column types keep each
// dialect's own spelling (SQLite's declared type, PostgreSQL's
// information_schema data_type); callers that compare dialects normalise them.
type SchemaCatalog struct {
	Dialect string
	Tables  map[string]*CatalogTable
}

// CatalogTable is one base table of the catalog.
type CatalogTable struct {
	Name    string
	Columns []CatalogColumn
	// PrimaryKey lists the primary-key columns in key order; empty when the
	// table has no declared primary key.
	PrimaryKey  []string
	ForeignKeys []CatalogForeignKey
	Indexes     []CatalogIndex
	Triggers    []string
}

// CatalogColumn is one column in table order.
type CatalogColumn struct {
	Name     string
	Type     string
	Nullable bool
	// Default is the default expression as the database reports it; HasDefault
	// distinguishes "no default" from an empty-string default.
	Default    string
	HasDefault bool
	// PrimaryKeyPosition is the 1-based position in the primary key, 0 when the
	// column is not part of it.
	PrimaryKeyPosition int
}

// CatalogForeignKey is one (possibly composite) foreign key.
type CatalogForeignKey struct {
	// Name is the constraint name; SQLite foreign keys are unnamed.
	Name          string
	Columns       []string
	ParentTable   string
	ParentColumns []string
	// OnDelete is the normalised delete action: NO ACTION, RESTRICT, CASCADE,
	// SET NULL or SET DEFAULT.
	OnDelete string
}

// Index origins: an explicit CREATE INDEX, or the index backing a primary key
// or a UNIQUE constraint written in the table definition.
const (
	CatalogIndexOriginCreateIndex = "index"
	CatalogIndexOriginPrimaryKey  = "primary_key"
	CatalogIndexOriginUnique      = "unique_constraint"
)

// CatalogIndex is one index. Columns holds the key columns in order; an
// expression key is reported as an empty string in its position. Descending
// and Expressions run parallel to Columns.
type CatalogIndex struct {
	Name    string
	Columns []string
	// Descending marks a key sorted DESC.
	Descending []bool
	// Expressions holds the text of each expression key ("" for a column key)
	// in the dialect's own spelling: SQLite's source text, PostgreSQL's
	// deparsed pg_get_indexdef form. The two are not comparable verbatim.
	Expressions []string
	Unique      bool
	Partial     bool
	Expression  bool
	// Predicate is the partial-index WHERE clause in the dialect's own text.
	Predicate string
	Origin    string
}

// Table returns the named table, or nil.
func (c *SchemaCatalog) Table(name string) *CatalogTable {
	if c == nil {
		return nil
	}
	return c.Tables[name]
}

// TableNames returns every table name in sorted order.
func (c *SchemaCatalog) TableNames() []string {
	if c == nil {
		return nil
	}
	names := make([]string, 0, len(c.Tables))
	for name := range c.Tables {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Column returns the named column, or nil.
func (t *CatalogTable) Column(name string) *CatalogColumn {
	if t == nil {
		return nil
	}
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			return &t.Columns[i]
		}
	}
	return nil
}

// Index returns the named index, or nil.
func (t *CatalogTable) Index(name string) *CatalogIndex {
	if t == nil {
		return nil
	}
	for i := range t.Indexes {
		if t.Indexes[i].Name == name {
			return &t.Indexes[i]
		}
	}
	return nil
}

// LoadSchemaCatalog reads the live catalog of the store's database. On
// PostgreSQL it reads only the current schema (the first schema on the
// connection's search_path). Every query goes through the dialect wrapper
// (storeTx), inside one read-only transaction: without it each statement could
// run on a different pooled connection and observe a different schema state.
// On SQLite it is a plain deferred transaction, which holds one read snapshot
// from its first statement.
func (s *SQLiteStore) LoadSchemaCatalog(ctx context.Context) (*SchemaCatalog, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("load schema catalog: store is not open")
	}
	var opts *sql.TxOptions
	if s.db.dialect == storeDialectPostgres {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("load schema catalog: begin read transaction: %w", err)
	}
	// Read-only: nothing to commit, so the transaction always ends in rollback.
	defer func() { _ = tx.Rollback() }()
	var catalog *SchemaCatalog
	if s.db.dialect == storeDialectPostgres {
		catalog, err = loadPostgresSchemaCatalog(ctx, tx)
	} else {
		catalog, err = loadSQLiteSchemaCatalog(ctx, tx)
	}
	if err != nil {
		return nil, fmt.Errorf("load schema catalog: %w", err)
	}
	catalog.sort()
	return catalog, nil
}

// catalogQuerier is the read surface the loaders need; *storeTx satisfies it
// and applies rewriteSQL like every other storage query.
type catalogQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (c *SchemaCatalog) sort() {
	for _, table := range c.Tables {
		sort.SliceStable(table.ForeignKeys, func(i, j int) bool {
			left, right := table.ForeignKeys[i], table.ForeignKeys[j]
			if l, r := strings.Join(left.Columns, ","), strings.Join(right.Columns, ","); l != r {
				return l < r
			}
			return left.ParentTable < right.ParentTable
		})
		sort.SliceStable(table.Indexes, func(i, j int) bool { return table.Indexes[i].Name < table.Indexes[j].Name })
		sort.Strings(table.Triggers)
	}
}

// normaliseForeignKeyAction maps both dialects' delete-action spellings onto
// the SQL keywords. PostgreSQL reports a one-letter code in confdeltype.
func normaliseForeignKeyAction(action string) string {
	switch strings.ToUpper(strings.Join(strings.Fields(action), " ")) {
	case "C", "CASCADE":
		return "CASCADE"
	case "N", "SET NULL":
		return "SET NULL"
	case "D", "SET DEFAULT":
		return "SET DEFAULT"
	case "R", "RESTRICT":
		return "RESTRICT"
	default:
		return "NO ACTION"
	}
}

func collectRows(rows *sql.Rows, scan func(*sql.Rows) error) error {
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func loadSQLiteSchemaCatalog(ctx context.Context, db catalogQuerier) (*SchemaCatalog, error) {
	catalog := &SchemaCatalog{Dialect: string(storeDialectSQLite), Tables: map[string]*CatalogTable{}}
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var names []string
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		names = append(names, name)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	for _, name := range names {
		table := &CatalogTable{Name: name}
		if err := loadSQLiteColumns(ctx, db, table); err != nil {
			return nil, fmt.Errorf("columns of %s: %w", name, err)
		}
		if err := loadSQLiteForeignKeys(ctx, db, table); err != nil {
			return nil, fmt.Errorf("foreign keys of %s: %w", name, err)
		}
		if err := loadSQLiteIndexes(ctx, db, table); err != nil {
			return nil, fmt.Errorf("indexes of %s: %w", name, err)
		}
		catalog.Tables[name] = table
	}
	rows, err = db.QueryContext(ctx, `SELECT tbl_name, name FROM sqlite_master WHERE type = 'trigger' ORDER BY tbl_name, name`)
	if err != nil {
		return nil, err
	}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var tableName, trigger string
		if err := rows.Scan(&tableName, &trigger); err != nil {
			return err
		}
		if table := catalog.Tables[tableName]; table != nil {
			table.Triggers = append(table.Triggers, trigger)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	return catalog, nil
}

func loadSQLiteColumns(ctx context.Context, db catalogQuerier, table *CatalogTable) error {
	rows, err := db.QueryContext(ctx, `SELECT name, type, "notnull", dflt_value, pk FROM pragma_table_info(?) ORDER BY cid`, table.Name)
	if err != nil {
		return err
	}
	type keyed struct {
		name     string
		position int
	}
	var keys []keyed
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var (
			column  CatalogColumn
			notNull int
			value   sql.NullString
		)
		if err := rows.Scan(&column.Name, &column.Type, &notNull, &value, &column.PrimaryKeyPosition); err != nil {
			return err
		}
		column.Nullable = notNull == 0
		column.Default, column.HasDefault = value.String, value.Valid
		if column.PrimaryKeyPosition > 0 {
			keys = append(keys, keyed{column.Name, column.PrimaryKeyPosition})
		}
		table.Columns = append(table.Columns, column)
		return nil
	}); err != nil {
		return err
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].position < keys[j].position })
	for _, key := range keys {
		table.PrimaryKey = append(table.PrimaryKey, key.name)
	}
	return nil
}

func loadSQLiteForeignKeys(ctx context.Context, db catalogQuerier, table *CatalogTable) error {
	rows, err := db.QueryContext(ctx, `SELECT id, "table", "from", COALESCE("to", ''), on_delete FROM pragma_foreign_key_list(?) ORDER BY id, seq`, table.Name)
	if err != nil {
		return err
	}
	byID := map[int]int{}
	return collectRows(rows, func(rows *sql.Rows) error {
		var (
			id                                int
			parent, column, parentCol, action string
		)
		if err := rows.Scan(&id, &parent, &column, &parentCol, &action); err != nil {
			return err
		}
		position, ok := byID[id]
		if !ok {
			position = len(table.ForeignKeys)
			byID[id] = position
			table.ForeignKeys = append(table.ForeignKeys, CatalogForeignKey{ParentTable: parent, OnDelete: normaliseForeignKeyAction(action)})
		}
		key := &table.ForeignKeys[position]
		key.Columns = append(key.Columns, column)
		key.ParentColumns = append(key.ParentColumns, parentCol)
		return nil
	})
}

// sqliteIndexPredicate extracts the WHERE clause of a CREATE INDEX statement.
// SQLite keeps no parsed predicate, only the original statement text.
var sqliteIndexPredicate = regexp.MustCompile(`(?is)\)\s*WHERE\s+(.+)$`)

func loadSQLiteIndexes(ctx context.Context, db catalogQuerier, table *CatalogTable) error {
	rows, err := db.QueryContext(ctx, `SELECT l.name, l."unique", l.origin, l.partial, COALESCE(m.sql, '')
		FROM pragma_index_list(?) AS l LEFT JOIN sqlite_master AS m ON m.type = 'index' AND m.name = l.name
		ORDER BY l.name`, table.Name)
	if err != nil {
		return err
	}
	var definitions []string
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var (
			index           CatalogIndex
			unique, partial int
			origin, ddl     string
		)
		if err := rows.Scan(&index.Name, &unique, &origin, &partial, &ddl); err != nil {
			return err
		}
		index.Unique, index.Partial = unique != 0, partial != 0
		switch origin {
		case "pk":
			index.Origin = CatalogIndexOriginPrimaryKey
		case "u":
			index.Origin = CatalogIndexOriginUnique
		default:
			index.Origin = CatalogIndexOriginCreateIndex
		}
		if index.Partial {
			if match := sqliteIndexPredicate.FindStringSubmatch(ddl); match != nil {
				index.Predicate = strings.Join(strings.Fields(match[1]), " ")
			}
		}
		table.Indexes = append(table.Indexes, index)
		definitions = append(definitions, ddl)
		return nil
	}); err != nil {
		return err
	}
	for i := range table.Indexes {
		index := &table.Indexes[i]
		// key = 1 keeps the declared key columns and drops the trailing rowid;
		// cid -2 marks an expression key.
		columns, err := db.QueryContext(ctx, `SELECT cid, COALESCE(name, ''), "desc" FROM pragma_index_xinfo(?) WHERE key = 1 ORDER BY seqno`, index.Name)
		if err != nil {
			return err
		}
		if err := collectRows(columns, func(rows *sql.Rows) error {
			var (
				cid, descending int
				name            string
			)
			if err := rows.Scan(&cid, &name, &descending); err != nil {
				return err
			}
			if cid == -2 {
				index.Expression = true
				name = ""
			}
			index.Columns = append(index.Columns, name)
			index.Descending = append(index.Descending, descending != 0)
			return nil
		}); err != nil {
			return fmt.Errorf("columns of index %s: %w", index.Name, err)
		}
		index.Expressions = make([]string, len(index.Columns))
		// SQLite keeps no parsed expression, only the statement text. The
		// parsed texts are used only when they line up one-to-one with the
		// keys SQLite reports; otherwise Expressions stays empty rather than
		// attributing text to the wrong key.
		if keys := sqliteIndexKeyTexts(definitions[i]); index.Expression && len(keys) == len(index.Columns) {
			for k := range index.Columns {
				if index.Columns[k] == "" {
					index.Expressions[k] = keys[k]
				}
			}
		}
	}
	return nil
}

var (
	sqliteIndexKeyListStart = regexp.MustCompile("(?is)\\bON\\s+(?:\"[^\"]+\"|\\[[^\\]]+\\]|\x60[^\x60]+\x60|[a-z_][a-z0-9_]*)\\s*\\(")
	sqliteIndexKeySuffix    = regexp.MustCompile(`(?is)(\s+COLLATE\s+[a-z0-9_]+)?(\s+(ASC|DESC))?\s*$`)
)

// sqliteIndexKeyTexts splits the key list of a CREATE INDEX statement into one
// text per key, without its trailing ASC/DESC or COLLATE clause. Commas and
// parentheses inside string literals, quoted identifiers ("x", [x], `x`) and
// expressions do not split keys; -- and /* */ comments are dropped. It returns
// nil when the statement has no complete key list.
func sqliteIndexKeyTexts(ddl string) []string {
	match := sqliteIndexKeyListStart.FindStringIndex(ddl)
	if match == nil {
		return nil
	}
	var (
		keys     []string
		current  strings.Builder
		depth    int
		closeBy  byte
		inQuoted bool
	)
	for i := match[1]; i < len(ddl); i++ {
		c := ddl[i]
		if inQuoted {
			current.WriteByte(c)
			if c == closeBy {
				inQuoted = false
			}
			continue
		}
		switch {
		case c == '-' && i+1 < len(ddl) && ddl[i+1] == '-':
			end := strings.IndexByte(ddl[i:], '\n')
			if end < 0 {
				return nil
			}
			i += end
			current.WriteByte(' ')
			continue
		case c == '/' && i+1 < len(ddl) && ddl[i+1] == '*':
			end := strings.Index(ddl[i+2:], "*/")
			if end < 0 {
				return nil
			}
			i += end + 3
			current.WriteByte(' ')
			continue
		case c == '\'' || c == '"' || c == '\x60':
			inQuoted, closeBy = true, c
		case c == '[':
			inQuoted, closeBy = true, ']'
		case c == '(':
			depth++
		case c == ')' && depth == 0:
			return append(keys, sqliteIndexKeyText(current.String()))
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			keys = append(keys, sqliteIndexKeyText(current.String()))
			current.Reset()
			continue
		}
		current.WriteByte(c)
	}
	return nil
}

func sqliteIndexKeyText(key string) string {
	key = sqliteIndexKeySuffix.ReplaceAllString(strings.TrimSpace(key), "")
	return strings.Join(strings.Fields(key), " ")
}

func loadPostgresSchemaCatalog(ctx context.Context, db catalogQuerier) (*SchemaCatalog, error) {
	catalog := &SchemaCatalog{Dialect: string(storeDialectPostgres), Tables: map[string]*CatalogTable{}}
	rows, err := db.QueryContext(ctx, `SELECT c.relname FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p')
		ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		catalog.Tables[name] = &CatalogTable{Name: name}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	if err := loadPostgresColumns(ctx, db, catalog); err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	if err := loadPostgresConstraints(ctx, db, catalog); err != nil {
		return nil, fmt.Errorf("constraints: %w", err)
	}
	if err := loadPostgresIndexes(ctx, db, catalog); err != nil {
		return nil, fmt.Errorf("indexes: %w", err)
	}
	rows, err = db.QueryContext(ctx, `SELECT c.relname, t.tgname FROM pg_catalog.pg_trigger t
		JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND NOT t.tgisinternal
		ORDER BY c.relname, t.tgname`)
	if err != nil {
		return nil, err
	}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var tableName, trigger string
		if err := rows.Scan(&tableName, &trigger); err != nil {
			return err
		}
		if table := catalog.Tables[tableName]; table != nil {
			table.Triggers = append(table.Triggers, trigger)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("triggers: %w", err)
	}
	return catalog, nil
}

func loadPostgresColumns(ctx context.Context, db catalogQuerier, catalog *SchemaCatalog) error {
	rows, err := db.QueryContext(ctx, `SELECT table_name, column_name, data_type, is_nullable, column_default
		FROM information_schema.columns
		WHERE table_schema = current_schema()
		ORDER BY table_name, ordinal_position`)
	if err != nil {
		return err
	}
	return collectRows(rows, func(rows *sql.Rows) error {
		var (
			tableName, nullable string
			column              CatalogColumn
			value               sql.NullString
		)
		if err := rows.Scan(&tableName, &column.Name, &column.Type, &nullable, &value); err != nil {
			return err
		}
		column.Nullable = nullable == "YES"
		column.Default, column.HasDefault = value.String, value.Valid
		// information_schema.columns also lists views; keep base tables only.
		if table := catalog.Tables[tableName]; table != nil {
			table.Columns = append(table.Columns, column)
		}
		return nil
	})
}

// loadPostgresConstraints reads primary and foreign keys from pg_constraint.
// Key columns are unnested with their ordinality so composite keys keep
// their declared order.
func loadPostgresConstraints(ctx context.Context, db catalogQuerier, catalog *SchemaCatalog) error {
	rows, err := db.QueryContext(ctx, `SELECT c.relname, k.conname, k.contype, a.attname,
			COALESCE(p.relname, ''), COALESCE(pa.attname, ''), k.confdeltype::text
		FROM pg_catalog.pg_constraint k
		JOIN pg_catalog.pg_class c ON c.oid = k.conrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN LATERAL unnest(k.conkey) WITH ORDINALITY AS key_column(attnum, position)
		JOIN pg_catalog.pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = key_column.attnum
		LEFT JOIN pg_catalog.pg_class p ON p.oid = k.confrelid
		LEFT JOIN pg_catalog.pg_attribute pa ON pa.attrelid = k.confrelid AND pa.attnum = k.confkey[key_column.position::int]
		WHERE n.nspname = current_schema() AND k.contype IN ('p', 'f')
		ORDER BY c.relname, k.contype, k.conname, key_column.position`)
	if err != nil {
		return err
	}
	foreignKeys := map[string]int{}
	return collectRows(rows, func(rows *sql.Rows) error {
		var tableName, name, kind, column, parent, parentColumn, action string
		if err := rows.Scan(&tableName, &name, &kind, &column, &parent, &parentColumn, &action); err != nil {
			return err
		}
		table := catalog.Tables[tableName]
		if table == nil {
			return nil
		}
		if kind == "p" {
			table.PrimaryKey = append(table.PrimaryKey, column)
			if c := table.Column(column); c != nil {
				c.PrimaryKeyPosition = len(table.PrimaryKey)
			}
			return nil
		}
		key := tableName + "\x00" + name
		position, ok := foreignKeys[key]
		if !ok {
			position = len(table.ForeignKeys)
			foreignKeys[key] = position
			table.ForeignKeys = append(table.ForeignKeys, CatalogForeignKey{Name: name, ParentTable: parent, OnDelete: normaliseForeignKeyAction(action)})
		}
		foreignKey := &table.ForeignKeys[position]
		foreignKey.Columns = append(foreignKey.Columns, column)
		foreignKey.ParentColumns = append(foreignKey.ParentColumns, parentColumn)
		return nil
	})
}

// loadPostgresIndexes reads pg_index. Only key columns are reported
// (INCLUDE columns past indnkeyatts are not part of the key); attnum 0 marks
// an expression key, whose text comes from pg_get_indexdef(index, key, true).
// Bit 1 of indoption (an int2vector, subscripted from 0) marks a DESC key. An
// index backing a PRIMARY KEY or UNIQUE constraint of the same table is
// tagged with that origin.
func loadPostgresIndexes(ctx context.Context, db catalogQuerier, catalog *SchemaCatalog) error {
	rows, err := db.QueryContext(ctx, `SELECT t.relname, i.relname, x.indisunique, x.indpred IS NOT NULL,
			x.indexprs IS NOT NULL, COALESCE(pg_catalog.pg_get_expr(x.indpred, x.indrelid), ''),
			COALESCE(k.contype::text, ''), key_column.attnum, COALESCE(a.attname, ''),
			(x.indoption[key_column.position::int - 1] & 1) = 1,
			CASE WHEN key_column.attnum = 0 THEN pg_catalog.pg_get_indexdef(x.indexrelid, key_column.position::int, true) ELSE '' END
		FROM pg_catalog.pg_index x
		JOIN pg_catalog.pg_class i ON i.oid = x.indexrelid
		JOIN pg_catalog.pg_class t ON t.oid = x.indrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace
		LEFT JOIN pg_catalog.pg_constraint k ON k.conindid = x.indexrelid AND k.conrelid = x.indrelid AND k.contype IN ('p', 'u')
		CROSS JOIN LATERAL unnest(x.indkey::int2[]) WITH ORDINALITY AS key_column(attnum, position)
		LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = x.indrelid AND a.attnum = key_column.attnum AND key_column.attnum > 0
		WHERE n.nspname = current_schema() AND key_column.position <= x.indnkeyatts
		ORDER BY t.relname, i.relname, key_column.position`)
	if err != nil {
		return err
	}
	positions := map[string]int{}
	return collectRows(rows, func(rows *sql.Rows) error {
		var (
			tableName, name, predicate, constraintKind, column, keyExpression string
			unique, partial, expression, descending                           bool
			attnum                                                            int
		)
		if err := rows.Scan(&tableName, &name, &unique, &partial, &expression, &predicate, &constraintKind, &attnum, &column,
			&descending, &keyExpression); err != nil {
			return err
		}
		table := catalog.Tables[tableName]
		if table == nil {
			return nil
		}
		key := tableName + "\x00" + name
		position, ok := positions[key]
		if !ok {
			index := CatalogIndex{Name: name, Unique: unique, Partial: partial, Expression: expression, Predicate: predicate}
			switch constraintKind {
			case "p":
				index.Origin = CatalogIndexOriginPrimaryKey
			case "u":
				index.Origin = CatalogIndexOriginUnique
			default:
				index.Origin = CatalogIndexOriginCreateIndex
			}
			position = len(table.Indexes)
			positions[key] = position
			table.Indexes = append(table.Indexes, index)
		}
		if attnum == 0 {
			column = ""
		}
		index := &table.Indexes[position]
		index.Columns = append(index.Columns, column)
		index.Descending = append(index.Descending, descending)
		index.Expressions = append(index.Expressions, keyExpression)
		return nil
	})
}
