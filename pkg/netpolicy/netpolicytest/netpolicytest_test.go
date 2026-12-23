package netpolicytest

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"
)

// The fakes carry the proxy tests of other packages. A fake that answered
// wrongly would make those tests pass for the wrong reason, so check the fakes.

func TestUseResolverAnswersOnlyTheGivenHosts(t *testing.T) {
	UseResolver(t, map[string]string{"Known.Example.Test": "10.20.30.40", "six.example.test": "2001:db8::1"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	addrs, err := net.DefaultResolver.LookupHost(ctx, "known.example.test")
	if err != nil || len(addrs) != 1 || addrs[0] != "10.20.30.40" {
		t.Fatalf("known host = %v, %v; want [10.20.30.40]", addrs, err)
	}
	addrs, err = net.DefaultResolver.LookupHost(ctx, "six.example.test")
	if err != nil || len(addrs) != 1 || addrs[0] != "2001:db8::1" {
		t.Fatalf("IPv6 host = %v, %v; want [2001:db8::1]", addrs, err)
	}
	_, err = net.DefaultResolver.LookupHost(ctx, "missing.example.test")
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
		t.Fatalf("unlisted host error = %v, want a not-found DNS error", err)
	}
}

func TestUseResolverRestoresTheDefaultResolver(t *testing.T) {
	before := net.DefaultResolver
	t.Run("replaced", func(t *testing.T) {
		UseResolver(t, map[string]string{"a.example.test": "10.0.0.1"})
		if net.DefaultResolver == before {
			t.Fatal("UseResolver did not replace net.DefaultResolver")
		}
	})
	if net.DefaultResolver != before {
		t.Fatal("net.DefaultResolver was not restored when the test ended")
	}
}

func TestProxyRecordsTargetsAndRefusesConnect(t *testing.T) {
	proxy := NewProxy(t)
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
	}

	resp, err := client.Get("http://Plain.Example.Test:8080/path")
	if err != nil {
		t.Fatalf("plain HTTP through the proxy: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plain HTTP status = %d, want 200", resp.StatusCode)
	}
	if got := proxy.Hits("plain.example.test"); got != 1 {
		t.Fatalf("Hits(plain.example.test) = %d, want 1 (port dropped, case ignored)", got)
	}

	if _, err := client.Get("https://tls.example.test/"); err == nil {
		t.Fatal("HTTPS through the proxy succeeded; CONNECT must be refused")
	}
	if got := proxy.Hits("tls.example.test"); got != 1 {
		t.Fatalf("Hits(tls.example.test) = %d, want 1: the CONNECT is recorded before it is refused", got)
	}
	if got := proxy.Hits("other.example.test"); got != 0 {
		t.Fatalf("Hits(other.example.test) = %d, want 0", got)
	}
}

func TestSetProxyEnvSetsTheProxyAndClearsBypasses(t *testing.T) {
	t.Setenv("NO_PROXY", "example.test")
	t.Setenv("no_proxy", "example.test")
	SetProxyEnv(t, "http://proxy.example.test:3128")
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY"} {
		if got := os.Getenv(name); got != "http://proxy.example.test:3128" {
			t.Errorf("%s = %q, want the proxy URL", name, got)
		}
	}
	for _, name := range []string{"NO_PROXY", "no_proxy", "REQUEST_METHOD"} {
		if got := os.Getenv(name); got != "" {
			t.Errorf("%s = %q, want it cleared", name, got)
		}
	}
}
