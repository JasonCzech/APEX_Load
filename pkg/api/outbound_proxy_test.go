package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy"
)

func clearAPIProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		t.Setenv(key, "")
	}
}

func TestBuildPeerHTTPTransportIgnoresUnreachableProxy(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("peer-direct-ok"))
	}))
	defer upstream.Close()

	clearAPIProxyEnv(t)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv(netpolicy.IntegrationProxyEnv, "env")

	srv := &Server{}
	tr, err := srv.buildPeerHTTPTransport(3 * time.Second)
	if err != nil {
		t.Fatalf("buildPeerHTTPTransport: %v", err)
	}
	if tr.Proxy != nil {
		t.Fatal("expected peer transport Proxy to remain nil")
	}
	resp, err := (&http.Client{Transport: tr, Timeout: 3 * time.Second}).Get(upstream.URL)
	if err != nil {
		t.Fatalf("peer request failed with unreachable proxy env: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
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

	t.Run("host allowlisted client uses proxy for unresolved host", func(t *testing.T) {
		before := proxyHits.Load()
		client := newHostAllowlistedHTTPClient(nil, 3*time.Second)
		resp, err := client.Get("http://nonexistent-split-horizon.invalid/test")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		resp.Body.Close()
		if proxyHits.Load() <= before {
			t.Fatal("expected request to traverse integration proxy")
		}
	})

	t.Run("guarded client cache normalizes mode and honors proxy env changes", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "env")
		cEnv := newGuardedHTTPClient(3 * time.Second)
		t.Setenv(netpolicy.IntegrationProxyEnv, " ENV ")
		cEnvUpper := newGuardedHTTPClient(3 * time.Second)
		if cEnv != cEnvUpper {
			t.Fatal("expected normalized APEXLOAD_INTEGRATION_PROXY cache key")
		}

		t.Setenv("HTTP_PROXY", "http://127.0.0.1:2")
		cDifferentProxy := newGuardedHTTPClient(3 * time.Second)
		if cEnv == cDifferentProxy {
			t.Fatal("expected distinct cached client when HTTP_PROXY changes")
		}

		t.Setenv(netpolicy.IntegrationProxyEnv, "off")
		t.Setenv("HTTP_PROXY", proxy.URL)
		cOff := newGuardedHTTPClient(3 * time.Second)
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

func TestReadinessReportsOutboundProxyAndTLSTrustWithoutSecrets(t *testing.T) {
	t.Run("valid configuration", func(t *testing.T) {
		clearAPIProxyEnv(t)
		t.Setenv(netpolicy.IntegrationProxyEnv, "env")
		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "system")
		t.Setenv("HTTPS_PROXY", "http://user:secret-pass@proxy.corp:8443")
		t.Setenv("NO_PROXY", "localhost,.svc")
		t.Setenv("SSL_CERT_DIR", "/etc/ssl/certs:/etc/apexload/extra-ca")
		t.Setenv("NODE_EXTRA_CA_CERTS", "/etc/apexload/extra-ca/ca.crt")

		proxyDetails, invalid := outboundProxyReadinessDetails()
		if invalid {
			t.Fatal("expected valid proxy details")
		}
		if proxyDetails["integration_proxy_mode"] != "env" || proxyDetails["http_engine_default_mode"] != "system" {
			t.Fatalf("unexpected modes: %+v", proxyDetails)
		}
		if proxyDetails["https_proxy_configured"] != true || proxyDetails["no_proxy_configured"] != true {
			t.Fatalf("expected proxy booleans true: %+v", proxyDetails)
		}
		for _, v := range proxyDetails {
			if s, ok := v.(string); ok && strings.Contains(s, "secret-pass") {
				t.Fatalf("readiness leaked proxy secret: %+v", proxyDetails)
			}
		}

		tlsDetails := tlsTrustReadinessDetails()
		if tlsDetails["ssl_cert_dir_configured"] != true || tlsDetails["ssl_cert_dir_count"] != 2 || tlsDetails["node_extra_ca_certs_configured"] != true {
			t.Fatalf("unexpected tls_trust details: %+v", tlsDetails)
		}
	})

	t.Run("invalid proxy modes degrade platformIntegrationsReadinessWithSettings without leaking raw values", func(t *testing.T) {
		srv := &Server{}
		t.Setenv(netpolicy.IntegrationProxyEnv, "http://user:top-secret@bad")
		t.Setenv("APEXLOAD_HTTP_PROXY_MODE_DEFAULT", "http://user:other-secret@bad")
		check := srv.platformIntegrationsReadinessWithSettings(readinessSettingsSnapshot{})
		if check.Status != readinessStatusDegraded {
			t.Fatalf("status = %q, want degraded", check.Status)
		}
		details, _ := check.Details["outbound_proxy"].(map[string]any)
		if details["integration_proxy_mode"] != "invalid" || details["http_engine_default_mode"] != "invalid" {
			t.Fatalf("unexpected outbound_proxy details: %+v", details)
		}
		if strings.Contains(check.Message, "top-secret") || strings.Contains(check.Message, "other-secret") {
			t.Fatalf("readiness message leaked secret: %q", check.Message)
		}
	})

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
