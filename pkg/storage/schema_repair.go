package storage

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Drift report and repair mode (data-model remediation WP3.3).
//
// A start issues no DDL against a database at head, so an object dropped by
// hand, a failed restore or a partial manual fix stays as it is (decision
// D2). Every start therefore compares the live catalog with this build's
// golden catalog (schema_golden.go) and runs the revision-tracking checks
// (schema_drift.go), logs what differs and keeps it, with the time of the
// check, for SchemaStatus.drift. Drift never blocks a start (one exception
// below). The comparison reuses the catalog init() already read, so an
// up-to-date restart issues no statement for it.
//
// Repair mode (APEXLOAD_SCHEMA_REPAIR=1) re-creates, from the baseline
// (schema_declared.go), only what is missing: indexes (on PostgreSQL through the
// online builder), triggers and PostgreSQL trigger functions, each on its own
// savepoint so one that cannot be made does not undo the others; everything
// else is reported only. An object the store may not create (a read-only
// file or open, a standby, a read-only session, no CREATE on the schema, a
// table the login does not own or may not add triggers to) is reported, with
// the reason, and not marked repairable.
//
// The exception: a PostgreSQL revision-tracking function that does not exist
// is refused at start (trigger_functions_changed) outside repair mode, and
// in repair mode only let through to be re-created. If repair mode could not
// re-create it, the start is refused after all, unless the login may not
// write rows at all (then no write can miss a revision bump).

// schemaRepairEnv turns repair mode on for one start.
const schemaRepairEnv = "APEXLOAD_SCHEMA_REPAIR"

func schemaRepairRequested() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(schemaRepairEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// queueOnlineSchemaWork gives the PostgreSQL online builder, from the catalog
// init() already read, every baseline index the catalog shows invalid (the leftover of a
// build that failed or was cancelled). It queues nothing on a store that may
// not build it (a standby, a read-only session, a table the login does not
// own), and checks that only when there is something to queue. SQLite builds
// every index in place.
func (s *SQLiteStore) queueOnlineSchemaWork() error {
	if s.db.dialect != storeDialectPostgres {
		return nil
	}
	catalog, err := s.bootCatalog()
	if err != nil {
		return fmt.Errorf("read schema catalog: %w", err)
	}
	var tasks []onlineSchemaTask
	var building map[string]bool
	for _, index := range declaredSchemaIndexes(storeDialectPostgres) {
		table := catalog.Table(index.table)
		if table == nil {
			continue
		}
		live := table.Index(index.name)
		if live != nil && live.Invalid && building == nil {
			// Read once, and only when an index is invalid: an invalid
			// index another session is building right now is its build in
			// progress (pending_indexes: building), not a leftover.
			if building, err = s.postgresIndexesBeingBuilt(); err != nil {
				return fmt.Errorf("read index builds in progress: %w", err)
			}
		}
		switch {
		case live != nil && live.Invalid && building[index.table+"."+index.name]:
		case live != nil && live.Invalid && index.unique:
			// Never dropped to rebuild: reported as drift instead.
			s.boot.invalidUnique = append(s.boot.invalidUnique, SchemaDrift{Kind: "index", Table: index.table, Name: index.name, Problem: "changed",
				Detail: "the UNIQUE index is invalid (a build that failed, likely on duplicate rows); it is not rebuilt automatically: remove the duplicates, then REINDEX INDEX CONCURRENTLY it"})
		case live != nil && live.Invalid:
			tasks = append(tasks, onlineSchemaTask{action: onlineSchemaRebuild, name: index.name, table: index.table, query: index.query})
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	if writable, reason := s.schemaRepairWritable(); !writable {
		slog.Warn("schema index work is pending but this controller may not build indexes; it is left in the schema status (pending_indexes)",
			"pending", len(tasks), "reason", reason)
		return nil
	}
	for _, task := range tasks {
		if reason := s.postgresObjectBlocker("index", task.table); reason != "" {
			slog.Warn("schema index work is pending but this controller may not build it; it is left in the schema status (pending_indexes)",
				"index", task.name, "table", task.table, "reason", reason)
			continue
		}
		s.onlineSchema.queue(task)
	}
	return nil
}

// postgresIndexesBeingBuilt are the invalid indexes of the schema another
// session is building right now, keyed table.name.
func (s *SQLiteStore) postgresIndexesBeingBuilt() (map[string]bool, error) {
	rows, err := s.db.Query(postgresIndexBuildsCTE + `SELECT t.relname, i.relname FROM pg_catalog.pg_index x
		JOIN pg_catalog.pg_class i ON i.oid = x.indexrelid
		JOIN pg_catalog.pg_class t ON t.oid = x.indrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = i.relnamespace
		WHERE n.nspname = current_schema() AND NOT x.indisvalid AND ` + postgresIndexBuildInProgressSQL)
	if err != nil {
		return nil, err
	}
	building := map[string]bool{}
	err = collectRows(rows, func(rows *sql.Rows) error {
		var table, name string
		if err := rows.Scan(&table, &name); err != nil {
			return err
		}
		building[table+"."+name] = true
		return nil
	})
	return building, err
}

// schemaDriftRecord is the drift a start recorded and when it checked.
type schemaDriftRecord struct {
	drift     []SchemaDrift
	checkedAt time.Time
}

// verifySchemaAgainstGolden is init()'s drift step: in repair mode re-create
// what is missing, then compare the live catalog with the golden one, run
// the tracking checks, and record and log the drift. It never fails: a
// comparison that cannot run is itself reported (unverified).
func (s *SQLiteStore) verifySchemaAgainstGolden() {
	unverified := func(what string, err error) {
		drift := []SchemaDrift{{Kind: "catalog", Problem: "unverified", Detail: what + ": " + err.Error()}}
		s.recordSchemaDrift(drift)
		s.logSchemaDrift(drift)
	}
	live, err := s.bootCatalog()
	if err != nil {
		unverified("the live catalog could not be read", err)
		return
	}
	if s.boot != nil && s.boot.repair {
		if s.repairSchema(live) {
			s.schemaChanged()
			if live, err = s.bootCatalog(); err != nil {
				unverified("the live catalog could not be read after repair", err)
				return
			}
		}
	}
	drift, verified := s.goldenDrift(live)
	tracking, err := s.schemaTrackingDrift()
	if err != nil {
		drift = append(drift, SchemaDrift{Kind: "tracking", Problem: "unverified", Detail: "the revision-tracking checks could not run: " + err.Error()})
	}
	drift = append(drift, trackingDriftEntries(tracking, verified)...)
	if s.boot != nil {
		drift = append(drift, s.boot.invalidUnique...)
		for _, function := range s.boot.missingFunctions {
			if s.postgresFunctionExists(function) {
				continue
			}
			detail := "a revision-tracking trigger function"
			if reason := s.boot.repairFailures["function:."+function]; reason != "" {
				detail += "; repair mode could not re-create it: " + reason
			}
			drift = append(drift, SchemaDrift{Kind: "function", Name: function, Problem: "missing", Detail: detail})
		}
	}
	s.markRepairable(drift)
	s.recordSchemaDrift(drift)
	s.logSchemaDrift(drift)
}

// requireTrackingFunctions is the check after repair mode: a PostgreSQL
// revision-tracking function the start let through to be re-created and
// that is still missing refuses the start, unless the login may not write
// rows at all.
func (s *SQLiteStore) requireTrackingFunctions() error {
	if s.boot == nil || len(s.boot.missingFunctions) == 0 {
		return nil
	}
	// Re-created means the function and every trigger that calls it.
	catalog, err := s.bootCatalog()
	if err != nil {
		return fmt.Errorf("read schema catalog: %w", err)
	}
	var still, reasons []string
	for _, function := range s.boot.missingFunctions {
		var problems []string
		if !s.postgresFunctionExists(function) {
			problems = append(problems, "the function")
			if reason := s.boot.repairFailures["function:."+function]; reason != "" {
				reasons = append(reasons, function+": "+reason)
			}
		}
		for trigger, target := range postgresExpectedTriggersUpTo(currentSchemaRelease(storeDialectPostgres).Version) {
			if target[1] != function {
				continue
			}
			present := false
			for _, name := range catalog.Table(target[0]).triggerNames() {
				if name == trigger {
					present = true
				}
			}
			if !present {
				problems = append(problems, "trigger "+trigger+" on "+target[0])
				if reason := s.boot.repairFailures["trigger:"+target[0]+"."+trigger]; reason != "" {
					reasons = append(reasons, trigger+": "+reason)
				}
			}
		}
		if len(problems) != 0 {
			still = append(still, function)
		}
	}
	if len(still) == 0 {
		return nil
	}
	mayWrite, reason, err := s.postgresMayWriteRows()
	if err != nil {
		return err
	}
	if !mayWrite {
		slog.Warn("revision-tracking trigger functions are missing and repair mode could not re-create them; the start continues because this controller may not write rows",
			"functions", strings.Join(still, ", "), "reason", reason)
		return nil
	}
	detail := fmt.Sprintf("%d of its revision-tracking trigger functions were missing (%s), and repair mode could not re-create them and all their triggers", len(still), strings.Join(still, ", "))
	if len(reasons) != 0 {
		detail += " (" + strings.Join(reasons, "; ") + ")"
	}
	refusal := s.refuseSchemaStart(SchemaRefusalTriggerFunctionsChanged, detail).(*SchemaRefusalError)
	refusal.Reason = SchemaRefusalReasonFunctionsMissing
	refusal.Remedy = "Start once with " + schemaRepairEnv + "=1 and a login that may create functions in the schema and owns its tables (the schema owner), which re-creates the functions and their triggers; or restore the schema from a backup."
	return refusal
}

// goldenDrift compares live with the golden catalog of this build's head;
// verified is false when there is no golden catalog for it.
func (s *SQLiteStore) goldenDrift(live *SchemaCatalog) ([]SchemaDrift, bool) {
	// First, whatever the comparison can do: the online builder needs the
	// hypertables even when there is no golden catalog to compare with.
	hypertables, spaces := s.timescaleHypertableColumns(live)
	golden, err := schemaGoldenCatalogFor(s.db.dialect)
	if err != nil {
		return []SchemaDrift{{Kind: "catalog", Problem: "unverified", Detail: "no golden catalog: " + err.Error()}}, false
	}
	head := currentSchemaRelease(s.db.dialect)
	if golden.Version != head.Version || golden.Fingerprint != head.Fingerprint {
		return []SchemaDrift{{Kind: "catalog", Problem: "unverified",
			Detail: fmt.Sprintf("the golden catalog describes schema version %d (%s), this build's head is version %d (%s)", golden.Version, golden.Fingerprint, head.Version, head.Fingerprint)}}, false
	}
	// The indexes queued for the builder are reported in pending_indexes,
	// not again as drift.
	options := schemaCompareOptions{pendingIndexes: s.onlineSchema.queuedNames(), hypertables: hypertables, hypertableSpaces: spaces}
	return compareSchemaCatalogs(golden.catalog(), live, options), true
}

// timescaleDimensionsSQL reads the schema's hypertables and their
// dimensions (the time column first, then space columns) from TimescaleDB's
// catalog view, which exists in every database where the extension is
// installed, whatever its version (2.23 and later no longer add the
// ts_insert_blocker trigger, so the catalog view is the only reliable sign).
const timescaleDimensionsSQL = `SELECT hypertable_name, column_name, dimension_number FROM timescaledb_information.dimensions
	WHERE hypertable_schema = current_schema() ORDER BY hypertable_name, dimension_number`

// timescaleHypertableColumns finds the TimescaleDB hypertables of the
// schema, whatever APEXLOAD_TIMESCALEDB says (it may have been on once): a
// database without TimescaleDB's catalog view
// (timescaledb_information.dimensions) has none, and costs one statement to
// find out. When the view exists their dimensions come from it (the time
// column and the space columns). When it cannot be read, the configured
// time columns of the tables carrying TimescaleDB's ts_insert_blocker
// trigger (versions before 2.23) are used, and no space column. The result
// is kept for the online builder, which builds an index on a hypertable
// without CONCURRENTLY.
func (s *SQLiteStore) timescaleHypertableColumns(live *SchemaCatalog) (map[string]string, map[string][]string) {
	hypertables, spaces := map[string]string{}, map[string][]string{}
	if s.db.dialect != storeDialectPostgres {
		return hypertables, spaces
	}
	defer func() {
		found := map[string]bool{}
		for table := range hypertables {
			found[table] = true
		}
		s.hypertables.Store(&found)
	}()
	var installed bool
	err := s.db.QueryRow(`SELECT to_regclass('timescaledb_information.dimensions') IS NOT NULL`).Scan(&installed)
	if err == nil && !installed {
		return hypertables, spaces
	}
	if err == nil {
		var rows *sql.Rows
		if rows, err = s.db.Query(timescaleDimensionsSQL); err == nil {
			err = collectRows(rows, func(rows *sql.Rows) error {
				var table, column string
				var number int
				if err := rows.Scan(&table, &column, &number); err != nil {
					return err
				}
				if number == 1 {
					hypertables[table] = column
				} else {
					spaces[table] = append(spaces[table], column)
				}
				return nil
			})
		}
	}
	if err == nil {
		return hypertables, spaces
	}
	slog.Warn("could not read the TimescaleDB hypertables' dimensions; the drift check uses the configured time columns of the tables with TimescaleDB's insert trigger", "error", err)
	hypertables, spaces = map[string]string{}, map[string][]string{}
	for _, name := range live.TableNames() {
		for _, trigger := range live.Table(name).Triggers {
			if !timescaleOwnedTrigger(trigger) {
				continue
			}
			hypertables[name] = ""
			for _, hypertable := range timescaleHypertables {
				if hypertable.table == name {
					hypertables[name] = hypertable.timeColumn
				}
			}
		}
	}
	return hypertables, spaces
}

var (
	trackingTriggerMissingOn = regexp.MustCompile(`^trigger (\S+) on (\S+) is missing$`)
	trackingTriggerMissing   = regexp.MustCompile(`^trigger (\S+) is missing$`)
	trackingIndexMissingOn   = regexp.MustCompile(`^index (\S+) on (\S+) is missing$`)
	// trackingGoldenCoversColumn and trackingIndexElsewhere are tracking
	// findings a verified golden comparison reports itself.
	trackingGoldenCoversColumn = regexp.MustCompile(`^column \S+\.insert_seq (is missing|has no default):`)
	trackingIndexElsewhere     = regexp.MustCompile(`^index \S+ is on .+, not \S+$`)
)

// trackingDriftEntries turns the tracking checks' findings into drift. A
// missing index or trigger becomes an index or trigger entry (with its table
// where the finding names it), and is left out when a verified golden
// comparison reports it already.
func trackingDriftEntries(tracking []string, goldenVerified bool) []SchemaDrift {
	var drift []SchemaDrift
	for _, entry := range tracking {
		if match := trackingTriggerMissingOn.FindStringSubmatch(entry); match != nil {
			if !goldenVerified {
				drift = append(drift, SchemaDrift{Kind: "trigger", Table: match[2], Name: match[1], Problem: "missing"})
			}
			continue
		}
		if match := trackingTriggerMissing.FindStringSubmatch(entry); match != nil {
			if !goldenVerified {
				drift = append(drift, SchemaDrift{Kind: "trigger", Name: match[1], Problem: "missing"})
			}
			continue
		}
		if match := trackingIndexMissingOn.FindStringSubmatch(entry); match != nil {
			if !goldenVerified {
				drift = append(drift, SchemaDrift{Kind: "index", Table: match[2], Name: match[1], Problem: "missing"})
			}
			continue
		}
		// A verified golden comparison already reports these (one problem,
		// one difference): a changed insert_seq column, and an index on
		// another table than the baseline's (missing there, unexpected here).
		if goldenVerified && (trackingGoldenCoversColumn.MatchString(entry) || trackingIndexElsewhere.MatchString(entry)) {
			continue
		}
		item := SchemaDrift{Kind: "tracking", Problem: "changed", Detail: entry}
		if strings.HasSuffix(entry, " is missing") {
			item.Problem = "missing"
		}
		fields := strings.Fields(entry)
		if len(fields) > 1 && (fields[0] == "trigger" || fields[0] == "index" || fields[0] == "column" || fields[0] == "sequence") {
			item.Name = fields[1]
		}
		drift = append(drift, item)
	}
	return drift
}

// markRepairable flags the missing indexes, triggers and functions repair
// mode would re-create on this store: those the baseline declares, on a
// table that exists, that this store may create. A
// missing object it may not create says why in its detail.
func (s *SQLiteStore) markRepairable(drift []SchemaDrift) {
	indexes := map[string]bool{}
	for _, index := range declaredSchemaIndexes(s.db.dialect) {
		indexes[index.table+"."+index.name] = true
	}
	routines := map[string]declaredRoutine{}
	for _, routine := range declaredSchemaRoutines(s.db.dialect) {
		routines[routine.kind+":"+routine.table+"."+routine.name] = routine
		routines[routine.kind+":."+routine.name] = routine
	}
	var (
		checked  bool
		writable bool
		reason   string
	)
	for i := range drift {
		item := &drift[i]
		if item.Problem != "missing" {
			continue
		}
		declared := false
		table := item.Table
		switch item.Kind {
		case "index":
			declared = indexes[item.Table+"."+item.Name]
		case "trigger", "function":
			routine, ok := routines[item.Kind+":"+item.Table+"."+item.Name]
			declared = ok
			if ok && table == "" {
				table = routine.table
			}
		}
		if !declared {
			continue
		}
		if !checked {
			writable, reason = s.schemaRepairWritable()
			checked = true
		}
		blocker := reason
		if writable {
			blocker = s.postgresObjectBlocker(item.Kind, table)
		}
		if failure := s.repairFailure(item.Kind, table, item.Name); failure != "" && blocker == "" {
			blocker = failure
		}
		if blocker == "" && item.Kind != "function" {
			// CREATE ... IF NOT EXISTS does nothing when another object
			// holds the name (SQLite index and trigger names, and PostgreSQL
			// relation names, are per schema).
			if found, err := s.existingObjectNamed(context.Background(), s.db.db, item.Kind, item.Name, table); err != nil {
				blocker = "could not check whether its name is taken: " + err.Error()
			} else if found != "" && found != item.Kind+" on "+table {
				blocker = "its name is taken by an existing " + found + "; rename or drop that object first"
			}
		}
		if blocker != "" {
			note := "this controller may not re-create it: " + blocker
			if !strings.Contains(item.Detail, note) {
				if item.Detail != "" {
					item.Detail += "; "
				}
				item.Detail += note
			}
			continue
		}
		item.Repairable = true
	}
}

func (s *SQLiteStore) repairFailure(kind, table, name string) string {
	if s.boot == nil {
		return ""
	}
	if failure := s.boot.repairFailures[kind+":"+table+"."+name]; failure != "" {
		return failure
	}
	return s.boot.repairFailures[kind+":."+name]
}

func (s *SQLiteStore) recordSchemaDrift(drift []SchemaDrift) {
	if drift == nil {
		drift = []SchemaDrift{}
	}
	s.schemaDrift.Store(&schemaDriftRecord{drift: drift, checkedAt: time.Now().UTC()})
}

// schemaDriftReport is the drift the last init() recorded; never nil.
func (s *SQLiteStore) schemaDriftReport() ([]SchemaDrift, time.Time) {
	record := s.schemaDrift.Load()
	if record == nil {
		return []SchemaDrift{}, time.Time{}
	}
	return append([]SchemaDrift{}, record.drift...), record.checkedAt
}

// schemaDriftLogLimit bounds the differences logged one per line.
const schemaDriftLogLimit = 20

// schemaDriftLogged remembers, per database, the drift this process last
// logged, so a restart loop (tests, the desktop app) logs the same
// differences once; a clean check forgets it, so drift that comes back is
// logged again.
var schemaDriftLogged sync.Map // database key -> drift fingerprint

// logSchemaDrift logs the repairable differences one per line (they are
// actionable) and the rest the same way, once per process and database
// until they change. SchemaStatus.drift has all of them.
func (s *SQLiteStore) logSchemaDrift(drift []SchemaDrift) {
	database := string(s.db.dialect) + "\x00" + s.backend.DSN
	if len(drift) == 0 {
		schemaDriftLogged.Delete(database)
		return
	}
	keys := make([]string, len(drift))
	for i, difference := range drift {
		keys[i] = difference.String()
	}
	fingerprint := strings.Join(keys, "\n")
	if previous, ok := schemaDriftLogged.Load(database); ok && previous.(string) == fingerprint {
		return
	}
	schemaDriftLogged.Store(database, fingerprint)
	var repairable, other []SchemaDrift
	for _, difference := range drift {
		if difference.Repairable {
			repairable = append(repairable, difference)
		} else {
			other = append(other, difference)
		}
	}
	slog.Warn("the database schema differs from this build's schema; the start continues (database page and schema status: drift)",
		"differences", len(drift), "repairable", len(repairable), "dialect", s.db.dialect, "repair_env", schemaRepairEnv)
	for i, difference := range repairable {
		if i == schemaDriftLogLimit {
			slog.Warn("further repairable schema differences are in the schema status", "omitted", len(repairable)-schemaDriftLogLimit)
			break
		}
		slog.Warn("schema drift", "difference", difference.String(), "repairable", true)
	}
	for i, difference := range other {
		if i == schemaDriftLogLimit {
			slog.Warn("further schema differences are in the schema status", "omitted", len(other)-schemaDriftLogLimit)
			break
		}
		slog.Warn("schema drift", "difference", difference.String(), "repairable", false)
	}
}

// repairItem is one object repair mode re-creates, with its statements.
type repairItem struct {
	kind, name, table string
	statements        []string
}

func (item repairItem) key() string { return item.kind + ":" + item.table + "." + item.name }

func (item repairItem) label() string {
	if item.table != "" {
		return item.kind + " " + item.name + " on " + item.table
	}
	return item.kind + " " + item.name
}

// repairSchema re-creates, in repair mode, the declared indexes, triggers
// and PostgreSQL functions live lacks, each on its own savepoint, and
// reports whether it changed the schema (an index left to the online builder
// is not a change yet). What it could not re-create is recorded, with the
// reason, in s.boot.repairFailures.
func (s *SQLiteStore) repairSchema(live *SchemaCatalog) bool {
	if s.boot.repairFailures == nil {
		s.boot.repairFailures = map[string]string{}
	}
	fail := func(item repairItem, reason string) {
		s.boot.repairFailures[item.key()] = reason
		s.boot.repairFailures[item.kind+":."+item.name] = reason
		slog.Warn("schema repair: not re-created; reported only", "object", item.label(), "reason", reason)
	}
	ctx := context.Background()
	dialect := s.db.dialect
	maxVersion := currentSchemaRelease(dialect).Version
	if s.boot != nil {
		maxVersion -= len(s.boot.pendingMigrations)
	}
	var items []repairItem
	for _, routine := range declaredSchemaRoutinesUpTo(dialect, maxVersion) {
		switch routine.kind {
		case "function":
			if dialect != storeDialectPostgres || s.postgresFunctionExists(routine.name) {
				continue
			}
			items = append(items, repairItem{kind: "function", name: routine.name,
				statements: []string{routine.statement, postgresPinFunctionStatement(routine.name)}})
		case "trigger":
			table := live.Table(routine.table)
			if table == nil {
				continue
			}
			present := false
			for _, trigger := range table.Triggers {
				if strings.EqualFold(trigger, routine.name) {
					present = true
				}
			}
			if !present {
				items = append(items, repairItem{kind: "trigger", name: routine.name, table: routine.table, statements: []string{routine.statement}})
			}
		}
	}
	var builderTasks []onlineSchemaTask
	for _, index := range declaredSchemaIndexesUpTo(dialect, maxVersion) {
		table := live.Table(index.table)
		if table == nil || table.Index(index.name) != nil {
			continue
		}
		if dialect == storeDialectPostgres {
			builderTasks = append(builderTasks, onlineSchemaTask{action: onlineSchemaCreate, name: index.name, table: index.table, query: index.query, repair: true})
			continue
		}
		items = append(items, repairItem{kind: "index", name: index.name, table: index.table, statements: []string{index.query}})
	}
	if len(items) == 0 && len(builderTasks) == 0 {
		return false
	}
	if writable, reason := s.schemaRepairWritable(); !writable {
		for _, item := range items {
			fail(item, reason)
		}
		for _, task := range builderTasks {
			fail(repairItem{kind: "index", name: task.name, table: task.table}, reason)
		}
		return false
	}
	for _, task := range builderTasks {
		if reason := s.postgresObjectBlocker("index", task.table); reason != "" {
			fail(repairItem{kind: "index", name: task.name, table: task.table}, reason)
			continue
		}
		s.onlineSchema.queue(task)
		slog.Info("schema repair: missing index left to the online builder", "index", task.name, "table", task.table)
	}
	runnable := items[:0]
	for _, item := range items {
		if reason := s.postgresObjectBlocker(item.kind, item.table); reason != "" {
			fail(item, reason)
			continue
		}
		runnable = append(runnable, item)
	}
	if len(runnable) == 0 {
		return false
	}
	var repaired []repairItem
	err := s.retrySchemaLockTimeout("schema repair", func() error {
		repaired = repaired[:0]
		build, err := s.beginSchemaWrite(ctx)
		if err != nil {
			return err
		}
		for i, item := range runnable {
			savepoint := fmt.Sprintf("apexload_repair_%d", i)
			if _, err := observedExecContext(ctx, build.runner, dialect, "SAVEPOINT "+savepoint); err != nil {
				_ = build.rollback()
				return err
			}
			var failed error
			for _, statement := range item.statements {
				if _, err := observedExecContext(ctx, build.runner, dialect, statement); err != nil {
					failed = err
					break
				}
			}
			if failed == nil {
				// CREATE ... IF NOT EXISTS does nothing when the name is
				// taken elsewhere: re-created means present where declared.
				failed = s.repairedObjectMissing(ctx, build.runner, item)
			}
			if failed != nil {
				if _, err := observedExecContext(ctx, build.runner, dialect, "ROLLBACK TO SAVEPOINT "+savepoint); err != nil {
					_ = build.rollback()
					return err
				}
				if isPostgresLockTimeout(failed) || (dialect == storeDialectSQLite && isReadOnlyStoreError(failed)) {
					// Retried whole, or nothing can be written at all.
					_ = build.rollback()
					return failed
				}
				fail(item, failed.Error())
			} else {
				repaired = append(repaired, item)
			}
			if _, err := observedExecContext(ctx, build.runner, dialect, "RELEASE SAVEPOINT "+savepoint); err != nil {
				_ = build.rollback()
				return err
			}
		}
		return build.commit()
	})
	if err != nil {
		for _, item := range runnable {
			fail(item, err.Error())
		}
		return false
	}
	for _, item := range repaired {
		slog.Info("schema repair: re-created", "object", item.label())
	}
	return len(repaired) > 0
}

// postgresPinFunctionStatement pins a function to its own schema, then
// pg_temp, as the baseline's trigger functions are.
func postgresPinFunctionStatement(name string) string {
	return `DO $pin$ BEGIN EXECUTE format('ALTER FUNCTION %I.` + name + `() SET search_path = %I, pg_temp', current_schema(), current_schema()); END $pin$`
}

// Name lookups of repairedObjectMissing: what holds the name, "" when
// nothing does.
const (
	sqliteTriggerNamedSQL  = `SELECT COALESCE((SELECT 'trigger on ' || LOWER(tbl_name) FROM sqlite_master WHERE type = 'trigger' AND LOWER(name) = LOWER(?)), '')`
	sqliteRelationNamedSQL = `SELECT COALESCE((SELECT CASE WHEN type = 'index' THEN 'index on ' || LOWER(tbl_name) ELSE type END FROM sqlite_master WHERE type <> 'trigger' AND LOWER(name) = LOWER(?)), '')`
	// PostgreSQL trigger names are per table.
	postgresTriggerNamed = `SELECT COALESCE((SELECT 'trigger on ' || c.relname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND t.tgname = $1 AND c.relname = $2 AND NOT t.tgisinternal LIMIT 1), '')`
	// The baseline's trigger functions have no arguments.
	postgresFunctionNamed = `SELECT COALESCE((SELECT 'function' FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = current_schema() AND p.proname = $1 AND p.pronargs = 0 LIMIT 1), '')`
	postgresRelationNamed = `SELECT COALESCE((SELECT CASE c.relkind WHEN 'i' THEN 'index on ' || COALESCE(t.relname, '') WHEN 'I' THEN 'index on ' || COALESCE(t.relname, '')
			WHEN 'r' THEN 'table' WHEN 'p' THEN 'table' WHEN 'S' THEN 'sequence' WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' ELSE 'relation' END
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_index x ON x.indexrelid = c.oid LEFT JOIN pg_class t ON t.oid = x.indrelid
		WHERE n.nspname = current_schema() AND c.relname = $1), '')`
)

// existingObjectNamed says what in the database holds the name of an
// object of kind (on table, for a PostgreSQL trigger): "index on t",
// "trigger on t", "function", "table", ... or "" when nothing does.
func (s *SQLiteStore) existingObjectNamed(ctx context.Context, runner statementRunner, kind, name, table string) (string, error) {
	query := sqliteRelationNamedSQL
	args := []any{name}
	switch {
	case s.db.dialect == storeDialectSQLite && kind == "trigger":
		query = sqliteTriggerNamedSQL
	case s.db.dialect == storeDialectPostgres && kind == "trigger":
		query, args = postgresTriggerNamed, []any{name, table}
	case s.db.dialect == storeDialectPostgres && kind == "function":
		query = postgresFunctionNamed
	case s.db.dialect == storeDialectPostgres:
		query = postgresRelationNamed
	}
	var found string
	err := observedQueryRowContext(ctx, runner, s.db.dialect, query, args...).Scan(&found)
	return found, err
}

// repairedObjectMissing is nil when item exists where it is declared after
// its statements ran, and says why not otherwise.
func (s *SQLiteStore) repairedObjectMissing(ctx context.Context, runner statementRunner, item repairItem) error {
	found, err := s.existingObjectNamed(ctx, runner, item.kind, item.name, item.table)
	if err != nil {
		return err
	}
	want := item.kind + " on " + item.table
	if item.kind == "function" {
		want = "function"
	}
	switch found {
	case want:
		return nil
	case "":
		return fmt.Errorf("its statement ran but %s does not exist afterwards", item.label())
	}
	return fmt.Errorf("the name is taken by an existing %s, so its CREATE ... IF NOT EXISTS did nothing; rename or drop the other object", found)
}

// schemaRepairWritable says whether the store may change the schema at all;
// it never writes to find out. SQLite: the database file is writable and not
// opened read-only. PostgreSQL: not a standby, not a read-only session, and
// CREATE on the schema.
func (s *SQLiteStore) schemaRepairWritable() (bool, string) {
	if s.db.dialect != storeDialectPostgres {
		if s.readOnlyOpen {
			return false, "the database is read-only"
		}
		return true, ""
	}
	var standby, readOnly, create bool
	if err := s.db.QueryRow(`SELECT pg_is_in_recovery(), current_setting('transaction_read_only') = 'on', has_schema_privilege(current_schema(), 'CREATE')`).Scan(&standby, &readOnly, &create); err != nil {
		return false, "could not check the login's privileges: " + err.Error()
	}
	switch {
	case standby:
		return false, "the server is a standby"
	case readOnly:
		return false, "the session is read-only"
	case !create:
		return false, "the login has no CREATE privilege on the schema"
	}
	return true, ""
}

// postgresObjectBlocker says why the PostgreSQL login may not create an
// object of kind on table ("" when it may): an index needs the table's
// owner, a trigger the TRIGGER privilege on it. SQLite and functions (CREATE
// on the schema, schemaRepairWritable) are not checked here.
func (s *SQLiteStore) postgresObjectBlocker(kind, table string) string {
	if s.db.dialect != storeDialectPostgres || table == "" {
		return ""
	}
	var owns, trigger bool
	if err := s.db.QueryRow(`SELECT COALESCE((SELECT pg_has_role(c.relowner, 'USAGE') FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() AND c.relname = ?), false),
		COALESCE(has_table_privilege(to_regclass(quote_ident(current_schema()) || '.' || quote_ident(?)), 'TRIGGER'), false)`, table, table).Scan(&owns, &trigger); err != nil {
		return "could not check the login's privileges on " + table + ": " + err.Error()
	}
	switch {
	case kind == "index" && !owns:
		return "the login does not own table " + table
	case kind == "trigger" && !owns && !trigger:
		return "the login may not create triggers on table " + table
	}
	return ""
}

func (s *SQLiteStore) postgresFunctionExists(name string) bool {
	if s.db.dialect != storeDialectPostgres {
		return false
	}
	var exists bool
	if err := s.db.QueryRow(`SELECT to_regprocedure(quote_ident(current_schema()) || '.' || ?) IS NOT NULL`, name+"()").Scan(&exists); err != nil {
		return false
	}
	return exists
}

// SchemaDriftReport is the drift the store's start recorded (in memory; no
// database read).
func (s *SQLiteStore) SchemaDriftReport() []SchemaDrift {
	drift, _ := s.schemaDriftReport()
	return drift
}

// SchemaDriftCheckedAt is when this store's start checked for drift; zero
// when it has not.
func (s *SQLiteStore) SchemaDriftCheckedAt() time.Time {
	_, at := s.schemaDriftReport()
	return at
}

// SchemaDriftProvider exposes the drift a store's start recorded.
type SchemaDriftProvider interface {
	SchemaDriftReport() []SchemaDrift
	SchemaDriftCheckedAt() time.Time
}
