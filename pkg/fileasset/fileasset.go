package fileasset

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type StorageRefOpener func(ref string, maxBytes int64) (io.ReadCloser, error)

type missingFileResolverEntry struct {
	key string
	fn  func(rawPath string) (string, error)
}

const maxMissingFileResolvers = 64

var (
	storageRefOpenerMu    sync.RWMutex
	storageRefOpeners     = map[string]StorageRefOpener{}
	missingFileResolverMu sync.RWMutex
	missingFileResolvers  []missingFileResolverEntry
)

// RegisterMissingFileResolver registers a callback invoked when a file://
// asset reference points to a path missing on this controller (e.g. saved by
// another replica with pod-local importAssetDir). Resolvers are checked newest-first.
func RegisterMissingFileResolver(fn func(rawPath string) (string, error)) {
	RegisterMissingFileResolverForKey("", fn)
}

// RegisterMissingFileResolverForKey registers a bounded, deduplicated missing-file
// resolver keyed by root path or identity so repeated server initializations replace
// their prior entry rather than growing unboundedly.
func RegisterMissingFileResolverForKey(key string, fn func(rawPath string) (string, error)) {
	if fn == nil {
		return
	}
	trimmedKey := strings.TrimSpace(key)
	missingFileResolverMu.Lock()
	defer missingFileResolverMu.Unlock()
	if trimmedKey != "" {
		filtered := missingFileResolvers[:0]
		for _, entry := range missingFileResolvers {
			if entry.key == trimmedKey {
				continue
			}
			filtered = append(filtered, entry)
		}
		missingFileResolvers = filtered
	}
	missingFileResolvers = append(missingFileResolvers, missingFileResolverEntry{key: trimmedKey, fn: fn})
	if len(missingFileResolvers) > maxMissingFileResolvers {
		excess := len(missingFileResolvers) - maxMissingFileResolvers
		missingFileResolvers = append([]missingFileResolverEntry(nil), missingFileResolvers[excess:]...)
	}
}

func resolveMissingFile(rawPath string) (string, error) {
	missingFileResolverMu.RLock()
	resolvers := append([]missingFileResolverEntry(nil), missingFileResolvers...)
	missingFileResolverMu.RUnlock()
	var lastErr error
	for i := len(resolvers) - 1; i >= 0; i-- {
		resolved, err := resolvers[i].fn(rawPath)
		if err != nil {
			if lastErr == nil {
				lastErr = err
			}
			continue
		}
		if strings.TrimSpace(resolved) != "" {
			if _, statErr := os.Stat(resolved); statErr == nil {
				return resolved, nil
			}
		}
	}
	return "", lastErr
}

func RegisterStorageRefOpener(scheme string, opener StorageRefOpener) error {
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme == "" || scheme == "file" || opener == nil {
		return fmt.Errorf("non-file storage_ref scheme and opener are required")
	}
	storageRefOpenerMu.Lock()
	storageRefOpeners[scheme] = opener
	storageRefOpenerMu.Unlock()
	return nil
}

const (
	MaxBytes           int64 = 50 << 20
	MaxCredentialBytes int64 = 4 << 20
	// MaxJarBytes bounds a single user-uploaded Java Vuser classpath JAR. It is
	// deliberately larger than MaxBytes (which fences ordinary data-source
	// reads) and is used only by the classpath materializer and distributed
	// stager via the *Limited helpers. The global MaxBytes is unchanged.
	MaxJarBytes int64 = 256 << 20
	// MaxAppBytes bounds one uploaded mobile app (.apk or .ipa), read only
	// to send it to the device cloud a script names.
	MaxAppBytes int64 = 256 << 20
)

var (
	rootsMu      sync.RWMutex
	allowedRoots = make(map[string]struct{})
	projectRoots = make(map[string]struct{})
)

func init() {
	_ = RegisterProjectRoot(DefaultImportAssetDir())
}

func DefaultImportAssetDir() string {
	return filepath.Join(os.TempDir(), "apexload-import-assets")
}

func RegisterRoot(root string) error {
	normalized, err := normalizeRoot(root)
	if err != nil {
		return err
	}
	rootsMu.Lock()
	allowedRoots[normalized] = struct{}{}
	rootsMu.Unlock()
	return nil
}

// RegisterProjectRoot registers a file-asset root whose contents are partitioned
// by project. Paths under one of these roots remain ordinary file:// references,
// but callers validating a script must use ValidatePathForProject or
// ValidateStorageRefForProject so a reference cannot cross project boundaries.
func RegisterProjectRoot(root string) error {
	normalized, err := normalizeRoot(root)
	if err != nil {
		return err
	}
	rootsMu.Lock()
	allowedRoots[normalized] = struct{}{}
	projectRoots[normalized] = struct{}{}
	rootsMu.Unlock()
	return nil
}

// ProjectAssetDir returns the collision-free namespace used for one project's
// imported assets. The project identifier is hashed so arbitrary identifiers
// cannot introduce path separators or collide after lossy sanitization.
func ProjectAssetDir(root, projectID string) (string, error) {
	normalized, err := normalizeRoot(root)
	if err != nil {
		return "", err
	}
	namespace, err := projectAssetNamespace(projectID)
	if err != nil {
		return "", err
	}
	return filepath.Join(normalized, "projects", namespace), nil
}

func ProjectAssetNamespace(projectID string) (string, error) {
	return projectAssetNamespace(projectID)
}

func ValidateStorageRef(ref string) (string, error) {
	if parsed, err := url.Parse(strings.TrimSpace(ref)); err == nil && parsed.Scheme != "" && parsed.Scheme != "file" {
		scheme := strings.ToLower(parsed.Scheme)
		storageRefOpenerMu.RLock()
		_, registered := storageRefOpeners[scheme]
		storageRefOpenerMu.RUnlock()
		// asset:// is a durable, built-in reference type. Validation must not
		// depend on whether this process is the controller that registered the
		// object-store opener (generators and offline validators do not).
		if scheme != "asset" && !registered {
			return "", fmt.Errorf("unsupported storage_ref scheme %q", parsed.Scheme)
		}
		if parsed.Host == "" || strings.Trim(parsed.Path, "/") == "" {
			return "", fmt.Errorf("%s storage_ref requires project namespace and asset id", parsed.Scheme)
		}
		return ref, nil
	}
	path, err := storageRefPath(ref)
	if err != nil {
		return "", err
	}
	return ValidatePath(path)
}

// ValidateStorageRefForProject validates a file:// reference and, when the file
// lives below a project-scoped root, verifies that it belongs to projectID.
func ValidateStorageRefForProject(ref, projectID string) (string, error) {
	return ValidateStorageRefForProjectLimited(ref, projectID, MaxBytes)
}

// ValidateStorageRefForProjectLimited is ValidateStorageRefForProject for an
// asset class with its own size limit (MaxAppBytes).
func ValidateStorageRefForProjectLimited(ref, projectID string, maxBytes int64) (string, error) {
	if parsed, err := url.Parse(strings.TrimSpace(ref)); err == nil && parsed.Scheme == "asset" {
		if _, err := ValidateStorageRef(ref); err != nil {
			return "", err
		}
		namespace, err := projectAssetNamespace(projectID)
		if err != nil {
			return "", err
		}
		if parsed.Host != namespace {
			return "", fmt.Errorf("asset storage_ref does not belong to project %q", projectID)
		}
		return ref, nil
	}
	path, err := storageRefPath(ref)
	if err != nil {
		return "", err
	}
	return validatePathForProjectLimited(path, projectID, maxBytes)
}

func storageRefPath(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("storage_ref is required")
	}
	parsed, err := url.Parse(ref)
	if err != nil {
		return "", fmt.Errorf("parse storage_ref: %w", err)
	}
	if parsed.Scheme != "file" {
		return "", fmt.Errorf("unsupported storage_ref scheme %q", parsed.Scheme)
	}
	if parsed.Host != "" && parsed.Host != "localhost" {
		return "", fmt.Errorf("file storage_ref host must be empty or localhost")
	}
	if strings.TrimSpace(parsed.Path) == "" {
		return "", fmt.Errorf("file storage_ref path is required")
	}
	cleaned := filepath.Clean(parsed.Path)
	if !pathWithinAllowedRoots(cleaned, allowedRootPaths()) {
		if resolved, resErr := resolveMissingFile(parsed.Path); resErr == nil && resolved != "" {
			return resolved, nil
		}
	} else if _, statErr := os.Stat(cleaned); statErr != nil {
		if resolved, resErr := resolveMissingFile(parsed.Path); resErr == nil && resolved != "" {
			return resolved, nil
		}
	}
	return parsed.Path, nil
}

func ValidatePath(path string) (string, error) {
	return validatePathLimited(path, MaxBytes)
}

func validatePathLimited(path string, maxBytes int64) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("file asset path must be absolute")
	}
	abs := filepath.Clean(path)
	if !pathWithinAllowedRoots(abs, allowedRootPaths()) {
		if resolved, resErr := resolveMissingFile(path); resErr == nil && strings.TrimSpace(resolved) != "" {
			abs = filepath.Clean(resolved)
		}
	} else if _, statErr := os.Stat(abs); statErr != nil && os.IsNotExist(statErr) {
		if resolved, resErr := resolveMissingFile(path); resErr == nil && strings.TrimSpace(resolved) != "" {
			abs = filepath.Clean(resolved)
		}
	}
	if !pathWithinAllowedRoots(abs, allowedRootPaths()) {
		return "", fmt.Errorf("file asset path %q is outside allowed roots", abs)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve file asset path: %w", err)
	}
	realPath = filepath.Clean(realPath)
	if !pathWithinAllowedRoots(realPath, allowedRootPaths()) {
		return "", fmt.Errorf("file asset path %q resolves outside allowed roots", abs)
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return "", fmt.Errorf("stat file asset %s: %w", abs, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("file asset %s is not a regular file", abs)
	}
	if info.Size() > maxBytes {
		return "", fmt.Errorf("file asset %s exceeds %d byte limit", abs, maxBytes)
	}
	return realPath, nil
}

// ValidatePathForProject performs the ordinary root/symlink/size checks and
// additionally fences paths below a registered project root to projectID.
func ValidatePathForProject(path, projectID string) (string, error) {
	return validatePathForProjectLimited(path, projectID, MaxBytes)
}

func validatePathForProjectLimited(path, projectID string, maxBytes int64) (string, error) {
	realPath, err := validatePathLimited(path, maxBytes)
	if err != nil {
		return "", err
	}
	root := matchingProjectRoot(realPath)
	if root == "" {
		return realPath, nil
	}
	namespace, err := projectAssetNamespace(projectID)
	if err != nil {
		return "", fmt.Errorf("project-scoped file asset: %w", err)
	}
	expectedRoot := filepath.Join(root, "projects", namespace)
	if !pathWithinRoot(realPath, expectedRoot) {
		return "", fmt.Errorf("file asset does not belong to project %q", strings.TrimSpace(projectID))
	}
	return realPath, nil
}

func OpenPath(path string) (io.ReadCloser, error) {
	return OpenPathLimited(path, MaxBytes)
}

// OpenPathLimited is OpenPath with a caller-supplied maximum size. It is used
// for asset classes whose ceiling differs from the default MaxBytes (e.g.
// user-uploaded classpath JARs, which use MaxJarBytes). maxBytes must be
// positive; the root/symlink fencing is identical to OpenPath.
func OpenPathLimited(path string, maxBytes int64) (io.ReadCloser, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("file asset read limit must be positive")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("path is required")
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("file asset path must be absolute")
	}
	abs := filepath.Clean(path)
	for attempt := 0; attempt < 2; attempt++ {
		matched := false
		var lastErr error
		for _, rootPath := range allowedRootPaths() {
			if !pathWithinRoot(abs, rootPath) {
				continue
			}
			matched = true
			root, err := os.OpenRoot(rootPath)
			if err != nil {
				lastErr = err
				continue
			}
			rel, err := filepath.Rel(rootPath, abs)
			if err != nil {
				_ = root.Close()
				lastErr = err
				continue
			}
			f, err := root.Open(rel)
			_ = root.Close()
			if err != nil {
				lastErr = err
				continue
			}
			info, err := f.Stat()
			if err != nil {
				_ = f.Close()
				return nil, fmt.Errorf("stat file asset %s: %w", abs, err)
			}
			if !info.Mode().IsRegular() {
				_ = f.Close()
				return nil, fmt.Errorf("file asset %s is not a regular file", abs)
			}
			if info.Size() > maxBytes {
				_ = f.Close()
				return nil, fmt.Errorf("file asset %s exceeds %d byte limit", abs, maxBytes)
			}
			return f, nil
		}
		if attempt == 0 && (!matched || os.IsNotExist(lastErr)) {
			if resolved, resErr := resolveMissingFile(abs); resErr == nil && strings.TrimSpace(resolved) != "" {
				abs = filepath.Clean(resolved)
				continue
			}
		}
		if !matched {
			return nil, fmt.Errorf("file asset path %q is outside allowed roots", abs)
		}
		return nil, fmt.Errorf("open file asset %s: %w", abs, lastErr)
	}
	return nil, fmt.Errorf("file asset path %q could not be opened", abs)
}

func OpenStorageRef(ref string) (io.ReadCloser, error) {
	return OpenStorageRefLimited(ref, MaxBytes)
}

func OpenStorageRefLimited(ref string, maxBytes int64) (io.ReadCloser, error) {
	parsed, parseErr := url.Parse(strings.TrimSpace(ref))
	if parseErr == nil && parsed.Scheme != "" && parsed.Scheme != "file" {
		storageRefOpenerMu.RLock()
		opener := storageRefOpeners[strings.ToLower(parsed.Scheme)]
		storageRefOpenerMu.RUnlock()
		if opener == nil {
			return nil, fmt.Errorf("unsupported storage_ref scheme %q", parsed.Scheme)
		}
		return opener(ref, maxBytes)
	}
	path, err := storageRefPath(ref)
	if err != nil {
		return nil, err
	}
	return OpenPathLimited(path, maxBytes)
}

// OpenProjectStorageRefLimited opens a file:// asset of projectID, with the
// fences of ValidateStorageRefForProject and a caller-supplied maximum size.
func OpenProjectStorageRefLimited(ref, projectID string, maxBytes int64) (io.ReadCloser, error) {
	path, err := storageRefPath(ref)
	if err != nil {
		return nil, err
	}
	if path, err = validatePathForProjectLimited(path, projectID, maxBytes); err != nil {
		return nil, err
	}
	return OpenPathLimited(path, maxBytes)
}

func ReadPathLimited(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 || maxBytes > MaxBytes {
		return nil, fmt.Errorf("file asset read limit must be between 1 and %d bytes", MaxBytes)
	}
	reader, err := OpenPath(path)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read file asset %s: %w", path, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file asset %s exceeds %d byte limit", path, maxBytes)
	}
	return data, nil
}

func ReadCredential(path string) ([]byte, error) {
	return ReadPathLimited(path, MaxCredentialBytes)
}

func ReadAllLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxBytes {
		return nil, fmt.Errorf("file asset exceeds %d byte limit", MaxBytes)
	}
	return data, nil
}

func normalizeRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", fmt.Errorf("file asset root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve file asset root: %w", err)
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("file asset root %s is not a directory", abs)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("stat file asset root %s: %w", abs, err)
	}
	return abs, nil
}

func allowedRootPaths() []string {
	rootsMu.RLock()
	roots := make([]string, 0, len(allowedRoots)*2)
	for root := range allowedRoots {
		roots = append(roots, root)
		if realRoot, err := filepath.EvalSymlinks(root); err == nil {
			roots = append(roots, filepath.Clean(realRoot))
		}
	}
	rootsMu.RUnlock()

	seen := make(map[string]struct{}, len(roots))
	unique := roots[:0]
	for _, root := range roots {
		root = filepath.Clean(root)
		if _, ok := seen[root]; ok {
			continue
		}
		seen[root] = struct{}{}
		unique = append(unique, root)
	}
	return unique
}

func projectRootPaths() []string {
	rootsMu.RLock()
	roots := make([]string, 0, len(projectRoots)*2)
	for root := range projectRoots {
		roots = append(roots, root)
		if realRoot, err := filepath.EvalSymlinks(root); err == nil {
			roots = append(roots, filepath.Clean(realRoot))
		}
	}
	rootsMu.RUnlock()

	seen := make(map[string]struct{}, len(roots))
	unique := roots[:0]
	for _, root := range roots {
		root = filepath.Clean(root)
		if _, ok := seen[root]; ok {
			continue
		}
		seen[root] = struct{}{}
		unique = append(unique, root)
	}
	// Prefer the most specific root when operators intentionally nest roots.
	sort.Slice(unique, func(i, j int) bool { return len(unique[i]) > len(unique[j]) })
	return unique
}

func matchingProjectRoot(path string) string {
	for _, root := range projectRootPaths() {
		if pathWithinRoot(path, root) {
			return root
		}
	}
	return ""
}

func projectAssetNamespace(projectID string) (string, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return "", fmt.Errorf("project_id is required")
	}
	sum := sha256.Sum256([]byte(projectID))
	return hex.EncodeToString(sum[:]), nil
}

func pathWithinAllowedRoots(path string, roots []string) bool {
	for _, root := range roots {
		if pathWithinRoot(path, root) {
			return true
		}
	}
	return false
}

func pathWithinRoot(path string, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
