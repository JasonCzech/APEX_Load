package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy"
	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
)

func TestReverseConnectorConfigRequiresSecureProductionEnrollment(t *testing.T) {
	base := reverseConnectorConfig{
		URL: "https://controller.example", GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32), Production: true,
	}
	if err := base.validate(); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	insecure := base
	insecure.URL = "http://controller.example"
	if err := insecure.validate(); err == nil {
		t.Fatal("production HTTP controller URL was accepted")
	}
	burst := base
	burst.Lifecycle = "burst"
	if err := burst.validate(); err == nil {
		t.Fatal("burst config without launch nonce was accepted")
	}
}

func TestReverseConnectorBuildsGatewayURL(t *testing.T) {
	config := reverseConnectorConfig{URL: "https://controller.example/base/?old=true"}
	if got, want := config.websocketURL(), "wss://controller.example/base/api/v1/generator-gateway/connect"; got != want {
		t.Fatalf("websocketURL = %q, want %q", got, want)
	}
	slot2 := 2
	slotConfig := reverseConnectorConfig{URL: "https://controller.example/base", ExecutionSlot: &slot2}
	if got, want := slotConfig.websocketURL(), "wss://controller.example/base/api/v1/generator-gateway/slots/2/connect"; got != want {
		t.Fatalf("slot2 websocketURL = %q, want %q", got, want)
	}
	slot0 := 0
	if got, want := slotConfig.websocketURLForSlot(&slot0), "wss://controller.example/base/api/v1/generator-gateway/connect"; got != want {
		t.Fatalf("slot0 websocketURLForSlot = %q, want %q", got, want)
	}
}

func TestReverseEnrollmentRejectionIsPermanent(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusUnauthorized:        true,
		http.StatusForbidden:           true,
		http.StatusBadRequest:          true,
		http.StatusConflict:            true,
		http.StatusTooManyRequests:     false,
		http.StatusRequestTimeout:      false,
		http.StatusServiceUnavailable:  false,
		http.StatusInternalServerError: false,
	} {
		if got := reverseEnrollmentRejectionIsPermanent(status, ""); got != want {
			t.Errorf("reverseEnrollmentRejectionIsPermanent(%d) = %v, want %v", status, got, want)
		}
	}
	// Only a wrong-slot redirect makes a 409 transient.
	if reverseEnrollmentRejectionIsPermanent(http.StatusConflict, reverseWrongExecutionSlotCode) {
		t.Error("a 409 wrong_execution_slot redirect must be retried")
	}
	if !reverseEnrollmentRejectionIsPermanent(http.StatusConflict, reverseAmbiguousOwnershipCode) {
		t.Error("a 409 ambiguous fleet-pool ownership must end the connector, as before scale-out")
	}
	if reverseConnectMaxBackoff > 15*time.Second {
		t.Fatalf("reverse reconnect backoff cap %s exceeds the HA takeover budget", reverseConnectMaxBackoff)
	}
}

func TestReverseConnectorFollowsWrongExecutionSlotRedirect(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/generator-gateway/connect":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"wrong slot","code":"wrong_execution_slot","execution_slot":` + strconv.Itoa(2) + `}`))
		case "/api/v1/generator-gateway/slots/2/connect":
			http.Error(w, "reached slot 2; end test", http.StatusUnauthorized)
		default:
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := runReverseGeneratorConnector(ctx, nil, reverseConnectorConfig{
		URL: server.URL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32),
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("connector error = %v, want HTTP 401 after slot 2 redirect", err)
	}
	if len(paths) != 2 || paths[0] != "/api/v1/generator-gateway/connect" || paths[1] != "/api/v1/generator-gateway/slots/2/connect" {
		t.Fatalf("dial paths = %v, want slot 0 -> slots/2", paths)
	}
}

// A throttled enrollment must be retried; only a permanent rejection ends the
// connector.
func TestReverseConnectorRetriesRateLimitedEnrollment(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "generator gateway rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "generator enrollment was rejected", http.StatusUnauthorized)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := runReverseGeneratorConnector(ctx, nil, reverseConnectorConfig{
		URL: server.URL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32),
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("connector error = %v, want the permanent 401 rejection", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("enrollment attempts = %d, want 2 (429 retried, 401 final)", got)
	}
}

// TestReverseConnectorExitsOnAmbiguousPoolOwnership: ambiguous fleet-pool
// ownership is a 409 only an administrator can resolve. As before scale-out
// existed, the connector ends with that reason instead of retrying forever
// (only a wrong_execution_slot 409 is retried).
func TestReverseConnectorExitsOnAmbiguousPoolOwnership(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"ambiguous","code":"ambiguous_fleet_pool_ownership"}`))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := runReverseGeneratorConnector(ctx, nil, reverseConnectorConfig{
		URL: server.URL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
		EnrollmentToken: strings.Repeat("a", 32),
	})
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "more than one fleet pool") {
		t.Fatalf("connector error = %v, want a terminal ambiguous-ownership rejection", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1 (no retry)", got)
	}
}

// The same enrollment goes through a real proxy listener or straight to the
// controller. The controller has an ordinary host name, because Go never proxies
// a loopback URL. net/http reads the proxy environment once per process, so each
// case dials from its own process.
func TestReverseConnectorProxyMode(t *testing.T) {
	const host, controllerEnv = "controller.reverse-proxy.test", "APEXLOAD_REVERSE_PROXY_TEST_CONTROLLER"
	if controllerURL := os.Getenv(controllerEnv); controllerURL != "" {
		netpolicytest.UseResolver(t, map[string]string{host: "127.0.0.1"})
		settings, err := loadOutboundProxySettings()
		if err != nil {
			t.Fatal(err)
		}
		config := reverseConnectorConfig{
			URL: controllerURL, GeneratorID: "generator-1", ExecutionTargetID: "target-1",
			EnrollmentToken: strings.Repeat("a", 32), ProxyMode: settings.reverseGenerator,
		}
		// The proxy refuses the tunnel, which the connector retries, so a proxied
		// case ends with this deadline.
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()
		_ = runReverseGeneratorConnector(ctx, nil, config)
		fmt.Printf("startup-log=%s\n", config.proxyLogValue())
		return
	}

	withCredentials := func(proxyURL string) string {
		return strings.Replace(proxyURL, "http://", "http://user:proxy-secret@", 1)
	}
	for _, tc := range []struct {
		name, mode                 string
		upper, lower               bool // which case of the proxy variables is set
		upperNoProxy, lowerNoProxy string
		want                       string
	}{
		{"default keeps the environment proxy", "", true, false, "", "", "upper"},
		{"env", "env", true, false, "", "", "upper"},
		{"env with lower-case names only", "env", false, true, "", "", "lower"},
		{"the upper-case proxy wins, as in net/http", "env", true, true, "", "", "upper"},
		{"env honors NO_PROXY", "env", true, false, host, "", "direct"},
		{"the upper-case NO_PROXY wins, as in net/http", "env", true, false, host, "other.example", "direct"},
		{"the lower-case no_proxy loses, as in net/http", "env", true, false, "other.example", host, "upper"},
		{"off", "off", true, true, "", "", "direct"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			casesDiffer := tc.upper && tc.lower && tc.mode != "off" || tc.upperNoProxy != "" && tc.lowerNoProxy != ""
			if casesDiffer && runtime.GOOS == "windows" {
				t.Skip("environment names are case-insensitive")
			}
			var direct atomic.Int32
			controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				direct.Add(1)
				http.Error(w, "end test", http.StatusUnauthorized)
			}))
			defer controller.Close()
			_, port, _ := net.SplitHostPort(controller.Listener.Addr().String())
			upper, lower := netpolicytest.NewProxy(t), netpolicytest.NewProxy(t)
			netpolicytest.SetProxyEnv(t, "")
			if tc.upperNoProxy != "" {
				t.Setenv("NO_PROXY", tc.upperNoProxy)
			}
			if tc.lowerNoProxy != "" {
				t.Setenv("no_proxy", tc.lowerNoProxy)
			}
			for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY"} {
				if tc.upper {
					t.Setenv(name, withCredentials(upper.URL))
				}
				if tc.lower {
					t.Setenv(strings.ToLower(name), withCredentials(lower.URL))
				}
			}
			t.Setenv(netpolicy.ReverseGeneratorProxyEnv, tc.mode)
			t.Setenv(controllerEnv, "http://"+host+":"+port)
			out, err := exec.Command(os.Args[0], "-test.run=^TestReverseConnectorProxyMode$").CombinedOutput()
			if err != nil {
				t.Fatalf("subprocess: %v\n%s", err, out)
			}
			reached := map[string]bool{"direct": direct.Load() > 0, "upper": upper.Hits(host) > 0, "lower": lower.Hits(host) > 0}
			for route, got := range reached {
				if got != (route == tc.want) {
					t.Fatalf("reached = %v, want only %s", reached, tc.want)
				}
			}
			wantLog := map[string]string{"direct": "direct", "upper": upper.URL, "lower": lower.URL}[tc.want]
			if !strings.Contains(string(out), "startup-log="+wantLog+"\n") {
				t.Fatalf("output = %s, want startup log value %q", out, wantLog)
			}
		})
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func TestLoadOutboundProxySettingsInvalidValues(t *testing.T) {
	const engine = "APEXLOAD_HTTP_PROXY_MODE_DEFAULT"
	for _, tc := range []struct {
		setting string
		read    bool
	}{{"", true}, {engine, true}, {netpolicy.ReverseGeneratorProxyEnv, true}, {netpolicy.IntegrationProxyEnv, false}} {
		t.Run(tc.setting, func(t *testing.T) {
			logs := captureLogs(t)
			for _, name := range []string{engine, netpolicy.ReverseGeneratorProxyEnv, netpolicy.IntegrationProxyEnv} {
				t.Setenv(name, "")
			}
			if tc.setting != "" {
				t.Setenv(tc.setting, "http://user:s3cr3t@proxy")
			}
			_, err := loadOutboundProxySettings()
			if wantErr := tc.setting != "" && tc.read; (err != nil) != wantErr || err != nil && !strings.Contains(err.Error(), tc.setting) {
				t.Fatalf("err = %v, want an error = %v", err, wantErr)
			}
			if warned := strings.Contains(logs.String(), "setting="+netpolicy.IntegrationProxyEnv); warned == tc.read {
				t.Fatalf("warned = %v, want %v: %s", warned, !tc.read, logs)
			}
			if err != nil && strings.Contains(err.Error(), "s3cr3t") || strings.Contains(logs.String(), "s3cr3t") {
				t.Fatalf("the value was shown: %v %s", err, logs)
			}
		})
	}
}

func TestStartupLogMatchesTheProxyThatRequestsUse(t *testing.T) {
	const subprocess = "APEXLOAD_STARTUP_LOG_TEST_SUBPROC"
	if os.Getenv(subprocess) != "" {
		logs := captureLogs(t)
		warnUnusableProxyEnvironment()
		fmt.Printf("startup-log=%s\n%s", reverseConnectorConfig{URL: "https://controller.example"}.proxyLogValue(), logs)
		return
	}
	const unsafe = "http://svc:2024#x@proxy.corp:3128"
	for _, tc := range []struct{ upper, lower, want, warned, notWarned string }{
		{unsafe, "", "invalid", "HTTPS_PROXY", "https_proxy"},
		{"http://proxy.corp:3128\n", "", "direct", "HTTPS_PROXY", "https_proxy"},
		{unsafe, "http://proxy.corp:3128", "invalid", "HTTPS_PROXY", "https_proxy"},
		{"http://proxy.corp:3128", unsafe, "http://proxy.corp:3128", "https_proxy", "HTTPS_PROXY"},
		{":3128", "", "http://:3128", "", "HTTPS_PROXY"},
	} {
		if tc.lower != "" && runtime.GOOS == "windows" {
			continue // environment names are case-insensitive
		}
		netpolicytest.SetProxyEnv(t, tc.upper)
		if tc.lower != "" {
			t.Setenv("https_proxy", tc.lower)
		}
		t.Setenv(subprocess, "1")
		raw, err := exec.Command(os.Args[0], "-test.run=^TestStartupLogMatchesTheProxyThatRequestsUse$").CombinedOutput()
		out := string(raw)
		if err != nil || !strings.Contains(out, "startup-log="+tc.want+"\n") || tc.warned != "" && !strings.Contains(out, "setting="+tc.warned) ||
			strings.Contains(out, "setting="+tc.notWarned) || strings.Contains(out, "2024") {
			t.Errorf("%+v: err = %v, output = %s", tc, err, out)
		}
	}
}
