package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"
)

// TestProjectDeleteImportAssetObjectsAreDeletedAfterCommit (WP4.7): project
// delete records each stored import-asset object in its transaction, and the
// cleanup sweep deletes exactly that object after commit. Another project's
// object, and a recorded key outside the asset's own object, are never
// touched.
func TestProjectDeleteImportAssetObjectsAreDeletedAfterCommit(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendS3)
	t.Setenv("APEXLOAD_ARCHIVE_BUCKET", "private-archives")
	t.Setenv("APEXLOAD_ARCHIVE_PREFIX", "prod/evidence")
	t.Setenv("APEXLOAD_ARCHIVE_ENDPOINT", "https://objects.example.test")
	bucketDir := t.TempDir()
	previous := openImportAssetBucket
	openImportAssetBucket = func(context.Context, archiveBackendRuntime) (*blob.Bucket, error) {
		return fileblob.OpenBucket(bucketDir, nil)
	}
	t.Cleanup(func() { openImportAssetBucket = previous })

	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	for _, id := range []string{"asset-cleanup", "asset-neighbour"} {
		if err := store.SaveProject(&storage.Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	backend := currentArchiveBackend()
	objectKey := func(projectID, assetID string) string {
		namespace, err := fileasset.ProjectAssetNamespace(projectID)
		if err != nil {
			t.Fatal(err)
		}
		return joinArchiveURI(backend.Prefix, "import-assets", "v1", namespace, assetID, "digest")
	}
	deletedKey := objectKey("asset-cleanup", "asset-a")
	neighbourKey := objectKey("asset-neighbour", "asset-b")
	bucket, err := fileblob.OpenBucket(bucketDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()
	ctx := context.Background()
	for _, asset := range []struct{ id, project, key string }{
		{"asset-a", "asset-cleanup", deletedKey},
		{"asset-b", "asset-neighbour", neighbourKey},
	} {
		if err := bucket.WriteAll(ctx, asset.key, []byte("bytes"), nil); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateImportAsset(&storage.ImportAsset{ID: asset.id, ProjectID: asset.project, ImportID: "import", ObjectKey: asset.key, SHA256: "digest", SizeBytes: 5, State: storage.ImportAssetReady}); err != nil {
			t.Fatal(err)
		}
	}

	server := NewServer(ServerConfig{Store: store})
	response := httptest.NewRecorder()
	server.mux.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/api/v1/projects/asset-cleanup", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", response.Code, response.Body.String())
	}
	if exists, err := bucket.Exists(ctx, deletedKey); err != nil || !exists {
		t.Fatalf("the object is deleted only after the cleanup delay, exists=%t err=%v", exists, err)
	}

	// The job becomes due after the cleanup delay.
	jobs, err := store.ListAnalysisCleanupJobs(time.Now().UTC().Add(time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	var job *storage.AnalysisCleanupJob
	for i := range jobs {
		if jobs[i].Kind == storage.ImportAssetCleanupKind {
			job = &jobs[i]
		}
	}
	if job == nil {
		t.Fatalf("no import-asset cleanup job among %+v", jobs)
	}

	// A recorded key that is not the asset's own object is refused.
	forged := *job
	encoded, _ := json.Marshal(storage.ImportAssetCleanupReference{AssetID: "asset-a", ObjectKey: neighbourKey})
	forged.ResourceID = string(encoded)
	if err := deleteImportAssetObject(ctx, forged); err == nil {
		t.Fatal("a cleanup job deleted a key outside its asset's object")
	}

	if err := server.retryAnalysisCleanupJob(ctx, store, *job); err != nil {
		t.Fatal(err)
	}
	if exists, err := bucket.Exists(ctx, deletedKey); err != nil || exists {
		t.Fatalf("deleted project's import asset object exists=%t err=%v", exists, err)
	}
	if exists, err := bucket.Exists(ctx, neighbourKey); err != nil || !exists {
		t.Fatalf("another project's import asset object exists=%t err=%v", exists, err)
	}
	remaining, err := store.ListAnalysisCleanupJobs(time.Now().UTC().Add(time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, left := range remaining {
		if left.Kind == storage.ImportAssetCleanupKind {
			t.Fatalf("completed cleanup job is still queued: %+v", left)
		}
	}
	// An object already gone counts as deleted, so a retried job completes.
	if err := deleteImportAssetObject(ctx, *job); err != nil {
		t.Fatalf("retry after the object is gone: %v", err)
	}
}

// TestDeleteProjectAuditsRetainedExternalSecrets (WP4.7, decision D3):
// values in an external provider are left there, and an audit event names
// what was left.
func TestDeleteProjectAuditsRetainedExternalSecrets(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const projectID = "retained-external-secrets"
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: projectID, Name: "Retained", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"VAULT_TOKEN", "AWS_TOKEN"} {
		provider := "azure_key_vault"
		if name == "AWS_TOKEN" {
			provider = "aws_secrets_manager"
		}
		created, err := store.CreateProjectSecretMetadata(&storage.ProjectSecretMetadata{
			ProjectID: projectID, SecretName: name, Provider: provider, CreatedAt: now, UpdatedAt: now, CreatedBy: "operator",
		})
		if err != nil || !created {
			t.Fatalf("CreateProjectSecretMetadata(%s) created=%t err=%v", name, created, err)
		}
	}
	server := NewServer(ServerConfig{Store: store})
	response := httptest.NewRecorder()
	server.mux.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/api/v1/projects/"+projectID, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", response.Code, response.Body.String())
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "project.external_secrets_retained", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("retained-secret audit events = %d, want 1", len(events))
	}
	event := events[0]
	if event.Status != "retained" || event.ResourceID != projectID || event.ProjectID != projectID {
		t.Fatalf("retained-secret audit event = %+v", event)
	}
	encoded, _ := json.Marshal(event.Details)
	var details struct {
		Names     []string `json:"external_secret_names"`
		Providers []string `json:"external_secret_providers"`
	}
	if err := json.Unmarshal(encoded, &details); err != nil {
		t.Fatal(err)
	}
	if len(details.Names) != 2 || details.Names[0] != "AWS_TOKEN" || details.Names[1] != "VAULT_TOKEN" ||
		len(details.Providers) != 2 || details.Providers[0] != "aws_secrets_manager" || details.Providers[1] != "azure_key_vault" {
		t.Fatalf("retained-secret audit details = %s", encoded)
	}

	// A project with nothing in an external provider records no such event.
	const plainID = "no-external-secrets"
	if err := store.SaveProject(&storage.Project{ID: plainID, Name: "Plain", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	server.mux.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/api/v1/projects/"+plainID, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", response.Code, response.Body.String())
	}
	events, err = store.ListAuditEvents(storage.AuditEventFilter{Action: "project.external_secrets_retained", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("retained-secret audit events after a plain delete = %d, want 1", len(events))
	}
}
