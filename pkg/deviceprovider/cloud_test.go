package deviceprovider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	browserStackHub = "https://acct:hub-key@hub-cloud.browserstack.com/wd/hub"
	kobitonHub      = "https://acct:hub-key@api.kobiton.com/wd/hub"
)

func plan(t *testing.T, name string, request SessionRequest) map[string]any {
	t.Helper()
	provider, err := Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := provider.Plan(request)
	if err != nil {
		t.Fatal(err)
	}
	if planned.ServerURL != request.ServerURL {
		t.Fatalf("server URL %q", planned.ServerURL)
	}
	return planned.Capabilities
}

func TestBrowserStackPlanBuildsOptions(t *testing.T) {
	script := map[string]any{"platformName": "Android", "appium:app": "bs://app", "bstack:options": map[string]any{"sessionName": "script's own", "debug": "true"}}
	got := plan(t, BrowserStack, SessionRequest{ServerURL: browserStackHub, Capabilities: script, Video: true, Options: map[string]any{
		"device": "Samsung Galaxy S24", "os_version": "14.0", "project": "Shop", "build": "412", "name": "Checkout",
		"device_logs": true, "network_logs": false, "idle_timeout_seconds": 300.0,
	}})
	want := map[string]any{"platformName": "Android", "appium:app": "bs://app", "bstack:options": map[string]any{
		"deviceName": "Samsung Galaxy S24", "osVersion": "14.0", "projectName": "Shop", "buildName": "412",
		"sessionName": "script's own", "debug": "true", "video": "true", "deviceLogs": "true", "networkLogs": false, "idleTimeout": 300,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("capabilities %v", got)
	}
	if own := script["bstack:options"].(map[string]any); len(own) != 2 {
		t.Fatalf("the plan wrote into the script's own options: %v", own)
	}
	// Nothing asked for, nothing sent.
	if bare := plan(t, BrowserStack, SessionRequest{ServerURL: browserStackHub, Capabilities: map[string]any{"platformName": "iOS"}}); len(bare) != 1 {
		t.Fatalf("capabilities %v", bare)
	}
}

func TestKobitonPlanBuildsOptions(t *testing.T) {
	got := plan(t, Kobiton, SessionRequest{ServerURL: kobitonHub,
		Capabilities: map[string]any{"platformName": "Android", "appium:deviceName": "Pixel 8"},
		Options:      map[string]any{"device": "Galaxy*", "os_version": "15", "device_group": "organization", "runtime": "XIUM", "name": "Checkout", "description": "nightly"},
	})
	want := map[string]any{"platformName": "Android", "appium:deviceName": "Pixel 8", "appium:platformVersion": "15",
		"kobiton:deviceGroup": "ORGANIZATION", "kobiton:runtime": "xium", "kobiton:sessionName": "Checkout", "kobiton:sessionDescription": "nightly"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("capabilities %v", got)
	}
	provider, _ := Lookup(Kobiton)
	basic := SessionRequest{ServerURL: kobitonHub, Options: map[string]any{"runtime": "appium3"}, Capabilities: map[string]any{"platformName": "Android"}}
	if _, err := provider.Plan(basic); err == nil || !strings.Contains(err.Error(), "appium:automationName") {
		t.Fatalf("a basic runtime without automationName: %v", err)
	}
	basic.Capabilities["appium:automationName"] = "UIAutomator2"
	if _, err := provider.Plan(basic); err != nil {
		t.Fatal(err)
	}
}

// However the script spelled a capability, the option for it stays out.
func TestCloudOptionsYieldToAnySpelling(t *testing.T) {
	options := map[string]any{"device": "Option phone", "os_version": "14"}
	for _, script := range []map[string]any{
		{"deviceName": "Script phone", "platformVersion": "15"},
		{"appium:deviceName": "Script phone", "appium:platformVersion": "15"},
		{"appium:options": map[string]any{"deviceName": "Script phone", "platformVersion": "15"}},
	} {
		for provider, hub := range map[string]string{BrowserStack: browserStackHub, Kobiton: kobitonHub} {
			got := plan(t, provider, SessionRequest{ServerURL: hub, Capabilities: script, Options: options})
			if !reflect.DeepEqual(got, script) {
				t.Errorf("%s with %v: %v", provider, script, got)
			}
		}
	}
	own := map[string]any{"bstack:options": map[string]any{"project": "Mine", "os_version": "15"}}
	got := plan(t, BrowserStack, SessionRequest{ServerURL: browserStackHub, Capabilities: own, Options: map[string]any{"project": "Option", "os_version": "14"}})
	if !reflect.DeepEqual(got, own) {
		t.Errorf("capabilities %v", got)
	}
	blank := plan(t, BrowserStack, SessionRequest{ServerURL: browserStackHub, Capabilities: map[string]any{"bstack:options": map[string]any{"deviceName": " "}}, Options: map[string]any{"device": "Option phone"}})
	if device := blank["bstack:options"].(map[string]any)["deviceName"]; device != "Option phone" {
		t.Errorf("a blank capability hid the option: %v", device)
	}
	if device := plan(t, Kobiton, SessionRequest{ServerURL: kobitonHub, Capabilities: map[string]any{"appium:deviceName": ""}, Options: map[string]any{"device": "Option phone"}})["appium:deviceName"]; device != "Option phone" {
		t.Errorf("a blank capability hid the option: %v", device)
	}
	nested := map[string]any{"appium:options": map[string]any{"automationName": "UIAutomator2"}}
	plan(t, Kobiton, SessionRequest{ServerURL: kobitonHub, Capabilities: nested, Options: map[string]any{"runtime": "appium3"}})
	if UnresolvedOption(map[string]any{"device": "{{secret.GONE}}"}) != "device" || UnresolvedOption(map[string]any{"device": "Pixel", "video": true}) != "" {
		t.Error("an unresolved option was not found")
	}
}

func TestCloudPlanRefusals(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider string
		request  SessionRequest
		want     string
	}{
		{"unknown option", BrowserStack, SessionRequest{ServerURL: browserStackHub, Options: map[string]any{"devices": "x"}}, `no option "devices"`},
		{"wrong type", BrowserStack, SessionRequest{ServerURL: browserStackHub, Options: map[string]any{"device": 24.0}}, "device must be text"},
		{"control character", BrowserStack, SessionRequest{ServerURL: browserStackHub, Options: map[string]any{"build": "a\nb"}}, "one line"},
		{"switch", BrowserStack, SessionRequest{ServerURL: browserStackHub, Options: map[string]any{"video": "yes"}}, "true or false"},
		{"idle too long", BrowserStack, SessionRequest{ServerURL: browserStackHub, Options: map[string]any{"idle_timeout_seconds": 301.0}}, "from 1 to 300"},
		{"idle fraction", BrowserStack, SessionRequest{ServerURL: browserStackHub, Options: map[string]any{"idle_timeout_seconds": 1.5}}, "from 1 to 300"},
		{"video off but kept", BrowserStack, SessionRequest{ServerURL: browserStackHub, Video: true, Options: map[string]any{"video": false}}, "evidence.video"},
		{"video off in the script but kept", BrowserStack, SessionRequest{ServerURL: browserStackHub, Video: true, Capabilities: map[string]any{"bstack:options": map[string]any{"video": "false"}}}, "evidence.video"},
		{"private mode but video kept", Kobiton, SessionRequest{ServerURL: kobitonHub, Video: true, Capabilities: map[string]any{"kobiton:privateMode": true}}, "evidence.video"},
		{"env reference", BrowserStack, SessionRequest{ServerURL: browserStackHub, Options: map[string]any{"idle_timeout_seconds": "{{env.IDLE}}"}}, "only {{secret.NAME}} is"},
		{"data reference beside a secret", Kobiton, SessionRequest{ServerURL: kobitonHub, Options: map[string]any{"device": "{{secret.A}} {{data.device}}"}}, "only {{secret.NAME}} is"},
		{"legacy capability", BrowserStack, SessionRequest{ServerURL: browserStackHub, Capabilities: map[string]any{"browserstack.debug": true}}, "legacy form"},
		{"options not an object", BrowserStack, SessionRequest{ServerURL: browserStackHub, Capabilities: map[string]any{"bstack:options": "x"}}, "must be an object"},
		{"runtime", Kobiton, SessionRequest{ServerURL: kobitonHub, Options: map[string]any{"runtime": "kobiton"}}, "runtime must be one of xium"},
		{"another host", BrowserStack, SessionRequest{ServerURL: "https://a:b@hub-cloud.browserstack.com.evil.example/wd/hub"}, "must be on hub-cloud.browserstack.com"},
		{"host in user info", BrowserStack, SessionRequest{ServerURL: "https://hub-cloud.browserstack.com:x@evil.example/wd/hub"}, "must be on hub-cloud.browserstack.com"},
		{"host with a template in user info", Kobiton, SessionRequest{ServerURL: "https://{{secret.U}}:{{secret.K}}@evil.example/wd/hub"}, "must be on api.kobiton.com"},
		{"another port", Kobiton, SessionRequest{ServerURL: "https://a:b@api.kobiton.com:8443/wd/hub"}, "must be on api.kobiton.com"},
		{"plain http", Kobiton, SessionRequest{ServerURL: "http://a:b@api.kobiton.com/wd/hub"}, "must use https"},
		{"no scheme", Kobiton, SessionRequest{ServerURL: "api.kobiton.com/wd/hub"}, "must be an https URL"},
		{"no credentials", Kobiton, SessionRequest{ServerURL: "https://api.kobiton.com/wd/hub"}, "user name and access key"},
		{"no key", Kobiton, SessionRequest{ServerURL: "https://acct@api.kobiton.com/wd/hub"}, "user name and access key"},
	} {
		provider, _ := Lookup(tc.provider)
		_, err := provider.Plan(tc.request)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "hub-key") {
			t.Errorf("%s: the error holds the access key", tc.name)
		}
	}
	// References are the run's to resolve.
	for provider, server := range map[string]string{BrowserStack: "https://{{secret.U}}:{{secret.K}}@hub.browserstack.com/wd/hub", Kobiton: "{{secret.KOBITON_HUB}}"} {
		plan(t, provider, SessionRequest{ServerURL: server, Options: map[string]any{"name": "{{secret.RELEASE}} nightly", "device": "{{ secret.DEVICE }}"}})
	}
}

func TestCloudDescribeNamesDeviceAndSession(t *testing.T) {
	returned := map[string]any{"platformName": "Android", "platformVersion": "15", "deviceModel": "SM-S928B", "appium:deviceName": "Pat's phone", "udid": "R5CX123", "kobitonSessionId": 7654321.0}
	for name, ref := range map[string]string{BrowserStack: "44abfb18c0", Kobiton: "7654321"} {
		provider, _ := Lookup(name)
		record := provider.Describe("44abfb18c0", returned)
		if record.Provider != name || record.ProviderRef != ref || !strings.HasPrefix(record.DeviceLabel, "SM-S928B · Android 15 · ") {
			t.Fatalf("%s record %+v", name, record)
		}
		if encoded, _ := json.Marshal(record); strings.Contains(string(encoded), "Pat") || strings.Contains(string(encoded), "R5CX123") {
			t.Fatalf("the record names the device: %s", encoded)
		}
		// The record comes back from the run's evidence.
		if again, ok := RecordFromEvidence(record.Evidence()); !ok || !again.Equal(record) {
			t.Fatalf("%s record read back as %+v", name, again)
		}
	}
	for _, id := range []any{"../../plan", "a b", "", strings.Repeat("a", 65), 1.5, nil, true} {
		if got := sessionID(id); got != "" {
			t.Errorf("session id %v kept as %q", id, got)
		}
	}
}

// fakeCloud is a device cloud's API and file host.
type fakeCloud struct {
	api, files *httptest.Server
	// session answers the session details call; file the download.
	session func(w http.ResponseWriter, files string)
	file    http.HandlerFunc
	calls   []string
}

func startFakeCloud(t *testing.T) *fakeCloud {
	t.Helper()
	fake := &fakeCloud{}
	fake.files = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the credentials went to the file host")
		}
		fake.file(w, r)
	}))
	fake.api = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.calls = append(fake.calls, r.Method+" "+r.URL.Path)
		if user, key, _ := r.BasicAuth(); user != "acct" || key != "hub-key" {
			t.Errorf("API credentials %q %q", user, key)
		}
		fake.session(w, fake.files.URL)
	}))
	t.Cleanup(fake.files.Close)
	t.Cleanup(fake.api.Close)
	return fake
}

// client is the adapter's client with the API host swapped for the fake
// and loopback allowed.
func (f *fakeCloud) client(t *testing.T, hub, base string, policyHosts []string) *evidenceClient {
	t.Helper()
	client, err := newEvidenceClient(f.api.URL+base, hub, policyHosts)
	if err != nil {
		t.Fatal(err)
	}
	transport := client.http.Transport.(*publicTransport)
	transport.allow = func(addr netip.Addr) bool { return addr.IsLoopback() }
	transport.proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	transport.direct.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // the fake's own certificate
	return client
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCloudSessionVideoAndRecord(t *testing.T) {
	video := bytes.Repeat([]byte("frame"), 1000)
	for _, tc := range []struct {
		name, hub, base, answered, running, dashboard string
		path                                          string
		bind                                          func(*evidenceClient) Provider
	}{
		{BrowserStack, browserStackHub, "", "browserstack/session.json", "browserstack/session_running.json",
			"https://app-automate.browserstack.com/builds/b1/sessions/44abfb18", "GET /app-automate/sessions/44abfb18.json",
			func(c *evidenceClient) Provider { return browserStackSessions{client: c} }},
		{Kobiton, kobitonHub, "/v1", "kobiton/session.json", "kobiton/session_running.json", "", "GET /v1/sessions/44abfb18",
			func(c *evidenceClient) Provider { return kobitonSessions{client: c} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := startFakeCloud(t)
			answer := fixture(t, tc.answered)
			fake.session = func(w http.ResponseWriter, files string) {
				_, _ = io.WriteString(w, strings.ReplaceAll(answer, "https://files.example", files))
			}
			fake.file = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("token") != "signed" {
					t.Error("the link's query was lost")
				}
				w.Header().Set("Content-Type", "video/mp4")
				_, _ = w.Write(video)
			}
			provider := tc.bind(fake.client(t, tc.hub, tc.base, nil))
			record := SessionRecord{Provider: tc.name, ProviderRef: "44abfb18", Platform: "Android"}
			completed, err := provider.(RecordCompleter).CompleteRecord(context.Background(), record)
			if err != nil || completed.Model != "Galaxy S24" || completed.PlatformVersion != "14.0" || completed.DashboardURL != tc.dashboard || completed.DeviceLabel != "Galaxy S24 · Android 14.0" {
				t.Fatalf("record %+v, %v", completed, err)
			}
			if tc.name == BrowserStack && (completed.AppVersion != "4.1.2" || completed.AppSource != AppSourceProvider) || tc.name == Kobiton && completed.AppSource != "" {
				t.Fatalf("app %q from %q", completed.AppVersion, completed.AppSource)
			}
			if encoded := fmt.Sprintf("%+v", completed); strings.Contains(encoded, "token") || strings.Contains(encoded, "Pat") {
				t.Fatalf("the record holds a token or a device name: %s", encoded)
			}
			source := provider.(ArtifactSource)
			var got bytes.Buffer
			if n, err := source.SessionVideo(context.Background(), completed, &got, int64(len(video))); err != nil || n != int64(len(video)) || !bytes.Equal(got.Bytes(), video) {
				t.Fatalf("video: %d bytes, %v", n, err)
			}
			if fake.calls[0] != tc.path {
				t.Fatalf("API calls %v", fake.calls)
			}
			if _, err := source.SessionVideo(context.Background(), completed, io.Discard, int64(len(video))-1); !errors.Is(err, ErrArtifactTooLarge) {
				t.Fatalf("over the limit: %v", err)
			}
			if _, err := source.SessionVideo(context.Background(), SessionRecord{}, io.Discard, 1); err == nil || errors.Is(err, ErrArtifactNotReady) {
				t.Fatalf("a session without an id: %v", err)
			}
			answer = fixture(t, tc.running)
			if _, err := source.SessionVideo(context.Background(), completed, io.Discard, 1<<20); !errors.Is(err, ErrArtifactNotReady) {
				t.Fatalf("a running session: %v", err)
			}
		})
	}
}

func TestEvidenceClientNotReadyAndRefusals(t *testing.T) {
	fake := startFakeCloud(t)
	client := fake.client(t, browserStackHub, "", nil)
	var out map[string]any
	for status, notReady := range map[int]bool{404: true, 429: true, 503: true, 401: false, 403: false} {
		fake.session = func(w http.ResponseWriter, _ string) { w.WriteHeader(status) }
		if err := client.getJSON(context.Background(), "/x", &out); err == nil || errors.Is(err, ErrArtifactNotReady) != notReady {
			t.Errorf("API %d: %v", status, err)
		}
	}
	fake.session = func(w http.ResponseWriter, _ string) { _, _ = io.WriteString(w, "<html>") }
	if err := client.getJSON(context.Background(), "/x", &out); err == nil || errors.Is(err, ErrArtifactNotReady) {
		t.Errorf("not JSON: %v", err)
	}
	link := fake.files.URL + "/v.mp4?token=signed"
	for status, notReady := range map[int]bool{403: true, 404: true, 500: true, 400: false} {
		fake.file = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
		if _, err := client.download(context.Background(), link, io.Discard, 10); err == nil || errors.Is(err, ErrArtifactNotReady) != notReady {
			t.Errorf("download %d: %v", status, err)
		}
	}
	// A download that breaks off is asked for again.
	fake.file = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "50")
		_, _ = io.WriteString(w, "part")
	}
	if _, err := client.download(context.Background(), link, io.Discard, 100); !errors.Is(err, ErrArtifactNotReady) {
		t.Errorf("a broken download: %v", err)
	}
	// Of a size it did not announce.
	fake.file = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		for range 4 {
			_, _ = io.WriteString(w, "chunk")
			w.(http.Flusher).Flush()
		}
	}
	if n, err := client.download(context.Background(), link, io.Discard, 10); !errors.Is(err, ErrArtifactTooLarge) || n > 10 {
		t.Errorf("an unannounced size: %d, %v", n, err)
	}
	for _, raw := range []string{"http://files.example/v", "https://u:p@files.example/v", "file:///etc/passwd", "://", ""} {
		if _, err := client.download(context.Background(), raw, io.Discard, 10); err == nil || errors.Is(err, ErrArtifactNotReady) {
			t.Errorf("%q: %v", raw, err)
		}
	}
	// A dead host is retried, and its error names no link.
	fake.files.Close()
	if _, err := client.download(context.Background(), link, io.Discard, 10); !errors.Is(err, ErrArtifactNotReady) || strings.Contains(err.Error(), "signed") {
		t.Errorf("a dead host: %v", err)
	}
}

func TestEvidenceDownloadRefusesPrivateAddress(t *testing.T) {
	fake := startFakeCloud(t)
	reached := false
	fake.file = func(http.ResponseWriter, *http.Request) { reached = true }
	client := fake.client(t, browserStackHub, "", nil)
	real := newPublicTransport(nil)
	client.http.Transport.(*publicTransport).allow = real.allow
	_, err := client.download(context.Background(), fake.files.URL+"/v?token=signed", io.Discard, 10)
	if err == nil || errors.Is(err, ErrArtifactNotReady) || !strings.Contains(err.Error(), "not a public address") || strings.Contains(err.Error(), "signed") || reached {
		t.Fatalf("a loopback link: %v (reached %v)", err, reached)
	}
	for _, address := range []string{"10.0.0.5:443", "169.254.169.254:443", "[::1]:443", "[::ffff:192.168.1.1]:443", "[fd00::1]:443", "168.63.129.16:443", "[64:ff9b::a00:5]:443", "nonsense"} {
		if real.checkDial("tcp", address, nil) == nil {
			t.Errorf("%s may be dialed", address)
		}
	}
	if err := real.checkDial("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("a public address: %v", err)
	}
	// Through a proxy only a literal can be checked.
	proxied := newPublicTransport(nil)
	proxied.proxy = func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:1") }
	for _, raw := range []string{"https://10.0.0.5/v", "https://localhost/v", "https://a.localhost./v", "https://2130706433/v", "https://0x7f000001/v", "https://127.1/v", "https://metadata.google.internal/v"} {
		req, _ := http.NewRequest(http.MethodGet, raw, nil)
		if _, err := proxied.RoundTrip(req); !errors.Is(err, errRefused) {
			t.Errorf("%s through a proxy: %v", raw, err)
		}
	}
}

func TestEvidenceRedirectsAreRechecked(t *testing.T) {
	fake := startFakeCloud(t)
	// The API may redirect to the file host; the credentials stay behind
	// (startFakeCloud checks).
	fake.session = func(w http.ResponseWriter, files string) {
		w.Header().Set("Location", files+"/details")
		w.WriteHeader(http.StatusFound)
	}
	fake.file = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") }
	var out map[string]any
	if err := fake.client(t, browserStackHub, "", nil).getJSON(context.Background(), "/x", &out); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"http://files.example/v", "https://10.0.0.5/v"} {
		fake.file = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusFound)
		}
		if _, err := fake.client(t, browserStackHub, "", nil).download(context.Background(), fake.files.URL, io.Discard, 10); err == nil || errors.Is(err, ErrArtifactNotReady) {
			t.Errorf("a redirect to %s: %v", target, err)
		}
	}
	// A governed run reaches only the hosts its policy names.
	governed := fake.client(t, browserStackHub, "", []string{"hub-cloud.browserstack.com"})
	if err := governed.getJSON(context.Background(), "/x", &out); err == nil || errors.Is(err, ErrArtifactNotReady) {
		t.Errorf("a host outside the policy: %v", err)
	}
}

func TestCompleteRecordKeepsWhatTheSessionSaid(t *testing.T) {
	record := SessionRecord{Model: "SM-S928B", Platform: "Android", PlatformVersion: "15", DeviceTag: "a1b2c3"}
	if got := record.fillDevice("Galaxy S24", "14.0"); got.Model != "SM-S928B" || got.PlatformVersion != "15" || got.DeviceLabel != "SM-S928B · Android 15 · a1b2c3" {
		t.Fatalf("record %+v", got)
	}
	for raw, want := range map[string]string{
		"https://app-automate.browserstack.com/s/1?auth_token=x#y": "https://app-automate.browserstack.com/s/1",
		"https://browserstack.com.evil.example/s":                  "",
		"https://u:p@app-automate.browserstack.com/s":              "",
		"http://app-automate.browserstack.com/s":                   "",
		"":                                                         "",
	} {
		if got := providerDashboardURL(raw, "browserstack.com"); got != want {
			t.Errorf("%q kept as %q", raw, got)
		}
	}
}

// Asking a cloud that never answers ends with the caller's time.
func TestEvidenceCallEndsWithItsContext(t *testing.T) {
	fake := startFakeCloud(t)
	release := make(chan struct{})
	fake.session = func(http.ResponseWriter, string) { <-release }
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	var out map[string]any
	if err := fake.client(t, browserStackHub, "", nil).getJSON(ctx, "/x", &out); err == nil || time.Since(started) > 5*time.Second {
		t.Fatalf("%v after %s", err, time.Since(started))
	}
}

func TestWithDeviceOfNeedsTheSameDevice(t *testing.T) {
	previous := SessionRecord{Model: "Galaxy S24", Platform: "Android", PlatformVersion: "14", DeviceTag: "a1b2c3"}
	if got := (SessionRecord{Platform: "Android", DeviceTag: "a1b2c3"}).WithDeviceOf(previous); got.DeviceLabel != "Galaxy S24 · Android 14 · a1b2c3" {
		t.Fatalf("record %+v", got)
	}
	for _, record := range []SessionRecord{{Platform: "Android"}, {Platform: "Android", DeviceTag: "ffffff"}} {
		if got := record.WithDeviceOf(previous); got.Model != "" {
			t.Fatalf("another device's model was taken: %+v", got)
		}
	}
}
