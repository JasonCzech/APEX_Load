package api

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review M1: the dedicated peer listener serves the peer hop only. A request
// without a peer envelope (plain, with an unsent body, or a WebSocket upgrade)
// is answered 404 without its body being read, and a forged envelope 401;
// internal commands, forwarded requests and forwarded WebSocket upgrades,
// which all carry a verified envelope, are served.
func TestPeerListenerServesOnlyVerifiedPeerRequests(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
	store, _, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	primary.srv.peerListenAddr = "127.0.0.1:0"
	if err := primary.srv.startPeerListener(); err != nil {
		t.Fatalf("startPeerListener: %v", err)
	}
	t.Cleanup(primary.srv.stopPeerListener)
	primary.srv.openPeerListener()
	peerAddr := primary.srv.PeerBoundAddr()

	now := time.Now().UTC()
	testID := "m1-peer-listener-stream"
	if err := store.SaveTest(&storage.TestRecord{ID: testID, ProjectID: storage.DefaultProjectID, Name: "M1", Status: "RUNNING", StartTime: now, Groups: []any{}}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[testID] = &ManagedTest{ID: testID, ProjectID: storage.DefaultProjectID, Name: "M1", Status: "RUNNING", CreatedAt: now}
	primary.srv.runner.mu.Unlock()
	streamPath := "/api/v1/tests/" + testID + "/stream"

	client := &http.Client{Timeout: 5 * time.Second}
	status := func(req *http.Request) int {
		t.Helper()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", req.Method, req.URL, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	t.Run("unenveloped request refused", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+peerAddr+"/api/v1/system/health", nil)
		if code := status(req); code != http.StatusNotFound {
			t.Fatalf("unenveloped GET on the peer listener = %d, want 404", code)
		}
	})

	t.Run("unenveloped request refused before its body is read", func(t *testing.T) {
		conn, err := net.DialTimeout("tcp", peerAddr, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		// Headers only: a handler that read the body would wait for 1 MiB.
		if _, err := fmt.Fprintf(conn, "POST /api/v1/scripts HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 1048576\r\n\r\n", peerAddr); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("no answer without the body: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("unenveloped POST without its body = %d, want 404", resp.StatusCode)
		}
	})

	t.Run("unenveloped WebSocket upgrade refused", func(t *testing.T) {
		conn, resp, err := websocket.DefaultDialer.Dial("ws://"+peerAddr+streamPath, nil)
		if err == nil {
			_ = conn.Close()
			t.Fatal("unenveloped WebSocket upgrade on the peer listener succeeded")
		}
		if resp == nil || resp.StatusCode != http.StatusNotFound {
			t.Fatalf("unenveloped WebSocket upgrade = (%+v, %v), want 404", resp, err)
		}
	})

	t.Run("forged envelope refused", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+peerAddr+"/api/v1/system/health", nil)
		forgedPeerHeaders(req, primary.srv.controllerID)
		if code := status(req); code != http.StatusUnauthorized {
			t.Fatalf("forged envelope on the peer listener = %d, want 401", code)
		}
	})

	t.Run("internal command served", func(t *testing.T) {
		var resp map[string]any
		code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, peerAddr, "mirror-wake", map[string]any{}, &resp, 4096)
		if err != nil || code != http.StatusOK {
			t.Fatalf("internal command on the peer listener = (%d, %v), want 200", code, err)
		}
	})

	// The standby side of a forward: what withOwnerRouting does for a request
	// owned by the primary.
	forwarder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, err := standby.srv.forwardRequestToPeer(w, r, slotOwnerTarget{ControllerID: primary.srv.controllerID, PeerAddr: peerAddr, Slot: 0}); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(forwarder.Close)

	t.Run("forwarded request served", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, forwarder.URL+"/api/v1/system/health", nil)
		if code := status(req); code != http.StatusOK {
			t.Fatalf("forwarded GET through the peer listener = %d, want 200", code)
		}
	})

	t.Run("forwarded WebSocket upgrade served", func(t *testing.T) {
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(forwarder.URL, "http")+streamPath, nil)
		if err != nil {
			t.Fatalf("forwarded WebSocket through the peer listener failed (resp=%+v): %v", resp, err)
		}
		_ = conn.Close()
	})
}

// Review L1: the peer listener picks up a renewed certificate without a
// restart and keeps the last good pair when the files on disk do not load.
func TestPeerListenerReloadsRenewedCertificate(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
	dir := t.TempDir()
	ca := newSO36CA(t, "apexload-controller-peer-ca")
	certPath, keyPath, first := ca.issue(t, dir, "peer", so36PeerServerName)
	srv := NewServer(ServerConfig{
		Addr: "127.0.0.1:0", ScaleOutEnabled: true, ScaleOutMaxSlots: 2,
		ScaleOutPeerListenAddr: "127.0.0.1:0", ScaleOutPeerTLSCertFile: certPath, ScaleOutPeerTLSKeyFile: keyPath,
	})
	if err := srv.startPeerListener(); err != nil {
		t.Fatalf("startPeerListener: %v", err)
	}
	t.Cleanup(srv.stopPeerListener)
	srv.openPeerListener()

	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	served := func() *big.Int {
		t.Helper()
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", srv.PeerBoundAddr(), &tls.Config{
			MinVersion: tls.VersionTLS12, RootCAs: pool, ServerName: so36PeerServerName,
		})
		if err != nil {
			t.Fatalf("TLS handshake with the peer listener: %v", err)
		}
		defer conn.Close()
		return conn.ConnectionState().PeerCertificates[0].SerialNumber
	}
	serial := func(pair tls.Certificate) *big.Int {
		t.Helper()
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return leaf.SerialNumber
	}
	if got, want := served(), serial(first); got.Cmp(want) != 0 {
		t.Fatalf("served serial %v, want the initial certificate %v", got, want)
	}

	// A renewal swaps new files in, as the kubelet does for a Secret volume.
	newCert, newKey, second := ca.issue(t, t.TempDir(), "peer", so36PeerServerName)
	if err := os.Rename(newKey, keyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newCert, certPath); err != nil {
		t.Fatal(err)
	}
	time.Sleep(peerKeyReloadThrottle + 200*time.Millisecond)
	if got, want := served(), serial(second); got.Cmp(want) != 0 {
		t.Fatalf("served serial %v after renewal, want the renewed certificate %v", got, want)
	}

	// A broken update leaves the last good certificate in service.
	if err := os.WriteFile(certPath, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(peerKeyReloadThrottle + 200*time.Millisecond)
	if got, want := served(), serial(second); got.Cmp(want) != 0 {
		t.Fatalf("served serial %v after a broken update, want the last good certificate %v", got, want)
	}
}

// Review L-a: with a peer CA configured, a renewed pair is served only when it
// passes the startup check, that is, it chains to the CA and covers the name
// peers verify (the peer TLS server name, else the host this controller
// advertises). A renewal peers would refuse leaves the previous pair in
// service.
func TestPeerListenerReloadRefusesRenewalPeersWouldReject(t *testing.T) {
	for _, tc := range []struct {
		name       string
		serverName string
		// verifiedName is the name the renewal must cover.
		verifiedName string
		// wrongName is a SAN peers would not accept.
		wrongName string
	}{
		{name: "peer TLS server name", serverName: so36PeerServerName, verifiedName: so36PeerServerName, wrongName: "apexload.example.net"},
		{name: "advertised host", verifiedName: "127.0.0.1", wrongName: so36PeerServerName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
			dir := t.TempDir()
			ca := newSO36CA(t, "apexload-controller-peer-ca")
			otherCA := newSO36CA(t, "another-ca")
			certPath, keyPath, first := ca.issue(t, dir, "peer", tc.verifiedName)
			srv := NewServer(ServerConfig{
				Addr: "127.0.0.1:0", ScaleOutEnabled: true, ScaleOutMaxSlots: 2,
				ScaleOutPeerListenAddr: "127.0.0.1:0", ScaleOutPeerTLSCertFile: certPath, ScaleOutPeerTLSKeyFile: keyPath,
				ScaleOutPeerCAFile: writeSO36CAFile(t, dir, ca), ScaleOutPeerTLSServerName: tc.serverName,
			})
			if err := srv.startPeerListener(); err != nil {
				t.Fatalf("startPeerListener: %v", err)
			}
			t.Cleanup(srv.stopPeerListener)
			srv.openPeerListener()

			// The probe trusts anything, so it sees whatever is served.
			served := func() *big.Int {
				t.Helper()
				conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", srv.PeerBoundAddr(), &tls.Config{
					MinVersion: tls.VersionTLS12, InsecureSkipVerify: true,
				})
				if err != nil {
					t.Fatalf("TLS handshake with the peer listener: %v", err)
				}
				defer conn.Close()
				return conn.ConnectionState().PeerCertificates[0].SerialNumber
			}
			serial := func(pair tls.Certificate) *big.Int {
				t.Helper()
				leaf, err := x509.ParseCertificate(pair.Certificate[0])
				if err != nil {
					t.Fatal(err)
				}
				return leaf.SerialNumber
			}
			renew := func(issuer so36CA, san string) tls.Certificate {
				t.Helper()
				newCert, newKey, pair := issuer.issue(t, t.TempDir(), "peer", san)
				if err := os.Rename(newKey, keyPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(newCert, certPath); err != nil {
					t.Fatal(err)
				}
				time.Sleep(peerKeyReloadThrottle + 200*time.Millisecond)
				return pair
			}
			if got, want := served(), serial(first); got.Cmp(want) != 0 {
				t.Fatalf("served serial %v, want the initial certificate %v", got, want)
			}

			renew(otherCA, tc.verifiedName)
			if got, want := served(), serial(first); got.Cmp(want) != 0 {
				t.Fatalf("served serial %v after a renewal from another CA, want the previous certificate %v", got, want)
			}
			renew(ca, tc.wrongName)
			if got, want := served(), serial(first); got.Cmp(want) != 0 {
				t.Fatalf("served serial %v after a renewal without %q, want the previous certificate %v", got, tc.verifiedName, want)
			}
			good := renew(ca, tc.verifiedName)
			if got, want := served(), serial(good); got.Cmp(want) != 0 {
				t.Fatalf("served serial %v after a valid renewal, want the renewed certificate %v", got, want)
			}
		})
	}
}

// Review L4: an APEXLOAD_CONTROLLER_INTERNAL_ADDR host name that names this
// controller (its host name, or a name resolving to its pod IP or loopback)
// on the API port is refused like the equivalent IP; a name resolving
// elsewhere, or not at all, is taken to be a NAT or proxy.
func TestInternalAddrHostNameNamingThisControllerRefused(t *testing.T) {
	t.Setenv("APEXLOAD_POD_IP", "10.0.0.7")
	resolved := map[string][]net.IPAddr{
		"ctrl-self.peers.internal": {{IP: net.ParseIP("10.0.0.7")}},
		"ctrl-loop.peers.internal": {{IP: net.ParseIP("127.0.0.1")}},
		"nat.peers.internal":       {{IP: net.ParseIP("10.9.9.9")}},
	}
	origLookup, origHostname := lookupAdvertisedHostIPs, osHostname
	t.Cleanup(func() { lookupAdvertisedHostIPs, osHostname = origLookup, origHostname })
	lookupAdvertisedHostIPs = func(_ context.Context, host string) ([]net.IPAddr, error) {
		if addrs, ok := resolved[host]; ok {
			return addrs, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	osHostname = func() (string, error) { return "apexload-controller-7d9f", nil }

	for _, self := range []string{
		"ctrl-self.peers.internal:8080",
		"ctrl-loop.peers.internal:8080",
		"apexload-controller-7d9f:8080",
		"APEXLOAD-CONTROLLER-7D9F.apexload-controller.apexload.svc.cluster.local:8080",
	} {
		t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", self)
		err := checkAdvertisedInternalAddrMatchesPeerListener("0.0.0.0:8090")
		if err == nil || !strings.Contains(err.Error(), "APEXLOAD_CONTROLLER_PEER_ADDR=api") {
			t.Fatalf("INTERNAL_ADDR %q (this controller by name, API port) = %v, want the refusal", self, err)
		}
	}
	for _, ok := range []string{"nat.peers.internal:18081", "unknown.peers.internal:8080", "ctrl-self.peers.internal:8090"} {
		t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", ok)
		if err := checkAdvertisedInternalAddrMatchesPeerListener("0.0.0.0:8090"); err != nil {
			t.Fatalf("INTERNAL_ADDR %q refused: %v", ok, err)
		}
	}
}
