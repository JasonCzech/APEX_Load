package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The hot-journal copy's checks: the free space it needs, the refusal text
// a damaged copy gives, and an unparsable schema read from the copy.

// The free-space check covers the copies and the copy's rollback: the
// database plus twice its -journal. With room for only the two copies the
// start is refused; with room for the rollback too it goes on.
func TestHotJournalFreeSpaceCoversTheCopysRollback(t *testing.T) {
	crashed, _ := writableHotJournal(t)
	sizes := map[string]int64{}
	for _, suffix := range []string{"", "-journal"} {
		info, err := os.Stat(crashed + suffix)
		if err != nil {
			t.Fatal(err)
		}
		sizes[suffix] = info.Size()
	}
	previous := sqliteFreeBytes
	t.Cleanup(func() { sqliteFreeBytes = previous })
	free := uint64(sizes[""] + sizes["-journal"])
	sqliteFreeBytes = func(string) (uint64, bool) { return free, true }
	if r := wantRefusalCause(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalHotJournal); r.Reason != SchemaRefusalReasonNoFreeSpace {
		t.Fatalf("with room for the copies only: %+v", r)
	}
	free = uint64(sizes[""] + 2*sizes["-journal"])
	if err := openAndClose(crashed + "?_pragma=journal_mode(DELETE)"); err != nil {
		t.Fatalf("with room for the copies and the rollback: %v", err)
	}
}

// A damaged copy is refused as corrupt without the inspection's own
// "inspect SQLite database <path>:" prefix in the detail.
func TestHotJournalCopyCorruptRefusalHasNoInspectionPrefix(t *testing.T) {
	crashed, _ := writableHotJournal(t)
	resolved, err := filepath.EvalSymlinks(crashed)
	if err != nil {
		t.Fatal(err)
	}
	withCopyReads(t, codedSQLiteError{11, "inspect SQLite database " + resolved + ": database disk image is malformed (11)"})
	refusal := wantRefusalCause(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalCorrupt)
	if strings.Contains(refusal.Detail, "inspect SQLite database") {
		t.Fatalf("detail = %q", refusal.Detail)
	}
}

// A copy whose schema does not parse, and whose ledger cannot be read
// either, is decided as the database itself would be: unparsable_schema,
// not an unreadable copy.
func TestHotJournalCopyWithAnUnparsableSchema(t *testing.T) {
	crashed, _ := writableHotJournal(t)
	withCopyReads(t, codedSQLiteError{11, "list schema relations: malformed database schema (v) - near \"X\": syntax error"})
	refusal := wantRefusalCause(t, openAndClose(crashed+"?_pragma=journal_mode(DELETE)"), SchemaRefusalCannotInspect)
	if refusal.Reason != SchemaRefusalReasonUnparsableSchema {
		t.Fatalf("refusal = %+v", refusal)
	}
}
