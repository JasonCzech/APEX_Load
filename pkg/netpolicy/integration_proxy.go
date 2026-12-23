package netpolicy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/idna"
)

// IntegrationProxyEnv opts controller SSRF-guarded integration HTTP clients
// into honoring HTTP_PROXY / HTTPS_PROXY / NO_PROXY from the environment.
// Default ("off" or unset) preserves direct IP-pinned dialing.
const IntegrationProxyEnv = "APEXLOAD_INTEGRATION_PROXY"

// Values of IntegrationProxyEnv. "env" forwards a target whose name cannot be
// resolved locally, because the proxy may be the only resolver that knows it;
// "env-strict" refuses it, because its address could not be checked.
const (
	IntegrationProxyModeOff       = "off"
	IntegrationProxyModeEnv       = "env"
	IntegrationProxyModeEnvStrict = "env-strict"
)

// ValidateIntegrationProxyMode reports an invalid IntegrationProxyEnv value
// without echoing it, since a proxy URL with credentials may be there by mistake.
func ValidateIntegrationProxyMode() error {
	if _, valid := IntegrationProxyMode(); !valid {
		return fmt.Errorf("invalid %s value: must be %q, %q, or %q", IntegrationProxyEnv,
			IntegrationProxyModeOff, IntegrationProxyModeEnv, IntegrationProxyModeEnvStrict)
	}
	return nil
}

// IntegrationProxyMode returns the normalized mode ("off", "env" or
// "env-strict") and whether the configured environment value is valid.
func IntegrationProxyMode() (mode string, valid bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(IntegrationProxyEnv)))
	switch raw {
	case "", IntegrationProxyModeOff:
		return IntegrationProxyModeOff, true
	case IntegrationProxyModeEnv, IntegrationProxyModeEnvStrict:
		return raw, true
	default:
		return "invalid", false
	}
}

// IntegrationProxyPolicy defines the pre-CONNECT target check performed before
// routing an outbound integration request through an environment HTTP(S) proxy.
//
// Trade-off: the proxy itself resolves DNS and initiates the TCP connection to
// the target, so the local address check is advisory rather than TOCTOU-proof;
// the proxy's own egress allowlist is the authoritative enforcement point. With
// APEXLOAD_INTEGRATION_PROXY=env, hostnames that fail local DNS lookup
// (split-horizon corporate DNS) proceed to the proxy with a logged warning;
// env-strict refuses them.
type IntegrationProxyPolicy struct {
	// Integration names the client in logs, for example "confluence".
	Integration string
	// CheckTargetHost optionally validates the literal target hostname before
	// DNS lookup (for example, Confluence's configured-host match).
	CheckTargetHost func(host string) error
	// AllowTargetAddr reports whether an unmapped target IP address is allowed
	// by the caller's outbound policy.
	AllowTargetAddr func(host string, addr netip.Addr) bool
}

type lookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

type proxyCapKey struct{}

type proxyCapability struct {
	targetHost    string
	proxyURL      *url.URL
	proxyDialAddr string
	proxySelected atomic.Bool
}

type errorRoundTripper struct {
	err error
}

func (rt errorRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.Body != nil {
		_ = req.Body.Close()
	}
	return nil, rt.err
}

type integrationProxyRoundTripper struct {
	base      *http.Transport
	proxyFunc func(*url.URL) (*url.URL, error)
	policy    IntegrationProxyPolicy
	strict    bool
	targets   *integrationTargetResolver
	skipLog   *unresolvedTargetLogger
}

// WrapIntegrationTransport wraps base so outbound integration requests honor
// HTTP_PROXY / HTTPS_PROXY / NO_PROXY when APEXLOAD_INTEGRATION_PROXY is env or
// env-strict.
//
// When unset or "off", base.Proxy is forced to nil and base is returned
// directly. Any other value fails closed on every request.
//
// Note: for https:// proxies, Go's http.Transport reuses base.TLSClientConfig
// for the proxy TLS handshake itself (so custom RootCAs, InsecureSkipVerify,
// or mTLS client certs configured for the target also apply to the proxy hop).
func WrapIntegrationTransport(base *http.Transport, policy IntegrationProxyPolicy) http.RoundTripper {
	if err := ValidateIntegrationProxyMode(); err != nil {
		return errorRoundTripper{err: err}
	}
	mode, _ := IntegrationProxyMode()
	if mode == IntegrationProxyModeOff {
		base.Proxy = nil
		return base
	}
	rt := newIntegrationProxyRoundTripper(base, EnvironmentProxy(), policy, net.DefaultResolver.LookupNetIP)
	rt.strict = mode == IntegrationProxyModeEnvStrict
	rt.targets = defaultIntegrationTargets
	rt.skipLog = defaultUnresolvedTargetLogger
	return rt
}

// wrapIntegrationTransportWithEnv is the "env" mode transport with its own
// resolver, for tests.
func wrapIntegrationTransportWithEnv(
	base *http.Transport,
	proxyFunc func(*url.URL) (*url.URL, error),
	policy IntegrationProxyPolicy,
	lookup lookupNetIPFunc,
) http.RoundTripper {
	return newIntegrationProxyRoundTripper(base, proxyFunc, policy, lookup)
}

func newIntegrationProxyRoundTripper(
	base *http.Transport,
	proxyFunc func(*url.URL) (*url.URL, error),
	policy IntegrationProxyPolicy,
	lookup lookupNetIPFunc,
) *integrationProxyRoundTripper {
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	origDial := base.DialContext
	if origDial == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		origDial = dialer.DialContext
	}
	proxyDialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

	base.Proxy = func(r *http.Request) (*url.URL, error) {
		if r == nil || r.URL == nil {
			return nil, nil
		}
		capVal, _ := r.Context().Value(proxyCapKey{}).(*proxyCapability)
		if capVal == nil {
			return nil, nil
		}
		if !strings.EqualFold(r.URL.Host, capVal.targetHost) {
			capVal.proxySelected.Store(false)
			return nil, nil
		}
		capVal.proxySelected.Store(true)
		return capVal.proxyURL, nil
	}

	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		capVal, _ := ctx.Value(proxyCapKey{}).(*proxyCapability)
		if capVal != nil && capVal.proxySelected.Load() && strings.EqualFold(normalizeDialAddr(addr), capVal.proxyDialAddr) {
			return dialValidatedProxy(ctx, network, addr, lookup, proxyDialer.DialContext)
		}
		return origDial(ctx, network, addr)
	}

	return &integrationProxyRoundTripper{
		base:      base,
		proxyFunc: proxyFunc,
		policy:    policy,
		targets:   newIntegrationTargetResolver(lookup),
		skipLog:   newUnresolvedTargetLogger(),
	}
}

func (rt *integrationProxyRoundTripper) CloseIdleConnections() {
	if rt != nil && rt.base != nil {
		rt.base.CloseIdleConnections()
	}
}

func (rt *integrationProxyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return rt.base.RoundTrip(req)
	}
	closeBody := req.Body != nil
	defer func() {
		if closeBody {
			_ = req.Body.Close()
		}
	}()
	proxyURL, err := rt.proxyFunc(req.URL)
	if err != nil {
		// A raw httpproxy error quotes the proxy URL with its credentials.
		return nil, fmt.Errorf("invalid integration proxy configuration: %w", fixedProxyError(err))
	}
	if proxyURL == nil {
		// Direct (NO_PROXY or unproxied scheme): strip any inherited capability
		// so base.Proxy returns nil and origDial performs strict IP pinning.
		ctx := context.WithValue(req.Context(), proxyCapKey{}, (*proxyCapability)(nil))
		closeBody = false
		return rt.base.RoundTrip(req.WithContext(ctx))
	}

	scheme := strings.ToLower(proxyURL.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported integration proxy scheme %q: only http and https are allowed", proxyURL.Scheme)
	}
	proxyHost := netHTTPIDNAASCII(proxyURL.Hostname())
	if proxyHost == "" {
		return nil, fmt.Errorf("integration proxy URL must include a host")
	}
	proxyPort := proxyURL.Port()
	if proxyPort == "" {
		if scheme == "https" {
			proxyPort = "443"
		} else {
			proxyPort = "80"
		}
	}
	proxyDialAddr := normalizeDialAddr(net.JoinHostPort(proxyHost, proxyPort))

	if err := rt.validateTargetPreConnect(req.Context(), req.URL.Hostname()); err != nil {
		return nil, err
	}

	capVal := &proxyCapability{
		targetHost:    req.URL.Host,
		proxyURL:      proxyURL,
		proxyDialAddr: proxyDialAddr,
	}
	ctx := context.WithValue(req.Context(), proxyCapKey{}, capVal)
	closeBody = false
	return rt.base.RoundTrip(req.WithContext(ctx))
}

func (rt *integrationProxyRoundTripper) validateTargetPreConnect(ctx context.Context, rawHost string) error {
	host := stripIPv6Zone(strings.TrimSpace(rawHost))
	if host == "" {
		return fmt.Errorf("integration target host is empty")
	}
	if rt.policy.CheckTargetHost != nil {
		if err := rt.policy.CheckTargetHost(host); err != nil {
			return err
		}
	}
	if rt.policy.AllowTargetAddr == nil {
		return nil
	}
	asciiHost := netHTTPIDNAASCII(host)
	cleanASCII := strings.TrimRight(asciiHost, ".")
	if cleanASCII == "" {
		return fmt.Errorf("integration target host is empty")
	}
	if addr, err := netip.ParseAddr(cleanASCII); err == nil {
		if !rt.policy.AllowTargetAddr(asciiHost, addr.Unmap()) {
			return fmt.Errorf("outbound connection to %s blocked by network policy", addr.Unmap())
		}
		return nil
	}
	if legacy, ok := parseLegacyIPv4(cleanASCII); ok {
		if !rt.policy.AllowTargetAddr(asciiHost, legacy) {
			return fmt.Errorf("outbound connection to %s blocked by network policy", legacy)
		}
		return nil
	}
	if isLocalhostName(asciiHost) {
		v4 := netip.AddrFrom4([4]byte{127, 0, 0, 1})
		v6 := netip.IPv6Loopback()
		if !rt.policy.AllowTargetAddr(asciiHost, v4) || !rt.policy.AllowTargetAddr(asciiHost, v6) {
			return fmt.Errorf("outbound connection to %q blocked by network policy", asciiHost)
		}
		return nil
	}
	if isMetadataHostname(asciiHost) {
		imds := netip.AddrFrom4([4]byte{169, 254, 169, 254})
		if !rt.policy.AllowTargetAddr(asciiHost, imds) {
			return fmt.Errorf("outbound connection to %q blocked by network policy", asciiHost)
		}
		return nil
	}
	ips, fresh, err := rt.targets.resolve(ctx, dnsLookupHost(asciiHost, cleanASCII))
	if err != nil {
		return err
	}
	if !fresh && rt.strict {
		return &UnresolvedIntegrationTargetError{Host: asciiHost}
	}
	if len(ips) == 0 {
		// Split-horizon corporate DNS or blackholed external DNS: let the proxy
		// resolve the name, and say that nothing checked its address.
		rt.skipLog.skipped(rt.policy.Integration, asciiHost)
		return nil
	}
	for _, ip := range ips {
		unmapped := ip.Unmap()
		if !rt.policy.AllowTargetAddr(host, unmapped) {
			return fmt.Errorf("outbound connection to %s (%s) blocked by network policy", host, unmapped)
		}
	}
	if !fresh {
		// Only an earlier answer passed; the current address is unknown.
		rt.skipLog.skipped(rt.policy.Integration, asciiHost)
	}
	return nil
}

func dialValidatedProxy(
	ctx context.Context,
	network, addr string,
	lookup lookupNetIPFunc,
	dial func(ctx context.Context, network, address string) (net.Conn, error),
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid integration proxy address %q: %w", addr, err)
	}
	host = stripIPv6Zone(host)
	cleanHost := strings.TrimRight(host, ".")
	if cleanHost == "" {
		return nil, fmt.Errorf("integration proxy host is empty")
	}
	var ips []netip.Addr
	if literal, parseErr := netip.ParseAddr(cleanHost); parseErr == nil {
		ips = []netip.Addr{literal}
	} else if legacy, ok := parseLegacyIPv4(cleanHost); ok {
		ips = []netip.Addr{legacy}
	} else {
		ips, err = lookup(ctx, "ip", dnsLookupHost(host, cleanHost))
		if err != nil || len(ips) == 0 {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("integration proxy host %q could not be resolved", host)
		}
	}
	for _, ip := range ips {
		if isBlockedProxyAddr(ip) {
			return nil, fmt.Errorf("integration proxy address %s is blocked", ip.Unmap())
		}
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("integration proxy %q is unreachable", host)
	}
	return nil, lastErr
}

var (
	thisNetworkPrefix    = netip.MustParsePrefix("0.0.0.0/8")
	azureWireServerAddr  = netip.MustParseAddr("168.63.129.16")
	awsIPv6IMDSAddr      = netip.MustParseAddr("fd00:ec2::254")
	limitedBroadcastAddr = netip.MustParseAddr("255.255.255.255")
)

// isBlockedProxyAddr rejects link-local, metadata, unspecified, multicast, and
// limited-broadcast addresses for the configured proxy hop itself, while
// permitting RFC1918 and loopback addresses used by corporate/local proxies.
func isBlockedProxyAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap().WithZone("")
	if addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr == azureWireServerAddr ||
		addr == awsIPv6IMDSAddr ||
		addr == limitedBroadcastAddr {
		return true
	}
	if addr.Is4() && thisNetworkPrefix.Contains(addr) {
		return true
	}
	return false
}

func dnsLookupHost(raw, clean string) string {
	if strings.HasSuffix(raw, ".") && !strings.HasSuffix(raw, "..") {
		return raw
	}
	return clean
}

func netHTTPIDNAASCII(v string) string {
	for i := 0; i < len(v); i++ {
		if v[i] >= 0x80 {
			if ascii, err := idna.Lookup.ToASCII(v); err == nil {
				return ascii
			}
			return v
		}
	}
	return v
}

func isLocalhostName(host string) bool {
	lower := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	return lower == "localhost" || strings.HasSuffix(lower, ".localhost")
}

func isMetadataHostname(host string) bool {
	lower := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	switch lower {
	case "metadata", "metadata.google.internal", "metadata.goog":
		return true
	default:
		return false
	}
}

// parseLegacyIPv4 parses inet_aton-style numeric IPv4 literals (1 to 4 parts in
// decimal, octal, or hex) that netip.ParseAddr rejects but some HTTP proxies
// still accept (for example 2852039166, 0xa9fea9fe, 0251.0376.0251.0376, 127.1).
func parseLegacyIPv4(host string) (netip.Addr, bool) {
	if host == "" {
		return netip.Addr{}, false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		if part == "" || strings.ContainsAny(part, "_+") {
			return netip.Addr{}, false
		}
		val, err := strconv.ParseUint(part, 0, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = val
	}
	var ip uint32
	switch len(vals) {
	case 1:
		ip = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func stripIPv6Zone(host string) string {
	if zone := strings.IndexByte(host, '%'); zone >= 0 {
		return host[:zone]
	}
	return host
}

func normalizeDialAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(addr))
	}
	return strings.ToLower(net.JoinHostPort(stripIPv6Zone(host), port))
}
