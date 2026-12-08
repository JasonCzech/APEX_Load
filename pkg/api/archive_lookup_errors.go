package api

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"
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

// classifyArchiveObjectReadError marks an error from reading an archive
// object from bucket at its source: permanent when the provider confirmed the
// object is absent (archiveObjectConfirmedAbsent) or gocloud refused the read
// as invalid or unsupported (gcerrors.InvalidArgument, gcerrors.Unimplemented,
// which a retry repeats), retryable otherwise. gocloud's gcerrors.NotFound is
// not used: gcsblob maps every HTTP 403 to it and azureblob any "no such host"
// DNS failure, both of which may pass when retried.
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
	return markRunArchiveReadRetryable(err)
}

// archiveObjectConfirmedAbsent reports whether err is a provider's own
// answer that the object does not exist, read from the provider error types
// linked into this module:
//   - GCS: storage.ErrObjectNotExist or a googleapi.Error with HTTP 404 (not
//     403, which gcsblob also maps to gcerrors.NotFound);
//   - Azure: an azcore.ResponseError with the BlobNotFound code, or an HTTP
//     404 with no code (not ContainerNotFound: the container is right but the
//     configured account may not be, and not a DNS failure);
//   - S3: the NoSuchKey/NotFound error types or API error codes (not
//     NoSuchBucket, which the configured endpoint decides);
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
		if azureErr.ErrorCode == string(bloberror.BlobNotFound) || azureErr.StatusCode == http.StatusNotFound && azureErr.ErrorCode == "" {
			return true
		}
	}
	var noSuchKey *s3types.NoSuchKey
	var notFound *s3types.NotFound
	if errors.As(err, &noSuchKey) || errors.As(err, &notFound) {
		return true
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		if code := apiErr.ErrorCode(); code == "NoSuchKey" || code == "NotFound" {
			return true
		}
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
// refuses commentary saves (archiveUnavailableTracker). Transient is the
// default for an unrecognized failure, so an archive broken for good in a way
// nothing marks permanent would otherwise refuse every save that adds text,
// forever. After archiveUnavailableMaxFailures consecutive failures spanning
// at least archiveUnavailableMaxSpan the archive is treated as absent until a
// read succeeds. A gap longer than archiveUnavailableStreakGap between two
// failures starts a new streak, so occasional failures days apart never add
// up. At most archiveUnavailableMaxRuns runs are tracked per controller; the
// oldest streak is dropped to admit a new one.
const (
	archiveUnavailableMaxFailures = 5
	archiveUnavailableMaxSpan     = 10 * time.Minute
	archiveUnavailableStreakGap   = 30 * time.Minute
	archiveUnavailableMaxRuns     = 1024
)

// archiveUnavailableStreak is a run's current run of transient archive read
// failures with no success between them.
type archiveUnavailableStreak struct {
	first    time.Time
	last     time.Time
	failures int
}

// archiveUnavailableTracker records, per run, consecutive transient failures
// to read its archive. In memory and per controller: a restart or another
// replica starts over, which only delays the bound. The zero value is ready
// to use and safe for concurrent use.
type archiveUnavailableTracker struct {
	mu      sync.Mutex
	streaks map[string]archiveUnavailableStreak
	now     func() time.Time // nil: time.Now
}

// failed records a transient failure to read testID's archive and reports
// whether the failures have now lasted past the bound, so the archive is to
// be treated as absent.
func (t *archiveUnavailableTracker) failed(testID string) bool {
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
	if !ok || now.Sub(streak.last) > archiveUnavailableStreakGap || now.Before(streak.last) {
		if !ok && len(t.streaks) >= archiveUnavailableMaxRuns {
			t.dropOldestLocked()
		}
		streak = archiveUnavailableStreak{first: now}
	}
	streak.last = now
	streak.failures++
	t.streaks[testID] = streak
	return streak.failures >= archiveUnavailableMaxFailures && now.Sub(streak.first) >= archiveUnavailableMaxSpan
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
