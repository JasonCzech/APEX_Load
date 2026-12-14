package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// so36PeerServerName is the name peers verify on the peer certificate (the
// Helm default for namespace apexload).
const so36PeerServerName = "apexload-controller.apexload.svc.cluster.local"

type so36CA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newSO36CA(t *testing.T, commonName string) so36CA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return so36CA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue signs a server certificate for dnsName (an IP address goes in the IP
// SANs) and writes it and its key to dir, returning the paths and the loaded
// pair.
func (ca so36CA) issue(t *testing.T, dir, name, dnsName string) (string, string, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(dnsName); ip != nil {
		tmpl.DNSNames, tmpl.IPAddresses = nil, []net.IP{ip}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath, pair
}

func writeSO36CAFile(t *testing.T, dir string, ca so36CA) string {
	t.Helper()
	path := filepath.Join(dir, "peer-ca.crt")
	if err := os.WriteFile(path, ca.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// so36Recorder is a TLS listener that never answers as a controller: it
// records whether each handshake completed and every decrypted byte a client
// sends after it. It stands in for whatever answers at a peer address that is
// not a controller (a stale pod IP reused by another workload, a spoofed
// endpoint).
type so36Recorder struct {
	addr string

	mu         sync.Mutex
	handshakes []error
	received   bytes.Buffer
}

func startSO36Recorder(t *testing.T, cert tls.Certificate) *so36Recorder {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rec := &so36Recorder{addr: ln.Addr().String()}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				tc := tls.Server(conn, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
				hsErr := tc.Handshake()
				rec.mu.Lock()
				rec.handshakes = append(rec.handshakes, hsErr)
				rec.mu.Unlock()
				if hsErr != nil {
					return
				}
				buf := make([]byte, 4096)
				for {
					n, readErr := tc.Read(buf)
					rec.mu.Lock()
					rec.received.Write(buf[:n])
					headersDone := bytes.Contains(rec.received.Bytes(), []byte("\r\n\r\n"))
					rec.mu.Unlock()
					if headersDone {
						// Read the rest of what is already sent, then refuse.
						_ = tc.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
						for {
							n, err := tc.Read(buf)
							rec.mu.Lock()
							rec.received.Write(buf[:n])
							rec.mu.Unlock()
							if err != nil {
								break
							}
						}
						_, _ = io.WriteString(tc, "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
						return
					}
					if readErr != nil {
						return
					}
				}
			}()
		}
	}()
	return rec
}

func (r *so36Recorder) snapshot() ([]error, []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.handshakes...), append([]byte(nil), r.received.Bytes()...)
}

// SO-36: with peer TLS configured, a controller that dials a peer address
// answered by a listener whose certificate does not chain to the peer CA
// aborts the TLS handshake, so no request byte (headers, the user's
// credentials, body, peer envelope) reaches that listener. The same recorder
// with a certificate from the peer CA does receive them, which shows the
// recorder would have seen a leak.
func TestSO36PeerTLSRefusesUnverifiedReceiverBeforeAnyRequestBytes(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT", "3s")
	dir := t.TempDir()
	peerCA := newSO36CA(t, "apexload-controller-peer-ca")
	rogueCA := newSO36CA(t, "rogue-ca")
	peerCertPath, peerKeyPath, peerPair := peerCA.issue(t, dir, "peer", so36PeerServerName)
	_, _, roguePair := rogueCA.issue(t, dir, "rogue", so36PeerServerName)
	caPath := writeSO36CAFile(t, dir, peerCA)

	key := bytes.Repeat([]byte{0x36}, 32)
	_, primary, standby, _, _ := startReauditPeerPair(t, key, nil, key, nil)
	// The receiver serves the peer hop on its own listener with the peer-only
	// certificate; the sender trusts only the peer CA.
	primary.srv.peerListenAddr = "127.0.0.1:0"
	primary.srv.peerTLSCertFile, primary.srv.peerTLSKeyFile = peerCertPath, peerKeyPath
	if err := primary.srv.startPeerListener(); err != nil {
		t.Fatalf("startPeerListener: %v", err)
	}
	t.Cleanup(primary.srv.stopPeerListener)
	primary.srv.openPeerListener()
	standby.srv.scaleOutPeerCAFile = caPath
	standby.srv.scaleOutPeerTLSServerName = so36PeerServerName

	const secretToken = "Bearer so36-user-credential"
	const secretBody = `{"so36_secret":"forwarded-body"}`
	forward := func(addr string) error {
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/mirror-wake", strings.NewReader(secretBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", secretToken)
		rec := httptest.NewRecorder()
		_, _, transportErr := standby.srv.forwardRequestToPeer(rec, req, slotOwnerTarget{ControllerID: primary.srv.controllerID, PeerAddr: addr, Slot: 0})
		if transportErr == nil && rec.Code != http.StatusOK {
			return errors.New("forward answered " + http.StatusText(rec.Code))
		}
		return transportErr
	}

	// The real controller with the peer CA's certificate serves the hop.
	var resp map[string]any
	if code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, primary.srv.PeerBoundAddr(), "mirror-wake", map[string]any{}, &resp, 4096); err != nil || code != http.StatusOK {
		t.Fatalf("internal command over peer TLS = (%d, %v), want 200", code, err)
	}
	if err := forward(primary.srv.PeerBoundAddr()); err != nil {
		t.Fatalf("forwarded request over peer TLS: %v", err)
	}

	// A listener with a certificate for the right name from another CA.
	rogue := startSO36Recorder(t, roguePair)
	if err := forward(rogue.addr); err == nil {
		t.Fatal("forward to a listener outside the peer CA succeeded")
	}
	if code, _, err := standby.srv.postInternalPeerCommandToControllerAddr(context.Background(), primary.srv.controllerID, rogue.addr, "mirror-wake", map[string]any{"so36_secret": "internal-command"}, &resp, 4096); err == nil || code == http.StatusOK {
		t.Fatalf("internal command to a listener outside the peer CA = (%d, %v), want a failure", code, err)
	}
	handshakes, received := rogue.snapshot()
	if len(handshakes) == 0 {
		t.Fatal("the sender never dialed the rogue listener; the test proves nothing")
	}
	for i, hsErr := range handshakes {
		if hsErr == nil {
			t.Fatalf("handshake %d with the rogue listener completed", i)
		}
	}
	if len(received) != 0 {
		t.Fatalf("rogue listener received %d request bytes before the sender verified it: %q", len(received), received)
	}

	// Contrast: the same recorder with a certificate from the peer CA gets the
	// request, credentials and body, so an empty capture above is meaningful.
	trusted := startSO36Recorder(t, peerPair)
	_ = forward(trusted.addr)
	_, trustedReceived := trusted.snapshot()
	for _, want := range []string{secretToken, secretBody} {
		if !bytes.Contains(trustedReceived, []byte(want)) {
			t.Fatalf("trusted recorder did not capture %q (captured %q); the rogue check would be vacuous", want, trustedReceived)
		}
	}
}

// SO-36: the peer transport trusts only the configured peer CA, not the
// system roots, so a publicly trusted certificate for the peer name does not
// pass as a controller.
func TestSO36PeerTransportTrustsOnlyThePeerCA(t *testing.T) {
	dir := t.TempDir()
	ca := newSO36CA(t, "apexload-controller-peer-ca")
	caPath := writeSO36CAFile(t, dir, ca)
	srv := &Server{scaleOutPeerCAFile: caPath, scaleOutPeerTLSServerName: so36PeerServerName}
	tr, err := srv.buildPeerHTTPTransport(time.Second)
	if err != nil {
		t.Fatalf("buildPeerHTTPTransport: %v", err)
	}
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.RootCAs == nil {
		t.Fatal("peer transport has no root CA pool")
	}
	want := x509.NewCertPool()
	want.AddCert(ca.cert)
	if !tr.TLSClientConfig.RootCAs.Equal(want) {
		t.Fatal("peer transport trusts more than the peer CA (system roots added)")
	}
	if tr.TLSClientConfig.ServerName != so36PeerServerName {
		t.Fatalf("peer transport ServerName = %q, want %q", tr.TLSClientConfig.ServerName, so36PeerServerName)
	}
}

// SO-36: the peer-only certificate turns the dedicated peer listener into
// TLS while the public API listener keeps serving plain HTTP; without it the
// peer listener keeps serving the controller's own certificate. The peer
// listener answers an unenveloped request with 404 (M1) after the TLS
// handshake, which is what these checks observe.
func TestSO36PeerOnlyCertificateServesOnlyThePeerListener(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
	dir := t.TempDir()
	peerCA := newSO36CA(t, "apexload-controller-peer-ca")
	peerCertPath, peerKeyPath, _ := peerCA.issue(t, dir, "peer", so36PeerServerName)
	apiCertPath, apiKeyPath, _ := peerCA.issue(t, dir, "api", "apexload.example.net")
	pool := x509.NewCertPool()
	pool.AddCert(peerCA.cert)
	tlsClient := func(serverName string) *http.Client {
		return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, RootCAs: pool, ServerName: serverName,
		}}}
	}
	plainClient := &http.Client{Timeout: 5 * time.Second}

	startServer := func(t *testing.T, cfg ServerConfig) *Server {
		t.Helper()
		srv := NewServer(cfg)
		done := make(chan error, 1)
		go func() { done <- srv.Start() }()
		deadline := time.Now().Add(10 * time.Second)
		for !srv.BoundAddrReady() && time.Now().Before(deadline) {
			select {
			case err := <-done:
				t.Fatalf("Start returned early: %v", err)
			case <-time.After(10 * time.Millisecond):
			}
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		})
		return srv
	}
	get := func(client *http.Client, url string) (int, error) {
		resp, err := client.Get(url)
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}

	t.Run("peer-only certificate", func(t *testing.T) {
		srv := startServer(t, ServerConfig{
			Addr: "127.0.0.1:0", ScaleOutEnabled: true, ScaleOutMaxSlots: 2,
			ScaleOutPeerListenAddr: "127.0.0.1:0", ScaleOutPeerTLSCertFile: peerCertPath, ScaleOutPeerTLSKeyFile: peerKeyPath,
		})
		if code, err := get(plainClient, "http://"+srv.BoundAddr()+"/api/v1/system/health"); err != nil || code != http.StatusOK {
			t.Fatalf("public API listener over plain HTTP = (%d, %v), want 200", code, err)
		}
		if code, err := get(tlsClient(so36PeerServerName), "https://"+srv.PeerBoundAddr()+"/api/v1/system/health"); err != nil || code != http.StatusNotFound {
			t.Fatalf("unenveloped request to the peer listener over TLS = (%d, %v), want a TLS answer of 404", code, err)
		}
		if code, err := get(plainClient, "http://"+srv.PeerBoundAddr()+"/api/v1/system/health"); err == nil && code == http.StatusNotFound {
			t.Fatal("peer listener answered plain HTTP although a peer certificate is configured")
		}
	})

	t.Run("controller certificate fallback", func(t *testing.T) {
		srv := startServer(t, ServerConfig{
			Addr: "127.0.0.1:0", ScaleOutEnabled: true, ScaleOutMaxSlots: 2, ScaleOutPeerListenAddr: "127.0.0.1:0",
			TLSCertFile: apiCertPath, TLSKeyFile: apiKeyPath,
		})
		if code, err := get(tlsClient("apexload.example.net"), "https://"+srv.PeerBoundAddr()+"/api/v1/system/health"); err != nil || code != http.StatusNotFound {
			t.Fatalf("peer listener with the controller certificate = (%d, %v), want a TLS answer of 404", code, err)
		}
	})

	t.Run("unloadable peer key pair refused", func(t *testing.T) {
		srv := NewServer(ServerConfig{
			Addr: "127.0.0.1:0", ScaleOutEnabled: true, ScaleOutMaxSlots: 2,
			ScaleOutPeerListenAddr: "127.0.0.1:0", ScaleOutPeerTLSCertFile: peerCertPath, ScaleOutPeerTLSKeyFile: apiKeyPath,
		})
		if err := srv.startPeerListener(); err == nil || !strings.Contains(err.Error(), "peer listener TLS keypair") {
			t.Fatalf("startPeerListener with a mismatched key = %v, want a refusal", err)
		}
		if srv.PeerBoundAddr() != "" {
			t.Fatal("refused peer listener was bound")
		}
	})
}
