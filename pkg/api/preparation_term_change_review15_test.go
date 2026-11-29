package api

// Review round 15: a Prepare or Start whose execution lease term ends while it
// is evaluated (an HA-20 rotation or idle term release of the controller's
// own, or a lease lost mid-request) is answered 503 with Retry-After, not 409
// "not the execution leader" or 400: nothing was admitted under that term,
// and a retry under the term current then succeeds. Real conflicts keep 409.
// Since review round 16 the answer's code follows actual leadership: after an
// idle term release, until the next lease tick reacquires, the controller does
// not lead, so it answers not_execution_leader (L3).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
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
		assertTermEndedAnswer(t, refused, testID, false)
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
		assertTermEndedAnswer(t, refused, testID, false)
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
	for _, c := range []struct {
		name       string
		endTerm    func(*testing.T, *executionLeadership)
		stillLeads bool
	}{
		// After an idle release this controller does not lead until its next
		// lease tick reacquires: not_execution_leader (review round 16, L3).
		{"idle term release", endTermIdly, false},
		// A rotation installs the next term at once: retry here.
		{"term rotation", rotateTermInPlace, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, store, leadership, testID := newLeadingPreparationServer(t, "start-term-ended")
			store.hooks.startSave.set(func() { c.endTerm(t, leadership) })
			start := func() *httptest.ResponseRecorder {
				reply := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+testID+"/start", strings.NewReader(`{}`))
				request.Header.Set("Content-Type", "application/json")
				server.mux.ServeHTTP(reply, request)
				return reply
			}
			refused := start()
			assertTermEndedAnswer(t, refused, testID, c.stillLeads)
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
		})
	}
}

// rotateTermInPlace ends leadership's current term with an in-place term
// rotation, as the HA-20 keeper does when runs are active: the next term is
// installed at once.
func rotateTermInPlace(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	generation, owner, _, ok := leadership.executionGeneratorClaim()
	if !ok || !leadership.rotateExecutionTerm(context.Background(), generation, owner, nil) {
		t.Error("term rotation not taken")
	}
}

// Review round 16, M2: a prepare-only start whose term ended at its own start
// write leaves its preparation preparing under the ended term (its discard and
// failed transition are fenced by that term). The next Prepare under the
// current term discards it, whatever its Idempotency-Key.
func TestPrepareAfterATermEndedAtTheStartWriteDiscardsTheOpenPreparation(t *testing.T) {
	for _, key := range []string{"r16-prepare-start-term-other", ""} {
		name := "another key"
		if key == "" {
			name = "no key"
		}
		t.Run(name, func(t *testing.T) {
			server, store, leadership, testID := newLeadingPreparationServer(t, "r16-prepare-start-term")
			store.hooks.startSave.set(func() { endTermIdly(t, leadership) })
			refused := postPreparation(server, testID, "r16-prepare-start-term-key")
			assertTermEndedAnswer(t, refused, testID, false)
			left, err := store.SQLiteStore.LatestPreparation(testID)
			if err != nil || left.State != "preparing" {
				t.Fatalf("left behind = %+v, %v; want the ended term's preparation still preparing", left, err)
			}
			reacquireForTest(t, leadership)
			other := postPreparation(server, testID, key)
			if other.Code != http.StatusAccepted || !strings.Contains(other.Body.String(), `"state":"preparing"`) {
				t.Fatalf("Prepare after the 503 = %d %s; want the ended term's preparation discarded and a new one", other.Code, other.Body.String())
			}
			if _, err := store.SQLiteStore.GetPreparation(left.ID); err == nil {
				t.Fatal("the ended term's preparation is still there")
			}
		})
	}
}

// The discard never touches a preparation live under the current term, nor
// one of an ended term that a run of this controller is bound to: the next
// Prepare keeps refusing it as open (409), and it stays.
func TestPrepareNeverDiscardsALivePreparation(t *testing.T) {
	for _, bound := range []bool{false, true} {
		name := "of the current term"
		if bound {
			name = "of an ended term, bound to a run"
		}
		t.Run(name, func(t *testing.T) {
			server, store, leadership, testID := newLeadingPreparationServer(t, "r16-prepare-live")
			record, err := store.SQLiteStore.GetTest(testID)
			if err != nil {
				t.Fatal(err)
			}
			revision, err := server.runner.preparationRevision(testID)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			live, err := store.SQLiteStore.CreatePreparation(storage.Preparation{ID: "r16-live-preparation", TestID: testID, ProjectID: record.ProjectID, ExecutionRevision: revision, IdempotencyKey: "r16-live", OwnerFence: leadership.executionFenceToken(), CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			if bound {
				endTermIdly(t, leadership)
				reacquireForTest(t, leadership)
				if leadership.executionFenceToken() == live.OwnerFence {
					t.Fatal("the term did not change")
				}
				server.runner.mu.Lock()
				server.runner.tests[testID].preparationID = live.ID
				server.runner.mu.Unlock()
			}
			other := postPreparation(server, testID, "r16-prepare-live-other")
			if other.Code != http.StatusConflict {
				t.Fatalf("Prepare beside a live preparation = %d %s, want 409", other.Code, other.Body.String())
			}
			if kept, err := store.SQLiteStore.GetPreparation(live.ID); err != nil || kept.State != "preparing" {
				t.Fatalf("the live preparation = %+v, %v; want it kept", kept, err)
			}
		})
	}
}
