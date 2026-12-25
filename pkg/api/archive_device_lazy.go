package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
	"gocloud.dev/blob"
)

// Device evidence (screen recording segments and screenshots) is lazy in
// an object-store archive: whole-archive materialization and cache
// validation leave the files out, so a report view never downloads or
// hashes up to 1 GiB of video. The device artifact route fetches the one
// file it serves into the cache directory, checks its SHA-256 once, and
// serves ranges from it. Archive integrity covers each device file by its
// descriptor matching the manifest's device artifact entry; the file's own
// digest is checked when it is fetched or served. The sessions sidecar
// stays eager: the list and the report read it.

// lazyArchiveArtifacts are the manifest's device file descriptors, by name.
func lazyArchiveArtifacts(manifest *RunArchiveManifest) map[string]RunArchiveArtifact {
	if manifest == nil {
		return nil
	}
	var lazy map[string]RunArchiveArtifact
	for _, descriptor := range manifest.Artifacts {
		if descriptor.RecordType != runArchiveDeviceRecordType {
			continue
		}
		name, err := normalizeArchiveArtifactName(descriptor.Name)
		if err != nil {
			continue
		}
		if lazy == nil {
			lazy = map[string]RunArchiveArtifact{}
		}
		descriptor.Name = name
		lazy[name] = descriptor
	}
	return lazy
}

// archiveLazyArtifactsFor are the device files left lazy for record: an
// object-store archive's. A filesystem archive's files are local, so
// validation hashes them like any other file.
func archiveLazyArtifactsFor(record *storage.RunArchiveRecord, manifest *RunArchiveManifest) map[string]RunArchiveArtifact {
	return lazyArchiveArtifactsForBackend(archiveRecordBackend(record), manifest)
}

// lazyArchiveArtifactsForBackend is archiveLazyArtifactsFor by backend
// name (nothing is lazy on the filesystem backend).
func lazyArchiveArtifactsForBackend(backend string, manifest *RunArchiveManifest) map[string]RunArchiveArtifact {
	if backend == "" || backend == archiveBackendFilesystem {
		return nil
	}
	return lazyArchiveArtifacts(manifest)
}

// uncheckedLazyArchiveArtifacts counts the lazy files whose content is not
// checked: those not downloaded into root yet, and downloaded copies that
// no longer match their descriptor. A downloaded copy is hashed once: the
// verified-file memo the fetch and the artifact route keep remembers it.
// A copy that no longer matches is removed, so the next fetch downloads it
// again from the object store (the archive's durable copy), and is counted
// as not checked: a damaged reader cache is not a damaged archive, so it
// never fails the caller.
func uncheckedLazyArchiveArtifacts(ctx context.Context, root string, lazy map[string]RunArchiveArtifact) (int, error) {
	unchecked := 0
	for name, descriptor := range lazy {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		path, err := archiveArtifactPath(root, name)
		if err != nil {
			return 0, err
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			unchecked++
			continue
		}
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() || info.Size() != descriptor.SizeBytes {
			discardLazyArchiveArtifact(path, info)
			unchecked++
			continue
		}
		verifiedKey := deviceArtifactVerifiedKey(root, name, descriptor.SHA256, info.Size(), info.ModTime())
		if deviceArtifactVerified.has(verifiedKey, info) {
			continue
		}
		noteDeviceArtifactHash()
		actual, err := sha256FileContext(ctx, path)
		if errors.Is(err, os.ErrNotExist) {
			// Evicted meanwhile: fetched again when it is next served.
			unchecked++
			continue
		}
		if err != nil {
			return 0, err
		}
		if !strings.EqualFold(actual, strings.TrimSpace(descriptor.SHA256)) {
			discardLazyArchiveArtifact(path, info)
			unchecked++
			continue
		}
		deviceArtifactVerified.add(verifiedKey, info)
	}
	return unchecked, nil
}

// discardLazyArchiveArtifact removes a downloaded copy of a lazy file that
// no longer matches its descriptor (info is the copy found), so the next
// fetch downloads the object again. Only that copy goes: one a concurrent
// fetch put in its place stays.
func discardLazyArchiveArtifact(path string, info os.FileInfo) {
	lock := lazyArchiveFetchLock(path)
	lock.Lock()
	defer lock.Unlock()
	if current, err := os.Lstat(path); err == nil && os.SameFile(current, info) {
		_ = os.Remove(path)
	}
}

// checkLazyArchiveArtifact is the integrity check of a lazy file: its
// descriptor must be the device artifact the manifest lists.
func checkLazyArchiveArtifact(manifest *RunArchiveManifest, descriptor RunArchiveArtifact) error {
	if !runArchiveDeviceMatches(manifest, descriptor) || len(strings.TrimSpace(descriptor.SHA256)) != 64 || descriptor.SizeBytes <= 0 {
		return runArchiveUnreadableErrorf("archive device artifact %s does not match its manifest entry", descriptor.Name)
	}
	return nil
}

// openArchiveObjectBucket opens an archive's object bucket (tests replace
// it with a local bucket).
var openArchiveObjectBucket = func(ctx context.Context, backend archiveBackendRuntime) (*blob.Bucket, error) {
	return backend.openBucket(ctx)
}

// lazyArchiveFetchLocks serialize fetches of one file (striped by path).
var lazyArchiveFetchLocks [64]sync.Mutex

func lazyArchiveFetchLock(path string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(path))
	return &lazyArchiveFetchLocks[h.Sum32()%uint32(len(lazyArchiveFetchLocks))]
}

// ensureLazyArchiveArtifact makes an object-store archive's device file
// local in its materialized directory (record.ArchivePath, held by the
// caller's lease): it downloads that one object, checks its size and
// SHA-256 against the descriptor, and only then gives it its name. The
// verified file is remembered, so serving it does not hash it again. A
// local copy of another size than the descriptor's is fetched again. A
// filesystem archive's files are already local. A fetch is noted on lease
// (when given), so its Release bounds the cache.
func ensureLazyArchiveArtifact(ctx context.Context, record *storage.RunArchiveRecord, descriptor RunArchiveArtifact, lease *archiveMaterializationLease) error {
	if record == nil || archiveRecordBackend(record) == archiveBackendFilesystem {
		return nil
	}
	path, err := archiveArtifactPath(record.ArchivePath, descriptor.Name)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() == descriptor.SizeBytes {
		return nil
	}
	lock := lazyArchiveFetchLock(path)
	lock.Lock()
	defer lock.Unlock()
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() == descriptor.SizeBytes {
		return nil
	}
	backend, err := archiveMaterializationRuntime(currentArchiveBackend(), record)
	if err != nil {
		return err
	}
	bucket, err := openArchiveObjectBucket(ctx, backend)
	if err != nil {
		return markRunArchiveReadRetryable(err)
	}
	defer bucket.Close()
	tempName, err := archiveTemporaryName(filepath.Dir(descriptor.Name), filepath.Base(descriptor.Name))
	if err != nil {
		return err
	}
	tempPath, err := archiveArtifactPath(record.ArchivePath, tempName)
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tempPath)
		}
	}()
	written, err := downloadArchiveObjectToFile(ctx, bucket, backend.objectKey(record.TestID, descriptor.Name), record.ArchivePath, tempName, descriptor.SizeBytes)
	if err != nil {
		return fmt.Errorf("download archive device artifact %s: %w", descriptor.Name, err)
	}
	if written != descriptor.SizeBytes {
		return runArchiveUnreadableErrorf("archive device artifact %s size %d does not match expected %d", descriptor.Name, written, descriptor.SizeBytes)
	}
	noteDeviceArtifactHash()
	actual, err := sha256FileContext(ctx, tempPath)
	if err != nil {
		return err
	}
	if !strings.EqualFold(actual, descriptor.SHA256) {
		return runArchiveUnreadableErrorf("archive device artifact %s SHA-256 does not match manifest", descriptor.Name)
	}
	if err := os.Chmod(tempPath, deviceArtifactFileMode); err != nil {
		// A volume that refuses the change keeps the file, readable as before.
		slog.Warn("could not restrict a device artifact's permissions", "artifact", descriptor.Name, "error", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	keep = true
	_ = syncArchiveDirectory(filepath.Dir(path))
	if info, err := os.Lstat(path); err == nil {
		deviceArtifactVerified.add(deviceArtifactVerifiedKey(record.ArchivePath, descriptor.Name, descriptor.SHA256, info.Size(), info.ModTime()), info)
	}
	growArchiveMaterializationCacheMarker(record.ArchivePath, written)
	lease.noteLazyDownload()
	return nil
}

// growArchiveMaterializationCacheMarker adds a lazily fetched file's bytes
// to a cache entry's recorded size, so eviction accounts for them. A
// directory without a marker (not a reader cache) is left alone.
func growArchiveMaterializationCacheMarker(cacheRoot string, delta int64) {
	if strings.TrimSpace(cacheRoot) == "" || delta <= 0 {
		return
	}
	lock := archiveCacheMarkerLock(cacheRoot)
	lock.Lock()
	defer lock.Unlock()
	root, err := openArchiveDirectoryNoSymlink(cacheRoot)
	if err != nil {
		return
	}
	defer root.Close()
	data, _, err := readArchiveFileAtRootLimitedContext(context.Background(), root, archiveMaterializationCacheMarkerSuffix, 4<<10)
	if err != nil {
		return
	}
	var marker archiveMaterializationCacheMarker
	if err := json.Unmarshal(data, &marker); err != nil || marker.Version != archiveMaterializationCacheMarkerVersion || marker.SizeBytes < 0 {
		return
	}
	_ = writeArchiveMaterializationCacheMarkerAt(root, marker.SizeBytes+delta, time.Now().UTC())
}

// archiveCacheMarkerLocks serialize the read-and-rewrite of a cache
// entry's marker (touch and growth), one per cache root (striped).
var archiveCacheMarkerLocks [64]sync.Mutex

func archiveCacheMarkerLock(cacheRoot string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(filepath.Clean(cacheRoot)))
	return &archiveCacheMarkerLocks[h.Sum32()%uint32(len(archiveCacheMarkerLocks))]
}

// archiveCacheHitMemo remembers reader caches validated on a hit, by cache
// directory and manifest digest, with the manifest file's identity: a
// later hit on the same, unreplaced directory is not hashed again. A
// re-materialization replaces the directory, so its manifest is a new
// file. The admitted byte limit is part of the key: a lower limit checks
// the cache again. (The cache marker is rewritten on every hit, so its
// time cannot key the memo.)
type archiveCacheHitMemo struct {
	mu      sync.Mutex
	entries map[string]os.FileInfo
}

const maxArchiveCacheHitMemo = 1024

var archiveCacheHits = &archiveCacheHitMemo{entries: map[string]os.FileInfo{}}

func archiveCacheHitKey(localRoot, manifestSHA256 string, maximumBytes int64) string {
	return fmt.Sprintf("%s\x00%s\x00%d", localRoot, strings.ToLower(strings.TrimSpace(manifestSHA256)), maximumBytes)
}

func (m *archiveCacheHitMemo) valid(localRoot, manifestSHA256, manifestPath string, maximumBytes int64) bool {
	// A cleaned cache path never keeps a "..", so one names a parent.
	if strings.TrimSpace(manifestSHA256) == "" || strings.Contains(manifestPath, "..") {
		return false
	}
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	known, ok := m.entries[archiveCacheHitKey(localRoot, manifestSHA256, maximumBytes)]
	return ok && os.SameFile(known, info) && known.ModTime().Equal(info.ModTime()) && known.Size() == info.Size()
}

func (m *archiveCacheHitMemo) remember(localRoot, manifestSHA256, manifestPath string, maximumBytes int64) {
	if strings.TrimSpace(manifestSHA256) == "" || strings.Contains(manifestPath, "..") {
		return
	}
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) >= maxArchiveCacheHitMemo {
		clear(m.entries)
	}
	m.entries[archiveCacheHitKey(localRoot, manifestSHA256, maximumBytes)] = info
}

func (m *archiveCacheHitMemo) forget(localRoot string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := localRoot + "\x00"
	for key := range m.entries {
		if strings.HasPrefix(key, prefix) {
			delete(m.entries, key)
		}
	}
}
