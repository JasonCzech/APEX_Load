package api

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"gocloud.dev/blob"
	blobdriver "gocloud.dev/blob/driver"
	"gocloud.dev/gcerrors"

	"github.com/jasonczech/apexload/pkg/storage"
)

// failingReadBucket is an object-store driver whose every read fails with err,
// classified as code, as a provider driver classifies its SDK errors.
type failingReadBucket struct {
	blobdriver.Bucket
	err  error
	code gcerrors.ErrorCode
}

func (b failingReadBucket) NewRangeReader(context.Context, string, int64, int64, *blobdriver.ReaderOptions) (blobdriver.Reader, error) {
	return nil, b.err
}

func (b failingReadBucket) ErrorCode(error) gcerrors.ErrorCode { return b.code }

func (b failingReadBucket) Close() error { return nil }

// objectReadError is the error an archive object read returns when the
// provider fails it with err, classified as code.
func objectReadError(t *testing.T, code gcerrors.ErrorCode, err error) error {
	t.Helper()
	bucket := blob.NewBucket(failingReadBucket{err: err, code: code})
	defer bucket.Close()
	_, readErr := readArchiveObjectLimited(context.Background(), bucket, "run/manifest.json", 1024)
	if readErr == nil || gcerrors.Code(readErr) != code {
		t.Fatalf("object read error = %v (code %v), want code %v", readErr, gcerrors.Code(readErr), code)
	}
	return readErr
}

// providerError stands in for an SDK error a driver cannot map to a code (S3
// SlowDown/InternalError/ServiceUnavailable, Azure ServerBusy/5xx, GCS 5xx).
type providerError struct{ message string }

func (e providerError) Error() string { return e.message }

// manifestReadError writes data as a run manifest and returns the error
// loading it with the given persisted digest.
func manifestReadError(t *testing.T, data []byte, sha string) error {
	t.Helper()
	root := t.TempDir()
	manifestPath := filepath.Join(root, runArchiveManifestFileName)
	if err := os.WriteFile(manifestPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := loadRunArchiveManifestFromRecord(&storage.RunArchiveRecord{TestID: "run", ArchivePath: root, ManifestPath: manifestPath, ManifestSHA256: sha})
	if err == nil {
		t.Fatal("manifest load succeeded")
	}
	return err
}

func TestTransientArchiveErrorClassification(t *testing.T) {
	ctx := context.Background()
	overBudget := archiveMaterializations.admitActiveBytes(ctx, &archiveMaterializationEntry{}, 10, 5)
	configChanged := archiveMaterializations.admitActiveBytes(ctx, &archiveMaterializationEntry{budgetBytes: 5}, 10, 100)
	if configChanged == nil || overBudget == nil {
		t.Fatalf("admission errors = %v / %v", overBudget, configChanged)
	}
	_, mismatchedBackend := acquireArchiveMaterialized(ctx, &storage.RunArchiveRecord{TestID: "run", ArchiveBackend: archiveBackendS3, ArchiveURI: "gs://bucket/archives/run"})
	_, missingBackend := acquireArchiveMaterialized(ctx, &storage.RunArchiveRecord{TestID: "run", ArchiveURI: "ftp://host/run"})
	_, _, wrongTest := decodeMaterializationManifest(&storage.RunArchiveRecord{TestID: "run"}, []byte(`{"test_id":"other-run"}`))
	_, _, badManifestJSON := decodeMaterializationManifest(&storage.RunArchiveRecord{TestID: "run"}, []byte(`{"test_id":`))
	missingObject := objectReadError(t, gcerrors.NotFound, providerError{"NoSuchKey: The specified key does not exist."})

	permanent := map[string]error{
		"nil":                       nil,
		"not exist":                 os.ErrNotExist,
		"wrapped not exist":         fmt.Errorf("open manifest: %w", os.ErrNotExist),
		"ENOENT path error":         fmt.Errorf("load manifest: %w", &os.PathError{Op: "open", Path: "manifest.json", Err: syscall.ENOENT}),
		"object not found":          missingObject,
		"wrapped object not found":  fmt.Errorf("download archive artifact a.jsonl: %w", missingObject),
		"marked unreadable":         markRunArchiveUnreadable(errors.New("anything")),
		"over active reader budget": overBudget,
		"backend/URI mismatch":      mismatchedBackend,
		"missing backend":           missingBackend,
		"manifest for another test": wrongTest,
		"manifest JSON":             badManifestJSON,
		"manifest SHA mismatch":     manifestReadError(t, []byte(`{"test_id":"run"}`), "00"),
		"manifest decode":           manifestReadError(t, []byte(`{"test_id":`), ""),
		"no manifest path":          runArchiveRecordAvailability(ctx, &storage.RunArchiveRecord{TestID: "run", ArchiveBackend: archiveBackendFilesystem}),
		"report bound":              fmt.Errorf("build report: %w", archiveReportBoundErrorf("archive report exceeds %d distinct action values", 10)),
		"scan budget":               &archiveScanBudgetError{message: "archive query exceeds record budget 1"},
		"JSONL record too long":     fmt.Errorf("scan: %w", bufio.ErrTooLong),
	}
	for name, err := range permanent {
		if isTransientArchiveError(err) {
			t.Errorf("%s (%v): want permanent", name, err)
		}
		if transientArchiveErrorOrNil(err) != nil {
			t.Errorf("%s (%v): permanent error not reported as no archive", name, err)
		}
	}

	transient := map[string]error{
		"deadline":                       context.DeadlineExceeded,
		"canceled":                       context.Canceled,
		"materialize wait":               fmt.Errorf("wait to materialize archive %q: %w", "run", context.DeadlineExceeded),
		"admit wait":                     fmt.Errorf("admit archive %q reader: %w", "run", context.Canceled),
		"store read":                     markRunArchiveLookupTransient(errors.New("database is locked")),
		"store read wrapping ENOENT":     markRunArchiveLookupTransient(&os.PathError{Op: "open", Path: "apexload.db", Err: syscall.ENOENT}),
		"network":                        &net.OpError{Op: "dial", Err: errors.New("connection refused")},
		"S3 SlowDown (Unknown)":          objectReadError(t, gcerrors.Unknown, providerError{"SlowDown: Please reduce your request rate."}),
		"S3 503 (Unknown)":               fmt.Errorf("download archive manifest: %w", objectReadError(t, gcerrors.Unknown, providerError{"ServiceUnavailable: status code 503"})),
		"Azure ServerBusy (Unknown)":     objectReadError(t, gcerrors.Unknown, providerError{"ServerBusy: RESPONSE 503"}),
		"GCS 500 (Unknown)":              objectReadError(t, gcerrors.Unknown, providerError{"googleapi: Error 500: backendError"}),
		"throttled (ResourceExhausted)":  objectReadError(t, gcerrors.ResourceExhausted, providerError{"googleapi: Error 429"}),
		"provider internal":              objectReadError(t, gcerrors.Internal, providerError{"internal"}),
		"ENOSPC":                         fmt.Errorf("write archive manifest: %w", &os.PathError{Op: "write", Path: "manifest.json", Err: syscall.ENOSPC}),
		"EMFILE":                         &os.PathError{Op: "open", Path: "transactions.jsonl", Err: syscall.EMFILE},
		"EIO":                            &os.PathError{Op: "read", Path: "transactions.jsonl", Err: syscall.EIO},
		"cut-off download":               fmt.Errorf("download archive artifact a.jsonl: %w", io.ErrUnexpectedEOF),
		"admission configuration change": configChanged,
		"unclassified":                   errors.New("something new went wrong"),
	}
	for name, err := range transient {
		if !isTransientArchiveError(err) {
			t.Errorf("%s (%v): want transient", name, err)
		}
		if transientArchiveErrorOrNil(err) != err {
			t.Errorf("%s (%v): transient error not returned", name, err)
		}
	}
}

// Marking an error permanent keeps its message and its cause.
func TestMarkRunArchiveUnreadableKeepsCause(t *testing.T) {
	cause := &os.PathError{Op: "open", Path: "x", Err: syscall.EACCES}
	marked := markRunArchiveUnreadable(cause)
	var pathErr *os.PathError
	if marked.Error() != cause.Error() || !errors.As(marked, &pathErr) || pathErr != cause || !errors.Is(marked, errRunArchiveUnreadable) {
		t.Fatalf("marked = %v", marked)
	}
	if markRunArchiveUnreadable(nil) != nil {
		t.Fatal("marking nil returned an error")
	}
}

func TestStoredRecordUnreadable(t *testing.T) {
	var syntaxErr *json.SyntaxError
	decodeErr := json.Unmarshal([]byte(`{`), &struct{}{})
	if !errors.As(decodeErr, &syntaxErr) {
		t.Fatalf("decode error = %T", decodeErr)
	}
	typeErr := json.Unmarshal([]byte(`{"a":"x"}`), &struct{ A int }{})
	unreadable := map[string]error{
		"no rows":          sql.ErrNoRows,
		"wrapped no rows":  fmt.Errorf("get test: %w", sql.ErrNoRows),
		"JSON column":      fmt.Errorf("decode test run groups_json: %w", decodeErr),
		"JSON column type": fmt.Errorf("decode test run assignment_json: %w", typeErr),
		"column scan":      errors.New(`sql: Scan error on column index 9, name "transaction_count": converting driver.Value type string ("x") to a int64: invalid syntax`),
	}
	for name, err := range unreadable {
		if !storedRecordUnreadable(err) {
			t.Errorf("%s (%v): want an unreadable row", name, err)
		}
	}
	retryable := map[string]error{
		"nil":             nil,
		"bad connection":  driver.ErrBadConn,
		"connection done": fmt.Errorf("query: %w", sql.ErrConnDone),
		"busy":            errors.New("database is locked (5) (SQLITE_BUSY)"),
		"network":         &net.OpError{Op: "read", Err: errors.New("connection reset by peer")},
		"deadline":        context.DeadlineExceeded,
	}
	for name, err := range retryable {
		if storedRecordUnreadable(err) {
			t.Errorf("%s (%v): want a retryable store error", name, err)
		}
	}
}
