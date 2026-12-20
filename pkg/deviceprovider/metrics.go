package deviceprovider

import (
	"context"
	"time"
)

// MetricsReader is the seam for a provider whose platform reports device
// metrics through its own API (a device cloud's performance endpoint). The
// appium sampler tries it first for every metric when the session's
// provider implements it. No provider implements it yet: generic and local
// have no such API, and no device cloud adapter has been verified.
type MetricsReader interface {
	// ReadMetrics returns the current values of the named metrics
	// (protocol.DeviceMetric*) for the session the record describes; a
	// metric the provider cannot supply is left out, not zero. Counters
	// (network bytes) are the provider's running totals: the sampler
	// reports their change between samples.
	ReadMetrics(ctx context.Context, record SessionRecord, metrics []string) (map[string]float64, error)
}

// ArtifactDeviceMetrics is the artifact kind of a provider's post-session
// device metrics: the full-resolution series a device cloud makes
// available after the session ends. Only the seam exists: no provider
// supplies one yet, and storing it is later work.
const ArtifactDeviceMetrics = "device_metrics"

// DeviceMetricsArtifact is a provider's post-session metrics series.
type DeviceMetricsArtifact struct {
	Kind        string
	ContentType string
	Body        []byte
	// From and To bound the series.
	From, To time.Time
}

// MetricsArtifactProvider is the seam for a provider that offers the
// device_metrics artifact once a session has ended.
type MetricsArtifactProvider interface {
	DeviceMetricsArtifact(ctx context.Context, record SessionRecord) (*DeviceMetricsArtifact, error)
}

// ArtifactCrashLog is the artifact kind of a provider's own crash log for
// a session (BrowserStack documents one per session; Kobiton's is
// unverified).
const ArtifactCrashLog = "crash_log"

// CrashLogArtifact is a provider's crash log for an ended session.
type CrashLogArtifact struct {
	Kind        string
	ContentType string
	Body        []byte
}

// CrashLogProvider is the seam for a provider that offers its own crash log
// once a session has ended (detection signal 3, after the device log and
// the app state). No provider implements it yet: generic and local have
// none, and the device cloud adapters come later.
type CrashLogProvider interface {
	CrashLog(ctx context.Context, record SessionRecord) (*CrashLogArtifact, error)
}
