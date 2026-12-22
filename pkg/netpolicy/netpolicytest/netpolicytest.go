// Package netpolicytest provides the DNS and proxy fakes that outbound proxy
// tests need. Go never proxies loopback targets, so a test that sends a request
// to 127.0.0.1 or localhost cannot tell a proxied client from a direct one; these
// fakes let a test use an ordinary host name instead.
package netpolicytest

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// UseResolver makes net.DefaultResolver answer only from hosts for the rest of
// the test; any other name does not exist. Do not use it in parallel tests.
func UseResolver(t testing.TB, hosts map[string]string) {
	t.Helper()
	answers := make(map[string]netip.Addr, len(hosts))
	for host, addr := range hosts {
		answers[strings.ToLower(host)+"."] = netip.MustParseAddr(addr)
	}
	previous := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			go serveDNS(server, answers)
			return client, nil
		},
	}
	t.Cleanup(func() { net.DefaultResolver = previous })
}

// serveDNS answers queries in the DNS-over-TCP framing, which the Go resolver
// uses on a connection that is not a net.PacketConn.
func serveDNS(conn net.Conn, answers map[string]netip.Addr) {
	defer conn.Close()
	for {
		var size [2]byte
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(conn, query); err != nil {
			return
		}
		var message dnsmessage.Message
		if err := message.Unpack(query); err != nil || len(message.Questions) != 1 {
			return
		}
		question := message.Questions[0]
		reply := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: message.ID, Response: true, RecursionAvailable: true},
			Questions: message.Questions,
		}
		addr, known := answers[strings.ToLower(question.Name.String())]
		header := dnsmessage.ResourceHeader{Name: question.Name, Type: question.Type, Class: question.Class, TTL: 1}
		switch {
		case !known:
			reply.RCode = dnsmessage.RCodeNameError
		case question.Type == dnsmessage.TypeA && addr.Is4():
			reply.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AResource{A: addr.As4()}}}
		case question.Type == dnsmessage.TypeAAAA && addr.Is6():
			reply.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AAAAResource{AAAA: addr.As16()}}}
		}
		packed, err := reply.Pack()
		if err != nil {
			return
		}
		if _, err := conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(packed))), packed...)); err != nil {
			return
		}
	}
}

// Proxy is an HTTP proxy on a real local listener that records the target host
// of each request. It answers plain HTTP requests itself with 200 and refuses
// CONNECT, so an HTTPS client fails after the request has been recorded.
type Proxy struct {
	URL string

	mu      sync.Mutex
	targets []string
}

// NewProxy starts a Proxy that is closed when the test ends.
func NewProxy(t testing.TB) *Proxy {
	t.Helper()
	proxy := &Proxy{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		proxy.mu.Lock()
		proxy.targets = append(proxy.targets, host)
		proxy.mu.Unlock()
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(server.Close)
	proxy.URL = server.URL
	return proxy
}

// Hits returns how many requests for host reached the proxy.
func (p *Proxy) Hits(host string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	hits := 0
	for _, target := range p.targets {
		if strings.EqualFold(target, host) {
			hits++
		}
	}
	return hits
}

// SetProxyEnv points HTTP_PROXY and HTTPS_PROXY at proxyURL and clears NO_PROXY.
func SetProxyEnv(t testing.TB, proxyURL string) {
	t.Helper()
	// Clear first: on Windows both cases of a name are one variable.
	for _, name := range []string{"NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "REQUEST_METHOD"} {
		t.Setenv(name, "")
	}
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY"} {
		t.Setenv(name, proxyURL)
	}
}

// CheckClient drives one integration client through a real proxy listener in
// each proxying mode of APEXLOAD_INTEGRATION_PROXY. The clients' own dial guard
// refuses a loopback proxy in off mode, so that mode is tested in pkg/netpolicy.
// call must build the client from the
// current environment, send one request to host, and return its error.
func CheckClient(t *testing.T, label string, call func(t *testing.T, host string) error, hostSuffix string) {
	t.Helper()
	public, private, unknown := "public-"+label+hostSuffix, "private-"+label+hostSuffix, "unknown-"+label+hostSuffix
	UseResolver(t, map[string]string{public: "93.184.216.34", private: "10.20.30.40"})
	for _, tc := range []struct {
		mode, host string
		proxied    bool
		wantErr    string
	}{
		{"env", public, true, ""},
		{"env", private, false, ""},
		{"env", unknown, true, ""},
		{"env-strict", public, true, ""},
		{"env-strict", private, false, ""},
		{"env-strict", unknown, false, "APEXLOAD_INTEGRATION_PROXY=env-strict"},
	} {
		t.Run(tc.mode+"/"+tc.host, func(t *testing.T) {
			proxy := NewProxy(t)
			SetProxyEnv(t, proxy.URL)
			t.Setenv("APEXLOAD_INTEGRATION_PROXY", tc.mode)
			err := call(t, tc.host)
			if got := proxy.Hits(tc.host) > 0; got != tc.proxied {
				t.Fatalf("request reached the proxy = %v, want %v (err=%v)", got, tc.proxied, err)
			}
			if !tc.proxied && err == nil {
				t.Fatal("a refused request returned no error")
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want it to name %q", err, tc.wantErr)
			}
		})
	}
}
