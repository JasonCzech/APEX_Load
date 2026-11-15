package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	_ "github.com/jasonczech/apexload/pkg/protocol/java_http"
)

// http.clear_cookies_per_iteration resets the cookie jar for every
// HTTP-family script protocol the config catalog offers it for, and keeps the
// jar when the flag is off or unset.
func TestClearIterationUserStateClearsCookiesForEveryHTTPFamilyProtocol(t *testing.T) {
	clearTrue, clearFalse := true, false
	cases := []struct {
		protocol string
		flag     *bool
		cleared  bool
	}{
		{"http", &clearTrue, true},
		{"http/1.1", &clearTrue, true},
		{"http/2", &clearTrue, true},
		{"HTTP/3", &clearTrue, true},
		{"soap", &clearTrue, true},
		{"java_http", &clearTrue, true},
		{"http/2", &clearFalse, false},
		{"java_http", nil, false},
		{"browser", &clearTrue, false},
	}
	for _, tc := range cases {
		proto := &cookieControllerProtocol{}
		cfg := dsl.ScriptConfig{HTTP: dsl.HTTPConfig{ClearCookiesPerIter: tc.flag}}
		vu := &VUser{Proto: proto, Script: &dsl.Script{Protocol: tc.protocol, Config: cfg}}
		if step, err := vu.clearIterationUserState(context.Background(), &cfg); err != nil {
			t.Fatalf("%s: clearIterationUserState failed at %s: %v", tc.protocol, step, err)
		}
		if got := proto.clearCalls == 1; got != tc.cleared {
			t.Errorf("protocol %q flag %v: cookies cleared = %v, want %v", tc.protocol, tc.flag, got, tc.cleared)
		}
	}
}

// A real java_http VUser drops its session cookie at the iteration boundary.
func TestClearIterationUserStateClearsJavaHTTPSessionCookie(t *testing.T) {
	var seenCookies []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCookies = append(seenCookies, r.Header.Get("Cookie"))
		if r.Header.Get("Cookie") == "" {
			http.SetCookie(w, &http.Cookie{Name: "jsid", Value: "v1", Path: "/"})
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	javaProto, err := protocol.Get("java_http")
	if err != nil {
		t.Fatalf("protocol.Get(java_http): %v", err)
	}
	if err := javaProto.Init(context.Background(), map[string]any{"base_url": ts.URL}); err != nil {
		t.Fatalf("java_http Init: %v", err)
	}
	defer func() { _ = javaProto.Teardown(context.Background()) }()

	clearTrue := true
	cfg := dsl.ScriptConfig{BaseURL: ts.URL, HTTP: dsl.HTTPConfig{ClearCookiesPerIter: &clearTrue}}
	vu := &VUser{Proto: javaProto, Script: &dsl.Script{Protocol: "java_http", Config: cfg}}
	call := func(label string) {
		t.Helper()
		result, err := javaProto.Execute(context.Background(), &protocol.Action{Method: "POST", Target: "/rpc", BodyEncoding: "base64"})
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if result != nil && result.ErrorMessage != "" {
			t.Fatalf("%s: %s", label, result.ErrorMessage)
		}
	}
	call("execute 1")
	call("execute 2")
	if len(seenCookies) != 2 || !strings.Contains(seenCookies[1], "jsid=v1") {
		t.Fatalf("cookies before the iteration reset = %v, want jsid=v1 on the second call", seenCookies)
	}
	if step, err := vu.clearIterationUserState(context.Background(), &cfg); err != nil {
		t.Fatalf("clearIterationUserState failed at %s: %v", step, err)
	}
	call("execute 3")
	if seenCookies[2] != "" {
		t.Fatalf("cookie after the iteration reset on java_http = %q, want empty", seenCookies[2])
	}
}
