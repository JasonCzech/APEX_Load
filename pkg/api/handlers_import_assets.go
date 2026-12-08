package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"gocloud.dev/gcerrors"
)

type importAssetUploadResponse struct {
	ImportID    string         `json:"import_id"`
	Name        string         `json:"name"`
	FileName    string         `json:"file_name"`
	ContentType string         `json:"content_type,omitempty"`
	SizeBytes   int64          `json:"size_bytes"`
	SHA256      string         `json:"sha256"`
	StorageRef  string         `json:"storage_ref"`
	DataSource  dsl.DataSource `json:"data_source"`
	UploadedAt  time.Time      `json:"uploaded_at"`
}

func resolveImportAssetDir(cfg ServerConfig) string {
	dir := strings.TrimSpace(cfg.ImportAssetDir)
	if dir == "" {
		if appDir := strings.TrimSpace(cfg.DesktopAppDataPath); appDir != "" {
			dir = filepath.Join(appDir, "import-assets")
		} else {
			dir = fileasset.DefaultImportAssetDir()
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

func (s *Server) handleUploadImportAsset(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(importMultipartMemoryBytes); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form: "+err.Error())
		return
	}
	projectID, status, message := reconcileImportProjectID(r.URL.Query().Get("project_id"), r.FormValue("project_id"), "multipart body")
	if status != 0 {
		writeError(w, status, message)
		return
	}
	if authorizedProjectID, scoped := authorizedProjectFromRequest(r); scoped {
		if projectID != authorizedProjectID {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		projectID = authorizedProjectID
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file field is required")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, importAssetMaxBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read uploaded file: "+err.Error())
		return
	}
	if int64(len(data)) > importAssetMaxBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("asset exceeds %d byte limit", importAssetMaxBodyBytes))
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "uploaded asset is empty")
		return
	}

	importID := safeImportAssetSegment(firstNonEmpty(r.PathValue("id"), "import"))
	fileName := sanitizeFilename(firstNonEmpty(header.Filename, "asset.bin"))
	name := assetDataSourceName(firstNonEmpty(r.FormValue("name"), r.FormValue("asset_name"), strings.TrimSuffix(fileName, filepath.Ext(fileName))))
	contentType := firstNonEmpty(strings.TrimSpace(r.FormValue("content_type")), header.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	storageRef := ""
	if currentArchiveBackend().Backend != archiveBackendFilesystem && s.importAssets != nil {
		storageRef, err = s.storeImportAssetObject(r.Context(), projectID, importID, digest, contentType, data)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to store uploaded asset: "+err.Error())
			return
		}
	} else {
		if err := fileasset.RegisterProjectRoot(s.importAssetDir); err != nil {
			writeError(w, http.StatusInternalServerError, "invalid import asset store: "+err.Error())
			return
		}
		path, storeErr := storeImportAssetCapability(s.importAssetDir, projectID, importID, digest, data)
		if storeErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to store uploaded asset: "+storeErr.Error())
			return
		}
		if mirrorErr := s.mirrorImportAssetCapability(projectID, path, data); mirrorErr != nil {
			_ = os.Remove(path)
			writeError(w, http.StatusInternalServerError, "failed to mirror uploaded asset: "+mirrorErr.Error())
			return
		}
		storageRef = (&url.URL{Scheme: "file", Path: path}).String()
	}
	sourceType := "file"
	if strings.EqualFold(filepath.Ext(fileName), ".jsonl") {
		sourceType = "jsonl"
	}
	source := dsl.DataSource{
		Name:        name,
		Type:        sourceType,
		FileName:    fileName,
		ContentType: contentType,
		StorageRef:  storageRef,
	}
	response := importAssetUploadResponse{
		ImportID:    importID,
		Name:        name,
		FileName:    fileName,
		ContentType: contentType,
		SizeBytes:   int64(len(data)),
		SHA256:      digest,
		StorageRef:  storageRef,
		DataSource:  source,
		UploadedAt:  time.Now().UTC(),
	}
	writeJSON(w, http.StatusCreated, response)
}

func storeImportAssetCapability(root, projectID, importID, digest string, data []byte) (string, error) {
	projectDir, err := fileasset.ProjectAssetDir(root, projectID)
	if err != nil {
		return "", err
	}
	capabilityBytes := make([]byte, 32)
	if _, err := rand.Read(capabilityBytes); err != nil {
		return "", fmt.Errorf("generate asset capability: %w", err)
	}
	capability := hex.EncodeToString(capabilityBytes)
	dir := filepath.Join(projectDir, safeImportAssetSegment(importID), digest[:2], capability)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("prepare asset store: %w", err)
	}
	path := filepath.Join(dir, digest)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create asset: %w", err)
	}
	written := false
	defer func() {
		_ = file.Close()
		if !written {
			_ = os.Remove(path)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return "", fmt.Errorf("write asset: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close asset: %w", err)
	}
	written = true
	return path, nil
}

func (s *Server) mirrorImportAssetCapability(projectID, storedPath string, data []byte) error {
	backend := currentArchiveBackend()
	if s == nil || backend.Backend != archiveBackendFilesystem || strings.TrimSpace(backend.LocalRoot) == "" {
		return nil
	}
	projectDir, err := fileasset.ProjectAssetDir(s.importAssetDir, normalizeProjectID(projectID))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(projectDir, filepath.Clean(storedPath))
	if err != nil || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("invalid import asset path")
	}
	namespace, err := fileasset.ProjectAssetNamespace(normalizeProjectID(projectID))
	if err != nil {
		return err
	}
	mirrorPath := filepath.Join(backend.LocalRoot, "_import_assets", namespace, rel)
	return writeAtomicFileBytes(mirrorPath, data, 0o600)
}

func isLowerHexLen(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Server) resolveMissingImportAssetFile(rawPath string) (string, error) {
	if s == nil || strings.TrimSpace(s.importAssetDir) == "" {
		return "", nil
	}
	slash := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rawPath)))
	idx := strings.LastIndex(slash, "/projects/")
	if idx < 0 {
		return "", nil
	}
	parts := strings.Split(strings.TrimPrefix(slash[idx+len("/projects/"):], "/"), "/")
	// Expected relative layout: <namespace>/<importID>/<digest[:2]>/<capabilityHex64>/<digest64>
	if len(parts) != 5 {
		return "", nil
	}
	namespace, importID, prefix, capHex, digest := parts[0], parts[1], parts[2], parts[3], parts[4]
	if !isLowerHexLen(namespace, 64) ||
		importID == "" || safeImportAssetSegment(importID) != importID ||
		!isLowerHexLen(digest, 64) || prefix != digest[:2] || !isLowerHexLen(capHex, 64) {
		return "", nil
	}
	assetDir := strings.TrimSpace(s.importAssetDir)
	if absDir, absErr := filepath.Abs(assetDir); absErr == nil {
		assetDir = absDir
	}
	localPath := filepath.Join(assetDir, "projects", namespace, importID, prefix, capHex, digest)
	if info, statErr := os.Stat(localPath); statErr == nil && info.Mode().IsRegular() {
		_ = fileasset.RegisterProjectRoot(assetDir)
		return localPath, nil
	}
	backend := currentArchiveBackend()
	relSlash := strings.Join([]string{importID, prefix, capHex, digest}, "/")
	if backend.Backend != archiveBackendFilesystem {
		timeout := max(5*time.Minute, configuredArchiveMaterializationTimeout())
		opCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		bucket, openErr := backend.openBucket(opCtx)
		if openErr != nil {
			return "", nil
		}
		defer bucket.Close()
		jarKey := joinArchiveURI(backend.Prefix, "import-assets", "v1", namespace, "java-classpath", relSlash)
		br, readErr := bucket.NewReader(opCtx, jarKey, nil)
		if readErr != nil {
			return "", nil
		}
		defer br.Close()
		if br.Size() >= 0 && br.Size() > fileasset.MaxJarBytes {
			return "", nil
		}
		var provData []byte
		if pr, provErr := bucket.NewReader(opCtx, jarKey+javaCompileProvenanceSuffix, nil); provErr != nil {
			if gcerrors.Code(provErr) != gcerrors.NotFound {
				return "", nil
			}
		} else {
			rawProv, provReadErr := io.ReadAll(io.LimitReader(pr, 1025))
			_ = pr.Close()
			if provReadErr != nil || len(rawProv) == 0 || len(rawProv) > 1024 {
				return "", nil
			}
			provData = rawProv
		}
		if regErr := fileasset.RegisterProjectRoot(assetDir); regErr != nil {
			return "", regErr
		}
		if _, err := materializeVerifiedFileAndSidecarFromReader(localPath, digest, fileasset.MaxJarBytes, br, javaCompileProvenanceSuffix, provData); err != nil {
			return "", nil
		}
		return localPath, nil
	}
	if strings.TrimSpace(backend.LocalRoot) == "" {
		return "", nil
	}
	type mirrorCandidate struct {
		path          string
		maxBytes      int64
		sidecarSuffix string
	}
	candidates := []mirrorCandidate{
		{
			path:     filepath.Join(backend.LocalRoot, "_import_assets", namespace, importID, prefix, capHex, digest),
			maxBytes: fileasset.MaxBytes,
		},
		{
			path:          filepath.Join(backend.LocalRoot, "_import_java_classpath", namespace, importID, prefix, capHex, digest),
			maxBytes:      fileasset.MaxJarBytes,
			sidecarSuffix: javaCompileProvenanceSuffix,
		},
	}
	for _, cand := range candidates {
		f, err := os.Open(cand.path)
		if err != nil {
			continue
		}
		info, statErr := f.Stat()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > cand.maxBytes {
			_ = f.Close()
			continue
		}
		var provData []byte
		if cand.sidecarSuffix != "" {
			if pf, provErr := os.Open(cand.path + cand.sidecarSuffix); provErr != nil {
				if !os.IsNotExist(provErr) {
					_ = f.Close()
					return "", nil
				}
			} else {
				rawProv, provReadErr := io.ReadAll(io.LimitReader(pf, 1025))
				_ = pf.Close()
				if provReadErr != nil || len(rawProv) == 0 || len(rawProv) > 1024 {
					_ = f.Close()
					return "", nil
				}
				provData = rawProv
			}
		}
		if regErr := fileasset.RegisterProjectRoot(assetDir); regErr != nil {
			_ = f.Close()
			return "", regErr
		}
		_, matErr := materializeVerifiedFileAndSidecarFromReader(localPath, digest, cand.maxBytes, io.LimitReader(f, info.Size()), cand.sidecarSuffix, provData)
		_ = f.Close()
		if matErr != nil {
			return "", nil
		}
		return localPath, nil
	}
	return "", nil
}

func safeImportAssetSegment(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "import"
	}
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "import"
	}
	return out
}

func assetDataSourceName(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "file"
	}
	var b strings.Builder
	lastUnderscore := false
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastUnderscore = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			lastUnderscore = false
		default:
			if !lastUnderscore {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "file"
	}
	return out
}
