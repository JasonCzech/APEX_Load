package storage

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Golden catalogs (data-model remediation WP3.3, salvaged from the earlier
// Phase 3 branch). testdata/schema-head.<dialect>.json is the catalog of a
// fresh database at head (the baseline plus every migration), rendered by
// TestSchemaHeadCatalogIsCurrent and TestPostgresSchemaHeadCatalogIsCurrent
// and embedded in the binary. The PostgreSQL file is also the reviewable form
// of the real PostgreSQL schema, which the baseline derives at run time.
//
// Every start compares the live catalog with it (schema_repair.go) and
// reports the differences as SchemaStatus.drift; they never block a start.
// Compared: tables, columns (type, nullability, default; not their order),
// primary keys, foreign keys (with their delete action), indexes (keys,
// uniqueness, predicate, origin), CHECK constraints (their expressions; on
// PostgreSQL their names too) and triggers with their definitions (SQLite:
// the stored CREATE TRIGGER text, body included; PostgreSQL:
// pg_get_triggerdef, so events, UPDATE OF columns, WHEN clause, deferral and
// function). Not compared here: PostgreSQL function bodies and settings
// (postgresTriggerFunctionProblems checks those on every start at the
// baseline), trigger firing modes (postgresTrackingDrift), sequences and
// views.

var (
	//go:embed testdata/schema-head.sqlite.json
	schemaHeadSQLiteCatalogJSON []byte
	//go:embed testdata/schema-head.postgres.json
	schemaHeadPostgresCatalogJSON []byte
)

// SchemaDriftKinds and SchemaDriftProblems are the values SchemaDrift.Kind
// and .Problem take.
var (
	SchemaDriftKinds    = []string{"table", "column", "primary_key", "foreign_key", "index", "check", "trigger", "function", "tracking", "catalog"}
	SchemaDriftProblems = []string{"missing", "unexpected", "changed", "unverified"}
)

// SchemaDrift is one difference between the live schema and this build's
// golden catalog, or one the start's tracking checks found.
type SchemaDrift struct {
	// Kind is table, column, primary_key, foreign_key, index, check, trigger,
	// function, tracking (a revision-tracking check: a trigger's body or
	// firing mode, an insertion-order sequence, rows without a content
	// revision) or catalog (the comparison itself could not run).
	Kind  string `json:"kind"`
	Table string `json:"table,omitempty"`
	Name  string `json:"name,omitempty"`
	// Problem is missing (the golden catalog has it, the database does
	// not), unexpected (the other way round), changed, or unverified (the
	// comparison could not run).
	Problem string `json:"problem"`
	Detail  string `json:"detail,omitempty"`
	// Repairable is set when a start with APEXLOAD_SCHEMA_REPAIR=1
	// re-creates it: a missing index, trigger or function the baseline
	// declares. Everything else needs a hand fix.
	Repairable bool `json:"repairable,omitempty"`
}

func (d SchemaDrift) String() string {
	parts := []string{d.Problem, d.Kind}
	if d.Table != "" {
		parts = append(parts, d.Table)
	}
	if d.Name != "" {
		parts = append(parts, d.Name)
	}
	text := strings.Join(parts, " ")
	if d.Detail != "" {
		text += ": " + d.Detail
	}
	return text
}

// schemaGoldenCatalog is the file format of a golden catalog.
type schemaGoldenCatalog struct {
	Dialect string `json:"dialect"`
	// Version and Fingerprint name the head release the catalog describes:
	// a golden catalog of another head is not compared.
	Version     int                 `json:"version"`
	Fingerprint string              `json:"fingerprint"`
	Tables      []schemaGoldenTable `json:"tables"`
}

type schemaGoldenTable struct {
	Name        string                   `json:"name"`
	PrimaryKey  []string                 `json:"primary_key,omitempty"`
	Columns     []schemaGoldenColumn     `json:"columns"`
	ForeignKeys []schemaGoldenForeignKey `json:"foreign_keys,omitempty"`
	Indexes     []schemaGoldenIndex      `json:"indexes,omitempty"`
	Checks      []string                 `json:"checks,omitempty"`
	Triggers    []schemaGoldenTrigger    `json:"triggers,omitempty"`
	Unlogged    bool                     `json:"unlogged,omitempty"`
}

// schemaGoldenTrigger is a trigger with its definition as
// CatalogTable.TriggerDefinitions holds it.
type schemaGoldenTrigger struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

type schemaGoldenColumn struct {
	Name    string  `json:"name"`
	Type    string  `json:"type"`
	NotNull bool    `json:"not_null,omitempty"`
	Default *string `json:"default,omitempty"`
}

type schemaGoldenForeignKey struct {
	Name          string   `json:"name,omitempty"`
	Columns       []string `json:"columns"`
	ParentTable   string   `json:"parent_table"`
	ParentColumns []string `json:"parent_columns"`
	OnDelete      string   `json:"on_delete"`
	// OnUpdate is omitted for NO ACTION; Deferrable, Deferred and NotValid
	// for false.
	OnUpdate   string `json:"on_update,omitempty"`
	Deferrable bool   `json:"deferrable,omitempty"`
	Deferred   bool   `json:"deferred,omitempty"`
	NotValid   bool   `json:"not_valid,omitempty"`
}

type schemaGoldenIndex struct {
	Name        string   `json:"name"`
	Columns     []string `json:"columns"`
	Descending  []bool   `json:"descending,omitempty"`
	Expressions []string `json:"expressions,omitempty"`
	Unique      bool     `json:"unique,omitempty"`
	Predicate   string   `json:"predicate,omitempty"`
	Origin      string   `json:"origin"`
	// Collations are SQLite's non-default key collations; Definition is
	// PostgreSQL's pg_get_indexdef from USING on (catalog.CatalogIndex).
	Collations []string `json:"collations,omitempty"`
	Definition string   `json:"definition,omitempty"`
}

// goldenCatalogFromLive converts a live catalog into the golden form of the
// release head.
func goldenCatalogFromLive(catalog *SchemaCatalog, head schemaRelease) schemaGoldenCatalog {
	golden := schemaGoldenCatalog{Dialect: catalog.Dialect, Version: head.Version, Fingerprint: head.Fingerprint}
	for _, name := range catalog.TableNames() {
		table := catalog.Tables[name]
		names := append([]string(nil), table.Triggers...)
		sort.Strings(names)
		var triggers []schemaGoldenTrigger
		for _, trigger := range names {
			triggers = append(triggers, schemaGoldenTrigger{Name: trigger, Definition: table.TriggerDefinitions[trigger]})
		}
		checks := append([]string(nil), table.Checks...)
		sort.Strings(checks)
		entry := schemaGoldenTable{Name: name, PrimaryKey: table.PrimaryKey, Checks: checks, Triggers: triggers, Unlogged: table.Unlogged}
		columns := append([]CatalogColumn(nil), table.Columns...)
		// Column order is not compared.
		sort.SliceStable(columns, func(i, j int) bool { return columns[i].Name < columns[j].Name })
		for _, column := range columns {
			value := schemaGoldenColumn{Name: column.Name, Type: column.FullType(), NotNull: !column.Nullable}
			if column.HasDefault {
				value.Default = &column.Default
			}
			entry.Columns = append(entry.Columns, value)
		}
		for _, key := range table.ForeignKeys {
			value := schemaGoldenForeignKey{
				Name: key.Name, Columns: key.Columns, ParentTable: key.ParentTable, ParentColumns: key.ParentColumns, OnDelete: key.OnDelete,
				Deferrable: key.Deferrable, Deferred: key.Deferred, NotValid: key.NotValid,
			}
			if key.OnUpdate != "" && key.OnUpdate != "NO ACTION" {
				value.OnUpdate = key.OnUpdate
			}
			entry.ForeignKeys = append(entry.ForeignKeys, value)
		}
		sort.SliceStable(entry.ForeignKeys, func(i, j int) bool {
			return goldenForeignKeyShape(entry.ForeignKeys[i]) < goldenForeignKeyShape(entry.ForeignKeys[j])
		})
		for _, index := range table.Indexes {
			value := schemaGoldenIndex{Name: index.Name, Columns: index.Columns, Unique: index.Unique, Predicate: index.Predicate, Origin: index.Origin,
				Definition: index.Definition}
			for _, collation := range index.Collations {
				if collation != "" {
					value.Collations = index.Collations
					break
				}
			}
			for _, descending := range index.Descending {
				if descending {
					value.Descending = index.Descending
					break
				}
			}
			for _, expression := range index.Expressions {
				if expression != "" {
					value.Expressions = index.Expressions
					break
				}
			}
			entry.Indexes = append(entry.Indexes, value)
		}
		sort.SliceStable(entry.Indexes, func(i, j int) bool { return entry.Indexes[i].Name < entry.Indexes[j].Name })
		golden.Tables = append(golden.Tables, entry)
	}
	return golden
}

func goldenForeignKeyShape(key schemaGoldenForeignKey) string {
	return "(" + strings.Join(key.Columns, ", ") + ") -> " + key.ParentTable + "(" + strings.Join(key.ParentColumns, ", ") + ")"
}

// catalog converts the golden form back into a catalog for comparison.
func (g schemaGoldenCatalog) catalog() *SchemaCatalog {
	catalog := &SchemaCatalog{Dialect: g.Dialect, Tables: make(map[string]*CatalogTable, len(g.Tables))}
	for _, entry := range g.Tables {
		table := &CatalogTable{Name: entry.Name, PrimaryKey: entry.PrimaryKey, Checks: entry.Checks, Unlogged: entry.Unlogged}
		for _, trigger := range entry.Triggers {
			table.Triggers = append(table.Triggers, trigger.Name)
			if table.TriggerDefinitions == nil {
				table.TriggerDefinitions = map[string]string{}
			}
			table.TriggerDefinitions[trigger.Name] = trigger.Definition
		}
		for _, column := range entry.Columns {
			value := CatalogColumn{Name: column.Name, Type: column.Type, Nullable: !column.NotNull}
			if column.Default != nil {
				value.Default, value.HasDefault = *column.Default, true
			}
			for position, key := range entry.PrimaryKey {
				if key == column.Name {
					value.PrimaryKeyPosition = position + 1
				}
			}
			table.Columns = append(table.Columns, value)
		}
		for _, key := range entry.ForeignKeys {
			onUpdate := key.OnUpdate
			if onUpdate == "" {
				onUpdate = "NO ACTION"
			}
			table.ForeignKeys = append(table.ForeignKeys, CatalogForeignKey{
				Name: key.Name, Columns: key.Columns, ParentTable: key.ParentTable, ParentColumns: key.ParentColumns, OnDelete: key.OnDelete,
				OnUpdate: onUpdate, Deferrable: key.Deferrable, Deferred: key.Deferred, NotValid: key.NotValid,
			})
		}
		for _, index := range entry.Indexes {
			value := CatalogIndex{Name: index.Name, Columns: index.Columns, Unique: index.Unique, Predicate: index.Predicate,
				Partial: index.Predicate != "", Origin: index.Origin, Collations: index.Collations, Definition: index.Definition}
			value.Descending = index.Descending
			if len(value.Descending) == 0 {
				value.Descending = make([]bool, len(index.Columns))
			}
			value.Expressions = index.Expressions
			if len(value.Expressions) == 0 {
				value.Expressions = make([]string, len(index.Columns))
			}
			for _, column := range index.Columns {
				if column == "" {
					value.Expression = true
				}
			}
			table.Indexes = append(table.Indexes, value)
		}
		catalog.Tables[entry.Name] = table
	}
	return catalog
}

// marshalSchemaGoldenCatalog writes the golden file: one table per block and
// one column, key or index per line, so a schema change reads as a small diff.
func marshalSchemaGoldenCatalog(golden schemaGoldenCatalog) ([]byte, error) {
	var out bytes.Buffer
	leaf := func(value any) (string, error) {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		// Predicates and defaults hold < > and &; keep them readable.
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			return "", err
		}
		return strings.TrimSuffix(encoded.String(), "\n"), nil
	}
	list := func(indent, key string, items []any, last bool) error {
		fmt.Fprintf(&out, "%s%q: [", indent, key)
		for i, item := range items {
			encoded, err := leaf(item)
			if err != nil {
				return err
			}
			separator := ","
			if i == len(items)-1 {
				separator = ""
			}
			fmt.Fprintf(&out, "\n%s  %s%s", indent, encoded, separator)
		}
		closing := "],"
		if last {
			closing = "]"
		}
		if len(items) > 0 {
			fmt.Fprintf(&out, "\n%s%s\n", indent, closing)
		} else {
			fmt.Fprintf(&out, "%s\n", closing)
		}
		return nil
	}
	asAny := func(n int, item func(int) any) []any {
		items := make([]any, n)
		for i := range items {
			items[i] = item(i)
		}
		return items
	}
	fmt.Fprintf(&out, "{\n  \"dialect\": %q,\n  \"version\": %d,\n  \"fingerprint\": %q,\n  \"tables\": [\n", golden.Dialect, golden.Version, golden.Fingerprint)
	for t, table := range golden.Tables {
		name, err := leaf(table.Name)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&out, "    {\n      \"name\": %s,\n", name)
		if len(table.PrimaryKey) > 0 {
			key, err := leaf(table.PrimaryKey)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&out, "      \"primary_key\": %s,\n", key)
		}
		var sections []func(last bool) error
		columns := asAny(len(table.Columns), func(i int) any { return table.Columns[i] })
		sections = append(sections, func(last bool) error { return list("      ", "columns", columns, last) })
		if len(table.ForeignKeys) > 0 {
			keys := asAny(len(table.ForeignKeys), func(i int) any { return table.ForeignKeys[i] })
			sections = append(sections, func(last bool) error { return list("      ", "foreign_keys", keys, last) })
		}
		if len(table.Indexes) > 0 {
			indexes := asAny(len(table.Indexes), func(i int) any { return table.Indexes[i] })
			sections = append(sections, func(last bool) error { return list("      ", "indexes", indexes, last) })
		}
		if len(table.Checks) > 0 {
			checks := asAny(len(table.Checks), func(i int) any { return table.Checks[i] })
			sections = append(sections, func(last bool) error { return list("      ", "checks", checks, last) })
		}
		if len(table.Triggers) > 0 {
			triggers := asAny(len(table.Triggers), func(i int) any { return table.Triggers[i] })
			sections = append(sections, func(last bool) error { return list("      ", "triggers", triggers, last) })
		}
		for i, section := range sections {
			if err := section(i == len(sections)-1); err != nil {
				return nil, err
			}
		}
		if t == len(golden.Tables)-1 {
			out.WriteString("    }\n")
		} else {
			out.WriteString("    },\n")
		}
	}
	out.WriteString("  ]\n}\n")
	// The hand-written layout must still be valid JSON.
	var check schemaGoldenCatalog
	if err := json.Unmarshal(out.Bytes(), &check); err != nil {
		return nil, fmt.Errorf("golden catalog layout is not valid JSON: %w", err)
	}
	return out.Bytes(), nil
}

func parseSchemaGoldenCatalog(data []byte) (schemaGoldenCatalog, error) {
	var golden schemaGoldenCatalog
	err := json.Unmarshal(data, &golden)
	return golden, err
}

var parsedSchemaGoldenCatalogs = sync.OnceValues(func() (map[storeDialect]schemaGoldenCatalog, error) {
	parsed := map[storeDialect]schemaGoldenCatalog{}
	for dialect, data := range map[storeDialect][]byte{storeDialectSQLite: schemaHeadSQLiteCatalogJSON, storeDialectPostgres: schemaHeadPostgresCatalogJSON} {
		golden, err := parseSchemaGoldenCatalog(data)
		if err != nil {
			return nil, fmt.Errorf("parse golden %s catalog: %w", dialect, err)
		}
		parsed[dialect] = golden
	}
	return parsed, nil
})

// schemaGoldenCatalogFor returns this build's golden catalog for a dialect.
// Tests that install their own migration registry replace it.
var schemaGoldenCatalogFor = func(dialect storeDialect) (schemaGoldenCatalog, error) {
	parsed, err := parsedSchemaGoldenCatalogs()
	if err != nil {
		return schemaGoldenCatalog{}, err
	}
	golden, ok := parsed[dialect]
	if !ok {
		return golden, fmt.Errorf("no golden catalog for %s", dialect)
	}
	return golden, nil
}

// schemaCompareOptions are the differences compareSchemaCatalogs ignores.
type schemaCompareOptions struct {
	// pendingIndexes are the indexes (table.name) the online builder still
	// has to create or rebuild.
	pendingIndexes map[string]bool
	// hypertables maps each TimescaleDB hypertable to its time column, and
	// hypertableSpaces to its space-partitioning columns. TimescaleDB makes
	// the time column NOT NULL and creates the indexes
	// <table>_<time>_idx and <table>_<space>_<time>_idx and the
	// ts_insert_blocker trigger; nothing else on a hypertable is excused.
	hypertables      map[string]string
	hypertableSpaces map[string][]string
}

// compareSchemaCatalogs lists every difference between the golden catalog
// want and the live catalog got, sorted. Column order and index validity are
// not compared.
func compareSchemaCatalogs(want, got *SchemaCatalog, options schemaCompareOptions) []SchemaDrift {
	var drift []SchemaDrift
	add := func(kind, table, name, problem, detail string) {
		drift = append(drift, SchemaDrift{Kind: kind, Table: table, Name: name, Problem: problem, Detail: detail})
	}
	sameColumn := func(want, live CatalogColumn, ignoreNullable bool) bool {
		return live.FullType() == want.FullType() && (ignoreNullable || live.Nullable == want.Nullable) && live.HasDefault == want.HasDefault && live.Default == want.Default
	}
	for _, name := range want.TableNames() {
		wantTable, gotTable := want.Tables[name], got.Table(name)
		if gotTable == nil {
			add("table", name, "", "missing", "")
			continue
		}
		timeColumn, owned := options.hypertables[name]
		spaces := options.hypertableSpaces[name]
		for _, column := range wantTable.Columns {
			live := gotTable.Column(column.Name)
			if live == nil {
				add("column", name, column.Name, "missing", describeCatalogColumn(column))
				continue
			}
			ignoreNullable := owned && column.Name == timeColumn && !live.Nullable
			if !sameColumn(column, *live, ignoreNullable) {
				add("column", name, column.Name, "changed", fmt.Sprintf("want %s, have %s", describeCatalogColumn(column), describeCatalogColumn(*live)))
			}
		}
		for _, column := range gotTable.Columns {
			if wantTable.Column(column.Name) == nil {
				add("column", name, column.Name, "unexpected", describeCatalogColumn(column))
			}
		}
		if wantTable.Unlogged != gotTable.Unlogged {
			add("table", name, "", "changed", fmt.Sprintf("want unlogged=%t, have unlogged=%t (an UNLOGGED table is emptied by a crash and not replicated)", wantTable.Unlogged, gotTable.Unlogged))
		}
		if strings.Join(wantTable.PrimaryKey, ",") != strings.Join(gotTable.PrimaryKey, ",") {
			add("primary_key", name, "", "changed", fmt.Sprintf("want (%s), have (%s)", strings.Join(wantTable.PrimaryKey, ", "), strings.Join(gotTable.PrimaryKey, ", ")))
		}
		wantKeys, gotKeys := catalogForeignKeysByShape(wantTable), catalogForeignKeysByShape(gotTable)
		for _, shape := range sortedMapKeys(wantKeys) {
			key := wantKeys[shape]
			live, ok := gotKeys[shape]
			switch {
			case !ok:
				add("foreign_key", name, key.Name, "missing", shape+" ON DELETE "+key.OnDelete)
			case describeCatalogForeignKey(live) != describeCatalogForeignKey(key):
				add("foreign_key", name, key.Name, "changed", fmt.Sprintf("%s: want %s, have %s", shape, describeCatalogForeignKey(key), describeCatalogForeignKey(live)))
			}
		}
		for _, shape := range sortedMapKeys(gotKeys) {
			if _, ok := wantKeys[shape]; !ok {
				add("foreign_key", name, gotKeys[shape].Name, "unexpected", shape+" "+describeCatalogForeignKey(gotKeys[shape]))
			}
		}
		for _, index := range wantTable.Indexes {
			if options.pendingIndexes[name+"."+index.Name] {
				continue
			}
			live := gotTable.Index(index.Name)
			switch {
			case live == nil:
				add("index", name, index.Name, "missing", describeCatalogIndex(index))
			case describeCatalogIndex(*live) != describeCatalogIndex(index):
				add("index", name, index.Name, "changed", fmt.Sprintf("want %s, have %s", describeCatalogIndex(index), describeCatalogIndex(*live)))
			}
		}
		for _, index := range gotTable.Indexes {
			if wantTable.Index(index.Name) == nil && !options.pendingIndexes[name+"."+index.Name] && !(owned && timescaleOwnedIndex(name, index, timeColumn, spaces)) {
				add("index", name, index.Name, "unexpected", describeCatalogIndex(index))
			}
		}
		wantTriggers, gotTriggers := stringSetOf(wantTable.Triggers...), stringSetOf(gotTable.Triggers...)
		for _, trigger := range wantTable.Triggers {
			if !gotTriggers[trigger] {
				add("trigger", name, trigger, "missing", "")
			}
		}
		for _, trigger := range gotTable.Triggers {
			if !wantTriggers[trigger] && !(owned && timescaleOwnedTrigger(trigger)) {
				add("trigger", name, trigger, "unexpected", "")
			}
		}
		// A trigger re-created with other events, another UPDATE OF list or
		// WHEN clause, or (SQLite) another body is not the baseline's.
		for _, trigger := range wantTable.Triggers {
			want, have := wantTable.TriggerDefinitions[trigger], gotTable.TriggerDefinitions[trigger]
			if gotTriggers[trigger] && want != "" && have != want {
				add("trigger", name, trigger, "changed", fmt.Sprintf("want %s, have %s", want, have))
			}
		}
		wantChecks, gotChecks := stringSetOf(wantTable.Checks...), stringSetOf(gotTable.Checks...)
		for _, check := range wantTable.Checks {
			if !gotChecks[check] {
				add("check", name, "", "missing", check)
			}
		}
		for _, check := range gotTable.Checks {
			if !wantChecks[check] {
				add("check", name, "", "unexpected", check)
			}
		}
	}
	for _, name := range got.TableNames() {
		if want.Table(name) == nil {
			add("table", name, "", "unexpected", "")
		}
	}
	sortSchemaDrift(drift)
	return drift
}

func sortSchemaDrift(drift []SchemaDrift) {
	sort.SliceStable(drift, func(i, j int) bool {
		if drift[i].Table != drift[j].Table {
			return drift[i].Table < drift[j].Table
		}
		if drift[i].Kind != drift[j].Kind {
			return drift[i].Kind < drift[j].Kind
		}
		if drift[i].Name != drift[j].Name {
			return drift[i].Name < drift[j].Name
		}
		return drift[i].Detail < drift[j].Detail
	})
}

// timescaleOwnedIndex and timescaleOwnedTrigger match what TimescaleDB adds
// to a hypertable: the non-unique indexes create_hypertable makes,
// <table>_<time>_idx and, per space dimension, <table>_<space>_<time>_idx,
// and the ts_insert_blocker trigger. Anything else on a hypertable (an
// operator's index PostgreSQL named <table>_<columns>_idx included) is
// compared like any other table.
func timescaleOwnedIndex(table string, index CatalogIndex, timeColumn string, spaces []string) bool {
	if index.Unique || timeColumn == "" {
		return false
	}
	if index.Name == table+"_"+timeColumn+"_idx" {
		return true
	}
	for _, space := range spaces {
		if index.Name == table+"_"+space+"_"+timeColumn+"_idx" {
			return true
		}
	}
	return false
}

func timescaleOwnedTrigger(trigger string) bool {
	return trigger == "ts_insert_blocker"
}

// describeCatalogForeignKey is the comparable text of a foreign key's name
// and behaviour.
func describeCatalogForeignKey(key CatalogForeignKey) string {
	text := key.Name + " ON DELETE " + key.OnDelete
	if update := key.OnUpdate; update != "" && update != "NO ACTION" {
		text += " ON UPDATE " + update
	}
	if key.Deferrable {
		text += " DEFERRABLE"
		if key.Deferred {
			text += " INITIALLY DEFERRED"
		}
	}
	if key.NotValid {
		text += " NOT VALID"
	}
	return strings.TrimSpace(text)
}

func describeCatalogColumn(column CatalogColumn) string {
	text := column.FullType()
	if !column.Nullable {
		text += " NOT NULL"
	}
	if column.HasDefault {
		text += " DEFAULT " + column.Default
	}
	return text
}

// describeCatalogIndex is the comparable text of an index: its keys in
// order (an expression key by its text), uniqueness, predicate and origin.
func describeCatalogIndex(index CatalogIndex) string {
	keys := make([]string, len(index.Columns))
	for i, column := range index.Columns {
		key := column
		if key == "" && i < len(index.Expressions) {
			key = "(" + index.Expressions[i] + ")"
		}
		if i < len(index.Collations) && index.Collations[i] != "" {
			key += " COLLATE " + index.Collations[i]
		}
		if i < len(index.Descending) && index.Descending[i] {
			key += " DESC"
		}
		keys[i] = key
	}
	text := "(" + strings.Join(keys, ", ") + ")"
	if index.Unique {
		text = "UNIQUE " + text
	}
	if index.Predicate != "" {
		text += " WHERE " + index.Predicate
	}
	if index.Definition != "" {
		text += " {" + index.Definition + "}"
	}
	return text + " [" + index.Origin + "]"
}

// catalogForeignKeysByShape keys a table's foreign keys by their columns and
// parent, which is how SQLite identifies its unnamed keys.
func catalogForeignKeysByShape(table *CatalogTable) map[string]CatalogForeignKey {
	keys := make(map[string]CatalogForeignKey, len(table.ForeignKeys))
	for _, key := range table.ForeignKeys {
		keys["("+strings.Join(key.Columns, ", ")+") -> "+key.ParentTable+"("+strings.Join(key.ParentColumns, ", ")+")"] = key
	}
	return keys
}

func sortedMapKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
