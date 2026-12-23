package deviceprovider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func appFile(name string, content []byte) AppFile {
	sum := sha256.Sum256(content)
	return AppFile{Name: name, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:]), Open: func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(content)), nil
	}}
}

// The script's app becomes appium:app, and any app its own capabilities
// name wins.
func TestPlanAddsTheApp(t *testing.T) {
	for provider, tc := range map[string]struct{ hub, ref string }{
		Generic:      {"http://lab:4723", "https://builds.example/shop.apk?sig=x"},
		Local:        {"http://lab:4723", "/lab/shop.apk"},
		BrowserStack: {browserStackHub, "bs://a1b2c3"},
		Kobiton:      {kobitonHub, "kobiton-store:v42"},
	} {
		got := plan(t, provider, SessionRequest{ServerURL: tc.hub, Capabilities: map[string]any{"platformName": "Android"}, App: App{Ref: tc.ref, ID: "com.example.shop"}})
		if want := map[string]any{"platformName": "Android", "appium:app": tc.ref}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s capabilities %v", provider, got)
		}
		for _, own := range []map[string]any{{"appium:app": "bs://own"}, {"app": "bs://own"}, {"kobiton:app": "kobiton-store:1"}, {"appium:options": map[string]any{"app": "bs://own"}}} {
			request := SessionRequest{ServerURL: tc.hub, Capabilities: own, App: App{Ref: tc.ref}}
			if got := plan(t, provider, request); !reflect.DeepEqual(got, own) {
				t.Errorf("%s with %v: %v", provider, own, got)
			}
			if app := SessionApp(request); app.Ref == tc.ref {
				t.Errorf("%s with %v: the session app is %+v", provider, own, app)
			}
		}
		if got := plan(t, provider, SessionRequest{ServerURL: tc.hub, Capabilities: map[string]any{"appium:app": " "}, App: App{Ref: tc.ref}}); got["appium:app"] != tc.ref {
			t.Errorf("%s: a blank capability hid the app: %v", provider, got)
		}
	}
	for provider, bad := range map[string]SessionRequest{
		BrowserStack: {ServerURL: browserStackHub, App: App{Ref: "kobiton-store:1"}},
		Kobiton:      {ServerURL: kobitonHub, App: App{Ref: "bs://abc"}},
	} {
		known, _ := Lookup(provider)
		if _, err := known.Plan(bad); err == nil || !strings.Contains(err.Error(), "app ref must be") {
			t.Errorf("%s took %q: %v", provider, bad.App.Ref, err)
		}
	}
}

func TestAppValidate(t *testing.T) {
	for _, good := range []App{{}, {Ref: "https://ci/{{secret.PATH}}/a.apk"}, {ID: "com.example.shop"}, {ID: "Example-1.shop", Version: "1.2.3 (rc)", Build: "412"}} {
		if err := good.Validate(); err != nil {
			t.Errorf("%+v: %v", good, err)
		}
	}
	for name, tc := range map[string]struct {
		app  App
		want string
	}{
		"secret version":  {App{Version: "{{secret.V}}"}, "version must be plain text"},
		"secret build":    {App{Build: "{{secret.V}}"}, "build must be plain text"},
		"secret id":       {App{ID: "com.{{secret.V}}"}, "id must be plain text"},
		"env ref":         {App{Ref: "bs://{{env.APP}}"}, "only {{secret.NAME}} is"},
		"long version":    {App{Version: strings.Repeat("1", MaxAppVersionRunes+1)}, "version must be one line"},
		"control build":   {App{Build: "4\n12"}, "build must be one line"},
		"control ref":     {App{Ref: "bs://a\x00"}, "ref must be one line"},
		"id with a space": {App{ID: "com example"}, "id must be a bundle id"},
	} {
		if err := tc.app.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAppRefLabelHidesCredentials(t *testing.T) {
	for ref, want := range map[string]string{
		"bs://a1b2c3":       "bs://a1b2c3",
		"kobiton-store:v42": "kobiton-store:v42",
		"ShopNightly":       "ShopNightly",
		"https://user:key@builds.example:8443/shop/4.apk?sig=abc#x":                "https://builds.example:8443/shop/4.apk",
		"https://{{secret.U}}:{{secret.P}}@builds.example/shop.apk?s={{secret.S}}": "https://builds.example/shop.apk",
		"https://user:p@ss/1@builds.example/shop.apk":                              "https://(hidden)",
		"https://user:p@ss#1@builds.example/shop.apk":                              "https://(hidden)",
		"https://user:2024#Spring@builds.example/shop.apk":                         "https://(hidden)",
		"https://builds.example?sig=a@b/c":                                         "https://builds.example",
		"https://nexus.example/repo/@scope/shop.apk":                               "https://nexus.example/repo/@scope/shop.apk",
		"https://nexus.example/@scope/shop.apk?sig=a@b#c":                          "https://nexus.example/@scope/shop.apk",
		"https://nexus.example:8443/@scope/shop.apk":                               "https://(hidden)",
		"https://user:key@nexus.example/@scope/shop.apk":                           "https://(hidden)",
		"https://to/ken@builds.example/shop.apk":                                   "https://(hidden)",
		"https://t.o/ken@builds.example/shop.apk":                                  "https://(hidden)",
		"https://proxy.example/https://user:key@internal/shop.apk":                 "https://(hidden)",
		"https://proxy.example/https://user:key/@internal/shop.apk":                "https://(hidden)",
		"https://proxy.example/https://user:2024?x@internal/shop.apk":              "https://(hidden)",
		"https://proxy.example/get?url=https://user:key@internal/shop.apk":         "https://proxy.example/get",
		"https://builds.example:8443/shop.apk?mail=a@b":                            "https://(hidden)",
		"https://builds.example:8443/shop.apk":                                     "https://builds.example:8443/shop.apk",
		"/Users/pat/builds/shop.apk":                                               "shop.apk",
		`C:\builds\pat\shop.apk`:                                                   "shop.apk",
		"file:///home/pat/shop.ipa":                                                "shop.ipa",
		"file:///home/pat/shop.ipa?sig=a/b#c":                                      "shop.ipa",
		"/builds/shop#412.apk":                                                     "shop#412.apk",
		`C:\builds\shop?4@2.apk`:                                                   "shop?4@2.apk",
		"./builds/shop#412.apk":                                                    "shop#412.apk",
		"builds/shop.apk":                                                          "shop.apk",
		"builds/shop#412.apk":                                                      "shop",
		"buildserver/shop.apk?token=abc":                                           "shop.apk",
		"//user:p@ss/1@buildserver/shop.apk?token=abc":                             "shop.apk",
		`\\buildserver\shop.apk?token=abc`:                                         "shop.apk",
		"user:pa://ss@host/shop.apk":                                               "shop.apk",
		"user:pa#ss@host/shop.apk":                                                 "(hidden)",
		"user:2024/x#y@host?sig=ab":                                                "(hidden)",
		"builds.example/shop.apk?next=https://user:key@internal":                   "(hidden)",
		"builds.example/shop.apk#sig=abc":                                          "shop.apk",
		"user:key@builds.example?sig=abc":                                          "builds.example",
		"user:key@builds.example/shop.apk?sig=abc":                                 "shop.apk",
		"": "",
	} {
		if got := AppRefLabel(ref); got != want {
			t.Errorf("%q labelled %q, want %q", ref, got, want)
		}
	}
}

func TestBrowserStackUploadsAnApp(t *testing.T) {
	fake := startFakeCloud(t)
	content := bytes.Repeat([]byte("apk"), 50_000)
	fake.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, key, _ := r.BasicAuth(); user != "acct" || key != "hub-key" || r.Method+r.URL.Path != "POST/app-automate/upload" {
			t.Errorf("%s %s as %q %q", r.Method, r.URL.Path, user, key)
		}
		if r.ContentLength <= int64(len(content)) {
			t.Errorf("content length %d", r.ContentLength)
		}
		part, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		if got, _ := io.ReadAll(part); header.Filename != "shop.apk" || !bytes.Equal(got, content) {
			t.Errorf("%s: %d bytes", header.Filename, len(got))
		}
		_, _ = io.WriteString(w, `{"app_url":"bs://f00d"}`)
	})
	provider := browserStackSessions{client: fake.client(t, browserStackHub, "", nil)}
	if ref, err := provider.UploadApp(context.Background(), appFile("shop.apk", content)); err != nil || ref != "bs://f00d" {
		t.Fatalf("uploaded as %q, %v", ref, err)
	}
	fake.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"app_url":"https://elsewhere.example"}`)
	})
	if ref, err := provider.UploadApp(context.Background(), appFile("shop.apk", content)); err == nil || ref != "" {
		t.Fatalf("an answer without an app: %q, %v", ref, err)
	}
}

func TestKobitonUploadsAnApp(t *testing.T) {
	previous := kobitonParsingPoll
	kobitonParsingPoll = time.Millisecond
	t.Cleanup(func() { kobitonParsingPoll = previous })
	content := bytes.Repeat([]byte("ipa"), 1000)
	for _, tc := range []struct{ name, answers, want string }{
		{"state", `{"state":"PARSING"}|{"state":"OK"}`, ""},
		{"status", `{"status":"parsing"}|{"status":"OK"}`, ""},
		{"failed", `{"state":"PARSING"}|{"state":"FAILURE_PARSING"}`, "could not parse"},
		{"both fields", `{"state":"PARSING","status":"OK"}|{"state":"OK","status":"OK"}`, ""},
		{"both fields, failed", `{"state":"PARSING","status":"PARSING"}|{"state":"FAILURE_PARSING","status":"OK"}`, "could not parse"},
		{"a numeric status", `{"state":"PARSING","status":200}|{"state":"OK","status":200}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := startFakeCloud(t)
			answers := strings.Split(tc.answers, "|")
			var calls []string
			fake.file = func(w http.ResponseWriter, r *http.Request) {
				got, _ := io.ReadAll(r.Body)
				if r.Method != http.MethodPut || r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("X-Amz-Tagging") != "unsaved=true" ||
					r.URL.Query().Get("sig") != "s" || !bytes.Equal(got, content) {
					t.Errorf("%s %v, %d bytes", r.Method, r.Header, len(got))
				}
				calls = append(calls, "PUT")
			}
			fake.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.RequestURI())
				if user, key, _ := r.BasicAuth(); user != "acct" || key != "hub-key" {
					t.Errorf("credentials %q %q", user, key)
				}
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch r.URL.Path {
				case "/v2/apps/upload-url":
					_, _ = io.WriteString(w, `{"app_path":"users/1/shop.ipa","url":"`+fake.files.URL+`/put?sig=s"}`)
				case "/v2/apps":
					if body["app_path"] != "users/1/shop.ipa" || body["file_name"] != "shop.ipa" {
						t.Errorf("created with %v", body)
					}
					_, _ = io.WriteString(w, `{"app_id":7,"version_id":42}`)
				default:
					_, _ = io.WriteString(w, answers[0])
					answers = answers[1:]
				}
			})
			ref, err := kobitonSessions{client: fake.client(t, kobitonHub, "/v1", nil)}.UploadApp(context.Background(), appFile("shop.ipa", content))
			if tc.want == "" && (err != nil || ref != "kobiton-store:v42") || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("uploaded as %q, %v", ref, err)
			}
			want := []string{"POST /v2/apps/upload-url", "PUT", "POST /v2/apps", "GET /v2/apps/parsing-status?appVersionId=42", "GET /v2/apps/parsing-status?appVersionId=42"}
			if !reflect.DeepEqual(calls, want) {
				t.Fatalf("calls %v", calls)
			}
		})
	}
}

// What the upload refuses, and what its errors leave out.
func TestAppUploadFailures(t *testing.T) {
	fake := startFakeCloud(t)
	// Swapped while a refused upload's connection is still being served.
	var handler atomic.Pointer[http.Handler]
	fake.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*handler.Load()).ServeHTTP(w, r) })
	serve := func(next http.Handler) { handler.Store(&next) }
	provider := browserStackSessions{client: fake.client(t, browserStackHub, "", nil)}
	content := bytes.Repeat([]byte("apk"), 100_000)
	var completed atomic.Bool
	serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err == nil {
			completed.Store(true)
		}
		_, _ = io.WriteString(w, `{"app_url":"bs://f00d"}`)
	}))
	changed := appFile("shop.apk", content)
	changed.SHA256 = strings.Repeat("0", 64)
	short := appFile("shop.apk", content)
	short.Size++
	long := appFile("shop.apk", content)
	long.Size--
	missing := appFile("shop.apk", content)
	missing.Open = func() (io.ReadCloser, error) { return nil, errors.New("open /srv/private/x: no such file") }
	for name, tc := range map[string]struct {
		file AppFile
		want string
	}{
		"hash":      {changed, "not the one the script names"},
		"shorter":   {short, "not the one the script names"},
		"longer":    {long, "not the one the script names"},
		"missing":   {missing, "could not be opened"},
		"extension": {appFile("shop.zip", content), "an .apk or .ipa"},
	} {
		ref, err := provider.UploadApp(context.Background(), tc.file)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "/srv") || ref != "" {
			t.Errorf("%s: %q, %v", name, ref, err)
		}
	}
	if completed.Load() {
		t.Error("the provider received a whole file that is not the script's")
	}
	serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":"Invalid file for acct:hub-key, see https://x.example/a?token=t"}`)
	}))
	_, err := provider.UploadApp(context.Background(), appFile("shop.apk", content))
	if err == nil || !strings.Contains(err.Error(), "HTTP 422: Invalid file for") || strings.Contains(err.Error(), "hub-key") || strings.Contains(err.Error(), "acct") || strings.Contains(err.Error(), "token") {
		t.Errorf("a refusal: %v", err)
	}
	// A redirect is not followed: neither the file nor the credentials go
	// to another host.
	fake.file = func(http.ResponseWriter, *http.Request) { t.Error("the upload followed a redirect") }
	serve(http.RedirectHandler(fake.files.URL, http.StatusTemporaryRedirect))
	if _, err := provider.UploadApp(context.Background(), appFile("shop.apk", content)); err == nil {
		t.Error("a redirect was taken for an answer")
	}
	// A governed run uploads only where its policy allows.
	governed := browserStackSessions{client: fake.client(t, browserStackHub, "", []string{"hub-cloud.browserstack.com"})}
	if _, err := governed.UploadApp(context.Background(), appFile("shop.apk", content)); err == nil {
		t.Error("an upload outside the target policy")
	}
	for _, raw := range []string{"http://files.example/put", "https://10.0.0.5/put"} {
		if err := provider.client.putFile(context.Background(), raw, http.Header{}, appFile("shop.apk", content)); err == nil {
			t.Errorf("a file was put to %s", raw)
		}
	}
	// A stopped run ends the upload.
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	serve(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(started); <-release }))
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	if _, err := provider.UploadApp(ctx, appFile("shop.apk", content)); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped upload: %v", err)
	}
}

// An answer that comes while the file is still being sent: a refusal is
// told with its message, and an acceptance of half a file is none. Run with
// -race: net/http may go on reading the file after it returned the answer.
func TestAppUploadAnsweredEarly(t *testing.T) {
	fake := startFakeCloud(t)
	content := bytes.Repeat([]byte("apk"), 4<<20)
	provider := browserStackSessions{client: fake.client(t, browserStackHub, "", nil)}
	release := make(chan struct{})
	defer close(release)
	for name, tc := range map[string]struct {
		status       int
		answer, want string
	}{
		"accepted": {http.StatusOK, `{"app_url":"bs://f00d"}`, "answered before it had the whole file"},
		"refused":  {http.StatusRequestEntityTooLarge, `{"error":"the app is too large"}`, "HTTP 413: the app is too large"},
	} {
		fake.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.CopyN(io.Discard, r.Body, 1<<10)
			_ = http.NewResponseController(w).EnableFullDuplex()
			w.Header().Set("Content-Length", strconv.Itoa(len(tc.answer)))
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.answer)
			_ = http.NewResponseController(w).Flush()
			<-release
		})
		ref, err := provider.UploadApp(t.Context(), appFile("shop.apk", content))
		if ref != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %q, %v", name, ref, err)
		}
	}
	body := &uploadBody{source: strings.NewReader("app"), left: 3}
	if body.stop() {
		t.Error("an unread body counts as sent")
	}
	if n, err := body.Read(make([]byte, 3)); n != 0 || err == nil {
		t.Error("a stopped body was read")
	}
}

// The declared version is dropped with the app it described.
func TestSessionAppDropsAnotherAppsVersion(t *testing.T) {
	declared := App{Ref: "bs://one", ID: "com.example.shop", Version: "4.1", Build: "400"}
	for name, tc := range map[string]struct {
		capabilities map[string]any
		keeps        bool
	}{
		"none":           {nil, true},
		"the same id":    {map[string]any{"appium:appPackage": "com.example.shop"}, true},
		"another id":     {map[string]any{"appium:appPackage": "com.example.other"}, false},
		"another bundle": {map[string]any{"bundleId": "com.example.other"}, false},
		"another app":    {map[string]any{"appium:app": "bs://two"}, false},
		"the same app":   {map[string]any{"appium:app": "bs://one"}, true},
		"within options": {map[string]any{"appium:options": map[string]any{"appPackage": "com.example.other"}}, false},
	} {
		if app := SessionApp(SessionRequest{Capabilities: tc.capabilities, App: declared}); (app.Version == "4.1" && app.Build == "400") != tc.keeps {
			t.Errorf("%s: %+v", name, app)
		}
	}
	if app := SessionApp(SessionRequest{Capabilities: map[string]any{"appPackage": "com.example.shop"}, App: App{Version: "4.1"}}); app.Version != "4.1" {
		t.Errorf("a version declared without an id was dropped: %+v", app)
	}
}

// A package name left beside platformName iOS names no iOS app.
func TestSessionAppGoesByThePlatform(t *testing.T) {
	both := func(platform string) map[string]any {
		return map[string]any{"platformName": platform, "appium:appPackage": "com.example.droid", "appium:options": map[string]any{"bundleId": "com.example.pad"}}
	}
	declared := App{ID: "com.example.pad", Version: "4.1"}
	for name, tc := range map[string]struct {
		capabilities map[string]any
		want         App
	}{
		"iOS":              {both("iOS"), declared},
		"Android":          {both("Android"), App{ID: "com.example.droid"}},
		"iOS package only": {map[string]any{"platformName": "ios", "appPackage": "com.example.droid"}, declared},
	} {
		if app := SessionApp(SessionRequest{Capabilities: tc.capabilities, App: declared}); app != tc.want {
			t.Errorf("%s: %+v", name, app)
		}
	}
}

func TestOnlyDeviceCloudsTakeAppUploads(t *testing.T) {
	for name, want := range map[string]bool{"": false, Generic: false, Local: false, BrowserStack: true, " Kobiton ": true, "nope": false} {
		if TakesAppUploads(name) != want {
			t.Errorf("%q takes uploads: %v", name, !want)
		}
		provider, err := Lookup(name)
		if err != nil {
			continue
		}
		binder, binds := provider.(Binder)
		if !binds {
			continue
		}
		bound, err := binder.Bind(SessionRequest{ServerURL: (&url.URL{Scheme: "https", Host: "x", User: url.UserPassword("u", "k")}).String()}, nil)
		if _, uploads := bound.(AppUploader); err != nil || uploads != want {
			t.Errorf("%q bound uploads: %v, %v", name, uploads, err)
		}
	}
}

func TestRecordCarriesTheApp(t *testing.T) {
	record := SessionRecord{Provider: Local, DeviceLabel: "device"}.WithDeclaredApp(App{ID: "com.example.shop", Version: "4.1", Build: "412"})
	if record.AppSource != AppSourceDeclared {
		t.Fatalf("record %+v", record)
	}
	measured := record.WithAppBuild(AppSourceDevice, "4.2\n", strings.Repeat("9", 80)).WithDeclaredApp(App{Version: "4.1"})
	if measured.AppVersion != "4.2" || len([]rune(measured.AppBuild)) != maxFieldRunes || measured.AppSource != AppSourceDevice {
		t.Fatalf("record %+v", measured)
	}
	if again, ok := RecordFromEvidence(measured.Evidence()); !ok || !again.Equal(measured) {
		t.Fatalf("read back as %+v", again)
	}
	if got := (SessionRecord{Provider: Local}).WithDeclaredApp(App{}); got.AppSource != "" {
		t.Fatalf("a session without an app: %+v", got)
	}
	forged := measured.Evidence()
	forged["app_source"] = "guess"
	if again, _ := RecordFromEvidence(forged); again.AppSource != "" || again.AppVersion != "" {
		t.Fatalf("an unknown source was kept: %+v", again)
	}
}
