package secretstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestCanonicalBoundValues(t *testing.T) {
	got, err := CanonicalBoundValues("CRM_LOGIN", []BoundValue{{Name: "UserName", Value: "svc_load"}, {Name: "domain", Value: "CORP"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (BoundValue{Name: "domain", Value: "CORP"}) || got[1] != (BoundValue{Name: "username", Value: "svc_load"}) {
		t.Fatalf("canonical = %#v", got)
	}
	if empty, err := CanonicalBoundValues("CRM_LOGIN", nil); err != nil || empty != nil {
		t.Fatalf("empty = %#v, %v", empty, err)
	}
	many := make([]BoundValue, MaxBoundValues+1)
	for index := range many {
		many[index] = BoundValue{Name: "f" + strings.Repeat("x", index), Value: "v"}
	}
	longSecret := strings.Repeat("A", 249-len(":username")+1)
	refusals := map[string]struct {
		secret string
		values []BoundValue
	}{
		"must start with a letter":      {"S", []BoundValue{{Name: "1x", Value: "v"}}},
		"is reserved":                   {"S", []BoundValue{{Name: "value", Value: "v"}}},
		"looks like a credential":       {"S", []BoundValue{{Name: "password", Value: "v"}}},
		"is listed more than once":      {"S", []BoundValue{{Name: "user", Value: "a"}, {Name: "USER", Value: "b"}}},
		"at most 16 bound values":       {"S", many},
		"must contain 1-1024 bytes":     {"S", []BoundValue{{Name: "user", Value: ""}}},
		"cannot start or end with":      {"S", []BoundValue{{Name: "user", Value: " svc"}}},
		"cannot contain control":        {"S", []BoundValue{{Name: "user", Value: "svc\nload"}}},
		"[REDACTED] sentinel":           {"S", []BoundValue{{Name: "user", Value: "[redacted]"}}},
		"together exceed 249":           {longSecret, []BoundValue{{Name: "username", Value: "v"}}},
		"must contain 1-1024 bytes (2)": {"S", []BoundValue{{Name: "user", Value: strings.Repeat("v", MaxBoundValueBytes+1)}}},
	}
	for want, tc := range refusals {
		want = strings.TrimSuffix(want, " (2)")
		if _, err := CanonicalBoundValues(tc.secret, tc.values); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CanonicalBoundValues(%q) error = %v; want %q", want, err, want)
		}
	}
}

func TestBoundValuesRevisionAndEncoding(t *testing.T) {
	values, _ := CanonicalBoundValues("S", []BoundValue{{Name: "username", Value: "svc"}})
	encoded := EncodeBoundValues(values)
	if encoded != `[{"name":"username","value":"svc"}]` {
		t.Fatalf("encoded = %s", encoded)
	}
	decoded, err := DecodeBoundValues(encoded)
	if err != nil || len(decoded) != 1 || decoded[0] != values[0] {
		t.Fatalf("decoded = %#v, %v", decoded, err)
	}
	if EncodeBoundValues(nil) != "" || BoundValuesRevision(nil) == "" || BoundValuesRevision(nil) != BoundValuesRevision([]BoundValue{}) {
		t.Fatal("none must encode to empty and still have a stable revision")
	}
	if BoundValuesRevision(nil) == BoundValuesRevision(values) {
		t.Fatal("revision must change with the bound values")
	}
	if _, err := DecodeBoundValues("{not json"); err == nil {
		t.Fatal("corrupt bound values decoded")
	}
}

func newBoundValuesDatabaseStore(t *testing.T) (*DatabaseStore, *storage.SQLiteStore) {
	t.Helper()
	records, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	now := time.Now().UTC()
	if err := records.SaveProject(&storage.Project{ID: "project", Name: "P", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x42}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	return &DatabaseStore{Records: records, Wrapper: wrapper}, records
}

func TestDatabaseStoreBoundValuesLifecycle(t *testing.T) {
	store, records := newBoundValuesDatabaseStore(t)
	chain := Chain{Stores: []Store{store, EnvironmentStore{}}}
	ctx := context.Background()
	if !SupportsBoundValues(chain) || !SupportsBoundValues(store) {
		t.Fatal("encrypted database store must support bound values")
	}
	bound, _ := CanonicalBoundValues("CRM_LOGIN", []BoundValue{{Name: "username", Value: "svc_load"}})
	created, err := chain.CreateWithBoundValues(ctx, "project", "crm.login", "pw-one", bound, "editor")
	if err != nil || created.Name != "CRM_LOGIN" || len(created.BoundValues) != 1 || created.BoundValuesRevision != BoundValuesRevision(bound) {
		t.Fatalf("create = %#v, %v", created, err)
	}
	if _, err := chain.CreateWithBoundValues(ctx, "project", "CRM_LOGIN", "pw", bound, "editor"); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create error = %v", err)
	}
	value, metadata, err := chain.Get(ctx, "project", "CRM_LOGIN")
	if err != nil || value != "pw-one" {
		t.Fatalf("get = %q, %v", value, err)
	}
	if user, ok := metadata.BoundValue("USERNAME"); !ok || user != "svc_load" {
		t.Fatalf("bound username = %q, %t", user, ok)
	}
	record, _ := records.GetProjectSecretCipher("project", "CRM_LOGIN")
	if strings.Contains(record.Ciphertext, "svc_load") || !strings.Contains(record.BoundValuesJSON, "svc_load") {
		t.Fatalf("bound values must be plain metadata, outside the ciphertext: %#v", record)
	}

	// Rotation keeps bound values.
	if _, err := chain.Replace(ctx, "project", "CRM_LOGIN", "pw-two", "admin"); err != nil {
		t.Fatal(err)
	}
	if listed, _ := chain.List(ctx, "project"); len(listed) != 1 || len(listed[0].BoundValues) != 1 {
		t.Fatalf("rotation dropped bound values: %#v", listed)
	}

	// Set with a stale revision changes nothing.
	next, _ := CanonicalBoundValues("CRM_LOGIN", []BoundValue{{Name: "username", Value: "svc_two"}, {Name: "domain", Value: "CORP"}})
	if _, err := chain.SetBoundValues(ctx, "project", "CRM_LOGIN", next, BoundValuesRevision(nil), "editor"); !errors.Is(err, ErrBoundValuesConflict) {
		t.Fatalf("stale set error = %v", err)
	}
	set, err := chain.SetBoundValues(ctx, "project", "CRM_LOGIN", next, BoundValuesRevision(bound), "editor")
	// Editing bound values never takes the secret over: created_by stays the
	// last value writer (the admin's rotation above).
	if err != nil || set.BoundValuesRevision != BoundValuesRevision(next) || set.CreatedBy != "admin" {
		t.Fatalf("set = %#v, %v", set, err)
	}
	if value, _, _ := chain.Get(ctx, "project", "CRM_LOGIN"); value != "pw-two" {
		t.Fatalf("set changed the secret value: %q", value)
	}

	// Replace with bound values swaps both in one write.
	replaced, err := chain.ReplaceWithBoundValues(ctx, "project", "CRM_LOGIN", "pw-three", nil, BoundValuesRevision(next), "admin")
	if err != nil || len(replaced.BoundValues) != 0 {
		t.Fatalf("replace with bound values = %#v, %v", replaced, err)
	}
	value, metadata, _ = chain.Get(ctx, "project", "CRM_LOGIN")
	if value != "pw-three" || len(metadata.BoundValues) != 0 {
		t.Fatalf("after replace = %q %#v", value, metadata)
	}
	if _, err := chain.ReplaceWithBoundValues(ctx, "project", "CRM_LOGIN", "pw-four", next, BoundValuesRevision(next), "admin"); !errors.Is(err, ErrBoundValuesConflict) {
		t.Fatalf("stale replace error = %v", err)
	}
	if value, _, _ := chain.Get(ctx, "project", "CRM_LOGIN"); value != "pw-three" {
		t.Fatalf("stale replace changed the value: %q", value)
	}
	if _, err := chain.SetBoundValues(ctx, "project", "MISSING", next, BoundValuesRevision(nil), "editor"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing set error = %v", err)
	}
}

func TestDatabaseStoreCorruptBoundValuesFailClosed(t *testing.T) {
	store, records := newBoundValuesDatabaseStore(t)
	ctx := context.Background()
	if _, err := store.Create(ctx, "project", "CRM_LOGIN", "pw", "editor"); err != nil {
		t.Fatal(err)
	}
	if _, err := records.UpdateProjectSecretCipherBoundValues("project", "CRM_LOGIN", "{corrupt", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Get(ctx, "project", "CRM_LOGIN"); err == nil {
		t.Fatal("Get resolved a secret whose bound values cannot be decoded")
	}
	listed, err := store.List(ctx, "project")
	if err != nil || len(listed) != 1 || listed[0].BoundValues != nil {
		t.Fatalf("list = %#v, %v; want the secret listed without bound values", listed, err)
	}
}

func TestEnvironmentOwnedSecretCannotCarryBoundValues(t *testing.T) {
	store, _ := newBoundValuesDatabaseStore(t)
	chain := Chain{Stores: []Store{store, EnvironmentStore{}}}
	t.Setenv(engine.ProjectSecretEnvironmentName("project", "ENV_ONLY"), "env-value")
	if _, err := chain.SetBoundValues(context.Background(), "project", "ENV_ONLY", nil, BoundValuesRevision(nil), "editor"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("environment-owned set error = %v; want read-only", err)
	}
}

func TestAzureKeyVaultBoundValuesLiveOnTheMetadataRow(t *testing.T) {
	records, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	now := time.Now().UTC()
	if err := records.SaveProject(&storage.Project{ID: "vault", Name: "V", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	vault := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"value": "vault-value"})
	}))
	t.Cleanup(vault.Close)
	store := &AzureKeyVaultStore{BaseURL: vault.URL, APIVersion: "7.4", Credential: staticVaultCredential{}, Client: vault.Client(), Metadata: records}
	ctx := context.Background()
	if !SupportsBoundValues(store) {
		t.Fatal("Key Vault store with a metadata index must support bound values")
	}
	if _, err := store.CreateWithBoundValues(ctx, "vault", "NEW", "v", nil, "editor"); !errors.Is(err, ErrCreateUnsupported) {
		t.Fatalf("Key Vault create error = %v", err)
	}
	bound, _ := CanonicalBoundValues("EXTERNAL", []BoundValue{{Name: "username", Value: "svc"}})
	set, err := store.SetBoundValues(ctx, "vault", "EXTERNAL", bound, BoundValuesRevision(nil), "editor")
	if err != nil || len(set.BoundValues) != 1 {
		t.Fatalf("set = %#v, %v", set, err)
	}
	_, metadata, err := store.Get(ctx, "vault", "EXTERNAL")
	if user, ok := metadata.BoundValue("username"); err != nil || !ok || user != "svc" {
		t.Fatalf("get bound username = %q %t %v", user, ok, err)
	}
	rotated, err := store.Replace(ctx, "vault", "EXTERNAL", "rotated", "admin")
	if err != nil || len(rotated.BoundValues) != 1 {
		t.Fatalf("rotation must keep and report bound values: %#v, %v", rotated, err)
	}
	if listed, _ := store.List(ctx, "vault"); len(listed) != 1 || len(listed[0].BoundValues) != 1 {
		t.Fatalf("list = %#v", listed)
	}
}
