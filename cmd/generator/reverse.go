package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/netpolicy"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/http"
)

const (
	generatorConnectivityModeEnv = "APEXLOAD_GENERATOR_CONNECTIVITY_MODE"
	controllerURLEnv             = "APEXLOAD_CONTROLLER_URL"
	executionTargetIDEnv         = "APEXLOAD_EXECUTION_TARGET_ID"
	executionSlotEnv             = "APEXLOAD_EXECUTION_SLOT"
	gatewayTokenEnv              = "APEXLOAD_GENERATOR_GATEWAY_TOKEN"
	generatorLifecycleEnv        = "APEXLOAD_GENERATOR_LIFECYCLE"
	generatorLaunchNonceEnv      = "APEXLOAD_LAUNCH_NONCE"
)

const (
	reverseConnectInitialBackoff = time.Second
	reverseConnectRedirectDelay  = 100 * time.Millisecond
	// reverseConnectMaxBackoff bounds reconnection so a generator whose
	// controller failed over reaches the new leader well inside an HA takeover
	// window rather than sleeping through it.
	reverseConnectMaxBackoff = 15 * time.Second
)

// reverseEnrollmentRejectionIsPermanent reports whether a gateway HTTP status
// means retrying cannot succeed. Rate limiting (429) and request timeouts
// (408) are transient. A 409 is transient only as a slot-ownership redirect
// (code wrong_execution_slot, across live Q3 rebinds under scale-out):
// retrying reaches or follows the owning slot. Every other 409, such as
// ambiguous fleet-pool ownership, needs an administrator and ends the
// connector as before scale-out existed.
func reverseEnrollmentRejectionIsPermanent(status int, conflictCode string) bool {
	if status < 400 || status >= 500 {
		return false
	}
	switch status {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	case http.StatusConflict:
		return conflictCode != reverseWrongExecutionSlotCode
	}
	return true
}

type reverseConnectorConfig struct {
	URL               string
	GeneratorID       string
	ExecutionTargetID string
	ExecutionSlot     *int
	EnrollmentToken   string
	Lifecycle         string
	LaunchNonce       string
	Production        bool
	// ProxyMode is a netpolicy.ReverseGeneratorProxyMode value; empty means "env".
	ProxyMode string
}

type outboundProxySettings struct {
	httpEngineDefault string
	reverseGenerator  string
}

// loadOutboundProxySettings refuses an invalid proxy mode at startup, not when
// the first run needs it. Only the controller reads the integration mode, but
// deployments often share one environment, so an invalid value there is a warning.
func loadOutboundProxySettings() (outboundProxySettings, error) {
	if netpolicy.ValidateIntegrationProxyMode() != nil {
		slog.Warn("a setting that only the controller reads has an invalid value; the controller will not start with it", "setting", netpolicy.IntegrationProxyEnv)
	}
	engineDefault, engineErr := httpprotocol.DefaultProxyModeFromEnv()
	reverse, reverseErr := netpolicy.ReverseGeneratorProxyMode()
	if err := errors.Join(engineErr, reverseErr); err != nil {
		return outboundProxySettings{}, err
	}
	return outboundProxySettings{httpEngineDefault: engineDefault, reverseGenerator: reverse}, nil
}

// warnUnusableProxyEnvironment names each proxy variable that Go ignores or that
// fails its requests. Generators have no detailed readiness report. HTTP load
// traffic reads the lower-case names first and the other clients the upper-case
// ones, so both are described.
func warnUnusableProxyEnvironment() {
	for _, scheme := range []string{"http", "https"} {
		first, second := netpolicy.DescribeEnvironmentProxy(scheme), netpolicy.DescribeProxyFromEnvironment(scheme)
		for i, state := range []netpolicy.EnvironmentProxyState{first, second} {
			if state.Problem != "" && (i == 0 || state.Setting != first.Setting) {
				slog.Warn("unusable proxy environment variable", "setting", state.Setting, "problem", state.Problem)
			}
		}
	}
}

// proxyLogValue describes how the connector reaches its controller, after
// NO_PROXY and without proxy credentials: generators have no detailed readiness
// report, so the startup log is where an operator can see it.
func (c reverseConnectorConfig) proxyLogValue() string {
	proxyFunc := netpolicy.ReverseGeneratorProxyFunc(c.ProxyMode)
	if proxyFunc == nil {
		return "direct"
	}
	// The WebSocket dialer selects its proxy by the http(s) form of the URL.
	target, err := url.Parse(c.websocketURL())
	if err != nil {
		return "invalid"
	}
	target.Scheme = map[string]string{"ws": "http", "wss": "https"}[target.Scheme]
	proxyURL, err := proxyFunc(&http.Request{URL: target})
	if err != nil {
		return "invalid"
	}
	if proxyURL == nil {
		return "direct"
	}
	return netpolicy.ProxyDisplayURL(proxyURL)
}

func (c reverseConnectorConfig) validate() error {
	if strings.TrimSpace(c.GeneratorID) == "" || strings.TrimSpace(c.ExecutionTargetID) == "" {
		return errors.New("reverse connectivity requires generator and execution target identities")
	}
	if len(strings.TrimSpace(c.EnrollmentToken)) < 32 {
		return errors.New("reverse connectivity requires a target-scoped enrollment token of at least 32 bytes")
	}
	parsed, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "ws" && parsed.Scheme != "wss") {
		return errors.New("APEXLOAD_CONTROLLER_URL must be an absolute HTTP(S) or WebSocket URL")
	}
	if c.Production && parsed.Scheme != "https" && parsed.Scheme != "wss" {
		return errors.New("reverse connectivity requires HTTPS/WSS in production")
	}
	if c.ExecutionSlot != nil && *c.ExecutionSlot < 0 {
		return errors.New("APEXLOAD_EXECUTION_SLOT must be non-negative")
	}
	if strings.EqualFold(strings.TrimSpace(c.Lifecycle), "burst") && strings.TrimSpace(c.LaunchNonce) == "" {
		return errors.New("burst reverse connectivity requires APEXLOAD_LAUNCH_NONCE")
	}
	return nil
}

func parseReverseExecutionSlotEnv(raw string) (*int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	slot, err := strconv.Atoi(trimmed)
	if err != nil || slot < 0 {
		return nil, fmt.Errorf("invalid %s %q: must be a non-negative integer", executionSlotEnv, raw)
	}
	return &slot, nil
}

func (c reverseConnectorConfig) websocketURL() string {
	return c.websocketURLForSlot(c.ExecutionSlot)
}

func (c reverseConnectorConfig) websocketURLForSlot(slotOverride *int) string {
	parsed, _ := url.Parse(strings.TrimSpace(c.URL))
	if parsed.Scheme == "https" {
		parsed.Scheme = "wss"
	} else if parsed.Scheme == "http" {
		parsed.Scheme = "ws"
	}
	trimmedPath := strings.TrimRight(parsed.Path, "/")
	basePrefix := trimmedPath
	explicitSlot := -1
	if strings.HasSuffix(trimmedPath, "/api/v1/generator-gateway/connect") {
		basePrefix = strings.TrimSuffix(trimmedPath, "/api/v1/generator-gateway/connect")
	} else if idx := strings.LastIndex(trimmedPath, "/api/v1/generator-gateway/slots/"); idx >= 0 {
		rest := trimmedPath[idx+len("/api/v1/generator-gateway/slots/"):]
		if parts := strings.Split(rest, "/"); len(parts) == 2 && parts[1] == "connect" {
			if n, convErr := strconv.Atoi(parts[0]); convErr == nil && n >= 0 {
				explicitSlot = n
				basePrefix = trimmedPath[:idx]
			}
		}
	}
	targetSlot := explicitSlot
	if slotOverride != nil && *slotOverride >= 0 {
		targetSlot = *slotOverride
	} else if targetSlot < 0 && c.ExecutionSlot != nil && *c.ExecutionSlot >= 0 {
		targetSlot = *c.ExecutionSlot
	}
	if targetSlot > 0 {
		parsed.Path = basePrefix + "/api/v1/generator-gateway/slots/" + strconv.Itoa(targetSlot) + "/connect"
	} else {
		parsed.Path = basePrefix + "/api/v1/generator-gateway/connect"
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

type reverseGatewayConflictHint struct {
	Code          string `json:"code"`
	ExecutionSlot *int   `json:"execution_slot"`
}

// reverseWrongExecutionSlotCode is the gateway's 409 code for a connector that
// dialed a controller slot that does not own its execution target; the body
// names the slot to dial.
const reverseWrongExecutionSlotCode = "wrong_execution_slot"

// reverseAmbiguousOwnershipCode is the gateway's 409 code for an execution
// target whose generators belong to more than one fleet pool. Only an
// administrator can resolve it, so the connector exits with that reason.
const reverseAmbiguousOwnershipCode = "ambiguous_fleet_pool_ownership"

// parseReverseConflict reads a 409 body's machine-readable code and, for
// wrong_execution_slot, the slot to dial.
func parseReverseConflict(resp *http.Response) (code string, slot int, slotOK bool) {
	if resp == nil || resp.Body == nil {
		return "", 0, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil || len(body) == 0 {
		return "", 0, false
	}
	var hint reverseGatewayConflictHint
	if err := json.Unmarshal(body, &hint); err != nil {
		return "", 0, false
	}
	if hint.Code != reverseWrongExecutionSlotCode || hint.ExecutionSlot == nil || *hint.ExecutionSlot < 0 {
		return hint.Code, 0, false
	}
	return hint.Code, *hint.ExecutionSlot, true
}

func parseReverseConflictSlotHint(resp *http.Response) (int, bool) {
	_, slot, ok := parseReverseConflict(resp)
	return slot, ok
}

func runReverseGeneratorConnector(ctx context.Context, listener *generatorrpc.ConnListener, config reverseConnectorConfig) error {
	if err := config.validate(); err != nil {
		return err
	}
	// websocket.DefaultDialer, with the proxy chosen by the operator setting.
	dialer := &websocket.Dialer{
		Proxy:            netpolicy.ReverseGeneratorProxyFunc(config.ProxyMode),
		HandshakeTimeout: websocket.DefaultDialer.HandshakeTimeout,
	}
	backoff := reverseConnectInitialBackoff
	slotOverride := config.ExecutionSlot
	for {
		nonceBytes := make([]byte, 32)
		if _, err := rand.Read(nonceBytes); err != nil {
			return fmt.Errorf("generate reverse enrollment session nonce: %w", err)
		}
		headers := http.Header{}
		headers.Set("Authorization", "Bearer "+strings.TrimSpace(config.EnrollmentToken))
		headers.Set("X-Apexload-Generator-ID", strings.TrimSpace(config.GeneratorID))
		headers.Set("X-Apexload-Execution-Target-ID", strings.TrimSpace(config.ExecutionTargetID))
		headers.Set("X-Apexload-Lifecycle", strings.TrimSpace(config.Lifecycle))
		headers.Set("X-Apexload-Session-Nonce", base64.RawURLEncoding.EncodeToString(nonceBytes))
		headers.Set("X-Apexload-Session-Timestamp", strconv.FormatInt(time.Now().UTC().Unix(), 10))
		if config.LaunchNonce != "" {
			headers.Set("X-Apexload-Launch-Nonce", strings.TrimSpace(config.LaunchNonce))
		}
		dialURL := config.websocketURLForSlot(slotOverride)
		ws, response, err := dialer.DialContext(ctx, dialURL, headers)
		sleepDelay := backoff
		if err == nil {
			backoff = reverseConnectInitialBackoff
			conn := generatorrpc.NewWebSocketConn(ws)
			if err := listener.Offer(ctx, conn); err != nil {
				_ = conn.Close()
				return err
			}
			select {
			case <-ctx.Done():
				_ = conn.Close()
				return ctx.Err()
			case <-conn.Done():
			}
			sleepDelay = reverseConnectInitialBackoff
		} else if response != nil {
			redirected := false
			conflictCode := ""
			if response.StatusCode == http.StatusConflict {
				code, hintedSlot, ok := parseReverseConflict(response)
				conflictCode = code
				if ok {
					changed := slotOverride == nil || *slotOverride != hintedSlot
					next := hintedSlot
					slotOverride = &next
					if changed {
						backoff = reverseConnectInitialBackoff
						sleepDelay = reverseConnectRedirectDelay
						redirected = true
					}
				}
			}
			_ = response.Body.Close()
			if reverseEnrollmentRejectionIsPermanent(response.StatusCode, conflictCode) {
				if conflictCode == reverseAmbiguousOwnershipCode {
					return fmt.Errorf("reverse generator enrollment rejected with HTTP %d: execution target %q has generators in more than one fleet pool; an administrator must fix the pool membership", response.StatusCode, strings.TrimSpace(config.ExecutionTargetID))
				}
				return fmt.Errorf("reverse generator enrollment rejected with HTTP %d", response.StatusCode)
			}
			if !redirected {
				backoff = min(backoff*2, reverseConnectMaxBackoff)
			}
		} else {
			backoff = min(backoff*2, reverseConnectMaxBackoff)
		}
		timer := time.NewTimer(sleepDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
