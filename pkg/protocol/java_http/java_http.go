package java_http

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedcache"
	"github.com/jasonczech/apexload/pkg/javarunner"
	"github.com/jasonczech/apexload/pkg/protocol"
	httpproto "github.com/jasonczech/apexload/pkg/protocol/http"
	"github.com/jasonczech/apexload/pkg/scrub"
)

const supportedCodec = "java_serialized_object_base64"

var responseMappingRegexCache = boundedcache.NewStringCache[*regexp.Regexp](0, 0, 0)

func compileResponseMappingRegex(expr string) *regexp.Regexp {
	if cached, ok := responseMappingRegexCache.Load(expr); ok {
		return cached
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		re = regexp.MustCompile(regexp.QuoteMeta(expr))
	}
	actual, _ := responseMappingRegexCache.LoadOrStore(expr, re)
	return actual
}

func init() {
	protocol.Register("java_http", func() protocol.Protocol {
		return &JavaHTTP{}
	})
}

type JavaHTTP struct {
	unredactedDebugSnapshots bool
	http                     *httpproto.HTTP
	redactionMu              sync.RWMutex
	redactor                 protocol.TextRedactor
	authoredRedactor         protocol.TextRedactor
	platformProbe            protocol.PlatformValueProbe
	// retainAuthoredEvidence is the inverse of the script's
	// config.log.redact_run_evidence (protocol.RedactsAuthoredEvidence).
	retainAuthoredEvidence bool
	secretActive           func() bool
	baseURL                string
	codec                  string
	helperMode             string
	contentType            string
	accept                 string
	bodyEncoding           string
	preserveBinaryResult   bool
	objectSchema           string
	requestMapping         map[string]string
	responseMapping        map[string]string
	footprintReq           *javarunner.FootprintRequest
}

var (
	_ protocol.CookieController                  = (*JavaHTTP)(nil)
	_ protocol.CacheController                   = (*JavaHTTP)(nil)
	_ protocol.RuntimeTextRedactorSetter         = (*JavaHTTP)(nil)
	_ protocol.RuntimeAuthoredTextRedactorSetter = (*JavaHTTP)(nil)
	_ protocol.RuntimeSecretActivitySetter       = (*JavaHTTP)(nil)
	_ protocol.RuntimePlatformValueProbeSetter   = (*JavaHTTP)(nil)
)

// SetRuntimePlatformValueProbe forwards the debugger's platform-value probe
// to the HTTP transport (Digest auth evidence relies on it).
func (j *JavaHTTP) SetRuntimePlatformValueProbe(probe protocol.PlatformValueProbe) {
	j.redactionMu.Lock()
	j.platformProbe = probe
	j.redactionMu.Unlock()
	if j.http != nil {
		j.http.SetRuntimePlatformValueProbe(probe)
	}
}

func (j *JavaHTTP) SetRuntimeAuthoredTextRedactor(redactor protocol.TextRedactor) {
	j.redactionMu.Lock()
	j.authoredRedactor = redactor
	j.redactionMu.Unlock()
	if j.http != nil {
		j.http.SetRuntimeAuthoredTextRedactor(redactor)
	}
}

// requestRedactor returns the redactor for script-authored REQUEST content: the
// runtime redactor with config.log.redact_run_evidence on, otherwise the
// exact-match-only authored redactor (nil when none is bound).
func (j *JavaHTTP) requestRedactor() protocol.TextRedactor {
	if !j.retainAuthoredEvidence {
		return j.currentRedactor()
	}
	j.redactionMu.RLock()
	redactor := j.authoredRedactor
	j.redactionMu.RUnlock()
	return redactor
}

// requestPayloadContainsSecret decides whether an opaque authored request
// payload is withheld. With config.log.redact_run_evidence off only exact
// runtime values count; the body-shape heuristic applies only when it is on.
func (j *JavaHTTP) requestPayloadContainsSecret(raw []byte, encoded string) bool {
	if !j.retainAuthoredEvidence {
		return j.payloadContainsSecret(raw, encoded, true)
	}
	return j.payloadContainsSecretWith(j.requestRedactor(), raw, encoded, false)
}

func (j *JavaHTTP) SetRuntimeTextRedactor(redactor protocol.TextRedactor) {
	j.redactionMu.Lock()
	j.redactor = redactor
	j.redactionMu.Unlock()
	if j.http != nil {
		if setter, ok := any(j.http).(protocol.RuntimeTextRedactorSetter); ok {
			setter.SetRuntimeTextRedactor(redactor)
		}
	}
}

func (j *JavaHTTP) SetRuntimeSecretActivity(active func() bool) {
	j.redactionMu.Lock()
	j.secretActive = active
	j.redactionMu.Unlock()
	if j.http != nil {
		if setter, ok := any(j.http).(protocol.RuntimeSecretActivitySetter); ok {
			setter.SetRuntimeSecretActivity(active)
		}
	}
}

func (j *JavaHTTP) currentRedactor() protocol.TextRedactor {
	j.redactionMu.RLock()
	redactor := j.redactor
	j.redactionMu.RUnlock()
	return redactor
}

func (j *JavaHTTP) currentSecretActive() func() bool {
	j.redactionMu.RLock()
	active := j.secretActive
	j.redactionMu.RUnlock()
	return active
}

func (j *JavaHTTP) payloadContainsSecret(raw []byte, encoded string, includeHeuristic bool) bool {
	if j.unredactedDebugSnapshots {
		return false
	}
	if len(raw) == 0 && strings.TrimSpace(encoded) == "" {
		return false
	}
	return j.payloadContainsSecretWith(j.currentRedactor(), raw, encoded, includeHeuristic)
}

func (j *JavaHTTP) payloadContainsSecretWith(redactor protocol.TextRedactor, raw []byte, encoded string, includeHeuristic bool) bool {
	if j.unredactedDebugSnapshots {
		return false
	}
	if len(raw) == 0 && strings.TrimSpace(encoded) == "" {
		return false
	}
	checkText := func(s string) bool {
		if s == "" {
			return false
		}
		if redactor != nil && redactor(s) != s {
			return true
		}
		return includeHeuristic && scrub.BodyText(s) != s
	}
	if encoded != "" && redactor != nil && redactor(encoded) != encoded {
		return true
	}
	if len(raw) > 0 {
		if checkText(string(raw)) {
			return true
		}
		// Inspect printable ASCII runs embedded inside binary Java serialization
		// streams (e.g. TC_STRING values surrounded by stream opcodes/lengths).
		runStart := -1
		for idx, b := range raw {
			if b >= 0x20 && b <= 0x7e {
				if runStart < 0 {
					runStart = idx
				}
				continue
			}
			if runStart >= 0 {
				if idx-runStart >= 4 && checkText(string(raw[runStart:idx])) {
					return true
				}
				runStart = -1
			}
		}
		if runStart >= 0 && len(raw)-runStart >= 4 && checkText(string(raw[runStart:])) {
			return true
		}
	}
	return false
}

func (j *JavaHTTP) Name() string { return "java_http" }

func (j *JavaHTTP) Init(ctx context.Context, config map[string]any) error {
	j.unredactedDebugSnapshots, _ = config[protocol.ReplayUnredactedDebugConfigKey].(bool)
	j.retainAuthoredEvidence = !protocol.RedactsAuthoredEvidence(config)
	if baseURL, ok := config["base_url"].(string); ok {
		j.baseURL = strings.TrimSpace(baseURL)
	}
	j.codec = supportedCodec
	if value, ok := config["java_http_codec"].(string); ok && strings.TrimSpace(value) != "" {
		j.codec = strings.TrimSpace(value)
	}
	if j.codec != supportedCodec {
		return fmt.Errorf("unsupported java_http codec: %s", j.codec)
	}
	j.helperMode = "embedded"
	if value, ok := config["java_http_helper_mode"].(string); ok && strings.TrimSpace(value) != "" {
		j.helperMode = strings.TrimSpace(value)
	}
	if j.helperMode != "embedded" && j.helperMode != "sidecar" {
		return fmt.Errorf("unsupported java_http helper mode: %s", j.helperMode)
	}
	if j.helperMode == "sidecar" {
		return fmt.Errorf("java_http helper mode sidecar is not wired; use java_vuser for governed sidecar execution or embedded byte-preserving java_http")
	}
	j.contentType = "application/x-java-serialized-object"
	if value, ok := config["java_http_content_type"].(string); ok && strings.TrimSpace(value) != "" {
		j.contentType = strings.TrimSpace(value)
	}
	j.accept = j.contentType
	if value, ok := config["java_http_accept"].(string); ok && strings.TrimSpace(value) != "" {
		j.accept = strings.TrimSpace(value)
	}
	j.bodyEncoding = "base64"
	if value, ok := config["java_http_body_encoding"].(string); ok && strings.TrimSpace(value) != "" {
		j.bodyEncoding = strings.TrimSpace(value)
	}
	if j.bodyEncoding != "base64" {
		return fmt.Errorf("unsupported java_http body encoding: %s", j.bodyEncoding)
	}
	j.preserveBinaryResult, _ = config["java_http_preserve_binary_result"].(bool)
	if value, ok := config["java_http_object_schema"].(string); ok {
		j.objectSchema = strings.TrimSpace(value)
	}
	j.requestMapping = coerceStringMap(config["java_http_request_mapping"])
	j.responseMapping = coerceStringMap(config["java_http_response_mapping"])
	if err := validateResponseMappingBounds(j.responseMapping); err != nil {
		return err
	}
	if len(j.requestMapping) > 0 || j.objectSchema != "" {
		return fmt.Errorf("java_http request_mapping/object_schema are not applied by embedded byte-preserving java_http; use java_vuser sidecar import or remove these fields")
	}
	if fixture, ok := config["java_http_footprint_fixture"].(string); ok && strings.TrimSpace(fixture) != "" {
		req := javarunner.FootprintRequest{
			FixtureKind: strings.TrimSpace(fixture),
		}
		if javaHome, ok := config["java_http_footprint_java_home"].(string); ok {
			req.JavaHome = strings.TrimSpace(javaHome)
		}
		if v, exists := config["java_http_footprint_array_length"]; exists && v != nil {
			arrayLen, ok := coerceConfigInt(v)
			if !ok {
				return fmt.Errorf("invalid java_http_footprint_array_length: %v", v)
			}
			req.ArrayLength = arrayLen
		}
		if v, exists := config["java_http_footprint_chain_depth"]; exists && v != nil {
			chainDepth, ok := coerceConfigInt(v)
			if !ok {
				return fmt.Errorf("invalid java_http_footprint_chain_depth: %v", v)
			}
			req.ChainDepth = chainDepth
		}
		if v, exists := config["java_http_footprint_max_nodes"]; exists && v != nil {
			maxNodes, ok := coerceConfigInt(v)
			if !ok {
				return fmt.Errorf("invalid java_http_footprint_max_nodes: %v", v)
			}
			req.MaxNodes = maxNodes
		}
		if v, exists := config["java_http_footprint_max_depth"]; exists && v != nil {
			maxDepth, ok := coerceConfigInt(v)
			if !ok {
				return fmt.Errorf("invalid java_http_footprint_max_depth: %v", v)
			}
			req.MaxDepth = maxDepth
		}
		if runCodec, ok := config["java_http_footprint_run_codec"].(bool); ok {
			req.RunCodec = runCodec
		}
		if disableAgent, ok := config["java_http_footprint_disable_java_agent"].(bool); ok {
			req.DisableJavaAgent = disableAgent
		}
		normalized, err := javarunner.NormalizeFootprintRequest(req)
		if err != nil {
			return fmt.Errorf("invalid java_http footprint helper config: %w", err)
		}
		j.footprintReq = &normalized
	}
	j.http = &httpproto.HTTP{}
	j.redactionMu.RLock()
	authoredRedactor := j.authoredRedactor
	platformProbe := j.platformProbe
	j.redactionMu.RUnlock()
	j.http.SetRuntimeAuthoredTextRedactor(authoredRedactor)
	j.http.SetRuntimePlatformValueProbe(platformProbe)
	if redactor := j.currentRedactor(); redactor != nil {
		if setter, ok := any(j.http).(protocol.RuntimeTextRedactorSetter); ok {
			setter.SetRuntimeTextRedactor(redactor)
		}
	}
	if active := j.currentSecretActive(); active != nil {
		if setter, ok := any(j.http).(protocol.RuntimeSecretActivitySetter); ok {
			setter.SetRuntimeSecretActivity(active)
		}
	}
	return j.http.Init(ctx, config)
}

// MeasureContainedObjectFootprint executes the opt-in contained JVM
// object-footprint helper and returns protocol-level JavaHTTPObjectFootprintEvidence.
func MeasureContainedObjectFootprint(ctx context.Context, req javarunner.FootprintRequest) (*protocol.JavaHTTPObjectFootprintEvidence, error) {
	res, err := javarunner.MeasureApprovedObjectFootprint(ctx, req)
	if err != nil {
		return nil, err
	}
	return &protocol.JavaHTTPObjectFootprintEvidence{
		FixtureKind: res.FixtureKind,
		JVMVersion:  res.JVMVersion,
		ShallowObject: protocol.JavaHTTPShallowObjectFootprint{
			Metric:                    res.ShallowObject.Metric,
			Method:                    res.ShallowObject.Method,
			JVMVersion:                res.ShallowObject.JVMVersion,
			Available:                 res.ShallowObject.Available,
			UnavailableReason:         res.ShallowObject.UnavailableReason,
			Bytes:                     res.ShallowObject.Bytes,
			Unit:                      res.ShallowObject.Unit,
			FieldLayoutFallbackBytes:  res.ShallowObject.FieldLayoutFallbackBytes,
			FieldLayoutFallbackMethod: res.ShallowObject.FieldLayoutFallbackMethod,
			RetainedHeapNote:          res.ShallowObject.RetainedHeapNote,
		},
		ReachableGraph: protocol.JavaHTTPReachableGraphFootprint{
			Metric:                    res.ReachableGraph.Metric,
			Method:                    res.ReachableGraph.Method,
			JVMVersion:                res.ReachableGraph.JVMVersion,
			Available:                 res.ReachableGraph.Available,
			UnavailableReason:         res.ReachableGraph.UnavailableReason,
			Bytes:                     res.ReachableGraph.Bytes,
			Unit:                      res.ReachableGraph.Unit,
			UniqueObjects:             res.ReachableGraph.UniqueObjects,
			MaxNodes:                  res.ReachableGraph.MaxNodes,
			MaxDepth:                  res.ReachableGraph.MaxDepth,
			TraversalExhausted:        res.ReachableGraph.TraversalExhausted,
			FieldLayoutFallbackBytes:  res.ReachableGraph.FieldLayoutFallbackBytes,
			FieldLayoutFallbackMethod: res.ReachableGraph.FieldLayoutFallbackMethod,
			RetainedHeapNote:          res.ReachableGraph.RetainedHeapNote,
		},
		CodecExecuted:         res.CodecExecuted,
		SerializedBytes:       res.SerializedBytes,
		JavaSerializationMs:   res.JavaSerializationMs,
		JavaDeserializationMs: res.JavaDeserializationMs,
	}, nil
}

func (j *JavaHTTP) Execute(ctx context.Context, action *protocol.Action) (result *protocol.Result, err error) {
	if action == nil {
		return &protocol.Result{ErrorMessage: "java_http action is required"}, nil
	}
	outerStart := time.Now()
	diagnostic := &protocol.JavaHTTPDiagnostics{Version: 1, Mode: "embedded_opaque_bytes", InputState: "unsupported_encoding", RequestEncodedBytes: int64(len(action.Body)), ResponseState: "unavailable", ObjectFootprint: "unavailable_embedded_opaque_bytes"}
	defer func() {
		if result == nil {
			return
		}
		diagnostic.EnclosingMs = float64(time.Since(outerStart)) / float64(time.Millisecond)
		if diagnostic.Valid() {
			if result.ServerTelemetry == nil {
				result.ServerTelemetry = &protocol.ServerTelemetry{}
			}
			result.ServerTelemetry.JavaHTTP = diagnostic
		}
	}()
	prepared := *action
	prepared.Headers = cloneHeaders(action.Headers)
	if prepared.Headers == nil {
		prepared.Headers = map[string]string{}
	}
	if firstHeaderValue(prepared.Headers, "Content-Type") == "" {
		prepared.Headers["Content-Type"] = j.contentType
	}
	if firstHeaderValue(prepared.Headers, "Accept") == "" {
		prepared.Headers["Accept"] = j.accept
	}
	bodyEncoding := strings.TrimSpace(action.BodyEncoding)
	if bodyEncoding == "" {
		bodyEncoding = j.bodyEncoding
	}
	base64DecodeDuration := time.Duration(0)
	// An explicitly unsupported encoding is invalid even when no bytes need
	// decoding. Check it before calling HTTP so empty bodies cannot bypass
	// the codec's admission contract.
	if bodyEncoding != "base64" {
		startedAt := time.Now()
		base64DecodeDuration = time.Since(startedAt)
		return &protocol.Result{
			ActionName:      action.Name,
			StartTime:       startedAt,
			Duration:        base64DecodeDuration,
			DependencyType:  "java_http",
			ErrorMessage:    fmt.Sprintf("unsupported java_http action body encoding: %s", bodyEncoding),
			ServerTelemetry: &protocol.ServerTelemetry{SerializationMs: durationToMilliseconds(base64DecodeDuration)},
			Snapshot:        j.buildPreflightSnapshot(&prepared),
		}, nil
	}
	zeroBytes := int64(0)
	diagnostic.InputState, diagnostic.RequestDecodedBytes = "empty", &zeroBytes
	if len(action.Body) > 0 {
		diagnostic.InputState, diagnostic.RequestDecodedBytes = "decode_failed", nil
		startedAt := time.Now()
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(action.Body)))
		observedDecode := time.Since(startedAt)
		var decodeMs float64
		base64DecodeDuration, decodeMs = base64OperationMeasurement(observedDecode)
		diagnostic.Base64DecodeMs = &decodeMs
		if err != nil {
			return &protocol.Result{
				ActionName:      action.Name,
				StartTime:       startedAt,
				Duration:        base64DecodeDuration,
				DependencyType:  "java_http",
				ErrorMessage:    fmt.Sprintf("invalid base64 java_http body: %v", err),
				ServerTelemetry: &protocol.ServerTelemetry{SerializationMs: durationToMilliseconds(base64DecodeDuration)},
				Snapshot:        j.buildPreflightSnapshot(&prepared),
			}, nil
		}
		decodedBytes := int64(len(decoded))
		diagnostic.InputState, diagnostic.RequestDecodedBytes = "decoded", &decodedBytes
		prepared.Body = decoded
	}
	// Java HTTP owns the one base64 conversion. The shared HTTP runtime must
	// receive opaque bytes, even when the action explicitly selected base64.
	prepared.BodyEncoding = ""
	httpContext := protocol.WithHTTPBodyObserver(ctx, func(observation protocol.HTTPBodyObservation) {
		value := observation.Bytes
		diagnostic.PreparedRequestBodyBytes, diagnostic.AppliedRequestCompression = &value, observation.AppliedCompression
	})
	result, err = j.http.Execute(httpContext, &prepared)
	if result != nil {
		state, _ := result.ProtocolEvidence["response_content_state"].(string)
		// The HTTP adapter discards a successful body before later checks can
		// fail the action, so a failed action with discard requested and an
		// empty body may have had either; it stays unavailable, not a 0.
		lateFailureAfterDiscard := !result.Success && prepared.DiscardResponseBodyOnSuccess && result.ResponseBody == ""
		if (state == "complete" || state == "collection_window") && !lateFailureAfterDiscard {
			diagnostic.ResponseState = state
			if result.Success && prepared.DiscardResponseBodyOnSuccess {
				diagnostic.ResponseState = "discarded"
			}
			retainedBytes := int64(len(result.ResponseBody))
			diagnostic.ResponseRetainedBytes = &retainedBytes
		}
	}
	if result != nil && result.CorrelationEvidence != nil && len(action.Body) > 0 {
		// Replay repairs cannot address the decoded representation as if it
		// were the original authored body. Preserve that boundary separately
		// from the HTTP adapter's now-cleared encoding instruction.
		result.CorrelationEvidence.RequestBodyTransformed = true
	}
	// Apply response mappings against the raw (pre-base64) response bytes. Java
	// serialized streams embed their string fields as ASCII, so regex mappings can
	// pull named values out of an otherwise-opaque payload and feed correlation —
	// before the body is re-encoded for preservation below.
	mappedExtractions := map[string]string{}
	if result != nil && len(j.responseMapping) > 0 {
		mappedExtractions = applyResponseMapping(j.responseMapping, result.ResponseBody)
	}
	deserializationDuration := time.Duration(0)
	var rawResponseBytes []byte
	if result != nil {
		rawResponseBytes = []byte(result.ResponseBody)
	}
	if result != nil && j.preserveBinaryResult {
		startedAt := time.Now()
		encodedResp := base64.StdEncoding.EncodeToString(rawResponseBytes)
		observedEncode := time.Since(startedAt)
		var encodeMs float64
		deserializationDuration, encodeMs = base64OperationMeasurement(observedEncode)
		diagnostic.Base64EncodeMs = &encodeMs
		if diagnostic.ResponseRetainedBytes != nil {
			encodedBytes := int64(len(encodedResp))
			diagnostic.ResponseBase64Bytes = &encodedBytes
		}
		if j.currentRedactor() != nil && j.payloadContainsSecret(rawResponseBytes, encodedResp, false) {
			result.ResponseBody = scrub.Redacted
		} else {
			result.ResponseBody = encodedResp
		}
	} else if result != nil && len(rawResponseBytes) > 0 && j.currentRedactor() != nil && j.payloadContainsSecret(rawResponseBytes, "", false) {
		result.ResponseBody = scrub.Redacted
	}
	if result != nil && result.Snapshot != nil && !j.unredactedDebugSnapshots {
		if len(prepared.Body) > 0 && j.requestPayloadContainsSecret(prepared.Body, string(action.Body)) {
			result.Snapshot.RequestBody = scrub.Redacted
		} else if result.Snapshot.RequestBody != "" && j.requestPayloadContainsSecret([]byte(result.Snapshot.RequestBody), result.Snapshot.RequestBody) {
			result.Snapshot.RequestBody = scrub.Redacted
		}
		if result.Snapshot.ResponseBody != "" && (result.ResponseBody == scrub.Redacted || j.payloadContainsSecret([]byte(result.Snapshot.ResponseBody), result.Snapshot.ResponseBody, true)) {
			result.Snapshot.ResponseBody = scrub.Redacted
			result.Snapshot.ResponseBodyState = "redacted"
		}
	}
	if result != nil {
		result.DependencyType = "java_http"
		if result.ServerTelemetry == nil {
			result.ServerTelemetry = &protocol.ServerTelemetry{}
		}
		result.ServerTelemetry.SerializationMs = durationToMilliseconds(base64DecodeDuration)
		result.ServerTelemetry.DeserializationMs = durationToMilliseconds(deserializationDuration)
		if result.Extractions == nil {
			result.Extractions = make(map[string]string)
		}
		if storeErr := protocol.StoreExtraction(result, "java_http_codec", j.codec); storeErr != nil {
			result.Success = false
			result.Extractions = nil
			result.ErrorMessage = "java_http extraction retention failed: " + storeErr.Error()
			return result, err
		}
		if storeErr := protocol.StoreExtraction(result, "java_http_helper_mode", j.helperMode); storeErr != nil {
			result.Success = false
			result.Extractions = nil
			result.ErrorMessage = "java_http extraction retention failed: " + storeErr.Error()
			return result, err
		}
		for name, value := range mappedExtractions {
			if storeErr := protocol.StoreExtraction(result, name, value); storeErr != nil {
				result.Success = false
				result.Extractions = nil
				result.ErrorMessage = fmt.Sprintf("java_http response mapping %q rejected: %v", name, storeErr)
				break
			}
		}
		if j.footprintReq != nil {
			footprint, fpErr := MeasureContainedObjectFootprint(ctx, *j.footprintReq)
			if fpErr != nil {
				result.Success = false
				if result.ErrorMessage == "" {
					result.ErrorMessage = "java_http contained object footprint helper failed: " + fpErr.Error()
				}
			} else {
				diagnostic.ContainedObjectFootprint = footprint
			}
		}
	}
	return result, err
}

func validateResponseMappingBounds(mapping map[string]string) error {
	if len(mapping) > protocol.MaxExtractionEntries {
		return fmt.Errorf("java_http response_mapping exceeds %d entries", protocol.MaxExtractionEntries)
	}
	total := 0
	for name, expression := range mapping {
		if name == "" || len(name) > protocol.MaxExtractionKeyBytes {
			return fmt.Errorf("java_http response_mapping name must be 1..%d bytes", protocol.MaxExtractionKeyBytes)
		}
		if len(expression) > protocol.MaxExtractionKeyBytes {
			return fmt.Errorf("java_http response_mapping expression %q exceeds %d bytes", name, protocol.MaxExtractionKeyBytes)
		}
		total += len(name) + len(expression)
		if total > protocol.MaxExtractionBytes {
			return fmt.Errorf("java_http response_mapping exceeds %d bytes", protocol.MaxExtractionBytes)
		}
	}
	return nil
}

func (j *JavaHTTP) Teardown(ctx context.Context) error {
	if j.http == nil {
		return nil
	}
	return j.http.Teardown(ctx)
}

// ClearCookies / ClearCache delegate to the wrapped HTTP protocol so that
// browser-emulation's "simulate a new user on each iteration" (and the
// cookie_clear action) actually reset Java-over-HTTP session state.
func (j *JavaHTTP) ClearCookies(ctx context.Context) error {
	if j.http == nil {
		return nil
	}
	return j.http.ClearCookies(ctx)
}

func (j *JavaHTTP) ClearCache(ctx context.Context) error {
	if j.http == nil {
		return nil
	}
	return j.http.ClearCache(ctx)
}

func (j *JavaHTTP) HealthCheck(ctx context.Context) error {
	if j.http == nil {
		return nil
	}
	return j.http.HealthCheck(ctx)
}

// coerceStringMap accepts either a map[string]string (set by the engine config
// flattener) or a map[string]any (when init config is decoded from JSON).
func coerceStringMap(value any) map[string]string {
	switch typed := value.(type) {
	case map[string]string:
		if len(typed) == 0 {
			return nil
		}
		out := make(map[string]string, len(typed))
		for k, v := range typed {
			out[k] = v
		}
		return out
	case map[string]any:
		if len(typed) == 0 {
			return nil
		}
		out := make(map[string]string, len(typed))
		for k, v := range typed {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
		return out
	default:
		return nil
	}
}

// applyResponseMapping evaluates each name→expression mapping against the raw
// response body. An expression is treated as a regex with an optional capture
// group; a substring fallback is used for plain-literal expressions.
func applyResponseMapping(mapping map[string]string, body string) map[string]string {
	out := make(map[string]string, len(mapping))
	for name, expr := range mapping {
		if strings.TrimSpace(expr) == "" {
			continue
		}
		re := compileResponseMappingRegex(expr)
		m := re.FindStringSubmatch(body)
		if m == nil {
			continue
		}
		if len(m) >= 2 {
			out[name] = m[1]
		} else {
			out[name] = m[0]
		}
	}
	return out
}

func cloneHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return map[string]string{}
	}
	cloned := make(map[string]string, len(headers))
	for key, value := range headers {
		cloned[key] = value
	}
	return cloned
}

func firstHeaderValue(headers map[string]string, key string) string {
	for headerKey, value := range headers {
		if strings.EqualFold(headerKey, key) {
			return value
		}
	}
	return ""
}

func (j *JavaHTTP) buildPreflightSnapshot(action *protocol.Action) *protocol.ErrorSnapshot {
	snap := buildJavaHTTPPreflightSnapshotWithHeuristics(j.baseURL, action, j.unredactedDebugSnapshots, !j.retainAuthoredEvidence)
	if snap == nil || j.unredactedDebugSnapshots {
		return snap
	}
	// Everything in a preflight snapshot is the authored request, so it follows
	// config.log.redact_run_evidence through requestRedactor.
	redactor := j.requestRedactor()
	if redactor != nil {
		snap.RequestURL = redactor(snap.RequestURL)
		if snap.RequestBody != "" && j.requestPayloadContainsSecret([]byte(snap.RequestBody), snap.RequestBody) {
			snap.RequestBody = scrub.Redacted
		} else {
			snap.RequestBody = redactor(snap.RequestBody)
		}
	}
	if len(snap.RequestHeaders) > 0 {
		policy := scrub.Policy{}
		for key, value := range snap.RequestHeaders {
			scrubbed := value
			if redactor != nil {
				scrubbed = redactor(value)
			}
			if policy.SensitiveHeader(key) && (!j.retainAuthoredEvidence || scrubbed != value) {
				// With the setting off a sensitively named header is withheld
				// only when it carries an exact platform-managed value.
				scrubbed = scrub.Redacted
			}
			snap.RequestHeaders[key] = scrubbed
		}
	}
	return snap
}

func buildJavaHTTPPreflightSnapshot(baseURL string, action *protocol.Action, unredactedDebug ...bool) *protocol.ErrorSnapshot {
	raw := len(unredactedDebug) > 0 && unredactedDebug[0]
	return buildJavaHTTPPreflightSnapshotWithHeuristics(baseURL, action, raw, true)
}

// buildJavaHTTPPreflightSnapshotWithHeuristics builds the preflight request
// snapshot. bodyHeuristic applies the body-shape scrub to a base64 payload; it
// follows config.log.redact_run_evidence for authored request content.
func buildJavaHTTPPreflightSnapshotWithHeuristics(baseURL string, action *protocol.Action, raw, bodyHeuristic bool) *protocol.ErrorSnapshot {
	if action == nil {
		return nil
	}
	method := javaHTTPActionMethod(action)
	requestURL := resolveJavaHTTPURL(baseURL, action.Target)
	if !raw && strings.TrimSpace(action.RedactedTarget) != "" {
		requestURL = resolveJavaHTTPURL(baseURL, action.RedactedTarget)
	}
	requestBody := string(action.Body)
	if !raw && len(action.RedactedBody) > 0 {
		requestBody = string(action.RedactedBody)
	}
	if !raw && bodyHeuristic && requestBody != "" {
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(requestBody)); err == nil {
			if scrub.BodyText(string(decoded)) != string(decoded) {
				requestBody = scrub.Redacted
			}
		}
	}
	requestHeaders := cloneHeaders(action.Headers)
	if !raw {
		for key, value := range action.RedactedHeaders {
			requestHeaders[key] = value
		}
	}
	return &protocol.ErrorSnapshot{
		RequestMethod:  method,
		RequestURL:     requestURL,
		RequestHeaders: requestHeaders,
		RequestBody:    requestBody,
	}
}

func javaHTTPActionMethod(action *protocol.Action) string {
	if action == nil {
		return "GET"
	}
	if method := strings.ToUpper(strings.TrimSpace(action.Method)); method != "" {
		return method
	}
	switch method := strings.ToUpper(strings.TrimSpace(action.Type)); method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "CONNECT", "OPTIONS", "TRACE":
		return method
	default:
		return "GET"
	}
}

func resolveJavaHTTPURL(baseURL string, target string) string {
	return httpproto.ResolveURL(baseURL, target)
}

func durationToMilliseconds(duration time.Duration) float64 {
	if duration <= 0 {
		return 0
	}
	return float64(duration) / float64(time.Millisecond)
}

// A completed operation may take less than the clock's resolution. Keep its
// telemetry present while leaving the zero duration for skipped work intact.
func measuredOperationDuration(duration time.Duration) time.Duration {
	if duration <= 0 {
		return time.Nanosecond
	}
	return duration
}

// BeginIteration delegates cache aging to the shared HTTP runtime.
func (j *JavaHTTP) BeginIteration(ctx context.Context) error {
	if j.http == nil {
		return nil
	}
	return j.http.BeginIteration(ctx)
}

// Keep the old nonzero completed-operation convention while the versioned
// observation preserves the timer reading, including a zero-resolution sample.
func base64OperationMeasurement(elapsed time.Duration) (time.Duration, float64) {
	return measuredOperationDuration(elapsed), durationToMilliseconds(elapsed)
}

func coerceConfigInt(raw any) (int, bool) {
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		if v < math.MinInt || v > math.MaxInt {
			return 0, false
		}
		return int(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < float64(math.MinInt32) || v > float64(math.MaxInt32) {
			return 0, false
		}
		return int(v), true
	case json.Number:
		i, err := v.Int64()
		if err != nil || i < math.MinInt || i > math.MaxInt {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}
