package api

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	awsv4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

// errRunArchiveLookupFailed marks an archive lookup that failed for a reason
// a retry may clear (a store read), as opposed to a run whose archive is
// absent or cannot be read at all. It wins over every permanent cause, so a
// store read that happens to wrap one (a missing database file) is retried.
var errRunArchiveLookupFailed = errors.New("run archive lookup failed")

// markRunArchiveLookupTransient marks err as a lookup failure a retry may
// clear.
func markRunArchiveLookupTransient(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errRunArchiveLookupFailed, err)
}

// errRunArchiveUnreadable marks a failure to read a run's archive that the
// archive as it stands decides, so reading it again gives the same failure:
// a record that names no usable backend or object, a manifest or artifact
// that is too large, does not decode or does not match its persisted digest,
// size or test, or an artifact that is not a regular file.
var errRunArchiveUnreadable = errors.New("run archive cannot be read")

// runArchiveUnreadableError carries a permanent archive failure with its
// message unchanged, matching errRunArchiveUnreadable under errors.Is and
// still unwrapping to the cause, so callers that inspect the cause or show
// the message see what they saw before it was marked.
type runArchiveUnreadableError struct{ err error }

func (e *runArchiveUnreadableError) Error() string        { return e.err.Error() }
func (e *runArchiveUnreadableError) Unwrap() error        { return e.err }
func (e *runArchiveUnreadableError) Is(target error) bool { return target == errRunArchiveUnreadable }

// markRunArchiveUnreadable marks err as a permanent archive read failure
// (see errRunArchiveUnreadable). Mark it where the failure is produced.
func markRunArchiveUnreadable(err error) error {
	if err == nil {
		return nil
	}
	return &runArchiveUnreadableError{err: err}
}

// runArchiveUnreadableErrorf formats a permanent archive read failure.
func runArchiveUnreadableErrorf(format string, args ...any) error {
	return markRunArchiveUnreadable(fmt.Errorf(format, args...))
}

// errRunArchiveReadRetryable marks an archive read failure that is not known
// to be permanent even though its cause may look permanent: an object-store
// read the provider did not confirm as a missing object (a GCS 403, an Azure
// DNS failure, a missing credentials file all wrap causes a classifier could
// mistake for absence). Like errRunArchiveLookupFailed it wins over every
// permanent cause.
var errRunArchiveReadRetryable = errors.New("run archive read may pass when retried")

// runArchiveRetryableError carries a retryable archive failure with its
// message unchanged, matching errRunArchiveReadRetryable under errors.Is and
// still unwrapping to the cause.
type runArchiveRetryableError struct{ err error }

func (e *runArchiveRetryableError) Error() string        { return e.err.Error() }
func (e *runArchiveRetryableError) Unwrap() error        { return e.err }
func (e *runArchiveRetryableError) Is(target error) bool { return target == errRunArchiveReadRetryable }

// markRunArchiveReadRetryable marks err as a retryable archive read failure
// (see errRunArchiveReadRetryable).
func markRunArchiveReadRetryable(err error) error {
	if err == nil {
		return nil
	}
	return &runArchiveRetryableError{err: err}
}

// errRunArchiveFailing marks a transient failure the run's archive itself
// caused, as opposed to the controller reading it: an archive object read
// (classifyArchiveObjectReadError) or a body cut off after its first byte
// (classifyArchiveObjectStreamError), a read of the archive's own local files
// (markArchiveLocalReadError), or a download from the object store that ran
// out of the materialization timeout (markArchiveDownloadTimeout). Only these
// count toward the bound of archiveUnavailableTracker. Every other transient
// failure is the controller's: a metadata store read
// (errRunArchiveLookupFailed), a wait to reserve or admit the archive or for
// its readers, the active-reader budget, opening the bucket (credentials,
// configuration), authenticating to or reaching the object store before any
// byte of an object's body (archiveObjectStoreAccessFailure), writing the local staging copy. Those are retried and never
// counted, so a controller incident cannot make an archive look absent.
var errRunArchiveFailing = errors.New("run archive read failed")

// runArchiveFailingError carries an archive-caused failure with its message
// unchanged, matching errRunArchiveFailing under errors.Is and still
// unwrapping to the cause (and the cause's own marks).
type runArchiveFailingError struct{ err error }

func (e *runArchiveFailingError) Error() string        { return e.err.Error() }
func (e *runArchiveFailingError) Unwrap() error        { return e.err }
func (e *runArchiveFailingError) Is(target error) bool { return target == errRunArchiveFailing }

// markRunArchiveFailing marks err as caused by the archive itself (see
// errRunArchiveFailing). Mark it where the failure is produced.
func markRunArchiveFailing(err error) error {
	if err == nil {
		return nil
	}
	return &runArchiveFailingError{err: err}
}

// markArchiveLocalReadError marks a failure to open or read one of an
// archive's own local files (a filesystem archive, or the staged copy of an
// object archive) as the archive's (errRunArchiveFailing): an I/O error, or a
// permission the files deny. A context end and an exhausted process resource
// (EMFILE, ENFILE, ENOMEM, ENOBUFS, and their native Windows codes,
// isPlatformProcessResourceError) are the controller's and stay unmarked.
func markArchiveLocalReadError(err error) error {
	if err == nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) || errors.Is(err, syscall.ENOMEM) || errors.Is(err, syscall.ENOBUFS) ||
		isPlatformProcessResourceError(err) {
		return err
	}
	return markRunArchiveFailing(err)
}

// markArchiveDownloadTimeout marks the failure of a download from the object
// store as the archive's (errRunArchiveFailing) when the materialization
// timeout (bounded, derived from ctx) ended it and the download itself ran
// for at least half that timeout: the store was too slow to serve the
// archive. A timeout spent mostly before the download (waiting for a
// reservation, admission or readers) is the controller's, and the caller's
// own context ending is no archive failure at all.
func markArchiveDownloadTimeout(ctx, bounded context.Context, err error, ran, timeout time.Duration) error {
	if err == nil || ctx.Err() != nil || !errors.Is(bounded.Err(), context.DeadlineExceeded) || 2*ran < timeout {
		return err
	}
	return markRunArchiveFailing(err)
}

// classifyArchiveObjectReadError marks an error from reading an archive
// object from bucket at its source: permanent when the provider confirmed the
// object is absent (archiveObjectConfirmedAbsent) or gocloud refused the read
// as invalid or unsupported (gcerrors.InvalidArgument, gcerrors.Unimplemented,
// which a retry repeats); retryable but the controller's, not counted, when
// the controller could not authenticate to or reach the store
// (archiveObjectStoreAccessFailure: those fail every archive alike); otherwise
// retryable and caused by the archive (errRunArchiveFailing): the provider's
// answer about the object (a 5xx, throttling on the key), a body failing its
// checksum (a body cut off after its first byte is classified by
// classifyArchiveObjectStreamError). An S3 AccessDenied is the controller's
// even though S3 also answers it for a missing key when the credentials lack
// s3:ListBucket: it is not guessed to be absence, so such an object refuses
// saves without a basis for as long as it lasts. gocloud's gcerrors.NotFound is not used: gcsblob
// maps every HTTP 403 to it and azureblob any "no such host" DNS failure,
// both of which may pass when retried. A context end is returned as is.
func classifyArchiveObjectReadError(bucket *blob.Bucket, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	if archiveObjectConfirmedAbsent(bucket, err) {
		return markRunArchiveUnreadable(err)
	}
	if code := gcerrors.Code(err); code == gcerrors.InvalidArgument || code == gcerrors.Unimplemented {
		return markRunArchiveUnreadable(err)
	}
	if archiveObjectStoreAccessFailure(bucket, err) {
		return markRunArchiveReadRetryable(err)
	}
	return markRunArchiveFailing(markRunArchiveReadRetryable(err))
}

// classifyArchiveObjectStreamError marks an error from reading the body of an
// archive object. Before the first byte of the body it is classified as an
// object read (classifyArchiveObjectReadError): a connection reset or timed
// out there is the controller's failure to reach the store. After it, the
// store had answered about the object and the body was cut off: retryable and
// the archive's (errRunArchiveFailing), whatever the transport error. A
// context end is returned as is.
func classifyArchiveObjectStreamError(bucket *blob.Bucket, err error, received bool) error {
	if err == nil || !received {
		return classifyArchiveObjectReadError(bucket, err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	return markRunArchiveFailing(markRunArchiveReadRetryable(err))
}

// archiveObjectStoreAuthCodes are the S3 (and S3-compatible) API error codes
// that refuse the request's credentials or signature rather than answer
// about the object.
var archiveObjectStoreAuthCodes = map[string]struct{}{
	"AccessDenied":          {},
	"AllAccessDisabled":     {},
	"AccountProblem":        {},
	"ExpiredToken":          {},
	"InvalidAccessKeyId":    {},
	"InvalidToken":          {},
	"RequestTimeTooSkewed":  {},
	"SignatureDoesNotMatch": {},
	"TokenRefreshRequired":  {},
	"UnauthorizedAccess":    {},
}

// archiveObjectStoreAuthAzureCodes are the Azure Blob error codes that refuse
// the request's credentials, SAS or account rather than answer about the blob.
var archiveObjectStoreAuthAzureCodes = map[bloberror.Code]struct{}{
	bloberror.AccountIsDisabled:                 {},
	bloberror.AuthenticationFailed:              {},
	bloberror.AuthorizationFailure:              {},
	bloberror.AuthorizationPermissionMismatch:   {},
	bloberror.AuthorizationProtocolMismatch:     {},
	bloberror.AuthorizationResourceTypeMismatch: {},
	bloberror.AuthorizationServiceMismatch:      {},
	bloberror.AuthorizationSourceIPMismatch:     {},
	bloberror.InsufficientAccountPermissions:    {},
	bloberror.InvalidAuthenticationInfo:         {},
	bloberror.NoAuthenticationInformation:       {},
}

// archiveObjectStoreAccessFailure reports whether an object read failed
// because the controller could not authenticate to or reach the object store,
// which says nothing about the object and fails every archive of the store
// alike (an expired or rotated key, a revoked service account, a clock skew, a
// DNS, proxy, TLS or connection failure). The bucket is opened lazily, so
// these surface at the read:
//   - authentication and authorization: an HTTP 401 or 403 (GCS googleapi,
//     Azure azcore, any SDK error carrying an HTTP status), gocloud's
//     gcerrors.PermissionDenied, an S3 auth API code
//     (archiveObjectStoreAuthCodes), an Azure auth error code
//     (archiveObjectStoreAuthAzureCodes), an OAuth2 token fetch
//     (oauth2.RetrieveError), an Azure identity failure, an AWS request that
//     could not be signed (credential retrieval);
//   - transport, before any byte of the body (classifyArchiveObjectStreamError
//     counts a failure after it as a cut-off body): a request that got no
//     HTTP response (*url.Error: http.Client.Do fails only then, for example
//     when a proxy refuses the CONNECT, the TLS handshake times out, or the
//     connection drops before the headers; a provider's answer about the
//     object is a response, which the SDK turns into its own error type), a
//     net.OpError (dial, proxy connect, read or write on the connection), a
//     DNS failure, a TLS or certificate failure, a TLS handshake timeout, a
//     refused, reset, aborted or timed-out connection, an unreachable host or
//     network.
func archiveObjectStoreAccessFailure(bucket *blob.Bucket, err error) bool {
	var googleErr *googleapi.Error
	if archiveObjectErrorAs(bucket, err, &googleErr) && archiveAuthStatus(googleErr.Code) {
		return true
	}
	var azureErr *azcore.ResponseError
	if archiveObjectErrorAs(bucket, err, &azureErr) {
		if _, ok := archiveObjectStoreAuthAzureCodes[bloberror.Code(azureErr.ErrorCode)]; ok || archiveAuthStatus(azureErr.StatusCode) {
			return true
		}
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		if _, ok := archiveObjectStoreAuthCodes[apiErr.ErrorCode()]; ok {
			return true
		}
	}
	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) && archiveAuthStatus(statusErr.HTTPStatusCode()) {
		return true
	}
	if gcerrors.Code(err) == gcerrors.PermissionDenied {
		return true
	}
	var (
		retrieveErr *oauth2.RetrieveError
		azAuthErr   *azidentity.AuthenticationFailedError
		azReqErr    *azidentity.AuthenticationRequiredError
		signingErr  *awsv4.SigningError
	)
	if errors.As(err, &retrieveErr) || errors.As(err, &azAuthErr) || errors.As(err, &azReqErr) || errors.As(err, &signingErr) {
		return true
	}
	// net/http's TLS handshake timeout has no exported type; its message is
	// fixed ("net/http: TLS handshake timeout").
	if strings.Contains(err.Error(), "TLS handshake timeout") {
		return true
	}
	var (
		urlErr      *url.Error
		opErr       *net.OpError
		dnsErr      *net.DNSError
		verifyErr   *tls.CertificateVerificationError
		recordErr   tls.RecordHeaderError
		alertErr    tls.AlertError
		unknownCA   x509.UnknownAuthorityError
		hostnameErr x509.HostnameError
		invalidCert x509.CertificateInvalidError
	)
	if errors.As(err, &urlErr) || errors.As(err, &opErr) || errors.As(err, &dnsErr) || errors.As(err, &verifyErr) || errors.As(err, &recordErr) ||
		errors.As(err, &alertErr) || errors.As(err, &unknownCA) || errors.As(err, &hostnameErr) || errors.As(err, &invalidCert) {
		return true
	}
	for _, errno := range []error{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ETIMEDOUT} {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}

// archiveAuthStatus reports whether an HTTP status refuses the request's
// credentials or permissions.
func archiveAuthStatus(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// archiveObjectConfirmedAbsent reports whether err is a provider's own
// answer that the object does not exist, read from the provider error types
// linked into this module:
//   - GCS: storage.ErrObjectNotExist or a googleapi.Error with HTTP 404 (not
//     403, which gcsblob also maps to gcerrors.NotFound);
//   - Azure: an azcore.ResponseError with the BlobNotFound code (not an HTTP
//     404 without it, which a proxy or a misrouted endpoint also answers; not
//     ContainerNotFound: the container is right but the configured account
//     may not be; not a DNS failure);
//   - S3: the NoSuchKey error type or API error code (not NotFound: GetObject
//     reports a 404 with no body, which a proxy or a misrouted endpoint also
//     answers, as a generic "NotFound" API error, and the s3types.NotFound
//     type comes only from Head requests; not NoSuchBucket, which the
//     configured endpoint decides);
//   - fileblob: a missing file (the driver's own *fs.PathError with ENOENT).
func archiveObjectConfirmedAbsent(bucket *blob.Bucket, err error) bool {
	if errors.Is(err, cloudstorage.ErrObjectNotExist) {
		return true
	}
	var googleErr *googleapi.Error
	if archiveObjectErrorAs(bucket, err, &googleErr) && googleErr.Code == http.StatusNotFound {
		return true
	}
	var azureErr *azcore.ResponseError
	if archiveObjectErrorAs(bucket, err, &azureErr) {
		if azureErr.ErrorCode == string(bloberror.BlobNotFound) {
			return true
		}
	}
	var noSuchKey *s3types.NoSuchKey
	if errors.As(err, &noSuchKey) {
		return true
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchKey" {
		return true
	}
	// fileblob returns os.Stat's error itself; a path error deeper in another
	// driver's error (a missing credentials file) is no answer about the
	// object.
	if coded, ok := err.(interface{ Unwrap() []error }); ok {
		if causes := coded.Unwrap(); len(causes) > 0 {
			if pathErr, ok := causes[0].(*fs.PathError); ok && errors.Is(pathErr.Err, fs.ErrNotExist) {
				return true
			}
		}
	}
	return false
}

// archiveObjectErrorAs is bucket.ErrorAs (the driver's own conversion) with
// errors.As as a fallback for a provider error wrapped inside the driver's.
func archiveObjectErrorAs(bucket *blob.Bucket, err error, target any) bool {
	if bucket != nil && bucket.ErrorAs(err, target) {
		return true
	}
	return errors.As(err, target)
}

// isPermanentArchiveError reports whether err is a cause known to be
// permanent for the archive as it stands:
//   - a failure marked by markRunArchiveUnreadable at its source (an object
//     read marks a provider-confirmed missing object there,
//     classifyArchiveObjectReadError);
//   - a missing local file (ENOENT);
//   - an archive over a report or scan bound, or with a JSONL record longer
//     than the scanner admits.
//
// A failure marked retryable (markRunArchiveReadRetryable) is never
// permanent, whatever it wraps.
func isPermanentArchiveError(err error) bool {
	if err == nil || errors.Is(err, errRunArchiveReadRetryable) {
		return false
	}
	if errors.Is(err, errRunArchiveUnreadable) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, errArchiveReportBound) || errors.Is(err, bufio.ErrTooLong) {
		return true
	}
	var budgetErr *archiveScanBudgetError
	return errors.As(err, &budgetErr)
}

// isTransientArchiveError reports whether reading a run's archive failed for
// a reason that may pass when retried. Only the causes isPermanentArchiveError
// knows are permanent; everything else is transient: a context deadline or
// cancellation (which also ends every wait to reserve, admit or materialize
// an archive), a store read marked by markRunArchiveLookupTransient, an
// object-store failure (throttling, 5xx, an unclassified SDK error), a local
// I/O failure (ENOSPC, EMFILE, EIO), a cut-off read (io.ErrUnexpectedEOF), or
// an admission that raced a configuration change. Classing an unknown cause
// transient refuses a save once more; classing it permanent could freeze
// generated text as the analyst's.
func isTransientArchiveError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRunArchiveLookupFailed) || errors.Is(err, errRunArchiveReadRetryable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	return !isPermanentArchiveError(err)
}

// transientArchiveErrorOrNil returns err when it is transient, otherwise nil:
// a permanent failure is reported as an absent archive.
func transientArchiveErrorOrNil(err error) error {
	if isTransientArchiveError(err) {
		return err
	}
	return nil
}

// storedRecordUnreadable reports whether a metadata store read failed because
// the row is absent (sql.ErrNoRows) or cannot be decoded (a column scan or
// JSON column decode error) — the row as stored decides it, so the read is
// not retried. Any other store error (a driver, connection or busy failure)
// may pass when retried.
func storedRecordUnreadable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sql.ErrNoRows) {
		return true
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
		return true
	}
	// database/sql reports a column it cannot convert as
	// "sql: Scan error on column index N, name ...: <conversion error>". Scan
	// wraps the conversion error with %w, but convertAssign formats that error
	// itself with fmt.Errorf and %v (no exported type, and its strconv cause
	// is not wrapped), so no error type reaches it and the message is the
	// only mark it carries.
	return strings.Contains(err.Error(), "sql: Scan error on column index")
}

// The bound on how long an archive that keeps failing with a transient error
// of its own (errRunArchiveFailing) refuses commentary saves
// (archiveUnavailableTracker). Transient is the default for an unrecognized
// failure, so an archive broken for good in a way nothing marks permanent
// would otherwise refuse every save that adds text, forever. After
// archiveUnavailableMaxFailures failed save attempts spanning at least
// archiveUnavailableMaxSpan, with no successful read of the archive between
// them, the archive is treated as absent until a read succeeds. A successful
// read (a save's, or a page's that loads the commentary) on this controller
// ends a streak, so failures add up while nothing here could read the
// archive, even hours apart. A streak whose last failure is
// archiveUnavailableStreakExpiry old also ends: reads may have succeeded on
// another replica meanwhile, and one new failure must not trip a bound
// reached from failures long past. At most archiveUnavailableMaxRuns runs are tracked per controller; the
// streak whose last failure is oldest is dropped to admit a new one.
const (
	archiveUnavailableMaxFailures = 5
	archiveUnavailableMaxSpan     = 10 * time.Minute
	archiveUnavailableMaxRuns     = 1024
	// archiveUnavailableStreakExpiry is how long after its last failure a
	// streak is forgotten; the next failure starts a new one.
	archiveUnavailableStreakExpiry = 24 * time.Hour
)

// archiveUnavailableStreak is a run's current run of archive-caused read
// failures with no success between them.
type archiveUnavailableStreak struct {
	first    time.Time
	last     time.Time
	failures int
}

// archiveUnavailableState is where a run's streak stands after a failure:
// exhausted once it has lasted past the bound (the archive is treated as
// absent); otherwise how many more failed attempts, and how much more time
// since the first, the bound still needs.
type archiveUnavailableState struct {
	exhausted         bool
	remainingFailures int
	remainingSpan     time.Duration
}

// archiveUnavailableTracker records, per run, consecutive failed commentary
// save attempts whose archive read failed for a reason of the archive's own
// (errRunArchiveFailing). In memory and per controller: a restart or another
// replica starts over, which only delays the bound. The zero value is ready
// to use and safe for concurrent use.
type archiveUnavailableTracker struct {
	mu      sync.Mutex
	streaks map[string]archiveUnavailableStreak
	now     func() time.Time // nil: time.Now
}

// failed records an archive-caused failure to read testID's archive and
// reports where the streak now stands.
func (t *archiveUnavailableTracker) failed(testID string) archiveUnavailableState {
	now := time.Now()
	if t.now != nil {
		now = t.now()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.streaks == nil {
		t.streaks = make(map[string]archiveUnavailableStreak)
	}
	streak, ok := t.streaks[testID]
	// A clock stepped back past the last failure starts over rather than
	// counting a span that may not have passed; so does a streak idle past
	// archiveUnavailableStreakExpiry.
	if !ok || now.Before(streak.last) || now.Sub(streak.last) >= archiveUnavailableStreakExpiry {
		if !ok && len(t.streaks) >= archiveUnavailableMaxRuns {
			t.dropOldestLocked()
		}
		streak = archiveUnavailableStreak{first: now}
	}
	streak.last = now
	streak.failures++
	t.streaks[testID] = streak
	state := archiveUnavailableState{
		remainingFailures: max(0, archiveUnavailableMaxFailures-streak.failures),
		remainingSpan:     max(0, archiveUnavailableMaxSpan-now.Sub(streak.first)),
	}
	state.exhausted = state.remainingFailures == 0 && state.remainingSpan == 0
	return state
}

// succeeded ends testID's failure streak.
func (t *archiveUnavailableTracker) succeeded(testID string) {
	t.mu.Lock()
	delete(t.streaks, testID)
	t.mu.Unlock()
}

// dropOldestLocked removes the streak whose last failure is oldest. The
// caller holds t.mu.
func (t *archiveUnavailableTracker) dropOldestLocked() {
	oldestID, found := "", false
	var oldest time.Time
	for id, streak := range t.streaks {
		if !found || streak.last.Before(oldest) {
			oldestID, oldest, found = id, streak.last, true
		}
	}
	if found {
		delete(t.streaks, oldestID)
	}
}
