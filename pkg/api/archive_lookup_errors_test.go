package api

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	awsv4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"gocloud.dev/blob"
	blobdriver "gocloud.dev/blob/driver"
	"gocloud.dev/blob/fileblob"
	"gocloud.dev/gcerrors"
	"golang.org/x/oauth2"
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
		"S3 NoSuchKey type":       {gcerrors.NotFound, &s3types.NoSuchKey{}},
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
		"Azure ContainerNotFound": {gcerrors.NotFound, &azcore.ResponseError{StatusCode: 404, ErrorCode: "ContainerNotFound"}},
		// A 404 without the BlobNotFound code may be a proxy or a misrouted
		// endpoint's.
		"Azure 404 without code": {gcerrors.NotFound, &azcore.ResponseError{StatusCode: 404}},
		// s3types.NotFound comes only from Head requests; GetObject reports
		// a 404 with no body (a proxy's, a misrouted endpoint's) as a generic
		// "NotFound" API error.
		"S3 NotFound type":     {gcerrors.NotFound, &s3types.NotFound{}},
		"S3 empty-body 404":    {gcerrors.NotFound, &smithy.GenericAPIError{Code: "NotFound"}},
		"S3 wrapped empty 404": {gcerrors.NotFound, &smithy.OperationError{ServiceID: "S3", OperationName: "GetObject", Err: &smithy.GenericAPIError{Code: "NotFound"}}},
		"Azure 503":            {gcerrors.Unknown, &azcore.ResponseError{StatusCode: 503, ErrorCode: "ServerBusy"}},
		"GCS 503":              {gcerrors.Unknown, &googleapi.Error{Code: 503}},
		"S3 NoSuchBucket":      {gcerrors.NotFound, &smithy.GenericAPIError{Code: "NoSuchBucket"}},
		"S3 SlowDown":          {gcerrors.Unknown, &smithy.GenericAPIError{Code: "SlowDown"}},
		"cut-off body":         {gcerrors.Unknown, io.ErrUnexpectedEOF},
		"unconfirmed NotFound": {gcerrors.NotFound, providerError{"NoSuchKey-looking text"}},
		// A missing credentials file wraps ENOENT inside a provider error.
		"credentials file missing": {gcerrors.Unknown, fmt.Errorf("google: error getting credentials: %w", &os.PathError{Op: "open", Path: "/var/secrets/key.json", Err: syscall.ENOENT})},
	}
	for name, tc := range transient {
		err := objectReadError(t, tc.code, tc.err)
		if !isTransientArchiveError(err) {
			t.Errorf("%s (%v): want transient", name, err)
		}
		// An object read failing is the archive's: it counts toward the bound.
		if !errors.Is(err, errRunArchiveFailing) {
			t.Errorf("%s (%v): not marked as the archive's failure", name, err)
		}
	}

	// The controller could not authenticate to or reach the store: says
	// nothing about the object and fails every archive alike, so it is
	// retried but never counted toward the bound.
	access := map[string]struct {
		code gcerrors.ErrorCode
		err  error
	}{
		// gcsblob.ErrorCode: 403 -> NotFound.
		"GCS 403 mapped NotFound": {gcerrors.NotFound, &googleapi.Error{Code: 403, Message: "storage.objects.get denied"}},
		"GCS 401":                 {gcerrors.Unknown, &googleapi.Error{Code: 401}},
		// azureblob.ErrorCode: "no such host" -> NotFound.
		"Azure DNS mapped NotFound":  {gcerrors.NotFound, &net.DNSError{Err: "no such host", Name: "acct.blob.core.windows.net", IsNotFound: true}},
		"Azure AuthenticationFailed": {gcerrors.Unknown, &azcore.ResponseError{StatusCode: 403, ErrorCode: "AuthenticationFailed"}},
		"Azure AuthorizationFailure": {gcerrors.Unknown, &azcore.ResponseError{StatusCode: 403, ErrorCode: "AuthorizationFailure"}},
		"Azure identity":             {gcerrors.Unknown, fmt.Errorf("get token: %w", &azidentity.AuthenticationFailedError{})},
		"S3 AccessDenied":            {gcerrors.PermissionDenied, &smithy.GenericAPIError{Code: "AccessDenied"}},
		"S3 InvalidAccessKeyId":      {gcerrors.Unknown, &smithy.OperationError{ServiceID: "S3", OperationName: "GetObject", Err: &smithy.GenericAPIError{Code: "InvalidAccessKeyId"}}},
		"S3 SignatureDoesNotMatch":   {gcerrors.Unknown, &smithy.GenericAPIError{Code: "SignatureDoesNotMatch"}},
		"S3 RequestTimeTooSkewed":    {gcerrors.Unknown, &smithy.GenericAPIError{Code: "RequestTimeTooSkewed"}},
		"S3 ExpiredToken":            {gcerrors.Unknown, &smithy.GenericAPIError{Code: "ExpiredToken"}},
		"AWS credential retrieval":   {gcerrors.Unknown, &awsv4.SigningError{Err: errors.New("failed to retrieve credentials: no EC2 IMDS role found")}},
		"OAuth2 token fetch":         {gcerrors.Unknown, fmt.Errorf("Get token: %w", &oauth2.RetrieveError{ErrorCode: "invalid_grant"})},
		"connection refused":         {gcerrors.Unknown, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}},
		"connection reset":           {gcerrors.Unknown, fmt.Errorf("read body: %w", syscall.ECONNRESET)},
		"TLS unknown authority":      {gcerrors.Unknown, &url.Error{Op: "Get", URL: "https://minio.example", Err: x509.UnknownAuthorityError{}}},
		"TLS verification":           {gcerrors.Unknown, &tls.CertificateVerificationError{Err: x509.HostnameError{Host: "minio.example"}}},
	}
	for name, tc := range access {
		err := objectReadError(t, tc.code, tc.err)
		if !isTransientArchiveError(err) {
			t.Errorf("%s (%v): want transient", name, err)
		}
		if errors.Is(err, errRunArchiveFailing) {
			t.Errorf("%s (%v): a store access failure is counted as the archive's", name, err)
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

// A run's archive that keeps failing with a failure of its own is treated as
// absent once the failures have lasted the bound; a success starts over. Each
// failure reports how many more failed attempts and how much more time the
// bound needs.
func TestArchiveUnavailableTrackerBound(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := &archiveUnavailableTracker{now: func() time.Time { return now }}
	step := archiveUnavailableMaxSpan / (archiveUnavailableMaxFailures - 1)
	for i := 0; i < archiveUnavailableMaxFailures-1; i++ {
		state := tracker.failed("run")
		want := archiveUnavailableState{remainingFailures: archiveUnavailableMaxFailures - 1 - i, remainingSpan: archiveUnavailableMaxSpan - time.Duration(i)*step}
		if state != want {
			t.Fatalf("failure %d = %+v, want %+v", i+1, state, want)
		}
		now = now.Add(step)
	}
	if state := tracker.failed("run"); !state.exhausted || state.remainingFailures != 0 || state.remainingSpan != 0 {
		t.Fatalf("failures past the bound = %+v, want exhausted", state)
	}
	tracker.succeeded("run")
	if tracker.failed("run").exhausted {
		t.Fatal("a success did not reset the streak")
	}

	// Many failures in a short time do not trip it; the time left is stated.
	for i := 0; i < 50; i++ {
		if state := tracker.failed("burst"); state.exhausted || state.remainingFailures != max(0, archiveUnavailableMaxFailures-1-i) || state.remainingSpan != archiveUnavailableMaxSpan {
			t.Fatalf("burst failure %d = %+v", i+1, state)
		}
	}
	// No gap starts a streak over: failures hours apart, with no successful
	// read between, add up.
	for i := 0; i < archiveUnavailableMaxFailures; i++ {
		state := tracker.failed("sparse")
		if state.exhausted != (i == archiveUnavailableMaxFailures-1) {
			t.Fatalf("sparse failure %d = %+v", i+1, state)
		}
		now = now.Add(6 * time.Hour)
	}
	// A clock stepped back past the last failure starts over.
	now = now.Add(-7 * time.Hour)
	if state := tracker.failed("sparse"); state.exhausted || state.remainingFailures != archiveUnavailableMaxFailures-1 {
		t.Fatalf("failure after the clock stepped back = %+v, want a new streak", state)
	}
	// A streak idle for archiveUnavailableStreakExpiry is forgotten: one new
	// failure does not trip a bound reached from failures long past.
	for i := 0; i < archiveUnavailableMaxFailures-1; i++ {
		tracker.failed("idle")
		now = now.Add(time.Hour)
	}
	now = now.Add(archiveUnavailableStreakExpiry)
	if state := tracker.failed("idle"); state.exhausted || state.remainingFailures != archiveUnavailableMaxFailures-1 || state.remainingSpan != archiveUnavailableMaxSpan {
		t.Fatalf("failure after an idle streak = %+v, want a new streak", state)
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

// Only a failure the archive itself caused counts toward the bound of
// archiveUnavailableTracker (errRunArchiveFailing): an object read, a read of
// its own local files, a download the materialization timeout cut off. A
// controller-side failure stays transient but is never counted.
func TestArchiveFailureAttribution(t *testing.T) {
	ctx := context.Background()
	overBudget := archiveMaterializations.admitActiveBytes(ctx, &archiveMaterializationEntry{}, 10, 5)
	configChanged := archiveMaterializations.admitActiveBytes(ctx, &archiveMaterializationEntry{budgetBytes: 5}, 10, 100)

	// A local staging write that fails: the destination root is a file.
	source := t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "run", "a.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bucket, err := fileblob.OpenBucket(source, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()

	expired, cancel := context.WithTimeout(ctx, time.Nanosecond)
	defer cancel()
	<-expired.Done()
	parentEnded, cancelParent := context.WithCancel(ctx)
	cancelParent()
	timedOut := fmt.Errorf("download archive artifact a.jsonl: %w", context.DeadlineExceeded)

	controller := map[string]error{
		"store read":                     markRunArchiveLookupTransient(errors.New("database is locked")),
		"reservation wait":               fmt.Errorf("wait to materialize archive %q: %w", "run", context.DeadlineExceeded),
		"over active reader budget":      overBudget,
		"admission configuration change": configChanged,
		"object read GCS 403":            objectReadError(t, gcerrors.NotFound, &googleapi.Error{Code: 403}),
		"object read Azure no DNS":       objectReadError(t, gcerrors.NotFound, &net.DNSError{Err: "no such host", IsNotFound: true}),
		"bucket open":                    markRunArchiveReadRetryable(fmt.Errorf("open bucket: %w", &os.PathError{Op: "open", Path: "/var/secrets/key.json", Err: syscall.ENOENT})),
		"EMFILE local read":              markArchiveLocalReadError(&os.PathError{Op: "open", Path: "transactions.jsonl", Err: syscall.EMFILE}),
		"ENFILE local read":              markArchiveLocalReadError(&os.PathError{Op: "open", Path: "transactions.jsonl", Err: syscall.ENFILE}),
		"canceled local read":            markArchiveLocalReadError(context.Canceled),
		"timeout spent waiting":          markArchiveDownloadTimeout(ctx, expired, timedOut, time.Second, time.Minute),
		"caller's context ended":         markArchiveDownloadTimeout(parentEnded, expired, timedOut, time.Minute, time.Minute),
		"download failed before timeout": markArchiveDownloadTimeout(ctx, ctx, errors.New("write: no space left on device"), time.Minute, time.Minute),
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		// A staging directory the controller cannot write to: the object
		// was read, the local write failed.
		staging := t.TempDir()
		if err := os.Chmod(staging, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(staging, 0o755) })
		_, controller["staging write"] = downloadArchiveObjectToFile(ctx, bucket, "run/a.jsonl", staging, "a.jsonl", 1024)
	}
	for name, err := range controller {
		if err == nil || !isTransientArchiveError(err) {
			t.Errorf("%s (%v): want transient", name, err)
		}
		if errors.Is(err, errRunArchiveFailing) {
			t.Errorf("%s (%v): a controller-side failure is marked as the archive's", name, err)
		}
	}

	archive := map[string]error{
		"object read":            objectReadError(t, gcerrors.Unknown, providerError{"SlowDown"}),
		"wrapped object read":    fmt.Errorf("download archive manifest: %w", objectReadError(t, gcerrors.Internal, providerError{"internal"})),
		"object read GCS 503":    objectReadError(t, gcerrors.Unknown, &googleapi.Error{Code: 503}),
		"object read Azure busy": objectReadError(t, gcerrors.Unknown, &azcore.ResponseError{StatusCode: 503, ErrorCode: "ServerBusy"}),
		"EIO local read":         markArchiveLocalReadError(&os.PathError{Op: "read", Path: "transactions.jsonl", Err: syscall.EIO}),
		"download timed out":     markArchiveDownloadTimeout(ctx, expired, timedOut, 40*time.Second, time.Minute),
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "a.jsonl"), []byte("{}\n"), 0); err != nil {
			t.Fatal(err)
		}
		_, _, denied := openArchiveArtifactForRead(root, "a.jsonl")
		archive["local file permission denied"] = denied
	}
	for name, err := range archive {
		if err == nil || !isTransientArchiveError(err) || !errors.Is(err, errRunArchiveFailing) {
			t.Errorf("%s (%v): want a transient failure marked as the archive's", name, err)
		}
	}

	// The mark keeps the message and the cause.
	cause := &os.PathError{Op: "read", Path: "x", Err: syscall.EIO}
	marked := markArchiveLocalReadError(cause)
	var pathErr *os.PathError
	if marked.Error() != cause.Error() || !errors.As(marked, &pathErr) || pathErr != cause {
		t.Fatalf("marked = %v", marked)
	}
	if markRunArchiveFailing(nil) != nil || markArchiveLocalReadError(nil) != nil {
		t.Fatal("marking nil returned an error")
	}
}

// A declared optional artifact that was never written is skipped when the
// manifest's integrity is updated, although the open error now carries the
// archive-failure mark: the check must see through it (errors.Is, not
// os.IsNotExist). A missing browser evidence file is still an error.
func TestArchiveIntegrityUpdateSkipsMissingOptionalArtifact(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "transactions.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := &RunArchiveManifest{
		TransactionsFile:        "transactions.jsonl",
		TransactionsParquetFile: "transactions.parquet",
		ELKEvidenceFile:         "elk_log_samples.jsonl",
		TransactionCount:        1,
	}
	if err := updateRunArchiveArtifactIntegrity(root, manifest); err != nil {
		t.Fatalf("integrity update with missing optional artifacts = %v, want them skipped", err)
	}
	if len(manifest.Artifacts) != 1 || manifest.Artifacts[0].Name != "transactions.jsonl" || manifest.Artifacts[0].SHA256 == "" {
		t.Fatalf("artifacts = %+v, want only the written transactions file", manifest.Artifacts)
	}

	browser := &RunArchiveManifest{TransactionsFile: "transactions.jsonl", BrowserDocumentsFile: "browser_documents.jsonl"}
	if err := updateRunArchiveArtifactIntegrity(root, browser); err == nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("integrity update with missing browser documents = %v, want a not-exist error", err)
	}
}

// cutOffReadBucket is an object-store driver whose reads open, return body
// (possibly nothing), then fail with err.
type cutOffReadBucket struct {
	blobdriver.Bucket
	body []byte
	err  error
}

func (b cutOffReadBucket) NewRangeReader(context.Context, string, int64, int64, *blobdriver.ReaderOptions) (blobdriver.Reader, error) {
	return &cutOffReader{body: b.body, err: b.err}, nil
}

func (b cutOffReadBucket) ErrorCode(error) gcerrors.ErrorCode { return gcerrors.Unknown }

func (b cutOffReadBucket) ErrorAs(err error, target any) bool { return errors.As(err, target) }

func (b cutOffReadBucket) Close() error { return nil }

type cutOffReader struct {
	body []byte
	err  error
}

func (r *cutOffReader) Read(p []byte) (int, error) {
	if len(r.body) == 0 {
		return 0, r.err
	}
	n := copy(p, r.body)
	r.body = r.body[n:]
	return n, nil
}

func (r *cutOffReader) Close() error { return nil }

func (r *cutOffReader) Attributes() *blobdriver.ReaderAttributes {
	return &blobdriver.ReaderAttributes{}
}

func (r *cutOffReader) As(any) bool { return false }

// A transport failure reading an object's body is the controller's before the
// first byte arrives (it could not reach the store) and the archive's after
// it (the body was cut off); a context end is neither. Both the manifest read
// and the artifact download classify it so.
func TestArchiveObjectStreamCutOffAttribution(t *testing.T) {
	reset := fmt.Errorf("read body: %w", &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)})
	timedOut := fmt.Errorf("read body: %w", syscall.ETIMEDOUT)
	read := func(body []byte, err error) map[string]error {
		bucket := blob.NewBucket(cutOffReadBucket{body: body, err: err})
		defer bucket.Close()
		_, manifestErr := readArchiveObjectLimited(context.Background(), bucket, "run/manifest.json", 1024)
		_, downloadErr := downloadArchiveObjectToFile(context.Background(), bucket, "run/a.jsonl", t.TempDir(), "a.jsonl", 1024)
		return map[string]error{"manifest read": manifestErr, "artifact download": downloadErr}
	}
	for name, cause := range map[string]error{"reset": reset, "timed out": timedOut} {
		for path, err := range read(nil, cause) {
			if err == nil || !isTransientArchiveError(err) || errors.Is(err, errRunArchiveFailing) {
				t.Errorf("%s before the first byte, %s = %v: want transient, the controller's", name, path, err)
			}
		}
		for path, err := range read([]byte(`{"partial":`), cause) {
			if err == nil || !isTransientArchiveError(err) || !errors.Is(err, errRunArchiveFailing) {
				t.Errorf("%s after the first byte, %s = %v: want transient, the archive's (cut-off body)", name, path, err)
			}
		}
	}
	for path, err := range read([]byte(`{"partial":`), context.Canceled) {
		if !errors.Is(err, context.Canceled) || errors.Is(err, errRunArchiveFailing) {
			t.Errorf("context end after the first byte, %s = %v: want the context's error, unmarked", path, err)
		}
	}
}

// A refused proxy CONNECT (net/http reports only the proxy's status text,
// inside the *url.Error of a request that got no response) and a TLS
// handshake timeout are failures to reach the store: the controller's.
func TestArchiveObjectStoreAccessFailureTransport(t *testing.T) {
	cases := map[string]error{
		"proxy CONNECT refused": &url.Error{Op: "Get", URL: "https://s3.example/run/manifest.json", Err: errors.New("Proxy Authentication Required")},
		"proxy dial":            &url.Error{Op: "Get", URL: "https://s3.example/run/manifest.json", Err: &net.OpError{Op: "proxyconnect", Net: "tcp", Err: syscall.ECONNREFUSED}},
		"TLS handshake timeout": fmt.Errorf("send request: %w", errors.New("net/http: TLS handshake timeout")),
	}
	for name, cause := range cases {
		err := objectReadError(t, gcerrors.Unknown, cause)
		if !isTransientArchiveError(err) || errors.Is(err, errRunArchiveFailing) {
			t.Errorf("%s (%v): want transient, the controller's", name, err)
		}
	}
}
