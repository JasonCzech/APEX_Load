package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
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
	cfg := config.ControllerScaleOutConfig{Enabled: true, PeerScheme: ""}
	if err := resolveControllerScaleOutPeerScheme(&cfg, "/tls/tls.crt", ""); err != nil {
		t.Fatalf("default empty PeerScheme with TLS failed: %v", err)
	}
	if cfg.PeerScheme != "https" {
		t.Fatalf("PeerScheme = %q, want https", cfg.PeerScheme)
	}

	explicitHTTP := config.ControllerScaleOutConfig{Enabled: true, PeerScheme: "http"}
	if err := resolveControllerScaleOutPeerScheme(&explicitHTTP, "/tls/tls.crt", ""); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("expected explicit http with shared TLS listener to fail, got: %v", err)
	}

	separateInternal := config.ControllerScaleOutConfig{Enabled: true, PeerScheme: "http"}
	if err := resolveControllerScaleOutPeerScheme(&separateInternal, "/tls/tls.crt", "127.0.0.1:8081"); err != nil {
		t.Fatalf("explicit separate internal addr should allow http: %v", err)
	}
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
