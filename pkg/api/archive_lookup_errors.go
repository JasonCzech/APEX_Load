package api

import (
	"context"
	"errors"
	"fmt"
	"net"

	"gocloud.dev/gcerrors"
)

// errRunArchiveLookupFailed marks an archive lookup that failed for a reason
// a retry may clear (a store read), as opposed to a run whose archive is
// absent or cannot be read at all.
var errRunArchiveLookupFailed = errors.New("run archive lookup failed")

// markRunArchiveLookupTransient marks err as a lookup failure a retry may
// clear.
func markRunArchiveLookupTransient(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errRunArchiveLookupFailed, err)
}

// isTransientArchiveError reports whether reading a run's archive failed for
// a reason that may pass when retried:
//   - a context deadline or cancellation, which also ends every wait to
//     reserve, admit or materialize an archive (those waits wrap the context
//     error);
//   - a store read marked by markRunArchiveLookupTransient;
//   - an object-store or network failure that is not about the object itself.
//
// Everything else is permanent for this archive as it stands: missing or
// corrupt files, a missing or unsupported backend, an archive over the
// materialization budget, or evidence that does not decode.
func isTransientArchiveError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRunArchiveLookupFailed) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	switch gcerrors.Code(err) {
	case gcerrors.Internal, gcerrors.ResourceExhausted, gcerrors.DeadlineExceeded, gcerrors.Canceled:
		return true
	}
	// Network failures only: net.Error alone would also match a
	// syscall.Errno such as ENOENT from a missing file.
	var opErr *net.OpError
	var dnsErr *net.DNSError
	return errors.As(err, &opErr) || errors.As(err, &dnsErr)
}

// transientArchiveErrorOrNil returns err when it is transient, otherwise nil:
// a permanent failure is reported as an absent archive.
func transientArchiveErrorOrNil(err error) error {
	if isTransientArchiveError(err) {
		return err
	}
	return nil
}
