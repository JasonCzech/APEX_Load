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
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	maxAIAgentProviderResponseBytes = 1 << 20 // 1 MiB
	maxAIAgentErrorBodyReadBytes    = 64 << 10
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

type aiAgentCompletionRequest struct {
	SystemPrompt string
	Messages     []aiAgentMessage
	MaxTokens    int
	Temperature  *float64
}

type aiAgentCompletionResult struct {
	Reply      string
	Model      string
	Usage      *AIAgentTokenUsage
	UpstreamMS int64
}

type aiAgentProvider interface {
	Complete(ctx context.Context, settings AIAgentSettings, apiKey string, req aiAgentCompletionRequest) (aiAgentCompletionResult, error)
}

func aiAgentProviderForSettings(settings AIAgentSettings) (aiAgentProvider, error) {
	norm := normalizeAIAgentSettings(settings)
	switch norm.Provider {
	case aiAgentProviderOpenAICompatible:
		return openAICompatibleProvider{}, nil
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
	return newHostAllowlistedHTTPClientWithTLS(settings.allowlistHosts(), tlsCfg, timeout), nil
}

type openAICompatibleProvider struct{}

func (openAICompatibleProvider) Complete(ctx context.Context, settings AIAgentSettings, apiKey string, req aiAgentCompletionRequest) (aiAgentCompletionResult, error) {
	settings = normalizeAIAgentSettings(settings)
	timeout := time.Duration(settings.TimeoutSeconds) * time.Second
	client, err := newAIAgentHTTPClient(settings, timeout)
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
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = settings.MaxTokens
	}

	started := time.Now()
	result, fallbackNeeded, err := invokeOpenAICompatible(ctx, client, endpoint, settings.Model, apiKey, messages, maxTokens, req.Temperature, true)
	if err != nil && fallbackNeeded {
		result, _, err = invokeOpenAICompatible(ctx, client, endpoint, settings.Model, apiKey, messages, maxTokens, req.Temperature, false)
	}
	if err != nil {
		return aiAgentCompletionResult{}, err
	}
	result.UpstreamMS = time.Since(started).Milliseconds()
	return result, nil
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
) (aiAgentCompletionResult, bool, error) {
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
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return aiAgentCompletionResult{}, false, fmt.Errorf("encode completion request")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return aiAgentCompletionResult{}, false, fmt.Errorf("build completion request")
	}
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := client.Do(httpReq)
	if err != nil {
		return aiAgentCompletionResult{}, false, sanitizeAIAgentTransportError(ctx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if useMaxCompletionTokens && resp.StatusCode == http.StatusBadRequest {
			errPreview, _ := io.ReadAll(io.LimitReader(resp.Body, maxAIAgentErrorBodyReadBytes))
			lower := strings.ToLower(string(errPreview))
			if strings.Contains(lower, "max_completion_tokens") ||
				strings.Contains(lower, "unsupported") ||
				strings.Contains(lower, "unrecognized request argument") ||
				strings.Contains(lower, "unknown field") {
				return aiAgentCompletionResult{}, true, fmt.Errorf("parameter fallback needed")
			}
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxAIAgentErrorBodyReadBytes))
		}
		return aiAgentCompletionResult{}, false, sanitizeAIAgentHTTPStatusError(resp.StatusCode)
	}

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxAIAgentProviderResponseBytes+1))
	if err != nil {
		return aiAgentCompletionResult{}, false, fmt.Errorf("failed to read provider response")
	}
	if len(rawResp) > maxAIAgentProviderResponseBytes {
		return aiAgentCompletionResult{}, false, fmt.Errorf("provider response exceeded %d bytes", maxAIAgentProviderResponseBytes)
	}

	return parseOpenAICompatibleResponse(rawResp, model)
}

func parseOpenAICompatibleResponse(raw []byte, fallbackModel string) (aiAgentCompletionResult, bool, error) {
	var decoded struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage *AIAgentTokenUsage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return aiAgentCompletionResult{}, false, fmt.Errorf("provider returned unreadable JSON")
	}
	if len(decoded.Choices) == 0 {
		return aiAgentCompletionResult{}, false, fmt.Errorf("provider returned no completion choices")
	}
	contentText := extractOpenAIContentText(decoded.Choices[0].Message.Content)
	if strings.TrimSpace(contentText) == "" {
		if strings.EqualFold(strings.TrimSpace(decoded.Choices[0].FinishReason), "length") {
			return aiAgentCompletionResult{}, false, errAIAgentEmptyReasoningOutput
		}
		return aiAgentCompletionResult{}, false, fmt.Errorf("provider returned an empty response")
	}
	replyModel := strings.TrimSpace(decoded.Model)
	if replyModel == "" {
		replyModel = fallbackModel
	}
	return aiAgentCompletionResult{
		Reply: contentText,
		Model: replyModel,
		Usage: decoded.Usage,
	}, false, nil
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
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") {
		return fmt.Errorf("upstream AI provider request timed out")
	}
	if strings.Contains(lower, "redirect") || strings.Contains(lower, "non-public") || strings.Contains(lower, "not allowed") {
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
