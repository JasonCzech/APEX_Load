package api

// Review round 15: a Prepare or Start whose execution lease term ends while it
// is evaluated (an HA-20 rotation or idle term release of the controller's
// own, or a lease lost mid-request) is answered 503 with Retry-After, not 409
// "not the execution leader" or 400: nothing was admitted under that term,
// and a retry under the term current then succeeds. Real conflicts keep 409.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newLeadingPreparationServer is newPreparationStartFaultServer under an
// admitted HA execution leadership on the same store.
func newLeadingPreparationServer(t *testing.T, owner string) (*Server, *startWriteFaultStore, *executionLeadership, string) {
	t.Helper()
	server, store, testID := newPreparationStartFaultServer(t)
	leadership := newExecutionLeadership(store, owner)
	leadership.tick()
	if !leadership.IsAdmitted() {
		t.Fatal("leadership was not admitted")
	}
	WithExecutionLeadership(leadership)(server.runner)
	if !server.runner.durableExecutionFence {
		t.Fatal("the durable execution fence is off")
	}
	return server, store, leadership, testID
}

// endTermIdly ends leadership's current term with an idle term release, as
// the HA-20 keeper does; the replica reacquires at its next tick.
func endTermIdly(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok || !leadership.releaseIdleExecutionTerm(context.Background(), generation, owner) {
		t.Error("idle term release not taken")
	}
}

// reacquireForTest reacquires after endTermIdly and waits until the ended
// term's loss cleanup has drained, so the new term is admitted.
func reacquireForTest(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	leadership.tick()
	waitFor(t, "the new term's admission", leadership.IsAdmitted)
}

func assertTermEndedAnswer(t *testing.T, reply *httptest.ResponseRecorder, testID string, stillLeads bool) {
	t.Helper()
	var payload map[string]any
	_ = json.Unmarshal(reply.Body.Bytes(), &payload)
	if reply.Code != http.StatusServiceUnavailable || reply.Header().Get("Retry-After") != "1" {
		t.Fatalf("answer = %d (Retry-After %q) %s, want 503 with Retry-After 1", reply.Code, reply.Header().Get("Retry-After"), reply.Body.String())
	}
	if stillLeads {
		if payload["code"] != "start_admission_temporarily_unavailable" || payload["test_id"] != testID || payload["error"] != errExecutionTermChangedMidRequest.Error() {
			t.Fatalf("answer = %s, want start_admission_temporarily_unavailable for the term change", reply.Body.String())
		}
		return
	}
	if payload["error"] != notExecutionLeaderMessage || payload["code"] != "not_execution_leader" || payload["test_id"] != testID {
		t.Fatalf("answer = %s, want the not-leader answer", reply.Body.String())
	}
}

func assertQueuedUnbound(t *testing.T, server *Server, testID string) {
	t.Helper()
	server.runner.mu.RLock()
	status, bound := server.runner.tests[testID].Status, server.runner.tests[testID].preparationID
	server.runner.mu.RUnlock()
	if status != "QUEUED" || bound != "" {
		t.Fatalf("test = %s bound to %q, want QUEUED and unbound", status, bound)
	}
}

func TestPreparationTermEndedMidRequestIsRetryable(t *testing.T) {
	t.Run("between the leader gate and the term capture", func(t *testing.T) {
		server, store, leadership, testID := newLeadingPreparationServer(t, "prepare-term-capture")
		store.hooks.listSources.set(func() { endTermIdly(t, leadership) })
		refused := postPreparation(server, testID, "prepare-term-capture-key")
		assertTermEndedAnswer(t, refused, testID, true)
		assertQueuedUnbound(t, server, testID)
		reacquireForTest(t, leadership)
		retry := postPreparation(server, testID, "prepare-term-capture-key")
		if retry.Code != http.StatusAccepted || !strings.Contains(retry.Body.String(), `"state":"preparing"`) {
			t.Fatalf("same-key retry = %d %s, want 202 preparing", retry.Code, retry.Body.String())
		}
	})
	t.Run("in the create transaction", func(t *testing.T) {
		server, store, leadership, testID := newLeadingPreparationServer(t, "prepare-term-create")
		store.hooks.create.set(func() { endTermIdly(t, leadership) })
		refused := postPreparation(server, testID, "prepare-term-create-key")
		assertTermEndedAnswer(t, refused, testID, true)
		if _, err := store.SQLiteStore.LatestPreparation(testID); err == nil {
			t.Fatal("a preparation was created by the refused request")
		}
		assertQueuedUnbound(t, server, testID)
		reacquireForTest(t, leadership)
		retry := postPreparation(server, testID, "prepare-term-create-key")
		if retry.Code != http.StatusAccepted || !strings.Contains(retry.Body.String(), `"state":"preparing"`) {
			t.Fatalf("same-key retry = %d %s, want 202 preparing", retry.Code, retry.Body.String())
		}
	})
	t.Run("lost to another controller", func(t *testing.T) {
		server, store, leadership, testID := newLeadingPreparationServer(t, "prepare-term-lost")
		store.hooks.create.set(func() {
			endTermIdly(t, leadership)
			acquired, _, err := store.SQLiteStore.TryAcquireSchedulerLeaseTerm(executionLeaseName, "prepare-term-peer/peer/1", time.Now(), time.Minute)
			if err != nil || !acquired {
				t.Errorf("peer acquisition: %v %v", acquired, err)
			}
			leadership.tick() // sees the peer: the leadership is lost
		})
		refused := postPreparation(server, testID, "prepare-term-lost-key")
		assertTermEndedAnswer(t, refused, testID, false)
		if again := postPreparation(server, testID, "prepare-term-lost-key"); again.Code != http.StatusServiceUnavailable {
			t.Fatalf("retry on the replica that lost the lease = %d %s, want the leader gate's 503", again.Code, again.Body.String())
		}
	})
}

func TestStartTermEndedMidRequestIsRetryable(t *testing.T) {
	server, store, leadership, testID := newLeadingPreparationServer(t, "start-term-ended")
	store.hooks.startSave.set(func() { endTermIdly(t, leadership) })
	start := func() *httptest.ResponseRecorder {
		reply := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+testID+"/start", strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		server.mux.ServeHTTP(reply, request)
		return reply
	}
	refused := start()
	assertTermEndedAnswer(t, refused, testID, true)
	server.runner.mu.RLock()
	status := server.runner.tests[testID].Status
	server.runner.mu.RUnlock()
	if status != "QUEUED" {
		t.Fatalf("test after the refused start = %s, want QUEUED", status)
	}
	reacquireForTest(t, leadership)
	if retry := start(); retry.Code >= 400 {
		t.Fatalf("retry under the new term = %d %s, want accepted", retry.Code, retry.Body.String())
	}
}
