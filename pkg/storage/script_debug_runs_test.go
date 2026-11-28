package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func newScriptDebugRunsTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "script-debug-runs.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func makeTestSavedDebugRun(id, projectID, scriptID, sessionID, mode string, createdAt time.Time) ScriptDebugRun {
	vusers := 1
	var summary json.RawMessage
	if mode == ScriptDebugRunModeConcurrency {
		vusers = 10
		summary = json.RawMessage(`{"vusers":10,"outcome":"failed","errors":1}`)
	}
	return ScriptDebugRun{
		ScriptDebugRunMeta: ScriptDebugRunMeta{
			ScriptDebugRunHeader: ScriptDebugRunHeader{
				ID:                    id,
				ProjectID:             projectID,
				ScriptID:              scriptID,
				SourceSessionID:       sessionID,
				Name:                  "Run " + id,
				Note:                  "Initial baseline check",
				Mode:                  mode,
				Outcome:               "passed",
				Protocol:              "http",
				ScriptContentRevision: "scr-v1-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				ScriptContentHash:     "sha256:abc123",
				VUsers:                vusers,
				StopMode:              "natural",
				Iterations:            2,
				DurationMS:            420,
				StartedAt:             createdAt.Add(-time.Second),
				CompletedAt:           createdAt,
				Header:                json.RawMessage(`{"outcome":"passed","passed_actions":3,"failed_actions":0}`),
				EvidenceBytes:         128,
				CreatedBy:             "editor@example.com",
				CreatedAt:             createdAt,
				ExpiresAt:             createdAt.Add(DefaultSavedDebugRunTTL),
			},
			Config:  json.RawMessage(`{"group":"default","iterations":2}`),
			Summary: summary,
		},
		Evidence:      json.RawMessage(`{"session":{"id":"` + sessionID + `","events":[]}}`),
		ClientContext: json.RawMessage(`{"script_name":"Checkout","seed_variable_names":["token"]}`),
	}
}

func checkScriptDebugRunsContract(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	for _, projectID := range []string{"sdr-proj-a", "sdr-proj-b"} {
		if err := store.SaveProject(&Project{ID: projectID, Name: projectID, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("SaveProject(%s): %v", projectID, err)
		}
	}
	scripts := []*dsl.Script{
		{ID: "sdr-script-a1", Name: "Checkout A1", ProjectID: "sdr-proj-a"},
		{ID: "sdr-script-a2", Name: "Catalog A2", ProjectID: "sdr-proj-a"},
		{ID: "sdr-script-b1", Name: "Health B1", ProjectID: "sdr-proj-b"},
	}
	for _, sc := range scripts {
		if err := store.SaveScript(sc); err != nil {
			t.Fatalf("SaveScript(%s): %v", sc.ID, err)
		}
	}

	// 1. Happy path create + read (Meta vs Full) + script/project ownership checks.
	single := makeTestSavedDebugRun("sdr-run-1", "sdr-proj-a", "sdr-script-a1", "sess-1", ScriptDebugRunModeSingle, now.Add(-10*time.Minute))
	single.Summary = json.RawMessage(`{"should_be_cleared":true}`)
	saved, created, err := store.SaveScriptDebugRun(ctx, single)
	if err != nil || !created || saved.ID != "sdr-run-1" {
		t.Fatalf("SaveScriptDebugRun single = (%+v, %v, %v), want created=true", saved, created, err)
	}
	if len(saved.Summary) != 0 {
		t.Fatalf("single-user save unexpectedly kept Summary: %s", string(saved.Summary))
	}

	meta, err := store.GetScriptDebugRunMeta(ctx, "sdr-proj-a", "sdr-script-a1", "sdr-run-1")
	if err != nil {
		t.Fatalf("GetScriptDebugRunMeta: %v", err)
	}
	if string(meta.Config) != `{"group":"default","iterations":2}` || len(meta.Summary) != 0 {
		t.Fatalf("unexpected Meta fields: config=%s summary=%s", meta.Config, meta.Summary)
	}

	full, err := store.GetScriptDebugRunFull(ctx, "sdr-proj-a", "sdr-script-a1", "sdr-run-1")
	if err != nil {
		t.Fatalf("GetScriptDebugRunFull: %v", err)
	}
	if !strings.Contains(string(full.Evidence), `"sess-1"`) || !strings.Contains(string(full.ClientContext), `"token"`) {
		t.Fatalf("unexpected Full evidence/context: %s / %s", full.Evidence, full.ClientContext)
	}

	if _, err := store.GetScriptDebugRunMeta(ctx, "sdr-proj-b", "sdr-script-a1", "sdr-run-1"); !errors.Is(err, ErrScriptDebugRunNotFound) {
		t.Fatalf("cross-project meta read got err=%v, want ErrScriptDebugRunNotFound", err)
	}
	if _, _, err := store.SaveScriptDebugRun(ctx, makeTestSavedDebugRun("sdr-bad-proj", "sdr-proj-b", "sdr-script-a1", "sess-bad-proj", ScriptDebugRunModeSingle, now)); !errors.Is(err, ErrScriptDebugRunScriptNotFound) {
		t.Fatalf("cross-project script save got err=%v, want ErrScriptDebugRunScriptNotFound", err)
	}
	if _, _, err := store.SaveScriptDebugRun(ctx, makeTestSavedDebugRun("sdr-no-script", "sdr-proj-a", "missing-script", "sess-no-script", ScriptDebugRunModeSingle, now)); !errors.Is(err, ErrScriptDebugRunScriptNotFound) {
		t.Fatalf("missing script save got err=%v, want ErrScriptDebugRunScriptNotFound", err)
	}

	// 2. Idempotency by source_session_id.
	dup := makeTestSavedDebugRun("sdr-run-dup-id", "sdr-proj-a", "sdr-script-a1", "sess-1", ScriptDebugRunModeSingle, now)
	dup.Name = "Different Name Should Return Original"
	idempSaved, idempCreated, err := store.SaveScriptDebugRun(ctx, dup)
	if err != nil || idempCreated || idempSaved.ID != "sdr-run-1" || idempSaved.Name != "Run sdr-run-1" {
		t.Fatalf("idempotent save = (%+v, %v, %v), want existing sdr-run-1 with created=false", idempSaved, idempCreated, err)
	}

	// Cross-script source_session_id conflict rejected.
	crossDup := makeTestSavedDebugRun("sdr-run-cross", "sdr-proj-a", "sdr-script-a2", "sess-1", ScriptDebugRunModeSingle, now)
	if _, _, err := store.SaveScriptDebugRun(ctx, crossDup); !errors.Is(err, ErrScriptDebugRunInvalid) {
		t.Fatalf("cross-script duplicate source_session_id got err=%v, want ErrScriptDebugRunInvalid", err)
	}

	// 3. Per-script cap (20) across modes, plus idempotency when capped.
	for i := 2; i <= MaxSavedDebugRunsPerScript; i++ {
		mode := ScriptDebugRunModeSingle
		if i%2 == 0 {
			mode = ScriptDebugRunModeConcurrency
		}
		run := makeTestSavedDebugRun(
			fmt.Sprintf("sdr-run-%02d", i),
			"sdr-proj-a",
			"sdr-script-a1",
			fmt.Sprintf("sess-%02d", i),
			mode,
			now.Add(time.Duration(i)*time.Second),
		)
		if _, created, err := store.SaveScriptDebugRun(ctx, run); err != nil || !created {
			t.Fatalf("SaveScriptDebugRun(%d): err=%v created=%v", i, err, created)
		}
	}
	overCap := makeTestSavedDebugRun("sdr-run-21", "sdr-proj-a", "sdr-script-a1", "sess-21", ScriptDebugRunModeSingle, now.Add(time.Minute))
	if _, _, err := store.SaveScriptDebugRun(ctx, overCap); !errors.Is(err, ErrScriptDebugRunLimit) {
		t.Fatalf("21st save got err=%v, want ErrScriptDebugRunLimit", err)
	}
	if got, created, err := store.SaveScriptDebugRun(ctx, dup); err != nil || created || got.ID != "sdr-run-1" {
		t.Fatalf("idempotent save while full got (%+v, %v, %v)", got, created, err)
	}

	// 4. Listing: newest-first ordering, mode filter, limit <= 50.
	allList, err := store.ListScriptDebugRuns(ctx, "sdr-proj-a", "sdr-script-a1", "", 0)
	if err != nil || len(allList) != MaxSavedDebugRunsPerScript {
		t.Fatalf("ListScriptDebugRuns all = (%d, %v), want %d", len(allList), err, MaxSavedDebugRunsPerScript)
	}
	if allList[0].ID != "sdr-run-20" || allList[len(allList)-1].ID != "sdr-run-1" {
		t.Fatalf("ordering mismatch: first=%s last=%s", allList[0].ID, allList[len(allList)-1].ID)
	}
	concList, err := store.ListScriptDebugRuns(ctx, "sdr-proj-a", "sdr-script-a1", ScriptDebugRunModeConcurrency, 5)
	if err != nil || len(concList) != 5 {
		t.Fatalf("ListScriptDebugRuns concurrency limit 5 = (%d, %v)", len(concList), err)
	}
	for _, item := range concList {
		if item.Mode != ScriptDebugRunModeConcurrency {
			t.Fatalf("filtered item had mode %q", item.Mode)
		}
	}
	if _, err := store.ListScriptDebugRuns(ctx, "sdr-proj-a", "sdr-script-a1", "bogus", 10); !errors.Is(err, ErrScriptDebugRunInvalid) {
		t.Fatalf("invalid mode filter got err=%v", err)
	}

	// 5. Expiry visibility and PruneExpiredScriptDebugRuns.
	expired := makeTestSavedDebugRun("sdr-a2-expired", "sdr-proj-a", "sdr-script-a2", "sess-a2-exp", ScriptDebugRunModeSingle, now.Add(-91*24*time.Hour))
	expired.ExpiresAt = now.Add(-time.Minute)
	if _, _, err := store.SaveScriptDebugRun(ctx, expired); err != nil {
		t.Fatalf("SaveScriptDebugRun expired: %v", err)
	}
	if _, err := store.GetScriptDebugRunFull(ctx, "sdr-proj-a", "sdr-script-a2", "sdr-a2-expired"); !errors.Is(err, ErrScriptDebugRunNotFound) {
		t.Fatalf("expired GetScriptDebugRunFull got err=%v, want ErrScriptDebugRunNotFound", err)
	}
	if a2List, err := store.ListScriptDebugRuns(ctx, "sdr-proj-a", "sdr-script-a2", "", 10); err != nil || len(a2List) != 0 {
		t.Fatalf("expired run appeared in list: %+v err=%v", a2List, err)
	}
	// Replacing an unpruned expired source_session_id succeeds cleanly.
	refreshed := makeTestSavedDebugRun("sdr-a2-refreshed", "sdr-proj-a", "sdr-script-a2", "sess-a2-exp", ScriptDebugRunModeSingle, now)
	if got, created, err := store.SaveScriptDebugRun(ctx, refreshed); err != nil || !created || got.ID != "sdr-a2-refreshed" {
		t.Fatalf("replacing expired session got (%+v, %v, %v)", got, created, err)
	}

	expiredPrune := makeTestSavedDebugRun("sdr-a2-prune-me", "sdr-proj-a", "sdr-script-a2", "sess-a2-prune", ScriptDebugRunModeSingle, now.Add(-91*24*time.Hour))
	expiredPrune.ExpiresAt = now.Add(-time.Second)
	if _, _, err := store.SaveScriptDebugRun(ctx, expiredPrune); err != nil {
		t.Fatalf("save expiredPrune: %v", err)
	}
	pruned, err := store.PruneExpiredScriptDebugRuns(ctx, now)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneExpiredScriptDebugRuns = (%d, %v), want (1, nil)", pruned, err)
	}
	prunedAgain, err := store.PruneExpiredScriptDebugRuns(ctx, now)
	if err != nil || prunedAgain != 0 {
		t.Fatalf("second PruneExpiredScriptDebugRuns = (%d, %v), want (0, nil)", prunedAgain, err)
	}

	// 6. Delete + frees slot + script/project delete cascades.
	if err := store.DeleteScriptDebugRun(ctx, "sdr-proj-b", "sdr-script-a1", "sdr-run-20"); !errors.Is(err, ErrScriptDebugRunNotFound) {
		t.Fatalf("wrong project delete got err=%v, want ErrScriptDebugRunNotFound", err)
	}
	if err := store.DeleteScriptDebugRun(ctx, "sdr-proj-a", "sdr-script-a1", "sdr-run-20"); err != nil {
		t.Fatalf("DeleteScriptDebugRun: %v", err)
	}
	if _, created, err := store.SaveScriptDebugRun(ctx, overCap); err != nil || !created {
		t.Fatalf("save after delete freed slot = (%v, %v)", created, err)
	}

	// Script delete removes script-a2 runs while keeping script-a1.
	if err := store.DeleteScript("sdr-script-a2"); err != nil {
		t.Fatalf("DeleteScript(sdr-script-a2): %v", err)
	}
	if _, err := store.GetScriptDebugRunFull(ctx, "sdr-proj-a", "sdr-script-a2", "sdr-a2-refreshed"); !errors.Is(err, ErrScriptDebugRunNotFound) {
		t.Fatalf("after DeleteScript, saved run still found: err=%v", err)
	}
	if listA1, err := store.ListScriptDebugRuns(ctx, "sdr-proj-a", "sdr-script-a1", "", 50); err != nil || len(listA1) != MaxSavedDebugRunsPerScript {
		t.Fatalf("script-a2 delete affected script-a1: len=%d err=%v", len(listA1), err)
	}

	// Keep one saved run on proj-b to ensure project-a delete does not touch proj-b.
	bRun := makeTestSavedDebugRun("sdr-b1-run", "sdr-proj-b", "sdr-script-b1", "sess-b1", ScriptDebugRunModeSingle, now)
	if _, _, err := store.SaveScriptDebugRun(ctx, bRun); err != nil {
		t.Fatalf("save bRun: %v", err)
	}
	if err := store.DeleteProject("sdr-proj-a"); err != nil {
		t.Fatalf("DeleteProject(sdr-proj-a): %v", err)
	}
	if _, err := store.GetScriptDebugRunFull(ctx, "sdr-proj-a", "sdr-script-a1", "sdr-run-1"); !errors.Is(err, ErrScriptDebugRunNotFound) {
		t.Fatalf("after DeleteProject, run still found: err=%v", err)
	}
	if gotB, err := store.GetScriptDebugRunFull(ctx, "sdr-proj-b", "sdr-script-b1", "sdr-b1-run"); err != nil || gotB.ID != "sdr-b1-run" {
		t.Fatalf("DeleteProject(a) affected project b: (%+v, %v)", gotB, err)
	}

	// 7. Validation bounds.
	oversizedCtx := makeTestSavedDebugRun("sdr-bad-ctx", "sdr-proj-b", "sdr-script-b1", "sess-bad-ctx", ScriptDebugRunModeSingle, now)
	oversizedCtx.ClientContext = json.RawMessage(`{"pad":"` + strings.Repeat("a", MaxSavedDebugRunClientContextBytes+1) + `"}`)
	if _, _, err := store.SaveScriptDebugRun(ctx, oversizedCtx); !errors.Is(err, ErrScriptDebugRunInvalid) {
		t.Fatalf("oversized client_context got err=%v, want ErrScriptDebugRunInvalid", err)
	}
	oversizedSum := makeTestSavedDebugRun("sdr-bad-sum", "sdr-proj-b", "sdr-script-b1", "sess-bad-sum", ScriptDebugRunModeConcurrency, now)
	oversizedSum.Summary = json.RawMessage(`{"pad":"` + strings.Repeat("b", MaxSavedDebugRunSummaryBytes+1) + `"}`)
	if _, _, err := store.SaveScriptDebugRun(ctx, oversizedSum); !errors.Is(err, ErrScriptDebugRunInvalid) {
		t.Fatalf("oversized summary got err=%v, want ErrScriptDebugRunInvalid", err)
	}
	badJSON := makeTestSavedDebugRun("sdr-bad-json", "sdr-proj-b", "sdr-script-b1", "sess-bad-json", ScriptDebugRunModeSingle, now)
	badJSON.Evidence = json.RawMessage(`{broken`)
	if _, _, err := store.SaveScriptDebugRun(ctx, badJSON); !errors.Is(err, ErrScriptDebugRunInvalid) {
		t.Fatalf("invalid evidence JSON got err=%v, want ErrScriptDebugRunInvalid", err)
	}
	badMode := makeTestSavedDebugRun("sdr-bad-mode", "sdr-proj-b", "sdr-script-b1", "sess-bad-mode", "replay", now)
	if _, _, err := store.SaveScriptDebugRun(ctx, badMode); !errors.Is(err, ErrScriptDebugRunInvalid) {
		t.Fatalf("invalid mode got err=%v, want ErrScriptDebugRunInvalid", err)
	}
}

func TestScriptDebugRunsSQLite(t *testing.T) {
	store := newScriptDebugRunsTestStore(t)
	checkScriptDebugRunsContract(t, store)
}

func TestScriptDebugRunsMigrationUpgradesSealedBaselineSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade-101.db")
	prevMigrations := schemaMigrations
	schemaMigrations = nil
	t.Cleanup(func() { schemaMigrations = prevMigrations })

	baseStore, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open baseline store: %v", err)
	}
	baseStatus, err := baseStore.SchemaStatus()
	if err != nil || baseStatus.AppliedVersion != baselineSchemaVersion || len(baseStatus.Applied) != 1 {
		_ = baseStore.Close()
		t.Fatalf("baseline schema status = %#v, err = %v", baseStatus, err)
	}
	var tableCount int
	if err := baseStore.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'script_debug_runs'`).Scan(&tableCount); err != nil {
		_ = baseStore.Close()
		t.Fatalf("query sqlite_master: %v", err)
	}
	if tableCount != 0 {
		_ = baseStore.Close()
		t.Fatalf("baseline 100 unexpectedly created script_debug_runs (%d)", tableCount)
	}
	if err := baseStore.Close(); err != nil {
		t.Fatalf("close baseline store: %v", err)
	}

	schemaMigrations = prevMigrations
	migrated, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("open store for migration 101: %v", err)
	}
	status, err := migrated.SchemaStatus()
	if err != nil {
		_ = migrated.Close()
		t.Fatalf("migrated SchemaStatus: %v", err)
	}
	// The baseline is upgraded to the head, which includes 101 and every
	// migration appended after it.
	head := prevMigrations[len(prevMigrations)-1].version
	if status.AppliedVersion != head || len(status.Applied) != 1+len(prevMigrations) || status.Applied[1].Version != 101 || len(status.Drift) != 0 {
		_ = migrated.Close()
		t.Fatalf("migrated status = %#v, want version %d with %d ledger rows (101 second) and 0 drift", status, head, 1+len(prevMigrations))
	}

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if err := migrated.SaveProject(&Project{ID: "mig101-proj", Name: "mig101-proj", CreatedAt: now, UpdatedAt: now}); err != nil {
		_ = migrated.Close()
		t.Fatalf("SaveProject: %v", err)
	}
	if err := migrated.SaveScript(&dsl.Script{ID: "mig101-script", Name: "Mig101", ProjectID: "mig101-proj"}); err != nil {
		_ = migrated.Close()
		t.Fatalf("SaveScript: %v", err)
	}
	run := makeTestSavedDebugRun("mig101-run", "mig101-proj", "mig101-script", "sess-mig101", ScriptDebugRunModeConcurrency, now)
	saved, created, err := migrated.SaveScriptDebugRun(ctx, run)
	if err != nil || !created || saved.ID != "mig101-run" {
		_ = migrated.Close()
		t.Fatalf("SaveScriptDebugRun = (%+v, %v, %v)", saved, created, err)
	}
	loaded, err := migrated.GetScriptDebugRunFull(ctx, "mig101-proj", "mig101-script", "mig101-run")
	if err != nil || loaded.ID != "mig101-run" || !strings.Contains(string(loaded.Evidence), `"sess-mig101"`) {
		_ = migrated.Close()
		t.Fatalf("GetScriptDebugRunFull = (%+v, %v)", loaded, err)
	}
	if err := migrated.Close(); err != nil {
		t.Fatalf("close migrated store: %v", err)
	}

	assertQuietRestart(t, "SQLite", reopenSQLiteStoreObserved(t, path))
}
