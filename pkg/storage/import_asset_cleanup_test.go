package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

// TestProjectDeleteQueuesImportAssetObjects (WP4.7 step 1): an import
// asset's bytes live in object storage under import_assets.object_key, and
// that row is the only durable record of the key. Project delete removes the
// row, so the delete must leave a cleanup job naming every key in the same
// transaction, or nothing can ever find the objects again.
func TestProjectDeleteQueuesImportAssetObjects(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "import-asset-cleanup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	testProjectDeleteQueuesImportAssetObjects(t, store)
}

func testProjectDeleteQueuesImportAssetObjects(t *testing.T, store *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	for _, id := range []string{"asset-leak", "asset-keep"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	keys := map[string]string{
		"asset-ready":     "prefix/import-assets/v1/ns-leak/asset-ready/digest-a",
		"asset-uploading": "prefix/import-assets/v1/ns-leak/asset-uploading/digest-b",
	}
	for id, key := range keys {
		state := ImportAssetReady
		if id == "asset-uploading" {
			state = ImportAssetUploading
		}
		if err := store.CreateImportAsset(&ImportAsset{ID: id, ProjectID: "asset-leak", ImportID: "import-1", ObjectKey: key, SHA256: "digest", SizeBytes: 3, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	const keptKey = "prefix/import-assets/v1/ns-keep/asset-other/digest-c"
	if err := store.CreateImportAsset(&ImportAsset{ID: "asset-other", ProjectID: "asset-keep", ImportID: "import-2", ObjectKey: keptKey, SHA256: "digest", SizeBytes: 3, State: ImportAssetReady}); err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteProject("asset-leak"); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM import_assets WHERE project_id = ?`, "asset-leak").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("project delete left %d import_assets rows", rows)
	}

	queued := map[string]string{}
	result, err := store.db.Query(`SELECT project_id, resource_id, not_before FROM analysis_cleanup_jobs WHERE kind = ?`, ImportAssetCleanupKind)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	for result.Next() {
		var project, resource string
		var notBefore time.Time
		if err := result.Scan(&project, &resource, &notBefore); err != nil {
			t.Fatal(err)
		}
		var reference ImportAssetCleanupReference
		if err := json.Unmarshal([]byte(resource), &reference); err != nil {
			t.Fatalf("cleanup reference %q: %v", resource, err)
		}
		if reference.QueuedAt.IsZero() {
			t.Fatalf("cleanup job for %s records no queue time, so its retries are unbounded", reference.AssetID)
		}
		if project != "asset-leak" {
			t.Fatalf("cleanup job for %s names project %q", reference.AssetID, project)
		}
		if notBefore.Before(now) {
			t.Fatalf("cleanup job for %s is due at %s, before the delete", reference.AssetID, notBefore)
		}
		queued[reference.AssetID] = reference.ObjectKey
	}
	if err := result.Err(); err != nil {
		t.Fatal(err)
	}
	if len(queued) != len(keys) {
		t.Fatalf("project delete queued %d import asset objects (%v), want %d (%v): the objects are left with nothing naming them", len(queued), queued, len(keys), keys)
	}
	for id, key := range keys {
		if queued[id] != key {
			t.Fatalf("cleanup job for %s names %q, want %q", id, queued[id], key)
		}
	}
	if asset, err := store.GetImportAsset("asset-other"); err != nil || asset.ObjectKey != keptKey {
		t.Fatalf("another project's import asset = %+v, %v", asset, err)
	}
}
