package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// The refusal screen's message never mentions a Start fresh button the
// screen does not show, and says what was found for each cause.
func TestRefusalMessageNeverMentionsAnAbsentStartFresh(t *testing.T) {
	database := writeDatabaseFiles(t, t.TempDir(), "apexload.db")
	link := filepath.Join(t.TempDir(), "apexload.db")
	if err := os.Symlink(database, link); err != nil {
		t.Skip(err)
	}
	causes := []storage.SchemaRefusalCause{
		storage.SchemaRefusalHotJournal, storage.SchemaRefusalMissingSchema, storage.SchemaRefusalSchemaNotUsable,
		storage.SchemaRefusalPreBaseline, storage.SchemaRefusalIncompleteBaseline, storage.SchemaRefusalForeignObjects,
		storage.SchemaRefusalFingerprintMismatch, storage.SchemaRefusalNewerBuild, storage.SchemaRefusalCannotInspect,
		storage.SchemaRefusalTriggerFunctionsChanged, storage.SchemaRefusalForeignLedger, storage.SchemaRefusalTablesWithoutLedger,
		storage.SchemaRefusalCorrupt, storage.SchemaRefusalPendingMigrationsReadOnly,
	}
	for _, cause := range causes {
		for name, path := range map[string]string{"private": database, "outside app data": "", "symlink": link} {
			lifecycle := newDesktopControllerLifecycle()
			lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: cause, Where: "w", Detail: "d", Remedy: "r"}, path)
			refusal := lifecycle.GetStartupRefusal()
			mentions := strings.Contains(refusal.Message, "Start fresh")
			if refusal.CanStartFresh != mentions {
				t.Errorf("%s (%s): button %t, message %q", cause, name, refusal.CanStartFresh, refusal.Message)
			}
			if name == "symlink" && refusal.CanStartFresh {
				t.Errorf("%s: Start fresh offered for a symlinked database", cause)
			}
		}
	}
	for cause, want := range map[storage.SchemaRefusalCause]string{
		storage.SchemaRefusalHotJournal:         "journal",
		storage.SchemaRefusalIncompleteBaseline: "restore it from a backup",
		storage.SchemaRefusalCorrupt:            "damaged",
		storage.SchemaRefusalMissingSchema:      "postgresql schema",
		storage.SchemaRefusalSchemaNotUsable:    "postgresql schema",
		// Pending migrations on a read-only database: no Start fresh, and
		// what to make writable.
		storage.SchemaRefusalPendingMigrationsReadOnly: "read-only",
	} {
		if msg := desktopRefusalMessage(&storage.SchemaRefusalError{Cause: cause}); !strings.Contains(strings.ToLower(msg), want) {
			t.Errorf("%s message does not mention %q: %q", cause, want, msg)
		}
	}
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, link)
	if msg := lifecycle.GetStartupRefusal().Message; !strings.Contains(msg, "link") {
		t.Errorf("a symlinked database's message does not say why Start fresh is not offered: %q", msg)
	}
}

// TestMissingTrackingFunctionMessageNamesRepairMode: a schema whose
// revision-tracking function is missing (nothing renamed) gets the repair
// mode remedy, not the rename statements.
func TestMissingTrackingFunctionMessageNamesRepairMode(t *testing.T) {
	refusal := &storage.SchemaRefusalError{Cause: storage.SchemaRefusalTriggerFunctionsChanged, Backend: "postgres",
		Reason: storage.SchemaRefusalReasonFunctionsMissing,
		Detail: "1 of its revision-tracking trigger functions are missing: apexload_mint_script_content_revision",
		Remedy: "Start once with APEXLOAD_SCHEMA_REPAIR=1 ..."}
	msg := desktopRefusalMessage(refusal)
	if !strings.Contains(msg, "APEXLOAD_SCHEMA_REPAIR") || !strings.Contains(msg, "missing") || strings.Contains(msg, "renamed") {
		t.Fatalf("message for a missing tracking function = %q", msg)
	}
}

// TestRepairFailureRefusalIsNotARename: the refusal given when repair mode
// could not re-create a missing function gets the repair remedy, not the
// rename text; the screen branches on the typed reason.
func TestRepairFailureRefusalIsNotARename(t *testing.T) {
	refusal := &storage.SchemaRefusalError{Cause: storage.SchemaRefusalTriggerFunctionsChanged, Backend: "postgres",
		Reason: storage.SchemaRefusalReasonFunctionsMissing,
		Detail: "1 of its revision-tracking trigger functions were missing (apexload_bump_script_placement_revision), and repair mode could not re-create them and all their triggers (apexload_bump_script_placement_revision: permission denied for schema app)",
		Remedy: "Start once with APEXLOAD_SCHEMA_REPAIR=1 and a login that may create functions in the schema and owns its tables (the schema owner), which re-creates the functions and their triggers; or restore the schema from a backup."}
	msg := desktopRefusalMessage(refusal)
	if strings.Contains(msg, "renamed") || !strings.Contains(msg, "APEXLOAD_SCHEMA_REPAIR") {
		t.Fatalf("message = %q", msg)
	}
	renamed := desktopRefusalMessage(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalTriggerFunctionsChanged, Backend: "postgres"})
	if !strings.Contains(renamed, "renamed") {
		t.Fatalf("a changed function's message = %q", renamed)
	}
}

// TestPostgresPendingMigrationsReadOnlyMessageSpeaksOfTheSchema: on a
// PostgreSQL store the read-only refusal speaks of the schema and the login,
// never of a local database.
func TestPostgresPendingMigrationsReadOnlyMessageSpeaksOfTheSchema(t *testing.T) {
	msg := desktopRefusalMessage(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPendingMigrationsReadOnly, Backend: "postgres"})
	if strings.Contains(strings.ToLower(msg), "local database") || !strings.Contains(msg, "PostgreSQL schema") || !strings.Contains(msg, "login") {
		t.Fatalf("PostgreSQL pending_migrations_read_only message = %q", msg)
	}
}

// Start fresh replaces the initialisation channel under the lifecycle lock
// while shutdown and failures publish it: no race (run with -race), and a
// shutdown during Start fresh leaves nothing waiting.
func TestStartFreshRacesShutdownPublishInitialisation(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APEXLOAD_DESKTOP_APP_DATA", appData)
	t.Setenv("APEXLOAD_DB", "")
	t.Setenv("APEXLOAD_STORE", "")
	t.Setenv("APEXLOAD_DATABASE_URL", "")
	db := filepath.Join(appData, "apexload.db")
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, db)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = lifecycle.startFresh(context.Background())
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			lifecycle.publishInitialisation()
		}
	}()
	wg.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lifecycle.shutdownController(ctx, desktopShutdownHooks{})
	lifecycle.lifecycleMu.RLock()
	closed := lifecycle.initialisedClosed
	lifecycle.lifecycleMu.RUnlock()
	if !closed {
		t.Fatal("after shutdown the initialisation channel is still open")
	}
}

// The reset is needed: a GetAPIOrigin that starts while Start fresh is
// starting the engine waits for it and gets its origin, instead of failing
// on the refused start's already-published channel.
func TestGetAPIOriginDuringStartFreshWaitsForTheNewStart(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APEXLOAD_DESKTOP_APP_DATA", appData)
	t.Setenv("APEXLOAD_DB", "")
	t.Setenv("APEXLOAD_STORE", "")
	t.Setenv("APEXLOAD_DATABASE_URL", "")
	db := filepath.Join(appData, "apexload.db")
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	lifecycle := newDesktopControllerLifecycle()
	// This starts a real controller (fresh database and migrations); under the
	// full parallel suite that takes longer than the 10 s product default.
	lifecycle.apiReadyWait = time.Minute
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, db)
	lifecycle.retrySetup = desktopControllerSetup{Capability: "cap", RecorderProxyToken: strings.Repeat("t", 40)}
	lifecycle.publishInitialisation() // the refused start published its channel
	type answer struct {
		origin string
		err    error
	}
	answers := make(chan answer, 1)
	startFreshAfterResetTestHook = func() {
		go func() {
			origin, err := lifecycle.GetAPIOrigin()
			answers <- answer{origin, err}
		}()
		time.Sleep(50 * time.Millisecond)
	}
	t.Cleanup(func() { startFreshAfterResetTestHook = nil })
	result, err := lifecycle.startFresh(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		lifecycle.shutdownController(ctx, desktopShutdownHooks{})
	})
	if err != nil || result.StartError != "" {
		t.Fatalf("startFresh = %+v, %v", result, err)
	}
	select {
	case got := <-answers:
		if got.err != nil || got.origin == "" {
			t.Fatalf("GetAPIOrigin during Start fresh = %q, %v", got.origin, got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("GetAPIOrigin did not return")
	}
}

// On Windows a read-only file takes a hard link but refuses removal: the
// extra name is removed again, and if that fails too the error names it.
func TestMoveAsideReportsAStrayNameItCannotRemove(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	previous := removeDatabaseFile
	t.Cleanup(func() { removeDatabaseFile = previous })
	removeDatabaseFile = func(path string) error { return errors.New("access is denied") }
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err == nil || !strings.Contains(err.Error(), "extra name") || !strings.Contains(err.Error(), "pre-baseline") {
		t.Fatalf("move = %v, want an error naming the extra name", err)
	}
	if got := readFile(t, db); got != "contents of apexload.db" {
		t.Fatalf("the database changed: %q", got)
	}
}
