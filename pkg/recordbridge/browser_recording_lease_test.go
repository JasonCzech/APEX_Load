package recordbridge

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	recbrowser "github.com/jasonczech/apexload/pkg/recorder/browser"
)

type stubSessionLease struct {
	mu             sync.Mutex
	done           chan struct{}
	failErr        error
	expired        bool
	retainCalls    int
	retainTTLs     []time.Duration
	retainErr      error
	releaseRetainN int
	releaseAllN    int
}

func newStubSessionLease() *stubSessionLease {
	return &stubSessionLease{done: make(chan struct{})}
}

func (l *stubSessionLease) Done() <-chan struct{} {
	return l.done
}

func (l *stubSessionLease) Fail(err error) {
	l.mu.Lock()
	if l.failErr == nil {
		if err == nil {
			err = errors.New("lease lost")
		}
		l.failErr = err
		close(l.done)
	}
	l.mu.Unlock()
}

func (l *stubSessionLease) FailureOrExpired(_ time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failErr != nil {
		return l.failErr
	}
	if l.expired {
		return errors.New("lease expired")
	}
	return nil
}

func (l *stubSessionLease) RetainForTerminal(ttl time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.retainCalls++
	l.retainTTLs = append(l.retainTTLs, ttl)
	return l.retainErr
}

func (l *stubSessionLease) ReleaseRetainedID() {
	l.mu.Lock()
	l.releaseRetainN++
	l.mu.Unlock()
}

func (l *stubSessionLease) ReleaseAll() {
	l.mu.Lock()
	l.releaseAllN++
	l.mu.Unlock()
}

func TestBrowserRecordingManagerSessionLeaseLifecycle(t *testing.T) {
	hub := newTestEventSink()
	manager := NewBrowserRecordingManager(hub)
	defer manager.Close()

	// 1. Reserver failure aborts Start without leaving a live recording or active slot behind.
	wantErr := errors.New("project capacity exhausted")
	manager.SetSessionIDReserver(func(ctx context.Context, requested, projectID string) (string, func(), SessionLease, error) {
		return "", nil, nil, wantErr
	})
	fake := newFakeBrowserRecorder(nil)
	fake.install(manager)
	if _, err := manager.Start(BrowserRecordingStartRequest{
		Name:      "Rejected Lease",
		StartURL:  "https://example.test/login",
		ProjectID: "proj-lease",
	}); !errors.Is(err, wantErr) {
		t.Fatalf("Start with failing reserver = %v, want %v", err, wantErr)
	}
	if got := manager.ActiveSessionCount(); got != 0 {
		t.Fatalf("ActiveSessionCount after failed reserve = %d, want 0", got)
	}

	// 2. Start acquires durable session lease, Stop transitions to retained, Delete releases retained ID.
	lease1 := newStubSessionLease()
	var (
		reservedProject string
		release1Count   int
		mu              sync.Mutex
	)
	execCtx, cancelExec := context.WithCancel(context.Background())
	defer cancelExec()

	manager.SetSessionIDReserver(func(ctx context.Context, requested, projectID string) (string, func(), SessionLease, error) {
		mu.Lock()
		reservedProject = projectID
		mu.Unlock()
		if ctx.Err() != nil {
			t.Fatalf("expected non-canceled execution context, got %v", ctx.Err())
		}
		return "rec-lease-1", func() {
			mu.Lock()
			release1Count++
			mu.Unlock()
		}, lease1, nil
	})
	fake = newFakeBrowserRecorder(&recbrowser.Session{ID: "rec_backend_1", StartedAt: time.Now()})
	fake.install(manager)

	started, err := manager.Start(BrowserRecordingStartRequest{
		Name:             "Leased Recording",
		StartURL:         "https://example.test/app",
		ProjectID:        "proj-lease",
		ExecutionContext: execCtx,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if started.ID != "rec-lease-1" {
		t.Fatalf("started ID = %q, want rec-lease-1", started.ID)
	}
	mu.Lock()
	gotProject := reservedProject
	mu.Unlock()
	if gotProject != "proj-lease" {
		t.Fatalf("reserved project = %q, want proj-lease", gotProject)
	}

	if _, ok := manager.Stop("rec-lease-1"); !ok {
		t.Fatal("Stop returned ok=false")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := manager.Get("rec-lease-1")
		if ok && snap.Status == BrowserRecordingStopped {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	lease1.mu.Lock()
	retainCalls := lease1.retainCalls
	lease1.mu.Unlock()
	if retainCalls != 1 {
		t.Fatalf("RetainForTerminal calls after Stop = %d, want 1", retainCalls)
	}

	if _, ok, err := manager.Delete("rec-lease-1"); !ok || err != nil {
		t.Fatalf("Delete retained session: ok=%v err=%v", ok, err)
	}
	lease1.mu.Lock()
	releaseRetainN := lease1.releaseRetainN
	lease1.mu.Unlock()
	if releaseRetainN != 1 {
		t.Fatalf("ReleaseRetainedID calls after Delete = %d, want 1", releaseRetainN)
	}

	// 3. PruneExpired also releases retained lease IDs on expired terminal recordings.
	lease2 := newStubSessionLease()
	manager.SetSessionIDReserver(func(ctx context.Context, requested, projectID string) (string, func(), SessionLease, error) {
		return "rec-lease-2", func() {}, lease2, nil
	})
	fake2 := newFakeBrowserRecorder(&recbrowser.Session{ID: "rec_backend_2", StartedAt: time.Now()})
	fake2.install(manager)
	if _, err := manager.Start(BrowserRecordingStartRequest{
		Name:      "Pruned Recording",
		StartURL:  "https://example.test/prune",
		ProjectID: "proj-lease",
	}); err != nil {
		t.Fatalf("Start rec-lease-2: %v", err)
	}
	if _, ok := manager.Stop("rec-lease-2"); !ok {
		t.Fatal("Stop rec-lease-2 returned ok=false")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := manager.Get("rec-lease-2")
		if ok && snap.Status == BrowserRecordingStopped {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pruned := manager.PruneExpired(time.Now().Add(DefaultBrowserRecordingRetention + time.Minute))
	if pruned != 1 {
		t.Fatalf("PruneExpired = %d, want 1", pruned)
	}
	lease2.mu.Lock()
	pruneRetainRel := lease2.releaseRetainN
	lease2.mu.Unlock()
	if pruneRetainRel != 1 {
		t.Fatalf("ReleaseRetainedID calls after PruneExpired = %d, want 1", pruneRetainRel)
	}

	// 4. Live lease loss (Done closed) stops active recording, marks Failed, and calls ReleaseAll.
	lease3 := newStubSessionLease()
	var release3Count int
	manager.SetSessionIDReserver(func(ctx context.Context, requested, projectID string) (string, func(), SessionLease, error) {
		return "rec-lease-3", func() {
			mu.Lock()
			release3Count++
			mu.Unlock()
		}, lease3, nil
	})
	fake3 := newFakeBrowserRecorder(&recbrowser.Session{ID: "rec_backend_3", StartedAt: time.Now()})
	fake3.install(manager)
	if _, err := manager.Start(BrowserRecordingStartRequest{
		Name:      "Fenced Recording",
		StartURL:  "https://example.test/fenced",
		ProjectID: "proj-lease",
	}); err != nil {
		t.Fatalf("Start rec-lease-3: %v", err)
	}
	lease3.Fail(errors.New("worker lease lost"))

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := manager.Get("rec-lease-3")
		if ok && snap.Status == BrowserRecordingFailed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap3, ok := manager.Get("rec-lease-3")
	if !ok || snap3.Status != BrowserRecordingFailed {
		t.Fatalf("rec-lease-3 after lease loss = (%v, %+v), want Failed", ok, snap3)
	}
	if manager.ActiveSessionCount() != 0 {
		t.Fatalf("ActiveSessionCount after lease loss = %d, want 0", manager.ActiveSessionCount())
	}
	lease3.mu.Lock()
	relAll := lease3.releaseAllN
	lease3.mu.Unlock()
	mu.Lock()
	rel1 := release1Count
	rel3 := release3Count
	mu.Unlock()
	if relAll != 1 || rel3 == 0 || rel1 == 0 {
		t.Fatalf("expected release cleanup: releaseAll=%d rel1=%d rel3=%d", relAll, rel1, rel3)
	}
}
