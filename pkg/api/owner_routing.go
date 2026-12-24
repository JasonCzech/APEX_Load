package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	ownerMismatchHeader = "X-APEXLoad-Owner-Mismatch"

	slotPeerCacheTTL                  = time.Second
	peerUnreachableBackoffTTL         = 15 * time.Second
	defaultPeerDialTimeout            = 3 * time.Second
	defaultPeerResponseHeaderTimeout  = 45 * time.Second
	forwardedPeerWriteMinWindow       = 5*time.Minute + 15*time.Second
	internalCommandMaxBodyBytes       = 64 << 10
	executeStartGrantMaxResponseBytes = 4 << 20
)

var (
	errPeerOwnerMismatch   = errors.New("peer controller reported owner slot mismatch")
	errPeerAuthFailed      = errors.New("peer controller authentication failed")
	errPeerResponseInvalid = errors.New("peer controller response authentication failed")
	// errPeerBusy: the owner refused a correctly signed request as a retryable
	// overload (its replay cache is full) before running it. The refusal is
	// unsigned, so an on-path attacker could forge one; that only causes a
	// retry, and it is never treated as success or as a reason to evict.
	errPeerBusy = errors.New("peer controller is busy; retry shortly")
)

// isPeerBusyResponse reports a peer's retryable "replay cache full" refusal.
func isPeerBusyResponse(res *http.Response) bool {
	return res != nil && res.StatusCode == http.StatusServiceUnavailable && res.Header.Get(peerBusyHeader) == "1"
}

type slotPeerCacheEntry struct {
	controllerID string
	peerAddr     string
	resolvedAt   time.Time
}

type slotOwnerTarget struct {
	Local            bool
	ControllerID     string
	PeerAddr         string
	Slot             int
	Unavailable      bool
	PrimaryScope     bool
	SessionHostLost  bool
	SessionProjectID string
}

type (
	peekedReplaySessionIDKey  struct{}
	peekedPoolIDKey           struct{}
	peekedGeneratorTargetKey  struct{}
	ownerRouteAttemptStateKey struct{}
)

type ownerRouteAttemptState struct {
	rateLimitChecked bool
	rateLimitHeader  string
	rateRemainHeader string
	mismatchCaught   bool
}

func withOwnerRouteAttemptState(r *http.Request, state *ownerRouteAttemptState) *http.Request {
	if r == nil || state == nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), ownerRouteAttemptStateKey{}, state))
}

func ownerRouteAttemptStateFromContext(ctx context.Context) *ownerRouteAttemptState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(ownerRouteAttemptStateKey{}).(*ownerRouteAttemptState)
	return state
}

func applyOwnerRouteRateLimitHeaders(dst http.Header, state *ownerRouteAttemptState) {
	if dst == nil || state == nil || !state.rateLimitChecked || state.rateLimitHeader == "" {
		return
	}
	dst.Set("X-RateLimit-Limit", state.rateLimitHeader)
	if state.rateRemainHeader != "" {
		dst.Set("X-RateLimit-Remaining", state.rateRemainHeader)
	}
}

func withPeekedContextValue(r *http.Request, key any, val string) *http.Request {
	if r == nil {
		return nil
	}
	return r.WithContext(context.WithValue(r.Context(), key, strings.TrimSpace(val)))
}

func peekedContextString(ctx context.Context, key any) (string, bool) {
	if ctx == nil {
		return "", false
	}
	v, ok := ctx.Value(key).(string)
	return v, ok
}

func withPeekedReplaySessionID(r *http.Request, sessionID string) *http.Request {
	return withPeekedContextValue(r, peekedReplaySessionIDKey{}, sessionID)
}

func peekedReplaySessionIDFromContext(ctx context.Context) (string, bool) {
	return peekedContextString(ctx, peekedReplaySessionIDKey{})
}

func withPeekedPoolID(r *http.Request, poolID string) *http.Request {
	return withPeekedContextValue(r, peekedPoolIDKey{}, poolID)
}

func peekedPoolIDFromContext(ctx context.Context) (string, bool) {
	return peekedContextString(ctx, peekedPoolIDKey{})
}

func withPeekedGeneratorTarget(r *http.Request, target string) *http.Request {
	return withPeekedContextValue(r, peekedGeneratorTargetKey{}, target)
}

func peekedGeneratorTargetFromContext(ctx context.Context) (string, bool) {
	return peekedContextString(ctx, peekedGeneratorTargetKey{})
}

func writeOwnerSlotMismatchConflict(w http.ResponseWriter, message string) {
	w.Header().Set(ownerMismatchHeader, "1")
	writeError(w, http.StatusConflict, message)
}

func slotMismatchShouldStampHeader(tr *TestRunner, testStatus string) bool {
	if tr != nil && tr.runnerExecutionSlot() == 0 && isTerminalTestStatus(testStatus) {
		return false
	}
	return true
}

func writeControlSlotOrLeaderErrorForTest(w http.ResponseWriter, tr *TestRunner, testStatus string, defaultStatus int, err error) {
	switch {
	case errors.Is(err, errNotExecutionLeader):
		writeNotExecutionLeader(w, "", err)
	case errors.Is(err, errPrimaryControllerUnavailable):
		writeScaleOutUnavailable(w, true, "", 0, err.Error())
	case errors.Is(err, errWrongExecutionSlot), errors.Is(err, errPrimarySlotRequired):
		if slotMismatchShouldStampHeader(tr, testStatus) {
			writeOwnerSlotMismatchConflict(w, err.Error())
		} else {
			writeError(w, http.StatusConflict, err.Error())
		}
	default:
		writeError(w, defaultStatus, err.Error())
	}
}

type remoteStopUnavailableError struct {
	err error
}

func (e *remoteStopUnavailableError) Error() string {
	if e == nil || e.err == nil {
		return "remote controller stop unavailable"
	}
	return e.err.Error()
}

func (e *remoteStopUnavailableError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func writeStopErrorForTest(w http.ResponseWriter, tr *TestRunner, testStatus string, err error) {
	var stopUnavailable *remoteStopUnavailableError
	switch {
	case errors.Is(err, errRunAdoptionHoldStopRetry):
		writeRunStopRecordRetry(w, "", err)
	case errors.Is(err, errStartAdmissionEvidenceStale):
		writeScaleOutUnavailable(w, true, "test_lifecycle_transition_in_progress", 1, err.Error())
	case errors.Is(err, errNotExecutionLeader):
		writeNotExecutionLeader(w, "", err)
	case errors.As(err, &stopUnavailable):
		writeScaleOutUnavailable(w, false, "", 0, err.Error())
	case errors.Is(err, errWrongExecutionSlot), errors.Is(err, errPrimarySlotRequired):
		if slotMismatchShouldStampHeader(tr, testStatus) {
			writeOwnerSlotMismatchConflict(w, err.Error())
		} else {
			writeError(w, http.StatusConflict, err.Error())
		}
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

func writeTestGroupSettingsErrorForTest(w http.ResponseWriter, tr *TestRunner, testStatus string, err error) {
	var notEditable *testGroupSettingsNotEditableError
	var revisionConflict *testGroupSettingsRevisionConflictError
	switch {
	case errors.Is(err, errTestGroupSettingsTestNotFound):
		writeError(w, http.StatusNotFound, "test not found")
	case errors.Is(err, errTestGroupSettingsGroupNotFound):
		writeError(w, http.StatusNotFound, "group not found")
	case errors.As(err, &notEditable):
		writeJSON(w, http.StatusConflict, map[string]string{"error": scrubClientErrorMessage(err.Error()), "code": testGroupSettingsCodeNotEditable})
	case errors.As(err, &revisionConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": scrubClientErrorMessage(err.Error()), "code": testGroupSettingsCodeRevisionConflict})
	case errors.Is(err, errNotExecutionLeader):
		writeNotExecutionLeader(w, "", err)
	case errors.Is(err, errWrongExecutionSlot):
		if slotMismatchShouldStampHeader(tr, testStatus) {
			writeOwnerSlotMismatchConflict(w, err.Error())
		} else {
			writeError(w, http.StatusConflict, err.Error())
		}
	case errors.Is(err, errTestGroupSettingsPersist), errors.Is(err, errTestGroupSettingsInternal):
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

func writeScaleOutUnavailable(w http.ResponseWriter, primary bool, code string, retrySeconds int, message string) {
	if retrySeconds <= 0 {
		if primary {
			retrySeconds = 2
		} else {
			retrySeconds = 1
		}
	}
	if code == "" {
		if primary {
			code = "primary_controller_unavailable"
		} else {
			code = "owner_controller_unavailable"
		}
	}
	if message == "" {
		if primary {
			message = "primary controller is temporarily unavailable; retry shortly"
		} else {
			message = "owning controller is temporarily unavailable; retry shortly"
		}
	}
	w.Header().Set("Retry-After", strconv.Itoa(retrySeconds))
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error": message,
		"code":  code,
	})
}

func (s *Server) controllerInstanceRole() string {
	if s == nil {
		return "primary"
	}
	if s.haExecution && s.leadership != nil && !s.leadership.IsLeader() {
		return "standby"
	}
	slot := 0
	if s.runner != nil {
		slot = s.runner.runnerExecutionSlot()
	}
	if slot < 0 {
		return "standby"
	}
	if slot >= 1 {
		return "worker"
	}
	return "primary"
}

func (s *Server) remoteFanoutConfigured() bool {
	if s == nil || s.cache == nil {
		return false
	}
	info := s.cache.Info()
	return cacheBackendIsRemote(info.Backend) && strings.TrimSpace(info.FanoutChannel) != ""
}

func (s *Server) isFanoutHealthy() bool {
	return s != nil && s.fanoutSubscribed.Load()
}

func (s *Server) effectivePeerScheme() string {
	if s == nil {
		return "http"
	}
	return config.EffectiveControllerPeerScheme(s.scaleOutPeerScheme, s.scaleOutPeerCAFile, s.scaleOutPeerTLSServerName)
}

func validatePeerInternalAddr(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "/\\?# \t\r\n@") {
		return false
	}
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil {
		return false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return false
		}
		if ip4 := ip.To4(); ip4 != nil && ip4.Equal(net.IPv4bcast) {
			return false
		}
	}
	port, err := strconv.Atoi(portStr)
	return err == nil && port >= 1 && port <= 65535
}

func (s *Server) validatePeerTargetAddr(raw string) bool {
	if !validatePeerInternalAddr(raw) {
		return false
	}
	if !productionMode() {
		return true
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(host), "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

func (s *Server) invalidateSlotPeerCache(slot int) {
	if s == nil {
		return
	}
	s.slotPeerCacheMu.Lock()
	if s.slotPeerCache != nil {
		delete(s.slotPeerCache, slot)
	}
	s.slotPeerCacheMu.Unlock()
	s.invalidateExecutionLeaseForSlot(slot)
}

func (s *Server) evictSlotPeerIfController(slot int, controllerID string) {
	if s == nil || controllerID == "" {
		return
	}
	s.slotPeerCacheMu.Lock()
	if s.slotPeerCache != nil {
		if entry, ok := s.slotPeerCache[slot]; ok && entry.controllerID == controllerID {
			delete(s.slotPeerCache, slot)
		}
	}
	s.slotPeerCacheMu.Unlock()
	s.invalidateExecutionLeaseForSlot(slot)
}

func parsePositiveEnvDuration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func peerDialTimeoutFromEnv() time.Duration {
	return parsePositiveEnvDuration("APEXLOAD_CONTROLLER_PEER_DIAL_TIMEOUT", defaultPeerDialTimeout)
}

func peerHeaderTimeoutFromEnv() time.Duration {
	return parsePositiveEnvDuration("APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT", defaultPeerResponseHeaderTimeout)
}

func (s *Server) markPeerUnreachable(controllerID, peerAddr string) {
	if s == nil {
		return
	}
	controllerID = strings.TrimSpace(controllerID)
	peerAddr = strings.TrimSpace(peerAddr)
	if controllerID == "" && peerAddr == "" {
		return
	}
	until := time.Now().Add(peerUnreachableBackoffTTL)
	s.peerUnreachableMu.Lock()
	if s.peerUnreachableUntil == nil {
		s.peerUnreachableUntil = make(map[string]time.Time)
	}
	if controllerID != "" && peerAddr != "" {
		s.peerUnreachableUntil[controllerID+"|"+peerAddr] = until
	}
	if peerAddr != "" {
		s.peerUnreachableUntil["@"+peerAddr] = until
	}
	s.peerUnreachableMu.Unlock()
}

func (s *Server) clearPeerUnreachable(controllerID, peerAddr string) {
	if s == nil {
		return
	}
	controllerID = strings.TrimSpace(controllerID)
	peerAddr = strings.TrimSpace(peerAddr)
	if controllerID == "" && peerAddr == "" {
		return
	}
	s.peerUnreachableMu.Lock()
	if s.peerUnreachableUntil != nil {
		if controllerID != "" && peerAddr != "" {
			delete(s.peerUnreachableUntil, controllerID+"|"+peerAddr)
		}
		if peerAddr != "" {
			delete(s.peerUnreachableUntil, "@"+peerAddr)
			suffix := "|" + peerAddr
			for key := range s.peerUnreachableUntil {
				if strings.HasSuffix(key, suffix) {
					delete(s.peerUnreachableUntil, key)
				}
			}
		}
		if controllerID != "" {
			prefix := controllerID + "|"
			for key := range s.peerUnreachableUntil {
				if strings.HasPrefix(key, prefix) {
					delete(s.peerUnreachableUntil, key)
				}
			}
		}
	}
	s.peerUnreachableMu.Unlock()
}

func (s *Server) isPeerMarkedUnreachable(controllerID, peerAddr string, now time.Time) bool {
	if s == nil {
		return false
	}
	controllerID = strings.TrimSpace(controllerID)
	peerAddr = strings.TrimSpace(peerAddr)
	if controllerID == "" && peerAddr == "" {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	s.peerUnreachableMu.RLock()
	if len(s.peerUnreachableUntil) == 0 {
		s.peerUnreachableMu.RUnlock()
		return false
	}
	expired := false
	matched := false
	check := func(key string) {
		if key == "" {
			return
		}
		until, ok := s.peerUnreachableUntil[key]
		if !ok {
			return
		}
		if now.Before(until) {
			matched = true
		} else {
			expired = true
		}
	}
	if controllerID != "" && peerAddr != "" {
		check(controllerID + "|" + peerAddr)
	}
	if peerAddr != "" {
		check("@" + peerAddr)
	}
	s.peerUnreachableMu.RUnlock()
	if expired {
		s.peerUnreachableMu.Lock()
		for key, until := range s.peerUnreachableUntil {
			if !now.Before(until) {
				delete(s.peerUnreachableUntil, key)
			}
		}
		s.peerUnreachableMu.Unlock()
	}
	return matched
}

func (s *Server) resolveSlotOwner(ctx context.Context, slot int, forceFresh bool) (slotOwnerTarget, bool) {
	if s == nil || slot < 0 {
		return slotOwnerTarget{}, false
	}
	// Shortcut when this instance is already the admitted leader for the slot.
	if s.runner != nil && s.runner.isExecutionLeader() && s.runner.runnerExecutionSlot() == slot {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: slot, PrimaryScope: slot == 0}, true
	}

	var obs *ExecutionLeaseObservation
	if forceFresh {
		obs = s.observeExecutionLeaseForSlotFresh(slot)
	} else {
		obs = s.observeExecutionLeaseForSlot(slot)
	}
	if obs == nil || obs.State != executionLeaseStateHeld {
		return slotOwnerTarget{Unavailable: obs != nil && obs.State == executionLeaseStateUnavailable}, false
	}
	holderID := strings.TrimSpace(obs.Holder)
	if holderID == "" {
		return slotOwnerTarget{}, false
	}
	if holderID == s.controllerID {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: slot, PrimaryScope: slot == 0}, true
	}

	if !forceFresh {
		s.slotPeerCacheMu.Lock()
		if s.slotPeerCache != nil {
			if entry, ok := s.slotPeerCache[slot]; ok && entry.controllerID == holderID && time.Since(entry.resolvedAt) < slotPeerCacheTTL {
				s.slotPeerCacheMu.Unlock()
				return slotOwnerTarget{
					Local:        false,
					ControllerID: holderID,
					PeerAddr:     entry.peerAddr,
					Slot:         slot,
					PrimaryScope: slot == 0,
				}, true
			}
		}
		s.slotPeerCacheMu.Unlock()
	}

	type controllerInstanceReader interface {
		ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	}
	reader, ok := s.store.(controllerInstanceReader)
	if !ok {
		return slotOwnerTarget{}, false
	}
	instances, err := reader.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		return slotOwnerTarget{}, false
	}
	for _, inst := range instances {
		if inst.ID == holderID && s.validatePeerTargetAddr(inst.InternalAddr) {
			s.slotPeerCacheMu.Lock()
			if s.slotPeerCache == nil {
				s.slotPeerCache = make(map[int]slotPeerCacheEntry)
			}
			s.slotPeerCache[slot] = slotPeerCacheEntry{
				controllerID: holderID,
				peerAddr:     strings.TrimSpace(inst.InternalAddr),
				resolvedAt:   time.Now(),
			}
			s.slotPeerCacheMu.Unlock()
			return slotOwnerTarget{
				Local:        false,
				ControllerID: holderID,
				PeerAddr:     strings.TrimSpace(inst.InternalAddr),
				Slot:         slot,
				PrimaryScope: slot == 0,
			}, true
		}
	}
	return slotOwnerTarget{}, false
}

func (s *Server) lookupTestRoutingInfo(ctx context.Context, idOrRefKey string) (storage.TestRoutingInfo, error) {
	if s == nil || s.store == nil {
		return storage.TestRoutingInfo{}, nil
	}
	type testRoutingLookupStore interface {
		LookupTestRoutingInfoContext(ctx context.Context, idOrRefKey string) (storage.TestRoutingInfo, error)
	}
	if lookup, ok := s.store.(testRoutingLookupStore); ok {
		return lookup.LookupTestRoutingInfoContext(ctx, idOrRefKey)
	}
	type testContextReader interface {
		GetTestContext(ctx context.Context, id string) (*storage.TestRecord, error)
	}
	if reader, ok := s.store.(testContextReader); ok {
		if rec, err := reader.GetTestContext(ctx, idOrRefKey); err == nil && rec != nil {
			return storage.TestRoutingInfo{
				ID:             rec.ID,
				ExecutionSlot:  rec.ExecutionSlot,
				Status:         rec.Status,
				PlacementState: rec.PlacementState,
				GrantSlot:      rec.GrantSlot,
				IntendedSlot:   rec.IntendedSlot,
				Exists:         true,
			}, nil
		}
		return storage.TestRoutingInfo{}, nil
	}
	if rec, err := s.store.GetTest(idOrRefKey); err == nil && rec != nil {
		return storage.TestRoutingInfo{
			ID:             rec.ID,
			ExecutionSlot:  rec.ExecutionSlot,
			Status:         rec.Status,
			PlacementState: rec.PlacementState,
			GrantSlot:      rec.GrantSlot,
			IntendedSlot:   rec.IntendedSlot,
			Exists:         true,
		}, nil
	}
	return storage.TestRoutingInfo{}, nil
}

func (s *Server) resolveTargetForSlot(ctx context.Context, slot int, primaryFallbackOnMissing bool, localFallback bool, forceFresh bool) slotOwnerTarget {
	if target, ok := s.resolveSlotOwner(ctx, slot, forceFresh); ok {
		return target
	}
	if localFallback {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: slot}
	}
	if primaryFallbackOnMissing && slot > 0 {
		if target, ok := s.resolveSlotOwner(ctx, 0, forceFresh); ok {
			return target
		}
		return slotOwnerTarget{Unavailable: true, Slot: 0, PrimaryScope: true}
	}
	return slotOwnerTarget{Unavailable: true, Slot: slot, PrimaryScope: slot == 0}
}

func (s *Server) resolveRouteOwnerTarget(ctx context.Context, r *http.Request, spec routeClassSpec, forceFresh bool) slotOwnerTarget {
	if s == nil || !s.scaleOutEnabled || spec.Class == routeClassAny {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID}
	}
	_, isPeer := verifiedPeerFromContext(r.Context())
	switch spec.Class {
	case routeClassPrimary:
		return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
	case routeClassSessionCreate:
		return s.pickSessionCreateTarget(ctx, isPeer, forceFresh)
	case routeClassSessionOwner:
		return s.resolveSessionOwnerTarget(ctx, r, spec, forceFresh)
	case routeClassGeneratorOwner:
		slot := s.resolveGeneratorOwnerSlot(ctx, r, forceFresh)
		return s.resolveTargetForSlot(ctx, slot, false, false, forceFresh)
	case routeClassPoolOwner:
		slot := s.resolvePoolOwnerSlot(ctx, r)
		return s.resolveTargetForSlot(ctx, slot, false, false, forceFresh)
	case routeClassTestOwner:
		idOrRef := ""
		if r != nil {
			idOrRef = strings.TrimSpace(r.PathValue("id"))
		}
		info, err := s.lookupTestRoutingInfo(ctx, idOrRef)
		if err != nil || !info.Exists {
			return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
		}
		ps := effectivePlacementState(info.PlacementState, info.Status, info.ExecutionSlot)
		if !isTerminalTestStatus(info.Status) {
			if ps != "in_window" {
				return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
			}
			if spec.DirectFanoutIfHealthy && s.isFanoutHealthy() {
				return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: info.ExecutionSlot}
			}
			return s.resolveTargetForSlot(ctx, info.ExecutionSlot, false, false, forceFresh)
		}
		// Terminal test policies:
		switch spec.TerminalPolicy {
		case terminalTestPrimaryOnly:
			return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
		case terminalTestLocalDurable:
			return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: info.ExecutionSlot}
		case terminalTestPreferSlotFallbackLocal:
			return s.resolveTargetForSlot(ctx, info.ExecutionSlot, false, true, forceFresh)
		case terminalTestPreferSlotFallbackPrimary:
			return s.resolveTargetForSlot(ctx, info.ExecutionSlot, true, false, forceFresh)
		case terminalTestInWindowPreferSlotFallbackPrimary:
			if ps == "in_window" {
				return s.resolveTargetForSlot(ctx, info.ExecutionSlot, true, false, forceFresh)
			}
			return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
		default:
			if ps == "in_window" {
				return s.resolveTargetForSlot(ctx, info.ExecutionSlot, false, false, forceFresh)
			}
			return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
		}
	default:
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID}
	}
}

func (s *Server) localWrappingKeyHealthyForSessions() bool {
	if s == nil {
		return false
	}
	wk := s.controllerWrappingKeyStatus()
	return wk == "" || wk == "unconfigured" || wk == "healthy"
}

func instanceWrappingKeyHealthyForSessions(status string) bool {
	status = strings.TrimSpace(status)
	return status == "" || status == "unconfigured" || status == "healthy"
}

func (s *Server) pickSessionCreateTarget(ctx context.Context, isPeer bool, forceFresh bool) slotOwnerTarget {
	if s == nil {
		return slotOwnerTarget{Unavailable: true, PrimaryScope: true}
	}
	if isPeer {
		slot := 0
		if s.runner != nil {
			slot = s.runner.runnerExecutionSlot()
		}
		hasSlot := (!s.haExecution || s.leadership == nil || s.leadership.IsLeader()) && slot >= 0
		saturated := s.isControllerLoadSaturated()
		if hasSlot && !s.shutdownRequested() && s.localWrappingKeyHealthyForSessions() &&
			!s.isSlotDrainingOrRetired(slot) && s.isSlotOpenForPlacement(slot) &&
			!saturated {
			return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: slot, PrimaryScope: slot == 0}
		}
		if hasSlot && saturated {
			s.triggerControllerInstanceHeartbeat()
		}
		return slotOwnerTarget{Unavailable: true, Slot: slot, PrimaryScope: slot == 0}
	}

	type controllerInstanceReader interface {
		ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	}
	type candidate struct {
		slot      int
		accepting bool
		loadMilli int64
		target    slotOwnerTarget
	}

	var candidates []candidate
	sawOpenSlotInstance := false
	sawAcceptingCandidate := false
	placementThreshold := defaultControllerScalingSettings().PlacementThreshold
	if s.runner != nil {
		if t := s.runner.GetSystemSettings().ControllerScaling.PlacementThreshold; t > 0 {
			placementThreshold = t
		}
	}
	if reader, ok := s.store.(controllerInstanceReader); ok {
		if instances, err := reader.ListLiveControllerInstancesContext(ctx); err == nil {
			for _, inst := range instances {
				if inst.ExecutionSlot == nil || *inst.ExecutionSlot < 0 {
					continue
				}
				state := strings.TrimSpace(inst.State)
				if state == "retiring" || state == "standby" || state == "draining" || state == "" {
					continue
				}
				if !instanceWrappingKeyHealthyForSessions(inst.WrappingKeyStatus) {
					continue
				}
				slot := *inst.ExecutionSlot
				if !s.isSlotOpenForPlacement(slot) {
					continue
				}
				sawOpenSlotInstance = true
				target, ownerOK := s.resolveSlotOwner(ctx, slot, forceFresh)
				if !ownerOK {
					if forceFresh && target.Unavailable {
						break
					}
					continue
				}
				if target.ControllerID != inst.ID {
					continue
				}
				if target.Local {
					if s.shutdownRequested() || !s.localWrappingKeyHealthyForSessions() || s.isControllerLoadSaturated() {
						continue
					}
				} else {
					if !validatePeerInternalAddr(target.PeerAddr) {
						continue
					}
					if s.isPeerMarkedUnreachable(target.ControllerID, target.PeerAddr, time.Now()) {
						continue
					}
				}
				if state != "accepting" || float64(inst.LoadScoreMilli)/1000.0 >= placementThreshold {
					continue
				}
				sawAcceptingCandidate = true
				candidates = append(candidates, candidate{
					slot:      slot,
					accepting: true,
					loadMilli: inst.LoadScoreMilli,
					target:    target,
				})
			}
		}
	}

	if sawOpenSlotInstance && !sawAcceptingCandidate {
		s.recordSessionLoadRefusal(ctx)
	}
	if sawOpenSlotInstance && len(candidates) == 0 {
		return slotOwnerTarget{Unavailable: true, PrimaryScope: true}
	}

	if len(candidates) > 0 {
		sort.Slice(candidates, func(i, j int) bool {
			a, b := candidates[i], candidates[j]
			if a.accepting != b.accepting {
				return a.accepting
			}
			if a.loadMilli != b.loadMilli {
				return a.loadMilli < b.loadMilli
			}
			// Prefer lowest worker slot (>= 1) before primary slot 0 on tie.
			if (a.slot >= 1) != (b.slot >= 1) {
				return a.slot >= 1
			}
			if a.slot != b.slot {
				return a.slot < b.slot
			}
			return a.target.ControllerID < b.target.ControllerID
		})
		return candidates[0].target
	}

	// Fallback when registry heartbeats haven't landed yet: prefer any open live worker slot >= 1, else primary slot 0.
	maxSlots := s.effectiveMaxSlots()
	if maxSlots < 1 {
		maxSlots = 1
	}
	localHealthOK := !s.shutdownRequested() && s.localWrappingKeyHealthyForSessions() && !s.isControllerLoadSaturated()
	for slot := 1; slot < maxSlots; slot++ {
		if !s.isSlotOpenForPlacement(slot) {
			continue
		}
		if target, ok := s.resolveSlotOwner(ctx, slot, forceFresh); ok {
			if target.Local && !localHealthOK {
				continue
			}
			if !target.Local && s.isPeerMarkedUnreachable(target.ControllerID, target.PeerAddr, time.Now()) {
				continue
			}
			return target
		}
	}
	target := s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
	if target.Local && !target.Unavailable && !localHealthOK {
		if s.isControllerLoadSaturated() {
			s.triggerControllerInstanceHeartbeat()
		}
		s.recordSessionLoadRefusal(ctx)
		return slotOwnerTarget{Unavailable: true, PrimaryScope: true}
	}
	return target
}

func requestSessionID(r *http.Request, spec routeClassSpec) string {
	if r == nil {
		return ""
	}
	if spec.PeeksReplaySessionID {
		if peeked, ok := peekedReplaySessionIDFromContext(r.Context()); ok {
			return strings.TrimSpace(peeked)
		}
		return ""
	}
	if sid := strings.TrimSpace(r.PathValue("session_id")); sid != "" {
		return sid
	}
	if id := strings.TrimSpace(r.PathValue("id")); id != "" {
		return id
	}
	return ""
}

type sweptReplaySessionTombstoneStore interface {
	LookupSweptReplaySessionTombstone(sessionID string) (storage.SweptReplaySessionTombstone, bool)
}

func (s *Server) lookupSweptDeadSessionTombstone(ctx context.Context, sessionID string) (storage.SweptReplaySessionTombstone, bool) {
	if s == nil || !s.scaleOutEnabled || strings.TrimSpace(sessionID) == "" {
		return storage.SweptReplaySessionTombstone{}, false
	}
	if tombReader, ok := s.store.(sweptReplaySessionTombstoneStore); ok && tombReader != nil {
		if tomb, found := tombReader.LookupSweptReplaySessionTombstone(sessionID); found {
			return tomb, true
		}
	}
	if s.cache != nil {
		if raw, ok, err := s.cache.GetCollectorSnapshot(ctx, deadReplaySessionTombstoneCachePrefix+strings.TrimSpace(sessionID)); err == nil && ok && len(raw) > 0 {
			var tomb storage.SweptReplaySessionTombstone
			if json.Unmarshal(raw, &tomb) == nil && tomb.SessionID != "" && tomb.ExpiresAt.After(time.Now().UTC()) {
				return tomb, true
			}
		}
	}
	return storage.SweptReplaySessionTombstone{}, false
}

func (s *Server) resolveSessionOwnerTarget(ctx context.Context, r *http.Request, spec routeClassSpec, forceFresh bool) slotOwnerTarget {
	if s == nil {
		return slotOwnerTarget{Local: true}
	}
	sessionID := requestSessionID(r, spec)
	if spec.PeeksReplaySessionID && sessionID == "" {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID}
	}
	if sessionID == "" {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID}
	}
	lookup, ok := s.store.(replaySessionLeaseLookupStore)
	if !ok {
		return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
	}
	info, err := lookup.LookupReplaySessionLeaseContext(ctx, sessionID)
	if err != nil {
		return s.resolveTargetForSlot(ctx, 0, false, false, forceFresh)
	}
	if !info.Exists {
		if tomb, ok := s.lookupSweptDeadSessionTombstone(ctx, sessionID); ok {
			if r != nil && r.URL != nil && r.URL.Path == "/api/v1/support/requests" {
				return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: tomb.ExecutionSlot}
			}
			if spec.RetainedReadLocalFallback && r != nil && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/convert") {
				hasLocator, convErr := s.hasDurableBrowserRecordingSaveLocator(sessionID)
				if convErr != nil {
					return slotOwnerTarget{
						Unavailable:  true,
						Slot:         tomb.ExecutionSlot,
						PrimaryScope: tomb.ExecutionSlot == 0,
					}
				}
				if hasLocator {
					return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: tomb.ExecutionSlot}
				}
			}
			return slotOwnerTarget{
				SessionHostLost:  true,
				SessionProjectID: tomb.ProjectID,
				Slot:             tomb.ExecutionSlot,
			}
		}
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID}
	}
	if info.Expired {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID}
	}

	var obs *ExecutionLeaseObservation
	if forceFresh {
		obs = s.observeExecutionLeaseForSlotFresh(info.ExecutionSlot)
	} else {
		obs = s.observeExecutionLeaseForSlot(info.ExecutionSlot)
		if obs == nil || obs.State != executionLeaseStateHeld || (info.ExecutionLeaseOwner != "" && !storage.SameExecutionLeaseProcess(obs.ownerToken, info.ExecutionLeaseOwner)) {
			obs = s.observeExecutionLeaseForSlotFresh(info.ExecutionSlot)
		}
	}
	if obs == nil || obs.State == executionLeaseStateUnavailable {
		return slotOwnerTarget{
			Unavailable:  true,
			Slot:         info.ExecutionSlot,
			PrimaryScope: info.ExecutionSlot == 0,
		}
	}
	hostAlive := obs.State == executionLeaseStateHeld && (info.ExecutionLeaseOwner == "" || storage.SameExecutionLeaseProcess(obs.ownerToken, info.ExecutionLeaseOwner))
	if hostAlive {
		return s.resolveTargetForSlot(ctx, info.ExecutionSlot, false, false, forceFresh)
	}
	if r != nil && r.URL != nil && r.URL.Path == "/api/v1/support/requests" {
		return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: info.ExecutionSlot}
	}

	if spec.RetainedReadLocalFallback {
		if r != nil && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/convert") {
			hasLocator, convErr := s.hasDurableBrowserRecordingSaveLocator(sessionID)
			if convErr != nil {
				return slotOwnerTarget{
					Unavailable:  true,
					Slot:         info.ExecutionSlot,
					PrimaryScope: info.ExecutionSlot == 0,
				}
			}
			if hasLocator {
				return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: info.ExecutionSlot}
			}
		} else if info.State == "retained" && s.replayArtifacts != nil && s.replayArtifacts.store != nil {
			receipt, recErr := s.replayArtifacts.store.GetReplayArtifactReceipt(ctx, sessionID, normalizeProjectID(info.ProjectID))
			if recErr == nil && receipt != nil {
				return slotOwnerTarget{Local: true, ControllerID: s.controllerID, Slot: info.ExecutionSlot}
			}
			if recErr != nil && !errors.Is(recErr, sql.ErrNoRows) {
				return slotOwnerTarget{
					Unavailable:  true,
					Slot:         info.ExecutionSlot,
					PrimaryScope: info.ExecutionSlot == 0,
				}
			}
		}
	}
	return slotOwnerTarget{
		SessionHostLost:  true,
		SessionProjectID: info.ProjectID,
		Slot:             info.ExecutionSlot,
	}
}

func writeSessionHostLost(w http.ResponseWriter) {
	writeJSON(w, http.StatusGone, map[string]any{
		"error": "session host controller was lost; start a new session",
		"code":  "session_host_lost",
	})
}

func (s *Server) handleSessionHostLost(w http.ResponseWriter, r *http.Request, method, path string, spec routeClassSpec, projectID string, next http.Handler) {
	lostHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSessionHostLost(w)
	})
	if s == nil {
		lostHandler.ServeHTTP(w, r)
		return
	}
	normalizedProject := normalizeProjectID(projectID)
	lookup := func(*http.Request) (string, int, string) {
		return normalizedProject, 0, ""
	}
	switch {
	case strings.HasPrefix(path, "/api/v1/script-debug/sessions/") || strings.HasPrefix(path, "/api/v1/replay/sessions/"):
		profile := "scriptDebugSessionEditAuth"
		if method == http.MethodGet {
			profile = "scriptDebugSessionViewAuth"
		}
		h := s.specializedProjectScopedAuth(profile, lookup, "", withDebugAuthSettings(s.debugHTTPAuthSettings))(lostHandler)
		if method == http.MethodGet && strings.HasSuffix(path, "/export") {
			h = hideHARAccessDenials(h)
		}
		h.ServeHTTP(w, r)
	case strings.HasPrefix(path, "/api/v1/browser-replay/sessions/"):
		profile := "browserReplaySessionEditAuth"
		if method == http.MethodGet && !strings.HasSuffix(path, "/har") && !strings.HasSuffix(path, "/evidence") {
			profile = "browserReplaySessionViewAuth"
		}
		s.specializedProjectScopedAuth(profile, lookup, "")(lostHandler).ServeHTTP(w, r)
	case strings.HasPrefix(path, "/api/v1/browser-recorder/sessions/"):
		profile := "browserRecordingSessionEditAuth"
		if method == http.MethodGet && !strings.HasSuffix(path, "/storage-state") {
			profile = "browserRecordingSessionViewAuth"
		}
		s.specializedProjectScopedAuth(profile, lookup, "script_builder.browser_recording")(lostHandler).ServeHTTP(w, r)
	case path == "/api/v1/scripts/browser-to-http/preview" || (strings.HasPrefix(path, "/api/v1/scripts/") && strings.HasSuffix(path, "/diagnose-replay")):
		requestLookup := resolveScriptProjectID
		if path == "/api/v1/scripts/browser-to-http/preview" {
			requestLookup = resolveBrowserToHTTPPreviewProjectID
		}
		reqProjectID, lookupStatus, _ := requestLookup(r, s.store)
		if r.GetBody != nil {
			if fresh, err := r.GetBody(); err == nil {
				if r.Body != nil {
					_ = r.Body.Close()
				}
				r.Body = fresh
			}
		}
		if lookupStatus != 0 || normalizeProjectID(reqProjectID) != normalizedProject {
			if next != nil {
				next.ServeHTTP(w, r)
				return
			}
			writeError(w, http.StatusNotFound, "script not found")
			return
		}
		base := projectScopedAuthMiddleware(
			s.authSettingsForRequest,
			s.store,
			s.cache,
			[]string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin},
			[]string{RoleEditor, RoleProjectAdmin},
			func(req *http.Request) (string, int, string) {
				return requestLookup(req, s.store)
			},
			withAuthAuditRecorder(s),
			withLocalAuthGeneration(s.activeLocalAuthGeneration),
			withRateLimitFallback(s.allowLocalRateLimit),
		)
		s.projectMutationCoordinatedAuth(base)(lostHandler).ServeHTTP(w, r)
	case path == "/api/v1/support/requests":
		baseAuth := authMiddleware(s.authSettingsForRequest, s.store, s.cache, withAuthAuditRecorder(s), withLocalAuthGeneration(s.activeLocalAuthGeneration), withDebugAuthSettings(s.debugHTTPAuthSettings), withRateLimitFallback(s.allowLocalRateLimit))
		s.projectMutationCoordinatedAuth(baseAuth)(lostHandler).ServeHTTP(w, r)
	default:
		base := projectScopedAuthMiddleware(
			s.authSettingsForRequest,
			s.store,
			s.cache,
			[]string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin},
			[]string{RoleEditor, RoleProjectAdmin},
			lookup,
			withAuthAuditRecorder(s),
			withLocalAuthGeneration(s.activeLocalAuthGeneration),
			withRateLimitFallback(s.allowLocalRateLimit),
		)
		s.projectMutationCoordinatedAuth(base)(lostHandler).ServeHTTP(w, r)
	}
}

func (s *Server) preflightAuthenticateForForward(w http.ResponseWriter, r *http.Request, spec routeClassSpec) bool {
	if s == nil {
		return true
	}
	switch spec.AuthProfile {
	case routeAuthPublic:
		if spec.RequiresCollectorToken && extractAPIKey(r) == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return false
		}
		return true
	case routeAuthCI:
		if rawBearer, present := extractCIBearer(r); present {
			if _, err := s.verifyCIBearer(rawBearer); err != nil {
				s.recordAuthDenial(r, authResolution{}, http.StatusUnauthorized, err.Error())
				writeError(w, http.StatusUnauthorized, err.Error())
				return false
			}
			return true
		}
	}

	opts := authMiddlewareOptions{
		localAuthGeneration: s.activeLocalAuthGeneration,
		debugAuthSettings:   s.debugHTTPAuthSettings,
	}
	current, settingsErr := opts.requestSettings(r, s.authSettingsForRequest, s.store)
	if settingsErr != nil {
		writeError(w, http.StatusServiceUnavailable, "authentication settings unavailable")
		return false
	}
	if _, _, ok := devPreviewResolutionForRequest(current, r); ok {
		return true
	}
	if isAuthBypassMode(current.Mode) {
		return true
	}
	resolution, err := resolveRequestAuthPreflight(r, current, s.store, opts.localAuthGeneration())
	if err != nil {
		s.recordAuthDenial(r, authResolution{}, http.StatusUnauthorized, err.Error())
		writeError(w, http.StatusUnauthorized, err.Error())
		return false
	}
	if !enforceServiceAccountRateLimit(w, r, s.cache, resolution.ServiceAccount, s.allowLocalRateLimit) {
		return false
	}
	return true
}

func effectiveForwardMaxBodyBytes(r *http.Request) int64 {
	if limit := requestMaxBodyBytes(r); limit > 0 {
		return limit
	}
	return defaultMaxRequestBodyBytes
}

func rejectUnexpectedNonEntityBody(w http.ResponseWriter, r *http.Request) bool {
	if r == nil {
		return true
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	default:
		return true
	}
	if r.ContentLength > 0 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%s request must not include a body", r.Method))
		return false
	}
	if r.Body != nil && r.Body != http.NoBody && r.ContentLength < 0 {
		var buf [1]byte
		n, err := r.Body.Read(buf[:])
		if n > 0 {
			_ = r.Body.Close()
			writeError(w, http.StatusBadRequest, fmt.Sprintf("%s request must not include a body", r.Method))
			return false
		}
		if err != nil && !errors.Is(err, io.EOF) {
			_ = r.Body.Close()
			writeError(w, http.StatusBadRequest, "failed to inspect request body")
			return false
		}
		_ = r.Body.Close()
		r.Body = http.NoBody
		r.ContentLength = 0
	}
	return true
}

func readAndRewindJSONBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r == nil || r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return nil, true
	}
	limit := effectiveForwardMaxBodyBytes(r)
	if r.ContentLength > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds size limit")
		return nil, false
	}
	bounded := http.MaxBytesReader(w, r.Body, limit)
	raw, err := io.ReadAll(bounded)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds size limit")
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "failed to read request body")
		return nil, false
	}
	_ = bounded.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	r.ContentLength = int64(len(raw))
	return raw, true
}

func peekReplaySessionIDFromBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, ok := readAndRewindJSONBody(w, r)
	if !ok || len(raw) == 0 {
		return "", ok
	}
	var payload struct {
		ReplaySessionID string `json:"replay_session_id"`
	}
	_ = json.Unmarshal(raw, &payload)
	return strings.TrimSpace(payload.ReplaySessionID), true
}

func peekPoolIDFromBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, ok := readAndRewindJSONBody(w, r)
	if !ok || len(raw) == 0 {
		return "", ok
	}
	var payload struct {
		FleetPoolID string `json:"fleet_pool_id"`
	}
	_ = json.Unmarshal(raw, &payload)
	return strings.TrimSpace(payload.FleetPoolID), true
}

func peekGeneratorTargetFromBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, ok := readAndRewindJSONBody(w, r)
	if !ok || len(raw) == 0 {
		return "", ok
	}
	var payload struct {
		GeneratorID string `json:"generator_id"`
		Target      string `json:"target"`
	}
	_ = json.Unmarshal(raw, &payload)
	return firstNonEmpty(strings.TrimSpace(payload.GeneratorID), strings.TrimSpace(payload.Target)), true
}

func isWebSocketUpgradeRequest(r *http.Request) bool {
	return r != nil && strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
}

func effectiveLongPeerWindow() time.Duration {
	window := forwardedPeerWriteMinWindow
	if uploadAndProcessWindow := largeUploadReadWindow + harImportProcessingTimeout + 15*time.Second; uploadAndProcessWindow > window {
		window = uploadAndProcessWindow
	}
	if archiveWindow := configuredArchiveMaterializationTimeout() + 15*time.Second; archiveWindow > window {
		window = archiveWindow
	}
	return window
}

func extendLongSyncWriteDeadline(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}
	writeDeadline := time.Now().Add(effectiveLongPeerWindow())
	if callerDeadline, ok := r.Context().Deadline(); ok && callerDeadline.Before(writeDeadline) {
		writeDeadline = callerDeadline
	}
	_ = http.NewResponseController(w).SetWriteDeadline(writeDeadline)
}

func extendForwardedPeerDeadlines(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}
	if isWebSocketUpgradeRequest(r) {
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Time{})
		_ = controller.SetWriteDeadline(time.Time{})
		return
	}
	grantLargeUploadWindow(w, r)
	extendLongSyncWriteDeadline(w, r)
}

type peerDialError struct {
	err error
}

func (e *peerDialError) Error() string { return e.err.Error() }
func (e *peerDialError) Unwrap() error { return e.err }

func isPeerDialError(err error) bool {
	var target *peerDialError
	return errors.As(err, &target)
}

func isLongForwardedSyncRoute(path string) bool {
	switch path {
	case "/api/v1/scripts/replay",
		"/api/v1/scripts/{id}/replay",
		"/api/v1/scripts/import/har",
		"/api/v1/scripts/import/salesforce",
		"/api/v1/scripts/import/recorder/replay",
		"/api/v1/scripts/import/enterprise-script-archive",
		"/api/v1/scripts/import/enterprise-script-archive/save",
		"/api/v1/scripts/import/enterprise-script-archive/validate",
		"/api/v1/scripts/import/bruno/inspect",
		"/api/v1/scripts/import/bruno/commit",
		"/api/v1/scripts/import/jmeter",
		"/api/v1/scripts/import/jmeter/validate",
		"/api/v1/scripts/import/jmeter/save",
		"/api/v1/scripts/{id}/diagnose-replay",
		"/api/v1/scripts/browser-to-http/preview",
		"/api/v1/browser-recorder/sessions",
		"/api/v1/browser-recorder/sessions/{id}/convert",
		"/api/v1/browser-recorder/sessions/{id}/convert/preview",
		"/api/v1/browser-recorder/sessions/{id}/verify",
		"/api/v1/browser-recorder/sessions/{id}/export",
		"/api/v1/recorder/{id}/convert",
		"/api/v1/recorder/{id}/convert/preview",
		"/api/v1/recorder/{id}/export",
		"/api/v1/browser-replay/sessions/{session_id}/har",
		"/api/v1/browser-replay/sessions/{session_id}/evidence",
		"/api/v1/scripts/authoring/sessions",
		"/api/v1/scripts/authoring/sessions/{id}",
		"/api/v1/tests/import",
		"/api/v1/tests/{id}/start",
		"/api/v1/ci/runs",
		"/api/v1/execution-plans/{id}/runs",
		"/api/v1/remotes/{id}/runs",
		"/api/v1/library/import",
		"/api/v1/library/import/archive",
		"/api/v1/library/remotes/{id}/pull",
		"/api/v1/library/remotes/{id}/push",
		"/api/v1/archives/retention/apply",
		"/api/v1/integrations/github/sync-jobs",
		"/api/v1/scripts/{id}/github/push",
		"/api/v1/scripts/import/{id}/assets/upload",
		"/api/v1/scripts/import/{id}/java-classpath/upload",
		"/api/v1/scripts/import/{id}/device-app/upload",
		"/api/v1/scripts/import/{id}/java-compile",
		"/api/v1/scripts/browser-replay/sessions",
		"/api/v1/scripts/debug/concurrency/preflight",
		"/api/v1/scripts/debug/sessions",
		"/api/v1/scripts/replay/sessions",
		"/api/v1/scripts/{id}/browser-replay/sessions",
		"/api/v1/scripts/{id}/calibrate-goal",
		"/api/v1/scripts/{id}/debug/concurrency/preflight",
		"/api/v1/scripts/{id}/debug/sessions",
		"/api/v1/scripts/{id}/replay/sessions":
		return true
	}
	if routePathTemplateMatches("/api/v1/tests/{id}/start", path) ||
		routePathTemplateMatches("/api/v1/execution-plans/{id}/runs", path) ||
		routePathTemplateMatches("/api/v1/remotes/{id}/runs", path) ||
		routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/convert", path) ||
		routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/convert/preview", path) ||
		routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/verify", path) ||
		routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/export", path) ||
		routePathTemplateMatches("/api/v1/recorder/{id}/convert", path) ||
		routePathTemplateMatches("/api/v1/recorder/{id}/convert/preview", path) ||
		routePathTemplateMatches("/api/v1/recorder/{id}/export", path) ||
		routePathTemplateMatches("/api/v1/browser-replay/sessions/{session_id}/har", path) ||
		routePathTemplateMatches("/api/v1/browser-replay/sessions/{session_id}/evidence", path) ||
		routePathTemplateMatches("/api/v1/scripts/authoring/sessions/{id}", path) ||
		routePathTemplateMatches("/api/v1/scripts/{id}/browser-replay/sessions", path) ||
		routePathTemplateMatches("/api/v1/scripts/{id}/calibrate-goal", path) ||
		routePathTemplateMatches("/api/v1/scripts/{id}/debug/concurrency/preflight", path) ||
		routePathTemplateMatches("/api/v1/scripts/{id}/debug/sessions", path) ||
		routePathTemplateMatches("/api/v1/scripts/{id}/replay/sessions", path) ||
		routePathTemplateMatches("/api/v1/library/remotes/{id}/pull", path) ||
		routePathTemplateMatches("/api/v1/library/remotes/{id}/push", path) ||
		routePathTemplateMatches("/api/v1/scripts/{id}/github/push", path) ||
		routePathTemplateMatches("/api/v1/scripts/import/{id}/assets/upload", path) ||
		routePathTemplateMatches("/api/v1/scripts/import/{id}/java-classpath/upload", path) ||
		routePathTemplateMatches("/api/v1/scripts/import/{id}/device-app/upload", path) ||
		routePathTemplateMatches("/api/v1/scripts/import/{id}/java-compile", path) {
		return true
	}
	if strings.HasPrefix(path, "/api/v1/scripts/import/") {
		if strings.HasSuffix(path, "/support-matrix") || strings.HasSuffix(path, "/source") || strings.HasSuffix(path, "/settings/fields") {
			return false
		}
		return true
	}
	return strings.HasPrefix(path, "/api/v1/scripts/") && (strings.HasSuffix(path, "/replay") || strings.HasSuffix(path, "/diagnose-replay"))
}

func isLongForwardedSyncRouteForMethod(method, path string) bool {
	if path == "" {
		return false
	}
	trimmedMethod := strings.TrimSpace(method)
	if trimmedMethod != "" && !strings.EqualFold(trimmedMethod, http.MethodPost) {
		if path == "/api/v1/execution-plans/{id}/runs" ||
			routePathTemplateMatches("/api/v1/execution-plans/{id}/runs", path) ||
			path == "/api/v1/remotes/{id}/runs" ||
			routePathTemplateMatches("/api/v1/remotes/{id}/runs", path) ||
			path == "/api/v1/integrations/github/sync-jobs" ||
			path == "/api/v1/browser-recorder/sessions" ||
			path == "/api/v1/browser-recorder/sessions/{id}/convert" ||
			path == "/api/v1/browser-recorder/sessions/{id}/convert/preview" ||
			path == "/api/v1/browser-recorder/sessions/{id}/verify" ||
			path == "/api/v1/recorder/{id}/convert" ||
			path == "/api/v1/recorder/{id}/convert/preview" ||
			routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/convert", path) ||
			routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/convert/preview", path) ||
			routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/verify", path) ||
			routePathTemplateMatches("/api/v1/recorder/{id}/convert", path) ||
			routePathTemplateMatches("/api/v1/recorder/{id}/convert/preview", path) ||
			path == "/api/v1/scripts/authoring/sessions" ||
			path == "/api/v1/scripts/browser-replay/sessions" ||
			path == "/api/v1/scripts/debug/concurrency/preflight" ||
			path == "/api/v1/scripts/debug/sessions" ||
			path == "/api/v1/scripts/replay/sessions" ||
			path == "/api/v1/scripts/{id}/browser-replay/sessions" ||
			path == "/api/v1/scripts/{id}/calibrate-goal" ||
			path == "/api/v1/scripts/{id}/debug/concurrency/preflight" ||
			path == "/api/v1/scripts/{id}/debug/sessions" ||
			path == "/api/v1/scripts/{id}/replay/sessions" ||
			routePathTemplateMatches("/api/v1/scripts/{id}/browser-replay/sessions", path) ||
			routePathTemplateMatches("/api/v1/scripts/{id}/calibrate-goal", path) ||
			routePathTemplateMatches("/api/v1/scripts/{id}/debug/concurrency/preflight", path) ||
			routePathTemplateMatches("/api/v1/scripts/{id}/debug/sessions", path) ||
			routePathTemplateMatches("/api/v1/scripts/{id}/replay/sessions", path) ||
			strings.HasPrefix(path, "/api/v1/scripts/import/") {
			return false
		}
	}
	if trimmedMethod != "" && !strings.EqualFold(trimmedMethod, http.MethodPut) {
		if path == "/api/v1/scripts/authoring/sessions/{id}" ||
			routePathTemplateMatches("/api/v1/scripts/authoring/sessions/{id}", path) {
			return false
		}
	}
	if trimmedMethod != "" && !strings.EqualFold(trimmedMethod, http.MethodGet) {
		if path == "/api/v1/browser-recorder/sessions/{id}/export" ||
			routePathTemplateMatches("/api/v1/browser-recorder/sessions/{id}/export", path) ||
			path == "/api/v1/recorder/{id}/export" ||
			routePathTemplateMatches("/api/v1/recorder/{id}/export", path) ||
			path == "/api/v1/browser-replay/sessions/{session_id}/har" ||
			routePathTemplateMatches("/api/v1/browser-replay/sessions/{session_id}/har", path) ||
			path == "/api/v1/browser-replay/sessions/{session_id}/evidence" ||
			routePathTemplateMatches("/api/v1/browser-replay/sessions/{session_id}/evidence", path) {
			return false
		}
	}
	return isLongForwardedSyncRoute(path)
}

func isLongSyncExecutionRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	path := r.URL.Path
	if _, p, ok := splitMethodPath(r.Pattern); ok && p != "" {
		path = p
	}
	return isLongForwardedSyncRouteForMethod(r.Method, path)
}

func (s *Server) buildPeerHTTPTransport(headerTimeout time.Duration) (*http.Transport, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.MaxIdleConns = 256
	tr.MaxIdleConnsPerHost = 64
	tr.IdleConnTimeout = 90 * time.Second
	dialTimeout := peerDialTimeoutFromEnv()
	baseDialer := (&net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := baseDialer(ctx, network, addr)
		if err != nil {
			return nil, &peerDialError{err: err}
		}
		return conn, nil
	}
	tr.TLSHandshakeTimeout = dialTimeout
	tr.ResponseHeaderTimeout = headerTimeout
	caPath := strings.TrimSpace(s.scaleOutPeerCAFile)
	serverName := strings.TrimSpace(s.scaleOutPeerTLSServerName)
	if caPath != "" || serverName != "" {
		tlsCfg := &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: serverName,
		}
		if caPath != "" {
			pemBytes, err := os.ReadFile(caPath)
			if err != nil {
				return nil, fmt.Errorf("read peer CA file %q: %w", caPath, err)
			}
			// SO-36: the peer CA is the only trust anchor. A certificate that
			// chains to a public root does not prove the receiver is a
			// controller, so the system roots are not added.
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pemBytes) {
				return nil, fmt.Errorf("parse certificates from peer CA file %q", caPath)
			}
			tlsCfg.RootCAs = pool
		}
		tr.TLSClientConfig = tlsCfg
	}
	return tr, nil
}

func (s *Server) getPeerHTTPTransport() (*http.Transport, error) {
	s.peerTransportOnce.Do(func() {
		s.peerTransport, s.peerTransportErr = s.buildPeerHTTPTransport(peerHeaderTimeoutFromEnv())
	})
	return s.peerTransport, s.peerTransportErr
}

func (s *Server) getPeerWSHTTPTransport() (*http.Transport, error) {
	s.peerWSTransportOnce.Do(func() {
		base, err := s.getPeerHTTPTransport()
		if err != nil {
			s.peerWSTransportErr = err
			return
		}
		tr := base.Clone()
		tr.ForceAttemptHTTP2 = false
		tr.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
		if tr.TLSClientConfig != nil {
			tlsCfg := tr.TLSClientConfig.Clone()
			tlsCfg.NextProtos = []string{"http/1.1"}
			tr.TLSClientConfig = tlsCfg
		} else {
			tr.TLSClientConfig = &tls.Config{
				MinVersion: tls.VersionTLS12,
				NextProtos: []string{"http/1.1"},
			}
		}
		s.peerWSTransport = tr
	})
	return s.peerWSTransport, s.peerWSTransportErr
}

func (s *Server) getPeerLongHTTPTransport() (*http.Transport, error) {
	s.peerLongTransportOnce.Do(func() {
		timeout := peerHeaderTimeoutFromEnv()
		if window := effectiveLongPeerWindow(); window > timeout {
			timeout = window
		}
		s.peerLongTransport, s.peerLongTransportErr = s.buildPeerHTTPTransport(timeout)
	})
	return s.peerLongTransport, s.peerLongTransportErr
}

var forwardedSingleValueResponseHeaders = []string{
	"X-Content-Type-Options",
	"X-Frame-Options",
	"Referrer-Policy",
	"Content-Security-Policy",
	"Strict-Transport-Security",
	requestIDHeader,
	"Access-Control-Allow-Origin",
	"Access-Control-Allow-Methods",
	"Access-Control-Allow-Headers",
	"Access-Control-Allow-Credentials",
	"Access-Control-Expose-Headers",
	"Access-Control-Max-Age",
}

func deduplicatePeerResponseHeaders(dst http.Header, upstream http.Header) {
	if dst == nil || upstream == nil {
		return
	}
	// Token-merge Vary without duplicating tokens already written at hop == 0.
	if varyVals := upstream.Values("Vary"); len(varyVals) > 0 {
		existing := make(map[string]struct{})
		for _, raw := range dst.Values("Vary") {
			for _, tok := range strings.Split(raw, ",") {
				if trimmed := strings.TrimSpace(tok); trimmed != "" {
					existing[strings.ToLower(trimmed)] = struct{}{}
				}
			}
		}
		var additions []string
		for _, raw := range varyVals {
			for _, tok := range strings.Split(raw, ",") {
				trimmed := strings.TrimSpace(tok)
				if trimmed == "" {
					continue
				}
				lower := strings.ToLower(trimmed)
				if _, seen := existing[lower]; seen {
					continue
				}
				existing[lower] = struct{}{}
				additions = append(additions, trimmed)
			}
		}
		upstream.Del("Vary")
		for _, tok := range additions {
			dst.Add("Vary", tok)
		}
	}
	if hsts := upstream.Get("Strict-Transport-Security"); hsts != "" && dst.Get("Strict-Transport-Security") == "" {
		dst.Set("Strict-Transport-Security", hsts)
	}
	for _, name := range forwardedSingleValueResponseHeaders {
		if dst.Get(name) != "" {
			upstream.Del(name)
		}
	}
}

// verifyPeerHTTPResponse checks the responder's signature. signingKey is the
// exact key this controller signed the request with: a current responder
// signs with the key that verified the request and echoes the request's key
// id, so the pair agrees even while the two rings are mid-rotation (SO-59).
// The ring fallback covers responders that still sign with their active key.
func (s *Server) verifyPeerHTTPResponse(res *http.Response, expectedControllerID string, signingKey []byte) bool {
	if s == nil || s.peerKeyRing == nil || res == nil || res.Request == nil {
		return false
	}
	nonce := strings.TrimSpace(res.Request.Header.Get(peerNonceHeader))
	responder := strings.TrimSpace(res.Header.Get(peerResponseControllerHeader))
	sig := strings.TrimSpace(res.Header.Get(peerResponseSignatureHeader))
	if nonce == "" || responder == "" || sig == "" {
		return false
	}
	if respKeyID := strings.TrimSpace(res.Header.Get(peerResponseKeyIDHeader)); respKeyID != "" {
		if respKeyID != strings.TrimSpace(res.Request.Header.Get(peerKeyIDHeader)) {
			return false
		}
		return verifyPeerResponseSignatureWithKeys(nonce, expectedControllerID, responder, res.StatusCode, sig, signingKey)
	}
	if len(signingKey) > 0 && verifyPeerResponseSignatureWithKeys(nonce, expectedControllerID, responder, res.StatusCode, sig, signingKey) {
		return true
	}
	ring, err := s.peerKeyRing.currentRing()
	if err == nil && verifyPeerResponseSignatureWithRing(ring, nonce, expectedControllerID, responder, res.StatusCode, sig) {
		return true
	}
	if reloaded, ok := s.peerKeyRing.forceReload(); ok {
		return verifyPeerResponseSignatureWithRing(reloaded, nonce, expectedControllerID, responder, res.StatusCode, sig)
	}
	return false
}

func (s *Server) forwardRequestToPeer(w http.ResponseWriter, r *http.Request, target slotOwnerTarget) (peerMismatch bool, maxBytesExceeded bool, transportErr error) {
	if strings.TrimSpace(target.ControllerID) == "" {
		return false, false, errors.New("empty peer controller id")
	}
	if !s.validatePeerTargetAddr(target.PeerAddr) {
		return false, false, errors.New("invalid peer address")
	}
	if s.peerKeyRing == nil {
		return false, false, errors.New("peer key ring unavailable")
	}
	ring, ringErr := s.peerKeyRing.currentRing()
	if ringErr != nil || len(ring.Active) == 0 {
		return false, false, fmt.Errorf("active peer key unavailable: %w", ringErr)
	}
	if r != nil && !isWebSocketUpgradeRequest(r) && r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 {
		if r.GetBody == nil && isRewindableBoundedOwnerRouteBody(r) {
			if _, ok := readAndRewindJSONBody(w, r); !ok {
				return false, true, nil
			}
		} else if maxBytes := effectiveForwardMaxBodyBytes(r); maxBytes > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		}
	}
	var (
		tr    *http.Transport
		trErr error
	)
	routeKey := ""
	if r != nil {
		if _, p, ok := splitMethodPath(r.Pattern); ok {
			routeKey = p
		} else if r.URL != nil {
			routeKey = r.URL.Path
		}
	}
	method := ""
	if r != nil {
		method = r.Method
	}
	if isWebSocketUpgradeRequest(r) {
		tr, trErr = s.getPeerWSHTTPTransport()
	} else if isLongForwardedSyncRouteForMethod(method, routeKey) {
		tr, trErr = s.getPeerLongHTTPTransport()
	} else {
		tr, trErr = s.getPeerHTTPTransport()
	}
	if trErr != nil {
		return false, false, trErr
	}
	scheme := s.effectivePeerScheme()
	targetURL := &url.URL{Scheme: scheme, Host: target.PeerAddr}
	origRemoteAddr := requestOriginalRemoteAddr(r)
	origProto := requestOriginalProto(r)
	reqID := requestIDFromContext(r.Context())

	responseCommitted := false
	signedHeaders := s.effectivePeerForwardedSignedHeaders()
	var signCancelMu sync.Mutex
	var signErr error
	parentCtx := context.Background()
	if r != nil {
		parentCtx = r.Context()
	}
	proxyCtx, proxyCancel := context.WithCancelCause(parentCtx)
	defer proxyCancel(nil)
	if r != nil {
		r = r.WithContext(proxyCtx)
	}
	proxy := &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.Out.Host = pr.In.Host
			for _, name := range signedHeaders {
				if vals := pr.In.Header.Values(name); len(vals) > 0 {
					pr.Out.Header.Del(name)
					for _, v := range vals {
						pr.Out.Header.Add(name, v)
					}
				}
			}
			if reqID != "" {
				pr.Out.Header.Set(requestIDHeader, reqID)
			}
			pr.Out.Header.Set(peerTargetControllerHeader, target.ControllerID)
			if err := s.signPeerRequestWithActiveKey(pr.Out, ring.Active, origRemoteAddr, origProto, time.Now().UTC()); err != nil {
				signCancelMu.Lock()
				signErr = err
				signCancelMu.Unlock()
				proxyCancel(err)
			}
		},
		ModifyResponse: func(res *http.Response) error {
			authFailed := res.StatusCode == http.StatusUnauthorized && res.Header.Get(peerAuthFailedHeader) == "1"
			res.Header.Del(peerAuthFailedHeader)
			if authFailed {
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
				return errPeerAuthFailed
			}
			if isPeerBusyResponse(res) {
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
				return errPeerBusy
			}
			if !s.verifyPeerHTTPResponse(res, target.ControllerID, ring.Active) {
				res.Header.Del(peerResponseControllerHeader)
				res.Header.Del(peerResponseSignatureHeader)
				res.Header.Del(peerResponseKeyIDHeader)
				res.Header.Del(ownerMismatchHeader)
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
				return errPeerResponseInvalid
			}
			res.Header.Del(peerResponseControllerHeader)
			res.Header.Del(peerResponseSignatureHeader)
			res.Header.Del(peerResponseKeyIDHeader)
			s.clearPeerUnreachable(target.ControllerID, target.PeerAddr)
			if res.StatusCode == http.StatusConflict && res.Header.Get(ownerMismatchHeader) == "1" {
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
				return errPeerOwnerMismatch
			}
			res.Header.Del(ownerMismatchHeader)
			deduplicatePeerResponseHeaders(w.Header(), res.Header)
			if isLongForwardedSyncRouteForMethod(method, routeKey) {
				extendLongSyncWriteDeadline(w, r)
			}
			responseCommitted = true
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, err error) {
			if errors.Is(err, errPeerOwnerMismatch) {
				peerMismatch = true
				return
			}
			if responseCommitted {
				// Downstream client already received response headers/body prefix;
				// abort cleanly rather than appending a 503 JSON envelope.
				panic(http.ErrAbortHandler)
			}
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				maxBytesExceeded = true
				slog.Info("forwarded request body exceeded size limit", "path", req.URL.Path, "limit", maxErr.Limit)
				writeError(rw, http.StatusRequestEntityTooLarge, "request body exceeds size limit")
				return
			}
			transportErr = err
			if errors.Is(err, errPeerBusy) {
				return
			}
			if errors.Is(err, errPeerAuthFailed) {
				if s.peerKeyRing != nil {
					_, _ = s.peerKeyRing.forceReload()
				}
				return
			}
			if errors.Is(err, errPeerResponseInvalid) {
				s.evictSlotPeerIfController(target.Slot, target.ControllerID)
				return
			}
			signCancelMu.Lock()
			hadSignErr := signErr != nil
			signCancelMu.Unlock()
			if hadSignErr {
				return
			}
			var netErr net.Error
			isPostDialTimeout := errors.As(err, &netErr) && netErr.Timeout() && !isPeerDialError(err)
			if req == nil || req.Context().Err() == nil {
				if !isPostDialTimeout {
					s.markPeerUnreachable(target.ControllerID, target.PeerAddr)
					s.evictSlotPeerIfController(target.Slot, target.ControllerID)
				} else if s.peerKeyRing != nil && strings.TrimSpace(target.PeerAddr) != "" {
					probeCtx, probeCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
					code, _, pingErr := s.postInternalPeerCommandToControllerAddr(probeCtx, target.ControllerID, target.PeerAddr, "ping", nil, nil, 4096)
					probeCancel()
					if pingErr != nil || code >= http.StatusInternalServerError {
						s.markPeerUnreachable(target.ControllerID, target.PeerAddr)
						s.evictSlotPeerIfController(target.Slot, target.ControllerID)
					}
				}
			}
		},
	}

	proxy.ServeHTTP(w, r)
	return peerMismatch, maxBytesExceeded, transportErr
}

// ownerRoutingResponseWriter wraps http.ResponseWriter on hop == 0 so a
// 409 X-APEXLoad-Owner-Mismatch response is intercepted before headers/body
// hit the wire and X-APEXLoad-Owner-Mismatch is never leaked to clients.
type ownerRoutingResponseWriter struct {
	w               http.ResponseWriter
	wrote           bool
	suppressing     bool
	intercepted     bool
	hijacked        bool
	stripHeaderOnly bool
	state           *ownerRouteAttemptState
}

func (rw *ownerRoutingResponseWriter) Header() http.Header {
	return rw.w.Header()
}

func (rw *ownerRoutingResponseWriter) WriteHeader(code int) {
	if rw.wrote || rw.suppressing {
		return
	}
	if !rw.stripHeaderOnly && code == http.StatusConflict && rw.w.Header().Get(ownerMismatchHeader) == "1" {
		rw.suppressing = true
		rw.intercepted = true
		if rw.state != nil {
			rw.state.mismatchCaught = true
		}
		return
	}
	rw.w.Header().Del(ownerMismatchHeader)
	rw.wrote = true
	rw.w.WriteHeader(code)
}

func (rw *ownerRoutingResponseWriter) Write(b []byte) (int, error) {
	if !rw.wrote && !rw.suppressing {
		rw.WriteHeader(http.StatusOK)
	}
	if rw.suppressing {
		return len(b), nil
	}
	return rw.w.Write(b)
}

func (rw *ownerRoutingResponseWriter) Flush() {
	if rw.suppressing {
		return
	}
	if !rw.wrote {
		rw.WriteHeader(http.StatusOK)
	}
	if flusher, ok := rw.w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (rw *ownerRoutingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rw.w.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	rw.w.Header().Del(ownerMismatchHeader)
	conn, buf, err := hijacker.Hijack()
	if err == nil {
		rw.hijacked = true
	}
	return conn, buf, err
}

func (rw *ownerRoutingResponseWriter) Unwrap() http.ResponseWriter {
	return rw.w
}

func restoreHeaderMap(dst, snapshot http.Header) {
	if dst == nil || snapshot == nil {
		return
	}
	for k := range dst {
		delete(dst, k)
	}
	for k, vals := range snapshot {
		copied := make([]string, len(vals))
		copy(copied, vals)
		dst[k] = copied
	}
}

func isRewindableBoundedOwnerRouteBody(r *http.Request) bool {
	if r == nil || r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return false
	}
	if isMultipartFormDataContentType(r.Header.Get("Content-Type")) {
		return false
	}
	limit := requestMaxBodyBytes(r)
	return limit > 0 && limit <= defaultMaxRequestBodyBytes
}

type localOwnerMismatchCaptureBody struct {
	inner    io.ReadCloser
	limit    int64
	buf      bytes.Buffer
	overflow bool
}

func newLocalOwnerMismatchCaptureBody(body io.ReadCloser, limit int64) *localOwnerMismatchCaptureBody {
	return &localOwnerMismatchCaptureBody{inner: body, limit: limit}
}

func (c *localOwnerMismatchCaptureBody) Read(p []byte) (int, error) {
	n, err := c.inner.Read(p)
	if n > 0 && !c.overflow {
		if c.limit > 0 && int64(c.buf.Len()+n) > c.limit {
			c.overflow = true
			c.buf.Reset()
		} else {
			_, _ = c.buf.Write(p[:n])
		}
	}
	return n, err
}

func (c *localOwnerMismatchCaptureBody) Close() error {
	return c.inner.Close()
}

func (c *localOwnerMismatchCaptureBody) populateGetBodyAfterInterceptedMismatch(r *http.Request) bool {
	if c == nil || r == nil || c.overflow {
		return false
	}
	if c.limit > 0 {
		remaining := c.limit - int64(c.buf.Len())
		if remaining < 0 {
			c.overflow = true
			c.buf.Reset()
			return false
		}
		tail, err := io.ReadAll(io.LimitReader(c.inner, remaining+1))
		if err != nil || int64(len(tail)) > remaining {
			c.overflow = true
			c.buf.Reset()
			return false
		}
		if len(tail) > 0 {
			_, _ = c.buf.Write(tail)
		}
	}
	_ = c.inner.Close()
	raw := c.buf.Bytes()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return true
}

func canRetryAfterOwnerMismatch(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 || r.GetBody != nil {
		return true
	}
	return false
}

func resetRequestBodyForRetry(r *http.Request) error {
	if r == nil {
		return nil
	}
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		r.Body = http.NoBody
		return nil
	}
	if r.GetBody == nil {
		return errors.New("request body is not rewindable")
	}
	nextBody, err := r.GetBody()
	if err != nil {
		return err
	}
	r.Body = nextBody
	return nil
}

func ownerTargetsDiffer(a, b slotOwnerTarget) bool {
	if a.Unavailable || b.Unavailable {
		return a.Unavailable != b.Unavailable
	}
	if a.Local != b.Local {
		return true
	}
	if a.Local && b.Local {
		return false
	}
	return a.ControllerID != b.ControllerID || a.PeerAddr != b.PeerAddr
}

func (s *Server) wrapCatalogRoute(route apiRouteSpec, next http.Handler) http.Handler {
	return s.withOwnerRouting(route.Method+" "+route.Path, next)
}

func (s *Server) withOwnerRouting(pattern string, next http.Handler) http.Handler {
	method, path, ok := splitMethodPath(pattern)
	if !ok {
		return next
	}
	spec, classified := classifyRoute(method, path)
	if !classified {
		spec = routeClassSpec{Class: routeClassAny}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifiedReq, verifiedOK := s.ensurePeerVerified(w, r)
		if !verifiedOK {
			return
		}
		r = verifiedReq

		if s == nil || !s.scaleOutEnabled {
			next.ServeHTTP(w, r)
			return
		}
		if spec.Class == routeClassAny {
			if _, isPeer := verifiedPeerFromContext(r.Context()); !isPeer {
				wrapped := &ownerRoutingResponseWriter{w: w, stripHeaderOnly: true}
				next.ServeHTTP(wrapped, r)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		if _, isPeer := verifiedPeerFromContext(r.Context()); isPeer {
			// hop == 1: execute locally only; never forward a second time, and keep
			// X-APEXLoad-Owner-Mismatch so hop == 0 sees and handles owner drift.
			if spec.PeeksReplaySessionID {
				sessionID, ok := peekReplaySessionIDFromBody(w, r)
				if !ok {
					return
				}
				r = withPeekedReplaySessionID(r, sessionID)
			}
			if spec.PeeksPoolID {
				poolID, ok := peekPoolIDFromBody(w, r)
				if !ok {
					return
				}
				r = withPeekedPoolID(r, poolID)
			}
			if spec.PeeksGeneratorTarget {
				genTarget, ok := peekGeneratorTargetFromBody(w, r)
				if !ok {
					return
				}
				r = withPeekedGeneratorTarget(r, genTarget)
			}
			target := s.resolveRouteOwnerTarget(r.Context(), r, spec, true)
			if target.SessionHostLost {
				s.handleSessionHostLost(w, r, method, path, spec, target.SessionProjectID, next)
				return
			}
			if target.Unavailable {
				writeScaleOutUnavailable(w, target.PrimaryScope, "", 0, "")
				return
			}
			if !target.Local {
				writeScaleOutUnavailable(w, target.PrimaryScope, "controller_routing_loop", 1, "controller forwarding hop limit reached; retry request")
				return
			}
			extendForwardedPeerDeadlines(w, r)
			next.ServeHTTP(w, r)
			return
		}

		// hop == 0
		if !rejectUnexpectedNonEntityBody(w, r) {
			return
		}
		if r.ContentLength > 0 && requestMaxBodyBytes(r) > 0 && r.ContentLength > requestMaxBodyBytes(r) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds size limit")
			return
		}
		attemptState := &ownerRouteAttemptState{}
		r = withOwnerRouteAttemptState(r, attemptState)
		if spec.PeeksReplaySessionID {
			if !s.preflightAuthenticateForForward(w, r, spec) {
				return
			}
			sessionID, ok := peekReplaySessionIDFromBody(w, r)
			if !ok {
				return
			}
			r = withPeekedReplaySessionID(r, sessionID)
		}
		if spec.PeeksPoolID {
			if !s.preflightAuthenticateForForward(w, r, spec) {
				return
			}
			poolID, ok := peekPoolIDFromBody(w, r)
			if !ok {
				return
			}
			r = withPeekedPoolID(r, poolID)
		}
		if spec.PeeksGeneratorTarget {
			if !s.preflightAuthenticateForForward(w, r, spec) {
				return
			}
			genTarget, ok := peekGeneratorTargetFromBody(w, r)
			if !ok {
				return
			}
			r = withPeekedGeneratorTarget(r, genTarget)
		}

		preAttemptHeaders := w.Header().Clone()
		resolveAndExecute := func(target slotOwnerTarget, forceLocalDirect bool) (mismatch bool, done bool) {
			if target.SessionHostLost {
				s.handleSessionHostLost(w, r, method, path, spec, target.SessionProjectID, next)
				return false, true
			}
			if target.Unavailable {
				if !s.preflightAuthenticateForForward(w, r, spec) {
					return false, true
				}
				writeScaleOutUnavailable(w, target.PrimaryScope, "", 0, "")
				return false, true
			}
			if target.Local || forceLocalDirect {
				if isLongSyncExecutionRequest(r) {
					extendLongSyncWriteDeadline(w, r)
				}
				wrapped := &ownerRoutingResponseWriter{w: w, state: attemptState}
				var capture *localOwnerMismatchCaptureBody
				if !forceLocalDirect && r.GetBody == nil && isRewindableBoundedOwnerRouteBody(r) {
					capture = newLocalOwnerMismatchCaptureBody(r.Body, requestMaxBodyBytes(r))
					r.Body = capture
				}
				next.ServeHTTP(wrapped, r)
				if wrapped.intercepted {
					if capture != nil {
						capture.populateGetBodyAfterInterceptedMismatch(r)
					}
					return true, false
				}
				return false, true
			}
			if r.ContentLength > 0 && requestMaxBodyBytes(r) > 0 && r.ContentLength > requestMaxBodyBytes(r) {
				writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds size limit")
				return false, true
			}
			if !s.preflightAuthenticateForForward(w, r, spec) {
				return false, true
			}
			if r.GetBody == nil && isRewindableBoundedOwnerRouteBody(r) {
				if _, ok := readAndRewindJSONBody(w, r); !ok {
					return false, true
				}
			}
			extendForwardedPeerDeadlines(w, r)
			peerMismatch, maxExceeded, transportErr := s.forwardRequestToPeer(w, r, target)
			if peerMismatch {
				return true, false
			}
			if maxExceeded {
				return false, true
			}
			if transportErr != nil {
				if isPeerDialError(transportErr) {
					return true, false
				}
				if errors.Is(transportErr, errPeerBusy) {
					writeScaleOutUnavailable(w, target.PrimaryScope, "", 1, "")
					return false, true
				}
				writeScaleOutUnavailable(w, target.PrimaryScope, "", 0, "")
				return false, true
			}
			return false, true
		}

		target1 := s.resolveRouteOwnerTarget(r.Context(), r, spec, false)
		if target1.Unavailable && !target1.SessionHostLost {
			target1 = s.resolveRouteOwnerTarget(r.Context(), r, spec, true)
		}
		mismatch, done := resolveAndExecute(target1, false)
		if done || !mismatch {
			return
		}

		// Discarded 409 X-APEXLoad-Owner-Mismatch: restore pre-attempt headers,
		// invalidate caches, re-resolve fresh, and retry at most once if changed.
		restoreHeaderMap(w.Header(), preAttemptHeaders)
		applyOwnerRouteRateLimitHeaders(w.Header(), attemptState)
		attemptState.mismatchCaught = false
		s.invalidateSlotPeerCache(target1.Slot)
		if target1.Slot > 0 {
			s.invalidateSlotPeerCache(0)
		}

		target2 := s.resolveRouteOwnerTarget(r.Context(), r, spec, true)
		if target2.SessionHostLost && canRetryAfterOwnerMismatch(r) {
			if err := resetRequestBodyForRetry(r); err != nil {
				writeScaleOutUnavailable(w, target2.PrimaryScope, "", 0, "")
				return
			}
			s.handleSessionHostLost(w, r, method, path, spec, target2.SessionProjectID, next)
			return
		}
		if target2.Unavailable || !ownerTargetsDiffer(target1, target2) || !canRetryAfterOwnerMismatch(r) {
			primaryScope := target2.PrimaryScope || (target1.PrimaryScope && target2.Slot == 0)
			if target2.Slot == 0 {
				primaryScope = true
			}
			writeScaleOutUnavailable(w, primaryScope, "", 0, "")
			return
		}
		if err := resetRequestBodyForRetry(r); err != nil {
			writeScaleOutUnavailable(w, target2.PrimaryScope, "", 0, "")
			return
		}

		mismatch2, done2 := resolveAndExecute(target2, false)
		if !done2 && mismatch2 {
			restoreHeaderMap(w.Header(), preAttemptHeaders)
			applyOwnerRouteRateLimitHeaders(w.Header(), attemptState)
			writeScaleOutUnavailable(w, target2.PrimaryScope, "", 0, "")
		}
	})
}

func internalPeerCommandMaxBodyBytes(command string) int64 {
	switch strings.TrimSpace(command) {
	case "attach-import-draft-attestation":
		return 16 << 20
	default:
		return internalCommandMaxBodyBytes
	}
}

type internalCommandAuthScope int

const (
	internalCmdScopeAnyController internalCommandAuthScope = iota
	internalCmdScopePrimaryLeader
	internalCmdScopeWorkerLeader
	internalCmdScopeAdmittedLeader
	// internalCmdScopeRegisteredController admits any role, because these
	// commands are sent by whichever controller served the user's or
	// collector's request, but the sender must be a live registered
	// controller instance and, when it claims a lease term, must hold it.
	internalCmdScopeRegisteredController
	// internalCmdScopePromotionWake admits a slot holder whose lease term
	// verifies; a controller without a slot may send only a bare wake that
	// names no test, grant or slot (SO-15).
	internalCmdScopePromotionWake
)

func classifyInternalPeerCommandAuthScope(command string) (internalCommandAuthScope, bool) {
	switch strings.TrimSpace(command) {
	case "execute-start-grant",
		"grant-wake",
		"slot-inventory",
		"drop-pool-targets",
		"set-generator-drain-state",
		"sync-scale-state",
		"stop-test":
		return internalCmdScopePrimaryLeader, true
	case "reserve-run-quota",
		"release-run-quota",
		"void-refused-grant":
		return internalCmdScopeWorkerLeader, true
	case "promotion-wake":
		return internalCmdScopePromotionWake, true
	case "record-clock-observation",
		"report-scaleout-demand",
		"attach-import-draft-attestation",
		"discard-import-draft-attestation",
		"browser-recorder-install":
		return internalCmdScopeRegisteredController, true
	case "ping",
		"mirror-wake",
		"list-browser-recordings",
		"list-browser-storage-states",
		"get-browser-storage-state",
		"get-browser-recorder-install":
		return internalCmdScopeAnyController, true
	default:
		return 0, false
	}
}

// internalPeerCommandIsAudited reports whether a successful command is
// written to the audit trail: commands that change state on the receiver.
// Read-only and wake-only commands are not, and neither is high-frequency
// telemetry (a clock observation is sent per collector metric batch, demand
// reports per refused session), which would otherwise write an audit row per
// batch. Denials of every command are audited regardless.
func internalPeerCommandIsAudited(command string) bool {
	switch strings.TrimSpace(command) {
	case "record-clock-observation",
		"report-scaleout-demand",
		"ping",
		"mirror-wake",
		"slot-inventory",
		"list-browser-recordings",
		"list-browser-storage-states",
		"get-browser-storage-state",
		"get-browser-recorder-install":
		return false
	default:
		return true
	}
}

func (s *Server) authorizeAndAuditInternalPeerCommand(w http.ResponseWriter, r *http.Request, command string, peer verifiedPeerInfo) bool {
	scope, known := classifyInternalPeerCommandAuthScope(command)
	if !known {
		writeError(w, http.StatusNotFound, "unknown internal peer command")
		return false
	}
	deny := func(reason string) bool {
		slog.Warn("internal peer command rejected",
			"command", command,
			"source_controller", peer.SourceController,
			"sender_role", peer.SenderRole,
			"sender_slot", peer.SenderSlot,
			"sender_generation", peer.SenderGeneration,
			"target_controller", s.controllerID,
			"reason", reason,
		)
		s.auditInternalPeerCommand(r, command, peer, "denied", http.StatusForbidden, reason)
		writeError(w, http.StatusForbidden, reason)
		return false
	}
	switch scope {
	case internalCmdScopePrimaryLeader:
		if peer.SenderRole != "primary" || !peer.HasSenderSlot || peer.SenderSlot != 0 {
			return deny("internal peer command requires primary leader role")
		}
		if s.haExecution && !s.verifyPeerSenderHoldsLease(r.Context(), 0, peer) {
			return deny("sender primary execution lease term has ended or been superseded")
		}
	case internalCmdScopeWorkerLeader:
		if peer.SenderRole != "worker" || !peer.HasSenderSlot || peer.SenderSlot < 1 || peer.SenderGeneration == 0 {
			return deny("internal peer command requires worker leader role and active execution generation")
		}
		if s.haExecution && !s.verifyPeerSenderHoldsLease(r.Context(), peer.SenderSlot, peer) {
			return deny("sender worker execution lease term has ended or been superseded")
		}
	case internalCmdScopeAdmittedLeader:
		if (peer.SenderRole != "primary" && peer.SenderRole != "worker") || !peer.HasSenderSlot {
			return deny("internal peer command requires active controller leadership")
		}
		if peer.SenderRole == "primary" && peer.SenderSlot != 0 {
			return deny("primary sender role must match slot 0")
		}
		if peer.SenderRole == "worker" && peer.SenderSlot < 1 {
			return deny("worker sender role must hold slot >= 1")
		}
		if s.haExecution && !s.verifyPeerSenderHoldsLease(r.Context(), peer.SenderSlot, peer) {
			return deny("sender execution lease term has ended or been superseded")
		}
	case internalCmdScopeRegisteredController:
		if reason := s.verifyPeerSenderRegisteredAndTerm(r.Context(), peer); reason != "" {
			return deny(reason)
		}
	case internalCmdScopePromotionWake:
		if reason := s.authorizePromotionWakeSender(r, peer); reason != "" {
			return deny(reason)
		}
	}
	return true
}

func (s *Server) handleInternalPeerCommand(w http.ResponseWriter, r *http.Request) {
	peer, verified := verifiedPeerFromContext(r.Context())
	if s == nil || !s.scaleOutEnabled || !verified || peer.SourceController == "" {
		writePeerAuthFailure(w)
		return
	}
	command := strings.TrimSpace(r.PathValue("command"))
	if !s.authorizeAndAuditInternalPeerCommand(w, r, command, peer) {
		return
	}
	if internalPeerCommandIsAudited(command) {
		rec := &peerCommandStatusRecorder{ResponseWriter: w}
		w = rec
		defer func() {
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			outcome := "success"
			if status >= http.StatusBadRequest {
				outcome = "failure"
			}
			s.auditInternalPeerCommand(r, command, peer, outcome, status, "")
		}()
	}
	maxBody := internalPeerCommandMaxBodyBytes(command)
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	switch command {
	case "ping":
		hasSlot := !s.haExecution || s.leadership == nil || s.leadership.IsLeader()
		var activeSlotPtr *int
		if hasSlot {
			slot := 0
			if s.runner != nil {
				slot = s.runner.runnerExecutionSlot()
			}
			if slot >= 0 {
				activeSlotPtr = &slot
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"controller_id": s.controllerID,
			"slot":          activeSlotPtr,
			"role":          s.controllerInstanceRole(),
		})
	case "mirror-wake":
		if s.runner != nil {
			s.runner.haTestRefresh.expire()
		}
		s.wakeTestMirror()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"controller_id": s.controllerID,
		})
	case "reserve-run-quota":
		s.handleInternalReserveRunQuota(w, r)
	case "release-run-quota":
		s.handleInternalReleaseRunQuota(w, r)
	case "promotion-wake":
		s.handleInternalPromotionWake(w, r)
	case "stop-test":
		s.handleInternalStopTest(w, r)
	case "execute-start-grant":
		extendForwardedPeerDeadlines(w, r)
		s.handleInternalExecuteStartGrant(w, r)
	case "grant-wake":
		s.handleInternalGrantWake(w, r)
	case "void-refused-grant":
		s.handleInternalVoidRefusedGrant(w, r)
	case "slot-inventory":
		s.handleInternalSlotInventory(w, r)
	case "drop-pool-targets":
		s.handleInternalDropPoolTargets(w, r)
	case "set-generator-drain-state":
		s.handleInternalSetGeneratorDrainState(w, r)
	case "record-clock-observation":
		s.handleInternalRecordClockObservation(w, r)
	case "report-scaleout-demand":
		s.handleInternalReportScaleOutDemand(w, r)
	case "sync-scale-state":
		s.handleInternalSyncScaleState(w, r)
	case "attach-import-draft-attestation":
		s.handleInternalAttachImportDraftAttestation(w, r)
	case "discard-import-draft-attestation":
		s.handleInternalDiscardImportDraftAttestation(w, r)
	case "list-browser-recordings":
		s.handleInternalListBrowserRecordings(w, r)
	case "list-browser-storage-states":
		s.handleInternalListBrowserStorageStates(w, r)
	case "get-browser-storage-state":
		s.handleInternalGetBrowserStorageState(w, r)
	case "browser-recorder-install":
		s.handleInternalBrowserRecorderInstall(w, r)
	case "get-browser-recorder-install":
		s.handleInternalGetBrowserRecorderInstall(w, r)
	default:
		writeError(w, http.StatusNotFound, "unknown internal peer command")
	}
}

func (s *Server) postInternalPeerCommand(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
	if s == nil || !s.scaleOutEnabled {
		return http.StatusServiceUnavailable, errors.New("scale-out routing unavailable")
	}
	target := s.resolveTargetForSlot(ctx, targetSlot, false, false, true)
	if target.Unavailable || target.Local || strings.TrimSpace(target.PeerAddr) == "" {
		return http.StatusServiceUnavailable, fmt.Errorf("slot %d peer unavailable", targetSlot)
	}
	statusCode, peerUnreachable, err := s.postInternalPeerCommandToControllerAddr(ctx, target.ControllerID, target.PeerAddr, command, reqBody, respOut, maxRespBytes)
	if err == nil {
		return statusCode, nil
	}
	if statusCode == http.StatusServiceUnavailable && (peerUnreachable || errors.Is(err, errPeerResponseInvalid)) {
		s.evictSlotPeerIfController(target.Slot, target.ControllerID)
	}
	return statusCode, err
}

var peerCommandClientTimeout = 15 * time.Second

func (s *Server) markOrProbeInternalPeerUnreachable(controllerID, peerAddr, command string, err error) bool {
	var netErr net.Error
	isPostDialTimeout := (errors.As(err, &netErr) && netErr.Timeout() || errors.Is(err, context.DeadlineExceeded)) && !isPeerDialError(err)
	if !isPostDialTimeout || command == "ping" {
		s.markPeerUnreachable(controllerID, peerAddr)
		return true
	}
	if s.peerKeyRing == nil {
		return false
	}
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	code, _, pingErr := s.postInternalPeerCommandToControllerAddr(probeCtx, controllerID, peerAddr, "ping", nil, nil, 4096)
	probeCancel()
	if pingErr != nil || code >= http.StatusInternalServerError {
		s.markPeerUnreachable(controllerID, peerAddr)
		return true
	}
	return false
}

func (s *Server) postInternalPeerCommandToControllerAddr(ctx context.Context, controllerID string, peerAddr string, command string, reqBody any, respOut any, maxRespBytes int64) (int, bool, error) {
	if s == nil || !s.scaleOutEnabled {
		return http.StatusServiceUnavailable, false, errors.New("scale-out routing unavailable")
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return http.StatusBadRequest, false, errors.New("internal peer command is required")
	}
	if strings.TrimSpace(controllerID) == "" {
		// Every envelope names its target controller (SO-34).
		return http.StatusServiceUnavailable, false, errors.New("target peer controller id is required")
	}
	peerAddr = strings.TrimSpace(peerAddr)
	if !s.validatePeerTargetAddr(peerAddr) {
		return http.StatusServiceUnavailable, false, errors.New("valid peer address is required")
	}
	if s.peerKeyRing == nil {
		return http.StatusServiceUnavailable, false, errors.New("peer key ring unavailable")
	}
	ring, ringErr := s.peerKeyRing.currentRing()
	if ringErr != nil || len(ring.Active) == 0 {
		return http.StatusServiceUnavailable, false, fmt.Errorf("active peer key unavailable: %w", ringErr)
	}
	callerCtx := ctx
	if callerCtx == nil {
		callerCtx = context.Background()
	}
	callerActiveAtStart := callerCtx.Err() == nil
	useLongTransport := command == "execute-start-grant"
	if !useLongTransport {
		if dl, ok := callerCtx.Deadline(); ok && time.Until(dl) > peerHeaderTimeoutFromEnv() {
			useLongTransport = true
		}
	}
	reqCtx := callerCtx
	if _, hasDeadline := callerCtx.Deadline(); !hasDeadline {
		defaultTimeout := peerCommandClientTimeout
		if useLongTransport {
			defaultTimeout = effectiveLongPeerWindow()
		}
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(callerCtx, defaultTimeout)
		defer cancel()
	}
	var (
		tr    *http.Transport
		trErr error
	)
	if useLongTransport {
		tr, trErr = s.getPeerLongHTTPTransport()
	} else {
		tr, trErr = s.getPeerHTTPTransport()
	}
	if trErr != nil {
		return http.StatusServiceUnavailable, false, trErr
	}
	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return http.StatusBadRequest, false, fmt.Errorf("marshal internal peer command %s: %w", command, err)
		}
	}
	targetURL := &url.URL{
		Scheme: s.effectivePeerScheme(),
		Host:   peerAddr,
		Path:   "/internal/v1/commands/" + url.PathEscape(command),
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return http.StatusInternalServerError, false, err
	}
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(bodyBytes)), nil
	}
	if len(bodyBytes) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if targetID := strings.TrimSpace(controllerID); targetID != "" {
		req.Header.Set(peerTargetControllerHeader, targetID)
	}
	origRemote := strings.TrimSpace(s.controllerInternalAddress())
	if origRemote == "" {
		origRemote = "127.0.0.1"
	}
	if signErr := s.signPeerRequestWithActiveKey(req, ring.Active, origRemote, s.effectivePeerScheme(), time.Now().UTC()); signErr != nil {
		return http.StatusBadGateway, false, fmt.Errorf("sign internal peer command %s: %w", command, signErr)
	}
	client := &http.Client{Transport: tr}
	res, err := client.Do(req)
	if err != nil {
		peerUnreachable := false
		if callerActiveAtStart && !errors.Is(callerCtx.Err(), context.Canceled) {
			peerUnreachable = s.markOrProbeInternalPeerUnreachable(controllerID, peerAddr, command, err)
		}
		return http.StatusServiceUnavailable, peerUnreachable, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized && res.Header.Get(peerAuthFailedHeader) == "1" {
		if s.peerKeyRing != nil {
			_, _ = s.peerKeyRing.forceReload()
		}
		return http.StatusServiceUnavailable, false, errPeerAuthFailed
	}
	if isPeerBusyResponse(res) {
		// Retryable: the command did not run. Not a forged-response signal.
		return http.StatusServiceUnavailable, false, errPeerBusy
	}
	if !s.verifyPeerHTTPResponse(res, strings.TrimSpace(controllerID), ring.Active) {
		return http.StatusServiceUnavailable, false, errPeerResponseInvalid
	}
	if maxRespBytes <= 0 {
		maxRespBytes = internalCommandMaxBodyBytes
	}
	limited := io.LimitReader(res.Body, maxRespBytes+1)
	rawResp, readErr := io.ReadAll(limited)
	if readErr != nil {
		peerUnreachable := false
		if callerActiveAtStart && !errors.Is(callerCtx.Err(), context.Canceled) {
			peerUnreachable = s.markOrProbeInternalPeerUnreachable(controllerID, peerAddr, command, readErr)
		}
		return http.StatusServiceUnavailable, peerUnreachable, readErr
	}
	s.clearPeerUnreachable(controllerID, peerAddr)
	if int64(len(rawResp)) > maxRespBytes {
		return http.StatusBadGateway, false, fmt.Errorf("internal peer command %s response exceeded %d bytes", command, maxRespBytes)
	}
	if respOut != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return res.StatusCode, false, fmt.Errorf("decode internal peer command %s response: %w", command, err)
		}
	}
	return res.StatusCode, false, nil
}
