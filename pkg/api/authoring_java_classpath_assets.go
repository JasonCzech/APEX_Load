package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/convert/enterprisearchive"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/javarunner"
	"gocloud.dev/blob"
)

const maxJavaClasspathReviewTotalBytes int64 = 512 << 20

// Review attachment is a narrowly authorized delta to an imported Java draft.
// It does not change the credential fingerprint contract: compare against the
// trusted baseline with its original assets, then reattach verified bindings.
func (s *Server) prepareAuthoringJavaClasspathAttestation(submitted, trusted *dsl.Script) (*dsl.Script, []dsl.JavaClasspathAsset, error) {
	if submitted == nil || trusted == nil || !strings.EqualFold(strings.TrimSpace(submitted.Protocol), "java_vuser") || !strings.EqualFold(strings.TrimSpace(trusted.Protocol), "java_vuser") || normalizeProjectID(submitted.ProjectID) != normalizeProjectID(trusted.ProjectID) {
		return nil, nil, errImportDraftAttestationInvalid
	}
	unchanged := len(submitted.Config.JavaVuser.ClasspathAssets) == 0 && len(trusted.Config.JavaVuser.ClasspathAssets) == 0 ||
		reflect.DeepEqual(submitted.Config.JavaVuser.ClasspathAssets, trusted.Config.JavaVuser.ClasspathAssets)
	if !config.JavaClasspathUploadEnabled() {
		// Existing attested evidence remains reviewable after an operator turns
		// uploads off. No binding delta or runner privilege is authorized.
		if !unchanged {
			return nil, nil, errImportDraftAttestationInvalid
		}
	} else if err := s.validateAuthoringJavaClasspathAssets(submitted, trusted.Config.JavaVuser.Classpath); err != nil {
		return nil, nil, errImportDraftAttestationInvalid
	}
	assets := append([]dsl.JavaClasspathAsset(nil), submitted.Config.JavaVuser.ClasspathAssets...)
	candidate := cloneScriptDefinition(submitted)
	if candidate == nil {
		return nil, nil, errImportDraftAttestationInvalid
	}
	candidate.Config.JavaVuser.ClasspathAssets = append([]dsl.JavaClasspathAsset(nil), trusted.Config.JavaVuser.ClasspathAssets...)
	return candidate, assets, nil
}

// Credential-set equality alone permits some ordinary import repairs. The
// authoring attachment exception must prove that every other executable field
// is still the exact server-owned baseline after secret reconciliation.
func verifyAuthoringJavaClasspathBaseline(submitted, trusted *dsl.Script) error {
	current, err := fullImportDraftExecutionDigest(submitted)
	if err != nil {
		return errImportDraftAttestationInvalid
	}
	baseline, err := fullImportDraftExecutionDigest(trusted)
	if err != nil || current != baseline {
		return errImportDraftAttestationInvalid
	}
	return nil
}

// A saved review's existing bindings remain inert evidence even if uploads
// are subsequently disabled. A PUT may change them only through the same
// exact-entry, project-owned content verification used by creation. Protocol
// transitions and activation cannot promote ignored or stale evidence.
func (s *Server) validateAuthoringJavaClasspathAssetMutation(submitted, trusted *dsl.Script) error {
	if submitted == nil {
		return fmt.Errorf("Java classpath attachment draft is required")
	}
	current := submitted.Config.JavaVuser.ClasspathAssets
	if trusted == nil && len(current) == 0 {
		return nil
	}
	if trusted != nil {
		prior := trusted.Config.JavaVuser.ClasspathAssets
		if len(current) == 0 && len(prior) == 0 {
			return nil
		}
		unchangedJavaFamily := strings.EqualFold(strings.TrimSpace(submitted.Protocol), "java_vuser") && strings.EqualFold(strings.TrimSpace(trusted.Protocol), "java_vuser")
		unchangedClasspath := len(submitted.Config.JavaVuser.Classpath) == 0 && len(trusted.Config.JavaVuser.Classpath) == 0 || reflect.DeepEqual(submitted.Config.JavaVuser.Classpath, trusted.Config.JavaVuser.Classpath)
		unchangedProject := normalizeProjectID(submitted.ProjectID) == normalizeProjectID(trusted.ProjectID)
		activating := submitted.Config.JavaVuser.Enabled && !trusted.Config.JavaVuser.Enabled
		if unchangedJavaFamily && unchangedClasspath && unchangedProject && !activating && reflect.DeepEqual(current, prior) {
			return nil
		}
	}
	if !config.JavaClasspathUploadEnabled() {
		return fmt.Errorf("Java classpath attachments are not available")
	}
	return s.validateAuthoringJavaClasspathAssets(submitted, submitted.Config.JavaVuser.Classpath)
}

func (s *Server) validateAuthoringJavaClasspathAssets(script *dsl.Script, classpath []string) error {
	if script == nil || len(script.Config.JavaVuser.ClasspathAssets) == 0 {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(script.Protocol), "java_vuser") || !config.JavaClasspathUploadEnabled() || len(script.Config.JavaVuser.ClasspathAssets) > javarunner.MaxClasspathEntries {
		return fmt.Errorf("Java classpath attachments are not available")
	}
	entries := make(map[string]bool, len(classpath))
	for _, entry := range classpath {
		entries[entry] = true
	}
	seen := make(map[string]bool)
	var total int64
	manifestDigest := scriptJavaSourceManifestDigest(script)
	for i := range script.Config.JavaVuser.ClasspathAssets {
		asset := &script.Config.JavaVuser.ClasspathAssets[i]
		if !entries[asset.Entry] || seen[asset.Entry] || asset.StagedAsset != "" || asset.SizeBytes < 4 || asset.SizeBytes > fileasset.MaxJarBytes || asset.SizeBytes > maxJavaClasspathReviewTotalBytes-total {
			return fmt.Errorf("Java classpath attachment does not match an exact declared entry or exceeds its limits")
		}
		seen[asset.Entry] = true
		total += asset.SizeBytes
		s.materializeJavaClasspathCapabilityIfMissing(script.ProjectID, asset)
		if err := s.verifyAuthoringJavaClasspathCapability(script.ProjectID, *asset); err != nil {
			return err
		}
		if asset.CompiledFrom == "" {
			continue
		}
		// A compiled jar is the script's own classes, built from the source
		// manifest this draft was reviewed with.
		if asset.Entry != enterprisearchive.JavaVuserScriptClassesEntry || manifestDigest != "" && asset.CompiledFrom != manifestDigest {
			return fmt.Errorf("Java classpath attachment was compiled from different source than this script's")
		}
		if err := verifyJavaCompiledProvenance(*asset); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) replicateJavaClasspathCapability(ctx context.Context, projectID, storedPath string, jarBytes []byte, compiledFrom string) error {
	if s == nil || len(jarBytes) == 0 || strings.TrimSpace(storedPath) == "" {
		return nil
	}
	return s.replicateJavaClasspathCapabilityStream(ctx, projectID, storedPath, bytes.NewReader(jarBytes), int64(len(jarBytes)), compiledFrom)
}

func (s *Server) replicateJavaClasspathCapabilityFile(ctx context.Context, projectID, storedPath, compiledFrom string) error {
	if s == nil || strings.TrimSpace(storedPath) == "" {
		return nil
	}
	f, err := os.Open(filepath.Clean(storedPath))
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > fileasset.MaxJarBytes {
		return fmt.Errorf("java classpath asset exceeds bounds")
	}
	return s.replicateJavaClasspathCapabilityStream(ctx, projectID, storedPath, io.LimitReader(f, info.Size()), info.Size(), compiledFrom)
}

func (s *Server) replicateJavaClasspathCapabilityStream(ctx context.Context, projectID, storedPath string, r io.Reader, sizeBytes int64, compiledFrom string) error {
	if s == nil || r == nil || sizeBytes <= 0 || sizeBytes > fileasset.MaxJarBytes || strings.TrimSpace(storedPath) == "" {
		return nil
	}
	projectDir, err := fileasset.ProjectAssetDir(s.importAssetDir, normalizeProjectID(projectID))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(projectDir, filepath.Clean(storedPath))
	if err != nil || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("invalid java classpath asset path")
	}
	relSlash := filepath.ToSlash(rel)
	namespace, err := fileasset.ProjectAssetNamespace(normalizeProjectID(projectID))
	if err != nil {
		return err
	}
	backend := currentArchiveBackend()
	if backend.Backend != archiveBackendFilesystem {
		if ctx == nil {
			ctx = context.Background()
		}
		timeout := max(5*time.Minute, configuredArchiveMaterializationTimeout())
		opCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		bucket, err := backend.openBucket(opCtx)
		if err != nil {
			return err
		}
		defer bucket.Close()
		jarKey := joinArchiveURI(backend.Prefix, "import-assets", "v1", namespace, "java-classpath", relSlash)
		if compiledFrom != "" {
			if err := bucket.WriteAll(opCtx, jarKey+javaCompileProvenanceSuffix, []byte(compiledFrom), &blob.WriterOptions{ContentType: "text/plain; charset=utf-8"}); err != nil {
				return err
			}
		}
		bw, err := bucket.NewWriter(opCtx, jarKey, &blob.WriterOptions{ContentType: "application/java-archive"})
		if err != nil {
			if compiledFrom != "" {
				deleteJavaClasspathObjectsWithGrace(opCtx, bucket, jarKey+javaCompileProvenanceSuffix)
			}
			return err
		}
		written, copyErr := io.Copy(bw, io.LimitReader(r, sizeBytes+1))
		closeErr := bw.Close()
		cleanupKeys := []string{jarKey}
		if compiledFrom != "" {
			cleanupKeys = append(cleanupKeys, jarKey+javaCompileProvenanceSuffix)
		}
		if copyErr != nil {
			deleteJavaClasspathObjectsWithGrace(opCtx, bucket, cleanupKeys...)
			return copyErr
		}
		if closeErr != nil {
			deleteJavaClasspathObjectsWithGrace(opCtx, bucket, cleanupKeys...)
			return closeErr
		}
		if written != sizeBytes {
			deleteJavaClasspathObjectsWithGrace(opCtx, bucket, cleanupKeys...)
			return fmt.Errorf("short write replicating java classpath asset")
		}
		return nil
	}
	if strings.TrimSpace(backend.LocalRoot) == "" {
		return nil
	}
	mirrorPath := filepath.Join(backend.LocalRoot, "_import_java_classpath", namespace, filepath.FromSlash(relSlash))
	if compiledFrom != "" {
		if err := writeAtomicFileBytes(mirrorPath+javaCompileProvenanceSuffix, []byte(compiledFrom), 0o600); err != nil {
			return err
		}
	}
	written, err := writeAtomicFileFromReader(mirrorPath, r, fileasset.MaxJarBytes, 0o600)
	if err != nil {
		if compiledFrom != "" {
			_ = os.Remove(mirrorPath + javaCompileProvenanceSuffix)
		}
		return err
	}
	if written != sizeBytes {
		_ = os.Remove(mirrorPath)
		if compiledFrom != "" {
			_ = os.Remove(mirrorPath + javaCompileProvenanceSuffix)
		}
		return fmt.Errorf("short write mirroring java classpath asset")
	}
	return nil
}

func deleteJavaClasspathObjectsWithGrace(opCtx context.Context, bucket *blob.Bucket, keys ...string) {
	if bucket == nil || len(keys) == 0 {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), 10*time.Second)
	defer cancel()
	for _, key := range keys {
		if strings.TrimSpace(key) == "" {
			continue
		}
		_ = bucket.Delete(cleanupCtx, key)
	}
}

func (s *Server) materializeJavaClasspathCapabilityIfMissing(projectID string, asset *dsl.JavaClasspathAsset) {
	if s == nil || asset == nil {
		return
	}
	ref, err := url.Parse(strings.TrimSpace(asset.StorageRef))
	if err != nil || ref.Scheme != "file" || ref.Host != "" || ref.User != nil || ref.RawQuery != "" || ref.Fragment != "" || !filepath.IsAbs(ref.Path) || filepath.Clean(ref.Path) != ref.Path {
		return
	}
	projectDir, err := fileasset.ProjectAssetDir(s.importAssetDir, normalizeProjectID(projectID))
	if err != nil {
		return
	}
	cleanedRefPath := filepath.Clean(ref.Path)
	if rel, relErr := filepath.Rel(projectDir, cleanedRefPath); relErr == nil && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, "..") {
		if info, statErr := os.Stat(cleanedRefPath); statErr == nil && info.Mode().IsRegular() {
			if asset.CompiledFrom == "" {
				return
			}
			if _, provErr := os.Stat(cleanedRefPath + javaCompileProvenanceSuffix); provErr == nil {
				return
			}
		}
	}
	namespace, err := fileasset.ProjectAssetNamespace(normalizeProjectID(projectID))
	if err != nil {
		return
	}
	slashPath := filepath.ToSlash(cleanedRefPath)
	marker := "/" + namespace + "/"
	idx := strings.LastIndex(slashPath, marker)
	if idx < 0 {
		return
	}
	relSlash := strings.TrimPrefix(slashPath[idx+len(marker):], "/")
	parts := strings.Split(relSlash, "/")
	if len(parts) != 4 || safeImportAssetSegment(parts[0]) != parts[0] || !isLowerHexLen(asset.SHA256, 64) || parts[1] != asset.SHA256[:2] || parts[3] != asset.SHA256 {
		return
	}
	if capBytes, hexErr := hex.DecodeString(parts[2]); hexErr != nil || len(capBytes) != 32 {
		return
	}
	if err := fileasset.RegisterProjectRoot(s.importAssetDir); err != nil {
		return
	}
	localPath := filepath.Join(projectDir, filepath.FromSlash(relSlash))
	backend := currentArchiveBackend()
	if backend.Backend != archiveBackendFilesystem {
		timeout := max(5*time.Minute, configuredArchiveMaterializationTimeout())
		opCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		bucket, openErr := backend.openBucket(opCtx)
		if openErr != nil {
			return
		}
		defer bucket.Close()
		jarKey := joinArchiveURI(backend.Prefix, "import-assets", "v1", namespace, "java-classpath", relSlash)
		var compiledFrom []byte
		if asset.CompiledFrom != "" {
			pr, provErr := bucket.NewReader(opCtx, jarKey+javaCompileProvenanceSuffix, nil)
			if provErr != nil {
				return
			}
			provData, provReadErr := io.ReadAll(io.LimitReader(pr, 1025))
			provCloseErr := pr.Close()
			if provReadErr != nil || provCloseErr != nil || len(provData) == 0 || len(provData) > 1024 || string(provData) != asset.CompiledFrom {
				return
			}
			compiledFrom = provData
		}
		br, readErr := bucket.NewReader(opCtx, jarKey, nil)
		if readErr != nil {
			return
		}
		defer br.Close()
		if br.Size() >= 0 && br.Size() > fileasset.MaxJarBytes {
			return
		}
		if _, err := materializeVerifiedFileAndSidecarFromReader(localPath, asset.SHA256, fileasset.MaxJarBytes, br, javaCompileProvenanceSuffix, compiledFrom); err != nil {
			return
		}
	} else if strings.TrimSpace(backend.LocalRoot) != "" {
		mirrorPath := filepath.Join(backend.LocalRoot, "_import_java_classpath", namespace, filepath.FromSlash(relSlash))
		var compiledFrom []byte
		if asset.CompiledFrom != "" {
			pf, provOpenErr := os.Open(mirrorPath + javaCompileProvenanceSuffix)
			if provOpenErr != nil {
				return
			}
			provData, provReadErr := io.ReadAll(io.LimitReader(pf, 1025))
			provCloseErr := pf.Close()
			if provReadErr != nil || provCloseErr != nil || len(provData) == 0 || len(provData) > 1024 || string(provData) != asset.CompiledFrom {
				return
			}
			compiledFrom = provData
		}
		f, openErr := os.Open(mirrorPath)
		if openErr != nil {
			return
		}
		defer f.Close()
		info, statErr := f.Stat()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > fileasset.MaxJarBytes {
			return
		}
		if _, err := materializeVerifiedFileAndSidecarFromReader(localPath, asset.SHA256, fileasset.MaxJarBytes, io.LimitReader(f, info.Size()), javaCompileProvenanceSuffix, compiledFrom); err != nil {
			return
		}
	} else {
		return
	}
	asset.StorageRef = (&url.URL{Scheme: "file", Path: localPath}).String()
}

func materializeVerifiedFileAndSidecarFromReader(localPath, expectedSHA256 string, maxBytes int64, r io.Reader, sidecarSuffix string, sidecarBytes []byte) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(localPath), 0o700); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(localPath), ".java-asset-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	wroteSidecar := false
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
			if wroteSidecar {
				_ = os.Remove(localPath + sidecarSuffix)
			}
		}
	}()
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(r, maxBytes+1))
	if err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if written == 0 || written > maxBytes {
		_ = tmp.Close()
		return 0, fmt.Errorf("file asset size %d outside bounds (1..%d)", written, maxBytes)
	}
	if expectedSHA256 != "" && hex.EncodeToString(hasher.Sum(nil)) != expectedSHA256 {
		_ = tmp.Close()
		return 0, fmt.Errorf("file asset digest mismatch")
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if sidecarSuffix != "" && len(sidecarBytes) > 0 {
		if err := writeAtomicFileBytes(localPath+sidecarSuffix, sidecarBytes, 0o600); err != nil {
			return 0, err
		}
		wroteSidecar = true
	}
	if err := os.Rename(tmpName, localPath); err != nil {
		return 0, err
	}
	cleanup = false
	return written, nil
}

func writeAtomicFileFromReader(path string, r io.Reader, maxBytes int64, perm os.FileMode) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".java-asset-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	written, err := io.Copy(tmp, io.LimitReader(r, maxBytes+1))
	if err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if written > maxBytes {
		_ = tmp.Close()
		return 0, fmt.Errorf("file asset exceeds %d byte limit", maxBytes)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return 0, err
	}
	cleanup = false
	return written, nil
}

func writeAtomicFileBytes(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".java-asset-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Server) verifyAuthoringJavaClasspathCapability(projectID string, asset dsl.JavaClasspathAsset) error {
	invalid := func() error { return fmt.Errorf("Java classpath attachment is not a valid project-owned uploaded JAR") }
	decoded, err := hex.DecodeString(asset.SHA256)
	if err != nil || len(decoded) != sha256.Size || asset.SHA256 != strings.ToLower(asset.SHA256) {
		return invalid()
	}
	ref, err := url.Parse(asset.StorageRef)
	if err != nil || ref.Scheme != "file" || ref.Host != "" || ref.User != nil || ref.RawQuery != "" || ref.Fragment != "" || !filepath.IsAbs(ref.Path) || filepath.Clean(ref.Path) != ref.Path {
		return invalid()
	}
	projectDir, err := fileasset.ProjectAssetDir(s.importAssetDir, normalizeProjectID(projectID))
	if err != nil {
		return invalid()
	}
	rel, err := filepath.Rel(projectDir, ref.Path)
	if err != nil || filepath.IsAbs(rel) {
		return invalid()
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 4 || safeImportAssetSegment(parts[0]) != parts[0] || parts[1] != asset.SHA256[:2] || parts[3] != asset.SHA256 {
		return invalid()
	}
	capability, err := hex.DecodeString(parts[2])
	if err != nil || len(capability) != 32 {
		return invalid()
	}
	// os.Root confines symlinks as well as lexical paths to this exact project's
	// server-owned upload namespace. Generic allowed file roots are insufficient.
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return invalid()
	}
	defer root.Close()
	file, err := root.Open(rel)
	if err != nil {
		return invalid()
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != asset.SizeBytes {
		return invalid()
	}
	header := make([]byte, 4)
	if _, err := io.ReadFull(file, header); err != nil || !reflect.DeepEqual(header, jarLocalFileHeaderSignature) {
		return invalid()
	}
	hasher := sha256.New()
	_, _ = hasher.Write(header)
	copied, err := io.Copy(hasher, io.LimitReader(file, asset.SizeBytes-4+1))
	if err != nil || copied != asset.SizeBytes-4 || hex.EncodeToString(hasher.Sum(nil)) != asset.SHA256 {
		return invalid()
	}
	return nil
}
