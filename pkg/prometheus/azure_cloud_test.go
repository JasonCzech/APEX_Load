package prometheus

import (
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/jasonczech/apexload/pkg/netpolicy"
)

func TestAzureCloudConfigFromEnv(t *testing.T) {
	cases := []struct {
		name       string
		env        string
		want       cloud.Configuration
		wantHost   string
		wantSuffix string
		wantScope  string
		wantErr    bool
	}{
		{"empty defaults public", "", cloud.AzurePublic, "https://login.microsoftonline.com", ".prometheus.monitor.azure.com", "https://prometheus.monitor.azure.com/.default", false},
		{"public trailing slash and 443", "https://login.microsoftonline.com:443/", cloud.AzurePublic, "https://login.microsoftonline.com", ".prometheus.monitor.azure.com", "https://prometheus.monitor.azure.com/.default", false},
		{"government trailing dot", "https://login.microsoftonline.us./", cloud.AzureGovernment, "https://login.microsoftonline.us", ".prometheus.monitor.azure.us", "https://prometheus.monitor.azure.us/.default", false},
		{"china legacy", "https://login.chinacloudapi.cn", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://login.chinacloudapi.cn"}, "https://login.chinacloudapi.cn", ".prometheus.monitor.azure.cn", "https://prometheus.monitor.azure.cn/.default", false},
		{"china documented", "https://login.partner.microsoftonline.cn/", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://login.partner.microsoftonline.cn"}, "https://login.partner.microsoftonline.cn", ".prometheus.monitor.azure.cn", "https://prometheus.monitor.azure.cn/.default", false},
		{"public alias windows.net", "https://login.windows.net", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://login.windows.net"}, "https://login.windows.net", ".prometheus.monitor.azure.com", "https://prometheus.monitor.azure.com/.default", false},
		{"public alias microsoft.com", "https://login.microsoft.com", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://login.microsoft.com"}, "https://login.microsoft.com", ".prometheus.monitor.azure.com", "https://prometheus.monitor.azure.com/.default", false},
		{"government alias", "https://login.usgovcloudapi.net", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://login.usgovcloudapi.net"}, "https://login.usgovcloudapi.net", ".prometheus.monitor.azure.us", "https://prometheus.monitor.azure.us/.default", false},
		{"lookalike of an alias has empty scope", "https://login.partner.microsoftonline.cn.evil.example", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://login.partner.microsoftonline.cn.evil.example"}, "https://login.partner.microsoftonline.cn.evil.example", "", "", false},
		{"custom sovereign has empty scope", "https://login.sovcloud.example/", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://login.sovcloud.example"}, "https://login.sovcloud.example", "", "", false},
		{"ipv6 bracketed custom authority", "https://[::1]/", cloud.Configuration{ActiveDirectoryAuthorityHost: "https://[::1]"}, "https://[::1]", "", "", false},
		{"dot-only host rejected", "https://.", cloud.Configuration{}, "", "", "", true},
		{"double-dot host rejected", "https://..", cloud.Configuration{}, "", "", "", true},
		{"double trailing dot rejected", "https://login.microsoftonline.com..", cloud.Configuration{}, "", "", "", true},
		{"opaque url rejected", "https:opaque", cloud.Configuration{}, "", "", "", true},
		{"http rejected", "http://login.microsoftonline.com", cloud.Configuration{}, "", "", "", true},
		{"userinfo rejected", "https://user:secret@login.example", cloud.Configuration{}, "", "", "", true},
		{"query rejected", "https://login.example?a=1", cloud.Configuration{}, "", "", "", true},
		{"force query rejected", "https://login.example?", cloud.Configuration{}, "", "", "", true},
		{"path rejected", "https://login.example/tenant", cloud.Configuration{}, "", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AZURE_AUTHORITY_HOST", tc.env)
			got, host, suffix, scope, err := azureCloudConfigFromEnv()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.env)
				}
				if strings.Contains(err.Error(), "secret") || (tc.env != "" && strings.Contains(err.Error(), tc.env)) {
					t.Fatalf("error leaked raw value: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if strings.TrimSuffix(got.ActiveDirectoryAuthorityHost, "/") != strings.TrimSuffix(tc.want.ActiveDirectoryAuthorityHost, "/") || host != tc.wantHost || suffix != tc.wantSuffix || scope != tc.wantScope {
				t.Fatalf("got (%+v, %q, %q, %q), want (%+v, %q, %q, %q)", got, host, suffix, scope, tc.want, tc.wantHost, tc.wantSuffix, tc.wantScope)
			}
		})
	}
}

func TestNewClientAzureCloudAndProxyValidation(t *testing.T) {
	baseCfg := Config{
		BackendProfile:      BackendAzureManaged,
		AuthType:            AuthAzure,
		AzureCredentialMode: "workload_identity",
		ClientID:            "00000000-0000-0000-0000-000000000001",
		AzureTenantID:       "00000000-0000-0000-0000-000000000002",
	}

	t.Run("government endpoint accepted with gov scope", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "off")
		t.Setenv("AZURE_AUTHORITY_HOST", "https://login.microsoftonline.us")
		cfg := baseCfg
		cfg.AzureCredentialMode = "service_principal"
		cfg.Endpoint = "https://ws.usgovvirginia.prometheus.monitor.azure.us"
		c, err := NewClient(cfg, Credentials{ClientSecret: "test-secret-value"})
		if err != nil {
			t.Fatalf("NewClient gov: %v", err)
		}
		if c.azureScope != "https://prometheus.monitor.azure.us/.default" {
			t.Fatalf("azureScope = %q", c.azureScope)
		}
	})

	t.Run("china endpoint accepted with the documented authority", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "off")
		t.Setenv("AZURE_AUTHORITY_HOST", "https://login.partner.microsoftonline.cn/")
		cfg := baseCfg
		cfg.AzureCredentialMode = "service_principal"
		cfg.Endpoint = "https://ws.chinanorth3.prometheus.monitor.azure.cn"
		c, err := NewClient(cfg, Credentials{ClientSecret: "test-secret-value"})
		if err != nil {
			t.Fatalf("NewClient china: %v", err)
		}
		if c.azureScope != "https://prometheus.monitor.azure.cn/.default" {
			t.Fatalf("azureScope = %q", c.azureScope)
		}
	})

	t.Run("invalid authority host rejected by NewClient", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "off")
		t.Setenv("AZURE_AUTHORITY_HOST", "http://bad.example")
		cfg := baseCfg
		cfg.Endpoint = "https://ws.eastus.prometheus.monitor.azure.com"
		if _, err := NewClient(cfg, Credentials{}); err == nil {
			t.Fatal("expected NewClient to reject invalid AZURE_AUTHORITY_HOST")
		}
	})

	t.Run("custom unsupported authority rejected for Azure Managed Prometheus", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "off")
		t.Setenv("AZURE_AUTHORITY_HOST", "https://login.custom-cloud.example")
		cfg := baseCfg
		cfg.Endpoint = "https://ws.eastus.prometheus.monitor.azure.com"
		if _, err := NewClient(cfg, Credentials{}); err == nil {
			t.Fatal("expected NewClient to reject unsupported custom authority host")
		}
	})

	t.Run("invalid integration proxy rejected eagerly", func(t *testing.T) {
		t.Setenv(netpolicy.IntegrationProxyEnv, "http://user:pw@proxy:3128")
		t.Setenv("AZURE_AUTHORITY_HOST", "")
		cfg := baseCfg
		cfg.Endpoint = "https://ws.eastus.prometheus.monitor.azure.com"
		_, err := NewClient(cfg, Credentials{})
		if err == nil || strings.Contains(err.Error(), "pw") {
			t.Fatalf("expected sanitized invalid proxy error, got %v", err)
		}
	})
}

func TestSharedTokenStateSeparatesAuthorityHost(t *testing.T) {
	cfg := Config{
		Endpoint:            "https://prom.monitor.azure.com",
		BackendProfile:      BackendAzureManaged,
		AuthType:            AuthAzure,
		AzureCredentialMode: "workload_identity",
		ClientID:            "00000000-0000-0000-0000-000000000001",
		AzureTenantID:       "00000000-0000-0000-0000-000000000002",
	}
	cred := Credentials{}

	t.Setenv("AZURE_AUTHORITY_HOST", "https://login.microsoftonline.com")
	pub := sharedTokenState(cfg, cred)

	t.Setenv("AZURE_AUTHORITY_HOST", "https://login.microsoftonline.us")
	gov := sharedTokenState(cfg, cred)

	t.Setenv("AZURE_AUTHORITY_HOST", "http://invalid.example")
	inv1 := sharedTokenState(cfg, cred)
	inv2 := sharedTokenState(cfg, cred)

	if pub == gov {
		t.Fatal("expected distinct tokenState entries for public vs government authority host")
	}
	if inv1 == inv2 || inv1 == pub {
		t.Fatal("expected isolated tokenState entries when AZURE_AUTHORITY_HOST is invalid")
	}
}
