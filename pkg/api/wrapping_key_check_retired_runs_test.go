package api

// HA-05 x HA-16: a terminal run's continuity checkpoint is retired (its
// sealed token, adoption intents and stop proofs go), so the first-canary
// check finds an ended run's token only in rows written before HA-16, and
// otherwise judges the key by the sealed pinned secrets the retired record
// keeps (and what a retired evacuation journal still nests).

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// writePreRetireContinuityCheckpoint writes raw into an ended run's
// continuity column, as a row written before HA-16 holds it. No store method
// writes a terminal run's column (UpdateTestContinuityCheckpointIfLeaseHeld
// arms executing runs only), so it goes to the database directly.
func writePreRetireContinuityCheckpoint(t *testing.T, store *storage.SQLiteStore, id, raw string) {
	t.Helper()
	info := store.BackendInfo()
	driver, query := "sqlite", `UPDATE tests SET continuity_checkpoint_json = ? WHERE id = ?`
	if info.Type == "postgres" {
		driver, query = "pgx", `UPDATE tests SET continuity_checkpoint_json = $1 WHERE id = $2`
	}
	db, err := sql.Open(driver, info.DSN)
	if err != nil {
		t.Fatal("open the fixture's database")
	}
	defer db.Close()
	result, err := db.ExecContext(context.Background(), query, raw, id)
	if err != nil {
		t.Fatalf("write the pre-HA-16 checkpoint: %v", err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 1 {
		t.Fatalf("write the pre-HA-16 checkpoint: %d rows, %v", rows, err)
	}
}

// retiredRunFixture is how sealRetiredRun stores its run.
type retiredRunFixture struct {
	// pinned, when set, are the run's pinned secrets, sealed with its token.
	pinned map[int]map[string]string
	// journal stores the armed checkpoint as the prior of a failed-closed
	// evacuation journal instead.
	journal bool
}

// sealRetiredRun stores a continue-policy run key armed, then ends it with
// status through the store's terminal write, which retires its checkpoint
// (HA-16), and returns the stored record. It fails unless the retire dropped
// the token and kept any sealed pinned secrets.
func sealRetiredRun(t *testing.T, store *storage.SQLiteStore, key keywrap.KeyWrapper, id, status string, fixture retiredRunFixture) string {
	t.Helper()
	ctx := context.Background()
	sealer := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(key))
	leadership := newExecutionLeadership(store, "sealer")
	leadership.tick()
	sealer.leadership, sealer.durableExecutionFence = leadership, true
	owner, _ := leadership.executionLeaseTerm()
	defer func() {
		sealer.beginShutdown()
		if err := store.ReleaseSchedulerLease(executionLeaseName, owner); err != nil {
			t.Fatal(err)
		}
	}()
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: time.Now().UTC(), Groups: []any{}}); err != nil {
		t.Fatalf("save %s: %v", id, err)
	}
	shards := map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: "gen-a:9091", VUsers: 5}}}
	token := bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize)
	checkpoint, err := sealer.sealRunContinuityCheckpoint(ctx, id, 0, "old-leader", token, shards, nil, nil, nil, fixture.pinned, runContinuityCheckpoint{})
	if err != nil {
		t.Fatal(err)
	}
	var value any = checkpoint
	if fixture.journal {
		value = runEvacuationCheckpoint{
			Version: runEvacuationCheckpointVersion, TestID: id, Source: "gen-a:9091", Generation: 1, OwnerID: owner,
			PreparedAt: time.Now().UTC(), Phase: runEvacuationPhasePrepared,
			BeforeShards: shards, Prior: checkpoint,
			NextShards: map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: "gen-b:9091", VUsers: 5}}},
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.journal && !interruptedRunEvacuation(string(encoded)) {
		t.Fatal("the journal fixture is not an evacuation journal")
	}
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(id, string(encoded), executionLeaseName, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("arm %s: %s %v", id, result, err)
	}
	ended := time.Now().UTC()
	if err := store.UpdateTestStatus(id, status, &ended, ""); err != nil {
		t.Fatal(err)
	}
	record, err := store.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	stored := record.ContinuityCheckpoint
	if stored == "" || strings.Contains(stored, "run_supervision_token") {
		t.Fatalf("the terminal write did not retire the checkpoint: %s", stored)
	}
	if keeps := strings.Contains(stored, "pinned_secret_key"); keeps != (fixture.pinned != nil) {
		t.Fatalf("retired checkpoint keeps a pinned-secret key = %v, want %v: %s", keeps, fixture.pinned != nil, stored)
	}
	return stored
}

// probingServer is a controller that has not led yet: its runs stay as
// stored.
func probingServer(t *testing.T, store *storage.SQLiteStore, key keywrap.KeyWrapper) *Server {
	t.Helper()
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(key), WithExecutionLeadership(newExecutionLeadership(store, "starting")))
	t.Cleanup(runner.beginShutdown)
	return &Server{runner: runner, store: store}
}

func canaryRecorded(store *storage.SQLiteStore) bool {
	raw, _ := store.GetSetting(installationWrappingKeyCanariesSetting)
	return raw != ""
}

var retiredRunPinnedSecrets = map[int]map[string]string{0: {"api_key": "pinned-value"}}

// The retired record of a run that ended after HA-16 is evidence through its
// sealed pinned secrets, with a run token's opens / refuses semantics; one
// with no sealed data contributes none; a row written before HA-16 still
// counts by its token.
func TestFirstCanaryJudgesTheKeyByWhatRetiredRunsKeep(t *testing.T) {
	ctx := context.Background()
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")
	for _, fixture := range []struct {
		name    string
		fixture retiredRunFixture
	}{
		{"an ended run's retired checkpoint", retiredRunFixture{pinned: retiredRunPinnedSecrets}},
		{"an ended run's retired evacuation journal", retiredRunFixture{pinned: retiredRunPinnedSecrets, journal: true}},
	} {
		t.Run(fixture.name+" whose pinned secrets open: recorded", func(t *testing.T) {
			store := testCanaryStore(t)
			sealRetiredRun(t, store, installed, "ended-run", "FAILED", fixture.fixture)
			server := probingServer(t, store, installed)
			found, err := server.installationSealedDataProbe(ctx, installed)
			if err != nil || found.opened != 1 || found.retainedRefused != 0 || found.staleRefused != 0 {
				t.Fatalf("probe = %+v, %v; want the pinned-secret key opened", found, err)
			}
			if err := verifyInstallationWrappingKeyWithProbe(ctx, store, installed, false, server.installationSealedDataProbe); err != nil || !canaryRecorded(store) {
				t.Fatalf("first check = %v, recorded %v", err, canaryRecorded(store))
			}
		})
		t.Run(fixture.name+" whose pinned secrets refuse: nothing is recorded", func(t *testing.T) {
			store := testCanaryStore(t)
			sealRetiredRun(t, store, installed, "ended-run", "COMPLETE", fixture.fixture)
			server := probingServer(t, store, other)
			found, err := server.installationSealedDataProbe(ctx, other)
			if err != nil || found.opened != 0 || found.retainedRefused != 1 {
				t.Fatalf("probe = %+v, %v; want the pinned-secret key refused", found, err)
			}
			err = verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, server.installationSealedDataProbe)
			if !errors.Is(err, errInstallationWrappingKeyMismatch) || !errors.Is(err, errInstallationWrappingKeyUnverified) || canaryRecorded(store) {
				t.Fatalf("first check = %v, recorded %v; want an unverified-sealed-data mismatch", err, canaryRecorded(store))
			}
			// The installation's key opens it and records the canary.
			right := probingServer(t, store, installed)
			if err := verifyInstallationWrappingKeyWithProbe(ctx, store, installed, false, right.installationSealedDataProbe); err != nil {
				t.Fatalf("the installation's key: %v", err)
			}
		})
	}

	t.Run("refused pinned secrets while other data opens: recorded, with a warning", func(t *testing.T) {
		logs := captureLogs(t)
		store := testCanaryStore(t)
		sealRetiredRun(t, store, installed, "older-run", "COMPLETE", retiredRunFixture{pinned: retiredRunPinnedSecrets})
		sealContinueRuns(t, store, other, map[string]string{"active-run": "RUNNING"})
		server := probingServer(t, store, other)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, server.installationSealedDataProbe); err != nil {
			t.Fatalf("older sealed secrets refused a key an active run's token opens: %v", err)
		}
		if !canaryRecorded(store) || !strings.Contains(logs.String(), "cannot open some older sealed data") || !strings.Contains(logs.String(), "run_sealed_items=1") {
			t.Fatalf("recorded=%v, log:\n%s", canaryRecorded(store), logs.String())
		}
	})

	t.Run("an ended run with no sealed data left contributes nothing", func(t *testing.T) {
		store := testCanaryStore(t)
		sealRetiredRun(t, store, installed, "ended-run", "ABORTED", retiredRunFixture{})
		sealRetiredRun(t, store, installed, "ended-journal", "FAILED", retiredRunFixture{journal: true})
		server := probingServer(t, store, other)
		found, err := server.installationSealedDataProbe(ctx, other)
		if err != nil || found != (sealedDataProbeResult{}) {
			t.Fatalf("probe = %+v, %v; want no evidence", found, err)
		}
		// With no sealed data at all, the first key defines the installation.
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, server.installationSealedDataProbe); err != nil || !canaryRecorded(store) {
			t.Fatalf("first check = %v, recorded %v", err, canaryRecorded(store))
		}
	})

	t.Run("a row written before HA-16 still counts by its token", func(t *testing.T) {
		store := testCanaryStore(t)
		sealContinueRuns(t, store, installed, map[string]string{"ended-run": "COMPLETE"})
		record, err := store.GetTest("ended-run")
		if err != nil || !strings.Contains(record.ContinuityCheckpoint, "run_supervision_token") {
			t.Fatalf("fixture = %+v, %v; want the pre-HA-16 token kept", record, err)
		}
		found, err := probingServer(t, store, other).installationSealedDataProbe(ctx, other)
		if err != nil || found.staleRefused != 1 || found.opened != 0 {
			t.Fatalf("probe = %+v, %v; want the ended run's token refused", found, err)
		}
		found, err = probingServer(t, store, installed).installationSealedDataProbe(ctx, installed)
		if err != nil || found.opened != 1 {
			t.Fatalf("probe = %+v, %v; want the ended run's token opened", found, err)
		}
	})
}

// A journal's nested checkpoints that share a token or a pinned-secret key
// are tried once; a checkpoint's token comes before its pinned-secret key,
// and an active run's token is the only item that refuses a key on its own.
func TestStoredRunSealedItemsListsEachSealedValueOnce(t *testing.T) {
	pinnedKey := &keywrap.WrappedKey{Ciphertext: "cGlubmVk"}
	prior := runContinuityCheckpoint{Version: runContinuityCheckpointVersion, ExecutionGeneration: 3, RunSupervisionToken: keywrap.WrappedKey{Ciphertext: "dG9rZW4"}, PinnedSecretCiphertext: "c2VjcmV0", PinnedSecretKey: pinnedKey}
	rollForward := prior
	journal := runEvacuationCheckpoint{Version: runEvacuationCheckpointVersion, TestID: "run", Source: "gen-a:9091", Generation: 3, Phase: runEvacuationPhaseStaged, Prior: prior, RollForwardCheckpoint: &rollForward}
	encoded, err := json.Marshal(journal)
	if err != nil {
		t.Fatal(err)
	}
	items := storedRunSealedItems(&ManagedTest{ID: "run", Status: "RUNNING", continuityCheckpoint: string(encoded)})
	if len(items) != 2 || items[0].kind != runSealedRetained || items[0].wrapped.Ciphertext != "dG9rZW4" ||
		string(items[0].aad) != string(runSupervisionTokenAAD("run", 3)) || items[1].wrapped.Ciphertext != "cGlubmVk" || string(items[1].aad) != string(runSecretSnapshotAAD("run")) {
		t.Fatalf("journal items = %+v", items)
	}
	plain, err := json.Marshal(prior)
	if err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string]runSealedItemKind{"RUNNING": runSealedActiveToken, "COMPLETE": runSealedEndedToken} {
		items := storedRunSealedItems(&ManagedTest{ID: "run", Status: status, continuityCheckpoint: string(plain)})
		if len(items) != 2 || items[0].kind != want || items[1].kind != runSealedRetained {
			t.Fatalf("%s checkpoint items = %+v", status, items)
		}
	}
	for _, raw := range []string{"", "not json", `{"version":99}`} {
		if items := storedRunSealedItems(&ManagedTest{ID: "run", Status: "RUNNING", continuityCheckpoint: raw}); len(items) != 0 {
			t.Fatalf("items of %q = %+v", raw, items)
		}
	}
}

// The probe tries at most maxSealedDataProbes items, an active run's token
// first however many newer ended runs keep sealed secrets, then the newest
// runs' items: the oldest ended runs, whose secrets the probing key sealed,
// are never reached.
func TestSealedDataProbeTriesActiveTokensFirstWithinItsBound(t *testing.T) {
	ctx := context.Background()
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")
	runner := NewTestRunner(10, NewHub(), testCanaryStore(t), WithRunContinuityKeyWrapper(other))
	t.Cleanup(runner.beginShutdown)
	stored := func(id, status string, at time.Time, withToken bool, sealer keywrap.KeyWrapper) *ManagedTest {
		checkpoint := runContinuityCheckpoint{Version: runContinuityCheckpointVersion, ExecutionGeneration: 2}
		if withToken {
			sealed, err := sealRunSupervisionToken(ctx, installed, id, 2, bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize))
			if err != nil {
				t.Fatal(err)
			}
			checkpoint.RunSupervisionToken = sealed
		} else {
			ciphertext, key, err := sealRunPinnedSecrets(ctx, sealer, id, retiredRunPinnedSecrets)
			if err != nil {
				t.Fatal(err)
			}
			checkpoint.PinnedSecretCiphertext, checkpoint.PinnedSecretKey = ciphertext, key
		}
		encoded, err := json.Marshal(checkpoint)
		if err != nil {
			t.Fatal(err)
		}
		started := at
		return &ManagedTest{ID: id, Status: status, CreatedAt: at, StartedAt: &started, continuityCheckpoint: string(encoded)}
	}
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	runner.mu.Lock()
	runner.tests = map[string]*ManagedTest{"active-run": stored("active-run", "RUNNING", base, true, installed)}
	for i := range maxSealedDataProbes + 4 {
		id := "ended-" + strings.Repeat("x", i+1)
		sealer := installed
		if i < 4 {
			// Beyond the bound: they would open.
			sealer = other
		}
		runner.tests[id] = stored(id, "COMPLETE", base.Add(time.Duration(i+1)*time.Hour), false, sealer)
	}
	runner.mu.Unlock()
	server := &Server{runner: runner}
	found, err := server.installationSealedDataProbe(ctx, other)
	if err != nil || found.activeRefused != 1 || found.retainedRefused != maxSealedDataProbes-1 || found.opened != 0 {
		t.Fatalf("probe = %+v, %v; want the active token and %d newest retained items", found, err, maxSealedDataProbes-1)
	}
}
