package api

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func TestBrowserClockTrackerInitAndCloneRaceSafe(t *testing.T) {
	tr := &TestRunner{}
	test := &ManagedTest{ID: "browser-clock-race-test"}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tr.mu.Lock()
	rollback := test.prepareDistributedRuntimeState(
		nil,
		"gen-1:50051",
		nil,
		nil,
		nil,
		ctx,
		cancel,
		time.Now(),
	)
	tracker := test.browserClockTracker
	tr.mu.Unlock()
	if tracker == nil {
		t.Fatal("expected prepareDistributedRuntimeState to initialize browserClockTracker")
	}

	now := time.Now()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			tr.mu.RLock()
			cloned := cloneManagedTestFieldsLocked(test)
			tr.mu.RUnlock()
			if cloned.browserClockTracker != nil {
				t.Errorf("expected cloned.browserClockTracker to be nil")
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := int64(0); i < 50; i++ {
			test.recordBrowserClockBrackets([]generatorrpc.ObservedBrowserClockBracket{
				{
					TestID:     test.ID,
					SentAt:     now.Add(time.Duration(i) * time.Millisecond),
					ReceivedAt: now.Add(time.Duration(i)*time.Millisecond + 2*time.Millisecond),
					Sample: protocol.BrowserClockBracketSample{
						Authority: tracker.authority,
						OwnerID:   "gen-1",
						MonoNS:    1000 + i,
					},
				},
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = test.browserDistributedClockEnvelope()
		}
	}()
	wg.Wait()

	env := test.browserDistributedClockEnvelope()
	if env == nil || len(env.Owners["gen-1"]) == 0 {
		t.Fatalf("expected recorded browser clock envelope, got %+v", env)
	}

	tr.mu.Lock()
	rollback.restore(test)
	tr.mu.Unlock()
	if test.browserClockTracker != nil {
		t.Fatalf("expected rollback.restore to restore prior nil browserClockTracker")
	}
}
