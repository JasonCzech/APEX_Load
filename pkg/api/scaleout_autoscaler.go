package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	scaleOutAutoscalerInterval    = 5 * time.Second
	scaleOutAutoscalerEvalTimeout = 4 * time.Second
	scaleOutDemandRecentWindow    = 30 * time.Second
	scaleOutMaxSlotsCap           = 64
	maxScaleStateCASRetries       = 4
	orphanRecoveryCacheTTL        = time.Second
	podDeletionCostAnnotationKey  = "controller.kubernetes.io/pod-deletion-cost"
	podDeletionCostRetiringValue  = "-2147483647"
	defaultControllerPodSelector  = "app.kubernetes.io/name=apexload-controller,app.kubernetes.io/component=controller"
)

func validateScaleOutMaxSlotsCeiling(scaleOutEnabled bool, deployedMaxSlots, configuredMaxSlots int) error {
	if !scaleOutEnabled || deployedMaxSlots < 1 || configuredMaxSlots <= 0 {
		return nil
	}
	capped := min(64, deployedMaxSlots)
	if configuredMaxSlots > capped {
		return fmt.Errorf("controller_scaling.max_slots (%d) cannot exceed deployed scale-out max slots (%d)", configuredMaxSlots, capped)
	}
	return nil
}

type orphanRecoveryCacheEntry struct {
	needed    bool
	checkedAt time.Time
}

type controllerScaleStateReader interface {
	GetControllerScaleStateContext(ctx context.Context) (storage.ControllerScaleState, error)
}

type controllerScaleStateWriter interface {
	SaveControllerScaleStateIfPrimaryLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, state storage.ControllerScaleState) (bool, storage.ControllerScaleState, error)
}

type controllerScaleStateCASWriter interface {
	CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, expectedVersion int64, state storage.ControllerScaleState) (held bool, casMatched bool, saved storage.ControllerScaleState, err error)
}

func saveControllerScaleStateWithCAS(ctx context.Context, store any, primaryOwnerID string, primaryGeneration uint64, expectedVersion int64, state storage.ControllerScaleState) (held bool, casMatched bool, saved storage.ControllerScaleState, err error) {
	if casWriter, ok := store.(controllerScaleStateCASWriter); ok && casWriter != nil {
		return casWriter.CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx, primaryOwnerID, primaryGeneration, expectedVersion, state)
	}
	writer, ok := store.(controllerScaleStateWriter)
	if !ok || writer == nil {
		return false, false, storage.ControllerScaleState{}, errors.New("controller scale state writer is unavailable")
	}
	held, saved, err = writer.SaveControllerScaleStateIfPrimaryLeaseHeld(ctx, primaryOwnerID, primaryGeneration, state)
	return held, true, saved, err
}

type workerSlotEmptinessReader interface {
	CheckWorkerSlotEmptinessContext(ctx context.Context, slot int) (storage.WorkerSlotEmptiness, error)
}

type kubePodAnnotator interface {
	PatchPodAnnotations(ctx context.Context, namespace, name string, annotations map[string]*string) error
}

type controllerInstanceReader interface {
	ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
}

// ControllerScaleStateView summarizes the durable scale-out, draining, and
// standby target state surfaced on /api/v1/system/controllers.
type ControllerScaleStateView struct {
	DesiredSlots        int `json:"desired_slots"`
	DesiredReplicas     int `json:"desired_replicas"`
	HeldDesiredReplicas int `json:"held_desired_replicas"`
	Standbys            int `json:"standbys"`
	MaxSlots            int `json:"max_slots"`
	// ConfiguredMaxSlots and DeployedMaxSlots are set only when the stored
	// controller_scaling.max_slots exceeds the deployed maximum and MaxSlots
	// is clamped to the deployment (SO-49).
	ConfiguredMaxSlots int        `json:"configured_max_slots,omitempty"`
	DeployedMaxSlots   int        `json:"deployed_max_slots,omitempty"`
	MaxSlotsClamped    bool       `json:"max_slots_clamped,omitempty"`
	DrainingSlots      []int      `json:"draining_slots"`
	ManualDrainSlots   []int      `json:"manual_drain_slots"`
	RetiredSlots       []int      `json:"retired_slots"`
	RetiringInstanceID string     `json:"retiring_instance_id,omitempty"`
	LastScaleOutAt     *time.Time `json:"last_scale_out_at,omitempty"`
	LastScaleInAt      *time.Time `json:"last_scale_in_at,omitempty"`
	UpdatedAt          time.Time  `json:"updated_at,omitempty"`
	// HoldFrozenReason is set by the primary while it holds replicas above
	// the required count and cannot lower the hold: pod_client_unavailable,
	// or pod_list_failed with the error in PodListError (for example an
	// RBAC denial).
	HoldFrozenReason string `json:"hold_frozen_reason,omitempty"`
	PodListError     string `json:"pod_list_error,omitempty"`
	// HoldReasonAuthoritative is true only on the primary, the one
	// controller that records HoldFrozenReason, and only while one of its
	// autoscaler ticks recorded the hold state within the last three ticks.
	// This route is answered by whichever replica receives it. In any reply
	// without it (another replica, a new primary before its first tick,
	// ticks failing) both fields are empty whatever the hold's state: read
	// this view from the primary's pod to see them.
	HoldReasonAuthoritative bool `json:"hold_reason_authoritative"`
	// HoldReasonObservedAt is when the primary's autoscaler tick last
	// recorded the hold state; empty on other replicas and before the
	// primary's first tick.
	HoldReasonObservedAt *time.Time `json:"hold_reason_observed_at,omitempty"`
}

func (s *Server) startScaleOutAutoscaler(ctx context.Context) {
	if s == nil || !s.scaleOutEnabled || s.store == nil {
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	s.backgroundMu.Lock()
	if s.scaleOutAutoscalerCancel != nil {
		s.scaleOutAutoscalerCancel()
	}
	s.scaleOutAutoscalerCancel = cancel
	s.backgroundMu.Unlock()

	if !s.launchBackground(func() {
		s.refreshScaleOutStateCache(loopCtx)
		ticker := time.NewTicker(scaleOutAutoscalerInterval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				evalCtx, evalCancel := context.WithTimeout(loopCtx, scaleOutAutoscalerEvalTimeout)
				if _, err := s.evaluateScaleOutOnce(evalCtx, time.Now().UTC()); err != nil && loopCtx.Err() == nil {
					slog.Warn("scale-out autoscaler evaluation failed", "err", err)
				}
				evalCancel()
			}
		}
	}) {
		cancel()
	}
}

func (s *Server) setCachedScaleOutState(state storage.ControllerScaleState) {
	if s == nil {
		return
	}
	if state.DesiredSlots < 1 {
		state.DesiredSlots = 1
	}
	maxSlots := s.effectiveMaxSlots()
	s.scaleOutStateMu.Lock()
	s.scaleOutState = state
	s.scaleOutStateLoaded = true
	observed := max(state.DesiredSlots, maxSlots)
	if observed > s.maxObservedScaleOutSlots {
		s.maxObservedScaleOutSlots = min(64, observed)
	}
	s.scaleOutStateMu.Unlock()
}

func (s *Server) setCachedScaleOutStateIfNewer(state storage.ControllerScaleState) bool {
	if s == nil {
		return false
	}
	if state.DesiredSlots < 1 {
		state.DesiredSlots = 1
	}
	maxSlots := s.effectiveMaxSlots()
	s.scaleOutStateMu.Lock()
	defer s.scaleOutStateMu.Unlock()
	if s.scaleOutStateLoaded && !s.scaleOutState.UpdatedAt.IsZero() && !state.UpdatedAt.IsZero() && state.UpdatedAt.Before(s.scaleOutState.UpdatedAt) {
		return false
	}
	s.scaleOutState = state
	s.scaleOutStateLoaded = true
	observed := max(state.DesiredSlots, maxSlots)
	if observed > s.maxObservedScaleOutSlots {
		s.maxObservedScaleOutSlots = min(64, observed)
	}
	return true
}

func (s *Server) cachedScaleOutState() (storage.ControllerScaleState, bool) {
	if s == nil {
		return storage.DefaultControllerScaleState(), false
	}
	s.scaleOutStateMu.RLock()
	loaded := s.scaleOutStateLoaded
	st := s.scaleOutState
	s.scaleOutStateMu.RUnlock()
	if !loaded {
		return storage.DefaultControllerScaleState(), false
	}
	return st, true
}

type highestActiveWorkerSlotReader interface {
	HighestActiveWorkerSlotContext(ctx context.Context) (int, error)
}

func (s *Server) refreshScaleOutStateCache(ctx context.Context) (storage.ControllerScaleState, error) {
	if s == nil || s.store == nil {
		return storage.DefaultControllerScaleState(), nil
	}
	reader, ok := s.store.(controllerScaleStateReader)
	if !ok {
		return storage.DefaultControllerScaleState(), nil
	}
	state, err := reader.GetControllerScaleStateContext(ctx)
	if err != nil {
		return storage.DefaultControllerScaleState(), err
	}
	s.observeHighestActiveWorkerSlot(ctx)
	if !s.setCachedScaleOutStateIfNewer(state) {
		cached, _ := s.cachedScaleOutState()
		return cached, nil
	}
	return state, nil
}

// observeHighestActiveWorkerSlot raises maxObservedScaleOutSlots to cover the
// highest worker slot that still owns durable work, so slot-lease scans and
// generator partitions keep covering orphaned slots above max_slots. Followers
// run it on every refresh. The primary's autoscaler tick and fixed-mode
// reconcile never refresh the cache; they note the result of the scan they
// already run (noteHighestActiveWorkerSlot), or rescan with a bounded deadline
// when they fail before reaching it (observeHighestActiveWorkerSlotBounded).
func (s *Server) observeHighestActiveWorkerSlot(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	slotReader, ok := s.store.(highestActiveWorkerSlotReader)
	if !ok || slotReader == nil {
		return
	}
	highestSlot, err := slotReader.HighestActiveWorkerSlotContext(ctx)
	if err != nil {
		return
	}
	s.noteHighestActiveWorkerSlot(highestSlot)
}

// observeHighestActiveWorkerSlotBounded runs the scan for a primary tick that
// failed before its own scan, with a one-second deadline detached from the
// tick's (possibly expired) context so a failing store cannot stall it. A
// cancelled tick (shutdown) skips it.
func (s *Server) observeHighestActiveWorkerSlotBounded(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	scanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	s.observeHighestActiveWorkerSlot(scanCtx)
}

// noteHighestActiveWorkerSlot raises maxObservedScaleOutSlots to cover
// highestSlot, a result of HighestActiveWorkerSlotContext.
func (s *Server) noteHighestActiveWorkerSlot(highestSlot int) {
	if s == nil || highestSlot < 1 {
		return
	}
	s.scaleOutStateMu.Lock()
	if highestSlot+1 > s.maxObservedScaleOutSlots {
		s.maxObservedScaleOutSlots = min(scaleOutMaxSlotsCap, highestSlot+1)
	}
	s.scaleOutStateMu.Unlock()
}

func (s *Server) isRetiringController() bool {
	if s == nil || !s.scaleOutEnabled || !s.haExecution || strings.TrimSpace(s.controllerID) == "" {
		return false
	}
	if s.leadership != nil && s.leadership.leader.Load() && s.leadership.IsLeader() {
		return false
	}
	if s.runner != nil && s.runner.leadership != nil && s.runner.leadership.leader.Load() && s.runner.holdsExecutionLeadership() {
		return false
	}
	st, ok := s.cachedScaleOutState()
	if !ok {
		return false
	}
	return strings.TrimSpace(st.RetiringInstanceID) != "" && st.RetiringInstanceID == s.controllerID
}

func (s *Server) isSlotDrainingOrRetired(slot int) bool {
	if s == nil || slot < 1 {
		return false
	}
	st, ok := s.cachedScaleOutState()
	if !ok {
		return false
	}
	return slices.Contains(st.DrainingSlots, slot) ||
		slices.Contains(st.ManualDrainSlots, slot) ||
		slices.Contains(st.RetiredSlots, slot)
}

func (s *Server) isSlotOpenForPlacement(slot int) bool {
	if slot < 0 {
		return false
	}
	if slot == 0 {
		return true
	}
	if slot >= s.effectiveMaxSlots() {
		return false
	}
	st, ok := s.cachedScaleOutState()
	if !ok {
		st, ok = s.ensureScaleOutStateLoadedForContention()
		if !ok {
			// Fail closed on cold/unavailable scale-out state so placements never
			// target draining, retired, or closed worker slots.
			return false
		}
	}
	if !s.scaleOutAutoscaling {
		return !slices.Contains(st.DrainingSlots, slot) &&
			!slices.Contains(st.ManualDrainSlots, slot) &&
			!slices.Contains(st.RetiredSlots, slot)
	}
	if slot >= st.DesiredSlots {
		return false
	}
	return !slices.Contains(st.DrainingSlots, slot) &&
		!slices.Contains(st.ManualDrainSlots, slot) &&
		!slices.Contains(st.RetiredSlots, slot)
}

func (s *Server) ensureScaleOutStateLoadedForContention() (storage.ControllerScaleState, bool) {
	st, ok := s.cachedScaleOutState()
	if ok || s == nil || s.store == nil {
		return st, ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	refreshed, err := s.refreshScaleOutStateCache(ctx)
	if err != nil {
		return storage.DefaultControllerScaleState(), false
	}
	return refreshed, true
}

func (s *Server) maxTrackedScaleOutSlots() int {
	if s == nil {
		return 1
	}
	limit := s.effectiveMaxSlots()
	s.scaleOutStateMu.RLock()
	if s.maxObservedScaleOutSlots > limit {
		limit = s.maxObservedScaleOutSlots
	}
	if s.scaleOutStateLoaded {
		if s.scaleOutState.DesiredSlots > limit {
			limit = s.scaleOutState.DesiredSlots
		}
		for _, lists := range [][]int{s.scaleOutState.DrainingSlots, s.scaleOutState.ManualDrainSlots, s.scaleOutState.RetiredSlots} {
			for _, slot := range lists {
				if slot+1 > limit {
					limit = slot + 1
				}
			}
		}
	}
	s.scaleOutStateMu.RUnlock()
	if limit > scaleOutMaxSlotsCap {
		return scaleOutMaxSlotsCap
	}
	return max(1, limit)
}

func (s *Server) workerSlotNeedsOrphanRecovery(slot int) bool {
	if s == nil || !s.scaleOutEnabled || slot < 1 || slot >= scaleOutMaxSlotsCap || s.store == nil {
		return false
	}
	emptinessReader, ok := s.store.(workerSlotEmptinessReader)
	if !ok {
		return false
	}
	now := time.Now()
	s.orphanRecoveryCacheMu.Lock()
	if s.orphanRecoveryCache != nil {
		if entry, exists := s.orphanRecoveryCache[slot]; exists && now.Sub(entry.checkedAt) < orphanRecoveryCacheTTL {
			s.orphanRecoveryCacheMu.Unlock()
			return entry.needed
		}
	}
	s.orphanRecoveryCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	emptiness, err := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
	needed := false
	if err == nil && !emptiness.LiveLease {
		needed = emptiness.ActiveTests > 0 ||
			emptiness.PendingGrants > 0 ||
			emptiness.QuotaReservations > 0 ||
			emptiness.PendingArchives > 0 ||
			emptiness.ProvisioningReqs > 0 ||
			emptiness.CapacityIntents > 0 ||
			emptiness.OpenLiveTables > 0
	}
	s.orphanRecoveryCacheMu.Lock()
	if s.orphanRecoveryCache == nil {
		s.orphanRecoveryCache = make(map[int]orphanRecoveryCacheEntry)
	}
	s.orphanRecoveryCache[slot] = orphanRecoveryCacheEntry{needed: needed, checkedAt: time.Now()}
	s.orphanRecoveryCacheMu.Unlock()
	return needed
}

func (s *Server) isControllerSlotContentionAllowed(slot int) bool {
	if s == nil || !s.scaleOutEnabled {
		return slot == 0
	}
	if s.isRetiringController() {
		return false
	}
	if slot == 0 {
		return true
	}
	if slot >= scaleOutMaxSlotsCap {
		return false
	}
	if slot >= s.effectiveMaxSlots() {
		return s.workerSlotNeedsOrphanRecovery(slot)
	}
	st, ok := s.cachedScaleOutState()
	if !s.scaleOutAutoscaling {
		// Fixed mode: load durable manual-drain state if cache is still cold so a restarted
		// standby cannot reclaim a manually drained slot before its first heartbeat.
		if !ok {
			st, ok = s.ensureScaleOutStateLoadedForContention()
		}
		if ok && (slices.Contains(st.DrainingSlots, slot) ||
			slices.Contains(st.ManualDrainSlots, slot) ||
			slices.Contains(st.RetiredSlots, slot)) {
			return s.workerSlotNeedsOrphanRecovery(slot)
		}
		if slot >= 1 && s.fixedModeStandbyReserveBlocksSlot(slot) {
			return s.workerSlotNeedsOrphanRecovery(slot)
		}
		return true
	}
	if !ok {
		st, ok = s.ensureScaleOutStateLoadedForContention()
		if !ok {
			// Before durable desired_slots can be loaded in autoscaling mode, still recover orphaned slots.
			return s.workerSlotNeedsOrphanRecovery(slot)
		}
	}
	if slot >= st.DesiredSlots ||
		slices.Contains(st.DrainingSlots, slot) ||
		slices.Contains(st.ManualDrainSlots, slot) ||
		slices.Contains(st.RetiredSlots, slot) {
		return s.workerSlotNeedsOrphanRecovery(slot)
	}
	return true
}

// fixedModeReserveInputs are the registry and lease reads the fixed-mode
// standby reserve decides from. They do not depend on the slot asked about,
// so one leadership tick's contention scan over every slot shares one read
// instead of a registry list and a lease read per slot each. Outside a scan
// every call reads afresh.
type fixedModeReserveInputs struct {
	scanSeq                    uint64
	registryErr                bool
	liveNonRetiring            int
	liveHeldSlots              map[int]bool
	nonRetiringRegisteredSlots map[int]bool
}

func (s *Server) fixedModeStandbyReserveBlocksSlot(slot int) bool {
	if s == nil || s.scaleOutAutoscaling || slot < 1 {
		return false
	}
	standbys := s.effectiveStandbys()
	if standbys <= 0 || s.store == nil {
		return false
	}
	registry, ok := s.store.(controllerInstanceStore)
	if !ok || registry == nil {
		return false
	}
	in := s.cachedFixedModeReserveInputs(registry)
	if in.registryErr {
		// Fail closed on registry read errors for worker slots; orphan recovery in the caller still runs.
		return true
	}
	if in.liveNonRetiring <= 0 {
		return true
	}
	allowedSlots := max(1, in.liveNonRetiring-standbys)
	st, hasState := s.cachedScaleOutState()
	ordinal := 0
	for candidateSlot := 0; candidateSlot < slot; candidateSlot++ {
		if candidateSlot > 0 && hasState &&
			slices.Contains(st.RetiredSlots, candidateSlot) &&
			!in.liveHeldSlots[candidateSlot] &&
			!in.nonRetiringRegisteredSlots[candidateSlot] {
			continue
		}
		ordinal++
	}
	return ordinal >= allowedSlots
}

func (s *Server) cachedFixedModeReserveInputs(registry controllerInstanceStore) fixedModeReserveInputs {
	seq, scanning := s.leadership.contendScan()
	if !scanning {
		return s.readFixedModeReserveInputs(registry)
	}
	s.fixedModeReserveMu.Lock()
	cached := s.fixedModeReserveCache
	s.fixedModeReserveMu.Unlock()
	if cached != nil && cached.scanSeq == seq {
		return *cached
	}
	in := s.readFixedModeReserveInputs(registry)
	in.scanSeq = seq
	s.fixedModeReserveMu.Lock()
	s.fixedModeReserveCache = &in
	s.fixedModeReserveMu.Unlock()
	return in
}

func (s *Server) readFixedModeReserveInputs(registry controllerInstanceStore) fixedModeReserveInputs {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	records, err := registry.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		return fixedModeReserveInputs{registryErr: true}
	}
	liveNonRetiring := 0
	seenSelf := false
	seenControllers := make([]storage.ControllerInstanceRecord, 0, len(records))
	registeredSlots := make(map[int]bool, len(records))
	nonRetiringRegisteredSlots := make(map[int]bool, len(records))
	liveHeldSlots := make(map[int]bool, len(records))
	for _, rec := range records {
		seenControllers = append(seenControllers, rec)
		if rec.ExecutionSlot != nil && *rec.ExecutionSlot >= 0 {
			registeredSlots[*rec.ExecutionSlot] = true
			if !strings.EqualFold(strings.TrimSpace(rec.State), "retiring") {
				nonRetiringRegisteredSlots[*rec.ExecutionSlot] = true
			}
		}
		if rec.ID == s.controllerID {
			seenSelf = true
		}
		if strings.EqualFold(strings.TrimSpace(rec.State), "retiring") {
			continue
		}
		liveNonRetiring++
	}
	if !seenSelf && s.controllerID != "" && !s.isRetiringController() {
		liveNonRetiring++
	}
	// Also count unregistered live slot lease holders (for example a freshly
	// started worker that acquired a slot before its first registry heartbeat)
	// without double-counting registered active or retiring controllers.
	if leaseReader, ok := s.store.(interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}); ok && leaseReader != nil {
		now := time.Now().UTC()
		maxSlots := s.effectiveMaxSlots()
		matchesKnownController := func(ownerID string) bool {
			ownerID = strings.TrimSpace(ownerID)
			if ownerID == "" {
				return true
			}
			// A controller ID may itself contain "/", so the holder is the
			// token without its last two parts, never a "/" prefix: ID
			// "ctrl" must not claim the lease of controller "ctrl/<uuid>".
			holder := executionLeaseHolderIdentity(ownerID)
			if s.controllerID != "" && (ownerID == s.controllerID || holder == s.controllerID) {
				return true
			}
			for _, rec := range seenControllers {
				if rec.ID == "" {
					continue
				}
				if ownerID == rec.ID || holder == rec.ID {
					return true
				}
			}
			return false
		}
		for candidateSlot := 0; candidateSlot < maxSlots; candidateSlot++ {
			leaseName, nameErr := storage.ExecutionLeaseNameForSlot(candidateSlot)
			if nameErr != nil {
				continue
			}
			state, found, readErr := leaseReader.SchedulerLeaseStateContext(ctx, leaseName)
			if readErr != nil || !found || state.Expired || !state.ExpiresAt.After(now) {
				continue
			}
			liveHeldSlots[candidateSlot] = true
			if !registeredSlots[candidateSlot] && !matchesKnownController(state.OwnerID) {
				liveNonRetiring++
			}
		}
	}
	return fixedModeReserveInputs{
		liveNonRetiring:            liveNonRetiring,
		liveHeldSlots:              liveHeldSlots,
		nonRetiringRegisteredSlots: nonRetiringRegisteredSlots,
	}
}

func (s *Server) maybeReleaseRetiredWorkerSlot() {
	if s == nil || !s.scaleOutEnabled || s.leadership == nil {
		return
	}
	slot := s.leadership.slot()
	if slot < 1 || !s.leadership.IsLeader() {
		return
	}
	st, ok := s.cachedScaleOutState()
	if !ok {
		return
	}
	maxSlots := s.effectiveMaxSlots()
	releaseIndicated := func(state storage.ControllerScaleState, currentSlot int) bool {
		if currentSlot < 1 {
			return false
		}
		if slices.Contains(state.RetiredSlots, currentSlot) || currentSlot >= maxSlots {
			return true
		}
		return s.scaleOutAutoscaling && currentSlot >= state.DesiredSlots &&
			!slices.Contains(state.DrainingSlots, currentSlot) && !slices.Contains(state.ManualDrainSlots, currentSlot)
	}
	// Decide from cached state first, without the step-down flag and without
	// a database read: on most heartbeats and ticks nothing indicates a
	// release, and a grant arriving meanwhile must be accepted (SO-73). Only
	// when a release is indicated does the worker raise the flag, which makes
	// grant acceptance refuse, and confirm with a bounded fresh read.
	if !releaseIndicated(st, slot) || s.hasLocalActiveSlotWork(slot) {
		return
	}
	confirm := func(currentSlot int) bool {
		latestState := st
		if reader, okR := s.store.(controllerScaleStateReader); okR && reader != nil {
			timeout := s.releaseConfirmReadTimeout()
			readCtx, cancel := context.WithTimeout(context.Background(), timeout)
			freshState, freshErr := reader.GetControllerScaleStateContext(readCtx)
			cancel()
			if freshErr != nil {
				// Unconfirmed: keep the slot; the next heartbeat retries
				// with a wider bound, so a slow database delays scale-in
				// but cannot block it forever.
				misses := s.releaseConfirmMisses.Add(1)
				slog.Warn("worker slot release not confirmed: scale-state read failed; keeping the slot",
					"slot", currentSlot, "timeout", timeout, "consecutive_misses", misses, "error", freshErr)
				return false
			}
			s.releaseConfirmMisses.Store(0)
			latestState = freshState
		}
		return releaseIndicated(latestState, currentSlot) && !s.hasLocalActiveSlotWork(currentSlot)
	}
	s.leadership.ReleaseSlotIfRetired(confirm)
}

// scaleOutReleaseConfirmReadTimeout bounds the fresh scale-state read that
// confirms a worker's slot release while grant acceptance is refused. Each
// consecutive failed read doubles the bound, up to
// scaleOutReleaseConfirmReadMaxTimeout.
const (
	scaleOutReleaseConfirmReadTimeout    = 500 * time.Millisecond
	scaleOutReleaseConfirmReadMaxTimeout = 4 * time.Second
)

func (s *Server) releaseConfirmReadTimeout() time.Duration {
	timeout := scaleOutReleaseConfirmReadTimeout
	for misses := s.releaseConfirmMisses.Load(); misses > 0 && timeout < scaleOutReleaseConfirmReadMaxTimeout; misses-- {
		timeout *= 2
	}
	return min(timeout, scaleOutReleaseConfirmReadMaxTimeout)
}

func (s *Server) hasLocalActiveSlotWork(slot int) bool {
	if s == nil {
		return false
	}
	if s.leadership != nil && !s.leadership.IsAdmitted() && !s.executionRecovery.waitingWithRunsHeld() {
		// Keep a newly acquired slot until startup adoption/recovery admission
		// settles. A recovery that waits for slot 0's generator names after
		// holding the slot's runs (R6 M1) is not work itself: the held runs
		// are, below, so a drained or retired slot is released once they end.
		return true
	}
	if s.hostedSessionCount() > 0 || s.hasLocalRetainedSessionWork() {
		return true
	}
	if s.runner == nil {
		return false
	}
	s.runner.mu.RLock()
	s.runner.archiveCommitMu.Lock()
	localWork := len(s.runner.inFlightGrants) > 0 || len(s.runner.archiveCommitGates) > 0
	if !localWork {
		for _, test := range s.runner.tests {
			if test == nil {
				continue
			}
			ps := managedTestEffectivePlacementState(test)
			if test.grantSlot == slot && ps == "granted" {
				localWork = true
				break
			}
			if test.executionSlot != slot {
				continue
			}
			if test.remoteClient != nil || len(test.remoteClientsByTarget) != 0 ||
				len(test.remoteArchiveClientsByTarget) != 0 || test.remoteLifecycleCancel != nil ||
				ps == "in_window" || !runcontract.TerminalRunStatuses.Contains(test.Status) {
				localWork = true
				break
			}
		}
	}
	s.runner.archiveCommitMu.Unlock()
	s.runner.mu.RUnlock()
	if localWork {
		return true
	}
	if emptinessReader, ok := s.store.(workerSlotEmptinessReader); ok && slot >= 1 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		emptiness, err := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
		cancel()
		if err != nil || !emptiness.WorkEmpty() {
			return true
		}
	}
	return false
}

func (s *Server) hasLocalRetainedSessionWork() bool {
	if s == nil {
		return false
	}
	now := time.Now()
	s.replaySessionMu.Lock()
	for _, res := range s.replaySessionReservations {
		if res.state == replaySessionReservationRetained && (res.expiresAt.IsZero() || res.expiresAt.After(now)) {
			s.replaySessionMu.Unlock()
			return true
		}
	}
	s.replaySessionMu.Unlock()
	return false
}

func (s *Server) controllerPodNameHint() string {
	for _, key := range []string{"APEXLOAD_POD_NAME", "POD_NAME", "HOSTNAME"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) reconcileRetiringPodDeletionCost(ctx context.Context, retiring bool) {
	if s == nil || (!s.k8sRestart.Enabled && !s.scaleOutAutoscaling) || s.kubeRestarter == nil || strings.TrimSpace(s.k8sRestart.Namespace) == "" {
		return
	}
	annotator, ok := s.kubeRestarter.(kubePodAnnotator)
	if !ok || annotator == nil {
		return
	}
	s.retiringPodCostMu.Lock()
	defer s.retiringPodCostMu.Unlock()

	podName := s.retiringPodCostName
	resolvePodName := func() string {
		if podName != "" {
			return podName
		}
		podName = s.controllerPodNameHint()
		if podName == "" {
			host := hostOnlyFromAddr(s.controllerInternalAddress())
			if host != "" {
				if ref, err := s.kubeRestarter.PodByIP(ctx, s.k8sRestart.Namespace, s.controllerPodSelector(), host); err == nil {
					podName = strings.TrimSpace(ref.Name)
				}
			}
		}
		return podName
	}

	// On startup while not retiring, clear any stale pod-deletion-cost left on
	// this pod by an earlier container restart before advertising steady readiness.
	needsPatch := retiring != s.retiringPodCostPatched
	if !retiring && !s.retiringPodCostInitChecked {
		if candidate := resolvePodName(); candidate != "" {
			if pods, listErr := s.kubeRestarter.ListPods(ctx, s.k8sRestart.Namespace, s.controllerPodSelector()); listErr == nil {
				for _, pod := range pods {
					if pod.Name == candidate {
						s.retiringPodCostInitChecked = true
						if strings.TrimSpace(pod.Annotations[podDeletionCostAnnotationKey]) != "" {
							needsPatch = true
						}
						break
					}
				}
			}
		}
	}
	if !needsPatch {
		return
	}
	podName = resolvePodName()
	if podName == "" {
		return
	}
	var val *string
	if retiring {
		v := podDeletionCostRetiringValue
		val = &v
	}
	if err := annotator.PatchPodAnnotations(ctx, s.k8sRestart.Namespace, podName, map[string]*string{
		podDeletionCostAnnotationKey: val,
	}); err != nil {
		slog.Warn("failed to update controller pod-deletion-cost annotation", "pod", podName, "retiring", retiring, "err", err)
		return
	}
	pods, listErr := s.kubeRestarter.ListPods(ctx, s.k8sRestart.Namespace, s.controllerPodSelector())
	if listErr != nil {
		slog.Warn("failed to verify controller pod-deletion-cost annotation readback", "pod", podName, "retiring", retiring, "err", listErr)
		return
	}
	foundPod := false
	for _, pod := range pods {
		if pod.Name != podName {
			continue
		}
		foundPod = true
		var gotVal string
		var hasKey bool
		if pod.Annotations != nil {
			gotVal, hasKey = pod.Annotations[podDeletionCostAnnotationKey]
		}
		if retiring && (!hasKey || strings.TrimSpace(gotVal) != podDeletionCostRetiringValue) {
			slog.Warn("controller pod-deletion-cost annotation missing after patch readback", "pod", podName, "got", gotVal)
			return
		}
		if !retiring && hasKey && strings.TrimSpace(gotVal) != "" {
			slog.Warn("controller pod-deletion-cost annotation still present after clear readback", "pod", podName, "got", gotVal)
			return
		}
		break
	}
	if !foundPod {
		slog.Warn("controller pod missing from ListPods after pod-deletion-cost patch", "pod", podName, "retiring", retiring)
		return
	}
	s.retiringPodCostPatched = retiring
	s.retiringPodCostName = podName
}

func (s *Server) controllerPodSelector() string {
	if sel := strings.TrimSpace(os.Getenv("APEXLOAD_K8S_CONTROLLER_SELECTOR")); sel != "" {
		return sel
	}
	if dep := strings.TrimSpace(s.k8sRestart.ControllerDeployment); dep != "" && dep != "apexload-controller" {
		return fmt.Sprintf("app.kubernetes.io/name=%s,app.kubernetes.io/component=controller", dep)
	}
	return defaultControllerPodSelector
}

func hostOnlyFromAddr(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if idx := strings.Index(trimmed, "://"); idx >= 0 {
			trimmed = trimmed[idx+3:]
		}
		if slash := strings.IndexByte(trimmed, '/'); slash >= 0 {
			trimmed = trimmed[:slash]
		}
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		return strings.TrimSpace(host)
	}
	return trimmed
}

func (s *Server) noteScaleOutDemand(reason string) {
	if s == nil || !s.scaleOutEnabled {
		return
	}
	now := time.Now().UTC()
	s.scaleOutDemandMu.Lock()
	switch strings.TrimSpace(reason) {
	case "session_refusal":
		s.scaleOutSessionRefusalAt = now
	default:
		s.scaleOutPlacementDemand = now
	}
	s.scaleOutDemandMu.Unlock()
}

func (s *Server) recordSessionLoadRefusal(ctx context.Context) {
	if s == nil || !s.scaleOutEnabled {
		return
	}
	if s.runner != nil && s.runner.isPrimaryExecutionLeader() {
		s.noteScaleOutDemand("session_refusal")
		return
	}
	s.launchBackground(func() {
		peerCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = s.postInternalPeerCommand(peerCtx, 0, "report-scaleout-demand", map[string]string{"reason": "session_refusal"}, nil, 4096)
	})
}

func (s *Server) handleInternalReportScaleOutDemand(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.isPrimaryExecutionLeader() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	// Only the demand signal a controller actually reports is accepted, so a
	// peer cannot inject placement demand under another name (SO-15).
	if strings.TrimSpace(req.Reason) != "session_refusal" {
		writeError(w, http.StatusBadRequest, "unsupported scale-out demand reason")
		return
	}
	s.noteScaleOutDemand(req.Reason)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleInternalSyncScaleState(w http.ResponseWriter, r *http.Request) {
	if s == nil {
		writeError(w, http.StatusServiceUnavailable, "server unavailable")
		return
	}
	var req struct {
		ScaleState storage.ControllerScaleState `json:"scale_state"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.ScaleState.DesiredSlots < 1 {
		req.ScaleState.DesiredSlots = 1
	}
	if !s.setCachedScaleOutStateIfNewer(req.ScaleState) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored_stale": true})
		return
	}
	s.reconcileRetiringPodDeletionCost(r.Context(), s.isRetiringController())
	if s.scaleOutEnabled {
		s.maybeReleaseRetiredWorkerSlot()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) broadcastScaleStateToPeers(ctx context.Context, state storage.ControllerScaleState) {
	if s == nil || !s.scaleOutEnabled {
		return
	}
	reader, ok := s.store.(controllerInstanceReader)
	if !ok {
		return
	}
	instances, err := reader.ListLiveControllerInstancesContext(ctx)
	if err != nil {
		return
	}
	for _, inst := range instances {
		if inst.ID == s.controllerID || strings.TrimSpace(inst.InternalAddr) == "" {
			continue
		}
		if !s.validatePeerTargetAddr(inst.InternalAddr) {
			continue
		}
		targetID := strings.TrimSpace(inst.ID)
		targetAddr := strings.TrimSpace(inst.InternalAddr)
		s.launchBackground(func() {
			pCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _, _ = s.postInternalPeerCommandToControllerAddr(pCtx, targetID, targetAddr, "sync-scale-state", map[string]any{"scale_state": state}, nil, 4096)
		})
	}
}

func (s *Server) currentControllerScaleStateView(ctx context.Context, live []storage.ControllerInstanceRecord) *ControllerScaleStateView {
	if s == nil || !s.scaleOutEnabled {
		return nil
	}
	state, err := s.refreshScaleOutStateCache(ctx)
	if err != nil {
		state, _ = s.cachedScaleOutState()
	}
	effectiveState := state
	if !s.scaleOutAutoscaling {
		effectiveState.DesiredSlots = max(1, s.effectiveMaxSlots())
	} else if effectiveState.DesiredSlots < 1 {
		effectiveState.DesiredSlots = 1
	}
	activeSlots, activeErr := s.activeWorkerSlotsContext(ctx)
	desiredReplicas := computeRequiredControllerReplicasWithActiveSlots(effectiveState, s.effectiveStandbys(), live, activeSlots)
	if activeErr != nil {
		desiredReplicas = max(desiredReplicas, len(live))
	}
	if state.HeldDesiredReplicas > desiredReplicas {
		desiredReplicas = state.HeldDesiredReplicas
	}
	view := &ControllerScaleStateView{
		DesiredSlots:        effectiveState.DesiredSlots,
		DesiredReplicas:     max(1, desiredReplicas),
		HeldDesiredReplicas: state.HeldDesiredReplicas,
		Standbys:            s.effectiveStandbys(),
		MaxSlots:            s.effectiveMaxSlots(),
		DrainingSlots:       nonNilIntSlice(state.DrainingSlots),
		ManualDrainSlots:    nonNilIntSlice(state.ManualDrainSlots),
		RetiredSlots:        nonNilIntSlice(state.RetiredSlots),
		RetiringInstanceID:  state.RetiringInstanceID,
		LastScaleOutAt:      state.LastScaleOutAt,
		LastScaleInAt:       state.LastScaleInAt,
		UpdatedAt:           state.UpdatedAt,
	}
	if configured, deployed, clamped := s.configuredMaxSlotsClamp(); clamped {
		view.ConfiguredMaxSlots = configured
		view.DeployedMaxSlots = deployed
		view.MaxSlotsClamped = true
	}
	if s.runner != nil && s.runner.isPrimaryExecutionLeader() {
		reason, detail, observedAt, current := s.scaleHoldFrozen(time.Now())
		view.HoldReasonAuthoritative = current
		view.HoldFrozenReason, view.PodListError = reason, detail
		if !observedAt.IsZero() {
			observed := observedAt.UTC()
			view.HoldReasonObservedAt = &observed
		}
	}
	return view
}

func nonNilIntSlice(slots []int) []int {
	if len(slots) == 0 {
		return []int{}
	}
	return slices.Clone(slots)
}

func (s *Server) activeWorkerSlotsContext(ctx context.Context) (map[int]bool, error) {
	if s == nil || s.store == nil {
		return nil, nil
	}
	slotReader, okS := s.store.(highestActiveWorkerSlotReader)
	if !okS || slotReader == nil {
		return nil, nil
	}
	highestSlot, err := slotReader.HighestActiveWorkerSlotContext(ctx)
	if err != nil {
		return nil, err
	}
	if highestSlot < 1 {
		return nil, nil
	}
	limit := min(scaleOutMaxSlotsCap, highestSlot)
	active := map[int]bool{highestSlot: true}
	if emptinessReader, okE := s.store.(workerSlotEmptinessReader); okE && emptinessReader != nil {
		for slot := 1; slot < limit; slot++ {
			emp, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
			if checkErr != nil || !emp.WorkEmpty() {
				active[slot] = true
			}
		}
	}
	return active, nil
}

func computeRequiredControllerReplicas(state storage.ControllerScaleState, standbys int, live []storage.ControllerInstanceRecord) int {
	return computeRequiredControllerReplicasWithActiveSlots(state, standbys, live, nil)
}

func computeRequiredControllerReplicasWithActiveSlots(state storage.ControllerScaleState, standbys int, live []storage.ControllerInstanceRecord, activeWorkerSlots map[int]bool) int {
	desiredSlots := max(1, state.DesiredSlots)
	heldBySlot := make(map[int]bool, len(live))
	liveExtraSlots := make(map[int]bool)
	// Never terminate a worker pod still holding a slot >= desiredSlots
	// (draining, manual-drain, retired, or lowered max_slots) until it finishes
	// draining and releases its lease.
	extraHeld := 0
	for _, inst := range live {
		if inst.ExecutionSlot == nil {
			continue
		}
		if *inst.ExecutionSlot >= desiredSlots {
			extraHeld++
			liveExtraSlots[*inst.ExecutionSlot] = true
			continue
		}
		heldBySlot[*inst.ExecutionSlot] = true
	}
	// If a worker pod exited or crashed before relinquishing/recovering active
	// tests or capacity allocations on a slot >= desiredSlots, retain enough
	// controller replicas to host a recovery worker on that slot until drained.
	for slot := range activeWorkerSlots {
		if slot >= desiredSlots && !liveExtraSlots[slot] {
			extraHeld++
		}
	}
	inactiveManualRetired := 0
	for _, slot := range state.ManualDrainSlots {
		if slot >= 1 && slot < desiredSlots && slices.Contains(state.RetiredSlots, slot) && !heldBySlot[slot] && !activeWorkerSlots[slot] {
			inactiveManualRetired++
		}
	}
	steady := max(1, desiredSlots-inactiveManualRetired) + max(0, standbys)
	return max(1, steady+extraHeld)
}

func (s *Server) reconcileFixedModeManualDrains(ctx context.Context) (storage.ControllerScaleState, error) {
	if s == nil || s.store == nil || !s.scaleOutEnabled || s.runner == nil || !s.runner.isPrimaryExecutionLeader() {
		return s.refreshScaleOutStateCache(ctx)
	}
	reader, okR := s.store.(controllerScaleStateReader)
	_, okW := s.store.(controllerScaleStateWriter)
	emptinessReader, okE := s.store.(workerSlotEmptinessReader)
	if !okR || !okW || !okE {
		return s.refreshScaleOutStateCache(ctx)
	}
	term, termErr := s.runner.captureExecutionLeaseTerm()
	if termErr != nil {
		return s.refreshScaleOutStateCache(ctx)
	}
	maxSlots := s.effectiveMaxSlots()
	var finalState storage.ControllerScaleState
	highestScanned := false
	for casAttempt := 0; casAttempt < maxScaleStateCASRetries; casAttempt++ {
		state, err := reader.GetControllerScaleStateContext(ctx)
		if err != nil {
			if !highestScanned {
				s.observeHighestActiveWorkerSlotBounded(ctx)
			}
			return state, err
		}
		origBytes, _ := json.Marshal(state)
		if maxSlots >= 1 {
			scanCeiling := max(maxSlots, max(s.scaleOutMaxSlots, state.DesiredSlots))
			if instReader, okI := s.store.(controllerInstanceReader); okI {
				if instances, instErr := instReader.ListLiveControllerInstancesContext(ctx); instErr == nil {
					for _, inst := range instances {
						if inst.ExecutionSlot != nil && *inst.ExecutionSlot >= maxSlots && *inst.ExecutionSlot+1 > scanCeiling && *inst.ExecutionSlot+1 <= 64 {
							scanCeiling = *inst.ExecutionSlot + 1
						}
					}
				}
			}
			if slotReader, okS := s.store.(highestActiveWorkerSlotReader); okS && slotReader != nil {
				highestScanned = true
				if highestSlot, slotErr := slotReader.HighestActiveWorkerSlotContext(ctx); slotErr == nil {
					s.noteHighestActiveWorkerSlot(highestSlot)
					if highestSlot >= maxSlots && highestSlot+1 > scanCeiling {
						scanCeiling = min(64, highestSlot+1)
					}
				}
			}
			if scanCeiling > 64 {
				scanCeiling = 64
			}
			for slot := maxSlots; slot < scanCeiling; slot++ {
				if slot < 1 || slices.Contains(state.DrainingSlots, slot) || slices.Contains(state.RetiredSlots, slot) {
					continue
				}
				emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
				if checkErr == nil && (!emptiness.WorkEmpty() || emptiness.LiveLease) {
					state.DrainingSlots = append(state.DrainingSlots, slot)
				}
			}
		}
		for _, slot := range state.ManualDrainSlots {
			if slot < 1 || slices.Contains(state.RetiredSlots, slot) {
				continue
			}
			emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
			if checkErr == nil && emptiness.WorkEmpty() {
				state.RetiredSlots = append(state.RetiredSlots, slot)
			}
		}
		remainingDraining := make([]int, 0, len(state.DrainingSlots))
		for _, slot := range state.DrainingSlots {
			if slot < 1 {
				continue
			}
			if maxSlots >= 1 && slot < maxSlots && !slices.Contains(state.ManualDrainSlots, slot) {
				state.RetiredSlots = removeIntFromSlice(state.RetiredSlots, slot)
				continue
			}
			emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
			if checkErr == nil && emptiness.WorkEmpty() {
				if !slices.Contains(state.RetiredSlots, slot) {
					state.RetiredSlots = append(state.RetiredSlots, slot)
				}
				continue
			}
			remainingDraining = append(remainingDraining, slot)
		}
		state.DrainingSlots = remainingDraining
		remainingRetired := make([]int, 0, len(state.RetiredSlots))
		for _, slot := range state.RetiredSlots {
			if slot < 1 {
				continue
			}
			if maxSlots >= 1 && slot < maxSlots && !slices.Contains(state.ManualDrainSlots, slot) {
				continue
			}
			if slot >= maxSlots || !slices.Contains(state.ManualDrainSlots, slot) {
				emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
				if checkErr == nil && emptiness.WorkEmpty() && !emptiness.LiveLease {
					state.ManualDrainSlots = removeIntFromSlice(state.ManualDrainSlots, slot)
					continue
				}
			}
			remainingRetired = append(remainingRetired, slot)
		}
		state.RetiredSlots = remainingRetired
		if maxSlots >= 1 {
			remainingManual := make([]int, 0, len(state.ManualDrainSlots))
			for _, slot := range state.ManualDrainSlots {
				if slot < 1 {
					continue
				}
				if slot >= maxSlots {
					emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
					if checkErr == nil && emptiness.WorkEmpty() && !emptiness.LiveLease {
						continue
					}
				}
				remainingManual = append(remainingManual, slot)
			}
			state.ManualDrainSlots = remainingManual
			if state.DesiredSlots > maxSlots {
				hasAboveMax := false
				for _, sl := range state.DrainingSlots {
					if sl >= maxSlots {
						hasAboveMax = true
						break
					}
				}
				if !hasAboveMax {
					for _, sl := range state.RetiredSlots {
						if sl >= maxSlots {
							hasAboveMax = true
							break
						}
					}
				}
				if !hasAboveMax {
					state.DesiredSlots = maxSlots
				}
			}
		}
		newBytes, _ := json.Marshal(state)
		if string(origBytes) != string(newBytes) {
			held, casMatched, saved, saveErr := saveControllerScaleStateWithCAS(ctx, s.store, term.ownerID, term.generation, state.Revision, state)
			if saveErr != nil {
				return state, saveErr
			}
			if !held {
				return s.refreshScaleOutStateCache(ctx)
			}
			if !casMatched {
				finalState = saved
				continue
			}
			s.setCachedScaleOutState(saved)
			s.broadcastScaleStateToPeers(ctx, saved)
			finalState = saved
		} else {
			s.setCachedScaleOutState(state)
			finalState = state
		}
		if maxSlots == 1 && finalState.DesiredSlots <= 1 && len(finalState.DrainingSlots) == 0 && len(finalState.ManualDrainSlots) == 0 && len(finalState.RetiredSlots) == 0 {
			if resetter, ok := s.store.(interface{ ResetUnboundIntendedSlotsContext(context.Context) error }); ok {
				_ = resetter.ResetUnboundIntendedSlotsContext(ctx)
			}
		}
		return finalState, nil
	}
	return s.refreshScaleOutStateCache(ctx)
}

func (s *Server) rememberSlotInstanceRecord(slot int, inst storage.ControllerInstanceRecord) {
	if s == nil || slot < 0 || strings.TrimSpace(inst.ID) == "" {
		return
	}
	s.scaleOutSlotInstanceMu.Lock()
	defer s.scaleOutSlotInstanceMu.Unlock()
	if s.scaleOutLastSlotInstances == nil {
		s.scaleOutLastSlotInstances = make(map[int]storage.ControllerInstanceRecord)
	}
	if s.scaleOutLastSlotSeenAt == nil {
		s.scaleOutLastSlotSeenAt = make(map[int]time.Time)
	}
	copied := inst
	copied.LoadComponents = cloneLoadComponentsMap(inst.LoadComponents)
	s.scaleOutLastSlotInstances[slot] = copied
	s.scaleOutLastSlotSeenAt[slot] = time.Now()
}

// slotInstanceRecordMaxAge bounds how long a slot holder's last registry
// record stands in for a missing heartbeat while its slot lease stays live:
// three registry TTLs. Past it the holder's load is unknown (SO-48).
const slotInstanceRecordMaxAge = 3 * controllerInstanceTTL

func (s *Server) cachedSlotInstanceRecord(slot int, holderID string) (storage.ControllerInstanceRecord, bool) {
	if s == nil || slot < 0 || strings.TrimSpace(holderID) == "" {
		return storage.ControllerInstanceRecord{}, false
	}
	s.scaleOutSlotInstanceMu.Lock()
	defer s.scaleOutSlotInstanceMu.Unlock()
	if s.scaleOutLastSlotInstances == nil {
		return storage.ControllerInstanceRecord{}, false
	}
	cached, ok := s.scaleOutLastSlotInstances[slot]
	if !ok || strings.TrimSpace(cached.ID) != strings.TrimSpace(holderID) {
		return storage.ControllerInstanceRecord{}, false
	}
	if seenAt := s.scaleOutLastSlotSeenAt[slot]; seenAt.IsZero() || time.Since(seenAt) >= slotInstanceRecordMaxAge {
		return storage.ControllerInstanceRecord{}, false
	}
	copied := cached
	copied.LoadComponents = cloneLoadComponentsMap(cached.LoadComponents)
	return copied, true
}

func cloneLoadComponentsMap(src map[string]float64) map[string]float64 {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]float64, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (s *Server) listLiveExecutionSlotLeaseOwners(ctx context.Context, scanCeiling int) (bySlot map[int]string, slotByHolder map[string]int) {
	bySlot = make(map[int]string)
	slotByHolder = make(map[string]int)
	if s == nil || s.store == nil {
		return bySlot, slotByHolder
	}
	leaseReader, ok := s.store.(executionLeaseStateStore)
	if !ok || leaseReader == nil {
		return bySlot, slotByHolder
	}
	if scanCeiling < 1 {
		scanCeiling = 1
	}
	if scanCeiling > scaleOutMaxSlotsCap {
		scanCeiling = scaleOutMaxSlotsCap
	}
	for slot := 0; slot < scanCeiling; slot++ {
		leaseName := storage.ExecutionLeaseName
		if slot >= 1 {
			var err error
			leaseName, err = storage.ExecutionLeaseNameForSlot(slot)
			if err != nil {
				continue
			}
		}
		row, found, readErr := leaseReader.SchedulerLeaseStateContext(ctx, leaseName)
		if readErr != nil || !found || row.Expired {
			continue
		}
		holderID := executionLeaseHolderIdentity(row.OwnerID)
		if holderID != "" {
			bySlot[slot] = holderID
			slotByHolder[holderID] = slot
		}
	}
	return bySlot, slotByHolder
}

func (s *Server) evaluateScaleOutOnce(ctx context.Context, now time.Time) (storage.ControllerScaleState, error) {
	if s == nil || !s.scaleOutEnabled || s.store == nil {
		return storage.DefaultControllerScaleState(), nil
	}
	maxSlots := s.effectiveMaxSlots()
	if s.leadership != nil {
		s.leadership.setMaxSlots(s.maxTrackedScaleOutSlots())
	}
	if !s.scaleOutAutoscaling || s.runner == nil || !s.runner.isPrimaryExecutionLeader() {
		var (
			st  storage.ControllerScaleState
			err error
		)
		if !s.scaleOutAutoscaling && s.runner != nil && s.runner.isPrimaryExecutionLeader() {
			st, err = s.reconcileFixedModeManualDrains(ctx)
		} else {
			st, err = s.refreshScaleOutStateCache(ctx)
		}
		if err == nil {
			if s.leadership != nil {
				s.leadership.setMaxSlots(s.maxTrackedScaleOutSlots())
			}
			s.reconcileRetiringPodDeletionCost(ctx, s.isRetiringController())
			s.maybeReleaseRetiredWorkerSlot()
			if s.runner != nil && s.runner.isPrimaryExecutionLeader() && (s.hasDueUnboundQueuedRun(now) || s.hasPendingControllerCapacityTest()) {
				s.launchBackground(func() {
					s.runner.promotePendingTests()
				})
			}
		}
		return st, err
	}
	reader, ok := s.store.(controllerScaleStateReader)
	_, okW := s.store.(controllerScaleStateWriter)
	instReader, okI := s.store.(controllerInstanceReader)
	if !ok || !okW || !okI {
		return storage.DefaultControllerScaleState(), nil
	}
	term, termErr := s.runner.captureExecutionLeaseTerm()
	if termErr != nil {
		return s.refreshScaleOutStateCache(ctx)
	}
	highestScanned := false
	// A tick that fails before its own highest-active-slot scan still
	// rescans (bounded), so slot-lease scans keep covering orphaned slots
	// above max_slots while the store is failing.
	scanOnEarlyError := func() {
		if !highestScanned {
			s.observeHighestActiveWorkerSlotBounded(ctx)
		}
	}
	for casAttempt := 0; casAttempt < maxScaleStateCASRetries; casAttempt++ {
		state, err := reader.GetControllerScaleStateContext(ctx)
		if err != nil {
			scanOnEarlyError()
			return state, err
		}
		instances, err := instReader.ListLiveControllerInstancesContext(ctx)
		if err != nil {
			scanOnEarlyError()
			return state, err
		}

		origBytes, _ := json.Marshal(state)
		pinnedSlots, highestPinnedSlot, pinErr := s.pinnedPendingWorkerSlots(maxSlots, state.ManualDrainSlots)
		if pinErr != nil {
			scanOnEarlyError()
			return state, pinErr
		}
		settings := s.runner.GetSystemSettings().ControllerScaling
		if settings.PlacementThreshold <= 0 {
			settings = defaultControllerScalingSettings()
		}
		standbys := s.effectiveStandbys()

		// 1. Advance draining and manually drained worker slots to retired once empty,
		// pop top retired slots monotonically from DesiredSlots, and drop clean retired
		// slots without live leases.
		emptinessReader, hasEmptinessReader := s.store.(workerSlotEmptinessReader)
		if hasEmptinessReader {
			remainingDraining := make([]int, 0, len(state.DrainingSlots))
			for _, slot := range state.DrainingSlots {
				if slot < 1 {
					continue
				}
				if slot < maxSlots && !slices.Contains(state.ManualDrainSlots, slot) && pinnedSlots[slot] {
					remainingDraining = append(remainingDraining, slot)
					continue
				}
				emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
				if checkErr == nil && emptiness.WorkEmpty() {
					if !slices.Contains(state.RetiredSlots, slot) {
						state.RetiredSlots = append(state.RetiredSlots, slot)
					}
					continue
				}
				remainingDraining = append(remainingDraining, slot)
			}
			state.DrainingSlots = remainingDraining

			for _, slot := range state.ManualDrainSlots {
				if slot < 1 || slices.Contains(state.RetiredSlots, slot) {
					continue
				}
				emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
				if checkErr == nil && emptiness.WorkEmpty() {
					state.RetiredSlots = append(state.RetiredSlots, slot)
				}
			}

			for state.DesiredSlots > 1 {
				topSlot := state.DesiredSlots - 1
				if pinnedSlots[topSlot] && !slices.Contains(state.ManualDrainSlots, topSlot) {
					break
				}
				if slices.Contains(state.DrainingSlots, topSlot) || !slices.Contains(state.RetiredSlots, topSlot) {
					break
				}
				state.DesiredSlots--
				t := now.UTC()
				state.LastScaleInAt = &t
			}

			remainingRetired := make([]int, 0, len(state.RetiredSlots))
			for _, slot := range state.RetiredSlots {
				if slot < 1 {
					continue
				}
				emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
				if checkErr == nil && emptiness.WorkEmpty() && !emptiness.LiveLease && slot >= state.DesiredSlots &&
					(!slices.Contains(state.ManualDrainSlots, slot) || slot >= maxSlots) {
					state.ManualDrainSlots = removeIntFromSlice(state.ManualDrainSlots, slot)
					continue
				}
				remainingRetired = append(remainingRetired, slot)
			}
			state.RetiredSlots = remainingRetired

			// Prune clean out-of-range manual drain entries after max_slots is lowered so they
			// do not become unresumable blockers once their slot work and lease finish.
			remainingManual := make([]int, 0, len(state.ManualDrainSlots))
			for _, slot := range state.ManualDrainSlots {
				if slot < 1 {
					continue
				}
				if slot >= maxSlots {
					emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, slot)
					if checkErr == nil && emptiness.WorkEmpty() && !emptiness.LiveLease {
						continue
					}
				}
				remainingManual = append(remainingManual, slot)
			}
			state.ManualDrainSlots = remainingManual
		}

		// Cross-check durable scheduler_leases so standbys that just won a slot
		// are never marked retiring (SO-47) and slot holders missing registry
		// heartbeats during DB contention keep their last-known state (SO-48).
		leaseScanCeiling := max(s.maxTrackedScaleOutSlots(), max(state.DesiredSlots, maxSlots))
		liveSlotLeaseOwners, liveLeaseHolders := s.listLiveExecutionSlotLeaseOwners(ctx, leaseScanCeiling)

		// Build live slot map for load and queued-demand checks.
		liveBySlot := make(map[int]storage.ControllerInstanceRecord, len(instances))
		for _, inst := range instances {
			if inst.ExecutionSlot != nil && *inst.ExecutionSlot >= 0 {
				liveBySlot[*inst.ExecutionSlot] = inst
				s.rememberSlotInstanceRecord(*inst.ExecutionSlot, inst)
			}
		}
		// unknownLoadSlots are held by a live lease whose holder has neither a
		// registry row nor a recent cached record: its load is unknown.
		unknownLoadSlots := make(map[int]bool)
		for slot, holderID := range liveSlotLeaseOwners {
			if _, present := liveBySlot[slot]; present {
				continue
			}
			if cached, ok := s.cachedSlotInstanceRecord(slot, holderID); ok {
				slotCopy := slot
				cached.ExecutionSlot = &slotCopy
				liveBySlot[slot] = cached
			} else {
				slotCopy := slot
				liveBySlot[slot] = storage.ControllerInstanceRecord{
					ID:            holderID,
					ExecutionSlot: &slotCopy,
					State:         "accepting",
				}
				unknownLoadSlots[slot] = true
			}
		}

		openSlots := make([]int, 0, state.DesiredSlots)
		for slot := 0; slot < state.DesiredSlots; slot++ {
			if slot >= 1 && (slices.Contains(state.DrainingSlots, slot) ||
				slices.Contains(state.ManualDrainSlots, slot) ||
				slices.Contains(state.RetiredSlots, slot)) {
				continue
			}
			openSlots = append(openSlots, slot)
		}

		allOpenAboveScaleOut, allOpenAbovePlacement, allOpenBelowScaleIn := openSlotLoadSignals(openSlots, liveBySlot, unknownLoadSlots, settings)

		hasDueUnboundQueuedRun := s.hasDueUnboundQueuedRun(now)
		s.scaleOutDemandMu.Lock()
		recentPlacementDemand := !s.scaleOutPlacementDemand.IsZero() && now.Sub(s.scaleOutPlacementDemand) <= scaleOutDemandRecentWindow
		recentSessionRefusal := !s.scaleOutSessionRefusalAt.IsZero() && now.Sub(s.scaleOutSessionRefusalAt) <= scaleOutDemandRecentWindow
		nextHighLoadTicks := 0
		if allOpenAboveScaleOut {
			nextHighLoadTicks = s.scaleOutHighLoadTicks + 1
		}
		sustainedHighLoad := nextHighLoadTicks >= 2
		targetInSlot := state.DesiredSlots - 1
		nextTargetEmptyTicks := 0
		if allOpenBelowScaleIn && targetInSlot >= 1 && !slices.Contains(state.ManualDrainSlots, targetInSlot) && !pinnedSlots[targetInSlot] {
			curEmpty := 0
			if s.scaleOutEmptyTicks != nil {
				curEmpty = s.scaleOutEmptyTicks[targetInSlot]
			}
			nextTargetEmptyTicks = curEmpty + 1
		}
		sustainedLowLoad := targetInSlot >= 1 && !pinnedSlots[targetInSlot] && nextTargetEmptyTicks >= 2
		s.scaleOutDemandMu.Unlock()

		scaleOutCooldownElapsed := state.LastScaleOutAt == nil || now.Sub(*state.LastScaleOutAt) >= time.Duration(settings.ScaleOutCooldownSeconds)*time.Second
		scaleInCooldownElapsed := (state.LastScaleInAt == nil || now.Sub(*state.LastScaleInAt) >= time.Duration(settings.ScaleInCooldownSeconds)*time.Second) &&
			(state.LastScaleOutAt == nil || now.Sub(*state.LastScaleOutAt) >= time.Duration(settings.ScaleInCooldownSeconds)*time.Second)

		var pinnedRestoreSlots []int
		for slot := range pinnedSlots {
			if slot < 1 || slot >= maxSlots || slices.Contains(state.ManualDrainSlots, slot) {
				continue
			}
			if slices.Contains(state.DrainingSlots, slot) || (slot < state.DesiredSlots && slices.Contains(state.RetiredSlots, slot)) {
				pinnedRestoreSlots = append(pinnedRestoreSlots, slot)
			}
		}
		sort.Ints(pinnedRestoreSlots)
		pinnedNeedsNextSlot := highestPinnedSlot >= 1 && highestPinnedSlot < maxSlots && highestPinnedSlot >= state.DesiredSlots

		demandNeedsScaleOut := sustainedHighLoad ||
			((hasDueUnboundQueuedRun || recentPlacementDemand || recentSessionRefusal) && allOpenAbovePlacement)

		// 2. Scale-out: restore any pinned draining or retired slots first, then
		// cancel auto-drain if active below maxSlots, or increment desired_slots up
		// to maxSlots (or highestPinnedSlot).
		restorableDraining := false
		for _, d := range state.DrainingSlots {
			if d >= 1 && d < maxSlots && !slices.Contains(state.ManualDrainSlots, d) {
				restorableDraining = true
				break
			}
		}
		nextOpenSlot := -1
		for c := state.DesiredSlots; c < maxSlots; c++ {
			if !slices.Contains(state.ManualDrainSlots, c) {
				nextOpenSlot = c
				break
			}
		}
		canOpenNextSlot := nextOpenSlot >= 1
		clearScaleOutDemandSignals := false
		if len(pinnedRestoreSlots) > 0 {
			clearScaleOutDemandSignals = true
			for _, pinnedSlot := range pinnedRestoreSlots {
				state.DrainingSlots = removeIntFromSlice(state.DrainingSlots, pinnedSlot)
				state.RetiredSlots = removeIntFromSlice(state.RetiredSlots, pinnedSlot)
			}
			t := now.UTC()
			state.LastScaleOutAt = &t
		}
		if (pinnedNeedsNextSlot && canOpenNextSlot && scaleOutCooldownElapsed) ||
			(len(pinnedRestoreSlots) == 0 && demandNeedsScaleOut && (restorableDraining || (canOpenNextSlot && scaleOutCooldownElapsed))) {
			clearScaleOutDemandSignals = true
			if len(pinnedRestoreSlots) == 0 && !pinnedNeedsNextSlot && demandNeedsScaleOut && restorableDraining {
				slices.Sort(state.DrainingSlots)
				restored := -1
				for i := len(state.DrainingSlots) - 1; i >= 0; i-- {
					if state.DrainingSlots[i] >= 1 && state.DrainingSlots[i] < maxSlots && !slices.Contains(state.ManualDrainSlots, state.DrainingSlots[i]) {
						restored = state.DrainingSlots[i]
						state.DrainingSlots = append(state.DrainingSlots[:i], state.DrainingSlots[i+1:]...)
						break
					}
				}
				if restored >= 1 {
					state.RetiredSlots = removeIntFromSlice(state.RetiredSlots, restored)
					t := now.UTC()
					state.LastScaleOutAt = &t
				}
			} else if canOpenNextSlot {
				openedNonManual := false
				for state.DesiredSlots < maxSlots {
					newSlot := state.DesiredSlots
					if slices.Contains(state.ManualDrainSlots, newSlot) {
						state.DesiredSlots++
						state.DrainingSlots = removeIntFromSlice(state.DrainingSlots, newSlot)
						if hasEmptinessReader {
							if emptiness, checkErr := emptinessReader.CheckWorkerSlotEmptinessContext(ctx, newSlot); checkErr == nil && emptiness.WorkEmpty() {
								if !slices.Contains(state.RetiredSlots, newSlot) {
									state.RetiredSlots = append(state.RetiredSlots, newSlot)
								}
							}
						}
						continue
					}
					state.DesiredSlots++
					state.DrainingSlots = removeIntFromSlice(state.DrainingSlots, newSlot)
					state.RetiredSlots = removeIntFromSlice(state.RetiredSlots, newSlot)
					openedNonManual = true
					if (!pinnedNeedsNextSlot && newSlot >= nextOpenSlot) || (pinnedNeedsNextSlot && newSlot >= highestPinnedSlot) {
						break
					}
				}
				if openedNonManual {
					t := now.UTC()
					state.LastScaleOutAt = &t
				}
			}
		}

		clearEmptyTicksForSlot := 0
		if state.DesiredSlots > maxSlots && maxSlots >= 1 {
			// 3a. Admin lowered max_slots: initiate drain for every worker slot >= maxSlots.
			for targetSlot := maxSlots; targetSlot < state.DesiredSlots; targetSlot++ {
				if targetSlot >= 1 && !slices.Contains(state.DrainingSlots, targetSlot) && !slices.Contains(state.RetiredSlots, targetSlot) {
					state.DrainingSlots = append(state.DrainingSlots, targetSlot)
				}
			}
		} else if !demandNeedsScaleOut && sustainedLowLoad && scaleInCooldownElapsed && state.DesiredSlots > 1 && len(state.DrainingSlots) == 0 && state.RetiringInstanceID == "" && !slices.Contains(state.ManualDrainSlots, targetInSlot) && !pinnedSlots[targetInSlot] {
			// 3b. Sustained low load across all open slots: enter DrainingSlots first
			// so in-flight placements/grants observe drain before transitioning to RetiredSlots.
			state.DrainingSlots = append(state.DrainingSlots, targetInSlot)
			clearEmptyTicksForSlot = targetInSlot
		}

		highestScanned = true
		activeSlots, activeErr := s.activeWorkerSlotsContext(ctx)
		if activeErr != nil {
			return state, activeErr
		}
		// activeWorkerSlotsContext already ran the highest-active-slot scan;
		// its highest slot is the largest key.
		highestActiveSlot := 0
		for slot := range activeSlots {
			highestActiveSlot = max(highestActiveSlot, slot)
		}
		s.noteHighestActiveWorkerSlot(highestActiveSlot)
		commitDemandState := func() {
			s.scaleOutDemandMu.Lock()
			if clearScaleOutDemandSignals {
				s.scaleOutHighLoadTicks = 0
				s.scaleOutPlacementDemand = time.Time{}
				s.scaleOutSessionRefusalAt = time.Time{}
			} else {
				s.scaleOutHighLoadTicks = nextHighLoadTicks
			}
			if s.scaleOutEmptyTicks == nil {
				s.scaleOutEmptyTicks = make(map[int]int)
			}
			if clearEmptyTicksForSlot >= 1 {
				s.scaleOutEmptyTicks[clearEmptyTicksForSlot] = 0
			} else if targetInSlot >= 1 {
				s.scaleOutEmptyTicks[targetInSlot] = nextTargetEmptyTicks
			}
			s.scaleOutDemandMu.Unlock()
		}
		for slot := range activeSlots {
			if slot >= state.DesiredSlots &&
				!slices.Contains(state.DrainingSlots, slot) &&
				!slices.Contains(state.ManualDrainSlots, slot) &&
				!slices.Contains(state.RetiredSlots, slot) {
				state.DrainingSlots = append(state.DrainingSlots, slot)
			}
		}
		// 4. Standby pod retirement and Q2 readiness release gate.
		prevRetiringID := state.RetiringInstanceID
		prevHeldDesired := state.HeldDesiredReplicas
		hasActiveDrain := len(state.DrainingSlots) > 0
		if !hasActiveDrain {
			for _, ms := range state.ManualDrainSlots {
				if ms >= 1 && !slices.Contains(state.RetiredSlots, ms) {
					hasActiveDrain = true
					break
				}
			}
		}
		// Count live slot-lease holders whose registry row is briefly stale
		// (SO-48) as live replicas: a missed heartbeat must not read as a
		// removed pod and lower the replica signal.
		countedInstances, unregisteredHolders := countLiveSlotHolders(instances, liveBySlot, liveSlotLeaseOwners)
		requiredReplicas := computeRequiredControllerReplicasWithActiveSlots(state, standbys, countedInstances, activeSlots)
		liveCount := len(countedInstances)
		observedPods := liveCount
		var kubePods []KubePodRef
		var k8sEnabled bool
		var k8sErr error
		runningObservedPods := liveCount
		runningKubePods := 0
		activeKubePods := 0
		pendingKubePods := false
		rollingUpdateInProgress := false
		// List pods whenever a hold is in place too: the registry alone can
		// undercount pods (a missed heartbeat), and only the pod list may
		// lower a hold.
		if liveCount > requiredReplicas || hasActiveDrain || state.RetiringInstanceID != "" || prevHeldDesired > requiredReplicas {
			kubePods, k8sEnabled, k8sErr = s.listControllerKubePodsForQ2(ctx)
			if k8sEnabled && k8sErr == nil {
				replicaSets := make(map[string]struct{})
				for i := range kubePods {
					phase := strings.TrimSpace(kubePods[i].Phase)
					if strings.EqualFold(phase, "Failed") || strings.EqualFold(phase, "Succeeded") {
						continue
					}
					if kubePods[i].Terminating {
						continue
					}
					activeKubePods++
					if rs := firstNonEmpty(strings.TrimSpace(kubePods[i].OwnerReplicaSetUID), strings.TrimSpace(kubePods[i].OwnerReplicaSetName)); rs != "" {
						replicaSets[rs] = struct{}{}
					}
					if strings.EqualFold(phase, "Pending") {
						pendingKubePods = true
					} else {
						runningKubePods++
					}
				}
				if len(replicaSets) > 1 {
					rollingUpdateInProgress = true
				}
				if podListCoversInstances(countedInstances, kubePods) {
					// The pod list is authoritative for how many pods exist:
					// a restarted container's old ID (its lease outlives its
					// row) or a second row for one pod must not count twice.
					runningObservedPods = runningKubePods
					observedPods = activeKubePods
				} else {
					// The list misses a counted instance (a pod selector
					// mismatch, or a pod deleted while its row is still
					// live): never count fewer than the registry.
					if runningKubePods > runningObservedPods {
						runningObservedPods = runningKubePods
					}
					if activeKubePods > observedPods {
						observedPods = activeKubePods
					}
				}
			}
		}

		// retireFloor: never retire a standby the autoscaler cannot remove.
		// KEDA keeps at least minReplicaCount pods, which the chart derives
		// from the deployed standby count; a standby retired below it stays
		// not ready forever and refuses slot 0 (SO-74).
		retireFloor := max(requiredReplicas, s.deployedControllerReplicaFloor())
		retireKey := retireFloorKey{deployedFloor: s.deployedControllerReplicaFloor(), standbys: standbys}
		retireOutcome := retireOutcomeNone
		// Without a Kubernetes pod client no pod-deletion-cost annotation can
		// be set or verified, so the autoscaler could remove any pod: never
		// retire a standby (SO-46).
		noPodClient := !s.controllerKubePodsListable()
		if noPodClient {
			s.warnRetireWithoutPodClientOnce()
		}
		if state.RetiringInstanceID != "" {
			retiringInst, found := findControllerInstanceByID(instances, state.RetiringInstanceID)
			_, holdsLiveSlot := liveLeaseHolders[retiringInst.ID]
			if noPodClient && found {
				// Un-retire at once; this is not a removal failure and does
				// not count toward the retire back-off or stop.
				state.RetiringInstanceID = ""
			} else if !found || retiringInst.ExecutionSlot != nil || holdsLiveSlot || hasActiveDrain || observedPods <= retireFloor || rollingUpdateInProgress {
				if !found {
					retireOutcome = retireOutcomeRemoved
				}
				state.RetiringInstanceID = ""
			} else if s.retiringStandbyTimedOut(state.RetiringInstanceID, now) {
				// Removal never happened (an unknown floor, or the pod could
				// not be deleted): un-retire it so it serves again.
				retireOutcome = retireOutcomeUnretired
				state.RetiringInstanceID = ""
			}
		}

		if rollingUpdateInProgress {
			hold := max(requiredReplicas, observedPods)
			if state.HeldDesiredReplicas < hold {
				state.HeldDesiredReplicas = hold
			}
		} else if observedPods > requiredReplicas && !hasActiveDrain {
			// A counted holder without a registry row may be a crashed pod
			// whose lease (30 s TTL) outlives its row (20 s): the surplus is
			// uncertain, so pick no retire candidate that could later time
			// out and consume the retire back-off and stop budget.
			if state.RetiringInstanceID == "" && !noPodClient && k8sErr == nil && len(unregisteredHolders) == 0 && liveCount > retireFloor && runningObservedPods > retireFloor && retireOutcome != retireOutcomeUnretired && !s.retireSuppressed(now, retireKey) {
				if candidate := selectRetiringStandbyCandidate(instances, s.controllerID, liveLeaseHolders); candidate != "" {
					state.RetiringInstanceID = candidate
				}
			}
			if state.RetiringInstanceID != "" {
				if s.retiringPodReadyToTerminateQ2(state.RetiringInstanceID, instances, kubePods, k8sEnabled, k8sErr) {
					state.HeldDesiredReplicas = max(requiredReplicas, observedPods-1)
				} else if prevRetiringID != "" && state.RetiringInstanceID == prevRetiringID &&
					prevHeldDesired >= requiredReplicas && prevHeldDesired < observedPods &&
					k8sEnabled && k8sErr == nil && !pendingKubePods && activeKubePods <= prevHeldDesired {
					// Q2 already released this standby and Kubernetes deleted its pod
					// while the controller_instances heartbeat TTL is still expiring.
					// Never re-inflate HeldDesiredReplicas back to observedPods.
					state.HeldDesiredReplicas = max(requiredReplicas, activeKubePods)
				} else {
					hold := max(requiredReplicas+1, observedPods)
					if state.HeldDesiredReplicas < hold {
						state.HeldDesiredReplicas = hold
					}
				}
			} else {
				hold := max(requiredReplicas, observedPods)
				if state.HeldDesiredReplicas < hold {
					state.HeldDesiredReplicas = hold
				}
			}
		} else if hasActiveDrain {
			// Hold the Deployment at the pods actually running, recomputed
			// every tick. Pending replacements and leftover pod objects do
			// not count, and the hold never only rises: one evicted pod in a
			// long drain must not walk the Deployment up to its maximum
			// (SO-75).
			running := liveCount
			if k8sEnabled && k8sErr == nil {
				running = runningKubePods
			}
			state.HeldDesiredReplicas = max(requiredReplicas, running)
		} else {
			state.HeldDesiredReplicas = 0
		}
		// Only a successful pod list may lower a hold above the required
		// count: registry rows alone can miss a live pod, and a lowered
		// signal lets the ReplicaSet delete a pod by its own ranking, with
		// no deletion cost, possibly a busy slot holder (invariant 7).
		if podListOK := k8sEnabled && k8sErr == nil; !podListOK &&
			prevHeldDesired > requiredReplicas && state.HeldDesiredReplicas < prevHeldDesired {
			state.HeldDesiredReplicas = prevHeldDesired
		}
		// The metrics path counts registry rows only: while a live holder has
		// no row, hold at the lease-aware required count so the published
		// desired_replicas covers its pod (invariant 7).
		if len(unregisteredHolders) > 0 && state.HeldDesiredReplicas < requiredReplicas {
			state.HeldDesiredReplicas = requiredReplicas
		}
		s.noteScaleHoldFrozen(now, noPodClient, k8sErr, prevHeldDesired > requiredReplicas || state.HeldDesiredReplicas > requiredReplicas)

		newBytes, _ := json.Marshal(state)
		if string(origBytes) != string(newBytes) {
			held, casMatched, saved, saveErr := saveControllerScaleStateWithCAS(ctx, s.store, term.ownerID, term.generation, state.Revision, state)
			if saveErr != nil {
				return state, saveErr
			}
			if !held {
				return s.refreshScaleOutStateCache(ctx)
			}
			if !casMatched {
				continue
			}
			commitDemandState()
			s.commitRetireOutcome(saved.RetiringInstanceID, retireOutcome, retireKey, now)
			s.setCachedScaleOutState(saved)
			s.broadcastScaleStateToPeers(ctx, saved)
			if s.hasDueUnboundQueuedRun(now) || s.hasPendingControllerCapacityTest() {
				s.launchBackground(func() {
					s.runner.promotePendingTests()
				})
			}
			return saved, nil
		}
		commitDemandState()
		s.commitRetireOutcome(state.RetiringInstanceID, retireOutcome, retireKey, now)
		s.setCachedScaleOutState(state)
		if s.hasDueUnboundQueuedRun(now) || s.hasPendingControllerCapacityTest() {
			s.launchBackground(func() {
				s.runner.promotePendingTests()
			})
		}
		return state, nil
	}
	return s.refreshScaleOutStateCache(ctx)
}

// retiringStandbyRemovalTimeout bounds how long a standby stays retiring
// (not ready, refusing slot 0) waiting for the autoscaler to remove its pod.
const retiringStandbyRemovalTimeout = 5 * time.Minute

// deployedControllerReplicaFloor is the controller replica count the
// autoscaler keeps at least: the chart's KEDA minReplicaCount default,
// max(2, 1 + deployed standbys). 0 when the autoscaler is off.
func (s *Server) deployedControllerReplicaFloor() int {
	if s == nil || !s.scaleOutAutoscaling {
		return 0
	}
	return max(2, 1+max(0, s.scaleOutStandbys))
}

// retireMaxConsecutiveFailures is how many retirements in a row may time
// out (the standby un-retired because its pod was never removed) before this
// primary stops retiring surplus standbys: the autoscaler's real floor is then
// above the computed one, and further attempts would only cycle.
const retireMaxConsecutiveFailures = 3

type retireOutcome int

const (
	retireOutcomeNone retireOutcome = iota
	// retireOutcomeRemoved: the retiring standby's instance is gone.
	retireOutcomeRemoved
	// retireOutcomeUnretired: it timed out and was un-retired.
	retireOutcomeUnretired
)

// retiringStandbyTimedOut reports whether id has been retiring on this
// primary for longer than retiringStandbyRemovalTimeout. It changes nothing:
// the outcome is committed by commitRetireOutcome only once the scale state
// that un-retires id is saved, so a lost CAS neither restarts the timer nor
// counts a failure.
func (s *Server) retiringStandbyTimedOut(id string, now time.Time) bool {
	if s == nil || id == "" {
		return false
	}
	s.scaleOutDemandMu.Lock()
	defer s.scaleOutDemandMu.Unlock()
	return s.retiringStandbyID == id && !s.retiringStandbySince.IsZero() && now.Sub(s.retiringStandbySince) >= retiringStandbyRemovalTimeout
}

// retireStopCoolOff is how long a stopped retirement stays stopped when
// neither the computed floor nor the standby setting changes.
const retireStopCoolOff = time.Hour

// retireFloorKey is what the stop decision was made against: a change in the
// computed floor or the standby setting may make retirement work again.
type retireFloorKey struct {
	deployedFloor int
	standbys      int
}

// retireSuppressed reports whether new retirements are paused: during the
// back-off after an un-retire, or after retireMaxConsecutiveFailures until
// the floor or standby setting changes or retireStopCoolOff passes.
func (s *Server) retireSuppressed(now time.Time, key retireFloorKey) bool {
	if s == nil {
		return false
	}
	s.scaleOutDemandMu.Lock()
	defer s.scaleOutDemandMu.Unlock()
	if s.retireStopped && (key != s.retireStoppedKey || now.Sub(s.retireStoppedAt) >= retireStopCoolOff) {
		slog.Info("surplus-standby retirement resumed", "floor_changed", key != s.retireStoppedKey, "stopped_for", now.Sub(s.retireStoppedAt))
		s.retireStopped = false
		s.retireFailures = 0
	}
	return s.retireStopped || now.Before(s.retireBackoffUntil)
}

// commitRetireOutcome records the saved retiring standby (and when this
// primary first saw it retiring) together with the outcome of the tick that
// saved it.
func (s *Server) commitRetireOutcome(savedRetiringID string, outcome retireOutcome, key retireFloorKey, now time.Time) {
	if s == nil {
		return
	}
	s.scaleOutDemandMu.Lock()
	defer s.scaleOutDemandMu.Unlock()
	switch outcome {
	case retireOutcomeRemoved:
		s.retireFailures = 0
	case retireOutcomeUnretired:
		s.retireFailures++
		s.retireBackoffUntil = now.Add(2 * retiringStandbyRemovalTimeout)
		if s.retireFailures >= retireMaxConsecutiveFailures && !s.retireStopped {
			s.retireStopped = true
			s.retireStoppedAt = now
			s.retireStoppedKey = key
			slog.Warn("surplus-standby retirement stopped: retired standbys were repeatedly not removed; the autoscaler floor (KEDA minReplicaCount) is likely above the configured standbys",
				"consecutive_failures", s.retireFailures, "computed_floor", s.deployedControllerReplicaFloor())
		} else {
			slog.Warn("retiring standby was not removed within the bound; un-retired it",
				"timeout", retiringStandbyRemovalTimeout, "consecutive_failures", s.retireFailures)
		}
	}
	if savedRetiringID == "" {
		s.retiringStandbyID = ""
		s.retiringStandbySince = time.Time{}
		return
	}
	if s.retiringStandbyID != savedRetiringID {
		s.retiringStandbyID = savedRetiringID
		s.retiringStandbySince = now
	}
}

// controllerKubePodsListable reports whether this controller has a
// Kubernetes pod client it may use to list and annotate controller pods.
func (s *Server) controllerKubePodsListable() bool {
	return s != nil && (s.k8sRestart.Enabled || s.scaleOutAutoscaling) && s.kubeRestarter != nil && strings.TrimSpace(s.k8sRestart.Namespace) != ""
}

func (s *Server) listControllerKubePodsForQ2(ctx context.Context) ([]KubePodRef, bool, error) {
	if !s.controllerKubePodsListable() {
		return nil, false, nil
	}
	pods, err := s.kubeRestarter.ListPods(ctx, s.k8sRestart.Namespace, s.controllerPodSelector())
	return pods, true, err
}

func (s *Server) retiringPodReadyToTerminateQ2(retiringID string, instances []storage.ControllerInstanceRecord, pods []KubePodRef, k8sEnabled bool, k8sErr error) bool {
	retiringID = strings.TrimSpace(retiringID)
	if retiringID == "" {
		return true
	}
	retiringInst, found := findControllerInstanceByID(instances, retiringID)
	if !found {
		return true
	}
	if k8sEnabled {
		if k8sErr != nil {
			return false
		}
		retiringHost := hostOnlyFromAddr(retiringInst.InternalAddr)
		var matchedRetiringPod *KubePodRef
		for i := range pods {
			pod := pods[i]
			phase := strings.TrimSpace(pod.Phase)
			if strings.EqualFold(phase, "Failed") || strings.EqualFold(phase, "Succeeded") {
				continue
			}
			isMatch := pod.Name == retiringID ||
				(pod.Name != "" && strings.HasPrefix(retiringID, pod.Name+"/")) ||
				(retiringHost != "" && strings.TrimSpace(pod.IP) == retiringHost)
			if isMatch {
				podCopy := pod
				matchedRetiringPod = &podCopy
				continue
			}
			if !pod.Terminating && (strings.EqualFold(phase, "Pending") || !pod.Ready) {
				return false
			}
		}
		if matchedRetiringPod == nil {
			// Retiring instance still has a live controller heartbeat; fail closed until matched or expired.
			return false
		}
		if matchedRetiringPod.Terminating {
			return true
		}
		return !matchedRetiringPod.Ready &&
			strings.TrimSpace(matchedRetiringPod.Annotations[podDeletionCostAnnotationKey]) == podDeletionCostRetiringValue
	}
	if s != nil && s.scaleOutAutoscaling {
		// The autoscaler removes the pod the ReplicaSet ranks lowest; without
		// a Kubernetes pod client no pod-deletion-cost annotation was set or
		// verified, so releasing the hold could delete a busy slot holder.
		// Refuse scale-in; the retiring standby times out and is un-retired
		// (SO-46).
		return false
	}
	return strings.TrimSpace(retiringInst.State) == "retiring"
}

// scaleHoldFrozenReason values surfaced on the controllers scale-state view.
const (
	scaleHoldFrozenPodClientUnavailable = "pod_client_unavailable"
	scaleHoldFrozenPodListFailed        = "pod_list_failed"
	scaleHoldFrozenWarnInterval         = time.Minute
	scaleHoldFrozenViewTTL              = 3 * scaleOutAutoscalerInterval
)

// noteScaleHoldFrozen records, on the primary, when an autoscaler tick last
// observed the hold state and why a replica hold above the required count
// cannot be lowered (no pod client, or a failing pod list such as an RBAC
// denial). It logs the reason at most once a minute and clears it once the
// pod list works again or no hold is in place.
func (s *Server) noteScaleHoldFrozen(now time.Time, noPodClient bool, podListErr error, holdInPlace bool) {
	if s == nil {
		return
	}
	reason, detail := "", ""
	if holdInPlace {
		switch {
		case noPodClient:
			reason = scaleHoldFrozenPodClientUnavailable
		case podListErr != nil:
			reason, detail = scaleHoldFrozenPodListFailed, podListErr.Error()
		}
	}
	s.scaleHoldFrozenMu.Lock()
	defer s.scaleHoldFrozenMu.Unlock()
	s.scaleHoldFrozenReason, s.scaleHoldFrozenDetail, s.scaleHoldFrozenAt = reason, detail, now
	if reason == "" {
		return
	}
	if s.scaleHoldFrozenWarnedAt.IsZero() || now.Sub(s.scaleHoldFrozenWarnedAt) >= scaleHoldFrozenWarnInterval || now.Before(s.scaleHoldFrozenWarnedAt) {
		s.scaleHoldFrozenWarnedAt = now
		slog.Warn("controller replica hold cannot be lowered: the controller pod list is unavailable; the Deployment keeps every counted pod until it works",
			"reason", reason, "err", detail)
	}
}

// scaleHoldFrozen returns when an autoscaler tick last recorded the hold state
// (observedAt, zero before the first), whether that record is recent
// (current), and its frozen-hold reason while it is.
func (s *Server) scaleHoldFrozen(now time.Time) (reason, detail string, observedAt time.Time, current bool) {
	if s == nil {
		return "", "", time.Time{}, false
	}
	s.scaleHoldFrozenMu.Lock()
	defer s.scaleHoldFrozenMu.Unlock()
	observedAt = s.scaleHoldFrozenAt
	if observedAt.IsZero() || now.Sub(observedAt) > scaleHoldFrozenViewTTL {
		return "", "", observedAt, false
	}
	return s.scaleHoldFrozenReason, s.scaleHoldFrozenDetail, observedAt, true
}

// warnRetireWithoutPodClientOnce logs once per process that surplus standbys
// are kept because no Kubernetes pod client is available.
func (s *Server) warnRetireWithoutPodClientOnce() {
	if s == nil || !s.retireNoPodClientWarned.CompareAndSwap(false, true) {
		return
	}
	slog.Warn("controller autoscaling keeps surplus standbys: no Kubernetes pod client (in-cluster config, APEXLOAD_K8S_NAMESPACE and pod RBAC) is available to set and verify pod-deletion-cost (SO-46)")
}

// countLiveSlotHolders returns the registry instances plus one record per live
// slot-lease holder that has no registry row (a missed heartbeat), and those
// unregistered holders. A holder is one pod however many slot leases it
// holds: it is counted once, at its lowest slot.
func countLiveSlotHolders(instances []storage.ControllerInstanceRecord, liveBySlot map[int]storage.ControllerInstanceRecord, liveSlotLeaseOwners map[int]string) ([]storage.ControllerInstanceRecord, []storage.ControllerInstanceRecord) {
	slots := make([]int, 0, len(liveSlotLeaseOwners))
	for slot := range liveSlotLeaseOwners {
		slots = append(slots, slot)
	}
	sort.Ints(slots)
	seen := make(map[string]bool)
	var unregistered []storage.ControllerInstanceRecord
	for _, slot := range slots {
		inst, ok := liveBySlot[slot]
		id := strings.TrimSpace(inst.ID)
		if !ok || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if _, registered := findControllerInstanceByID(instances, inst.ID); !registered {
			unregistered = append(unregistered, inst)
		}
	}
	if len(unregistered) == 0 {
		return instances, nil
	}
	return append(slices.Clone(instances), unregistered...), unregistered
}

// podListCoversInstances reports whether every counted controller instance
// matches an active (not Failed, Succeeded or terminating) pod in the list, by
// pod name (the instance ID is the pod name, optionally followed by "/") or by
// pod IP.
func podListCoversInstances(instances []storage.ControllerInstanceRecord, pods []KubePodRef) bool {
	for _, inst := range instances {
		host := hostOnlyFromAddr(inst.InternalAddr)
		matched := false
		for i := range pods {
			pod := pods[i]
			phase := strings.TrimSpace(pod.Phase)
			if pod.Terminating || strings.EqualFold(phase, "Failed") || strings.EqualFold(phase, "Succeeded") {
				continue
			}
			byName := pod.Name != "" && (inst.ID == pod.Name || strings.HasPrefix(inst.ID, pod.Name+"/"))
			byIP := host != "" && strings.TrimSpace(pod.IP) == host
			if byName || byIP {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func findControllerInstanceByID(instances []storage.ControllerInstanceRecord, id string) (storage.ControllerInstanceRecord, bool) {
	for _, inst := range instances {
		if inst.ID == id {
			return inst, true
		}
	}
	return storage.ControllerInstanceRecord{}, false
}

func selectRetiringStandbyCandidate(instances []storage.ControllerInstanceRecord, primaryID string, liveLeaseHolders map[string]int) string {
	var candidates []storage.ControllerInstanceRecord
	for _, inst := range instances {
		if inst.ID == "" || inst.ID == primaryID || inst.ExecutionSlot != nil {
			continue
		}
		if _, holdsSlot := liveLeaseHolders[inst.ID]; holdsSlot {
			continue
		}
		candidates = append(candidates, inst)
	}
	if len(candidates) == 0 {
		return ""
	}
	slices.SortFunc(candidates, func(a, b storage.ControllerInstanceRecord) int {
		// Prefer retiring already-retiring instances or newest started / lexicographically last ID.
		if a.State != b.State {
			if a.State == "retiring" {
				return -1
			}
			if b.State == "retiring" {
				return 1
			}
		}
		if !a.StartedAt.Equal(b.StartedAt) {
			if a.StartedAt.After(b.StartedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(b.ID, a.ID)
	})
	return candidates[0].ID
}

func removeIntFromSlice(values []int, target int) []int {
	if len(values) == 0 {
		return values
	}
	out := values[:0]
	for _, v := range values {
		if v != target {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) highestPinnedPendingWorkerSlot(maxSlots int, manualDrain []int) int {
	_, highest, _ := s.pinnedPendingWorkerSlots(maxSlots, manualDrain)
	return highest
}

func (s *Server) pinnedPendingWorkerSlots(maxSlots int, manualDrain []int) (map[int]bool, int, error) {
	if s == nil || s.runner == nil || maxSlots <= 1 {
		return nil, 0, nil
	}
	s.runner.mu.RLock()
	var ids []string
	intended := make(map[string]int)
	for _, test := range s.runner.tests {
		if test == nil {
			continue
		}
		status := strings.ToUpper(strings.TrimSpace(test.Status))
		if status != "PENDING" && status != "RESERVED" && status != "SCHEDULED" {
			continue
		}
		ps := managedTestEffectivePlacementState(test)
		if ps != "" && ps != "unbound" && ps != "bound_idle" {
			continue
		}
		ids = append(ids, test.ID)
		if test.intendedSlot >= 1 {
			intended[test.ID] = test.intendedSlot
		}
	}
	s.runner.mu.RUnlock()

	pinnedSlots := make(map[int]bool)
	highest := 0
	for _, id := range ids {
		slot := 0
		pinned, err := s.runner.resolveTestSlotConstraint(id)
		if err != nil {
			if !errors.Is(err, errSlotPlacementConflict) {
				return nil, 0, err
			}
			if hint := intended[id]; hint >= 1 {
				slot = hint
			}
		} else if pinned != nil {
			slot = *pinned
		} else if hint := intended[id]; hint >= 1 {
			slot = hint
		}
		if slot >= 1 && slot < maxSlots && !slices.Contains(manualDrain, slot) {
			pinnedSlots[slot] = true
			if slot > highest {
				highest = slot
			}
		}
	}
	return pinnedSlots, highest, nil
}

func (s *Server) hasDueUnboundQueuedRun(now time.Time) bool {
	if s == nil || s.runner == nil {
		return false
	}
	var candidateIDs []string
	s.runner.mu.RLock()
	for _, test := range s.runner.tests {
		if test == nil || test.executionSlot != 0 {
			continue
		}
		ps := strings.TrimSpace(test.placementState)
		if ps != "" && ps != "unbound" {
			continue
		}
		status := strings.ToUpper(strings.TrimSpace(test.Status))
		switch status {
		case "PENDING":
			if !strings.Contains(strings.ToLower(strings.TrimSpace(test.PendingReason)), "controller capacity") {
				continue
			}
		case "SCHEDULED":
			if test.ScheduledStartAt == nil || test.ScheduledStartAt.IsZero() || test.ScheduledStartAt.After(now) {
				continue
			}
		case "RESERVED":
			if test.ScheduledStartAt != nil && !test.ScheduledStartAt.IsZero() && test.ScheduledStartAt.After(now) {
				continue
			}
		default:
			continue
		}
		candidateIDs = append(candidateIDs, test.ID)
	}
	s.runner.mu.RUnlock()
	for _, id := range candidateIDs {
		pinned, err := s.runner.resolveTestSlotConstraint(id)
		if err == nil && pinned == nil {
			return true
		}
	}
	return false
}

func (s *Server) hasPendingControllerCapacityTest() bool {
	if s == nil || s.runner == nil {
		return false
	}
	var candidateIDs []string
	s.runner.mu.RLock()
	for _, test := range s.runner.tests {
		if test == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(test.Status), "PENDING") &&
			strings.Contains(strings.ToLower(strings.TrimSpace(test.PendingReason)), "controller capacity") {
			candidateIDs = append(candidateIDs, test.ID)
		}
	}
	s.runner.mu.RUnlock()
	maxSlots := s.runner.effectiveScaleOutMaxSlots()
	for _, id := range candidateIDs {
		pinned, err := s.runner.resolveTestSlotConstraint(id)
		if err == nil && canLeavePrimarySlotZero(pinned, maxSlots) {
			return true
		}
	}
	return false
}

// openSlotLoadSignals reports whether every open slot's live controller is at
// or above the scale-out threshold, at or above the placement threshold (or
// saturated), and below the scale-in threshold. A slot with no live
// controller clears all three.
//
// unknownLoadSlots are live slot holders whose registry row is briefly stale
// (or a brand-new holder before its first heartbeat): such a holder must not
// clear the sustained-load trigger of the other open slots, nor read as idle
// and start a scale-in (SO-48). It may have room for placements, so it clears
// the placement trigger.
//
// A recovering worker (controllerStateRecovering) refuses every grant, so its
// load score says nothing about capacity: it neither holds off scale-out nor
// counts toward scale-in (R7).
//
// The scale-out trigger needs at least one open slot whose load is known.
func openSlotLoadSignals(openSlots []int, liveBySlot map[int]storage.ControllerInstanceRecord, unknownLoadSlots map[int]bool, settings ControllerScalingSettings) (aboveScaleOut, abovePlacement, belowScaleIn bool) {
	aboveScaleOut, abovePlacement, belowScaleIn = len(openSlots) > 0, len(openSlots) > 0, len(openSlots) > 0
	lowThreshold := settings.PlacementThreshold - settings.ReleaseHysteresis
	knownOpenSlots := 0
	for _, slot := range openSlots {
		inst, present := liveBySlot[slot]
		if !present {
			return false, false, false
		}
		if unknownLoadSlots[slot] {
			abovePlacement = false
			belowScaleIn = false
			continue
		}
		state := strings.TrimSpace(inst.State)
		if state == controllerStateRecovering {
			continue
		}
		knownOpenSlots++
		score := float64(inst.LoadScoreMilli) / 1000.0
		if score < settings.ScaleOutThreshold {
			aboveScaleOut = false
		}
		if score < settings.PlacementThreshold && state != "saturated" {
			abovePlacement = false
		}
		if score >= lowThreshold {
			belowScaleIn = false
		}
	}
	if knownOpenSlots == 0 {
		aboveScaleOut = false
	}
	return aboveScaleOut, abovePlacement, belowScaleIn
}

func (s *Server) controllerLifecycleStateForMetrics() string {
	if s == nil {
		return "standby"
	}
	snap := s.sampleControllerLoadForMetrics()
	var slot *int
	if !s.haExecution || (s.leadership != nil && s.leadership.IsLeader()) {
		held := 0
		if s.runner != nil {
			held = s.runner.runnerExecutionSlot()
		}
		if held >= 0 {
			slot = &held
		}
	}
	if slot == nil && s.isRetiringController() {
		return "retiring"
	}
	if slot != nil && *slot >= 1 && s.isSlotDrainingOrRetired(*slot) {
		return "draining"
	}
	if slot != nil && *slot >= 1 && s.leadership != nil && !s.leadership.IsAdmitted() {
		// As published to the controller registry (registerControllerInstanceOnce).
		return controllerStateRecovering
	}
	return snap.State
}

func (s *Server) writeControllerScaleOutMetrics(body *strings.Builder) {
	if s == nil || !s.scaleOutEnabled || body == nil {
		return
	}
	fleet, ok := baseAutoscalingFleetID()
	if !ok {
		return
	}
	state := s.controllerLifecycleStateForMetrics()
	memberValue := 1
	if state == "retiring" {
		memberValue = 0
	}
	body.WriteString("# HELP apexload_controller_fleet_member Whether this live controller replica is available for controller fleet sizing.\n")
	body.WriteString("# TYPE apexload_controller_fleet_member gauge\n")
	fmt.Fprintf(body, "apexload_controller_fleet_member{fleet=%q,controller_id=%q,state=%q} %d\n", fleet, s.controllerID, state, memberValue)

	if s.runner == nil || !s.runner.isPrimaryExecutionLeader() || s.runner.runnerExecutionSlot() != 0 {
		return
	}
	now := time.Now()
	until := now.Add(30 * time.Second)
	var generation uint64
	if leader := s.runner.leadership; leader != nil {
		claimGeneration, _, deadline, valid := leader.executionGeneratorClaim()
		if !valid || claimGeneration == 0 || !leader.IsAdmitted() {
			return
		}
		generation = claimGeneration
		if deadline.Before(until) {
			until = deadline
		}
		if !until.After(now) {
			return
		}
	}
	emit := func(desiredReplicas, desiredSlots int, validUntil time.Time) {
		body.WriteString("# HELP apexload_controller_autoscaling Controller fleet autoscaling signal emitted by the admitted primary controller.\n")
		body.WriteString("# TYPE apexload_controller_autoscaling gauge\n")
		fmt.Fprintf(body, "apexload_controller_autoscaling{fleet=%q,signal=%q} %d\n", fleet, "desired_replicas", desiredReplicas)
		fmt.Fprintf(body, "apexload_controller_autoscaling{fleet=%q,signal=%q} %d\n", fleet, "desired_slots", desiredSlots)
		body.WriteString("# HELP apexload_controller_autoscaling_valid_until Expiry of the primary controller autoscaling observation in Unix seconds.\n")
		body.WriteString("# TYPE apexload_controller_autoscaling_valid_until gauge\n")
		fmt.Fprintf(body, "apexload_controller_autoscaling_valid_until{fleet=%q} %.3f\n", fleet, float64(validUntil.UnixMilli())/1000)
	}
	// A transient store read failure must never publish an understated
	// replica count (it would omit draining/retired worker pods or orphaned
	// active slots) nor drop the signal on the first one-second miss. Serve
	// the last complete observation of this lease term for a bounded window,
	// expiring at its own staleness bound; past it the series disappears and
	// the ScaledObject query (ignoreNullValues=false) errors, which makes the
	// HPA hold the current replica count rather than scale down (SO-12).
	serveLastKnown := func(reason string, err error) {
		last, ok := s.lastKnownControllerAutoscalingSignal(generation, now)
		if !ok {
			if last := s.autoscalingSignalWithheldLogAt.Load(); last == 0 || now.Sub(time.Unix(0, last)) >= controllerAutoscalingSignalMaxStaleness {
				if s.autoscalingSignalWithheldLogAt.CompareAndSwap(last, now.UnixNano()) {
					slog.Warn("controller autoscaling signal withheld: store read failed and no recent observation", "reason", reason, "err", err)
				}
			}
			return
		}
		emit(last.desiredReplicas, last.desiredSlots, minTime(until, last.observedAt.Add(controllerAutoscalingSignalMaxStaleness)))
	}
	scaleState, loaded := s.cachedScaleOutState()
	if !loaded {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		var refreshErr error
		scaleState, refreshErr = s.refreshScaleOutStateCache(ctx)
		cancel()
		if refreshErr != nil {
			serveLastKnown("scale_state", refreshErr)
			return
		}
	}
	var live []storage.ControllerInstanceRecord
	if instReader, ok := s.store.(controllerInstanceReader); ok {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		var listErr error
		live, listErr = instReader.ListLiveControllerInstancesContext(ctx)
		cancel()
		if listErr != nil {
			serveLastKnown("controller_instances", listErr)
			return
		}
	}
	effectiveState := scaleState
	if !s.scaleOutAutoscaling {
		effectiveState.DesiredSlots = max(1, s.effectiveMaxSlots())
	} else if effectiveState.DesiredSlots < 1 {
		effectiveState.DesiredSlots = 1
	}
	desiredSlots := effectiveState.DesiredSlots
	activeCtx, activeCancel := context.WithTimeout(context.Background(), time.Second)
	activeSlots, activeErr := s.activeWorkerSlotsContext(activeCtx)
	activeCancel()
	if activeErr != nil {
		serveLastKnown("active_worker_slots", activeErr)
		return
	}
	requiredReplicas := computeRequiredControllerReplicasWithActiveSlots(effectiveState, s.effectiveStandbys(), live, activeSlots)
	desiredReplicas := max(requiredReplicas, scaleState.HeldDesiredReplicas)
	s.rememberControllerAutoscalingSignal(controllerAutoscalingSignal{
		generation:      generation,
		desiredReplicas: desiredReplicas,
		desiredSlots:    desiredSlots,
		observedAt:      now,
	})
	emit(desiredReplicas, desiredSlots, until)
}

// controllerAutoscalingSignalMaxStaleness bounds how long the primary serves
// its last complete autoscaling observation while store reads fail: four
// KEDA polling intervals at the chart default (15 s).
const controllerAutoscalingSignalMaxStaleness = time.Minute

type controllerAutoscalingSignal struct {
	generation      uint64
	desiredReplicas int
	desiredSlots    int
	observedAt      time.Time
}

func (s *Server) rememberControllerAutoscalingSignal(signal controllerAutoscalingSignal) {
	s.lastControllerAutoscalingSignalMu.Lock()
	s.lastControllerAutoscalingSignal = signal
	s.lastControllerAutoscalingSignalMu.Unlock()
}

// lastKnownControllerAutoscalingSignal returns the last complete observation
// when it was taken under the same primary lease generation and is younger
// than controllerAutoscalingSignalMaxStaleness.
func (s *Server) lastKnownControllerAutoscalingSignal(generation uint64, now time.Time) (controllerAutoscalingSignal, bool) {
	s.lastControllerAutoscalingSignalMu.Lock()
	last := s.lastControllerAutoscalingSignal
	s.lastControllerAutoscalingSignalMu.Unlock()
	if last.observedAt.IsZero() || last.desiredReplicas < 1 || last.generation != generation {
		return controllerAutoscalingSignal{}, false
	}
	if age := now.Sub(last.observedAt); age < 0 || age >= controllerAutoscalingSignalMaxStaleness {
		return controllerAutoscalingSignal{}, false
	}
	return last, true
}

func (s *Server) handleDrainControllerSlot(w http.ResponseWriter, r *http.Request) {
	s.handleManualSlotDrainTransition(w, r, true)
}

func (s *Server) handleResumeControllerSlot(w http.ResponseWriter, r *http.Request) {
	s.handleManualSlotDrainTransition(w, r, false)
}

func (s *Server) handleManualSlotDrainTransition(w http.ResponseWriter, r *http.Request, draining bool) {
	action := "controller.slot.resume"
	if draining {
		action = "controller.slot.drain"
	}
	if s == nil || !s.scaleOutEnabled {
		writeError(w, http.StatusConflict, "controller scale-out mode is disabled")
		return
	}
	if !requireScaleOutPrimaryLeader(s, w) {
		return
	}
	slotText := strings.TrimSpace(r.PathValue("slot"))
	slot, err := strconv.Atoi(slotText)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid controller slot")
		return
	}
	maxSlots := s.effectiveMaxSlots()
	if slot == 0 {
		writeError(w, http.StatusBadRequest, "primary execution slot 0 cannot be drained")
		return
	}
	if slot < 1 || slot >= 64 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("controller slot %d must be between 1 and %d", slot, max(1, maxSlots-1)))
		return
	}
	reader, okR := s.store.(controllerScaleStateReader)
	_, okW := s.store.(controllerScaleStateWriter)
	if !okR || !okW {
		writeError(w, http.StatusServiceUnavailable, "controller scale state store is unavailable")
		return
	}
	term, termOK := captureScaleOutPrimaryTermForHandler(s, w)
	if !termOK {
		return
	}
	var saved storage.ControllerScaleState
	for casAttempt := 0; casAttempt < maxScaleStateCASRetries; casAttempt++ {
		state, err := reader.GetControllerScaleStateContext(r.Context())
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "failed to load controller scale state")
			return
		}
		var (
			emptiness    storage.WorkerSlotEmptiness
			hasEmptiness bool
		)
		if draining {
			if emptinessReader, okE := s.store.(workerSlotEmptinessReader); okE {
				if emp, empErr := emptinessReader.CheckWorkerSlotEmptinessContext(r.Context(), slot); empErr == nil {
					emptiness = emp
					hasEmptiness = true
				}
			}
		}
		if slot >= maxSlots {
			if !draining {
				if !slices.Contains(state.ManualDrainSlots, slot) && !slices.Contains(state.DrainingSlots, slot) {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("controller slot %d must be between 1 and %d", slot, max(1, maxSlots-1)))
					return
				}
			} else {
				allowedOutOfRange := slot < max(s.scaleOutMaxSlots, state.DesiredSlots) ||
					slices.Contains(state.ManualDrainSlots, slot) ||
					slices.Contains(state.DrainingSlots, slot) ||
					slices.Contains(state.RetiredSlots, slot) ||
					(hasEmptiness && (!emptiness.WorkEmpty() || emptiness.LiveLease))
				if !allowedOutOfRange {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("controller slot %d must be between 1 and %d", slot, max(1, maxSlots-1)))
					return
				}
			}
		}
		if draining {
			if slot >= maxSlots && hasEmptiness && emptiness.WorkEmpty() && !emptiness.LiveLease {
				state.ManualDrainSlots = removeIntFromSlice(state.ManualDrainSlots, slot)
				state.DrainingSlots = removeIntFromSlice(state.DrainingSlots, slot)
				state.RetiredSlots = removeIntFromSlice(state.RetiredSlots, slot)
				hasAboveMax := false
				for _, sl := range state.DrainingSlots {
					if sl >= maxSlots {
						hasAboveMax = true
						break
					}
				}
				if !hasAboveMax {
					for _, sl := range state.RetiredSlots {
						if sl >= maxSlots {
							hasAboveMax = true
							break
						}
					}
				}
				if !hasAboveMax && state.DesiredSlots > maxSlots {
					state.DesiredSlots = maxSlots
				}
			} else {
				if !slices.Contains(state.ManualDrainSlots, slot) {
					state.ManualDrainSlots = append(state.ManualDrainSlots, slot)
				}
				if hasEmptiness && emptiness.WorkEmpty() && !slices.Contains(state.RetiredSlots, slot) {
					state.RetiredSlots = append(state.RetiredSlots, slot)
				}
			}
		} else {
			state.ManualDrainSlots = removeIntFromSlice(state.ManualDrainSlots, slot)
			if slot < maxSlots {
				state.DrainingSlots = removeIntFromSlice(state.DrainingSlots, slot)
				if slot < state.DesiredSlots || !s.scaleOutAutoscaling {
					state.RetiredSlots = removeIntFromSlice(state.RetiredSlots, slot)
				}
			}
		}
		held, casMatched, nextSaved, saveErr := saveControllerScaleStateWithCAS(r.Context(), s.store, term.ownerID, term.generation, state.Revision, state)
		if saveErr != nil {
			writeError(w, http.StatusServiceUnavailable, "failed to update controller scale state")
			return
		}
		if !held {
			writeScaleOutFencedMutationNotHeld(w)
			return
		}
		if !casMatched {
			if casAttempt+1 == maxScaleStateCASRetries {
				writeError(w, http.StatusConflict, "controller scale state changed concurrently; retry slot transition")
				return
			}
			continue
		}
		saved = nextSaved
		break
	}
	s.setCachedScaleOutState(saved)
	s.broadcastScaleStateToPeers(r.Context(), saved)
	s.recordAuditEvent(r, action, "success", "controller_slot", strconv.Itoa(slot), "", map[string]any{
		"slot":               slot,
		"draining":           draining,
		"manual_drain_slots": saved.ManualDrainSlots,
	})
	var live []storage.ControllerInstanceRecord
	if instReader, ok := s.store.(controllerInstanceReader); ok {
		live, _ = instReader.ListLiveControllerInstancesContext(r.Context())
	}
	writeJSON(w, http.StatusOK, s.currentControllerScaleStateView(r.Context(), live))
}

func (s *Server) decorateManagedTestsScaleOut(ctx context.Context, tests ...*ManagedTest) {
	if s == nil || !s.scaleOutEnabled || len(tests) == 0 {
		return
	}
	owners := make(map[int]string)
	if s.controllerID != "" && s.runner != nil && (!s.haExecution || s.runner.isExecutionLeader()) {
		owners[s.runner.runnerExecutionSlot()] = s.controllerID
	}
	if instReader, ok := s.store.(controllerInstanceReader); ok {
		if live, err := instReader.ListLiveControllerInstancesContext(ctx); err == nil {
			for _, inst := range live {
				if inst.ExecutionSlot != nil && *inst.ExecutionSlot >= 0 {
					owners[*inst.ExecutionSlot] = inst.ID
				}
			}
		}
	}
	for _, test := range tests {
		if test == nil {
			continue
		}
		slot := test.executionSlot
		ps := strings.TrimSpace(test.placementState)
		if slot == 0 && (ps == "" || ps == "unbound") && runcontract.PreExecutionRunStatuses.Contains(test.Status) {
			continue
		}
		test.ExecutionSlot = &slot
		if owner := owners[slot]; owner != "" {
			test.OwnerControllerID = owner
		}
	}
}
