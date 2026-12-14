package config

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/keywrap"
)

const (
	// DefaultControllerScaleOutMaxSlots is the default upper bound on active
	// controller execution slots when scale-out is enabled (owner decision D5/Q1).
	DefaultControllerScaleOutMaxSlots = 8
	// MaxAllowedControllerScaleOutSlots bounds APEXLOAD_CONTROLLER_MAX_SLOTS to a
	// safe cluster range.
	MaxAllowedControllerScaleOutSlots = 64
	// DefaultControllerScaleOutStandbys is the default warm-standby count kept
	// beyond occupied slots (owner decision D4).
	DefaultControllerScaleOutStandbys = 1
	// MaxAllowedControllerScaleOutStandbys bounds APEXLOAD_CONTROLLER_STANDBYS.
	MaxAllowedControllerScaleOutStandbys = 64
	// DefaultControllerPeerListenAddr is the dedicated controller-to-controller
	// listener a scale-out controller serves when APEXLOAD_CONTROLLER_PEER_ADDR
	// is unset (SO-67).
	DefaultControllerPeerListenAddr = ":8090"
	// ControllerPeerAddrAPI is the APEXLOAD_CONTROLLER_PEER_ADDR value
	// (case-insensitive) that keeps the peer hop on the API listener.
	ControllerPeerAddrAPI = "api"
)

// ControllerScaleOutConfig captures multi-controller scale-out startup
// configuration loaded from environment variables.
type ControllerScaleOutConfig struct {
	Enabled           bool
	Autoscaling       bool
	MaxSlots          int
	Standbys          int
	PeerKeyFile       string
	PeerScheme        string
	PeerCAFile        string
	PeerTLSServerName string
	// PeerListenAddr is the dedicated controller-to-controller listener:
	// APEXLOAD_CONTROLLER_PEER_ADDR, or DefaultControllerPeerListenAddr when
	// that is unset. Empty (APEXLOAD_CONTROLLER_PEER_ADDR=api) serves the
	// peer hop on the API listener.
	PeerListenAddr string
	// PeerListenAddrDefaulted reports that PeerListenAddr is the default
	// because APEXLOAD_CONTROLLER_PEER_ADDR is unset.
	PeerListenAddrDefaulted bool
	// PeerTLSCertFile and PeerTLSKeyFile (APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE
	// and APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE) are the certificate the
	// dedicated peer listener serves. Unset, it serves the controller's own
	// TLS certificate, if any. The API listener never uses them.
	PeerTLSCertFile string
	PeerTLSKeyFile  string
	// PeerMeshMTLS (APEXLOAD_CONTROLLER_PEER_MESH_MTLS) is the operator's
	// attestation that a service mesh provides mutual TLS between controller
	// pods, which satisfies the production peer-TLS rule without
	// application-level TLS on the peer hop.
	PeerMeshMTLS bool
}

// PeerKeyRing holds the active and optional previous HMAC keys loaded from
// APEXLOAD_CONTROLLER_PEER_KEY_FILE.
type PeerKeyRing struct {
	Active   []byte
	Previous []byte
}

// LoadControllerScaleOutConfig resolves controller scale-out settings from
// getenv with strict parsing (invalid values fail rather than falling back).
func LoadControllerScaleOutConfig(getenv func(string) string) (ControllerScaleOutConfig, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cfg := ControllerScaleOutConfig{
		MaxSlots: DefaultControllerScaleOutMaxSlots,
		Standbys: DefaultControllerScaleOutStandbys,
	}
	var err error
	if cfg.Enabled, err = parseStrictBoolEnv("APEXLOAD_CONTROLLER_SCALE_OUT", getenv("APEXLOAD_CONTROLLER_SCALE_OUT")); err != nil {
		return ControllerScaleOutConfig{}, err
	}
	if !cfg.Enabled {
		return cfg, nil
	}
	if cfg.Autoscaling, err = parseStrictBoolEnv("APEXLOAD_CONTROLLER_AUTOSCALING", getenv("APEXLOAD_CONTROLLER_AUTOSCALING")); err != nil {
		return ControllerScaleOutConfig{}, err
	}
	if raw := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_MAX_SLOTS")); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_MAX_SLOTS=%q must be an integer: %w", raw, convErr)
		}
		if parsed < 1 || parsed > MaxAllowedControllerScaleOutSlots {
			return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_MAX_SLOTS=%d must be between 1 and %d", parsed, MaxAllowedControllerScaleOutSlots)
		}
		cfg.MaxSlots = parsed
	}
	if raw := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_STANDBYS")); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_STANDBYS=%q must be an integer: %w", raw, convErr)
		}
		if parsed < 0 || parsed > MaxAllowedControllerScaleOutStandbys {
			return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_STANDBYS=%d must be between 0 and %d", parsed, MaxAllowedControllerScaleOutStandbys)
		}
		cfg.Standbys = parsed
	}
	cfg.PeerKeyFile = strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_KEY_FILE"))
	peerScheme := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_SCHEME")))
	switch peerScheme {
	case "", "http", "https":
		cfg.PeerScheme = peerScheme
	default:
		return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_PEER_SCHEME=%q must be \"http\" or \"https\"", peerScheme)
	}
	switch raw := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_ADDR")); {
	case raw == "":
		// SO-67: the peer hop gets its own listener unless the operator opts out.
		cfg.PeerListenAddr = DefaultControllerPeerListenAddr
		cfg.PeerListenAddrDefaulted = true
	case strings.EqualFold(raw, ControllerPeerAddrAPI):
		// Opt-out: the API listener serves the peer hop behind a verified envelope.
	default:
		host, port, splitErr := net.SplitHostPort(raw)
		portNum, portErr := strconv.Atoi(port)
		if splitErr != nil || portErr != nil || portNum < 1 || portNum > 65535 || strings.ContainsAny(host, "/@ \t") {
			return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_PEER_ADDR=%q must be host:port or :port with a port in 1-65535", raw)
		}
		// The controller advertises this listener to its peers; a loopback
		// bind would be unreachable from every other controller.
		if ip := net.ParseIP(strings.Trim(host, "[]")); (ip != nil && ip.IsLoopback()) || strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
			return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_PEER_ADDR=%q must not bind a loopback host: other controllers reach this listener; use :port or the pod address", raw)
		}
		cfg.PeerListenAddr = raw
	}
	cfg.PeerTLSCertFile = strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE"))
	cfg.PeerTLSKeyFile = strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE"))
	if (cfg.PeerTLSCertFile == "") != (cfg.PeerTLSKeyFile == "") {
		return ControllerScaleOutConfig{}, errors.New("APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE and APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE must both be set")
	}
	if cfg.PeerTLSCertFile != "" && cfg.PeerListenAddr == "" {
		// The peer-only certificate is served by the dedicated listener only;
		// with the opt-out nothing would serve it.
		return ControllerScaleOutConfig{}, errors.New("APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE is served only by the dedicated peer listener and conflicts with APEXLOAD_CONTROLLER_PEER_ADDR=api; use APEXLOAD_CONTROLLER_TLS_CERT_FILE for TLS on the API listener, or set APEXLOAD_CONTROLLER_PEER_ADDR to a port")
	}
	if cfg.PeerMeshMTLS, err = parseStrictBoolEnv("APEXLOAD_CONTROLLER_PEER_MESH_MTLS", getenv("APEXLOAD_CONTROLLER_PEER_MESH_MTLS")); err != nil {
		return ControllerScaleOutConfig{}, err
	}
	cfg.PeerCAFile = strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_CA_FILE"))
	cfg.PeerTLSServerName = strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME"))
	if cfg.PeerTLSServerName != "" {
		if strings.ContainsAny(cfg.PeerTLSServerName, " \t\r\n/\\:@") || strings.Contains(cfg.PeerTLSServerName, "://") ||
			hasControlChars(cfg.PeerTLSServerName) {
			return ControllerScaleOutConfig{}, fmt.Errorf("APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME=%q must be a DNS server name without scheme or port", cfg.PeerTLSServerName)
		}
	}
	return cfg, nil
}

// EffectiveControllerPeerScheme is the scheme a controller uses to reach its
// peers: https whenever a peer CA file or TLS server name is configured,
// otherwise APEXLOAD_CONTROLLER_PEER_SCHEME (default http).
func EffectiveControllerPeerScheme(scheme, caFile, tlsServerName string) string {
	if strings.TrimSpace(caFile) != "" || strings.TrimSpace(tlsServerName) != "" {
		return "https"
	}
	if scheme = strings.ToLower(strings.TrimSpace(scheme)); scheme == "http" || scheme == "https" {
		return scheme
	}
	return "http"
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// ValidateStartupPrerequisites checks scale-out preconditions that can be
// verified before connecting to backing stores (HA enabled, PostgreSQL,
// Redis/Valkey, a readable peer key file, a peer listener port of its own,
// and a loadable peer TLS key pair).
func (c ControllerScaleOutConfig) ValidateStartupPrerequisites(getenv func(string) string) (PeerKeyRing, error) {
	if !c.Enabled {
		return PeerKeyRing{}, nil
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	haEnabled, err := parseStrictBoolEnv("APEXLOAD_CONTROLLER_HA", getenv("APEXLOAD_CONTROLLER_HA"))
	if err != nil {
		return PeerKeyRing{}, err
	}
	if !haEnabled {
		return PeerKeyRing{}, errors.New("APEXLOAD_CONTROLLER_SCALE_OUT=true requires APEXLOAD_CONTROLLER_HA=true")
	}
	storeBackend := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_STORE")))
	if storeBackend != "postgres" && storeBackend != "postgresql" {
		return PeerKeyRing{}, fmt.Errorf("APEXLOAD_CONTROLLER_SCALE_OUT=true requires APEXLOAD_STORE=postgres (got %q)", strings.TrimSpace(getenv("APEXLOAD_STORE")))
	}
	if strings.TrimSpace(getenv("APEXLOAD_DATABASE_URL")) == "" {
		return PeerKeyRing{}, errors.New("APEXLOAD_CONTROLLER_SCALE_OUT=true requires APEXLOAD_DATABASE_URL")
	}
	cacheBackend := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_CACHE_BACKEND")))
	if cacheBackend != "redis" && cacheBackend != "valkey" {
		return PeerKeyRing{}, fmt.Errorf("APEXLOAD_CONTROLLER_SCALE_OUT=true requires APEXLOAD_CACHE_BACKEND=redis or valkey (got %q)", strings.TrimSpace(getenv("APEXLOAD_CACHE_BACKEND")))
	}
	if strings.TrimSpace(getenv("APEXLOAD_REDIS_URL")) == "" {
		return PeerKeyRing{}, errors.New("APEXLOAD_CONTROLLER_SCALE_OUT=true requires APEXLOAD_REDIS_URL")
	}
	if strings.TrimSpace(c.PeerKeyFile) == "" {
		return PeerKeyRing{}, errors.New("APEXLOAD_CONTROLLER_SCALE_OUT=true requires APEXLOAD_CONTROLLER_PEER_KEY_FILE")
	}
	ring, err := ReadPeerKeyRingFile(c.PeerKeyFile)
	if err != nil {
		return PeerKeyRing{}, fmt.Errorf("invalid APEXLOAD_CONTROLLER_PEER_KEY_FILE: %w", err)
	}
	apiAddr, _ := ResolveControllerBindAddr(getenv)
	if err := c.ValidatePeerListenerPorts(apiAddr, getenv("APEXLOAD_METRICS_ADDR")); err != nil {
		return PeerKeyRing{}, err
	}
	if c.PeerTLSCertFile != "" {
		if _, err := tls.LoadX509KeyPair(c.PeerTLSCertFile, c.PeerTLSKeyFile); err != nil {
			return PeerKeyRing{}, fmt.Errorf("invalid controller peer TLS certificate/key pair (APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE, APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE): %w", err)
		}
	}
	if c.PeerCAFile != "" {
		// L2: peers read the CA lazily; an unusable file would only show
		// up as failing forwards, so refuse it here.
		if _, err := LoadControllerPeerCAPool(c.PeerCAFile); err != nil {
			return PeerKeyRing{}, fmt.Errorf("invalid APEXLOAD_CONTROLLER_PEER_CA_FILE: %w", err)
		}
	}
	return ring, nil
}

// LoadControllerPeerCAPool reads the peer CA file into a pool holding only
// its certificates.
func LoadControllerPeerCAPool(path string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("%s holds no PEM certificate", path)
	}
	return pool, nil
}

// VerifyServedPeerCertificate checks that the certificate this controller
// serves on the peer hop verifies the way its peers will check it: it chains
// to APEXLOAD_CONTROLLER_PEER_CA_FILE and covers the peer TLS server name, or,
// without one, dialHost (the host peers dial, when known). The served
// certificate is the peer-only pair on the dedicated peer listener, else the
// controller's own pair. It checks nothing without a CA file or a certificate.
func (c ControllerScaleOutConfig) VerifyServedPeerCertificate(controllerCertFile, controllerKeyFile, dialHost string) error {
	if !c.Enabled || strings.TrimSpace(c.PeerCAFile) == "" {
		return nil
	}
	certFile, keyFile, certEnv := strings.TrimSpace(controllerCertFile), strings.TrimSpace(controllerKeyFile), "APEXLOAD_CONTROLLER_TLS_CERT_FILE"
	if strings.TrimSpace(c.PeerListenAddr) != "" && c.PeerTLSCertFile != "" {
		certFile, keyFile, certEnv = c.PeerTLSCertFile, c.PeerTLSKeyFile, "APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE"
	}
	if certFile == "" {
		return nil
	}
	roots, err := LoadControllerPeerCAPool(c.PeerCAFile)
	if err != nil {
		return fmt.Errorf("invalid APEXLOAD_CONTROLLER_PEER_CA_FILE: %w", err)
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("load %s: %w", certEnv, err)
	}
	name, nameSource := strings.TrimSpace(c.PeerTLSServerName), "APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME"
	if name == "" {
		name, nameSource = strings.Trim(strings.TrimSpace(dialHost), "[]"), "the host peers dial"
	}
	if err := VerifyControllerPeerCertificate(pair, roots, name); err != nil {
		if name != "" {
			return fmt.Errorf("the certificate served on the controller peer hop (%s) does not verify against APEXLOAD_CONTROLLER_PEER_CA_FILE for %s %q, so peers would refuse it: %w", certEnv, nameSource, name, err)
		}
		return fmt.Errorf("the certificate served on the controller peer hop (%s) does not verify against APEXLOAD_CONTROLLER_PEER_CA_FILE, so peers would refuse it: %w", certEnv, err)
	}
	return nil
}

// VerifyControllerPeerCertificate checks pair the way peers verify the
// controller peer hop: its leaf must chain to roots for server authentication
// and, when name is set, cover name (a DNS name or an IP address). The startup
// check and the peer listener's certificate reload both use it.
func VerifyControllerPeerCertificate(pair tls.Certificate, roots *x509.CertPool, name string) error {
	if len(pair.Certificate) == 0 {
		return errors.New("the key pair holds no certificate")
	}
	leaf := pair.Leaf
	if leaf == nil {
		var err error
		if leaf, err = x509.ParseCertificate(pair.Certificate[0]); err != nil {
			return fmt.Errorf("parse certificate: %w", err)
		}
	}
	intermediates := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		if cert, parseErr := x509.ParseCertificate(der); parseErr == nil {
			intermediates.AddCert(cert)
		}
	}
	opts := x509.VerifyOptions{Roots: roots, Intermediates: intermediates, DNSName: strings.Trim(strings.TrimSpace(name), "[]"), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	_, err := leaf.Verify(opts)
	return err
}

// ValidatePeerListenerPorts refuses a dedicated peer listener on the port of
// the API listener or the metrics listener. Addresses are compared by port,
// so ":8090", "0.0.0.0:8090" and "[::]:8090" all collide.
func (c ControllerScaleOutConfig) ValidatePeerListenerPorts(apiAddr, metricsAddr string) error {
	if !c.Enabled || strings.TrimSpace(c.PeerListenAddr) == "" {
		return nil
	}
	peerPort := listenAddrPort(c.PeerListenAddr)
	if peerPort == 0 {
		return nil
	}
	describe := fmt.Sprintf("APEXLOAD_CONTROLLER_PEER_ADDR=%q", c.PeerListenAddr)
	if c.PeerListenAddrDefaulted {
		describe = fmt.Sprintf("the controller peer listener %s (the scale-out default while APEXLOAD_CONTROLLER_PEER_ADDR is unset)", c.PeerListenAddr)
	}
	for _, other := range []struct{ name, addr string }{
		{"the API listener (APEXLOAD_ADDR)", apiAddr},
		{"the metrics listener (APEXLOAD_METRICS_ADDR)", metricsAddr},
	} {
		if strings.TrimSpace(other.addr) == "" || listenAddrPort(other.addr) != peerPort {
			continue
		}
		return fmt.Errorf("%s uses port %d, the same port as %s %q; set APEXLOAD_CONTROLLER_PEER_ADDR to a free port, or APEXLOAD_CONTROLLER_PEER_ADDR=api to serve the peer hop on the API listener", describe, peerPort, other.name, strings.TrimSpace(other.addr))
	}
	return nil
}

// listenAddrPort returns the numeric port of a host:port or :port listen
// address, or 0 when it has none (or asks for an ephemeral port).
func listenAddrPort(addr string) int {
	_, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// ReadPeerKeyRingFile reads and decodes a controller peer key file. It accepts
// either a raw/base64 single key (>= 32 decoded bytes) or a JSON object
// {"active": "<key>", "previous": "<optional-key>"}.
func ReadPeerKeyRingFile(path string) (PeerKeyRing, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return PeerKeyRing{}, errors.New("peer key file path is empty")
	}
	info, err := os.Stat(path)
	if err != nil {
		return PeerKeyRing{}, fmt.Errorf("stat %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return PeerKeyRing{}, fmt.Errorf("%q is not a regular file", path)
	}
	const maxPeerKeyFileBytes = 16 << 10
	if info.Size() > maxPeerKeyFileBytes {
		return PeerKeyRing{}, fmt.Errorf("peer key file %q exceeds %d bytes", path, maxPeerKeyFileBytes)
	}
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return PeerKeyRing{}, fmt.Errorf("read %q: %w", path, err)
	}
	return DecodePeerKeyRing(rawBytes)
}

// ErrPeerKeyRingRevoked indicates the configured peer key file was explicitly
// cleared or removed its active key, revoking any previously loaded ring.
var ErrPeerKeyRingRevoked = errors.New("peer key file revoked or empty")

// DecodePeerKeyRing parses raw key file contents into a PeerKeyRing.
func DecodePeerKeyRing(rawBytes []byte) (PeerKeyRing, error) {
	trimmed := strings.TrimSpace(string(rawBytes))
	if trimmed == "" {
		return PeerKeyRing{}, ErrPeerKeyRingRevoked
	}
	if strings.HasPrefix(trimmed, "{") {
		var doc struct {
			Active   string `json:"active"`
			Previous string `json:"previous"`
		}
		if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
			return PeerKeyRing{}, fmt.Errorf("parse JSON peer key ring: %w", err)
		}
		activeRaw := strings.TrimSpace(doc.Active)
		if activeRaw == "" {
			return PeerKeyRing{}, fmt.Errorf("%w: JSON active key is empty", ErrPeerKeyRingRevoked)
		}
		active, err := keywrap.DecodeConfiguredKey(activeRaw)
		if err != nil {
			return PeerKeyRing{}, fmt.Errorf("%w: active peer key: %w", ErrPeerKeyRingRevoked, err)
		}
		var prev []byte
		if prevRaw := strings.TrimSpace(doc.Previous); prevRaw != "" {
			prev, err = keywrap.DecodeConfiguredKey(prevRaw)
			if err != nil {
				return PeerKeyRing{}, fmt.Errorf("previous peer key: %w", err)
			}
		}
		return PeerKeyRing{Active: active, Previous: prev}, nil
	}
	active, err := keywrap.DecodeConfiguredKey(trimmed)
	if err != nil {
		return PeerKeyRing{}, fmt.Errorf("%w: active peer key: %w", ErrPeerKeyRingRevoked, err)
	}
	return PeerKeyRing{Active: active}, nil
}

func parseStrictBoolEnv(name, raw string) (bool, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	switch trimmed {
	case "", "0", "false", "no", "off", "disabled":
		return false, nil
	case "1", "true", "yes", "on", "enabled":
		return true, nil
	default:
		return false, fmt.Errorf("%s=%q is not a valid boolean", name, raw)
	}
}
