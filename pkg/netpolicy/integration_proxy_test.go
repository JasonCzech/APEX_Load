package netpolicy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
)

type closeTrackingBody struct {
	closed atomic.Bool
}

func (b *closeTrackingBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b *closeTrackingBody) Close() error             { b.closed.Store(true); return nil }

func TestIntegrationProxyModeValidation(t *testing.T) {
	t.Run("unset defaults to off", func(t *testing.T) {
		t.Setenv(IntegrationProxyEnv, "")
		mode, valid := IntegrationProxyMode()
		if !valid || mode != "off" {
			t.Fatalf("got (%q, %v), want (\"off\", true)", mode, valid)
		}
	})
	t.Run("env accepted case-insensitive", func(t *testing.T) {
		t.Setenv(IntegrationProxyEnv, " ENV ")
		mode, valid := IntegrationProxyMode()
		if !valid || mode != "env" {
			t.Fatalf("got (%q, %v), want (\"env\", true)", mode, valid)
		}
	})
	t.Run("env-strict accepted", func(t *testing.T) {
		t.Setenv(IntegrationProxyEnv, "Env-Strict")
		mode, valid := IntegrationProxyMode()
		if !valid || mode != "env-strict" {
			t.Fatalf("got (%q, %v), want (\"env-strict\", true)", mode, valid)
		}
	})
	t.Run("invalid fails closed without echoing raw value", func(t *testing.T) {
		secret := "http://user:super-secret@proxy.internal:3128"
		t.Setenv(IntegrationProxyEnv, secret)
		mode, valid := IntegrationProxyMode()
		if valid || mode != "invalid" {
			t.Fatalf("expected (\"invalid\", false), got (%q, %v)", mode, valid)
		}
		rt := WrapIntegrationTransport(&http.Transport{}, IntegrationProxyPolicy{
			AllowTargetAddr: func(string, netip.Addr) bool { return true },
		})
		body := &closeTrackingBody{}
		req := httptest.NewRequest(http.MethodGet, "https://example.com/", body)
		_, err := rt.RoundTrip(req)
		if err == nil {
			t.Fatal("expected error for invalid mode")
		}
		if !body.closed.Load() {
			t.Fatal("expected errorRoundTripper to close req.Body on error")
		}
		if strings.Contains(err.Error(), "super-secret") || strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked raw env value: %v", err)
		}
	})
}

func TestWrapIntegrationTransportOffIgnoresEnvProxy(t *testing.T) {
	t.Setenv(IntegrationProxyEnv, "off")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")

	base := &http.Transport{Proxy: http.ProxyFromEnvironment}
	rt := WrapIntegrationTransport(base, IntegrationProxyPolicy{
		AllowTargetAddr: func(string, netip.Addr) bool { return true },
	})
	if rt != base {
		t.Fatal("expected off mode to return base transport")
	}
	if base.Proxy != nil {
		t.Fatal("expected off mode to force base.Proxy = nil")
	}
}

// The same non-loopback request reaches a real proxy in env mode and is dialed
// directly in off mode.
func TestWrapIntegrationTransportModeSelectsProxyOrDirectDial(t *testing.T) {
	for _, tc := range []struct {
		mode      string
		wantProxy bool
	}{{"env", true}, {"env-strict", true}, {"off", false}} {
		t.Run(tc.mode, func(t *testing.T) {
			host := tc.mode + ".mode-select.test"
			netpolicytest.UseResolver(t, map[string]string{host: "93.184.216.34"})
			proxy := netpolicytest.NewProxy(t)
			netpolicytest.SetProxyEnv(t, proxy.URL)
			t.Setenv(IntegrationProxyEnv, tc.mode)
			var direct atomic.Value
			base := &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				direct.Store(addr)
				return nil, errors.New("direct dial")
			}}
			rt := WrapIntegrationTransport(base, IntegrationProxyPolicy{
				AllowTargetAddr: func(_ string, addr netip.Addr) bool { return IsPublicAddr(addr) },
			})
			resp, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil))
			if err == nil {
				resp.Body.Close()
			}
			if got := proxy.Hits(host) > 0; got != tc.wantProxy {
				t.Fatalf("reached the proxy = %v, want %v (err=%v)", got, tc.wantProxy, err)
			}
			// A dial to the proxy's own address does not count as direct.
			if got := direct.Load() == host+":80"; got == tc.wantProxy {
				t.Fatalf("dialed the target directly = %v (addr %v), want %v", got, direct.Load(), !tc.wantProxy)
			}
		})
	}
}

func TestWrapIntegrationTransportEnvHTTPAndCONNECT(t *testing.T) {
	var seenHTTP atomic.Int32
	var seenConnect atomic.Value

	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-tls-ok"))
	}))
	defer upstream.Close()

	// Forward + CONNECT proxy server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.Method == http.MethodConnect {
					seenConnect.Store(req.Host)
					targetConn, err := net.DialTimeout("tcp", strings.TrimPrefix(upstream.URL, "https://"), 3*time.Second)
					if err != nil {
						_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
						return
					}
					defer targetConn.Close()
					_, _ = c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
					go func() { _, _ = io.Copy(targetConn, br) }()
					_, _ = io.Copy(c, targetConn)
					return
				}
				seenHTTP.Add(1)
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 15\r\n\r\nproxied-http-ok"))
			}(conn)
		}
	}()

	proxyURL, _ := url.Parse("http://" + ln.Addr().String())
	staticProxy := func(*url.URL) (*url.URL, error) { return proxyURL, nil }
	nxLookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return nil, errors.New("nxdomain")
	}

	t.Run("split-horizon unresolved hostname routes HTTP via proxy", func(t *testing.T) {
		base := &http.Transport{}
		rt := wrapIntegrationTransportWithEnv(base, staticProxy, IntegrationProxyPolicy{
			AllowTargetAddr: func(_ string, addr netip.Addr) bool { return IsPublicAddr(addr) },
		}, nxLookup)
		resp, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, "http://split-horizon.corp.example/ping", nil))
		if err != nil {
			t.Fatalf("RoundTrip failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if string(body) != "proxied-http-ok" || seenHTTP.Load() != 1 {
			t.Fatalf("body=%q seenHTTP=%d", body, seenHTTP.Load())
		}
	})

	t.Run("HTTPS CONNECT goes through proxy for unresolved hostname", func(t *testing.T) {
		base := &http.Transport{TLSClientConfig: upstream.Client().Transport.(*http.Transport).TLSClientConfig.Clone()}
		base.TLSClientConfig.InsecureSkipVerify = true
		rt := wrapIntegrationTransportWithEnv(base, staticProxy, IntegrationProxyPolicy{
			AllowTargetAddr: func(_ string, addr netip.Addr) bool { return IsPublicAddr(addr) },
		}, nxLookup)
		resp, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, "https://split-horizon.corp.example/secure", nil))
		if err != nil {
			t.Fatalf("RoundTrip CONNECT failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if string(body) != "proxied-tls-ok" {
			t.Fatalf("body=%q", body)
		}
		if got, _ := seenConnect.Load().(string); got != "split-horizon.corp.example:443" {
			t.Fatalf("CONNECT host = %q", got)
		}
	})
}

func TestWrapIntegrationTransportBlocksDisallowedTargetsAndProxy(t *testing.T) {
	proxyURL, _ := url.Parse("http://10.0.0.5:3128")
	staticProxy := func(*url.URL) (*url.URL, error) { return proxyURL, nil }
	policy := IntegrationProxyPolicy{
		AllowTargetAddr: func(_ string, addr netip.Addr) bool { return IsPublicAddr(addr) },
	}

	for _, tc := range []struct {
		name   string
		target string
		lookup lookupNetIPFunc
	}{
		{"private IP literal", "https://10.20.30.40/", nil},
		{"loopback IP literal", "https://127.0.0.1:8443/", nil},
		{"fullwidth metadata IP", "https://１６９.２５４.１６９.２５４/latest/meta-data/", nil},
		{"ideographic dot metadata IP", "https://169。254。169。254/latest/meta-data/", nil},
		{"fullwidth hex legacy IPv4", "https://０xa9fea9fe/", nil},
		{"fullwidth decimal legacy IPv4", "https://２８５２０３９１６６/", nil},
		{"fullwidth localhost", "https://ｌｏｃａｌｈｏｓｔ/health", nil},
		{"fullwidth metadata.google.internal", "https://ｍｅｔａｄａｔａ.google.internal/computeMetadata/v1/", nil},
		{"metadata IP literal", "http://169.254.169.254/latest/meta-data/", nil},
		{"dot-only host", "http://./", nil},
		{"double-dot-only host", "http://../", nil},
		{"double trailing dot DNS host resolving private IP", "http://evil.example../", func(_ context.Context, _, h string) ([]netip.Addr, error) {
			if h == "evil.example" {
				return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
			}
			return nil, errors.New("nxdomain")
		}},
		{"trailing dot metadata IP", "http://169.254.169.254./latest/meta-data/", nil},
		{"double trailing dot metadata IP", "http://169.254.169.254../latest/meta-data/", nil},
		{"double trailing dot legacy IPv4", "http://2852039166../latest/meta-data/", nil},
		{"double trailing dot localhost", "http://localhost../health", nil},
		{"double trailing dot metadata.google.internal", "http://metadata.google.internal../computeMetadata/v1/", nil},
		{"decimal IPv4 metadata", "http://2852039166/latest/meta-data/", nil},
		{"hex IPv4 metadata", "http://0xa9fea9fe/latest/meta-data/", nil},
		{"octal IPv4 metadata", "http://0251.0376.0251.0376/latest/meta-data/", nil},
		{"3-part IPv4 metadata", "http://169.254.43518/latest/meta-data/", nil},
		{"short loopback IPv4", "http://127.1/", nil},
		{"metadata.google.internal", "http://metadata.google.internal/computeMetadata/v1/", nil},
		{"metadata.goog", "http://metadata.goog/computeMetadata/v1/", nil},
		{"localhost hostname", "https://localhost/health", nil},
		{"subdomain localhost", "https://foo.localhost./health", nil},
		{"DNS resolves to private IP", "https://evil.example/", func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("192.168.1.5")}, nil
		}},
		{"mixed DNS answer with one private IP", "https://rebind.example/", func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("169.254.169.254")}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dialedProxy atomic.Bool
			base := &http.Transport{
				DialContext: func(context.Context, string, string) (net.Conn, error) {
					dialedProxy.Store(true)
					return nil, errors.New("should not dial")
				},
			}
			rt := wrapIntegrationTransportWithEnv(base, staticProxy, policy, tc.lookup)
			_, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, tc.target, nil))
			if err == nil {
				t.Fatalf("expected target %s to be blocked", tc.target)
			}
			if dialedProxy.Load() {
				t.Fatalf("proxy should not have been dialed for blocked target %s", tc.target)
			}
		})
	}

	t.Run("unsupported proxy scheme rejected", func(t *testing.T) {
		socksURL, _ := url.Parse("socks5://10.0.0.5:1080")
		rt := wrapIntegrationTransportWithEnv(&http.Transport{}, func(*url.URL) (*url.URL, error) { return socksURL, nil }, policy, nil)
		if _, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, "https://example.com/", nil)); err == nil {
			t.Fatal("expected socks5 proxy scheme to be rejected")
		}
	})

	t.Run("metadata and link-local proxy hops rejected", func(t *testing.T) {
		for _, bad := range []string{"169.254.169.254", "168.63.129.16", "fd00:ec2::254", "fd00:ec2::254%eth0", "0.0.0.0", "224.0.0.1", "255.255.255.255"} {
			if !isBlockedProxyAddr(netip.MustParseAddr(bad)) {
				t.Fatalf("expected proxy address %s to be blocked", bad)
			}
		}
		for _, good := range []string{"10.0.0.10", "172.16.0.5", "192.168.1.1", "127.0.0.1"} {
			if isBlockedProxyAddr(netip.MustParseAddr(good)) {
				t.Fatalf("expected corporate/local proxy address %s to be allowed", good)
			}
		}
	})

	t.Run("NO_PROXY falls back to direct pinned DialContext", func(t *testing.T) {
		var origDialCalled atomic.Bool
		base := &http.Transport{
			DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				origDialCalled.Store(true)
				return nil, errors.New("direct dial hit")
			},
		}
		rt := wrapIntegrationTransportWithEnv(base, func(*url.URL) (*url.URL, error) { return nil, nil }, policy, nil)
		_, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, "https://direct.example/", nil))
		if err == nil || !strings.Contains(err.Error(), "direct dial hit") || !origDialCalled.Load() {
			t.Fatalf("expected direct DialContext fallback, err=%v called=%v", err, origDialCalled.Load())
		}
	})

	t.Run("malformed credentialed proxy URL does not leak credentials and closes body", func(t *testing.T) {
		badProxy := func(*url.URL) (*url.URL, error) {
			return nil, errors.New(`invalid proxy URL "http://user:super-secret@proxy:badport"`)
		}
		rt := wrapIntegrationTransportWithEnv(&http.Transport{}, badProxy, policy, nil)
		body := &closeTrackingBody{}
		_, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, "https://example.com/", body))
		if err == nil {
			t.Fatal("expected error for malformed proxy URL")
		}
		if !body.closed.Load() {
			t.Fatal("expected integrationProxyRoundTripper to close req.Body on error")
		}
		if strings.Contains(err.Error(), "super-secret") {
			t.Fatalf("error leaked proxy credentials: %v", err)
		}
	})

	t.Run("dialValidatedProxy refuses blocked proxy literal and DNS answers", func(t *testing.T) {
		var dialHits atomic.Int32
		fakeDial := func(context.Context, string, string) (net.Conn, error) {
			dialHits.Add(1)
			return nil, errors.New("unexpected dial")
		}
		if _, err := dialValidatedProxy(context.Background(), "tcp", "169.254.169.254:3128", nil, fakeDial); err == nil {
			t.Fatal("expected blocked proxy literal to fail")
		}
		if _, err := dialValidatedProxy(context.Background(), "tcp", "proxy.bad:3128", func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("fd00:ec2::254")}, nil
		}, fakeDial); err == nil {
			t.Fatal("expected mixed DNS answer with IMDS IPv6 to fail")
		}
		for _, emptyProxy := range []string{".:3128", "..:3128"} {
			if _, err := dialValidatedProxy(context.Background(), "tcp", emptyProxy, nil, fakeDial); err == nil || !strings.Contains(err.Error(), "empty") {
				t.Fatalf("expected empty proxy host error for %s, got %v", emptyProxy, err)
			}
		}
		if _, err := dialValidatedProxy(context.Background(), "tcp", "proxy.bad..:3128", func(_ context.Context, _, h string) ([]netip.Addr, error) {
			if h == "proxy.bad" {
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			}
			return nil, errors.New("nxdomain")
		}, fakeDial); err == nil || !strings.Contains(err.Error(), "integration proxy address") {
			t.Fatalf("expected double-dot proxy host resolution to be blocked, got %v", err)
		}
		if _, err := dialValidatedProxy(context.Background(), "tcp", "proxy.fqdn.:3128", func(_ context.Context, _, h string) ([]netip.Addr, error) {
			if h == "proxy.fqdn." {
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			}
			return nil, errors.New("expected trailing dot preserved")
		}, fakeDial); err == nil || !strings.Contains(err.Error(), "integration proxy address") {
			t.Fatalf("expected single trailing-dot FQDN preserved for DNS lookup, got %v", err)
		}
		if dialHits.Load() != 0 {
			t.Fatalf("dialValidatedProxy dialed blocked proxy %d time(s)", dialHits.Load())
		}

		// End-to-end through RoundTrip -> base.Proxy -> base.DialContext with deterministic lookup.
		publicLookup := func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		for _, blocked := range []string{"http://169.254.169.254:3128", "http://[fd00:ec2::254%25eth0]:3128"} {
			bu, _ := url.Parse(blocked)
			rt := wrapIntegrationTransportWithEnv(&http.Transport{}, func(*url.URL) (*url.URL, error) { return bu, nil }, policy, publicLookup)
			if _, err := rt.RoundTrip(httptest.NewRequest(http.MethodGet, "http://example.com/", nil)); err == nil || !strings.Contains(err.Error(), "integration proxy address") || !strings.Contains(err.Error(), "blocked") {
				t.Fatalf("expected blocked proxy error for %s, got %v", blocked, err)
			}
		}

		// Non-ASCII IDN proxy host matches http.Transport's punycode dial addr.
		idnLookup := func(_ context.Context, _, h string) ([]netip.Addr, error) {
			if strings.HasPrefix(h, "xn--") && strings.HasSuffix(h, ".corp.example") {
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		idnURL, _ := url.Parse("http://pröxy.corp.example:3128")
		idnRT := wrapIntegrationTransportWithEnv(&http.Transport{}, func(*url.URL) (*url.URL, error) { return idnURL, nil }, policy, idnLookup)
		if _, err := idnRT.RoundTrip(httptest.NewRequest(http.MethodGet, "http://example.com/", nil)); err == nil || !strings.Contains(err.Error(), "integration proxy address 169.254.169.254 is blocked") {
			t.Fatalf("expected IDN proxy host to hit dialValidatedProxy, got %v", err)
		}
	})

	t.Run("blackholed advisory DNS times out quickly and allows proxy fallback while canceled parent fails", func(t *testing.T) {
		var proxyHits atomic.Int32
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxyHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("after-dns-timeout"))
		}))
		defer proxy.Close()
		liveProxyURL, _ := url.Parse(proxy.URL)
		liveProxy := func(*url.URL) (*url.URL, error) { return liveProxyURL, nil }

		hangingLookup := func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		rt := wrapIntegrationTransportWithEnv(&http.Transport{}, liveProxy, policy, hangingLookup)
		parentCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "http://blackholed.example/", nil).WithContext(parentCtx)
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatalf("expected proxy fallback after advisory DNS timeout with 1.5s budget, got err=%v", err)
		}
		resp.Body.Close()
		if proxyHits.Load() != 1 {
			t.Fatalf("expected 1 proxy hit after advisory DNS timeout, got %d", proxyHits.Load())
		}

		canceledCtx, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		body := &closeTrackingBody{}
		canceledReq := httptest.NewRequest(http.MethodGet, "http://blackholed.example/", body).WithContext(canceledCtx)
		_, err = rt.RoundTrip(canceledReq)
		if !errors.Is(err, context.Canceled) || !body.closed.Load() {
			t.Fatalf("expected context.Canceled with closed body, err=%v closed=%v", err, body.closed.Load())
		}
	})

	t.Run("mismatched redirect target to proxy host:port uses origDial instead of dialValidatedProxy", func(t *testing.T) {
		var origDialHit atomic.Bool
		localProxy, _ := url.Parse("http://127.0.0.1:3128")
		base := &http.Transport{
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				origDialHit.Store(true)
				return nil, errors.New("origDial invoked")
			},
		}
		rt := wrapIntegrationTransportWithEnv(base, func(*url.URL) (*url.URL, error) { return localProxy, nil }, policy, nil)
		// Attach capability bound to public.example, then call base.Proxy + base.DialContext
		// with a mismatched host (simulating an unchecked redirect inside http.Transport).
		capVal := &proxyCapability{targetHost: "public.example:80", proxyURL: localProxy, proxyDialAddr: "127.0.0.1:3128"}
		capVal.proxySelected.Store(true)
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3128/internal", nil)
		req = req.WithContext(context.WithValue(req.Context(), proxyCapKey{}, capVal))
		_ = rt
		if gotURL, _ := base.Proxy(req); gotURL != nil {
			t.Fatalf("expected base.Proxy to reject mismatched host, got %v", gotURL)
		}
		if _, err := base.DialContext(req.Context(), "tcp", "127.0.0.1:3128"); err == nil || !origDialHit.Load() {
			t.Fatalf("expected mismatched host dial to hit origDial, err=%v hit=%v", err, origDialHit.Load())
		}
	})

	t.Run("CloseIdleConnections delegates to base transport", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}))
		defer upstream.Close()
		base := &http.Transport{}
		rt := wrapIntegrationTransportWithEnv(base, func(*url.URL) (*url.URL, error) { return nil, nil }, policy, nil)
		closer, ok := rt.(interface{ CloseIdleConnections() })
		if !ok {
			t.Fatal("expected wrapped RoundTripper to implement CloseIdleConnections")
		}
		closer.CloseIdleConnections()
	})
}
