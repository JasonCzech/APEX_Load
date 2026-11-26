package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/archivecontract"
)

func TestVerifyArchiveReturnsReport(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(archivecontract.RunArchiveIntegrityReport{
			TestID:   "test-7",
			Status:   "verified",
			Verified: true,
			Summary:  "All 3 artifacts verified against their recorded SHA-256.",
			Total:    3,
			Matched:  3,
		})
	}))
	defer server.Close()

	client := NewApiClient(server.URL)
	report, err := client.VerifyArchive("test-7")
	if err != nil {
		t.Fatalf("VerifyArchive returned error: %v", err)
	}
	if gotPath != "/api/v1/tests/test-7/archive/verify" {
		t.Fatalf("requested path = %q, want archive verify path", gotPath)
	}
	if !report.Verified || report.Status != "verified" || report.Matched != 3 {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func TestVerifyArchiveTamperedReportNotAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(archivecontract.RunArchiveIntegrityReport{
			TestID:     "test-8",
			Status:     "tampered",
			Verified:   false,
			Summary:    "1 of 3 artifacts failed integrity verification.",
			Total:      3,
			Mismatched: 1,
			Matched:    2,
		})
	}))
	defer server.Close()

	client := NewApiClient(server.URL)
	report, err := client.VerifyArchive("test-8")
	if err != nil {
		t.Fatalf("VerifyArchive returned error for tampered archive: %v", err)
	}
	if report.Verified || report.Status != "tampered" || report.Mismatched != 1 {
		t.Fatalf("expected tampered verdict, got %+v", report)
	}
}

func TestVerifyArchiveRetriesTransientReadFailure(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(archivecontract.RunArchiveIntegrityReport{Verified: true})
	}))
	defer server.Close()

	client := NewApiClient(server.URL)
	if _, err := client.VerifyArchive("test-8"); err != nil {
		t.Fatalf("VerifyArchive after transient response: %v", err)
	}
	if calls != 2 {
		t.Fatalf("archive verification calls = %d, want 2", calls)
	}
}

func TestVerifyArchiveMissingArchiveErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"archive not found"}`))
	}))
	defer server.Close()

	client := NewApiClient(server.URL)
	if _, err := client.VerifyArchive("missing"); err == nil {
		t.Fatal("expected error for missing archive")
	} else if !strings.Contains(err.Error(), "archive not found") {
		t.Fatalf("err = %v, want archive-not-found detail", err)
	}
}

func TestParseArchiveVerifyArgsPositionalAndFlags(t *testing.T) {
	// Exercise the real production parser, not a re-implementation.
	t.Setenv("APEXLOAD_API", "")
	t.Setenv("APEXLOAD_API_KEY", "")
	t.Setenv("APEXLOAD_BEARER_TOKEN", "")

	c := parseArchiveVerifyArgs([]string{
		"my-test-id",
		"--api", "http://ctrl:8080",
		"--api-key", "key-1",
		"--bearer-token", "tok-1",
		"--format", "json",
	})
	if c.err != nil {
		t.Fatalf("parse error: %v", c.err)
	}
	if c.test != "my-test-id" {
		t.Fatalf("positional test id = %q, want my-test-id", c.test)
	}
	if c.api != "http://ctrl:8080" {
		t.Fatalf("api = %q, want flag override", c.api)
	}
	if c.apiKey != "key-1" || c.bearerToken != "tok-1" {
		t.Fatalf("creds = (%q, %q), want key-1/tok-1", c.apiKey, c.bearerToken)
	}
	if c.format != "json" {
		t.Fatalf("format = %q, want json", c.format)
	}
}

func TestParseArchiveVerifyArgsTestFlagAlias(t *testing.T) {
	t.Setenv("APEXLOAD_API", "")
	c := parseArchiveVerifyArgs([]string{"--test", "id-via-flag"})
	if c.err != nil {
		t.Fatalf("parse error: %v", c.err)
	}
	if c.test != "id-via-flag" {
		t.Fatalf("--test id = %q, want id-via-flag", c.test)
	}
	// With no APEXLOAD_API and no --api, the controller URL defaults to localhost
	// for parity with the github/record subcommands.
	if c.api != "http://localhost:8080" {
		t.Fatalf("default api = %q, want http://localhost:8080", c.api)
	}
}

func TestParseArchiveVerifyArgsHonorsEnvDefaults(t *testing.T) {
	t.Setenv("APEXLOAD_API", "http://env-ctrl:9090")
	t.Setenv("APEXLOAD_API_KEY", "env-key")
	t.Setenv("APEXLOAD_BEARER_TOKEN", "env-tok")

	c := parseArchiveVerifyArgs([]string{"the-test"})
	if c.err != nil {
		t.Fatalf("parse error: %v", c.err)
	}
	if c.api != "http://env-ctrl:9090" {
		t.Fatalf("api = %q, want APEXLOAD_API default", c.api)
	}
	if c.apiKey != "env-key" || c.bearerToken != "env-tok" {
		t.Fatalf("creds = (%q, %q), want env defaults", c.apiKey, c.bearerToken)
	}
}

func TestParseArchiveVerifyArgsUsesStrictFlagContracts(t *testing.T) {
	t.Setenv("APEXLOAD_API", "")
	parsed := parseArchiveVerifyArgs([]string{
		"test-1", "--api=http://controller.example", "--format=json",
	})
	if parsed.err != nil || parsed.test != "test-1" || parsed.api != "http://controller.example" || parsed.format != "json" {
		t.Fatalf("equals/interspersed archive flags = %#v", parsed)
	}

	for _, args := range [][]string{
		{"--unknown"},
		{"--api"},
		{"--format=yaml"},
		{"first", "second"},
		{"first", "--test=second"},
		{"--api=controller-without-scheme", "test-1"},
	} {
		if got := parseArchiveVerifyArgs(args); got.err == nil {
			t.Errorf("parseArchiveVerifyArgs(%q) accepted invalid input: %#v", args, got)
		}
	}
}

func TestVerifyArchiveEscapesTestIDPathSegment(t *testing.T) {
	var requestURI string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestURI = r.RequestURI
		_ = json.NewEncoder(w).Encode(archivecontract.RunArchiveIntegrityReport{Verified: true})
	}))
	defer server.Close()

	client := NewApiClient(server.URL)
	if _, err := client.VerifyArchive("test/with?delimiters"); err != nil {
		t.Fatalf("VerifyArchive: %v", err)
	}
	if requestURI != "/api/v1/tests/test%2Fwith%3Fdelimiters/archive/verify" {
		t.Fatalf("archive request URI = %q, want escaped test-id segment", requestURI)
	}
}

func TestParseArchiveExportAndImportArgs(t *testing.T) {
	t.Setenv("APEXLOAD_API", "")
	exp := parseArchiveExportArgs([]string{"run-42", "--output", "/tmp/out.zip", "--include-har", "--format", "json"})
	if exp.err != nil {
		t.Fatalf("parseArchiveExportArgs error: %v", exp.err)
	}
	if exp.test != "run-42" || exp.output != "/tmp/out.zip" || !exp.includeHAR || exp.format != "json" {
		t.Fatalf("unexpected export args: %#v", exp)
	}
	if bad := parseArchiveExportArgs([]string{"a", "--test", "b"}); bad.err == nil {
		t.Fatal("expected error when test ID passed both positionally and with --test")
	}

	imp := parseArchiveImportArgs([]string{"./bundle.zip", "--project", "proj-1", "--application", "app-1", "--release", "rel-1", "--name", "Imported Name"})
	if imp.err != nil {
		t.Fatalf("parseArchiveImportArgs error: %v", imp.err)
	}
	if imp.file != "./bundle.zip" || imp.projectID != "proj-1" || imp.applicationID != "app-1" || imp.releaseID != "rel-1" || imp.name != "Imported Name" {
		t.Fatalf("unexpected import args: %#v", imp)
	}
	if bad := parseArchiveImportArgs([]string{"./bundle.zip", "--application", "app-1"}); bad.err == nil {
		t.Fatal("expected error when --application passed without --release")
	}
}

func TestRunArchiveExportAndImportCommands(t *testing.T) {
	wantZip := []byte("PK\x03\x04mock-dataset-zip-payload")
	var (
		gotExportURI   string
		gotImportQuery string
		gotAppID       string
		gotReleaseID   string
		gotName        string
		gotFileBytes   []byte
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/tests/"):
			gotExportURI = r.URL.RequestURI()
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="apexload-dataset-run-1.zip"`)
			_, _ = w.Write(wantZip)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests/import":
			gotImportQuery = r.URL.Query().Get("project_id")
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotAppID = r.FormValue("application_id")
			gotReleaseID = r.FormValue("release_id")
			gotName = r.FormValue("name")
			f, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotFileBytes, _ = io.ReadAll(f)
			_ = f.Close()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(RunDatasetImportResult{
				Test: &RunDatasetImportTest{
					ID:        "imported-id-1",
					RefKey:    "LOC-RUN-20261125-001",
					Name:      "ImportedCLI",
					Status:    "COMPLETE",
					ProjectID: "proj-target",
				},
				ImportedFrom: &RunDatasetImportProvenance{
					SourceDomainName:  "Alpha Domain",
					SourceProjectName: "Alpha Project",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	outZip := filepath.Join(t.TempDir(), "exported.zip")
	var expOut, expErr bytes.Buffer
	code := runArchiveExportCommand([]string{"run-1", "--api", server.URL, "--output", outZip, "--include-har"}, &expOut, &expErr)
	if code != exitCodeSuccess {
		t.Fatalf("export exit = %d, stderr=%s", code, expErr.String())
	}
	if gotExportURI != "/api/v1/tests/run-1/dataset?include=har" {
		t.Fatalf("export URI = %q, want /api/v1/tests/run-1/dataset?include=har", gotExportURI)
	}
	written, err := os.ReadFile(outZip)
	if err != nil || !bytes.Equal(written, wantZip) {
		t.Fatalf("downloaded bytes = %q, err=%v", written, err)
	}

	var impOut, impErr bytes.Buffer
	code = runArchiveImportCommand([]string{
		outZip, "--api", server.URL, "--project", "proj-target",
		"--application", "app-2", "--release", "rel-2", "--name", "ImportedCLI",
	}, &impOut, &impErr)
	if code != exitCodeSuccess {
		t.Fatalf("import exit = %d, stderr=%s", code, impErr.String())
	}
	if gotImportQuery != "proj-target" || gotAppID != "app-2" || gotReleaseID != "rel-2" || gotName != "ImportedCLI" {
		t.Fatalf("unexpected import metadata: proj=%q app=%q rel=%q name=%q", gotImportQuery, gotAppID, gotReleaseID, gotName)
	}
	if !bytes.Equal(gotFileBytes, wantZip) {
		t.Fatalf("uploaded file mismatch")
	}
	if !strings.Contains(impOut.String(), "imported-id-1") || !strings.Contains(impOut.String(), "Alpha Domain") {
		t.Fatalf("unexpected import stdout: %s", impOut.String())
	}

	// Verify API client returns structured error on 403/400.
	errServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"forbidden"}`))
	}))
	defer errServer.Close()
	if _, _, err := NewApiClient(errServer.URL).ExportArchiveDataset(context.Background(), "run-1", outZip, true); err == nil {
		t.Fatal("expected error for 403 export response")
	}

	// Verify early 413/4xx rejection during large streaming upload surfaces controller error
	// rather than masking it with io.ErrClosedPipe.
	bigZip := filepath.Join(t.TempDir(), "large.zip")
	if err := os.WriteFile(bigZip, bytes.Repeat([]byte("A"), 512<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	earlyRejectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(`{"error":"archive exceeds maximum size"}`))
	}))
	defer earlyRejectServer.Close()
	_, err = NewApiClient(earlyRejectServer.URL).ImportArchiveDataset(context.Background(), bigZip, "proj-target", "", "", "")
	if err == nil {
		t.Fatal("expected error for early 413 response")
	}
	if !strings.Contains(err.Error(), "413") || !strings.Contains(err.Error(), "archive exceeds maximum size") {
		t.Fatalf("expected HTTP 413 detail from controller, got: %v", err)
	}
}
