package api

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

// Debug sessions, replays and editor calibration open an app file without a
// run that could keep its reference. They share the uploads of this process:
// one at a time per file and account, whose reference serves later sessions
// for an hour. Runs do not: each uploads its own.

const (
	sharedDeviceAppRetention = time.Hour
	// sharedDeviceAppFailureRetention is how long the failure of an upload
	// waits for the caller who was told to come back for it.
	sharedDeviceAppFailureRetention = 2 * time.Minute
	// maxSharedDeviceApps bounds the uploads kept or under way.
	maxSharedDeviceApps = 64
	// sharedDeviceAppBudget bounds one upload, which may outlive the request
	// that asked for it.
	sharedDeviceAppBudget = 30 * time.Minute
)

// errDeviceAppStillUploading answers a caller that stopped waiting; the
// upload goes on.
var errDeviceAppStillUploading = errors.New("the app is still being uploaded to the device provider: try again in a moment")

// deviceAppRequestWait is how long a request waits for its app's upload.
var deviceAppRequestWait = 2 * time.Minute

var errTooManyDeviceApps = errors.New("too many apps are being uploaded to device providers: try again in a moment")

var (
	sharedDeviceApps = newDeviceAppRegistry(time.Now)
	// sharedDeviceAppKey keys the accounts of sharedDeviceApps, which never
	// leave the process.
	sharedDeviceAppKey = randomDeviceAppKey()
)

func randomDeviceAppKey() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}

type deviceAppRegistry struct {
	now     func() time.Time
	mu      sync.Mutex
	uploads map[deviceAppKey]*sharedDeviceApp
}

type sharedDeviceApp struct {
	cancel context.CancelFunc
	done   chan struct{}
	// credential is what the upload authenticates with (deviceAppRequest).
	credential string
	// waiting counts the callers waiting; guarded by the registry's mu.
	waiting int
	// promised is set once a caller was told to come back for the upload,
	// which then goes on without one.
	promised bool
	// ref, err and finished are set before done is closed.
	ref      string
	err      error
	finished time.Time
}

func newDeviceAppRegistry(now func() time.Time) *deviceAppRegistry {
	return &deviceAppRegistry{now: now, uploads: map[deviceAppKey]*sharedDeviceApp{}}
}

// upload returns the reference of the request's file in its account, from an
// earlier upload, one under way, or a new one. A caller whose deadline
// passes leaves the upload running and may come back for it; without such a
// caller, the upload is stopped when the last one waiting cancels. When an
// upload with another access key of the account fails, this caller tries once
// with its own.
func (r *deviceAppRegistry) upload(ctx context.Context, request deviceAppRequest) (string, error) {
	ref, another, err := r.join(ctx, request, false)
	if another {
		ref, _, err = r.join(ctx, request, true)
	}
	return ref, err
}

// join waits for the upload under way or starts one. another reports a
// failure that was not this caller's: own then joins no upload with another
// access key.
func (r *deviceAppRegistry) join(ctx context.Context, request deviceAppRequest, own bool) (ref string, another bool, err error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	r.mu.Lock()
	shared := r.uploads[request.key]
	if shared != nil && !shared.finished.IsZero() && (shared.err != nil || r.expiredLocked(shared)) {
		delete(r.uploads, request.key)
		if shared.err != nil && !r.expiredLocked(shared) && shared.credential == request.credential {
			// The failure this caller was told to come back for, said once.
			r.mu.Unlock()
			return "", false, shared.err
		}
		shared = nil
	}
	if own && shared != nil && shared.finished.IsZero() && shared.credential != request.credential {
		shared = nil
	}
	started := shared == nil
	if started {
		if !r.makeRoomLocked() {
			r.mu.Unlock()
			return "", false, errTooManyDeviceApps
		}
		// Values and cancellation of the first caller must not decide the
		// upload others join.
		uploadCtx, cancel := context.WithTimeout(context.Background(), sharedDeviceAppBudget)
		shared = &sharedDeviceApp{cancel: cancel, done: make(chan struct{}), credential: request.credential}
		r.uploads[request.key] = shared
		go r.run(uploadCtx, request, shared)
	}
	shared.waiting++
	r.mu.Unlock()

	select {
	case <-shared.done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	shared.waiting--
	if !shared.finished.IsZero() {
		var file deviceprovider.AppFileError
		another = shared.err != nil && !started && shared.credential != request.credential && !errors.As(shared.err, &file)
		if shared.err != nil && !another && r.uploads[request.key] == shared {
			// Said to this caller: it is not kept for the next one.
			delete(r.uploads, request.key)
		}
		return shared.ref, another, shared.err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		shared.promised = true
		return "", false, errDeviceAppStillUploading
	}
	if shared.waiting == 0 && !shared.promised {
		shared.cancel()
		// A caller that comes now starts afresh.
		if r.uploads[request.key] == shared {
			delete(r.uploads, request.key)
		}
	}
	return "", false, err
}

// expiredLocked reports a finished upload whose result is no longer given.
func (r *deviceAppRegistry) expiredLocked(shared *sharedDeviceApp) bool {
	retention := sharedDeviceAppRetention
	if shared.err != nil {
		retention = sharedDeviceAppFailureRetention
	}
	return r.now().Sub(shared.finished) >= retention
}

func (r *deviceAppRegistry) run(ctx context.Context, request deviceAppRequest, shared *sharedDeviceApp) {
	defer shared.cancel()
	ref, err := request.send(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("the app upload took too long")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	shared.ref, shared.err, shared.finished = ref, err, r.now()
	if err != nil && !shared.promised && r.uploads[request.key] == shared {
		// The next caller tries again.
		delete(r.uploads, request.key)
	}
	close(shared.done)
}

// makeRoomLocked drops expired entries, then the oldest finished one when
// the registry is full; it reports whether there is room.
func (r *deviceAppRegistry) makeRoomLocked() bool {
	var oldest deviceAppKey
	var oldestAt time.Time
	for key, shared := range r.uploads {
		switch {
		case shared.finished.IsZero():
		case r.expiredLocked(shared):
			delete(r.uploads, key)
		case oldestAt.IsZero() || shared.finished.Before(oldestAt):
			oldest, oldestAt = key, shared.finished
		}
	}
	if len(r.uploads) >= maxSharedDeviceApps && !oldestAt.IsZero() {
		delete(r.uploads, oldest)
	}
	return len(r.uploads) < maxSharedDeviceApps
}

// writeDeviceAppUploadError answers a request whose app was not uploaded. Its
// messages are written for the caller (the provider's own, without the
// credential), so they are not hidden as writeError hides a server fault.
func writeDeviceAppUploadError(w http.ResponseWriter, err error) {
	status, message := http.StatusBadGateway, err.Error()
	var script deviceAppScriptError
	var file deviceprovider.AppFileError
	switch {
	case errors.As(err, &script), errors.As(err, &file):
		// The provider was not asked, or did not refuse.
		status = http.StatusUnprocessableEntity
	case errors.Is(err, context.Canceled):
		status, message = http.StatusRequestTimeout, "the request was canceled while its app was uploaded"
	case errors.Is(err, errDeviceAppStillUploading), errors.Is(err, errTooManyDeviceApps):
		status = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", "15")
	}
	writeJSON(w, status, map[string]string{"error": scrubClientErrorMessage(message)})
}

// deviceAppForRequest uploads the app file of a replay or calibration that
// answers its request when it is done. The request waits at most
// deviceAppRequestWait for the upload, which goes on after that, and its
// connection stays open that long.
func deviceAppForRequest(ctx context.Context, w http.ResponseWriter, script *dsl.Script, resolver engine.SecretResolver) (*dsl.Script, error) {
	if _, has := deviceAppFile(script); !has {
		return script, nil
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(deviceAppRequestWait + classicReplayErrorWriteGrace))
	ctx, cancel := context.WithTimeout(ctx, deviceAppRequestWait)
	defer cancel()
	return deviceAppScriptForDebug(ctx, script, resolver)
}

// deviceAppScriptForDebug replaces the app file of a debug, replay or
// calibration script with its uploaded reference.
func deviceAppScriptForDebug(ctx context.Context, script *dsl.Script, resolver engine.SecretResolver) (*dsl.Script, error) {
	if _, has := deviceAppFile(script); !has {
		return script, nil
	}
	request, err := resolveDeviceApp(script, script.ProjectID, resolver, sharedDeviceAppKey)
	if err != nil {
		return nil, err
	}
	// Another session's upload is no way around the project's own check.
	source, err := request.open()
	if err != nil {
		return nil, deviceAppScriptError{errors.New("upload the app " + request.file.FileName + ": the stored app file could not be opened: select the file again")}
	}
	_ = source.Close()
	ref, err := sharedDeviceApps.upload(ctx, request)
	if err != nil {
		return nil, err
	}
	return withUploadedDeviceApp(script, &DeviceAppUpload{Provider: request.key.provider, Ref: ref, SHA256: request.key.sha256}), nil
}
