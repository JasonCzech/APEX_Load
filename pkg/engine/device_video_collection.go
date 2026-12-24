package engine

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceVideoCollections holds the run's waits for the recordings its device
// cloud serves only some time after a session ended
// (protocol.DeviceVideoCollector). A virtual user that is done hands its
// wait over and retires: its slot, its ID and its place in the group are
// free at once. The run ends and is measured without the waits; whoever
// keeps its archive calls MultiGroupEngine.CollectDeviceVideos before it
// closes the archive.
type deviceVideoCollections struct {
	// ctx ends every wait: at an explicit hard stop of the run, or when
	// CollectDeviceVideos gives up.
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	pending int
	idle    chan struct{}
}

// maxDeviceVideoCollections bounds the waits of all this process's runs at
// once: an open workload against a slow cloud must not pile them up. One more
// is counted not_ready at once.
const maxDeviceVideoCollections = 1024

var activeDeviceVideoCollections atomic.Int64

// deviceVideoStopGrace is what a run stopped gracefully leaves the waits.
var deviceVideoStopGrace = 5 * time.Second

type deviceVideoCollectionsKey struct{}

// withDeviceVideoCollections returns ctx carrying the run's collections;
// the run's hard-stop context is made from it. They outlive ctx: only
// follow ties them to the hard stop.
func withDeviceVideoCollections(ctx context.Context) (context.Context, *deviceVideoCollections) {
	collections := &deviceVideoCollections{}
	collections.ctx, collections.cancel = context.WithCancel(context.WithoutCancel(ctx))
	return context.WithValue(ctx, deviceVideoCollectionsKey{}, collections), collections
}

func deviceVideoCollectionsOf(ctx context.Context) *deviceVideoCollections {
	if ctx == nil {
		return nil
	}
	collections, _ := ctx.Value(deviceVideoCollectionsKey{}).(*deviceVideoCollections)
	return collections
}

// follow ends the waits when hardStop is cancelled, until release is called.
func (c *deviceVideoCollections) follow(hardStop context.Context) (release func() bool) {
	return context.AfterFunc(hardStop, c.cancel)
}

// start runs collect in the background.
func (c *deviceVideoCollections) start(collect func(context.Context)) {
	if activeDeviceVideoCollections.Add(1) > maxDeviceVideoCollections {
		activeDeviceVideoCollections.Add(-1)
		expired, cancel := context.WithDeadline(c.ctx, time.Unix(0, 0))
		defer cancel()
		collect(expired)
		return
	}
	c.mu.Lock()
	if c.pending == 0 {
		c.idle = make(chan struct{})
	}
	c.pending++
	c.mu.Unlock()
	go func() {
		defer func() {
			activeDeviceVideoCollections.Add(-1)
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.pending--; c.pending == 0 {
				close(c.idle)
			}
		}()
		collect(c.ctx)
	}()
}

// settled is closed once no wait is left; nil when there is none.
func (c *deviceVideoCollections) settled() <-chan struct{} {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == 0 {
		return nil
	}
	return c.idle
}

// DeviceVideosPending reports whether CollectDeviceVideos would wait.
func (mge *MultiGroupEngine) DeviceVideosPending() bool {
	mge.mu.Lock()
	collections := mge.deviceVideos
	mge.mu.Unlock()
	return collections.settled() != nil
}

// LoadEnded reports whether the run returned its result: what its owner still
// does (CollectDeviceVideos, the archive) is no load.
func (mge *MultiGroupEngine) LoadEnded() bool {
	mge.mu.Lock()
	defer mge.mu.Unlock()
	return mge.loadEnded
}

// CollectDeviceVideos waits, after Run returned, until every device cloud
// recording of the run is fetched or counted as omitted. The archive's owner
// calls it before it closes the archive. Each wait is bounded (minutes);
// ctx's end or Stop ends them at once, and a graceful stop, before or
// during the call, leaves them deviceVideoStopGrace.
func (mge *MultiGroupEngine) CollectDeviceVideos(ctx context.Context) {
	mge.mu.Lock()
	collections := mge.deviceVideos
	if mge.gracefulStopCh == nil {
		mge.gracefulStopCh = make(chan struct{})
	}
	gracefulStop := mge.gracefulStopCh
	mge.mu.Unlock()
	settled := collections.settled()
	if settled == nil {
		return
	}
	select {
	case <-settled:
		return
	case <-ctx.Done():
	case <-gracefulStop:
		grace := time.NewTimer(deviceVideoStopGrace)
		defer grace.Stop()
		select {
		case <-settled:
			return
		case <-ctx.Done():
		case <-grace.C:
		}
	}
	collections.cancel()
	<-settled
}

// collectDeviceVideos starts fetching the recordings of a protocol that
// was torn down. It runs once per virtual user, after the teardown
// released its slot.
func collectDeviceVideos(p any) {
	collector, ok := p.(protocol.DeviceVideoCollector)
	if !ok {
		return
	}
	run, wanted := collector.DeviceVideosWanted()
	if !wanted {
		return
	}
	collect := func(ctx context.Context) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Warn("device cloud videos could not be collected", "panic", recovered)
			}
		}()
		collector.CollectDeviceVideos(ctx)
	}
	if collections := deviceVideoCollectionsOf(run); collections != nil {
		collections.start(collect)
		return
	}
	if run == nil {
		run = context.Background()
	}
	collect(run)
}
