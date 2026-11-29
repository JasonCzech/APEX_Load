package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// startWriteFaultStore refuses the durable start write of a run with fault
// while it is set: the start rolls its in-memory transition back and returns
// the classified refusal, as for a real outage or race at that write.
type startWriteFaultStore struct {
	*storage.SQLiteStore
	fault  atomic.Pointer[error]
	faults preparationStoreFaults
	// hooks run once, before the store call they name (review round 15).
	hooks struct{ create, listSources, startSave storeHook }
}

// storeHook runs a function once, before a store call.
type storeHook struct{ fn atomic.Pointer[func()] }

func (h *storeHook) set(fn func()) { h.fn.Store(&fn) }

func (h *storeHook) run() {
	if fn := h.fn.Swap(nil); fn != nil {
		(*fn)()
	}
}

func (s *startWriteFaultStore) startFault() error {
	if fault := s.fault.Load(); fault != nil {
		return *fault
	}
	return nil
}

func (s *startWriteFaultStore) SaveTestStartIfNoDeploymentLease(test *storage.TestRecord, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) error {
	if err := s.startFault(); err != nil {
		return err
	}
	return s.SQLiteStore.SaveTestStartIfNoDeploymentLease(test, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash)
}

func (s *startWriteFaultStore) SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test *storage.TestRecord, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash string) (bool, error) {
	s.hooks.startSave.run()
	if err := s.startFault(); err != nil {
		return false, err
	}
	return s.SQLiteStore.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test, executionLeaseName, executionLeaseOwnerID, deploymentLeaseName, authorizedDeploymentOwnerID, authorizedDeploymentTokenHash)
}

// newPreparationStartFaultServer is a server whose store refuses start writes
// on demand, with one queued test of project proj-a.
func newPreparationStartFaultServer(t *testing.T) (*Server, *startWriteFaultStore, string) {
	t.Helper()
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", "proj-a")
	db, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	if err := db.SaveProject(&storage.Project{ID: "proj-a", Name: "Project A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	store := &startWriteFaultStore{SQLiteStore: db}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Errorf("server shutdown: %v", err)
		}
	})
	WithExecutionBackend(&joinedLocalExecutionBackend{done: make(chan struct{})})(server.runner)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "prepare-fault-script", Name: "prepare fault", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepare fault", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.runner.mu.Lock()
		if current := server.runner.tests[run.ID]; current != nil && current.cancel != nil {
			current.cancel()
		}
		server.runner.mu.Unlock()
	})
	return server, store, run.ID
}

func postPreparation(server *Server, testID, key string) *httptest.ResponseRecorder {
	reply := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+testID+"/preparation", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", key)
	server.mux.ServeHTTP(reply, request)
	return reply
}

// Review round 13, L2: a prepare-only start refused for a passing reason
// (admission evidence that changed or could not be read, the start write
// inside the fence headroom, no usable generator) is answered like the same
// refusal of an ordinary start, 503 with Retry-After, and its preparation,
// which never prepared anything, is discarded: the client's same-key retry
// gets a fresh preparation instead of the failed one.
func TestPreparationStartRefusedForAPassingReasonIsRetryable(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fault      error
		code       string
		retryAfter string
		hidden     string
	}{
		{name: "storage outage", fault: errors.New("database is locked"), code: "start_admission_temporarily_unavailable", retryAfter: "1", hidden: "database is locked"},
		{name: "admission state changed", fault: storage.ErrTestStartAdmissionRevisionChanged, code: "start_admission_temporarily_unavailable", retryAfter: "1"},
		{name: "local deadline", fault: &storage.LocalDeadlineError{Cause: errors.New("canceling statement due to lock timeout")}, code: "start_admission_temporarily_unavailable", retryAfter: "1", hidden: "lock timeout"},
		{name: "no usable generator", fault: &noUsableGeneratorError{targets: 1, generation: 1}, code: "load_generators_unavailable", retryAfter: "5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, store, testID := newPreparationStartFaultServer(t)
			fault := tc.fault
			store.fault.Store(&fault)
			key := "prepare-fault-" + strings.ReplaceAll(tc.name, " ", "-")
			refused := postPreparation(server, testID, key)
			var payload map[string]any
			_ = json.Unmarshal(refused.Body.Bytes(), &payload)
			if refused.Code != http.StatusServiceUnavailable || refused.Header().Get("Retry-After") != tc.retryAfter || payload["code"] != tc.code || payload["test_id"] != testID {
				t.Fatalf("refused prepare = %d (Retry-After %q) %s, want 503 %s with Retry-After %s", refused.Code, refused.Header().Get("Retry-After"), refused.Body.String(), tc.code, tc.retryAfter)
			}
			if tc.code == "load_generators_unavailable" && payload["error"] != tc.fault.Error() {
				t.Fatalf("refused prepare error = %q, want the gate's refusal %q", payload["error"], tc.fault.Error())
			}
			if tc.hidden != "" && strings.Contains(refused.Body.String(), tc.hidden) {
				t.Fatalf("refused prepare exposes the storage error: %s", refused.Body.String())
			}
			if used, err := store.PreparationIdempotencyKeyUsed(testID, key); err != nil || used {
				t.Fatalf("preparation of the refused start kept = %v (%v), want discarded", used, err)
			}
			server.runner.mu.RLock()
			status, bound := server.runner.tests[testID].Status, server.runner.tests[testID].preparationID
			server.runner.mu.RUnlock()
			if status != "QUEUED" || bound != "" {
				t.Fatalf("test after the refused prepare = %s bound to %q, want QUEUED and unbound", status, bound)
			}
			store.fault.Store(nil)
			retry := postPreparation(server, testID, key)
			if retry.Code != http.StatusAccepted || !strings.Contains(retry.Body.String(), `"state":"preparing"`) {
				t.Fatalf("same-key retry = %d %s, want 202 preparing", retry.Code, retry.Body.String())
			}
		})
	}
}

// A prepare-only start refused for a final reason still fails its
// preparation with 409, as before: the same key keeps answering with it.
func TestPreparationStartRefusedForAFinalReasonFailsThePreparation(t *testing.T) {
	server, store, testID := newPreparationStartFaultServer(t)
	var fault error = storage.ErrTestStartIdentityChanged
	store.fault.Store(&fault)
	refused := postPreparation(server, testID, "prepare-final")
	if refused.Code != http.StatusConflict || refused.Header().Get("Retry-After") != "" {
		t.Fatalf("refused prepare = %d (Retry-After %q) %s, want 409 without Retry-After", refused.Code, refused.Header().Get("Retry-After"), refused.Body.String())
	}
	store.fault.Store(nil)
	replay := postPreparation(server, testID, "prepare-final")
	if !strings.Contains(replay.Body.String(), `"state":"failed"`) {
		t.Fatalf("same-key replay = %d %s, want the failed preparation", replay.Code, replay.Body.String())
	}
}

// A Prepare whose run still lacks a required secret gets Start's retryable
// answer for it, not a 409, and creates no preparation.
func TestPreparationMissingSecretIsAnsweredLikeStart(t *testing.T) {
	server, store, _ := newPreparationStartFaultServer(t)
	script, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "prepare-secret-script", Name: "prepare secret", Version: "1", Protocol: "http", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"}, Actions: []dsl.Action{{Name: "load", Type: "request", Method: "GET", Target: "/{{secret.prepare_missing}}"}}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := server.runner.CreateTest(CreateTestRequest{Name: "prepare secret", ProjectID: "proj-a", ScriptID: script.ID, VUsers: 1, Duration: "1s", scriptShakeoutProvided: true, resourceBaselineProvided: true})
	if err != nil {
		t.Fatal(err)
	}
	start := httptest.NewRecorder()
	server.mux.ServeHTTP(start, httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+run.ID+"/start", nil))
	if start.Code != http.StatusServiceUnavailable || !strings.Contains(start.Body.String(), "start_admission_temporarily_unavailable") {
		t.Fatalf("start with a missing secret = %d %s, want Start's retryable answer", start.Code, start.Body.String())
	}
	refused := postPreparation(server, run.ID, "prepare-secret")
	if refused.Code != start.Code || refused.Header().Get("Retry-After") != start.Header().Get("Retry-After") || !strings.Contains(refused.Body.String(), "start_admission_temporarily_unavailable") || !strings.Contains(refused.Body.String(), "prepare_missing") {
		t.Fatalf("prepare with a missing secret = %d (Retry-After %q) %s, want Start's %d (Retry-After %q)", refused.Code, refused.Header().Get("Retry-After"), refused.Body.String(), start.Code, start.Header().Get("Retry-After"))
	}
	if used, err := store.PreparationIdempotencyKeyUsed(run.ID, "prepare-secret"); err != nil || used {
		t.Fatalf("preparation created for a missing secret = %v (%v)", used, err)
	}
}

// The shared answer hides a relabelled statement error behind the local
// deadline, as it hides storage failures behind a stale admission.
func TestStartAdmissionAnswerHidesTheLocalDeadlineCause(t *testing.T) {
	for _, err := range []error{storage.ErrSchedulerLeaseLocalDeadline, &storage.LocalDeadlineError{Cause: errors.New("canceling statement due to statement timeout")}} {
		if !startAdmissionTemporarilyUnavailable(err) {
			t.Fatalf("%v is not a temporarily unavailable start", err)
		}
		reply := httptest.NewRecorder()
		writeStartAdmissionTemporarilyUnavailable(reply, "run-1", err)
		if reply.Code != http.StatusServiceUnavailable || reply.Header().Get("Retry-After") != "1" ||
			!strings.Contains(reply.Body.String(), "start_admission_temporarily_unavailable") ||
			!strings.Contains(reply.Body.String(), storage.ErrSchedulerLeaseLocalDeadline.Error()) ||
			strings.Contains(reply.Body.String(), "statement timeout") {
			t.Fatalf("answer for %v = %d %s", err, reply.Code, reply.Body.String())
		}
	}
	if startAdmissionTemporarilyUnavailable(storage.ErrTestStartIdentityChanged) {
		t.Fatal("a changed test identity is final, not a retry")
	}
}
