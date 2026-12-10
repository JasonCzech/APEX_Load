package generatorrpc

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

func TestGeneratorClockSampleBoundsSkewUnderAsymmetricDelay(t *testing.T) {
	sent := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		skew, forward, back time.Duration
	}{
		{2 * time.Second, 30 * time.Millisecond, 30 * time.Millisecond},
		{-2 * time.Second, 30 * time.Millisecond, 30 * time.Millisecond},
		{2 * time.Second, 400 * time.Millisecond, 5 * time.Millisecond},
		{-2 * time.Second, 5 * time.Millisecond, 400 * time.Millisecond},
	} {
		// The generator stamps its pong when the ping arrives, on its own clock.
		generatorAt := sent.Add(tc.forward).Add(tc.skew)
		received := sent.Add(tc.forward + tc.back)
		sample, ok := generatorClockSample(sent, received, generatorAt)
		if !ok {
			t.Fatalf("%+v: sample rejected", tc)
		}
		if sample.uncertainty != (tc.forward+tc.back)/2 {
			t.Fatalf("%+v: uncertainty %s", tc, sample.uncertainty)
		}
		if err := sample.offset - tc.skew; err < -sample.uncertainty || err > sample.uncertainty {
			t.Fatalf("%+v: offset %s misses the skew by more than %s", tc, sample.offset, sample.uncertainty)
		}
	}
	if _, ok := generatorClockSample(sent, sent.Add(-time.Millisecond), sent); ok {
		t.Fatal("a reply before the ping was accepted")
	}
}

func TestHeartbeatStreamReportsItsClockSample(t *testing.T) {
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterGeneratorControlServer(server, NewService("generator-clock", 10))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(conn)
	t.Cleanup(func() { _ = client.Close() })
	heartbeat, err := client.OpenHeartbeat(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer heartbeat.CloseSend()
	if _, ok := heartbeat.ClockSample(); ok {
		t.Fatal("a sample was reported before any exchange")
	}
	if err := heartbeat.Send(Heartbeat{GeneratorID: "controller-clock-probe"}); err != nil {
		t.Fatal(err)
	}
	if _, err := heartbeat.Receive(); err != nil {
		t.Fatal(err)
	}
	sample, ok := heartbeat.ClockSample()
	if !ok || sample.RoundTrip < 0 || sample.Uncertainty != sample.RoundTrip/2 || sample.ObservedAt.IsZero() {
		t.Fatalf("sample = %+v ok=%v", sample, ok)
	}
	// Same host, same clock: the offset can only be measurement error.
	if sample.Offset < -sample.Uncertainty-time.Millisecond || sample.Offset > sample.Uncertainty+time.Millisecond {
		t.Fatalf("same-clock offset %s exceeds its uncertainty %s", sample.Offset, sample.Uncertainty)
	}
}

// While a test is assigned, no heartbeat re-anchors the published clock, so
// a wall-clock step between one run's probes cannot move its stamps; an idle
// heartbeat re-anchors it.
func TestHeartbeatHoldsThePublishedClockWhileATestIsAssigned(t *testing.T) {
	previous := generatorPublishedClock
	t.Cleanup(func() { generatorPublishedClock = previous })
	now := time.Now()
	// The wall clock stepped 5 s back since this anchor.
	generatorPublishedClock = &publishedClock{wall: now.Round(0).Add(5 * time.Second), mono: now}
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	service := NewService("generator-clock-hold", 10)
	service.mu.Lock()
	service.assignments["run"] = assignedTest{}
	service.mu.Unlock()
	pb.RegisterGeneratorControlServer(server, service)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(conn)
	t.Cleanup(func() { _ = client.Close() })
	heartbeat, err := client.OpenHeartbeat(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer heartbeat.CloseSend()
	probe := func() time.Duration {
		t.Helper()
		if err := heartbeat.Send(Heartbeat{GeneratorID: "inventory-refresh"}); err != nil {
			t.Fatal(err)
		}
		if _, err := heartbeat.Receive(); err != nil {
			t.Fatal(err)
		}
		sample, ok := heartbeat.ClockSample()
		if !ok {
			t.Fatal("no clock sample")
		}
		return sample.Offset
	}
	if offset := probe(); offset < 4*time.Second || offset > 6*time.Second {
		t.Fatalf("a heartbeat during a run re-anchored the published clock: offset %s", offset)
	}
	service.mu.Lock()
	delete(service.assignments, "run")
	service.mu.Unlock()
	if offset := probe(); offset < -time.Second || offset > time.Second {
		t.Fatalf("an idle heartbeat did not re-anchor: offset %s", offset)
	}
}

type delayedHeartbeatControlServer struct {
	*Service
	exchanges atomic.Int32
	delayFn   func(exchange int32) time.Duration
}

func (s *delayedHeartbeatControlServer) Heartbeat(stream pb.GeneratorControl_HeartbeatServer) error {
	return s.Service.Heartbeat(&delayedHeartbeatStream{
		GeneratorControl_HeartbeatServer: stream,
		parent:                           s,
	})
}

type delayedHeartbeatStream struct {
	pb.GeneratorControl_HeartbeatServer
	parent *delayedHeartbeatControlServer
}

func (s *delayedHeartbeatStream) Recv() (*pb.HeartbeatPing, error) {
	ping, err := s.GeneratorControl_HeartbeatServer.Recv()
	if err == nil && s.parent != nil && s.parent.delayFn != nil {
		exchange := s.parent.exchanges.Add(1)
		if d := s.parent.delayFn(exchange); d > 0 {
			time.Sleep(d)
		}
	}
	return ping, err
}

func dialDelayedClockProbeClient(t *testing.T, svc *delayedHeartbeatControlServer) *Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterGeneratorControlServer(server, svc)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(conn)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestEnsureCoordinatedStartClockEstimateRetriesTransientHighUncertaintySample(t *testing.T) {
	svc := &delayedHeartbeatControlServer{
		Service: NewService("generator-clock-retry", 10),
		delayFn: func(exchange int32) time.Duration {
			if exchange == 1 {
				return 530 * time.Millisecond
			}
			return 0
		},
	}
	client := dialDelayedClockProbeClient(t, svc)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	estimate, err := client.ensureCoordinatedStartClockEstimate(ctx)
	if err != nil {
		t.Fatalf("ensureCoordinatedStartClockEstimate failed after transient RTT spike: %v", err)
	}
	if estimate.uncertainty > coordinatedStartClockEstimateMaxUncertainty {
		t.Fatalf("estimate.uncertainty = %s, want <= %s", estimate.uncertainty, coordinatedStartClockEstimateMaxUncertainty)
	}
	if got := svc.exchanges.Load(); got != 2 {
		t.Fatalf("heartbeat exchanges = %d, want 2", got)
	}
}

func TestEnsureCoordinatedStartClockEstimateFailsClosedWhenAllSamplesExceedUncertainty(t *testing.T) {
	svc := &delayedHeartbeatControlServer{
		Service: NewService("generator-clock-failclosed", 10),
		delayFn: func(int32) time.Duration {
			return 530 * time.Millisecond
		},
	}
	client := dialDelayedClockProbeClient(t, svc)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := client.ensureCoordinatedStartClockEstimate(ctx)
	if err == nil || !strings.Contains(err.Error(), "exceeds 250ms uncertainty") {
		t.Fatalf("ensureCoordinatedStartClockEstimate err = %v, want uncertainty rejection", err)
	}
	if got := svc.exchanges.Load(); got != maxCoordinatedStartClockProbeSamples {
		t.Fatalf("heartbeat exchanges = %d, want %d", got, maxCoordinatedStartClockProbeSamples)
	}
}
