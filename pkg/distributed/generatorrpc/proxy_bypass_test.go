package generatorrpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
)

func TestDialOptionsFromEnvBypassesHTTPProxy(t *testing.T) {
	if os.Getenv("APEXLOAD_GRPC_PROXY_TEST_SUBPROC") == "1" {
		opts, err := DialOptionsFromEnv()
		if err != nil {
			t.Fatalf("DialOptionsFromEnv: %v", err)
		}
		// Dial a non-loopback TEST-NET-1 target so http.ProxyFromEnvironment
		// would definitely send CONNECT if grpc.WithNoProxy() were removed.
		conn, err := grpc.NewClient("192.0.2.1:50051", opts...)
		if err != nil {
			t.Fatalf("grpc.NewClient: %v", err)
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()
		_, _ = NewClient(conn).ClaimExecutionEpoch(ctx, 1, "controller-1", time.Second)
		return
	}

	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		http.Error(w, "proxy should never be contacted", http.StatusBadGateway)
	}))
	defer proxy.Close()

	// Run in a clean subprocess so grpc-go's proxy sync.Once observes the test env.
	cmd := exec.Command(os.Args[0], "-test.run=^TestDialOptionsFromEnvBypassesHTTPProxy$")
	cmd.Env = append(os.Environ(),
		"APEXLOAD_GRPC_PROXY_TEST_SUBPROC=1",
		"APEXLOAD_ENV=development",
		"HTTP_PROXY="+proxy.URL,
		"HTTPS_PROXY="+proxy.URL,
		"http_proxy="+proxy.URL,
		"https_proxy="+proxy.URL,
		"NO_PROXY=",
		"no_proxy=",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\n%s", err, out)
	}
	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("gRPC control-plane dial contacted HTTP proxy %d time(s); WithNoProxy missing", got)
	}
}
