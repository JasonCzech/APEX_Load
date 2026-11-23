package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The preflight reads APEXLOAD_DB as the driver and SQLite do, and the
// ledger is judged whatever its case or the types of its versions.

func sqliteStatesEqual(before, after map[string]string) bool {
	if len(before) != len(after) {
		return false
	}
	for k, v := range before {
		if after[k] != v {
			return false
		}
	}
	return true
}

func rollbackPreBaselineDatabase(t *testing.T) string {
	t.Helper()
	path := baselineDatabaseWith(t, preBaselineLedgerStatements()...)
	rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
	return path
}

// Another tool's ledger whose name differs only in case is foreign_ledger,
// in either journal mode, and the file is left unchanged.
func TestForeignLedgerNamedInOtherCaseIsForeignLedger(t *testing.T) {
	for _, mode := range []string{"DELETE", "WAL"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "other.db")
			rawSQLiteExec(t, path, `PRAGMA journal_mode=`+mode,
				`CREATE TABLE SCHEMA_MIGRATIONS (version TEXT, dirty INTEGER)`, `INSERT INTO SCHEMA_MIGRATIONS VALUES ('20240101', 0)`)
			before := sqliteFileState(t, path)
			err := openAndClose(path)
			if !sqliteStatesEqual(before, sqliteFileState(t, path)) {
				t.Error("file changed")
			}
			wantRefusalCause(t, err, SchemaRefusalForeignLedger)
		})
	}
}

// This build's own ledger, re-cased, is still read as the ledger.
func TestReCasedLedgerIsStillTheLedger(t *testing.T) {
	path := baselineDatabaseWith(t, `ALTER TABLE schema_migrations RENAME TO SCHEMA_MIGRATIONS_X`, `ALTER TABLE SCHEMA_MIGRATIONS_X RENAME TO Schema_Migrations`)
	if err := openAndClose(path); err != nil {
		t.Fatalf("a baseline database whose ledger is named Schema_Migrations: %v", err)
	}
}

// Every journal-mode setting the driver honours is left out of the
// read-only inspection: a rollback-journal file is judged (pre_baseline) or
// opens (a VACUUM INTO restore at the baseline).
func TestJournalModeSettingsOnARollbackFile(t *testing.T) {
	for _, dsn := range []string{"?_journal_mode=WAL", "?_journal=WAL", "?_pragma=main.journal_mode(WAL)", "?_pragma=%20journal_mode(WAL)"} {
		t.Run("pre-baseline"+dsn, func(t *testing.T) {
			wantRefusalCause(t, openAndClose(rollbackPreBaselineDatabase(t)+dsn), SchemaRefusalPreBaseline)
		})
		t.Run("vacuum-into restore at baseline"+dsn, func(t *testing.T) {
			restored := filepath.Join(t.TempDir(), "restored.db")
			rawSQLiteExec(t, baselineDatabaseWith(t), `VACUUM INTO '`+restored+`'`)
			if err := openAndClose(restored + dsn); err != nil {
				t.Fatalf("a baseline backup restored as a rollback-journal file does not start: %v", err)
			}
		})
	}
}

// Driver shorthands that would defeat writable_schema are left out of the
// read that skips unparsable statements.
func TestShorthandParamsDoNotDefeatTheSkippingRead(t *testing.T) {
	for _, dsn := range []string{"?_auto_vacuum=FULL", "?_vacuum=1", "?_defensive=1"} {
		t.Run("newer"+dsn, func(t *testing.T) {
			path := baselineDatabaseWith(t, newerLedgerWithNewerSyntax()...)
			wantRefusalCause(t, openAndClose(path+dsn), SchemaRefusalNewerBuild)
		})
	}
	t.Run("baseline damage _defensive", func(t *testing.T) {
		path := baselineDatabaseWith(t, `CREATE VIEW newer_syntax_view AS SELECT 1 AS x`, `PRAGMA writable_schema=ON`, newerSyntaxView)
		wantRefusalCause(t, openAndClose(path+"?_defensive=1"), SchemaRefusalCorrupt)
	})
}

// DSN forms the driver opens as the file are inspected as that file: a
// refused file is left unchanged.
func TestPreflightInspectsEveryDSNFormThatOpensTheFile(t *testing.T) {
	for name, form := range map[string]func(string) string{
		"plain path mode=memory": func(p string) string { return p + "?mode=memory" },
		"file uri with fragment": func(p string) string { return "file:" + filepath.ToSlash(p) + "#x" },
	} {
		t.Run(name, func(t *testing.T) {
			path := rollbackPreBaselineDatabase(t)
			before := sqliteFileState(t, path)
			err := openAndClose(form(path))
			var refusal *SchemaRefusalError
			if !errors.As(err, &refusal) {
				t.Fatalf("open = %v, want a refusal", err)
			}
			if !sqliteStatesEqual(before, sqliteFileState(t, path)) {
				data, _ := os.ReadFile(path)
				t.Fatalf("refused (%s, says %q) but the file changed (header byte 19 = %d)", refusal.Cause, refusal.Changed, data[19])
			}
		})
	}
}

// A '#' among a file: URI's parameters is refused, not guessed at.
func TestFileURIWithAFragmentAmongItsParametersIsRefused(t *testing.T) {
	path := rollbackPreBaselineDatabase(t)
	before := sqliteFileState(t, path)
	err := openAndClose("file:" + filepath.ToSlash(path) + "?mode=rw#x")
	if err == nil {
		t.Fatal("opened")
	}
	if !sqliteStatesEqual(before, sqliteFileState(t, path)) {
		t.Fatal("the file changed")
	}
}

// A ledger version that is not a whole number is foreign_ledger.
func TestNonIntegerLedgerVersionIsForeignLedger(t *testing.T) {
	for name, row := range map[string]string{
		"text": `INSERT INTO schema_migrations VALUES ('abc', 'x', 'f', 'now')`,
		"null": `INSERT INTO schema_migrations VALUES (NULL, 'x', 'f', 'now')`,
		"real": `INSERT INTO schema_migrations VALUES (100.5, 'x', 'f', 'now')`,
	} {
		t.Run(name, func(t *testing.T) {
			path := baselineDatabaseWith(t,
				`ALTER TABLE schema_migrations RENAME TO sm_old`,
				`CREATE TABLE schema_migrations (version, name, fingerprint, applied_at)`,
				`INSERT INTO schema_migrations SELECT version, name, fingerprint, applied_at FROM sm_old`,
				`DROP TABLE sm_old`, row)
			wantRefusalCause(t, openAndClose(path), SchemaRefusalForeignLedger)
		})
	}
}

// A user trigger named like a baseline table does not collide with it.
func TestTriggerNamedLikeATableAtBaselineOpens(t *testing.T) {
	path := baselineDatabaseWith(t, `CREATE TRIGGER users AFTER INSERT ON app_settings BEGIN SELECT 1; END`)
	if err := openAndClose(path); err != nil {
		t.Fatalf("baseline database with a trigger named users: %v", err)
	}
}

func TestJournalModeParamSpellings(t *testing.T) {
	for _, raw := range []string{"_journal_mode=WAL", "_journal=DELETE", "_pragma=journal_mode(WAL)", "_pragma=main.journal_mode(WAL)", "_pragma=%20journal_mode%20=%20WAL", `_pragma="main".JOURNAL_MODE(WAL)`, "%5Fpragma=journal_mode(WAL)"} {
		if params := sqliteDSNParams(raw); len(params) != 1 || !sqliteJournalModeParam(params[0]) {
			t.Errorf("%s is not read as a journal-mode setting", raw)
		}
	}
	for _, raw := range []string{"_pragma=journal_size_limit(1)", "_pragma=busy_timeout(5)", "journal_mode=WAL"} {
		if params := sqliteDSNParams(raw); len(params) == 1 && sqliteJournalModeParam(params[0]) {
			t.Errorf("%s is read as a journal-mode setting", raw)
		}
	}
}
