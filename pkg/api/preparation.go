package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/compute"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

type preparationCapacityAssignment struct {
	authored *GeneratorAssignmentSettings
	resolved *GeneratorAssignmentSettings
}

// preparationAssignmentLocked excludes only the exact placement mutation made
// by capacity provisioning. A subsequent edit to any assignment field must
// still change the preparation revision. Both snapshots are immutable.
func preparationAssignmentLocked(test *ManagedTest) *GeneratorAssignmentSettings {
	if allocation := test.preparationCapacityAssignment; allocation != nil && reflect.DeepEqual(test.Assignment, allocation.resolved) {
		return cloneGeneratorAssignmentSettings(allocation.authored)
	}
	return cloneGeneratorAssignmentSettings(test.Assignment)
}

func preparationProjectEnabled(project string) bool {
	for _, p := range strings.Split(os.Getenv("APEXLOAD_PREPARATION_PROJECTS"), ",") {
		if strings.TrimSpace(p) == project && project != "" {
			return true
		}
	}
	return false
}

func (tr *TestRunner) preparationRevision(id string) (string, error) {
	if err := tr.validateRetiredExecution(id, ""); err != nil {
		return "", err
	}
	fingerprint, err := tr.scriptShakeoutExecutableFingerprint(id)
	if err != nil {
		return "", err
	}
	tr.mu.RLock()
	test := tr.tests[id]
	if test == nil {
		tr.mu.RUnlock()
		return "", errors.New("test not found")
	}
	project, scenario := test.ProjectID, test.ScenarioID
	override := cloneMonitorBindings(test.MonitorBindings)
	snapshot := struct {
		Goals       *GoalConfig
		Script      string
		Duration    string
		VUsers      int
		Assignment  *GeneratorAssignmentSettings
		Bindings    *storage.MonitorBindings
		Sources     []storage.MonitorSource
		Connections []int64
		Override    *storage.MonitorBindings
	}{Script: fingerprint.EvidenceSHA256, Duration: test.DurationStr, Assignment: preparationAssignmentLocked(test), Override: override}
	// Calibration measures while the run initializes: it writes receipts,
	// may raise the starting VUsers and paces scripts. Those are the run's
	// output, so the revision is taken on the inputs as they stood before
	// it; hashing its output failed every prepared run that calibrated.
	_, authoredGoals, authoredVUsers := preCalibrationInputsLocked(test)
	snapshot.Goals, snapshot.VUsers = cloneGoalConfig(authoredGoals), authoredVUsers
	tr.mu.RUnlock()
	if store, ok := tr.testStore.(storage.RunMonitorStore); ok {
		if override != nil {
			snapshot.Bindings = override
		} else if scenario != "" {
			snapshot.Bindings, err = store.GetMonitorBindings(project, scenario)
		} else {
			snapshot.Bindings = &storage.MonitorBindings{Sources: []storage.MonitorBinding{}}
		}
		if err != nil {
			return "", admissionStoreUnavailable("load monitor bindings", err)
		}
		sources, err := store.ListMonitorSources(project)
		if err != nil {
			return "", admissionStoreUnavailable("load monitor sources", err)
		}
		for _, source := range sources {
			for _, binding := range snapshot.Bindings.Sources {
				if binding.SourceID == source.ID {
					snapshot.Sources = append(snapshot.Sources, source)
					if source.Pack == "elastic" {
						if connections, ok := tr.testStore.(storage.ELKConnectionStore); ok {
							c, e := connections.GetELKConnection(source.ConnectionID)
							if e != nil {
								return "", admissionStoreUnavailable("load Elastic connection", e)
							}
							snapshot.Connections = append(snapshot.Connections, c.Revision)
						}
					}
					if source.Pack == monitorprovider.PackPrometheusQuery {
						if connections, ok := tr.testStore.(storage.PrometheusConnectionStore); ok {
							c, e := connections.GetPrometheusConnection(source.ConnectionID)
							if e != nil {
								return "", admissionStoreUnavailable("load Prometheus connection", e)
							}
							snapshot.Connections = append(snapshot.Connections, c.Revision)
						}
					}
					if source.Pack == monitorprovider.PackDynatrace {
						if connections, ok := tr.testStore.(storage.DynatraceConnectionStore); ok {
							c, e := connections.GetDynatraceConnection(source.ConnectionID)
							if e != nil {
								return "", admissionStoreUnavailable("load Dynatrace connection", e)
							}
							snapshot.Connections = append(snapshot.Connections, c.Revision)
						}
					}
					break
				}
			}
		}
	}
	body, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func (s *Server) handlePreparation(w http.ResponseWriter, r *http.Request) {
	project, status, message := resolveTestProjectID(r, s.store)
	if status != 0 {
		writeError(w, status, message)
		return
	}
	// Disabling new preparations must not strand an existing reservation or
	// hide its audit history. Read and cancellation keep their ordinary RBAC.
	if r.Method == http.MethodPost && !preparationProjectEnabled(project) {
		writeError(w, 409, "preparation is not enabled for this project")
		return
	}
	store, ok := s.store.(storage.PreparationStore)
	if !ok {
		writeError(w, 501, "durable preparation unavailable")
		return
	}
	id := r.PathValue("id")
	if r.Method == http.MethodGet {
		p, err := store.LatestPreparation(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 200, map[string]any{"state": "none"})
			return
		}
		if err != nil {
			writePreparationReadFailure(w, id, err)
			return
		}
		writeJSON(w, 200, safePreparation(p))
		return
	}
	if !s.requireExecutionLeader(w) {
		return
	}
	if s.runner != nil && s.runner.runnerExecutionSlot() != 0 {
		writeOwnerSlotMismatchConflict(w, "test preparations require primary execution slot 0")
		return
	}
	if r.Method == http.MethodDelete {
		p, err := store.LatestPreparation(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, 404, "preparation not found")
			return
		}
		if err != nil {
			writePreparationReadFailure(w, id, err)
			return
		}
		if p.State == "cancelled" || p.State == "expired" || p.State == "failed" {
			writeJSON(w, 200, safePreparation(p))
			return
		}
		next, err := store.TransitionPreparation(p.ID, p.State, "cancelled", p.Revision, p.OwnerFence, nil)
		if err != nil {
			if preparationStoreFailureTransient(err) {
				writePreparationStoreUnavailable(w, id, "cannot cancel preparation", err)
				return
			}
			writeError(w, 409, err.Error())
			return
		}
		s.runner.cancelPreparationExecution(id, p.ID)
		s.recordAuditEvent(r, "test.preparation.cancel", "success", "test", id, project, nil)
		writeJSON(w, 200, safePreparation(next))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req struct {
		Capacity         compute.CapacityPolicy `json:"capacity"`
		TTLSeconds       int                    `json:"ttl_seconds"`
		ExpectedRevision string                 `json:"expected_revision"`
		PreparationID    string                 `json:"preparation_id"`
		Revision         int64                  `json:"revision"`
	}
	if !decodeOptionalJSONBodyAllowingUnknownFields(w, r, &req) {
		return
	}
	if err := req.Capacity.Validate(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if req.TTLSeconds == 0 {
		req.TTLSeconds = 1800
	}
	if req.TTLSeconds < 300 || req.TTLSeconds > 14400 {
		writeError(w, 400, "preparation TTL must be 300-14400 seconds")
		return
	}
	s.runner.mu.RLock()
	test := s.runner.tests[id]
	if test == nil {
		s.runner.mu.RUnlock()
		writeError(w, 404, "test not found")
		return
	}
	ps := managedTestEffectivePlacementState(test)
	if test.executionSlot != 0 || ps == "granted" {
		s.runner.mu.RUnlock()
		writeError(w, http.StatusConflict, "test preparations require primary execution slot 0 in unbound placement")
		return
	}
	assignment := cloneGeneratorAssignmentSettings(test.Assignment)
	unsupported := test.ScriptShakeout
	for _, group := range test.groupSpecs {
		if group.Script != nil && group.Script.Protocol == "java_vuser" {
			unsupported = true
		}
	}
	s.runner.mu.RUnlock()
	if assignment != nil && strings.TrimSpace(assignment.PoolID) != "" && s.store != nil {
		if pool, loadErr := s.store.GetFleetPool(strings.TrimSpace(assignment.PoolID)); loadErr == nil && pool != nil && pool.ExecutionSlot != 0 {
			writeError(w, http.StatusConflict, "test preparations require a primary-slot (slot 0) fleet pool")
			return
		}
	}
	if err := s.runner.validateRetiredExecution(id, req.PreparationID); err != nil {
		if startAdmissionTemporarilyUnavailable(err) {
			writeStartAdmissionTemporarilyUnavailable(w, id, err)
			return
		}
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if req.PreparationID == "" && req.Capacity.Selection == "ephemeral" {
		if assignment == nil || assignment.PoolID == "" || s.capacityBackends == nil {
			writeError(w, 422, "ephemeral preparation requires a supported capacity pool")
			return
		}
		pool, loadErr := s.store.GetFleetPool(assignment.PoolID)
		if loadErr != nil {
			if err := admissionStoreUnavailable("load capacity pool", loadErr); startAdmissionTemporarilyUnavailable(err) {
				writeStartAdmissionTemporarilyUnavailable(w, id, err)
				return
			}
			writeError(w, 422, "capacity pool unavailable")
			return
		}
		if domainErr := s.runner.validateFleetPoolForProject(pool, test.ProjectID); domainErr != nil {
			writeError(w, 403, domainErr.Error())
			return
		}
		backend, _, backendErr := s.capacityBackends.BackendForPool(r.Context(), pool)
		if backendErr != nil {
			writeError(w, 422, "target cannot provision preparation-owned ephemeral capacity")
			return
		}
		if _, policyErr := req.Capacity.SpotCount(max(1, pool.DesiredSize, pool.MinSize), backend.Describe()); policyErr != nil {
			writeError(w, 422, policyErr.Error())
			return
		}
	}
	if unsupported {
		writeError(w, 422, "this runtime or shakeout policy cannot currently guarantee traffic-free preparation")
		return
	}
	if err := s.runner.validateStartSecretRequirements(id); err != nil {
		// A secret requirement Start would retry (a missing secret, a
		// provider outage) gets Start's answer.
		if startAdmissionTemporarilyUnavailable(err) {
			writeStartAdmissionTemporarilyUnavailable(w, id, err)
			return
		}
		writeError(w, 409, err.Error())
		return
	}
	revision, err := s.runner.preparationRevision(id)
	if err != nil {
		if startAdmissionTemporarilyUnavailable(err) {
			writeStartAdmissionTemporarilyUnavailable(w, id, err)
			return
		}
		writeError(w, 409, err.Error())
		return
	}
	if req.ExpectedRevision != "" && req.ExpectedRevision != revision {
		writeError(w, 409, "execution revision changed")
		return
	}
	term, err := s.runner.captureExecutionLeaseTerm()
	if err != nil {
		// The leader gate above passed: the term ended since (a rotation, an
		// idle term release, a lost lease), which a retry resolves.
		writeExecutionTermEnded(w, s.runner.leadership, id)
		return
	}
	if req.PreparationID != "" {
		p, err := store.GetPreparation(req.PreparationID)
		if err := admissionStoreUnavailable("load preparation", err); startAdmissionTemporarilyUnavailable(err) {
			writeStartAdmissionTemporarilyUnavailable(w, id, err)
			return
		}
		// A retry of a renewal whose commit succeeded but whose answer was
		// lost finds the row one revision on: it is answered as that renewal.
		replay := err == nil && preparationRenewalReplayed(p, req.Revision, time.Duration(req.TTLSeconds)*time.Second, time.Now())
		if err != nil || p.TestID != id || p.ExecutionRevision != revision || p.OwnerFence != term.ownerID || p.State != "ready" || (req.Revision != p.Revision && !replay) || !s.runner.preparationReservationValid(id, p) {
			writeError(w, 409, "preparation changed or lost its reservation")
			return
		}
		if err = s.runner.validatePreparedMonitorReadiness(id); err != nil {
			if startAdmissionTemporarilyUnavailable(err) {
				writeStartAdmissionTemporarilyUnavailable(w, id, err)
				return
			}
			writeError(w, 409, err.Error())
			return
		}
		if replay {
			s.recordAuditEvent(r, "test.preparation.renew", "success", "test", id, project, map[string]any{"replayed": true})
			writeJSON(w, 200, safePreparation(p))
			return
		}
		next, err := store.RenewPreparation(p.ID, p.Revision, p.OwnerFence, time.Duration(req.TTLSeconds)*time.Second)
		if err != nil {
			if err := admissionStoreUnavailable("renew preparation", err); startAdmissionTemporarilyUnavailable(err) {
				writeStartAdmissionTemporarilyUnavailable(w, id, err)
				return
			}
			writeError(w, 409, err.Error())
			return
		}
		s.recordAuditEvent(r, "test.preparation.renew", "success", "test", id, project, nil)
		writeJSON(w, 200, safePreparation(next))
		return
	}
	now := time.Now().UTC()
	key := r.Header.Get("Idempotency-Key")
	replay := false
	if key != "" {
		if lookup, ok := s.store.(interface {
			PreparationIdempotencyKeyUsed(string, string) (bool, error)
		}); ok {
			used, err := lookup.PreparationIdempotencyKeyUsed(id, key)
			if err != nil {
				// The lookup answers only "used" or a storage failure.
				writeStartAdmissionTemporarilyUnavailable(w, id, admissionStoreUnavailable("look up the Idempotency-Key", err))
				return
			}
			replay = used
		}
	} else {
		key = uuid.NewString()
	}
	// A prepare-only start places the test on generators; refuse a new one,
	// test unchanged, while none accepts this term (HA-20). A replay of an
	// existing preparation is answered from that preparation below.
	if !replay {
		if err := s.runner.startGeneratorAvailabilityError(); err != nil {
			writeNoUsableGenerator(w, id, err)
			return
		}
	}
	create := func() (*storage.Preparation, error) {
		return store.CreatePreparation(storage.Preparation{Capacity: req.Capacity, ID: uuid.NewString(), TestID: id, ProjectID: project, ExecutionRevision: revision, IdempotencyKey: key, OwnerFence: term.ownerID, CreatedAt: now, ExpiresAt: now.Add(time.Duration(req.TTLSeconds) * time.Second)})
	}
	discarder, canDiscard := store.(interface {
		DiscardPreparation(string, int64, string, string) (bool, error)
	})
	// termEnded reports whether this request's term has ended locally.
	termEnded := func() bool {
		if term.ownerID == "" {
			return false
		}
		current, err := s.runner.captureExecutionLeaseTerm()
		return err != nil || current != term
	}
	// discard deletes an unbound preparation that never prepared anything,
	// fenced by this request's term: only while this controller still leads
	// under exactly that term (checked here and again in the store's
	// transaction), so a replica that captured an older term never discards
	// the live leader's preparation (review round 3, M1). It answers
	// errExecutionTermChangedMidRequest when it did not discard because that
	// term has ended, which a retry under the next term resolves.
	discard := func(p *storage.Preparation) (bool, error) {
		if !canDiscard {
			return false, nil
		}
		if termEnded() {
			return false, errExecutionTermChangedMidRequest
		}
		discarded, err := discarder.DiscardPreparation(p.ID, p.Revision, p.OwnerFence, term.ownerID)
		if err == nil && !discarded && termEnded() {
			// The store's own fence refused it: the term ended meanwhile.
			return false, errExecutionTermChangedMidRequest
		}
		return discarded, err
	}
	if !replay && canDiscard && term.ownerID != "" {
		// A preparation an ended execution term left preparing (its
		// prepare-only start was refused when that term ended, so its own
		// discard and failed transition were refused by the ended term's
		// fence, or the controller restarted) could never prepare or be
		// cancelled, and would refuse this new one as open until its TTL.
		// Discard it, as the replay branch below does: fenced by this request's
		// term, so only while the lease still names it and only a preparation
		// of another owner fence (never one live under the current term), and
		// only when no run of this controller is bound to it.
		var open *storage.Preparation
		err := sql.ErrNoRows
		if finder, ok := store.(interface {
			OpenPreparation(string) (*storage.Preparation, error)
		}); ok {
			open, err = finder.OpenPreparation(id)
		}
		switch {
		case err == nil && open.State == "preparing" && open.OwnerFence != "" && open.OwnerFence != term.ownerID && !s.runner.preparationBound(id, open.ID):
			// Not discarded without an error: it changed meanwhile, and the
			// create below answers.
			if _, err := discard(open); errors.Is(err, errExecutionTermChangedMidRequest) {
				writeExecutionTermEnded(w, s.runner.leadership, id)
				return
			} else if err != nil {
				writeStartAdmissionTemporarilyUnavailable(w, id, admissionStoreUnavailable("discard the ended term's preparation", err))
				return
			}
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			writeStartAdmissionTemporarilyUnavailable(w, id, admissionStoreUnavailable("load the open preparation", err))
			return
		}
	}
	p, err := create()
	if err != nil {
		writePreparationCreateRefusal(w, s.runner.leadership, id, err)
		return
	}
	if replay && canDiscard && p.State == "preparing" && p.OwnerFence != term.ownerID && !s.runner.preparationBound(id, p.ID) {
		// A replay of a preparation an ended execution term left unbound
		// (a refusal or restart before the term rotated): every transition
		// of it is fenced by that term, so it could never prepare or be
		// cancelled. Discard it and answer the replay with a preparation of
		// the current term.
		discarded, err := discard(p)
		if errors.Is(err, errExecutionTermChangedMidRequest) {
			writeExecutionTermEnded(w, s.runner.leadership, id)
			return
		}
		if err != nil {
			// The discard answers "not discarded" for every other refusal; an
			// error is a storage failure.
			writeStartAdmissionTemporarilyUnavailable(w, id, admissionStoreUnavailable("discard the ended term's preparation", err))
			return
		}
		if !discarded {
			writeError(w, 409, "the preparation belongs to another execution term")
			return
		}
		if err := s.runner.startGeneratorAvailabilityError(); err != nil {
			writeNoUsableGenerator(w, id, err)
			return
		}
		if p, err = create(); err != nil {
			writePreparationCreateRefusal(w, s.runner.leadership, id, err)
			return
		}
	}
	s.runner.mu.Lock()
	test = s.runner.tests[id]
	already := test != nil && test.preparationID == p.ID
	// Bind only a run that has not started: an ordinary start that won the
	// race while the preparation committed must not inherit it.
	startable := test != nil && (test.Status == "QUEUED" || test.Status == "PENDING")
	if !already && p.State == "preparing" && startable {
		test.preparationID = p.ID
	}
	s.runner.mu.Unlock()
	if !already && p.State == "preparing" && !startable {
		_, _ = store.TransitionPreparation(p.ID, "preparing", "failed", p.Revision, p.OwnerFence, nil)
		writeError(w, 409, "test started before its preparation could be bound")
		return
	}
	if !already && p.State == "preparing" {
		// This request starts the prepare-only run (a new preparation, or a
		// replay of one no run is bound to, as after a restart): refuse it,
		// test unchanged, while no generator accepts this term (HA-20). The
		// preparation never prepared anything, so it is discarded: it must
		// not block another preparation of the test or hold monitor
		// references until its TTL, and the client's retry with the same
		// Idempotency-Key (Retry-After) then creates a fresh one under the
		// term current at that time.
		if err := s.runner.startGeneratorAvailabilityError(); err != nil {
			s.runner.mu.Lock()
			if test != nil && test.preparationID == p.ID && (test.Status == "QUEUED" || test.Status == "PENDING") {
				test.preparationID = ""
			}
			s.runner.mu.Unlock()
			if discarded, _ := discard(p); !discarded {
				_, _ = store.TransitionPreparation(p.ID, "preparing", "failed", p.Revision, p.OwnerFence, nil)
			}
			writeNoUsableGenerator(w, id, err)
			return
		}
		actorType, actorSubject, actorName := s.resolveAuditActor(r)
		opts := StartTestOptions{prepareOnly: true, actor: testCreationActor{Type: actorType, Subject: actorSubject, DisplayName: actorName}}
		if err = s.runner.startTestWithOptionsAndExpectedTerm(id, opts, &term); err != nil {
			s.runner.mu.Lock()
			if test != nil && test.preparationID == p.ID && (test.Status == "QUEUED" || test.Status == "PENDING") {
				test.preparationID = ""
			}
			s.runner.mu.Unlock()
			// A start refused for a passing reason left the test unchanged
			// and startable, and the preparation never prepared anything:
			// discard it, as for the gate above, so the client's retry with
			// the same Idempotency-Key (Retry-After) gets a fresh one. Its
			// answer is the start handler's for the same refusal.
			noGenerator := errors.Is(err, errNoUsableGenerator)
			// The term this request captured ended while the start was
			// evaluated: the start admitted nothing, so it is answered like
			// the passing refusals. The discard and the failed transition
			// are both fenced by that ended term, so the preparation stays
			// preparing under it; the next Prepare under the term current
			// then (the retry with the same key, or one with another or no
			// key) discards it.
			termChanged := errors.Is(err, errNotExecutionLeader)
			if noGenerator || termChanged || startAdmissionTemporarilyUnavailable(err) {
				if discarded, _ := discard(p); !discarded {
					_, _ = store.TransitionPreparation(p.ID, "preparing", "failed", p.Revision, p.OwnerFence, nil)
				}
				if termChanged && !noGenerator && !startAdmissionTemporarilyUnavailable(err) {
					writeExecutionTermEnded(w, s.runner.leadership, id)
				} else if noGenerator {
					// Answer with the gate's own refusal, not the admission
					// annotation a start write may have joined to it.
					var generatorErr *noUsableGeneratorError
					var answer error = errNoUsableGenerator
					if errors.As(err, &generatorErr) {
						answer = generatorErr
					}
					writeNoUsableGenerator(w, id, answer)
				} else {
					writeStartAdmissionTemporarilyUnavailable(w, id, err)
				}
				return
			}
			_, _ = store.TransitionPreparation(p.ID, "preparing", "failed", p.Revision, p.OwnerFence, nil)
			writeError(w, 409, err.Error())
			return
		}
		go s.runner.watchPreparation(p.ID, id)
	}
	s.recordAuditEvent(r, "test.preparation.create", "started", "test", id, project, map[string]any{"preparation_id": p.ID, "execution_revision": revision})
	writeJSON(w, 202, safePreparation(p))
}

// preparationRenewalReplayWindow bounds how long after a renewal committed a
// retry of it (same revision, same TTL) is answered as that renewal: long
// enough for a client retrying a lost answer, short enough that a client
// renewing much later from a stale read gets 409 and reads the preparation
// again.
const preparationRenewalReplayWindow = time.Minute

// preparationRenewalReplayed reports whether p, read for a renewal of
// revision with ttl, is the outcome of exactly that renewal, committed with
// its answer lost: p is ready one revision on, with the requested TTL, its
// last transition was a renewal and it was renewed within
// preparationRenewalReplayWindow of now. Only two transitions leave a row
// ready: the ready transition, which sets the expiry to ReadyAt plus the TTL
// exactly, and a renewal of a ready row, which moves it later. The caller
// checks the test, execution revision, owner and reservation as for a
// renewal.
func preparationRenewalReplayed(p *storage.Preparation, revision int64, ttl time.Duration, now time.Time) bool {
	if p == nil || p.State != "ready" || revision <= 0 || p.Revision != revision+1 || ttl <= 0 ||
		time.Duration(p.TTLSeconds)*time.Second != ttl || p.ReadyAt.IsZero() || p.ExpiresAt.IsZero() {
		return false
	}
	renewedAt := p.ExpiresAt.Add(-ttl)
	if !renewedAt.After(p.ReadyAt) {
		return false
	}
	age := now.Sub(renewedAt)
	return age >= -preparationRenewalReplayWindow && age <= preparationRenewalReplayWindow
}

// writePreparationCreateRefusal answers a CreatePreparation that failed:
// its deterministic refusals (a conflicting or invalid preparation, a run
// that is not queued, a missing test or project) keep their 409, and a
// storage failure is answered as a retryable start admission (503), with
// nothing created. A refusal because the execution lease no longer names the
// request's term (it ended after the request captured it) is no conflict of
// the preparation: writeExecutionTermEnded answers it.
func writePreparationCreateRefusal(w http.ResponseWriter, leadership *executionLeadership, testID string, err error) {
	if errors.Is(err, storage.ErrPreparationOwnerFenceNotHeld) {
		writeExecutionTermEnded(w, leadership, testID)
		return
	}
	if marked := admissionStoreUnavailable("create preparation", err); startAdmissionTemporarilyUnavailable(marked) {
		writeStartAdmissionTemporarilyUnavailable(w, testID, marked)
		return
	}
	writeError(w, http.StatusConflict, err.Error())
}

// preparationStoreFailureTransient reports whether err, from a preparation
// store call, is a storage failure that may pass rather than one of the
// store's deterministic answers.
func preparationStoreFailureTransient(err error) bool {
	return err != nil && startAdmissionTemporarilyUnavailable(admissionStoreUnavailable("preparation store", err))
}

// writePreparationReadFailure answers a failed read of a test's latest
// preparation: a storage failure that may pass is retryable (503
// preparation_store_unavailable); a deterministic answer (a record that
// cannot be decoded) is not, so it is a 500 with its cause logged.
func writePreparationReadFailure(w http.ResponseWriter, testID string, err error) {
	if !preparationStoreFailureTransient(err) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writePreparationStoreUnavailable(w, testID, "cannot read preparation", err)
}

// writePreparationStoreUnavailable answers a read or cancellation of a
// preparation that failed in storage: 503 with Retry-After, the cause hidden
// from the client and logged under the ref.
func writePreparationStoreUnavailable(w http.ResponseWriter, testID, message string, err error) {
	w.Header().Set("Retry-After", "1")
	ref := logServerError(w, http.StatusServiceUnavailable, err, "code", "preparation_store_unavailable", "test_id", testID)
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error":   message,
		"code":    "preparation_store_unavailable",
		"test_id": testID,
		"ref":     ref,
	})
}

// preparedRunGeneratorLapse reports why a prepared run waiting for its
// consume can no longer start: an HA-20 rotation asked it to give way
// (preparedWaitAbort), or a generator its placement uses let the term's
// generation lapse. nil while the placement is still usable. A closed start
// gate alone does not fail it: that can be transient (a keeper pass that
// timed out), and the placement may still hold.
func (tr *TestRunner) preparedRunGeneratorLapse(test *ManagedTest) error {
	tr.mu.RLock()
	abort := test.preparedWaitAbort
	tr.mu.RUnlock()
	if abort != "" {
		return errors.New(abort)
	}
	backend, ok := tr.resolveBackend(test).(*distributedExecutionBackend)
	if !ok {
		return nil
	}
	generation, owner, _, err := tr.generatorExecutionClaim()
	if err != nil || generation == 0 {
		return nil
	}
	lapsed := backend.lapsedGeneratorTargets(generation, owner)
	if len(lapsed) == 0 {
		return nil
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	for _, shard := range test.GeneratorShards {
		if _, gone := lapsed[shard.Target]; gone {
			return fmt.Errorf("prepared run cannot start: load generator %s let execution generation %d lapse", shard.Target, generation)
		}
	}
	return nil
}

// preparationBound reports whether preparation preparationID is bound to the
// in-memory run of test testID.
func (tr *TestRunner) preparationBound(testID, preparationID string) bool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[testID]
	return test != nil && test.preparationID == preparationID
}

// errPreparationCapacityUnavailable refuses a prepare-only start that quota
// would queue: preparation reserves capacity at once and leaves the run QUEUED.
var errPreparationCapacityUnavailable = errors.New("preparation could not reserve capacity now; the run remains queued")

// failBoundPreparation fails the preparation bound to a run whose prepare-only
// start cannot continue, and reports whether one was bound.
func (tr *TestRunner) failBoundPreparation(test *ManagedTest) bool {
	tr.mu.RLock()
	preparationID := test.preparationID
	tr.mu.RUnlock()
	if preparationID == "" {
		return false
	}
	if store, ok := tr.testStore.(storage.PreparationStore); ok {
		if p, err := store.GetPreparation(preparationID); err == nil && (p.State == "preparing" || p.State == "ready") {
			_, _ = tr.transitionPreparation(p.ID, p.State, "failed", p.Revision, p.OwnerFence, nil)
		}
	}
	return true
}

// errPreparationAbortedTermRotation refuses the consume of a preparation
// whose prepared run an HA-20 term rotation asked to give way: the run and
// its preparation are failed, so the consume can never succeed. A new
// preparation can be created.
var errPreparationAbortedTermRotation = errors.New("preparation aborted: the execution term rotated after a load generator lapse; create a new preparation")

// errPreparationInProgress refuses an ordinary start of a run whose
// preparation is still claiming it.
var errPreparationInProgress = errors.New("test has a preparation in progress; start it with its preparation_id or wait for the preparation to finish")

// awaitPreparedStart is placed after immutable staging/reservation but before
// any runtime preflight, protocol initialization, probe, or execution commit.
func (tr *TestRunner) awaitPreparedStart(test *ManagedTest) error {
	if test.preparationID == "" {
		return tr.validatePreparedMonitorReadiness(test.ID)
	}
	defer func() {
		tr.mu.Lock()
		test.preparationPeerCheck = nil
		tr.mu.Unlock()
	}()
	store, ok := tr.testStore.(storage.PreparationStore)
	if !ok {
		return errors.New("preparation storage unavailable")
	}
	p, err := store.GetPreparation(test.preparationID)
	if err != nil {
		return err
	}
	if p.State != "preparing" {
		return storage.ErrPreparationConflict
	}
	tr.mu.RLock()
	ctx := test.executionCtx
	allocation, err := json.Marshal(test.GeneratorShards)
	tr.mu.RUnlock()
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if current, err := tr.preparationRevision(test.ID); err != nil || current != p.ExecutionRevision {
		_, _ = tr.transitionPreparation(p.ID, "preparing", "failed", p.Revision, p.OwnerFence, nil)
		return errors.New("execution revision changed while preparing")
	}
	if err := tr.validatePreparedMonitorReadiness(test.ID); err != nil {
		return err
	}
	if !tr.preparationReservationValid(test.ID, p) {
		return errors.New("prepared reservation unavailable before readiness")
	}
	p, err = tr.transitionPreparation(p.ID, "preparing", "ready", p.Revision, p.OwnerFence, allocation)
	if err != nil {
		return err
	}
	tr.mu.Lock()
	test.preparedWaiting = true
	tr.mu.Unlock()
	defer func() {
		tr.mu.Lock()
		test.preparedWaiting = false
		test.preparedWaitAbort = ""
		tr.mu.Unlock()
	}()
	poll := 250 * time.Millisecond
	if tr.preparedReadyPollInterval > 0 {
		poll = tr.preparedReadyPollInterval
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	// expiresAt is the expiry the latest read of the preparation showed.
	expiresAt := p.ExpiresAt
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			current, err := store.GetPreparation(p.ID)
			if err != nil {
				if endErr := tr.preparedReadyReadFailure(test, err, expiresAt, time.Now()); endErr != nil {
					return endErr
				}
				continue
			}
			expiresAt = current.ExpiresAt
			if !tr.isPrimaryExecutionLeader() {
				return errNotExecutionLeader
			}
			if current.State == "consumed" {
				return nil
			}
			if current.State != "ready" {
				return fmt.Errorf("preparation %s", current.State)
			}
			// endReady ends the wait with the preparation moved to state. A
			// consume that committed after this tick's read wins: the
			// transition then fails, the latest row says consumed, and the
			// run goes on.
			endReady := func(state string, cause error) error {
				if _, err := tr.transitionPreparation(current.ID, "ready", state, current.Revision, current.OwnerFence, nil); err != nil {
					if latest, getErr := store.GetPreparation(current.ID); getErr == nil && latest.State == "consumed" {
						return nil
					}
				}
				return cause
			}
			if !current.ExpiresAt.After(time.Now()) {
				return endReady("expired", errors.New("preparation expired"))
			}
			if lapseErr := tr.preparedRunGeneratorLapse(test); lapseErr != nil {
				// The prepared placement is gone (its generators let this
				// term's generation lapse), or a rotation asked the run to
				// give way. Waiting would only keep the run INITIALIZING,
				// which blocks the HA-20 term rotation (and so keeps the
				// start gate closed) for the rest of the TTL.
				return endReady("failed", lapseErr)
			}
		}
	}
}

// preparedReadyReadFailure decides what the ready loop of test does when a
// read of its preparation failed with err: nil keeps waiting (the next tick
// reads it again), anything else ends the wait with that error. A
// deterministic store answer ends it. A storage failure says nothing about
// the preparation, so it keeps waiting, but not past expiresAt, the expiry
// the latest successful read showed (the wait still ends on time; the row
// cannot be moved to expired meanwhile), nor once this replica stopped
// leading, nor when the run must give way (preparedRunGeneratorLapse: an
// HA-20 rotation is not held up by a store that fails some reads). Ended so,
// the preparation is not moved; the run's end fails it (LatestPreparation).
func (tr *TestRunner) preparedReadyReadFailure(test *ManagedTest, err error, expiresAt, now time.Time) error {
	if !preparationStoreFailureTransient(err) {
		return err
	}
	if !tr.isPrimaryExecutionLeader() {
		return errNotExecutionLeader
	}
	if lapseErr := tr.preparedRunGeneratorLapse(test); lapseErr != nil {
		return lapseErr
	}
	if !expiresAt.After(now) {
		// The cause stays out of the run's error, as storage failures do.
		slog.Warn("prepared run ends: its preparation expired while it could not be read", "error", err)
		return errPreparationExpiredUnread
	}
	return nil
}

// errPreparationExpiredUnread ends a prepared run's wait whose preparation
// reached its expiry while every read of it failed in storage.
var errPreparationExpiredUnread = errors.New("preparation expired while it could not be read")

func (tr *TestRunner) consumePreparation(id string, opts StartTestOptions) error {
	if err := tr.validateRetiredExecution(id, opts.PreparationID); err != nil {
		return err
	}
	if !tr.isPrimaryExecutionLeader() {
		return errNotExecutionLeader
	}
	store, ok := tr.testStore.(storage.PreparationStore)
	if !ok {
		return errors.New("preparation storage unavailable")
	}
	p, err := store.GetPreparation(opts.PreparationID)
	if err != nil {
		return err
	}
	if p.TestID != id || !preparationProjectEnabled(p.ProjectID) || p.State != "ready" || opts.ExpectedPreparationRevision == "" || opts.ExpectedPreparationRevision != p.ExecutionRevision {
		return storage.ErrPreparationConflict
	}
	if !tr.preparationReservationValid(id, p) {
		return errors.New("preparation lost its execution reservation or controller ownership")
	}
	if err = tr.validateStartSecretRequirements(id); err != nil {
		return err
	}
	if err = tr.validatePreparedMonitorReadiness(id); err != nil {
		return err
	}
	revision, err := tr.preparationRevision(id)
	if err != nil {
		return err
	}
	if revision != p.ExecutionRevision {
		_, _ = tr.transitionPreparation(p.ID, "ready", "failed", p.Revision, p.OwnerFence, nil)
		return errors.New("prepared execution revision changed")
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	test := tr.tests[id]
	if test == nil || test.Status != "INITIALIZING" || test.preparationID != p.ID || test.executionFence != p.OwnerFence || test.executionCtx == nil || test.executionCtx.Err() != nil || !preparationAllocationMatches(test, p) {
		return storage.ErrPreparationConflict
	}
	if test.preparedWaitAbort != "" {
		// An HA-20 rotation asked this prepared run to give way; its ready
		// loop fails it and its preparation within a tick, so no retry of
		// this consume can succeed: refused for good (409,
		// preparation_aborted_term_rotation, the reason), and the preparation
		// is left to that loop. Checked under tr.mu, where the rotation sets
		// it, so a consume either commits before the request or is refused.
		return fmt.Errorf("%w: %s", errPreparationAbortedTermRotation, test.preparedWaitAbort)
	}
	snapshot, _ := applyTestStartedByActor(test, opts.actor)
	err = tr.trackDurableWrite(func() error {
		_, err := store.ConsumePreparation(p.ID, p.Revision, p.OwnerFence, test.StartedBySubject, test.StartedByDisplayName)
		return err
	})
	if err != nil {
		restoreTestStartedByActor(test, snapshot)
	}
	return err
}

func (tr *TestRunner) preparationReservationValid(id string, p *storage.Preparation) bool {
	if p == nil || !tr.isPrimaryExecutionLeader() {
		return false
	}
	if tr.durableExecutionFence && tr.currentExecutionFenceToken() != p.OwnerFence {
		return false
	}
	tr.mu.RLock()
	test := tr.tests[id]
	if test == nil || test.executionSlot != 0 || test.Status != "INITIALIZING" || test.preparationID != p.ID || test.executionFence != p.OwnerFence || test.executionCtx == nil || test.executionCtx.Err() != nil || !preparationAllocationMatches(test, p) {
		tr.mu.RUnlock()
		return false
	}
	check, ctx := test.preparationPeerCheck, test.executionCtx
	_, distributed := tr.resolveBackend(test).(*distributedExecutionBackend)
	tr.mu.RUnlock()
	if distributed && check == nil {
		return false
	}
	if check != nil {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := check(ctx); err != nil || ctx.Err() != nil {
			return false
		}
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return ctx.Err() == nil && tr.tests[id] == test && test.Status == "INITIALIZING" && test.preparationID == p.ID && test.executionFence == p.OwnerFence && preparationAllocationMatches(test, p)
}

// Preparing has not yet published allocation; ready reservations must exactly
// match the immutable shard snapshot captured after distributed staging.
func preparationAllocationMatches(test *ManagedTest, p *storage.Preparation) bool {
	if p.State == "preparing" {
		return true
	}
	allocation, err := json.Marshal(test.GeneratorShards)
	return err == nil && bytes.Equal(allocation, p.Allocation)
}

func (tr *TestRunner) validatePreparedMonitorReadiness(id string) error {
	if err := tr.validateRetiredExecution(id, ""); err != nil {
		return err
	}
	if err := tr.validateRunMonitorCorrelation(id); err != nil {
		return err
	}
	tr.mu.RLock()
	test := tr.tests[id]
	if test == nil {
		tr.mu.RUnlock()
		return errors.New("test not found")
	}
	record := &storage.TestRecord{ID: id, ProjectID: test.ProjectID, ScenarioID: test.ScenarioID, MonitorBindings: cloneMonitorBindings(test.MonitorBindings)}
	goals := cloneGoalConfig(test.GoalConfig)
	metricSLADefaults := analysis.CloneMetricSLAs(tr.settings.MetricSLAs.Defaults)
	readinessContext := test.executionCtx
	tr.mu.RUnlock()
	if readinessContext == nil {
		readinessContext = context.Background()
	}
	bindings, err := tr.resolvedTestMonitorBindings(record)
	if err != nil {
		return admissionStoreUnavailable("load monitor bindings", err)
	}
	if !runMonitoringEnabled(record.ProjectID) {
		for _, binding := range bindings.Sources {
			if binding.Required {
				return errors.New("required run monitoring is not enabled for this project")
			}
		}
		if goals != nil && len(goals.MonitorRules) > 0 {
			return errors.New("monitoring rules require run monitoring to be enabled for this project")
		}
		if hasEnabledMonitorMetricSLA(goals, metricSLADefaults) {
			return errors.New("metric SLAs on monitor data require run monitoring to be enabled for this project")
		}
		return nil
	}
	if err := tr.validateMonitorStorageAndSigning(record); err != nil {
		return err
	}
	monitorStore, ok := tr.testStore.(storage.RunMonitorStore)
	if !ok {
		return errors.New("monitor readiness storage unavailable")
	}
	sources, err := monitorStore.ListMonitorSources(record.ProjectID)
	if err != nil {
		return admissionStoreUnavailable("load monitor sources", err)
	}
	if err := tr.validateSelectedMonitorRules(bindings, sources, goals); err != nil {
		return err
	}
	if err := validateMetricSLAPinnedSources(bindings, goals, metricSLADefaults); err != nil {
		return err
	}
	if err := tr.validatePrometheusCollectionBudgets(bindings, sources, goals); err != nil {
		return err
	}
	if err := tr.validateDynatraceReadiness(readinessContext, record.ProjectID, bindings, sources); err != nil {
		return err
	}
	monitorWarnings := []string{}
	for _, binding := range bindings.Sources {
		if binding.Required {
			continue
		}
		for _, source := range sources {
			if source.ID != binding.SourceID || source.Pack != "elastic" {
				continue
			}
			optionalCtx, cancel := context.WithTimeout(readinessContext, 10*time.Second)
			err := tr.validateRequiredElastic(optionalCtx, record.ProjectID, source)
			cancel()
			if err != nil {
				monitorWarnings = append(monitorWarnings, "monitor "+source.ID+": optional_connection_unavailable")
			}
		}
	}
	tr.mu.Lock()
	if current := tr.tests[id]; current != nil {
		current.MonitorWarnings = append([]string(nil), monitorWarnings...)
	}
	tr.mu.Unlock()
	if warnings, ok := tr.testStore.(interface {
		SetPreparationMonitorWarnings(string, string, []string) error
	}); ok {
		if err := tr.trackDurableWrite(func() error {
			return warnings.SetPreparationMonitorWarnings(record.ProjectID, id, monitorWarnings)
		}); err != nil {
			return err
		}
	}
	for _, binding := range bindings.Sources {
		if !binding.Required {
			continue
		}
		for _, source := range sources {
			if source.ID != binding.SourceID {
				continue
			}
			if source.Pack == "elastic" {
				if err := tr.validateRequiredElastic(readinessContext, record.ProjectID, source); err != nil {
					return err
				}
			} else if source.Pack == monitorprovider.PackPrometheusQuery {
				if err := tr.validatePreparedPrometheus(readinessContext, source, record.ProjectID, goals); err != nil {
					return err
				}
			} else if source.Pack == monitorprovider.PackElasticQuery {
				if err := tr.validatePreparedElastic(readinessContext, source, record.ProjectID); err != nil {
					return err
				}
			} else if source.Pack == monitorprovider.PackLogAnalytics {
				if _, err := logAnalyticsSecret(readinessContext, tr.secretResolverForProject(record.ProjectID), source); err != nil {
					return err
				}
			} else if source.Pack == monitorprovider.PackKubernetes {
				if err := tr.validatePreparedKubernetes(readinessContext, source, record.ProjectID); err != nil {
					return err
				}
			} else if source.CredentialRef != "" {
				single := &fixedMonitorBindingsStore{RunMonitorStore: monitorStore, bindings: &storage.MonitorBindings{Sources: []storage.MonitorBinding{binding}}}
				if err := validateRequiredMonitorCredentials(context.Background(), single, tr.projectSecretStore, record.ProjectID, "selected"); err != nil {
					return err
				}
			}
		}
	}
	store, ok := tr.testStore.(interface {
		ValidateRunMonitorReadiness(string, string, string, time.Time) error
	})
	if !ok {
		return errors.New("monitor readiness storage unavailable")
	}
	return tr.trackDurableWrite(func() error {
		return store.ValidateRunMonitorReadiness(record.ProjectID, id, record.ScenarioID, time.Now().UTC())
	})
}

type fixedMonitorBindingsStore struct {
	storage.RunMonitorStore
	bindings *storage.MonitorBindings
}

func (s *fixedMonitorBindingsStore) GetMonitorBindings(string, string) (*storage.MonitorBindings, error) {
	return s.bindings, nil
}

func (tr *TestRunner) cancelPreparationExecution(id, preparation string) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if test := tr.tests[id]; test != nil && test.preparationID == preparation && test.Status == "INITIALIZING" && test.cancel != nil {
		test.cancel()
	}
}

// Cancellation/expiry also interrupts provider provisioning, before the ready
// gate has been reached. A successfully consumed preparation is never cancelled.
func (tr *TestRunner) watchPreparation(preparation, id string) {
	store, ok := tr.testStore.(storage.PreparationStore)
	if !ok {
		return
	}
	tr.mu.RLock()
	test := tr.tests[id]
	var ctx context.Context
	if test != nil {
		ctx = test.executionCtx
	}
	tr.mu.RUnlock()
	if ctx == nil {
		return
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var nextReadinessCheck time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p, err := store.GetPreparation(preparation)
			if err != nil {
				continue
			}
			if p.State == "consumed" {
				return
			}
			if p.State == "cancelled" || p.State == "failed" || p.State == "expired" {
				tr.cancelPreparationExecution(id, preparation)
				return
			}
			if !tr.isPrimaryExecutionLeader() || (tr.durableExecutionFence && tr.currentExecutionFenceToken() != p.OwnerFence) {
				tr.cancelPreparationExecution(id, preparation)
				return
			}
			if !p.ExpiresAt.After(time.Now()) {
				if _, err = tr.transitionPreparation(p.ID, p.State, "expired", p.Revision, p.OwnerFence, nil); err == nil {
					tr.cancelPreparationExecution(id, preparation)
					return
				}
			}
			if p.State == "ready" && time.Now().After(nextReadinessCheck) {
				nextReadinessCheck = time.Now().Add(time.Second)
				current, revisionErr := tr.preparationRevision(id)
				if revisionErr != nil && startAdmissionTemporarilyUnavailable(revisionErr) {
					// The revision's inputs could not be read for a passing
					// reason (a storage failure, admissionStoreUnavailable):
					// that proves no change, so the check is retried at the
					// next one instead of failing the ready preparation and
					// releasing its reservations. It still expires on time
					// (above).
					continue
				}
				if revisionErr != nil || current != p.ExecutionRevision || !tr.preparationReservationValid(id, p) {
					if _, err = tr.transitionPreparation(p.ID, "ready", "failed", p.Revision, p.OwnerFence, nil); err == nil {
						tr.cancelPreparationExecution(id, preparation)
						return
					}
				}
			}
		}
	}
}

func (tr *TestRunner) transitionPreparation(id, from, to string, revision int64, owner string, allocation json.RawMessage) (*storage.Preparation, error) {
	store, ok := tr.testStore.(storage.PreparationStore)
	if !ok {
		return nil, errors.New("preparation storage unavailable")
	}
	var next *storage.Preparation
	err := tr.trackDurableWrite(func() error {
		var err error
		next, err = store.TransitionPreparation(id, from, to, revision, owner, allocation)
		return err
	})
	return next, err
}
