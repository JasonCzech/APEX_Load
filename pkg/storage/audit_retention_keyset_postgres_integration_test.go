//go:build postgres_integration

package storage

import (
	"testing"
	"time"
)

func postgresRowPoison(t *testing.T, store *SQLiteStore, table, id string) func() {
	t.Helper()
	name := "poison_" + table
	if _, err := store.db.Exec(`CREATE OR REPLACE FUNCTION ` + name + `() RETURNS TRIGGER AS $body$BEGIN RAISE EXCEPTION 'failpoint'; END;$body$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("install row failpoint function on %s: %v", table, err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER ` + name + ` BEFORE DELETE ON ` + table + ` FOR EACH ROW WHEN (OLD.id = '` + id + `') EXECUTE FUNCTION ` + name + `()`); err != nil {
		t.Fatalf("install row failpoint on %s: %v", table, err)
	}
	return func() {
		if _, err := store.db.Exec(`DROP TRIGGER ` + name + ` ON ` + table); err != nil {
			t.Fatalf("remove row failpoint on %s: %v", table, err)
		}
	}
}

// newRetentionStatementLogStore opens a PostgreSQL store whose two retention
// tables log every committed DELETE statement through a statement trigger:
// table, row count and created_at range. A rolled-back statement's log row
// rolls back with it.
func newRetentionStatementLogStore(t *testing.T, label string) *SQLiteStore {
	t.Helper()
	store, _ := newPostgresTestStore(t, label)
	s := store.SQLiteStore
	if _, err := s.db.Exec(`CREATE TABLE retention_statements (seq BIGSERIAL PRIMARY KEY, table_name TEXT NOT NULL, deleted BIGINT NOT NULL, oldest TIMESTAMPTZ, newest TIMESTAMPTZ)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE FUNCTION log_retention_statement() RETURNS TRIGGER AS $body$BEGIN
		INSERT INTO retention_statements (table_name, deleted, oldest, newest) SELECT TG_TABLE_NAME, COUNT(*), MIN(created_at), MAX(created_at) FROM gone;
		RETURN NULL; END;$body$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"audit_events", "object_activity_events"} {
		if _, err := s.db.Exec(`CREATE TRIGGER log_retention_` + table + ` AFTER DELETE ON ` + table + ` REFERENCING OLD TABLE AS gone FOR EACH STATEMENT EXECUTE FUNCTION log_retention_statement()`); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// assertRetentionStatements checks the logged statements: each deleted at
// most auditRetentionBatchRows rows, and each table's statements deleted its
// rows oldest first (none older than a row an earlier statement deleted).
func assertRetentionStatements(t *testing.T, s *SQLiteStore) {
	t.Helper()
	for _, table := range []string{"audit_events", "object_activity_events"} {
		rows, err := s.db.Query(`SELECT deleted, oldest, newest FROM retention_statements WHERE table_name = ? ORDER BY seq`, table)
		if err != nil {
			t.Fatal(err)
		}
		var previousNewest time.Time
		statements := 0
		for rows.Next() {
			var deleted int64
			var oldest, newest *time.Time
			if err := rows.Scan(&deleted, &oldest, &newest); err != nil {
				t.Fatal(err)
			}
			if deleted > auditRetentionBatchRows {
				t.Errorf("%s: a statement deleted %d rows, more than a batch (%d)", table, deleted, auditRetentionBatchRows)
			}
			if deleted == 0 {
				continue
			}
			statements++
			if oldest.Before(previousNewest) {
				t.Errorf("%s: a statement deleted rows from %s after one that deleted rows up to %s: not oldest first", table, oldest, previousNewest)
			}
			previousNewest = *newest
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if statements < 2 {
			t.Errorf("%s: %d statements deleted rows, want the prune split into batches", table, statements)
		}
	}
}

func TestAuditRetentionDeletesInBatchesPostgres(t *testing.T) {
	s := newRetentionStatementLogStore(t, "audit_retention_batches")
	assertAuditRetentionDeletesInBatches(t, s, postgresRowPoison)
	assertRetentionStatements(t, s)
}

func TestAuditRetentionPrunesBothTablesToOneInstantPostgres(t *testing.T) {
	s := newRetentionStatementLogStore(t, "audit_retention_instant")
	assertAuditRetentionPrunesBothTablesToOneInstant(t, s, postgresRowPoison)
}

func TestAuditRetentionProgressesThroughATieLargerThanABatchPostgres(t *testing.T) {
	s := newRetentionStatementLogStore(t, "audit_retention_tie")
	assertAuditRetentionProgressesThroughATie(t, s)
	assertRetentionStatements(t, s)
}

func TestAuditKeysetCursorOutsideTheFilterListsNothingPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "audit_keyset_scope")
	assertAuditKeysetCursorOutsideTheFilterListsNothing(t, store.SQLiteStore)
}

// TestAuditKeysetPagingMatchesOffsetPagingPostgres is
// TestAuditKeysetPagingMatchesOffsetPaging on PostgreSQL. Some rows lose
// insert_seq, as rows written before the column existed have none: they list
// below numbered rows of the same created_at and by ID among themselves, and
// the cursor must follow the same rule.
func TestAuditKeysetPagingMatchesOffsetPagingPostgres(t *testing.T) {
	store, _ := newPostgresTestStore(t, "audit_keyset_paging")
	assertAuditKeysetPagingMatchesOffsetPaging(t, store.SQLiteStore, func(t *testing.T, s *SQLiteStore) {
		// Rows 0-2 and 8-9 of the tie groups 0-3 and 8-11.
		ids := []any{keysetPagingID(0), keysetPagingID(1), keysetPagingID(2), keysetPagingID(8), keysetPagingID(9)}
		for _, table := range []string{"audit_events", "object_activity_events"} {
			result, err := s.db.Exec(`UPDATE `+table+` SET insert_seq = NULL WHERE id IN (?, ?, ?, ?, ?)`, ids...)
			if err != nil {
				t.Fatal(err)
			}
			if n, _ := result.RowsAffected(); n != int64(len(ids)) {
				t.Fatalf("cleared insert_seq on %d %s rows, want %d", n, table, len(ids))
			}
		}
	})
}
