package http

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	netpolicytest.SetProxyEnv(t, "")
}

// Each case sends the same request to a host name that resolves to a real
// upstream, so it either reaches the proxy or the upstream. A loopback URL would
// never be proxied, whatever the mode.
func TestHTTPProxyModeDefaultFromEnv(t *testing.T) {
	const host = "sut.proxy-default.test"
	for _, tc := range []struct {
		name       string
		envDefault string
		noProxy    string
		config     map[string]any
		wantMode   string
		wantProxy  bool
	}{
		{"unset default is none", "", "", map[string]any{}, "none", false},
		{"system default uses the environment proxy", "system", "", map[string]any{}, "system", true},
		{"script none wins over the system default", "system", "", map[string]any{"proxy_mode": "none"}, "none", false},
		{"script system wins over the none default", "none", "", map[string]any{"proxy_mode": "system"}, "system", true},
		{"NO_PROXY bypasses the system default", "system", host, map[string]any{}, "system", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var upstreamHits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upstreamHits.Add(1)
			}))
			defer upstream.Close()
			_, port, _ := net.SplitHostPort(upstream.Listener.Addr().String())
			netpolicytest.UseResolver(t, map[string]string{host: "127.0.0.1"})
			proxy := netpolicytest.NewProxy(t)
			netpolicytest.SetProxyEnv(t, proxy.URL)
			t.Setenv("NO_PROXY", tc.noProxy)
			t.Setenv(ProxyModeDefaultEnv, tc.envDefault)

			h := &HTTP{}
			if err := h.Init(context.Background(), tc.config); err != nil {
				t.Fatalf("Init: %v", err)
			}
			if child := h.forHTTPVersion(VersionHTTP11); child.proxyMode != tc.wantMode {
				t.Fatalf("forHTTPVersion proxyMode = %q, want %q", child.proxyMode, tc.wantMode)
			}
			res, err := h.Execute(context.Background(), &protocol.Action{Type: "GET", Target: "http://" + host + ":" + port + "/"})
			if err != nil || !res.Success {
				t.Fatalf("Execute: res=%+v err=%v", res, err)
			}
			if got := res.ProtocolEvidence["http_proxy_mode"]; got != tc.wantMode {
				t.Fatalf("http_proxy_mode = %v, want %s", got, tc.wantMode)
			}
			if proxied, direct := proxy.Hits(host) > 0, upstreamHits.Load() > 0; proxied != tc.wantProxy || direct == tc.wantProxy {
				t.Fatalf("reached proxy=%v upstream=%v, want proxy=%v", proxied, direct, tc.wantProxy)
			}
		})
	}

	t.Run("script proxy_url wins over the system default", func(t *testing.T) {
		envProxy, customProxy := netpolicytest.NewProxy(t), netpolicytest.NewProxy(t)
		netpolicytest.SetProxyEnv(t, envProxy.URL)
		t.Setenv(ProxyModeDefaultEnv, "system")
		h := &HTTP{}
		if err := h.Init(context.Background(), map[string]any{"proxy_url": customProxy.URL}); err != nil {
			t.Fatalf("Init: %v", err)
		}
		res, err := h.Execute(context.Background(), &protocol.Action{Type: "GET", Target: "http://" + host + "/"})
		if err != nil || !res.Success || res.ProtocolEvidence["http_proxy_mode"] != "custom" {
			t.Fatalf("Execute: res=%+v err=%v", res, err)
		}
		if envProxy.Hits(host) != 0 || customProxy.Hits(host) != 1 {
			t.Fatalf("env proxy hits=%d custom proxy hits=%d, want 0 and 1", envProxy.Hits(host), customProxy.Hits(host))
		}
	})

	t.Run("http3 exact route refuses system env default proxy", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv(ProxyModeDefaultEnv, "system")
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8080")
		h := http3Session(t, map[string]any{"http_version": VersionHTTP3})
		req, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
		err := h.http3Route.directRoute(req)
		if !errors.Is(err, ErrHTTP3ProxyRoute) {
			t.Fatalf("expected ErrHTTP3ProxyRoute, got %v", err)
		}
	})

	t.Run("system proxy error is sanitized without leaking credentials", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv(ProxyModeDefaultEnv, "system")
		t.Setenv("REQUEST_METHOD", "GET")
		t.Setenv("HTTP_PROXY", "http://user:s3cr3t-proxy@proxy.internal:3128")
		h := &HTTP{}
		if err := h.Init(context.Background(), map[string]any{}); err != nil {
			t.Fatalf("Init: %v", err)
		}
		res, err := h.Execute(context.Background(), &protocol.Action{Type: "GET", Target: "http://example.com/"})
		if err != nil {
			t.Fatalf("unexpected Execute err: %v", err)
		}
		if res.Success {
			t.Fatal("expected request to fail when system proxyFunc returns an error")
		}
		if !strings.Contains(res.ErrorMessage, "invalid system proxy configuration") || !strings.Contains(res.ErrorMessage, "unset REQUEST_METHOD") || strings.Contains(res.ErrorMessage, "s3cr3t-proxy") || strings.Contains(res.ErrorMessage, "proxy.internal") {
			t.Fatalf("expected sanitized system proxy error, got %q", res.ErrorMessage)
		}
	})

	t.Run("invalid env default fails without leaking raw value", func(t *testing.T) {
		secret := "http://user:s3cr3t@proxy.internal:3128"
		t.Setenv(ProxyModeDefaultEnv, secret)
		h := &HTTP{}
		err := h.Init(context.Background(), map[string]any{})
		if err == nil {
			t.Fatal("expected Init error for invalid APEXLOAD_HTTP_PROXY_MODE_DEFAULT")
		}
		if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked raw value: %v", err)
		}
	})
}

func TestProxyURLErrorsHoldNoCredentials(t *testing.T) {
	clearProxyEnv(t)
	for _, proxyURL := range []string{"http://user:s3cr3t@proxy:bad", "http://svc:2024#x@proxy.corp:3128", "s3cr3t"} {
		err := (&HTTP{}).Init(context.Background(), map[string]any{"proxy_url": proxyURL})
		if err == nil || strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "2024") {
			t.Errorf("err = %v, want one without the URL", err)
		}
	}
}
