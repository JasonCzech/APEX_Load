package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/jasonczech/apexload/pkg/netpolicy"
)

const (
	maxAIAgentProviderResponseBytes = 1 << 20 // 1 MiB
	maxAIAgentErrorBodyReadBytes    = 64 << 10
	maxRawAIAgentProposals          = 16
	aiAgentProposalToolName         = "propose_setting_changes"
	anthropicAPIVersion             = "2023-06-01"
	aiAgentProposalToolDescription  = "Propose concrete edits to editable APEX Load Author Runtime settings. Only propose valid scalar config.* leaf paths from the script context that the user can review and apply."
)

var errAIAgentEmptyReasoningOutput = errors.New("model exhausted output tokens before producing a reply; increase max_tokens in Settings -> AI agent")

// AIAgentTokenUsage reports token consumption returned by the upstream provider.
type AIAgentTokenUsage struct {
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
}

type aiAgentMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type rawAIAgentProposal struct {
	Path   string
	Value  json.RawMessage
	Reason string
}

type aiAgentCompletionRequest struct {
	SystemPrompt    string
	Messages        []aiAgentMessage
	MaxTokens       int
	Temperature     *float64
	EnableProposals bool
}

type aiAgentCompletionResult struct {
	Reply      string
	Model      string
	Usage      *AIAgentTokenUsage
	UpstreamMS int64
	Proposals  []rawAIAgentProposal
}

type aiAgentProvider interface {
	Complete(ctx context.Context, settings AIAgentSettings, apiKey string, req aiAgentCompletionRequest) (aiAgentCompletionResult, error)
}

func aiAgentProviderForSettings(settings AIAgentSettings) (aiAgentProvider, error) {
	norm := normalizeAIAgentSettings(settings)
	switch norm.Provider {
	case aiAgentProviderOpenAICompatible:
		return openAICompatibleProvider{}, nil
	case aiAgentProviderAnthropic:
		return anthropicProvider{}, nil
	case aiAgentProviderGemini:
		return geminiProvider{}, nil
	default:
		return nil, fmt.Errorf("unsupported AI agent provider %q", norm.Provider)
	}
}

func aiAgentTLSConfig(settings AIAgentSettings) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	caPath := strings.TrimSpace(settings.CACertFile)
	if caPath == "" {
		return cfg, nil
	}
	pemBytes, err := os.ReadFile(caPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read ai_agent.ca_cert_file")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("ai_agent.ca_cert_file contained no valid PEM certificates")
	}
	cfg.RootCAs = pool
	return cfg, nil
}

func newAIAgentHTTPClient(settings AIAgentSettings, timeout time.Duration) (*http.Client, error) {
	if err := netpolicy.ValidateIntegrationProxyMode(); err != nil {
		return nil, err
	}
	settings = normalizeAIAgentSettings(settings)
	if err := validateAIAgentTransportURL(settings); err != nil {
		return nil, err
	}
	tlsCfg, err := aiAgentTLSConfig(settings)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = time.Duration(aiAgentDefaultTimeoutSeconds) * time.Second
	}
	return newAIAgentAllowlistedHTTPClient(settings.allowlistHosts(), tlsCfg, timeout), nil
}

// newAIAgentAllowlistedHTTPClient is newHostAllowlistedHTTPClientWithTLS with
// one addition: every dial, including the operator-configured base_url host
// that may resolve to a private address, re-checks the resolved IP and refuses
// link-local and cloud metadata endpoints. The base_url check alone sees only
// the literal host, so a DNS name that resolves to 169.254.169.254 (or rebinds
// to it) would otherwise reach the metadata service.
func newAIAgentAllowlistedHTTPClient(allowedHosts []string, tlsConfig *tls.Config, timeout time.Duration) *http.Client {
	allow := make(map[string]struct{}, len(allowedHosts))
	for _, h := range allowedHosts {
		if trimmed := strings.ToLower(strings.TrimSpace(h)); trimmed != "" {
			allow[trimmed] = struct{}{}
		}
	}
	allowedDialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: aiAgentMetadataDialControl}
	safeDialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: func(network, address string, conn syscall.RawConn) error {
		if err := aiAgentMetadataDialControl(network, address, conn); err != nil {
			return err
		}
		return ssrfSafeDialControl(network, address, conn)
	}}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				host = addr
			}
			if _, ok := allow[strings.ToLower(host)]; ok {
				return allowedDialer.DialContext(ctx, network, addr)
			}
			return safeDialer.DialContext(ctx, network, addr)
		},
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          50,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	rt := netpolicy.WrapIntegrationTransport(transport, netpolicy.IntegrationProxyPolicy{
		Integration: "ai_agent",
		AllowTargetAddr: func(host string, addr netip.Addr) bool {
			if isAIAgentBlockedMetadataIP(net.IP(addr.AsSlice())) {
				return false
			}
			if allowPrivateOutbound() {
				return true
			}
			if _, ok := allow[strings.ToLower(host)]; ok {
				return true
			}
			return netpolicy.IsPublicAddr(addr)
		},
	})
	return &http.Client{Timeout: timeout, Transport: rt, CheckRedirect: sameOriginRedirectPolicy}
}

// aiAgentMetadataDialControl runs at connect time on the resolved address. It
// applies even when private outbound is allowed: the metadata block is
// unconditional, like the base_url host check.
func aiAgentMetadataDialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	if zone := strings.IndexByte(host, '%'); zone >= 0 {
		host = host[:zone]
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("unresolved outbound host %q", host)
	}
	if isAIAgentBlockedMetadataIP(ip) {
		return fmt.Errorf("outbound connection to link-local or metadata address %s blocked", ip)
	}
	return nil
}

func resolveAIAgentMaxTokens(req aiAgentCompletionRequest, settings AIAgentSettings) int {
	if req.MaxTokens > 0 {
		return req.MaxTokens
	}
	return settings.MaxTokens
}

func doAIAgentJSONRequest(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	payload any,
	setHeaders func(*http.Request),
) ([]byte, int, string, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, "", fmt.Errorf("encode completion request")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, "", fmt.Errorf("build completion request")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if setHeaders != nil {
		setHeaders(httpReq)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, 0, "", sanitizeAIAgentTransportError(ctx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errPreview, _ := io.ReadAll(io.LimitReader(resp.Body, maxAIAgentErrorBodyReadBytes))
		return nil, resp.StatusCode, strings.ToLower(string(errPreview)), sanitizeAIAgentHTTPStatusError(resp.StatusCode)
	}

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxAIAgentProviderResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, "", fmt.Errorf("failed to read provider response")
	}
	if len(rawResp) > maxAIAgentProviderResponseBytes {
		return nil, resp.StatusCode, "", fmt.Errorf("provider response exceeded %d bytes", maxAIAgentProviderResponseBytes)
	}
	return rawResp, resp.StatusCode, "", nil
}

func openAIRejectsMaxCompletionTokens(lowerBody string) bool {
	if strings.Contains(lowerBody, "max_completion_tokens") {
		return true
	}
	if strings.Contains(lowerBody, "tool") || strings.Contains(lowerBody, "function") {
		return false
	}
	return strings.Contains(lowerBody, "unrecognized request argument") ||
		strings.Contains(lowerBody, "unknown field") ||
		strings.Contains(lowerBody, "unsupported")
}

func providerRejectsToolsSchema(lowerBody string) bool {
	return strings.Contains(lowerBody, "tool") ||
		strings.Contains(lowerBody, "function") ||
		strings.Contains(lowerBody, "schema") ||
		strings.Contains(lowerBody, "anyof") ||
		strings.Contains(lowerBody, "unsupported") ||
		strings.Contains(lowerBody, "unrecognized") ||
		strings.Contains(lowerBody, "unknown")
}

func standardProposalJSONSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"proposals": map[string]any{
				"type":     "array",
				"maxItems": 8,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "Canonical author-editable config.* leaf path.",
						},
						"value": map[string]any{
							"type":        []string{"string", "number", "boolean", "null"},
							"description": "Proposed scalar value (or null only to reset an optional tri-state boolean).",
						},
						"reason": map[string]any{
							"type":        "string",
							"description": "Concise engineering reason referencing script behavior or APEX Load trade-offs.",
						},
					},
					"required":             []string{"path", "value", "reason"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"proposals"},
		"additionalProperties": false,
	}
}

func extractProposalsFromToolArgsJSON(raw json.RawMessage) []rawAIAgentProposal {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var wrapper struct {
		Proposals []struct {
			Path   string          `json:"path"`
			Value  json.RawMessage `json:"value"`
			Reason string          `json:"reason"`
		} `json:"proposals"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err == nil && wrapper.Proposals != nil {
		out := make([]rawAIAgentProposal, 0, min(len(wrapper.Proposals), maxRawAIAgentProposals))
		for _, item := range wrapper.Proposals {
			if len(out) >= maxRawAIAgentProposals {
				break
			}
			out = append(out, rawAIAgentProposal{
				Path:   item.Path,
				Value:  item.Value,
				Reason: item.Reason,
			})
		}
		return out
	}
	var single struct {
		Path   string          `json:"path"`
		Value  json.RawMessage `json:"value"`
		Reason string          `json:"reason"`
	}
	if err := json.Unmarshal(trimmed, &single); err == nil && strings.TrimSpace(single.Path) != "" {
		return []rawAIAgentProposal{{
			Path:   single.Path,
			Value:  single.Value,
			Reason: single.Reason,
		}}
	}
	return nil
}

func coalesceAlternatingMessages(messages []aiAgentMessage) []aiAgentMessage {
	out := make([]aiAgentMessage, 0, len(messages))
	for _, msg := range messages {
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			continue
		}
		role := "user"
		if strings.EqualFold(strings.TrimSpace(msg.Role), "assistant") {
			role = "assistant"
		}
		if len(out) > 0 && out[len(out)-1].Role == role {
			out[len(out)-1].Content += "\n\n" + content
			continue
		}
		out = append(out, aiAgentMessage{Role: role, Content: content})
	}
	if len(out) > 0 && out[0].Role != "user" {
		out = append([]aiAgentMessage{{Role: "user", Content: "(conversation continued)"}}, out...)
	}
	return out
}

type openAICompatibleProvider struct{}

func (openAICompatibleProvider) Complete(ctx context.Context, settings AIAgentSettings, apiKey string, req aiAgentCompletionRequest) (aiAgentCompletionResult, error) {
	settings = normalizeAIAgentSettings(settings)
	client, err := newAIAgentHTTPClient(settings, time.Duration(settings.TimeoutSeconds)*time.Second)
	if err != nil {
		return aiAgentCompletionResult{}, err
	}
	defer client.CloseIdleConnections()

	messages := make([]aiAgentMessage, 0, len(req.Messages)+1)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		messages = append(messages, aiAgentMessage{Role: "system", Content: req.SystemPrompt})
	}
	messages = append(messages, req.Messages...)

	endpoint := settings.BaseURL + "/chat/completions"
	maxTokens := resolveAIAgentMaxTokens(req, settings)
	useMaxCompletion := true
	includeTools := req.EnableProposals

	started := time.Now()
	for attempt := 0; attempt < 3; attempt++ {
		result, statusCode, lowerErr, callErr := invokeOpenAICompatible(ctx, client, endpoint, settings.Model, apiKey, messages, maxTokens, req.Temperature, useMaxCompletion, includeTools)
		if callErr == nil {
			result.UpstreamMS = time.Since(started).Milliseconds()
			return result, nil
		}
		if statusCode == http.StatusBadRequest {
			if useMaxCompletion && openAIRejectsMaxCompletionTokens(lowerErr) {
				useMaxCompletion = false
				continue
			}
			if includeTools && providerRejectsToolsSchema(lowerErr) {
				includeTools = false
				continue
			}
		}
		return aiAgentCompletionResult{}, callErr
	}
	return aiAgentCompletionResult{}, fmt.Errorf("AI provider rejected the request (HTTP 400)")
}

func invokeOpenAICompatible(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	model string,
	apiKey string,
	messages []aiAgentMessage,
	maxTokens int,
	temperature *float64,
	useMaxCompletionTokens bool,
	includeTools bool,
) (aiAgentCompletionResult, int, string, error) {
	payload := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   false,
	}
	if useMaxCompletionTokens {
		payload["max_completion_tokens"] = maxTokens
	} else {
		payload["max_tokens"] = maxTokens
	}
	if temperature != nil {
		payload["temperature"] = *temperature
	}
	if includeTools {
		payload["tools"] = []map[string]any{{
			"type": "function",
			"function": map[string]any{
				"name":        aiAgentProposalToolName,
				"description": aiAgentProposalToolDescription,
				"parameters":  standardProposalJSONSchema(),
			},
		}}
		payload["tool_choice"] = "auto"
	}

	rawResp, statusCode, lowerErr, err := doAIAgentJSONRequest(ctx, client, endpoint, payload, func(httpReq *http.Request) {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	})
	if err != nil {
		return aiAgentCompletionResult{}, statusCode, lowerErr, err
	}
	result, parseErr := parseOpenAICompatibleResponse(rawResp, model)
	return result, statusCode, "", parseErr
}

func parseOpenAICompatibleResponse(raw []byte, fallbackModel string) (aiAgentCompletionResult, error) {
	var decoded struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   json.RawMessage `json:"content"`
				ToolCalls []struct {
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage *AIAgentTokenUsage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned unreadable JSON")
	}
	if len(decoded.Choices) == 0 {
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned no completion choices")
	}
	msg := decoded.Choices[0].Message
	contentText := extractOpenAIContentText(msg.Content)
	proposals := make([]rawAIAgentProposal, 0, len(msg.ToolCalls))
	for _, call := range msg.ToolCalls {
		if call.Function.Name != aiAgentProposalToolName {
			continue
		}
		proposals = append(proposals, extractProposalsFromToolArgsJSON(json.RawMessage(call.Function.Arguments))...)
		if len(proposals) >= maxRawAIAgentProposals {
			proposals = proposals[:maxRawAIAgentProposals]
			break
		}
	}
	if strings.TrimSpace(contentText) == "" && len(proposals) == 0 {
		if strings.EqualFold(strings.TrimSpace(decoded.Choices[0].FinishReason), "length") {
			return aiAgentCompletionResult{}, errAIAgentEmptyReasoningOutput
		}
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned an empty response")
	}
	replyModel := strings.TrimSpace(decoded.Model)
	if replyModel == "" {
		replyModel = fallbackModel
	}
	return aiAgentCompletionResult{
		Reply:     contentText,
		Model:     replyModel,
		Usage:     decoded.Usage,
		Proposals: proposals,
	}, nil
}

type anthropicProvider struct{}

func (anthropicProvider) Complete(ctx context.Context, settings AIAgentSettings, apiKey string, req aiAgentCompletionRequest) (aiAgentCompletionResult, error) {
	settings = normalizeAIAgentSettings(settings)
	client, err := newAIAgentHTTPClient(settings, time.Duration(settings.TimeoutSeconds)*time.Second)
	if err != nil {
		return aiAgentCompletionResult{}, err
	}
	defer client.CloseIdleConnections()

	endpoint := settings.BaseURL + "/messages"
	maxTokens := resolveAIAgentMaxTokens(req, settings)
	messages := coalesceAlternatingMessages(req.Messages)
	includeTools := req.EnableProposals

	started := time.Now()
	for attempt := 0; attempt < 2; attempt++ {
		payload := map[string]any{
			"model":      settings.Model,
			"max_tokens": maxTokens,
			"messages":   messages,
		}
		if strings.TrimSpace(req.SystemPrompt) != "" {
			payload["system"] = req.SystemPrompt
		}
		if req.Temperature != nil {
			payload["temperature"] = *req.Temperature
		}
		if includeTools {
			payload["tools"] = []map[string]any{{
				"name":         aiAgentProposalToolName,
				"description":  aiAgentProposalToolDescription,
				"input_schema": standardProposalJSONSchema(),
			}}
			payload["tool_choice"] = map[string]any{"type": "auto"}
		}

		rawResp, statusCode, lowerErr, callErr := doAIAgentJSONRequest(ctx, client, endpoint, payload, func(httpReq *http.Request) {
			httpReq.Header.Set("x-api-key", apiKey)
			httpReq.Header.Set("anthropic-version", anthropicAPIVersion)
		})
		if callErr != nil {
			if statusCode == http.StatusBadRequest && includeTools && providerRejectsToolsSchema(lowerErr) {
				includeTools = false
				continue
			}
			return aiAgentCompletionResult{}, callErr
		}
		result, parseErr := parseAnthropicResponse(rawResp, settings.Model)
		if parseErr != nil {
			return aiAgentCompletionResult{}, parseErr
		}
		result.UpstreamMS = time.Since(started).Milliseconds()
		return result, nil
	}
	return aiAgentCompletionResult{}, fmt.Errorf("AI provider rejected the request (HTTP 400)")
}

func parseAnthropicResponse(raw []byte, fallbackModel string) (aiAgentCompletionResult, error) {
	var decoded struct {
		Model      string `json:"model"`
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		Usage *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned unreadable JSON")
	}

	var textParts []string
	var proposals []rawAIAgentProposal
	for _, block := range decoded.Content {
		switch block.Type {
		case "text":
			if trimmed := strings.TrimSpace(block.Text); trimmed != "" {
				textParts = append(textParts, trimmed)
			}
		case "tool_use":
			if block.Name == aiAgentProposalToolName && len(proposals) < maxRawAIAgentProposals {
				proposals = append(proposals, extractProposalsFromToolArgsJSON(block.Input)...)
			}
		}
	}
	if len(proposals) > maxRawAIAgentProposals {
		proposals = proposals[:maxRawAIAgentProposals]
	}

	replyText := strings.Join(textParts, "\n\n")
	if replyText == "" && len(proposals) == 0 {
		if strings.EqualFold(strings.TrimSpace(decoded.StopReason), "max_tokens") {
			return aiAgentCompletionResult{}, errAIAgentEmptyReasoningOutput
		}
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned an empty response")
	}
	replyModel := strings.TrimSpace(decoded.Model)
	if replyModel == "" {
		replyModel = fallbackModel
	}
	var usage *AIAgentTokenUsage
	if decoded.Usage != nil && (decoded.Usage.InputTokens > 0 || decoded.Usage.OutputTokens > 0) {
		usage = &AIAgentTokenUsage{
			PromptTokens:     decoded.Usage.InputTokens,
			CompletionTokens: decoded.Usage.OutputTokens,
			TotalTokens:      decoded.Usage.InputTokens + decoded.Usage.OutputTokens,
		}
	}
	return aiAgentCompletionResult{
		Reply:     replyText,
		Model:     replyModel,
		Usage:     usage,
		Proposals: proposals,
	}, nil
}

type geminiProvider struct{}

func (geminiProvider) Complete(ctx context.Context, settings AIAgentSettings, apiKey string, req aiAgentCompletionRequest) (aiAgentCompletionResult, error) {
	settings = normalizeAIAgentSettings(settings)
	client, err := newAIAgentHTTPClient(settings, time.Duration(settings.TimeoutSeconds)*time.Second)
	if err != nil {
		return aiAgentCompletionResult{}, err
	}
	defer client.CloseIdleConnections()

	trimmedModel := strings.TrimPrefix(settings.Model, "models/")
	if trimmedModel == "" {
		return aiAgentCompletionResult{}, fmt.Errorf("ai_agent.model is required when ai_agent is enabled")
	}
	endpoint := settings.BaseURL + "/models/" + url.PathEscape(trimmedModel) + ":generateContent"

	alternating := coalesceAlternatingMessages(req.Messages)
	contents := make([]map[string]any, 0, len(alternating))
	for _, msg := range alternating {
		role := "user"
		if msg.Role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]string{{"text": msg.Content}},
		})
	}
	genConfig := map[string]any{
		"maxOutputTokens": resolveAIAgentMaxTokens(req, settings),
	}
	if req.Temperature != nil {
		genConfig["temperature"] = *req.Temperature
	}

	includeTools := req.EnableProposals
	started := time.Now()
	for attempt := 0; attempt < 2; attempt++ {
		payload := map[string]any{
			"contents":         contents,
			"generationConfig": genConfig,
		}
		if strings.TrimSpace(req.SystemPrompt) != "" {
			payload["system_instruction"] = map[string]any{
				"parts": []map[string]string{{"text": req.SystemPrompt}},
			}
		}
		if includeTools {
			payload["tools"] = []map[string]any{{
				"functionDeclarations": []map[string]any{{
					"name":        aiAgentProposalToolName,
					"description": aiAgentProposalToolDescription,
					"parameters": map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"proposals": map[string]any{
								"type": "ARRAY",
								"items": map[string]any{
									"type": "OBJECT",
									"properties": map[string]any{
										"path": map[string]any{
											"type":        "STRING",
											"description": "Canonical author-editable config.* leaf path.",
										},
										"value": map[string]any{
											"anyOf": []map[string]any{
												{"type": "STRING"},
												{"type": "NUMBER"},
												{"type": "INTEGER"},
												{"type": "BOOLEAN"},
											},
											"description": "Proposed scalar value (string, number, integer, or boolean). Pass 'null' only to reset an optional tri-state boolean.",
										},
										"reason": map[string]any{
											"type":        "STRING",
											"description": "Concise engineering reason referencing script behavior or APEX Load trade-offs.",
										},
									},
									"required": []string{"path", "value", "reason"},
								},
							},
						},
						"required": []string{"proposals"},
					},
				}},
			}}
			payload["toolConfig"] = map[string]any{
				"functionCallingConfig": map[string]any{"mode": "AUTO"},
			}
		}

		rawResp, statusCode, lowerErr, callErr := doAIAgentJSONRequest(ctx, client, endpoint, payload, func(httpReq *http.Request) {
			// Pass Gemini API key exclusively by request header so logs/URLs never carry secrets.
			httpReq.Header.Set("x-goog-api-key", apiKey)
		})
		if callErr != nil {
			if statusCode == http.StatusBadRequest && includeTools && providerRejectsToolsSchema(lowerErr) {
				includeTools = false
				continue
			}
			return aiAgentCompletionResult{}, callErr
		}
		result, parseErr := parseGeminiResponse(rawResp, settings.Model)
		if parseErr != nil {
			return aiAgentCompletionResult{}, parseErr
		}
		result.UpstreamMS = time.Since(started).Milliseconds()
		return result, nil
	}
	return aiAgentCompletionResult{}, fmt.Errorf("AI provider rejected the request (HTTP 400)")
}

func parseGeminiResponse(raw []byte, fallbackModel string) (aiAgentCompletionResult, error) {
	var decoded struct {
		ModelVersion string `json:"modelVersion"`
		Candidates   []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Thought      bool   `json:"thought"`
					Text         string `json:"text"`
					FunctionCall *struct {
						Name string          `json:"name"`
						Args json.RawMessage `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata *struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
			TotalTokenCount      int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned unreadable JSON")
	}
	if len(decoded.Candidates) == 0 {
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned no completion candidates")
	}

	cand := decoded.Candidates[0]
	var textParts []string
	var proposals []rawAIAgentProposal
	for _, part := range cand.Content.Parts {
		if part.Thought {
			continue
		}
		if trimmed := strings.TrimSpace(part.Text); trimmed != "" {
			textParts = append(textParts, trimmed)
		}
		if part.FunctionCall != nil && part.FunctionCall.Name == aiAgentProposalToolName && len(proposals) < maxRawAIAgentProposals {
			proposals = append(proposals, extractProposalsFromToolArgsJSON(part.FunctionCall.Args)...)
		}
	}
	if len(proposals) > maxRawAIAgentProposals {
		proposals = proposals[:maxRawAIAgentProposals]
	}

	replyText := strings.Join(textParts, "\n\n")
	if replyText == "" && len(proposals) == 0 {
		if strings.EqualFold(strings.TrimSpace(cand.FinishReason), "MAX_TOKENS") {
			return aiAgentCompletionResult{}, errAIAgentEmptyReasoningOutput
		}
		return aiAgentCompletionResult{}, fmt.Errorf("provider returned an empty response")
	}
	replyModel := strings.TrimSpace(decoded.ModelVersion)
	if replyModel == "" {
		replyModel = fallbackModel
	}
	var usage *AIAgentTokenUsage
	if decoded.UsageMetadata != nil && (decoded.UsageMetadata.PromptTokenCount > 0 || decoded.UsageMetadata.CandidatesTokenCount > 0 || decoded.UsageMetadata.TotalTokenCount > 0) {
		usage = &AIAgentTokenUsage{
			PromptTokens:     decoded.UsageMetadata.PromptTokenCount,
			CompletionTokens: decoded.UsageMetadata.CandidatesTokenCount,
			TotalTokens:      decoded.UsageMetadata.TotalTokenCount,
		}
	}
	return aiAgentCompletionResult{
		Reply:     replyText,
		Model:     replyModel,
		Usage:     usage,
		Proposals: proposals,
	}, nil
}

func extractOpenAIContentText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return strings.TrimSpace(asString)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var sb strings.Builder
		for _, part := range parts {
			if (part.Type == "" || part.Type == "text") && part.Text != "" {
				sb.WriteString(part.Text)
			}
		}
		return strings.TrimSpace(sb.String())
	}
	return ""
}

func sanitizeAIAgentTransportError(ctx context.Context, err error) error {
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("upstream AI provider timed out before completing the response")
	}
	if refused := netpolicy.UnresolvedIntegrationTarget(err); refused != nil {
		return fmt.Errorf("upstream AI provider request was blocked by outbound security policy: %w", refused)
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") {
		return fmt.Errorf("upstream AI provider request timed out")
	}
	if strings.Contains(lower, "redirect") ||
		strings.Contains(lower, "non-public") ||
		strings.Contains(lower, "not allowed") ||
		strings.Contains(lower, "blocked by network policy") ||
		strings.Contains(lower, "integration proxy address") ||
		strings.Contains(lower, "integration proxy host is empty") ||
		strings.Contains(lower, "integration proxy url must include a host") ||
		strings.Contains(lower, "invalid integration proxy") ||
		strings.Contains(lower, "unsupported integration proxy") {
		return fmt.Errorf("upstream AI provider request was blocked by outbound security policy")
	}
	if strings.Contains(lower, "x509") || strings.Contains(lower, "tls") || strings.Contains(lower, "certificate") {
		return fmt.Errorf("TLS handshake with the AI provider failed; check endpoint URL and CA certificate bundle")
	}
	return fmt.Errorf("failed to reach the configured AI provider")
}

func sanitizeAIAgentHTTPStatusError(statusCode int) error {
	switch {
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return fmt.Errorf("AI provider rejected the configured credentials (HTTP %d)", statusCode)
	case statusCode == http.StatusNotFound:
		return fmt.Errorf("AI provider endpoint or model was not found (HTTP 404); verify base URL and model")
	case statusCode == http.StatusTooManyRequests:
		return fmt.Errorf("AI provider rate-limited the request (HTTP 429); retry shortly")
	case statusCode >= 400 && statusCode < 500:
		return fmt.Errorf("AI provider rejected the request (HTTP %d)", statusCode)
	default:
		return fmt.Errorf("AI provider returned a server error (HTTP %d)", statusCode)
	}
}
