package engine

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// cloudVideoProtocol is a device cloud's protocol whose recordings are not
// ready until released, or until the run is stopped hard.
type cloudVideoProtocol struct {
	hardStop context.Context
}

var cloudVideos struct {
	mu                 sync.Mutex
	release            chan struct{}
	waiting, collected atomic.Int64
	stopped            atomic.Int64
	executed           atomic.Int64
}

func (*cloudVideoProtocol) Name() string                               { return "cloud-video-test" }
func (*cloudVideoProtocol) Init(context.Context, map[string]any) error { return nil }
func (*cloudVideoProtocol) Teardown(context.Context) error             { return nil }
func (*cloudVideoProtocol) HealthCheck(context.Context) error          { return nil }
func (*cloudVideoProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	cloudVideos.executed.Add(1)
	time.Sleep(5 * time.Millisecond)
	return &protocol.Result{ActionName: action.Name, Success: true, Duration: time.Millisecond}, nil
}
func (*cloudVideoProtocol) BindDeviceEvidence(*protocol.DeviceEvidenceShare, protocol.DeviceArtifactHandoff) {
}
func (p *cloudVideoProtocol) BindRunHardStop(ctx context.Context) { p.hardStop = ctx }

// DeviceVideosWanted follows the Appium observer: a session that was never
// handed to its virtual user kept no evidence, so it has no video to wait for.
func (p *cloudVideoProtocol) DeviceVideosWanted() (context.Context, bool) {
	return p.hardStop, p.hardStop != nil
}
func (*cloudVideoProtocol) AdoptDeviceVideos(from protocol.DeviceVideoCollector) {}
func (p *cloudVideoProtocol) CollectDeviceVideos(ctx context.Context) {
	cloudVideos.mu.Lock()
	release := cloudVideos.release
	cloudVideos.mu.Unlock()
	cloudVideos.waiting.Add(1)
	select {
	case <-release:
	case <-ctx.Done():
		cloudVideos.stopped.Add(1)
	}
	cloudVideos.collected.Add(1)
}

func init() {
	protocol.Register("cloud-video-test", func() protocol.Protocol { return &cloudVideoProtocol{} })
}

func resetCloudVideos() chan struct{} {
	release := make(chan struct{})
	cloudVideos.mu.Lock()
	cloudVideos.release = release
	cloudVideos.mu.Unlock()
	cloudVideos.waiting.Store(0)
	cloudVideos.collected.Store(0)
	cloudVideos.stopped.Store(0)
	cloudVideos.executed.Store(0)
	return release
}

func waitForCloudVideos(t *testing.T, count int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for cloudVideos.waiting.Load() < count {
		if time.Now().After(deadline) {
			t.Fatalf("%d virtual users wait for their videos, want %d", cloudVideos.waiting.Load(), count)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func cloudVideoScript() *dsl.Script {
	return &dsl.Script{Name: "script", Protocol: "cloud-video-test", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
}

// A virtual user whose device cloud video is not ready is retired: neither a
// scale-up nor the end of the run waits for it. The archive's owner does,
// after Run returned and even though the run's context is done by then.
func TestDeviceCloudVideosHoldNeitherScaleUpNorRun(t *testing.T) {
	release := resetCloudVideos()
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups:   []GroupConfig{{Name: "group", Script: cloudVideoScript(), VUsers: 2}},
		Duration: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := mge.Run(ctx)
		done <- runErr
	}()
	<-mge.Ready()
	waitForActiveVUsers(t, mge, 2)
	if err := scaleAfterInitialRamp(t, mge, "group", 1); err != nil {
		t.Fatal(err)
	}
	waitForCloudVideos(t, 1)
	started := time.Now()
	if err := mge.ScaleVUsers("group", 2); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("the scale-up took %s", took)
	}
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatal(runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run waited for the videos")
	}
	cancel()
	waitForCloudVideos(t, 3)
	if !mge.DeviceVideosPending() || cloudVideos.collected.Load() != 0 {
		t.Fatalf("pending %v, %d collected", mge.DeviceVideosPending(), cloudVideos.collected.Load())
	}
	time.AfterFunc(50*time.Millisecond, func() { close(release) })
	mge.CollectDeviceVideos(context.Background())
	if mge.DeviceVideosPending() || cloudVideos.collected.Load() != 3 || cloudVideos.stopped.Load() != 0 {
		t.Fatalf("%d collected, %d stopped", cloudVideos.collected.Load(), cloudVideos.stopped.Load())
	}
	mge.CollectDeviceVideos(context.Background())
}

// Each way a run is stopped ends the wait: a hard stop or the caller at
// once, a graceful stop after a moment, before the call or during it.
func TestStoppingARunEndsItsVideoWait(t *testing.T) {
	previous := deviceVideoStopGrace
	deviceVideoStopGrace = 100 * time.Millisecond
	t.Cleanup(func() { deviceVideoStopGrace = previous })
	for name, stop := range map[string]func(*MultiGroupEngine, context.CancelFunc){
		"hard":     func(mge *MultiGroupEngine, _ context.CancelFunc) { mge.Stop() },
		"graceful": func(mge *MultiGroupEngine, _ context.CancelFunc) { mge.GracefulStop() },
		"caller":   func(_ *MultiGroupEngine, cancel context.CancelFunc) { cancel() },
	} {
		for _, during := range []bool{false, true} {
			resetCloudVideos()
			mge, err := NewMultiGroup(MultiGroupConfig{
				Groups:   []GroupConfig{{Name: "group", Script: cloudVideoScript(), VUsers: 1}},
				Duration: 100 * time.Millisecond,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mge.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			waitForCloudVideos(t, 1)
			ctx, cancel := context.WithCancel(context.Background())
			if during {
				time.AfterFunc(50*time.Millisecond, func() { stop(mge, cancel) })
			} else {
				stop(mge, cancel)
			}
			started := time.Now()
			mge.CollectDeviceVideos(ctx)
			cancel()
			if took := time.Since(started); took > 3*time.Second || cloudVideos.stopped.Load() != 1 {
				t.Fatalf("%s, during %v: took %s, %d stopped", name, during, took, cloudVideos.stopped.Load())
			}
		}
	}
	// A run stopped hard while its load runs leaves nothing to wait for.
	resetCloudVideos()
	mge, err := NewMultiGroup(MultiGroupConfig{
		Groups:   []GroupConfig{{Name: "group", Script: cloudVideoScript(), VUsers: 1}},
		Duration: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_, _ = mge.Run(context.Background())
		close(done)
	}()
	<-mge.Ready()
	// Only a virtual user that ran has a video; an active one may not have
	// started yet.
	for deadline := time.Now().Add(10 * time.Second); cloudVideos.executed.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the virtual user ran no step")
		}
	}
	mge.Stop()
	<-done
	mge.CollectDeviceVideos(context.Background())
	if cloudVideos.waiting.Load() != 1 || cloudVideos.stopped.Load() != 1 {
		t.Fatalf("%d of %d waits were stopped", cloudVideos.stopped.Load(), cloudVideos.waiting.Load())
	}
}

// Past the bound a virtual user's videos are counted at once instead of
// piling up.
func TestDeviceVideoCollectionsAreBounded(t *testing.T) {
	_, collections := withDeviceVideoCollections(context.Background())
	for range maxDeviceVideoCollections {
		collections.start(func(ctx context.Context) { <-ctx.Done() })
	}
	var over error
	collections.start(func(ctx context.Context) { over = ctx.Err() })
	if !errors.Is(over, context.DeadlineExceeded) {
		t.Fatalf("one more waits with %v", over)
	}
	settled := collections.settled()
	collections.cancel()
	<-settled
	if collections.settled() != nil {
		t.Fatal("still pending")
	}
}
