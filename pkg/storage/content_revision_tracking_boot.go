package storage

import (
	"database/sql"
	"fmt"
	"strings"
)

// contentRevisionTracking is the per-resource content-revision machinery of
// one table family (scripts or scenarios): PL/pgSQL functions and row
// triggers on PostgreSQL, triggers on SQLite, and the nonce column they keep.
type contentRevisionTracking struct {
	label string
	// lockSQL serializes a PostgreSQL repair across HA replicas.
	lockSQL string
	// reserveSQL takes SQLite's writer lock before the first read.
	reserveSQL       string
	functions        []contentRevisionFunction
	postgresTriggers []contentRevisionPostgresTrigger
	sqliteTriggers   []contentRevisionSQLiteTrigger
	// validate scans every stored nonce; with allowMissing it reports whether
	// any is empty.
	validate func(tx revisionQuerier, allowMissing bool) (missing bool, err error)
	mintSQL  string
}

// revisionQuerier is the read surface *storeDB and *storeTx share.
type revisionQuerier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

type contentRevisionFunction struct{ name, body, sql string }

type contentRevisionPostgresTrigger struct {
	name, table, function, sql string
	kind                       int
}

type contentRevisionSQLiteTrigger struct{ name, sql string }

// The strict shapes the installers have always required: a zero-argument
// VOLATILE PL/pgSQL trigger function with exactly the expected source, and an
// enabled, non-deferred row trigger bound to it with the expected events.
const (
	contentRevisionFunctionProbeSQL = `EXISTS (SELECT 1 FROM pg_proc WHERE oid=to_regprocedure(quote_ident(current_schema()) || '.' || ?) AND prosrc=? AND prorettype='trigger'::regtype AND prolang=(SELECT oid FROM pg_language WHERE lanname='plpgsql') AND pronargs=0 AND prokind='f' AND NOT proretset AND NOT prosecdef AND NOT proisstrict AND provolatile='v' AND proparallel='u' AND proconfig = ARRAY['search_path=' || quote_ident(current_schema()) || ', pg_temp'])`
	contentRevisionTriggerProbeSQL  = `EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid=?::regclass AND tgname=? AND NOT tgisinternal AND tgparentid=0 AND tgconstraint=0 AND tgfoid=to_regprocedure(quote_ident(current_schema()) || '.' || ?) AND tgtype=? AND tgenabled='O' AND NOT tgdeferrable AND NOT tginitdeferred AND tgnargs=0 AND tgattr=''::int2vector AND tgqual IS NULL AND tgoldtable IS NULL AND tgnewtable IS NULL)`
)

// ensureContentRevisionTracking installs the tracking in one transaction and
// mints missing nonces. It replaces a function or trigger only when its
// stored shape differs; on PostgreSQL one read decides whether anything does,
// and the advisory lock is taken only then. The validation scans run on every
// start.
func (s *SQLiteStore) ensureContentRevisionTracking(tracking contentRevisionTracking) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if tx.dialect == storeDialectPostgres {
		if err := s.repairPostgresContentRevisionTracking(tx, tracking); err != nil {
			return err
		}
	} else if err := s.repairSQLiteContentRevisionTracking(tx, tracking); err != nil {
		return err
	}
	missing, err := tracking.validate(tx, true)
	if err != nil {
		return err
	}
	if missing {
		if _, err := tx.Exec(tracking.mintSQL); err != nil {
			return err
		}
		if _, err := tracking.validate(tx, false); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) repairPostgresContentRevisionTracking(tx *storeTx, tracking contentRevisionTracking) error {
	probes := make([]string, 0, len(tracking.functions)+len(tracking.postgresTriggers))
	args := make([]any, 0, 2*len(tracking.functions)+4*len(tracking.postgresTriggers))
	for _, function := range tracking.functions {
		probes = append(probes, contentRevisionFunctionProbeSQL)
		args = append(args, function.name+"()", function.body)
	}
	for _, trigger := range tracking.postgresTriggers {
		probes = append(probes, contentRevisionTriggerProbeSQL)
		args = append(args, trigger.table, trigger.name, trigger.function+"()", trigger.kind)
	}
	var current bool
	if err := tx.QueryRow(`SELECT `+strings.Join(probes, " AND "), args...).Scan(&current); err != nil {
		return fmt.Errorf("inspect %s content tracking: %w", tracking.label, err)
	}
	if current {
		return nil
	}
	if _, err := tx.Exec(tracking.lockSQL); err != nil {
		return err
	}
	for _, function := range tracking.functions {
		installed, err := postgresContentRevisionFunctionInstalled(tx, function)
		if err != nil {
			return err
		}
		if installed {
			continue
		}
		if _, err := tx.Exec(function.sql); err != nil {
			return fmt.Errorf("install %s content function: %w", tracking.label, err)
		}
		if err := pinPostgresFunctionSearchPath(tx, function.name); err != nil {
			return fmt.Errorf("install %s content function: %w", tracking.label, err)
		}
		if installed, err = postgresContentRevisionFunctionInstalled(tx, function); err != nil {
			return err
		}
		if !installed {
			return fmt.Errorf("%s content function shape unavailable", tracking.label)
		}
	}
	for _, trigger := range tracking.postgresTriggers {
		var installed bool
		if err := tx.QueryRow(`SELECT `+contentRevisionTriggerProbeSQL, trigger.table, trigger.name, trigger.function+"()", trigger.kind).Scan(&installed); err != nil {
			return err
		}
		if installed {
			continue
		}
		if _, err := tx.Exec(`DROP TRIGGER IF EXISTS ` + trigger.name + ` ON ` + trigger.table); err != nil {
			return err
		}
		if _, err := tx.Exec(trigger.sql); err != nil {
			return err
		}
	}
	s.schemaChanged()
	return nil
}

func postgresContentRevisionFunctionInstalled(tx *storeTx, function contentRevisionFunction) (bool, error) {
	var installed bool
	err := tx.QueryRow(`SELECT `+contentRevisionFunctionProbeSQL, function.name+"()", function.body).Scan(&installed)
	return installed, err
}

func (s *SQLiteStore) repairSQLiteContentRevisionTracking(tx *storeTx, tracking contentRevisionTracking) error {
	if _, err := tx.Exec(tracking.reserveSQL); err != nil {
		return err
	}
	// One read of every expected trigger's stored text replaces a lookup per
	// trigger.
	placeholders := make([]string, len(tracking.sqliteTriggers))
	names := make([]any, len(tracking.sqliteTriggers))
	for i, trigger := range tracking.sqliteTriggers {
		placeholders[i], names[i] = "?", trigger.name
	}
	rows, err := tx.Query(`SELECT name, COALESCE(sql, '') FROM sqlite_master WHERE type='trigger' AND name IN (`+strings.Join(placeholders, ", ")+`)`, names...)
	if err != nil {
		return err
	}
	stored := make(map[string]string, len(tracking.sqliteTriggers))
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name, text string
		if err := rows.Scan(&name, &text); err != nil {
			return err
		}
		stored[name] = text
		return nil
	}); err != nil {
		return err
	}
	for _, trigger := range tracking.sqliteTriggers {
		if stored[trigger.name] == trigger.sql {
			continue
		}
		if _, err := tx.Exec(`DROP TRIGGER IF EXISTS ` + trigger.name); err != nil {
			return err
		}
		if _, err := tx.Exec(trigger.sql); err != nil {
			return fmt.Errorf("install %s content trigger: %w", tracking.label, err)
		}
		s.schemaChanged()
	}
	return nil
}
