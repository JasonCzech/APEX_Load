package api

// HA-05: with no canary yet, the first controller to check judges its key by
// what the installation sealed: stored runs, and also the other stores the
// same key wrapper seals (secrets, sessions, business keys, live tables,
// connection credentials). A controller with no wrapping key does not contend
// in an installation that uses one.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

// sealStoredProjectSecret stores one encrypted project secret sealed under key.
func sealStoredProjectSecret(t *testing.T, store *storage.SQLiteStore, key keywrap.KeyWrapper) {
	t.Helper()
	secrets := &secretstore.DatabaseStore{Records: store, Wrapper: key}
	if _, err := secrets.Create(context.Background(), storage.DefaultProjectID, "api_key", "secret-value", "tester"); err != nil {
		t.Fatalf("seal a project secret: %v", err)
	}
}

// saveFailPolicyRun stores an ended run that sealed nothing (the default fail
// policy arms no continuity).
func saveFailPolicyRun(t *testing.T, store *storage.SQLiteStore, id string) {
	t.Helper()
	ended := time.Now().UTC()
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "COMPLETE", StartTime: ended.Add(-time.Minute), EndTime: &ended, Groups: []any{}}); err != nil {
		t.Fatalf("save %s: %v", id, err)
	}
}

// sealEveryStoredSource stores one item sealed under key in each store the
// probe samples besides runs, each through the code that seals it in
// production, and returns how many it stored.
func sealEveryStoredSource(t *testing.T, store *storage.SQLiteStore, key keywrap.KeyWrapper) int {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	sealStoredProjectSecret(t, store, key)

	if err := store.SaveApplication(&storage.Application{ID: "app-sealed", ProjectID: storage.DefaultProjectID, Name: "Sealed app", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("save an application: %v", err)
	}
	applicationSecrets := &secretstore.DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: store}, Wrapper: key}
	if _, err := applicationSecrets.Create(ctx, storage.ApplicationSecretScopeID("app-sealed"), "app_key", "app-secret-value", "tester"); err != nil {
		t.Fatalf("seal an application secret: %v", err)
	}

	sessions := &secretstore.ProtectedSourceSessionStore{Records: store, Wrapper: key}
	if err := sessions.Create(ctx, secretstore.ProtectedSourceSession{ID: "source-session", ProjectID: storage.DefaultProjectID, Actor: "tester", Values: map[string]string{"password": "session-value"}, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
		t.Fatalf("seal a protected-source session: %v", err)
	}

	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(key))
	defer runner.beginShutdown()
	if _, err := runner.businessKeyDigester(ctx, storage.DefaultProjectID); err != nil {
		t.Fatalf("seal a business key: %v", err)
	}

	cluster := &storage.ClusterConnection{ID: "cluster-sealed", Name: "sealed", Kind: storage.ClusterKindGeneric, APIServerURL: "https://k8s.example.com:6443", Namespace: "apex", TLSMode: storage.ClusterTLSSystemRoots, AuthMode: storage.ClusterAuthStaticToken}
	var err error
	if cluster.StaticTokenCiphertext, cluster.StaticTokenWrappedKey, err = sealClusterCredential(ctx, key, cluster.ID, clusterCredentialStaticToken, "cluster-token"); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateClusterConnection(cluster); err != nil {
		t.Fatalf("store a cluster connection: %v", err)
	}
	cloud := &storage.CloudConnection{ID: "cloud-sealed", Name: "AWS", Provider: storage.CloudProviderAWS, AuthMode: storage.CloudAuthAWSStaticKeys, AWSRegion: "us-east-1", AWSAccessKeyID: "AKIAIOSFODNN7EXAMPLE"}
	if cloud.AWSSecretKeyCiphertext, cloud.AWSSecretKeyWrappedKey, err = sealCredentialEnvelope(ctx, key, cloudCredentialAAD(cloud.ID, cloudCredentialAWSSecretKey), "cloud credential", "aws-secret"); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateCloudConnection(cloud); err != nil {
		t.Fatalf("store a cloud connection: %v", err)
	}

	// A run live table holds its encrypted seed after the key, up to the
	// recovery seed budget: the probe reads only a prefix of it.
	liveMetadata := func(id string, seed json.RawMessage) string {
		cipher, err := newLiveTableCipher(ctx, key, id)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(liveTablePrivateMetadata{Version: 1, Key: cipher.wrapped, Seed: seed})
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	if err := store.SaveTest(&storage.TestRecord{ID: "live-run", Name: "live-run", ProjectID: storage.DefaultProjectID, Status: "RUNNING", StartTime: now, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	held, lease, err := store.TryAcquireSchedulerLeaseTerm("live-execution", "sealer", now, time.Minute)
	if err != nil || !held {
		t.Fatalf("lease %v %v", held, err)
	}
	term := storage.LiveTableExecutionTerm{LeaseName: lease.Name, OwnerID: lease.OwnerID, Generation: lease.Generation}
	run := storage.LiveTableRecord{ID: "run-live-table", TestID: "live-run", ProjectID: storage.DefaultProjectID, RunIncarnation: "incarnation", Alias: "jobs", Profile: "native", Durability: "durable", SeedDigest: "seed", SeedMetadata: liveMetadata("run-live-table", json.RawMessage(`"`+strings.Repeat("S", liveTableSeedBytes)+`"`))}
	if _, err := store.InitializeLiveTable(ctx, run, []byte(`{"rows":["first"],"receipts":[]}`), term); err != nil {
		t.Fatalf("store a run live table: %v", err)
	}
	project := storage.ProjectLiveTableCreate{
		Definition: storage.ProjectLiveTableDefinition{ID: "project-table", ProjectID: storage.DefaultProjectID, Name: "Orders", CurrentInstanceID: "project-instance", RetentionDays: 7, Config: storage.ProjectLiveTableConfig{Profile: "native_queue", Columns: []string{"id"}, MaxReceipts: 100}},
		Instance:   storage.ProjectLiveTableInstance{ID: "project-instance", TableID: "project-table", ProjectID: storage.DefaultProjectID, SeedDigest: "seed", SeedMetadata: liveMetadata("project-instance", nil)},
		Checkpoint: []byte(`{"encrypted":"checkpoint"}`),
	}
	if _, err := store.CreateProjectLiveTable(ctx, project, term); err != nil {
		t.Fatalf("store a project live table: %v", err)
	}
	if err := store.ReleaseSchedulerLease(lease.Name, lease.OwnerID); err != nil {
		t.Fatal(err)
	}
	return 8
}

// checkStoredSealedDataJudgesTheFirstCanary: each sampled store's envelope
// opens with the key that sealed it (the probe binds it as its store does),
// and every one refuses another key.
func checkStoredSealedDataJudgesTheFirstCanary(t *testing.T, store *storage.SQLiteStore) {
	ctx := context.Background()
	installed, other := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "other")
	stored := sealEveryStoredSource(t, store, installed)

	server := &Server{store: store}
	envelopes, err := server.storedSealedKeyEnvelopes(ctx, storedSealedSamplesPerSource)
	if err != nil || len(envelopes) != stored {
		t.Fatalf("envelopes = %d, %v; want one per store (%d)", len(envelopes), err, stored)
	}
	sources := map[storage.SealedKeySource]bool{}
	for _, envelope := range envelopes {
		sources[envelope.source] = true
		plaintext, err := installed.UnwrapKey(ctx, envelope.wrapped, envelope.aad)
		if err != nil {
			t.Fatalf("the %s envelope does not open with the key that sealed it: %v", envelope.source, err)
		}
		clear(plaintext)
		if _, err := other.UnwrapKey(ctx, envelope.wrapped, envelope.aad); !errors.Is(err, keywrap.ErrUnwrapAuthentication) {
			t.Fatalf("the %s envelope with another key = %v, want an authentication failure", envelope.source, err)
		}
	}
	if len(sources) != stored {
		t.Fatalf("sources = %v", sources)
	}

	found, err := probingServer(t, store, other).installationSealedDataProbe(ctx, other)
	if err != nil || found.opened != 0 || found.storedRefused != stored {
		t.Fatalf("probe with another key = %+v, %v; want every stored envelope refused", found, err)
	}
	found, err = probingServer(t, store, installed).installationSealedDataProbe(ctx, installed)
	if err != nil || found.opened != stored || found.storedRefused != 0 {
		t.Fatalf("probe with the sealing key = %+v, %v; want every stored envelope opened", found, err)
	}
	wrong := probingServer(t, store, other)
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, other, false, wrong.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyUnverified) || canaryRecorded(store) {
		t.Fatalf("first check with another key = %v, recorded %v; want an unverified-sealed-data mismatch", err, canaryRecorded(store))
	}
	right := probingServer(t, store, installed)
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, installed, false, right.installationSealedDataProbe); err != nil || !canaryRecorded(store) {
		t.Fatalf("first check with the sealing key = %v, recorded %v", err, canaryRecorded(store))
	}
}

func TestStoredSealedDataJudgesTheFirstCanary(t *testing.T) {
	checkStoredSealedDataJudgesTheFirstCanary(t, testCanaryStore(t))
}

// The audit's scenario: an installation upgrades with only fail-policy run
// history and a project secret sealed under its key A. A replica configured
// with key B checks first: it is refused and records nothing; the replica
// with key A records the canary, and B is then a plain mismatch.
func TestFirstCanaryIsNotRecordedOverAStoredSecretTheKeyCannotOpen(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	keyA, keyB := testWrappingKey(t, 1, "key-a"), testWrappingKey(t, 2, "key-b")
	saveFailPolicyRun(t, store, "fail-policy-run")
	sealStoredProjectSecret(t, store, keyA)

	first := probingServer(t, store, keyB)
	err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyB, false, first.installationSealedDataProbe)
	if !errors.Is(err, errInstallationWrappingKeyMismatch) || !errors.Is(err, errInstallationWrappingKeyUnverified) {
		t.Fatalf("key B first = %v, want an unverified-sealed-data mismatch", err)
	}
	if canaryRecorded(store) {
		t.Fatal("key B's canary was recorded over a secret it cannot open")
	}
	second := probingServer(t, store, keyA)
	if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyA, false, second.installationSealedDataProbe); err != nil || !canaryRecorded(store) {
		t.Fatalf("key A = %v, recorded %v", err, canaryRecorded(store))
	}
	err = verifyInstallationWrappingKeyWithProbe(ctx, store, keyB, false, first.installationSealedDataProbe)
	if !errors.Is(err, errInstallationWrappingKeyMismatch) || errors.Is(err, errInstallationWrappingKeyUnverified) {
		t.Fatalf("key B after the canary = %v, want a plain mismatch", err)
	}

	t.Run("a refused stored secret only warns when other sealed data opens", func(t *testing.T) {
		logs := captureLogs(t)
		store := testCanaryStore(t)
		sealStoredProjectSecret(t, store, keyA)
		sealContinueRuns(t, store, keyB, map[string]string{"active-run": "RUNNING"})
		server := probingServer(t, store, keyB)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyB, false, server.installationSealedDataProbe); err != nil {
			t.Fatalf("a stored secret refused a key an active run's token opens: %v", err)
		}
		if !canaryRecorded(store) || !strings.Contains(logs.String(), "stored_sealed_items=1") {
			t.Fatalf("recorded=%v, log:\n%s", canaryRecorded(store), logs.String())
		}
	})
}

// The probe tries at most storedSealedSamplesPerSource of a store's newest
// envelopes.
func TestStoredSealedDataProbeIsBoundedPerStore(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	key := testWrappingKey(t, 1, "installed")
	secrets := &secretstore.DatabaseStore{Records: store, Wrapper: key}
	for _, name := range []string{"first", "second", "third", "fourth"} {
		if _, err := secrets.Create(ctx, storage.DefaultProjectID, name, "value", "tester"); err != nil {
			t.Fatal(err)
		}
	}
	samples, err := store.SampleSealedKeys(ctx, storedSealedSamplesPerSource)
	if err != nil || len(samples) != storedSealedSamplesPerSource {
		t.Fatalf("samples = %+v, %v", samples, err)
	}
	for _, sample := range samples {
		if sample.Source != storage.SealedKeyProjectSecret || strings.Contains(sample.Wrapped, "value") {
			t.Fatalf("sample = %+v", sample)
		}
	}
	if samples, err := store.SampleSealedKeys(ctx, 0); err != nil || len(samples) != 0 {
		t.Fatalf("zero per source = %+v, %v", samples, err)
	}
}

// keylessServer is an HA controller with no wrapping key.
func keylessServer(t *testing.T, store *storage.SQLiteStore, id string) (*Server, *executionLeadership) {
	t.Helper()
	runner := NewTestRunner(10, NewHub(), store)
	leadership := newExecutionLeadership(store, id)
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.recheck = 20 * time.Millisecond
	server.wrappingKey.grace = 50 * time.Millisecond
	t.Cleanup(func() {
		server.backgroundWG.Wait()
		runner.beginShutdown()
	})
	return server, leadership
}

// awaitInBackground runs awaitInstallationWrappingKey until the returned stop
// ends it, and reports its result.
func awaitInBackground(t *testing.T, server *Server) (<-chan bool, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan bool, 1)
	go func() { result <- server.awaitInstallationWrappingKey(ctx) }()
	var once sync.Once
	stop := func() { once.Do(cancel) }
	t.Cleanup(stop)
	return result, stop
}

// A controller with no wrapping key does not contend in an installation that
// has key canaries, or, with none, sealed data; readiness says why.
func TestControllerWithoutWrappingKeyRefusesLeadershipWhereAKeyIsUsed(t *testing.T) {
	for _, fixture := range []struct {
		name string
		seal func(t *testing.T, store *storage.SQLiteStore)
	}{
		{"key canaries", func(t *testing.T, store *storage.SQLiteStore) {
			if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 1, "installed"), false); err != nil {
				t.Fatal(err)
			}
		}},
		{"a sealed project secret and no canary", func(t *testing.T, store *storage.SQLiteStore) {
			sealStoredProjectSecret(t, store, testWrappingKey(t, 1, "installed"))
		}},
		{"a continue-policy run's sealed token and no canary", func(t *testing.T, store *storage.SQLiteStore) {
			sealContinueRuns(t, store, testWrappingKey(t, 1, "installed"), map[string]string{"active-run": "RUNNING"})
		}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			logs := captureLogs(t)
			store := testCanaryStore(t)
			fixture.seal(t, store)
			canariesBefore, _ := store.GetSetting(installationWrappingKeyCanariesSetting)
			server, leadership := keylessServer(t, store, "keyless")
			result, stop := awaitInBackground(t, server)
			waitFor(t, "the missing key to be recorded", func() bool {
				return errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMissing)
			})
			if !errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMismatch) {
				t.Fatalf("mismatch = %v", server.wrappingKey.mismatchError())
			}
			check := server.metadataStoreReadiness(context.Background())
			if check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_missing" {
				t.Fatalf("readiness = %+v, want not ready for the missing key", check)
			}
			leadership.tick()
			if leadership.IsLeader() {
				t.Fatal("a controller with no wrapping key took execution leadership")
			}
			if after, _ := store.GetSetting(installationWrappingKeyCanariesSetting); after != canariesBefore {
				t.Fatal("a controller with no wrapping key changed the canaries")
			}
			if !strings.Contains(logs.String(), "APEXLOAD_WRAPPING_MASTER_KEY") {
				t.Fatalf("the refusal does not name the variables to set:\n%s", logs.String())
			}
			stop()
			if <-result {
				t.Fatal("the wait reported success after its context ended")
			}
		})
	}
}

// A controller with no wrapping key in an installation that never used one
// contends as before; once a keyed controller records a canary, it stops
// contending and a leading one steps down. A rebind made without a key lets
// it contend again, and the next keyed check records a canary over it.
func TestControllerWithoutWrappingKeyOnAFreshInstallation(t *testing.T) {
	store := testCanaryStore(t)
	saveFailPolicyRun(t, store, "fail-policy-run")
	server, leadership := keylessServer(t, store, "keyless")
	result, stop := awaitInBackground(t, server)
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("the wait failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a controller with no wrapping key on a fresh installation did not contend")
	}
	if server.wrappingKey.mismatchError() != nil || canaryRecorded(store) {
		t.Fatalf("mismatch %v, recorded %v", server.wrappingKey.mismatchError(), canaryRecorded(store))
	}
	if check := server.metadataStoreReadiness(context.Background()); check.Status != readinessStatusReady {
		t.Fatalf("readiness = %+v, want ready", check)
	}
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("a controller with no wrapping key on a fresh installation did not lead")
	}

	// A keyed controller's first check records a canary.
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the keyless controller to stop contending", func() bool {
		return errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMissing) && !leadership.IsLeader()
	})
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("the keyless controller contended again")
	}
	stop()
	server.backgroundWG.Wait()

	// The operator chose to run without a key: a rebind without one.
	t.Setenv(wrappingKeyRebindEnvVar, "1")
	rebound, _ := keylessServer(t, store, "keyless-rebind")
	result, stop = awaitInBackground(t, rebound)
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("the wait failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a rebind without a key did not let the controller contend")
	}
	raw, _ := store.GetSetting(installationWrappingKeyCanariesSetting)
	if raw != keylessInstallationCanaries || rebound.wrappingKey.mismatchError() != nil {
		t.Fatalf("canaries %q, mismatch %v; want the keyless marker", raw, rebound.wrappingKey.mismatchError())
	}
	stop()
	rebound.backgroundWG.Wait()
	// A keyed controller's check replaces the marker with its canary.
	keyed := probingServer(t, store, testWrappingKey(t, 1, "installed"))
	if err := verifyInstallationWrappingKeyWithProbe(context.Background(), store, testWrappingKey(t, 1, "installed"), false, keyed.installationSealedDataProbe); err != nil {
		t.Fatal(err)
	}
	if _, set, err := loadInstallationKeyCanaries(store); err != nil || set.Keyless || len(set.Canaries) != 1 {
		t.Fatalf("canaries after a keyed check = %+v, %v", set, err)
	}
}

// Without HA leadership (a single-active controller) nothing is checked: a
// controller with no wrapping key runs as before, whatever the store holds.
func TestControllerWithoutWrappingKeyAndWithoutHAIsUnaffected(t *testing.T) {
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store)
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.RunExecutionLeadership(context.Background())
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunExecutionLeadership without HA did not return")
	}
	if server.wrappingKey.mismatchError() != nil {
		t.Fatalf("mismatch = %v", server.wrappingKey.mismatchError())
	}
	if check := server.metadataStoreReadiness(context.Background()); check.Status != readinessStatusReady {
		t.Fatalf("readiness = %+v, want ready", check)
	}
}

// hangingSealedKeySampler is a store whose sealed-key sampling does not
// answer until its context ends.
type hangingSealedKeySampler struct {
	*storage.SQLiteStore
}

func (h *hangingSealedKeySampler) SampleSealedKeys(ctx context.Context, _ int) ([]storage.SealedKeySample, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A keyless controller's check of whether the installation requires a key
// ends after its timeout when a read hangs: it is a failure, so the
// controller reaches the transient grace and contends unverified instead of
// waiting for the read forever.
func TestKeylessRequirementCheckIsBounded(t *testing.T) {
	base := testCanaryStore(t)
	store := sqliteOverlay(&hangingSealedKeySampler{SQLiteStore: base})
	server, _ := keylessServer(t, base, "keyless-hung")
	server.store = store
	server.wrappingKey.requirement = 50 * time.Millisecond

	started := time.Now()
	reason, err := server.installationRequiresWrappingKey(context.Background(), base, false)
	if !errors.Is(err, context.DeadlineExceeded) || reason != "" {
		t.Fatalf("check = %q, %v; want the timeout", reason, err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the check took %v", elapsed)
	}
	// The canaries alone are not sampled, so they answer at once.
	if reason, err := server.installationRequiresWrappingKey(context.Background(), base, true); err != nil || reason != "" {
		t.Fatalf("canaries-only check = %q, %v", reason, err)
	}

	result, stop := awaitInBackground(t, server)
	defer stop()
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("the wait failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a hung requirement check kept the controller from reaching the transient grace")
	}
	if server.wrappingKey.mismatchError() != nil {
		t.Fatalf("mismatch = %v", server.wrappingKey.mismatchError())
	}
}
