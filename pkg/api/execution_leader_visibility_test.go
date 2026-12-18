package api

// HA-11 and HA-13 (HA/failover audit 2026-11-27): a follower's refusal is
// coded, retryable and logged as a refusal rather than a server fault, and
// every replica names the execution lease's holder and generation.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/testlog"
	"github.com/jasonczech/apexload/pkg/storage"
)

// newFollowerServer is an HA server on store while leader (another
// controller) holds the execution lease.
func newFollowerServer(t *testing.T, store *storage.SQLiteStore, leaderOwner string) (*Server, *executionLeadership) {
	t.Helper()
	leader := newExecutionLeadership(store, leaderOwner)
	leader.tick()
	t.Cleanup(leader.relinquish)
	if !leader.IsLeader() {
		t.Fatal("fixture: the other controller did not acquire the lease")
	}
	server := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true})
	server.leadership.tick()
	if server.leadership.IsLeader() {
		t.Fatal("fixture: the follower acquired the lease the other controller holds")
	}
	return server, leader
}

func openLeaseTestStore(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func assertNotExecutionLeaderAnswer(t *testing.T, resp *httptest.ResponseRecorder) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", resp.Body.String(), err)
	}
	if resp.Code != http.StatusServiceUnavailable || resp.Header().Get("Retry-After") != "1" ||
		body["code"] != notExecutionLeaderCode || body["error"] != notExecutionLeaderMessage {
		t.Fatalf("HA-11: answer = %d (Retry-After %q) %s, want 503, Retry-After 1, code %s and the not-leader message",
			resp.Code, resp.Header().Get("Retry-After"), resp.Body.String(), notExecutionLeaderCode)
	}
	if _, ok := body["ref"]; ok {
		t.Fatalf("the not-leader answer is not a server fault and carries no ref: %s", resp.Body.String())
	}
}

// HA-11: mutating routes on a follower answer the coded refusal, and the
// controller logs it at INFO, never as an internal server error.
func TestFollowerRefusesExecutionMutationsWithACodedRetryableAnswer(t *testing.T) {
	store := openLeaseTestStore(t)
	server, _ := newFollowerServer(t, store, "controller-a")
	logger, logs := newCapturedRequestLogger()
	testlog.SetDefault(t, logger)
	// Background workers share the default logger with the request handlers.
	// An unrelated warning must not change the verdict for these requests.
	slog.Warn("unrelated background warning")
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/api/v1/tests", strings.NewReader(`{"name":"x"}`)),
		httptest.NewRequest(http.MethodPost, "/api/v1/tests/missing/stop", nil),
		httptest.NewRequest(http.MethodPost, "/api/v1/tests/missing/abort", nil),
	} {
		request.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, request)
		assertNotExecutionLeaderAnswer(t, resp)
		id := resp.Header().Get(requestIDHeader)
		if !validRequestID(id) {
			t.Fatalf("invalid refusal request ID %q", id)
		}
		access := 0
		for _, record := range logRecords(t, logs) {
			if record["request_id"] != id {
				continue
			}
			if record["level"] == "WARN" || record["level"] == "ERROR" || record["msg"] == "internal server error" {
				t.Fatalf("HA-11: refusal logged as a server error: %v", record)
			}
			if record["msg"] == "http request" {
				access++
				if record["level"] != "INFO" || record["code"] != notExecutionLeaderCode || record["status"] != float64(http.StatusServiceUnavailable) {
					t.Fatalf("unexpected refusal access record: %v", record)
				}
			}
		}
		if access != 1 {
			t.Fatalf("got %d access records for request %s, want one", access, id)
		}
	}
}

// Only the not-leader 503 is downgraded; every other 5xx stays an error.
func TestAccessLogLevelDowngradesOnlyTheNotLeaderRefusal(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		want   slog.Level
	}{
		{http.StatusServiceUnavailable, notExecutionLeaderCode, slog.LevelInfo},
		{http.StatusServiceUnavailable, "run_stop_record_retry", slog.LevelError},
		{http.StatusServiceUnavailable, "", slog.LevelError},
		{http.StatusInternalServerError, notExecutionLeaderCode, slog.LevelError},
		{http.StatusConflict, notExecutionLeaderCode, slog.LevelWarn},
		{http.StatusOK, "", slog.LevelInfo},
	} {
		if got := accessLogLevel(tc.status, tc.code); got != tc.want {
			t.Errorf("accessLogLevel(%d, %q) = %v, want %v", tc.status, tc.code, got, tc.want)
		}
	}
}

// The writers that answer errNotExecutionLeader from deeper in a request give
// the same answer.
func TestNotExecutionLeaderErrorsAnswerTheCodedRefusal(t *testing.T) {
	_ = captureLogs(t)
	resp := httptest.NewRecorder()
	writeStopError(resp, errors.Join(errors.New("stop"), errNotExecutionLeader))
	assertNotExecutionLeaderAnswer(t, resp)

	resp = httptest.NewRecorder()
	writeTestGroupSettingsError(resp, errNotExecutionLeader)
	assertNotExecutionLeaderAnswer(t, resp)

	// The start path keeps its test_id.
	resp = httptest.NewRecorder()
	writeExecutionTermEnded(resp, newExecutionLeadership(nil, "never-leads"), "run-1")
	assertNotExecutionLeaderAnswer(t, resp)
	var body map[string]any
	_ = json.Unmarshal(resp.Body.Bytes(), &body)
	if body["test_id"] != "run-1" {
		t.Fatalf("start refusal = %s, want test_id run-1", resp.Body.String())
	}
}

// A refusal whose cause says more than "not the leader" (a fenced write
// refused for an expired epoch, possibly on the leader itself) keeps that
// cause in the log under the request's ref; the client's answer stays generic.
func TestNotExecutionLeaderRefusalLogsAWrappedCause(t *testing.T) {
	logs := captureLogs(t)
	resp := httptest.NewRecorder()
	writeStopError(resp, fmt.Errorf("%w: test run-9 belongs to an expired execution epoch", errNotExecutionLeader))
	assertNotExecutionLeaderAnswer(t, resp)
	if strings.Contains(resp.Body.String(), "run-9") {
		t.Fatalf("the cause leaked into the answer: %s", resp.Body.String())
	}
	text := logs.String()
	if !strings.Contains(text, "level=INFO") || !strings.Contains(text, "belongs to an expired execution epoch") || !strings.Contains(text, "ref=") {
		t.Fatalf("the wrapped cause is not logged with a ref:\n%s", text)
	}

	logs.Reset()
	resp = httptest.NewRecorder()
	writeStopError(resp, errNotExecutionLeader)
	assertNotExecutionLeaderAnswer(t, resp)
	if strings.Contains(logs.String(), "level=INFO") {
		t.Fatalf("a plain not-leader refusal must not add an INFO line of its own:\n%s", logs.String())
	}
}

// A lease holder still recovering refuses the same way: it is not admitted.
func TestRecoveringLeaseHolderRefusesWithTheCodedAnswerAndNamesItself(t *testing.T) {
	store := openLeaseTestStore(t)
	server := NewServer(ServerConfig{Store: store, HAExecutionLeadership: true})
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	server.executionRecoveryStep = func() error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	server.leadership.tick()
	defer func() {
		close(release)
		server.leadership.relinquish()
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("recovery did not start")
	}
	_ = captureLogs(t)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/v1/tests/missing/stop", nil))
	assertNotExecutionLeaderAnswer(t, resp)

	code, body := readExecutionReadiness(t, server)
	_, generation := server.leadership.executionLeaseTerm()
	lease := body.ExecutionLease
	if code != http.StatusServiceUnavailable || !body.Recovering || lease == nil {
		t.Fatalf("readiness while recovering = %d %+v, want 503 recovering with the lease", code, body)
	}
	if lease.State != executionLeaseStateHeld || !lease.holderIsSelf() || lease.Holder != server.leadership.ownerID || lease.Generation != generation || generation == 0 {
		t.Fatalf("HA-13: recovering holder's lease = %+v, want held by itself (%s) at generation %d", lease, server.leadership.ownerID, generation)
	}
}

// HA-13: a follower names the holder (its controller identity, not its owner
// token) and the generation, read from the lease store; so does the leader.
func TestExecutionReadinessNamesTheLeaseHolderOnEveryReplica(t *testing.T) {
	store := openLeaseTestStore(t)
	follower, leader := newFollowerServer(t, store, "controller-a")
	leaderToken, generation := leader.executionLeaseTerm()

	code, body := readExecutionReadiness(t, follower)
	lease := body.ExecutionLease
	if code != http.StatusServiceUnavailable || body.ExecutionLeader || lease == nil {
		t.Fatalf("follower readiness = %d %+v, want 503 with the lease", code, body)
	}
	if lease.State != executionLeaseStateHeld || lease.Holder != "controller-a" || lease.HolderIsSelf == nil || *lease.HolderIsSelf || lease.Generation != generation {
		t.Fatalf("HA-13: follower sees lease %+v, want held by controller-a at generation %d", lease, generation)
	}
	if lease.AcquiredAt == nil || lease.ExpiresAt == nil || !lease.ExpiresAt.After(time.Now().Add(-time.Second)) {
		t.Fatalf("lease times = %v / %v, want the term's acquisition and a future expiry", lease.AcquiredAt, lease.ExpiresAt)
	}
	raw := httptest.NewRecorder()
	follower.mux.ServeHTTP(raw, httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness", nil))
	if strings.Contains(raw.Body.String(), leaderToken) {
		t.Fatalf("the readiness body leaks the holder's owner token %q: %s", leaderToken, raw.Body.String())
	}

	var metrics strings.Builder
	follower.writeExecutionLeaseMetrics(&metrics)
	for _, want := range []string{
		"apexload_execution_leader 0\n",
		"apexload_execution_lease_observed 1\n",
		"apexload_execution_lease_generation " + strconv.FormatUint(generation, 10) + "\n",
		`apexload_execution_lease_holder{holder="controller-a",state="held",self="false"} 1` + "\n",
	} {
		if !strings.Contains(metrics.String(), want) {
			t.Fatalf("HA-13: metrics lack %q:\n%s", want, metrics.String())
		}
	}

	// The leader steps down (graceful release): the follower reports the
	// last holder and term as expired until it takes over itself. Wait past
	// the one-second shared read.
	leader.relinquish()
	time.Sleep(executionLeaseObservationMaxAge + 50*time.Millisecond)
	_, body = readExecutionReadiness(t, follower)
	if lease := body.ExecutionLease; lease == nil || lease.State != executionLeaseStateExpired || lease.Holder != "controller-a" || lease.Generation != generation {
		t.Fatalf("after the release the follower sees %+v, want controller-a's term %d expired", lease, generation)
	}
	follower.leadership.tick()
	defer follower.leadership.relinquish()
	waitForCondition(t, 5*time.Second, follower.isExecutionLeader, "the follower's takeover")
	time.Sleep(executionLeaseObservationMaxAge + 50*time.Millisecond)
	code, body = readExecutionReadiness(t, follower)
	if lease := body.ExecutionLease; code != http.StatusOK || lease == nil || lease.State != executionLeaseStateHeld || !lease.holderIsSelf() || lease.Generation != generation+1 {
		t.Fatalf("new leader readiness = %d %+v, want 200 with itself holding generation %d", code, body.ExecutionLease, generation+1)
	}
}

// leaseStateFaultStore fails or stalls the lease-state read and counts reads.
type leaseStateFaultStore struct {
	*storage.SQLiteStore
	reads atomic.Int32
	stall bool
}

func (s *leaseStateFaultStore) SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error) {
	s.reads.Add(1)
	if s.stall {
		<-ctx.Done()
		return storage.SchedulerLeaseState{}, false, ctx.Err()
	}
	return storage.SchedulerLeaseState{}, false, errors.New("lease store unreachable")
}

// A lease-store read that fails, or hangs, never changes the readiness
// status: the lease is reported unavailable within the read's bound, and one
// read answers every caller for a second.
func TestExecutionReadinessSurvivesALeaseStoreReadFault(t *testing.T) {
	for _, stall := range []bool{false, true} {
		name := "error"
		if stall {
			name = "hang"
		}
		t.Run(name, func(t *testing.T) {
			sqlite := openLeaseTestStore(t)
			store := &leaseStateFaultStore{SQLiteStore: sqlite, stall: stall}
			leadership := newExecutionLeadership(store, "controller-fault")
			leadership.tick()
			defer leadership.relinquish()
			runner := NewTestRunner(10, NewHub(), sqlite)
			runner.leadership = leadership
			t.Cleanup(runner.beginShutdown)
			server := &Server{runner: runner, leadership: leadership, haExecution: true}
			if !server.isExecutionLeader() {
				t.Fatal("fixture: the controller is not admitted")
			}
			started := time.Now()
			resp := httptest.NewRecorder()
			server.handleExecutionReadiness(resp, httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness", nil))
			if elapsed := time.Since(started); elapsed > executionLeaseObservationTimeout+time.Second {
				t.Fatalf("readiness took %v behind a lease-store fault, want it bounded by %v", elapsed, executionLeaseObservationTimeout)
			}
			var body ExecutionReadinessResponse
			if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if resp.Code != http.StatusOK || body.Status != readinessStatusReady || !body.ExecutionLeader {
				t.Fatalf("readiness = %d %+v, want the admitted leader ready despite the lease-store fault", resp.Code, body)
			}
			if body.ExecutionLease == nil || body.ExecutionLease.State != executionLeaseStateUnavailable || body.ExecutionLease.Holder != "" {
				t.Fatalf("lease = %+v, want state unavailable and no holder", body.ExecutionLease)
			}
			var metrics strings.Builder
			server.writeExecutionLeaseMetrics(&metrics)
			if !strings.Contains(metrics.String(), "apexload_execution_lease_observed 0\n") || strings.Contains(metrics.String(), "apexload_execution_lease_holder") {
				t.Fatalf("metrics after a failed read:\n%s", metrics.String())
			}
			if reads := store.reads.Load(); reads != 1 {
				t.Fatalf("lease-state reads = %d for two callers within a second, want 1", reads)
			}
		})
	}
}

func TestExecutionLeaseHolderIdentityStripsTheTokenSuffix(t *testing.T) {
	l := newExecutionLeadership(nil, "pod-7/3f0c8a2e-4b1d-4c55-9d1e-0a8b7c6d5e4f")
	l.mu.Lock()
	token := l.nextLeaseOwnerIDLocked()
	l.mu.Unlock()
	for _, tc := range []struct{ token, want string }{
		{token, "pod-7/3f0c8a2e-4b1d-4c55-9d1e-0a8b7c6d5e4f"},
		{"controller-a/0123456789abcdef/12", "controller-a"},
		{"controller-a/t17a2b/3", "controller-a"},
		{"controller-a/0123456789abcdef/x", ""},
		{"controller-a/NONCE/3", ""},
		{"/0123456789abcdef/3", ""},
		{"0123456789abcdef/3", ""},
		{"legacy-owner", ""},
		{"", ""},
	} {
		if got := executionLeaseHolderIdentity(tc.token); got != tc.want {
			t.Errorf("executionLeaseHolderIdentity(%q) = %q, want %q", tc.token, got, tc.want)
		}
	}
}

// Without HA leadership nothing is added.
func TestExecutionReadinessOmitsTheLeaseWithoutHA(t *testing.T) {
	server := &Server{}
	if server.observeExecutionLease() != nil {
		t.Fatal("a single controller has no execution lease to report")
	}
	var metrics strings.Builder
	server.writeExecutionLeaseMetrics(&metrics)
	if metrics.Len() != 0 {
		t.Fatalf("metrics without HA = %q, want none", metrics.String())
	}
}
