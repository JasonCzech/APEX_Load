package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

type RendezvousCoordinator struct {
	mu       sync.Mutex
	barriers map[string]*rendezvousBarrier
	// limited is set once SetPopulation gave the population.
	limited    bool
	population int
}

type rendezvousBarrier struct {
	generation int
	waiting    int
	// participants is how many the last arrival waits for.
	participants int
	releaseCh    chan struct{}
}

func (b *rendezvousBarrier) release() {
	close(b.releaseCh)
	b.generation++
	b.waiting = 0
	b.releaseCh = make(chan struct{})
}

func NewRendezvousCoordinator() *RendezvousCoordinator {
	return &RendezvousCoordinator{barriers: make(map[string]*rendezvousBarrier)}
}

// SetPopulation says how many VUsers are left that can arrive. No barrier
// waits for more from now on, and one that already has them all opens.
func (rc *RendezvousCoordinator) SetPopulation(population int) {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.limited, rc.population = true, population
	for _, barrier := range rc.barriers {
		if barrier.waiting > 0 && barrier.waiting >= rc.neededLocked(barrier.participants) {
			barrier.release()
		}
	}
}

func (rc *RendezvousCoordinator) neededLocked(participants int) int {
	if rc.limited {
		return min(participants, rc.population)
	}
	return participants
}

func (rc *RendezvousCoordinator) Wait(ctx context.Context, key string, participants int, timeout time.Duration) error {
	if rc == nil || participants <= 1 {
		return nil
	}
	key = strings.TrimSpace(key)
	if key == "" {
		key = "default"
	}

	rc.mu.Lock()
	barrier := rc.barriers[key]
	if barrier == nil {
		barrier = &rendezvousBarrier{releaseCh: make(chan struct{})}
		rc.barriers[key] = barrier
	}
	generation := barrier.generation
	releaseCh := barrier.releaseCh
	barrier.waiting++
	barrier.participants = participants
	if barrier.waiting >= rc.neededLocked(participants) {
		barrier.release()
		rc.mu.Unlock()
		return nil
	}
	rc.mu.Unlock()

	waitCtx := ctx
	cancel := func() {}
	if timeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	select {
	case <-releaseCh:
		return nil
	case <-waitCtx.Done():
		rc.mu.Lock()
		barrier = rc.barriers[key]
		if barrier == nil || barrier.generation != generation {
			rc.mu.Unlock()
			return nil
		}
		if barrier.waiting > 0 {
			barrier.waiting--
		}
		if barrier.waiting == 0 {
			delete(rc.barriers, key)
		}
		rc.mu.Unlock()
		return fmt.Errorf("rendezvous %q wait failed: %w", key, waitCtx.Err())
	}
}
