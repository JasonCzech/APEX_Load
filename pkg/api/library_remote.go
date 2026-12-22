package api

// library_remote.go — split from library_federation.go (same package, behavior-preserving).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (s *Server) remoteLibraryCapabilities(ctx context.Context, remote LibraryRemote) (*LibraryCapabilitiesResponse, error) {
	var caps LibraryCapabilitiesResponse
	if _, err := s.remoteJSONAcceptedLimit(ctx, remote, http.MethodGet, "/api/v1/library/capabilities", nil, &caps, nil, libraryRemoteCapabilitiesMaxBytes); err != nil {
		return nil, err
	}
	if len(caps.ItemKinds) > 64 || len(caps.Operations) > 64 {
		return nil, fmt.Errorf("remote library capabilities contain too many entries")
	}
	for _, value := range append(append([]string(nil), caps.ItemKinds...), caps.Operations...) {
		if len(value) > 128 {
			return nil, fmt.Errorf("remote library capability entry exceeds 128 bytes")
		}
	}
	return &caps, nil
}

func (s *Server) remoteLibraryCatalog(ctx context.Context, remote LibraryRemote, projectID string, kind string, offset int, limit int) (*LibraryCatalogResponse, error) {
	values := url.Values{}
	if projectID != "" {
		values.Set("project_id", projectID)
	}
	if kind != "" {
		values.Set("kind", kind)
	}
	values.Set("limit", fmt.Sprintf("%d", limit))
	if offset > 0 {
		values.Set("offset", fmt.Sprintf("%d", offset))
	}
	path := "/api/v1/library/catalog"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var catalog LibraryCatalogResponse
	if err := s.remoteJSON(ctx, remote, http.MethodGet, path, nil, &catalog); err != nil {
		return nil, err
	}
	return &catalog, nil
}

func (s *Server) remoteLibraryExport(ctx context.Context, remote LibraryRemote, req LibraryTransferRequest) (*LibraryBundle, error) {
	var bundle LibraryBundle
	if err := s.remoteJSON(ctx, remote, http.MethodPost, "/api/v1/library/export", req, &bundle); err != nil {
		return nil, err
	}
	return &bundle, nil
}

func (s *Server) remoteLibraryImport(ctx context.Context, remote LibraryRemote, req LibraryImportRequest) (*LibraryImportResponse, error) {
	var imported LibraryImportResponse
	if _, err := s.remoteJSONAccepted(ctx, remote, http.MethodPost, "/api/v1/library/import", req, &imported, map[int]bool{http.StatusConflict: true}); err != nil {
		return nil, err
	}
	return &imported, nil
}

func (s *Server) remoteLibraryImportArchive(ctx context.Context, remote LibraryRemote, req LibraryImportRequest, resultID string) (*LibraryImportResponse, error) {
	record, ok := s.runner.GetRunArchiveContext(ctx, resultID)
	if !ok || record == nil {
		return s.remoteLibraryImport(ctx, remote, req)
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return nil, fmt.Errorf("materialize local archive: %w", err)
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return nil, fmt.Errorf("load local archive manifest: %w", err)
	}
	reader, writer := io.Pipe()
	multipartWriter := multipart.NewWriter(writer)
	errCh := make(chan error, 1)
	go func() {
		defer writer.Close()
		bundlePart, err := multipartWriter.CreateFormField("bundle")
		if err != nil {
			errCh <- err
			_ = multipartWriter.Close()
			return
		}
		if err := json.NewEncoder(bundlePart).Encode(req.Bundle); err != nil {
			errCh <- err
			_ = multipartWriter.Close()
			return
		}
		if strings.TrimSpace(req.ProjectID) != "" {
			if err := multipartWriter.WriteField("project_id", req.ProjectID); err != nil {
				errCh <- err
				_ = multipartWriter.Close()
				return
			}
		}
		if strings.TrimSpace(req.ApplicationID) != "" {
			if err := multipartWriter.WriteField("application_id", req.ApplicationID); err != nil {
				errCh <- err
				_ = multipartWriter.Close()
				return
			}
		}
		if strings.TrimSpace(req.ReleaseID) != "" {
			if err := multipartWriter.WriteField("release_id", req.ReleaseID); err != nil {
				errCh <- err
				_ = multipartWriter.Close()
				return
			}
		}
		archivePart, err := multipartWriter.CreateFormFile("archive", sanitizeFilename(firstNonEmpty(resultID, "result"))+".zip")
		if err != nil {
			errCh <- err
			_ = multipartWriter.Close()
			return
		}
		if err := s.archiveReadCaches().zipSanitizedRunArchiveContext(ctx, record, manifest, archivePart); err != nil {
			errCh <- err
			_ = multipartWriter.Close()
			return
		}
		if err := multipartWriter.Close(); err != nil {
			errCh <- err
			return
		}
		errCh <- nil
	}()
	base, err := url.Parse(remote.BaseURL)
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	values := url.Values{}
	if strings.TrimSpace(req.ProjectID) != "" {
		values.Set("project_id", req.ProjectID)
	}
	endpoint := base.ResolveReference(&url.URL{Path: "/api/v1/library/import/archive", RawQuery: values.Encode()})
	timeout := libraryRemoteArchiveTimeout()
	reqCtx, cancel := context.WithTimeout(ctxOrBackground(ctx), timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint.String(), reader)
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	httpReq.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	if err := s.authorizeRemoteRequest(httpReq, remote); err != nil {
		_ = reader.Close()
		return nil, err
	}
	resp, err := libraryRemoteArchiveHTTPClient(timeout).Do(httpReq)
	if err != nil {
		_ = reader.Close()
		if writeErr := <-errCh; writeErr != nil {
			return nil, writeErr
		}
		return nil, err
	}
	defer resp.Body.Close()
	writeErr := <-errCh
	if writeErr != nil {
		return nil, writeErr
	}
	if (resp.StatusCode < 200 || resp.StatusCode >= 300) && resp.StatusCode != http.StatusConflict {
		return nil, fmt.Errorf("remote library returned %s", resp.Status)
	}
	var imported LibraryImportResponse
	if err := decodeLibraryRemoteJSON(resp.Body, &imported); err != nil {
		return nil, err
	}
	return &imported, nil
}

func decodeLibraryRemoteJSON(reader io.Reader, out any) error {
	return decodeLibraryRemoteJSONLimit(reader, out, libraryRemoteJSONMaxBytes)
}

func decodeLibraryRemoteJSONLimit(reader io.Reader, out any, maxBytes int64) error {
	payload, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(payload)) > maxBytes {
		return fmt.Errorf("remote library JSON response exceeds %d bytes", maxBytes)
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	return json.Unmarshal(payload, out)
}

func (s *Server) remoteLibraryDownloadArchive(ctx context.Context, remote LibraryRemote, resultID string) (*libraryArchiveImport, func(), error) {
	base, err := url.Parse(remote.BaseURL)
	if err != nil {
		return nil, nil, err
	}
	path := "/api/v1/library/results/" + url.PathEscape(strings.TrimSpace(resultID)) + "/archive"
	endpoint := base.ResolveReference(&url.URL{Path: path})
	timeout := libraryRemoteArchiveTimeout()
	reqCtx, cancel := context.WithTimeout(ctxOrBackground(ctx), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	if err := s.authorizeRemoteRequest(req, remote); err != nil {
		return nil, nil, err
	}
	resp, err := libraryRemoteArchiveHTTPClient(timeout).Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("remote library archive returned %s", resp.Status)
	}
	tmp, err := os.CreateTemp("", "apexload-library-archive-*.zip")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.Remove(tmp.Name()) }
	written, err := copyWithMaxBytes(tmp, resp.Body, libraryArchiveMaxBytes())
	closeErr := tmp.Close()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if closeErr != nil {
		cleanup()
		return nil, nil, closeErr
	}
	return &libraryArchiveImport{ZipPath: tmp.Name(), SizeBytes: written}, cleanup, nil
}

func (s *Server) remoteJSON(ctx context.Context, remote LibraryRemote, method string, path string, body any, out any) error {
	_, err := s.remoteJSONAccepted(ctx, remote, method, path, body, out, nil)
	return err
}

func (s *Server) remoteJSONAccepted(ctx context.Context, remote LibraryRemote, method string, path string, body any, out any, accepted map[int]bool) (int, error) {
	return s.remoteJSONAcceptedLimit(ctx, remote, method, path, body, out, accepted, libraryRemoteJSONMaxBytes)
}

func (s *Server) remoteJSONAcceptedLimit(ctx context.Context, remote LibraryRemote, method string, path string, body any, out any, accepted map[int]bool, maxResponseBytes int64) (int, error) {
	base, err := url.Parse(remote.BaseURL)
	if err != nil {
		return 0, err
	}
	rel, err := url.Parse(path)
	if err != nil {
		return 0, err
	}
	endpoint := base.ResolveReference(rel)
	var reader *bytes.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(payload)
	} else {
		reader = bytes.NewReader(nil)
	}
	timeout := libraryRemoteJSONTimeout()
	reqCtx, cancel := context.WithTimeout(ctxOrBackground(ctx), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, endpoint.String(), reader)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := s.authorizeRemoteRequest(req, remote); err != nil {
		return 0, err
	}
	resp, err := libraryRemoteJSONHTTPClient(timeout).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if (resp.StatusCode < 200 || resp.StatusCode >= 300) && !accepted[resp.StatusCode] {
		return resp.StatusCode, fmt.Errorf("remote library returned %s", resp.Status)
	}
	if out == nil {
		return resp.StatusCode, nil
	}
	if err := decodeLibraryRemoteJSONLimit(resp.Body, out, maxResponseBytes); err != nil {
		return resp.StatusCode, err
	}
	return resp.StatusCode, nil
}

func libraryRemoteJSONTimeout() time.Duration {
	return firstConfiguredDuration(defaultLibraryRemoteJSONTimeout, "APEXLOAD_LIBRARY_REMOTE_JSON_TIMEOUT", "APEXLOAD_LIBRARY_REMOTE_JSON_TIMEOUT_SECONDS")
}

func libraryRemoteArchiveTimeout() time.Duration {
	return firstConfiguredDuration(defaultLibraryRemoteArchiveTimeout, "APEXLOAD_LIBRARY_REMOTE_ARCHIVE_TIMEOUT", "APEXLOAD_LIBRARY_REMOTE_ARCHIVE_TIMEOUT_SECONDS")
}

func libraryRemoteJSONHTTPClient(timeout time.Duration) *http.Client {
	return newGuardedHTTPClient("library_remote", timeout)
}

func libraryRemoteArchiveHTTPClient(timeout time.Duration) *http.Client {
	return newGuardedHTTPClient("library_remote", timeout)
}

func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (s *Server) authorizeRemoteRequest(req *http.Request, remote LibraryRemote) error {
	// Revalidate at the last point before credential retrieval/header mutation.
	// Persisted remotes may have been written by an older controller version that
	// allowed authenticated plaintext HTTP, so create/update validation alone is
	// not an upgrade-safe transport boundary.
	if err := validateLibraryRemoteTransport(remote); err != nil {
		return err
	}
	apiKey, err := s.remoteLibraryAPIKey(remote)
	if err != nil {
		return err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	return nil
}

func buildLibraryRemote(req LibraryRemoteRequest) (*LibraryRemote, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, fmt.Errorf("remote name is required")
	}
	baseURL, err := normalizeLibraryRemoteBaseURL(req.BaseURL)
	if err != nil {
		return nil, err
	}
	authMethod := strings.TrimSpace(req.AuthMethod)
	if authMethod == "" {
		authMethod = "service_account"
	}
	projectMappings, err := normalizeLibraryRemoteProjectMappings(req.ProjectMappings)
	if err != nil {
		return nil, err
	}
	applicationMappings, err := normalizeLibraryRemoteApplicationMappings(req.ApplicationMappings)
	if err != nil {
		return nil, err
	}
	releaseMappings, err := normalizeLibraryRemoteReleaseMappings(req.ReleaseMappings)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	remote := &LibraryRemote{
		ID:                  uuid.New().String(),
		Name:                name,
		BaseURL:             baseURL,
		DefaultProjectID:    normalizeProjectID(req.DefaultProjectID),
		ProjectMappings:     projectMappings,
		ApplicationMappings: applicationMappings,
		ReleaseMappings:     releaseMappings,
		AuthMethod:          authMethod,
		CredentialRef:       strings.TrimSpace(req.CredentialRef),
		Status:              "unknown",
		APIKey:              strings.TrimSpace(req.APIKey),
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := validateLibraryRemoteTransport(*remote); err != nil {
		return nil, err
	}
	return remote, nil
}

func validateLibraryRemoteTransport(remote LibraryRemote) error {
	parsed, err := url.Parse(strings.TrimSpace(remote.BaseURL))
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid remote base_url")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("remote base_url must use http or https")
	}
	if parsed.User != nil {
		return fmt.Errorf("remote base_url must not contain userinfo credentials")
	}
	if scheme == "http" && !strings.EqualFold(strings.TrimSpace(remote.AuthMethod), "none") && !envBool("APEXLOAD_LIBRARY_ALLOW_INSECURE_HTTP") {
		return fmt.Errorf("authenticated remote libraries require https; set APEXLOAD_LIBRARY_ALLOW_INSECURE_HTTP only for isolated development")
	}
	return nil
}

func normalizeLibraryRemoteBaseURL(raw string) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("remote base_url must be an absolute URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("remote base_url must use http or https")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("remote base_url must not contain userinfo credentials")
	}
	if err := validateOutboundRemoteHost(parsed.Hostname()); err != nil {
		return "", fmt.Errorf("remote base_url rejected: %w", err)
	}
	return baseURL, nil
}

func (s *Server) libraryRemote(id string) (LibraryRemote, bool) {
	s.libraryMu.Lock()
	defer s.libraryMu.Unlock()
	remote, ok := s.libraryRemotes[id]
	if !ok || remote == nil {
		return LibraryRemote{}, false
	}
	copied := *remote
	copied.ProjectMappings = cloneLibraryRemoteProjectMappings(remote.ProjectMappings)
	copied.ApplicationMappings = cloneLibraryRemoteApplicationMappings(remote.ApplicationMappings)
	copied.ReleaseMappings = cloneLibraryRemoteReleaseMappings(remote.ReleaseMappings)
	return copied, true
}

func (s *Server) freshLibraryRemote(id string) (LibraryRemote, bool) {
	s.libraryStateMutationMu.Lock()
	defer s.libraryStateMutationMu.Unlock()
	s.loadLibraryState()
	return s.libraryRemote(id)
}

func (s *Server) storeRemoteCredential(remote *LibraryRemote, apiKey string, credentialRef string) error {
	if remote == nil {
		return fmt.Errorf("remote library is required")
	}
	apiKey = strings.TrimSpace(apiKey)
	credentialRef = strings.TrimSpace(credentialRef)
	if strings.EqualFold(remote.AuthMethod, "none") {
		remote.CredentialRef = ""
		remote.APIKey = ""
		remote.CredentialConfigured = true
		return nil
	}
	if apiKey != "" {
		if s.libraryCreds == nil {
			return fmt.Errorf("remote credential store is not configured")
		}
		// Stage rotations under a versioned account. The metadata CAS activates
		// exactly one reference, so a losing replica can delete only its own staged
		// secret without clobbering the winner.
		credentialID := remote.ID + "-" + uuid.NewString()
		ref, err := s.libraryCreds.PutRemoteAPIKey(credentialID, apiKey)
		if err != nil {
			return err
		}
		remote.CredentialRef = strings.TrimSpace(ref)
		remote.APIKey = ""
		remote.CredentialConfigured = true
		return nil
	}
	if credentialRef != "" {
		remote.CredentialRef = credentialRef
	}
	remote.APIKey = ""
	remote.CredentialConfigured = s.remoteCredentialConfigured(*remote)
	return nil
}

func (s *Server) deleteRemoteCredential(remote LibraryRemote) error {
	if s == nil || s.libraryCreds == nil {
		return nil
	}
	ref := strings.TrimSpace(remote.CredentialRef)
	if ref == "" || strings.HasPrefix(strings.ToLower(ref), libraryCredentialRefEnvPrefix) {
		return nil
	}
	return s.libraryCreds.DeleteRemoteAPIKey(libraryCredentialStorageID(remote))
}

func (s *Server) remoteLibraryAPIKey(remote LibraryRemote) (string, error) {
	if strings.EqualFold(remote.AuthMethod, "none") {
		return "", nil
	}
	if strings.TrimSpace(remote.APIKey) != "" {
		return strings.TrimSpace(remote.APIKey), nil
	}
	if s.libraryCreds == nil {
		return "", fmt.Errorf("remote library credential store is not configured")
	}
	apiKey, err := s.libraryCreds.GetRemoteAPIKey(remote)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(apiKey) == "" {
		return "", fmt.Errorf("remote library credential is not configured")
	}
	return strings.TrimSpace(apiKey), nil
}

func sameLibraryRemoteTransport(left, right LibraryRemote) bool {
	return strings.TrimSpace(left.ID) == strings.TrimSpace(right.ID) &&
		strings.TrimRight(strings.TrimSpace(left.BaseURL), "/") == strings.TrimRight(strings.TrimSpace(right.BaseURL), "/") &&
		strings.EqualFold(strings.TrimSpace(left.AuthMethod), strings.TrimSpace(right.AuthMethod)) &&
		strings.TrimSpace(left.CredentialRef) == strings.TrimSpace(right.CredentialRef)
}

func (s *Server) remoteCredentialConfigured(remote LibraryRemote) bool {
	if strings.EqualFold(remote.AuthMethod, "none") {
		return true
	}
	if strings.TrimSpace(remote.APIKey) != "" {
		return true
	}
	if strings.TrimSpace(remote.CredentialRef) == "" || s.libraryCreds == nil {
		return false
	}
	secret, err := s.libraryCreds.GetRemoteAPIKey(remote)
	return err == nil && strings.TrimSpace(secret) != ""
}

func (s *Server) sanitizeLibraryRemote(remote *LibraryRemote) LibraryRemote {
	if remote == nil {
		return LibraryRemote{}
	}
	copied := *remote
	copied.APIKey = ""
	// Credential references are write-only operational metadata. Environment
	// variable names and keyring account identifiers reveal controller internals
	// and are not needed once CredentialConfigured is reported.
	copied.CredentialRef = ""
	copied.ProjectMappings = cloneLibraryRemoteProjectMappings(remote.ProjectMappings)
	copied.ApplicationMappings = cloneLibraryRemoteApplicationMappings(remote.ApplicationMappings)
	copied.ReleaseMappings = cloneLibraryRemoteReleaseMappings(remote.ReleaseMappings)
	copied.CredentialConfigured = s.remoteCredentialConfigured(*remote)
	return copied
}
