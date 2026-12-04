package api

import (
	"context"
	"log/slog"
	"net/http"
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
	CapacityReconciliationPending int    `json:"capacity_reconciliation_pending,omitempty"`
	Message                       string `json:"message"`
	// ExecutionLease names the lease's holder and generation as the lease
	// store records them, on every replica (HA-13); omitted when HA execution
	// leadership is off. A store that cannot be read within its bound is
	// reported as state unavailable and changes nothing else in the answer.
	ExecutionLease *ExecutionLeaseObservation `json:"execution_lease,omitempty"`
}

// handleExecutionReadiness is deliberately separate from the ordinary pod
// readiness endpoint. Followers remain ready for dashboard and read-only API
// traffic, while the active EndpointSlice and operators can verify that only an
// admitted leader is eligible for CI/execution mutations.
func (s *Server) handleExecutionReadiness(w http.ResponseWriter, r *http.Request) {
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
	}
	if s != nil && s.leadership != nil && s.leadership.IsLeader() {
		if recovering, startedAt, attempts := s.executionRecovery.snapshot(); recovering && !leader {
			response.Recovering = true
			response.RecoveryStartedAt = &startedAt
			response.RecoveryFailedAttempts = attempts
			response.Message = "controller holds the execution lease but has not finished recovery"
		}
	}
	if s != nil {
		response.CapacityReconciliationPending = s.capacitySweep.pendingCount()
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
	resolution, err := options.resolveRequestAuth(r, settings, s.store)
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
	if s == nil || s.activeEndpointPublisher == nil {
		return false, false
	}
	s.activeEndpointMu.RLock()
	defer s.activeEndpointMu.RUnlock()
	if state := s.activeEndpointSlots[slot]; state != nil {
		return true, state.published
	}
	return true, false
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
	if s == nil || s.activeEndpointPublisher == nil || s.leadership == nil ||
		!s.BoundAddrReady() || !s.leadership.IsLeader() || (s.runner != nil && s.runner.runnerExecutionSlot() != 0) || (!recovering && !s.isPrimaryExecutionLeader()) {
		return
	}
	ownerID, generation := s.leadership.executionLeaseTerm()
	if ownerID == "" || generation == 0 {
		return
	}
	// Record the term before starting the request. If the Kubernetes API commits
	// the patch but the response is lost, leadership-loss cleanup still knows
	// which exact durable term it is allowed to clear.
	s.setActiveExecutionEndpointState(ownerID, generation, false)
	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), activeEndpointOperationTimeout)
	defer timeoutCancel()
	ctx, cancel := s.leadership.operationContext(timeoutCtx)
	defer cancel()
	if err := s.activeEndpointPublisher.Publish(ctx, ownerID, generation); err != nil {
		s.setActiveExecutionEndpointState(ownerID, generation, false)
		slog.Error("failed to publish active controller execution endpoint", "error", err)
		return
	}
	currentOwner, currentGeneration := s.leadership.executionLeaseTerm()
	if ctx.Err() != nil || !s.leadership.IsLeader() || (!recovering && !s.isPrimaryExecutionLeader()) || currentOwner != ownerID || currentGeneration != generation {
		// The publisher's generation fence prevents this old success from
		// overwriting a successor. Keep local readiness closed as well.
		s.setActiveExecutionEndpointState(ownerID, generation, false)
		return
	}
	s.setActiveExecutionEndpointState(ownerID, generation, true)
}

func (s *Server) clearActiveExecutionEndpoint() {
	if s == nil || s.activeEndpointPublisher == nil {
		return
	}
	ownerID, generation := s.activeExecutionEndpointTerm()
	if ownerID == "" || generation == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), activeEndpointOperationTimeout)
	defer cancel()
	if err := s.activeEndpointPublisher.Clear(ctx, ownerID, generation); err != nil {
		slog.Error("failed to clear stale active controller execution endpoint", "error", err)
	}
	s.setActiveExecutionEndpointState(ownerID, generation, false)
}

func (s *Server) runActiveExecutionEndpointPublisher(ctx context.Context) {
	if s == nil || s.activeEndpointPublisher == nil {
		return
	}
	reconcile := func() {
		if s.isPrimaryExecutionLeader() {
			s.publishActiveExecutionEndpoint()
			return
		}
		if s.leadership != nil && s.leadership.IsLeader() && (s.runner == nil || s.runner.runnerExecutionSlot() == 0) {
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
