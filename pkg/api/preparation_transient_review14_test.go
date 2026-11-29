package api

// Review round 14 regressions: a ready preparation survives a transient store
// failure in its readiness checks; deterministic store answers (corrupt rows,
// retired monitoring, placement refusals) are never answered as retryable
// 503s; and a renewal retried after a lost answer is a successful replay.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// corruptRowError is what decoding a corrupt stored row returns.
func corruptRowError(t *testing.T) error {
	t.Helper()
	var target map[string]any
	err := json.Unmarshal([]byte(`{"payload":`), &target)
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("decoding a truncated row = %v, want a *json.SyntaxError", err)
	}
	return err
}

func preparedRunStatus(server *Server, runID string) (string, bool) {
	server.runner.mu.RLock()
	defer server.runner.mu.RUnlock()
	test := server.runner.tests[runID]
	if test == nil {
		return "", false
	}
	return test.Status, test.preparedWaiting
}

// Finding 2: the 1 s readiness check of a ready preparation (watchPreparation)
// and the prepared run's own ready loop failed the preparation on any store
// error, releasing its reservations. A transient failure now only skips the
// tick; a deterministic one still fails it.
func TestReadyPreparationSurvivesTransientStoreFailures(t *testing.T) {
	t.Run("readiness check reads", func(t *testing.T) {
		server, store, _ := newPreparationStartFaultServer(t)
		backend := &preparedReadyBackend{result: make(chan error, 1)}
		runID, ready := readyPreparation(t, server, backend, 50*time.Millisecond, "r14-watch-transient")
		store.faults.listSources.set(storeOutage, 0)
		time.Sleep(1500 * time.Millisecond)
		store.faults.listSources.clear()
		time.Sleep(500 * time.Millisecond)
		p, err := store.SQLiteStore.GetPreparation(ready.ID)
		status, waiting := preparedRunStatus(server, runID)
		if err != nil || p.State != "ready" || p.Revision != ready.Revision || status != "INITIALIZING" || !waiting {
			t.Fatalf("after a transient monitor-source read failure: preparation %+v (%v), run %s waiting %v; want ready and waiting", p, err, status, waiting)
		}
	})
	t.Run("ready loop reads", func(t *testing.T) {
		server, store, _ := newPreparationStartFaultServer(t)
		backend := &preparedReadyBackend{result: make(chan error, 1)}
		runID, ready := readyPreparation(t, server, backend, 50*time.Millisecond, "r14-loop-transient")
		store.faults.getPreparation.set(storeOutage, 0)
		time.Sleep(time.Second)
		store.faults.getPreparation.clear()
		time.Sleep(300 * time.Millisecond)
		select {
		case err := <-backend.result:
			t.Fatalf("the ready loop ended on a transient read failure: %v", err)
		default:
		}
		p, err := store.SQLiteStore.GetPreparation(ready.ID)
		status, waiting := preparedRunStatus(server, runID)
		if err != nil || p.State != "ready" || status != "INITIALIZING" || !waiting {
			t.Fatalf("after a transient preparation read failure: preparation %+v (%v), run %s waiting %v; want ready and waiting", p, err, status, waiting)
		}
	})
	t.Run("a deterministic readiness answer still fails it", func(t *testing.T) {
		server, store, _ := newPreparationStartFaultServer(t)
		backend := &preparedReadyBackend{result: make(chan error, 1)}
		_, ready := readyPreparation(t, server, backend, 50*time.Millisecond, "r14-watch-corrupt")
		store.faults.listSources.set(corruptRowError(t), 0)
		t.Cleanup(store.faults.listSources.clear)
		waitForCondition(t, 5*time.Second, func() bool {
			p, err := store.SQLiteStore.GetPreparation(ready.ID)
			return err == nil && p.State == "failed"
		}, "the preparation whose monitor sources cannot be decoded to fail")
	})
}

// The ready loop's decision on a failed read: a deterministic answer ends the
// wait, a transient one keeps it, but never past the expiry the latest read
// showed nor once this replica stopped leading.
func TestPreparedReadyReadFailureKeepsWaitingOnlyForTransientFailures(t *testing.T) {
	now := time.Now()
	leading := &TestRunner{}
	test := &ManagedTest{ID: "prepared-run", Status: "INITIALIZING"}
	if err := leading.preparedReadyReadFailure(test, storeOutage, now.Add(time.Minute), now); err != nil {
		t.Fatalf("transient failure before expiry = %v, want keep waiting", err)
	}
	if err := leading.preparedReadyReadFailure(test, storeOutage, now, now); !errors.Is(err, errPreparationExpiredUnread) {
		t.Fatalf("transient failure at expiry = %v, want the wait to end", err)
	} else if strings.Contains(err.Error(), "store outage detail") {
		t.Fatalf("the run's error carries the storage cause: %v", err)
	}
	for _, answer := range []error{sql.ErrNoRows, corruptRowError(t), storage.ErrPreparationConflict} {
		if err := leading.preparedReadyReadFailure(test, answer, now.Add(time.Minute), now); err != answer {
			t.Fatalf("deterministic answer %v = %v, want it returned", answer, err)
		}
	}
	test.preparedWaitAbort = "prepared run cannot start: the execution term rotates"
	if err := leading.preparedReadyReadFailure(test, storeOutage, now.Add(time.Minute), now); err == nil || err.Error() != test.preparedWaitAbort {
		t.Fatalf("transient failure while a rotation asks the run to give way = %v, want the wait to end", err)
	}
	test.preparedWaitAbort = ""
	following := &TestRunner{leadership: newExecutionLeadership(nil, "not-leading")}
	if err := following.preparedReadyReadFailure(test, storeOutage, now.Add(time.Minute), now); !errors.Is(err, errNotExecutionLeader) {
		t.Fatalf("transient failure while not leading = %v, want errNotExecutionLeader", err)
	}
}

// Finding 3: admissionStoreUnavailable classified every unrecognized store
// error as transient, so a corrupt row or retired monitoring was answered 503
// and retried for ever by the automatic start paths.
func TestAdmissionStoreUnavailableKeepsDeterministicAnswers(t *testing.T) {
	var typeTarget struct{ N int }
	typeErr := json.Unmarshal([]byte(`{"N":"x"}`), &typeTarget)
	var invalidErr error = &json.InvalidUnmarshalError{Type: reflect.TypeOf(0)}
	var unsupportedErr error = &json.UnsupportedTypeError{Type: reflect.TypeOf(make(chan int))}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"missing row", sql.ErrNoRows},
		{"preparation conflict", storage.ErrPreparationConflict},
		{"preparation refused", fmt.Errorf("%w: bad", storage.ErrPreparationRefused)},
		{"missing project", fmt.Errorf("%w: proj-a", storage.ErrOwnedProjectNotFound)},
		{"all-projects id", storage.ErrAllProjectsNotAProjectID},
		{"retired monitoring", storage.ErrMonitorProviderRetired},
		{"wrapped retired monitoring", fmt.Errorf("snapshot monitors: %w", storage.ErrMonitorProviderRetired)},
		{"placement refusal", fmt.Errorf("resolve bindings: %w", storage.ErrPlacementRefused)},
		{"corrupt row", corruptRowError(t)},
		{"wrapped corrupt row", fmt.Errorf("load monitor source: %w", corruptRowError(t))},
		{"mistyped row", typeErr},
		{"invalid decode target", invalidErr},
		{"unencodable value", unsupportedErr},
		{"joined corrupt row", errors.Join(errors.New("context"), corruptRowError(t))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatal("no error to classify")
			}
			marked := admissionStoreUnavailable("load", tc.err)
			if marked != tc.err || startAdmissionTemporarilyUnavailable(marked) || preparationStoreFailureTransient(tc.err) {
				t.Fatalf("%v classified as a passing storage failure", tc.err)
			}
		})
	}
	for _, failure := range []error{storeOutage, fmt.Errorf("query: %w", sql.ErrConnDone), storage.ErrSchedulerLeaseLocalDeadline} {
		if !startAdmissionTemporarilyUnavailable(admissionStoreUnavailable("load", failure)) || !preparationStoreFailureTransient(failure) {
			t.Fatalf("storage failure %v is not retryable", failure)
		}
	}
}

// The deterministic classes keep their non-retryable answers end to end:
// Prepare answers 409 (not 503) for a corrupt monitor source or retired
// monitoring, and reading a preparation whose row cannot be decoded is a 500.
func TestPreparationDeterministicStoreAnswersAreNotRetryable(t *testing.T) {
	t.Run("corrupt monitor source at Prepare", func(t *testing.T) {
		server, store, testID := newPreparationStartFaultServer(t)
		store.faults.listSources.set(corruptRowError(t), 0)
		reply := postPreparation(server, testID, "r14-corrupt-source")
		store.faults.listSources.clear()
		if reply.Code != http.StatusConflict || reply.Header().Get("Retry-After") != "" {
			t.Fatalf("Prepare with a corrupt monitor source = %d %s, want 409 without Retry-After", reply.Code, reply.Body.String())
		}
	})
	t.Run("retired monitoring at create", func(t *testing.T) {
		server, store, testID := newPreparationStartFaultServer(t)
		store.faults.create.set(fmt.Errorf("snapshot monitors: %w", storage.ErrMonitorProviderRetired), 0)
		reply := postPreparation(server, testID, "r14-retired")
		store.faults.create.clear()
		if reply.Code != http.StatusConflict || reply.Header().Get("Retry-After") != "" {
			t.Fatalf("Prepare with retired monitoring = %d %s, want 409 without Retry-After", reply.Code, reply.Body.String())
		}
	})
	t.Run("corrupt preparation row on read and cancel", func(t *testing.T) {
		server, store, testID := newPreparationStartFaultServer(t)
		store.faults.latest.set(corruptRowError(t), 0)
		t.Cleanup(store.faults.latest.clear)
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			reply := httptest.NewRecorder()
			server.mux.ServeHTTP(reply, httptest.NewRequest(method, "/api/v1/tests/"+testID+"/preparation", nil))
			if reply.Code != http.StatusInternalServerError || reply.Header().Get("Retry-After") != "" || strings.Contains(reply.Body.String(), "unexpected end") {
				t.Fatalf("%s of a corrupt preparation = %d %s, want a 500 without Retry-After or the cause", method, reply.Code, reply.Body.String())
			}
		}
	})
}

func renewPreparationRequest(server *Server, runID, preparationID string, revision int64, ttlSeconds int) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"preparation_id":%q,"revision":%d,"ttl_seconds":%d}`, preparationID, revision, ttlSeconds)
	reply := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+runID+"/preparation", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	server.mux.ServeHTTP(reply, request)
	return reply
}

// Finding 4: a renewal whose commit succeeded but whose answer was lost has
// already moved the preparation one revision on; its retry (same revision and
// TTL) is answered as that renewal instead of 409.
func TestPreparationRenewalRetryAfterALostAnswerIsReplayed(t *testing.T) {
	server, store, _ := newPreparationStartFaultServer(t)
	backend := &preparedReadyBackend{result: make(chan error, 1)}
	runID, ready := readyPreparation(t, server, backend, time.Hour, "r14-renew-replay")
	const ttlSeconds = 600
	// One revision on from the ready transition is not a renewal.
	if reply := renewPreparationRequest(server, runID, ready.ID, ready.Revision-1, ready.TTLSeconds); reply.Code != http.StatusConflict {
		t.Fatalf("a renewal of the revision before the ready transition = %d %s, want 409", reply.Code, reply.Body.String())
	}
	// The first attempt: committed, its answer lost.
	renewed, err := store.SQLiteStore.RenewPreparation(ready.ID, ready.Revision, ready.OwnerFence, ttlSeconds*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if reply := renewPreparationRequest(server, runID, ready.ID, ready.Revision, 900); reply.Code != http.StatusConflict {
		t.Fatalf("a retry with another TTL = %d %s, want 409", reply.Code, reply.Body.String())
	}
	reply := renewPreparationRequest(server, runID, ready.ID, ready.Revision, ttlSeconds)
	if reply.Code != http.StatusOK {
		t.Fatalf("the retried renewal = %d %s, want 200", reply.Code, reply.Body.String())
	}
	var answered storage.Preparation
	if err := json.Unmarshal(reply.Body.Bytes(), &answered); err != nil {
		t.Fatal(err)
	}
	if answered.Revision != renewed.Revision || !answered.ExpiresAt.Equal(renewed.ExpiresAt) {
		t.Fatalf("the replay answered revision %d expiring %s, want the committed renewal (revision %d expiring %s)", answered.Revision, answered.ExpiresAt, renewed.Revision, renewed.ExpiresAt)
	}
	if p, err := store.SQLiteStore.GetPreparation(ready.ID); err != nil || p.Revision != renewed.Revision {
		t.Fatalf("the replay changed the preparation: %+v (%v)", p, err)
	}
	// An ordinary renewal of the current revision still renews.
	if reply := renewPreparationRequest(server, runID, ready.ID, renewed.Revision, ttlSeconds); reply.Code != http.StatusOK {
		t.Fatalf("an ordinary renewal = %d %s, want 200", reply.Code, reply.Body.String())
	}
	if p, err := store.SQLiteStore.GetPreparation(ready.ID); err != nil || p.Revision != renewed.Revision+1 {
		t.Fatalf("the ordinary renewal did not renew: %+v (%v)", p, err)
	}
}

func TestPreparationRenewalReplayedNeedsTheRenewalItself(t *testing.T) {
	readyAt := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	ttl := 10 * time.Minute
	renewedAt := readyAt.Add(3 * time.Minute)
	renewedRow := &storage.Preparation{State: "ready", Revision: 4, TTLSeconds: int(ttl / time.Second), ReadyAt: readyAt, ExpiresAt: renewedAt.Add(ttl)}
	for _, tc := range []struct {
		name     string
		row      *storage.Preparation
		revision int64
		ttl      time.Duration
		now      time.Time
		want     bool
	}{
		{"the lost renewal", renewedRow, 3, ttl, renewedAt.Add(2 * time.Second), true},
		{"the current revision", renewedRow, 4, ttl, renewedAt.Add(2 * time.Second), false},
		{"two revisions back", renewedRow, 2, ttl, renewedAt.Add(2 * time.Second), false},
		{"another TTL", renewedRow, 3, 2 * ttl, renewedAt.Add(2 * time.Second), false},
		{"long after the renewal", renewedRow, 3, ttl, renewedAt.Add(2 * preparationRenewalReplayWindow), false},
		{"the ready transition", &storage.Preparation{State: "ready", Revision: 2, TTLSeconds: int(ttl / time.Second), ReadyAt: readyAt, ExpiresAt: readyAt.Add(ttl)}, 1, ttl, readyAt.Add(time.Second), false},
		{"not ready", &storage.Preparation{State: "consumed", Revision: 4, TTLSeconds: int(ttl / time.Second), ReadyAt: readyAt, ExpiresAt: renewedAt.Add(ttl)}, 3, ttl, renewedAt, false},
		{"no revision", renewedRow, 0, ttl, renewedAt, false},
		{"no row", nil, 3, ttl, renewedAt, false},
	} {
		if got := preparationRenewalReplayed(tc.row, tc.revision, tc.ttl, tc.now); got != tc.want {
			t.Errorf("%s: replayed = %v, want %v", tc.name, got, tc.want)
		}
	}
}
