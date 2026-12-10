package config

import (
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
	// PeerListenAddr (APEXLOAD_CONTROLLER_PEER_ADDR) is the dedicated
	// controller-to-controller listener, e.g. ":8090". Empty serves the peer
	// hop on the API listener.
	PeerListenAddr string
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
	if raw := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_PEER_ADDR")); raw != "" {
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
// Redis/Valkey, and a readable peer key file).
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
	return ring, nil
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
