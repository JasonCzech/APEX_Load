package generatorrpc

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestDialOptionsFromEnvBypassesHTTPProxy(t *testing.T) {
	const modeEnv = "APEXLOAD_GRPC_PROXY_TEST_SUBPROC"
	if mode := os.Getenv(modeEnv); mode != "" {
		opts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
		if mode == "control-plane" {
			var err error
			if opts, err = DialOptionsFromEnv(); err != nil {
				t.Fatalf("DialOptionsFromEnv: %v", err)
			}
		}
		// A non-loopback TEST-NET-1 target: Go never proxies loopback targets.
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

	for _, tc := range []struct {
		mode      string
		wantProxy bool
	}{
		{"control-plane", false},
		// The control: an ordinary client in the same environment does reach the
		// proxy, so zero hits above means the bypass works.
		{"default-options", true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			proxy := netpolicytest.NewProxy(t)
			// A clean process, so grpc-go reads this proxy environment.
			cmd := exec.Command(os.Args[0], "-test.run=^TestDialOptionsFromEnvBypassesHTTPProxy$")
			cmd.Env = append(os.Environ(),
				modeEnv+"="+tc.mode,
				"APEXLOAD_ENV=development",
				"HTTP_PROXY="+proxy.URL, "HTTPS_PROXY="+proxy.URL,
				"http_proxy="+proxy.URL, "https_proxy="+proxy.URL,
				"NO_PROXY=", "no_proxy=",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("subprocess failed: %v\n%s", err, out)
			}
			if got := proxy.Hits("192.0.2.1") > 0; got != tc.wantProxy {
				t.Fatalf("reached the proxy = %v, want %v", got, tc.wantProxy)
			}
		})
	}
}
