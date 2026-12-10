package api

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
)

// The controller-to-controller hop (SO-67). With scale-out on and
// APEXLOAD_CONTROLLER_PEER_ADDR set, internal commands and forwarded requests
// are served on a dedicated peer listener that no ingress-facing Service
// exposes, and the controller advertises that listener as its internal
// address. The public API listener then refuses every /internal/ path (in any
// encoding) with 404 and strips peer envelope headers without verifying them,
// so the public surface never runs peer verification at all. Without a peer
// listener, the API listener keeps serving the hop: /internal/ requires a
// verified envelope there (an unauthenticated request is refused before its
// body is read, see ensurePeerVerified).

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
	if s.httpServer != nil && strings.TrimSpace(s.httpServer.Addr) == addr && !strings.HasSuffix(addr, ":0") {
		return fmt.Errorf("controller peer listener %s must differ from the API listener", addr)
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
	certFile, keyFile := s.tlsCertFile, s.tlsKeyFile
	if !s.launchBackground(func() {
		var serveErr error
		if certFile != "" {
			serveErr = peerServer.ServeTLS(gate, certFile, keyFile)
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
// (its pod IP, a local interface address, loopback, or an empty/wildcard
// host) on a port other than the peer listener's: peers would reach the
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
		return fmt.Errorf("APEXLOAD_CONTROLLER_INTERNAL_ADDR %q names this controller on port %s, but its peer listener (APEXLOAD_CONTROLLER_PEER_ADDR) is on port %s; peers cannot use the public API port", configured, advertisedPort, peerPort)
	}
	slog.Warn("APEXLOAD_CONTROLLER_INTERNAL_ADDR port differs from the controller peer listener port; this is only correct when a NAT or proxy at that address forwards to the peer port", "internal_addr", configured, "peer_port", peerPort)
	return nil
}

func advertisedHostIsThisController(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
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
