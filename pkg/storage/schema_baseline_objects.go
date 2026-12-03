package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// The named objects the baseline creates, and what the start does about an
// object of another application that already has one of those names. The
// build creates every object without IF NOT EXISTS or OR REPLACE (strict
// build runner below), so a name collision the inspection did not catch fails
// the build and rolls it back; the inspection refuses such a database first,
// naming the objects, and after the build every named index and trigger is
// checked to be on its table.

// baselineObject is one named object of the baseline. table is the table an
// index or trigger belongs to; empty for tables, sequences and functions.
type baselineObject struct {
	kind, name, table string
}

var indexTablePattern = regexp.MustCompile(`(?is)\bON\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

// baselineObjects lists every named object the baseline creates on the
// dialect, in lower case.
func baselineObjects(dialect storeDialect) []baselineObject {
	var objects []baselineObject
	for _, statement := range schemaCreateTableStatementsFor(dialect) {
		for _, match := range createTableNamePattern.FindAllStringSubmatch(statement, -1) {
			objects = append(objects, baselineObject{kind: "table", name: strings.ToLower(match[1])})
		}
	}
	for _, index := range append([]schemaIndex{dataPoolRowsPageIndex}, schemaIndexes...) {
		table := ""
		if match := indexTablePattern.FindStringSubmatch(index.query); match != nil {
			table = strings.ToLower(match[1])
		}
		objects = append(objects, baselineObject{kind: "index", name: strings.ToLower(index.name), table: table})
	}
	if dialect == storeDialectPostgres {
		for name, target := range postgresExpectedTriggers() {
			objects = append(objects, baselineObject{kind: "trigger", name: name, table: target[0]})
		}
		for _, table := range []insertSeqTable{auditEventsTable, objectActivityTable} {
			objects = append(objects, baselineObject{kind: "sequence", name: table.sequence()})
		}
		for _, name := range postgresBaselineFunctionNames() {
			objects = append(objects, baselineObject{kind: "function", name: name})
		}
	} else {
		for _, triggers := range sqliteRevisionTriggerSets() {
			for _, trigger := range triggers {
				objects = append(objects, baselineObject{kind: "trigger", name: strings.ToLower(trigger.name), table: trigger.table})
			}
		}
		for _, trigger := range sqliteScriptRevisionTriggers() {
			objects = append(objects, baselineObject{kind: "trigger", name: strings.ToLower(trigger.name), table: trigger.table})
		}
		for _, trigger := range sqliteScenarioRevisionTriggers() {
			objects = append(objects, baselineObject{kind: "trigger", name: strings.ToLower(trigger.name), table: trigger.table})
		}
	}
	sort.Slice(objects, func(i, j int) bool {
		if objects[i].kind != objects[j].kind {
			return objects[i].kind < objects[j].kind
		}
		return objects[i].name < objects[j].name
	})
	return objects
}

// baselinePostgresIndexNamesText lists every index a fresh PostgreSQL build
// creates, one name per line, including those PostgreSQL names itself for
// primary keys and unique constraints (users_subject_key). An index of
// another application with one of those names would make PostgreSQL name the
// baseline's users_subject_key1. The baseline is sealed (WP3.7), so the list
// is never regenerated; TestPostgresBaselineIndexNamesAreCurrent checks it
// still matches a fresh build.
//
//go:embed baseline_postgres_index_names.txt
var baselinePostgresIndexNamesText string

func baselinePostgresIndexNames() []string {
	var names []string
	for _, line := range strings.Split(baselinePostgresIndexNamesText, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// postgresIndexNameProblems compares the schema's index names with the
// baseline's: one missing (PostgreSQL gave it another name) or one more.
func (s *SQLiteStore) postgresIndexNameProblems() ([]string, error) {
	rows, err := s.db.Query(`SELECT c.relname, t.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_class t ON t.oid = i.indrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema()`)
	if err != nil {
		return nil, fmt.Errorf("list indexes: %w", err)
	}
	tables := map[string]bool{}
	for _, table := range baselineTableNames(storeDialectPostgres) {
		tables[table] = true
	}
	found := map[string]bool{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name, table string
		if err := rows.Scan(&name, &table); err != nil {
			return err
		}
		// Indexes of other applications' tables are theirs.
		if tables[table] {
			found[name] = true
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list indexes: %w", err)
	}
	var problems []string
	want := map[string]bool{}
	for _, name := range baselinePostgresIndexNames() {
		want[name] = true
		if !found[name] {
			problems = append(problems, "index "+name+" is missing")
		}
	}
	for name := range found {
		if !want[name] {
			problems = append(problems, "index "+name+" is not the baseline's")
		}
	}
	sort.Strings(problems)
	return problems, nil
}

// baselineTableNames are the tables the baseline creates.
func baselineTableNames(dialect storeDialect) []string {
	var names []string
	for _, object := range baselineObjects(dialect) {
		if object.kind == "table" {
			names = append(names, object.name)
		}
	}
	return names
}

// postgresBaselineFunctionNames are the trigger functions the PostgreSQL
// baseline creates.
func postgresBaselineFunctionNames() []string {
	var names []string
	for _, tracking := range postgresDeferredRevisionTrackings() {
		names = append(names, strings.TrimSuffix(tracking.function, "()"))
	}
	for _, function := range postgresScriptRevisionFunctions() {
		names = append(names, function.name)
	}
	for _, function := range postgresScenarioRevisionFunctions() {
		names = append(names, function.name)
	}
	return names
}

// postgresHeadFunctionNames returns every trigger function declared by the
// PostgreSQL baseline plus any migrations registered up to head.
func postgresHeadFunctionNames() []string {
	names := postgresBaselineFunctionNames()
	for _, routine := range migrationDeclaredRoutinesUpTo(storeDialectPostgres, currentSchemaRelease(storeDialectPostgres).Version) {
		if routine.kind == "function" {
			names = append(names, routine.name)
		}
	}
	return names
}

// baselineNameCollisions lists the objects of a database with none of the
// baseline's tables that carry a name the baseline gives one of its own
// objects ("name (kind)"). On PostgreSQL that covers relations of every kind
// (including the primary-key indexes each table gets), types, functions and
// triggers of the schema; on SQLite every entry of sqlite_master.
func (s *SQLiteStore) baselineNameCollisions(relations []schemaRelation) ([]string, error) {
	known := map[string]bool{}
	functions := map[string]bool{}
	triggers := map[string]bool{}
	for _, object := range baselineObjects(s.db.dialect) {
		switch object.kind {
		case "function":
			functions[object.name] = true
		case "trigger":
			triggers[object.name] = true
			if s.db.dialect == storeDialectSQLite {
				known[object.name] = true
			}
		default:
			known[object.name] = true
		}
	}
	if s.db.dialect == storeDialectPostgres {
		for _, name := range baselinePostgresIndexNames() {
			known[name] = true
		}
	}
	var collisions []string
	for _, relation := range relations {
		name := relation.name
		if s.db.dialect == storeDialectSQLite {
			name = strings.ToLower(name)
		}
		if known[name] {
			collisions = append(collisions, fmt.Sprintf("%s (%s)", relation.name, relation.kind))
		}
	}
	if s.db.dialect != storeDialectPostgres {
		return collisions, nil
	}
	typeNames := map[string]bool{}
	for _, table := range baselineTableNames(storeDialectPostgres) {
		typeNames[table] = true
		typeNames["_"+table] = true
	}
	type probe struct {
		query string
		kind  string
		names map[string]bool
	}
	for _, check := range []probe{
		// Relation row types are listed with their relations; standalone
		// composite types too (pg_class relkind 'c').
		{`SELECT t.typname, CASE t.typtype WHEN 'e' THEN 'enum type' WHEN 'd' THEN 'domain' WHEN 'r' THEN 'range type'
				WHEN 'm' THEN 'multirange type' WHEN 'b' THEN 'base type' WHEN 'p' THEN 'pseudo-type' ELSE 'type' END
			FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
			WHERE n.nspname = current_schema() AND t.typrelid = 0 AND NOT (t.typcategory = 'A' AND EXISTS (
				SELECT 1 FROM pg_type e WHERE e.oid = t.typelem AND e.typrelid <> 0))`, "type", typeNames},
		{`SELECT p.proname, 'function' FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = current_schema()`, "function", functions},
		{`SELECT t.tgname, 'trigger on ' || c.relname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND NOT t.tgisinternal`, "trigger", triggers},
	} {
		rows, err := s.db.Query(check.query)
		if err != nil {
			return nil, fmt.Errorf("list schema %ss: %w", check.kind, err)
		}
		if err := collectRows(rows, func(rows *sql.Rows) error {
			var name, kind string
			if err := rows.Scan(&name, &kind); err != nil {
				return err
			}
			if check.names[name] {
				collisions = append(collisions, fmt.Sprintf("%s (%s)", name, kind))
			}
			return nil
		}); err != nil {
			return nil, fmt.Errorf("list schema %ss: %w", check.kind, err)
		}
	}
	sort.Strings(collisions)
	return collisions, nil
}

// baselineObjectPlacement lists every named index and trigger of the baseline
// that is missing or on another table than the baseline puts it on.
func (s *SQLiteStore) baselineObjectPlacement() ([]string, error) {
	query := `SELECT LOWER(name), type, LOWER(tbl_name) FROM sqlite_master WHERE type IN ('index', 'trigger')`
	if s.db.dialect == storeDialectPostgres {
		query = `SELECT c.relname, 'index', t.relname FROM pg_index i
				JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_class t ON t.oid = i.indrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema()
			UNION ALL
			SELECT tg.tgname, 'trigger', c.relname FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND NOT tg.tgisinternal`
	}
	rows, err := s.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("list indexes and triggers: %w", err)
	}
	type key struct{ kind, name string }
	found := map[key][]string{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name, kind, table string
		if err := rows.Scan(&name, &kind, &table); err != nil {
			return err
		}
		found[key{kind, name}] = append(found[key{kind, name}], table)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list indexes and triggers: %w", err)
	}
	var problems []string
	for _, object := range baselineObjects(s.db.dialect) {
		if object.kind != "index" && object.kind != "trigger" {
			continue
		}
		tables := found[key{object.kind, object.name}]
		onTable := false
		for _, table := range tables {
			if table == object.table {
				onTable = true
			}
		}
		switch {
		case len(tables) == 0:
			problems = append(problems, fmt.Sprintf("%s %s on %s is missing", object.kind, object.name, object.table))
		case !onTable:
			problems = append(problems, fmt.Sprintf("%s %s is on %s, not %s", object.kind, object.name, strings.Join(tables, ", "), object.table))
		}
	}
	sort.Strings(problems)
	return problems, nil
}

// postgresTriggerFunctionRemedy is the exact statement that pins each
// listed function to the current schema, the schema quoted as an
// identifier.
func (s *SQLiteStore) postgresTriggerFunctionRemedy(functions []string) string {
	var schema string
	if err := s.db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		return ""
	}
	quoted := quotePostgresIdentifier(schema)
	var statements []string
	for _, function := range functions {
		statements = append(statements, "ALTER FUNCTION "+quoted+"."+function+"() SET search_path = "+quoted+", pg_temp;")
	}
	return strings.Join(statements, " ")
}

// postgresTriggerFunctionProblems lists each trigger function up to head
// that is missing or differs from its declared body or search_path.
func (s *SQLiteStore) postgresTriggerFunctionProblems() ([]string, error) {
	return s.postgresTriggerFunctionProblemsUpTo(currentSchemaRelease(s.db.dialect).Version)
}

// postgresTriggerFunctionProblemsUpTo lists each baseline and applied-migration
// trigger function up to maxVersion that is missing or differs from its
// expected body or search_path (search_path = <schema>, pg_temp).
func (s *SQLiteStore) postgresTriggerFunctionProblemsUpTo(maxVersion int) ([]string, error) {
	type expected struct {
		Name string `json:"name"`
		Sig  string `json:"sig"`
		Body string `json:"body"`
	}
	var functions []expected
	for _, tracking := range postgresDeferredRevisionTrackings() {
		body, ok := postgresFunctionBody(tracking.functionSQL)
		if !ok {
			return nil, fmt.Errorf("%s function has no dollar-quoted body", tracking.label)
		}
		name := strings.TrimSuffix(tracking.function, "()")
		functions = append(functions, expected{Name: name, Sig: name + "()", Body: body})
	}
	for _, function := range postgresScriptRevisionFunctions() {
		functions = append(functions, expected{Name: function.name, Sig: function.name + "()", Body: function.body})
	}
	for _, function := range postgresScenarioRevisionFunctions() {
		functions = append(functions, expected{Name: function.name, Sig: function.name + "()", Body: function.body})
	}
	for _, routine := range migrationDeclaredRoutinesUpTo(storeDialectPostgres, maxVersion) {
		if routine.kind != "function" {
			continue
		}
		body, ok := postgresFunctionBody(routine.statement)
		if !ok {
			return nil, fmt.Errorf("%s function has no dollar-quoted body", routine.name)
		}
		functions = append(functions, expected{Name: routine.name, Sig: routine.name + "()", Body: body})
	}
	if len(functions) == 0 {
		return nil, nil
	}
	tuples := make([]string, 0, len(functions))
	args := make([]any, 0, len(functions)*3)
	for _, fn := range functions {
		tuples = append(tuples, `(CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT))`)
		args = append(args, fn.Name, fn.Sig, fn.Body)
	}
	rows, err := s.db.Query(`SELECT e.name, `+
		`EXISTS (SELECT 1 FROM pg_proc WHERE oid=to_regprocedure(quote_ident(current_schema()) || '.' || e.sig) AND prosrc=e.body AND prorettype='trigger'::regtype AND prolang=(SELECT oid FROM pg_language WHERE lanname='plpgsql') AND pronargs=0 AND prokind='f' AND NOT proretset AND NOT prosecdef AND NOT proisstrict AND provolatile='v' AND proparallel='u' AND proconfig = ARRAY['search_path=' || quote_ident(current_schema()) || ', pg_temp']), `+
		`COALESCE((SELECT array_to_string(proconfig, ' | ') FROM pg_proc WHERE oid = to_regprocedure(quote_ident(current_schema()) || '.' || e.sig)), ''), `+
		`to_regprocedure(quote_ident(current_schema()) || '.' || e.sig) IS NULL `+
		`FROM (VALUES `+strings.Join(tuples, ", ")+`) AS e(name, sig, body)`, args...)
	if err != nil {
		return nil, fmt.Errorf("inspect trigger functions: %w", err)
	}
	var problems []string
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name, config string
		var current, absent bool
		if err := rows.Scan(&name, &current, &config, &absent); err != nil {
			return err
		}
		switch {
		case absent:
			problems = append(problems, name+postgresTriggerFunctionMissing)
		case !current:
			problems = append(problems, fmt.Sprintf("%s (settings %q)", name, config))
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("inspect trigger functions: %w", err)
	}
	return problems, nil
}

// postgresTriggerFunctionMissing ends the problem of a trigger function that
// does not exist at all; repair mode re-creates it (schema_repair.go).
const postgresTriggerFunctionMissing = " (missing)"

// requirePostgresTableReads fails a start at the baseline when the login may
// not read every baseline table: a repair that cannot read is not a
// read-only database's skipped write, and the controller could not work.
func (s *SQLiteStore) requirePostgresTableReads() error {
	if s.db.dialect != storeDialectPostgres {
		return nil
	}
	// SELECT granted on the table, or on every one of its columns.
	tables := baselineTableNames(storeDialectPostgres)
	rows, err := s.db.Query(`SELECT t FROM unnest(string_to_array(?, ',')) AS t
		WHERE NOT has_table_privilege(quote_ident(current_schema()) || '.' || quote_ident(t), 'SELECT')
			AND EXISTS (SELECT 1 FROM pg_attribute a
				WHERE a.attrelid = to_regclass(quote_ident(current_schema()) || '.' || quote_ident(t))
					AND a.attnum > 0 AND NOT a.attisdropped AND NOT has_column_privilege(a.attrelid, a.attnum, 'SELECT'))
		ORDER BY t`, strings.Join(tables, ","))
	if err != nil {
		return fmt.Errorf("check the login's table privileges: %w", err)
	}
	var unreadable []string
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var table string
		if err := rows.Scan(&table); err != nil {
			return err
		}
		unreadable = append(unreadable, table)
		return nil
	}); err != nil {
		return fmt.Errorf("check the login's table privileges: %w", err)
	}
	login := func() string {
		var login string
		_ = s.db.QueryRow(`SELECT current_user`).Scan(&login)
		return login
	}
	if len(unreadable) != 0 {
		return fmt.Errorf("the login %q may not read %d tables of the schema (%s): "+postgresGrantAdvice,
			login(), len(unreadable), sampleTableNames(unreadable))
	}
	// A login that may insert into audit_events or object_activity_events
	// (on the table or any column, directly, through a role or PUBLIC) also
	// needs that table's insertion-order sequence: nextval takes USAGE or
	// UPDATE on it, and without either every insert fails. A read-only login
	// needs neither. A missing sequence is drift, reported separately. One
	// statement: the start's statement budget is tested.
	sequences := []insertSeqTable{auditEventsTable, objectActivityTable}
	const usable = `NOT has_any_column_privilege(quote_ident(current_schema()) || '.' || quote_ident(?), 'INSERT')
			OR CASE WHEN to_regclass(quote_ident(current_schema()) || '.' || ?) IS NULL THEN true
				ELSE has_sequence_privilege(quote_ident(current_schema()) || '.' || ?, 'USAGE, UPDATE') END`
	ok := make([]bool, len(sequences))
	if err := s.db.QueryRow(`SELECT `+usable+`, `+usable,
		string(sequences[0]), sequences[0].sequence(), sequences[0].sequence(),
		string(sequences[1]), sequences[1].sequence(), sequences[1].sequence()).Scan(&ok[0], &ok[1]); err != nil {
		return fmt.Errorf("check the login's table and sequence privileges: %w", err)
	}
	var missing []string
	for i, table := range sequences {
		if !ok[i] {
			missing = append(missing, table.sequence())
		}
	}
	if len(missing) != 0 {
		noun := "sequence"
		if len(missing) > 1 {
			noun = "sequences"
		}
		return fmt.Errorf("the login %q may write but has no USAGE on the %s %s, so every %s insert would fail: "+postgresGrantAdvice,
			login(), noun, strings.Join(missing, " and "), strings.Join(missingTables(missing), " and "))
	}
	return nil
}

// postgresGrantAdvice is what a controller's login needs on its schema.
const postgresGrantAdvice = "grant it USAGE on the schema, SELECT on every table (a controller that writes also INSERT, UPDATE and DELETE on every table), and USAGE (or UPDATE) on the sequences audit_events_insert_seq and object_activity_events_insert_seq"

// missingTables names the tables of insertion-order sequences.
func missingTables(sequences []string) []string {
	tables := make([]string, len(sequences))
	for i, sequence := range sequences {
		tables[i] = strings.TrimSuffix(sequence, "_insert_seq")
	}
	return tables
}

// requireBaselineObjectPlacement fails the build unless every named index and
// trigger is on its table.
func (s *SQLiteStore) requireBaselineObjectPlacement() error {
	problems, err := s.baselineObjectPlacement()
	if err != nil {
		return err
	}
	if s.db.dialect == storeDialectPostgres {
		names, err := s.postgresIndexNameProblems()
		if err != nil {
			return err
		}
		problems = append(problems, names...)
	}
	if len(problems) != 0 {
		return fmt.Errorf("the built schema is not the baseline: %s", strings.Join(problems, "; "))
	}
	return nil
}

// strictBuildRunner runs the baseline build's statements. It removes IF NOT
// EXISTS from CREATE TABLE, INDEX, TRIGGER, VIEW and SEQUENCE and OR REPLACE
// from CREATE FUNCTION, so an object that already has a baseline name fails
// the build instead of standing in for the baseline's object. The statement
// texts themselves (and so the fingerprint) keep their IF NOT EXISTS: the
// schema they describe is the same.
type strictBuildRunner struct {
	statementRunner
}

var (
	strictCreateIfNotExists = regexp.MustCompile(`(?is)^(\s*CREATE\s+(?:UNIQUE\s+)?(?:TEMP(?:ORARY)?\s+)?(?:TABLE|INDEX|TRIGGER|VIEW|SEQUENCE))\s+IF\s+NOT\s+EXISTS\b`)
	strictCreateOrReplace   = regexp.MustCompile(`(?is)^(\s*CREATE)\s+OR\s+REPLACE(\s+FUNCTION)\b`)
)

func strictBaselineStatement(statement string) string {
	statement = strictCreateIfNotExists.ReplaceAllString(statement, "$1")
	return strictCreateOrReplace.ReplaceAllString(statement, "$1$2")
}

func (r strictBuildRunner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return r.statementRunner.ExecContext(ctx, strictBaselineStatement(query), args...)
}

// postgresBuildCollision turns PostgreSQL's "already exists" errors, which the
// strict build raises for an object the inspection could not name (such as a
// unique constraint's index), into a foreign_objects refusal. The build
// transaction has been rolled back, so nothing was changed.
//
// On SQLite the inspection sees every name before the store's pragmas, so
// this only happens when an object appears between the inspection and the
// build; the build was rolled back, but the open may have switched a
// rollback-journal file to WAL, which the message says.
func (s *SQLiteStore) postgresBuildCollision(err error) error {
	if s.db.dialect == storeDialectSQLite {
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			return nil
		}
		refusal := s.refuseSchemaStart(SchemaRefusalForeignObjects,
			fmt.Sprintf("an object of another application already has a name the baseline gives one of its own (%v)", err)).(*SchemaRefusalError)
		refusal.Changed = "The build was rolled back: no table, index or row was created, though opening it may have set its journal mode to WAL."
		return refusal
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return nil
	}
	switch pgErr.Code {
	case "42P07", "42710", "42723", "42P06":
		return s.refuseSchemaStart(SchemaRefusalForeignObjects,
			fmt.Sprintf("an object of another application already has a name the baseline gives one of its own (%s)", pgErr.Message))
	}
	return nil
}

// postgresIdentifierMaxBytes is NAMEDATALEN - 1: PostgreSQL truncates a
// longer identifier to this many bytes (never splitting a character).
const postgresIdentifierMaxBytes = 63

// postgresFoldIdentifier folds an unquoted identifier as PostgreSQL does:
// ASCII letters only.
func postgresFoldIdentifier(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, name)
}

// postgresTruncateIdentifier truncates an identifier to 63 bytes on a
// character boundary, as PostgreSQL does.
func postgresTruncateIdentifier(name string) string {
	if len(name) <= postgresIdentifierMaxBytes {
		return name
	}
	cut := postgresIdentifierMaxBytes
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut]
}

// postgresSearchPathEntries splits a search_path setting into its schema
// names as PostgreSQL resolves them: quoted entries keep their case (with ""
// unescaped), unquoted ones have their ASCII letters folded to lower case,
// and every name is truncated to 63 bytes.
func postgresSearchPathEntries(setting string) []string {
	var entries []string
	var current strings.Builder
	quoted, inQuotes, started := false, false, false
	flush := func() {
		if !started {
			return
		}
		entry := current.String()
		if !quoted {
			entry = postgresFoldIdentifier(strings.TrimSpace(entry))
		}
		if entry != "" {
			entries = append(entries, postgresTruncateIdentifier(entry))
		}
		current.Reset()
		quoted, started = false, false
	}
	for i := 0; i < len(setting); i++ {
		c := setting[i]
		switch {
		case inQuotes && c == '"' && i+1 < len(setting) && setting[i+1] == '"':
			current.WriteByte('"')
			i++
		case c == '"':
			inQuotes = !inQuotes
			quoted, started = true, true
		case !inQuotes && c == ',':
			flush()
		case !inQuotes && (c == ' ' || c == '\t' || c == '\n'):
			if started && !quoted {
				current.WriteByte(c)
			}
		default:
			current.WriteByte(c)
			started = true
		}
	}
	flush()
	return entries
}

// requirePostgresTargetSchema refuses a start unless the first schema the
// configured search_path names exists and the login may use it: PostgreSQL
// itself skips such an entry and resolves names in the next one, so the
// start would otherwise build (or find) the schema somewhere the operator did
// not name. A "$user" entry without a usable schema of that name is skipped,
// as PostgreSQL does. A system schema (pg_catalog, pg_toast, any pg_*,
// information_schema) named first is refused. It returns the target schema.
func (s *SQLiteStore) requirePostgresTargetSchema() (string, error) {
	var setting, login string
	if err := s.db.QueryRow(`SELECT current_setting('search_path'), current_user`).Scan(&setting, &login); err != nil {
		return "", fmt.Errorf("read search_path: %w", err)
	}
	where := "this PostgreSQL database"
	fix := "Create the schema first, or fix search_path in APEXLOAD_DATABASE_URL."
	for _, entry := range postgresSearchPathEntries(setting) {
		name := entry
		if entry == "$user" {
			name = login
		}
		if strings.HasPrefix(name, "pg_temp") {
			continue
		}
		if entry != "$user" && (strings.HasPrefix(name, "pg_") || name == "information_schema") {
			return "", &SchemaRefusalError{Backend: "postgres", Cause: SchemaRefusalSchemaNotUsable, Where: where,
				Detail: fmt.Sprintf("schema %q, the first in its search_path (%s), is a PostgreSQL system schema", name, setting),
				Remedy: "Name the controller's own schema first in search_path in APEXLOAD_DATABASE_URL."}
		}
		var exists, usable bool
		if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = ?),
				COALESCE((SELECT has_schema_privilege(oid, 'USAGE') FROM pg_namespace WHERE nspname = ?), false)`, name, name).Scan(&exists, &usable); err != nil {
			return "", fmt.Errorf("inspect schema %q: %w", name, err)
		}
		if entry == "$user" && (!exists || !usable) {
			continue
		}
		if !exists {
			return "", &SchemaRefusalError{Backend: "postgres", Cause: SchemaRefusalMissingSchema, Where: where,
				Detail: fmt.Sprintf("schema %q, the first in its search_path (%s), does not exist", name, setting), Remedy: fix}
		}
		if !usable {
			return "", &SchemaRefusalError{Backend: "postgres", Cause: SchemaRefusalSchemaNotUsable, Where: where,
				Detail: fmt.Sprintf("schema %q, the first in its search_path (%s), exists but the login %q has no USAGE privilege on it", name, setting, login),
				Remedy: "Grant the login USAGE on the schema (and CREATE for the first start), or fix search_path in APEXLOAD_DATABASE_URL."}
		}
		var current sql.NullString
		if err := s.db.QueryRow(`SELECT current_schema()`).Scan(&current); err != nil {
			return "", fmt.Errorf("read current schema: %w", err)
		}
		if current.String != name {
			return "", &SchemaRefusalError{Backend: "postgres", Cause: SchemaRefusalSchemaNotUsable, Where: where,
				Detail: fmt.Sprintf("its search_path (%s) names schema %q first, but PostgreSQL resolves names in %q", setting, name, current.String),
				Remedy: "Fix search_path in APEXLOAD_DATABASE_URL so that it names the controller's schema first."}
		}
		if s.db.schemaBuild == nil {
			slog.Info("PostgreSQL schema selected", "schema", name, "search_path", setting, "login", login)
		}
		return name, nil
	}
	return "", &SchemaRefusalError{Backend: "postgres", Cause: SchemaRefusalMissingSchema, Where: where,
		Detail: fmt.Sprintf("its search_path (%s) names no existing schema", setting), Remedy: fix}
}
