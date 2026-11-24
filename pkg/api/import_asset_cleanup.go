package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"
)

// importAssetCleanupRetryWindow bounds how long the sweep retries an
// import-asset object cleanup that keeps failing (a misconfigured or
// unreachable object store). After it the job is abandoned with an audit
// event naming the object, so it cannot retry forever.
const importAssetCleanupRetryWindow = 7 * 24 * time.Hour

// errImportAssetCleanupInvalid marks a job that can never succeed: its
// reference does not decode or its key is not the asset's own object.
var errImportAssetCleanupInvalid = errors.New("invalid import asset cleanup reference")

// openImportAssetBucket opens the object store import assets are
// written to and deleted from; tests replace it with a local bucket.
var openImportAssetBucket = func(ctx context.Context, backend archiveBackendRuntime) (*blob.Bucket, error) {
	return backend.openBucket(ctx)
}

// decodeImportAssetCleanupReference decodes a job's reference and checks its
// key is the object storeImportAssetObject writes for that project and asset:
// <archive prefix>/import-assets/v1/<project namespace>/<asset id>/<digest>.
// The prefix is whatever the archive prefix was when the asset was written,
// so the check is on the key's own structure, never on today's prefix.
func decodeImportAssetCleanupReference(job storage.AnalysisCleanupJob) (storage.ImportAssetCleanupReference, error) {
	var reference storage.ImportAssetCleanupReference
	if len(job.ResourceID) > 4096 || json.Unmarshal([]byte(job.ResourceID), &reference) != nil {
		return reference, errImportAssetCleanupInvalid
	}
	namespace, err := fileasset.ProjectAssetNamespace(job.ProjectID)
	if err != nil {
		return reference, fmt.Errorf("%w: namespace: %v", errImportAssetCleanupInvalid, err)
	}
	assetID := strings.TrimSpace(reference.AssetID)
	if assetID == "" || strings.ContainsAny(assetID, `/\`) || assetID != reference.AssetID {
		return reference, errImportAssetCleanupInvalid
	}
	owner := "import-assets/v1/" + namespace + "/" + assetID + "/"
	at := strings.LastIndex(reference.ObjectKey, owner)
	if at < 0 || (at > 0 && reference.ObjectKey[at-1] != '/') {
		return reference, fmt.Errorf("%w: key does not belong to the asset", errImportAssetCleanupInvalid)
	}
	digest := reference.ObjectKey[at+len(owner):]
	if digest == "" || strings.ContainsAny(digest, `/\`) {
		return reference, fmt.Errorf("%w: key does not belong to the asset", errImportAssetCleanupInvalid)
	}
	return reference, nil
}

// deleteImportAssetObject deletes the stored object of an import asset whose
// row a project delete removed (storage.ImportAssetCleanupKind, WP4.7). An
// object already gone counts as deleted.
func deleteImportAssetObject(ctx context.Context, job storage.AnalysisCleanupJob) error {
	reference, err := decodeImportAssetCleanupReference(job)
	if err != nil {
		return err
	}
	backend := currentArchiveBackend()
	if backend.Backend == archiveBackendFilesystem {
		return errors.New("import asset object cleanup needs the object store the asset was written to; none is configured")
	}
	return deleteImportAssetObjectKey(ctx, backend, reference.ObjectKey)
}

func deleteImportAssetObjectKey(ctx context.Context, backend archiveBackendRuntime, key string) error {
	bucket, err := openImportAssetBucket(ctx, backend)
	if err != nil {
		return err
	}
	defer bucket.Close()
	if err := bucket.Delete(ctx, key); err != nil && gcerrors.Code(err) != gcerrors.NotFound {
		return err
	}
	return nil
}

// retryImportAssetCleanupJob runs one import-asset job. A failing job is
// moved out of the bounded first page; one that can never succeed, or has
// failed for the whole retry window, is abandoned with an audit event naming
// the object left in the store.
func (s *Server) retryImportAssetCleanupJob(ctx context.Context, store storage.AnalysisCleanupStore, j storage.AnalysisCleanupJob) error {
	err := deleteImportAssetObject(ctx, j)
	if err == nil {
		return store.CompleteAnalysisCleanupJob(j)
	}
	reference, _ := decodeImportAssetCleanupReference(j)
	expired := !reference.QueuedAt.IsZero() && time.Since(reference.QueuedAt) > importAssetCleanupRetryWindow
	if !errors.Is(err, errImportAssetCleanupInvalid) && !expired {
		return errors.Join(err, deferBlockedAnalysisCleanup(s.store, j))
	}
	if s == nil || s.store == nil {
		return err
	}
	if auditErr := s.store.SaveAuditEvent(&storage.AuditEvent{
		ID: uuid.NewString(), Action: "import_asset.cleanup_abandoned", ActorType: "system", ActorSubject: "import-asset-cleanup",
		ProjectID: normalizeProjectID(j.ProjectID), ResourceType: "import_asset", ResourceID: reference.AssetID, Status: "abandoned",
		Details:   map[string]any{"object_key": reference.ObjectKey, "queued_at": reference.QueuedAt, "error": err.Error()},
		CreatedAt: time.Now().UTC(),
	}); auditErr != nil {
		// Keep the job until the abandonment is on record.
		return errors.Join(err, auditErr, deferBlockedAnalysisCleanup(s.store, j))
	}
	slog.Warn("import asset object cleanup abandoned", "project_id", j.ProjectID, "asset_id", reference.AssetID, "error", err)
	return store.CompleteAnalysisCleanupJob(j)
}
