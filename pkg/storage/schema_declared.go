package storage

import (
	"regexp"
	"strings"
)

// The baseline's declared indexes, triggers and PostgreSQL trigger
// functions, with the statements that create them: what repair mode
// re-creates, what the online index builder rebuilds, and what the drift
// report marks repairable (data-model remediation WP3.3). The baseline is
// sealed (WP3.7); until the first migration the declared schema is the
// baseline, and a declared schema as of each migration is added with that
// migration.

// sqlCodeOnly is the statement without its quoted literals, comments and
// dollar-quoted bodies.
func sqlCodeOnly(statement string) string {
	var code strings.Builder
	rewriteSQLCodeSegments(statement, func(segment string) string {
		code.WriteString(segment)
		code.WriteString(" ")
		return segment
	})
	return code.String()
}

var (
	declaredUniqueIndex         = regexp.MustCompile(`(?is)^\s*CREATE\s+UNIQUE\s+INDEX\b`)
	createIndexStatementPattern = regexp.MustCompile(`(?is)^(\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+)(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z0-9_]*)\s+ON\s+([a-z_][a-z0-9_]*)(.*)$`)
)

// declaredIndex is a baseline or migration index, with the statement the dialect builds
// before rewriteSQL: SQLite spelling, rewritten for PostgreSQL where it runs
// there, or the index's PostgreSQL statement (schemaIndex.postgres).
type declaredIndex struct {
	name, table string
	query       string
	unique      bool
}

// declaredSchemaIndexes are the schema's declared indexes up to head: the index wave's
// (schemaIndexes), every CREATE INDEX among the baseline's table statements, and every
// CREATE INDEX declared by a registered migration.
func declaredSchemaIndexes(dialect storeDialect) []declaredIndex {
	return declaredSchemaIndexesUpTo(dialect, currentSchemaRelease(dialect).Version)
}

func declaredSchemaIndexesUpTo(dialect storeDialect, maxVersion int) []declaredIndex {
	var indexes []declaredIndex
	seen := map[string]bool{}
	add := func(query string) {
		match := createIndexIfNotExistsPattern.FindStringSubmatch(query)
		if match == nil || seen[strings.ToLower(match[1])] {
			return
		}
		seen[strings.ToLower(match[1])] = true
		indexes = append(indexes, declaredIndex{name: match[1], table: strings.ToLower(match[2]), query: query,
			unique: declaredUniqueIndex.MatchString(query)})
	}
	for _, index := range append([]schemaIndex{dataPoolRowsPageIndex}, schemaIndexes...) {
		add(index.statement(dialect))
	}
	for _, statement := range schemaCreateTableStatementsFor(storeDialectSQLite) {
		add(statement)
	}
	for _, migration := range schemaMigrations {
		if migration.version > maxVersion {
			continue
		}
		for _, statement := range migration.statements(dialect) {
			match := createIndexStatementPattern.FindStringSubmatch(statement)
			if match == nil {
				continue
			}
			normalized := match[1] + "IF NOT EXISTS " + match[2] + " ON " + match[3] + match[4]
			add(normalized)
		}
	}
	return indexes
}

// declaredRoutine is a baseline trigger or PostgreSQL function, with the
// statement that creates it on the dialect.
type declaredRoutine struct {
	kind        string // "trigger" or "function"
	name, table string
	statement   string
}

// declaredSchemaRoutines are the baseline's functions (PostgreSQL) and
// triggers on the dialect.
func declaredSchemaRoutines(dialect storeDialect) []declaredRoutine {
	return baselineDeclaredRoutines(dialect)
}

// baselineDeclaredRoutines are the baseline's functions (PostgreSQL) and
// triggers, with the statements the baseline build runs.
func baselineDeclaredRoutines(dialect storeDialect) []declaredRoutine {
	var routines []declaredRoutine
	if dialect == storeDialectPostgres {
		for _, tracking := range postgresDeferredRevisionTrackings() {
			routines = append(routines, declaredRoutine{kind: "function", name: strings.TrimSuffix(tracking.function, "()"), statement: rewriteSQL(tracking.functionSQL, dialect)})
			for _, table := range tracking.tables {
				name := tracking.triggerName(table)
				routines = append(routines, declaredRoutine{kind: "trigger", name: name, table: table, statement: rewriteSQL(tracking.triggerSQL(name, table), dialect)})
			}
		}
		for _, function := range postgresScriptRevisionFunctions() {
			routines = append(routines, declaredRoutine{kind: "function", name: function.name, statement: rewriteSQL(postgresScriptRevisionFunctionSQL(function), dialect)})
		}
		for _, trigger := range postgresScriptRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: rewriteSQL(postgresScriptRevisionTriggerSQL(trigger), dialect)})
		}
		for _, function := range postgresScenarioRevisionFunctions() {
			routines = append(routines, declaredRoutine{kind: "function", name: function.name, statement: rewriteSQL(postgresScenarioRevisionFunctionSQL(function), dialect)})
		}
		for _, trigger := range postgresScenarioRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: rewriteSQL(postgresScenarioRevisionTriggerSQL(trigger), dialect)})
		}
	} else {
		for _, triggers := range sqliteRevisionTriggerSets() {
			for _, trigger := range triggers {
				routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: trigger.sql})
			}
		}
		for _, trigger := range sqliteScriptRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: trigger.sql})
		}
		for _, trigger := range sqliteScenarioRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: trigger.sql})
		}
	}
	return routines
}
