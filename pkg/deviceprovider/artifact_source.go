package deviceprovider

import (
	"context"
	"errors"
	"io"
)

// ErrArtifactNotReady is what an ArtifactSource answers while the
// provider is still preparing a session's artifact.
var ErrArtifactNotReady = errors.New("the provider's artifact is not ready yet")

// ArtifactSource is a provider that records a session itself (a device
// cloud turns its own recording on through capabilities in Plan) and
// serves the recording once the session ends. A provider without it leaves
// recording to the Appium session (the generic and local providers). The
// device cloud adapters have it once bound to a run (Binder).
type ArtifactSource interface {
	// SessionVideo writes the session's video to w, at most limit bytes,
	// and returns how many it wrote. It answers ErrArtifactNotReady while
	// the provider is still preparing it; the caller asks again until its
	// fetch time runs out.
	SessionVideo(ctx context.Context, record SessionRecord, w io.Writer, limit int64) (int64, error)
}

// RecordCompleter is a provider whose API knows more about an open session
// than the capabilities it answered with: the device model, and the
// session's page on the provider's dashboard.
type RecordCompleter interface {
	// CompleteRecord returns record with what the API adds. On an error the
	// record comes back as it was.
	CompleteRecord(ctx context.Context, record SessionRecord) (SessionRecord, error)
}
