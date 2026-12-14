package api

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	activeEndpointOperationTimeout = 5 * time.Second
	activeEndpointReconcileEvery   = 5 * time.Second
)

// ExecutionEndpointPublisher owns the selectorless Kubernetes EndpointSlice
// that routes CI and other execution-mutating calls only to the admitted
// execution leader.
type ExecutionEndpointPublisher interface {
	Publish(context.Context, string, uint64) error
	Clear(context.Context, string, uint64) error
}

type ExecutionReadinessResponse struct {
	Status                    string    `json:"status"`
	GeneratedAt               time.Time `json:"generated_at"`
	HAEnabled                 bool      `json:"ha_enabled"`
	ExecutionLeader           bool      `json:"execution_leader"`
	EndpointRoutingConfigured bool      `json:"endpoint_routing_configured"`
	EndpointPublished         bool      `json:"endpoint_published"`
	// Recovering distinguishes a lease holder that has not finished
	// acquire-time recovery (and so refuses execution) from a follower. Error
	// detail stays in the controller log: this endpoint is unauthenticated.
	Recovering             bool       `json:"recovering"`
	RecoveryStartedAt      *time.Time `json:"recovery_started_at,omitempty"`
	RecoveryFailedAttempts int        `json:"recovery_failed_attempts,omitempty"`
	// CapacityReconciliationPending counts fleet pools whose provider sweep
	// after a takeover has not yet succeeded; they refuse new launches.
	CapacityReconciliationPending int `json:"capacity_reconciliation_pending,omitempty"`
	// GeneratorOwnershipFaults counts generators this controller's slot
	// refuses to bind because another live slot holds them: one generator is
	// configured for two slots (SO-55). The addresses are in the controller log.
	GeneratorOwnershipFaults int `json:"generator_ownership_faults,omitempty"`
	// GeneratorTargetBindFailing is set while the latest generator target
	// bind of this controller's slot fails (a partition read error, one
	// generator configured for two worker slots, or, on a worker slot, a
	// slot 0 generator name that cannot be resolved now); the partition in
	// force stays, at most narrowed. GeneratorTargetConflicts counts the
	// generator target conflicts that bind found, including one between slot
	// 0 and a worker slot, where the worker slot refuses the generator
	// (SO-43). GeneratorTargetsWithheld counts the generators this slot is
	// configured with but does not use because another slot has them.
	// GeneratorTargetsUnresolvedSlot0 counts slot 0's generator names a
	// worker slot's controller cannot resolve now; the names are listed for
	// authenticated callers only (GeneratorTargetsUnresolvedSlot0Names).
	// Once the slot is admitted none of these makes readiness fail. During
	// acquire-time recovery a failing bind keeps the slot recovering (not
	// ready, admission closed): with unresolved slot 0 names the controller
	// waits for them to resolve for up to 10 minutes, ending the slot's
	// in-flight runs it cannot adopt meanwhile, then steps down so another
	// replica can try. Details are in the controller log.
	GeneratorTargetBindFailing           bool     `json:"generator_target_bind_failing,omitempty"`
	GeneratorTargetConflicts             int      `json:"generator_target_conflicts,omitempty"`
	GeneratorTargetsWithheld             int      `json:"generator_targets_withheld,omitempty"`
	GeneratorTargetsUnresolvedSlot0      int      `json:"generator_targets_unresolved_slot0,omitempty"`
	GeneratorTargetsUnresolvedSlot0Names []string `json:"generator_targets_unresolved_slot0_names,omitempty"`
	Message                              string   `json:"message"`
	// ExecutionLease names the lease's holder and generation as the lease
	// store records them, on every replica (HA-13); omitted when the
	// controller holds no execution lease (neither HA nor a standalone term).
	// A store that cannot be read within its bound is
	// reported as state unavailable and changes nothing else in the answer.
	ExecutionLease *ExecutionLeaseObservation `json:"execution_lease,omitempty"`
}

// handleExecutionReadiness is deliberately separate from the ordinary pod
// readiness endpoint. Followers remain ready for dashboard and read-only API
// traffic, while the active EndpointSlice and operators can verify that only an
// admitted leader is eligible for CI/execution mutations.
func (s *Server) handleExecutionReadiness(w http.ResponseWriter, r *http.Request) {
	wantSlot := 0
	explicitSlot := false
	if r != nil && r.URL != nil {
		if rawSlot := strings.TrimSpace(r.URL.Query().Get("slot")); rawSlot != "" {
			parsedSlot, convErr := strconv.Atoi(rawSlot)
			if convErr != nil || parsedSlot < 0 {
				writeError(w, http.StatusBadRequest, "invalid execution slot")
				return
			}
			wantSlot = parsedSlot
			explicitSlot = true
		}
	}
	if explicitSlot && wantSlot >= 1 {
		leader := s != nil && s.scaleOutEnabled && s.runner != nil && s.runner.isExecutionLeader() && s.runner.runnerExecutionSlot() == wantSlot
		response := ExecutionReadinessResponse{
			Status:          readinessStatusNotReady,
			GeneratedAt:     time.Now().UTC(),
			HAEnabled:       s != nil && s.haExecution,
			ExecutionLeader: leader,
			Message:         "controller does not hold the requested worker execution slot",
		}
		status := http.StatusServiceUnavailable
		if s != nil && s.scaleOutEnabled {
			response.setGeneratorTargetBindOutcome(s.slotTargetBindHealth.snapshot(wantSlot), s, r)
		}
		if leader {
			response.Status = readinessStatusReady
			response.Message = "controller is ready for the requested worker execution slot"
			response.GeneratorOwnershipFaults = s.runner.generatorOwnershipFaultCount()
			status = http.StatusOK
		} else if s != nil && s.leadership != nil && s.scaleOutEnabled && s.leadership.slot() == wantSlot && s.leadership.IsLeader() {
			if recovering, startedAt, attempts := s.executionRecovery.snapshot(); recovering {
				response.Recovering = true
				response.RecoveryStartedAt = &startedAt
				response.RecoveryFailedAttempts = attempts
				response.Message = "controller holds the worker execution lease but has not finished recovery"
				if response.GeneratorTargetsUnresolvedSlot0 > 0 {
					response.Message = "controller holds the worker execution lease; recovery waits for slot 0 generator names to resolve"
				}
			}
		}
		writeJSON(w, status, response)
		return
	}
	leader := s.isPrimaryExecutionLeader()
	configured, published := s.activeExecutionEndpointState()
	ready := leader && (!configured || published)
	response := ExecutionReadinessResponse{
		Status:                    readinessStatusNotReady,
		GeneratedAt:               time.Now().UTC(),
		HAEnabled:                 s != nil && s.haExecution,
		ExecutionLeader:           leader,
		EndpointRoutingConfigured: configured,
		EndpointPublished:         published,
		Message:                   "controller is not the admitted execution leader",
	}
	status := http.StatusServiceUnavailable
	if ready {
		response.Status = readinessStatusReady
		response.Message = "controller is ready for execution mutations"
		status = http.StatusOK
	} else if leader && configured {
		response.Message = "execution leader has not published its active routing endpoint"
	} else if !leader && (s == nil || s.leadership == nil || (s.scaleOutEnabled && s.leadership.slot() != 0) || !s.leadership.IsLeader()) {
		// A slot-0 lease holder still recovering is about to lead: keep its
		// clients. A holder of another slot never serves this route's work.
		closeConnectionOnNonLeader(w)
	}
	if s != nil && s.leadership != nil && (!s.scaleOutEnabled || s.leadership.slot() == 0) && s.leadership.IsLeader() {
		if recovering, startedAt, attempts := s.executionRecovery.snapshot(); recovering && !leader {
			response.Recovering = true
			response.RecoveryStartedAt = &startedAt
			response.RecoveryFailedAttempts = attempts
			response.Message = "controller holds the execution lease but has not finished recovery"
		}
	}
	if s != nil {
		response.CapacityReconciliationPending = s.capacitySweep.pendingCount()
		if leader {
			response.GeneratorOwnershipFaults = s.runner.generatorOwnershipFaultCount()
		}
		if s.scaleOutEnabled {
			response.setGeneratorTargetBindOutcome(s.slotTargetBindHealth.snapshot(0), s, r)
		}
		if lease := s.observeExecutionLease(); lease != nil {
			view := *lease
			if !s.executionReadinessCallerAuthenticated(r) {
				// The route is public (probes, the EndpointSlice): an anonymous
				// caller sees the lease's state and generation only, never which
				// controller holds it or when its term began and ends.
				view = view.withoutHolder()
			}
			response.ExecutionLease = &view
		}
	}
	writeJSON(w, status, response)
}

// executionReadinessCallerAuthenticated reports whether r carries a principal
// the API's auth middleware would authenticate: a valid API key, session or
// trusted-proxy identity, a dev-preview user, or any caller while
// authentication is off (a bypass mode, where every authenticated route,
// controller identities included, is open to every caller as well). The
// execution-readiness route stays public, so this never refuses, writes or
// audits anything: a missing or failed credential is simply anonymous. A
// request with no credential material at all is anonymous without a store
// read, so probes cost nothing extra.
func (s *Server) executionReadinessCallerAuthenticated(r *http.Request) bool {
	if s == nil || r == nil {
		return false
	}
	options := authMiddlewareOptions{localAuthGeneration: s.activeLocalAuthGeneration}
	settings, err := options.requestSettings(r, s.authSettingsForRequest, s.store)
	if err != nil {
		return false
	}
	if resolution, _, ok := devPreviewResolutionForRequest(settings, r); ok {
		return resolution.User != nil
	}
	if isAuthBypassMode(settings.Mode) {
		return true
	}
	if !requestCarriesCredentialMaterial(r, settings) {
		return false
	}
	resolution, err := resolveRequestAuthPreflight(r, settings, s.store, options.localAuthGeneration())
	return err == nil && (resolution.User != nil || resolution.ServiceAccount != nil)
}

// requestCarriesCredentialMaterial reports whether r has anything
// resolveRequestAuth could authenticate: an API key or bearer token, a cookie
// (OIDC, Entra and local sessions) or the trusted-proxy identity header.
func requestCarriesCredentialMaterial(r *http.Request, settings AuthSettings) bool {
	if extractAPIKey(r) != "" || strings.TrimSpace(r.Header.Get("Authorization")) != "" || len(r.Cookies()) > 0 {
		return true
	}
	header := strings.TrimSpace(settings.UserHeader)
	return header != "" && strings.TrimSpace(r.Header.Get(header)) != ""
}

type activeEndpointSlotState struct {
	published   bool
	ownerID     string
	generation  uint64
	lastAttempt time.Time
}

func (s *Server) activeExecutionEndpointSlotState(slot int) *activeEndpointSlotState {
	if s.activeEndpointSlots == nil {
		s.activeEndpointSlots = make(map[int]*activeEndpointSlotState)
	}
	state := s.activeEndpointSlots[slot]
	if state == nil {
		state = &activeEndpointSlotState{}
		s.activeEndpointSlots[slot] = state
	}
	return state
}

func (s *Server) activeExecutionEndpointState() (configured bool, published bool) {
	return s.activeExecutionEndpointStateForSlot(0)
}

func (s *Server) activeExecutionEndpointStateForSlot(slot int) (configured bool, published bool) {
	if s == nil || s.endpointPublisherForSlot(slot) == nil {
		return false, false
	}
	s.activeEndpointMu.RLock()
	defer s.activeEndpointMu.RUnlock()
	if state := s.activeEndpointSlots[slot]; state != nil {
		return true, state.published
	}
	return true, false
}

func (s *Server) endpointPublisherForSlot(slot int) ExecutionEndpointPublisher {
	if s == nil {
		return nil
	}
	if s.activeEndpointPublisherFactory != nil {
		s.activeEndpointMu.Lock()
		if s.slotEndpointPublishers == nil {
			s.slotEndpointPublishers = make(map[int]ExecutionEndpointPublisher)
		}
		pub, ok := s.slotEndpointPublishers[slot]
		if !ok {
			s.activeEndpointMu.Unlock()
			created := s.activeEndpointPublisherFactory(slot)
			s.activeEndpointMu.Lock()
			if existing, exists := s.slotEndpointPublishers[slot]; exists {
				pub = existing
			} else if created != nil {
				pub = created
				s.slotEndpointPublishers[slot] = pub
			}
		}
		s.activeEndpointMu.Unlock()
		if pub != nil {
			return pub
		}
	}
	if slot <= 0 {
		return s.activeEndpointPublisher
	}
	return nil
}

func (s *Server) hasAnyEndpointPublisherConfigured() bool {
	if s == nil {
		return false
	}
	return s.activeEndpointPublisher != nil || s.activeEndpointPublisherFactory != nil
}

func (s *Server) setActiveExecutionEndpointState(ownerID string, generation uint64, published bool) {
	s.setActiveExecutionEndpointStateForSlot(0, ownerID, generation, published)
}

func (s *Server) setActiveExecutionEndpointStateForSlot(slot int, ownerID string, generation uint64, published bool) {
	if s == nil || ownerID == "" || generation == 0 {
		return
	}
	s.activeEndpointMu.Lock()
	state := s.activeExecutionEndpointSlotState(slot)
	if generation < state.generation ||
		(generation == state.generation && state.ownerID != "" && state.ownerID != ownerID) {
		s.activeEndpointMu.Unlock()
		return
	}
	state.published = published
	state.ownerID = ownerID
	state.generation = generation
	state.lastAttempt = time.Now().UTC()
	s.activeEndpointMu.Unlock()
}

// activeExecutionEndpointPublished reports whether exactly this term is the one
// recorded as published for the slot.
func (s *Server) activeExecutionEndpointPublished(slot int, ownerID string, generation uint64) bool {
	if s == nil {
		return false
	}
	s.activeEndpointMu.RLock()
	defer s.activeEndpointMu.RUnlock()
	state := s.activeEndpointSlots[slot]
	return state != nil && state.published && state.ownerID == ownerID && state.generation == generation
}

func (s *Server) activeExecutionEndpointTerm() (string, uint64) {
	return s.activeExecutionEndpointTermForSlot(0)
}

func (s *Server) activeExecutionEndpointTermForSlot(slot int) (string, uint64) {
	if s == nil {
		return "", 0
	}
	s.activeEndpointMu.RLock()
	defer s.activeEndpointMu.RUnlock()
	state := s.activeEndpointSlots[slot]
	if state == nil {
		return "", 0
	}
	return state.ownerID, state.generation
}

func (s *Server) publishActiveExecutionEndpoint() {
	s.publishExecutionEndpoint(false)
}

// Recovery needs reverse generators to reach the lease holder before adoption
// can finish. Execution mutations still require admission at their handlers.
func (s *Server) publishExecutionEndpoint(recovering bool) {
	if s == nil || s.leadership == nil || !s.BoundAddrReady() || !s.leadership.IsLeader() || (!recovering && !s.isExecutionLeader()) {
		return
	}
	slot := 0
	if s.runner != nil {
		slot = s.runner.runnerExecutionSlot()
	}
	pub := s.endpointPublisherForSlot(slot)
	if pub == nil {
		return
	}
	ownerID, generation := s.leadership.executionLeaseTerm()
	if ownerID == "" || generation == 0 {
		return
	}
	// Record the term before starting the request. If the Kubernetes API commits
	// the patch but the response is lost, leadership-loss cleanup still knows
	// which exact durable term it is allowed to clear. A periodic re-confirmation
	// of the term already published keeps it published while the request is in
	// flight: clearing it made execution-readiness answer 503 on the admitted
	// leader for one API round trip every five seconds (local certification test
	// T14). A failed or superseded re-confirmation still closes it below.
	if !s.activeExecutionEndpointPublished(slot, ownerID, generation) {
		s.setActiveExecutionEndpointStateForSlot(slot, ownerID, generation, false)
	}
	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), activeEndpointOperationTimeout)
	defer timeoutCancel()
	ctx, cancel := s.leadership.operationContext(timeoutCtx)
	defer cancel()
	if err := pub.Publish(ctx, ownerID, generation); err != nil {
		s.setActiveExecutionEndpointStateForSlot(slot, ownerID, generation, false)
		slog.Error("failed to publish active controller execution endpoint", "slot", slot, "error", err)
		return
	}
	currentSlot := 0
	if s.runner != nil {
		currentSlot = s.runner.runnerExecutionSlot()
	}
	currentOwner, currentGeneration := s.leadership.executionLeaseTerm()
	if ctx.Err() != nil || !s.leadership.IsLeader() || (!recovering && !s.isExecutionLeader()) || currentSlot != slot || currentOwner != ownerID || currentGeneration != generation {
		// The publisher's generation fence prevents this old success from
		// overwriting a successor. Keep local readiness closed as well.
		s.setActiveExecutionEndpointStateForSlot(slot, ownerID, generation, false)
		return
	}
	s.setActiveExecutionEndpointStateForSlot(slot, ownerID, generation, true)
}

func (s *Server) clearActiveExecutionEndpoint() {
	if s == nil {
		return
	}
	type clearTarget struct {
		slot       int
		ownerID    string
		generation uint64
		pub        ExecutionEndpointPublisher
	}
	var targets []clearTarget
	s.activeEndpointMu.RLock()
	for slot, state := range s.activeEndpointSlots {
		if state == nil || state.ownerID == "" || state.generation == 0 {
			continue
		}
		if pub := s.slotEndpointPublishers[slot]; pub != nil {
			targets = append(targets, clearTarget{slot: slot, ownerID: state.ownerID, generation: state.generation, pub: pub})
			continue
		}
		if slot <= 0 && s.activeEndpointPublisher != nil {
			targets = append(targets, clearTarget{slot: slot, ownerID: state.ownerID, generation: state.generation, pub: s.activeEndpointPublisher})
		}
	}
	s.activeEndpointMu.RUnlock()
	for _, item := range targets {
		ctx, cancel := context.WithTimeout(context.Background(), activeEndpointOperationTimeout)
		if err := item.pub.Clear(ctx, item.ownerID, item.generation); err != nil {
			slog.Error("failed to clear stale active controller execution endpoint", "slot", item.slot, "error", err)
		}
		cancel()
		s.setActiveExecutionEndpointStateForSlot(item.slot, item.ownerID, item.generation, false)
	}
}

func (s *Server) runActiveExecutionEndpointPublisher(ctx context.Context) {
	if s == nil || !s.hasAnyEndpointPublisherConfigured() {
		return
	}
	reconcile := func() {
		if s.isExecutionLeader() {
			s.publishActiveExecutionEndpoint()
			return
		}
		if s.leadership != nil && s.leadership.IsLeader() {
			return // preserve a recovery endpoint until admission or lease loss
		}
		s.clearActiveExecutionEndpoint()
	}
	reconcile()
	ticker := time.NewTicker(activeEndpointReconcileEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reconcile()
		}
	}
}

// setGeneratorTargetBindOutcome copies a slot's bind outcome into the
// response; slot 0's unresolved generator names only for a caller s
// authenticates (the route is public).
func (r *ExecutionReadinessResponse) setGeneratorTargetBindOutcome(outcome slotTargetBindOutcome, s *Server, req *http.Request) {
	r.GeneratorTargetBindFailing = outcome.failing
	r.GeneratorTargetConflicts = outcome.conflicts
	r.GeneratorTargetsWithheld = outcome.withheld
	r.GeneratorTargetsUnresolvedSlot0 = len(outcome.unresolvedSlot0)
	if len(outcome.unresolvedSlot0) > 0 && s.executionReadinessCallerAuthenticated(req) {
		r.GeneratorTargetsUnresolvedSlot0Names = append([]string(nil), outcome.unresolvedSlot0...)
	}
}
