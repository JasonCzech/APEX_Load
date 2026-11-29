package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// storeFault fails a store call with err once skip earlier calls have passed,
// for as long as it is set.
type storeFault struct {
	err  atomic.Pointer[error]
	skip atomic.Int32
}

func (f *storeFault) set(err error, skip int32) {
	f.skip.Store(skip)
	f.err.Store(&err)
}

func (f *storeFault) clear() { f.err.Store(nil) }

func (f *storeFault) fire() error {
	err := f.err.Load()
	if err == nil || f.skip.Add(-1) >= 0 {
		return nil
	}
	return *err
}

// preparationStoreFaults are the preparation handler's own store calls a
// test can fail.
type preparationStoreFaults struct {
	keyUsed, create, listSources, discard, getPreparation, renew, fleetPool, latest, transition storeFault
}

func (s *startWriteFaultStore) PreparationIdempotencyKeyUsed(testID, key string) (bool, error) {
	if err := s.faults.keyUsed.fire(); err != nil {
		return false, err
	}
	return s.SQLiteStore.PreparationIdempotencyKeyUsed(testID, key)
}

func (s *startWriteFaultStore) CreatePreparation(p storage.Preparation) (*storage.Preparation, error) {
	s.hooks.create.run()
	if err := s.faults.create.fire(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.CreatePreparation(p)
}

func (s *startWriteFaultStore) ListMonitorSources(project string) ([]storage.MonitorSource, error) {
	s.hooks.listSources.run()
	if err := s.faults.listSources.fire(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.ListMonitorSources(project)
}

func (s *startWriteFaultStore) DiscardPreparation(id string, revision int64, owner, callerFence string) (bool, error) {
	if err := s.faults.discard.fire(); err != nil {
		return false, err
	}
	return s.SQLiteStore.DiscardPreparation(id, revision, owner, callerFence)
}

func (s *startWriteFaultStore) GetPreparation(id string) (*storage.Preparation, error) {
	if err := s.faults.getPreparation.fire(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.GetPreparation(id)
}

func (s *startWriteFaultStore) RenewPreparation(id string, revision int64, owner string, ttl time.Duration) (*storage.Preparation, error) {
	if err := s.faults.renew.fire(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.RenewPreparation(id, revision, owner, ttl)
}

func (s *startWriteFaultStore) GetFleetPool(id string) (*storage.FleetPool, error) {
	if err := s.faults.fleetPool.fire(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.GetFleetPool(id)
}

func (s *startWriteFaultStore) LatestPreparation(testID string) (*storage.Preparation, error) {
	if err := s.faults.latest.fire(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.LatestPreparation(testID)
}

func (s *startWriteFaultStore) TransitionPreparation(id, from, to string, revision int64, owner string, allocation json.RawMessage) (*storage.Preparation, error) {
	if err := s.faults.transition.fire(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.TransitionPreparation(id, from, to, revision, owner, allocation)
}

// storeOutage is a storage failure whose text must not reach the client.
var storeOutage = errors.New("database is locked (store outage detail)")

func assertRetryableAnswer(t *testing.T, reply *httptest.ResponseRecorder, testID, code string) {
	t.Helper()
	var payload map[string]any
	_ = json.Unmarshal(reply.Body.Bytes(), &payload)
	if reply.Code != http.StatusServiceUnavailable || reply.Header().Get("Retry-After") != "1" || payload["code"] != code || payload["test_id"] != testID || payload["ref"] == nil || payload["ref"] == "" {
		t.Fatalf("answer = %d (Retry-After %q) %s, want 503 %s with Retry-After 1 and a ref", reply.Code, reply.Header().Get("Retry-After"), reply.Body.String(), code)
	}
	if strings.Contains(reply.Body.String(), "store outage detail") {
		t.Fatalf("answer exposes the storage error: %s", reply.Body.String())
	}
}

// Review round 14: a storage failure in Prepare's own store calls before the
// start is a retryable 503 with nothing created or failed, not a 409; the
// same-key retry once storage answers again is accepted.
func TestPreparationStoreFailureBeforeTheStartIsRetryable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault func(*preparationStoreFaults) *storeFault
		skip  int32
	}{
		{name: "idempotency key lookup", fault: func(f *preparationStoreFaults) *storeFault { return &f.keyUsed }},
		{name: "create", fault: func(f *preparationStoreFaults) *storeFault { return &f.create }},
		{name: "execution revision", fault: func(f *preparationStoreFaults) *storeFault { return &f.listSources }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, store, testID := newPreparationStartFaultServer(t)
			key := "prepare-store-" + strings.ReplaceAll(tc.name, " ", "-")
			fault := tc.fault(&store.faults)
			fault.set(storeOutage, tc.skip)
			refused := postPreparation(server, testID, key)
			fault.clear()
			assertRetryableAnswer(t, refused, testID, "start_admission_temporarily_unavailable")
			if _, err := store.SQLiteStore.LatestPreparation(testID); err == nil {
				t.Fatal("a preparation was created by the refused request")
			}
			server.runner.mu.RLock()
			status, bound := server.runner.tests[testID].Status, server.runner.tests[testID].preparationID
			server.runner.mu.RUnlock()
			if status != "QUEUED" || bound != "" {
				t.Fatalf("test after the refused prepare = %s bound to %q, want QUEUED and unbound", status, bound)
			}
			retry := postPreparation(server, testID, key)
			if retry.Code != http.StatusAccepted || !strings.Contains(retry.Body.String(), `"state":"preparing"`) {
				t.Fatalf("same-key retry = %d %s, want 202 preparing", retry.Code, retry.Body.String())
			}
		})
	}
}

// The store's deterministic answers keep their codes: a second preparation
// of a test that is already preparing is refused with 409, and every
// deterministic store answer is told apart from a storage failure.
func TestPreparationStoreDeterministicAnswersKeepTheirCodes(t *testing.T) {
	server, _, testID := newPreparationStartFaultServer(t)
	if first := postPreparation(server, testID, "prepare-first"); first.Code != http.StatusAccepted {
		t.Fatalf("first preparation = %d %s", first.Code, first.Body.String())
	}
	second := postPreparation(server, testID, "prepare-second")
	if second.Code != http.StatusConflict || second.Header().Get("Retry-After") != "" || strings.Contains(second.Body.String(), "start_admission_temporarily_unavailable") {
		t.Fatalf("second preparation = %d (Retry-After %q) %s, want 409", second.Code, second.Header().Get("Retry-After"), second.Body.String())
	}
	store, err := storage.NewSQLiteStore(t.TempDir() + "/refusals.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	_, refused := store.CreatePreparation(storage.Preparation{ID: "p", TestID: "t", ProjectID: "proj-a"})
	if !errors.Is(refused, storage.ErrPreparationRefused) || refused.Error() != "invalid preparation identity or TTL" {
		t.Fatalf("invalid preparation = %v, want the refusal with its message", refused)
	}
	for _, answer := range []error{storage.ErrPreparationConflict, refused, sql.ErrNoRows, fmt.Errorf("%w: proj-a", storage.ErrOwnedProjectNotFound), storage.ErrAllProjectsNotAProjectID} {
		if preparationStoreFailureTransient(answer) {
			t.Fatalf("%v is a deterministic answer", answer)
		}
	}
	if !preparationStoreFailureTransient(storeOutage) {
		t.Fatal("a storage failure is not transient")
	}
}

// A transient read of the run's capacity pool is retryable; a pool that does
// not exist keeps its 422.
func TestPreparationCapacityPoolReadFailureIsRetryable(t *testing.T) {
	server, store, testID := newPreparationStartFaultServer(t)
	server.runner.mu.Lock()
	server.runner.tests[testID].Assignment = &GeneratorAssignmentSettings{PoolID: "pool-missing"}
	server.runner.mu.Unlock()
	body := `{"capacity":{"selection":"ephemeral","spot":"required","spot_ceiling_percent":50}}`
	post := func() *httptest.ResponseRecorder {
		reply := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+testID+"/preparation", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "prepare-pool")
		server.mux.ServeHTTP(reply, request)
		return reply
	}
	store.faults.fleetPool.set(storeOutage, 0)
	refused := post()
	store.faults.fleetPool.clear()
	assertRetryableAnswer(t, refused, testID, "start_admission_temporarily_unavailable")
	if missing := post(); missing.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown pool = %d %s, want 422", missing.Code, missing.Body.String())
	}
}

// The replay of an ended term's preparation is retryable when storage fails
// discarding it (the stale preparation is left for the retry to discard) or
// creating its fresh successor; the same-key retry gets a fresh preparation.
func TestPreparationReplayStoreFailureIsRetryable(t *testing.T) {
	for _, tc := range []struct {
		name      string
		fault     func(*preparationStoreFaults) *storeFault
		skip      int32
		staleKept bool
	}{
		{name: "discard", fault: func(f *preparationStoreFaults) *storeFault { return &f.discard }, staleKept: true},
		// The first create answers the replay with the stale preparation.
		{name: "fresh create", fault: func(f *preparationStoreFaults) *storeFault { return &f.create }, skip: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, store, testID := newPreparationStartFaultServer(t)
			leadership := newExecutionLeadership(store, "prepare-store-stale")
			leadership.tick()
			if !leadership.IsAdmitted() {
				t.Fatal("leadership was not admitted")
			}
			WithExecutionLeadership(leadership)(server.runner)
			revision, err := server.runner.preparationRevision(testID)
			if err != nil {
				t.Fatal(err)
			}
			term, err := server.runner.captureExecutionLeaseTerm()
			if err != nil || term.ownerID == "" {
				t.Fatalf("no execution term (%+v, %v)", term, err)
			}
			now := time.Now().UTC()
			stale, err := store.SQLiteStore.CreatePreparation(storage.Preparation{ID: "prepare-store-stale", TestID: testID, ProjectID: "proj-a", ExecutionRevision: revision, IdempotencyKey: "prepare-store-stale-key", OwnerFence: term.ownerID, CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute)})
			if err != nil {
				t.Fatal(err)
			}
			if !server.runner.leadership.rotateExecutionTerm(context.Background(), term.generation, term.ownerID, nil) {
				t.Fatal("term rotation did not commit")
			}
			waitForCondition(t, 5*time.Second, func() bool {
				next, err := server.runner.captureExecutionLeaseTerm()
				return err == nil && next != term
			}, "the rotated term to be admitted")
			fault := tc.fault(&store.faults)
			fault.set(storeOutage, tc.skip)
			refused := postPreparation(server, testID, "prepare-store-stale-key")
			fault.clear()
			assertRetryableAnswer(t, refused, testID, "start_admission_temporarily_unavailable")
			if p, err := store.SQLiteStore.GetPreparation(stale.ID); (err == nil && p.State == "preparing") != tc.staleKept {
				t.Fatalf("stale preparation after the refused replay = %+v (%v), want kept %v", p, err, tc.staleKept)
			}
			server.runner.mu.RLock()
			status, bound := server.runner.tests[testID].Status, server.runner.tests[testID].preparationID
			server.runner.mu.RUnlock()
			if status != "QUEUED" || bound != "" {
				t.Fatalf("test after the refused replay = %s bound to %q, want QUEUED and unbound", status, bound)
			}
			retry := postPreparation(server, testID, "prepare-store-stale-key")
			if retry.Code != http.StatusAccepted || !strings.Contains(retry.Body.String(), `"state":"preparing"`) || strings.Contains(retry.Body.String(), `"id":"`+stale.ID+`"`) {
				t.Fatalf("same-key retry = %d %s, want 202 with a fresh preparation", retry.Code, retry.Body.String())
			}
		})
	}
}

// Renewing a ready preparation: a storage failure reading or renewing it is
// retryable and leaves it ready and unchanged.
func TestPreparationRenewStoreFailureIsRetryable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault func(*preparationStoreFaults) *storeFault
		skip  int32
	}{
		// The first two reads are the retired-monitoring checks of the
		// request's and the bound preparation; the third is the renewal's own.
		{name: "retired check read", fault: func(f *preparationStoreFaults) *storeFault { return &f.getPreparation }},
		{name: "renewal read", fault: func(f *preparationStoreFaults) *storeFault { return &f.getPreparation }, skip: 2},
		{name: "renewal write", fault: func(f *preparationStoreFaults) *storeFault { return &f.renew }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, store, _ := newPreparationStartFaultServer(t)
			backend := &preparedReadyBackend{result: make(chan error, 1)}
			runID, ready := readyPreparation(t, server, backend, time.Hour, "renew-"+strings.ReplaceAll(tc.name, " ", "-"))
			body := fmt.Sprintf(`{"preparation_id":%q,"revision":%d}`, ready.ID, ready.Revision)
			fault := tc.fault(&store.faults)
			fault.set(storeOutage, tc.skip)
			reply := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+runID+"/preparation", strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			server.mux.ServeHTTP(reply, request)
			fault.clear()
			assertRetryableAnswer(t, reply, runID, "start_admission_temporarily_unavailable")
			if p, err := store.SQLiteStore.GetPreparation(ready.ID); err != nil || p.State != "ready" || p.Revision != ready.Revision {
				t.Fatalf("preparation after the refused renewal = %+v (%v), want ready at revision %d", p, err, ready.Revision)
			}
		})
	}
}

// Reading or cancelling a preparation that fails in storage is a retryable
// 503 (the read) and no longer a 404 or a 409 (the cancellation).
func TestPreparationReadAndCancelStoreFailuresAreRetryable(t *testing.T) {
	server, store, _ := newPreparationStartFaultServer(t)
	// Ready, with its loop idle, so only these requests use the store.
	testID, _ := readyPreparation(t, server, &preparedReadyBackend{result: make(chan error, 1)}, time.Hour, "prepare-cancel")
	request := func(method string) *httptest.ResponseRecorder {
		reply := httptest.NewRecorder()
		server.mux.ServeHTTP(reply, httptest.NewRequest(method, "/api/v1/tests/"+testID+"/preparation", nil))
		return reply
	}
	store.faults.latest.set(storeOutage, 0)
	read, cancelRead := request(http.MethodGet), request(http.MethodDelete)
	store.faults.latest.clear()
	assertRetryableAnswer(t, read, testID, "preparation_store_unavailable")
	assertRetryableAnswer(t, cancelRead, testID, "preparation_store_unavailable")
	store.faults.transition.set(storeOutage, 0)
	cancelWrite := request(http.MethodDelete)
	store.faults.transition.clear()
	assertRetryableAnswer(t, cancelWrite, testID, "preparation_store_unavailable")
	if p, err := store.SQLiteStore.LatestPreparation(testID); err != nil || p.State == "cancelled" {
		t.Fatalf("preparation after the refused cancellation = %+v (%v), want not cancelled", p, err)
	}
	if cancelled := request(http.MethodDelete); cancelled.Code != http.StatusOK || !strings.Contains(cancelled.Body.String(), `"state":"cancelled"`) {
		t.Fatalf("cancellation once storage answers = %d %s", cancelled.Code, cancelled.Body.String())
	}
}
