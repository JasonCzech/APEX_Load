package deviceprovider

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// listAPI is a device cloud whose API answers each path with a status and a
// body; what a path answers can change per call.
type listAPI struct {
	*fakeCloud
	answers map[string][]string
	status  map[string]int
	asked   map[string]int
}

func startListAPI(t *testing.T) *listAPI {
	t.Helper()
	api := &listAPI{answers: map[string][]string{}, status: map[string]int{}, asked: map[string]int{}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		call := api.asked[path]
		api.asked[path]++
		if status := api.status[path]; status != 0 {
			w.WriteHeader(status)
			return
		}
		answers := api.answers[path]
		if len(answers) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, answers[min(call, len(answers)-1)])
	}))
	t.Cleanup(server.Close)
	api.fakeCloud = &fakeCloud{api: server}
	return api
}

func (a *listAPI) kobiton(t *testing.T, policyHosts ...string) AvailabilityChecker {
	return kobitonSessions{client: a.client(t, kobitonHub, "/v1", policyHosts)}
}

func (a *listAPI) browserStack(t *testing.T) AvailabilityChecker {
	return browserStackSessions{client: a.client(t, browserStackHub, "", nil)}
}

// asks are the sessions of one device list.
func asks(hub string, capabilities map[string]any, entries ...DeviceSelector) AvailabilityRequest {
	var request AvailabilityRequest
	for index, entry := range entries {
		request.Sessions = append(request.Sessions, SessionRequest{ServerURL: hub, Capabilities: capabilities, Device: DeviceEntry{DeviceSelector: entry, Index: index + 1, Count: len(entries)}})
	}
	return request
}

func check(t *testing.T, checker AvailabilityChecker, request AvailabilityRequest) AvailabilityAnswer {
	t.Helper()
	answer, err := checker.CheckDevices(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if len(answer.Devices) != len(request.Sessions) {
		t.Fatalf("%d answers for %d sessions", len(answer.Devices), len(request.Sessions))
	}
	if encoded, _ := json.Marshal(answer); strings.Contains(string(encoded), writtenUDID) {
		t.Fatalf("the answer holds a udid: %s", encoded)
	}
	return answer
}

func states(answer AvailabilityAnswer) string {
	var out []string
	for _, device := range answer.Devices {
		out = append(out, device.State)
	}
	return strings.Join(out, " ")
}

const (
	androidPhone = `"platformName":"ANDROID","platformVersion":"16.0"`
	freeState    = `"isOnline":true,"isBooked":false`
	busyState    = `"isOnline":true,"isBooked":true`
)

func kobitonLists(private, favorite, cloud string) string {
	return `{"privateDevices":[` + private + `],"favoriteDevices":[` + favorite + `],"cloudDevices":[` + cloud + `]}`
}

func TestKobitonDeviceAvailability(t *testing.T) {
	pixel := `{"id":1,"udid":"` + writtenUDID + `","deviceName":"Pixel 8",` + androidPhone + `,` + freeState + `}`
	galaxy := `{"id":2,"udid":"G2","deviceName":"Galaxy S24",` + androidPhone + `,` + busyState + `}`
	offline := `{"id":3,"udid":"G3","deviceName":"Galaxy S25",` + androidPhone + `,"isOnline":false,"isBooked":false}`
	iphone := `{"id":4,"udid":"I4","deviceName":"iPhone 15","platformName":"IOS","platformVersion":"18.1",` + freeState + `}`
	shared := `{"id":5,"deviceName":"Pixel 9",` + androidPhone + `,` + freeState + `}`
	unsaid := `{"id":6,"udid":"P6","deviceName":"Pixel 6",` + androidPhone + `}`
	noVersion := `{"id":7,"udid":"P7","deviceName":"Pixel 7","platformName":"ANDROID",` + freeState + `}`
	oddVersion := `{"id":8,"udid":"P8","deviceName":"Pixel 7","platformName":"ANDROID","platformVersion":{"major":16},` + freeState + `}`
	noName := `{"id":9,"udid":"P9",` + androidPhone + `,` + freeState + `}`
	noPlatform := `{"id":10,"udid":"P10","deviceName":"Pixel 7",` + freeState + `}`
	const incomplete = "kobiton lists a device that may match without its name, platform or OS version"
	const missing = "the kobiton account has no such device"
	android := map[string]any{"platformName": "Android"}
	for _, tc := range []struct {
		name         string
		lists        string
		capabilities map[string]any
		entries      []DeviceSelector
		want         string
		reason       string
	}{
		{"free", kobitonLists(pixel, "", ""), android, []DeviceSelector{{Name: "pixel 8", PlatformVersion: "16"}}, "available", ""},
		{"by udid, whatever the name", kobitonLists(pixel, "", ""), nil, []DeviceSelector{{UDID: writtenUDID, Name: "My phone"}}, "available", ""},
		{"wildcard", kobitonLists(pixel, "", ""), android, []DeviceSelector{{Name: "Pix*"}, {Name: "*S24*"}}, "available unavailable", "the kobiton account has no such device"},
		{"missing", kobitonLists(pixel, "", ""), android, []DeviceSelector{{Name: "Pixel 8"}, {Name: "Pixel 7"}}, "available unavailable", "the kobiton account has no such device"},
		{"nothing listed", kobitonLists("", "", ""), android, []DeviceSelector{{Name: "Pixel 7"}}, "unavailable", "the kobiton account has no such device"},
		{"another version", kobitonLists(pixel, "", ""), android, []DeviceSelector{{Name: "Pixel 8", PlatformVersion: "15"}}, "unavailable", "the kobiton account has no such device"},
		{"busy", kobitonLists(galaxy, "", ""), android, []DeviceSelector{{Name: "Galaxy S24"}}, "unavailable", "every device that matches is busy or offline"},
		{"offline", kobitonLists(offline, "", ""), android, []DeviceSelector{{Name: "Galaxy S25"}}, "unavailable", "every device that matches is busy or offline"},
		{"two for one phone", kobitonLists(pixel, pixel, ""), android, []DeviceSelector{{Name: "Pixel 8"}, {Name: "Pixel 8"}}, "available unavailable", "other devices of this run already need every device that matches"},
		{"two for one free phone", kobitonLists(pixel+","+galaxy, "", ""), android, []DeviceSelector{{PlatformVersion: "16"}, {PlatformVersion: "16"}}, "available unavailable", "other devices of this run need every free device that matches"},
		{"the specific entry goes first", kobitonLists(pixel, "", ""), android, []DeviceSelector{{PlatformVersion: "16"}, {UDID: writtenUDID}}, "unavailable available", "other devices of this run already need every device that matches"},
		{"the general entry gives way", kobitonLists(pixel, "", shared), android, []DeviceSelector{{Name: "Pixel*"}, {Name: "Pixel 8"}}, "available available", ""},
		{"one udid twice", kobitonLists(pixel, "", ""), nil, []DeviceSelector{{UDID: writtenUDID}, {UDID: writtenUDID}}, "available unavailable", reasonRepeated},
		{"android is no iPhone", kobitonLists(pixel, "", ""), map[string]any{"platformName": "iOS"}, []DeviceSelector{{PlatformVersion: "16"}}, "unavailable", "the kobiton account has no such device"},
		{"default version", kobitonLists(pixel+","+iphone, "", ""), map[string]any{"platformName": "iOS", "appium:platformVersion": "18"}, []DeviceSelector{{Name: "iPhone 15"}}, "available", ""},
		{"wrong default version", kobitonLists(iphone, "", ""), map[string]any{"platformName": "iOS", "appium:platformVersion": "17"}, []DeviceSelector{{Name: "iPhone 15"}}, "unavailable", "the kobiton account has no such device"},
		{"no platform", kobitonLists(pixel, "", ""), nil, []DeviceSelector{{Name: "Pixel 7"}}, "not_known", "the script names no platform (capability platformName)"},
		{"version pattern", kobitonLists(pixel, "", ""), android, []DeviceSelector{{PlatformVersion: "1*"}}, "not_known", "its OS version is a pattern"},
		{"unresolved", kobitonLists(pixel, "", ""), android, []DeviceSelector{{Name: "{{secret.GONE}}"}}, "not_known", "it holds a reference that is not resolved"},
		{"a listed device has no udid", kobitonLists(pixel, "", shared), nil, []DeviceSelector{{UDID: "OTHER"}}, "not_known", "kobiton lists devices without their udid"},
		{"state not said", kobitonLists(unsaid, "", ""), android, []DeviceSelector{{Name: "Pixel 6"}}, "not_known", "kobiton does not say whether the device is free"},
		{"no listed version", kobitonLists(pixel+","+noVersion, "", ""), android, []DeviceSelector{{Name: "Pixel 7", PlatformVersion: "16"}}, "not_known", incomplete},
		{"no readable version", kobitonLists(pixel+","+oddVersion, "", ""), android, []DeviceSelector{{Name: "Pixel 7", PlatformVersion: "16"}}, "not_known", incomplete},
		{"no listed name", kobitonLists(pixel+","+noName, "", ""), android, []DeviceSelector{{Name: "Pixel 7"}}, "not_known", incomplete},
		{"no listed platform", kobitonLists(pixel+","+noPlatform, "", ""), android, []DeviceSelector{{Name: "Pixel 7"}}, "not_known", incomplete},
		{"what is listed still rules it out", kobitonLists(noVersion+","+noName+","+noPlatform, "", ""), android, []DeviceSelector{{Name: "Pixel 8", PlatformVersion: "15"}}, "unavailable", missing},
		{"a version nobody asked for", kobitonLists(noVersion, "", ""), android, []DeviceSelector{{Name: "Pixel 7"}}, "available", ""},
		{"a sure match goes first", kobitonLists(noName+","+pixel, "", ""), android, []DeviceSelector{{Name: "Pixel 8"}}, "available", ""},
		{"busy, but another may match", kobitonLists(galaxy+","+noName, "", ""), android, []DeviceSelector{{Name: "Galaxy S24"}}, "not_known", incomplete},
		{"by udid without a platform", kobitonLists(pixel+","+noPlatform, "", ""), android, []DeviceSelector{{UDID: "P10"}}, "available", ""},
		{"organization", kobitonLists(pixel, "", shared), android, []DeviceSelector{{Group: "ORGANIZATION", Name: "Pixel 8"}, {Group: "organization", Name: "Pixel 9"}}, "available unavailable", "the kobiton account has no such device"},
		{"organization as a bare default", kobitonLists("", "", shared), map[string]any{"platformName": "Android", "deviceGroup": "ORGANIZATION"}, []DeviceSelector{{Name: "Pixel 9"}}, "unavailable", missing},
		{"organization as a prefixed default", kobitonLists("", "", shared), map[string]any{"platformName": "Android", "appium:deviceGroup": "ORGANIZATION"}, []DeviceSelector{{Name: "Pixel 9"}}, "unavailable", missing},
		{"kobiton's own", kobitonLists(pixel, "", shared), android, []DeviceSelector{{Group: "KOBITON", Name: "Pixel 9"}, {Group: "KOBITON", Name: "Pixel 8"}}, "available unavailable", "the kobiton account has no such device"},
		{"any group", kobitonLists(pixel, "", shared), android, []DeviceSelector{{Group: "ANY", Name: "Pixel 9"}, {Group: "ANY", Name: "Pixel 8"}}, "available available", ""},
		{"a favorite of unknown group", kobitonLists("", pixel, ""), android, []DeviceSelector{{Group: "KOBITON", Name: "Pixel 8"}}, "available", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := startListAPI(t)
			api.answers["/v1/devices"] = []string{tc.lists}
			answer := check(t, api.kobiton(t), asks(kobitonHub, tc.capabilities, tc.entries...))
			reason := ""
			for _, device := range answer.Devices {
				reason += device.Reason
			}
			if states(answer) != tc.want || reason != tc.reason || answer.Refusal != "" {
				t.Fatalf("answer %+v, want %s (%s)", answer, tc.want, tc.reason)
			}
		})
	}
}

// A busy device is asked about again, one that does not exist is not.
func TestKobitonAsksAgainForABusyDevice(t *testing.T) {
	poll := kobitonBusyPoll
	t.Cleanup(func() { kobitonBusyPoll = poll })
	kobitonBusyPoll = 20 * time.Millisecond
	busy := kobitonLists(`{"id":1,"deviceName":"Pixel 8",`+androidPhone+`,`+busyState+`}`, "", "")
	free := strings.Replace(busy, busyState, freeState, 1)
	android := map[string]any{"platformName": "Android"}
	for _, tc := range []struct {
		name    string
		answers []string
		entries []DeviceSelector
		wait    time.Duration
		want    string
		asked   func(int) bool
	}{
		{"released", []string{busy, "not JSON", free}, []DeviceSelector{{Name: "Pixel 8"}}, 10 * time.Second, "available", func(n int) bool { return n == 3 }},
		{"stays busy", []string{busy}, []DeviceSelector{{Name: "Pixel 8"}}, 100 * time.Millisecond, "unavailable", func(n int) bool { return n > 1 }},
		{"asked once", []string{busy, free}, []DeviceSelector{{Name: "Pixel 8"}}, 0, "unavailable", func(n int) bool { return n == 1 }},
		{"another is missing", []string{busy, free}, []DeviceSelector{{Name: "Pixel 8"}, {Name: "Pixel 7"}}, 10 * time.Second, "unavailable unavailable", func(n int) bool { return n == 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := startListAPI(t)
			api.answers["/v1/devices"] = tc.answers
			request := asks(kobitonHub, android, tc.entries...)
			request.BusyWait = tc.wait
			if answer := check(t, api.kobiton(t), request); states(answer) != tc.want || !tc.asked(api.asked["/v1/devices"]) {
				t.Fatalf("answer %+v after %d asks", answer, api.asked["/v1/devices"])
			}
		})
	}
	// A device known to be busy stays so when the answers stop coming.
	api := startListAPI(t)
	api.answers["/v1/devices"] = []string{busy, "not JSON"}
	request := asks(kobitonHub, android, DeviceSelector{Name: "Pixel 8"})
	request.BusyWait = 100 * time.Millisecond
	answer := check(t, api.kobiton(t), request)
	if states(answer) != DeviceUnavailable || len(answer.Notes) != 1 || !strings.HasSuffix(answer.Notes[0], "not the documented JSON") || api.asked["/v1/devices"] < 2 {
		t.Fatalf("answer %+v", answer)
	}
	// So it does when the step's time ends during the wait.
	kobitonBusyPoll, request.BusyWait = 10*time.Second, time.Minute
	short, end := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer end()
	api.asked["/v1/devices"] = 0
	if answer, err := api.kobiton(t).CheckDevices(short, request); err != nil || states(answer) != DeviceUnavailable || len(answer.Notes) != 1 {
		t.Fatalf("answer %+v, %v", answer, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	api.answers["/v1/devices"] = []string{busy}
	started := time.Now()
	if _, err := api.kobiton(t).CheckDevices(ctx, request); err == nil || time.Since(started) > 5*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(started))
	}
}

func TestBrowserStackDeviceAvailability(t *testing.T) {
	const plan25 = `{"automate_plan":"App Automate","parallel_sessions_running":0,"team_parallel_sessions_max_allowed":25,"parallel_sessions_max_allowed":25}`
	const devices = `[{"os":"android","os_version":"16.0","device":"Google Pixel 8","realMobile":true},{"os":"ios","os_version":"18","device":"iPhone 15"},{"os":"android","os_version":"15.0","device":"Samsung Galaxy S9+"}]`
	const exists = "browserstack has the device, but does not say whether it is free"
	const missing = "browserstack has no such device with this platform and OS version"
	const incomplete = "browserstack lists a device that may match without its name, platform or OS version"
	const gaps = `[{"os":"android","os_version":"","device":"Google Pixel 9"},{"os":"","os_version":"16","device":"Google Pixel 7"},{"os":"android","os_version":"16.0","device":"Google Pixel 8"}]`
	android, ios := map[string]any{"platformName": "android"}, map[string]any{"platformName": "iOS"}
	for _, tc := range []struct {
		name         string
		plan         string
		devices      string
		capabilities map[string]any
		entries      []DeviceSelector
		want         string
		reason       string
		refusal      string
		notes        string
	}{
		{name: "listed", plan: plan25, capabilities: android, entries: []DeviceSelector{{Name: "google pixel 8", PlatformVersion: "16"}}, want: "not_known", reason: exists},
		{name: "minor versions do not count", plan: plan25, capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 15", PlatformVersion: "18.4"}}, want: "not_known", reason: exists},
		{name: "two of one model", plan: plan25, capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 15"}, {PlatformVersion: "18"}}, want: "not_known not_known", reason: exists + exists},
		{name: "a name with a plus", plan: plan25, capabilities: android, entries: []DeviceSelector{{Name: "Samsung Galaxy S9+"}}, want: "not_known", reason: exists},
		{name: "missing", plan: plan25, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 12"}}, want: "unavailable", reason: missing},
		{name: "another version", plan: plan25, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 8", PlatformVersion: "14"}}, want: "unavailable", reason: missing},
		{name: "android is no iPhone", plan: plan25, capabilities: ios, entries: []DeviceSelector{{Name: "Google Pixel 8"}}, want: "unavailable", reason: missing},
		{name: "default version", plan: plan25, capabilities: map[string]any{"platformName": "android", "bstack:options": map[string]any{"osVersion": "14"}}, entries: []DeviceSelector{{Name: "Google Pixel 8"}}, want: "unavailable", reason: missing},
		{name: "part of a name", plan: plan25, capabilities: android, entries: []DeviceSelector{{Name: "Pixel 8"}}, want: "not_known", reason: "its name is only part of a name browserstack lists"},
		{name: "pattern", plan: plan25, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel [5-7]"}}, want: "not_known", reason: "its name may be a pattern"},
		{name: "version pattern", plan: plan25, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 12", PlatformVersion: "1[56]"}}, want: "not_known", reason: "its OS version is a pattern"},
		{name: "no listed version", plan: plan25, devices: gaps, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 9", PlatformVersion: "16"}}, want: "not_known", reason: incomplete},
		{name: "a version nobody asked for", plan: plan25, devices: gaps, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 9"}}, want: "not_known", reason: exists},
		{name: "no listed platform", plan: plan25, devices: gaps, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 7"}}, want: "not_known", reason: incomplete},
		{name: "no listed name", plan: plan25, devices: strings.Replace(gaps, "Google Pixel 9", "", 1), capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 5"}}, want: "not_known", reason: incomplete},
		{name: "what is listed still rules it out", plan: plan25, devices: gaps, capabilities: android, entries: []DeviceSelector{{Name: "Google Pixel 5", PlatformVersion: "16"}}, want: "unavailable", reason: missing},
		{name: "no platform", plan: plan25, entries: []DeviceSelector{{Name: "Google Pixel 12"}}, want: "not_known", reason: "the script names no platform (capability platformName)"},
		{name: "over the limit", plan: `{"parallel_sessions_max_allowed":1}`, capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 15"}, {Name: "iPhone 15"}}, want: "not_known not_known", reason: exists + exists,
			refusal: "the device lists open 2 sessions at once, more than the 1 the browserstack account may run"},
		{name: "over the team's limit", plan: `{"parallel_sessions_max_allowed":25,"team_parallel_sessions_max_allowed":1}`, capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 15"}, {Name: "iPhone 15"}}, want: "not_known not_known", reason: exists + exists,
			refusal: "the device lists open 2 sessions at once, more than the 1 the browserstack account may run"},
		{name: "may queue", plan: `{"parallel_sessions_max_allowed":2,"parallel_sessions_running":2}`, capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 15"}}, want: "not_known", reason: exists,
			notes: "the browserstack account already runs 2 of its 2 parallel sessions, so sessions of this run may queue"},
		{name: "room left", plan: `{"parallel_sessions_max_allowed":5,"parallel_sessions_running":2}`, capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 15"}}, want: "not_known", reason: exists},
		{name: "no limit said", plan: `{}`, capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 15"}}, want: "not_known", reason: exists, notes: "the account's limit of parallel sessions is not known"},
		{name: "no plan", capabilities: ios, entries: []DeviceSelector{{Name: "iPhone 12"}}, want: "unavailable", reason: missing,
			notes: "the account's limit of parallel sessions was not checked: the device provider's API answered HTTP 404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := startListAPI(t)
			api.answers["/app-automate/devices.json"] = []string{cmp.Or(tc.devices, devices)}
			if tc.plan != "" {
				api.answers["/app-automate/plan.json"] = []string{tc.plan}
			}
			answer := check(t, api.browserStack(t), asks(browserStackHub, tc.capabilities, tc.entries...))
			reason := ""
			for _, device := range answer.Devices {
				reason += device.Reason
			}
			if states(answer) != tc.want || reason != tc.reason || answer.Refusal != tc.refusal || strings.Join(answer.Notes, "|") != tc.notes {
				t.Fatalf("answer %+v", answer)
			}
		})
	}
	// The limit still counts when the list does not come.
	api := startListAPI(t)
	api.answers["/app-automate/plan.json"] = []string{`{"parallel_sessions_max_allowed":1}`}
	if answer := check(t, api.browserStack(t), asks(browserStackHub, ios, DeviceSelector{Name: "x"}, DeviceSelector{Name: "x"})); answer.Refusal == "" || answer.Devices[1].Reason != "not checked: the device provider's API answered HTTP 404" {
		t.Fatalf("answer %+v", answer)
	}
}

// Only a refused key stops the run; every other failure is no answer, and
// says why.
func TestDeviceAvailabilityOnlyStopsOnADefiniteAnswer(t *testing.T) {
	android := map[string]any{"platformName": "Android"}
	entry := DeviceSelector{Name: "Pixel 8"}
	for provider, start := range map[string]func(*listAPI, *testing.T, ...string) (AvailabilityChecker, AvailabilityRequest){
		Kobiton: func(api *listAPI, t *testing.T, hosts ...string) (AvailabilityChecker, AvailabilityRequest) {
			return api.kobiton(t, hosts...), asks(kobitonHub, android, entry)
		},
		BrowserStack: func(api *listAPI, t *testing.T, hosts ...string) (AvailabilityChecker, AvailabilityRequest) {
			return browserStackSessions{client: api.client(t, browserStackHub, "", hosts)}, asks(browserStackHub, android, entry)
		},
	} {
		paths := []string{"/v1/devices", "/app-automate/devices.json", "/app-automate/plan.json"}
		for _, tc := range []struct {
			name   string
			status int
			body   string
			hosts  []string
			want   string
		}{
			{name: "forbidden", status: 403, want: "answered HTTP 403"},
			{name: "not found", status: 404, want: "answered HTTP 404"},
			{name: "too many requests", status: 429, want: "answered HTTP 429"},
			{name: "down", status: 503, want: "answered HTTP 503"},
			{name: "not JSON", body: "<html>", want: "not the documented JSON"},
			{name: "outside the target policy", body: "{}", hosts: []string{"hub.example"}, want: "refused: "},
		} {
			api := startListAPI(t)
			for _, path := range paths {
				api.status[path], api.answers[path] = tc.status, []string{tc.body}
			}
			checker, request := start(api, t, tc.hosts...)
			answer, err := checker.CheckDevices(context.Background(), request)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "artifact") || strings.Contains(err.Error(), "hub-key") || answer.Refusal != "" {
				t.Errorf("%s, %s: %+v, %v", provider, tc.name, answer, err)
			}
		}

		api := startListAPI(t)
		for _, path := range paths {
			api.status[path] = http.StatusUnauthorized
		}
		checker, request := start(api, t)
		if answer := check(t, checker, request); !strings.Contains(answer.Refusal, "HTTP 401") || states(answer) != DeviceNotKnown {
			t.Errorf("%s, 401: %+v", provider, answer)
		}
		api.api.Close()
		if _, err := checker.CheckDevices(context.Background(), request); err == nil || !strings.HasPrefix(err.Error(), "127.0.0.1 did not answer: ") {
			t.Errorf("%s, a dead host: %v", provider, err)
		}
	}
	// JSON that is not the documented answer names no missing device.
	for _, body := range []string{"{}", "null", `{"message":"x"}`, `{"privateDevices":[]}`, kobitonLists(`{"id":1}`, "", ""), kobitonLists(`{"isBooked":"no"}`, "", "")} {
		api := startListAPI(t)
		api.answers["/v1/devices"] = []string{body}
		if answer, err := api.kobiton(t).CheckDevices(context.Background(), asks(kobitonHub, android, entry)); err == nil {
			t.Errorf("kobiton %s: %+v", body, answer)
		}
	}
	for _, body := range []string{"null", "[]", `[{"name":"Pixel 8"}]`} {
		api := startListAPI(t)
		api.answers["/app-automate/devices.json"] = []string{body}
		if answer, err := api.browserStack(t).CheckDevices(context.Background(), asks(browserStackHub, android, entry)); err == nil {
			t.Errorf("browserstack %s: %+v", body, answer)
		}
	}
}

func TestRepeatedDevices(t *testing.T) {
	listed := func(udid string) SessionRequest {
		return SessionRequest{Device: DeviceEntry{DeviceSelector: DeviceSelector{Name: "Pixel", UDID: udid}, Index: 1, Count: 1}}
	}
	written := func(udid string) SessionRequest {
		return SessionRequest{Capabilities: map[string]any{"appium:udid": udid}}
	}
	for name, tc := range map[string]struct {
		sessions []SessionRequest
		want     []int
	}{
		"entries":              {[]SessionRequest{listed("a"), listed("b"), listed(" a "), listed("a")}, []int{2, 3}},
		"no udid":              {[]SessionRequest{listed(""), listed("")}, nil},
		"beside a capability":  {[]SessionRequest{written("a"), listed("a")}, []int{1}},
		"a capability after":   {[]SessionRequest{listed("a"), written("a")}, []int{1}},
		"two without a list":   {[]SessionRequest{written("a"), written("a")}, nil},
		"auto names no device": {[]SessionRequest{written("auto"), listed("auto")}, nil},
	} {
		if got := RepeatedDevices(tc.sessions); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
