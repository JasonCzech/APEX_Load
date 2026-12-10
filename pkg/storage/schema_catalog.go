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
	// TriggerDefinitions maps each trigger to its definition as the database
	// stores it, whitespace collapsed: sqlite_master.sql on SQLite,
	// pg_get_triggerdef(oid, true) on PostgreSQL, which names the table without
	// its schema when it is on the search_path (events, UPDATE OF columns, deferral,
	// WHEN clause and function; a SQLite trigger's body too).
	TriggerDefinitions map[string]string
	// Checks are the table's CHECK constraints, sorted: each "CHECK (...)"
	// clause of the stored CREATE TABLE on SQLite (whitespace collapsed),
	// "<name> <pg_get_constraintdef>" on PostgreSQL.
	Checks []string
	// Unlogged marks a PostgreSQL UNLOGGED table (relpersistence 'u'):
	// emptied by a crash and not replicated. Always false on SQLite.
	Unlogged bool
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
	// Collation is the column's collation where it is not the default
	// (SQLite: not BINARY; PostgreSQL: not its type's default).
	Collation string
	// Format is the full PostgreSQL type, format_type(atttypid, atttypmod):
	// with its length, precision or array element type (data_type says only
	// "character varying" or "ARRAY"). Empty on SQLite, whose Type is the
	// declared type already.
	Format string
}

// FullType is the column's complete type: Format where the database reports
// one, Type otherwise.
func (c CatalogColumn) FullType() string {
	full := c.Type
	if c.Format != "" {
		full = c.Format
	}
	if c.Collation != "" {
		full += " COLLATE " + c.Collation
	}
	return full
}

// CatalogForeignKey is one (possibly composite) foreign key.
type CatalogForeignKey struct {
	// Name is the constraint name; SQLite foreign keys are unnamed.
	Name          string
	Columns       []string
	ParentTable   string
	ParentColumns []string
	// OnDelete and OnUpdate are the normalised actions: NO ACTION,
	// RESTRICT, CASCADE, SET NULL or SET DEFAULT.
	OnDelete string
	OnUpdate string
	// Deferrable, Deferred and NotValid are PostgreSQL's condeferrable,
	// condeferred and NOT convalidated; always false on SQLite.
	Deferrable bool
	Deferred   bool
	NotValid   bool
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
	// Invalid marks a PostgreSQL index whose pg_index.indisvalid is false: a
	// CREATE INDEX CONCURRENTLY that failed or was cancelled leaves one
	// behind. The planner never uses it; the online builder drops and
	// rebuilds it (schema_online_indexes.go). Always false on SQLite.
	Invalid bool
	// Collations are the SQLite keys' collations, parallel to Columns ("" for
	// the default BINARY); empty on PostgreSQL, whose Definition carries them.
	Collations []string
	// Definition is PostgreSQL's pg_get_indexdef from USING on: the access
	// method, every key with its collation and operator class, INCLUDE
	// columns, NULLS NOT DISTINCT and the predicate. Empty on SQLite.
	Definition string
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

// triggerNames are the table's triggers; none for a nil table.
func (t *CatalogTable) triggerNames() []string {
	if t == nil {
		return nil
	}
	return t.Triggers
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
		sort.Strings(table.Checks)
	}
}

// collapseSQLWhitespace collapses each run of whitespace to one space.
func collapseSQLWhitespace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// sqliteCheckClauses returns each CHECK (...) clause of a CREATE TABLE
// statement, outside quoted text, whitespace collapsed.
func sqliteCheckClauses(definition string) []string {
	var clauses []string
	lower := strings.ToLower(definition)
	quote := byte(0)
	for i := 0; i < len(definition); i++ {
		c := definition[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
			continue
		case '[':
			quote = ']'
			continue
		}
		if !strings.HasPrefix(lower[i:], "check") || (i > 0 && isSQLIdentifierByte(definition[i-1])) ||
			(i+5 < len(definition) && isSQLIdentifierByte(definition[i+5])) {
			continue
		}
		j := i + 5
		for j < len(definition) && (definition[j] == ' ' || definition[j] == '\t' || definition[j] == '\n' || definition[j] == '\r') {
			j++
		}
		if j >= len(definition) || definition[j] != '(' {
			continue
		}
		end, depth, inner := j, 0, byte(0)
		for ; end < len(definition); end++ {
			ch := definition[end]
			if inner != 0 {
				if ch == inner {
					inner = 0
				}
				continue
			}
			switch ch {
			case '\'', '"', '`':
				inner = ch
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 {
				break
			}
		}
		if end >= len(definition) {
			break
		}
		clauses = append(clauses, "CHECK "+collapseSQLWhitespace(definition[j:end+1]))
		i = end
	}
	return clauses
}

func isSQLIdentifierByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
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

// loadSQLiteSchemaCatalog joins sqlite_master's tables with SQLite's
// table-valued pragma functions, so each catalog facet is one statement
// however many tables and indexes there are: init() reads the catalog on
// every start, where a statement per table and per index would cost several
// hundred.
func loadSQLiteSchemaCatalog(ctx context.Context, db catalogQuerier) (*SchemaCatalog, error) {
	catalog := &SchemaCatalog{Dialect: string(storeDialectSQLite), Tables: map[string]*CatalogTable{}}
	if err := loadSQLiteColumns(ctx, db, catalog); err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	if err := loadSQLiteForeignKeys(ctx, db, catalog); err != nil {
		return nil, fmt.Errorf("foreign keys: %w", err)
	}
	if err := loadSQLiteIndexes(ctx, db, catalog); err != nil {
		return nil, fmt.Errorf("indexes: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT tbl_name, name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'trigger' ORDER BY tbl_name, name`)
	if err != nil {
		return nil, err
	}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var tableName, trigger, definition string
		if err := rows.Scan(&tableName, &trigger, &definition); err != nil {
			return err
		}
		if table := catalog.Tables[tableName]; table != nil {
			table.Triggers = append(table.Triggers, trigger)
			if table.TriggerDefinitions == nil {
				table.TriggerDefinitions = map[string]string{}
			}
			table.TriggerDefinitions[trigger] = collapseSQLWhitespace(definition)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	return catalog, nil
}

// loadSQLiteColumns lists every table with its columns. A table always has at
// least one column, so the join also lists every table.
func loadSQLiteColumns(ctx context.Context, db catalogQuerier, catalog *SchemaCatalog) error {
	rows, err := db.QueryContext(ctx, `SELECT m.name, p.name, p.type, p."notnull", p.dflt_value, p.pk, CASE WHEN p.cid = 0 THEN COALESCE(m.sql, '') ELSE '' END
		FROM sqlite_master AS m, pragma_table_info(m.name) AS p
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
		ORDER BY m.name, p.cid`)
	if err != nil {
		return err
	}
	type keyed struct {
		name     string
		position int
	}
	keys := map[string][]keyed{}
	definitions := map[string]string{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var (
			tableName  string
			column     CatalogColumn
			notNull    int
			value      sql.NullString
			definition string
		)
		if err := rows.Scan(&tableName, &column.Name, &column.Type, &notNull, &value, &column.PrimaryKeyPosition, &definition); err != nil {
			return err
		}
		if definition != "" {
			definitions[tableName] = definition
		}
		column.Nullable = notNull == 0
		column.Default, column.HasDefault = value.String, value.Valid
		table := catalog.Tables[tableName]
		if table == nil {
			table = &CatalogTable{Name: tableName}
			catalog.Tables[tableName] = table
		}
		if column.PrimaryKeyPosition > 0 {
			keys[tableName] = append(keys[tableName], keyed{column.Name, column.PrimaryKeyPosition})
		}
		table.Columns = append(table.Columns, column)
		return nil
	}); err != nil {
		return err
	}
	// pragma_table_info carries no collation: read it from each column's
	// clause of the stored CREATE TABLE.
	for tableName, definition := range definitions {
		collations := sqliteColumnCollations(definition)
		table := catalog.Tables[tableName]
		for i := range table.Columns {
			table.Columns[i].Collation = collations[strings.ToLower(table.Columns[i].Name)]
		}
		table.Checks = sqliteCheckClauses(definition)
	}
	for tableName, tableKeys := range keys {
		sort.Slice(tableKeys, func(i, j int) bool { return tableKeys[i].position < tableKeys[j].position })
		table := catalog.Tables[tableName]
		for _, key := range tableKeys {
			table.PrimaryKey = append(table.PrimaryKey, key.name)
		}
	}
	return nil
}

var (
	sqliteColumnName      = regexp.MustCompile(`^\s*(?:"([^"]+)"|\[([^\]]+)\]|` + "`([^`]+)`" + `|([A-Za-z_][A-Za-z0-9_]*))`)
	sqliteColumnCollation = regexp.MustCompile(`(?i)\bCOLLATE\s+"?([A-Za-z_][A-Za-z0-9_]*)"?`)
	sqliteTableConstraint = regexp.MustCompile(`(?i)^\s*(CONSTRAINT|PRIMARY|UNIQUE|CHECK|FOREIGN)\b`)
)

// sqliteColumnCollations maps each column (lower case) of a CREATE TABLE
// statement to its non-default collation (upper case; BINARY is the
// default and maps to "").
func sqliteColumnCollations(definition string) map[string]string {
	collations := map[string]string{}
	open, end := strings.IndexByte(definition, '('), strings.LastIndexByte(definition, ')')
	if open < 0 || end <= open {
		return collations
	}
	body := definition[open+1 : end]
	var items []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '[':
			quote = ']'
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			items = append(items, body[start:i])
			start = i + 1
		}
	}
	items = append(items, body[start:])
	for _, item := range items {
		if sqliteTableConstraint.MatchString(item) {
			continue
		}
		name := sqliteColumnName.FindStringSubmatch(item)
		if name == nil {
			continue
		}
		column := strings.ToLower(name[1] + name[2] + name[3] + name[4])
		rest := sqlCodeOnly(item[len(name[0]):])
		if match := sqliteColumnCollation.FindStringSubmatch(rest); match != nil && !strings.EqualFold(match[1], "BINARY") {
			collations[column] = strings.ToUpper(match[1])
		}
	}
	return collations
}

func loadSQLiteForeignKeys(ctx context.Context, db catalogQuerier, catalog *SchemaCatalog) error {
	rows, err := db.QueryContext(ctx, `SELECT m.name, f.id, f."table", f."from", COALESCE(f."to", ''), f.on_delete, f.on_update
		FROM sqlite_master AS m, pragma_foreign_key_list(m.name) AS f
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
		ORDER BY m.name, f.id, f.seq`)
	if err != nil {
		return err
	}
	byID := map[string]map[int]int{}
	return collectRows(rows, func(rows *sql.Rows) error {
		var (
			tableName, parent, column, parentCol, action, update string
			id                                                   int
		)
		if err := rows.Scan(&tableName, &id, &parent, &column, &parentCol, &action, &update); err != nil {
			return err
		}
		table := catalog.Tables[tableName]
		if table == nil {
			return nil
		}
		if byID[tableName] == nil {
			byID[tableName] = map[int]int{}
		}
		position, ok := byID[tableName][id]
		if !ok {
			position = len(table.ForeignKeys)
			byID[tableName][id] = position
			table.ForeignKeys = append(table.ForeignKeys, CatalogForeignKey{ParentTable: parent, OnDelete: normaliseForeignKeyAction(action), OnUpdate: normaliseForeignKeyAction(update)})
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

func loadSQLiteIndexes(ctx context.Context, db catalogQuerier, catalog *SchemaCatalog) error {
	rows, err := db.QueryContext(ctx, `SELECT m.name, l.name, l."unique", l.origin, l.partial, COALESCE(s.sql, '')
		FROM sqlite_master AS m, pragma_index_list(m.name) AS l
		LEFT JOIN sqlite_master AS s ON s.type = 'index' AND s.name = l.name
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
		ORDER BY m.name, l.name`)
	if err != nil {
		return err
	}
	type located struct {
		table *CatalogTable
		index int
		ddl   string
	}
	byName := map[string]located{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var (
			tableName       string
			index           CatalogIndex
			unique, partial int
			origin, ddl     string
		)
		if err := rows.Scan(&tableName, &index.Name, &unique, &origin, &partial, &ddl); err != nil {
			return err
		}
		table := catalog.Tables[tableName]
		if table == nil {
			return nil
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
		byName[index.Name] = located{table: table, index: len(table.Indexes) - 1, ddl: ddl}
		return nil
	}); err != nil {
		return err
	}
	// key = 1 keeps the declared key columns and drops the trailing rowid;
	// cid -2 marks an expression key. Index names are unique per database.
	columns, err := db.QueryContext(ctx, `SELECT l.name, x.cid, COALESCE(x.name, ''), x."desc", COALESCE(x.coll, '')
		FROM sqlite_master AS m, pragma_index_list(m.name) AS l, pragma_index_xinfo(l.name) AS x
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND x.key = 1
		ORDER BY l.name, x.seqno`)
	if err != nil {
		return err
	}
	if err := collectRows(columns, func(rows *sql.Rows) error {
		var (
			indexName       string
			cid, descending int
			name, collation string
		)
		if err := rows.Scan(&indexName, &cid, &name, &descending, &collation); err != nil {
			return err
		}
		at, ok := byName[indexName]
		if !ok {
			return nil
		}
		index := &at.table.Indexes[at.index]
		if cid == -2 {
			index.Expression = true
			name = ""
		}
		index.Columns = append(index.Columns, name)
		index.Descending = append(index.Descending, descending != 0)
		if strings.EqualFold(collation, "BINARY") {
			collation = ""
		}
		index.Collations = append(index.Collations, strings.ToUpper(collation))
		return nil
	}); err != nil {
		return fmt.Errorf("index columns: %w", err)
	}
	for _, at := range byName {
		index := &at.table.Indexes[at.index]
		index.Expressions = make([]string, len(index.Columns))
		// SQLite keeps no parsed expression, only the statement text. The
		// parsed texts are used only when they line up one-to-one with the
		// keys SQLite reports; otherwise Expressions stays empty rather than
		// attributing text to the wrong key.
		if keys := sqliteIndexKeyTexts(at.ddl); index.Expression && len(keys) == len(index.Columns) {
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

// loadPostgresSchemaCatalog reads the schema's tables, leaving out those an
// extension owns (pg_depend deptype 'e': PostGIS spatial_ref_sys, say),
// which are the extension's, not APEX Load's.
func loadPostgresSchemaCatalog(ctx context.Context, db catalogQuerier) (*SchemaCatalog, error) {
	catalog := &SchemaCatalog{Dialect: string(storeDialectPostgres), Tables: map[string]*CatalogTable{}}
	rows, err := db.QueryContext(ctx, `SELECT c.relname, c.relpersistence = 'u' FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p')
			AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid = 'pg_catalog.pg_class'::regclass
				AND d.objid = c.oid AND d.deptype = 'e')
		ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		var unlogged bool
		if err := rows.Scan(&name, &unlogged); err != nil {
			return err
		}
		catalog.Tables[name] = &CatalogTable{Name: name, Unlogged: unlogged}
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
	rows, err = db.QueryContext(ctx, `SELECT c.relname, t.tgname, pg_catalog.pg_get_triggerdef(t.oid, true) FROM pg_catalog.pg_trigger t
		JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND NOT t.tgisinternal
		ORDER BY c.relname, t.tgname`)
	if err != nil {
		return nil, err
	}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var tableName, trigger, definition string
		if err := rows.Scan(&tableName, &trigger, &definition); err != nil {
			return err
		}
		if table := catalog.Tables[tableName]; table != nil {
			table.Triggers = append(table.Triggers, trigger)
			if table.TriggerDefinitions == nil {
				table.TriggerDefinitions = map[string]string{}
			}
			table.TriggerDefinitions[trigger] = collapseSQLWhitespace(definition)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("triggers: %w", err)
	}
	return catalog, nil
}

func loadPostgresColumns(ctx context.Context, db catalogQuerier, catalog *SchemaCatalog) error {
	// pg_attribute joined through pg_class (no regclass cast, which a table
	// dropped meanwhile would fail): the full type, and the column's
	// collation where it is not its type's default.
	rows, err := db.QueryContext(ctx, `SELECT c.table_name, c.column_name, c.data_type, c.is_nullable, c.column_default,
			COALESCE(pg_catalog.format_type(a.atttypid, a.atttypmod), ''),
			COALESCE(CASE WHEN a.attcollation <> 0 AND a.attcollation <> ty.typcollation THEN co.collname END, '')
		FROM information_schema.columns c
		LEFT JOIN pg_catalog.pg_namespace pn ON pn.nspname = c.table_schema
		LEFT JOIN pg_catalog.pg_class pc ON pc.relnamespace = pn.oid AND pc.relname = c.table_name
		LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = pc.oid AND a.attname = c.column_name AND NOT a.attisdropped
		LEFT JOIN pg_catalog.pg_type ty ON ty.oid = a.atttypid
		LEFT JOIN pg_catalog.pg_collation co ON co.oid = a.attcollation
		WHERE c.table_schema = current_schema()
		ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		return err
	}
	return collectRows(rows, func(rows *sql.Rows) error {
		var (
			tableName, nullable string
			column              CatalogColumn
			value               sql.NullString
		)
		if err := rows.Scan(&tableName, &column.Name, &column.Type, &nullable, &value, &column.Format, &column.Collation); err != nil {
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
	// A CHECK constraint is one row with its definition (it may name no
	// column, so its columns are not unnested).
	rows, err := db.QueryContext(ctx, `SELECT c.relname, k.conname, k.contype, COALESCE(a.attname, ''),
			COALESCE(p.relname, ''), COALESCE(pa.attname, ''), k.confdeltype::text, k.confupdtype::text,
			k.condeferrable, k.condeferred, NOT k.convalidated,
			CASE WHEN k.contype = 'c' THEN pg_catalog.pg_get_constraintdef(k.oid) ELSE '' END
		FROM pg_catalog.pg_constraint k
		JOIN pg_catalog.pg_class c ON c.oid = k.conrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN LATERAL unnest(CASE WHEN k.contype = 'c' THEN NULL ELSE k.conkey END) WITH ORDINALITY AS key_column(attnum, position) ON TRUE
		LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = key_column.attnum
		LEFT JOIN pg_catalog.pg_class p ON p.oid = k.confrelid
		LEFT JOIN pg_catalog.pg_attribute pa ON pa.attrelid = k.confrelid AND pa.attnum = k.confkey[key_column.position::int]
		WHERE n.nspname = current_schema() AND k.contype IN ('p', 'f', 'c')
		ORDER BY c.relname, k.contype, k.conname, key_column.position`)
	if err != nil {
		return err
	}
	foreignKeys := map[string]int{}
	return collectRows(rows, func(rows *sql.Rows) error {
		var tableName, name, kind, column, parent, parentColumn, action, update, check string
		var deferrable, deferred, notValid bool
		if err := rows.Scan(&tableName, &name, &kind, &column, &parent, &parentColumn, &action, &update, &deferrable, &deferred, &notValid, &check); err != nil {
			return err
		}
		table := catalog.Tables[tableName]
		if table == nil {
			return nil
		}
		if kind == "c" {
			// pg_get_constraintdef ends a NOT VALID check with NOT VALID.
			table.Checks = append(table.Checks, name+" "+collapseSQLWhitespace(check))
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
			table.ForeignKeys = append(table.ForeignKeys, CatalogForeignKey{Name: name, ParentTable: parent, OnDelete: normaliseForeignKeyAction(action),
				OnUpdate: normaliseForeignKeyAction(update), Deferrable: deferrable, Deferred: deferred, NotValid: notValid})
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
			COALESCE(k.contype::text, ''), NOT x.indisvalid, key_column.attnum, COALESCE(a.attname, ''),
			(x.indoption[key_column.position::int - 1] & 1) = 1,
			CASE WHEN key_column.attnum = 0 THEN pg_catalog.pg_get_indexdef(x.indexrelid, key_column.position::int, true) ELSE '' END,
			CASE WHEN key_column.position = 1 THEN COALESCE(substring(pg_catalog.pg_get_indexdef(x.indexrelid) from ' USING .*$'), '') ELSE '' END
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
			tableName, name, predicate, constraintKind, column, keyExpression, definition string
			unique, partial, expression, descending, invalid                              bool
			attnum                                                                        int
		)
		if err := rows.Scan(&tableName, &name, &unique, &partial, &expression, &predicate, &constraintKind, &invalid, &attnum, &column,
			&descending, &keyExpression, &definition); err != nil {
			return err
		}
		table := catalog.Tables[tableName]
		if table == nil {
			return nil
		}
		key := tableName + "\x00" + name
		position, ok := positions[key]
		if !ok {
			index := CatalogIndex{Name: name, Unique: unique, Partial: partial, Expression: expression, Predicate: predicate, Invalid: invalid,
				Definition: strings.TrimSpace(definition)}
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
