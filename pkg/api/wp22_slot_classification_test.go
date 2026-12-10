package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// multiSlotMemoryLeaseStore wraps *storage.SQLiteStore so SQLite-backed unit
// tests can simulate multi-slot scheduler_leases without hitting SQLite's
// PR 2 trigger that restricts worker slots (>= 1) to PostgreSQL.
type multiSlotSessionLeaseEntry struct {
	OwnerToken          string
	ProjectID           string
	State               string
	ExecutionSlot       int
	ExecutionLeaseOwner string
	ExpiresAt           time.Time
}

type multiSlotMemoryLeaseStore struct {
	*storage.SQLiteStore
	mu              sync.Mutex
	leases          map[string]storage.SchedulerLease
	sessionSlots    map[string]multiSlotSessionLeaseEntry
	sweptTombstones map[string]storage.SweptReplaySessionTombstone
}

func newMultiSlotMemoryLeaseStore(t *testing.T, dbName string) *multiSlotMemoryLeaseStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), dbName))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &multiSlotMemoryLeaseStore{
		SQLiteStore:     store,
		leases:          make(map[string]storage.SchedulerLease),
		sessionSlots:    make(map[string]multiSlotSessionLeaseEntry),
		sweptTombstones: make(map[string]storage.SweptReplaySessionTombstone),
	}
}

func (m *multiSlotMemoryLeaseStore) TryAcquireReplaySessionLeaseWithSlot(
	ctx context.Context,
	sessionID, ownerToken, projectID string,
	ttl time.Duration,
	globalLimit, projectLimit int,
	executionSlot int,
	executionLeaseOwner string,
) (storage.ReplaySessionLeaseAcquireResult, error) {
	// SQLite's PR 2 trigger rejects non-zero slots in replay_session_leases; keep
	// caps and exact-ID collision enforcement in SQLite at slot 0 while
	// recording multi-slot metadata in m.sessionSlots.
	res, err := m.SQLiteStore.TryAcquireReplaySessionLeaseWithSlot(ctx, sessionID, ownerToken, projectID, ttl, globalLimit, projectLimit, 0, executionLeaseOwner)
	if err != nil || res != storage.ReplaySessionLeaseAcquired {
		return res, err
	}
	m.mu.Lock()
	delete(m.sweptTombstones, strings.TrimSpace(sessionID))
	m.sessionSlots[strings.TrimSpace(sessionID)] = multiSlotSessionLeaseEntry{
		OwnerToken:          strings.TrimSpace(ownerToken),
		ProjectID:           strings.TrimSpace(projectID),
		State:               "active",
		ExecutionSlot:       executionSlot,
		ExecutionLeaseOwner: strings.TrimSpace(executionLeaseOwner),
		ExpiresAt:           time.Now().UTC().Add(ttl),
	}
	m.mu.Unlock()
	return res, nil
}

func (m *multiSlotMemoryLeaseStore) RenewReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string, ttl time.Duration) (bool, error) {
	ok, err := m.SQLiteStore.RenewReplaySessionLease(ctx, sessionID, ownerToken, projectID, ttl)
	if ok && err == nil {
		m.mu.Lock()
		if entry, exists := m.sessionSlots[strings.TrimSpace(sessionID)]; exists {
			entry.ExpiresAt = time.Now().UTC().Add(ttl)
			m.sessionSlots[strings.TrimSpace(sessionID)] = entry
		}
		m.mu.Unlock()
	}
	return ok, err
}

func (m *multiSlotMemoryLeaseStore) RetainReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string, ttl time.Duration) (bool, error) {
	ok, err := m.SQLiteStore.RetainReplaySessionLease(ctx, sessionID, ownerToken, projectID, ttl)
	if ok && err == nil {
		m.mu.Lock()
		if entry, exists := m.sessionSlots[strings.TrimSpace(sessionID)]; exists {
			entry.State = "retained"
			entry.ExpiresAt = time.Now().UTC().Add(ttl)
			m.sessionSlots[strings.TrimSpace(sessionID)] = entry
		}
		m.mu.Unlock()
	}
	return ok, err
}

func (m *multiSlotMemoryLeaseStore) ReleaseReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string) (bool, error) {
	ok, err := m.SQLiteStore.ReleaseReplaySessionLease(ctx, sessionID, ownerToken, projectID)
	if ok && err == nil {
		m.mu.Lock()
		delete(m.sessionSlots, strings.TrimSpace(sessionID))
		m.mu.Unlock()
	}
	return ok, err
}

func (m *multiSlotMemoryLeaseStore) ReleaseRetainedReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string) (bool, error) {
	ok, err := m.SQLiteStore.ReleaseRetainedReplaySessionLease(ctx, sessionID, ownerToken, projectID)
	if ok && err == nil {
		m.mu.Lock()
		delete(m.sessionSlots, strings.TrimSpace(sessionID))
		m.mu.Unlock()
	}
	return ok, err
}

func (m *multiSlotMemoryLeaseStore) LookupReplaySessionLeaseContext(ctx context.Context, sessionID string) (storage.ReplaySessionLeaseRoutingInfo, error) {
	info, err := m.SQLiteStore.LookupReplaySessionLeaseContext(ctx, sessionID)
	if err != nil || !info.Exists {
		return info, err
	}
	m.mu.Lock()
	if entry, exists := m.sessionSlots[strings.TrimSpace(sessionID)]; exists {
		info.ExecutionSlot = entry.ExecutionSlot
		if entry.ExecutionLeaseOwner != "" {
			info.ExecutionLeaseOwner = entry.ExecutionLeaseOwner
		}
	}
	m.mu.Unlock()
	return info, nil
}

func (m *multiSlotMemoryLeaseStore) SweepDeadSlotReplaySessionLeasesContext(ctx context.Context) (int64, error) {
	swept, err := m.SweepDeadSlotReplaySessionLeasesDetailedContext(ctx)
	return int64(len(swept)), err
}

func (m *multiSlotMemoryLeaseStore) SweepDeadSlotReplaySessionLeasesDetailedContext(ctx context.Context) ([]storage.SweptReplaySessionTombstone, error) {
	now := time.Now().UTC()
	type sweepCandidate struct {
		id    string
		entry multiSlotSessionLeaseEntry
	}
	var candidates []sweepCandidate
	m.mu.Lock()
	for id, entry := range m.sessionSlots {
		if entry.State == "active" && (entry.ExecutionSlot >= 1 || entry.ExecutionLeaseOwner != "") {
			candidates = append(candidates, sweepCandidate{id: id, entry: entry})
		}
	}
	m.mu.Unlock()

	var swept []storage.SweptReplaySessionTombstone
	for _, c := range candidates {
		leaseName := storage.ExecutionLeaseName
		if c.entry.ExecutionSlot >= 1 {
			leaseName, _ = storage.ExecutionLeaseNameForSlot(c.entry.ExecutionSlot)
		}
		state, found, err := m.SchedulerLeaseStateContext(ctx, leaseName)
		if err != nil {
			continue
		}
		alive := found && !state.Expired && state.ExpiresAt.After(now) && (c.entry.ExecutionLeaseOwner == "" || storage.SameExecutionLeaseProcess(state.OwnerID, c.entry.ExecutionLeaseOwner))
		if alive {
			continue
		}
		if ok, err := m.SQLiteStore.ReleaseReplaySessionLease(ctx, c.id, c.entry.OwnerToken, c.entry.ProjectID); err == nil && ok {
			tomb := storage.SweptReplaySessionTombstone{
				SessionID:     c.id,
				ProjectID:     normalizeProjectID(c.entry.ProjectID),
				ExecutionSlot: c.entry.ExecutionSlot,
				ExpiresAt:     now.Add(2 * time.Hour),
			}
			m.mu.Lock()
			delete(m.sessionSlots, c.id)
			if m.sweptTombstones == nil {
				m.sweptTombstones = make(map[string]storage.SweptReplaySessionTombstone)
			}
			m.sweptTombstones[c.id] = tomb
			m.mu.Unlock()
			swept = append(swept, tomb)
		}
	}
	return swept, nil
}

func (m *multiSlotMemoryLeaseStore) LookupSweptReplaySessionTombstone(sessionID string) (storage.SweptReplaySessionTombstone, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return storage.SweptReplaySessionTombstone{}, false
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sweptTombstones != nil {
		if tomb, ok := m.sweptTombstones[sessionID]; ok {
			if tomb.ExpiresAt.After(now) {
				return tomb, true
			}
			delete(m.sweptTombstones, sessionID)
		}
	}
	return m.SQLiteStore.LookupSweptReplaySessionTombstone(sessionID)
}

func (m *multiSlotMemoryLeaseStore) TryAcquireSchedulerLease(name, ownerID string, now time.Time, ttl time.Duration) (bool, error) {
	if name == storage.ExecutionLeaseName {
		return m.SQLiteStore.TryAcquireSchedulerLease(name, ownerID, now, ttl)
	}
	acquired, _, err := m.TryAcquireSchedulerLeaseTermContext(context.Background(), name, ownerID, now, ttl)
	return acquired, err
}

func (m *multiSlotMemoryLeaseStore) TryAcquireSchedulerLeaseTerm(name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	return m.TryAcquireSchedulerLeaseTermContext(context.Background(), name, ownerID, now, ttl)
}

func (m *multiSlotMemoryLeaseStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name, ownerID string, now time.Time, ttl time.Duration) (bool, *storage.SchedulerLease, error) {
	if name == storage.ExecutionLeaseName {
		return m.SQLiteStore.TryAcquireSchedulerLeaseTermContext(ctx, name, ownerID, now, ttl)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	existing, ok := m.leases[name]
	if ok && existing.ExpiresAt.After(now) && existing.OwnerID != ownerID {
		return false, nil, nil
	}
	prevOwner := ""
	if ok {
		prevOwner = existing.OwnerID
	}
	next := storage.SchedulerLease{
		Name:               name,
		OwnerID:            ownerID,
		Generation:         existing.Generation + 1,
		AcquiredAt:         existing.AcquiredAt,
		ExpiresAt:          now.Add(ttl),
		UpdatedAt:          now,
		PreviousOwnerID:    prevOwner,
		PreviousOwnerKnown: true,
		SlotAware:          true,
	}
	if !ok || prevOwner != ownerID || !existing.ExpiresAt.After(now) {
		next.AcquiredAt = now
	} else {
		next.Generation = existing.Generation
	}
	m.leases[name] = next
	copyLease := next
	return true, &copyLease, nil
}

func (m *multiSlotMemoryLeaseStore) ReleaseSchedulerLease(name, ownerID string) error {
	return m.ReleaseSchedulerLeaseContext(context.Background(), name, ownerID)
}

func (m *multiSlotMemoryLeaseStore) ReleaseSchedulerLeaseContext(ctx context.Context, name, ownerID string) error {
	if name == storage.ExecutionLeaseName {
		return m.SQLiteStore.ReleaseSchedulerLeaseContext(ctx, name, ownerID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if row, ok := m.leases[name]; ok && row.OwnerID == ownerID {
		row.ExpiresAt = row.UpdatedAt.Add(-time.Second)
		m.leases[name] = row
	}
	return nil
}

func (m *multiSlotMemoryLeaseStore) SchedulerLeaseOwnerContext(ctx context.Context, name string) (string, bool, error) {
	if name == storage.ExecutionLeaseName {
		return m.SQLiteStore.SchedulerLeaseOwnerContext(ctx, name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.leases[name]
	if !ok {
		return "", false, nil
	}
	return row.OwnerID, true, nil
}

func (m *multiSlotMemoryLeaseStore) SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error) {
	if name == storage.ExecutionLeaseName {
		return m.SQLiteStore.SchedulerLeaseStateContext(ctx, name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.leases[name]
	if !ok {
		return storage.SchedulerLeaseState{}, false, nil
	}
	return storage.SchedulerLeaseState{
		OwnerID:    row.OwnerID,
		Generation: row.Generation,
		AcquiredAt: row.AcquiredAt,
		ExpiresAt:  row.ExpiresAt,
		Expired:    !row.ExpiresAt.After(time.Now().UTC()),
	}, true, nil
}

func (m *multiSlotMemoryLeaseStore) GetSchedulerLease(name string) (*storage.SchedulerLease, error) {
	if name == storage.ExecutionLeaseName {
		return m.SQLiteStore.GetSchedulerLease(name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.leases[name]
	if !ok {
		return nil, sql.ErrNoRows
	}
	copyLease := row
	return &copyLease, nil
}

func (m *multiSlotMemoryLeaseStore) workerLeaseTermHeldLocked(leaseName, ownerID string, generation uint64) bool {
	row, ok := m.leases[leaseName]
	if !ok {
		return false
	}
	return row.OwnerID == strings.TrimSpace(ownerID) && row.Generation == generation && row.ExpiresAt.After(time.Now().UTC())
}

func (m *multiSlotMemoryLeaseStore) MaxExecutionLeaseGenerationContext(ctx context.Context) (uint64, error) {
	maxGen, err := m.SQLiteStore.MaxExecutionLeaseGenerationContext(ctx)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, row := range m.leases {
		if row.Generation > maxGen {
			maxGen = row.Generation
		}
	}
	return maxGen, nil
}

// LiveExecutionLeaseGenerationsContext merges the in-memory worker-slot rows
// (unexpired and owned) into the SQLite-backed rows.
func (m *multiSlotMemoryLeaseStore) LiveExecutionLeaseGenerationsContext(ctx context.Context) ([]storage.LiveExecutionLeaseGeneration, error) {
	live, err := m.SQLiteStore.LiveExecutionLeaseGenerationsContext(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, row := range m.leases {
		if _, ok := storage.ExecutionSlotForLeaseName(name); !ok || strings.TrimSpace(row.OwnerID) == "" || row.Generation == 0 || !row.ExpiresAt.After(now) {
			continue
		}
		live = append(live, storage.LiveExecutionLeaseGeneration{Name: name, Generation: row.Generation})
	}
	return live, nil
}

func (m *multiSlotMemoryLeaseStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permittedActiveTestIDs []string) (bool, *storage.SchedulerLease, error) {
	return m.RotateSchedulerLeaseTermAtLeast(ctx, name, owner, generation, newOwner, ttl, permittedActiveTestIDs, 0)
}

func (m *multiSlotMemoryLeaseStore) RotateSchedulerLeaseTermAtLeast(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permittedActiveTestIDs []string, minNewGeneration uint64) (bool, *storage.SchedulerLease, error) {
	if name == storage.ExecutionLeaseName {
		return m.SQLiteStore.RotateSchedulerLeaseTermAtLeast(ctx, name, owner, generation, newOwner, ttl, permittedActiveTestIDs, minNewGeneration)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.workerLeaseTermHeldLocked(name, owner, generation) {
		return false, nil, nil
	}
	row := m.leases[name]
	nextGen := row.Generation + 1
	if minNewGeneration > nextGen {
		nextGen = minNewGeneration
	}
	now := time.Now().UTC()
	row.PreviousOwnerID = row.OwnerID
	row.PreviousOwnerKnown = true
	row.OwnerID = strings.TrimSpace(newOwner)
	row.Generation = nextGen
	row.UpdatedAt = now
	row.ExpiresAt = now.Add(ttl)
	m.leases[name] = row
	copyLease := row
	return true, &copyLease, nil
}

func (m *multiSlotMemoryLeaseStore) PatchGeneratorMetadataIfLeaseTermHeld(ctx context.Context, leaseName, ownerID string, generation uint64, generatorID string, patch storage.GeneratorMetadataPatch) (bool, *storage.GeneratorMetadata, error) {
	if leaseName == storage.ExecutionLeaseName {
		return m.SQLiteStore.PatchGeneratorMetadataIfLeaseTermHeld(ctx, leaseName, ownerID, generation, generatorID, patch)
	}
	m.mu.Lock()
	held := m.workerLeaseTermHeldLocked(leaseName, ownerID, generation)
	m.mu.Unlock()
	if !held {
		return false, nil, nil
	}
	meta, err := m.SQLiteStore.PatchGeneratorMetadata(generatorID, patch)
	return err == nil, meta, err
}

func (m *multiSlotMemoryLeaseStore) DeleteGeneratorMetadataIfLeaseTermHeld(ctx context.Context, leaseName, ownerID string, generation uint64, generatorID string) (bool, error) {
	if leaseName == storage.ExecutionLeaseName {
		return m.SQLiteStore.DeleteGeneratorMetadataIfLeaseTermHeld(ctx, leaseName, ownerID, generation, generatorID)
	}
	m.mu.Lock()
	held := m.workerLeaseTermHeldLocked(leaseName, ownerID, generation)
	m.mu.Unlock()
	if !held {
		return false, nil
	}
	return true, m.SQLiteStore.DeleteGeneratorMetadata(generatorID)
}

func (m *multiSlotMemoryLeaseStore) CreateProvisioningRequestIfAbsentIfLeaseTermHeld(ctx context.Context, leaseName, ownerID string, generation uint64, req *storage.ProvisioningRequest) (bool, bool, error) {
	if leaseName == storage.ExecutionLeaseName {
		return m.SQLiteStore.CreateProvisioningRequestIfAbsentIfLeaseTermHeld(ctx, leaseName, ownerID, generation, req)
	}
	m.mu.Lock()
	held := m.workerLeaseTermHeldLocked(leaseName, ownerID, generation)
	m.mu.Unlock()
	if !held {
		return false, false, nil
	}
	created, err := m.SQLiteStore.CreateProvisioningRequestIfAbsent(req)
	return true, created, err
}

func TestWP22ClassificationCoversAllLeaseAndPredicateFiles(t *testing.T) {
	docPath := filepath.Join("..", "..", "docs", "plans", "multi-controller-scale-out", "wp2-2-lease-and-predicate-classification.md")
	docRaw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read classification doc: %v", err)
	}
	docText := string(docRaw)

	targets := map[string]bool{
		"ExecutionLeaseName":            true,
		"executionLeaseName":            true,
		"isExecutionLeader":             true,
		"isPrimaryExecutionLeader":      true,
		"holdsExecutionLeadership":      true,
		"requireExecutionLeader":        true,
		"requirePrimaryExecutionLeader": true,
		"requireScaleOutPrimaryLeader":  true,
	}

	docRows := make(map[string]map[string]bool)
	for _, line := range strings.Split(docText, "\n") {
		if !strings.HasPrefix(line, "| `pkg/") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 4 {
			continue
		}
		repoRel := strings.Trim(strings.TrimSpace(parts[1]), "`")
		symCol := strings.TrimSpace(parts[2])
		docSyms := make(map[string]bool)
		for _, tok := range strings.FieldsFunc(symCol, func(r rune) bool {
			return r == ',' || r == '`' || r == ' ' || r == '\t'
		}) {
			if targets[tok] {
				docSyms[tok] = true
			}
		}
		docRows[repoRel] = docSyms
	}

	seenCode := make(map[string]bool)
	for _, relDir := range []string{".", filepath.Join("..", "storage")} {
		files, err := filepath.Glob(filepath.Join(relDir, "*.go"))
		if err != nil {
			t.Fatalf("glob %s: %v", relDir, err)
		}
		fset := token.NewFileSet()
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse %s: %v", file, err)
			}
			foundSyms := make(map[string]bool)
			ast.Inspect(parsed, func(node ast.Node) bool {
				ident, ok := node.(*ast.Ident)
				if ok && targets[ident.Name] {
					foundSyms[ident.Name] = true
				}
				return true
			})
			if len(foundSyms) == 0 {
				continue
			}
			clean := filepath.ToSlash(filepath.Clean(file))
			var repoRel string
			if strings.HasPrefix(clean, "../storage/") {
				repoRel = "pkg/storage/" + filepath.Base(clean)
			} else {
				repoRel = "pkg/api/" + filepath.Base(clean)
			}
			seenCode[repoRel] = true
			docSyms, exists := docRows[repoRel]
			if !exists {
				t.Errorf("unclassified lease/predicate reference in %s: add entry to %s", repoRel, docPath)
				continue
			}
			for sym := range foundSyms {
				if !docSyms[sym] {
					t.Errorf("%s uses %s in Go AST, but %s does not list it", repoRel, sym, docPath)
				}
			}
			for sym := range docSyms {
				if !foundSyms[sym] {
					t.Errorf("%s lists stale symbol %s for %s", docPath, sym, repoRel)
				}
			}
		}
	}
	for repoRel := range docRows {
		if !seenCode[repoRel] {
			t.Errorf("%s lists %s, which has no matching target predicate/lease symbol", docPath, repoRel)
		}
	}
}

func TestWP22MultiSlotContenderAndRegistryReporting(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "wp22-contender.db")

	s1 := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	s1.controllerID = "ctrl-1"
	s1.setBoundAddr("127.0.0.1:18081")

	s2 := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	s2.controllerID = "ctrl-2"
	s2.setBoundAddr("127.0.0.1:18082")

	s3 := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      2,
	})
	s3.controllerID = "ctrl-3"
	s3.setBoundAddr("127.0.0.1:18083")

	t.Cleanup(func() {
		s1.leadership.relinquish()
		s2.leadership.relinquish()
		s3.leadership.relinquish()
	})

	// Instance 1 takes slot 0; instance 2 scans slot 0 (held) -> takes slot 1;
	// instance 3 scans slots 0..1 (both held) -> remains standby.
	s1.leadership.tick()
	if !s1.leadership.IsLeader() || s1.leadership.slot() != 0 || s1.leadership.effectiveLeaseName() != storage.ExecutionLeaseName {
		t.Fatalf("s1 leader=%v slot=%d lease=%q, want slot 0", s1.leadership.IsLeader(), s1.leadership.slot(), s1.leadership.effectiveLeaseName())
	}
	s2.leadership.tick()
	if !s2.leadership.IsLeader() || s2.leadership.slot() != 1 || s2.leadership.effectiveLeaseName() != "controller-execution-slot-1" {
		t.Fatalf("s2 leader=%v slot=%d lease=%q, want slot 1", s2.leadership.IsLeader(), s2.leadership.slot(), s2.leadership.effectiveLeaseName())
	}
	s3.leadership.tick()
	if s3.leadership.IsLeader() {
		t.Fatalf("s3 unexpectedly acquired a slot (%d) when maxSlots=2 is full", s3.leadership.slot())
	}

	// Register heartbeats and verify controller_instances reports exact slot (0, 1, nil).
	ctx := context.Background()
	for _, srv := range []*Server{s1, s2, s3} {
		if err := srv.registerControllerInstanceOnce(ctx); err != nil {
			t.Fatalf("registerControllerInstanceOnce(%s): %v", srv.controllerID, err)
		}
	}
	rows, err := store.ListLiveControllerInstancesContext(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("ListLiveControllerInstancesContext = %+v err=%v", rows, err)
	}
	slotsByID := make(map[string]*int, len(rows))
	for _, r := range rows {
		slotsByID[r.ID] = r.ExecutionSlot
	}
	if slotsByID["ctrl-1"] == nil || *slotsByID["ctrl-1"] != 0 {
		t.Fatalf("ctrl-1 slot = %v, want 0", slotsByID["ctrl-1"])
	}
	if slotsByID["ctrl-2"] == nil || *slotsByID["ctrl-2"] != 1 {
		t.Fatalf("ctrl-2 slot = %v, want 1", slotsByID["ctrl-2"])
	}
	if slotsByID["ctrl-3"] != nil {
		t.Fatalf("ctrl-3 standby slot = %v, want nil", *slotsByID["ctrl-3"])
	}

	// Relinquishing slot 0 allows standby s3 to promote to slot 0 first.
	s1.leadership.relinquish()
	s3.leadership.tick()
	if !s3.leadership.IsLeader() || s3.leadership.slot() != 0 {
		t.Fatalf("s3 after slot-0 relinquish = (leader=%v slot=%d), want slot 0", s3.leadership.IsLeader(), s3.leadership.slot())
	}
}

type stubEndpointPublisher struct {
	publishes atomic.Int32
	lastOwner string
	lastGen   uint64
}

func (p *stubEndpointPublisher) Publish(_ context.Context, owner string, gen uint64) error {
	p.publishes.Add(1)
	p.lastOwner = owner
	p.lastGen = gen
	return nil
}

func (p *stubEndpointPublisher) Clear(context.Context, string, uint64) error {
	return nil
}

type fakeDiscoveryResolver struct {
	lookups atomic.Int32
}

func (r *fakeDiscoveryResolver) LookupHost(context.Context, string) ([]string, error) {
	r.lookups.Add(1)
	return []string{"10.0.0.50"}, nil
}

type wp22WorkerInventoryBackend struct {
	inventoryCalls atomic.Int32
}

func (*wp22WorkerInventoryBackend) Run(*TestRunner, *ManagedTest) {}

func (b *wp22WorkerInventoryBackend) SystemInventory(context.Context) []GeneratorInventoryEntry {
	b.inventoryCalls.Add(1)
	return []GeneratorInventoryEntry{{Target: "10.0.0.99:9090", Status: "unreachable"}}
}

func TestWP22DynamicSlotSwitchEndpointHighWaterAndDeadlineRefusal(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp22-switch.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	pub := &stubEndpointPublisher{}
	srv := NewServer(ServerConfig{
		Addr:                    "127.0.0.1:0",
		Store:                   store,
		HAExecutionLeadership:   true,
		ScaleOutEnabled:         true,
		ScaleOutMaxSlots:        2,
		ActiveEndpointPublisher: pub,
	})
	srv.setBoundAddr("127.0.0.1:8080")
	t.Cleanup(func() { srv.leadership.relinquish() })

	// Simulate an instance that previously recorded high generation 50 on slot 1,
	// then later takes slot 0 at lower generation 12: slot 0 EndpointSlice MUST still publish.
	srv.setActiveExecutionEndpointStateForSlot(1, "ctrl/old/1", 50, true)

	srv.leadership.mu.Lock()
	slot1Token := srv.leadership.nextLeaseOwnerIDLocked()
	srv.leadership.mu.Unlock()

	// Now acquire slot 0 and confirm local deadline refuses old slot tokens & publishes slot 0.
	srv.leadership.tick()
	if !srv.leadership.IsLeader() || srv.leadership.slot() != 0 {
		t.Fatalf("expected slot 0 leadership, got leader=%v slot=%d", srv.leadership.IsLeader(), srv.leadership.slot())
	}
	srv.leadership.mu.Lock()
	for srv.leadership.reconciling.Load() {
		srv.leadership.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		srv.leadership.mu.Lock()
	}
	srv.leadership.mu.Unlock()

	srv.publishActiveExecutionEndpoint()
	if pub.publishes.Load() < 1 || pub.lastGen != 1 {
		t.Fatalf("slot 0 EndpointSlice did not publish after slot 1 had higher generation: publishes=%d gen=%d", pub.publishes.Load(), pub.lastGen)
	}
	if _, published := srv.activeExecutionEndpointState(); !published {
		t.Fatalf("expected slot 0 endpoint state to be published despite slot 1 generation=50")
	}
	if _, gen0 := srv.activeExecutionEndpointTermForSlot(0); gen0 != 1 {
		t.Fatalf("slot 0 endpoint term generation = %d, want 1", gen0)
	}
	if _, gen1 := srv.activeExecutionEndpointTermForSlot(1); gen1 != 50 {
		t.Fatalf("slot 1 endpoint term generation = %d, want 50", gen1)
	}
	rem, refused := srv.leadership.localLeaseDeadlineRemaining("controller-execution-slot-1", slot1Token)
	if !refused || rem != storage.SchedulerLeaseTokenRefused {
		t.Fatalf("old slot-1 token after moving to slot 0 = (%v, %v), want refused", rem, refused)
	}
	// Un-installed future attempt must stay (0, false) so DB authoritatively decides.
	remFuture, knownFuture := srv.leadership.localLeaseDeadlineRemaining(storage.ExecutionLeaseName, srv.controllerID+"/"+srv.leadership.processNonce+"/99999")
	if knownFuture || remFuture != 0 {
		t.Fatalf("uninstalled future attempt = (%v, %v), want (0, false)", remFuture, knownFuture)
	}
}

func TestWP22WorkerSlotStartsNoGlobalOrGeneratorLoopsAndReadinessIsRoleAware(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "wp22-worker.db")
	// Hold slot 0 from another controller so our worker takes slot 1.
	now := time.Now().UTC()
	acquired0, err := store.TryAcquireSchedulerLease(storage.ExecutionLeaseName, "other-primary/nonce/1", now, time.Minute)
	if err != nil || !acquired0 {
		t.Fatalf("seed slot 0 holder: acquired=%v err=%v", acquired0, err)
	}

	backend := &wp22WorkerInventoryBackend{}
	pub := &stubEndpointPublisher{}
	srv := NewServer(ServerConfig{
		Addr:                    "127.0.0.1:0",
		Store:                   store,
		HAExecutionLeadership:   true,
		ScaleOutEnabled:         true,
		ScaleOutMaxSlots:        2,
		ActiveEndpointPublisher: pub,
	})
	srv.setBoundAddr("127.0.0.1:8080")
	srv.runner.setExecutionBackend(backend)
	t.Cleanup(func() { srv.leadership.relinquish() })

	resolver := &fakeDiscoveryResolver{}
	discBackend := newDistributedExecutionBackend(nil, time.Second, nil)
	disc := newGeneratorDiscovery(nil, []generatorDiscoverySpec{{Host: "generators.local", Port: "9090"}}, discBackend)
	disc.resolver = resolver
	disc.shouldRun = srv.isPrimaryExecutionLeader
	srv.generatorDiscovery = disc

	// Standby before tick(): readiness must succeed without dialing generator RPCs.
	standbyCheck := srv.generatorRPCReadinessWithBackend(context.Background(), backend)
	if standbyCheck.Status != readinessStatusReady || backend.inventoryCalls.Load() != 0 {
		t.Fatalf("standby readiness = %+v inventoryCalls=%d, want ready & 0 dials", standbyCheck, backend.inventoryCalls.Load())
	}

	// Acquire worker slot 1.
	srv.leadership.tick()
	if !srv.leadership.IsLeader() || srv.leadership.slot() != 1 {
		t.Fatalf("expected worker slot 1, got leader=%v slot=%d", srv.leadership.IsLeader(), srv.leadership.slot())
	}

	// Run acquire + admit checks deterministically.
	srv.recoverExecutionLeadership()
	srv.leadership.reconciling.Store(false)

	// DNS discovery was explicitly gated on primary in this fixture (shouldRun=isPrimary),
	// whereas Phase 3 worker slot 1 refreshes its own slot generator inventory while
	// still never publishing slot-0's EndpointSlice.
	disc.runOnce(context.Background())
	if resolver.lookups.Load() != 0 {
		t.Fatalf("worker ran DNS discovery lookups = %d, want 0", resolver.lookups.Load())
	}
	srv.refreshGeneratorInventory(context.Background())
	if backend.inventoryCalls.Load() != 1 {
		t.Fatalf("worker SystemInventory refresh calls = %d, want 1", backend.inventoryCalls.Load())
	}
	if pub.publishes.Load() != 0 {
		t.Fatalf("worker published slot-0 EndpointSlice (%d times), want 0", pub.publishes.Load())
	}

	// Proxy recorder start must reject worker slot 1 (409 Conflict).
	recReq := httptest.NewRequest(http.MethodPost, "/api/v1/recorder/start", strings.NewReader(`{"name":"Proxy"}`))
	recResp := httptest.NewRecorder()
	srv.handleStartRecording(recResp, recReq)
	if recResp.Code != http.StatusConflict {
		t.Fatalf("proxy recorder start on slot 1 = %d, want 409 Conflict", recResp.Code)
	}

	// Reverse generator gateway must refuse an unauthenticated legacy-path
	// dial on worker slot 1 without upgrading and without revealing a slot:
	// with scale-out on, the slot redirect (409 wrong_execution_slot) is
	// given only after authentication (SO-71).
	srv.executionTargetStore = store
	gwReq := httptest.NewRequest(http.MethodGet, "/api/v1/generator-gateway/connect", nil)
	gwResp := httptest.NewRecorder()
	srv.handleGeneratorGatewayConnect(gwResp, gwReq)
	if gwResp.Code < 400 || gwResp.Code == http.StatusConflict {
		t.Fatalf("generator gateway on slot 1 = %d, want an unauthenticated refusal (4xx, not 409)", gwResp.Code)
	}
	if strings.Contains(gwResp.Body.String(), "execution_slot") {
		t.Fatalf("unauthenticated gateway refusal revealed a slot: %s", gwResp.Body.String())
	}

	// Worker readiness must return ready without calling SystemInventory even when backend is distributed.
	beforeReadiness := backend.inventoryCalls.Load()
	workerCheck := srv.generatorRPCReadinessWithBackend(context.Background(), backend)
	if workerCheck.Status != readinessStatusReady || backend.inventoryCalls.Load() != beforeReadiness {
		t.Fatalf("worker readiness = %+v inventoryCalls=%d (before=%d), want ready & 0 new dials", workerCheck, backend.inventoryCalls.Load(), beforeReadiness)
	}

	// Saturation must NEVER fail /api/v1/system/readiness.
	srv.controllerLoad.mu.Lock()
	srv.controllerLoad.saturated = true
	srv.controllerLoad.mu.Unlock()
	srv.healthSnapshot.Store(&healthCheckSnapshot{})
	readinessReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/readiness", nil)
	readinessResp := httptest.NewRecorder()
	srv.mux.ServeHTTP(readinessResp, readinessReq)
	var full map[string]any
	_ = json.Unmarshal(readinessResp.Body.Bytes(), &full)
	if checks, ok := full["checks"].([]any); ok {
		for _, raw := range checks {
			if c, ok := raw.(map[string]any); ok && c["name"] == "generator_rpc" && c["status"] != readinessStatusReady {
				t.Fatalf("saturated worker generator_rpc check = %+v, want ready", c)
			}
		}
	}

	// Flag off retains maxSlots = 1 (single lease).
	single := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: store, HAExecutionLeadership: true})
	if single.leadership.maxSlots != 1 || single.leadership.effectiveLeaseName() != storage.ExecutionLeaseName {
		t.Fatalf("flag-off leadership = (maxSlots=%d lease=%q), want (1, %q)", single.leadership.maxSlots, single.leadership.effectiveLeaseName(), storage.ExecutionLeaseName)
	}
}
