package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestControllerOfflineAuthRecovery(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_STORE", "sqlite")
	t.Setenv("APEXLOAD_DATABASE_URL", "")
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", "")
	t.Setenv("RECOVERY_PROXY_SECRET", strings.Repeat("s", 32))
	dir := t.TempDir()
	path := filepath.Join(dir, "existing.db")
	t.Setenv("APEXLOAD_DB", path)
	db, err := storage.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	const initial = `{"some_future_setting":{"enabled":true},"auth":{"provider":"entra","mode":"oidc","entra_tenant_id":"11111111-1111-4111-8111-111111111111","client_id":"22222222-2222-4222-8222-222222222222","redirect_url":"https://apexload.test/api/v1/auth/callback","logout_url":"https://apexload.test/?signed_out=1"}}`
	if seeded, err := db.SeedEntraSettings(t.Context(), "", initial, nil, &storage.AuditEvent{ID: "seed", CreatedAt: time.Now()}); err != nil || !seeded {
		t.Fatalf("seed = %t, %v", seeded, err)
	}
	if err := db.SaveProject(&storage.Project{ID: "retained-project", Name: "Retained project", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "recovery.key")
	args := []string{"--controllers-stopped", "--incident", "INC-1729", "--key-file", keyPath}
	if err := runAuthRecovery(t.Context(), args[1:], io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "--controllers-stopped") {
		t.Fatalf("recovery omitted offline confirmation: %v", err)
	}
	if err := runAuthRecovery(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "Entra client secret") {
		t.Fatalf("startup secrets failure = %v", err)
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("validation created a key file: %v", err)
	}
	configPath := filepath.Join(dir, "recovery-auth.json")
	if err := os.WriteFile(configPath, []byte(`{"mode":"trusted_headers","trusted_proxy_secret_env_var":"RECOVERY_PROXY_SECRET"}`), 0600); err != nil {
		t.Fatal(err)
	}
	args = append(args, "--auth-settings", configPath)
	if err := os.WriteFile(keyPath, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runAuthRecovery(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "create private recovery key file") {
		t.Fatalf("existing key destination = %v", err)
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := runAuthRecovery(t.Context(), args, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(keyPath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		t.Fatalf("private key file mode: %v, %v", info, err)
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(data))
	if !strings.HasPrefix(key, "srk_") || strings.Contains(output.String(), "srk_") || !strings.Contains(output.String(), "Auth generation is 2") {
		t.Fatal("unexpected recovery credential or command output")
	}
	db, err = storage.OpenEntraRecoveryStore(t.Context(), storage.StoreConfigFromEnv())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.GetProject("retained-project"); err != nil {
		t.Fatalf("application data missing after recovery: %v", err)
	}
	raw, err := db.GetSettingContext(t.Context(), "system_settings")
	var settings map[string]json.RawMessage
	if err != nil || json.Unmarshal([]byte(raw), &settings) != nil || string(settings["some_future_setting"]) != `{"enabled":true}` ||
		!strings.Contains(string(settings["auth"]), `"mode":"trusted_headers"`) {
		t.Fatal("unexpected durable recovery configuration")
	}
	digest := sha256.Sum256([]byte(key))
	account, err := db.GetServiceAccountByKeyHash(hex.EncodeToString(digest[:]))
	if err != nil || account == nil || !account.Active || account.ExpiresAt == nil || time.Until(*account.ExpiresAt) < 58*time.Minute ||
		!slices.Equal(account.GlobalRoles, []string{"system_admin"}) || len(account.Scopes) != 4 {
		t.Fatalf("wrong recovery account authority or expiry: %v", err)
	}
	events, err := db.ListAuditEvents(storage.AuditEventFilter{Action: "auth.entra.offline_recovery"})
	if err != nil || len(events) != 1 || events[0].ResourceID != account.ID || events[0].Details["incident"] != "INC-1729" {
		t.Fatalf("offline recovery audit did not match the new account: %v", err)
	}
	encodedAudit, err := json.Marshal(events)
	if err != nil || bytes.Contains(encodedAudit, []byte(key)) || bytes.Contains(encodedAudit, []byte(account.KeyHash)) {
		t.Fatal("audit contains recovery credential material")
	}
}

func TestRecoveryAuthSettingsInputIsStrictAndBounded(t *testing.T) {
	for _, input := range []string{`null`, `{"auth":{"mode":"oidc"}}`, `{"mode":"oidc"} {}`, strings.Repeat(" ", maxRecoveryAuthSettingsBytes+1)} {
		path := filepath.Join(t.TempDir(), "auth.json")
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readRecoveryAuthSettings(path); err == nil {
			t.Fatal("invalid recovery settings were accepted")
		}
	}
}
