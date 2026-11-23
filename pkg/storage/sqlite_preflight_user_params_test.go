package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A fresh install whose APEXLOAD_DB sets auto_vacuum starts again on the
// next start: the read-only inspection leaves it out.
func TestAutoVacuumFreshInstallRestarts(t *testing.T) {
	for _, q := range []string{"?_auto_vacuum=FULL", "?_vacuum=INCREMENTAL", "?_pragma=auto_vacuum(FULL)"} {
		t.Run(q, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "apexload.db")
			if err := openAndClose(path + q); err != nil {
				t.Fatalf("first start: %v", err)
			}
			if err := openAndClose(path + q); err != nil {
				t.Fatalf("second start of the same fresh-install database: %v", err)
			}
		})
	}
}

// Same for the common _txlock=immediate DSN.
func TestTxlockImmediateRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	q := "?_txlock=immediate"
	if err := openAndClose(path + q); err != nil {
		t.Fatalf("first start: %v", err)
	}
	if err := openAndClose(path + q); err != nil {
		t.Fatalf("second start: %v", err)
	}
}

// DSN forms SQLite opens as the file are inspected as that file (or, for a
// '#' before the parameters, refused plainly): the refused rollback-journal
// file stays unchanged.
func TestDSNFormsSQLiteOpensAreInspected(t *testing.T) {
	for name, form := range map[string]func(dir, base string) (string, string){
		"percent not an escape": func(dir, base string) (string, string) {
			target := filepath.Join(dir, "a%zz.db")
			return target, "file:" + filepath.ToSlash(target)
		},
		"fragment before mode=memory": func(dir, base string) (string, string) {
			return base, "file:" + filepath.ToSlash(base) + "#?mode=memory"
		},
		"mode=memory then mode=rwc": func(dir, base string) (string, string) {
			return base, "file:" + filepath.ToSlash(base) + "?mode=memory&mode=rwc"
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := rollbackPreBaselineDatabase(t)
			target, dsn := form(filepath.Dir(path), path)
			if target != path {
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
			}
			before := sqliteFileState(t, target)
			err := openAndClose(dsn)
			var refusal *SchemaRefusalError
			changed := !sqliteStatesEqual(before, sqliteFileState(t, target))
			data, _ := os.ReadFile(target)
			plainRefusal := name == "fragment before mode=memory" && err != nil
			if changed || !(errors.As(err, &refusal) || plainRefusal) {
				t.Fatalf("open(%s) = %v; file changed = %v (header byte 19 = %d)", dsn, err, changed, data[19])
			}
		})
	}
}

// Ordinary tuning DSNs: a fresh install starts again.
func TestTuningDSNsRestart(t *testing.T) {
	for _, q := range []string{
		"?_pragma=locking_mode(EXCLUSIVE)", "?_pragma=page_size(8192)", "?_pragma=wal_autocheckpoint(0)",
		"?_synchronous=FULL", "?_fk=1", "?_pragma=cache_size(-20000)", "?_pragma=mmap_size(268435456)",
		"?_pragma=temp_store(memory)", "?_time_format=sqlite", "?_pragma=journal_size_limit(1048576)",
		"?_pragma=secure_delete(1)", "?_pragma=busy_timeout(10000)", "?_journal_mode=DELETE", "?_journal_mode=TRUNCATE",
		"?_pragma=journal_mode(DELETE)", "?_pragma=synchronous(OFF)", "?_query_only=0", "?_defensive=1", "?_dqs=0",
		"?_pragma=foreign_keys(0)", "?_pragma=recursive_triggers(1)", "?_pragma=cell_size_check(1)", "?_pragma=optimize", "?_pragma=optimize(0x10002)", "?_pragma=analysis_limit(400)", "?_pragma=locking_mode(EXCLUSIVE)&_pragma=journal_mode(WAL)",
	} {
		t.Run(q, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "apexload.db")
			if err := openAndClose(path + q); err != nil {
				t.Fatalf("first start: %v", err)
			}
			if err := openAndClose(path + q); err != nil {
				t.Fatalf("second start: %v", err)
			}
			if err := openAndClose(path + q); err != nil {
				t.Fatalf("third start: %v", err)
			}
		})
	}
}

// A ledger row whose name or fingerprint is NULL is no row an APEX Load
// build wrote: a refusal (foreign_ledger), not a plain start error.
func TestNullLedgerTextIsARefusal(t *testing.T) {
	for name, row := range map[string]string{
		"foreign null name":         `INSERT INTO schema_migrations VALUES (1, NULL, NULL)`,
		"baseline null fingerprint": `INSERT INTO schema_migrations VALUES (100, 'baseline', NULL)`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "other.db")
			rawSQLiteExec(t, path, `PRAGMA journal_mode=WAL`,
				`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT, fingerprint TEXT)`, row)
			before := sqliteFileState(t, path)
			err := openAndClose(path)
			if !sqliteStatesEqual(before, sqliteFileState(t, path)) {
				t.Error("file changed")
			}
			var refusal *SchemaRefusalError
			if !errors.As(err, &refusal) {
				t.Fatalf("open = %v, want a refusal", err)
			}
		})
	}
}

// A pre-baseline database opened with APEXLOAD_DB tuning that writes is
// still judged (pre_baseline, with Start fresh), not "cannot be read".
func TestUserTuningKeepsThePreBaselineRefusal(t *testing.T) {
	for _, q := range []string{"?_pragma=optimize", "?_pragma=optimize(0x10002)", "?_auto_vacuum=FULL", "?_pragma=auto_vacuum(FULL)", "?_txlock=immediate", "?_query_only=1"} {
		t.Run(q, func(t *testing.T) {
			refusal := wantRefusalCause(t, openAndClose(rollbackPreBaselineDatabase(t)+q), SchemaRefusalPreBaseline)
			if !refusal.StartsFreshInstead() {
				t.Fatalf("refusal = %+v", refusal)
			}
		})
	}
}

// A database opened read-only (mode=ro) with tuning that writes opens.
func TestReadOnlyOpenDropsTuningThatWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	if err := openAndClose(path); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"?mode=ro&_pragma=optimize", "?mode=ro&_auto_vacuum=FULL", "?mode=ro&_txlock=immediate&_pragma=cache_size(-2000)"} {
		if err := openAndClose(path + q); err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}
}

func TestSQLiteURIUnescapeAsSQLiteDoes(t *testing.T) {
	for in, want := range map[string]string{"/a%zz.db": "/a%zz.db", "/a%20b.db": "/a b.db", "/a%2": "/a%2", "/100%": "/100%", "/%41%4a": "/AJ"} {
		if got, err := sqliteURIUnescape(in); err != nil || got != want {
			t.Errorf("sqliteURIUnescape(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := sqliteURIUnescape("/a%00b"); err == nil {
		t.Error("%00 accepted")
	}
}
