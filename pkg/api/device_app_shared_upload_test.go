package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// useDeviceAppRegistry gives a test its own shared uploads and clock.
func useDeviceAppRegistry(t *testing.T) (*deviceAppRegistry, *fakeRegistryClock) {
	t.Helper()
	clock := &fakeRegistryClock{at: time.Now()}
	previous := sharedDeviceApps
	sharedDeviceApps = newDeviceAppRegistry(clock.now)
	t.Cleanup(func() { sharedDeviceApps = previous })
	return sharedDeviceApps, clock
}

type fakeRegistryClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeRegistryClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fakeRegistryClock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func (r *deviceAppRegistry) waitingCallers() (callers int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, shared := range r.uploads {
		callers += shared.waiting
	}
	return callers
}

func uploadForDebug(ctx context.Context, script *dsl.Script) (string, error) {
	executable, err := deviceAppScriptForDebug(ctx, script, nil)
	if err != nil {
		return "", err
	}
	return executable.Config.Appium.App.Ref, nil
}

func TestSharedAppUploadIsOneForItsCallers(t *testing.T) {
	registry, clock := useDeviceAppRegistry(t)
	cloud := newGatedDeviceCloud()
	useFakeDeviceCloud(t, cloud)
	file := storedTestApp(t, storage.DefaultProjectID, "build 120")
	script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: file})

	refs, errs := make([]string, 8), make([]error, 8)
	var callers sync.WaitGroup
	for i := range refs {
		callers.Add(1)
		go func() {
			defer callers.Done()
			refs[i], errs[i] = uploadForDebug(context.Background(), script)
		}()
	}
	eventually(t, "every caller to wait", func() bool { return registry.waitingCallers() == len(refs) })
	close(cloud.gate)
	callers.Wait()
	for i := range refs {
		if errs[i] != nil || refs[i] != "bs://upload-1" {
			t.Fatalf("caller %d = %q, %v", i, refs[i], errs[i])
		}
	}

	// A later session within the hour uses it; after that the app is sent
	// again, as it is for another account.
	clock.pass(sharedDeviceAppRetention - time.Second)
	if ref, err := uploadForDebug(context.Background(), script); err != nil || ref != "bs://upload-1" {
		t.Fatalf("within the hour = %q, %v", ref, err)
	}
	clock.pass(time.Second)
	if ref, err := uploadForDebug(context.Background(), script); err != nil || ref != "bs://upload-2" {
		t.Fatalf("after the hour = %q, %v", ref, err)
	}
	other := deviceAppScript("s", strings.Replace(testDeviceAppHub, "lab:", "qa:", 1), dsl.AppiumAppConfig{File: file})
	if ref, err := uploadForDebug(context.Background(), other); err != nil || ref != "bs://upload-3" {
		t.Fatalf("another account = %q, %v", ref, err)
	}

	// An earlier upload is no way around the project's own check of the file.
	foreign := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: file})
	foreign.ProjectID = "another-project"
	if ref, err := uploadForDebug(context.Background(), foreign); err == nil {
		t.Fatalf("another project got %q", ref)
	}
	if err := os.Remove(strings.TrimPrefix(file.StorageRef, "file://")); err != nil {
		t.Fatal(err)
	}
	if ref, err := uploadForDebug(context.Background(), script); err == nil || !strings.Contains(err.Error(), "select the file again") {
		t.Fatalf("a removed file = %q, %v", ref, err)
	}
	if cloud.count() != 3 {
		t.Fatalf("uploads = %v", cloud.uploads)
	}
}

func TestSharedAppUploadOutlivesACallersDeadline(t *testing.T) {
	registry, _ := useDeviceAppRegistry(t)
	cloud := newGatedDeviceCloud()
	useFakeDeviceCloud(t, cloud)
	script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := uploadForDebug(short, script); !errors.Is(err, errDeviceAppStillUploading) {
		t.Fatalf("a caller past its deadline = %v", err)
	}
	// Another caller that gives up does not end what the first was told to
	// come back for.
	gaveUp, giveUp := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := uploadForDebug(gaveUp, script); done <- err }()
	eventually(t, "the second caller to wait", func() bool { return registry.waitingCallers() == 1 })
	giveUp()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled caller = %v", err)
	}
	close(cloud.gate)
	if ref, err := uploadForDebug(context.Background(), script); err != nil || ref != "bs://upload-1" || cloud.canceled != 0 {
		t.Fatalf("the retry = %q, %v", ref, err)
	}
}

func TestSharedAppUploadIsCanceledWithItsLastCaller(t *testing.T) {
	registry, _ := useDeviceAppRegistry(t)
	cloud := newGatedDeviceCloud()
	useFakeDeviceCloud(t, cloud)
	script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := uploadForDebug(ctx, script); done <- err }()
	}
	eventually(t, "both callers to wait", func() bool { return registry.waitingCallers() == 2 })
	cancel()
	for range 2 {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("a canceled caller = %v", err)
		}
	}
	eventually(t, "the upload to be canceled", func() bool {
		cloud.mu.Lock()
		defer cloud.mu.Unlock()
		return cloud.canceled == 1
	})
	// The next caller starts afresh.
	close(cloud.gate)
	if ref, err := uploadForDebug(context.Background(), script); err != nil || ref != "bs://upload-2" {
		t.Fatalf("after the cancel = %q, %v", ref, err)
	}
}

func TestSharedAppUploadRetriesAFailureAndIsBounded(t *testing.T) {
	registry, _ := useDeviceAppRegistry(t)
	cloud := &fakeDeviceCloud{err: errors.New("the app is not signed")}
	useFakeDeviceCloud(t, cloud)
	script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	if _, err := uploadForDebug(context.Background(), script); err == nil || !strings.Contains(err.Error(), "the app is not signed") {
		t.Fatalf("a failed upload = %v", err)
	}
	cloud.err = nil
	if ref, err := uploadForDebug(context.Background(), script); err != nil || ref != "bs://upload-2" {
		t.Fatalf("after a failure = %q, %v", ref, err)
	}

	// Full of finished uploads, the oldest gives way; full of running ones,
	// a new one is refused.
	account := func(i int) *dsl.Script {
		moved := *script
		moved.Config.Appium.ServerURL = strings.Replace(testDeviceAppHub, "lab:", fmt.Sprintf("lab%d:", i), 1)
		return &moved
	}
	for i := range maxSharedDeviceApps {
		if _, err := uploadForDebug(context.Background(), account(i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(registry.uploads) != maxSharedDeviceApps {
		t.Fatalf("kept uploads = %d", len(registry.uploads))
	}
	registry.mu.Lock()
	for _, shared := range registry.uploads {
		shared.finished = time.Time{}
	}
	registry.mu.Unlock()
	if _, err := uploadForDebug(context.Background(), account(maxSharedDeviceApps)); !errors.Is(err, errTooManyDeviceApps) {
		t.Fatalf("a full registry = %v", err)
	}
}

// A caller who was told to come back learns once why the upload failed, for
// two minutes; the next try sends the app again.
func TestSharedAppUploadFailureWaitsForItsCaller(t *testing.T) {
	for name, tc := range map[string]struct {
		passed  time.Duration
		failure bool
	}{
		"in time": {sharedDeviceAppFailureRetention - time.Second, true},
		"later":   {sharedDeviceAppFailureRetention, false},
	} {
		t.Run(name, func(t *testing.T) {
			registry, clock := useDeviceAppRegistry(t)
			cloud := newGatedDeviceCloud()
			cloud.err = errors.New("the app is not signed")
			useFakeDeviceCloud(t, cloud)
			script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
			short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			if _, err := uploadForDebug(short, script); !errors.Is(err, errDeviceAppStillUploading) {
				t.Fatalf("a caller past its deadline = %v", err)
			}
			close(cloud.gate)
			eventually(t, "the upload to fail", func() bool {
				registry.mu.Lock()
				defer registry.mu.Unlock()
				for _, shared := range registry.uploads {
					return !shared.finished.IsZero()
				}
				return false
			})
			cloud.err = nil
			clock.pass(tc.passed)
			ref, err := uploadForDebug(context.Background(), script)
			if tc.failure {
				if err == nil || !strings.Contains(err.Error(), "the app is not signed") || cloud.count() != 1 {
					t.Fatalf("the retry = %q, %v, uploads = %v", ref, err, cloud.uploads)
				}
				ref, err = uploadForDebug(context.Background(), script)
			}
			if err != nil || ref != "bs://upload-2" {
				t.Fatalf("the next try = %q, %v", ref, err)
			}
		})
	}
}

// One caller was told to come back, another waited to the end and heard of the
// failure: the next try is a new upload.
func TestSharedAppUploadFailureIsSaidOnce(t *testing.T) {
	registry, _ := useDeviceAppRegistry(t)
	cloud := newGatedDeviceCloud()
	cloud.err = errors.New("the app is not signed")
	useFakeDeviceCloud(t, cloud)
	script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := uploadForDebug(short, script); !errors.Is(err, errDeviceAppStillUploading) {
		t.Fatalf("a caller past its deadline = %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := uploadForDebug(context.Background(), script); done <- err }()
	eventually(t, "the second caller to wait", func() bool { return registry.waitingCallers() == 1 })
	close(cloud.gate)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "the app is not signed") {
		t.Fatalf("the caller that waited = %v", err)
	}
	cloud.err = nil
	if ref, err := uploadForDebug(context.Background(), script); err != nil || ref != "bs://upload-2" {
		t.Fatalf("the next try = %q, %v", ref, err)
	}
}

// A caller whose own access key is not the one that failed tries once with
// it; one with the same key, or the same broken file, gets the answer.
func TestSharedAppUploadTriesTheCallersOwnKey(t *testing.T) {
	for name, tc := range map[string]struct {
		key     string
		err     error
		uploads int
	}{
		"another key":                 {"new-key", errors.New("HTTP 401"), 2},
		"the same key":                {"lab-key", errors.New("HTTP 401"), 1},
		"another key, a changed file": {"new-key", deviceprovider.AppFileError("the stored app file is not the one the script names"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			registry, _ := useDeviceAppRegistry(t)
			cloud := newGatedDeviceCloud()
			cloud.err = tc.err
			useFakeDeviceCloud(t, cloud)
			script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
			joiner := *script
			joiner.Config.Appium.ServerURL = strings.Replace(testDeviceAppHub, "lab-key", tc.key, 1)
			done := make(chan error, 2)
			go func() { _, err := uploadForDebug(context.Background(), script); done <- err }()
			<-cloud.started
			go func() { _, err := uploadForDebug(context.Background(), &joiner); done <- err }()
			eventually(t, "both callers to wait", func() bool { return registry.waitingCallers() == 2 })
			close(cloud.gate)
			for range 2 {
				if err := <-done; err == nil || !strings.Contains(err.Error(), tc.err.Error()) {
					t.Fatalf("caller = %v", err)
				}
			}
			if cloud.count() != tc.uploads {
				t.Fatalf("uploads = %v, want %d", cloud.uploads, tc.uploads)
			}
		})
	}
}

// deadlineRecorder records an answer and its connection's write deadline.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (r *deadlineRecorder) SetWriteDeadline(at time.Time) error {
	r.deadline = at
	return nil
}

// A replay whose app is still being uploaded answers in time and says so;
// the next one finds the app there and has its full time from then on.
func TestReplayAppUploadHasItsOwnTime(t *testing.T) {
	useDeviceAppRegistry(t)
	cloud := newGatedDeviceCloud()
	useFakeDeviceCloud(t, cloud)
	wait := deviceAppRequestWait
	t.Cleanup(func() { deviceAppRequestWait = wait })
	server, _ := baselineTestServer(t)
	script := deviceAppScript("replayed", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	server.runner.StoreScript(script)
	// A session id that is taken ends the replay before it opens a device.
	const taken = replayHandlerTestSessionID
	_, release, _, err := server.reserveReplaySessionIDContext(context.Background(), taken, storage.DefaultProjectID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	replay := func() *deadlineRecorder {
		response := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		server.handleReplayRequestContext(context.Background(), response, script.ID, script, ReplayScriptRequest{ReplaySessionID: taken})
		return response
	}
	deviceAppRequestWait = 50 * time.Millisecond
	if got := replay(); got.Code != http.StatusServiceUnavailable || got.Header().Get("Retry-After") == "" || !strings.Contains(got.Body.String(), "still being uploaded") {
		t.Fatalf("while uploading = %d %s", got.Code, got.Body)
	}
	deviceAppRequestWait = wait
	var opened time.Time
	timer := time.AfterFunc(400*time.Millisecond, func() { opened = time.Now(); close(cloud.gate) })
	defer timer.Stop()
	got := replay()
	if got.Code != http.StatusConflict {
		t.Fatalf("after the upload = %d %s", got.Code, got.Body)
	}
	if got.deadline.Before(opened.Add(classicReplayRequestTimeout)) || cloud.count() != 1 {
		t.Fatalf("write deadline = %s, upload ended %s, uploads = %v", got.deadline, opened, cloud.uploads)
	}
}

// A refused upload shows its reason to the person who replays, and says by
// its code whether the cloud or the script has to change.
func TestReplayShowsWhyItsAppWasRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*testing.T, *dsl.Script)
		cloud  error
		code   int
		text   string
	}{
		"refused by the cloud": {nil, errors.New("the app is not signed"), http.StatusBadGateway, "the app is not signed"},
		"a changed file":       {nil, deviceprovider.AppFileError("the stored app file is not the one the script names"), http.StatusUnprocessableEntity, "not the one the script names"},
		"a missing file": {func(t *testing.T, script *dsl.Script) {
			if err := os.Remove(strings.TrimPrefix(script.Config.Appium.App.File.StorageRef, "file://")); err != nil {
				t.Fatal(err)
			}
		}, nil, http.StatusUnprocessableEntity, "select the file again"},
		"another cloud's hub": {func(_ *testing.T, script *dsl.Script) {
			script.Config.Appium.ServerURL = "https://lab:lab-key@hub.example.test/wd/hub"
		}, nil, http.StatusUnprocessableEntity, "upload the app shop.apk"},
	} {
		t.Run(name, func(t *testing.T) {
			useDeviceAppRegistry(t)
			if tc.cloud != nil {
				useFakeDeviceCloud(t, &fakeDeviceCloud{err: tc.cloud})
			}
			script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
			if tc.change != nil {
				tc.change(t, script)
			}
			response := httptest.NewRecorder()
			_, err := deviceAppForRequest(context.Background(), response, script, nil)
			if err == nil {
				t.Fatal("the app was uploaded")
			}
			writeDeviceAppUploadError(response, err)
			if response.Code != tc.code || !strings.Contains(response.Body.String(), tc.text) || strings.Contains(response.Body.String(), "lab-key") {
				t.Fatalf("answer = %d %s", response.Code, response.Body)
			}
		})
	}
}

// An upload for an editor calibration leaves the controller's calibration
// slots free.
func TestCalibrationAppUploadTakesNoSlot(t *testing.T) {
	registry, _ := useDeviceAppRegistry(t)
	cloud := newGatedDeviceCloud()
	useFakeDeviceCloud(t, cloud)
	wait := deviceAppRequestWait
	t.Cleanup(func() { deviceAppRequestWait = wait })
	server, _ := baselineTestServer(t)
	stored := server.runner.StoreScript(deviceAppScript("calibrated", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")}))
	resp, plan := postGoalCalibration(t, server, stored.ID, `{"group":"calibrated","peak_tps":5,"dry_run":true}`)
	if resp.Code != http.StatusOK || plan.DeferredReason != "" {
		t.Fatalf("plan = %d %s", resp.Code, resp.Body)
	}
	deviceAppRequestWait = time.Second
	probe := fmt.Sprintf(`{"group":"calibrated","peak_tps":5,"expected_content_revision":%q,"expected_target_hosts":["hub-cloud.browserstack.com"]}`, plan.ContentRevision)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { resp, _ := postGoalCalibration(t, server, stored.ID, probe); done <- resp }()
	eventually(t, "the probe to wait for its app", func() bool { return registry.waitingCallers() == 1 })
	if taken := len(goalCalibrationAuthoringSlots); taken != 0 {
		t.Fatalf("slots taken by an upload = %d", taken)
	}
	if got := <-done; got.Code != http.StatusServiceUnavailable || got.Header().Get("Retry-After") == "" || !strings.Contains(got.Body.String(), "still being uploaded") {
		t.Fatalf("probe = %d %s", got.Code, got.Body)
	}
	close(cloud.gate)
}

// A debug session says that it uploads and is not idle while it does.
func TestDebugSessionShowsItsAppUpload(t *testing.T) {
	useDeviceAppRegistry(t)
	cloud := newGatedDeviceCloud()
	useFakeDeviceCloud(t, cloud)
	interval := debugUploadActivityInterval
	debugUploadActivityInterval = 5 * time.Millisecond
	t.Cleanup(func() { debugUploadActivityInterval = interval })
	manager := NewScriptDebugManager(nil)
	clock := &fakeRegistryClock{at: time.Now()}
	manager.retention.now = clock.now
	session := &ScriptDebugSession{ID: "app-debug", Status: ScriptDebugRunning}
	manager.sessions[session.ID] = session
	script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	done := make(chan error, 1)
	go func() { _, err := manager.uploadDeviceApp(context.Background(), session, script, nil); done <- err }()
	<-cloud.started
	log := func() (messages []string, active time.Time) {
		session.mu.Lock()
		defer session.mu.Unlock()
		for _, entry := range session.Logs {
			messages = append(messages, entry.Message)
		}
		return messages, session.lastActivityAt
	}
	if messages, _ := log(); len(messages) != 1 || messages[0] != "Uploading the app shop.apk to browserstack" {
		t.Fatalf("log = %q", messages)
	}
	clock.pass(20 * time.Minute)
	eventually(t, "the session to count as active", func() bool { _, active := log(); return active.Equal(clock.now()) })
	close(cloud.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if messages, _ := log(); len(messages) != 2 || !strings.HasPrefix(messages[1], "The app shop.apk is at browserstack") {
		t.Fatalf("log = %q", messages)
	}
}
