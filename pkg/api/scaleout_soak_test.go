package api

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	defaultScaleOutSoakRuns     = 64
	defaultScaleOutSoakMaxSlots = 8
	defaultScaleOutSoakSessions = 100
	defaultScaleOutSoakCycles   = 1
)

type scaleOutSoakConfig struct {
	Runs     int
	MaxSlots int
	Sessions int
	Cycles   int
}

func parseScaleOutSoakConfig(getenv func(string) string) (scaleOutSoakConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	parseBounded := func(key string, fallback, minVal, maxVal int) (int, error) {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return fallback, nil
		}
		v, err := strconv.Atoi(raw)
		if err != nil || v < minVal || v > maxVal {
			return 0, fmt.Errorf("%s must be an integer between %d and %d (got %q)", key, minVal, maxVal, raw)
		}
		return v, nil
	}
	runs, err := parseBounded("APEXLOAD_SCALEOUT_SOAK_RUNS", defaultScaleOutSoakRuns, 50, 100)
	if err != nil {
		return scaleOutSoakConfig{}, err
	}
	maxSlots, err := parseBounded("APEXLOAD_SCALEOUT_SOAK_SLOTS", defaultScaleOutSoakMaxSlots, 4, 8)
	if err != nil {
		return scaleOutSoakConfig{}, err
	}
	sessions, err := parseBounded("APEXLOAD_SCALEOUT_SOAK_SESSIONS", defaultScaleOutSoakSessions, 10, 200)
	if err != nil {
		return scaleOutSoakConfig{}, err
	}
	cycles, err := parseBounded("APEXLOAD_SCALEOUT_SOAK_CYCLES", defaultScaleOutSoakCycles, 1, 5)
	if err != nil {
		return scaleOutSoakConfig{}, err
	}
	return scaleOutSoakConfig{
		Runs:     runs,
		MaxSlots: maxSlots,
		Sessions: sessions,
		Cycles:   cycles,
	}, nil
}

type generatorLineageClaim struct {
	Slot       int
	OwnerID    string
	Generation uint64
}

// generatorLineageTracker asserts Section 4.9 Invariant 3 ("A load generator
// accepts work from one slot's lineage only") with strictly monotonic terms
// across failovers and scale-out/scale-in waves.
type generatorLineageTracker struct {
	mu     sync.Mutex
	claims map[string]generatorLineageClaim
}

func newGeneratorLineageTracker() *generatorLineageTracker {
	return &generatorLineageTracker{
		claims: make(map[string]generatorLineageClaim),
	}
}

func (g *generatorLineageTracker) RecordClaim(target string, slot int, ownerID string, generation uint64) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("empty generator target for slot %d", slot)
	}
	if slot < 0 || strings.TrimSpace(ownerID) == "" || generation == 0 {
		return fmt.Errorf("invalid claim inputs for %s: slot=%d owner=%q gen=%d", target, slot, ownerID, generation)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if prev, ok := g.claims[target]; ok {
		if prev.Slot != slot {
			return fmt.Errorf("dual-slot claim on %s: slot %d (%s/%d) after slot %d (%s/%d)",
				target, slot, ownerID, generation, prev.Slot, prev.OwnerID, prev.Generation)
		}
		if generation < prev.Generation {
			return fmt.Errorf("generation regression on %s (slot %d): %d < %d", target, slot, generation, prev.Generation)
		}
		if generation == prev.Generation && prev.OwnerID != ownerID {
			return fmt.Errorf("split-brain owner on %s (slot %d gen %d): %q vs %q", target, slot, generation, ownerID, prev.OwnerID)
		}
	}
	g.claims[target] = generatorLineageClaim{
		Slot:       slot,
		OwnerID:    ownerID,
		Generation: generation,
	}
	return nil
}

func (g *generatorLineageTracker) Snapshot() map[string]generatorLineageClaim {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]generatorLineageClaim, len(g.claims))
	for k, v := range g.claims {
		out[k] = v
	}
	return out
}

type scaleOutSoakRunControl struct {
	testID  string
	slot    int
	release chan struct{}
}

type scaleOutSoakBackend struct {
	lineage *generatorLineageTracker

	mu      sync.Mutex
	active  map[string]*scaleOutSoakRunControl
	errList []error
	entered chan scaleOutSoakRunControl
}

func newScaleOutSoakBackend(capacity int, lineage *generatorLineageTracker) *scaleOutSoakBackend {
	if capacity < 16 {
		capacity = 16
	}
	return &scaleOutSoakBackend{
		lineage: lineage,
		active:  make(map[string]*scaleOutSoakRunControl),
		entered: make(chan scaleOutSoakRunControl, capacity),
	}
}

func (b *scaleOutSoakBackend) recordError(err error) {
	if err == nil {
		return
	}
	b.mu.Lock()
	b.errList = append(b.errList, err)
	b.mu.Unlock()
}

func (b *scaleOutSoakBackend) Errors() []error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]error(nil), b.errList...)
}

func (b *scaleOutSoakBackend) ReleaseTest(testID string) bool {
	b.mu.Lock()
	ctrl, ok := b.active[testID]
	if ok {
		delete(b.active, testID)
	}
	b.mu.Unlock()
	if ok {
		close(ctrl.release)
	}
	return ok
}

func (b *scaleOutSoakBackend) ReleaseAll() int {
	b.mu.Lock()
	items := make([]*scaleOutSoakRunControl, 0, len(b.active))
	for id, ctrl := range b.active {
		items = append(items, ctrl)
		delete(b.active, id)
	}
	b.mu.Unlock()
	for _, ctrl := range items {
		close(ctrl.release)
	}
	return len(items)
}

func (b *scaleOutSoakBackend) Run(tr *TestRunner, test *ManagedTest) {
	if b == nil || tr == nil || test == nil {
		return
	}
	slot := tr.runnerExecutionSlot()
	term, termErr := tr.captureExecutionLeaseTerm()
	if termErr != nil {
		b.recordError(fmt.Errorf("run %s slot %d entered without execution lease term: %w", test.ID, slot, termErr))
		return
	}
	targetName := fmt.Sprintf("halab-slot-%d-gen-1:9090", slot)
	if b.lineage != nil {
		if err := b.lineage.RecordClaim(targetName, slot, term.ownerID, term.generation); err != nil {
			b.recordError(err)
			return
		}
	}

	started := time.Now().UTC().Truncate(time.Microsecond)
	tr.mu.Lock()
	if tr.tests[test.ID] == test && test.Status == "INITIALIZING" {
		test.Status = "RUNNING"
		test.StartedAt = &started
	}
	fence := test.executionFence
	ctx := test.executionCtx
	tr.mu.Unlock()
	if updater, ok := tr.testStore.(interface {
		UpdateTestStatusIfActiveAndLeaseHeld(string, string, *time.Time, string, string, string) (storage.TestStatusTransitionResult, error)
	}); ok && fence != "" {
		if _, err := updater.UpdateTestStatusIfActiveAndLeaseHeld(test.ID, "RUNNING", nil, "", tr.executionLeaseName(), fence); err != nil {
			b.recordError(fmt.Errorf("run %s slot %d transition RUNNING failed: %w", test.ID, slot, err))
			return
		}
	}

	ctrl := &scaleOutSoakRunControl{
		testID:  test.ID,
		slot:    slot,
		release: make(chan struct{}),
	}
	b.mu.Lock()
	b.active[test.ID] = ctrl
	b.mu.Unlock()
	select {
	case b.entered <- *ctrl:
	default:
	}

	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctrl.release:
		_ = tr.completeTestRun(test, "COMPLETE", time.Now().UTC(), "", nil)
	case <-ctx.Done():
		b.mu.Lock()
		delete(b.active, test.ID)
		b.mu.Unlock()
		tr.mu.RLock()
		stopping := test.Status == "STOPPING"
		failPolicy := ""
		if test.Assignment != nil {
			failPolicy = test.Assignment.FailoverPolicy
		}
		tr.mu.RUnlock()
		if !stopping && failPolicy == "continue" {
			// Voluntary lease step-down detaches continue-policy runs without
			// failing them so the successor slot holder keeps them RUNNING.
			return
		}
		finalStatus := "FAILED"
		if stopping {
			finalStatus = "COMPLETE"
		}
		_ = tr.completeTestRun(test, finalStatus, time.Now().UTC(), "execution lease released during soak", nil)
	}
}

func TestScaleOutSoakConfigAndLineageTracker(t *testing.T) {
	cfg, err := parseScaleOutSoakConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("parseScaleOutSoakConfig(defaults): %v", err)
	}
	if cfg.Runs != 64 || cfg.MaxSlots != 8 || cfg.Sessions != 100 || cfg.Cycles != 1 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	validEnv := map[string]string{
		"APEXLOAD_SCALEOUT_SOAK_RUNS":     "80",
		"APEXLOAD_SCALEOUT_SOAK_SLOTS":    "6",
		"APEXLOAD_SCALEOUT_SOAK_SESSIONS": "120",
		"APEXLOAD_SCALEOUT_SOAK_CYCLES":   "2",
	}
	cfg, err = parseScaleOutSoakConfig(func(k string) string { return validEnv[k] })
	if err != nil || cfg.Runs != 80 || cfg.MaxSlots != 6 || cfg.Sessions != 120 || cfg.Cycles != 2 {
		t.Fatalf("parseScaleOutSoakConfig(valid): cfg=%+v err=%v", cfg, err)
	}

	for _, bad := range []map[string]string{
		{"APEXLOAD_SCALEOUT_SOAK_RUNS": "10"},
		{"APEXLOAD_SCALEOUT_SOAK_RUNS": "101"},
		{"APEXLOAD_SCALEOUT_SOAK_SLOTS": "2"},
		{"APEXLOAD_SCALEOUT_SOAK_SLOTS": "9"},
		{"APEXLOAD_SCALEOUT_SOAK_SESSIONS": "0"},
		{"APEXLOAD_SCALEOUT_SOAK_CYCLES": "9"},
	} {
		if _, err := parseScaleOutSoakConfig(func(k string) string { return bad[k] }); err == nil {
			t.Fatalf("expected error for invalid soak env %+v", bad)
		}
	}

	tracker := newGeneratorLineageTracker()
	if err := tracker.RecordClaim("gen-slot-1:9090", 1, "worker-a/1", 10); err != nil {
		t.Fatalf("first claim failed: %v", err)
	}
	// Higher generation failover on the SAME slot succeeds.
	if err := tracker.RecordClaim("gen-slot-1:9090", 1, "worker-b/2", 11); err != nil {
		t.Fatalf("same-slot failover claim failed: %v", err)
	}
	// Dual-slot claim fails.
	if err := tracker.RecordClaim("gen-slot-1:9090", 2, "worker-c/1", 12); err == nil {
		t.Fatal("expected dual-slot claim to fail")
	}
	// Generation regression fails.
	if err := tracker.RecordClaim("gen-slot-1:9090", 1, "worker-a/1", 9); err == nil {
		t.Fatal("expected generation regression to fail")
	}
}
