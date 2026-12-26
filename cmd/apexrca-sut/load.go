package main

import (
	"math"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

// gcRoom is what the heap may grow over the retained part before the collector
// must run.
const gcRoom = 16 << 20

// background is the work that takes a process's CPU or keeps its collector busy.
type background struct {
	mu               sync.Mutex
	end              chan struct{}
	done             sync.WaitGroup
	cpu, live, churn int
}

// node is garbage the collector has to follow a pointer to see.
type node struct {
	next *node
	_    [112]byte
}

// nodeBytes is what the allocator gives a node: its size class, not its size.
const nodeBytes = 128

// run replaces the work under way. The collector's works needs both of its
// settings.
func (b *background) run(cpu, liveMiB, churnMiB int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cpu == b.cpu && liveMiB == b.live && churnMiB == b.churn {
		return
	}
	b.halt()
	b.cpu, b.live, b.churn = cpu, liveMiB, churnMiB
	b.end = make(chan struct{})
	for range cpu {
		b.done.Add(1)
		go b.burn(b.end)
	}
	if liveMiB > 0 && churnMiB > 0 {
		debug.SetMemoryLimit(int64(liveMiB)<<20 + gcRoom)
		b.done.Add(1)
		go b.collect(b.end, liveMiB, churnMiB)
	}
}

func (b *background) stop() { b.run(0, 0, 0) }

func (b *background) halt() {
	if b.end == nil {
		return
	}
	close(b.end)
	b.done.Wait()
	b.end = nil
	debug.SetMemoryLimit(math.MaxInt64)
	if b.live > 0 {
		debug.FreeOSMemory()
	}
}

func (b *background) burn(end chan struct{}) {
	defer b.done.Done()
	x := uint64(1)
	for {
		select {
		case <-end:
			runtime.KeepAlive(x)
			return
		default:
			for range 1 << 16 {
				x = x*6364136223846793005 + 1
			}
		}
	}
}

func (b *background) collect(end chan struct{}, liveMiB, churnMiB int) {
	defer b.done.Done()
	var live *node
	for range liveMiB << 20 / nodeBytes {
		live = &node{next: live}
	}
	const ticks = 50
	tick := time.NewTicker(time.Second / ticks)
	defer tick.Stop()
	var garbage *node
	for {
		select {
		case <-end:
			runtime.KeepAlive(live)
			runtime.KeepAlive(garbage)
			return
		case <-tick.C:
			garbage = nil
			for range churnMiB << 20 / nodeBytes / ticks {
				garbage = &node{next: garbage}
			}
		}
	}
}
