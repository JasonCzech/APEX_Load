package api

// Human-readable reference keys (refkeys): per-environment monotonic sequence
// allocation for scripts/scenarios/runs, an in-memory key→id index, and
// one-time backfill of refkeys onto pre-existing records. Extracted from
// runner.go. Index and script/scenario helpers retain the caller-holds-mu
// contract denoted by "Locked". Run sequence reservation is the exception: it
// uses a shared dedicated allocator so settings I/O never runs under tr.mu.

import (
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/contentmutation"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/refkey"
	"github.com/jasonczech/apexload/pkg/storage"
)

type testRefKeyPersistence interface {
	EnsureTestRefKey(id, proposedRefKey string) (string, error)
}

type scriptRefKeyPersistence interface {
	EnsureScriptRefKey(id, proposedRefKey string) (string, time.Time, error)
}

type scenarioRefKeyPersistence interface {
	EnsureScenarioRefKey(id, proposedRefKey string) (string, time.Time, error)
}

type archiveRefKeyPersistence interface {
	EnsureRunArchiveRefKey(testID, proposedRefKey string) (string, error)
}

func refSeqSettingKey(envCode string, typ string) string {
	return fmt.Sprintf("refseq:%s:%s", envCode, typ)
}

func refRunSeqSettingKey(envCode string, day string) string {
	return fmt.Sprintf("refseq:%s:%s:%s", envCode, refkey.TypeRun, day)
}

func (tr *TestRunner) initRefKeys() {
	tr.envCode = refkey.EnvCode(buildinfo.Environment())
	tr.runRefSeqAllocator = newRunReferenceSequenceAllocator(tr.envCode, tr.settingsStore)
	tr.refKeyIndex = make(map[string]string)

	tr.refScriptSeq = tr.loadRefSeqSettingLocked(refSeqSettingKey(tr.envCode, refkey.TypeScript))
	tr.refScenarioSeq = tr.loadRefSeqSettingLocked(refSeqSettingKey(tr.envCode, refkey.TypeScenario))
	tr.scriptRefSeqAllocator = newArtifactReferenceSequenceAllocator(
		refSeqSettingKey(tr.envCode, refkey.TypeScript), tr.refScriptSeq, tr.settingsStore,
	)
	tr.scenarioRefSeqAllocator = newArtifactReferenceSequenceAllocator(
		refSeqSettingKey(tr.envCode, refkey.TypeScenario), tr.refScenarioSeq, tr.settingsStore,
	)

	for _, script := range tr.scripts {
		if script == nil {
			continue
		}
		tr.observeAndIndexRefKeyLocked(script.RefKey, script.ID)
	}
	for _, scenario := range tr.scenarios {
		if scenario == nil {
			continue
		}
		tr.observeAndIndexRefKeyLocked(scenario.RefKey, scenario.ID)
	}
	for _, test := range tr.tests {
		if test == nil {
			continue
		}
		tr.observeAndIndexRefKeyLocked(test.RefKey, test.ID)
	}

	tr.backfillBootRefKeys()
}

func (tr *TestRunner) backfillBootRefKeys() {
	if tr == nil {
		return
	}
	if tr.scaleOutEnabled {
		if !tr.ownsExecutionSlot(0) {
			return
		}
	} else if tr.runnerExecutionSlot() != 0 {
		return
	}
	tr.runRefKeyBackfills()
}

func (tr *TestRunner) backfillPrimaryRefKeys() {
	if tr == nil || !tr.ownsExecutionSlot(0) {
		return
	}
	tr.runRefKeyBackfills()
}

func (tr *TestRunner) runRefKeyBackfills() {
	tr.backfillScriptRefKeys()
	tr.backfillScenarioRefKeys()
	tr.backfillTestRefKeys()
	tr.backfillArchiveRefKeys()
}

func (tr *TestRunner) loadRefSeqSettingLocked(key string) int {
	if tr.settingsStore == nil {
		return 0
	}
	raw, err := tr.settingsStore.GetSetting(key)
	if err != nil {
		slog.Warn("failed to load reference-key sequence", "key", key, "error", err)
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

type atomicReferenceSequenceStore = contentmutation.AtomicSequenceStore
type atomicReferenceSequenceFloorStore = contentmutation.AtomicSequenceFloorStore
type artifactReferenceSequenceAllocator = contentmutation.SequenceAllocator

func newArtifactReferenceSequenceAllocator(key string, current int, store settingsPersistence) *artifactReferenceSequenceAllocator {
	return contentmutation.NewSequenceAllocator(key, current, store)
}

// runReferenceSequenceAllocator is shared by the live runner and every
// request-scoped build snapshot. Its mutex is intentionally independent of
// TestRunner.mu: settings-backed allocation may perform I/O, while nil and
// non-atomic stores still need one single-controller monotonic sequence.
type runReferenceSequenceAllocator struct {
	mu      sync.Mutex
	envCode string
	store   settingsPersistence
	byDay   map[string]int
}

func newRunReferenceSequenceAllocator(envCode string, store settingsPersistence) *runReferenceSequenceAllocator {
	return &runReferenceSequenceAllocator{envCode: envCode, store: store, byDay: make(map[string]int)}
}

func (allocator *runReferenceSequenceAllocator) next(now time.Time) (int, error) {
	if allocator == nil {
		return 0, fmt.Errorf("run reference sequence allocator is not initialized")
	}
	day := refRunDay(now)
	key := refRunSeqSettingKey(allocator.envCode, day)
	allocator.mu.Lock()
	defer allocator.mu.Unlock()
	if store, ok := allocator.store.(atomicReferenceSequenceStore); ok {
		current := allocator.byDay[day]
		if current > 0 {
			if floorStore, floorOK := allocator.store.(atomicReferenceSequenceFloorStore); floorOK {
				floor, err := floorStore.EnsureSettingSequenceAtLeast(key, current)
				if err != nil {
					return 0, err
				}
				if floor > current {
					current = floor
					allocator.byDay[day] = floor
				}
			}
		}
		next, err := store.NextSettingSequence(key)
		// Compatibility atomic stores may not expose the efficient ensure-floor
		// primitive. Advance until the returned durable value clears every
		// observed local ref instead of lowering the shared setting with Save.
		for err == nil && next <= current {
			next, err = store.NextSettingSequence(key)
		}
		if err == nil {
			allocator.byDay[day] = next
		}
		return next, err
	}
	current := allocator.byDay[day]
	if allocator.store != nil {
		raw, err := allocator.store.GetSetting(key)
		if err != nil {
			return 0, fmt.Errorf("load run reference sequence %q: %w", key, err)
		}
		if persisted, parseErr := strconv.Atoi(strings.TrimSpace(raw)); parseErr == nil && persisted > current {
			current = persisted
		}
	}
	next := current + 1
	if allocator.store != nil {
		if err := allocator.store.SaveSetting(key, strconv.Itoa(next)); err != nil {
			return 0, err
		}
	}
	allocator.byDay[day] = next
	return next, nil
}

func (allocator *runReferenceSequenceAllocator) observe(day string, sequence int) {
	if allocator == nil || sequence <= 0 {
		return
	}
	allocator.mu.Lock()
	defer allocator.mu.Unlock()
	if sequence <= allocator.byDay[day] {
		return
	}
	allocator.byDay[day] = sequence
}

// nextScriptSeqLocked temporarily releases the live-state mutex for allocation.
// The content mutation owner remains held by its caller across this boundary.
func (tr *TestRunner) nextScriptSeqLocked() (int, error) {
	return contentmutation.OutsideLock(&tr.mu, tr.nextScriptSeqOutsideRunnerLock)
}

func (tr *TestRunner) nextScenarioSeqLocked() (int, error) {
	return contentmutation.OutsideLock(&tr.mu, tr.nextScenarioSeqOutsideRunnerLock)
}

func (tr *TestRunner) nextScriptSeqOutsideRunnerLock() (int, error) {
	tr.mu.Lock()
	if tr.scriptRefSeqAllocator == nil {
		tr.scriptRefSeqAllocator = newArtifactReferenceSequenceAllocator(refSeqSettingKey(tr.envCode, refkey.TypeScript), tr.refScriptSeq, tr.settingsStore)
	}
	allocator, floor, settings := tr.scriptRefSeqAllocator, tr.refScriptSeq, tr.settingsStore
	tr.mu.Unlock()
	allocator.BindStore(settings)
	allocator.Observe(floor)
	next, err := allocator.Next()
	if err != nil {
		return 0, err
	}
	tr.mu.Lock()
	if next > tr.refScriptSeq {
		tr.refScriptSeq = next
	}
	tr.mu.Unlock()
	return next, nil
}

func (tr *TestRunner) nextScenarioSeqOutsideRunnerLock() (int, error) {
	tr.mu.Lock()
	if tr.scenarioRefSeqAllocator == nil {
		tr.scenarioRefSeqAllocator = newArtifactReferenceSequenceAllocator(refSeqSettingKey(tr.envCode, refkey.TypeScenario), tr.refScenarioSeq, tr.settingsStore)
	}
	allocator, floor, settings := tr.scenarioRefSeqAllocator, tr.refScenarioSeq, tr.settingsStore
	tr.mu.Unlock()
	allocator.BindStore(settings)
	allocator.Observe(floor)
	next, err := allocator.Next()
	if err != nil {
		return 0, err
	}
	tr.mu.Lock()
	if next > tr.refScenarioSeq {
		tr.refScenarioSeq = next
	}
	tr.mu.Unlock()
	return next, nil
}

func (tr *TestRunner) nextRunSeqLocked(now time.Time) (int, error) {
	if tr.runRefSeqAllocator == nil {
		tr.runRefSeqAllocator = newRunReferenceSequenceAllocator(tr.envCode, tr.settingsStore)
	}
	return tr.runRefSeqAllocator.next(now)
}

func (tr *TestRunner) nextRunSeqOutsideRunnerLock(now time.Time) (int, error) {
	tr.mu.Lock()
	if tr.runRefSeqAllocator == nil {
		tr.runRefSeqAllocator = newRunReferenceSequenceAllocator(tr.envCode, tr.settingsStore)
	}
	allocator := tr.runRefSeqAllocator
	tr.mu.Unlock()
	return allocator.next(now)
}

func refRunDay(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	return t.Format(refRunDateLayout)
}

func refKeyTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now()
	}
	return t
}

func normalizeRefKeyCandidate(key string) string {
	return strings.ToUpper(strings.TrimSpace(key))
}

func (tr *TestRunner) observeAndIndexRefKeyLocked(key string, id string) {
	normalized := normalizeRefKeyCandidate(key)
	if normalized == "" || id == "" {
		return
	}
	parts, ok := refkey.Parse(normalized)
	if !ok {
		return
	}
	if tr.refKeyIndex == nil {
		tr.refKeyIndex = make(map[string]string)
	}
	if _, exists := tr.refKeyIndex[normalized]; !exists {
		tr.refKeyIndex[normalized] = id
	}
	if parts.Env != tr.envCode {
		return
	}
	switch parts.Type {
	case refkey.TypeScript:
		if parts.Seq > tr.refScriptSeq {
			tr.refScriptSeq = parts.Seq
		}
	case refkey.TypeScenario:
		if parts.Seq > tr.refScenarioSeq {
			tr.refScenarioSeq = parts.Seq
		}
	case refkey.TypeRun:
		day := parts.Date.Format(refRunDateLayout)
		if tr.runRefSeqAllocator == nil {
			tr.runRefSeqAllocator = newRunReferenceSequenceAllocator(tr.envCode, tr.settingsStore)
		}
		tr.runRefSeqAllocator.observe(day, parts.Seq)
	}
}

// scriptRefKeyHeldElsewhereLocked reports whether another object already holds
// key, as a copy of a stored script's definition would bring its original's.
// A script key names its script by environment and sequence (the -vN suffix
// is that script's revision), so a script holding the sequence at any
// revision holds the key.
func (tr *TestRunner) scriptRefKeyHeldElsewhereLocked(key string, id string) bool {
	normalized := normalizeRefKeyCandidate(key)
	if owner, held := tr.refKeyIndex[normalized]; held && owner != id {
		return true
	}
	offered, ok := refkey.Parse(normalized)
	if !ok || offered.Type != refkey.TypeScript {
		return false
	}
	for scriptID, stored := range tr.scripts {
		if scriptID == id || stored == nil {
			continue
		}
		parts, ok := refkey.Parse(normalizeRefKeyCandidate(stored.RefKey))
		if ok && parts.Type == refkey.TypeScript && parts.Env == offered.Env && parts.Seq == offered.Seq {
			return true
		}
	}
	return false
}

// prepareNewScriptRefKeyLocked gives a script being created its reference key:
// one it brings is kept while no other script holds it, otherwise it gets the
// next in sequence. Callers hold tr.mu.
func (tr *TestRunner) prepareNewScriptRefKeyLocked(script *dsl.Script) error {
	if strings.TrimSpace(script.RefKey) != "" && !tr.scriptRefKeyHeldElsewhereLocked(script.RefKey, script.ID) {
		return nil
	}
	return tr.assignNextScriptRefKeyLocked(script)
}

// assignNextScriptRefKeyLocked gives a new script the next reference key.
func (tr *TestRunner) assignNextScriptRefKeyLocked(script *dsl.Script) error {
	sequence, err := tr.nextScriptSeqLocked()
	if err != nil {
		return fmt.Errorf("allocate script reference key: %w", err)
	}
	script.RefKey = refkey.Script(tr.envCode, sequence, 1)
	return nil
}

func (tr *TestRunner) indexRefKeyLocked(key string, id string) {
	normalized := normalizeRefKeyCandidate(key)
	if normalized == "" || id == "" || !refkey.Looks(normalized) {
		return
	}
	if tr.refKeyIndex == nil {
		tr.refKeyIndex = make(map[string]string)
	}
	tr.refKeyIndex[normalized] = id
}

func (tr *TestRunner) removeRefKeyLocked(key string) {
	normalized := normalizeRefKeyCandidate(key)
	if normalized == "" || tr.refKeyIndex == nil {
		return
	}
	delete(tr.refKeyIndex, normalized)
}

func (tr *TestRunner) resolveRefKeyLocked(id string) string {
	normalized := normalizeRefKeyCandidate(id)
	if normalized == "" || !refkey.Looks(normalized) {
		return id
	}
	if tr.refKeyIndex == nil {
		return id
	}
	if uuid, ok := tr.refKeyIndex[normalized]; ok {
		return uuid
	}
	return id
}

func (tr *TestRunner) backfillScriptRefKeys() {
	tr.mu.RLock()
	scripts := make([]*StoredScript, 0, len(tr.scripts))
	for _, script := range tr.scripts {
		if script != nil && strings.TrimSpace(script.RefKey) == "" {
			scripts = append(scripts, script)
		}
	}
	tr.mu.RUnlock()
	sort.Slice(scripts, func(i, j int) bool {
		return storedScriptBackfillBefore(scripts[i], scripts[j])
	})
	for _, stored := range scripts {
		tr.mu.RLock()
		cur := tr.scripts[stored.ID]
		if cur == nil || strings.TrimSpace(cur.RefKey) != "" || cur.Script == nil {
			tr.mu.RUnlock()
			continue
		}
		copied := *cur.Script
		if strings.TrimSpace(copied.Version) == "" {
			copied.Version = "1"
		}
		version := scriptRefVersion(copied.Version)
		scriptCopy := &copied
		tr.mu.RUnlock()
		sequence, err := tr.nextScriptSeqOutsideRunnerLock()
		if err != nil {
			slog.Warn("failed to allocate script reference key", "script_id", stored.ID, "error", err)
			continue
		}
		proposedRefKey := refkey.Script(tr.envCode, sequence, version)
		durableRefKey := proposedRefKey
		var updatedAt time.Time
		if store, ok := tr.scriptStore.(scriptRefKeyPersistence); ok {
			durableRefKey, updatedAt, err = store.EnsureScriptRefKey(stored.ID, proposedRefKey)
		} else {
			scriptCopy.RefKey = proposedRefKey
			err = tr.saveStoredScriptWithImportTrust(
				scriptCopy,
				scriptCopy,
				false,
				"",
			)
			updatedAt = scriptCopy.UpdatedAt
		}
		if err != nil {
			slog.Warn("failed to persist script reference key", "script_id", stored.ID, "error", err)
			continue
		}
		tr.mu.Lock()
		if cur := tr.scripts[stored.ID]; cur != nil && strings.TrimSpace(cur.RefKey) == "" {
			if cur.Script != nil {
				if strings.TrimSpace(cur.Script.Version) == "" {
					cur.Script.Version = "1"
				}
				if cur == stored && !updatedAt.IsZero() {
					cur.Script.UpdatedAt = updatedAt
				}
				cur.Script.RefKey = durableRefKey
			}
			cur.RefKey = durableRefKey
			tr.observeAndIndexRefKeyLocked(cur.RefKey, cur.ID)
		}
		tr.mu.Unlock()
	}
}

func storedScriptBackfillBefore(left *StoredScript, right *StoredScript) bool {
	if left == nil || right == nil {
		return right != nil
	}
	leftTime := left.CreatedAt
	if left.Script != nil && !left.Script.CreatedAt.IsZero() {
		leftTime = left.Script.CreatedAt
	}
	rightTime := right.CreatedAt
	if right.Script != nil && !right.Script.CreatedAt.IsZero() {
		rightTime = right.Script.CreatedAt
	}
	if !leftTime.Equal(rightTime) {
		return leftTime.Before(rightTime)
	}
	return left.ID < right.ID
}

func (tr *TestRunner) backfillScenarioRefKeys() {
	tr.mu.RLock()
	scenarios := make([]*StoredScenario, 0, len(tr.scenarios))
	for _, scenario := range tr.scenarios {
		if scenario != nil && strings.TrimSpace(scenario.RefKey) == "" {
			scenarios = append(scenarios, scenario)
		}
	}
	tr.mu.RUnlock()
	sort.Slice(scenarios, func(i, j int) bool {
		left, right := scenarios[i], scenarios[j]
		if left == nil || right == nil {
			return right != nil
		}
		if !left.CreatedAt.Equal(right.CreatedAt) {
			return left.CreatedAt.Before(right.CreatedAt)
		}
		return left.ID < right.ID
	})
	for _, stored := range scenarios {
		tr.mu.RLock()
		cur := tr.scenarios[stored.ID]
		if cur == nil || strings.TrimSpace(cur.RefKey) != "" {
			tr.mu.RUnlock()
			continue
		}
		var (
			toSave *storage.Scenario
			refs   []storage.ScenarioScript
		)
		if tr.scenarioStore != nil {
			if _, ok := tr.scenarioStore.(scenarioRefKeyPersistence); !ok {
				toSave = storedScenarioToStorage(cur)
				refs = storedScenarioRefsToStorage(cur)
			}
		}
		tr.mu.RUnlock()
		sequence, err := tr.nextScenarioSeqOutsideRunnerLock()
		if err != nil {
			slog.Warn("failed to allocate scenario reference key", "scenario_id", stored.ID, "error", err)
			continue
		}
		proposedRefKey := refkey.Scenario(tr.envCode, sequence)
		durableRefKey := proposedRefKey
		var updatedAt time.Time
		if tr.scenarioStore != nil {
			if store, ok := tr.scenarioStore.(scenarioRefKeyPersistence); ok {
				durableRefKey, updatedAt, err = store.EnsureScenarioRefKey(stored.ID, proposedRefKey)
			} else if toSave != nil {
				toSave.RefKey = proposedRefKey
				err = tr.scenarioStore.SaveScenario(toSave, refs)
				updatedAt = toSave.UpdatedAt
			}
			if err != nil {
				slog.Warn("failed to persist scenario reference key", "scenario_id", stored.ID, "error", err)
				continue
			}
		}
		tr.mu.Lock()
		if cur := tr.scenarios[stored.ID]; cur != nil && strings.TrimSpace(cur.RefKey) == "" {
			if cur == stored && !updatedAt.IsZero() {
				cur.UpdatedAt = updatedAt
			}
			cur.RefKey = durableRefKey
			tr.observeAndIndexRefKeyLocked(cur.RefKey, cur.ID)
		}
		tr.mu.Unlock()
	}
}

func (tr *TestRunner) backfillTestRefKeys() {
	tr.mu.RLock()
	ownSlot := tr.runnerExecutionSlot()
	// The flag alone, as backfillBootRefKeys: with scale-out off the config
	// still carries a default MaxSlots above one.
	scaleOut := tr.scaleOutEnabled
	tests := make([]*ManagedTest, 0, len(tr.tests))
	for _, test := range tr.tests {
		if test != nil && strings.TrimSpace(test.RefKey) == "" && test.Status != "DRAFT" {
			if scaleOut && managedTestEffectiveOwnerSlot(test) != ownSlot {
				continue
			}
			tests = append(tests, test)
		}
	}
	tr.mu.RUnlock()
	sort.Slice(tests, func(i, j int) bool {
		left, right := tests[i], tests[j]
		if left == nil || right == nil {
			return right != nil
		}
		if !left.CreatedAt.Equal(right.CreatedAt) {
			return left.CreatedAt.Before(right.CreatedAt)
		}
		return left.ID < right.ID
	})
	_, hasEnsure := tr.testStore.(testRefKeyPersistence)
	for _, test := range tests {
		tr.mu.RLock()
		cur := tr.tests[test.ID]
		if cur == nil || strings.TrimSpace(cur.RefKey) != "" || cur.Status == "DRAFT" {
			tr.mu.RUnlock()
			continue
		}
		if scaleOut && managedTestEffectiveOwnerSlot(cur) != ownSlot {
			tr.mu.RUnlock()
			continue
		}
		// Without scale-out an HA standby backfills too: EnsureTestRefKey
		// sets only an empty ref_key and touches no lifecycle column.
		if scaleOut && !tr.holdsExecutionLeadership() {
			tr.mu.RUnlock()
			return
		}
		createdAt := refKeyTime(cur.CreatedAt)
		envCode := tr.envCode
		var storageRec *storage.TestRecord
		var executionFence string
		var buildErr error
		if !hasEnsure {
			executionFence = cur.executionFence
			storageRec, buildErr = tr.buildManagedTestRecordForSave(cur)
		}
		tr.mu.RUnlock()
		if buildErr != nil {
			slog.Warn("failed to persist test reference key", "test_id", test.ID, "error", buildErr)
			continue
		}
		sequence, err := tr.nextRunSeqOutsideRunnerLock(createdAt)
		if err != nil {
			slog.Warn("failed to allocate test reference key", "test_id", test.ID, "error", err)
			continue
		}
		proposedRefKey := refkey.Run(envCode, createdAt, sequence)
		durableRefKey := proposedRefKey
		if store, ok := tr.testStore.(testRefKeyPersistence); ok {
			err = tr.trackDurableWrite(func() error {
				var writeErr error
				durableRefKey, writeErr = store.EnsureTestRefKey(test.ID, proposedRefKey)
				return writeErr
			})
		} else if storageRec != nil {
			storageRec.RefKey = proposedRefKey
			err = tr.trackDurableWrite(func() error {
				return tr.saveManagedTestRecordSnapshot(storageRec, executionFence)
			})
		}
		if err != nil {
			slog.Warn("failed to persist test reference key", "test_id", test.ID, "error", err)
			continue
		}
		tr.mu.Lock()
		if cur := tr.tests[test.ID]; cur != nil && strings.TrimSpace(cur.RefKey) == "" && cur.Status != "DRAFT" {
			cur.RefKey = durableRefKey
			tr.observeAndIndexRefKeyLocked(cur.RefKey, cur.ID)
		}
		tr.mu.Unlock()
	}
}

func (tr *TestRunner) backfillArchiveRefKeys() {
	type archiveBackfillCandidate struct {
		testID         string
		archiveCopy    storage.RunArchiveRecord
		proposedRefKey string
	}
	tr.mu.RLock()
	candidates := make([]archiveBackfillCandidate, 0, len(tr.archives))
	for testID, archive := range tr.archives {
		if archive == nil || strings.TrimSpace(archive.RefKey) != "" {
			continue
		}
		test, ok := tr.tests[testID]
		if !ok || test == nil || strings.TrimSpace(test.RefKey) == "" {
			continue
		}
		archiveCopy := *archive
		archiveCopy.RefKey = test.RefKey
		candidates = append(candidates, archiveBackfillCandidate{
			testID:         testID,
			archiveCopy:    archiveCopy,
			proposedRefKey: test.RefKey,
		})
	}
	tr.mu.RUnlock()
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].testID < candidates[j].testID
	})
	for _, candidate := range candidates {
		durableRefKey := candidate.proposedRefKey
		var err error
		if store, ok := tr.archiveStore.(archiveRefKeyPersistence); ok {
			durableRefKey, err = store.EnsureRunArchiveRefKey(candidate.testID, candidate.proposedRefKey)
		} else {
			copyRec := candidate.archiveCopy
			err = tr.saveRunArchiveRecord(&copyRec)
		}
		if err != nil {
			slog.Warn("failed to persist archive reference key", "test_id", candidate.testID, "error", err)
			continue
		}
		tr.mu.Lock()
		if archive := tr.archives[candidate.testID]; archive != nil && strings.TrimSpace(archive.RefKey) == "" {
			archive.RefKey = durableRefKey
		}
		if test := tr.tests[candidate.testID]; test != nil && test.Archive != nil && strings.TrimSpace(test.Archive.RefKey) == "" {
			test.Archive.RefKey = durableRefKey
		}
		tr.mu.Unlock()
	}
}

func scriptRefVersion(version string) int {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" {
		return 1
	}
	for i, r := range trimmed {
		if r < '0' || r > '9' {
			if i == 0 {
				return 1
			}
			n, err := strconv.Atoi(trimmed[:i])
			if err != nil || n < 1 {
				return 1
			}
			return n
		}
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// flushContentReferenceFloors persists observed imported/reference keys after
// releasing the live-state mutex. A failed floor update is retried by the next
// allocation; allocation still checks the observed in-memory floor.
func (tr *TestRunner) flushContentReferenceFloors() {
	tr.mu.RLock()
	script, scenario := tr.scriptRefSeqAllocator, tr.scenarioRefSeqAllocator
	scriptFloor, scenarioFloor, settings := tr.refScriptSeq, tr.refScenarioSeq, tr.settingsStore
	tr.mu.RUnlock()
	for _, item := range []struct {
		allocator *artifactReferenceSequenceAllocator
		floor     int
	}{{script, scriptFloor}, {scenario, scenarioFloor}} {
		if item.allocator == nil {
			continue
		}
		item.allocator.BindStore(settings)
		if err := item.allocator.PersistFloor(item.floor); err != nil {
			slog.Warn("failed to persist reference-key sequence floor", "key", item.allocator.Key(), "error", err)
		}
	}
}
