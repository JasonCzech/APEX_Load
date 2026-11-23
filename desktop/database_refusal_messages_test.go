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
		storage.SchemaRefusalCorrupt,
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
