package config

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadControllerScaleOutConfig(t *testing.T) {
	cfg, err := LoadControllerScaleOutConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("default LoadControllerScaleOutConfig error = %v", err)
	}
	if cfg.Enabled || cfg.MaxSlots != DefaultControllerScaleOutMaxSlots || cfg.Standbys != DefaultControllerScaleOutStandbys || cfg.PeerKeyFile != "" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	validEnv := map[string]string{
		"APEXLOAD_CONTROLLER_SCALE_OUT":     "true",
		"APEXLOAD_CONTROLLER_AUTOSCALING":   "true",
		"APEXLOAD_CONTROLLER_MAX_SLOTS":     "12",
		"APEXLOAD_CONTROLLER_STANDBYS":      "2",
		"APEXLOAD_CONTROLLER_PEER_KEY_FILE": " /etc/apexload/peer.key ",
		"APEXLOAD_CONTROLLER_PEER_SCHEME":   " HTTPS ",
		"APEXLOAD_CONTROLLER_PEER_CA_FILE":  " /etc/apexload/ca.crt ",
	}
	cfg, err = LoadControllerScaleOutConfig(func(k string) string { return validEnv[k] })
	if err != nil {
		t.Fatalf("valid LoadControllerScaleOutConfig error = %v", err)
	}
	if !cfg.Enabled || !cfg.Autoscaling || cfg.MaxSlots != 12 || cfg.Standbys != 2 || cfg.PeerKeyFile != "/etc/apexload/peer.key" || cfg.PeerScheme != "https" || cfg.PeerCAFile != "/etc/apexload/ca.crt" {
		t.Fatalf("parsed config = %+v", cfg)
	}

	invalidCases := []struct {
		name string
		env  map[string]string
	}{
		{"invalid bool", map[string]string{"APEXLOAD_CONTROLLER_SCALE_OUT": "maybe"}},
		{"zero slots", map[string]string{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_CONTROLLER_MAX_SLOTS": "0"}},
		{"too many slots", map[string]string{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_CONTROLLER_MAX_SLOTS": "65"}},
		{"non-int slots", map[string]string{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_CONTROLLER_MAX_SLOTS": "abc"}},
		{"negative standbys", map[string]string{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_CONTROLLER_STANDBYS": "-1"}},
		{"too many standbys", map[string]string{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_CONTROLLER_STANDBYS": "65"}},
		{"invalid peer scheme", map[string]string{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_CONTROLLER_PEER_SCHEME": "ftp"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadControllerScaleOutConfig(func(k string) string { return tc.env[k] }); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	// With scale-out disabled (or unset), unused scale-out env typos must not block startup.
	ignoredWhenDisabled := map[string]string{
		"APEXLOAD_CONTROLLER_SCALE_OUT":            "false",
		"APEXLOAD_CONTROLLER_AUTOSCALING":          "not-a-bool",
		"APEXLOAD_CONTROLLER_MAX_SLOTS":            "0",
		"APEXLOAD_CONTROLLER_STANDBYS":             "-1",
		"APEXLOAD_CONTROLLER_PEER_SCHEME":          "ftp",
		"APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME": "https://bad host/path",
	}
	cfg, err = LoadControllerScaleOutConfig(func(k string) string { return ignoredWhenDisabled[k] })
	if err != nil {
		t.Fatalf("LoadControllerScaleOutConfig with scale-out disabled returned unexpected error: %v", err)
	}
	if cfg.Enabled {
		t.Fatalf("expected cfg.Enabled=false, got %+v", cfg)
	}
}

func TestValidateStartupPrerequisitesAndPeerKeyRing(t *testing.T) {
	dir := t.TempDir()
	key1 := bytes.Repeat([]byte{0x1a}, 32)
	key2 := bytes.Repeat([]byte{0x2b}, 32)
	singlePath := filepath.Join(dir, "single.key")
	if err := os.WriteFile(singlePath, []byte(base64.StdEncoding.EncodeToString(key1)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ringPath := filepath.Join(dir, "ring.json")
	ringJSON := `{"active":"` + base64.RawStdEncoding.EncodeToString(key1) + `","previous":"` + base64.RawStdEncoding.EncodeToString(key2) + `"}`
	if err := os.WriteFile(ringPath, []byte(ringJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	baseEnv := map[string]string{
		"APEXLOAD_CONTROLLER_SCALE_OUT":     "true",
		"APEXLOAD_CONTROLLER_HA":            "true",
		"APEXLOAD_STORE":                    "postgres",
		"APEXLOAD_DATABASE_URL":             "postgres://user:pass@localhost:5432/db",
		"APEXLOAD_CACHE_BACKEND":            "redis",
		"APEXLOAD_REDIS_URL":                "redis://localhost:6379/0",
		"APEXLOAD_CONTROLLER_PEER_KEY_FILE": singlePath,
	}

	cfg, err := LoadControllerScaleOutConfig(func(k string) string { return baseEnv[k] })
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	ring, err := cfg.ValidateStartupPrerequisites(func(k string) string { return baseEnv[k] })
	if err != nil {
		t.Fatalf("valid prerequisites failed: %v", err)
	}
	if !bytes.Equal(ring.Active, key1) || len(ring.Previous) != 0 {
		t.Fatalf("unexpected single ring: active=%d prev=%d", len(ring.Active), len(ring.Previous))
	}

	ring, err = ReadPeerKeyRingFile(ringPath)
	if err != nil {
		t.Fatalf("ReadPeerKeyRingFile(ring.json) failed: %v", err)
	}
	if !bytes.Equal(ring.Active, key1) || !bytes.Equal(ring.Previous, key2) {
		t.Fatalf("unexpected JSON ring keys")
	}

	// Refuse missing prerequisites individually.
	for _, field := range []struct {
		key, val, want string
	}{
		{"APEXLOAD_CONTROLLER_HA", "false", "APEXLOAD_CONTROLLER_HA=true"},
		{"APEXLOAD_STORE", "sqlite", "APEXLOAD_STORE=postgres"},
		{"APEXLOAD_DATABASE_URL", "", "APEXLOAD_DATABASE_URL"},
		{"APEXLOAD_CACHE_BACKEND", "memory", "APEXLOAD_CACHE_BACKEND"},
		{"APEXLOAD_REDIS_URL", "", "APEXLOAD_REDIS_URL"},
		{"APEXLOAD_CONTROLLER_PEER_KEY_FILE", "", "APEXLOAD_CONTROLLER_PEER_KEY_FILE"},
	} {
		t.Run("missing_"+field.key, func(t *testing.T) {
			env := make(map[string]string, len(baseEnv))
			for k, v := range baseEnv {
				env[k] = v
			}
			env[field.key] = field.val
			c, err := LoadControllerScaleOutConfig(func(k string) string { return env[k] })
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			_, err = c.ValidateStartupPrerequisites(func(k string) string { return env[k] })
			if err == nil || !strings.Contains(err.Error(), field.want) {
				t.Fatalf("got err=%v, want substring %q", err, field.want)
			}
		})
	}

	shortPath := filepath.Join(dir, "short.key")
	if err := os.WriteFile(shortPath, []byte("too-short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPeerKeyRingFile(shortPath); err == nil {
		t.Fatal("expected short peer key file to fail")
	}
}

func TestControllerScaleOutPeerTLSServerName(t *testing.T) {
	cfg, err := LoadControllerScaleOutConfig(func(k string) string {
		switch k {
		case "APEXLOAD_CONTROLLER_SCALE_OUT":
			return "true"
		case "APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME":
			return " apexload-controller.prod.svc.cluster.local "
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("valid PeerTLSServerName returned error: %v", err)
	}
	if cfg.PeerTLSServerName != "apexload-controller.prod.svc.cluster.local" {
		t.Fatalf("PeerTLSServerName = %q, want trimmed hostname", cfg.PeerTLSServerName)
	}
	for _, bad := range []string{"https://ctrl.local", "ctrl.local:8080", "bad name", "ctrl/path"} {
		if _, err := LoadControllerScaleOutConfig(func(k string) string {
			switch k {
			case "APEXLOAD_CONTROLLER_SCALE_OUT":
				return "true"
			case "APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME":
				return bad
			default:
				return ""
			}
		}); err == nil {
			t.Fatalf("expected invalid APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME=%q to fail", bad)
		}
	}
}

func TestControllerScaleOutPeerListenAddr(t *testing.T) {
	load := func(v string) (ControllerScaleOutConfig, error) {
		return LoadControllerScaleOutConfig(func(k string) string {
			switch k {
			case "APEXLOAD_CONTROLLER_SCALE_OUT":
				return "true"
			case "APEXLOAD_CONTROLLER_PEER_ADDR":
				return v
			default:
				return ""
			}
		})
	}
	for _, good := range []string{":8090", "0.0.0.0:8090", "[::]:8090"} {
		cfg, err := load(good)
		if err != nil || cfg.PeerListenAddr != good {
			t.Fatalf("APEXLOAD_CONTROLLER_PEER_ADDR=%q = (%q, %v)", good, cfg.PeerListenAddr, err)
		}
	}
	for _, bad := range []string{"8090", ":0", ":70000", "host:", "http://x:8090", "127.0.0.1:8090", "[::1]:8090", "localhost:8090", "LOCALHOST:8090", "127.0.0.2:8090"} {
		if _, err := load(bad); err == nil {
			t.Fatalf("expected invalid APEXLOAD_CONTROLLER_PEER_ADDR=%q to fail", bad)
		}
	}
	// SO-67 decision: unset means the dedicated listener on :8090.
	if cfg, err := load(""); err != nil || cfg.PeerListenAddr != DefaultControllerPeerListenAddr || !cfg.PeerListenAddrDefaulted {
		t.Fatalf("unset APEXLOAD_CONTROLLER_PEER_ADDR = (%q, defaulted %v, %v), want %q defaulted", cfg.PeerListenAddr, cfg.PeerListenAddrDefaulted, err, DefaultControllerPeerListenAddr)
	}
	// The explicit opt-out keeps the peer hop on the API listener.
	for _, optOut := range []string{"api", "API", " Api "} {
		cfg, err := load(optOut)
		if err != nil || cfg.PeerListenAddr != "" || cfg.PeerListenAddrDefaulted {
			t.Fatalf("APEXLOAD_CONTROLLER_PEER_ADDR=%q = (%q, defaulted %v, %v), want the API listener", optOut, cfg.PeerListenAddr, cfg.PeerListenAddrDefaulted, err)
		}
	}
	if cfg, err := load(":8090"); err != nil || cfg.PeerListenAddrDefaulted {
		t.Fatalf("explicit :8090 marked as the default: (%+v, %v)", cfg, err)
	}
	// Scale-out off: no peer listener, whatever the variable says.
	if cfg, err := LoadControllerScaleOutConfig(func(string) string { return "" }); err != nil || cfg.PeerListenAddr != "" {
		t.Fatalf("scale-out off PeerListenAddr = (%q, %v), want empty", cfg.PeerListenAddr, err)
	}
}

// SO-36: the peer-only certificate comes as a pair, is served only by the
// dedicated peer listener, and mesh attestation parses as a strict boolean.
func TestControllerScaleOutPeerTLSAndMeshConfig(t *testing.T) {
	load := func(env map[string]string) (ControllerScaleOutConfig, error) {
		return LoadControllerScaleOutConfig(func(k string) string {
			if k == "APEXLOAD_CONTROLLER_SCALE_OUT" {
				return "true"
			}
			return env[k]
		})
	}
	cfg, err := load(map[string]string{
		"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE": " /tls/peer.crt ",
		"APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE":  " /tls/peer.key ",
		"APEXLOAD_CONTROLLER_PEER_MESH_MTLS":     "yes",
	})
	if err != nil || cfg.PeerTLSCertFile != "/tls/peer.crt" || cfg.PeerTLSKeyFile != "/tls/peer.key" || !cfg.PeerMeshMTLS {
		t.Fatalf("peer TLS + mesh config = (%+v, %v)", cfg, err)
	}
	if cfg, err := load(nil); err != nil || cfg.PeerMeshMTLS || cfg.PeerTLSCertFile != "" {
		t.Fatalf("defaults = (%+v, %v), want no peer cert and no mesh attestation", cfg, err)
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"cert without key", map[string]string{"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE": "/tls/peer.crt"}, "must both be set"},
		{"key without cert", map[string]string{"APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE": "/tls/peer.key"}, "must both be set"},
		{"peer cert with api opt-out", map[string]string{
			"APEXLOAD_CONTROLLER_PEER_ADDR":          "api",
			"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE": "/tls/peer.crt",
			"APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE":  "/tls/peer.key",
		}, "conflicts with APEXLOAD_CONTROLLER_PEER_ADDR=api"},
		{"invalid mesh boolean", map[string]string{"APEXLOAD_CONTROLLER_PEER_MESH_MTLS": "istio"}, "APEXLOAD_CONTROLLER_PEER_MESH_MTLS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := load(tc.env); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
	// Scale-out off ignores every peer setting (invariant 9).
	off, err := LoadControllerScaleOutConfig(func(k string) string {
		return map[string]string{
			"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE": "/tls/peer.crt",
			"APEXLOAD_CONTROLLER_PEER_MESH_MTLS":     "istio",
		}[k]
	})
	if err != nil || off.Enabled || off.PeerTLSCertFile != "" || off.PeerMeshMTLS {
		t.Fatalf("scale-out off = (%+v, %v), want everything ignored", off, err)
	}
}

func TestEffectiveControllerPeerScheme(t *testing.T) {
	for _, tc := range []struct{ scheme, ca, sni, want string }{
		{"", "", "", "http"},
		{"http", "", "", "http"},
		{" HTTPS ", "", "", "https"},
		{"", "/ca.crt", "", "https"},
		{"http", "", "ctrl.svc", "https"},
	} {
		if got := EffectiveControllerPeerScheme(tc.scheme, tc.ca, tc.sni); got != tc.want {
			t.Fatalf("EffectiveControllerPeerScheme(%q, %q, %q) = %q, want %q", tc.scheme, tc.ca, tc.sni, got, tc.want)
		}
	}
}

// writeScaleOutTestKeyPair writes a self-signed certificate and its key.
func writeScaleOutTestKeyPair(t *testing.T, dir string) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "apexload-controller.apexload.svc.cluster.local"},
		DNSNames:     []string{"apexload-controller.apexload.svc.cluster.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "peer.crt")
	keyPath := filepath.Join(dir, "peer.key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// SO-67 decision: the default (or explicit) peer port may not be the API or
// metrics port, compared by port rather than by string; the peer-only key
// pair is loaded at startup.
func TestValidateStartupPrerequisitesPeerListenerPortsAndTLS(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.key")
	if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x3c}, 32))), 0o600); err != nil {
		t.Fatal(err)
	}
	certPath, certKeyPath := writeScaleOutTestKeyPair(t, t.TempDir())
	validate := func(extra map[string]string) error {
		env := map[string]string{
			"APEXLOAD_CONTROLLER_SCALE_OUT":     "true",
			"APEXLOAD_CONTROLLER_HA":            "true",
			"APEXLOAD_STORE":                    "postgres",
			"APEXLOAD_DATABASE_URL":             "postgres://user:pass@localhost:5432/db",
			"APEXLOAD_CACHE_BACKEND":            "redis",
			"APEXLOAD_REDIS_URL":                "redis://localhost:6379/0",
			"APEXLOAD_CONTROLLER_PEER_KEY_FILE": keyPath,
		}
		for k, v := range extra {
			env[k] = v
		}
		getenv := func(k string) string { return env[k] }
		cfg, err := LoadControllerScaleOutConfig(getenv)
		if err != nil {
			return err
		}
		_, err = cfg.ValidateStartupPrerequisites(getenv)
		return err
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want []string
	}{
		{"default peer port on the API port", map[string]string{"APEXLOAD_ADDR": ":8090"},
			[]string{"scale-out default", "API listener", "APEXLOAD_CONTROLLER_PEER_ADDR=api"}},
		{"default peer port on the wildcard API port", map[string]string{"APEXLOAD_ADDR": "0.0.0.0:8090"},
			[]string{"API listener", "port 8090"}},
		{"default peer port on the IPv6 wildcard API port", map[string]string{"APEXLOAD_ADDR": "[::]:8090"},
			[]string{"API listener"}},
		{"default peer port on the metrics port", map[string]string{"APEXLOAD_METRICS_ADDR": "0.0.0.0:8090"},
			[]string{"metrics listener", "APEXLOAD_CONTROLLER_PEER_ADDR=api"}},
		{"explicit peer port on the metrics port", map[string]string{"APEXLOAD_CONTROLLER_PEER_ADDR": "0.0.0.0:9091", "APEXLOAD_METRICS_ADDR": ":9091"},
			[]string{`APEXLOAD_CONTROLLER_PEER_ADDR="0.0.0.0:9091"`, "metrics listener"}},
		{"production default API port vs explicit peer port", map[string]string{"APEXLOAD_ENV": "production", "APEXLOAD_CONTROLLER_PEER_ADDR": "[::]:8080"},
			[]string{"API listener"}},
		{"unloadable peer key pair", map[string]string{"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE": certPath, "APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE": keyPath},
			[]string{"invalid controller peer TLS certificate/key pair"}},
		// L2: the peer CA is parsed at startup, not first at a peer call.
		{"unreadable peer CA file", map[string]string{"APEXLOAD_CONTROLLER_PEER_CA_FILE": filepath.Join(dir, "missing-ca.crt")},
			[]string{"invalid APEXLOAD_CONTROLLER_PEER_CA_FILE"}},
		{"peer CA file without a certificate", map[string]string{"APEXLOAD_CONTROLLER_PEER_CA_FILE": keyPath},
			[]string{"invalid APEXLOAD_CONTROLLER_PEER_CA_FILE", "holds no PEM certificate"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validate(tc.env)
			if err == nil {
				t.Fatal("startup prerequisites accepted the configuration")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %v, want substring %q", err, want)
				}
			}
		})
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{"default peer port beside the default API and metrics ports", map[string]string{"APEXLOAD_ADDR": ":8080", "APEXLOAD_METRICS_ADDR": ":9091"}},
		{"api opt-out has no peer port", map[string]string{"APEXLOAD_ADDR": ":8090", "APEXLOAD_CONTROLLER_PEER_ADDR": "api"}},
		{"valid peer key pair", map[string]string{"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE": certPath, "APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE": certKeyPath}},
		{"valid peer CA file", map[string]string{"APEXLOAD_CONTROLLER_PEER_CA_FILE": certPath}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validate(tc.env); err != nil {
				t.Fatalf("startup prerequisites refused: %v", err)
			}
		})
	}
}

type scaleOutTestCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	path string
}

func newScaleOutTestCA(t *testing.T, dir, name string) scaleOutTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".crt")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return scaleOutTestCA{cert: cert, key: key, path: path}
}

// issue writes a server certificate for the given SANs and its key.
func (ca scaleOutTestCA) issue(t *testing.T, dir, name string, dnsNames []string, ips []net.IP) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     dnsNames,
		IPAddresses:  ips,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// L2: the certificate this controller serves on the peer hop must verify the
// way its peers check it: chained to the peer CA and covering the peer TLS
// server name (or, without one, the host peers dial).
func TestVerifyServedPeerCertificate(t *testing.T) {
	dir := t.TempDir()
	const serverName = "apexload-controller.apexload.svc.cluster.local"
	ca := newScaleOutTestCA(t, dir, "peer-ca")
	other := newScaleOutTestCA(t, dir, "other-ca")
	peerCert, peerKey := ca.issue(t, dir, "peer", []string{serverName}, nil)
	ipCert, ipKey := ca.issue(t, dir, "peer-ip", nil, []net.IP{net.ParseIP("10.0.0.7")})
	rogueCert, rogueKey := other.issue(t, dir, "rogue", []string{serverName}, nil)
	dedicated := func(certFile, keyFile, name string) ControllerScaleOutConfig {
		return ControllerScaleOutConfig{Enabled: true, PeerListenAddr: ":8090", PeerTLSCertFile: certFile, PeerTLSKeyFile: keyFile, PeerCAFile: ca.path, PeerTLSServerName: name}
	}
	for _, tc := range []struct {
		name                  string
		cfg                   ControllerScaleOutConfig
		ctrlCert, ctrlKey, ip string
		want                  []string
	}{
		{name: "peer-only certificate from another CA", cfg: dedicated(rogueCert, rogueKey, serverName),
			want: []string{"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE", "APEXLOAD_CONTROLLER_PEER_CA_FILE"}},
		{name: "peer-only certificate without the server name", cfg: dedicated(ipCert, ipKey, serverName),
			want: []string{"APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME", serverName}},
		{name: "controller certificate fallback without the server name", cfg: dedicated("", "", "other.apexload.svc.cluster.local"), ctrlCert: peerCert, ctrlKey: peerKey,
			want: []string{"APEXLOAD_CONTROLLER_TLS_CERT_FILE", "other.apexload.svc.cluster.local"}},
		{name: "no server name and a dialed IP the certificate lacks", cfg: dedicated(peerCert, peerKey, ""), ip: "10.0.0.7",
			want: []string{"the host peers dial", "10.0.0.7"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.VerifyServedPeerCertificate(tc.ctrlCert, tc.ctrlKey, tc.ip)
			if err == nil {
				t.Fatal("a certificate peers would refuse passed")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %v, want substring %q", err, want)
				}
			}
		})
	}
	for _, tc := range []struct {
		name                  string
		cfg                   ControllerScaleOutConfig
		ctrlCert, ctrlKey, ip string
	}{
		{name: "peer-only certificate for the server name", cfg: dedicated(peerCert, peerKey, serverName)},
		{name: "controller certificate fallback", cfg: dedicated("", "", serverName), ctrlCert: peerCert, ctrlKey: peerKey},
		{name: "api opt-out serves the controller certificate", cfg: ControllerScaleOutConfig{Enabled: true, PeerCAFile: ca.path, PeerTLSServerName: serverName}, ctrlCert: peerCert, ctrlKey: peerKey},
		{name: "no server name, the dialed IP is a SAN", cfg: dedicated(ipCert, ipKey, ""), ip: "10.0.0.7"},
		{name: "no server name and no known host checks the chain only", cfg: dedicated(peerCert, peerKey, "")},
		{name: "no peer CA", cfg: ControllerScaleOutConfig{Enabled: true, PeerListenAddr: ":8090", PeerTLSCertFile: rogueCert, PeerTLSKeyFile: rogueKey}},
		{name: "no served certificate", cfg: dedicated("", "", serverName)},
		{name: "scale-out off", cfg: ControllerScaleOutConfig{PeerCAFile: ca.path, PeerTLSCertFile: rogueCert, PeerTLSKeyFile: rogueKey}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.VerifyServedPeerCertificate(tc.ctrlCert, tc.ctrlKey, tc.ip); err != nil {
				t.Fatalf("VerifyServedPeerCertificate = %v, want nil", err)
			}
		})
	}
}
