package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

var offlineRecoveryIncident = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type OfflineAuthRecoveryResult struct {
	AccountID  string
	ExpiresAt  time.Time
	Generation int64
}

// RecoverEntraAuthOffline is used by the offline controller command. It opens
// no listeners and requires access to the existing controller database.
func RecoverEntraAuthOffline(ctx context.Context, store *storage.SQLiteStore, incident string, replacement *AuthSettings, writeKey func(string) error) (OfflineAuthRecoveryResult, error) {
	var result OfflineAuthRecoveryResult
	if !productionMode() {
		return result, errors.New("offline recovery requires APEXLOAD_ENV=production or APEXLOAD_REQUIRE_AUTH=true")
	}
	if !offlineRecoveryIncident.MatchString(incident) {
		return result, errors.New("incident must be a 1–64 character identifier using letters, numbers, dots, underscores or hyphens")
	}
	if store == nil || writeKey == nil {
		return result, errors.New("offline recovery requires a database and a private key destination")
	}
	expected, err := store.GetSettingContext(ctx, systemSettingsStoreKey)
	if err != nil {
		return result, errors.New("could not read durable system settings")
	}
	var settings map[string]json.RawMessage
	var priorAuth AuthSettings
	if json.Unmarshal([]byte(expected), &settings) != nil || json.Unmarshal(settings["auth"], &priorAuth) != nil || !isEntraAuth(priorAuth) {
		return result, errors.New("the database must already have an active Entra configuration")
	}
	authority, generation, err := store.EntraAuthority(ctx)
	if err != nil || generation <= 0 || authority != string(settings["auth"]) {
		return result, errors.New("could not verify durable Entra authority")
	}
	target := normalizeAuthSettings(priorAuth)
	if replacement != nil {
		target = normalizeAuthSettings(*replacement)
	}
	if err := validateOfflineRecoveryProvider(target); err != nil {
		return result, err
	}
	next := expected
	if replacement != nil {
		revision, err := newSystemSettingsRevision()
		if err != nil {
			return result, err
		}
		settings["_revision"], err = json.Marshal(revision)
		if err != nil {
			return result, err
		}
		settings["auth"], err = json.Marshal(target)
		if err != nil {
			return result, err
		}
		encoded, err := json.Marshal(settings)
		if err != nil {
			return result, err
		}
		next = string(encoded)
	}
	expiresAt := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	account, key, err := buildServiceAccount(AuthServiceAccountRequest{
		Name: "Offline recovery " + incident, GlobalRoles: []string{RoleSystemAdmin}, ExpiresAt: expiresAt.Format(time.RFC3339),
		Scopes: []string{"system:read", "settings:manage", "service_accounts:manage", "audit:read"},
	})
	if err != nil {
		return result, err
	}
	event := &storage.AuditEvent{
		ID: uuid.NewString(), Action: "auth.entra.offline_recovery", Status: "success", ActorType: "system", ActorSubject: "offline-recovery",
		ResourceType: "service_account", ResourceID: account.ID, CreatedAt: account.CreatedAt,
		Details: map[string]any{"incident": incident, "old_generation": generation, "new_generation": generation + 1,
			"mode": target.Mode, "provider": target.Provider, "expires_at": expiresAt},
	}
	if err := writeKey(key); err != nil {
		return result, err
	}
	if err := store.RecoverEntraAuth(ctx, expected, next, generation, account, event); err != nil {
		if errors.Is(err, storage.ErrEntraGenerationChanged) {
			return result, errors.New("durable authentication settings changed during recovery; check the deployment and retry")
		}
		if errors.Is(err, storage.ErrEntraRecoveryCommitUncertain) {
			return result, err
		}
		if errors.Is(err, storage.ErrEntraRecoveryControllersRunning) {
			return result, errors.New("a controller replica still holds an active scheduler or execution lease; stop every replica, wait 30 seconds for leases to expire, and retry")
		}
		return result, errors.New("could not commit offline recovery to the database")
	}
	return OfflineAuthRecoveryResult{AccountID: account.ID, ExpiresAt: expiresAt, Generation: generation + 1}, nil
}

func validateOfflineRecoveryProvider(settings AuthSettings) error {
	if settings.Mode != authModeOIDC && settings.Mode != authModeTrustedHeaders {
		return errors.New("offline recovery requires Entra, generic OIDC, or trusted-header authentication")
	}
	if err := validateAuthSettings(settings); err != nil {
		return fmt.Errorf("invalid recovery authentication settings: %w", err)
	}
	if settings.Mode == authModeTrustedHeaders {
		if !trustedProxyGateConfigured(settings) {
			return errors.New("the recovery trusted-header provider requires a trusted proxy gate")
		}
		return nil
	}
	if isEntraAuth(settings) {
		return validateEntraStartupSecrets(settings)
	}
	if strings.TrimSpace(os.Getenv(settings.ClientSecretEnvVar)) == "" {
		return fmt.Errorf("OIDC client secret environment variable %q is required", settings.ClientSecretEnvVar)
	}
	_, err := authSessionSecret(settings)
	return err
}
