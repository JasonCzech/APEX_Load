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
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	envelopes, _, err := server.storedSealedKeyEnvelopes(ctx, storedSealedSamplesPerSource)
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
	sampled, err := store.SampleSealedKeys(ctx, storage.SealedKeySampleRequest{PerSource: storedSealedSamplesPerSource})
	if err != nil || len(sampled.Samples) != storedSealedSamplesPerSource {
		t.Fatalf("samples = %+v, %v", sampled, err)
	}
	for _, sample := range sampled.Samples {
		if sample.Source != storage.SealedKeyProjectSecret || strings.Contains(sample.Wrapped, "value") {
			t.Fatalf("sample = %+v", sample)
		}
	}
	if sampled, err := store.SampleSealedKeys(ctx, storage.SealedKeySampleRequest{}); err != nil || len(sampled.Samples) != 0 {
		t.Fatalf("zero per source = %+v, %v", sampled, err)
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

// slowSealedKeySampler is a store whose sealed-key sampling answers only
// after delay (or when its context ends, whichever is first) while slow is
// set, and records the requests it is given.
type slowSealedKeySampler struct {
	*storage.SQLiteStore
	delay    time.Duration
	slow     atomic.Bool
	mu       sync.Mutex
	requests []storage.SealedKeySampleRequest
}

func (h *slowSealedKeySampler) SampleSealedKeys(ctx context.Context, request storage.SealedKeySampleRequest) (storage.SealedKeySampleSet, error) {
	h.mu.Lock()
	h.requests = append(h.requests, request)
	h.mu.Unlock()
	if h.slow.Load() {
		timer := time.NewTimer(h.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return storage.SealedKeySampleSet{}, ctx.Err()
		case <-timer.C:
		}
	}
	return h.SQLiteStore.SampleSealedKeys(ctx, request)
}

// The keyless requirement check is bounded by every store query's own bound
// (it never times out a database that answers each query in time), and the
// keyed probe's bound covers the store sample too.
func TestKeylessRequirementBoundCoversTheStoreQueries(t *testing.T) {
	if wrappingKeyRequirementTimeout <= storage.SealedKeySampleTimeout {
		t.Fatalf("requirement bound %v, want more than the store sample's %v", wrappingKeyRequirementTimeout, storage.SealedKeySampleTimeout)
	}
	if sealedDataProbeTimeout <= storage.SealedKeySampleTimeout {
		t.Fatalf("probe bound %v, want more than the store sample's %v", sealedDataProbeTimeout, storage.SealedKeySampleTimeout)
	}
	var server Server
	if got := server.wrappingKey.requirementTimeout(); got != wrappingKeyRequirementTimeout {
		t.Fatalf("default requirement bound = %v", got)
	}
}

// A keyless controller's check of whether the installation requires a key
// samples the stores for one sealed item only, stopping at the first store
// that holds one; a database that answers slowly but within the bound
// completes it.
func TestKeylessRequirementCheckStopsAtTheFirstSealedItem(t *testing.T) {
	base := testCanaryStore(t)
	sealStoredProjectSecret(t, base, testWrappingKey(t, 1, "installed"))
	sampler := &slowSealedKeySampler{SQLiteStore: base, delay: 200 * time.Millisecond}
	sampler.slow.Store(true)
	server, _ := keylessServer(t, base, "keyless-slow")
	server.store = sqliteOverlay(sampler)
	reason, _, err := server.installationRequiresWrappingKey(context.Background(), base, false)
	if err != nil || !strings.Contains(reason, "project secret") {
		t.Fatalf("check = %q, %v; want the sealed project secret", reason, err)
	}
	if len(sampler.requests) != 1 || !sampler.requests[0].First || sampler.requests[0].PerSource != 1 {
		t.Fatalf("requests = %+v, want one for the first sealed item", sampler.requests)
	}
}

// A keyless controller whose check of whether the installation requires a key
// keeps failing (a database slower than the check's bound) does not contend:
// it fails closed, reports why, and contends once a check completes.
func TestKeylessRequirementCheckFailsClosed(t *testing.T) {
	logs := captureLogs(t)
	base := testCanaryStore(t)
	saveFailPolicyRun(t, base, "fail-policy-run")
	sampler := &slowSealedKeySampler{SQLiteStore: base, delay: time.Minute}
	sampler.slow.Store(true)
	server, leadership := keylessServer(t, base, "keyless-slow")
	server.store = sqliteOverlay(sampler)
	server.wrappingKey.requirement = 50 * time.Millisecond

	started := time.Now()
	reason, _, err := server.installationRequiresWrappingKey(context.Background(), base, false)
	if !errors.Is(err, context.DeadlineExceeded) || reason != "" {
		t.Fatalf("check = %q, %v; want the timeout", reason, err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the check took %v", elapsed)
	}
	// The canaries alone are not sampled, so they answer at once.
	if reason, _, err := server.installationRequiresWrappingKey(context.Background(), base, true); err != nil || reason != "" {
		t.Fatalf("canaries-only check = %q, %v", reason, err)
	}

	result, stop := awaitInBackground(t, server)
	defer stop()
	waitFor(t, "the unknown requirement to be reported", func() bool {
		return errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyRequirementUnknown)
	})
	select {
	case <-result:
		t.Fatal("a controller with no wrapping key contended without completing a check")
	case <-time.After(300 * time.Millisecond):
	}
	if check := server.metadataStoreReadiness(context.Background()); check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_requirement_unknown" {
		t.Fatalf("readiness = %+v, want not ready for the unknown requirement", check)
	}
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("a controller with no wrapping key led without completing a check")
	}
	if !strings.Contains(logs.String(), "could not check whether this installation uses one") {
		t.Fatalf("the refusal is not logged:\n%s", logs.String())
	}

	// The database answers again: the check completes, and the installation
	// holds nothing sealed.
	sampler.slow.Store(false)
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("the wait failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the controller did not contend once a check completed")
	}
	if server.wrappingKey.mismatchError() != nil {
		t.Fatalf("mismatch = %v", server.wrappingKey.mismatchError())
	}
	if check := server.metadataStoreReadiness(context.Background()); check.Status != readinessStatusReady {
		t.Fatalf("readiness = %+v, want ready", check)
	}
}

// sealProjectSecrets stores one encrypted secret per name in project, sealed
// under key, in order (each written after the one before).
func sealProjectSecrets(t *testing.T, store *storage.SQLiteStore, key keywrap.KeyWrapper, project string, names ...string) {
	t.Helper()
	now := time.Now().UTC()
	if project != storage.DefaultProjectID {
		if err := store.SaveProject(&storage.Project{ID: project, Name: project, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	secrets := &secretstore.DatabaseStore{Records: store, Wrapper: key}
	for _, name := range names {
		if _, err := secrets.Create(context.Background(), project, name, "value", "tester"); err != nil {
			t.Fatalf("seal %s/%s: %v", project, name, err)
		}
	}
}

func numberedNames(prefix string, n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("%s-%03d", prefix, i)
	}
	return names
}

// checkRotatedInstallationAcceptsItsCurrentKey: an installation without a
// canary yet rotated its wrapping key from A to B and dropped A. Secrets
// sealed before the rotation, under A, come first by primary key (and at both
// ends in the second case); newer ones are sealed under B. A controller
// configured with B must not be refused for good by a sample of only the
// pre-rotation rows; one configured with a wrong key C is refused at every
// check and never records a canary.
func checkRotatedInstallationAcceptsItsCurrentKey(t *testing.T, newStore func(t *testing.T) *storage.SQLiteStore) {
	ctx := context.Background()
	keyA, keyB, keyC := testWrappingKey(t, 1, "key-a"), testWrappingKey(t, 2, "key-b"), testWrappingKey(t, 3, "key-c")
	t.Run("newer rows last by primary key", func(t *testing.T) {
		store := newStore(t)
		saveFailPolicyRun(t, store, "fail-policy-run")
		// More pre-rotation rows than a sampling window, first by key.
		sealProjectSecrets(t, store, keyA, storage.DefaultProjectID, numberedNames("a", 300)...)
		sealProjectSecrets(t, store, keyB, storage.DefaultProjectID, numberedNames("b", 3)...)
		wrong := probingServer(t, store, keyC)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyC, false, wrong.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyUnverified) || canaryRecorded(store) {
			t.Fatalf("wrong key = %v, recorded %v; want an unverified-sealed-data mismatch", err, canaryRecorded(store))
		}
		right := probingServer(t, store, keyB)
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyB, false, right.installationSealedDataProbe); err != nil || !canaryRecorded(store) {
			t.Fatalf("the current key = %v, recorded %v; want it accepted at the first check", err, canaryRecorded(store))
		}
	})
	t.Run("newer rows between pre-rotation rows", func(t *testing.T) {
		store := newStore(t)
		saveFailPolicyRun(t, store, "fail-policy-run")
		sealProjectSecrets(t, store, keyA, "project-a", numberedNames("a", 300)...)
		sealProjectSecrets(t, store, keyA, "project-z", numberedNames("z", 70)...)
		sealProjectSecrets(t, store, keyB, "project-m", numberedNames("m", 3)...)
		wrong := probingServer(t, store, keyC)
		// Windows of 256 rows: the first holds only pre-rotation rows.
		wrong.wrappingKey.walkWindow = 256
		for check := range 4 {
			if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyC, false, wrong.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyUnverified) || canaryRecorded(store) {
				t.Fatalf("wrong key at check %d = %v, recorded %v; want an unverified-sealed-data mismatch", check, err, canaryRecorded(store))
			}
		}
		// The first check sees only pre-rotation rows; a recheck walks on to
		// the newer ones.
		right := probingServer(t, store, keyB)
		right.wrappingKey.walkWindow = 256
		right.wrappingKey.recheck = 20 * time.Millisecond
		right.leadership = newExecutionLeadership(store, "keyed")
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyB, false, right.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyUnverified) {
			t.Fatalf("the current key's first check = %v; want only pre-rotation rows sampled", err)
		}
		result, stop := awaitInBackground(t, right)
		select {
		case ok := <-result:
			if !ok {
				t.Fatal("the wait failed")
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the current key was never accepted (mismatch %v)", right.wrappingKey.mismatchError())
		}
		stop()
		right.backgroundWG.Wait()
		if !canaryRecorded(store) || right.wrappingKey.mismatchError() != nil {
			t.Fatalf("recorded %v, mismatch %v", canaryRecorded(store), right.wrappingKey.mismatchError())
		}
	})
}

func TestRotatedInstallationAcceptsItsCurrentKey(t *testing.T) {
	checkRotatedInstallationAcceptsItsCurrentKey(t, testCanaryStore)
}

// Review round 3: the walking sample changes on every recheck, so a later
// check may find no sealed item at all. Evidence a controller found once stays
// evidence: a key that opened nothing must not record the first canary on a
// recheck that happened to sample none. Review round 5: only a walk of every
// store that finds no evidence forgets it, as when the unreadable items were
// removed.
func TestEvidenceFoundOnceKeepsAWrongKeyRefusedOnAnEmptyRecheck(t *testing.T) {
	ctx := context.Background()
	keyA, keyC := testWrappingKey(t, 1, "key-a"), testWrappingKey(t, 3, "key-c")
	store := testCanaryStore(t)
	saveFailPolicyRun(t, store, "fail-policy-run")
	// 600 cluster connections, one sealed under A in the first window of 256;
	// the second window holds no sealed item, the third ends the walk.
	storeClusterConnections(t, store, 600, keyA, 10)
	wrong := probingServer(t, store, keyC)
	wrong.wrappingKey.walkWindow = 256
	for check := range 5 {
		if err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyC, false, wrong.installationSealedDataProbe); !errors.Is(err, errInstallationWrappingKeyUnverified) || canaryRecorded(store) {
			t.Fatalf("check %d = %v, recorded %v; want the wrong key refused at every check, sealed item sampled or not", check, err, canaryRecorded(store))
		}
	}
	// The operator removes the unreadable item: the evidence is forgotten
	// only once a whole walk finds none, and the key then defines the
	// installation like any key of an installation with nothing sealed.
	if deleted, err := store.DeleteClusterConnectionIfUnreferenced("c-010"); err != nil || !deleted {
		t.Fatalf("delete the sealed connection = %v, %v", deleted, err)
	}
	recordedAt := -1
	for check := range 8 {
		err := verifyInstallationWrappingKeyWithProbe(ctx, store, keyC, false, wrong.installationSealedDataProbe)
		if err == nil {
			recordedAt = check
			break
		}
		if !errors.Is(err, errInstallationWrappingKeyUnverified) {
			t.Fatalf("check %d after the removal = %v, want still refused until a walk finds no evidence", check, err)
		}
	}
	// The walk in progress at the removal (it had found the item) ends at the
	// first check, then a whole walk of three windows finds nothing.
	if recordedAt != 3 || !canaryRecorded(store) {
		t.Fatalf("recorded at check %d (%v); want once a whole walk found no evidence", recordedAt, canaryRecorded(store))
	}
	// A controller that never saw evidence judges its own sample.
	fresh := probingServer(t, testCanaryStore(t), keyC)
	if found, err := fresh.installationSealedDataProbe(ctx, keyC); err != nil || found.evidenceSeen || found.sealedEvidence() != 0 {
		t.Fatalf("fresh probe = %+v, %v; want no evidence", found, err)
	}
}

// storeClusterConnections stores n cluster connections, c-000 onward in
// primary-key order: in-cluster ones, which hold no credential, except the
// ones at sealed, whose static token is sealed under key.
func storeClusterConnections(t *testing.T, store *storage.SQLiteStore, n int, key keywrap.KeyWrapper, sealed ...int) {
	t.Helper()
	for i := range n {
		id := fmt.Sprintf("c-%03d", i)
		conn := &storage.ClusterConnection{ID: id, Name: id, Kind: storage.ClusterKindInCluster, Namespace: "apex", TLSMode: storage.ClusterTLSSystemRoots, AuthMode: storage.ClusterAuthInCluster}
		for _, at := range sealed {
			if at != i {
				continue
			}
			conn.Kind, conn.AuthMode, conn.APIServerURL = storage.ClusterKindGeneric, storage.ClusterAuthStaticToken, "https://k8s.example.com:6443"
			var err error
			if conn.StaticTokenCiphertext, conn.StaticTokenWrappedKey, err = sealClusterCredential(context.Background(), key, id, clusterCredentialStaticToken, "cluster-token"); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.CreateClusterConnection(conn); err != nil {
			t.Fatalf("store %s: %v", id, err)
		}
	}
}

// checkKeylessRequirementCheckWalksEveryStore (review round 4): a controller
// with no wrapping key walks every store before it concludes that the
// installation requires no key. 400 cluster connections exceed a first
// sample's windows (the first 256 and the last 64 by ID); the one sealed at
// c-300 lies in neither, so a check of the first windows alone would let the
// controller contend.
func checkKeylessRequirementCheckWalksEveryStore(t *testing.T, newStore func(t *testing.T) *storage.SQLiteStore) {
	ctx := context.Background()
	key := testWrappingKey(t, 1, "installed")
	t.Run("sealed data beyond the first windows", func(t *testing.T) {
		store := newStore(t)
		saveFailPolicyRun(t, store, "fail-policy-run")
		storeClusterConnections(t, store, 400, key, 300)
		probe, _ := keylessServer(t, store, "keyless-probe")
		probe.wrappingKey.walkWindow = 256
		reason, walking, err := probe.installationRequiresWrappingKey(ctx, store, false)
		if err != nil || reason != "" || !walking {
			t.Fatalf("first step = %q, walking %v, %v; want the walk to go on", reason, walking, err)
		}
		reason, walking, err = probe.installationRequiresWrappingKey(ctx, store, false)
		if err != nil || walking || !strings.Contains(reason, "cluster connection") {
			t.Fatalf("second step = %q, walking %v, %v; want the sealed cluster connection", reason, walking, err)
		}
		// A requirement found starts the walk over.
		if reason, walking, err := probe.installationRequiresWrappingKey(ctx, store, false); err != nil || reason != "" || !walking {
			t.Fatalf("step after the requirement = %q, walking %v, %v; want the walk started over", reason, walking, err)
		}

		server, leadership := keylessServer(t, store, "keyless")
		server.wrappingKey.walkWindow = 256
		result, stop := awaitInBackground(t, server)
		defer stop()
		waitFor(t, "the missing key to be recorded", func() bool {
			return errors.Is(server.wrappingKey.mismatchError(), errInstallationWrappingKeyMissing)
		})
		select {
		case <-result:
			t.Fatal("a controller with no wrapping key contended over sealed data its first windows missed")
		case <-time.After(200 * time.Millisecond):
		}
		leadership.tick()
		if leadership.IsLeader() {
			t.Fatal("a controller with no wrapping key took execution leadership")
		}
	})
	t.Run("nothing sealed", func(t *testing.T) {
		store := newStore(t)
		saveFailPolicyRun(t, store, "fail-policy-run")
		storeClusterConnections(t, store, 400, key)
		probe, _ := keylessServer(t, store, "keyless-probe")
		probe.wrappingKey.walkWindow = 256
		if reason, walking, err := probe.installationRequiresWrappingKey(ctx, store, false); err != nil || reason != "" || !walking {
			t.Fatalf("first step = %q, walking %v, %v; want the walk to go on", reason, walking, err)
		}
		if reason, walking, err := probe.installationRequiresWrappingKey(ctx, store, false); err != nil || reason != "" || walking {
			t.Fatalf("second step = %q, walking %v, %v; want no requirement once every store was walked", reason, walking, err)
		}
		server, _ := keylessServer(t, store, "keyless")
		server.wrappingKey.walkWindow = 256
		result, stop := awaitInBackground(t, server)
		defer stop()
		select {
		case ok := <-result:
			if !ok {
				t.Fatal("the wait failed")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a controller with no wrapping key did not contend once its walk found nothing sealed")
		}
		if server.wrappingKey.mismatchError() != nil {
			t.Fatalf("mismatch = %v", server.wrappingKey.mismatchError())
		}
	})
}

func TestKeylessRequirementCheckWalksEveryStore(t *testing.T) {
	checkKeylessRequirementCheckWalksEveryStore(t, testCanaryStore)
}

// Review round 4: the probe's walking windows move on only once the probe
// completed. A probe that fails after sampling (a key service outage while
// opening the sample) samples the same windows at its next attempt instead of
// skipping them until the walk comes round again.
func TestSealedDataProbeKeepsItsWindowsWhenItFails(t *testing.T) {
	ctx := context.Background()
	key := testWrappingKey(t, 1, "installed")
	store := testCanaryStore(t)
	sealStoredProjectSecret(t, store, key)
	storeClusterConnections(t, store, 300, key)
	server := &Server{store: store}
	server.wrappingKey.walkWindow = 256
	cursors := func() storage.SealedKeySampleCursors {
		server.wrappingKey.mu.Lock()
		defer server.wrappingKey.mu.Unlock()
		return server.wrappingKey.sampleCursors
	}
	if _, err := server.installationSealedDataProbe(ctx, outageWrapper{}); err == nil {
		t.Fatal("a probe whose key service cannot be reached succeeded")
	}
	if got := cursors(); got != nil {
		t.Fatalf("cursors after a failed probe = %v, want the walk not started", got)
	}
	if found, err := server.installationSealedDataProbe(ctx, key); err != nil || found.opened != 1 {
		t.Fatalf("probe = %+v, %v", found, err)
	}
	after := cursors()
	if want := []string{"c-255"}; !slices.Equal(after[storage.SealedKeyClusterConnection], want) {
		t.Fatalf("cursors after a completed probe = %v, want cluster connections at %v", after, want)
	}
	if _, err := server.installationSealedDataProbe(ctx, outageWrapper{}); err == nil {
		t.Fatal("a probe whose key service cannot be reached succeeded")
	}
	if got := cursors(); !reflect.DeepEqual(got, after) {
		t.Fatalf("cursors after a failed probe = %v, want them kept at %v", got, after)
	}
	if _, err := server.installationSealedDataProbe(ctx, key); err != nil {
		t.Fatal(err)
	}
	if got := cursors(); got[storage.SealedKeyClusterConnection] != nil {
		t.Fatalf("cursors after the walk's end = %v, want cluster connections started over", got)
	}
}
