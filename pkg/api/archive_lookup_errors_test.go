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
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"gocloud.dev/blob"
	blobdriver "gocloud.dev/blob/driver"
	"gocloud.dev/blob/fileblob"
	"gocloud.dev/gcerrors"
	"google.golang.org/api/googleapi"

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

// ErrorAs converts as s3blob does (errors.As); gcsblob and azureblob match
// only their own top-level error type, which errors.As also finds.
func (b failingReadBucket) ErrorAs(err error, target any) bool { return errors.As(err, target) }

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
	missingObject := objectReadError(t, gcerrors.NotFound, &s3types.NoSuchKey{Message: ptrString("The specified key does not exist.")})

	permanent := map[string]error{
		"nil":                       nil,
		"not exist":                 os.ErrNotExist,
		"wrapped not exist":         fmt.Errorf("open manifest: %w", os.ErrNotExist),
		"ENOENT path error":         fmt.Errorf("load manifest: %w", &os.PathError{Op: "open", Path: "manifest.json", Err: syscall.ENOENT}),
		"object not found":          missingObject,
		"wrapped object not found":  fmt.Errorf("download archive artifact a.jsonl: %w", missingObject),
		"marked unreadable":         markRunArchiveUnreadable(errors.New("anything")),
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
		"over active reader budget":      overBudget,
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
		"column scan":      realSQLScanError(t),
		"wrapped scan":     fmt.Errorf("get run archive: %w", realSQLScanError(t)),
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

// realSQLScanError is the error database/sql returns scanning a SQLite TEXT
// value into an int64.
func realSQLScanError(t *testing.T) error {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE runs (transaction_count INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO runs VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	var count int64
	scanErr := db.QueryRow(`SELECT transaction_count FROM runs`).Scan(&count)
	if scanErr == nil || !strings.HasPrefix(scanErr.Error(), "sql: Scan error on column index 0") {
		t.Fatalf("scan error = %v", scanErr)
	}
	return scanErr
}

// gcerrors.NotFound is no proof an object is absent: gcsblob maps every HTTP
// 403 to it and azureblob any "no such host" failure. Only the provider's own
// 404 answer is permanent; everything else an object read returns may pass
// when retried.
func TestArchiveObjectReadProviderMappings(t *testing.T) {
	permanent := map[string]struct {
		code gcerrors.ErrorCode
		err  error
	}{
		"GCS object not exist":    {gcerrors.NotFound, cloudstorage.ErrObjectNotExist},
		"GCS wrapped not exist":   {gcerrors.NotFound, fmt.Errorf("storage: read: %w", cloudstorage.ErrObjectNotExist)},
		"GCS 404":                 {gcerrors.NotFound, &googleapi.Error{Code: 404, Message: "No such object"}},
		"Azure BlobNotFound":      {gcerrors.NotFound, &azcore.ResponseError{StatusCode: 404, ErrorCode: "BlobNotFound"}},
		"Azure 404 without code":  {gcerrors.NotFound, &azcore.ResponseError{StatusCode: 404}},
		"S3 NoSuchKey type":       {gcerrors.NotFound, &s3types.NoSuchKey{}},
		"S3 NotFound type":        {gcerrors.NotFound, &s3types.NotFound{}},
		"S3 NoSuchKey API code":   {gcerrors.NotFound, &smithy.GenericAPIError{Code: "NoSuchKey"}},
		"S3 wrapped in operation": {gcerrors.NotFound, &smithy.OperationError{ServiceID: "S3", OperationName: "GetObject", Err: &s3types.NoSuchKey{}}},
		"invalid argument":        {gcerrors.InvalidArgument, errors.New("blob: key must be a valid UTF-8 string")},
		"unimplemented":           {gcerrors.Unimplemented, errors.New("not implemented")},
	}
	for name, tc := range permanent {
		err := objectReadError(t, tc.code, tc.err)
		if isTransientArchiveError(err) || !errors.Is(err, errRunArchiveUnreadable) {
			t.Errorf("%s (%v): want permanent, marked at the read", name, err)
		}
	}

	transient := map[string]struct {
		code gcerrors.ErrorCode
		err  error
	}{
		// gcsblob.ErrorCode: 403 -> NotFound.
		"GCS 403 mapped NotFound": {gcerrors.NotFound, &googleapi.Error{Code: 403, Message: "storage.objects.get denied"}},
		// azureblob.ErrorCode: "no such host" -> NotFound.
		"Azure DNS mapped NotFound": {gcerrors.NotFound, &net.DNSError{Err: "no such host", Name: "acct.blob.core.windows.net", IsNotFound: true}},
		"Azure ContainerNotFound":   {gcerrors.NotFound, &azcore.ResponseError{StatusCode: 404, ErrorCode: "ContainerNotFound"}},
		"Azure 503":                 {gcerrors.Unknown, &azcore.ResponseError{StatusCode: 503, ErrorCode: "ServerBusy"}},
		"GCS 503":                   {gcerrors.Unknown, &googleapi.Error{Code: 503}},
		"S3 NoSuchBucket":           {gcerrors.NotFound, &smithy.GenericAPIError{Code: "NoSuchBucket"}},
		"S3 AccessDenied":           {gcerrors.PermissionDenied, &smithy.GenericAPIError{Code: "AccessDenied"}},
		"S3 SlowDown":               {gcerrors.Unknown, &smithy.GenericAPIError{Code: "SlowDown"}},
		"unconfirmed NotFound":      {gcerrors.NotFound, providerError{"NoSuchKey-looking text"}},
		// A missing credentials file wraps ENOENT inside a provider error.
		"credentials file missing": {gcerrors.Unknown, fmt.Errorf("google: error getting credentials: %w", &os.PathError{Op: "open", Path: "/var/secrets/key.json", Err: syscall.ENOENT})},
	}
	for name, tc := range transient {
		err := objectReadError(t, tc.code, tc.err)
		if !isTransientArchiveError(err) {
			t.Errorf("%s (%v): want transient", name, err)
		}
	}

	// fileblob reports a missing object as os.Stat's ENOENT: permanent.
	bucket, err := fileblob.OpenBucket(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()
	_, readErr := readArchiveObjectLimited(context.Background(), bucket, "run/manifest.json", 1024)
	if readErr == nil || isTransientArchiveError(readErr) {
		t.Fatalf("fileblob missing object = %v, want permanent", readErr)
	}
	_, downloadErr := downloadArchiveObjectToFile(context.Background(), bucket, "run/a.jsonl", t.TempDir(), "a.jsonl", 1024)
	if downloadErr == nil || isTransientArchiveError(downloadErr) {
		t.Fatalf("fileblob missing artifact download = %v, want permanent", downloadErr)
	}
	failing := blob.NewBucket(failingReadBucket{err: &googleapi.Error{Code: 403}, code: gcerrors.NotFound})
	defer failing.Close()
	if _, err := downloadArchiveObjectToFile(context.Background(), failing, "run/a.jsonl", t.TempDir(), "a.jsonl", 1024); err == nil || !isTransientArchiveError(err) {
		t.Fatalf("GCS 403 artifact download = %v, want transient", err)
	}
}

// Only what the record itself decides is permanent; a source identity that
// does not match the configured endpoint, or a budget, is configuration and
// stays transient.
func TestArchiveConfigDependentFailuresStayTransient(t *testing.T) {
	configured := archiveBackendRuntime{Backend: archiveBackendS3, Bucket: "bucket", Endpoint: "https://minio.example"}
	_, legacyURI := archiveMaterializationRuntime(configured, &storage.RunArchiveRecord{TestID: "run", ArchiveBackend: archiveBackendS3, ArchiveURI: "s3://bucket/archives/run"})
	if legacyURI == nil || !isTransientArchiveError(legacyURI) {
		t.Fatalf("source identity vs configured endpoint = %v, want transient", legacyURI)
	}
	_, wrongScheme := archiveMaterializationRuntime(configured, &storage.RunArchiveRecord{TestID: "run", ArchiveBackend: archiveBackendS3, ArchiveURI: "gs://bucket/archives/run"})
	_, foreignManifest := archiveMaterializationRuntime(archiveBackendRuntime{Backend: archiveBackendS3, Bucket: "bucket"}, &storage.RunArchiveRecord{TestID: "run", ArchiveBackend: archiveBackendS3, ArchiveURI: "s3://bucket/archives/run", ManifestURI: "s3://bucket/other/run/manifest.json"})
	_, noURI := archiveMaterializationRuntime(configured, &storage.RunArchiveRecord{TestID: "run", ArchiveBackend: archiveBackendS3})
	for name, err := range map[string]error{"scheme": wrongScheme, "foreign manifest": foreignManifest, "no URI": noURI} {
		if err == nil || isTransientArchiveError(err) {
			t.Errorf("%s (%v): want permanent", name, err)
		}
	}
	if _, err := downloadArchiveObjectToFile(context.Background(), nil, "k", t.TempDir(), "a", -1); err == nil || !isTransientArchiveError(err) {
		t.Fatalf("over the materialization byte limit = %v, want transient", err)
	}
}

// A run's archive that keeps failing with a transient error is treated as
// absent once the failures have lasted the bound; a success, or a long gap,
// starts over.
func TestArchiveUnavailableTrackerBound(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := &archiveUnavailableTracker{now: func() time.Time { return now }}
	step := archiveUnavailableMaxSpan / (archiveUnavailableMaxFailures - 1)
	for i := 0; i < archiveUnavailableMaxFailures-1; i++ {
		if tracker.failed("run") {
			t.Fatalf("failure %d tripped the bound", i+1)
		}
		now = now.Add(step)
	}
	if !tracker.failed("run") {
		t.Fatal("failures past the bound did not trip it")
	}
	tracker.succeeded("run")
	if tracker.failed("run") {
		t.Fatal("a success did not reset the streak")
	}

	// Many failures in a short time do not trip it.
	for i := 0; i < 50; i++ {
		if tracker.failed("burst") {
			t.Fatal("a burst within the span tripped the bound")
		}
	}
	// Failures spread wider than the gap never add up.
	for i := 0; i < 2*archiveUnavailableMaxFailures; i++ {
		now = now.Add(archiveUnavailableStreakGap + time.Minute)
		if tracker.failed("sparse") {
			t.Fatal("failures separated by long gaps tripped the bound")
		}
	}

	// Memory stays bounded.
	for i := 0; i < archiveUnavailableMaxRuns+10; i++ {
		tracker.failed(fmt.Sprintf("run-%d", i))
	}
	tracker.mu.Lock()
	tracked := len(tracker.streaks)
	tracker.mu.Unlock()
	if tracked > archiveUnavailableMaxRuns {
		t.Fatalf("tracked %d runs, limit %d", tracked, archiveUnavailableMaxRuns)
	}

	// Safe for concurrent use (run with -race).
	var zero archiveUnavailableTracker
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				zero.failed(fmt.Sprintf("run-%d", j%5))
				if j%7 == i {
					zero.succeeded(fmt.Sprintf("run-%d", j%5))
				}
			}
		}(i)
	}
	wg.Wait()
}
