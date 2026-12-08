package api

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"gocloud.dev/gcerrors"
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

// isPermanentArchiveError reports whether err is a cause known to be
// permanent for the archive as it stands:
//   - a failure marked by markRunArchiveUnreadable at its source;
//   - a missing file (ENOENT) or a missing object (gcerrors.NotFound);
//   - an archive over a report or scan bound, or with a JSONL record longer
//     than the scanner admits.
func isPermanentArchiveError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRunArchiveUnreadable) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, errArchiveReportBound) || errors.Is(err, bufio.ErrTooLong) {
		return true
	}
	var budgetErr *archiveScanBudgetError
	if errors.As(err, &budgetErr) {
		return true
	}
	return gcerrors.Code(err) == gcerrors.NotFound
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
	if errors.Is(err, errRunArchiveLookupFailed) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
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
	// "sql: Scan error on column index N, name ...", wrapping the conversion
	// failure with %v, so the message is the only mark it carries.
	return strings.Contains(err.Error(), "sql: Scan error on column index")
}
