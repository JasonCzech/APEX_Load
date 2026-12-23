package api

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/http"
)

const outboundConnectivityPath = "/api/v1/system/outbound-connectivity"

// OutboundConnectivityResponse is this controller's proxy and CA trust
// configuration as validated now. It names proxy hosts and file paths, so only
// system administrators read it; the anonymous readiness probe reports just a
// status for each half. It never carries proxy credentials.
type OutboundConnectivityResponse struct {
	Status        string                   `json:"status"`
	GeneratedAt   time.Time                `json:"generated_at"`
	OutboundProxy OutboundProxyDiagnostics `json:"outbound_proxy"`
	TLSTrust      TLSTrustDiagnostics      `json:"tls_trust"`
	// Problems make the status "degraded".
	Problems []OutboundConnectivityFinding `json:"problems"`
	// Notes are limits worth knowing that do not change the status.
	Notes []OutboundConnectivityFinding `json:"notes"`
}

type OutboundConnectivityFinding struct {
	// Area is "outbound_proxy" or "tls_trust".
	Area    string `json:"area"`
	Setting string `json:"setting"`
	Message string `json:"message"`
}

type OutboundProxyDiagnostics struct {
	Status string `json:"status"`
	// The modes are "invalid" when the configured value is not a known one, and
	// a proxy is "invalid" when Go ignores or cannot use its value.
	IntegrationProxyMode  string `json:"integration_proxy_mode"`
	HTTPEngineDefaultMode string `json:"http_engine_default_mode"`
	HTTPProxy             string `json:"http_proxy,omitempty"`
	HTTPSProxy            string `json:"https_proxy,omitempty"`
	// NoProxy is ["withheld"] when the value looks like it holds a proxy URL.
	NoProxy             []string `json:"no_proxy,omitempty"`
	PeerTransportBypass bool     `json:"peer_transport_bypass"`
	// GRPCDirectDialBypass covers gRPC the controller dials to generators. A
	// reverse-connected generator dials the controller instead, with its own
	// APEXLOAD_REVERSE_GENERATOR_PROXY, which this process cannot observe.
	GRPCDirectDialBypass  bool   `json:"grpc_direct_dial_bypass"`
	ReverseGeneratorProxy string `json:"reverse_generator_proxy"`
}

const reverseGeneratorProxyReportedByGenerator = "set per generator; see reverse_generator_proxy in each generator's startup log"

type TLSTrustDiagnostics struct {
	Status string                `json:"status"`
	Paths  []TLSTrustPathDetails `json:"paths"`
}

type TLSTrustPathDetails struct {
	Setting string `json:"setting"`
	Path    string `json:"path"`
	Valid   bool   `json:"valid"`
	Error   string `json:"error,omitempty"`
}

// handleGetOutboundConnectivity returns the validated outbound proxy and CA
// trust configuration of the controller that answers.
func (s *Server) handleGetOutboundConnectivity(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, outboundConnectivityReport(caPathAdminWait))
}

// outboundConnectivityReport waits at most caWait for the CA file checks.
func outboundConnectivityReport(caWait time.Duration) OutboundConnectivityResponse {
	proxy, proxyProblems, proxyNotes := outboundProxyDiagnostics()
	trust, trustProblems := tlsTrustDiagnostics(caWait)
	report := OutboundConnectivityResponse{
		Status:        readinessStatusReady,
		GeneratedAt:   time.Now().UTC(),
		OutboundProxy: proxy,
		TLSTrust:      trust,
		Problems:      append(append([]OutboundConnectivityFinding{}, proxyProblems...), trustProblems...),
		Notes:         append([]OutboundConnectivityFinding{}, proxyNotes...),
	}
	if len(report.Problems) > 0 {
		report.Status = readinessStatusDegraded
	}
	return report
}

const noProxyWithheld = "withheld"

func outboundProxyDiagnostics() (diagnostics OutboundProxyDiagnostics, problems, notes []OutboundConnectivityFinding) {
	finding := func(setting, message string) OutboundConnectivityFinding {
		return OutboundConnectivityFinding{Area: "outbound_proxy", Setting: setting, Message: message}
	}
	problem := func(setting, message string) { problems = append(problems, finding(setting, message)) }
	note := func(setting, message string) { notes = append(notes, finding(setting, message)) }
	diagnostics = OutboundProxyDiagnostics{
		PeerTransportBypass:   true,
		GRPCDirectDialBypass:  true,
		ReverseGeneratorProxy: reverseGeneratorProxyReportedByGenerator,
	}

	diagnostics.IntegrationProxyMode, _ = netpolicy.IntegrationProxyMode()
	if err := netpolicy.ValidateIntegrationProxyMode(); err != nil {
		problem(netpolicy.IntegrationProxyEnv, err.Error())
	}
	integrationsUseProxy := diagnostics.IntegrationProxyMode == netpolicy.IntegrationProxyModeEnv ||
		diagnostics.IntegrationProxyMode == netpolicy.IntegrationProxyModeEnvStrict
	var err error
	if diagnostics.HTTPEngineDefaultMode, err = httpprotocol.DefaultProxyModeFromEnv(); err != nil {
		diagnostics.HTTPEngineDefaultMode = "invalid"
		problem(httpprotocol.ProxyModeDefaultEnv, err.Error())
	}

	httpState, httpsState := netpolicy.DescribeEnvironmentProxy("http"), netpolicy.DescribeEnvironmentProxy("https")
	diagnostics.HTTPProxy, diagnostics.HTTPSProxy = httpState.Display, httpsState.Display
	for _, state := range []netpolicy.EnvironmentProxyState{httpState, httpsState} {
		switch {
		case state.Problem != "":
			problem(state.Setting, state.Problem)
		case integrationsUseProxy && strings.Contains(state.Display, "://:"):
			problem(state.Setting, state.Setting+" has no host name. Load traffic uses a proxy on the same machine for it, but integration clients refuse it; write the host")
		case state.ProxyScheme == "socks5" || state.ProxyScheme == "socks5h":
			// Supported: net/http transports (HTTP engine) and gorilla/websocket.
			// Not supported: netpolicy's integration transport, which allows only
			// http and https, and grpc-go, which sends HTTP CONNECT to any proxy.
			message := state.Setting + " is a SOCKS5 proxy. HTTP and WebSocket load traffic and reverse-connected generator enrollment support it; " +
				"integration clients (" + netpolicy.IntegrationProxyEnv + "=env or env-strict) refuse it, and gRPC load traffic and OTLP gRPC export cannot use it. Use an http:// or https:// proxy for those"
			if integrationsUseProxy {
				problem(state.Setting, message)
			} else {
				note(state.Setting, message)
			}
		case state.Display != "" && state.ProxyScheme != "http" && state.ProxyScheme != "https":
			problem(state.Setting, state.Setting+" uses an unsupported proxy scheme; use http:// or https://")
		}
	}

	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"} {
		upper, lower := os.Getenv(name), os.Getenv(strings.ToLower(name))
		if upper != "" && lower != "" && upper != lower {
			// EnvironmentProxy and ProxyFromEnvironment read them in opposite orders.
			note(name, name+" and "+strings.ToLower(name)+" have different values. Integration clients and the HTTP load engine read the lower-case one. WebSocket, gRPC, Appium and browser session load traffic, OAuth and SDK clients, telemetry export and reverse-connected generators read the upper-case one. Set both to the same value")
		}
	}

	// The clients that read the upper-case names first may use another variable.
	for scheme, reported := range map[string]netpolicy.EnvironmentProxyState{"http": httpState, "https": httpsState} {
		if state := netpolicy.DescribeProxyFromEnvironment(scheme); state.Setting != reported.Setting && state.Problem != "" {
			problem(state.Setting, state.Problem)
		}
	}

	noProxySetting := "NO_PROXY"
	if os.Getenv("no_proxy") != "" {
		noProxySetting = "no_proxy"
	}
	if noProxy := os.Getenv(noProxySetting); strings.Contains(noProxy, "@") || strings.Contains(noProxy, "://") {
		// Part of a pasted proxy URL. Its password may hold a comma, so no single
		// entry is safe to show.
		diagnostics.NoProxy = []string{noProxyWithheld}
		problem(noProxySetting, noProxySetting+" contains a URL or user name; list only hosts, domain suffixes, IP addresses and CIDRs. Its value is withheld because it may hold credentials")
	} else {
		for _, entry := range strings.Split(noProxy, ",") {
			if entry = strings.TrimSpace(entry); entry != "" {
				diagnostics.NoProxy = append(diagnostics.NoProxy, entry)
			}
		}
	}

	if httpState.Direct && httpsState.Direct {
		const direct = "but no proxy is in effect (HTTP_PROXY and HTTPS_PROXY are unset, ignored by Go, or bypassed by NO_PROXY), so requests connect directly"
		if integrationsUseProxy {
			problem(netpolicy.IntegrationProxyEnv, fmt.Sprintf("%s=%s, %s", netpolicy.IntegrationProxyEnv, diagnostics.IntegrationProxyMode, direct))
		}
		if diagnostics.HTTPEngineDefaultMode == "system" {
			// The Helm chart sets this on a controller without proxy variables
			// when only generators use the proxy.
			note(httpprotocol.ProxyModeDefaultEnv, httpprotocol.ProxyModeDefaultEnv+"=system, "+direct)
		}
	}
	diagnostics.Status = connectivityStatus(problems)
	return diagnostics, problems, notes
}

func tlsTrustDiagnostics(caWait time.Duration) (TLSTrustDiagnostics, []OutboundConnectivityFinding) {
	diagnostics := TLSTrustDiagnostics{Paths: []TLSTrustPathDetails{}}
	var problems []OutboundConnectivityFinding
	type pendingCheck struct {
		setting, path string
		result        *caPathCheck
	}
	var pending []pendingCheck
	check := func(setting, path string, directory bool) {
		if path = strings.TrimSpace(path); path != "" {
			pending = append(pending, pendingCheck{setting, path, caPathChecks.start(path, directory)})
		}
	}
	for _, setting := range []string{
		"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS",
		"APEXLOAD_CONTROLLER_PEER_CA_FILE", "APEXLOAD_ACTIVE_ENDPOINT_CA_FILE", "APEXLOAD_GRPC_TLS_CA",
	} {
		check(setting, os.Getenv(setting), false)
	}
	for _, dir := range filepath.SplitList(os.Getenv("SSL_CERT_DIR")) {
		check("SSL_CERT_DIR", dir, true)
	}
	// One deadline for all paths, so several stuck ones do not add up.
	ctx, cancel := context.WithTimeout(context.Background(), caWait)
	defer cancel()
	for _, p := range pending {
		details := TLSTrustPathDetails{Setting: p.setting, Path: p.path, Valid: true}
		if err := p.result.wait(ctx); err != nil {
			details.Valid, details.Error = false, err.Error()
			problems = append(problems, OutboundConnectivityFinding{Area: "tls_trust", Setting: p.setting, Message: fmt.Sprintf("%s: %s", p.path, err)})
		}
		diagnostics.Paths = append(diagnostics.Paths, details)
	}
	diagnostics.Status = connectivityStatus(problems)
	return diagnostics, problems
}

func connectivityStatus(problems []OutboundConnectivityFinding) string {
	if len(problems) > 0 {
		return readinessStatusDegraded
	}
	return readinessStatusReady
}

const (
	// Anonymous readiness probes run these checks, so the work is bounded and
	// each result is reused for a short time.
	maxCAFileBytes        = 8 << 20
	maxCADirectoryBytes   = 32 << 20
	maxCADirectoryEntries = 2048
	caPathCheckTTL        = 30 * time.Second
	maxCAPathChecks       = 256

	// How long a report waits for its CA file checks. The readiness wait must stay
	// well below defaultSystemReadinessProbeTimeout: a check cut off there loses
	// every detail of platform_integrations and reports all of it as "degraded".
	caPathReadinessWait = time.Second
	caPathAdminWait     = 3 * time.Second
)

var (
	errNoPEMCertificate   = errors.New("contains no valid PEM certificate")
	errCAPathUnfinished   = errors.New("the check did not finish in time; the file system may not be responding")
	errCADirectoryTooMuch = fmt.Errorf("has no valid PEM certificate within the scan limit of %d entries and %d MiB", maxCADirectoryEntries, maxCADirectoryBytes>>20)
)

type caPathKey struct {
	path      string
	directory bool
}

// caPathCheck is one validation, running or finished. err and until are set
// before done is closed.
type caPathCheck struct {
	done  chan struct{}
	err   error
	until time.Time
}

func (c *caPathCheck) finished() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// wait returns the result, or errCAPathUnfinished when ctx ends first.
func (c *caPathCheck) wait(ctx context.Context) error {
	if !c.finished() {
		select {
		case <-c.done:
		case <-ctx.Done():
			return errCAPathUnfinished
		}
	}
	return c.err
}

// caPathCache reuses validation results, so probes cannot make the controller
// read CA files continuously. Each path is read by at most one goroutine: a read
// on a hung file system cannot be cancelled, so later callers wait for the same
// one instead of starting more.
type caPathCache struct {
	now      func() time.Time
	validate func(path string, directory bool) error

	mu     sync.Mutex
	checks map[caPathKey]*caPathCheck
}

func newCAPathCache() *caPathCache {
	return &caPathCache{now: time.Now, validate: validateCAPath, checks: make(map[caPathKey]*caPathCheck)}
}

var caPathChecks = newCAPathCache()

// start returns the current check of path, and begins one when there is none or
// its result is too old.
func (c *caPathCache) start(path string, directory bool) *caPathCheck {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := caPathKey{path: path, directory: directory}
	if check := c.checks[key]; check != nil && (!check.finished() || c.now().Before(check.until)) {
		return check
	}
	if len(c.checks) >= maxCAPathChecks { // paths come from the environment, so this is not expected
		maps.DeleteFunc(c.checks, func(_ caPathKey, check *caPathCheck) bool { return check.finished() })
	}
	check := &caPathCheck{done: make(chan struct{})}
	c.checks[key] = check
	go func() {
		defer close(check.done)
		check.err = c.validate(path, directory)
		check.until = c.now().Add(caPathCheckTTL)
	}()
	return check
}

func validateCAPath(path string, directory bool) error {
	if directory {
		return validateCADirectory(path)
	}
	_, err := validateCAFile(path, maxCAFileBytes)
	return err
}

// validateCAFile accepts a readable file with at least one certificate that
// x509.CertPool.AppendCertsFromPEM would load. It reads at most limit bytes and
// returns how many it read.
func validateCAFile(path string, limit int64) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, caPathError(err)
	}
	// Opening a FIFO or device could block the readiness probe.
	if !info.Mode().IsRegular() {
		return 0, errors.New("is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return 0, caPathError(err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit))
	read := int64(len(data))
	if err != nil {
		return read, caPathError(err)
	}
	for {
		var block *pem.Block
		if block, data = pem.Decode(data); block == nil {
			return read, errNoPEMCertificate
		}
		// AppendCertsFromPEM skips a block with headers.
		if block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			continue
		}
		if _, err := x509.ParseCertificate(block.Bytes); err == nil {
			return read, nil
		}
	}
}

// validateCADirectory accepts a directory in which at least one file is a valid
// CA file. Like crypto/x509, it ignores the other files.
func validateCADirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return caPathError(err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(maxCADirectoryEntries)
	if err != nil && !errors.Is(err, io.EOF) {
		return caPathError(err)
	}
	remaining := int64(maxCADirectoryBytes)
	for _, entry := range entries {
		read, err := validateCAFile(filepath.Join(path, entry.Name()), min(maxCAFileBytes, remaining))
		if err == nil {
			return nil
		}
		if remaining -= read; remaining <= 0 {
			return errCADirectoryTooMuch
		}
	}
	if len(entries) == maxCADirectoryEntries {
		return errCADirectoryTooMuch
	}
	return errNoPEMCertificate
}

func caPathError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("does not exist")
	case errors.Is(err, fs.ErrPermission):
		return errors.New("is not readable by the controller")
	default:
		return errors.New("could not be read")
	}
}
