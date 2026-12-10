package config

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if cfg, err := load(""); err != nil || cfg.PeerListenAddr != "" {
		t.Fatalf("unset APEXLOAD_CONTROLLER_PEER_ADDR = (%q, %v), want empty", cfg.PeerListenAddr, err)
	}
}
