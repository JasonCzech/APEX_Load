package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/storage"
)

const testDeviceAppHub = "https://lab:lab-key@hub-cloud.browserstack.com/wd/hub"

// fakeDeviceCloud takes app uploads in the providers' place.
type fakeDeviceCloud struct {
	mu sync.Mutex
	// uploads lists each upload's provider, account and file digest.
	uploads  []string
	canceled int
	err      error
	// started, when set, hears of each upload; gate holds uploads until it is
	// closed or their context ends.
	started chan struct{}
	gate    chan struct{}
}

func newGatedDeviceCloud() *fakeDeviceCloud {
	return &fakeDeviceCloud{started: make(chan struct{}, 64), gate: make(chan struct{})}
}

// fakeDeviceCloudAccount is the cloud as one provider account sees it.
type fakeDeviceCloudAccount struct {
	*fakeDeviceCloud
	name string
}

func (f fakeDeviceCloudAccount) UploadApp(ctx context.Context, file deviceprovider.AppFile) (string, error) {
	f.mu.Lock()
	f.uploads = append(f.uploads, f.name+" "+file.SHA256[:8])
	n := len(f.uploads)
	f.mu.Unlock()
	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			f.mu.Lock()
			f.canceled++
			f.mu.Unlock()
			return "", ctx.Err()
		}
	}
	if f.err != nil {
		return "", f.err
	}
	source, err := file.Open()
	if err != nil {
		return "", err
	}
	defer source.Close()
	if _, err := io.Copy(io.Discard, source); err != nil {
		return "", err
	}
	return "bs://upload-" + string(rune('0'+n)), nil
}

func (f *fakeDeviceCloud) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.uploads)
}

func useFakeDeviceCloud(t *testing.T, cloud *fakeDeviceCloud) {
	t.Helper()
	bind := bindDeviceAppUploader
	bindDeviceAppUploader = func(name string, request deviceprovider.SessionRequest, _ []string) (deviceprovider.AppUploader, error) {
		server, err := url.Parse(request.ServerURL)
		if err != nil {
			return nil, err
		}
		return fakeDeviceCloudAccount{cloud, name + "/" + server.User.Username()}, nil
	}
	t.Cleanup(func() { bindDeviceAppUploader = bind })
}

// storedTestApp stores an app file as its upload does.
func storedTestApp(t *testing.T, project, content string) dsl.AppiumAppFile {
	t.Helper()
	digest, size, path, err := streamImportArchive(strings.NewReader("PK\x03\x04"+content), t.TempDir(), project, "device-app", "app", fileasset.MaxAppBytes)
	if err != nil {
		t.Fatal(err)
	}
	return dsl.AppiumAppFile{FileName: "shop.apk", StorageRef: "file://" + path, SHA256: digest, SizeBytes: size}
}

func deviceAppScript(id, server string, app dsl.AppiumAppConfig) *dsl.Script {
	return &dsl.Script{ID: id, Name: id, Protocol: "appium", Version: "1.0.0", ProjectID: storage.DefaultProjectID,
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{ServerURL: server, Provider: dsl.AppiumProviderConfig{Name: "browserstack"},
			Capabilities: map[string]any{"platformName": "Android", "appium:deviceName": "Pixel 8"}, App: app}},
		Actions: []dsl.Action{{Name: "Look", Type: "appium_screenshot"}}}
}

// deviceAppRun is a run whose groups open the given scripts, admitted but
// not started.
func deviceAppRun(id string, scripts ...*dsl.Script) *ManagedTest {
	test := &ManagedTest{ID: id, Name: id, ProjectID: storage.DefaultProjectID, Status: "PENDING", CreatedAt: time.Now().UTC()}
	for _, script := range scripts {
		test.Groups = append(test.Groups, TestGroup{Name: script.ID, Protocol: "appium", VUsers: 2, ScriptID: script.ID, script: script})
	}
	return test
}

func TestAppUploadedOncePerRun(t *testing.T) {
	cloud := &fakeDeviceCloud{}
	useFakeDeviceCloud(t, cloud)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apps.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runner := NewTestRunner(2, NewHub(), store)
	file := storedTestApp(t, storage.DefaultProjectID, "build 120")
	other := storedTestApp(t, storage.DefaultProjectID, "build 121")
	app := func(f dsl.AppiumAppFile) dsl.AppiumAppConfig {
		return dsl.AppiumAppConfig{File: f, ID: "com.example.shop"}
	}
	// Two devices in one group and a second group of the same file: one upload.
	test := deviceAppRun("run-apps", deviceAppScript("phones", testDeviceAppHub, app(file)), deviceAppScript("tablets", testDeviceAppHub, app(file)))
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	if err := runner.uploadDeviceApps(context.Background(), test); err != nil {
		t.Fatal(err)
	}
	if cloud.count() != 1 {
		t.Fatalf("uploads = %v, want one", cloud.uploads)
	}
	for _, group := range test.Groups {
		if group.DeviceApp == nil || group.DeviceApp.Ref != "bs://upload-1" || group.DeviceApp.SHA256 != file.SHA256 {
			t.Fatalf("group %s = %+v", group.Name, group.DeviceApp)
		}
		shipped := group.shippedScript().Config.Appium.App
		if shipped.Ref != "bs://upload-1" || !shipped.File.IsZero() || shipped.ID != "com.example.shop" {
			t.Fatalf("shipped app = %+v", shipped)
		}
		// What a generator is assigned names the uploaded build, not the file.
		assigned, _, _, err := generatorrpc.PrepareDistributedScript(group.shippedScript())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(assigned), "bs://upload-1") || strings.Contains(string(assigned), "storage_ref") {
			t.Fatalf("assigned script = %s", assigned)
		}
		if group.script.Config.Appium.App.File != file || group.script.Config.Appium.App.Ref != "" {
			t.Fatalf("the group's own script changed: %+v", group.script.Config.Appium.App)
		}
	}
	// A later start of the run, here or on another controller that reads the
	// saved row, keeps the reference.
	row, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored := managedTestFromRecord(row)
	for i := range restored.Groups {
		restored.Groups[i].script = test.Groups[i].script
	}
	for _, again := range []*ManagedTest{test, restored} {
		if err := runner.uploadDeviceApps(context.Background(), again); err != nil {
			t.Fatal(err)
		}
	}
	if cloud.count() != 1 {
		t.Fatalf("a run uploaded its app again: %v", cloud.uploads)
	}
	// Another file, and the same file in another account, are uploads of their own.
	mixed := deviceAppRun("run-mixed", deviceAppScript("a", testDeviceAppHub, app(file)), deviceAppScript("b", testDeviceAppHub, app(other)),
		deviceAppScript("c", strings.Replace(testDeviceAppHub, "lab:lab-key", "qa:qa-key", 1), app(file)), deviceAppScript("d", testDeviceAppHub, dsl.AppiumAppConfig{Ref: "bs://named", Version: "4.2.0"}))
	if err := runner.uploadDeviceApps(context.Background(), mixed); err != nil {
		t.Fatal(err)
	}
	if cloud.count() != 4 || mixed.Groups[3].DeviceApp != nil {
		t.Fatalf("uploads = %v, group d = %+v", cloud.uploads, mixed.Groups[3].DeviceApp)
	}
	// A kept reference serves only the account and provider that hold it.
	for _, change := range []func(*dsl.Script){
		func(s *dsl.Script) {
			s.Config.Appium.ServerURL = strings.Replace(testDeviceAppHub, "lab:lab-key", "qa:qa-key", 1)
		},
		func(s *dsl.Script) { s.Config.Appium.Provider.Name = "kobiton" },
	} {
		before := cloud.count()
		moved := deviceAppRun("run-moved", deviceAppScript("phones", testDeviceAppHub, app(file)))
		moved.Groups[0].DeviceApp = test.Groups[0].DeviceApp
		change(moved.Groups[0].script)
		if err := runner.uploadDeviceApps(context.Background(), moved); err != nil {
			t.Fatal(err)
		}
		if cloud.count() != before+1 || moved.Groups[0].DeviceApp.Ref == "bs://upload-1" {
			t.Fatalf("uploads = %v, app = %+v", cloud.uploads, moved.Groups[0].DeviceApp)
		}
	}
	// The account is kept as a digest and shown to no one.
	if account := test.Groups[0].DeviceApp.Account; len(account) != 64 || strings.Contains(account, "lab") {
		t.Fatalf("account = %q", account)
	}
	if shown := maskManagedTest(test).Groups[0].DeviceApp; shown == nil || shown.Account != "" || shown.Ref != "bs://upload-1" || test.Groups[0].DeviceApp.Account == "" {
		t.Fatalf("shown app = %+v", shown)
	}
}

// The real binding: the file is checked before the provider hears of it, and
// a provider or server that cannot take it is named.
func TestDeviceAppUploadRefusals(t *testing.T) {
	file := storedTestApp(t, storage.DefaultProjectID, "build 120")
	changed := file
	changed.SHA256 = strings.Repeat("0", 64)
	missing := storedTestApp(t, storage.DefaultProjectID, "gone")
	if err := os.Remove(strings.TrimPrefix(missing.StorageRef, "file://")); err != nil {
		t.Fatal(err)
	}
	foreign := storedTestApp(t, "another-project", "theirs")
	large := file
	large.SizeBytes = fileasset.MaxAppBytes + 1
	for name, tc := range map[string]struct {
		file             dsl.AppiumAppFile
		provider, server string
		want             string
	}{
		"missing from storage": {file: missing, want: "could not be opened"},
		"another project's":    {file: foreign, want: "could not be opened"},
		"oversized":            {file: large, want: "shop.apk"},
		"no upload support":    {file: file, provider: "local", server: "http://127.0.0.1:4723", want: "takes no app uploads"},
		"another host":         {file: file, server: "https://lab:lab-key@hub.example.test/wd/hub", want: "shop.apk"},
	} {
		t.Run(name, func(t *testing.T) {
			script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: tc.file})
			if tc.provider != "" {
				script.Config.Appium.Provider.Name = tc.provider
			}
			if tc.server != "" {
				script.Config.Appium.ServerURL = tc.server
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := deviceAppScriptForDebug(ctx, script, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "lab-key") || strings.Contains(err.Error(), tc.file.StorageRef) {
				t.Fatalf("err = %v, want %q and no credential or path", err, tc.want)
			}
		})
	}
	// Changed bytes are caught while streaming (pkg/deviceprovider tests the
	// mismatch itself); the digest is part of what the run asks for.
	if upload := withUploadedDeviceApp(deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{File: changed}), &DeviceAppUpload{Ref: "bs://1", SHA256: file.SHA256}); upload.Config.Appium.App.Ref != "" {
		t.Fatal("a reference to another file was used")
	}
}

func startDeviceAppRun(t *testing.T, cloud *fakeDeviceCloud, shakeout bool) (*TestRunner, *ManagedTest) {
	t.Helper()
	useFakeDeviceCloud(t, cloud)
	runner := NewTestRunner(2, NewHub(), nil)
	script := deviceAppScript("upload-run", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	runner.StoreScript(script)
	test, err := runner.CreateTest(CreateTestRequest{Name: "Upload", ProjectID: storage.DefaultProjectID, Duration: "30s", ScriptID: script.ID, VUsers: 1, ScriptShakeout: shakeout})
	if err != nil {
		t.Fatal(err)
	}
	return runner, test
}

func TestDeviceAppUploadFailureFailsRunPreparation(t *testing.T) {
	cloud := &fakeDeviceCloud{err: errors.New("api-cloud.browserstack.com answered HTTP 422: the app is not signed")}
	runner, test := startDeviceAppRun(t, cloud, false)
	if err := runner.StartTest(test.ID); err != nil {
		t.Fatal(err)
	}
	failed := waitForStatusAny(t, runner, test.ID, 10*time.Second, "FAILED", "COMPLETE", "STOPPED")
	if failed.Status != "FAILED" || !strings.Contains(failed.Error, "the app is not signed") || !strings.Contains(failed.Error, "upload the app shop.apk to browserstack") {
		t.Fatalf("status = %s, error = %q", failed.Status, failed.Error)
	}
	if strings.Contains(failed.Error, "lab-key") {
		t.Fatalf("the failure shows the credential: %q", failed.Error)
	}
}

func TestStoppingARunCancelsItsAppUpload(t *testing.T) {
	cloud := newGatedDeviceCloud()
	runner, test := startDeviceAppRun(t, cloud, false)
	if err := runner.StartTest(test.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cloud.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the upload never started")
	}
	if err := runner.StopTest(test.ID); err != nil {
		t.Fatal(err)
	}
	stopped := waitForStatusAny(t, runner, test.ID, 10*time.Second, "FAILED", "COMPLETE", "STOPPED", "ABORTED")
	if stopped.Status == "COMPLETE" || stopped.Groups[0].DeviceApp != nil {
		t.Fatalf("status = %s, app = %+v", stopped.Status, stopped.Groups[0].DeviceApp)
	}
}

func TestDeviceAppUploadEndpoint(t *testing.T) {
	server, _ := baselineTestServer(t)
	server.importAssetDir = t.TempDir()
	post := func(name, content string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte(content))
		form.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scripts/import/device-app/device-app/upload?project_id="+storage.DefaultProjectID, &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp
	}
	content := "PK\x03\x04 an app"
	resp := post("Shop 4.2.apk", content)
	if resp.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", resp.Code, resp.Body)
	}
	var upload javaClasspathAssetUploadResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &upload); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	if upload.SHA256 != hex.EncodeToString(sum[:]) || upload.SizeBytes != int64(len(content)) || deviceprovider.AppFileExtension(upload.FileName) != ".apk" {
		t.Fatalf("upload = %+v", upload)
	}
	stored, err := fileasset.OpenProjectStorageRefLimited(upload.StorageRef, storage.DefaultProjectID, fileasset.MaxAppBytes)
	if err != nil {
		t.Fatal(err)
	}
	stored.Close()
	if other, err := fileasset.OpenProjectStorageRefLimited(upload.StorageRef, "another-project", fileasset.MaxAppBytes); err == nil {
		other.Close()
		t.Fatal("another project opened the app")
	}
	for name, tc := range map[string]struct {
		file, content, want string
	}{
		"wrong extension": {"shop.zip", content, ".apk or an iOS .ipa"},
		"not an archive":  {"shop.ipa", "plain text", "not a valid app archive"},
		"empty":           {"shop.apk", "", "empty"},
	} {
		if resp := post(tc.file, tc.content); resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", name, resp.Code, resp.Body)
		}
	}
	if _, _, _, err := streamImportArchive(strings.NewReader(content), t.TempDir(), "p", "i", "app", 8); !errors.Is(err, errClasspathUploadTooLarge) {
		t.Errorf("oversized app: %v", err)
	}
}

// An override that names another app replaces the script's, whichever way
// either one names it.
func TestDeviceAppOverrideReplacesTheScriptsApp(t *testing.T) {
	file := dsl.AppiumAppFile{FileName: "shop.apk", StorageRef: "file:///assets/shop.apk", SHA256: strings.Repeat("a", 64), SizeBytes: 9}
	written := dsl.AppiumAppConfig{File: file, ID: "com.example.shop", Version: "4.1.0", Build: "112"}
	override := func(app dsl.AppiumAppConfig, fields ...string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{App: app}, OverrideFields: fields}
	}
	caps := func(capabilities map[string]any) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{Capabilities: capabilities}, OverrideFields: []string{"appium.capabilities"}}
	}
	otherVersion := caps(map[string]any{"appium:app": "bs://cap"})
	otherVersion.Appium.App.Version = "4.4"
	otherVersion.OverrideFields = append(otherVersion.OverrideFields, "appium.app.version")
	unversioned := dsl.AppiumAppConfig{File: file, ID: "com.example.shop"}
	ciBuild := override(dsl.AppiumAppConfig{Ref: "bs://new", Version: "4.2.0", Build: "120"}, "appium.app.ref", "appium.app.version", "appium.app.build")
	for name, tc := range map[string]struct {
		layers []*RuntimeSettingsOverride
		want   dsl.AppiumAppConfig
	}{
		"a reference with its version": {[]*RuntimeSettingsOverride{ciBuild}, dsl.AppiumAppConfig{Ref: "bs://new", ID: "com.example.shop", Version: "4.2.0", Build: "120"}},
		"a reference alone":            {[]*RuntimeSettingsOverride{override(dsl.AppiumAppConfig{Ref: "bs://new"}, "appium.app.ref")}, dsl.AppiumAppConfig{Ref: "bs://new", ID: "com.example.shop"}},
		"another app id":               {[]*RuntimeSettingsOverride{override(dsl.AppiumAppConfig{ID: "com.example.till"}, "appium.app.id")}, dsl.AppiumAppConfig{File: file, ID: "com.example.till"}},
		"the same app id":              {[]*RuntimeSettingsOverride{override(dsl.AppiumAppConfig{ID: "com.example.shop"}, "appium.app.id")}, written},
		"another app id with its version": {[]*RuntimeSettingsOverride{override(dsl.AppiumAppConfig{ID: "com.example.till", Version: "2.0"}, "appium.app.id", "appium.app.version")},
			dsl.AppiumAppConfig{File: file, ID: "com.example.till", Version: "2.0"}},
		"a version alone": {[]*RuntimeSettingsOverride{override(dsl.AppiumAppConfig{Version: "4.1.1"}, "appium.app.version")}, dsl.AppiumAppConfig{File: file, ID: "com.example.shop", Version: "4.1.1", Build: "112"}},
		"the last layer's reference": {[]*RuntimeSettingsOverride{ciBuild, override(dsl.AppiumAppConfig{Ref: "bs://newer"}, "appium.app.ref")},
			dsl.AppiumAppConfig{Ref: "bs://newer", ID: "com.example.shop"}},
		"another app in the capabilities":              {[]*RuntimeSettingsOverride{caps(map[string]any{"appium:app": "bs://cap"})}, unversioned},
		"another id in the capabilities":               {[]*RuntimeSettingsOverride{caps(map[string]any{"appium:appPackage": "com.example.till"})}, unversioned},
		"the same id in the capabilities":              {[]*RuntimeSettingsOverride{caps(map[string]any{"appium:appPackage": "com.example.shop"})}, written},
		"another capability":                           {[]*RuntimeSettingsOverride{caps(map[string]any{"appium:noReset": true})}, written},
		"another app in the capabilities, its version": {[]*RuntimeSettingsOverride{otherVersion}, dsl.AppiumAppConfig{File: file, ID: "com.example.shop", Version: "4.4"}},
		"the last layer's capabilities": {[]*RuntimeSettingsOverride{ciBuild, caps(map[string]any{"appium:app": "bs://cap"})},
			dsl.AppiumAppConfig{Ref: "bs://new", ID: "com.example.shop"}},
	} {
		t.Run(name, func(t *testing.T) {
			script := deviceAppScript("s", testDeviceAppHub, written)
			merged := tc.layers[0]
			for _, layer := range tc.layers[1:] {
				merged = mergeRuntimeSettings(merged, layer)
			}
			if err := applyRuntimeOverridesLayer(script, merged); err != nil {
				t.Fatal(err)
			}
			if got := script.Config.Appium.App; got != tc.want {
				t.Fatalf("app = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A masked override shows neither the user info nor the signature of an app's
// download link.
func TestDeviceAppReferenceIsMasked(t *testing.T) {
	script := deviceAppScript("s", testDeviceAppHub, dsl.AppiumAppConfig{Ref: "https://user:pw@builds.example.test/shop.apk?sig=abcdEFGH1234", Version: "4.2.0"})
	masked := maskRuntimeSettings(&RuntimeSettingsOverride{Appium: &script.Config.Appium, OverrideFields: []string{"appium.app.ref"}})
	raw, err := json.Marshal(masked)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(raw); strings.Contains(text, "abcdEFGH1234") || strings.Contains(text, "user:pw") {
		t.Fatalf("masked override shows the credential: %s", text)
	}
}
