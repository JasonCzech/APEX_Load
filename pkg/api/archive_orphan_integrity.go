package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

// Recovery must verify existing evidence before adjunct generation can compute
// new descriptors. All payload reads stay relative to the inspected directory.
//
// backend is the archive backend the directory is recovered for: on an
// object store, device files are checked against their manifest entry
// only (their digest is checked when they are fetched or served); on the
// filesystem they are hashed like any other file.
func validateOrphanArchiveArtifacts(ctx context.Context, root *os.Root, manifest *RunArchiveManifest, total int64, backend string) error {
	names, err := materializationArtifactNames(manifest)
	if err != nil {
		return err
	}
	descriptors := make(map[string]RunArchiveArtifact, len(manifest.Artifacts))
	for _, artifact := range manifest.Artifacts {
		name, err := requiredArchiveArtifactName("artifacts.name", artifact.Name)
		if err != nil {
			return err
		}
		if _, ok := descriptors[name]; ok {
			return fmt.Errorf("duplicate orphan artifact %q", name)
		}
		descriptors[name] = artifact
	}
	limit := configuredArchiveMaterializationMaxBytes()
	if total > limit {
		return fmt.Errorf("orphan archive exceeds verification limit")
	}
	lazy := lazyArchiveArtifactsForBackend(backend, manifest)
	for _, name := range names {
		if name == runArchiveManifestFileName {
			continue
		}
		// Device files are checked against their manifest entry only; their
		// digest is checked when they are fetched or served.
		if descriptor, isLazy := lazy[name]; isLazy {
			if err := checkLazyArchiveArtifact(manifest, descriptor); err != nil {
				return err
			}
			continue
		}
		descriptor, ok := descriptors[name]
		digest, err := hex.DecodeString(descriptor.SHA256)
		if !ok || err != nil || len(digest) != sha256.Size || descriptor.SizeBytes < 0 || descriptor.SizeBytes > limit-total {
			return fmt.Errorf("orphan artifact %q lacks a bounded integrity descriptor", name)
		}
		file, info, err := openArchiveArtifactForReadAt(root, name)
		if err != nil {
			return err
		}
		if info.Size() != descriptor.SizeBytes {
			_ = file.Close()
			return fmt.Errorf("orphan artifact %q size mismatch", name)
		}
		hash := sha256.New()
		n, err := copyArchiveArtifactContext(ctx, hash, io.LimitReader(file, descriptor.SizeBytes+1))
		_ = file.Close()
		if err != nil {
			return err
		}
		if n != descriptor.SizeBytes || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), descriptor.SHA256) {
			return fmt.Errorf("orphan artifact %q hash mismatch", name)
		}
		total += n
	}
	return ctx.Err()
}
