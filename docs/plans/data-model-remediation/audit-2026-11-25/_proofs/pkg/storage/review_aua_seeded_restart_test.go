package storage

import (
	"sort"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/internal/scalefixture"
)

// reviewAUASeededRestart (audit probe, Auditor A): the Phase 1 exit test
// reopens an EMPTY database. This reopens a seeded one with the observer and
// applies the same check, then lists the writes and the slowest statements.
func reviewAUASeededRestart(t *testing.T, dialect string, f *scaleFixture) {
	t.Helper()
	// One settling reopen first, so every converge-once repair has run.
	settle, err := f.reopen()
	if err != nil {
		t.Fatal(err)
	}
	_ = settle.Close()
	events := captureBootStatements(t, func() {
		reopened, err := f.reopen()
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		_ = reopened.Close()
	})
	assertQuietRestart(t, dialect, events)
	var writes []string
	for _, event := range events {
		if event.Operation != QueryOperationExec {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(event.Statement))
		if strings.HasPrefix(upper, "PRAGMA") || strings.HasPrefix(upper, "SET ") || strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "RESET") {
			continue
		}
		writes = append(writes, slowQueryStatementPreview(event.Statement))
	}
	for _, write := range writes {
		t.Errorf("%s restart on a seeded, settled database issued a write: %s", dialect, write)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Duration > events[j].Duration })
	for i := 0; i < 5 && i < len(events); i++ {
		t.Logf("slowest %d: %s %s", i+1, events[i].Duration, slowQueryStatementPreview(events[i].Statement))
	}
}

func TestReviewAUASeededRestartSQLite(t *testing.T) {
	reviewAUASeededRestart(t, "SQLite", newSQLiteScaleFixture(t, scalefixture.Small))
}
