package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"
)

// useLocalImportAssetObjectStore configures an object archive backend whose
// import-asset bucket is a local directory, and returns that bucket.
func useLocalImportAssetObjectStore(t *testing.T, prefix string) *blob.Bucket {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendS3)
	t.Setenv("APEXLOAD_ARCHIVE_BUCKET", "private-archives")
	t.Setenv("APEXLOAD_ARCHIVE_PREFIX", prefix)
	t.Setenv("APEXLOAD_ARCHIVE_ENDPOINT", "https://objects.example.test")
	bucketDir := t.TempDir()
	previous := openImportAssetBucket
	openImportAssetBucket = func(context.Context, archiveBackendRuntime) (*blob.Bucket, error) {
		return fileblob.OpenBucket(bucketDir, nil)
	}
	t.Cleanup(func() { openImportAssetBucket = previous })
	bucket, err := fileblob.OpenBucket(bucketDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bucket.Close() })
	return bucket
}

func importAssetCleanupJob(t *testing.T, projectID string, reference storage.ImportAssetCleanupReference) storage.AnalysisCleanupJob {
	t.Helper()
	encoded, err := json.Marshal(reference)
	if err != nil {
		t.Fatal(err)
	}
	return storage.AnalysisCleanupJob{Kind: storage.ImportAssetCleanupKind, ProjectID: projectID, ResourceID: string(encoded)}
}

// TestImportAssetCleanupSurvivesArchivePrefixChange: reads use the stored
// object key, so an asset written under an earlier APEXLOAD_ARCHIVE_PREFIX
// still works; its cleanup must too, so the key is checked by its own
// structure, not against today's prefix.
func TestImportAssetCleanupSurvivesArchivePrefixChange(t *testing.T) {
	bucket := useLocalImportAssetObjectStore(t, "old/prefix")
	namespace, err := fileasset.ProjectAssetNamespace("p1")
	if err != nil {
		t.Fatal(err)
	}
	key := joinArchiveURI(currentArchiveBackend().Prefix, "import-assets", "v1", namespace, "asset-a", "digest")
	ctx := context.Background()
	if err := bucket.WriteAll(ctx, key, []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_PREFIX", "new/prefix")
	job := importAssetCleanupJob(t, "p1", storage.ImportAssetCleanupReference{AssetID: "asset-a", ObjectKey: key})
	if err := deleteImportAssetObject(ctx, job); err != nil {
		t.Fatalf("a key written under the earlier prefix was refused: %v", err)
	}
	if exists, err := bucket.Exists(ctx, key); err != nil || exists {
		t.Fatalf("object exists=%t err=%v after cleanup", exists, err)
	}
	// Still only the asset's own object: another asset's, another
	// project's, a nested path, or a key merely ending in the right name.
	for _, forged := range []string{
		joinArchiveURI("new/prefix", "import-assets", "v1", namespace, "asset-b", "digest"),
		joinArchiveURI("new/prefix", "import-assets", "v1", namespace, "asset-a", "digest", "nested"),
		"new/prefiximport-assets/v1/" + namespace + "/asset-a/digest",
	} {
		job := importAssetCleanupJob(t, "p1", storage.ImportAssetCleanupReference{AssetID: "asset-a", ObjectKey: forged})
		if err := deleteImportAssetObject(ctx, job); !errors.Is(err, errImportAssetCleanupInvalid) {
			t.Fatalf("key %q: err = %v, want errImportAssetCleanupInvalid", forged, err)
		}
	}
	job = importAssetCleanupJob(t, "p2", storage.ImportAssetCleanupReference{AssetID: "asset-a", ObjectKey: key})
	if err := deleteImportAssetObject(ctx, job); !errors.Is(err, errImportAssetCleanupInvalid) {
		t.Fatalf("another project's job deleted the key: %v", err)
	}
}

// unboundAnalyticsStore cannot bind the analytics storage identity and puts
// an analytical job ahead of the real queue.
type unboundAnalyticsStore struct {
	*storage.SQLiteStore
}

func (unboundAnalyticsStore) EnsureAnalysisStorageIdentity(string) error {
	return errors.New("analytics storage identity cannot be bound")
}

func (s unboundAnalyticsStore) ListAnalysisCleanupJobs(now time.Time, limit int) ([]storage.AnalysisCleanupJob, error) {
	jobs, err := s.SQLiteStore.ListAnalysisCleanupJobs(now.Add(time.Hour), limit)
	return append([]storage.AnalysisCleanupJob{{Kind: "dataset", ProjectID: "p1", ResourceID: "dataset-1", NotBefore: now}}, jobs...), err
}

// TestImportAssetCleanupRunsWithoutTheAnalyticsBackend: an analytics backend
// that cannot be bound holds back only the analytical jobs; the import-asset
// job on the same page still deletes its object and completes.
func TestImportAssetCleanupRunsWithoutTheAnalyticsBackend(t *testing.T) {
	bucket := useLocalImportAssetObjectStore(t, "prefix")
	sqlite, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlite.Close() })
	now := time.Now().UTC()
	if err := sqlite.SaveProject(&storage.Project{ID: "unbound", Name: "unbound", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	namespace, _ := fileasset.ProjectAssetNamespace("unbound")
	key := joinArchiveURI(currentArchiveBackend().Prefix, "import-assets", "v1", namespace, "asset-u", "digest")
	ctx := context.Background()
	if err := bucket.WriteAll(ctx, key, []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.CreateImportAsset(&storage.ImportAsset{ID: "asset-u", ProjectID: "unbound", ImportID: "i", ObjectKey: key, SHA256: "d", SizeBytes: 1, State: storage.ImportAssetReady}); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.DeleteProject("unbound"); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: sqlite})
	server.store = unboundAnalyticsStore{SQLiteStore: sqlite}
	if err := server.retryAnalysisCleanup(ctx); err == nil {
		t.Fatal("the sweep hid the analytics backend failure")
	}
	if exists, err := bucket.Exists(ctx, key); err != nil || exists {
		t.Fatalf("import asset object exists=%t err=%v: the analytics backend blocked its cleanup", exists, err)
	}
	left, err := sqlite.ListAnalysisCleanupJobs(now.Add(time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range left {
		if job.Kind == storage.ImportAssetCleanupKind {
			t.Fatalf("import asset job still queued: %+v", job)
		}
	}
}

// TestImportAssetCleanupGivesUpWithAnAuditEvent: a job that can never
// succeed, or has failed for the whole retry window, is completed with an
// audit event naming the object instead of retrying forever; a job still
// inside the window stays queued.
func TestImportAssetCleanupGivesUpWithAnAuditEvent(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	sqlite, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlite.Close() })
	server := NewServer(ServerConfig{Store: sqlite})
	namespace, _ := fileasset.ProjectAssetNamespace("gone")
	key := "prefix/import-assets/v1/" + namespace + "/asset-x/digest"
	ctx := context.Background()
	recent := importAssetCleanupJob(t, "gone", storage.ImportAssetCleanupReference{AssetID: "asset-x", ObjectKey: key, QueuedAt: time.Now().UTC()})
	expired := importAssetCleanupJob(t, "gone", storage.ImportAssetCleanupReference{AssetID: "asset-x", ObjectKey: key, QueuedAt: time.Now().UTC().Add(-importAssetCleanupRetryWindow - time.Hour)})
	invalid := importAssetCleanupJob(t, "gone", storage.ImportAssetCleanupReference{AssetID: "asset-x", ObjectKey: "elsewhere/key"})

	completed := map[string]bool{}
	store := recordingCleanupStore{completed: completed}
	if err := server.retryImportAssetCleanupJob(ctx, store, recent); err == nil || completed[recent.ResourceID] {
		t.Fatalf("a job inside the retry window was completed (err=%v)", err)
	}
	for _, job := range []storage.AnalysisCleanupJob{expired, invalid} {
		if err := server.retryImportAssetCleanupJob(ctx, store, job); err != nil || !completed[job.ResourceID] {
			t.Fatalf("job %s: err=%v completed=%t, want abandoned", job.ResourceID, err, completed[job.ResourceID])
		}
	}
	events, err := sqlite.ListAuditEvents(storage.AuditEventFilter{Action: "import_asset.cleanup_abandoned", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("abandonment audit events = %d, want 2", len(events))
	}
	for _, event := range events {
		if event.ProjectID != "gone" || event.Status != "abandoned" || event.Details["object_key"] == nil {
			t.Fatalf("abandonment audit event = %+v", event)
		}
	}
}

type recordingCleanupStore struct{ completed map[string]bool }

func (recordingCleanupStore) ListAnalysisCleanupJobs(time.Time, int) ([]storage.AnalysisCleanupJob, error) {
	return nil, nil
}

func (s recordingCleanupStore) CompleteAnalysisCleanupJob(job storage.AnalysisCleanupJob) error {
	s.completed[job.ResourceID] = true
	return nil
}

// vanishingImportAssets loses the asset row between the upload and the
// readiness transition, as a concurrent project delete does.
type vanishingImportAssets struct{ created *storage.ImportAsset }

func (v *vanishingImportAssets) CreateImportAsset(asset *storage.ImportAsset) error {
	v.created = asset
	return nil
}

func (*vanishingImportAssets) GetImportAsset(string) (*storage.ImportAsset, error) {
	return nil, sql.ErrNoRows
}

func (*vanishingImportAssets) TransitionImportAsset(*storage.ImportAsset, int) (bool, error) {
	return false, nil
}

// TestImportAssetUploadDeletesObjectWhenRowWasDeleted: when a project delete
// removed the asset row while its object was being written, the upload
// deletes the object itself instead of relying on the cleanup job's delay.
func TestImportAssetUploadDeletesObjectWhenRowWasDeleted(t *testing.T) {
	bucket := useLocalImportAssetObjectStore(t, "prefix")
	server := NewServer(ServerConfig{})
	assets := &vanishingImportAssets{}
	server.importAssets = assets
	ctx := context.Background()
	if _, err := server.storeImportAssetObject(ctx, "p1", "import", "digest", "text/plain", []byte("bytes")); err == nil {
		t.Fatal("upload of a deleted asset succeeded")
	}
	if assets.created == nil {
		t.Fatal("no asset row was created")
	}
	if exists, err := bucket.Exists(ctx, assets.created.ObjectKey); err != nil || exists {
		t.Fatalf("object of a deleted asset exists=%t err=%v", exists, err)
	}
}
