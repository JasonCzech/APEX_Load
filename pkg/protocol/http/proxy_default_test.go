package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		t.Setenv(key, "")
	}
}

func TestHTTPProxyModeDefaultFromEnv(t *testing.T) {
	t.Run("default unset stays none and records evidence", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv(httpProxyModeDefaultEnv, "")
		t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("direct-ok"))
		}))
		defer upstream.Close()

		h := &HTTP{}
		if err := h.Init(context.Background(), map[string]any{}); err != nil {
			t.Fatalf("Init: %v", err)
		}
		if h.proxyMode != "none" || h.transport.Proxy != nil {
			t.Fatalf("got proxyMode=%q proxySet=%t, want none/false", h.proxyMode, h.transport.Proxy != nil)
		}
		res, err := h.Execute(context.Background(), &protocol.Action{Type: "GET", Target: upstream.URL})
		if err != nil || !res.Success {
			t.Fatalf("Execute: res=%+v err=%v", res, err)
		}
		if got := res.ProtocolEvidence["http_proxy_mode"]; got != "none" {
			t.Fatalf("ProtocolEvidence[http_proxy_mode] = %v, want none", got)
		}
	})

	t.Run("system env default routes through proxy and explicit overrides win", func(t *testing.T) {
		var proxyHits atomic.Int32
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxyHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("via-env-proxy"))
		}))
		defer proxy.Close()

		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("direct-override"))
		}))
		defer upstream.Close()

		clearProxyEnv(t)
		t.Setenv(httpProxyModeDefaultEnv, "system")
		t.Setenv("HTTP_PROXY", proxy.URL)

		hSys := &HTTP{}
		if err := hSys.Init(context.Background(), map[string]any{}); err != nil {
			t.Fatalf("Init system default: %v", err)
		}
		res, err := hSys.Execute(context.Background(), &protocol.Action{Type: "GET", Target: "http://target.example.test/hello"})
		if err != nil || !res.Success {
			t.Fatalf("Execute via proxy: res=%+v err=%v", res, err)
		}
		if proxyHits.Load() != 1 || res.ResponseBody != "via-env-proxy" {
			t.Fatalf("proxyHits=%d body=%q", proxyHits.Load(), res.ResponseBody)
		}
		if got := res.ProtocolEvidence["http_proxy_mode"]; got != "system" {
			t.Fatalf("ProtocolEvidence[http_proxy_mode] = %v, want system", got)
		}

		// forHTTPVersion child keeps http_proxy_mode.
		child := hSys.forHTTPVersion(VersionHTTP11)
		if child.proxyMode != "system" {
			t.Fatalf("forHTTPVersion lost proxyMode: got %q", child.proxyMode)
		}

		// Explicit script proxy_mode=none wins over env default.
		hNone := &HTTP{}
		if err := hNone.Init(context.Background(), map[string]any{"proxy_mode": "none"}); err != nil {
			t.Fatalf("Init explicit none: %v", err)
		}
		resNone, err := hNone.Execute(context.Background(), &protocol.Action{Type: "GET", Target: upstream.URL})
		if err != nil || !resNone.Success || resNone.ResponseBody != "direct-override" {
			t.Fatalf("Execute override none: res=%+v err=%v", resNone, err)
		}
		if got := resNone.ProtocolEvidence["http_proxy_mode"]; got != "none" {
			t.Fatalf("ProtocolEvidence[http_proxy_mode] = %v, want none", got)
		}

		// Empty mode + explicit proxy_url stays custom over env default.
		var customHits atomic.Int32
		customProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			customHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("via-custom-proxy"))
		}))
		defer customProxy.Close()

		hCustom := &HTTP{}
		if err := hCustom.Init(context.Background(), map[string]any{"proxy_url": customProxy.URL}); err != nil {
			t.Fatalf("Init legacy custom: %v", err)
		}
		resCustom, err := hCustom.Execute(context.Background(), &protocol.Action{Type: "GET", Target: "http://target.example.test/custom"})
		if err != nil || !resCustom.Success || customHits.Load() != 1 || resCustom.ProtocolEvidence["http_proxy_mode"] != "custom" {
			t.Fatalf("legacy custom failed: err=%v hits=%d ev=%+v", err, customHits.Load(), resCustom.ProtocolEvidence)
		}

		// NO_PROXY bypasses env default proxy.
		t.Setenv("NO_PROXY", "127.0.0.1")
		hNoProxy := &HTTP{}
		if err := hNoProxy.Init(context.Background(), map[string]any{}); err != nil {
			t.Fatalf("Init no_proxy: %v", err)
		}
		resDirect, err := hNoProxy.Execute(context.Background(), &protocol.Action{Type: "GET", Target: upstream.URL})
		if err != nil || !resDirect.Success || resDirect.ResponseBody != "direct-override" {
			t.Fatalf("NO_PROXY direct failed: res=%+v err=%v", resDirect, err)
		}
	})

	t.Run("http3 exact route refuses system env default proxy", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv(httpProxyModeDefaultEnv, "system")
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
		t.Setenv(httpProxyModeDefaultEnv, "system")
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
		if !strings.Contains(res.ErrorMessage, "invalid system proxy configuration") || strings.Contains(res.ErrorMessage, "s3cr3t-proxy") || strings.Contains(res.ErrorMessage, "proxy.internal") {
			t.Fatalf("expected sanitized system proxy error, got %q", res.ErrorMessage)
		}
	})

	t.Run("invalid env default fails without leaking raw value", func(t *testing.T) {
		secret := "http://user:s3cr3t@proxy.internal:3128"
		t.Setenv(httpProxyModeDefaultEnv, secret)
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
