package http

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestParseNetworkSimulationProfile_PresetWithJitterAndLoss(t *testing.T) {
	profile := parseNetworkSimulationProfile(map[string]any{
		"web_network_simulation_mode":            "preset",
		"web_network_simulation_preset":          "dsl",
		"web_network_simulation_jitter_ms":       float64(12),
		"web_network_simulation_packet_loss_pct": 1.5,
	})

	if profile.latency != 50*time.Millisecond {
		t.Fatalf("latency = %v, want 50ms", profile.latency)
	}
	if profile.downloadBytesPS != 196608 || profile.uploadBytesPS != 196608 {
		t.Fatalf("download/upload bytes per second = %d/%d, want 196608 both ways", profile.downloadBytesPS, profile.uploadBytesPS)
	}
	if profile.jitter != 12*time.Millisecond {
		t.Fatalf("jitter = %v, want 12ms", profile.jitter)
	}
	if profile.packetLossPct != 1.5 {
		t.Fatalf("packetLossPct = %v, want 1.5", profile.packetLossPct)
	}
}

func TestNetworkSimulationProfile_CustomDelayAccounting(t *testing.T) {
	profile := networkSimulationProfile{
		latency:         40 * time.Millisecond,
		jitter:          10 * time.Millisecond,
		downloadBytesPS: 1000,
		uploadBytesPS:   1000,
		packetLossPct:   100,
		randFloat64:     func() float64 { return 0.5 },
	}

	if got := roundDurationToMillis(profile.jitterAndLossDelay()); got != 130*time.Millisecond {
		t.Fatalf("jitter/loss delay = %v, want 130ms", got)
	}
	if got := roundDurationToMillis(bandwidthDelay(500, profile.uploadBytesPS)); got != 500*time.Millisecond {
		t.Fatalf("bandwidth delay = %v, want 500ms", got)
	}
}

func TestShapedDialContextWrapsConnection(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	var sleeps []time.Duration
	dialContext := newShapedDialContext(
		func(context.Context, string, string) (net.Conn, error) {
			return clientConn, nil
		},
		networkSimulationProfile{
			latency:         20 * time.Millisecond,
			downloadBytesPS: 1000,
			uploadBytesPS:   1000,
			sleep: func(delay time.Duration) {
				sleeps = append(sleeps, roundDurationToMillis(delay))
			},
			randFloat64: func() float64 { return 1 },
		},
	)

	conn, err := dialContext(context.Background(), "tcp", "example.test:443")
	if err != nil {
		t.Fatalf("dialContext returned error: %v", err)
	}
	defer conn.Close()

	go func() {
		_, _ = io.Copy(io.Discard, serverConn)
	}()

	if _, err := conn.Write([]byte("payload")); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}

	if len(sleeps) != 2 {
		t.Fatalf("sleep calls = %d, want 2", len(sleeps))
	}
	if sleeps[0] != 20*time.Millisecond {
		t.Fatalf("first sleep = %v, want 20ms", sleeps[0])
	}
	if sleeps[1] != 7*time.Millisecond {
		t.Fatalf("second sleep = %v, want 7ms", sleeps[1])
	}
}

func TestShapedConnectionAmortizesLatencyPerDirection(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	var sleeps []time.Duration
	conn := &shapedConn{
		Conn: clientConn,
		profile: networkSimulationProfile{
			latency:         20 * time.Millisecond,
			downloadBytesPS: 1000,
			uploadBytesPS:   1000,
			sleep: func(delay time.Duration) {
				sleeps = append(sleeps, roundDurationToMillis(delay))
			},
			randFloat64: func() float64 { return 0 },
		},
	}
	defer conn.Close()

	go func() {
		_, _ = io.Copy(io.Discard, serverConn)
	}()

	if _, err := conn.Write([]byte("abcd")); err != nil {
		t.Fatalf("first Write returned error: %v", err)
	}
	if _, err := conn.Write([]byte("efgh")); err != nil {
		t.Fatalf("second Write returned error: %v", err)
	}

	if len(sleeps) != 3 {
		t.Fatalf("sleep calls = %d, want latency once plus two bandwidth delays", len(sleeps))
	}
	if sleeps[0] != 20*time.Millisecond {
		t.Fatalf("first sleep = %v, want one latency delay", sleeps[0])
	}
	if sleeps[1] != 4*time.Millisecond || sleeps[2] != 4*time.Millisecond {
		t.Fatalf("bandwidth sleeps = %v/%v, want 4ms per 4-byte chunk", sleeps[1], sleeps[2])
	}
}

func TestShapedConnectionReAppliesLatencyPerKeepAliveRequest(t *testing.T) {
	// Regression guard: on a reused (keep-alive) connection, every request must
	// incur the simulated latency again, not just the first. A request is a
	// write; the response is a read; the following write is a new request.
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	var sleeps []time.Duration
	conn := &shapedConn{
		Conn: clientConn,
		profile: networkSimulationProfile{
			latency: 30 * time.Millisecond,
			sleep: func(delay time.Duration) {
				sleeps = append(sleeps, roundDurationToMillis(delay))
			},
			randFloat64: func() float64 { return 0 },
		},
	}
	defer conn.Close()

	go func() {
		// Echo one response byte for each request so the client can Read.
		buf := make([]byte, 1)
		for {
			if _, err := serverConn.Read(buf); err != nil {
				return
			}
			if _, err := serverConn.Write([]byte("R")); err != nil {
				return
			}
		}
	}()

	readOne := func() {
		buf := make([]byte, 1)
		if _, err := conn.Read(buf); err != nil {
			t.Fatalf("Read returned error: %v", err)
		}
	}

	// Request 1: write (latency) + read response (latency).
	if _, err := conn.Write([]byte("a")); err != nil {
		t.Fatalf("Write 1 returned error: %v", err)
	}
	readOne()
	// Request 2 on the same connection: must pay latency again on both directions.
	if _, err := conn.Write([]byte("b")); err != nil {
		t.Fatalf("Write 2 returned error: %v", err)
	}
	readOne()

	// Two requests, each paying latency on write and on read = 4 latency sleeps.
	// Bandwidth is unset, so latency sleeps are the only sleeps recorded.
	if len(sleeps) != 4 {
		t.Fatalf("latency sleeps = %d (%v), want 4 (once per direction per request)", len(sleeps), sleeps)
	}
	for i, s := range sleeps {
		if s != 30*time.Millisecond {
			t.Fatalf("sleep[%d] = %v, want 30ms latency", i, s)
		}
	}
}

func TestShapedConnectionCloseInterruptsProductionDelay(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	conn := &shapedConn{
		Conn:   clientConn,
		closed: make(chan struct{}),
		profile: networkSimulationProfile{
			latency: time.Hour,
		},
	}
	done := make(chan error, 1)
	go func() {
		_, err := conn.Write([]byte("request"))
		done <- err
	}()
	time.Sleep(10 * time.Millisecond)
	_ = conn.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("shaped write succeeded after connection close")
		}
	case <-time.After(time.Second):
		t.Fatal("connection close did not interrupt simulated latency")
	}
}

func TestShapedConnDirectionalBandwidth(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	var sleeps []time.Duration
	conn := &shapedConn{
		Conn: clientConn,
		profile: networkSimulationProfile{
			downloadBytesPS: 2000,
			uploadBytesPS:   500,
			sleep: func(delay time.Duration) {
				sleeps = append(sleeps, roundDurationToMillis(delay))
			},
			randFloat64: func() float64 { return 0 },
		},
		closed: make(chan struct{}),
	}
	defer conn.Close()

	go func() {
		buf := make([]byte, 1000)
		_, _ = io.ReadFull(serverConn, buf)
		_, _ = serverConn.Write(buf)
	}()

	if _, err := conn.Write(make([]byte, 1000)); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if _, err := io.ReadFull(conn, make([]byte, 1000)); err != nil {
		t.Fatalf("Read returned error: %v", err)
	}
	var upload, download time.Duration
	for index, delay := range sleeps {
		if index == 0 {
			upload = delay
			continue
		}
		download += delay
	}
	if upload != 2*time.Second {
		t.Fatalf("upload of 1000 bytes at 500 B/s waited %v, want 2s (sleeps %v)", upload, sleeps)
	}
	if download != 500*time.Millisecond {
		t.Fatalf("download of 1000 bytes at 2000 B/s waited %v, want 500ms (sleeps %v)", download, sleeps)
	}
}

func TestParseNetworkSimulationProfileDirectionOverridesBandwidth(t *testing.T) {
	for _, tc := range []struct {
		name             string
		config           map[string]any
		wantDown, wantUp int
	}{
		{"shared only", map[string]any{"web_network_simulation_mode": "custom", "web_network_simulation_bandwidth_kbps": float64(800)}, 102400, 102400},
		{"upload only inherits download", map[string]any{"web_network_simulation_mode": "custom", "web_network_simulation_bandwidth_kbps": float64(800), "web_network_simulation_upload_kbps": float64(80)}, 102400, 10240},
		{"download only inherits upload", map[string]any{"web_network_simulation_mode": "custom", "web_network_simulation_bandwidth_kbps": float64(800), "web_network_simulation_download_kbps": float64(1600)}, 204800, 102400},
		{"directions without shared", map[string]any{"web_network_simulation_mode": "custom", "web_network_simulation_download_kbps": float64(1600)}, 204800, 0},
		{"3g preset is asymmetric", map[string]any{"web_network_simulation_mode": "preset", "web_network_simulation_preset": "3g"}, 204800, 98304},
		{"preset ignores explicit rates", map[string]any{"web_network_simulation_mode": "preset", "web_network_simulation_preset": "3g", "web_network_simulation_download_kbps": float64(64)}, 204800, 98304},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := parseNetworkSimulationProfile(tc.config)
			if profile.downloadBytesPS != tc.wantDown || profile.uploadBytesPS != tc.wantUp {
				t.Fatalf("download/upload bytes per second = %d/%d, want %d/%d", profile.downloadBytesPS, profile.uploadBytesPS, tc.wantDown, tc.wantUp)
			}
		})
	}
}

func TestStreamingAdaptiveBandwidthFollowsDownloadRate(t *testing.T) {
	profile := parseStreamingProfile(map[string]any{
		"web_streaming_mode":            "adaptive",
		"web_network_simulation_mode":   "preset",
		"web_network_simulation_preset": "5g_sub6",
	})
	if profile.adaptiveBandwidthKbps != 100000 {
		t.Fatalf("adaptive bandwidth = %d kbps, want the 5g_sub6 download rate 100000", profile.adaptiveBandwidthKbps)
	}
}
