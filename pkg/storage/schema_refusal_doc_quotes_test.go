package storage

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The pre_baseline refusal TROUBLESHOOTING.md and the runbook quote must
// match what a SQLite start prints, fragment by fragment ("..." elides, line
// breaks in a wrapped quote count as spaces).
func TestDocumentedSQLiteRefusalQuotesMatchTheMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apexload.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT, fingerprint TEXT, applied_at DATETIME);
		INSERT INTO schema_migrations VALUES (70, 'old', 'x', CURRENT_TIMESTAMP); CREATE TABLE tests (id TEXT PRIMARY KEY);`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	_, err = NewSQLiteStore(path)
	var refusal *SchemaRefusalError
	if !errors.As(err, &refusal) {
		t.Fatalf("start = %v", err)
	}
	// The controller wraps the store's error (cmd/controller).
	got := "initialize storage: " + err.Error()
	quoted := regexp.MustCompile("`((?:initialize storage: )?database refused \\(pre_baseline\\)[^`]*)`")
	found := 0
	for _, doc := range []string{"../../TROUBLESHOOTING.md", "../../docs/ENTERPRISE_PLATFORM_RUNBOOK.md"} {
		text, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, quote := range quoted.FindAllSubmatch(text, -1) {
			found++
			rest := got
			for _, fragment := range strings.Split(strings.Join(strings.Fields(string(quote[1])), " "), "...") {
				fragment = strings.TrimSpace(fragment)
				if fragment == "" {
					continue
				}
				i := strings.Index(rest, fragment)
				if i < 0 {
					t.Errorf("%s quotes %q, which is not in the message %q", doc, fragment, got)
					break
				}
				rest = rest[i+len(fragment):]
			}
		}
	}
	if found < 2 {
		t.Fatalf("found %d quotes of the pre_baseline refusal, want one in each document", found)
	}
}
