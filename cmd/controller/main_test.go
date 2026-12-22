package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestParseGeneratorRunSupervision(t *testing.T) {
	tests := []struct {
		name      string
		values    map[string]string
		wantTTL   time.Duration
		wantRenew time.Duration
		wantErr   bool
	}{
		{name: "defaults", values: map[string]string{}, wantTTL: 60 * time.Second, wantRenew: 10 * time.Second},
		{name: "minimum", values: map[string]string{"APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL": "30s", "APEXLOAD_GENERATOR_RUN_SUPERVISION_RENEW_INTERVAL": "10s"}, wantTTL: 30 * time.Second, wantRenew: 10 * time.Second},
		{name: "ttl too short", values: map[string]string{"APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL": "29s"}, wantErr: true},
		{name: "renew too fast", values: map[string]string{"APEXLOAD_GENERATOR_RUN_SUPERVISION_RENEW_INTERVAL": "999ms"}, wantErr: true},
		{name: "renew too slow", values: map[string]string{"APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL": "30s", "APEXLOAD_GENERATOR_RUN_SUPERVISION_RENEW_INTERVAL": "11s"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ttl, renew, err := parseGeneratorRunSupervision(func(key string) string { return tt.values[key] })
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (ttl != tt.wantTTL || renew != tt.wantRenew) {
				t.Fatalf("got ttl=%s renew=%s, want ttl=%s renew=%s", ttl, renew, tt.wantTTL, tt.wantRenew)
			}
		})
	}
}

func TestValidatePaaSControllerConfig(t *testing.T) {
	valid := map[string]string{
		"APEXLOAD_ENVIRONMENT":     "azure_container_apps",
		"APEXLOAD_STORE":           "postgres",
		"APEXLOAD_DATABASE_URL":    "postgres://db/apexload",
		"APEXLOAD_REDIS_URL":       "rediss://cache/0",
		"APEXLOAD_CACHE_BACKEND":   "redis",
		"APEXLOAD_ARCHIVE_BACKEND": "azure_blob",
	}
	getenv := func(overrides map[string]string) func(string) string {
		return func(key string) string {
			if value, ok := overrides[key]; ok {
				return value
			}
			return valid[key]
		}
	}
	if err := validatePaaSControllerConfig(getenv(nil)); err != nil {
		t.Fatalf("valid PaaS config: %v", err)
	}
	if err := validatePaaSControllerConfig(getenv(map[string]string{"APEXLOAD_ENVIRONMENT": "aws_ecs_fargate"})); err != nil {
		t.Fatalf("valid AWS PaaS config: %v", err)
	}
	for _, test := range []struct {
		name      string
		overrides map[string]string
	}{
		{name: "HA refused", overrides: map[string]string{"APEXLOAD_CONTROLLER_HA": "true"}},
		{name: "API role refused until durable split", overrides: map[string]string{"APEXLOAD_CONTROLLER_ROLE": "api"}},
		{name: "SQLite refused", overrides: map[string]string{"APEXLOAD_STORE": "sqlite"}},
		{name: "database required", overrides: map[string]string{"APEXLOAD_DATABASE_URL": ""}},
		{name: "redis required", overrides: map[string]string{"APEXLOAD_REDIS_URL": ""}},
		{name: "remote cache required", overrides: map[string]string{"APEXLOAD_CACHE_BACKEND": "memory"}},
		{name: "object archive required", overrides: map[string]string{"APEXLOAD_ARCHIVE_BACKEND": "filesystem"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validatePaaSControllerConfig(getenv(test.overrides)); err == nil {
				t.Fatal("expected fail-closed configuration error")
			}
		})
	}
	if err := validatePaaSControllerConfig(func(string) string { return "" }); err != nil {
		t.Fatalf("non-PaaS deployment changed: %v", err)
	}
}

func TestDynamicGeneratorsEnabled(t *testing.T) {
	for _, test := range []struct {
		name   string
		values map[string]string
		want   bool
	}{
		{name: "ordinary controller unchanged", values: map[string]string{}, want: false},
		{name: "Azure PaaS", values: map[string]string{"APEXLOAD_ENVIRONMENT": "azure_container_apps"}, want: true},
		{name: "AWS PaaS", values: map[string]string{"APEXLOAD_ENVIRONMENT": "aws_ecs_fargate"}, want: true},
		{name: "external controller opt in", values: map[string]string{"APEXLOAD_DYNAMIC_GENERATORS": "true"}, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := dynamicGeneratorsEnabled(func(key string) string { return test.values[key] })
			if got != test.want {
				t.Fatalf("dynamicGeneratorsEnabled() = %v, want %v", got, test.want)
			}
		})
	}
}

type controllerLifecycleStub struct {
	startErr      error
	shutdownErr   error
	shutdownCalls atomic.Int32
}

type controllerListenerStateStub struct {
	ready atomic.Bool
}

func (s *controllerListenerStateStub) BoundAddrReady() bool {
	return s != nil && s.ready.Load()
}

func (s *controllerLifecycleStub) Start() error { return s.startErr }

func (s *controllerLifecycleStub) Shutdown(context.Context) error {
	s.shutdownCalls.Add(1)
	return s.shutdownErr
}

func TestServeControllerCoordinatesShutdownAfterServeFailure(t *testing.T) {
	serveErr := errors.New("listen failed")
	shutdownErr := errors.New("cleanup failed")
	server := &controllerLifecycleStub{startErr: serveErr, shutdownErr: shutdownErr}

	err := serveController(context.Background(), server, time.Second)
	if !errors.Is(err, serveErr) || !errors.Is(err, shutdownErr) {
		t.Fatalf("serveController error = %v, want joined serve and shutdown errors", err)
	}
	if calls := server.shutdownCalls.Load(); calls != 1 {
		t.Fatalf("Shutdown calls = %d, want 1", calls)
	}
}

func TestRecorderProxyAddrFromEnv(t *testing.T) {
	t.Setenv("APEXLOAD_RECORDER_PROXY_ADDR", " 127.0.0.1:19081 ")

	if got := recorderProxyAddrFromEnv(); got != "127.0.0.1:19081" {
		t.Fatalf("recorder proxy addr = %q, want trimmed address", got)
	}
}

func TestRecorderProxyAddrFromEnvEmpty(t *testing.T) {
	t.Setenv("APEXLOAD_RECORDER_PROXY_ADDR", " \t ")

	if got := recorderProxyAddrFromEnv(); got != "" {
		t.Fatalf("empty recorder proxy addr = %q, want empty string", got)
	}
}

func TestBrunoArtifactDirFromEnv(t *testing.T) {
	t.Setenv("APEXLOAD_BRUNO_ARTIFACT_ROOT", " /mnt/apexload/bruno-artifacts ")
	if got := brunoArtifactDirFromEnv(); got != "/mnt/apexload/bruno-artifacts" {
		t.Fatalf("Bruno artifact dir = %q, want trimmed path", got)
	}
}

func TestImportAssetDirFromEnv(t *testing.T) {
	t.Run("explicit", func(t *testing.T) {
		t.Setenv("APEXLOAD_ENV", "production")
		t.Setenv("APEXLOAD_IMPORT_ASSET_DIR", " /mnt/apexload/import-assets ")
		got, err := importAssetDirFromEnv()
		if err != nil || got != "/mnt/apexload/import-assets" {
			t.Fatalf("dir = %q, err = %v", got, err)
		}
	})
	t.Run("production requires durable configuration", func(t *testing.T) {
		for _, envName := range []string{"production", "prod", " PROD "} {
			t.Setenv("APEXLOAD_ENV", envName)
			t.Setenv("APEXLOAD_IMPORT_ASSET_DIR", "")
			t.Setenv("APEXLOAD_ARCHIVE_BACKEND", "filesystem")
			if _, err := importAssetDirFromEnv(); err == nil {
				t.Fatalf("expected production import storage error for APEXLOAD_ENV=%q", envName)
			}
		}
	})
	t.Run("production accepts object-backed asset storage", func(t *testing.T) {
		t.Setenv("APEXLOAD_ENV", "production")
		t.Setenv("APEXLOAD_IMPORT_ASSET_DIR", "")
		for _, backend := range []string{"s3", "azure_blob", "gcs"} {
			t.Setenv("APEXLOAD_ARCHIVE_BACKEND", backend)
			if got, err := importAssetDirFromEnv(); err != nil || got != "" {
				t.Fatalf("backend %s: dir = %q, err = %v", backend, got, err)
			}
		}
	})
	t.Run("local keeps API default", func(t *testing.T) {
		t.Setenv("APEXLOAD_ENV", "development")
		t.Setenv("APEXLOAD_IMPORT_ASSET_DIR", "")
		if got, err := importAssetDirFromEnv(); err != nil || got != "" {
			t.Fatalf("dir = %q, err = %v", got, err)
		}
	})
}

func TestActiveEndpointPublisherFromEnv(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		if publisher, err := activeEndpointPublisherFromEnv(true, ":8080"); err != nil || publisher != nil {
			t.Fatalf("publisher = %#v, err = %v; want disabled", publisher, err)
		}
	})

	t.Run("requires HA", func(t *testing.T) {
		t.Setenv("APEXLOAD_ACTIVE_ENDPOINT_SLICE", "apexload-controller-active")
		if _, err := activeEndpointPublisherFromEnv(false, ":8080"); err == nil {
			t.Fatal("configured active endpoint without HA should fail")
		}
	})

	t.Run("configured", func(t *testing.T) {
		t.Setenv("APEXLOAD_ACTIVE_ENDPOINT_SLICE", "apexload-controller-active")
		t.Setenv("APEXLOAD_ACTIVE_ENDPOINT_SERVICE", "apexload-controller-active")
		t.Setenv("APEXLOAD_POD_NAMESPACE", "apex")
		t.Setenv("APEXLOAD_POD_NAME", "controller-0")
		t.Setenv("APEXLOAD_POD_IP", "10.0.0.12")
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBERNETES_SERVICE_PORT", "443")
		publisher, err := activeEndpointPublisherFromEnv(true, "0.0.0.0:8181")
		if err != nil {
			t.Fatalf("activeEndpointPublisherFromEnv: %v", err)
		}
		if publisher == nil {
			t.Fatal("active endpoint publisher is nil")
		}
	})
}

func TestControllerEndpointPort(t *testing.T) {
	for _, test := range []struct {
		address string
		want    int32
		ok      bool
	}{
		{address: ":8080", want: 8080, ok: true},
		{address: "0.0.0.0:8181", want: 8181, ok: true},
		{address: "[::]:9090", want: 9090, ok: true},
		{address: "8080", ok: false},
	} {
		got, err := controllerEndpointPort(test.address)
		if (err == nil) != test.ok || got != test.want {
			t.Errorf("controllerEndpointPort(%q) = %d, %v", test.address, got, err)
		}
	}
}

func TestWaitForControllerListener(t *testing.T) {
	t.Run("waits for bind", func(t *testing.T) {
		state := &controllerListenerStateStub{}
		done := make(chan bool, 1)
		go func() {
			done <- waitForControllerListener(context.Background(), state, time.Millisecond)
		}()
		select {
		case <-done:
			t.Fatal("listener wait returned before bind")
		case <-time.After(10 * time.Millisecond):
		}
		state.ready.Store(true)
		select {
		case ready := <-done:
			if !ready {
				t.Fatal("listener wait returned false after bind")
			}
		case <-time.After(time.Second):
			t.Fatal("listener wait did not observe bind")
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if waitForControllerListener(ctx, &controllerListenerStateStub{}, time.Millisecond) {
			t.Fatal("cancelled listener wait returned true")
		}
	})
}

func TestValidateGeneratorTransportStartupFailsClosedInProduction(t *testing.T) {
	tests := []struct {
		name     string
		targets  []string
		env      string
		security generatorrpc.TransportSecurity
		wantErr  bool
	}{
		{name: "unused transport", env: "production", security: generatorrpc.TransportSecurity{}, wantErr: false},
		{name: "local plaintext", targets: []string{"generator:9090"}, env: "local", security: generatorrpc.TransportSecurity{}, wantErr: false},
		{name: "production plaintext", targets: []string{"generator:9090"}, env: "production", security: generatorrpc.TransportSecurity{}, wantErr: true},
		{name: "production alias and whitespace", targets: []string{"generator:9090"}, env: " ProD ", security: generatorrpc.TransportSecurity{TLS: true}, wantErr: true},
		{name: "production token over plaintext", targets: []string{"generator:9090"}, env: "production", security: generatorrpc.TransportSecurity{Token: true}, wantErr: true},
		{name: "production mTLS", targets: []string{"generator:9090"}, env: "production", security: generatorrpc.TransportSecurity{TLS: true, MutualTLS: true}, wantErr: false},
		{name: "production TLS and token", targets: []string{"generator:9090"}, env: "production", security: generatorrpc.TransportSecurity{TLS: true, Token: true}, wantErr: false},
		{name: "production authenticated reverse tunnel", targets: []string{"tunnel://generator"}, env: "production", security: generatorrpc.TransportSecurity{AuthenticatedTunnel: true}, wantErr: false},
		{name: "production tunnel cannot bless direct target", targets: []string{"generator:9090"}, env: "production", security: generatorrpc.TransportSecurity{AuthenticatedTunnel: true}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateGeneratorTransportStartup(tc.targets, tc.env, tc.security)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateGeneratorTransportStartup() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

type scaleOutDisableBlockerStub struct {
	blockers storage.ScaleOutDisableBlockers
	err      error
}

func (s scaleOutDisableBlockerStub) CheckScaleOutDisableBlockersContext(context.Context) (storage.ScaleOutDisableBlockers, error) {
	return s.blockers, s.err
}

func TestValidateScaleOutPaaSAndDisableGuards(t *testing.T) {
	for _, env := range []map[string]string{
		{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_ENVIRONMENT": "azure_container_apps"},
		{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_ENVIRONMENT": "aws_ecs_fargate"},
		{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_ENVIRONMENT": "azure_app_service"},
		{"APEXLOAD_CONTROLLER_SCALE_OUT": "true", "WEBSITE_SITE_NAME": "my-appservice"},
	} {
		if err := validatePaaSControllerConfig(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("expected PaaS scale-out refusal for %+v", env)
		}
	}

	pgCfg := storage.StoreConfig{Backend: storage.StoreBackendPostgres}
	if err := validateScaleOutDisabledOnStore(context.Background(), false, pgCfg, scaleOutDisableBlockerStub{}); err != nil {
		t.Fatalf("unexpected error when no blockers exist: %v", err)
	}
	if err := validateScaleOutDisabledOnStore(context.Background(), true, pgCfg, scaleOutDisableBlockerStub{blockers: storage.ScaleOutDisableBlockers{LiveWorkerLeases: true}}); err != nil {
		t.Fatalf("scaleOutEnabled=true should not trigger disable guard: %v", err)
	}
	err := validateScaleOutDisabledOnStore(context.Background(), false, pgCfg, scaleOutDisableBlockerStub{
		blockers: storage.ScaleOutDisableBlockers{LiveWorkerLeases: true, ActiveOrBoundTests: true},
	})
	if err == nil || !strings.Contains(err.Error(), "live worker slot leases") || !strings.Contains(err.Error(), "active or bound worker-slot tests") {
		t.Fatalf("expected descriptive disable-blocker error, got %v", err)
	}
}

func TestLoadControllerTLSConfig(t *testing.T) {
	if cert, key, err := loadControllerTLSConfig(func(string) string { return "" }); err != nil || cert != "" || key != "" {
		t.Fatalf("unset loadControllerTLSConfig = (%q, %q, %v), want empty nil", cert, key, err)
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "cert without key", env: map[string]string{"APEXLOAD_CONTROLLER_TLS_CERT_FILE": "/tmp/a.crt"}, want: "must both be set"},
		{name: "key without cert", env: map[string]string{"APEXLOAD_CONTROLLER_TLS_KEY_FILE": "/tmp/a.key"}, want: "must both be set"},
		{name: "missing files", env: map[string]string{"APEXLOAD_CONTROLLER_TLS_CERT_FILE": "/nonexistent/tls.crt", "APEXLOAD_CONTROLLER_TLS_KEY_FILE": "/nonexistent/tls.key"}, want: "invalid controller TLS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := loadControllerTLSConfig(func(k string) string { return tc.env[k] })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}

	dir := t.TempDir()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "controller.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey: %v", err)
	}
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	gotCert, gotKey, err := loadControllerTLSConfig(func(k string) string {
		if k == "APEXLOAD_CONTROLLER_TLS_CERT_FILE" {
			return certPath
		}
		if k == "APEXLOAD_CONTROLLER_TLS_KEY_FILE" {
			return keyPath
		}
		return ""
	})
	if err != nil || gotCert != certPath || gotKey != keyPath {
		t.Fatalf("valid loadControllerTLSConfig = (%q, %q, %v)", gotCert, gotKey, err)
	}
}

func TestResolveControllerScaleOutPeerScheme(t *testing.T) {
	dedicated := func(mut func(*config.ControllerScaleOutConfig)) config.ControllerScaleOutConfig {
		cfg := config.ControllerScaleOutConfig{Enabled: true, PeerListenAddr: ":8090"}
		if mut != nil {
			mut(&cfg)
		}
		return cfg
	}

	t.Run("TLS listener defaults peers to https and refuses explicit http", func(t *testing.T) {
		cfg := dedicated(nil)
		if _, err := resolveControllerScaleOutPeerScheme(&cfg, "/tls/tls.crt", ""); err != nil || cfg.PeerScheme != "https" {
			t.Fatalf("controller cert on the peer listener = (%q, %v), want https", cfg.PeerScheme, err)
		}
		peerOnly := dedicated(func(c *config.ControllerScaleOutConfig) {
			c.PeerTLSCertFile, c.PeerTLSKeyFile = "/peer/tls.crt", "/peer/tls.key"
		})
		if _, err := resolveControllerScaleOutPeerScheme(&peerOnly, "", ""); err != nil || peerOnly.PeerScheme != "https" {
			t.Fatalf("peer-only cert = (%q, %v), want https", peerOnly.PeerScheme, err)
		}
		optOut := config.ControllerScaleOutConfig{Enabled: true}
		if _, err := resolveControllerScaleOutPeerScheme(&optOut, "/tls/tls.crt", ""); err != nil || optOut.PeerScheme != "https" {
			t.Fatalf("api opt-out with a TLS API listener = (%q, %v), want https", optOut.PeerScheme, err)
		}
		for _, tc := range []struct {
			cfg     config.ControllerScaleOutConfig
			tlsCert string
			want    string
		}{
			{dedicated(func(c *config.ControllerScaleOutConfig) { c.PeerScheme = "http" }), "/tls/tls.crt", "APEXLOAD_CONTROLLER_TLS_CERT_FILE"},
			{dedicated(func(c *config.ControllerScaleOutConfig) {
				c.PeerScheme, c.PeerTLSCertFile, c.PeerTLSKeyFile = "http", "/peer/tls.crt", "/peer/tls.key"
			}), "", "APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE"},
			{config.ControllerScaleOutConfig{Enabled: true, PeerScheme: "http"}, "/tls/tls.crt", "APEXLOAD_CONTROLLER_TLS_CERT_FILE"},
		} {
			cfg := tc.cfg
			if _, err := resolveControllerScaleOutPeerScheme(&cfg, tc.tlsCert, ""); err == nil || !strings.Contains(err.Error(), "conflicts with "+tc.want) {
				t.Fatalf("explicit http against a TLS listener (%+v) = %v, want a refusal naming %s", tc.cfg, err, tc.want)
			}
		}
	})

	t.Run("production requires peer TLS with a CA or mesh attestation", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			cfg     config.ControllerScaleOutConfig
			tlsCert string
			missing string
		}{
			{"plain HTTP", dedicated(nil), "", "a certificate on the listener"},
			{"plain HTTP on the API listener", config.ControllerScaleOutConfig{Enabled: true}, "", "a certificate on the listener"},
			{"https scheme toward a plain listener", dedicated(func(c *config.ControllerScaleOutConfig) { c.PeerScheme, c.PeerCAFile = "https", "/ca.crt" }), "", "a certificate on the listener"},
			{"TLS listener without a peer CA", dedicated(func(c *config.ControllerScaleOutConfig) {
				c.PeerTLSCertFile, c.PeerTLSKeyFile = "/peer/tls.crt", "/peer/tls.key"
			}), "", "a peer CA file"},
		} {
			for _, env := range []string{"production", "prod", " PRODUCTION "} {
				cfg := tc.cfg
				_, err := resolveControllerScaleOutPeerScheme(&cfg, tc.tlsCert, env)
				if err == nil {
					t.Fatalf("%s with APEXLOAD_ENV=%q started", tc.name, env)
				}
				for _, want := range []string{
					tc.missing,
					"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE", "APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE", "APEXLOAD_CONTROLLER_PEER_CA_FILE",
					"APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true",
					"controller.scaleOut.peerListenerTLSSecretName", "controller.scaleOut.peerTLSSecretName", "controller.scaleOut.peerCASecretName", "controller.scaleOut.peerMeshMTLS=true",
				} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("%s: err = %v, want substring %q", tc.name, err, want)
					}
				}
			}
		}
		for _, tc := range []struct {
			name    string
			cfg     config.ControllerScaleOutConfig
			tlsCert string
		}{
			{"peer-only cert and CA", dedicated(func(c *config.ControllerScaleOutConfig) {
				c.PeerTLSCertFile, c.PeerTLSKeyFile, c.PeerCAFile = "/peer/tls.crt", "/peer/tls.key", "/peer/ca.crt"
			}), ""},
			{"controller cert and CA", dedicated(func(c *config.ControllerScaleOutConfig) { c.PeerCAFile = "/peer/ca.crt" }), "/tls/tls.crt"},
			{"api opt-out with a TLS API listener and CA", config.ControllerScaleOutConfig{Enabled: true, PeerCAFile: "/peer/ca.crt"}, "/tls/tls.crt"},
			{"mesh attestation over plain HTTP", dedicated(func(c *config.ControllerScaleOutConfig) { c.PeerMeshMTLS = true }), ""},
		} {
			cfg := tc.cfg
			if warning, err := resolveControllerScaleOutPeerScheme(&cfg, tc.tlsCert, "production"); err != nil || warning != "" {
				t.Fatalf("%s in production = (%q, %v), want a clean start", tc.name, warning, err)
			}
		}
	})

	t.Run("outside production a plain-HTTP hop starts with one warning", func(t *testing.T) {
		for _, env := range []string{"", "development", "staging"} {
			cfg := dedicated(nil)
			warning, err := resolveControllerScaleOutPeerScheme(&cfg, "", env)
			if err != nil || !strings.Contains(warning, "plain HTTP") || cfg.PeerScheme != "" {
				t.Fatalf("plain HTTP with APEXLOAD_ENV=%q = (%q, %v, scheme %q), want a warning and http", env, warning, err, cfg.PeerScheme)
			}
		}
		for _, tc := range []struct {
			name    string
			cfg     config.ControllerScaleOutConfig
			tlsCert string
		}{
			{"mesh", dedicated(func(c *config.ControllerScaleOutConfig) { c.PeerMeshMTLS = true }), ""},
			{"peer-only TLS with CA", dedicated(func(c *config.ControllerScaleOutConfig) {
				c.PeerTLSCertFile, c.PeerTLSKeyFile, c.PeerCAFile = "/peer/tls.crt", "/peer/tls.key", "/peer/ca.crt"
			}), ""},
			{"controller TLS with CA", dedicated(func(c *config.ControllerScaleOutConfig) { c.PeerCAFile = "/peer/ca.crt" }), "/tls/tls.crt"},
		} {
			cfg := tc.cfg
			if warning, err := resolveControllerScaleOutPeerScheme(&cfg, tc.tlsCert, "development"); err != nil || warning != "" {
				t.Fatalf("%s outside production = (%q, %v), want no warning", tc.name, warning, err)
			}
		}
	})

	// L3: a TLS peer hop without a peer CA makes peers verify against the
	// system roots; mesh attestation does not hide that.
	t.Run("TLS without a peer CA warns, even with mesh attestation", func(t *testing.T) {
		for _, env := range []string{"production", "development"} {
			for _, tc := range []struct {
				name    string
				cfg     config.ControllerScaleOutConfig
				tlsCert string
			}{
				{"mesh and a peer-only certificate", dedicated(func(c *config.ControllerScaleOutConfig) {
					c.PeerMeshMTLS, c.PeerTLSCertFile, c.PeerTLSKeyFile = true, "/peer/tls.crt", "/peer/tls.key"
				}), ""},
				{"mesh and the controller certificate", dedicated(func(c *config.ControllerScaleOutConfig) { c.PeerMeshMTLS = true }), "/tls/tls.crt"},
			} {
				cfg := tc.cfg
				warning, err := resolveControllerScaleOutPeerScheme(&cfg, tc.tlsCert, env)
				if err != nil || !strings.Contains(warning, "APEXLOAD_CONTROLLER_PEER_CA_FILE is not set") {
					t.Fatalf("%s with APEXLOAD_ENV=%q = (%q, %v), want a start with the CA warning", tc.name, env, warning, err)
				}
			}
		}
		cfg := dedicated(func(c *config.ControllerScaleOutConfig) {
			c.PeerTLSCertFile, c.PeerTLSKeyFile = "/peer/tls.crt", "/peer/tls.key"
		})
		if warning, err := resolveControllerScaleOutPeerScheme(&cfg, "", "development"); err != nil || !strings.Contains(warning, "APEXLOAD_CONTROLLER_PEER_CA_FILE is not set") {
			t.Fatalf("peer-only TLS without a CA outside production = (%q, %v), want the CA warning", warning, err)
		}
	})

	t.Run("scale-out off changes nothing", func(t *testing.T) {
		cfg := config.ControllerScaleOutConfig{PeerScheme: "http"}
		if warning, err := resolveControllerScaleOutPeerScheme(&cfg, "/tls/tls.crt", "production"); err != nil || warning != "" || cfg.PeerScheme != "http" {
			t.Fatalf("scale-out off = (%q, %v, scheme %q), want untouched", warning, err, cfg.PeerScheme)
		}
	})
}

func TestStandaloneExecutionTermEnabled(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	cases := []struct {
		name                                 string
		values                               map[string]string
		ha, scaleOut, staticTarget, postgres bool
		want                                 bool
	}{
		{name: "static generators on PostgreSQL", staticTarget: true, postgres: true, want: true},
		{name: "dynamic generators on PostgreSQL", values: map[string]string{"APEXLOAD_DYNAMIC_GENERATORS": "true"}, postgres: true, want: true},
		{name: "PaaS orchestrator", values: map[string]string{"APEXLOAD_ENVIRONMENT": "azure_container_apps"}, postgres: true, want: true},
		{name: "SQLite is opt-in", staticTarget: true, want: false},
		{name: "SQLite opt-in", values: map[string]string{"APEXLOAD_CONTROLLER_STANDALONE_TERM": "true"}, staticTarget: true, want: true},
		{name: "no generators", postgres: true, want: false},
		{name: "no generators even when asked", values: map[string]string{"APEXLOAD_CONTROLLER_STANDALONE_TERM": "true"}, postgres: true, want: false},
		{name: "HA has its own lease", ha: true, staticTarget: true, postgres: true, want: false},
		{name: "scale-out has its own leases", scaleOut: true, staticTarget: true, postgres: true, want: false},
		{name: "operator opt-out", values: map[string]string{"APEXLOAD_CONTROLLER_STANDALONE_TERM": "false"}, staticTarget: true, postgres: true, want: false},
	}
	for _, tc := range cases {
		if got := standaloneExecutionTermEnabled(env(tc.values), tc.ha, tc.scaleOut, tc.staticTarget, tc.postgres); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStoreBackendIsPostgres(t *testing.T) {
	for backend, want := range map[string]bool{"postgres": true, "PostgreSQL": true, " Postgres ": true, "sqlite": false, "": false} {
		if got := storeBackendIsPostgres(storage.StoreConfig{Backend: backend}); got != want {
			t.Errorf("storeBackendIsPostgres(%q) = %v, want %v", backend, got, want)
		}
	}
}

func writeControllerTestSelfSignedCert(t *testing.T, dir, name string, dnsNames []string) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     dnsNames,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	// IP addresses go in the IP SANs.
	tmpl.DNSNames = nil
	for _, name := range dnsNames {
		if ip := net.ParseIP(name); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, name)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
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

// L2: a peer certificate that would fail its peers' verification stops a
// production controller at startup and is logged elsewhere.
func TestCheckServedPeerCertificate(t *testing.T) {
	dir := t.TempDir()
	const serverName = "apexload-controller.apexload.svc.cluster.local"
	served, servedKey := writeControllerTestSelfSignedCert(t, dir, "served", []string{serverName})
	other, _ := writeControllerTestSelfSignedCert(t, dir, "other", []string{serverName})
	noEnv := func(string) string { return "" }
	cfg := config.ControllerScaleOutConfig{Enabled: true, PeerListenAddr: ":8090", PeerTLSCertFile: served, PeerTLSKeyFile: servedKey, PeerCAFile: other, PeerTLSServerName: serverName}
	if _, err := checkServedPeerCertificate(cfg, "", "", "production", noEnv); err == nil || !strings.Contains(err.Error(), "does not verify against APEXLOAD_CONTROLLER_PEER_CA_FILE") {
		t.Fatalf("certificate outside the peer CA in production = %v, want a refusal", err)
	}
	if warning, err := checkServedPeerCertificate(cfg, "", "", "development", noEnv); err != nil || !strings.Contains(warning, "does not verify against APEXLOAD_CONTROLLER_PEER_CA_FILE") {
		t.Fatalf("certificate outside the peer CA outside production = (%q, %v), want a warning", warning, err)
	}
	cfg.PeerCAFile = served
	if warning, err := checkServedPeerCertificate(cfg, "", "", "production", noEnv); err != nil || warning != "" {
		t.Fatalf("certificate from the peer CA = (%q, %v), want a clean start", warning, err)
	}
	// Without a server name, peers verify the host they dial.
	cfg.PeerTLSServerName = ""
	for key, host := range map[string]string{"APEXLOAD_CONTROLLER_INTERNAL_ADDR": "10.0.0.7:8090", "APEXLOAD_POD_IP": "10.0.0.8"} {
		getenv := func(k string) string {
			if k == key {
				return host
			}
			return ""
		}
		wantHost := strings.TrimSuffix(host, ":8090")
		if _, err := checkServedPeerCertificate(cfg, "", "", "production", getenv); err == nil || !strings.Contains(err.Error(), wantHost) {
			t.Fatalf("certificate without the dialed host %s = %v, want a refusal naming it", wantHost, err)
		}
	}
}

// Review L-b: without a peer TLS server name, the startup check verifies the
// host this controller will advertise, as controllerInternalAddress derives
// it: an explicit APEXLOAD_CONTROLLER_PEER_ADDR host, the API listen host with
// the api opt-out, a listen host name resolved as net.Listen resolves it, and
// the pod IP only for an unspecified host.
func TestCheckServedPeerCertificateVerifiesAdvertisedHost(t *testing.T) {
	const podIP = "10.0.0.8"
	for _, tc := range []struct {
		name           string
		peerListenAddr string
		apiAddr        string
		wantHost       string
	}{
		{name: "explicit peer listen host", peerListenAddr: "10.0.0.9:8090", wantHost: "10.0.0.9"},
		{name: "api opt-out with an API listen host", apiAddr: "10.0.0.11:8080", wantHost: "10.0.0.11"},
		{name: "listen host name", peerListenAddr: "localhost:8090", wantHost: "127.0.0.1"},
		{name: "unspecified listen host", peerListenAddr: "0.0.0.0:8090", wantHost: podIP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(key string) string {
				switch key {
				case "APEXLOAD_POD_IP":
					return podIP
				case "APEXLOAD_ADDR":
					return tc.apiAddr
				}
				return ""
			}
			check := func(certFile, keyFile string) (string, error) {
				cfg := config.ControllerScaleOutConfig{Enabled: true, PeerListenAddr: tc.peerListenAddr, PeerCAFile: certFile}
				if tc.peerListenAddr == "" {
					// The api opt-out serves the controller's own pair.
					return checkServedPeerCertificate(cfg, certFile, keyFile, "production", getenv)
				}
				cfg.PeerTLSCertFile, cfg.PeerTLSKeyFile = certFile, keyFile
				return checkServedPeerCertificate(cfg, "", "", "production", getenv)
			}
			cert, key := writeControllerTestSelfSignedCert(t, t.TempDir(), "served", []string{tc.wantHost})
			if warning, err := check(cert, key); err != nil || warning != "" {
				t.Fatalf("certificate for the advertised host %s = (%q, %v), want a clean start", tc.wantHost, warning, err)
			}
			if tc.wantHost == podIP {
				return
			}
			podCert, podKey := writeControllerTestSelfSignedCert(t, t.TempDir(), "pod", []string{podIP})
			if _, err := check(podCert, podKey); err == nil || !strings.Contains(err.Error(), `"`+tc.wantHost+`"`) {
				t.Fatalf("certificate for the pod IP only = %v, want a refusal naming the advertised host %s", err, tc.wantHost)
			}
		})
	}
}

// L5: the production peer-TLS refusal holds on the controller's real startup
// path, before it connects to PostgreSQL or Redis.
func TestRunControllerRefusesPlainHTTPPeerHopInProduction(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.key")
	if err := os.WriteFile(keyPath, []byte(strings.Repeat("ab", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"APEXLOAD_ENV":                             "production",
		"APEXLOAD_ENVIRONMENT":                     "",
		"WEBSITE_SITE_NAME":                        "",
		"APEXLOAD_CONTROLLER_SCALE_OUT":            "true",
		"APEXLOAD_CONTROLLER_HA":                   "true",
		"APEXLOAD_CONTROLLER_AUTOSCALING":          "",
		"APEXLOAD_CONTROLLER_MAX_SLOTS":            "",
		"APEXLOAD_CONTROLLER_STANDBYS":             "",
		"APEXLOAD_STORE":                           "postgres",
		"APEXLOAD_DATABASE_URL":                    "postgres://apexload:unused@127.0.0.1:1/apexload?sslmode=disable",
		"APEXLOAD_CACHE_BACKEND":                   "redis",
		"APEXLOAD_REDIS_URL":                       "redis://127.0.0.1:1/0",
		"APEXLOAD_CONTROLLER_PEER_KEY_FILE":        keyPath,
		"APEXLOAD_ADDR":                            "",
		"APEXLOAD_METRICS_ADDR":                    "",
		"APEXLOAD_CONTROLLER_PEER_ADDR":            "",
		"APEXLOAD_CONTROLLER_TLS_CERT_FILE":        "",
		"APEXLOAD_CONTROLLER_TLS_KEY_FILE":         "",
		"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE":   "",
		"APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE":    "",
		"APEXLOAD_CONTROLLER_PEER_CA_FILE":         "",
		"APEXLOAD_CONTROLLER_PEER_SCHEME":          "",
		"APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME": "",
		"APEXLOAD_CONTROLLER_PEER_MESH_MTLS":       "",
		"APEXLOAD_CONTROLLER_INTERNAL_ADDR":        "",
	} {
		t.Setenv(k, v)
	}
	err := runController()
	if err == nil || !strings.Contains(err.Error(), "requires TLS on the controller peer hop") {
		t.Fatalf("runController with a plain-HTTP peer hop in production = %v, want the peer TLS refusal", err)
	}
}

func TestValidateOutboundProxyEnvironment(t *testing.T) {
	const reverse = "APEXLOAD_REVERSE_GENERATOR_PROXY"
	settings := []string{"APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "APEXLOAD_INTEGRATION_PROXY", reverse}
	for _, invalid := range append([]string{""}, settings...) {
		t.Run(invalid, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(previous)
			for _, name := range settings {
				t.Setenv(name, "")
			}
			if invalid != "" {
				t.Setenv(invalid, "http://user:s3cr3t@proxy")
			}
			err := validateOutboundProxyEnvironment()
			if wantErr := invalid != "" && invalid != reverse; (err != nil) != wantErr || err != nil && !strings.Contains(err.Error(), invalid) {
				t.Fatalf("err = %v, want an error = %v", err, wantErr)
			}
			if warned := strings.Contains(logs.String(), "setting="+reverse); warned != (invalid == reverse) {
				t.Fatalf("warned = %v: %s", warned, &logs)
			}
			if err != nil && strings.Contains(err.Error(), "s3cr3t") || strings.Contains(logs.String(), "s3cr3t") {
				t.Fatalf("the value was shown: %v %s", err, &logs)
			}
		})
	}
}
