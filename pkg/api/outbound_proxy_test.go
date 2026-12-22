package api

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy"
	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
	"github.com/jasonczech/apexload/pkg/storage"
)

// clearAPIProxyEnv also clears the settings the connectivity report validates.
func clearAPIProxyEnv(t *testing.T) {
	t.Helper()
	netpolicytest.SetProxyEnv(t, "")
	for _, key := range []string{
		netpolicy.IntegrationProxyEnv, "APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
		"APEXLOAD_CONTROLLER_PEER_CA_FILE", "APEXLOAD_ACTIVE_ENDPOINT_CA_FILE", "APEXLOAD_GRPC_TLS_CA",
	} {
		t.Setenv(key, "")
	}
}

func TestBuildPeerHTTPTransportBypassesProxy(t *testing.T) {
	const host = "controller-1.peers.test"
	for _, tc := range []struct {
		name      string
		wantProxy bool
	}{
		{"peer transport", false},
		// The control: the same request does reach the proxy once a proxy is set.
		{"with environment proxy", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var direct atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { direct.Add(1) }))
			defer upstream.Close()
			_, port, _ := net.SplitHostPort(upstream.Listener.Addr().String())
			netpolicytest.UseResolver(t, map[string]string{host: "127.0.0.1"})
			proxy := netpolicytest.NewProxy(t)
			netpolicytest.SetProxyEnv(t, proxy.URL)
			t.Setenv(netpolicy.IntegrationProxyEnv, "env")

			tr, err := (&Server{}).buildPeerHTTPTransport(3 * time.Second)
			if err != nil {
				t.Fatalf("buildPeerHTTPTransport: %v", err)
			}
			if tc.wantProxy {
				proxyURL, _ := url.Parse(proxy.URL)
				tr.Proxy = http.ProxyURL(proxyURL)
			} else if tr.Proxy != nil {
				t.Fatal("peer transport has a proxy function")
			}
			resp, err := (&http.Client{Transport: tr, Timeout: 3 * time.Second}).Get("http://" + host + ":" + port + "/")
			if err != nil {
				t.Fatalf("peer request: %v", err)
			}
			resp.Body.Close()
			if proxied := proxy.Hits(host) > 0; proxied != tc.wantProxy || (direct.Load() > 0) == tc.wantProxy {
				t.Fatalf("reached proxy=%v peer=%v, want proxy=%v", proxied, direct.Load() > 0, tc.wantProxy)
			}
		})
	}
}

func TestAPIClientsThroughIntegrationProxy(t *testing.T) {
	get := func(client *http.Client, url string) error {
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	t.Run("confluence", func(t *testing.T) {
		server := NewServer(ServerConfig{})
		settings := server.runner.GetSystemSettings()
		settings.Confluence.Enabled, settings.Confluence.AllowCloud = true, true
		server.runner.settings = settings
		netpolicytest.CheckClient(t, "confluence", func(t *testing.T, host string) error {
			connection := &storage.ConfluenceConnection{
				ID: "proxy", ProjectID: storage.DefaultProjectID, Name: "Proxy", Enabled: true,
				DeploymentType: storage.ConfluenceDeploymentCloud, SiteURL: "https://" + host, SpaceKey: "OPS", ParentPageID: "100",
			}
			client, err := server.confluenceHTTPClient(connection)
			if err != nil {
				t.Fatalf("confluenceHTTPClient: %v", err)
			}
			_, err = checkConfluenceDestinationPageDetails(t.Context(), client, connection, "tok")
			return err
		}, ".atlassian.net")
	})
	t.Run("guarded", func(t *testing.T) {
		netpolicytest.CheckClient(t, "guarded", func(_ *testing.T, host string) error {
			return get(newGuardedHTTPClient("test", 3*time.Second), "http://"+host+"/")
		}, ".corp.test")
	})
	t.Run("host allowlisted", func(t *testing.T) {
		netpolicytest.CheckClient(t, "allowlisted", func(_ *testing.T, host string) error {
			return get(newHostAllowlistedHTTPClient("test", nil, 3*time.Second), "http://"+host+"/")
		}, ".corp.test")
	})
	t.Run("AI agent", func(t *testing.T) {
		netpolicytest.CheckClient(t, "ai", func(t *testing.T, host string) error {
			if err := get(newAIAgentAllowlistedHTTPClient(nil, nil, 3*time.Second), "http://"+host+"/"); err != nil {
				return sanitizeAIAgentTransportError(t.Context(), err)
			}
			return nil
		}, ".corp.test")
	})
}

func TestIntegrationProxyClientsInAPI(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("api-via-proxy"))
	}))
	defer proxy.Close()

	clearAPIProxyEnv(t)
	t.Setenv(netpolicy.IntegrationProxyEnv, "env")
	t.Setenv("HTTP_PROXY", proxy.URL)

	t.Run("guarded client cache normalizes mode and honors proxy env changes", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "env")
		cEnv := newGuardedHTTPClient("test", 3*time.Second)
		t.Setenv(netpolicy.IntegrationProxyEnv, " ENV ")
		cEnvUpper := newGuardedHTTPClient("test", 3*time.Second)
		if cEnv != cEnvUpper {
			t.Fatal("expected normalized APEXLOAD_INTEGRATION_PROXY cache key")
		}

		t.Setenv("HTTP_PROXY", "http://127.0.0.1:2")
		cDifferentProxy := newGuardedHTTPClient("test", 3*time.Second)
		if cEnv == cDifferentProxy {
			t.Fatal("expected distinct cached client when HTTP_PROXY changes")
		}

		t.Setenv(netpolicy.IntegrationProxyEnv, "off")
		t.Setenv("HTTP_PROXY", proxy.URL)
		cOff := newGuardedHTTPClient("test", 3*time.Second)
		if cEnv == cOff {
			t.Fatal("expected distinct cached clients when APEXLOAD_INTEGRATION_PROXY changes")
		}
		before := proxyHits.Load()
		if _, err := cOff.Get("http://nonexistent-split-horizon.invalid/off"); err == nil {
			t.Fatal("expected off-mode guarded client to fail direct lookup instead of using proxy")
		}
		if proxyHits.Load() != before {
			t.Fatal("off-mode guarded client must not contact proxy")
		}
	})

	t.Run("AI agent client keeps metadata block unconditional and validates proxy eagerly", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "env")
		t.Setenv("HTTP_PROXY", proxy.URL)
		before := proxyHits.Load()
		client := newAIAgentAllowlistedHTTPClient([]string{"169.254.169.254"}, nil, 3*time.Second)
		_, err := client.Get("http://169.254.169.254/latest/meta-data/")
		if err == nil {
			t.Fatal("expected metadata endpoint to remain blocked even when allowlisted")
		}
		if proxyHits.Load() != before {
			t.Fatal("blocked metadata request must not hit proxy")
		}

		t.Setenv(netpolicy.IntegrationProxyEnv, "http://user:pw@bad-proxy")
		_, err = newAIAgentHTTPClient(AIAgentSettings{Provider: aiAgentProviderOpenAICompatible, BaseURL: "https://api.openai.com/v1"}, 3*time.Second)
		if err == nil || strings.Contains(err.Error(), "pw") {
			t.Fatalf("expected eager sanitized proxy error, got %v", err)
		}
	})
}

func TestCAPathValidation(t *testing.T) {
	upstream := httptest.NewTLSServer(http.NotFoundHandler())
	defer upstream.Close()
	valid := tlsServerCertPEM(t, upstream)
	dir := t.TempDir()
	path := filepath.Join(dir, "ca.crt")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a certificate block with headers is not loaded", func(t *testing.T) {
		withHeader := strings.Replace(valid, "-----BEGIN CERTIFICATE-----\n", "-----BEGIN CERTIFICATE-----\nComment: x\n\n", 1)
		for content, want := range map[string]bool{withHeader: false, valid: true, withHeader + valid: true} {
			write(content)
			_, err := validateCAFile(path, maxCAFileBytes)
			if loaded := x509.NewCertPool().AppendCertsFromPEM([]byte(content)); loaded != want || (err == nil) != want {
				t.Errorf("AppendCertsFromPEM = %v, validateCAFile err = %v, want accepted = %v", loaded, err, want)
			}
		}
	})

	t.Run("results are reused for a short time", func(t *testing.T) {
		now := time.Now()
		cache := newCAPathCache()
		cache.now = func() time.Time { return now }
		for _, directory := range []bool{false, true} {
			target := path
			if directory {
				target = dir
			}
			write("not a certificate")
			if cache.start(target, directory).wait(t.Context()) == nil {
				t.Fatal("invalid file accepted")
			}
			write(valid)
			now = now.Add(caPathCheckTTL - time.Second)
			if cache.start(target, directory).wait(t.Context()) == nil {
				t.Fatal("the files were read again within the TTL")
			}
			now = now.Add(time.Second)
			if err := cache.start(target, directory).wait(t.Context()); err != nil {
				t.Fatalf("after the TTL: %v", err)
			}
		}
	})

	t.Run("a stuck file system does not block callers or collect goroutines", func(t *testing.T) {
		clearAPIProxyEnv(t)
		stuck := filepath.Join(dir, "stuck.crt")
		var reads atomic.Int32
		release := make(chan struct{})
		cache := newCAPathCache()
		cache.validate = func(path string, directory bool) error {
			if path == stuck {
				reads.Add(1)
				<-release
			}
			return validateCAPath(path, directory)
		}
		previous := caPathChecks
		caPathChecks = cache
		t.Cleanup(func() { caPathChecks = previous })
		write(valid)
		t.Setenv("SSL_CERT_FILE", stuck)
		t.Setenv("APEXLOAD_GRPC_TLS_CA", path)

		started := time.Now()
		var callers sync.WaitGroup
		for range 10 {
			callers.Go(func() {
				report := outboundConnectivityReport(100 * time.Millisecond)
				if report.Status != readinessStatusDegraded || len(report.Problems) != 1 || !strings.Contains(problemsFor(report, "SSL_CERT_FILE"), "did not finish") {
					t.Errorf("report = %+v, want only the stuck path as a problem", report)
				}
			})
		}
		callers.Wait()
		check := (&Server{}).platformIntegrationsReadinessWithSettings(readinessSettingsSnapshot{})
		if trust := check.Details["tls_trust"].(map[string]any); check.Status != readinessStatusDegraded || trust["status"] != readinessStatusDegraded {
			t.Errorf("readiness = %+v, want degraded", check)
		}
		if elapsed := time.Since(started); elapsed >= defaultSystemReadinessProbeTimeout {
			t.Errorf("callers waited %s", elapsed)
		}
		if got := reads.Load(); got != 1 {
			t.Errorf("%d reads of the stuck path, want 1", got)
		}
		if err := os.WriteFile(stuck, []byte(valid), 0o600); err != nil {
			t.Fatal(err)
		}
		close(release)
		if report := outboundConnectivityReport(caPathAdminWait); len(report.Problems) != 0 {
			t.Errorf("after recovery: %+v", report.Problems)
		}
	})

	t.Run("a directory has a byte budget", func(t *testing.T) {
		large := t.TempDir()
		for i := range maxCADirectoryBytes/maxCAFileBytes + 1 {
			name := filepath.Join(large, strconv.Itoa(i))
			if err := os.WriteFile(name, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(name, maxCAFileBytes); err != nil {
				t.Fatal(err)
			}
		}
		if err := validateCADirectory(large); !errors.Is(err, errCADirectoryTooMuch) {
			t.Fatalf("err = %v, want the scan limit", err)
		}
	})
}

func TestConfluenceUncheckedTargetLogNamesIntegration(t *testing.T) {
	const host = "log-label.atlassian.net"
	server := NewServer(ServerConfig{})
	settings := server.runner.GetSystemSettings()
	settings.Confluence.Enabled, settings.Confluence.AllowCloud = true, true
	server.runner.settings = settings
	netpolicytest.UseResolver(t, nil)
	netpolicytest.SetProxyEnv(t, netpolicytest.NewProxy(t).URL)
	t.Setenv(netpolicy.IntegrationProxyEnv, "env")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	client, err := server.confluenceHTTPClient(&storage.ConfluenceConnection{
		ID: "log", ProjectID: storage.DefaultProjectID, Name: "Log", Enabled: true,
		DeploymentType: storage.ConfluenceDeploymentCloud, SiteURL: "https://" + host, SpaceKey: "OPS", ParentPageID: "100",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := client.Get("https://" + host + "/"); err == nil {
		resp.Body.Close()
	}
	if got := logs.String(); !strings.Contains(got, "integration=confluence") || !strings.Contains(got, "target_host="+host) {
		t.Fatalf("logs = %q", got)
	}
}

func TestConnectionTestReportsStrictRefusal(t *testing.T) {
	netpolicytest.UseResolver(t, nil)
	netpolicytest.SetProxyEnv(t, netpolicytest.NewProxy(t).URL)
	t.Setenv(netpolicy.IntegrationProxyEnv, "env-strict")
	server := NewServer(ServerConfig{})
	settings := server.runner.GetSystemSettings()
	settings.Prometheus = PrometheusSettings{Enabled: true, BaseURL: "http://strict-diagnostics.corp.test", TimeoutSeconds: 5}
	settings.Revision = "saved-r1"
	server.runner.mu.Lock()
	server.runner.settings = settings
	server.runner.mu.Unlock()
	resp := httptest.NewRecorder()
	server.handleConnectionTest(resp, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(
		fmt.Sprintf(`{"provider":"prometheus","expected_revision":%q}`, systemSettingsRevision(settings)))))
	if resp.Code != http.StatusBadGateway || !strings.Contains(resp.Body.String(), "APEXLOAD_INTEGRATION_PROXY=env-strict") {
		t.Fatalf("status %d: %s", resp.Code, resp.Body)
	}
}

func problemsFor(report OutboundConnectivityResponse, setting string) string {
	var messages []string
	for _, problem := range report.Problems {
		if problem.Setting == setting {
			messages = append(messages, problem.Message)
		}
	}
	return strings.Join(messages, "\n")
}

func TestOutboundConnectivityReportValidatesConfiguration(t *testing.T) {
	upstream := httptest.NewTLSServer(http.NotFoundHandler())
	defer upstream.Close()
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	validCA := write("good/ca.crt", tlsServerCertPEM(t, upstream))
	write("good/README", "not a certificate")
	goodDir := filepath.Dir(validCA)
	noCert := write("bad/ca.crt", "not a certificate")
	badDER := write("badder/ca.crt", "-----BEGIN CERTIFICATE-----\naGVsbG8=\n-----END CERTIFICATE-----\n")
	missing := filepath.Join(dir, "missing.crt")

	t.Run("valid", func(t *testing.T) {
		clearAPIProxyEnv(t)
		t.Setenv(netpolicy.IntegrationProxyEnv, "env-strict")
		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "system")
		t.Setenv("HTTPS_PROXY", "http://user:secret-pass@proxy.corp:8443/?token=secret-query")
		t.Setenv("NO_PROXY", "localhost, .svc")
		t.Setenv("SSL_CERT_DIR", goodDir)
		t.Setenv("NODE_EXTRA_CA_CERTS", validCA)
		report := outboundConnectivityReport(caPathAdminWait)
		if report.Status != readinessStatusReady || len(report.Problems) != 0 || len(report.Notes) != 0 || strings.Join(report.OutboundProxy.NoProxy, "|") != "localhost|.svc" {
			t.Fatalf("report = %+v, want ready", report)
		}
		if report.OutboundProxy.IntegrationProxyMode != "env-strict" || report.OutboundProxy.HTTPEngineDefaultMode != "system" ||
			report.OutboundProxy.HTTPSProxy != "http://proxy.corp:8443" || len(report.TLSTrust.Paths) != 2 {
			t.Fatalf("report = %+v", report)
		}
		if encoded, _ := json.Marshal(report); strings.Contains(string(encoded), "secret") {
			t.Fatalf("report leaked a credential: %s", encoded)
		}
	})

	t.Run("CA paths", func(t *testing.T) {
		clearAPIProxyEnv(t)
		t.Setenv("SSL_CERT_FILE", missing)
		t.Setenv("NODE_EXTRA_CA_CERTS", noCert)
		t.Setenv("APEXLOAD_GRPC_TLS_CA", badDER)
		t.Setenv("SSL_CERT_DIR", goodDir+string(os.PathListSeparator)+filepath.Dir(noCert)+string(os.PathListSeparator)+missing)
		report := outboundConnectivityReport(caPathAdminWait)
		if report.TLSTrust.Status != readinessStatusDegraded || report.OutboundProxy.Status != readinessStatusReady || len(report.Problems) != 5 {
			t.Fatalf("report = %+v, want five CA problems", report)
		}
		for setting, want := range map[string]string{
			"SSL_CERT_FILE": "does not exist", "NODE_EXTRA_CA_CERTS": "no valid PEM certificate",
			"APEXLOAD_GRPC_TLS_CA": "no valid PEM certificate", "SSL_CERT_DIR": "no valid PEM certificate",
		} {
			if got := problemsFor(report, setting); !strings.Contains(got, want) {
				t.Errorf("%s problem = %q, want %q", setting, got, want)
			}
		}
	})

	if os.Geteuid() != 0 {
		t.Run("unreadable CA file", func(t *testing.T) {
			clearAPIProxyEnv(t)
			unreadable := write("unreadable.crt", tlsServerCertPEM(t, upstream))
			if err := os.Chmod(unreadable, 0); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SSL_CERT_FILE", unreadable)
			if got := problemsFor(outboundConnectivityReport(caPathAdminWait), "SSL_CERT_FILE"); !strings.Contains(got, "not readable") {
				t.Fatalf("problem = %q", got)
			}
		})
	}

	t.Run("proxy modes without a proxy", func(t *testing.T) {
		for _, mode := range []string{"env", "env-strict"} {
			clearAPIProxyEnv(t)
			t.Setenv(netpolicy.IntegrationProxyEnv, mode)
			t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "system")
			report := outboundConnectivityReport(caPathAdminWait)
			if got := problemsFor(report, netpolicy.IntegrationProxyEnv); !strings.Contains(got, "no proxy is in effect") || len(report.Problems) != 1 {
				t.Errorf("mode %s: problems = %+v", mode, report.Problems)
			}
			if len(report.Notes) != 1 || report.Notes[0].Setting != "APEXLOAD_HTTP_PROXY_MODE_DEFAULT" {
				t.Errorf("mode %s: notes = %+v", mode, report.Notes)
			}
			t.Setenv("https_proxy", "proxy.corp:3128")
			if report := outboundConnectivityReport(caPathAdminWait); len(report.Problems) != 0 || report.OutboundProxy.HTTPSProxy != "http://proxy.corp:3128" {
				t.Errorf("mode %s with a proxy: %+v", mode, report)
			}
		}
	})

	t.Run("load-only settings do not degrade", func(t *testing.T) {
		// What the Helm chart renders on a controller when only generators proxy.
		clearAPIProxyEnv(t)
		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "system")
		if report := outboundConnectivityReport(caPathAdminWait); report.Status != readinessStatusReady || len(report.Problems) != 0 || len(report.Notes) != 1 {
			t.Fatalf("system without a proxy: %+v", report)
		}
		t.Setenv("HTTPS_PROXY", "socks5h://proxy.corp:1080")
		if report := outboundConnectivityReport(caPathAdminWait); report.Status != readinessStatusReady || len(report.Notes) != 1 || !strings.Contains(report.Notes[0].Message, "SOCKS5") {
			t.Fatalf("socks5 for load traffic: %+v", report)
		}
		if runtime.GOOS == "windows" {
			return // environment names are case-insensitive there, so the two cannot differ
		}
		t.Setenv("https_proxy", "http://other.corp:3128")
		if report := outboundConnectivityReport(caPathAdminWait); report.Status != readinessStatusReady || len(report.Notes) != 1 || !strings.Contains(report.Notes[0].Message, "different values") {
			t.Fatalf("conflicting cases: %+v", report)
		}
	})

	t.Run("a proxy that Go ignores is a problem", func(t *testing.T) {
		for _, value := range []string{"http://proxy.corp:3128\n", " http://proxy.corp:3128", "http://proxy.corp:3128\t"} {
			clearAPIProxyEnv(t)
			t.Setenv(netpolicy.IntegrationProxyEnv, "env")
			t.Setenv("HTTPS_PROXY", value)
			report := outboundConnectivityReport(caPathAdminWait)
			if report.OutboundProxy.HTTPSProxy != "invalid" || !strings.Contains(problemsFor(report, "HTTPS_PROXY"), "connect directly") ||
				!strings.Contains(problemsFor(report, netpolicy.IntegrationProxyEnv), "no proxy is in effect") {
				t.Errorf("%q: %+v", value, report)
			}
		}
	})

	t.Run("the variable that other clients read first is checked too", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("environment names are case-insensitive on Windows, so the two cannot differ")
		}
		clearAPIProxyEnv(t)
		t.Setenv("https_proxy", "http://proxy.corp:3128")
		t.Setenv("HTTPS_PROXY", "http://svc:2024#x@proxy.corp:3128")
		report := outboundConnectivityReport(caPathAdminWait)
		if report.OutboundProxy.HTTPSProxy != "http://proxy.corp:3128" || !strings.Contains(problemsFor(report, "HTTPS_PROXY"), "percent-encode") || problemsFor(report, "https_proxy") != "" {
			t.Fatalf("report = %+v", report)
		}
		if len(report.Notes) != 1 || !strings.Contains(report.Notes[0].Message, "reverse-connected generators read the upper-case one") {
			t.Fatalf("notes = %+v", report.Notes)
		}
	})

	t.Run("a proxy without a host name suits load traffic only", func(t *testing.T) {
		clearAPIProxyEnv(t)
		t.Setenv("HTTPS_PROXY", ":3128")
		if report := outboundConnectivityReport(caPathAdminWait); len(report.Problems) != 0 || report.OutboundProxy.HTTPSProxy != "http://:3128" {
			t.Fatalf("integrations off: %+v", report)
		}
		t.Setenv(netpolicy.IntegrationProxyEnv, "env")
		if got := problemsFor(outboundConnectivityReport(caPathAdminWait), "HTTPS_PROXY"); !strings.Contains(got, "integration clients refuse it") {
			t.Fatalf("problem = %q", got)
		}
	})

	t.Run("NO_PROXY with a pasted URL is withheld", func(t *testing.T) {
		for _, value := range []string{"a.b,http://user:pa,ss@proxy", "a.b,user:pa,ss@proxy", "a.b,http://pa,ss"} {
			clearAPIProxyEnv(t)
			t.Setenv("NO_PROXY", value)
			report := outboundConnectivityReport(caPathAdminWait)
			encoded, _ := json.Marshal(report)
			if strings.Join(report.OutboundProxy.NoProxy, "|") != "withheld" || problemsFor(report, "NO_PROXY") == "" || strings.Contains(string(encoded), "pa,ss") || strings.Contains(string(encoded), "user:pa") {
				t.Errorf("%q: %s", value, encoded)
			}
		}
	})

	t.Run("socks5 and malformed proxies", func(t *testing.T) {
		clearAPIProxyEnv(t)
		t.Setenv(netpolicy.IntegrationProxyEnv, "env")
		t.Setenv("HTTPS_PROXY", "socks5://user:secret@proxy.corp:1080")
		t.Setenv("HTTP_PROXY", "http://user:secret@proxy:bad port")
		report := outboundConnectivityReport(caPathAdminWait)
		if got := problemsFor(report, "HTTPS_PROXY"); !strings.Contains(got, "SOCKS5") || !strings.Contains(got, "integration clients") {
			t.Fatalf("socks5 problem = %q", got)
		}
		if got := problemsFor(report, "HTTP_PROXY"); !strings.Contains(got, "not a valid proxy URL") {
			t.Fatalf("malformed problem = %q", got)
		}
		if encoded, _ := json.Marshal(report); strings.Contains(string(encoded), "secret") {
			t.Fatalf("report leaked a credential: %s", encoded)
		}
	})

	t.Run("invalid modes", func(t *testing.T) {
		clearAPIProxyEnv(t)
		t.Setenv(netpolicy.IntegrationProxyEnv, "http://user:top-secret@bad")
		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "http://user:other-secret@bad")
		report := outboundConnectivityReport(caPathAdminWait)
		if report.OutboundProxy.IntegrationProxyMode != "invalid" || report.OutboundProxy.HTTPEngineDefaultMode != "invalid" || len(report.Problems) != 2 {
			t.Fatalf("report = %+v", report)
		}
		if encoded, _ := json.Marshal(report); strings.Contains(string(encoded), "secret") {
			t.Fatalf("report leaked a configured value: %s", encoded)
		}
	})
}

// The anonymous probe keeps its status code and says only that something is
// wrong; the detail needs a system administrator.
func TestOutboundConnectivityDetailRequiresSystemAdmin(t *testing.T) {
	server := configureOIDCDiagnosticsServer(t)
	clearAPIProxyEnv(t)
	t.Setenv(netpolicy.IntegrationProxyEnv, "env")
	t.Setenv("HTTPS_PROXY", "socks5://user:proxy-secret@detail-proxy.corp:1080")
	t.Setenv("SSL_CERT_FILE", "/detail-path/ca.crt")

	get := func(path string, roles ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for _, role := range roles {
			req.AddCookie(oidcAdminSessionCookie(t, server, role))
		}
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp
	}

	// The probe runs on a controller whose other checks pass, so its status code
	// depends on the connectivity problems alone.
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	probed := NewServer(ServerConfig{MaxConcurrent: 2, Addr: ":8080", Store: store})
	probed.staticFS = readinessTestStaticFS()
	refreshRuntimeReadinessForTest(t, probed)
	probe := httptest.NewRecorder()
	probed.mux.ServeHTTP(probe, httptest.NewRequest(http.MethodGet, "/api/v1/system/readiness", nil))
	if probe.Code != http.StatusOK {
		t.Fatalf("readiness status = %d, want 200: %s", probe.Code, probe.Body)
	}
	var payload SystemReadinessResponse
	if err := json.Unmarshal(probe.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	check := assertReadinessCheck(t, payload, "platform_integrations", readinessStatusDegraded)
	for _, half := range []string{"outbound_proxy", "tls_trust"} {
		details, _ := check.Details[half].(map[string]any)
		if len(details) != 1 || details["status"] != readinessStatusDegraded {
			t.Errorf("anonymous %s = %v, want only a degraded status", half, details)
		}
	}
	for _, private := range []string{"detail-proxy", "detail-path", "proxy-secret", "socks5"} {
		if strings.Contains(probe.Body.String(), private) {
			t.Errorf("anonymous readiness contains %q: %s", private, probe.Body)
		}
	}

	if got := get(outboundConnectivityPath).Code; got != http.StatusUnauthorized {
		t.Errorf("anonymous detail status = %d, want 401", got)
	}
	if got := get(outboundConnectivityPath, RoleViewer).Code; got != http.StatusForbidden {
		t.Errorf("viewer detail status = %d, want 403", got)
	}
	admin := get(outboundConnectivityPath, RoleSystemAdmin)
	if admin.Code != http.StatusOK || !strings.Contains(admin.Body.String(), "detail-proxy.corp") || !strings.Contains(admin.Body.String(), "/detail-path/ca.crt") {
		t.Fatalf("admin detail = %d %s", admin.Code, admin.Body)
	}
	if strings.Contains(admin.Body.String(), "proxy-secret") {
		t.Fatalf("admin detail leaked the proxy password: %s", admin.Body)
	}
}

func TestConfigDefaultsReportHTTPProxyModeDefault(t *testing.T) {
	server := NewServer(ServerConfig{})
	for value, want := range map[string]string{"": "none", "none": "none", "system": "system"} {
		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", value)
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/v1/dsl/config-defaults", nil))
		var payload dslConfigDefaultsResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.HTTPProxyModeDefault != want || payload.Config.HTTP.ProxyMode != "" {
			t.Errorf("%q: default = %q, config proxy_mode = %q, want %q and unset", value, payload.HTTPProxyModeDefault, payload.Config.HTTP.ProxyMode, want)
		}
	}
}

func TestOutboundProxyProvenanceAndErrorClassification(t *testing.T) {
	t.Run("captureAPEXLoadEnv captures valid modes and sanitizes invalid credentialed values", func(t *testing.T) {
		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "system")
		t.Setenv("APEXLOAD_INTEGRATION_PROXY", "env")
		env := captureAPEXLoadEnv()
		if env["APEXLOAD_HTTP_PROXY_MODE_DEFAULT"] != "system" || env["APEXLOAD_INTEGRATION_PROXY"] != "env" {
			t.Fatalf("missing proxy modes in provenance env: %+v", env)
		}

		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "http://user:s3cr3t-a@proxy:3128")
		t.Setenv("APEXLOAD_INTEGRATION_PROXY", "http://user:s3cr3t-b@proxy:3128")
		badEnv := captureAPEXLoadEnv()
		if badEnv["APEXLOAD_HTTP_PROXY_MODE_DEFAULT"] != "invalid" || badEnv["APEXLOAD_INTEGRATION_PROXY"] != "invalid" {
			t.Fatalf("expected invalid sentinel values, got %+v", badEnv)
		}
	})

	t.Run("proxy error classifiers preserve proxy and policy diagnostics", func(t *testing.T) {
		proxyDNSErr := classifyConfluenceTransportError("Confluence test", errors.New(`integration proxy host "proxy-typo.invalid" could not be resolved`))
		if !strings.Contains(proxyDNSErr.Error(), "integration proxy connection failed") {
			t.Fatalf("unexpected Confluence proxy DNS error: %v", proxyDNSErr)
		}
		destDNSErr := classifyConfluenceTransportError("Confluence test", errors.New("Confluence destination host could not be resolved"))
		if !strings.Contains(destDNSErr.Error(), "destination host could not be resolved") {
			t.Fatalf("unexpected Confluence dest DNS error: %v", destDNSErr)
		}
		policyErr := classifyConfluenceTransportError("Confluence test", errors.New("outbound connection to 10.0.0.5 blocked by network policy"))
		if !strings.Contains(policyErr.Error(), "outside approved network policy") {
			t.Fatalf("unexpected Confluence policy error: %v", policyErr)
		}
		mismatchErr := classifyConfluenceTransportError("Confluence test", errors.New("Confluence destination host mismatch"))
		if !strings.Contains(mismatchErr.Error(), "outside approved network policy") {
			t.Fatalf("unexpected Confluence host mismatch error: %v", mismatchErr)
		}
		for _, raw := range []string{
			"outbound connection to 10.0.0.5 blocked by network policy",
			"integration proxy address 169.254.169.254 is blocked",
			"integration proxy host is empty",
			"integration proxy URL must include a host",
			"invalid integration proxy configuration",
		} {
			got := sanitizeAIAgentTransportError(context.Background(), errors.New(raw))
			if !strings.Contains(got.Error(), "blocked by outbound security policy") {
				t.Fatalf("AI agent error %q mapped to %v", raw, got)
			}
		}
	})
}
