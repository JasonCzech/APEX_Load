package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	defaultConfluenceTimeoutSeconds  = 30
	minConfluenceTimeoutSeconds      = 5
	maxConfluenceTimeoutSeconds      = 120
	defaultConfluenceMaxAttachmentMB = 15
	maxConfluenceMaxAttachmentMB     = 50
	confluenceMaxAllowedHosts        = 64
	confluenceMaxPrivateCIDRs        = 32

	confluenceAllowedHostsEnv  = "APEXLOAD_CONFLUENCE_ALLOWED_HOSTS"
	confluenceApprovedCIDRsEnv = "APEXLOAD_CONFLUENCE_APPROVED_CIDRS"
	confluenceCACertFileEnv    = "APEXLOAD_CONFLUENCE_CA_CERT_FILE"
	confluencePublicURLEnv     = "APEXLOAD_CONFLUENCE_PUBLIC_URL"
)

var (
	confluenceAzureWireserverAddr = netip.MustParseAddr("168.63.129.16")
	confluenceAWSIPv6IMDSAddr     = netip.MustParseAddr("fd00:ec2::254")
	confluenceCGNATPrefix         = netip.MustParsePrefix("100.64.0.0/10")
)

// ConfluenceSystemSettings holds deployment-wide System Administrator policy
// for Confluence publishing across self-managed Data Center (e.g. 8.5.26 on
// Azure) and Confluence Cloud destinations.
type ConfluenceSystemSettings struct {
	Enabled              bool     `json:"enabled"`
	AllowDataCenter      bool     `json:"allow_data_center"`
	AllowCloud           bool     `json:"allow_cloud"`
	AllowedHosts         []string `json:"allowed_hosts,omitempty"`
	ApprovedPrivateCIDRs []string `json:"approved_private_cidrs,omitempty"`
	CACertFile           string   `json:"ca_cert_file,omitempty"`
	CACertPEM            string   `json:"ca_cert_pem,omitempty"`
	PublicBaseURL        string   `json:"public_base_url,omitempty"`
	TimeoutSeconds       int      `json:"timeout_seconds"`
	MaxAttachmentMB      int      `json:"max_attachment_mb"`
	AllowHTMLAttachments bool     `json:"allow_html_attachments"`
}

func defaultConfluenceSystemSettings() ConfluenceSystemSettings {
	return ConfluenceSystemSettings{
		Enabled:              true,
		AllowDataCenter:      true,
		AllowCloud:           true,
		TimeoutSeconds:       defaultConfluenceTimeoutSeconds,
		MaxAttachmentMB:      defaultConfluenceMaxAttachmentMB,
		AllowHTMLAttachments: true,
	}
}

func cloneConfluenceSystemSettings(in ConfluenceSystemSettings) ConfluenceSystemSettings {
	out := in
	if in.AllowedHosts != nil {
		out.AllowedHosts = append([]string(nil), in.AllowedHosts...)
	}
	if in.ApprovedPrivateCIDRs != nil {
		out.ApprovedPrivateCIDRs = append([]string(nil), in.ApprovedPrivateCIDRs...)
	}
	return out
}

func normalizeConfluenceHostList(hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, raw := range hosts {
		host := strings.ToLower(strings.TrimSpace(raw))
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	slices.Sort(out)
	return out
}

func normalizeConfluenceCIDRList(cidrs []string) []string {
	if len(cidrs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(cidrs))
	out := make([]string, 0, len(cidrs))
	for _, raw := range cidrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(trimmed); err == nil {
			if norm, ok := storage.NormalizeConfluencePrivatePrefix(prefix); ok {
				trimmed = norm.String()
			} else {
				trimmed = prefix.Masked().String()
			}
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out
}

func normalizeConfluenceSystemSettings(in ConfluenceSystemSettings, sectionPresent bool) ConfluenceSystemSettings {
	out := cloneConfluenceSystemSettings(in)
	defaults := defaultConfluenceSystemSettings()
	if !sectionPresent && !out.Enabled && !out.AllowDataCenter && !out.AllowCloud && out.TimeoutSeconds == 0 && out.MaxAttachmentMB == 0 && !out.AllowHTMLAttachments && len(out.AllowedHosts) == 0 && len(out.ApprovedPrivateCIDRs) == 0 && out.CACertFile == "" && out.CACertPEM == "" && out.PublicBaseURL == "" {
		return defaults
	}
	out.AllowedHosts = normalizeConfluenceHostList(out.AllowedHosts)
	out.ApprovedPrivateCIDRs = normalizeConfluenceCIDRList(out.ApprovedPrivateCIDRs)
	out.CACertFile = strings.TrimSpace(out.CACertFile)
	out.CACertPEM = strings.TrimSpace(out.CACertPEM)
	out.PublicBaseURL = strings.TrimRight(strings.TrimSpace(out.PublicBaseURL), "/")
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = defaults.TimeoutSeconds
	}
	if out.MaxAttachmentMB == 0 {
		out.MaxAttachmentMB = defaults.MaxAttachmentMB
	}
	return out
}

func validateConfluenceSystemSettings(settings ConfluenceSystemSettings) error {
	settings = normalizeConfluenceSystemSettings(settings, true)
	if settings.TimeoutSeconds < minConfluenceTimeoutSeconds || settings.TimeoutSeconds > maxConfluenceTimeoutSeconds {
		return fmt.Errorf("confluence.timeout_seconds must be between %d and %d", minConfluenceTimeoutSeconds, maxConfluenceTimeoutSeconds)
	}
	if settings.MaxAttachmentMB < 1 || settings.MaxAttachmentMB > maxConfluenceMaxAttachmentMB {
		return fmt.Errorf("confluence.max_attachment_mb must be between 1 and %d", maxConfluenceMaxAttachmentMB)
	}
	if len(settings.AllowedHosts) > confluenceMaxAllowedHosts {
		return fmt.Errorf("confluence.allowed_hosts cannot exceed %d hosts", confluenceMaxAllowedHosts)
	}
	for _, rawEntry := range settings.AllowedHosts {
		if strings.ContainsAny(rawEntry, "[]") {
			return fmt.Errorf("confluence.allowed_hosts entry %q must be a plain hostname (or host:port) without scheme, wildcard, or path", rawEntry)
		}
		host := rawEntry
		if h, p, splitErr := net.SplitHostPort(rawEntry); splitErr == nil {
			parsedPort, perr := strconv.ParseUint(p, 10, 16)
			if perr != nil || parsedPort == 0 || h == "" || strings.HasPrefix(p, "0") {
				return fmt.Errorf("confluence.allowed_hosts entry %q has an invalid host or port", rawEntry)
			}
			host = h
		}
		if strings.ContainsAny(host, "*/:@ \t\r\n\x00\\?[]") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
			return fmt.Errorf("confluence.allowed_hosts entry %q must be a plain hostname (or host:port) without scheme, wildcard, or path", rawEntry)
		}
		if net.ParseIP(host) != nil {
			return fmt.Errorf("confluence.allowed_hosts entry %q must be a hostname; use approved_private_cidrs for IP ranges", rawEntry)
		}
	}
	if len(settings.ApprovedPrivateCIDRs) > confluenceMaxPrivateCIDRs {
		return fmt.Errorf("confluence.approved_private_cidrs cannot exceed %d entries", confluenceMaxPrivateCIDRs)
	}
	for _, raw := range settings.ApprovedPrivateCIDRs {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return fmt.Errorf("confluence.approved_private_cidrs entry %q is not a valid CIDR prefix", raw)
		}
		if _, ok := storage.NormalizeConfluencePrivatePrefix(prefix); !ok {
			return fmt.Errorf("confluence.approved_private_cidrs entry %q uses a disallowed address range", raw)
		}
	}
	if settings.CACertFile != "" {
		if err := validateConfluenceCACertFilePath(settings.CACertFile); err != nil {
			return fmt.Errorf("confluence.ca_cert_file: %w", err)
		}
	}
	if settings.CACertPEM != "" {
		if _, err := parseConfluenceCertPool(settings.CACertPEM, nil); err != nil {
			return fmt.Errorf("confluence.ca_cert_pem: %w", err)
		}
	}
	if settings.PublicBaseURL != "" {
		parsed, err := url.Parse(settings.PublicBaseURL)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
			return fmt.Errorf("confluence.public_base_url must be a valid http(s) base URL without credentials, query, or fragment")
		}
		if productionMode() && !strings.EqualFold(parsed.Scheme, "https") {
			return fmt.Errorf("confluence.public_base_url must use https in production")
		}
	}
	return nil
}

func validateConfluenceCACertFilePath(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 1024 || strings.ContainsAny(trimmed, "\r\n\x00") {
		return errors.New("system Confluence CA certificate path is invalid")
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return errors.New("system Confluence CA certificate path cannot contain parent directory references")
		}
	}
	return nil
}

func readBoundedConfluenceCAFile(caPath string) (string, error) {
	if err := validateConfluenceCACertFilePath(caPath); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(caPath)
	statInfo, err := os.Stat(trimmed)
	if err != nil {
		return "", errors.New("system Confluence CA certificate file could not be read")
	}
	if !statInfo.Mode().IsRegular() {
		return "", errors.New("system Confluence CA certificate file must be a regular file")
	}
	const maxCAPEMBytes = 64 * 1024
	if statInfo.Size() > maxCAPEMBytes {
		return "", errors.New("system Confluence CA certificate file exceeds 64 KiB")
	}
	f, err := os.Open(trimmed)
	if err != nil {
		return "", errors.New("system Confluence CA certificate file could not be read")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(statInfo, info) {
		return "", errors.New("system Confluence CA certificate file must be a regular file")
	}
	if info.Size() > maxCAPEMBytes {
		return "", errors.New("system Confluence CA certificate file exceeds 64 KiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCAPEMBytes+1))
	if err != nil {
		return "", errors.New("system Confluence CA certificate file could not be read")
	}
	if len(data) > maxCAPEMBytes {
		return "", errors.New("system Confluence CA certificate file exceeds 64 KiB")
	}
	return string(data), nil
}

func parseConfluenceCertPool(pemText string, base *x509.CertPool) (*x509.CertPool, error) {
	if len(strings.TrimSpace(pemText)) > 64*1024 {
		return nil, errors.New("certificate bundle exceeds 64 KiB")
	}
	pool := base
	if pool == nil {
		var err error
		pool, err = x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
	}
	rest := []byte(strings.TrimSpace(pemText))
	count := 0
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("must contain valid PEM-encoded CERTIFICATE blocks")
		}
		if block.Type != "CERTIFICATE" {
			return nil, errors.New("must contain only PEM-encoded CERTIFICATE blocks")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("contains an invalid X.509 certificate")
		}
		pool.AddCert(cert)
		count++
	}
	if count == 0 {
		return nil, errors.New("contains no certificates")
	}
	return pool, nil
}

func splitEnvCSV(envName string) []string {
	raw := strings.TrimSpace(os.Getenv(envName))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (s *Server) effectiveConfluenceSettings() ConfluenceSystemSettings {
	var cfg ConfluenceSystemSettings
	if s != nil && s.runner != nil {
		cfg = normalizeConfluenceSystemSettings(s.runner.GetSystemSettingsDurable().Confluence, true)
	} else {
		cfg = defaultConfluenceSystemSettings()
	}
	if envHosts := splitEnvCSV(confluenceAllowedHostsEnv); len(envHosts) > 0 {
		cfg.AllowedHosts = normalizeConfluenceHostList(append(cfg.AllowedHosts, envHosts...))
	}
	if envCIDRs := splitEnvCSV(confluenceApprovedCIDRsEnv); len(envCIDRs) > 0 {
		cfg.ApprovedPrivateCIDRs = normalizeConfluenceCIDRList(append(cfg.ApprovedPrivateCIDRs, envCIDRs...))
	}
	if envCAFile := strings.TrimSpace(os.Getenv(confluenceCACertFileEnv)); envCAFile != "" && cfg.CACertFile == "" {
		cfg.CACertFile = envCAFile
	}
	if cfg.PublicBaseURL == "" {
		if envPublic := strings.TrimRight(strings.TrimSpace(os.Getenv(confluencePublicURLEnv)), "/"); envPublic != "" {
			cfg.PublicBaseURL = envPublic
		}
	}
	return cfg
}

func redactConfluenceSettingsInResponse(response map[string]any) {
	section, ok := response["confluence"].(map[string]any)
	if !ok {
		return
	}
	section["ca_cert_pem"] = ""
	section["ca_cert_file"] = ""
	delete(section, "approved_private_cidrs")
	delete(section, "allowed_hosts")
}

func (s *Server) confluenceAllowedHostSet(cfg ConfluenceSystemSettings) map[string]struct{} {
	out := make(map[string]struct{}, len(cfg.AllowedHosts))
	for _, h := range cfg.AllowedHosts {
		out[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}
	return out
}

func (s *Server) confluenceAllowedHostnameSet(cfg ConfluenceSystemSettings) map[string]struct{} {
	out := make(map[string]struct{}, len(cfg.AllowedHosts))
	for _, entry := range cfg.AllowedHosts {
		trimmed := strings.ToLower(strings.TrimSpace(entry))
		if trimmed == "" {
			continue
		}
		if h, _, err := net.SplitHostPort(trimmed); err == nil {
			out[h] = struct{}{}
		} else {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

func (s *Server) confluenceIsHostExplicitlyAllowed(cfg ConfluenceSystemSettings, rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	allowed := s.confluenceAllowedHostSet(cfg)
	if port != "" && port != "443" {
		_, ok := allowed[net.JoinHostPort(host, port)]
		return ok
	}
	if _, ok := allowed[host]; ok {
		return true
	}
	_, ok := allowed[net.JoinHostPort(host, "443")]
	return ok
}

func isConfluencePrivateOrCGNATAddr(addr netip.Addr) bool {
	return addr.IsPrivate() || (addr.Is4() && confluenceCGNATPrefix.Contains(addr))
}

func confluenceAllowedAddr(addr netip.Addr, deploymentType string, hostExplicitlyAllowed bool, approvedPrefixes []netip.Prefix, allowLoopbackForTest bool) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr == confluenceAzureWireserverAddr || addr == confluenceAWSIPv6IMDSAddr {
		return false
	}
	if addr.IsLoopback() {
		return allowLoopbackForTest
	}
	if netpolicy.IsPublicAddr(addr) {
		return true
	}
	if deploymentType != storage.ConfluenceDeploymentDataCenter || !isConfluencePrivateOrCGNATAddr(addr) {
		return false
	}
	for _, prefix := range approvedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return hostExplicitlyAllowed && len(approvedPrefixes) == 0
}

func confluenceSafeRelativeOrPrefixedPath(u *url.URL, requiredPrefix string) bool {
	if u == nil || u.User != nil {
		return false
	}
	rawPath := u.Path
	escapedLower := strings.ToLower(u.EscapedPath())
	if strings.ContainsAny(rawPath, ";\\") || strings.Contains(escapedLower, "%2e") || strings.Contains(escapedLower, "%2f") || strings.Contains(escapedLower, "%5c") {
		return false
	}
	for _, seg := range strings.Split(rawPath, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	if requiredPrefix != "" {
		cleanPath := path.Clean(rawPath)
		if cleanPath != requiredPrefix && !strings.HasPrefix(cleanPath, requiredPrefix+"/") {
			return false
		}
	}
	return true
}

func confluenceRedirectPolicy(baseURL *url.URL, deployment string) func(*http.Request, []*http.Request) error {
	basePath := strings.TrimRight(baseURL.Path, "/")
	requiredPrefix := basePath
	if deployment == storage.ConfluenceDeploymentCloud && requiredPrefix == "" {
		requiredPrefix = "/wiki"
	}
	return func(req *http.Request, via []*http.Request) error {
		if err := sameOriginRedirectPolicy(req, via); err != nil {
			return err
		}
		if !confluenceSafeRelativeOrPrefixedPath(req.URL, requiredPrefix) {
			return errors.New("outbound redirect leaves configured Confluence context path")
		}
		return nil
	}
}

func (s *Server) confluenceHTTPClient(c *storage.ConfluenceConnection) (*http.Client, error) {
	if c == nil {
		return nil, errors.New("Confluence connection is required")
	}
	deployment := c.DeploymentType
	if _, valid := netpolicy.IntegrationProxyMode(); !valid {
		return nil, fmt.Errorf("invalid %s value: must be \"off\" or \"env\"", netpolicy.IntegrationProxyEnv)
	}
	if deployment == "" {
		deployment = storage.ConfluenceDeploymentCloud
	}
	cfg := s.effectiveConfluenceSettings()
	if !cfg.Enabled {
		return nil, errors.New("Confluence integration is disabled by system administrator")
	}
	if deployment == storage.ConfluenceDeploymentDataCenter && !cfg.AllowDataCenter {
		return nil, errors.New("self-managed Confluence Data Center connections are disabled by system administrator")
	}
	if deployment == storage.ConfluenceDeploymentCloud && !cfg.AllowCloud {
		return nil, errors.New("Confluence Cloud connections are disabled by system administrator")
	}

	u, err := url.Parse(strings.TrimSpace(c.SiteURL))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("invalid Confluence site URL")
	}
	host := strings.ToLower(u.Hostname())
	allowedHostnames := s.confluenceAllowedHostnameSet(cfg)
	hostAllowlisted := s.confluenceIsHostExplicitlyAllowed(cfg, c.SiteURL)
	allowLoopbackForTest := s != nil && s.confluenceTestAllowLoopbackTLS
	isLoopbackHost := host == "localhost"
	if ip, err := netip.ParseAddr(host); err == nil && ip.Unmap().IsLoopback() {
		isLoopbackHost = true
	}
	allowLoopbackHostForTest := allowLoopbackForTest && isLoopbackHost

	var globalPrefixes, connPrefixes []netip.Prefix
	for _, raw := range cfg.ApprovedPrivateCIDRs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		prefix, perr := netip.ParsePrefix(trimmed)
		if perr != nil {
			return nil, errors.New("invalid Confluence approved private CIDR policy")
		}
		norm, ok := storage.NormalizeConfluencePrivatePrefix(prefix)
		if !ok {
			return nil, errors.New("invalid Confluence approved private CIDR policy")
		}
		globalPrefixes = append(globalPrefixes, norm)
	}
	if deployment == storage.ConfluenceDeploymentDataCenter {
		for _, raw := range c.ApprovedCIDRs {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			prefix, perr := netip.ParsePrefix(trimmed)
			if perr != nil {
				return nil, errors.New("invalid Confluence approved private CIDR policy")
			}
			norm, ok := storage.NormalizeConfluencePrivatePrefix(prefix)
			if !ok {
				return nil, errors.New("invalid Confluence approved private CIDR policy")
			}
			connPrefixes = append(connPrefixes, norm)
		}
	}

	if deployment == storage.ConfluenceDeploymentCloud {
		if !allowLoopbackHostForTest && !hostAllowlisted && !strings.HasSuffix(host, ".atlassian.net") && !strings.HasSuffix(host, ".atlassian.com") {
			return nil, errors.New("Confluence Cloud site URL must use an .atlassian.net/.atlassian.com domain or an allowlisted host")
		}
		if err := validateOutboundURLAllowingHosts(c.SiteURL+"/wiki/api/v2/pages", allowedHostnames); err != nil && !allowLoopbackHostForTest {
			return nil, errors.New("Confluence site URL is not permitted")
		}
	} else if !allowLoopbackHostForTest && len(cfg.AllowedHosts) > 0 && !hostAllowlisted {
		return nil, errors.New("Confluence Data Center host is not in the system administrator allowlist")
	}

	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if strings.TrimSpace(cfg.CACertFile) != "" {
		data, err := readBoundedConfluenceCAFile(cfg.CACertFile)
		if err != nil {
			return nil, err
		}
		if _, err := parseConfluenceCertPool(data, pool); err != nil {
			return nil, fmt.Errorf("system Confluence CA cert file: %w", err)
		}
	}
	if strings.TrimSpace(cfg.CACertPEM) != "" {
		if _, err := parseConfluenceCertPool(cfg.CACertPEM, pool); err != nil {
			return nil, fmt.Errorf("system Confluence CA cert PEM: %w", err)
		}
	}
	if deployment == storage.ConfluenceDeploymentDataCenter && strings.TrimSpace(c.CAPEM) != "" {
		if _, err := parseConfluenceCertPool(c.CAPEM, pool); err != nil {
			return nil, fmt.Errorf("connection Confluence CA cert PEM: %w", err)
		}
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}

	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultConfluenceTimeoutSeconds * time.Second
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	allowConfluenceIP := func(ip netip.Addr) bool {
		if len(connPrefixes) > 0 {
			if !confluenceAllowedAddr(ip, deployment, hostAllowlisted, connPrefixes, allowLoopbackForTest) {
				return false
			}
			unmapped := ip.Unmap()
			if !unmapped.IsLoopback() && !slices.ContainsFunc(connPrefixes, func(p netip.Prefix) bool { return p.Contains(unmapped) }) {
				return false
			}
			return true
		}
		return confluenceAllowedAddr(ip, deployment, hostAllowlisted, globalPrefixes, allowLoopbackForTest)
	}
	transport := &http.Transport{
		Proxy:                 nil,
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialHost, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid Confluence address %q", addr)
			}
			if !strings.EqualFold(dialHost, host) && !allowLoopbackForTest {
				return nil, errors.New("Confluence destination host mismatch")
			}
			resolved, err := net.DefaultResolver.LookupNetIP(ctx, "ip", dialHost)
			if err != nil || len(resolved) == 0 {
				return nil, errors.New("Confluence destination host could not be resolved")
			}
			for _, ip := range resolved {
				if !allowConfluenceIP(ip) {
					return nil, errors.New("Confluence destination is outside approved network policy")
				}
			}
			var lastErr error
			for _, ip := range resolved {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, errors.New("Confluence destination is unreachable")
		},
	}
	rt := netpolicy.WrapIntegrationTransport(transport, netpolicy.IntegrationProxyPolicy{
		CheckTargetHost: func(dialHost string) error {
			if !strings.EqualFold(dialHost, host) && !allowLoopbackForTest {
				return errors.New("Confluence destination host mismatch")
			}
			return nil
		},
		AllowTargetAddr: func(_ string, ip netip.Addr) bool {
			return allowConfluenceIP(ip)
		},
	})
	return &http.Client{
		Timeout:       timeout,
		Transport:     rt,
		CheckRedirect: confluenceRedirectPolicy(u, deployment),
	}, nil
}
