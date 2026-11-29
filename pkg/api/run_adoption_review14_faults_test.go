package api

// Review round 14 regressions for HA-03, HA-05, HA-07 and the HA-17
// follow-up: live table policy and authorization reads that the store could
// not serve, project tables that are only busy (an ended term's actor in the
// same process, HA-20), a deferred evacuation hold never written over a run
// adopted meanwhile, stops of a run whose evacuation hold is pending, and the
// stop routes' 503 bodies.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/storage"
)

// policyReadFaultStore fails the live table policy and authorization reads
// while their flag is set (a metadata store failing over).
type policyReadFaultStore struct {
	SQLiteStore             *storage.SQLiteStore
	failProject, failPolicy atomic.Bool
	failUser, failAccount   atomic.Bool
}

var errPolicyReadOutage = errors.New("pq: the database system is in recovery mode")

func (s *policyReadFaultStore) GetProject(id string) (*storage.Project, error) {
	if s.failProject.Load() {
		return nil, errPolicyReadOutage
	}
	return s.SQLiteStore.GetProject(id)
}

func (s *policyReadFaultStore) GetDomainFeaturePolicy(domainID string) (*storage.DomainFeaturePolicy, error) {
	if s.failPolicy.Load() {
		return nil, errPolicyReadOutage
	}
	return s.SQLiteStore.GetDomainFeaturePolicy(domainID)
}

func (s *policyReadFaultStore) GetUserBySubject(subject string) (*storage.User, error) {
	if s.failUser.Load() {
		return nil, errPolicyReadOutage
	}
	return s.SQLiteStore.GetUserBySubject(subject)
}

func (s *policyReadFaultStore) GetServiceAccount(id string) (*storage.ServiceAccount, error) {
	if s.failAccount.Load() {
		return nil, errPolicyReadOutage
	}
	return s.SQLiteStore.GetServiceAccount(id)
}

// policyFaultRunner replaces the fixture's runner with one on a fault store
// over the same database and key.
func policyFaultRunner(t *testing.T) (*TestRunner, *policyReadFaultStore, *storage.ProjectLiveTableDefinition) {
	t.Helper()
	runner, store, d := newProjectTableFixture(t)
	key := runner.continuityKeyWrapper
	runner.beginShutdown()
	faults := &policyReadFaultStore{SQLiteStore: store}
	replacement := NewTestRunner(10, NewHub(), sqliteOverlay(faults), WithRunContinuityKeyWrapper(key))
	t.Cleanup(replacement.beginShutdown)
	return replacement, faults, d
}

// Adoption Medium 1: a store outage on the live table policy reads inside a
// project table's acquire read as a plain error, so preparation failed the run
// ("checkpoint unusable") instead of retrying. The store's failure is kept
// (marked, not shown), the policy's own answers stay definite.
func TestLiveTablePolicyReadOutageIsRetried(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		fail    func(*policyReadFaultStore) *atomic.Bool
		message string
	}{
		{name: "the project", fail: func(s *policyReadFaultStore) *atomic.Bool { return &s.failProject }, message: "live table project is unavailable"},
		{name: "the domain policy", fail: func(s *policyReadFaultStore) *atomic.Bool { return &s.failPolicy }, message: "live table domain policy is unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, faults, d := policyFaultRunner(t)
			flag := tc.fail(faults)
			flag.Store(true)
			_, err := runner.projectLiveTableService().acquire(ctx, d.ProjectID, d.ID, "")
			if !errors.Is(err, errRunAdoptionStoreUnavailable) || !errors.Is(err, errPolicyReadOutage) || err.Error() != tc.message {
				t.Fatalf("acquire = %v; want a store outage keeping its cause behind %q", err, tc.message)
			}
			window, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			calls := 0
			err = retryRunAdoptionKeyAccess(window, func() error {
				calls++
				if calls == 2 {
					flag.Store(false)
				}
				rt, err := runner.projectLiveTableService().acquire(window, d.ProjectID, d.ID, "")
				if err == nil {
					runner.projectLiveTableService().release(rt)
				}
				return err
			})
			if err != nil || calls != 2 {
				t.Fatalf("acquire during the outage = %v after %d calls; want success on the second", err, calls)
			}
		})
	}
	t.Run("live tables disabled for the domain", func(t *testing.T) {
		runner, faults, d := policyFaultRunner(t)
		if _, ok, err := faults.SQLiteStore.UpdateDomainFeaturePolicyIfRevision(storage.DefaultDomainID, []string{"data.live_tables"}, "0"); err != nil || !ok {
			t.Fatalf("disable policy %v %v", ok, err)
		}
		calls := 0
		window, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err := retryRunAdoptionKeyAccess(window, func() error {
			calls++
			_, err := runner.projectLiveTableService().acquire(window, d.ProjectID, d.ID, "")
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "disabled for this domain") || runAdoptionStepRetryable(err) || calls != 1 {
			t.Fatalf("acquire = %v after %d calls; want the definite refusal, not retried", err, calls)
		}
	})
	t.Run("a missing project", func(t *testing.T) {
		runner, _, _ := policyFaultRunner(t)
		if err := runner.validateLiveTablePolicy("no-such-project"); err == nil || runAdoptionStepRetryable(err) {
			t.Fatalf("missing project = %v; want a definite answer", err)
		}
	})
}

// Adoption Medium 1 (pre-existing part): the live table output authorization
// read failures as denials. A store that cannot answer is a store outage; a
// missing or inactive actor, and a missing grant, stay definite.
func TestLiveTablePersistenceAuthorizationReadOutageIsRetried(t *testing.T) {
	t.Run("the initiating user", func(t *testing.T) {
		runner, faults, _ := policyFaultRunner(t)
		test := &ManagedTest{ID: "auth-user-run", ProjectID: storage.DefaultProjectID, StartedBySubject: "ops@example.test"}
		faults.failUser.Store(true)
		err := runner.authorizeLiveTablePersistence(test)
		if !errors.Is(err, errRunAdoptionStoreUnavailable) || err.Error() != "live table output actor is no longer active" {
			t.Fatalf("authorize with the user read failing = %v; want a store outage", err)
		}
		faults.failUser.Store(false)
		if err := runner.authorizeLiveTablePersistence(test); err == nil || runAdoptionStepRetryable(err) {
			t.Fatalf("authorize of a user that does not exist = %v; want a definite denial", err)
		}
	})
	t.Run("the initiating service account", func(t *testing.T) {
		runner, faults, _ := policyFaultRunner(t)
		test := &ManagedTest{ID: "auth-sa-run", ProjectID: storage.DefaultProjectID, StartedBySubject: "service-account:sa-missing"}
		faults.failAccount.Store(true)
		if err := runner.authorizeLiveTablePersistence(test); !errors.Is(err, errRunAdoptionStoreUnavailable) {
			t.Fatalf("authorize with the account read failing = %v; want a store outage", err)
		}
		faults.failAccount.Store(false)
		if err := runner.authorizeLiveTablePersistence(test); err == nil || runAdoptionStepRetryable(err) {
			t.Fatalf("authorize of a missing account = %v; want a definite denial", err)
		}
	})
	t.Run("a parent-scope grant", func(t *testing.T) {
		_, faults, _ := policyFaultRunner(t)
		user := &AuthenticatedUser{Subject: "viewer@example.test", LocalScopeBoundViewer: true}
		faults.failProject.Store(true)
		_, granted, err := userProjectRoleGrantSourceChecked(sqliteOverlay(faults), user, storage.DefaultProjectID, RoleEditor)
		if granted || !errors.Is(err, errPolicyReadOutage) {
			t.Fatalf("grant with the project read failing = %v %v; want no grant and the store's failure", granted, err)
		}
		if source, ok := userProjectRoleGrantSource(sqliteOverlay(faults), user, storage.DefaultProjectID, RoleEditor); ok || source != "" {
			t.Fatalf("unchecked grant = %q %v", source, ok)
		}
		if denial := liveTableCheckReadError("denied", err); !errors.Is(denial, errRunAdoptionStoreUnavailable) || denial.Error() != "denied" {
			t.Fatalf("classified = %v", denial)
		}
		faults.failProject.Store(false)
		_, granted, err = userProjectRoleGrantSourceChecked(sqliteOverlay(faults), user, "no-such-project", RoleEditor)
		if granted || err != nil {
			t.Fatalf("grant on a missing project = %v %v; want a definite no", granted, err)
		}
		if denial := liveTableCheckReadError("denied", sql.ErrNoRows); runAdoptionStepRetryable(denial) {
			t.Fatalf("a missing row reads as retryable: %v", denial)
		}
	})
	t.Run("the Entra authority", func(t *testing.T) {
		_, _, err := resolveEntraAuthority(context.Background(), AuthSettings{}, failingEntraAuthority{})
		var read entraAuthorityReadError
		if !errors.As(err, &read) || !errors.Is(err, errPolicyReadOutage) || err.Error() != errPolicyReadOutage.Error() {
			t.Fatalf("authority read = %v; want the store's failure, marked as a read", err)
		}
	})
}

type failingEntraAuthority struct{}

func (failingEntraAuthority) EntraAuthority(context.Context) (string, int64, error) {
	return "", 0, errPolicyReadOutage
}

// Adoption Medium 1: the actor states that end on their own were plain errors,
// so preparation failed the run. In the HA-20 same-process rotation, the ended
// term's actor of a project table is still pinned by a call waiting in it (up
// to the table's maximum wait, longer than the preparation window); the
// acquire under the new term ends that wait and succeeds within a retry.
func TestProjectLiveTableOfAnEndedTermDrainsWithinARetry(t *testing.T) {
	runner, store, d := newProjectTableFixture(t)
	ctx := context.Background()
	consumer := projectTableRun(t, runner, store, "waiting-consumer", d, "pop")
	binding := runner.liveBindingsForGroup(consumer.ID, "workers")[0]
	waited := make(chan error, 1)
	go func() {
		_, err := runner.liveClient(consumer.ID, "local/workers").Execute(ctx, binding.TableID,
			livetable.Request{ClientID: "worker", Sequence: 1, Operation: livetable.OpPop, Wait: 50 * time.Second})
		waited <- err
	}()
	// Waiting in the table (its waiter count, read under the table's lock)
	// also orders the call's own reads of the actor before the term change
	// below.
	waitFor(t, "the pop to wait in the actor", func() bool {
		runner.liveTablesMu.Lock()
		rt := runner.projectLiveTables[d.CurrentInstanceID]
		pinned := rt != nil && rt.pins > 0
		runner.liveTablesMu.Unlock()
		return pinned && rt.table.Stats().Waiters > 0
	})
	// The actor's term ends while the call waits in it, as an HA-20 rotation
	// of this process's term leaves it: the new term is the one acquire
	// captures, and the actor keeps the ended one.
	runner.liveTablesMu.Lock()
	rt := runner.projectLiveTables[d.CurrentInstanceID]
	ended := executionLeaseTerm{ownerID: rt.term.ownerID + "/ended", generation: rt.term.generation - 1}
	rt.term = ended
	runner.liveTablesMu.Unlock()
	if runner.projectLiveTableTermCurrent(ended) {
		t.Fatal("fixture: the ended term is current")
	}
	started := time.Now()
	window, cancel := context.WithTimeout(ctx, runAdoptionPrepBudget)
	defer cancel()
	var first error
	calls := 0
	err := retryRunAdoptionKeyAccess(window, func() error {
		calls++
		rt, err := runner.projectLiveTableService().acquire(window, d.ProjectID, d.ID, "")
		if calls == 1 {
			first = err
		}
		if err == nil {
			runner.projectLiveTableService().release(rt)
		}
		return err
	})
	if err != nil || calls < 2 || !errors.Is(first, errRunAdoptionLiveTableBusy) {
		t.Fatalf("acquire under the new term = %v after %d calls (first %v); want busy, then success", err, calls, first)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("the ended term's actor took %v to drain", elapsed)
	}
	select {
	case err := <-waited:
		if err == nil {
			t.Fatal("the ended term's wait answered successfully")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the ended term's wait did not end")
	}
	for _, busy := range []error{liveTableBusyError("project table prior owner is draining"), markedError{err: errors.New("live table controller memory budget is exhausted"), mark: errRunAdoptionLiveTableBusy}} {
		if !runAdoptionStepRetryable(busy) || errors.Is(busy, errRunAdoptionStoreUnavailable) {
			t.Fatalf("%v: retryable %v", busy, runAdoptionStepRetryable(busy))
		}
	}
}

// Adoption Medium 1: a caller whose term ended after it was captured never
// retires (nor ends the waits of) the current term's actor.
func TestProjectLiveTableCurrentActorIsNotRetiredForAnEndedTerm(t *testing.T) {
	runner, store, d := newProjectTableFixture(t)
	projectTableRun(t, runner, store, "current-reader", d, "pop")
	svc := runner.projectLiveTableService()
	runner.liveTablesMu.Lock()
	defer runner.liveTablesMu.Unlock()
	current := runner.projectLiveTables[d.CurrentInstanceID]
	if current == nil || !runner.projectLiveTableTermCurrent(current.term) {
		t.Fatal("fixture: no current actor")
	}
	if err := svc.retirePriorTermActorLocked(current); !errors.Is(err, storage.ErrLiveTableFenced) {
		t.Fatalf("retire the current actor = %v; want fenced", err)
	}
	select {
	case <-current.superseded:
		t.Fatal("the current actor's waits were ended")
	default:
	}
	if runner.projectLiveTables[d.CurrentInstanceID] != current || current.evicting {
		t.Fatal("the current actor was retired")
	}
}

// Adoption Medium 2: a deferred evacuation hold whose first write failed was
// retried with no "still wanted" check, and written STOPPING over a run a
// later pass of the term adopted meanwhile. It is dropped once the run has a
// runtime.
func TestDeferredEvacuationHoldIsNotWrittenOverAnAdoptedRun(t *testing.T) {
	f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
	faults := newStatusWriteFaultStore(f.store)
	f.tr.testStore = faults
	f.tr.holdDeferredRunEvacuation(f.test, f.term(), "controller failover could not prepare the run for adoption in time (deadline)")
	if !f.tr.runEvacuationHoldPending(f.test) {
		t.Fatal("no pending evacuation hold")
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	f.tr.mu.Lock()
	f.test.executionCtx, f.test.cancel = runCtx, cancelRun
	f.test.adoptedResume = &adoptedRunResume{}
	f.tr.mu.Unlock()
	faults.fail.Store(false)
	f.awaitHoldRetry(t)
	record, err := f.store.GetTest(f.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.tr.mu.Lock()
	status := f.test.Status
	f.test.executionCtx, f.test.cancel, f.test.adoptedResume = nil, nil, nil
	f.tr.mu.Unlock()
	if record.Status == "STOPPING" || status == "STOPPING" || f.tr.runEvacuationHoldPending(f.test) {
		t.Fatalf("the deferred hold was written over an adopted run: durable %s, in memory %s", record.Status, status)
	}
}

// Adoption Medium 2: Phase A left only runs with a pending Phase A hold to
// that hold; a run under its evacuation journal whose deferral hold is still
// being written was adopted by a later pass of the term. It is left to the
// hold, which is written once the store answers (no limbo).
func TestLaterPassLeavesARunWithAPendingEvacuationHoldToIt(t *testing.T) {
	f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
	faults := newStatusWriteFaultStore(f.store)
	f.tr.testStore = faults
	key := f.tr.continuityKeyWrapper
	f.tr.continuityKeyWrapper = scriptedKeyService{KeyWrapper: key,
		fail: map[string]error{f.test.ID: fmt.Errorf("%w: sealed by another key", keywrap.ErrUnwrapAuthentication)}}
	if err := f.tr.adoptOrphanedRuns(); err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if !f.tr.runEvacuationHoldPending(f.test) {
		t.Fatal("pass 1 registered no pending evacuation hold")
	}
	f.tr.continuityKeyWrapper = key // the key service is right again
	if err := f.tr.adoptOrphanedRuns(); err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	f.tr.mu.RLock()
	adopted := f.test.executionCtx != nil || f.test.adoptedResume != nil
	f.tr.mu.RUnlock()
	if adopted {
		t.Fatal("a later pass adopted a run whose evacuation hold is still being written")
	}
	faults.fail.Store(false)
	f.awaitHoldRetry(t)
	record, err := f.store.GetTest(f.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "STOPPING" || !strings.HasPrefix(record.Error, uncertainEvacuationReasonPrefix) {
		t.Fatalf("held run = %s %q; want the evacuation hold written", record.Status, record.Error)
	}
}

// recordWriteFaultStore also refuses the run's full record writes while fail
// is set.
type recordWriteFaultStore struct {
	*statusWriteFaultStore
	id string
}

func (s *recordWriteFaultStore) SaveTestWithRunMonitors(test *storage.TestRecord, leaseName, leaseOwner string, terminal bool) (bool, error) {
	if test.ID == s.id && s.fail.Load() {
		return false, errors.New("pq: injected record write failure")
	}
	return s.SQLiteStore.SaveTestWithRunMonitors(test, leaseName, leaseOwner, terminal)
}

func (s *recordWriteFaultStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if test.ID == s.id && s.fail.Load() {
		return false, errors.New("pq: injected record write failure")
	}
	return s.SQLiteStore.SaveTestIfLeaseHeld(test, leaseName, leaseOwnerID)
}

const pendingEvacuationDetail = "controller failover could not prepare the run for adoption in time (deadline)"

// Adoption Low 1: a stop or CI abort of a run whose evacuation hold was still
// pending took the ordinary path: it failed (400, or 409 for a CI abort), the
// status went back to RUNNING, and the hold was later written with no
// stopped-by actor. The stop writes the hold now with its actor, and, as for
// an already-held run, changes nothing else.
func TestStopOfARunWithAPendingEvacuationHold(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*TestRunner, string) error
	}{
		{name: "operator stop", stop: func(tr *TestRunner, id string) error {
			return tr.StopTestAsActor(id, testCreationActor{Type: "user", Subject: "ops@example.test"})
		}},
		{name: "CI abort", stop: func(tr *TestRunner, id string) error {
			return tr.AbortCIRunAsActor(id, "cancelled", testCreationActor{Type: "user", Subject: "ops@example.test"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
			faults := newStatusWriteFaultStore(f.store)
			f.tr.testStore = faults
			f.tr.holdDeferredRunEvacuation(f.test, f.term(), pendingEvacuationDetail)
			if err := tc.stop(f.tr, f.test.ID); err != nil {
				t.Fatalf("stop of a run with a pending evacuation hold = %v", err)
			}
			if f.tr.runEvacuationHoldPending(f.test) {
				t.Fatal("the hold is still pending after the stop wrote it")
			}
			record, err := f.store.GetTest(f.test.ID)
			if err != nil {
				t.Fatal(err)
			}
			if record.Status != "STOPPING" || !strings.HasPrefix(record.Error, uncertainEvacuationReasonPrefix) ||
				!strings.Contains(record.Error, pendingEvacuationDetail) || record.StoppedBySubject != "ops@example.test" {
				t.Fatalf("held run = %s %q stopped_by %q", record.Status, record.Error, record.StoppedBySubject)
			}
			f.tr.mu.RLock()
			held := interruptedEvacuationAwaitingProofLocked(f.test)
			f.tr.mu.RUnlock()
			if !held {
				t.Fatal("the run is not held in memory")
			}
			// A repeated stop is the held run's idempotent stop.
			if err := tc.stop(f.tr, f.test.ID); err != nil {
				t.Fatalf("repeated stop = %v", err)
			}
			faults.fail.Store(false)
			f.awaitHoldRetry(t)
			again, _ := f.store.GetTest(f.test.ID)
			if again.Error != record.Error || again.StoppedBySubject != record.StoppedBySubject {
				t.Fatalf("the hold changed after the stop: %q by %q", again.Error, again.StoppedBySubject)
			}
		})
	}
}

// Adoption Low 1: when the stop's own write fails, the stop answers a
// retryable 503 (with a generic body: Low 3), and the background retry writes
// the hold with the stop's actor once the store answers.
func TestStopOfARunWithAPendingEvacuationHoldWhoseWriteFails(t *testing.T) {
	f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
	faults := &recordWriteFaultStore{statusWriteFaultStore: newStatusWriteFaultStore(f.store), id: f.test.ID}
	f.tr.testStore = faults
	f.tr.holdDeferredRunEvacuation(f.test, f.term(), pendingEvacuationDetail)
	err := f.tr.StopTestAsActor(f.test.ID, testCreationActor{Type: "user", Subject: "ops@example.test"})
	if !errors.Is(err, errRunAdoptionHoldStopRetry) {
		t.Fatalf("stop with the hold write failing = %v; want retryable", err)
	}
	recorder := httptest.NewRecorder()
	writeStopError(recorder, err)
	body := recorder.Body.String()
	if recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("Retry-After") == "" ||
		strings.Contains(body, "injected") || strings.Contains(body, "pq:") || !strings.Contains(body, `"ref"`) || !strings.Contains(body, "run_stop_record_retry") {
		t.Fatalf("answered %d (Retry-After %q): %s", recorder.Code, recorder.Header().Get("Retry-After"), body)
	}
	f.tr.mu.RLock()
	status, actor := f.test.Status, f.test.StoppedBySubject
	f.tr.mu.RUnlock()
	if status == "STOPPING" || actor != "" {
		t.Fatalf("a failed stop changed the run in memory: %s by %q", status, actor)
	}
	faults.fail.Store(false)
	f.awaitHoldRetry(t)
	record, err := f.store.GetTest(f.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "STOPPING" || !strings.HasPrefix(record.Error, uncertainEvacuationReasonPrefix) || record.StoppedBySubject != "ops@example.test" {
		t.Fatalf("after the retry: %s %q stopped_by %q; want the hold with the stop's actor", record.Status, record.Error, record.StoppedBySubject)
	}
}

// Adoption Low 3: the CI abort route's 503 carried the store's error text,
// and the documented 503 did not mention a held run's stopped-by actor.
func TestRunStopRecordRetryAnswersAreGeneric(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeRunStopRecordRetry(recorder, "failed to abort CI run: ", fmt.Errorf("%w: persist stopped-by actor: %w", errRunAdoptionHoldStopRetry, errPolicyReadOutage))
	body := recorder.Body.String()
	if recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("Retry-After") == "" || strings.Contains(body, "pq:") ||
		!strings.Contains(body, "failed to abort CI run: ") || !strings.Contains(body, `"ref"`) {
		t.Fatalf("answered %d: %s", recorder.Code, body)
	}
	contract := inferredRouteContract{Responses: map[string]oasResponse{}}
	applyRunStopRetryContract(discoveredRoute{Method: http.MethodPost, Path: "/api/v1/ci/runs/{id}/abort"}, &contract)
	response := contract.Responses["503"]
	if !strings.Contains(response.Description, "stopped-by") || !strings.Contains(response.Headers["Retry-After"].Description, "stopped-by") {
		t.Fatalf("503 = %q / %q", response.Description, response.Headers["Retry-After"].Description)
	}
}
