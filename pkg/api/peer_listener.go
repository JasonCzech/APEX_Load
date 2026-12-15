package api

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
)

// The controller-to-controller hop (SO-67). With scale-out on, internal
// commands and forwarded requests are served on a dedicated peer listener
// (APEXLOAD_CONTROLLER_PEER_ADDR, ":8090" when unset) that no ingress-facing
// Service exposes, and the controller advertises that listener as its internal
// address. The public API listener then refuses every /internal/ path (in any
// encoding) with 404 and strips peer envelope headers without verifying them,
// so the public surface never runs peer verification at all. The peer
// listener in turn answers 404 to every request without a verified envelope,
// so it serves nothing but the peer hop. With the opt-out
// APEXLOAD_CONTROLLER_PEER_ADDR=api there is no peer listener and the API
// listener keeps serving the hop: /internal/ requires a verified envelope
// there (an unauthenticated request is refused before its body is read, see
// ensurePeerVerified). The peer listener serves TLS with the peer-only
// certificate (APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE), else with the
// controller's own certificate, else plain HTTP (SO-36).

type peerListenerContextKey struct{}

func (s *Server) peerListenerEnabled() bool {
	return s != nil && s.scaleOutEnabled && strings.TrimSpace(s.peerListenAddr) != ""
}

// PeerBoundAddr reports the dedicated peer listener's bound address, if any.
func (s *Server) PeerBoundAddr() string {
	if s == nil {
		return ""
	}
	s.boundAddrMu.RLock()
	defer s.boundAddrMu.RUnlock()
	return s.peerBoundAddr
}

func markPeerListenerConn(ctx context.Context, _ net.Conn) context.Context {
	return context.WithValue(ctx, peerListenerContextKey{}, true)
}

func requestOnPeerListener(r *http.Request) bool {
	if r == nil {
		return false
	}
	on, _ := r.Context().Value(peerListenerContextKey{}).(bool)
	return on
}

// isInternalPeerPath reports whether a request addresses the /internal/ tree
// under any spelling a proxy or the router might normalize to it: the decoded
// path, the raw (escaped) path decoded once more, and dot-segment or
// duplicate-slash variants, all compared case-insensitively.
func isInternalPeerPath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	candidates := []string{r.URL.Path, r.URL.RawPath, r.URL.EscapedPath(), r.RequestURI}
	for _, raw := range candidates {
		if raw == "" {
			continue
		}
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			raw = raw[:i]
		}
		p := raw
		for range 3 {
			if decoded, err := url.PathUnescape(p); err == nil && decoded != p {
				p = decoded
				continue
			}
			break
		}
		p = strings.ReplaceAll(p, "\\", "/")
		if !strings.HasPrefix(p, "/") {
			// An absolute-form request URI carries scheme and host.
			if u, err := url.Parse(p); err == nil && u.Path != "" {
				p = u.Path
			} else {
				p = "/" + p
			}
		}
		cleaned := strings.ToLower(path.Clean(p))
		if cleaned == "/internal" || strings.HasPrefix(cleaned, "/internal/") {
			return true
		}
	}
	return false
}

// guardPublicListener applies the public-listener rules when a dedicated peer
// listener is configured. It reports false after answering the request.
func (s *Server) guardPublicListener(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if !s.peerListenerEnabled() || requestOnPeerListener(r) {
		return r, true
	}
	if isInternalPeerPath(r) {
		writeError(w, http.StatusNotFound, "not found")
		return r, false
	}
	// Peer envelopes are only honored on the peer listener. A request that
	// carries one here was sent by a controller to the wrong port; serving it
	// stripped would run it unsigned, so the sender would report a retryable
	// failure for a call that already ran. Refuse it before it runs instead.
	if env := stripAndExtractPeerEnvelope(r); env.sawAny {
		writeError(w, http.StatusMisdirectedRequest, "controller peer requests are served only on the controller peer listener")
		return r, false
	}
	return r.WithContext(context.WithValue(r.Context(), peerVerifyCheckedContextKey{}, true)), true
}

// peerListenerRequestVerified refuses, with 404, a request on the dedicated
// peer listener that carries no verified peer envelope. The peer listener
// serves the peer hop only: without this, anything that can reach its port
// (it binds every interface) would reach the whole API around the public
// listener and whatever sits in front of it. ensurePeerVerified has already
// answered a request whose envelope does not verify, and an unenveloped
// request reaches this point without its body having been read. It reports
// false after answering the request.
func (s *Server) peerListenerRequestVerified(w http.ResponseWriter, r, verifiedReq *http.Request) bool {
	if !requestOnPeerListener(r) {
		return true
	}
	if _, isPeer := verifiedPeerFromContext(verifiedReq.Context()); isPeer {
		return true
	}
	writeError(w, http.StatusNotFound, "not found")
	return false
}

// startPeerListener binds the dedicated peer listener and starts serving it
// behind a startup gate. It is a no-op unless scale-out is on and a peer
// listen address is configured. The listener accepts no connection until
// openPeerListener runs, which Start does together with the API listener once
// the controller is ready; stopPeerListener tears it down when startup fails.
func (s *Server) startPeerListener() error {
	if !s.peerListenerEnabled() {
		return nil
	}
	addr := strings.TrimSpace(s.peerListenAddr)
	apiAddr := ""
	if s.httpServer != nil {
		apiAddr = s.httpServer.Addr
	}
	// Compared by port: ":8090" and "0.0.0.0:8090" are the same listener.
	if err := (config.ControllerScaleOutConfig{Enabled: true, PeerListenAddr: addr}).ValidatePeerListenerPorts(apiAddr, s.metricsAddr); err != nil {
		return err
	}
	certFile, keyFile := s.peerListenerTLSFiles()
	var certReloader *peerCertificateReloader
	if certFile != "" {
		verify, err := s.peerCertificateReloadCheck()
		if err != nil {
			return err
		}
		reloader, err := newPeerCertificateReloader(certFile, keyFile, verify)
		if err != nil {
			return fmt.Errorf("load controller peer listener TLS keypair: %w", err)
		}
		certReloader = reloader
	}
	peerServer := &http.Server{
		Addr:           addr,
		Handler:        s.httpServer.Handler,
		ReadTimeout:    s.httpServer.ReadTimeout,
		WriteTimeout:   s.httpServer.WriteTimeout,
		IdleTimeout:    s.httpServer.IdleTimeout,
		MaxHeaderBytes: s.httpServer.MaxHeaderBytes,
		ErrorLog:       httpServerErrorLog(),
		ConnContext:    markPeerListenerConn,
	}
	if certReloader != nil {
		// L1: the pair is re-read when its files change, so a renewed
		// certificate (cert-manager, a Secret update) needs no restart.
		peerServer.TLSConfig = &tls.Config{GetCertificate: certReloader.GetCertificate}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("controller peer listener %s: %w", addr, err)
	}
	if err := checkAdvertisedInternalAddrMatchesPeerListener(listener.Addr().String()); err != nil {
		_ = listener.Close()
		return err
	}
	gate := newStartupGateListener(listener)
	s.metricsServerMu.Lock()
	if s.peerServerStopped {
		s.metricsServerMu.Unlock()
		_ = listener.Close()
		return http.ErrServerClosed
	}
	s.peerServer = peerServer
	s.peerGate = gate
	s.metricsServerMu.Unlock()
	s.boundAddrMu.Lock()
	s.peerBoundAddr = listener.Addr().String()
	s.boundAddrMu.Unlock()
	if !s.launchBackground(func() {
		var serveErr error
		if certReloader != nil {
			serveErr = peerServer.ServeTLS(gate, "", "")
		} else {
			serveErr = peerServer.Serve(gate)
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			slog.Error("controller peer listener error", "err", serveErr)
		}
	}) {
		s.stopPeerListener()
		return http.ErrServerClosed
	}
	return nil
}

// peerListenerTLSFiles returns the certificate the dedicated peer listener
// serves: the peer-only pair when configured, else the controller's own pair
// (both empty for plain HTTP).
func (s *Server) peerListenerTLSFiles() (string, string) {
	if s == nil {
		return "", ""
	}
	if s.peerTLSCertFile != "" {
		return s.peerTLSCertFile, s.peerTLSKeyFile
	}
	return s.tlsCertFile, s.tlsKeyFile
}

// peerCertificateReloadCheck returns the check a renewed peer listener pair
// must pass before it is served (L-a): with a peer CA configured, the startup
// check (config.VerifyControllerPeerCertificate) against that CA for the name
// peers verify, which is the peer TLS server name or else the host of the
// address this controller advertises. It returns nil without a peer CA. The CA
// is read once, as peers read theirs, so a new CA needs a restart.
func (s *Server) peerCertificateReloadCheck() (func(tls.Certificate) error, error) {
	caFile := strings.TrimSpace(s.scaleOutPeerCAFile)
	if caFile == "" {
		return nil, nil
	}
	roots, err := config.LoadControllerPeerCAPool(caFile)
	if err != nil {
		return nil, fmt.Errorf("invalid APEXLOAD_CONTROLLER_PEER_CA_FILE: %w", err)
	}
	return func(pair tls.Certificate) error {
		name := strings.TrimSpace(s.scaleOutPeerTLSServerName)
		if name == "" {
			if host, _, splitErr := net.SplitHostPort(s.controllerInternalAddress()); splitErr == nil {
				name = host
			}
		}
		if err := config.VerifyControllerPeerCertificate(pair, roots, name); err != nil {
			if name != "" {
				return fmt.Errorf("the renewed certificate does not verify against APEXLOAD_CONTROLLER_PEER_CA_FILE for %q, so peers would refuse it: %w", name, err)
			}
			return fmt.Errorf("the renewed certificate does not verify against APEXLOAD_CONTROLLER_PEER_CA_FILE, so peers would refuse it: %w", err)
		}
		return nil
	}, nil
}

// openPeerListener lets the peer listener accept connections. Start calls it
// with the API listener's gate, after the controller finished starting.
func (s *Server) openPeerListener() {
	s.metricsServerMu.Lock()
	gate := s.peerGate
	s.metricsServerMu.Unlock()
	if gate != nil {
		gate.open()
		slog.Info("controller peer listener started", "addr", s.peerListenAddr, "bound_addr", s.PeerBoundAddr())
	}
}

// stopPeerListener closes a peer listener whose controller failed to start
// (or is shutting down), so it never serves without the API listener.
func (s *Server) stopPeerListener() {
	s.metricsServerMu.Lock()
	peerServer, gate := s.peerServer, s.peerGate
	s.peerServer, s.peerGate = nil, nil
	s.metricsServerMu.Unlock()
	if gate != nil {
		gate.abort()
	}
	if peerServer != nil {
		_ = peerServer.Close()
	}
	s.boundAddrMu.Lock()
	s.peerBoundAddr = ""
	s.boundAddrMu.Unlock()
}

// checkAdvertisedInternalAddrMatchesPeerListener refuses to start when
// APEXLOAD_CONTROLLER_INTERNAL_ADDR points peers at this controller itself
// (its pod IP, a local interface address, loopback, an empty/wildcard host,
// or a host name that is this host's name or resolves to one of those) on a
// port other than the peer listener's: peers would reach the
// public listener, which does not serve the peer hop. Any other host (a NAT
// or proxy in front of the peer port, e.g. a toxiproxy lab) may legitimately
// map another port, so a mismatch there is only logged.
func checkAdvertisedInternalAddrMatchesPeerListener(peerBound string) error {
	configured := strings.TrimSpace(os.Getenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR"))
	if configured == "" {
		return nil
	}
	// A bound address that is not host:port leaves nothing to compare.
	peerPort := ""
	if _, port, splitErr := net.SplitHostPort(peerBound); splitErr == nil {
		peerPort = port
	}
	if peerPort == "" {
		return nil
	}
	advertisedHost, advertisedPort, err := net.SplitHostPort(configured)
	if err != nil {
		return fmt.Errorf("APEXLOAD_CONTROLLER_INTERNAL_ADDR %q must be host:port", configured)
	}
	if advertisedPort == peerPort {
		return nil
	}
	if advertisedHostIsThisController(advertisedHost) {
		return fmt.Errorf("APEXLOAD_CONTROLLER_INTERNAL_ADDR %q names this controller on port %s, but its peer listener (APEXLOAD_CONTROLLER_PEER_ADDR, default :8090 with scale-out) is on port %s; peers cannot use the public API port. Advertise the peer port, or set APEXLOAD_CONTROLLER_PEER_ADDR=api to serve the peer hop on the API listener", configured, advertisedPort, peerPort)
	}
	slog.Warn("APEXLOAD_CONTROLLER_INTERNAL_ADDR port differs from the controller peer listener port; this is only correct when a NAT or proxy at that address forwards to the peer port", "internal_addr", configured, "peer_port", peerPort)
	return nil
}

func advertisedHostIsThisController(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return advertisedIPIsThisController(ip)
	}
	// L4: a host name names this controller when it is this host's name (or
	// a name under it, such as a StatefulSet pod's FQDN) or resolves to one
	// of its addresses; otherwise it is taken to be a NAT or proxy.
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	if hostname, err := osHostname(); err == nil {
		hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
		if hostname != "" && (name == hostname || strings.HasPrefix(name, hostname+".")) {
			return true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), advertisedHostLookupTimeout)
	defer cancel()
	addrs, err := lookupAdvertisedHostIPs(ctx, host)
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if advertisedIPIsThisController(a.IP) {
			return true
		}
	}
	return false
}

// advertisedHostLookupTimeout bounds the startup lookup of an advertised
// internal host name.
const advertisedHostLookupTimeout = 2 * time.Second

// Overridden in tests.
var (
	lookupAdvertisedHostIPs = net.DefaultResolver.LookupIPAddr
	osHostname              = os.Hostname
)

func advertisedIPIsThisController(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsUnspecified() || ip.IsLoopback() {
		return true
	}
	for _, envKey := range []string{"APEXLOAD_POD_IP", "POD_IP"} {
		if podIP := net.ParseIP(strings.TrimSpace(os.Getenv(envKey))); podIP != nil && podIP.Equal(ip) {
			return true
		}
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// peerCertificateReloader serves the dedicated peer listener's certificate
// and re-reads it when its files change on disk (checked at most once per
// reloadEvery, on new handshakes), keeping the last pair that loaded and
// passed verify when a new one does not.
type peerCertificateReloader struct {
	certFile    string
	keyFile     string
	reloadEvery time.Duration
	// verify, when set, must accept a renewed pair before it is served.
	verify func(tls.Certificate) error

	mu        sync.Mutex
	cert      *tls.Certificate
	certStamp peerFileStamp
	keyStamp  peerFileStamp
	lastCheck time.Time
	lastWarn  time.Time
}

type peerFileStamp struct {
	info    os.FileInfo
	modTime time.Time
	size    int64
}

func statPeerFile(path string) (peerFileStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		return peerFileStamp{}, err
	}
	return peerFileStamp{info: recordFileIdentity(info), modTime: info.ModTime(), size: info.Size()}, nil
}

func (a peerFileStamp) same(b peerFileStamp) bool {
	return a.info != nil && b.info != nil && os.SameFile(a.info, b.info) && a.modTime.Equal(b.modTime) && a.size == b.size
}

func newPeerCertificateReloader(certFile, keyFile string, verify func(tls.Certificate) error) (*peerCertificateReloader, error) {
	r := &peerCertificateReloader{certFile: certFile, keyFile: keyFile, reloadEvery: peerKeyReloadThrottle, verify: verify}
	certStamp, certErr := statPeerFile(certFile)
	keyStamp, keyErr := statPeerFile(keyFile)
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	r.cert = &pair
	if certErr == nil && keyErr == nil {
		r.certStamp, r.keyStamp = certStamp, keyStamp
	}
	r.lastCheck = time.Now()
	return r, nil
}

// GetCertificate implements tls.Config.GetCertificate.
func (r *peerCertificateReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := time.Now(); now.Sub(r.lastCheck) >= r.reloadEvery {
		r.lastCheck = now
		r.reloadIfChangedLocked(now)
	}
	return r.cert, nil
}

func (r *peerCertificateReloader) reloadIfChangedLocked(now time.Time) {
	certStamp, certErr := statPeerFile(r.certFile)
	keyStamp, keyErr := statPeerFile(r.keyFile)
	if certErr == nil && keyErr == nil && certStamp.same(r.certStamp) && keyStamp.same(r.keyStamp) {
		return
	}
	err := errors.Join(certErr, keyErr)
	if err == nil {
		var pair tls.Certificate
		if pair, err = tls.LoadX509KeyPair(r.certFile, r.keyFile); err == nil && r.verify != nil {
			err = r.verify(pair)
		}
		if err == nil {
			r.cert = &pair
			r.certStamp, r.keyStamp = certStamp, keyStamp
			slog.Info("controller peer listener TLS certificate reloaded", "cert_file", r.certFile)
			return
		}
	}
	// The stamps stay as they were, so a half-written update, or a pair that
	// fails verify, is read again on the next check until it is replaced; the
	// warning is rate-limited.
	if now.Sub(r.lastWarn) >= time.Minute {
		r.lastWarn = now
		slog.Warn("controller peer listener TLS certificate did not reload; serving the previous certificate", "cert_file", r.certFile, "key_file", r.keyFile, "err", err)
	}
}
