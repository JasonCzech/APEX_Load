package http

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/internal/bodyencoding"
	"github.com/jasonczech/apexload/pkg/internal/contentdecode"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/http/internal/h3transport"
	"github.com/jasonczech/apexload/pkg/protocol/httpcontract"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func init() {
	protocol.Register("http/1.1", func() protocol.Protocol { return &HTTP{aliasVersion: VersionHTTP11} })
	protocol.Register("http/2", func() protocol.Protocol { return &HTTP{aliasVersion: VersionHTTP2} })
	protocol.Register("http/3", func() protocol.Protocol { return &HTTP{aliasVersion: VersionHTTP3} })
	protocol.Register("http", func() protocol.Protocol {
		return &HTTP{}
	})
}

type HTTP struct {
	receiveBufferBytes     int
	maxMetaRefresh         int
	contentCheckErrorLimit int
	outcome                replayOutcomePolicy
	authDelay              time.Duration

	aliasVersion             string
	policyPools              map[string]*httpPolicyPool
	connections              *httpConnectionBudget
	client                   *http.Client
	oauthClient              *http.Client
	transport                *http.Transport
	oauthTransport           *http.Transport
	allowedTargetHosts       []string
	baseURL                  string
	bufPool                  *httpBufferPool
	contentChecks            []contentCheck
	verificationMu           sync.RWMutex
	verifications            map[string]registeredVerification
	dataFormattingAutoDetect bool
	dataFormattingChain      []dataFormattingTransform
	streaming                *streamingProfile
	defaultHeaders           map[string]string
	typedDefaultHeaders      map[string]string
	defaultHeaderList        protocol.HeaderList
	runCorrelation           runCorrelationPolicy
	authType                 string
	authHeader               string // pre-computed Authorization header value
	httpVersion              string // empty = automatic; "1.1"/"2" = exact; "3"/"auto+h3" = HTTP/3 policies
	proxyMode                string // effective proxy mode ("none", "system", "custom", "pac")
	quicSettings             QUICSettings
	http3                    *http3Owner            // exact-3 transport; nil when HTTP/3 cannot run
	http3Err                 error                  // why the exact-3 pool is unavailable, when it is
	http3Route               http3RouteRoundTripper // the proxy route rule the HTTP/3 pools apply
	altSvc                   *altSvcCache           // auto+h3 alternatives and broken origins, per VUser
	maxRedirects             int                    // <=0 = no follow, unset/default = 10
	requestTimeout           time.Duration
	pageTimeout              time.Duration
	htmlParseMode            string
	htmlExcludedMIMETypes    []string
	cacheMaxUnusedIterations int
	networkProfile           string // assigned network-profile label (population mix)
	traceparentEnabled       bool
	traceparentSampled       bool
	authConfig               *protocol.AuthConfig
	authHosts                []authHostScope // empty = script-level auth applies to every host
	cache                    *httpResponseCache
	cacheContentURLsOnly     bool
	cacheCheckNewerVersions  bool
	resources                *resourceFetcher
	replayHAR                *protocol.ReplayHARCapture
	captureReplayNetwork     bool
	captureNetworkTrace      bool
	unredactedDebugSnapshots bool
	// retainAuthoredEvidence is the inverse of the script's config.log.redact_run_evidence
	// (protocol.RedactsAuthoredEvidence). Off, request snapshot headers keep
	// the authored values; the engine's exact runtime matcher still withholds
	// a header carrying a platform-managed secret (see scrubAuthoredHeaders).
	retainAuthoredEvidence bool
	// authoredRedactor is the engine's exact-match redactor for
	// script-authored request content (RuntimeAuthoredTextRedactorSetter).
	// A keyed-hash credential (Digest response) is shown only when this
	// redactor proves the credential halves carry no platform-managed value.
	authoredRedactor atomic.Pointer[protocol.TextRedactor]
	// platformProbe is bound in the unredacted debugger only
	// (RuntimePlatformValueProbeSetter). There it replaces authoredRedactor
	// as the origin test, because the debugger shows script values whatever
	// config.log.redact_run_evidence says, and the authored redactor also
	// matches script literals when that setting is on.
	platformProbe atomic.Pointer[protocol.PlatformValueProbe]
	// metaRefreshChild marks the client a meta-refresh follow-up runs on. Its
	// request goes to a URL the server's page named, so its traffic is not the
	// script's own request (protocol.NetworkEntry.ScriptRequest stays false).
	metaRefreshChild           bool
	captureCorrelationEvidence bool
	// page is the virtual user's HTML page context, shared with the
	// per-version clones; nil unless the script has HTML-mode steps.
	page *pageContextState
	// webSockets runs the script's WebSocket steps (websocket_steps.go).
	webSockets *webSocketSession
}

const (
	maxPooledHTTPBuffers             = 32
	maxPooledHTTPBufferSize          = 256 << 10
	maxHTTPResponseHeaderBytes int64 = 64 << 10
	// Keep direct protocol callers under the same ceiling as authored DSL
	// actions. Input-byte charging alone is insufficient for empty responses,
	// where an attacker-controlled extractor list would otherwise perform an
	// unbounded number of expression parses/lookups at zero charged bytes.
	maxHTTPActionExtractors = protocol.MaxExtractionEntries
)

// httpBufferPool is deliberately count- and capacity-bounded. sync.Pool can
// retain every buffer returned between garbage collections; under thousands of
// VUsers a burst of near-limit responses could therefore retain gigabytes of
// backing arrays after the samples finished.
type httpBufferPool struct {
	buffers chan *bytes.Buffer
}

var processHTTPBufferPool = newHTTPBufferPool()

func newHTTPBufferPool() *httpBufferPool {
	return &httpBufferPool{buffers: make(chan *bytes.Buffer, maxPooledHTTPBuffers)}
}

func (p *httpBufferPool) get() *bytes.Buffer {
	if p != nil {
		select {
		case buffer := <-p.buffers:
			buffer.Reset()
			return buffer
		default:
		}
	}
	return new(bytes.Buffer)
}

func (p *httpBufferPool) put(buffer *bytes.Buffer) {
	if p == nil || buffer == nil || buffer.Cap() > maxPooledHTTPBufferSize {
		return
	}
	buffer.Reset()
	select {
	case p.buffers <- buffer:
	default:
	}
}

func (h *HTTP) Name() string { return "http" }

func (h *HTTP) ParallelSafe() bool { return true }

// Initialized options are immutable during a group. net/http clients and cookie
// jars are concurrent-safe; cache, verification, network shaping, and streaming
// state have their own locks. Resource waves retain request-local observation.
// Teardown and iteration resets occur only after the engine's join barrier.
func (h *HTTP) SharedSessionConcurrentSafe() bool { return h != nil && h.client != nil }

func (h *HTTP) Init(ctx context.Context, config map[string]any) error {
	if h.aliasVersion != "" {
		if raw, exists := config["http_version"]; !exists || raw == nil || raw == "" {
			copyConfig := make(map[string]any, len(config)+1)
			for key, value := range config {
				copyConfig[key] = value
			}
			copyConfig["http_version"] = h.aliasVersion
			config = copyConfig
		}
	}
	if err := validateHTTPRuntimeConfigBounds(config); err != nil {
		return err
	}
	correlation, err := newRunCorrelationPolicy(config)
	if err != nil {
		return err
	}
	h.runCorrelation = correlation
	h.receiveBufferBytes = protocol.ConfigInt(config, "receive_buffer_bytes")
	h.maxMetaRefresh = protocol.ConfigInt(config, "max_meta_refresh")
	h.contentCheckErrorLimit = protocol.ConfigInt(config, "content_check_error_limit")
	h.outcome = parseReplayOutcomePolicy(config)
	h.authDelay = boundedHTTPTimeout(config, "challenge_delay_ms")
	h.baseURL, _ = config["base_url"].(string)
	h.captureCorrelationEvidence, _ = config[protocol.CorrelationEvidenceCaptureConfigKey].(bool)
	h.captureReplayNetwork, _ = config[protocol.ReplayNetworkCaptureConfigKey].(bool)
	h.captureNetworkTrace, _ = config[protocol.ReplayNetworkTraceConfigKey].(bool)
	h.unredactedDebugSnapshots, _ = config[protocol.ReplayUnredactedDebugConfigKey].(bool)
	h.retainAuthoredEvidence = !protocol.RedactsAuthoredEvidence(config)
	h.replayHAR = protocol.ReplayHARCaptureFromConfig(config)
	h.allowedTargetHosts = protocol.TargetPolicyHosts(config)
	h.networkProfile, _ = config["web_network_profile_label"].(string)
	h.traceparentEnabled = parseTraceparentEnabled(config)
	h.traceparentSampled = parseTraceparentSampled(config)
	transportSettings := parseTransportConfig(config)
	if h.quicSettings, err = parseQUICSettings(config); err != nil {
		return err
	}
	h.requestTimeout = transportSettings.requestTimeout
	h.pageTimeout = boundedHTTPTimeout(config, "page_timeout_ms")
	h.htmlParseMode = strings.ToLower(strings.TrimSpace(protocol.ConfigString(config, "html_parse_mode")))
	h.htmlExcludedMIMETypes, _ = compatibilityMIMETypes(config["html_excluded_mime_types"])
	cacheMaxUnusedIterations, _ := exactHTTPConfigInteger(config["cache_max_unused_iterations"])
	h.cacheMaxUnusedIterations = int(cacheMaxUnusedIterations)

	tlsCfg, err := buildTLSConfig(config)
	if err != nil {
		return err
	}

	if err := h.initializeHTTPPolicyPools(ctx, config, transportSettings, tlsCfg); err != nil {
		return err
	}

	h.defaultHeaders = buildDefaultHeaders(config)
	h.typedDefaultHeaders = buildTypedDefaultHeaders(config)
	h.defaultHeaderList = buildDefaultHeaderList(config)
	h.contentChecks = parseContentChecks(config)
	h.dataFormattingAutoDetect = parseDataFormattingAutoDetect(config)
	if enabled, _ := config[HTMLPageContextConfig].(bool); enabled {
		h.page = &pageContextState{}
	} else {
		h.page = nil
	}
	h.webSockets = &webSocketSession{config: config}
	h.dataFormattingChain = parseDataFormattingChain(config)
	h.streaming = parseStreamingProfile(config)
	if parseHTTPCacheEnabled(config) {
		h.cache = newHTTPResponseCache()
		h.cache.excludedMIMETypes, _ = compatibilityMIMETypes(config["cache_excluded_mime_types"])
	} else {
		h.cache = nil
	}
	h.cacheContentURLsOnly, _ = config["http_cache_content_urls_only"].(bool)
	h.cacheCheckNewerVersions, _ = config["http_cache_check_newer_versions"].(bool)
	h.resources = newResourceFetcher(h, config)
	if err := validateAuthType(protocol.ConfigString(config, "auth_type")); err != nil {
		return err
	}
	h.authType, h.authHeader = buildAuthHeader(config)
	h.authConfig = buildAuthConfig(config)
	if err := ValidateAuthWireValues(h.authConfig); err != nil {
		return err
	}
	authHosts, err := parseAuthHostScopes(config["auth_hosts"])
	if err != nil {
		return err
	}
	h.authHosts = authHosts

	// Protocol instances are per-VUser, so the bounded pool must be shared at
	// process scope; a per-instance pool would still retain one backing array per
	// VUser and multiply the apparent bound by the fleet size.
	h.bufPool = processHTTPBufferPool

	return nil
}

func (h *HTTP) Execute(ctx context.Context, action *protocol.Action) (returned *protocol.Result, executeErr error) {
	if action != nil && IsWebSocketStep(action.Type) {
		return h.executeWebSocketStep(ctx, action)
	}
	ctx, verification := h.verificationContext(ctx)
	// A step that returns before dispatching a request (a check, a refused
	// action) sends and receives no body: its bytes are not a request's.
	result := &protocol.Result{
		ActionName:     protocol.ActionName(action),
		StartTime:      time.Now(),
		Extractions:    make(map[string]string),
		DependencyType: "http",
		NetworkProfile: h.networkProfile,
		ByteEvidence:   protocol.ByteEvidenceNone,
	}
	resourceTimeoutWarned := false
	callerCtx := ctx
	// A resource step's failure becomes a warning once its request is sent
	// (not for an action that cannot be sent). The defer is registered first
	// so it runs last, after the page deadline's failure.
	resourceStepStarted := false
	defer func() {
		if resourceStepStarted {
			h.outcome.downgradeResourceStepFailure(result)
		}
	}()
	if h.pageTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, h.pageTimeout, errPageDeadline)
		defer cancel()
		defer func() {
			if context.Cause(ctx) == errPageDeadline && !(resourceTimeoutWarned && callerCtx.Err() == nil && result.Success) {
				result.Success = false
				result.ErrorMessage = errPageDeadline.Error()
				result.Duration = time.Since(result.StartTime)
				result.ProtocolEvidence = buildHTTPProtocolEvidence(action, result)
			}
		}()
	}
	if action == nil {
		result.StatusCode = http.StatusBadRequest
		result.ErrorMessage = "http action is required"
		return result, nil
	}
	// The closure reads action when it runs, so it sees the prepared
	// llm_request below; every later return reaches it.
	defer func() { stampLLMFailureDiagnostics(action, h.resolveURL, result) }()
	if strings.EqualFold(strings.TrimSpace(action.Type), "llm_request") {
		prepared, err := prepareLLMRequestAction(action, h.resolveURL(action.Target))
		if err != nil {
			result.StatusCode = http.StatusBadRequest
			result.ErrorMessage = err.Error()
			result.Duration = time.Since(result.StartTime)
			result.ProtocolEvidence = buildHTTPProtocolEvidence(action, result)
			return result, nil
		}
		action = prepared
	}
	if err := validateHTTPActionBounds(action); err != nil {
		result.StatusCode = http.StatusBadRequest
		result.ErrorMessage = err.Error()
		result.Duration = time.Since(result.StartTime)
		result.ProtocolEvidence = buildHTTPProtocolEvidence(action, result)
		return result, nil
	}
	if skip, _ := action.Params["legacy_html_check"].(bool); skip && !h.outcome.legacyChecks && !hasAuraSuccessAssertion(action.Assertions) {
		result.Success = true
		result.ProtocolEvidence = map[string]any{"legacy_html_check": "disabled"}
		return result, nil
	}
	if step, ok := action.Params[HTMLStepParam].(map[string]any); ok {
		pageEvidence := pageContextEvidence(h.page.current())
		resolved, done, err := h.resolveHTMLStep(action, step)
		if err != nil || done {
			result.Success = err == nil
			if err != nil {
				result.ErrorMessage = err.Error()
				if code := htmlStepFailureCode(err); code != "" {
					pageEvidence["failure_code"] = code
				}
			}
			result.Duration = time.Since(result.StartTime)
			result.ProtocolEvidence = pageEvidence
			return result, nil
		}
		action = resolved
		defer func() {
			for key, value := range pageEvidence {
				if result.ProtocolEvidence == nil {
					result.ProtocolEvidence = map[string]any{}
				}
				result.ProtocolEvidence[key] = value
			}
		}()
	}
	policy, policyErr := h.effectiveHTTPVersion(action)
	if policyErr == nil {
		policyErr = h.validateHTTPVersionTLS(policy, h.resolveURL(action.Target))
	}
	if policyErr != nil {
		result.StatusCode = http.StatusBadRequest
		result.ErrorMessage = policyErr.Error()
		return result, nil
	}
	h = h.forHTTPVersion(policy)
	ctx = context.WithValue(ctx, httpVersionCacheKey{}, policy)
	result.HTTPVersionPolicy = policy
	if h.proxyMode != "" {
		if result.ProtocolEvidence == nil {
			result.ProtocolEvidence = make(map[string]any, 1)
		}
		result.ProtocolEvidence["http_proxy_mode"] = h.proxyMode
	}
	defer func() { result.ProtocolEvidence = buildHTTPProtocolEvidence(action, result) }()
	// HTTP/3 actions (exact 3 and auto+h3) add the version receipt's
	// routing, connection and timing facts. This defer runs before the
	// evidence builder above.
	var h3Receipt *http3Receipt
	if policy == VersionHTTP3 || policy == VersionAutoH3 {
		h3Receipt = newHTTP3Receipt(policy)
		defer func() { result.HTTPReceipt = h3Receipt.evidence(result) }()
	}
	defaultHeaders := h.defaultHeaders
	defaultHeaderList := h.defaultHeaderList
	if action.ResolvedDefaultHeaders {
		defaultHeaders = mergeDefaultHeaders(h.typedDefaultHeaders, action.DefaultHeaders)
		defaultHeaderList = action.DefaultHeaderList
	}
	effectiveHeaders, headerMapIssues := effectiveAuthoredHeaderList(defaultHeaders, defaultHeaderList, action.Headers, action.HeaderList)
	headerIssues := append(headerMapIssues, HeaderListIssuesForVersion(effectiveHeaders, h.httpVersion)...)
	if len(headerIssues) > 0 {
		err := &HeaderListValidationError{Issues: headerIssues}
		result.StatusCode = http.StatusBadRequest
		result.ErrorMessage = err.Error()
		result.Duration = time.Since(result.StartTime)
		result.ProtocolEvidence = buildHTTPProtocolEvidence(action, result)
		return result, nil
	}
	noteUnresolvedVariables(result, action.Target, action.Body, effectiveHeaders)

	targetURL := h.resolveURL(action.Target)
	method := actionHTTPMethod(action)
	requestBody := action.Body
	redactedRequestBody := action.RedactedBody
	if strings.EqualFold(strings.TrimSpace(action.BodyEncoding), "base64") && len(action.Body) > 0 {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(action.Body)))
		if err != nil {
			result.Duration = time.Since(result.StartTime)
			result.ErrorMessage = fmt.Sprintf("invalid base64 http body: %v", err)
			result.Snapshot = h.buildHTTPSnapshot(method, targetURL, nil, "", action.Body, action.RedactedTarget, action.RedactedHeaders, action.RedactedBody, 0, nil, nil)
			return result, nil
		}
		requestBody = decoded
		if len(redactedRequestBody) > 0 {
			if decodedRedacted, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(redactedRequestBody))); err == nil {
				redactedRequestBody = decodedRedacted
			}
		}
	}
	if strings.EqualFold(action.BodyEncoding, "windows-1252") {
		var e error
		requestBody, e = encodeWindows1252Body(action.Body)
		if e != nil {
			result.ErrorMessage = "HTTP body cannot be represented in Windows-1252"
			result.Duration = time.Since(result.StartTime)
			return result, nil
		}
		if len(redactedRequestBody) > 0 {
			redactedRequestBody, _ = encodeWindows1252Body(redactedRequestBody)
		}
	}
	if bodyencoding.IsUTF16LE(action.BodyEncoding) {
		encoded, err := bodyencoding.EncodeUTF16LE(string(action.Body))
		if err != nil {
			result.ErrorMessage = "HTTP body cannot be represented in UTF-16LE"
			result.Duration = time.Since(result.StartTime)
			return result, nil
		}
		requestBody = encoded
		if len(redactedRequestBody) > 0 {
			if encodedRedacted, err := bodyencoding.EncodeUTF16LE(string(redactedRequestBody)); err == nil {
				redactedRequestBody = encodedRedacted
			}
		}
	}
	// A compressed body goes on the wire; snapshots and correlation evidence
	// keep the readable one.
	wireBody := requestBody
	contentEncoding, encodingErr := requestContentEncoding(action)
	if encodingErr == nil && contentEncoding != "" && len(requestBody) > 0 {
		wireBody, encodingErr = compressRequestBody(requestBody, contentEncoding)
	}
	if encodingErr != nil {
		result.ErrorMessage = encodingErr.Error()
		result.Duration = time.Since(result.StartTime)
		return result, nil
	}
	requestBytes := int64(len(wireBody))
	appliedCompression := "none"
	if contentEncoding != "" && len(requestBody) > 0 {
		appliedCompression = contentEncoding
	}
	protocol.ObserveHTTPBody(ctx, requestBytes, appliedCompression)
	connectionReused := false
	redirectCount := 0
	responseSet := newResponseSetCollector(action.Extractors)
	redirectDuration := time.Duration(0)
	redirectLegStart := result.StartTime

	var body io.Reader
	if len(wireBody) > 0 {
		body = bytes.NewReader(wireBody)
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, body)
	if err != nil {
		result.Duration = time.Since(result.StartTime)
		result.Success = false
		// net/http parse errors quote the full target, including URL userinfo
		// and query values. The snapshot already has the governed redacted
		// target; keep the public diagnostic value-free.
		result.ErrorMessage = "invalid HTTP request target"
		if h.unredactedDebugSnapshots {
			result.ErrorMessage = fmt.Sprintf("invalid HTTP request target %q: %v", targetURL, err)
		}
		result.Snapshot = h.buildHTTPSnapshot(method, targetURL, nil, "", requestBody, action.RedactedTarget, action.RedactedHeaders, redactedRequestBody, 0, nil, nil)
		return result, nil
	}
	// A transformed body (base64-decoded, Windows-1252 or UTF-16LE encoded)
	// carries any platform value in a byte spelling the engine's exact matcher
	// does not hold. Every recorder that copies the wire body (the replay HAR on
	// each hop) records the redacted authored body, transformed the same way.
	if withheld, ok := transformedRequestBodyWithholdingFor(action, wireBody, requestBody, redactedRequestBody); ok {
		req = req.WithContext(context.WithValue(req.Context(), transformedBodyWithholdingKey{}, withheld))
	}
	result.DependencyTarget = classifyHTTPDependencyTarget(targetURL)
	result.CorrelationID = correlationIDFromHeaders(action.Headers)

	authHeader := h.authHeader
	digestAuth := digestAuthConfig(h.authConfig)
	if !authHostScopesAllow(h.authHosts, targetURL) {
		// Script-level credentials are scoped to their hosts; an action-level
		// auth override below still applies.
		authHeader = ""
		digestAuth = nil
	}
	actionAuthHeader, actionAuthOverride, actionAuthErr := buildActionAuthHeader(action.Auth)
	if actionAuthErr != nil {
		result.StatusCode = http.StatusBadRequest
		result.Duration = time.Since(result.StartTime)
		result.ErrorMessage = actionAuthErr.Error()
		result.Snapshot = h.buildHTTPSnapshot(method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, action.RedactedHeaders, redactedRequestBody, 0, nil, nil)
		result.ProtocolEvidence = buildHTTPProtocolEvidence(action, result)
		return result, nil
	}
	if actionAuthOverride {
		authHeader = actionAuthHeader
		digestAuth = digestAuthConfig(action.Auth)
	}
	typedAuthApplied := false
	appliedTypedAuthHeader := authHeader
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
		typedAuthApplied = true
	}

	// Apply the already-projected authored headers after typed auth. This makes
	// the documented precedence explicit: typed settings, script defaults, then
	// action headers. The projection has already removed shadowed lower layers.
	authoredHeaderNames := headerListNameSet(effectiveHeaders)
	authoredHeaderNames = mergeHeaderNameSets(authoredHeaderNames, headerListNameSet(defaultHeaderList))
	authoredHeaderNames = mergeHeaderNameSets(authoredHeaderNames, headerListNameSet(action.HeaderList))
	deleteRequestHeaders(req, authoredHeaderNames)
	for _, header := range effectiveHeaders {
		addRequestHeader(req, header.Name, header.Value)
	}
	if strings.EqualFold(strings.TrimSpace(action.Type), "llm_request") && strings.TrimSpace(req.Header.Get("Content-Type")) == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if contentEncoding != "" && len(wireBody) > 0 {
		// The header names the compression replay applied, whatever the step
		// authored.
		deleteHeaderFold(req.Header, "Content-Encoding")
		req.Header.Set("Content-Encoding", contentEncoding)
	}
	mergeRequestCookieHeaders(req)
	req = h.runCorrelation.markCorrelationAuthorship(req)
	if err := h.runCorrelation.apply(req); err != nil {
		return nil, err
	}
	// Authored headers are authoritative over typed auth. Digest normally
	// starts without Authorization and retries a 401 challenge, but doing so
	// here would silently replace an authored value on the second request.
	_, authorizationAuthored := authoredHeaderNames["authorization"]
	if digestAuth != nil && (requestHeaderKeyPresent(req.Header, "Authorization") || authorizationAuthored) {
		digestAuth = nil
	}
	integratedAuth := h.authConfig
	if actionAuthOverride {
		integratedAuth = action.Auth
	}
	if integratedAuth != nil && IsIntegratedAuthType(integratedAuth.Type) && !authorizationAuthored &&
		(actionAuthOverride || authHostScopesAllow(h.authHosts, targetURL)) {
		if h.httpVersion == VersionHTTP3 {
			h3Receipt.refuse("integrated_auth")
			result.StatusCode = http.StatusBadRequest
			result.Duration = time.Since(result.StartTime)
			result.ErrorMessage = ErrHTTP3IntegratedAuth.Error()
			return result, nil
		}
		var integratedDigest *protocol.AuthConfig
		req, integratedDigest = applyIntegratedAuth(req, integratedAuth)
		if integratedDigest != nil {
			digestAuth = integratedDigest
		}
		appliedTypedAuthHeader = req.Header.Get("Authorization")
		typedAuthApplied = true
	}
	typedAuthApplied = typedAuthApplied && req.Header.Get("Authorization") == appliedTypedAuthHeader
	redactedAuthConfig := h.authConfig
	if actionAuthOverride {
		redactedAuthConfig = action.Auth
		if action.RedactedAuth != nil {
			redactedAuthConfig = action.RedactedAuth
		}
	}
	redactedAuthHeader := buildRedactedActionAuthHeader(redactedAuthConfig)
	if typedAuthApplied && h.retainAuthoredEvidence && h.authoredTypedAuthVisible(integratedAuth, actionAuthOverride, action) {
		// config.log.redact_run_evidence off: a Basic/Bearer header built from
		// script-literal credentials is what the script authored. The engine's
		// exact matcher (bare token, Basic composites) withholds the whole
		// header when it carries a platform-managed value.
		redactedAuthHeader = req.Header.Get("Authorization")
	}
	redactedRequestHeaders := redactedRequestHeadersForSnapshot(req.Header, action.RedactedHeaders, typedAuthApplied, redactedAuthHeader)
	// The same withholding reaches the replay HAR and correlation evidence,
	// which copy the wire request's headers (typedAuthWithholding).
	withheldAuth := typedAuthWithholding{}
	if typedAuthApplied && h.retainAuthoredEvidence && !h.unredactedDebugSnapshots {
		if applied := req.Header.Get("Authorization"); applied != "" && applied != redactedAuthHeader {
			withheldAuth.applied, withheldAuth.mask = applied, redactedAuthHeader
		}
	}
	// A Digest response is a keyed hash over the password that no exact
	// matcher can find. It is shown only when the credentials are provably
	// script literals (an action-level override names no secret reference and
	// the bound authored redactor leaves every half unchanged, which also
	// holds a script-level secret reference back): with the setting off or in
	// the unredacted debugger, at either level, as the script-level Basic
	// path does. Otherwise every surface shows "Digest [REDACTED]".
	digestVisible := h.typedAuthCredentialsProvablyAuthored(integratedAuth, actionAuthOverride, action) &&
		(h.unredactedDebugSnapshots || h.retainAuthoredEvidence)
	if digestAuth != nil && (h.unredactedDebugSnapshots || h.retainAuthoredEvidence) && !digestVisible {
		withheldAuth.digest = true
	}
	if withheldAuth.active() {
		req = req.WithContext(context.WithValue(req.Context(), typedAuthWithholdingKey{}, withheldAuth))
	}
	debugAuthorization := ""
	// User-authored traceparent always wins. When traceparent propagation is
	// enabled, continue the active OTel action/test context and fall back to a
	// synthetic header only when no active span exists.
	explicitCorrelationID := correlationIDFromHTTPHeader(req.Header)
	generatedTraceparent := ""
	traceSource := ""
	if strings.TrimSpace(req.Header.Get("Traceparent")) != "" {
		traceSource = protocol.TraceSourceAuthored
	}
	// A run that opted into trace context sends generated context to its
	// approved origins only, whatever the script's own traceparent setting.
	injectTraceparent := h.traceparentEnabled
	if h.runCorrelation.scopesTraceparent() {
		injectTraceparent = h.runCorrelation.approved(req.URL)
	}
	if injectTraceparent {
		if traceSource == "" && injectActiveTraceContext(req.Context(), req.Header) != "" {
			traceSource = protocol.TraceSourcePropagated
		}
		generatedTraceparent = ensureTraceparentHeader(req.Header, h.traceparentSampled)
		if traceSource == "" && generatedTraceparent != "" {
			traceSource = protocol.TraceSourceGenerated
		}
	}
	result.CorrelationID = explicitCorrelationID
	if result.CorrelationID == "" {
		result.CorrelationID = generatedTraceparent
	}
	// Record the context this request carries, separately from the correlation
	// ID, which a gateway request ID may later replace.
	result.TraceContext = protocol.NewSentTraceContext(req.Header.Get("Traceparent"), traceSource, true)
	var staleCacheEntry *httpCacheEntry
	cacheHit := false
	var resp *http.Response
	if h.cache != nil && method == http.MethodGet {
		if entry, fresh := h.cache.lookup(req, time.Now()); entry != nil {
			// "Check for newer versions on every visit" forces revalidation of
			// fresh entries: the stored page is only served after a 304.
			if fresh && !h.cacheCheckNewerVersions {
				resp = entry.response(req)
				cacheHit = true
				// A fresh hit sends nothing, so no server ever saw this context.
				if result.TraceContext != nil {
					result.TraceContext.Sent = false
				}
			} else {
				entry.addConditionalHeaders(req)
				staleCacheEntry = entry
			}
		}
	}
	redactedRequestHeaders = requestHeadersWithRedactedHeaderList(redactedRequestHeaders, action.RedactedHeaderList)
	redactedRequestHeaders = requestHeadersWithHostForSnapshot(req.Header, redactedRequestHeaders, req.Host, action.RedactedHeaders)

	// httptrace callbacks run on the transport's connection goroutines, so every
	// field they touch must be guarded. They write into traceMu-protected locals;
	// applyTraceTelemetry copies them into result on this goroutine before the
	// timings are read (previously the callbacks wrote result.* directly, racing
	// finalizeHTTPServerTelemetry on the error path under -race).
	var traceMu sync.Mutex
	var getConnStart, dnsStart, connStart, tlsStart time.Time
	// HTTP/3 attempt budget: QUIC attempts for every redirect hop the action
	// may follow, plus one quic-go retry for the whole action. auto+h3's TCP
	// attempts, fallbacks included, are not charged: the router falls back at
	// most once per hop.
	var h3Cancel context.CancelCauseFunc
	h3AttemptLimit := h.maxRedirects
	if action.MaxRedirects != nil {
		h3AttemptLimit = *action.MaxRedirects
	}
	h3AttemptLimit = max(h3AttemptLimit, 0) + 2
	// DNS, connect and TLS describe the same leg as TTFB, so server time =
	// TTFB - setup is that leg's server time. TTFB is the first response byte
	// of the first leg, measured from the action's start, so only setup that
	// happens before it counts: a redirect leg that dials a new connection
	// (http to https, an SSO host) comes after the first byte, and its setup
	// and server time fall in the time after TTFB, with the rest of the
	// chain. Overwriting the setup with a later leg's would subtract it from
	// the first leg's TTFB.
	var traceConnWaitTime, traceDNSTime, traceConnectTime, traceTLSTime, traceTTFB time.Duration
	// wroteHeaders records whether any hop's headers reached a connection, so a
	// request that failed before sending does not claim its trace was sent.
	wroteHeaders := false
	startTime := result.StartTime
	var netTrace *httpTraceCollector
	if h.captureNetworkTrace {
		netTrace = newHTTPTraceCollector()
	}
	trace := &httptrace.ClientTrace{
		GetConn: func(string) {
			traceMu.Lock()
			if traceTTFB == 0 && getConnStart.IsZero() {
				getConnStart = time.Now()
			}
			traceMu.Unlock()
			netTrace.onGetConn()
			if h3Receipt.onGetConn() > h3AttemptLimit && h3Cancel != nil {
				// One logical action gets the hops its redirects allow plus a
				// single library retry; more would multiply load on the target.
				h3Cancel(fmt.Errorf("%w (%d)", ErrHTTP3AttemptBudget, h3AttemptLimit))
			}
		},
		DNSStart: func(_ httptrace.DNSStartInfo) {
			h3Receipt.onDNSStart()
			traceMu.Lock()
			dnsStart = time.Now()
			traceMu.Unlock()
		},
		DNSDone: func(info httptrace.DNSDoneInfo) {
			traceMu.Lock()
			if traceTTFB == 0 {
				traceDNSTime = time.Since(dnsStart)
			}
			traceMu.Unlock()
			netTrace.onDNSDone(info)
		},
		ConnectStart: func(_, _ string) {
			h3Receipt.onConnectStart()
			traceMu.Lock()
			connStart = time.Now()
			traceMu.Unlock()
		},
		ConnectDone: func(netw, addr string, err error) {
			traceMu.Lock()
			if traceTTFB == 0 {
				traceConnectTime = time.Since(connStart)
			}
			traceMu.Unlock()
			netTrace.onConnectDone(netw, addr, err)
		},
		TLSHandshakeStart: func() { traceMu.Lock(); tlsStart = time.Now(); traceMu.Unlock() },
		TLSHandshakeDone: func(cs tls.ConnectionState, err error) {
			traceMu.Lock()
			if traceTTFB == 0 {
				traceTLSTime = time.Since(tlsStart)
			}
			traceMu.Unlock()
			netTrace.onTLSHandshakeDone(cs, err)
		},
		GotConn: func(info httptrace.GotConnInfo) {
			h3Receipt.onGotConn(info.Reused)
			traceMu.Lock()
			connectionReused = info.Reused
			if traceTTFB == 0 && !getConnStart.IsZero() {
				wait := time.Since(getConnStart)
				if !info.Reused {
					wait -= traceDNSTime + traceConnectTime + traceTLSTime
				}
				if wait >= 100*time.Microsecond {
					traceConnWaitTime = wait
				}
			}
			traceMu.Unlock()
			netTrace.onGotConn(info)
		},
		Wait100Continue: func() {
			netTrace.onWait100Continue()
		},
		Got100Continue: func() {
			netTrace.onGot100Continue()
		},
		WroteHeaders: func() {
			traceMu.Lock()
			wroteHeaders = true
			traceMu.Unlock()
			netTrace.onWroteHeaders()
		},
		WroteRequest: func(httptrace.WroteRequestInfo) {
			netTrace.onWait100ContinueDone()
		},
		GotFirstResponseByte: func() {
			netTrace.onWait100ContinueDone()
			traceMu.Lock()
			if traceTTFB == 0 {
				traceTTFB = time.Since(startTime)
			}
			traceMu.Unlock()
		},
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	if h3Receipt != nil {
		req = req.WithContext(h3transport.WithDialObserver(req.Context(), h3Receipt.onDial))
		if h3Receipt.upgrade {
			req = req.WithContext(context.WithValue(req.Context(), http3RouteObserverKey{}, http3RouteObserver(h3Receipt)))
		}
		var budgetCtx context.Context
		budgetCtx, h3Cancel = context.WithCancelCause(req.Context())
		defer h3Cancel(nil)
		req = req.WithContext(budgetCtx)
	}
	client := *h.client
	var harRecorder *replayHARTransport
	if h.captureReplayNetwork {
		recorder := newReplayHARTransport(client.Transport, h.replayHAR, h.captureNetworkTrace)
		// Only the action's own top-level request is script-authored; a
		// meta-refresh follow-up's target came from the server's page.
		recorder.scriptAction = !h.metaRefreshChild
		harRecorder = recorder
		client.Transport = recorder
		defer func() {
			if returned != nil {
				mainEntries := recorder.entries()
				if len(mainEntries) > 0 && returned.NetworkTrace != nil {
					if mainEntries[0].Trace != nil && returned.NetworkTrace.RequestCompression != "" && mainEntries[0].Trace.RequestCompression == "" {
						mainEntries[0].Trace.RequestCompression = returned.NetworkTrace.RequestCompression
					}
					lastIdx := len(mainEntries) - 1
					if mainEntries[lastIdx].Trace != nil && returned.NetworkTrace.CrossOriginRedirect {
						mainEntries[lastIdx].Trace.CrossOriginRedirect = true
						mainEntries[lastIdx].Trace.StrippedRedirectHeaders = append([]string(nil), returned.NetworkTrace.StrippedRedirectHeaders...)
					}
				}
				returned.NetworkEntries = append(mainEntries, returned.NetworkEntries...)
			}
		}()
	}
	if action.TimeoutMs > 0 {
		client.Timeout = time.Duration(action.TimeoutMs) * time.Millisecond
	} else if sseRequestedByParams(action.Params) || isLLMAction(action) {
		defaultStreamTimeout := defaultSSEStreamTimeout
		if isLLMAction(action) {
			defaultStreamTimeout = defaultLLMStreamTimeout
		}
		streamTimeout, err := protocol.BoundedMilliseconds(action.Params["stream_timeout_ms"], defaultStreamTimeout, MaxConfiguredTimeout)
		if err != nil {
			result.ErrorMessage = fmt.Sprintf("stream_timeout_ms %v", err)
			return result, nil
		}
		if streamTimeout > 0 {
			// readSSEResponse owns the authored collection window. The transport
			// timeout must not preempt that window; retain a small allowance for
			// response headers and orderly body shutdown.
			client.Timeout = streamTimeout + 5*time.Second
		} else {
			client.Timeout = 0
		}
	}
	if action.MaxRedirects != nil {
		client.CheckRedirect = nil
		applyRedirectPolicy(&client, *action.MaxRedirects)
	}
	baseCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !followableRedirectScheme(req.URL) {
			// A redirect to an app's private URI scheme, such as a native OAuth
			// callback (RFC 8252: com.example.app:/oauth/done?code=...), is handed
			// to the app by a real client, never fetched. The 3xx is the final
			// response, not a hop, so its Location stays available to extractors
			// instead of failing on an unsupported scheme.
			return http.ErrUseLastResponse
		}
		observeVerificationRedirect(ctx, req.Response, false)
		responseSet.addHop(req.Response)
		traceMu.Lock()
		redirectCount = len(via)
		if !redirectLegStart.IsZero() {
			redirectDuration += time.Since(redirectLegStart)
		}
		redirectLegStart = time.Now()
		traceMu.Unlock()
		if baseCheckRedirect != nil {
			if err := baseCheckRedirect(req, via); err != nil {
				return err
			}
		}
		netTrace.observeRedirect(req, via, client.Jar)
		return nil
	}
	// applyTraceTelemetry publishes the trace timings into result and returns the
	// connection/redirect counters, all under traceMu. Call it on this goroutine
	// before reading the timings.
	applyTraceTelemetry := func() (bool, int, time.Duration) {
		traceMu.Lock()
		result.ConnectionWaitTime = traceConnWaitTime
		result.DNSTime = traceDNSTime
		result.ConnectTime = traceConnectTime
		result.TLSTime = traceTLSTime
		result.TTFB = traceTTFB
		reused, rCount, rDur := connectionReused, redirectCount, redirectDuration
		traceMu.Unlock()
		if netTrace != nil {
			netTrace.observeExchange(req, resp, appliedCompression, 0, 0)
			result.NetworkTrace = netTrace.snapshot()
		}
		return reused, rCount, rDur
	}
	// markUnsentTraceContext clears Sent when a transport failure happened
	// before any request headers were written, such as a refused dial.
	// Nor was its body sent (http_body.v1).
	markUnsentTraceContext := func() {
		traceMu.Lock()
		wrote := wroteHeaders
		traceMu.Unlock()
		if !wrote {
			result.BytesSent = 0
			if result.TraceContext != nil {
				result.TraceContext.Sent = false
			}
		}
	}

	// From here the action dispatches its request or serves it from the
	// cache, and its body bytes on the wire are measured: a fresh cache hit
	// sends nothing.
	result.ByteEvidence = protocol.ByteEvidenceHTTPBody
	if requestBytes > 0 && !cacheHit {
		result.BytesSent = requestBytes
	}

	// From here a resource step's failure is the server's or the transport's,
	// which LoadRunner reports as a warning.
	resourceStepStarted = isResourceStep(action)
	// client.Do adds jar cookies to req.Header in place. Keep the headers the
	// script authored so a Digest retry, which clones the challenged request,
	// does not publish server-issued cookies as authored request evidence.
	var authoredRequestHeader http.Header
	authoredSnapshotHeaders := redactedRequestHeaders
	if !cacheHit {
		var err error
		authoredRequestHeader = req.Header.Clone()
		if harRecorder != nil {
			// net/http adds jar cookies after this point; record what the
			// script authored so the recorder can tell them apart.
			harRecorder.noteAuthoredRequest(req.Header)
		}
		resp, err = client.Do(req)

		if err != nil {
			result.Duration = time.Since(result.StartTime)
			reused, rCount, rDur := applyTraceTelemetry()
			markUnsentTraceContext()
			result.ServerTelemetry = finalizeHTTPServerTelemetry(result, requestBytes, 0, reused, rCount, rDur)
			if cause := context.Cause(req.Context()); errors.Is(cause, ErrHTTP3AttemptBudget) {
				err = cause
			}
			result.ErrorMessage = h.transportErrorMessage(err)
			result.HTTP3FailureCertainty = HTTP3FailureCertainty(err)
			h3Receipt.fail(err)
			result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, 0, nil, nil)
			h.attachCorrelationEvidence(result, action, req, targetURL, requestBody, resp, nil, false)
			return result, nil
		}
		if err := h.validateResponseVersion(resp); err != nil {
			_ = resp.Body.Close()
			result.Duration = time.Since(result.StartTime)
			reused, rCount, rDur := applyTraceTelemetry()
			result.ServerTelemetry = finalizeHTTPServerTelemetry(result, requestBytes, 0, reused, rCount, rDur)
			result.ErrorMessage = err.Error()
			result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, 0, nil, nil)
			h.attachCorrelationEvidence(result, action, req, targetURL, requestBody, resp, nil, false)
			return result, nil
		}
	}
	digestRetried := false
	if !cacheHit && digestAuth != nil {
		var retryErr error
		req, resp, digestRetried, retryErr = retryWithDigestAuthDelay(&client, req, resp, digestAuth, wireBody, h.authDelay)
		// retryWithDigestAuth returns the authenticated request even when its
		// transport fails. Redact that request before every error/version path;
		// waiting until the success-only accounting block below would copy the
		// raw Digest Authorization value into a failure snapshot.
		if digestRetried && req != nil && requestHeaderKeyPresent(req.Header, "Authorization") {
			digestSnapshotHeader := "Digest [REDACTED]"
			if !withheldAuth.digest && h.retainAuthoredEvidence {
				// digestVisible: the action's own credentials are provably
				// script literals — no secret reference in RedactedAuth, and no
				// platform-managed value the run's exact matcher knows (a
				// variable assigned from {{secret.*}}, a runtime-minted token).
				digestSnapshotHeader = req.Header.Get("Authorization")
			}
			if withheldAuth.digest && h.unredactedDebugSnapshots {
				debugAuthorization = digestSnapshotHeader
			}
			snapshotSource, snapshotHeaders := req.Header, action.RedactedHeaders
			if h.retainAuthoredEvidence && !h.unredactedDebugSnapshots {
				// With config.log.redact_run_evidence off the snapshot keeps
				// authored headers without the name mask, so it is built from
				// what the script authored before client.Do, not from the
				// retry's clone that carries jar cookies the server issued.
				snapshotSource, snapshotHeaders = authoredRequestHeader, authoredSnapshotHeaders
			}
			redactedRequestHeaders = redactedRequestHeadersForSnapshot(snapshotSource, snapshotHeaders, true, digestSnapshotHeader)
			redactedRequestHeaders = requestHeadersWithRedactedHeaderList(redactedRequestHeaders, action.RedactedHeaderList)
			redactedRequestHeaders = requestHeadersWithHostForSnapshot(snapshotSource, redactedRequestHeaders, req.Host, action.RedactedHeaders)
		}
		if retryErr != nil {
			result.Duration = time.Since(result.StartTime)
			reused, rCount, rDur := applyTraceTelemetry()
			result.ServerTelemetry = finalizeHTTPServerTelemetry(result, requestBytes, 0, reused, rCount, rDur)
			result.ErrorMessage = h.transportErrorMessage(retryErr)
			result.HTTP3FailureCertainty = HTTP3FailureCertainty(retryErr)
			h3Receipt.fail(retryErr)
			result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, 0, nil, nil)
			h.attachCorrelationEvidence(result, action, req, targetURL, requestBody, resp, nil, false)
			return result, nil
		}
		if err := h.validateResponseVersion(resp); err != nil {
			_ = resp.Body.Close()
			result.Duration = time.Since(result.StartTime)
			reused, rCount, rDur := applyTraceTelemetry()
			result.ServerTelemetry = finalizeHTTPServerTelemetry(result, requestBytes, 0, reused, rCount, rDur)
			result.ErrorMessage = err.Error()
			result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, 0, nil, nil)
			h.attachCorrelationEvidence(result, action, req, targetURL, requestBody, resp, nil, false)
			return result, nil
		}
		if digestRetried {
			// The challenged request may differ from the original after a
			// redirect (for example POST -> GET). Count the body actually
			// replayed for digest rather than charging the original body twice.
			if req != nil && req.ContentLength > 0 {
				result.BytesSent += req.ContentLength
			}
		}
	}
	if cacheHit {
		result.HTTPVersionSource = "cache"
	} else {
		result.HTTPVersionSource = "wire"
		switch {
		case resp.ProtoMajor == 1 && resp.ProtoMinor == 1:
			result.HTTPVersionNegotiated = VersionHTTP11
		case resp.ProtoMajor == 2 && resp.ProtoMinor == 0:
			result.HTTPVersionNegotiated = VersionHTTP2
		case resp.ProtoMajor == 3 && resp.ProtoMinor == 0:
			result.HTTPVersionNegotiated = VersionHTTP3
		}
		// Observation only: an advertisement never changes routing for this
		// policy; it tells the tester the target offers a protocol the run
		// is not exercising. HTTP/3 serves only https origins, so a cleartext
		// response's advertisement is not one this request could have used,
		// and an HTTP/3 response has already exercised it.
		result.HTTPAltSvcH3Advertised = resp.ProtoMajor != 3 && resp.Request != nil && resp.Request.URL != nil &&
			strings.EqualFold(resp.Request.URL.Scheme, "https") &&
			AltSvcAdvertisesH3(resp.Header.Values("Alt-Svc"))
	}
	if !cacheHit && staleCacheEntry != nil && resp != nil && resp.StatusCode == http.StatusNotModified {
		h.cache.refresh(req, staleCacheEntry, resp, time.Now())
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		resp = staleCacheEntry.response(req)
		cacheHit = true
	}

	buf := h.bufPool.get()
	buf.Reset()
	defer h.bufPool.put(buf)
	captureLease := processHTTPResponseCaptureBudget.lease()
	defer captureLease.release()

	result.RetryAfter = parseRetryAfterHeader(resp.Header, time.Now())
	bodyReadStart := time.Now()
	var (
		n             int64
		decodedBytes  int64
		bodyReadErr   error
		sseFirstEvent time.Duration
		sseEventCount int
		sseResult     sseReadResult
		llmObs        *llmStreamObserver
	)
	defer func() {
		if llmObs != nil {
			llmObs.close()
		}
	}()
	maxBody := httpMaxBodyBytes(action.Params)
	respContentType := resp.Header.Get("Content-Type")
	llmActive := isLLMAction(action)
	isNDJSON := shouldReadNDJSON(respContentType, action.Params)
	isEventStream := shouldReadSSE(respContentType, action.Params) || isNDJSON
	decoderLimit := maxBody
	if isEventStream && sseMaxBodyBytes(action.Params) < decoderLimit {
		decoderLimit = sseMaxBodyBytes(action.Params)
	}
	encodings := resp.Header.Values("Content-Encoding")
	if method == http.MethodHead || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		encodings = nil // These wire responses cannot carry representation bytes.
	}
	decoder, decodeErr := contentdecode.NewReader(ctx, resp.Body, encodings, contentdecode.DefaultLimits(decoderLimit))
	if decodeErr != nil {
		bodyReadErr = decodeErr
	} else if isEventStream && llmActive && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var err error
		sseResult, llmObs, err = readLLMStreamResponse(ctx, decoder, respContentType, action.Params, targetURL, result.StartTime, captureLease)
		_, writeErr := (&responseCaptureWriter{buffer: buf, lease: captureLease}).Write(sseResult.Body)
		sseFirstEvent = sseResult.FirstEvent
		sseEventCount = sseResult.EventCount
		bodyReadErr = err
		if bodyReadErr == nil {
			bodyReadErr = writeErr
		}
		decodedBytes = int64(buf.Len())
	} else if isEventStream {
		var err error
		if isNDJSON {
			sseResult, err = readNDJSONResponse(ctx, decoder, action.Params, result.StartTime, captureLease)
		} else {
			sseResult, err = readSSEResponse(ctx, decoder, action.Params, result.StartTime, captureLease)
		}
		_, writeErr := (&responseCaptureWriter{buffer: buf, lease: captureLease}).Write(sseResult.Body)
		sseFirstEvent = sseResult.FirstEvent
		sseEventCount = sseResult.EventCount
		bodyReadErr = err
		if bodyReadErr == nil {
			bodyReadErr = writeErr
		}
		decodedBytes = int64(buf.Len())
	} else if canStreamDiscardResponseBody(ctx, h, action, resp, cacheHit, isEventStream, llmActive, harRecorder != nil, responseSet != nil && responseSet.wantResources) {
		decodedBytes, bodyReadErr = copyResponse(io.Discard, decoder, h.receiveBufferBytes)
	} else {
		_, bodyReadErr = copyResponse(&responseCaptureWriter{buffer: buf, lease: captureLease}, decoder, h.receiveBufferBytes)
		decodedBytes = int64(buf.Len())
	}
	bodyReadDuration := time.Since(bodyReadStart)
	contentComplete, contentDecoded := false, false
	// The body as received, before content decoding; a response served from
	// the cache (fresh, or after a 304) received none (http_body.v1).
	receivedOnWire := func() int64 {
		if cacheHit {
			return 0
		}
		return n
	}
	if decoder != nil {
		n = decoder.EncodedBytes()
		contentComplete, contentDecoded = decoder.Complete(), decoder.Decoding()
		_ = decoder.Close()
	} else {
		_ = resp.Body.Close()
	}
	if netTrace != nil && !cacheHit {
		netTrace.setBodyBytes(n, decodedBytes)
	}
	if harRecorder != nil && !cacheHit && (contentDecoded || h.captureNetworkTrace) {
		harRecorder.decodedBody(resp, buf.Bytes(), bodyReadErr == nil && contentComplete)
	}
	if bodyReadErr == nil && !isEventStream && !contentComplete {
		bodyReadErr = &contentdecode.Error{Kind: contentdecode.Truncated}
	}
	defer func() {
		if !contentComplete && isEventStream && bodyReadErr == nil && result.Snapshot != nil && result.Snapshot.ResponseBody != "" && result.Snapshot.ResponseBodyState != "not_captured" && result.ProtocolEvidence["response_content_state"] == "collection_window" {
			result.Snapshot.ResponseBodyState = "partial"
		}
	}()
	contentState := "complete"
	if bodyReadErr != nil {
		contentState = "unavailable"
	} else if !contentComplete {
		contentState = "collection_window"
	}
	contentBasis := "identity"
	if contentDecoded {
		contentBasis = "decoded"
	}
	addResponseContentReceipt(result, contentState, contentBasis)
	if decoder != nil {
		if wait := decoder.AdmissionWait(); wait > 0 {
			// Queueing for decoder workspace on the generator is inside the
			// measured duration; record it so saturation is not read as latency.
			result.ProtocolEvidence["response_decoder_wait_ms"] = wait.Milliseconds()
		}
	}
	if cacheHit {
		result.ProtocolEvidence["response_content_source"] = "cache"
	} else {
		result.ProtocolEvidence["response_content_source"] = "wire"
	}
	if bodyReadErr != nil {
		buf.Reset()
		result.Duration = time.Since(result.StartTime)
		result.StatusCode = resp.StatusCode
		result.BytesReceived = receivedOnWire()
		reused, rCount, rDur := applyTraceTelemetry()
		result.ServerTelemetry = finalizeHTTPServerTelemetry(result, requestBytes, n, reused, rCount, rDur)
		if llmObs != nil {
			if result.ServerTelemetry == nil {
				result.ServerTelemetry = &protocol.ServerTelemetry{}
			}
			result.ServerTelemetry.LLM = finalizeStreamLLMDiagnostics(llmObs, sseResult, bodyReadErr, requestBody, resp.Header, resp.StatusCode, result.Duration, action.Params, result)
		}
		result.Success = false
		result.ErrorMessage = fixedResponseReadError(bodyReadErr)
		result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, resp.StatusCode, cloneHTTPHeaders(resp.Header), nil)
		result.Snapshot.ResponseBodyState = "not_captured"
		h.unavailableResponseContentEvidence(result, false)
		return result, nil
	}
	responseHeaders := cloneHTTPHeaders(resp.Header)
	responseView := *resp
	responseView.Header = resp.Header.Clone()
	if contentDecoded {
		responseHeaders = decodedResponseHeaders(responseHeaders)
		responseView.Header.Del("Content-Encoding")
		responseView.Header.Del("Content-Length")
		responseView.ContentLength = -1
	}

	if delay := h.streaming.responseDelay(resp, action, targetURL, n, bodyReadDuration); !isEventStream && delay > 0 {
		if err := h.streaming.wait(ctx, delay); err != nil {
			result.Duration = time.Since(result.StartTime)
			result.StatusCode = resp.StatusCode
			result.BytesReceived = receivedOnWire()
			reused, rCount, rDur := applyTraceTelemetry()
			result.ServerTelemetry = finalizeHTTPServerTelemetry(result, requestBytes, n, reused, rCount, rDur)
			result.ErrorMessage = err.Error()
			result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, resp.StatusCode, responseHeaders, nil)
			result.Snapshot.ResponseBodyState = "not_captured"
			h.unavailableResponseContentEvidence(result, false)
			return result, nil
		}
	}

	result.Duration = time.Since(result.StartTime)
	result.StatusCode = resp.StatusCode
	result.BytesReceived = receivedOnWire()
	reused, rCount, rDur := applyTraceTelemetry()
	result.ServerTelemetry = finalizeHTTPServerTelemetry(result, requestBytes, n, reused, rCount, rDur)
	if result.ServerTelemetry != nil {
		result.ServerTelemetry.FirstEventMs = durationToNonNegativeMilliseconds(sseFirstEvent)
		result.ServerTelemetry.EventCount = sseEventCount
	}
	result.Success = resp.StatusCode >= 200 && resp.StatusCode < 400
	if resp.StatusCode >= 400 && h.outcome.httpWarnings {
		result.Success = true
		addReplayWarning(result, "http_status_warning")
	}
	if bodyReadErr != nil {
		result.Success = false
		result.ErrorMessage = bodyReadErr.Error()
	}
	if llmObs != nil {
		if result.ServerTelemetry == nil {
			result.ServerTelemetry = &protocol.ServerTelemetry{}
		}
		result.ServerTelemetry.LLM = finalizeStreamLLMDiagnostics(llmObs, sseResult, nil, requestBody, resp.Header, resp.StatusCode, result.Duration, action.Params, result)
	} else if llmActive {
		if result.ServerTelemetry == nil {
			result.ServerTelemetry = &protocol.ServerTelemetry{}
		}
		result.ServerTelemetry.LLM = analyzeNonStreamingLLMResponse(resolveActionLLMDialect(action.Params, targetURL), requestBody, buf.Bytes(), resp.Header, resp.StatusCode, result.Duration, action.Params, result)
		if resp.StatusCode == http.StatusTooManyRequests {
			result.ServerTelemetry.ThrottledRequests++
		}
	}
	if llmObs != nil && resp.StatusCode == http.StatusTooManyRequests && result.ServerTelemetry != nil {
		result.ServerTelemetry.ThrottledRequests++
	}
	result.CorrelationID = explicitCorrelationID
	if result.CorrelationID == "" {
		result.CorrelationID = correlationIDFromHTTPHeader(resp.Header)
	}
	if result.CorrelationID == "" {
		result.CorrelationID = generatedTraceparent
	}
	rawResponseBody := buf.Bytes()
	respBody := rawResponseBody
	formattedBody, err := applyDataFormattingChain(respBody, h.dataFormattingAutoDetect, h.dataFormattingChain, maxBody)
	if err != nil {
		result.Duration = time.Since(result.StartTime)
		result.Success = false
		result.ErrorMessage = err.Error()
		result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, resp.StatusCode, responseHeaders, nil)
		result.Snapshot.ResponseBodyState = "not_captured"
		addResponseContentReceipt(result, "unavailable", contentBasis)
		h.unavailableResponseContentEvidence(result, false)
		return result, nil
	}
	if h.cache != nil && !cacheHit && contentComplete && !isEventStream {
		// "Cache URLs requiring content" restricts storage to content-bearing
		// (HTML) responses, matching the LR checkbox semantics.
		if !h.cacheContentURLsOnly || isContentBearingResponse(resp.Header) {
			h.cache.store(req, &responseView, rawResponseBody, time.Now())
		}
	}
	respBody = formattedBody
	if contentComplete {
		if refreshed, ok := h.followMetaRefresh(ctx, action, req, resp, respBody, result); ok {
			return refreshed, nil
		}
	}
	if !result.Success && bodyReadErr == nil && result.ErrorMessage == "" && responseStatusExplicitlyAccepted(action.Assertions, result) {
		result.Success = true
	}
	// Snapshot the response/transport outcome before extractors, content checks,
	// and non-status assertions can change the overall action outcome.
	if contentComplete {
		h.attachCorrelationEvidence(result, action, req, targetURL, requestBody, resp, respBody, result.Success)
	} else {
		h.unavailableResponseContentEvidence(result, result.Success)
	}
	extractorWork := newExtractorInputWorkBudget(resp.Header, respBody)
	surfaces := responseSurfaces{headers: resp.Header, body: respBody, status: resp.StatusCode}
	if resp.Request != nil && resp.Request.URL != nil {
		surfaces.url = resp.Request.URL.String()
	}
	// Extractors scoped to resources wait until the page's resources are
	// fetched; every other extractor runs now, before assertions.
	resourcesPlanned := responseSet != nil && responseSet.wantResources && h.pageResourcesPlanned(action, resp, respBody, contentComplete)
	var deferredExtractors []protocol.Extractor
	for _, ext := range action.Extractors {
		if err := extractorWork.charge(ext); err != nil {
			result.Success = false
			result.Extractions = nil
			result.ExtractionsIncomplete = true
			result.ErrorMessage = fmt.Sprintf("extractor %q input rejected: %v", ext.Name, err)
			deferredExtractors = nil
			break
		}
		if resourcesPlanned && ext.Scope != nil && scopeIncludes(ext.Scope.Resources) {
			deferredExtractors = append(deferredExtractors, ext)
			continue
		}
		candidates := scopedCandidates(ext, surfaces, responseSet)
		if err := chargeCandidates(extractorWork, ext, candidates); err != nil {
			result.Success = false
			result.Extractions = nil
			result.ExtractionsIncomplete = true
			result.ErrorMessage = fmt.Sprintf("extractor %q input rejected: %v", ext.Name, err)
			deferredExtractors = nil
			break
		}
		if applyHTTPExtractor(result, ext, candidates) {
			// Extraction stopped: the deferred extractors do not run either.
			deferredExtractors = nil
			break
		}
	}

	responseBodyText := ""
	responseBodyTextLoaded := false
	loadResponseBodyText := func() string {
		if !responseBodyTextLoaded {
			responseBodyText = string(respBody)
			responseBodyTextLoaded = true
		}
		return responseBodyText
	}
	// The final page owns assertions, but latency covers the complete refresh chain.
	if state, ok := ctx.Value(metaRefreshContextKey{}).(*metaRefreshState); ok {
		result.Duration = time.Since(state.start)
	}
	assertionWork := newAssertionInputWorkBudget(resp.Header, respBody)
	assertionWork.requestBytes = int64(len(requestBody))
	for index, assertion := range action.Assertions {
		if assertion.LegacyHTMLCheck && !h.outcome.legacyChecks {
			continue
		}
		if err := assertionWork.charge(assertion); err != nil {
			result.Success = false
			result.ErrorMessage = fmt.Sprintf("assertion[%d] %q input rejected: %v", index, assertion.Type, err)
			break
		}
		bodyText := ""
		if assertionNeedsResponseBody(assertion) && assertion.Type != "aura_actions_success" {
			bodyText = loadResponseBodyText()
		}
		var assertionErr error
		if assertion.Type == "aura_actions_success" {
			assertionErr = evaluateAuraAssertion(assertion, h.outcome.acceptRecordedAura, result, requestBody, respBody)
		} else {
			assertionErr = evaluateResponseAssertion(assertion, result, resp.Header, bodyText)
		}
		if err := assertionErr; err != nil {
			result.Success = false
			result.ErrorMessage = err.Error()
			break
		}
	}
	if result.Success && len(h.contentChecks) > 0 {
		if err := evaluateContentChecksLimited(h.contentChecks, result, loadResponseBodyText(), h.contentCheckErrorLimit); err != nil {
			result.Success = false
			result.ErrorMessage = err.Error()
		}
	}
	if !result.Success || action.CaptureMessageDetail {
		result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, resp.StatusCode, responseHeaders, respBody)
	}
	if !result.Success || !action.DiscardResponseBodyOnSuccess {
		result.ResponseBody = string(respBody)
	}

	// Browser-emulation resource download + prefetch simulation: fetch the
	// page's embedded resources after the main sample. Gated on the transport
	// outcome (not result.Success, which extractors/assertions may have
	// flipped) — a real browser fetches resources for any rendered page.
	observeVerification(ctx, resp.Header, respBody, false, contentComplete)
	h.page.observeMainDocument(action, resp, respBody, contentComplete)
	var resourceEvidence *resourceCapture
	resourceCtx := ctx
	if action.CaptureResourceDetails {
		resourceEvidence = newResourceCapture(action.MessageDetailMaxItemBytes)
		resourceEvidence.unredacted = h.unredactedDebugSnapshots
		defer resourceEvidence.lease.release()
		resourceCtx = context.WithValue(ctx, resourceCaptureKey{}, resourceEvidence)
	}
	if resourcesPlanned {
		resourceCtx = context.WithValue(resourceCtx, responseSetKey{}, responseSet)
	}
	explicit, _ := ParseExplicitResources(action.Params)
	fetcher := h.resources
	if fetcher == nil && len(explicit) > 0 {
		fetcher = &resourceFetcher{h: h}
	}
	if fetcher != nil && contentComplete && resp.StatusCode >= 200 && resp.StatusCode < 400 {
		finalURL := req.URL
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL
		}
		var pageBody []byte
		if h.shouldParseHTML(resp.Header) && stepHTMLMode(action) {
			pageBody = respBody
		}
		if len(explicit) > 0 || len(pageBody) > 0 {
			fetcher.fetchPageResources(resourceCtx, finalURL, pageBody, result, req.Header, explicit...)
			for _, warning := range result.WarningCodes {
				resourceTimeoutWarned = resourceTimeoutWarned || warning == "resource_timeout_warning"
			}
			if callerCtx.Err() != nil {
				result.Success = false
				result.ErrorMessage = callerCtx.Err().Error()
			}
			result.Duration = time.Since(result.StartTime)
		}
	}

	for _, ext := range deferredExtractors {
		candidates := scopedCandidates(ext, surfaces, responseSet)
		if err := chargeCandidates(extractorWork, ext, candidates); err != nil {
			result.Success = false
			result.Extractions = nil
			result.ExtractionsIncomplete = true
			result.ErrorMessage = fmt.Sprintf("extractor %q input rejected: %v", ext.Name, err)
			break
		}
		if applyHTTPExtractor(result, ext, candidates) {
			break
		}
	}

	if err := verification.err(); err != nil {
		result.Success = false
		result.ErrorMessage = err.Error()
		if result.Snapshot == nil {
			result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, resp.StatusCode, responseHeaders, respBody)
		}
	}

	if resourceEvidence != nil && (action.CaptureMessageDetail || !result.Success) {
		if result.Snapshot == nil {
			result.Snapshot = h.buildHTTPSnapshotWithheld(debugAuthorization, method, targetURL, req.Header, req.Host, requestBody, action.RedactedTarget, redactedRequestHeaders, redactedRequestBody, resp.StatusCode, responseHeaders, respBody)
		}
		resourceEvidence.attach(result.Snapshot)
	}

	return result, nil
}

func validateHTTPActionBounds(action *protocol.Action) error {
	if action == nil {
		return fmt.Errorf("http action is required")
	}
	if err := action.HTTPVersion.Validate(); err != nil {
		return err
	}
	if err := ValidateMethod(ResolveMethod(action.Method, action.Type)); err != nil {
		return err
	}
	if err := ValidateTimeoutMS(action.TimeoutMs); err != nil {
		return err
	}
	if err := ValidateMaxRedirects(action.MaxRedirects); err != nil {
		return err
	}
	if len(action.Extractors) > maxHTTPActionExtractors {
		return fmt.Errorf("http extractors must not exceed %d", maxHTTPActionExtractors)
	}
	for index, extractor := range action.Extractors {
		if err := validateExtractorExpressionSize(extractor.Expression); err != nil {
			return fmt.Errorf("http extractors[%d] %q: %w", index, extractor.Name, err)
		}
	}
	if err := ValidateAssertions(action.Assertions); err != nil {
		return err
	}
	if _, err := ParseExplicitResources(action.Params); err != nil {
		return err
	}
	if action.Params != nil {
		if raw, present := action.Params["stream_timeout_ms"]; present {
			if _, err := protocol.BoundedMilliseconds(raw, defaultSSEStreamTimeout, MaxConfiguredTimeout); err != nil {
				return fmt.Errorf("http stream_timeout_ms %w", err)
			}
		}
	}
	return nil
}

func storeHTTPExtraction(result *protocol.Result, extractor protocol.Extractor, key, value string) bool {
	if err := protocol.StoreExtraction(result, key, value); err != nil {
		result.Success = false
		result.Extractions = nil
		result.ExtractionsIncomplete = true
		result.ErrorMessage = fmt.Sprintf("extractor %q output rejected: %v", extractor.Name, err)
		return false
	}
	return true
}

func actionHTTPMethod(action *protocol.Action) string {
	if action == nil {
		return http.MethodGet
	}
	return ResolveMethod(action.Method, action.Type)
}

// defaultHTTPMaxBodyBytes bounds the buffered+decoded response body when the
// caller does not specify max_body_bytes. hardHTTPMaxBodyBytes is deliberately
// not script-controlled: one action must never turn response buffering into an
// unbounded allocation on every VUser. Authors may select a smaller capture
// limit; zero, negative, or oversized values resolve to the hard ceiling.
const (
	defaultHTTPMaxBodyBytes int64 = 64 << 20 // 64 MiB
	hardHTTPMaxBodyBytes    int64 = 64 << 20 // 64 MiB
)

func httpMaxBodyBytes(params map[string]any) int64 {
	if params != nil {
		if _, ok := params["max_body_bytes"]; ok {
			requested := int64(sseParamInt(params, "max_body_bytes", 0))
			if requested > 0 && requested < hardHTTPMaxBodyBytes {
				return requested
			}
			return hardHTTPMaxBodyBytes
		}
	}
	return defaultHTTPMaxBodyBytes
}

// readAllLimited reads all of r, rejecting payloads larger than maxBytes.
// Internal callers must pass the already-normalized, positive operator cap.
func readAllLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	return readAllLimitedWithLease(r, maxBytes, nil)
}

func readAllLimitedWithLease(r io.Reader, maxBytes int64, lease *responseCaptureLease) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = hardHTTPMaxBodyBytes
	}
	var buffer bytes.Buffer
	_, err := io.Copy(&responseCaptureWriter{buffer: &buffer, lease: lease}, io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	data := buffer.Bytes()
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("decoded response body exceeded %d-byte limit", maxBytes)
	}
	return data, nil
}

func decodeHTTPResponseContent(body []byte, headers http.Header, snapshotHeaders map[string]string, maxBytes int64, leases ...*responseCaptureLease) ([]byte, map[string]string, error) {
	return decodeHTTPResponseContentContext(context.Background(), body, headers, snapshotHeaders, maxBytes, leases...)
}
func decodeHTTPResponseContentContext(ctx context.Context, body []byte, headers http.Header, snapshotHeaders map[string]string, maxBytes int64, leases ...*responseCaptureLease) ([]byte, map[string]string, error) {
	decoded, err := contentdecode.Decode(ctx, body, headers.Values("Content-Encoding"), contentdecode.DefaultLimits(maxBytes))
	if err != nil {
		return nil, snapshotHeaders, err
	}
	if len(leases) > 0 && !leases[0].reserve(int64(len(decoded))) {
		return nil, snapshotHeaders, leases[0].exhaustedError()
	}
	for _, encoding := range responseContentEncodings(headers) {
		if encoding != "identity" {
			return decoded, decodedResponseHeaders(snapshotHeaders), nil
		}
	}
	return decoded, snapshotHeaders, nil
}

func responseContentEncodings(headers http.Header) []string {
	var encodings []string
	for _, value := range headers.Values("Content-Encoding") {
		for _, part := range strings.Split(value, ",") {
			encodings = append(encodings, strings.ToLower(strings.TrimSpace(part)))
		}
	}
	return encodings
}

func decodedResponseHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	decoded := cloneStringMap(headers)
	for key := range decoded {
		if strings.EqualFold(key, "Content-Encoding") || strings.EqualFold(key, "Content-Length") {
			delete(decoded, key)
		}
	}
	if len(decoded) == 0 {
		return nil
	}
	return decoded
}

func ensureTraceparentHeader(headers http.Header, sampled bool) string {
	if headers == nil {
		return ""
	}
	if existing := strings.TrimSpace(headers.Get("Traceparent")); existing != "" {
		return existing
	}
	traceparent := newTraceparent(sampled)
	headers.Set("Traceparent", traceparent)
	return traceparent
}

func injectActiveTraceContext(ctx context.Context, headers http.Header) string {
	if headers == nil {
		return ""
	}
	if existing := strings.TrimSpace(headers.Get("Traceparent")); existing != "" {
		return existing
	}
	spanContext := trace.SpanContextFromContext(ctx)
	if !spanContext.IsValid() {
		return ""
	}
	if !trace.SpanFromContext(ctx).IsRecording() {
		// A non-recording context, such as an unexported transaction root or an
		// unsampled span, is continued with a fresh span ID per request so two
		// requests never claim the same parent span.
		ctx = trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    spanContext.TraceID(),
			SpanID:     newSpanID(),
			TraceFlags: spanContext.TraceFlags(),
			TraceState: spanContext.TraceState(),
			Remote:     spanContext.IsRemote(),
		}))
	}
	carrier := propagation.HeaderCarrier(headers)
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	if injected := strings.TrimSpace(headers.Get("Traceparent")); injected != "" {
		return injected
	}
	// Embedders may install a tracer provider but leave the global propagator at
	// its default no-op. W3C propagation is APEX Load's explicit contract.
	propagation.TraceContext{}.Inject(ctx, carrier)
	return strings.TrimSpace(headers.Get("Traceparent"))
}

func (h *HTTP) OAuthHTTPClient() *http.Client {
	if h == nil || h.oauthClient == nil {
		return nil
	}
	client := *h.oauthClient
	return &client
}

func (h *HTTP) EffectiveDefaultHeaders(action *protocol.Action) (map[string]string, protocol.HeaderList) {
	if h == nil {
		if action == nil || !action.ResolvedDefaultHeaders {
			return nil, nil
		}
		return action.DefaultHeaders, action.DefaultHeaderList
	}
	defaultHeaders := h.defaultHeaders
	defaultHeaderList := h.defaultHeaderList
	if action != nil && action.ResolvedDefaultHeaders {
		defaultHeaders = mergeDefaultHeaders(h.typedDefaultHeaders, action.DefaultHeaders)
		defaultHeaderList = action.DefaultHeaderList
	}
	return defaultHeaders, defaultHeaderList
}

func newSpanID() trace.SpanID {
	var spanID trace.SpanID
	if _, err := rand.Read(spanID[:]); err != nil || !spanID.IsValid() {
		spanID[len(spanID)-1] = 1
	}
	return spanID
}

func newTraceparent(sampled bool) string {
	traceID := make([]byte, 16)
	if _, err := rand.Read(traceID); err != nil || bytes.Equal(traceID, make([]byte, len(traceID))) {
		traceID[len(traceID)-1] = 1
	}
	spanID := make([]byte, 8)
	if _, err := rand.Read(spanID); err != nil || bytes.Equal(spanID, make([]byte, len(spanID))) {
		spanID[len(spanID)-1] = 1
	}
	flags := "00"
	if sampled {
		flags = "01"
	}
	return "00-" + hex.EncodeToString(traceID) + "-" + hex.EncodeToString(spanID) + "-" + flags
}

func setRequestHeader(req *http.Request, key string, value string) {
	if strings.EqualFold(strings.TrimSpace(key), "Host") {
		req.Host = strings.TrimSpace(value)
		return
	}
	req.Header.Set(key, value)
}

func addRequestHeader(req *http.Request, key string, value string) {
	if strings.EqualFold(strings.TrimSpace(key), "Host") {
		req.Host = strings.TrimSpace(value)
		return
	}
	req.Header.Add(key, value)
}

// mergeRequestCookieHeaders preserves every validated authored Cookie
// occurrence while presenting the single RFC 6265 field expected by
// Request.AddCookie. Without this boundary merge, a configured cookie jar
// appends to Header.Get("Cookie") and silently discards later occurrences.
func mergeRequestCookieHeaders(req *http.Request) {
	values := req.Header.Values("Cookie")
	if len(values) <= 1 {
		return
	}
	req.Header.Set("Cookie", strings.Join(values, "; "))
}

func headerListNameSet(headers protocol.HeaderList) map[string]struct{} {
	if len(headers) == 0 {
		return nil
	}
	names := make(map[string]struct{}, len(headers))
	for _, header := range headers {
		name := strings.ToLower(strings.TrimSpace(header.Name))
		if name != "" {
			names[name] = struct{}{}
		}
	}
	return names
}

func mergeHeaderNameSets(destination, source map[string]struct{}) map[string]struct{} {
	if len(source) == 0 {
		return destination
	}
	if destination == nil {
		destination = make(map[string]struct{}, len(source))
	}
	for name := range source {
		destination[name] = struct{}{}
	}
	return destination
}

func deleteRequestHeaders(req *http.Request, names map[string]struct{}) {
	for name := range names {
		if name == "host" {
			req.Host = ""
			continue
		}
		req.Header.Del(name)
	}
}

func (h *HTTP) Teardown(ctx context.Context) error {
	h.teardownWebSockets(ctx)
	if h.cache != nil {
		h.cache.clear()
	}
	if h.client != nil {
		if jar, ok := h.client.Jar.(*boundedCookieJar); ok {
			_ = jar.clear()
		}
	}
	if h.connections != nil {
		h.connections.closeIdle()
	} else if h.transport != nil {
		h.transport.CloseIdleConnections()
	}
	if h.oauthTransport != nil && h.oauthTransport != h.transport {
		h.oauthTransport.CloseIdleConnections()
	}
	if h.http3 != nil {
		// VUser stop: H3_NO_ERROR on every connection, then release the
		// sockets, inside the bounded teardown window.
		_ = h.http3.Close()
	}
	return nil
}

// CloseIdleConnections implements protocol.ConnectionController. It affects
// only currently-idle pooled connections and leaves active requests alone.
func (h *HTTP) CloseIdleConnections(_ context.Context) error {
	if h.connections != nil {
		h.connections.closeIdle()
	} else if h.transport != nil {
		h.transport.CloseIdleConnections()
	}
	if h.oauthTransport != nil && h.oauthTransport != h.transport {
		h.oauthTransport.CloseIdleConnections()
	}
	if h.http3 != nil {
		h.http3.CloseIdleConnections()
	}
	return nil
}

func (h *HTTP) HealthCheck(ctx context.Context) error {
	if h.baseURL == "" {
		return fmt.Errorf("no base_url configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, h.baseURL, nil)
	if err != nil {
		return err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		switch h.httpVersion {
		case VersionHTTP2:
			return fmt.Errorf("%w: transport request failed", ErrHTTP2Required)
		case VersionHTTP3:
			return fmt.Errorf("%w: transport request failed", ErrHTTP3Required)
		}
		return err
	}
	resp.Body.Close()
	return h.validateResponseVersion(resp)
}

func (h *HTTP) transportErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if h != nil && h.unredactedDebugSnapshots {
		return err.Error()
	}
	if h != nil && h.httpVersion == VersionHTTP2 {
		return ErrHTTP2Required.Error() + ": transport request failed"
	}
	if h != nil && h.httpVersion == VersionHTTP3 {
		// Name the certainty and the cause, never the URL: possibly_sent tells
		// the tester the target may have processed the request, and the cause
		// says why HTTP/3 could not be used (a proxy route, a redirect to
		// http://, a refused handshake).
		cause := err
		var urlError *url.Error
		if errors.As(err, &urlError) && urlError.Err != nil {
			cause = urlError.Err
		}
		return ErrHTTP3Required.Error() + ": " + cause.Error()
	}
	var h3Err *h3transport.Error
	if h != nil && h.httpVersion == VersionAutoH3 && errors.As(err, &h3Err) {
		// The router fails an upgraded request only when falling back could
		// repeat it; the certainty says whether the target may have seen it.
		return "auto+h3 HTTP/3 attempt failed: " + h3Err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		// Depending on scheduler timing, net/http may wrap a client timeout as
		// either "Client.Timeout exceeded" or the bare context deadline error.
		// Keep the public diagnostic stable (and URL-free) in both cases.
		return "request timeout: context deadline exceeded"
	}
	var urlError *url.Error
	if errors.As(err, &urlError) && urlError.Err != nil {
		// url.Error.Error quotes the complete request URL. Retain its useful
		// underlying cause (including target-policy host diagnostics) without
		// disclosing userinfo, query values, or fragments.
		return urlError.Err.Error()
	}
	return err.Error()
}

func (h *HTTP) validateResponseVersion(resp *http.Response) error {
	if h == nil || resp == nil {
		return nil
	}
	switch {
	case h.httpVersion == VersionHTTP2 && resp.ProtoMajor != 2:
		return fmt.Errorf("%w: transport negotiated %s", ErrHTTP2Required, resp.Proto)
	case h.httpVersion == VersionHTTP3 && resp.ProtoMajor != 3:
		return fmt.Errorf("%w: transport negotiated %s", ErrHTTP3Required, resp.Proto)
	}
	return nil
}

func (h *HTTP) resolveURL(target string) string {
	return ResolveURL(h.baseURL, target)
}

func ResolveURL(baseURL string, target string) string {
	return httpcontract.ResolveURL(baseURL, target)
}

func NormalizeURLTarget(target string) string {
	return httpcontract.NormalizeURLTarget(target)
}

func TrimLeadingTemplateBaseURL(target string) string {
	return httpcontract.TrimLeadingTemplateBaseURL(target)
}

// parseTLSVersion converts a human-readable TLS version string to the crypto/tls constant.
func parseTLSVersion(v string) (uint16, error) {
	switch v {
	case "1.0":
		return tls.VersionTLS10, nil
	case "1.1":
		return tls.VersionTLS11, nil
	case "1.2":
		return tls.VersionTLS12, nil
	case "1.3":
		return tls.VersionTLS13, nil
	default:
		return 0, fmt.Errorf("unknown TLS version: %s", v)
	}
}

func classifyHTTPDependencyTarget(targetURL string) string {
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

func correlationIDFromHeaders(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	canonical := make(http.Header, len(headers))
	for key, value := range headers {
		canonical.Set(key, value)
	}
	return correlationIDFromHTTPHeader(canonical)
}

func correlationIDFromHTTPHeader(headers http.Header) string {
	for _, key := range []string{"X-Correlation-Id", "X-Request-Id", "Apim-Request-Id", "X-Ms-Client-Request-Id", "Traceparent", "X-Amzn-Trace-Id", "Correlation-Id", "Request-Id"} {
		if value := strings.TrimSpace(headers.Get(key)); value != "" {
			return value
		}
	}
	return ""
}

func (h *HTTP) buildHTTPSnapshot(method string, targetURL string, requestHeaders http.Header, requestHost string, requestBody []byte, redactedTarget string, redactedHeaders map[string]string, redactedBody []byte, responseStatus int, responseHeaders map[string]string, responseBody []byte) *protocol.ErrorSnapshot {
	return h.buildHTTPSnapshotWithheld("", method, targetURL, requestHeaders, requestHost, requestBody, redactedTarget, redactedHeaders, redactedBody, responseStatus, responseHeaders, responseBody)
}

// buildHTTPSnapshotWithheld is buildHTTPSnapshot for a request whose typed
// Authorization the unredacted debugger must still withhold (a Digest response
// over a password that is not provably a script literal): debugAuthorization,
// when set, replaces the raw Authorization in the debug snapshot.
func (h *HTTP) buildHTTPSnapshotWithheld(debugAuthorization string, method string, targetURL string, requestHeaders http.Header, requestHost string, requestBody []byte, redactedTarget string, redactedHeaders map[string]string, redactedBody []byte, responseStatus int, responseHeaders map[string]string, responseBody []byte) *protocol.ErrorSnapshot {
	snapshot := buildHTTPSnapshot(method, targetURL, requestHeaders, requestBody, redactedTarget, redactedHeaders, redactedBody, responseStatus, responseHeaders, responseBody)
	if h != nil && h.unredactedDebugSnapshots {
		snapshot.RequestURL = targetURL
		snapshot.RequestHeaders = cloneHTTPHeaders(requestHeaders)
		if debugAuthorization != "" {
			for key := range snapshot.RequestHeaders {
				if strings.EqualFold(key, "Authorization") {
					snapshot.RequestHeaders[key] = debugAuthorization
				}
			}
		}
		if requestHost != "" {
			if snapshot.RequestHeaders == nil {
				snapshot.RequestHeaders = map[string]string{}
			}
			snapshot.RequestHeaders["Host"] = requestHost
		}
		snapshot.RequestBody = string(requestBody)
		snapshot.ResponseHeaders = cloneStringMap(responseHeaders)
		return snapshot
	}
	if h != nil && h.retainAuthoredEvidence {
		// The request headers are what the script authored. With
		// config.log.redact_run_evidence off they are not masked by NAME here;
		// platform-managed values are already [REDACTED] in redactedHeaders, and
		// the engine's exact runtime matcher withholds any other spelling of
		// them before publication. Response headers keep the name masking.
		headers := cloneHTTPHeaders(requestHeaders)
		if len(redactedHeaders) > 0 {
			headers = cloneStringMap(redactedHeaders)
		}
		snapshot.RequestHeaders = headers
	}
	return snapshot
}

func buildHTTPSnapshot(method string, targetURL string, requestHeaders http.Header, requestBody []byte, redactedTarget string, redactedHeaders map[string]string, redactedBody []byte, responseStatus int, responseHeaders map[string]string, responseBody []byte) *protocol.ErrorSnapshot {
	requestURL := snapshotRequestURL(targetURL, redactedTarget)
	headers := cloneHTTPHeaders(requestHeaders)
	if len(redactedHeaders) > 0 {
		headers = cloneStringMap(redactedHeaders)
	}
	// Redacted* fields are a fidelity aid, not the disclosure boundary. Direct
	// protocol callers and early request-construction failures may not have
	// supplied them, while default/authored credential headers are already
	// present on the request. Protect every credential-classified header here so
	// no failure path can publish the raw value in an ErrorSnapshot.
	headers = redactSnapshotCredentialHeaders(headers)
	body := string(requestBody)
	if len(redactedBody) > 0 {
		body = string(redactedBody)
	}
	responseBodyState := "captured"
	if responseStatus == 0 {
		responseBodyState = "not_captured"
	} else if len(responseBody) == 0 {
		responseBodyState = "empty"
	}
	return &protocol.ErrorSnapshot{
		ResponseBodyState: responseBodyState,
		RequestMethod:     method,
		RequestURL:        requestURL,
		RequestHeaders:    headers,
		RequestBody:       body,
		ResponseStatus:    responseStatus,
		ResponseHeaders:   redactSnapshotCredentialHeaders(responseHeaders),
		ResponseBody:      string(responseBody),
	}
}

func redactSnapshotCredentialHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	out := cloneStringMap(headers)
	for name, value := range out {
		if !credential.SensitiveHeader(name) {
			continue
		}
		// Preserve an already-safe projection such as "Basic [REDACTED]" so
		// diagnostics retain the auth scheme without weakening the boundary.
		if strings.Contains(value, credential.Redacted) {
			continue
		}
		if _, safeReference := credential.ParseReference(value); safeReference {
			continue
		}
		out[name] = credential.Redacted
	}
	return out
}

func snapshotRequestURL(targetURL, redactedTarget string) string {
	redacted := strings.TrimSpace(redactedTarget)
	if redacted == "" {
		return targetURL
	}
	if strings.Contains(redacted, "{{") && strings.Contains(redacted, "}}") {
		return targetURL
	}
	return NormalizeURLTarget(redacted)
}

func cloneHTTPHeaders(headers http.Header) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(headers))
	for key, values := range headers {
		if len(values) == 0 {
			continue
		}
		// Preserve occurrence boundaries. Comma folding changes the value of
		// non-list headers (and Set-Cookie in particular) and prevents correlation
		// diagnosis from matching an ordinal extractor against replay evidence.
		cloned[key] = strings.Join(values, "\n")
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

// attachCorrelationEvidence exposes one raw HTTP exchange only to the replay
// engine's pre-scrub observer. Load runs never allocate this side channel. The
// response body passed here is the decoded/formatted body used by extractors;
// repeated header occurrences remain newline-delimited instead of comma-folded.
func (h *HTTP) attachCorrelationEvidence(result *protocol.Result, action *protocol.Action, request *http.Request, fallbackURL string, fallbackBody []byte, response *http.Response, responseBody []byte, responseSuccess bool) {
	if h == nil || !h.captureCorrelationEvidence || result == nil {
		return
	}
	// response.Request is the final redirect-hop request. Repair locations must
	// instead describe the initial request represented by this editable action;
	// otherwise a POST that follows a redirect appears as the final GET and loses
	// the stale URL/body that the user can actually fix.
	wireRequest := request
	requestURL := fallbackURL
	if wireRequest != nil && wireRequest.URL != nil {
		requestURL = wireRequest.URL.String()
	}
	// A transformed body that carries a platform value keeps the redacted
	// authored body here too (transformedBodyWithholding).
	fallbackBody = withheldRequestBody(wireRequest, fallbackBody)
	if !httpCorrelationEvidenceFitsCaptureLimit(requestURL, fallbackBody, wireRequest, responseBody, response) {
		result.CorrelationEvidence = protocol.UnavailableCorrelationEvidence(protocol.CorrelationEvidenceTooLargeReason)
		return
	}
	responseOutcome := responseSuccess
	var responseHeaders map[string]string
	responseStatus := 0
	if response != nil {
		responseHeaders = cloneHTTPHeaders(response.Header)
		responseStatus = response.StatusCode
	}
	result.CorrelationEvidence = &protocol.CorrelationEvidence{
		RequestURL:             requestURL,
		RequestBody:            string(fallbackBody),
		RequestBodyTransformed: requestBodyTransformed(action) || (action != nil && bodyencoding.IsCEscaped(action.BodyEncoding)),
		RequestHeaders:         correlationEvidenceRequestHeaders(wireRequest),
		ResponseBody:           string(responseBody),
		ResponseHeaders:        responseHeaders,
		ResponseStatus:         responseStatus,
		ResponseSuccess:        &responseOutcome,
	}
}

func httpCorrelationEvidenceFitsCaptureLimit(requestURL string, requestBody []byte, request *http.Request, responseBody []byte, response *http.Response) bool {
	remaining := protocol.MaxCorrelationEvidenceBytes
	consume := func(size int) bool {
		if size < 0 || size > remaining {
			return false
		}
		remaining -= size
		return true
	}
	consumeHeaders := func(headers http.Header, skipHost bool) bool {
		for key, values := range headers {
			if len(values) == 0 || (skipHost && strings.EqualFold(key, "Host")) {
				continue
			}
			if !consume(len(key)) {
				return false
			}
			for index, value := range values {
				if index > 0 && !consume(1) {
					return false
				}
				if !consume(len(value)) {
					return false
				}
			}
		}
		return true
	}
	if !consume(len(requestURL)) || !consume(len(requestBody)) || !consume(len(responseBody)) {
		return false
	}
	if request != nil {
		host := strings.TrimSpace(request.Host)
		if host == "" && request.URL != nil {
			host = strings.TrimSpace(request.URL.Host)
		}
		if !consumeHeaders(request.Header, host != "") {
			return false
		}
		if host != "" && (!consume(len("Host")) || !consume(len(host))) {
			return false
		}
	}
	return response == nil || consumeHeaders(response.Header, false)
}

func correlationEvidenceRequestHeaders(request *http.Request) map[string]string {
	if request == nil {
		return nil
	}
	headers := cloneHTTPHeaders(request.Header)
	for key, value := range headers {
		if strings.EqualFold(key, "Authorization") {
			if masked, ok := withheldAuthorization(request, value); ok {
				headers[key] = masked
			}
		}
	}
	host := strings.TrimSpace(request.Host)
	if host == "" && request.URL != nil {
		host = strings.TrimSpace(request.URL.Host)
	}
	if host == "" {
		return headers
	}
	if headers == nil {
		headers = make(map[string]string)
	}
	for key := range headers {
		if strings.EqualFold(key, "Host") {
			delete(headers, key)
		}
	}
	headers["Host"] = host
	return headers
}

// authoredTypedAuthVisible reports whether the typed Authorization header
// applied to this request may be shown in the request snapshot when
// config.log.redact_run_evidence is off. Basic, Bearer and the NTLM/Negotiate
// pre-challenge Basic qualify: each is built from the credential halves alone,
// and their platform-managed spellings (bare token, Basic composites over
// user and DOMAIN\user) are in the engine's exact matcher. The halves must also
// be provably what the script wrote (typedAuthCredentialsProvablyAuthored), so
// a header over a platform value is withheld here whatever the matcher holds.
func (h *HTTP) authoredTypedAuthVisible(integratedAuth *protocol.AuthConfig, actionAuthOverride bool, action *protocol.Action) bool {
	auth := integratedAuth
	if actionAuthOverride {
		auth = action.Auth
	}
	if auth == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(auth.Type)) {
	case "basic", "bearer":
	default:
		if !IsIntegratedAuthType(auth.Type) {
			return false
		}
	}
	return h.typedAuthCredentialsProvablyAuthored(auth, actionAuthOverride, action)
}

// typedAuthCredentialsProvablyAuthored reports whether auth's credentials are
// exactly what the script wrote: an action-level override carries no secret
// reference (actionAuthCredentialsScriptLiteral), and the bound authored
// redactor leaves every half unchanged, so no half is a platform-managed value
// that reached it through a variable (authoredAuthCarriesNoRuntimeValue).
func (h *HTTP) typedAuthCredentialsProvablyAuthored(auth *protocol.AuthConfig, actionAuthOverride bool, action *protocol.Action) bool {
	if auth == nil {
		return false
	}
	if actionAuthOverride && !actionAuthCredentialsScriptLiteral(action) {
		return false
	}
	return h.authoredAuthCarriesNoRuntimeValue(auth)
}

// typedAuthWithholding travels on the request context so the replay HAR
// recorder and correlation evidence, which copy wire headers per hop, withhold
// the same typed Authorization the request snapshot does.
type typedAuthWithholdingKey struct{}

type typedAuthWithholding struct {
	// applied is the typed header the adapter set; mask replaces it.
	applied string
	mask    string
	// digest withholds any Digest response a challenge retry sends.
	digest bool
}

func (w typedAuthWithholding) active() bool {
	return w.applied != "" || w.digest
}

// transformedBodyWithholdingKey carries a transformedBodyWithholding on the
// request context so the replay HAR recorder, which copies the wire body per
// hop, records the redacted authored body instead.
type transformedBodyWithholdingKey struct{}

type transformedBodyWithholding struct {
	// wire is the body as sent; masked replaces it in recorded evidence.
	wire, masked []byte
}

// requestBodyTransformed reports whether the adapter re-encodes an action's
// body between the resolved text and the wire bytes.
func requestBodyTransformed(action *protocol.Action) bool {
	return action != nil && (strings.EqualFold(strings.TrimSpace(action.BodyEncoding), "base64") ||
		strings.EqualFold(action.BodyEncoding, "windows-1252") || bodyencoding.IsUTF16LE(action.BodyEncoding))
}

// transformedRequestBodyWithholdingFor answers the withholding for a
// transformed body whose redacted form differs from the sent one, that is a
// body into which the engine substituted a platform value. A compressed wire
// body is never readable text and needs none.
func transformedRequestBodyWithholdingFor(action *protocol.Action, wireBody, requestBody, redactedRequestBody []byte) (transformedBodyWithholding, bool) {
	if !requestBodyTransformed(action) || len(wireBody) == 0 || len(redactedRequestBody) == 0 ||
		!bytes.Equal(wireBody, requestBody) || bytes.Equal(requestBody, redactedRequestBody) {
		return transformedBodyWithholding{}, false
	}
	return transformedBodyWithholding{wire: wireBody, masked: redactedRequestBody}, true
}

// withheldRequestBody returns the body a recorder keeps for a hop whose sent
// body is data: the masked authored body when the request carries a
// withholding for exactly those bytes.
func withheldRequestBody(req *http.Request, data []byte) []byte {
	if req == nil {
		return data
	}
	w, ok := req.Context().Value(transformedBodyWithholdingKey{}).(transformedBodyWithholding)
	if !ok || !bytes.Equal(data, w.wire) {
		return data
	}
	return w.masked
}

// withheldAuthorization returns the replacement for a hop's Authorization
// value when req carries a typedAuthWithholding that covers it.
func withheldAuthorization(req *http.Request, value string) (string, bool) {
	if req == nil || value == "" {
		return "", false
	}
	w, ok := req.Context().Value(typedAuthWithholdingKey{}).(typedAuthWithholding)
	if !ok {
		return "", false
	}
	if w.applied != "" && value == w.applied {
		return w.mask, true
	}
	if w.digest && len(value) >= len("Digest ") && strings.EqualFold(value[:len("Digest ")], "Digest ") {
		return "Digest [REDACTED]", true
	}
	return "", false
}

// SetRuntimeAuthoredTextRedactor binds the engine's exact-match redactor for
// script-authored request content.
func (h *HTTP) SetRuntimeAuthoredTextRedactor(redactor protocol.TextRedactor) {
	if redactor == nil {
		h.authoredRedactor.Store(nil)
		return
	}
	h.authoredRedactor.Store(&redactor)
}

var _ protocol.RuntimeAuthoredTextRedactorSetter = (*HTTP)(nil)

// SetRuntimePlatformValueProbe binds the engine's platform-value probe for the
// unredacted debugger.
func (h *HTTP) SetRuntimePlatformValueProbe(probe protocol.PlatformValueProbe) {
	if probe == nil {
		h.platformProbe.Store(nil)
		return
	}
	h.platformProbe.Store(&probe)
}

var _ protocol.RuntimePlatformValueProbeSetter = (*HTTP)(nil)

// authoredAuthCarriesNoRuntimeValue reports whether the bound authored
// redactor leaves every credential half of auth unchanged. In the unredacted
// debugger a bound platform-value probe answers instead: no half may carry a
// platform-managed value. Without either origin cannot be proven, so the
// answer is no.
func (h *HTTP) authoredAuthCarriesNoRuntimeValue(auth *protocol.AuthConfig) bool {
	if h == nil || auth == nil {
		return false
	}
	if h.unredactedDebugSnapshots {
		if probe := h.platformProbe.Load(); probe != nil && *probe != nil {
			for _, value := range []string{auth.Username, auth.Password, auth.Domain, auth.Token} {
				if value != "" && (*probe)(value) {
					return false
				}
			}
			return true
		}
	}
	bound := h.authoredRedactor.Load()
	if bound == nil || *bound == nil {
		return false
	}
	redactor := *bound
	for _, value := range []string{auth.Username, auth.Password, auth.Domain, auth.Token} {
		if value != "" && redactor(value) != value {
			return false
		}
	}
	return true
}

// actionAuthCredentialsScriptLiteral reports whether the action's typed auth
// credentials are exactly what the script wrote: the engine's RedactedAuth
// differs from the resolved Auth wherever a platform-managed secret was
// substituted. Without RedactedAuth origin is unknown, so the answer is no.
func actionAuthCredentialsScriptLiteral(action *protocol.Action) bool {
	if action == nil || action.Auth == nil || action.RedactedAuth == nil {
		return false
	}
	resolved, redacted := action.Auth, action.RedactedAuth
	return resolved.Username == redacted.Username && resolved.Password == redacted.Password &&
		resolved.Token == redacted.Token && resolved.Domain == redacted.Domain
}

func redactedRequestHeadersForSnapshot(headers http.Header, redactedHeaders map[string]string, redactAuthorization bool, redactedAuthorization string) map[string]string {
	if !redactAuthorization {
		return redactedHeaders
	}
	out := cloneHTTPHeaders(headers)
	if len(redactedHeaders) > 0 {
		out = cloneStringMap(redactedHeaders)
	}
	if out == nil {
		out = map[string]string{}
	}
	if strings.TrimSpace(redactedAuthorization) == "" {
		redactedAuthorization = "[REDACTED]"
	}
	out["Authorization"] = redactedAuthorization
	return out
}

func requestHeadersWithHostForSnapshot(headers http.Header, snapshotHeaders map[string]string, host string, redactedHeaders map[string]string) map[string]string {
	host = strings.TrimSpace(host)
	if host == "" {
		return snapshotHeaders
	}
	out := cloneStringMap(snapshotHeaders)
	if out == nil {
		out = cloneHTTPHeaders(headers)
	}
	if out == nil {
		out = map[string]string{}
	}
	if redactedHost := redactedHeaderValue(redactedHeaders, "Host"); redactedHost != "" {
		out["Host"] = redactedHost
	} else {
		out["Host"] = host
	}
	return out
}

func requestHeadersWithRedactedHeaderList(snapshotHeaders map[string]string, redactedHeaderList protocol.HeaderList) map[string]string {
	if len(redactedHeaderList) == 0 {
		return snapshotHeaders
	}
	out := cloneStringMap(snapshotHeaders)
	if out == nil {
		out = map[string]string{}
	}
	type headerGroup struct {
		name   string
		values []string
	}
	groups := make(map[string]*headerGroup, len(redactedHeaderList))
	order := make([]string, 0, len(redactedHeaderList))
	for _, header := range redactedHeaderList {
		name := strings.TrimSpace(header.Name)
		if name == "" {
			continue
		}
		normalized := strings.ToLower(name)
		group := groups[normalized]
		if group == nil {
			group = &headerGroup{name: name}
			groups[normalized] = group
			order = append(order, normalized)
		}
		group.values = append(group.values, header.Value)
	}
	for _, normalized := range order {
		group := groups[normalized]
		// HeaderList has wire-level precedence over the summary map. Remove an
		// existing case variant instead of appending it, which otherwise duplicates
		// the first occurrence in snapshots.
		for existingName := range out {
			if strings.EqualFold(existingName, group.name) {
				delete(out, existingName)
			}
		}
		out[group.name] = strings.Join(group.values, "\n")
	}
	return out
}

func redactedHeaderValue(headers map[string]string, key string) string {
	for headerKey, value := range headers {
		if strings.EqualFold(headerKey, key) {
			return value
		}
	}
	return ""
}

func cloneStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func finalizeHTTPServerTelemetry(result *protocol.Result, requestBytes int64, responseBytes int64, connectionReused bool, redirectCount int, redirectDuration time.Duration) *protocol.ServerTelemetry {
	if result == nil {
		return nil
	}
	telemetry := &protocol.ServerTelemetry{
		ConnectionReused: connectionReused,
		RedirectCount:    redirectCount,
		RedirectMs:       durationToNonNegativeMilliseconds(redirectDuration),
	}
	if requestBytes > 0 {
		telemetry.RequestPayloadKB = bytesToKilobytes(requestBytes)
		telemetry.RequestSizeClass = protocol.ClassifyPayloadSize(requestBytes)
	}
	if responseBytes > 0 {
		telemetry.ResponsePayloadKB = bytesToKilobytes(responseBytes)
		telemetry.ResponseSizeClass = protocol.ClassifyPayloadSize(responseBytes)
	}
	if result.TTFB > 0 {
		telemetry.ServerProcessingMs = durationToNonNegativeMilliseconds(result.TTFB - result.DNSTime - result.ConnectTime - result.TLSTime)
	}
	if result.Duration > result.TTFB {
		telemetry.TransferMs = durationToNonNegativeMilliseconds(result.Duration - result.TTFB)
	}
	return telemetry
}

func durationToNonNegativeMilliseconds(value time.Duration) float64 {
	if value <= 0 {
		return 0
	}
	return float64(value) / float64(time.Millisecond)
}

func bytesToKilobytes(value int64) float64 {
	if value <= 0 {
		return 0
	}
	return float64(value) / 1024.0
}
