//go:build postgres_integration

package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPostgresAuditEventTiesListInInsertionOrder runs the shared tie-order
// check on a fresh schema, upgrades a pre-insert_seq audit table, and upgrades
// one as a login that may not hand the sequence to the table's owner. Run with:
//
//	APEXLOAD_TEST_POSTGRES_URL='postgres://...' go test -tags postgres_integration \
//		./pkg/storage -run TestPostgresAuditEventTiesListInInsertionOrder
func TestPostgresAuditEventTiesListInInsertionOrder(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	t.Run("fresh", func(t *testing.T) {
		// The common install: the login owns the tables, so the sequence is
		// linked at once and no start warns.
		warnings := captureInsertSeqWarnings(t)
		store, err := NewPostgresStore(postgresIsolatedSchema(t, databaseURL, "fresh"), StoreConnectionOptions{}, false)
		if err != nil {
			t.Fatalf("NewPostgresStore returned error: %v", err)
		}
		defer store.Close()
		if state, err := store.inspectPostgresInsertSeq(auditEventsTable); err != nil || !state.linked || state.sequenceOwner != state.tableOwner {
			t.Fatalf("fresh sequence state = %+v (err=%v), want linked and owned by the table owner", state, err)
		}
		if got := warnings(); len(got) != 0 {
			t.Fatalf("fresh install logged insert_seq warnings: %+v", got)
		}
		checkAuditEventTiesListInInsertionOrder(t, store.SQLiteStore)
	})
}

// insertSeqWarning is one insert_seq warning as the JSON handler logs it.
type insertSeqWarning struct {
	Msg           string `json:"msg"`
	Table         string `json:"table"`
	Sequence      string `json:"sequence"`
	Schema        string `json:"schema"`
	SequenceOwner string `json:"sequence_owner"`
	TableOwner    string `json:"table_owner"`
	Remediation   string `json:"remediation"`
}

// captureInsertSeqWarnings routes slog warnings to a buffer until the test
// ends and returns a reader for the insert_seq ones, so unrelated startup
// warnings cannot affect the counts.
func captureInsertSeqWarnings(t *testing.T) func() []insertSeqWarning {
	t.Helper()
	var mu sync.Mutex
	var logs bytes.Buffer
	// slog.SetDefault also redirects the log package, and restoring the
	// original slog handler does not undo that, so restore both.
	original, logWriter, logFlags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewJSONHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logs.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() {
		slog.SetDefault(original)
		log.SetOutput(logWriter)
		log.SetFlags(logFlags)
	})
	return func() []insertSeqWarning {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		var warnings []insertSeqWarning
		for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var warning insertSeqWarning
			if err := json.Unmarshal([]byte(line), &warning); err != nil {
				t.Fatalf("log line is not JSON: %q: %v", line, err)
			}
			if strings.Contains(warning.Msg, "_insert_seq ") {
				warnings = append(warnings, warning)
			}
		}
		return warnings
	}
}

type writerFunc func([]byte) (int, error)

func (write writerFunc) Write(p []byte) (int, error) { return write(p) }

// postgresSearchPath returns the schema a scoped integration URL selects.
func postgresSearchPath(t *testing.T, scopedURL string) string {
	t.Helper()
	parsed, err := url.Parse(scopedURL)
	if err != nil {
		t.Fatalf("parse scoped PostgreSQL URL: %v", err)
	}
	return parsed.Query().Get("search_path")
}

// postgresIsolatedSchema creates an isolated schema dropped after the test
// and returns the database URL scoped to it.
func postgresIsolatedSchema(t *testing.T, databaseURL, label string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	adminDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open PostgreSQL integration database: %v", err)
	}
	schemaName := fmt.Sprintf("apexload_insert_seq_%s_%d", label, time.Now().UnixNano())
	quotedSchema := quotePostgresIdentifier(schemaName)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		adminDB.Close()
		t.Fatalf("create isolated PostgreSQL schema: %v", err)
	}
	t.Cleanup(func() {
		defer adminDB.Close()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA "+quotedSchema+" CASCADE"); err != nil {
			t.Errorf("drop isolated PostgreSQL schema: %v", err)
		}
	})
	return postgresIntegrationURLWithSearchPath(t, databaseURL, schemaName)
}
