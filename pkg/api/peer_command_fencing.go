package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

// peerCommandAuditAction is the audit action for internal peer commands. The
// details name the command, the sending controller, its slot and lease term,
// and the user who caused it when the command carries one.
const peerCommandAuditAction = "system.peer_command"

// verifyPeerSenderHoldsLease proves the sender's identity against the lease
// row for slot: the envelope's signed owner token and generation must equal
// the row's exactly, the row must name the sender's controller, and the term
// must be unexpired. A controller whose term was superseded, or one that
// merely claims another controller's slot, is refused (SO-15).
func (s *Server) verifyPeerSenderHoldsLease(ctx context.Context, slot int, peer verifiedPeerInfo) bool {
	if s == nil {
		return false
	}
	if !s.haExecution {
		return true
	}
	owner := strings.TrimSpace(peer.SenderOwner)
	if peer.SenderGeneration == 0 || owner == "" || s.store == nil {
		return false
	}
	type leaseStateReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	reader, ok := s.store.(leaseStateReader)
	if !ok || reader == nil {
		return false
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
	if err != nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	state, found, err := reader.SchedulerLeaseStateContext(ctx, leaseName)
	if err != nil || !found {
		return false
	}
	if state.Expired || !state.ExpiresAt.After(time.Now().UTC()) {
		return false
	}
	rowOwner := strings.TrimSpace(state.OwnerID)
	// The controller ID may contain "/" (without APEXLOAD_CONTROLLER_ID it is
	// "<hostname>/<uuid>"), so the holder is the token without its last two parts.
	holder := executionLeaseHolderIdentity(rowOwner)
	if rowOwner != owner || holder == "" || holder != strings.TrimSpace(peer.SourceController) {
		return false
	}
	return state.Generation == peer.SenderGeneration
}

// verifyPeerSenderRegisteredAndTerm fences commands any controller may send:
// the sender must be a live registered controller instance, and a sender that
// claims a slot must hold that slot's current lease term. It returns a denial
// reason, or "" when the sender is accepted.
func (s *Server) verifyPeerSenderRegisteredAndTerm(ctx context.Context, peer verifiedPeerInfo) string {
	if s == nil {
		return "controller unavailable"
	}
	if peer.SenderRole == "primary" || peer.SenderRole == "worker" {
		if !peer.HasSenderSlot || (peer.SenderRole == "primary") != (peer.SenderSlot == 0) {
			return "sender role does not match its slot"
		}
		if s.haExecution && !s.verifyPeerSenderHoldsLease(ctx, peer.SenderSlot, peer) {
			return "sender execution lease term has ended or been superseded"
		}
	}
	if !s.peerSenderIsLiveRegisteredController(ctx, peer.SourceController) {
		return "sender is not a live registered controller"
	}
	return ""
}

// peerLiveControllerCacheTTL bounds how long a positive "live registered
// controller" answer is reused. Fenced telemetry commands arrive per metric
// batch; without the cache each one would scan the controller registry. Only
// positive answers are cached, so a newly registered controller is accepted at
// once, and a deregistered one stops being accepted within the TTL.
const peerLiveControllerCacheTTL = 3 * time.Second

func (s *Server) peerSenderIsLiveRegisteredController(ctx context.Context, controllerID string) bool {
	controllerID = strings.TrimSpace(controllerID)
	if s == nil || controllerID == "" || s.store == nil {
		return false
	}
	now := time.Now()
	s.peerLiveControllerMu.Lock()
	if until, ok := s.peerLiveControllerSeen[controllerID]; ok && now.Before(until) {
		s.peerLiveControllerMu.Unlock()
		return true
	}
	s.peerLiveControllerMu.Unlock()
	type controllerInstanceReader interface {
		ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	}
	reader, ok := s.store.(controllerInstanceReader)
	if !ok {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	instances, err := reader.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		return false
	}
	found := false
	until := now.Add(peerLiveControllerCacheTTL)
	s.peerLiveControllerMu.Lock()
	defer s.peerLiveControllerMu.Unlock()
	// Rebuild from this listing: it is authoritative, and dropping entries
	// for controllers no longer listed keeps the map bounded.
	seen := make(map[string]time.Time, len(instances))
	for _, inst := range instances {
		id := strings.TrimSpace(inst.ID)
		if id == "" {
			continue
		}
		seen[id] = until
		if id == controllerID {
			found = true
		}
	}
	s.peerLiveControllerSeen = seen
	return found
}

// authorizePromotionWakeSender fences promotion-wake, which can fail or
// re-queue PENDING tests. A slot holder whose lease term verifies may send
// any wake, but a worker may only name its own slot. A controller without a
// slot (a standby releasing a deployment lease) may only send a bare wake that
// names no test, grant or slot. It returns a denial reason, or "".
func (s *Server) authorizePromotionWakeSender(r *http.Request, peer verifiedPeerInfo) string {
	var req promotionWakeRequest
	if r != nil && r.GetBody != nil {
		if body, err := r.GetBody(); err == nil {
			raw, readErr := io.ReadAll(io.LimitReader(body, internalCommandMaxBodyBytes+1))
			_ = body.Close()
			if readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
				if json.Unmarshal(raw, &req) != nil {
					return "promotion-wake body is not valid JSON"
				}
			}
		}
	}
	holdsSlot := (peer.SenderRole == "primary" || peer.SenderRole == "worker") && peer.HasSenderSlot
	if holdsSlot {
		if (peer.SenderRole == "primary") != (peer.SenderSlot == 0) {
			return "sender role does not match its slot"
		}
		if s.haExecution && !s.verifyPeerSenderHoldsLease(r.Context(), peer.SenderSlot, peer) {
			return "sender execution lease term has ended or been superseded"
		}
		if peer.SenderRole == "worker" && req.ExecutionSlot != 0 && req.ExecutionSlot != peer.SenderSlot {
			return "worker may only send promotion-wake for its own slot"
		}
		return ""
	}
	bare := strings.TrimSpace(req.TestID) == "" &&
		strings.TrimSpace(req.GrantID) == "" &&
		strings.TrimSpace(req.TerminalError) == "" &&
		strings.TrimSpace(req.PendingReason) == "" &&
		req.ExecutionSlot == 0 &&
		strings.TrimSpace(req.Reason) == "deployment_lease_released"
	if !bare {
		return "promotion-wake naming a test or slot requires a sender holding that slot"
	}
	if !s.peerSenderIsLiveRegisteredController(r.Context(), peer.SourceController) {
		return "sender is not a live registered controller"
	}
	return ""
}

// peerCommandCausingUser extracts the user an internal command acts for, when
// the command body carries one (stop-test forwards the stopping actor).
func peerCommandCausingUser(r *http.Request) (subject, displayName string) {
	if r == nil || r.GetBody == nil {
		return "", ""
	}
	body, err := r.GetBody()
	if err != nil {
		return "", ""
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, internalCommandMaxBodyBytes+1))
	if err != nil || int64(len(raw)) > internalCommandMaxBodyBytes {
		return "", ""
	}
	var probe struct {
		Actor *struct {
			Subject     string `json:"subject"`
			DisplayName string `json:"displayname"`
		} `json:"actor"`
	}
	if json.Unmarshal(raw, &probe) != nil || probe.Actor == nil {
		return "", ""
	}
	return strings.TrimSpace(probe.Actor.Subject), strings.TrimSpace(probe.Actor.DisplayName)
}

// auditInternalPeerCommand writes an internal peer command to the audit
// trail (SO-15): the command, the sending controller with its role, slot and
// lease term, this receiving controller, the outcome, and the causing user
// when known. Persistence failures are logged; they never change the
// command's answer.
func (s *Server) auditInternalPeerCommand(r *http.Request, command string, peer verifiedPeerInfo, outcome string, status int, reason string) {
	if s == nil || s.store == nil || s.agentWithoutAuditTrail() {
		return
	}
	details := map[string]any{
		"command":           command,
		"source_controller": peer.SourceController,
		"sender_role":       peer.SenderRole,
		"target_controller": s.controllerID,
		"outcome":           outcome,
		"http_status":       status,
	}
	if peer.HasSenderSlot {
		details["sender_slot"] = peer.SenderSlot
	}
	if peer.SenderGeneration > 0 {
		details["sender_generation"] = peer.SenderGeneration
	}
	if reason != "" {
		details["reason"] = reason
	}
	if subject, display := peerCommandCausingUser(r); subject != "" || display != "" {
		details["causing_user_subject"] = subject
		if display != "" {
			details["causing_user_display_name"] = display
		}
	}
	auditStatus := "success"
	if outcome != "success" {
		auditStatus = "failure"
	}
	event := &storage.AuditEvent{
		ID:               uuid.NewString(),
		Action:           peerCommandAuditAction,
		ActorType:        "system",
		ActorSubject:     "controller:" + strings.TrimSpace(peer.SourceController),
		ActorDisplayName: "Controller " + strings.TrimSpace(peer.SourceController),
		ResourceType:     "controller_peer_command",
		ResourceID:       command,
		Status:           auditStatus,
		Details:          details,
		CreatedAt:        time.Now().UTC(),
	}
	if err := s.store.SaveAuditEvent(event); err != nil {
		slog.Warn("failed to persist internal peer command audit event", "command", command, "source_controller", peer.SourceController, "error", err)
	}
}

// peerCommandStatusRecorder records the status an internal command answered
// with, for the audit trail, without hiding the signed writer beneath it.
type peerCommandStatusRecorder struct {
	http.ResponseWriter
	status int
}

func (rw *peerCommandStatusRecorder) WriteHeader(code int) {
	if rw.status == 0 {
		rw.status = code
	}
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *peerCommandStatusRecorder) Write(b []byte) (int, error) {
	if rw.status == 0 {
		rw.status = http.StatusOK
	}
	return rw.ResponseWriter.Write(b)
}

func (rw *peerCommandStatusRecorder) Flush() {
	if rw.status == 0 {
		rw.status = http.StatusOK
	}
	if flusher, ok := rw.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (rw *peerCommandStatusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return hijacker.Hijack()
}

func (rw *peerCommandStatusRecorder) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}
