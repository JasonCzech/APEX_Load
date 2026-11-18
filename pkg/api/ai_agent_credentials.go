package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	aiAgentCredentialsSettingKey = "ai_agent_credentials"
	maxAIAgentAPIKeyBytes        = 4096
)

var (
	errAIAgentKeyStorageUnavailable    = errors.New("stored AI agent credential encryption is unavailable")
	errAIAgentStoredCredentialUnusable = errors.New("stored AI agent API key is invalid for the active provider or endpoint; re-save or remove it")
	errAIAgentMissingCredential        = errors.New("AI agent API key is not configured")
)

type storedAIAgentCredentialRecord struct {
	Provider   string    `json:"provider"`
	BaseURL    string    `json:"base_url"`
	Ciphertext string    `json:"ciphertext"`
	WrappedKey string    `json:"wrapped_key"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// AIAgentCredentialsPutRequest supplies the write-only API key sealed under the
// currently saved AI agent provider and base URL.
type AIAgentCredentialsPutRequest struct {
	APIKey string `json:"api_key"`
}

// AIAgentCredentialsResponse reports the write-only credential state after an
// update or deletion without ever returning secret material.
type AIAgentCredentialsResponse struct {
	OK              bool       `json:"ok"`
	HasStoredAPIKey bool       `json:"has_stored_api_key"`
	UpdatedAt       *time.Time `json:"updated_at,omitempty"`
}

func aiAgentCredentialAAD(provider, normalizedBaseURL string) []byte {
	return []byte("apexload:ai-agent:" + normalizeAIAgentProvider(provider) + ":" + strings.TrimRight(strings.TrimSpace(normalizedBaseURL), "/"))
}

func (s *Server) aiAgentKeyStorageAvailable() bool {
	return s != nil && s.store != nil && s.clusterSecretWrapper != nil
}

func (s *Server) loadStoredAIAgentCredentialRecord(ctx context.Context) (*storedAIAgentCredentialRecord, error) {
	if s == nil || s.store == nil {
		return nil, errAIAgentKeyStorageUnavailable
	}
	var raw string
	var err error
	if contextual, ok := s.store.(interface {
		GetSettingContext(context.Context, string) (string, error)
	}); ok {
		raw, err = contextual.GetSettingContext(ctx, aiAgentCredentialsSettingKey)
	} else {
		raw, err = s.store.GetSetting(aiAgentCredentialsSettingKey)
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var record storedAIAgentCredentialRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return nil, errAIAgentStoredCredentialUnusable
	}
	return &record, nil
}

func storedAIAgentRecordMatchesSettings(record *storedAIAgentCredentialRecord, settings AIAgentSettings) bool {
	if record == nil {
		return false
	}
	if strings.TrimSpace(record.Ciphertext) == "" || strings.TrimSpace(record.WrappedKey) == "" {
		return false
	}
	return normalizeAIAgentProvider(record.Provider) == settings.Provider &&
		strings.TrimRight(strings.TrimSpace(record.BaseURL), "/") == settings.BaseURL
}

func (s *Server) hasActiveAIAgentStoredKey(ctx context.Context, raw AIAgentSettings) bool {
	if !s.aiAgentKeyStorageAvailable() {
		return false
	}
	settings := normalizeAIAgentSettings(raw)
	record, err := s.loadStoredAIAgentCredentialRecord(ctx)
	if err != nil {
		return false
	}
	return storedAIAgentRecordMatchesSettings(record, settings)
}

func (s *Server) resolveAIAgentAPIKey(ctx context.Context, raw AIAgentSettings) (apiKey string, source string, err error) {
	settings := normalizeAIAgentSettings(raw)
	record, loadErr := s.loadStoredAIAgentCredentialRecord(ctx)
	if loadErr != nil && !errors.Is(loadErr, errAIAgentKeyStorageUnavailable) {
		return "", "", errAIAgentStoredCredentialUnusable
	}
	if storedAIAgentRecordMatchesSettings(record, settings) {
		if s.clusterSecretWrapper != nil {
			plaintext, openErr := openCredentialEnvelope(
				ctx,
				s.clusterSecretWrapper,
				aiAgentCredentialAAD(settings.Provider, settings.BaseURL),
				"ai agent api key",
				record.Ciphertext,
				record.WrappedKey,
			)
			if openErr != nil {
				return "", "", errAIAgentStoredCredentialUnusable
			}
			if trimmed := strings.TrimSpace(plaintext); trimmed != "" {
				return trimmed, "stored", nil
			}
		} else if envKey := settings.envAPIKey(); envKey != "" {
			return envKey, "env", nil
		} else {
			return "", "", errAIAgentKeyStorageUnavailable
		}
	}
	if envKey := settings.envAPIKey(); envKey != "" {
		return envKey, "env", nil
	}
	return "", "", errAIAgentMissingCredential
}

func decodeStrictJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r == nil || r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid request body: empty body")
		return false
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: must contain a single JSON value"))
			return false
		}
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

func writeAIAgentPublicServerError(w http.ResponseWriter, status int, publicMessage string, cause error) {
	ref := logServerError(w, status, cause)
	writeJSON(w, status, map[string]string{
		"error": scrubClientErrorMessage(publicMessage),
		"ref":   ref,
	})
}

// OpenAPI-Responses: 200, 400, 503
func (s *Server) handlePutAIAgentCredentials(w http.ResponseWriter, r *http.Request) {
	var req AIAgentCredentialsPutRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" || len(apiKey) > maxAIAgentAPIKeyBytes || containsControlChars(apiKey) {
		writeError(w, http.StatusBadRequest, "api_key must be a non-empty single-line string within 4096 bytes")
		return
	}
	if !s.aiAgentKeyStorageAvailable() {
		writeAIAgentPublicServerError(w, http.StatusServiceUnavailable, "controller key wrapping is unavailable; configure a key-wrapping master key or use an APEXLOAD_ environment variable", errAIAgentKeyStorageUnavailable)
		return
	}
	settings := normalizeAIAgentSettings(s.systemSettingsDomainService().Get().AIAgent)
	ciphertext, wrappedKey, err := sealCredentialEnvelope(
		r.Context(),
		s.clusterSecretWrapper,
		aiAgentCredentialAAD(settings.Provider, settings.BaseURL),
		"ai agent api key",
		apiKey,
	)
	if err != nil {
		writeAIAgentPublicServerError(w, http.StatusServiceUnavailable, "failed to seal AI agent API key", err)
		return
	}
	now := time.Now().UTC()
	record := storedAIAgentCredentialRecord{
		Provider:   settings.Provider,
		BaseURL:    settings.BaseURL,
		Ciphertext: ciphertext,
		WrappedKey: wrappedKey,
		UpdatedAt:  now,
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode AI agent credential record")
		return
	}
	var saveErr error
	if contextual, ok := s.store.(interface {
		SaveSettingContext(context.Context, string, string) error
	}); ok {
		saveErr = contextual.SaveSettingContext(r.Context(), aiAgentCredentialsSettingKey, string(encoded))
	} else {
		saveErr = s.store.SaveSetting(aiAgentCredentialsSettingKey, string(encoded))
	}
	if saveErr != nil {
		writeAIAgentPublicServerError(w, http.StatusServiceUnavailable, "failed to save AI agent API key", saveErr)
		return
	}
	s.recordAuditEvent(r, "ai.agent.credentials.update", "success", "ai_agent_credentials", "global", "", map[string]any{
		"provider": settings.Provider,
	})
	writeJSON(w, http.StatusOK, AIAgentCredentialsResponse{
		OK:              true,
		HasStoredAPIKey: true,
		UpdatedAt:       &now,
	})
}

// OpenAPI-Responses: 200, 503
func (s *Server) handleDeleteAIAgentCredentials(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.store == nil {
		writeAIAgentPublicServerError(w, http.StatusServiceUnavailable, "storage is unavailable", nil)
		return
	}
	var delErr error
	if contextual, ok := s.store.(interface {
		DeleteSettingContext(context.Context, string) error
	}); ok {
		delErr = contextual.DeleteSettingContext(r.Context(), aiAgentCredentialsSettingKey)
	} else if deleter, ok := s.store.(interface {
		DeleteSetting(string) error
	}); ok {
		delErr = deleter.DeleteSetting(aiAgentCredentialsSettingKey)
	} else {
		delErr = s.store.SaveSetting(aiAgentCredentialsSettingKey, "")
	}
	if delErr != nil {
		writeAIAgentPublicServerError(w, http.StatusServiceUnavailable, "failed to delete stored AI agent API key", delErr)
		return
	}
	s.recordAuditEvent(r, "ai.agent.credentials.delete", "success", "ai_agent_credentials", "global", "", nil)
	writeJSON(w, http.StatusOK, AIAgentCredentialsResponse{
		OK:              true,
		HasStoredAPIKey: false,
	})
}
