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
// recording to the Appium session (the generic and local providers). No
// provider implements it yet: the device cloud adapters add it.
type ArtifactSource interface {
	// SessionVideo writes the session's video to w, at most limit bytes,
	// and returns how many it wrote. It answers ErrArtifactNotReady while
	// the provider is still preparing it; the caller asks again until its
	// fetch time runs out.
	SessionVideo(ctx context.Context, record SessionRecord, w io.Writer, limit int64) (int64, error)
}
